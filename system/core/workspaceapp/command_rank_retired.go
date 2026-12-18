package workspaceapp

import (
	"context"

	i18nmsg "app.modules/core/i18n/typed"
)

// ランク機能（ランクポイント・ランク表示）は終了した。終了後も、使っていた利用者が迷わないよう、
// 次のコマンドには終了を知らせる短い返信だけを返す。何も変更せず、データも読み書きしない。
//
//   - !rank、絵文字の Rank（RankCommand）
//   - !my rank on/off、絵文字の RankOn / RankOff（MyOption の RetiredRank。ほかのオプションと一緒に指定されたら、それらは通常どおり処理する）
//
// 返信を止める（コマンドを知らないものとして扱う）ときは、次をまとめて削除する。削除すると、
// !rank は InvalidCommand として無視され、!my の rank オプションは読み飛ばされる。
//
//  1. このファイルと、WorkspaceApp.executeCommand の utils.Rank の分岐、validator.go の utils.Rank の分岐、
//     reply_failure_notice.go の utils.Rank の分岐
//  2. utils: CommandType の Rank、MyOptionType の RetiredRank、parser.go の RankCommand・RankString・RankOnString・RankOffString と
//     ParseMyOptions の rank の分岐、constants.go の RankCommand・RankString・RankOnString・RankOffString・RetiredRankMyOption*
//  3. My（command_user.go）の RetiredRank の分岐と、validator.go の ValidateMy の RetiredRank の分岐
//  4. i18n の command.rank-ended（ja・ko・メタ）。再生成は I18N_BASELINE=ja go generate ./...
//  5. 利用ガイド（docs-site の ja・en・ko・zh-Hant の advanced.md）にある、RP とランク表示の終了を知らせる `:::info` の注記
//
// 削除するのは、終了を告知してから約3か月後（2027年春ごろ）を目安に、オーナーが決めたときである。
func (app *WorkspaceApp) ReplyRankEnded(ctx context.Context) {
	app.MessageToLiveChat(ctx, i18nmsg.CommonSir(app.ProcessedUserDisplayName)+i18nmsg.CommandRankEnded())
}
