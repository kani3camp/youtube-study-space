package workspaceapp

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"reflect"
	"time"

	"cloud.google.com/go/firestore"
	"google.golang.org/api/option"

	"app.modules/core/hintjudge"
	"app.modules/core/i18n"
	i18nmsg "app.modules/core/i18n/typed"
	"app.modules/core/moderatorbot"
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

	ProcessedUserID                 string
	ProcessedUserDisplayName        string
	ProcessedUserProfileImageURL    string
	ProcessedUserIsModeratorOrOwner bool
	ProcessedUserIsMember           bool

	SortedMenuItems []repository.MenuDoc // メニューコードで昇順ソートして格納

	nowFunc func() time.Time // テストの時刻注入用

	// missingPrefixHints は `!` の付け忘れへの案内の返信頻度を制限する（メモリ上のみ）。
	missingPrefixHints replylimit.Limiter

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

	// workNameTrendOpenAIBaseURL は作業トレンド集計の OpenAI 接続先を差し替えるテスト用の注入点。
	// 空のときは SDK のデフォルトエンドポイントを使う。
	workNameTrendOpenAIBaseURL string
}

// Configs WorkspaceApp生成時に初期化すべきフィールド値
type Configs struct {
	Constants repository.ConstantsConfigDoc

	LiveChatBotChannelID string
}

func NewWorkspaceApp(ctx context.Context, interactive bool, clientOption option.ClientOption) (*WorkspaceApp, error) {
	if err := i18n.LoadLocaleFolderFS(); err != nil {
		return nil, fmt.Errorf("in LoadLocaleFolderFS(): %w", err)
	}

	slog.InfoContext(ctx, "initializing firestore client...")
	firestoreController, err := repository.NewFirestoreController(ctx, clientOption)
	if err != nil {
		return nil, fmt.Errorf("in NewFirestoreController(): %w", err)
	}

	// credentials
	slog.InfoContext(ctx, "reading credentials config...")
	credentialsDoc, err := firestoreController.ReadCredentialsConfig(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("in ReadCredentialsConfig(): %w", err)
	}

	// YouTube live chatbot
	slog.InfoContext(ctx, "initializing youtube live chat bot...")
	liveChatBot, err := youtubebot.NewYoutubeLiveChatBot(credentialsDoc.YoutubeLiveChatID, firestoreController, ctx)
	if err != nil {
		return nil, fmt.Errorf("in NewYoutubeLiveChatBot(): %w", err)
	}

	discordOwnerBot, err := moderatorbot.NewDiscordBot(credentialsDoc.DiscordOwnerBotToken, credentialsDoc.DiscordOwnerBotTextChannelID)
	if err != nil {
		return nil, fmt.Errorf("in NewDiscordBot(): %w", err)
	}

	discordSharedBot, err := moderatorbot.NewDiscordBot(credentialsDoc.DiscordSharedBotToken, credentialsDoc.DiscordSharedBotTextChannelID)
	if err != nil {
		return nil, fmt.Errorf("in NewDiscordBot(): %w", err)
	}

	// discord bot for logging
	discordSharedLogBot, err := moderatorbot.NewDiscordBot(credentialsDoc.DiscordSharedBotToken, credentialsDoc.DiscordSharedBotLogChannelID)
	if err != nil {
		return nil, fmt.Errorf("in NewDiscordBot(): %w", err)
	}

	// core constant values
	slog.InfoContext(ctx, "reading system constants config...")
	constantsConfig, err := firestoreController.ReadSystemConstantsConfig(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("in ReadSystemConstantsConfig(): %w", err)
	}

	configs := Configs{
		Constants:            constantsConfig,
		LiveChatBotChannelID: credentialsDoc.YoutubeBotChannelID,
	}

	// 全ての項目が初期化できているか確認
	v := reflect.ValueOf(configs.Constants)
	var uninitializedFields []string
	for i := 0; i < v.NumField(); i++ {
		if v.Field(i).IsZero() {
			fieldName := v.Type().Field(i).Name
			fieldValue := fmt.Sprintf("%v", v.Field(i))
			uninitializedFields = append(uninitializedFields, fieldName+" = "+fieldValue)
		}
	}

	if interactive && len(uninitializedFields) > 0 {
		fmt.Println("The following fields may not be initialized:")
		for _, field := range uninitializedFields {
			fmt.Println("- " + field)
		}
		fmt.Println("Continue? (yes / no)")
		var s string
		_, err := fmt.Scanln(&s)
		if err != nil {
			return nil, fmt.Errorf("in fmt.Scanln(): %w", err)
		}
		if s != "yes" {
			return nil, errors.New("aborted")
		}
	}

	slog.InfoContext(ctx, "reading menu docs...")
	sortedMenuItems, err := firestoreController.ReadAllMenuDocsOrderByCode(ctx)
	if err != nil {
		return nil, fmt.Errorf("in ReadAllMenuDocsOrderByCode(): %w", err)
	}

	return &WorkspaceApp{
		Configs:            &configs,
		Repository:         firestoreController,
		LiveChatBot:        liveChatBot,
		alertOwnerBot:      discordOwnerBot,
		alertModeratorsBot: discordSharedBot,
		logModeratorsBot:   discordSharedLogBot,
		SortedMenuItems:    sortedMenuItems,
		nowFunc:            nil,

		transferCollectionHistoryFunc: nil,
	}, nil
}

