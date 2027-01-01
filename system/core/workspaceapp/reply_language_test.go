package workspaceapp

import (
	"context"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"cloud.google.com/go/firestore"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"app.modules/core/i18n"
	i18nmsg "app.modules/core/i18n/typed"
	"app.modules/core/replylang"
	"app.modules/core/repository"
	mock_repository "app.modules/core/repository/mocks"
	"app.modules/core/timeutil"
	"app.modules/core/utils"
	"app.modules/core/workspaceapp/presenter"
	mock_youtubebot "app.modules/core/youtubebot/mocks"
)

// replyLanguageHarness は、言葉に合わせて返事をする Bot を、偽の席と時計で動かす。一般席は 1〜3 番、メンバー席は 1〜2 番。
type replyLanguageHarness struct {
	app   *WorkspaceApp
	repo  *fakeSeatRepository
	now   time.Time
	posts []string
	// betweenAttempts は、トランザクションを2回試すときに、1回目の後で1回だけ呼ぶ。nil なら1回だけ試す。
	betweenAttempts func()
}

func newReplyLanguageHarness(t *testing.T) *replyLanguageHarness {
	t.Helper()
	require.NoError(t, i18n.LoadLocaleFolderFS())
	ctrl := gomock.NewController(t)
	constants := repository.ConstantsConfigDoc{
		YoutubeMembershipEnabled: true, MaxSeats: 3, MemberMaxSeats: 2, MaxDailyOrderCount: 5,
		MinWorkTimeMin: 5, MaxWorkTimeMin: 360, DefaultWorkTimeMin: 120, MinBreakDurationMin: 5, MaxBreakDurationMin: 60,
	}
	h := &replyLanguageHarness{now: time.Date(2026, time.January, 1, 10, 0, 0, 0, timeutil.JapanLocation())}
	db := mock_repository.NewMockDBClient(ctrl)
	db.EXPECT().RunTransaction(gomock.Any(), gomock.Any()).DoAndReturn(
		func(ctx context.Context, f func(context.Context, *firestore.Transaction) error, _ ...firestore.TransactionOption) error {
			err := f(ctx, &firestore.Transaction{})
			if between := h.betweenAttempts; between != nil {
				h.betweenAttempts = nil
				between()
				err = f(ctx, &firestore.Transaction{})
			}
			return err
		}).AnyTimes()
	h.repo = &fakeSeatRepository{
		db: db, constants: constants,
		users: map[string]repository.UserDoc{"u": {IsContinuousActive: true, LastEntered: h.now.Add(-24 * time.Hour)}},
		seats: map[bool]map[int]repository.SeatDoc{false: {}, true: {}},
	}
	bot := mock_youtubebot.NewMockLiveChatBot(ctrl)
	bot.EXPECT().PostMessage(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, message string) error {
		h.posts = append(h.posts, message)
		return nil
	}).AnyTimes()
	h.app = &WorkspaceApp{
		Configs:         &Configs{Constants: constants, LiveChatBotChannelID: testBotChannelID},
		Repository:      h.repo,
		LiveChatBot:     bot,
		alertOwnerBot:   &spyMessageBot{},
		SortedMenuItems: []repository.MenuDoc{{Code: "tea", Name: "紅茶"}},
		nowFunc:         func() time.Time { return h.now },
	}
	h.app.StartReplyLanguage(t.Context(), func(string) string { return "" })
	return h
}

// sit は、本人を30分前から一般席に座らせる。90分後に自動で退室する。
func (h *replyLanguageHarness) sit(seatID int, workName string) {
	h.repo.seats[false][seatID] = repository.SeatDoc{
		SeatID: seatID, UserID: "u", UserDisplayName: "A", SessionID: "s", WorkName: workName, State: repository.WorkState,
		EnteredAt: h.now.Add(-30 * time.Minute), CurrentStateStartedAt: h.now.Add(-30 * time.Minute), CurrentSegmentStartedAt: h.now.Add(-30 * time.Minute),
		Until: h.now.Add(90 * time.Minute), CurrentStateUntil: h.now.Add(90 * time.Minute),
	}
}

func (h *replyLanguageHarness) updateSeat(seatID int, update func(seat *repository.SeatDoc)) {
	seat := h.repo.seats[false][seatID]
	update(&seat)
	h.repo.seats[false][seatID] = seat
}

// occupy は、ほかの人を一般席に座らせる。
func (h *replyLanguageHarness) occupy(seatIDs ...int) {
	for _, id := range seatIDs {
		h.repo.seats[false][id] = repository.SeatDoc{SeatID: id, UserID: "other"}
	}
}

func (h *replyLanguageHarness) send(ctx context.Context, message string, isMember bool) ([]string, error) {
	h.posts = nil
	err := h.app.ProcessMessage(ctx, NGWordConfig{}, message, "u", "A", "", false, false, isMember)
	return h.posts, err
}

