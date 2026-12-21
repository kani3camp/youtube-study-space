# Terraform の非公開入力（Secret Manager）

Core（`infra/gcp`）と MyPage（`infra/mypage-platform`）の Terraform Plan / Apply が使う非公開入力の置き場所、取得の順序、読取主体、版の固定、移行・鍵更新・復旧の手順をまとめます。
正本は [`terraform_private_inputs.py`](../../../.github/scripts/terraform_private_inputs.py)（対象ごとの取得元・Secret 名・数値版・読取主体）、[`bootstrap_private_inputs.py`](../scripts/bootstrap_private_inputs.py)（オーナーの準備と読み戻し）、各 reusable workflow の step 順です。
認証・実行境界の全体は [Terraform 認証・実行境界](terraform-authentication-boundary.md) を参照してください。

## 目的

GitHub Environment の Secret は、その Environment を参照する job なら、どのブランチ・どの workflow でも受け取れます（DEV の Plan / Apply Environment はブランチで制限していません）。
非公開入力を Secret Manager に置き、信頼条件（repository・owner・actor・event・Environment・caller・reusable・ref・SHA・初回実行）を満たす job だけが、Secret 単位の読取権限で決まった版を読むようにします。
GitHub には、認証を始めるための公開可能な識別情報、Environment の承認、ブランチ保護だけを残します。

## 棚卸し

| 入力 | 対象 | 中身 | Secret Manager の Secret | 読める job |
| --- | --- | --- | --- | --- |
| managed inputs（旧 `GCP_TERRAFORM_MANAGED_INPUTS_JSON`） | Core DEV / PROD | `schema_version`・private baseline の `tfvars`・`manifest`。wire 形式と 48 KiB の上限は従来どおり。Secret Manager では `plan_integrity_key` を含めない（旧経路の wire には従来どおり含む） | `terraform-core-normal-inputs` | 手動 Plan / Apply。DEV はオーナーの PR Plan も（従来どおり `tfvars` が要るため） |
| Plan / Apply の照合鍵（旧経路では managed inputs の `plan_integrity_key`） | Core DEV / PROD | 32 バイトの小文字 hex 64 桁（改行なし） | `terraform-core-plan-integrity-key` | 手動 Plan / Apply だけ。PR Plan は commitment を作らないので読まない |
| Plan 照合鍵（旧 `MYPAGE_PLAN_HMAC_KEY`） | MyPage DEV / PROD | Plan / Apply の commitment の鍵（32 文字以上） | `terraform-mypage-plan-hmac-key` | 手動 Plan / Apply だけ。PR Plan は commitment を作らないので読まない |
| 実行設定（旧 `MYPAGE_RUNTIME_SETTINGS_JSON`） | MyPage DEV / PROD | image の digest・source SHA、project 番号、Web アプリ ID、公開 origin、3 つの Secret の版番号など（OAuth / YouTube の本文は含まない） | `terraform-mypage-runtime-settings` | 手動 Plan / Apply。DEV はオーナーの PR Plan も |

- GitHub に残すもの: `GCP_TERRAFORM_NORMAL_WIF_PROVIDER` / `GCP_TERRAFORM_NORMAL_SERVICE_ACCOUNT`、`MYPAGE_GCP_WIF_PROVIDER` / `MYPAGE_GCP_SERVICE_ACCOUNT`（認証開始用）と、AWS State の `*_STATE_BUCKET` / `*_STATE_ACCOUNT*` / `*_BACKEND_ROLE_ARN` / `*_BACKEND_ROLE_ID`。いずれも資格情報ではなく、認証は AWS / GCP の trust が判定します。MyPage の WIF / SA は image build（`Deploy MyPage API` / `Deploy Maintenance Operator`）も使うので、移行で消さないでください。
- 読取主体の識別情報（project 番号・pool・provider）は公開可能な固定値として `terraform_private_inputs.py` に置き、GitHub の Secret にはしません。
- 範囲外: MyPage の配備・Maintenance・Hosting の各 workflow は認証開始用の識別情報だけを使い、非公開入力を持ちません。OAuth / YouTube の本文はアプリの Secret（Terraform 管理の `mypage-*`）にあり、この仕組みとは別です。

## 取得の順序

各 Plan / Apply job（`normal_plan` / `normal_apply`、`foundation_plan` / `foundation_apply`）は次の順に進み、どこで失敗しても停止します。

