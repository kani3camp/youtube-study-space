package repository

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"strconv"
	"strings"
	"time"

	"cloud.google.com/go/firestore"
	"cloud.google.com/go/firestore/apiv1/firestorepb"

	"google.golang.org/api/iterator"
	"google.golang.org/api/option"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"app.modules/core/timeutil"
)

type FirestoreControllerImplements struct {
	firestoreClient DBClient
}

func NewFirestoreController(ctx context.Context, clientOption option.ClientOption) (*FirestoreControllerImplements, error) {
	return NewFirestoreControllerForProject(ctx, firestore.DetectProjectID, clientOption)
}

// NewFirestoreControllerForProjectは、周囲のADCプロジェクトを使わず、
// 明示して選んだプロジェクトに運用ツールを固定する。
func NewFirestoreControllerForProject(ctx context.Context, projectID string, clientOption option.ClientOption) (*FirestoreControllerImplements, error) {
	client, err := firestore.NewClient(ctx, projectID, clientOption)
	if err != nil {
		return nil, fmt.Errorf("in firestore.NewClient: %w", err)
	}

	return &FirestoreControllerImplements{
		firestoreClient: client,
	}, nil
}

func (c *FirestoreControllerImplements) FirestoreClient() DBClient {
	return c.firestoreClient
}

func (c *FirestoreControllerImplements) get(ctx context.Context, tx *firestore.Transaction, ref *firestore.DocumentRef) (*firestore.DocumentSnapshot, error) {
	if tx != nil {
		doc, err := tx.Get(ref)
		if err != nil {
			return nil, fmt.Errorf("get document in transaction: %w", err)
		}
		return doc, nil
	}
	doc, err := ref.Get(ctx)
	if err != nil {
		return nil, fmt.Errorf("get document: %w", err)
	}
	return doc, nil
}

func (c *FirestoreControllerImplements) create(ctx context.Context, tx *firestore.Transaction, ref *firestore.DocumentRef, data interface{}) error {
	if tx != nil {
		if err := tx.Create(ref, data); err != nil {
			return fmt.Errorf("create document in transaction: %w", err)
		}
		return nil
	}
	if _, err := ref.Create(ctx, data); err != nil {
		return fmt.Errorf("create document: %w", err)
	}
	return nil
}

func (c *FirestoreControllerImplements) set(ctx context.Context, tx *firestore.Transaction, ref *firestore.DocumentRef, data interface{}, opts ...firestore.SetOption) error {
	if tx != nil {
		if err := tx.Set(ref, data, opts...); err != nil {
			return fmt.Errorf("set document in transaction: %w", err)
		}
		return nil
	}
	if _, err := ref.Set(ctx, data, opts...); err != nil {
		return fmt.Errorf("set document: %w", err)
	}
	return nil
}

func (c *FirestoreControllerImplements) update(ctx context.Context, tx *firestore.Transaction, ref *firestore.DocumentRef, data []firestore.Update, opts ...firestore.Precondition) error {
	if tx != nil {
		return updateInTransaction(tx, ref, data, opts...)
	}
	if _, err := ref.Update(ctx, data, opts...); err != nil {
		return fmt.Errorf("update document: %w", err)
	}
	return nil
}

func updateInTransaction(tx *firestore.Transaction, ref *firestore.DocumentRef, data []firestore.Update, opts ...firestore.Precondition) error {
	if err := tx.Update(ref, data, opts...); err != nil {
		return fmt.Errorf("update document in transaction: %w", err)
	}
	return nil
}

// delete deletes the document. If the document doesn't exist, it does nothing and returns no error.
func (c *FirestoreControllerImplements) delete(ctx context.Context, tx *firestore.Transaction, ref *firestore.DocumentRef, opts ...firestore.Precondition) error {
	if tx != nil {
		if err := tx.Delete(ref, opts...); err != nil {
			return fmt.Errorf("delete document in transaction: %w", err)
		}
		return nil
	}
	if _, err := ref.Delete(ctx, opts...); err != nil {
		return fmt.Errorf("delete document: %w", err)
	}
	return nil
}

func (c *FirestoreControllerImplements) configCollection() *firestore.CollectionRef {
	return c.firestoreClient.Collection(CONFIG)
}

func (c *FirestoreControllerImplements) usersCollection() *firestore.CollectionRef {
	return c.firestoreClient.Collection(USERS)
}

func (c *FirestoreControllerImplements) seatsCollection(isMemberSeat bool) *firestore.CollectionRef {
	if isMemberSeat {
		return c.memberSeatsCollection()
	} else {
		return c.generalSeatsCollection()
	}
}

func (c *FirestoreControllerImplements) menuCollection() *firestore.CollectionRef {
	return c.firestoreClient.Collection(MENU)
}

func (c *FirestoreControllerImplements) orderHistoryCollection() *firestore.CollectionRef {
	return c.firestoreClient.Collection(OrderHistory)
}

func (c *FirestoreControllerImplements) generalSeatsCollection() *firestore.CollectionRef {
	return c.firestoreClient.Collection(SEATS)
}

func (c *FirestoreControllerImplements) memberSeatsCollection() *firestore.CollectionRef {
	return c.firestoreClient.Collection(MemberSeats)
}

func (c *FirestoreControllerImplements) liveChatHistoryCollection() *firestore.CollectionRef {
	return c.firestoreClient.Collection(LiveChatHistory)
}

func (c *FirestoreControllerImplements) userActivitiesCollection() *firestore.CollectionRef {
	return c.firestoreClient.Collection(UserActivities)
}

func (c *FirestoreControllerImplements) workSegmentsCollection() *firestore.CollectionRef {
	return c.firestoreClient.Collection(WorkSegments)
}