// 本人の入室・席の移動・退室と、入れなかったときの返事の全文。書いた言葉か、今の席の作業名の言語で返す。
func TestReplyLanguage_FullText(t *testing.T) {
	free2 := func(h *replyLanguageHarness) { h.occupy(1, 3) } // 空いている一般席は2番だけ
	sit := func(workName string, more ...func(h *replyLanguageHarness)) func(h *replyLanguageHarness) {
		return func(h *replyLanguageHarness) {
			h.sit(1, workName)
			for _, f := range more {
				f(h)
			}
		}
	}
	firstEntry := func(h *replyLanguageHarness) {
		free2(h)
		h.repo.users["u"] = repository.UserDoc{IsContinuousActive: true}
	}
	due := func(h *replyLanguageHarness) {
		h.updateSeat(1, func(seat *repository.SeatDoc) { seat.Until, seat.CurrentStateUntil = h.now, h.now })
	}
	// 入室時刻を少し先にして、入室から数えた300分が、現在から数えた上限の300分を超えるようにする。
	tooLong := func(h *replyLanguageHarness) {
		h.app.Configs.Constants.MaxWorkTimeMin = 300
		h.updateSeat(1, func(seat *repository.SeatDoc) { seat.EnteredAt = h.now.Add(time.Minute) })
	}
	limited := func(h *replyLanguageHarness) { h.app.Repository = seatLimitedRepository{h.repo} }
	noOrders := func(h *replyLanguageHarness) { h.app.Configs.Constants.MaxDailyOrderCount = 0 }

	for _, tc := range []struct {
		name, message, want string
		setup               func(h *replyLanguageHarness)
		member, wantErr     bool
	}{
		// 入室
		{name: "入室", message: "!in 寫作業", setup: free2, want: "@A 開始工作了🔥（工作內容：「寫作業」，最長120分鐘，2號座位）"},
		{name: "入室", message: "!in 수학", setup: free2, want: `@A 님이 작업을 시작했습니다🔥 (작업 내용: "수학", 최대 120분, 2번 좌석)`},
		{name: "席番号の直後の作業名", message: "!2독서", want: `@A 님이 작업을 시작했습니다🔥 (작업 내용: "독서", 최대 120분, 2번 좌석)`},
		{name: "メンバー席", message: "/2 寫作業", member: true, want: "@A 開始工作了🔥（工作內容：「寫作業」，最長120分鐘，VIP2號座位）"},
		{name: "初めての入室と注文", message: "!in 寫作業 min 60 order 1", setup: firstEntry, want: "@A 開始工作了🔥（工作內容：「寫作業」，最長60分鐘，2號座位） 已收到「紅茶」的訂單🍽（今日第1次點餐） 結束時輸入「!out」即可退出房間🚪"},
		{name: "初めての入室と注文", message: "!in 수학 min 60 order 1", setup: firstEntry, want: `@A 님이 작업을 시작했습니다🔥 (작업 내용: "수학", 최대 60분, 2번 좌석) 紅茶 주문을 접수했습니다🍽 (오늘 1번째) 마칠 때는 「!out」 명령어로 퇴장할 수 있습니다🚪`},
		{name: "注文の上限", message: "!in 寫作業 order 1", setup: func(h *replyLanguageHarness) { free2(h); noOrders(h) }, want: "@A 開始工作了🔥（工作內容：「寫作業」，最長120分鐘，2號座位） 今日點餐次數已達上限（0次）😔"},
		{name: "注文の上限", message: "!in 수학 order 1", setup: func(h *replyLanguageHarness) { free2(h); noOrders(h) }, want: `@A 님이 작업을 시작했습니다🔥 (작업 내용: "수학", 최대 120분, 2번 좌석) 오늘 주문 횟수가 상한(0회)에 도달했습니다😔`},
		{name: "差し込みの印に見える作業名", message: "!in 寫作業{0}{2}", setup: free2, want: "@A 開始工作了🔥（工作內容：「寫作業{0}{2}」，最長120分鐘，2號座位）"},

		// 席の移動
		{name: "移動は席の作業名の言語", message: "!2", setup: sit("寫作業"), want: "@A 已更換座位🚶 1→2號座位「寫作業」+30分鐘（90分鐘後自動退出）"},
		{name: "移動は席の作業名の言語", message: "!2", setup: sit("수학"), want: `@A 님이 좌석을 옮겼습니다🚶 1→2번 좌석 "수학" +30분 (90분 후 자동 퇴장)`},
		{name: "移動と作業名", message: "!2 寫作業", setup: sit("数学"), want: "@A 已更換座位🚶 1→2號座位「寫作業」+30分鐘（90分鐘後自動退出）"},
		{name: "移動して作業名を消す", message: "!2 work=", setup: sit("寫作業"), want: "@A 已更換座位🚶 1→2號座位 +30分鐘（90分鐘後自動退出）"},
		{name: "移動して作業名を消す", message: "!2 work=", setup: sit("수학"), want: "@A 님이 좌석을 옮겼습니다🚶 1→2번 좌석 +30분 (90분 후 자동 퇴장)"},

		// 座っている人の !in
		{name: "同じ席", message: "!in", setup: sit("寫作業"), want: "@A 目前坐在1號座位🪑"},
		{name: "同じ席", message: "!in", setup: sit("수학"), want: "@A 님은 1번 좌석에 앉아 있습니다🪑"},
		{name: "作業名と時間", message: "!in 看書 min 60", setup: sit("数学"), want: "@A 目前坐在1號座位🪑 已將工作內容更新為「看書」✍️（1號座位） 已將座位使用時間改為60分鐘。目前已入座30分鐘，距離自動退出還有30分鐘⏱️"},
		{name: "作業名と時間", message: "!in 독서 min 60", setup: sit("数学"), want: `@A 님은 1번 좌석에 앉아 있습니다🪑 작업 내용을 변경했습니다✍️ ("독서", 1번 좌석) 이용 시간을 60분으로 변경했습니다. 입장한 지 30분 지났고, 자동 퇴장까지 30분 남았습니다⏱️`},
		{name: "作業名を消す", message: "!in work=", setup: sit("寫作業"), want: "@A 目前坐在1號座位🪑 已清除工作內容🧹（1號座位）"},
		{name: "作業名を消す", message: "!in work=", setup: sit("수학"), want: "@A 님은 1번 좌석에 앉아 있습니다🪑 작업 내용을 리셋했습니다🧹 (1번 좌석)"},
		{name: "過ぎた時間", message: "!in min 20", setup: sit("寫作業"), want: "@A 目前坐在1號座位🪑 已入座20分鐘以上，無法變更。目前已入座30分鐘，請設定更長的時間（距離自動退出還有90分鐘）⏱️"},
		{name: "過ぎた時間", message: "!in min 20", setup: sit("수학"), want: "@A 님은 1번 좌석에 앉아 있습니다🪑 이미 입장한 지 20분 이상 지나 변경할 수 없습니다. 입장 후 경과한 시간(30분)보다 길게 설정해 주세요 (자동 퇴장까지 90분)⏱️"},
		{name: "長すぎる時間", message: "!in min 300", setup: sit("寫作業", tooLong), want: "@A 目前坐在1號座位🪑 自動退出時間最晚只能設在300分鐘後。目前已入座0分鐘，距離自動退出還有90分鐘⏱️"},
		{name: "長すぎる時間", message: "!in min 300", setup: sit("수학", tooLong), want: "@A 님은 1번 좌석에 앉아 있습니다🪑 자동 퇴장 시각은 지금부터 300분 후까지만 설정할 수 있습니다. 입장한 지 0분 지났고, 자동 퇴장까지 90분 남았습니다⏱️"},
		{name: "まもなく退室", message: "!in", setup: sit("寫作業", due), want: "@A 目前坐在1號座位🪑 即將自動退出房間，要繼續請輸入「!more」"},
		{name: "まもなく退室", message: "!in", setup: sit("수학", due), want: "@A 님은 1번 좌석에 앉아 있습니다🪑 곧 자동으로 퇴장합니다. 계속하려면 「!more」 명령어를 입력해 주세요"},

		// 退室
		{name: "退室", message: "!out", setup: sit("寫作業"), want: "@A 已退出房間🚪（+30分鐘，1號座位）"},
		{name: "退室", message: "!out", setup: sit("수학"), want: "@A 님이 퇴장했습니다🚪 (+30분, 1번 좌석)"},

		// 入れなかったとき
		{name: "使えない席", message: "!1 寫作業", setup: free2, want: "@A 這個號碼的座位目前無法使用。請選擇其他空位，或輸入「!in」不指定座位入座🪑"},
		{name: "使えない席", message: "!1 수학", setup: free2, want: "@A 님, 해당 번호의 좌석은 현재 사용할 수 없습니다. 다른 빈 좌석을 선택하거나 「!in」 명령어로 좌석을 지정하지 않고 입장해 주세요🪑"},
		{name: "座っている人の使えない席", message: "!2", setup: sit("寫作業", func(h *replyLanguageHarness) { h.occupy(2) }), want: "@A 這個號碼的座位目前無法使用。請輸入其他空位的號碼，或用「!0」換到空位🪑"},
		{name: "座っている人の使えない席", message: "!2", setup: sit("수학", func(h *replyLanguageHarness) { h.occupy(2) }), want: "@A 님, 해당 번호의 좌석은 현재 사용할 수 없습니다. 다른 빈 좌석 번호를 선택하거나 「!0」 명령어로 빈 좌석으로 옮겨 주세요🪑"},
		{name: "座っている人の使えないメンバー席", message: "/9", member: true, setup: sit("寫作業"), want: "@A 這個號碼的座位目前無法使用。請輸入其他空位的號碼，或用「/0」換到空位🪑"},
		{name: "座っている人の長時間の入室制限", message: "!2", setup: sit("寫作業", limited), want: "@A 這個號碼的座位因長時間入座限制，暫時無法使用。請輸入其他空位的號碼，或用「!0」換到空位⏳"},
		{name: "座っている人の長時間の入室制限", message: "!2", setup: sit("수학", limited), want: "@A 님, 해당 번호의 좌석은 장시간 이용 제한으로 당분간 사용할 수 없습니다. 다른 빈 좌석 번호를 선택하거나 「!0」 명령어로 빈 좌석으로 옮겨 주세요⏳"},
		{name: "長時間の入室制限", message: "!2 寫作業", setup: limited, want: "@A 這個號碼的座位因長時間入座限制，暫時無法使用。請選擇其他空位，或輸入「!in」不指定座位入座⏳"},
		{name: "長時間の入室制限", message: "!2 수학", setup: limited, want: "@A 님, 해당 번호의 좌석은 장시간 이용 제한으로 당분간 사용할 수 없습니다. 다른 빈 좌석을 선택하거나 「!in」 명령어로 좌석을 지정하지 않고 입장해 주세요⏳"},
		{name: "満席", message: "!in 寫作業", setup: func(h *replyLanguageHarness) { h.occupy(1, 2, 3) }, wantErr: true, want: "@A 目前沒有可使用的座位🙏 請稍後再試"},
		{name: "満席", message: "!in 수학", setup: func(h *replyLanguageHarness) { h.occupy(1, 2, 3) }, wantErr: true, want: "@A 님, 지금은 앉을 수 있는 좌석이 없습니다🙏 잠시 후 다시 시도해 주세요"},
		{name: "満席での移動は席の作業名の言語", message: "!0", setup: sit("寫作業", func(h *replyLanguageHarness) { h.occupy(2, 3) }), wantErr: true, want: "@A 目前沒有可使用的座位🙏 請稍後再試"},
		{name: "メンバーでない人のメンバー席", message: "/in 寫作業", want: "@A 加入頻道會員後才能使用會員專屬座位🍀"},
		{name: "メンバーでない人のメンバー席", message: "/in 수학", want: "@A 님, 멤버 전용 좌석에 앉으려면 멤버십 가입이 필요합니다🍀"},
		{name: "メンバーシップが無効", message: "/in 寫作業", setup: func(h *replyLanguageHarness) { h.app.Configs.Constants.YoutubeMembershipEnabled = false }, want: "@A 目前無法使用頻道會員功能"},
		{name: "メンバーシップが無効", message: "/in 수학", setup: func(h *replyLanguageHarness) { h.app.Configs.Constants.YoutubeMembershipEnabled = false }, want: "@A 님, 현재 멤버십 기능은 사용할 수 없습니다"},
		{name: "利用者を読めない", message: "!in 寫作業", setup: func(h *replyLanguageHarness) { h.repo.failNextReadUser = true }, wantErr: true, want: "@A 發生錯誤，請再試一次🔄"},
		{name: "利用者を読めない", message: "!in 수학", setup: func(h *replyLanguageHarness) { h.repo.failNextReadUser = true }, wantErr: true, want: "@A 님, 오류가 발생했습니다. 다시 시도해 주세요🔄"},

		// 書き方や値の誤り
		{name: "時間を読めない", message: "!in 寫作業 min=abc", want: "@A 請確認「min=」的值🔍"},
		{name: "時間を読めない", message: "!2 수학 min=abc", want: "@A 님, 「min=」 값을 확인해 주세요🔍"},
		{name: "注文の番号を読めない", message: "/in 寫作業 order=abc", member: true, want: "@A 請確認「order=」的值🔍"},
		{name: "時間の範囲", message: "!in 寫作業 min 999", want: "@A 工作時間（分鐘）請設為 5～360 之間⏱️"},
		{name: "時間の範囲", message: "!in 수학 min 999", want: "@A 님, 작업 시간(분)은 5~360 사이로 입력해 주세요⏱️"},
		{name: "負の席番号", message: "!-5 寫作業", want: "@A 座位號碼請輸入 0 以上的數字🪑"},
		{name: "負の席番号", message: "!-5 수학", want: "@A 님, 좌석 번호는 0 이상으로 입력해 주세요🪑"},
		{name: "メニュー番号の範囲", message: "!in 寫作業 order 9", want: "@A 菜單編號請輸入 1～1 之間的數字📋"},
		{name: "メニュー番号の範囲", message: "!in 수학 order 9", want: "@A 님, 메뉴 번호는 1~1 사이로 입력해 주세요📋"},

		// 手がかりがないか、決めきれないときは日本語
		{name: "英文だけ", message: "!in 英文", setup: free2, want: `@A さんが作業を始めました🔥（作業内容："英文"、最大120分、2番席）`},
		{name: "作業名なし", message: "!in", setup: free2, want: "@A さんが作業を始めました🔥（最大120分、2番席）"},
		{name: "書いた作業名で決めきれなければ、席の作業名は見ない", message: "!in 英文", setup: sit("寫作業"), want: `@A さんは1番席に座っています🪑作業内容を"英文"に更新しました✍️（1番席）`},
		{name: "日本語の席", message: "!out", setup: sit("数学"), want: "@A さんが退室しました🚪 （+ 30分、1番席）"},
		{name: "座っていない人の退室", message: "!out 寫作業", want: "@A さん、すでに退室しています🚶"},
		{name: "席を読む前の誤り", message: "!in min 999", setup: sit("寫作業"), want: "@A さん、作業時間（分）は5〜360の値にしてください⏱️"},
		{name: "日本語の書き方の誤り", message: "!in 数学 min=abc", want: "@A さん、min=の値を確認してください🔍"},

		// 訳すと決めていない部品を含む返事と、ほかのコマンドは、全部が日本語
		{name: "休憩中の時間の変更", message: "!in 寫作業 min 40", setup: sit("数学", onBreak), want: `@A さんは1番席に座っています🪑作業内容を"寫作業"に更新しました✍️（1番席）休憩時間を40分に変更しました。現在10分休憩中、作業再開まで残り30分です☕`},
		{name: "休憩中の時間の変更", message: "!in 수학 min 40", setup: sit("数学", onBreak), want: `@A さんは1番席に座っています🪑作業内容を"수학"に更新しました✍️（1番席）休憩時間を40分に変更しました。現在10分休憩中、作業再開まで残り30分です☕`},
		{name: "!change", message: "!change 수학", setup: sit("수학", due), want: `@A さん、作業内容を"수학"に更新しました✍️（1番席）まもなく自動で退室します。続けるなら !more`},
		{name: "!change の値の誤り", message: "!change 寫作業 min=abc", setup: sit("寫作業"), want: "@A さん、min=の値を確認してください🔍"},
		{name: "!more の値の誤り", message: "!more 0", setup: sit("수학"), want: "@A さん、延長時間（分）は1以上の値にしてください⏱️"},
	} {
		t.Run(tc.name+" "+tc.message, func(t *testing.T) {
			h := newReplyLanguageHarness(t)
			if tc.setup != nil {
				tc.setup(h)
			}
			posts, err := h.send(t.Context(), tc.message, tc.member)
			assert.Equal(t, tc.wantErr, err != nil, "err: %v", err)
			assert.Equal(t, []string{tc.want}, posts)
		})
	}
}

