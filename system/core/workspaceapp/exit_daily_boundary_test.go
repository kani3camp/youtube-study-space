package workspaceapp

import (
	"context"
	"testing"
	"time"

	"cloud.google.com/go/firestore"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	mock_moderatorbot "app.modules/core/moderatorbot/mocks"
	"app.modules/core/repository"
	mock_repository "app.modules/core/repository/mocks"
	"app.modules/core/timeutil"
)

// 0時の直前1秒以内に始まった作業・休憩でも、退室時に前日の累計を当日分へ加えない。
func TestExitRoomAtDailyWorkAtMidnightBoundary(t *testing.T) {
	midnight := time.Date(2026, 2, 2, 0, 0, 0, 0, timeutil.JapanLocation())
	exitDate := midnight.Add(time.Hour + 200*time.Millisecond)
	const previousWorkSec = 3600

	for _, tt := range []struct {
		name         string
		state        repository.SeatState
		startedAt    time.Time
		dailyWorkSec int
		wantTotalSec int
		wantDailySec int
	}{
		{name: "0時の直前に始めた作業中に退室", state: repository.WorkState, startedAt: midnight.Add(-100 * time.Millisecond), dailyWorkSec: previousWorkSec, wantTotalSec: 7200, wantDailySec: 3600},
		{name: "0時の直前に始めた休憩中に退室", state: repository.BreakState, startedAt: midnight.Add(-100 * time.Millisecond), dailyWorkSec: previousWorkSec, wantTotalSec: 3600, wantDailySec: 0},
		{name: "0時ちょうどに始めた作業中に退室", state: repository.WorkState, startedAt: midnight, dailyWorkSec: 0, wantTotalSec: 7200, wantDailySec: 3600},
		{name: "0時ちょうどに始めた休憩中に退室", state: repository.BreakState, startedAt: midnight, dailyWorkSec: 0, wantTotalSec: 3600, wantDailySec: 0},
	} {
		t.Run(tt.name, func(t *testing.T) {
			ctrl := gomock.NewController(t)
			mockDB := mock_repository.NewMockRepository(ctrl)
			mockDB.EXPECT().DeleteSeat(gomock.Any(), gomock.Any(), 1, false).Return(nil)
			mockDB.EXPECT().CreateUserActivityDoc(gomock.Any(), gomock.Any(), gomock.Any()).Return(nil)
			mockDB.EXPECT().CreateWorkSegmentDoc(gomock.Any(), gomock.Any(), gomock.Any()).Return(nil)
			mockDB.EXPECT().UpdateUserLastExitedDate(gomock.Any(), "synthetic-user", exitDate).Return(nil)
			mockDB.EXPECT().UpdateUserTotalTime(gomock.Any(), "synthetic-user", tt.wantTotalSec, tt.wantDailySec).Return(nil)

			// 期待値を置かないので、検算の通知が出ると失敗する。
			ownerBot := mock_moderatorbot.NewMockMessageBot(ctrl)
			app := WorkspaceApp{Repository: mockDB, alertOwnerBot: ownerBot}
			seat := repository.SeatDoc{
				SeatID: 1, UserID: "synthetic-user", State: tt.state,
				CurrentStateStartedAt: tt.startedAt, CurrentSegmentStartedAt: tt.startedAt,
				CumulativeWorkSec: previousWorkSec, DailyCumulativeWorkSec: tt.dailyWorkSec,
			}
			segments := []repository.WorkSegmentDoc{{
				SegmentType: repository.WorkState,
				StartedAt:   tt.startedAt.Add(-previousWorkSec * time.Second),
				EndedAt:     tt.startedAt,
				DurationSec: previousWorkSec,
			}}

			workedSec, err := app.exitRoomAt(context.Background(), &firestore.Transaction{}, false, seat, &repository.UserDoc{}, segments, exitDate)

			require.NoError(t, err)
			assert.Equal(t, tt.wantTotalSec, workedSec)
		})
	}
}

