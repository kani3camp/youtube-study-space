package guardians

import (
	"context"
	"fmt"
	"log/slog"
	"slices"
	"time"

	"golang.org/x/oauth2"
	"google.golang.org/api/option"
	"google.golang.org/api/youtube/v3"

	"app.modules/core/moderatorbot"
	"app.modules/core/repository"
	"app.modules/internal/logging"
)

type LiveStreamChecker struct {
	repository    repository.Repository
	alertOwnerBot moderatorbot.MessageBot
	credentials   repository.CredentialsConfigDoc

	// youtubeOptions は YouTube API の接続先を差し替えるテスト用の注入点。空のときは credentials で本物へ接続する。
	youtubeOptions []option.ClientOption
	now            func() time.Time
}

// NewLiveStreamChecker は、配信の確認とオーナーへの通知に要る認証設定だけを読んで初期化する。
// NOTE: メニューなど、監視に関係のない設定を読まない。それらの読み取りの失敗で監視まで止まるため。
func NewLiveStreamChecker(ctx context.Context, repo repository.Repository) (*LiveStreamChecker, error) {
	credentials, err := repo.ReadCredentialsConfig(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("read credentials config: %w", err)
	}
	ownerBot, err := moderatorbot.NewDiscordBot(credentials.DiscordOwnerBotToken, credentials.DiscordOwnerBotTextChannelID,
		moderatorbot.EnvironmentLabel(ctx, repo.FirestoreClient()))
	if err != nil {
		return nil, fmt.Errorf("create owner Discord bot: %w", err)
	}
	return &LiveStreamChecker{
		repository:     repo,
		alertOwnerBot:  ownerBot,
		credentials:    credentials,
		youtubeOptions: nil,
		now:            time.Now,
	}, nil
}

func (checker *LiveStreamChecker) CloseFirestoreClient() {
	if err := checker.repository.FirestoreClient().Close(); err != nil {
		slog.Error("failed close firestore client.", logging.ErrorClassAttrs("firestore_close_failed", err)...)
	}
}

func (checker *LiveStreamChecker) newYouTubeService(ctx context.Context) (*youtube.Service, error) {
	options := checker.youtubeOptions
	if len(options) == 0 {
		config := &oauth2.Config{
			ClientID:     checker.credentials.YoutubeChannelClientID,
			ClientSecret: checker.credentials.YoutubeChannelClientSecret,
			Endpoint: oauth2.Endpoint{
				TokenURL: "https://accounts.google.com/o/oauth2/token",
			},
		}
		token := &oauth2.Token{
			TokenType:    "Bearer",
			RefreshToken: checker.credentials.YoutubeChannelRefreshToken,
		}
		options = []option.ClientOption{option.WithTokenSource(config.TokenSource(ctx, token))}
	}
	service, err := youtube.NewService(ctx, options...)
	if err != nil {
		return nil, &logging.ClassifiedError{Message: "youtube.NewService", Cause: err}
	}
	return service, nil
}

// problemKind は監視結果の種類。配信の異常の種類は通知の記録に保存するため、値を変えない。
type problemKind string

const (
	problemNone           problemKind = ""                 // 正常
	problemNoBroadcast    problemKind = "no_broadcast"     // 配信中の枠がない
	problemStreamNotFound problemKind = "stream_not_found" // 枠に対応するストリームがない
	problemInputStopped   problemKind = "input_stopped"    // 入力の状態が異常
	problemInputUnhealthy problemKind = "input_unhealthy"  // 入力は届いているが品質が悪い
	problemCheckFailed    problemKind = "check_failed"     // 確認そのものに失敗し、配信の状態が分からない
	problemBotStopped     problemKind = "bot_stopped"      // Bot が動いていない。ほかの種類とは同時に起きる
)

// CheckResult は1回分の監視結果。
type CheckResult struct {
	problem     problemKind
	description string // 通知に書く異常の説明
	err         error  // problemCheckFailed のときだけ。本文は失敗した処理の名前だけで、原因は Unwrap で取り出す
}

// broadcasting は、配信中の枠があると確かめられたかを返す。
func (result CheckResult) broadcasting() bool {
	return result.problem != problemNoBroadcast && result.problem != problemCheckFailed
}

