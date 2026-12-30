//go:build integration

package repository_test

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"cloud.google.com/go/firestore"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"app.modules/core/repository"
	"app.modules/core/timeutil"
	"app.modules/internal/integrationtest"
)

func newTestRepository(t *testing.T) *repository.FirestoreControllerImplements {
	t.Helper()
	return integrationtest.NewFirestoreController(t)
}

func runTransaction(t *testing.T, controller *repository.FirestoreControllerImplements, fn func(context.Context, *firestore.Transaction) error) {
	t.Helper()
	err := controller.FirestoreClient().RunTransaction(context.Background(), fn)
	require.NoError(t, err)
}

func newSeatDoc(seatID int, userID string, sessionID string) repository.SeatDoc {
	jst := timeutil.JapanLocation()
	return repository.SeatDoc{
		SeatID:          seatID,
		UserID:          userID,
		SessionID:       sessionID,
		UserDisplayName: "テストユーザー",
		WorkName:        "初期作業",
		EnteredAt:       time.Date(2026, 8, 2, 9, 0, 0, 0, jst),
		Until:           time.Date(2026, 8, 2, 18, 0, 0, 0, jst),
		Appearance: repository.SeatAppearance{
			SchemaVersion: 2,
			TopBarColor:   "#112233",
			Rank:          4,
			RankVisible:   true,
			NumStars:      4,
		},
		MenuCode:                "menu-initial",
		State:                   repository.WorkState,
		CurrentStateStartedAt:   time.Date(2026, 8, 2, 9, 0, 0, 0, jst),
		CurrentStateUntil:       time.Date(2026, 8, 2, 18, 0, 0, 0, jst),
		CurrentSegmentStartedAt: time.Date(2026, 8, 2, 9, 0, 0, 0, jst),
		CumulativeWorkSec:       3600,
		DailyCumulativeWorkSec:  1800,
		UserProfileImageURL:     "https://example.com/profile.png",
	}
}

// UpdateDesiredSeats は希望席数の2項目だけを更新し、config/constants の他の項目は変えない。
func TestFirestoreRepository_UpdateDesiredSeatsWritesBothFieldsOnly(t *testing.T) {
	integrationtest.RequireFirestoreEmulator(t)
	integrationtest.ResetFirestore(t)
	controller := newTestRepository(t)
	ctx := context.Background()
	_, err := controller.FirestoreClient().Collection(repository.CONFIG).Doc(repository.SystemConstantsConfigDocName).Set(ctx, repository.ConstantsConfigDoc{
		MaxSeats:              20,
		MemberMaxSeats:        8,
		DesiredMaxSeats:       20,
		DesiredMemberMaxSeats: 8,
		MaxWorkTimeMin:        300,
	})
	require.NoError(t, err)

	require.NoError(t, controller.UpdateDesiredSeats(ctx, nil, 25, 12))

	got, err := controller.ReadSystemConstantsConfig(ctx, nil)
	require.NoError(t, err)
	assert.Equal(t, 25, got.DesiredMaxSeats)
	assert.Equal(t, 12, got.DesiredMemberMaxSeats)
	assert.Equal(t, 20, got.MaxSeats)
	assert.Equal(t, 8, got.MemberMaxSeats)
	assert.Equal(t, 300, got.MaxWorkTimeMin)
}

// 配信監視の記録は、保存前はゼロ値として読め、保存した値と、異常がなくなったあとのゼロ値をそのまま読み戻せる。
// 置き換えは、読んだときの記録のままのときだけ行う（日本時間の時刻で比べても、読み戻した UTC の時刻と一致する）。
func TestFirestoreRepository_LiveStreamWatchStateRoundTrip(t *testing.T) {
	integrationtest.RequireFirestoreEmulator(t)
	integrationtest.ResetFirestore(t)
	controller := newTestRepository(t)
	ctx := context.Background()

	got, err := controller.ReadLiveStreamWatchState(ctx)
	require.NoError(t, err)
	assert.Equal(t, repository.LiveStreamWatchStateDoc{}, got)

	found := time.Date(2026, 8, 2, 18, 0, 0, 123456000, time.FixedZone("JST", 9*60*60))
	state := repository.LiveStreamWatchStateDoc{
		Problem: repository.LiveStreamWatchNotice{
			Since: found, LastNotifiedAt: found.Add(5 * time.Minute), NotifiedKind: "no_broadcast", Count: 1,
		},
		CheckFailure:     repository.LiveStreamWatchNotice{Since: found.Add(time.Hour)},
		BotStopped:       repository.LiveStreamWatchNotice{Since: found.Add(2 * time.Minute)},
		NoBroadcastSince: found,
		SavedAt:          found.Add(time.Hour),
	}
	require.NoError(t, controller.ReplaceLiveStreamWatchState(ctx, repository.LiveStreamWatchStateDoc{}, state))
	got, err = controller.ReadLiveStreamWatchState(ctx)
	require.NoError(t, err)
	assert.True(t, state.Equal(got))

	// 読んだ後に書き換えられた記録は、置き換えない。
	stale := repository.LiveStreamWatchStateDoc{}
	err = controller.ReplaceLiveStreamWatchState(ctx, stale, repository.LiveStreamWatchStateDoc{SavedAt: found})
	require.ErrorIs(t, err, repository.ErrLiveStreamWatchStateChanged)
	got, err = controller.ReadLiveStreamWatchState(ctx)
	require.NoError(t, err)
	assert.True(t, state.Equal(got))

	require.NoError(t, controller.ReplaceLiveStreamWatchState(ctx, got, repository.LiveStreamWatchStateDoc{}))
	got, err = controller.ReadLiveStreamWatchState(ctx)
	require.NoError(t, err)
	assert.True(t, got.Problem.Since.IsZero())
	assert.True(t, got.CheckFailure.Since.IsZero())
	assert.True(t, got.SavedAt.IsZero())
	assert.Zero(t, got.Problem.Count)
	assert.True(t, repository.LiveStreamWatchStateDoc{}.Equal(got), "ゼロ値の記録も、読み戻した値と一致する")
}

