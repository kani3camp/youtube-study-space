package workspaceapp

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"math/rand"
	"slices"
	"strings"
	"testing"
	"time"

	"cloud.google.com/go/firestore"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"app.modules/core/entrytime"
	"app.modules/core/i18n"
	"app.modules/core/mypage"
	"app.modules/core/repository"
	"app.modules/core/timeutil"
	"app.modules/core/utils"
	"app.modules/core/youtubebot"
)

// worktimeStore は、作業時間の計算に関わる文書だけをメモリに持つ Repository。
// Firestore と同じく、時刻はマイクロ秒で切り捨てて保存し、トランザクションが中断されたら書き込みを捨てる。
// 使わない操作は埋め込んだ nil の Repository に届き、呼ばれるとテストが失敗する。
type worktimeStore struct {
	repository.Repository
	constants repository.ConstantsConfigDoc
	data      worktimeData
	// abortFirst が true なら、次のトランザクションの1回目の試行を、コミット時の競合として捨てる。
	abortFirst bool
}

type worktimeData struct {
	seats      map[bool]map[int]repository.SeatDoc
	users      map[string]repository.UserDoc
	segments   []repository.WorkSegmentDoc
	activities []repository.UserActivityDoc
	orders     []repository.OrderHistoryDoc
}

func (d worktimeData) clone() worktimeData {
	return worktimeData{
		seats:      map[bool]map[int]repository.SeatDoc{false: maps.Clone(d.seats[false]), true: maps.Clone(d.seats[true])},
		users:      maps.Clone(d.users),
		segments:   slices.Clone(d.segments),
		activities: slices.Clone(d.activities),
		orders:     slices.Clone(d.orders),
	}
}

type worktimeDBClient struct {
	repository.DBClient
	store *worktimeStore
}

func (s *worktimeStore) FirestoreClient() repository.DBClient { return worktimeDBClient{store: s} }

func (c worktimeDBClient) RunTransaction(ctx context.Context, f func(context.Context, *firestore.Transaction) error, _ ...firestore.TransactionOption) error {
	before := c.store.data.clone()
	if c.store.abortFirst {
		c.store.abortFirst = false
		if err := f(ctx, &firestore.Transaction{}); err != nil {
			return err
		}
		c.store.data = before.clone()
	}
	err := f(ctx, &firestore.Transaction{})
	if err != nil {
		c.store.data = before
	}
	return err
}

var errWorktimeDocNotFound = status.Error(codes.NotFound, "document not found")

func stored(t time.Time) time.Time { return t.Truncate(time.Microsecond) }

func (s *worktimeStore) ReadSystemConstantsConfig(context.Context, *firestore.Transaction) (repository.ConstantsConfigDoc, error) {
	return s.constants, nil
}

func (s *worktimeStore) seatList(isMember bool, keep func(repository.SeatDoc) bool) []repository.SeatDoc {
	var seats []repository.SeatDoc
	for _, id := range slices.Sorted(maps.Keys(s.data.seats[isMember])) {
		if seat := s.data.seats[isMember][id]; keep(seat) {
			seats = append(seats, seat)
		}
	}
	return seats
}

func (s *worktimeStore) ReadGeneralSeats(context.Context) ([]repository.SeatDoc, error) {
	return s.seatList(false, func(repository.SeatDoc) bool { return true }), nil
}

func (s *worktimeStore) ReadMemberSeats(context.Context) ([]repository.SeatDoc, error) {
	return s.seatList(true, func(repository.SeatDoc) bool { return true }), nil
}

func (s *worktimeStore) ReadSeatsExpiredUntil(_ context.Context, threshold time.Time, isMember bool) ([]repository.SeatDoc, error) {
	return s.seatList(isMember, func(seat repository.SeatDoc) bool { return seat.Until.Before(threshold) }), nil
}

func (s *worktimeStore) ReadSeatsExpiredBreakUntil(_ context.Context, threshold time.Time, isMember bool) ([]repository.SeatDoc, error) {
	return s.seatList(isMember, func(seat repository.SeatDoc) bool {
		return seat.State == repository.BreakState && seat.CurrentStateUntil.Before(threshold)
	}), nil
}

func (s *worktimeStore) ReadSeat(_ context.Context, _ *firestore.Transaction, seatID int, isMember bool) (repository.SeatDoc, error) {
	seat, ok := s.data.seats[isMember][seatID]
	if !ok {
		return repository.SeatDoc{}, fmt.Errorf("read seat: %w", errWorktimeDocNotFound)
	}
	return seat, nil
}

func (s *worktimeStore) ReadSeatWithUserID(_ context.Context, _ *firestore.Transaction, userID string, isMember bool) (repository.SeatDoc, error) {
	seats := s.seatList(isMember, func(seat repository.SeatDoc) bool { return seat.UserID == userID })
	if len(seats) == 0 {
		return repository.SeatDoc{}, fmt.Errorf("read seat: %w", errWorktimeDocNotFound)
	}
	return seats[0], nil
}

func (s *worktimeStore) putSeat(seat repository.SeatDoc, isMember bool) {
	for _, at := range []*time.Time{&seat.EnteredAt, &seat.Until, &seat.CurrentStateStartedAt, &seat.CurrentStateUntil, &seat.CurrentSegmentStartedAt} {
		*at = stored(*at)
	}
	s.data.seats[isMember][seat.SeatID] = seat
}

func (s *worktimeStore) CreateSeat(_ *firestore.Transaction, seat repository.SeatDoc, isMember bool) error {
	if _, ok := s.data.seats[isMember][seat.SeatID]; ok {
		return errors.New("seat already exists")
	}
	s.putSeat(seat, isMember)
	return nil
}

func (s *worktimeStore) UpdateSeat(_ context.Context, _ *firestore.Transaction, seat repository.SeatDoc, isMember bool) error {
	s.putSeat(seat, isMember)
	return nil
}

func (s *worktimeStore) DeleteSeat(_ context.Context, _ *firestore.Transaction, seatID int, isMember bool) error {
	delete(s.data.seats[isMember], seatID)
	return nil
}

func (s *worktimeStore) ReadUser(_ context.Context, _ *firestore.Transaction, userID string) (repository.UserDoc, error) {
	user, ok := s.data.users[userID]
	if !ok {
		return repository.UserDoc{}, fmt.Errorf("read user: %w", errWorktimeDocNotFound)
	}
	return user, nil
}

