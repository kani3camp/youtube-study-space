package moderatorbot

import (
	"context"
	"log/slog"
	"unicode/utf8"

	"app.modules/core/repository"
	"app.modules/core/utils"
	"app.modules/internal/logging"
)

const (
	// devLabel は、DEV から送る通知の先頭に付ける印。本番の障害と取り違えないようにする。
	devLabel = "【開発用】"
	// maxContentLength は、Discord の1通の上限の文字数。
	maxContentLength = 2000
)

// EnvironmentLabel は、Discord に送る通知の先頭に付ける印を返す。DEV と確かめられたときだけ印を返し、
// それ以外（本番・判定できないとき）は空を返す。本番の通知を開発用に見せず、判定の失敗で通知を止めないため。
//
// 送り先の設定（config/credentials）を読んだ Firestore の接続先で決めるので、Bot でも Lambda でも、
// 環境変数と認証情報のどちらで接続先が決まったかによらず、実際に使っている環境と一致する。
func EnvironmentLabel(ctx context.Context, client repository.DBClient) string {
	projectID, err := repository.ConnectedProjectID(client)
	if err != nil {
		slog.WarnContext(ctx, "Discord messages are sent without an environment label because the Firestore project could not be determined",
			logging.ErrorClassAttrs("project_id_unavailable", err)...)
		return ""
	}
	if projectID != repository.DevGCPProjectID {
		return ""
	}
	return devLabel
}

// withLabel は message の先頭に印を付ける。印がないときは message をそのまま返す。
// 印を足したせいで1通の上限を超えて送れなくなる分だけ、末尾を切る。もとから上限を超えている message は切らず、
// 本番と同じく Discord に断られるようにして、長すぎる通知に DEV で気づけるようにする。
func withLabel(label, message string) string {
	labeled := label + message
	if label == "" || utf8.RuneCountInString(message) > maxContentLength {
		return labeled
	}
	return utils.TruncateStringRunes(labeled, maxContentLength)
}
