package workspaceapp

import (
	"context"
	"log/slog"
	"slices"
	"strings"
	"time"

	"app.modules/core/entrytime"
	"app.modules/core/openaiapi"
	"app.modules/core/repository"
	"app.modules/core/utils"
)

// EntryTimeAIModeEnv は、`!in 数学 30分` のように作業名へ書かれた時間を AI に読ませるか（off / on）を選ぶ Bot の環境変数。
// 未設定は off と同じ。
const EntryTimeAIModeEnv = "ENTRY_TIME_AI_MODE"

const (
	// maxEntryTimeRequests は、同時に AI へ聞く件数の上限。
	maxEntryTimeRequests = 8
	// entryTimeRequestsPerHour は、1 時間に AI へ聞く件数の上限。費用が想定を超えないようにする。
	entryTimeRequestsPerHour = 200
	// 続けて entryTimeFailureThreshold 回答えを受け取れなかったら、entryTimePause の間は聞かない。障害の間、毎回待たせないため。
	entryTimeFailureThreshold = 5
	entryTimePause            = 5 * time.Minute
)

// entryTimeAI は、作業名に書かれた時間を AI に聞き、答えを待つ入室を預かる。
//
// 並行に動かすのは AI との通信だけにする。入室の処理は ProcessedUser* などの共有状態を使うため、
// 答えはチャネルで受け取り、ProcessMessage と同じ goroutine から 1 件ずつ処理する。
// results 以外のフィールドは、その goroutine だけが読み書きする。
type entryTimeAI struct {
	reader  *entrytime.Reader
	waiting []*waitingEntry // 届いた順。1 人 1 件まで
	// results は通信 1 件につき必ず 1 回受け取る。容量が同時件数の上限と同じなので、送る側は待たない。
	results chan EntryTimeResult

	inFlight    int // 通信中か、結果をまだ受け取っていない件数
	windowStart time.Time
	windowCalls int

	consecutiveFailures int
	pausedUntil         time.Time
}

// waitingEntry は、AI の答えを待っている入室。発言した時点の情報だけで、今までどおりの入室もできる。
type waitingEntry struct {
	user         processedUser
	option       *utils.InOption
	ngWordConfig NGWordConfig
}

// EntryTimeResult は、AI へ聞いた 1 件の結果。EnterWithTimeResult へ渡す。
type EntryTimeResult struct {
	entry   *waitingEntry
	reading *entrytime.Reading // 退室までの時間として読み取れなかったときは nil
	failed  bool               // 失敗や時間切れで、答えを受け取れなかった
}

// processedUser は、処理中の発言の本人の情報（WorkspaceApp の ProcessedUser*）。
type processedUser struct {
	id, displayName, profileImageURL string
	isModeratorOrOwner, isMember     bool
	// justRegistered は、その発言で本人を新規登録したか。答えを待った入室も、済ませる場面の発言ではなく、入室を頼んだ発言のものを使う。
	justRegistered bool
}

func (app *WorkspaceApp) processedUser() processedUser {
	return processedUser{
		id:                 app.ProcessedUserID,
		displayName:        app.ProcessedUserDisplayName,
		profileImageURL:    app.ProcessedUserProfileImageURL,
		isModeratorOrOwner: app.ProcessedUserIsModeratorOrOwner,
		isMember:           app.ProcessedUserIsMember,
		justRegistered:     app.processedUserJustRegistered,
	}
}

func (app *WorkspaceApp) setProcessedUser(user processedUser) {
	app.ProcessedUserID = user.id
	app.ProcessedUserDisplayName = user.displayName
	app.ProcessedUserProfileImageURL = user.profileImageURL
	app.ProcessedUserIsModeratorOrOwner = user.isModeratorOrOwner
	app.ProcessedUserIsMember = user.isMember
	app.processedUserJustRegistered = user.justRegistered
}

// StartEntryTimeAI は、環境変数が on のときだけ、作業名に書かれた時間を AI に読ませる機能を有効にする。
// on なのに API キーがない、またはモードの値が不正なときは、無効のまま警告を 1 回だけ出し、Bot の起動は続ける。
//
// 呼ぶのは、チャットの処理を始める前の 1 回だけ。
func (app *WorkspaceApp) StartEntryTimeAI(ctx context.Context, getenv func(string) string) {
	switch strings.ToLower(strings.TrimSpace(getenv(EntryTimeAIModeEnv))) {
	case "", "off":
		return
	case "on":
	default:
		slog.WarnContext(ctx, "entry time AI disabled: invalid mode", "error_class", "entry_time_ai_invalid_mode", "env", EntryTimeAIModeEnv)
		return
	}
	apiKey := strings.TrimSpace(getenv(openaiapi.EnvAPIKey))
	if apiKey == "" {
		slog.WarnContext(ctx, "entry time AI disabled: api key is missing", "error_class", "entry_time_ai_missing_api_key", "env", openaiapi.EnvAPIKey)
		return
	}
	app.entryTimeAI = &entryTimeAI{
		reader:  entrytime.NewReader(apiKey, "", app.entryTimeHTTPClient),
		results: make(chan EntryTimeResult, maxEntryTimeRequests),
	}
	slog.InfoContext(ctx, "entry time AI started")
}

