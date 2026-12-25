# MyPage Backend のアプリケーション CI/CD

この文書は Cloud Run API サービス `mypage-api`（DEV: `test-youtube-study-space` / `asia-southeast2`、本番: `youtube-study-space` / `asia-northeast2`）のビルド・配備手順と責任境界を説明します。DEV と本番は同じワークフローとスクリプトを使い、`environment` 入力で対象を選びます（環境ごとの差分は「[本番の配備](#本番の配備)」の表を参照）。

- Maintenance Job（`mypage-maintenance-operator`）は別の配備単位です。詳細は「[Maintenance Operator の配備](#maintenance-operatorの配備)」を参照してください。
- 責任の分担として、Terraform はサービス・IAM・Secret 参照・リソース設定を管理し、CI/CD は作成後のコンテナイメージだけを更新します。イメージをビルドするたびに PR で digest を書き換えたり、Terraform Plan/Apply でアプリをリリースしたりしません。

> [!NOTE]
> 本書は実装されている方針と手順を説明するものであり、実際のクラウド上で新 CI が成功したことや、Production・OAuth 実 E2E・Privacy/GA4・一般公開の承認を示すものではありません。実クラウドの成功可否は Actions の実行記録で確認してください。

---

## 通常のアプリケーションリリース

PR や `push` を契機とした自動配備は行いません。以下は DEV（`environment=development`）の手順です。本番も同じ手順を `main` から `environment=production` で実行します。DEV だけは、AI 用マシンアカウント（`chee-su`）も起動できる [DEV 専用の入口](#dev-専用の入口)からも配備できます。

1. コード PR の統合: レビューと必須チェック（`CI Gate`）を通し、`dev` へ統合します（PR の `CI` にはクラウド資格情報を渡しません）。
2. デプロイワークフローの起動: オーナーが `dev` 上で `Deploy MyPage API`（[`deploy-mypage-api.yml`](../../../.github/workflows/deploy-mypage-api.yml)）を `mode=build-and-deploy` で実行します。
   - まず同じ Run 内で、資格情報を使わない System 側の事前検査（Go test・lint・vuln・Firestore Emulator・両イメージのビルド）を実行します（Ruleset は統合後のツリー全体を再検査しないため、配備対象コミットで実行します）。
   - 検査失敗や、想定外の actor・ref・event・caller・再実行はクラウド認証の前に停止します。
3. イメージのビルドと検証: `mypage-foundation-authenticated.yml` の `image-build`（`image_component=api`）が `system/Dockerfile.mypage-api`（API サーバー専用）から `linux/amd64` イメージをビルドします。
   - オフライン・nonroot 検査のあと、Git SHA を不変タグとして Artifact Registry へ push します。
   - Registry のメタデータと Docker の `RepoDigests` を照合した正確な digest（`@sha256:...`）だけを後続のジョブへ渡します（タグでの配備は行いません）。
4. Cloud Run イメージの差し替え: Deploy ジョブが専用 Backend reusable workflow へ digest と source SHA を渡し、環境専用の WIF と短命トークンで `tag → digest` を再確認します（認証に使う SA と project は入力ではなく `backend_release.py context` がソースの固定値から出力します）。
   - 現在の Cloud Run Service の identity・イメージ・設定・Hosting 版・統合 HEAD・Service の v1 `resourceVersion` を確認したうえで、Service のコンテナイメージだけを更新します（すでに同じ digest なら書き込みせず、Maintenance Job には触れません）。
5. 配備後の疎通・不変確認: 新リビジョンが Ready でトラフィック 100% になり、イメージ以外の設定・IAM・Secret 参照が変わっていないことを確認します。
   - Hosting 経由の匿名 API が `403 APP_CHECK_REQUIRED`、Cloud Run 直 URL が Host 境界の `400 INVALID_REQUEST` をともに `no-store` で返し、`/` と `/mypage` を配信できることを検査します。
   - 成否にかかわらず、復旧用のリリース記録（`release record`）を保存します。
6. 完了確認: 資格情報を持たない受領ジョブが `backend_release.py receipt` で記録の環境・source SHA・Registry・状態を再検査し、`mypage-backend-verified-record` を残します。**リリース中に Terraform は一切起動せず、State の refresh や Apply も行いません。** 対象 digest・リビジョン・source SHA・旧 digest・Hosting 版はその Run の記録を正とします。

```mermaid
flowchart TD
    A[コードPRを統合] --> H[ownerがDeploy MyPage APIを実行]
    H --> B[同じrunでSystemのcredentialless検査]
    B -->|成功| C[Build / offline検査 / Push]
    C --> D[Registry digestとタグを検証]
    D --> E[Serviceのimageのみ更新]
    E --> F[Ready / smoke / 設定不変]
    F --> G[Release record]
```

---

## DEV 専用の入口

DEV の API と画面は、オーナー用の入口のほかに、DEV 専用の入口からも配備できます。起動できるのは、オーナーと AI 用マシンアカウント `chee-su`（actor ID `370935761`）です。[有効にする手順](#dev-専用の入口を有効にする手順オーナー)が済むまでは、どちらのアカウントでも `startup_failure` で起動しません。

| 入口 | 行うこと | 使うワークフローと本人情報 |
| --- | --- | --- |
| [`deploy-mypage-api-dev.yml`](../../../.github/workflows/deploy-mypage-api-dev.yml)（`Deploy MyPage API (development)`） | `mode=build-and-deploy`（ビルドして配備）か `mode=deploy-existing`（既知のイメージへ戻す） | イメージの登録: [`mypage-image-authenticated.yml`](../../../.github/workflows/mypage-image-authenticated.yml)（Environment `mypage-dev-image`、SA `mypage-image-push`）。配備: `mypage-backend-authenticated.yml`（`mypage-dev-backend`、`mypage-backend-deploy`） |
| [`deploy-mypage-frontend-dev.yml`](../../../.github/workflows/deploy-mypage-frontend-dev.yml)（`Deploy MyPage Frontend (development)`） | DEV の画面を公開する（入力なし） | `mypage-hosting-authenticated.yml`（`mypage-dev-hosting`、`mypage-hosting-deploy`） |

- 配備の中身は「[通常のアプリケーションリリース](#通常のアプリケーションリリース)」の 4 以降、画面は [Hosting を CI で配備する](README.md#hosting-を-ci-で配備する)と同じです。`dev` の先頭からだけ起動でき（`deploy-existing` では、祖先のコミットの既知のイメージを `image_digest` と `image_source_sha` で指定します）、再実行はできません（新しく起動します）。API と画面の両方を配備するときは API を先にします。
- イメージは、資格情報を持たないジョブでビルドと検査を行い、SHA-256 で封をして、登録だけを行う別のジョブへ渡します。オーナー用の入口が使う Terraform の Apply 用の本人情報（`mypage-foundation-apply`、Environment `mypage-dev-apply`）は使いません。
- 初回構築用の `build-only` は、オーナー用の入口だけにあります。
- 本番の配備と、メンテナンスの切り替え・Maintenance Operator・Terraform の専用ワークフローは対象外で、`chee-su` からは起動できません。これはワークフローの起動の話で、配備した API のコードが触れられるデータの範囲は「[配備したコードが届く範囲](#配備したコードが届く範囲)」のとおりです。

### 許可の境界

- 入口・ref（`dev`）・初回の実行・actor の数値 ID と login の組を、入口の `select`、資格情報の取得前の `context`、GCP の WIF の条件の 3 か所で検査します。許可リストの正本は [`foundation_contract.py`](../../../infra/mypage-platform/scripts/foundation_contract.py) の `DEV_DISPATCHERS` です。
- DEV 専用の入口は、専用の WIF pool（`mypage-dev-backend`・`mypage-dev-hosting`・`mypage-dev-image`。provider はそれぞれ `github-actions-dev` の 1 つだけ）で認証します。オーナー用の pool とその条件は変わらず、オーナー以外を受け付けません。`google.subject` は pool の中でだけ区別されるため、pool を共用したり、provider を足したりしません。配備用の SA はオーナー用の入口と同じで、専用の pool の個別の利用者だけを足すため、権限の範囲は「[専用 Backend identity の境界](#専用-backend-identity-の境界)」と [Hosting を CI で配備する](README.md#hosting-を-ci-で配備する)の記述のとおりです。
- `mypage-image-push` の権限は、DEV の Artifact Registry の `mypage` リポジトリへの `roles/artifactregistry.writer` だけです。イメージとタグの削除はできず、タグは不変です。権限はリポジトリ単位なので、IAM の上では Operator のイメージの置き場所にも新しいタグを登録できます。API のイメージだけに限っているのは、レビュー済みのワークフローとスクリプトです（登録だけでは Job は変わりません）。
- 資格情報を持つジョブが実行するのは、`.github/CODEOWNERS` がオーナーに割り当てたファイルだけです。イメージの登録と画面の公開では、それ以外のファイルを checkout しません。
- `mypage-dev-image`・`mypage-dev-backend`・`mypage-dev-hosting` の Environment には Secret を置きません。ほかの DEV Environment の Secret との関係は [aws-cdk/README](../../../aws-cdk/README.md#有効にする手順オーナーdev-へのマージ後)の「ほかの DEV Environment の Secret に届く経路」と同じで、同じ Secret へ届く入口が 2 つ増えますが、届く Secret の範囲は変わりません。

### 配備したコードが届く範囲

`system/` と `mypage/` の通常のコードは、オーナーの Approve なしに `dev` へ入ることがあり、この入口から DEV へ配備できます。この入口を有効にすることは、次の範囲を `chee-su` に任せることを意味します。

配備した API は DEV の実行用 SA `mypage-api` で動きます。[`modules/runtime/main.tf`](../../../infra/mypage-platform/modules/runtime/main.tf) がこの SA に付けている権限は、次の 5 つです。

| 権限 | API のコードからできること |
| --- | --- |
| DEV プロジェクト全体の `roles/datastore.user` | DEV の Firestore のすべての文書の読み書きと削除。利用者のデータのほか、`config/mypage`（メンテナンスの状態。専用ワークフローを通さずに切り替えられる）、`config/constants` と `config/credentials`（DEV の Bot の設定と、Discord・YouTube の資格情報）、`_monitor-readers`（モニターの閲覧者）を含む。Firestore の IAM はコレクション単位に絞れない |
| `mypage-api` 自身への `roles/iam.serviceAccountTokenCreator` | 自分自身の署名とトークンの発行。DEV の Firebase Auth で、任意の利用者としてログインできる Custom Token を作れる |
| Secret `mypage-oauth-client-id`・`mypage-oauth-client-secret`・`mypage-youtube-api-key` の `roles/secretmanager.secretAccessor`（3 つ） | DEV の OAuth クライアントの ID とシークレット、YouTube API キーを読む |

画面のコードは DEV のサイトで動き、そのサイトを開いた利用者のブラウザで、その人のログイン状態を使えます。

本番に届くかどうかは、次のように分かれます。

- リポジトリの定義で確かめられること: DEV の Cloud Run は DEV の SA で動き、接続先のプロジェクトも DEV です。上の 5 つの権限はすべて DEV のプロジェクト・Secret・SA に付き、本番の Terraform は DEV の SA にもプロジェクトにも権限を付けていません。また Firebase Auth は、署名した SA が同じプロジェクトのものかを検証します（[Firebase の説明](https://firebase.google.com/docs/auth/admin/create-custom-tokens)）。
- 定義だけでは決まらないこと: Terraform の外で付けた権限と、DEV に置いた資格情報の値が使える相手です。`config/credentials` の Discord・YouTube の資格情報や YouTube API キーが、本番と共通のアカウント・チャンネル・サーバーを操作できるものなら、そこにも届きます。有効にする前に、DEV 専用の値であることを確かめます。

### DEV 専用の入口を有効にする手順（オーナー）

入口のコードが `dev` に入ってから、次の順に行います。オーナー用の入口は、どの段階でも従来どおり動きます。始める前に次の 3 つを確かめ、満たさなければ行いません。

- 「[配備したコードが届く範囲](#配備したコードが届く範囲)」を `chee-su` に任せてよい。
- Environment `mypage-dev-backend` と `mypage-dev-hosting` に Secret が 1 つもない。
- `dev` のルールセットが、[aws-cdk/README の前提](../../../aws-cdk/README.md#有効にする手順オーナーdev-へのマージ後)（コードオーナーの承認が必須で、AI 用アカウントは bypass できない）を満たす。

1. GCP: `test-youtube-study-space` のオーナー権限で、`dev` のリポジトリの直下から実行します（Cloud Shell でも可）。引数なしでは予定の表示だけを行います。配備用の SA にオーナー用の入口以外の利用者や pool 全体への許可がある、pool に余分な provider や条件の違う provider があるなど、想定と違う現状を見つけたら、書き込む前に止まって内容を表示します。途中で止まったときは同じコマンドをもう一度実行します。予定が SA `mypage-image-push` とその Registry の権限、`mypage-dev-*` の 3 つの pool と provider、actor `54093651` と `370935761` の利用の許可だけなら、`--apply` を付けて反映します。

   ```bash
   python3 infra/mypage-platform/scripts/dev_dispatch_identity.py
   python3 infra/mypage-platform/scripts/dev_dispatch_identity.py --apply
   ```

2. GitHub の Environment: `mypage-dev-image` を作り、配備できるブランチを `dev` だけにします。Secret と Variable は置きません。
3. GitHub の Actions の実行保護（[workflow 設計 3.6](../../development/ci-cd-workflows.md#36-actions-の実行保護オーナー設定)）を、次の順で変えます。新しい保護を先に作るのは、対象が保護されない時間を作らないためです。既存のポリシーは、対象と除外のほかを変えません。
   1. 入口 2 つを対象に、オーナーと `chee-su` の `workflow_dispatch` を許すポリシーを新しく作ります。「Restrict manual MyPage operations」はオーナーだけのまま変えません。
   2. `mypage-image-authenticated.yml`・`mypage-backend-authenticated.yml`・`mypage-hosting-authenticated.yml` を対象に、オーナーと `chee-su` の `workflow_call` を許すポリシーを新しく作ります。
   3. 「Protect authenticated reusable workflows」の対象から、2 の 3 つを外します（ワイルドカードで指定しているときは、除外に足します。ほかの reusable も対象なので、ここに `chee-su` は足しません）。
   4. 最後に、入口 2 つと `mypage-image-authenticated.yml` を「Block unregistered workflows」の除外リストに加え、登録漏れの検査（3.6 節のコマンド）を通します。
4. 確かめる。
   1. `chee-su` で `deploy-mypage-api-dev.yml`（`mode=build-and-deploy`）を `dev` から起動し、成功したら `deploy-mypage-frontend-dev.yml` を起動して、どちらも配備後の確認まで成功すること。
   2. オーナー用の `deploy-mypage-api.yml` を `mode=deploy-existing` で起動し、1 の Run の `image_digest` と `image_source_sha` を渡して成功すること（同じコミットの `build-and-deploy` は、タグが不変のため `image-tag-already-exists` で失敗します。同じ digest なので Service は書き換わりません）。続けて `deploy-mypage-frontend.yml` も成功すること。
   3. `chee-su` からのオーナー用の入口と、`dev` 以外の枝からの DEV 専用の入口が、どちらも認証の前に止まること。

### DEV 専用の入口を止める手順（オーナー）

**ふだんの取り消し**（新しい配備をできないようにするだけ）

1. `python3 infra/mypage-platform/scripts/dev_dispatch_identity.py --revoke --apply` で、DEV 専用の pool からの許可をすべて外します。DEV 専用の入口は、オーナーも含めて GCP の認証で止まり、登録も配備もできなくなります（起動と、資格情報を使わないビルドまでは動きます）。オーナー用の入口は従来どおり使えます。想定外の許可や、オーナー用の pool に想定外の provider が残っていれば、内容を表示して失敗します（DEV 専用の入口の許可は先に外します）。再開は `--apply` だけで済みます。
2. 起動もできないようにするときは、続けて有効にする手順の 3 を逆の順（除外リストから外す → 共有ポリシーの対象へ戻す → 新しい 2 つのポリシーを消す）に戻します。

取り消しが行き渡るまで通常 2 分ほど、長いと 7 分以上かかります（[IAM の説明](https://docs.cloud.google.com/iam/docs/access-change-propagation)）。発行済みのトークンは、発行から最長 15 分有効です。入口を廃止するときは、ワークフローを `dev` から消して 3.6 節の検査を通し、Environment `mypage-dev-image` と、GCP の SA `mypage-image-push`・3 つの pool を消します。

**配備済みのコードを信頼できないとき**（取り消しだけでは、配備済みのコードは動き続けます）

1. 上の取り消しを先に行います。
2. オーナー用の入口 `Deploy MyPage API` の `mode=deploy-existing` で、[戻せる版の条件](#戻せる版の条件)を満たす、既知の正常な digest へ戻します（[手動配備・ロールバック](#手動配備ロールバック)）。画面は、正常なコミットを `dev` に入れて `Deploy MyPage Frontend` で配備し直します。
3. 「[配備したコードが届く範囲](#配備したコードが届く範囲)」にある DEV の Secret と、`config/credentials` の資格情報の入れ替えを検討します。DEV の Firestore は `config/mypage`・`config/constants`・`_monitor-readers` から順に、書き換えられていないかを確かめます。

---

## 本番の配備

本番も DEV と同じ `Deploy MyPage API` / `Deploy Maintenance Operator` を使い、`main` から `environment=production` で実行します。DEV のワークフローの project 名を置き換えた別ファイルは作らず、環境ごとの値は [`foundation_contract.py`](../../../infra/mypage-platform/scripts/foundation_contract.py) の `TARGETS` / `RELEASES` に集約しています。

| 項目 | DEV | 本番 |
| --- | --- | --- |
| 実行できる ref | `dev` | `main` |
| GCP project / region | `test-youtube-study-space` / `asia-southeast2` | `youtube-study-space` / `asia-northeast2` |
| image build の Environment | `mypage-dev-apply`（DEV 専用の入口は `mypage-dev-image`） | `mypage-prod-apply` |
| Backend / Operator の Environment | `mypage-dev-backend` / `mypage-dev-operator` | `mypage-prod-backend` / `mypage-prod-operator`（`main` 限定・承認者なし・管理者バイパス無効） |
| 配備者 SA・WIF pool の作成 | オーナーのスクリプト（[backend_identity.py](../../../infra/mypage-platform/scripts/backend_identity.py)・[operator_identity.py](../../../infra/mypage-platform/scripts/operator_identity.py)、DEV 専用の入口は [dev_dispatch_identity.py](../../../infra/mypage-platform/scripts/dev_dispatch_identity.py)） | MyPage Terraform（[modules/runtime](../../../infra/mypage-platform/modules/runtime/main.tf)） |
| Hosting サイト ID | ソースの固定値（`test--study-space`） | ソースの固定値（既定サイト `study-space`） |
| Cloud Run ホスト名 | ソースの固定値 | Environment 変数 `MYPAGE_HOSTING_BACKEND_HOST`（形式を検査し、Service の `uri` と照合） |
| 最大インスタンス数 | 1 | 3 |
| concurrency group | `mypage-dev-cloud-run` | `mypage-prod-cloud-run` |

- 入口の検査: 最初の `select` ジョブ、配備スクリプトの `context`（資格情報の取得前）、環境別 WIF 条件の 3 か所で「環境と ref の組」を要求します。本番の WIF 条件は `main`・各配備単位の caller と reusable・Environment・`workflow_dispatch`・`run_attempt == 1`・オーナーに固定されます（PR Plan は受け付けません）。
- 承認: 本番の image build は承認者必須の `mypage-prod-apply` で動くため、`build-and-deploy` と `build-only` では承認が 1 回入ります。配備用の `mypage-prod-backend` / `mypage-prod-operator` には承認者を置かないため、`deploy-existing`（ロールバックを含む）は承認なしで進みます。
- Service 作成前の image: Terraform の 2 回目の Apply に使う API の bootstrap image は、`Deploy MyPage API` を `mode=build-only` で実行して push します（配備ジョブは起動しません）。記録した digest と source SHA を `MYPAGE_RUNTIME_SETTINGS_JSON` に設定します。不変タグは SHA ごとに 1 回しか作れないため、同じ SHA で後から配備するときは `mode=deploy-existing` にその digest と source SHA を指定します。
- Hosting 転送ホスト: 本番の `*.a.run.app` ホスト名は Service の作成後に決まります。オーナーが Service に `MYPAGE_HOSTING_BACKEND_HOST` だけを追加し、同じ値を runtime settings の `hosting_backend_host` と配備用 Environment の変数 `MYPAGE_HOSTING_BACKEND_HOST` に設定します（Plan はこの 1 変数の追加だけを refresh として受け入れます。手順は [MyPage 基盤の本番初回構築](../../../infra/mypage-platform/README.md#本番の初回構築main-から)）。
- Hosting との順序: Backend の配備後確認は Hosting 経由の配信を前提とするため、一度も公開していないサイトでは書き込み前に `backend-hosting-unpublished` で停止します。本番の初回は Terraform が bootstrap image で作成した Service に対して Frontend を先に公開し、その後に Backend を配備します。2 回目以降は Backend → Frontend の順です。
- CI の失敗と配備状態: 書き込みの後に失敗した Run でも配備済みの場合があります。成否にかかわらず保存される `mypage-backend-release-record` の `publishStatus`（`unknown` / `accepted` / `confirmed`）と旧 digest・旧リビジョン、`mypage-operator-release-record` の Job ごとの `status`（`pending` / `accepted` / `confirmed` / `unchanged`）と旧 digest・旧 generation を確認し、Cloud Run の実状態を読み戻してから判断します。同じ Run の再実行は `run_attempt == 1` の制約で拒否されるため、確認後に新しい Run を起動します。
- ロールバック: DEV と同じく、既知の良好な digest と source SHA を指定する `mode=deploy-existing` の新しい配備として行います（source SHA は `main` HEAD の祖先で、[戻せる版の条件](#戻せる版の条件)を満たすことを要求します）。

### 本番 Backend identity の境界

本番の `mypage-backend-deploy` / `mypage-operator-deploy` / `mypage-hosting-deploy` SA、各 WIF pool（`mypage-backend` / `mypage-operator` / `mypage-hosting`、provider は `github-actions`）、Environment ごとの `roles/iam.workloadIdentityUser`、プロジェクト・Registry・SA 単位の権限は MyPage Terraform が runtime settings の宣言と同時に作成します（Plan 契約が名前・条件式・メンバーを完全一致で検査します）。

- Cloud Run Service `mypage-api` 上の配備者バインディング（Backend SA へのカスタムロール `mypageBackendRelease`、Hosting SA への `roles/run.viewer`）は Terraform で宣言せず、オーナーが付与します。CI に Service の IAM 変更権限を渡さないためで、公開 Invoker と同じ境界です。権限付与が無いときは、各配備スクリプトが書き込み前の Service 読み取り段階で停止します。
- Operator 用の Job IAM（`mypageMaintenanceImageRelease` と maintenance Job 実行 SA への `actAs`）は DEV と同じ Terraform 資源を本番でも宣言します。

---

## Terraform との責任境界

- 初回作成時と作成後の分担
  - Cloud Run Service の既存 bootstrap イメージは Terraform 入力として残りますが、通常リリースでは更新しません。
  - 3 つの Cloud Run Job（maintenance・メタデータ削除・メタデータ監視）は、作成時だけ runtime settings の API イメージ（`runtime_settings.image_digest`）を使います。API イメージには Operator のバイナリが無いため、`Deploy Maintenance Operator` で 3 つの Job を Operator イメージへそろえるまで実行できません（[Maintenance Operator の配備](#maintenance-operatorの配備)）。
  - 作成後は Service・3 つの Job ともにコンテナのイメージだけを `lifecycle.ignore_changes` で CI/CD へ委譲します（`ignore_changes` をテンプレート全体には広げません）。CPU・メモリ・concurrency・環境変数・Secret バージョン・SA・ingress・traffic・IAM などは引き続き Terraform 管理です。
- 旧設定キーの扱い: 旧 Environment secret に残る `maintenance_operator_enabled` / `maintenance_operator_image_digest` / `maintenance_operator_image_source_sha` / `history_coverage_json` / `privacy_version` / `terms_version` は読み込み時に除外し、その他の未知キーは拒否します。
- 次回インフラ Plan 時の互換性: 前回の State と現在の Cloud Run の間に、イメージだけを更新した正当なリビジョンが複数あっても、他の設定が不変なら通常の State refresh として受け入れます。一方で Registry 以外のイメージ、env・Secret・権限・scale・traffic 変更や予期しない update/replace/delete は引き続き停止します。
- 権限の相互分離: リリース用 actor に Terraform State / AWS backend の権限を付けず、Terraform の Plan/Apply actor にもアプリのイメージ更新権限を追加しません。
- 競合の抑止: 各環境の通常インフラ操作と Backend / Operator リリースは同じ concurrency group（`mypage-<dev|prod>-cloud-run`）で競合を防ぎます。Hosting リリースとの競合は各実行での Hosting 版・HEAD 照合と運用上の停止調整で対処します（クラウド間の完全な原子性は保証しません）。
- 旧設定ファイルの廃止: 2026-10 の旧方式のリリース設定ファイルは履歴として Git 履歴に残すのみで、現在の CI/CD や Terraform の入力としては使いません。

---

## 初回有効化条件

ソースレビューと静的 CI の成功だけでは、新しい配備経路の実接続や本番公開の完了とみなしません。初回有効化前に以下を確認・実施してください。

- foundation GCP WIF の更新: DEV の `mypage-foundation` pool / `github-actions` provider の condition を `python3 infra/mypage-platform/scripts/foundation_contract.py provider-condition` の出力で置き換えます（`workflow_ref` と完全一致の `sub` を組で更新し、`workflow_dispatch` のみ許可・旧 `ci.yml` の `push` を除外。image-build では AWS State Role を使いません）。
- Backend 専用 WIF の更新: DEV の `mypage-dev-backend` 用 WIF の condition を [backend_identity.py](../../../infra/mypage-platform/scripts/backend_identity.py) の `--update-condition` で置き換えます（`workflow_dispatch` のみ、caller `deploy-mypage-api.yml`、reusable `mypage-backend-authenticated.yml`、同一 workflow SHA、Environment `mypage-dev-backend` を要求し、`push` は不可）。Cloud Run `mypage-api` への限定 IAM は維持し、Production の IAM・WIF・Environment は変更しません。
- 資格情報の露出防止: 配備用資格情報は、WIF の条件で実行 ref（DEV は `dev`、本番は `main`）と入口に固定し、PR ワークフローに露出しません。本番の GitHub Environment は `main` に限定します。
- 実測での有効化判断: 最初の `Deploy MyPage API` で「ビルド → digest 検証 → Cloud Run 更新 → 匿名 smoke → 配備記録」を実測してから運用を有効と判断します（condition 未更新なら認証で失敗するのが正しい挙動であり、再実行で迂回しません）。

---

## 手動配備・ロールバック

`Deploy MyPage API` を `mode=deploy-existing` で実行し、`image_digest` と `image_source_sha` を指定して既知のイメージを再配備できます（このモードではビルドを行いません。DEV・本番とも同じです）。

- 指定した不変タグと digest の完全一致、および `image_source_sha` が実行 ref（DEV は `dev`、本番は `main`）の HEAD の祖先であることを確認します。
- HEAD と違う版を選ぶときは、[戻せる版の条件](#戻せる版の条件)も確認します。
- ロールバックは既知の良好な digest / source SHA を指定する新しい配備として行います。事前にリビジョン・旧 digest・Hosting 互換性・Auth と同意バージョン・秘密参照・設定を確認してください。
- Service の更新は `resourceVersion` 付きの PUT を 1 回だけ実行し、自動再試行や自動ロールバックは行いません。応答が消失した場合は `publishStatus=unknown` として記録し、実 Cloud Run の状態を読み戻して復旧します。旧 digest / リビジョンの配備記録は 14 日間保持し、ユーザーデータや Secret は巻き戻しません。

### 戻せる版の条件

API を戻せるのは、今の記録の形とログインの確かめ方に対応した版だけです。対応していない古い版は、digest と祖先の条件を満たしていても戻せません。`backend_release.py` が `image_source_sha` のソースを読み、書き込みの前に確かめます。同じ変更が `dev` と `main` に別のコミットとして入ることがあるため、特定のコミットを含むかどうかではなく、ソースの中身で判定します（見る場所は [`ROLLBACK_FLOOR`](../../../infra/mypage-platform/scripts/backend_release.py) が正本です）。

確かめられないときも止まります。Run に出る名前と、することは次のとおりです。

| 止まったときの名前 | 意味 | すること |
| --- | --- | --- |
| `backend-rollback-login-format` / `backend-rollback-support-format` | 選んだ版が、今のログインの確かめ方 / 依頼の記録の形に対応していない | より新しい、条件を満たす版を選ぶ。最近の版で起きたときは、コードの名前が変わって目印とずれていないかを確かめ、`ROLLBACK_FLOOR` を直す |
| `backend-rollback-not-ancestor` | 選んだ版が、実行 ref の履歴にない | 実行 ref から配備した版の `image_source_sha` を選ぶ |
| `backend-rollback-source-missing` | 選んだ版のコミットが、取り出した履歴にない | 配備記録の `image_source_sha` と照らし合わせる |
| `backend-rollback-history` / `backend-rollback-git` | 履歴が途中で切れているか、読めない | ワークフローの checkout（`fetch-depth: 0`）を確かめる |

**条件を満たす版がないときは、戻しません。** 検査を外したり、Cloud Run のコンソールから古い版を直接配備したりせず、利用者への提供を止めたまま、直した版を実行 ref に入れて `mode=build-and-deploy` で配備します。通常利用を止める方法は[メンテナンスモード](../maintenance-mode.md)です（依頼・サポート用の経路は止まりません）。

この条件は同意版の一致を確かめません。画面と API の同意版をそろえる順番は[同意版を変える配備](README.md#同意版を変える配備)に従います。

### 新しい版が起動せず、次の配備も始められないとき

> [!WARNING]
> この手順は、実際の Cloud Run でまだ確かめていません。先に DEV で、起動しない版の配備から復旧までを練習し、結果に合わせてこの手順を直します。**練習が済むまで、本番では使いません。**

配備スクリプトは、Service の最新リビジョンが正常に起動し、トラフィックがその最新リビジョンへ 100% 向いているときだけ書き込みます。新しいリビジョンが起動に失敗したままだと、この条件を満たさず、直した版の配備も前の版への配備も `metrics-live-ready` で止まる見込みです（`Deploy MyPage Frontend` は `backend-ready`）。トラフィックを特定のリビジョンに固定した場合も、`metrics-live-traffic` などで止まります。

抜けるには、オーナーが Cloud Run のコンソールで、正常に起動するイメージの新しいリビジョンを 1 つ作り、配備スクリプトが受け付ける状態へ戻します。

1. ほかの配備と Terraform の Apply が動いていないことを確かめます。以後、終わるまで始めません。
2. 失敗した Run の `mypage-backend-release-record` で `previousImageDigest` と `previousRevision` を確かめます。記録だけで判断せず、コンソールで `mypage-api` の最新リビジョンの状態、トラフィックの向き先、起動に失敗した理由を読みます。
3. 使うイメージを決めます。`previousImageDigest` の digest を候補にし、それを配備したときの記録の `imageSourceSHA` が[戻せる版の条件](#戻せる版の条件)を満たすことを、ソースで確かめます。コンソールからの操作では、この検査は動きません。記録の保存期間（14 日）を過ぎて見つからないときは、Artifact Registry の `mypage` リポジトリにある `mypage-api` の一覧で、その digest の行に付いている不変タグ（40 桁の source SHA）を読み、実行 ref の履歴にあることと、戻せる版の条件を満たすことを、ソースで確かめます。条件を満たさないときと、どちらでも確かめられないときは、この手順を使わず、止めたまま対応を決めます。
4. コンソールで `mypage-api` の新しいリビジョンの編集を開き、コンテナイメージだけを、3 で決めた `...@sha256:<digest>` に変えます。
   - タグではなく digest で指定します。
   - 環境変数とその順序、Secret の参照と版、サービスアカウント、CPU・メモリ、スケーリングは変えません。起動に失敗した原因がこれらの設定にあるときは、この手順では直りません。止めたまま、[Terraform との責任境界](#terraform-との責任境界)に沿って直します。
   - リビジョン名は自分で付けません（名前が固定されると、次の配備が `backend-fixed-revision` で止まります）。
5. トラフィックは、特定のリビジョンではなく「最新の正常なリビジョン」へ 100% 向けます。分割とリビジョンタグは残しません。
6. 新しいリビジョンが正常に起動し、トラフィックが 100% 向いたことと、イメージ以外の設定が編集前と同じことを読み戻します。違いがあれば、配備を再開しません。
7. 同じ `image_digest` と `image_source_sha` を指定して `Deploy MyPage API` を `mode=deploy-existing` で新しく起動します。Service を書き換えずに検査だけが通り、`publishStatus` が `unchanged` になることを確かめます。書き換えの直前だけに行う検査（固定されたリビジョン名など）は、ここでは動きません。
8. 原因を直した版を、通常の `mode=build-and-deploy` で配備します。

DEV の練習は、8 で**違う digest への更新が成功する**ところまで行って合格とします。失敗した直後の最新リビジョンの状態とトラフィックの向き先、実際に止まった名前、コンソールの操作で変わった設定やメタデータ（`client` や annotation など）の有無、7 の結果、その後の Terraform Plan に差分が出るかを記録します。途中で想定と違う状態になったら、別の操作を重ねずに止めます。

---

## 専用 Backend identity の境界

DEV は [backend_identity.py](../../../infra/mypage-platform/scripts/backend_identity.py) で管理する `mypage-backend-deploy` SA / WIF を使用します（スクリプトは DEV 以外を対象にすると停止します）。DEV 専用の入口からは、同じ SA を[専用の pool](#許可の境界) で使います。本番の同じ構成は「[本番 Backend identity の境界](#本番-backend-identity-の境界)」を参照してください。権限の構成は両環境で同じです。

- 付与する最小権限
  - `mypage-api` Service の `run.services.get` / `run.services.update`
  - API ランタイム SA へのリソース単位の `roles/iam.serviceAccountUser`（`actAs`）
  - DEV Artifact Registry の reader、Hosting viewer、quota 用最小権限
- 権限の補足: `run.services.update` と `actAs` の組み合わせは IAM の仕様上イメージ以外のフィールドも更新し得るため、イメージ固定・コミット/digest 照合・v1 `resourceVersion`・前後全設定比較・CI 保護・手動運用を組み合わせて安全性を担保しています。Secret 本文・IAM setter・Cloud Run 作成/削除・Production 権限は付与しません。

---

## Maintenance Operatorの配備

Operator イメージを使う 3 つの Cloud Run Job（maintenance の `mypage-maintenance-operator`、メタデータ削除の `mypage-metadata-cleanup`、メタデータ監視の `mypage-metadata-health`）のイメージは、API Service とは独立した配備単位として `Deploy Maintenance Operator`（[`deploy-mypage-maintenance.yml`](../../../.github/workflows/deploy-mypage-maintenance.yml)）だけで更新します（API リリースと同じ digest へは同期しません。3 つの Job は常に同じ Operator digest にそろえます）。

> [!IMPORTANT]
> `core/mypage` の `MaintenanceControl` や Firestore スキーマを変更する PR では、前後互換を保つか、API と Operator の両方の配備が必要であることを PR 説明に明記してください。

### 配備手順

1. `dev` 上で `environment=development`・`mode=build-and-deploy` を実行します（本番は `main` 上で `environment=production`）。資格情報取得の前に System の事前検査（`ci-system.yml`）を通し、`system/Dockerfile.mypage-maintenance-operator`（operator とメタデータ削除コマンドのバイナリのみ）をビルドします。オフライン・nonroot 検査後、`mypage/mypage-maintenance-operator:<source SHA>` として push し、Registry と `RepoDigests` を照合した digest を次ジョブへ渡します。
2. [operator_release.py](../../../infra/mypage-platform/scripts/operator_release.py) が、固定 actor・対象環境の ref・caller・初回実行・SHA 一致を認証前に検査したうえで、Environment `mypage-<dev|prod>-operator` と `mypage-operator-deploy` SA/WIF で短命トークンを取得します。
   - `tag → digest` を再確認し、3 つの Job すべての identity・設定（実行 SA・timeout・command・引数・環境変数）・現イメージを読み取ります。1 つでも存在しない（`operator-job-missing`）か設定が契約と違う場合は、どの Job にも書き込まずに停止します。
   - イメージが配備対象と異なる Job だけを、上の順に 1 つずつ、コンテナイメージだけの etag 付き PATCH で更新します。既に配備対象のイメージを使う Job は書き込まずに `unchanged` と記録するため、途中で止まった Run の後に新しい Run を起動すれば残りの Job だけが更新されます。
   - 各 Job について generation の更新（前進）と、イメージ以外の設定が不変であることを読み戻して確認し、初めて成功とします（`labels` / `annotations` は GET から保持し、`executionCount` などの出力専用状態は競合判定に使いません）。事前検査・Job の書き込み・最終の読み戻しは、合わせて 480 秒の共通の期限に収めます（ジョブの上限 10 分とトークンの有効期間 600 秒から、checkout・認証と、失敗時も記録を残すアップロードの時間を除くため）。期限の最後の 140 秒は最終の読み戻し（3 つの Job の再読とブランチ HEAD の再確認）に残し、書き込みとその確認はその手前で終えます。各 PATCH の前に書き込みに使える残りが 60 秒未満なら、書き込まずに `operator-deploy-budget` で停止します。各リクエストの待ち時間も期限までの残りに収めます。
3. **Job の実行は行いません**（maintenance の実行はメンテナンス状態を、メタデータ削除の実行は Firestore を変更するため）。API Service・Hosting・Terraform・State・IAM・Cloud Scheduler にも触れません。
4. 成否にかかわらず `mypage-operator-release-record`（schema 2、Job ごとの旧イメージ・旧 generation・状態を含む）を 14 日間保存し、資格情報を持たない受領ジョブが `operator_release.py receipt` で 3 つの Job がすべて `confirmed` か `unchanged` であることを再検査して `mypage-operator-verified-record` を残します（自動再試行・自動ロールバックなし）。

- ロールバック: `mode=deploy-existing` で既知の良好な `mypage-maintenance-operator@sha256:...` とその `image_source_sha` を指定し、タグ/digest 一致と祖先コミット確認のうえ 3 つの Job だけを更新します。`image_source_sha` のソースに `system/cmd/mypage-metadata-cleanup` が無い場合や、operator の Dockerfile が `/app/mypage-metadata-cleanup` をビルド・同梱しない場合は、メタデータ削除・監視の Job が起動できないイメージなので、どの Job にも書き込む前に `operator-image-without-metadata-cleanup` で停止します（コマンド追加前の digest へは戻せません）。
- 現在値における旧パッケージの許容: Terraform は 3 つの Job を runtime settings の API イメージ（`runtime_settings.image_digest`）で初回作成するため、最初の Operator 配備までの現在値として `mypage/mypage-api` パッケージも受け入れます（配備先は専用パッケージのみ。API イメージには Operator とメタデータ削除のバイナリが無いため、Operator 配備まで Job は実行できません）。

### DEV の初回有効化（リポジトリ外のオーナー作業）

本番の初回有効化は [MyPage 基盤の本番初回構築](../../../infra/mypage-platform/README.md#本番の初回構築main-から) に含みます。

- [operator_identity.py](../../../infra/mypage-platform/scripts/operator_identity.py) に `--apply` を付けて実行し、DEV 専用の `mypage-operator-deploy` SA、`mypage-operator` WIF pool/provider、Environment `mypage-dev-operator`、変数 `MYPAGE_OPERATOR_WIF_PROVIDER` を作成します（既定はプレビュー）。
- MyPage Terraform の Apply で、3 つの Job それぞれへの `run.jobs.get` / `run.jobs.update` カスタムロール（`mypageMaintenanceImageRelease`）と、maintenance Job・メタデータ削除 Job のランタイム SA への `actAs` を `mypage-operator-deploy` へ付与します。
- イメージビルドは既存の `mypage-dev-apply`（`mypage-foundation` WIF）を使うため、provider の condition を `foundation_contract.py provider-condition` の出力（`deploy-mypage-maintenance.yml` の caller と `sub` を含む）で置き換えます。