func (c *FirestoreControllerImplements) generalSeatLimitsBLACKListCollection() *firestore.CollectionRef {
	return c.firestoreClient.Collection(SeatLimitsBlackList)
}

func (c *FirestoreControllerImplements) generalSeatLimitsWHITEListCollection() *firestore.CollectionRef {
	return c.firestoreClient.Collection(SeatLimitsWhiteList)
}

func (c *FirestoreControllerImplements) memberSeatLimitsBLACKListCollection() *firestore.CollectionRef {
	return c.firestoreClient.Collection(MemberSeatLimitsBlackList)
}

func (c *FirestoreControllerImplements) memberSeatLimitsWHITEListCollection() *firestore.CollectionRef {
	return c.firestoreClient.Collection(MemberSeatLimitsWhiteList)
}

func (c *FirestoreControllerImplements) workNameTrendCollection() *firestore.CollectionRef {
	return c.firestoreClient.Collection(WorkNameTrend)
}

func (c *FirestoreControllerImplements) DeleteDocRef(ctx context.Context, tx *firestore.Transaction,
	ref *firestore.DocumentRef,
) error {
	if ref == nil || ref.Parent.ID == WorkSegments || ref.Parent.ID == WorkMonths {
		return fmt.Errorf("history deletion requires fenced source and aggregate handling: %w", ErrWorkHistoryConflict)
	}
	return c.delete(ctx, tx, ref)
}

func (c *FirestoreControllerImplements) ReadCredentialsConfig(ctx context.Context, tx *firestore.Transaction) (CredentialsConfigDoc, error) {
	ref := c.configCollection().Doc(CredentialsConfigDocName)
	doc, err := c.get(ctx, tx, ref)
	if err != nil {
		return CredentialsConfigDoc{}, err
	}
	var credentialsData CredentialsConfigDoc
	if err := doc.DataTo(&credentialsData); err != nil {
		return CredentialsConfigDoc{}, fmt.Errorf("in doc.DataTo: %w", err)
	}
	return credentialsData, nil
}

func (c *FirestoreControllerImplements) ReadSystemConstantsConfig(ctx context.Context, tx *firestore.Transaction) (ConstantsConfigDoc, error) {
	ref := c.configCollection().Doc(SystemConstantsConfigDocName)
	doc, err := c.get(ctx, tx, ref)
	if err != nil {
		return ConstantsConfigDoc{}, err
	}
	var constantsConfig ConstantsConfigDoc
	if err := doc.DataTo(&constantsConfig); err != nil {
		return ConstantsConfigDoc{}, fmt.Errorf("in doc.DataTo: %w", err)
	}
	return constantsConfig, nil
}

// ReadSystemConstantsMissingBoolFields は、config/constants の文書に存在しない（または null の）bool 項目の名前を返す。
// ReadSystemConstantsConfig の結果では、欄がないことと false は区別できないため、起動前の確認に使う。
func (c *FirestoreControllerImplements) ReadSystemConstantsMissingBoolFields(ctx context.Context) ([]string, error) {
	doc, err := c.get(ctx, nil, c.configCollection().Doc(SystemConstantsConfigDocName))
	if err != nil {
		return nil, err
	}
	return missingConstantsBoolFields(doc.Data()), nil
}

// missingConstantsBoolFields は、ConstantsConfigDoc の bool 項目のうち、data に値がないものの Go のフィールド名を返す。
func missingConstantsBoolFields(data map[string]any) []string {
	t := reflect.TypeFor[ConstantsConfigDoc]()
	var missing []string
	for i := range t.NumField() {
		field := t.Field(i)
		if field.Type.Kind() != reflect.Bool {
			continue
		}
		name, _, _ := strings.Cut(field.Tag.Get("firestore"), ",")
		if name == "" {
			name = field.Name
		}
		if data[name] == nil {
			missing = append(missing, field.Name)
		}
	}
	return missing
}

func (c *FirestoreControllerImplements) ReadLiveChatID(ctx context.Context, tx *firestore.Transaction) (string, error) {
	credentialsDoc, err := c.ReadCredentialsConfig(ctx, tx)
	if err != nil {
		return "", fmt.Errorf("in ReadCredentialsConfig: %w", err)
	}
	return credentialsDoc.YoutubeLiveChatID, nil
}

// ReadLiveChatPosition は、保存されているライブチャット ID と取得位置を、1回の読み取りで組にして返す。
func (c *FirestoreControllerImplements) ReadLiveChatPosition(ctx context.Context) (LiveChatPosition, error) {
	credentialsDoc, err := c.ReadCredentialsConfig(ctx, nil)
	if err != nil {
		return LiveChatPosition{}, fmt.Errorf("in ReadCredentialsConfig: %w", err)
	}
	return LiveChatPosition{
		LiveChatID: credentialsDoc.YoutubeLiveChatID,
		PageToken:  credentialsDoc.YoutubeLiveChatNextPageToken,
	}, nil
}

// UpdateLiveChatPosition は、ライブチャット ID と取得位置を、Bot が動いている時刻と一緒に1回の更新で保存する。
// 取得している間に返信側が SwitchLiveChat で切り替えていても、別のチャットの取得位置と混ざらない。
// そのときは前のチャットの組に戻るが、次の取得が終了したチャットとして拒否され、もう一度切り替わる。
func (c *FirestoreControllerImplements) UpdateLiveChatPosition(ctx context.Context, position LiveChatPosition) error {
	ref := c.configCollection().Doc(CredentialsConfigDocName)
	return c.update(ctx, nil, ref, []firestore.Update{
		{Path: LiveChatIDDocProperty, Value: position.LiveChatID},
		{Path: NextPageTokenDocProperty, Value: position.PageToken},
		{Path: BotActiveAtDocProperty, Value: firestore.ServerTimestamp},
	})
}

