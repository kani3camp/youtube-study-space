package guardians

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"app.modules/core/repository"
	"app.modules/core/timeutil"
	"app.modules/internal/logging"
)

const (
	// problemConfirmDuration は、配信の異常を知らせ始めるまでに続くのを待つ長さ。配信の切り替えで枠を作り直す
	// 数分の空白や、すぐ直る乱れでは知らせない。
	problemConfirmDuration = 5 * time.Minute
	// checkFailureConfirmDuration は、確認の失敗を知らせ始めるまでに続くのを待つ長さ。
	// 配信が止まったとは限らないため、配信の異常より長く待つ。
	checkFailureConfirmDuration = 30 * time.Minute
	// 異常が続く間のまとめは、30分から始めて知らせるたびに間隔を2倍にし、最長で1日1回にする。
	// 意図して配信を止めている間は、設定を変えなくても通知が減っていく。
	firstSummaryInterval = 30 * time.Minute
	maxSummaryInterval   = 24 * time.Hour

	// 異常が続く間は、知らせることがなくても stateRefreshInterval ごとに記録を保存し直す。保存が stateExpiry 以上前なら、
	// 監視そのものが長く止まっていて、間に何があったか分からないため、前の異常を引き継がない。
	stateRefreshInterval = time.Hour
	stateExpiry          = 24 * time.Hour
	// clockSkewTolerance は、記録の時刻が未来でも、実行環境の時計のずれとして許す長さ。
	clockSkewTolerance = time.Minute
	// stateTimeout は記録の読み書き1回の期限。確認が時間切れになったあとの猶予（awsruntime.DefaultGraceSeconds）の中で、
	// Discord に送る時間を残す。
	stateTimeout = 2 * time.Second
	// stateSaveReserve は、Discord の応答や回数の制限で送信が長引いても、知らせたことを記録する時間として残す長さ。
	stateSaveReserve = time.Second
)

// Report は監視結果を前の回までの記録と比べ、異常の初報・間隔を空けたまとめ・復旧だけをオーナーに知らせる。
//
// 配信の異常と、確認そのものの失敗は別々に数える。確認できない間は配信の状態が分からないので、
// 配信の異常の記録はそのまま残し、確認できた回の結果で続きを判断する。
//
// Lambda は回ごとに別のプロセスになり、前の回と重なって動くこともあるため、記録は Firestore に置き、
// 読んだときのままの場合だけ書き換える（ReplaceLiveStreamWatchState）。知らせる回は、送る前に「知らせた」記録を書いて
// 送る役を確保する。ほかの回が先に書き換えていたら、その回に任せて何も送らない。
// 失敗したときは知らせる側に倒す。
//   - 記録を読めない・書けないときや、記録が矛盾しているときは、異常が続いた長さを確かめずに知らせる。
//   - 通知の送信に失敗したら、確保した記録を「知らせていない」に戻し、次の回に送り直す。
func (checker *LiveStreamChecker) Report(ctx context.Context, result CheckResult) {
	// Firestore の時刻はマイクロ秒までなので、読み直した記録と比べられるようにそろえる。
	now := checker.now().Truncate(time.Microsecond)
	saved, err := checker.readState(ctx)
	if err != nil {
		// 今の記録が分からないので書き換えない。書き換えると、ほかの異常の始まりや知らせた記録を消してしまう。
		if result.problem != problemNone {
			checker.sendToOwner(ctx, unrecordedMessage(result))
		}
		return
	}
	if !isConsistent(saved, now) {
		checker.reportWithBrokenRecord(ctx, saved, result, now)
		return
	}

	state := saved
	if now.Sub(saved.SavedAt) >= stateExpiry {
		state = repository.LiveStreamWatchStateDoc{}
	}
	var pending []pendingNotice
	started := false // この回に見つけた、まだ記録のない異常か
	if result.problem == problemCheckFailed {
		started = trackProblem(&state, checkFailureField, &pending, checkFailureConfirmDuration, result, now)
	} else {
		trackRecovery(&state, checkFailureField, &pending, checkResumedMessage(state.CheckFailure, result, now))
		if result.problem == problemNone {
			trackRecovery(&state, problemField, &pending, recoveryMessage(state.Problem, now))
		} else {
			started = trackProblem(&state, problemField, &pending, problemConfirmDuration, result, now)
		}
	}
	state = withSavedAt(state, saved, now)
	if state.Equal(saved) {
		return
	}

	switch err := checker.replaceState(ctx, saved, state); {
	case errors.Is(err, repository.ErrLiveStreamWatchStateChanged):
		// 重なって動いたほかの回が先に記録した。その回が知らせるので、ここでは送らない。
		slog.InfoContext(ctx, "live stream watch state was updated by another run")
		return
	case err != nil:
		// 記録できないので、送る役を確保できない。黙るより、重ねて知らせるほうに倒す。
		for _, p := range pending {
			checker.sendToOwner(ctx, p.message)
		}
		if started {
			// 始まりの時刻を残せないと、次の回も最初の異常に見えて、いつまでも知らせられない。
			checker.sendToOwner(ctx, unrecordedMessage(result))
		}
		return
	}

	var undelivered []pendingNotice
	for _, p := range pending {
		if !checker.sendToOwner(ctx, p.message) {
			undelivered = append(undelivered, p)
		}
	}
	checker.revertUndelivered(ctx, state, undelivered, now)
}

