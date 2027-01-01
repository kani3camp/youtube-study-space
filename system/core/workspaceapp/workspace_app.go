package workspaceapp

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"reflect"
	"strings"
	"time"

	"cloud.google.com/go/firestore"
	openaioption "github.com/openai/openai-go/v2/option"
	"google.golang.org/api/option"

	"app.modules/core/hintjudge"
	"app.modules/core/i18n"
	i18nmsg "app.modules/core/i18n/typed"
	"app.modules/core/moderatorbot"
	"app.modules/core/replylang"
	"app.modules/core/replylimit"
	"app.modules/core/repository"
	"app.modules/core/timeutil"
	"app.modules/core/utils"
	"app.modules/core/youtubebot"
)

type WorkspaceApp struct {
	Configs            *Configs
	Repository         repository.Repository
	LiveChatBot        youtubebot.LiveChatBot
	alertOwnerBot      moderatorbot.MessageBot
	alertModeratorsBot moderatorbot.MessageBot
	logModeratorsBot   moderatorbot.MessageBot
	logOwnerMessages   bool

	// replyFailures は、チャットへの返信の送信の連続失敗を数え、オーナーへの通知を抑える（メモリ上のみ）。
	replyFailures replyFailureNotice
	// logReplyFailures が true なら、返信の失敗をオーナーへ直接知らせず、ERROR ログだけに残す（LogReplyFailures を参照）。
	logReplyFailures bool
	// logReplyText が true なら、チャットへの返信の全文をログに出す（LogReplyText を参照）。
	logReplyText bool
	// organizeReplies は、OrganizeDB が席を確定した順にためた案内。PostOrganizeReplies が投稿する。
	organizeReplies []organizeReply

	ProcessedUserID                 string
	ProcessedUserDisplayName        string
	ProcessedUserProfileImageURL    string
	ProcessedUserIsModeratorOrOwner bool
	ProcessedUserIsMember           bool
	// processedUserJustRegistered は、処理中の発言で本人を新規登録したか。
	processedUserJustRegistered bool

	SortedMenuItems []repository.MenuDoc // メニューコードで昇順ソートして格納
	// menuNotLoaded は、メニューを読まずに作った（NewWorkspaceAppWithoutMenu）ことを表す。メニューが0件であることと区別する。
	menuNotLoaded bool

	// menuCatalog は、公開された注文メニューの一覧。nil のときは SortedMenuItems の位置で注文を解決する。
	// ConfigureMenuCatalog だけが設定する。
	menuCatalog menuCatalogSource

	nowFunc func() time.Time // テストの時刻注入用

	// missingPrefixHints は `!` の付け忘れへの案内と、席番号の案内（replySeatNumberHint）が共有する返信頻度の制限（メモリ上のみ）。
	missingPrefixHints replylimit.Limiter
	// firstChatWelcomes は、初めての発言への案内の返信頻度を制限する（メモリ上のみ）。付け忘れの案内とは枠を分ける。
	firstChatWelcomes replylimit.Limiter
	// addFirstChatWelcomeCounts は、初めての発言への案内と初めての入室の件数を、日ごとの合計に足す。nil のときは記録しない。
	addFirstChatWelcomeCounts func(ctx context.Context, itemsByDay map[string][]string) error
	// memberRoomHints は、一般席に入室したメンバーへの、メンバー限定ルームの案内の頻度を制限し、回数を数える（メモリ上のみ）。
	memberRoomHints memberRoomHints

	// commandRates は、同じ人が短い間に大量に送ったコマンドを数える（メモリ上のみ）。
	commandRates commandRateLimiter

	// recentBlocks は、少し前にブロックの対象にした人を覚える（メモリ上のみ）。
	recentBlocks recentBlocks

	// unreadCommands は、まだ一度も座ったことがない人の、読み取れない「!」の発言の件数（メモリ上のみ）。
	unreadCommands unreadCommandCount

	// chatHintJudge は、案内が必要な発言かを判定して件数だけを数える試験機能。nil のときは無効（既定）。
	// StartChatHintJudge がチャット処理の開始前に 1 度だけ設定する。
	chatHintJudge *hintjudge.Judge
	// chatHintJudgeBaseURL は案内の判定の接続先を差し替えるテスト用の注入点。空のときは公式のエンドポイントを使う。
	chatHintJudgeBaseURL string

	// myPageEntryURL はマイページの入口 URL（UTM 付き）。空のときはマイページのコマンドを無効にし、
	// `!app` などの発言にも何も返さない。ConfigureMyPageEntryURL だけが設定する。
	myPageEntryURL string

	// transferCollectionHistoryFunc は日次バッチの前日分 BigQuery 転送を差し替えるテスト用の注入点。
	// nil のときは transferYesterdayCollectionHistoryToBigquery を使う。
	transferCollectionHistoryFunc func(ctx context.Context, clientOption option.ClientOption) error

	// replyLanguageEnabled は、書いた言葉に合わせた言語で返事をするか。StartReplyLanguage だけが設定する。
	replyLanguageEnabled bool
	// detectReplyLanguage は、言語の判定を差し替えるテスト用の注入点。nil のときは replylang.Detect を使う。
	detectReplyLanguage func(text string) replylang.Language

	// entryTimeAI は、作業名に書かれた時間を AI に読ませる機能。nil のときは無効（既定）。
	entryTimeAI *entryTimeAI
	// entryTimeHTTPClient は、entryTimeAI の通信を差し替えるテスト用の注入点。nil のときは公式の接続先へ送る。
	entryTimeHTTPClient openaioption.HTTPClient

	// workNameTrendOpenAIBaseURL は作業トレンド集計の OpenAI 接続先を差し替えるテスト用の注入点。
	// 空のときは SDK のデフォルトエンドポイントを使う。
	workNameTrendOpenAIBaseURL string
}

