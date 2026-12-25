package mypage

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

type absenceBFF struct {
	*BFF
	mu        sync.Mutex
	now       time.Time
	account   WebAccount
	refreshes int
	refresh   func(WebAccount) (WebAccount, error)
}

func newAbsenceBFF() *absenceBFF {
	b := &absenceBFF{now: workFixture().AsOf}
	b.account = healthyAccount(b.now.Add(-25 * time.Hour))
	b.account.LinkGeneration, b.account.Revision = testLinkGeneration, b.now.Add(-time.Hour)
	b.refresh = b.clear
	b.BFF = &BFF{
		Environment: "demo", Now: func() time.Time { return b.now },
		Metadata: metadataFunc(func(_ context.Context, _ string, account WebAccount) (WebAccount, error) {
			b.mu.Lock()
			defer b.mu.Unlock()
			b.refreshes++
			return b.refresh(account)
		}),
		Reader: readerFunc(func(context.Context, string) (WorkSnapshot, error) {
			s := workFixture()
			s.AsOf = b.now
			return s, nil
		}),
	}
	return b
}

// clearは不在を確かめて保存先を消した結果を返す。すでに空ならリビジョンは変わらない。
func (b *absenceBFF) clear(account WebAccount) (WebAccount, error) {
	if b.account.DisplayName != "" {
		b.account.DisplayName, b.account.MetadataFetchedAt, b.account.Revision = "", time.Time{}, b.now
	}
	cleared := b.account
	cleared.AccessCheckpoint = account.AccessCheckpoint
	return cleared, nil
}

func (b *absenceBFF) read(t *testing.T, ctx context.Context) Section[Account] {
	t.Helper()
	response, err := b.get(ctx, testAuthorizedWebAccount("synthetic", b.account))
	require.NoError(t, err)
	return response.Account
}

func TestConfirmedAbsenceIsRememberedThenRecovers(t *testing.T) {
	b := newAbsenceBFF()
	start := b.now
	current := context.WithValue(context.Background(), currentOnlyKey{}, true)
	for _, at := range []time.Duration{0, time.Second, 31 * time.Second, 5 * time.Minute, time.Hour - 30*time.Second} {
		b.now = start.Add(at)
		// 使った時刻の記録など、公開情報に関係しない更新では確かめ直さない。
		b.account.Revision = b.account.Revision.Add(time.Microsecond)
		for _, ctx := range []context.Context{context.Background(), current} {
			section := b.read(t, ctx)
			require.Nil(t, section.Data)
			require.Equal(t, MetadataTooOld, *section.ReasonCode)
		}
	}
	require.Equal(t, 1, b.refreshes)

	b.now = start.Add(time.Hour)
	b.refresh = func(account WebAccount) (WebAccount, error) {
		b.account.DisplayName, b.account.MetadataFetchedAt, b.account.Revision = "Restored", b.now, b.now
		restored := b.account
		restored.AccessCheckpoint = account.AccessCheckpoint
		return restored, nil
	}
	require.Equal(t, "Restored", b.read(t, context.Background()).Data.DisplayName)
	require.Equal(t, 2, b.refreshes)
}

// 取得の失敗は不在として覚えない。空のアカウントでも5分後に確かめ直す。
func TestFailedLookupIsNotRememberedAsAbsence(t *testing.T) {
	b := newAbsenceBFF()
	b.account.DisplayName, b.account.MetadataFetchedAt = "", time.Time{}
	start := b.now
	b.refresh = func(WebAccount) (WebAccount, error) { return WebAccount{}, apiError("TEMPORARY_UNAVAILABLE") }
	b.read(t, context.Background())
	b.now = start.Add(metadataRefreshBackoff - 30*time.Second)
	b.read(t, context.Background())
	require.Equal(t, 1, b.refreshes)
	b.now = start.Add(metadataRefreshBackoff)
	b.read(t, context.Background())
	require.Equal(t, 2, b.refreshes)
}

// 消去に失敗した不在は、表示を止めたまま、1時間ではなく5分で消去をやり直す。
func TestAbsenceWithFailedClearStaysHiddenAndRetriesClearSoon(t *testing.T) {
	b := newAbsenceBFF()
	start := b.now
	b.refresh = func(WebAccount) (WebAccount, error) {
		return WebAccount{}, errors.Join(ErrPublicChannelMissing, errors.New("synthetic failed clear"))
	}
	for _, at := range []time.Duration{0, 31 * time.Second, metadataRefreshBackoff - 30*time.Second} {
		b.now = start.Add(at)
		require.Nil(t, b.read(t, context.Background()).Data)
	}
	require.Equal(t, 1, b.refreshes)
	b.now = start.Add(metadataRefreshBackoff)
	b.refresh = b.clear
	require.Nil(t, b.read(t, context.Background()).Data)
	require.Equal(t, 2, b.refreshes)
	require.Empty(t, b.account.DisplayName)
}

// 同時に進んだ別の読み取りの失敗で、確かめた不在の期間を短くしない。
func TestConcurrentFailureDoesNotShortenRememberedAbsence(t *testing.T) {
	for _, late := range []error{apiError("TEMPORARY_UNAVAILABLE"), errors.Join(ErrPublicChannelMissing, errors.New("synthetic changed revision"))} {
		b := newAbsenceBFF()
		start := b.now
		before := b.account
		b.read(t, context.Background())
		b.recordMetadataRefresh("synthetic", before, WebAccount{}, late)
		b.now = start.Add(time.Hour - 30*time.Second)
		require.Nil(t, b.read(t, context.Background()).Data)
		require.Equal(t, 1, b.refreshes)
	}
}
