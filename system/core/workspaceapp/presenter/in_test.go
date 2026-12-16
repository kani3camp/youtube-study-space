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
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			useLanguage(t, tt.lang)
			got := presenter.BuildInMessage(usecase.Result{Events: []usecase.Event{tt.event}}, "太郎")
			assert.Equal(t, tt.expected, got)
		})
	}
}

func TestBuildInMessage_SeatMoved(t *testing.T) {
	moved := func(from, to int, fromVIP, toVIP bool, workName string, rp int, rankVisible bool) usecase.SeatMoved {
		return usecase.SeatMoved{
			FromSeatID: from, FromIsMemberSeat: fromVIP,
			ToSeatID: to, ToIsMemberSeat: toVIP,
			WorkName:      workName,
			WorkedTimeSec: 45 * 60,
			AddedRP:       rp,
			RankVisible:   rankVisible,
			UntilExitMin:  120,
		}
	}
	tests := []struct {
		name     string
		lang     i18n.Language
		event    usecase.SeatMoved
		expected string
	}{
		{
			name:     "ja 作業名あり・RPなし",
			lang:     i18n.LanguageJA,
			event:    moved(3, 8, false, false, "英語", 0, true),
			expected: "@太郎 さんが席を移動しました🚶 3→8番席「英語」+45分（あと120分で自動退室）",
		},
		{
			name:     "ja 作業名なし・RPなし",
			lang:     i18n.LanguageJA,
			event:    moved(3, 8, false, false, "", 0, true),
			expected: "@太郎 さんが席を移動しました🚶 3→8番席 +45分（あと120分で自動退室）",
		},
		{
			name:     "ja 作業名あり・RPあり",
			lang:     i18n.LanguageJA,
			event:    moved(3, 8, false, false, "英語", 10, true),
			expected: "@太郎 さんが席を移動しました🚶 3→8番席「英語」+45分（+ 10 RP✨）（あと120分で自動退室）",
		},
		{
			name:     "ja 作業名なし・RPあり",
			lang:     i18n.LanguageJA,
			event:    moved(3, 8, false, false, "", 10, true),
			expected: "@太郎 さんが席を移動しました🚶 3→8番席 +45分（+ 10 RP✨）（あと120分で自動退室）",
		},
		{
			name:     "ja RPが非表示の利用者にはRPを出さない",
			lang:     i18n.LanguageJA,
			event:    moved(3, 8, false, false, "英語", 10, false),
			expected: "@太郎 さんが席を移動しました🚶 3→8番席「英語」+45分（あと120分で自動退室）",
		},
		{
			name:     "ja 通常席からVIP席",
			lang:     i18n.LanguageJA,
			event:    moved(3, 1, false, true, "英語", 0, true),
			expected: "@太郎 さんが席を移動しました🚶 3→VIP1番席「英語」+45分（あと120分で自動退室）",
		},
		{
			name:     "ja VIP席から通常席・作業名なし",
			lang:     i18n.LanguageJA,
			event:    moved(2, 5, true, false, "", 10, true),
			expected: "@太郎 さんが席を移動しました🚶 VIP2→5番席 +45分（+ 10 RP✨）（あと120分で自動退室）",
		},
		{
			name:     "ja 空白だけの作業名は作業名なしと同じ",
			lang:     i18n.LanguageJA,
			event:    moved(3, 8, false, false, "　 ", 0, true),
			expected: "@太郎 さんが席を移動しました🚶 3→8番席 +45分（あと120分で自動退室）",
		},
		{
			name:     "ko 作業名あり・RPなし",
			lang:     i18n.LanguageKO,
			event:    moved(3, 8, false, false, "영어", 0, true),
			expected: "@太郎 님이 좌석을 이동하였습니다🚶 3→8번 좌석 \"영어\" +45분（120분 후 자동 퇴장）",
		},
		{
			name:     "ko 作業名なし・RPあり",
			lang:     i18n.LanguageKO,
			event:    moved(3, 8, false, false, "", 10, true),
			expected: "@太郎 님이 좌석을 이동하였습니다🚶 3→8번 좌석 +45분（+ 10 RP✨）（120분 후 자동 퇴장）",
		},
		{
			name:     "ko VIP席から通常席・作業名あり・RPあり",
			lang:     i18n.LanguageKO,
			event:    moved(2, 5, true, false, "영어", 10, true),
			expected: "@太郎 님이 좌석을 이동하였습니다🚶 VIP2→5번 좌석 \"영어\" +45분（+ 10 RP✨）（120분 후 자동 퇴장）",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			useLanguage(t, tt.lang)
			got := presenter.BuildInMessage(usecase.Result{Events: []usecase.Event{tt.event}}, "太郎")
			assert.Equal(t, tt.expected, got)
		})
	}
}
