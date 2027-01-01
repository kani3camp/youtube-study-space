package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"math"
	"os"
	"os/signal"
	"sync"
	"syscall"
	"time"

	"app.modules/core/repository"
	"app.modules/core/workspaceapp"
	"app.modules/internal/logging"

	"app.modules/core/wordsreader"
	"app.modules/core/youtubebot"

	"google.golang.org/api/option"
	"google.golang.org/api/youtube/v3"

	"app.modules/core/timeutil"
	"app.modules/core/utils"
)

const (
	MaxRetryIntervalSeconds      = 300
	RetryIntervalCalculationBase = 1.2
)

// sittingInitAttempts は、居座り防止の初期化を、最初に続けて試す回数の上限。
// Bot 本体は同じ外部サービスで数秒前に初期化できているため、一時的な失敗なら数回の再試行で直る。
const sittingInitAttempts = 3

// sittingInitMaxWait は、居座り防止の初期化の再試行の間隔の上限。
const sittingInitMaxWait = 10 * time.Minute

// sittingInitRetryWait は、居座り防止の初期化が failures 回失敗したあとの待ち時間（2秒、4秒、…、最長10分）。
func sittingInitRetryWait(failures int) time.Duration {
	return min(time.Duration(1<<min(failures, 20))*time.Second, sittingInitMaxWait)
}

// sittingApp は、居座り防止が使う WorkspaceApp の操作。
type sittingApp interface {
	CloseFirestoreClient()
	MessageToOwner(ctx context.Context, message string)
	GoroutineCheckLongTimeSitting(ctx context.Context)
}

// ownerNotifier は、オーナーへの通知。
type ownerNotifier interface {
	MessageToOwner(ctx context.Context, message string)
	MessageToOwnerWithError(ctx context.Context, message string, err error)
}

// sittingOptions は、居座り防止の初期化が失敗したときの扱い。
type sittingOptions struct {
	// keepRetrying が true なら、最初の試行の上限を超えても失敗とせず、チャットの処理は続けたまま、
	// 間隔を延ばしながら（最長 sittingInitMaxWait）試し続ける。オーナーへは、初めて諦めたときと、直ったときに1回ずつ知らせる。
	// false なら、上限まで試して失敗したら、失敗を返す。
	keepRetrying bool
	owner        ownerNotifier
	retryWait    func(failures int) time.Duration
}

// stopOnSittingFailure は、居座り防止の起動の失敗による停止を依頼してから、オーナーへ知らせる。
// 通知やログの出力が長引いても、停止の期限（drainTimeout）の開始が遅れないよう、停止の依頼を先にする。
func stopOnSittingFailure(requestStop, notifyOwner func()) {
	requestStop()
	notifyOwner()
}

// CheckLongTimeSitting は、stopCtx がキャンセルされるまで居座りチェックを繰り返す。
// 初期化に失敗したときは、options に従って、失敗を返すか、試し続ける。停止の合図で中断したときは nil を返す。
func CheckLongTimeSitting(stopCtx context.Context, newApp func(ctx context.Context) (sittingApp, error), options sittingOptions) error {
	// NOTE: 初期化に渡した ctx は YouTube の認証トークンの更新にも使われ続けるため、停止の合図でキャンセルされるものを渡さない。
	ctx := context.WithoutCancel(stopCtx)
	init := func() (sittingApp, error) {
		app, err := newApp(ctx)
		if err != nil {
			// ログの出力が戻らないとき（watchStopSignals の NOTE を参照）も、失敗を返して停止の依頼へ進めるよう、出力を待たない。
			go slog.ErrorContext(ctx, "failed core.NewWorkspaceApp()", logging.ErrorClassAttrs("workspace_init_failed", err)...)
		}
		return app, err
	}
	app, err := retryInit(stopCtx, sittingInitAttempts, options.retryWait, init)
	var recoveredAfter string // 空でなければ、失敗が続いたあとに起動できた
	if err != nil {
		if stopCtx.Err() != nil {
			return nil
		}
		if !options.keepRetrying {
			return temporaryError(fmt.Errorf("initialize long time sitting checker: %w", err))
		}
		since := time.Now()
		failures := sittingInitAttempts
		noticeCtx, cancelNotice := startupNoticeContext(ctx)
		options.owner.MessageToOwnerWithError(noticeCtx, fmt.Sprintf("居座り防止の起動に%d回続けて失敗しました。チャットの処理は続けます。最長%d分の間隔で自動で試し続け、起動できたら1回お知らせします。最新のエラー", failures, int(sittingInitMaxWait.Minutes())), err)
		cancelNotice()
		// 待ち時間は、最初の試行の続きから延ばしていく。
		waitOrStop(stopCtx, options.retryWait(sittingInitAttempts))
		app, err = retryInit(stopCtx, 0, func(n int) time.Duration {
			failures = sittingInitAttempts + n
			return options.retryWait(failures)
		}, init)
		if err != nil { // 無制限の再試行が終わるのは、停止の合図があったときだけ
			return nil
		}
		recoveredAfter = fmt.Sprintf("居座り防止が起動しました。起動に失敗していた時間は%sです（%d回）。", failureDuration(time.Since(since)), failures)
	}
	defer app.CloseFirestoreClient()

	// 初期化の途中で停止を頼まれていたら、起動したとも復旧したとも知らせず、居座りチェックも始めない。
	if stopCtx.Err() != nil {
		return nil
	}

	noticeCtx, cancelNotice := startupNoticeContext(ctx)
	defer cancelNotice()
	if recoveredAfter != "" {
		options.owner.MessageToOwner(noticeCtx, recoveredAfter)
	} else {
		app.MessageToOwner(noticeCtx, "居座り防止プログラムが起動しました。")
	}

	app.GoroutineCheckLongTimeSitting(stopCtx)
	return nil
}

