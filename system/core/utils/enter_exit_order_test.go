package utils

import (
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"app.modules/core/repository"
	"app.modules/core/timeutil"
)

func TestOrderEnterExitActivities(t *testing.T) {
	noon := time.Date(2026, 10, 24, 12, 0, 0, 0, timeutil.JapanLocation())
	const notAsked = "notAsked"

	// 入室と退室は、正午からの分で表す。want は「入」「退」の順。
	for _, tt := range []struct {
		name          string
		enters, exits []int
		seatedNow     string // 現在の席を調べるときの答え
		want          string
	}{
		{"活動なし", nil, nil, notAsked, ""},
		{"時刻がすべて違う", []int{0, 20}, []int{10, 30}, notAsked, "入退入退"},
		{"窓の前から座っていた", []int{20}, []int{10, 30}, notAsked, "退入退"},
		{"退室と同じ時刻に再入室", []int{0, 10}, []int{10}, notAsked, "入退入"},
		{"入室と同じ時刻に退室", []int{0, 10}, []int{5, 10}, notAsked, "入退入退"},
		{"同じ時刻に2往復して座っている", []int{0, 10, 10}, []int{10, 10}, notAsked, "入退入退入"},
		{"同じ時刻に2往復して退室している", []int{10, 10}, []int{10, 10}, "no", "入退入退"},
		{"窓の先頭が同じ時刻で、後の退室から座っていたと分かる", []int{0}, []int{0, 10}, notAsked, "退入退"},
		{"窓の先頭が同じ時刻で、後の入室から座っていないと分かる", []int{0, 10}, []int{0}, notAsked, "入退入"},
		{"同じ時刻だけで、いま座っている", []int{0}, []int{0}, "yes", "退入"},
		{"同じ時刻だけで、いま座っていない", []int{0, 10}, []int{0, 10}, "no", "入退入退"},
		{"入室が続く", []int{0, 10}, nil, notAsked, "不整合"},
		{"退室が続く", nil, []int{0, 10}, notAsked, "不整合"},
		{"同じ時刻に入室が2件", []int{0, 0}, nil, notAsked, "不整合"},
		{"同じ時刻に入室が2件多い", []int{0, 0, 0}, []int{0}, notAsked, "不整合"},
		{"同じ時刻の往復を挟んで入室が続く", []int{0, 10, 20}, []int{10}, notAsked, "不整合"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			docs := func(activityType repository.UserActivityType, minutes []int) []repository.UserActivityDoc {
				var docs []repository.UserActivityDoc
				for _, minute := range minutes {
					docs = append(docs, repository.UserActivityDoc{ActivityType: activityType, TakenAt: noon.Add(time.Duration(minute) * time.Minute)})
				}
				return docs
			}

			ordered, err := OrderEnterExitActivities(docs(repository.EnterRoomActivity, tt.enters), docs(repository.ExitRoomActivity, tt.exits), func() (bool, error) {
				require.NotEqual(t, notAsked, tt.seatedNow, "活動だけで決まるのに、現在の席を調べている")
				return tt.seatedNow == "yes", nil
			})

			if tt.want == "不整合" {
				require.ErrorIs(t, err, ErrEnterExitNotAlternating)
				return
			}
			require.NoError(t, err)
			got := ""
			for i, activity := range ordered {
				if activity.ActivityType == repository.EnterRoomActivity {
					got += "入"
				} else {
					got += "退"
				}
				if i > 0 {
					assert.False(t, activity.TakenAt.Before(ordered[i-1].TakenAt))
				}
			}
			assert.Equal(t, tt.want, got)
		})
	}

	t.Run("現在の席を調べられなければ、そのエラーを返す", func(t *testing.T) {
		errRead := errors.New("synthetic read failure")
		activity := []repository.UserActivityDoc{{TakenAt: noon}}
		_, err := OrderEnterExitActivities(activity, activity, func() (bool, error) { return false, errRead })
		require.ErrorIs(t, err, errRead)
	})
}
