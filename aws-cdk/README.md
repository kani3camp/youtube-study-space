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
- `pnpm test` perform the jest unit tests（並列数は `jest.config.js` の `maxWorkers: 2` に制限している。最も重いテストファイルが約 2GB 使うため。型の検査は、jest がテストの前に一度だけ走らせる `tsc` が行う。`pnpm exec jest` のように直接起動したときも同じ。実行中の一時ファイルは実行ごとの `cdk-jest-*` ディレクトリに集め、終了時に削除する。`kill -9` で中断すると残るので、その場合は自分の `cdk-jest-*` を手で消す）
- `pnpm cdk:bootstrap` 当該 AWS アカウント環境で初めての場合
- `pnpm cdk:deploy` deploy this stack to your default AWS account/region
- `pnpm cdk:diff` compare deployed stack with current state
- `pnpm cdk:synth` emits the synthesized CloudFormation template（`AwsCdkStack` だけ。GitHub OIDC 信頼スタックは `-c githubOidcTrust=true`、本番専用実行ロールスタックは `-c githubExecution=production`、手元の管理者資格情報から `AwsCdkStack` の `RoleARN` を本番専用実行ロールへ切り替えるときは `-c productionAdminExecRole=true` を付ける）
- `pnpm --silent prod:check-template-match <get-template の出力> cdk.out/AwsCdkStack.template.json` 本番 `AwsCdkStack` のデプロイ済みテンプレートと合成済みテンプレートの全体が、日次バッチ SFN の既知の `?` 化を除いて一致するかを確かめる（結果の固定行だけを出力し、不一致なら非ゼロで終了する）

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

