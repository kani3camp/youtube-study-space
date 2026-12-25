package mypage

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"

	"cloud.google.com/go/firestore"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

const (
	googleRevokeURL     = "https://oauth2.googleapis.com/revoke"
	grantReturnAttempts = 2
	// チャンネルの確認の8秒とは別の枠で数え、すべて時間切れでもコールバック全体の15秒に収める。
	grantReturnAttemptTimeout = 2 * time.Second
	grantApprovalTimeout      = time.Second
)

var (
	googleClientProject = regexp.MustCompile(`^([0-9]+)-[a-z0-9]+\.apps\.googleusercontent\.com$`)
	errGrantReturn      = errors.New("OAuth grant return unavailable")
)

// GrantReturnObserver は、許可の返却の状態を引数以外の情報なしで受け取る。待たせない実装を渡す。
type GrantReturnObserver struct {
	// Enabled は、返却が動く・動かないが最初に決まったときと、変わったときに呼ぶ。
	Enabled func(bool)
	// Failed は、返せなかったときに1回呼ぶ。
	Failed func()
}

// DedicatedClientReader は、運営が「Botなどほかの用途と許可を共有しない、専用のクライアントだ」と
// 確かめて記録したクライアントIDを返す。記録がなければ空を返す。
type DedicatedClientReader func(context.Context) (string, error)

// FirestoreDedicatedClient は、サーバー専用の文書 mypage-maintenance/oauth-grant-return を読む。
// 文書を消すと、次のログインから許可を返さなくなる。
func FirestoreDedicatedClient(client *firestore.Client) DedicatedClientReader {
	return func(ctx context.Context) (string, error) {
		doc, err := client.Collection("mypage-maintenance").Doc("oauth-grant-return").Get(ctx)
		if status.Code(err) == codes.NotFound {
			return "", nil
		}
		if err != nil {
			return "", errGrantReturn
		}
		if value, ok := doc.Data()["dedicatedClientId"].(string); ok {
			return value, nil
		}
		return "", nil
	}
}

type grantReturn struct {
	dedicated  DedicatedClientReader
	appProject string
	observer   GrantReturnObserver
	mu         sync.Mutex
	known, on  bool
}

// ReturnGrants は、チャンネルを確かめた後に、利用者がGoogleに与えた許可を返す準備をする。
// 実際に返すかどうかは、返すたびに allowed で確かめる。
func (p *GoogleYouTubeOAuth) ReturnGrants(dedicated DedicatedClientReader, appProjectNumber string, observer GrantReturnObserver) {
	p.grants = &grantReturn{dedicated: dedicated, appProject: appProjectNumber, observer: observer}
}

// allowed は、このクライアントが受け取った許可を返してよいかを決める。
//
// NOTE: Googleの取り消しは、同じGoogle Cloudプロジェクトの全クライアントに与えた許可に及ぶ。
// Botのクライアントと同じプロジェクトで取り消すと、BotのアカウントでログインしたときにBotが止まる。
// Botのクライアントがどのプロジェクトにあるかはコードから分からないため、番号の比較だけでは有効にしない。
// 運営が専用だと確かめて記録したクライアントIDが今のクライアントと一致し、
// さらにアプリ本体と別のプロジェクトにあるときだけ返す。
func (g *grantReturn) allowed(ctx context.Context, clientID string) (bool, error) {
	project := googleClientProject.FindStringSubmatch(clientID)
	if project == nil || g.appProject == "" || project[1] == g.appProject || g.dedicated == nil {
		return false, nil
	}
	ctx, cancel := context.WithTimeout(ctx, grantApprovalTimeout)
	defer cancel()
	dedicated, err := g.dedicated(ctx)
	if err != nil {
		return false, errGrantReturn
	}
	return dedicated == clientID, nil
}

func (g *grantReturn) report(on bool) {
	g.mu.Lock()
	changed := !g.known || g.on != on
	g.known, g.on = true, on
	g.mu.Unlock()
	if changed && g.observer.Enabled != nil {
		g.observer.Enabled(on)
	}
}

func (g *grantReturn) failed() {
	if g.observer.Failed != nil {
		g.observer.Failed()
	}
}

// returnGrant は失敗を1回だけやり直し、結果を認証の成否に影響させない。
// トークンは保存しておらず短時間で切れるため、返せなくても本人確認の結果は変わらない。
func (p *GoogleYouTubeOAuth) returnGrant(ctx context.Context, accessToken string) {
	if p.grants == nil || accessToken == "" {
		return
	}
	// 利用者が画面を閉じても、許可を返す処理は最後まで行う。
	ctx = context.WithoutCancel(ctx)
	allowed, err := p.grants.allowed(ctx, p.config.ClientID)
	if err != nil {
		p.grants.failed()
		return
	}
	p.grants.report(allowed)
	if !allowed {
		return
	}
	for range grantReturnAttempts {
		if p.revokeGrant(ctx, accessToken) == nil {
			return
		}
	}
	p.grants.failed()
}

func (p *GoogleYouTubeOAuth) revokeGrant(ctx context.Context, accessToken string) error {
	ctx, cancel := context.WithTimeout(ctx, grantReturnAttemptTimeout)
	defer cancel()
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, googleRevokeURL, strings.NewReader(url.Values{"token": {accessToken}}.Encode()))
	if err != nil {
		return errGrantReturn
	}
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	response, err := p.client.Do(request)
	if err != nil {
		// 通信エラーの文面は、依存先の詳細を含み得るため捨てる。
		return errGrantReturn
	}
	defer response.Body.Close()                              //nolint:errcheck // 読み捨てる応答の後始末は結果を変えない。
	io.Copy(io.Discard, io.LimitReader(response.Body, 4096)) //nolint:errcheck // 本文は使わず、接続の再利用のためだけに読む。
	if response.StatusCode != http.StatusOK {
		return errGrantReturn
	}
	return nil
}