// 席数の設定と、一般席・メンバー席それぞれの使用中の件数を読む。空席率は単精度に丸めない。
func TestFirestoreRepository_ReadSeatControlSnapshot(t *testing.T) {
	integrationtest.ResetFirestore(t)
	controller := newTestRepository(t)
	ctx := context.Background()
	ref := controller.FirestoreClient().Collection(repository.CONFIG).Doc(repository.SystemConstantsConfigDocName)
	_, err := ref.Set(ctx, map[string]any{
		"max-seats":                  20,
		"member-max-seats":           8,
		"desired-max-seats":          25,
		"desired-member-max-seats":   12,
		"min-vacancy-rate":           0.2,
		"youtube-membership-enabled": true,
		"fixed-max-seats-enabled":    false,
	})
	require.NoError(t, err)
	runTransaction(t, controller, func(_ context.Context, tx *firestore.Transaction) error {
		for i := 1; i <= 3; i++ {
			if err := controller.CreateSeat(tx, newSeatDoc(i, fmt.Sprintf("general-%d", i), fmt.Sprintf("general-session-%d", i)), false); err != nil {
				return err
			}
		}
		return controller.CreateSeat(tx, newSeatDoc(1, "member-1", "member-session-1"), true)
	})

	got, err := controller.ReadSeatControlSnapshot(ctx)

	require.NoError(t, err)
	assert.Equal(t, repository.SeatControlSnapshot{
		SeatControlSettings: repository.SeatControlSettings{
			MaxSeats:                 20,
			MemberMaxSeats:           8,
			DesiredMaxSeats:          25,
			DesiredMemberMaxSeats:    12,
			MinVacancyRate:           0.2,
			YoutubeMembershipEnabled: true,
			FixedMaxSeatsEnabled:     false,
		},
		NumGeneralSeats: 3,
		NumMemberSeats:  1,
	}, got)

	// 空席率は整数で保存されていても読める。
	_, err = ref.Update(ctx, []firestore.Update{{Path: "min-vacancy-rate", Value: 0}})
	require.NoError(t, err)
	got, err = controller.ReadSeatControlSnapshot(ctx)
	require.NoError(t, err)
	assert.Zero(t, got.MinVacancyRate)

	_, err = ref.Update(ctx, []firestore.Update{{Path: "min-vacancy-rate", Value: firestore.Delete}})
	require.NoError(t, err)
	_, err = controller.ReadSeatControlSnapshot(ctx)
	require.ErrorIs(t, err, repository.ErrInvalidSeatControlConstants, "モニターが席数を計算しない設定では、値を返さない")

	_, err = ref.Update(ctx, []firestore.Update{{Path: "min-vacancy-rate", Value: "0.2"}})
	require.NoError(t, err)
	_, err = controller.ReadSeatControlSnapshot(ctx)
	require.ErrorIs(t, err, repository.ErrInvalidSeatControlConstants)

	_, err = ref.Delete(ctx)
	require.NoError(t, err)
	_, err = controller.ReadSeatControlSnapshot(ctx)
	require.Equal(t, codes.NotFound, status.Code(err))
	require.NotErrorIs(t, err, repository.ErrInvalidSeatControlConstants, "文書を読めない失敗とは区別する")
}

func TestFirestoreRepository_SeatCreateAndRead(t *testing.T) {
	integrationtest.ResetFirestore(t)
	controller := newTestRepository(t)
	want := newSeatDoc(3, "seat-create-user", "session-create")

	runTransaction(t, controller, func(_ context.Context, tx *firestore.Transaction) error {
		return controller.CreateSeat(tx, want, false)
	})

	got, err := controller.ReadSeat(context.Background(), nil, want.SeatID, false)
	require.NoError(t, err)
	assert.Equal(t, want.SeatID, got.SeatID)
	assert.Equal(t, want.UserID, got.UserID)
	assert.Equal(t, want.SessionID, got.SessionID)
	assert.Equal(t, want.UserDisplayName, got.UserDisplayName)
	assert.Equal(t, want.WorkName, got.WorkName)
	assert.Equal(t, want.Appearance, got.Appearance)
	assert.Equal(t, want.MenuCode, got.MenuCode)
	assert.Equal(t, want.State, got.State)
	assert.Equal(t, want.CumulativeWorkSec, got.CumulativeWorkSec)
	assert.Equal(t, want.DailyCumulativeWorkSec, got.DailyCumulativeWorkSec)
	assert.Equal(t, want.UserProfileImageURL, got.UserProfileImageURL)
	assert.Equal(t, want.EnteredAt.UTC(), got.EnteredAt)
	assert.Equal(t, want.Until.UTC(), got.Until)
	assert.Equal(t, want.CurrentStateStartedAt.UTC(), got.CurrentStateStartedAt)
	assert.Equal(t, want.CurrentStateUntil.UTC(), got.CurrentStateUntil)
	assert.Equal(t, want.CurrentSegmentStartedAt.UTC(), got.CurrentSegmentStartedAt)
}

