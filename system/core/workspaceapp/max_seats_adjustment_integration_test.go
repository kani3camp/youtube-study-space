//go:build integration

package workspaceapp

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"cloud.google.com/go/firestore"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"app.modules/core/repository"
	"app.modules/core/seatcapacity"
	"app.modules/core/studyspaceerror"
	"app.modules/core/timeutil"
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

// fixedShrinkUser は、固定席の削減でなくなる席に座る人。一般席とメンバー席のどちらにも移れる。
var fixedShrinkUser = chatUser{id: "UCsyntheticFixedShrink01", name: "移る人", member: true}

// newFixedShrinkRoom は、fixedShrinkUser が enter で入室してから10分後に、固定席を desired まで減らす直前の部屋を作る。
// どちらの種別も今は4席で、減席はモニターの希望席数で行う。
func newFixedShrinkRoom(t *testing.T, enter string, desired seatcapacity.Seats) *chatRoom {
	t.Helper()
	r := newChatRoom(t)
	r.mustSay(fixedShrinkUser, enter)
	r.now = r.now.Add(10 * time.Minute)
	require.NoError(t, r.repo.UpdateDesiredSeats(context.Background(), nil, desired.General, desired.Member))
	_, err := r.repo.FirestoreClient().Collection(repository.CONFIG).Doc(repository.SystemConstantsConfigDocName).Update(context.Background(),
		[]firestore.Update{{Path: "fixed-max-seats-enabled", Value: true}})
	require.NoError(t, err)
	return r
}

// userSays は、fixedShrinkUser の発言を、減席とは別のプロセスが repo で処理したときの結果を返す。その返信は r.chat に残らない。
func (r *chatRoom) userSays(repo repository.Repository, message string) error {
	user := newRaceApp(repo, r.app.Configs.Constants, func() time.Time { return r.now })
	return user.ProcessMessage(context.Background(), NGWordConfig{}, message, fixedShrinkUser.id, fixedShrinkUser.name, "https://example.com/"+fixedShrinkUser.id, false, false, true)
}

const (
	generalFixedShrinkNotice = "座席数を2に固定します↘ 必要な場合は退出してもらうことがあります。"
	memberFixedShrinkNotice  = "メンバー限定の座席数を2に固定します↘ 必要な場合は退出してもらうことがあります。"
)

// モニターの希望席数で固定席を減らす途中に残る席へ移っていた人は、移った席でそのまま続ける。書き込みも返信もしない。
// もう一方の種別の席は、番号が減らした後の席数より大きくても残る席である。
func TestAdjustMaxSeatsMonitorPathKeepsUserWhoMovedToRemainingSeat(t *testing.T) {
	shrinkGeneral, shrinkMember := seatcapacity.Seats{General: 2, Member: 4}, seatcapacity.Seats{General: 4, Member: 2}
	for _, tc := range []struct {
		name, enter, move, notice string
		desired                   seatcapacity.Seats
	}{
		{"一般席の中", "!3 読書", "!2", generalFixedShrinkNotice, shrinkGeneral},
		{"一般席からメンバー席", "!3 読書", "/4", generalFixedShrinkNotice, shrinkGeneral},
		{"メンバー席の中", "/3 読書", "/2", memberFixedShrinkNotice, shrinkMember},
		{"メンバー席から一般席", "/3 読書", "!4", memberFixedShrinkNotice, shrinkMember},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newFixedShrinkRoom(t, tc.enter, tc.desired)
			posted := len(r.chat.Messages())
			var moved map[string]map[string]any
			r.repo.beforeAttempt = func(int) {
				if moved != nil {
					return
				}
				require.NoError(t, r.userSays(r.repo.FirestoreControllerImplements, tc.move))
				moved = r.snapshot()
				r.now = r.now.Add(5 * time.Minute)
			}

			require.NoError(t, r.app.AdjustMaxSeats(context.Background()))

			require.NotNil(t, moved, "退室の直前に割り込めていない")
			require.NotEmpty(t, r.seatOf(fixedShrinkUser))
			r.requireSeatCounts(tc.desired, tc.desired)
			after := r.snapshot()
			// 席数の更新だけは減席の結果なので、ここでは比べない。
			constantsKey := repository.CONFIG + "/" + repository.SystemConstantsConfigDocName
			delete(moved, constantsKey)
			delete(after, constantsKey)
			assert.Equal(t, moved, after, "席・区間・履歴・利用者は、移動した直後のまま")
			assert.Equal(t, []string{tc.notice}, r.chat.Messages()[posted:])
		})
	}
}

