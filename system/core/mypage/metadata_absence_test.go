package mypage

import (
	"context"
	"errors"
	"fmt"
	"strings"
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
	cleared.ChannelAbsent = true
	cleared.AccessCheckpoint = account.AccessCheckpoint
	return cleared, nil
}

// foundは見つかったチャンネルを保存した結果を返す。
func (b *absenceBFF) found(account WebAccount) (WebAccount, error) {
	b.account.DisplayName, b.account.MetadataFetchedAt, b.account.Revision = "Restored", b.now, b.now
	restored := b.account
	restored.AccessCheckpoint = account.AccessCheckpoint
	return restored, nil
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
	for _, at := range []time.Duration{0, time.Second, 31 * time.Second, 5 * time.Minute, time.Hour - 30*time.Second} {
		b.now = start.Add(at)
		// 使った時刻の記録など、公開情報に関係しない更新では確かめ直さない。
		b.account.Revision = b.account.Revision.Add(time.Microsecond)
		for _, ctx := range []context.Context{context.Background(), currentOnlyContext()} {
			section := b.read(t, ctx)
			require.Nil(t, section.Data)
			require.Equal(t, MetadataTooOld, *section.ReasonCode)
		}
	}
	require.Equal(t, 1, b.refreshes)

	b.now = start.Add(time.Hour)
	b.refresh = b.found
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

// 消去に失敗した不在は、表示を止めたまま、通常の失敗の5分も待たずに消去をやり直す。
func TestAbsenceWithFailedClearStaysHiddenAndRetriesClearSoon(t *testing.T) {
	b := newAbsenceBFF()
	start := b.now
	b.refresh = func(WebAccount) (WebAccount, error) {
		return WebAccount{}, errors.Join(ErrPublicChannelMissing, errors.New("synthetic failed clear"))
	}
	for _, at := range []time.Duration{0, time.Second, 29 * time.Second} {
		b.now = start.Add(at)
		require.Nil(t, b.read(t, context.Background()).Data)
	}
	require.Equal(t, 1, b.refreshes)
	b.now = start.Add(30 * time.Second)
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

var errAbsentNotCleared = errors.Join(ErrPublicChannelMissing, errors.New("synthetic failed clear"))

func currentOnlyContext() context.Context {
	return context.WithValue(context.Background(), currentOnlyKey{}, true)
}

// 消去に失敗した不在の情報は、待つ期間の後の確認が失敗しても、見つかるまで表示しない。
func TestUnclearedAbsenceStaysHiddenUntilChannelIsFound(t *testing.T) {
	for _, test := range []struct {
		name string
		err  error
		gate bool
	}{
		{"lookup failure", apiError("TEMPORARY_UNAVAILABLE"), false},
		{"access gate", &accessGateError{cause: apiError("TEMPORARY_UNAVAILABLE")}, true},
	} {
		t.Run(test.name, func(t *testing.T) {
			b := newAbsenceBFF()
			start := b.now
			b.refresh = func(WebAccount) (WebAccount, error) { return WebAccount{}, errAbsentNotCleared }
			require.Nil(t, b.read(t, context.Background()).Data)

			b.now = start.Add(metadataRefreshBackoff)
			b.refresh = func(WebAccount) (WebAccount, error) { return WebAccount{}, test.err }
			if test.gate {
				_, err := b.get(context.Background(), testAuthorizedWebAccount("synthetic", b.account))
				require.True(t, metadataGateError(err))
			}
			b.refresh = func(WebAccount) (WebAccount, error) { return WebAccount{}, apiError("TEMPORARY_UNAVAILABLE") }
			for i := range 4 {
				b.now = start.Add(time.Duration(i+1) * metadataRefreshBackoff)
				b.account.Revision = b.account.Revision.Add(time.Microsecond)
				for _, ctx := range []context.Context{context.Background(), currentOnlyContext()} {
					section := b.read(t, ctx)
					require.Nil(t, section.Data)
					require.Equal(t, MetadataTooOld, *section.ReasonCode)
				}
			}

			b.now = start.Add(6 * metadataRefreshBackoff)
			b.refresh = b.found
			require.Equal(t, "Restored", b.read(t, context.Background()).Data.DisplayName)
			// 見つかった後は、次の再取得の失敗でも、新しい名前を通常の失敗と同じく表示する。
			b.now = b.now.Add(25 * time.Hour)
			b.refresh = func(WebAccount) (WebAccount, error) { return WebAccount{}, apiError("TEMPORARY_UNAVAILABLE") }
			require.Equal(t, "Restored", b.read(t, context.Background()).Data.DisplayName)
		})
	}
}

// 不在を確かめる前に本人確認を済ませ、後から確定したログインの名前も隠さない。
func TestAbsenceDoesNotHideMetadataVerifiedByLogin(t *testing.T) {
	b := newAbsenceBFF()
	b.refresh = func(WebAccount) (WebAccount, error) { return WebAccount{}, errAbsentNotCleared }
	require.Nil(t, b.read(t, context.Background()).Data)
	b.account.DisplayName, b.account.MetadataFetchedAt, b.account.Revision = "Logged in again", b.now.Add(-time.Minute), b.now
	require.Equal(t, "Logged in again", b.read(t, context.Background()).Data.DisplayName)
	require.Equal(t, "Logged in again", b.read(t, currentOnlyContext()).Data.DisplayName)
	require.Equal(t, 1, b.refreshes)
}

// 通常と現在だけの読み取りが同時に再取得し、結果が食い違う場合の、応答とキャッシュを確かめる。
func TestConcurrentRefreshOutcomesNeverRevealAbsentMetadata(t *testing.T) {
	type outcome string
	const absent, failed, found outcome = "absent", "failed", "found"
	for _, test := range []struct {
		first, second     outcome
		firstSeesSnapshot bool
		// 遅れて終わった側の応答と、両方が終わった後の応答。
		late, after string
	}{
		{first: absent, second: failed},
		{first: failed, second: absent},
		{first: failed, second: absent, firstSeesSnapshot: true},
		{first: absent, second: found, late: "Restored", after: "Restored"},
		{first: found, second: absent, after: "Restored"},
	} {
		for _, currentFirst := range []bool{false, true} {
			name := string(test.first + "-then-" + test.second)
			if test.firstSeesSnapshot {
				name += "-during-snapshot"
			}
			if currentFirst {
				name += "-current-first"
			}
			t.Run(name, func(t *testing.T) {
				b := newAbsenceBFF()
				before := b.account
				var entered sync.WaitGroup
				entered.Add(2)
				release := map[bool]chan struct{}{true: make(chan struct{}), false: make(chan struct{})}
				reading, resume := make(chan struct{}), make(chan struct{})
				b.Metadata = metadataFunc(func(ctx context.Context, _ string, _ WebAccount) (WebAccount, error) {
					isFirst := currentOnlyRead(ctx) == currentFirst
					entered.Done()
					<-release[isFirst]
					result := test.second
					if isFirst {
						result = test.first
					}
					switch result {
					case absent:
						return WebAccount{}, errAbsentNotCleared
					case failed:
						return WebAccount{}, apiError("TEMPORARY_UNAVAILABLE")
					}
					b.mu.Lock()
					defer b.mu.Unlock()
					return b.found(testAuthorizedWebAccount("synthetic", before).account)
				})
				if test.firstSeesSnapshot {
					b.Reader = readerFunc(func(ctx context.Context, _ string) (WorkSnapshot, error) {
						if currentOnlyRead(ctx) == currentFirst {
							close(reading)
							<-resume
						}
						return workFixture(), nil
					})
				}
				start := func(isFirst bool) chan string {
					ctx := context.Background()
					if isFirst == currentFirst {
						ctx = currentOnlyContext()
					}
					done := make(chan string, 1)
					go func() {
						response, err := b.get(ctx, testAuthorizedWebAccount("synthetic", before))
						switch {
						case err != nil:
							done <- "error: " + err.Error()
						case response.Account.Data != nil:
							done <- response.Account.Data.DisplayName
						default:
							done <- ""
						}
					}()
					return done
				}
				first, second := start(true), start(false)
				entered.Wait()
				close(release[true])
				if test.firstSeesSnapshot {
					<-reading
					close(release[false])
					require.Equal(t, test.late, <-second)
					close(resume)
					require.Empty(t, <-first, "a response built after the absence must not carry the old name")
				} else {
					<-first
					close(release[false])
					require.Equal(t, test.late, <-second)
				}
				b.Metadata = metadataFunc(func(context.Context, string, WebAccount) (WebAccount, error) {
					return WebAccount{}, apiError("TEMPORARY_UNAVAILABLE")
				})
				for range 2 {
					for _, ctx := range []context.Context{context.Background(), currentOnlyContext()} {
						section := b.read(t, ctx)
						if test.after == "" {
							require.Nil(t, section.Data, "a cached response must not carry the old name")
						} else {
							require.Equal(t, test.after, section.Data.DisplayName)
						}
					}
				}
			})
		}
	}
}

// 保存の直後に別の処理が消した空の結果は、不在を確かめた結果ではないので、1時間は待たない。
func TestEmptyResultAfterSaveIsNotRememberedAsAbsence(t *testing.T) {
	b := newAbsenceBFF()
	lookups := 0
	b.Metadata = &AccountMetadataRefresh{
		Access: allowedAccess(), Policy: Policy{Privacy: "p1", Terms: "t1"}, Now: b.Now,
		Provider: metadataReaderFunc(func(_ context.Context, uid string) (Channel, error) {
			lookups++
			return Channel{ID: uid, DisplayName: "Found"}, nil
		}),
		Store: metadataWriterFunc(func(_ context.Context, _ string, account WebAccount, _ Channel, _ Policy, _ time.Time) (WebAccount, error) {
			b.account.DisplayName, b.account.MetadataFetchedAt, b.account.Revision = "", time.Time{}, b.now
			emptied := b.account
			emptied.AccessCheckpoint = account.AccessCheckpoint
			return emptied, nil
		}),
	}
	require.Nil(t, b.read(t, context.Background()).Data)
	b.now = b.now.Add(31 * time.Second)
	require.Nil(t, b.read(t, context.Background()).Data)
	require.Equal(t, 2, lookups)
}

// 上限に達しても件数を増やさず、待つ期間が終わった消去失敗の印は、ほかの記録より後に追い出す。
func TestMetadataOutcomesStayBoundedAndKeepUnclearedAbsence(t *testing.T) {
	b := newAbsenceBFF()
	start := b.now
	b.refresh = func(WebAccount) (WebAccount, error) { return WebAccount{}, errAbsentNotCleared }
	require.Nil(t, b.read(t, context.Background()).Data)
	b.now = start.Add(metadataRefreshBackoff)
	for i := range 3000 {
		b.recordMetadataRefresh(fmt.Sprintf("other-%d", i), b.account, WebAccount{}, apiError("TEMPORARY_UNAVAILABLE"))
	}
	require.LessOrEqual(t, len(b.metadataOutcomes), 1024)
	b.refresh = func(WebAccount) (WebAccount, error) { return WebAccount{}, apiError("TEMPORARY_UNAVAILABLE") }
	require.Nil(t, b.read(t, context.Background()).Data)
	for i := range 3000 {
		b.recordMetadataRefresh(fmt.Sprintf("absent-%d", i), b.account, WebAccount{}, errAbsentNotCleared)
	}
	require.LessOrEqual(t, len(b.metadataOutcomes), 1024)
}

// 消去まで終えた不在だけで上限に達していても、消去に失敗した印を先に追い出さない。
func TestClearedAbsencesAreEvictedBeforeUnclearedOne(t *testing.T) {
	b := newAbsenceBFF()
	b.refresh = func(WebAccount) (WebAccount, error) { return WebAccount{}, errAbsentNotCleared }
	require.Nil(t, b.read(t, context.Background()).Data)
	// 同時に進んだ取得の一時的な失敗が後から届いても、消去の失敗を忘れない。
	b.recordMetadataRefresh("synthetic", b.account, WebAccount{}, apiError("TEMPORARY_UNAVAILABLE"))
	for i := range 6000 {
		b.recordMetadataRefresh(fmt.Sprintf("cleared-%d", i), b.account, WebAccount{ChannelAbsent: true}, nil)
	}
	require.LessOrEqual(t, len(b.metadataOutcomes), 1024)
	b.now = b.now.Add(metadataRefreshBackoff)
	b.refresh = func(WebAccount) (WebAccount, error) { return WebAccount{}, apiError("TEMPORARY_UNAVAILABLE") }
	require.Nil(t, b.read(t, context.Background()).Data)
}

// ほかの処理が先に消した空の文書から不在を確かめた場合も、消去前に読んだ写しの古い名前は表示しない。
func TestAbsenceConfirmedFromEmptyAccountHidesOlderCopy(t *testing.T) {
	b := newAbsenceBFF()
	before := b.account
	b.account.DisplayName, b.account.MetadataFetchedAt, b.account.Revision = "", time.Time{}, b.now
	require.Nil(t, b.read(t, context.Background()).Data)
	b.account = before
	require.Nil(t, b.read(t, context.Background()).Data)
	require.Nil(t, b.read(t, currentOnlyContext()).Data)
	require.Equal(t, 1, b.refreshes)
}

// 前の連携で覚えた不在は、つなぎ直した後の表示にも、次に確かめるまでの期間にも使わない。
func TestRememberedAbsenceDoesNotCarryOverToNewLink(t *testing.T) {
	b := newAbsenceBFF()
	start := b.now
	before := b.account
	require.Nil(t, b.read(t, context.Background()).Data)
	b.now = start.Add(50 * time.Minute)
	b.account = before
	b.account.LinkGeneration, b.account.DisplayName = strings.Repeat("n", len(testLinkGeneration)), "New link"
	b.refresh = func(WebAccount) (WebAccount, error) { return WebAccount{}, apiError("TEMPORARY_UNAVAILABLE") }
	require.Equal(t, "New link", b.read(t, context.Background()).Data.DisplayName)
	require.Equal(t, 2, b.refreshes)

	b = newAbsenceBFF()
	start = b.now
	require.Nil(t, b.read(t, context.Background()).Data)
	b.now = start.Add(time.Minute)
	relinked := before
	relinked.LinkGeneration = strings.Repeat("n", len(testLinkGeneration))
	b.recordMetadataRefresh("synthetic", relinked, WebAccount{}, errAbsentNotCleared)
	b.account = relinked
	b.now = start.Add(time.Minute + metadataRefreshBackoff)
	require.Nil(t, b.read(t, context.Background()).Data)
	require.Equal(t, 2, b.refreshes)
}
