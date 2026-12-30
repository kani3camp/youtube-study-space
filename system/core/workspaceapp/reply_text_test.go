package workspaceapp

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"app.modules/core/i18n"
	i18nmsg "app.modules/core/i18n/typed"
	"app.modules/core/repository"
	mock_repository "app.modules/core/repository/mocks"
	"app.modules/core/studyspaceerror"
	"app.modules/core/timeutil"
	mock_youtubebot "app.modules/core/youtubebot/mocks"
)

// 視聴者の発言から返信までを通し、返る文を全文で固定する。文を変えたら want も変え、差分で確かめる。
func TestProcessMessage_ReplyText(t *testing.T) {
	require.NoError(t, i18n.LoadLocaleFolderFS())
	now := time.Date(2026, time.January, 1, 10, 0, 0, 0, timeutil.JapanLocation())
	at := func(m int) time.Time { return now.Add(time.Duration(m) * time.Minute) }
	// 3番席の人。30分前に入室し、until 分後に自動退室する。
	work := func(until int) *repository.SeatDoc {
		return &repository.SeatDoc{
			SeatID: 3, UserID: "u", UserDisplayName: "花子", SessionID: "s", State: repository.WorkState,
			EnteredAt: at(-30), CurrentStateStartedAt: at(-30), CurrentSegmentStartedAt: at(-30), Until: at(until), CurrentStateUntil: at(until),
		}
	}
	// 10分前に休憩を始め、10分後に再開する予定の人。
	rest := func(until int) *repository.SeatDoc {
		s := work(until)
		s.State, s.CurrentStateStartedAt, s.CurrentSegmentStartedAt, s.CurrentStateUntil = repository.BreakState, at(-10), at(-10), at(10)
		return s
	}
	// 使える席を0にして、座れる席が1つもない状態を作る。
	fullRoom := func(app *WorkspaceApp, _ *repository.UserDoc) { app.Configs.Constants.MaxSeats = 0 }
	for _, tc := range []struct {
		msg     string
		seat    *repository.SeatDoc // 発言者の席。モデレーターの発言では、3番席にいる相手の席
		want    string
		mod     bool
		wantErr error
		setup   func(*WorkspaceApp, *repository.UserDoc)
	}{
		{msg: "!in", want: "今は座れる席がありません🙏 しばらくしてから、もう一度お試しください", wantErr: studyspaceerror.ErrNoSeatAvailable, setup: fullRoom},
		{msg: "!0", want: "今は座れる席がありません🙏 しばらくしてから、もう一度お試しください", wantErr: studyspaceerror.ErrNoSeatAvailable, setup: fullRoom},
		{msg: "!change work=", seat: work(60), want: "作業内容をリセットしました🧹（3番席）"},
		{msg: "!in work=", seat: work(60), want: "@A さんは3番席に座っています🪑作業内容をリセットしました🧹（3番席）"},
		{msg: "!5", want: "その番号の席は長時間入室制限のためしばらく使えません。他の空いている席を選ぶか、「!in」で席を指定せずに入室してください⏳"},
		{msg: "!5", seat: work(60), want: "その番号の席は今は使えません。他の空いている席の番号を選ぶか、「!0」で空いている席に移ってください🪑"},
		{msg: "/in", want: "現在メンバーシップ機能は利用できません"},
		{msg: "!out", want: "すでに退室しています🚶"},
		{msg: "!out", want: "すでに退室しています（前回の退室時刻：9時5分）⏰", setup: func(_ *WorkspaceApp, u *repository.UserDoc) { u.LastExited = at(-55) }},
		{msg: "!in order 1", seat: work(60), want: "@A さんは3番席に座っています🪑本日の注文回数が上限（2回）に達しています😔"},
		{msg: "!seat", seat: rest(60), want: "@A さんは3番席で休憩中です☕現在30分入室中、作業時間は0分、自動退室まで残り60分です📊作業再開まで残り10分です⏳"},
		{msg: "!my", want: "記録を見るときは「!info」、設定（ふだんの作業時間など）を変えるときは「!my min 60」のように送ってください📊"},
		{msg: "!my foo", want: "オプションが正しく指定されているか確認してください🙏"},
		{msg: "!my min=", want: "デフォルト作業時間をリセットしました🔄"},
		{msg: "!my color=虹", want: "color=には設定したい色の名前を指定してください（リセット時は空欄）。設定できる色の名前は https://youtube-study-space.notion.site/f4366038a5de4fe1957bfbfa93fd1ebb?v=4dcfe9a135d54615a84083b9dd3d7f5f をご覧ください🎨"},
		{msg: "!change min=", seat: work(60), want: "オプションを指定してください✏️"},
		{msg: "!change min=20", seat: work(60), want: "すでに20分以上入室しているため変更できません。現在の入室時間（30分）より長い時間を指定してください（自動退室まで残り60分）⏱️"},
		{msg: "!change min=5", seat: rest(60), want: "すでに5分以上休憩しているため変更できません。現在の休憩時間（10分）より長い時間を指定してください（作業再開まで残り10分）☕"},
		{msg: "!change 数学", seat: work(0), want: "作業内容を\"数学\"に更新しました✍️（3番席）まもなく自動で退室します。続けるなら !more"},
		{msg: "!break", seat: work(60), want: "作業を始めてから40分間は休憩できません⚠️ 現在30分作業中です"},
		{msg: "!resume", seat: rest(0), want: "自動退室の時刻を過ぎたため再開できません🙏 続ける場合は、自動退室のあとに「!in」で入り直してください"},
		{msg: "!order -", seat: work(60), want: "食器を下げました🍽️"},
		{msg: "!order 紅茶", want: "オプションが正しく指定されているか確認してください🙏"},
		{msg: "!kick 3", want: "@A さんは「!kick」コマンドを使用できません🔒"},
		{msg: "!kick 花子", mod: true, want: "有効な席番号を指定してください🔢"},
		{msg: "!kick 3", mod: true, seat: work(60), want: "3番席の花子さんを退室させます。@花子 さんが退室しました🚪 （+ 30分、3番席）"},
		{msg: "!block 3", mod: true, seat: work(60), want: "3番席の花子さんをブロックします。@花子 さんが退室しました🚪 （+ 30分、3番席）"},
		{msg: "!check 3", mod: true, seat: work(60), want: "情報を送信しました📨"},
		{msg: "!check 3", mod: true, want: "その番号の席は誰も使用していません🪑"},
	} {
		t.Run(tc.msg, func(t *testing.T) {
			ctrl := gomock.NewController(t)
			db, chat, user := mock_repository.NewMockRepository(ctrl), mock_youtubebot.NewMockLiveChatBot(ctrl), repository.UserDoc{}
			app := &WorkspaceApp{
				Repository: db, LiveChatBot: chat, nowFunc: func() time.Time { return now },
				alertOwnerBot: &spyMessageBot{}, logModeratorsBot: &spyMessageBot{}, SortedMenuItems: []repository.MenuDoc{{Code: "tea", Name: "紅茶"}},
				Configs: &Configs{Constants: repository.ConstantsConfigDoc{
					MaxSeats: 10, MinWorkTimeMin: 5, MaxWorkTimeMin: 360,
					MinBreakDurationMin: 5, MaxBreakDurationMin: 60, MinBreakIntervalMin: 40, MaxDailyOrderCount: 2,
				}},
			}
			if tc.setup != nil {
				tc.setup(app, &user)
			}
			seat, seatErr := repository.SeatDoc{}, status.Error(codes.NotFound, "")
			if tc.seat != nil {
				seat, seatErr = *tc.seat, nil
			}
			x, e := gomock.Any(), db.EXPECT()
			e.FirestoreClient().Return(retryingDBClient(ctrl, 1, nil)).AnyTimes()
			e.ReadUser(x, x, x).Return(user, nil).AnyTimes()
			e.ReadSystemConstantsConfig(x, x).Return(app.Configs.Constants, nil).AnyTimes()
			e.ReadSeat(x, x, x, x).Return(seat, seatErr).AnyTimes()
			e.ReadSeatWithUserID(x, x, x, false).Return(seat, seatErr).AnyTimes()
			e.ReadSeatWithUserID(x, x, x, true).Return(repository.SeatDoc{}, status.Error(codes.NotFound, "")).AnyTimes()
			e.ReadSeatLimitsWHITEListWithSeatIDAndUserID(x, x, x, x).Return(nil, nil).AnyTimes()
			e.ReadSeatLimitsBLACKListWithSeatIDAndUserID(x, 5, x, x).Return([]repository.SeatLimitDoc{{Until: at(60)}}, nil).AnyTimes()
			e.ReadWorkStateSegmentsBySessionID(x, x).Return(nil, nil).AnyTimes()
			e.ReadWorkSegmentsEndedBetween(x, x, x, x, x, x).Return(nil, nil).AnyTimes()
			e.CountUserOrdersOfTheDay(x, x, x).Return(int64(2), nil).AnyTimes()
			e.ReadGeneralSeats(x).Return(nil, nil).AnyTimes()
			e.UpdateSeat(x, x, x, x).Return(nil).AnyTimes()
			e.DeleteSeat(x, x, x, x).Return(nil).AnyTimes()
			e.CreateWorkSegmentDoc(x, x, x).Return(nil).AnyTimes()
			e.CreateUserActivityDoc(x, x, x).Return(nil).AnyTimes()
			e.UpdateUserLastExitedDate(x, x, x).Return(nil).AnyTimes()
			e.UpdateUserTotalTime(x, x, x, x).Return(nil).AnyTimes()
			e.UpdateUserDefaultStudyMin(x, x, x).Return(nil).AnyTimes()
			chat.EXPECT().BanUser(x, x).Return(nil).AnyTimes()
			var got string
			chat.EXPECT().PostMessage(x, x).DoAndReturn(func(_ context.Context, m string) error { got += m; return nil }).AnyTimes()

			err := app.ProcessMessage(context.Background(), NGWordConfig{}, tc.msg, "viewer", "A", "", tc.mod, false, false)
			require.ErrorIs(t, err, tc.wantErr)

			want := tc.want
			if !strings.HasPrefix(want, "@") {
				want = "@A さん、" + want
			}
			assert.Equal(t, want, got)
		})
	}
	// ここまでの条件だけでは出せない文は、生成された関数で固定する。
	assert.Equal(t, "@A さん、3番席の利用者が入れ替わったため、!kickは実行しませんでした。席を確かめてから、もう一度入力してください🪑", i18nmsg.CommandSeatChanged("A", "3", "!kick"))
	assert.Equal(t, "@A さん、処理が遅れて席の人が替わっている可能性があるため、「!kick」は実行しませんでした。対象の席を確認してから、もう一度送ってください🙏", i18nmsg.CommandDelayedTarget("A", "!kick"))
	assert.Equal(t, "@A さんが3番席での入室時間の一時上限に達したため、席を移動します💨", i18nmsg.OthersForceMove("A", "3"))
	assert.Equal(t, "マイページはこちらです📊 URL", i18nmsg.CommandMyPageEntryAnonymous("URL"))
	assert.Equal(t, "自動退室までの時間は現在時刻から360分後までしか設定できません。現在30分入室中、自動退室まで残り60分です⏱️", i18nmsg.CommandChangeWorkDurationAfter(360, 30, 60))
}