func CalculateRetryIntervalSec(base float64, numContinuousFailed int) float64 {
	return math.Min(MaxRetryIntervalSeconds, math.Pow(base, float64(numContinuousFailed)))
}

// botSteps は、Bot の起動の手順。外部サービスにつながる部分を、初期化の失敗の扱いをテストするために差し替えられるようにしている。
type botSteps struct {
	newApp            func(ctx context.Context) (*workspaceapp.WorkspaceApp, error)
	closeApp          func(app *workspaceapp.WorkspaceApp)
	prepare           func(ctx context.Context, app *workspaceapp.WorkspaceApp)
	loadNGWords       func(ctx context.Context, app *workspaceapp.WorkspaceApp) (*ngWords, error)
	reportInitFailure func(ctx context.Context, app *workspaceapp.WorkspaceApp, message string, err error)
	// serve は、起動の通知から停止までを受け持つ。終了コードを伴うエラーは、そのまま Bot のエラーになる。
	serve func(ctx context.Context, app *workspaceapp.WorkspaceApp, words *ngWords) error
}

// newChatApp は、チャットを処理する WorkspaceApp を作る。
func newChatApp(ctx context.Context, config bootConfig, unattended bool) (*workspaceapp.WorkspaceApp, error) {
	if unattended {
		return withTerminalReplyLog(workspaceapp.NewWorkspaceAppUnattended(ctx, config.projectID, config.clientOption))
	}
	return withTerminalReplyLog(workspaceapp.NewWorkspaceApp(ctx, true, config.clientOption))
}

// newSittingApp は、居座り防止の WorkspaceApp を作る。
func newSittingApp(ctx context.Context, config bootConfig, unattended bool) (*workspaceapp.WorkspaceApp, error) {
	if unattended {
		return withTerminalReplyLog(workspaceapp.NewWorkspaceAppForProject(ctx, config.projectID, config.clientOption))
	}
	return withTerminalReplyLog(workspaceapp.NewWorkspaceApp(ctx, false, config.clientOption))
}

// withTerminalReplyLog は、返信の全文をログに出すようにする。Bot のログは配信用 PC の端末にだけ出る。
func withTerminalReplyLog(app *workspaceapp.WorkspaceApp, err error) (*workspaceapp.WorkspaceApp, error) {
	if err != nil {
		return nil, err
	}
	app.LogReplyText()
	return app, nil
}

