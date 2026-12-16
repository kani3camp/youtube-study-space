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

## メニューのページ（`/menu`）

配信の`!order`で頼める品の全品を、番号つきで見られるページです。品を押すと`!order 5`のようなコマンドがクリップボードに入ります。

| 場所                              | 内容                                                                                  |
| --------------------------------- | ------------------------------------------------------------------------------------- |
| `src/data/menu.json`              | 品の一覧（番号・`code`・言語ごとの名前・絵）。形と検査は`src/menu/menu-data.ts`が正本 |
| `static/img/menu/`                | 品の絵。サイトと同じ場所から配信する                                                  |
| `src/pages/menu.tsx`, `src/menu/` | ページ本体                                                                            |
| `scripts/check-menu-data.ts`      | データと絵の検査。`pnpm build`の前に走る                                              |

- データは`tools/menu-image-generator`の`pnpm generate`で書き出します。手順と、手で足した外国語の名前が残る仕組みは[そのREADME](../tools/menu-image-generator/README.md)にあります。
- 番号はデータの`number`をそのまま表示します。並び順から計算し直しません。今は1から続く連番だけを許し、重複・欠けは検査で失敗します。番号を固定して提供終了の品を残す運用にするときは、検査の連番の条件を見直します。
- 名前は`names`に言語ごとに持ちます（`ja`は必須）。ない言語は日本語名を出します。
- `dataset`が`sample`のデータは見本です。`main`/`release`への公開、`main`/`release`向けのPR、手動実行（`workflow_dispatch`）、`pnpm deploy`では、`sample`のままだと`pnpm build`（`pnpm deploy`は事前の検査）が失敗します。
- `pnpm test`でデータ検査の単体テストを、`pnpm check:menu`で現在のデータの検査を実行できます。どちらも`pnpm build`に含まれます。
- `static/img/menu/biome.json`は、取り込んだ絵（タイトル要素のないSVG）をBiomeのlintから外すための設定です。消さないでください。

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
