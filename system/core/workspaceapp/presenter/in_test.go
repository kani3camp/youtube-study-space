package presenter_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"app.modules/core/i18n"
	"app.modules/core/workspaceapp/presenter"
	"app.modules/core/workspaceapp/usecase"
)

func useLanguage(t *testing.T, lang i18n.Language) {
	t.Helper()
	require.NoError(t, i18n.LoadLocaleFolderFS())
	i18n.SetDefaultLanguage(lang)
	i18n.SetDefaultFallback(i18n.LanguageJA)
	t.Cleanup(func() { i18n.SetDefaultLanguage(i18n.LanguageJA) })
}

func TestBuildInMessage_SeatEntered(t *testing.T) {
	tests := []struct {
		name     string
		lang     i18n.Language
		event    usecase.SeatEntered
		expected string
	}{
		{
			name:     "ja 作業名あり",
			lang:     i18n.LanguageJA,
			event:    usecase.SeatEntered{SeatID: 1, WorkName: "英語", UntilExitMin: 100},
			expected: "@太郎 さんが作業を始めました🔥（作業内容：\"英語\"、最大100分、1番席）",
		},
		{
			name:     "ja 作業名なし",
			lang:     i18n.LanguageJA,
			event:    usecase.SeatEntered{SeatID: 1, WorkName: "", UntilExitMin: 100},
			expected: "@太郎 さんが作業を始めました🔥（最大100分、1番席）",
		},
		{
			name:     "ja 空白だけの作業名は作業名なしと同じ",
			lang:     i18n.LanguageJA,
			event:    usecase.SeatEntered{SeatID: 2, IsMemberSeat: true, WorkName: " 　 ", UntilExitMin: 30},
			expected: "@太郎 さんが作業を始めました🔥（最大30分、VIP2番席）",
		},
		{
			name:     "ja VIP席・作業名あり",
			lang:     i18n.LanguageJA,
			event:    usecase.SeatEntered{SeatID: 2, IsMemberSeat: true, WorkName: "英語", UntilExitMin: 30},
			expected: "@太郎 さんが作業を始めました🔥（作業内容：\"英語\"、最大30分、VIP2番席）",
		},
		{
			name:     "ko 作業名あり",
			lang:     i18n.LanguageKO,
			event:    usecase.SeatEntered{SeatID: 1, WorkName: "영어", UntilExitMin: 100},
			expected: "@太郎 님이 작업을 시작했습니다🔥（작업 내용: \"영어\"、최대 100분, 1번 좌석）",
		},
		{
			name:     "ko 作業名なし",
			lang:     i18n.LanguageKO,
			event:    usecase.SeatEntered{SeatID: 1, WorkName: "", UntilExitMin: 100},
			expected: "@太郎 님이 작업을 시작했습니다🔥（최대 100분, 1번 좌석）",
		},
		{
			name:     "ja 初めての入室",
			lang:     i18n.LanguageJA,
			event:    usecase.SeatEntered{SeatID: 1, WorkName: "英語", UntilExitMin: 100, IsFirstEntry: true},
			expected: "@太郎 さんが作業を始めました🔥（作業内容：\"英語\"、最大100分、1番席）終わるときは「!out」で退室できます🚪",
		},
		{
			name:     "ko 初めての入室",
			lang:     i18n.LanguageKO,
			event:    usecase.SeatEntered{SeatID: 1, WorkName: "", UntilExitMin: 100, IsFirstEntry: true},
			expected: "@太郎 님이 작업을 시작했습니다🔥（최대 100분, 1번 좌석）작업을 마칠 때는 「!out」 명령어로 퇴장할 수 있습니다🚪",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			useLanguage(t, tt.lang)
			got, hint := presenter.BuildInMessage(usecase.Result{Events: []usecase.Event{tt.event}}, "太郎")
			assert.Equal(t, tt.expected, got+hint)
		})
	}
}

