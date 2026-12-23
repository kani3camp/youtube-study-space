package workspaceapp

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"cloud.google.com/go/firestore"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
	"google.golang.org/api/option"
	"google.golang.org/api/youtube/v3"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"app.modules/core/entrytime"
	"app.modules/core/i18n"
	"app.modules/core/moderatorbot"
	"app.modules/core/repository"
	mock_repository "app.modules/core/repository/mocks"
	"app.modules/core/timeutil"
	"app.modules/core/utils"
	"app.modules/core/youtubebot"
)

// 作業名から読み取った時間は、時間の指定がない新規入室でだけ使う。
func TestEnterOrMoveSeat_TimeReadingOnNewEntry(t *testing.T) {
	veryLongName := strings.Repeat("簿", youtubebot.MaxLiveChatMessageLength)
	veryLongReply := "@テストユーザー さんが作業を始めました🔥（作業内容：\"" + veryLongName + "\"、最大120分、1番席）"
	type testCase struct {
		name           string
		lastEntered    time.Time
		userDefaultMin int
		displayName    string // 空なら「テストユーザー」
		option         utils.MinWorkOrderOption
		reading        *entrytime.Reading
		wantWorkName   string
		wantMinutes    int
		wantReplies    []string
	}
	tests := []testCase{
		{
			name:         "初回は退室方法の後に時間の直し方を知らせる",
			option:       utils.MinWorkOrderOption{IsWorkNameSet: true, WorkName: "漢検 35分"},
			reading:      &entrytime.Reading{Minutes: 35, WorkName: "漢検", Expression: "35分"},
			wantWorkName: "漢検",
			wantMinutes:  35,
			wantReplies: []string{
				"@テストユーザー さんが作業を始めました🔥（作業内容：\"漢検\"、最大35分、1番席）終わるときは「!out」で退室できます🚪" +
					"「35分」を作業時間として読み取りました⏱️ 違うときは「!change min 120」と入力してください",
			},
		},
		{
			name:         "再入室では退室方法を付けず時間の直し方を知らせる",
			lastEntered:  time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC),
			option:       utils.MinWorkOrderOption{IsWorkNameSet: true, WorkName: "漢検 35分"},
			reading:      &entrytime.Reading{Minutes: 35, WorkName: "漢検", Expression: "35分"},
			wantWorkName: "漢検",
			wantMinutes:  35,
			wantReplies: []string{
				"@テストユーザー さんが作業を始めました🔥（作業内容：\"漢検\"、最大35分、1番席）" +
					"「35分」を作業時間として読み取りました⏱️ 違うときは「!change min 120」と入力してください",
			},
		},
		{
			name:           "直し方には本人の既定の時間を入れ、時間だけなら作業名は空にする",
			userDefaultMin: 90,
			option:         utils.MinWorkOrderOption{IsWorkNameSet: true, WorkName: "35分"},
			reading:        &entrytime.Reading{Minutes: 35, WorkName: "", Expression: "35分"},
			wantWorkName:   "",
			wantMinutes:    35,
			wantReplies: []string{
				"@テストユーザー さんが作業を始めました🔥（最大35分、1番席）終わるときは「!out」で退室できます🚪" +
					"「35分」を作業時間として読み取りました⏱️ 違うときは「!change min 90」と入力してください",
			},
		},
		{
			name:         "表示名が100文字でも、宛名を付けた2通目が1通に収まる",
			displayName:  strings.Repeat("名", 100),
			option:       utils.MinWorkOrderOption{IsWorkNameSet: true, WorkName: "漢検の過去問と単語の暗記 1時間35分"},
			reading:      &entrytime.Reading{Minutes: 95, WorkName: "漢検の過去問と単語の暗記", Expression: "1時間35分"},
			wantWorkName: "漢検の過去問と単語の暗記",
			wantMinutes:  95,
			wantReplies: []string{
				"@" + strings.Repeat("名", 100) + " さんが作業を始めました🔥（作業内容：\"漢検の過去問と単語の暗記\"、最大95分、1番席）終わるときは「!out」で退室できます🚪",
				"@" + strings.Repeat("名", 100) + " さん、「1時間35分」を作業時間として読み取りました⏱️ 違うときは「!change min 120」と入力してください",
			},
		},
		{
			name:         "既定の時間と同じなら、作業名を変えず案内もしない",
			option:       utils.MinWorkOrderOption{IsWorkNameSet: true, WorkName: "漢検 2時間"},
			reading:      &entrytime.Reading{Minutes: 120, WorkName: "漢検", Expression: "2時間"},
			wantWorkName: "漢検 2時間",
			wantMinutes:  120,
			wantReplies:  []string{"@テストユーザー さんが作業を始めました🔥（作業内容：\"漢検 2時間\"、最大120分、1番席）終わるときは「!out」で退室できます🚪"},
		},
		{
			name:         "min の指定があるときは、指定のほうを使う",
			option:       utils.MinWorkOrderOption{IsWorkNameSet: true, WorkName: "漢検 35分", IsDurationMinSet: true, DurationMin: 60},
			reading:      &entrytime.Reading{Minutes: 35, WorkName: "漢検", Expression: "35分"},
			wantWorkName: "漢検 35分",
			wantMinutes:  60,
			wantReplies:  []string{"@テストユーザー さんが作業を始めました🔥（作業内容：\"漢検 35分\"、最大60分、1番席）終わるときは「!out」で退室できます🚪"},
		},
		{
			name:         "読み取りがなければ、今までどおり入室する",
			option:       utils.MinWorkOrderOption{IsWorkNameSet: true, WorkName: "漢検 35分"},
			wantWorkName: "漢検 35分",
			wantMinutes:  120,
			wantReplies:  []string{"@テストユーザー さんが作業を始めました🔥（作業内容：\"漢検 35分\"、最大120分、1番席）終わるときは「!out」で退室できます🚪"},
		},
		{
			name:         "読み取りがなければ、1通に収まらない返信でも空の返信を足さない",
			option:       utils.MinWorkOrderOption{IsWorkNameSet: true, WorkName: veryLongName},
			wantWorkName: veryLongName,
			wantMinutes:  120,
			wantReplies: []string{
				string([]rune(veryLongReply)[:youtubebot.MaxLiveChatMessageLength]),
				string([]rune(veryLongReply)[youtubebot.MaxLiveChatMessageLength:]),
				"@テストユーザー さん、終わるときは「!out」で退室できます🚪",
			},
		},
	}
	// 初回案内を連結すると順に200、201、203、211文字。機械的に分割すると末尾や !out が欠ける。
	for _, n := range []int{137, 138, 140, 148} {
		work := strings.Repeat("簿", n) + "と漢検"
		start := "@テストユーザー さんが作業を始めました🔥（作業内容：\"" + work + "\"、最大35分、1番席）"
		const hint = "終わるときは「!out」で退室できます🚪"
		const correction = "「35分」を作業時間として読み取りました⏱️ 違うときは「!change min 120」と入力してください"
		want := []string{start, "@テストユーザー さん、" + hint + correction}
		if n == 137 {
			want = []string{start + hint, "@テストユーザー さん、" + correction}
		}
		tests = append(tests, testCase{
			name:         fmt.Sprintf("作業名の先頭が%d文字でも退室方法と時間の直し方を途中で切らない", n),
			option:       utils.MinWorkOrderOption{IsWorkNameSet: true, WorkName: work + " 35分"},
			reading:      &entrytime.Reading{Minutes: 35, WorkName: work, Expression: "35分"},
			wantWorkName: work, wantMinutes: 35, wantReplies: want,
		})
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctrl := gomock.NewController(t)
			app, mockDB, replies := newTimeReadingTestApp(t, ctrl, repository.UserDoc{IsContinuousActive: true, DefaultStudyMin: tt.userDefaultMin, LastEntered: tt.lastEntered})
			mockDB.EXPECT().ReadSeatWithUserID(gomock.Any(), gomock.Any(), app.ProcessedUserID, gomock.Any()).
				Return(repository.SeatDoc{}, status.Error(codes.NotFound, "")).AnyTimes()
			mockDB.EXPECT().ReadSeat(gomock.Any(), gomock.Any(), 1, false).Return(repository.SeatDoc{}, status.Error(codes.NotFound, "")).AnyTimes()
			mockDB.EXPECT().ReadSeatLimitsWHITEListWithSeatIDAndUserID(gomock.Any(), 1, app.ProcessedUserID, false).
				Return([]repository.SeatLimitDoc{{SeatID: 1, UserID: app.ProcessedUserID, Until: app.currentTime().Add(time.Hour)}}, nil).AnyTimes()
			mockDB.EXPECT().ReadSeatLimitsBLACKListWithSeatIDAndUserID(gomock.Any(), 1, app.ProcessedUserID, false).Return(nil, nil).AnyTimes()
			mockDB.EXPECT().UpdateUserLastEnteredDate(gomock.Any(), app.ProcessedUserID, gomock.Any()).Return(nil).AnyTimes()
			mockDB.EXPECT().UpdateUserIsContinuousActiveAndCurrentActivityStateStarted(gomock.Any(), gomock.Any(), app.ProcessedUserID, true, gomock.Any()).Return(nil).AnyTimes()
			mockDB.EXPECT().CreateUserActivityDoc(gomock.Any(), gomock.Any(), gomock.Any()).Return(nil).AnyTimes()
			if tt.displayName != "" {
				app.ProcessedUserDisplayName = tt.displayName
			}
			var created []repository.SeatDoc
			mockDB.EXPECT().CreateSeat(gomock.Any(), gomock.Any(), false).DoAndReturn(func(_ *firestore.Transaction, seat repository.SeatDoc, _ bool) error {
				created = append(created, seat)
				return nil
			}).AnyTimes()
			option := utils.InOption{IsSeatIDSet: true, SeatID: 1, MinWorkOrderOption: &tt.option}
			before := tt.option

			require.NoError(t, app.enterOrMoveSeat(context.Background(), &option, nil, tt.reading))

			// トランザクションは2回試行される。前の試行の差し替えや案内を持ち越さない。
			require.Len(t, created, 2)
			for _, seat := range created {
				assert.Equal(t, tt.wantWorkName, seat.WorkName)
				assert.Equal(t, time.Duration(tt.wantMinutes)*time.Minute, seat.Until.Sub(seat.EnteredAt))
			}
			assert.Equal(t, tt.wantReplies, *replies)
			for _, reply := range *replies {
				assert.LessOrEqual(t, utf8.RuneCountInString(reply), youtubebot.MaxLiveChatMessageLength)
			}
			assert.Equal(t, before, tt.option, "呼び出し元のオプションを書き換えない")
		})
	}
}

