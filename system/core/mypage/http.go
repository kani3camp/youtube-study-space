package mypage

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"net/url"
	"reflect"
	"strconv"
	"strings"
	"time"
)

type (
	VerifiedIdentity struct {
		LoginBinding
		Provider string
	}
	RequestVerifier interface {
		VerifyAppCheck(context.Context, string) error
		VerifyIDToken(context.Context, string) (VerifiedIdentity, error)
	}
)

// authorizedWebAccountは、HTTP入口で認証・SAC・WebAccountとの世代一致・同意を確認したリクエストにだけ渡す。
type authorizedWebAccount struct {
	uid     string
	account WebAccount
}

type HTTPHandler struct {
	Maintenance MaintenanceReader
	Auth        *AuthService
	BFF         *BFF
	Links       AccountLinkRemover
	Verifier    RequestVerifier
	// 環境ごとにHTTPSオリジンを1つ固定し、リクエストヘッダーから導出しない。
	// 実際のHostingやプロキシのホスト転送は配備時に検証する。
	PublicOrigin string
	// Hosting からの書き換え先として観測済みの Cloud Run ホスト名。
	// 転送ヘッダーはルーティング情報であり、本人確認の根拠や Auth / App Check の代替にはしない。
	HostingBackendHost string
	// uid単位のレート制限だけを持つ。IP単位の制限は、Cloud RunのRemoteAddrが利用者を区別できないため置かない。
	limiter processLimiter
	// 月の記録。nilならそのパスを未知のパスとして扱う。
	Months *MonthlyHistory
}

var routeMethods = map[string]string{
	"/api/public/mypage-status": "GET",
	"/api/auth/youtube/start":   "POST", "/api/auth/youtube/callback": "GET",
	"/api/auth/youtube/channel": "GET", "/api/auth/youtube/confirm": "POST",
	"/api/auth/session/complete": "POST", "/api/mypage": "GET",
	monthPath:          "GET",
	"/api/auth/unlink": "POST",
}