1. 認証前の検査: Core は `terraform_normal_ops.py stage`、MyPage は `foundation_ops.py preflight`。actor・ref・SHA・caller・Environment・source checkout を、資格情報も非公開入力もない状態で確かめ、0700 の非公開ディレクトリを作ります。
2. 取得元の選択: `terraform_private_inputs.py source` が、このファイルに固定した取得元（`secret-manager` か `github-environment`）を出力し、次の 2 つの step のどちらか一方だけが動きます。
3. Secret Manager から取得（`fetch`）: GitHub の OIDC トークンを読取用 pool の audience で受け取り、claims（Environment・caller・reusable・ref・SHA・actor・run）を確かめてから Google STS で交換し、固定した数値版だけを読みます。CRC32C と版の名前を照合し、非公開ディレクトリ内の 0600 のファイル 1 つに書きます。トークンはメモリにだけ置きます。
   旧経路（`stage-legacy`）は移行期間だけのもので、オーナーの `terraform.yml` からだけ Environment Secret を同じファイルに置きます。Secret Manager の取得に失敗しても旧経路には切り替えません。MyPage の PR Plan には、旧経路でも `MYPAGE_PLAN_HMAC_KEY` を渡しません。workflow は `pull_request` のときこの Environment Secret を step の環境に置かず（空を渡す）、`stage-legacy` はそのイベントで読まない入力に値が渡っていれば停止します。Core の旧経路は鍵を wire の中に持つので、PR Plan からの分離は Secret Manager への切替で実現します。
4. 入力の検証: Core は `terraform_normal_ops.py inputs`、MyPage は `foundation_ops.py inputs`。置かれたファイルの対象・役割・イベント・版を照合し、wire・鍵・実行設定を検証して、鍵をログのマスクに登録します。マスクの登録（`::add-mask::`）には鍵を生のまま連結するので、鍵は 1 行の表示可能な ASCII に限ります。MyPage の Plan 照合鍵は空白・`%`・改行などの制御文字・非 ASCII を含むと、何も出力せずに停止します（`%` は workflow command のエスケープとして解釈され、マスクが鍵と一致しなくなるため）。
5. Terraform 用の OIDC 検査、AWS State の role 引受け、GCP の Terraform 用 SA の認証、Plan / Apply。
6. cleanup（always）が非公開ディレクトリごと消します。

image build の job（`image_build`）は手順 2〜4 を持たず、その identity には Secret の読取権限もありません。

## 読取主体

| 対象 | GCP project | WIF pool / provider | condition の正本 |
| --- | --- | --- | --- |
| `core-dev` | `test-youtube-study-space` | `core-tf-inputs` / `github-actions` | `bootstrap_normal_ops.condition()`（Terraform 用の DEV provider と同じ条件） |
| `core-prod` | `youtube-study-space` | `core-tf-inputs` / `github-actions` | `bootstrap_production_normal_ops.CONDITION`（`main`・オーナーだけ） |
| `mypage-dev` | `test-youtube-study-space` | `mypage-tf-inputs` / `github-actions` | `foundation_contract.input_reader_condition()`（Terraform の caller だけ。image build の caller を含めない） |
| `mypage-prod` | `youtube-study-space` | `mypage-tf-inputs` / `github-actions` | 同上（本番は PR を含めない） |

- サービスアカウントは使いません。pool の主体 `principal://iam.googleapis.com/projects/<番号>/locations/global/workloadIdentityPools/<pool>/subject/340900071:<Environment>:<event>`（`google.subject` の対応付けは `terraform_private_inputs.MAPPING`）に、Secret 単位で `roles/secretmanager.secretAccessor` だけを付けます。pool 全体の `principalSet` は使いません。
- PR の主体（`:pull_request`）は Plan の Environment だけで、Core と MyPage の照合鍵には付けません。
- 既存の Terraform 用 SA（`terraform-*-normal-*`）と MyPage の `mypage-foundation-*`（Apply は image build と共用）には本文の読取権限を付けません。`bootstrap_private_inputs.py --check` が project と上位の付与も含めて確かめます（下の「切替の停止要件」）。

## 版の固定