// AI を待つ間に席に座っていた場合は、同じ席で時間を入室時刻から数えて早く退室させないよう、読み取りを使わない。
func TestEnterOrMoveSeat_TimeReadingIsIgnoredWhenAlreadySeated(t *testing.T) {
	ctrl := gomock.NewController(t)
	app, mockDB, replies := newTimeReadingTestApp(t, ctrl, repository.UserDoc{IsContinuousActive: true})
	now := app.currentTime()
	until := now.Add(70 * time.Minute)
	seat := repository.SeatDoc{
		SeatID: 1, UserID: app.ProcessedUserID, SessionID: "session", WorkName: "簿記", State: repository.WorkState,
		EnteredAt: now.Add(-50 * time.Minute), CurrentStateStartedAt: now.Add(-50 * time.Minute),
		CurrentSegmentStartedAt: now.Add(-50 * time.Minute), Until: until, CurrentStateUntil: until,
	}
	mockDB.EXPECT().ReadSeatWithUserID(gomock.Any(), gomock.Any(), app.ProcessedUserID, false).Return(seat, nil).AnyTimes()
	mockDB.EXPECT().ReadSeatWithUserID(gomock.Any(), gomock.Any(), app.ProcessedUserID, true).
		Return(repository.SeatDoc{}, status.Error(codes.NotFound, "")).AnyTimes()
	mockDB.EXPECT().CreateWorkSegmentDoc(gomock.Any(), gomock.Any(), gomock.Any()).Return(nil).AnyTimes()
	var updated repository.SeatDoc
	mockDB.EXPECT().UpdateSeat(gomock.Any(), gomock.Any(), gomock.Any(), false).
		DoAndReturn(func(_ context.Context, _ *firestore.Transaction, seat repository.SeatDoc, _ bool) error {
			updated = seat
			return nil
		}).AnyTimes()
	option := utils.InOption{MinWorkOrderOption: &utils.MinWorkOrderOption{IsWorkNameSet: true, WorkName: "漢検 35分"}}

	require.NoError(t, app.enterOrMoveSeat(context.Background(), &option, nil, &entrytime.Reading{Minutes: 35, WorkName: "漢検", Expression: "35分"}))

	assert.Equal(t, "漢検 35分", updated.WorkName)
	assert.Equal(t, until, updated.Until)
	require.Len(t, *replies, 1)
	assert.NotContains(t, (*replies)[0], "読み取りました")
}