func (h *HTTPHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	requestID, err := opaque()
	if err != nil {
		requestID = "unavailable"
	}
	w.Header().Set("Cache-Control", "private, no-store")
	if r.URL.Path == "/api/public/mypage-status" {
		w.Header().Set("Cache-Control", "no-store")
	}
	w.Header().Set("X-Request-Id", requestID)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; base-uri 'none'; frame-ancestors 'none'")
	w.Header().Set("Permissions-Policy", "camera=(), microphone=(), geolocation=()")
	method, known := routeMethods[r.URL.Path]
	if !known || (r.URL.Path == monthPath && h.Months == nil) {
		writeAPIError(w, http.StatusNotFound, "INVALID_REQUEST", requestID)
		return
	}
	if r.Method != method {
		w.Header().Set("Allow", method)
		writeAPIError(w, http.StatusMethodNotAllowed, "INVALID_REQUEST", requestID)
		return
	}
	callback := r.URL.Path == "/api/auth/youtube/callback"
	currentOnly := r.URL.Path == "/api/mypage" && r.URL.RawQuery == "view=current"
	requestedMonth, monthQuery := "", false
	if r.URL.Path == monthPath {
		requestedMonth, monthQuery = monthFromQuery(r.URL.RawQuery)
	}
	if !callback && !currentOnly && !monthQuery && r.URL.RawQuery != "" {
		writeAPIError(w, 400, "INVALID_REQUEST", requestID)
		return
	}
	if r.Method == http.MethodGet && (r.ContentLength > 0 || len(r.TransferEncoding) > 0) {
		writeAPIError(w, 400, "INVALID_REQUEST", requestID)
		return
	}
	publicStatus := r.URL.Path == "/api/public/mypage-status"
	if (publicStatus && h.Maintenance == nil) || (!publicStatus && (h.Auth == nil || h.Verifier == nil || h.Auth.Now == nil)) {
		writeAPIError(w, 503, "TEMPORARY_UNAVAILABLE", requestID)
		return
	}
	if err := h.checkRequestOrigin(r); err != nil {
		code := errorCode(err)
		writeAPIError(w, statusFor(code), code, requestID)
		return
	}
	if publicStatus {
		ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
		defer cancel()
		result, err := h.Maintenance.PublicStatus(ctx)
		if err != nil {
			writeAPIError(w, 503, "TEMPORARY_UNAVAILABLE", requestID)
			return
		}
		writeJSON(w, 200, result)
		return
	}
	if sessionCookieCount(r) > 1 {
		writeAPIError(w, 400, "INVALID_REQUEST", requestID)
		return
	}
	budget := 5 * time.Second
	switch r.URL.Path {
	case "/api/auth/youtube/callback":
		budget = 15 * time.Second
	case "/api/auth/youtube/confirm":
		budget = 8 * time.Second
	case "/api/mypage", monthPath:
		budget = 10 * time.Second
	}
	ctx, cancel := context.WithTimeout(r.Context(), budget)
	defer cancel()
	r = r.WithContext(ctx)
	var start StartRequest
	var confirmation struct {
		ConfirmationRef string `json:"confirmationRef"`
	}
	if r.Method == http.MethodPost {
		var target any
		switch r.URL.Path {
		case "/api/auth/youtube/start":
			target = &start
		case "/api/auth/youtube/confirm":
			target = &confirmation
		}
		if err := strictBody(w, r, target); err != nil {
			writeAPIError(w, statusFor(errorCode(err)), errorCode(err), requestID)
			return
		}
	}
	now := h.Auth.Now().UTC()
	if callback {
		h.callback(w, r, requestID)
		return
	}
	appCheck := r.Header.Get("X-Firebase-AppCheck")
	if appCheck == "" || h.Verifier.VerifyAppCheck(ctx, appCheck) != nil {
		writeAPIError(w, 403, "APP_CHECK_REQUIRED", requestID)
		return
	}
	authenticated := requiresWebAccount(r.URL.Path)
	var authorized authorizedWebAccount
	var identity VerifiedIdentity
	if !strings.HasPrefix(r.URL.Path, "/api/auth/youtube/") && h.Maintenance != nil {
		if err := h.Maintenance.Check(ctx); err != nil {
			writeAPIError(w, statusFor(errorCode(err)), errorCode(err), requestID)
			return
		}
	}
	if authenticated {
		bearer := r.Header.Get("Authorization")
		if !strings.HasPrefix(bearer, "Bearer ") || strings.Contains(strings.TrimPrefix(bearer, "Bearer "), " ") {
			writeAPIError(w, 401, "AUTH_REQUIRED", requestID)
			return
		}
		var err error
		identity, err = h.Verifier.VerifyIDToken(ctx, strings.TrimPrefix(bearer, "Bearer "))
		if err != nil || identity.UID == "" || strings.Contains(identity.UID, "/") || identity.Provider != "custom" || !validOpaque(identity.LinkGeneration) {
			writeAPIError(w, 401, "AUTH_REQUIRED", requestID)
			return
		}
		if ok, retry := h.limiter.allow("global:"+identity.UID, 30, 15, now); !ok {
			rateError(w, retry, requestID)
			return
		}
		if r.URL.Path == "/api/mypage" {
			if ok, retry := h.limiter.allow("mypage:"+identity.UID, 10, 10, now); !ok {
				rateError(w, retry, requestID)
				return
			}
		}
		if r.URL.Path == monthPath {
			if ok, retry := h.limiter.allow("month:"+identity.UID, 6, 10, now); !ok {
				rateError(w, retry, requestID)
				return
			}
		}
		checkpoint, accessErr := readAccess(ctx, h.Auth.Access, identity.UID, "")
		if accessErr != nil {
			if h.BFF != nil {
				h.BFF.Invalidate(identity.UID)
			}
			writeAPIError(w, statusFor(errorCode(accessErr)), errorCode(accessErr), requestID)
			return
		}
		if r.URL.Path == "/api/auth/unlink" {
			// 使った記録も同意の確認もせず、消すトランザクションの中で本人の世代を確かめる。
			if err := h.unlink(ctx, identity.LoginBinding, checkpoint); err != nil {
				writeAPIError(w, statusFor(errorCode(err)), errorCode(err), requestID)
				return
			}
			w.WriteHeader(http.StatusNoContent)
			return
		}
		account, err := h.readSessionAccount(ctx, identity.LoginBinding)
		if err != nil {
			writeAPIError(w, statusFor(errorCode(err)), errorCode(err), requestID)
			return
		}
		account, err = h.recordUse(ctx, identity.LoginBinding, checkpoint, account, now)
		if err != nil {
			writeAPIError(w, statusFor(errorCode(err)), errorCode(err), requestID)
			return
		}
		account.AccessCheckpoint = checkpoint
		authorized = authorizedWebAccount{uid: identity.UID, account: account}
	}
	switch r.URL.Path {
	case "/api/auth/youtube/start":
		response, id, err := h.Auth.Start(ctx, transactionID(r), start)
		if err != nil {
			writeAPIError(w, statusFor(errorCode(err)), errorCode(err), requestID)
			return
		}
		setTransactionCookie(w, id, 600)
		writeJSON(w, 200, response)
	case "/api/auth/youtube/channel":
		response, err := h.Auth.Channel(ctx, transactionID(r))
		if err != nil {
			writeAPIError(w, statusFor(errorCode(err)), errorCode(err), requestID)
			return
		}
		writeJSON(w, 200, response)
	case "/api/auth/youtube/confirm":
		response, err := h.Auth.ConfirmResult(ctx, transactionID(r), confirmation.ConfirmationRef)
		if err != nil {
			code := errorCode(err)
			if code == "TEMPORARY_UNAVAILABLE" || code == "OAUTH_TRANSACTION_CONSUMED" {
				setTransactionCookie(w, "", -1)
			}
			writeAPIError(w, statusFor(code), code, requestID)
			return
		}
		setTransactionCookie(w, "", -1)
		writeJSON(w, 200, response)
	case "/api/auth/session/complete":
		if err := h.Auth.Store.CompleteSession(ctx, identity.LoginBinding, authorized.account.AccessCheckpoint, h.Auth.Policy, now); err != nil {
			code := errorCode(err)
			if code == "INTERNAL_ERROR" {
				code = "TEMPORARY_UNAVAILABLE"
			}
			writeAPIError(w, statusFor(code), code, requestID)
			return
		}
		w.WriteHeader(204)
	case "/api/mypage":
		if h.BFF == nil {
			writeAPIError(w, 503, "TEMPORARY_UNAVAILABLE", requestID)
			return
		}
		if currentOnly {
			ctx = context.WithValue(ctx, currentOnlyKey{}, true)
		}
		response, err := h.BFF.get(ctx, authorized)
		if err != nil {
			writeAPIError(w, statusFor(errorCode(err)), errorCode(err), requestID)
			return
		}
		// 集計中に再連携された場合は、旧世代に個人データを返さない。
		if _, err := h.readSessionAccount(ctx, identity.LoginBinding); err != nil {
			writeAPIError(w, statusFor(errorCode(err)), errorCode(err), requestID)
			return
		}
		writeJSON(w, 200, response)
	case monthPath:
		h.serveMonth(ctx, w, authorized, identity.LoginBinding, requestedMonth, requestID)
	}
}