func TestFirestoreRepository_SeatAppearanceV2CanonicalWrite(t *testing.T) {
	integrationtest.ResetFirestore(t)
	controller := newTestRepository(t)
	want := newSeatDoc(4, "seat-v2-user", "session-v2")
	want.Appearance = repository.SeatAppearance{
		SchemaVersion: 2,
		TopBarColor:   "#ABCDEF",
		Rank:          7,
		RankVisible:   true,
		NumStars:      3,
	}

	runTransaction(t, controller, func(_ context.Context, tx *firestore.Transaction) error {
		return controller.CreateSeat(tx, want, false)
	})

	got, err := controller.ReadSeat(context.Background(), nil, want.SeatID, false)
	require.NoError(t, err)
	assert.Equal(t, want.Appearance, got.Appearance)

	doc, err := controller.FirestoreClient().Collection(repository.SEATS).
		Doc("4").Get(context.Background())
	require.NoError(t, err)
	rawAppearance, ok := doc.Data()["appearance"].(map[string]interface{})
	require.True(t, ok)
	assert.Equal(t, int64(2), rawAppearance["schema-version"])
	assert.Equal(t, "#ABCDEF", rawAppearance["top-bar-color"])
	assert.Equal(t, int64(7), rawAppearance["rank"])
	assert.Equal(t, true, rawAppearance["rank-visible"])
	assert.Equal(t, int64(3), rawAppearance["num-stars"])
	assert.NotContains(t, rawAppearance, "color-code1")
	assert.NotContains(t, rawAppearance, "color-code2")
	assert.NotContains(t, rawAppearance, "color-gradient-enabled")
}

func TestFirestoreRepository_SeatCollectionsAreSeparated(t *testing.T) {
	integrationtest.ResetFirestore(t)
	controller := newTestRepository(t)
	generalSeat := newSeatDoc(5, "general-user", "general-session")
	memberSeat := newSeatDoc(5, "member-user", "member-session")
	memberSeat.WorkName = "メンバー作業"
	memberSeat.Appearance.TopBarColor = "#abcdef"

	runTransaction(t, controller, func(_ context.Context, tx *firestore.Transaction) error {
		if err := controller.CreateSeat(tx, generalSeat, false); err != nil {
			return err
		}
		return controller.CreateSeat(tx, memberSeat, true)
	})

	gotGeneral, err := controller.ReadSeat(context.Background(), nil, generalSeat.SeatID, false)
	require.NoError(t, err)
	gotMember, err := controller.ReadSeat(context.Background(), nil, memberSeat.SeatID, true)
	require.NoError(t, err)

	assert.Equal(t, generalSeat.UserID, gotGeneral.UserID)
	assert.Equal(t, generalSeat.SessionID, gotGeneral.SessionID)
	assert.Equal(t, generalSeat.WorkName, gotGeneral.WorkName)
	assert.Equal(t, generalSeat.Appearance, gotGeneral.Appearance)
	assert.Equal(t, memberSeat.UserID, gotMember.UserID)
	assert.Equal(t, memberSeat.SessionID, gotMember.SessionID)
	assert.Equal(t, memberSeat.WorkName, gotMember.WorkName)
	assert.Equal(t, memberSeat.Appearance, gotMember.Appearance)
	assert.NotEqual(t, gotGeneral.UserID, gotMember.UserID)
	assert.NotEqual(t, gotGeneral.SessionID, gotMember.SessionID)
}

func TestFirestoreRepository_UpdateSeatRemovesLegacyFields(t *testing.T) {
	integrationtest.ResetFirestore(t)
	controller := newTestRepository(t)
	original := newSeatDoc(7, "seat-update-user", "session-update")
	ctx := context.Background()

	runTransaction(t, controller, func(_ context.Context, tx *firestore.Transaction) error {
		return controller.CreateSeat(tx, original, false)
	})

	_, err := controller.FirestoreClient().Collection(repository.SEATS).Doc("7").Update(ctx, []firestore.Update{
		{Path: "appearance.color-code1", Value: "#111111"},
		{Path: "appearance.color-code2", Value: "#222222"},
		{Path: "appearance.color-gradient-enabled", Value: true},
		{Path: "break-work-name", Value: "旧休憩内容"},
	})
	require.NoError(t, err)

	updated := original
	updated.WorkName = "更新後の作業"
	updated.State = repository.BreakState
	updated.CurrentStateStartedAt = time.Date(2026, 8, 2, 12, 0, 0, 0, time.UTC)
	updated.CurrentStateUntil = time.Date(2026, 8, 2, 12, 30, 0, 0, time.UTC)
	updated.CurrentSegmentStartedAt = time.Date(2026, 8, 2, 12, 0, 0, 0, time.UTC)
	updated.CumulativeWorkSec = 7200
	updated.DailyCumulativeWorkSec = 5400
	updated.MenuCode = "menu-updated"

	runTransaction(t, controller, func(ctx context.Context, tx *firestore.Transaction) error {
		return controller.UpdateSeat(ctx, tx, updated, false)
	})

	got, err := controller.ReadSeat(ctx, nil, updated.SeatID, false)
	require.NoError(t, err)
	assert.Equal(t, updated.WorkName, got.WorkName)
	assert.Equal(t, updated.State, got.State)
	assert.Equal(t, updated.CurrentStateStartedAt, got.CurrentStateStartedAt)
	assert.Equal(t, updated.CurrentStateUntil, got.CurrentStateUntil)
	assert.Equal(t, updated.CurrentSegmentStartedAt, got.CurrentSegmentStartedAt)
	assert.Equal(t, updated.CumulativeWorkSec, got.CumulativeWorkSec)
	assert.Equal(t, updated.DailyCumulativeWorkSec, got.DailyCumulativeWorkSec)
	assert.Equal(t, updated.MenuCode, got.MenuCode)
	assert.Equal(t, original.SeatID, got.SeatID)
	assert.Equal(t, original.UserID, got.UserID)
	assert.Equal(t, original.SessionID, got.SessionID)
	assert.Equal(t, original.UserDisplayName, got.UserDisplayName)
	assert.Equal(t, original.EnteredAt.UTC(), got.EnteredAt)
	assert.Equal(t, original.Until.UTC(), got.Until)
	assert.Equal(t, original.Appearance, got.Appearance)
	assert.Equal(t, 2, got.Appearance.SchemaVersion)
	assert.Equal(t, original.UserProfileImageURL, got.UserProfileImageURL)

	doc, err := controller.FirestoreClient().Collection(repository.SEATS).Doc("7").Get(ctx)
	require.NoError(t, err)
	rawData := doc.Data()
	assert.NotContains(t, rawData, "break-work-name")
	rawAppearance, ok := rawData["appearance"].(map[string]interface{})
	require.True(t, ok)
	assert.NotContains(t, rawAppearance, "color-code1")
	assert.NotContains(t, rawAppearance, "color-code2")
	assert.NotContains(t, rawAppearance, "color-gradient-enabled")
}

