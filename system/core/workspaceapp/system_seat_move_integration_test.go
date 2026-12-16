//go:build integration

package workspaceapp

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"

	"cloud.google.com/go/firestore"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/api/youtube/v3"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"app.modules/core/i18n"
	"app.modules/core/moderatorbot"
	"app.modules/core/repository"
	"app.modules/core/timeutil"
	"app.modules/core/utils"
	"app.modules/internal/integrationtest"
)

// recordingLiveChatBot はライブチャットへの投稿内容を記録する。
type recordingLiveChatBot struct {
	mu       sync.Mutex
	messages []string
}

func (b *recordingLiveChatBot) ListMessages(context.Context, string) ([]*youtube.LiveChatMessage, string, int, error) {
	return nil, "", 0, nil
}

func (b *recordingLiveChatBot) PostMessage(_ context.Context, message string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.messages = append(b.messages, message)
	return nil
}

func (b *recordingLiveChatBot) BanUser(context.Context, string) error { return nil }

func (b *recordingLiveChatBot) Messages() []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]string(nil), b.messages...)
}

type systemSeatMoveFixture struct {
	repo   *repository.FirestoreControllerImplements
	app    *WorkspaceApp
	bot    *recordingLiveChatBot
	userID string
	now    time.Time
}

func newSystemSeatMoveFixture(t *testing.T, constants repository.ConstantsConfigDoc, seat repository.SeatDoc) systemSeatMoveFixture {
	t.Helper()
	integrationtest.ResetFirestore(t)
	require.NoError(t, i18n.LoadLocaleFolderFS())
	repo := integrationtest.NewFirestoreController(t)
	ctx := context.Background()
	now := time.Date(2026, 10, 24, 12, 0, 0, 0, timeutil.JapanLocation())

	_, err := repo.FirestoreClient().Collection(repository.CONFIG).Doc(repository.SystemConstantsConfigDocName).Set(ctx, constants)
	require.NoError(t, err)
	require.NoError(t, repo.CreateUser(ctx, nil, seat.UserID, repository.UserDoc{IsContinuousActive: true, CurrentActivityStateStarted: seat.EnteredAt}))
	require.NoError(t, repo.FirestoreClient().RunTransaction(ctx, func(ctx context.Context, tx *firestore.Transaction) error {
		if err := repo.CreateSeat(tx, seat, false); err != nil {
			return fmt.Errorf("create fixture seat: %w", err)
		}
		if err := repo.CreateUserActivityDoc(ctx, tx, repository.UserActivityDoc{
			UserID:       seat.UserID,
			ActivityType: repository.EnterRoomActivity,
			SeatID:       seat.SeatID,
			TakenAt:      seat.EnteredAt,
		}); err != nil {
			return fmt.Errorf("create fixture enter activity: %w", err)
		}
		return nil
	}))

	bot := &recordingLiveChatBot{}
	app := &WorkspaceApp{
		Configs:       &Configs{Constants: constants},
		Repository:    repo,
		LiveChatBot:   bot,
		alertOwnerBot: moderatorbot.DummyMessageBot{},
		// 移動元のメニューコードは現在のメニュー一覧に存在しなくても引き継がれる。
		SortedMenuItems: []repository.MenuDoc{{Code: "another-menu", Name: "別メニュー"}},
		nowFunc:         func() time.Time { return now },
	}
	return systemSeatMoveFixture{repo: repo, app: app, bot: bot, userID: seat.UserID, now: now}
}

func (f systemSeatMoveFixture) requireMovedWithMenuAndNoOrder(t *testing.T, fromSeatID, wantSeatID int, wantMenuCode, wantWorkName string) {
	t.Helper()
	ctx := context.Background()
	_, err := f.repo.ReadSeat(ctx, nil, fromSeatID, false)
	require.Equal(t, codes.NotFound, status.Code(err), "移動元の座席が残っている")

	moved, err := f.repo.ReadSeatWithUserID(ctx, f.userID, false)
	require.NoError(t, err)
	assert.Equal(t, wantSeatID, moved.SeatID)
	assert.Equal(t, wantMenuCode, moved.MenuCode, "メニューを引き継ぐ")
	assert.Equal(t, wantWorkName, moved.WorkName)

	orders, err := f.repo.FirestoreClient().Collection(repository.OrderHistory).Where(repository.UserIDDocProperty, "==", f.userID).Documents(ctx).GetAll()
	require.NoError(t, err)
	assert.Empty(t, orders, "システム都合の席移動は注文履歴を作らない")
	count, err := f.repo.CountUserOrdersOfTheDay(ctx, f.userID, f.now)
	require.NoError(t, err)
	assert.Zero(t, count, "システム都合の席移動は当日の注文回数を増やさない")
}

func longSittingSeat(now time.Time, seatID int) repository.SeatDoc {
	enteredAt := now.Add(-100 * time.Minute)
	return repository.SeatDoc{
		SeatID:                  seatID,
		UserID:                  "UCsyntheticForceMove00001",
		SessionID:               "synthetic-force-move-session",
		UserDisplayName:         "長時間ユーザー",
		WorkName:                "読書",
		MenuCode:                "retired-menu",
		State:                   repository.WorkState,
		EnteredAt:               enteredAt,
		Until:                   now.Add(60 * time.Minute),
		CurrentStateStartedAt:   enteredAt,
		CurrentStateUntil:       now.Add(60 * time.Minute),
		CurrentSegmentStartedAt: enteredAt,
	}
}