- `terraform_private_inputs.py` の `version` が Secret の数値版です。`latest` は使いません。Plan と Apply は同じ run の同じ SHA のこのファイルを読むので、同じ版を使います。鍵や設定が違えば HMAC の照合で Apply が止まります。
- 版を変えるのは、このファイルの変更（レビュー済みの PR）だけです。別の Secret の版番号が同じとは限らないので、Secret ごとに確かめます。
- `version` を `None` にできるのは `optional` の入力（MyPage の実行設定）だけで、「初回の基盤構築で、まだ実行設定が無い」ことを意味します。取得の失敗、権限エラー、無効な版、空の本文は未設定とみなさず停止します。既存の Cloud Run API があるのに実行設定が無ければ、従来どおり Plan で停止します。

## 準備（オーナー、Terraform の外）

推奨順は DEV Core → DEV MyPage → PROD Core → PROD MyPage です。各組を準備しても、取得元を切り替える PR が入るまで既存の経路は変わりません。

1. 原本を用意する: GitHub の Environment Secret は読み戻せません。管理端末で、採用済みの原本と配備記録から作ります。ファイルは checkout の外に 0600 で置き、値をコマンド引数・シェル履歴・チャット・公開ログに出しません。
   - Core の managed inputs: 採用済みの原本から `schema_version`・`tfvars`・`manifest` を保ち、`plan_integrity_key` を除いた wire にします。リポジトリの `normal.tfvars.json` では代用できません。
   - Core の照合鍵: 旧い鍵は使わず、新しい暗号学的乱数（32 バイトの小文字 hex 64 桁、改行なし）を別のファイルにします。例: `(umask 077; python3 -c 'import secrets, sys; sys.stdout.write(secrets.token_hex(32))' > "$CORE_KEY_FILE")`。
   - MyPage の Plan 照合鍵: 新しい独立した乱数（32 バイトの hex を推奨。改行を付けない）。32〜1024 文字の、空白と `%` を除く表示可能な ASCII だけが通ります。4 組それぞれ別の鍵にし、同じ組の Plan / Apply だけが共有します。
   - MyPage の実行設定: 承認済みの原本と配備記録から作り、OAuth の Secret 版など現行の値と照合します。本文は不要です。古い控えや復旧用スクリプトの固定値は、そのまま使わず現行の値と再照合します。
2. 原本を手元で検査する（クラウドに接続しない。リポジトリのルートで実行）:

   ```bash
   # Core: 鍵を除いた wire と、別ファイルの鍵を検査する（wire を作るときは encode_input_transport(raw, keyless=True)）
   python3 - "$CORE_INPUTS_FILE" "$CORE_KEY_FILE" <<'PY'
   import re, sys; sys.path.insert(0, 'infra/gcp/scripts')
   import terraform_runtime as r
   r.decode_input_transport(open(sys.argv[1], 'rb').read(), keyless=True)
   assert re.fullmatch('[0-9a-f]{64}', open(sys.argv[2]).read()); print('core inputs: ok')
   PY
   # MyPage: 現行の validator で実行設定を検査する（DEV の例。本番は MYPAGE_TARGET=production）
   MYPAGE_TARGET=development python3 - "$RUNTIME_SETTINGS_FILE" "$MYPAGE_GCP_WIF_PROVIDER" <<'PY'
   import sys; sys.path.insert(0, 'infra/mypage-platform/scripts')
   import foundation_ops as ops
   ops.parse_runtime_settings(open(sys.argv[1]).read(), {'MYPAGE_GCP_WIF_PROVIDER': sys.argv[2]}); print('runtime settings: ok')
   PY
   ```

3. 読取主体と Secret の容器を作る（gcloud の本人ログイン）。`--apply` は API の有効化、pool / provider、Secret の容器、accessor の追加だけを行い、本文には触れません。
   - project ID・番号・稼働状態、操作者、API 一覧を確認します。必要な API が無効なら、`--check` は `NOT READY` で止まり、`--apply` は不足 API だけを先に有効化して再確認します。反映待ちで `services-readback` になったら、反映後に再実行します。以降の検査で停止しても有効化した API は残ります。
   - 資源（pool・論理削除済みを含む全 provider・Secret とその IAM・版・project と上位の IAM・付与されたロールの権限）を読んで検証し終えるまで、資源の作成・更新は行いません。予定外の状態（余計な accessor、条件付きの付与、condition の無い・正本と違う provider、別の provider、無効な pool、`allowedAudiences` や `jwksJson` の設定、読めないロール）は書く前に `STOP; reason=...` で止まり、自動では直しません。直してから再実行します。
   - 書き込みの途中で失敗すると `PARTIAL` で、終わった段階・失敗した段階・未着手の段階を出して止まります。同じコマンドを再実行すると、読み直した状態から残りだけを書きます。
   - 「見つからない」を未作成と読むのは、無いことが許される読取（pool・provider・Secret・版）だけです。書き込みが `NOT_FOUND` で失敗した場合も完了とは数えず `PARTIAL` で止まり、以後の書き込みはしません。権限不足、部分出力を伴う失敗、成功でも標準出力が空または JSON の `null` だった読取は異常として停止します。

   ```bash
   python3 infra/gcp/scripts/bootstrap_private_inputs.py --target core-dev --apply
   ```

