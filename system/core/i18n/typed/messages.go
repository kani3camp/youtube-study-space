package i18nmsg

import (
	"strings"

	"app.modules/core/i18n/internal/engine"
)

// Messages は、1件の返事を、全体の言語設定（i18n.SetDefaultLanguage）とは別の言語で作る。メソッドは、同じ名前の関数と同じキーの文を返す。
// ゼロ値は、同じ名前の関数とまったく同じ文を返す。
//
// 訳のないキーでは、ほかの言語の文に替えずに空文字を返し、Missing が true になる。
// 1つの返事に言語が混ざらないよう、呼び出し側は、返事を作り終えたら Missing を見て、true なら全部を別の言語で作り直す。
//
// 返事ごとに For で作る。複数の goroutine で共有しない。
type Messages struct {
	lang    engine.Language
	missing bool
}

// For は、lang の文を返す Messages を作る。
func For(lang engine.Language) *Messages {
	return &Messages{lang: lang}
}

// Missing は、これまでに呼んだメソッドの中に、訳のないキーがあったかを返す。
func (m *Messages) Missing() bool {
	return m.missing
}

func (m *Messages) text(key string, args ...any) string {
	if m.lang == "" {
		return engine.TranslateDefault(key, args...)
	}
	namespace, name, _ := strings.Cut(key, ":")
	text, ok := engine.Translate(m.lang, namespace, name, args...)
	if !ok {
		m.missing = true
	}
	return text
}
