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


## Bot の環境変数

`cmd/youtube-bot` は、`.env`（`utils.LoadEnv`）または実行環境の環境変数から次を読みます。

| 環境変数 | 内容 |
| --- | --- |
| `CREDENTIAL_FILE_LOCATION` | Google 認証情報ファイルの場所 |
| `CHAT_HINT_JUDGE_MODE` | 案内が必要な発言の判定。未設定・`off` は何もしない（既定）。`count` は返信せず件数だけ数える |
| `OPENAI_API_KEY` | `CHAT_HINT_JUDGE_MODE=count` のときだけ読む OpenAI の API キー |
| `MYPAGE_PUBLIC_ENTRY_URL` | マイページの入口 URL。未設定ならコマンドは無効（既定）。詳しくは「マイページの入口 URL コマンド」 |

`count` は発言の本文を OpenAI へ送るため、有効にする条件・送る情報・残す情報・運用の注意（`GODEBUG=http2debug` を付けて起動しない、など）を [`../docs/privacy/chat-hint-judge-count-mode.md`](../docs/privacy/chat-hint-judge-count-mode.md) で確認してから使います。この試験モードは、返信モードへ移るか見送るかを決めた時点で更新または削除します。

## マイページの入口 URL コマンド

環境変数 `MYPAGE_PUBLIC_ENTRY_URL` を設定した `cmd/youtube-bot` だけが、マイページの入口 URL を返すコマンド（`!app`、別名 `!mypage` / `!page` / `!my page`）を有効にする。

- **未設定・空白だけ・不正な値では、コマンド自体が無効**で、これらの発言には今までどおり何も返さない（`!my page` は項目なしの `!my` と同じ案内になる）。マイページは告知前のため、利用者にコマンドの存在を見せない。不正な値のときは、値を出さずに理由だけを起動時に1回警告する。
- 値は `https` の絶対 URL（ホスト必須、全体で64文字以内、印字できる ASCII のみ）に限る。user 情報・query・fragment を含むものは不正とする。利用者ごとの値や token は入れない。
- 返信は、この URL に固定の UTM（`utm_source=youtube` / `utm_medium=live_chat` / `utm_campaign=mypage` / `utm_content=bot_command`）を付けたものと短い一言。入室していない人も使える。コマンド自体は座席・利用者・作業時間のデータを読み書きしない（初めて発言した人の登録は、ほかの発言と同じく行われる）。返信の頻度は `!info` / `!rank` と同じく制限しない。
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


## 日次バッチ（ECS Fargate）と通知（SNS→Lambda→Discord）

- 実行基盤: AWS ECS Fargate (arm64) 上の単一バッチコンテナ
- オーケストレーション: AWS Step Functions（直列実行）
- スケジュール: EventBridge Scheduler が **毎日 00:00 JST**（CDK では UTC 15:00）に `start_daily_batch` Lambda を実行し、Step Functions が起動。**SFN 定義では先頭に 15 秒の Wait（日付境界ずれ対策）**のあと ECS タスクが実行される
- 実行順序（ECS 上のジョブ）: `reset-daily-total` → `update-rp` → `transfer-bq`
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
# Fargate用バッチのローカルビルド例（arm64）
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