// revertAttempts は、送れなかった通知の記録を戻すときに、ほかの回と競合しても読み直して試す回数。
const revertAttempts = 3

// revertUndelivered は、送れなかった通知の欄を「知らせていない」に戻し、次の回に送り直させる。
// 送っている間にほかの回が記録を書き換えていたら、最新の記録を読み直し、claimed で確保したままの欄だけを戻す。
// ほかの回が書いた欄は消さず、ほかの回が先に進めた欄（送り直しや復旧を済ませたもの）は、その回に任せる。
func (checker *LiveStreamChecker) revertUndelivered(
	ctx context.Context, claimed repository.LiveStreamWatchStateDoc, undelivered []pendingNotice, now time.Time,
) {
	current := claimed
	for range revertAttempts {
		next, changed := current, false
		for _, p := range undelivered {
			if p.field(&current).Equal(*p.field(&claimed)) {
				*p.field(&next) = p.unsent
				changed = true
			}
		}
		if !changed {
			return
		}
		// ほかの回が後の時刻で保存していたら、その時刻より前に戻さない。
		err := checker.replaceState(ctx, current, withSavedAt(next, current, later(current.SavedAt, now)))
		if !errors.Is(err, repository.ErrLiveStreamWatchStateChanged) {
			if err != nil {
				slog.WarnContext(ctx, "failed to record undelivered live stream notice", logging.ErrorClassAttrs("watch_state_save_failed", err)...)
			}
			return
		}
		if current, err = checker.readState(ctx); err != nil {
			return // readState がログに残している
		}
	}
	slog.WarnContext(ctx, "failed to record undelivered live stream notice: the state kept changing")
}

// pendingNotice は、記録を確保してから送る1通の通知。送れなければ、その異常の記録を unsent に戻す。
type pendingNotice struct {
	field   noticeField
	message string
	unsent  repository.LiveStreamWatchNotice
}

// withSavedAt は、記録を保存する時刻を決める。異常の記録がなければ空にし、変わったときと、異常が続く間の一定時間ごとに進める。
func withSavedAt(state, saved repository.LiveStreamWatchStateDoc, now time.Time) repository.LiveStreamWatchStateDoc {
	switch {
	case isEmpty(state.Problem) && isEmpty(state.CheckFailure):
		state.SavedAt = time.Time{}
	case !state.Problem.Equal(saved.Problem) || !state.CheckFailure.Equal(saved.CheckFailure) ||
		saved.SavedAt.IsZero() || now.Sub(saved.SavedAt) >= stateRefreshInterval:
		state.SavedAt = now
	default:
		state.SavedAt = saved.SavedAt
	}
	return state
}

// later は a と b のうち遅いほうを返す。
func later(a, b time.Time) time.Time {
	if a.After(b) {
		return a
	}
	return b
}

// reportWithBrokenRecord は、矛盾した記録を新しい記録で置き換え、異常があればすぐに知らせる。次の回からは通常の間隔に戻す。
func (checker *LiveStreamChecker) reportWithBrokenRecord(
	ctx context.Context, saved repository.LiveStreamWatchStateDoc, result CheckResult, now time.Time,
) {
	if result.problem == problemNone {
		if err := checker.replaceState(ctx, saved, repository.LiveStreamWatchStateDoc{}); err != nil && !errors.Is(err, repository.ErrLiveStreamWatchStateChanged) {
			slog.WarnContext(ctx, "failed to discard inconsistent live stream watch state", logging.ErrorClassAttrs("watch_state_save_failed", err)...)
		}
		return
	}
	state := repository.LiveStreamWatchStateDoc{SavedAt: now}
	notice := notified(repository.LiveStreamWatchNotice{Since: now}, result, now)
	if result.problem == problemCheckFailed {
		state.CheckFailure = notice
	} else {
		state.Problem = notice
	}
	err := checker.replaceState(ctx, saved, state)
	if errors.Is(err, repository.ErrLiveStreamWatchStateChanged) {
		return // ほかの回が先に記録を作り直した
	}
	if !checker.sendToOwner(ctx, unrecordedMessage(result)) && err == nil {
		// 送れなかったので、矛盾した記録に戻し、次の回にもう一度すぐ知らせる。
		if err := checker.replaceState(ctx, state, saved); err != nil {
			slog.WarnContext(ctx, "failed to record undelivered live stream notice", logging.ErrorClassAttrs("watch_state_save_failed", err)...)
		}
	}
}