func (s *worktimeStore) updateUser(userID string, update func(*repository.UserDoc)) error {
	user, ok := s.data.users[userID]
	if !ok {
		return fmt.Errorf("update user: %w", errWorktimeDocNotFound)
	}
	update(&user)
	s.data.users[userID] = user
	return nil
}

func (s *worktimeStore) UpdateUserLastEnteredDate(_ *firestore.Transaction, userID string, at time.Time) error {
	return s.updateUser(userID, func(user *repository.UserDoc) { user.LastEntered = stored(at) })
}

func (s *worktimeStore) UpdateUserLastExitedDate(_ *firestore.Transaction, userID string, at time.Time) error {
	return s.updateUser(userID, func(user *repository.UserDoc) { user.LastExited = stored(at) })
}

func (s *worktimeStore) UpdateUserTotalTime(_ *firestore.Transaction, userID string, total, daily int) error {
	return s.updateUser(userID, func(user *repository.UserDoc) { user.TotalStudySec, user.DailyTotalStudySec = total, daily })
}

func (s *worktimeStore) UpdateUserLastRPProcessed(_ *firestore.Transaction, userID string, at time.Time) error {
	return s.updateUser(userID, func(user *repository.UserDoc) { user.LastRPProcessed = stored(at) })
}

func (s *worktimeStore) UpdateUserIsContinuousActiveAndCurrentActivityStateStarted(_ context.Context, _ *firestore.Transaction, userID string, active bool, startedAt time.Time) error {
	return s.updateUser(userID, func(user *repository.UserDoc) {
		user.IsContinuousActive, user.CurrentActivityStateStarted = active, stored(startedAt)
	})
}

func (s *worktimeStore) CreateUserActivityDoc(_ context.Context, _ *firestore.Transaction, activity repository.UserActivityDoc) error {
	activity.TakenAt = stored(activity.TakenAt)
	s.data.activities = append(s.data.activities, activity)
	return nil
}

func (s *worktimeStore) CountUserOrdersOfTheDay(_ context.Context, userID string, date time.Time) (int64, error) {
	var count int64
	for _, order := range s.data.orders {
		if order.UserID == userID && timeutil.DateEqualJST(order.OrderedAt, date) {
			count++
		}
	}
	return count, nil
}

func (s *worktimeStore) CreateOrderHistoryDoc(_ context.Context, _ *firestore.Transaction, order repository.OrderHistoryDoc) error {
	order.OrderedAt = stored(order.OrderedAt)
	s.data.orders = append(s.data.orders, order)
	return nil
}

func (s *worktimeStore) seatActivities(kind repository.UserActivityType, from time.Time, userID string, seatID int, isMember bool) []repository.UserActivityDoc {
	var activities []repository.UserActivityDoc
	for _, activity := range s.data.activities {
		if activity.ActivityType == kind && activity.UserID == userID && activity.SeatID == seatID && activity.IsMemberSeat == isMember && !activity.TakenAt.Before(from) {
			activities = append(activities, activity)
		}
	}
	return activities
}

func (s *worktimeStore) GetEnterRoomUserActivityDocIDsAfterDateForUserAndSeat(_ context.Context, from time.Time, userID string, seatID int, isMember bool) ([]repository.UserActivityDoc, error) {
	return s.seatActivities(repository.EnterRoomActivity, from, userID, seatID, isMember), nil
}

func (s *worktimeStore) GetExitRoomUserActivityDocIDsAfterDateForUserAndSeat(_ context.Context, from time.Time, userID string, seatID int, isMember bool) ([]repository.UserActivityDoc, error) {
	return s.seatActivities(repository.ExitRoomActivity, from, userID, seatID, isMember), nil
}

func (s *worktimeStore) CreateWorkSegmentDoc(_ context.Context, _ *firestore.Transaction, segment repository.WorkSegmentDoc) error {
	segment.StartedAt, segment.EndedAt = stored(segment.StartedAt), stored(segment.EndedAt)
	s.data.segments = append(s.data.segments, segment)
	return nil
}

func (s *worktimeStore) ReadWorkStateSegmentsBySessionID(_ context.Context, sessionID string) ([]repository.WorkSegmentDoc, error) {
	var segments []repository.WorkSegmentDoc
	for _, segment := range s.data.segments {
		if segment.SessionID == sessionID && segment.SegmentType == repository.WorkState {
			segments = append(segments, segment)
		}
	}
	return segments, nil
}

func (s *worktimeStore) ReadSeatLimitsWHITEListWithSeatIDAndUserID(_ context.Context, seatID int, userID string, _ bool) ([]repository.SeatLimitDoc, error) {
	// 同じ席に座り続けられる時間の制限は対象にしないため、常に座ってよいことにする。
	return []repository.SeatLimitDoc{{SeatID: seatID, UserID: userID, Until: time.Date(9999, 1, 1, 0, 0, 0, 0, time.UTC)}}, nil
}

func (s *worktimeStore) ReadSeatLimitsBLACKListWithSeatIDAndUserID(context.Context, int, string, bool) ([]repository.SeatLimitDoc, error) {
	return nil, nil
}

type discardingChatBot struct{ youtubebot.LiveChatBot }

func (discardingChatBot) PostMessage(context.Context, string) error { return nil }

type failingAlertBot struct{ messages []string }

func (b *failingAlertBot) SendMessage(_ context.Context, message string) error {
	b.messages = append(b.messages, message)
	return nil
}

func (b *failingAlertBot) SendMessageWithError(_ context.Context, message string, err error) error {
	b.messages = append(b.messages, fmt.Sprintf("%s: %v", message, err))
	return nil
}

const (
	worktimeUserID      = "synthetic-user"
	worktimeModeratorID = "synthetic-moderator"
)

// worktimeSimulation は、1人の利用者への操作列を実際のコマンド・定時処理で実行し、
// 実装の時計や集計を使わずに数えた「座って作業していた時間」と比べる。
type worktimeSimulation struct {
	t      *testing.T
	store  *worktimeStore
	alerts *failingAlertBot
	app    *WorkspaceApp
	now    time.Time
	log    []string

	// 操作の間の状態から数えた、正しい値。
	worked      []mypage.Interval
	seated      map[worktimeSeatKey][]mypage.Interval // 席ごとの、座っていた時間
	activeDays  map[string]bool                       // 席にいた日（JST）
	lastDay     string                                // 最後に日次処理を予約した日
	resetAt     time.Time                             // この日の日次処理を行う時刻
	resetIsDone bool
}

