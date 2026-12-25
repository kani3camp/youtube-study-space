package mypage

import (
	"cmp"
	"context"
	"net/http"
	"slices"
	"strings"
	"time"

	"app.modules/core/repository"
	"app.modules/core/timeutil"
)

const (
	monthPath   = "/api/mypage/month"
	monthLayout = "2006-01"
	dayLayout   = "2006-01-02"
	// 作業の区間（work-segments）を保存し始めた月。これより前の月は記録がないのではなく調べられないため、
	// 0時間として返さず受け付けない。この月の途中から保存しているので、月初の日は記録があっても0になる。
	firstRecordedMonth = "2026-03"
)

// PremiumGate は「有料の範囲を見てよいか」を決める唯一の場所。
// 判定できないときはエラーを返す。呼び出し側は許可の代わりに使わない。
type PremiumGate interface {
	AllowsPastMonths(ctx context.Context, uid string) (bool, error)
}

// closedPremiumGate は、会員かどうかの見分け方が決まるまで誰も通さない。
type closedPremiumGate struct{}

func (closedPremiumGate) AllowsPastMonths(context.Context, string) (bool, error) { return false, nil }

type MonthSnapshotReader interface {
	// ReadMonth は [start, end) に重なる本人の区間を、座席と同じスナップショットから読む。
	ReadMonth(ctx context.Context, uid string, start, end time.Time) (WorkSnapshot, error)
}

// MonthlyHistory は月の記録の認可と読み取りをまとめる。HTTPHandler に設定しなければ、機能全体がない扱いになる。
type MonthlyHistory struct {
	Reader  MonthSnapshotReader
	Premium PremiumGate
}

// newMonthlyHistory は、判定が渡されなければ有料の範囲を誰にも見せない。
func newMonthlyHistory(reader MonthSnapshotReader, premium PremiumGate) *MonthlyHistory {
	if premium == nil {
		premium = closedPremiumGate{}
	}
	return &MonthlyHistory{Reader: reader, Premium: premium}
}

// MonthSegment は、作業または休憩の1区間をJSTの1日で切り取ったもの。
type MonthSegment struct {
	Type      repository.SeatState `json:"type"`
	StartedAt time.Time            `json:"startedAt"`
	EndedAt   time.Time            `json:"endedAt"`
	// 休憩ではnull。作業名を付けていない作業では空文字。
	WorkName                 *string `json:"workName"`
	DurationSec              int64   `json:"durationSec"`
	ContinuesFromPreviousDay bool    `json:"continuesFromPreviousDay"`
	ContinuesToNextDay       bool    `json:"continuesToNextDay"`
	Ongoing                  bool    `json:"ongoing"`
}

type MonthDay struct {
	Date string `json:"date"`
	Metric
	Segments []MonthSegment `json:"segments"`
}

type WorkNameTotal struct {
	Name    string `json:"name"`
	WorkSec int64  `json:"workSec"`
}

// MonthResponse のDaysは、月初から集計時点の日までだけを持つ。まだ来ていない日を0として返さない。
// TotalとActiveDaysとWorkNamesは、全日の記録が揃ったときだけ返す。
type MonthResponse struct {
	GeneratedAt  time.Time       `json:"generatedAt"`
	Timezone     string          `json:"timezone"`
	Month        string          `json:"month"`
	CurrentMonth string          `json:"currentMonth"`
	FirstMonth   string          `json:"firstMonth"`
	Availability Availability    `json:"availability"`
	ReasonCode   *string         `json:"reasonCode"`
	Total        Metric          `json:"total"`
	ActiveDays   *int            `json:"activeDays"`
	WorkNames    []WorkNameTotal `json:"workNames"`
	Days         []MonthDay      `json:"days"`
}

func monthOf(t time.Time) time.Time {
	jst := t.In(timeutil.JapanLocation())
	return time.Date(jst.Year(), jst.Month(), 1, 0, 0, 0, 0, jst.Location())
}

// monthFromQuery は month=YYYY-MM の形だけを受け付ける。空のクエリは今月を表す。
func monthFromQuery(rawQuery string) (requested string, ok bool) {
	if rawQuery == "" {
		return "", true
	}
	value, found := strings.CutPrefix(rawQuery, "month=")
	if !found || len(value) != len(monthLayout) {
		return "", false
	}
	if _, err := time.Parse(monthLayout, value); err != nil {
		return "", false
	}
	return value, true
}

