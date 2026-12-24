package repository

import (
	"errors"
	"time"

	"app.modules/core/timeutil"
)

// ConstantsConfigDoc defines constants for the configuration of the system.
type ConstantsConfigDoc struct {
	MaxWorkTimeMin     int `firestore:"max-work-time-min"`     // 指定可能な最大入室時間（分）
	MinWorkTimeMin     int `firestore:"min-work-time-min"`     // 指定可能な最小入室時間（分）
	DefaultWorkTimeMin int `firestore:"default-work-time-min"` // デフォルト入室時間（分）

	MinBreakDurationMin     int `firestore:"min-break-duration-min"`     // 指定可能な最小休憩時間（分）
	MinBreakIntervalMin     int `firestore:"min-break-interval-min"`     // 休憩できる最短間隔（分）
	MaxBreakDurationMin     int `firestore:"max-break-duration-min"`     // 休憩できる最大時間（分）
	DefaultBreakDurationMin int `firestore:"default-break-duration-min"` // デフォルト休憩時間（分）

	MaxDailyOrderCount int `firestore:"max-daily-order-count"` // 1日の最大注文数（メンバーシップは上限なし）

	SleepIntervalMilli int `firestore:"sleep-interval-milli"` // Botプログラムにおいて次のライブチャットを読み込むまでの最小インターバル（ミリ秒）

	// 前回のデイリー累計作業時間のリセット日時（1日に2回以上リセット処理を走らせてしまっても大丈夫なように）
	LastResetDailyTotalStudySec time.Time `firestore:"last-reset-daily-total-study-sec" json:"last_reset_daily_total_study_sec"`

	// 前回のチャットログや入退室ログをbigqueryに保存した日時
	LastTransferCollectionHistoryBigquery time.Time `firestore:"last-transfer-collection-history-bigquery" json:"last_transfer_collection_history_bigquery"`

	// youtube-monitorが定期的にmax-seatsがmin-vacancy-rateを満たしつつ妥当な値であるかを判断し、最大席数を変更すべきと判断したらfirestoreの
	// desired-max-seatsを更新し、botプログラムが参照できるようにする。
	// botプログラムは定期的にfirestoreのdesired-max-seatsを読み込み、問題ないことを確認してmax-seatsに反映する。
	MaxSeats              int `firestore:"max-seats" json:"max_seats"`                 // 席数（最大席番号）
	MemberMaxSeats        int `firestore:"member-max-seats" json:"member_max_seats"`   // メンバー専用席の席数（最大席番号）
	DesiredMaxSeats       int `firestore:"desired-max-seats" json:"desired_max_seats"` // 希望の席数（最大席番号）
	DesiredMemberMaxSeats int `firestore:"desired-member-max-seats" json:"desired_member_max_seats"`

	// botプログラムにおいてdesired-max-seatsをチェックする最小インターバル
	CheckDesiredMaxSeatsIntervalSec int `firestore:"check-desired-max-seats-interval-sec"`

	// 最小空席率。これを満たすようにmax-seatsが調整される。
	MinVacancyRate float32 `firestore:"min-vacancy-rate" json:"min_vacancy_rate"`

	// bigqueryへのデータバックアップ関連。bigqueryのテーブル名などはmybigqueryで定数定義。
	GcpRegion                      string `firestore:"gcp-region"`
	GcsFirestoreExportBucketName   string `firestore:"gcs-firestore-export-bucket-name"`
	CollectionHistoryRetentionDays int    `firestore:"collection-history-retention-days"` // 何日間live chat historyおよびuser activityを保持するか

	// 同座席入室制限関連
	RecentRangeMin     int `firestore:"recent-range-min"`     // 過去何分間を対象とするか
	RecentThresholdMin int `firestore:"recent-threshold-min"` // 該当座席に何分間以上着席していたら入室を制限するか

	// 長時間入室制限関連
	MinimumCheckLongTimeSittingIntervalMinutes int `firestore:"minimum-check-long-time-sitting-interval-minutes" json:"minimum_check_long_time_sitting_interval_minutes"` // 最低何分おきにチェックを行うか
	LongTimeSittingPenaltyMinutes              int `firestore:"long-time-sitting-penalty-minutes" json:"long_time_sitting_penalty_minutes"`                               // チェックに引っかかった時に課される一定のペナルティ時間。この間はそのユーザーはその座席に座れない。ブラックリストの有効期限に使用される。

	// 並行でRP処理を行うLambdaインスタンスの数
	NumberOfParallelLambdaToProcessUserRP int `firestore:"number-of-parallel-lambda-to-process-user-rp"`

	// Botの設定（ブロック・通知対象の正規表現など）をまとめたスプレッドシートのID
	BotConfigSpreadsheetID string `firestore:"bot-config-spreadsheet-id" json:"bot_config_spreadsheet_id"`

	YoutubeMembershipEnabled bool `firestore:"youtube-membership-enabled" json:"youtube_membership_enabled"`

	FixedMaxSeatsEnabled bool `firestore:"fixed-max-seats-enabled" json:"fixed_max_seats_enabled"`
}

