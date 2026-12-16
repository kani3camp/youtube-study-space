# Documentation Site

The public documentation site is built with Docusaurus. Runtime/tool versions and scripts are defined in [`package.json`](./package.json); use that file as the canonical source instead of duplicating version numbers here.

## Setup

```sh
cd docs-site
pnpm install --frozen-lockfile
```

## Local development

```sh
pnpm start
```

## Verification

```sh
pnpm lint
pnpm typecheck
pnpm build
```

Inspect [`package.json`](./package.json) before assuming whether a command modifies files. The current `lint` and `check` scripts are non-writing; `format` and `check:fix` include `--write` and modify the working tree.

## 画面写真の更新

「画面の見方」（`docs/screen-guide.md` と各言語の同名ページ）と、ルート `README.md` / `README.en.md` が参照する `static/img/readme-hero.webp` の画像は、`youtube-monitor/` の Storybook「ドキュメント用の画面写真」から撮ります。実際の配信・DEV・本番や、実在の利用者の名前・アイコン・作業名は使いません。席の名前は `Sample A` などの見本で、`youtube-monitor/src/dev/monitor-fixtures.ts` の `guideGeneral` / `guideMember` に定義しています。

配信画面のデザインや本文の説明が変わったときは、次の手順で撮り直します。

1. 背景と部屋の画像を、`youtube-monitor/public/images/` に置きます（Git管理外です）。撮影に必要なのは次の3つです。ひとつでも読み込めないと、撮影スクリプトはエラーで終わり、写真を書き出しません。
   - `background/4167307_214.jpg`
   - `rooms/cafe-rainy-room.png`
   - `rooms/book-office-room.png`
2. `youtube-monitor/` で `pnpm storybook` を起動します（既定のポートは 6006 です）。
3. **リポジトリのルート**で、起動した Storybook の URL を指定して撮影スクリプトを実行します。Chrome が必要で、場所は `CHROME_BIN` で指定できます。すべて撮れたときだけ、`docs-site/static/img/` に書き出します。

   ```sh
   node docs-site/scripts/capture-screen-guide.mjs --storybook http://127.0.0.1:6006
   ```

4. 書き出された画像を、1 枚ずつ開いて確かめます。目印の番号が本文の番号と合っていること、文字が読めること、実在の利用者や内部情報が写っていないことを見ます。

撮る範囲と倍率はスクリプトの `SHOTS`、目印の位置は `youtube-monitor/src/stories/ScreenGuide.stories.tsx` にあります。席や部屋の位置が変わったら、あわせて直してください。

## Normal publication path

The normal publication path is GitHub Actions, defined in [`../.github/workflows/deploy-docs.yml`](../.github/workflows/deploy-docs.yml).

- pushes that change `docs-site/**` on `main` or `release` trigger the deploy workflow;
- `workflow_dispatch` can run the same workflow manually;
- the workflow builds the site and publishes `docs-site/build` to GitHub Pages.

A documentation PR should normally validate the build and then rely on the repository's branch/release workflow. Do not run a manual production publish just to preview a PR.

## Manual `pnpm deploy`

Docusaurus also exposes a package-level manual deploy command, but treat it as an exceptional/operator path rather than the standard release flow. It pushes generated content to the pages branch and therefore mutates external repository state.

```sh
USE_SSH=true pnpm deploy
# or
GIT_USER=<github-user> pnpm deploy
```

Use it only when the task explicitly calls for that manual path and the target/repository state has been confirmed.
