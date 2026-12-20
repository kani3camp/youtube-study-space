package workspaceapp

import (
	"slices"

	"app.modules/core/utils"
)

type NGWordConfig struct {
	blockRegexesForChatMessage        []string
	blockRegexesForChannelName        []string
	notificationRegexesForChatMessage []string
	notificationRegexesForChannelName []string
}

func NewNGWordConfig(
	blockRegexesForChatMessage []string,
	blockRegexesForChannelName []string,
	notificationRegexesForChatMessage []string,
	notificationRegexesForChannelName []string,
) NGWordConfig {
	return NGWordConfig{
		blockRegexesForChatMessage:        slices.Clone(blockRegexesForChatMessage),
		blockRegexesForChannelName:        slices.Clone(blockRegexesForChannelName),
		notificationRegexesForChatMessage: slices.Clone(notificationRegexesForChatMessage),
		notificationRegexesForChannelName: slices.Clone(notificationRegexesForChannelName),
	}
}

func (c NGWordConfig) Count() int {
	return len(c.blockRegexesForChatMessage) +
		len(c.blockRegexesForChannelName) +
		len(c.notificationRegexesForChatMessage) +
		len(c.notificationRegexesForChannelName)
}

// allowsWorkName は、作業名がブロック対象と通知対象のどちらの NG ワードにも当たらないかを返す。確認に失敗したときは false を返す。
//
// 発言を加工して作った作業名を使ってよいかを確かめるためのもので、ブロックや通知は行わない。
// 加工で文字がつながり、本人が書いていない NG ワードになることがあるため、checkUnwantedWords を使うと本人を誤って処罰する。
func (c NGWordConfig) allowsWorkName(workName string) bool {
	for _, regexes := range [][]string{c.blockRegexesForChatMessage, c.notificationRegexesForChatMessage} {
		found, _, err := utils.ContainsRegexWithIndex(regexes, workName)
		if err != nil || found {
			return false
		}
	}
	return true
}