// Configs WorkspaceApp生成時に初期化すべきフィールド値
type Configs struct {
	Constants repository.ConstantsConfigDoc

	LiveChatBotChannelID string
}

// ErrAborted は、未設定の定数の確認で続けないと答えられた、または答えを読めなかったことを表す。
var ErrAborted = errors.New("aborted")

// ErrUninitializedConstants は、config/constants に未設定の項目があるまま、人への確認なしで起動しようとしたことを表す。
var ErrUninitializedConstants = errors.New("uninitialized constants")

// ErrMenuNotLoaded は、メニューを読まずに作った WorkspaceApp で、メニューが要る処理をしようとしたことを表す。
var ErrMenuNotLoaded = errors.New("menu is not loaded")

// constantsCheck は、未設定の項目があったときの扱い。
type constantsCheck int

const (
	// constantsCheckSkip は、確認せずに続ける。
	constantsCheckSkip constantsCheck = iota
	// constantsCheckPrompt は、項目を表示して標準入力で続けるかを確認する。
	constantsCheckPrompt
	// constantsCheckFail は、標準入力を使わず、未設定の項目があれば ErrUninitializedConstants で失敗する。
	constantsCheckFail
)

// menuRequirement は、初期化でメニューを読むか。
type menuRequirement bool

const (
	menuRequired    menuRequirement = true
	menuNotRequired menuRequirement = false
)

// NewWorkspaceApp は WorkspaceApp を作る。interactive が true のときは、未設定の定数があれば標準入力で続けるかを確認する。
func NewWorkspaceApp(ctx context.Context, interactive bool, clientOption option.ClientOption) (*WorkspaceApp, error) {
	check := constantsCheckSkip
	if interactive {
		check = constantsCheckPrompt
	}
	return buildWorkspaceApp(ctx, check, menuRequired, "", clientOption)
}

// NewWorkspaceAppWithoutMenu は、メニューを読まずに WorkspaceApp を作る。未設定の定数の確認はしない。
// チャットのコマンドも注文も扱わない入口（Lambda と日次バッチ）が、起動のたびにメニューの全件を読まないために使う。
// メニューが要る処理（ProcessMessage と GetMenuItemByNumber）は ErrMenuNotLoaded で失敗する。
func NewWorkspaceAppWithoutMenu(ctx context.Context, clientOption option.ClientOption) (*WorkspaceApp, error) {
	return buildWorkspaceApp(ctx, constantsCheckSkip, menuNotRequired, "", clientOption)
}

// NewWorkspaceAppForProject は、Firestore の接続先を projectID に固定して WorkspaceApp を作る。確認はしない。
// NewWorkspaceApp は環境変数 GOOGLE_CLOUD_PROJECT を認証情報より優先して接続先を決めるため、
// 起動する側が接続先を照合済みのときは、こちらで照合した ID をそのまま使う。
func NewWorkspaceAppForProject(ctx context.Context, projectID string, clientOption option.ClientOption) (*WorkspaceApp, error) {
	return buildWorkspaceApp(ctx, constantsCheckSkip, menuRequired, projectID, clientOption)
}

// NewWorkspaceAppUnattended は、標準入力を一切使わず、Firestore の接続先を projectID に固定して WorkspaceApp を作る。
// 未設定の定数があれば、待たずに ErrUninitializedConstants を含むエラーで失敗する。
func NewWorkspaceAppUnattended(ctx context.Context, projectID string, clientOption option.ClientOption) (*WorkspaceApp, error) {
	return buildWorkspaceApp(ctx, constantsCheckFail, menuRequired, projectID, clientOption)
}

// newFirestoreController は、projectID が空なら従来どおり接続先を自動検出し、空でなければその ID に固定する。
func newFirestoreController(ctx context.Context, projectID string, clientOption option.ClientOption) (*repository.FirestoreControllerImplements, error) {
	if projectID == "" {
		controller, err := repository.NewFirestoreController(ctx, clientOption)
		if err != nil {
			return nil, fmt.Errorf("create Firestore controller: %w", err)
		}
		return controller, nil
	}
	controller, err := repository.NewFirestoreControllerForProject(ctx, projectID, clientOption)
	if err != nil {
		return nil, fmt.Errorf("create Firestore controller for project: %w", err)
	}
	return controller, nil
}

// initReadTimeout は、初期化での読み取り1回の期限。テストで短くする。
// 居座り防止の初期化は停止の合図でキャンセルされないため、止まった読み取りが停止の期限（cmd/youtube-bot の drainTimeout）まで
// 停止を遅らせたり、次の試行へ進めなくしたりしないようにする。
var initReadTimeout = 10 * time.Second

