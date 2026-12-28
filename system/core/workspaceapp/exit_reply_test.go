package workspaceapp

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"cloud.google.com/go/firestore"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"app.modules/core/i18n"
	"app.modules/core/repository"
	mock_repository "app.modules/core/repository/mocks"
	"app.modules/core/timeutil"
	"app.modules/core/youtubebot"
)

const (
	exitReplyOnlySelf = "UC_exit_a" // 自動退室 0x8b（出さない）、自分で退室 0xe2（出す）
	exitReplyOnlyAuto = "UC_exit_c" // 自動退室 0x06（出す）、自分で退室 0xf9（出さない）
	exitReplyNeither  = "UC_exit_e" // 自動退室 0xe3、自分で退室 0x49
	exitReplyBoth     = "UC_exit_f" // 自動退室 0x36、自分で退室 0x1a
)

// 固定の値で確かめ、比べている間に出す人が入れ替わらないようにする。
// 集計の SQL（docs/development/exit-reply-comparison.md）も同じ組になる。
func TestExitReplyComparisonGroupsAreFixed(t *testing.T) {
	for userID, want := range map[string][2]bool{
		exitReplyOnlySelf: {false, true},
		exitReplyOnlyAuto: {true, false},
		exitReplyNeither:  {false, false},
		exitReplyBoth:     {true, true},
	} {
		assert.Equal(t, want, [2]bool{autoExitReplyComparison.shows(userID), selfExitReplyComparison.shows(userID)}, userID)
	}
}

// 3つの分け方（自動退室・自分で退室・初めての発言への案内）が互いに独立なら、8通りの組がほぼ同じ人数になる。
func TestExitReplyComparisonsAreIndependent(t *testing.T) {
	const users = 16000
	counts := map[[3]bool]int{}
	for i := range users {
		id := fmt.Sprintf("UC_split_%05d", i)
		counts[[3]bool{autoExitReplyComparison.shows(id), selfExitReplyComparison.shows(id), firstChatWelcomeTarget(id)}]++
	}
	require.Len(t, counts, 8)
	for group, count := range counts {
		assert.InDelta(t, users/8, count, users/8*0.1, "%v", group)
	}
}

func TestAutoExitReply(t *testing.T) {
	require.NoError(t, i18n.LoadLocaleFolderFS())
	for _, tt := range []struct {
		userID   string
		isMember bool
		want     string
	}{
		{exitReplyOnlyAuto, false, "@かに さんは時間になったので、自動で退室しました🚪（+ 120分、12番席）続けるときは「!in」で入り直せます"},
		{exitReplyOnlyAuto, true, "@かに さんは時間になったので、自動で退室しました🚪（+ 120分、VIP12番席）続けるときは「/in」で入り直せます"},
		{exitReplyOnlySelf, false, "@かに さんが退室しました🚪 （+ 120分、12番席）"},
	} {
		seat := repository.SeatDoc{SeatID: 12, UserID: tt.userID, UserDisplayName: "かに"}
		assert.Equal(t, tt.want, autoExitReply(seat, tt.isMember, 120*60+59))
	}
}

