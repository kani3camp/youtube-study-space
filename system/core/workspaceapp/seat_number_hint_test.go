package workspaceapp

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"cloud.google.com/go/firestore"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"app.modules/core/i18n"
	i18nmsg "app.modules/core/i18n/typed"
	"app.modules/core/moderatorbot"
	"app.modules/core/repository"
	mock_repository "app.modules/core/repository/mocks"
	"app.modules/core/timeutil"
	"app.modules/core/utils"
	mock_youtubebot "app.modules/core/youtubebot/mocks"
)

const (
	seatHintUser = "hint_user"
	seatHintName = "テストユーザー"

	seatHintGeneralMaxSeats = 150
	seatHintMemberMaxSeats  = 10
)

// seatNumberHintHarness は ProcessMessage を通して、入室の結果と席番号の案内を検証する App。
// 一般席は 5 番と、設定した番号だけを空席にする（入室がランダムに選ぶ席が 117 番と重ならないようにするため）。
// 案内のための読み取りは、トランザクションを使わない（tx == nil の）呼び出しとして区別する。
type seatNumberHintHarness struct {
	app   *WorkspaceApp
	ctx   context.Context
	now   time.Time
	posts []string
	owner *spyMessageBot

	// 入室の処理が見る状態
	otherUsersGeneralSeats []int // 他の人が使っている一般席（空席は 5 番を除くすべて）
	userSeat               *repository.SeatDoc
	userSeatIsMember       bool
	createSeatErr          error

	// 案内のための読み取り（tx == nil）の呼び出し回数と、失敗させる指定
	hintReads       int
	failHintConsts  bool
	failHintSeat    bool
	failPostAtIndex int // 1 始まり。0 なら失敗させない
	createdSeats    []repository.SeatDoc
}

