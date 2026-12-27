package workspaceapp

import (
	"context"
	"encoding/json"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"cloud.google.com/go/firestore"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"app.modules/core/i18n"
	"app.modules/core/menucatalog"
	"app.modules/core/moderatorbot"
	"app.modules/core/repository"
	mock_repository "app.modules/core/repository/mocks"
	"app.modules/core/timeutil"
	"app.modules/core/utils"
	mock_youtubebot "app.modules/core/youtubebot/mocks"
)

// 品の名前と code は、すべて架空のもの。番号は並び順と無関係に明記する（1・2・30・31は販売中か終了）。
const testMenuCatalogJSON = `{"schemaVersion":1,"items":[
{"number":1,"code":"sample-tea","names":{"ja":"見本の紅茶"},"image":"https://example.com/a/sample-tea.svg","onSale":true},
{"number":2,"code":"sample-cake","names":{"ja":"見本のケーキ"},"image":"https://example.com/a/sample-cake.svg","onSale":false},
{"number":30,"code":"sample-soup","names":{"ja":"見本のスープ"},"image":"https://example.com/a/sample-soup.svg","onSale":true}]}`

// Firestore の menu の位置では解決されないことを確かめるための、一覧とは無関係な品。
var decoyMenuItems = []repository.MenuDoc{{Code: "decoy-a", Name: "別の品A"}, {Code: "decoy-b", Name: "別の品B"}}

func mustParseCatalog(t *testing.T) *menucatalog.Catalog {
	t.Helper()
	catalog, err := menucatalog.Parse([]byte(testMenuCatalogJSON))
	require.NoError(t, err)
	return catalog
}

// fakeMenuCatalogSource は、取得を伴わずに一覧の状態だけを差し替える。
type fakeMenuCatalogSource struct {
	catalog *menucatalog.Catalog
	results []menucatalog.RefreshResult
	calls   int
}

func (f *fakeMenuCatalogSource) Current() *menucatalog.Catalog { return f.catalog }

func (f *fakeMenuCatalogSource) RefreshIfDue(context.Context, time.Time) menucatalog.RefreshResult {
	defer func() { f.calls++ }()
	if f.calls < len(f.results) {
		return f.results[f.calls]
	}
	return menucatalog.RefreshResult{}
}

type recordingOwnerBot struct {
	mu       sync.Mutex
	messages []string
}

func (b *recordingOwnerBot) SendMessage(_ context.Context, message string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.messages = append(b.messages, message)
	return nil
}

func (b *recordingOwnerBot) SendMessageWithError(ctx context.Context, message string, err error) error {
	return b.SendMessage(ctx, message+": "+err.Error())
}

