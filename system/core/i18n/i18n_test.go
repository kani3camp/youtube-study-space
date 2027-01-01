package i18n_test

import (
	"strings"
	"sync"
	"testing"
	"unicode/utf8"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"app.modules/core/i18n"
	engine "app.modules/core/i18n/internal/engine"
	i18nmsg "app.modules/core/i18n/typed"
	"app.modules/core/utils"
	"app.modules/core/youtubebot"
)

func TestMembershipWelcomeFitsOneLiveChatPostInEveryLocale(t *testing.T) {
	require.NoError(t, i18n.LoadLocaleFolderFS())
	t.Cleanup(func() { i18n.SetDefaultLanguage(i18n.LanguageJA) })
	for _, tc := range []struct {
		lang i18n.Language
		want string
	}{
		{i18n.LanguageJA, "メンバー加入ありがとうございます🌟 「/in」と送ると、メンバー限定ルームの席に座れます🗝️"},
		{i18n.LanguageKO, "멤버십 가입 감사합니다🌟 「/in」이라고 보내면 멤버 전용 좌석에 앉을 수 있어요🗝️"},
	} {
		t.Run(string(tc.lang), func(t *testing.T) {
			i18n.SetDefaultLanguage(tc.lang)
			message := i18nmsg.MembershipWelcome(utils.MemberInCommand)
			assert.Equal(t, tc.want, message)
			assert.Contains(t, message, utils.MemberInCommand)
			assert.True(t, strings.HasSuffix(message, "\U0001F5DD\uFE0F"), "鍵の絵文字は、絵文字として表示させる異体字セレクタまで残す")
			assert.LessOrEqual(t, utf8.RuneCountInString(message), youtubebot.MaxLiveChatMessageLength)
		})
	}
}

func TestI18nRealWorldUsage(t *testing.T) {
	i18n.SetDefaultLanguage(i18n.LanguageJA)
	i18n.SetDefaultFallback(i18n.LanguageJA)

	err := i18n.LoadLocaleFolderFS()
	assert.NoError(t, err, "Failed to load locale files")

	t.Run("BasicTranslation", func(t *testing.T) {
		workMsg := engine.TranslateDefault("common:work")
		assert.NotEmpty(t, workMsg)
		assert.Contains(t, workMsg, "作業中")

		breakMsg := engine.TranslateDefault("common:break")
		assert.NotEmpty(t, breakMsg)
		assert.Contains(t, breakMsg, "休憩中")
	})

	t.Run("ParameterReplacement", func(t *testing.T) {
		exitMsg := engine.TranslateDefault("command:exit", "太郎", 45, "3")
		assert.Contains(t, exitMsg, "太郎")
		assert.Contains(t, exitMsg, "45分")
		assert.Contains(t, exitMsg, "3番席")
		assert.NotContains(t, exitMsg, "RP")

		startMsg := engine.TranslateDefault("command-in:start", "花子", "数学の勉強", 120, "5")
		assert.Contains(t, startMsg, "花子")
		assert.Contains(t, startMsg, "数学の勉強")
		assert.Contains(t, startMsg, "120分")
		assert.Contains(t, startMsg, "5番席")
	})

	t.Run("TypedFunctions", func(t *testing.T) {
		workMsg := i18nmsg.CommonWork()
		assert.NotEmpty(t, workMsg)
		assert.Contains(t, workMsg, "作業中")

		exitMsg := i18nmsg.CommandExit("太郎", 45, "3")
		assert.Contains(t, exitMsg, "太郎")
		assert.Contains(t, exitMsg, "45分")

		errorMsg := i18nmsg.CommandError("次郎")
		assert.Contains(t, errorMsg, "次郎")
		assert.Contains(t, errorMsg, "エラー")
	})

	t.Run("NonExistentKey", func(t *testing.T) {
		result := engine.TranslateDefault("nonexistent:key")
		assert.Contains(t, result, "TRANSLATION DATA NOT FOUND", "Non-existent key should return error message")
	})

	t.Run("SpecialCharactersAndEmoji", func(t *testing.T) {
		workMsg := engine.TranslateDefault("common:work")
		assert.Contains(t, workMsg, "💪", "Emoji should be preserved")

		breakMsg := engine.TranslateDefault("common:break")
		assert.Contains(t, breakMsg, "☕", "Emoji should be preserved")

		startMsg := engine.TranslateDefault("command-in:start", "太郎", "プログラミング", 60, "1")
		assert.Contains(t, startMsg, "🔥", "Emoji in messages should be preserved")
	})

	t.Run("ComplexMessageWithMultipleParameters", func(t *testing.T) {
		seatMoveMsg := engine.TranslateDefault("command-in:seat-move",
			"ユーザー", "勉強", "1", "2", 30, 90)
		assert.Contains(t, seatMoveMsg, "ユーザー")
		assert.Contains(t, seatMoveMsg, "勉強")
		assert.Contains(t, seatMoveMsg, "1→2")
		assert.Contains(t, seatMoveMsg, "30分")
		assert.Contains(t, seatMoveMsg, "あと90分")
	})

	t.Run("ConcurrentAccess", func(t *testing.T) {
		var wg sync.WaitGroup
		errors := make([]error, 0)
		var mu sync.Mutex

		for i := 0; i < 10; i++ {
			wg.Add(1)
			go func(id int) {
				defer wg.Done()

				for j := 0; j < 100; j++ {
					msg := engine.TranslateDefault("common:work")
					if msg == "" {
						mu.Lock()
						errors = append(errors, assert.AnError)
						mu.Unlock()
					}

					exitMsg := engine.TranslateDefault("command:exit", "user", id, j, "")
					if exitMsg == "" {
						mu.Lock()
						errors = append(errors, assert.AnError)
						mu.Unlock()
					}
				}
			}(i)
		}

		wg.Wait()
		assert.Empty(t, errors, "Concurrent access should be thread-safe")
	})
}

