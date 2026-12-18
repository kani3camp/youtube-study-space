package wordsreader

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"google.golang.org/api/option"
	"google.golang.org/api/sheets/v4"
)

// requestTimeout は、スプレッドシートへの要求 1 回あたりの期限。
// 起動時の NG ワードの読み取りで、応答が返らないまま Bot の起動が止まり続けないようにする。
// 期限切れは通常の読み取りの失敗と同じく呼び出し元へ返り、起動の失敗（一時的な失敗）として扱われる。
const requestTimeout = 10 * time.Second

type SpreadsheetReader struct {
	client                     *sheets.Service
	timeout                    time.Duration
	spreadsheetID              string
	blockRegexSheetName        string
	notificationRegexSheetName string
}

func NewSpreadsheetReader(
	ctx context.Context,
	clientOption option.ClientOption,
	spreadsheetID string,
	blockRegexSheetNamePrefix,
	notificationRegexSheetNamePrefix string,
) (*SpreadsheetReader, error) {
	service, err := sheets.NewService(ctx, clientOption)
	if err != nil {
		return nil, fmt.Errorf("in sheets.NewService: %w", err)
	}
	return newSpreadsheetReader(ctx, service, requestTimeout, spreadsheetID, blockRegexSheetNamePrefix, notificationRegexSheetNamePrefix)
}

func newSpreadsheetReader(
	ctx context.Context,
	service *sheets.Service,
	timeout time.Duration,
	spreadsheetID string,
	blockRegexSheetNamePrefix,
	notificationRegexSheetNamePrefix string,
) (*SpreadsheetReader, error) {
	getCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	ss, err := service.Spreadsheets.Get(spreadsheetID).Context(getCtx).Do()
	if err != nil {
		return nil, fmt.Errorf("in service.Spreadsheets.Get: %w", err)
	}

	var blockRegexSheetName string
	var notificationRegexSheetName string
	for _, sheet := range ss.Sheets {
		if strings.HasPrefix(sheet.Properties.Title, blockRegexSheetNamePrefix) {
			blockRegexSheetName = sheet.Properties.Title
		}
		if strings.HasPrefix(sheet.Properties.Title, notificationRegexSheetNamePrefix) {
			notificationRegexSheetName = sheet.Properties.Title
		}
	}
	if blockRegexSheetName == "" {
		return nil, errors.New("failed to find blockRegexSheetName")
	}
	if notificationRegexSheetName == "" {
		return nil, errors.New("failed to find notificationRegexSheetName")
	}

	return &SpreadsheetReader{
		client:                     service,
		timeout:                    timeout,
		spreadsheetID:              spreadsheetID,
		blockRegexSheetName:        blockRegexSheetName,
		notificationRegexSheetName: notificationRegexSheetName,
	}, nil
}

func (sc *SpreadsheetReader) ReadBlockRegexes(ctx context.Context) (chatRegexes []string, channelRegexes []string, err error) {
	readRange := fmt.Sprintf("%s!A2:C999", sc.blockRegexSheetName) // 「有効, 文字列, チャンネル名にも適用」2行目スタート。999行目まで。
	ctx, cancel := context.WithTimeout(ctx, sc.timeout)
	defer cancel()
	resp, err := sc.client.Spreadsheets.Values.Get(sc.spreadsheetID, readRange).Context(ctx).Do()
	if err != nil {
		return nil, nil, fmt.Errorf("in sc.client.Spreadsheets.Values.Get: %w", err)
	}

	for _, row := range resp.Values {
		if len(row) < 3 {
			continue
		}

		enabledStr, ok1 := row[0].(string)
		regex, ok2 := row[1].(string)
		applyForChannelNameStr, ok3 := row[2].(string)
		if !ok1 || !ok2 || !ok3 {
			// 型が予想通りでなければスキップ
			continue
		}
		enabled, err := strconv.ParseBool(enabledStr)
		if err != nil {
			continue
		}
		applyForChannelName, err := strconv.ParseBool(applyForChannelNameStr)
		if err != nil {
			continue
		}

		// 空文字や無効な設定はスキップ
		if regex == "" || !enabled {
			continue
		}

		chatRegexes = append(chatRegexes, regex)
		if applyForChannelName {
			channelRegexes = append(channelRegexes, regex)
		}
	}

	return
}

func (sc *SpreadsheetReader) ReadNotificationRegexes(ctx context.Context) (chatRegexes []string, channelRegexes []string, err error) {
	readRange := fmt.Sprintf("%s!A2:C999", sc.notificationRegexSheetName) // 「有効, 文字列, チャンネル名にも適用」2行目スタート。999行目まで。
	ctx, cancel := context.WithTimeout(ctx, sc.timeout)
	defer cancel()
	resp, err := sc.client.Spreadsheets.Values.Get(sc.spreadsheetID, readRange).Context(ctx).Do()
	if err != nil {
		return nil, nil, fmt.Errorf("in sc.client.Spreadsheets.Values.Get: %w", err)
	}

	for _, row := range resp.Values {
		if len(row) < 3 {
			continue
		}

		enabledStr, ok1 := row[0].(string)
		regex, ok2 := row[1].(string)
		applyForChannelNameStr, ok3 := row[2].(string)
		if !ok1 || !ok2 || !ok3 {
			// 型が予想通りでなければスキップ
			continue
		}
		enabled, err := strconv.ParseBool(enabledStr)
		if err != nil {
			continue
		}
		applyForChannelName, err := strconv.ParseBool(applyForChannelNameStr)
		if err != nil {
			continue
		}

		// 空文字や無効な設定はスキップ
		if regex == "" || !enabled {
			continue
		}

		chatRegexes = append(chatRegexes, regex)
		if applyForChannelName {
			channelRegexes = append(channelRegexes, regex)
		}
	}

	return
}
