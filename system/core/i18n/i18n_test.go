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