type worktimeSeatKey struct {
	isMember bool
	seatID   int
}

func newWorktimeSimulation(t *testing.T, start time.Time) *worktimeSimulation {
	t.Helper()
	store := &worktimeStore{
		constants: repository.ConstantsConfigDoc{
			YoutubeMembershipEnabled: true, MaxSeats: 5, MemberMaxSeats: 5,
			MinWorkTimeMin: 5, MaxWorkTimeMin: 360, DefaultWorkTimeMin: 120,
			MinBreakDurationMin: 5, MaxBreakDurationMin: 120, DefaultBreakDurationMin: 30,
			RecentRangeMin: 180, RecentThresholdMin: 60,
		},
		data: worktimeData{
			seats: map[bool]map[int]repository.SeatDoc{false: {}, true: {}},
			users: map[string]repository.UserDoc{worktimeUserID: {RegistrationDate: start}},
		},
	}
	s := &worktimeSimulation{t: t, store: store, alerts: &failingAlertBot{}, now: start, activeDays: map[string]bool{}, seated: map[worktimeSeatKey][]mypage.Interval{}, resetIsDone: true, lastDay: worktimeDay(start)}
	s.app = &WorkspaceApp{
		Configs: &Configs{Constants: store.constants}, Repository: store, LiveChatBot: discardingChatBot{},
		alertOwnerBot: s.alerts, logModeratorsBot: s.alerts, nowFunc: func() time.Time { return s.now },
	}
	return s
}

func worktimeDay(t time.Time) string { return t.In(timeutil.JapanLocation()).Format("2006-01-02") }

func (s *worktimeSimulation) seat() (*repository.SeatDoc, bool) {
	for _, isMember := range []bool{false, true} {
		if seats := s.store.seatList(isMember, func(seat repository.SeatDoc) bool { return seat.UserID == worktimeUserID }); len(seats) > 0 {
			return &seats[0], isMember
		}
	}
	return nil, false
}

// advance は時刻を進め、その間に席で作業していた時間と、席にいた日を数える。
func (s *worktimeSimulation) advance(to time.Time) {
	if seat, isMember := s.seat(); seat != nil {
		key := worktimeSeatKey{isMember, seat.SeatID}
		s.seated[key] = append(s.seated[key], mypage.Interval{Start: s.now, End: to})
		if seat.State == repository.WorkState {
			s.worked = append(s.worked, mypage.Interval{Start: s.now, End: to})
		}
		for at := s.now; !at.After(to); at = at.Add(time.Hour) {
			s.activeDays[worktimeDay(at)] = true
		}
		s.activeDays[worktimeDay(to)] = true
	}
	s.now = to
}

func (s *worktimeSimulation) wantWithin(start, end time.Time) time.Duration {
	return durationWithin(s.worked, start, end)
}

func durationWithin(spans []mypage.Interval, start, end time.Time) time.Duration {
	var total time.Duration
	for _, span := range spans {
		if span.Start.Before(start) {
			span.Start = start
		}
		if span.End.After(end) {
			span.End = end
		}
		if span.End.After(span.Start) {
			total += span.End.Sub(span.Start)
		}
	}
	return total
}

// do は、利用者としてコマンドを実行する。
func (s *worktimeSimulation) do(name string, command func(ctx context.Context) error) {
	s.log = append(s.log, s.now.Format("01-02 15:04:05.000000")+" "+name)
	s.app.SetProcessedUser(worktimeUserID, "利用者", "", false, false, true)
	s.require(command(context.Background()))
	if seat, _ := s.seat(); seat != nil {
		s.activeDays[worktimeDay(s.now)] = true
	}
}

func (s *worktimeSimulation) require(err error) {
	s.t.Helper()
	require.NoError(s.t, err, s.history())
}

func (s *worktimeSimulation) history() string { return "操作列:\n" + strings.Join(s.log, "\n") }

// dailyBatch は、日次処理の作業時間のリセットと連続の状態の更新を行う。
func (s *worktimeSimulation) dailyBatch() {
	s.do("日次処理", func(ctx context.Context) error {
		s.store.resetDailyTotals(s.now)
		return s.app.UpdateUserRP(ctx, worktimeUserID, s.now)
	})
	s.resetIsDone = true
}

// resetDailyTotals は、FirestoreControllerImplements の日次リセットと同じ更新を行う。
func (s *worktimeStore) resetDailyTotals(now time.Time) {
	for id, user := range s.data.users {
		user.DailyTotalStudySec = user.DailyTotalStudySecAt(now)
		s.data.users[id] = user
	}
}

