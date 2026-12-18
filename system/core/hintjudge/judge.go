// Package hintjudge は、ライブチャットの発言に「使い方の案内が必要か」を OpenAI の Decisions API で判定し、
// 返信はせずに件数だけを数える試験機能を提供する。
//
// 守ること:
//   - 外部へ送るのは発言の本文だけ。名前・チャンネル ID・アイコン・メッセージ ID・配信 ID は渡さない。
//   - 本文、発言ごとの判定結果・確率・時刻・利用者は、ログ・Discord・Firestore のどれにも残さない。
//     残すのは集計（件数と応答時間の p95）だけ。エラーのログにも要求・応答の中身を含めない。
//   - チャットの処理を待たせない。判定は有界の待ち行列と少数のワーカーで行い、満杯なら捨てて数える。
//   - 返信するモードは存在しない。
package hintjudge

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"sync"
	"time"

	"github.com/openai/openai-go/v2" // imported as openai
	"github.com/openai/openai-go/v2/option"

	"app.modules/core/replylimit"
	"app.modules/core/timeutil"
)

// ownerNotifyTimeout は、1 日 1 回の集計をオーナーへ送る 1 回あたりの期限。停止の合図の後も、この時間だけは送信を待つ。
const ownerNotifyTimeout = 5 * time.Second

// Message は判定へ渡す発言。判定への入口で値をコピーして渡し、WorkspaceApp の共有状態は参照しない。
type Message struct {
	// Text は発言の本文。外部へ送るのはこれだけ。
	Text string
	// SenderKey は頻度の制限を数えるための利用者の識別子。外部へは送らず、メモリ上だけで使う。
	SenderKey string
	// IsModeratorOrOwner はモデレーター・オーナーの発言か。
	IsModeratorOrOwner bool
	// IsBot は Bot 自身の発言か。
	IsBot bool
	// GuidedByRule は、ルール（utils.DetectMissingPrefixHint）がすでに案内の対象と判定した発言か。
	// 呼び出し元が案内の返信に使った判定結果をそのまま渡す。その発言は外部へ送らない。
	GuidedByRule bool
	// NGWordUnchecked は、NG ワードの確認が正常に終わらなかった、またはモデレーターへの通知だけの NG ワードに一致した発言か。
	// その発言は外部へ送らない。
	NGWordUnchecked bool
}

// Config は Judge の設定。ゼロ値のフィールドは既定値になる。
type Config struct {
	// APIKey は OpenAI の API キー。
	APIKey string
	// BaseURL は API の接続先。空のときは公式のエンドポイント。テストの差し替え用。
	BaseURL string
	// HTTPClient は HTTP の実行に使うクライアント。nil のときは SDK の既定。
	HTTPClient option.HTTPClient
	// Logger は process log の出力先。nil のときは slog.Default()。
	Logger *slog.Logger
	// Now は現在時刻の取得。nil のときは time.Now。呼び出し上限・停止・頻度の制限・集計の区切りに使う。
	Now func() time.Time
	// NotifyOwner は 1 日 1 回の集計をオーナーへ送る。nil のときは送らない。
	NotifyOwner func(ctx context.Context, message string)

	// Workers は同時に判定するワーカー数。
	Workers int
	// QueueSize は判定待ちの発言を溜める上限。満杯なら捨てて数える。
	QueueSize int
	// RequestTimeout は 1 件の判定を打ち切るまでの時間。再試行はしない。
	RequestTimeout time.Duration
	// HourlyCallLimit は 1 時間あたりの API 呼び出しの上限。
	HourlyCallLimit int
	// FailureThreshold は、連続して失敗したら停止する回数。
	FailureThreshold int
	// PauseDuration は、連続失敗したあと送信を止める時間。
	PauseDuration time.Duration
}

func (c *Config) applyDefaults() {
	if c.Logger == nil {
		c.Logger = slog.Default()
	}
	if c.Now == nil {
		c.Now = time.Now
	}
	if c.Workers <= 0 {
		c.Workers = defaultWorkers
	}
	if c.QueueSize <= 0 {
		c.QueueSize = defaultQueueSize
	}
	if c.RequestTimeout <= 0 {
		c.RequestTimeout = defaultRequestTimeout
	}
	if c.HourlyCallLimit <= 0 {
		c.HourlyCallLimit = defaultHourlyCallLimit
	}
	if c.FailureThreshold <= 0 {
		c.FailureThreshold = defaultFailureThreshold
	}
	if c.PauseDuration <= 0 {
		c.PauseDuration = defaultPauseDuration
	}
}

// reportCheckInterval は、集計の区切りを確かめる間隔。
const reportCheckInterval = time.Minute

