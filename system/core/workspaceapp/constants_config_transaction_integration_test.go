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
	"app.modules/core/timeutil"
	"app.modules/internal/integrationtest"
)

// 空席探索と設定更新が同時に実行されても、設定ドキュメントとの競合で座席作成トランザクションを再試行しない。
func TestSeatAllocationDoesNotContendWithConstantsUpdate(t *testing.T) {
	tests := []struct {
		name     string
		findSeat func(context.Context, *WorkspaceApp, *firestore.Transaction, string) (int, error)
	}{
		{
			name: "最小空席番号の探索",
			findSeat: func(ctx context.Context, app *WorkspaceApp, tx *firestore.Transaction, userID string) (int, error) {
				return app.MinAvailableSeatIDForUser(ctx, tx, userID, false)
			},
		},
		{
			name: "ランダムな空席番号の探索",
			findSeat: func(ctx context.Context, app *WorkspaceApp, tx *firestore.Transaction, userID string) (int, error) {
				return app.RandomAvailableSeatIDForUser(ctx, tx, userID, false)
			},
		},
		{
			name: "指定席の空席確認",
			findSeat: func(ctx context.Context, app *WorkspaceApp, tx *firestore.Transaction, _ string) (int, error) {
				vacant, err := app.IfSeatVacant(ctx, tx, 1, false)
				if err != nil {
					return 0, err
				}
				if !vacant {
					return 0, fmt.Errorf("seat is not vacant")
				}
				return 1, nil
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			integrationtest.ResetFirestore(t)
			repo := integrationtest.NewFirestoreController(t)
			ctx := context.Background()
			now := time.Date(2026, time.December, 16, 12, 0, 0, 0, timeutil.JapanLocation())
			constants := repository.ConstantsConfigDoc{
				MaxSeats:           1,
				RecentRangeMin:     180,
				RecentThresholdMin: 60,
				// 今回の探索ではホワイトリストを新規作成せず、設定更新だけを競合させる。
				MinimumCheckLongTimeSittingIntervalMinutes: 60,
			}
			_, err := repo.FirestoreClient().Collection(repository.CONFIG).Doc(repository.SystemConstantsConfigDocName).Set(ctx, constants)
			require.NoError(t, err)
			app := &WorkspaceApp{
				Configs:    &Configs{Constants: constants},
				Repository: repo,
				nowFunc:    func() time.Time { return now },
			}

			const userID = "constants-contention-user"
			attempts := 0
			err = repo.FirestoreClient().RunTransaction(ctx, func(ctx context.Context, tx *firestore.Transaction) error {
				attempts++
				seatID, err := tt.findSeat(ctx, app, tx, userID)
				if err != nil {
					return fmt.Errorf("find seat: %w", err)
				}
				if seatID != 1 {
					return fmt.Errorf("unexpected seat ID: %d", seatID)
				}

				// 空席探索で設定を読み終わった後、コミット前に必ず同じ設定ドキュメントを更新する。
				updated := make(chan error, 1)
				go func(maxSeats int) {
					updated <- repo.UpdateMaxSeats(context.Background(), nil, maxSeats)
				}(constants.MaxSeats + attempts)
				if err := <-updated; err != nil {
					return fmt.Errorf("update constants during seat transaction: %w", err)
				}

				return repo.CreateSeat(tx, repository.SeatDoc{SeatID: seatID, UserID: userID}, false)
			})
			require.NoError(t, err)
			assert.Equal(t, 1, attempts, "設定更新との競合でトランザクションが再試行された")
			seat, err := repo.ReadSeat(ctx, nil, 1, false)
			require.NoError(t, err)
			assert.Equal(t, userID, seat.UserID)
		})
	}
}