// 長時間入室制限による強制席移動は、メニューを引き継ぎ、注文回数を増やさない。
func TestOrganizeDBForceMoveCarriesMenuWithoutCountingOrder(t *testing.T) {
	integrationtest.RequireFirestoreEmulator(t)
	now := time.Date(2026, 10, 24, 12, 0, 0, 0, timeutil.JapanLocation())
	constants := repository.ConstantsConfigDoc{
		MaxSeats:                      3,
		MaxWorkTimeMin:                300,
		MaxDailyOrderCount:            1,
		RecentRangeMin:                180,
		RecentThresholdMin:            60,
		LongTimeSittingPenaltyMinutes: 30,
		MinimumCheckLongTimeSittingIntervalMinutes: 10,
	}
	seat := longSittingSeat(now, 1)
	f := newSystemSeatMoveFixture(t, constants, seat)
	ctx := context.Background()
	snapshot, err := f.repo.ReadSeat(ctx, nil, seat.SeatID, false)
	require.NoError(t, err)

	require.NoError(t, f.app.OrganizeDBForceMove(ctx, []repository.SeatDoc{snapshot}, false))

	f.requireMovedWithMenuAndNoOrder(t, seat.SeatID, 2, seat.MenuCode, seat.WorkName)
	blackList, err := f.repo.ReadSeatLimitsBLACKListWithSeatIDAndUserID(ctx, seat.SeatID, f.userID, false)
	require.NoError(t, err)
	assert.Len(t, blackList, 1)
}

// 座席数の削減に伴う席移動は、メニューを引き継ぎ、注文回数を増やさない。
func TestAdjustGeneralSeatsShrinkCarriesMenuWithoutCountingOrder(t *testing.T) {
	integrationtest.RequireFirestoreEmulator(t)
	now := time.Date(2026, 10, 24, 12, 0, 0, 0, timeutil.JapanLocation())
	constants := repository.ConstantsConfigDoc{
		MaxSeats:           3,
		DesiredMaxSeats:    2,
		MaxWorkTimeMin:     300,
		MaxDailyOrderCount: 1,
		RecentRangeMin:     180,
		RecentThresholdMin: 600,
		MinimumCheckLongTimeSittingIntervalMinutes: 10,
	}
	seat := longSittingSeat(now, 3)
	f := newSystemSeatMoveFixture(t, constants, seat)
	ctx := context.Background()

	require.NoError(t, f.app.adjustGeneralSeats(ctx, constants))

	f.requireMovedWithMenuAndNoOrder(t, seat.SeatID, 1, seat.MenuCode, seat.WorkName)
	updated, err := f.repo.ReadSystemConstantsConfig(ctx, nil)
	require.NoError(t, err)
	assert.Equal(t, constants.DesiredMaxSeats, updated.MaxSeats)
}

// abortOnceRepository は最初の CreateSeat だけ Aborted を返し、Firestore クライアント自身にトランザクションをリトライさせる。
type abortOnceRepository struct {
	*repository.FirestoreControllerImplements
	aborted bool
}

func (r *abortOnceRepository) CreateSeat(tx *firestore.Transaction, seat repository.SeatDoc, isMemberSeat bool) error {
	if !r.aborted {
		r.aborted = true
		return fmt.Errorf("create seat: %w", status.Error(codes.Aborted, "synthetic contention"))
	}
	if err := r.FirestoreControllerImplements.CreateSeat(tx, seat, isMemberSeat); err != nil {
		return fmt.Errorf("create seat: %w", err)
	}
	return nil
}

// Firestore がトランザクションをリトライしても、返信は1回だけで、座席制限リストへの登録も重複しない。
func TestInRetriedByFirestoreRepliesOnceAndRegistersSeatLimitOnce(t *testing.T) {
	integrationtest.RequireFirestoreEmulator(t)
	integrationtest.ResetFirestore(t)
	require.NoError(t, i18n.LoadLocaleFolderFS())
	repo := integrationtest.NewFirestoreController(t)
	ctx := context.Background()
	now := time.Date(2026, 10, 24, 12, 0, 0, 0, timeutil.JapanLocation())
	const userID = "UCsyntheticRetry000000001"
	constants := repository.ConstantsConfigDoc{
		MaxSeats:           3,
		MaxWorkTimeMin:     300,
		RecentRangeMin:     180,
		RecentThresholdMin: 60,
		MinimumCheckLongTimeSittingIntervalMinutes: 10,
	}
	_, err := repo.FirestoreClient().Collection(repository.CONFIG).Doc(repository.SystemConstantsConfigDocName).Set(ctx, constants)
	require.NoError(t, err)
	require.NoError(t, repo.CreateUser(ctx, nil, userID, repository.UserDoc{IsContinuousActive: true, CurrentActivityStateStarted: now}))

	wrapped := &abortOnceRepository{FirestoreControllerImplements: repo}
	bot := &recordingLiveChatBot{}
	app := &WorkspaceApp{
		Configs:       &Configs{Constants: constants},
		Repository:    wrapped,
		LiveChatBot:   bot,
		alertOwnerBot: moderatorbot.DummyMessageBot{},
		nowFunc:       func() time.Time { return now },
	}
	app.SetProcessedUser(userID, "リトライ", "", false, false, false)
	option := utils.InOption{IsSeatIDSet: true, SeatID: 0, MinWorkOrderOption: &utils.MinWorkOrderOption{IsWorkNameSet: true, WorkName: "作業", IsDurationMinSet: true, DurationMin: 30}}

	require.NoError(t, app.In(ctx, &option))

	require.True(t, wrapped.aborted, "トランザクションがリトライされていない")
	assert.Len(t, bot.Messages(), 1)
	seat, err := repo.ReadSeatWithUserID(ctx, userID, false)
	require.NoError(t, err)
	assert.Equal(t, 1, seat.SeatID)
	whiteList, err := repo.ReadSeatLimitsWHITEListWithSeatIDAndUserID(ctx, seat.SeatID, userID, false)
	require.NoError(t, err)
	assert.Len(t, whiteList, 1)
}

// abortConstantsReadOnceRepository はトランザクション内の最初の config/constants 読み取りだけ Aborted を返し、
// Firestore クライアント自身にトランザクションをリトライさせる。
type abortConstantsReadOnceRepository struct {
	*repository.FirestoreControllerImplements
	aborted bool
}

func (r *abortConstantsReadOnceRepository) ReadSystemConstantsConfig(ctx context.Context, tx *firestore.Transaction) (repository.ConstantsConfigDoc, error) {
	if tx != nil && !r.aborted {
		r.aborted = true
		return repository.ConstantsConfigDoc{}, fmt.Errorf("read constants: %w", status.Error(codes.Aborted, "synthetic cross-transaction contention"))
	}
	constants, err := r.FirestoreControllerImplements.ReadSystemConstantsConfig(ctx, tx)
	if err != nil {
		return repository.ConstantsConfigDoc{}, fmt.Errorf("read constants: %w", err)
	}
	return constants, nil
}