func TestValidate_MenuNumber_WithCatalogOnlyRejectsNonPositive(t *testing.T) {
	require.NoError(t, i18n.LoadLocaleFolderFS())
	newValidatorApp := func(source menuCatalogSource) *WorkspaceApp {
		return &WorkspaceApp{Configs: &Configs{Constants: repository.ConstantsConfigDoc{
			MaxSeats: 10, MinWorkTimeMin: 1, MaxWorkTimeMin: 360,
		}}, SortedMenuItems: decoyMenuItems, menuCatalog: source}
	}
	order := func(num int) utils.CommandDetails {
		return utils.CommandDetails{CommandType: utils.Order, OrderOption: utils.OrderOption{IntValue: num}}
	}
	in := func(num int) utils.CommandDetails {
		return utils.CommandDetails{CommandType: utils.In, InOption: utils.InOption{
			MinWorkOrderOption: &utils.MinWorkOrderOption{IsOrderSet: true, OrderNum: num},
		}}
	}

	tests := []struct {
		name   string
		source menuCatalogSource
		num    int
		want   string
	}{
		{"一覧あり: 一覧にない大きな番号も書き方としては受け付ける", &fakeMenuCatalogSource{catalog: mustParseCatalog(t)}, 200, ""},
		{"一覧あり: 終了した番号も書き方としては受け付ける", &fakeMenuCatalogSource{catalog: mustParseCatalog(t)}, 2, ""},
		{"一覧あり: 0は書き方の誤り", &fakeMenuCatalogSource{catalog: mustParseCatalog(t)}, 0, "メニュー番号は1以上の値にしてください📋"},
		{"一覧あり: 負の番号は書き方の誤り", &fakeMenuCatalogSource{catalog: mustParseCatalog(t)}, -4, "メニュー番号は1以上の値にしてください📋"},
		{"一覧を読めていない: 大きな番号は案内に回す", &fakeMenuCatalogSource{}, 41, ""},
		{"一覧を読めていない: 0は書き方の誤り", &fakeMenuCatalogSource{}, 0, "メニュー番号は1以上の値にしてください📋"},
		{"一覧なし（従来）: 範囲外は書き方の誤り", nil, 3, "メニュー番号は1〜2の値にしてください📋"},
		{"一覧なし（従来）: 範囲内は受け付ける", nil, 2, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			app := newValidatorApp(tt.source)
			assert.Equal(t, tt.want, app.ValidateOrder(order(tt.num)), "!order")
			assert.Equal(t, tt.want, app.ValidateIn(in(tt.num)), "!in … order")
		})
	}

	t.Run("下膳は一覧を読めていなくても検査を通る", func(t *testing.T) {
		app := newValidatorApp(&fakeMenuCatalogSource{})
		assert.Empty(t, app.ValidateOrder(utils.CommandDetails{CommandType: utils.Order, OrderOption: utils.OrderOption{ClearFlag: true}}))
	})
}

func TestResolveMenuOrder(t *testing.T) {
	app := &WorkspaceApp{SortedMenuItems: decoyMenuItems, menuCatalog: &fakeMenuCatalogSource{catalog: mustParseCatalog(t)}}

	item, unavailable, err := app.resolveMenuOrder(30)
	require.NoError(t, err)
	assert.Nil(t, unavailable)
	assert.Equal(t, repository.MenuDoc{Code: "sample-soup", Name: "見本のスープ"}, item, "並び順ではなく、一覧に明記された番号で引く")

	for _, number := range []int{2, 3, 31, 0, -1} {
		item, unavailable, err = app.resolveMenuOrder(number)
		require.NoError(t, err)
		require.NotNil(t, unavailable, "number=%d", number)
		assert.Empty(t, item.Code, "届けられない番号では品を返さない number=%d", number)
	}
}

// 切り替えの途中や、片方だけ設定を戻した間は、Bot と配信画面の一方が公開された一覧、もう一方が
// Firestore の menu の位置で番号を決める。どちらの向きでも、画面に出た番号で頼むと、同じ品が届くか、注文にならない。
// 一覧は、最初の一覧（番号が code の昇順の位置）と、その番号を変えずに品を足し、1品を終了した次の版。
// Firestore の menu は、最初の取り込みのときのまま変えない（品を足したり消したりすると位置がずれ、この条件は成り立たない）。
func TestResolveMenuOrder_MatchesTheScreenWhileOnlyOneSideUsesTheCatalog(t *testing.T) {
	raw, err := os.ReadFile("../menucatalog/testdata/menu-first-import-golden.json")
	require.NoError(t, err)
	var golden struct {
		MenuDocs []struct {
			Code string `json:"code"`
			Name string `json:"name"`
		} `json:"menuDocs"`
		Catalogs []struct {
			Name string          `json:"name"`
			Body json.RawMessage `json:"body"`
		} `json:"catalogs"`
	}
	require.NoError(t, json.Unmarshal(raw, &golden))
	require.NotEmpty(t, golden.Catalogs)
	var docs []repository.MenuDoc
	for _, doc := range golden.MenuDocs {
		docs = append(docs, repository.MenuDoc{Code: doc.Code, Name: doc.Name})
	}
	require.True(t, slices.IsSortedFunc(docs, func(a, b repository.MenuDoc) int { return strings.Compare(a.Code, b.Code) }), "Firestore が返す順（code の昇順）")

	for _, tc := range golden.Catalogs {
		catalog, err := menucatalog.Parse(tc.Body)
		require.NoError(t, err)

		t.Run(tc.Name+": Bot だけが一覧", func(t *testing.T) {
			app := &WorkspaceApp{SortedMenuItems: docs, menuCatalog: &fakeMenuCatalogSource{catalog: catalog}}
			delivered := 0
			for i, shown := range docs { // 画面は Firestore の並び順を番号にする
				item, unavailable, err := app.resolveMenuOrder(i + 1)
				require.NoError(t, err)
				if unavailable != nil {
					continue
				}
				delivered++
				assert.Equal(t, shown.Code, item.Code, "number=%d", i+1)
			}
			assert.GreaterOrEqual(t, delivered, len(docs)-1, "断るのは終了した品だけ")
		})
		t.Run(tc.Name+": 画面だけが一覧", func(t *testing.T) {
			app := &WorkspaceApp{SortedMenuItems: docs}
			delivered := 0
			for _, shown := range catalog.Items() { // 画面は一覧に明記された番号を、販売中の品にだけ出す
				if !shown.OnSale || app.validateMenuNumber(shown.Number) != "" {
					continue
				}
				item, unavailable, err := app.resolveMenuOrder(shown.Number)
				require.NoError(t, err)
				require.Nil(t, unavailable)
				delivered++
				assert.Equal(t, shown.Code, item.Code, "number=%d", shown.Number)
			}
			assert.GreaterOrEqual(t, delivered, len(docs)-1, "断るのは、Firestore にない新しい品だけ")
		})
	}
}