// initRead は、初期化での読み取りを期限つきで行う。
// 初期化全体の ctx は、初期化の後もトークンの更新に使われ続けるため、期限を付けない。
func initRead[T any](ctx context.Context, read func(ctx context.Context) (T, error)) (T, error) {
	ctx, cancel := context.WithTimeout(ctx, initReadTimeout)
	defer cancel()
	return read(ctx)
}

type discordBots struct {
	alertOwner      moderatorbot.MessageBot
	alertModerators moderatorbot.MessageBot
	logModerators   moderatorbot.MessageBot
}

// newDiscordBots は、3つの宛先へ送る Bot を作る。どの宛先でも、DEV からの通知には先頭に開発用の印が付く。
func newDiscordBots(ctx context.Context, client repository.DBClient, credentials repository.CredentialsConfigDoc) (discordBots, error) {
	label := moderatorbot.EnvironmentLabel(ctx, client)
	alertOwner, err := moderatorbot.NewDiscordBot(credentials.DiscordOwnerBotToken, credentials.DiscordOwnerBotTextChannelID, label)
	if err != nil {
		return discordBots{}, fmt.Errorf("create owner Discord bot: %w", err)
	}
	alertModerators, err := moderatorbot.NewDiscordBot(credentials.DiscordSharedBotToken, credentials.DiscordSharedBotTextChannelID, label)
	if err != nil {
		return discordBots{}, fmt.Errorf("create moderators Discord bot: %w", err)
	}
	logModerators, err := moderatorbot.NewDiscordBot(credentials.DiscordSharedBotToken, credentials.DiscordSharedBotLogChannelID, label)
	if err != nil {
		return discordBots{}, fmt.Errorf("create moderators log Discord bot: %w", err)
	}
	return discordBots{alertOwner: alertOwner, alertModerators: alertModerators, logModerators: logModerators}, nil
}

func buildWorkspaceApp(ctx context.Context, check constantsCheck, menu menuRequirement, projectID string, clientOption option.ClientOption) (_ *WorkspaceApp, err error) {
	if err := i18n.LoadLocaleFolderFS(); err != nil {
		return nil, fmt.Errorf("in LoadLocaleFolderFS(): %w", err)
	}

	slog.InfoContext(ctx, "initializing firestore client...")
	firestoreController, err := newFirestoreController(ctx, projectID, clientOption)
	if err != nil {
		return nil, fmt.Errorf("in NewFirestoreController(): %w", err)
	}
	// 初期化を繰り返し試す呼び出し元（居座り防止）で、失敗のたびに接続が残らないようにする。
	defer func() {
		if err != nil {
			if closeErr := firestoreController.FirestoreClient().Close(); closeErr != nil {
				slog.Error("failed close firestore client after initialization failure.")
			}
		}
	}()

	// credentials
	slog.InfoContext(ctx, "reading credentials config...")
	credentialsDoc, err := initRead(ctx, func(ctx context.Context) (repository.CredentialsConfigDoc, error) {
		return firestoreController.ReadCredentialsConfig(ctx, nil)
	})
	if err != nil {
		return nil, fmt.Errorf("in ReadCredentialsConfig(): %w", err)
	}

	// YouTube live chatbot
	slog.InfoContext(ctx, "initializing youtube live chat bot...")
	liveChatBot, err := youtubebot.NewYoutubeLiveChatBot(credentialsDoc, firestoreController, ctx)
	if err != nil {
		return nil, fmt.Errorf("in NewYoutubeLiveChatBot(): %w", err)
	}

	discordBots, err := newDiscordBots(ctx, firestoreController.FirestoreClient(), credentialsDoc)
	if err != nil {
		return nil, err
	}

	// core constant values
	slog.InfoContext(ctx, "reading system constants config...")
	constantsConfig, err := initRead(ctx, func(ctx context.Context) (repository.ConstantsConfigDoc, error) {
		return firestoreController.ReadSystemConstantsConfig(ctx, nil)
	})
	if err != nil {
		return nil, fmt.Errorf("in ReadSystemConstantsConfig(): %w", err)
	}

	configs := Configs{
		Constants:            constantsConfig,
		LiveChatBotChannelID: credentialsDoc.YoutubeBotChannelID,
	}

	// 全ての項目が初期化できているか確認
	switch check {
	case constantsCheckPrompt:
		if uninitializedFields := uninitializedConstantFields(configs.Constants, false); len(uninitializedFields) > 0 {
			fmt.Println("The following fields may not be initialized:")
			for _, field := range uninitializedFields {
				fmt.Println("- " + field)
			}
			fmt.Println("Continue? (yes / no)")
			var s string
			_, err := fmt.Scanln(&s)
			if err != nil {
				return nil, fmt.Errorf("%w: in fmt.Scanln(): %w", ErrAborted, err)
			}
			if s != "yes" {
				return nil, ErrAborted
			}
		}
	case constantsCheckFail:
		// bool は false が正しい値でもあるため、値ではなく欄の有無で調べる。
		uninitializedFields := uninitializedConstantFields(configs.Constants, true)
		missingBools, err := initRead(ctx, firestoreController.ReadSystemConstantsMissingBoolFields)
		if err != nil {
			return nil, fmt.Errorf("in ReadSystemConstantsMissingBoolFields(): %w", err)
		}
		for _, name := range missingBools {
			uninitializedFields = append(uninitializedFields, name+" (missing)")
		}
		if len(uninitializedFields) > 0 {
			return nil, fmt.Errorf("%w: %s", ErrUninitializedConstants, strings.Join(uninitializedFields, ", "))
		}
	case constantsCheckSkip:
	}

	var sortedMenuItems []repository.MenuDoc
	if menu == menuRequired {
		slog.InfoContext(ctx, "reading menu docs...")
		sortedMenuItems, err = initRead(ctx, firestoreController.ReadAllMenuDocsOrderByCode)
		if err != nil {
			return nil, fmt.Errorf("in ReadAllMenuDocsOrderByCode(): %w", err)
		}
	}

	return &WorkspaceApp{
		Configs:            &configs,
		Repository:         firestoreController,
		LiveChatBot:        liveChatBot,
		alertOwnerBot:      discordBots.alertOwner,
		alertModeratorsBot: discordBots.alertModerators,
		logModeratorsBot:   discordBots.logModerators,
		SortedMenuItems:    sortedMenuItems,
		menuNotLoaded:      menu == menuNotRequired,
		nowFunc:            nil,

		addFirstChatWelcomeCounts: firestoreController.AddFirstChatWelcomeCounts,

		transferCollectionHistoryFunc: nil,
	}, nil
}