func (app *WorkspaceApp) currentTime() time.Time {
	if app.nowFunc != nil {
		return app.nowFunc()
	}
	return timeutil.JstNow()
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
func (app *WorkspaceApp) RunTransaction(ctx context.Context, f func(ctx context.Context, tx *firestore.Transaction) error) error {
	var hooks *afterCommitHooks
	err := app.Repository.FirestoreClient().RunTransaction(ctx, func(txCtx context.Context, tx *firestore.Transaction) error {
		hooks = &afterCommitHooks{}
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
}

func (app *WorkspaceApp) CloseFirestoreClient() {
	if err := app.Repository.FirestoreClient().Close(); err != nil {
		slog.Error("failed close firestore client.")
	} else {
		slog.Info("successfully closed firestore client.")
	}
}

// GoroutineCheckLongTimeSitting 長時間座席占有検出ループ。ctx がキャンセルされると、実行中のチェックを終えた時点で戻る。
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
				app.MessageToOwnerWithError(ctx, "in CheckLongTimeSitting", err)
			}
		}
		if ctx.Err() != nil {
			slog.InfoContext(ctx, "stopped checking long time sitting", "reason", ctx.Err())
			return
		}
		{
			if err := app.CheckLongTimeSitting(ctx, false); err != nil {
				app.MessageToOwnerWithError(ctx, "in CheckLongTimeSitting", err)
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

// unwantedWordCheck は、NG ワードの確認の結果。
type unwantedWordCheck int

const (
	// unwantedWordNone は、一致しなかった（または確認が途中で失敗した）。
	unwantedWordNone unwantedWordCheck = iota
	// unwantedWordNotified は、モデレーターへの通知だけの NG ワードに一致した。発言の処理は続く。
	unwantedWordNotified
	// unwantedWordBlocked は、ブロック対象の NG ワードに一致した。発言の処理は止まる。
	unwantedWordBlocked
)

// CheckIfUnwantedWordIncluded は、発言がブロック対象の NG ワードに一致したか（ブロックしたか）を返す。
// 通知だけの NG ワードに一致した場合は、通知して false を返す。
func (app *WorkspaceApp) CheckIfUnwantedWordIncluded(ctx context.Context, ngWordConfig NGWordConfig, userID, message, channelName string) (bool, error) {
	result, err := app.checkUnwantedWords(ctx, ngWordConfig, userID, message, channelName)
	return result == unwantedWordBlocked, err
}

// checkUnwantedWords は NG ワードを確認し、ブロックまたは通知を行う。
// 一致の種別と、確認の途中で起きたエラー（ブロック・通知の実行の失敗を含む）を返す。
func (app *WorkspaceApp) checkUnwantedWords(ctx context.Context, ngWordConfig NGWordConfig, userID, message, channelName string) (unwantedWordCheck, error) {
	// ブロック対象チェック
	found, index, err := utils.ContainsRegexWithIndex(ngWordConfig.blockRegexesForChatMessage, message)
	if err != nil {
		return unwantedWordNone, fmt.Errorf("check chat message against block regexes: %w", err)
	}
	if found {
		if err := app.BanUser(ctx, userID); err != nil {
			return unwantedWordNone, fmt.Errorf("in BanUser(): %w", err)
		}
		return unwantedWordBlocked, app.LogToModerators(ctx, "発言から禁止ワードを検出、ユーザーをブロックしました。"+
			"\n禁止ワード: `"+ngWordConfig.blockRegexesForChatMessage[index]+"`"+
			"\nチャンネル名: `"+channelName+"`"+
			"\nチャンネルURL: https://youtube.com/channel/"+userID+
			"\nチャット内容: `"+message+"`"+
			"\n日時: "+app.currentTime().String())
	}
	found, index, err = utils.ContainsRegexWithIndex(ngWordConfig.blockRegexesForChannelName, channelName)
	if err != nil {
		return unwantedWordNone, fmt.Errorf("in ContainsRegexWithIndex(): %w", err)
	}
	if found {
		if err := app.BanUser(ctx, userID); err != nil {
			return unwantedWordNone, fmt.Errorf("in BanUser(): %w", err)
		}
		return unwantedWordBlocked, app.LogToModerators(ctx, "チャンネル名から禁止ワードを検出、ユーザーをブロックしました。"+
			"\n禁止ワード: `"+ngWordConfig.blockRegexesForChannelName[index]+"`"+
			"\nチャンネル名: `"+channelName+"`"+
			"\nチャンネルURL: https://youtube.com/channel/"+userID+
			"\nチャット内容: `"+message+"`"+
			"\n日時: "+app.currentTime().String())
	}

	// 通知対象チェック
	found, index, err = utils.ContainsRegexWithIndex(ngWordConfig.notificationRegexesForChatMessage, message)
	if err != nil {
		return unwantedWordNone, fmt.Errorf("in ContainsRegexWithIndex(): %w", err)
	}
	if found {
		return unwantedWordNotified, app.MessageToModerators(ctx, "発言から禁止ワードを検出しました。（通知のみ）"+
			"\n禁止ワード: `"+ngWordConfig.notificationRegexesForChatMessage[index]+"`"+
			"\nチャンネル名: `"+channelName+"`"+
			"\nチャンネルURL: https://youtube.com/channel/"+userID+
			"\nチャット内容: `"+message+"`"+
			"\n日時: "+app.currentTime().String())
	}
	found, index, err = utils.ContainsRegexWithIndex(ngWordConfig.notificationRegexesForChannelName, channelName)
	if err != nil {
		return unwantedWordNone, fmt.Errorf("in ContainsRegexWithIndex(): %w", err)
	}
	if found {
		return unwantedWordNotified, app.MessageToModerators(ctx, "チャンネルから禁止ワードを検出しました。（通知のみ）"+
			"\n禁止ワード: `"+ngWordConfig.notificationRegexesForChannelName[index]+"`"+
			"\nチャンネル名: `"+channelName+"`"+
			"\nチャンネルURL: https://youtube.com/channel/"+userID+
			"\nチャット内容: `"+message+"`"+
			"\n日時: "+app.currentTime().String())
	}
	return unwantedWordNone, nil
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
	if userID == app.Configs.LiveChatBotChannelID {
		return nil
	}
	if !app.Configs.Constants.YoutubeMembershipEnabled {
		isChatMember = false
	}
	app.SetProcessedUser(userID, userDisplayName, userProfileImageURL, isChatModerator, isChatOwner, isChatMember)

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
		if check == unwantedWordNotified {
			ngWordFlagged = true
		}
	}

	// 初回の利用の場合はユーザーデータを初期化
	txErr := app.RunTransaction(ctx, func(ctx context.Context, tx *firestore.Transaction) error {
		isRegistered, err := app.IfUserRegistered(ctx, tx)
		if err != nil {
			return fmt.Errorf("in IfUserRegistered(): %w", err)
		}
		if !isRegistered {
			if err := app.CreateUser(ctx, tx); err != nil {
				return fmt.Errorf("in CreateUser(): %w", err)
			}
		}
		return nil
	})
	if txErr != nil {
		app.MessageToLiveChat(ctx, i18nmsg.CommandError(app.ProcessedUserDisplayName))
		return fmt.Errorf("in RunTransaction(): %w", txErr)
	}

	// コマンドの解析
	commandDetails, message := utils.ParseCommandWithOptions(commandString, isChatMember, utils.ParseOptions{
		MyPageEnabled: app.myPageEntryURL != "",
	})
	if message != "" { // システム内部のエラーではなく入力コマンド不正のため、nilを返す
		app.MessageToLiveChat(ctx, i18nmsg.CommonSir(app.ProcessedUserDisplayName)+message)
		return nil
	}

	// プレフィックスのない発言はコマンドとして扱わない。確実な書き間違いにだけ案内を返す。
	if commandDetails.CommandType == utils.NotCommand {
		matchedRule := app.replyMissingPrefixHint(ctx, commandString)
		app.submitChatHintJudge(commandString, matchedRule, ngWordFlagged)
		return nil
	}

	if message = app.ValidateCommand(*commandDetails); message != "" {
		app.MessageToLiveChat(ctx, i18nmsg.CommonSir(app.ProcessedUserDisplayName)+message)
		return nil
	}

	// コマンドの実行
	return app.executeCommand(ctx, commandDetails, commandString)
}

// executeCommand 解析済みのコマンドを実行する
func (app *WorkspaceApp) executeCommand(ctx context.Context, commandDetails *utils.CommandDetails, commandString string) error {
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
		return app.Rank(ctx, commandDetails)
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
