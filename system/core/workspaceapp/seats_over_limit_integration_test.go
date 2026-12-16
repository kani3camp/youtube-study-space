//go:build integration

package workspaceapp

import (
	"context"
	"fmt"
	"testing"
	"time"

	"cloud.google.com/go/firestore"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"app.modules/core/i18n"
	"app.modules/core/moderatorbot"
	"app.modules/core/repository"
	"app.modules/core/timeutil"
	"app.modules/core/utils"
	"app.modules/internal/integrationtest"
)

// RP の計算は実時刻より後の活動開始日時を受け付けないため、過去の日時に固定する。
var seatsOverLimitNow = time.Date(2026, time.October, 24, 12, 0, 0, 0, timeutil.JapanLocation())

func setUpSeatsOverLimitTest(t *testing.T, constants repository.ConstantsConfigDoc) *repository.FirestoreControllerImplements {
	t.Helper()
	integrationtest.RequireFirestoreEmulator(t)
	integrationtest.ResetFirestore(t)
	require.NoError(t, i18n.LoadLocaleFolderFS())
	repo := integrationtest.NewFirestoreController(t)
	_, err := repo.FirestoreClient().Collection(repository.CONFIG).Doc(repository.SystemConstantsConfigDocName).Set(context.Background(), constants)
	require.NoError(t, err)
	return repo
}

func newSeatsOverLimitApp(repo repository.Repository, constants repository.ConstantsConfigDoc) *WorkspaceApp {
	return &WorkspaceApp{
		Configs:       &Configs{Constants: constants},
		Repository:    repo,
		LiveChatBot:   &recordingLiveChatBot{},
		alertOwnerBot: moderatorbot.DummyMessageBot{},
		nowFunc:       func() time.Time { return seatsOverLimitNow },
	}
}

func createSeatsOverLimitUser(t *testing.T, repo *repository.FirestoreControllerImplements, userID string) {
	t.Helper()
	require.NoError(t, repo.CreateUser(context.Background(), nil, userID, repository.UserDoc{
		IsContinuousActive:          true,
		CurrentActivityStateStarted: seatsOverLimitNow.Add(-100 * time.Minute),
	}))
}

// createOccupiedSeat は seatID に100分間着席しているユーザーを作る。
func createOccupiedSeat(t *testing.T, repo *repository.FirestoreControllerImplements, userID string, seatID int, isMemberSeat bool) {
	t.Helper()
	createSeatsOverLimitUser(t, repo, userID)
	seat := longSittingSeat(seatsOverLimitNow, seatID)
	seat.UserID = userID
	seat.SessionID = userID + "-session"
	require.NoError(t, repo.FirestoreClient().RunTransaction(context.Background(), func(ctx context.Context, tx *firestore.Transaction) error {
		if err := repo.CreateSeat(tx, seat, isMemberSeat); err != nil {
			return fmt.Errorf("create fixture seat: %w", err)
		}
		if err := repo.CreateUserActivityDoc(ctx, tx, repository.UserActivityDoc{
			UserID:       userID,
			ActivityType: repository.EnterRoomActivity,
			SeatID:       seatID,
			IsMemberSeat: isMemberSeat,
			TakenAt:      seat.EnteredAt,
		}); err != nil {
			return fmt.Errorf("create fixture enter activity: %w", err)
		}
		return nil
	}))
}

// afterFirstLimitReadRepository は、席数の上限を最初に読んだ直後に afterRead を1回だけ実行する。
type afterFirstLimitReadRepository struct {
	*repository.FirestoreControllerImplements
	afterRead func() error
	called    bool
}

func (r *afterFirstLimitReadRepository) ReadSystemConstantsConfig(ctx context.Context, tx *firestore.Transaction) (repository.ConstantsConfigDoc, error) {
	constants, err := r.FirestoreControllerImplements.ReadSystemConstantsConfig(ctx, tx)
	if err != nil {
		return repository.ConstantsConfigDoc{}, fmt.Errorf("read constants: %w", err)
	}
	if !r.called {
		r.called = true
		if err := r.afterRead(); err != nil {
			return repository.ConstantsConfigDoc{}, err
		}
	}
	return constants, nil
}