// uninitializedConstantFields は、値がゼロの定数を「項目名 = 値」の形で返す。
// ignoreBool が true のときは bool の項目を除く。false が正しい設定値でもあり、読み取り結果の値では欄がないことと区別できないため、
// 入力なしの起動では欄の有無を別に調べる（ReadSystemConstantsMissingBoolFields）。
func uninitializedConstantFields(constants repository.ConstantsConfigDoc, ignoreBool bool) []string {
	v := reflect.ValueOf(constants)
	var fields []string
	for i := 0; i < v.NumField(); i++ {
		if ignoreBool && v.Field(i).Kind() == reflect.Bool {
			continue
		}
		if v.Field(i).IsZero() {
			fieldName := v.Type().Field(i).Name
			fieldValue := fmt.Sprintf("%v", v.Field(i))
			fields = append(fields, fieldName+" = "+fieldValue)
		}
	}
	return fields
}

func (app *WorkspaceApp) currentTime() time.Time {
	if app.nowFunc != nil {
		return app.nowFunc()
	}
	return timeutil.JstNow()
}

// maxClockSkew は、Bot と毎分の整理（Lambda）の時計のずれとして合わせる上限。
// ふだんのずれは数秒までなので、これを超える差は、どちらかの時計か記録の異常とみなす。
const maxClockSkew = time.Minute

// timeNotBefore は、記録済みの時刻 recordedAt に続く出来事（区間の終わりや、退室の後の入室）の時刻を返す。
// ふだんは現在時刻を返す。Bot と毎分の整理は別の機械で動くため、相手が先に書いた時刻が、自分の時計では未来になることがある。
// 現在時刻のまま記録すると区間が逆転したり重なったりして、MyPage がその週の集計を出せなくなるので、recordedAt に合わせる。
//
// 差が maxClockSkew を超えるときは合わせない。未来の時刻を、次の記録へ引き継がないためである。
// recordedAt は、同じトランザクションで読んだ座席か利用者の値を渡す。
func (app *WorkspaceApp) timeNotBefore(ctx context.Context, recordedAt time.Time) time.Time {
	now := app.currentTime()
	skew := recordedAt.Sub(now)
	if skew <= 0 {
		return now
	}
	if skew > maxClockSkew {
		slog.WarnContext(ctx, "recorded time is too far in the future", "skew_seconds", int(skew.Seconds()))
		return now
	}
	return recordedAt.In(timeutil.JapanLocation())
}

// createWorkSegment は、作業・休憩の区間を記録する。
// 長さのない区間（同じ時刻の操作や、時計のずれで終わりが始まり以前になったもの）は、作業時間が0なので記録しない。
// MyPage は、終わりが始まりより後でない区間を受け付けない。長さは、Firestore に保存されるマイクロ秒の単位で比べる。
func (app *WorkspaceApp) createWorkSegment(ctx context.Context, tx *firestore.Transaction, segment repository.WorkSegmentDoc) error {
	if !segment.EndedAt.Truncate(time.Microsecond).After(segment.StartedAt.Truncate(time.Microsecond)) {
		return nil
	}
	if err := app.Repository.CreateWorkSegmentDoc(ctx, tx, segment); err != nil {
		return fmt.Errorf("in CreateWorkSegmentDoc: %w", err)
	}
	return nil
}

