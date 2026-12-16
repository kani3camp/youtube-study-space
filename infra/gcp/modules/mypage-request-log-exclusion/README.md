# MyPage リクエスト URL のログ除外（S04）

`mypage-api` の Cloud Run リクエストログのうち、OAuth コールバック URL とクエリ付き `/api/` URL を `_Default` sink から除く、既存の除外 `mypage-sensitive-request-url` を定義します。`code` / `state` や問い合わせのクエリをログに残さないためのものです。

## 不変条件

- filter は [`main.tf`](main.tf) を正本とし、両環境の宣言は project だけが異なります。DEV は作成時の記録と一致し、本番は記録された条件（DEV の filter の project だけを置き換えたもの）に基づきます。実物との一致は取り込みのときに照合します。
- 対象を狭めると、機微な値がログに残ります。変えるときは DEV で合成リクエストによる確認をやり直します。
- クエリのない API リクエスト、アプリ / セキュリティ / 監査 / システムログ、ほかのサービスは対象にしません。
- `disabled = false` と `prevent_destroy = true` を維持します。
- `description` は運用者の説明文で、S04 の条件ではありません。環境ごとの既存の文を保つため、`ignore_changes` にしています。

`enabled`（既定 `false`）を有効にする条件、必要な権限、取り込みの手順は [GCP Terraform README](../../README.md#mypage-リクエスト-url-のログ除外s04) を参照してください。mock test は宣言と取り込みの契約だけを検証し、実環境の filter との一致やログに残らないことは証明しません。
