package youtubebot

import (
	"errors"
	"strings"

	"google.golang.org/api/googleapi"
)

func isLiveChatEndedError(err error) bool {
	return hasGoogleAPIReason(err, 403, "liveChatEnded")
}

// isPageTokenInvalidError は、取得位置かライブチャット ID の値が使えないと YouTube が答えたかを返す。
// https://developers.google.com/youtube/v3/live/docs/errors の liveChatMessages.list
func isPageTokenInvalidError(err error) bool {
	return hasGoogleAPIReason(err, 400, "pageTokenInvalid")
}

func hasGoogleAPIReason(err error, code int, reason string) bool {
	var googleErr *googleapi.Error
	if !errors.As(err, &googleErr) {
		return false
	}

	if googleErr.Code != code {
		return false
	}

	for _, item := range googleErr.Errors {
		if item.Reason == reason {
			return true
		}
	}

	if len(googleErr.Errors) > 0 {
		return false
	}

	return strings.Contains(googleErr.Message, reason) ||
		strings.Contains(googleErr.Body, reason)
}
