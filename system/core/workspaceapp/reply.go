package workspaceapp

import (
	"context"
	"log/slog"
	"strings"
	"unicode/utf8"

	"app.modules/core/i18n"
	i18nmsg "app.modules/core/i18n/typed"
	"app.modules/core/replylang"
	"app.modules/core/utils"
	"app.modules/core/workspaceapp/presenter"
	"app.modules/core/youtubebot"
)

// ReplyLanguageModeEnv は、中国語（繁体字）か韓国語で書いた人へ、その言語で返事をするか（on / off）を選ぶ Bot の環境変数。
// 未設定は on と同じ。
const ReplyLanguageModeEnv = "REPLY_LANGUAGE_MODE"

// StartReplyLanguage は、環境変数が off でなければ、本人の入室・席の移動・退室の返事を、書いた言葉に合わせた言語で返すようにする。
// 知らない値は off と同じに扱い、警告を1回だけ出す。呼ばない WorkspaceApp（Lambda や居座り防止など）は、いつも日本語で返す。
//
// 呼ぶのは、チャットの処理を始める前の 1 回だけ。
func (app *WorkspaceApp) StartReplyLanguage(ctx context.Context, getenv func(string) string) {
	switch strings.ToLower(strings.TrimSpace(getenv(ReplyLanguageModeEnv))) {
	case "", "on":
		app.replyLanguageEnabled = true
	case "off":
	default:
		slog.WarnContext(ctx, "reply language disabled: invalid mode", "error_class", "reply_language_invalid_mode", "env", ReplyLanguageModeEnv)
	}
	slog.InfoContext(ctx, "reply language configured", "enabled", app.replyLanguageEnabled)
}

// reply は、1件の返事。部品を「言語を渡すと文を返す関数」としてため、投稿を始める前に、postReply がまとめて文にする。
//
// 日本語の返事は、部品を足した順に区切りなしでつなぐ。ほかの言語の返事は、全部の部品に訳があるときだけ使う。
// 言語を混ぜないため、訳が1つでもなければ、返事の全部を日本語にする。
type reply struct {
	body []presenter.Text
	// notices は、本文の後ろに付ける案内。本文と同じ投稿に収まらなければ、宛名付きの次の投稿に回す。
	notices []presenter.Text
	// japaneseOnly は、ほかの言語では返さないことを表す。
	japaneseOnly bool
}

func (r *reply) add(texts ...presenter.Text) {
	r.body = append(r.body, texts...)
}

// addJapanese は、ほかの言語では返さない文を足す。この文を含む返事は、全部が日本語になる。
func (r *reply) addJapanese(text string) {
	r.add(func(*i18nmsg.Messages) string { return text })
	r.japaneseOnly = true
}

// addJapaneseNotice は、ほかの言語では返さない案内を足す。この案内を含む返事は、全部が日本語になる。
func (r *reply) addJapaneseNotice(text string) {
	r.addNotice(func(*i18nmsg.Messages) string { return text })
	r.japaneseOnly = true
}

// addNotice は、案内を足す。nil なら何もしない。
func (r *reply) addNotice(text presenter.Text) {
	if text != nil {
		r.notices = append(r.notices, text)
	}
}

// japanesePosts は、日本語の返事を、投稿ごとに分けて返す。
func (r *reply) japanesePosts(displayName string) []string {
	m := &i18nmsg.Messages{}
	var body strings.Builder
	for _, text := range r.body {
		body.WriteString(text(m))
	}
	posts := []string{body.String()}
	for _, notice := range r.notices {
		posts = appendNotice(posts, "", notice(m), i18nmsg.CommonSir(displayName))
	}
	return posts
}

// translatedPosts は、lang の返事を、投稿ごとに分けて返す。訳のない部品があるか、案内が1投稿に収まらなければ nil を返す。
// 中国語と韓国語では文と文が詰まって見えるため、部品の間に半角の空白を入れる。
func (r *reply) translatedPosts(lang i18n.Language, displayName string) []string {
	m := i18nmsg.For(lang)
	body := make([]string, 0, len(r.body))
	for _, text := range r.body {
		body = append(body, text(m))
	}
	posts := []string{strings.Join(body, utils.HalfWidthSpace)}
	for _, text := range r.notices {
		notice, sir := text(m), m.CommonSir(displayName)
		// 自動の分割でコマンドが切れないよう、宛名を付けると収まらない案内は、宛名なしで投稿する。
		if !fitsOnePost(sir + notice) {
			sir = ""
		}
		if !fitsOnePost(notice) {
			return nil
		}
		posts = appendNotice(posts, utils.HalfWidthSpace, notice, sir)
	}
	if m.Missing() {
		return nil
	}
	return posts
}

func fitsOnePost(message string) bool {
	return utf8.RuneCountInString(message) <= youtubebot.MaxLiveChatMessageLength
}

// appendNotice は、最後の投稿の末尾に案内を足す。
// 文字数による自動分割でコマンドが切れないよう、1投稿に収まらないときは、案内を宛名（sir）付きの次の投稿に回す。
func appendNotice(posts []string, separator, notice, sir string) []string {
	if notice == "" {
		return posts
	}
	last := len(posts) - 1
	if joined := posts[last] + separator + notice; fitsOnePost(joined) {
		posts[last] = joined
		return posts
	}
	return append(posts, sir+notice)
}