// 訳があればその言語で、なければ予備の言語で返す。
func TestI18nFallback(t *testing.T) {
	require.NoError(t, i18n.LoadLocaleFolderFS())
	t.Cleanup(func() {
		i18n.SetDefaultLanguage(i18n.LanguageJA)
		i18n.SetDefaultFallback(i18n.LanguageJA)
	})

	i18n.SetDefaultLanguage(i18n.LanguageKO)
	i18n.SetDefaultFallback(i18n.LanguageJA)
	assert.Contains(t, engine.TranslateDefault("common:work"), "작업중입니다")

	i18n.SetDefaultLanguage("xx") // 訳のない言語
	i18n.SetDefaultFallback(i18n.LanguageKO)
	assert.Contains(t, engine.TranslateDefault("common:work"), "작업중입니다")
}

func TestI18nEdgeCases(t *testing.T) {
	i18n.SetDefaultLanguage(i18n.LanguageJA)
	i18n.SetDefaultFallback(i18n.LanguageJA)

	err := i18n.LoadLocaleFolderFS()
	assert.NoError(t, err)

	t.Run("MissingParameters", func(t *testing.T) {
		result := engine.TranslateDefault("command:exit")
		assert.NotPanics(t, func() {
			_ = engine.TranslateDefault("command:exit")
		}, "Missing parameters should not panic")
		assert.Contains(t, result, "{0}")
	})

	t.Run("ExtraParameters", func(t *testing.T) {
		assert.NotPanics(t, func() {
			_ = engine.TranslateDefault("common:work", "extra1", "extra2", "extra3")
		}, "Extra parameters should not panic")
	})

	t.Run("EmptyNamespace", func(t *testing.T) {
		result := engine.TranslateDefault(":work")
		assert.Contains(t, result, "TRANSLATION DATA NOT FOUND", "Empty namespace should return error message")
	})

	t.Run("EmptyKey", func(t *testing.T) {
		result := engine.TranslateDefault("common:")
		assert.Contains(t, result, "TRANSLATION DATA NOT FOUND", "Empty key should return error message")
	})
}

// 翻訳の読み取り（チャットの応答）と、埋め込みデータの読み込み（NewWorkspaceApp が通る処理）が重なっても、
// 翻訳データへの並行アクセスにならない。`go test -race` で確かめる。
func TestLoadLocaleFolderFSWhileTranslating(t *testing.T) {
	i18n.SetDefaultLanguage(i18n.LanguageJA)
	i18n.SetDefaultFallback(i18n.LanguageJA)
	require.NoError(t, i18n.LoadLocaleFolderFS())
	want := engine.TranslateDefault("common:work")
	require.NotEmpty(t, want)

	var wg sync.WaitGroup
	for range 4 {
		wg.Add(2)
		go func() {
			defer wg.Done()
			for range 200 {
				assert.NoError(t, i18n.LoadLocaleFolderFS())
			}
		}()
		go func() {
			defer wg.Done()
			for range 2000 {
				assert.Equal(t, want, engine.TranslateDefault("common:work"), "再読み込み中も訳が欠けない")
			}
		}()
	}
	wg.Wait()
}

// For の文は、全体の言語設定にかかわらず、渡した言語になる。全体の言語設定も変えない。
func TestForIgnoresDefaultLanguage(t *testing.T) {
	require.NoError(t, i18n.LoadLocaleFolderFS())
	t.Cleanup(func() { i18n.SetDefaultLanguage(i18n.LanguageJA) })
	want := map[i18n.Language]string{
		i18n.LanguageJA:     "@A さんが退室しました🚪 （+ 30分、VIP3番席）",
		i18n.LanguageKO:     "@A 님이 퇴장했습니다🚪 (+30분, VIP3번 좌석)",
		i18n.LanguageZHHant: "@A 已退出房間🚪（+30分鐘，VIP3號座位）",
	}
	for _, defaultLanguage := range []i18n.Language{i18n.LanguageJA, i18n.LanguageKO} {
		i18n.SetDefaultLanguage(defaultLanguage)
		for lang, text := range want {
			m := i18nmsg.For(lang)
			assert.Equal(t, text, m.CommandExit("A", 30, m.CommonVipSeatId(3)))
			assert.False(t, m.Missing())
		}
		assert.Equal(t, want[defaultLanguage], i18nmsg.CommandExit("A", 30, "VIP3"))
		assert.Equal(t, want[defaultLanguage], (&i18nmsg.Messages{}).CommandExit("A", 30, "VIP3"), "ゼロ値は関数と同じ")
	}
}

// 訳のないキーでは、ほかの言語の文に替えず、訳がなかったことを知らせる。その後に訳のあるキーを使っても、知らせは消えない。
func TestForReportsMissingTranslation(t *testing.T) {
	require.NoError(t, i18n.LoadLocaleFolderFS())
	m := i18nmsg.For(i18n.LanguageZHHant)
	assert.Equal(t, "", m.CommandBreakWorkOnly("A"))
	assert.True(t, m.Missing())
	assert.Equal(t, "@A 發生錯誤，請再試一次🔄", m.CommandError("A"))
	assert.True(t, m.Missing())
}

// 差し込む値に {0} のような文字があっても、もう一度差し込まない。
func TestForInsertsValuesLiterally(t *testing.T) {
	require.NoError(t, i18n.LoadLocaleFolderFS())
	assert.Equal(t, "@{1} 開始工作了🔥（工作內容：「{0}{3}」，最長60分鐘，1號座位）",
		i18nmsg.For(i18n.LanguageZHHant).CommandInStart("{1}", "{0}{3}", 60, "1"))
}
