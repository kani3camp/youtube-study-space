# GCP Terraform

YouTube Study SpaceのDevelopment／Productionで採用済みのGCP resourceをTerraform管理するためのrootと運用入口です。実行結果や導入時の判断は[変更履歴](#実行記録と変更履歴)を参照してください。

設計上の一次定義は Notion「GCP Terraform / IaC移行」、実装・CI・import 状態の一次定義はこのリポジトリ / GitHub です。

## Firebase Authenticationのメール認証

モニター用のメール・パスワード認証は、[認証用モジュール](modules/monitor-auth/README.md)で管理します。`beforeCreate`による新規登録制限は廃止済みで、公開登録と既存アカウントへのパスワード追加を許可しています。モニターデータの閲覧はFirestoreの許可リストで制限しており、DEVに適用済みの旧登録制限については段階撤去の完了後に最終構成へ切り替えます。

## Terraform の配布物の信頼境界

全6 root（Core / MyPage Platform / OAuth TTL の dev・prod）は Terraform CLI `1.16.4`、Google Provider `8.5.0` と既存の `.terraform.lock.hcl` を使用します。CI と認証付き Plan/Apply は共通の [インストーラー](../../.github/scripts/terraform_install.py) で Linux amd64 の CLI ZIP をリポジトリ内の SHA-256 と照合してから実行します。ダウンロード元が提供する最新の checksum をその場で信頼しません。Provider の通常の初期化は `-lockfile=readonly` とし、lockfile の更新はレビュー付き手動変更に限定します。

[HCSEC-2026-64](https://discuss.hashicorp.com/t/hcsec-2026-64-security-update-regarding-hashicorp-ci-systems/78844) の調査と署名・配布認証情報の復旧が公式に確認できるまでは Terraform / Provider を更新せず、`init -upgrade` や lockfile の再生成結果の採用を行わないでください。CLI hash は事件前の第三者の[固定コミット](https://github.com/cashapp/hermit-packages/blob/538c90bb7d5b878e226f3cb65b4fd2e941a9e42a/terraform.hcl)に由来し、インストーラーが対応しない macOS などのローカル実行用の配布物も同じコミットの hash で照合できます。更新再開時も独立した信頼できる情報源で hash を確認し、CLI pin・Provider lock・テストを一括レビューします。ローカル実行でも既知の検証済み配布物を使い、ハッシュが一致しなければ実行を中止してください。

## 通常のGCP Infrastructure運用

手動操作の入口は `Terraform`（[`terraform.yml`](../../.github/workflows/terraform.yml)）の `workflow_dispatch` です。利用者は以下の 3 項目を選択して実行します。

- `environment`: `development` または `production`
- `operation`: `plan` または `apply`
- `component`: `all`（既定）・`core`・`mypage`

Core GCP と MyPage は別々の Terraform State のまま同じ `Terraform` ワークフローで扱えます（`apply` 時は選択された Plan がすべて成功したあと `Core → MyPage` の順に実行。各 Apply ジョブで独立して再 Plan を行い、Plan ジョブと HMAC が一致した自身の保存済み Plan のみ適用します）。また、DEV の Core（`component=core`）のみ、`source_branch` / `source_sha`（40 桁）を指定して別ブランチ・コミットの HCL を Plan/Apply できます（MyPage と本番は実行元コミット固定）。

- 事前の SHA 固定と隔離検査: Run 冒頭で [`terraform_source_pin.py`](../../.github/scripts/terraform_source_pin.py) により対象 SHA を 1 つ確定し、認証なしの Terraform 検査（`ci-gcp-terraform.yml`）を通過した後に同じ SHA で Plan/Apply します（検査中に対象ブランチが進んでも切り替わりません。Production Apply は `terraform-prod-apply` の承認が必須）。
- MyPage の扱い: DEV・本番とも環境の宣言をそのまま Plan / Apply し、段階の選択はありません（宣言範囲は [MyPage Platform Terraform](../mypage-platform/README.md#宣言範囲を決めるのは-terraform-外の事実だけ) を参照。イメージビルド・リリース・メンテナンス ON/OFF は Terraform Apply とは別操作です）。本番の MyPage Environment を用意するまでは、本番は `component=core` で実行します。

### PR Plan（助言用、Apply しない）

オーナーが作成した同一リポジトリの PR で `infra/gcp/**` などが変更されると、`Terraform` の `pull_request` 経路が DEV の Core と MyPage を対象に PR Plan を実行します（PROD の Plan 環境は `main` 限定のため、PROD は手動 Plan のみ）。

- 手動 Plan と同じ reusable workflow（`gcp-terraform-authenticated.yml` の `pr-plan` mode）、Environment（`terraform-dev-plan`）、identity を共用し、PR 専用の identity / Environment は持ちません（2026-10-31 に統合・旧資源撤去）。
- `-lock=false` で実行し、HMAC・saved plan・ジョブ出力・PR コメントは残さず、Job Summary に値を含まない要約だけを表示します（Apply 時は必ず手動 `Terraform` で再 Plan します）。
- fork 由来 PR およびオーナー以外が起動した PR（協力者の PR）は資格情報取得前に **失敗として** 停止します（協力者の PR ではオーナーが手動 Plan を実行します）。
- DEV PR Plan の再実行は、クラウド側の WIF 条件更新が未実施（[Issue #1562](https://github.com/kani3camp/youtube-study-space/issues/1562)）であるため、現環境の現行 WIF 条件（`run_attempt == 1` 制限）では認証段階で拒否されます。WIF 更新の反映後は、オーナーが最初に起動した同一リポジトリの DEV PR Plan に限り、GitHub が許可する write 権限保持者による再実行（`Re-run jobs` / `Re-run failed jobs`）が許可されます（正整数の `run_attempt` と署名済み OIDC の実行値一致、初回の不変オーナー `actor_id`、merge ref/SHA、Plan Environment 限定を検証し、他者起動 Run・手動 Plan/Apply・PROD の初回実行限定は維持します。反映手順は [認証・実行境界](docs/terraform-authentication-boundary.md#dev-pr-planの再実行) と [workflow 設計](../../docs/development/ci-cd-workflows.md#45-pr-plan-の再実行を有効にするowner) を参照）。

### 認証境界と対象ソースの指定ルール

認証付き DEV 操作の資格情報境界はクラウド trust の本人検査です。GCP WIF / AWS OIDC はオーナーの不変 actor ID・repository・初回実行（WIF 更新反映後の DEV PR Plan 再実行を除く）・同一 ref の正規ワークフローを検証し、DEV ではオーナーの非 `main` ブランチからの手動 dispatch とオーナーの PR Plan を許可します（PR / fork・tag・`main` での DEV 操作や、手動 Plan/Apply の再実行は拒否、本番は保護された `main` のみ。DEV PR Plan の再実行は現行 WIF では拒否され、WIF 更新反映後に上記条件で許可されます）。既存のオーナー経路は `terraform-dev-plan` / `terraform-dev-apply` のブランチを一律に `dev` に限定せずに使います。GitHub Actions Secret の `GCP_TERRAFORM_MANAGED_INPUTS_JSON` には保存済み Plan の照合に使う `plan_integrity_key` が含まれます。Secret の配布はクラウド資格情報の発行とは別に保護します。

DEV の手動 Plan/Apply をオーナー以外のアカウント（委任先、現在は AI 用アカウント `chee-su`）にも許すときは、DEV 専用の入口 `Terraform DEV`（[`terraform-dev.yml`](../../.github/workflows/terraform-dev.yml)）だけを使います。`terraform.yml`（PR Plan・手動 Plan/Apply・本番）はオーナーだけのままです。

- `terraform-dev.yml` は `workflow_dispatch` だけで、入力は `operation=plan|apply`・`component=all|core|mypage`・`allow_mypage_deletions` です。対象は DEV 固定で、`dev` ブランチからの初回実行（`run_attempt == 1`、起動者 = actor）に限り、対象ソースは実行元の `dev` のコミット自身です（`source_branch` / `source_sha` はありません）。
- 起動できるアカウントは [`terraform_actors.py`](scripts/terraform_actors.py) の `DEV_ACTORS`（オーナーと委任先。不変の数値 ID と login の組）です。資格情報なしの検査・保存済み Plan の照合・`normal-operations.json`・MyPage の削除承認は `terraform.yml` と同じ reusable を使います。
- 委任先が使える入口は、Actions のポリシー・認証前の検査・クラウド trust（`terraform-dev.yml@refs/heads/dev` の `workflow_ref` / `sub` の完全一致）の 3 か所で同じに固定します。`dev` 以外のブランチ・PR Plan・再実行・本番・`terraform.yml` からの実行は、どの経路でも委任先には通りません。`dev` はルールセットで PR とオーナーの Approve（`infra/`・`.github/` は CODEOWNERS）を経たコードだけになるため、委任先が実行する HCL と実行器はオーナーがレビュー済みのものに限られます。
- 委任先が変更できる別ブランチ・PR のジョブへの Secret 配布を防ぐ保護と、既存のオーナー手動実行・PR Plan の維持を確認するまで、委任用の登録・trust 更新・許可を保留します。[DEV 専用の Terraform 入口を有効にする手順](../../docs/development/ci-cd-workflows.md#46-dev-専用の-terraform-入口を有効にするowner)

| `source_branch` | `source_sha` | 使用するソース（DEV `component=core` のみ指定可） |
| --- | --- | --- |
| 指定 | 空欄 | 選択時点のブランチ HEAD を SHA へ解決して固定 |
| 空欄 | 指定 | 同一リポジトリの通常ブランチ履歴から到達可能な指定コミット |
| 空欄 | 空欄 | 実行元自身のコミット |
| 指定 | 指定 | ブランチ HEAD と SHA が一致する場合のみ実行 |

※確認済み Plan と同じコミットを Apply する場合は `source_branch` を空欄にし、`source_sha` に Plan の Summary に出た SHA を指定してください。なお資格情報なしの検査は runner の環境変数・Actions キャッシュ用トークン・コマンドファイル・Docker ソケットを渡さない隔離コンテナ（[`validate.sh`](../../.github/ci-validation/validate.sh)）内で対象コミットのソースを読み取り専用マウントして実行します。実行器は常に実行元コミットの `.github/`・`infra/gcp/scripts/`・`infra/gcp/tests/` を使用します。

### 通常運用の流れ（DEV）

1. HCL の追加・修正は作業/統合ブランチ向け PR で進めます（オーナーの PR には DEV PR Plan が付きます）。
2. 新しい非秘密入力は `normal.tfvars.json` に追加します（既存 Environment の private tfvars を読み込んで上書きするため、秘密値はコミットせず、既存リソース選択を落とさないよう両 DEV Environment の managed 入力を同じ内容に更新します）。
3. `delete` / `replace` が必要な場合は同じ PR の `normal-operations.json` に正確なアドレスと actions を記載します（破壊的変更の指定は次 PR で削除し、未使用の指定も拒否します）。
4. 作業 PR の CI とレビューを確認後、対象ブランチ HEAD から `Terraform` を `environment=development` / `operation=plan` で実行し、Core と MyPage の Plan 結果を確認します。
5. 適用する場合は同一ブランチ・HEAD で `operation=apply` を起動し、`GCP_NORMAL: PASS; role=apply` と事後 full-root no-op を確認します（HMAC 比較は GitHub Actions の `if` 条件で行い、step env やコマンドへ渡さずログにも出しません。不一致時は Apply せず `GCP_NORMAL_REPLAN: STOP` のみ表示します）。
6. DEV 実地検証と復旧確認の完了後、専用統合ブランチから `dev` への最終 PR（1 本）を作成します（`dev` へのマージはオーナーが実施）。

```json
{
  "destructive_changes": {
    "google_pubsub_topic.retiring": ["delete"],
    "google_pubsub_topic.replaced": ["delete", "create"]
  }
}
```

※別チェックアウトからコピーするのは `environments/dev/` と `modules/` の HCL・入力・配備データのみで、symlink・未追跡入力・改変済みチェックアウトでの上書きは拒否します。

有効化の順序: 新しい実行元を許可する前に、そのブランチのワークフローと実行器をレビューしてください（DEV State へ PR #1467 の旧登録制限資源を適用している間は、段階撤去が完了するまで整合する SHA を選び、意図しない削除を避けてください）。

### 一回限りのDEV基盤設定

`bootstrap_normal_ops.py --check` はGCPの現行ロール定義を読み、予定権限だけを表示します。
設定実行は `python3 infra/gcp/scripts/bootstrap_normal_ops.py` です。
既存のGCP管理login、GitHub Environment secret管理権限が必要です。長期鍵は作りません。
途中失敗時も同じコマンドを再実行でき、各設定はreadbackで検査します。
WIF condition は既定（`--wif-delegation=keep`）で現在の委任の有無を保ちます。provider がない、または委任の節がない場合はオーナーだけの `OWNER_CONDITION` にし、[DEV 専用入口の委任](../../docs/development/ci-cd-workflows.md#46-dev-専用の-terraform-入口を有効にするowner)が有効な場合は `DELEGATED_CONDITION` を保ちます。`--wif-delegation=owner-only` は委任の節を外します。初期構築・復旧で委任の節を加える指定はありません。予定の 2 つと一致せず、委任の痕跡を含む condition がある場合は、更新せずに停止します。

- 既存AWS Plan/Apply backend role・DEV key/lock・2 Environmentを再利用する。
- GCPに通常専用Plan/Apply SA、DEV固定`terraform-normal` WIF pool/provider、
  リソース管理用カスタムロール2個を作る。既存migration SA/WIFは変更しない。
- 両DEV Environmentに `GCP_TERRAFORM_NORMAL_SERVICE_ACCOUNT` /
  `GCP_TERRAFORM_NORMAL_WIF_PROVIDER` を設定する。managed入力（非公開入力）はこのbootstrapでは扱わない。
  置き場所・読取主体・版の固定は[非公開入力](docs/terraform-private-inputs.md)を参照。
- Cloud Run/Functions、Scheduler、Pub/Sub、Artifact Registry、Storage bucket、BigQuery構成、
  Monitoring、Logging、Secret metadata、API有効化、SAの作成/更新/削除をまとめて準備する。
  権限は現在の公式role catalogと明示的な資源/操作の共通部分から作る。型別の実行器は不要。
- データ本文の読書き、SA鍵、token発行、project IAM、WIF管理は通常SAへ付与しない。
  Secret本文、Storage object内容、BigQueryデータ操作は専用の権限審査対象。
  IAM管理のためだけに通常SAへOwner/Editorを付与しない。
- Cloud Run等の実行SAにはproject権限なしの共通 `terraform-dev-workload` を準備し、
  通常Apply SAの`actAs`だけを当該SA上で許可する。業務別のruntime権限は別の明示的なIAM変更で扱う。

設定後はSAのproject roleとtrust、WIFのissuer・mapping・条件、user-managed keyがないこと、
runtime SAの権限とactAs付与先、既存identityへの影響を実値で確認します。
権限数やpermission一覧は `--check` とIAMのreadbackから取得し、固定値を本書へ転記しません。
GitHub Secretは値を読み戻せないため名前と更新時刻を確認し、実際の認証・Plan/ApplyはActionsで検証します。
設定変更時の確認項目は[認証・実行境界](docs/terraform-authentication-boundary.md#設定変更時の確認)を参照してください。

### DEVのEnvironment設定と本人起動

既存のオーナー経路の初期設定では、DEVの両Environmentの `deployment_branch_policy` は `null`（No restriction）です。本人・正規workflowパス・同ref/SHA・非mainなどの検証はクラウドtrustとpreflightで維持します。委任用に確認した Secret 配布保護が変更される場合は、委任を停止し、保護を再確認してから再開します。

通常のPlan/ApplyはActionsから実行するため、ローカルのAWS/GCP loginやTerraformは不要です。設定の確認・復旧は次の管理用コマンドを使用できます。

```sh
python3 infra/gcp/scripts/enable_normal_integration.py
# 設定反映時だけ実行（GitHub本人認証が必要。AWS/GCP loginは不要）:
python3 infra/gcp/scripts/enable_normal_integration.py --apply
```

プレビューは読み取りだけです。`--apply`はGitHub本人認証を確認して、DEVの2 Environmentのbranch制限を外し（No restriction）、読み戻します。GitHub Settings → Environmentsで両Environmentの「Deployment branches and tags」を「No restriction」にしても同じです。既存Environmentがない場合や、想定外のreviewer・wait timerなどの保護がある場合は、作成・上書きせず停止します。

既存のAWS 7-claim subjectとGCP WIFは、本人のimmutable actor ID、repository、Environment、正規caller/reusable等を検証します。DEVのcloud trustのcallerは`terraform.yml`だけです（旧`ci.yml`のclaimは2026-11-01に削除済み）。管理スクリプトはこれを読み取り検証し、書き換えません。対象source branchをOIDCのworkflow refへ入れません。

`terraform-dev.yml` の trust は、オーナーの既存の節・文とは別に置きます。GCP WIF では `bootstrap_normal_ops.DELEGATED_CONDITION` の DEV 専用 caller の節（`ref == refs/heads/dev`、`workflow_ref == terraform-dev.yml@refs/heads/dev`、`run_attempt == '1'`、`DEV_ACTORS` の ID と login の組）、AWS State role ではオーナーの文と別の 1 文（`sub` は `terraform-dev.yml@refs/heads/dev` の完全一致、`actor_id` は `DEV_ACTORS` の ID の配列）です。オーナーの節・文は変えません（DEV 専用 caller の節を除いた WIF condition は、オーナーだけの `OWNER_CONDITION` と同じで、#1873 以前の文字列と一致することをテストで確かめています）。委任の節を加えるのは、Secret 配布の保護を確かめた後の [workflow 設計 4.6](../../docs/development/ci-cd-workflows.md#46-dev-専用の-terraform-入口を有効にするowner) の手順 2 だけです。4.5 の更新スクリプト（`WIF_DELEGATION=keep`）と `bootstrap_normal_ops.py`（既定）は、現在の委任の有無を保ちます。AWS STS は `aud`・`sub`・`actor_id` を照合しますが、`run_attempt` や再実行者は判別しません。初回実行に限ることと起動者 = actor は、資格情報の取得前の検査（`terraform_normal_ops.context`）と GCP WIF が担います。

AWS の文は `--print-aws-trust plan|apply` が現在の trust を監査したうえで DEV 専用 caller の文を加えた文書を出力するので（AWS は変更しない）、オーナーがそれを `aws iam update-assume-role-policy` で反映し、`--verify-aws` で読み戻します（出力の `dev_caller=plan=present,apply=present`）。反映の順序は [workflow 設計 4.6](../../docs/development/ci-cd-workflows.md#46-dev-専用の-terraform-入口を有効にするowner) を参照してください。

`--verify-gcp` は、WIF condition が `OWNER_CONDITION` か `DELEGATED_CONDITION` のどちらかと完全一致することを確かめ、委任の節の有無を `dev_caller=present|absent` で表示します。`--verify-aws` / `--verify-gcp`は読み取り監査です。`--apply`もAWS IAM・GCP WIF・Terraform State・業務資源・本番・Environment secrets/variablesを更新しません。失敗時は固定のphaseだけを表示し、資格情報やAPIエラー本文を出力しません。

### 基盤変更の検証と復旧

認証・実行基盤の変更はofflineの契約テストとnative fixtureに加え、認証付きの通常Planで検証します。
実変更の検証が必要なら、レビュー済みのDEV用HCLを通常PRで追加し、通常Plan/Applyと事後no-opを確認します。
削除・置換も`normal-operations.json`の明示レビューを通し、暗黙に一時資源を生成するモードは使いません。

旧`normal-e2e`は撤去しました。過去のrunのprobeが残っている場合は、private端末でState内の
`google_pubsub_topic.normal_ops_probe`を確認し、同じtopic名・projectのHCLをDEV rootへ宣言して通常Planをno-opに戻します。
その後、HCL削除と明示的delete reviewを通常PRで適用し、事後no-opを確認します。
自動force-unlockやStateの巻戻しは行いません。State障害は[State account recovery](docs/state-account-recovery.md)を参照します。

## 通常のPROD Terraform開発（main固定）

Productionの通常Plan/Applyは既存DEVと同じ `normal-plan` / `normal-apply` を使います。**実行refは `main` のみ**。通常実行にはPROD専用IAM/WIF・既存State・全plan/StateのHMAC・saved plan・事後full-root no-opを要求します。Plan属性内の入れ子になったproject-bearing ID、principalSet、SAメールもPRODへ限定し、数値project別名は認証付きResource Manager readbackから取得します。

1. `infra/gcp/environments/prod/` のHCLをレビュー対象とし、先にDEVで相当する変更を検証します。既存PRODリソースの宣言とprivate inventoryを落としてはなりません。DEVのRoot/StateをPRODへコピーしません。
2. 非秘密の差分だけを `normal.tfvars.json` に記載します。既存30資源の選択情報・private metadataはPRODのmanaged入力（[非公開入力](docs/terraform-private-inputs.md)。取得元は対象ごとに固定）を引き続き使います。両者の入力内容はPlan/Applyで論理的に一致させます。
3. delete/replaceはPRODの `normal-operations.json` の `destructive_changes` に正確なresource addressとnative actionsの順序を明示します。create/updateに型別allowlistはありませんが、GCP IAMの明示権限外の操作は拒否されます。
4. 保護された `main` にレビュー済みリリースを取り込んだ後、本人が初回 `workflow_dispatch` で `Terraform` を `environment=production`、`operation=plan` で実行します。実行SHAは選択refの `github.sha` をそのまま固定し、手入力させません。公開ログではresource type/操作/件数だけを確認します。
5. Applyが必要な場合は同一main HEADから `operation=apply`、`environment=production` を新たに実行します。`terraform-prod-apply` のrequired reviewersが承認するまでApply jobは開始しません。同runの独立Plan/Apply jobのHMAC/State/SHA/期限が一致したsaved planだけを適用します。事後のfull-root no-opとlock解放を確認します。

### 一度限りの本番設定と有効化条件

**コードをdevへマージするだけではPRODの認証付きPlan/Applyは有効になりません。** PRODのcallerは `terraform.yml` です（v4.34.0 で切り替え済み。PRODのtrustは `terraform.yml` だけを許可し、`ci.yml` へ戻さない）。以下はcallerを切り替えるリリースの手順の記録です。PRODのPlan/Applyが使えない時間を作らないよう、次の順で行います。(1) `main` へ取り込む前に、PRODのGCP WIF conditionとAWS trust policy（Plan/Apply role）を、`ci.yml` と `terraform.yml` の両方を許可する値にする。(2) `main` へ取り込む。(3) `main` から `Terraform`（`environment=production`、`operation=plan`）を実行し、認証とPlanを確認する。(4) callerを `terraform.yml` だけへ限定する。GCPは [`bootstrap_production_normal_ops.py`](scripts/bootstrap_production_normal_ops.py) のconditionと一致させる。AWSは既存のtrust policyの条件（`aud`・本人の `actor_id=54093651` など）を保持したまま、`sub` のcallerだけを変える。[`production_backend_packet.py`](scripts/production_backend_packet.py) が生成するtrust policyには `actor_id` が含まれないため、そのまま適用しない。`terraform.yml` を許可しないPROD trustでは、PRODの認証は拒否されます。 既存PROD移行用AWS S3 backend Roleを再利用し、通常専用のGCP Plan/Apply SA・カスタムロール・WIF pool/provider・runtime SAを追加します。移行用GCP WIF/SA、S3 State、既存workloadは変更しません。

- PROD用の通常Apply権限はDEVのカタログを基礎としつつ、資源別IAMの付与による自己昇格を防ぐため `*.setIamPolicy` はデフォルトで除外します。Bucket/Secret/Cloud Run等の公開・他主体へのgrantは別途IAMレビューの対象です。
- PROD AWSの既存Plan/Apply Roleは、repository-wide GitHub OIDCの7 claims（`terraform-prod-plan/apply`、`ref=refs/heads/main`、固定caller/reusable）に加え、native `actor_id=54093651` が必要です。予期しないAllow、旧integration branch trust、wildcardが残ればSTOPします。AWSのtrust調整は管理者が差分を独立レビューしてから実施し、このbootstrapではAWSを変更しません。
- GitHub `terraform-prod-plan` / `terraform-prod-apply` のSelected branchesは**完全一致の `main` のみ**とします。managed入力（[非公開入力](docs/terraform-private-inputs.md)）・S3 role/bucket/account参照を維持します。旧integration branchの認可は本番運用切替時に整理します。
- 管理端末にはCloud Asset Inventory APIとPolicy Analyzerの読み取り権限が必要です。bootstrapはProjectの最上位祖先を取得し、そのscopeで通常SA/runtime SAの資源別・継承・グループ経由grantを監査します。想定外のrole/resource、条件付きgrant、不完全な解析、既知grantの欠落は書き込み前にSTOPします。通常SAへ監査用権限は追加しません。
- `--impersonation-inventory` でProject/folder/organizationからの資格発行・署名・鍵作成・actAs権限と、それらを自分に付け直せるservice accountのIAM変更（`iam.serviceAccounts.setIamPolicy`）を列挙し、既存管理主体を確認した `review_sha256` を `--impersonation-review-sha256` に渡します。custom roleや条件付きgrantも対象とし、主体・条件・資格発行権限が変われば再レビューまでSTOPします。生の委任先一覧は管理端末で扱い、公開ログへ出しません。
- main固定はGitHub/AWS/WIFのCI実行入口の制約です。既存Owner・Google制御プレーン・既存の特権workloadによるGCP直接操作まで禁止するものではありません。bootstrapは既存階層IAMを剥奪せず、その委任を上記fingerprintへ明示的に束縛します。既存アプリ権限の最小化は別途の運用変更です。
- AWS・GCP・GitHubで必要な管理者権限を持つ短期認証済み端末で以下を実行します。

```bash
# Checkout外のowner-only (0600) JSON。値は実設定から確認し、公開しない。
# keys: state_account_id, state_bucket,
#       production_plan_role_name, production_apply_role_name
# 管理端末で既存の偽装経路を確認し、review_sha256を控える（生出力は非公開）:
python3 infra/gcp/scripts/bootstrap_production_normal_ops.py --impersonation-inventory
python3 infra/gcp/scripts/bootstrap_production_normal_ops.py --check --backend-config /private/prod-backend.json --impersonation-review-sha256 "$IMPERSONATION_REVIEW_SHA256"
python3 infra/gcp/scripts/bootstrap_production_normal_ops.py --apply --backend-config /private/prod-backend.json --impersonation-review-sha256 "$IMPERSONATION_REVIEW_SHA256"
# mainの初回 normal-plan が既存30資源・outputともno-opで成功した後のみ:
python3 infra/gcp/scripts/bootstrap_production_normal_ops.py --check --enable-apply --noop-run-id <run-id> --backend-config /private/prod-backend.json --impersonation-review-sha256 "$IMPERSONATION_REVIEW_SHA256"
python3 infra/gcp/scripts/bootstrap_production_normal_ops.py --apply --enable-apply --noop-run-id <run-id> --backend-config /private/prod-backend.json --impersonation-review-sha256 "$IMPERSONATION_REVIEW_SHA256"
```

`--check` はAWS Roleのtrustと全inline/attached権限、GitHub OIDC/Environment、GCPの現行権限カタログと既存通常identityをread-only検査します。backendの既存role名・bucket/accountはprivate設定から読み、新しい名前を推測しません。S3権限は既存 `production_backend_packet.py` のPROD state/lock/限定prefixへ完全一致させ、DEV keyや追加AWS権限を拒否します。

初回 `--apply` は**Plan用のcustom role/SA/WIF/Secret参照だけ**を設定します。Apply用SA・project grant・impersonation・runtime SAは作成せず、既存の早期Apply grantがあればSTOPします。既存移行用の読み取りロール3件からread権限を引き継ぎ、Firestore backup等の既存30資源を欠落させません。AWS Role/State/既存業務リソース・migration identityは変更しません。

`--enable-apply --noop-run-id` は別の明示操作です。GitHub APIで本人初回dispatch・成功したCI・現在のmain SHA・通常PROD Plan jobと専用no-op markerを照合し、それからApply用identity/Secret参照を追加します。migration実績・古いmain・再実行・失敗run・30資源でないPlanは有効化証跡になりません。readbackに不一致があればSTOPし、生APIエラー・秘密値は表示しません。

- `main` への認証付きworkflowのリリース後、まずPRODの既存30資源を対象とする認証付きfull-root no-op Planを実測してください。その後、必要最小限の変更についてPlan→承認済みApply→事後no-opを確認します。PRODで一時Pub/Sub CRUDテストを実施しません。

確認範囲について、GitHub コードと資格情報なしの CI では本番の実 IAM/State readback、実 `main` での初回認証付き Plan/Apply の成功を証明できません。これらはソースの実装とは独立した有効化の確認段階です。

## MyPage メタデータ削除のアラート

MyPage の公開メタデータを削除する 2 つの Cloud Run Job（`mypage-metadata-cleanup` と `mypage-metadata-health`。管理は [`infra/mypage-platform`](../mypage-platform/README.md)）の失敗・沈黙・健全性の警告を、各環境の主要メール通知先へ通知するアラートを、両 root の `module.mypage_metadata_cleanup_alerts` で定義しています。条件と設計の理由は [モジュールの README](modules/mypage-metadata-cleanup-alerts/README.md) を参照してください。

- 有効化は非秘密の入力 `mypage_metadata_cleanup_alerts_enabled`（既定 `false`）を、その環境の `normal.tfvars.json` に `true` で記載する通常変更です。既定のままなら、両環境とも Plan は変わりません。
- 有効化には、Terraform が所有する主要メール通知先（managed 入力の `manage_primary_email=true`）が必要です。欠けていれば入力の検証で Plan が止まり、存在しない通知先を参照するアラートは作られません。
- 最初の `run` が成功する前の `health` は `never_succeeded` を警告します。誤報を避けるため、その環境で最初の `run` が成功してから有効にします。
- 有効にした Plan は `google_logging_metric` 1 件と `google_monitoring_alert_policy` 4 件の `create` だけです。必要な権限は通常の Apply 用ロール（`logging.logMetrics.*`、`monitoring.alertPolicies.*`）と Plan 用ロールの読み取り（`plan-metadata-read.json`）の範囲にあり、bootstrap の再実行は要りません。ログ一致のアラート（`condition_matched_log`）は `logging.notificationRules.create` を必要とするため使っていません。

手順は DEV・本番とも同じ形です。

1. その環境で `infra/mypage-platform` の 2 つの Job と Scheduler を Apply し、Operator のイメージを配備します。
2. `mypage-metadata-cleanup` を 1 回実行して成功させ、続く `health` の実行が `healthy` を記録することを確かめます。
3. 本番では、[主要メール通知先の採用](docs/production-readiness.md#本番の主要メール通知先の採用と通知の修復)の Apply と事後 no-op を先に終えます。通常経路は採用をほかの変更と同じ Plan に混ぜることを拒否するため、有効化は採用の後の別の変更です。DEV の通知先は所有済みです。
4. `normal.tfvars.json` に `"mypage_metadata_cleanup_alerts_enabled": true` を記載する PR を作ります。DEV はそのブランチから、本番は `main` へ取り込んだ後に `Terraform`（`component=core`、`operation=plan`）を実行し、上記の `create` 5 件だけであることを確かめます。
5. 同じ HEAD から `operation=apply` を実行し、事後 full-root no-op を確認します。Apply で、作ったばかりのログベースの指標がアラートから見つからないエラーが出た場合は、作成済みの資源を残したまま、新しい `workflow_dispatch` で Plan/Apply をやり直します（認証の条件が初回実行 `run_attempt == 1` を求めるため、`Re-run jobs` は使えません）。
6. 不在のアラートは、作成後に対象の時系列へ新しい点が届くまで評価を始めません。その前に Scheduler が止まるか起動権限を失うと、何も通知されません。そのため Apply の後、Metrics Explorer で `run.googleapis.com/job/completed_execution_count`（`result = succeeded`）に両 Job の新しい点が届いたことを、次の期限までに確かめます。
   - `mypage-metadata-health`（6 時間ごと）: Apply の完了から 6 時間と指標の遅延（数分）以内
   - `mypage-metadata-cleanup`（12 時間ごと）: Apply の完了から 12 時間と指標の遅延（数分）以内

   期限までに届かなければ、有効化を完了とせず、Scheduler・起動権限・Job の実行履歴を調べます。
7. DEV では、警告や失敗のメールが届くことも確かめます。no-op や有効なポリシーは、メールの到達を証明しません。

無効にするときは入力を `false` に戻します。5 件の `delete` になるため、同じ PR の `normal-operations.json` に各アドレスと `["delete"]` を記載します。

## MyPage リクエスト URL のログ除外（S04）

`mypage-api` のリクエストログから OAuth コールバック URL とクエリ付き `/api/` URL を除く既存の除外 `mypage-sensitive-request-url`（`_Default` sink）を、両 root の `module.mypage_request_log_exclusion` で定義しています。filter と不変条件は [モジュールの README](modules/mypage-request-log-exclusion/README.md) を参照してください。

- 有効化は非秘密の入力 `mypage_request_log_exclusion_enabled`（既定 `false`）を、その環境の `normal.tfvars.json` に `true` で記載する通常変更です。既定のままなら、Plan は変わりません。
- [Plan の検査](scripts/mypage_request_log_exclusion.py)は、この除外について、値を変えない初回の取り込みと、変更のない状態だけを通します。取り込みは、ほかの変更と同じ Plan に混ぜられません。
- 追加する権限は、Plan 用・Apply 用ロールとも `logging.exclusions.get` だけです。除外の中身を変える必要が生じたら、そのときに書き込み権限の追加と検査の変更を別途レビューします。

手順は両環境で同じです。DEV を終えてから本番へ進みます。**権限より先に有効にすると、その環境の Core の Plan（DEV では PR Plan も）がすべて失敗します。**

1. 実物を読み、`filter` と `disabled`（`false` のときは表示されない）を、project を当てはめた [`main.tf`](modules/mypage-request-log-exclusion/main.tf) と比べます。違えば先へ進みません。

   ```bash
   PROJECT=test-youtube-study-space   # 本番は youtube-study-space
   gcloud logging sinks describe _Default --project="$PROJECT" --format='json(exclusions)'
   ```

2. Plan 用・Apply 用ロールに権限を足します。bootstrap は再実行しません（DEV では WIF と GitHub Environment Secrets まで書き換え、本番では既存ロールの更新に対応しないため）。DEV の Plan 用ロールは [共通ロールへの移行](docs/plan-read-access.md) の前後で違うので、先に付与を読みます。`terraformNormalPlan` があれば移行前、`terraformDevPlanMetadataReadV1` だけなら移行後です。両方ある・どちらもない場合は、権限を足さずに止めて原因を調べます。移行前に足しても、後の移行は妨げません。

   ```bash
   # DEV だけ: Plan 用 SA に付いているロールを読む
   gcloud projects get-iam-policy test-youtube-study-space --flatten='bindings[].members' \
     --filter='bindings.members="serviceAccount:terraform-dev-normal-plan@test-youtube-study-space.iam.gserviceaccount.com"' \
     --format='value(bindings.role)'

   PLAN_ROLE=terraformNormalPlan   # DEV で移行後なら terraformDevPlanMetadataReadV1
   for role in "$PLAN_ROLE" terraformNormalApply; do
     gcloud iam roles update "$role" --project="$PROJECT" --add-permissions=logging.exclusions.get
     # 追加後の権限を読み戻し、logging.exclusions.get があることを確かめる
     gcloud iam roles describe "$role" --project="$PROJECT" --format='value(includedPermissions)' | tr ';' '\n' | grep -x logging.exclusions.get
   done
   ```

3. 入力を `true` にする PR を作ります。DEV は PR Plan か手動の Plan、本番は `main` へ取り込んだ後の Plan（`component=core`）で、`GCP_NORMAL_IMPORTS: 1` と、`GCP_NORMAL_PLAN` の `changes` が空であることを確かめます。
4. 同じ HEAD から `operation=apply` を実行し、事後 full-root no-op を確認します。
5. 合成のコールバック URL とクエリ付きの API URL がログに残らず、クエリのない URL は残ることを確かめます。

戻し方は次のとおりです。

- **Apply の前に Plan が止まった**: 入力を `false` に戻し、手順 1 の照合をやり直します。クラウドの除外は変わっていません。
- **Apply が途中で失敗した**: 取り込みが済んでいる場合があるので、入力も権限も戻さずに Plan をもう一度実行します。`GCP_NORMAL_IMPORTS` が出れば未取り込み、出ずに変更もなければ取り込み済みです。
- **足した権限を外す**: 入力が `false` で、取り込みも済んでいないことを確かめ、同じロールに `--remove-permissions=logging.exclusions.get` を実行します。取り込み後は refresh に必要なので外しません。
- **取り込み後に除外が Terraform の外で変わった・消えた**: Plan が停止します。説明文も含めて、元の内容に手で戻します。

## 完了済み移行経路の撤去

既存資源の取り込みはDEV・PRODとも完了しています。[Issue #1191](https://github.com/kani3camp/youtube-study-space/issues/1191)に実行記録を残し、
`migration-plan` / `migration-apply`、空State初期化controllerとlive `normal-e2e`を撤去しました。
固定manifestのimport経路はState復旧には使えず、通常資源追加後のStateにも対応しません。
これらを復旧用の常設コードとして維持せず、必要な過去実装はGit履歴から確認します。
再導入が必要になった場合も、現行State・HCL・IAMとの適合を新しいPRで審査します。

通常Plan/Applyは既存の管理対象・private tfvarsを維持します。既存Secretのwire schema名と4field形式は互換性のため保持し、
入力・JSON/圧縮処理、State読取とprovider schema検証は`terraform_runtime.py`を使います。
新しいimportやStateの初期化が必要な場合は、通常Applyへ流さず、目的と権限を明示して別途設計します。通常経路で許可する取り込みは、型と条件を限定した例外（メール認証設定、[本番の主要メール通知先](docs/production-readiness.md#本番の主要メール通知先の採用と通知の修復)、[MyPage リクエスト URL のログ除外](#mypage-リクエスト-url-のログ除外s04)）だけです。

## ディレクトリと現行の責務

| 場所 | 用途 |
| --- | --- |
| `environments/dev/`、`environments/prod/` | 環境別の独立root・State key・provider lock。workspaceで環境を切り替えない |
| `modules/` | 管理対象の共通Terraform modulesと既存リソース契約 |
| `scripts/`、`tests/` | 現行の設定検証、offline準備、negative / native fixtureテスト |
| `docs/` | 復旧・運用・準備判定の既存runbook。現行の判断入口は以下のリンク |
| `scripts/terraform_normal_ops.py`、`terraform_runtime.py` | 通常Plan/Applyとprivate入力・State・plan shapeの共通検査 |
| `.github/workflows/ci.yml`、`terraform.yml`、`gcp-terraform-authenticated.yml` | credentialless PR CIと、保護された本人起動の運用経路（入口は`terraform.yml`） |

## Version policy

- Terraform CLI: `.terraform-version` と各rootの `required_version` を一致させる
- Google provider: 各rootの `required_providers` と `.terraform.lock.hcl` を基準にする
- provider lockはTerraform operator / CIで使用する `linux_amd64` / `darwin_arm64` のchecksumを事前生成する
- version更新は通常のdependency変更としてPRでreviewする
- Notionにはpatch versionを複製しない

## ローカル検証

通常の検証はcredentiallessです。

```bash
python3 -B infra/gcp/tests/test_terraform_runtime.py
python3 .github/scripts/test_terraform_authenticated_workflow.py
python3 -B infra/gcp/tests/test_terraform_normal_ops.py
python3 -B infra/gcp/tests/test_terraform_normal_ops_native.py
python3 -B infra/gcp/tests/test_primary_email_adoption.py
python3 -B infra/gcp/tests/test_mypage_metadata_cleanup_alerts.py
python3 -B infra/gcp/tests/test_mypage_request_log_exclusion.py
terraform fmt -check -recursive infra/gcp
for env in dev prod; do
  (cd "infra/gcp/environments/$env" && terraform init -backend=false -lockfile=readonly && terraform validate)
done
```

PRでは GCP Terraform Validate が必要な安全契約・Terraform root/module・nativeテストを検証します。
S3 State/Versioning/locking、OIDC/WIF・分離identity、secret非漏出・通常Plan/Applyの拒否契約と対応テストを維持します。
復旧・監査は[State account recovery](docs/state-account-recovery.md)、[durable audit](docs/state-durable-audit.md)、
[認証・実行境界](docs/terraform-authentication-boundary.md)を参照してください。

## Remote state bootstrap

State infrastructureはTerraform本体の外側にある one-time bootstrap exception とします。

### Architecture

Issue #1155以降の検討を踏まえ、remote stateは AWS S3 の個人開発共通 Terraform state control plane に置きます。管理対象がGCPでもbackendを同じcloudへ置く必要はありません。

次の原則で運用します。

- 個人開発共通のstate bucketは原則1つ
- product / environmentごとにstate keyを分離する
- YouTube Study Spaceは `youtube-study-space/dev/terraform.tfstate` と `youtube-study-space/prod/terraform.tfstate`
- Terraform workspaceでdev / prodを切り替えない
- S3 backendの `use_lockfile = true` を使い、DynamoDB lockは新規採用しない
- S3 Bucket Versioningを有効化する
- S3 Block Public Accessを全面有効化する
- server-side encryptionを有効化する
- state bucketへTerraform state / lock以外のbusiness dataやartifactを置かない
- product / environmentごとにbackend IAM roleを分離し、対象state keyとlock keyだけへ最小権限を付与する
- state file本体には原則 `GetObject` / `PutObject`、lock fileには `GetObject` / `PutObject` / `DeleteObject` を許可し、bucket listも対象prefixへ制限する
- backend roleへAWS workload用の広い権限を付与しない
- 長期AWS access key / secret keyを作らない

Issue #1161で AWS Organizations 配下の専用 Terraform/state control-plane member account と `ap-northeast-1`（東京）のS3 backendをbootstrap済みです。development / production workload accountへ共通stateを置かず、production workload accountがOrganizations management / payerを兼務している構成の見直しは別scopeとします。実account ID / bucket名 / role ARN等はpublic repositoryへ保存しません。

### Public repository CI boundary

このrepositoryはpublicのため、Terraform CIを次の2段階に分離します。

**通常PR CI（credentialなし）**

- `terraform fmt`
- `terraform init -backend=false -lockfile=readonly`
- `terraform validate`
- provider lock completeness
- static / security checks

forkを含む通常PRへAWS / GCP credentialを渡しません。

**現行の認証付きplan / apply**

- GitHub OIDC → AWSの短期credentialでS3 backendへアクセスする
- GitHub OIDC / Workload Identity Federation → GCPの短期credentialでtarget workload projectへアクセスする
- long-lived AWS key / Google Service Account JSON keyをGitHub Secretsへ保存しない
- cloud側trustはrepositoryだけでなくtrusted ref / GitHub Environment / workflow等へ可能な限り限定する
- 本人初回workflow_dispatchと対象refの制限を維持し、必要なreview・保護設定を各Environmentで管理する
- plan用identityとapply用identityを分離し、それぞれのEnvironmentから専用least-privilege identityを使う
- full saved plan file / raw stateをpublic Actions artifactへuploadしない
- `terraform show -json` 等のraw sensitive outputをpublic logへ出さない
- public log / PR commentへ出すのはsanitized summaryを原則とする
- application secret valueはTerraformへ極力流さず、Secret Manager等のsecret storeとwrite-only / ephemeralな経路を優先する

外部forkのTerraformコードへcredential付きplanを自動実行しません。authenticated planをPR前に行う場合も、trusted same-repository commitを明示的なgate後に実行する設計とします。

## State recovery

backend bucketのObject Versioningを前提に、誤ったstate更新・削除時は以下の順序で停止・復旧します。

1. apply / importを停止し、対象account/environment/backend keyとnative lockを確認する
2. 対象environmentとbackend bucketを再確認する
3. S3 object VersionIdと事故前後のStateをprivateにread-only比較する
4. 復旧候補versionと現行Stateのlineage / serial / ownership / 後続writeを比較する
5. 現行Stateをprivate領域に保全し、候補versionの盲目的な上書きを禁止する
6. native lock下で現行ownershipと後続writeを保持できる、対象限定の復旧planをreviewする
7. 承認された復旧手順だけを実行し、完全な `terraform plan` とversion / lockを再検証する
8. 差分の原因が説明できるまで通常applyを再開しない

dev / prodを跨いだstate copyは行いません。
SSO/MFA、break-glass、責任者、private contactの確認は
[State account recovery runbook](docs/state-account-recovery.md)を参照します。

## Import policy

既存resourceは configuration-driven `import` block を標準とし、次の順序で実施します。

1. fresh inventory
2. resource definition
3. import block
4. `terraform plan`
5. remote実値を正しく表すまでconfigurationを修正
6. import直後のplanを原則no-opへする
7. importとは別PR / 別差分で設定改善を行う

import の受け入れ条件は以下のとおりです。

- create: 0
- update: 0
- delete: 0
- replacement: 0

bucket / BigQuery / IAM / Scheduler等でdestroyやreplacementが出た場合は停止します。

## Authentication boundary

repository validationはcloud credentialを使いません。

bootstrapや障害調査にはoperatorの短期SSO/更新可能credentialを使い、長期AWS keyやGCP SA JSON keyを作りません。

通常運用では認証をCIへ寄せます。

- S3 backend: GitHub OIDC → AWS IAM role
- GCP provider: GitHub OIDC / Workload Identity Federation → GCP
- ローカルのauthenticated `plan` / state operationはmigration・障害調査等の例外用途とし、AWS SSO / Google ADC等の短期・更新可能credentialを使う
- public PR CIはcredentiallessを維持する
- DEV通常操作は専用WIF/SAとPlan/Apply別Environment・least privilegeを使う。DEV Environmentはbranchで制限せず、ownerの任意の非`main`ブランチとownerのPR Planをクラウドtrustのactor検査で許可する
- Productionの既存importおよび通常CRUDは`main`へ固定し、通常CRUDには別途Production用認証設定と実Plan/Apply検証を要求する

既存AWS runtime → GCP WIFとはTerraform CI trustを分離します。

## Production boundary

Production 適用時は以下の条件を守ります。

- 最初のimportは同resource typeをdevで確立してから
- 本人初回workflow_dispatch限定。実行前の準備判定は[Production runbook](docs/production-readiness.md)に従う
- import直後の想定外diffをapplyしない
- destructive planは停止


## 関連する運用課題

State復旧と継続監査は、通常のPlan/Applyとは別に運用します。
実装・有効化・費用判断の状況は対応するIssueで追跡し、設計案を有効化済みと扱いません。

- [Recovery運用 #1165](https://github.com/kani3camp/youtube-study-space/issues/1165) / [State recovery runbook](docs/state-account-recovery.md)
- [Durable audit #1166](https://github.com/kani3camp/youtube-study-space/issues/1166) / [設定案](docs/state-durable-audit.md)
- [Privacy cleanup #983](https://github.com/kani3camp/youtube-study-space/issues/983) / [Privacy runbooks](../../docs/privacy/)

## 実行記録と変更履歴

設定readback・実施日時・対象SHA・CI/レビュー・Plan/Apply結果・未検証事項は、対応PRとActionsへ記録します。
本書には現在の運用手順と制約を置き、一時点の実測値や進捗を複製しません。

- [DEV通常運用の導入・実設定・検証（PR #1382）](https://github.com/kani3camp/youtube-study-space/pull/1382)
- [独自証跡の撤廃と認証境界の変更（PR #1373）](https://github.com/kani3camp/youtube-study-space/pull/1373)
- [既存State移行と採用結果（Issue #1191）](https://github.com/kani3camp/youtube-study-space/issues/1191#issuecomment-6233630058)
- [旧経路の整理方針（Issue #1191）](https://github.com/kani3camp/youtube-study-space/issues/1191#issuecomment-6244637630)
- [移行当時のコード・runbook（固定コミット）](https://github.com/kani3camp/youtube-study-space/tree/2a92a8874f8d56077d5bb6edf4ef00cfaf7cc908/infra/gcp)

過去の手順を再実行する場合は、現在の実装・認証済み実環境・復旧契約を確認します。
