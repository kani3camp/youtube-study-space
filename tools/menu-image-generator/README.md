# Menu Image Generator

Firestoreの`menu`コレクションから、次の2つを一度に作るCLIツールです。

- メニューのページ（`docs-site`の`/menu`）用のデータと絵
- YouTubeコミュニティへ投稿するメニュー表画像（JPEG）

## 機能

- Firestoreからメニューアイテムを取得（code順でソート）
- 番号を`code`の昇順で1から振り、`docs-site/src/data/menu.json`へ**番号を明記して**書き出す（現行のbot・配信画面と同じ番号。書き出しのたびに振り直す）
- 品の絵を取り込み、`docs-site/static/img/menu/`へ置く（絵のURLはデータに書かない）
- 書き出したデータを`docs-site`の検査（番号の重複・欠け、絵の過不足など）に通し、通ったときだけファイルを書き換える
- React + インラインスタイルでメニュー表をレンダリング
- Puppeteerで2048x2048のJPEG画像を生成
- アイテム数が多い場合は複数ページに分割（1ページ最大12アイテム）

## セットアップ

### 1. 依存関係のインストール

```shell
pnpm install
pnpm exec puppeteer browsers install chrome
```

Puppeteerが利用するChromeは`pnpm install`ではインストールされないため、初回セットアップ時に上記コマンドで別途インストールしてください。

### 2. Firebase認証の設定

1. Firebase Consoleからサービスアカウントの秘密鍵JSONファイルをダウンロード
2. `env.example`をコピーして`.env`を作成
3. `.env`の`GOOGLE_APPLICATION_CREDENTIALS`に秘密鍵JSONファイルのパスを設定

```shell
cp env.example .env
```

```env
GOOGLE_APPLICATION_CREDENTIALS=./serviceAccount.json
```

## 使い方

```shell
pnpm generate
```

- ページ用のデータ: `docs-site/src/data/menu.json`、絵: `docs-site/static/img/menu/`
- メニュー表画像: `output/menu_1.jpg`（アイテム数に応じて`menu_2.jpg`...）。日本語名で作る

| オプション | 内容 |
| --- | --- |
| `--data-only` | メニュー表画像を作らず、ページ用のデータと絵だけを書き出す（Puppeteer不要） |
| `--sample` | Firestoreにつながず、`sample/`の見本の品で書き出す。`docs-site`に本物のデータが入っているときは中止する |
| `--site-dir <dir>` | 書き出し先の`docs-site`を変える（試し書き用） |

### 書き出したデータの扱い

- 日本語名と絵はFirestoreが正本です。`menu.json`の`names.en`・`names.ko`・`names.zh-Hant`は手で足し、書き出し直しても`code`が同じ品なら引き継がれます。名前がない言語は、その項目ごと省きます（ページは日本語名を出します）。
- 書き出し後に「追加された品」「なくなった品」「番号が変わった品」「日本語名が変わった品」を表示します。途中に品を足すと、それより後ろの番号がずれる（現行の仕組み）ことに気づくために使います。番号が変わったときは、外国語の名前と、投稿済みのメニュー表画像を見直してください。
- 絵は1MiB以下のSVG/PNG/WebP/JPEGだけを取り込みます。SVGにスクリプトが含まれていると中止します。
- `dataset`は、本物なら`real`、`--sample`なら`sample`になります。`sample`のデータは`docs-site`の公開用ビルドで失敗します。

### 本物のデータへ入れ替える手順

1. 上の「Firebase認証の設定」を済ませる。
2. `pnpm generate`を実行する（見本の品と絵は自動で消える）。
3. 表示された変更点を確認し、`docs-site/src/data/menu.json`へ外国語の名前を足す。
4. `cd ../../docs-site && pnpm build`で検査とビルドが通ることを確認する。
5. `menu.json`と`static/img/menu/`の差分を見て、PRにする。

## テスト

```shell
pnpm test
```

Firestoreなしで、見本の品を使って番号の振り方・名前の引き継ぎ・絵の取り込み・検査との連携を確かめます。`pnpm build`でも同じテストが走ります。