func (s *worktimeSimulation) step(r *rand.Rand) {
	next := s.now.Add(randomGap(r, s.now))
	if day := worktimeDay(next); day != s.lastDay {
		if !s.resetIsDone { // 1日のうちには必ず終わる
			s.dailyBatch()
		}
		s.lastDay, s.resetIsDone = day, false
		jst := next.In(timeutil.JapanLocation())
		midnight := time.Date(jst.Year(), jst.Month(), jst.Day(), 0, 0, 0, 0, jst.Location())
		// ふだんは数分以内に終わる。失敗して後から再実行する日もある。
		s.resetAt = midnight.Add(time.Duration(r.Int63n(int64(3 * time.Minute))))
		if r.Intn(4) == 0 {
			s.resetAt = midnight.Add(time.Duration(r.Int63n(int64(12 * time.Hour))))
		}
	}
	if !s.resetIsDone && !s.resetAt.After(next) {
		if s.resetAt.After(s.now) {
			s.advance(s.resetAt)
		}
		s.check()
		s.dailyBatch()
		s.check()
	}
	if next.After(s.now) {
		s.advance(next)
	}
	s.check()

	s.store.abortFirst = r.Intn(3) == 0
	workName := &utils.MinWorkOrderOption{IsWorkNameSet: true, WorkName: fmt.Sprintf("作業%d", r.Intn(3))}
	switch r.Intn(13) {
	case 0:
		s.do("!in", func(ctx context.Context) error {
			return s.app.In(ctx, &utils.InOption{MinWorkOrderOption: workName})
		})
	case 1, 2:
		isMember, seatID := r.Intn(2) == 0, 1+r.Intn(5)
		s.do(fmt.Sprintf("席%d(メンバー=%v)へ入室・移動", seatID, isMember), func(ctx context.Context) error {
			option := &utils.InOption{IsSeatIDSet: true, SeatID: seatID, IsMemberSeat: isMember, MinWorkOrderOption: &utils.MinWorkOrderOption{}}
			if r.Intn(2) == 0 {
				option.MinWorkOrderOption = workName
			}
			return s.app.In(ctx, option)
		})
	case 3, 4:
		s.do("!break", func(ctx context.Context) error {
			return s.app.Break(ctx, &utils.BreakOption{IsDurationMinSet: true, DurationMin: 5 + r.Intn(100)})
		})
	case 5, 6:
		s.do("!resume", func(ctx context.Context) error { return s.app.Resume(ctx, &utils.WorkNameOption{}) })
	case 7:
		s.do("!change", func(ctx context.Context) error { return s.app.Change(ctx, workName) })
	case 8:
		s.do("!clear", s.app.Clear)
	case 9, 10:
		s.do("!more", func(ctx context.Context) error { return s.app.More(ctx, &utils.MoreOption{}) })
	case 11:
		s.do("!out", s.app.Out)
	case 12:
		if seat, isMember := s.seat(); seat != nil {
			s.do("!kick", func(ctx context.Context) error {
				s.app.SetProcessedUser(worktimeModeratorID, "モデレーター", "", true, false, true)
				return s.app.Kick(ctx, &utils.KickOption{SeatID: seat.SeatID, IsTargetMemberSeat: isMember})
			})
			s.alerts.messages = nil // モデレーターへの記録は確認の対象にしない
		}
	}
	s.check()
	// 毎分の整理は、コマンドと同じ瞬間にも、直後にも動く。
	if r.Intn(2) == 0 {
		s.advance(s.now.Add(time.Duration(1 + r.Int63n(int64(time.Millisecond)))))
	}
	s.store.abortFirst = r.Intn(3) == 0
	for _, isMember := range []bool{true, false} {
		s.do(fmt.Sprintf("毎分の整理(メンバー=%v)", isMember), func(ctx context.Context) error { return s.app.OrganizeDB(ctx, isMember) })
	}
	s.check()
}

// randomGap は次の操作までの時間を返す。0時の前後1秒と、0時ちょうどを選びやすくする。
func randomGap(r *rand.Rand, now time.Time) time.Duration {
	jst := now.In(timeutil.JapanLocation())
	untilMidnight := time.Date(jst.Year(), jst.Month(), jst.Day()+1, 0, 0, 0, 0, jst.Location()).Sub(now)
	if untilMidnight > 2*time.Second && untilMidnight < 4*time.Hour && r.Intn(3) == 0 {
		return untilMidnight + []time.Duration{0, -time.Microsecond, time.Microsecond, -time.Duration(1 + r.Int63n(int64(time.Second))), time.Duration(r.Int63n(int64(time.Second)))}[r.Intn(5)]
	}
	switch r.Intn(10) {
	case 0:
		return time.Duration(1 + r.Int63n(int64(5*time.Second)))
	case 1:
		return time.Duration(1 + r.Int63n(int64(30*time.Hour)))
	default:
		return time.Duration(1 + r.Int63n(int64(3*time.Hour)))
	}
}

// check は、その時刻に見える累計・今日・作業の区間・連続日数・マイページの集計が、正しい値と合うことを確かめる。
func (s *worktimeSimulation) check() {
	s.t.Helper()
	ctx := context.Background()
	jst := s.now.In(timeutil.JapanLocation())
	midnight := time.Date(jst.Year(), jst.Month(), jst.Day(), 0, 0, 0, 0, jst.Location())
	// 状態が変わるごと・区間ごとに1秒未満を切り捨てるため、区間の数の秒数までは少なく出てよい。多く出るのは丸めの誤差だけ。
	segmentsToday := 0
	for _, segment := range s.store.data.segments {
		if segment.EndedAt.After(midnight) {
			segmentsToday++
		}
	}
	const upper = 0.001
	within := func(name string, want, got float64, segments int) {
		s.t.Helper()
		if got > want+upper || got <= want-float64(segments+1)-upper {
			require.Failf(s.t, name, "正しい値 %.3f 秒、実際 %.3f 秒、時刻 %s\n%s", want, got, jst.Format(time.RFC3339Nano), s.history())
		}
	}
	wantTotal := s.wantWithin(time.Time{}, s.now).Seconds()
	wantToday := s.wantWithin(midnight, s.now).Seconds()

	total, daily, err := s.app.GetUserRealtimeTotalStudyDurations(ctx, &firestore.Transaction{}, worktimeUserID)
	s.require(err)
	within("累計", wantTotal, total.Seconds(), len(s.store.data.segments))
	within("今日", wantToday, daily.Seconds(), segmentsToday)

	user := s.store.data.users[worktimeUserID]
	seat, isMember := s.seat()
	var segmentSec int
	for i, segment := range s.store.data.segments {
		if segment.SegmentType == repository.WorkState {
			segmentSec += segment.DurationSec
		}
		if i > 0 && segment.StartedAt.Before(s.store.data.segments[i-1].EndedAt) {
			require.Fail(s.t, "作業の区間が重なっている", s.history())
		}
	}
	if seat != nil && seat.State == repository.WorkState {
		segmentSec += int(s.now.Sub(seat.CurrentSegmentStartedAt).Seconds())
	}
	within("作業の区間の合計", wantTotal, float64(segmentSec), len(s.store.data.segments))

	response, err := mypage.Aggregate(mypage.WorkSnapshot{
		AsOf: s.now, UID: worktimeUserID, User: &user, Seat: seat, MemberSeat: isMember,
		Segments: s.recentSegments(),
	}, mypage.Section[mypage.Account]{})
	s.require(err)
	if summary := response.Summary.Data; summary == nil || summary.Today.WorkSec == nil || summary.Lifetime.WorkSec == nil {
		require.Failf(s.t, "マイページの集計が出ない", "%s\n席 %+v\n区間 %+v\n%s", *response.Summary.ReasonCode, seat, s.recentSegments(), s.history())
	}
	within("マイページの今日", wantToday, float64(*response.Summary.Data.Today.WorkSec), segmentsToday)
	within("マイページの累計", wantTotal, float64(*response.Summary.Data.Lifetime.WorkSec), len(s.store.data.segments))

	streak := 0
	if user.IsContinuousActive {
		streak = utils.ContinuousActiveDayNumber(user.CurrentActivityStateStarted, utils.LastActiveAt(user.LastEntered, user.LastExited, seat != nil, s.now), s.now)
	}
	if want := s.wantStreak(midnight); want != streak {
		require.Failf(s.t, "連続日数", "正しい値 %d 日、実際 %d 日、時刻 %s\n%s", want, streak, jst.Format(time.RFC3339Nano), s.history())
	}
	s.checkRecentSittingTime()
	require.Empty(s.t, s.alerts.messages, s.history())
}