func TestSelfExitReply(t *testing.T) {
	require.NoError(t, i18n.LoadLocaleFolderFS())
	jst := timeutil.JapanLocation()
	exitDate := time.Date(2026, 12, 26, 15, 0, 0, 0, jst)
	afterMidnight := time.Date(2026, 12, 26, 0, 30, 0, 0, jst)
	yesterday := exitDate.AddDate(0, 0, -1)
	const base = "@かに さんが退室しました🚪（+ 45分、12番席）"

	for _, tt := range []struct {
		name     string
		userID   string
		exitDate time.Time
		before   repository.UserDoc
		want     string
	}{
		{
			name: "2日以上続けて来ている", exitDate: exitDate,
			before: repository.UserDoc{TotalStudySec: 52*3600 - 45*60, DailyTotalStudySec: 45 * 60, LastExited: exitDate.Add(-2 * time.Hour), IsContinuousActive: true, CurrentActivityStateStarted: exitDate.AddDate(0, 0, -2)},
			want:   base + "今日の合計 1時間30分・累計 52時間・連続3日目",
		},
		{
			name: "ちょうどの時間でなければ、累計も分まで出す", exitDate: exitDate,
			before: repository.UserDoc{TotalStudySec: 52*3600 - 35*60, LastExited: yesterday, IsContinuousActive: true, CurrentActivityStateStarted: yesterday},
			want:   base + "今日の合計 45分・累計 52時間10分・連続2日目",
		},
		{
			name: "連続1日目は累計まで", exitDate: exitDate,
			before: repository.UserDoc{TotalStudySec: 3600, LastExited: exitDate.AddDate(0, 0, -9), IsContinuousActive: true, CurrentActivityStateStarted: exitDate.Add(-time.Hour)},
			want:   base + "今日の合計 45分・累計 1時間45分",
		},
		{
			name: "連続の状態が記録されていなければ累計まで", exitDate: exitDate,
			before: repository.UserDoc{TotalStudySec: 3600, LastExited: yesterday, CurrentActivityStateStarted: exitDate.AddDate(0, 0, -5)},
			want:   base + "今日の合計 45分・累計 1時間45分",
		},
		{
			name: "初めての退室は今日の合計だけ", exitDate: exitDate,
			before: repository.UserDoc{IsContinuousActive: true, CurrentActivityStateStarted: exitDate.Add(-time.Hour)},
			want:   base + "今日の合計 45分",
		},
		{
			name: "0時をまたいだ作業は、今日の合計に0時からの分だけを入れ、前の日の分を持ち越さない", exitDate: afterMidnight,
			before: repository.UserDoc{TotalStudySec: 3600, DailyTotalStudySec: 3600, LastExited: afterMidnight.Add(-3 * time.Hour), IsContinuousActive: true, CurrentActivityStateStarted: afterMidnight.Add(-4 * time.Hour)},
			want:   base + "今日の合計 30分・累計 1時間45分・連続2日目",
		},
		{
			name: "初めての退室が0時をまたいでも、今日の合計だけ", exitDate: afterMidnight,
			before: repository.UserDoc{IsContinuousActive: true, CurrentActivityStateStarted: afterMidnight.Add(-45 * time.Minute)},
			want:   base + "今日の合計 30分",
		},
		{
			name: "出さない組には元の文", exitDate: exitDate, userID: exitReplyOnlyAuto,
			before: repository.UserDoc{TotalStudySec: 3600, LastExited: yesterday, IsContinuousActive: true, CurrentActivityStateStarted: yesterday},
			want:   "@かに さんが退室しました🚪 （+ 45分、12番席）",
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			userID := tt.userID
			if userID == "" {
				userID = exitReplyOnlySelf
			}
			startedAt := tt.exitDate.Add(-45 * time.Minute)
			seat := repository.SeatDoc{SeatID: 12, UserID: userID, State: repository.WorkState, EnteredAt: startedAt, CurrentStateStartedAt: startedAt}

			assert.Equal(t, tt.want, selfExitReply("かに", tt.before, seat, false, tt.exitDate, tt.exitDate))
		})
	}
}

// 1投稿に収まらないほど表示名が長いときは、途中で切らずに元の短い文を返す。
func TestExitRepliesFallBackWhenTooLong(t *testing.T) {
	require.NoError(t, i18n.LoadLocaleFolderFS())
	name := strings.Repeat("名", 160)
	seat := repository.SeatDoc{SeatID: 12, UserID: exitReplyBoth, UserDisplayName: name, State: repository.WorkState}
	want := "@" + name + " さんが退室しました🚪 （+ 0分、12番席）"
	now := time.Date(2026, 12, 26, 15, 0, 0, 0, timeutil.JapanLocation())
	seat.CurrentStateStartedAt = now

	assert.Equal(t, want, autoExitReply(seat, false, 0))
	before := repository.UserDoc{TotalStudySec: 100 * 3600, LastExited: now.AddDate(0, 0, -1), IsContinuousActive: true, CurrentActivityStateStarted: now.AddDate(0, 0, -30)}
	assert.Equal(t, want, selfExitReply(name, before, seat, false, now, now))
}

