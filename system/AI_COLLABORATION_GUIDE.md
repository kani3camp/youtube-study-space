# YouTube Study Space - AI協業ガイド（system）

> [!IMPORTANT]
> リポジトリ共通のAI協業ルール（認可、ブランチ/PR運用、レビュー基準、通常検証コマンド、Task-specific Contracts、安全性）は [`../AGENTS.md`](../AGENTS.md) が正です。この文書は `AGENTS.md` と重複しない `system/` 固有の構成・生成物・ベースイメージ案内だけを扱います。

## `system/` の役割とパッケージ構成

`system/` は Go バックエンド、Cloud Run Service/Job、定期ジョブ、Lambda/Fargate エントリポイント、運用・監査CLIを含みます。

- `cmd/youtube-bot/`: YouTube Live Chat をポーリングする実運用Bot（`go run ./cmd/youtube-bot` は実環境操作であり通常の検証コマンドではない）
- `cmd/batch/`: Fargate 日次バッチ
- `cmd/lambda/`: 定期・補助 Lambda（配信監視、席数調整、日次バッチ起動、通知など）
- `cmd/mypage-server/`: MyPage API サーバー（Cloud Run Service）
- `cmd/mypage-maintenance-operator/`: MyPage 計画メンテナンス切替（Cloud Run Job）
- `cmd/mypage-metadata-cleanup/`: MyPage 公開メタデータ削除・独立監視（Cloud Run Job）
- `cmd/mypage-history-rebuild/`, `cmd/mypage-operator-dryrun/`, `cmd/mypage-support-delete/`, `cmd/mypage-support-operator/`: MyPage 向けの移行・エミュレーター診断・サポート削除運用CLI
- `cmd/service-access-control/`: サービスアクセス制限（チャンネル制限）管理CLI
- `cmd/i18n-gen/`: i18n 型付きラッパー生成ツール
- `cmd/*-admin/`, `cmd/*-audit/`: プライバシー・データ移行・スキーマ監査向けの個別運用CLI（`privacy-gcs-admin`, `privacy-retention-audit`, `history-transfer-gap-audit`, `raw-chat-drain-audit`, `seat-appearance-drain-audit`, `user-activity-schema-audit`）
- `core/workspaceapp/`: コマンド処理、席管理、休憩、バリデーション、バッチロジック
- `core/mypage/`: MyPage API・アクセス制御・メンテナンス・履歴ドメインロジック
- `core/serviceaccess/`, `core/supportdelete/`: サービスアクセス制限管理・サポート削除エンジン
- `core/seatcapacity/`: 部屋の定員（モニターの部屋定義からの生成物）と希望席数の計算
- `core/repository/`: Firestore データアクセス
- `core/youtubebot/`: YouTube Live Chat API
- `core/hintjudge/`: 案内が必要な発言を OpenAI の Decisions API で判定し、返信せず件数だけ数える試験機能（仕様は [`../docs/privacy/chat-hint-judge-count-mode.md`](../docs/privacy/chat-hint-judge-count-mode.md)）
- `core/entrytime/`: 作業名に書かれた時間（`!in 数学 30分`）が退室までの時間かを AI に聞き、作業名と時間に分ける（仕様は [`../docs/privacy/entry-time-ai.md`](../docs/privacy/entry-time-ai.md)）
- `core/replylang/`: 発言の言葉から、返事に使う言語（日本語・繁体字中国語・韓国語）を決める。外部へ送らず、結果も残さない
- `core/openaiapi/`: チャットの内容を OpenAI へ送る機能に共通の決まり（接続先の固定、再試行なし、送らない文、失敗ログ）
- `core/guardians/`: ライブ監視
- `core/moderatorbot/`: Discord/モデレーション
- `core/mybigquery/`, `core/mystorage/`: BigQuery / Cloud Storage
- `core/i18n/`: locale と型付き翻訳ラッパー
- `core/timeutil/`, `core/utils/`, `core/studyspaceerror/`, `core/wordsreader/`: 日時計算・コマンド解析・共通エラー・NGワード読込
- `internal/awsruntime/`: AWS Lambda / Fargate 共通ランタイム（WIF 認証・Secrets・タイムアウト制御）
- `internal/adminops/`: 管理者向けの個別運用操作
- `internal/integrationtest/`: Firestore Emulator 統合テスト共通ヘルパー（`integration` build tag）
- `internal/logging/`: 構造化ログ・エラー属性ヘルパー

Go/toolchain と依存バージョンは [`go.mod`](./go.mod) を正とし、この文書には固定値を重複させません。検証コマンドと契約文書の一覧は [`../AGENTS.md`](../AGENTS.md) を参照してください。

## i18n

- locale ファイル: [`core/i18n/locales/`](./core/i18n/locales/)。現在の実ファイルを正とし、言語一覧を文書へ固定しません。
- メタ情報: [`core/i18n/meta/i18n_meta.toml`](./core/i18n/meta/i18n_meta.toml)
- 生成物: `core/i18n/typed/zz_generated.i18n_messages.go`
- 生成: `I18N_BASELINE=ja go generate ./...`

locale/metadata/generator を変更した場合は生成物の差分も確認してください。

## Go toolchain とベースイメージ

Go のバージョン（minor/major を含む）を上げる場合は、`system/go.mod` と `Dockerfile.lambda` / `Dockerfile.fargate` / `Dockerfile.mypage-api` / `Dockerfile.mypage-maintenance-operator` の Go builder tag を揃えます。

具体的な digest の取得方法、Dependabot PR の確認、dev/prod への適用順序を含む **base image 更新運用の詳細な正本は [`README.md`](./README.md) の「base image 更新運用」**です。このAIガイドでは詳細手順を重複させません。