// 本人の退室では、日本語の返事だけを組で分ける。ほかの言語では、どちらの組にも同じ文を返す。
func TestReplyLanguage_OutIsTheSameInBothComparisonGroups(t *testing.T) {
	const (
		chinese    = "@A 已退出房間🚪（+30分鐘，1號座位）"
		korean     = "@A 님이 퇴장했습니다🚪 (+30분, 1번 좌석)"
		old        = "@A さんが退室しました🚪 （+ 30分、1番席）"
		withTotals = "@A さんが退室しました🚪（+ 30分、1番席）今日の合計 30分"
	)
	for _, group := range []struct{ userID, japanese string }{{exitReplyNeither, old}, {exitReplyBoth, withTotals}} {
		for _, tc := range []struct {
			workName string
			panics   bool
			want     string
		}{
			{workName: "寫作業", want: chinese},
			{workName: "수학", want: korean},
			{workName: "数学", want: group.japanese},
			{workName: "", want: group.japanese},
			{workName: "寫作業", panics: true, want: group.japanese},
		} {
			t.Run(group.userID+" "+tc.workName, func(t *testing.T) {
				h := newReplyLanguageHarness(t)
				h.repo.users[group.userID] = repository.UserDoc{IsContinuousActive: true, LastEntered: h.now.Add(-30 * time.Minute)}
				h.sit(1, tc.workName)
				h.updateSeat(1, func(seat *repository.SeatDoc) { seat.UserID = group.userID })
				if tc.panics {
					h.app.detectReplyLanguage = func(string) replylang.Language { panic("synthetic") }
				}
				require.NoError(t, h.app.ProcessMessage(t.Context(), NGWordConfig{}, "!out", group.userID, "A", "", false, false, false))
				assert.Equal(t, []string{tc.want}, h.posts)
			})
		}
	}
}