// checkRecentSittingTime は、席ごとの最近の着席時間が、入退室の記録から正しく求まることを確かめる。
func (s *worktimeSimulation) checkRecentSittingTime() {
	s.t.Helper()
	from := s.now.Add(-time.Duration(s.store.constants.RecentRangeMin) * time.Minute)
	for key, spans := range s.seated {
		if len(s.store.seatActivities(repository.EnterRoomActivity, from, worktimeUserID, key.seatID, key.isMember)) == 0 &&
			len(s.store.seatActivities(repository.ExitRoomActivity, from, worktimeUserID, key.seatID, key.isMember)) == 0 {
			continue // 期間中に入退室がない席は、座り続けていても0になる
		}
		got, err := s.app.GetRecentUserSittingTimeForSeat(context.Background(), worktimeUserID, key.seatID, key.isMember)
		s.require(err)
		require.InDelta(s.t, durationWithin(spans, from, s.now).Seconds(), got.Seconds(), 0.001, "最近の着席時間 %+v\n%s", key, s.history())
	}
}

// recentSegments は、マイページが読む範囲（今週の始まりと6日前の早い方から後）の区間を返す。
func (s *worktimeSimulation) recentSegments() []repository.WorkSegmentDoc {
	start := mypage.StatisticsWindows(s.now).QueryStart()
	var segments []repository.WorkSegmentDoc
	for _, segment := range s.store.data.segments {
		if segment.EndedAt.After(start) {
			segments = append(segments, segment)
		}
	}
	return segments
}

func (s *worktimeSimulation) wantStreak(today time.Time) int {
	day := today
	if !s.activeDays[worktimeDay(day)] {
		day = day.AddDate(0, 0, -1)
	}
	days := 0
	for ; s.activeDays[worktimeDay(day)]; day = day.AddDate(0, 0, -1) {
		days++
	}
	return days
}

// 入室・移動・休憩・再開・作業名の変更・延長・退室・強制退室・自動退室・日次処理をどんな順で行っても、
// 累計・今日の作業時間・作業の区間・連続日数・マイページの集計が、席で作業していた時間と一致する。
func TestWorkTimeInvariantsOverRandomOperations(t *testing.T) {
	require.NoError(t, i18n.LoadLocaleFolderFS())
	logger := slog.Default()
	slog.SetDefault(slog.New(slog.DiscardHandler))
	t.Cleanup(func() { slog.SetDefault(logger) })
	for seed := range int64(300) {
		t.Run(fmt.Sprintf("seed=%d", seed), func(t *testing.T) {
			r := rand.New(rand.NewSource(seed))
			s := newWorktimeSimulation(t, time.Date(2026, 12, 28, 20, 0, 0, r.Intn(1e9), timeutil.JapanLocation()))
			for range 40 {
				s.step(r)
			}
		})
	}
}

// 作業名の変更を何度もして、作業の区間が多くなっても、正しい記録に検算の知らせを出さない。
func TestManyWorkSegmentsDoNotNotifyWorkTimeDiff(t *testing.T) {
	require.NoError(t, i18n.LoadLocaleFolderFS())
	for name, start := range map[string]time.Time{
		"日中":     time.Date(2026, 12, 28, 12, 0, 0, 0, timeutil.JapanLocation()),
		"0時をまたぐ": time.Date(2026, 12, 28, 23, 40, 0, 0, timeutil.JapanLocation()),
	} {
		t.Run(name, func(t *testing.T) {
			s := newWorktimeSimulation(t, start)
			s.do("!in", func(ctx context.Context) error {
				return s.app.In(ctx, &utils.InOption{MinWorkOrderOption: &utils.MinWorkOrderOption{}})
			})
			for i := range 40 {
				s.advance(s.now.Add(time.Minute + 999*time.Millisecond)) // 区間ごとに0.999秒を切り捨てる
				s.do("!change", func(ctx context.Context) error {
					return s.app.Change(ctx, &utils.MinWorkOrderOption{IsWorkNameSet: true, WorkName: fmt.Sprintf("作業%d", i)})
				})
			}
			s.advance(s.now.Add(time.Minute + 999*time.Millisecond))
			s.do("!out", s.app.Out)
			require.Len(t, s.store.data.segments, 41)
			require.Empty(t, s.alerts.messages)
		})
	}
}

// newResumedByOrganizer は、休憩していた利用者を、毎分の整理が resumedAt に再開させたところまで進める。
func newResumedByOrganizer(t *testing.T, resumedAt time.Time) *worktimeSimulation {
	t.Helper()
	s := newWorktimeSimulation(t, resumedAt.Add(-40*time.Minute-30*time.Second))
	s.do("!in", func(ctx context.Context) error {
		return s.app.In(ctx, &utils.InOption{IsSeatIDSet: true, SeatID: 1, MinWorkOrderOption: &utils.MinWorkOrderOption{}})
	})
	s.advance(s.now.Add(30 * time.Minute))
	s.do("!break", func(ctx context.Context) error {
		return s.app.Break(ctx, &utils.BreakOption{IsDurationMinSet: true, DurationMin: 10})
	})
	s.advance(resumedAt)
	s.do("毎分の整理", func(ctx context.Context) error { return s.app.OrganizeDB(ctx, false) })
	seat, _ := s.seat()
	require.Equal(t, repository.WorkState, seat.State)
	return s
}

// doWithClockBehind は、behind だけ遅れた時計でコマンドを実行する。
func (s *worktimeSimulation) doWithClockBehind(behind time.Duration, name string, command func(ctx context.Context) error) {
	actual := s.now
	s.now = actual.Add(-behind)
	s.do(name, command)
	s.checkRecentSittingTime()
	s.now = actual
}

func (s *worktimeSimulation) requireRecordedSegmentsHaveLength() {
	for _, segment := range s.store.data.segments {
		require.True(s.t, segment.EndedAt.After(segment.StartedAt), "長さのない区間 %+v\n%s", segment, s.history())
	}
}