// 席数の上限をトランザクション内で読む座席割り当ては、その読み取りが Aborted になっても、
// 呼び出し元までのエラーラップが %w でつながっていれば Firestore クライアントに再試行され、入室できる。
func TestInRetriedWhenConstantsReadIsAborted(t *testing.T) {
	integrationtest.RequireFirestoreEmulator(t)
	integrationtest.ResetFirestore(t)
	require.NoError(t, i18n.LoadLocaleFolderFS())
	repo := integrationtest.NewFirestoreController(t)
	ctx := context.Background()
	now := time.Date(2026, 10, 24, 12, 0, 0, 0, timeutil.JapanLocation())
	const userID = "UCsyntheticConstantsAbort1"
	constants := repository.ConstantsConfigDoc{
		MaxSeats:           3,
		MaxWorkTimeMin:     300,
		RecentRangeMin:     180,
		RecentThresholdMin: 60,
		MinimumCheckLongTimeSittingIntervalMinutes: 10,
	}
	_, err := repo.FirestoreClient().Collection(repository.CONFIG).Doc(repository.SystemConstantsConfigDocName).Set(ctx, constants)
	require.NoError(t, err)
	require.NoError(t, repo.CreateUser(ctx, nil, userID, repository.UserDoc{IsContinuousActive: true, CurrentActivityStateStarted: now}))

	wrapped := &abortConstantsReadOnceRepository{FirestoreControllerImplements: repo}
	bot := &recordingLiveChatBot{}
	app := &WorkspaceApp{
		Configs:       &Configs{Constants: constants},
		Repository:    wrapped,
		LiveChatBot:   bot,
		alertOwnerBot: moderatorbot.DummyMessageBot{},
		nowFunc:       func() time.Time { return now },
	}
	app.SetProcessedUser(userID, "競合リトライ", "", false, false, false)
	option := utils.InOption{IsSeatIDSet: true, SeatID: 0, MinWorkOrderOption: &utils.MinWorkOrderOption{IsWorkNameSet: true, WorkName: "作業", IsDurationMinSet: true, DurationMin: 30}}

	require.NoError(t, app.In(ctx, &option))

	require.True(t, wrapped.aborted, "設定の読み取りが Aborted になっていない")
	assert.Len(t, bot.Messages(), 1)
	seat, err := repo.ReadSeatWithUserID(ctx, userID, false)
	require.NoError(t, err)
	assert.Equal(t, 1, seat.SeatID)
}

