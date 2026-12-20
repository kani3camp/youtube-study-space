package entrytime

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	testMinMinutes = 5
	testMaxMinutes = 360
)

func TestDetect_ReadsOneDuration(t *testing.T) {
	tests := []struct {
		workName       string
		wantExpression string
		wantMinutes    int
	}{
		{"漢検 35分", "35分", 35},
		{"漢検35分間だけ", "35分間", 35},
		{"2時間半 簿記の仕訳", "2時間半", 150},
		{"簿記 2時間 15分", "2時間 15分", 135},
		{"簿記 1.5時間", "1.5時間", 90},
		{"簿記　２５分", "25分", 25},
		{"簿記 2時間目標", "2時間", 120},
		{"essay 1h20m", "1h20m", 80},
		{"essay for 1 hour and 10 minutes", "1 hour and 10 minutes", 70},
		{"Essay 40 MINS", "40 MINS", 40},
		{"essay 55m", "55m", 55},
		{"한자 1시간 반", "1시간 반", 90},
		{"한자 35분", "35분", 35},
		{"會計 1個半小時", "1個半小時", 90},
		{"會計 半個小時", "半個小時", 30},
		{"會計 35分鐘", "35分鐘", 35},
		{"35分", "35分", 35},
		{"資格の勉強 30分", "30分", 30},
		{"英語の長文 30分", "30分", 30},
		{"1.5時間 数学", "1.5時間", 90},
	}
	for _, tt := range tests {
		t.Run(tt.workName, func(t *testing.T) {
			c, ok := Detect(tt.workName, testMinMinutes, testMaxMinutes)
			require.True(t, ok)
			assert.Equal(t, tt.wantExpression, c.Expression)
			assert.Equal(t, tt.wantMinutes, c.Minutes)
		})
	}
}

func TestDetect_LeavesOtherWorkNamesAlone(t *testing.T) {
	tests := []struct {
		name     string
		workName string
	}{
		{"no_time", "簿記の仕訳"},
		{"plain_number", "簿記 2級"},
		{"period_of_a_timetable", "2時間目の小テスト"},
		{"ago", "40分前の続き"},
		{"clock_time", "8時40分から簿記"},
		{"clock_time_with_space", "8시 40분 한자"},
		{"fraction", "4分の1の計算"},
		{"metres", "水泳 12m"},
		{"two_durations", "簿記 25分 漢検 25分"},
		{"below_the_minimum", "簿記 4分"},
		{"above_the_maximum", "簿記 7時間"},
		{"huge_number", "簿記 " + strings.Repeat("9", 6) + "時間"},
		{"empty", ""},
		{"mention", "@someone と簿記 25分"},
		{"url", "example.com を読む 25分"},
		{"idn_label_ending_with_a_combining_mark", "हिन्दी.com を読む 25分"},
		{"idn_tld_with_a_combining_mark", "例え.भारत を読む 25分"},
		{"idn_with_a_tone_mark", "ที่.ไทย 25分"},
		{"idn_label_ending_with_a_geresh", "אב׳.com 25分"},
		{"idn_with_an_ideographic_full_stop", "ตัวอย่าง。ไทย 25分"},
		{"japanese_tld_followed_by_text", "例え。コムを読む 25分"},
		{"name_outside_the_public_suffix_list", "nas.local/資料を見る 25分"},
		{"internal_name", "wiki.internal/研修資料を読む 25分"},
		{"new_tld", "x.web 25分"},
		{"tld_followed_by_a_particle", "例え.みんなの資料を読む 25分"},
		{"tld_followed_by_a_hyphen", "example.com-資料を読む 25分"},
		{"ordinary_sentence_with_a_joined_period", "英語の長文。数学も 25分"},
		{"chapter_and_section", "第3章.練習問題 25分"},
		{"short_ipv4_address", "10.0.0.1 の設定 25分"},
		{"ipv6_loopback", "::1 を見る 25分"},
		{"ipv6_link_local", "fe80::1 の設定 25分"},
		{"host_with_a_port", "localhost:8080 を開く 25分"},
		{"clock_time_with_a_colon", "10:30まで 簿記 25分"},
		{"unc_path", `\\study-nas\materials 25分`},
		{"path", "nas/share 25分"},
		{"slash_between_subjects", "数学/英語 25分"},
		{"unc_path_with_yen_signs", "¥¥study-nas¥materials 25分"},
		{"lookalike_dot", "例え\u2024com を読む 25分"},
		{"long_digits", "090-1234-5678 25分"},
		{"too_long", strings.Repeat("あ", maxWorkNameRunes) + "25分"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, ok := Detect(tt.workName, testMinMinutes, testMaxMinutes)
			assert.False(t, ok)
		})
	}
}

func TestDetect_AcceptsOnlyDurationsWithinTheGivenRange(t *testing.T) {
	for workName, want := range map[string]bool{"簿記 9分": false, "簿記 10分": true, "簿記 50分": true, "簿記 51分": false} {
		_, ok := Detect(workName, 10, 50)
		assert.Equal(t, want, ok, workName)
	}
}