// Bot は、初期化から停止までを行う。初期化に失敗したときや、起動後に居座り防止を始められなかったときは、終了コードを伴うエラーを返す。
// 停止の合図による正常な終了では nil を返す。
func Bot(config bootConfig, unattended bool) error {
	ctx, clientOption := config.ctx, config.clientOption
	return runBot(ctx, botSteps{
		newApp: func(ctx context.Context) (*workspaceapp.WorkspaceApp, error) {
			return newChatApp(ctx, config, unattended)
		},
		closeApp: func(app *workspaceapp.WorkspaceApp) { app.CloseFirestoreClient() },
		prepare: func(ctx context.Context, app *workspaceapp.WorkspaceApp) {
			app.ConfigureMyPageEntryURL(ctx, os.Getenv(utils.MyPageEntryURLEnv))
			app.ConfigureMenuCatalog(ctx, os.Getenv(workspaceapp.MenuCatalogURLEnv))
			utils.LogSeatAppearanceWriterCapability(ctx)
		},
		loadNGWords: func(ctx context.Context, app *workspaceapp.WorkspaceApp) (*ngWords, error) {
			return loadNGWords(ctx, clientOption, app.Configs.Constants.BotConfigSpreadsheetID, app)
		},
		reportInitFailure: func(ctx context.Context, app *workspaceapp.WorkspaceApp, message string, err error) {
			app.MessageToOwnerWithError(ctx, message, err)
		},
		serve: func(ctx context.Context, app *workspaceapp.WorkspaceApp, words *ngWords) error {
			return serveBot(ctx, config, unattended, app, words)
		},
	})
}

func runBot(ctx context.Context, steps botSteps) error {
	app, err := steps.newApp(ctx)
	if err != nil {
		slog.ErrorContext(ctx, "failed core.NewWorkspaceApp()", logging.ErrorClassAttrs("workspace_init_failed", err)...)
		return classifyInitError(fmt.Errorf("initialize workspace app: %w", err))
	}
	defer steps.closeApp(app)

	steps.prepare(ctx, app)

	words, err := steps.loadNGWords(ctx, app)
	if err != nil {
		noticeCtx, cancelNotice := startupNoticeContext(ctx)
		steps.reportInitFailure(noticeCtx, app, "NG ワードの読み込みに失敗したため、Bot を起動できませんでした。最新のエラー", err)
		cancelNotice()
		return temporaryError(fmt.Errorf("load NG word config: %w", err))
	}

	return steps.serve(ctx, app, words)
}

// serveBot は、起動を通知してから、停止の合図を受けるまでチャットを処理する。
func serveBot(ctx context.Context, config bootConfig, unattended bool, app *workspaceapp.WorkspaceApp, words *ngWords) error {
	noticeCtx, cancelNotice := startupNoticeContext(ctx)
	app.MessageToOwner(noticeCtx, fmt.Sprintf("Botが起動しました。\n全規制ワード数: %d", words.current().Count()))
	cancelNotice()
	noticeCtx, cancelNotice = startupNoticeContext(ctx)
	words.notifyStartupProblems(noticeCtx)
	cancelNotice()

	// ここより前の停止の合図では、OS の既定の動きですぐ終わる。処理中の発言がなく、起動時の入力待ちも止められるようにするためである。
	stopCtx, requestStop := context.WithCancel(ctx)
	defer requestStop()
	signals := make(chan os.Signal, 2) // 1回目と2回目の合図を取りこぼさない大きさ
	signal.Notify(signals, os.Interrupt, syscall.SIGTERM)
	go watchStopSignals(ctx.Done(), signals, requestStop, os.Exit)

	var background sync.WaitGroup
	// 居座り防止処理を並行実行。初期化できなかったときの扱いは、CheckLongTimeSitting を参照。
	// 入力なしの起動では、監督役の再起動に任せるため、失敗したら Bot ごと、停止の合図と同じ期限つきの経路で止める。
	var sittingErr error // background.Wait のあとで読む
	background.Go(func() {
		newApp := func(ctx context.Context) (sittingApp, error) { return newSittingApp(ctx, config, unattended) }
		options := sittingOptions{keepRetrying: !unattended, owner: app, retryWait: sittingInitRetryWait}
		if err := CheckLongTimeSitting(stopCtx, newApp, options); err != nil {
			sittingErr = err
			stopOnSittingFailure(func() { requestStopByFailure(signals, "居座り防止を起動できなかった") }, func() {
				noticeCtx, cancelNotice := startupNoticeContext(ctx)
				defer cancelNotice()
				app.MessageToOwnerWithError(noticeCtx, fmt.Sprintf("居座り防止の起動に%d回続けて失敗したため、Bot を終了します。自動再起動の設定があれば、しばらくして再起動します。繰り返す場合はエラーの内容を確認してください。最新のエラー", sittingInitAttempts), err)
			})
		}
	})
	// 希望席数の照合を並行実行（読み取りとログだけ）
	background.Go(func() {
		app.GoroutineCheckDesiredSeatsParity(stopCtx, os.Getenv(workspaceapp.SeatParityRoomConfigEnv))
	})

	// NG ワードのシートの変更を並行して反映する。読み取りが遅くても、チャットの処理は待たせない。
	background.Go(func() { words.watch(stopCtx) })

	// 案内が必要な発言かを判定して件数だけを数える試験機能。既定ではオフで、環境変数が count のときだけ動く。
	stopChatHintJudge := app.StartChatHintJudge(ctx, os.Getenv)
	defer stopChatHintJudge()

	// 作業名に書かれた時間を AI に読ませる機能。既定ではオフで、環境変数が on のときだけ動く。
	app.StartEntryTimeAI(ctx, os.Getenv)

	// 中国語（繁体字）か韓国語で書いた人へ、その言語で返事をする機能。既定ではオンで、環境変数が off のときは全員に日本語で返す。
	app.StartReplyLanguage(ctx, os.Getenv)

	// DEV のテスト配信だけ、チャットした全員をメンバーとして扱う（認証情報と Firestore の接続先がどちらも DEV のときだけ有効）。
	treatAllChatAsMembers := configureDevTreatAllChatAsMembersForConnection(ctx, os.Getenv(DevTreatAllChatAsMembersEnv), config.clientOption, app.Repository.FirestoreClient())

	loop := chatLoop{
		app:                   app,
		ngWordConfig:          words.current,
		treatAllChatAsMembers: treatAllChatAsMembers,
		checkMaxSeats:         newSeatCheck(app, os.Getenv),
		refreshMenuCatalog:    app.RefreshMenuCatalog,
		maxSeatsInterval:      time.Duration(app.Configs.Constants.CheckDesiredMaxSeatsIntervalSec) * time.Second,
		minPollingInterval:    time.Duration(app.Configs.Constants.SleepIntervalMilli) * time.Millisecond,
	}
	loop.run(ctx, stopCtx)
	app.ReportUnreadCommands(ctx)

	// 居座り防止処理が席を移動している途中なら、その席の案内まで終わるのを待つ。
	background.Wait()
	app.WaitUnreadCommandReports()
	if sittingErr != nil {
		return sittingErr
	}
	slog.InfoContext(ctx, "取得済みの発言を処理し終えたため、終了します。")
	return nil
}