// MarkBotActive は、取得位置を変えずに、Bot が動いている時刻だけを進める。
func (c *FirestoreControllerImplements) MarkBotActive(ctx context.Context) error {
	ref := c.configCollection().Doc(CredentialsConfigDocName)
	return c.update(ctx, nil, ref, []firestore.Update{{Path: BotActiveAtDocProperty, Value: firestore.ServerTimestamp}})
}

// AddFirstChatWelcomeCounts は、日付（2006-01-02）ごとに、並べた項目の件数を1ずつ足す。ほかの日と項目の値は変えない。
// 個人の情報を持たない合計だけを置く文書なので、日付と項目名のほかは渡さない。
func (c *FirestoreControllerImplements) AddFirstChatWelcomeCounts(ctx context.Context, itemsByDay map[string][]string) error {
	days := make(map[string]any, len(itemsByDay))
	for day, items := range itemsByDay {
		counts := make(map[string]any, len(items))
		for _, item := range items {
			counts[item] = firestore.Increment(1)
		}
		days[day] = counts
	}
	ref := c.configCollection().Doc(FirstChatWelcomeCountsDocName)
	return c.set(ctx, nil, ref, map[string]any{FirstChatWelcomeDaysDocProperty: days}, firestore.MergeAll)
}

// SwitchLiveChat は、ライブチャット ID の変更と、前のチャットの取得位置の破棄を1回の更新で行う。
// すでに同じ ID なら何も書かず、取得位置を保つ。
func (c *FirestoreControllerImplements) SwitchLiveChat(ctx context.Context, liveChatID string) error {
	ref := c.configCollection().Doc(CredentialsConfigDocName)
	err := c.firestoreClient.RunTransaction(ctx, func(ctx context.Context, tx *firestore.Transaction) error {
		credentialsDoc, err := c.ReadCredentialsConfig(ctx, tx)
		if err != nil {
			return fmt.Errorf("in ReadCredentialsConfig: %w", err)
		}
		if credentialsDoc.YoutubeLiveChatID == liveChatID {
			return nil
		}
		return c.update(ctx, tx, ref, []firestore.Update{
			{Path: LiveChatIDDocProperty, Value: liveChatID},
			{Path: NextPageTokenDocProperty, Value: ""},
		})
	})
	if err != nil {
		return fmt.Errorf("switch live chat: %w", err)
	}
	return nil
}

// ReadLiveStreamWatchState は配信監視の通知の記録を読む。まだ保存していないときはゼロ値を返す。
func (c *FirestoreControllerImplements) ReadLiveStreamWatchState(ctx context.Context) (LiveStreamWatchStateDoc, error) {
	return c.readLiveStreamWatchState(ctx, nil)
}

func (c *FirestoreControllerImplements) readLiveStreamWatchState(ctx context.Context, tx *firestore.Transaction) (LiveStreamWatchStateDoc, error) {
	doc, err := c.get(ctx, tx, c.configCollection().Doc(LiveStreamWatchStateDocName))
	if status.Code(err) == codes.NotFound {
		return LiveStreamWatchStateDoc{}, nil
	}
	if err != nil {
		return LiveStreamWatchStateDoc{}, err
	}
	var state LiveStreamWatchStateDoc
	if err := doc.DataTo(&state); err != nil {
		return LiveStreamWatchStateDoc{}, fmt.Errorf("in doc.DataTo: %w", err)
	}
	return state, nil
}

// ReplaceLiveStreamWatchState は、保存されている記録が expected と同じときだけ next に置き換える。
// 違うとき（ほかの回が先に書き換えたとき）は何も書かず、ErrLiveStreamWatchStateChanged を返す。
// 配信監視の Lambda が重なって動いても、同じ通知を二重に送ったり、古い記録で上書きしたりしないために使う。
func (c *FirestoreControllerImplements) ReplaceLiveStreamWatchState(ctx context.Context, expected, next LiveStreamWatchStateDoc) error {
	ref := c.configCollection().Doc(LiveStreamWatchStateDocName)
	err := c.firestoreClient.RunTransaction(ctx, func(ctx context.Context, tx *firestore.Transaction) error {
		current, err := c.readLiveStreamWatchState(ctx, tx)
		if err != nil {
			return fmt.Errorf("read live stream watch state: %w", err)
		}
		if !current.Equal(expected) {
			return ErrLiveStreamWatchStateChanged
		}
		return c.set(ctx, tx, ref, next)
	})
	if err != nil {
		return fmt.Errorf("replace live stream watch state: %w", err)
	}
	return nil
}

func (c *FirestoreControllerImplements) ReadGeneralSeats(ctx context.Context) ([]SeatDoc, error) {
	iter := c.generalSeatsCollection().Documents(ctx)
	return getDocDataFromIterator[SeatDoc](iter)
}

func (c *FirestoreControllerImplements) ReadMemberSeats(ctx context.Context) ([]SeatDoc, error) {
	iter := c.memberSeatsCollection().Documents(ctx)
	return getDocDataFromIterator[SeatDoc](iter)
}

func (c *FirestoreControllerImplements) ReadSeatsExpiredUntil(ctx context.Context, thresholdTime time.Time, isMemberSeat bool) ([]SeatDoc, error) {
	iter := c.seatsCollection(isMemberSeat).Where(UntilDocProperty, "<", thresholdTime).Documents(ctx)
	return getDocDataFromIterator[SeatDoc](iter)
}

func (c *FirestoreControllerImplements) ReadSeatsExpiredBreakUntil(ctx context.Context, thresholdTime time.Time, isMemberSeat bool) ([]SeatDoc, error) {
	iter := c.seatsCollection(isMemberSeat).Where(StateDocProperty, "==", BreakState).Where(CurrentStateUntilDocProperty, "<", thresholdTime).Documents(ctx)
	return getDocDataFromIterator[SeatDoc](iter)
}

