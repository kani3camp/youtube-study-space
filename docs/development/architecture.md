# Developer Architecture Notes

This document records architecture details that are easy to miss when changing one component in isolation. Runtime code and tests remain authoritative; update this document when the responsibility boundary changes.

## Room state and max-seat control

The livestream monitor is currently both a renderer and one participant in the max-seat control loop.

```mermaid
flowchart TD
    Rooms[Monitor room definitions<br/>basic + temporary rooms]
    Seats[(Firestore seats / member-seats)]
    Constants[(Firestore config/constants<br/>max_seats / desired_* / mode)]
    Monitor[YouTube Monitor<br/>MainContent.tsx]
    API[set_desired_max_seats API]
    Desired[(Firestore desired_max_seats<br/>desired_member_max_seats)]
    Bot[Go Bot<br/>AdjustMaxSeats]
    Current[(Firestore max_seats<br/>member_max_seats)]

    Rooms --> Monitor
    Seats --> Monitor
    Constants --> Monitor
    Monitor -->|calculate desired counts| API
    API --> Desired
    Desired --> Bot
    Constants --> Bot
    Bot -->|increase / shrink / move / exit| Seats
    Bot --> Current
    Current --> Monitor
```

上の図は、環境変数 `SEAT_CONTROL_ROOM_CONFIG` を設定していないとき（既定）の流れです。設定すると、Bot が自分で希望席数を計算します（[Bot による希望席数の計算](#bot-による希望席数の計算既定は無効)）。

### Values with different roles

| Value | Role | Primary source/consumer |
| --- | --- | --- |
| `max_seats` / `member_max_seats` | Current seat-count limit used by the system. | Firestore `config/constants`; backend reconciliation and monitor layout construction |
| `desired_max_seats` / `desired_member_max_seats` | Requested target. The monitor writes these through the API; the Bot reconciles current limits toward them. With `SEAT_CONTROL_ROOM_CONFIG` set, the Bot overwrites them with its own calculation. The Lambda skips the write when both values already match the latest stored values, and otherwise writes both in one update. | `set_desired_max_seats` Lambda, `WorkspaceApp.AdjustMaxSeats` |
| Basic room seat count | Capacity explicitly represented by the normal room-layout definitions. In fixed mode this becomes the requested capacity. | `youtube-monitor/src/rooms/rooms-config.ts` (also exported to the backend; see [定員の正本](#定員の正本と希望席数の計算)) |
| Temporary rooms | Extra layouts used to cover variable capacity when more seats are required. | `youtube-monitor/src/rooms/rooms-config.ts`, layout builders |

### Fixed-seat mode

When `fixed_max_seats_enabled` is true, the monitor uses the total seats in the **basic room definitions** as the desired general capacity, and the corresponding fixed-member logic for member seats. Temporary rooms are not the mechanism for expanding fixed capacity.

On the backend, shrinking a fixed capacity is operationally significant: `max_seats_adjustment.go` can make users whose seat IDs are above the new limit exit. A user who has moved to a remaining seat (including one of the other seat type) before the exit commits stays there, with no extra write or reply. Therefore changing the number of seats in a basic layout can change system behavior even if the diff appears to be visual-only.

### Variable-seat mode

When fixed mode is disabled, the monitor calculates desired capacity from current occupancy, `min_vacancy_rate`, the basic-room capacity, and temporary-room definitions. Temporary rooms allow the UI to cover capacity beyond the basic rooms while the desired/current values converge.

The backend rejects a shrink that would violate the configured vacancy constraint. When shrinking is valid, users occupying seats above the new limit may be moved before `max_seats` is updated.

モニターが希望席数を送信するのは、設定と両方の席の一覧がサーバーとそろっている間だけです。届く前の空の一覧や、Firestore の SDK が未同期と知らせた後の古い値では送りません。3つともそろったら、その時点の値で改めて判断します。SDK が切断に気づくまでの間は、古い値を送ることがあります。

同じ画面の中では送信を1件ずつ行い、通信に失敗したときは5〜60秒の間隔を空けて最新の値を送り直します。この待ち時間は、途中で同期し直しても短くしません。応答を30秒で打ち切った要求がサーバーで後から処理された場合や、画面を開き直した場合、複数の画面を開いている場合の書き込みの順序は保証しません。

### 希望席数の上限

一般席・メンバー席とも、希望席数が `seatcapacity.MaxSeats`（1000席）を超える要求は反映しません。API（`set_desired_max_seats`）は 400 を返して書き込まず、Bot（`AdjustMaxSeats`）は希望席数を現在の席数に戻してオーナーへ知らせます。部屋を増やして通常の希望席数が上限に近づいたら、先に上限を見直してください（余裕は `seatcapacity_test.go` で確かめています）。

### 定員の正本と希望席数の計算

定員の正本は、モニターの部屋定義です（`youtube-monitor/src/rooms/` のレイアウトと `rooms-config.ts`）。基本の部屋の席数、臨時の部屋の席数と並び、PROD / DEV の違い、一般席とメンバー席の区別を含みます。

バックエンドは、部屋定義から生成した `system/core/seatcapacity/room-capacities.json` をバイナリに埋め込んで使います。このファイルは手で編集しません。部屋の席数か、臨時の部屋の並びが変わったら、次のコマンドで更新してコミットします。更新を忘れるとモニターのテストが失敗します。

```sh
cd youtube-monitor
pnpm generate:room-capacities
```

希望席数の計算は、モニターの `deriveRoomState`（`youtube-monitor/src/components/main-content-derived.ts`）とバックエンドの `system/core/seatcapacity` の両方にあります。次の2つを守ってください。

- 計算の規則を両方で同じにする。両方のテストが `system/core/seatcapacity/testdata/desired-seats-golden.json` を読み、同じ入力から同じ結果になることを確かめるので、規則を変えるときは両方の実装とこのファイルを一緒に変える。
- 空席率は倍精度で計算する。`ConstantsConfigDoc.MinVacancyRate` は単精度なので、希望席数の計算には使わない。切り上げの境目で、臨時の部屋1つ分の違いが出ることがある。

### 希望席数の照合

Bot は、Firestore に保存された希望席数（`desired_max_seats` / `desired_member_max_seats`）と、バックエンドが計算した希望席数を比べてログに残せます（`system/core/workspaceapp/desired_seats_parity.go`）。照合は Firestore を読むだけで、席数には影響しません。`SEAT_CONTROL_ROOM_CONFIG` を設定していないときに、モニターの計算とバックエンドの計算が同じになることを確かめるためのものです。設定した後は Bot が希望席数を書き換えるので、モニターとの比較にはなりません。

これは、席数の制御をモニターからバックエンドへ移す間だけの暫定機能です。モニターが希望席数を送らなくなったら、照合のコード、環境変数 `SEAT_PARITY_ROOM_CONFIG`、この節を削除します。

Bot の環境変数 `SEAT_PARITY_ROOM_CONFIG` に、同じ環境のモニターの `NEXT_PUBLIC_ROOM_CONFIG` と同じ値（`PROD` または `DEV`）を設定すると有効になります。未設定なら動きません。

#### 分類

1分ごとに、**バックエンドが計算した希望席数**を次の表の値と比べます。一般席とメンバー席の組で比べ、両方が同じときだけ「同じ」とします。

| 分類 | バックエンドが計算した希望席数は | 意味 |
| --- | --- | --- |
| `matched` | 保存された希望席数と同じ | 一致 |
| `waiting` | 保存された希望席数とは違うが、現在の席数（`max_seats` / `member_max_seats`）と同じ | 判定しない。モニターは計算結果が現在の席数と同じ間は送信しないため、Bot が反映するまで古い希望席数が残ることがある |
| `mismatched` | 保存された希望席数とも、現在の席数とも違う | 食い違い |

モニターは席の変化を受けてから送信するため、数秒から数十秒の食い違いは正常です。`mismatched` が5分続いたときだけ `desired seats mismatch persisted` を1回記録し、終わると `desired seats mismatch ended` を記録します。終わったときの分類は `ended_by` で分かります。途中で読み取りに失敗すると、終わりは記録せず、5分を数え直します。

#### 警告の見方

`general_mismatch_seen` と `member_mismatch_seen` は、一般席とメンバー席のどちらが食い違ったかを表します。原因は次の順に確かめます。`*_seen` はどれも、食い違いの始まりから警告までに一度でも当てはまれば `true` です。

1. `unfit_rooms_seen` が `true`：保存された希望席数が、バックエンドの部屋定義からは作れない値でした。モニターと Bot で部屋定義の版が違うか、`SEAT_PARITY_ROOM_CONFIG` が環境と合っていません。
2. 食い違った側の席で、`desired_*` と `current_*` が同じ値になり、`backend_*` がそれより小さい：Bot が席を減らす要求を却下した可能性があります。`AdjustMaxSeats` は却下すると希望席数を現在の席数に戻しますが、モニターは次に席の情報か設定が変わるまで再送しないため、食い違いが5分を超えて続くことがあります。食い違いが始まったころの Bot のログに「減らそうとしすぎ。desiredは却下します。」があれば、これが原因です。
3. どちらでもない：モニターの停止や認証失効、席数 API への送信の失敗が続いて、古い希望席数が残っている可能性があります。モニターと API が動いていたなら、警告に出た使用中の席数と設定を、両方の計算に入れて結果を比べます。

#### 集計の見方

1時間ごとに `desired seats parity summary` で、各分類の回数、読み取りに失敗した回数（`failed`）、警告した回数（`recorded_mismatches`）、保存された希望席数が部屋定義から作れない値だった回数（`unfit_rooms`）を残します。

- 警告がないだけでは、一致していたとは言えません。集計が毎時間残っていて、`matched` が大半を占めることも確かめます。
- `waiting` が続くか途中に挟まると、部屋定義が違っていても警告は出ません。`unfit_rooms` は分類に関係なく数えるので、0でなければ部屋定義の違いを調べます。
- 読み取りの失敗は `error_class` で区別します。`seat_parity_constants_invalid` は `config/constants` の項目の欠けか型違い、`seat_parity_read_failed` は Firestore の読み取りの失敗です。
- Bot が止まっている間は、照合も集計も止まります。

ログに出すのは件数・席数・設定だけで、利用者の情報は含めません。

### Bot による希望席数の計算（既定は無効）

Bot の環境変数 `SEAT_CONTROL_ROOM_CONFIG` に、同じ環境のモニターの `NEXT_PUBLIC_ROOM_CONFIG` と同じ値（`PROD` または `DEV`）を設定すると、Bot はモニターが送った希望席数の代わりに、自分で計算した希望席数で席数を調整します（`system/core/workspaceapp/bot_seat_control.go`）。モニターが止まっていても席数の増減が続きます。未設定なら、モニターが送った希望席数で調整します。

Firestore の設定ではなく環境変数にしているのは、Firestore を読めないときにどちらの計算を使うかが曖昧にならず、部屋の定義を埋め込んだバイナリと同じ場所で指定できるためです。`config/constants` に項目を足すと増える、起動時の未設定の項目の確認も増えません。代わりに、切り替えと戻しには Bot の再起動が必要です。

#### 有効なときの動き

- **Bot の計算だけを正とします。** モニターは希望席数を送り続けますが、席数を決める材料にはしません。Bot は確認のたびに `desired_max_seats` / `desired_member_max_seats` を自分の計算結果に書き換えますが、モニターもその後に書き込めるため、保存された希望席数が Bot の計算と同じとは限りません。
- 計算の後に、固定・可変、メンバー機能、空席率、現在の席数のどれかが変わったら、古い計算を捨てます。希望席数の保存・席の移動・退室・席数の更新のそれぞれを確定するトランザクションの中で確かめ、変わっていればそこで止めて、次の確認で計算し直します。それまでに済んだ移動や退室は戻しません。
- 席の移動・退室、空席率による却下、上限（1000席）、固定・可変の規則は、無効のときと同じです。固定席で席が減ると、なくなる席の人は退室します。退室が確定する前に残る席へ移っていた人は、どちらの場合も退室させません。自分で退室していた人には、無効のときは退室済みと返信し、有効のときは返信しません。空席率で却下したときは、希望席数を現在の席数へ書き戻しません。
- 次のどれかに当たる間は、席数も希望席数も変えません。席が足りなくなっても増やしません。
  - 席数の設定か席の利用状況を読めない、または席数の設定が欠けているか型が合わない、空席率が有限の数でない（調整の途中で欠けたときも、そこで止める）
  - `SEAT_CONTROL_ROOM_CONFIG` の値が `PROD` でも `DEV` でもない
  - 保存された希望席数が、Bot の部屋の定義からは作れない値になっている（モニターと部屋の定義の版が違うか、環境の指定が違う）
- 計算した希望席数が上限を超えたときは、超えた側（一般席かメンバー席）だけを変えません。
- 上のどの場合も、また席数の更新に失敗したときも、オーナーへ知らせます。知らせるのは、理由が変わったときと、調整できる状態に戻ったときです。同じ理由が続く間は1時間ごとに知らせ直し、確認のたびに `seats are not adjusted as calculated` を `error_class` つきでログに残します。

部屋の定義の違いは、モニターが送った値からしか分かりません。モニターの部屋の定義だけが古くても、送った値が Bot の定義からも作れる席数なら気づけません（基本の部屋の1つを、臨時の部屋の先頭へ移した場合など）。このとき Bot が席を減らすと、画面には使えない席が空席として残ります。そのため、有効な間に部屋の席数か並びを変えるリリースでは、**モニターを先に更新し、画面が新しい部屋の定義で動いていることを確かめてから Bot を更新**してください。

更新の途中で部屋の定義の違いを知らせる通知が届くことがあります。モニターは計算結果が今の席数と同じ間は送信しないため、両方をそろえた後も、次に席数が変わるまで「元に戻りました」が届かないことがあります。

#### 切り替える前に確かめること

1. 同じ環境で `SEAT_PARITY_ROOM_CONFIG` を設定し、[希望席数の照合](#希望席数の照合)の集計が毎時間残っていて、`matched` が大半を占めている。
2. `recorded_mismatches` と `unfit_rooms` が0である。0でなければ「警告の見方」で原因を確かめ、計算や部屋の定義の違いではないと分かっている。
3. 照合の期間に、可変席で席が増えた時間と減った時間の両方が含まれている。固定席を使う環境では、固定席の期間も含まれている。
4. 動いているモニターと Bot が、同じ版の部屋の定義を使っている。

#### 切り替え方と戻し方

- 切り替える：Bot の `.env` に `SEAT_CONTROL_ROOM_CONFIG=PROD`（DEV では `DEV`）を足し、Bot を再起動します。`SEAT_PARITY_ROOM_CONFIG` は外してかまいません。席数が変わるときに `adjusting seats to the bot's own calculation` がログに残ります。
- 戻す：次を確かめてから、`SEAT_CONTROL_ROOM_CONFIG` を消して Bot を再起動します。

無効に戻した Bot は、その時に保存されている希望席数をそのまま採用します。Bot の最後の確認の後にモニターが書いた値や、部屋の定義が違う証拠として残した値でも同じです。固定席では、その値まで席を減らし、後ろの席の人を退室させることがあります。そのため、次がそろうまで戻しません。

1. モニターが動いていて、Bot と同じ版の部屋の定義を使い、Firestore と同期している（画面に接続のエラーが出ていない）。部屋の定義の違いを知らせる通知が続いているなら、先に版をそろえる。
2. モニターの送信が落ち着いている。画面の console で最後の送信が終わっていて、送り直しも続いていない。応答を30秒で打ち切った要求は後から書き込まれることがあるので、最後の送信から1分以上待つ。
3. `config/constants` の `desired-max-seats` と `max-seats`、`desired-member-max-seats` と `member-max-seats` がそれぞれ同じで、いまの利用人数と設定から計算した席数とも合っている。違うときは、入退室が少ない時間に、そろうのを待つ。

確かめた後から再起動までの間にも、人の出入りでモニターが送信することがあります。再起動した後に、もう一度3を確かめてください。モニターが止まっているときに戻すと、席数は増減しなくなります。

#### 切り替えた後に消すもの

両方の環境で Bot の計算に切り替え、戻す必要がないと判断したら、次を消します。それまでは戻すために残します。

- モニターの希望席数の計算と送信、`POST /set_desired_max_seats` の API と Lambda
- 希望席数の照合のコードと `SEAT_PARITY_ROOM_CONFIG`
- モニターの希望席数で調整する経路（`checkDesiredMaxSeats`）と、無効にする選択肢
- 保存された希望席数から部屋の定義の違いを見つける処理（送る側がなくなると、違いの証拠も届かなくなるため）

### Change checklist for monitor layouts

Before treating a layout change as visual-only, answer all of these:

1. Does the change alter the number of seats in any basic room?
2. Does it alter temporary-room capacity or ordering?
3. What desired counts are produced in fixed and variable modes?
4. Can any occupied seat ID become greater than the requested/current maximum?
5. Are general and member room calculations both covered?
6. Was `system/core/seatcapacity/room-capacities.json` regenerated if any seat count or temporary-room order changed?
7. If the Bot runs with `SEAT_CONTROL_ROOM_CONFIG`, will the monitor be released before the Bot?

See [`../../youtube-monitor/README.md`](../../youtube-monitor/README.md) for build/test setup.

## Firestore access boundaries

### モニター認証

OBS 上の `youtube-monitor` は Firebase のブラウザ Client SDK を使用します。現在のソースコードでは `seats`・`member-seats`・`menu`・`work-name-trend`・`config/constants` を読み取るために Firebase Auth でログインし、その UID が有効な許可リスト（`_monitor-readers/{uid}`）に登録されている必要があります（custom claim は参照せず、匿名ユーザーや許可リスト外の通常 MyPage ユーザーは拒否します）。

- 注文メニューは、モニターのサーバー側の環境変数 `MENU_CATALOG_URL` を設定すると、Firestore の `menu` ではなく公開された `menu.json` から読みます（自分のサーバーの `/api/menu-catalog` 経由）。未設定なら従来どおり Firestore の `menu` を表示に使います。いずれの場合も `menu` を含む5つの購読のまとまりは変わりません。詳細は [`../../youtube-monitor/README.md`](../../youtube-monitor/README.md) を参照してください。
- ソースコードが存在することと DEV/PROD の Rules やモニター資産が配備済みであることは別であり、Security Rules は WAF や費用上限の代替になりません（サーバー側の Go / Admin SDK は IAM とアプリ認可を使用）。
- OBS ブラウザ上で一度対話的にログインし Firebase のローカル永続化を使う前提です。DEV・本番で適用中の Rules と OBS 実機での再起動・長時間稼働後の復帰・認証失効時の通知と復旧等は 2026-11-15（`v4.33.0` / [#1459](https://github.com/kani3camp/youtube-study-space/issues/1459)）で運営者確認済みですが、クライアント構成や Firestore 購読を変更する場合は既存の `set_desired_max_seats` 制御ループを維持しつつ同範囲の受入試験を再確認してください。
- 関連資料は [モニター課題 #1459](https://github.com/kani3camp/youtube-study-space/issues/1459) / [Firebase Rules 案内](../../firebase/README.md) / [MyPage Phase 0B 条件 #1133](https://github.com/kani3camp/youtube-study-space/issues/1133) を参照してください。

Server-side Go repository tests and browser Client SDK security rules answer different questions:

- normal `go test ./...` validates code without the integration build tag;
- `bash .github/scripts/run-firestore-integration-tests.sh` validates repository/application behavior against Firestore Emulator semantics;
- Firestore Security Rules govern what browser/client SDK callers can read/write and require client-oriented rule validation when that boundary changes.

See [`../../firebase/README.md`](../../firebase/README.md).

## 座席を読んで書き込むトランザクション

座席は、ライブチャットのコマンドと居座り防止処理・席数調整（Bot）、自動退室と休憩の自動復帰（Lambda）が、別々のトランザクションで更新します。座席ドキュメントは全体を上書きするため、古い座席を根拠に書き込むと、退室済みの席の復活や後任者の席の上書きが起きます。

- 本人の現在席を根拠に書き込むときは、`ReadSeatWithUserID`（`IsUserInRoom` / `CurrentSeat`）にトランザクションを渡して検索します。検索条件に一致する席の集合（0件を含む）が競合検知の対象になり、確定までに席が変われば最新の状態で最初からやり直します。
- 判定と書き込みに使う時刻は、現在席を読んだ後に試行ごとに取得します。
- 区間を閉じる時刻と、退室の後に入室する時刻は `timeNotBefore` で決めます。Bot と Lambda の時計がずれていても、同じトランザクションで読んだ区間の始まりや前の退室より前になりません。差が `maxClockSkew` を超える未来の時刻は異常とみなし、合わせずに自分の時計を使います。
- `timeNotBefore` で合わせた時刻は、席・区間・入退室の記録と、そこから求める作業時間・連続日数だけに使います。注文の回数の上限と注文の日時のように、席や区間と別に「今日」を決めるものは `currentTime` を使います。合わせた時刻は翌日になり得るためです。
- 退室と次の入室は、同じ時刻で記録されることがあります。入退室の履歴を順に読むときは、時刻だけで並べず `OrderEnterExitActivities` を使います。
- 作業・休憩の区間は `createWorkSegment` で記録します。終わりが始まりより後でない区間（同じ時刻の操作など）は記録しません。
- 長時間入室制限や可変席の削減による席移動は `moveSeatBySystem` を使います。移動の条件は、席移動のトランザクション内で読んだ現在席に対して判定し直します。退室済みの利用者や、条件を満たさなくなった利用者には、入室・移動・返信のいずれも行いません。
- 固定席の削減による退室も、退室のトランザクション内で読んだ現在席に対して、なくなる席かを判定し直します。残る席へ移っていた利用者には、書き込みも返信も行いません。
- 居座りチェックは、1人の移動に失敗しても残りの人の確認を続けます。移動先の空席がないときは本人へ返信せず、次の確認でやり直します。オーナーへは、空席がない失敗を確認1回・ルームごとに1通にまとめ、ほかの失敗は1人に1通ずつ知らせます。座席の一覧の読み取りには1回20秒の期限があり、応答が返らないときは、確認1回・ルームごとに1通知らせて、次の確認でやり直します。
- 可変席を減らすときの移動先は、減らした後の定員以内の席だけです。次の場合は、その種別（一般席かメンバー席）の席をその回は減らしません。人を退室させることも、なくなる席へ移すこともしません。希望席数は残るので、確認のたびにやり直します。
  - 残る席の空席がどれも着席制限にかかる人がいる。制限が切れるか、その人が退室すると減ります。
  - 席の一覧を読んだ後に、並行する長時間入室制限の席移動などで、なくなる席に誰かが座った。席数は、なくなる席に誰もいないことを確かめるのと同じトランザクションで更新します。席に座る側も同じトランザクションで席数を読むため、どちらが先に確定しても、定員の外に人は残りません。
- 減席の案内は、最初の人の移動か、席数の更新が確定したときに1回だけ投稿します。何人か移してから見送った回は、案内と、移した人への返信が出ます。誰も移さずに見送った回は、どちらも出ません。見送りはオーナーへ通知せず、`postponed shrinking seats` を `reason` つきでログに残します。
- 休憩の終了予定（`CurrentStateUntil`）は自動退室予定（`Until`）を超えません。席移動で `Until` が早まる場合は、`Until` を延ばさずに休憩の終了予定を合わせます。
- 休憩からの復帰は、自動復帰も `!resume` も `Until` より前だけ行います。`Until` に達した休憩席は自動退室に任せ、`Until` より後の時間を作業時間に加算しません。

Firestore Emulator は、トランザクション内クエリでコレクション全体をロックし、別の利用者の操作どうしも競合させます。ロック待ちは約2秒で `Aborted` になり、SDK が再試行します。競合テストは `runSeatRace`（`system/core/workspaceapp/seat_race_integration_test.go`）を使い、時間の経過ではなくトランザクションの試行の開始・終了で順序を固定してください。

## 本日の作業時間

利用者の `daily-total-study-sec` は、`last-exited` の日に退室済みの作業時間です。着席中の分は座席から計算し、退室で加算します。`last-exited` と同じトランザクションで更新し、日をまたぐと、日次処理が0に戻すまで前の日の分が残ります。

- 当日の値として読むときは、必ず `UserDoc.DailyTotalStudySecAt` を使います。最後の退室が前の日なら0、当日ならその日の0時から退室までの長さを上限にします。フィールドの値を直接足すと、前の日の分が混ざります。
- 日次処理は、当日の分を消さないよう、同じメソッドの値に直します。0時の後に退室した利用者は、すでに当日の分だけになっています。
- 日次処理は1人ずつ確定します。途中で失敗しても、同じ日に再実行すれば残りの利用者だけが直り、確定済みの値は変わりません。最後まで終わった日の再実行では何もしません。
- 処理した人数と所要時間は、ログ `daily total reset progress` の `candidate_count`・`reset_count`・`elapsed_ms` に残します。

## Formal specifications

Seat behavior has formal-spec documentation under [`../../formal-spec/`](../../formal-spec/). The FSL documentation distinguishes contracts that are linked to Go verification from specifications that are currently descriptive/unlinked. Do not weaken a specification to make CI pass, and do not assume an unlinked specification is already enforced by the implementation.

## Privacy and retention

Changes to storage, forwarding, archival, or deletion must also be checked against [`../privacy/`](../privacy/). In particular, historical descriptions of raw live-chat archival must not be reintroduced as current architecture after that path has been retired.

## Current architecture vs desired direction

**Current fact:** the monitor participates in max-seat control as described above. The Bot can take over the calculation with `SEAT_CONTROL_ROOM_CONFIG`, which is off by default.

**Design direction:** prefer moving control decisions out of the presentation client so the monitor can eventually become a read/render-only component. This is a target boundary, not a statement that migration is complete. Until code changes remove the request path, reviews and tests must assume the current control loop exists.

## CIの検証境界

[CI](../../.github/workflows/ci.yml) は PR の変更パスを検出し、同じツリーの再利用可能な検証ワークフローを呼び出して必須チェックを報告します（常時実行の Repository 検証は 1 ジョブにまとめ、4 つの検証を独立したコンテナで順次実行します）。

| 再利用可能 Workflow | 責務 |
| --- | --- |
| [ci-system.yml](../../.github/workflows/ci-system.yml) | Go lint・テスト、生成ファイル、Firestore Emulator |
| [ci-frontend.yml](../../.github/workflows/ci-frontend.yml) | YouTube Monitor・MyPage・Docs Site の検査とビルド |
| [ci-tools.yml](../../.github/workflows/ci-tools.yml) | Room Image Prompt・Video Maker Simulator・Figma plugin・Formal Spec |
| [ci-infra.yml](../../.github/workflows/ci-infra.yml) | AWS CDK のテストと synth（デプロイなし） |
| [ci-repository.yml](../../.github/workflows/ci-repository.yml) | ベースイメージ報告テスト・Node 型定義ポリシー・文書リンク・CI 契約・actionlint |
| [ci-gcp-terraform.yml](../../.github/workflows/ci-gcp-terraform.yml) | Core GCP Terraform / MyPage platform / MyPage OAuth TTL の認証なし IaC 検証（`ci.yml` は自分の commit、`terraform.yml` は Plan/Apply 対象の固定 commit を渡す） |

### 変更検知と隔離コンテナでの実行

- [変更検知](../../.github/scripts/detect-ci-paths.sh) で変更したドメインを選択します（ワークフロー・共有 CI action・選択結果の契約・未分類の CI スクリプト変更時は全グループを選択。既知の文書チェッカー 2 本は常時実行の Repository 検証で網羅するため追加グループを選択しません）。変更のないドメインはスキップし、Repository 検証は毎回実行します（手動 `ci.yml` 実行も認証なしで全ドメインを再検査します）。
- Ruleset の必須チェックは `CI Gate` であり、[Gate の判定](../../.github/scripts/check-ci-results.py) が呼び出し先の失敗・キャンセル・変更検知欠損・Repository 検証未成功・選択モジュールのスキップを拒否します。
- 検査ツールと [コンテナ実行スクリプト](../../.github/ci-validation/validate.sh) は対象コード取得前に実行元の checkout からビルドします。Repository 検証は 1 ジョブで隔離イメージを 1 回ビルドし、`base-image`・`node-policy`・`docs`・`contracts` の 4 件を独立した非 root コンテナで読み取り専用マウントして実行します（runner 環境変数・キャッシュトークン・Docker ソケットは渡さず、Repository 共通検査は通信も禁止）。4 件すべての結果をログと Step Summary に記録し、1 件でも失敗すれば失敗とします（コンテナ出力は結果表へ取り込みません）。
- Terraform 検査では固定の検査（`fmt`・`validate`・provider lock・`terraform-static`）を対象コミットのテスト（`terraform-tests`）より前に別コンテナで実行し、テストコードによる HCL 書き換えが固定検査へ影響しないようにしています（`terraform-static` は `registry.terraform.io/hashicorp/*` のみ許可し、読み取り専用の `/source` に対して最後に `init`/`validate` を実行）。固定検査の完了後、対象コミットのテストは `contracts` と `native` の 2 つのシャードに分け、それぞれ別のコンテナで並列に実行します。どの検査が失敗しても他の検査は最後まで実行し、ジョブは失敗になります。シャードの割り当ては `validate.sh` とワークフローの両方に定義しており、[サンドボックスの契約テスト](../../.github/scripts/test_ci_validation_sandbox.py) で一致を確認しています。

### Terraform・アプリケーション配備との分担

- [Terraform](../../.github/workflows/terraform.yml) ワークフロー（オーナーによる `workflow_dispatch` および DEV PR Plan）が Plan / Apply を担当します。[ソース解決器](../../.github/scripts/terraform_source_pin.py) で対象 SHA を固定したうえで認証なし検証（`ci-gcp-terraform.yml`）を通し、認証付き実行器へ `expected_sha` を渡します（Plan ジョブと Apply ジョブがそれぞれ独立に Plan を生成し、HMAC 一致時のみ Apply 内の保存 Plan を適用するため、Core の適用前 Plan は計 2 回となり、適用後の no-op 検証 Plan も維持します）。
- MyPage のアプリケーション配備はユースケース別の最上位ワークフロー（`Deploy MyPage API` / `Deploy MyPage Frontend` / `Deploy Maintenance Operator`）が担当し、DEV の API と画面には AI 用マシンアカウントも起動できる DEV 専用の入口（`deploy-mypage-api-dev.yml` / `deploy-mypage-frontend-dev.yml`）もあります。`ci.yml` からは呼び出しません（各 Deploy ワークフローは資格情報取得前に対象ドメインの認証なし検査を実行）。詳細は [CI / Terraform / Deploy / Operation workflow 設計](ci-cd-workflows.md) を参照してください。
- CodeQL・GCP Production Readiness・GCP Runtime Ownership Contracts は独立して維持します。CI 契約のローカル検証は以下のコマンドで行えます（`.github/codeql/requirements.txt` 導入済み環境）。

```sh
python3 -m unittest discover -s .github/scripts -p 'test_ci_*.py' -v
bash .github/scripts/test-detect-ci-paths.sh
```

CI では固定版 `actionlint` によるワークフロー検証、変更検知 8,192 通りの網羅テスト、結果判定の契約テストを実行しています。