func TestFirestoreRepository_DeleteSeat(t *testing.T) {
	integrationtest.ResetFirestore(t)
	controller := newTestRepository(t)
	seat := newSeatDoc(9, "seat-delete-user", "session-delete")

	runTransaction(t, controller, func(_ context.Context, tx *firestore.Transaction) error {
		return controller.CreateSeat(tx, seat, false)
	})

	require.NoError(t, controller.DeleteSeat(context.Background(), nil, seat.SeatID, false))
	_, err := controller.ReadSeat(context.Background(), nil, seat.SeatID, false)
	require.Error(t, err)
	assert.Equal(t, codes.NotFound, status.Code(err))

	// Firestore delete is idempotent in the current repository implementation.
	assert.NoError(t, controller.DeleteSeat(context.Background(), nil, seat.SeatID, false))
}

func TestFirestoreRepository_UserCreateAndRead(t *testing.T) {
	integrationtest.ResetFirestore(t)
	controller := newTestRepository(t)
	jst := timeutil.JapanLocation()
	userID := "user-create"
	want := repository.UserDoc{
		DailyTotalStudySec:          7200,
		TotalStudySec:               86400,
		RegistrationDate:            time.Date(2026, 7, 1, 9, 0, 0, 0, jst),
		LastEntered:                 time.Date(2026, 8, 2, 8, 30, 0, 0, jst),
		LastExited:                  time.Date(2026, 8, 1, 18, 0, 0, 0, jst),
		RankVisible:                 true,
		DefaultStudyMin:             50,
		RankPoint:                   123,
		LastRPProcessed:             time.Date(2026, 8, 1, 0, 0, 0, 0, jst),
		LastPenaltyImposedDays:      2,
		IsContinuousActive:          true,
		CurrentActivityStateStarted: time.Date(2026, 7, 25, 0, 0, 0, 0, jst),
		FavoriteColor:               "#123456",
	}

	require.NoError(t, controller.CreateUser(context.Background(), nil, userID, want))
	got, err := controller.ReadUser(context.Background(), nil, userID)
	require.NoError(t, err)

	assert.Equal(t, want.DailyTotalStudySec, got.DailyTotalStudySec)
	assert.Equal(t, want.TotalStudySec, got.TotalStudySec)
	assert.Equal(t, want.RankVisible, got.RankVisible)
	assert.Equal(t, want.DefaultStudyMin, got.DefaultStudyMin)
	assert.Equal(t, want.RankPoint, got.RankPoint)
	assert.Equal(t, want.LastPenaltyImposedDays, got.LastPenaltyImposedDays)
	assert.Equal(t, want.IsContinuousActive, got.IsContinuousActive)
	assert.Equal(t, want.FavoriteColor, got.FavoriteColor)
	assert.Equal(t, want.RegistrationDate.UTC(), got.RegistrationDate)
	assert.Equal(t, want.LastEntered.UTC(), got.LastEntered)
	assert.Equal(t, want.LastExited.UTC(), got.LastExited)
	assert.Equal(t, want.LastRPProcessed.UTC(), got.LastRPProcessed)
	assert.Equal(t, want.CurrentActivityStateStarted.UTC(), got.CurrentActivityStateStarted)
}

func TestFirestoreRepository_UserUpdates(t *testing.T) {
	integrationtest.ResetFirestore(t)
	controller := newTestRepository(t)
	userID := "user-update"
	original := repository.UserDoc{
		DailyTotalStudySec:          100,
		TotalStudySec:               1000,
		RegistrationDate:            time.Date(2026, 7, 1, 0, 0, 0, 0, time.UTC),
		LastEntered:                 time.Date(2026, 8, 1, 0, 0, 0, 0, time.UTC),
		LastExited:                  time.Date(2026, 7, 31, 0, 0, 0, 0, time.UTC),
		RankVisible:                 false,
		DefaultStudyMin:             25,
		RankPoint:                   10,
		LastRPProcessed:             time.Date(2026, 8, 1, 0, 0, 0, 0, time.UTC),
		LastPenaltyImposedDays:      1,
		IsContinuousActive:          true,
		CurrentActivityStateStarted: time.Date(2026, 7, 20, 0, 0, 0, 0, time.UTC),
		FavoriteColor:               "#abcdef",
	}
	require.NoError(t, controller.CreateUser(context.Background(), nil, userID, original))

	updatedEntered := time.Date(2026, 8, 2, 9, 0, 0, 0, time.UTC)
	updatedExited := time.Date(2026, 8, 1, 18, 0, 0, 0, time.UTC)
	runTransaction(t, controller, func(_ context.Context, tx *firestore.Transaction) error {
		if err := controller.UpdateUserTotalTime(tx, userID, 7200, 3600); err != nil {
			return err
		}
		if err := controller.UpdateUserLastEnteredDate(tx, userID, updatedEntered); err != nil {
			return err
		}
		if err := controller.UpdateUserLastExitedDate(tx, userID, updatedExited); err != nil {
			return err
		}
		return controller.UpdateUserDefaultStudyMin(tx, userID, 45)
	})

	got, err := controller.ReadUser(context.Background(), nil, userID)
	require.NoError(t, err)
	assert.Equal(t, 7200, got.TotalStudySec)
	assert.Equal(t, 3600, got.DailyTotalStudySec)
	assert.Equal(t, updatedEntered, got.LastEntered)
	assert.Equal(t, updatedExited, got.LastExited)
	assert.Equal(t, original.RankVisible, got.RankVisible, "廃止済みの項目は、ほかの更新で書き換わらない")
	assert.Equal(t, 45, got.DefaultStudyMin)
	assert.Equal(t, original.RankPoint, got.RankPoint, "廃止済みの項目は、ほかの更新で書き換わらない")
	assert.Equal(t, original.RegistrationDate, got.RegistrationDate)
	assert.Equal(t, original.LastRPProcessed, got.LastRPProcessed)
	assert.Equal(t, original.LastPenaltyImposedDays, got.LastPenaltyImposedDays)
	assert.Equal(t, original.IsContinuousActive, got.IsContinuousActive)
	assert.Equal(t, original.CurrentActivityStateStarted, got.CurrentActivityStateStarted)
	assert.Equal(t, original.FavoriteColor, got.FavoriteColor)
}

