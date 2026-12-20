# MyPage Platform Terraform

MyPage の Cloud Run API 基盤・実行権限を管理するための Terraform ルートです。既存の GCP 資源取り込み専用ルート（`infra/gcp`）とは別の State で管理します。

> [!NOTE]
> - 最新の適用・配備・試験状況は [統合 PR #1236](https://github.com/kani3camp/youtube-study-space/pull/1236) を参照してください。
> - Development 環境は全構成（API・maintenance Job・公開 Invoker まで）を専用 State で管理しています。以下の構築記録は当時の観測であり、過去の未配備記述から現在状態を判断しないでください（公開前条件は [公開条件](../../docs/mypage/release/README.md) で確認します）。

- アーキテクチャ / API 設計: [Notion 07｜技術アーキテクチャ](https://app.notion.com/p/3ef357a8d0ce81b5892ac1dc2c99e587) / [Notion 08｜API・デプロイ設計](https://app.notion.com/p/3ef357a8d0ce81cbbce9c2ae948ebfb3)
- 関連資料: [GCP Terraform](../gcp/README.md) / [Issue #1191](https://github.com/kani3camp/youtube-study-space/issues/1191) / [Go サーバー入口](../../system/cmd/mypage-server/main.go) / [OAuth TTL 専用ルート](../mypage-oauth-ttl/README.md) / [実構築記録](docs/development-foundation.md)

---

## State を分離する理由と環境構成

既存の `infra/gcp/environments/{dev,prod}` は Dev 31 件・Prod 30 件の基準資源を `import-only / no-op` 保護のもとで管理しているため、新規リソース追加のために既存の IAM や apply 保護を緩めません。MyPage 用の新規リソースは State キーと実行用本人情報を分離して管理します（OAuth TTL 用の小さな専用 State も既存の plan 仕様のまま維持して統合・移管せず、既存資源との二重管理を見つけた場合は停止します）。

| ルート | ターゲット（Project / Region） | 独立 State キー（本番は未構築） |
| --- | --- | --- |
| `environments/dev` | `test-youtube-study-space` / `asia-southeast2` | `youtube-study-space/mypage-platform/dev/terraform.tfstate` |
| `environments/prod` | `youtube-study-space` / `asia-northeast2` | `youtube-study-space/mypage-platform/prod/terraform.tfstate` |

ツールは Terraform CLI `1.16.4`、Google provider `8.5.0`、S3 native lock と既存 multi-platform provider lock を使用します。Development 専用の AWS backend Plan/Apply role、GCP WIF/構築 SA、GitHub Environment を接続して Plan/Apply と State readback を確認済みです（[Development Foundation 構築](docs/development-foundation.md)を参照し、既存 `infra/gcp` 用 State role は流用しません。非公開 `backend.hcl` と認証情報はコミットしないでください）。

---

## 通常運用と宣言範囲（段階の選択はありません）

通常運用では `Terraform`（`terraform.yml`）の `environment` / `operation=plan|apply` / `component=all|mypage` を使用します。DEV と本番は同じ module を同じ構成で宣言し、段階を選ぶ変数やファイルはありません（旧 `stage` 変数と `desired-stage.txt` は撤去済みで、既存 State のアドレスは `moved` ブロックで no-op のまま移しています）。MyPage は信頼設定が固定する ref（DEV は `dev`、本番は `main`）からだけ実行でき、それ以外の ref から `component=all` を選ぶと Core だけを実行します。

- オーナーの同一リポジトリ PR で MyPage ルートが変更されると DEV を対象に `-lock=false` で PR Plan を実行します。手動 Plan と同じ `mypage-foundation-authenticated.yml` の `foundation_plan` と `mypage-dev-plan` 環境（`mypage-foundation-plan` SA・`mypage-foundation` pool・Plan 用 AWS role）を共用し、Apply は手動 dispatch のみに限定します（DEV trust は 2026-10-31 更新済み、plan contract の判定のみ表示して commitment は残しません）。
- DEV の MyPage Plan / Apply を AI 用アカウント `chee-su`（委任先）にも許す入口は、DEV 専用の `Terraform DEV`（`terraform-dev.yml`、`dev` からの初回の `workflow_dispatch` だけ）です。起動できるのは [`foundation_contract.py`](scripts/foundation_contract.py) の `DEV_ACTORS`（オーナーと委任先）で、`terraform.yml`（手動 Plan / Apply・PR Plan・本番）と image build（`Deploy MyPage API` / `Deploy Maintenance Operator`）はオーナーだけのままです。委任の trust は、GCP WIF では `provider-condition delegated` の出力の最後の節（`terraform-dev.yml@refs/heads/dev` の Plan / Apply の 2 つの `sub` だけ、`run_attempt == "1"`）、AWS の Plan / Apply role では `trust-policy <AWS アカウント ID> plan|apply delegated` の出力の最後の文（同じ `sub` の完全一致と `DEV_ACTORS` の `actor_id`）です。`owner-only` の出力は #1873 以前のオーナーだけの値と同じです。オーナーの既存の節と Apply role の既存の文は変えません。委任の Plan role だけは、IAM の trust policy の既定の上限（空白を除いて 2048 文字）に収めるため、オーナーの手動 Plan と PR Plan の 2 つの文を、許す範囲を変えずに 1 つのオーナー限定の文（`actor_id` はオーナーだけ、`StringLike` の `sub` に手動 Plan の完全一致の値と PR のパターン）にまとめます。`trust-policy` は上限を超える出力を出さずに止まります。AWS STS は `run_attempt` を判別しないため、初回実行に限ることと起動者 = actor は、資格情報の取得前の検査（`foundation_contract.context`）と GCP WIF が担います。DEV で削除を含む Apply は、起動したアカウントにかかわらず `mypage-dev-delete-approval` でオーナーが承認する必要があり、ワークフローは承認記録の承認者がオーナー（不変の ID と login）であることも確かめます（委任先のない本番は、従来どおり Environment の required reviewers の承認で進みます）。
- `terraform-dev.yml` の有効化は、Core と MyPage のコードが `dev` に入った後に [workflow 設計 4.6](../../docs/development/ci-cd-workflows.md) の順で行います。ただし DEV の Environment `mypage-dev-plan` / `mypage-dev-apply` には `MYPAGE_PLAN_HMAC_KEY` などの Secret があり、現在は branch 制限なしです（[Development Foundation 構築](docs/development-foundation.md)）。Actions のポリシー（workflow 設計 3.6）はワークフローのパスごとに起動者とイベントを絞り、ref は固定しないため、委任先を登録すると、委任先が自分のブランチで書き換えた `terraform-dev.yml` と reusable からもこの Environment を使えます。その ref ではクラウドの trust が拒否しても、Environment の Secret は読めます。委任先が `dev` 以外の ref からそれらの Secret に届かないことをオーナーが確認するまでは、有効化（Actions のポリシーへの委任先の登録と、下の trust の更新）をしません。
- MyPage の GCP WIF（`mypage-foundation` / `github-actions`）と AWS State role（Plan / Apply）の trust の候補は、[`foundation_trust.py`](scripts/foundation_trust.py) で作ります。委任の扱い（`keep` / `initial` / `owner-only` / `delegated`）の明示が必須です。どのモードもクラウドへ書き込まず、候補は検査がすべて成功したときだけ標準出力に 1 回出ます。失敗したときは標準出力に何も出さず、検査の名前を標準エラーに出して終了コード 1 で止まります。
  - `keep`（オーナー経路の復旧・image build の caller の更新）: スクリプト自身が `gcloud ... providers describe --format=json` / `aws iam get-role --output json` で現在の値を読み、委任の有無を保ちます。候補を作るのは、終了コード 0 で出力の全体が JSON として読め、名前（GCP は `state` が `ACTIVE` の対象の provider、AWS は対象のアカウントの role の ARN）が一致し、値が空でないときだけです。取得の失敗（途中まで出力してからの失敗を含む）・空・空白・不正な出力・未作成では止まります。どれも「未作成」と区別できず、オーナーだけの値を出すと有効な委任を外してしまうためです。予定した値（`owner-only` / `delegated`）と一致しない読み取り値は、委任の痕跡（`terraform-dev.yml` や委任先の ID・login）がなければオーナーだけの値にし、痕跡があれば止まります（`owner-only` か `delegated` を明示します）。[workflow 設計 4.5](../../docs/development/ci-cd-workflows.md) のように呼び出し元が先に condition を読んで判定にも使う場合は、`provider-condition keep --expect-current-stdin` で読んだ値を標準入力に渡します。スクリプトは自分の取得値と 1 文字も違わないときだけ候補を出し、違えば `trust-read-changed` で止まります（2 回の取得の間に変わった値を混ぜて、委任を加えたり外したりしないためです）。この指定は `provider-condition keep` だけに使えます。
  - `initial`（初期構築）: 未作成の資源にだけ使います。取得が不存在（GCP は `NOT_FOUND`、AWS は `NoSuchEntity`）を返し、権限エラーではなく、標準出力に何も出ておらず（途中まで値を返してからの失敗は不存在とみなしません）、さらに別の一覧でも不存在を確かめたときだけ、オーナーだけの値を出します。一覧は、GCP では削除済みを含む provider の一覧（pool も未作成なら pool の一覧）、AWS では `sts get-caller-identity` で対象のアカウントを確かめたうえでの role の全件の一覧（続きの印が残る一覧は不完全として止まる）です。資源がある・一覧を取得できない場合は止まります。
  - `owner-only`（停止）と `delegated`（[workflow 設計 4.6](../../docs/development/ci-cd-workflows.md) の有効化だけ。Secret 配布の保護を確かめた後）は、現在の値を読まず、認証なしで明示した値を出します。委任を加えるのは `delegated` だけで、`keep` と `initial` は委任を新しく加えません。
  - 本番は委任がないため `delegated` は止まり、ほかのモードはオーナーだけの値を出します。[`foundation_contract.py`](scripts/foundation_contract.py) の `provider-condition` / `trust-policy` は現在の値を読まない出力専用で、`owner-only` / `delegated`（本番は省略可）だけを出し、`keep` / `initial` は標準入力も読まずに止まります。

  ```bash
  # リポジトリルートで、認証済みの管理端末で実行（読み取りだけ。反映はしない）。keep: 現在の値の委任の有無を保つ
  MYPAGE_TARGET=development python3 infra/mypage-platform/scripts/foundation_trust.py provider-condition keep
  MYPAGE_TARGET=development python3 infra/mypage-platform/scripts/foundation_trust.py trust-policy <AWS アカウント ID> plan keep
  MYPAGE_TARGET=development python3 infra/mypage-platform/scripts/foundation_trust.py trust-policy <AWS アカウント ID> apply keep
  ```

  ```bash
  # 初期構築（未作成の資源だけ）。不存在を別の一覧でも確かめたときだけ、オーナーだけの値を出す
  MYPAGE_TARGET=development python3 infra/mypage-platform/scripts/foundation_trust.py provider-condition initial
  MYPAGE_TARGET=development python3 infra/mypage-platform/scripts/foundation_trust.py trust-policy <AWS アカウント ID> plan initial
  MYPAGE_TARGET=development python3 infra/mypage-platform/scripts/foundation_trust.py trust-policy <AWS アカウント ID> apply initial
  ```

  候補をファイルに保存して反映に使うときは、`python3 ... > 候補.tmp && mv 候補.tmp 候補` のように成功したときだけ保存し、失敗で空になったファイルを反映に使わないようにします。

- 有効化では、MyPage の AWS role 2 件を `MYPAGE_TARGET=development python3 infra/mypage-platform/scripts/foundation_trust.py trust-policy <AWS アカウント ID> plan|apply delegated` の出力で置き換えます。`aws iam get-role` の現在の trust との差分が、Apply role では最後に `terraform-dev.yml` の文が 1 つ加わるだけ、Plan role ではそれに加えてオーナーの 2 つの文が上のとおり 1 つにまとまるだけ（`actor_id` はオーナーのまま、`sub` は手動 Plan の値と PR のパターンの 2 つだけ）であることを確かめてから反映し、読み戻しが出力と一致することを確認します（GCP WIF は 4.5 のスクリプトで Core と同時に更新します）。戻すときは `owner-only` の出力（#1873 以前のオーナーの文だけ）に戻し、読み戻しが出力と一致することを確認します。
- 手動実行の MyPage Plan（Apply 内の Plan 権限ジョブを含む）は Plan 契約・所有権・State バージョンの検証に成功すると、Job Summary に宣言範囲（Runtime / Public invoker）、操作別件数と `Resource type / Actions / Count` 表を表示します。削除を含む場合は受入済み Terraform アドレスと削除件数も、番号固定の Secret 版を差し替える場合は環境変数名と版番号の前後も出しますが、クラウド側の名前・ID・Secret の値・その他の設定値・outputs・commitment は非公開です（なお `drift` は観測件数であり適用予定の変更件数ではありません。PR Plan は従来の件数表示を維持します）。

### 非公開入力の置き場所

この README の `MYPAGE_PLAN_HMAC_KEY`（Plan 照合鍵）と `MYPAGE_RUNTIME_SETTINGS_JSON`（実行設定）は非公開入力の名前です。置き場所は対象（DEV / 本番）ごとに [`terraform_private_inputs.py`](../../.github/scripts/terraform_private_inputs.py) で固定し、`secret-manager` の対象は Secret Manager の `terraform-mypage-plan-hmac-key` / `terraform-mypage-runtime-settings` の固定版を、Terraform の caller だけが読みます（image build の identity は読めません）。移行中の `github-environment` の対象は、従来どおり GitHub Environment の同名の Secret をオーナーの `terraform.yml` だけが使います。以下の手順で「Environment に設定する」とある箇所は、`secret-manager` の対象では「Secret に新しい版を追加し、`terraform_private_inputs.py` の版番号を更新する PR を出す」と読み替えます。手順・読取主体・初回構築の「意図的な未設定」（版を `None`）は [Terraform の非公開入力](../gcp/docs/terraform-private-inputs.md) が正本です。

### 宣言範囲を決めるのは Terraform 外の事実だけ

Terraform が作れない前提（番号固定の Secret 値、環境別 Registry の image、オーナーが付与する公開 Invoker）がある資源だけは、その前提が実在するときに宣言します。CI はこれを Plan のたびに読み取り専用で判定し、Terraform 変数 `runtime_settings` / `public_invoker` として渡します（利用者が選ぶ入力ではありません）。

| 宣言の条件 | Terraform が管理する範囲 | 判定と停止条件 |
| --- | --- | --- |
| 常に | 専用 SA、3 つの Secret の器と Accessor IAM、SA 自身の Custom Token 用 signer IAM、専用 Docker リポジトリ `mypage`（不変タグ、cleanup dry-run、`prevent_destroy`）の 9 資源 | Secret 値・`google_secret_manager_secret_version` は作らない |
| 実行設定（`MYPAGE_RUNTIME_SETTINGS_JSON`）がある | 上記 + `roles/datastore.user` メンバー、Cloud Run v2 API（`mypage-api`）、maintenance Job（`mypage-maintenance-operator`）と専用 runtime/invoker SA・Firestore カスタムロール・環境別 WIF・Job IAM・Operator deployer 用の Job IAM、公開メタデータ削除の 2 つの Job（`mypage-metadata-cleanup` / `mypage-metadata-health`）と専用の実行 SA・起動用 SA・カスタムロール 2 つ・Cloud Scheduler 2 つ・Job IAM・Operator deployer 用の Job IAM と `actAs`（14 資源。[メタデータ削除の実行基盤](../../docs/mypage/release/metadata-monitoring.md#実行基盤の宣言inframypage-platform)）。本番はさらに Backend / Operator / Hosting の配備者 SA・WIF pool/provider・権限（21 資源。DEV の同じ本人情報はオーナーのスクリプトが作成済みで State 外） | Plan 前に image の不変タグと 3 つの Secret 版が `ENABLED` であることを確認する。固定名の API が既に実在するのに設定が無い場合は `runtime-settings-required` で停止し、実行系を消す Plan は作らない |
| 固定名の API が実在する | 上記 + 当該 Cloud Run サービスのみへの `roles/run.invoker`（`allUsers`）を固定 ID の `import` で State へ取り込む | オーナーの付与が無い・条件付き・`allAuthenticatedUsers` を含む場合は `runtime-owner-public-invoker` で停止する。Terraform がこのメンバーを新規作成する経路は無い |

- 実行系を宣言済みの環境（DEV・本番）にメタデータ削除の 14 資源を加えるときは、作成用の一時権限が必要です。Apply の前後の手順は [メタデータ削除の初回の配備手順](../../docs/mypage/release/metadata-monitoring.md#初回の配備手順オーナー作業) に従います（Plan 契約は、この 14 資源の作成と既存資源の no-op だけを受け入れます）。
- Cloud Run は `mypage-api`・専用 SA / ADC で、`min_instance_count=0`、`max_instance_count=1`（DEV）/ `3`（PROD）、CPU 1 / RAM 512Mi、port `8080`、30 秒 timeout に設定します。
- イメージは Artifact Registry のダイジェスト（`@sha256:...`）で固定し、タグや `latest` で不用意に差し替えません。**初回作成後の API Service と Operator イメージを使う 3 つの Job（maintenance・メタデータ削除・メタデータ監視）のコンテナイメージは CI/CD が所有し、Terraform は `lifecycle.ignore_changes` で変更しません。** 初回作成時は Service も Job も `runtime_settings.image_digest`（API の bootstrap image）で作られ、以降 API は [Backend CI 手順](../../docs/mypage/release/backend-ci.md)、Job は `Deploy Maintenance Operator` がそれぞれ独立して更新し、同じ digest へ同期しません（通常リリースごとに Terraform Plan/Apply や digest 変更 PR は実行しません）。なお実費は起動回数・Secret Manager・ログ量・API 呼び出しなどで変わるため未計測で月額 1 ドル未満とは断定せず、[Cloud Run 料金](https://cloud.google.com/run/pricing)と [Secret Manager 料金](https://cloud.google.com/secret-manager/pricing)を参考に別途試算・レビューします。

### Secret と IAM の境界

1. Terraform は `mypage-oauth-client-id` / `mypage-oauth-client-secret` / `mypage-youtube-api-key` の器のみを管理し、値や `google_secret_manager_secret_version` は作成しません。Secret 値は非公開手順で投入した番号固定バージョンを環境変数へ参照させます（`latest` 禁止）。
2. サーバー環境変数には `GOOGLE_CLOUD_PROJECT` および `MYPAGE_ENVIRONMENT` / `REGION` / `PROJECT_NUMBER` / `WEB_APP_ID` / `PUBLIC_ORIGIN` / `SIGNER_EMAIL` を渡し、実 OAuth トークンや Firebase ID トークンは Terraform に流しません。同意版はソースの定数（[`policy.go`](../../system/core/mypage/policy.go)）で管理し、環境変数では渡しません。
3. Signer 権限は専用 SA 自身の `roles/iam.serviceAccountTokenCreator`、Secret Accessor は各 secret、Firestore は `roles/datastore.user` をプロジェクト単位で付与します。現状 Firestore IAM はコレクション単位に絞れないため他データにも権限が及びます（D01 削除運用と合わせて実審査し、より限定的なカスタムロールの採否を評価します。運用 SA の他権限もオーナー確認まで勝手に付けません）。
4. `INGRESS_TRAFFIC_ALL` は Hosting 転送用です。公開 Invoker はオーナーの付与を取り込むだけで、公開時もアプリ側の Auth / App Check / SAC / Origin 検証を維持し、直 URL・Host/callback・Cookie `__session` の実経路試験は別条件とします。また `MYPAGE_INFRASTRUCTURE_READY=true` は起動時の要求フラグであり、公開準備の完了証明ではありません。

※本ルートは Google APIs の所有権、Firebase Auth / App Check / Hosting site、DEV の配備者（Backend / Operator / Hosting）の SA・WIF、Cloud Run Service 上の配備者バインディング（両環境）、OAuth コンソールクライアント、Artifact Registry の既存資源、Firestore DB/インデックス、メタデータ削除以外の Cloud Scheduler、監視アラート・通知先・S04 リクエストログ除外（`infra/gcp` の管轄）、Privacy の実削除の実行は作成せず、既存 `google_project_service` と二重管理しません。

---

## 認証情報を使わないローカル検査

GitHub PR では必須 `CI Gate` 配下の `CI GCP Terraform` が MyPage 基盤の認証情報不要の検査も実行します（独立 `mypage-platform.yml` は廃止して 1 経路に集約しました）。ローカルでは以下を実行でき、安全な合成値・`mock_provider` を用いて `terraform fmt -check`・両ルートの `init -backend=false -lockfile=readonly`・`validate`・`terraform test` を行います（実 GCP Plan・予算・E2E の承認ではありません）。

```bash
bash infra/mypage-platform/scripts/check-local.sh
```

---

## 本番の初回構築（`main` から）

本番も DEV と同じ宣言を `main` から Plan/Apply します。コード変更や dev→main の往復を挟まず、オーナーが Terraform 外の前提をそろえて同じ `Terraform` ワークフローを再実行するだけで宣言範囲が広がります。各 Apply の前には必ず `operation=plan` の Job Summary（宣言範囲・作成件数・資源種別）を確認してください。

### 0. Terraform を動かす前にオーナーが用意するもの

1. Live inventory 確認: 本番プロジェクトの既存 SA・Cloud Run・Secret・Artifact Registry・Firestore・Hosting・Google APIs・IAM と他の Terraform State 所有者を読み取り専用で確認します（固定名の同名資源が State 外にあれば Plan の所有権検査が停止します。上書きのための import はしません）。
2. State と実行用本人情報: 専用 S3 キー（`youtube-study-space/mypage-platform/prod/terraform.tfstate`）、Plan/Apply 用 AWS role（`youtube-study-space-mypage-prod-plan` / `-apply`）、GCP WIF pool `mypage-foundation` / provider `github-actions` と `mypage-foundation-plan` / `mypage-foundation-apply` SA を [Development Foundation 構築](docs/development-foundation.md) と同じ形で本番に作ります。信頼条件は `MYPAGE_TARGET=production python3 infra/mypage-platform/scripts/foundation_contract.py provider-condition` と `... trust-policy <AWS アカウント ID> plan|apply` が出力する `main` 固定の値を使います（本番は PR Plan を受け付けません）。
3. GitHub Environments: `mypage-prod-plan` / `mypage-prod-apply`（対象ブランチ `main`、Apply は required reviewers 必須）と、削除を承認する場合だけ使う `mypage-prod-delete-approval`（reviewer 必須・管理者バイパス無効）を作り、`MYPAGE_STATE_BUCKET` / `MYPAGE_STATE_ACCOUNT` / `MYPAGE_BACKEND_ROLE_ARN` / `MYPAGE_BACKEND_ROLE_ID` / `MYPAGE_GCP_WIF_PROVIDER` / `MYPAGE_GCP_SERVICE_ACCOUNT` / `MYPAGE_PLAN_HMAC_KEY` を設定します。この時点では `MYPAGE_RUNTIME_SETTINGS_JSON` を**設定しません**。`mypage-prod-apply` は本番 image build（`Deploy MyPage API` / `Deploy Maintenance Operator`）でも使うため、`mypage-foundation-apply` SA に本番 Registry `mypage` への push 権限を与えます（Registry `mypage` は手順 1 の Apply で作られるため、リポジトリ単位の付与は手順 1 の後、手順 2-2 の前に行います）。
4. 配備用 GitHub Environments: `mypage-prod-backend` / `mypage-prod-operator` / `mypage-prod-hosting` を作ります（対象ブランチ `main` のみ・タグ不可、承認者なし・管理者バイパス無効。Secret は置きません。本番 image build は承認者必須の `mypage-prod-apply` で動くため、ビルドを伴う配備では承認が 1 回入ります）。変数は手順 4 で設定します。
5. 実行用本人情報の権限: 手順 3 の 2 回目の Apply は配備者の SA・WIF pool/provider・カスタムロール・IAM メンバーと、メタデータ削除の Job・Cloud Scheduler（作成直後の `resume` が使う `cloudscheduler.jobs.enable` を含む作成用の一時権限と、`cloudscheduler.jobs.get` の読み取りは [メタデータ削除の配備手順](../../docs/mypage/release/metadata-monitoring.md#初回の配備手順オーナー作業)）を作るため、`mypage-foundation-apply` にそれらの作成権限と、作成した SA・Registry `mypage`・runtime / maintenance SA・maintenance Job・プロジェクトの IAM ポリシー編集権限を DEV の構築時と同じ形で（作成用は一時的に）付与します。Plan SA には各資源と IAM ポリシーの読み取り権限を与えます。Cloud Run Service の IAM 変更権限は CI に付与しません。
6. Google APIs: MyPage Terraform は API を有効化しません。本番プロジェクトで `secretmanager.googleapis.com`（Secret の器の作成に必要）、`firebaseappcheck.googleapis.com`・`recaptchaenterprise.googleapis.com`（App Check）、`apikeys.googleapis.com`（YouTube API キーの発行・制限）を有効にします。DEV で有効なものと突き合わせ、ほかの API は既存の Core Terraform の所有範囲を変えないよう個別に追加しません。
7. Firebase / OAuth: 本番 Firebase Web アプリ（`project_number=906336399194`、`public_origin=https://moku.work`）、Auth / App Check、Hosting サイト、Google OAuth クライアント（コールバック URL）と YouTube API キーを用意します（Terraform 管理外）。OAuth の同意画面とクライアントは、本番プロジェクトとは別のプロジェクトに置けます（[OAuth クライアントを別のプロジェクトへ移す](#oauth-クライアントを別のプロジェクトへ移す)）。

> [!IMPORTANT]
> 本番の MyPage Environment を用意するまでは、本番の `Terraform` を `component=core` で実行してください。`component=all` は `main` から MyPage Plan も実行するため、未設定の間は MyPage Plan が失敗して Core Apply にも進みません。

### 1. 1 回目の Apply（基盤 9 資源）

`Terraform` を `environment=production` / `component=mypage` で `main` から `operation=plan` → `operation=apply` します。runtime settings が無いため、専用 SA・3 つの Secret の器・Accessor/signer IAM・Artifact Registry `mypage` の 9 資源だけを作成します。

### 2. Terraform 外の前提をそろえる

1. 3 つの Secret（`mypage-oauth-client-id` / `mypage-oauth-client-secret` / `mypage-youtube-api-key`）に値を非公開手順で追加し、各版番号を控えます（値は Terraform・GitHub・ログに置きません）。
2. `Deploy MyPage API` を `main` から `environment=production`・`mode=build-only` で実行し、本番 Artifact Registry `mypage/mypage-api` に API の不変タグ（40 桁のソース SHA）付き image を push して digest を控えます（Service がまだ無いため配備ジョブは起動しません）。
3. `mypage-prod-plan` と `mypage-prod-apply` の両方に `MYPAGE_RUNTIME_SETTINGS_JSON`（`image_digest`・`image_source_sha`・`project_number`・`web_app_id`・`public_origin`・3 つの Secret 版番号）を同じ内容で設定します（同意版は設定しません。旧 `privacy_version` / `terms_version` が残っていても読み込み時に除外され、それ以外の未知のキーは拒否されます）。`hosting_backend_host` は Service の作成後に決まるため、この時点では設定しません（手順 4）。

### 3. 2 回目の Apply（実行系）

同じ `Terraform` を再実行します。CI は image タグと Secret 版を読み取り確認したうえで、`roles/datastore.user`、Cloud Run API、maintenance Job とメタデータ削除・監視の 2 つの Job（初回は API image で作成。API image には Operator とメタデータ削除のバイナリが無いため、手順 5 の Operator 配備までは実行できません）、maintenance 用 SA・カスタムロール・WIF・Job IAM、メタデータ削除用の SA・カスタムロール・Cloud Scheduler・Job IAM、Backend / Operator / Hosting の配備者の SA・WIF pool/provider（`main` 固定の条件）・権限を作成します。API はまだ存在しなかったため、公開 Invoker は宣言しません。

### 4. ホスト名の固定・Service 上のバインディング・配備用変数と 3 回目の Apply

1. Hosting 転送ホストの固定: 作成された `mypage-api` の `uri` から `*.a.run.app` ホスト名を読み取り、オーナーが Service に環境変数 `MYPAGE_HOSTING_BACKEND_HOST=<ホスト名>` だけを追加します（image・他の環境変数・Secret 参照・権限は変えない新しいリビジョン）。既存の環境変数の順序を保ったまま**末尾に**追加してください。Plan の refresh 契約は既存の並びが変わらないことを要求するため、並び替えが起きると 3 回目の Plan が停止します。同じ値を `MYPAGE_RUNTIME_SETTINGS_JSON` の `hosting_backend_host` に（`mypage-prod-plan` / `mypage-prod-apply` の両方へ）追加します。次の Plan はこの 1 変数の追加だけを State の refresh として受け入れ、更新は計画しません（他の差分が混ざれば停止します）。Backend / Hosting の配備スクリプトは、この環境変数と Service の `uri` の一致を要求します。
2. オーナーが `mypage-api` サービスに次の 3 つ（いずれも条件なし）を `etag` 保護で追加します。CI に Service の IAM 変更権限を渡さないため、どれも Terraform では作りません。
   - `roles/run.invoker` / `allUsers`（1 メンバーのみ）
   - `projects/youtube-study-space/roles/mypageBackendRelease` / `serviceAccount:mypage-backend-deploy@youtube-study-space.iam.gserviceaccount.com`
   - `roles/run.viewer` / `serviceAccount:mypage-hosting-deploy@youtube-study-space.iam.gserviceaccount.com`
3. 配備用 Environment に変数を設定します（いずれも公開値で Secret ではありません。`MYPAGE_HOSTING_BACKEND_HOST` は手順 4-1 と同じ値）。
   - `mypage-prod-backend`: `MYPAGE_BACKEND_WIF_PROVIDER`（`projects/906336399194/locations/global/workloadIdentityPools/mypage-backend/providers/github-actions`）、`MYPAGE_HOSTING_BACKEND_HOST`
   - `mypage-prod-operator`: `MYPAGE_OPERATOR_WIF_PROVIDER`（`.../workloadIdentityPools/mypage-operator/providers/github-actions`）
   - `mypage-prod-hosting`: `MYPAGE_HOSTING_WIF_PROVIDER`（`.../workloadIdentityPools/mypage-hosting/providers/github-actions`）、`MYPAGE_HOSTING_BACKEND_HOST`、本番の `MYPAGE_HOSTING_PUBLIC_CONFIG_JSON`
4. 同じ `Terraform` を再実行して公開 Invoker を State へ取り込みます（import と手順 4-1 の refresh のみで、ほかの変更は 0 件）。API の作成後は、公開 Invoker の付与が無い Plan は停止します。

### 5. アプリケーションの初期化と配備

各配備は `main` から `environment=production` で実行し、Run の記録（`*-release-record` / `*-verified-record`）を残します。失敗した Run でも配備済みの場合があるため、記録と実資源を読み戻してから次へ進みます（[Backend CI の本番の配備](../../docs/mypage/release/backend-ci.md#本番の配備)）。

1. Operator: `Deploy Maintenance Operator` で 3 つの Job（maintenance・メタデータ削除・メタデータ監視）を専用 Operator image へ更新し、Job ごとに generation 前進と設定不変を読み戻します。
2. `config/mypage` 初期化: `Set Maintenance Mode`（`mypage-maintenance.yml`）を `environment=production`・`enabled=false` で実行します（[運用手順](../../docs/mypage/maintenance-mode.md)。GitHub Environment `mypage-maintenance-production` の作成が前提です）。
3. Frontend: `Deploy MyPage Frontend` で初回の Hosting 公開を行います。前提として、`mypage/src/public-policy-config.ts` の `POLICY_EFFECTIVE_DATE` が設定済みであること（本番の公開設定検査が必須とする）と、Hosting サイト `study-space` への `moku.work` の接続と TLS 証明書の発行が完了していること（公開後の確認は `https://moku.work` に対して行う）を確かめます。Backend の配備後確認は Hosting 経由の配信を前提とし、未公開のサイトでは書き込み前に停止するため、初回だけは Terraform が bootstrap image で作成した API に対して Frontend を先に公開します。
4. Backend: `main` が手順 2-2 と同じ SHA のままなら、`Deploy MyPage API` を `mode=deploy-existing` で、手順 2-2 の digest と source SHA を指定して実行します（同じ SHA の不変タグは作り直せないため `build-and-deploy` は `image-tag-already-exists` で停止します。Service は既にその image のため書き込みはせず、読み戻しと匿名 smoke だけを行います）。`main` が進んでいれば `mode=build-and-deploy` を使います。2 回目以降のリリースは Backend → Frontend の順です（Hosting `/api/**` 転送・OAuth コールバック・CSP / Cookie / Origin / rate limiting の実機確認と公開判断は [公開条件](../../docs/mypage/release/README.md) に従います）。

> [!CAUTION]
> 異常時はまず後続 apply や告知を停止してください。Cloud Run には `deletion_protection` と `prevent_destroy` があるため安易に `destroy` せず、Secret 値や TTL・既存資源の巻き戻しも行いません。リリース対（Frontend commit・Backend digest・同意版・検証証拠）と前世代互換を記録し、既知リビジョンへの forward-fix または明示ロールバックで対処します。

### Runtime の診断と既存イメージの出所

- `image_source_sha`（既定は空文字）は、不変タグを作成した 40 桁コミット SHA を指定する任意設定です（空なら実行元 SHA を要求）。配信イメージは CI/CD で独立更新されるため `system/` ツリーとの完全一致は求めませんが、Docker コンテキストは `system/` 全体であり、指定 SHA が現 HEAD の祖先かつ同じ不変タグが bootstrap digest を指すことを検証します（インフラ診断だけの変更でリビジョン更新を不要にするため、tag の作り替えや Cloud Run の更新・置換は拒否します）。
- Maintenance Operator のイメージは `Deploy Maintenance Operator` が所有し、API リリースとは同じ digest へ同期しません。Job を初めて作るときだけ `runtime_settings.image_digest` を使います（旧 `maintenance_operator_*` 3 キーは移行互換のため読み捨て、private tfvars や Plan へは渡しません）。

---

## 番号固定の Secret 版の差し替え

Cloud Run `mypage-api` は、3 つの Secret（`mypage-oauth-client-id` / `mypage-oauth-client-secret` / `mypage-youtube-api-key`）を、`MYPAGE_RUNTIME_SETTINGS_JSON` の版番号（`oauth_client_id_version` / `oauth_client_secret_version` / `youtube_api_key_version`）で固定して読みます（`latest` は使いません）。値を入れ替えるときは、Secret に新しい版を足し、版番号を書き換えて、通常の `Terraform` ワークフローで Plan → Apply します。OAuth クライアントの入れ替えや、別のプロジェクトへの移行もこの経路を使います。

### Plan 契約が受け入れる範囲

- 受け入れるのは、Service の in-place update のうち、3 つの Secret 参照の版番号だけが変わるものです。image・ほかの環境変数とその順序・Secret の名前・実行 SA・公開範囲・容量・トラフィックは、refresh 後の State と同じでなければなりません。差し替え先の版は `MYPAGE_RUNTIME_SETTINGS_JSON` と一致する必要があります（[`runtime_contract.py`](scripts/runtime_contract.py) の `secret_version_rotation`）。
- 版は上げても下げてもかまいません。同じ経路で元の版に戻せます。
- 版の差し替えは、Plan 全体で唯一の変更でなければなりません。ほかの資源の作成・更新・削除・置換・移動、対象の Service 自身の移動、公開 Invoker の取り込み、ほかのレビュー済みの遷移が同じ Plan にあると、削除を取り除く前の Plan 全体で判定して止めます（`runtime-secret-rotation-alone`）。root output の作成・更新・削除が混ざる場合も止めます（`runtime-secret-rotation-outputs`）。そのため、削除を承認する経路とも同時には使えません。
- コンソールや `gcloud` で Service の版を直接変えると、これまでどおり refresh の差分（drift）として止まります。版は Terraform の外で変えないでください。
- Plan の前に、指定した版が `ENABLED` であることを読み取りで確かめます（`runtime-secret-version-enabled`）。
- 手動 Plan の Job Summary には、`Pinned Secret version changes` の表に、変わる環境変数の名前と版番号の前後を出します。Secret の値と名前は出しません。
- Apply 用 SA には、`mypage-api` を更新する権限（`run.services.update`）と、実行 SA に対する `iam.serviceAccounts.actAs` が要ります。DEV の構築記録では、Apply 用 SA は `run.services.update` を常には持っていません（[Development Runtime](docs/development-runtime.md)）。足りないときは下の手順で期限付きで付与し、終わったら外します。

### OAuth クライアントを別のプロジェクトへ移す

マイページのログインに使う OAuth の同意画面とクライアントだけを、別の Google Cloud プロジェクト（以下「移行先」）に置く手順です。Cloud Run・Secret Manager・Firebase・Firestore・Artifact Registry・Terraform の State は、本番プロジェクトに残します。本番プロジェクトにある Bot 用の OAuth クライアントと、本番プロジェクトの API の設定には触れません。

リダイレクト URI は、コードで `MYPAGE_PUBLIC_ORIGIN` + `/api/auth/youtube/callback` に固定しています（[`youtube_provider.go`](../../system/core/mypage/youtube_provider.go)）。クライアント ID のプロジェクトを確かめるコードはなく、フロントエンドの公開設定（`MYPAGE_HOSTING_PUBLIC_CONFIG_JSON`）にもクライアント ID は含まれません。そのため、コードと公開設定は変えずに移せます。

実際の値（プロジェクト ID・番号、クライアント ID、シークレット、連絡先のメールアドレス）は、リポジトリ・Issue・PR・チャットに書きません。

**前提**

- この経路を含むソースが `main` に入っていること（本番の MyPage Plan は `main` から実行します）。
- 公開 Invoker が State に取り込み済みであること（取り込みを伴う Plan では、版の差し替えは止まります）。

**切り替えてよい条件**: 移行先の同意画面の公開ステータスが「テスト中」の間は、テストユーザーに登録したアカウントしかログインできません（`youtube.readonly` を使うため）。本番の切り替えは、次のどちらかに当てはまるときだけ行います。

- 移行先の公開ステータスを「本番環境」にしてある。
- マイページを告知しておらず、使うのがテストユーザーに登録した人だけの間（一般の利用者を受け入れる前の非公開の検証段階）。

一般の利用者を受け入れた後に切り替えるときは、移行先の公開ステータスと審査の状態を先に確かめます。

**本番の前に DEV で試すことを勧めます**: DEV の Secret に今と同じ値の新しい版を足し、手順 0 と手順 6〜10 を DEV（Environment は `mypage-dev-plan` / `mypage-dev-apply`、`dev` から `environment=development`）で行うと、ログインの挙動を変えずに、経路と Apply 用 SA の権限を確かめられます。この契約のテストは provider のモックで作った Plan を使っているため、実際の provider の Plan に予期しない差分が出たときは、ここで止まります（止まった場合は本番へ進まず、Issue で相談します）。

| # | 作業 | 場所 | 目安 |
| --- | --- | --- | --- |
| 0 | 現行の `MYPAGE_RUNTIME_SETTINGS_JSON` を、オーナーが非公開で保管している控えから用意する。この値は Environment の Secret なので、GitHub から読み戻せません。控えから、版番号の 2 つだけを変えた「変更用」と、今のままの「復旧用」の 2 つを作り、どちらも非公開の場所に保管する（控えが今の設定と同じか分からないときは、ここで止めて控えを作り直す） | 手元 | 10 分 |
| 1 | 移行先のプロジェクトを用意する。Search Console で `moku.work` の所有を確認したアカウントを、移行先のオーナーか編集者にする（同意画面の承認済みドメインの確認に使います） | 移行先 | 10 分 |
| 2 | 移行先で YouTube Data API v3 を有効にする。ログインで得た access token による `channels.list` の呼び出しは、クライアントのプロジェクトの API として扱われます | 移行先 | 2 分 |
| 3 | Google Auth Platform を設定する。ブランディング（アプリ名、ホームページ・プライバシーポリシー・利用規約は `https://moku.work/` 配下、承認済みドメインは `moku.work` だけ、連絡先）、対象（外部）、データアクセス（`youtube.readonly` だけ）。公開ステータスが「テスト中」の間は、確認に使うアカウントをテストユーザーに入れる | 移行先 | 20〜30 分 |
| 4 | 種類「ウェブ アプリケーション」のクライアントを作る。承認済みのリダイレクト URI は `https://moku.work/api/auth/youtube/callback` だけにし、JavaScript 生成元は登録しない | 移行先 | 5 分 |
| 5 | クライアント ID とシークレットを、本番プロジェクトの Secret `mypage-oauth-client-id` / `mypage-oauth-client-secret` に**新しい版**として足す。Cloud Shell で値を標準入力から渡し、履歴やログに残さない。足した版の番号を控える。今の版は無効にも破棄にもしない（戻すときに使います） | 本番 | 10 分 |
| 6 | Apply 用 SA（`mypage-foundation-apply`）が `mypage-api` に対して `run.services.update` と、実行 SA への `iam.serviceAccounts.actAs` を持つかを、IAM の Policy Troubleshooter で確かめる。足りなければ、その権限だけを持つカスタムロールを、期限付き（例: 2 時間で失効する IAM 条件）で付与する | 本番 | 10〜15 分 |
| 7 | 手順 0 の「変更用」の `oauth_client_id_version` / `oauth_client_secret_version` が手順 5 の番号であることを確かめ、GitHub Environment `mypage-prod-plan` と `mypage-prod-apply` の両方の `MYPAGE_RUNTIME_SETTINGS_JSON` に設定する。両方を同じ内容にしないと Apply が止まります | GitHub | 10 分 |
| 8 | `Terraform` を `main` から `environment=production`・`component=mypage`・`operation=plan` で実行する。Job Summary で、`google_cloud_run_v2_service` の update が 1 件だけで、ほかは no-op であること、`Pinned Secret version changes` に OAuth の 2 行があり、前の番号が「復旧用」、後の番号が「変更用」と一致することを確かめる | GitHub Actions | 10 分 |
| 9 | 同じ条件で `operation=apply` を実行し、`mypage-prod-apply` の承認後に Cloud Run の新しいリビジョンが作られ、トラフィックが 100% 移ったことを確かめる | GitHub Actions | 10〜20 分 |
| 10 | 下の「確かめ方」を行う。続けて、手順 6 で付与した一時権限を外し、残っていないことを読み戻す | 本番・ブラウザ | 15 分 |

`Terraform` の Run は API と Operator の配備と同じ排他グループ（`mypage-prod-cloud-run`）で動くため、Apply の途中で image の配備が割り込んで巻き戻ることはありません。手順 7 から手順 9 の間に Backend の配備を始めた場合は、その Run が終わってから Plan をやり直してください（Plan と Apply の間に State が変わると Apply が止まります）。

**確かめ方**

照合する先（以下「期待するプロジェクト」と「確かめる URL」）は、行った作業で変わります。

| 作業 | 期待するプロジェクト | 確かめる URL |
| --- | --- | --- |
| 本番を移行先へ切り替えた | 移行先 | `https://moku.work/` |
| 本番を元のクライアントへ戻した | 本番プロジェクト（旧マイページ用クライアントがあるところ） | `https://moku.work/` |
| DEV で同じ値の新しい版に差し替えて試した | DEV のプロジェクト（今の DEV のクライアントのまま） | DEV の公開 URL |

1. もう一度 `operation=plan` を実行し、更新が 0 件（すべて no-op）になることを確かめる。
2. ログアウトした状態で、確かめる URL からログインを始める。Google の同意画面のアドレスバーにある `client_id` の先頭の数字が、期待するプロジェクトの番号であることを確かめる。最後までログインでき、マイページが表示されることを確かめる。
3. Cloud Run `mypage-api` のログに、新しいリビジョンからの起動失敗や OAuth の失敗（`OAUTH_FAILED`）が続いていないことを確かめる。
4. 期待するプロジェクトの「API とサービス」で、YouTube Data API v3 の呼び出しが記録されていることを確かめる。

**利用者への影響**: 切り替えはリビジョンの切り替えだけで、止まる時間はほぼありません。ログイン済みの状態は Firebase のセッションなので続きます。新しいクライアントなので、次にログインするときに同意画面がもう一度出ます。切り替えの瞬間にログインの途中だった人（最長 10 分）は失敗するので、やり直してもらいます。記録はチャンネル ID に結び付いているので、同じアカウントで同じ記録に入れます。

**一時権限の扱い**: 手順 6 で付与した一時権限は、切り替えが成功したときも、失敗したときも、途中でやめたときも外し、Apply 用 SA のバインディングとロールが残っていないことを読み戻します。期限付きの条件で付与していても、失効を待たずに外します。

**Apply が失敗したとき**: 再 Apply はせず、次の順で状態を確かめます。

1. Cloud Run `mypage-api` の実際の状態を読み取る。最新のリビジョンの環境変数が参照している Secret の版、Ready のリビジョン、トラフィックの行き先（100% がどのリビジョンか）。
2. Terraform の State を、`operation=plan` で確かめる。State と Cloud Run が同じ旧版なら、Plan は同じ差し替えの update 1 件になります。State と Cloud Run が同じ新版なら、更新は 0 件です。State が旧版で Cloud Run が新版のように食い違っていると、Plan は refresh の検査（`runtime-secret-pinned` など）で止まります。この検査は、Terraform の外での変更を通さないための守りなので、緩めません。
3. State と Cloud Run が同じ旧版のときだけ、手順 6 の権限を確かめてから、手順 8・9 をやり直せます。同じ新版のときは「確かめ方」へ進みます。食い違っているとき、または判断がつかないときは、通常の Apply と戻し方を使わず、状況を Issue に記録して（値は書かない）、別途承認を受けた復旧手順で進めます。

**戻し方**: 切り替えが成功した後に元のクライアントへ戻すときは、手順 6 から行います。Apply 用 SA の権限を確かめ、足りなければ同じ形で期限付きで付与します。手順 0 の「復旧用」を `mypage-prod-plan` と `mypage-prod-apply` の両方に設定し、手順 8・9 と同じ Plan → Apply を行います（Plan の `Pinned Secret version changes` に、逆向きの 2 行が出ます）。終わったら「確かめ方」を行い、一時権限を外します。戻せるように、移行が落ち着くまでは、本番プロジェクトにある旧マイページ用クライアントと、Secret の元の版を残しておきます。

**落ち着いた後の片付け**（数日おいてから）: 本番プロジェクトにある旧マイページ用クライアントを削除できます。削除するのは名前と種類でマイページ用と確かめたクライアントだけにし、Bot 用のクライアントには触れません。Secret の元の版は、戻す必要がなくなってから無効にします（破棄は急ぎません）。DEV のクライアントは DEV のプロジェクトにあり、この手順の影響を受けません。

---

## Plan guard の責任分担と運用実績

MyPage の削除を含む Apply は、起動時の `allow_mypage_deletions` と Plan 生成後の GitHub Environment 承認が必要です（手順は [CI/CD ワークフロー](../../docs/development/ci-cd-workflows.md#32-terraform-plan--apply) を参照）。削除は MyPage State 内の単独 `delete` に限定し、置き換え・削除保護付き資源・計測切替との混在は拒否します。

Terraform のリソーススキーマ・computed 属性・`etag`・空 map/list 補完・Job 実行件数・リビジョン観測値は Terraform / provider に任せ、Python 側に全フィールドの allowlist は持ちません（provider 更新時は Terraform の lock とネイティブテストを更新し、Python へ computed フィールド名を追記しません）。refresh は既知資源・planned no-op・planned after 一致のみに限定し、計測設定を含むセキュリティ設定や固定属性の drift 拒否を維持しつつ native Plan 全体と drift を HMAC に含めて Apply へ結び付けます。診断では drift 資源数と planned write 数のみ表示し、Plan 値や未知フィールド名は公開しません。

### 公開 Invoker の取り込み方式

実 Apply [run 39572740715](https://github.com/kani3camp/youtube-study-space/actions/runs/39572740715) が `run.services.setIamPolicy` の認可拒否で停止し、条件付き IAM 制約（`modifiedGrantsByRole`）もプロジェクト階層限定で Cloud Run サービス上に置けないことが判明しました（実読み取りでは version 省略でも条件が保持され、一時診断用バインディングは解除済み）。

そこで CI に IAM setter 権限を付与せず、承認済みの `mypage-api` / `roles/run.invoker` / `allUsers`（1 メンバーのみ）をオーナーが `etag` 保護で追加し、public pipeline が version 3 ポリシーを検証したうえで固定 ID の `import` ブロックをランナー上に生成して State へ取り込みます（import 以外の更新・削除・置換・他メンバーは拒否し、取り込み後は no-op となります）。

### Hosting 転送ホストの固定とオーナー更新履歴

初期接続時に 2026-10-21 の [run 39587793777](https://github.com/kani3camp/youtube-study-space/actions/runs/39587793777) で公開 Invoker を State へ取り込んで 12 資源（create/update なし）を確認し、Hosting release `1792580103818000` を公開して 8 ファイルの一致を確認しました。画面表示後に Hosting 経由 API が Origin 境界で `400` となったため、`MYPAGE_HOSTING_BACKEND_HOST` で実メタデータの Cloud Run ホスト名を固定し、一致する backend Host・単一の `X-Forwarded-Host`・単一の `X-Forwarded-Proto: https` を要求するよう追加しました（転送情報は認証根拠とせず、Auth / App Check / Origin / Cookie 検証を維持）。

なお 2026-10 の旧方式で使っていた 4 値のリリース設定ファイルは削除済み（Git 履歴のみ保持）であり、以降の通常アプリ更新は [Backend CI 手順](../../docs/mypage/release/backend-ci.md) の専用 deployer が v1 `resourceVersion` 付き PUT でイメージのみ更新します（初回接続時のみ固定ホスト環境変数 1 個を追加し、以降は環境変数・Secret・IAM 等を不変のまま維持して Terraform apply を行いません）。オーナー更新後に `mypage-api-00002-qcs` の Ready と App Check 欠落 `403`・不正 Origin `400`・method `405` を確認した際、[run 39592888606](https://github.com/kani3camp/youtube-study-space/actions/runs/39592888606) の Plan は自動命名時の空 `template.revision` により `runtime-owner-refresh-ready` で停止しましたが、更新前後とも空の場合のみ許可し、固定サービスの最新 Ready/Created 一致・成功 condition・最新 100% トラフィック・`generation+1` の検証は維持しています。

### S04 リクエスト URL の保存抑止（DEV・本番）

OAuth コールバックの `code` / `state` や、API のクエリに含まれる値は、Cloud Run のリクエストログにそのまま残ります。これを防ぐため、`_Default` sink に `mypage-api` のコールバック URL とクエリ付き API URL だけを除く除外 `mypage-sensitive-request-url` を置いています。オーナーが DEV は 2026-10-21、本番は 2026-11-22 に、project だけを変えた同じ filter で作成し、合成リクエストで効果を確認しました（本番の記録は [Issue #1133](https://github.com/kani3camp/youtube-study-space/issues/1133#issuecomment-7071763563)）。

この除外は本ルートではなく [`infra/gcp`](../gcp/README.md#mypage-リクエスト-url-のログ除外s04) で定義します。Logging の構成を扱う権限は `infra/gcp` の Plan / Apply 用 SA にあり、本ルートの Apply 用 SA は持たないためです。宣言する filter の正本は [共有モジュール](../gcp/modules/mypage-request-log-exclusion/main.tf) です。

Terraform の State への取り込みは、環境ごとに権限を反映してから `mypage_request_log_exclusion_enabled` を有効にして行います（既定は無効）。[取り込みの手順](../gcp/README.md#mypage-リクエスト-url-のログ除外s04) の Apply と事後 no-op が終わるまで、その環境の除外は手動管理のままです。取り込みの状況は [Issue #1645](https://github.com/kani3camp/youtube-study-space/issues/1645) で管理します。

クエリなしの通常 API リクエスト、アプリ / セキュリティ / 監査 / システムログ、他サービス / プロジェクトは対象外です。除外の作成前に記録されたログは、保持期間中は既存の閲覧境界内に残ります。この除外だけで Hosting / CDN を含む全層の S04 完了とは扱わず、実経路の確認は [E2E 手順](../../docs/mypage/release/e2e.md#canon-s01--s04-実経路セキュリティ検証) に従います。