func (c *FirestoreControllerImplements) ReadSeat(ctx context.Context, tx *firestore.Transaction, seatID int, isMemberSeat bool) (SeatDoc, error) {
	ref := c.seatsCollection(isMemberSeat).Doc(strconv.Itoa(seatID))
	doc, err := c.get(ctx, tx, ref)
	if err != nil {
		return SeatDoc{}, err // NotFoundの場合もerrに含まれる
	}
	var seatDoc SeatDoc
	if err := doc.DataTo(&seatDoc); err != nil {
		return SeatDoc{}, fmt.Errorf("in doc.DataTo: %w", err)
	}
	return seatDoc, nil
}

// ReadSeatWithUserID は userID の利用者が座っている席を検索する。席がなければ codes.NotFound を返す。
//
// tx が nil でなければトランザクション内で検索し、検索条件に一致する席の集合（0件を含む）を競合検知の対象にする。
// 検索からコミットまでに本人の席が追加・移動・更新・削除されると、トランザクションは Aborted になり最初から再試行される。
// 検索結果を根拠に書き込む場合は、必ず tx を渡すこと。
func (c *FirestoreControllerImplements) ReadSeatWithUserID(ctx context.Context, tx *firestore.Transaction, userID string, isMemberSeat bool) (SeatDoc, error) {
	query := c.seatsCollection(isMemberSeat).Where(UserIDDocProperty, "==", userID)
	var iter *firestore.DocumentIterator
	if tx != nil {
		iter = tx.Documents(query)
	} else {
		iter = query.Documents(ctx)
	}
	docs, err := iter.GetAll()
	if err != nil {
		return SeatDoc{}, fmt.Errorf("query seat by user ID: %w", err)
	}
	if len(docs) >= 2 {
		return SeatDoc{}, errors.New("There are more than two seats with the user id = " + userID + " !!")
	}
	if len(docs) == 1 {
		var seatDoc SeatDoc
		if err := docs[0].DataTo(&seatDoc); err != nil {
			return SeatDoc{}, fmt.Errorf("in doc.DataTo: %w", err)
		}
		return seatDoc, nil
	}
	return SeatDoc{}, status.Errorf(codes.NotFound, "%s not found", "the document with user id = "+userID)
}

func (c *FirestoreControllerImplements) ReadActiveWorkNameSeats(ctx context.Context, isMemberSeat bool) ([]SeatDoc, error) {
	iter := c.seatsCollection(isMemberSeat).Where(WorkNameDocProperty, "!=", "").Documents(ctx)
	return getDocDataFromIterator[SeatDoc](iter)
}

// HasSeatAbove は、番号が seatID より大きい席に誰かが座っているかを、tx の中で検索して返す。
//
// 1件だけ検索するので、読み取りの件数は席数によらない。検索の範囲が競合検知の対象になるため、誰もいないと返した後に
// その範囲へ誰かが座ると、tx は最初から再試行されるか、座る側が再試行される。
func (c *FirestoreControllerImplements) HasSeatAbove(_ context.Context, tx *firestore.Transaction, seatID int, isMemberSeat bool) (bool, error) {
	docs, err := tx.Documents(c.seatsCollection(isMemberSeat).Where(SeatIDDocProperty, ">", seatID).Limit(1)).GetAll()
	if err != nil {
		return false, fmt.Errorf("query seats above limit: %w", err)
	}
	return len(docs) > 0, nil
}

// ReadSeatControlSettings は、席数の設定を読む。tx が nil でなければ、その中で読む。
// 項目が欠けているか型が合わなければ ErrInvalidSeatControlConstants を返す。ReadSystemConstantsConfig の結果では、欠けた項目が 0 や false と区別できない。
func (c *FirestoreControllerImplements) ReadSeatControlSettings(ctx context.Context, tx *firestore.Transaction) (SeatControlSettings, error) {
	doc, err := c.get(ctx, tx, c.configCollection().Doc(SystemConstantsConfigDocName))
	if err != nil {
		return SeatControlSettings{}, fmt.Errorf("read seat control constants: %w", err)
	}
	var constants struct {
		MaxSeats                 *int     `firestore:"max-seats"`
		MemberMaxSeats           *int     `firestore:"member-max-seats"`
		DesiredMaxSeats          *int     `firestore:"desired-max-seats"`
		DesiredMemberMaxSeats    *int     `firestore:"desired-member-max-seats"`
		MinVacancyRate           *float64 `firestore:"min-vacancy-rate"`
		YoutubeMembershipEnabled *bool    `firestore:"youtube-membership-enabled"`
		FixedMaxSeatsEnabled     *bool    `firestore:"fixed-max-seats-enabled"`
	}
	if err := doc.DataTo(&constants); err != nil {
		return SeatControlSettings{}, fmt.Errorf("decode seat control constants: %w: %w", ErrInvalidSeatControlConstants, err)
	}
	if constants.MaxSeats == nil || constants.MemberMaxSeats == nil ||
		constants.DesiredMaxSeats == nil || constants.DesiredMemberMaxSeats == nil ||
		constants.MinVacancyRate == nil || constants.YoutubeMembershipEnabled == nil || constants.FixedMaxSeatsEnabled == nil {
		return SeatControlSettings{}, fmt.Errorf("missing fields: %w", ErrInvalidSeatControlConstants)
	}
	return SeatControlSettings{
		MaxSeats:                 *constants.MaxSeats,
		MemberMaxSeats:           *constants.MemberMaxSeats,
		DesiredMaxSeats:          *constants.DesiredMaxSeats,
		DesiredMemberMaxSeats:    *constants.DesiredMemberMaxSeats,
		MinVacancyRate:           *constants.MinVacancyRate,
		YoutubeMembershipEnabled: *constants.YoutubeMembershipEnabled,
		FixedMaxSeatsEnabled:     *constants.FixedMaxSeatsEnabled,
	}, nil
}