// RunTransaction は f を Firestore トランザクション内で実行する。
//
// f は競合時のリトライで複数回実行されうる。そのため f の中では、
//   - 返信文や結果は試行ごとに初期化して組み立て、呼び出し元のオプション構造体を書き換えない。
//   - ライブチャット・Discord・YouTube API などの外部副作用や、トランザクション外の書き込みは直接行わず、
//     runAfterCommit で登録する。
//
// runAfterCommit で登録した処理は、コミットに成功した最後の試行で登録された分だけ、コミット後に実行される。
// ロールバックされた試行やエラーで終わったトランザクションの登録分は実行されない。
//
// ctx が席数の調整の前提（withSeatControlPremise）を持つときだけ、f の前に同じトランザクションで前提を確かめる。
func (app *WorkspaceApp) RunTransaction(ctx context.Context, f func(ctx context.Context, tx *firestore.Transaction) error) error {
	var hooks *afterCommitHooks
	err := app.Repository.FirestoreClient().RunTransaction(ctx, func(txCtx context.Context, tx *firestore.Transaction) error {
		hooks = &afterCommitHooks{}
		if err := app.verifySeatControlPremise(txCtx, tx); err != nil {
			return err
		}
		return f(context.WithValue(txCtx, afterCommitHooksKey{}, hooks), tx)
	})
	if err != nil {
		return fmt.Errorf("run Firestore transaction: %w", err)
	}
	if hooks != nil {
		for _, fn := range hooks.funcs {
			fn(ctx)
		}
	}
	return nil
}

type afterCommitHooksKey struct{}

type afterCommitHooks struct {
	funcs []func(ctx context.Context)
}

// runAfterCommit は、ctx が RunTransaction の試行中であれば fn をコミット後に実行するよう登録する。
// トランザクション外から呼ばれた場合は fn を即座に実行する。
func runAfterCommit(ctx context.Context, fn func(ctx context.Context)) {
	if hooks, ok := ctx.Value(afterCommitHooksKey{}).(*afterCommitHooks); ok {
		hooks.funcs = append(hooks.funcs, fn)
		return
	}
	fn(ctx)
}

func (app *WorkspaceApp) SetProcessedUser(userID string, userDisplayName string, userProfileImageURL string, isChatModerator bool, isChatOwner bool, isChatMember bool) {
	app.ProcessedUserID = userID
	app.ProcessedUserDisplayName = userDisplayName
	app.ProcessedUserProfileImageURL = userProfileImageURL
	app.ProcessedUserIsModeratorOrOwner = isChatModerator || isChatOwner
	app.ProcessedUserIsMember = isChatMember
	app.processedUserJustRegistered = false
}

func (app *WorkspaceApp) CloseFirestoreClient() {
	if err := app.Repository.FirestoreClient().Close(); err != nil {
		slog.Error("failed close firestore client.")
	} else {
		slog.Info("successfully closed firestore client.")
	}
}

// GoroutineCheckLongTimeSitting 長時間座席占有検出ループ。ctx がキャンセルされると、処理中の席を終えた時点で戻る。
func (app *WorkspaceApp) GoroutineCheckLongTimeSitting(ctx context.Context) {
	minimumInterval := time.Duration(app.Configs.Constants.MinimumCheckLongTimeSittingIntervalMinutes) * time.Minute
	slog.Info("", "居座りチェックの最小間隔", minimumInterval)

	for {
		// 待機時間が0のときは select が timer.C を選び得るため、キャンセル済みなら次のチェックを始めずに戻る。
		if ctx.Err() != nil {
			slog.InfoContext(ctx, "stopped checking long time sitting", "reason", ctx.Err())
			return
		}
		slog.Info("checking long time sitting.")
		start := app.currentTime()

		{
			if err := app.CheckLongTimeSitting(ctx, true); err != nil {
				app.reportLongTimeSittingFailures(ctx, err)
			}
		}
		if ctx.Err() != nil {
			slog.InfoContext(ctx, "stopped checking long time sitting", "reason", ctx.Err())
			return
		}
		{
			if err := app.CheckLongTimeSitting(ctx, false); err != nil {
				app.reportLongTimeSittingFailures(ctx, err)
			}
		}

		end := app.currentTime()
		duration := end.Sub(start)
		timer := time.NewTimer(timeutil.NoNegativeDuration(minimumInterval - duration))
		select {
		case <-ctx.Done():
			timer.Stop()
			slog.InfoContext(ctx, "stopped checking long time sitting", "reason", ctx.Err())
			return
		case <-timer.C:
		}
	}
}

// reportLongTimeSittingFailures は、居座りチェックの失敗をオーナーへ知らせる。
// まとめて返された失敗は1件ずつ送る。1通にすると、Discord の文字数の上限を超えてすべて届かなくなることがある。
// 止められた後は、送信の待ちが重なって Bot の停止の期限を超えないよう、残りを最初の1件と件数だけの1通にする。
func (app *WorkspaceApp) reportLongTimeSittingFailures(ctx context.Context, err error) {
	failures := []error{err}
	if joined, ok := err.(interface{ Unwrap() []error }); ok { //nolint:errorlint // errors.Join の外側だけをほどく。
		failures = joined.Unwrap()
	}
	for i, failure := range failures {
		rest := len(failures) - i - 1
		stopped := ctx.Err() != nil
		if stopped && rest > 0 {
			failure = fmt.Errorf("%w（停止するため、ほかの%d件の失敗は個別に知らせません）", failure, rest)
		}
		app.MessageToOwnerWithError(context.WithoutCancel(ctx), "in CheckLongTimeSitting", failure)
		if stopped {
			return
		}
	}
}

// unwantedWordCheck は、NG ワードの確認の結果。
type unwantedWordCheck int

