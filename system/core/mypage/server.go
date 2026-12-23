package mypage

import (
	"context"
	"net/http"
	"os"
	"regexp"
	"strings"
	"time"

	"app.modules/core/serviceaccess"

	"cloud.google.com/go/firestore"
	firebase "firebase.google.com/go/v4"
	"firebase.google.com/go/v4/auth"
	"golang.org/x/oauth2/google"
	"google.golang.org/api/option"
)

// NewKeylessFirebaseClient は既存 ADC のトークンソースを受け取り、秘密鍵ファイルは使わない。
// 指定署名者 SA の作成と iam.serviceAccounts.signBlob 権限付与は、
// 人が別途承認・実行するインフラ操作であり、このコンストラクターでは行わない。
func NewKeylessFirebaseClient(ctx context.Context, projectID, signerEmail string, credentials *google.Credentials, client *http.Client) (*auth.Client, error) {
	if validateKeylessSigner(projectID, signerEmail) != nil || credentials == nil || credentials.TokenSource == nil || len(credentials.JSON) != 0 || (credentials.ProjectID != "" && credentials.ProjectID != projectID) || os.Getenv("FIREBASE_AUTH_EMULATOR_HOST") != "" || ctx.Err() != nil {
		return nil, apiError("TEMPORARY_UNAVAILABLE")
	}

	opts := []option.ClientOption{option.WithCredentials(credentials)}
	if client != nil {
		bounded := *client
		if bounded.Timeout <= 0 || bounded.Timeout > 5*time.Second {
			bounded.Timeout = 5 * time.Second
		}
		bounded.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
		opts = append(opts, option.WithHTTPClient(&bounded))
	}
	app, err := firebase.NewApp(ctx, &firebase.Config{ProjectID: projectID, ServiceAccountID: signerEmail}, opts...)
	if err != nil {
		return nil, apiError("TEMPORARY_UNAVAILABLE")
	}
	authClient, err := app.Auth(ctx)
	if err != nil {
		return nil, apiError("TEMPORARY_UNAVAILABLE")
	}
	return authClient, nil
}

type ServerConfig struct {
	Environment, ProjectID, ProjectNumber, WebAppID, PublicOrigin string
	Policy                                                        Policy
	HostingBackendHost                                            string
	// 月の記録（GET /api/mypage/month）を公開するか。既定ではパスそのものがない扱いにする。
	MonthlyHistory bool
}

// 設定できるのはCloud Runサービスのホスト名そのものだけとする。
// スキーム・ポート・パス・ワイルドカード・利用者指定の接尾辞は認めない。
// 呼び出し元が観測済みホスト名を固定し、ヘッダーでバックエンドやリダイレクト先を選ばない。
var hostingBackendHostPattern = regexp.MustCompile(`^[a-z][a-z0-9-]{0,61}\.a\.run\.app$`)

func validHostingBackendHost(host string) bool {
	return hostingBackendHostPattern.MatchString(host)
}

// ValidateRuntime は ADC を探索する前に、環境・プロジェクト・アプリ・オリジン・署名者設定を検証する。
// 基盤が実際に利用可能かどうかの判断は、人による準備確認として残す。
func (config ServerConfig) ValidateRuntime(signerEmail string) error {
	if err := config.validate(); err != nil {
		return err
	}
	return validateKeylessSigner(config.ProjectID, signerEmail)
}

func validateKeylessSigner(projectID, signerEmail string) error {
	signerName := strings.TrimSuffix(signerEmail, "@"+projectID+".iam.gserviceaccount.com")
	if !firebaseProjectID.MatchString(projectID) || !firebaseProjectID.MatchString(signerName) || signerEmail == signerName {
		return apiError("TEMPORARY_UNAVAILABLE")
	}
	return nil
}

func (config ServerConfig) validate() error {
	if !validSupportEnvironment(config.Environment) || !firebaseProjectID.MatchString(config.ProjectID) || config.Policy.Privacy == "" || config.Policy.Terms == "" {
		return apiError("TEMPORARY_UNAVAILABLE")
	}
	if config.HostingBackendHost != "" && !validHostingBackendHost(config.HostingBackendHost) {
		return apiError("TEMPORARY_UNAVAILABLE")
	}
	if _, err := NewGoogleYouTubeOAuth("validation-only", "validation-only", config.PublicOrigin, nil); err != nil {
		return err
	}
	if !validAppCheckConfig(config.ProjectNumber, config.WebAppID) {
		return apiError("TEMPORARY_UNAVAILABLE")
	}
	return nil
}

type ServerDependencies struct {
	Firestore      *firestore.Client
	Firebase       FirebaseAuthClient
	OAuth          YouTubeOAuth
	Metadata       MetadataRefresher
	PublicMetadata PublicMetadataReader
	AppCheck       FirebaseAppCheckClient
	Now            func() time.Time
	// DEV専用で本人情報を含まない、任意の原価観測フック。
	ReadObserver  func(SnapshotReadObservation)
	OAuthFailures chan<- OAuthFailureObservation
	// 未指定なら、有料の範囲は誰にも見せない。
	Premium PremiumGate
}

// NewMyPageServerはハンドラーを構築するだけで、初期化時の入出力、
// サービスアカウント作成、シークレット取得、待ち受け・配備、通知は行わない。
func NewMyPageServer(config ServerConfig, deps ServerDependencies) (*HTTPHandler, error) {
	if config.validate() != nil || deps.Firestore == nil || deps.Firebase == nil || deps.OAuth == nil || deps.AppCheck == nil {
		return nil, apiError("TEMPORARY_UNAVAILABLE")
	}
	now := deps.Now
	if now == nil {
		now = time.Now
	}
	appCheck, err := NewAppCheckVerifier(config.ProjectNumber, config.WebAppID, deps.AppCheck, now)
	if err != nil {
		return nil, err
	}
	boundary := &FirebaseBoundary{Client: deps.Firebase, AppCheck: appCheck, ProjectID: config.ProjectID, Now: now}
	maintenance := &MaintenanceGate{Client: deps.Firestore}
	store := &FirestoreAuthStore{Client: deps.Firestore, MaintenanceEnabled: true}
	access := &serviceaccess.FirestoreStore{Client: deps.Firestore}
	metadata := deps.Metadata
	if metadata == nil && deps.PublicMetadata != nil {
		metadata = &AccountMetadataRefresh{Access: access, Provider: deps.PublicMetadata, Store: store, Policy: config.Policy, Now: now}
	}

	handler := &HTTPHandler{
		PublicOrigin: config.PublicOrigin, HostingBackendHost: config.HostingBackendHost, Verifier: boundary,
		Maintenance: maintenance,
		Auth:        &AuthService{Access: access, Store: store, Maintenance: maintenance, Provider: deps.OAuth, Minter: boundary, Policy: config.Policy, Now: now, Support: &FirestoreSupportStore{Client: deps.Firestore, Environment: config.Environment}, OAuthFailures: deps.OAuthFailures},
		BFF:         &BFF{Reader: &FirestoreSnapshotReader{Client: deps.Firestore, Observe: deps.ReadObserver}, Environment: config.Environment, Now: now, Metadata: metadata},
		Links:       &AccountUnlinker{Store: store, Links: &FirestoreLinkRemover{Client: deps.Firestore, Users: deps.Firebase, Now: now}},
	}
	if config.MonthlyHistory {
		handler.Months = newMonthlyHistory(&FirestoreSnapshotReader{Client: deps.Firestore, Observe: deps.ReadObserver}, deps.Premium)
	}
	return handler, nil
}