4. 版を追加する。ファイルから渡し、値を引数に書きません。新しい Secret の最初の版は `1` です。

   ```bash
   gcloud secrets versions add terraform-core-normal-inputs --project=test-youtube-study-space --data-file="$CORE_INPUTS_FILE"
   gcloud secrets versions add terraform-core-plan-integrity-key --project=test-youtube-study-space --data-file="$CORE_KEY_FILE"
   ```

5. 読み戻す（本文は読みません）。終了コードは次のとおりです。
   - `0`（`PASS (automatic checks only)`）: pool・provider・Secret ごとの accessor・固定した版、project と上位の付与を自動で確かめた範囲で問題がない。続けて出る `OWNER-CONFIRMATION-REQUIRED` の項目は、自動では確かめていません。
   - `2`（`PENDING`）: 固定した版がまだ有効でない。
   - `3`（`BLOCKED`）: 操作しているオーナー以外に、本文の読取・IAM の付け直し（Secret・project と上位・service account の IAM、カスタムロールの変更）・読取用 WIF の変更・成り済ましの権限が project か上位で付いている（`BLOCKING-GRANT` に主体と分類。人・グループの値は伏せる）。オーナーが審査できる service agent の付与は、あわせて `REVIEWABLE-SERVICE-AGENT-GRANT` に出ます（下の「service agent の個別審査」）。
   - `1`（`STOP` / `NOT READY` / `PARTIAL`）: 予定外の状態、読取の失敗、`--check` で作るものが残っている、書き込みの途中の失敗、現在の付与と一致しない審査済みの組（`reason=reviewed-grant-*`）。

   ```bash
   python3 infra/gcp/scripts/bootstrap_private_inputs.py --target core-dev --check
   ```

### service agent の個別審査