// モニターの希望席数で固定席を減らす途中に退室していた人には、退室済みと返信する。
func TestAdjustMaxSeatsMonitorPathRepliesToUserWhoAlreadyExited(t *testing.T) {
	r := newFixedShrinkRoom(t, "!3 読書", seatcapacity.Seats{General: 2, Member: 4})
	posted := len(r.chat.Messages())
	transactions := 0
	r.repo.beforeAttempt = func(attempt int) {
		if attempt != 1 {
			return
		}
		if transactions++; transactions == 1 {
			require.NoError(t, r.userSays(r.repo.FirestoreControllerImplements, "!out"))
		}
	}

	require.NoError(t, r.app.AdjustMaxSeats(context.Background()))

	assert.Equal(t, 1, transactions, "退室のほかにトランザクションを使わない")
	assert.Empty(t, r.seatOf(fixedShrinkUser))
	assert.Equal(t, []string{generalFixedShrinkNotice, "@移る人 さん、すでに退室しています（前回の退室時刻：12時10分）⏰"}, r.chat.Messages()[posted:])
	r.requireSeatCounts(seatcapacity.Seats{General: 2, Member: 4}, seatcapacity.Seats{General: 2, Member: 4})
}

// 退室のトランザクションが再試行されたら、1回目の判定を持ち越さず、2回目に読んだ席で退室させるかを決める。
func TestAdjustMaxSeatsMonitorPathJudgesSeatAgainOnRetry(t *testing.T) {
	for _, room := range []struct {
		name, prefix, seatPrefix, notice string
		desired                          seatcapacity.Seats
	}{
		{"一般席", "!", "", generalFixedShrinkNotice, seatcapacity.Seats{General: 2, Member: 4}},
		{"メンバー席", "/", "VIP", memberFixedShrinkNotice, seatcapacity.Seats{General: 4, Member: 2}},
	} {
		for _, tc := range []struct {
			name                    string
			beforeFirst, afterFirst string // 1回目の判定の前と後に移る席
			wantSaved, wantReply    string
		}{
			{
				"残る席へ移った", "", "2",
				"2番 work「読書」 入室12:10 退室14:00 状態12:10-14:00 | 3番 work「読書」12:00-12:10 600秒 | " +
					"2番 enter-room 12:10、3番 enter-room 12:00、3番 exit-room 12:10 | なし | 累計600秒 本日600秒 既定0分 色なし 入室12:10 退室12:10",
				"",
			},
			{
				"残る席からなくなる席へ移った", "2", "4",
				"なし | 3番 work「読書」12:00-12:10 600秒 | " +
					"2番 enter-room 12:10、2番 exit-room 12:10、3番 enter-room 12:00、3番 exit-room 12:10、4番 enter-room 12:10、4番 exit-room 12:10 | なし | " +
					"累計600秒 本日600秒 既定0分 色なし 入室12:10 退室12:10",
				"@移る人 さんが退室しました🚪 （+ 0分、%s4番席）",
			},
		} {
			t.Run(room.name+"・"+tc.name, func(t *testing.T) {
				r := newFixedShrinkRoom(t, room.prefix+"3 読書", room.desired)
				posted := len(r.chat.Messages())

				runSeatRace(t, r.repo.FirestoreControllerImplements, interruptFirst, func(repo repository.Repository) error {
					if tc.beforeFirst != "" {
						hooked, ok := repo.(*hookedRepository)
						require.True(t, ok)
						hooked.afterSeatsRead = func() {
							hooked.afterSeatsRead = nil
							require.NoError(t, r.userSays(r.repo.FirestoreControllerImplements, room.prefix+tc.beforeFirst))
						}
					}
					r.app.Repository = repo
					return r.app.AdjustMaxSeats(context.Background())
				}, func(repo repository.Repository) error {
					return r.userSays(repo, room.prefix+tc.afterFirst)
				})

				assert.Equal(t, tc.wantSaved, r.savedOf(fixedShrinkUser))
				want := []string{room.notice}
				if tc.wantReply != "" {
					want = append(want, fmt.Sprintf(tc.wantReply, room.seatPrefix))
				}
				assert.Equal(t, want, r.chat.Messages()[posted:])
				r.requireSeatCounts(room.desired, room.desired)
			})
		}
	}
}

