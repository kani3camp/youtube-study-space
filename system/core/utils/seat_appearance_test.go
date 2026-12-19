package utils

import (
	"strconv"
	"testing"

	"github.com/stretchr/testify/assert"

	"app.modules/core/repository"
)

func TestGetSeatAppearance(t *testing.T) {
	tests := []struct {
		name          string
		totalStudySec int
		favoriteColor string
		expected      repository.SeatAppearance
	}{
		{
			name:          "累計時間の色だけが決まり、ランクは固定値になる",
			totalStudySec: 3600 * 3,
			expected: repository.SeatAppearance{
				SchemaVersion: SeatAppearanceSchemaVersion,
				TopBarColor:   ColorHours0To5,
				Rank:          1,
				RankVisible:   false,
				NumStars:      0,
			},
		},
		{
			name:          "1000時間を超えるとお気に入りの色と星になる",
			totalStudySec: 3600 * 1001,
			favoriteColor: "#123456",
			expected: repository.SeatAppearance{
				SchemaVersion: SeatAppearanceSchemaVersion,
				TopBarColor:   "#123456",
				Rank:          1,
				RankVisible:   false,
				NumStars:      1,
			},
		},
		{
			name:          "1000時間未満ではお気に入りの色は使えない",
			totalStudySec: 3600 * 999,
			favoriteColor: "#FF00FF",
			expected: repository.SeatAppearance{
				SchemaVersion: SeatAppearanceSchemaVersion,
				TopBarColor:   ColorHours700To1000,
				Rank:          1,
				RankVisible:   false,
				NumStars:      0,
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result, err := GetSeatAppearance(tt.totalStudySec, tt.favoriteColor)
			assert.NoError(t, err)
			assert.Equal(t, tt.expected, result)
		})
	}
}

func TestGetSeatAppearanceRejectsNegativeStudyTime(t *testing.T) {
	_, err := GetSeatAppearance(-3600, "")
	assert.Error(t, err)
}

func TestCanUseFavoriteColor(t *testing.T) {
	tests := []struct {
		hours    int
		expected bool
	}{
		{hours: 0, expected: false},
		{hours: 999, expected: false},
		{hours: 1000, expected: true},
		{hours: 1001, expected: true},
	}
	for _, tt := range tests {
		t.Run(strconv.Itoa(tt.hours), func(t *testing.T) {
			assert.Equal(t, tt.expected, CanUseFavoriteColor(3600*tt.hours))
		})
	}
}

func TestTotalStudySecToNumStars(t *testing.T) {
	tests := []struct {
		hours int
		stars int
	}{
		{hours: 0, stars: 0},
		{hours: 999, stars: 0},
		{hours: 1000, stars: 1},
		{hours: 1999, stars: 1},
		{hours: 2000, stars: 2},
	}
	for _, tt := range tests {
		t.Run(strconv.Itoa(tt.hours), func(t *testing.T) {
			assert.Equal(t, tt.stars, TotalStudySecToNumStars(3600*tt.hours))
		})
	}
}

func TestTotalStudyHoursToColorCodeBoundaries(t *testing.T) {
	tests := []struct {
		hours    int
		expected string
	}{
		{0, ColorHours0To5},
		{4, ColorHours0To5},
		{5, ColorHours5To10},
		{10, ColorHours10To20},
		{20, ColorHours20To30},
		{30, ColorHours30To50},
		{50, ColorHours50To70},
		{70, ColorHours70To100},
		{100, ColorHours100To150},
		{150, ColorHours150To200},
		{200, ColorHours200To300},
		{300, ColorHours300To400},
		{400, ColorHours400To500},
		{500, ColorHours500To700},
		{700, ColorHours700To1000},
		{1000, ColorHoursFrom1000},
	}
	for _, tt := range tests {
		t.Run(strconv.Itoa(tt.hours), func(t *testing.T) {
			actual, err := TotalStudyHoursToColorCode(tt.hours)
			assert.NoError(t, err)
			assert.Equal(t, tt.expected, actual)
		})
	}

	_, err := TotalStudyHoursToColorCode(-1)
	assert.Error(t, err)
}

func TestTotalStudySecToColorCode(t *testing.T) {
	actual, err := TotalStudySecToColorCode(3600 * 1001)
	assert.NoError(t, err)
	assert.Equal(t, ColorHoursFrom1000, actual)

	_, err = TotalStudySecToColorCode(-3600)
	assert.Error(t, err)
}

func TestIsIncludedInColorNames(t *testing.T) {
	assert.True(t, IsIncludedInColorNames(ColorName0To5))
	assert.True(t, IsIncludedInColorNames(ColorNameFrom1000))
	assert.False(t, IsIncludedInColorNames(""))
	assert.False(t, IsIncludedInColorNames("RandomColor"))
}

func TestColorNameToColorCode(t *testing.T) {
	assert.Equal(t, ColorHours0To5, ColorNameToColorCode(ColorName0To5))
	assert.Equal(t, ColorHours5To10, ColorNameToColorCode(ColorName5To10))
	assert.Equal(t, ColorHoursFrom1000, ColorNameToColorCode(ColorNameFrom1000))
	assert.Equal(t, "", ColorNameToColorCode("InvalidColor"))
}

func TestColorCodeToColorName(t *testing.T) {
	assert.Equal(t, ColorName0To5, ColorCodeToColorName(ColorHours0To5))
	assert.Equal(t, ColorNameFrom1000, ColorCodeToColorName(ColorHoursFrom1000))
	assert.Equal(t, "不明", ColorCodeToColorName("#123456"))
}
