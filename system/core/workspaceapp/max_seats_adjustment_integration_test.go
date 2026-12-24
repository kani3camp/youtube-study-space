//go:build integration

package workspaceapp

import (
	"context"
	"fmt"
	"testing"
	"time"

	"cloud.google.com/go/firestore"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"app.modules/core/repository"
	"app.modules/core/seatcapacity"
	"app.modules/internal/integrationtest"
)

// constantsReadHookRepository は、トランザクションの外で config/constants を読んだ直後に1回だけ処理を差し込む。
type constantsReadHookRepository struct {
	*repository.FirestoreControllerImplements
	afterRead func()
}

func (r *constantsReadHookRepository) ReadSystemConstantsConfig(ctx context.Context, tx *firestore.Transaction) (repository.ConstantsConfigDoc, error) {
	constants, err := r.FirestoreControllerImplements.ReadSystemConstantsConfig(ctx, tx)
	if err != nil {
		return constants, fmt.Errorf("read system constants config: %w", err)
	}
	if tx == nil && r.afterRead != nil {
		afterRead := r.afterRead
		r.afterRead = nil
		afterRead()
	}
	return constants, nil
}

// 上限を超える希望を読んだ後に、モニターの Lambda が上限内の希望を書いたら、その希望を残す。
// 引き続き上限を超えている側だけを現在の席数に戻し、戻した側だけをオーナーに知らせる。
func TestAdjustMaxSeatsRevertsOnlyDesiredSeatsStillOverLimit(t *testing.T) {
	const over = seatcapacity.MaxSeats + 1
	cases := map[string]struct {
		lambdaWrites          *[2]int // 最初の読み取りの後に Lambda が書く希望（一般席・メンバー席）。nil なら書かない
		wantDesired           [2]int
		wantOwnerMessageParts []string
	}{
		"どちらも上限内に書き直された": {
			lambdaWrites: &[2]int{3, 5},
			wantDesired:  [2]int{3, 5},
		},
		"一般席だけ上限内に書き直された": {
			lambdaWrites:          &[2]int{3, over},
			wantDesired:           [2]int{3, 4},
			wantOwnerMessageParts: []string{"メンバー席の希望席数（1001）が上限（1000）"},
		},
		"メンバー席だけ上限内に書き直された": {
			lambdaWrites:          &[2]int{over, 5},
			wantDesired:           [2]int{4, 5},
			wantOwnerMessageParts: []string{"一般席の希望席数（1001）が上限（1000）"},
		},
		"書き直されない": {
			wantDesired:           [2]int{4, 4},
			wantOwnerMessageParts: []string{"一般席の希望席数（1001）が上限（1000）", "メンバー席の希望席数（1001）が上限（1000）"},
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			integrationtest.ResetFirestore(t)
			repo := &constantsReadHookRepository{FirestoreControllerImplements: integrationtest.NewFirestoreController(t)}
			constants := raceConstants
			constants.DesiredMaxSeats, constants.DesiredMemberMaxSeats = over, over
			_, err := repo.FirestoreClient().Collection(repository.CONFIG).Doc(repository.SystemConstantsConfigDocName).Set(context.Background(), constants)
			require.NoError(t, err)
			if tc.lambdaWrites != nil {
				repo.afterRead = func() {
					require.NoError(t, repo.UpdateDesiredSeats(context.Background(), nil, tc.lambdaWrites[0], tc.lambdaWrites[1]))
				}
			}
			app := newRaceApp(repo, constants, func() time.Time { return time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC) })

			require.NoError(t, app.AdjustMaxSeats(context.Background()))

			stored, err := repo.FirestoreControllerImplements.ReadSystemConstantsConfig(context.Background(), nil)
			require.NoError(t, err)
			assert.Equal(t, tc.wantDesired, [2]int{stored.DesiredMaxSeats, stored.DesiredMemberMaxSeats})
			assert.Equal(t, [2]int{4, 4}, [2]int{stored.MaxSeats, stored.MemberMaxSeats}, "席数そのものは変えない")
			alerts := app.alerts.Alerts()
			require.Len(t, alerts, len(tc.wantOwnerMessageParts))
			for i, part := range tc.wantOwnerMessageParts {
				assert.Contains(t, alerts[i], part)
			}
			assert.Empty(t, app.chat.Messages(), "チャットには案内しない")
		})
	}
}

// モニターの希望席数で固定席を減らす途中に、対象の人が残る席へ移っていれば退室させ、退室済みならその旨を返信する。
func TestAdjustMaxSeatsMonitorPathExitsUserWhoLeftRemovedSeat(t *testing.T) {
	for message, wantReply := range map[string]string{
		"!2":   "@司会 さんが退室しました🚪 （+ 0分、2番席）",
		"!out": "@司会 さん、すでに退室しています（前回の退室時刻：12時10分）⏰",
	} {
		t.Run(message, func(t *testing.T) {
			r := newChatRoom(t)
			r.enterTargets()
			require.NoError(t, r.repo.UpdateDesiredSeats(context.Background(), nil, 2, 4))
			_, err := r.repo.FirestoreClient().Collection(repository.CONFIG).Doc(repository.SystemConstantsConfigDocName).Update(context.Background(),
				[]firestore.Update{{Path: "fixed-max-seats-enabled", Value: true}})
			require.NoError(t, err)
			transactions := 0
			r.repo.beforeAttempt = func(attempt int) {
				if attempt != 1 {
					return
				}
				if transactions++; transactions != 1 {
					return
				}
				user := newRaceApp(r.repo.FirestoreControllerImplements, r.app.Configs.Constants, func() time.Time { return r.now })
				assert.NoError(t, user.ProcessMessage(context.Background(), NGWordConfig{}, message, chatModerator.id, chatModerator.name, "https://example.com/"+chatModerator.id, true, false, false))
			}

			require.NoError(t, r.app.AdjustMaxSeats(context.Background()))

			assert.Equal(t, 1, transactions, "退室のほかにトランザクションを使わない")
			assert.Empty(t, r.seatOf(chatModerator))
			messages := r.chat.Messages()
			assert.Contains(t, messages[len(messages)-1], wantReply)
			constants, err := r.repo.ReadSystemConstantsConfig(context.Background(), nil)
			require.NoError(t, err)
			assert.Equal(t, 2, constants.MaxSeats)
		})
	}
}
