//go:build integration

package workspaceapp

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"cloud.google.com/go/firestore"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"app.modules/core/i18n"
	i18nmsg "app.modules/core/i18n/typed"
	"app.modules/core/repository"
	"app.modules/core/studyspaceerror"
	"app.modules/core/timeutil"
	"app.modules/core/utils"
	"app.modules/core/workspaceapp/presenter"
	"app.modules/internal/integrationtest"
)

// hookedRepository は、実際の Firestore トランザクションの試行の前後と、現在席の検索の直後に処理を差し込む。
type hookedRepository struct {
	*repository.FirestoreControllerImplements
	// beforeAttempt は各試行の開始時に呼ばれる。attempt は RunTransaction ごとに1から数える。
	beforeAttempt func(attempt int)
	// afterAttempt は各試行の処理の後、コミットの前に呼ばれ、戻り値がその試行の結果になる。
	afterAttempt func(err error) error
	// afterSeatFound は、ReadSeatWithUserID で席が見つかるたびに呼ばれる。
	afterSeatFound func()
	// afterSeatRead は、ReadSeat が終わるたびに呼ばれる。
	afterSeatRead func()
	// afterSeatsRead は、ReadGeneralSeats・ReadMemberSeats が終わるたびに呼ばれる。
	afterSeatsRead func()
	// afterSeatsAboveRead は、HasSeatAbove が終わるたびに呼ばれる。
	afterSeatsAboveRead func()
}

type hookedDBClient struct {
	repository.DBClient
	repo *hookedRepository
}

func (r *hookedRepository) FirestoreClient() repository.DBClient {
	return hookedDBClient{DBClient: r.FirestoreControllerImplements.FirestoreClient(), repo: r}
}

func (c hookedDBClient) RunTransaction(ctx context.Context, f func(context.Context, *firestore.Transaction) error, opts ...firestore.TransactionOption) error {
	attempt := 0
	//nolint:wrapcheck // Firestore クライアントのエラーをそのまま返し、本番と同じ結果にする。
	return c.DBClient.RunTransaction(ctx, func(ctx context.Context, tx *firestore.Transaction) error {
		attempt++
		if c.repo.beforeAttempt != nil {
			c.repo.beforeAttempt(attempt)
		}
		err := f(ctx, tx)
		if c.repo.afterAttempt != nil {
			return c.repo.afterAttempt(err)
		}
		return err
	}, opts...)
}

func (r *hookedRepository) ReadSeatWithUserID(ctx context.Context, tx *firestore.Transaction, userID string, isMemberSeat bool) (repository.SeatDoc, error) {
	seat, err := r.FirestoreControllerImplements.ReadSeatWithUserID(ctx, tx, userID, isMemberSeat)
	if err != nil {
		return seat, fmt.Errorf("read seat with user ID: %w", err)
	}
	if r.afterSeatFound != nil {
		r.afterSeatFound()
	}
	return seat, nil
}

func (r *hookedRepository) ReadSeat(ctx context.Context, tx *firestore.Transaction, seatID int, isMemberSeat bool) (repository.SeatDoc, error) {
	seat, err := r.FirestoreControllerImplements.ReadSeat(ctx, tx, seatID, isMemberSeat)
	if r.afterSeatRead != nil {
		r.afterSeatRead()
	}
	if err != nil {
		return seat, fmt.Errorf("read seat: %w", err)
	}
	return seat, nil
}

func (r *hookedRepository) ReadGeneralSeats(ctx context.Context) ([]repository.SeatDoc, error) {
	seats, err := r.FirestoreControllerImplements.ReadGeneralSeats(ctx)
	if r.afterSeatsRead != nil {
		r.afterSeatsRead()
	}
	if err != nil {
		return seats, fmt.Errorf("read general seats: %w", err)
	}
	return seats, nil
}

func (r *hookedRepository) ReadMemberSeats(ctx context.Context) ([]repository.SeatDoc, error) {
	seats, err := r.FirestoreControllerImplements.ReadMemberSeats(ctx)
	if r.afterSeatsRead != nil {
		r.afterSeatsRead()
	}
	if err != nil {
		return seats, fmt.Errorf("read member seats: %w", err)
	}
	return seats, nil
}

func (r *hookedRepository) HasSeatAbove(ctx context.Context, tx *firestore.Transaction, seatID int, isMemberSeat bool) (bool, error) {
	found, err := r.FirestoreControllerImplements.HasSeatAbove(ctx, tx, seatID, isMemberSeat)
	if r.afterSeatsAboveRead != nil {
		r.afterSeatsAboveRead()
	}
	if err != nil {
		return found, fmt.Errorf("has seat above: %w", err)
	}
	return found, nil
}

type raceOrder int

const (
	// interruptFirst は、割り込んだ操作を先に確定させる。
	interruptFirst raceOrder = iota
	// operationFirst は、割り込まれた操作を先に確定させる。
	operationFirst
)

// runSeatRace は、operation が現在席か、席数の削減でなくなる範囲の席を検索した直後に interrupt を独立したトランザクションとして割り込ませ、
// order の順に確定させる。待ち合わせはすべてトランザクションの試行の開始・終了で行い、時間の経過には依存しない。
//
//   - operation の検索が競合検知の対象でなければ、interrupt はそのまま確定し、operation は古い検索結果のまま進む。
//   - 検索がロックを取っていれば、interrupt の確定は Aborted になり、2回目の試行に入る。これを合図に、
//     interruptFirst では operation の1回目の試行を Aborted にし（ロックの競合で負けた側を再現する）、
//     interrupt が確定してから operation の2回目の試行を始める。
//     operationFirst では、operation が終わるまで interrupt の再試行を止める。
func runSeatRace(t *testing.T, repo *repository.FirestoreControllerImplements, order raceOrder, operation, interrupt func(repo repository.Repository) error) {
	t.Helper()
	var (
		done         = make(chan struct{}) // interrupt が終わった
		blocked      = make(chan struct{}) // interrupt の確定がロックで拒否された
		released     = make(chan struct{}) // interrupt が再試行してよい
		interruptErr error
		foundCount   int
		started      bool
		lockHeld     bool
		yielded      bool
	)

	var blockedOnce sync.Once
	interruptRepo := &hookedRepository{
		FirestoreControllerImplements: repo,
		beforeAttempt: func(attempt int) {
			if attempt >= 2 {
				blockedOnce.Do(func() { close(blocked) })
				<-released
			}
		},
	}
	operationRepo := &hookedRepository{FirestoreControllerImplements: repo}
	startInterrupt := func() {
		if started {
			return
		}
		started = true
		go func() {
			defer close(done)
			interruptErr = interrupt(interruptRepo)
		}()
		select {
		case <-done:
		case <-blocked:
			lockHeld = true
		}
	}
	operationRepo.afterSeatFound = func() {
		// IsUserInRoom と CurrentSeat が1回ずつ席を見つけるため、2回目で検索が完了する。
		foundCount++
		if foundCount == 2 {
			startInterrupt()
		}
	}
	operationRepo.afterSeatsAboveRead = startInterrupt
	operationRepo.afterAttempt = func(err error) error {
		if err == nil && order == interruptFirst && lockHeld && !yielded {
			yielded = true
			return status.Error(codes.Aborted, "synthetic lock contention")
		}
		return err
	}
	operationRepo.beforeAttempt = func(int) {
		if yielded {
			select {
			case <-released:
			default:
				close(released)
			}
			<-done
		}
	}

	operationErr := operation(operationRepo)
	require.True(t, started, "現在席の検索の直後に割り込めていない")
	if !yielded {
		close(released)
	}
	<-done
	require.NoError(t, operationErr)
	require.NoError(t, interruptErr)
	if order == operationFirst {
		require.True(t, lockHeld, "現在席の検索が競合検知の対象になっていない")
	}
}