func reenter(app *WorkspaceApp) func(ctx context.Context) error {
	return func(ctx context.Context) error {
		return app.In(ctx, &utils.InOption{IsSeatIDSet: true, SeatID: 3, MinWorkOrderOption: &utils.MinWorkOrderOption{}})
	}
}

// Bot の時計が毎分の整理より遅れていて、整理が作業を再開させた直後にコマンドを受けても、区間は逆転も重複もせず、
// MyPage の集計が出続ける。同じ瞬間（遅れなし）でも同じ。
func TestWorkSegmentsStayOrderedWhenBotClockIsBehind(t *testing.T) {
	require.NoError(t, i18n.LoadLocaleFolderFS())
	noOption := &utils.MinWorkOrderOption{}
	commands := map[string]func(app *WorkspaceApp, ctx context.Context) error{
		"!out":   (*WorkspaceApp).Out,
		"!clear": (*WorkspaceApp).Clear,
		"!change": func(app *WorkspaceApp, ctx context.Context) error {
			return app.Change(ctx, &utils.MinWorkOrderOption{IsWorkNameSet: true, WorkName: "次の作業"})
		},
		"!break": func(app *WorkspaceApp, ctx context.Context) error { return app.Break(ctx, &utils.BreakOption{}) },
		"席の移動": func(app *WorkspaceApp, ctx context.Context) error {
			return app.In(ctx, &utils.InOption{IsSeatIDSet: true, SeatID: 2, IsMemberSeat: true, MinWorkOrderOption: noOption})
		},
		"同じ席で作業名を変更": func(app *WorkspaceApp, ctx context.Context) error {
			return app.In(ctx, &utils.InOption{MinWorkOrderOption: &utils.MinWorkOrderOption{IsWorkNameSet: true, WorkName: "次の作業"}})
		},
	}
	noon := time.Date(2026, 12, 28, 12, 0, 0, 0, timeutil.JapanLocation())
	for name, command := range commands {
		for _, behind := range []time.Duration{0, time.Nanosecond, time.Second, maxClockSkew} {
			t.Run(fmt.Sprintf("%s/遅れ%v", name, behind), func(t *testing.T) {
				s := newResumedByOrganizer(t, noon)
				s.doWithClockBehind(behind, name, func(ctx context.Context) error { return command(s.app, ctx) })
				s.advance(s.now.Add(2 * time.Minute))
				s.check()
				s.requireRecordedSegmentsHaveLength()
			})
		}
	}
}

// 時計の遅れた Bot が、退室の直後に同じ利用者を入室させても、次の入室は前の退室より前にならない。
func TestReentryDoesNotOverlapPreviousExitWhenBotClockIsBehind(t *testing.T) {
	require.NoError(t, i18n.LoadLocaleFolderFS())
	noon := time.Date(2026, 12, 28, 12, 0, 0, 0, timeutil.JapanLocation())
	midnight := time.Date(2026, 12, 29, 0, 0, 0, 0, timeutil.JapanLocation())

	requireOrdered := func(t *testing.T, s *worktimeSimulation, exitedAt time.Time) {
		t.Helper()
		user := s.store.data.users[worktimeUserID]
		require.True(t, user.LastExited.Equal(exitedAt), "退室 %v", user.LastExited)
		require.False(t, user.LastEntered.Before(user.LastExited), "入室 %v、退室 %v", user.LastEntered, user.LastExited)
		seat, _ := s.seat()
		require.True(t, seat.EnteredAt.Equal(user.LastEntered))
		require.True(t, seat.CurrentSegmentStartedAt.Equal(user.LastEntered))
		activities := s.store.data.activities
		require.True(t, activities[len(activities)-1].TakenAt.Equal(user.LastEntered))
		require.Equal(t, time.Duration(s.store.constants.DefaultWorkTimeMin)*time.Minute, seat.Until.Sub(seat.EnteredAt))
		s.advance(s.now.Add(2 * time.Minute))
		s.check()
		s.requireRecordedSegmentsHaveLength()
	}

	for name, resumedAt := range map[string]time.Time{"日中": noon, "0時の直後に再開": midnight.Add(200 * time.Millisecond)} {
		t.Run("自動の再開の直後に退室して再入室/"+name, func(t *testing.T) {
			s := newResumedByOrganizer(t, resumedAt)
			s.doWithClockBehind(time.Second, "!out", s.app.Out)
			s.doWithClockBehind(500*time.Millisecond, "!in", reenter(s.app))
			requireOrdered(t, s, resumedAt)
		})
	}

	for name, exitedAt := range map[string]time.Time{"日中": noon, "0時の直後": midnight.Add(200 * time.Millisecond)} {
		t.Run("自動退室の直後に再入室/"+name, func(t *testing.T) {
			s := newWorktimeSimulation(t, exitedAt.Add(-time.Duration(120)*time.Minute-10*time.Second))
			s.do("!in", reenter(s.app))
			s.advance(exitedAt)
			s.do("毎分の整理", func(ctx context.Context) error { return s.app.OrganizeDB(ctx, false) })
			seat, _ := s.seat()
			require.Nil(t, seat)
			s.doWithClockBehind(time.Second, "!in", reenter(s.app))
			requireOrdered(t, s, exitedAt)
		})
	}
}

// 時計のずれでは説明できない未来の時刻は、次の記録へ引き継がない。逆転した区間も記録しない。
func TestRecordedTimeFarInTheFutureIsNotCarriedOver(t *testing.T) {
	require.NoError(t, i18n.LoadLocaleFolderFS())
	noon := time.Date(2026, 12, 28, 12, 0, 0, 0, timeutil.JapanLocation())
	const behind = maxClockSkew + time.Second

	s := newResumedByOrganizer(t, noon)
	totalBefore := len(s.store.data.segments)
	s.doWithClockBehind(behind, "!out", s.app.Out)

	user := s.store.data.users[worktimeUserID]
	require.True(t, user.LastExited.Equal(noon.Add(-behind)), "退室 %v", user.LastExited)
	require.Equal(t, 30*60, user.TotalStudySec, "未来に始まった作業は加算しない")
	require.Len(t, s.store.data.segments, totalBefore)
	s.requireRecordedSegmentsHaveLength()

	require.NoError(t, s.store.UpdateUserLastExitedDate(nil, worktimeUserID, noon.Add(24*time.Hour)))
	s.do("!in", reenter(s.app))
	seat, _ := s.seat()
	require.True(t, seat.EnteredAt.Equal(noon), "入室 %v", seat.EnteredAt)
}

