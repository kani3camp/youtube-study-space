## AWS SSO（認証）

プロファイルが IAM Identity Center（旧 AWS SSO）経由（`~/.aws/config` に `sso_session` などがある）のときは、**トークンの期限切れで CDK や AWS CLI が失敗する**。その場合は再ログインする。

```text
aws sso login --profile プロファイル名
```

動作確認:

```text
aws sts get-caller-identity --profile プロファイル名
```

## Useful commands

それぞれ `--profile プロファイル名` を付加する（場合によっては region も指定する）。

- `pnpm build` compile typescript to js
- `pnpm watch` watch and compile
- `pnpm test` perform the jest unit tests
- `pnpm cdk:bootstrap` 当該 AWS アカウント環境で初めての場合
- `pnpm cdk:deploy` deploy this stack to your default AWS account/region
- `pnpm cdk:diff` compare deployed stack with current state
- `pnpm cdk:synth` emits the synthesized CloudFormation templates（`AwsCdkStack` と GitHub OIDC 信頼スタック。テンプレートを表示するときはスタック名を指定する）

## Google Cloud WIF / CDK deploy

AWS上のLambda/FargateからGoogle CloudへアクセスするワークロードはWorkload Identity Federationを使用する。WIF用CloudFormationパラメータは必須で、空文字はデプロイ前に拒否される。

このリポジトリは Online Study Space の実システム用なので、秘密ではない環境識別子は正本として管理する。AWS access key / secret access key / session token、Google service account private key / JSON key、OAuth client secret、API token、passwordなどの秘密値はコミットしない。

| Env | AWS profile | AWS account | GCP project | GCP project number | Google service account |
| --- | --- | --- | --- | --- | --- |
| dev | `soraride-dev` | `657533259235` | `test-youtube-study-space` | `48101442817` | `test-youtube-study-space@appspot.gserviceaccount.com` |
| prod | `soraride-prod` | `652333062396` | `youtube-study-space` | `906336399194` | `youtube-study-space@appspot.gserviceaccount.com` |

両環境ともWorkload Identity Poolは `aws-runtime`、Providerは `aws-provider`、CloudFormation stackは `AwsCdkStack`。

以下は **macOS の zsh/bash と Windows PowerShell で同じまま実行できるよう、シェル固有の改行継続や変数を使わない1行コマンド**にしている。リポジトリルートから実行する場合は最初に `cd aws-cdk` する。

### dev

```text
cd aws-cdk
aws sso login --profile soraride-dev
pnpm cdk:diff AwsCdkStack --profile soraride-dev --parameters "AwsCdkStack:GoogleCloudProject=test-youtube-study-space" --parameters "AwsCdkStack:GcpWifAudience=//iam.googleapis.com/projects/48101442817/locations/global/workloadIdentityPools/aws-runtime/providers/aws-provider" --parameters "AwsCdkStack:GcpWifServiceAccountEmail=test-youtube-study-space@appspot.gserviceaccount.com"
pnpm cdk:deploy AwsCdkStack --profile soraride-dev --require-approval never --parameters "AwsCdkStack:GoogleCloudProject=test-youtube-study-space" --parameters "AwsCdkStack:GcpWifAudience=//iam.googleapis.com/projects/48101442817/locations/global/workloadIdentityPools/aws-runtime/providers/aws-provider" --parameters "AwsCdkStack:GcpWifServiceAccountEmail=test-youtube-study-space@appspot.gserviceaccount.com"
```

`cdk:diff` の内容を確認してから `cdk:deploy` を実行する。

### dev batch imageだけのoffline候補

共有 `system/` の変更は通常synthでLambda assetにも波及する。履歴writer guardの限定更新では、
既存deployed template、CDK artifact、stack receiptと同一ECR repositoryのcandidate/previous
digestをprivateに揃え、`pnpm batch:prepare-candidate --input /private/input.json --out /private/fresh-output`
でcandidate/rollback assemblyを生成する。操作はlocalのみで、image pushやdeployは実行しない。
source synthによる合成fixtureの検証をlive差分の検証と混同しない。