DEV および本番の `AwsCdkStack` は、GitHub Actions の `Deploy AWS CDK`（[`deploy-aws-cdk.yml`](../.github/workflows/deploy-aws-cdk.yml)、オーナー専用）から長期の AWS 認証情報なしでデプロイできる。DEV だけは、DEV 専用の入口 `Deploy AWS CDK (development)`（[`deploy-aws-cdk-dev.yml`](../.github/workflows/deploy-aws-cdk-dev.yml)）からも、オーナーと AI 用アカウントがデプロイできる（[DEV 専用の入口](#dev-専用の入口deploy-aws-cdk-devyml)）。手元からの `pnpm cdk:deploy`（上記）も引き続き使える。

本番の自動デプロイは、共有 CDK bootstrap の管理者実行ロールを使わず、**既存の画像 Lambda 7 本の `Code.ImageUri` 更新と、既存の `DailyBatchTaskDefinition` の `ContainerDefinitions[0].Image` 更新だけ**に限定している。これに連動する 4 つの Step Functions インラインポリシーの参照再評価（`Evaluation` は `Dynamic` / `Static` のいずれもありうる）と、変更済み Lambda の `.Arn` を `Fn::GetAtt` で参照する既存下流リソースの動的伝播は、対象リソースのテンプレート本文が完全に無変更の場合に限って許容する。CDK が合成時に付ける `AWS::CDK::Metadata`（`CDKMetadata`）は、`Properties.Analytics` に合成した Node.js の版などが入り、コードを変えなくても Node.js の版を上げるだけで値が変わる。そのため、適用済みと合成側の両方で型が `AWS::CDK::Metadata`、`Properties` が `Analytics` の文字列 1 つだけで、ほかの属性が完全一致する場合に限り、`Analytics` の値の直接変更を許容する（論理 ID ではなく型で判定する）。CloudFormation はこの変更を `Replacement=Conditional`・`RequiresRecreation=Conditionally`・`Evaluation=Static`・`ChangeSource=DirectModification` として返すため（DEV での実測）、変更セットでは `Replacement` が `False` / `Conditional` / 未指定、`RequiresRecreation` が `Never` / `Conditionally`、`Evaluation=Static`、`CausingEntity` なしの `Properties.Analytics` の変更に限って許し、`Replacement=True` や `RequiresRecreation=Always` は拒否する。`AWS::CDK::Metadata` は AWS 側の実体を持たないため、`Conditional` でも稼働中のリソースは置き換わらない。新規リソースの作成・削除・ネットワーク・その他 IAM・Lambda 権限・API Gateway・Secrets Manager・EventBridge Scheduler・マクロ/ネストスタックの静的変更は変更セット実行前に拒否する（管理者が手元から適用する）。

### 境界

このリポジトリは公開リポジトリで、Actions のログは誰でも読める。次の境界を守る。

| 境界 | 実装 |
| --- | --- |
| 起動 | `workflow_dispatch` だけ。`pull_request` / `pull_request_target` / `push` からは AWS 認証へ到達しない。入口は、オーナー専用で DEV と本番を選べる `deploy-aws-cdk.yml` と、DEV だけの `deploy-aws-cdk-dev.yml` の 2 つ。どちらも資格情報は同じ reusable の [`aws-cdk-authenticated.yml`](../.github/workflows/aws-cdk-authenticated.yml) の中だけで取得する |
| デプロイ先の固定 | DEV（`657533259235`）および本番（`652333062396`）と `ap-northeast-1` を正本に固定し、次の 4 か所で使う。(1) 信頼スタック・本番実行ロールスタックは CDK の `env` とロール ARN にこの値を持ち、他のアカウント・リージョンの資格情報では CDK が適用を拒否する。(2) Environment の変数（アカウント ID・ロール ARN・リージョン）が正本と一致しなければ認証前に止める。(3) 認証後は `sts get-caller-identity` で正本のアカウントの対象ロールであること、`AWS_REGION` / `AWS_DEFAULT_REGION` が正本のリージョンであることを確かめる。(4) CDK（toolkit-lib）には正本のリージョンを既定リージョン（`--region` 相当）と `AWS_REGION` / `AWS_DEFAULT_REGION` で明示して渡す |
| 認証前の検査 | [`aws_cdk_deploy.py`](../.github/scripts/aws_cdk_deploy.py) が、入口の workflow とその入口で許された actor の初回 `workflow_dispatch`（数値 ID と起動者の login の組）・repository/owner の数値 ID・ref（DEV は `dev`、本番は `main`）・SHA と、承認 SHA を検査する。`deploy-aws-cdk.yml` はオーナーだけ、`deploy-aws-cdk-dev.yml` は DEV だけでその許可リストの actor だけを通す。本番 `deploy` では全実行で `approved_sha` が実行コミットと一致することを必須とし、`approve_security_changes=true` は拒否する。DEV の `approve_security_changes=true` は `deploy-aws-cdk.yml`（オーナー）でだけ受け付ける |
| 認証後の本番スタック検査 | 本番では認証直後（`aws_cdk_deploy.py identity`）にモード別の専用 stack ロール（`diff` は `youtube-study-space-aws-cdk-stack-diff-prod`、`deploy` は `youtube-study-space-aws-cdk-stack-prod`）を引き受け、`AwsCdkStack` の現行 `RoleARN` が専用の制限実行ロール（`youtube-study-space-aws-cdk-cfn-exec-prod`）に切り替わっていることを確認する。既定の管理者 bootstrap 実行ロールのままなら即座に停止する |
| 実行ロールの権限の確認 | 本番の `diff` と `deploy` は、合成したテンプレートのイメージ更新に必要な権限・コードのポリシー・AWS に適用済みのポリシーの 3 つが一致し、実行ロールにほかのポリシーや Permissions Boundary が付いていないことを確かめる（[`production-execution-requirements.ts`](lib/production-execution-requirements.ts)）。`diff` は差分の結果に続けて、`deploy` は変更セットを作る前に、一致しなければ `FAILURE execution-role-unverified` で失敗する。詳しくは[実行ロールの権限を変えるとき](#実行ロールの権限を変えるとき) |
| OIDC 信頼 | `aud = sts.amazonaws.com`、リポジトリのカスタム `sub`（`repository_id`・`repository_owner_id`・`environment`・`ref`・`workflow_ref`・`job_workflow_ref`・`event_name`）、`actor_id` を `StringEquals` で完全一致させる。ワイルドカードは使わない。`deploy-aws-cdk.yml` の `workflow_ref` を持つ statement は、DEV・本番とも `actor_id` がオーナー 1 人。DEV のロールだけに、`deploy-aws-cdk-dev.yml` の `workflow_ref` を持つ statement を別に置き、その `actor_id` を DEV 専用の入口の許可リスト（配列は OR）にする。`sub` に `environment`・`workflow_ref`・`job_workflow_ref` が入るため、本番の `diff`（`aws-cdk-prod-diff`）と `deploy`（`aws-cdk-prod-deploy`）の 2 ロールは OIDC 信頼条件で完全に分離される |
| IAM 権限（DEV） | GitHub が引き受けるロール（`youtube-study-space-aws-cdk-deploy-dev`）は、DEV アカウント・リージョンの CDK bootstrap ロール（`deploy` / `file-publishing` / `image-publishing` / `lookup`）への `sts:AssumeRole` だけを持つ |
| IAM 権限（本番） | 共有 CDK bootstrap は変更しない。本番 Terraform（[認証・実行境界](../infra/gcp/docs/terraform-authentication-boundary.md)）と同様に、スタック変更を実行しない `diff` と適用の `deploy` で Environment・OIDC ロール・stack ロール・S3 テンプレート配置経路を分離する。`diff` 用ロール（`youtube-study-space-aws-cdk-diff-prod`）は共有 bootstrap ロールを一切引き受けず、diff 専用テンプレート公開ロール（`youtube-study-space-aws-cdk-file-diff-prod`、bootstrap バケットの `cdk-diff/*.json` への `PutObject` と同プレフィックスの `ListBucket` のみ、削除権限・`*.zip`・ルート `*.json` への権限は一切なし）と diff 専用 stack ロール（`youtube-study-space-aws-cdk-stack-diff-prod`、`cdk-diff-change-set-*` の `CreateChangeSet`（`RoleArn`・`TemplateUrl=cdk-diff/*.json` 限定、`ChangeSetType=IMPORT` 拒否）・`DescribeChangeSet`・`DeleteChangeSet` と `AwsCdkStack` の参照、専用実行ロール 1 つの設定の読み取り（`iam:GetRole`・`iam:ListRolePolicies`・`iam:ListAttachedRolePolicies`・`iam:GetRolePolicy`）のみで `ExecuteChangeSet`・`gha-*` は一切なし）だけを引き受ける。`deploy` 用ロール（`youtube-study-space-aws-cdk-deploy-prod`）は `file-publishing` / `image-publishing` と `deploy` 専用 stack ロール（`youtube-study-space-aws-cdk-stack-prod`、`AwsCdkStack` の `gha-*` 変更セットの作成・参照・一覧・削除・実行、`CreateChangeSet` 時の `RoleArn`・`TemplateUrl`（bootstrap バケット `*.json` 限定・`cdk-diff/*` 明示拒否）・`ChangeSetType=IMPORT` 拒否、`iam:PassRole` と設定の読み取り（`diff` と同じ 4 つ）は専用実行ロールのみ）を引き受ける。専用実行ロールは別スタック（`AwsCdkGitHubExecutionProd`）で管理し、実リソース ARN を公開リポジトリに列挙せず手元の `list-stack-resources` から論理 ID と型の許可リストで読み込む |
| GitHub Environment | DEV は `aws-cdk-dev-deploy`（`dev` ブランチのみ）。本番は `diff` 用の `aws-cdk-prod-diff`（`main` ブランチのみ・実行権限なし、`cdk-diff/*.json` 配置と `cdk-diff-change-set-*` 作成/削除のみ）と `deploy` 用の `aws-cdk-prod-deploy`（`main` ブランチのみ・承認必須・管理者バイパス禁止）に分離する。Secret は置かず、識別子だけを各 Environment の変数に置く |
| デプロイ対象と変更セット検査 | [`bin/github-deploy.ts`](bin/github-deploy.ts)（`@aws-cdk/toolkit-lib`）で `AwsCdkStack` だけを選び（`--exclusively` 相当）、変更セットで diff / deploy する。diff は `fallbackToTemplate: false` とし、`AlarmEmail` 等の既存パラメータ値をデプロイ済みスタックから引き継いで deploy と同じ実効パラメータで評価する。本番 `deploy` はまず既存の残留 `gha-*` 変更セットをすべて削除したうえで `execute: false` で `gha-<run id>-<attempt>` を作成し、(1) 変更セット自身の Original テンプレート（`GetTemplate --change-set-name`）が合成済みテンプレートと一致すること（`dailybatchsfn40EFB89E` の既知完了通知 `Message` / `Subject` における非 ASCII → `?` の読み戻し変換を除く完全一致）、(2) 変更セットの実パラメータが正本とデプロイ済みスタックに一致すること、(3) プロパティ値なしで読み直した `DescribeChangeSet` の全件・許可フィールド以外すべてを完全一致比較するテンプレート全体比較（最上位の `Rules`/`Description`/`Metadata`、リソースキー集合、各リソースの `DeletionPolicy`/`UpdateReplacePolicy`/`DependsOn` 等を含む）・マクロ検査（`Transform` および任意の箇所の `Fn::Transform` を拒否）のすべてを満たすことを確認したときだけ検証済み変更セット ID（ARN）を `execute-change-set` に渡す。拒否時は作成した変更セットを削除する。OIDC 信頼スタックと本番実行ロールスタックはワークフローから変更しない |
| ログ | 秘密値はテンプレートに置かない（OpenAI キーは Secrets Manager、API キーの値は AWS が生成）。Lambda/ECS の環境変数とパラメータは [`deploy-log-exposure.test.ts`](test/deploy-log-exposure.test.ts) の許可リストで固定する。CDK の出力は stdout / stderr ごと捨て、固定コードだけを出す（次節） |

正本は [`deploy/github-deploy-targets.json`](deploy/github-deploy-targets.json)。信頼ポリシー（[`lib/github-oidc-deploy-stack.ts`](lib/github-oidc-deploy-stack.ts)）、本番実行ロール（[`lib/github-production-execution.ts`](lib/github-production-execution.ts)）、認証前の検査が同じファイルを読む。合成結果は [`github-oidc-deploy.test.ts`](test/github-oidc-deploy.test.ts)、ランナーと変更セット検査は [`github-deploy-runner.test.ts`](test/github-deploy-runner.test.ts)、ワークフローと検査は [`test_ci_aws_cdk_deploy.py`](../.github/scripts/test_ci_aws_cdk_deploy.py) で固定する。workflow のファイル名・Environment 名・ブランチを変えると `sub` が変わるため、信頼スタックの再適用が必要になる。

#### 公開ログに出すもの

CDK の出力には、デプロイ済みテンプレートとの差分本文（既存の環境変数名や値を含みうる）、CloudFormation の失敗理由、エラー本文、スタック出力の値（複数行を含む）、docker build の出力が混ざる。これらは書式が固定されておらず、文字列を解析して要約すると、値を取りこぼしたり件数を誤ったりする。そのため CDK の CLI は使わず、`@aws-cdk/toolkit-lib`（AWS 公式の CDK のプログラム用 API）で実行し、文字列を解析せずに判定する。

- [`lib/github-deploy-runner.ts`](lib/github-deploy-runner.ts) の IoHost は何も出力しない。差分の判定には `CDK_TOOLKIT_I4002`（スタックごとの差分）の `numStacksWithChanges` と `permissionChanges` だけを使う。失敗は例外の型と名前（`ToolkitError` の名前、`cause` の先の AWS SDK 例外の名前）だけで分類し、`message` と `stack` は読まない。
- `docker build` のように IoHost を通らない出力もあるため、[`aws_cdk_deploy.py`](../.github/scripts/aws_cdk_deploy.py) はランナーの stdout / stderr を捨てて起動する。ランナーは固定コードだけを一時ディレクトリの結果ファイルに書き、`aws_cdk_deploy.py` が許可リストと照合してから出力する。結果ファイルと `cdk.out` は一時ディレクトリごと消す。
- 公開する行の集合と組み合わせの規則は、TypeScript と Python の両方のテストで完全に列挙して固定している。規則に合わない結果は、中身を出さずに `FAILURE unclassified` / `RESULT failed` にする。
  - 最後の行だけが `RESULT` で、終了コードと一致する。`FAILURE` は 1 つまでで、`FAILURE` があれば `RESULT failed`、なければ `RESULT ok`。
  - 変更の状態（`NO_CHANGES` / `CHANGES_PRESENT` / `CHANGES UNKNOWN`）は、成功したときはちょうど 1 つ、失敗したときは 1 つまで。
  - `SECURITY_CHANGES` は `CHANGES_PRESENT` か `CHANGES UNKNOWN` と一緒のときだけ。
- Job Summary（`cdk` ジョブ）には、ログに出した行と同じ行を、固定の短い日本語の説明を添えて出す。`diff` と `deploy`、DEV と本番のどれでも、失敗したときも出る。
  - 書くのは `aws_cdk_deploy.py` だけで、照合を通った行と、同じファイルにある説明（`SUMMARY_DESCRIPTIONS`・`SUMMARY_RESULTS`）のほかは書かない。規則に合わない結果は、ログと同じく `FAILURE unclassified` / `RESULT failed` になる。
  - Job Summary に書けなくても、ログの出力と終了コードは変わらない。
  - CDK の実行より前で止まったとき（資格情報の取得前の検査と `cdk synth`、認証、ロールの確認など）や、実行が途中で打ち切られたときは、この結果は出ない。結果がないことを成功や変更なしと扱わず、止まったステップのログを見る。
- ランナーには GitHub Actions のファイルコマンド（`GITHUB_STEP_SUMMARY`・`GITHUB_OUTPUT`・`GITHUB_ENV`・`GITHUB_PATH`・`GITHUB_STATE`）を渡さない。CDK やアプリのコードが、捨てた stdout / stderr を経ずに Job Summary などへ書けないようにするため。
- 資格情報の取得前に同じ Run で行う `cdk synth`（`ci-infra.yml` を `quiet_synth: true` で呼ぶ）も、合成したテンプレートと synth のエラー本文を捨て、失敗したときは `FAILURE synth-failed` だけを出す。通常の PR の CI は従来どおり出力する。この synth には Environment の変数も secrets も入らない（`validate` ジョブは Environment を使わず、`ci-infra.yml` は `vars` / `secrets` を参照しない）。
- `@aws-cdk/toolkit-lib` は、使っている CDK CLI と同じリリースの版に固定する（CLI 2.1149.0 は toolkit-lib 1.46.2 と同時に公開され、これに依存する）。CLI を上げるときは toolkit-lib も合わせて上げる。

| 行 | 内容 |
| --- | --- |
| `NO_CHANGES` | `mode=diff` で変更なし（`numStacksWithChanges` が 0。`cdk diff --fail` が 0 を返す条件と同じ）。`mode=deploy` では出さない |
| `CHANGES_PRESENT` | 変更あり。`mode=diff` は `numStacksWithChanges` が 1。`mode=deploy` は確認プロンプト（`CDK_TOOLKIT_I5060`）が出た |
| `CHANGES UNKNOWN` | 変更の有無を確定できない。`mode=diff` は、差分の通知が 1 件でない、戻り値の差分が空なのに変更ありと通知された、権限の変更があるのに変更なしと通知された、など。`mode=deploy` は確認プロンプトなしで成功した（下記） |
| `SECURITY_CHANGES` | IAM・セキュリティグループの権限を広げる変更を含む（`permissionChanges` が `broadening`、または種類が分からない。deploy では確認プロンプトで検出） |
| `FAILURE <code>` | 失敗の分類。1 つだけ出す（ランナー自身の判定を優先し、次に外側の例外から順にたどって最初に分類できたもの）（`security-approval-required`・`disallowed-production-change`・`execution-role-unverified`（本番の実行ロールの権限が足りない・余分・未適用、想定外のポリシーや Permissions Boundary が付いている、または読み取れない）・`unexpected-prompt`・`prompt-declined`・`synth-failed`・`authentication-failed`・`bootstrap-required`・`change-set-creation-failed`・`asset-build-failed`・`asset-publish-failed`・`stack-deployment-failed`・`access-denied`・`cloudformation-validation-error`・`throttled`・`unclassified`） |
| `RESULT ok` / `RESULT failed` | 終了状態 |

変更の有無は、`toolkit.diff()` の戻り値（`TemplateDiff`）ではなく `CDK_TOOLKIT_I4002` の通知を正とする。戻り値には、表示から除かれる CDK のメタデータや、CloudFormation で化ける非 ASCII 文字の変更が残ることがあるため。整合として「戻り値が空なら変更なし」の向きだけを確かめ、崩れていれば `CHANGES UNKNOWN` にする。`mode=deploy` が確認プロンプトより前に失敗したときは、変更の状態を出さない。

`mode=deploy` は、確認プロンプトが出たときだけ `CHANGES_PRESENT` を出し、確認なしで成功したときは `NO_CHANGES` ではなく `CHANGES UNKNOWN` を出す。toolkit-lib（1.46.2）は変更セットが空かどうかを判定する前に、スタックの削除保護（termination protection）を CDK の設定に合わせて更新し、アセットも公開する。そのうえで変更セットが空なら、確認を出さずに「変更なし」（`noOp`）として終わる。削除保護の更新は debug の文字列でしか通知されず、構造化された値からは「何も変えなかった」と確定できないため。実際に変わったものは、CloudFormation のスタックの設定（削除保護）とイベントで確認する。

リソースの件数、どのリソースがどう変わるか、IAM の変更内容、失敗理由は、DEV アカウントの管理者が AWS 側で確認する。

- 件数と変更内容: ワークフローの `mode=diff` は変更セットを作って比較し、終わると削除する。そのため、確認したいコミットを手元で checkout し、実行しない変更セットを作る。
  1. `pnpm cdk:deploy AwsCdkStack --profile soraride-dev --method prepare-change-set --change-set-name review --parameters ...` を実行する（パラメータは上記 dev の手順と同じ）。
  2. CloudFormation コンソールの `AwsCdkStack` →「変更セット」→ `review` を開く。または `aws cloudformation describe-change-set --stack-name AwsCdkStack --change-set-name review --region ap-northeast-1 --profile soraride-dev` を実行する。`Changes[].ResourceChange` の `Action`（`Add` / `Modify` / `Remove` / `Import`）と `Replacement` が、リソースごとの変更と件数になる。
  3. 確認が終わったら `aws cloudformation delete-change-set --stack-name AwsCdkStack --change-set-name review --region ap-northeast-1 --profile soraride-dev` で削除する。

  手元で `pnpm cdk:diff AwsCdkStack --profile soraride-dev --method change-set --parameters ...` を実行しても、ワークフローと同じく変更セットを使った差分を見られる。
- 失敗理由・進捗: CloudFormation コンソールで `AwsCdkStack` の「イベント」を開く。または `aws cloudformation describe-stack-events --stack-name AwsCdkStack --region ap-northeast-1 --profile soraride-dev` で `ResourceStatusReason` を見る。
- アセットのビルド失敗: 手元で `pnpm cdk:synth` と `docker build`（`system/Dockerfile.lambda` / `Dockerfile.fargate`）を実行して再現する。

#### アカウント ID のマスク

`configure-aws-credentials` の `mask-aws-account-id` がアカウント ID をマスクするのは、このステップが登録した後のログだけである。job の `env` に置いた `AWS_CDK_ACCOUNT_ID` と `AWS_CDK_DEPLOY_ROLE_ARN` は、それより前のステップのログ（env の一覧）に表示される。アカウント ID は上の環境表にも載せている公開済みの識別子で、資格情報ではないため、表示されても認証情報の露出には当たらない。

#### 残るリスク

**DEV 環境:**

認証付きジョブ（DEV・本番共通）は、`aws-cdk/`・`system/`・`.github/scripts/`・`.node-version` だけを取り出し、pnpm・npm・Node.js が親ディレクトリの設定やモジュール（`pnpm-workspace.yaml`・`.npmrc`・`.pnpmfile.cjs`・`package.json`・`node_modules` など）を読めないようにしている。依存のインストールは `--ignore-workspace --ignore-pnpmfile` で行い、`ts-node` は `pnpm exec` や `npx` を挟まず `node` で直接起動する。`system/` のコードは Docker のビルドの中だけで動き、資格情報は渡さない。

CDK の `deploy` ロールは CloudFormation に `cfn-exec-role` を渡す。既定の bootstrap ではこのロールが AdministratorAccess を持つため、DEV のワークフローからのデプロイはアカウント内の任意のリソースを変更できる。DEV 専用の入口から AI 用アカウントが起動した場合も同じで、デプロイするのはレビュー済みの `dev` のテンプレートだが、権限を広げない変更（リソースの追加・削除を含む）は承認なしで適用される。テンプレート・ワークフロー・Dockerfile の変更には `.github/CODEOWNERS` でオーナーの承認が要るが、`system/` の通常のコードはオーナーの承認なしに `dev` へ入ることがあり、そのまま DEV の Lambda とバッチで動く。信頼スタック（`AwsCdkGitHubDeployDev`）はどのワークフローもデプロイしないので、AI 用アカウントはこの経路のまま自分の許可を広げられない。ただしこれはコードと `dev` の保護で守っているもので、IAM の権限としては禁じていない。STS もセキュリティ変更の承認の有無を区別しない。また `deploy` ロールは `AwsCdkStack` 以外のスタックも操作できる。DEV はワークフローとテンプレートを `dev` ブランチで管理し、`deploy` ロールの引き受けを上記の `sub` に限定することで抑えている（今後の縮小は [#1740](https://github.com/kani3camp/youtube-study-space/issues/1740)）。DEV の `mode=deploy` は確認プロンプトで判定した変更セットと実行する変更セットを Run ごとに一意な名前 `gha-<run id>-<run attempt>` で結び付けている。

**本番環境（信頼前提・緩和済みの脅威と残存リスク）:**

本番では共有 bootstrap の管理者実行ロールを使わず、本番 Terraform（[認証・実行境界](../infra/gcp/docs/terraform-authentication-boundary.md)）と同じ水準で `diff`（`aws-cdk-prod-diff`・実行権限なし）と `deploy`（`aws-cdk-prod-deploy`）の身元と権限を分離している。AWS 側に独立した検査・実行基盤は置かず、`deploy` ジョブ自体はレビュー済みの `main` のコードとして信頼する前提である。**同じ SHA であることや caller/reusable の一致は、内容が安全にレビュー済みであることまで保証しない。** そのうえで残るリスクと権限設計の根拠を明記する。

1. **`deploy` ジョブ侵害時の影響範囲と `ExecutionRole` の権限根拠**:
   - `deploy` ジョブが乗っ取られた場合、ランナー内の変更セット検査を迂回して `youtube-study-space-aws-cdk-cfn-exec-prod` の実効権限の範囲内（許可した既存 Lambda 7 本とバッチの更新、エラー通知のログ購読 6 件の更新、および Outputs / `Fn::GetAtt` 評価に必要な読み取りの範囲）で操作されうる。
   - **外せない権限とその理由**: `lambda:UpdateFunctionConfiguration`（および 7 つの Lambda サービスロールへの `iam:PassRole` + `iam:PassedToService=lambda.amazonaws.com`）は、AWS CloudFormation の `AWS::Lambda::Function` 更新ハンドラの必要権限として宣言されているため除外できない。代わりに `lambda:CreateFunction` / `DeleteFunction` / `AddPermission` / `RemovePermission` / `PutFunctionConcurrency` / `TagResource` / `UntagResource` 等は付与せず、対象リソースを既存 7 関数 ARN のみに限定したうえで、7 関数がすべてコンテナイメージ形式で Layer・VPC を使用しないことに基づき `lambda:Layer`・`lambda:VpcIds`・`lambda:SubnetIds`・`lambda:SecurityGroupIds` を指定した `UpdateFunctionConfiguration` をキーごとに明示的に `Deny` している。
   - **Outputs と `Fn::GetAtt` 評価用の読み取り**: CloudFormation がスタック更新の完了前に Outputs とリソース参照を評価するため、実行ロールには参照先の読み取り権限も必要である。Output `BatchSecurityGroupId` の `Fn::GetAtt(BatchSecurityGroup77EC865F, GroupId)` には `ec2:DescribeSecurityGroups` を `Resource: "*"` + `aws:RequestedRegion = ap-northeast-1` で許可し、Output `BatchClusterArn` の `Fn::GetAtt(BatchClusterA79F2586, Arn)` には `ecs:DescribeClusters` を `list-stack-resources` で厳格検証した対象 1 クラスタの ARN だけに許可する。また、Lambda 7 本の `Role`、TaskDefinition の実行・タスクロール、4 つの SFN Policy 内の ECS ロール参照、スケジュールの `Target.RoleArn`（すべて `Fn::GetAtt(..., Arn)`）のため、`iam:GetRole` を ECS 2 ロール・Lambda 7 ロール・スケジュールのロールの明示 ARN だけに許可する。実リソースの物理名と ARN は公開リポジトリに保存しない。
   - **Lambda の更新に連動する既存リソース**: Lambda の `.Arn` を参照する既存リソースは、テンプレートが同じでも CloudFormation が再評価する。`.Arn` は関数名で決まり変わらないが、値が同じなら更新の API が呼ばれないという AWS の保証はない。実際、`AWS::Logs::SubscriptionFilter` は値が同じでも更新される。そのため、Lambda 7 本すべてのイメージを更新した DEV の反映の記録で、更新が出ないことを確かめた種類には更新の権限を付けない。下の表で「再評価だけ」とした 6 種類 20 件は、すべてこの記録で確認済みである。

     | リソース | CloudFormation がすること | 実行ロールの権限 |
     | --- | --- | --- |
     | `AWS::Logs::SubscriptionFilter` 6 件 | 値が同じでも更新ハンドラーを呼ぶ（失敗時の巻き戻しでも呼ぶ） | `logs:DescribeSubscriptionFilters` / `logs:PutSubscriptionFilter` を対象の 6 ロググループだけに許可 |
     | `AWS::Lambda::Permission` 13 件 | 再評価だけ。うち 3 件は `SourceArn` のため `AWS::Events::Rule` の `Arn` を読む | `events:DescribeRule` / `ListTargetsByRule` / `ListTagsForResource` を対象の 2 ルールだけに許可 |
     | `AWS::Scheduler::Schedule` 1 件 | 再評価だけ。`Target.RoleArn` のためスケジュールのロールの `Arn` を読む | `iam:GetRole` をそのロールに許可 |
     | `AWS::Events::Rule` 2 件、`AWS::SNS::Subscription` 2 件、`AWS::ApiGateway::Method` 1 件、スケジュールのロールの `AWS::IAM::Policy` 1 件 | 再評価だけ（読むのは Lambda の `.Arn`） | 追加なし。「再評価だけ」の種類には、更新の権限（`events:PutRule`・`sns:Subscribe`・`apigateway:PUT`・このロールへの `iam:PutRolePolicy` など）は付けない |

   - **`BootstrapVersion` 解決用の SSM 読み取り**: `AwsCdkStack` のテンプレートは `BootstrapVersion` パラメータ（`AWS::SSM::Parameter::Value<String>`、既定値 `/cdk-bootstrap/hnb659fds/version`）を持つため、CloudFormation は `CreateChangeSet` 時に指定実行ロールでこの SSM パラメータ値を解決する（`UsePreviousValue` を指定しても CloudFormation は最新値を読み直す）。そのため `ExecutionRole` は `ssm:GetParameters` を当該パラメータ ARN（`arn:aws:ssm:ap-northeast-1:652333062396:parameter/cdk-bootstrap/hnb659fds/version`）1 つに限定して許可する。テンプレートに `{{resolve:ssm:...}}` 動的参照はなく、変更セット実行時は作成時の値を使うため、動的参照用の `ssm:GetParameter` や `parameter/*` のような広い許可は付与しない。
   - 正常な実行経路では、デプロイ前に既存の残留 `gha-*` 変更セットを一掃し、実行予定の変更セット自身の Original テンプレート（`GetTemplate --change-set-name`）と実パラメータを合成結果・デプロイ済みスタック・正本と照合し、許可フィールド以外のテンプレート全体（最上位の `Rules` / `Description` / `Metadata`、リソースキー集合、他リソースの `DeletionPolicy` / `UpdateReplacePolicy` / `DependsOn` 等）の一致とマクロ（`Transform` / `Fn::Transform`）不在を検証する。
   - **`diff` の権限範囲（完全な読み取り専用ではない点）**: `diff` はスタックの更新・実行権限（`ExecuteChangeSet` 等）を持たず、`deploy` が使う S3 zip アセットやルートテンプレート（`*.json`）への書き込み・削除権限も持たない。ただし CloudFormation の変更セット差分を作るため、bootstrap バケットの `cdk-diff/*.json` へのテンプレート配置（`PutObject`、削除なし）と `cdk-diff-change-set-*` の作成・削除を行う。また本番の CDK diff では名前条件付きの `cloudformation:DescribeChangeSet` が `AccessDenied` となったため、`DescribeChangeSet` と `cloudformation:GetTemplate` には変更セット名の条件を付けず、対象スタック `AwsCdkStack` の ARN に限定した読み取り権限を付与する。`CreateChangeSet` / `DeleteChangeSet` は引き続き `cdk-diff-change-set-*` に限定する。IAM の読み取りは、専用実行ロール 1 つの設定（`iam:GetRole`・`iam:ListRolePolicies`・`iam:ListAttachedRolePolicies`・`iam:GetRolePolicy`）だけを許可する（`AwsCdkStack` のテンプレートに秘密値は置かず [`deploy-log-exposure.test.ts`](test/deploy-log-exposure.test.ts) で固定している）。
2. **SFN ロールへの `iam:PutRolePolicy` による権限昇格の余地と多層防御**:
   - `DailyBatchTaskDefinition`（`AWS::ECS::TaskDefinition`）のイメージ更新は CloudFormation の置換（新リビジョン登録・旧リビジョン登録解除）を伴い、`Ref: DailyBatchTaskDefinitionAEB1F48E` を参照する 4 つの Step Functions インラインポリシー（`AWS::IAM::Policy`）も動的参照として更新対象になる。
   - AWS IAM の仕様上、`iam:PutRolePolicy` のアイデンティティポリシーだけでは書き込むポリシー JSON の中身を制限できない。そのため次の 2 層で権限昇格を塞ぐ。
     1. **変更セット実行前の内容検査（アプリ層）**: [`github-deploy-runner.ts`](lib/github-deploy-runner.ts) は `DailyBatchTaskDefinition` が同時更新されていること、`DescribeChangeSet` の詳細が `Evaluation=Dynamic|Static` / `ChangeSource=ResourceReference` / `CausingEntity=DailyBatchTaskDefinitionAEB1F48E` であること、かつデプロイ済み Original テンプレートと変更セット自身の Original テンプレートの直接比較（`ChangeSet` の `IncludePropertyValues` マージに依存しない純粋テンプレート全体比較）で 4 つの `AWS::IAM::Policy` 本文に静的変更が一切ないことを検証し、改変があれば作成した `gha-*` 変更セットを削除したうえで `ExecuteChangeSet` の前に `FAILURE disallowed-production-change` で停止する。
     2. **Permissions Boundary（AWS IAM 層）**: `AwsCdkGitHubExecutionProd` が管理ポリシー `youtube-study-space-aws-cdk-sfn-boundary-prod`（4 つの SFN ロールが実際に必要とする `ecs:RunTask` / `ecs:DescribeTasks` / `ecs:StopTask` / CloudWatch Logs delivery / 2 つの ECS ロールへの `iam:PassRole` / `StepFunctionsGetEventsForECSTaskRule` / `AlarmsTopic`・`BatchCompletionTopic` への `sns:Publish` のみ許可）を作成し、`ExecutionRole` の `iam:PutRolePolicy` には `Condition: ArnEquals { iam:PermissionsBoundary: youtube-study-space-aws-cdk-sfn-boundary-prod }` を必須化する。`ExecutionRole` 自身は `PutRolePermissionsBoundary` / `DeleteRolePermissionsBoundary` / `CreatePolicyVersion` を持たないため、万一 `deploy` ジョブが乗っ取られても、4 つの SFN ロールの実効権限は Permissions Boundary を超えられない。
   - **残るリスク**: `deploy` ジョブが乗っ取られた場合、Permissions Boundary の範囲内で 4 つの SFN ロールのインラインポリシーを書き換えること、または許可済みの 7 Lambda 関数 / `DailyBatchTaskDefinition` に任意コードのイメージを配備すること自体は可能（実効権限は各 Lambda・ECS タスクロールおよび GCP WIF 権限に限定される）。また、`logs:PutSubscriptionFilter` には配信先を制限する IAM の条件キーがないため、対象の 6 ロググループの配信先やフィルターを書き換えることも可能である（変更セットの検査は、購読の定義が少しでも変わっていれば拒否する）。
3. **ECS タスク定義権限の絞り込みと `DeregisterTaskDefinition` の制約**:
   - `ecs:RegisterTaskDefinition` と `ecs:ListTagsForResource` は対象バッチのファミリー ARN（`arn:aws:ecs:ap-northeast-1:652333062396:task-definition/AwsCdkStackDailyBatchTaskDefinition4E62A151:*`）に限定した。加えて `AWS::ECS::TaskDefinition` の create ハンドラがタグ付きタスク定義登録時に要求する `ecs:TagResource` は、対象ファミリー ARN かつ `Condition: StringEquals { ecs:CreateAction: RegisterTaskDefinition }` に限定して付与している。
   - 一方、AWS IAM の仕様上 `ecs:DescribeTaskDefinition` と `ecs:DeregisterTaskDefinition` はタスク定義 ARN でのリソース絞り込みに非対応のため、別ステートメントとして `Resource: "*"` + `aws:RequestedRegion = ap-northeast-1` を付与している。そのため、`deploy` ジョブが乗っ取られた場合は **`ecs:DeregisterTaskDefinition` が `ap-northeast-1` 内の別ファミリーのタスク定義にも効きうる**（ただし `RegisterTaskDefinition` は対象ファミリー限定、`iam:PassRole` は既存 2 ECS ロール限定、`ecs:RunTask` は非付与）。
4. **イメージタグとダイジェストの同一性**:
   - CDK の `DockerImageAsset` は合成時のソースハッシュ（64 桁 hex タグ）で ECR イメージを参照するため、不変のダイジェスト（`@sha256:...`）で固定する方式ではない。共有 bootstrap ECR リポジトリへ push できる主体（`image-publishing` ロール等）が同一タグの中身を差し替えた場合、テンプレート上の 64 桁タグの一致だけでは承認済みビルド成果物との同一性まで保証できない。
5. **対象外の変更と運用上の留意点**:
   - 本番自動デプロイで許可するのは上記イメージ更新のみ。リソース追加・削除・環境変数・権限・ネットワーク・API・シークレット・Scheduler・スタックタグ変更・パラメータ値のみの変更・最上位または許可外の `Metadata` 変更・`Rules`/`Description`/`DeletionPolicy`/`DependsOn` 変更・`Transform`/`Fn::Transform` マクロ・`ChangeSetType=IMPORT` 変更セットはワークフローまたは IAM 条件で拒否され、オーナーが手元の管理者プロファイルで適用する。変更済み Lambda の `.Arn` を起点とする下流リソースについても、許容するのはテンプレート全属性が完全に一致し、全詳細が `Evaluation=Dynamic` / `ChangeSource=ResourceAttribute` で、各 `CausingEntity` と `Target.Name` が実テンプレート上の直接 `Fn::GetAtt(..., Arn)` 参照プロパティと一致し、変更済み Lambda からの到達閉包に含まれる場合だけである。`Replacement` は `False` / 未指定を基本とし、`Conditional` は実測された `AWS::Lambda::Permission` の `FunctionName` / `SourceArn` と `AWS::SNS::Subscription` の `Endpoint` だけに限定する。この場合も含め、参照元の Lambda・中間 `Events::Rule` 等はすべて `Replacement=False` / 未指定でなければならない。無関係なリソース、到達可能でも直接参照でない `CausingEntity`、Lambda 更新を伴わない伝播、1 件でも異なる詳細を含む変更、許可外の `Conditional` / `Replacement=True` は拒否する。手元の管理者デプロイで `AwsCdkStack` の `RoleARN` を一時的に戻した場合は、完了後に必ず `youtube-study-space-aws-cdk-cfn-exec-prod` へ戻す（手順 6 参照）。
   - **IMPORT 拒否条件の範囲**: `ProductionStackRole` / `ProductionDiffStackRole` の `cloudformation:ImportResourceTypes` 条件（`Null: true` + `Null: false` の明示 `Deny`）が防ぐのは `ChangeSetType=IMPORT`（`ResourcesToImport` を指定する明示的リソースインポート）のみであり、`CREATE`/`UPDATE` 変更セットに `ImportExistingResources=true` を付けて既存リソースを自動取り込みする操作は IAM 条件キーの仕様上この条件の対象外である（通常のワークフロー実行では同梱の `toolkit-lib` の deploy が `ImportExistingResources: false` を明示送信し、`DescribeChangeSet` に `Action: Import` が現れた場合もランナーの変更セット検査が拒否する）。
   - **スタックタグ**: `youtube-study-space-aws-cdk-cfn-exec-prod` には `AWS::ECS::TaskDefinition` 登録時の `ecs:TagResource`（`ecs:CreateAction = RegisterTaskDefinition` 限定）以外のタグ変更権限（Lambda 等の `TagResource` / `UntagResource`）を付与していない。スタックレベルのタグを追加・変更すると配下リソースへ伝播して権限不足になるため、スタックタグは自動デプロイや `RoleARN` 切り替えのダミー更新に使わない。
   - **SFN Permissions Boundary のスタック外管理**: 4 つの SFN ロールへの Permissions Boundary（`youtube-study-space-aws-cdk-sfn-boundary-prod`）は `AwsCdkStack` 外から AWS CLI で付与している。将来の手元管理者デプロイで SFN の `AWS::IAM::Role` リソース定義自体を変更・再作成した場合は、完了後に 4 ロールの Permissions Boundary が維持されているか確認し、外れていれば再付与する（外れたままではバッチ更新時の `iam:PutRolePolicy` が AWS IAM 側で fail-closed 拒否される）。
   - **Termination Protection**: `AwsCdkStack` は既定（`terminationProtection: false`）で合成する。本番スタックで Termination Protection を手動有効化すると、デプロイ時に `toolkit-lib` が設定同期のため `cloudformation:UpdateTerminationProtection` を呼ぶが、`ProductionStackRole` はこの権限を意図的に持たないため失敗する。無効のまま運用するか、有効化する場合は CDK 側にも `terminationProtection: true` を明記して手元管理者デプロイで同期する。
6. **本番承認の運用**:
   - `aws-cdk-prod-deploy` は `main` ブランチ限定・オーナー承認可・管理者バイパス禁止、`aws-cdk-prod-diff` は `main` ブランチ限定（実行権限なし）で構成する。オーナー単体運用では self-review を許可しているため、実行前に `mode=diff` と AWS 側変更セットの内容確認、および 40 桁の `approved_sha` の一致確認を必ず行う。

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
   pnpm cdk:diff AwsCdkGitHubDeployDev -c githubOidcTrust=true --profile soraride-dev --parameters "AwsCdkGitHubDeployDev:CreateGitHubOidcProvider=false"
   pnpm cdk:deploy AwsCdkGitHubDeployDev -c githubOidcTrust=true --profile soraride-dev --parameters "AwsCdkGitHubDeployDev:CreateGitHubOidcProvider=false"
   ```

   信頼スタックは `-c githubOidcTrust=true` を付けたときだけ合成される（このとき `AwsCdkStack` は合成されない）。スタックの環境は `aws://657533259235/ap-northeast-1` に固定しているため、別アカウントのプロファイルでは CDK が適用を拒否する。出力 `GitHubCdkDeployRoleArn` が `arn:aws:iam::657533259235:role/youtube-study-space-aws-cdk-deploy-dev` であることを確認する。作成した OIDC プロバイダーは他のロールと共有するため、スタックを削除しても残す（`Retain`）。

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
   | `AWS_CDK_ACCOUNT_ID` | `657533259235` |
   | `AWS_CDK_DEPLOY_ROLE_ARN` | 手順 3 の `GitHubCdkDeployRoleArn` |
   | `AWS_CDK_REGION` | `ap-northeast-1` |

   値は正本（`deploy/github-deploy-targets.json` の DEV の `account` / `region` / `roleName`）と一致しなければならず、違うと認証前に止まる。

   ```text
   gh variable set AWS_CDK_ACCOUNT_ID --env aws-cdk-dev-deploy --body "657533259235"
   gh variable set AWS_CDK_DEPLOY_ROLE_ARN --env aws-cdk-dev-deploy --body "arn:aws:iam::657533259235:role/youtube-study-space-aws-cdk-deploy-dev"
   gh variable set AWS_CDK_REGION --env aws-cdk-dev-deploy --body "ap-northeast-1"
   ```

6. Actions の実行保護（[workflow 設計 3.6](../docs/development/ci-cd-workflows.md#36-actions-の実行保護オーナー設定)）への登録。2026-12-14 に登録済みで、通常は不要。ポリシーを作り直す、またはワークフローを改名するときは、次の順に行う（制限をかける前に除外リストへ加えると、その間は誰でも起動できる）。
   1. `aws-cdk-authenticated.yml` を「Protect authenticated reusable workflows」の対象に加える（owner / `workflow_call`）。
   2. `deploy-aws-cdk.yml` を「Restrict manual AWS CDK deploy」の対象にする（owner / `workflow_dispatch`）。
   3. 1・2 のあとで、2 つを「Block unregistered workflows」の除外リストに加える。除外リストにないと `startup_failure` で起動しない。

   DEV 専用の入口（`deploy-aws-cdk-dev.yml`）の登録は、[有効にする手順](#有効にする手順オーナーdev-へのマージ後)で行う。

   既存のポリシーを `PUT repos/kani3camp/youtube-study-space/actions/policies/<id>` で更新するときは、全体が置き換わってもよいように、`GET` で取得した `name`・`enforcement`・`conditions`・`rules` をすべて残したうえで対象のパスだけを足して送る。新しいポリシーは `POST repos/kani3camp/youtube-study-space/actions/policies` で作る。登録後は次で確かめる。

   ```bash
   gh api repos/kani3camp/youtube-study-space/actions/policies/10289 \
     | python3 .github/scripts/check_workflow_policy_registration.py
   ```

7. `dev` ブランチから `mode=diff` で実行し、認証と差分の表示を確認してから `mode=deploy` を実行する。

### 実行

**DEV:**

```text
gh workflow run deploy-aws-cdk.yml --ref dev -f environment=development -f mode=diff
gh workflow run deploy-aws-cdk.yml --ref dev -f environment=development -f mode=deploy
```

**本番:**

```text
gh workflow run deploy-aws-cdk.yml --ref main -f environment=production -f mode=diff
gh workflow run deploy-aws-cdk.yml --ref main -f environment=production -f mode=deploy -f approved_sha=<確認した 40 桁の SHA>
```

- 同じ Run の中で、資格情報の取得前に `aws-cdk` のテストと `cdk synth`（`ci-infra.yml`）を実行する。
- DEV の `deploy` は CLI の `--require-approval broadening` と同じ規則で動く。toolkit-lib の `deploy()` には承認の設定がないため、ランナーの IoHost が確認プロンプト（`CDK_TOOLKIT_I5060`）に答える。権限を広げる変更（`permissionChangeType` が `broadening`、または種類が分からない）は承認せず、`FAILURE security-approval-required` で失敗する（`mode=diff` では `SECURITY_CHANGES` が出る）。権限を広げない変更は通す。それ以外の確認プロンプト（失敗で止まったスタックのロールバックなど）はすべて拒否し、`FAILURE unexpected-prompt` で失敗する。
- DEV でセキュリティ変更を承認するときは、まず `mode=diff` を実行し、Job Summary の `sha` と、`CHANGES_PRESENT` と `SECURITY_CHANGES` が出たことを確認する。件数・変更の中身・IAM の内容は、上記「公開ログに出すもの」の手順で、同じコミットから作った AWS 側の変更セットで確認する。そのうえで同じコミットに対して `approve_security_changes=true` と `approved_sha=<確認した 40 桁の SHA>` を付けて実行する（`--require-approval never` 相当。ランナーも `approved_sha` が実行中のコミットと一致するときだけ承認する）。`approved_sha` が実行時のコミットと一致しないと、資格情報の取得前に止まる。`dev` が先に進んでいたら、新しいコミットで diff からやり直す。

  ```text
  gh workflow run deploy-aws-cdk.yml --ref dev -f environment=development -f mode=deploy -f approve_security_changes=true -f approved_sha=<SHA>
  ```

- 本番の `deploy` は全実行で `approved_sha=<40 桁の SHA>` が必須で、`approve_security_changes=true` は常に拒否される。変更セットは `execute: false` で作成し、許可範囲（既存 Lambda 7 本の `Code.ImageUri` 更新・既存 `DailyBatchTaskDefinition` の `ContainerDefinitions[0].Image` 更新・連動する 4 SFN `IAM::Policy` の無改変参照・変更済み Lambda の `.Arn` から実テンプレートの参照閉包で連鎖する既存下流リソースの無改変動的伝播・`CDKMetadata` の `Analytics` だけの更新）に収まることを、プロパティ値なしの `DescribeChangeSet` の全件（値つきの応答は変わらないリソースも含むことがあるため使わない）とテンプレート差分の両方で検証したうえで、検証済みの変更セット ARN だけを `execute-change-set` で実行する。範囲外の変更が含まれる場合は実行せず `FAILURE disallowed-production-change` で終了する。
- パラメータは `deploy/github-deploy-targets.json` の対象環境の値を渡す。`AlarmEmail` は渡さず、CloudFormation の前回値を使う（手元で `--parameters AlarmEmail=...` を指定して変更する）。
- Re-run は使わない。許された actor の初回実行だけを許可しているため、やり直すときは新しく起動する。

### DEV 専用の入口（deploy-aws-cdk-dev.yml）

DEV の `AwsCdkStack` を、オーナーに加えて AI 用アカウントからも diff / deploy するための入口。誰が使えるかは正本 [`deploy/github-deploy-targets.json`](deploy/github-deploy-targets.json) の `developmentCaller`（`workflow` と、不変の数値 ID と login の組の `allowedActors`）で決める。

| 入口 | 対象 | 起動できるアカウント | セキュリティ変更の承認 |
| --- | --- | --- | --- |
| `deploy-aws-cdk.yml` | DEV・本番 | オーナーだけ（`ownerActorId` / `ownerLogin`） | DEV でだけ使える |
| `deploy-aws-cdk-dev.yml` | DEV だけ | オーナーと AI 用アカウント（`chee-su`、ID `370935761`） | 使えない（入力がなく、認証前の検査も拒否する） |

```text
gh workflow run deploy-aws-cdk-dev.yml --ref dev -f mode=diff
gh workflow run deploy-aws-cdk-dev.yml --ref dev -f mode=deploy -f diff_sha=<diff で確かめた 40 桁の SHA>
```

- 入力は `mode`（`diff` / `deploy`）と `diff_sha` だけ。`deploy` では、`mode=diff` の Job Summary にある `sha` を `diff_sha` に渡す。起動時点の `dev` の SHA と違えば（差分を確かめた後に `dev` が進んでいれば）最初の `select` ジョブで止まるので、diff からやり直す。`diff` では空にする。
- 対象環境は DEV に固定し、`approve_security_changes=false`・`approved_sha` は空のまま reusable に渡す。権限を広げる変更（`SECURITY_CHANGES`）は `FAILURE security-approval-required` で止まるので、オーナーが内容を確かめてから `deploy-aws-cdk.yml` で承認する。
- 次の条件をすべて満たす実行だけが資格情報を得る。どれかに外れると、最初の `select` ジョブと、Environment より前の `aws_cdk_deploy.py context`（認証直前にもう一度）で止まる。
  - `refs/heads/dev` の `deploy-aws-cdk-dev.yml`（`GITHUB_WORKFLOW_REF`）からの `workflow_dispatch` で、実行するコミットは起動時点の `dev` の SHA（`expected_sha` と一致）。
  - `run_attempt == 1`。actor の数値 ID が許可リストにあり、起動者（`triggering_actor`）がその ID と組の login。
- AWS の信頼でも、AI 用アカウントの `actor_id` は `deploy-aws-cdk-dev.yml` の `workflow_ref` を持つ DEV の statement にだけある。`deploy-aws-cdk.yml` から AI 用アカウントが起動しても、本番のロールでも、STS が拒否する。AWS の信頼は `run_attempt` を判別しないため、初回限定は認証前の検査が担う。
- 許可リストは型とキーの集合まで検査する。actor は `id` と `login` の 2 つの文字列だけを持ち（数値の ID・欠けたキー・余分なキーは拒否）、ID と login はそれぞれ重複せず、先頭はオーナー。`workflow` はオーナー専用の入口や reusable と別のファイル名。外れると信頼スタックの合成（[`developmentCaller`](lib/github-deploy-targets.ts)）も認証前の検査（`development_caller`）も失敗する。2 つの検査は同じ不正な値の一覧（[`test/fixtures/development-caller-invalid.json`](test/fixtures/development-caller-invalid.json)）をテストで共有する。
- 同時実行は `deploy-aws-cdk.yml` と同じ group（`aws-cdk-development`）で直列になる。

#### 有効にする手順（オーナー、`dev` へのマージ後）

コマンドはすべて、最新の `dev` を checkout したリポジトリの直下で実行する。信頼は `refs/heads/dev` の定義に固定されるため、コードが `dev` に入ってから行う。AWS の信頼を先に更新して読み戻し、GitHub の起動の許可を最後に足す。オーナー専用の `deploy-aws-cdk.yml` は、どの段階でも従来どおり動く（信頼の既存の statement も、対象のポリシーも変えない）。始める前に次の 2 つを確かめ、満たさなければ信頼の更新も Actions の許可も行わない。

- Environment `aws-cdk-dev-deploy` のデプロイできるブランチが `dev` だけで、Secret が 1 つもない。
- `dev` のルールセットが有効で、コードオーナーの承認（`require_code_owner_review`）を必須にしており、AI 用アカウントが bypass の対象に入っていない。`aws-cdk/`・`.github/workflows/`・`.github/scripts/`・`Dockerfile*` と、リポジトリ直下の pnpm・npm・Node.js の設定をオーナーの承認なしに変えられないことが、この委任の前提になる。

**ほかの DEV Environment の Secret に届く経路**: この入口は Terraform・MyPage の Environment もロールも使わない。ただし、`terraform-dev-*` と `mypage-dev-*` の Environment はブランチで制限しておらず、リポジトリに書き込めるアカウントが書き換えたワークフローから名指しできる。

- この入口を有効にしなくても既にある経路: 自分のブランチで `ci.yml` を書き換え、PR などで起動する。Actions の実行保護は `ci.yml` の起動者を制限せず、`.github/CODEOWNERS` が止めるのはマージだけで、PR での実行は止めない。
- 有効にすると増える経路: 自分のブランチで `deploy-aws-cdk-dev.yml` を書き換え、`workflow_dispatch` で起動する。実行保護のポリシーはワークフローのパス・起動者・イベントで決まり、ブランチを条件にできないため、`dev` 以外からの起動もポリシーでは止まらない。`dev` の限定は、ワークフロー自身の検査・Environment `aws-cdk-dev-deploy`・AWS の信頼で行う。

増えるのは同じ Secret への入口の数で、届く Secret の範囲は変わらない。どちらの経路でも、クラウドの資格情報は AWS / GCP の信頼が起動者の ID とワークフローを検査するため取得できない。読めるのは Secret に置いた値そのもので、クラウドへのログインに使える鍵ではないが、公開していない設定値と、Plan と Apply の一致を確かめる鍵（`plan_integrity_key`・`MYPAGE_PLAN_HMAC_KEY`）を含む。この範囲を受け入れられない場合は有効にせず、先にこれらの Environment の Secret を減らすかブランチで制限する。

1. DEV の信頼スタックを更新する。アカウント `657533259235`・リージョン `ap-northeast-1` を確かめ、`CreateGitHubOidcProvider` は渡さない。

   ```text
   aws sso login --profile soraride-dev
   aws sts get-caller-identity --profile soraride-dev
   (cd aws-cdk && pnpm cdk:diff AwsCdkGitHubDeployDev -c githubOidcTrust=true --profile soraride-dev)
   (cd aws-cdk && pnpm cdk:deploy AwsCdkGitHubDeployDev -c githubOidcTrust=true --profile soraride-dev)
   aws iam get-role --role-name youtube-study-space-aws-cdk-deploy-dev --query Role.AssumeRolePolicyDocument --profile soraride-dev
   ```

   diff は、`youtube-study-space-aws-cdk-deploy-dev` の信頼に `deploy-aws-cdk-dev.yml` の statement が 1 つ増えることだけのはず。既存の `deploy-aws-cdk.yml` の statement（オーナー 1 人）が変わる差分や、それ以外の差分が出たら適用しない。本番の `AwsCdkGitHubDeployProd`、`AwsCdkGitHubExecutionProd`、`AwsCdkStack` は触らない。
2. Actions の実行保護（[workflow 設計 3.6](../docs/development/ci-cd-workflows.md#36-actions-の実行保護オーナー設定)）に、次の順で登録する。どのポリシーも、更新は直前に `GET` した `name`・`enforcement`・`conditions`・`rules` を残して対象だけを変える。
   1. `deploy-aws-cdk-dev.yml` を対象にするポリシー（オーナーと `chee-su` / `workflow_dispatch`）を新しく作る。`deploy-aws-cdk.yml` の「Restrict manual AWS CDK deploy」はオーナーだけのまま変えない。
   2. reusable の `aws-cdk-authenticated.yml` を、オーナーと `chee-su` に `workflow_call` を許すポリシーで保護する。「Protect authenticated reusable workflows」はほかの認証付き reusable（Terraform・MyPage）も対象にしているので、ここに `chee-su` を足さない。先に `aws-cdk-authenticated.yml` だけを対象にした新しいポリシーを作り、そのあとで共有のポリシーの対象から `aws-cdk-authenticated.yml` を外す（逆の順だと、対象が保護されない時間ができる）。重なったポリシーの扱いは実際の設定で確かめ、表せない場合は有効にしない。
   3. 最後に `deploy-aws-cdk-dev.yml` を「Block unregistered workflows」の除外リストに加え、登録漏れがないことを確かめる。

      ```bash
      gh api repos/kani3camp/youtube-study-space/actions/policies/10289 \
        | python3 .github/scripts/check_workflow_policy_registration.py
      ```

3. 確かめる。
   - `chee-su` で `gh workflow run deploy-aws-cdk-dev.yml --ref dev -f mode=diff` が、DEV のロールでの認証から diff まで成功する（Job Summary の `actor`・`triggering_actor` が `chee-su`、`run_attempt` が `1`）。
   - `chee-su` の `deploy-aws-cdk.yml` の起動は、Actions の保護で起動しないか、認証前に `actor` で止まる。`dev` 以外の ref からの `deploy-aws-cdk-dev.yml` は認証前に止まる。
   - オーナーの `deploy-aws-cdk.yml`（DEV・本番の diff）が従来どおり動く。

戻し方: 1 つ目に `deploy-aws-cdk-dev.yml` のポリシーから `chee-su` を外す（新しい起動が止まる）。恒久的に戻すときは、`developmentCaller` と `deploy-aws-cdk-dev.yml` を消すコードを `dev` に入れてから 1 と同じ手順で信頼スタックを更新し、`deploy-aws-cdk.yml` の statement だけに戻ったことを読み戻す。続けて Actions の実行保護を、対象が保護されない時間を作らないよう次の順に片付ける。

1. `deploy-aws-cdk-dev.yml` を「Block unregistered workflows」の除外リストから外す。先に専用のポリシーを消すと、別のブランチに残る同名のワークフローを誰でも起動できる。
2. `deploy-aws-cdk-dev.yml` 専用のポリシーを削除する。
3. 「Protect authenticated reusable workflows」の対象に `aws-cdk-authenticated.yml` を戻す。
4. `aws-cdk-authenticated.yml` 専用のポリシーを削除する。
5. 有効にする手順の登録漏れの検査を、入口を消したあとの `dev` でもう一度実行する。

発行済みの一時資格情報は、信頼を戻しても有効期限（最長 1 時間）まで失効しない。

### 本番の初回設定と移行手順（オーナーが一度だけ行う）

AWS の IAM と `AwsCdkStack` の `RoleARN` を変更するため、本番アカウント（`652333062396`）の管理者権限を持つオーナーが手元で次の順序どおりに行う。循環依存を避けるため、`AwsCdkGitHubExecutionProd` の作成 → 4 SFN ロールへの Permissions Boundary 付与 → `AwsCdkGitHubDeployProd` の作成 → `AwsCdkStack` の `RoleARN` 切り替え、の順に実行する。

1. リポジトリの OIDC `sub` テンプレートを確認する（DEV 手順 1 と同じ）。
2. 本番アカウントに GitHub の OIDC プロバイダーがあるかを確認する。すでにあれば手順 5 で `CreateGitHubOidcProvider=false`、なければ `true` を指定する。

   ```text
   aws sso login --profile soraride-prod
   aws iam list-open-id-connect-providers --profile soraride-prod
   ```

3. 本番実行ロールと SFN Permissions Boundary のスタック（`AwsCdkGitHubExecutionProd`）を適用する。`list-stack-resources` で本番 `AwsCdkStack` の実リソースを検証・取得して合成する（実 ARN はリポジトリに保存しない）。

   ```text
   cd aws-cdk
   pnpm cdk:diff AwsCdkGitHubExecutionProd -c githubExecution=production --profile soraride-prod
   pnpm cdk:deploy AwsCdkGitHubExecutionProd -c githubExecution=production --profile soraride-prod
   ```

   出力 `ExecutionRoleArn`（`arn:aws:iam::652333062396:role/youtube-study-space-aws-cdk-cfn-exec-prod`）と `SfnRolePermissionsBoundaryArn`（`arn:aws:iam::652333062396:policy/youtube-study-space-aws-cdk-sfn-boundary-prod`）を確認する。

4. `AwsCdkStack` の 4 つの Step Functions ロール（論理 ID: `dailybatchsfnRoleAA7A1262`, `manualresetdailytotalsfnRoleAFA91DB2`, `manualupdaterpsfnRole96C5FB84`, `manualtransferbqsfnRole65B79FF5`）に手順 3 の Permissions Boundary を付与する。この手順を飛ばすと、バッチ更新時の `iam:PutRolePolicy` が AWS IAM の `iam:PermissionsBoundary` 条件で拒否される。

   ```text
   aws cloudformation list-stack-resources --stack-name AwsCdkStack --region ap-northeast-1 --profile soraride-prod --query "StackResourceSummaries[?LogicalResourceId=='dailybatchsfnRoleAA7A1262'||LogicalResourceId=='manualresetdailytotalsfnRoleAFA91DB2'||LogicalResourceId=='manualupdaterpsfnRole96C5FB84'||LogicalResourceId=='manualtransferbqsfnRole65B79FF5'].[LogicalResourceId,PhysicalResourceId]" --output table
   ```

   取得した 4 つのロール名それぞれに対して実行する:

   ```text
   aws iam put-role-permissions-boundary --role-name <ロール名> --permissions-boundary arn:aws:iam::652333062396:policy/youtube-study-space-aws-cdk-sfn-boundary-prod --profile soraride-prod
   ```

5. 本番 OIDC 信頼スタック（`AwsCdkGitHubDeployProd`）を適用する（手順 2 の結果に合わせて `CreateGitHubOidcProvider` を `true` または `false` にする）。

   ```text
   cd aws-cdk
   pnpm cdk:diff AwsCdkGitHubDeployProd -c githubOidcTrust=true --profile soraride-prod --parameters "AwsCdkGitHubDeployProd:CreateGitHubOidcProvider=true"
   pnpm cdk:deploy AwsCdkGitHubDeployProd -c githubOidcTrust=true --profile soraride-prod --parameters "AwsCdkGitHubDeployProd:CreateGitHubOidcProvider=true"
   ```

   出力 `GitHubCdkDeployRoleArn`（`arn:aws:iam::652333062396:role/youtube-study-space-aws-cdk-deploy-prod`）、`GitHubCdkDiffRoleArn`（`arn:aws:iam::652333062396:role/youtube-study-space-aws-cdk-diff-prod`）、`ProductionDiffFilePublishingRoleArn`（`arn:aws:iam::652333062396:role/youtube-study-space-aws-cdk-file-diff-prod`）、`ProductionStackRoleArn`（`arn:aws:iam::652333062396:role/youtube-study-space-aws-cdk-stack-prod`）、`ProductionDiffStackRoleArn`（`arn:aws:iam::652333062396:role/youtube-study-space-aws-cdk-stack-diff-prod`）を確認する。

6. 既存の `AwsCdkStack` の CloudFormation `RoleARN` を既定の管理者ロールから専用実行ロールへ切り替える。通常の `DefaultStackSynthesizer` に `--role-arn` を付けただけでは、共有 bootstrap の `cdk-hnb659fds-deploy-role` が既定の `cfn-exec-role` 以外への `iam:PassRole` を許可しないため `AccessDenied` になる。そのため、テンプレート（`BootstrapVersion` / `CheckBootstrapVersion` を含む）とアセット公開先を既定と完全に一致させたまま、呼び出し元の管理者資格情報で直接 CloudFormation を呼んで専用実行ロールを渡す `-c productionAdminExecRole=true` を使って 1 回適用する。あわせて初回はビルド対象分離により Lambda・Fargate 両イメージのタグが更新される（次節参照）。

   ```text
   cd aws-cdk
   pnpm cdk:diff AwsCdkStack -c productionAdminExecRole=true --profile soraride-prod --parameters "AwsCdkStack:GoogleCloudProject=youtube-study-space" --parameters "AwsCdkStack:GcpWifAudience=//iam.googleapis.com/projects/906336399194/locations/global/workloadIdentityPools/aws-runtime/providers/aws-provider" --parameters "AwsCdkStack:GcpWifServiceAccountEmail=youtube-study-space@appspot.gserviceaccount.com"
   pnpm cdk:deploy AwsCdkStack -c productionAdminExecRole=true --profile soraride-prod --parameters "AwsCdkStack:GoogleCloudProject=youtube-study-space" --parameters "AwsCdkStack:GcpWifAudience=//iam.googleapis.com/projects/906336399194/locations/global/workloadIdentityPools/aws-runtime/providers/aws-provider" --parameters "AwsCdkStack:GcpWifServiceAccountEmail=youtube-study-space@appspot.gserviceaccount.com"
   ```

   `system/Dockerfile.fargate` は `linux/arm64` 向けだが、Go をクロスコンパイルするため `x86_64` ホストでも QEMU なしでローカルビルドできる（[日次バッチのイメージのクロスコンパイル](#日次バッチのイメージのクロスコンパイル)）。ローカルビルドを避ける場合は、下の手順 6(b) で先に `RoleARN` だけを専用実行ロールへ切り替え、そのあと GitHub Actions の本番 `deploy` で初回イメージ更新を行う順序を選べる。

   - **イメージ更新以外の差分が先にある場合（一時的に管理者ロールへ戻した場合の復旧）**: 先に従来の管理者ロール（`-c productionAdminExecRole=true` なし）で通常デプロイして差分を解消する。その直後はテンプレート・パラメータに差分がなくなるため、そのまま下の「差分ゼロ時の `RoleARN` 切り替え手順」へ進んで専用実行ロールへ戻す。
   - **差分ゼロ時の `RoleARN` 切り替え手順（テンプレート・パラメータに差分がない場合）**: **この手順の開始から末尾チェックリストの完了確認まで、本番の GitHub Actions（`diff` / `deploy`）は実行しない（停止しておく）。** CloudFormation はテンプレート・パラメータ・タグが同一のままでは `--role-arn` を変えても `No updates are to be performed` を返し、テンプレート最上位の `Metadata` だけの変更も更新対象として受け付けない。**スタックタグ（`--tags`）は使わず**（タグ変更が配下リソースへ伝播し、`cfn-exec-prod` で権限不足になるため）、次のいずれかで切り替える。
     - **(a) 次のイメージ更新とまとめて戻す**: 次のイメージ更新を `-c productionAdminExecRole=true` 付きで 1 回手元適用する。
     - **(b) 単一リソース（`DailyBatchFailedAlarmF893E37D`）の `Metadata` 属性を一時変更して戻す（即時切替）**: `soraride-prod` 管理者プロファイルから、物理リソースや稼働に影響しない `DailyBatchFailedAlarmF893E37D`（`AWS::CloudWatch::Alarm`）の **リソース属性 `Metadata`** を一時変更 → 復元する。この Alarm は他の全 Resources と Outputs から `Ref` / `Fn::GetAtt` / `Fn::Sub` で参照されない完全リーフなので、Metadata 変更が他リソースの動的参照更新へ連鎖せず、変更セットを厳密に 1 件へ限定できる。**`aws cloudformation get-template` の出力は `dailybatchsfn40EFB89E` の日本語が `?` に化けておりそのまま再提出すると SFN の `DefinitionString` 更新が混入するため、提出には使わない（差分確認の比較入力にだけ使う）。** また `AwsCdkStack.template.json` は約 114 KiB あり CloudFormation `--template-body` の上限（51,200 バイト）を超えるため、bootstrap バケットに実行ごとの一意なキーで配置して `--template-url` で渡す（バージョニング有効バケットに実体が残らないよう、後始末では対象キーの全バージョンと削除マーカーを `--version-id` 付きで削除する）。
       - **差分ゼロの確認の正本**は `pnpm --silent prod:check-template-match <get-template の出力> cdk.out/AwsCdkStack.template.json`（[`bin/check-production-template-match.ts`](bin/check-production-template-match.ts)）とする。`aws cloudformation get-template --template-stage Original` の `TemplateBody` と合成済みテンプレートの **全体**（`Rules` / `Parameters` / `Outputs` などの最上位セクションを含む）を比べ、`dailybatchsfn40EFB89E` の既知の日本語（Message / Subject）が `?` になっている位置だけを許容する。一致すれば `TEMPLATE_MATCH` を出力して終了コード 0、不一致なら `TEMPLATE_MISMATCH`、入力が読めなければ `TEMPLATE_INPUT_INVALID` を出力して非ゼロで終了する（pnpm を通すと非ゼロの値は 1 にまとめられるため、不一致と入力不正は出力行で区別する）。テンプレートの本文は出力しない。
         - この照合は `CDKMetadata` も含めて完全一致を求める（自動デプロイの検査のように `Analytics` の違いを許さない）。切り替えでは合成済みテンプレートをそのまま再提出し、変更セットを一時キー 1 件に限定するためである。`CDKMetadata` の `Analytics` には合成した Node.js の版が入るので、デプロイ済みコミットは**そのテンプレートを適用したときと同じ Node.js の版**で合成する（版が違うと `TEMPLATE_MISMATCH` になる。何も変更されていない段階なので、版を合わせてやり直す）。
         - `cdk diff --method=template --fail` はリソース単位の差分表示の補助として残すが、`Rules` などの最上位セクションの変更では失敗しないため、差分ゼロの判定には使わない。`--strict` は既知の `?` 化を差分と判定するため使わない。後段の `describe-change-set` もリソースの変更しか示さない。
       - 以下の本体と後始末は、それぞれファイルに保存して `bash <ファイル>` で実行する（`set -euo pipefail` のため、対話シェルに貼り付けると失敗時にそのシェルごと終了する）。差分ゼロの確認、各変更セットの `jq -e` 機械検証、各 `wait`、復元後の `UPDATE_COMPLETE` + `RoleARN` 確認、復元後のテンプレート一致確認のどれか 1 つでも失敗すれば即座に非ゼロで停止し、復元完了前には復旧用テンプレート（`${WORK_DIR}/original.json` および S3 の `${KEY_ORIG}`）を削除しない。本体は最初に `RUN_TAG=...` を表示するので、後始末のために控えておく。

       ```bash
       set -euo pipefail

       cd aws-cdk
       PROFILE="soraride-prod"
       REGION="ap-northeast-1"
       STACK="AwsCdkStack"
       BUCKET="cdk-hnb659fds-assets-652333062396-ap-northeast-1"
       EXEC_ROLE_ARN="arn:aws:iam::652333062396:role/youtube-study-space-aws-cdk-cfn-exec-prod"
       # 秒単位の時刻だけでは同時刻の実行と衝突しうるため、ランダムな接尾辞を付ける。
       RUN_TAG="manual-role-switch-$(date -u +%Y%m%dT%H%M%SZ)-$(openssl rand -hex 4)"
       KEY_ADD="manual-role-switch/${RUN_TAG}-add-meta.json"
       KEY_ORIG="manual-role-switch/${RUN_TAG}-original.json"
       WORK_DIR=$(mktemp -d "${TMPDIR:-/tmp}/${RUN_TAG}.XXXXXX")
       echo "RUN_TAG=${RUN_TAG}"

       # デプロイ済みテンプレート（Original）と合成済みテンプレートの全体を、既知の SFN の ? 化だけを許容して比べる。
       # 出力は TEMPLATE_MATCH などの固定行だけで、不一致なら非ゼロで止まる。
       check_template_match() {
         aws cloudformation get-template \
           --stack-name "${STACK}" --template-stage Original \
           --region "${REGION}" --profile "${PROFILE}" --output json \
           > "${WORK_DIR}/deployed.json"
         pnpm --silent prod:check-template-match "${WORK_DIR}/deployed.json" cdk.out/AwsCdkStack.template.json
       }

       # 対象キーの全バージョンと削除マーカーを --version-id 付きで削除し、何も残っていないことを確認する。
       # PutObject の応答が失われて VersionId がわからない場合も、一覧から削除できる。
       purge_s3_key() {
         local key="$1" listing versions ver
         listing=$(aws s3api list-object-versions --bucket "${BUCKET}" --prefix "${key}" \
           --region "${REGION}" --profile "${PROFILE}" --output json)
         versions=$(jq -r --arg key "${key}" \
           '[(.Versions // [])[], (.DeleteMarkers // [])[]] | map(select(.Key == $key)) | .[].VersionId' \
           <<< "${listing}")
         for ver in ${versions}; do
           aws s3api delete-object --bucket "${BUCKET}" --key "${key}" --version-id "${ver}" \
             --region "${REGION}" --profile "${PROFILE}" > /dev/null
         done
         aws s3api list-object-versions --bucket "${BUCKET}" --prefix "${key}" \
           --region "${REGION}" --profile "${PROFILE}" --output json \
         | jq -e --arg key "${key}" \
             '[(.Versions // [])[], (.DeleteMarkers // [])[]] | map(select(.Key == $key)) | length == 0' > /dev/null
       }

       # (a) デプロイ済みコミットで UTF-8 原文テンプレートを合成し、差分ゼロを確認する。
       # cdk diff はリソース差分の表示用の補助（パラメータ引数を要さず AlarmEmail を取得・表示しない）で、
       # 最上位セクションを含む差分ゼロの判定は check_template_match が行う。
       pnpm cdk:diff "${STACK}" --method=template --fail --profile "${PROFILE}"
       pnpm cdk:synth "${STACK}" --quiet
       check_template_match

       # (b) DailyBatchFailedAlarmF893E37D の Metadata に一時キーを加えたテンプレートを作成し、
       #     変更が一時キー 1 か所だけであることを jq -e で確認する。
       cp cdk.out/AwsCdkStack.template.json "${WORK_DIR}/original.json"
       jq '.Resources.DailyBatchFailedAlarmF893E37D.Metadata["role-switch"] = "1"' \
         "${WORK_DIR}/original.json" > "${WORK_DIR}/add-meta.json"
       jq -e --slurpfile orig "${WORK_DIR}/original.json" '
         del(.Resources.DailyBatchFailedAlarmF893E37D.Metadata["role-switch"]) == $orig[0]
         and .Resources.DailyBatchFailedAlarmF893E37D.Metadata["role-switch"] == "1"
       ' "${WORK_DIR}/add-meta.json" > /dev/null

       # (c) 実行ごとの一意なキーで S3（bootstrap バケット）へ配置する。
       aws s3api put-object \
         --bucket "${BUCKET}" --key "${KEY_ADD}" \
         --body "${WORK_DIR}/add-meta.json" --content-type application/json \
         --region "${REGION}" --profile "${PROFILE}" > /dev/null
       aws s3api put-object \
         --bucket "${BUCKET}" --key "${KEY_ORIG}" \
         --body "${WORK_DIR}/original.json" --content-type application/json \
         --region "${REGION}" --profile "${PROFILE}" > /dev/null

       # 変更セットの機械検証ヘルパー: Status=CREATE_COMPLETE, ExecutionStatus=AVAILABLE, NextToken=null,
       # かつ変更が DailyBatchFailedAlarmF893E37D の Metadata 1 件のみ（Replacement=False または未設定）でなければ非ゼロ停止する。
       verify_metadata_only_changeset() {
         local cs_arn="$1"
         aws cloudformation describe-change-set \
           --stack-name "${STACK}" --change-set-name "${cs_arn}" \
           --region "${REGION}" --profile "${PROFILE}" --output json \
         | jq -e '
             .Status == "CREATE_COMPLETE"
             and .ExecutionStatus == "AVAILABLE"
             and (.NextToken == null)
             and ((.Changes // []) | length == 1)
             and .Changes[0].Type == "Resource"
             and .Changes[0].ResourceChange.Action == "Modify"
             and .Changes[0].ResourceChange.LogicalResourceId == "DailyBatchFailedAlarmF893E37D"
             and .Changes[0].ResourceChange.ResourceType == "AWS::CloudWatch::Alarm"
             and .Changes[0].ResourceChange.Scope == ["Metadata"]
             and ((.Changes[0].ResourceChange.Replacement // "False") == "False")
             and (.Changes[0].ResourceChange.ChangeSetId == null)
           ' > /dev/null
       }

       # (d)〜(g) 1 回目（一時キー追加で RoleARN を専用実行ロールへ切替）
       CS1_ARN=$(aws cloudformation create-change-set \
         --stack-name "${STACK}" \
         --change-set-name "${RUN_TAG}-add" \
         --change-set-type UPDATE \
         --template-url "https://s3.${REGION}.amazonaws.com/${BUCKET}/${KEY_ADD}" \
         --role-arn "${EXEC_ROLE_ARN}" \
         --capabilities CAPABILITY_IAM \
         --parameters \
           ParameterKey=GoogleCloudProject,UsePreviousValue=true \
           ParameterKey=GcpWifAudience,UsePreviousValue=true \
           ParameterKey=GcpWifServiceAccountEmail,UsePreviousValue=true \
           ParameterKey=AlarmEmail,UsePreviousValue=true \
           ParameterKey=BootstrapVersion,UsePreviousValue=true \
         --region "${REGION}" --profile "${PROFILE}" \
         --query Id --output text)
       aws cloudformation wait change-set-create-complete \
         --stack-name "${STACK}" --change-set-name "${CS1_ARN}" \
         --region "${REGION}" --profile "${PROFILE}"
       verify_metadata_only_changeset "${CS1_ARN}"
       aws cloudformation execute-change-set \
         --stack-name "${STACK}" --change-set-name "${CS1_ARN}" \
         --region "${REGION}" --profile "${PROFILE}"
       aws cloudformation wait stack-update-complete \
         --stack-name "${STACK}" \
         --region "${REGION}" --profile "${PROFILE}"

       # (h) 2 回目（一時キーを除去して元の UTF-8 テンプレートへ復元）
       CS2_ARN=$(aws cloudformation create-change-set \
         --stack-name "${STACK}" \
         --change-set-name "${RUN_TAG}-revert" \
         --change-set-type UPDATE \
         --template-url "https://s3.${REGION}.amazonaws.com/${BUCKET}/${KEY_ORIG}" \
         --role-arn "${EXEC_ROLE_ARN}" \
         --capabilities CAPABILITY_IAM \
         --parameters \
           ParameterKey=GoogleCloudProject,UsePreviousValue=true \
           ParameterKey=GcpWifAudience,UsePreviousValue=true \
           ParameterKey=GcpWifServiceAccountEmail,UsePreviousValue=true \
           ParameterKey=AlarmEmail,UsePreviousValue=true \
           ParameterKey=BootstrapVersion,UsePreviousValue=true \
         --region "${REGION}" --profile "${PROFILE}" \
         --query Id --output text)
       aws cloudformation wait change-set-create-complete \
         --stack-name "${STACK}" --change-set-name "${CS2_ARN}" \
         --region "${REGION}" --profile "${PROFILE}"
       verify_metadata_only_changeset "${CS2_ARN}"
       aws cloudformation execute-change-set \
         --stack-name "${STACK}" --change-set-name "${CS2_ARN}" \
         --region "${REGION}" --profile "${PROFILE}"
       aws cloudformation wait stack-update-complete \
         --stack-name "${STACK}" \
         --region "${REGION}" --profile "${PROFILE}"

       # 復元後のスタックが UPDATE_COMPLETE かつ RoleARN が専用実行ロールで、テンプレートに一時キーが残らず
       # 合成済みテンプレートと一致することを確認できたときだけ、一時テンプレート（S3 とローカル作業ディレクトリ）を削除する。
       aws cloudformation describe-stacks \
         --stack-name "${STACK}" --region "${REGION}" --profile "${PROFILE}" --output json \
       | jq -e --arg role "${EXEC_ROLE_ARN}" '
           (.Stacks | length == 1)
           and .Stacks[0].StackStatus == "UPDATE_COMPLETE"
           and .Stacks[0].RoleARN == $role
         ' > /dev/null
       check_template_match

       purge_s3_key "${KEY_ADD}"
       purge_s3_key "${KEY_ORIG}"
       rm -rf "${WORK_DIR}" cdk.out
       ```

       - **途中で停止した場合の後始末**:
         - まず `aws cloudformation describe-stacks --stack-name AwsCdkStack --region ap-northeast-1 --profile soraride-prod --query "Stacks[0].[StackStatus,RoleARN]"` と `describe-stack-events` でスタック状態を確認する。1 回目（`${RUN_TAG}-add`）実行後に 2 回目（`${RUN_TAG}-revert`）が失敗・停止した場合は、**復元が完了するまで変更セット `${RUN_TAG}-revert`、S3 の `${KEY_ORIG}`、`${WORK_DIR}/original.json` を削除しない**。
         - 本体が表示した `RUN_TAG` を設定して次を実行する（本体と同じく、ファイルに保存して `bash <ファイル>` で実行する）。このブロックは **最初に復元の完了を確認する**（スタックが更新中でなく、デプロイ済みテンプレートが合成済みテンプレートと一致して一時キーが残っていないこと）。確認できたときだけ、未実行の変更セット、S3 の対象キーの全バージョン・削除マーカー、ローカル作業ディレクトリを削除する。`put-object` の応答が失われて VersionId がわからない場合も、`list-object-versions` の一覧から削除する。`RUN_TAG` がわからない場合は、`aws s3api list-object-versions --bucket <バケット> --prefix manual-role-switch/ --query "[Versions,DeleteMarkers][].Key"` でキー名から確認する。
         - 復元を確認できなければ、変更セット・S3・ローカルのどれも削除せず、`RESTORE_PENDING: ...` の 1 行を表示して非ゼロで止まる。その場合は復元してから、このブロックを再実行する。`${RUN_TAG}-revert` が残っていれば、本体の `verify_metadata_only_changeset` と同じ条件を確かめてから `execute-change-set` と `wait stack-update-complete` を実行する。残っていなければ、本体の (h) と同じ手順で `${KEY_ORIG}` から作り直す。

         ```bash
         set -euo pipefail

         cd aws-cdk
         PROFILE="soraride-prod"
         REGION="ap-northeast-1"
         STACK="AwsCdkStack"
         BUCKET="cdk-hnb659fds-assets-652333062396-ap-northeast-1"
         RUN_TAG="<本体が表示した RUN_TAG>"
         if [[ ! "${RUN_TAG}" =~ ^manual-role-switch-[0-9]{8}T[0-9]{6}Z-[0-9a-f]{8}$ ]]; then
           echo "RUN_TAG の形式が不正です" >&2
           exit 1
         fi
         KEY_ADD="manual-role-switch/${RUN_TAG}-add-meta.json"
         KEY_ORIG="manual-role-switch/${RUN_TAG}-original.json"

         # 何かを削除する前に、復元が完了していること（スタックが更新中でなく、デプロイ済みテンプレートが
         # 合成済みテンプレートと一致すること）を確認する。確認できなければ、復旧に使う変更セット・S3・ローカルの
         # 原本をすべて残して止まる。
         CHECK_DIR=$(mktemp -d)
         restore_confirmed() {
           aws cloudformation describe-stacks \
             --stack-name "${STACK}" --region "${REGION}" --profile "${PROFILE}" --output json \
           | jq -e '(.Stacks | length == 1) and (.Stacks[0].StackStatus | test("_COMPLETE$")) and (.Stacks[0].StackStatus | test("IN_PROGRESS") | not)' > /dev/null \
           && pnpm cdk:synth "${STACK}" --quiet \
           && aws cloudformation get-template \
             --stack-name "${STACK}" --template-stage Original \
             --region "${REGION}" --profile "${PROFILE}" --output json \
             > "${CHECK_DIR}/deployed.json" \
           && pnpm --silent prod:check-template-match "${CHECK_DIR}/deployed.json" cdk.out/AwsCdkStack.template.json
         }
         if ! restore_confirmed; then
           rm -rf "${CHECK_DIR}"
           echo "RESTORE_PENDING: 復元を確認できないため、変更セット ${RUN_TAG}-add / ${RUN_TAG}-revert、S3 の ${KEY_ADD} / ${KEY_ORIG}、ローカルの ${TMPDIR:-/tmp}/${RUN_TAG}.* を復旧用に残しました" >&2
           exit 1
         fi

         # 未実行の変更セットが残っていれば削除する（実行済み・未作成のものはエラーを無視する）。
         for cs in "${RUN_TAG}-add" "${RUN_TAG}-revert"; do
           aws cloudformation delete-change-set --stack-name "${STACK}" --change-set-name "${cs}" \
             --region "${REGION}" --profile "${PROFILE}" > /dev/null 2>&1 || true
         done

         # 対象キーの全バージョンと削除マーカーを --version-id 付きで削除し、何も残っていないことを確認する。
         for key in "${KEY_ADD}" "${KEY_ORIG}"; do
           listing=$(aws s3api list-object-versions --bucket "${BUCKET}" --prefix "${key}" \
             --region "${REGION}" --profile "${PROFILE}" --output json)
           versions=$(jq -r --arg key "${key}" \
             '[(.Versions // [])[], (.DeleteMarkers // [])[]] | map(select(.Key == $key)) | .[].VersionId' \
             <<< "${listing}")
           for ver in ${versions}; do
             aws s3api delete-object --bucket "${BUCKET}" --key "${key}" --version-id "${ver}" \
               --region "${REGION}" --profile "${PROFILE}" > /dev/null
           done
           aws s3api list-object-versions --bucket "${BUCKET}" --prefix "${key}" \
             --region "${REGION}" --profile "${PROFILE}" --output json \
           | jq -e --arg key "${key}" \
               '[(.Versions // [])[], (.DeleteMarkers // [])[]] | map(select(.Key == $key)) | length == 0' > /dev/null
         done

         for dir in "${TMPDIR:-/tmp}/${RUN_TAG}".*; do
           if [ -d "${dir}" ]; then
             rm -rf -- "${dir}"
           fi
         done
         rm -rf "${CHECK_DIR}" cdk.out
         ```

       - **(i) 完了確認**: 下の「Actions 再開前の確認」チェックリスト 4 点をすべて確認してから、本番の GitHub Actions（`diff` / `deploy`）を再開する。
   - **Actions 再開前の確認（初回移行・管理者ロール復旧の共通チェックリスト）**: 次の 4 点をすべて確認してから GitHub Actions の本番 `diff` / `deploy` を再開する。
     1. `AwsCdkStack` が正常状態（`UPDATE_COMPLETE` または `CREATE_COMPLETE`）かつ `RoleARN` が専用実行ロールであること:
        `aws cloudformation describe-stacks --stack-name AwsCdkStack --region ap-northeast-1 --profile soraride-prod --query "Stacks[0].[StackStatus,RoleARN]"`
        → `["UPDATE_COMPLETE", "arn:aws:iam::652333062396:role/youtube-study-space-aws-cdk-cfn-exec-prod"]`
     2. 現行テンプレート（`get-template --template-stage Original`）に一時変更が残っておらず、合成済みテンプレートと整合していること。`pnpm cdk:synth AwsCdkStack --quiet` のあと、`aws cloudformation get-template --stack-name AwsCdkStack --template-stage Original --region ap-northeast-1 --profile soraride-prod --output json > <作業ディレクトリ>/deployed.json` を保存し、`pnpm --silent prod:check-template-match <作業ディレクトリ>/deployed.json cdk.out/AwsCdkStack.template.json` が `TEMPLATE_MATCH` を出力して終了コード 0 になることを確認する（テンプレート本文は画面に出さない）。
     3. 4 つの SFN ロールすべてに Permissions Boundary が付いていること（各ロール名に対して確認）:
        `aws iam get-role --role-name <ロール名> --profile soraride-prod --query "Role.PermissionsBoundary.PermissionsBoundaryArn"`
        → `"arn:aws:iam::652333062396:policy/youtube-study-space-aws-cdk-sfn-boundary-prod"`
     4. 不要な変更セット（手順 4・6 で作成した手動変更セット、途中で止まって残った `cdk-diff-change-set-*`、残留 `gha-*`）が残っていないこと（`aws cloudformation list-change-sets --stack-name AwsCdkStack --region ap-northeast-1 --profile soraride-prod` で確認し、残っていれば `delete-change-set` で削除する）。

7. GitHub Environment 2 つ（`diff` 用の `aws-cdk-prod-diff` と `deploy` 用の `aws-cdk-prod-deploy`）を設定する。

   | Environment | ブランチ制限 | 保護設定 | `AWS_CDK_ACCOUNT_ID` | `AWS_CDK_REGION` | `AWS_CDK_DEPLOY_ROLE_ARN` |
   | --- | --- | --- | --- | --- | --- |
   | `aws-cdk-prod-diff` | `main` のみ | `can_admins_bypass: false`（実行権限なし・`cdk-diff/*.json` 配置と diff 変更セット操作のみのためレビュー必須は任意） | `652333062396` | `ap-northeast-1` | `arn:aws:iam::652333062396:role/youtube-study-space-aws-cdk-diff-prod` |
   | `aws-cdk-prod-deploy` | `main` のみ | Required reviewers（オーナー承認可）・`can_admins_bypass: false` | `652333062396` | `ap-northeast-1` | `arn:aws:iam::652333062396:role/youtube-study-space-aws-cdk-deploy-prod` |

   `aws-cdk-prod-diff` の作成・変数設定例:

   ```text
   gh api -X PUT repos/kani3camp/youtube-study-space/environments/aws-cdk-prod-diff --input - <<'JSON'
   {"deployment_branch_policy": {"protected_branches": false, "custom_branch_policies": true}, "can_admins_bypass": false}
   JSON
   gh api -X POST repos/kani3camp/youtube-study-space/environments/aws-cdk-prod-diff/deployment-branch-policies -f name=main -f type=branch
   gh variable set AWS_CDK_ACCOUNT_ID --env aws-cdk-prod-diff --body "652333062396"
   gh variable set AWS_CDK_REGION --env aws-cdk-prod-diff --body "ap-northeast-1"
   gh variable set AWS_CDK_DEPLOY_ROLE_ARN --env aws-cdk-prod-diff --body "arn:aws:iam::652333062396:role/youtube-study-space-aws-cdk-diff-prod"
   ```

   既存の `aws-cdk-prod-deploy` は上記表と一致していることを確認する。

8. `main` ブランチから `mode=diff`（`aws-cdk-prod-diff`）を実行して認証・`AwsCdkStack` の `RoleARN` 検査・差分表示を確認し、続いて `approved_sha` を付けて `mode=deploy`（`aws-cdk-prod-deploy`）を確認する。

### 実行ロールの権限を変えるとき

本番の実行ロールに必要な権限は、合成した `AwsCdkStack` のテンプレートから [`production-execution-requirements.ts`](lib/production-execution-requirements.ts) が求める。[テスト](test/production-execution-requirements.test.ts)は、求めた一覧と [`github-production-execution.ts`](lib/github-production-execution.ts) のポリシーを比べ、足りないときも余分なときも失敗する。

- **テストが失敗する変更**: Lambda・ルール・ログ購読を増やした、Lambda に `VpcConfig` や `Tags` を付けた、Lambda の `.Arn` を新しい種類のリソースから参照した、など。分類していない種類は `Unclassified resource type` で止まる。`Fn::If` や `Fn::Join` で組み立てたロール・ロググループ名・ルールのターゲットなど、対象を決められない書き方も例外で止まる。
- **権限の決め方**: 公式のリソーススキーマの `handlers.<操作>.permissions` を起点にし、使わない操作には理由を書く。対象は ARN で絞り、IAM の仕様で絞れない操作だけリージョン条件付きの `*` にする。「再評価だけ」（`REEVALUATED_ONLY`）に足せるのは、DEV の `deploy` のイベントで、参照先の Lambda が更新されてもそのリソースに更新が出ないことを確かめた種類だけである。
- **「再評価だけ」の種類に更新が出たとき**: 本番では更新の権限がないため、反映が途中で失敗して巻き戻る。巻き戻しでも同じ更新が呼ばれて止まることがある。DEV の `deploy` のイベントで先に見つけたら、本番へ反映する前に `UPDATE_CONTRACTS` へ移し、更新の権限を足して再適用する。
- **Deny と Condition**: 必要な権限との比較は Allow の操作と対象だけを見る。Deny と Condition はテストで全体を固定しているので、変えるときは期待値も直す。
- **実行ロールに手で足さない**: 管理ポリシー・別のインラインポリシー・Permissions Boundary が 1 つでも付いていると、許可や拒否が変わっていなくても本番の `diff` と `deploy` は止まる。調査などで一時的に付けたら、外してから再開する。
- **公式スキーマの写し**: [`cloudformation-handler-permissions.json`](test/fixtures/cloudformation-handler-permissions.json) は、使う種類だけを公開の zip（`source` の URL。AWS の認証は不要）から抜き出したもの。種類を足すときと、AWS 側の必要権限が変わったときに更新する。
- **適用の順序**: ポリシーの変更は、マージしただけでは AWS に反映されない。`main` に入ったコミットから、管理者が `AwsCdkGitHubExecutionProd`（[手順 3](#本番の初回設定と移行手順オーナーが一度だけ行う)）を再適用する。信頼スタックも変わっていれば、続けて `AwsCdkGitHubDeployProd`（手順 5）を再適用する。どちらも済むまで、本番の `diff` と `deploy` は `FAILURE execution-role-unverified` で止まる。
- **信頼スタックの再適用では `CreateGitHubOidcProvider` を渡さない**。省略すれば前回の値が引き継がれる。前回 `true` で作ったスタックに `false` を渡すと、GitHub の OIDC プロバイダーがスタックの管理から外れる（`RemovalPolicy.RETAIN` のため実体は残る）。

CI と `diff` の確認は、コードで分かる範囲を対象にしている。AWS がハンドラーの必要権限を変えた場合や、サービスコントロールポリシーなど実行ロール以外の制限による失敗は、実際の更新まで分からない。

### ビルド対象の分離と初回移行（DEV・本番共通）

Lambda 用アセット（`Dockerfile.lambda`）は `/cmd/batch` と `/Dockerfile.fargate` を除外し、Fargate 用アセット（`Dockerfile.fargate`）は `/cmd/lambda` と `/Dockerfile.lambda` を除外する（`**/node_modules` や `system/.dockerignore` の `/cmd/youtube-bot` などの既存除外は維持し、`core/`・`internal/`・`go.mod`・`go.sum` は両方に含める）。これにより、Lambda だけの変更で Fargate の asset hash が変わらず、batch だけの変更で Lambda の asset hash が変わらない（回帰テストは [`aws-cdk.test.ts`](test/aws-cdk.test.ts)）。

- **初回移行の影響（DEV・本番共通）**: ビルドコンテキストの内容が変わるため、この変更を取り込んだ**初回デプロイだけは DEV・本番とも Lambda 7 本と Fargate バッチ（`DailyBatchTaskDefinition` の置換 + 4 つの SFN `IAM::Policy` の参照再評価 + Lambda `.Arn` を参照する既存下流リソースの動的伝播）の両方が更新される**。
  - **DEV**: `dev` へマージ後、通常の `deploy-aws-cdk.yml`（`environment=development`, `mode=diff` → `mode=deploy`）または手元の `pnpm cdk:deploy --profile soraride-dev` で 1 回更新すれば移行完了。
  - **本番**: `main` へマージ後、上記の初回設定手順 6（手元デプロイ）または初回設定完了後の `deploy-aws-cdk.yml`（`environment=production`, `mode=diff` → `mode=deploy`）で両イメージが更新され、以降は Lambda のみ変更時に Fargate タスク定義へ波及しなくなる。
- **既知の非 ASCII 差分とメタデータ**: CloudFormation の `GetTemplate` では日次バッチ SFN 完了メッセージの日本語が `?` 化して返ることがあるが、実際の変更セット（`DescribeChangeSet`）に含まれないため本番の変更セット検査は誤拒否しない。Lambda リソースの `Metadata` は `aws:asset:path`（新イメージタグと一致する `asset.<64 桁 hex>`）の更新のみ許可し、最上位 `Metadata` やその他のリソース `Metadata` 変更は拒否している。

### 日次バッチのイメージのクロスコンパイル

日次バッチのイメージ（`Dockerfile.fargate`）は `linux/arm64`、GitHub Actions のランナーは `amd64` である。`Dockerfile.fargate` は RUN を含むビルドステージを `FROM --platform=$BUILDPLATFORM` でランナーのアーキテクチャのまま動かし、CGO なしの Go を `GOARCH=${TARGETARCH}`（CDK のアセットが指定する `linux/arm64` の `arm64`）でクロスコンパイルする。最後のステージ（distroless）は RUN を持たず COPY だけなので、arm64 の命令を実行する場面がなく、`deploy` ジョブに QEMU（`docker/setup-qemu-action`）は要らない。

- この形（RUN を含むステージはすべて `--platform=$BUILDPLATFORM`、最後のステージに RUN がない、`GOARCH` は `TARGETARCH` から決まる）は [`fargate-dockerfile.test.ts`](test/fargate-dockerfile.test.ts) で検査し、`deploy` ジョブに QEMU を戻さないことは [`test_ci_aws_cdk_deploy.py`](../.github/scripts/test_ci_aws_cdk_deploy.py) で検査する。最後のステージに RUN を足す必要が出たら、QEMU を戻すのではなくビルドステージで済ませる。
- `TARGETARCH` は BuildKit がビルドの `--platform` から渡す。値が入らない場合にホストのアーキテクチャのバイナリが黙って入らないよう、ビルドステージは `GOARCH` が空なら失敗する。
- `Dockerfile.lambda`（`linux/amd64`）はランナーと同じアーキテクチャなので対象外。

## 日次バッチと通知の運用メモ

- 日次バッチ: EventBridge Scheduler が **00:00 JST** に `start_daily_batch` を実行 → Step Functions 起動。**SFN は先頭で 15 秒 Wait** したうえで ECS Fargate を直列実行（`reset-daily-total` → `update-rp` → `transfer-bq`）。
- 手動の日次処理: `manual-reset-daily-total`・`manual-update-rp`・`manual-transfer-bq` の 3 つのステートマシンが、対応するジョブを 1 つずつ実行する。ジョブが失敗すると、定時の日次バッチと同じく、失敗の内容（`failure`）を付けた通知を 1 件送り、実行も失敗（`FAILED`）で終わる。
- 定時実行では各ジョブの進捗・件数を CloudWatch Logs に記録し、全ジョブが成功したときに `BatchCompletionTopic` 経由で Discord へ完了を1件送信。
- 失敗通知は SNS Topic 経由で `sns_notify_discord` Lambda が Discord へ送信。
- Lambdaの Errors>0 と、定時の日次バッチの Step Functions ExecutionsFailed>0・ExecutionsTimedOut>0 のアラームをSNSに連携。
  - 全体の上限（3時間）に達した実行は、ジョブの失敗通知も `ExecutionsFailed` も出ないため、`ExecutionsTimedOut` のアラームで知らせる。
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