// ErrInvalidSeatControlConstants は、config/constants は読めたが、席数の制御に使う項目が欠けているか型が合わないことを表す。
var ErrInvalidSeatControlConstants = errors.New("invalid seat control constants")

// SeatControlSettings は、config/constants のうち席数の制御に使う項目。
type SeatControlSettings struct {
	MaxSeats              int
	MemberMaxSeats        int
	DesiredMaxSeats       int
	DesiredMemberMaxSeats int

	// MinVacancyRate は保存された倍精度のまま持つ。ConstantsConfigDoc の単精度の値から戻すと、
	// 倍精度で計算するモニターと、切り上げの境目で結果が変わる。
	MinVacancyRate           float64
	YoutubeMembershipEnabled bool
	FixedMaxSeatsEnabled     bool
}

// SeatControlSnapshot は、希望席数の計算と照合に使う値だけをまとめたもの。利用者の情報は含めない。
type SeatControlSnapshot struct {
	SeatControlSettings

	NumGeneralSeats int // 使用中の一般席の数
	NumMemberSeats  int // 使用中のメンバー席の数
}

// CredentialsConfigDoc defines credentials for various services.
type CredentialsConfigDoc struct {
	DiscordOwnerBotToken         string `firestore:"discord-owner-bot-token"`
	DiscordOwnerBotTextChannelID string `firestore:"discord-owner-bot-text-channel-id"`

	DiscordSharedBotToken         string `firestore:"discord-shared-bot-token"`
	DiscordSharedBotTextChannelID string `firestore:"discord-shared-bot-text-channel-id"`
	DiscordSharedBotLogChannelID  string `firestore:"discord-shared-bot-log-channel-id"`

	YoutubeBotClientID     string `firestore:"youtube-bot-client-id"`
	YoutubeBotClientSecret string `firestore:"youtube-bot-client-secret"`
	YoutubeBotRefreshToken string `firestore:"youtube-bot-refresh-token"`
	YoutubeBotChannelID    string `firestore:"youtube-bot-channel-id"`

	YoutubeChannelClientID     string `firestore:"youtube-channel-client-id"`
	YoutubeChannelClientSecret string `firestore:"youtube-channel-client-secret"`
	YoutubeChannelRefreshToken string `firestore:"youtube-channel-refresh-token"`

	YoutubeLiveChatID            string `firestore:"youtube-live-chat-id"`
	YoutubeLiveChatNextPageToken string `firestore:"youtube-live-chat-next-page-token"`

	// BotActiveAt は、Bot のチャットの処理のループが最後に進んだ時刻。配信監視の Lambda が、Bot の停止に気づくために読む。
	// 認証情報ではないが、取得位置の保存に相乗りして書き込みを増やさないよう、同じ文書に置く。
	// NOTE: 文書の更新時刻では代わりにならない。中身が同じ保存では進まず、Bot 以外の更新（配信の切り替わりなど）では進むため。
	BotActiveAt time.Time `firestore:"bot-active-at"`
}