// Check は配信中の枠と、枠に対応するストリームの状態を1回ずつ取得して、監視結果にまとめる。
func (checker *LiveStreamChecker) Check(ctx context.Context) CheckResult {
	result, err := checker.check(ctx)
	if err != nil {
		result = CheckResult{
			problem:     problemCheckFailed,
			description: "監視ができていません。配信の状態は分かりません",
			err:         err,
		}
	}
	if result.problem != problemNone {
		attrs := []any{"problem", string(result.problem)}
		if err != nil {
			attrs = append(attrs, "operation", err.Error())
			attrs = append(attrs, logging.ErrorAttrs(err)...)
		}
		// NOTE: ERROR にしない。ERROR のログはそのままオーナーの Discord に届くため、Report で絞った通知が毎分に戻る。
		slog.WarnContext(ctx, "live stream problem found", attrs...)
	}
	return result
}

// check が返すエラーは logging.ClassifiedError だけにする。
// API や OAuth の応答の本文が、ログや通知に混ざらないようにするため。
func (checker *LiveStreamChecker) check(ctx context.Context) (CheckResult, error) {
	service, err := checker.newYouTubeService(ctx)
	if err != nil {
		return CheckResult{}, err
	}

	broadcasts, err := youtube.NewLiveBroadcastsService(service).
		List([]string{"snippet", "contentDetails"}).BroadcastStatus("active").Context(ctx).Do()
	if err != nil {
		return CheckResult{}, &logging.ClassifiedError{Message: "broadcasts.List", Cause: err}
	}
	if len(broadcasts.Items) == 0 {
		return CheckResult{problem: problemNoBroadcast, description: "配信中のライブ配信が見つかりません"}, nil
	}

	var boundStreamIDs []string
	for _, broadcast := range broadcasts.Items {
		slog.Info("active broadcast info.",
			"id", broadcast.Id,
			"BoundStreamId", broadcast.ContentDetails.BoundStreamId,
			"title", broadcast.Snippet.Title,
		)
		if id := broadcast.ContentDetails.BoundStreamId; id != "" && !slices.Contains(boundStreamIDs, id) {
			boundStreamIDs = append(boundStreamIDs, id)
		}
	}
	streamByID := make(map[string]*youtube.LiveStream)
	if len(boundStreamIDs) > 0 {
		streams, err := youtube.NewLiveStreamsService(service).
			List([]string{"status"}).Id(boundStreamIDs...).Context(ctx).Do()
		if err != nil {
			return CheckResult{}, &logging.ClassifiedError{Message: "streams.List", Cause: err}
		}
		for _, stream := range streams.Items {
			streamByID[stream.Id] = stream
		}
	}

	// 枠が複数あるときは、どれか1つでも異常なら異常とする。品質の低下より、止まっていることを優先する。
	var worst CheckResult
	for _, broadcast := range broadcasts.Items {
		result := evaluateStream(streamByID[broadcast.ContentDetails.BoundStreamId])
		if worst.problem == problemNone || (worst.problem == problemInputUnhealthy && result.problem != problemNone) {
			worst = result
		}
	}
	return worst, nil
}

func evaluateStream(stream *youtube.LiveStream) CheckResult {
	if stream == nil {
		return CheckResult{problem: problemStreamNotFound, description: "ライブ配信に映像を送るストリームが見つかりません"}
	}
	streamStatus, healthStatus := "不明", "不明"
	if stream.Status != nil {
		streamStatus = stream.Status.StreamStatus
		if stream.Status.HealthStatus != nil {
			healthStatus = stream.Status.HealthStatus.Status
		}
	}
	slog.Info("live stream status.", "liveStreamId", stream.Id, "streamStatus", streamStatus, "healthStatus", healthStatus)

	detail := fmt.Sprintf("（ストリームの状態: %s、品質: %s）", streamStatus, healthStatus)
	switch {
	case streamStatus != "active" && streamStatus != "ready":
		return CheckResult{problem: problemInputStopped, description: "配信の入力に異常があります" + detail}
	case healthStatus != "good" && healthStatus != "ok":
		return CheckResult{problem: problemInputUnhealthy, description: "配信の入力の品質が悪くなっています" + detail}
	}
	return CheckResult{}
}