// noticeField は、記録のうち1つの異常の欄を選ぶ。
type noticeField func(*repository.LiveStreamWatchStateDoc) *repository.LiveStreamWatchNotice

func problemField(s *repository.LiveStreamWatchStateDoc) *repository.LiveStreamWatchNotice {
	return &s.Problem
}

func checkFailureField(s *repository.LiveStreamWatchStateDoc) *repository.LiveStreamWatchNotice {
	return &s.CheckFailure
}

// trackProblem は続いている異常を記録し、時期が来ていれば知らせる通知を pending に足す。
// この回に始まった異常なら true を返す。
func trackProblem(
	state *repository.LiveStreamWatchStateDoc, field noticeField, pending *[]pendingNotice,
	confirm time.Duration, result CheckResult, now time.Time,
) bool {
	notice := field(state)
	if notice.Since.IsZero() {
		notice.Since = now
		return true
	}
	if noticeDue(*notice, confirm, result, now) {
		next := notified(*notice, result, now)
		*pending = append(*pending, pendingNotice{field: field, message: problemMessage(*notice, next, result, now), unsent: *notice})
		*notice = next
	}
	return false
}

// trackRecovery は、異常がなくなった記録を消す。異常を知らせていたときは message を pending に足す。
func trackRecovery(state *repository.LiveStreamWatchStateDoc, field noticeField, pending *[]pendingNotice, message string) {
	notice := field(state)
	if notice.Count > 0 {
		*pending = append(*pending, pendingNotice{field: field, message: message, unsent: *notice})
	}
	*notice = repository.LiveStreamWatchNotice{}
}

func isEmpty(notice repository.LiveStreamWatchNotice) bool {
	return notice.Since.IsZero() && notice.LastNotifiedAt.IsZero() && notice.Count == 0
}

// isConsistent は、この監視が保存しうる記録かを返す。未来の時刻などをそのまま使うと、その時刻まで知らせなくなる。
func isConsistent(state repository.LiveStreamWatchStateDoc, now time.Time) bool {
	limit := now.Add(clockSkewTolerance)
	for _, notice := range []repository.LiveStreamWatchNotice{state.Problem, state.CheckFailure} {
		if isEmpty(notice) {
			continue
		}
		if notice.Since.IsZero() || notice.Since.After(limit) || notice.LastNotifiedAt.After(limit) || notice.Count < 0 {
			return false
		}
		if (notice.Count == 0) != notice.LastNotifiedAt.IsZero() {
			return false
		}
		if notice.Count > 0 && notice.LastNotifiedAt.Before(notice.Since) {
			return false
		}
	}
	hasNotice := !isEmpty(state.Problem) || !isEmpty(state.CheckFailure)
	return !state.SavedAt.After(limit) && hasNotice != state.SavedAt.IsZero()
}

func noticeDue(notice repository.LiveStreamWatchNotice, confirm time.Duration, result CheckResult, now time.Time) bool {
	if notice.Count == 0 {
		return now.Sub(notice.Since) >= confirm
	}
	interval := summaryInterval(notice.Count)
	if notice.NotifiedKind != string(result.problem) {
		// 間隔が延びたあとでも、品質の低下から停止に変わったことなどは早めに知らせる。
		// 種類が行き来しても通知が続かないよう、最初の間隔は空ける。
		interval = firstSummaryInterval
	}
	return now.Sub(notice.LastNotifiedAt) >= interval
}

// notified は、result を now に知らせたあとの記録を返す。
func notified(notice repository.LiveStreamWatchNotice, result CheckResult, now time.Time) repository.LiveStreamWatchNotice {
	if notice.NotifiedKind != string(result.problem) {
		notice.NotifiedKind = string(result.problem)
		notice.Count = 0
	}
	notice.Count++
	notice.LastNotifiedAt = now
	return notice
}

// summaryInterval は、count 回知らせたあと次のまとめまでに空ける長さを返す。
func summaryInterval(count int) time.Duration {
	interval := firstSummaryInterval
	for i := 1; i < count && interval < maxSummaryInterval; i++ {
		interval *= 2
	}
	return min(interval, maxSummaryInterval)
}