var raceConstants = repository.ConstantsConfigDoc{
	YoutubeMembershipEnabled:                   true,
	MaxSeats:                                   4,
	MemberMaxSeats:                             4,
	MaxWorkTimeMin:                             300,
	DefaultWorkTimeMin:                         120,
	MaxBreakDurationMin:                        60,
	DefaultBreakDurationMin:                    10,
	MaxDailyOrderCount:                         5,
	RecentRangeMin:                             180,
	RecentThresholdMin:                         60,
	LongTimeSittingPenaltyMinutes:              30,
	MinimumCheckLongTimeSittingIntervalMinutes: 10,
}

// raceApp は、独立して動くプロセスを模した WorkspaceApp と、その投稿の記録。
type raceApp struct {
	*WorkspaceApp
	chat   *recordingLiveChatBot
	alerts *recordingAlertBot
}

func newRaceApp(repo repository.Repository, constants repository.ConstantsConfigDoc, now func() time.Time) raceApp {
	chat, alerts := &recordingLiveChatBot{}, &recordingAlertBot{}
	return raceApp{
		WorkspaceApp: &WorkspaceApp{
			Configs:         &Configs{Constants: constants},
			Repository:      repo,
			LiveChatBot:     chat,
			alertOwnerBot:   alerts,
			SortedMenuItems: []repository.MenuDoc{{Code: "black-tea", Name: "紅茶"}},
			nowFunc:         now,
		},
		chat:   chat,
		alerts: alerts,
	}
}

// autoExit は自動退室を実行する。個別の席の失敗はオーナー通知にしか現れないため、エラーとして返す。
func autoExit(repo repository.Repository, now func() time.Time) error {
	app := newRaceApp(repo, raceConstants, now)
	if err := app.OrganizeDBAutoExit(context.Background(), false); err != nil {
		return err
	}
	if alerts := app.alerts.Alerts(); len(alerts) > 0 {
		return fmt.Errorf("auto exit alerts: %v", alerts)
	}
	return nil
}

// seatsOfUser は、両方のルームにある userID の席を返す。1人が複数の席に座っている状態も検出できる。
func seatsOfUser(t *testing.T, repo *repository.FirestoreControllerImplements, userID string) []repository.SeatDoc {
	t.Helper()
	ctx := context.Background()
	general, err := repo.ReadGeneralSeats(ctx)
	require.NoError(t, err)
	member, err := repo.ReadMemberSeats(ctx)
	require.NoError(t, err)
	var seats []repository.SeatDoc
	for _, seat := range append(general, member...) {
		if seat.UserID == userID {
			seats = append(seats, seat)
		}
	}
	return seats
}

func countDocsOfUser(t *testing.T, repo *repository.FirestoreControllerImplements, collection, userID string) int {
	t.Helper()
	docs, err := repo.FirestoreClient().Collection(collection).Where(repository.UserIDDocProperty, "==", userID).Documents(context.Background()).GetAll()
	require.NoError(t, err)
	return len(docs)
}

func createSeat(t *testing.T, repo *repository.FirestoreControllerImplements, seat repository.SeatDoc, isMemberSeat bool) {
	t.Helper()
	require.NoError(t, createSeatDoc(repo, seat, isMemberSeat))
}

func createSeatDoc(repo repository.Repository, seat repository.SeatDoc, isMemberSeat bool) error {
	if err := repo.FirestoreClient().RunTransaction(context.Background(), func(_ context.Context, tx *firestore.Transaction) error {
		return repo.CreateSeat(tx, seat, isMemberSeat)
	}); err != nil {
		return fmt.Errorf("create seat: %w", err)
	}
	return nil
}

