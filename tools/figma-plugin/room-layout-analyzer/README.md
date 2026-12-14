## 前提
- Figmaデスクトップアプリがインストールされていること
- ルームレイアウトのワイヤーフレームが作成済みであること
  - 座席が配置され、番号が振られていること
  - 座席番号は1以上の整数で、フレーム内で重複しないこと（前後の空白は無視し、`01` は `1` と同じ番号として扱う）。満たさない場合は抽出全体をエラーにし、ダウンロードできる結果を残さない

## 使い方
```shell
pnpm install
```

```shell
pnpm dev
```

Figmaデスクトップアプリを開く。

Figmaのメニューから Plugins > Development > Import plugin from manifest を選択し、このディレクトリの `manifest.json` を読み込む。

プラグイン一覧からこのプラグインを選ぶと、プラグインのウィンドウが開く。

## 開発時の確認
```shell
pnpm build
pnpm test
```

`pnpm test` はビルドした `code.js` を Figma API の代替オブジェクト上で実行し、座席番号の検証と出力形式を確認する。