// ReadSeatControlSnapshot は、席数の設定と使用中の席数を読む。席の文書は取得せず、件数だけを集計する。
// 設定と件数は別々の読み取りなので、読む間の変更で数秒分ずれることがある。
// モニターは必要な項目が欠けるか型が合わないと席数を計算しないため、その場合は ErrInvalidSeatControlConstants を返す。
func (c *FirestoreControllerImplements) ReadSeatControlSnapshot(ctx context.Context) (SeatControlSnapshot, error) {
	settings, err := c.ReadSeatControlSettings(ctx, nil)
	if err != nil {
		return SeatControlSnapshot{}, err
	}
	numGeneralSeats, err := countDocuments(ctx, c.generalSeatsCollection().Query)
	if err != nil {
		return SeatControlSnapshot{}, fmt.Errorf("count general seats: %w", err)
	}
	numMemberSeats, err := countDocuments(ctx, c.memberSeatsCollection().Query)
	if err != nil {
		return SeatControlSnapshot{}, fmt.Errorf("count member seats: %w", err)
	}
	return SeatControlSnapshot{
		SeatControlSettings: settings,
		NumGeneralSeats:     int(numGeneralSeats),
		NumMemberSeats:      int(numMemberSeats),
	}, nil
}

func (c *FirestoreControllerImplements) UpdateUserLastEnteredDate(tx *firestore.Transaction, userID string, enteredDate time.Time) error {
	ref := c.usersCollection().Doc(userID)
	return updateInTransaction(tx, ref, []firestore.Update{
		{Path: LastEnteredDocProperty, Value: enteredDate},
	})
}

func (c *FirestoreControllerImplements) UpdateUserLastExitedDate(tx *firestore.Transaction, userID string, exitedDate time.Time) error {
	ref := c.usersCollection().Doc(userID)
	return updateInTransaction(tx, ref, []firestore.Update{
		{Path: LastExitedDocProperty, Value: exitedDate},
	})
}

func (c *FirestoreControllerImplements) UpdateUserDefaultStudyMin(tx *firestore.Transaction, userID string, defaultStudyMin int) error {
	ref := c.usersCollection().Doc(userID)
	return updateInTransaction(tx, ref, []firestore.Update{
		{Path: DefaultStudyMinDocProperty, Value: defaultStudyMin},
	})
}

func (c *FirestoreControllerImplements) UpdateUserFavoriteColor(tx *firestore.Transaction, userID string, colorCode string) error {
	ref := c.usersCollection().Doc(userID)
	return updateInTransaction(tx, ref, []firestore.Update{
		{Path: FavoriteColorDocProperty, Value: colorCode},
	})
}

func (c *FirestoreControllerImplements) ReadUser(ctx context.Context, tx *firestore.Transaction, userID string) (UserDoc, error) {
	ref := c.usersCollection().Doc(userID)
	doc, err := c.get(ctx, tx, ref)
	if err != nil {
		return UserDoc{}, err
	}
	userData := UserDoc{}
	if err = doc.DataTo(&userData); err != nil {
		return UserDoc{}, fmt.Errorf("in doc.DataTo: %w", err)
	}
	return userData, nil
}

func (c *FirestoreControllerImplements) UpdateUserTotalTime(
	tx *firestore.Transaction,
	userID string,
	newTotalTimeSec int,
	newDailyTotalTimeSec int,
) error {
	ref := c.usersCollection().Doc(userID)
	return updateInTransaction(tx, ref, []firestore.Update{
		{Path: DailyTotalStudySecDocProperty, Value: newDailyTotalTimeSec},
		{Path: TotalStudySecDocProperty, Value: newTotalTimeSec},
	})
}

func (c *FirestoreControllerImplements) UpdateUserLastRPProcessed(tx *firestore.Transaction, userID string, date time.Time) error {
	ref := c.usersCollection().Doc(userID)
	return updateInTransaction(tx, ref, []firestore.Update{
		{Path: LastRPProcessedDocProperty, Value: date},
	})
}

func (c *FirestoreControllerImplements) CreateUser(ctx context.Context, tx *firestore.Transaction, userID string, userData UserDoc) error {
	ref := c.usersCollection().Doc(userID)
	return c.create(ctx, tx, ref, userData)
}

func (c *FirestoreControllerImplements) UpdateWorkNameTrend(ctx context.Context, tx *firestore.Transaction, workNameTrend WorkNameTrendDoc) error {
	ref := c.workNameTrendCollection().Doc(WorkNameTrendDocName)
	return c.set(ctx, tx, ref, workNameTrend)
}

func (c *FirestoreControllerImplements) GetAllNonDailyZeroUserDocs(ctx context.Context) *firestore.DocumentIterator {
	return c.usersCollection().Where(DailyTotalStudySecDocProperty, "!=", 0).Documents(ctx)
}

// ResetDailyTotalStudyTime は、保存された当日の作業時間を、now を含む日（JST）の分だけに直し、直したかを返す。
// 最後の退室が前の日なら0になる。0時から日次処理までの間に退室した利用者の、当日の分は消さない。
// 日次処理と同時の退室を消さないよう、判定と更新を1つのトランザクションで行う。
func (c *FirestoreControllerImplements) ResetDailyTotalStudyTime(ctx context.Context, userRef *firestore.DocumentRef, now time.Time) (bool, error) {
	reset := false
	err := c.firestoreClient.RunTransaction(ctx, func(ctx context.Context, tx *firestore.Transaction) error {
		reset = false
		user, err := c.ReadUser(ctx, tx, userRef.ID)
		if status.Code(err) == codes.NotFound {
			return nil
		}
		if err != nil {
			return fmt.Errorf("read user: %w", err)
		}
		dailyTotalSec := user.DailyTotalStudySecAt(now)
		if user.DailyTotalStudySec == dailyTotalSec {
			return nil
		}
		reset = true
		return c.update(ctx, tx, userRef, []firestore.Update{
			{Path: DailyTotalStudySecDocProperty, Value: dailyTotalSec},
		})
	})
	if err != nil {
		return false, fmt.Errorf("reset daily study time: %w", err)
	}
	return reset, nil
}

