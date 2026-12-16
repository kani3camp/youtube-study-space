# MyPage フロントエンド

React / TypeScript / Vite で構築された独立フロントエンドパッケージです。認証・データ取得・同意管理を担うクライアント・ランタイムおよび Vitest テストを含みます。

- 実装仕様: [MyPage 実装仕様](../docs/mypage/README.md)
- 表示の確認: [画面表示のリファレンスと確認手順](../docs/mypage/design/README.md)
- 設定検査・実環境 E2E・公開条件: [配備・公開準備手順](../docs/mypage/release/README.md)
- 最新の統合・検証状況: [統合 PR #1236](https://github.com/kani3camp/youtube-study-space/pull/1236)

## ローカル検証コマンド

運用認証情報なしで以下を実行できます。

```sh
pnpm install --frozen-lockfile
pnpm check
pnpm typecheck
pnpm test
pnpm build
```

CI では `mypage/**` の変更に対して上記の検証を実行します。

## テストと tsconfig の構成

- `tsconfig.app.json` はブラウザで動くアプリ（`src`、テスト除外）だけを対象とし、`node` 型を含めません。`*.test.ts(x)` は `tsconfig.test.json`（`node` 型あり）、`vite.config.ts` / `vitest.config.ts` は `tsconfig.node.json` で検査します。`pnpm typecheck`（`tsc -b`）は3つすべてを検査します。
- Vitest の既定環境は `node` です。DOM の操作が必要なテストだけ、ファイル先頭の `// @vitest-environment jsdom` で環境を切り替えます。

## 依存関係とビルドのセキュリティ検査

- Node.js / 脆弱性検査: Node はルートの `.node-version` / `.nvmrc` を使用します。CI では開発依存も含めて `pnpm audit --audit-level=high` を実行し、High / Critical を検出した場合は失敗させます（Go 側は `govulncheck -test ./...`）。
- コンテナ検査: MyPage のビルドイメージは Trivy で OS とライブラリの High / Critical を検査します（修正版のない指摘も自動除外せず、検査失敗や脆弱性 DB 取得失敗を成功とみなしません）。
- Dependabot の扱い: [`.github/dependabot.yml`](../.github/dependabot.yml) では MyPage フロントエンド（`/mypage` の npm）を日次更新、バックエンドの Go modules（`/system` 等）および Docker ベースイメージ（`/system` 等）を月次更新として設定しています。ただし、MyPage 向けの更新設定はリポジトリの既定ブランチへマージされてから有効になるため、統合ブランチ上の CI 成功だけで自動更新が始まっているとはみなさないでください（PR #1236 の完了時に更新先ブランチも見直します）。