type menuOrderHarness struct {
	t      *testing.T
	mockDB *mock_repository.MockRepository
	posts  []string
	app    *WorkspaceApp
}

func newMenuOrderHarness(t *testing.T, ctrl *gomock.Controller, source menuCatalogSource, fixedNow time.Time, isMember bool) *menuOrderHarness {
	t.Helper()
	require.NoError(t, i18n.LoadLocaleFolderFS())
	h := &menuOrderHarness{t: t, mockDB: mock_repository.NewMockRepository(ctrl)}
	h.mockDB.EXPECT().FirestoreClient().Return(newSingleAttemptDBClient(ctrl)).AnyTimes()
	h.mockDB.EXPECT().ReadUser(gomock.Any(), gomock.Any(), "test_user_id").
		Return(repository.UserDoc{DefaultStudyMin: 100}, nil).AnyTimes()

	bot := mock_youtubebot.NewMockLiveChatBot(ctrl)
	bot.EXPECT().PostMessage(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, message string) error {
		h.posts = append(h.posts, message)
		return nil
	}).AnyTimes()
	h.app = &WorkspaceApp{
		Configs: &Configs{Constants: repository.ConstantsConfigDoc{
			MaxSeats: 10, MaxDailyOrderCount: 5, DefaultWorkTimeMin: 60,
		}},
		Repository:               h.mockDB,
		LiveChatBot:              bot,
		alertOwnerBot:            moderatorbot.DummyMessageBot{},
		SortedMenuItems:          decoyMenuItems,
		menuCatalog:              source,
		ProcessedUserID:          "test_user_id",
		ProcessedUserDisplayName: "テストユーザー",
		ProcessedUserIsMember:    isMember,
		nowFunc:                  func() time.Time { return fixedNow },
	}
	return h
}

