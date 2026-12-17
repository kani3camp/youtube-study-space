package workspaceapp

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"app.modules/core/timeutil"
	"app.modules/core/utils"
)

const (
	// replyFailureSummaryInterval は、返信の送信の失敗が続いている間のまとめを送る間隔。
	// PostMessage は1回の送信につき最大3回試すため、1件の失敗は一時的な不調ではなく、その返信を届けられなかったことを表す。
	// そのため初報は1件目から送り、続く失敗は30分ごとのまとめに集める。
	replyFailureSummaryInterval = 30 * time.Minute

	// maxReplyFailureErrorSummaries は、まとめに載せるエラーの種類の数の上限。
	maxReplyFailureErrorSummaries = 5

	// replyKindUnspecified は、返信の種類を設定していない経路（バッチなど）の返信の種類。
	replyKindUnspecified = "種類不明"
)

type replyKindContextKey struct{}

// withReplyKind は、ctx で行う返信がどの処理のものかを失敗の通知に書けるよう、種類を ctx に持たせる。
// 種類には、視聴者の発言・表示名・作業名を入れない。コマンド名のような固定の文字列だけを使う。
func withReplyKind(ctx context.Context, kind string) context.Context {
	return context.WithValue(ctx, replyKindContextKey{}, kind)
}

func replyKindFromContext(ctx context.Context) string {
	if kind, ok := ctx.Value(replyKindContextKey{}).(string); ok && kind != "" {
		return kind
	}
	return replyKindUnspecified
}

// replyKindOfCommand は、コマンドの返信の種類（例: "!in"）を返す。
func replyKindOfCommand(commandType utils.CommandType) string {
	switch commandType {
	case utils.In:
		return "!in"
	case utils.Out:
		return "!out"
	case utils.Info:
		return "!info"
	case utils.My:
		return "!my"
	case utils.Change:
		return "!change"
	case utils.Seat:
		return "!seat"
	case utils.Report:
		return "!report"
	case utils.Kick:
		return "!kick"
	case utils.Check:
		return "!check"
	case utils.Block:
		return "!block"
	case utils.More:
		return "!more"
	case utils.Rank:
		return "!rank"
	case utils.Break:
		return "!break"
	case utils.Resume:
		return "!resume"
	case utils.Order:
		return "!order"
	case utils.Clear:
		return "!clear"
	case utils.MyPage:
		return "!app"
	default:
		return "コマンド"
	}
}

// replyFailureNotice は、チャットへの返信の送信の連続失敗を数え、オーナーへの通知を初報・間隔をあけたまとめ・復旧だけに絞る。
// 通知には、何の処理の返信か・返信の文字数・エラーの種類だけを書く。返信の文（視聴者の表示名や作業名を含む）と、
// 外部サービスが返したエラーの詳細は書かない。ゼロ値で使える。複数の goroutine から呼んでよい。
type replyFailureNotice struct {
	mu           sync.Mutex
	count        int // 連続して失敗した返信の数
	since        time.Time
	lastNotified time.Time
	// errorSummaries は、直前の通知のあとに出たエラーの種類（重複なし、出た順）。別の原因の失敗が重なったときに、まとめへ載せる。
	errorSummaries []string

	// now は時刻のテスト用の注入点。nil のときは time.Now を使う。
	// NOTE: 時計が変更されても経過時間がずれないよう、単調時計を持つ time.Now() の値を使う（timeutil.JstNow() は持たない）。
	now func() time.Time
}

func (n *replyFailureNotice) currentTime() time.Time {
	if n.now != nil {
		return n.now()
	}
	return time.Now()
}

// failed は返信の送信の失敗を記録し、オーナーへ送る通知文を返す。送らないときは空文字を返す。
// errSummary は logging.ErrorSummary の値で、外部サービスが返したエラーの詳細を含まない。
func (n *replyFailureNotice) failed(kind string, replyLength int, errSummary string) string {
	n.mu.Lock()
	defer n.mu.Unlock()

	now := n.currentTime()
	n.count++
	if !slices.Contains(n.errorSummaries, errSummary) && len(n.errorSummaries) < maxReplyFailureErrorSummaries {
		n.errorSummaries = append(n.errorSummaries, errSummary)
	}
	switch {
	case n.count == 1:
		n.since = now
		n.lastNotified = now
		n.errorSummaries = []string{errSummary}
		return fmt.Sprintf("チャットへの返信を送れませんでした（%s・%d文字）。Bot は動いたままです。失敗が続く間は約%d分ごとに、復旧したら1回お知らせします。\nエラー詳細: %s",
			kind, replyLength, int(replyFailureSummaryInterval.Minutes()), errSummary)
	case now.Sub(n.lastNotified) >= replyFailureSummaryInterval:
		n.lastNotified = now
		message := fmt.Sprintf("チャットへの返信を送れない状態が%s続いています（連続%d件・%sから）。直近の失敗は %s（%d文字）です。\nエラー詳細: %s",
			replyFailureDuration(now.Sub(n.since)), n.count, formatReplyFailureTime(n.since), kind, replyLength, errSummary)
		if len(n.errorSummaries) > 1 {
			message += "\nこの間に出たエラーの種類: " + strings.Join(n.errorSummaries, " / ")
		}
		n.errorSummaries = nil
		return message
	default:
		return ""
	}
}

// succeeded は返信の送信の成功を記録し、失敗を知らせていたときだけ、復旧の通知文を返す。
func (n *replyFailureNotice) succeeded() string {
	n.mu.Lock()
	defer n.mu.Unlock()

	if n.count == 0 {
		return ""
	}
	now := n.currentTime()
	message := fmt.Sprintf("チャットへの返信が復旧しました。失敗していた時間は%sです（%s〜%s、計%d件）。",
		replyFailureDuration(now.Sub(n.since)), formatReplyFailureTime(n.since), formatReplyFailureTime(now), n.count)
	n.count = 0
	return message
}

func formatReplyFailureTime(t time.Time) string {
	return t.In(timeutil.JapanLocation()).Format("1/2 15:04")
}

func replyFailureDuration(d time.Duration) string {
	if d < time.Minute {
		return "1分未満"
	}
	return timeutil.DurationToString(d)
}
