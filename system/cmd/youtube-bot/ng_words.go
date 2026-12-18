package main

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"sync/atomic"
	"time"

	"app.modules/core/wordsreader"
	"app.modules/core/workspaceapp"
	"app.modules/internal/logging"
)

const (
	// ngWordReloadInterval は、NG ワードのシートを読み直す間隔。1回に要求を2つ送る。
	// Sheets API の読み取りは無料で、上限は1分に60回のため、上限には近づかない。
	ngWordReloadInterval = 5 * time.Minute
	// ngWordReadTimeout は、シートの読み取り1回の期限。
	ngWordReadTimeout = 30 * time.Second
	// maxListedNGWordProblems は、1通の通知に並べる問題の数の上限。Discord の1通の上限（2000字）に収める。
	maxListedNGWordProblems = 20
)

// ngWords は、NG ワードの設定を持ち、シートの変更を自動で反映する。
// 全部の行が正しく、件数が急に減っていないときだけ、丸ごと差し替える。それ以外では、前の設定を使い続ける。
//
// NOTE: 通知とログに、NG ワードの中身を載せない（wordsreader の NOTE を参照）。
type ngWords struct {
	read  func(ctx context.Context) (wordsreader.Words, error)
	owner ownerNotifier

	// config は、使用中の設定。チャットの処理が別の goroutine から読む。
	config atomic.Pointer[workspaceapp.NGWordConfig]

	// 以下は、load のあとは watch の goroutine だけが触る。
	words    wordsreader.Words // config の元
	problem  string            // 知らせ済みの、反映できない理由。同じ理由を繰り返し知らせないために使う。空なら問題なし
	failures int               // 続けて読めなかった回数
}

// load は、起動時の最初の読み取り。読めなければエラーを返す。
// 使えない行があっても、配信が止まるよりはよいため、使える行だけで始める。オーナーへは notifyStartupProblems が知らせる。
func (n *ngWords) load(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, ngWordReadTimeout)
	defer cancel()
	words, err := n.readWithin(ctx)
	if err != nil {
		return err
	}
	n.use(words)
	return nil
}

// readWithin は、ctx の期限までに読み終えた結果だけを返す。読み取りが期限の後に成功を返しても、期限切れとして扱う
// （受け取った後の検査は ctx を見ないため、読み取りの期限を、採用するかどうかの期限にもする）。
func (n *ngWords) readWithin(ctx context.Context) (wordsreader.Words, error) {
	words, err := n.read(ctx)
	if err != nil {
		return wordsreader.Words{}, err
	}
	if err := ctx.Err(); err != nil {
		return wordsreader.Words{}, fmt.Errorf("NG words arrived after the read deadline: %w", err)
	}
	return words, nil
}

func (n *ngWords) use(words wordsreader.Words) {
	n.words = words
	config := workspaceapp.NewNGWordConfig(words.Block.Chat, words.Block.Channel, words.Notification.Chat, words.Notification.Channel)
	n.config.Store(&config)
}

// current は、使用中の設定を返す。1ページの発言を同じ設定で処理するため、ページごとに1回だけ呼ぶ。
func (n *ngWords) current() workspaceapp.NGWordConfig {
	return *n.config.Load()
}

// notifyStartupProblems は、load で見つかった問題を知らせる。
func (n *ngWords) notifyStartupProblems(ctx context.Context) {
	if len(n.words.Problems) > 0 {
		n.problem = joinProblems(n.words.Problems)
		n.owner.MessageToOwner(ctx, "NG ワードのシートに直す箇所があるため、使える行だけで起動しました。直るまで、シートの変更は反映しません。直ったら1回お知らせします。\n"+
			listProblems(n.words.Problems))
	}
	for _, list := range []struct {
		name  string
		count int
	}{{"ブロック", len(n.words.Block.Chat)}, {"通知", len(n.words.Notification.Chat)}} {
		if list.count == 0 {
			n.owner.MessageToOwner(ctx, fmt.Sprintf("使える%sの NG ワードが0件のまま起動しました。シートを確かめてください。", list.name))
		}
	}
}

// watch は、stopCtx がキャンセルされるまで、シートを定期的に読み直す。
func (n *ngWords) watch(stopCtx context.Context) {
	for {
		waitOrStop(stopCtx, ngWordReloadInterval)
		if stopCtx.Err() != nil {
			return
		}
		n.reload(stopCtx)
	}
}

