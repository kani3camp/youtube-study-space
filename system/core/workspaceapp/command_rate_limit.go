package workspaceapp

import (
	"context"
	"log/slog"
	"time"

	"app.modules/core/utils"
)

const (
	// rateLimitNoticeThreshold は、同じ人のコマンドをこの回数だけ続けて無視したら、オーナーへ知らせる。
	// 上限に少し触れただけの人では知らせず、送り続けているときだけ知らせる。
	rateLimitNoticeThreshold = 10
	// rateLimitNoticeInterval は、オーナーへの知らせの最短の間隔。何人が同時に送り続けても、知らせを増やさない。
	rateLimitNoticeInterval = time.Hour
	// maxRateLimitEntries は、回数を覚えておく数（人とコマンドの枠の組）の上限。
	// いっぱいのときは新しい人を数えずに通し、普段の利用者を止めない。
	maxRateLimitEntries = 1000
)

// commandRate は、1人が続けて送れるコマンドの回数の決まり。
// burst 回まで続けて送れて、使った分は recovery ごとに1回ずつ戻る。
type commandRate struct {
	name     string
	burst    int
	recovery time.Duration
}

// 枠は3つに分け、互いに影響させない。ほかのコマンドを使い切っても、退室と通報はできる。
var (
	// generalCommandRate は、!out と !report 以外のコマンドの枠。
	// 入室してから注文・設定・打ち直しをしても届かない回数を続けて受け付け、長く送り続ける人は1分に1回までに抑える。
	generalCommandRate = commandRate{name: "!out と !report 以外", burst: 15, recovery: time.Minute}
	outCommandRate     = commandRate{name: "!out", burst: 5, recovery: time.Minute}
	// reportCommandRate は、1通ごとに管理者への通知になるため、ほかより少ない。長い通報を数通に分けて送れる回数にしている。
	reportCommandRate = commandRate{name: "!report", burst: 5, recovery: 10 * time.Minute}
)

// rateOfCommand は、コマンドの枠を返す。details が nil のときは、書き方の誤りを案内するコマンド。
// 普通の発言と知らないコマンドには返信しないため、数えない（ok は false）。
func rateOfCommand(details *utils.CommandDetails) (rate commandRate, ok bool) {
	if details == nil {
		return generalCommandRate, true
	}
	switch details.CommandType {
	case utils.NotCommand, utils.InvalidCommand:
		return commandRate{}, false
	case utils.Out:
		return outCommandRate, true
	case utils.Report:
		return reportCommandRate, true
	default:
		return generalCommandRate, true
	}
}

type rateLimitKey struct {
	userID   string
	rateName string
}

type rateLimitEntry struct {
	// recoveredAt は、使った回数がすべて戻る時刻。
	recoveredAt time.Time
	// ignored は、すべて戻るまでの間に無視した回数。
	ignored  int
	notified bool
}

// commandRateLimiter は、同じ人が短い間に大量に送ったコマンドを数える。ゼロ値で使える。
// 状態はメモリ上だけに持ち、再起動で消える。回数がすべて戻った人の分は、新しい人を数え始めるときに消す。
// 発言を1件ずつ処理する ProcessMessage だけが呼ぶため、排他はしない。
type commandRateLimiter struct {
	entries      map[rateLimitKey]*rateLimitEntry
	lastNoticeAt time.Time
}

// take は、userID のコマンドを1回受け付けるかを返す。受け付けないときの notify は、オーナーへ知らせるかを表す。
func (l *commandRateLimiter) take(userID string, rate commandRate, now time.Time) (allowed, notify bool) {
	key := rateLimitKey{userID: userID, rateName: rate.name}
	entry := l.entries[key]
	if entry == nil || !entry.recoveredAt.After(now) {
		for k, e := range l.entries {
			if !e.recoveredAt.After(now) {
				delete(l.entries, k)
			}
		}
		if len(l.entries) >= maxRateLimitEntries {
			return true, false
		}
		if l.entries == nil {
			l.entries = make(map[rateLimitKey]*rateLimitEntry)
		}
		l.entries[key] = &rateLimitEntry{recoveredAt: now.Add(rate.recovery)}
		return true, false
	}

	recoveredAt := entry.recoveredAt.Add(rate.recovery)
	if recoveredAt.Sub(now) <= time.Duration(rate.burst)*rate.recovery {
		entry.recoveredAt = recoveredAt
		return true, false
	}

	entry.ignored++
	if entry.ignored < rateLimitNoticeThreshold || entry.notified ||
		(!l.lastNoticeAt.IsZero() && now.Sub(l.lastNoticeAt) < rateLimitNoticeInterval) {
		return false, false
	}
	entry.notified = true
	l.lastNoticeAt = now
	return false, true
}

// allowCommand は、発言したユーザーのコマンドを処理してよいかを返す。false のときは、何も返信せずに無視する。
// 返信すると、連投に合わせて Bot の返信も増えるため、本人には知らせない。モデレーターとオーナーは数えない。
func (app *WorkspaceApp) allowCommand(ctx context.Context, details *utils.CommandDetails) bool {
	if app.ProcessedUserIsModeratorOrOwner {
		return true
	}
	rate, ok := rateOfCommand(details)
	if !ok {
		return true
	}
	allowed, notify := app.commandRates.take(app.ProcessedUserID, rate, app.currentTime())
	if allowed {
		return true
	}
	slog.InfoContext(ctx, "command ignored by rate limit", "command_group", rate.name)
	if notify {
		app.MessageToOwner(ctx, "同じ利用者がコマンドを短い間に送り続けているため、上限を超えた分を無視しています（種類: "+rate.name+"）。"+
			"落ち着くまで、この利用者の同じ種類については知らせません。必要ならブロックしてください。"+
			"\nチャンネルURL: https://youtube.com/channel/"+app.ProcessedUserID)
	}
	return false
}
