package youtubebot

import (
	"strings"
	"time"

	"google.golang.org/api/youtube/v3"
)

const (
	TextMessageEvent         = "textMessageEvent"
	NewSponsorEvent          = "newSponsorEvent"
	SuperChatEvent           = "superChatEvent"
	SuperStickerEvent        = "superStickerEvent"
	MemberMilestoneChatEvent = "memberMilestoneChatEvent"
	MembershipGiftingEvent   = "membershipGiftingEvent"
)

// HasTextMessageByAuthor HasTextMessageContent returns true when the chatMessage has a text message content by the author.
func HasTextMessageByAuthor(chat *youtube.LiveChatMessage) bool {
	if chat.Snippet.Type == TextMessageEvent && chat.Snippet.TextMessageDetails != nil {
		return true
	}
	if chat.Snippet.Type == SuperChatEvent && chat.Snippet.SuperChatDetails != nil {
		return true
	}
	if chat.Snippet.Type == MemberMilestoneChatEvent && chat.Snippet.MemberMilestoneChatDetails != nil {
		return true
	}
	return false
}

func IsFanFundingEvent(chat *youtube.LiveChatMessage) bool {
	return chat.Snippet.Type == NewSponsorEvent ||
		chat.Snippet.Type == SuperChatEvent ||
		chat.Snippet.Type == SuperStickerEvent ||
		chat.Snippet.Type == MemberMilestoneChatEvent ||
		chat.Snippet.Type == MembershipGiftingEvent
}

func IsNewMembership(chat *youtube.LiveChatMessage) bool {
	return chat != nil && chat.Snippet != nil &&
		chat.Snippet.Type == NewSponsorEvent && chat.Snippet.NewSponsorDetails != nil &&
		!chat.Snippet.NewSponsorDetails.IsUpgrade
}

// ExtractPublishedAt は、発言が投稿された時刻を返す。時刻がない、または解析できないときは false を返す。
func ExtractPublishedAt(chat *youtube.LiveChatMessage) (time.Time, bool) {
	if chat == nil || chat.Snippet == nil || chat.Snippet.PublishedAt == "" {
		return time.Time{}, false
	}
	publishedAt, err := time.Parse(time.RFC3339Nano, chat.Snippet.PublishedAt)
	if err != nil {
		return time.Time{}, false
	}
	return publishedAt, true
}

func ExtractTextMessageByAuthor(chat *youtube.LiveChatMessage) string {
	if chat.Snippet.Type == TextMessageEvent && chat.Snippet.TextMessageDetails != nil {
		return chat.Snippet.TextMessageDetails.MessageText
	}
	if chat.Snippet.Type == SuperChatEvent && chat.Snippet.SuperChatDetails != nil {
		return chat.Snippet.SuperChatDetails.UserComment
	}
	if chat.Snippet.Type == MemberMilestoneChatEvent && chat.Snippet.MemberMilestoneChatDetails != nil {
		return chat.Snippet.MemberMilestoneChatDetails.UserComment
	}
	return ""
}

func IsChatMessageByModerator(chat *youtube.LiveChatMessage) bool {
	return chat.AuthorDetails.IsChatModerator
}

func IsChatMessageByOwner(chat *youtube.LiveChatMessage) bool {
	return chat.AuthorDetails.IsChatOwner
}

func IsChatMessageByMember(chat *youtube.LiveChatMessage) bool {
	return chat.AuthorDetails.IsChatSponsor
}

func ExtractAuthorChannelID(chat *youtube.LiveChatMessage) string {
	return chat.AuthorDetails.ChannelId
}

func ExtractAuthorDisplayName(chat *youtube.LiveChatMessage) string {
	displayName := chat.AuthorDetails.DisplayName
	// YouTubeハンドル対応: @から始まる場合はその@を除外する
	displayName = strings.TrimPrefix(displayName, "@")
	return displayName
}

func ExtractAuthorProfileImageURL(chat *youtube.LiveChatMessage) string {
	return chat.AuthorDetails.ProfileImageUrl
}
