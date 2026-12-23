package utils

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"reflect"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"app.modules/core/repository"
	"app.modules/core/timeutil"

	"github.com/google/uuid"
	"github.com/joho/godotenv"
	"google.golang.org/api/option"
	"google.golang.org/api/transport"
)

var compiledRegexCache sync.Map // map[string]*regexp.Regexp

// LoadEnv TODO さらに上の階層に書くべき
func LoadEnv(relativeEnvPath string) {
	if err := TryLoadEnv(relativeEnvPath); err != nil {
		panic(err)
	}
}

// ErrEnvFileNotFound は、.env がないことを表す。
var ErrEnvFileNotFound = errors.New(".env がありません")

// ErrEnvFileUnreadable は、.env を読めない（書き方の誤りなど）ことを表す。
var ErrEnvFileUnreadable = errors.New(".env を読み込めません（書式の誤り、またはファイルのアクセス権限を確認してください）")

// TryLoadEnv は、.env を読み込む。読めなければログを出してエラーを返す。呼び出し側が終了コードなどで失敗を伝えたいときに使う。
// すでに設定されている環境変数は上書きしない。
//
// NOTE: パーサーのエラーには、読んでいた行の内容（秘密の値を含み得る）が入るため、そのまま返さず、固定の文のエラーにする。
func TryLoadEnv(relativeEnvPath string) error {
	err := godotenv.Load(relativeEnvPath)
	if err == nil {
		return nil
	}
	slog.Error("Error loading .env file")
	if errors.Is(err, fs.ErrNotExist) {
		return ErrEnvFileNotFound
	}
	return ErrEnvFileUnreadable
}

// NumTrue from https://stackoverflow.com/questions/57983764/how-to-get-sum-of-true-bools
func NumTrue(b ...bool) int {
	n := 0
	for _, v := range b {
		if v {
			n++
		}
	}
	return n
}

func DivideStringEqually(batchSize int, values []string) [][]string {
	batchList := make([][]string, batchSize)
	for i, value := range values {
		index := i % batchSize
		batchList[index] = append(batchList[index], value)
	}
	return batchList
}

func GetGcpProjectID(ctx context.Context, clientOption option.ClientOption) (string, error) {
	creds, err := transport.Creds(ctx, clientOption)
	if err != nil {
		return "", fmt.Errorf("load Google credentials: %w", err)
	}
	return creds.ProjectID, nil
}

func cachedRegex(pattern string) (*regexp.Regexp, error) {
	if cached, ok := compiledRegexCache.Load(pattern); ok {
		compiled, ok := cached.(*regexp.Regexp)
		if !ok {
			return nil, fmt.Errorf("cached regex has unexpected type %T", cached)
		}
		return compiled, nil
	}

	compiled, err := regexp.Compile(pattern)
	if err != nil {
		// Wrap the external error without changing the legacy caller-visible text.
		return nil, fmt.Errorf("%w", err)
	}

	actual, _ := compiledRegexCache.LoadOrStore(pattern, compiled)
	actualRegex, ok := actual.(*regexp.Regexp)
	if !ok {
		return nil, fmt.Errorf("cached regex has unexpected type %T", actual)
	}
	return actualRegex, nil
}

// ContainsRegexWithIndex は、s のうち e に一致する最初の正規表現の番号を返す。
// 使えない正規表現があっても、残りの確認は続ける。そのため、一致が見つかったときも、
// その手前にあった使えない正規表現のエラーを一緒に返すことがある。呼び出し側は、エラーの有無にかかわらず一致を確かめる。
func ContainsRegexWithIndex(s []string, e string) (bool, int, error) {
	var errs []error
	for i, a := range s {
		r, err := cachedRegex(a)
		if err != nil {
			errs = append(errs, fmt.Errorf("compile regex at index %d: %w", i, err))
			continue
		}
		if r.MatchString(e) {
			return true, i, errors.Join(errs...)
		}
	}
	return false, 0, errors.Join(errs...)
}

func RealTimeTotalStudyDurationOfSeat(seat repository.SeatDoc, now time.Time) (time.Duration, error) {
	var duration time.Duration
	switch seat.State {
	case repository.WorkState:
		duration = time.Duration(seat.CumulativeWorkSec)*time.Second + timeutil.NoNegativeDuration(now.Sub(seat.CurrentStateStartedAt))
	case repository.BreakState:
		duration = time.Duration(seat.CumulativeWorkSec) * time.Second
	default:
		return 0, errors.New("unknown seat.State: " + string(seat.State))
	}
	return duration, nil
}

