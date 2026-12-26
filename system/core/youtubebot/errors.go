package youtubebot

import (
	"context"
	"errors"
	"strings"

	"google.golang.org/api/googleapi"
)

// isLiveChatEndedError は、配信が終了していると YouTube が断ったかを返す。
// 期限切れなら、応答を最後まで読めていないので、断られたとは扱わない（切り替え先への送り直しも、黙って諦めることもしない）。
func isLiveChatEndedError(err error) bool {
	return !errors.Is(err, context.DeadlineExceeded) && hasGoogleAPIReason(err, 403, "liveChatEnded")
}

// isPageTokenInvalidError は、取得位置かライブチャット ID の値が使えないと YouTube が答えたかを返す。
// https://developers.google.com/youtube/v3/live/docs/errors の liveChatMessages.list
func isPageTokenInvalidError(err error) bool {
	return hasGoogleAPIReason(err, 400, "pageTokenInvalid")
}

// isQuotaExceededError は、1日の割り当てを使い切ったと YouTube が答えたかを返す。
func isQuotaExceededError(err error) bool {
	return hasGoogleAPIReason(err, 403, "quotaExceeded") || hasGoogleAPIReason(err, 403, "dailyLimitExceeded")
}

// isRateLimitError は、短い間にリクエストを送りすぎたと YouTube が答えたかを返す。割り当ての使い切りと違い、待てば通る。
func isRateLimitError(err error) bool {
	return hasGoogleAPIReason(err, 403, "rateLimitExceeded") || hasGoogleAPIReason(err, 403, "userRateLimitExceeded")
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