// メンバー限定ルームの案内は日本語だけなので、付くときは入室の返事も日本語にする。付かないときは、書いた言葉で返す。
func TestReplyLanguage_MemberRoomHintMakesWholeReplyJapanese(t *testing.T) {
	for workName, translated := range map[string]string{
		"寫作業": "@A 開始工作了🔥（工作內容：「寫作業」，最長120分鐘，2號座位）",
		"수학":  `@A 님이 작업을 시작했습니다🔥 (작업 내용: "수학", 최대 120분, 2번 좌석)`,
	} {
		t.Run(workName, func(t *testing.T) {
			h := newReplyLanguageHarness(t)
			h.occupy(1, 3)
			posts, err := h.send(t.Context(), "!in "+workName, true)
			require.NoError(t, err)
			assert.Equal(t, []string{`@A さんが作業を始めました🔥（作業内容："` + workName + `"、最大120分、2番席）` + memberRoomHintJA}, posts)
			assert.Equal(t, 1, h.app.memberRoomHints.posted)

			_, err = h.send(t.Context(), "!out", true)
			require.NoError(t, err)
			posts, err = h.send(t.Context(), "!in "+workName, true)
			require.NoError(t, err)
			assert.Equal(t, []string{translated}, posts)
		})
	}
}

// 公開された一覧で注文を受けるとき、受け付けられない注文の案内と番号の誤りは日本語だけなので、返事の全部を日本語にする。
func TestReplyLanguage_UnavailableMenuMakesWholeReplyJapanese(t *testing.T) {
	entered := func(workName string) string {
		return `@A さんが作業を始めました🔥（作業内容："` + workName + `"、最大120分、2番席）`
	}
	for _, workName := range []string{"寫作業", "수학"} {
		for _, tc := range []struct {
			name, order, want string
			notLoaded         bool
		}{
			{name: "販売終了", order: "2", want: entered(workName) + "2番の『見本のケーキ』は販売を終了しました🍽"},
			{name: "ない番号", order: "41", want: entered(workName) + "41番のメニューは見つかりません📋"},
			{name: "一覧を読めていない", order: "30", notLoaded: true, want: entered(workName) + "メニューを読み込めていません。注文は少し待ってからもう一度お願いします"},
			{name: "0番", order: "0", want: "@A さん、メニュー番号は1以上の値にしてください📋"},
		} {
			t.Run(workName+" "+tc.name, func(t *testing.T) {
				h := newReplyLanguageHarness(t)
				h.occupy(1, 3)
				source := &fakeMenuCatalogSource{}
				if !tc.notLoaded {
					source.catalog = mustParseCatalog(t)
				}
				h.app.menuCatalog = source
				posts, err := h.send(t.Context(), "!in "+workName+" order "+tc.order, false)
				require.NoError(t, err)
				assert.Equal(t, []string{tc.want}, posts)
			})
		}
	}
	t.Run("受け付けた注文は書いた言葉で返す", func(t *testing.T) {
		h := newReplyLanguageHarness(t)
		h.occupy(1, 3)
		h.app.menuCatalog = &fakeMenuCatalogSource{catalog: mustParseCatalog(t)}
		posts, err := h.send(t.Context(), "!in 寫作業 order 30", false)
		require.NoError(t, err)
		assert.Equal(t, []string{"@A 開始工作了🔥（工作內容：「寫作業」，最長120分鐘，2號座位） 已收到「見本のスープ」的訂單🍽（今日第1次點餐）"}, posts)
	})
}