// 0時をまたいで時計がずれていても、注文の上限の判定と保存する日は、どの注文の方法でも Bot の時計の日にそろう。
// 席と区間の時刻は、記録済みの時刻に合わせたままにする。
func TestOrderDayFollowsBotClockAcrossMidnight(t *testing.T) {
	require.NoError(t, i18n.LoadLocaleFolderFS())
	recordedAt := time.Date(2026, 12, 29, 0, 0, 10, 0, timeutil.JapanLocation())
	const behind = 20 * time.Second
	botNow := recordedAt.Add(-behind)

	resumed := func(t *testing.T) *worktimeSimulation {
		t.Helper()
		return newResumedByOrganizer(t, recordedAt)
	}
	exited := func(t *testing.T) *worktimeSimulation {
		t.Helper()
		s := newWorktimeSimulation(t, recordedAt.Add(-time.Duration(120)*time.Minute-10*time.Second))
		s.do("!in", reenter(s.app))
		s.advance(recordedAt)
		s.do("毎分の整理", func(ctx context.Context) error { return s.app.OrganizeDB(ctx, false) })
		seat, _ := s.seat()
		require.Nil(t, seat)
		return s
	}
	order := func(app *WorkspaceApp, ctx context.Context) error {
		return app.Order(ctx, &utils.OrderOption{IntValue: 1})
	}
	withOrder := func(seatID int) *utils.InOption {
		return &utils.InOption{IsSeatIDSet: seatID != 0, SeatID: seatID, MinWorkOrderOption: &utils.MinWorkOrderOption{IsOrderSet: true, OrderNum: 1}}
	}
	paths := []struct {
		name    string
		prepare func(t *testing.T) *worktimeSimulation
		command func(app *WorkspaceApp, ctx context.Context) error
	}{
		{"!order", resumed, order},
		{"同じ席で !in order", resumed, func(app *WorkspaceApp, ctx context.Context) error { return app.In(ctx, withOrder(0)) }},
		{"席を移動する !in order", resumed, func(app *WorkspaceApp, ctx context.Context) error { return app.In(ctx, withOrder(2)) }},
		{"退室の直後の !in order", exited, func(app *WorkspaceApp, ctx context.Context) error { return app.In(ctx, withOrder(3)) }},
		{"作業名から時間を読んだ入室の order", exited, func(app *WorkspaceApp, ctx context.Context) error {
			return app.enterOrMoveSeat(ctx, withOrder(3), nil, &entrytime.Reading{Minutes: 35, WorkName: "漢検", Expression: "35分"})
		}},
	}
	for _, path := range paths {
		for _, alreadyOrdered := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/当日の上限に達している=%v", path.name, alreadyOrdered), func(t *testing.T) {
				s := path.prepare(t)
				s.app.Configs.Constants.MaxDailyOrderCount = 1
				s.app.SortedMenuItems = []repository.MenuDoc{{Code: "coffee", Name: "コーヒー"}}
				asGeneralUser := func(command func(app *WorkspaceApp, ctx context.Context) error) func(ctx context.Context) error {
					return func(ctx context.Context) error {
						s.app.SetProcessedUser(worktimeUserID, "利用者", "", false, false, false)
						return command(s.app, ctx)
					}
				}
				want := []time.Time{botNow}
				if alreadyOrdered {
					want = []time.Time{botNow.Add(-time.Hour)}
					s.store.data.orders = []repository.OrderHistoryDoc{{UserID: worktimeUserID, OrderedAt: want[0]}}
				}
				requireOrders := func() {
					t.Helper()
					var got []time.Time
					for _, order := range s.store.data.orders {
						got = append(got, order.OrderedAt)
					}
					require.Equal(t, want, got)
				}

				s.doWithClockBehind(behind, path.name, asGeneralUser(path.command))
				requireOrders()
				seat, _ := s.seat()
				require.True(t, seat.CurrentSegmentStartedAt.Equal(recordedAt), "区間の始まり %v", seat.CurrentSegmentStartedAt)

				// 翌日の1回は、前の日の注文に使われずに残っている。
				s.advance(recordedAt.Add(time.Minute))
				s.do("翌日の !order", asGeneralUser(order))
				want = append(want, s.now)
				requireOrders()
				s.do("翌日の2回目の !order", asGeneralUser(order))
				requireOrders()
				s.check()
			})
		}
	}
}

// 時計の進んだ側が記録した入退室があっても、最近の着席時間は、検索する期間の始まりから現在までの長さを超えない。
func TestRecentSittingTimeCountsOnlyUntilNow(t *testing.T) {
	require.NoError(t, i18n.LoadLocaleFolderFS())
	noon := time.Date(2026, 12, 28, 12, 0, 0, 0, timeutil.JapanLocation())
	stay := func(minutes int) *utils.InOption {
		return &utils.InOption{IsSeatIDSet: true, SeatID: 1, MinWorkOrderOption: &utils.MinWorkOrderOption{IsDurationMinSet: true, DurationMin: minutes}}
	}
	s := newWorktimeSimulation(t, noon.Add(-181*time.Minute))
	s.do("!in", func(ctx context.Context) error { return s.app.In(ctx, stay(181)) })
	s.advance(noon.Add(time.Minute))
	s.do("毎分の整理", func(ctx context.Context) error { return s.app.OrganizeDB(ctx, false) })
	seat, _ := s.seat()
	require.Nil(t, seat)

	recentAt := func(now time.Time) time.Duration {
		actual := s.now
		s.now = now
		defer func() { s.now = actual }()
		got, err := s.app.GetRecentUserSittingTimeForSeat(context.Background(), worktimeUserID, 1, false)
		require.NoError(t, err)
		return got
	}
	require.Equal(t, 180*time.Minute, recentAt(noon), "退室が現在より後")
	s.doWithClockBehind(time.Minute, "同じ席へ再入室", func(ctx context.Context) error { return s.app.In(ctx, stay(60)) })
	require.Equal(t, 180*time.Minute, recentAt(noon), "退室と再入室が現在より後")
	require.Equal(t, 180*time.Minute, recentAt(noon.Add(time.Minute)))
}

type recordingChatBot struct {
	youtubebot.LiveChatBot
	last string
}

func (b *recordingChatBot) PostMessage(_ context.Context, message string) error {
	b.last = message
	return nil
}

