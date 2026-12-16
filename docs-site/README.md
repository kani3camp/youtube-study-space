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
| `static/img/menu/`                | 品の絵（PNGかWebP）。サイトと同じ場所から配信する                                     |
| `src/pages/menu.tsx`, `src/menu/` | ページ本体                                                                            |
| `scripts/check-menu-data.ts`      | データと絵の検査。`pnpm build`の前に走る                                              |

### データの更新

データと絵は、普通のPRで`menu.json`と`static/img/menu/`を更新します。ページが読むのはこの2つだけです。

- 番号は`menu.json`の`number`がそのまま正本で、ページは並べ替えも振り直しもしません。`items`に書いた順に表示します。検査するのは「1以上の整数」と「重複なし」だけで、抜けた番号があってもかまいません。
- 名前は`names`に言語ごとに持ちます（`ja`は必須）。名前がない言語は、項目ごと省きます。ページは日本語名を出します。
- 絵は`static/img/menu/`にPNGかWebPで置き、`image`に`img/menu/<名前>.png`のように書きます。SVGは、ブラウザで直接開くとスクリプトが動きうるため置けません。
- 品が0件のデータも正しい状態で、ページは「準備中」と表示します。
- `dataset`が`sample`のデータは見本です（`code`は`sample-`で始める）。本物にするときは`real`にし、見本の品と絵を消します。

### 検査

`pnpm build`は、ビルドの前に単体テスト（`pnpm test`）とデータの検査（`pnpm check:menu`）を実行します。検査は次を確かめます。

- 番号が1以上の整数で重複しないこと、`code`が重複しないこと、名前と絵のパスの形が正しいこと、未知の項目がないこと。
- 絵のファイルが`static/img/menu/`の中の通常のファイルで、拡張子と先頭のバイトが合うこと。どの品からも使われていないファイルや、SVGがないこと。
- 見本と本物が混ざっていないこと。

公開へつながる実行では、見本のままだと失敗します。対象は、サイトを公開するワークフロー（手動実行を含む）、`main`/`release`へのpush、`main`/`release`向けのPRです。`dev`向けのPRや、`main`/`release`以外のブランチで手動で動かした検証用のワークフローは対象外です。PRの向き先を後から変えただけでは検査は動き直しませんが、公開のワークフローが必ず検査します。

## Normal publication path

The normal publication path is GitHub Actions, defined in [`../.github/workflows/deploy-docs.yml`](../.github/workflows/deploy-docs.yml).

- pushes that change `docs-site/**` on `main` or `release` trigger the deploy workflow;
- `workflow_dispatch` can run the same workflow manually;
- the workflow builds the site and publishes `docs-site/build` to GitHub Pages.

A documentation PR should normally validate the build and then rely on the repository's branch/release workflow. Do not run a manual production publish just to preview a PR.

手元から直接公開するコマンドは用意していません。手動で公開するときも、上のワークフローを`workflow_dispatch`で動かします。公開用の検査を必ず通すためです。
