# メタデータ削除の監視実装と接続手順

29 日経過した公開メタデータと、使われなくなった連携（[仕様](../README.md#使われなくなった連携の消去)）を削除する定期ジョブの呼び出しと、再起動を跨いで監視状態を保持する仕組みを実装しています。

> [!NOTE]
> 本ドキュメントはソースコード上の仕様・実行コマンドと、それを起動する Cloud Run Job・Cloud Scheduler の宣言を説明しています。宣言は Terraform の Apply と Operator の配備を経て実環境に反映されます（[実行基盤の宣言と配備手順](#実行基盤の宣言inframypage-platform)）。アラートと通知先は `infra/gcp` の管轄で、ここでは扱いません。

## 実行コマンド（`cmd/mypage-metadata-cleanup`）

[`system/cmd/mypage-metadata-cleanup`](../../../system/cmd/mypage-metadata-cleanup/main.go) が `MetadataCleanupRunner` を Firestore クライアントと Cloud Logging の健全性シグナル出力先に接続します。バイナリは Maintenance Operator と同じイメージ（[`system/Dockerfile.mypage-maintenance-operator`](../../../system/Dockerfile.mypage-maintenance-operator)）の `/app/mypage-metadata-cleanup` に含め、Cloud Run Job から command 指定で起動します（イメージの ENTRYPOINT は Maintenance Operator のままです）。Cloud Run Job・Cloud Scheduler・IAM は [下記](#実行基盤の宣言inframypage-platform) のとおり `infra/mypage-platform` で宣言します。

- 実行モード: 引数は `-mode=run`（削除処理 `Run`）か `-mode=health`（独立監視 `CheckHealth`）のどちらか 1 つだけです。引数なし・未知の値・重複指定・余分な引数は、認証情報の探索や Firestore 接続より前に終了コード 1 で拒否します。
- 実行先の固定: `MYPAGE_ENVIRONMENT` は `development`（`test-youtube-study-space`、`asia-southeast2`）か `production`（`youtube-study-space`、`asia-northeast2`）のどちらかで、`GOOGLE_CLOUD_PROJECT` と一致する必要があります。ログのリソースラベルには Cloud Run Job が設定する `CLOUD_RUN_JOB` を使い、未設定や不正な名前の場合もクライアント作成前に終了します。Firestore・Firebase Authentication・Cloud Logging の接続先が食い違わないよう、`FIRESTORE_EMULATOR_HOST`・`FIREBASE_AUTH_EMULATOR_HOST` や `GOOGLE_APPLICATION_CREDENTIALS` が設定されている場合も拒否し、実行環境のデフォルト認証情報だけを使います。
- 処理量と制限時間: 1 回の `Run` は 100 件 × 最大 100 ページを処理し、残件があれば成功扱いにしません（[上限に達したとき](#失敗が続くときの確認)）。続けて同じ 10 分の枠の中で、使われなくなった連携の消去と後始末を進めます（[有効にした](#使われなくなった連携の消去の有効化と停止オーナー作業)ときだけ。使った時刻の項目だけを 300 件 × 最大 300 ページ読み、見切れなければ失敗とします）。公開メタデータの処理に失敗しても連携の処理は行い、どちらかに失敗があれば実行全体を失敗とします。1 人分の失敗ではほかの人の処理を止めません。プロセス全体の制限時間は `run` が 11 分（削除処理本体の 10 分 + 後処理の余裕）、`health` が 30 秒です。SIGTERM / SIGINT はキャンセルとして扱い、ランナーが失敗観測の保存と失敗シグナルの送信を試みてから終了します。
- 必要な権限: 実行サービスアカウントには、Firestore の `web-accounts`・`web-account-unlinks`・`mypage-maintenance/metadata-cleanup` の読み書き、`mypage-maintenance/link-cleanup` と `service-access-controls` の読み取り、連携を消すための `web-accounts`・`web-account-unlinks` の削除と `firebaseauth.users.delete`、健全性シグナル用の `logging.logEntries.create` が必要です。宣言しているカスタムロールの内容は [下記](#実行基盤の宣言inframypage-platform) を参照してください。
- 出力: 標準出力には固定形の JSON を 1 行だけ書きます。`run` は `mode` と匿名の観測結果（開始・完了時刻、結果、固定段階名、件数。連携の消去が有効なときだけ、件数を `links` に、見た数 `scanned`・消した数 `removed`・直前に状態が変わった数 `changed`・全データ削除中・消去の停止・取得日時がゼロ値のために飛ばした数 `held`・後始末した数 `swept`・失敗した数 `failed`、有効にする記録か対象の一覧を最後まで読めなかったことを表す `incomplete` を入れます）、`health` は `mode`・`checkedAt`・`alert`・`reason` です。失敗時は標準エラーへ固定の状態文字列だけを書いて終了コード 1 で終了し、依存先の生エラーは公開ログに出しません。

### 健全性シグナルの出力先（Cloud Logging）

`CloudLoggingMetadataCleanupHealthRecorder` は、シグナルごとに Cloud Logging の `entries:write`（`https://logging.googleapis.com/v2/entries:write`）へ構造化ログを 1 件書き込みます。標準出力は書き込み期限を設定できないため使いません。

- ログ名: `projects/<project>/logs/mypage-metadata-cleanup-health`
- リソース: `cloud_run_job`（ラベル `job_name`・`location`・`project_id`）
- 重大度: `alert` が真なら `WARNING`、偽なら `INFO`
- `jsonPayload`: `checkedAt`・`alert`・`reason` だけを含みます（許可リスト外の値や `alert` と `reason` の不整合は送信前に拒否します）。
- 認証: アプリケーションのデフォルト認証情報から `logging.write` スコープのトークンを取得します。実行サービスアカウントには `logging.logEntries.create` 権限が必要です。
- 受理の判定: ランナーが与える 2 秒の制限時間内に HTTP 2xx の応答を最後まで読み切れた場合だけ受理とみなします（途中切断・読み取り失敗・64 KiB を超える応答は未受理です）。それ以外のステータス・タイムアウト・トークン取得失敗はエラーとし、エラーには固定の文言とステータスコードだけを含めます（応答本文やトークンは含めません）。リダイレクトは追いません。
- アラートの条件: 健全性シグナルを数えるログベースの指標は、ログ名 `projects/<project>/logs/mypage-metadata-cleanup-health` で絞り込みます。Cloud Run は標準出力の 1 行 JSON も構造化ログとして `run.googleapis.com/stdout` に取り込むため、`health` モードの結果行にも `alert`・`reason` が入ります。ログ名で絞り込まないと、同じ判定を 2 回数えるうえ、`entries:write` が受理されなかった実行も標準出力の行で正常とみなしてしまいます。
- アラートの定義: 健全性の警告（`alert=true`）、Job の実行の失敗、`health` と `run` の成功した実行の不在（沈黙）の 3 種類を [`infra/gcp` のモジュール](../../../infra/gcp/modules/mypage-metadata-cleanup-alerts/README.md) で定義し、各環境の主要メール通知先へ通知します。沈黙は Cloud Run Job の組み込み指標（`result = succeeded` の実行数）の不在で検知します。`health` はシグナルが受理されなかった場合に終了コード 1 で終わるため、成功した実行はシグナルの受理を含みます。アラートは最初の `run` が成功した後に有効にします（手順は [GCP Terraform の README](../../../infra/gcp/README.md#mypage-メタデータ削除のアラート)）。

### 実行時間とスケジュールの設計

- タイムアウト予算
  - `Run`: 削除処理本体に 10 分の制限時間を適用します（29 日判定・リビジョン保護・残件検査を含む）。ジョブ終了後の監視状態保存には独立した 2 秒、健全性読み取り・シグナル書き込み・期限違反 ACK にも各 2 秒の制限を設けます。
  - Cloud Run Job 側には「10 分 + 後処理の余裕」を持たせたタイムアウト（720 秒）を設定し、終了コード 1 を実行の失敗として扱います（キャンセル時も失敗シグナルの記録を試みます）。
  - `CheckHealth`: アカウントの走査や削除を行わず、単独で呼び出せます。
- 起動間隔
  - 削除処理（`Run`）は、成功した走査の開始間隔が 23 時間未満になる頻度で実行します（宣言では 12 時間ごと）。
  - 独立監視（`CheckHealth`）は削除ジョブとは別に起動し、削除ジョブ自体の起動漏れや停止を検知します（宣言では 6 時間ごと。削除ジョブの終了時だけ確認する構成では、次回起動しない障害を検知できません）。
  - 独立監視自体の未起動や出力先障害は、`health` の成功した実行の不在と Job の実行の失敗のアラートで検知します（上記のアラートの定義）。
- シグナル出力先の要件
  - 実行コマンドは Cloud Logging の出力先（上記）を使います。
  - `JSONMetadataCleanupHealthRecorder` は、書き込み中の期限設定（`SetWriteDeadline`）やキャンセルが実際に機能する専用パイプやソケットを必要とします。通常ファイル・標準出力・無期限の `io.Writer` は安全のため拒否します。
  - 配送経路・通知先は承認済み一覧から選び、サンプル値を実環境へ流用しないでください。

### 実行基盤の宣言（`infra/mypage-platform`）

[`infra/mypage-platform/modules/runtime/main.tf`](../../../infra/mypage-platform/modules/runtime/main.tf) が、runtime settings を宣言した環境（DEV・本番とも同じ宣言）で次の資源を宣言し、Plan 契約（[`runtime_contract.py`](../../../infra/mypage-platform/scripts/runtime_contract.py)）が名前・権限・引数・起動設定を完全一致で検査します。

| 資源 | 宣言の内容 |
| --- | --- |
| 実行 SA `mypage-metadata-cleanup` | 2 つの Job の実行 ID。maintenance Job の SA とは別にし、maintenance SA に `web-accounts` の書き込みを持たせません |
| カスタムロール `mypageMetadataCleanup` | `datastore.databases.get`・`datastore.entities.{create,get,list,update}`・`logging.logEntries.create`（`delete` は含めません）。実行 SA にプロジェクト単位で付与します（Firestore IAM はコレクション単位に絞れないため、触る文書はコードとテストで固定します） |
| カスタムロール `mypageLinkRemoval` | `datastore.entities.delete`・`firebaseauth.users.delete` だけです。この実行 SA と API の実行 SA（`mypage-api`）の 2 つに付与し、マイページの連携（`web-accounts` と後始末の印、同じ ID の Firebase の利用者）を消すためだけに使います |
| Cloud Run Job `mypage-metadata-cleanup` | `/app/mypage-metadata-cleanup -mode=run`、timeout 720 秒、`max_retries=0` |
| Cloud Run Job `mypage-metadata-health` | `/app/mypage-metadata-cleanup -mode=health`、timeout 60 秒、`max_retries=0` |
| 起動用 SA `mypage-metadata-scheduler` とカスタムロール `mypageMetadataCleanupInvoker` | `run.jobs.run` だけを 2 つの Job それぞれに付与します（引数を上書きする `runWithOverrides` は付与しません） |
| Cloud Scheduler `mypage-metadata-cleanup` / `mypage-metadata-health` | Cloud Run Admin API v2 の `jobs/<Job>:run` を起動用 SA の OAuth アクセストークンで呼びます（本文は `{}`）。`retry_count=0`、`attempt_deadline=30s`、時刻は UTC で、削除は毎日 03:17・15:17、監視は 02:47・08:47・14:47・20:47 です。監視は各削除の 30 分前に置き、削除を 1 回だけ逃した場合も、最後に成功した走査の開始から 23 時間が過ぎた後、次の削除より前に必ず 1 回実行されるようにしています（削除の実行中とは重なりません）。region は各環境の Cloud Run と同じ（DEV `asia-southeast2`、本番 `asia-northeast2`。どちらも Cloud Scheduler の対応 region です） |
| Operator deployer の権限 | 2 つの Job への `mypageMaintenanceImageRelease`（`run.jobs.get` / `run.jobs.update`）と、実行 SA への `roles/iam.serviceAccountUser` |

- Job のイメージ: Terraform は作成時だけ `runtime_settings.image_digest`（API の bootstrap image）を使い、以降は `lifecycle.ignore_changes` で変更しません。API image にはこのコマンドが無いため、作成直後の Job は起動に失敗します。`Deploy Maintenance Operator` が maintenance Job と同じ Operator digest へ 3 つの Job をそろえて初めて実行できます（[Maintenance Operator の配備](backend-ci.md#maintenance-operatorの配備)）。
- 作成から最初の Operator 配備までの間に Scheduler の時刻が来ると、その回の実行は起動失敗として記録されます。Firestore には触れず、次回の起動で回復します。Scheduler は一時停止の状態では作らず（停止・再開を Terraform の外で行うと State と食い違うため）、作成後すぐに Operator を配備する手順で失敗の回数を抑えます。

#### 初回の配備手順（オーナー作業）

各環境で次の順に進めます（本番は `main` から同じ手順です）。Plan 契約はこの資源の作成と既存資源の no-op だけを受け入れ、State 外に同名の資源がある場合は所有権の検査で停止します。`Deploy Maintenance Operator` は 3 つの Job がそろうまで `operator-job-missing` で停止するため、宣言を含むソースが対象 ref（DEV は `dev`、本番は `main`）に入ってから手順 4 の Apply までの間は、maintenance Job の Operator 配備もできません。

1. 作成用の一時権限を MyPage Apply SA（`mypage-foundation-apply`）へ付与します。期限付き（例: 2 時間で失効する IAM 条件）のプロジェクト単位のカスタムロールとし、`iam.serviceAccounts.create`・`iam.roles.create`・`resourcemanager.projects.setIamPolicy`・`run.jobs.create`・`run.jobs.setIamPolicy`・`iam.serviceAccounts.setIamPolicy`・`iam.serviceAccounts.actAs`（Job を実行 SA で、Scheduler を起動用 SA で作るため）・`cloudscheduler.jobs.create`・`cloudscheduler.jobs.enable` を含めます。固定している google provider は、`paused = false` でも Scheduler を作成した直後に `resume` を呼ぶため、`cloudscheduler.jobs.enable` がないと初回の Apply が 403 で止まります。`enable` は作成時だけに使う権限なので、手順 2 の恒久的な権限には含めません。
2. 恒久的な読み取り権限として、`cloudscheduler.jobs.get` だけを既存の読み取り用カスタムロール `mypageRuntimeRead` に追加し、ロールの権限一覧を読み戻して確認します（Terraform の refresh と、作成前の所有権検査が Scheduler を読むため）。このロールは Plan SA（`mypage-foundation-plan`）・Apply SA（`mypage-foundation-apply`）・PR Plan SA（`mypage-foundation-pr-plan`）にプロジェクト単位で付与されているため、バインディングは変えません（`run.jobs.*` を追加したときと同じ方法です。[Development Foundation](../../../infra/mypage-platform/docs/development-foundation.md)）。本番は、本番プロジェクトに同じ形で作った読み取りロール（`mypageRuntimeRead`。[本番の手順 2・5](../../../infra/mypage-platform/README.md)）に同じ権限を追加します。本番のロール名とバインディングはリポジトリに記録がないため、追加の前に実 IAM で確認します。Plan SA は読み取り専用のままとし、`cloudscheduler.jobs.enable` などの変更権限は付与しません。
3. Cloud Scheduler のサービスエージェント（`service-<プロジェクト番号>@gcp-sa-cloudscheduler.iam.gserviceaccount.com`）が `roles/cloudscheduler.serviceAgent` を持つことを確認します（起動用 SA のトークン発行に必要です）。
4. `Terraform` を `component=mypage`・`operation=plan` で実行し、Job Summary の作成件数が 14（[連携を消す権限](#連携を消す権限の追加オーナー作業)もまだなければ、同時に作るため 17）、既存資源が no-op であることを確認してから `operation=apply` を実行します。
5. 直後に `Deploy Maintenance Operator`（`mode=build-and-deploy`、または maintenance Job が使っている digest を指定した `mode=deploy-existing`。どちらも `/app/mypage-metadata-cleanup` を含むソースから作ったイメージであること）を実行し、受領記録で 3 つの Job が `confirmed` か `unchanged` であることを確認します。
6. 手順 1 の一時権限を解除し、Apply SA のバインディングとロールが残っていないことを読み戻します。
7. 次の Scheduler の時刻の後に、2 つの Job の実行が成功し、`mypage-metadata-cleanup-health` のログに `alert=false` の `healthy` が記録されることを確認します（初回の `run` が成功するまで、`health` は `never_succeeded` を報告します）。

#### 連携を消す権限の追加（オーナー作業）

`mypageLinkRemoval` のロール 1 つと付与 2 つは、連携を消す処理を含む API と Operator イメージを配備する前に Apply します。順番が逆になると、連携を消す処理だけが権限不足で失敗します（API の連携の解除は Firebase の利用者が残り、消去を有効にした Job は失敗として警告します。作業履歴やほかの人の連携には影響しません）。

1. 作成用の一時権限として、`iam.roles.create` と `resourcemanager.projects.setIamPolicy` を MyPage Apply SA（`mypage-foundation-apply`）へ期限付きで付与します。
2. `Terraform` を `component=mypage`・`operation=plan` で実行し、作成が 3 件（ロール 1・付与 2）、ほかの資源が no-op であることを確かめてから、`operation=apply` を実行します。
3. 手順 1 の一時権限を外し、残っていないことを読み戻します。

#### 使われなくなった連携の消去の有効化と停止（オーナー作業）

[使われなくなった連携の消去](../README.md#使われなくなった連携の消去)は、Firestore の文書 `mypage-maintenance/link-cleanup` に `useRecordedSince`（Timestamp）があるときだけ動きます。Operator イメージを配備しても、この文書を書くまでは動きません。公開メタデータの消去は、この文書に関係なく動きます。

**有効にしてよい条件**（すべて満たすこと）

- 連携を消す権限を Apply 済みで、消去の説明を含むプライバシーポリシーを公開済みである。
- `mypage-api` のトラフィックが 100%、使った時刻（`lastUsedAt`）を記録し、後始末の印（`web-account-unlinks`）を確かめてからログインを確定するリビジョンに向いている。
- 古いリビジョンの処理が終わっている（切り替えから 1 分以上たっている）。

**有効にする**: 条件を確かめた後の現在時刻を `useRecordedSince` に書きます。Job は、この値と、Firestore がこの文書に付けた更新時刻の遅いほうから全員を数え始めます。古い値を書いても、使われていない連携が書いた直後に消えることはなく、その最初の消去は 28 日と 18 時間より後です。未来の値を書くと、使われていない連携の消去は、その時刻から 28 日と 18 時間より後まで始まりません。解除した人の後始末は、この値を待たず、解除から 65 分たっていれば最初の Job から進みます。形の違う値を書くと、Job は消去をせずに失敗として警告します。

**連携の解除（`POST /api/auth/unlink`）を配備したら、放置せず有効にする**: 解除した人の後始末（Firebase の利用者の消し直しと、印の片付け）も、この Job が行うためです。解除を含む API と画面、Operator イメージを配備し、上の条件を確かめたら、続けてこの文書を書きます。後始末だけを先に動かすことはできません。印を確かめない版が動いている間に後始末が動くと、ログインし直した直後の人の Firebase の利用者を消すことがあるためです。

**API を、使った時刻を記録しない版や、印を確かめない版へ戻すとき**: 必ず消去を先に止めます。

1. 文書 `mypage-maintenance/link-cleanup` を消す。実行中の Job も、次の人から消さなくなります。
2. 実行中の `mypage-metadata-cleanup` が終わるのを待つ（最長 12 分）。
3. API を戻す。

印を確かめない版が動いている間に消去が動くと、ログインし直した直後の人の Firebase の利用者を消すことがあり、使った時刻を記録しない版が動いている間は、使っている人を未使用と誤るためです。

**もう一度有効にする**: 上の条件を確かめ直し、文書を作り直して `useRecordedSince` に新しい現在時刻を書きます。記録が抜けていた期間があるため、全員をその時刻から数え直します。文書を消さずに同じ値を書き直しても、更新時刻は変わらず、数え直しになりません。止めていた間に期限を過ぎた人が消えるのは、その分だけ遅くなります。

止めている間は、連携を消した後の後始末も止まります。作り直された Firebase の利用者は残りますが、連携の文書がないため、マイページの個人の API は使えません。

---

## 監視状態とシグナルの仕様

### 保存データ（サーバー専用単一文書）

既存のセキュリティルールで既定拒否となる `mypage-maintenance/metadata-cleanup` に、単一文書として次の情報をトランザクションで保存します（新しいクエリインデックスは不要です）。

- 最新の匿名観測結果
- 最後に成功した走査の開始時刻（`lastSuccessfulCoverage`）
- 出力先に未受理の保持期限違反の開始時刻（`pendingRetentionStartedAt`）

※ユーザー ID・メタデータ・認証情報・生エラー・実行別の履歴一覧は保存しません。コンストラクターでは削除処理と監視が同一プロジェクトであることを確認します。

### 時刻比較と状態保護のルール

- 走査開始時刻基準: 完了時刻ではなく走査の開始時刻を使います（比較前に Firestore のマイクロ秒精度へ正規化します）。
- 古い実行の上書き防止: 遅延して到着した古い走査結果や再送結果で、より新しい失敗を上書きしません。開始時刻が同じ場合は失敗を優先します。
- 破損状態の保護: 監視状態が不正または破損している場合は正常値へ初期化せずエラーとし、運用調査を求めます。
- 未受理違反の保持と ACK
  - 後続の正常実行で最新観測が置き換わっても、出力先に受理されていない保持期限違反は保留（`pendingRetentionStartedAt`）に残します。
  - 出力先が受理した後にだけ、想定した走査開始時刻が一致する場合に限りトランザクションで ACK します（並行して記録された新しい違反は消しません）。
  - シグナル出力や ACK が失敗した場合は再通知可能なまま残し、監視ストアが利用可能なら監視失敗も記録します。

### 健全性シグナルの出力形式

出力には `checkedAt`、`alert`、および許可リスト内の `reason` のみを含みます。

- 回復シグナル: `healthy`
- 警告シグナル: `never_succeeded` / `run_failed` / `stale_heartbeat` / `retention_deadline` / `invalid_clock` / `incomplete_observation` / `monitoring_failed`

※ACK はあくまで「出力先での受理」を意味し、実際の通知配送や担当者による確認までは保証しません。受理済みの異常記録は出力先で保持し、後の正常回復で消去しない運用とします。元のエラーは内部で `unwrap` 可能な形で返しつつ、公開ログには出力しません。

### 失敗が続くときの確認

形式の違う文書（[対象の条件](../README.md#未利用アカウントのメタデータ削除と監視)）は自動で変更しないため、オーナーが対処するまで `run` は毎回失敗します。

- 警告の理由: 過去に成功した走査があり、監視の記録と通知が正常で、ほかに未受理の違反がない場合、取得から 30 日未満なら `run` も `health` も `run_failed` です。30 日以上なら、`run` は実行のたびに `retention_deadline` を 1 回送り、受理されると ACK します。その後の `health` は、次の `run` まで `run_failed` を送ります。届かなかった違反は、次の `health` か `run` が送り直します。成功した走査が一度もなければ `health` は `never_succeeded`、監視の記録や通知に失敗した後は `monitoring_failed` になることがあります。シグナルの送信は、理由によらず 1 回の実行につき 1 回です。
- 新しい失敗の見落とし防止: 警告が続いている間も、`run` の標準出力の JSON で、実行ごとの `stage`・`scanned`・`cleared`・`failed`・`retentionViolations` を確かめます。あわせて、取得から 29 日以上で残っている形式の違う文書の件数を Firestore で数え、`failed` と比べます。
  - `failed` のほうが多い、または `stage` が `backlog` 以外なら、別の失敗が起きている可能性があります。走査の後に文書へ対処した場合や、数えた時点・範囲が違う場合にも件数はずれるので、次の `run` の後に数え直して確かめます。
  - 前回と同じ `failed` でも、形式の違う文書が減っていれば、別の文書の削除が失敗している可能性があります。前回の件数とだけ比べず、毎回残っている件数と比べます。
- 連携の消去の失敗の見分け方: 上の `scanned`・`failed` などは公開メタデータだけの件数で、連携の消去の結果は `links` にあります。公開メタデータの失敗が続いている間も、毎回 `links` を確かめます。`links` がなければ[消去が有効になっていない](#使われなくなった連携の消去の有効化と停止オーナー作業)、`links.failed` が 1 以上なら一部の人の失敗、`links.incomplete` が `true` なら消去の処理が途中で止まっています。有効にしたはずなのに `links` がないときと、`links.incomplete` が `true` のときは、文書 `mypage-maintenance/link-cleanup` の `useRecordedSince` の有無と型から確かめます。
- 走査の上限: 1 回の走査は古い順に最大 1 万件（100 件 × 100 ページ）です。超えると `stage` は `budget`、`scanned` は 10000 になり、残りはその回では処理しません。`budget` で `scanned` が 10000 未満なら、連携の消去と合わせた 10 分の制限時間を超えています。削除できた分は次の回の対象から外れるので、続きへ進みます。形式の違う文書など、削除できない文書が先頭に 1 万件以上残ると、後ろの対象へ進めません。その場合は、取得日時の古いものから対処して、次の `run` で `scanned` と `stage` を確かめます。
- 前の版へ戻すとき: 削除できずに残った文書を違反に数えない版のイメージは、`retentionViolations` が `cleared` より多い記録を不正な状態として拒否します。`run` の最新の結果がそうなっている間は戻さず、文書に対処して、`retentionViolations` が `cleared` 以下の実行を 1 回記録してから戻します。

---

## 合成検証と未確認事項

- ローカル検証: モック・ローカルパイプ・Firestore Emulator（[run-firestore-integration-tests.sh](../../../.github/scripts/run-firestore-integration-tests.sh)）を用いて、23 時間境界・再実行・キャンセル・出力先障害・破損状態の拒否・並行トランザクション・端数時刻の再送保護などを検証しています。
- 実環境で残っている確認事項: 宣言した Job・Scheduler の実環境での動作（上記の配備手順の手順 7）、通知出力先と配送到達、ストア・ログ・バックアップの一覧と保持設定（この文書やソースだけでは実環境への配備・有効化は行われません）。