// seatLimitedRepository は、どの席も、長時間の入室制限に掛かっている。
type seatLimitedRepository struct{ *fakeSeatRepository }

func (r seatLimitedRepository) ReadSeatLimitsWHITEListWithSeatIDAndUserID(context.Context, int, string, bool) ([]repository.SeatLimitDoc, error) {
	return nil, nil
}

func (r seatLimitedRepository) ReadSeatLimitsBLACKListWithSeatIDAndUserID(_ context.Context, seatID int, userID string, _ bool) ([]repository.SeatLimitDoc, error) {
	return []repository.SeatLimitDoc{{SeatID: seatID, UserID: userID, Until: time.Now().Add(1000 * time.Hour)}}, nil
}

func onBreak(h *replyLanguageHarness) {
	h.updateSeat(1, func(seat *repository.SeatDoc) {
		seat.State, seat.CurrentStateStartedAt, seat.CurrentStateUntil = repository.BreakState, h.now.Add(-10*time.Minute), h.now.Add(20*time.Minute)
	})
}

// 席番号に見える数の直後に韓国語の数える語が続く発言では、座っている人の席も作業名も変えず、返事もしない。
func TestProcessMessage_KoreanQuantityDoesNotMoveSeatedViewer(t *testing.T) {
	for _, message := range []string{
		"!2달동안", "!2박3일", "!2여명", "!2잔주세요", "!2마리", "!2바퀴", "!2시간만 공부", "!2번으로", "!2개발표", "!2과제출", "!2공부터",
		"!2에있어요", "!2나왔어요", "!2멈춰", "!2과제중 1개만 끝냈어요", "!2과제를 다 했어요", "!2숙제 끝냈어요", "!2시험 남았어요", "!2피아노 4핸즈 곡 연습",
	} {
		t.Run(message, func(t *testing.T) {
			h := newReplyLanguageHarness(t)
			h.sit(1, "수학")
			before := h.repo.seats[false][1]
			posts, err := h.send(t.Context(), message, false)
			require.NoError(t, err)
			assert.Empty(t, posts)
			assert.Equal(t, map[int]repository.SeatDoc{1: before}, h.repo.seats[false])
		})
	}
	t.Run("作業名なら移る", func(t *testing.T) {
		h := newReplyLanguageHarness(t)
		h.sit(1, "수학")
		_, err := h.send(t.Context(), "!2독서", false)
		require.NoError(t, err)
		assert.NotContains(t, h.repo.seats[false], 1)
		assert.Equal(t, "독서", h.repo.seats[false][2].WorkName)
	})
}