// 通知の文は、スマホの通知で先頭しか見えなくても何が起きたか分かるよう、どれも監視結果の内容から始める。

func problemMessage(notice, next repository.LiveStreamWatchNotice, result CheckResult, now time.Time) string {
	subject := "異常"
	if result.problem == problemCheckFailed {
		subject = "確認の失敗"
	}
	interval := formatInterval(summaryInterval(next.Count))
	schedule := fmt.Sprintf("続く場合、次は約%s後に知らせます。", interval)
	if notice.Count == 0 {
		schedule = fmt.Sprintf("続く間は間隔を空けて（次は約%s後）、直ったら1回知らせます。", interval)
	}
	return fmt.Sprintf("配信監視: %s。%sが%s続いています（%sから）。%s%s",
		result.description, subject, formatDuration(now.Sub(notice.Since)), formatJST(notice.Since), schedule, errorLine(result.err))
}

func unrecordedMessage(result CheckResult) string {
	return fmt.Sprintf("配信監視: %s。監視の記録を使えないため、続いた時間を確かめずに知らせています。記録できるまで、確認のたびに届くことがあります。%s",
		result.description, errorLine(result.err))
}

func recoveryMessage(notice repository.LiveStreamWatchNotice, now time.Time) string {
	return fmt.Sprintf("配信監視: 正常に戻りました。異常が続いていた時間は%sです（%sから%sまで）。",
		formatDuration(now.Sub(notice.Since)), formatJST(notice.Since), formatJST(now))
}

func checkResumedMessage(notice repository.LiveStreamWatchNotice, result CheckResult, now time.Time) string {
	current := "配信は正常です"
	if result.problem != problemNone {
		current = result.description
	}
	return fmt.Sprintf("配信監視: 監視を再開しました。%s。確認できなかった時間は%sです（%sから%sまで）。",
		current, formatDuration(now.Sub(notice.Since)), formatJST(notice.Since), formatJST(now))
}

// errorLine は、失敗した処理の名前と、エラーの種類・コードだけを書く。原因の本文は書かない。
func errorLine(err error) string {
	if err == nil {
		return ""
	}
	var details []string
	for _, attr := range logging.ErrorAttrs(err) {
		details = append(details, fmt.Sprint(attr))
	}
	return fmt.Sprintf("\n最新のエラー: %s（%s）", err.Error(), strings.Join(details, " "))
}

func formatDuration(d time.Duration) string {
	if d < time.Minute {
		return "1分未満"
	}
	return timeutil.DurationToString(d)
}

func formatJST(t time.Time) string {
	return t.In(timeutil.JapanLocation()).Format("1/2 15:04")
}

func formatInterval(d time.Duration) string {
	if d < time.Hour {
		return fmt.Sprintf("%d分", int(d.Minutes()))
	}
	return fmt.Sprintf("%d時間", int(d.Hours()))
}

func (checker *LiveStreamChecker) sendToOwner(ctx context.Context, message string) bool {
	if deadline, ok := ctx.Deadline(); ok {
		var cancel context.CancelFunc
		ctx, cancel = context.WithDeadline(ctx, deadline.Add(-stateSaveReserve))
		defer cancel()
	}
	if err := checker.alertOwnerBot.SendMessage(ctx, message); err != nil {
		slog.ErrorContext(ctx, "failed to send message to owner", logging.ErrorClassAttrs("delivery_failed", err)...)
		return false
	}
	return true
}

func (checker *LiveStreamChecker) readState(ctx context.Context) (repository.LiveStreamWatchStateDoc, error) {
	ctx, cancel := context.WithTimeout(ctx, stateTimeout)
	defer cancel()
	state, err := checker.repository.ReadLiveStreamWatchState(ctx)
	if err != nil {
		slog.WarnContext(ctx, "failed to read live stream watch state", logging.ErrorClassAttrs("watch_state_read_failed", err)...)
		return repository.LiveStreamWatchStateDoc{}, fmt.Errorf("read live stream watch state: %w", err)
	}
	return state, nil
}

func (checker *LiveStreamChecker) replaceState(ctx context.Context, expected, next repository.LiveStreamWatchStateDoc) error {
	ctx, cancel := context.WithTimeout(ctx, stateTimeout)
	defer cancel()
	if err := checker.repository.ReplaceLiveStreamWatchState(ctx, expected, next); err != nil {
		if !errors.Is(err, repository.ErrLiveStreamWatchStateChanged) {
			slog.WarnContext(ctx, "failed to save live stream watch state", logging.ErrorClassAttrs("watch_state_save_failed", err)...)
		}
		return fmt.Errorf("replace live stream watch state: %w", err)
	}
	return nil
}