Google は API を使い始めた project に service agent を作り、公式のロールを自動で付けます。例えば Cloud Run の service agent（`service-<project 番号>@serverless-robot-prod.iam.gserviceaccount.com`）は project で `roles/run.serviceAgent` を持ち、このロールは `iam.serviceAccounts.getAccessToken`・`actAs`・`getOpenIdToken`・`signBlob` を含みます（[service agents](https://cloud.google.com/iam/docs/service-agents)、[Cloud Run のロール](https://cloud.google.com/iam/docs/roles-permissions/run)）。既定ではこれも `BLOCKED` です。

- 例外は既定で無く、リポジトリにも承認を置きません。オーナーが実行のたびに、審査した付与を `--reviewed-service-agent-grant` で 1 つずつ渡したときだけ、その付与を `BLOCKED` の判定から外します。外した付与は毎回 `OWNER-REVIEWED-SERVICE-AGENT-GRANT` に出ます。
- 渡すのは `project=<project ID>;member=serviceAccount:<service agent>;role=<ロール>;permissions=<危険な権限,...>`（この順・権限は昇順）の完全な組です。`permissions` は、そのロールが実行時に持つ審査対象の権限すべてで、`REVIEWABLE-SERVICE-AGENT-GRANT` の行と同じ形です。行をそのまま写す前に、主体・ロール・権限を公式の資料と照らして確かめます。
- 外せるのは `bootstrap_private_inputs.SERVICE_AGENT_ROLES` にある公式のロールと、対象 project の番号から作る完全な主体名の組で、対象 project そのものへの条件なしの付与だけです（現在は Cloud Run の service agent だけ）。主体名のパターンでは判定しません。Terraform の Apply SA・image build の SA・人・グループは例外にできません。一覧に足すには、公式の資料を確かめたレビュー済みの変更が要ります。
- 別の project・主体・ロールの組や、一覧に無いロールは読み取りの前に停止します。条件付きの付与、folder / organization からの付与、ロールに審査対象の権限が増えた場合は組が一致せず、何も書かずに停止します（`reason=reviewed-grant-unmatched`。外せる組を出します）。審査し直してから渡し直します。
- DEV と PROD は project が違うので、組も別です。

```bash
python3 infra/gcp/scripts/bootstrap_private_inputs.py --target core-dev --check \
  --reviewed-service-agent-grant 'project=test-youtube-study-space;member=serviceAccount:service-<project 番号>@serverless-robot-prod.iam.gserviceaccount.com;role=roles/run.serviceAgent;permissions=<審査した権限,...>'
```

## 切替の停止要件

取得元を `secret-manager` に切り替える PR は、その対象について次をすべて満たすまで出しません。満たせない間は旧経路のままにします。

1. `bootstrap_private_inputs.py --check` が `0`（PASS）。`BLOCKED`・`PENDING`・`STOP` の間は切り替えません。service agent の付与を外して PASS にした場合は、渡した組と審査の根拠を Issue に記録します。
2. `OWNER-CONFIRMATION-REQUIRED` の各項目（IAM Deny と principal access boundary、service account や pool など個別の資源の IAM、それらを経由した成り済まし）を、オーナーが確かめて Issue に記録している。
3. DEV と PROD を独立に確かめている。片方の結果で、もう片方を確かめたことにしません。

自動の検査は project と上位（folder / organization）の IAM の付与だけを見ます。業務側の identity が IAM を付け直せる権限（Terraform の Apply SA の `secretmanager.secrets.setIamPolicy` や project IAM の編集）、読取用 WIF の pool / provider を変えられる権限、上位から継承した付与を、確かめないまま PASS とは扱いません。現在の権限では、DEV Core の Apply と `mypage-foundation-apply`（image build と共用）が該当し、`BLOCKED` になる見込みです。解消の方法（既存の権限を減らす、IAM Deny、非公開入力を別の project に置く）は別の判断で、まだ実施していません。

## 取得元の切替

1. 切替の PR: 対象の `source` を `secret-manager` にし、追加した版が `1` 以外なら `version` も合わせます。DEV の切替 PR では、PR Plan 自体が新しい経路で読むので、PR を開く前に準備を終えてください。PROD は `main` だけで動くので、`dev` 経由のリリースで `main` に入るまでは旧経路のままです。リリース前に準備を終えます。
2. 切替前の棚卸し: 対象の承認待ち・実行中・queued・削除承認待ちの run を確認し、進行中の Apply は完了と lock の解放を待ちます。Environment Secret は job の開始時に読まれるので、run の途中で消しません。
3. 確認: オーナーが通常の Plan を実行し、ログに `PRIVATE_INPUTS: PASS; target=<対象>; ...; source=secret-manager; versions=...` が出て、Plan が従来と同じ差分（または既知の差分）になることを確かめます。DEV は `dev` と任意の非 `main` ブランチからの手動 Plan、Core の別 source、オーナーの PR Plan も確かめます。Apply は実際に変更が必要な作業で別途扱います。
4. 旧 Secret の撤去: すべての run が新しい経路になってから、その組の Plan / Apply Environment から該当の名前だけを消します（例: `gh secret delete GCP_TERRAFORM_MANAGED_INPUTS_JSON --repo kani3camp/youtube-study-space --env terraform-dev-plan`）。repository・organization の同名の値、古いブランチ、復旧用スクリプトによる再投入がないことも確かめます。`bootstrap_production_normal_ops.py` は、`core-prod` が `secret-manager` のときに旧 Secret が残っていると停止します。
5. 4 組すべてが切り替わり旧 Secret を撤去したら、旧経路を撤去する PR を出します（下の「旧経路の削除条件」）。

## AI 用アカウントへの委任との関係

- 旧経路（`stage-legacy`）はオーナーの `terraform.yml` だけを受け付け、DEV 専用入口（`terraform-dev.yml`）は Secret Manager からしか読めません。
- DEV 専用入口の有効化（[ワークフロー設計 4.6](../../../docs/development/ci-cd-workflows.md)）は、DEV Core と DEV MyPage がともに `secret-manager` に切り替わり、両方の DEV の Plan / Apply Environment から旧 Secret を撤去した後に行います。旧 Secret が残る間は、Actions の許可・AWS / GCP の trust のどちらも委任先に開きません。
- 両 DEV で `--check --delegation owner-only` の PASS を確認します。審査済みの付与がある場合は、確認・変更・復旧の各コマンドに `--reviewed-service-agent-grant` を付けます。旧 Secret の撤去はオーナーが別途確認します。
- `--delegation delegated` は両 DEV の取得元と対象の API を確認し、既存 provider の condition 更新だけを許可します。初期構築や accessor の補修が必要な場合、危険な付与や未有効の固定版がある場合は委任を書き込みません。
- 有効化では、Terraform 用 provider と同じ時に、読取主体も `--delegation delegated` で委任の節を加えます（DEV だけ。本番は常にオーナーだけ）。停止では `--delegation owner-only` で外します。既定の `keep` は現在の状態を保ちます。撤回は `BLOCKED` / `PENDING` でも実行できるため、終了コード 3 / 2 の場合も両対象の出力で `delegation=owner-only` を確認します。読取異常などで停止した場合は撤回を完了扱いにしません。

  ```bash
  python3 infra/gcp/scripts/bootstrap_private_inputs.py --target core-dev --apply --delegation delegated
  python3 infra/gcp/scripts/bootstrap_private_inputs.py --target mypage-dev --apply --delegation delegated
  ```

## 鍵・設定の更新

1. 新しい版を追加する（準備の手順 1・2・4）。鍵は新しい乱数にし、漏えいの疑いがある鍵には戻しません。
2. `version` を更新する PR を出し、PROD はリリースで `main` に入れます。Core の照合鍵は `plan_integrity_key` の `version` だけを、managed inputs は `normal_inputs` の `version` だけを更新します。
3. 新しい run の Plan で `versions=` と Plan の結果を確かめます。手動 Plan を Apply に流用せず、Apply は新しい run で再 Plan されます。
4. 復旧の猶予期間の後、古い版を無効化します（`gcloud secrets versions disable <版> --secret=<名前> --project=<project>`）。

## 停止と復旧

- 取得の失敗（`PRIVATE_INPUTS: STOP; phase=...`）は、まず `bootstrap_private_inputs.py --check` で provider・accessor・版を確かめ、既知の正常な状態に戻します。`exchange` は provider の condition か claims、`access` は accessor か版の状態、`payload` は版の本文（空・破損・別の版）を疑います。
- 移行期間中に旧 Secret がまだ残っている組だけは、取得元を `github-environment` に戻す PR で明示的に旧経路へ戻せます（委任を止めてから）。旧 Secret を撤去した後は Secret Manager 側を直します。古いコードへの revert だけでは復旧しません。旧経路を緊急に再び使う場合は、委任の停止を確かめ、別の承認を得て、信頼できる原本と新しい鍵で設定し直します。
- DEV は修正を含む非 `main` ブランチからのオーナーの手動 Plan で、PROD は修正を `main` に入れてからのオーナーの Plan で確かめます。古い SHA の再実行、別ブランチからの本番、State の初期化、保護の解除で迂回しません。

## 残るリスク

- Terraform の Apply identity は資源の IAM を変えられます（DEV Core Apply の `secretmanager.secrets.setIamPolicy`、MyPage の `mypage-foundation-apply` のプロジェクト IAM 編集。後者は image build と共用）。レビュー済みの HCL や配備コードがこの権限で自分に読取権限を付ければ、本文を読めます。`--check` はこの権限を `BLOCKED` として報告し、確認済みとは扱いません（上の「切替の停止要件」）。分離を強めるには、既存の権限を減らすか、非公開入力を別の project に置くか、IAM Deny policy で対象 Secret の IAM 変更を禁じる必要があります（未実施・別の判断）。

## 旧経路の削除条件

4 対象すべてが `secret-manager` になり、旧 Environment Secret（`GCP_TERRAFORM_MANAGED_INPUTS_JSON`・`MYPAGE_PLAN_HMAC_KEY`・`MYPAGE_RUNTIME_SETTINGS_JSON`）を全 Environment から撤去したら、次を一つの PR で消します: `terraform_private_inputs.py` の `github-environment` と `legacy`・`stage-legacy`、両 reusable workflow の旧経路の step と旧 Secret の宣言、`terraform.yml` と `terraform-dev.yml` の旧 Secret の受け渡し、この節。