func newSeatNumberHintHarness(t *testing.T) *seatNumberHintHarness {
	t.Helper()
	require.NoError(t, i18n.LoadLocaleFolderFS())

	ctrl := gomock.NewController(t)
	h := &seatNumberHintHarness{
		ctx:   context.Background(),
		now:   time.Date(2026, time.January, 1, 10, 0, 0, 0, timeutil.JapanLocation()),
		owner: &spyMessageBot{},
	}
	for id := 1; id <= seatHintGeneralMaxSeats; id++ {
		if id != 5 {
			h.otherUsersGeneralSeats = append(h.otherUsersGeneralSeats, id)
		}
	}

	constants := repository.ConstantsConfigDoc{
		MaxSeats:                 seatHintGeneralMaxSeats,
		MemberMaxSeats:           seatHintMemberMaxSeats,
		DefaultWorkTimeMin:       30,
		MinWorkTimeMin:           10,
		MaxWorkTimeMin:           360,
		RecentRangeMin:           180,
		RecentThresholdMin:       60,
		YoutubeMembershipEnabled: true,
		MaxDailyOrderCount:       3,
		MinimumCheckLongTimeSittingIntervalMinutes: 10,
	}

	mockDB := mock_repository.NewMockRepository(ctrl)
	mockDB.EXPECT().FirestoreClient().Return(retryingDBClient(ctrl, 1, nil)).AnyTimes()
	mockDB.EXPECT().ReadSystemConstantsConfig(gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, tx *firestore.Transaction) (repository.ConstantsConfigDoc, error) {
			if tx == nil {
				h.hintReads++
				if h.failHintConsts {
					return repository.ConstantsConfigDoc{}, status.Error(codes.Unavailable, "synthetic constants failure")
				}
			}
			return constants, nil
		}).AnyTimes()
	mockDB.EXPECT().ReadGeneralSeats(gomock.Any()).DoAndReturn(func(context.Context) ([]repository.SeatDoc, error) {
		seats := make([]repository.SeatDoc, 0, len(h.otherUsersGeneralSeats))
		for _, id := range h.otherUsersGeneralSeats {
			seats = append(seats, repository.SeatDoc{SeatID: id, UserID: "other_user"})
		}
		return seats, nil
	}).AnyTimes()
	mockDB.EXPECT().ReadMemberSeats(gomock.Any()).DoAndReturn(func(context.Context) ([]repository.SeatDoc, error) {
		// 空席は 5 番だけにして、入室がランダムに選ぶ席を決まった番号にする
		var seats []repository.SeatDoc
		for id := 1; id <= seatHintMemberMaxSeats; id++ {
			if id != 5 {
				seats = append(seats, repository.SeatDoc{SeatID: id, UserID: "other_member"})
			}
		}
		return seats, nil
	}).AnyTimes()
	mockDB.EXPECT().ReadSeat(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, _ *firestore.Transaction, seatID int, isMemberSeat bool) (repository.SeatDoc, error) {
			if !isMemberSeat && slices.Contains(h.otherUsersGeneralSeats, seatID) {
				return repository.SeatDoc{SeatID: seatID, UserID: "other_user"}, nil
			}
			return repository.SeatDoc{}, status.Error(codes.NotFound, "")
		}).AnyTimes()
	mockDB.EXPECT().ReadSeatLimitsWHITEListWithSeatIDAndUserID(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return(nil, nil).AnyTimes()
	mockDB.EXPECT().ReadSeatLimitsBLACKListWithSeatIDAndUserID(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return(nil, nil).AnyTimes()
	mockDB.EXPECT().GetEnterRoomUserActivityDocIDsAfterDateForUserAndSeat(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return(nil, nil).AnyTimes()
	mockDB.EXPECT().GetExitRoomUserActivityDocIDsAfterDateForUserAndSeat(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return(nil, nil).AnyTimes()
	mockDB.EXPECT().ReadUser(gomock.Any(), gomock.Any(), gomock.Any()).Return(repository.UserDoc{IsContinuousActive: true}, nil).AnyTimes()
	mockDB.EXPECT().ReadSeatWithUserID(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, tx *firestore.Transaction, userID string, isMemberSeat bool) (repository.SeatDoc, error) {
			if tx == nil {
				h.hintReads++
				if h.failHintSeat {
					return repository.SeatDoc{}, status.Error(codes.Unavailable, "synthetic seat failure")
				}
			}
			if userID == seatHintUser && h.userSeat != nil && h.userSeatIsMember == isMemberSeat {
				return *h.userSeat, nil
			}
			return repository.SeatDoc{}, status.Error(codes.NotFound, "")
		}).AnyTimes()
	mockDB.EXPECT().CreateSeat(gomock.Any(), gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ *firestore.Transaction, seat repository.SeatDoc, _ bool) error {
			if h.createSeatErr != nil {
				return h.createSeatErr
			}
			h.createdSeats = append(h.createdSeats, seat)
			return nil
		}).AnyTimes()
	mockDB.EXPECT().UpdateUserLastEnteredDate(gomock.Any(), gomock.Any(), gomock.Any()).Return(nil).AnyTimes()
	mockDB.EXPECT().UpdateUserIsContinuousActiveAndCurrentActivityStateStarted(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return(nil).AnyTimes()
	mockDB.EXPECT().CreateUserActivityDoc(gomock.Any(), gomock.Any(), gomock.Any()).Return(nil).AnyTimes()
	mockDB.EXPECT().CreateSeatLimitInWHITEList(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return(nil).AnyTimes()
	mockDB.EXPECT().CreateWorkSegmentDoc(gomock.Any(), gomock.Any(), gomock.Any()).Return(nil).AnyTimes()
	mockDB.EXPECT().UpdateSeat(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return(nil).AnyTimes()

	bot := mock_youtubebot.NewMockLiveChatBot(ctrl)
	bot.EXPECT().PostMessage(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, message string) error {
		h.posts = append(h.posts, message)
		if h.failPostAtIndex != 0 && len(h.posts) == h.failPostAtIndex {
			return errors.New("synthetic post failure")
		}
		return nil
	}).AnyTimes()

	h.app = &WorkspaceApp{
		Configs: &Configs{
			Constants:            constants,
			LiveChatBotChannelID: testBotChannelID,
		},
		Repository:    mockDB,
		LiveChatBot:   bot,
		alertOwnerBot: moderatorbot.DummyMessageBot{},
		nowFunc:       func() time.Time { return h.now },
	}
	return h
}

// sitAt は、本人がすでに座っている席を設定する。
func (h *seatNumberHintHarness) sitAt(seatID int, isMemberSeat bool) {
	h.userSeat = &repository.SeatDoc{
		SeatID:                  seatID,
		UserID:                  seatHintUser,
		UserDisplayName:         seatHintName,
		State:                   repository.WorkState,
		EnteredAt:               h.now.Add(-10 * time.Minute),
		CurrentStateStartedAt:   h.now.Add(-10 * time.Minute),
		CurrentSegmentStartedAt: h.now.Add(-10 * time.Minute),
		Until:                   h.now.Add(time.Hour),
	}
	h.userSeatIsMember = isMemberSeat
}

func (h *seatNumberHintHarness) send(t *testing.T, userID, message string, isMember bool) error {
	t.Helper()
	return h.app.ProcessMessage(h.ctx, NGWordConfig{}, message, userID, seatHintName, "", false, false, isMember)
}

func (h *seatNumberHintHarness) sendOK(t *testing.T, message string) []string {
	t.Helper()
	require.NoError(t, h.send(t, seatHintUser, message, false))
	return h.takePosts()
}

func (h *seatNumberHintHarness) takePosts() []string {
	posts := h.posts
	h.posts = nil
	return posts
}

const (
	seatHintGeneral117 = "@テストユーザー さん、117番席に座るときは「!117」と入力してください🪑（作業名は「!clear」で消せます）"
	seatHintMember3    = "@テストユーザー さん、VIP3番席に座るときは「/3」と入力してください🪑（作業名は「!clear」で消せます）"
	entryMessagePrefix = "@テストユーザー さんが作業を始めました"
)

// 条件の表の1行ずつ。入室の返信は案内の有無に関わらず1通目に来て、案内は2通目に足される。
func TestProcessMessage_SeatNumberHint_Table(t *testing.T) {
	tests := []struct {
		name     string
		message  string
		wantHint string // 空なら案内しない
	}{
		// 出す
		{name: "in_number", message: "!in 117", wantHint: seatHintGeneral117},
		{name: "in_number_with_min", message: "!in 117 min 60", wantHint: seatHintGeneral117},
		{name: "in_number_with_min_equals", message: "!in 117 min=60", wantHint: seatHintGeneral117},
		{name: "in_uppercase_command", message: "!IN 117", wantHint: seatHintGeneral117},
		{name: "in_leading_zero_is_normalized", message: "!in 07", wantHint: "@テストユーザー さん、7番席に座るときは「!7」と入力してください🪑（作業名は「!clear」で消せます）"},
		{name: "in_one_digit", message: "!in 7", wantHint: "@テストユーザー さん、7番席に座るときは「!7」と入力してください🪑（作業名は「!clear」で消せます）"},
		// 出さない
		{name: "in_work_option", message: "!in work 117"},
		{name: "in_work_option_equals", message: "!in work=117"},
		{name: "work_command", message: "!work 117"},
		{name: "in_number_then_words", message: "!in 117 過去問"},
		{name: "in_words_then_number", message: "!in 過去問 117"},
		{name: "in_four_digits", message: "!in 1234"},
		{name: "in_four_digits_with_leading_zero", message: "!in 0117"},
		{name: "in_zero", message: "!in 0"},
		{name: "in_full_width_digits", message: "!in １１７"},
		{name: "in_two_numbers", message: "!in 117 118"},
		{name: "in_words", message: "!in 数学"},
		{name: "in_only", message: "!in"},
		{name: "seat_number_command", message: "!5"},
		{name: "seat_zero_command", message: "!0"},
		{name: "time_only", message: "!in min 60"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h := newSeatNumberHintHarness(t)

			posts := h.sendOK(t, tt.message)

			require.NotEmpty(t, posts)
			assert.Contains(t, posts[0], "作業を始めました", "入室の返信が1通目")
			if tt.wantHint == "" {
				assert.Len(t, posts, 1, "案内は足さない: %q", posts)
				return
			}
			assert.Equal(t, []string{posts[0], tt.wantHint}, posts)
		})
	}
}

// 席が使用中でも、案内の対象になる（使用中かどうかは調べない）。
func TestProcessMessage_SeatNumberHint_GuidesEvenIfSeatIsInUse(t *testing.T) {
	h := newSeatNumberHintHarness(t)
	require.Contains(t, h.otherUsersGeneralSeats, 117)

	posts := h.sendOK(t, "!in 117")

	assert.Equal(t, []string{posts[0], seatHintGeneral117}, posts)
}

// 入室の返信と、座席に書かれる作業名は、案内の有無で変わらない。
func TestProcessMessage_SeatNumberHint_DoesNotChangeEntryResult(t *testing.T) {
	withHint := newSeatNumberHintHarness(t)
	postsWith := withHint.sendOK(t, "!in 117 min 60")

	// 案内の枠を先に使い切って、案内が出ない状態にする。
	withoutHint := newSeatNumberHintHarness(t)
	require.True(t, withoutHint.app.missingPrefixHints.TryAcquire("someone_else", withoutHint.now))
	postsWithout := withoutHint.sendOK(t, "!in 117 min 60")

	require.Len(t, postsWith, 2)
	require.Len(t, postsWithout, 1)
	assert.Equal(t, postsWithout[0], postsWith[0])
	require.Len(t, withHint.createdSeats, 1)
	require.Len(t, withoutHint.createdSeats, 1)
	seatWith, seatWithout := withHint.createdSeats[0], withoutHint.createdSeats[0]
	assert.Equal(t, "117", seatWith.WorkName)
	assert.Equal(t, seatWithout.WorkName, seatWith.WorkName)
	assert.Equal(t, seatWithout.SeatID, seatWith.SeatID)
	assert.Equal(t, 60*time.Minute, seatWith.Until.Sub(seatWith.EnteredAt))
	assert.Equal(t, seatWithout.Until.Sub(seatWithout.EnteredAt), seatWith.Until.Sub(seatWith.EnteredAt))
}

// 入室に失敗したとき（トランザクションが失敗）は、今までどおりのエラー返信とエラーだけで、案内しない。
func TestProcessMessage_SeatNumberHint_NotAfterEntryFailure(t *testing.T) {
	h := newSeatNumberHintHarness(t)
	h.createSeatErr = errors.New("synthetic create seat failure")

	err := h.send(t, seatHintUser, "!in 117", false)

	require.Error(t, err)
	assert.Equal(t, []string{i18nmsg.CommandError(seatHintName)}, h.takePosts())
	assert.Zero(t, h.hintReads, "失敗した入室のあとは読み取りもしない")
}

// 入力が不正で入室の検証に落ちたときも案内しない。
func TestProcessMessage_SeatNumberHint_NotAfterValidationFailure(t *testing.T) {
	h := newSeatNumberHintHarness(t)

	posts := h.sendOK(t, "!in 117 min 9999")

	assert.Equal(t, []string{"@テストユーザー さん、" + i18nmsg.ValidateInvalidWorkTimeRange(10, 360)}, posts)
	assert.Zero(t, h.hintReads)
}

func TestProcessMessage_SeatNumberHint_NotForNonexistentSeat(t *testing.T) {
	h := newSeatNumberHintHarness(t)

	posts := h.sendOK(t, "!in 151")

	require.Len(t, posts, 1)
	assert.Contains(t, posts[0], "作業を始めました")

	// 存在する最大の番号なら案内する。
	h.now = h.now.Add(time.Hour)
	h.userSeat = nil
	posts = h.sendOK(t, "!in 150")
	assert.Equal(t, "@テストユーザー さん、150番席に座るときは「!150」と入力してください🪑（作業名は「!clear」で消せます）", posts[len(posts)-1])
	assert.Len(t, posts, 2)
}

func TestProcessMessage_SeatNumberHint_SeatCurrentlyUsedByTheUser(t *testing.T) {
	t.Run("すでにその席にいるなら案内しない", func(t *testing.T) {
		h := newSeatNumberHintHarness(t)
		h.sitAt(117, false)

		posts := h.sendOK(t, "!in 117")

		require.Len(t, posts, 1)
		assert.Equal(t, "@テストユーザー さんは117番席に座っています🪑"+i18nmsg.CommandChangeUpdateWork("117", "117"), posts[0])
	})

	t.Run("別の席にいるなら案内する", func(t *testing.T) {
		h := newSeatNumberHintHarness(t)
		h.sitAt(5, false)

		posts := h.sendOK(t, "!in 117")

		require.Len(t, posts, 2)
		assert.Contains(t, posts[0], "5番席に座っています")
		assert.Equal(t, seatHintGeneral117, posts[1])
	})
}

func TestProcessMessage_SeatNumberHint_MemberSeat(t *testing.T) {
	t.Run("メンバーの /in は VIP席として案内する", func(t *testing.T) {
		h := newSeatNumberHintHarness(t)

		require.NoError(t, h.send(t, seatHintUser, "/in 3", true))

		posts := h.takePosts()
		require.Len(t, posts, 2)
		assert.Contains(t, posts[0], "作業を始めました")
		assert.Equal(t, seatHintMember3, posts[1])
	})

	t.Run("メンバーの !in 3 は一般席として案内する", func(t *testing.T) {
		h := newSeatNumberHintHarness(t)

		require.NoError(t, h.send(t, seatHintUser, "!in 3", true))

		posts := h.takePosts()
		require.Len(t, posts, 2)
		assert.Equal(t, "@テストユーザー さん、3番席に座るときは「!3」と入力してください🪑（作業名は「!clear」で消せます）", posts[1])
	})

	t.Run("メンバーでない人の /in は断られた結果のまま、案内しない", func(t *testing.T) {
		h := newSeatNumberHintHarness(t)

		require.NoError(t, h.send(t, seatHintUser, "/in 3", false))

		assert.Equal(t, []string{i18nmsg.CommandInMemberSeatForbidden(seatHintName)}, h.takePosts())
		assert.Zero(t, h.hintReads)
	})

	t.Run("メンバー席の存在は一般席と別に調べる", func(t *testing.T) {
		h := newSeatNumberHintHarness(t)

		require.NoError(t, h.send(t, seatHintUser, "/in 11", true))

		posts := h.takePosts()
		require.Len(t, posts, 1, "VIP11 は存在しない（メンバー席は10席まで）")
	})

	t.Run("メンバー席のその席にいるなら案内しない", func(t *testing.T) {
		h := newSeatNumberHintHarness(t)
		h.sitAt(3, true)

		require.NoError(t, h.send(t, seatHintUser, "/in 3", true))

		assert.Len(t, h.takePosts(), 1)
	})
}

// 本人の席は、案内する席と同じ種別の部屋だけを見る。一般席の3番にいるメンバーには、VIP3番席を案内してよい。
func TestCanGuideToSeat_ComparesOnlyTheSameRoomType(t *testing.T) {
	h := newSeatNumberHintHarness(t)
	h.app.ProcessedUserID = seatHintUser
	h.sitAt(3, false)

	guide, err := h.app.canGuideToSeat(h.ctx, utils.SeatNumberHint{SeatID: 3, IsMemberSeat: true})
	require.NoError(t, err)
	assert.True(t, guide, "一般席の3番にいても、VIP3番席へは移れる")

	guide, err = h.app.canGuideToSeat(h.ctx, utils.SeatNumberHint{SeatID: 3, IsMemberSeat: false})
	require.NoError(t, err)
	assert.False(t, guide, "同じ一般席の3番にいる")
}

func TestProcessMessage_SeatNumberHint_SameUserIntervalIsTenMinutes(t *testing.T) {
	h := newSeatNumberHintHarness(t)

	require.Len(t, h.sendOK(t, "!in 117"), 2, "1回目は案内する")

	h.now = h.now.Add(10*time.Minute - time.Second)
	posts := h.sendOK(t, "!in 117")
	require.Len(t, posts, 1, "10分未満は案内しない")

	h.now = h.now.Add(time.Second)
	posts = h.sendOK(t, "!in 117")
	require.Len(t, posts, 2, "10分たてば案内する")
	assert.Equal(t, seatHintGeneral117, posts[1])
}

func TestProcessMessage_SeatNumberHint_GlobalIntervalIsThirtySeconds(t *testing.T) {
	h := newSeatNumberHintHarness(t)
	require.Len(t, h.sendOK(t, "!in 117"), 2)

	h.now = h.now.Add(29 * time.Second)
	require.NoError(t, h.send(t, "another_user", "!in 117", false))
	posts := h.takePosts()
	require.Len(t, posts, 1, "別の人でも、全体の最短間隔内は案内しない")
	assert.Contains(t, posts[0], "作業を始めました")

	h.now = h.now.Add(time.Second)
	require.NoError(t, h.send(t, "third_user", "!in 117", false))
	posts = h.takePosts()
	require.Len(t, posts, 2, "全体の最短間隔を過ぎれば別の人に案内する")
	assert.Equal(t, seatHintGeneral117, posts[1])
}

// `!` の付け忘れの案内と枠を共有する。
func TestProcessMessage_SeatNumberHint_SharesLimitWithMissingPrefixHint(t *testing.T) {
	t.Run("付け忘れの案内のあとは案内しない", func(t *testing.T) {
		h := newSeatNumberHintHarness(t)
		require.NoError(t, h.send(t, seatHintUser, "iseat", false))
		require.Len(t, h.takePosts(), 1)

		h.now = h.now.Add(5 * time.Minute)
		posts := h.sendOK(t, "!in 117")

		require.Len(t, posts, 1)
		assert.Contains(t, posts[0], "作業を始めました")
	})

	t.Run("席番号の案内のあとは付け忘れの案内もしない", func(t *testing.T) {
		h := newSeatNumberHintHarness(t)
		require.Len(t, h.sendOK(t, "!in 117"), 2)

		h.now = h.now.Add(5 * time.Minute)
		require.NoError(t, h.send(t, seatHintUser, "iseat", false))

		assert.Empty(t, h.takePosts())
	})
}

// 案内しなかった発言は枠を使わない。
func TestProcessMessage_SeatNumberHint_NoGuidanceDoesNotConsumeLimit(t *testing.T) {
	h := newSeatNumberHintHarness(t)

	require.Len(t, h.sendOK(t, "!in 117 過去問"), 1)
	require.Len(t, h.sendOK(t, "!in 151"), 1, "席がない番号")
	require.Len(t, h.sendOK(t, "!in 117"), 2, "直前の発言で枠を使っていない")
}

// `!in 30 min` は時間のつもりの書き方なので、席番号の案内を出さない。作業名と入室時間の読み取りは変えない。
func TestProcessMessage_SeatNumberHint_NotForMinWithoutValue(t *testing.T) {
	h := newSeatNumberHintHarness(t)

	posts := h.sendOK(t, "!in 30 min")

	require.Len(t, posts, 1, "入室の返信だけを返す: %q", posts)
	assert.Contains(t, posts[0], "作業を始めました")
	require.Len(t, h.createdSeats, 1)
	seat := h.createdSeats[0]
	assert.Equal(t, "30", seat.WorkName)
	assert.Equal(t, time.Duration(h.app.Configs.Constants.DefaultWorkTimeMin)*time.Minute, seat.Until.Sub(seat.EnteredAt))
	assert.Zero(t, h.hintReads, "案内のための読み取りもしない")

	require.Len(t, h.sendOK(t, "!in 117"), 2, "案内の枠を使っていないので、続く席番号には案内する")
}

// 返信できない枠のときは、案内の要否のための読み取りをしない。
func TestProcessMessage_SeatNumberHint_SkipsReadsWhenLimited(t *testing.T) {
	h := newSeatNumberHintHarness(t)
	require.Len(t, h.sendOK(t, "!in 117"), 2)
	readsAfterFirst := h.hintReads
	require.Positive(t, readsAfterFirst)

	h.now = h.now.Add(time.Minute)
	require.Len(t, h.sendOK(t, "!in 117"), 1)

	assert.Equal(t, readsAfterFirst, h.hintReads)
}

// 案内のための読み取りが失敗しても、入室の結果と処理の成功は変わらず、案内だけを出さない。
func TestProcessMessage_SeatNumberHint_ReadFailureKeepsEntry(t *testing.T) {
	tests := []struct {
		name  string
		setup func(h *seatNumberHintHarness)
	}{
		{name: "席の設定の読み取り失敗", setup: func(h *seatNumberHintHarness) { h.failHintConsts = true }},
		{name: "本人の席の読み取り失敗", setup: func(h *seatNumberHintHarness) { h.failHintSeat = true }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h := newSeatNumberHintHarness(t)
			tt.setup(h)

			posts := h.sendOK(t, "!in 117")

			require.Len(t, posts, 1)
			assert.Contains(t, posts[0], "作業を始めました")
			require.Len(t, h.createdSeats, 1)

			// 失敗した発言は枠を使わないため、読み取れるようになれば同じ時刻でも案内する。
			h.failHintConsts, h.failHintSeat = false, false
			h.userSeat = nil
			posts = h.sendOK(t, "!in 117")
			require.Len(t, posts, 2)
			assert.Equal(t, seatHintGeneral117, posts[1])
		})
	}
}

// 案内の送信に失敗しても、入室の処理は成功のまま。
func TestProcessMessage_SeatNumberHint_PostFailureKeepsEntry(t *testing.T) {
	h := newSeatNumberHintHarness(t)
	owner := &spyMessageBot{}
	h.app.alertOwnerBot = owner
	h.failPostAtIndex = 2

	err := h.send(t, seatHintUser, "!in 117", false)

	require.NoError(t, err)
	require.Len(t, h.createdSeats, 1)
	require.Len(t, h.takePosts(), 2)
	require.Len(t, owner.messages, 1, "送信の失敗は、ほかの返信の失敗と同じ経路でオーナーへ")
	assert.Contains(t, owner.messages[0], "チャットへの返信を送れませんでした（席番号の案内・")
}

// `/in` を含む、既存の入室系以外のコマンドは案内の対象外。
func TestProcessMessage_SeatNumberHint_OtherCommandsAreNotTargets(t *testing.T) {
	h := newSeatNumberHintHarness(t)
	h.sitAt(5, false)

	for i, message := range []string{"!change 117", "!change work 117", "!seat", "!more 30", "!clear", "!work 117"} {
		h.now = h.now.Add(time.Duration(i+1) * time.Hour)
		require.NoError(t, h.send(t, seatHintUser, message, false))
	}

	for _, post := range h.takePosts() {
		assert.NotContains(t, post, "番席に座るときは")
	}
}