// LiveChatPosition は、どのライブチャットのどこまでを取得したかを表す。
// PageToken は LiveChatID のチャットでだけ意味を持つため、必ず組で読み書きする。空なら、まだ一度も取得していない。
type LiveChatPosition struct {
	LiveChatID string
	PageToken  string
}

// LiveStreamWatchNotice は、続いている1つの異常と、それを知らせた記録。異常がないときはゼロ値。
type LiveStreamWatchNotice struct {
	Since          time.Time `firestore:"since"` // 最初に見つけた時刻
	LastNotifiedAt time.Time `firestore:"last-notified-at"`
	NotifiedKind   string    `firestore:"notified-kind"` // 最後に知らせた異常の種類
	Count          int       `firestore:"count"`         // 同じ種類の異常を知らせた回数。0 のときは、まだ知らせていない
}

// LiveStreamWatchStateDoc は、配信監視の Lambda が次の回へ引き継ぐ通知の記録（config/live-stream-watch-state）。
// 異常がないときはゼロ値。サーバーだけが読み書きする。
type LiveStreamWatchStateDoc struct {
	Problem      LiveStreamWatchNotice `firestore:"problem"`       // 配信の異常
	CheckFailure LiveStreamWatchNotice `firestore:"check-failure"` // 確認そのものの失敗
	BotStopped   LiveStreamWatchNotice `firestore:"bot-stopped"`   // Bot の停止
	// NoBroadcastSince は、配信中の枠がない状態が続いている始まりの時刻。枠があると確かめられたら空にする。
	// 配信の異常の通知の記録（Problem）とは別に持つ。別の異常を知らせた後で枠がなくなっても、枠がない長さを数えられるようにするため。
	NoBroadcastSince time.Time `firestore:"no-broadcast-since"`
	SavedAt          time.Time `firestore:"saved-at"`
}

// ErrLiveStreamWatchStateChanged は、配信監視の記録が、読んだ後にほかの回に書き換えられていたことを表す。
var ErrLiveStreamWatchStateChanged = errors.New("live stream watch state changed")

// Equal は、時刻を time.Equal で比べる（Firestore から読んだ時刻は UTC になるため、== では比べられない）。
func (n LiveStreamWatchNotice) Equal(other LiveStreamWatchNotice) bool {
	return n.Since.Equal(other.Since) && n.LastNotifiedAt.Equal(other.LastNotifiedAt) &&
		n.NotifiedKind == other.NotifiedKind && n.Count == other.Count
}

// Equal は、記録の中身が同じかを返す。
func (s LiveStreamWatchStateDoc) Equal(other LiveStreamWatchStateDoc) bool {
	return s.Problem.Equal(other.Problem) && s.CheckFailure.Equal(other.CheckFailure) && s.BotStopped.Equal(other.BotStopped) &&
		s.NoBroadcastSince.Equal(other.NoBroadcastSince) && s.SavedAt.Equal(other.SavedAt)
}

type SeatState string

const (
	WorkState  SeatState = "work"
	BreakState SeatState = "break"
)

type SeatAppearance struct {
	SchemaVersion int    `json:"schema_version" firestore:"schema-version"`
	TopBarColor   string `json:"top_bar_color" firestore:"top-bar-color"`
	Rank          int    `json:"rank" firestore:"rank"`
	RankVisible   bool   `json:"rank_visible" firestore:"rank-visible"`
	NumStars      int    `json:"num_stars" firestore:"num-stars"`
}