// postReply は、返事を投稿する。languageText は、返事の言語を決める手がかりの言葉（replyLanguageText など）で、なければ空文字。
//
// 日本語の文は、言語の判定と関係なく先に作る。ほかの言語の返事は、投稿を始める前に全部を作れたときだけ、日本語の代わりに使う。
// 最後の投稿を投稿できたかを返す。
func (app *WorkspaceApp) postReply(ctx context.Context, r reply, languageText string) (posted bool) {
	return app.postInLanguage(ctx, r.japanesePosts(app.ProcessedUserDisplayName), languageText, func() reply { return r })
}

// postErrorReply は、コマンドの誤りの直し方を宛名付きで投稿する。message は、作り終えている日本語の文で、日本語ではそのまま使う。
// translation は、同じ内容を渡された言語で返す部品を作る。ほかの言語で返すときだけ呼び、nil を返すか、message と内容が違えば日本語にする。
func (app *WorkspaceApp) postErrorReply(ctx context.Context, message, languageText string, translation func() presenter.Text) {
	displayName := app.ProcessedUserDisplayName
	app.postInLanguage(ctx, []string{i18nmsg.CommonSir(displayName) + message}, languageText, func() reply {
		text := translation()
		if text == nil || text(&i18nmsg.Messages{}) != message {
			return reply{japaneseOnly: true}
		}
		return reply{body: []presenter.Text{func(m *i18nmsg.Messages) string { return m.CommonSir(displayName) + text(m) }}}
	})
}

// postInLanguage は、languageText の言語の返事を作れればそれを、作れなければ日本語の返事（japanese）を投稿する。最後の投稿を投稿できたかを返す。
func (app *WorkspaceApp) postInLanguage(ctx context.Context, japanese []string, languageText string, build func() reply) (posted bool) {
	posts := japanese
	if translated := app.translateReply(ctx, languageText, build); translated != nil {
		posts = translated
	}
	for _, post := range posts {
		posted = app.sendLiveChatReply(ctx, post, app.LiveChatBot.PostMessage)
	}
	return posted
}

// translateReply は、build が返す返事を languageText の言語で返す。日本語で返すときは nil を返す。
// 返事の失敗でコマンドの処理を止めないよう、build も含めて panic を受け止め、日本語にする。
//
// NOTE: 判定した言語は、ログや Firestore に残さず、外部へも送らない。だれがどの言語を使うかを記録しないため。
func (app *WorkspaceApp) translateReply(ctx context.Context, languageText string, build func() reply) (posts []string) {
	if !app.replyLanguageEnabled || languageText == "" {
		return nil
	}
	defer func() {
		if recover() != nil { // panic の値は作業名を含み得るためログに出さない
			slog.ErrorContext(ctx, "reply language recovered from panic", "error_class", "panic_recovered")
			posts = nil
		}
	}()
	detect := replylang.Detect
	if app.detectReplyLanguage != nil {
		detect = app.detectReplyLanguage
	}
	var lang i18n.Language
	switch detect(languageText) {
	case replylang.TraditionalChinese:
		lang = i18n.LanguageZHHant
	case replylang.Korean:
		lang = i18n.LanguageKO
	case replylang.Japanese:
	}
	if lang == "" {
		return nil
	}
	r := build()
	if r.japaneseOnly {
		return nil
	}
	return r.translatedPosts(lang, app.ProcessedUserDisplayName)
}

// replyLanguageText は、入室のコマンドへの返事の言語を決める言葉を返す。
// 作業名を書いた発言ではその作業名だけを見て、決めきれなくても席の作業名は見ない。
// 書いていないか、消す発言では、今の席の作業名（seatWorkName。席にいなければ空文字）を見る。
func replyLanguageText(option *utils.MinWorkOrderOption, seatWorkName string) string {
	if option != nil && option.IsWorkNameSet && option.WorkName != "" {
		return option.WorkName
	}
	return seatWorkName
}

// entryErrorLanguageText は、席を読む前に失敗したコマンドへの返事の言語を決める言葉を返す。入室でないコマンドでは空文字を返す。
func entryErrorLanguageText(command *utils.CommandDetails) string {
	if command == nil || command.CommandType != utils.In {
		return ""
	}
	return replyLanguageText(command.InOption.MinWorkOrderOption, "")
}

// replyUnreadableCommand は、書き方の誤りで読めなかったコマンドに、直し方（message）を返す。
// ほかの言語で返すのは、入室のコマンドの値の誤りだけ。作業名を取り出せないため、言語は発言の全文で決める。
func (app *WorkspaceApp) replyUnreadableCommand(ctx context.Context, commandString string, isMember bool, message string) {
	app.postErrorReply(ctx, message, commandString, func() presenter.Text {
		option := utils.InvalidEntryOption(commandString, isMember)
		if option == "" {
			return nil
		}
		return func(m *i18nmsg.Messages) string { return m.ParseCheckOption(option) }
	})
}

// replyInvalidCommand は、値が範囲の外などで受け付けられないコマンドに、直し方（message）を返す。
// ほかの言語で返すのは、入室のコマンドだけ。
func (app *WorkspaceApp) replyInvalidCommand(ctx context.Context, command *utils.CommandDetails, message string) {
	app.postErrorReply(ctx, message, entryErrorLanguageText(command), func() presenter.Text { return app.invalidInText(*command) })
}
