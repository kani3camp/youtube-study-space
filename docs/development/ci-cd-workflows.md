# CI / Terraform / Deploy / Operation workflow のユースケース設計

GitHub Actions のワークフローを「人間が実行したいユースケース」単位で整理する設計ドキュメントです。
[Issue #1500](https://github.com/kani3camp/youtube-study-space/issues/1500) の棚卸し・目標設計・移行順序をここで管理し、移行 PR では本書の「[5. 移行状況](#5-移行状況)」表を合わせて更新します。

> [!NOTE]
> - 本書は **設計と移行の現在地** を記録します。実クラウドでの成否は対象 Run の実行結果で確認してください。
> - 本書の記述と実際のコードが異なる場合は、`dev`（本番は `main`）上の現行コード・ワークフロー・GitHub / GCP / AWS の実設定を優先します。
> - AWS CDK（`aws-cdk/`）の DEV・本番デプロイは `deploy-aws-cdk.yml`（UC8、オーナー専用）で、DEV だけは DEV 専用の入口 `deploy-aws-cdk-dev.yml` でも実行できます（本番は、初回設定が済み、`AwsCdkStack` の `RoleARN` が専用実行ロールを指し、そのロールに `main` のコードと同じポリシーが適用されているときだけ動きます）。境界と初回設定は [aws-cdk/README.md](../../aws-cdk/README.md#github-actions-からのデプロイoidc) を正本とし、手元からの `pnpm cdk:deploy` も引き続き使えます。

---

## 1. 現行の trust model（移行計画の前提）

資格情報を使う経路はすべて OIDC トークンの `workflow_ref`（最上位ワークフロー）と `job_workflow_ref`（reusable workflow）に固定されています。
そのため、ワークフローファイルの改名や新設はコード変更だけで完結せず、クラウド側の trust 更新を伴います。

以下は 2026-11-01 時点の固定値です（DEV・本番ともに `ci.yml` からの呼び出しは削除済み）。

| 境界 | 現行の固定値 | 定義場所 |
| --- | --- | --- |
| Repository OIDC `sub` テンプレート | `repository_id`, `repository_owner_id`, `environment`, `ref`, `workflow_ref`, `job_workflow_ref`, `event_name`（リポジトリ単位設定） | GitHub `actions/oidc/customization/sub` |
| Core Terraform GCP WIF | `workflow_ref == terraform.yml@ref`、`job_workflow_ref == gcp-terraform-authenticated.yml@ref`、`workflow_dispatch`（DEV は owner の PR Plan も許可）、owner actor、手動時は `run_attempt == 1`、DEV PR Plan は正整数の attempt。DEV だけ、4.6 で委任を有効にした後は、DEV 専用の入口 `terraform-dev.yml` の `refs/heads/dev` からの初回 `workflow_dispatch` を別の節で許可（`workflow_ref == terraform-dev.yml@refs/heads/dev`、actor は [`terraform_actors.py`](../../infra/gcp/scripts/terraform_actors.py) の `DEV_ACTORS`＝オーナーと AI 用アカウント `chee-su`）。オーナーの節は変えない。AWS State role も、オーナーの文と別の 1 文（`terraform-dev.yml@refs/heads/dev` の `sub` の完全一致と `DEV_ACTORS` の `actor_id`）。AWS STS は `run_attempt` を判別しないため、初回限定は認証前の検査と GCP WIF が担う | [`bootstrap_normal_ops.py`](../../infra/gcp/scripts/bootstrap_normal_ops.py) / [`terraform_normal_ops.py`](../../infra/gcp/scripts/terraform_normal_ops.py) |
| Core Terraform AWS State role | 上記 `sub` との完全一致 | [`terraform-authentication-boundary.md`](../../infra/gcp/docs/terraform-authentication-boundary.md) |
| MyPage foundation GCP WIF / AWS State role | `terraform.yml@<env ref>`（DEV は `dev`、本番は `main`。image-build は `deploy-mypage-api.yml` / `deploy-mypage-maintenance.yml`）+ `mypage-foundation-authenticated.yml@<env ref>`、`workflow_dispatch`（DEV Plan は owner の PR Plan も許可）。DEV だけ、DEV 専用の入口 `terraform-dev.yml@refs/heads/dev` の Plan / Apply を別の節・文で `foundation_contract.DEV_ACTORS`（オーナーと AI 用アカウント `chee-su`）に許可し、`terraform.yml`・image-build・PR Plan はオーナーだけ。trust の候補は `foundation_trust.py` で作り、委任の扱い（`keep` / `initial` / `owner-only` / `delegated`）の明示が必須。`keep` と `initial` は現在の資源の読み取りに成功したときだけ候補を出し、委任の節・文を加えるのは 4.6 の `delegated` だけ | [`foundation_contract.py`](../../infra/mypage-platform/scripts/foundation_contract.py) / [`foundation_trust.py`](../../infra/mypage-platform/scripts/foundation_trust.py) |
| MyPage Backend deployer WIF | `deploy-mypage-api.yml` + `mypage-backend-authenticated.yml`、`workflow_dispatch`、Environment `mypage-dev-backend`（本番は `main` と `mypage-prod-backend`） | 条件式は [`foundation_contract.py`](../../infra/mypage-platform/scripts/foundation_contract.py) の `release_condition`。DEV は [`backend_identity.py`](../../infra/mypage-platform/scripts/backend_identity.py)、本番は [`modules/runtime/main.tf`](../../infra/mypage-platform/modules/runtime/main.tf) |
| MyPage Operator deployer WIF | `deploy-mypage-maintenance.yml` + `mypage-operator-authenticated.yml`、`workflow_dispatch`、Environment `mypage-dev-operator`（本番は `main` と `mypage-prod-operator`） | 同上。DEV は [`operator_identity.py`](../../infra/mypage-platform/scripts/operator_identity.py)、本番は `modules/runtime/main.tf` |
| MyPage Hosting deployer WIF | `deploy-mypage-frontend.yml` + `mypage-hosting-authenticated.yml`、`workflow_dispatch`、Environment `mypage-dev-hosting`（本番は `main` と `mypage-prod-hosting`） | DEV は [MyPage 配備手順](../mypage/release/README.md)、本番は `modules/runtime/main.tf`（条件式は `release_condition`） |
| Maintenance invoker WIF | `workflow_ref == mypage-maintenance.yml@<env ref>`（最上位ワークフロー直接）、Environment `mypage-maintenance-<env>` | [`modules/runtime/main.tf`](../../infra/mypage-platform/modules/runtime/main.tf) |
| AWS CDK deploy / diff role | 上記 `sub`（`deploy-aws-cdk.yml` + `aws-cdk-authenticated.yml`、`workflow_dispatch`）と `aud`・`actor_id`（オーナー）の完全一致。DEV のロールだけは、`deploy-aws-cdk-dev.yml` + `aws-cdk-authenticated.yml` の `sub` と、その入口の許可リスト（`developmentCaller.allowedActors`。オーナーと AI 用アカウント `chee-su`）の `actor_id` を持つ statement も信頼する。DEV は `refs/heads/dev`・`aws-cdk-dev-deploy` で DEV bootstrap ロールへの `sts:AssumeRole` のみ。本番は `refs/heads/main` で `diff`（`aws-cdk-prod-diff`、専用 diff テンプレート公開ロール + diff stack ロールのみ・実行権限なし）と `deploy`（`aws-cdk-prod-deploy`、`file`/`image-publishing` + 専用 deploy stack ロール + 制限実行ロール `youtube-study-space-aws-cdk-cfn-exec-prod`）に分離。両方の stack ロールは、実行ロール 1 つの設定を読む `iam:GetRole`・`iam:ListRolePolicies`・`iam:ListAttachedRolePolicies`・`iam:GetRolePolicy` も持つ（下記 UC8 の確認に使う） | [`deploy/github-deploy-targets.json`](../../aws-cdk/deploy/github-deploy-targets.json) / [`github-oidc-deploy-stack.ts`](../../aws-cdk/lib/github-oidc-deploy-stack.ts) / [`github-production-execution.ts`](../../aws-cdk/lib/github-production-execution.ts) |

### 新ワークフローへ移行する際の必須手順

1. **新ワークフローを追加する**（旧経路は有効なまま残す）。
2. **クラウド側の trust へ新 claim を追加する**（オーナーが GCP WIF provider condition / AWS role trust policy / GitHub Environment を更新）。
3. **新経路を実 Run で 1 回検証する**。
4. **旧経路をコードから撤去し、クラウド側の trust から旧 claim を削除する**。

> [!IMPORTANT]
> 資格情報を取得するジョブは、必ず **reusable workflow の中** に配置してください（最上位ワークフローで直接認証しない）。
> GitHub の仕様上、`job_workflow_ref` は「reusable workflow を使うジョブ」に対してのみ定義されており、AWS State role はこの値を含む `sub` の完全一致で照合するためです。最上位ワークフローで直接認証している現行の `mypage-maintenance.yml` も、認証ジョブを reusable workflow へ移します。

※手順 2 と 4 はリポジトリ外の操作であるため、各 PR の説明に「必要なオーナー作業」と「実施済みかどうか」を明記してください（trust を広げる場合は、追加する claim と脅威境界も同じ PR で説明します）。

---

## 2. 現行 workflow 棚卸し

> [!NOTE]
> この節は **移行前（#1501 時点）の棚卸し** です。「移行先」列には当初計画を残し、実際の結果を `(#n)` で追記しています。現在の構成は「[3. 目標構成](#3-目標構成)」と「[5. 移行状況](#5-移行状況)」を参照してください。

### 2.1 分類

| Workflow | 移行前のユースケース | 方針 | 移行先・現在の扱い |
| --- | --- | --- | --- |
| [`ci.yml`](../../.github/workflows/ci.yml) | PR CI、`workflow_dispatch` の操作ルーター、および `system/**` push 時の MyPage DEV 自動 CD | **残す（縮小済み）** | UC1 通常 CI へ整理済み。push 自動 CD と全操作ルーターは撤去（#3、#4、schema audit は #8）。`workflow_dispatch` は入力なしの再検査のみ |
| `ci-operations.yml` | 操作ルーター本体（CI 結果の前提検査と下位ワークフロー呼び出し） | **廃止（#8 で削除）** | 各ユースケースワークフローへ分解し、最後に残った schema audit とともに削除 |
| `ci-system.yml` / `ci-frontend.yml` / `ci-tools.yml` / `ci-infra.yml` / `ci-repository.yml` | UC1 認証なし検査 | **残す** | 変更なし（`ci-repository.yml` の契約テスト対象のみ追随） |
| [`ci-gcp-terraform.yml`](../../.github/workflows/ci-gcp-terraform.yml) | UC1 Terraform fmt / validate / mock・native 認証なしテスト | **残す** | UC1 のまま維持（実 State の Plan は UC2 へ分離） |
| `gcp-infrastructure-authenticated.yml` | Core + MyPage の Plan / Apply 合成（常に両方実行） | **統合→廃止（#4 で削除）** | `terraform.yml`（UC2/UC3）へ統合 |
| [`gcp-terraform-authenticated.yml`](../../.github/workflows/gcp-terraform-authenticated.yml) | Core ルートの認証付き Plan / Apply | **残す（縮小）** | `terraform.yml` から呼ぶ Core 用 reusable workflow（到達不能 mode は #4 時点では維持、後に #1521 で整理） |
| `mypage-infrastructure-authenticated.yml` | MyPage ルートの `desired-stage` 解決 | **統合→廃止（#4 で削除）** | `desired-stage` 解決を `terraform.yml` の `mypage` component へ移動（その後 `desired-stage` 自体を撤去し、全環境が同じ宣言を Plan / Apply） |
| [`mypage-foundation-authenticated.yml`](../../.github/workflows/mypage-foundation-authenticated.yml) | MyPage ルートの認証付き Plan / Apply と image build（2 責務同居） | **残す（同居のまま）** | trust 変更を最小にするため `image-build` mode（`image_component` 入力付き）として維持し、各 Deploy ワークフローから呼び出し（group `mypage-<target>-foundation` で Terraform と直列化） |
| [`mypage-hosting-authenticated.yml`](../../.github/workflows/mypage-hosting-authenticated.yml) | UC4 DEV Hosting の build / deploy / smoke | **残す（最上位化）** | `deploy-mypage-frontend.yml` から呼び出し |
| [`mypage-backend-authenticated.yml`](../../.github/workflows/mypage-backend-authenticated.yml) | API Service と maintenance Job の同一 digest 同期デプロイ | **分割** | `deploy-mypage-api.yml`（Service のみ）と `deploy-mypage-maintenance.yml`（Job のみ）へ分割 |
| [`mypage-maintenance.yml`](../../.github/workflows/mypage-maintenance.yml) | UC7 メンテナンスモードの ON / OFF | **残す（認証分離）** | 最上位ワークフロー名は維持し、認証ジョブを reusable workflow へ分離して WIF condition に `job_workflow_ref` を追加 |
| `gcp-user-activity-schema-audit.yml` | 読み取り専用 schema audit（`false` で無効化済み） | **撤去（#8）** | 2026 年の一回限りの監査（PR #1238）用だったため撤去。結果は [`user-activity-history-canonicalization.md`](../../infra/gcp/docs/user-activity-history-canonicalization.md) に保存 |
| `codeql-*`、`base-image-update-report.yml`、`formal-spec-report.yml` | 本 Issue の対象外 | 対象外 | 変更なし |
| [`deploy-docs.yml`](../../.github/workflows/deploy-docs.yml) | 利用ガイド（`docs-site`）の GitHub Pages 公開 | 対象外（クラウド資格情報なし） | 公開方式のみ別途見直し済み（[3.8](#38-利用ガイドの公開deploy-docsyml)） |

### 2.2 資格情報付き workflow の棚卸し詳細

| Workflow | Trigger / caller | GitHub Environment（棚卸し時点） | GCP / AWS identity | Write 対象 | Concurrency | Source SHA trust | 記録 / 成果物 |
| --- | --- | --- | --- | --- | --- | --- | --- |
| `gcp-infrastructure-authenticated.yml` | `ci.yml` dispatch → `ci-operations.yml` | なし（下位ジョブが取得） | 下位に委譲 | 下位に委譲 | dev: `mypage-dev-runtime-change`、prod: `gcp-infrastructure-production` | `expected_sha == github.sha` | なし |
| `gcp-terraform-authenticated.yml` | 上記から `normal-plan` / `normal-apply` | `terraform-<dev\|prod>-plan` / `-apply`（reviewer なし。policy: dev=`dev`,integration、prod=`main`） | GCP: `terraform-<target>-normal-plan` / `-apply` SA<br>AWS: 末尾 `-plan` / `-apply` role | Core GCP 資源・Core State | `gcp-terraform-authenticated-<target>` | preflight で actor / ref / `workflow_ref` / SHA 検査、OIDC 再検査 | HMAC digest をジョブ出力比較（値は非出力） |
| `mypage-infrastructure-authenticated.yml` → `mypage-foundation-authenticated.yml` | 上記から `desired-plan` / `desired-apply` | `mypage-dev-plan` / `-apply`（integration のみ、reviewer なし。prod 未作成） | GCP: `mypage-foundation-plan` / `-apply` SA<br>AWS: `MYPAGE_BACKEND_ROLE_ARN` | MyPage GCP 資源・MyPage State | `mypage-<target>-foundation` | `foundation_contract.context` | commitment 比較 |
| `mypage-foundation-authenticated.yml`（image-build） | `ci.yml` dispatch / integration push | `mypage-dev-apply` | GCP: `mypage-foundation-apply` SA（AWS 不使用） | Artifact Registry `mypage/mypage-api:<sha>` | `mypage-<target>-foundation` | `image_ops.preflight` | `image_digest` ジョブ出力 |
| `mypage-backend-authenticated.yml` | `ci.yml` dispatch / integration push 自動 CD | `mypage-dev-backend` | `mypage-backend-deploy` SA | Cloud Run Service `mypage-api`（当時は Job も） | `mypage-dev-runtime-change` | `backend_release.context`（ロールバックは祖先のみ） | `mypage-backend-release-record`（#2 で schema 4 へ） |
| `mypage-hosting-authenticated.yml` | `ci.yml` dispatch | `mypage-dev-hosting` | `mypage-hosting-deploy` SA | Firebase Hosting DEV サイト | `mypage-dev-hosting-release` | `hosting_release.context` | `mypage-dev-hosting-release-record` |
| `mypage-maintenance.yml` | 直接 `workflow_dispatch` | `mypage-maintenance-<env>`（DEV のみ、policy/reviewer なし） | `mypage-maintenance-invoker` SA | Cloud Run Job 実行（メンテナンス制御） | `mypage-maintenance-<env>` | WIF condition（`workflow_sha == sha`、固定 ref） | Job 実行ログのみ |

※`gcp-terraform-authenticated.yml` では Plan identity に書き込み権限がないことを `terraform_normal_ops.py` で検査しています。

### 2.3 撤去・縮小できる legacy / migration-only 要素

| 要素 | 撤去・縮小の根拠 | 現在の扱い |
| --- | --- | --- |
| `gcp-terraform-authenticated.yml` の `migration-plan` / `migration-apply` と `terraform_migration.py` 認証経路 | どの caller からも渡されない | **撤去済み**（dev の #1521、統合ブランチへは #1526 で取り込み）。`terraform.yml` は `normal-plan` / `normal-apply` のみ呼ぶ |
| 同 `normal-e2e` mode | caller なし | **撤去済み**（同上） |
| `mypage-foundation-authenticated.yml` の `foundation-*` / `registry-*` / `maintenance-*` / `runtime-*` 等 | caller は `desired-plan` / `desired-apply` / `image-build` のみ | **撤去済み**。内部 stage と `desired-stage.txt` を廃止し、契約は `desired-plan` / `desired-apply` だけを受け付ける |
| `ci.yml` の push 自動 CD（`mypage-auto-cd`）と `backend_cd.py` | アプリケーションデプロイを自動化しない方針 | **撤去済み（#3）**。Backend WIF condition からも `push` を削除（オーナー作業） |
| Backend release での Service / Job 同一 digest 同期（schema 3） | API と Operator を独立配備単位にするため | **撤去済み（#2）**。record は schema 4（API のみ） |
| `mypage-maintenance.yml` の未固定 `actions/checkout@v7` | 他ワークフローは SHA でピン留め済み | **SHA 固定済み（#6）** |

### 2.4 棚卸し時点の既知ギャップと対応状況

- Production Terraform Apply の承認未設定: `terraform-prod-apply` に required reviewers がありません（branch policy `main` のみ）。UC3 完了にはオーナーによる reviewer 設定が必要です。
- PR Plan 用の trust 不足（解消済み）: 棚卸し時点ではどの trust も `workflow_dispatch` 固定でしたが、#5 で PR Plan を追加しオーナー作業で接続しました。
- Maintenance WIF provider の `google.subject` 長さ上限超過（コード修正済み・DEV Apply 待ち）: リポジトリのカスタム `sub`（DEV 約 449 バイト / PROD 約 361 バイト）は Google STS の上限 127 バイトを超えるため、このままではトークン交換が拒否されます。2026-10-31 に他 identity と同じ `repository_id:environment:actor_id`（約 50 バイト）へ変更し、condition に `job_workflow_ref` を追加する遷移（`reviewed_provider_update`）を実装済みです（DEV への適用には Apply 時に一時的な `iam.workloadIdentityPoolProviders.update` 権限が必要）。
- Maintenance mode の認証未成功: 唯一の実行（2026-10-29、run 40879914039）は Environment `mypage-maintenance-development` に `MYPAGE_MAINTENANCE_WIF_PROVIDER` が未設定で停止しました（`mypage-maintenance-production` も未作成）。DEV の資源・Operator イメージは 2026-10-31 に配備済みのため、残る作業は (1) 上記 `google.subject` 修正の DEV Apply、(2) Environment の設定、(3) 実 Run 検証です。
- `gcp-user-activity-schema-audit` 撤去: branch policy が `dev` のみで統合ブランチから到達不能かつ無効化済みだったため、#8 で撤去しました。

---

## 3. 目標構成

### 3.1 利用者に見せる workflow

| UC | Workflow | Trigger | 主な入力 | 対象環境 |
| --- | --- | --- | --- | --- |
| **UC1** | `ci.yml`（`CI`） | `pull_request` / `workflow_dispatch`（再検査のみ） | なし | なし |
| **UC2 / UC3** | `terraform.yml`（`Terraform`） | `pull_request`（Plan のみ） / `workflow_dispatch` | `environment=development\|production`、`operation=plan\|apply`、`component=all\|core\|mypage` | dev / prod |
| **UC2 / UC3**（DEV の委任用） | `terraform-dev.yml`（`Terraform DEV`） | `workflow_dispatch`（`dev` から・初回のみ） | `operation=plan\|apply`、`component=all\|core\|mypage`、`allow_mypage_deletions` | dev |
| **UC4** | `deploy-mypage-frontend.yml`（`Deploy MyPage Frontend`） | `workflow_dispatch` | `environment=development\|production` | dev / prod |
| **UC5** | `deploy-mypage-api.yml`（`Deploy MyPage API`） | `workflow_dispatch` | `environment`、`mode=build-and-deploy\|deploy-existing\|build-only`、`image_digest`、`image_source_sha` | dev / prod |
| **UC6** | `deploy-mypage-maintenance.yml`（`Deploy Maintenance Operator`） | `workflow_dispatch` | `environment`、`mode=build-and-deploy\|deploy-existing`、`image_digest`、`image_source_sha` | dev / prod |
| **UC7** | `mypage-maintenance.yml`（`Set Maintenance Mode`） | `workflow_dispatch` | `environment`、`enabled` | dev / prod |
| **UC8** | `deploy-aws-cdk.yml`（`Deploy AWS CDK`） | `workflow_dispatch` | `environment=development\|production`、`mode=diff\|deploy`、`approve_security_changes`（DEV のみ、本番は常時拒否）、`approved_sha`（DEV 承認時および本番 deploy 全実行で実行コミットと一致必須） | dev / prod（本番は `diff` と `deploy` の両方で、実行ロールの権限に過不足がなく、適用済みで、ほかのポリシーが付いていないことも確かめる。一致しなければ `FAILURE execution-role-unverified`） |
| **UC8（DEV 専用）** | `deploy-aws-cdk-dev.yml`（`Deploy AWS CDK (development)`） | `workflow_dispatch` | `mode=diff\|deploy`（対象は DEV に固定。セキュリティ変更の承認は受け付けず、`deploy-aws-cdk.yml` で行う） | dev（`dev` から、`developmentCaller` の許可リストの actor の初回実行だけ） |

- 内部用 reusable workflow（`gcp-terraform-authenticated.yml` 等）には `workflow_dispatch` を持たせません。
- 選択入力のある手動 workflow では、`run-name` に選択肢が固定された主要入力（`environment`・`operation`・`mode` など）を表示し、各 Run の Job Summary（**手動実行の入力値**）に全入力の値と既定値を表で残します。空文字・`false`・既定値と同じ値も区別して表示し、`ref`・`sha`・`actor` は選択入力とは別の表に出します。
  - 記録ステップ（`Record dispatch inputs`）は資格情報を持たない最初のジョブの先頭で動くため、入力検査や後続ジョブが失敗しても記録が残ります。記録自体の失敗は `continue-on-error` で実行可否に影響させません（`mypage-maintenance.yml` は reusable だけで構成されるため、待ち合わせのない記録専用ジョブを置きます）。
  - 出力する入力は各ステップの `env` に明示した項目だけです。任意文字列（branch・SHA・digest）は Run 名に入れず、値はシェルへ埋め込まずに `env` で渡して Markdown/HTML の記号と制御文字をエスケープします。入力を追加・変更したら同じ PR で記録ステップの `env` も更新します（[`test_ci_dispatch_inputs.py`](../../.github/scripts/test_ci_dispatch_inputs.py) が入力定義との一致を検査します）。
- Frontend / API / Operator の各 Deploy ワークフローは DEV と本番で同じ定義を使い、`environment` 入力で対象を選びます。DEV は `dev`、本番は `main` からだけ実行でき、最初の `select` ジョブ・配備スクリプトの `context`・環境別 WIF 条件の 3 か所で同じ組み合わせを要求します（DEV の Run を本番 ref から、本番の Run を `dev` から起動すると資格情報の取得前に停止します）。認証に使う SA と project は入力から組み立てず、配備スクリプトがソースの固定値から出力します。
- 本番の配備用 GitHub Environment は `mypage-prod-backend` / `mypage-prod-operator` / `mypage-prod-hosting`（いずれも `main` 限定・承認者なし・管理者バイパス無効）で、本番 image build は既存の `mypage-prod-apply` を使います。本番の配備手順と初回の順序は [Backend CI](../mypage/release/backend-ci.md#本番の配備) と [MyPage 基盤の本番初回構築](../../infra/mypage-platform/README.md#本番の初回構築main-から) を参照してください。
- PR や `push` を契機とした自動デプロイは行いません。公開の判断は配備経路とは独立に公開 Gate（[#1133](https://github.com/kani3camp/youtube-study-space/issues/1133)）で行います。
- 各 Deploy ワークフローは資格情報を取得する前に配備対象ドメインの認証なし検査を同じ Run 内で実行します（API / Operator は `ci-system.yml`、Frontend は `ci-frontend.yml` の `mypage`）。Ruleset が要求する PR ごとの `CI Gate` は統合後のツリーそのものを検査しないため、対象ドメインの検査で担保します。

### 3.2 Terraform Plan / Apply

#### PR Plan（UC2 自動）

- `pull_request` で起動し、変更パスから component を自動判定します（`infra/gcp/**` → core、`infra/mypage-platform/**` → mypage、共有の CI スクリプトやワークフロー変更 → 両方）。対象は DEV のみです（PROD の Plan Environment は `main` 限定のため手動 Plan）。
- fork 由来の PR では資格情報を取得しません。`pull_request` は fork に OIDC や secret を渡さないうえ、ジョブ条件 `head.repo.full_name == github.repository` を満たさない場合はスキップ（false-green）にせず **失敗として** 理由を表示します。
- 2026-10-31 のオーナー判断により、DEV の手動 Plan と同じ reusable・Environment（`terraform-dev-plan` / `mypage-dev-plan`）・identity を共用します（当初は分離していましたが PR 専用の identity / Environment / workflow は持たず、Apply 用は手動 dispatch のみにします）。
  - オーナーの PR で動くコードは、オーナーが任意のブランチから手動 dispatch するコードと信頼の前提が同じです。クラウド資格情報は OIDC trust で保護し、保存済み Plan の照合鍵を含む GitHub Actions Secrets は配布時点で保護します。両方の境界を維持してください。
  - WIF condition と AWS trust は手動 dispatch 条件に PR 用条件を OR で加えます（`event_name == 'pull_request'`、`ref` が `refs/pull/<n>/merge` の形式、`workflow_ref == terraform.yml@` + `assertion.ref`、`job_workflow_ref` が同じ reusable の `@` + `assertion.ref`、Plan Environment 限定、repository / owner ID / actor は共通、GCP WIF のみ手動は `run_attempt == 1` で PR 節は正整数の attempt を許可）。
  - オーナーが最初に起動した DEV PR Plan に限り、GitHub が再実行を許可する write 権限保持者による **Re-run jobs / Re-run failed jobs** を許可します。初回の不変 `actor_id` は維持して PR 経路では `GITHUB_TRIGGERING_ACTOR` を制限しませんが、他者が最初に起動した Run はオーナーが再実行しても通りません。OIDC の `run_attempt` は今回の実行値と一致させ、コミット追加による `synchronize`（別 Run・attempt 1）と同一コミットの再実行（attempt 2 以降）を区別します。
  - `-lock=false` で実行するため、手動 Plan/Apply を待たせません（Apply は必ず fresh Plan を作成します）。
- 同一リポジトリの PR ではワークフロー定義自体が PR 作成者の管理下にあるため、trust で実行コードを固定できません。そこで実行できる actor をオーナー（`actor_id == 54093651`）に限定し、write 権限を持つ協力者の PR では PR Plan を失敗させてオーナーが手動 Plan を実行します（協力者のジョブが DEV Environment の Secret を読めても、クラウド資格情報は actor 検査で取得できません。Secret Manager へ切り替えた対象の非公開入力も、読取主体の actor 検査で読めません）。AI エージェントなどの actor を追加する場合は、追加する claim と理由を PR で明示してから trust を広げます（AI 用アカウント `chee-su` への委任は 4.6 の保護確認を条件に、`dev` の `terraform-dev.yml` からの手動 Plan/Apply に限ります）。
- 結果は Job Summary と check に値を含まない要約（resource type・操作・件数）のみ出し、plan ファイル・JSON・artifact・PR コメントは残しません（State 由来の値を PR 作成者の管理下にあるコードの外へ持ち出さないためです。詳細確認にはオーナーが手動 Plan を実行します）。
- クラウド trust の `actor` は初回起動者であり再実行者を示さないため、この運用は信頼する write 権限保持者に「オーナー起動の DEV Plan の再実行」を委ねる前提です。write 権限の誤付与やアカウント侵害時には同じ SHA/ref のコードを再実行して DEV State や構成を参照され得るほか、外部依存・private inputs・クラウド状態は初回から変わり得ます。協力者自身が起動した PR Run の許可や手動 Plan/Apply・PROD の緩和は含みません。

#### 手動 Plan / Apply（UC2 手動 / UC3）

- 「plan ジョブ → apply ジョブ内で独立して再 Plan → 保存した Plan とソース・State の HMAC digest 一致時のみ `terraform apply <plan-file>`」の方式を維持します（PR の plan ファイルは後日 Apply に使いません）。
- `source SHA`・`environment`・`component` は dispatch 入力と `github.sha` で固定し、plan / apply ジョブ間で一致を検査します。
- Apply は `workflow_dispatch` のみとし、Apply identity は既存のものを使って PR Plan identity とは共有しません。Production Apply は `terraform-prod-apply`（将来の `mypage-prod-apply` を含む）に required reviewers を設定して承認必須とします。
- DEV の手動 Plan/Apply を委任先（AI 用アカウント `chee-su`）にも許す入口は、別の caller `terraform-dev.yml`（`Terraform DEV`）です。`terraform.yml` の 1 つのポリシーでは `pull_request` と `workflow_dispatch` の actor を分けられないため、入口を分けて、Actions のポリシー・認証前の検査・クラウド trust の 3 か所で同じ入口（`terraform-dev.yml@refs/heads/dev`）だけを委任先に許します。
  - DEV 固定・`workflow_dispatch` だけ・`dev` からの初回実行（起動者 = actor）で、対象ソースは実行元の `dev` のコミット自身です（`source_branch` / `source_sha` はありません）。起動できるのは [`terraform_actors.py`](../../infra/gcp/scripts/terraform_actors.py) の `DEV_ACTORS`（オーナーと委任先）です。
  - 資格情報なしの検査（`ci-gcp-terraform.yml`）・認証付き reusable（`gcp-terraform-authenticated.yml` / `mypage-foundation-authenticated.yml`）・Apply の順序・ゲートは `terraform.yml` と同じで、保存済み Plan の照合・`normal-operations.json`・MyPage の削除承認（DEV のオーナーによる承認）も変わりません。

#### 非公開入力（Plan 照合鍵・managed inputs・MyPage の実行設定）

- 各 Plan / Apply job は、認証前の検査 → 非公開入力の取得 → 入力の検証 → Terraform 用の AWS / GCP 認証の順に進みます。取得元は対象（Core / MyPage × DEV / PROD）ごとに [`terraform_private_inputs.py`](../../.github/scripts/terraform_private_inputs.py) で固定し、`secret-manager` の対象は専用 WIF pool の主体が Secret 単位の読取権限で固定版を読みます。取得の失敗は停止し、旧 Environment Secret へ自動では切り替えません。
- 旧経路（`github-environment`）は移行期間だけで、オーナーの `terraform.yml` からだけ使えます。DEV 専用入口と image build は使えません。DEV の委任（4.6）は DEV の Core と MyPage を Secret Manager に切り替え、旧 Secret を撤去した後に行います。手順・読取主体・鍵更新・復旧は [Terraform の非公開入力](../../infra/gcp/docs/terraform-private-inputs.md) が正本です。

#### MyPage の削除を含む Plan

1. `Terraform` を `operation=plan`、`component=mypage` で実行し、Job Summary に出る対象環境・Terraform アドレス・削除件数を確認します（単独の `delete` のみ許可し、置き換えや削除保護付き資源は拒否します）。
2. 適用時は `operation=apply` に加えて `allow_mypage_deletions` をオンにします（既定はオフのため削除を含む Plan で停止します）。`component=all` で Core にも変更がある場合は Core Apply が MyPage の承認待ちより先に進むため、MyPage の削除だけを承認・適用するときは `component=mypage` を使います。
3. 同じ Run の **Review MyPage Terraform deletion Plan** が承認待ちになったら、依存する MyPage Plan の要約を確認して Actions の **Review deployments** で承認します。Apply は Plan 作成から 30 分以内に再生成し、State・コミット・Plan の HMAC 照合が一致した保存済み Plan のみ適用します（却下・未承認・期限切れ・照合不一致時は停止し、再試行は新しい Run を手動起動します）。

初回実行前にリポジトリオーナーが GitHub Settings → Environments で `mypage-dev-delete-approval`（本番有効化時は `mypage-prod-delete-approval`）を作成し、Required reviewers 登録・管理者バイパス無効化・Deployment branches 固定（DEV: `dev`、PROD: `main`）を設定してください。1 人運用の場合は自分を reviewer にして Prevent self-review をオフにします。Secrets やクラウド権限は置かず承認記録専用として使い、ワークフローが GitHub API でレビュールールと承認記録を確認します。DEV では、承認者がオーナー（不変の ID と login）であることも照合します（`Terraform DEV` で AI 用アカウントが起動した Run でも同じです。設定不備や API 障害、オーナー以外の承認では停止します）。

### 3.3 API と Maintenance Operator のイメージ分離

| 項目 | API | Maintenance Operator |
| --- | --- | --- |
| Dockerfile | `system/Dockerfile.mypage-api`（`./cmd/mypage-server` のみ） | `system/Dockerfile.mypage-maintenance-operator`（`./cmd/mypage-maintenance-operator` と `./cmd/mypage-metadata-cleanup` のみ。ENTRYPOINT は operator） |
| Artifact Registry | `mypage/mypage-api@sha256:...` | `mypage/mypage-maintenance-operator@sha256:...`（同じ `mypage` リポジトリの別パッケージ。既存の repository 単位の push 権限で対応可） |
| Deploy 対象 | Cloud Run Service `mypage-api` のみ | Operator イメージを使う Cloud Run Job（`mypage-maintenance-operator`・`mypage-metadata-cleanup`・`mypage-metadata-health`）のみ。3 つとも存在し設定が契約どおりであることを確かめてから、イメージが異なる Job だけを 1 つずつ更新する |
| Deployer identity | `mypage-backend-deploy`（Job 権限・maintenance SA `actAs` を削除） | 新設 `mypage-operator-deploy`（3 つの Job それぞれの `run.jobs.get/update` と、各 Job の runtime SA（maintenance・メタデータ削除）への `actAs` のみ。DEV の SA/WIF/Environment は [`operator_identity.py`](../../infra/mypage-platform/scripts/operator_identity.py)、Job IAM と `actAs` は両環境とも Terraform で作成） |
| Release record | `mypage-backend-release-record`（schema 4、API digest のみ） | `mypage-operator-release-record`（schema 2、Operator digest と Job ごとの旧イメージ・旧 generation・状態） |
| Terraform | Service イメージは `ignore_changes` | 3 つの Job イメージは `ignore_changes`（初回作成時だけ `runtime_settings.image_digest` の `mypage-api` イメージ） |

- 「API の更新で Job を変更しない」ことは、コード分岐だけでなく API deployer の IAM から Job 権限を外すことで強制しています。
- `core/mypage` の `MaintenanceControl` や Firestore スキーマを変える PR では、後方・前方互換を保つか API・Operator 両方のデプロイが必要であることを PR 説明に明記してください（平常時に同一 digest へは同期しません）。
- 旧 Backend release と Terraform 契約が Job イメージに `mypage-api` を要求していたため、#2 で「Backend release から Job 同期を外し Service のみ更新にする」「Terraform 契約と Operator 配備スクリプトで現在値として `mypage-api` と `mypage-maintenance-operator` の両方を許容する（当時の初回作成用 `maintenance_bootstrap_image_digest` は固定の旧 API イメージ）」の 2 点を済ませたうえで初回 Operator deploy を実施しました。現在、新しい環境では Job を `runtime_settings.image_digest` の API イメージで初回作成するため、旧パッケージの許容を外すと最初の Operator deploy が拒否されます（API イメージには Operator バイナリが無く、Operator 配備までは Job を実行できません）。
- API イメージから operator バイナリを外しても Job は配備済みの旧 digest（operator バイナリ入り）を参照し続けるため安全であり、#2 で同時に分離しました。旧 `mypage-backend-deploy` の Job binding と `actAs` は初回 Operator deploy 確認後に削除専用遷移で外しました（DEV は 2026-11-01 に完了し遷移コードは削除済み。今後の単独削除は 3.2 の手順で扱います）。

### 3.4 Rollback

- API / Operator は各 Deploy ワークフローの `mode=deploy-existing` で検証済み不変 digest と `source SHA` を指定します（パッケージ・Registry 存在・source SHA タグと digest の一致・現 HEAD の祖先チェックを通過した対象リソースのみ更新し、従来の `backend_release.py` の rollback 検査を流用しています）。
- Frontend は現行の Hosting release record に直前リリース・バージョンが保持されており、復旧方式（過去バージョンの再公開または過去コミットからの再ビルド）を Frontend 移行 PR で決定します。

### 3.5 Concurrency（同時実行制御）

GitHub Actions の concurrency group は 1 ジョブ 1 つのため、「Terraform は API・Operator 両方と排他、API と Operator は互いに独立」を group だけでは表せません。リソース所有権と競合の実害から、以下の最小限の排他を設定しています。

| Group | 対象操作 | 排他の理由 |
| --- | --- | --- |
| `gcp-terraform-authenticated-<target>` | Core Terraform plan / apply（reusable 内） | 同一 State・同一資源の保護 |
| `mypage-<env>-cloud-run` | 手動 `Terraform` / `Terraform DEV` Run 全体（Core / MyPage）、API deploy、Operator deploy | Terraform の refresh + PATCH が途中のイメージ更新を巻き戻すのを防ぐため（workflow ごとに 1 つの制限により Core のみの Run も含めて環境単位のロックとし、全操作の global lock にはしない） |
| `mypage-<env>-hosting` | Frontend deploy（`mypage-hosting-authenticated.yml`） | Hosting サイトのみ変更 |
| `aws-cdk-<env>` | AWS CDK diff / deploy（`aws-cdk-authenticated.yml`。DEV は `deploy-aws-cdk.yml` と `deploy-aws-cdk-dev.yml` の両方の Run が同じ group） | 同じ CloudFormation スタックへの変更を直列にする |
| `mypage-maintenance-<env>` | Maintenance mode 切替 | Firestore 制御文書のみ変更（Job 実行は開始時点定義を使うため Operator deploy と排他しない） |
| `terraform-pr-plan-<pr>`<br>（reusable 内 `gcp-terraform-pr-plan-<pr>` / `mypage-pr-plan-<pr>`） | PR Plan（`cancel-in-progress: true`） | `-lock=false` の助言用であり、手動 Plan/Apply の group に入れず待たせない |

移行中は旧グループ `mypage-dev-runtime-change` に全参加者を入れていましたが、新経路へ揃った #7 で `mypage-dev-cloud-run`（本番は `mypage-prod-cloud-run`、旧 `gcp-infrastructure-production`）と `mypage-dev-hosting`（旧 `mypage-dev-hosting-release`）へ改名しました。新旧グループは互いに排他しないため、最終 PR 取り込み前に旧グループに実行中・待機中 Run がないことを確認します（4.2）。各デプロイスクリプトでも `resourceVersion` / `etag` / 再読み取りによる楽観的排他を維持し、競合時は自動再試行せず停止します。

### 3.6 Actions の実行保護（オーナー設定）

GitHub Settings → Actions → Policies（2026-10-31 オーナー設定。AWS CDK の 2 つは 2026-12-14 に追加）で、全ブランチのワークフローに対して起動者とイベントを制限しています。`gh api repos/kani3camp/youtube-study-space/actions/policies` で一覧（ID と名前）を取得し、ID ごとに `gh api repos/kani3camp/youtube-study-space/actions/policies/<policy_id>` で対象パス（`conditions`）と許可ルール（`rules`）を確認できます。

| Policy | 対象ワークフロー | 許可する actor / event |
| --- | --- | --- |
| Allow base image report `pull_request_target` | `base-image-update-report.yml` | owner と `dependabot[bot]` / `pull_request_target` |
| Restrict Terraform execution | `terraform.yml` | owner / `pull_request`・`workflow_dispatch` |
| Restrict manual MyPage operations | `deploy-mypage-api.yml`・`deploy-mypage-frontend.yml`・`deploy-mypage-maintenance.yml`・`mypage-maintenance.yml` | owner / `workflow_dispatch` |
| Restrict manual AWS CDK deploy | `deploy-aws-cdk.yml` | owner / `workflow_dispatch` |
| Protect authenticated reusable workflows | 資格情報を扱う reusable（`gcp-terraform-authenticated.yml`・`mypage-*-authenticated.yml`・`aws-cdk-authenticated.yml`） | owner / `workflow_call` |
| Block unregistered workflows | 除外リストにない全ワークフロー | なし（起動不可） |

この節でいう資格情報は、AWS / GCP への認証に使うアクセスキーやトークンを指します。GitHub Actions の DEV Environment にも保存済み Plan の照合鍵などの秘密を置くため、委任先が変更できる別ブランチ・PR への配布を、登録済みワークフローも含めて 3.2 と 4.6 の条件に従い保護します。

> [!IMPORTANT]
> 通常のワークフロー追加・改名では、オーナーが個別の実行保護を先に有効化して読み戻し、同じ PR のマージ前に「Block unregistered workflows」の除外リストへ登録します。削除・改名で旧パスを外すときは、他ブランチでの利用を確認し、全体ブロックを確認してから個別保護を外します。
>
> DEV 専用の `deploy-aws-cdk-dev.yml` と `terraform-dev.yml` は、例外として最終 PR を `dev` にマージした後に登録します。登録まで全体ブロックを維持します（`startup_failure`）。CDK は [有効にする手順](../../aws-cdk/README.md#有効にする手順オーナーdev-へのマージ後) に従い、DEV trust の読み戻し、caller と reusable の個別保護の確認、除外登録の順に進めます。Terraform は 4.6 に従い、オーナー限定保護の読み戻し、除外登録、DEV trust の読み戻しとオーナー確認、委任先の許可の順に進めます。いずれの入口も、委任先が変更できる ref のジョブへ 3.2 の Secret が配布されないことを確認してから開きます。
>
> ポリシーは認証なしの CI から読めないため、オーナーがポリシー名と ID を照合し、対象ツリーのルートで実行します。パイプを使うときは Bash の `set -o pipefail` などで API 側の終了も確認してください。
>
> 登録 checker は通常、全件登録済みで終了コード `0` です。DEV 専用入口が未登録であるべき段階では、対象ツリーに存在し、まだ登録しないパスだけを `--expect-unregistered .github/workflows/deploy-aws-cdk-dev.yml` または `--expect-unregistered .github/workflows/terraform-dev.yml` で指定します。両方あるときはオプションを繰り返します。終了コード `0` は、その時点で指定したパスだけが未登録という判定です。例えば CDK の登録後も Terraform の保留中は、全件検査は `1`、Terraform だけを指定した検査は `0` になります。CDK の登録後の検査にもこの判定を使います。
>
> 予定外の未登録、予定より早い登録、指定パスがツリーにない場合は終了コード `1`、JSON の読み取りやポリシーの検証に失敗すると `2` です。除外リストや `--expect-unregistered` に空文字・空白だけ・前後に空白のある項目がある場合も `2` です。除外リストにだけあるパスは他ブランチ用の場合があるため情報表示します。API と checker の両方の成功を確認し、予定外の差分や取得失敗があれば次へ進まず調査します。予定された未登録を解消するためだけに登録を早めないでください。checker が照合するのは除外リストです。全体ブロックと個別保護が実際に効くことは、`enforcement`・対象パス・actor・event・重複するルールを管理設定の読み戻しで確認します。
>
> ```bash
> gh api repos/kani3camp/youtube-study-space/actions/policies/10289 \
>   | python3 .github/scripts/check_workflow_policy_registration.py
> ```

AWS CDK の DEV 専用の入口（`deploy-aws-cdk-dev.yml`）は上表に含まれず、オーナーが [aws-cdk/README の有効にする手順](../../aws-cdk/README.md#有効にする手順オーナーdev-へのマージ後) で登録するまで `startup_failure` で起動しません（入口と `aws-cdk-authenticated.yml` に AI 用アカウントを許すポリシーの分け方も同じ手順にあります）。

これにより協力者や外部 PR が新しいワークフローを追加して起動することや、制限対象をオーナー以外が起動することを防げます。既存 `ci.yml` などの書き換え自体は防げませんが、その場合も DEV Environment の Secret に資格情報はなく、クラウド資格情報は trust の actor 検査で取得できません（3.2）。なお参照されていても呼ばれない reusable（`main` の `ci.yml` が参照する撤去済み `gcp-user-activity-schema-audit.yml`）は起動の妨げになりません。

### 3.7 デプロイ経路の変更の目印（Deploy Path Guard）

`dev` は必須承認数 0 で、GitHub のルールセットがオーナーの Approve を強制するのは `.github/CODEOWNERS` に一致するパスだけです。そこで、デプロイ経路に関わるファイルを変更した PR を CI でも目立たせて、見落としを防ぎます。**このガードはマージを止めません。**

これとは別に、[`.github/CODEOWNERS`](../../.github/CODEOWNERS) は、[`AGENTS.md`](../../AGENTS.md) の Merge boundary のオーナーの Approve が要るカテゴリのうち、エージェントの指示、CI/CD・インフラ・配備、認可・セキュリティルール、削除の専用実装と文書のパスをオーナーに割り当てます。GitHub がオーナーの Approve までマージを止めるのは、ルールセットで `require_code_owner_review` を有効にした対象ブランチだけです。

- **仕組み**: `ci.yml` の `Deploy Path Guard` ジョブが PR の差分（`base...head`、改名は元のパスも対象）を [`deploy-paths.json`](../../.github/scripts/deploy-paths.json) と照らし合わせ、該当すれば次を出します。判定は [`deploy_path_guard.py`](../../.github/scripts/deploy_path_guard.py) が行い、[`test_ci_deploy_path_guard.py`](../../.github/scripts/test_ci_deploy_path_guard.py) で検証しています。
  - warning アノテーション（全体で 1 件と、ファイルごとに最大 9 件。ファイルごとのものは PR の「Files changed」にも表示されます）
  - ジョブサマリー（区分ごとの件数とマージ前の確認事項を先に出し、続けて変更ファイルの一覧を出します。GitHub のサマリーは 1 MiB を超えると表示されないため、一覧は UTF-8 で 512 KiB に収まる分だけ出し、省略した件数を書きます）
  - `deploy-path` ラベル（同じリポジトリの PR だけ。差分が対象から外れたら外します）
- **権限**: 判定ジョブは `contents: read` だけで動きます。ラベルの付け外しは別ジョブ `Deploy Path Label` で行い、そのジョブだけが `pull-requests: write` を持ち、コードを checkout しません。フォークの PR ではトークンが読み取り専用のため、ラベルのジョブを実行しません。
- **ラベルの更新条件**: 書き込む直前に API で PR の現在の head SHA・base の ref と SHA を取得し、判定したときの値と一致するときだけ書き込みます。古い Run を再実行しても、古い判定でラベルが付き直したり外れたりしません。付けるか外すかは、イベント時点ではなく現在のラベル一覧で決めます。
- **CI Gate との関係**: 判定ジョブ自体が失敗したとき（一覧の JSON が壊れている、差分を取れないなど）は `CI Gate` を失敗させます。仕組みが壊れたまま警告が出なくなるのを防ぐためです。ラベルのジョブは補助なので `CI Gate` の依存に入れず（[`check-ci-results.py`](../../.github/scripts/check-ci-results.py) の `ADVISORY`）、失敗・キャンセル・タイムアウトしてもマージを妨げません。確実に出る目印は警告とジョブサマリーです。
- **一覧を絞る変更**: PR 側と基準ブランチ側の一覧を合わせて判定するため、一覧から対象を外す変更を同じ PR に含めても、基準ブランチの一覧に載っているファイルは警告されます。

#### 対象のパス

| 区分 | パス | 対象にする理由 |
| --- | --- | --- |
| AWS CDK の認証付きワークフローと事前検査 | `.github/workflows/deploy-aws-cdk.yml`、`.github/workflows/deploy-aws-cdk-dev.yml`、`.github/workflows/aws-cdk-authenticated.yml`、`.github/workflows/ci-infra.yml`、`.github/scripts/aws_cdk_deploy.py`、`.github/scripts/test_ci_aws_cdk_deploy.py` | AWS 資格情報を取得する経路と、資格情報の取得前に同じ Run で動く検査（`ci-infra.yml`）、その境界を固定するテストです。DEV の CDK 実行ロールは当面、管理者権限を持ちます（縮小は [Issue #1740](https://github.com/kani3camp/youtube-study-space/issues/1740)。本番は専用制限実行ロール + `diff`/`deploy` 分離で実装済み）。本番の実行ロールに必要な権限は合成したテンプレートから求め、ポリシーとの過不足を `aws-cdk` の CI テストで検出します（[実行ロールの権限を変えるとき](../../aws-cdk/README.md#実行ロールの権限を変えるとき)）。 |
| AWS CDK のアプリ・デプロイ先・依存 | `aws-cdk/**` | 管理者権限で synth / deploy されるコード、デプロイ先の正本（`deploy/github-deploy-targets.json`）、依存（`package.json`・`pnpm-lock.yaml`）です。テストは OIDC trust を固定する契約、README は境界と手順の正本のため、一部を除外せず全体を対象にします（除外の一覧を保守すると、新しいファイルの漏れが起きやすいためです）。 |
| AWS CDK のデプロイで使う実行環境とイメージ定義 | `.node-version`、`system/Dockerfile.lambda`、`system/Dockerfile.fargate`、`system/.dockerignore` | CDK デプロイのジョブ（AWS 資格情報あり）が使う Node.js のバージョンと、そのジョブでビルドするイメージの定義です。`system/` のアプリケーションコードは対象外です。 |
| デプロイ経路の目印の仕組み | `.github/scripts/deploy-paths.json`、`.github/scripts/deploy_path_guard.py`、`.github/scripts/test_ci_deploy_path_guard.py`、`.github/scripts/check-ci-results.py`、`.github/workflows/ci.yml` | 仕組みを弱める・無効にする変更を検知するためです。 |
| そのほかの資格情報・書き込み権限を使うワークフロー | `.github/workflows/deploy-*.yml`、`.github/workflows/*-authenticated.yml`、`.github/workflows/terraform.yml`、`.github/workflows/terraform-dev.yml`、`.github/workflows/mypage-maintenance.yml` | MyPage・GCP Terraform・ドキュメント公開のワークフロー定義だけを対象にします。これらが呼ぶスクリプト（`infra/**` など）は数が多く、網羅を機械的に保証できないため対象外です。 |

ワークフローのパスは、表の `.yml` に加えて同じ名前の `.yaml` も対象です。一覧に入れる条件はテストで固定しています。`id-token: write` または Environment を使うワークフローはすべて対象であること、`deploy-aws-cdk.yml`・`deploy-aws-cdk-dev.yml` から呼ばれるローカルの reusable workflow・composite action・`.github/scripts/` のスクリプトが CDK の区分に入っていることを検査します。資格情報を使うワークフローやスクリプトを追加したら、同じ PR で `deploy-paths.json` を更新してください。

#### 警告が出たときにオーナーが確認すること

ジョブサマリーにも同じ内容が出ます。

なお、警告が出ていても出ていなくても、`ci.yml`・判定スクリプト（`deploy_path_guard.py`）・対象パスの一覧（`deploy-paths.json`）の差分は必ず確認してください。判定の処理そのものが PR の変更対象になりうるためです。

1. 変更が PR の目的に必要な範囲に収まっていて、説明のないデプロイ経路の変更がないこと。
2. 資格情報・権限・デプロイ先が広がっていないこと（OIDC trust、`permissions`、Environment、`aws-cdk/deploy/github-deploy-targets.json`、IAM）。
3. 資格情報を取得する前の検査やテストが弱められていないこと（`if` 条件、`continue-on-error`、テストの削除や緩和）。
4. 依存の追加・更新は、出所と差分が妥当であること（`package.json`・ロックファイル）。
5. この目印の仕組みを変えている場合は、検知の範囲が狭まっていないこと。

#### 限界

- `pull_request` のワークフローは PR 側の定義で動きます。そのため、`ci.yml` から判定ジョブを消した PR には、その PR 自体に警告が出ません。`pull_request_target` や新しいワークフローを使わない方針のため、これは防げません。Checks に `Deploy Path Guard` がない PR は、この状態を疑ってください。
- 判定はファイルのパスだけで行い、内容は読みません。対象外のファイルからデプロイ経路に影響する変更（例: CDK が読み込む `system/` のコード）は警告されません。
- `workflow_dispatch` など PR 以外の実行では判定しません。

### 3.8 利用ガイドの公開（deploy-docs.yml）

利用ガイドは、GitHub Pages の **Source = GitHub Actions** で公開します（`gh-pages` ブランチへの push は使いません）。`deploy-docs.yml` は 2 ジョブに分かれています。

| ジョブ | 権限 | 役割 |
| --- | --- | --- |
| `build` | `contents: read`、checkout は `persist-credentials: false` | 依存導入と `pnpm build`、`docs-site/build` を Pages 成果物（保持 1 日、隠しファイル込み）として保存 |
| `deploy` | `pages: write`、`id-token: write`（`contents` なし） | Environment `github-pages` で成果物を公開するだけ。checkout・依存導入・ビルドはしない |

必要な GitHub 側の設定（オーナー作業）:

- Settings → Pages → Build and deployment → Source を **GitHub Actions** にする。
- Settings → Environments → `github-pages` の Deployment branches は `main` だけにする（`release` ブランチは存在せず、`dev`・`docusaurus`・`gh-pages` は公開に使わない）。
- Settings → Actions → General の OIDC の `sub` の設定（`environment` を含む）は変えない。AWS / GCP の信頼条件の前提です。`deploy` は Environment を持つため、この設定でもトークンを取得できます。旧方式（Source = Deploy from a branch）では GitHub が自動で動かす `pages-build-deployment` の build ジョブに Environment がなく、`the claim 'environment' cannot be null or empty` で失敗していました。

緑の Run は公開完了の証拠になりません。`deploy` ジョブの Environment URL（`https://kani3camp.github.io/youtube-study-space/`）を開き、変更した内容が表示されることを確かめてください（`Last-Modified` は補助に使います）。`deploy` が手順を1つも出さずに失敗したときは、Environment の許可ブランチに `main` があるかを先に見ます。成果物は 1 日で消えるため、やり直しは Run の再実行ではなく `main` での `workflow_dispatch` で行います。

---

## 4. 移行計画と実施記録

作業用統合ブランチ `integration/ci-usecase-redesign-20261030`（base: `integration/mypage-canon-20261006`）に PR #1〜#8 を積み、最終 PR #9 で `integration/mypage-canon-20261006` へ統合しました（`dev` へは直接マージしません）。統合ブランチの ref はどの trust（GCP WIF / AWS role / GitHub Environment）にも含まれないため、実環境での有効化は最終 PR 取り込みとオーナーの trust 更新後になります。本番 Core Terraform は `main` から実行するため影響を受けません。

### 4.1 PR の積み順とオーナー作業一覧

| # | PR 内容 | 主なコード変更 | 取り込み後のオーナー作業（リポジトリ外） |
| --- | --- | --- | --- |
| 1 | 棚卸し・目標設計（本書） | — | なし |
| 2 | API / Operator イメージ分離 | Dockerfile 分離、Backend から Job 同期撤去、`deploy-mypage-maintenance.yml` 追加、両パッケージ許容 | `operator_identity.py --apply`、Terraform Apply、foundation WIF へ `deploy-mypage-maintenance.yml` 追加、初回 Operator deploy |
| 3 | API / Frontend Deploy ワークフロー | `deploy-mypage-api.yml` / `deploy-mypage-frontend.yml` 新設、router と push 自動 CD 撤去 | Backend / Hosting / foundation image-build の WIF condition 更新、Backend から `push` 削除 |
| 4 | `terraform.yml` 統合 | 手動 Plan/Apply と `component` 入力統合、旧操作/infra ワークフロー撤去（`migration` / `e2e` mode は後続 #1521 で撤去） | 4.3 の trust 更新、`terraform-prod-apply` へ required reviewers 設定 |
| 5 | PR Plan | `terraform.yml` の `pull_request` Plan（DEV 手動 Plan と identity 共通化、当初の専用ワークフローと identity は統合・撤去） | 4.4 の trust 更新と旧 PR Plan 用資源の撤去 |
| 6 | Maintenance mode の reusable 化 | 認証ジョブを `mypage-maintenance-authenticated.yml` へ分離、`checkout` SHA 固定、認証前の actor / ref / caller 検査追加 | Environment `mypage-maintenance-development` へ `MYPAGE_MAINTENANCE_WIF_PROVIDER` 設定（2.4 の `google.subject` 修正適用が先。production は Environment 作成から） |
| 7 | `ci.yml` 最終整理 | concurrency group 改名、共有ロックの契約テスト、文書整合 | 移行・検証済み DEV identity から旧 `ci.yml` claim を削除 |
| 8 | schema audit 撤去（オーナー判断） | `gcp-user-activity-schema-audit.yml`・`ci-operations.yml` 等を撤去（履歴 adoption テストは `test_user_activity_history_preparation.py` へ分離） | Environment `gcp-dev-user-activity-schema-audit` と secret の削除（任意） |
| 9 | 作業用統合ブランチ → `integration/mypage-canon-20261006` | — | 4.2 の順序で適用 |

※各最上位ワークフローは [`test_ci_workflows.py`](../../.github/scripts/test_ci_workflows.py)・[`test_ci_deploy_workflows.py`](../../.github/scripts/test_ci_deploy_workflows.py) および actionlint の対象に登録し、資格情報ジョブが reusable 外にないこと（#6 で例外ゼロ化）や `!cancelled()` 条件（`always()` 禁止）をテストで検証しています。また PR 説明には「旧経路が有効か」「新経路がまだ無効か」を明記します。

### 4.2 最終 PR 取り込み後の実施順序（オーナー）

1. 取り込み前に、旧 concurrency group（`mypage-dev-runtime-change`、`mypage-dev-hosting-release`、`gcp-infrastructure-production`）に実行中・待機中の Run がないことを確認します。
2. 各 PR の「取り込み後のオーナー作業」を実施し、新しい `workflow_ref` / `job_workflow_ref` を trust に追加します。
3. 新経路を実 Run で 1 回ずつ検証します（Terraform 手動 Plan → API deploy → Frontend deploy → Operator deploy → Maintenance mode `enabled=false`）。
4. 初回 Operator deploy で Job が `mypage-maintenance-operator` パッケージへ移ったことを確認したあと、旧 `mypage-backend-deploy` の Job binding と maintenance runtime SA の `actAs` を削除専用の契約遷移で外します。DEV は 2026-11-01 に実施済み（#1533）で、[run 41260474728](https://github.com/kani3camp/youtube-study-space/actions/runs/41260474728) にて 2 つの binding を削除し、Job の `mypageMaintenanceImageRelease` と maintenance runtime SA の `roles/iam.serviceAccountUser` がどちらも `mypage-operator-deploy` のみになったことを読み戻し確認しました（Job 実行用の `mypage-maintenance-invoker` の binding は別に残ります）。なお MyPage の Apply SA は通常読み取り権限のみのため、Apply 中だけオーナーが 1 時間で切れる一時 custom role（Job と SA の `getIamPolicy` / `setIamPolicy`）を付与し、Apply 後に binding とロールを削除して 0 件を読み戻しています。旧 `mypage-api` パッケージの現在値としての許容は初回作成要件（3.3）のため維持します。
5. 移行・検証済みの DEV identity の trust から旧 `ci.yml` claim を削除します（2026-11-01 実施済み）。Core（GCP `terraform-normal`、AWS `terraform-dev-plan` / `-apply`）、MyPage backend / hosting（GCP）、AWS `mypage-dev-apply` から `ci.yml` を外して読み戻し確認を完了し、本番 Core も v4.34.0 の後に `terraform.yml` だけへ限定しました（4.3）。旧移行用の `terraform-ci` pool の provider は DEV・本番とも無効化し、旧 Secret `GCP_TERRAFORM_WIF_PROVIDER` / `GCP_TERRAFORM_SERVICE_ACCOUNT` を 4 つの Environment から削除しました（pool と旧移行用 SA `terraform-*-plan` / `-apply` の削除は無効化後に別途実施。schema audit のクラウド側 trust は監査後に撤回済み）。
6. Maintenance WIF provider（Terraform 管理）を、provider 更新だけを許す専用遷移で修正し、`google.subject` を 127 バイト以内の値へ変更すること（必須、2.4 参照）と condition への `job_workflow_ref == mypage-maintenance-authenticated.yml@<ref>` 追加（hardening）を同時に適用します（コードは修正済み。一時的な provider 更新権限での DEV Apply 完了まで Set Maintenance Mode は認証できません）。
7. #1236 を `dev` に取り込んだ後、MyPage の DEV 固定 ref（`infra/mypage-platform/scripts/foundation_contract.py` の `development` `ref`、`.github/workflows/mypage-maintenance-authenticated.yml` の事前検査 `ref`、`infra/mypage-platform/modules/runtime/main.tf` の `maintenance_ref`、`deploy-mypage-api.yml` / `deploy-mypage-frontend.yml` / `deploy-mypage-maintenance.yml` の `select` ジョブ）を `refs/heads/dev` へ移します（#1637）。クラウド側の信頼条件はコードの取り込み後にオーナーが切り替えます。対象は foundation / backend / hosting / operator / maintenance の GCP WIF condition、AWS role `youtube-study-space-mypage-dev-plan` / `-apply`、Environment `mypage-dev-delete-approval` の Deployment branches です。DEV の Plan 契約は maintenance provider の condition と `maintenance_workload_identity`（`mypage-maintenance-invoker` SA の `roles/iam.workloadIdentityUser`）の member が `refs/heads/dev` を指すことを要求し、既存資源の更新・置換と State の drift を受け付けません。そのため次の DEV MyPage Plan（PR Plan を含む）より前に、provider の condition と実バインディングを切り替え、`maintenance_workload_identity` の State を新しい member に合わせて（`state rm` と `import`）no-op にします。切り替えの記録は #1637 に残します。`terraform.yml` の `select` は実行 ref と固定 ref を比較し、固定 ref 以外から実行した場合は `component=all` で MyPage をスキップして Core のみ実行し、`component=mypage` は理由を表示して停止します（切り替え前に `dev` から Core だけを実行する場合は `component=core` を使います）。

### 4.3 Terraform の trust 更新（#4）

`ci.yml` から `terraform.yml` へ caller を置き換えた手順の記録です。MyPage の行を今後再実行する（復旧する）ときは、当時の委任のない出力ではなく、現在の委任の有無を保つ [MyPage 基盤の手順](../../infra/mypage-platform/README.md) の `keep` を使います。

| 対象 | 方法 |
| --- | --- |
| Core DEV GCP WIF（`terraform-normal` pool） | [`bootstrap_normal_ops.py`](../../infra/gcp/scripts/bootstrap_normal_ops.py) を再実行（既存 provider を `update-oidc` で更新し readback） |
| Core DEV AWS State role（`youtube-study-space-terraform-dev-plan` / `-apply`） | trust policy の `StringLike` `sub` の `workflow_ref` を置き換え、[`enable_normal_integration.py`](../../infra/gcp/scripts/enable_normal_integration.py) `--verify-aws` で readback |
| MyPage DEV foundation GCP WIF（`mypage-foundation` pool） | MyPage の condition で置き換え（再実行・復旧は `foundation_trust.py provider-condition keep` の出力。現在の condition の読み取りに成功したときだけ出る） |
| MyPage DEV AWS State role | MyPage の trust（`sub` の caller が `terraform.yml`）で置き換え（再実行・復旧は `foundation_trust.py trust-policy <account> plan keep` / `... apply keep` の出力） |
| Core PROD（`main` 取り込み時） | 本番の無停止移行として、(1) `ci.yml` と `terraform.yml` の両方を許可する dual 設定 → (2) `main` 取込 → (3) `main` から本番 Plan 確認 → (4) [`bootstrap_production_normal_ops.py`](../../infra/gcp/scripts/bootstrap_production_normal_ops.py) と [`production_backend_packet.py`](../../infra/gcp/scripts/production_backend_packet.py) で `terraform.yml` だけへ限定（AWS の `aud`・`actor_id` は保持）。v4.34.0 / #1545 で 2026-11-01 に実施済み（dual で [run 41283573872](https://github.com/kani3camp/youtube-study-space/actions/runs/41283573872)、限定後に [run 41283884680](https://github.com/kani3camp/youtube-study-space/actions/runs/41283884680) のどちらも差分なしで成功） |

### 4.4 PR Plan の統合（#5、2026-10-31 状況）

PR Plan を DEV 手動 Plan に統合する #1527 の取り込み後、以下の順で更新します（順序を逆にすると PR Plan が通らないまま制限だけが外れます）。撤去以外の 5 行は実施・readback 済み（DEV の 7 Environment は `No restriction`、PROD は変更なし）で、新経路の PR Plan は [run 41205098180](https://github.com/kani3camp/youtube-study-space/actions/runs/41205098180)（#1528）にて MyPage が plan contract（26 資源・作成 0）まで成功しました。Core は認証・State 読み取り・native Plan まで成功後に `plan-validation` の `resource-contract` で停止しましたが、DEV State に #1467 の Auth 資源が適用済みで統合ブランチの HCL になかったためであり（その後 #1532 で解消し run 41226105756 で差分なし）、経路の問題ではありません。旧 PR Plan 用資源（`terraform-*-pr-plan` / `mypage-dev-pr-plan`、SA、WIF pool/provider `terraform-pr-plan`・`mypage-foundation/github-pr-plan`、AWS role）は対象一覧と現物を照合し、残存がないことを確認して [Issue #1562](https://github.com/kani3camp/youtube-study-space/issues/1562) に記録してください。

| 対象 | 方法 |
| --- | --- |
| Core DEV GCP WIF（`terraform-normal` pool） | `bootstrap_normal_ops.OWNER_CONDITION`（当時は委任の節なし）で `update-oidc` を実行し、`enable_normal_integration.py --verify-gcp` で readback（2026-11-01 に移行用 `ci.yml` を削除済み、監査も `ci.yml` を拒否） |
| Core DEV AWS State role（`youtube-study-space-terraform-dev-plan`） | trust の `StringLike` `sub` に `enable_normal_integration.custom_subject('plan', 'refs/pull/*/merge', event_name='pull_request')` を追加し、`--verify-aws` で readback（Apply role は無変更） |
| MyPage DEV foundation GCP WIF（`mypage-foundation` / `github-actions`） | PR Plan を許す MyPage の condition で置換（実施済み。再実行・復旧は `foundation_trust.py provider-condition keep` の出力） |
| MyPage DEV AWS Plan role | PR Plan を許す MyPage の trust で置換（実施済み。再実行・復旧は `foundation_trust.py trust-policy <account> plan keep` の出力） |
| DEV Environment | `enable_normal_integration.py --apply`（Core 2 環境）と GitHub Settings（`mypage-dev-*`）で branch 制限を `No restriction` に変更（PROD は無変更） |
| 撤去 | 旧 PR Plan 用 Environment・SA・WIF pool / provider・AWS role を削除し現物照合 |

### 4.5 PR Plan の再実行を有効にする（owner）

コード変更だけでは既存 GCP WIF の初回限定条件は変わりません。統合ブランチ取り込み後、認証済み管理端末から DEV の 2 つの provider condition を更新してください（AWS trust・権限・SA・PROD は変更せず、手動 dispatch の初回限定条件も維持します）。

Core と MyPage の condition は、どちらもオーナーだけの値（Core は `bootstrap_normal_ops.OWNER_CONDITION`、MyPage は `MYPAGE_TARGET=development` の `foundation_trust.py provider-condition owner-only`。どちらも #1873 以前と同じ）と、4.6 の委任の節を加えた値（`DELEGATED_CONDITION` / `provider-condition delegated`）の 2 つです。スクリプトは委任の扱い `WIF_DELEGATION` の明示を求め（省略や未知の値では何も読まずに止まります）、同じ扱いを両 provider に使います。`keep` は両 provider の現在の委任の有無をそれぞれ保ち、オーナー経路の復旧で委任の節を加えることも、有効な委任を外すこともありません。委任を加えるのは 4.6 の手順 2（`delegated`）、外すのは 4.6 の停止（`owner-only`）だけです。予定の 2 つと一致せず委任の痕跡（`terraform-dev.yml` や委任先の ID・login）を含む condition が一つでもあると、`keep` ではどちらも更新せずに止まるため、`owner-only` か `delegated` を明示します。

**同時更新禁止。** 最初の読み取りから更新後の照合が完了するまで、別の担当者やジョブが Core・MyPage のどちらの provider も更新しないよう、事前に作業時間を調整して自動更新を止めます。再読取による一致確認はロックではなく、判定後の変更を `update-oidc` が上書きすると、委任の停止を取り消したり、必要な委任を失ったりするおそれがあります。競合が疑われる場合は後続の更新を止め、他の更新が終了してから両方の現在値と委任の意図を確認し直します。

スクリプトは、両 provider の読み取り（`describe`）と更新後の値の判定（Core は `desired_condition`、MyPage は `foundation_trust.py provider-condition <扱い>`）を、最初の更新より前にすべて済ませます。判定には、このスクリプトが読んだ値だけを使います。MyPage の `keep` では `foundation_trust.py` が provider を読み直すため、このスクリプトが読んだ値を `--expect-current-stdin` で渡し、読み直した値と 1 文字も違わないときだけ候補を受け取ります。2 回の取得の間に値が変わった場合（オーナーだけの値と委任の値の入れ替わりや、委任の痕跡を含む未知の値からの変化など）は、どちらから作った候補も使わず、両 provider とも更新せずに止まります。読み取りや判定が一つでも失敗した場合（非 0 の終了。途中まで出力していても使いません）、condition が欠落・空・空白の場合（既存の provider を未作成とは扱いません）、判定できない場合は、どちらも更新せずに `nothing was updated` で止まります。更新するのは予定の値と現在値が異なる provider だけで、`update-oidc` は condition だけを変えます（attribute mapping・SA の権限・AWS trust・PROD は変えません）。

```bash
# リポジトリルートで実行: 両 provider を読んで更新後の値を先に決め、異なるものだけ更新して完全一致を読み戻す
# WIF_DELEGATION（必須）: keep（委任の有無を保つ）/ owner-only（4.6 の停止）/ delegated（4.6 の手順 2）
WIF_DELEGATION=keep python3 - <<'PY'
import json
import os
import subprocess
import sys

sys.path.insert(0, 'infra/gcp/scripts')
import bootstrap_normal_ops as core

project = 'test-youtube-study-space'
pools = ('terraform-normal', 'mypage-foundation')
mode = os.environ.get('WIF_DELEGATION')
if mode not in core.MODES:
    raise SystemExit('WIF_DELEGATION must be keep, owner-only or delegated; nothing was updated')
command = ['gcloud', 'iam', 'workload-identity-pools', 'providers']
mypage = [sys.executable, 'infra/mypage-platform/scripts/foundation_trust.py', 'provider-condition']
mypage_env = os.environ | {'MYPAGE_TARGET': 'development'}
failures = (subprocess.CalledProcessError, OSError, ValueError)


def scope(pool):
    return ['github-actions', '--project=' + project, '--location=global', '--workload-identity-pool=' + pool]


def nonempty(value, what):
    if not value.strip():
        raise ValueError('empty ' + what)
    return value


def describe(pool):
    # check_output: a non-zero exit discards any partial output. A missing or blank condition is a failed read.
    # The condition is kept exactly as read, so that a second read can be compared with it character for character.
    provider = json.loads(subprocess.check_output([*command, 'describe', *scope(pool), '--format=json'], text=True))
    condition = provider.get('attributeCondition') if isinstance(provider, dict) else None
    return nonempty(condition if isinstance(condition, str) else '', pool + ' condition')


def planned(pool, current, wanted):
    if pool == 'terraform-normal':
        return core.desired_condition(current, wanted)
    # owner-only / delegated only print the candidate. keep reads the provider again and prints a candidate only
    # when that read equals the value read here (current); a different second read fails, so nothing is updated.
    keep = wanted == 'keep'
    output = subprocess.check_output([*mypage, wanted, *(['--expect-current-stdin'] if keep else [])],
                                     input=current if keep else '', text=True, env=mypage_env)
    return nonempty(output, 'MyPage provider-condition ' + wanted).strip()


# 1. Read both and decide every value before any update.
try:
    before = {pool: describe(pool) for pool in pools}
    desired = {pool: planned(pool, before[pool], mode) for pool in pools}
    known = {pool: {planned(pool, None, name): name for name in ('owner-only', 'delegated')} for pool in pools}
except failures as error:
    raise SystemExit('WIF condition not decided (' + type(error).__name__ + '); nothing was updated')


def dev_caller(pool, actual):
    return {'delegated': 'present', 'owner-only': 'absent'}.get(known[pool].get(actual), 'unknown')


def report(pool):
    try:
        actual = describe(pool)
    except failures:
        return pool + ': now=unreadable; dev_caller=unknown'
    names = [name for name, value in (('before', before[pool]), ('planned', desired[pool])) if actual == value]
    return pool + ': now=' + ('+'.join(names) or 'other') + '; dev_caller=' + dev_caller(pool, actual)


# 2. Update only what differs, then read each back.
for pool in pools:
    try:
        if desired[pool] != before[pool]:
            subprocess.run([*command, 'update-oidc', *scope(pool), '--attribute-condition=' + desired[pool], '--quiet'], check=True)
        actual = describe(pool)
    except failures as error:
        actual, reason = None, type(error).__name__
    else:
        reason = 'readback mismatch'
    if actual != desired[pool]:
        print('WIF condition update stopped at ' + pool + ' (' + reason + '); re-read both providers:', file=sys.stderr)
        for each in pools:
            print('  ' + report(each), file=sys.stderr)
        raise SystemExit('do not continue; see 4.5「途中で止まったとき」')
    unchanged = ' (unchanged)' if actual == before[pool] else ''
    print(pool + ': condition readback PASS' + unchanged + '; dev_caller=' + dev_caller(pool, actual))
PY
```

**途中で止まったとき。** 更新を始めた後に止まった場合（2 件目の `update-oidc` の失敗や、読み戻しの不一致）、スクリプトは両 provider を読み直し、それぞれの現在値が変更前（`before`）・予定（`planned`）・それ以外（`other`）・読めない（`unreadable`）のどれかと、委任の節の有無（`dev_caller`）を表示して止まります。`update-oidc` が失敗を返しても反映済みのことがあるため、この表示（または同じ `describe`）で判断します。両方が `PASS` になるまで、4.6 の後続（AWS State role・ポリシーの変更）にも PR Plan の再実行確認にも進みません。

- 原因を解消したら、同じ `WIF_DELEGATION` で再実行します。判定は現在値からやり直し、予定どおりの provider は更新しません（`keep` で反映済みの Core も同じ値のまま）。
- 4.6 の手順 2（`delegated`）を取りやめる場合は、`WIF_DELEGATION=owner-only` で Terraform 用の両方をオーナーだけの値に戻します（手順 2 の前に両方がオーナーだけの値であることを確かめているため、変更前と同じになります）。読取用を含む全件の確認と撤回は 4.6 に従います。
- 停止（`owner-only`）が途中で止まった場合は、4.6 の停止のとおり caller と reusable のポリシーから `chee-su` を外し済みであることを確かめてから、同じ `owner-only` で再実行します。
- `other` や `unreadable` が残る場合は、控えておいた変更前の定義と突き合わせて予定外の変更の原因を調べ、決まるまで更新しません。

`bootstrap_normal_ops.py` の再実行も、既定で Core の委任の有無を保ちます（`--wif-delegation=owner-only` で外す。加える指定はありません）。

更新後、オーナーが起動した PR の Terraform Run を write 権限保持者が再実行し、Core・MyPage 両方で OIDC 検証と native Plan が通ることを確認してください（既存 Run の再実行は以前の SHA の workflow/controller を使うため、修正前に作られた Run は対象外です。更新前の WIF は再実行を拒否するため、コードやテストの成功だけで実環境の有効化済みとは扱いません。PR の結果は引き続き助言とし、Apply では別途 fresh Plan を作ります）。

### 4.6 DEV 専用の Terraform 入口を有効にする（owner）

`terraform-dev.yml` を委任先（AI 用アカウント `chee-su`）から使えるようにする手順です（[#1873](https://github.com/kani3camp/youtube-study-space/issues/1873)）。Core と MyPage のコードが両方 `dev` に入った後、同じ `dev` の SHA を使います。手動入口がデフォルトブランチからも認識されることを確認します。

**有効化の前提。** [非公開入力の移行手順](../../infra/gcp/docs/terraform-private-inputs.md)に従い、DEV Core・MyPage の両方を `secret-manager` に切り替え、`terraform-dev-plan` / `terraform-dev-apply` / `mypage-dev-plan` / `mypage-dev-apply` の旧 Secret を撤去します。repository・organization に同名の秘密が残らず、委任先が変更できる別ブランチ・PR のジョブから他の Environment の秘密（`GCP_TERRAFORM_MANAGED_INPUTS_JSON` 内の `plan_integrity_key` や `MYPAGE_PLAN_HMAC_KEY` など）にも到達できないことも、登録範囲・[Environment の配布条件](https://docs.github.com/en/actions/concepts/workflows-and-actions/deployment-environments)・起動可能な workflow から確認します。値は表示せず、設定と拒否の根拠だけを記録します。確認が済むまで CDK を含む Actions の許可・クラウド trust を委任先に開きません。正規入口の preflight や WIF / STS の拒否だけでは GitHub の Secret 配布を防げません。

オーナーの既存の非 `main` ブランチからの Core 手動実行、Core / MyPage のオーナー PR Plan、MyPage の既存手動実行・image build の条件を維持します。共有 Environment を一律に `dev` に制限すると、既存の実行元 ref や `refs/pull/<n>/merge` を使う経路が止まります。保護を確認できない間は、新入口を未登録のまま全体ブロック下に置き、Terraform の委任用 trust の反映と委任先の許可を保留します。

1. **オーナー限定で登録**。対象ポリシーと DEV trust の変更前の定義を控えます。`terraform-dev.yml` の `workflow_dispatch` をオーナーだけに許す個別ポリシーを作り、対象パス・actor・event・`active` を読み戻します。その後に限り、`.github/workflows/terraform-dev.yml` を「Block unregistered workflows」の除外リストに追加します。除外リストを読み戻し、3.6 の checker から Terraform の未登録指定を外して照合します。`terraform.yml` の「Restrict Terraform execution」は維持します。
2. **GCP WIF 4 件**。同じ承認済みの `dev` SHA を使い、更新を直列化します。4.5 のスクリプトが扱うのは Terraform 用 2 件だけです。
   1. まず下表で全 4 件の現在値が owner-only と完全一致し、delegated 候補との差が委任の節だけであることを確認します。4.5 の keep も差異があれば更新し得るため、この照合後に限り 4.5 を `WIF_DELEGATION=keep` で実行し、`terraform-normal` と `mypage-foundation` がともに `PASS`・`dev_caller=absent` であることを確認します。読取用の `core-tf-inputs`（`core-dev`）と `mypage-tf-inputs`（`mypage-dev`）にはそれぞれ `python3 infra/gcp/scripts/bootstrap_private_inputs.py --target <対象> --check --delegation owner-only` を実行します。[非公開入力の手順](../../infra/gcp/docs/terraform-private-inputs.md)に沿ってオーナー確認も完了し、審査済みの付与（`roles/run.serviceAgent` など）があれば、確認・適用・復旧の毎回、対象ごとに `--reviewed-service-agent-grant <審査済みの組>` を組ごとに指定します。両方の PASS（終了 0、delegation=owner-only）と全 4 件の現在値・候補の照合が済むまで 1 件も更新しません。
   2. 4.5 を `WIF_DELEGATION=delegated` で実行し、両方の PASS・`dev_caller=present` と `python3 infra/gcp/scripts/enable_normal_integration.py --verify-gcp` の `dev_caller=present` を確認します。続いて読取用を core-dev、mypage-dev の順に、上のコマンドの `--check --delegation owner-only` を `--apply --delegation delegated` に替えて反映し、各回 `--check --delegation delegated` でも PASS・delegation=delegated を確認します。delegated は両 DEV の取得元が移行済みで、対象の API と既存 provider が揃い、危険な付与や未有効の固定版がなく、condition 更新だけで済む場合に限り書き込めます。4 件すべての読み戻しが候補と一致してから手順 3 へ進みます。
   3. **途中失敗・取りやめ**。非 0（STOP・PARTIAL・NOT READY、PENDING の終了 2、BLOCKED の終了 3 を含む）、不一致、取りやめ時は後続を止め、下記の方法で未着手分を含む全 4 件を読み直します。失敗でも反映済みの場合があります。4.5 の診断に読取用は含まれません。各値を変更前・候補・その他・読取不能に分類し、その他・読取不能は上書きせずオーナーが調査します。再開は原因解消と前提の再確認後、読取用は現在値に対応するモードで再度 check して両方 PASS となり、全件が既知の値なら同じ候補で残りを反映し、全件を再照合します。取りやめや保護不備では以下の停止手順で反映済みの委任を撤回します。
3. **AWS State role 4 件**。最初の `aws iam update-assume-role-policy` より前に、4 件すべての現在の trust を読み、候補を生成して差分を確かめます。Core の `youtube-study-space-terraform-dev-plan` / `-apply` は `python3 infra/gcp/scripts/enable_normal_integration.py --print-aws-trust plan|apply`、MyPage の `youtube-study-space-mypage-dev-plan` / `-apply` は [MyPage 基盤の手順](../../infra/mypage-platform/README.md) の `trust-policy <AWS アカウント ID> plan|apply delegated`（DEV は委任の扱いの明示が必須）で候補を生成し、Core は変更前に `--verify-aws` で `dev_caller=plan=absent,apply=absent`、MyPage は現在の trust が同じコマンドの `owner-only` の出力と一致することも確かめます。既存のオーナーの経路を保ち、`terraform-dev.yml` 専用の文だけが加わることを確認して 1 件ずつ反映します。適用後の trust を候補と照合し、Core は `--verify-aws` の `dev_caller=plan=present,apply=present` も確認します。生成・照合のどれかが失敗した場合は 1 件も更新しません。反映の途中で失敗や読み戻しの不一致が起きた場合は後続を止め、4 件すべてを読み直して変更前か候補かを確かめます。原因を解消して同じ候補で残りを反映するか、取りやめる場合は反映済みの role を変更前の定義（MyPage は `owner-only` の出力）に戻して読み戻します。 不明な値は上書きしません。再開時も全 4 件を再照合し、取りやめ時は WIF を含めて下記の停止手順を完了します。
4. **オーナーによる確認**。オーナーが `dev` から `Terraform DEV` の `operation=plan` を `component=core` と `component=mypage` で各 1 回実行し、対象 SHA、認証、native Plan、契約検査を確認します。既存のオーナー経路が有効で、DEV の MyPage の削除承認が引き続きオーナー限定であることも確かめます。
5. **委任先の許可は最後**。Secret 配布の保護が引き続き有効であることを再確認してから、`gcp-terraform-authenticated.yml` と `mypage-foundation-authenticated.yml` だけに、オーナーと `chee-su` の `workflow_call` を許す個別保護を作成します。読み戻して有効であることを確認した後に、共有の「Protect authenticated reusable workflows」からこの 2 本だけを外します。個別・共有ポリシーの対象と重複時の実効保護を確認し、最後に `terraform-dev.yml` の `workflow_dispatch` に `chee-su` を加えます。各更新後に GET で確認し、他の reusable と `pull_request` の許可範囲を維持します。途中失敗や読み戻し不一致があれば後続を止め、変更済みの範囲を確定します。
6. **委任先による確認**。`chee-su` で `gh workflow run terraform-dev.yml --ref dev -f operation=plan -f component=core`（続けて `component=mypage`）を実行し、対象 SHA・`workflow_dispatch`・actor と triggering actor・attempt 1 と Plan の成功を確認します。Apply と MyPage の削除は、実際に変更が必要な作業で別途確認します。

**途中失敗と停止・復旧。** 手順 1〜6 の途中で失敗したら後続を止め、変更前の控えと照合します。Actions は個別・共有・除外リストのすべてを GET し、3.6 の API と checker の成功、実効保護を確認します。登録保留中の入口だけを `--expect-unregistered` で指定し、CDK 登録後も Terraform が未登録なら `--expect-unregistered .github/workflows/terraform-dev.yml` を維持します。許可を開いた後の異常、取りやめ、保護不備では次の順で停止します。共通の秘密の保護に不備があれば [CDK](../../aws-cdk/README.md) の委任も停止し、起動許可と AWS trust の撤回を別途確認します。

まず `terraform-dev.yml` の `workflow_dispatch` から委任先を外して読み戻し、進行中・承認待ちの Run を確認して必要に応じてキャンセルします。手順 5 の reusable 2 本からも委任先を外して実効保護を確認します。手順 3 の AWS State role 4 件を全件読み、既知の委任だけを変更前のオーナー限定 trust に戻して読み戻します。Core は `--verify-aws` の `dev_caller=plan=absent,apply=absent`、MyPage は plan・apply それぞれの `trust-policy <AWS アカウント ID> plan|apply owner-only` との一致を確認します。途中失敗は手順 3 と同様に全件を読み直し、復旧方向だけに再試行します。未確認の経路があっても他の撤回可能な経路も止めます。発行済みの一時資格情報は期限まで残り得ます。

- WIF は下表の全 4 件を読み直します。Terraform 用は両方が既知の値なら 4.5 を `WIF_DELEGATION=owner-only` で実行し、両方の PASS・`dev_caller=absent` と Core の `--verify-gcp` の `dev_caller=absent` を確認します。読取用は既知の delegated に対して、手順 2 の各対象で `--check --delegation owner-only` の NOT READY が `update provider condition` だけを要求することを確認してから `--apply --delegation owner-only`、続いて `--check --delegation owner-only` を使います。BLOCKED（終了 3）・PENDING（終了 2）でも撤回は反映され得ます。対象と `delegation=owner-only` の出力、下表の実値を確認し、全量検査の合格とは区別します。委任撤回以外の書き込みが必要な場合や検査が止まる場合は一括適用せず、次の緊急手順を使います。
- **緊急時の読取用 2 件の撤回**。全量検査が IAM・固定版などで止まる場合も、まず下記の describe で現在値を確かめます。BLOCKED（終了 3）は安全確認の失敗で、更新の有無を表しません。既に owner-only なら書き込み不要です。既知の delegated と完全一致する読取用だけ、オーナーが同じ SHA のリポジトリルートで下のコマンドで pool に対応する owner-only 条件を生成します。生成失敗時の部分出力は使いません。MyPage の読取用に image build を含む Terraform 用条件を流用しません。

| pool | owner-only の生成 | delegated の照合用 |
| --- | --- | --- |
| terraform-normal / core-tf-inputs | `python3 -c 'import sys; sys.path.insert(0,"infra/gcp/scripts"); import bootstrap_normal_ops as b; print(b.OWNER_CONDITION)'` | `b.DELEGATED_CONDITION` に替える |
| mypage-foundation | `MYPAGE_TARGET=development python3 -I infra/mypage-platform/scripts/foundation_contract.py provider-condition owner-only` | 末尾を `delegated` に替える |
| mypage-tf-inputs | `MYPAGE_TARGET=development python3 -I infra/mypage-platform/scripts/foundation_contract.py input-reader-condition` | `--delegated` を追加 |

各 pool 名を `pool` に指定し、次のコマンドで更新直前と更新後に読みます。終了 0 の JSON の `attributeCondition` を文字列として完全一致で比較します。issuer・mapping も意図したままであることを確認します。

```bash
gcloud iam workload-identity-pools providers describe github-actions --project=test-youtube-study-space --location=global --workload-identity-pool="$pool" --format=json
```

緊急撤回の対象と確認できた読取用だけに次を専用の Bash サブシェルで実行します。condition 以外は変えません。

```bash
case "$pool" in
  core-tf-inputs)
    owner=$(python3 -c 'import sys; sys.path.insert(0,"infra/gcp/scripts"); import bootstrap_normal_ops as b; print(b.OWNER_CONDITION)') || exit 1
    ;;
  mypage-tf-inputs)
    owner=$(MYPAGE_TARGET=development python3 -I infra/mypage-platform/scripts/foundation_contract.py input-reader-condition) || exit 1
    ;;
  *) echo '読取用 DEV pool 以外は更新不可' >&2; exit 1 ;;
esac
[[ "$owner" =~ [^[:space:]] ]] || exit 1
gcloud iam workload-identity-pools providers update-oidc github-actions --project=test-youtube-study-space --location=global --workload-identity-pool="$pool" --attribute-condition="$owner"
```

更新の成否を問わず再度 describe し、最後に 4 件すべてが表の owner-only に一致するまで撤回完了としません。読取異常や不一致が残る間は復旧未完了です。未確認の対象は個別に追跡し、他の既知の委任は撤回します。条件の復旧後も全量検査の失敗は別に解消し、読取用 2 件の owner-only の PASS とオーナー確認が揃うまで委任を再開しません。

ポリシーを戻す場合、reusable は共有のオーナー限定保護を復元して有効と確認してから個別保護を外します。新 caller を再び未登録にする場合は、除外リストから外して全体ブロックを確認してから個別保護を外します。入口がツリーに残る間は 3.6 の未登録指定で確認します。復旧後もオーナーの既存経路と Secret の配布保護を確認します。

---

## 5. 移行状況

「実装済み」は作業用統合ブランチ上のコードを指します。実環境での有効性は 4.2 のオーナー作業と実 Run で確認してください。

| UC | 状態 | 経路 |
| --- | --- | --- |
| UC1 CI | 実装済み（手動 operation なし、`workflow_dispatch` は再検査のみ） | `ci.yml` |
| UC2 PR Plan | DEV で有効（run 41205098180 で MyPage 成功、#1532 + run 41226105756 で Core 差分なし）。旧 PR Plan identity 撤去は [Issue #1562](https://github.com/kani3camp/youtube-study-space/issues/1562) で現物照合 | `terraform.yml`（`pull_request`）→ `gcp-terraform-authenticated.yml`（`pr-plan`）/ `mypage-foundation-authenticated.yml` |
| UC2 手動 Plan / UC3 Apply | DEV で有効（対象 commit を 1 つ確定し隔離コンテナで検査後に同じ SHA で実行。DEV Core のみ対象ブランチ・SHA 指定可、#1530 / #1534 統合。手動 Plan: run 41226781485 で Core/MyPage 差分なし成功、MyPage Apply: run 41260474728 で #1533 の削除 2 件成功、Core Apply 未実施）。PROD Core は v4.34.0（`main`）で本番 Plan 差分なし・trust `terraform.yml` のみで有効（PROD Apply reviewer はオーナー設定待ち）。旧ルーター経路とオーケストレーター撤去済み | `terraform.yml` |
| UC4 Frontend | DEV で有効（[run 41147610986](https://github.com/kani3camp/youtube-study-space/actions/runs/41147610986)、trust は `deploy-mypage-frontend.yml` のみ、旧ルーター撤去済み） | `deploy-mypage-frontend.yml` |
| UC5 API | DEV で有効（[run 41146478688](https://github.com/kani3camp/youtube-study-space/actions/runs/41146478688)、Service のみ、trust は `deploy-mypage-api.yml` のみ、旧ルーターと自動 CD 撤去済み） | `deploy-mypage-api.yml` |
| UC6 Operator | 実装済み・DEV で成功（run 41178451321 で build・Job 更新・読み戻し・受領記録まで確認） | `deploy-mypage-maintenance.yml` |
| UC7 Maintenance mode | 実装済み（認証ジョブを reusable 化）。`google.subject` 修正の DEV 未適用と `MYPAGE_MAINTENANCE_WIF_PROVIDER` 未設定のため未成功 | `mypage-maintenance.yml` → `mypage-maintenance-authenticated.yml` |
| UC8 AWS CDK | DEV で有効。本番（`diff`/`deploy` 分離・専用制限実行ロール・実行ロールの権限の確認・変更セット/テンプレート全体照合）は、`RoleARN` が専用実行ロールを指し、そのポリシーが適用済みのときだけ動く | `deploy-aws-cdk.yml`・`deploy-aws-cdk-dev.yml`（DEV 専用。Actions の保護への登録と DEV の信頼スタックの更新はオーナーの作業で、済むまで起動しない） → `aws-cdk-authenticated.yml` |

---

## 6. DEV Plan の構成参照ロール

Core・MyPage の DEV Plan は共通の静的マニフェストを使用します（同じ SA を使う手動 DEV Plan にも参照範囲が及びますが、再実行の緩和は PR のみで、Apply との共有 read ロール本文は拡張せず Plan SA のバインディングのみ変更します）。手順は [plan-read-access.md](../../infra/gcp/docs/plan-read-access.md) に従い、通常の bootstrap の丸ごと実行で代用しないでください。
