package menucatalog

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sync"
	"sync/atomic"
	"time"
)

const (
	// RefreshInterval ごとに一覧を読み直す。数十 KB なので、変更の有無を聞く仕組みは持たない。
	RefreshInterval = time.Minute
	// FetchTimeout は、1回の取得（接続から本文を読み終えるまで）の上限。
	// チャットの処理と同じ流れで読むため、遅い応答でチャットを待たせ続けない。
	FetchTimeout = 2 * time.Second
	// FailureNotifyThreshold 回続けて失敗したときに、1回だけ通知を促す。
	FailureNotifyThreshold = 10
)

// FetchError は取得の失敗を表す。取得先 URL や応答の内容は含めない。
// net/http のエラーは URL やホスト名を含むため、分類だけを残して捨てる。
type FetchError struct {
	// Kind は invalid-url / timeout / canceled / network / status / too-large / read のどれか。
	Kind string
	// Status は Kind が status のときの HTTP ステータス。
	Status int
}

func (e *FetchError) Error() string {
	if e.Status != 0 {
		return fmt.Sprintf("menu catalog fetch failed: %s %d", e.Kind, e.Status)
	}
	return "menu catalog fetch failed: " + e.Kind
}

type snapshot struct {
	catalog *Catalog
	sum     [sha256.Size]byte
}

// Source は取得先の URL を持ち、最後に受け入れた一覧を保持する。
// Current は複数の goroutine から呼べる。RefreshIfDue は同時に1つだけ実行される。
type Source struct {
	rawURL  string
	client  *http.Client
	timeout time.Duration // 1回の取得の上限。テストだけが短くする

	current atomic.Pointer[snapshot]

	mu          sync.Mutex
	lastAttempt time.Time
	failures    int
}

// NewSource は rawURL から一覧を読む Source を作る。URL の検査は取得のたびに行い、
// 不正な URL でも作成には失敗しない（一覧を読めない状態として Bot は動き続ける）。
func NewSource(rawURL string) *Source {
	return &Source{
		rawURL:  rawURL,
		timeout: FetchTimeout,
		client: &http.Client{
			// 別の場所へ飛ばされた先の内容は受け入れない。
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
	}
}

// Current は最後に受け入れた一覧を返す。一度も読めていなければ nil。
func (s *Source) Current() *Catalog {
	snap := s.current.Load()
	if snap == nil {
		return nil
	}
	return snap.catalog
}

// RefreshResult は RefreshIfDue の結果。
type RefreshResult struct {
	// Attempted は、前回の取得から間隔が空いて、取得を試みたか。
	Attempted bool
	// Err は、取得または検査に失敗したときのエラー。URL や本文を含まない。
	Err error
	// Updated は、受け入れた一覧が直前に使っていたものと違うか（最初の一覧を含む）。
	Updated bool
	// OnSaleCount は、Updated のときの販売中の品数。
	OnSaleCount int
	// ConsecutiveFailures は、直近の連続した失敗の回数。成功すると 0 に戻る。
	ConsecutiveFailures int
	// NotifyFailure は、連続の失敗がちょうど FailureNotifyThreshold 回目になったとき true。
	// 失敗が続く間も、通知は復旧するまで1回だけである。
	NotifyFailure bool
}

// RefreshIfDue は、前回の取得から RefreshInterval 以上経っていれば一覧を取得して差し替える。
// 失敗したら、それまでの一覧をそのまま使い続ける。
func (s *Source) RefreshIfDue(ctx context.Context, now time.Time) RefreshResult {
	s.mu.Lock()
	defer s.mu.Unlock()

	if elapsed := now.Sub(s.lastAttempt); !s.lastAttempt.IsZero() && elapsed >= 0 && elapsed < RefreshInterval {
		return RefreshResult{ConsecutiveFailures: s.failures}
	}
	s.lastAttempt = now

	snap, err := s.fetch(ctx)
	if err != nil {
		s.failures++
		return RefreshResult{
			Attempted:           true,
			Err:                 err,
			ConsecutiveFailures: s.failures,
			NotifyFailure:       s.failures == FailureNotifyThreshold,
		}
	}
	s.failures = 0
	previous := s.current.Load()
	s.current.Store(snap)
	result := RefreshResult{Attempted: true}
	if previous == nil || previous.sum != snap.sum {
		result.Updated = true
		result.OnSaleCount = snap.catalog.OnSaleCount()
	}
	return result
}

func (s *Source) fetch(ctx context.Context) (*snapshot, error) {
	body, err := s.fetchBody(ctx)
	if err != nil {
		return nil, err
	}
	catalog, err := Parse(body)
	if err != nil {
		return nil, err
	}
	return &snapshot{catalog: catalog, sum: sha256.Sum256(body)}, nil
}

func (s *Source) fetchBody(ctx context.Context) ([]byte, error) {
	u, err := url.Parse(s.rawURL)
	if err != nil || u.Scheme != "https" || u.Host == "" {
		return nil, &FetchError{Kind: "invalid-url"}
	}

	ctx, cancel := context.WithTimeout(ctx, s.timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, &FetchError{Kind: "invalid-url"}
	}
	req.Header.Set("Accept", "application/json")

	resp, err := s.client.Do(req)
	if err != nil {
		return nil, classifyTransportError(ctx, err)
	}
	defer resp.Body.Close() //nolint:errcheck // 読み取り専用の応答を閉じる失敗は結果を変えない。URL を含みうるエラーはログに出さない。

	if resp.StatusCode != http.StatusOK {
		return nil, &FetchError{Kind: "status", Status: resp.StatusCode}
	}
	if resp.ContentLength > MaxBodyBytes {
		return nil, &FetchError{Kind: "too-large"}
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, MaxBodyBytes+1))
	if err != nil {
		fetchErr := classifyTransportError(ctx, err)
		if fetchErr.Kind == "network" {
			fetchErr.Kind = "read"
		}
		return nil, fetchErr
	}
	if len(body) > MaxBodyBytes {
		return nil, &FetchError{Kind: "too-large"}
	}
	return body, nil
}

func classifyTransportError(ctx context.Context, err error) *FetchError {
	switch {
	case errors.Is(err, context.DeadlineExceeded) || errors.Is(ctx.Err(), context.DeadlineExceeded):
		return &FetchError{Kind: "timeout"}
	case errors.Is(err, context.Canceled) || errors.Is(ctx.Err(), context.Canceled):
		return &FetchError{Kind: "canceled"}
	default:
		return &FetchError{Kind: "network"}
	}
}