// 現在席を読んで書き込むコマンドは、現在席の検索の直後に自動退室が確定しても、退室済みの席を復活させず、
// 後任者の席も上書きしない。最新の状態でやり直し、未入室のときと同じ返信を1回だけ行う。
func TestSeatCommandsRaceWithAutoExit(t *testing.T) {
	integrationtest.RequireFirestoreEmulator(t)
	now := time.Date(2026, 10, 24, 12, 0, 0, 0, timeutil.JapanLocation())
	nowFunc := func() time.Time { return now }
	const (
		userID      = "UCsyntheticCommandRace01"
		successorID = "UCsyntheticCommandRace02"
	)
	ctx := context.Background()
	enteredAt := now.Add(-30 * time.Minute)
	expired := now.Add(-time.Minute)
	workSeat := repository.SeatDoc{
		SeatID: 1, UserID: userID, SessionID: "synthetic-command-race", UserDisplayName: "競合ユーザー", WorkName: "旧作業",
		State: repository.WorkState, EnteredAt: enteredAt, Until: expired,
		CurrentStateStartedAt: enteredAt, CurrentStateUntil: expired, CurrentSegmentStartedAt: enteredAt,
	}
	breakSeat := workSeat
	breakSeat.State = repository.BreakState
	breakSeat.CurrentStateStartedAt = now.Add(-10 * time.Minute)
	breakSeat.CurrentSegmentStartedAt = breakSeat.CurrentStateStartedAt
	breakSeat.CumulativeWorkSec = 20 * 60
	breakSeat.DailyCumulativeWorkSec = 20 * 60
	successor := repository.SeatDoc{
		SeatID: 1, UserID: successorID, SessionID: "synthetic-command-race-successor", UserDisplayName: "後任ユーザー", WorkName: "後任の作業",
		State: repository.WorkState, EnteredAt: now, Until: now.Add(time.Hour),
		CurrentStateStartedAt: now, CurrentStateUntil: now.Add(time.Hour), CurrentSegmentStartedAt: now,
	}

	commands := []struct {
		name string
		seat repository.SeatDoc
		run  func(app *WorkspaceApp) error
	}{
		{"!change", workSeat, func(app *WorkspaceApp) error {
			return app.Change(ctx, &utils.MinWorkOrderOption{IsWorkNameSet: true, WorkName: "新作業"})
		}},
		{"!more", workSeat, func(app *WorkspaceApp) error {
			return app.More(ctx, &utils.MoreOption{IsDurationMinSet: true, DurationMin: 30})
		}},
		{"!break", workSeat, func(app *WorkspaceApp) error {
			return app.Break(ctx, &utils.BreakOption{IsDurationMinSet: true, DurationMin: 10})
		}},
		{"!resume", breakSeat, func(app *WorkspaceApp) error { return app.Resume(ctx, &utils.WorkNameOption{}) }},
		{"!order", workSeat, func(app *WorkspaceApp) error { return app.Order(ctx, &utils.OrderOption{IntValue: 1}) }},
		{"!clear", workSeat, func(app *WorkspaceApp) error { return app.Clear(ctx) }},
		{"!my", workSeat, func(app *WorkspaceApp) error {
			return app.My(ctx, []utils.MyOption{{Type: utils.FavoriteColor, StringValue: utils.ColorName700To1000}})
		}},
	}

	prepare := func(t *testing.T, seat repository.SeatDoc) *repository.FirestoreControllerImplements {
		t.Helper()
		f := newSystemSeatMoveFixture(t, raceConstants, seat)
		require.NoError(t, f.repo.CreateUser(ctx, nil, successorID, repository.UserDoc{IsContinuousActive: true, CurrentActivityStateStarted: now}))
		if seat.State == repository.BreakState { // 休憩前の作業区間
			require.NoError(t, f.repo.CreateWorkSegmentDoc(ctx, nil, repository.WorkSegmentDoc{
				UserID: seat.UserID, SeatID: seat.SeatID, SessionID: seat.SessionID, WorkName: seat.WorkName, SegmentType: repository.WorkState,
				StartedAt: seat.EnteredAt, EndedAt: seat.CurrentStateStartedAt, DurationSec: seat.CumulativeWorkSec,
			}))
		}
		return f.repo
	}
	newCommandApp := func(repo repository.Repository) raceApp {
		app := newRaceApp(repo, raceConstants, nowFunc)
		app.SetProcessedUser(userID, "競合ユーザー", "", false, false, false)
		return app
	}

	for _, command := range commands {
		for _, reassign := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s: 自動退室が先に確定（後任者の着席=%v）", command.name, reassign), func(t *testing.T) {
				repo := prepare(t, command.seat)
				segmentsBefore := countDocsOfUser(t, repo, repository.WorkSegments, userID)
				var userAfterExit repository.UserDoc
				var app raceApp
				runSeatRace(t, repo, interruptFirst, func(operationRepo repository.Repository) error {
					app = newCommandApp(operationRepo)
					return command.run(app.WorkspaceApp)
				}, func(interruptRepo repository.Repository) error {
					if err := autoExit(interruptRepo, nowFunc); err != nil {
						return err
					}
					var err error
					if userAfterExit, err = repo.ReadUser(ctx, nil, userID); err != nil {
						return fmt.Errorf("read user after exit: %w", err)
					}
					if reassign {
						return createSeatDoc(repo, successor, false)
					}
					return nil
				})

				assert.Empty(t, seatsOfUser(t, repo, userID), "退室済みの席が復活している")
				if reassign {
					got, err := repo.ReadSeat(ctx, nil, 1, false)
					require.NoError(t, err)
					assert.True(t, successor.Equal(got), "後任者の席が変更されている: %+v", got)
				}
				assert.Equal(t, segmentsBefore+1, countDocsOfUser(t, repo, repository.WorkSegments, userID), "増える作業区間は自動退室の1件だけ")
				assert.Zero(t, countDocsOfUser(t, repo, repository.OrderHistory, userID))

				// 席が残っていなければ、次の自動退室でも作業時間は加算されない。
				require.Positive(t, userAfterExit.TotalStudySec)
				require.NoError(t, autoExit(repo, func() time.Time { return now.Add(30 * time.Second) }))
				user, err := repo.ReadUser(ctx, nil, userID)
				require.NoError(t, err)
				assert.Equal(t, userAfterExit.TotalStudySec, user.TotalStudySec, "作業時間が二重に加算されている")
				assert.Equal(t, userAfterExit.DailyTotalStudySec, user.DailyTotalStudySec)
				assert.True(t, userAfterExit.LastExited.Equal(user.LastExited))

				replies := app.chat.Messages()
				require.Len(t, replies, 1)
				if command.name != "!my" { // !my は未入室でも利用者の設定を変更する
					notEntered := newCommandApp(repo)
					require.NoError(t, command.run(notEntered.WorkspaceApp))
					assert.Equal(t, notEntered.chat.Messages(), replies, "未入室のときと同じ返信になる")
				}
			})
		}

		t.Run(command.name+": コマンドが先に確定", func(t *testing.T) {
			repo := prepare(t, command.seat)
			var app raceApp
			runSeatRace(t, repo, operationFirst, func(operationRepo repository.Repository) error {
				app = newCommandApp(operationRepo)
				return command.run(app.WorkspaceApp)
			}, func(interruptRepo repository.Repository) error { return autoExit(interruptRepo, nowFunc) })

			seats := seatsOfUser(t, repo, userID)
			if command.name == "!resume" { // 自動退室予定を過ぎた席は再開させず、そのまま自動退室に任せる
				assert.Empty(t, seats)
				user, err := repo.ReadUser(ctx, nil, userID)
				require.NoError(t, err)
				assert.Equal(t, command.seat.CumulativeWorkSec, user.TotalStudySec, "休憩前の作業時間だけが加算される")
				assert.Equal(t, 2, countDocsOfUser(t, repo, repository.WorkSegments, userID), "休憩前の作業と、自動退室で終わる休憩")
				assert.Equal(t, []string{i18nmsg.CommandResumeExitDue("競合ユーザー", utils.InCommand)}, app.chat.Messages())
				return
			}

			// 自動退室は、候補を選んだ後に変更された席を対象から外す。
			require.Len(t, seats, 1)
			assert.Equal(t, command.seat.SessionID, seats[0].SessionID)
			assert.False(t, command.seat.Equal(seats[0]), "コマンドの変更が保存されている")
			user, err := repo.ReadUser(ctx, nil, userID)
			require.NoError(t, err)
			assert.Zero(t, user.TotalStudySec)
			assert.Len(t, app.chat.Messages(), 1)
		})
	}
}

// !my color は座席の色を変えるために座席ドキュメント全体を書き込む。現在席の検索の直後に自動の休憩復帰が確定しても、
// 復帰前の状態へ書き戻さない。
func TestSeatAppearanceCommandsRaceWithAutoResume(t *testing.T) {
	integrationtest.RequireFirestoreEmulator(t)
	now := time.Date(2026, 10, 24, 12, 0, 0, 0, timeutil.JapanLocation())
	nowFunc := func() time.Time { return now }
	ctx := context.Background()
	seat := longSittingSeat(now, 1)
	seat.State = repository.BreakState
	seat.CurrentStateStartedAt = now.Add(-10 * time.Minute)
	seat.CurrentSegmentStartedAt = seat.CurrentStateStartedAt
	seat.CurrentStateUntil = now.Add(-time.Minute)

	for _, command := range []struct {
		name string
		run  func(app *WorkspaceApp) error
	}{
		{"!my", func(app *WorkspaceApp) error {
			return app.My(ctx, []utils.MyOption{{Type: utils.FavoriteColor, StringValue: utils.ColorName700To1000}})
		}},
	} {
		t.Run(command.name, func(t *testing.T) {
			f := newSystemSeatMoveFixture(t, raceConstants, seat)
			runSeatRace(t, f.repo, interruptFirst, func(operationRepo repository.Repository) error {
				app := newRaceApp(operationRepo, raceConstants, nowFunc)
				app.SetProcessedUser(seat.UserID, seat.UserDisplayName, "", false, false, false)
				return command.run(app.WorkspaceApp)
			}, func(interruptRepo repository.Repository) error {
				return newRaceApp(interruptRepo, raceConstants, nowFunc).OrganizeDBResume(ctx, false)
			})

			seats := seatsOfUser(t, f.repo, seat.UserID)
			require.Len(t, seats, 1)
			assert.Equal(t, repository.WorkState, seats[0].State, "休憩復帰が取り消されている")
			assert.True(t, seats[0].CurrentStateStartedAt.Equal(now))
			assert.Equal(t, utils.SeatAppearanceSchemaVersion, seats[0].Appearance.SchemaVersion, "席の見た目の更新が座席に反映される")
		})
	}
}

// longSittingRaceFixture は、1番席で長時間入室制限にかかる利用者がいる状態を作る。
func longSittingRaceFixture(t *testing.T, now time.Time) (*repository.FirestoreControllerImplements, repository.SeatDoc) {
	t.Helper()
	seat := longSittingSeat(now, 1)
	f := newSystemSeatMoveFixture(t, raceConstants, seat)
	snapshot, err := f.repo.ReadSeat(context.Background(), nil, seat.SeatID, false)
	require.NoError(t, err)
	return f.repo, snapshot
}

