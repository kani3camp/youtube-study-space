# Go Backend (`system/`)

`system/` contains the Go backend, YouTube/Discord integrations, Firestore repository/application logic, Lambda handlers, and Fargate batch jobs. Repository-wide agent rules are in [`../AGENTS.md`](../AGENTS.md), and system-specific AI guidance is in [`AI_COLLABORATION_GUIDE.md`](./AI_COLLABORATION_GUIDE.md).

## Initial setup and safe verification

Use [`go.mod`](./go.mod) as the canonical Go/toolchain/dependency source.

```sh
cd system
go mod download
go test -shuffle=on ./...
```

For lint/generation, use the same commands documented in `../AGENTS.md` and CI. Firestore behavior that depends on Emulator semantics is checked from the repository root:

```sh
bash .github/scripts/run-firestore-integration-tests.sh
```

These checks are intentionally separate from real-service execution.

## SeatAppearance V2 drain audit

Release 2 の前に、read-only CLI で `seats` / `member-seats` の V1 残数を確認する。

```sh
cd system
go run ./cmd/seat-appearance-drain-audit <expected-project-id>
```

デプロイ順序、production gate、rollback 条件は [`../docs/development/seat-appearance-v2-rollout.md`](../docs/development/seat-appearance-v2-rollout.md) を参照する。

## Real-service execution

`go run ./cmd/youtube-bot` is **not a normal test command**. Startup loads local environment/credential configuration, connects to configured Google/YouTube/Discord services, and can post chat/notifications or mutate Firestore state.

Only run it for an explicitly authorized real-environment smoke test. Before proceeding past startup, verify the Google Cloud Project ID printed by the program is the intended target. Never copy credential values into documentation, issues, or logs.

Bot の任意の環境変数 `SEAT_PARITY_ROOM_CONFIG` に、接続先の環境に合わせて `PROD` または `DEV` を設定すると、モニターとバックエンドの希望席数を照合してログに残す。席数の制御には影響しない。席数の制御をバックエンドへ移す間だけの暫定機能で、モニターが希望席数を送らなくなったら、この環境変数ごと削除する。ログの見方は [`../docs/development/architecture.md`](../docs/development/architecture.md) の「希望席数の照合」を参照する。

## Bot の止め方

`cmd/youtube-bot` は、Ctrl+C（SIGINT）か SIGTERM を1回受けると、新しいチャットの取得をやめ、取得済みの発言を最後まで処理してから終了する。次の取得までの待ち時間、失敗後の再試行の待ち時間、取得位置の読み取りの途中なら、待たずに終わる。時間の読み取り（`ENTRY_TIME_AI_MODE`）を待っている入室は、答えを待たずに入室させてから終わる。この終了そのものについて、チャットにもオーナーの Discord にも通知は送らない。