func TestOrder_WithMenuCatalog(t *testing.T) {
	fixedNow := time.Date(2026, time.January, 1, 10, 0, 0, 0, timeutil.JapanLocation())
	tests := []struct {
		name      string
		source    menuCatalogSource
		number    int
		clear     bool
		ordered   int64 // 本日すでに注文した回数
		wantReply string
		wantCode  string // 席に載り、注文履歴に残る code。空なら注文は受け付けない
	}{
		{
			name: "販売中の番号は並び順と無関係に明記された品を届ける", source: &fakeMenuCatalogSource{catalog: mustParseCatalog(t)}, number: 30,
			wantReply: "@テストユーザー さん、見本のスープの注文を受け付けました🍽（本日1回目）", wantCode: "sample-soup",
		},
		{
			name: "終了した番号は終了を案内し、注文回数に数えない", source: &fakeMenuCatalogSource{catalog: mustParseCatalog(t)}, number: 2,
			wantReply: "@テストユーザー さん、2番の『見本のケーキ』は販売を終了しました🍽",
		},
		{
			name: "一覧にない番号は見つからないと案内する", source: &fakeMenuCatalogSource{catalog: mustParseCatalog(t)}, number: 200,
			wantReply: "@テストユーザー さん、200番のメニューは見つかりません📋",
		},
		{
			name: "一覧を読めていないときは読み込めていないと案内する", source: &fakeMenuCatalogSource{}, number: 1,
			wantReply: "@テストユーザー さん、メニューを読み込めていません。少し待ってからもう一度お願いします",
		},
		{
			name: "注文回数が上限なら、終了した番号でも上限を案内する", source: &fakeMenuCatalogSource{catalog: mustParseCatalog(t)}, number: 2, ordered: 5,
			wantReply: "@テストユーザー さん、本日の注文回数が上限（5回）に達しています😔",
		},
		{
			name: "下膳は一覧を読めていなくても動く", source: &fakeMenuCatalogSource{}, clear: true,
			wantReply: "@テストユーザー さん、食器を下げました🍽️",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctrl := gomock.NewController(t)
			h := newMenuOrderHarness(t, ctrl, tt.source, fixedNow, false)
			seat := repository.SeatDoc{SeatID: 1, UserID: "test_user_id", MenuCode: "sample-tea"}
			h.mockDB.EXPECT().ReadSeatWithUserID(gomock.Any(), gomock.Any(), "test_user_id", false).Return(seat, nil).AnyTimes()
			h.mockDB.EXPECT().ReadSeatWithUserID(gomock.Any(), gomock.Any(), "test_user_id", true).Return(repository.SeatDoc{}, status.Error(codes.NotFound, "")).AnyTimes()
			h.mockDB.EXPECT().CountUserOrdersOfTheDay(gomock.Any(), "test_user_id", gomock.Any()).Return(tt.ordered, nil).AnyTimes()

			wantSeatMenu := "sample-tea"
			switch {
			case tt.clear:
				wantSeatMenu = ""
			case tt.wantCode != "":
				wantSeatMenu = tt.wantCode
				h.mockDB.EXPECT().CreateOrderHistoryDoc(gomock.Any(), gomock.Any(), gomock.Any()).
					DoAndReturn(func(_ context.Context, _ *firestore.Transaction, doc repository.OrderHistoryDoc) error {
						assert.Equal(t, tt.wantCode, doc.MenuCode)
						return nil
					}).Times(1)
			default:
				h.mockDB.EXPECT().CreateOrderHistoryDoc(gomock.Any(), gomock.Any(), gomock.Any()).Times(0)
			}
			if tt.clear || tt.wantCode != "" {
				h.mockDB.EXPECT().UpdateSeat(gomock.Any(), gomock.Any(), gomock.Any(), false).
					DoAndReturn(func(_ context.Context, _ *firestore.Transaction, updated repository.SeatDoc, _ bool) error {
						assert.Equal(t, wantSeatMenu, updated.MenuCode)
						return nil
					}).Times(1)
			} else {
				h.mockDB.EXPECT().UpdateSeat(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Times(0)
			}

			require.NoError(t, h.app.Order(context.Background(), &utils.OrderOption{IntValue: tt.number, ClearFlag: tt.clear}))
			assert.Equal(t, []string{tt.wantReply}, h.posts)
		})
	}
}