const (
	// unwantedWordNone は、一致しなかった（確認できなかった NG ワードがあるときは、エラーも返す）。
	unwantedWordNone unwantedWordCheck = iota
	// unwantedWordNotified は、モデレーターへの通知だけの NG ワードに一致した。発言の処理は続く。
	unwantedWordNotified
	// unwantedWordBlocked は、ブロック対象の NG ワードに一致した。席から外す処理や YouTube でのブロックに失敗しても、発言の処理は止まる。
	unwantedWordBlocked
)

// CheckIfUnwantedWordIncluded は、発言がブロック対象の NG ワードに一致したか（この発言の処理を止めるか）を返す。
// 通知だけの NG ワードに一致した場合は、通知して false を返す。
func (app *WorkspaceApp) CheckIfUnwantedWordIncluded(ctx context.Context, ngWordConfig NGWordConfig, userID, message, channelName string) (bool, error) {
	result, err := app.checkUnwantedWords(ctx, ngWordConfig, userID, message, channelName)
	return result == unwantedWordBlocked, err
}

// checkUnwantedWords は NG ワードを確認し、ブロック（座っていれば退室も）または通知を行う。
// 一致の種別と、確認の途中で起きたエラー（ブロック・通知の実行の失敗を含む）を返す。
// エラーがあっても一致の種別は正しい。使えない正規表現は飛ばして残りを確認し、ブロックの API に失敗しても
// unwantedWordBlocked を返すため、呼び出し側はエラーの有無にかかわらず種別に従う。
func (app *WorkspaceApp) checkUnwantedWords(ctx context.Context, ngWordConfig NGWordConfig, userID, message, channelName string) (unwantedWordCheck, error) {
	// ブロック対象チェック
	found, index, regexErr := utils.ContainsRegexWithIndex(ngWordConfig.blockRegexesForChatMessage, message)
	if found {
		return unwantedWordBlocked, errors.Join(regexErr, app.blockForUnwantedWord(ctx, userID, "発言から禁止ワードを検出、ユーザーをブロックしました。"+
			"\n禁止ワード: `"+ngWordConfig.blockRegexesForChatMessage[index]+"`"+
			"\nチャンネル名: `"+channelName+"`"+
			"\nチャンネルURL: https://youtube.com/channel/"+userID+
			"\nチャット内容: `"+message+"`"+
			"\n日時: "+app.currentTime().String()))
	}
	found, index, err := utils.ContainsRegexWithIndex(ngWordConfig.blockRegexesForChannelName, channelName)
	regexErr = errors.Join(regexErr, err)
	if found {
		return unwantedWordBlocked, errors.Join(regexErr, app.blockForUnwantedWord(ctx, userID, "チャンネル名から禁止ワードを検出、ユーザーをブロックしました。"+
			"\n禁止ワード: `"+ngWordConfig.blockRegexesForChannelName[index]+"`"+
			"\nチャンネル名: `"+channelName+"`"+
			"\nチャンネルURL: https://youtube.com/channel/"+userID+
			"\nチャット内容: `"+message+"`"+
			"\n日時: "+app.currentTime().String()))
	}

	// 通知対象チェック
	found, index, err = utils.ContainsRegexWithIndex(ngWordConfig.notificationRegexesForChatMessage, message)
	regexErr = errors.Join(regexErr, err)
	if found {
		return unwantedWordNotified, errors.Join(regexErr, app.MessageToModerators(ctx, "発言から禁止ワードを検出しました。（通知のみ）"+
			"\n禁止ワード: `"+ngWordConfig.notificationRegexesForChatMessage[index]+"`"+
			"\nチャンネル名: `"+channelName+"`"+
			"\nチャンネルURL: https://youtube.com/channel/"+userID+
			"\nチャット内容: `"+message+"`"+
			"\n日時: "+app.currentTime().String()))
	}
	found, index, err = utils.ContainsRegexWithIndex(ngWordConfig.notificationRegexesForChannelName, channelName)
	regexErr = errors.Join(regexErr, err)
	if found {
		return unwantedWordNotified, errors.Join(regexErr, app.MessageToModerators(ctx, "チャンネルから禁止ワードを検出しました。（通知のみ）"+
			"\n禁止ワード: `"+ngWordConfig.notificationRegexesForChannelName[index]+"`"+
			"\nチャンネル名: `"+channelName+"`"+
			"\nチャンネルURL: https://youtube.com/channel/"+userID+
			"\nチャット内容: `"+message+"`"+
			"\n日時: "+app.currentTime().String()))
	}
	return unwantedWordNone, regexErr
}

