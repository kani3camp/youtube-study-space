package workspaceapp

import (
	"crypto/sha256"
	"strings"
	"time"
	"unicode/utf8"

	i18nmsg "app.modules/core/i18n/typed"
	"app.modules/core/repository"
	"app.modules/core/timeutil"
	"app.modules/core/utils"
	"app.modules/core/workspaceapp/presenter"
	"app.modules/core/youtubebot"
)

// exitReplyComparison は、退室の返事の新しい文を、半分の人にだけ出して効果を比べる試しの名前。
// 値は分け方のハッシュに混ぜるので、比べている間は変えない。変えると、出す人が入れ替わる。
type exitReplyComparison string

const (
	autoExitReplyComparison exitReplyComparison = "auto-exit-reply:"
	selfExitReplyComparison exitReplyComparison = "self-exit-reply:"
)

// shows は、利用者 ID（YouTube のチャンネル ID）で、新しい文を出す組かを決める。
// 試しの名前と利用者 ID をつないだ文字列の SHA-256 の、先頭の1バイトが偶数の人に出し、奇数の人には元の文を出す。
// 名前を混ぜるので、2つの試しどうしも、利用者 ID だけで分ける初めての発言への案内（firstChatWelcomeTarget）とも、互いに独立に分かれる。
// だれに出したかは保存しない。BigQuery で同じ組を再現して比べる方法は docs/development/exit-reply-comparison.md にある。
//
// 効果を比べるための一時的な分け方。本番に出してから6〜8週間で比べ、全員に出すか元の文に戻すかを決めたら、
// この型と、使わなくなった方の文を外す。
func (c exitReplyComparison) shows(userID string) bool {
	sum := sha256.Sum256([]byte(string(c) + userID))
	return sum[0]%2 == 0
}

// autoExitReply は、退室予定の時刻が来て自動で退室した人への返事を返す。
func autoExitReply(seat repository.SeatDoc, isMemberSeat bool, workedTimeSec int) string {
	seatIDStr := presenter.SeatIDStr(seat.SeatID, isMemberSeat)
	reply := i18nmsg.CommandExit(seat.UserDisplayName, workedTimeSec/60, seatIDStr)
	if !autoExitReplyComparison.shows(seat.UserID) {
		return reply
	}
	inCommand := utils.InCommand
	if isMemberSeat {
		inCommand = utils.MemberInCommand
	}
	return replyWithinOnePost(i18nmsg.CommandExitAuto(seat.UserDisplayName, workedTimeSec/60, seatIDStr, inCommand), reply)
}

// selfExitReply は、自分で退室した人への日本語の返事を返す。今日の合計・累計・連続日数は、退室の直後の !info と同じ値になる。
// before は退室の前の利用者。exitDate は記録した退室の時刻、now は今の時刻で、時計のずれを合わせたときだけ違う（timeNotBefore）。
// 記録と同じ値を exitDate で求め、!info と同じく now を「今日」として見せる。
// 必要な値はすべて退室の処理で読んだものから求め、返事のための読み取りはしない。
func selfExitReply(userDisplayName string, before repository.UserDoc, seat repository.SeatDoc, isMemberSeat bool, exitDate, now time.Time) string {
	addedSec, addedDailySec := workedSecAtExit(seat, exitDate)
	seatIDStr := presenter.SeatIDStr(seat.SeatID, isMemberSeat)
	workedMin := addedSec / 60
	reply := i18nmsg.CommandExit(userDisplayName, workedMin, seatIDStr)
	if !selfExitReplyComparison.shows(seat.UserID) {
		return reply
	}

	after := before
	after.TotalStudySec += addedSec
	after.DailyTotalStudySec = before.DailyTotalStudySecAt(exitDate) + addedDailySec
	after.LastExited = exitDate
	today := exitReplyDuration(after.DailyTotalStudySecAt(now))
	total := exitReplyDuration(after.TotalStudySec)

	streakDays := streakDaysAt(after, false, now)

	var withTotals string
	switch {
	case before.LastExited.IsZero(): // 初めての退室
		withTotals = i18nmsg.CommandExitToday(userDisplayName, workedMin, seatIDStr, today)
	case streakDays < 2:
		withTotals = i18nmsg.CommandExitTotal(userDisplayName, workedMin, seatIDStr, today, total)
	default:
		withTotals = i18nmsg.CommandExitStreak(userDisplayName, workedMin, seatIDStr, today, total, streakDays)
	}
	return replyWithinOnePost(withTotals, reply)
}

// exitReplyDuration は、作業時間を !info と同じ書き方で返す。ちょうどの時間では「0分」を付けない（「52時間」）。
func exitReplyDuration(sec int) string {
	s := timeutil.DurationToString(time.Duration(sec) * time.Second)
	if strings.HasSuffix(s, "時間0分") {
		return strings.TrimSuffix(s, "0分")
	}
	return s
}

// replyWithinOnePost は、reply が1投稿に収まればそれを、収まらなければ短い方の fallback を返す。
// 自動の分割で、文やコマンドが途中で切れないようにする。
func replyWithinOnePost(reply, fallback string) string {
	if utf8.RuneCountInString(reply) > youtubebot.MaxLiveChatMessageLength {
		return fallback
	}
	return reply
}