// failingExitDateRepository は、退室の書き込みのうち、席の削除・履歴・区間の後に行う退室時刻の記録を失敗させる。
type failingExitDateRepository struct {
	*hookedRepository
	err error
}

func (r *failingExitDateRepository) UpdateUserLastExitedDate(*firestore.Transaction, string, time.Time) error {
	return r.err
}

// 固定席を減らすときに、なくなる席の人の退室が書き込みの途中で失敗したら、退室も席数の更新も残さない。
func TestAdjustMaxSeatsKeepsSeatsWhenExitFailsPartway(t *testing.T) {
	errWrite := errors.New("synthetic write failure")
	for _, room := range []struct {
		name, enter string
		desired     seatcapacity.Seats
	}{
		{"一般席", "!3 読書", seatcapacity.Seats{General: 2, Member: 4}},
		{"メンバー席", "/3 読書", seatcapacity.Seats{General: 4, Member: 2}},
	} {
		t.Run(room.name, func(t *testing.T) {
			r := newFixedShrinkRoom(t, room.enter, room.desired)
			before := r.snapshot()
			r.app.Repository = &failingExitDateRepository{hookedRepository: r.repo, err: errWrite}

			require.ErrorIs(t, r.app.AdjustMaxSeats(context.Background()), errWrite)

			assert.Equal(t, before, r.snapshot())
		})
	}
}

// 残る席の空席がどれも着席制限にかかる人がいる間は、その人をなくなる席へ移さず、席も減らさない。
// 確認のたびに案内やエラーを出さず、もう一方の種別の席の調整は続ける。制限が切れたら、案内してから移し、席を減らす。
func TestAdjustMaxSeatsPostponesShrinkWhileUserCannotUseRemainingSeats(t *testing.T) {
	for _, room := range []struct {
		name, shrinkNotice string
		isMemberSeat       bool
	}{
		{"一般席", "人数が減ったため席を減らします↘ 必要な場合は席を移動してもらうことがあります。", false},
		{"メンバー席", "人数が減ったためメンバー限定席を減らします↘ 必要な場合は席を移動してもらうことがあります。", true},
	} {
		for _, restriction := range []struct {
			name    string
			seatIDs []int
		}{
			{"なくなる席には座れる", []int{2}},
			{"どの席にも座れない", []int{2, 4}},
		} {
			for _, path := range []string{"モニターの希望席数", "Bot の計算"} {
				t.Run(room.name+"・"+restriction.name+"・"+path, func(t *testing.T) {
					ctx := context.Background()
					r := newChatRoom(t)
					owner := &spyMessageBot{}
					r.app.alertOwnerBot = owner
					prefix := "!"
					capacity := seatcapacity.SeatTypeCapacity{BasicSeats: 2, TemporaryRoomSeats: []int{2}}
					rooms := seatcapacity.RoomConfig{General: capacity, Member: capacity}
					// もう一方の種別の席は、同時に4席から6席へ増える。
					grown := seatcapacity.SeatTypeCapacity{BasicSeats: 6, TemporaryRoomSeats: []int{2}}
					desired, before := seatcapacity.Seats{General: 2, Member: 6}, seatcapacity.Seats{General: 4, Member: 6}
					rooms.Member = grown
					if room.isMemberSeat {
						prefix = "/"
						desired, before = seatcapacity.Seats{General: 6, Member: 2}, seatcapacity.Seats{General: 6, Member: 4}
						rooms.General, rooms.Member = grown, capacity
					}
					seated := chatUser{id: "UCsyntheticShrinkSeated01", name: "1番の人", member: room.isMemberSeat}
					restricted := chatUser{id: "UCsyntheticShrinkMoving01", name: "制限中の人", member: room.isMemberSeat}
					r.mustSay(seated, prefix+"1 数学")
					r.mustSay(restricted, prefix+"3 読書")
					for _, seatID := range restriction.seatIDs {
						require.NoError(t, r.repo.CreateSeatLimitInBLACKList(ctx, seatID, restricted.id, r.now, r.now.Add(30*time.Minute), room.isMemberSeat))
					}
					require.NoError(t, r.repo.UpdateDesiredSeats(ctx, nil, desired.General, desired.Member))
					check := func() { require.NoError(t, r.app.AdjustMaxSeats(ctx)) }
					if path == "Bot の計算" {
						control := &BotSeatControl{app: r.app, rooms: rooms}
						check = func() { control.Check(ctx) }
					}

					posted := len(r.chat.Messages())
					saved := r.savedOf(restricted)
					check()
					grownNotice := r.chat.Messages()[posted:]
					require.Len(t, grownNotice, 1, "増やす側の案内だけを出す")
					assert.Contains(t, grownNotice[0], "席を増やします↗")
					check()

					assert.Len(t, r.chat.Messages(), posted+1, "見送る間は何も投稿しない")
					assert.Equal(t, saved, r.savedOf(restricted), "移動も退室もさせない")
					r.requireSeatCounts(before, desired)

					r.now = r.now.Add(31 * time.Minute)
					posted = len(r.chat.Messages())
					check()

					messages := r.chat.Messages()[posted:]
					require.Len(t, messages, 2)
					assert.Equal(t, room.shrinkNotice, messages[0])
					assert.Contains(t, messages[1], "@制限中の人 さんが席を移動しました")
					assert.Contains(t, r.seatOf(restricted), "2番 work「読書」")
					r.requireSeatCounts(desired, desired)
					assert.Empty(t, owner.messages)
					assert.Empty(t, owner.messagesWithError)
				})
			}
		}
	}
}

