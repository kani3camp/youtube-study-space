package workspaceapp

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"app.modules/core/repository"
	"app.modules/core/timeutil"
)

func TestMissedHistoryTransferNotice(t *testing.T) {
	jst := timeutil.JapanLocation()
	now := time.Date(2026, 12, 14, 0, 1, 0, 0, jst)
	for _, tc := range []struct {
		name        string
		lastSuccess time.Time
		wantPeriod  string // 空なら知らせない
	}{
		{"成功の記録がまだない", time.Time{}, ""},
		{"前日に成功", time.Date(2026, 12, 13, 0, 1, 0, 0, jst), ""},
		{"前日の終わりにやり直して成功", time.Date(2026, 12, 13, 23, 59, 59, 0, jst), ""},
		{"UTC で保存された前日の成功", time.Date(2026, 12, 12, 15, 1, 0, 0, time.UTC), ""},
		{"1日抜けた", time.Date(2026, 12, 12, 23, 59, 59, 0, jst), "2026-12-12（1日分）"},
		{"月をまたいで抜けた", time.Date(2026, 11, 29, 0, 1, 0, 0, jst), "2026-11-29〜2026-12-12（14日分）"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			bot := &spyMessageBot{}
			app := &WorkspaceApp{
				Configs:       &Configs{Constants: repository.ConstantsConfigDoc{CollectionHistoryRetentionDays: 5}},
				alertOwnerBot: bot,
			}
			app.LogOwnerMessages() // 定時の実行と同じ設定でも、Discord へ届く

			app.notifyMissedHistoryTransfer(t.Context(), tc.lastSuccess, now)

			if tc.wantPeriod == "" {
				assert.Empty(t, bot.messages)
				return
			}
			require.Len(t, bot.messages, 1)
			assert.Equal(t, "BigQuery への履歴の転送で、成功の記録がない対象日があります: "+tc.wantPeriod+"\n"+
				"自動では補われず、Firestore の元の行は保持期間（5日）を過ぎたものから通常どおり消えます。\n"+
				"確かめ方は system/README.md の「転送が抜けた日」を見てください。", bot.messages[0])
		})
	}
}