// EntryTimeResults は、AI の答えが届くチャネルを返す。無効のときは nil で、受信しても何も届かない。
func (app *WorkspaceApp) EntryTimeResults() <-chan EntryTimeResult {
	if app.entryTimeAI == nil {
		return nil
	}
	return app.entryTimeAI.results
}

// EnterWithTimeResult は、答えを待っていた入室を済ませる。すでに済んだか取りやめた入室なら何もしない。
// 読み取れなかったとき、または時間を除いた作業名が NG ワードに当たるときは、発言のとおりに入室させる。
func (app *WorkspaceApp) EnterWithTimeResult(ctx context.Context, result EntryTimeResult) {
	ai := app.entryTimeAI
	if ai == nil {
		return
	}
	ai.inFlight--
	ai.recordOutcome(ctx, app.currentTime(), result.failed)
	index := slices.Index(ai.waiting, result.entry)
	if index < 0 {
		return
	}
	reading := result.reading
	if reading != nil && !result.entry.ngWordConfig.allowsWorkName(reading.WorkName) {
		reading = nil
	}
	app.enterWaiting(ctx, index, reading)
}

// FinishWaitingEntries は、答えを待っている入室をすべて済ませる。Bot を止める前に呼ぶ。
// まだ答えが届いていない入室は、発言のとおりに入室させる。
func (app *WorkspaceApp) FinishWaitingEntries(ctx context.Context) {
	app.enterReadyEntries(ctx)
	for app.entryTimeAI != nil && len(app.entryTimeAI.waiting) > 0 {
		app.enterWaiting(ctx, 0, nil)
	}
}

// enterReadyEntries は、答えが届いている入室だけを済ませる。
func (app *WorkspaceApp) enterReadyEntries(ctx context.Context) {
	app.enterArrivedEntries(ctx, len(app.EntryTimeResults()))
}

// enterArrivedEntries は、届いた答えを古い順に count 件受け取り、それぞれの入室を済ませる。
// 受け取るのは ProcessMessage と同じ goroutine だけなので、数えた後に減ることはなく、受信は待たない。
func (app *WorkspaceApp) enterArrivedEntries(ctx context.Context, count int) {
	for range count {
		app.EnterWithTimeResult(ctx, <-app.EntryTimeResults())
	}
}

// enterWaitingOf は、userID の待っている入室があれば、答えを待たずに発言のとおりに入室させる。
func (app *WorkspaceApp) enterWaitingOf(ctx context.Context, userID string) {
	if index := app.waitingIndex(userID); index >= 0 {
		app.enterWaiting(ctx, index, nil)
	}
}

// discardWaitingOf は、userID の待っている入室があれば取りやめる。
func (app *WorkspaceApp) discardWaitingOf(userID string) {
	if index := app.waitingIndex(userID); index >= 0 {
		app.entryTimeAI.waiting = slices.Delete(app.entryTimeAI.waiting, index, index+1)
	}
}

func (app *WorkspaceApp) waitingIndex(userID string) int {
	if app.entryTimeAI == nil {
		return -1
	}
	return slices.IndexFunc(app.entryTimeAI.waiting, func(entry *waitingEntry) bool { return entry.user.id == userID })
}

// enterWaiting は、index 番目の待ちを取り除いてから、本人として入室させる。
// 先に取り除くため、同じ発言で 2 回入室することはない。処理中の発言の本人の情報は、終わったら元に戻す。
func (app *WorkspaceApp) enterWaiting(ctx context.Context, index int, reading *entrytime.Reading) {
	// 呼ばれる場面（次の発言の処理中、ループの待ち、停止の前）によらず、入室の返信として扱う。
	ctx = withReplyKind(ctx, replyKindOfCommand(utils.In))
	entry := app.entryTimeAI.waiting[index]
	app.entryTimeAI.waiting = slices.Delete(app.entryTimeAI.waiting, index, index+1)

	defer app.setProcessedUser(app.processedUser())
	app.setProcessedUser(entry.user)
	if err := app.enterOrMoveSeat(ctx, entry.option, nil, reading); err != nil {
		app.MessageToOwnerWithError(ctx, "error in entry after reading time", err)
	}
}