// 席番号なしの /in・!in によるルーム間移動（通常席↔メンバー席）と非メンバーの拒否を Firestore Emulator 上で検証する。
func TestInSwitchesRoomWithoutSeatID(t *testing.T) {
	integrationtest.RequireFirestoreEmulator(t)
	integrationtest.ResetFirestore(t)
	require.NoError(t, i18n.LoadLocaleFolderFS())
	repo := integrationtest.NewFirestoreController(t)
	ctx := context.Background()
	now := time.Date(2026, 10, 24, 12, 0, 0, 0, timeutil.JapanLocation())
	enteredAt := now.Add(-15 * time.Minute)
	const (
		memberUserID    = "UCsyntheticRoomSwitch0001"
		nonMemberUserID = "UCsyntheticRoomSwitch0002"
	)
	constants := repository.ConstantsConfigDoc{
		YoutubeMembershipEnabled: true,
		MaxSeats:                 2,
		MemberMaxSeats:           1,
		MaxWorkTimeMin:           300,
		DefaultWorkTimeMin:       120,
		MaxDailyOrderCount:       5,
		RecentRangeMin:           180,
		RecentThresholdMin:       60,
		MinimumCheckLongTimeSittingIntervalMinutes: 10,
	}
	_, err := repo.FirestoreClient().Collection(repository.CONFIG).Doc(repository.SystemConstantsConfigDocName).Set(ctx, constants)
	require.NoError(t, err)
	require.NoError(t, repo.CreateUser(ctx, nil, memberUserID, repository.UserDoc{DefaultStudyMin: 100, IsContinuousActive: true, CurrentActivityStateStarted: enteredAt}))
	require.NoError(t, repo.CreateUser(ctx, nil, nonMemberUserID, repository.UserDoc{DefaultStudyMin: 100, IsContinuousActive: true, CurrentActivityStateStarted: enteredAt}))

	memberGeneralSeat := repository.SeatDoc{
		SeatID:                  1,
		UserID:                  memberUserID,
		SessionID:               "synthetic-room-switch-member",
		UserDisplayName:         "メンバーユーザー",
		WorkName:                "英語",
		State:                   repository.WorkState,
		EnteredAt:               enteredAt,
		Until:                   now.Add(45 * time.Minute),
		CurrentStateStartedAt:   enteredAt,
		CurrentStateUntil:       now.Add(45 * time.Minute),
		CurrentSegmentStartedAt: enteredAt,
	}
	nonMemberGeneralSeat := repository.SeatDoc{
		SeatID:                  2,
		UserID:                  nonMemberUserID,
		SessionID:               "synthetic-room-switch-nonmember",
		UserDisplayName:         "非メンバーユーザー",
		WorkName:                "読書",
		State:                   repository.WorkState,
		EnteredAt:               enteredAt,
		Until:                   now.Add(45 * time.Minute),
		CurrentStateStartedAt:   enteredAt,
		CurrentStateUntil:       now.Add(45 * time.Minute),
		CurrentSegmentStartedAt: enteredAt,
	}
	require.NoError(t, repo.FirestoreClient().RunTransaction(ctx, func(ctx context.Context, tx *firestore.Transaction) error {
		for _, seat := range []repository.SeatDoc{memberGeneralSeat, nonMemberGeneralSeat} {
			if err := repo.CreateSeat(tx, seat, false); err != nil {
				return fmt.Errorf("create fixture seat %d: %w", seat.SeatID, err)
			}
			// 実運用の enterRoom と同様に EnterRoomActivity も同時に作成し、
			// 退室後の着席時間計算が RecentRangeMin 全体に丸められないようにする。
			if err := repo.CreateUserActivityDoc(ctx, tx, repository.UserActivityDoc{
				UserID:       seat.UserID,
				ActivityType: repository.EnterRoomActivity,
				SeatID:       seat.SeatID,
				TakenAt:      seat.EnteredAt,
			}); err != nil {
				return fmt.Errorf("create fixture enter activity for seat %d: %w", seat.SeatID, err)
			}
		}
		return nil
	}))

	bot := &recordingLiveChatBot{}
	app := &WorkspaceApp{
		Configs:         &Configs{Constants: constants},
		Repository:      repo,
		LiveChatBot:     bot,
		alertOwnerBot:   moderatorbot.DummyMessageBot{},
		SortedMenuItems: []repository.MenuDoc{{Code: "black-tea", Name: "紅茶"}},
		nowFunc:         func() time.Time { return now },
	}

	// 1. 通常席在席中のメンバーが席番号なし /in（order付き・minなし）でメンバー席 VIP1 へ移動する。
	app.SetProcessedUser(memberUserID, "メンバーユーザー", "", false, false, true)
	toMemberOpt := utils.InOption{
		IsSeatIDSet:        false,
		IsMemberSeat:       true,
		MinWorkOrderOption: &utils.MinWorkOrderOption{IsOrderSet: true, OrderNum: 1},
	}
	require.NoError(t, app.In(ctx, &toMemberOpt))

	_, err = repo.ReadSeat(ctx, nil, 1, false)
	require.Equal(t, codes.NotFound, status.Code(err), "移動元の通常席は削除されている")
	memberSeat, err := repo.ReadSeatWithUserID(ctx, memberUserID, true)
	require.NoError(t, err)
	assert.Equal(t, 1, memberSeat.SeatID)
	assert.Equal(t, "英語", memberSeat.WorkName)
	assert.Equal(t, "black-tea", memberSeat.MenuCode)
	assert.True(t, memberSeat.Until.Equal(now.Add(45*time.Minute)), "min未指定時は残り作業時間を引き継ぐ")

	orderDocs, err := repo.FirestoreClient().Collection(repository.OrderHistory).Where(repository.UserIDDocProperty, "==", memberUserID).Documents(ctx).GetAll()
	require.NoError(t, err)
	require.Len(t, orderDocs, 1)
	var orderDoc repository.OrderHistoryDoc
	require.NoError(t, orderDocs[0].DataTo(&orderDoc))
	assert.Equal(t, 1, orderDoc.SeatID)
	assert.True(t, orderDoc.IsMemberSeat)
	assert.Equal(t, "black-tea", orderDoc.MenuCode)

	// 2. メンバー席在席中のユーザーが席番号なし !in で通常席へ移動する。
	toGeneralOpt := utils.InOption{
		IsSeatIDSet:        false,
		IsMemberSeat:       false,
		MinWorkOrderOption: &utils.MinWorkOrderOption{},
	}
	require.NoError(t, app.In(ctx, &toGeneralOpt))

	_, err = repo.ReadSeat(ctx, nil, 1, true)
	require.Equal(t, codes.NotFound, status.Code(err), "移動元のメンバー席は削除されている")
	generalSeat, err := repo.ReadSeatWithUserID(ctx, memberUserID, false)
	require.NoError(t, err)
	assert.Equal(t, 1, generalSeat.SeatID)
	assert.Equal(t, "英語", generalSeat.WorkName)
	assert.Equal(t, "black-tea", generalSeat.MenuCode)

	// 3. 通常席在席中の非メンバーが /in しても拒否され、現在の通常席が維持される。
	app.SetProcessedUser(nonMemberUserID, "非メンバーユーザー", "", false, false, false)
	nonMemberOpt := utils.InOption{
		IsSeatIDSet:        false,
		IsMemberSeat:       true,
		MinWorkOrderOption: &utils.MinWorkOrderOption{},
	}
	require.NoError(t, app.In(ctx, &nonMemberOpt))

	keptSeat, err := repo.ReadSeatWithUserID(ctx, nonMemberUserID, false)
	require.NoError(t, err)
	assert.Equal(t, 2, keptSeat.SeatID)
	_, err = repo.ReadSeatWithUserID(ctx, nonMemberUserID, true)
	require.Equal(t, codes.NotFound, status.Code(err), "非メンバーはメンバー席に入室していない")
}