func (h *HTTPHandler) readSessionAccount(ctx context.Context, binding LoginBinding) (WebAccount, error) {
	account, err := h.Auth.Store.ReadAccount(ctx, binding.UID)
	if err != nil {
		if h.BFF != nil {
			h.BFF.Invalidate(binding.UID)
		}
		if errorCode(err) == "INTERNAL_ERROR" {
			err = apiError("TEMPORARY_UNAVAILABLE")
		}
		return WebAccount{}, err
	}
	if err := checkLinkGeneration(account, binding.LinkGeneration); err != nil {
		return WebAccount{}, err
	}
	if err := checkPolicy(account, h.Auth.Policy); err != nil {
		if h.BFF != nil {
			h.BFF.Invalidate(binding.UID)
		}
		return WebAccount{}, err
	}
	return account, nil
}

func (h *HTTPHandler) checkRequestOrigin(r *http.Request) error {
	configured, err := url.Parse(h.PublicOrigin)
	if err != nil || configured.Scheme != "https" || configured.Host == "" || configured.User != nil || configured.Path != "" || configured.RawQuery != "" || configured.Fragment != "" {
		return apiError("TEMPORARY_UNAVAILABLE")
	}
	requestHost := r.Host
	if !strings.EqualFold(requestHost, configured.Host) {
		forwardedHosts, forwardedProtocols := r.Header.Values("X-Forwarded-Host"), r.Header.Values("X-Forwarded-Proto")
		if h.HostingBackendHost == "" || !validHostingBackendHost(h.HostingBackendHost) || !strings.EqualFold(requestHost, h.HostingBackendHost) ||
			len(forwardedHosts) != 1 || !strings.EqualFold(forwardedHosts[0], configured.Host) ||
			len(forwardedProtocols) != 1 || forwardedProtocols[0] != "https" {
			return apiError("INVALID_REQUEST")
		}
	}
	if r.URL.Host != "" && !strings.EqualFold(r.URL.Host, configured.Host) {
		return apiError("INVALID_REQUEST")
	}
	origins := r.Header.Values("Origin")
	if len(origins) == 0 && r.Method == http.MethodGet {
		return nil
	}
	if len(origins) != 1 || origins[0] != h.PublicOrigin {
		return apiError("INVALID_REQUEST")
	}
	return nil
}

