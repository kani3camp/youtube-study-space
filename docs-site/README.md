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

`domutils`の4系には、ブログのフィードを作る`cheerio-select@2.1.0`が使う関数（`isTag`）がありません。このサイトは`docusaurus.config.ts`で`blog: false`にしているので、この処理は動きません。ブログを使うときは、先に`cheerio-select`を4系に対応した版へ上げるか、`isTag`を補ってください。

`tinypool`（ページ生成のワーカースレッド）と`sockjs`の下の`uuid`・`websocket-driver`（開発サーバーのSockJS）は、今の設定の`pnpm build`と`pnpm start`では動きません。版を変えるときは、その機能を有効にして確かめます。

## 同梱する部品の条文（`third-party-licenses.txt`）

`pnpm build`は、ブラウザへ配るJavaScriptとCSSに入ったパッケージを調べ、著作権表示と条文を言語ごとの出力の`third-party-licenses.txt`にまとめます（`src/licenses/`）。条文は、各パッケージの`LICENSE`などのファイル、なければREADMEから取ります。どちらにもないパッケージが入ると、ビルドは名前を示して止まります。配布元の条文を`src/licenses/`に置き、`src/licenses/plugin.ts`の`supplements`に、名前と版の組で足してください。部品のコードの中にある別の作者の著作権表示も、縮小のときに抜き出されたもの（`*.LICENSE.txt`）から末尾にまとめます。`pnpm build`は最後に、この表示が全部入ったかを確かめます。

## トップページ（`/`）

初めて来た人に、どんな場所かと入り方を見せるページです。本体は`src/pages/index.tsx`と`src/home/`にあります。

- **チャットに書き込める人の案内**（「チャンネル登録者だけ」）は、配信のチャットの設定に合わせた文です。設定を変えたら`homepage.subscribersOnly`を直します（日本語は`src/home/HowToJoin.tsx`、ほかの言語は`i18n/<言語>/code.json`）。ほかの場所には同じことを書きません。
- **配信画面の絵**は`static/img/readme-hero.webp`（リポジトリのREADMEと共用）です。実在の利用者の名前を含まない見本の画面だけを使います。手順の絵（2と3）は、この絵から1つの席を`src/home/HowToJoin.module.css`のCSSで切り出し、元の札の真上に札を重ねています。絵を差し替えるときは、1200×675で150KB以下にし、`--seat-x`・`--seat-y`（絵の中の札の中心）を測り直し、札と近くの席が重ならないか確かめ、`HowToJoin.tsx`の`SEAT_NUMBER`を合わせます。大きさと容量は`pnpm test`が検査します。
- 文を足したら、日本語以外の3言語（`i18n/{en,ko,zh-Hant}/code.json`）にも同じキーを足します。`pnpm test`が、訳の抜けと使われていない訳を検査します。

## アクセス解析（`src/analytics/`）

Google アナリティクス 4（GA4）は、動かしてよいと確かめた閲覧だけで動かします。同意の画面は出さず、説明は`/about-analytics`（4言語）に置いています。動きを変えたら、このページの文も合わせます。

- **判定**（`region.ts`）: Google へつなぐ前に、ブラウザの時間帯とGlobal Privacy Controlだけで決めます。許可の一覧にない時間帯・分からない時間帯・例外では動かしません。何にも依存しない1つのファイルに保ちます。
- **送るもの**（`page-views.ts`）: 公開しているページのURL（クエリと#なし）と題名だけです。404は送りません。GA4の「拡張計測」と「ユーザー提供データの自動検出」は、GA4の管理画面でオフにしておきます。オンに戻ったときの備えとして、`ga-disable`を自分の記録を渡す瞬間だけ外し、自動の記録（検索語・外部リンクなど）を抑えます。Googleが保証する使い方ではないので、管理画面の設定の代わりにはしません。滞在時間のための自動の記録も送りません。
- 動くのは公開しているサイト（`docusaurus.config.ts`の`url`）の上だけです。`pnpm start`と`pnpm serve`の画面では動きません。
- `pnpm build`は最後に、できたHTMLに解析の読み込みと、先につなぐ指示（`preconnect`・`dns-prefetch`）がないことを確かめます。

### 国を足すとき

1. その国で、同意なしに動かしてよいかを確かめます。`/about-analytics`に書いた「動かさない場合」と食い違わないかも見ます。
2. tzdataの`zone1970.tab`で、対象外の国と同じ組になっていない時間帯だけを`allowedTimeZones`に足し、`region.test.ts`の表にも行を写します。古い別名は、その国だけを指すものに限ります。
3. `region.test.ts`の固定の一覧と国の一覧を直します。`deniedRegions`にある国なら、そこからも外します。

### ブラウザでの確かめ

解析・フッター・Docusaurusの版を変えたら、ビルドした画面を実際のChromeで確かめます（1分ほど。場所が違うときは`CHROME_PATH`）。

```sh
pnpm build
pnpm check:analytics          # 全部
pnpm check:analytics Tokyo    # 名前で絞る
```

動かさない時間帯で外への通信とCookieが0件なこと、動かす時間帯で1ページに1件だけ送ることを見ます。Chromeは外の名前を引けないようにして起動し、GA4への送信は手元で受けて捨てるので、本物の記録は増えません。Googleから本体（`gtag.js`）を取るため、CIには入れていません。Googleの部品が変わって最初のページの記録が落ちるようになったときも、ここで見つかります。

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