func (c *FirestoreControllerImplements) UpdateLastResetDailyTotalStudyTime(ctx context.Context, timestamp time.Time) error {
	ref := c.configCollection().Doc(SystemConstantsConfigDocName)
	_, err := ref.Update(ctx, []firestore.Update{
		{Path: LastResetDailyTotalStudySecDocProperty, Value: timestamp},
	})
	if err != nil {
		return fmt.Errorf("update last daily reset time: %w", err)
	}
	return nil
}

func (c *FirestoreControllerImplements) UpdateLastTransferCollectionHistoryBigquery(ctx context.Context,
	timestamp time.Time,
) error {
	ref := c.configCollection().Doc(SystemConstantsConfigDocName)
	_, err := ref.Update(ctx, []firestore.Update{
		{Path: LastTransferCollectionHistoryBigqueryDocProperty, Value: timestamp},
	})
	if err != nil {
		return fmt.Errorf("update last BigQuery transfer time: %w", err)
	}
	return nil
}

func (c *FirestoreControllerImplements) UpdateDesiredMaxSeats(ctx context.Context, tx *firestore.Transaction,
	desiredMaxSeats int,
) error {
	ref := c.configCollection().Doc(SystemConstantsConfigDocName)
	return c.update(ctx, tx, ref, []firestore.Update{
		{Path: DesiredMaxSeatsDocProperty, Value: desiredMaxSeats},
	})
}

func (c *FirestoreControllerImplements) UpdateDesiredMemberMaxSeats(ctx context.Context, tx *firestore.Transaction,
	desiredMemberMaxSeats int,
) error {
	ref := c.configCollection().Doc(SystemConstantsConfigDocName)
	return c.update(ctx, tx, ref, []firestore.Update{
		{Path: DesiredMemberMaxSeatsDocProperty, Value: desiredMemberMaxSeats},
	})
}

// UpdateDesiredSeats は一般席とメンバー席の希望席数を1回の書き込みで更新する。
func (c *FirestoreControllerImplements) UpdateDesiredSeats(ctx context.Context, tx *firestore.Transaction,
	desiredMaxSeats, desiredMemberMaxSeats int,
) error {
	ref := c.configCollection().Doc(SystemConstantsConfigDocName)
	return c.update(ctx, tx, ref, []firestore.Update{
		{Path: DesiredMaxSeatsDocProperty, Value: desiredMaxSeats},
		{Path: DesiredMemberMaxSeatsDocProperty, Value: desiredMemberMaxSeats},
	})
}

func (c *FirestoreControllerImplements) UpdateMaxSeats(ctx context.Context, tx *firestore.Transaction, maxSeats int) error {
	ref := c.configCollection().Doc(SystemConstantsConfigDocName)
	return c.update(ctx, tx, ref, []firestore.Update{
		{Path: MaxSeatsDocProperty, Value: maxSeats},
	})
}

func (c *FirestoreControllerImplements) UpdateMemberMaxSeats(ctx context.Context, tx *firestore.Transaction, memberMaxSeats int) error {
	ref := c.configCollection().Doc(SystemConstantsConfigDocName)
	return c.update(ctx, tx, ref, []firestore.Update{
		{Path: MemberMaxSeatsDocProperty, Value: memberMaxSeats},
	})
}

func (c *FirestoreControllerImplements) CreateSeat(tx *firestore.Transaction, seat SeatDoc, isMemberSeat bool) error {
	ref := c.seatsCollection(isMemberSeat).Doc(strconv.Itoa(seat.SeatID))
	if err := tx.Create(ref, seat); err != nil {
		return fmt.Errorf("create seat in transaction: %w", err)
	}
	return nil
}

func (c *FirestoreControllerImplements) UpdateSeat(ctx context.Context, tx *firestore.Transaction, seat SeatDoc, isMemberSeat bool) error {
	ref := c.seatsCollection(isMemberSeat).Doc(strconv.Itoa(seat.SeatID))
	return c.set(ctx, tx, ref, seat)
}

func (c *FirestoreControllerImplements) DeleteSeat(ctx context.Context, tx *firestore.Transaction, seatID int, isMemberSeat bool) error {
	ref := c.seatsCollection(isMemberSeat).Doc(strconv.Itoa(seatID))
	return c.delete(ctx, tx, ref)
}

func (c *FirestoreControllerImplements) Get500LiveChatHistoryDocIDsBeforeDate(ctx context.Context,
	date time.Time,
) *firestore.DocumentIterator {
	return c.liveChatHistoryCollection().Where(PublishedAtDocProperty, "<",
		date).Limit(FirestoreWritesLimitPerRequest).Documents(ctx)
}

func (c *FirestoreControllerImplements) CreateUserActivityDoc(ctx context.Context, tx *firestore.Transaction, activity UserActivityDoc) error {
	ref := c.userActivitiesCollection().NewDoc()
	return c.create(ctx, tx, ref, activity)
}

func (c *FirestoreControllerImplements) Get500UserActivityDocIDsBeforeDate(ctx context.Context, date time.Time,
) *firestore.DocumentIterator {
	return c.userActivitiesCollection().Where(TakenAtDocProperty, "<",
		date).Limit(FirestoreWritesLimitPerRequest).Documents(ctx)
}