// 自分の座っている席番号を指定した !in は同一席に留まって指定オプションのみ更新し、
// 他人が座っている席番号を指定した !in は拒否され、
// メンバー席の同番号指定（/in）は別ルームへの席移動になることを Firestore Emulator 上で検証する。
func TestInWithOwnOrOtherUserSeatID(t *testing.T) {
	integrationtest.RequireFirestoreEmulator(t)
	integrationtest.ResetFirestore(t)
	require.NoError(t, i18n.LoadLocaleFolderFS())
	repo := integrationtest.NewFirestoreController(t)
	ctx := context.Background()
	now := time.Date(2026, 10, 24, 12, 0, 0, 0, timeutil.JapanLocation())
	enteredAt := now.Add(-15 * time.Minute)
	const (
		memberUserID = "UCsyntheticOwnSeat000001"
		otherUserID  = "UCsyntheticOwnSeat000002"
	)
	constants := repository.ConstantsConfigDoc{
		YoutubeMembershipEnabled: true,
		MaxSeats:                 2,
		MemberMaxSeats:           1,
		MaxWorkTimeMin:           300,
		DefaultWorkTimeMin:       120,
		MaxDailyOrderCount:       5,
		RecentRangeMin:           180,
		RecentThresholdMin:       60,
		MinimumCheckLongTimeSittingIntervalMinutes: 10,
	}
	_, err := repo.FirestoreClient().Collection(repository.CONFIG).Doc(repository.SystemConstantsConfigDocName).Set(ctx, constants)
	require.NoError(t, err)
	require.NoError(t, repo.CreateUser(ctx, nil, memberUserID, repository.UserDoc{DefaultStudyMin: 100, IsContinuousActive: true, CurrentActivityStateStarted: enteredAt}))
	require.NoError(t, repo.CreateUser(ctx, nil, otherUserID, repository.UserDoc{DefaultStudyMin: 100, IsContinuousActive: true, CurrentActivityStateStarted: enteredAt}))

	memberGeneralSeat := repository.SeatDoc{
		SeatID:                  1,
		UserID:                  memberUserID,
		SessionID:               "synthetic-own-seat-member",
		UserDisplayName:         "メンバーユーザー",
		WorkName:                "英語",
		State:                   repository.WorkState,
		EnteredAt:               enteredAt,
		Until:                   now.Add(45 * time.Minute),
		CurrentStateStartedAt:   enteredAt,
		CurrentStateUntil:       now.Add(45 * time.Minute),
		CurrentSegmentStartedAt: enteredAt,
	}
	otherGeneralSeat := repository.SeatDoc{
		SeatID:                  2,
		UserID:                  otherUserID,
		SessionID:               "synthetic-own-seat-other",
		UserDisplayName:         "他席ユーザー",
		WorkName:                "読書",
		State:                   repository.WorkState,
		EnteredAt:               enteredAt,
		Until:                   now.Add(45 * time.Minute),
		CurrentStateStartedAt:   enteredAt,
		CurrentStateUntil:       now.Add(45 * time.Minute),
		CurrentSegmentStartedAt: enteredAt,
	}
	require.NoError(t, repo.FirestoreClient().RunTransaction(ctx, func(ctx context.Context, tx *firestore.Transaction) error {
		for _, seat := range []repository.SeatDoc{memberGeneralSeat, otherGeneralSeat} {
			if err := repo.CreateSeat(tx, seat, false); err != nil {
				return fmt.Errorf("create fixture seat %d: %w", seat.SeatID, err)
			}
			if err := repo.CreateUserActivityDoc(ctx, tx, repository.UserActivityDoc{
				UserID:       seat.UserID,
				ActivityType: repository.EnterRoomActivity,
				SeatID:       seat.SeatID,
				TakenAt:      seat.EnteredAt,
			}); err != nil {
				return fmt.Errorf("create fixture enter activity for seat %d: %w", seat.SeatID, err)
			}
		}
		return nil
	}))

	bot := &recordingLiveChatBot{}
	app := &WorkspaceApp{
		Configs:         &Configs{Constants: constants},
		Repository:      repo,
		LiveChatBot:     bot,
		alertOwnerBot:   moderatorbot.DummyMessageBot{},
		SortedMenuItems: []repository.MenuDoc{{Code: "black-tea", Name: "紅茶"}},
		nowFunc:         func() time.Time { return now },
	}

	// 1. 通常席1番在席のメンバーが自分の席番号(!1)とwork/minを指定すると、同一席に留まってオプションが更新される。
	app.SetProcessedUser(memberUserID, "メンバーユーザー", "", false, false, true)
	stayOpt := utils.InOption{
		IsSeatIDSet:  true,
		SeatID:       1,
		IsMemberSeat: false,
		MinWorkOrderOption: &utils.MinWorkOrderOption{
			IsWorkNameSet:    true,
			WorkName:         "フランス語",
			IsDurationMinSet: true,
			DurationMin:      90,
		},
	}
	require.NoError(t, app.In(ctx, &stayOpt))

	stayedSeat, err := repo.ReadSeatWithUserID(ctx, memberUserID, false)
	require.NoError(t, err)
	assert.Equal(t, 1, stayedSeat.SeatID)
	assert.Equal(t, memberGeneralSeat.SessionID, stayedSeat.SessionID, "同一席に留まるためセッションは変わらない")
	assert.Equal(t, "フランス語", stayedSeat.WorkName)
	// 初期のUntil（now + 45分）とは異なる値になる min 90 を指定し、更新が永続化されていることを検証する。
	assert.True(t, stayedSeat.Until.Equal(enteredAt.Add(90*time.Minute)), "入室起点の指定作業時間が反映される")
	assert.True(t, stayedSeat.CurrentStateUntil.Equal(enteredAt.Add(90*time.Minute)), "作業中は現在状態の終了時刻も作業時間に追従する")
	generalSeats, err := repo.ReadGeneralSeats(ctx)
	require.NoError(t, err)
	assert.Len(t, generalSeats, 2, "席移動していないため通常席のドキュメント構成は変わらない")
	require.Len(t, bot.Messages(), 1)
	assert.Contains(t, bot.Messages()[0], "1番席に座っています")
	assert.Contains(t, bot.Messages()[0], "フランス語")
	assert.Contains(t, bot.Messages()[0], "入室時間を90分に変更しました")

	// 2. 自分の席番号(!1)とorderを指定すると、現在席の注文履歴が作成される。
	orderOpt := utils.InOption{
		IsSeatIDSet:  true,
		SeatID:       1,
		IsMemberSeat: false,
		MinWorkOrderOption: &utils.MinWorkOrderOption{
			IsOrderSet: true,
			OrderNum:   1,
		},
	}
	require.NoError(t, app.In(ctx, &orderOpt))

	orderedSeat, err := repo.ReadSeatWithUserID(ctx, memberUserID, false)
	require.NoError(t, err)
	assert.Equal(t, "black-tea", orderedSeat.MenuCode)
	orderDocs, err := repo.FirestoreClient().Collection(repository.OrderHistory).Where(repository.UserIDDocProperty, "==", memberUserID).Documents(ctx).GetAll()
	require.NoError(t, err)
	require.Len(t, orderDocs, 1)
	var orderDoc repository.OrderHistoryDoc
	require.NoError(t, orderDocs[0].DataTo(&orderDoc))
	assert.Equal(t, 1, orderDoc.SeatID, "同一席留まりの注文は現在着席中の席番号を記録する")
	assert.False(t, orderDoc.IsMemberSeat)
	assert.Equal(t, "black-tea", orderDoc.MenuCode)

	// 3. 他人が座っている席番号(!1)を指定すると拒否され、指定したユーザーの現在席は維持される。
	app.SetProcessedUser(otherUserID, "他席ユーザー", "", false, false, false)
	rejectOpt := utils.InOption{
		IsSeatIDSet:        true,
		SeatID:             1,
		IsMemberSeat:       false,
		MinWorkOrderOption: &utils.MinWorkOrderOption{},
	}
	require.NoError(t, app.In(ctx, &rejectOpt))

	keptSeat, err := repo.ReadSeatWithUserID(ctx, otherUserID, false)
	require.NoError(t, err)
	assert.Equal(t, 2, keptSeat.SeatID)
	otherOrders, err := repo.FirestoreClient().Collection(repository.OrderHistory).Where(repository.UserIDDocProperty, "==", otherUserID).Documents(ctx).GetAll()
	require.NoError(t, err)
	assert.Empty(t, otherOrders, "拒否されたユーザーの注文履歴は増えない")
	require.Len(t, bot.Messages(), 3)
	assert.Contains(t, bot.Messages()[2], "その番号の席は今は使えません")

	// 4. 通常席1番在席のメンバーがメンバー席の同番号(/1)を指定すると、VIP1へ席移動する。
	app.SetProcessedUser(memberUserID, "メンバーユーザー", "", false, false, true)
	switchOpt := utils.InOption{
		IsSeatIDSet:        true,
		SeatID:             1,
		IsMemberSeat:       true,
		MinWorkOrderOption: &utils.MinWorkOrderOption{},
	}
	require.NoError(t, app.In(ctx, &switchOpt))

	_, err = repo.ReadSeat(ctx, nil, 1, false)
	require.Equal(t, codes.NotFound, status.Code(err), "移動元の通常席は削除されている")
	movedSeat, err := repo.ReadSeatWithUserID(ctx, memberUserID, true)
	require.NoError(t, err)
	assert.Equal(t, 1, movedSeat.SeatID)
	assert.Equal(t, "フランス語", movedSeat.WorkName, "作業名は移動元から引き継がれる")
	assert.Equal(t, "black-tea", movedSeat.MenuCode, "メニューは移動元から引き継がれる")
	assert.True(t, movedSeat.Until.Equal(now.Add(75*time.Minute)), "更新後の残り作業時間（90分 - 経過15分）を移動時点を起点に引き継ぐ")
	require.Len(t, bot.Messages(), 4)
	assert.Contains(t, bot.Messages()[3], "1→VIP1番席")
}