// newTimeReadingTestApp は、トランザクションを2回試行し、返信を記録する WorkspaceApp を作る。
func newTimeReadingTestApp(t *testing.T, ctrl *gomock.Controller, user repository.UserDoc) (*WorkspaceApp, *mock_repository.MockRepository, *[]string) {
	t.Helper()
	require.NoError(t, i18n.LoadLocaleFolderFS())
	fixedNow := time.Date(2026, time.January, 1, 10, 0, 0, 0, timeutil.JapanLocation())
	constants := repository.ConstantsConfigDoc{MaxSeats: 10, MemberMaxSeats: 10, MinWorkTimeMin: 5, MaxWorkTimeMin: 360, DefaultWorkTimeMin: 120, RecentRangeMin: 180, RecentThresholdMin: 60}

	mockDB := mock_repository.NewMockRepository(ctrl)
	mockDB.EXPECT().FirestoreClient().Return(retryingDBClient(ctrl, 2, nil)).AnyTimes()
	mockDB.EXPECT().ReadSystemConstantsConfig(gomock.Any(), gomock.Any()).Return(constants, nil).AnyTimes()
	mockDB.EXPECT().ReadUser(gomock.Any(), gomock.Any(), "test-user").Return(user, nil).AnyTimes()

	var replies []string
	// PostMessage の自動分割を通した後の、実際の投稿単位で検証する。
	service, err := youtube.NewService(t.Context(), option.WithHTTPClient(&http.Client{
		Transport: entryPostTransport(func(req *http.Request) (*http.Response, error) {
			defer func() { assert.NoError(t, req.Body.Close()) }()
			var post youtube.LiveChatMessage
			if err := json.NewDecoder(req.Body).Decode(&post); err != nil {
				return nil, fmt.Errorf("decode live chat post: %w", err)
			}
			replies = append(replies, post.Snippet.TextMessageDetails.MessageText)
			return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader("{}"))}, nil
		}),
	}))
	require.NoError(t, err)
	bot := &youtubebot.YoutubeLiveChatBot{LiveChatID: "test", BotYoutubeService: service}

	return &WorkspaceApp{
		Configs:                  &Configs{Constants: constants},
		Repository:               mockDB,
		LiveChatBot:              bot,
		alertOwnerBot:            moderatorbot.DummyMessageBot{},
		ProcessedUserID:          "test-user",
		ProcessedUserDisplayName: "テストユーザー",
		nowFunc:                  func() time.Time { return fixedNow },
	}, mockDB, &replies
}

type entryPostTransport func(*http.Request) (*http.Response, error)

func (f entryPostTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}