// newSeatCheck は、席数を定期的に調整する処理を返す。環境変数で部屋構成を指定したときだけ、Bot が計算した希望席数を使う。
func newSeatCheck(app *workspaceapp.WorkspaceApp, getenv func(string) string) func(ctx context.Context) {
	if control := workspaceapp.NewBotSeatControl(app, getenv(workspaceapp.SeatControlRoomConfigEnv)); control != nil {
		return control.Check
	}
	return func(ctx context.Context) { checkDesiredMaxSeats(ctx, app) }
}

// desiredMaxSeatsReadTimeout は、席数を変える必要があるかを調べる読み取りの期限。チャットの取得と同じループで動くため、
// 応答が止まったときに、チャットの処理と、取得の失敗の通知を止め続けないようにする。
const desiredMaxSeatsReadTimeout = 20 * time.Second

// checkDesiredMaxSeats は、希望席数が現在の席数と違えば席数を調整する。
func checkDesiredMaxSeats(ctx context.Context, app *workspaceapp.WorkspaceApp) {
	slog.Info("checking desired max seats")
	readCtx, cancel := context.WithTimeout(ctx, desiredMaxSeatsReadTimeout)
	defer cancel()
	constants, err := app.Repository.ReadSystemConstantsConfig(readCtx, nil)
	if err != nil {
		if errors.Is(readCtx.Err(), context.DeadlineExceeded) {
			// 確認のたびに通知が届かないよう、期限切れはログにだけ残す。Firestore につながらないことは、取得位置の読み取りの失敗として知らせる。
			slog.WarnContext(ctx, "timed out reading desired max seats", logging.ErrorClassAttrs("seat_check_timeout", err)...)
			return
		}
		app.MessageToOwnerWithError(ctx, "app.firestoreController.ReadSystemConstantsConfig(ctx)でエラー", err)
		return
	}
	if constants.DesiredMaxSeats != constants.MaxSeats || constants.DesiredMemberMaxSeats != constants.MemberMaxSeats {
		if err := app.AdjustMaxSeats(ctx); err != nil {
			app.MessageToOwnerWithError(ctx, "failed app.AdjustMaxSeats()", err)
		}
	}
}