type SeatDoc struct {
	SeatID                  int            `json:"seat_id" firestore:"seat-id"` // 席番号
	UserID                  string         `json:"user_id" firestore:"user-id"`
	SessionID               string         `json:"session_id" firestore:"session-id"`
	UserDisplayName         string         `json:"user_display_name" firestore:"user-display-name"`
	WorkName                string         `json:"work_name" firestore:"work-name"`   // 作業名
	EnteredAt               time.Time      `json:"entered_at" firestore:"entered-at"` // 入室日時
	Until                   time.Time      `json:"until" firestore:"until"`           // 自動退室予定時刻
	Appearance              SeatAppearance `json:"appearance" firestore:"appearance"` // 席の見え方
	MenuCode                string         `json:"menu_code" firestore:"menu-code"`   // メニューコード
	State                   SeatState      `json:"state" firestore:"state"`
	CurrentStateStartedAt   time.Time      `json:"current_state_started_at" firestore:"current-state-started-at"`
	CurrentStateUntil       time.Time      `json:"current_state_until" firestore:"current-state-until"`
	CurrentSegmentStartedAt time.Time      `json:"current_segment_started_at" firestore:"current-segment-started-at"`
	CumulativeWorkSec       int            `json:"cumulative_work_sec" firestore:"cumulative-work-sec"` // 前回のstateまでの合計作業時間（秒）。休憩時間は含まない。
	DailyCumulativeWorkSec  int            `json:"daily_cumulative_work_sec" firestore:"daily-cumulative-work-sec"`
	UserProfileImageURL     string         `json:"user_profile_image_url" firestore:"user-profile-image-url"`
}

// SeatLimitDoc defines limitations of a seat.
type SeatLimitDoc struct { // used for both collections seat-limits-black-list and seat-limits-white-list
	SeatID    int       `firestore:"seat-id"`
	UserID    string    `firestore:"user-id"`
	CreatedAt time.Time `firestore:"created-at"`
	Until     time.Time `firestore:"until"`
}

type UserDoc struct {
	// サーバー管理の導入マーカー。上限付き月次移行の後だけ設定する。
	WorkHistoryEpoch         string    `firestore:"work-history-epoch,omitempty" json:"-"`
	WorkHistoryActivatedAt   time.Time `firestore:"work-history-activated-at,omitempty" json:"-"`
	WorkHistoryClosedThrough time.Time `firestore:"work-history-closed-through,omitempty" json:"-"`
	// 当日の累計作業時間
	DailyTotalStudySec int `json:"daily_total_study_sec" firestore:"daily-total-study-sec"`

	// 累計作業時間
	TotalStudySec int `json:"total_study_sec" firestore:"total-study-sec"`

	// 登録日
	RegistrationDate time.Time `json:"registration_date" firestore:"registration-date"`

	// 前回の入室日時
	LastEntered time.Time `json:"last_entered" firestore:"last-entered"`

	// 前回の退室日時
	LastExited time.Time `json:"last_exited" firestore:"last-exited"`

	// 廃止済み。ランク表示の設定（ランク機能は終了した）。どこにも書かず、読んでも使わない。
	// 既存の文書に残った値は、期限つきで保管したあとに削除する。削除を終えたら、この項目を構造体から外す。
	RankVisible bool `json:"rank_visible" firestore:"rank-visible"`

	// そのユーザーのデフォルト入室時間（分）
	DefaultStudyMin int `json:"default_study_min" firestore:"default-study-min"`

	// 廃止済み。ランクポイント（RPの仕組みは終了した）。どこにも書かず、読んでも使わない。
	// 既存の文書に残った値は、期限つきで保管したあとに削除する。削除を終えたら、この項目を構造体から外す。
	RankPoint int `json:"rank_point" firestore:"rank-point"`

	// 前回RP更新をした日付（同日に処理が重複しないように）
	LastRPProcessed time.Time `json:"last_rp_processed" firestore:"last-rp-processed"`

	// 廃止済み。休んだ日数に応じたRPの減点は行わない。減点をしていた時期に保存された値が既存の文書に残っているため、
	// 読み取りの互換のために項目だけ残している。
	LastPenaltyImposedDays int `json:"last_penalty_imposed_days" firestore:"last-penalty-imposed-days"`

	// 昨日時点で連続してアクティブか
	IsContinuousActive bool `json:"is_continuous_active" firestore:"is-continuous-active"`

	// 昨日までの状態（アクティブor非アクティブ）が始まった日付
	CurrentActivityStateStarted time.Time `json:"current_activity_state_started" firestore:"current-activity-state-started"`

	// お気に入りの色のカラーコード
	FavoriteColor string `json:"favorite_color" firestore:"favorite-color"`
}