func (c *FirestoreControllerImplements) Get500OrderHistoryDocIDsBeforeDate(ctx context.Context, date time.Time,
) *firestore.DocumentIterator {
	return c.orderHistoryCollection().Where(OrderedAtDocProperty, "<",
		date).Limit(FirestoreWritesLimitPerRequest).Documents(ctx)
}

func (c *FirestoreControllerImplements) GetEnterRoomUserActivityDocIDsAfterDateForUserAndSeat(ctx context.Context,
	date time.Time, userID string, seatID int, isMemberSeat bool,
) ([]UserActivityDoc, error) {
	iter := c.userActivitiesCollection().Where(TakenAtDocProperty, ">=", date).Where(UserIDDocProperty, "==", userID).
		Where(SeatIDDocProperty, "==", seatID).Where(ActivityTypeDocProperty, "==", EnterRoomActivity).
		Where(IsMemberSeatDocProperty, "==", isMemberSeat).
		OrderBy(TakenAtDocProperty, firestore.Asc).Documents(ctx)
	return getDocDataFromIterator[UserActivityDoc](iter)
}

func (c *FirestoreControllerImplements) GetExitRoomUserActivityDocIDsAfterDateForUserAndSeat(ctx context.Context,
	date time.Time, userID string, seatID int, isMemberSeat bool,
) ([]UserActivityDoc, error) {
	iter := c.userActivitiesCollection().Where(TakenAtDocProperty, ">=", date).Where(UserIDDocProperty, "==", userID).
		Where(SeatIDDocProperty, "==", seatID).Where(ActivityTypeDocProperty, "==", ExitRoomActivity).
		Where(IsMemberSeatDocProperty, "==", isMemberSeat).
		OrderBy(TakenAtDocProperty, firestore.Asc).Documents(ctx)
	return getDocDataFromIterator[UserActivityDoc](iter)
}

// GetUsersActiveAfterDate date以後に入室したことのあるuserを全て取得
func (c *FirestoreControllerImplements) GetUsersActiveAfterDate(ctx context.Context, date time.Time) *firestore.DocumentIterator {
	return c.usersCollection().Where(LastEnteredDocProperty, ">=", date).Documents(ctx)
}

func (c *FirestoreControllerImplements) CreateWorkSegmentDoc(ctx context.Context, tx *firestore.Transaction, workSegment WorkSegmentDoc) error {
	ref := c.workSegmentsCollection().NewDoc()
	return c.create(ctx, tx, ref, workSegment)
}

// ReadWorkStateSegmentsBySessionID returns work-state segments for the given session ID.
func (c *FirestoreControllerImplements) ReadWorkStateSegmentsBySessionID(ctx context.Context, sessionID string) ([]WorkSegmentDoc, error) {
	iter := c.workSegmentsCollection().
		Where(SessionIDDocProperty, "==", sessionID).
		Where(SegmentTypeDocProperty, "==", WorkState).
		Documents(ctx)
	return getDocDataFromIterator[WorkSegmentDoc](iter)
}

// ReadWorkSegmentsEndedBetween は、userID の作業と休憩の区間のうち、after より後、notAfter までに終わったものを、
// 終わった順に最大 limit 件返す。複合インデックス（user-id、ended-at、started-at）が要る。
func (c *FirestoreControllerImplements) ReadWorkSegmentsEndedBetween(ctx context.Context, tx *firestore.Transaction, userID string, after, notAfter time.Time, limit int) ([]WorkSegmentDoc, error) {
	query := c.workSegmentsCollection().
		Where(UserIDDocProperty, "==", userID).
		Where("ended-at", ">", after).
		Where("ended-at", "<=", notAfter).
		OrderBy("ended-at", firestore.Asc).
		OrderBy("started-at", firestore.Asc).
		Limit(limit)
	if tx != nil {
		return getDocDataFromIterator[WorkSegmentDoc](tx.Documents(query))
	}
	return getDocDataFromIterator[WorkSegmentDoc](query.Documents(ctx))
}

func (c *FirestoreControllerImplements) UpdateUserIsContinuousActiveAndCurrentActivityStateStarted(
	ctx context.Context, tx *firestore.Transaction, userID string, isContinuousActive bool, currentActivityStateStarted time.Time,
) error {
	ref := c.usersCollection().Doc(userID)
	return c.update(ctx, tx, ref, []firestore.Update{
		{Path: IsContinuousActiveDocProperty, Value: isContinuousActive},
		{Path: CurrentActivityStateStartedDocProperty, Value: currentActivityStateStarted},
	})
}

func (c *FirestoreControllerImplements) ReadSeatLimitsWHITEListWithSeatIDAndUserID(ctx context.Context, seatID int, userID string, isMemberSeat bool) ([]SeatLimitDoc, error) {
	var collection *firestore.CollectionRef
	if isMemberSeat {
		collection = c.memberSeatLimitsWHITEListCollection()
	} else {
		collection = c.generalSeatLimitsWHITEListCollection()
	}
	iter := collection.Where(SeatIDDocProperty, "==", seatID).Where(UserIDDocProperty, "==", userID).Documents(ctx)
	return getDocDataFromIterator[SeatLimitDoc](iter)
}

func (c *FirestoreControllerImplements) ReadSeatLimitsBLACKListWithSeatIDAndUserID(ctx context.Context, seatID int, userID string, isMemberSeat bool) ([]SeatLimitDoc, error) {
	var collection *firestore.CollectionRef
	if isMemberSeat {
		collection = c.memberSeatLimitsBLACKListCollection()
	} else {
		collection = c.generalSeatLimitsBLACKListCollection()
	}
	iter := collection.Where(SeatIDDocProperty, "==", seatID).Where(UserIDDocProperty, "==", userID).Documents(ctx)
	return getDocDataFromIterator[SeatLimitDoc](iter)
}