// 検算は、区間ごとの切り捨てで説明できるずれ（10秒か、作業の区間の数の大きい方）を超えたときだけ知らせる。
// 当日の検算では、前の日に終わった区間を数えない。
func TestExitRoomAtNotifiesOnlyWorkTimeDiffBeyondTruncation(t *testing.T) {
	const total, daily = "onlyWorkSegmentSec", "onlyDailyWorkSec"
	startedAt := time.Date(2026, 2, 2, 12, 0, 0, 0, timeutil.JapanLocation())
	for _, tt := range []struct {
		name              string
		segments          int // 今日の作業の区間の数（退室で終わる区間を含む）
		yesterdaySegments int
		diffSec           int // 席の累計と、区間の合計の差
		want              []string
	}{
		{name: "区間が少なければ10秒まで許す", segments: 1, diffSec: 10},
		{name: "区間が少なければ11秒で知らせる", segments: 1, diffSec: 11, want: []string{total, daily}},
		{name: "席の累計が少ない側のずれも11秒で知らせる", segments: 1, diffSec: -11, want: []string{total, daily}},
		{name: "区間が10なら10秒まで許す", segments: 10, diffSec: 10},
		{name: "区間が10なら11秒で知らせる", segments: 10, diffSec: 11, want: []string{total, daily}},
		{name: "区間が多ければ区間の数の秒数まで許す", segments: 40, diffSec: 40},
		{name: "区間が多くても区間の数を超えれば知らせる", segments: 40, diffSec: 41, want: []string{total, daily}},
		{name: "当日の検算では前の日の区間を数えない", segments: 1, yesterdaySegments: 40, diffSec: 11, want: []string{daily}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			mockDB := mock_repository.NewMockRepository(gomock.NewController(t))
			mockDB.EXPECT().DeleteSeat(gomock.Any(), gomock.Any(), 1, false).Return(nil)
			mockDB.EXPECT().CreateUserActivityDoc(gomock.Any(), gomock.Any(), gomock.Any()).Return(nil)
			mockDB.EXPECT().CreateWorkSegmentDoc(gomock.Any(), gomock.Any(), gomock.Any()).Return(nil)
			mockDB.EXPECT().UpdateUserLastExitedDate(gomock.Any(), gomock.Any(), gomock.Any()).Return(nil)
			mockDB.EXPECT().UpdateUserTotalTime(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return(nil)
			owner := &spyMessageBot{}
			app := WorkspaceApp{Repository: mockDB, alertOwnerBot: owner}

			const segmentLen = time.Minute
			workSegment := func(start time.Time) repository.WorkSegmentDoc {
				return repository.WorkSegmentDoc{SegmentType: repository.WorkState, StartedAt: start, EndedAt: start.Add(segmentLen), DurationSec: 60}
			}
			var previous []repository.WorkSegmentDoc
			for i := range tt.yesterdaySegments {
				previous = append(previous, workSegment(startedAt.AddDate(0, 0, -1).Add(time.Duration(i)*segmentLen)))
			}
			for i := range tt.segments - 1 {
				previous = append(previous, workSegment(startedAt.Add(time.Duration(i)*segmentLen)))
			}
			seat := repository.SeatDoc{
				SeatID: 1, UserID: "synthetic-user", State: repository.WorkState,
				CurrentStateStartedAt:   startedAt,
				CurrentSegmentStartedAt: startedAt.Add(time.Duration(tt.segments-1) * segmentLen),
				CumulativeWorkSec:       tt.yesterdaySegments*60 + tt.diffSec,
				DailyCumulativeWorkSec:  tt.diffSec,
			}

			_, err := app.exitRoomAt(context.Background(), &firestore.Transaction{}, false, seat, &repository.UserDoc{}, previous, startedAt.Add(time.Duration(tt.segments)*segmentLen))

			require.NoError(t, err)
			require.Len(t, owner.messages, len(tt.want), "%v", owner.messages)
			for i, want := range tt.want {
				assert.Contains(t, owner.messages[i], want)
			}
		})
	}
}