// 席の割り当てが上限を読んだ後に席数の縮小が確定しても、廃止された席にユーザーが残り続けない。
func TestSeatAssignedDuringShrinkDoesNotRemainOverLimit(t *testing.T) {
	const userID = "UCsyntheticShrinkRace0001"
	forceMove := func(t *testing.T, ctx context.Context, repo *repository.FirestoreControllerImplements, app *WorkspaceApp, isMemberSeat bool) {
		t.Helper()
		snapshot, err := repo.ReadSeat(ctx, nil, 1, isMemberSeat)
		require.NoError(t, err)
		require.NoError(t, app.OrganizeDBForceMove(ctx, []repository.SeatDoc{snapshot}, isMemberSeat))
	}
	enter := func(t *testing.T, ctx context.Context, _ *repository.FirestoreControllerImplements, app *WorkspaceApp, isMemberSeat bool) {
		t.Helper()
		app.SetProcessedUser(userID, "入室ユーザー", "", false, false, isMemberSeat)
		require.NoError(t, app.In(ctx, &utils.InOption{
			IsSeatIDSet:        true,
			SeatID:             2,
			IsMemberSeat:       isMemberSeat,
			MinWorkOrderOption: &utils.MinWorkOrderOption{IsDurationMinSet: true, DurationMin: 30},
		}))
	}

	tests := []struct {
		name       string
		fixed      bool
		initSeatID int // 0 なら縮小前は入室していない
		assign     func(*testing.T, context.Context, *repository.FirestoreControllerImplements, *WorkspaceApp, bool)
		wantSeatID int // 0 なら退室している
	}{
		// 残る1番席は長時間入室制限の対象なので、移動先がなく退室になる。
		{name: "座席数可変・強制移動", initSeatID: 1, assign: forceMove, wantSeatID: 0},
		{name: "座席数固定・強制移動", fixed: true, initSeatID: 1, assign: forceMove, wantSeatID: 0},
		{name: "座席数可変・入室", assign: enter, wantSeatID: 1},
		{name: "座席数固定・入室", fixed: true, assign: enter, wantSeatID: 0},
	}
	for _, tt := range tests {
		for _, isMemberSeat := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s・メンバー席=%t", tt.name, isMemberSeat), func(t *testing.T) {
				constants := repository.ConstantsConfigDoc{
					MaxSeats:                      2,
					DesiredMaxSeats:               1,
					MemberMaxSeats:                2,
					DesiredMemberMaxSeats:         1,
					FixedMaxSeatsEnabled:          tt.fixed,
					YoutubeMembershipEnabled:      true,
					MaxWorkTimeMin:                300,
					RecentRangeMin:                180,
					RecentThresholdMin:            60,
					LongTimeSittingPenaltyMinutes: 30,
					MinimumCheckLongTimeSittingIntervalMinutes: 10,
				}
				repo := setUpSeatsOverLimitTest(t, constants)
				ctx := context.Background()
				if tt.initSeatID != 0 {
					createOccupiedSeat(t, repo, userID, tt.initSeatID, isMemberSeat)
				} else {
					createSeatsOverLimitUser(t, repo, userID)
				}

				adjuster := newSeatsOverLimitApp(repo, constants)
				racing := &afterFirstLimitReadRepository{
					FirestoreControllerImplements: repo,
					afterRead: func() error {
						shrinkCtx, cancel := context.WithTimeout(context.Background(), constantsUpdateTimeout)
						defer cancel()
						if err := adjuster.AdjustMaxSeats(shrinkCtx); err != nil {
							return fmt.Errorf("席数の縮小が %s 以内に完了しない: %w", constantsUpdateTimeout, err)
						}
						return nil
					},
				}
				tt.assign(t, ctx, repo, newSeatsOverLimitApp(racing, constants), isMemberSeat)
				require.True(t, racing.called, "席の割り当て中に縮小が実行されていない")
				shrunk, err := repo.ReadSystemConstantsConfig(ctx, nil)
				require.NoError(t, err)
				require.Equal(t, 1, shrunk.MaxSeats)
				require.Equal(t, 1, shrunk.MemberMaxSeats)

				// 希望の席数と現在の席数が一致した状態での定期確認
				require.NoError(t, adjuster.AdjustMaxSeats(ctx))

				overLimit, err := repo.ReadSeatsAboveSeatID(ctx, 1, isMemberSeat)
				require.NoError(t, err)
				assert.Empty(t, overLimit, "上限を超える席にユーザーが残っている")
				seat, err := repo.ReadSeatWithUserID(ctx, userID, isMemberSeat)
				if tt.wantSeatID == 0 {
					assert.Equal(t, codes.NotFound, status.Code(err), "ユーザーが退室していない")
					return
				}
				require.NoError(t, err)
				assert.Equal(t, tt.wantSeatID, seat.SeatID)
			})
		}
	}
}