func (c *FirestoreControllerImplements) CreateSeatLimitInWHITEList(ctx context.Context, seatID int, userID string, createdAt, until time.Time, isMemberSeat bool) error {
	var ref *firestore.DocumentRef
	if isMemberSeat {
		ref = c.memberSeatLimitsWHITEListCollection().NewDoc()
	} else {
		ref = c.generalSeatLimitsWHITEListCollection().NewDoc()
	}
	return c.createSeatLimit(ctx, ref, seatID, userID, createdAt, until)
}

func (c *FirestoreControllerImplements) CreateSeatLimitInBLACKList(ctx context.Context, seatID int, userID string, createdAt, until time.Time, isMemberSeat bool) error {
	var ref *firestore.DocumentRef
	if isMemberSeat {
		ref = c.memberSeatLimitsBLACKListCollection().NewDoc()
	} else {
		ref = c.generalSeatLimitsBLACKListCollection().NewDoc()
	}
	return c.createSeatLimit(ctx, ref, seatID, userID, createdAt, until)
}

func (c *FirestoreControllerImplements) createSeatLimit(ctx context.Context, ref *firestore.DocumentRef, seatID int, userID string, createdAt, until time.Time) error {
	data := SeatLimitDoc{
		SeatID:    seatID,
		UserID:    userID,
		CreatedAt: createdAt,
		Until:     until,
	}
	return c.create(ctx, nil, ref, data)
}

// Get500SeatLimitsAfterUntilInWHITEList returns all seat limit docs whose `until` is after `thresholdTime`.
func (c *FirestoreControllerImplements) Get500SeatLimitsAfterUntilInWHITEList(ctx context.Context, thresholdTime time.Time, isMemberSeat bool) *firestore.DocumentIterator {
	var collection *firestore.CollectionRef
	if isMemberSeat {
		collection = c.memberSeatLimitsWHITEListCollection()
	} else {
		collection = c.generalSeatLimitsWHITEListCollection()
	}
	return collection.Where(UntilDocProperty, "<", thresholdTime).Limit(FirestoreWritesLimitPerRequest).Documents(ctx)
}

// Get500SeatLimitsAfterUntilInBLACKList returns all seat limit docs whose `until` is after `thresholdTime`.
func (c *FirestoreControllerImplements) Get500SeatLimitsAfterUntilInBLACKList(ctx context.Context, thresholdTime time.Time, isMemberSeat bool) *firestore.DocumentIterator {
	var collection *firestore.CollectionRef
	if isMemberSeat {
		collection = c.memberSeatLimitsBLACKListCollection()
	} else {
		collection = c.generalSeatLimitsBLACKListCollection()
	}
	return collection.Where(UntilDocProperty, "<", thresholdTime).Limit(FirestoreWritesLimitPerRequest).Documents(ctx)
}

func (c *FirestoreControllerImplements) ReadAllMenuDocsOrderByCode(ctx context.Context) ([]MenuDoc, error) {
	iter := c.menuCollection().OrderBy(CodeDocProperty, firestore.Asc).Documents(ctx)
	return getDocDataFromIterator[MenuDoc](iter)
}

// CountUserOrdersOfTheDay は date を含む JST の暦日（0時から翌0時までの半開区間）における注文回数を返す。
// date のタイムゾーンや実行環境の time.Local には依存しない。
func (c *FirestoreControllerImplements) CountUserOrdersOfTheDay(ctx context.Context, userID string, date time.Time) (int64, error) {
	jst := timeutil.JapanLocation()
	jstDate := date.In(jst)
	start := time.Date(jstDate.Year(), jstDate.Month(), jstDate.Day(), 0, 0, 0, 0, jst)
	end := start.AddDate(0, 0, 1)
	query := c.orderHistoryCollection().
		Where(UserIDDocProperty, "==", userID).
		Where(OrderedAtDocProperty, ">=", start).
		Where(OrderedAtDocProperty, "<", end)
	count, err := countDocuments(ctx, query)
	if err != nil {
		return -1, fmt.Errorf("count user orders for day: %w", err)
	}
	return count, nil
}

// countDocuments は、文書を取得せずに件数だけを集計する。
func countDocuments(ctx context.Context, query firestore.Query) (int64, error) {
	results, err := query.NewAggregationQuery().WithCount("all").Get(ctx)
	if err != nil {
		return -1, fmt.Errorf("run count aggregation: %w", err)
	}

	count, ok := results["all"]
	if !ok {
		return -1, errors.New("firestore: couldn't get alias for COUNT from results")
	}

	countValue, ok := count.(*firestorepb.Value)
	if !ok {
		return -1, fmt.Errorf("unexpected count type: %T", count)
	}

	return countValue.GetIntegerValue(), nil
}

func (c *FirestoreControllerImplements) CreateOrderHistoryDoc(ctx context.Context, tx *firestore.Transaction, orderHistoryDoc OrderHistoryDoc) error {
	ref := c.orderHistoryCollection().NewDoc()
	return c.create(ctx, tx, ref, orderHistoryDoc)
}

func getDocDataFromIterator[T any](iter *firestore.DocumentIterator) ([]T, error) {
	defer iter.Stop()
	docs := make([]T, 0) // jsonになったときにnullとならないように。
	for {
		doc, err := iter.Next()
		if errors.Is(err, iterator.Done) {
			break
		}
		if err != nil {
			return []T{}, fmt.Errorf("in iter.Next(): %w", err)
		}
		var data T
		if err := doc.DataTo(&data); err != nil {
			return []T{}, fmt.Errorf("in doc.DataTo: %w", err)
		}
		docs = append(docs, data)
	}
	return docs, nil
}