// 本人の席移動と長時間入室制限の強制移動が重なっても、1人の利用者は1席だけに座る。
func TestInRaceWithForceMoveKeepsSingleSeat(t *testing.T) {
	integrationtest.RequireFirestoreEmulator(t)
	now := time.Date(2026, 10, 24, 12, 0, 0, 0, timeutil.JapanLocation())
	nowFunc := func() time.Time { return now }
	ctx := context.Background()

	for _, tt := range []struct {
		name           string
		order          raceOrder
		wantFromSeatID int
		wantForceMoved bool
	}{
		{"強制移動が先に確定: 移動後の席から本人の指定席へ移動する", interruptFirst, 2, true},
		{"本人の移動が先に確定: 強制移動は行わない", operationFirst, 1, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			repo, snapshot := longSittingRaceFixture(t, now)
			var userApp, systemApp raceApp
			runSeatRace(t, repo, tt.order, func(operationRepo repository.Repository) error {
				userApp = newRaceApp(operationRepo, raceConstants, nowFunc)
				userApp.SetProcessedUser(snapshot.UserID, snapshot.UserDisplayName, "", false, false, false)
				return userApp.In(ctx, &utils.InOption{IsSeatIDSet: true, SeatID: 4, MinWorkOrderOption: &utils.MinWorkOrderOption{}})
			}, func(interruptRepo repository.Repository) error {
				systemApp = newRaceApp(interruptRepo, raceConstants, nowFunc)
				return systemApp.OrganizeDBForceMove(ctx, []repository.SeatDoc{snapshot}, false)
			})

			seats := seatsOfUser(t, repo, snapshot.UserID)
			require.Len(t, seats, 1, "1人の利用者が複数の席に座っている")
			assert.Equal(t, 4, seats[0].SeatID)
			require.Len(t, userApp.chat.Messages(), 1)
			assert.Contains(t, userApp.chat.Messages()[0], fmt.Sprintf("%d→4番席", tt.wantFromSeatID))
			if tt.wantForceMoved {
				require.Len(t, systemApp.chat.Messages(), 2, "案内と移動の結果")
				assert.Contains(t, systemApp.chat.Messages()[1], "1→2番席")
			} else {
				assert.Empty(t, systemApp.chat.Messages(), "移動しなかった利用者に案内を出さない")
			}
			assert.Empty(t, systemApp.alerts.Alerts())

			user, err := repo.ReadUser(ctx, nil, snapshot.UserID)
			require.NoError(t, err)
			assert.Equal(t, int(now.Sub(snapshot.EnteredAt).Seconds()), user.TotalStudySec, "作業時間は1回だけ加算される")
			// 強制移動と本人の移動は同じ時刻なので、2番席の区間は長さがなく、記録しない。
			assert.Equal(t, 1, countDocsOfUser(t, repo, repository.WorkSegments, snapshot.UserID))
		})
	}
}

// 退室とシステム都合の席移動が、席移動のトランザクション内で重なっても、退室した利用者を再入室させない。
func TestForceMoveRaceWithOutDoesNotReenter(t *testing.T) {
	integrationtest.RequireFirestoreEmulator(t)
	now := time.Date(2026, 10, 24, 12, 0, 0, 0, timeutil.JapanLocation())
	nowFunc := func() time.Time { return now }
	ctx := context.Background()

	for _, tt := range []struct {
		name           string
		order          raceOrder
		wantSystemChat int
	}{
		{"退室が先に確定: 席移動を行わず、何も投稿しない", interruptFirst, 0},
		{"席移動が先に確定: 移動後の席から退室する", operationFirst, 2},
	} {
		t.Run(tt.name, func(t *testing.T) {
			repo, snapshot := longSittingRaceFixture(t, now)
			var userApp, systemApp raceApp
			runSeatRace(t, repo, tt.order, func(operationRepo repository.Repository) error {
				systemApp = newRaceApp(operationRepo, raceConstants, nowFunc)
				return systemApp.OrganizeDBForceMove(ctx, []repository.SeatDoc{snapshot}, false)
			}, func(interruptRepo repository.Repository) error {
				userApp = newRaceApp(interruptRepo, raceConstants, nowFunc)
				userApp.SetProcessedUser(snapshot.UserID, snapshot.UserDisplayName, "", false, false, false)
				return userApp.Out(ctx)
			})

			assert.Empty(t, seatsOfUser(t, repo, snapshot.UserID), "退室した利用者が着席している")
			assert.Len(t, systemApp.chat.Messages(), tt.wantSystemChat)
			assert.Empty(t, systemApp.alerts.Alerts())
			require.Len(t, userApp.chat.Messages(), 1)
			assert.Contains(t, userApp.chat.Messages()[0], "退室しました")
			user, err := repo.ReadUser(ctx, nil, snapshot.UserID)
			require.NoError(t, err)
			assert.Equal(t, int(now.Sub(snapshot.EnteredAt).Seconds()), user.TotalStudySec, "作業時間は1回だけ加算される")
		})
	}
}

// systemMoveCase は、システム都合の席移動を行う処理と、移動前に利用者が座っている席を表す。
type systemMoveCase struct {
	name         string
	constants    repository.ConstantsConfigDoc
	seatID       int
	isMemberSeat bool
	// moveTransaction は、席移動のトランザクションが何番目のトランザクションか。
	moveTransaction int
	run             func(app *WorkspaceApp, snapshot repository.SeatDoc) error
	// systemMessages は、席移動の有無によらず投稿される件数（座席数の削減の告知など）。
	systemMessages int
	// 処理の後に保存されているべき席数の上限。
	wantMaxSeats, wantMemberMaxSeats int
}

// systemMoveCases は、長時間入室制限と、席数を5から3へ減らす場合の席移動を返す。
func systemMoveCases() []systemMoveCase {
	ctx := context.Background()
	shrinkConstants := raceConstants
	shrinkConstants.MaxSeats = 5
	shrinkConstants.MemberMaxSeats = 5
	shrinkConstants.DesiredMaxSeats = 3
	shrinkConstants.DesiredMemberMaxSeats = 3
	shrinkConstants.RecentThresholdMin = 600
	return []systemMoveCase{
		{"長時間入室制限", raceConstants, 1, false, 2, func(app *WorkspaceApp, snapshot repository.SeatDoc) error {
			return app.OrganizeDBForceMove(ctx, []repository.SeatDoc{snapshot}, false)
		}, 0, raceConstants.MaxSeats, raceConstants.MemberMaxSeats},
		{"一般席の削減", shrinkConstants, 5, false, 1, func(app *WorkspaceApp, _ repository.SeatDoc) error {
			return app.adjustGeneralSeats(ctx, shrinkConstants)
		}, 1, 3, 5},
		{"メンバー席の削減", shrinkConstants, 5, true, 1, func(app *WorkspaceApp, _ repository.SeatDoc) error {
			return app.adjustMemberSeats(ctx, shrinkConstants)
		}, 1, 5, 3},
	}
}