// Judge は発言を判定して件数を数える。*Judge の nil は「無効」を表し、どのメソッドも何もしない。
type Judge struct {
	cfg    Config
	client decisionsClient
	queue  chan job

	limiter replylimit.Limiter
	hourly  accumulator
	daily   accumulator

	mu               sync.Mutex // 以下のフィールドを守る
	windowStart      time.Time  // 呼び出し上限の数え始め
	windowCalls      int
	consecutiveFails int
	pausedUntil      time.Time
	lastHourlyReport time.Time
	dayKey           string

	wg sync.WaitGroup
	// inflight は、受け付けて処理が終わっていない件数。テストが非同期の処理の完了を待つために使う。
	inflight sync.WaitGroup
}

type job struct {
	text      string
	senderKey string
}

// New は Judge を作る。Start を呼ぶまでワーカーは動かない。
func New(cfg Config) *Judge {
	cfg.applyDefaults()
	now := cfg.Now()
	return &Judge{
		cfg:              cfg,
		client:           newDecisionsClient(cfg.APIKey, cfg.BaseURL, cfg.HTTPClient),
		queue:            make(chan job, cfg.QueueSize),
		lastHourlyReport: now,
		dayKey:           dayKey(now),
	}
}

func dayKey(t time.Time) string {
	return t.In(timeutil.JapanLocation()).Format("2006-01-02")
}

// Start はワーカーと集計の報告を始める。返す stop を呼ぶか ctx が終わるまで動き、stop は全ての goroutine が終わるまで待つ。
func (j *Judge) Start(ctx context.Context) (stop func()) {
	if j == nil {
		return func() {}
	}
	ctx, cancel := context.WithCancel(ctx)
	for range j.cfg.Workers {
		j.wg.Add(1)
		go j.worker(ctx)
	}
	j.wg.Add(1)
	go j.reporter(ctx)
	return func() {
		cancel()
		j.wg.Wait()
	}
}

// Submit は発言を判定へ回す。待たずに戻る: 送らない発言はその理由を数え、待ち行列が満杯なら捨てて数える。
// チャットの処理から呼ぶため、panic しても呼び出し元へ伝えない。
func (j *Judge) Submit(msg Message) {
	if j == nil {
		return
	}
	defer func() {
		if recover() != nil {
			j.count(func(c *Counts) { c.Errored++ })
			j.cfg.Logger.Error("chat hint judge recovered from panic", "error_class", "panic_recovered", "phase", "submit")
		}
	}()

	text, reason := classify(msg)
	if reason != "" {
		j.count(func(c *Counts) { c.Skipped[reason]++ })
		return
	}
	j.inflight.Add(1)
	select {
	case j.queue <- job{text: text, senderKey: msg.SenderKey}:
	default:
		j.inflight.Done()
		j.count(func(c *Counts) { c.DroppedQueueFull++ })
	}
}

func (j *Judge) count(f func(*Counts)) {
	j.hourly.update(f)
	j.daily.update(f)
}

func (j *Judge) addLatency(d time.Duration) {
	j.hourly.addLatency(d)
	j.daily.addLatency(d)
}

func (j *Judge) worker(ctx context.Context) {
	defer j.wg.Done()
	for {
		select {
		case <-ctx.Done():
			return
		case jb := <-j.queue:
			j.handle(ctx, jb)
		}
	}
}

// handle は 1 件を判定する。panic はこの 1 件で止め、ワーカーは続ける。
func (j *Judge) handle(ctx context.Context, jb job) {
	defer j.inflight.Done()
	defer func() {
		if recover() != nil {
			j.count(func(c *Counts) { c.Errored++ })
			j.cfg.Logger.Error("chat hint judge recovered from panic", "error_class", "panic_recovered", "phase", "worker")
		}
	}()

	if !j.admit() {
		return
	}
	j.count(func(c *Counts) { c.Sent++ })

	callCtx, cancel := context.WithTimeout(ctx, j.cfg.RequestTimeout)
	defer cancel()
	started := j.cfg.Now()
	probabilities, err := j.client.decide(callCtx, jb.text)
	elapsed := j.cfg.Now().Sub(started)

	if err != nil {
		j.handleFailure(ctx, err)
		return
	}

	j.recordSuccess()
	j.addLatency(elapsed)
	score, ok := guidanceScore(probabilities)
	if !ok {
		j.count(func(c *Counts) { c.Undecidable++ })
		return
	}
	band := scoreBand(score)
	needsGuidance := score >= threshold
	wouldReply := needsGuidance && j.limiter.TryAcquire(jb.senderKey, j.cfg.Now())
	// 途中で集計が区切られても、確率の帯と案内の件数が別の期間に分かれないように、まとめて数える。
	j.count(func(c *Counts) {
		c.Judged++
		c.ScoreBands[band]++
		if needsGuidance {
			c.NeedsGuidance++
		}
		if wouldReply {
			c.WouldReply++
		}
	})
}