// chatApp は、チャットの取得と処理のループが使う WorkspaceApp の操作。
type chatApp interface {
	GetLiveChatPosition(ctx context.Context) (repository.LiveChatPosition, error)
	SaveLiveChatPosition(ctx context.Context, position repository.LiveChatPosition) error
	MarkBotActive(ctx context.Context)
	ListLiveChatMessages(ctx context.Context, position repository.LiveChatPosition) (youtubebot.LiveChatPage, error)
	ProcessMessage(ctx context.Context, ngWordConfig workspaceapp.NGWordConfig, commandString, userID, userDisplayName, userProfileImageURL string, isChatModerator, isChatOwner, isChatMember bool) error
	EntryTimeResults() <-chan workspaceapp.EntryTimeResult
	EnterWithTimeResult(ctx context.Context, result workspaceapp.EntryTimeResult)
	FinishWaitingEntries(ctx context.Context)
	MessageToLiveChat(ctx context.Context, message string)
	WelcomeNewMember(ctx context.Context, liveChatID string, publishedAt time.Time)
	MessageToOwner(ctx context.Context, message string)
	MessageToOwnerWithError(ctx context.Context, message string, err error)
}

// chatLoop は、チャットを取得して処理するループ。
type chatLoop struct {
	app chatApp
	// ngWordConfig は、使用中の NG ワードの設定を返す。1ページの途中で設定が変わらないよう、ページごとに1回だけ呼ぶ。
	ngWordConfig func() workspaceapp.NGWordConfig
	// treatAllChatAsMembers が true のとき、発言者を YouTube API の値にかかわらずメンバーとして ProcessMessage へ渡す。
	treatAllChatAsMembers bool
	checkMaxSeats         func(ctx context.Context)
	// refreshMenuCatalog は、注文メニューの一覧を必要なら読み直す。取得先が未設定なら何もしない。nil なら呼ばない。
	refreshMenuCatalog func(ctx context.Context)
	maxSeatsInterval   time.Duration
	minPollingInterval time.Duration

	// deferredResults は、停止の合図と同時に受け取った AI の答え。取得元の位置を戻した後に入室を済ませる。
	deferredResults []workspaceapp.EntryTimeResult
}