// recordingAlertBot はオーナー向けアラートの内容を記録する。
type recordingAlertBot struct {
	mu     sync.Mutex
	alerts []string
}

func (b *recordingAlertBot) SendMessage(_ context.Context, message string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.alerts = append(b.alerts, message)
	return nil
}

func (b *recordingAlertBot) SendMessageWithError(_ context.Context, message string, err error) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.alerts = append(b.alerts, fmt.Sprintf("%s: %v", message, err))
	return nil
}

func (b *recordingAlertBot) Alerts() []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]string(nil), b.alerts...)
}

// racingSeatRepository は、ユーザーの現在席をトランザクション外で取得した直後に任意の並行処理を差し込む。
// IsUserInRoom が在室側の検索に成功して1回、CurrentSeat が1回成功するため、
// 席が見つかった2回目の ReadSeatWithUserID の直後に afterCurrentSeatRead を1度だけ実行する。
type racingSeatRepository struct {
	*repository.FirestoreControllerImplements
	afterCurrentSeatRead func()
	foundCount           int
	fired                bool
}

func (r *racingSeatRepository) ReadSeatWithUserID(ctx context.Context, userID string, isMemberSeat bool) (repository.SeatDoc, error) {
	seat, err := r.FirestoreControllerImplements.ReadSeatWithUserID(ctx, userID, isMemberSeat)
	if err != nil {
		return seat, fmt.Errorf("read seat with user ID: %w", err)
	}
	r.foundCount++
	if r.foundCount == 2 && !r.fired {
		r.fired = true
		r.afterCurrentSeatRead()
	}
	return seat, nil
}