// 休憩中の !in の時間指定で、休憩の終わりを延長の上限より後にしている人が !more を送っても、休憩の終わりは早まらず、返信も実際の残り時間と合う。
func TestMoreKeepsBreakEndBeyondExtensionLimit(t *testing.T) {
	require.NoError(t, i18n.LoadLocaleFolderFS())
	in := func(minutes int) func(s *worktimeSimulation) {
		return func(s *worktimeSimulation) {
			s.do("!in", func(ctx context.Context) error {
				return s.app.In(ctx, &utils.InOption{MinWorkOrderOption: &utils.MinWorkOrderOption{IsDurationMinSet: true, DurationMin: minutes}})
			})
		}
	}
	for name, option := range map[string]*utils.MoreOption{
		"時間の指定あり": {IsDurationMinSet: true, DurationMin: 10},
		"時間の指定なし": {},
	} {
		t.Run(name, func(t *testing.T) {
			start := time.Date(2026, 12, 28, 12, 0, 0, 0, timeutil.JapanLocation())
			s := newWorktimeSimulation(t, start)
			chat := &recordingChatBot{}
			s.app.LiveChatBot = chat
			in(180)(s)
			s.advance(start.Add(10 * time.Minute))
			s.do("!break 30", func(ctx context.Context) error {
				return s.app.Break(ctx, &utils.BreakOption{IsDurationMinSet: true, DurationMin: 30})
			})
			in(150)(s) // 休憩の開始から150分。延長の上限は120分
			before, _ := s.seat()
			require.True(t, before.CurrentStateUntil.Equal(start.Add(160*time.Minute)), "休憩の終わり %v", before.CurrentStateUntil)

			s.do("!more", func(ctx context.Context) error { return s.app.More(ctx, option) })

			after, _ := s.seat()
			require.True(t, after.CurrentStateUntil.Equal(before.CurrentStateUntil), "休憩の終わり %v", after.CurrentStateUntil)
			require.True(t, after.Until.Equal(before.Until), "自動退室 %v", after.Until)
			require.Equal(t, "@利用者 さん、延長できる最大の時間に設定します☕休憩時間を0分延長しました。作業再開まで残り150分です☕現在10分入室中、自動退室まで残り170分です⏳", chat.last)
		})
	}
}

// 休憩中の席の移動で終わりに秒の端数ができても、!more は休憩の終わりと自動退室を、休憩の開始から上限の時刻より後にしない。
func TestMoreStopsAtBreakLimitAfterMoveWithSeconds(t *testing.T) {
	require.NoError(t, i18n.LoadLocaleFolderFS())
	start := time.Date(2026, 12, 28, 12, 0, 0, 0, timeutil.JapanLocation())
	s := newWorktimeSimulation(t, start)
	enter := func(seatID, minutes int) {
		s.do("!in", func(ctx context.Context) error {
			return s.app.In(ctx, &utils.InOption{IsSeatIDSet: true, SeatID: seatID, MinWorkOrderOption: &utils.MinWorkOrderOption{IsDurationMinSet: true, DurationMin: minutes}})
		})
	}
	enter(1, 60)
	s.advance(start.Add(10 * time.Minute))
	limit := s.now.Add(120 * time.Minute)
	s.do("!break 120", func(ctx context.Context) error {
		return s.app.Break(ctx, &utils.BreakOption{IsDurationMinSet: true, DurationMin: 120})
	})
	s.advance(s.now.Add(30 * time.Second))
	enter(2, 119)
	moved, _ := s.seat()
	require.Equal(t, 2, moved.SeatID)
	require.True(t, moved.CurrentStateUntil.Equal(limit.Add(-30*time.Second)), "休憩の終わり %v", moved.CurrentStateUntil)
	require.True(t, moved.Until.Equal(limit.Add(-30*time.Second)), "自動退室 %v", moved.Until)

	s.do("!more 1", func(ctx context.Context) error {
		return s.app.More(ctx, &utils.MoreOption{IsDurationMinSet: true, DurationMin: 1})
	})

	extended, _ := s.seat()
	require.True(t, extended.CurrentStateUntil.Equal(limit), "休憩の終わり %v", extended.CurrentStateUntil)
	require.True(t, extended.Until.Equal(limit), "自動退室 %v", extended.Until)
}

// 分単位の休憩の !more は、指定した分数か、上限までの分数を延長して返信する。
func TestMoreRepliesExtendedBreakMinutes(t *testing.T) {
	require.NoError(t, i18n.LoadLocaleFolderFS())
	for name, tt := range map[string]struct {
		option *utils.MoreOption
		want   string
	}{
		"上限より前":  {&utils.MoreOption{IsDurationMinSet: true, DurationMin: 10}, "@利用者 さん、休憩時間を10分延長しました。作業再開まで残り40分です☕現在10分入室中、自動退室まで残り170分です⏳"},
		"上限ちょうど": {&utils.MoreOption{IsDurationMinSet: true, DurationMin: 90}, "@利用者 さん、休憩時間を90分延長しました。作業再開まで残り120分です☕現在10分入室中、自動退室まで残り170分です⏳"},
		"上限を超える": {&utils.MoreOption{IsDurationMinSet: true, DurationMin: 91}, "@利用者 さん、延長できる最大の時間に設定します☕休憩時間を90分延長しました。作業再開まで残り120分です☕現在10分入室中、自動退室まで残り170分です⏳"},
		"指定なし":   {&utils.MoreOption{}, "@利用者 さん、延長できる最大の時間に設定します☕休憩時間を90分延長しました。作業再開まで残り120分です☕現在10分入室中、自動退室まで残り170分です⏳"},
	} {
		t.Run(name, func(t *testing.T) {
			s := newWorktimeSimulation(t, time.Date(2026, 12, 28, 12, 0, 0, 0, timeutil.JapanLocation()))
			chat := &recordingChatBot{}
			s.app.LiveChatBot = chat
			s.do("!in", func(ctx context.Context) error {
				return s.app.In(ctx, &utils.InOption{MinWorkOrderOption: &utils.MinWorkOrderOption{IsDurationMinSet: true, DurationMin: 180}})
			})
			s.advance(s.now.Add(10 * time.Minute))
			s.do("!break 30", func(ctx context.Context) error {
				return s.app.Break(ctx, &utils.BreakOption{IsDurationMinSet: true, DurationMin: 30})
			})
			s.do("!more", func(ctx context.Context) error { return s.app.More(ctx, tt.option) })
			require.Equal(t, tt.want, chat.last)
		})
	}
}