// システム都合の席移動と退室は、本人が書いていないので日本語で返す。
func TestReplyLanguage_SystemActionsStayJapanese(t *testing.T) {
	setup := func(t *testing.T) *replyLanguageHarness {
		t.Helper()
		h := newReplyLanguageHarness(t)
		h.sit(3, "寫作業")
		h.app.SetProcessedUser("u", "A", "", false, false, false)
		return h
	}
	t.Run("移動", func(t *testing.T) {
		h := setup(t)
		move := seatBeyondLimitMove(2, false)
		move.announce = func() {}
		require.NoError(t, h.app.moveSeatBySystem(t.Context(), false, move))
		assert.Equal(t, []string{"@A さんが席を移動しました🚶 3→1番席「寫作業」+30分（あと90分で自動退室）"}, h.posts)
	})
	t.Run("退室", func(t *testing.T) {
		h := setup(t)
		require.NoError(t, h.app.exitBeyondLimit(t.Context(), 0, false))
		assert.Equal(t, []string{"@A さんが退室しました🚪 （+ 30分、3番席）"}, h.posts)
	})
}

// off と知らない値では、全員に日本語で返す。起動時に今の状態をログに出し、知らない値では警告も出す。
func TestStartReplyLanguage(t *testing.T) {
	const japanese, chinese = "@A さんが退室しました🚪 （+ 30分、1番席）", "@A 已退出房間🚪（+30分鐘，1號座位）"
	for _, tc := range []struct {
		value, want  string
		wantWarnings int
	}{
		{value: "", want: chinese},
		{value: "on", want: chinese},
		{value: " ON ", want: chinese},
		{value: "off", want: japanese},
		{value: "Off", want: japanese},
		{value: "false", want: japanese, wantWarnings: 1},
	} {
		t.Run(tc.value, func(t *testing.T) {
			h := newReplyLanguageHarness(t)
			h.app.replyLanguageEnabled = false
			h.sit(1, "寫作業")
			logs := captureSlog(t)
			h.app.StartReplyLanguage(t.Context(), func(name string) string {
				assert.Equal(t, "REPLY_LANGUAGE_MODE", name)
				return tc.value
			})
			assert.Equal(t, tc.wantWarnings, strings.Count(logs.String(), `"level":"WARN"`))
			assert.Equal(t, 1, strings.Count(logs.String(), "reply language configured"))

			posts, err := h.send(t.Context(), "!out", false)
			require.NoError(t, err)
			assert.Equal(t, []string{tc.want}, posts)
		})
	}
}

// 言語の判定で panic しても、入室は成功し、日本語で返す。panic の値はログに出さない。
func TestReplyLanguage_PanicInDetectionFallsBackToJapanese(t *testing.T) {
	h := newReplyLanguageHarness(t)
	h.occupy(1, 3)
	h.app.detectReplyLanguage = func(string) replylang.Language { panic("synthetic panic value") }
	logs := captureSlog(t)

	posts, err := h.send(t.Context(), "!in 寫作業", false)

	require.NoError(t, err)
	assert.Equal(t, []string{`@A さんが作業を始めました🔥（作業内容："寫作業"、最大120分、2番席）`}, posts)
	assert.Len(t, h.repo.entered, 1)
	assert.Contains(t, logs.String(), "panic_recovered")
	assert.NotContains(t, logs.String(), "synthetic panic value")
}

// 判定した言語は、ログに残さない。
func TestReplyLanguage_DetectedLanguageIsNotLogged(t *testing.T) {
	logsOf := func(message string) string {
		h := newReplyLanguageHarness(t)
		h.occupy(1, 3)
		logs := captureSlog(t)
		_, err := h.send(t.Context(), "!in "+message, false)
		require.NoError(t, err)
		return strings.ToLower(logs.String())
	}
	for _, message := range []string{"寫作業", "수학"} {
		logs := logsOf(message)
		for _, text := range []string{"reply language", "zh", `"ko"`, "hant"} {
			assert.NotContains(t, logs, text)
		}
	}
}