func (n *ngWords) reload(stopCtx context.Context) {
	readCtx, cancel := context.WithTimeout(stopCtx, ngWordReadTimeout)
	defer cancel()
	words, err := n.readWithin(readCtx)
	if stopCtx.Err() != nil { // 停止による読み取りの中断を、失敗として数えない
		return
	}
	ctx := context.WithoutCancel(stopCtx) // 送り始めた通知は、停止の合図があっても送り終える

	if err != nil {
		n.failures++
		slog.WarnContext(ctx, "failed to reload NG words", append(logging.ErrorClassAttrs("ng_word_reload_failed", err), "count", n.failures)...)
		// 前の設定で動き続けられるため、続いている間のまとめは送らない。
		if n.failures == minimumFailuresToNotify {
			n.owner.MessageToOwnerWithError(ctx, fmt.Sprintf("NG ワードのシートを%d回続けて読めませんでした。前の設定を使い続けます。読めるようになったら1回お知らせします。最新のエラー", n.failures), err)
		}
		return
	}
	if n.failures >= minimumFailuresToNotify {
		n.owner.MessageToOwner(ctx, "NG ワードのシートを再び読めるようになりました。")
	}
	n.failures = 0

	if key, reason := n.reasonToHold(words); key != "" {
		if key != n.problem {
			n.problem = key
			slog.WarnContext(ctx, "NG words not applied", "problems", len(words.Problems), "shrank", len(words.Problems) == 0)
			n.owner.MessageToOwner(ctx, reason)
		}
		return
	}

	recovered := n.problem != ""
	n.problem = ""
	if words.Equal(n.words) {
		if recovered {
			n.owner.MessageToOwner(ctx, "NG ワードのシートの問題が直りました。使用中の設定からの変更はありません。")
		}
		return
	}
	message := "NG ワードを更新しました。"
	if recovered {
		message = "NG ワードのシートの問題が直ったため、更新しました。"
	}
	message += "\n" + describeChange(n.words, words)
	n.use(words)
	slog.InfoContext(ctx, "NG words reloaded", "block", len(words.Block.Chat), "notification", len(words.Notification.Chat))
	n.owner.MessageToOwner(ctx, message)
}

// reasonToHold は、words を反映できない理由の種別と、オーナーへ知らせる文を返す。反映してよければ、どちらも空。
func (n *ngWords) reasonToHold(words wordsreader.Words) (key, message string) {
	if len(words.Problems) > 0 {
		return joinProblems(words.Problems), "NG ワードのシートに直す箇所があるため、変更を反映していません。前の設定を使い続けます。直ったら1回お知らせします。\n" +
			listProblems(words.Problems)
	}
	if shrankSharply(n.words.Block, words.Block) || shrankSharply(n.words.Notification, words.Notification) {
		return "shrank", "NG ワードの件数が急に減ったため、変更を反映していません。前の設定を使い続けます。\n" +
			describeChange(n.words, words) +
			"\n誤って消したときは、シートを元に戻してください。意図した変更なら、Bot を再起動すると反映します。"
	}
	return "", ""
}

// shrankSharply は、使用中の件数の半分より少なくなったか（0件になったときを含む）を返す。
// 誤って消した・空で返ってきたときに、確認なしで規制が外れるのを防ぐ。
func shrankSharply(before, after wordsreader.List) bool {
	return len(after.Chat)*2 < len(before.Chat) || len(after.Channel)*2 < len(before.Channel)
}

func describeChange(before, after wordsreader.Words) string {
	line := func(name string, before, after wordsreader.List) string {
		return fmt.Sprintf("%s: %d件→%d件（うちチャンネル名にも適用: %d件→%d件）",
			name, len(before.Chat), len(after.Chat), len(before.Channel), len(after.Channel))
	}
	return line("ブロック", before.Block, after.Block) + "\n" + line("通知", before.Notification, after.Notification)
}

func listProblems(problems []wordsreader.Problem) string {
	if len(problems) <= maxListedNGWordProblems {
		return joinProblems(problems)
	}
	return joinProblems(problems[:maxListedNGWordProblems]) + fmt.Sprintf("\nほか%d件", len(problems)-maxListedNGWordProblems)
}

func joinProblems(problems []wordsreader.Problem) string {
	lines := make([]string, len(problems))
	for i, problem := range problems {
		lines[i] = problem.String()
	}
	return strings.Join(lines, "\n")
}