- 急ぐときは、もう一度 Ctrl+C を押すとすぐ終わる。1回目から60秒たっても終わらないときも、自動で終わる（ログを書き終えるのを最大1秒待つ）。どちらも、残りの発言は処理されない。取得位置は処理の前に保存するため、次の起動でも取り戻せない。
- 起動の完了（「Botが起動しました。」の通知）より前は、1回の Ctrl+C ですぐ終わる。
- 配信中に止めたまま約10分たつと、起動し忘れや起動の失敗に気づけるよう、[配信監視](#bot-の停止の見つけ方)がオーナーの Discord に知らせる。
- 居座り防止は、移動の途中の席を終えたところで止まる。希望席数の照合はすぐ止まる。
- `go run` で起動していても、Ctrl+C は Bot と `go run` の両方に届き、`go run` は Bot が終わるまで待つ。Bot が終了コード 0 で終わったときは `go run` も 0 で終わり、0 以外のときは `exit status N` と表示して `go run` 自身の終了コードは 1 になる。
- SIGTERM は Bot のプロセスに送る。`go run` だけに送ると、`go run` が先に終わり、Bot は動き続ける。
- `CHAT_HINT_JUDGE_MODE=count` の前日分の集計は、送信の処理に入っていれば、停止の途中でも5秒を上限に送る。日付が変わってから次の確認の前に止めると、その集計は送られない。
- 端末のウィンドウを閉じると、処理を待たずに終わる。閉じる前に Ctrl+C で止める。Windows と macOS では、ウィンドウを閉じたときの60秒の猶予を保証しない。

## Bot の起動方法と終了コード

`cmd/youtube-bot` の起動には、人が端末で確認する方法（従来どおり）と、人の入力なしで起動する方法がある。

- **端末で確認する（従来）**: 引数なしで起動する。接続先のプロジェクト ID を表示して `yes` の入力を待ち、未設定の定数があれば項目を表示して、続けるかも確認する。
- **人の入力なしで起動する**: 起動する側が、接続してよいプロジェクト ID を `--expect-project <プロジェクトID>` で渡す。
  - 認証情報から読み込んだ ID と完全に一致したときだけ進み、違えば、通知・チャットへの送信・Firestore への書き込みより前に終了コード 78 で止まる。標準入力は一切読まない。値を空で渡したときも 78 で失敗する（展開漏れで確認が省かれないようにするため）。
  - 照合した ID は、Bot 本体と居座り防止の両方の Firestore の接続先として明示する。Firestore の SDK は、指定がないと環境変数 `GOOGLE_CLOUD_PROJECT` を認証情報より優先するため、照合した ID とは別のプロジェクトにつながり得るからである。
  - 照合するのは、Firestore のプロジェクトだけである。YouTube・Discord・Google スプレッドシート（NG ワード）の接続先と認証は、その Firestore の設定（`config/credentials`、`config/constants`）に従う。
  - 環境変数 `FIRESTORE_EMULATOR_HOST` が設定されているときは、接続先がエミュレーターに変わるため、78 で失敗する。
  - 未設定の定数があるときも、待たずに 78 で失敗する。数値・文字列・時刻はゼロなら未設定とみなす。`bool` の項目は、`false` が正しい値でもあるため値ではなく、`config/constants` の文書に欄があるかを調べ、欄がなければ未設定とみなす。

同じプロジェクトにつなぐ Bot は、1つだけ動かす。2つ動かすと、同じ発言を両方が処理し、入室・注文・返信が二重になる。二重の起動を止める仕組みはないので、入れ替えるときは前の Bot が終わったことを確かめてから起動する。

```sh
# 例: systemd の [Service]。実際の配置・パスはホストごとに決める。ビルド済みのバイナリを使う
WorkingDirectory=/path/to/dir-with-dotenv
ExecStart=/path/to/youtube-bot --expect-project=<プロジェクトID>
Restart=on-failure
RestartSec=30
RestartPreventExitStatus=78
```

`.env` は、起動したときの作業ディレクトリから `.env` という名前で読む。systemd では `WorkingDirectory=` で、`.env` を置いたディレクトリを指定する（[Bot の環境変数](#bot-の環境変数)）。

`go run` は、Bot の終了コードが 0 以外のとき、`exit status 78` のように表示するだけで、自分の終了コードは 1 になる（元の終了コードは伝わらない）。systemd など終了コードで再起動を制御する仕組みには、`go build` で作ったバイナリを使う。

| 終了コード | 意味 | 再起動 |
| --- | --- | --- |
| 0 | 停止の合図（Ctrl+C / SIGTERM）で、取得済みの発言を処理して正常に終了した | 不要 |
| 78 | 設定の誤り。プロジェクト ID が期待値と違う、引数が不正、`.env`（表示は固定の文で、内容は出さない）や認証情報ファイルを読めない、`.env` がない、入力なしの起動で `FIRESTORE_EMULATOR_HOST` が設定されている、未設定の定数がある、起動の確認に「yes」と答えなかった・入力を読み取れなかった | 直してから。再起動しても直らない |
| 75 | 初期化や起動後の準備の失敗。アプリの生成（Firestore・認証情報・メニューの読み取りなど）、NG ワードの取得、居座り防止の初期化（入力なしの起動のみ）。一時的な通信の失敗なら再起動で直るが、原因が設定の誤りかは区別できない（NG ワードのシートの ID の誤り、など） | 待ってから。直らなければ原因を調べる |
| 1 | 停止の合図から 60 秒たっても終わらず、期限で強制終了した（[Bot の止め方](#bot-の止め方)）。入力なしの起動で居座り防止の初期化に失敗して止まる途中で、同じ期限に達したときも含む | 待ってから |
| 130 | OS の停止の合図（Ctrl+C / SIGTERM）が2回届き、強制終了した。居座り防止の失敗による停止の依頼は数えない | 人の操作のため不要 |

- 75 の失敗のうち、アプリの生成と NG ワードの取得は、Bot が起動したと通知する前に終わる。NG ワードの取得に失敗したときだけ、オーナーの Discord に失敗を送る。再起動のたびに送られるため、`RestartSec` で間隔をあける。NG ワードのスプレッドシートの読み取り（2枚のシートをまとめて1回）には、認証の更新を含めて30秒の期限があり、応答が返らないときも失敗として 75 で終わる。
- 居座り防止の初期化が失敗したときは、最初に最大3回（間隔は2秒、4秒）まで試す。応答が返らない読み取りは1回10秒で打ち切り、失敗として数える。それでも失敗した場合は、起動の方法で扱いが違う。オーナーへの通知には、続けて失敗した回数と最新のエラーを書く。
  - **入力なし（`--expect-project`）**: 居座り防止だけが黙って止まるのを避けるため、Bot ごと止める。オーナーの Discord に知らせ、停止の合図と同じ経路（取得済みの発言を処理して終了し、60 秒の期限がある）で止まり、75 で終わる。期限に達したときは 1 で終わる。
  - **引数なし（手で起動）**: Bot は止めず、チャットの処理を続ける。オーナーの Discord に1回知らせ、間隔を延ばしながら（最長10分）起動を試し続け、直ったら1回知らせて居座りチェックを始める。夜中に止まって誰も入室できなくなるのを避けるため。
- 起動後の通常の失敗（チャット取得の失敗など）では、Bot は終了せずに再試行を続ける（[通知](#bot-のチャット取得が失敗したときの通知)を参照）。

## Bot のチャット取得が失敗したときの通知

`cmd/youtube-bot` は、取得位置の読み取り・チャットの取得・取得位置の保存のどれかが続けて失敗すると、オーナーの Discord に次の3種類だけを送る。再試行は、通知の有無に関係なく続ける（間隔は最長5分）。

- **初報**: 2回続けて失敗したとき。1回だけの失敗は知らせない。
- **まとめ**: 失敗が続く間、約30分ごと。経過した時間・連続した回数・始まった時刻・最新のエラーを書く。
- **復旧**: 初報を送ったあとに直ったとき、1回。失敗していた時間・始まりと終わりの時刻・失敗の回数を書く。

失敗の1回ごとの記録は、端末のログ（`fetch failed`）に残る。YouTube からの応答が通信1回あたり30秒返らないときも、取得位置の読み取りが1回30秒で終わらないときも、失敗として同じ扱いになる（取得位置は進めず、同じ位置から再試行する）。認証トークンの更新にも1回30秒の期限があり、認証情報の送り方を固定して1回の更新で通信が2回にならないようにしている。返信の送信と利用者のブロックの期限は、[チャットへの返信が失敗したときの通知](#チャットへの返信が失敗したときの通知)を参照。席数の確認で設定の読み取りが20秒で終わらないときは、端末のログ（`timed out reading desired max seats`）にだけ残し、次の確認でやり直す。発言の処理や席数の調整など、ほかのエラーの通知は間引かない（返信の送信の失敗は、次の節のとおり抑える）。

取得位置を保存できない間は、取得したページの発言を処理しない（返信もしない）。ページは持ち続け、保存だけを再試行する（同じ位置から取り直さない）。保存できたら、持っているページの発言を1回だけ処理する。処理してから保存できずに終わると、同じ発言をもう一度処理してしまうため。取り直さないので、保存できない間に配信が終わっても、取得済みの発言は失われない。

発言の投稿から処理までが90秒を超えたとき（保存の失敗が続いたあとの、保存が直った後のページや、再起動して取り直したページにも、古い発言が入る）、その発言は「遅れて処理する発言」として扱う。席番号で相手を指す `!kick` と `!block`（`/kick`・`/block` を含む）は、その間に席の人が替わっていると別の人に当たるため、モデレーター・オーナーが送ったときは実行せず、「@{名前} さん、処理が遅れて席の人が替わっている可能性があるため、「!block」は実行しませんでした。対象の席を確認してから、もう一度送ってください🙏」（コマンド名は送られたもの）と返信する。権限のない人には、今までどおりの権限エラーを返す。ほかのコマンド（表示だけの `!check` を含む）は、遅れていてもそのまま実行する。

- 遅れの判定は、ページ単位ではなく、発言ごとの投稿時刻（`publishedAt`）で行う。投稿時刻が取れない、または解析できない発言も、遅れているものとして扱う。
- しきい値の90秒は、通常のポーリング間隔（数秒〜10秒ほど）と、YouTube と Bot の時計のずれ、処理の待ち時間で、普段の発言を止めない長さ。長くするほど、席の人が替わっても処分が通る時間が延びる。
- 席の人が同じだと確かめる手段はないため、席番号だけで相手を指す処分は、遅れた発言では行わない。席番号で相手を指すコマンドを足すときは、`isSeatTargetedCommand` にも足す。

保存できない間に止めたとき（停止の合図）は、持っているページを処理せず、次の起動で同じページから始まるように、取得位置を元に戻す保存を1回（10秒を期限に）試みてから終わる。**この場合に限り、取得済みの発言は次の起動で取り直す必要があり、その間に配信が終わっていると取り直せない（処理されないまま失われる。二重に処理することはない）。** 強制終了や、元に戻す保存の失敗でも同じ。保存できない状態が続いているときは、止める前にオーナーへの通知（「チャットの取得位置の保存」）を確かめ、Firestore が直ってから止めるほうが、発言を失いにくい。

## 新規メンバーへのライブチャット案内

メンバーシップ機能が有効なとき、Bot は取得できた新規加入イベントに、その配信のライブチャットでお礼と `/in` の案内を投稿する。対象は加入から24時間未満の通常加入。YouTube が別のイベントとして送るギフトの購入・受領、メンバーシップのアップグレード、マイルストーンは案内の対象外。

Bot を1台で稼働させ、取得位置の先行保存によって処理するページごとに、対象のイベントを1回案内する。Bot を二重起動したり取得位置を手で巻き戻したりすると、通常のコマンド返信と同じく案内も重複し得る。

## チャットへの返信が失敗したときの通知

返信の送信（`PostMessage`）は、1回につき最大3回試す。それでも届かなかったときだけ、オーナーの Discord に知らせる。ただし、「チャットは終了している」と断られたときは、保存されている live chat id を読み直し、使った ID と違えば、その ID で1回だけ投稿し直す（追従の1回は、3回に数えない。最大4回）。読み直した ID が使った ID と同じなら、配信が本当に終わっているので、その返信は黙って諦める（失敗の通知も出さない）。

返信の送信と、利用者のブロック（`!block`・NG ワード）には、通信1回あたり10秒の期限がある（エラー応答の本文が途中で止まったときも同じ）。Bot は発言を1件ずつ処理するため、応答の来ない1件が全員の処理を止めないようにしている。

- 期限切れになった返信は、もう一度送らない。YouTube には届いていることがあり、送り直すと二重に投稿し得るため。残りの試行はせず、分割した長い返信の続きも送らない。下の通知の「失敗」に数えるので、失敗の通知が出ても、チャットには返信が出ていることがある。
- ブロックも送り直さず、ブロックできなかったときと同じ通知をオーナーに送る。実際にはブロックできていることがあるので、YouTube で確かめる。
- 期限切れの後は、次の発言の処理に進む。認証トークンの更新が止まっているときだけは、更新の期限の30秒まで待つ。

- **初報**: 最初の失敗で1回。返信の種類・文字数・エラーの種類を書く。
- **まとめ**: 失敗が続く間、約30分ごと。続いている時間・連続した件数・始まった時刻・直近の失敗の種類と文字数・この間に出たエラーの種類を書く。
- **復旧**: 直ったとき、1回。失敗していた時間・始まりと終わりの時刻・失敗の件数を書く。

新規メンバーへの案内（`PostMessageOnce`）は、加入イベントがあった配信に1回だけ投稿を試みる（期限は返信と同じ）。送信結果が不明な場合も再送しない。案内の失敗も上記の通知の集計に含める。

毎分の整理の Lambda（`youtube_organize_database`）は、実行のたびに作り直されて失敗の数を持ち越せないため、上の3種類には分けない。届かなかった返信1件につき ERROR ログを1件残し（途中の試行の失敗は WARN）、ほかの ERROR ログと同じく `error_log_notify_discord` が Discord へ送る。書く項目は同じ。

この Lambda は、両方のルームの席（自動退室・作業再開）をすべて確定してから、その案内を確定した順に投稿する。YouTube の応答が止まっても席が片づき、作業時間が余分に付かないようにするため。案内1件の期限は、再試行を含めて5秒。期限が切れたら残りの案内は投稿せず、件数だけを ERROR ログ（`organize replies skipped after timeout`）に1件残す。投稿しなかった案内は次の回にも投稿しない（席と作業の記録は確定している）。

案内の文は、席を確定した時点の状態を伝える。投稿までの間に本人が入り直したり休憩したりすると、新しい入室の返信の後に前の退室の案内が届くことや、残り時間が少し古いことがある。順番がそろうのは1回の実行の中だけ。最新の状態は配信の画面で確かめる。

期限切れの着席制限（長時間入室の判定の控え）の掃除は、毎時0分台に始まった回だけ、案内の投稿の後に行う。1回に消すのはリストごとに500件までで、残った分や、起動が抜けた・時間切れになった分は次の1時間後に消す。期限切れの記録は席の判定に使わないため、残っていても入室や席移動には影響しない。

席ごとの自動退室・作業再開の失敗も、Discord の応答待ちで残りの席が遅れないよう、直接は知らせず、処理の名前・席番号・エラーの種類だけの ERROR ログに残す。

通知に書くのは、何の処理の返信か（`!in` などのコマンド名、自動退室、座席数の調整）・返信の文字数・エラーの種類（種類、HTTP の状態、理由コード、型名）だけ。返信の文と外部サービス（YouTube など）が返したエラーの詳細は、視聴者の表示名や作業名を含み得るため、この通知には載せない。失敗のログにもエラーの詳細は出さない（種類・HTTP の状態・理由コード・型名だけ）。返信の送信時のログには、返信の文が出る。通知に載る視聴者の情報の一覧は [`../docs/privacy/bot-discord-notification-inventory.md`](../docs/privacy/bot-discord-notification-inventory.md) を参照する。

## 配信を切り替えたときの Bot の動き

前の配信のチャットが取得できなくなり、配信中の枠が1つだけなら、Bot は再起動なしで新しい配信へ切り替わる。0個か複数のときは切り替えず、再試行を続ける。

- `config` の認証情報の文書にある `youtube-live-chat-id` と `youtube-live-chat-next-page-token` は、必ず組で更新する。手で ID を書き換えるときは、取得位置を空にする。
- 取得位置なしで取得した最初のページ（直近の履歴）の発言は処理しない。処理済みの発言や古いコマンドをまとめて実行しないため。飛ばした件数をオーナーの Discord に1回知らせる。切り替わる前に新しい配信で入力した人は、もう一度入力する必要がある。
- 取得位置が使えないと YouTube が答えたとき（`pageTokenInvalid`）は、配信中のチャットと ID が一致することを確かめてから、取得位置だけを捨てて同じように始める。ほかの失敗では、取得位置を保つ。

## NG ワードの更新

`cmd/youtube-bot` は、NG ワードのスプレッドシートを起動時に読み、その後は5分おきに読み直す。シートを編集すれば、再起動もコマンドも要らない。

- 名前が `01` で始まるシートがブロック、`02` で始まるシートが通知だけの一覧。2〜999行目の A列（有効）・B列（正規表現）・C列（チャンネル名にも適用）を読む。B列が空の行と、A列が `FALSE` の行は使わない（中身も検査しない）。
- 変更があり、全部の行が正しければ、丸ごと差し替えて、件数の変化をオーナーの Discord に1通送る。差し替えは、取得済みの発言を処理し終えた次のページから効く。
- 次のときは、変更をまったく反映せずに**前の設定を使い続け**、オーナーに1回だけ知らせる。直ったら1回知らせる。

| 状況 | 知らせる内容 | 直し方 |
| --- | --- | --- |
| 使えない行がある（正規表現が壊れている、`foo\|` のように空の文にも一致する、A列・C列が `TRUE` / `FALSE` でない）、同じ番号で始まるシートが2枚以上ある | シート・行・列。NG ワードの中身は載せない | 知らせた箇所を直す |
| 件数が急に減った（ブロックか通知の件数、またはそのうちチャンネル名にも適用する件数が、使用中の半分より少ない。0件を含む） | 件数の変化 | 誤りならシートを戻す。意図した変更なら Bot を再起動する |
| 2回続けて読めない（片方のシートだけのときを含む） | 最新のエラー | 通信の一時的な失敗なら自動で直る |

ブロック対象の NG ワードに一致した人（`!block` の対象も同じ）の発言は、その後5分間、コマンドとして処理しない。ブロックより前に送られ、処理を待っている発言で入室しないようにするため。YouTube でのブロックに失敗したときも同じ。モデレーターがブロックを解除しても、この5分は続く（Bot を再起動すると消える）。

起動時に使えない行があるときは、配信を止めないよう、使える行だけで起動して知らせる。直るまでは、ほかの行の変更も反映しない。起動時に0件のシートがあるときも、起動して知らせる。シートを読めないときは起動しない（終了コード 75）。

## Bot の環境変数

`cmd/youtube-bot` は、起動時に作業ディレクトリの `.env`（`utils.TryLoadEnv`）を読み込み、環境変数から次を読みます。すでに設定されている環境変数は `.env` の値で上書きしないため、実行環境の環境変数が優先されます。ただし、`.env` ファイル自体がないと終了コード 78 で起動に失敗します（空のファイルでもかまいません）。

| 環境変数 | 内容 |
| --- | --- |
| `CREDENTIAL_FILE_LOCATION` | Google 認証情報ファイルの場所 |
| `CHAT_HINT_JUDGE_MODE` | 案内が必要な発言の判定。未設定・`off` は何もしない（既定）。`count` は返信せず件数だけ数える |
| `ENTRY_TIME_AI_MODE` | `!in 数学 30分` のように作業名へ書かれた時間の読み取り。未設定・`off` は何もしない（既定）。`on` は AI に聞いて入室に使う |
| `OPENAI_API_KEY` | `CHAT_HINT_JUDGE_MODE=count` か `ENTRY_TIME_AI_MODE=on` のときだけ読む OpenAI の API キー |
| `SEAT_CONTROL_ROOM_CONFIG` | Bot が自分で計算した希望席数で席数を調整する。未設定なら、モニターが送った希望席数で調整する（既定）。`PROD` か `DEV` を設定すると有効になる。切り替える前の確認と戻し方は [`../docs/development/architecture.md`](../docs/development/architecture.md) の「Bot による希望席数の計算」 |
| `MYPAGE_PUBLIC_ENTRY_URL` | マイページの入口 URL。未設定ならコマンドは無効（既定）。詳しくは「マイページの入口 URL コマンド」 |
| `DEV_TREAT_ALL_CHAT_AS_MEMBERS` | DEV のテスト配信専用。`true`（この1つだけ）にすると、チャットした全員をメンバーとして扱う。未設定（既定）なら今までどおり。詳しくは「テスト配信で全員をメンバー扱いにする」 |

`count` は発言の本文を OpenAI へ送るため、有効にする条件・送る情報・残す情報・運用の注意（`GODEBUG=http2debug` を付けて起動しない、など）を [`../docs/privacy/chat-hint-judge-count-mode.md`](../docs/privacy/chat-hint-judge-count-mode.md) で確認してから使います。この試験モードは、返信モードへ移るか見送るかを決めた時点で更新または削除します。

`ENTRY_TIME_AI_MODE=on` は入室のコマンドの作業名を OpenAI へ送ります。答えを受け取れないことが5回続くと、5分間は聞かずに今までどおり入室させます。有効にする条件・送る情報・待たせ方は [`../docs/privacy/entry-time-ai.md`](../docs/privacy/entry-time-ai.md) で確認してから使います。

## テスト配信で全員をメンバー扱いにする

DEV のテスト配信のチャンネルには YouTube のメンバーがいないため、YouTube API のメンバー判定（`IsChatSponsor`）のままでは、オーナー（元からメンバー扱い）以外はメンバー限定席に入室・移動できない。環境変数 `DEV_TREAT_ALL_CHAT_AS_MEMBERS=true` を付けて起動した `cmd/youtube-bot` だけが、チャットした全員をメンバーとして扱う。

- **本番では効かない**。環境変数に加えて、次の**両方**が `test-youtube-study-space`（DEV）と一致するときだけ有効になる。
  - 認証情報の GCP プロジェクト ID
  - Bot が実際に接続している Firestore のプロジェクト ID（接続したクライアントから確定した値。Firestore の接続先は環境変数 `GOOGLE_CLOUD_PROJECT` が認証情報より優先されるため、認証情報だけでは決まらない）
- どちらかが空・取得できない・DEV 以外のときは無効のままにする。環境変数が指定されていたのに無効にしたときは、値は出さずに理由だけ警告する。この判定のために起動を止めることはない（無効のまま通常どおり起動する）。
- 値は小文字の `true` だけを受け付ける（大文字・前後の空白・`1`・`yes` などは無効。空以外なら警告する）。未設定なら本番も DEV も今までと同じ。
- 有効なときは起動時に1行、情報ログを出す。
- 設定の `youtube-membership-enabled` が false のときは、これまでどおり全員が非メンバーになる（この環境変数より優先される）。
- モデレーター・オーナーの判定、NG ワードの確認は変わらない。
- 適用は `cmd/youtube-bot` が発言者の情報を `ProcessMessage` に渡す1か所だけ。メンバーかどうかを見る判定はすべて同じ値を使うため、次も同時にメンバーと同じ扱いになる（分けては扱えない）。
  - メンバー席（`/in` や `/1` など）への入室・移動
  - 1日の注文数の上限（`!order` と、`!in` の `order` 指定）。メンバーは上限なし
  - メンバー向けの絵文字コマンドの置換

## マイページの入口 URL コマンド

環境変数 `MYPAGE_PUBLIC_ENTRY_URL` を設定した `cmd/youtube-bot` だけが、マイページの入口 URL を返すコマンド（`!app`、別名 `!mypage` / `!page` / `!my page`）を有効にする。

- **未設定・空白だけ・不正な値では、コマンド自体が無効**で、これらの発言には今までどおり何も返さない（`!my page` は項目なしの `!my` と同じ案内になる）。マイページは告知前のため、利用者にコマンドの存在を見せない。不正な値のときは、値を出さずに理由だけを起動時に1回警告する。
- 値は `https` の絶対 URL（ホスト必須、全体で64文字以内、印字できる ASCII のみ）に限る。user 情報・query・fragment を含むものは不正とする。利用者ごとの値や token は入れない。
- 返信は、この URL に固定の UTM（`utm_source=youtube` / `utm_medium=live_chat` / `utm_campaign=mypage` / `utm_content=bot_command`）を付けたものと短い一言。入室していない人も使える。コマンド自体は座席・利用者・作業時間のデータを読み書きしない（初めて発言した人の登録は、ほかの発言と同じく行われる）。返信の頻度は `!info` と同じく制限しない。
- `!my page` は `page` だけを指定したときの別名。ほかの項目と並べた場合（例: `!my page min 60`）は別名にせず、今までどおり `!my` の項目として処理する。
- `!` の付け忘れの案内（`utils.DetectMissingPrefixHint`）には加えない。`app` / `page` は普通の単語として発言されうるうえ、未設定の環境では案内した書き方が使えないため。
- 設定値を変えたら Bot を再起動する（起動時にだけ読む）。値を設定するのは Phase 1 の公開承認後。公開の段階は [`../docs/mypage/release/README.md`](../docs/mypage/release/README.md) を参照する。

## i18n翻訳関数の自動生成

翻訳文言（TOML）とメタファイル（TOML）から、型付きラッパー関数を自動生成して利用します。
目的は「引数個数・型のミスをコンパイル時に検出」することです。

- 言語ごとのロケールファイル: `core/i18n/locales/*.toml`
  - 例:
    ```toml
    [common]
    sir = "こんにちは、{0}さん"

    [command]
    exit = "{0}さんは、席番号{1}で{2}分作業しました。お疲れ様でした。"
    ```
- 全言語共通メタファイル: `core/i18n/meta/i18n_meta.toml`
  - ロケールファイルで使用するキーと引数（型指定含む）を定義
  - 例:
    ```toml
    [common]
    sir = ["username: string"]

    [command]
    exit = ["username: string", "seat: int", "workedMin: int"]
    ```
- 生成物: `core/i18n/typed/zz_generated.i18n_messages.go`（パッケージ `i18nmsg`）

設計のポイント:
- 生成コードは `core/i18n/internal/engine` を使用します（`engine.TranslateDefault(...)`）。
- アプリ側は必ず型安全な `i18nmsg.*` を使用してください。
- ロケールは `//go:embed` によりバイナリに埋め込み、`LoadLocaleFolderFS()` で読み込みます。

生成:
```bash
go generate ./...
```


## テスト用mockファイルの作成
使用ツール：https://github.com/uber-go/mock

### systemディレクトリに移動する
```shell
cd system
```

### mockファイルを作成する
**system ディレクトリで** `go generate ./...` を実行してください（CIと同じ手順で、モック生成もここに統合しています）。

```shell
go generate ./...
```


## Discord の通知の開発用の印

DEV から Discord に送る通知は、どれも先頭に `【開発用】` が付く。配信監視・Bot 自身の通知・日次バッチなどの SNS の通知・ERROR ログの通知と、オーナー向け・モデレーター向けの全部の宛先が対象で、本番の通知には何も付かない。

- 環境は、Discord の送り先の設定（`config/credentials`）を読んだ Firestore の、実際の接続先のプロジェクト ID で決める。`test-youtube-study-space`（DEV）と一致したときだけ印を付ける。Bot も Lambda も同じ判定を使い、設定は要らない。
- 接続先を判定できないときは、印を付けずにそのまま送り、警告のログを残す。本番の通知を開発用に見せないためと、判定の失敗で通知を止めないため。
- 印を足すと Discord の1通の上限（2000字）を超える通知だけ、超えた分の末尾を切る。
- 印は送信の共通の入口（`core/moderatorbot`）で付ける。新しい通知を足すときに、文面へ環境を書く必要はない。
- Discord を通らない知らせ（CloudWatch Alarm のメール）には付かない。

## 配信監視の通知

Lambda `check_live_stream_status` は毎分1回、YouTube で配信中の枠と、枠に対応するストリームの状態、それに Bot が動いているかを確認し、オーナーの Discord に知らせる。配信そのものと Bot には手を加えない。

配信の異常として扱うのは次のとき。

- 配信中の枠がない
- 枠に対応するストリームが見つからない
- ストリームの状態が `active` / `ready` 以外、または品質が `good` / `ok` 以外（両方悪くても1通にまとめる）

YouTube API の失敗や時間切れで状態を確認できないときは、配信が止まったとは限らないので、「監視ができていません」として配信の異常とは別に数える。Bot の停止（[次の節](#bot-の停止の見つけ方)）も別に数える。3つが同時に起きたら、それぞれ知らせる。

送る通知は次の3種類だけ。

- **初報**: 配信の異常が5分、確認できない状態が30分続いたとき。Bot の停止は、最後に動いた時刻から約10分。配信の切り替えの短い空白や、すぐ直る失敗は知らせない。
- **まとめ**: 続く間、初報の約30分後、その約1時間後、約2時間後…と間隔を2倍に延ばし、最長で1日1回。意図して配信を止めている間も、設定を変える必要はない。配信の異常の種類が変わったときは、前の通知から30分以上空いていれば次の予定を待たずに知らせ、間隔を約30分に戻す。
- **復旧・再開**: 初報を送ったあとに直ったとき1回。確認できるようになったときは、そのときの配信の状態も書く。

確認に失敗したときの通知とログには、処理の名前・エラーの種類・コードだけを出し、応答の本文は出さない。

通知の記録は Firestore の `config/live-stream-watch-state` に置く。サーバーだけが読み書きし、ブラウザからは読めない。正常な間は書き込まない。前の回と重なって動いても通知が重ならないよう、記録は読んだときのままの場合だけ書き換え、知らせる回は送る前に記録を書いて送る役を確保する（ほかの回が先に書き換えていたら、その回に任せて送らない）。送れなかったら、その欄だけを「知らせていない」に戻し、次の回に送り直す。送っている間にほかの回が別の欄を書き換えていても、最新の記録を読み直してその欄だけを戻す。この文書を消すと、続いている異常を新しい異常として数え直す。最後の保存から1日以上たった記録（監視そのものが長く止まっていたとき）も引き継がず、その異常の復旧は知らせない。

失敗したときは、知らせる側に倒す。

- 記録を読み書きできない間は、続いた時間を確かめずに、異常を見つけるたびに知らせる。復旧の通知も繰り返すことがある。記録を読めない回は、ほかの異常の記録を消さないよう、記録を書き換えない。記録に未来の時刻や矛盾があるときは、すぐに知らせて記録を作り直す。
- Discord への送信に失敗した通知は、次の回に送り直す。ただし、復旧の通知の送信に失敗した直後に再び異常になると、復旧は知らせず、前からの異常の続きとして扱う。
- 認証情報や Discord の設定を読めず監視を始められないときは、この方法では送れないため、ERROR のログからの通知（`error_log_notify_discord`）に任せる。この通知は間引かない。

### Bot の停止の見つけ方

PC の再起動・回線切れ・プロセスの終了・固まりで Bot が止まると、Bot 自身は知らせられない。そこで、Bot が残す「最後に動いた時刻」を監視する。

- 時刻は Firestore の `config/credentials` の `bot-active-at`。Bot がチャットを取得するたびに行う取得位置の保存に相乗りして、Firestore のサーバーの時刻を書く（書き込みの回数は増えない）。YouTube の不調などで取得に失敗したときだけ、再試行のたびに（最長5分おき）この時刻だけを書く。監視は、毎回読んでいる同じ文書で見るため、読み取りも増えない。
- 文書そのものの更新時刻は使わない。中身が同じ保存では進まず、整理の Lambda が返信の失敗をきっかけに配信中のチャットの ID を保存し直したときなどは、Bot が止まっていても進むため。
- 配信中に、この時刻が2分以上古い状態が8分続き、最後に動いてから10分以上たったら知らせる。数分の入れ替えや、Bot の再試行の待ち（最長5分）では知らせない。数えている間に時刻が進んでいたら（監視の記録の保存が欠けた回があったときなど）、数え直す。配信を先に始めたときも、配信が始まってから約8分は Bot の起動を待つ。
- 配信していない間は知らせない。配信中の枠がない状態が5分続いたら、数えていた Bot の停止も消し、次の配信で数え直す（その停止の復旧は知らせない）。5分未満の空白では数え直さない。枠がない状態が続いた長さは、通知の記録とは別に（`no-broadcast-since`）数えるので、ほかの異常を知らせた直後に配信を終えても同じ。
- 時刻が1日以上前なら、Bot を使っていない環境（DEV で画面だけをテスト配信しているときなど）とみなし、新しくは知らせ始めない。すでに数え始めた停止は、1日を過ぎても知らせ続ける。本番でも、Bot を1日以上止めたあとで Bot なしで配信を始めたときは知らせない。
- Bot が動いていてチャットの取得に失敗しているだけなら、この通知は出ず、[Bot 自身の通知](#bot-のチャット取得が失敗したときの通知)だけが届く。例外は、Bot から Firestore に届かないとき。Bot の「チャットの取得位置の読み取り」「チャットの取得位置の保存」の失敗の通知と、この通知の両方が届き得る。コマンドを処理できていないことは、どちらも同じ。
- 見つけられるのは、チャットの処理のループの停止だけ。居座り防止だけが止まったときは分からない。
- `bot-active-at` を書かない版の Bot に戻すときは、先に Lambda を、この項目を見ない版へ戻す。Lambda を残して Bot だけを戻すと、古い時刻が残り、動いていても止まったと知らせ続ける。項目がない間は、Bot の停止を監視しない。
  - Bot を戻した後で、この項目を見る版の Lambda を出すときも同じ。古い時刻が24時間未満なら、配信中は約8〜10分後から知らせ始める（監視の記録を読めないときは、もっと早い）。出す前に、次の手順で `bot-active-at` を消す。すでに知らせ続けているときも、同じ手順で止まる（復旧の通知は出ない）。
    1. この項目を書く版の Bot が終了していることを確かめる。動いていると、次のチャットの取得や再試行で書き戻される。
    2. 対象の環境の Firestore で、`config/credentials` の `bot-active-at` の項目だけを削除する。文書ごと消したり、値を空の文字に変えたりすると、Bot と Lambda が認証情報を読めなくなる。
    3. Lambda を出す（すでに出しているときは不要）。

## 日次バッチ（ECS Fargate）と通知（SNS→Lambda→Discord）

- 実行基盤: AWS ECS Fargate (arm64) 上の単一バッチコンテナ
- オーケストレーション: AWS Step Functions（直列実行）
- スケジュール: EventBridge Scheduler が **毎日 00:00 JST**（CDK では UTC 15:00）に `start_daily_batch` Lambda を実行し、Step Functions が起動。**SFN 定義では先頭に 15 秒の Wait（日付境界ずれ対策）**のあと ECS タスクが実行される
- 実行順序（ECS 上のジョブ）: `reset-daily-total` → `update-rp` → `transfer-bq`
- `transfer-bq` が読むエクスポート: 前日（JST）の終わり、つまり当日の JST 0時以降に始まった Firestore のエクスポートのうち、最初のもの
  - 開始時刻は、既定のフォルダ名（`2017-05-25T23:54:39_76544` の形）を UTC として読む。この形は公式の文書の例に基づく想定で、仕様として保証されたものではない
  - 探すのは、名前が前日の日付で始まるフォルダだけ。当日の JST 9時以降に始めたエクスポートは対象にならない
  - 候補が2つ以上あるときは、全体のメタデータと、転送する2種類のメタデータのファイルがそろった最初のものを優先する。そろったものがないか、確かめられなければ、最初の候補を使い、警告をログに残す（転送する種類のメタデータかデータがなければ、BigQuery の読み込みで失敗する）
  - 前日の途中に始まったものしかなければ、転送せずに失敗にする（Firestore の古い履歴も消さない）。ほかに独自の名前のフォルダがあっても、いつ始まったか分からないので使わない
  - 使えるエクスポートがなくて失敗した日（エラーに `no export that started at or after` が出た日）は、先にエクスポートを取り直し、終わってから下の手順でやり直す。エクスポートは、当日の JST 9時より前に、`users`・`user-activities`・`order-history` をコレクション グループとして指定し、出力先にはバケットだけを指定して始める。全件のエクスポートは BigQuery に読み込めず、生のライブチャットも含みうるので使わない。使えるエクスポートがすでにある日は、取り直しても先に始まったほうが選ばれることがある
  - 開始時刻を読める名前が1つもないときだけ、名前順で最初のものを使い、警告をログに残す。前日の途中に始まったものを見分けられず、行が欠けたまま成功し得るので、この警告が出たら名前と中身を確かめる
- `transfer-bq` のやり直し: 失敗した日は、当日中（JST）に手動で実行し直せる。BigQuery の履歴の表にすでにある行は、文書のパス（`__key__.path`）で見分けて飛ばすので、片方の種類だけ書き込んだ後の失敗でも重複しない
  - 前の実行と、その BigQuery のジョブが終わってからやり直す。同時に動くと、行が重複したり、途中で失敗したりすることがある
  - やり直しは、その日のエクスポートの中身を書き込む。利用者データの削除に対応している間と、対応した日は、[削除の手順](../docs/mypage/support-delete.md)で確かめるまでやり直さない
  - 前のジョブ（`reset-daily-total`・`update-rp`）の失敗で `transfer-bq` が始まらなかった日も、転送されていない。`transfer-bq` は前のジョブの結果を使わないので、前のジョブの復旧を待たず、同じ日のうちに手動で実行する。実行には、CDK の出力 `ManualTransferBqStateMachineArn` のステートマシンを使う（定時のステートマシンは、`transfer-bq` だけを実行できない）
  - 手動の実行の成否は、ステートマシン全体の表示だけで決めず、実行履歴の `manual-transfer-bq` のタスクが成功し、そのログに `successfully transfer yesterday's user activities and order history to bigquery.` があることで確かめる
  - 日付が変わる直前（JST）には始めない。処理の途中で0時をまたぐと、転送する対象日がずれ、入らなかった日が成功として記録されることがある。その日は、下の「転送が抜けた日」の知らせにも出ない
  - 転送するのは、実行した日の前日の分だけ。日付が変わった後にやり直しても、失敗した日に転送するはずだった分は入らない
  - 前からある重複は消さない。文書のパスが NULL の行は見分けられないので、飛ばさずに書き込む
- 転送が抜けた日: 日付が変わるまでにやり直せなかった日の分は、BigQuery に入らない。その後の `transfer-bq` が最後まで成功すると、「成功の記録がない対象日があります」とオーナーの Discord へ知らせる
  - 抜けた日の行も、Firestore の保持期間（`collection-history-retention-days`）を過ぎると消える。N 日なら、対象日の N+1 日後以降に成功した処理で消える
  - 転送は終わり、その後の古い履歴の削除か、成功の記録だけが失敗した日も知らせに入る。次のコマンド（読み取りだけ）で Firestore と BigQuery の日別の件数を比べ、その日の `transfer-bq` の実行ログと合わせて判断する

    ```sh
    # system/ で実行。system/.env が必要（空でも可）。認証情報は対象環境のファイルを指定する
    CREDENTIAL_FILE_LOCATION=/path/to/credentials.json \
      go run ./cmd/history-transfer-gap-audit --from YYYY-MM-DD
    ```

  - 件数の違いは調べる手がかりになるが、件数が同じでも、行がすべて一致する証明にはならない。Firestore の行が消えた後は、件数も比べられない
  - 抜けた日を指定して転送するコマンドはない。Firestore のエクスポートを手作業で BigQuery に読み込んで補わない。利用者の依頼で削除した行が戻るおそれがある
- Google Cloud認証: AWS Task RoleからWorkload Identity Federation (WIF)で既存Service Accountをimpersonate
- ネットワーク: Public Subnet, Public IP割当, HTTPS/DNS/ECS Task credential endpointへの最小egress
- ログ: CloudWatch Logs（ECS/Step Functions/Lambda）
- 通知: 定時実行の全ジョブ成功時に Discord へ完了を1件送信。各ジョブの進捗・件数は CloudWatch Logs に記録。完了通知と CloudWatch Alarm/SFN失敗の通知はいずれも SNS → `sns_notify_discord` Lambda → Discord で送信

### ビルド/イメージ
- Fargateバッチ: `system/Dockerfile.fargate`
- Lambda群: `system/Dockerfile.lambda`
- MyPage Cloud Run API: `system/Dockerfile.mypage-api`
- MyPage Maintenance Operator（Cloud Run Job）: `system/Dockerfile.mypage-maintenance-operator`（メタデータ削除コマンド `/app/mypage-metadata-cleanup` も同じイメージに含む）

### 手動実行（ローカル確認用）
```bash
# Fargate用バッチのローカルビルド例（arm64。Go をクロスコンパイルするので x86_64 ホストでも QEMU は不要）
docker buildx build --platform linux/arm64 -f system/Dockerfile.fargate system --load
```

### base image 更新運用

`Dockerfile.lambda` / `Dockerfile.fargate` / `Dockerfile.mypage-api` / `Dockerfile.mypage-maintenance-operator` の `FROM` は、`image:tag@sha256:...` の形式で **digest 固定** している（再現可能ビルドのため。詳細は issue #693）。digest の更新は基本的に Dependabot の docker ecosystem PR に任せる。

- **Dependabot からの digest 更新 PR が来たとき**:
  - `Base Image Update Report` workflow が、旧/新 digest、現在タグの digest、一致判定を同じ PR コメントへ自動で投稿・更新する
  - workflow はすべての PR `opened` / `synchronize` / `reopened` を拾い、最終差分から Dockerfile 更新が消えた場合は古い report comment を削除する。Dockerfile 更新がない場合は registry 照合を行わず終了する
  - Docker Hub のイメージでは、対象タグで絞り込んだ Docker Hub Tags 画面へのリンクもコメントに表示する
  - Amazon ECR Public のイメージでは、対応する ECR Public Gallery へのリンクもコメントに表示する
  - `gcr.io` のイメージでは、対応する Google Artifact Registry のイメージ画面へのリンクもコメントに表示する
  - registry の現在タグと pinned digest を検証できない場合はコメント／Actions warningで明示するが、この report workflow 自体は advisory としてマージをブロックしない
  - AWS Lambda / Fargate（`Dockerfile.lambda` / `Dockerfile.fargate`）の更新適用:
    1. `aws-cdk/` で `pnpm cdk:diff --profile <dev プロファイル>` を実行し、変更が digest 差し替えだけであることを確認
    2. `pnpm cdk:deploy --profile <dev プロファイル>` で dev 環境にデプロイしてスモーク確認
    3. 問題なければ prod プロファイルで同じ手順を実行
    4. プロファイル切り替えの詳細は [`aws-cdk/README.md`](../aws-cdk/README.md) を参照
  - MyPage Cloud Run API / Maintenance Operator（`Dockerfile.mypage-api` / `Dockerfile.mypage-maintenance-operator`）の更新適用は [`docs/mypage/release/backend-ci.md`](../docs/mypage/release/backend-ci.md) の配備手順に従う
- **手動で base image を更新したいとき**（Go のバージョン上げ、セキュリティパッチの即時適用等）:
  ```bash
  # タグに対する最新 digest を取得
  docker buildx imagetools inspect docker.io/library/golang:1.25 --format '{{.Manifest.Digest}}'
  docker buildx imagetools inspect public.ecr.aws/lambda/provided:al2023 --format '{{.Manifest.Digest}}'
  docker buildx imagetools inspect gcr.io/distroless/static-debian12:nonroot --format '{{.Manifest.Digest}}'
  ```
  取得した `sha256:...` を Dockerfile の `FROM ...@sha256:...` に差し替えて PR を出す。
- **Go のバージョン（minor / major を含む）を上げる場合**は、`go.mod` の `go` バージョンと全 Dockerfile（`Dockerfile.lambda` / `Dockerfile.fargate` / `Dockerfile.mypage-api` / `Dockerfile.mypage-maintenance-operator`）の `golang:<version>@sha256:...` タグを揃えること。この「base image 更新運用」を `system/` における詳細手順の正本とする。