// 初めての入室の一言は、同時に受け付けた注文の返信より後ろ（返信の末尾）に置く。
func TestBuildInMessage_FirstEntryHintFollowsOrder(t *testing.T) {
	useLanguage(t, i18n.LanguageJA)
	got, hint := presenter.BuildInMessage(usecase.Result{Events: []usecase.Event{
		usecase.MenuOrdered{MenuName: "紅茶", CountAfter: 1},
		usecase.SeatEntered{SeatID: 1, UntilExitMin: 100, IsFirstEntry: true},
	}}, "太郎")
	assert.Equal(t, "@太郎 さんが作業を始めました🔥（最大100分、1番席）紅茶の注文を受け付けました🍽（本日1回目）終わるときは「!out」で退室できます🚪", got+hint)
}

func TestBuildInMessage_SeatMoved(t *testing.T) {
	moved := func(from, to int, fromVIP, toVIP bool, workName string) usecase.SeatMoved {
		return usecase.SeatMoved{
			FromSeatID: from, FromIsMemberSeat: fromVIP,
			ToSeatID: to, ToIsMemberSeat: toVIP,
			WorkName:      workName,
			WorkedTimeSec: 45 * 60,
			UntilExitMin:  120,
		}
	}
	// 席移動の返信には、ランクポイントの文言（RP）を含めない。
	tests := []struct {
		name     string
		lang     i18n.Language
		event    usecase.SeatMoved
		expected string
	}{
		{
			name:     "ja 作業名あり",
			lang:     i18n.LanguageJA,
			event:    moved(3, 8, false, false, "英語"),
			expected: "@太郎 さんが席を移動しました🚶 3→8番席「英語」+45分（あと120分で自動退室）",
		},
		{
			name:     "ja 作業名なし",
			lang:     i18n.LanguageJA,
			event:    moved(3, 8, false, false, ""),
			expected: "@太郎 さんが席を移動しました🚶 3→8番席 +45分（あと120分で自動退室）",
		},
		{
			name:     "ja 通常席からVIP席",
			lang:     i18n.LanguageJA,
			event:    moved(3, 1, false, true, "英語"),
			expected: "@太郎 さんが席を移動しました🚶 3→VIP1番席「英語」+45分（あと120分で自動退室）",
		},
		{
			name:     "ja VIP席から通常席・作業名なし",
			lang:     i18n.LanguageJA,
			event:    moved(2, 5, true, false, ""),
			expected: "@太郎 さんが席を移動しました🚶 VIP2→5番席 +45分（あと120分で自動退室）",
		},
		{
			name:     "ja 空白だけの作業名は作業名なしと同じ",
			lang:     i18n.LanguageJA,
			event:    moved(3, 8, false, false, "　 "),
			expected: "@太郎 さんが席を移動しました🚶 3→8番席 +45分（あと120分で自動退室）",
		},
		{
			name:     "ko 作業名あり",
			lang:     i18n.LanguageKO,
			event:    moved(3, 8, false, false, "영어"),
			expected: "@太郎 님이 좌석을 이동하였습니다🚶 3→8번 좌석 \"영어\" +45분（120분 후 자동 퇴장）",
		},
		{
			name:     "ko 作業名なし",
			lang:     i18n.LanguageKO,
			event:    moved(3, 8, false, false, ""),
			expected: "@太郎 님이 좌석을 이동하였습니다🚶 3→8번 좌석 +45분（120분 후 자동 퇴장）",
		},
		{
			name:     "ko VIP席から通常席・作業名あり",
			lang:     i18n.LanguageKO,
			event:    moved(2, 5, true, false, "영어"),
			expected: "@太郎 님이 좌석을 이동하였습니다🚶 VIP2→5번 좌석 \"영어\" +45분（120분 후 자동 퇴장）",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			useLanguage(t, tt.lang)
			got, hint := presenter.BuildInMessage(usecase.Result{Events: []usecase.Event{tt.event}}, "太郎")
			assert.Equal(t, tt.expected, got+hint)
			assert.NotContains(t, got, "RP")
		})
	}
}