// 現在席の取得後・トランザクション内の読み取り前に自動退室が確定しても、
// /in・!in は退室済みのセッションを復活させず、再割り当て済みの後任の席も上書きしない。
func TestInDoesNotReviveSeatExitedConcurrentlyByAutoExit(t *testing.T) {
	integrationtest.RequireFirestoreEmulator(t)
	now := time.Date(2026, 10, 24, 12, 0, 0, 0, timeutil.JapanLocation())
	enteredAt := now.Add(-15 * time.Minute)
	const (
		userID      = "UCsyntheticAutoExitRace01"
		successorID = "UCsyntheticAutoExitRace02"
	)
	constants := repository.ConstantsConfigDoc{
		MaxSeats:           2,
		MaxWorkTimeMin:     300,
		DefaultWorkTimeMin: 120,
		MaxDailyOrderCount: 5,
		RecentRangeMin:     180,
		RecentThresholdMin: 60,
		MinimumCheckLongTimeSittingIntervalMinutes: 10,
	}
	staleSeat := repository.SeatDoc{
		SeatID:                  1,
		UserID:                  userID,
		SessionID:               "synthetic-race-old-session",
		UserDisplayName:         "競合ユーザー",
		WorkName:                "旧作業",
		State:                   repository.WorkState,
		EnteredAt:               enteredAt,
		Until:                   now.Add(-time.Minute), // 自動退室の対象
		CurrentStateStartedAt:   enteredAt,
		CurrentStateUntil:       now.Add(-time.Minute),
		CurrentSegmentStartedAt: enteredAt,
	}
	successorSeat := repository.SeatDoc{
		SeatID:                  1,
		UserID:                  successorID,
		SessionID:               "synthetic-race-successor-session",
		UserDisplayName:         "後任ユーザー",
		WorkName:                "後任の作業",
		State:                   repository.WorkState,
		EnteredAt:               now,
		Until:                   now.Add(60 * time.Minute),
		CurrentStateStartedAt:   now,
		CurrentStateUntil:       now.Add(60 * time.Minute),
		CurrentSegmentStartedAt: now,
	}

	tests := []struct {
		name string
		// 自動退室のあとに、同じ席を別ユーザーが取得するか。
		reassignSeat bool
		option       utils.InOption
		check        func(t *testing.T, repo *repository.FirestoreControllerImplements, userAfterExit repository.UserDoc, replies []string)
	}{
		{
			name: "自席番号を指定: 退室済みの席は復活せず、新規入室として新しいセッションで入室する",
			option: utils.InOption{
				IsSeatIDSet:        true,
				SeatID:             1,
				MinWorkOrderOption: &utils.MinWorkOrderOption{IsWorkNameSet: true, WorkName: "新作業"},
			},
			check: func(t *testing.T, repo *repository.FirestoreControllerImplements, _ repository.UserDoc, _ []string) {
				seat, err := repo.ReadSeatWithUserID(context.Background(), userID, false)
				require.NoError(t, err)
				assert.Equal(t, 1, seat.SeatID)
				assert.NotEqual(t, staleSeat.SessionID, seat.SessionID, "退室済みのセッションが復活している")
				assert.Equal(t, "新作業", seat.WorkName)
				assert.True(t, seat.EnteredAt.Equal(now), "新規入室の入室時刻になる")
			},
		},
		{
			name: "席番号なし: 退室済みの席は復活せず、新規入室として新しいセッションで入室する",
			option: utils.InOption{
				MinWorkOrderOption: &utils.MinWorkOrderOption{IsWorkNameSet: true, WorkName: "新作業"},
			},
			check: func(t *testing.T, repo *repository.FirestoreControllerImplements, _ repository.UserDoc, _ []string) {
				seat, err := repo.ReadSeatWithUserID(context.Background(), userID, false)
				require.NoError(t, err)
				assert.NotEqual(t, staleSeat.SessionID, seat.SessionID, "退室済みのセッションが復活している")
				assert.Equal(t, "新作業", seat.WorkName)
				assert.True(t, seat.EnteredAt.Equal(now), "新規入室の入室時刻になる")
				seats, err := repo.ReadGeneralSeats(context.Background())
				require.NoError(t, err)
				assert.Len(t, seats, 1, "ユーザーの席が重複していない")
			},
		},
		{
			name:         "自席番号を指定: 席が後任に再割り当て済みなら拒否し、後任の席を上書きしない",
			reassignSeat: true,
			option: utils.InOption{
				IsSeatIDSet:        true,
				SeatID:             1,
				MinWorkOrderOption: &utils.MinWorkOrderOption{IsWorkNameSet: true, WorkName: "新作業"},
			},
			check: func(t *testing.T, repo *repository.FirestoreControllerImplements, _ repository.UserDoc, replies []string) {
				ctx := context.Background()
				got, err := repo.ReadSeat(ctx, nil, 1, false)
				require.NoError(t, err)
				assert.Equal(t, successorSeat.UserID, got.UserID, "後任の席が上書きされている")
				assert.Equal(t, successorSeat.SessionID, got.SessionID)
				assert.Equal(t, successorSeat.WorkName, got.WorkName)
				_, err = repo.ReadSeatWithUserID(ctx, userID, false)
				require.Equal(t, codes.NotFound, status.Code(err), "拒否されたユーザーが着席している")
				require.Len(t, replies, 1)
				assert.Contains(t, replies[0], "その番号の席は今は使えません")
			},
		},
		{
			name:         "席番号なし: 席が後任に再割り当て済みでも後任の席を上書きしない",
			reassignSeat: true,
			option: utils.InOption{
				MinWorkOrderOption: &utils.MinWorkOrderOption{IsWorkNameSet: true, WorkName: "新作業"},
			},
			check: func(t *testing.T, repo *repository.FirestoreControllerImplements, _ repository.UserDoc, _ []string) {
				ctx := context.Background()
				got, err := repo.ReadSeat(ctx, nil, 1, false)
				require.NoError(t, err)
				assert.Equal(t, successorSeat.UserID, got.UserID, "後任の席が上書きされている")
				assert.Equal(t, successorSeat.SessionID, got.SessionID)
				assert.Equal(t, successorSeat.WorkName, got.WorkName)
				seat, err := repo.ReadSeatWithUserID(ctx, userID, false)
				require.NoError(t, err)
				assert.Equal(t, 2, seat.SeatID, "空席の2番席へ新規入室する")
				assert.NotEqual(t, staleSeat.SessionID, seat.SessionID)
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newSystemSeatMoveFixture(t, constants, staleSeat)
			ctx := context.Background()
			require.NoError(t, f.repo.CreateUser(ctx, nil, successorID, repository.UserDoc{IsContinuousActive: true, CurrentActivityStateStarted: now}))

			var userAfterExit repository.UserDoc
			racing := &racingSeatRepository{FirestoreControllerImplements: f.repo}
			racing.afterCurrentSeatRead = func() {
				// 呼び出し元のトランザクション文脈を引き継がず、独立した別トランザクションとして並行処理を模擬する。
				ctx := context.Background()
				exitAlerts := &recordingAlertBot{}
				exitApp := &WorkspaceApp{
					Configs:       &Configs{Constants: constants},
					Repository:    f.repo,
					LiveChatBot:   &recordingLiveChatBot{},
					alertOwnerBot: exitAlerts,
					nowFunc:       func() time.Time { return now },
				}
				require.NoError(t, exitApp.OrganizeDBAutoExit(ctx, false))
				require.Empty(t, exitAlerts.Alerts(), "自動退室でエラーが発生した")
				_, err := f.repo.ReadSeat(ctx, nil, 1, false)
				require.Equal(t, codes.NotFound, status.Code(err), "自動退室で席が削除されていない")
				user, err := f.repo.ReadUser(ctx, nil, userID)
				require.NoError(t, err)
				userAfterExit = user
				require.Positive(t, userAfterExit.TotalStudySec, "自動退室で作業時間が集計されていない")

				if tt.reassignSeat {
					require.NoError(t, f.repo.FirestoreClient().RunTransaction(ctx, func(ctx context.Context, tx *firestore.Transaction) error {
						return f.repo.CreateSeat(tx, successorSeat, false)
					}))
				}
			}
			f.app.Repository = racing
			f.app.SetProcessedUser(userID, "競合ユーザー", "", false, false, false)

			option := tt.option
			require.NoError(t, f.app.In(ctx, &option))

			require.True(t, racing.fired, "現在席の取得後に自動退室を差し込めていない")
			user, err := f.repo.ReadUser(ctx, nil, userID)
			require.NoError(t, err)
			assert.Equal(t, userAfterExit.TotalStudySec, user.TotalStudySec, "作業時間が二重に集計されていない")
			tt.check(t, f.repo, userAfterExit, f.bot.Messages())
		})
	}
}

