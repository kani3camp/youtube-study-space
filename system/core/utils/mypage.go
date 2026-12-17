package utils

import (
	"errors"
	"net/url"
	"strings"
)

const (
	// MyPageEntryURLEnv は、マイページの入口 URL を渡す環境変数名。
	// 未設定または不正なときは、マイページのコマンドを無効にして、これらの発言には今までどおり何も返さない。
	MyPageEntryURLEnv = "MYPAGE_PUBLIC_ENTRY_URL"

	// MyPageCommand はマイページの入口を案内する主コマンド。
	MyPageCommand = "!app"
	// 以下は MyPageCommand と同じ返信をする別名。
	MyPageAliasMyPageCommand = "!mypage"
	MyPageAliasPageCommand   = "!page"
	// MyPageMyOption は `!my page`（別名）の項目名。
	MyPageMyOption = "page"

	// myPageEntryURLMaxLength は入口 URL（UTM を足す前。パスの文字はエスケープした後）の最大長。
	// UTM を足した URL と短い一言、表示名を含む返信が、YouTube ライブチャットの
	// 1メッセージの上限（200文字）の中で URL を分割されずに収まるようにする。
	myPageEntryURLMaxLength = 64

	// myPageUTMQuery はマイページの入口 URL に付ける流入元の識別情報。
	// 利用者ごとの値は含めない固定値で、認証・権限には使わない。
	myPageUTMQuery = "utm_source=youtube&utm_medium=live_chat&utm_campaign=mypage&utm_content=bot_command"
)

// ParseOptions は ParseCommandWithOptions で、環境によって有効にするコマンドを切り替える。
// ゼロ値は ParseCommand と同じ解析になる。
type ParseOptions struct {
	// MyPageEnabled が true のときだけ、マイページのコマンドを解析する。
	MyPageEnabled bool
}

// 入口 URL が使えない理由。値そのものはエラーに含めない。
var (
	ErrMyPageEntryURLUnparsable = errors.New("my page entry URL cannot be parsed")
	ErrMyPageEntryURLNotHTTPS   = errors.New("my page entry URL must be an absolute https URL with a host")
	ErrMyPageEntryURLHasExtras  = errors.New("my page entry URL must not contain user info, query or fragment")
	ErrMyPageEntryURLTooLong    = errors.New("my page entry URL is too long")
)

// BuildMyPageEntryURL は環境変数の値から、Bot が返す UTM 付きの入口 URL を作る。
// 空白だけの値は未設定として ("", nil) を返す。https の絶対 URL でないもの、
// user 情報・query・fragment を含むもの、印字できる ASCII 以外を含むもの、長すぎるものはエラーにする。
// エラーには値を含めない。
func BuildMyPageEntryURL(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", nil
	}
	for _, r := range raw {
		if r <= ' ' || r >= 0x7f || r == '\\' {
			return "", ErrMyPageEntryURLUnparsable
		}
	}
	if strings.ContainsAny(raw, "?#") {
		return "", ErrMyPageEntryURLHasExtras
	}

	u, err := url.Parse(raw)
	if err != nil {
		return "", ErrMyPageEntryURLUnparsable
	}
	if u.Scheme != "https" || u.Opaque != "" || u.Hostname() == "" {
		return "", ErrMyPageEntryURLNotHTTPS
	}
	if u.User != nil {
		return "", ErrMyPageEntryURLHasExtras
	}
	if u.Path == "" {
		u.Path = "/"
	}
	entryURL := u.String()
	if len(entryURL) > myPageEntryURLMaxLength {
		return "", ErrMyPageEntryURLTooLong
	}
	return entryURL + "?" + myPageUTMQuery, nil
}

func isMyPageCommandName(commandName string) bool {
	switch commandName {
	case MyPageCommand, MyPageAliasMyPageCommand, MyPageAliasPageCommand:
		return true
	default:
		return false
	}
}

// isMyPageMyOption は `!my` の引数が `page` だけのときに true を返す。
// ほかの項目と並べた場合（例: `!my page min 60`）は別名として扱わず、
// 今までどおり `!my` の項目として解析する。
func isMyPageMyOption(argStr string) bool {
	fields := strings.Fields(argStr)
	return len(fields) == 1 && fields[0] == MyPageMyOption
}