// prepare は、seat の利用者だけが入室している状態を作り、保存された座席を返す。
func (c systemMoveCase) prepare(t *testing.T, seat repository.SeatDoc) (*repository.FirestoreControllerImplements, repository.SeatDoc) {
	t.Helper()
	ctx := context.Background()
	integrationtest.ResetFirestore(t)
	require.NoError(t, i18n.LoadLocaleFolderFS())
	repo := integrationtest.NewFirestoreController(t)
	_, err := repo.FirestoreClient().Collection(repository.CONFIG).Doc(repository.SystemConstantsConfigDocName).Set(ctx, c.constants)
	require.NoError(t, err)
	require.NoError(t, repo.CreateUser(ctx, nil, seat.UserID, repository.UserDoc{IsContinuousActive: true, CurrentActivityStateStarted: seat.EnteredAt}))
	createSeat(t, repo, seat, c.isMemberSeat)
	require.NoError(t, repo.CreateUserActivityDoc(ctx, nil, repository.UserActivityDoc{
		UserID: seat.UserID, ActivityType: repository.EnterRoomActivity, SeatID: seat.SeatID, IsMemberSeat: c.isMemberSeat, TakenAt: seat.EnteredAt,
	}))
	snapshot, err := repo.ReadSeat(ctx, nil, seat.SeatID, c.isMemberSeat)
	require.NoError(t, err)
	return repo, snapshot
}

func (c systemMoveCase) requireMaxSeats(t *testing.T, repo *repository.FirestoreControllerImplements) {
	t.Helper()
	constants, err := repo.ReadSystemConstantsConfig(context.Background(), nil)
	require.NoError(t, err)
	assert.Equal(t, c.wantMaxSeats, constants.MaxSeats)
	assert.Equal(t, c.wantMemberMaxSeats, constants.MemberMaxSeats)
}

// システム都合の席移動は、移動の判断と席移動のトランザクションの間に利用者の席が変わった場合、
// 退室した利用者を入室させず、移動の理由がなくなった利用者も移動させない。理由が残っている利用者は移動させる。
// どの場合も、席数の上限の更新まで完了する。
func TestSystemSeatMoveReevaluatesLatestSeat(t *testing.T) {
	integrationtest.RequireFirestoreEmulator(t)
	now := time.Date(2026, 10, 24, 12, 0, 0, 0, timeutil.JapanLocation())
	nowFunc := func() time.Time { return now }
	ctx := context.Background()

	moveTo := func(seatID int) func(app *WorkspaceApp, isMemberSeat bool) error {
		return func(app *WorkspaceApp, isMemberSeat bool) error {
			return app.In(ctx, &utils.InOption{IsSeatIDSet: true, SeatID: seatID, IsMemberSeat: isMemberSeat, MinWorkOrderOption: &utils.MinWorkOrderOption{}})
		}
	}
	userActions := []struct {
		name string
		run  func(app *WorkspaceApp, isMemberSeat bool) error
		// wantSeatID は、処理の後に利用者が座っている席。0 なら退室している。
		wantSeatID int
		wantMoved  bool
		shrinkOnly bool
	}{
		{"退室", func(app *WorkspaceApp, _ bool) error { return app.Out(ctx) }, 0, false, false},
		{"移動の理由がない席へ移動", moveTo(3), 3, false, false},
		{"新しい上限を超える別の席へ移動", moveTo(4), 1, true, true},
	}

	for _, systemMove := range systemMoveCases() {
		for _, action := range userActions {
			if action.shrinkOnly && systemMove.wantMaxSeats == systemMove.constants.MaxSeats && systemMove.wantMemberMaxSeats == systemMove.constants.MemberMaxSeats {
				continue
			}
			t.Run(systemMove.name+"の判断の後に利用者が"+action.name, func(t *testing.T) {
				seat := longSittingSeat(now, systemMove.seatID)
				repo, snapshot := systemMove.prepare(t, seat)

				transactions := 0
				acted := false
				systemRepo := &hookedRepository{FirestoreControllerImplements: repo}
				systemRepo.beforeAttempt = func(attempt int) {
					if attempt != 1 {
						return
					}
					transactions++
					if transactions != systemMove.moveTransaction {
						return
					}
					acted = true
					userApp := newRaceApp(repo, systemMove.constants, nowFunc)
					userApp.SetProcessedUser(seat.UserID, seat.UserDisplayName, "", false, false, systemMove.isMemberSeat)
					assert.NoError(t, action.run(userApp.WorkspaceApp, systemMove.isMemberSeat))
				}
				systemApp := newRaceApp(systemRepo, systemMove.constants, nowFunc)
				require.NoError(t, systemMove.run(systemApp.WorkspaceApp, snapshot))

				require.True(t, acted, "席移動のトランザクションの前に割り込めていない")
				seats := seatsOfUser(t, repo, seat.UserID)
				if action.wantSeatID == 0 {
					require.Empty(t, seats)
				} else {
					require.Len(t, seats, 1)
					assert.Equal(t, action.wantSeatID, seats[0].SeatID)
				}
				wantMessages := systemMove.systemMessages
				if action.wantMoved {
					wantMessages++
				}
				assert.Len(t, systemApp.chat.Messages(), wantMessages, "移動しなかった利用者に投稿しない: %v", systemApp.chat.Messages())
				assert.Empty(t, systemApp.alerts.Alerts())
				systemMove.requireMaxSeats(t, repo)
			})
		}
	}
}

// 休憩中の利用者をシステム都合で移動しても休憩状態を引き継ぎ、休憩の終了予定は自動退室予定を超えない。
func TestSystemSeatMoveKeepsBreakWithinExit(t *testing.T) {
	integrationtest.RequireFirestoreEmulator(t)
	now := time.Date(2026, 10, 24, 12, 0, 0, 0, timeutil.JapanLocation())

	for _, systemMove := range systemMoveCases() {
		t.Run(systemMove.name, func(t *testing.T) {
			seat := longSittingSeat(now, systemMove.seatID)
			seat.State = repository.BreakState
			seat.CurrentStateStartedAt = now.Add(-5 * time.Minute)
			seat.CurrentSegmentStartedAt = seat.CurrentStateStartedAt
			// 移動後の自動退室予定は分単位に切り捨てられ、移動前の休憩の終了予定より早くなる。
			seat.Until = now.Add(20*time.Minute + 59*time.Second)
			seat.CurrentStateUntil = seat.Until
			repo, snapshot := systemMove.prepare(t, seat)

			systemApp := newRaceApp(repo, systemMove.constants, func() time.Time { return now })
			require.NoError(t, systemMove.run(systemApp.WorkspaceApp, snapshot))

			seats := seatsOfUser(t, repo, seat.UserID)
			require.Len(t, seats, 1)
			moved := seats[0]
			assert.NotEqual(t, seat.SeatID, moved.SeatID)
			assert.Equal(t, repository.BreakState, moved.State)
			assert.True(t, moved.CurrentStateStartedAt.Equal(seat.CurrentStateStartedAt), "休憩の開始時刻は引き継ぐ")
			assert.Equal(t, 20*time.Minute, moved.Until.Sub(now), "自動退室予定は延びない")
			assert.Equal(t, 20*time.Minute, moved.CurrentStateUntil.Sub(now), "休憩の終了予定が自動退室予定を超えている")
			systemMove.requireMaxSeats(t, repo)
		})
	}
}

// failingCreateSeatRepository は、座席の作成を必ず失敗させる。
type failingCreateSeatRepository struct {
	*repository.FirestoreControllerImplements
	attempts int
}

func (r *failingCreateSeatRepository) CreateSeat(*firestore.Transaction, repository.SeatDoc, bool) error {
	r.attempts++
	return status.Error(codes.Internal, "synthetic create failure")
}