func TestFirestoreRepository_UserActivityQuery(t *testing.T) {
	integrationtest.ResetFirestore(t)
	controller := newTestRepository(t)
	jst := timeutil.JapanLocation()
	from := time.Date(2026, 8, 2, 10, 0, 0, 0, jst)
	targetUserID := "activity-target"
	activities := []repository.UserActivityDoc{
		{UserID: targetUserID, ActivityType: repository.EnterRoomActivity, SeatID: 4, IsMemberSeat: false, TakenAt: from.Add(20 * time.Minute)},
		{UserID: targetUserID, ActivityType: repository.EnterRoomActivity, SeatID: 4, IsMemberSeat: false, TakenAt: from.Add(10 * time.Minute)},
		{UserID: targetUserID, ActivityType: repository.ExitRoomActivity, SeatID: 4, IsMemberSeat: false, TakenAt: from.Add(30 * time.Minute)},
		{UserID: "another-user", ActivityType: repository.EnterRoomActivity, SeatID: 4, IsMemberSeat: false, TakenAt: from.Add(40 * time.Minute)},
		{UserID: targetUserID, ActivityType: repository.EnterRoomActivity, SeatID: 5, IsMemberSeat: false, TakenAt: from.Add(50 * time.Minute)},
		{UserID: targetUserID, ActivityType: repository.EnterRoomActivity, SeatID: 4, IsMemberSeat: true, TakenAt: from.Add(60 * time.Minute)},
		{UserID: targetUserID, ActivityType: repository.EnterRoomActivity, SeatID: 4, IsMemberSeat: false, TakenAt: from.Add(-time.Minute)},
	}
	for _, activity := range activities {
		require.NoError(t, controller.CreateUserActivityDoc(context.Background(), nil, activity))
	}

	gotEnters, err := controller.GetEnterRoomUserActivityDocIDsAfterDateForUserAndSeat(
		context.Background(), from, targetUserID, 4, false,
	)
	require.NoError(t, err)
	require.Len(t, gotEnters, 2)
	assert.Equal(t, activities[1].UserID, gotEnters[0].UserID)
	assert.Equal(t, activities[1].ActivityType, gotEnters[0].ActivityType)
	assert.Equal(t, activities[1].SeatID, gotEnters[0].SeatID)
	assert.Equal(t, activities[1].IsMemberSeat, gotEnters[0].IsMemberSeat)
	assert.Equal(t, activities[1].TakenAt.UTC(), gotEnters[0].TakenAt)
	assert.Equal(t, activities[0].TakenAt.UTC(), gotEnters[1].TakenAt)

	gotExits, err := controller.GetExitRoomUserActivityDocIDsAfterDateForUserAndSeat(
		context.Background(), from, targetUserID, 4, false,
	)
	require.NoError(t, err)
	require.Len(t, gotExits, 1)
	assert.Equal(t, activities[2].ActivityType, gotExits[0].ActivityType)
	assert.Equal(t, activities[2].TakenAt.UTC(), gotExits[0].TakenAt)
}

func TestFirestoreRepository_WorkSegmentQuery(t *testing.T) {
	integrationtest.ResetFirestore(t)
	controller := newTestRepository(t)
	jst := timeutil.JapanLocation()
	startedAt := time.Date(2026, 8, 2, 9, 0, 0, 0, jst)
	endedAt := time.Date(2026, 8, 2, 10, 0, 0, 0, jst)
	targetSessionID := "work-segment-target-session"
	segments := []repository.WorkSegmentDoc{
		{
			UserID:       "work-segment-user",
			SeatID:       6,
			IsMemberSeat: false,
			SessionID:    targetSessionID,
			WorkName:     "対象作業1",
			SegmentType:  repository.WorkState,
			StartedAt:    startedAt,
			EndedAt:      endedAt,
			DurationSec:  3600,
		},
		{
			UserID:       "work-segment-user",
			SeatID:       6,
			IsMemberSeat: false,
			SessionID:    targetSessionID,
			WorkName:     "対象休憩",
			SegmentType:  repository.BreakState,
			StartedAt:    endedAt,
			EndedAt:      endedAt.Add(15 * time.Minute),
			DurationSec:  900,
		},
		{
			UserID:       "work-segment-user",
			SeatID:       6,
			IsMemberSeat: false,
			SessionID:    targetSessionID,
			WorkName:     "対象作業2",
			SegmentType:  repository.WorkState,
			StartedAt:    endedAt.Add(15 * time.Minute),
			EndedAt:      endedAt.Add(75 * time.Minute),
			DurationSec:  3600,
		},
		{
			UserID:       "other-work-segment-user",
			SeatID:       6,
			IsMemberSeat: true,
			SessionID:    "other-work-segment-session",
			WorkName:     "別セッション作業",
			SegmentType:  repository.WorkState,
			StartedAt:    startedAt,
			EndedAt:      endedAt,
			DurationSec:  3600,
		},
	}
	for _, segment := range segments {
		// 過去のクエリ用テストデータは、実際の区間終了書き込みを意図的に迂回する。
		_, err := controller.FirestoreClient().Collection(repository.WorkSegments).NewDoc().Create(context.Background(), segment)
		require.NoError(t, err)
	}

	got, err := controller.ReadWorkStateSegmentsBySessionID(context.Background(), targetSessionID)
	require.NoError(t, err)
	require.Len(t, got, 2)
	assert.ElementsMatch(t, []repository.WorkSegmentDoc{
		{
			UserID:       segments[0].UserID,
			SeatID:       segments[0].SeatID,
			IsMemberSeat: segments[0].IsMemberSeat,
			SessionID:    segments[0].SessionID,
			WorkName:     segments[0].WorkName,
			SegmentType:  segments[0].SegmentType,
			StartedAt:    segments[0].StartedAt.UTC(),
			EndedAt:      segments[0].EndedAt.UTC(),
			DurationSec:  segments[0].DurationSec,
		},
		{
			UserID:       segments[2].UserID,
			SeatID:       segments[2].SeatID,
			IsMemberSeat: segments[2].IsMemberSeat,
			SessionID:    segments[2].SessionID,
			WorkName:     segments[2].WorkName,
			SegmentType:  segments[2].SegmentType,
			StartedAt:    segments[2].StartedAt.UTC(),
			EndedAt:      segments[2].EndedAt.UTC(),
			DurationSec:  segments[2].DurationSec,
		},
	}, got)
}