// run は stopCtx がキャンセルされるまでチャットの取得と処理を繰り返す。
// stopCtx のキャンセルは、新しい取得を始めないことと、待ち時間と取得位置の読み取りを切り上げることだけに使う。
// 取得済みのページと、AI の答えを待っている入室は、キャンセルされない ctx で最後まで処理する。
func (l *chatLoop) run(ctx, stopCtx context.Context) {
	stopped := false
	defer func() {
		if stopped { // 停止の合図による正常な終了
			return
		}
		l.app.MessageToLiveChat(ctx, "エラーが起きたため終了します。お手数ですが管理者に連絡してください。")
		l.app.MessageToOwner(ctx, "app stopped!!")
	}()

	lastCheckedDesiredMaxSeats := timeutil.JstNow()

	pageTokenNotice := fetchFailureNotice{app: l.app, name: "チャットの取得位置の読み取り"}
	chatNotice := fetchFailureNotice{app: l.app, name: "チャットの取得"}
	saveNotice := fetchFailureNotice{app: l.app, name: "チャットの取得位置の保存", impact: "直るまで、全コマンドの処理を止めています。"}

	// held は、取得したが、次の取得位置を保存できず、まだ処理していないページ。なければ nil。
	// 保存できない間は、ページを持ち続けて保存だけを再試行する。取り直さないので、その間に配信が終わっても、取得済みの発言は失われない。
	// NOTE: ここで Firestore から読み直すと、保存は済んだのに応答だけ失われていたとき、処理していないページを飛ばしてしまう。
	var held *heldPage

	// lastSaved は、最後に保存できた取得位置。
	// unsureSaves は、保存の失敗が返ったことのある取得位置。応答だけが失われた保存は、後の保存より遅れて書き込まれることがある。
	var lastSaved repository.LiveChatPosition
	unsureSaves := map[repository.LiveChatPosition]bool{}

	for stopCtx.Err() == nil {
		// 注文メニューの一覧を読み直す。読み直すのは前回から60秒たったときだけで、1回の取得は2秒で打ち切られる。
		if l.refreshMenuCatalog != nil {
			l.refreshMenuCatalog(ctx)
			// 読み直しと、替わったことの通知の間に停止の合図を受けたら、席数の確認も保存の再試行も始めない。
			if stopCtx.Err() != nil {
				break
			}
		}

		// max_seatsを変えるか確認
		if timeutil.JstNow().After(lastCheckedDesiredMaxSeats.Add(l.maxSeatsInterval)) {
			l.checkMaxSeats(ctx)
			lastCheckedDesiredMaxSeats = timeutil.JstNow()
		}

		var from repository.LiveChatPosition
		var page youtubebot.LiveChatPage
		var lastChatFetched time.Time
		if held != nil {
			from, page, lastChatFetched = held.from, held.page, held.fetchedAt
		} else {
			// 取得位置の読み取り
			var err error
			from, err = readLiveChatPosition(stopCtx, l.app)
			if err != nil {
				// 停止の合図で中断した読み取りは、失敗として数えず、知らせない。
				if stopCtx.Err() != nil {
					break
				}
				pageTokenNotice.failed(ctx, err)
				waitSeconds := CalculateRetryIntervalSec(RetryIntervalCalculationBase, pageTokenNotice.count)
				l.waitOrStop(ctx, stopCtx, time.Duration(waitSeconds)*time.Second)
				continue
			}
			pageTokenNotice.succeeded(ctx, time.Now())

			// 遅れて書き込まれた古い位置から取得すると、処理済みの発言をもう一度処理してしまうため、最後に保存できた位置から続ける。
			// ほかの位置（返信側が切り替えた新しい配信など）には、そのまま従う。
			if from != lastSaved && unsureSaves[from] {
				slog.WarnContext(ctx, "ignored a page token written late by a failed save")
				from = lastSaved
			}

			// 席数の確認や取得位置の読み取りの間に停止の合図を受けたら、新しく取得しない。
			if stopCtx.Err() != nil {
				break
			}

			// fetch chat messages
			page, lastChatFetched, err = fetchLiveChatPage(ctx, l.app, from)
			if err != nil {
				chatNotice.failed(ctx, err)
				// 取得の失敗はこの Bot が知らせているので、YouTube の不調を、配信監視に Bot の停止と取り違えさせない。
				// 停止の合図を受けた後は記録が要らないので、待たずに終われるよう stopCtx を渡す。
				l.app.MarkBotActive(stopCtx)
				waitSeconds := CalculateRetryIntervalSec(RetryIntervalCalculationBase, chatNotice.count)
				l.waitOrStop(ctx, stopCtx, time.Duration(waitSeconds)*time.Second)
				continue
			}
			chatNotice.succeeded(ctx, lastChatFetched)
		}

		// 次の取得位置を保存できたときだけ、ページのメッセージを処理する。
		var saveRetryInterval time.Duration
		if err := saveLiveChatPosition(ctx, l.app, page.Next); err != nil {
			saveNotice.failed(ctx, err)
			unsureSaves[page.Next] = true
			held = &heldPage{from: from, page: page, fetchedAt: lastChatFetched}
			saveRetryInterval = time.Duration(CalculateRetryIntervalSec(RetryIntervalCalculationBase, saveNotice.count)) * time.Second
		} else {
			// 復旧の通知には、保存が成功した時刻を渡す（持っていたページの取得時刻ではない）。
			saveNotice.succeeded(ctx, time.Now())
			lastSaved = page.Next
			held = nil
			processLiveChatPage(ctx, l.app, l.ngWordConfig(), l.treatAllChatAsMembers, page)
		}

		// 前回の取得時刻から、YouTube指定のポーリング間隔と設定上の最小間隔のうち長い方だけ待つ
		pollingInterval := time.Duration(page.PollingIntervalMillis) * time.Millisecond
		sleepInterval := timeutil.NoNegativeDuration(max(pollingInterval, l.minPollingInterval) - time.Since(lastChatFetched))
		sleepInterval = max(sleepInterval, saveRetryInterval)
		slog.Info(fmt.Sprintf("waiting for %.2f seconds...\n\n", sleepInterval.Seconds()))
		l.waitOrStop(ctx, stopCtx, sleepInterval)
	}

	// 持っているページは処理しない。保存は済んだのに応答だけ失われていると、次の起動は処理していないページの先から始まる。
	// そうならないように、取得元の位置を戻す。配信が切り替わったページ（取得元と ID が違う）は、前の配信の位置に戻さない。
	if held != nil && held.from.LiveChatID == held.page.Next.LiveChatID {
		// Firestore が応答しないと、強制終了までの時間を使い切ってしまうため、期限を付ける。
		restoreCtx, cancel := context.WithTimeout(ctx, restorePositionTimeout)
		err := l.app.SaveLiveChatPosition(restoreCtx, held.from)
		cancel()
		if err != nil {
			slog.WarnContext(ctx, "failed to restore the page token of the unprocessed page", logging.ErrorClassAttrs("save_failed", err)...)
		}
	}
	// 位置を戻すほうを先にする。入室の処理が停止の期限までに終わらなくても、処理していないページを次の起動へ残すためである。
	for _, result := range l.deferredResults {
		l.app.EnterWithTimeResult(ctx, result)
	}
	l.deferredResults = nil
	l.app.FinishWaitingEntries(ctx)
	stopped = true
}