// ProcessMessage 入力コマンドを解析して実行
func (app *WorkspaceApp) ProcessMessage(
	ctx context.Context,
	ngWordConfig NGWordConfig,
	commandString string,
	userID string,
	userDisplayName string,
	userProfileImageURL string,
	isChatModerator bool,
	isChatOwner bool,
	isChatMember bool,
) error {
	// メニュー番号の確認は、メニューが0件なら利用者に「番号の誤り」と返してしまうため、コマンドを読む前に止める。
	if app.menuNotLoaded {
		return ErrMenuNotLoaded
	}
	if userID == app.Configs.LiveChatBotChannelID {
		return nil
	}
	receivedAt := app.currentTime()
	app.reportUnreadCommandsOfPastDay(ctx, receivedAt)
	// この発言の処理中に届く答えは、この発言の後で済ませる。先に届いていた分だけを数えておく。
	arrivedResults := len(app.EntryTimeResults())
	if !app.Configs.Constants.YoutubeMembershipEnabled {
		isChatMember = false
	}
	app.SetProcessedUser(userID, userDisplayName, userProfileImageURL, isChatModerator, isChatOwner, isChatMember)
	// コマンドの種類が分かる前の返信の種類。種類が分かった時点で、その種類へ設定し直す。
	ctx = withReplyKind(ctx, "発言の処理中のエラーの案内")

	// check if an unwanted word included
	// ngWordFlagged は、確認が正常に終わらなかった、または通知だけの NG ワードに一致した発言。
	// 発言の処理は続けるが、外部（案内の判定）へは送らない。
	ngWordFlagged := false
	if !isChatModerator && !isChatOwner {
		check, err := app.checkUnwantedWords(ctx, ngWordConfig, userID, commandString, userDisplayName)
		if err != nil {
			app.MessageToOwnerWithError(ctx, "in CheckIfUnwantedWordIncluded", err)
			// continue
			ngWordFlagged = true
		}
		if check == unwantedWordBlocked {
			return nil
		}
		// 同じページに残っている、ブロックの対象にした人の発言を処理しない。NG ワードの確認は先に済ませ、一致すればもう一度ブロックを試みる。
		if app.recentBlocks.contains(userID, app.currentTime()) {
			return nil
		}
		if check == unwantedWordNotified {
			ngWordFlagged = true
		}
	}

	// コマンドの解析
	commandDetails, message := utils.ParseCommandWithOptions(commandString, isChatMember, utils.ParseOptions{
		MyPageEnabled: app.myPageEntryURL != "",
	})

	// cancelWaitIfLeaving は、退室のコマンドを実行できないときに、AI の答えを待っている入室を取りやめる。
	// 退室しようとした人を、後から入室させないため。ほかのコマンドの失敗では、受け付け済みの入室を待ち続ける。
	cancelWaitIfLeaving := func() {
		if commandDetails != nil && commandDetails.CommandType == utils.Out {
			app.discardWaitingOf(userID)
		}
	}

	// 連投で上限を超えた分は、返信も Firestore の読み書きもせずに無視する。
	if !app.allowCommand(ctx, commandDetails) {
		cancelWaitIfLeaving()
		return nil
	}

	// 初回の利用の場合はユーザーデータを初期化
	var user repository.UserDoc
	// registeredAt は、この発言で登録した時刻。登録していなければゼロ値。
	// トランザクションが再試行されたときは、最後に成功した試行の登録結果だけを使う。
	var registeredAt time.Time
	txErr := app.RunTransaction(ctx, func(ctx context.Context, tx *firestore.Transaction) error {
		registeredAt = time.Time{}
		var isRegistered bool
		var err error
		user, isRegistered, err = app.readUserIfRegistered(ctx, tx)
		if err != nil {
			return fmt.Errorf("in readUserIfRegistered(): %w", err)
		}
		if !isRegistered {
			now := app.currentTime()
			if err := app.CreateUser(ctx, tx, now); err != nil {
				return fmt.Errorf("in CreateUser(): %w", err)
			}
			registeredAt = now
		}
		return nil
	})
	if txErr != nil {
		cancelWaitIfLeaving()
		var r reply
		r.add(func(m *i18nmsg.Messages) string { return m.CommandError(userDisplayName) })
		app.postReply(ctx, r, entryErrorLanguageText(commandDetails))
		return fmt.Errorf("in RunTransaction(): %w", txErr)
	}
	app.processedUserJustRegistered = !registeredAt.IsZero()

	// この発言より先に答えが届いていた入室を済ませる。
	// NOTE: この発言で待ちを取りやめる処理（ブロック・退室の失敗）より後に置く。先に済ませると、取りやめるはずの人が入室する。
	// ここまでに return した発言の分は、次の発言か、次の取得までの待ち時間に済ませる。
	app.enterArrivedEntries(ctx, arrivedResults)

	if message != "" { // システム内部のエラーではなく入力コマンド不正のため、nilを返す
		app.replyUnreadableCommand(withReplyKind(ctx, "コマンドの書き方の案内"), commandString, isChatMember, message)
		return nil
	}

	// プレフィックスのない発言はコマンドとして扱わない。確実な書き間違いにだけ案内を返す。
	// 初めての人の発言には、書き間違いの案内の対象でなければ、入室の仕方を 1 回だけ返す。
	if commandDetails.CommandType == utils.NotCommand {
		matchedRule := app.replyMissingPrefixHint(ctx, commandString)
		if app.processedUserJustRegistered && !matchedRule && !ngWordFlagged {
			app.replyFirstChatWelcome(ctx, registeredAt)
		}
		app.submitChatHintJudge(commandString, matchedRule, ngWordFlagged)
		return nil
	}

	if message = app.ValidateCommand(*commandDetails); message != "" {
		app.replyInvalidCommand(withReplyKind(ctx, replyKindOfCommand(commandDetails.CommandType)), commandDetails, message)
		return nil
	}

	if commandDetails.CommandType == utils.InvalidCommand {
		app.countUnreadCommand(commandString, user, receivedAt)
	} else {
		// 本人の前の入室が AI の答えを待っていれば、発言の順番を守るため先に済ませる。
		app.enterWaitingOf(ctx, userID)
	}
	if commandDetails.CommandType == utils.In && app.waitForEntryTime(ctx, &commandDetails.InOption, user, ngWordConfig, ngWordFlagged) {
		return nil
	}

	// コマンドの実行
	if err := app.executeCommand(ctx, commandDetails, commandString); err != nil {
		return err
	}
	// 入室などの結果を返した後に、席番号のつもりの作業名へ別の返信を足す。コマンドの結果は変えない。
	app.replySeatNumberHint(ctx, commandString, commandDetails)
	return nil
}