// 現在席の取得後に自動処理（自動退室・休憩復帰）が In の開始時刻より後の時刻で確定しても、
// /in・!in はその確定より過去の時刻で書き込まず、セッションや作業区間の時間が重複・逆転しない。
func TestInUsesTimeAfterSeatRevalidationWhenAutoProcessCommitsLater(t *testing.T) {
	integrationtest.RequireFirestoreEmulator(t)
	startedAt := time.Date(2026, 10, 24, 12, 0, 0, 0, timeutil.JapanLocation())
	autoProcessedAt := startedAt.Add(time.Minute)
	enteredAt := startedAt.Add(-15 * time.Minute)
	const userID = "UCsyntheticAutoClock0001"
	constants := repository.ConstantsConfigDoc{
		MaxSeats:           2,
		MaxWorkTimeMin:     300,
		DefaultWorkTimeMin: 120,
		MaxDailyOrderCount: 5,
		RecentRangeMin:     180,
		RecentThresholdMin: 60,
		MinimumCheckLongTimeSittingIntervalMinutes: 10,
	}
	baseSeat := repository.SeatDoc{
		SeatID:                  1,
		UserID:                  userID,
		SessionID:               "synthetic-auto-clock-session",
		UserDisplayName:         "時計ユーザー",
		WorkName:                "旧作業",
		State:                   repository.WorkState,
		EnteredAt:               enteredAt,
		Until:                   startedAt.Add(30 * time.Second), // In の開始後・自動処理の時点で期限切れ
		CurrentStateStartedAt:   enteredAt,
		CurrentStateUntil:       startedAt.Add(30 * time.Second),
		CurrentSegmentStartedAt: enteredAt,
	}
	breakSeat := baseSeat
	breakSeat.State = repository.BreakState
	breakSeat.Until = startedAt.Add(60 * time.Minute)
	breakSeat.CurrentStateStartedAt = startedAt.Add(-10 * time.Minute)
	breakSeat.CurrentStateUntil = startedAt.Add(30 * time.Second) // 自動処理の時点で休憩終了
	breakSeat.CurrentSegmentStartedAt = startedAt.Add(-10 * time.Minute)

	tests := []struct {
		name  string
		seat  repository.SeatDoc
		auto  func(ctx context.Context, app *WorkspaceApp) error
		check func(t *testing.T, repo *repository.FirestoreControllerImplements)
	}{
		{
			name: "自動退室が先に確定: 新セッションの入室時刻は旧セッションの退室時刻より前にならない",
			seat: baseSeat,
			auto: func(ctx context.Context, app *WorkspaceApp) error { return app.OrganizeDBAutoExit(ctx, false) },
			check: func(t *testing.T, repo *repository.FirestoreControllerImplements) {
				ctx := context.Background()
				user, err := repo.ReadUser(ctx, nil, userID)
				require.NoError(t, err)
				require.True(t, user.LastExited.Equal(autoProcessedAt), "自動退室の時刻が想定と異なる")
				seat, err := repo.ReadSeatWithUserID(ctx, userID, false)
				require.NoError(t, err)
				assert.NotEqual(t, baseSeat.SessionID, seat.SessionID)
				assert.False(t, seat.EnteredAt.Before(user.LastExited), "新セッションが旧セッションの退室より前から始まっている")
			},
		},
		{
			name: "自動の休憩復帰が先に確定: 記録される作業区間の終了が開始より前にならない",
			seat: breakSeat,
			auto: func(ctx context.Context, app *WorkspaceApp) error { return app.OrganizeDBResume(ctx, false) },
			check: func(t *testing.T, repo *repository.FirestoreControllerImplements) {
				ctx := context.Background()
				seat, err := repo.ReadSeatWithUserID(ctx, userID, false)
				require.NoError(t, err)
				assert.Equal(t, baseSeat.SessionID, seat.SessionID)
				assert.Equal(t, "新作業", seat.WorkName)
				assert.True(t, seat.CurrentSegmentStartedAt.Equal(autoProcessedAt), "新しい区間は復帰確定の時刻から始まる")
				docs, err := repo.FirestoreClient().Collection(repository.WorkSegments).Where(repository.SessionIDDocProperty, "==", baseSeat.SessionID).Documents(ctx).GetAll()
				require.NoError(t, err)
				require.NotEmpty(t, docs)
				for _, doc := range docs {
					var segment repository.WorkSegmentDoc
					require.NoError(t, doc.DataTo(&segment))
					assert.False(t, segment.EndedAt.Before(segment.StartedAt), "終了が開始より前の作業区間: %s %v〜%v", segment.SegmentType, segment.StartedAt, segment.EndedAt)
				}
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newSystemSeatMoveFixture(t, constants, tt.seat)
			ctx := context.Background()

			clock := startedAt
			nowFunc := func() time.Time { return clock }
			f.app.nowFunc = nowFunc

			racing := &racingSeatRepository{FirestoreControllerImplements: f.repo}
			racing.afterCurrentSeatRead = func() {
				// In の開始後に時計が進み、自動処理が独立したトランザクションで確定する。
				clock = autoProcessedAt
				alerts := &recordingAlertBot{}
				autoApp := &WorkspaceApp{
					Configs:       &Configs{Constants: constants},
					Repository:    f.repo,
					LiveChatBot:   &recordingLiveChatBot{},
					alertOwnerBot: alerts,
					nowFunc:       nowFunc,
				}
				require.NoError(t, tt.auto(context.Background(), autoApp))
				require.Empty(t, alerts.Alerts(), "自動処理でエラーが発生した")
			}
			f.app.Repository = racing
			f.app.SetProcessedUser(userID, "時計ユーザー", "", false, false, false)

			option := utils.InOption{MinWorkOrderOption: &utils.MinWorkOrderOption{IsWorkNameSet: true, WorkName: "新作業"}}
			require.NoError(t, f.app.In(ctx, &option))

			require.True(t, racing.fired, "現在席の取得後に自動処理を差し込めていない")
			tt.check(t, f.repo)
		})
	}
}
