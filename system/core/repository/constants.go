package repository

const ( // TODO: ~~CollectionName, DocProperty~~に変更
	CONFIG                    = "config"
	SEATS                     = "seats"
	MemberSeats               = "member-seats"
	USERS                     = "users"
	LiveChatHistory           = "live-chat-history"
	UserActivities            = "user-activities"
	WorkSegments              = "work-segments"
	MENU                      = "menu"
	OrderHistory              = "order-history"
	SeatLimitsBlackList       = "seat-limits-black-list"
	SeatLimitsWhiteList       = "seat-limits-white-list"
	MemberSeatLimitsBlackList = "member-seat-limits-black-list"
	MemberSeatLimitsWhiteList = "member-seat-limits-white-list"
	WorkNameTrend             = "work-name-trend"

	CredentialsConfigDocName     = "credentials"
	SystemConstantsConfigDocName = "constants"
	LiveStreamWatchStateDocName  = "live-stream-watch-state"
	WorkNameTrendDocName         = "work-name-trend"
	// FirstChatWelcomeCountsDocName は、初めての発言への案内と初めての入室の、日ごとの合計だけを持つ文書。
	FirstChatWelcomeCountsDocName = "first-chat-welcome-counts"

	// FirstChatWelcomeCountsDocName の文書の項目。日付ごとに、下の件数を持つ。
	FirstChatWelcomeDaysDocProperty = "days"
	WelcomeTargetCount              = "welcome-target"          // 案内の対象のうち、出す組
	WelcomeHoldoutCount             = "welcome-holdout"         // 案内の対象のうち、出さない組
	WelcomePostedCount              = "welcome-posted"          // 案内を投稿できた数
	WelcomeTargetEnteredCount       = "welcome-target-entered"  // 出す組の、登録から24時間以内の初めての入室
	WelcomeHoldoutEnteredCount      = "welcome-holdout-entered" // 出さない組の、登録から24時間以内の初めての入室
	FirstEntriesCount               = "first-entries"           // 初めての入室の合計

	PublishedAtDocProperty = "published-at"
	TakenAtDocProperty     = "taken-at"
	UserIDDocProperty      = "user-id"
	SeatIDDocProperty      = "seat-id"

	UntilDocProperty    = "until"
	WorkNameDocProperty = "work-name"
	RankingDocProperty  = "ranking"
	RankedAtDocProperty = "ranked-at"

	StateDocProperty             = "state"
	CurrentStateUntilDocProperty = "current-state-until"

	ActivityTypeDocProperty = "activity-type"

	SessionIDDocProperty   = "session-id"
	SegmentTypeDocProperty = "segment-type"

	DesiredMaxSeatsDocProperty                       = "desired-max-seats"
	DesiredMemberMaxSeatsDocProperty                 = "desired-member-max-seats"
	MaxSeatsDocProperty                              = "max-seats"
	MemberMaxSeatsDocProperty                        = "member-max-seats"
	LastResetDailyTotalStudySecDocProperty           = "last-reset-daily-total-study-sec"
	LastTransferCollectionHistoryBigqueryDocProperty = "last-transfer-collection-history-bigquery"

	NextPageTokenDocProperty = "youtube-live-chat-next-page-token"
	LiveChatIDDocProperty    = "youtube-live-chat-id"
	BotActiveAtDocProperty   = "bot-active-at"

	LastEnteredDocProperty                 = "last-entered"
	LastExitedDocProperty                  = "last-exited"
	DailyTotalStudySecDocProperty          = "daily-total-study-sec"
	TotalStudySecDocProperty               = "total-study-sec"
	DefaultStudyMinDocProperty             = "default-study-min"
	FavoriteColorDocProperty               = "favorite-color"
	LastRPProcessedDocProperty             = "last-rp-processed"
	IsContinuousActiveDocProperty          = "is-continuous-active"
	CurrentActivityStateStartedDocProperty = "current-activity-state-started"
	IsMemberSeatDocProperty                = "is-member-seat"

	OrderedAtDocProperty = "ordered-at"
	CodeDocProperty      = "code"

	FirestoreWritesLimitPerRequest = 500 // Firestoreの仕様として決まっている
)