// トランザクションが再試行されたときは、最後の試行の部品と席の作業名だけを使う。
func TestReplyLanguage_RetriedTransactionUsesLastAttempt(t *testing.T) {
	retry := func(t *testing.T, h *replyLanguageHarness, run func(ctx context.Context) error, between func()) []string {
		t.Helper()
		h.app.SetProcessedUser("u", "A", "", false, false, false)
		h.betweenAttempts = between
		require.NoError(t, run(t.Context()))
		return h.posts
	}
	for _, tc := range []struct{ first, last, want string }{
		{"寫作業", "数学", "@A さんが退室しました🚪 （+ 30分、2番席）"},
		{"数学", "寫作業", "@A 已退出房間🚪（+30分鐘，2號座位）"},
		{"寫作業", "수학", "@A 님이 퇴장했습니다🚪 (+30분, 2번 좌석)"},
	} {
		t.Run(tc.first+"→"+tc.last, func(t *testing.T) {
			h := newReplyLanguageHarness(t)
			h.sit(1, tc.first)
			assert.Equal(t, []string{tc.want}, retry(t, h, h.app.Out, func() { h.sit(2, tc.last) }))
		})
	}
	t.Run("1回目の後に席がなくなった", func(t *testing.T) {
		h := newReplyLanguageHarness(t)
		h.sit(1, "寫作業")
		assert.Equal(t, []string{"@A さん、すでに退室しています🚶"}, retry(t, h, h.app.Out, func() {}))
	})
	t.Run("同じ席の !in", func(t *testing.T) {
		h := newReplyLanguageHarness(t)
		h.sit(1, "수학")
		in := func(ctx context.Context) error {
			return h.app.In(ctx, &utils.InOption{MinWorkOrderOption: &utils.MinWorkOrderOption{IsDurationMinSet: true, DurationMin: 60}})
		}
		posts := retry(t, h, in, func() { h.sit(1, "寫作業") })
		assert.Equal(t, []string{"@A 目前坐在1號座位🪑 已將座位使用時間改為60分鐘。目前已入座30分鐘，距離自動退出還有30分鐘⏱️"}, posts)
	})
}

// 同じプロセスの2つ以上の WorkspaceApp（チャットの処理と居座り防止など）が同時に返事を作っても、言語は混ざらない。`go test -race` で確かめる。
func TestReplyLanguage_ConcurrentAppsDoNotMixLanguages(t *testing.T) {
	type viewerCase struct{ workName, entered, left string }
	cases := []viewerCase{
		{"寫作業", "@A 開始工作了🔥（工作內容：「寫作業」，最長120分鐘，2號座位）", "@A 已退出房間🚪（+0分鐘，2號座位）"},
		{"수학", `@A 님이 작업을 시작했습니다🔥 (작업 내용: "수학", 최대 120분, 2번 좌석)`, "@A 님이 퇴장했습니다🚪 (+0분, 2번 좌석)"},
		{"数学", `@A さんが作業を始めました🔥（作業内容："数学"、最大120分、2番席）`, "@A さんが退室しました🚪 （+ 0分、2番席）"},
	}
	const rounds = 30
	got := make([][]string, len(cases))
	errs := make([]error, len(cases))
	var wg sync.WaitGroup
	for i, tc := range cases {
		h := newReplyLanguageHarness(t)
		h.occupy(1, 3)
		wg.Go(func() {
			for range rounds {
				for _, message := range []string{"!in " + tc.workName, "!out"} {
					posts, err := h.send(t.Context(), message, false)
					if err != nil {
						errs[i] = err
						return
					}
					got[i] = append(got[i], posts...)
				}
				h.now = h.now.Add(time.Hour) // 連投の上限に掛からないようにする
			}
		})
	}
	wg.Wait()
	for i, tc := range cases {
		require.NoError(t, errs[i])
		require.Len(t, got[i], rounds*2)
		for j, post := range got[i] {
			assert.Equal(t, []string{tc.entered, tc.left}[j%2], post)
		}
	}
}

// AI の答えを待つ入室は、待っていた人の言葉で返す。答えを処理するきっかけになった、別の人の発言の言語は混ざらない。
func TestReplyLanguage_WaitingEntryKeepsItsOwnLanguage(t *testing.T) {
	const (
		chinese  = "開始工作了🔥"
		korean   = "님이 작업을 시작했습니다🔥"
		japanese = "さんが作業を始めました🔥"
	)
	for _, tc := range []struct {
		waiting, expression, other string // 待つ人の作業名と、その中の時間。間に発言する人の作業名
		wantWaiting, wantOther     string
		wantNotice                 string
	}{
		{"寫作業", "35分鐘", "簿記", chinese, japanese, " 已將「35分鐘」辨識為工作時間⏱️ 若有誤請輸入「!change min 120」"},
		{"漢検", "35分", "寫作業", japanese, chinese, "「35分」を作業時間として読み取りました⏱️ 違うときは「!change min 120」と入力してください"},
		{"수학", "35분", "寫作業", korean, chinese, " 「35분」 부분을 작업 시간으로 인식했습니다⏱️ 의도와 다르면 「!change min 120」 명령어를 입력해 주세요"},
	} {
		start := func(t *testing.T, h *entryTimeHarness) {
			t.Helper()
			for _, id := range []string{"A", "B"} { // 初めての入室の案内を付けない
				h.repo.users[id] = repository.UserDoc{IsContinuousActive: true, LastEntered: time.Now().Add(-time.Hour)}
			}
			h.app.StartReplyLanguage(t.Context(), func(string) string { return "on" })
			name := tc.waiting + " " + tc.expression
			h.say(t, viewerA, "!in "+name)
			require.Empty(t, h.posts, "答えを待つ")
			h.ai.answer(t, name, leaveAfter(35, tc.waiting))
		}
		check := func(t *testing.T, waiting, other string) {
			t.Helper()
			assert.Contains(t, waiting, "@Aさま "+tc.wantWaiting)
			assert.True(t, strings.HasSuffix(waiting, tc.wantNotice), waiting)
			assert.Contains(t, other, "@Bさま "+tc.wantOther)
		}
		t.Run(tc.waiting+" 別の人の発言の処理中に済ませる", func(t *testing.T) {
			runEntryTimeTest(t, func(t *testing.T, h *entryTimeHarness) {
				start(t, h)
				synctest.Wait()
				h.say(t, viewerB, "!in "+tc.other)
				require.Len(t, h.posts, 2)
				check(t, h.posts[0], h.posts[1])
			})
		})
		t.Run(tc.waiting+" 別の人の発言の後に済ませる", func(t *testing.T) {
			runEntryTimeTest(t, func(t *testing.T, h *entryTimeHarness) {
				start(t, h)
				result := <-h.app.EntryTimeResults()
				h.say(t, viewerB, "!in "+tc.other)
				h.app.EnterWithTimeResult(t.Context(), result)
				require.Len(t, h.posts, 2)
				check(t, h.posts[1], h.posts[0])
			})
		})
	}
}