// admit は、停止中・呼び出し上限に達しているときは捨てて数え、false を返す。送ってよいときは上限へ 1 件加えて true を返す。
func (j *Judge) admit() bool {
	now := j.cfg.Now()

	j.mu.Lock()
	defer j.mu.Unlock()

	if now.Before(j.pausedUntil) {
		j.count(func(c *Counts) { c.DroppedPaused++ })
		return false
	}
	if j.windowStart.IsZero() || now.Sub(j.windowStart) >= time.Hour {
		j.windowStart = now
		j.windowCalls = 0
	}
	if j.windowCalls >= j.cfg.HourlyCallLimit {
		j.count(func(c *Counts) { c.DroppedOverLimit++ })
		return false
	}
	j.windowCalls++
	return true
}

func (j *Judge) recordSuccess() {
	j.mu.Lock()
	defer j.mu.Unlock()
	j.consecutiveFails = 0
}

// handleFailure は失敗を数え、連続して失敗が続いたら送信を止める。
// ログに出すのは、こちらで決めた固定の分類・HTTP ステータス・タイムアウトの有無だけ。
// 提供元が返す error.code・type・message・param は、要求した本文を含み得るため出さない。
func (j *Judge) handleFailure(ctx context.Context, err error) {
	if ctx.Err() != nil {
		// Bot の終了による中断。失敗としては数えない。
		return
	}

	timedOut := isTimeout(err)
	class := "hint_judge_request_failed"
	switch {
	case timedOut:
		j.count(func(c *Counts) { c.TimedOut++ })
		class = "hint_judge_timeout"
	case errors.Is(err, errInvalidResponse):
		j.count(func(c *Counts) { c.Errored++ })
		class = "hint_judge_invalid_response"
	default:
		j.count(func(c *Counts) { c.Errored++ })
	}
	j.cfg.Logger.WarnContext(ctx, "chat hint judge request failed", failureAttrs(class, timedOut, err)...)

	j.mu.Lock()
	defer j.mu.Unlock()
	j.consecutiveFails++
	if j.consecutiveFails >= j.cfg.FailureThreshold {
		j.pausedUntil = j.cfg.Now().Add(j.cfg.PauseDuration)
		j.cfg.Logger.WarnContext(ctx, "chat hint judge paused after consecutive failures",
			"error_class", "hint_judge_paused", "pause_seconds", int(j.cfg.PauseDuration.Seconds()))
	}
}

// failureAttrs は失敗のログ属性。err のメッセージや、提供元のエラー本文の項目は含めない。
func failureAttrs(class string, timedOut bool, err error) []any {
	attrs := []any{slog.String("error_class", class), slog.Bool("timeout", timedOut)}
	var apiErr *openai.Error
	if errors.As(err, &apiErr) {
		attrs = append(attrs, slog.Int("http_status", apiErr.StatusCode))
	}
	return attrs
}

func isTimeout(err error) bool {
	if errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	var netErr net.Error
	return errors.As(err, &netErr) && netErr.Timeout()
}

func (j *Judge) reporter(ctx context.Context) {
	defer j.wg.Done()
	ticker := time.NewTicker(reportCheckInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			j.Tick(ctx, j.cfg.Now())
		}
	}
}

// Tick は集計の区切りを確かめる。前回の報告から 1 時間たっていれば process log へ 1 行を出し、
// 日本時間の日付が変わっていれば前日分をオーナーへ送る。件数が 0 でも報告する。
// 集計の報告は panic しても Bot を止めない。
func (j *Judge) Tick(ctx context.Context, now time.Time) {
	if j == nil {
		return
	}
	defer func() {
		if recover() != nil {
			j.cfg.Logger.Error("chat hint judge recovered from panic", "error_class", "panic_recovered", "phase", "report")
		}
	}()

	j.mu.Lock()
	reportHourly := now.Sub(j.lastHourlyReport) >= time.Hour
	if reportHourly {
		j.lastHourlyReport = now
	}
	reportedDay, today := j.dayKey, dayKey(now)
	reportDaily := today != reportedDay
	if reportDaily {
		j.dayKey = today
	}
	j.mu.Unlock()

	if reportHourly {
		j.cfg.Logger.InfoContext(ctx, "chat hint judge hourly counts", j.hourly.take().logAttrs()...)
	}
	if reportDaily {
		summary := j.daily.take()
		if j.cfg.NotifyOwner != nil {
			// Bot の停止で ctx がキャンセルされていても、取り出した前日分の集計は失わないよう、短い期限つきで送る。
			notifyCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), ownerNotifyTimeout)
			defer cancel()
			j.cfg.NotifyOwner(notifyCtx, FormatDailyMessage(reportedDay, summary))
		}
	}
}