共有familyの日次3処理と手動3処理を含め、ACTIVE revision登録が全family参照へ及ぼす影響を
reviewする。Image変更はtask replacementで、rollbackもprevious digestを使う新revisionになる。
移行当時の入力・承認条件と生成物の記録は[dev history decision packet（固定コミット）](https://github.com/kani3camp/youtube-study-space/blob/2a92a8874f8d56077d5bb6edf4ef00cfaf7cc908/infra/gcp/docs/development-history-ready-packet.md#offline-managed-batch-deployment-candidate)を参照。
これは**歴史的なレビュー資料であり、現行の実行承認ではない**。再利用するときは現行CDK source、実deployed template・receipt、全family参照、digest、費用とrollback条件を別途照合する。

### prod

```text
cd aws-cdk
aws sso login --profile soraride-prod
pnpm cdk:diff AwsCdkStack --profile soraride-prod --parameters "AwsCdkStack:GoogleCloudProject=youtube-study-space" --parameters "AwsCdkStack:GcpWifAudience=//iam.googleapis.com/projects/906336399194/locations/global/workloadIdentityPools/aws-runtime/providers/aws-provider" --parameters "AwsCdkStack:GcpWifServiceAccountEmail=youtube-study-space@appspot.gserviceaccount.com"
pnpm cdk:deploy AwsCdkStack --profile soraride-prod --require-approval never --parameters "AwsCdkStack:GoogleCloudProject=youtube-study-space" --parameters "AwsCdkStack:GcpWifAudience=//iam.googleapis.com/projects/906336399194/locations/global/workloadIdentityPools/aws-runtime/providers/aws-provider" --parameters "AwsCdkStack:GcpWifServiceAccountEmail=youtube-study-space@appspot.gserviceaccount.com"
```

`cdk:diff` の内容を確認してから `cdk:deploy` を実行する。

## GitHub Actions からのデプロイ（OIDC）

DEV の `AwsCdkStack` は、GitHub Actions の `Deploy AWS CDK`（[`deploy-aws-cdk.yml`](../.github/workflows/deploy-aws-cdk.yml)）から長期の AWS 認証情報なしでデプロイできる。手元からの `pnpm cdk:deploy`（上記）も引き続き使える。本番は未対応（後述の手順で追加する）。

### 境界

このリポジトリは公開リポジトリで、Actions のログは誰でも読める。次の境界を守る。

| 境界 | 実装 |
| --- | --- |
| 起動 | `workflow_dispatch` だけ。`pull_request` / `pull_request_target` / `push` からは AWS 認証へ到達しない。資格情報は reusable の [`aws-cdk-authenticated.yml`](../.github/workflows/aws-cdk-authenticated.yml) の中だけで取得する |
| 認証前の検査 | [`aws_cdk_deploy.py`](../.github/scripts/aws_cdk_deploy.py) が、owner の初回 `workflow_dispatch`・repository/owner の数値 ID・ref・呼び出し元 workflow・SHA と、Environment の変数（アカウント ID・ロール ARN・リージョン）を検査する。認証後は `sts get-caller-identity` で期待アカウントの対象ロールであることを確かめる |
| OIDC 信頼 | `aud = sts.amazonaws.com`、リポジトリのカスタム `sub`（`repository_id`・`repository_owner_id`・`environment`・`ref`・`workflow_ref`・`job_workflow_ref`・`event_name`）、owner の `actor_id` を `StringEquals` で完全一致させる。ワイルドカードは使わない。`sub` に `workflow_ref` と `job_workflow_ref` が入るため、呼び出し元と reusable の両 workflow・`dev` ブランチ・Environment に固定される |
| IAM 権限 | GitHub が引き受けるロールは、同じアカウント・リージョンの CDK bootstrap ロール（`deploy` / `file-publishing` / `image-publishing` / `lookup`）への `sts:AssumeRole` だけを持つ |
| GitHub Environment | `aws-cdk-dev-deploy`。デプロイできるブランチは `dev` だけ。Secret は置かず、識別子だけを Environment の変数に置く |
| デプロイ対象 | `cdk diff` / `cdk deploy AwsCdkStack --exclusively` だけ。OIDC 信頼スタックはワークフローから変更しない |
| ログ | 秘密値はテンプレートに置かない（OpenAI キーは Secrets Manager、API キーの値は AWS が生成）。Lambda/ECS の環境変数とパラメータは [`deploy-log-exposure.test.ts`](test/deploy-log-exposure.test.ts) の許可リストで固定する。デプロイ後のスタック出力（エンドポイント URL など）の値は公開ログから省く。アカウント ID は `configure-aws-credentials` がマスクする |

正本は [`deploy/github-deploy-targets.json`](deploy/github-deploy-targets.json)。信頼ポリシー（[`lib/github-oidc-deploy-stack.ts`](lib/github-oidc-deploy-stack.ts)）と認証前の検査が同じファイルを読む。合成結果は [`github-oidc-deploy.test.ts`](test/github-oidc-deploy.test.ts)、ワークフローと検査は [`test_ci_aws_cdk_deploy.py`](../.github/scripts/test_ci_aws_cdk_deploy.py) で固定する。workflow のファイル名・Environment 名・ブランチを変えると `sub` が変わるため、信頼スタックの再適用が必要になる。

#### 残るリスク

CDK の `deploy` ロールは CloudFormation に `cfn-exec-role` を渡す。既定の bootstrap ではこのロールが AdministratorAccess を持つため、ワークフローからのデプロイはアカウント内の任意のリソースを変更できる。ワークフローとテンプレートを `dev` ブランチのレビューで管理し、`deploy` ロールの引き受けを上記の `sub` に限定することで抑える。`cfn-exec-role` の権限を絞るには `cdk bootstrap --cloudformation-execution-policies` の見直しが必要で、この経路の範囲外とする。

### 前提（CDK bootstrap）

- `cdk.json` に qualifier の指定はなく、既定の `hnb659fds` を使う。bootstrap ロール名は `cdk-hnb659fds-<種類>-role-<アカウント ID>-<リージョン>`（リージョンは `ap-northeast-1`）。
- bootstrap ロールの信頼ポリシーは既定で同じアカウントの IAM プリンシパルを信頼する。`cdk bootstrap --trust` などで変えている場合は、GitHub 用ロールから引き受けられることを確認する。
- 信頼スタックは bootstrap と同じリージョンへ適用する（ロール ARN のリージョンにスタックのリージョンを使う）。

### 初回設定（オーナーが一度だけ行う）

AWS の IAM と GitHub の設定を変更するため、DEV アカウントの管理者権限を持つオーナーが手元で行う。ワークフローからは行わない。

1. リポジトリの OIDC `sub` テンプレートが信頼ポリシーと同じ claim の並びであることを確認する。

   ```text
   gh api repos/kani3camp/youtube-study-space/actions/oidc/customization/sub
   ```

   `use_default` が `false`、`include_claim_keys` が `repository_id`, `repository_owner_id`, `environment`, `ref`, `workflow_ref`, `job_workflow_ref`, `event_name` の順であること。

2. DEV アカウントに GitHub の OIDC プロバイダーがあるかを確認する。Terraform State 用ロールなどですでに作られていれば `false`、なければ `true` を次の手順で指定する。

   ```text
   aws iam list-open-id-connect-providers --profile soraride-dev
   ```

3. 信頼スタックを適用する（`CliCredentialsStackSynthesizer` のため、手元の管理者資格情報で直接デプロイされる）。

   ```text
   cd aws-cdk
   aws sso login --profile soraride-dev
   pnpm cdk:diff AwsCdkGitHubDeployDev --profile soraride-dev --region ap-northeast-1 --parameters "AwsCdkGitHubDeployDev:CreateGitHubOidcProvider=false"
   pnpm cdk:deploy AwsCdkGitHubDeployDev --profile soraride-dev --region ap-northeast-1 --parameters "AwsCdkGitHubDeployDev:CreateGitHubOidcProvider=false"
   ```

   出力 `GitHubCdkDeployRoleArn` が `arn:aws:iam::<アカウント ID>:role/youtube-study-space-aws-cdk-deploy-dev` であることを確認する。作成した OIDC プロバイダーは他のロールと共有するため、スタックを削除しても残す（`Retain`）。

4. GitHub Environment `aws-cdk-dev-deploy` を作り、デプロイできるブランチを `dev` だけにする。

   ```text
   gh api -X PUT repos/kani3camp/youtube-study-space/environments/aws-cdk-dev-deploy --input - <<'JSON'
   {"deployment_branch_policy": {"protected_branches": false, "custom_branch_policies": true}}
   JSON
   gh api -X POST repos/kani3camp/youtube-study-space/environments/aws-cdk-dev-deploy/deployment-branch-policies -f name=dev -f type=branch
   ```

5. Environment の変数（Secret ではない）を設定する。

   | 変数 | 値 |
   | --- | --- |
   | `AWS_CDK_ACCOUNT_ID` | DEV の AWS アカウント ID（12 桁） |
   | `AWS_CDK_DEPLOY_ROLE_ARN` | 手順 3 の `GitHubCdkDeployRoleArn` |
   | `AWS_CDK_REGION` | `ap-northeast-1` |

   ```text
   gh variable set AWS_CDK_ACCOUNT_ID --env aws-cdk-dev-deploy --body "<アカウント ID>"
   gh variable set AWS_CDK_DEPLOY_ROLE_ARN --env aws-cdk-dev-deploy --body "<ロール ARN>"
   gh variable set AWS_CDK_REGION --env aws-cdk-dev-deploy --body "ap-northeast-1"
   ```

6. Actions の実行保護（[workflow 設計 3.6](../docs/development/ci-cd-workflows.md#36-actions-の実行保護オーナー設定)）に、`deploy-aws-cdk.yml`（owner / `workflow_dispatch`）と `aws-cdk-authenticated.yml`（owner / `workflow_call`）を登録し、「Block unregistered workflows」の除外リストにも加える。登録しないと `startup_failure` で起動しない。

7. `dev` ブランチから `mode=diff` で実行し、認証と差分の表示を確認してから `mode=deploy` を実行する。

### 実行

```text
gh workflow run deploy-aws-cdk.yml --ref dev -f environment=development -f mode=diff
gh workflow run deploy-aws-cdk.yml --ref dev -f environment=development -f mode=deploy
```

- 同じ Run の中で、資格情報の取得前に `aws-cdk` のテストと `cdk synth`（`ci-infra.yml`）を実行する。
- `deploy` は `--require-approval broadening` で実行する。IAM やセキュリティグループを広げる変更があると、CI では確認できないため差分を表示して失敗する。差分をログで確認し、意図した変更であれば `approve_security_changes=true` を付けて実行し直す（`--require-approval never`）。
- パラメータは `deploy/github-deploy-targets.json` の DEV の値を渡す。`AlarmEmail` は渡さず、CloudFormation の前回値を使う（手元で `--parameters AlarmEmail=...` を指定して変更する）。
- Re-run は使わない。owner の初回実行だけを許可しているため、やり直すときは新しく起動する。

### 本番を追加するとき

本番は未対応。追加するときは次をそろえる。

- `deploy/github-deploy-targets.json` に `production` を追加する（`ref` は `refs/heads/main`、Environment は `aws-cdk-prod-deploy`、ロール名は `youtube-study-space-aws-cdk-deploy-prod`、パラメータは本番の GCP 値）。`bin/aws-cdk.ts` は全対象の信頼スタックを作る。
- `deploy-aws-cdk.yml` の `environment` の選択肢と、`select` ジョブのブランチ固定（`production:refs/heads/main`）を追加し、DEV 限定を固定しているテストを更新する。
- 本番アカウントで同じ初回設定を行う。Environment `aws-cdk-prod-deploy` は `main` だけに制限し、承認者（Required reviewers）を必須にして、管理者のバイパスを無効にする。

## 日次バッチと通知の運用メモ

- 日次バッチ: EventBridge Scheduler が **00:00 JST** に `start_daily_batch` を実行 → Step Functions 起動。**SFN は先頭で 15 秒 Wait** したうえで ECS Fargate を直列実行（`reset-daily-total` → `update-rp` → `transfer-bq`）。
- 定時実行では各ジョブの進捗・件数を CloudWatch Logs に記録し、全ジョブが成功したときに `BatchCompletionTopic` 経由で Discord へ完了を1件送信。
- 失敗通知は SNS Topic 経由で `sns_notify_discord` Lambda が Discord へ送信。
- Lambdaの Errors>0 と Step Functions ExecutionsFailed>0 のアラームをSNSに連携。
- 主要出力（CfnOutput）:
  - `BatchClusterArn`, `DailyBatchTaskDefinitionArn`, `BatchSecurityGroupId`, `BatchPublicSubnetIds`, `BatchVpcId`, `DailyBatchStateMachineArn`
- `AlarmEmail` パラメータにメールアドレスを指定すると、`AlarmsTopic` に Email subscription を追加する。未指定の場合は Email subscription を作らない。
  - メール通知も有効にして deploy する例:
    ```text
    pnpm cdk:deploy --profile プロファイル名 --parameters AlarmEmail=notify@example.com
    ```
  - 初回のみ、指定したメールに AWS から届く **Confirm subscription** のリンクを開いて承認する。コンソールから行う場合は **SNS → Topics → `AlarmsTopic` に相当するトピック → Subscriptions** で Pending を Confirm する。

### ローカルQAファイルとイメージ作成範囲

Lambda/FargateのCDKアセットは、ローカルに導入したツールや非公開QA記録を含む `**/node_modules` をステージング時に除外する。Dockerコンテキストの除外範囲をGitの除外設定だけに依存させない。テストでは、実ステージングにQA記録がないこと、記録の追加前後でアセットタグが変わらないこと、書き込み処理のソース変更が両イメージに反映されることを検証する。ソースアセットのタグ一致だけで実イメージとの一致や配備済みとみなさず、不変ダイジェストとビルド・配備記録を別途照合する。