// 作業と休憩の両方を終わった順に、上限の件数まで返す。ほかの利用者の区間と、指定した範囲の外で終わった区間は返さない。
func TestFirestoreRepository_ReadWorkSegmentsEndedBetween(t *testing.T) {
	integrationtest.ResetFirestore(t)
	controller := newTestRepository(t)
	ctx := context.Background()
	base := time.Date(2026, 8, 2, 10, 0, 0, 0, time.UTC)
	for _, s := range []struct {
		userID, workName string
		segmentType      repository.SeatState
		startMin, endMin int
	}{
		{"target-user", "later", repository.WorkState, 40, 41},
		{"target-user", "last", repository.WorkState, 30, 40},
		{"target-user", "break", repository.BreakState, 20, 30},
		{"target-user", "boundary", repository.WorkState, 10, 20},
		{"other-user", "other", repository.WorkState, 20, 30},
	} {
		require.NoError(t, controller.CreateWorkSegmentDoc(ctx, nil, repository.WorkSegmentDoc{
			UserID: s.userID, SeatID: 1, SessionID: "session-" + s.userID, WorkName: s.workName, SegmentType: s.segmentType,
			StartedAt: base.Add(time.Duration(s.startMin) * time.Minute), EndedAt: base.Add(time.Duration(s.endMin) * time.Minute),
		}))
	}

	read := func(limit int) []string {
		var workNames []string
		runTransaction(t, controller, func(ctx context.Context, tx *firestore.Transaction) error {
			got, err := controller.ReadWorkSegmentsEndedBetween(ctx, tx, "target-user", base.Add(20*time.Minute), base.Add(40*time.Minute), limit)
			workNames = nil
			for _, segment := range got {
				workNames = append(workNames, segment.WorkName)
			}
			return err
		})
		return workNames
	}

	assert.Equal(t, []string{"break", "last"}, read(10))
	assert.Equal(t, []string{"break"}, read(1))
}

func TestFirestoreRepository_TransactionAtomicitySuccess(t *testing.T) {
	integrationtest.ResetFirestore(t)
	controller := newTestRepository(t)
	ctx := context.Background()
	userID := "transaction-success-user"
	seat := newSeatDoc(11, userID, "transaction-success-session")
	activity := repository.UserActivityDoc{
		UserID:       userID,
		ActivityType: repository.EnterRoomActivity,
		SeatID:       seat.SeatID,
		IsMemberSeat: false,
		TakenAt:      time.Date(2026, 8, 2, 11, 0, 0, 0, time.UTC),
	}
	require.NoError(t, controller.CreateUser(ctx, nil, userID, repository.UserDoc{}))

	runTransaction(t, controller, func(ctx context.Context, tx *firestore.Transaction) error {
		if err := controller.CreateSeat(tx, seat, false); err != nil {
			return err
		}
		if err := controller.CreateUserActivityDoc(ctx, tx, activity); err != nil {
			return err
		}
		return controller.UpdateUserTotalTime(tx, userID, 3600, 1800)
	})

	gotSeat, err := controller.ReadSeat(ctx, nil, seat.SeatID, false)
	require.NoError(t, err)
	assert.Equal(t, seat.UserID, gotSeat.UserID)
	assert.Equal(t, seat.SessionID, gotSeat.SessionID)

	gotActivities, err := controller.GetEnterRoomUserActivityDocIDsAfterDateForUserAndSeat(
		ctx, activity.TakenAt.Add(-time.Minute), userID, seat.SeatID, false,
	)
	require.NoError(t, err)
	require.Len(t, gotActivities, 1)
	assert.Equal(t, activity.ActivityType, gotActivities[0].ActivityType)
	assert.Equal(t, activity.TakenAt, gotActivities[0].TakenAt)

	gotUser, err := controller.ReadUser(ctx, nil, userID)
	require.NoError(t, err)
	assert.Equal(t, 3600, gotUser.TotalStudySec)
	assert.Equal(t, 1800, gotUser.DailyTotalStudySec)
}