// 移せる人を移した後に、残る席へ移せない人がいて見送ったときは、席を減らさず、次の確認で案内を繰り返さない。
func TestAdjustMaxSeatsAnnouncesShrinkOnceWhenOnlySomeUsersCanMove(t *testing.T) {
	ctx := context.Background()
	r := newChatRoom(t)
	r.mustSay(chatGeneral, "!3 一般の作業")
	r.mustSay(chatViewer, "!4 花の作業")
	require.NoError(t, r.repo.CreateSeatLimitInBLACKList(ctx, 2, chatViewer.id, r.now, r.now.Add(30*time.Minute), false))
	require.NoError(t, r.repo.UpdateDesiredSeats(ctx, nil, 2, 4))
	posted := len(r.chat.Messages())

	require.NoError(t, r.app.AdjustMaxSeats(ctx))
	require.NoError(t, r.app.AdjustMaxSeats(ctx))

	messages := r.chat.Messages()[posted:]
	require.Len(t, messages, 2)
	assert.Equal(t, "人数が減ったため席を減らします↘ 必要な場合は席を移動してもらうことがあります。", messages[0])
	assert.Contains(t, messages[1], "@一般席の人 さんが席を移動しました")
	assert.Contains(t, r.seatOf(chatGeneral), "1番 ")
	assert.Contains(t, r.seatOf(chatViewer), "4番 ")
	r.requireSeatCounts(seatcapacity.Seats{General: 4, Member: 4}, seatcapacity.Seats{General: 2, Member: 4})
}