// 強制移動が確定しなければ、移動の案内を投稿しない。利用者は元の席に残る。
func TestForceMoveFailureDoesNotAnnounceMove(t *testing.T) {
	integrationtest.RequireFirestoreEmulator(t)
	now := time.Date(2026, 10, 24, 12, 0, 0, 0, timeutil.JapanLocation())
	nowFunc := func() time.Time { return now }
	ctx := context.Background()
	repo, snapshot := longSittingRaceFixture(t, now)
	announcement := i18nmsg.OthersForceMove(snapshot.UserDisplayName, presenter.SeatIDStr(snapshot.SeatID, false))

	failingRepo := &failingCreateSeatRepository{FirestoreControllerImplements: repo}
	failed := newRaceApp(failingRepo, raceConstants, nowFunc)
	require.Error(t, failed.OrganizeDBForceMove(ctx, []repository.SeatDoc{snapshot}, false))
	require.Positive(t, failingRepo.attempts, "席移動まで進んでいない")
	assert.NotContains(t, failed.chat.Messages(), announcement)
	seats := seatsOfUser(t, repo, snapshot.UserID)
	require.Len(t, seats, 1)
	assert.True(t, snapshot.Equal(seats[0]), "席が変更されている: %+v", seats[0])

	// 確定したときは、結果より先に案内を投稿する。
	succeeded := newRaceApp(repo, raceConstants, nowFunc)
	require.NoError(t, succeeded.OrganizeDBForceMove(ctx, []repository.SeatDoc{snapshot}, false))
	messages := succeeded.chat.Messages()
	require.Len(t, messages, 2)
	assert.Equal(t, announcement, messages[0])
	assert.Contains(t, messages[1], "1→2番席")
}

// addLongSittingSeat は、長時間入室制限にかかる利用者を seatID 番の一般席に座らせ、その席を返す。
func addLongSittingSeat(t *testing.T, repo *repository.FirestoreControllerImplements, now time.Time, seatID int) repository.SeatDoc {
	t.Helper()
	ctx := context.Background()
	seat := longSittingSeat(now, seatID)
	seat.UserID = fmt.Sprintf("UCsyntheticForceMove%05d", seatID)
	seat.SessionID = fmt.Sprintf("synthetic-force-move-session-%d", seatID)
	seat.UserDisplayName = fmt.Sprintf("長時間ユーザー%d", seatID)
	require.NoError(t, repo.CreateUser(ctx, nil, seat.UserID, repository.UserDoc{}))
	createSeat(t, repo, seat, false)
	require.NoError(t, repo.CreateSeatLimitInBLACKList(ctx, seatID, seat.UserID, now, now.Add(time.Hour), false))
	return seat
}

// checkLongTimeSittingOnce は、居座りチェックのループを、オーナーへの通知が出る1回分だけ動かす。
func checkLongTimeSittingOnce(t *testing.T, app raceApp) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan struct{})
	go func() {
		defer close(done)
		app.GoroutineCheckLongTimeSitting(ctx)
	}()
	assert.Eventually(t, func() bool { return len(app.alerts.Alerts()) > 0 }, 30*time.Second, 10*time.Millisecond)
	cancel()
	<-done
}

// failingUsersRepository は、failures にある利用者の座席の作成を失敗させる。
type failingUsersRepository struct {
	*repository.FirestoreControllerImplements
	failures map[string]error
	onFail   func()
}

func (r *failingUsersRepository) CreateSeat(tx *firestore.Transaction, seat repository.SeatDoc, isMemberSeat bool) error {
	if err := r.failures[seat.UserID]; err != nil {
		if r.onFail != nil {
			r.onFail()
		}
		return err
	}
	if err := r.FirestoreControllerImplements.CreateSeat(tx, seat, isMemberSeat); err != nil {
		return fmt.Errorf("create seat: %w", err)
	}
	return nil
}

// 1人の強制移動に失敗しても、後ろの席の人を移す。失敗は1人に1通ずつオーナーへ知らせ、
// チャットへのエラーの返信は、何人失敗しても1回の確認で1件までにする。
func TestForceMoveContinuesAfterFailure(t *testing.T) {
	integrationtest.RequireFirestoreEmulator(t)
	now := time.Date(2026, 10, 24, 12, 0, 0, 0, timeutil.JapanLocation())
	repo, first := longSittingRaceFixture(t, now)
	second := addLongSittingSeat(t, repo, now, 2)
	third := addLongSittingSeat(t, repo, now, 3)
	failingRepo := &failingUsersRepository{FirestoreControllerImplements: repo, failures: map[string]error{
		first.UserID:  errors.New("synthetic failure of first user"),
		second.UserID: errors.New("synthetic failure of second user"),
	}}
	app := newRaceApp(failingRepo, raceConstants, func() time.Time { return now })

	checkLongTimeSittingOnce(t, app)

	for userID, wantSeatID := range map[string]int{first.UserID: 1, second.UserID: 2, third.UserID: 4} {
		seats := seatsOfUser(t, repo, userID)
		require.Len(t, seats, 1)
		assert.Equal(t, wantSeatID, seats[0].SeatID, userID)
	}
	messages := app.chat.Messages()
	require.Len(t, messages, 3)
	assert.Equal(t, i18nmsg.CommandError(first.UserDisplayName), messages[0])
	assert.Equal(t, i18nmsg.OthersForceMove(third.UserDisplayName, presenter.SeatIDStr(3, false)), messages[1])
	assert.Contains(t, messages[2], "3→4番席")
	alerts := app.alerts.Alerts()
	require.Len(t, alerts, 2)
	for i, userID := range []string{first.UserID, second.UserID} {
		assert.Contains(t, alerts[i], userID)
		assert.Contains(t, alerts[i], failingRepo.failures[userID].Error())
	}
}

// 止められた後は、失敗が何件あっても通知を1通に収め、最初の失敗の内容と残りの件数を残す。
func TestLongTimeSittingFailuresAreReportedOnceAfterStop(t *testing.T) {
	ctx, stop := context.WithCancel(context.Background())
	stop()
	app := newRaceApp(nil, raceConstants, time.Now)

	app.reportLongTimeSittingFailures(ctx, errors.Join(errors.New("1人目の失敗"), errors.New("2人目の失敗"), errors.New("3人目の失敗")))

	alerts := app.alerts.Alerts()
	require.Len(t, alerts, 1)
	assert.Contains(t, alerts[0], "1人目の失敗")
	assert.Contains(t, alerts[0], "ほかの2件")
}

// 移動先の空席がない人が何人いても、後ろの席の人を移す。空席がないことは、チャットには投稿せず、オーナーへ1通にまとめて知らせる。
func TestForceMoveWithoutVacantSeatContinuesAndReportsOnce(t *testing.T) {
	integrationtest.RequireFirestoreEmulator(t)
	now := time.Date(2026, 10, 24, 12, 0, 0, 0, timeutil.JapanLocation())
	ctx := context.Background()
	repo, first := longSittingRaceFixture(t, now)
	second := addLongSittingSeat(t, repo, now, 2)
	third := addLongSittingSeat(t, repo, now, 3)
	for _, userID := range []string{first.UserID, second.UserID} {
		require.NoError(t, repo.CreateSeatLimitInBLACKList(ctx, 4, userID, now, now.Add(time.Hour), false))
	}
	app := newRaceApp(repo, raceConstants, func() time.Time { return now })

	checkLongTimeSittingOnce(t, app)

	for userID, wantSeatID := range map[string]int{first.UserID: 1, second.UserID: 2, third.UserID: 4} {
		seats := seatsOfUser(t, repo, userID)
		require.Len(t, seats, 1)
		assert.Equal(t, wantSeatID, seats[0].SeatID, userID)
	}
	messages := app.chat.Messages()
	require.Len(t, messages, 2, "移動した人への案内と結果だけ")
	assert.Contains(t, messages[1], "3→4番席")
	alerts := app.alerts.Alerts()
	require.Len(t, alerts, 1)
	assert.Contains(t, alerts[0], first.UserID)
	assert.Contains(t, alerts[0], studyspaceerror.ErrNoSeatAvailable.Error())
	assert.Contains(t, alerts[0], "ほかに1人")
}