// get は、有料の範囲かどうかを記録の読み取りより前に確かめる。
// 判定に使った今月と、実際に読み取った時点の月が違えば、その判定では範囲を保証できないため結果を捨てる。
func (m *MonthlyHistory) get(ctx context.Context, authorized authorizedWebAccount, requested string, now time.Time) (MonthResponse, error) {
	if authorized.uid == "" || authorized.account.AccessCheckpoint == "" || m.Reader == nil {
		return MonthResponse{}, apiError("TEMPORARY_UNAVAILABLE")
	}
	current := monthOf(now)
	currentKey := current.Format(monthLayout)
	month := current
	if requested != "" && requested != currentKey {
		// 同じ桁数の年月なので、文字列の順は時刻の順と一致する。
		if requested > currentKey || requested < firstRecordedMonth {
			return MonthResponse{}, apiError("INVALID_REQUEST")
		}
		parsed, err := time.ParseInLocation(monthLayout, requested, current.Location())
		if err != nil {
			return MonthResponse{}, apiError("INVALID_REQUEST")
		}
		month = parsed
		if m.Premium == nil {
			return MonthResponse{}, apiError("PREMIUM_REQUIRED")
		}
		allowed, err := m.Premium.AllowsPastMonths(ctx, authorized.uid)
		if err != nil {
			return MonthResponse{}, apiError("TEMPORARY_UNAVAILABLE")
		}
		if !allowed {
			return MonthResponse{}, apiError("PREMIUM_REQUIRED")
		}
	}
	snapshot, err := m.Reader.ReadMonth(ctx, authorized.uid, month, month.AddDate(0, 1, 0))
	// 月初の0時ちょうどのスナップショットには1日もないため、空の月として返さない。
	if err != nil || !monthOf(snapshot.AsOf).Equal(current) || !snapshot.AsOf.After(month) {
		return MonthResponse{}, apiError("TEMPORARY_UNAVAILABLE")
	}
	return aggregateMonth(snapshot, month, currentKey), nil
}

func aggregateMonth(s WorkSnapshot, month time.Time, currentMonth string) MonthResponse {
	model := history(s)
	end := month.AddDate(0, 1, 0)
	if end.After(s.AsOf) {
		end = s.AsOf
	}
	response := MonthResponse{
		GeneratedAt: s.AsOf.UTC(), Timezone: "Asia/Tokyo",
		Month: month.Format(monthLayout), CurrentMonth: currentMonth, FirstMonth: firstRecordedMonth,
		WorkNames: []WorkNameTotal{}, Days: []MonthDay{},
	}
	var metrics []Metric
	var total int64
	active := 0
	names := map[string]int64{}
	for start := month; start.Before(end); start = start.AddDate(0, 0, 1) {
		midnight := start.AddDate(0, 0, 1)
		dayEnd := midnight
		if dayEnd.After(s.AsOf) {
			dayEnd = s.AsOf
		}
		day := MonthDay{Date: start.Format(dayLayout), Metric: model.metric(s, start, dayEnd), Segments: []MonthSegment{}}
		metrics = append(metrics, day.Metric)
		if day.Availability == Available {
			day.Segments = daySegments(model.spans, start, midnight, dayEnd)
			total += *day.WorkSec
			if len(day.Segments) > 0 {
				active++
			}
			for _, segment := range day.Segments {
				if segment.WorkName != nil {
					names[*segment.WorkName] += segment.DurationSec
				}
			}
		}
		response.Days = append(response.Days, day)
	}
	response.Availability, response.ReasonCode = metricsSection(metrics)
	if response.Availability != Available {
		response.Total = missingMetric(*response.ReasonCode)
		return response
	}
	response.Total = valueMetric(total)
	response.ActiveDays = &active
	for name, seconds := range names {
		response.WorkNames = append(response.WorkNames, WorkNameTotal{Name: name, WorkSec: seconds})
	}
	slices.SortFunc(response.WorkNames, func(a, b WorkNameTotal) int {
		return cmp.Or(cmp.Compare(b.WorkSec, a.WorkSec), cmp.Compare(a.Name, b.Name))
	})
	return response
}

// daySegments は区間を1日の範囲で切る。前後の日の時刻は返さず、続いていることだけを伝える。
func daySegments(spans []workSpan, start, midnight, dayEnd time.Time) []MonthSegment {
	segments := []MonthSegment{}
	for _, span := range spans {
		// 日の合計と同じ切り捨てを使い、区間・作業名・日・月の合計を一致させる。
		seconds := secondsWithin(span.Interval, start, dayEnd)
		if seconds == 0 {
			continue
		}
		segment := MonthSegment{
			Type: span.state, StartedAt: span.Start.UTC(), EndedAt: span.End.UTC(), DurationSec: seconds,
			ContinuesFromPreviousDay: span.Start.Before(start),
			ContinuesToNextDay:       span.End.After(midnight),
			Ongoing:                  span.ongoing && !span.End.After(midnight),
		}
		if segment.ContinuesFromPreviousDay {
			segment.StartedAt = start.UTC()
		}
		if segment.ContinuesToNextDay {
			segment.EndedAt = midnight.UTC()
		}
		if span.state == repository.WorkState {
			segment.WorkName = ptr(span.name)
		}
		segments = append(segments, segment)
	}
	slices.SortFunc(segments, func(a, b MonthSegment) int { return a.StartedAt.Compare(b.StartedAt) })
	return segments
}

func (h *HTTPHandler) serveMonth(ctx context.Context, w http.ResponseWriter, authorized authorizedWebAccount, binding LoginBinding, requested string, requestID string) {
	// 本人確認などの待ち時間に月が替わり得るため、リクエストの受付時刻ではなく、判定の直前の時刻を使う。
	response, err := h.Months.get(ctx, authorized, requested, h.Auth.Now())
	if err == nil {
		// 読み取り中に再連携された場合は、旧世代に個人データを返さない。
		_, err = h.readSessionAccount(ctx, binding)
	}
	if err != nil {
		code := errorCode(err)
		writeAPIError(w, statusFor(code), code, requestID)
		return
	}
	writeJSON(w, http.StatusOK, response)
}