// 許す差に数えるのは、長さのある作業の区間だけ。当日の検算では、当日と重なる区間だけを数える。
// 1秒未満でも長さがあれば切り捨てが起こるので数える。
func TestExitRoomAtCountsOnlySegmentsThatCanBeTruncated(t *testing.T) {
	const total, daily = "onlyWorkSegmentSec", "onlyDailyWorkSec"
	midnight := time.Date(2026, 2, 2, 0, 0, 0, 0, timeutil.JapanLocation())
	const minuteSegments = 9 // 0時から1分ずつ続く、今日の作業の区間の数
	for _, tt := range []struct {
		name        string
		yesterday   time.Duration // 0時ちょうどに終わる、前の日の区間の長さ
		zeroLength  int           // 長さのない作業の区間の数
		lastSegment time.Duration // 退室で終わる区間の長さ
		subSecond   int           // 0.5秒の区間の数
		want        []string      // 差が11秒のときの知らせ
	}{
		{name: "0時ちょうどに終わる前の日の区間は、当日には数えない", yesterday: time.Minute, lastSegment: time.Minute, want: []string{daily}},
		{name: "長さのない退室の区間は数えない", subSecond: 1, lastSegment: 0, want: []string{total, daily}},
		{name: "長さのない記録済みの区間は数えない", zeroLength: 5, lastSegment: time.Minute, want: []string{total, daily}},
		{name: "1秒未満の区間は数える", subSecond: 1, lastSegment: 500 * time.Millisecond},
	} {
		t.Run(tt.name, func(t *testing.T) {
			mockDB := mock_repository.NewMockRepository(gomock.NewController(t))
			mockDB.EXPECT().DeleteSeat(gomock.Any(), gomock.Any(), 1, false).Return(nil)
			mockDB.EXPECT().CreateUserActivityDoc(gomock.Any(), gomock.Any(), gomock.Any()).Return(nil)
			mockDB.EXPECT().CreateWorkSegmentDoc(gomock.Any(), gomock.Any(), gomock.Any()).Return(nil).AnyTimes()
			mockDB.EXPECT().UpdateUserLastExitedDate(gomock.Any(), gomock.Any(), gomock.Any()).Return(nil)
			mockDB.EXPECT().UpdateUserTotalTime(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return(nil)
			owner := &spyMessageBot{}
			app := WorkspaceApp{Repository: mockDB, alertOwnerBot: owner}

			var previous []repository.WorkSegmentDoc
			add := func(start time.Time, length time.Duration) time.Time {
				end := start.Add(length)
				previous = append(previous, repository.WorkSegmentDoc{SegmentType: repository.WorkState, StartedAt: start, EndedAt: end, DurationSec: int(length.Seconds())})
				return end
			}
			if tt.yesterday > 0 {
				add(midnight.Add(-tt.yesterday), tt.yesterday)
			}
			at := midnight
			for range minuteSegments {
				at = add(at, time.Minute)
			}
			for range tt.zeroLength {
				at = add(at, 0)
			}
			for range tt.subSecond {
				at = add(at, 500*time.Millisecond)
			}
			// 今の作業は、退室で終わる区間と同時に始まったものとし、それより前は席の累計に入れる。
			recordedToday := minuteSegments * 60
			seat := repository.SeatDoc{
				SeatID: 1, UserID: "synthetic-user", State: repository.WorkState,
				CurrentStateStartedAt: at, CurrentSegmentStartedAt: at,
				CumulativeWorkSec:      int(tt.yesterday.Seconds()) + recordedToday + 11,
				DailyCumulativeWorkSec: recordedToday + 11,
			}

			_, err := app.exitRoomAt(context.Background(), &firestore.Transaction{}, false, seat, &repository.UserDoc{}, previous, at.Add(tt.lastSegment))

			require.NoError(t, err)
			require.Len(t, owner.messages, len(tt.want), "%v", owner.messages)
			for i, want := range tt.want {
				assert.Contains(t, owner.messages[i], want)
			}
		})
	}
}