// 移動の失敗は、原因を見分けられる形でまとめて返す。途中で止められたら、次の席へ進まずに、それまでの失敗を返す。
func TestForceMoveReturnsAllFailures(t *testing.T) {
	integrationtest.RequireFirestoreEmulator(t)
	now := time.Date(2026, 10, 24, 12, 0, 0, 0, timeutil.JapanLocation())
	errFirst, errSecond := errors.New("synthetic failure of first user"), errors.New("synthetic failure of second user")
	for _, tt := range []struct {
		name        string
		stopOnFail  bool
		wantErrs    []error
		notWantErrs []error
	}{
		{"最後まで進む", false, []error{errFirst, errSecond, studyspaceerror.ErrNoSeatAvailable}, nil},
		{"1人目の途中で止められる", true, []error{errFirst}, []error{errSecond, studyspaceerror.ErrNoSeatAvailable, context.Canceled}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			stopCtx, stop := context.WithCancel(context.Background())
			defer stop()
			repo, first := longSittingRaceFixture(t, now)
			second := addLongSittingSeat(t, repo, now, 2)
			third := addLongSittingSeat(t, repo, now, 3)
			require.NoError(t, repo.CreateSeatLimitInBLACKList(context.Background(), 4, third.UserID, now, now.Add(time.Hour), false))
			failingRepo := &failingUsersRepository{FirestoreControllerImplements: repo, failures: map[string]error{first.UserID: errFirst, second.UserID: errSecond}}
			if tt.stopOnFail {
				failingRepo.onFail = stop
			}
			app := newRaceApp(failingRepo, raceConstants, func() time.Time { return now })

			err := app.CheckLongTimeSitting(stopCtx, false)

			for _, want := range tt.wantErrs {
				require.ErrorIs(t, err, want)
			}
			for _, notWant := range tt.notWantErrs {
				require.NotErrorIs(t, err, notWant)
			}
		})
	}
}

// 退室コマンドと自動退室が重なっても退室は1回だけ行われ、作業時間は二重に加算されない。
func TestOutRaceWithAutoExitExitsOnce(t *testing.T) {
	integrationtest.RequireFirestoreEmulator(t)
	now := time.Date(2026, 10, 24, 12, 0, 0, 0, timeutil.JapanLocation())
	nowFunc := func() time.Time { return now }
	ctx := context.Background()
	seat := longSittingSeat(now, 1)
	seat.Until = now.Add(-time.Minute)
	seat.CurrentStateUntil = seat.Until

	for _, tt := range []struct {
		name             string
		order            raceOrder
		wantOutReply     string
		wantAutoExitChat int
	}{
		{"自動退室が先に確定: 退室済みと返信する", interruptFirst, "すでに退室", 1},
		{"退室コマンドが先に確定: 自動退室は何も投稿しない", operationFirst, "退室しました", 0},
	} {
		t.Run(tt.name, func(t *testing.T) {
			f := newSystemSeatMoveFixture(t, raceConstants, seat)
			var userApp, batchApp raceApp
			runSeatRace(t, f.repo, tt.order, func(operationRepo repository.Repository) error {
				userApp = newRaceApp(operationRepo, raceConstants, nowFunc)
				userApp.SetProcessedUser(seat.UserID, seat.UserDisplayName, "", false, false, false)
				return userApp.Out(ctx)
			}, func(interruptRepo repository.Repository) error {
				batchApp = newRaceApp(interruptRepo, raceConstants, nowFunc)
				return batchApp.OrganizeDBAutoExit(ctx, false)
			})

			batchApp.PostOrganizeReplies(ctx)

			assert.Empty(t, seatsOfUser(t, f.repo, seat.UserID))
			require.Len(t, userApp.chat.Messages(), 1)
			assert.Contains(t, userApp.chat.Messages()[0], tt.wantOutReply)
			assert.Len(t, batchApp.chat.Messages(), tt.wantAutoExitChat)
			assert.Empty(t, batchApp.alerts.Alerts())
			assert.Equal(t, 1, countDocsOfUser(t, f.repo, repository.WorkSegments, seat.UserID), "退室の作業区間は1件だけ")
			user, err := f.repo.ReadUser(ctx, nil, seat.UserID)
			require.NoError(t, err)
			assert.Equal(t, int(now.Sub(seat.EnteredAt).Seconds()), user.TotalStudySec, "作業時間は1回だけ加算される")
		})
	}
}

// システム都合の席移動は、判断の後に本人が変更した作業名と作業時間を引き継ぐ。
func TestSystemSeatMoveCarriesLatestSeat(t *testing.T) {
	integrationtest.RequireFirestoreEmulator(t)
	now := time.Date(2026, 10, 24, 12, 0, 0, 0, timeutil.JapanLocation())
	nowFunc := func() time.Time { return now }
	ctx := context.Background()
	repo, snapshot := longSittingRaceFixture(t, now)

	transactions := 0
	systemRepo := &hookedRepository{FirestoreControllerImplements: repo}
	systemRepo.beforeAttempt = func(int) {
		transactions++
		if transactions != 2 {
			return
		}
		userApp := newRaceApp(repo, raceConstants, nowFunc)
		userApp.SetProcessedUser(snapshot.UserID, snapshot.UserDisplayName, "", false, false, false)
		assert.NoError(t, userApp.Change(ctx, &utils.MinWorkOrderOption{IsWorkNameSet: true, WorkName: "変更後の作業", IsDurationMinSet: true, DurationMin: 280}))
	}
	systemApp := newRaceApp(systemRepo, raceConstants, nowFunc)
	require.NoError(t, systemApp.OrganizeDBForceMove(ctx, []repository.SeatDoc{snapshot}, false))

	seats := seatsOfUser(t, repo, snapshot.UserID)
	require.Len(t, seats, 1)
	assert.Equal(t, 2, seats[0].SeatID)
	assert.Equal(t, "変更後の作業", seats[0].WorkName)
	assert.True(t, seats[0].Until.Equal(snapshot.EnteredAt.Add(280*time.Minute)), "変更後の自動退室予定を引き継ぐ: %v", seats[0].Until)
}