// waitForEntryTime は、作業名に書かれた時間を AI に聞くべき入室なら、聞き始めて true を返す。
// true のときは、答えが届いてから入室させる。false のときは、呼び出し元が今すぐ入室させる。
//
// ngWordFlagged は、NG ワードの確認が正常に終わらなかった、または通知だけの NG ワードに一致した発言か。
// user は、処理中の本人のユーザー文書。
func (app *WorkspaceApp) waitForEntryTime(ctx context.Context, option *utils.InOption, user repository.UserDoc, ngWordConfig NGWordConfig, ngWordFlagged bool) bool {
	ai := app.entryTimeAI
	// 席番号つきの入室は、答えを待つ間に後から発言した人へ席を取られることがあるため、待たせない。
	if ai == nil || option.IsSeatIDSet || option.MinWorkOrderOption.IsDurationMinSet {
		return false
	}
	// モデレーターとオーナーの発言は NG ワードを確認していないため、外部へ送らない。
	if ngWordFlagged || app.ProcessedUserIsModeratorOrOwner || (option.IsMemberSeat && !app.ProcessedUserIsMember) {
		return false
	}
	constants := app.Configs.Constants
	candidate, ok := entrytime.Detect(option.MinWorkOrderOption.WorkName, constants.MinWorkTimeMin, constants.MaxWorkTimeMin)
	if !ok || candidate.Minutes == app.defaultWorkMin(user) || !ai.hasCapacity(app.currentTime()) {
		return false
	}
	// 全角を半角にそろえて初めて NG ワードに当たる作業名を、外部へ送らない。
	if !ngWordConfig.allowsWorkName(candidate.WorkName) {
		return false
	}
	// 座っている人には読み取った時間を使わない（enterOrMoveSeat）ので、待たせない。読み取れないときも同じ。
	isInMemberRoom, isInGeneralRoom, err := app.IsUserInRoom(ctx, nil, app.ProcessedUserID)
	if err != nil || isInMemberRoom || isInGeneralRoom {
		return false
	}

	ai.ask(ctx, candidate, &waitingEntry{user: app.processedUser(), option: option, ngWordConfig: ngWordConfig})
	return true
}

// recordOutcome は、聞いた結果を数え、答えを受け取れないことが続いたら、しばらく聞かないようにする。
func (ai *entryTimeAI) recordOutcome(ctx context.Context, now time.Time, failed bool) {
	if !failed {
		ai.consecutiveFailures = 0
		return
	}
	ai.consecutiveFailures++
	if ai.consecutiveFailures < entryTimeFailureThreshold {
		return
	}
	ai.consecutiveFailures = 0
	ai.pausedUntil = now.Add(entryTimePause)
	slog.WarnContext(ctx, "entry time AI paused after consecutive failures",
		"error_class", "entry_time_ai_paused", "pause_seconds", int(entryTimePause.Seconds()))
}

// hasCapacity は、休止中でなく、同時件数と 1 時間の上限に空きがあるかを返す。1 時間の枠は、過ぎたあとの最初の呼び出しで数え直す。
func (ai *entryTimeAI) hasCapacity(now time.Time) bool {
	if now.Before(ai.pausedUntil) {
		return false
	}
	if now.Sub(ai.windowStart) >= time.Hour {
		ai.windowStart = now
		ai.windowCalls = 0
	}
	return ai.inFlight < maxEntryTimeRequests && ai.windowCalls < entryTimeRequestsPerHour
}

// ask は、entry を待ちに加えて AI に聞き始める。別の goroutine へ渡すのは candidate だけで、WorkspaceApp には触れさせない。
func (ai *entryTimeAI) ask(ctx context.Context, candidate entrytime.Candidate, entry *waitingEntry) {
	ai.waiting = append(ai.waiting, entry)
	ai.inFlight++
	ai.windowCalls++
	go func() {
		result := EntryTimeResult{entry: entry, failed: true} // panic したときも失敗に数える
		defer func() {
			if recover() != nil { // panic の値は作業名を含み得るためログに出さない
				slog.ErrorContext(ctx, "entry time AI recovered from panic", "error_class", "panic_recovered")
			}
			ai.results <- result
		}()
		reading, ok, err := ai.reader.Read(ctx, candidate)
		if ok {
			result.reading = &reading
		}
		result.failed = err != nil
	}()
}