// heldPage は、取得済みで、次の取得位置を保存できていないページ。
type heldPage struct {
	from      repository.LiveChatPosition // このページの取得元。停止のときに戻す
	page      youtubebot.LiveChatPage
	fetchedAt time.Time
}

// readPositionTimeout は、取得位置の読み取り1回の期限。Firestore につながらない間、読み取りはエラーを返さずに待ち続けるため、
// 期限がないと、失敗の通知も再試行も始まらない。チャットの取得の期限（youtubebot の defaultReadTimeout）と同じ長さにする。
const readPositionTimeout = 30 * time.Second

// readLiveChatPosition は、取得位置を期限つきで読み取る。読み取りだけで何も変えないため、停止の合図ですぐ中断する。
func readLiveChatPosition(stopCtx context.Context, app chatApp) (repository.LiveChatPosition, error) {
	ctx, cancel := context.WithTimeout(stopCtx, readPositionTimeout)
	defer cancel()
	position, err := app.GetLiveChatPosition(ctx)
	if err != nil {
		return repository.LiveChatPosition{}, fmt.Errorf("get live chat position: %w", err)
	}
	return position, nil
}

// savePositionTimeout は、取得位置の保存1回の期限。応答が返らない間も、続けて失敗したことを1分以内に知らせ、
// 停止の合図を受けたときに、取得元の位置を戻す保存（restorePositionTimeout）と合わせても強制終了の期限（drainTimeout）の半分で済む長さにする。
const savePositionTimeout = 20 * time.Second

// saveLiveChatPosition は、取得位置を期限つきで保存する。エラーが返っても、保存されていないとは限らない。
func saveLiveChatPosition(ctx context.Context, app chatApp, position repository.LiveChatPosition) error {
	ctx, cancel := context.WithTimeout(ctx, savePositionTimeout)
	defer cancel()
	if err := app.SaveLiveChatPosition(ctx, position); err != nil {
		return fmt.Errorf("save live chat position: %w", err)
	}
	return nil
}

// fetchLiveChatPage は position からチャットを1ページ取得する。メッセージは処理しない。
func fetchLiveChatPage(ctx context.Context, app chatApp, position repository.LiveChatPosition) (youtubebot.LiveChatPage, time.Time, error) {
	page, err := app.ListLiveChatMessages(ctx, position)
	if err != nil {
		return youtubebot.LiveChatPage{}, time.Time{}, fmt.Errorf("fetch live chat page: %w", err)
	}
	return page, time.Now(), nil
}

// restorePositionTimeout は、停止のときに、持っているページの取得元の位置を戻す保存の期限。
const restorePositionTimeout = 10 * time.Second

// delayedMessageThreshold は、発言の投稿から処理までの時間がこれを超えたら、遅れて処理する発言として扱う長さ。
// 通常のポーリング間隔（数秒〜10秒ほど）と、YouTube と Bot の時計のずれ、処理の待ち時間で、普段の発言を止めない長さにする。
// 長くするほど、席の人が替わっていても処分が通る時間が延びる。
const delayedMessageThreshold = 90 * time.Second

// chatMessageIsDelayed は、発言の投稿から now までが delayedMessageThreshold を超えているか。
// 投稿時刻が取れない、または解析できないときは、いつ投稿されたか分からないため、遅れているものとして扱う。
func chatMessageIsDelayed(chatMessage *youtube.LiveChatMessage, now time.Time) bool {
	publishedAt, ok := youtubebot.ExtractPublishedAt(chatMessage)
	return !ok || now.Sub(publishedAt) > delayedMessageThreshold
}