type delayedMessageContextKey struct{}

// WithDelayedMessage は、発言を投稿から時間がたってから処理することを ctx に持たせる。
// 取得位置の保存の失敗が続いたあとや、再起動して取り直したときなど、投稿から一定の時間が過ぎた発言に使う。
//
// NOTE: 席番号で相手を指す !kick と !block は、投稿の時点と処理の時点で席の人が替わっていると、別の人に当たる。
// 発言者が見た席の人と同じ人だと確かめる手段がないため、遅れて処理する発言では実行せず、もう一度送ってもらう。
// 席番号で相手を指すコマンドを足したら、isSeatTargetedCommand にも足す。
func WithDelayedMessage(ctx context.Context) context.Context {
	return context.WithValue(ctx, delayedMessageContextKey{}, true)
}

// IsDelayedMessage は、ctx が WithDelayedMessage で印を付けられているか。
func IsDelayedMessage(ctx context.Context) bool {
	return ctx.Value(delayedMessageContextKey{}) != nil
}

// isSeatTargetedCommand は、席番号で相手を指して、その時点で席にいる人を処分するコマンドか。
// !check は表示だけなので含めない。
func isSeatTargetedCommand(commandType utils.CommandType) bool {
	return commandType == utils.Kick || commandType == utils.Block
}

// seatTargetedCommandName は、返信に書くコマンド名。
func seatTargetedCommandName(details *utils.CommandDetails) string {
	switch details.CommandType {
	case utils.Kick:
		if details.KickOption.IsTargetMemberSeat {
			return utils.MemberKickCommand
		}
		return utils.KickCommand
	case utils.Block:
		if details.BlockOption.IsTargetMemberSeat {
			return utils.MemberBlockCommand
		}
		return utils.BlockCommand
	default:
		return ""
	}
}

// executeCommand 解析済みのコマンドを実行する
func (app *WorkspaceApp) executeCommand(ctx context.Context, commandDetails *utils.CommandDetails, commandString string) error {
	ctx = withReplyKind(ctx, replyKindOfCommand(commandDetails.CommandType))
	// 権限のない人には、遅れの案内ではなく今までどおりの権限エラーを返す（各コマンドの権限確認に任せる）。
	if IsDelayedMessage(ctx) && app.ProcessedUserIsModeratorOrOwner && isSeatTargetedCommand(commandDetails.CommandType) {
		app.MessageToLiveChat(ctx, i18nmsg.CommandDelayedTarget(app.ProcessedUserDisplayName, seatTargetedCommandName(commandDetails)))
		return nil
	}
	// commandDetailsに基づいて命令処理
	switch commandDetails.CommandType {
	case utils.NotCommand:
		return nil
	case utils.InvalidCommand:
		return nil
	case utils.In:
		return app.In(ctx, &commandDetails.InOption)
	case utils.Out:
		return app.Out(ctx)
	case utils.Info:
		return app.ShowUserInfo(ctx, &commandDetails.InfoOption)
	case utils.My:
		if commandDetails.MyHasNoArgs {
			app.MessageToLiveChat(ctx, i18nmsg.CommandMyGuide(app.ProcessedUserDisplayName, utils.InfoCommand, utils.MyCommand))
			return nil
		}
		return app.My(ctx, commandDetails.MyOptions)
	case utils.Change:
		return app.Change(ctx, &commandDetails.ChangeOption)
	case utils.Seat:
		return app.ShowSeatInfo(ctx, &commandDetails.SeatOption)
	case utils.Report:
		return app.Report(ctx, &commandDetails.ReportOption)
	case utils.Kick:
		return app.Kick(ctx, &commandDetails.KickOption)
	case utils.Check:
		return app.Check(ctx, &commandDetails.CheckOption)
	case utils.Block:
		return app.Block(ctx, &commandDetails.BlockOption)
	case utils.More:
		return app.More(ctx, &commandDetails.MoreOption)
	case utils.Break:
		return app.Break(ctx, &commandDetails.BreakOption)
	case utils.Resume:
		return app.Resume(ctx, &commandDetails.ResumeOption)
	case utils.Rank:
		app.ReplyRankEnded(ctx)
		return nil
	case utils.Order:
		return app.Order(ctx, &commandDetails.OrderOption)
	case utils.Clear:
		return app.Clear(ctx)
	case utils.MyPage:
		app.ReplyMyPageEntry(ctx)
		return nil
	default:
		return errors.New("Unknown command: " + commandString)
	}
}