func strictBody(w http.ResponseWriter, r *http.Request, target any) error {
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 4096))
	if err != nil {
		var large *http.MaxBytesError
		if errors.As(err, &large) {
			return apiError("PAYLOAD_TOO_LARGE")
		}
		return apiError("INVALID_REQUEST")
	}
	if target == nil {
		if len(body) != 0 {
			return apiError("INVALID_REQUEST")
		}
		return nil
	}
	mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || mediaType != "application/json" {
		return apiError("INVALID_REQUEST")
	}
	if !validObjectKeys(body, target) {
		return apiError("INVALID_REQUEST")
	}
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.DisallowUnknownFields()
	if decoder.Decode(target) != nil {
		return apiError("INVALID_REQUEST")
	}
	var extra any
	if decoder.Decode(&extra) != io.EOF {
		return apiError("INVALID_REQUEST")
	}
	return nil
}

// encoding/jsonはフィールド名の大小文字を区別せず、重複キーも受け入れる。
// 公開スキーマでは完全一致する曖昧さのないフィールド名を必須とする。
func validObjectKeys(body []byte, target any) bool {
	shape := reflect.TypeOf(target)
	if shape == nil || shape.Kind() != reflect.Pointer || shape.Elem().Kind() != reflect.Struct {
		return false
	}
	shape = shape.Elem()
	allowed := make(map[string]bool)
	for i := 0; i < shape.NumField(); i++ {
		name, _, _ := strings.Cut(shape.Field(i).Tag.Get("json"), ",")
		if name != "" && name != "-" {
			allowed[name] = true
		}
	}
	decoder := json.NewDecoder(bytes.NewReader(body))
	first, err := decoder.Token()
	if err != nil || first != json.Delim('{') {
		return false
	}
	seen := make(map[string]bool)
	for decoder.More() {
		token, err := decoder.Token()
		key, ok := token.(string)
		if err != nil || !ok || seen[key] {
			return false
		}
		if !allowed[key] {
			return false
		}
		seen[key] = true
		var value json.RawMessage
		if decoder.Decode(&value) != nil || bytes.Equal(bytes.TrimSpace(value), []byte("null")) {
			return false
		}
	}
	last, err := decoder.Token()
	if err != nil || last != json.Delim('}') {
		return false
	}
	var extra any
	return decoder.Decode(&extra) == io.EOF
}

func transactionID(r *http.Request) string {
	value := ""
	count := 0
	for _, cookie := range r.Cookies() {
		if cookie.Name == "__session" {
			value = cookie.Value
			count++
		}
	}
	if count != 1 || sessionCookieCount(r) != 1 || !validOpaque(value) {
		return ""
	}
	return value
}

func sessionCookieCount(r *http.Request) int {
	count := 0
	for _, header := range r.Header.Values("Cookie") {
		for _, part := range strings.Split(header, ";") {
			name, _, _ := strings.Cut(strings.TrimSpace(part), "=")
			if strings.TrimSpace(name) == "__session" {
				count++
			}
		}
	}
	return count
}

func setTransactionCookie(w http.ResponseWriter, id string, age int) {
	http.SetCookie(w, &http.Cookie{Name: "__session", Value: id, Path: "/", MaxAge: age, HttpOnly: true, Secure: true, SameSite: http.SameSiteLaxMode})
}