// 可変席の削減と、なくなる席への強制移動が重なっても、どちらが先に確定しても、減らした後の定員の外に人を残さない。
// 1番に長時間座った人が2番には座れず、4席のままなら3番へ移る状態で、4席から2席へ減らす。
func TestShrinkRacesWithForceMoveIntoRemovedSeat(t *testing.T) {
	const (
		moveBeforeCheck  = "席の一覧を読んだ直後に強制移動が確定"
		moveBeforeCommit = "なくなる席を確かめた後に強制移動が先に確定"
		shrinkFirst      = "なくなる席を確かめた後に削減が先に確定"
	)
	for _, isMemberSeat := range []bool{false, true} {
		for _, path := range []string{"モニターの希望席数", "Bot の計算"} {
			for _, order := range []string{moveBeforeCheck, moveBeforeCommit, shrinkFirst} {
				t.Run(fmt.Sprintf("メンバー席=%t・%s・%s", isMemberSeat, path, order), func(t *testing.T) {
					ctx := context.Background()
					now := time.Date(2026, 10, 24, 12, 0, 0, 0, timeutil.JapanLocation())
					// もう一方の種別の席は、同時に4席から6席へ増える。
					shrinking := seatcapacity.SeatTypeCapacity{BasicSeats: 2, TemporaryRoomSeats: []int{2}}
					growing := seatcapacity.SeatTypeCapacity{BasicSeats: 6, TemporaryRoomSeats: []int{2}}
					rooms := seatcapacity.RoomConfig{General: shrinking, Member: growing}
					desired, postponed := seatcapacity.Seats{General: 2, Member: 6}, seatcapacity.Seats{General: 4, Member: 6}
					if isMemberSeat {
						rooms = seatcapacity.RoomConfig{General: growing, Member: shrinking}
						desired, postponed = seatcapacity.Seats{General: 6, Member: 2}, seatcapacity.Seats{General: 6, Member: 4}
					}
					constants := raceConstants
					constants.DesiredMaxSeats, constants.DesiredMemberMaxSeats = desired.General, desired.Member
					repo, snapshot := systemMoveCase{constants: constants, isMemberSeat: isMemberSeat}.prepare(t, longSittingSeat(now, 1))
					require.NoError(t, repo.CreateSeatLimitInBLACKList(ctx, 2, snapshot.UserID, now, now.Add(30*time.Minute), isMemberSeat))

					var posted []string
					shrink := func(repo repository.Repository) error {
						app := newRaceApp(repo, constants, func() time.Time { return now })
						defer func() {
							posted = app.chat.Messages()
							assert.Empty(t, app.alerts.Alerts())
						}()
						if path == "Bot の計算" {
							(&BotSeatControl{app: app.WorkspaceApp, rooms: rooms}).Check(ctx)
							return nil
						}
						return app.AdjustMaxSeats(ctx)
					}
					forceMove := func(repo repository.Repository) error {
						err := newRaceApp(repo, constants, func() time.Time { return now }).OrganizeDBForceMove(ctx, []repository.SeatDoc{snapshot}, isMemberSeat)
						if order == shrinkFirst {
							assert.ErrorIs(t, err, studyspaceerror.ErrNoSeatAvailable, "減らした後の席数で判定し直す")
							return nil
						}
						return err
					}
					requireState := func(wantSeatID int, wantMax seatcapacity.Seats) {
						t.Helper()
						seats := seatsOfUser(t, repo, snapshot.UserID)
						require.Len(t, seats, 1)
						assert.Equal(t, wantSeatID, seats[0].SeatID)
						constants, err := repo.ReadSystemConstantsConfig(ctx, nil)
						require.NoError(t, err)
						assert.Equal(t, wantMax, seatcapacity.Seats{General: constants.MaxSeats, Member: constants.MemberMaxSeats})
						assert.Equal(t, desired, seatcapacity.Seats{General: constants.DesiredMaxSeats, Member: constants.DesiredMemberMaxSeats}, "希望席数は残す")
					}

					switch order {
					case moveBeforeCheck:
						hooked := &hookedRepository{FirestoreControllerImplements: repo}
						hooked.afterSeatsRead = func() {
							hooked.afterSeatsRead = nil
							require.NoError(t, forceMove(repo))
						}
						require.NoError(t, shrink(hooked))
						require.Nil(t, hooked.afterSeatsRead, "席の一覧の直後に割り込めていない")
					case moveBeforeCommit:
						runSeatRace(t, repo, interruptFirst, shrink, forceMove)
					case shrinkFirst:
						runSeatRace(t, repo, operationFirst, shrink, forceMove)
						requireState(1, desired)
						return
					}

					requireState(3, postponed)
					require.Len(t, posted, 1, "増やす側の案内だけを出す")
					assert.Contains(t, posted[0], "席を増やします↗")

					now = now.Add(31 * time.Minute) // 2番の着席制限が切れる
					require.NoError(t, shrink(repo))

					requireState(2, desired)
					require.Len(t, posted, 2)
					assert.Contains(t, posted[0], "席を減らします↘")
					assert.Contains(t, posted[1], "席を移動しました")
				})
			}
		}
	}
}