func textOf(s string) presenter.Text {
	return func(*i18nmsg.Messages) string { return s }
}

// 1つでも訳のない部品があれば、返事の全部（次の投稿へ回す案内と宛名も）を日本語にする。
func TestPostReply_MissingTranslationMakesWholeReplyJapanese(t *testing.T) {
	h := newReplyLanguageHarness(t)
	h.app.SetProcessedUser("u", "A", "", false, false, false)
	untranslated := (*i18nmsg.Messages).CommandMoreMaxWork
	long := strings.Repeat("長", 190)
	for name, r := range map[string]reply{
		"本文": {body: []presenter.Text{untranslated, textOf(long)}},
		"案内": {body: []presenter.Text{textOf(long)}, notices: []presenter.Text{untranslated}},
	} {
		t.Run(name, func(t *testing.T) {
			h.posts = nil
			h.app.postReply(t.Context(), r, "寫作業")
			assert.Contains(t, strings.Join(h.posts, ""), "延長できる最大の時間に設定します⏱️")
			assert.NotContains(t, strings.Join(h.posts, ""), "@A 延")
		})
	}
}

// 文を作る途中で panic しても、日本語で返す。
func TestPostReply_PanicInTextFallsBackToJapanese(t *testing.T) {
	h := newReplyLanguageHarness(t)
	var r reply
	r.add(func(m *i18nmsg.Messages) string {
		if text := m.CommandError("A"); strings.HasPrefix(text, "@A さん") {
			return text
		}
		panic("synthetic")
	})
	h.app.postReply(t.Context(), r, "寫作業")
	assert.Equal(t, []string{"@A さん、エラーが発生しました。もう一度試してみてください🔄"}, h.posts)
}

// コマンドの誤りの文を作り直せないか、内容が違うときは、渡された日本語の文をそのまま返す。
func TestPostErrorReply_FailedTranslationKeepsGivenJapanese(t *testing.T) {
	const message = "min=の値を確認してください🔍"
	check := func(option string) presenter.Text {
		return func(m *i18nmsg.Messages) string { return m.ParseCheckOption(option) }
	}
	for name, tc := range map[string]struct {
		translation func() presenter.Text
		want        string
	}{
		"作れた":           {func() presenter.Text { return check("min=") }, "@A 請確認「min=」的值🔍"},
		"作り直しで panic":   {func() presenter.Text { panic("synthetic") }, "@A さん、" + message},
		"作り直せない":        {func() presenter.Text { return nil }, "@A さん、" + message},
		"作り直すと内容が違う":    {func() presenter.Text { return check("order=") }, "@A さん、" + message},
		"文を作る途中で panic": {func() presenter.Text { return func(*i18nmsg.Messages) string { panic("synthetic") } }, "@A さん、" + message},
	} {
		t.Run(name, func(t *testing.T) {
			h := newReplyLanguageHarness(t)
			h.app.SetProcessedUser("u", "A", "", false, false, false)
			h.app.postErrorReply(t.Context(), message, "寫作業", tc.translation)
			assert.Equal(t, []string{tc.want}, h.posts)
		})
	}
}

// 200字は、部品の間に入れた空白も含めて数える。収まらない案内は、同じ言語の宛名を付けた次の投稿に回す。
// 宛名を付けると200字を超えるなら宛名を省き、案内のコマンドを途中で切らない。
func TestPostReply_SplitsTranslatedNotices(t *testing.T) {
	notice := (*i18nmsg.Messages).CommandInFirstEntryOutHint
	text := func(m *i18nmsg.Messages) string { return notice(m, "!out") }
	const translated = "結束時輸入「!out」即可退出房間🚪"
	room := 200 - len([]rune(translated))
	for _, tc := range []struct {
		name, displayName string
		body              string
		want              []string
	}{
		{"空白を入れて200字", "A", strings.Repeat("あ", room-1), []string{strings.Repeat("あ", room-1) + " " + translated}},
		{"空白を入れると201字", "A", strings.Repeat("あ", room), []string{strings.Repeat("あ", room), "@A " + translated}},
		{"宛名を付けると201字", strings.Repeat("名", room-1), strings.Repeat("あ", 200), []string{strings.Repeat("あ", 200), translated}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newReplyLanguageHarness(t)
			h.app.SetProcessedUser("u", tc.displayName, "", false, false, false)
			r := reply{body: []presenter.Text{textOf(tc.body)}, notices: []presenter.Text{text}}
			h.app.postReply(t.Context(), r, "寫作業")
			assert.Equal(t, tc.want, h.posts)
		})
	}
}