type exitReplyChat struct {
	youtubebot.LiveChatBot
	messages []string
}

func (c *exitReplyChat) PostMessage(_ context.Context, message string) error {
	c.messages = append(c.messages, message)
	return nil
}

// newExitReplyApp は、attempts 回試すトランザクションで、1人が座っている席を返す App を作る。
// 退室の読み取りの回数（利用者1回・席の検索）を固定し、返事のための読み取りが増えれば失敗する。
func newExitReplyApp(t *testing.T, attempts int, commitErr error) (*WorkspaceApp, *exitReplyChat) {
	t.Helper()
	require.NoError(t, i18n.LoadLocaleFolderFS())
	now := time.Date(2026, 12, 26, 15, 0, 0, 0, timeutil.JapanLocation())
	seat := repository.SeatDoc{
		SeatID: 12, UserID: exitReplyBoth, UserDisplayName: "かに", State: repository.WorkState, Until: now.Add(-time.Second),
		EnteredAt: now.Add(-45 * time.Minute), CurrentStateStartedAt: now.Add(-45 * time.Minute), CurrentSegmentStartedAt: now.Add(-45 * time.Minute),
	}
	user := repository.UserDoc{TotalStudySec: 3600, LastExited: now.AddDate(0, 0, -1), IsContinuousActive: true, CurrentActivityStateStarted: now.AddDate(0, 0, -1)}

	ctrl := gomock.NewController(t)
	client := mock_repository.NewMockDBClient(ctrl)
	client.EXPECT().RunTransaction(gomock.Any(), gomock.Any()).DoAndReturn(
		func(ctx context.Context, f func(context.Context, *firestore.Transaction) error, _ ...firestore.TransactionOption) error {
			for range attempts {
				if err := f(ctx, &firestore.Transaction{}); err != nil {
					return err
				}
			}
			return commitErr
		})
	db := mock_repository.NewMockRepository(ctrl)
	db.EXPECT().FirestoreClient().Return(client)
	db.EXPECT().ReadUser(gomock.Any(), gomock.Any(), exitReplyBoth).Return(user, nil).Times(attempts)
	db.EXPECT().ReadSeatsExpiredUntil(gomock.Any(), gomock.Any(), false).Return([]repository.SeatDoc{seat}, nil).AnyTimes()
	db.EXPECT().ReadSeat(gomock.Any(), gomock.Any(), 12, false).Return(seat, nil).AnyTimes()
	db.EXPECT().ReadSeatWithUserID(gomock.Any(), gomock.Any(), exitReplyBoth, false).Return(seat, nil).AnyTimes()
	db.EXPECT().ReadSeatWithUserID(gomock.Any(), gomock.Any(), exitReplyBoth, true).Return(repository.SeatDoc{}, status.Error(codes.NotFound, "")).AnyTimes()
	db.EXPECT().ReadWorkStateSegmentsBySessionID(gomock.Any(), gomock.Any()).Return(nil, nil).Times(attempts)
	db.EXPECT().DeleteSeat(gomock.Any(), gomock.Any(), 12, false).Return(nil).Times(attempts)
	db.EXPECT().CreateUserActivityDoc(gomock.Any(), gomock.Any(), gomock.Any()).Return(nil).Times(attempts)
	db.EXPECT().CreateWorkSegmentDoc(gomock.Any(), gomock.Any(), gomock.Any()).Return(nil).Times(attempts)
	db.EXPECT().UpdateUserLastExitedDate(gomock.Any(), exitReplyBoth, now).Return(nil).Times(attempts)
	db.EXPECT().UpdateUserTotalTime(gomock.Any(), exitReplyBoth, 3600+45*60, 45*60).Return(nil).Times(attempts)

	chat := &exitReplyChat{}
	app := &WorkspaceApp{
		Repository: db, LiveChatBot: chat, alertOwnerBot: &spyMessageBot{}, Configs: &Configs{},
		nowFunc: func() time.Time { return now },
	}
	app.SetProcessedUser(exitReplyBoth, "かに", "", false, false, false)
	return app, chat
}

