package repository

import (
	"context"
	"time"

	"cloud.google.com/go/firestore"
)

// DBClient テストでfirestore.Clientをmockできるように定義
type DBClient interface {
	Collection(path string) *firestore.CollectionRef
	Doc(path string) *firestore.DocumentRef
	RunTransaction(ctx context.Context, f func(context.Context, *firestore.Transaction) error, opts ...firestore.TransactionOption) (err error)
	Close() error
}

type Repository interface {
	FirestoreClient() DBClient

	// Document Operations
	DeleteDocRef(ctx context.Context, tx *firestore.Transaction, ref *firestore.DocumentRef) error

	// Credential Operations
	ReadCredentialsConfig(ctx context.Context, tx *firestore.Transaction) (CredentialsConfigDoc, error)
	ReadSystemConstantsConfig(ctx context.Context, tx *firestore.Transaction) (ConstantsConfigDoc, error)
	ReadLiveChatID(ctx context.Context, tx *firestore.Transaction) (string, error)
	ReadLiveChatPosition(ctx context.Context) (LiveChatPosition, error)
	UpdateLiveChatPosition(ctx context.Context, position LiveChatPosition) error
	SwitchLiveChat(ctx context.Context, liveChatID string) error
	MarkBotActive(ctx context.Context) error

	// Live Stream Watch Operations
	ReadLiveStreamWatchState(ctx context.Context) (LiveStreamWatchStateDoc, error)
	ReplaceLiveStreamWatchState(ctx context.Context, expected, next LiveStreamWatchStateDoc) error

	// Seat Operations
	ReadGeneralSeats(ctx context.Context) ([]SeatDoc, error)
	ReadMemberSeats(ctx context.Context) ([]SeatDoc, error)
	ReadSeatsExpiredUntil(ctx context.Context, thresholdTime time.Time, isMemberSeat bool) ([]SeatDoc, error)
	ReadSeatsExpiredBreakUntil(ctx context.Context, thresholdTime time.Time, isMemberSeat bool) ([]SeatDoc, error)
	ReadSeat(ctx context.Context, tx *firestore.Transaction, seatID int, isMemberSeat bool) (SeatDoc, error)
	ReadSeatWithUserID(ctx context.Context, tx *firestore.Transaction, userID string, isMemberSeat bool) (SeatDoc, error)
	HasSeatAbove(ctx context.Context, tx *firestore.Transaction, seatID int, isMemberSeat bool) (bool, error)
	ReadSeatControlSettings(ctx context.Context, tx *firestore.Transaction) (SeatControlSettings, error)
	ReadSeatControlSnapshot(ctx context.Context) (SeatControlSnapshot, error)
	ReadActiveWorkNameSeats(ctx context.Context, isMemberSeat bool) ([]SeatDoc, error)
	CreateSeat(tx *firestore.Transaction, seat SeatDoc, isMemberSeat bool) error
	UpdateSeat(ctx context.Context, tx *firestore.Transaction, seat SeatDoc, isMemberSeat bool) error
	DeleteSeat(ctx context.Context, tx *firestore.Transaction, seatID int, isMemberSeat bool) error

	// User Operations
	ReadUser(ctx context.Context, tx *firestore.Transaction, userID string) (UserDoc, error)
	CreateUser(ctx context.Context, tx *firestore.Transaction, userID string, userData UserDoc) error
	UpdateUserLastEnteredDate(tx *firestore.Transaction, userID string, enteredDate time.Time) error
	UpdateUserLastExitedDate(tx *firestore.Transaction, userID string, exitedDate time.Time) error
	UpdateUserDefaultStudyMin(tx *firestore.Transaction, userID string, defaultStudyMin int) error
	UpdateUserFavoriteColor(tx *firestore.Transaction, userID string, colorCode string) error
	UpdateUserTotalTime(tx *firestore.Transaction, userID string, newTotalTimeSec int, newDailyTotalTimeSec int) error
	UpdateUserLastRPProcessed(tx *firestore.Transaction, userID string, date time.Time) error
	UpdateUserIsContinuousActiveAndCurrentActivityStateStarted(ctx context.Context, tx *firestore.Transaction, userID string, isContinuousActive bool, currentActivityStateStarted time.Time) error

	// Live Chat Operations
	Get500LiveChatHistoryDocIDsBeforeDate(ctx context.Context, date time.Time) *firestore.DocumentIterator

	// User Activity Operations
	CreateUserActivityDoc(ctx context.Context, tx *firestore.Transaction, activity UserActivityDoc) error
	Get500UserActivityDocIDsBeforeDate(ctx context.Context, date time.Time) *firestore.DocumentIterator
	Get500OrderHistoryDocIDsBeforeDate(ctx context.Context, date time.Time) *firestore.DocumentIterator
	GetEnterRoomUserActivityDocIDsAfterDateForUserAndSeat(ctx context.Context, date time.Time, userID string, seatID int, isMemberSeat bool) ([]UserActivityDoc, error)
	GetExitRoomUserActivityDocIDsAfterDateForUserAndSeat(ctx context.Context, date time.Time, userID string, seatID int, isMemberSeat bool) ([]UserActivityDoc, error)
	GetUsersActiveAfterDate(ctx context.Context, date time.Time) *firestore.DocumentIterator

	// Work Segment Operations
	CreateWorkSegmentDoc(ctx context.Context, tx *firestore.Transaction, workSegment WorkSegmentDoc) error
	ReadWorkStateSegmentsBySessionID(ctx context.Context, sessionID string) ([]WorkSegmentDoc, error)
	ReadWorkSegmentsEndedBetween(ctx context.Context, tx *firestore.Transaction, userID string, after, notAfter time.Time, limit int) ([]WorkSegmentDoc, error)

	// Seat Limit Operations
	ReadSeatLimitsWHITEListWithSeatIDAndUserID(ctx context.Context, seatID int, userID string, isMemberSeat bool) ([]SeatLimitDoc, error)
	ReadSeatLimitsBLACKListWithSeatIDAndUserID(ctx context.Context, seatID int, userID string, isMemberSeat bool) ([]SeatLimitDoc, error)
	CreateSeatLimitInWHITEList(ctx context.Context, seatID int, userID string, createdAt, until time.Time, isMemberSeat bool) error
	CreateSeatLimitInBLACKList(ctx context.Context, seatID int, userID string, createdAt, until time.Time, isMemberSeat bool) error
	Get500SeatLimitsAfterUntilInWHITEList(ctx context.Context, thresholdTime time.Time, isMemberSeat bool) *firestore.DocumentIterator
	Get500SeatLimitsAfterUntilInBLACKList(ctx context.Context, thresholdTime time.Time, isMemberSeat bool) *firestore.DocumentIterator

	// Menu Operations
	ReadAllMenuDocsOrderByCode(ctx context.Context) ([]MenuDoc, error)

	// Order History Operations
	CountUserOrdersOfTheDay(ctx context.Context, userID string, date time.Time) (int64, error)
	CreateOrderHistoryDoc(ctx context.Context, tx *firestore.Transaction, orderHistoryDoc OrderHistoryDoc) error

	// Work Name Trend Operations
	UpdateWorkNameTrend(ctx context.Context, tx *firestore.Transaction, workNameTrend WorkNameTrendDoc) error

	// General Operations
	GetAllNonDailyZeroUserDocs(ctx context.Context) *firestore.DocumentIterator
	ResetDailyTotalStudyTime(ctx context.Context, userRef *firestore.DocumentRef, now time.Time) (bool, error)
	UpdateLastResetDailyTotalStudyTime(ctx context.Context, timestamp time.Time) error
	UpdateLastTransferCollectionHistoryBigquery(ctx context.Context, timestamp time.Time) error
	UpdateDesiredMaxSeats(ctx context.Context, tx *firestore.Transaction, desiredMaxSeats int) error
	UpdateDesiredMemberMaxSeats(ctx context.Context, tx *firestore.Transaction, desiredMemberMaxSeats int) error
	UpdateDesiredSeats(ctx context.Context, tx *firestore.Transaction, desiredMaxSeats, desiredMemberMaxSeats int) error
	UpdateMaxSeats(ctx context.Context, tx *firestore.Transaction, maxSeats int) error
	UpdateMemberMaxSeats(ctx context.Context, tx *firestore.Transaction, memberMaxSeats int) error
}