// DailyTotalStudySecAt は、now を含む日（JST）に退室済みの作業時間（秒）を返す。
// DailyTotalStudySec は退室時に LastExited と一緒に更新されるため、最後の退室が前の日なら、その値は前の日の分である。
// 日次処理が0に戻すまでは前の日の分が残るので、当日の値として使うときは必ずこのメソッドで読む。
//
// 退室済みの当日の作業時間は、その日の0時から最後の退室までの時間を超えない。超える値には前の日の分が混ざっているので、
// この上限までで読む。前の日の分を引かずに書く版の Bot や Lambda が一緒に動いた日でも、誤差は上限の中に収まる。
func (u UserDoc) DailyTotalStudySecAt(now time.Time) int {
	if timeutil.IsBeforeJSTDayOf(u.LastExited, now) {
		return 0
	}
	return min(u.DailyTotalStudySec, timeutil.SecondsOfDay(u.LastExited.In(timeutil.JapanLocation())))
}

type UserActivityType string

const (
	EnterRoomActivity  UserActivityType = "enter-room"
	ExitRoomActivity   UserActivityType = "exit-room"
	StartBreakActivity UserActivityType = "start-break"
	EndBreakActivity   UserActivityType = "end-break"
)

type UserActivityDoc struct {
	UserID       string           `json:"user_id" firestore:"user-id"`
	ActivityType UserActivityType `json:"activity_type" firestore:"activity-type"`
	SeatID       int              `json:"seat_id" firestore:"seat-id"`
	IsMemberSeat bool             `json:"is_member_seat" firestore:"is-member-seat"`
	TakenAt      time.Time        `json:"taken_at" firestore:"taken-at"`
}

// WorkSegmentDoc records detailed activity history.
type WorkSegmentDoc struct {
	UserID       string `json:"user_id" firestore:"user-id"`
	SeatID       int    `json:"seat_id" firestore:"seat-id"`
	IsMemberSeat bool   `json:"is_member_seat" firestore:"is-member-seat"`

	// 1回の入室〜退室を紐付けるためのID (UUID等)
	SessionID string `json:"session_id" firestore:"session-id"`

	WorkName    string    `json:"work_name" firestore:"work-name"`
	SegmentType SeatState `json:"segment_type" firestore:"segment-type"` // "work" or "break"
	StartedAt   time.Time `json:"started_at" firestore:"started-at"`
	EndedAt     time.Time `json:"ended_at" firestore:"ended-at"`
	DurationSec int       `json:"duration_sec" firestore:"duration-sec"`
}

type MenuDoc struct {
	Code string `json:"code" firestore:"code"`
	Name string `json:"name" firestore:"name"`
}

type OrderHistoryDoc struct {
	UserID       string    `json:"user_id" firestore:"user-id"`
	MenuCode     string    `json:"menu_code" firestore:"menu-code"`
	SeatID       int       `json:"seat_id" firestore:"seat-id"`
	IsMemberSeat bool      `json:"is_member_seat" firestore:"is-member-seat"`
	OrderedAt    time.Time `json:"ordered_at" firestore:"ordered-at"`
}

type WorkNameTrendDoc struct {
	Ranking  []WorkNameTrendRanking `json:"ranking" firestore:"ranking"`
	RankedAt time.Time              `json:"ranked_at" firestore:"ranked-at"`
}

type WorkNameTrendRanking struct {
	Rank     int      `json:"rank" firestore:"rank"`
	Genre    string   `json:"genre" firestore:"genre"`
	Count    int      `json:"count" firestore:"count"`
	Examples []string `json:"examples" firestore:"examples"`
}