func TestIn_WithMenuCatalog_EntersAndOnlyGuidesTheOrder(t *testing.T) {
	fixedNow := time.Date(2026, time.January, 1, 10, 0, 0, 0, timeutil.JapanLocation())
	const entered = "@テストユーザー さんが作業を始めました🔥（最大60分、1番席）"
	const exitHint = "終わるときは「!out」で退室できます🚪"

	tests := []struct {
		name      string
		source    menuCatalogSource
		number    int
		wantReply string
		wantCode  string // 空なら注文履歴を作らず、席にも品を載せない
	}{
		{
			name: "販売中の番号は入室して注文も受け付ける", source: &fakeMenuCatalogSource{catalog: mustParseCatalog(t)}, number: 30,
			wantReply: entered + "見本のスープの注文を受け付けました🍽（本日1回目）", wantCode: "sample-soup",
		},
		{
			name: "終了した番号でも入室は成功し、注文だけ案内する", source: &fakeMenuCatalogSource{catalog: mustParseCatalog(t)}, number: 2,
			wantReply: entered + "2番の『見本のケーキ』は販売を終了しました🍽",
		},
		{
			name: "ない番号でも入室は成功し、注文だけ案内する", source: &fakeMenuCatalogSource{catalog: mustParseCatalog(t)}, number: 41,
			wantReply: entered + "41番のメニューは見つかりません📋",
		},
		{
			name: "一覧を読めていなくても入室は成功し、注文だけ案内する", source: &fakeMenuCatalogSource{}, number: 1,
			wantReply: entered + "メニューを読み込めていません。注文は少し待ってからもう一度お願いします",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctrl := gomock.NewController(t)
			h := newMenuOrderHarness(t, ctrl, tt.source, fixedNow, false)
			h.mockDB.EXPECT().ReadSeat(gomock.Any(), gomock.Any(), 1, false).Return(repository.SeatDoc{}, status.Error(codes.NotFound, "")).AnyTimes()
			h.mockDB.EXPECT().ReadSeatWithUserID(gomock.Any(), gomock.Any(), "test_user_id", gomock.Any()).Return(repository.SeatDoc{}, status.Error(codes.NotFound, "")).AnyTimes()
			h.mockDB.EXPECT().ReadSystemConstantsConfig(gomock.Any(), gomock.Any()).Return(h.app.Configs.Constants, nil).AnyTimes()
			h.mockDB.EXPECT().ReadSeatLimitsWHITEListWithSeatIDAndUserID(gomock.Any(), gomock.Any(), "test_user_id", gomock.Any()).Return(nil, nil).AnyTimes()
			h.mockDB.EXPECT().ReadSeatLimitsBLACKListWithSeatIDAndUserID(gomock.Any(), gomock.Any(), "test_user_id", gomock.Any()).Return(nil, nil).AnyTimes()
			h.mockDB.EXPECT().GetEnterRoomUserActivityDocIDsAfterDateForUserAndSeat(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return(nil, nil).AnyTimes()
			h.mockDB.EXPECT().GetExitRoomUserActivityDocIDsAfterDateForUserAndSeat(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return(nil, nil).AnyTimes()
			h.mockDB.EXPECT().ReadGeneralSeats(gomock.Any()).Return(nil, nil).AnyTimes()
			h.mockDB.EXPECT().ReadMemberSeats(gomock.Any()).Return(nil, nil).AnyTimes()
			h.mockDB.EXPECT().UpdateUserLastEnteredDate(gomock.Any(), "test_user_id", gomock.Any()).Return(nil).AnyTimes()
			h.mockDB.EXPECT().UpdateUserIsContinuousActiveAndCurrentActivityStateStarted(gomock.Any(), gomock.Any(), "test_user_id", gomock.Any(), gomock.Any()).Return(nil).AnyTimes()
			h.mockDB.EXPECT().CreateUserActivityDoc(gomock.Any(), gomock.Any(), gomock.Any()).Return(nil).AnyTimes()
			h.mockDB.EXPECT().CountUserOrdersOfTheDay(gomock.Any(), "test_user_id", gomock.Any()).Return(int64(0), nil).AnyTimes()
			h.mockDB.EXPECT().CreateSeat(gomock.Any(), gomock.Any(), false).
				DoAndReturn(func(_ *firestore.Transaction, seat repository.SeatDoc, _ bool) error {
					assert.Equal(t, 1, seat.SeatID)
					assert.Equal(t, tt.wantCode, seat.MenuCode)
					return nil
				}).Times(1)
			if tt.wantCode != "" {
				h.mockDB.EXPECT().CreateOrderHistoryDoc(gomock.Any(), gomock.Any(), gomock.Any()).
					DoAndReturn(func(_ context.Context, _ *firestore.Transaction, doc repository.OrderHistoryDoc) error {
						assert.Equal(t, tt.wantCode, doc.MenuCode)
						return nil
					}).Times(1)
			} else {
				h.mockDB.EXPECT().CreateOrderHistoryDoc(gomock.Any(), gomock.Any(), gomock.Any()).Times(0)
			}

			inOption := utils.InOption{
				IsSeatIDSet: true,
				SeatID:      1,
				MinWorkOrderOption: &utils.MinWorkOrderOption{
					IsDurationMinSet: true, DurationMin: 60,
					IsOrderSet: true, OrderNum: tt.number,
				},
			}
			require.NoError(t, h.app.In(context.Background(), &inOption))
			assert.Equal(t, []string{tt.wantReply + exitHint}, h.posts)
		})
	}
}

func TestIn_WithMenuCatalog_SeatedUserKeepsCurrentMenuWhenOrderIsUnavailable(t *testing.T) {
	fixedNow := time.Date(2026, time.January, 1, 10, 0, 0, 0, timeutil.JapanLocation())
	ctrl := gomock.NewController(t)
	h := newMenuOrderHarness(t, ctrl, &fakeMenuCatalogSource{catalog: mustParseCatalog(t)}, fixedNow, false)
	currentSeat := repository.SeatDoc{
		SeatID: 1, UserID: "test_user_id", SessionID: "session-stay", UserDisplayName: "テストユーザー",
		WorkName: "元の作業", MenuCode: "sample-tea", State: repository.WorkState,
		EnteredAt: fixedNow.Add(-10 * time.Minute), Until: fixedNow.Add(50 * time.Minute),
		CurrentStateStartedAt: fixedNow.Add(-10 * time.Minute), CurrentStateUntil: fixedNow.Add(50 * time.Minute),
		CurrentSegmentStartedAt: fixedNow.Add(-10 * time.Minute),
	}
	h.mockDB.EXPECT().ReadSeatWithUserID(gomock.Any(), gomock.Any(), "test_user_id", false).Return(currentSeat, nil).AnyTimes()
	h.mockDB.EXPECT().ReadSeatWithUserID(gomock.Any(), gomock.Any(), "test_user_id", true).Return(repository.SeatDoc{}, status.Error(codes.NotFound, "")).AnyTimes()
	h.mockDB.EXPECT().CountUserOrdersOfTheDay(gomock.Any(), "test_user_id", gomock.Any()).Return(int64(0), nil).AnyTimes()
	h.mockDB.EXPECT().CreateOrderHistoryDoc(gomock.Any(), gomock.Any(), gomock.Any()).Times(0)
	h.mockDB.EXPECT().CreateWorkSegmentDoc(gomock.Any(), gomock.Any(), gomock.Any()).Return(nil).Times(1)
	h.mockDB.EXPECT().UpdateSeat(gomock.Any(), gomock.Any(), gomock.Any(), false).
		DoAndReturn(func(_ context.Context, _ *firestore.Transaction, seat repository.SeatDoc, _ bool) error {
			assert.Equal(t, "新作業", seat.WorkName, "作業名の更新は成功する")
			assert.Equal(t, "sample-tea", seat.MenuCode, "終了した品を注文しても、席の今の品は変えない")
			return nil
		}).Times(1)

	inOption := utils.InOption{
		MinWorkOrderOption: &utils.MinWorkOrderOption{IsWorkNameSet: true, WorkName: "新作業", IsOrderSet: true, OrderNum: 2},
	}
	require.NoError(t, h.app.In(context.Background(), &inOption))
	assert.Equal(t,
		[]string{"@テストユーザー さんは1番席に座っています🪑作業内容を\"新作業\"に更新しました✍️（1番席）2番の『見本のケーキ』は販売を終了しました🍽"},
		h.posts)
}

func TestRefreshMenuCatalog(t *testing.T) {
	require.NoError(t, i18n.LoadLocaleFolderFS())
	newApp := func(source menuCatalogSource) (*WorkspaceApp, *recordingOwnerBot) {
		bot := &recordingOwnerBot{}
		return &WorkspaceApp{alertOwnerBot: bot, menuCatalog: source}, bot
	}

	t.Run("一覧が設定されていなければ何もしない", func(t *testing.T) {
		app, bot := newApp(nil)
		app.RefreshMenuCatalog(context.Background())
		assert.Empty(t, bot.messages)
	})

	t.Run("新しい一覧に替わったら販売中の品数を1回知らせる", func(t *testing.T) {
		app, bot := newApp(&fakeMenuCatalogSource{results: []menucatalog.RefreshResult{
			{Attempted: true, Updated: true, OnSaleCount: 31},
			{Attempted: true},
			{},
		}})
		for range 3 {
			app.RefreshMenuCatalog(context.Background())
		}
		assert.Equal(t, []string{"メニューの一覧を読み込みました（販売中31品）"}, bot.messages)
	})

	const failed = "メニューの一覧を10回続けて読み込めていません（menu catalog fetch failed: status 403）。"
	for _, tt := range []struct {
		name    string
		catalog *menucatalog.Catalog // 最後に読めた一覧
		want    string
	}{
		{"前に読めた一覧で続けている", mustParseCatalog(t), failed + "最後に読めた一覧で続けています。"},
		{"まだ一度も読めていない", nil, failed + "まだ一度も読み込めていないため、注文を受け付けられていません。"},
	} {
		t.Run("連続の失敗が10回に達したときだけ、注文の状態を添えて知らせる: "+tt.name, func(t *testing.T) {
			var results []menucatalog.RefreshResult
			for i := 1; i <= menucatalog.FailureNotifyThreshold+3; i++ {
				results = append(results, menucatalog.RefreshResult{
					Attempted:           true,
					Err:                 &menucatalog.FetchError{Kind: "status", Status: 403},
					ConsecutiveFailures: i,
					NotifyFailure:       i == menucatalog.FailureNotifyThreshold,
				})
			}
			app, bot := newApp(&fakeMenuCatalogSource{catalog: tt.catalog, results: results})
			for range results {
				app.RefreshMenuCatalog(context.Background())
			}
			// 全文を比べ、取得先の URL が入らないことも合わせて確かめる。
			assert.Equal(t, []string{tt.want}, bot.messages)
		})
	}
}

func TestConfigureMenuCatalog(t *testing.T) {
	t.Run("未設定なら従来どおり Firestore の menu を使う", func(t *testing.T) {
		app := &WorkspaceApp{SortedMenuItems: decoyMenuItems}
		app.ConfigureMenuCatalog(context.Background(), "")
		assert.Nil(t, app.menuCatalog)
		item, unavailable, err := app.resolveMenuOrder(2)
		require.NoError(t, err)
		assert.Nil(t, unavailable)
		assert.Equal(t, "decoy-b", item.Code)
		_, _, err = app.resolveMenuOrder(3)
		assert.Error(t, err, "従来どおり、範囲外は誤りとして扱う")
	})

	t.Run("空白だけの値は、配信画面と同じく未設定として扱う", func(t *testing.T) {
		app := &WorkspaceApp{SortedMenuItems: decoyMenuItems}
		app.ConfigureMenuCatalog(context.Background(), " \t\n")
		assert.Nil(t, app.menuCatalog)
	})

	t.Run("設定されたら、読めるまでは一覧を読めていない状態になる", func(t *testing.T) {
		app := &WorkspaceApp{SortedMenuItems: decoyMenuItems}
		app.ConfigureMenuCatalog(context.Background(), "https://example.com/menu.json")
		require.NotNil(t, app.menuCatalog)
		_, unavailable, err := app.resolveMenuOrder(1)
		require.NoError(t, err)
		require.NotNil(t, unavailable, "Firestore の品に切り替えない")
	})
}