func TestFirestoreRepository_TransactionAtomicityRollback(t *testing.T) {
	integrationtest.ResetFirestore(t)
	controller := newTestRepository(t)
	ctx := context.Background()
	userID := "transaction-rollback-user"
	originalUser := repository.UserDoc{TotalStudySec: 100, DailyTotalStudySec: 60}
	seat := newSeatDoc(12, userID, "transaction-rollback-session")
	activity := repository.UserActivityDoc{
		UserID:       userID,
		ActivityType: repository.EnterRoomActivity,
		SeatID:       seat.SeatID,
		IsMemberSeat: false,
		TakenAt:      time.Date(2026, 8, 2, 12, 0, 0, 0, time.UTC),
	}
	require.NoError(t, controller.CreateUser(ctx, nil, userID, originalUser))
	sentinelErr := errors.New("rollback transaction sentinel")

	err := controller.FirestoreClient().RunTransaction(ctx, func(ctx context.Context, tx *firestore.Transaction) error {
		if err := controller.CreateSeat(tx, seat, false); err != nil {
			return err
		}
		if err := controller.CreateUserActivityDoc(ctx, tx, activity); err != nil {
			return err
		}
		if err := controller.UpdateUserTotalTime(tx, userID, 9999, 8888); err != nil {
			return err
		}
		return sentinelErr
	})
	require.Error(t, err)
	require.ErrorIs(t, err, sentinelErr)

	_, err = controller.ReadSeat(ctx, nil, seat.SeatID, false)
	require.Error(t, err)
	assert.Equal(t, codes.NotFound, status.Code(err))

	gotActivities, err := controller.GetEnterRoomUserActivityDocIDsAfterDateForUserAndSeat(
		ctx, activity.TakenAt.Add(-time.Minute), userID, seat.SeatID, false,
	)
	require.NoError(t, err)
	assert.Empty(t, gotActivities)

	gotUser, err := controller.ReadUser(ctx, nil, userID)
	require.NoError(t, err)
	assert.Equal(t, originalUser.TotalStudySec, gotUser.TotalStudySec)
	assert.Equal(t, originalUser.DailyTotalStudySec, gotUser.DailyTotalStudySec)
}

// 注文回数は、引数のタイムゾーンや実行環境の time.Local によらず JST の暦日で数える。
func TestFirestoreRepository_CountUserOrdersOfTheDayUsesJSTCalendarDay(t *testing.T) {
	integrationtest.ResetFirestore(t)
	controller := newTestRepository(t)
	ctx := context.Background()
	jst := timeutil.JapanLocation()
	const userID = "order-count-user"
	orderedAts := []time.Time{
		time.Date(2026, 8, 1, 23, 50, 0, 0, jst), // 前日
		time.Date(2026, 8, 2, 0, 0, 0, 0, jst),   // 当日0時ちょうど
		time.Date(2026, 8, 2, 12, 0, 0, 0, jst),
		time.Date(2026, 8, 2, 23, 50, 0, 0, jst),
		time.Date(2026, 8, 3, 0, 0, 0, 0, jst), // 翌日0時ちょうど
	}
	for _, orderedAt := range orderedAts {
		runTransaction(t, controller, func(ctx context.Context, tx *firestore.Transaction) error {
			return controller.CreateOrderHistoryDoc(ctx, tx, repository.OrderHistoryDoc{UserID: userID, MenuCode: "menu", OrderedAt: orderedAt})
		})
	}

	// JSTでは8月2日だが、UTCでは8月1日の時刻
	date := time.Date(2026, 8, 1, 20, 0, 0, 0, time.UTC)
	count, err := controller.CountUserOrdersOfTheDay(ctx, userID, date)
	require.NoError(t, err)
	assert.Equal(t, int64(3), count)
}

// トランザクション内の ReadSeatWithUserID は、席が見つからなかった結果も競合検知の対象にする。
// 「席がない」と読んだトランザクションが確定するまでに、同じ利用者の席が別に作られることはない。
func TestFirestoreRepository_ReadSeatWithUserIDInTransactionDetectsNewSeat(t *testing.T) {
	integrationtest.RequireFirestoreEmulator(t)
	for _, isMemberSeat := range []bool{false, true} {
		integrationtest.ResetFirestore(t)
		controller := newTestRepository(t)
		const userID = "synthetic-phantom-user"
		attempts := 0

		runTransaction(t, controller, func(ctx context.Context, tx *firestore.Transaction) error {
			attempts++
			_, err := controller.ReadSeatWithUserID(ctx, tx, userID, isMemberSeat)
			if err == nil {
				return nil // 並行して作られた席を検知し、やり直した試行
			}
			if status.Code(err) != codes.NotFound {
				return err
			}
			if attempts == 1 {
				// 独立したトランザクションが同じ利用者の席を作る。ロック方式ではここで拒否され、
				// 楽観的競合検知では確定し、外側のトランザクションがやり直しになる。
				concurrentErr := controller.FirestoreClient().RunTransaction(context.Background(), func(_ context.Context, concurrentTx *firestore.Transaction) error {
					return controller.CreateSeat(concurrentTx, newSeatDoc(2, userID, "concurrent-session"), isMemberSeat)
				}, firestore.MaxAttempts(1))
				if concurrentErr != nil {
					assert.Equal(t, codes.Aborted, status.Code(concurrentErr))
				}
			}
			return controller.CreateSeat(tx, newSeatDoc(1, userID, "own-session"), isMemberSeat)
		})

		// 2席になっていれば ReadSeatWithUserID はエラーを返す。
		_, err := controller.ReadSeatWithUserID(context.Background(), nil, userID, isMemberSeat)
		require.NoError(t, err)
	}
}