// 席数の変更がない定期確認では、上限を超える席のユーザーだけを、作業内容を引き継いで上限内の席へ移動させる。
func TestAdjustMaxSeatsMovesOnlyUsersOverLimit(t *testing.T) {
	for _, isMemberSeat := range []bool{false, true} {
		t.Run(fmt.Sprintf("メンバー席=%t", isMemberSeat), func(t *testing.T) {
			constants := repository.ConstantsConfigDoc{
				MaxSeats:              2,
				DesiredMaxSeats:       2,
				MemberMaxSeats:        2,
				DesiredMemberMaxSeats: 2,
				MaxWorkTimeMin:        300,
				RecentRangeMin:        180,
				RecentThresholdMin:    600,
				MinimumCheckLongTimeSittingIntervalMinutes: 10,
			}
			repo := setUpSeatsOverLimitTest(t, constants)
			ctx := context.Background()
			const withinLimitUserID, overLimitUserID = "UCsyntheticWithinLimit001", "UCsyntheticOverLimit00001"
			createOccupiedSeat(t, repo, withinLimitUserID, 2, isMemberSeat)
			createOccupiedSeat(t, repo, overLimitUserID, 3, isMemberSeat)
			before, err := repo.ReadSeat(ctx, nil, 3, isMemberSeat)
			require.NoError(t, err)

			require.NoError(t, newSeatsOverLimitApp(repo, constants).AdjustMaxSeats(ctx))

			moved, err := repo.ReadSeatWithUserID(ctx, overLimitUserID, isMemberSeat)
			require.NoError(t, err)
			assert.Equal(t, 1, moved.SeatID)
			assert.Equal(t, before.WorkName, moved.WorkName)
			assert.Equal(t, before.MenuCode, moved.MenuCode)
			unmoved, err := repo.ReadSeatWithUserID(ctx, withinLimitUserID, isMemberSeat)
			require.NoError(t, err)
			assert.Equal(t, 2, unmoved.SeatID)
		})
	}
}

// 席を増やすときは、増やした後の上限に収まる席のユーザーを動かさない。
func TestAdjustMaxSeatsKeepsUsersWithinGrownLimit(t *testing.T) {
	constants := repository.ConstantsConfigDoc{
		MaxSeats:              1,
		DesiredMaxSeats:       2,
		MemberMaxSeats:        1,
		DesiredMemberMaxSeats: 2,
		FixedMaxSeatsEnabled:  true,
	}
	repo := setUpSeatsOverLimitTest(t, constants)
	ctx := context.Background()
	const generalUserID, memberUserID = "UCsyntheticGrownLimit0001", "UCsyntheticGrownLimit0002"
	createOccupiedSeat(t, repo, generalUserID, 2, false)
	createOccupiedSeat(t, repo, memberUserID, 2, true)

	require.NoError(t, newSeatsOverLimitApp(repo, constants).AdjustMaxSeats(ctx))

	for userID, isMemberSeat := range map[string]bool{generalUserID: false, memberUserID: true} {
		seat, err := repo.ReadSeatWithUserID(ctx, userID, isMemberSeat)
		require.NoError(t, err)
		assert.Equal(t, 2, seat.SeatID)
	}
}