func RealTimeDailyTotalStudyDurationOfSeat(seat repository.SeatDoc, now time.Time) (time.Duration, error) {
	var duration time.Duration
	// 今のstateになってから日付が変っている可能性。退室時の計算（exitRoomAt）と同じ条件で判定する。
	if !timeutil.IsBeforeJSTDayOf(seat.CurrentStateStartedAt, now) { // 日付変わってない
		switch seat.State {
		case repository.WorkState:
			duration = time.Duration(seat.DailyCumulativeWorkSec)*time.Second + timeutil.NoNegativeDuration(now.Sub(seat.CurrentStateStartedAt))
		case repository.BreakState:
			duration = time.Duration(seat.DailyCumulativeWorkSec) * time.Second
		default:
			return 0, errors.New("unknown seat.State: " + string(seat.State))
		}
	} else { // 日付変わってる
		switch seat.State {
		case repository.WorkState:
			duration = time.Duration(timeutil.SecondsOfDay(now)) * time.Second
		case repository.BreakState:
			duration = time.Duration(0)
		}
	}
	return duration, nil
}

func SortUserActivityByTakenAtAscending(docs []repository.UserActivityDoc) {
	sort.Slice(docs, func(i, j int) bool { return docs[i].TakenAt.Before(docs[j].TakenAt) })
}

// CheckEnterExitActivityOrder 入室と退室が交互に並んでいるか確認する。
func CheckEnterExitActivityOrder(activityDocs []repository.UserActivityDoc) bool {
	var lastActivityType repository.UserActivityType
	for i, activity := range activityDocs {
		if i == 0 {
			lastActivityType = activity.ActivityType
			continue
		}
		if activity.ActivityType == lastActivityType {
			return false
		}
		lastActivityType = activity.ActivityType
	}
	return true
}

// MatchEmojiCommand は text がコマンド名 commandName の絵文字コマンドを含むかを返す。
// 正規表現はパターンごとに一度だけコンパイルしてキャッシュする。
func MatchEmojiCommand(text string, commandName string) bool {
	r, err := cachedRegex(EmojiCommandPrefix + `[0-9]*` + commandName + `[0-9]*` + EmojiSide)
	if err != nil {
		slog.Error("failed to compile regex in MatchEmojiCommand", "error", err, "commandName", commandName)
		return false
	}
	return r.MatchString(text)
}

// MatchEmojiCommandString partial match.
func MatchEmojiCommandString(text string) bool {
	return emojiCommandRegex.MatchString(text)
}

func NameOf(i interface{}) string {
	return runtime.FuncForPC(reflect.ValueOf(i).Pointer()).Name()
}

// TruncateStringUTF8 は文字列をmaxBytesバイト以内にトランケートする。
// UTF-8のマルチバイト文字の途中で切れないよう、文字境界を考慮する。
func TruncateStringUTF8(s string, maxBytes int) string {
	if maxBytes <= 0 {
		return ""
	}
	if len(s) <= maxBytes {
		return s
	}
	// maxBytesバイト以内に収まる最後の有効なルーン境界を探す
	for maxBytes > 0 && !utf8.RuneStart(s[maxBytes]) {
		maxBytes--
	}
	return s[:maxBytes]
}

// TruncateStringRunes は文字列をmaxRunes文字以内にトランケートする。
// rune 単位で切ることで、日本語や絵文字を含んでも UTF-8 を壊さない。
func TruncateStringRunes(s string, maxRunes int) string {
	if maxRunes <= 0 {
		return ""
	}
	runes := []rune(s)
	if len(runes) <= maxRunes {
		return s
	}
	return string(runes[:maxRunes])
}

// SplitStringRunes は文字列をmaxRunes文字ごとに分割する。
// 空文字のときは nil を返す。
// maxRunes が 0 以下のときは分割せず、そのまま返す。
func SplitStringRunes(s string, maxRunes int) []string {
	if s == "" {
		return nil
	}
	if maxRunes <= 0 {
		return []string{s}
	}
	runes := []rune(s)
	if len(runes) <= maxRunes {
		return []string{s}
	}
	out := make([]string, 0, (len(runes)+maxRunes-1)/maxRunes)
	for start := 0; start < len(runes); start += maxRunes {
		end := start + maxRunes
		if end > len(runes) {
			end = len(runes)
		}
		out = append(out, string(runes[start:end]))
	}
	return out
}

// GenerateSessionID generates a UUID v4 string with hyphens removed (32 chars).
func GenerateSessionID() string {
	return strings.ReplaceAll(uuid.New().String(), "-", "")
}