// ライブチャット ID と取得位置は必ず組で変わり、認証情報の文書のほかの項目は変わらない。
func TestFirestoreRepository_LiveChatPositionChangesAsPair(t *testing.T) {
	integrationtest.RequireFirestoreEmulator(t)
	integrationtest.ResetFirestore(t)
	controller := newTestRepository(t)
	ctx := context.Background()
	initial := repository.CredentialsConfigDoc{
		YoutubeBotRefreshToken:       "synthetic-refresh-token",
		YoutubeLiveChatID:            "old-chat",
		YoutubeLiveChatNextPageToken: "old-token",
	}
	_, err := controller.FirestoreClient().Collection(repository.CONFIG).Doc(repository.CredentialsConfigDocName).Set(ctx, initial)
	require.NoError(t, err)
	assertPosition := func(want repository.LiveChatPosition) {
		t.Helper()
		got, err := controller.ReadLiveChatPosition(ctx)
		require.NoError(t, err)
		assert.Equal(t, want, got)
	}

	// 同じ ID なら取得位置を保つ。
	require.NoError(t, controller.SwitchLiveChat(ctx, "old-chat"))
	assertPosition(repository.LiveChatPosition{LiveChatID: "old-chat", PageToken: "old-token"})

	// 別の ID なら、前のチャットの取得位置も一緒に捨てる。
	require.NoError(t, controller.SwitchLiveChat(ctx, "new-chat"))
	assertPosition(repository.LiveChatPosition{LiveChatID: "new-chat", PageToken: ""})

	// 保存に失敗したときは、ID も取得位置も元の組のまま。片方だけが書き換わらない。
	require.NoError(t, controller.UpdateLiveChatPosition(ctx, repository.LiveChatPosition{LiveChatID: "new-chat", PageToken: "new-token"}))
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	require.Error(t, controller.SwitchLiveChat(canceled, "third-chat"))
	assertPosition(repository.LiveChatPosition{LiveChatID: "new-chat", PageToken: "new-token"})
	require.Error(t, controller.UpdateLiveChatPosition(canceled, repository.LiveChatPosition{LiveChatID: "new-chat", PageToken: "lost-token"}))
	assertPosition(repository.LiveChatPosition{LiveChatID: "new-chat", PageToken: "new-token"})

	// 切り替えと入れ違いに前のチャットの取得位置を保存しても、新しい ID とは組にならない。
	require.NoError(t, controller.UpdateLiveChatPosition(ctx, repository.LiveChatPosition{LiveChatID: "old-chat", PageToken: "late-token"}))
	assertPosition(repository.LiveChatPosition{LiveChatID: "old-chat", PageToken: "late-token"})

	got, err := controller.ReadCredentialsConfig(ctx, nil)
	require.NoError(t, err)
	assert.Equal(t, initial.YoutubeBotRefreshToken, got.YoutubeBotRefreshToken)
}

// Bot が動いている時刻は、取得位置が変わらない保存でも進み、Bot の取得ではない配信の切り替えでは進まない。
func TestFirestoreRepository_BotActiveAtAdvancesOnlyWithPolling(t *testing.T) {
	integrationtest.RequireFirestoreEmulator(t)
	integrationtest.ResetFirestore(t)
	controller := newTestRepository(t)
	ctx := context.Background()
	position := repository.LiveChatPosition{LiveChatID: "chat", PageToken: "same-token"}
	ref := controller.FirestoreClient().Collection(repository.CONFIG).Doc(repository.CredentialsConfigDocName)
	// 前の版の Bot が残した、時刻の項目がない文書。
	_, err := ref.Set(ctx, map[string]any{
		repository.LiveChatIDDocProperty: position.LiveChatID, repository.NextPageTokenDocProperty: position.PageToken,
	})
	require.NoError(t, err)
	activeAt := func() time.Time {
		t.Helper()
		got, err := controller.ReadCredentialsConfig(ctx, nil)
		require.NoError(t, err)
		return got.BotActiveAt
	}
	assert.Zero(t, activeAt())

	require.NoError(t, controller.UpdateLiveChatPosition(ctx, position))
	first := activeAt()
	assert.WithinDuration(t, time.Now(), first, time.Minute)

	require.NoError(t, controller.UpdateLiveChatPosition(ctx, position))
	second := activeAt()
	assert.True(t, second.After(first), "同じ取得位置の保存でも進む")

	require.NoError(t, controller.SwitchLiveChat(ctx, "new-chat"))
	assert.Equal(t, second, activeAt())

	require.NoError(t, controller.MarkBotActive(ctx))
	assert.True(t, activeAt().After(second))
	got, err := controller.ReadLiveChatPosition(ctx)
	require.NoError(t, err)
	assert.Equal(t, repository.LiveChatPosition{LiveChatID: "new-chat", PageToken: ""}, got)
}

// 初めての発言への案内の件数は、日付と項目ごとに積み上がり、ほかの日と項目の値を変えない。
func TestFirestoreRepository_AddFirstChatWelcomeCounts(t *testing.T) {
	integrationtest.RequireFirestoreEmulator(t)
	integrationtest.ResetFirestore(t)
	controller := newTestRepository(t)
	ctx := context.Background()
	add := func(itemsByDay map[string][]string) {
		t.Helper()
		require.NoError(t, controller.AddFirstChatWelcomeCounts(ctx, itemsByDay))
	}
	assertStored := func(want map[string]any) {
		t.Helper()
		doc, err := controller.FirestoreClient().Collection(repository.CONFIG).Doc(repository.FirstChatWelcomeCountsDocName).Get(ctx)
		require.NoError(t, err)
		assert.Equal(t, map[string]any{"days": want}, doc.Data())
	}

	add(map[string][]string{"2026-12-20": {repository.WelcomeTargetCount, repository.WelcomePostedCount}})
	assertStored(map[string]any{"2026-12-20": map[string]any{"welcome-target": int64(1), "welcome-posted": int64(1)}})

	add(map[string][]string{"2026-12-20": {repository.WelcomeTargetCount}})
	add(map[string][]string{"2026-12-20": {repository.WelcomeHoldoutCount}})
	add(map[string][]string{"2026-12-20": {repository.WelcomeTargetEnteredCount}, "2026-12-21": {repository.FirstEntriesCount}})
	add(map[string][]string{"2026-12-21": {repository.WelcomeHoldoutEnteredCount, repository.FirstEntriesCount}})
	assertStored(map[string]any{
		"2026-12-20": map[string]any{
			"welcome-target": int64(2), "welcome-posted": int64(1), "welcome-holdout": int64(1), "welcome-target-entered": int64(1),
		},
		"2026-12-21": map[string]any{"welcome-holdout-entered": int64(1), "first-entries": int64(2)},
	})
}