func (h *HTTPHandler) callback(w http.ResponseWriter, r *http.Request, requestID string) {
	if len(r.URL.RawQuery) > 8192 {
		writeAPIError(w, 400, "INVALID_REQUEST", requestID)
		return
	}
	query, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		writeAPIError(w, 400, "INVALID_REQUEST", requestID)
		return
	}
	for key, values := range query {
		if len(values) != 1 || len(key) > 64 || len(values[0]) > 4096 || key == "returnUrl" {
			writeAPIError(w, 400, "INVALID_REQUEST", requestID)
			return
		}
	}
	code, state, providerError := query.Get("code"), query.Get("state"), query.Get("error")
	if state == "" || (code == "" && providerError == "") || (code != "" && providerError != "") {
		writeAPIError(w, 400, "INVALID_REQUEST", requestID)
		return
	}
	purpose, err := h.Auth.CallbackWithPurpose(r.Context(), transactionID(r), state, code, providerError != "")
	if err == nil {
		http.Redirect(w, r, "/login/channel-confirm", http.StatusFound)
		return
	}
	if errorCode(err) == "MAINTENANCE_ACTIVE" {
		setTransactionCookie(w, "", -1)
		http.Redirect(w, r, "/maintenance", http.StatusFound)
		return
	}
	redirectCode := "oauth_failed"
	switch errorCode(err) {
	case "OAUTH_TRANSACTION_REQUIRED", "OAUTH_TRANSACTION_PENDING", "OAUTH_TRANSACTION_CONSUMED", "OAUTH_TRANSACTION_CHANGED":
		redirectCode = "oauth_state_invalid"
	case "OAUTH_TRANSACTION_EXPIRED":
		redirectCode = "oauth_transaction_expired"
	case "OAUTH_SCOPE_INSUFFICIENT":
		redirectCode = "oauth_scope_insufficient"
	case "CHANNEL_UNAVAILABLE":
		redirectCode = "channel_unavailable"
	case "CHANNEL_AMBIGUOUS":
		redirectCode = "channel_ambiguous"
	}
	if providerError == "access_denied" {
		redirectCode = "oauth_denied"
	}
	if purpose == "support" {
		setTransactionCookie(w, "", -1)
		http.Redirect(w, r, "/contact?supportError="+url.QueryEscape(redirectCode), http.StatusFound)
		return
	}
	http.Redirect(w, r, "/login?error="+redirectCode, http.StatusFound)
}

func statusFor(code string) int {
	switch code {
	case "AUTH_REQUIRED":
		return 401
	case "APP_CHECK_REQUIRED", "PRIVACY_RECONSENT_REQUIRED", "SERVICE_ACCESS_RESTRICTED", "DATA_DELETION_IN_PROGRESS", "PREMIUM_REQUIRED":
		return 403
	case "POLICY_VERSION_OUTDATED", "OAUTH_TRANSACTION_PENDING", "OAUTH_TRANSACTION_CONSUMED", "OAUTH_TRANSACTION_CHANGED", "WEB_ACCOUNT_REQUIRED", "INTAKE_KEY_CONFLICT":
		return 409
	case "OAUTH_TRANSACTION_EXPIRED":
		return 410
	case "PAYLOAD_TOO_LARGE":
		return 413
	case "RATE_LIMITED":
		return 429
	case "MAINTENANCE_ACTIVE", "TEMPORARY_UNAVAILABLE":
		return 503
	case "INTERNAL_ERROR":
		return 500
	default:
		return 400
	}
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(value); err != nil {
		return
	}
}

func writeAPIError(w http.ResponseWriter, status int, code, requestID string) {
	writeJSON(w, status, struct {
		Error struct {
			Code      string `json:"code"`
			Message   string `json:"message"`
			RequestID string `json:"requestId"`
		} `json:"error"`
	}{Error: struct {
		Code      string `json:"code"`
		Message   string `json:"message"`
		RequestID string `json:"requestId"`
	}{Code: code, Message: "request rejected", RequestID: requestID}})
}

func rateError(w http.ResponseWriter, retry int, id string) {
	if retry < 1 {
		retry = 1
	}
	w.Header().Set("Retry-After", strconv.Itoa(retry))
	writeAPIError(w, 429, "RATE_LIMITED", id)
}
