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

## 依存の上書き（`pnpm.overrides`）

`package.json`の`pnpm.overrides`のうち、`"パッケージ@<修正版"`の形のものは、Docusaurusなどの親が脆弱性のある古い版を指しているあいだだけ、修正版に差し替えます。親が指定する版の範囲に修正版より古い版が含まれなくなると、効かなくなります。Docusaurusを上げたら、上書きを外して`pnpm install`し、`pnpm why <パッケージ>`で古い版に戻らないものを消します。

`tinypool`（ページ生成のワーカースレッド）と`sockjs`の下の`uuid`・`websocket-driver`（開発サーバーのSockJS）は、今の設定の`pnpm build`と`pnpm start`では動きません。版を変えるときは、その機能を有効にして確かめます。

## トップページ（`/`）

初めて来た人に、どんな場所かと入り方を見せるページです。本体は`src/pages/index.tsx`と`src/home/`にあります。

- **チャットに書き込める人の案内**（「チャンネル登録者だけ」）は、配信のチャットの設定に合わせた文です。設定を変えたら`homepage.subscribersOnly`を直します（日本語は`src/home/HowToJoin.tsx`、ほかの言語は`i18n/<言語>/code.json`）。ほかの場所には同じことを書きません。
- **配信画面の絵**は`static/img/readme-hero.webp`（リポジトリのREADMEと共用）です。実在の利用者の名前を含まない見本の画面だけを使います。手順の絵（2と3）は、この絵から1つの席を`src/home/HowToJoin.module.css`のCSSで切り出し、元の札の真上に札を重ねています。絵を差し替えるときは、1200×675で150KB以下にし、`--seat-x`・`--seat-y`（絵の中の札の中心）を測り直し、札と近くの席が重ならないか確かめ、`HowToJoin.tsx`の`SEAT_NUMBER`を合わせます。大きさと容量は`pnpm test`が検査します。
- 文を足したら、日本語以外の3言語（`i18n/{en,ko,zh-Hant}/code.json`）にも同じキーを足します。`pnpm test`が、訳の抜けと使われていない訳を検査します。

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

## Publication path

The only publication path is GitHub Actions, defined in [`../.github/workflows/deploy-docs.yml`](../.github/workflows/deploy-docs.yml). The site is served by GitHub Pages with **Source = GitHub Actions** (Settings → Pages → Build and deployment); the `gh-pages` branch is no longer used.

- pushes to `main` that change `docs-site/**` or `.github/workflows/deploy-docs.yml` trigger the workflow;
- `workflow_dispatch` can run the same workflow manually, but only a run on `main` reaches the `deploy` job;
- the `build` job (`contents: read`, no persisted checkout credentials) installs dependencies, builds the site, and uploads `docs-site/build` as a one-day Pages artifact (hidden files included);
- the `deploy` job (`pages: write` and `id-token: write` only, no checkout) installs and builds nothing: it only deploys that artifact to the `github-pages` Environment, whose allowed branch must be `main`.

A green run is not proof of publication. After a publish, open the site and confirm that a page changed by the commit shows the new content. `curl -sI https://kani3camp.github.io/youtube-study-space/ | grep -i last-modified` is only a supporting signal.

A documentation PR should normally validate the build and then rely on the repository's branch/release workflow. Do not run a manual production publish just to preview a PR.

## No manual `pnpm deploy`

There is no manual push-to-branch deploy. `docusaurus deploy` writes a branch that Pages (Source = GitHub Actions) never serves, and `pnpm deploy` is otherwise pnpm's own workspace command. To republish, dispatch the workflow on `main` (`workflow_dispatch`); do not re-run an old run, because its artifact expires after one day. Required GitHub-side settings and the Pages rationale are in [`../docs/development/ci-cd-workflows.md`](../docs/development/ci-cd-workflows.md#38-利用ガイドの公開deploy-docsyml).
