package youtubebot

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"google.golang.org/api/youtube/v3"
)

// 支援の発言の通知は、LiveChatMessage 全体（表示名・コメントを含む）をそのまま JSON で載せる。
func TestFormatFanFundingEventMessage_IncludesTheWholeMessageWithNameAndComment(t *testing.T) {
	chat := &youtube.LiveChatMessage{
		Id: "message-id",
		AuthorDetails: &youtube.LiveChatMessageAuthorDetails{
			DisplayName: "支援した人",
		},
		Snippet: &youtube.LiveChatMessageSnippet{
			Type: SuperChatEvent,
			SuperChatDetails: &youtube.LiveChatSuperChatDetails{
				AmountDisplayString: "¥500",
				UserComment:         "応援しています",
			},
		},
	}

	want := "Fan funding event:\n```{\n" +
		"  \"authorDetails\": {\n" +
		"    \"displayName\": \"支援した人\"\n" +
		"  },\n" +
		"  \"id\": \"message-id\",\n" +
		"  \"snippet\": {\n" +
		"    \"superChatDetails\": {\n" +
		"      \"amountDisplayString\": \"¥500\",\n" +
		"      \"userComment\": \"応援しています\"\n" +
		"    },\n" +
		"    \"type\": \"superChatEvent\"\n" +
		"  }\n" +
		"}```"
	assert.Equal(t, want, FormatFanFundingEventMessage(chat))
}
