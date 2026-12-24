package mypage

import (
	"context"
	"fmt"
	"strings"
	"time"

	"app.modules/core/repository"
	"app.modules/core/timeutil"

	"cloud.google.com/go/firestore"
)

// SnapshotReadObservation は上限付き件数とクエリエラーフラグのみを記録する（UID・パス・本文・生エラーは含めない）。
// 返却文書数は実際の課金読み取り数とは異なる（空クエリ最低課金・インデックス・再試行を含む費用は
// Query Explain や Cloud Billing で確認すること）。クエリ失敗を正常な 0 件として扱ってはならない。
type SnapshotReadObservation struct {
	UserLookups         int
	SeatQueries         int
	SeatsReturned       int
	SeatQueryErrors     int
	SegmentQueries      int
	SegmentsReturned    int
	SegmentQueryError   bool
	MonthLookups        int
	MonthsReturned      int
	MonthReadErrors     int
	ElapsedMilliseconds int64
}

type SnapshotReader interface {
	Read(context.Context, string) (WorkSnapshot, error)
}

type FirestoreSnapshotReader struct {
	Client *firestore.Client
	// 空文字の場合は従来の原記録読み取りを使い、明示的な切替・ロールバックに対応する。
	// epoch を指定する場合は、旧書き込み処理の完了待ちを経た検証済み移行世代と一致させる必要がある。
	MonthlyEpoch string
	// 任意のフックで、スナップショット読み取り成功後に一度だけ呼ぶ。
	Observe func(SnapshotReadObservation)
}

type currentOnlyKey struct{}

func currentOnlyRead(ctx context.Context) bool {
	currentOnly, ok := ctx.Value(currentOnlyKey{}).(bool)
	return ok && currentOnly
}

func (r *FirestoreSnapshotReader) Read(ctx context.Context, uid string) (WorkSnapshot, error) {
	if uid == "" || strings.Contains(uid, "/") {
		return WorkSnapshot{}, apiError("AUTH_REQUIRED")
	}
	return r.read(ctx, uid, func(tx *firestore.Transaction, s *WorkSnapshot, user *firestore.DocumentSnapshot, attempt *SnapshotReadObservation) error {
		if currentOnlyRead(ctx) {
			s.HistoryUnavailable = true
			return nil
		}
		window := StatisticsWindows(s.AsOf)
		if r.MonthlyEpoch != "" {
			return r.readWorkMonths(tx, s, user, window, attempt)
		}
		r.readSegments(tx, s, window.QueryStart(), s.AsOf, attempt)
		return nil
	})
}

// monthEndLookahead は、終わった月の末尾をまたぐ区間を探すために、月末より後に終わった区間を終わった順に読む件数。
// 利用者の座席は1つで、区間を閉じるのと次の区間を始めるのは同じトランザクションなので、区間は重ならず、
// またぐ区間があれば必ず先頭の1件になる。2件目以降は、この前提が崩れた記録を重複として検出するために読む。
// 索引順（ended-at、started-atの順）でこの件数より後にある、月末をまたぐ区間は検出できない。
// 時刻の項目がなく索引に載らない記録も検索に出ないため、索引に載る形式であることを前提とする。
const monthEndLookahead = 10

// ReadMonth は [start, end) に重なる区間だけを返す。
// 終わった月では、その後に増えた記録の量で読み取りの費用が変わらないよう、月内に終わった区間と、
// 月末の直後に終わった一定件数に分けて読む。started-atで絞ると、条件に合わない後の月の項目も走査するため使わない。
func (r *FirestoreSnapshotReader) ReadMonth(ctx context.Context, uid string, start, end time.Time) (WorkSnapshot, error) {
	if uid == "" || strings.Contains(uid, "/") {
		return WorkSnapshot{}, apiError("AUTH_REQUIRED")
	}
	return r.read(ctx, uid, func(tx *firestore.Transaction, s *WorkSnapshot, _ *firestore.DocumentSnapshot, attempt *SnapshotReadObservation) error {
		if end.After(s.AsOf) {
			r.readSegments(tx, s, start, s.AsOf, attempt)
			return nil
		}
		r.collectSegments(tx, s, r.segmentsEndedAfter(uid, start).Where("ended-at", "<=", end).Limit(HistoryReadLimit), attempt, nil)
		if s.HistoryUnavailable || len(s.Segments) >= HistoryReadLimit {
			return nil
		}
		r.collectSegments(tx, s, r.segmentsEndedAfter(uid, end).Limit(monthEndLookahead), attempt, func(doc *firestore.DocumentSnapshot) bool {
			startedAt, ok := doc.Data()["started-at"].(time.Time)
			// 開始が時刻でない記録は、この月に重ならないと言い切れないため除かず、読めない記録として扱う。
			return ok && !startedAt.Before(end)
		})
		return nil
	})
}