// processLiveChatPage は、取得したページのメッセージを処理する。呼び出し元は、page.Next を保存できたあとに呼ぶ。
//
// NOTE: 保存できないまま処理すると、次の取得か次の起動で同じ発言をもう一度処理する。席番号で相手を選ぶ !block や !kick は、
// 二度目に別の人に当たり得る。処理のあとに保存する順番にしても、途中で強制終了したときに同じことが起きる。
// 取得位置の保存の失敗が続いたり、再起動して取り直したりすると、発言の処理は投稿から遅れる。その間に席の人が替わり得るため、
// 投稿から delayedMessageThreshold を超えた発言（投稿時刻が取れないものを含む）には、遅れて処理する印を付け、
// 席番号で相手を指す処分系コマンドを実行しない（workspaceapp.WithDelayedMessage）。ページ単位ではなく発言ごとの時刻で見るのは、
// 保存が直った後のページや、再起動後に取り直したページにも、古い発言が入るため。
func processLiveChatPage(ctx context.Context, app chatApp, ngWordConfig workspaceapp.NGWordConfig, treatAllChatAsMembers bool, page youtubebot.LiveChatPage) {
	if page.SkippedMessages > 0 {
		app.MessageToOwner(ctx, fmt.Sprintf("チャットを途中から取得し直しました（配信の切り替えなど）。それまでの発言%d件は、処理済みか分からないため処理していません（スーパーチャットなどがあっても、通知は送っていません）。",
			page.SkippedMessages))
	}

	// process the command (includes not command)
	for _, chatMessage := range page.Messages {
		if youtubebot.IsFanFundingEvent(chatMessage) {
			app.MessageToOwner(ctx, youtubebot.FormatFanFundingEventMessage(chatMessage))
		}
		if youtubebot.IsNewMembership(chatMessage) {
			if publishedAt, ok := youtubebot.ExtractPublishedAt(chatMessage); ok {
				app.WelcomeNewMember(ctx, page.Next.LiveChatID, publishedAt)
			}
		}

		// only if chatMessage has text message content
		if !youtubebot.HasTextMessageByAuthor(chatMessage) {
			continue
		}

		messageCtx := workspaceapp.WithSourceLiveChatID(ctx, page.Next.LiveChatID)
		if chatMessageIsDelayed(chatMessage, time.Now()) {
			messageCtx = workspaceapp.WithDelayedMessage(messageCtx)
		}
		message := youtubebot.ExtractTextMessageByAuthor(chatMessage)
		channelID := youtubebot.ExtractAuthorChannelID(chatMessage)
		displayName := youtubebot.ExtractAuthorDisplayName(chatMessage)
		profileImageURL := youtubebot.ExtractAuthorProfileImageURL(chatMessage)
		isModerator := youtubebot.IsChatMessageByModerator(chatMessage)
		isOwner := youtubebot.IsChatMessageByOwner(chatMessage)
		isMember := chatAuthorIsMember(youtubebot.IsChatMessageByMember(chatMessage), isOwner, treatAllChatAsMembers)
		if err := app.ProcessMessage(messageCtx, ngWordConfig, message, channelID, displayName, profileImageURL, isModerator, isOwner, isMember); err != nil {
			app.MessageToOwnerWithError(ctx, "error in ProcessMessage()", err)
		}
	}
}

// loadNGWords は、NG ワードのシートを読み、以後の読み直しに使う ngWords を返す。
func loadNGWords(ctx context.Context, clientOption option.ClientOption, spreadsheetID string, owner ownerNotifier) (*ngWords, error) {
	slog.InfoContext(ctx, "reading NG words...")
	reader, err := wordsreader.NewSpreadsheetReader(ctx, spreadsheetID, "01", "02", clientOption)
	if err != nil {
		return nil, fmt.Errorf("in NewSpreadsheetReader(): %w", err)
	}
	words := &ngWords{read: reader.Read, owner: owner}
	if err := words.load(ctx); err != nil {
		return nil, fmt.Errorf("read NG words: %w", err)
	}
	return words, nil
}

// run は、Bot を起動して終了コードを返す。
func run(args []string, in io.Reader, out, errOut io.Writer) int {
	options, err := parseLaunchOptions(args, errOut)
	if err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		writeLine(errOut, "youtube-bot: %v", err)
		return exitCodeOf(err)
	}

	config, err := Init(options, in, out)
	if err != nil {
		writeLine(errOut, "youtube-bot: %v", err)
		return exitCodeOf(err)
	}

	if err := Bot(config, options.unattended()); err != nil {
		writeLine(errOut, "youtube-bot: %v", err)
		return exitCodeOf(err)
	}
	return 0
}

func main() {
	os.Exit(run(os.Args[1:], os.Stdin, os.Stdout, os.Stderr))
}