// 複数の利用者の操作とバッチ処理が並行しても、停滞や再試行切れを起こさず、全員の操作が1回ずつ反映される。
//
// Emulator はトランザクション内クエリでコレクション全体をロックするため、別々の利用者の操作も互いに競合する。
// 1つの操作が複数回の試行を要しても、SDK の上限の範囲で完了することを確認する。
//
// 各段階に自動退室と休憩復帰の対象を用意し、バッチの更新と利用者の操作を実際に競合させる。
// どちらの対象でもない席も本番の規模で置き、席数が多くても完了することを確かめる。
func TestConcurrentUsersCompleteWithoutRetryExhaustion(t *testing.T) {
	integrationtest.RequireFirestoreEmulator(t)
	integrationtest.ResetFirestore(t)
	require.NoError(t, i18n.LoadLocaleFolderFS())
	const (
		users = 4
		// 各段階で用意する、自動退室と休憩復帰の対象の人数。
		expiredPerStep = 2
		idleSeats      = 150
		// 対象の席と対象外の席は、利用者が使う番号と重ならない範囲に置く。
		firstBatchSeatID = 2*users + 1
		firstIdleSeatID  = 101
	)
	repo := integrationtest.NewFirestoreController(t)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	start := time.Date(2026, 10, 24, 12, 0, 0, 0, timeutil.JapanLocation())
	constants := raceConstants
	constants.MaxSeats = firstIdleSeatID + idleSeats
	constants.RecentThresholdMin = 600
	_, err := repo.FirestoreClient().Collection(repository.CONFIG).Doc(repository.SystemConstantsConfigDocName).Set(ctx, constants)
	require.NoError(t, err)

	userIDs := make([]string, users)
	for i := range userIDs {
		userIDs[i] = fmt.Sprintf("UCsyntheticParallel%05d", i)
		require.NoError(t, repo.CreateUser(ctx, nil, userIDs[i], repository.UserDoc{IsContinuousActive: true, CurrentActivityStateStarted: start}))
	}

	idleSeat := func(i int) repository.SeatDoc {
		return repository.SeatDoc{
			SeatID: firstIdleSeatID + i, UserID: fmt.Sprintf("UCsyntheticIdle%09d", i), SessionID: fmt.Sprintf("synthetic-idle-%d", i),
			UserDisplayName: "対象外ユーザー", WorkName: "対象外", State: repository.WorkState, EnteredAt: start, Until: start.Add(5 * time.Hour),
			CurrentStateStartedAt: start, CurrentStateUntil: start.Add(5 * time.Hour), CurrentSegmentStartedAt: start,
		}
	}
	require.NoError(t, repo.FirestoreClient().RunTransaction(ctx, func(_ context.Context, tx *firestore.Transaction) error {
		for i := range idleSeats {
			if err := repo.CreateSeat(tx, idleSeat(i), false); err != nil {
				return fmt.Errorf("create idle seat: %w", err)
			}
		}
		return nil
	}))
	// createBatchSeats は、now の定時処理で自動退室または休憩復帰する席を作る。どちらも30分前に入室している。
	createBatchSeats := func(step int, now time.Time, state repository.SeatState) []repository.SeatDoc {
		seats := make([]repository.SeatDoc, expiredPerStep)
		for i := range seats {
			seatID := firstBatchSeatID + step*2*expiredPerStep + i
			enteredAt := now.Add(-30 * time.Minute)
			seat := repository.SeatDoc{
				State: state, EnteredAt: enteredAt, Until: now.Add(-time.Second),
				CurrentStateStartedAt: enteredAt, CurrentStateUntil: now.Add(-time.Second), CurrentSegmentStartedAt: enteredAt,
			}
			if state == repository.BreakState {
				seatID += expiredPerStep
				seat.Until = now.Add(5 * time.Hour)
			}
			seat.SeatID = seatID
			seat.UserID = fmt.Sprintf("UCsyntheticBatch%08d", seatID)
			seat.SessionID = fmt.Sprintf("synthetic-batch-%d", seatID)
			seat.UserDisplayName = fmt.Sprintf("定時処理の対象%d", seatID)
			require.NoError(t, repo.CreateUser(ctx, nil, seat.UserID, repository.UserDoc{IsContinuousActive: true, CurrentActivityStateStarted: start}))
			createSeat(t, repo, seat, false)
			seats[i] = seat
		}
		return seats
	}

	var maxAttempts, batchRetries atomic.Int64
	steps := []struct {
		name string
		run  func(app *WorkspaceApp, i int) error
	}{
		{"!in", func(app *WorkspaceApp, i int) error {
			return app.In(ctx, &utils.InOption{IsSeatIDSet: true, SeatID: i + 1, MinWorkOrderOption: &utils.MinWorkOrderOption{IsDurationMinSet: true, DurationMin: 100}})
		}},
		{"!change", func(app *WorkspaceApp, _ int) error {
			return app.Change(ctx, &utils.MinWorkOrderOption{IsWorkNameSet: true, WorkName: "並行作業"})
		}},
		{"!break", func(app *WorkspaceApp, _ int) error {
			return app.Break(ctx, &utils.BreakOption{IsDurationMinSet: true, DurationMin: 20})
		}},
		{"席移動", func(app *WorkspaceApp, i int) error {
			return app.In(ctx, &utils.InOption{IsSeatIDSet: true, SeatID: users + i + 1, MinWorkOrderOption: &utils.MinWorkOrderOption{}})
		}},
		{"!out", func(app *WorkspaceApp, _ int) error { return app.Out(ctx) }},
	}
	for stepIndex, step := range steps {
		now := start.Add(time.Duration(stepIndex+1) * time.Minute)
		exiting := createBatchSeats(stepIndex, now, repository.WorkState)
		resuming := createBatchSeats(stepIndex, now, repository.BreakState)
		var wg sync.WaitGroup
		ready := make(chan struct{})
		errs := make([]error, users+1)
		run := func(slot int, f func(app raceApp) error) {
			wg.Add(1)
			go func() {
				defer wg.Done()
				app := newRaceApp(&hookedRepository{FirestoreControllerImplements: repo, beforeAttempt: func(attempt int) {
					if slot == users && attempt > 1 {
						batchRetries.Add(1)
					}
					for n := int64(attempt); ; {
						current := maxAttempts.Load()
						if n <= current || maxAttempts.CompareAndSwap(current, n) {
							return
						}
					}
				}}, constants, func() time.Time { return now })
				<-ready
				errs[slot] = f(app)
				if alerts := app.alerts.Alerts(); errs[slot] == nil && len(alerts) > 0 {
					errs[slot] = fmt.Errorf("owner alerts: %s", strings.Join(alerts, "\n"))
				}
			}()
		}
		for i, userID := range userIDs {
			run(i, func(app raceApp) error {
				app.SetProcessedUser(userID, fmt.Sprintf("並行ユーザー%d", i), "", false, false, false)
				return step.run(app.WorkspaceApp, i)
			})
		}
		run(users, func(app raceApp) error { return app.OrganizeDB(ctx, false) })
		close(ready)
		wg.Wait()
		for slot, err := range errs {
			require.NoError(t, err, "%s slot=%d", step.name, slot)
		}

		for i, userID := range userIDs {
			seats := seatsOfUser(t, repo, userID)
			if step.name == "!out" {
				require.Empty(t, seats)
				continue
			}
			require.Len(t, seats, 1)
			if step.name == "席移動" {
				require.Equal(t, users+i+1, seats[0].SeatID)
			}
		}
		for _, seat := range exiting {
			require.Empty(t, seatsOfUser(t, repo, seat.UserID), "%s: 期限切れの席が自動退室していない", step.name)
			user, err := repo.ReadUser(ctx, nil, seat.UserID)
			require.NoError(t, err)
			require.True(t, user.LastExited.Equal(now))
			require.Equal(t, 30*60, user.TotalStudySec, "自動退室の作業時間が1回だけ加算される")
		}
		for _, seat := range resuming {
			seats := seatsOfUser(t, repo, seat.UserID)
			require.Len(t, seats, 1)
			require.Equal(t, repository.WorkState, seats[0].State, "%s: 休憩が終わった席が復帰していない", step.name)
			require.True(t, seats[0].CurrentStateStartedAt.Equal(now))
		}
	}
	for _, userID := range userIDs {
		user, err := repo.ReadUser(ctx, nil, userID)
		require.NoError(t, err)
		assert.Equal(t, 2*60, user.TotalStudySec, "入室から休憩開始までの作業時間が1回だけ加算される")
	}
	for i := range idleSeats {
		want := idleSeat(i)
		got, err := repo.ReadSeat(ctx, nil, want.SeatID, false)
		require.NoError(t, err)
		require.True(t, want.Equal(got), "対象外の席が変更されている: %+v", got)
	}
	t.Logf("max attempts per transaction: %d (limit %d), batch retries: %d", maxAttempts.Load(), firestore.DefaultTransactionMaxAttempts, batchRetries.Load())
}