// 返事は確定した試行の値で1回だけ出し、取り消されたときは退室したと言わない。
func TestExitRepliesFollowTransactionResult(t *testing.T) {
	const (
		self = "@かに さんが退室しました🚪（+ 45分、12番席）今日の合計 45分・累計 1時間45分・連続2日目"
		auto = "@かに さんは時間になったので、自動で退室しました🚪（+ 45分、12番席）続けるときは「!in」で入り直せます"
		old  = "@かに さんが退室しました🚪 （+ 45分、12番席）"
	)
	errCommit := errors.New("synthetic commit failure")
	out := func(app *WorkspaceApp) error { return app.Out(t.Context()) }
	seatReduction := func(app *WorkspaceApp) error { return app.exitBeyondLimit(t.Context(), 1, false) }
	autoExit := func(app *WorkspaceApp) error {
		err := app.OrganizeDBAutoExit(t.Context(), false)
		app.PostOrganizeReplies(t.Context())
		return err
	}
	for _, tt := range []struct {
		name      string
		run       func(app *WorkspaceApp) error
		attempts  int
		commitErr error
		wantErr   error
		want      []string
	}{
		{"自分で退室", out, 1, nil, nil, []string{self}},
		{"自分で退室・再試行", out, 2, nil, nil, []string{self}},
		{"自分で退室・確定に失敗", out, 1, errCommit, errCommit, []string{"@かに さん、エラーが発生しました。もう一度試してみてください🔄"}},
		{"自動退室", autoExit, 1, nil, nil, []string{auto}},
		{"自動退室・再試行", autoExit, 2, nil, nil, []string{auto}},
		{"自動退室・確定に失敗", autoExit, 1, errCommit, nil, nil},
		{"席数の削減による退室は元の文", seatReduction, 1, nil, nil, []string{old}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			app, chat := newExitReplyApp(t, tt.attempts, tt.commitErr)

			require.ErrorIs(t, tt.run(app), tt.wantErr)

			assert.Equal(t, tt.want, chat.messages)
		})
	}
}

// 記録した退室の時刻が時計のずれで翌日になっても、!info と同じく、今の日付で見せる。
func TestSelfExitReplyUsesTodayWhenRecordedExitIsTomorrow(t *testing.T) {
	require.NoError(t, i18n.LoadLocaleFolderFS())
	midnight := time.Date(2026, 12, 26, 0, 0, 0, 0, timeutil.JapanLocation())
	exitDate, now := midnight.Add(30*time.Second), midnight.Add(-10*time.Second)
	seat := repository.SeatDoc{SeatID: 12, UserID: exitReplyOnlySelf, State: repository.WorkState, CurrentStateStartedAt: exitDate, CumulativeWorkSec: 3600}
	before := repository.UserDoc{TotalStudySec: 3600, LastEntered: exitDate, LastExited: midnight.Add(-3 * time.Hour), IsContinuousActive: true, CurrentActivityStateStarted: midnight.AddDate(0, 0, -2)}

	assert.Equal(t, "@かに さんが退室しました🚪（+ 60分、12番席）今日の合計 0分・累計 2時間・連続2日目", selfExitReply("かに", before, seat, false, exitDate, now))
}