// read は利用者と座席を読み、同じスナップショットのまま記録の読み取りへ渡す。
// 利用者がいなければ、座席と記録は読まない。
func (r *FirestoreSnapshotReader) read(ctx context.Context, uid string, readHistory func(*firestore.Transaction, *WorkSnapshot, *firestore.DocumentSnapshot, *SnapshotReadObservation) error) (WorkSnapshot, error) {
	var result WorkSnapshot
	var observation SnapshotReadObservation
	started := time.Now()
	err := r.Client.RunTransaction(ctx, func(ctx context.Context, tx *firestore.Transaction) error {
		// トランザクションの試行ごとに新しい件数を使い、成功後に一度だけ報告する。
		// 再試行で発生する追加の課金読み取りは、この件数に含めない。
		attempt := SnapshotReadObservation{UserLookups: 1}
		defer func() { observation = attempt }()
		s := WorkSnapshot{UID: uid}
		// GetAllは利用者がいなくてもreadTimeを返す。スナップショット確定後にこれを使って
		// JSTの期間を決め、リクエスト時刻の境界を使わない。
		docs, err := tx.GetAll([]*firestore.DocumentRef{r.Client.Collection("users").Doc(uid)})
		if err != nil {
			return fmt.Errorf("read snapshot user: %w", err)
		}
		if len(docs) != 1 || docs[0].ReadTime.IsZero() {
			return fmt.Errorf("snapshot user read time missing")
		}
		s.AsOf = docs[0].ReadTime.UTC()
		if !docs[0].Exists() {
			result = s
			return nil
		}
		userFields := docs[0].Data()
		totalStudySec, ok := userFields["total-study-sec"].(int64)
		s.User = &repository.UserDoc{TotalStudySec: int(totalStudySec)}
		s.UserTotalInconsistent = !ok || int64(s.User.TotalStudySec) != totalStudySec
		for _, name := range []string{"seats", "member-seats"} {
			attempt.SeatQueries++
			seats, err := tx.Documents(r.Client.Collection(name).Where("user-id", "==", uid).Limit(2)).GetAll()
			if err != nil {
				attempt.SeatQueryErrors++
				s.SeatUnavailable = true
				continue
			}
			attempt.SeatsReturned += len(seats)
			if len(seats) > 1 || (s.Seat != nil && len(seats) > 0) {
				s.SeatInconsistent = true
			}
			if len(seats) > 0 {
				var seat repository.SeatDoc
				if err := seats[0].DataTo(&seat); err != nil {
					s.SeatInconsistent = true
					continue
				}
				s.Seat = &seat
				s.MemberSeat = name == "member-seats"
			}
		}
		if err := readHistory(tx, &s, docs[0], &attempt); err != nil {
			return err
		}
		result = s
		return nil
	}, firestore.ReadOnly)
	if err != nil {
		return WorkSnapshot{}, fmt.Errorf("read work snapshot: %w", err)
	}
	if r.Observe != nil {
		observation.ElapsedMilliseconds = time.Since(started).Milliseconds()
		r.Observe(observation)
	}
	return result, nil
}

func (r *FirestoreSnapshotReader) readWorkMonths(tx *firestore.Transaction, s *WorkSnapshot, user *firestore.DocumentSnapshot, window Windows, attempt *SnapshotReadObservation) error {
	if err := user.DataTo(s.User); err != nil {
		return fmt.Errorf("decode snapshot user for monthly history: %w", err)
	}
	s.MonthlyEpoch = r.MonthlyEpoch
	s.Months = map[string]repository.WorkMonthDoc{}
	first := window.QueryStart().In(timeutil.JapanLocation())
	month := time.Date(first.Year(), first.Month(), 1, 0, 0, 0, 0, first.Location())
	var keys []string
	var refs []*firestore.DocumentRef
	for !month.After(s.AsOf) {
		key := month.Format("2006-01")
		keys = append(keys, key)
		refs = append(refs, r.Client.Collection(repository.WorkMonths).Doc(repository.WorkMonthID(s.UID, key)))
		month = month.AddDate(0, 1, 0)
	}
	attempt.MonthLookups = len(refs)
	docs, err := tx.GetAll(refs)
	if err != nil || len(docs) != len(refs) {
		attempt.MonthReadErrors = len(refs)
		s.HistoryUnavailable = true
		return nil
	}
	for i, doc := range docs {
		if !doc.Exists() {
			continue
		}
		attempt.MonthsReturned++
		value, err := repository.DecodeWorkMonth(doc, s.UID, keys[i])
		if err != nil {
			s.HistoryInconsistent = true
		} else {
			s.Months[keys[i]] = value
		}
	}
	return nil
}

func (r *FirestoreSnapshotReader) segmentsEndedAfter(uid string, endedAfter time.Time) firestore.Query {
	return r.Client.Collection("work-segments").Where("user-id", "==", uid).Where("ended-at", ">", endedAfter).
		OrderBy("ended-at", firestore.Asc).OrderBy("started-at", firestore.Asc)
}

func (r *FirestoreSnapshotReader) readSegments(tx *firestore.Transaction, s *WorkSnapshot, endedAfter, startedBefore time.Time, attempt *SnapshotReadObservation) {
	r.collectSegments(tx, s, r.segmentsEndedAfter(s.UID, endedAfter).Where("started-at", "<", startedBefore).Limit(HistoryReadLimit), attempt, nil)
}

// collectSegments は、outsideが真を返した記録を除いて追加する。
func (r *FirestoreSnapshotReader) collectSegments(tx *firestore.Transaction, s *WorkSnapshot, query firestore.Query, attempt *SnapshotReadObservation, outside func(*firestore.DocumentSnapshot) bool) {
	attempt.SegmentQueries++
	segments, err := tx.Documents(query).GetAll()
	if err != nil {
		attempt.SegmentQueryError = true
		s.HistoryUnavailable = true
		return
	}
	attempt.SegmentsReturned += len(segments)
	for _, doc := range segments {
		if outside != nil && outside(doc) {
			continue
		}
		segment, err := repository.DecodeWorkSegment(doc, s.UID)
		if err != nil {
			// 読めない区間は、検索期間のどの日にも影響し得る。
			// その区間を捨てて、正確に見える合計を報告しない。
			s.HistoryUnavailable = true
			return
		}
		s.Segments = append(s.Segments, segment)
	}
}
