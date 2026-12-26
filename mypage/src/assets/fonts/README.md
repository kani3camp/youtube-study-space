# M PLUS Rounded 1c（ローカルフォント配信）

承認済みプロトタイプが指定する 400 / 500 / 700 / 800 のウェイトをローカルから配信するためのフォント資産です（CSS のファミリー名だけでは読み込まれないため、`fonts.css` をメインスタイルシートから import し、実行時の Google Fonts への外部リクエストを不要にしています）。

## 収録内容とライセンス

- 変換元と整合性: 公式 Google Fonts CSS2 API が配信する v22 の TTF を WOFF2 へ変換し、後述の描画テーブル補正を施しています。全 8,532 グリフの順序・`cmap`・横メトリクス・`name` レコードを比較検証済みで、取得元 URL・サイズ・入出力の SHA-256 は [sources.json](sources.json) に記録しています（内部 PostScript 名は `RoundedMplus1c-Regular` / `Medium` / `Bold` / `ExtraBold`）。
- 配信と表示: 元の WOFF2（`m-plus-rounded-1c-<ウェイト>.woff2`）は照合と作り直しの元として置くだけで、配信しません。配信するのは後述の分けたファイルです。ブラウザは使用したウェイトの、画面に出る字を持つファイルだけを取得し、`font-display: swap` により読み込み中や取得失敗時も本文を表示します。描画比較や QA は `document.fonts.ready` の完了後に行い、Chromium CDP で実際の適用フォントと PostScript 名を確認します（キャッシュの設定は [MyPage 実装仕様](../../../../docs/mypage/README.md) を参照）。
- ライセンス: Copyright 2016 The Rounded M+ Project Authors。フォント単体に SIL Open Font License 1.1 が適用され、ビルドにも [OFL.txt](../../../public/fonts/mplus-rounded-1c/OFL.txt)（[公式ライセンス](https://raw.githubusercontent.com/google/fonts/main/ofl/roundedmplus1c/OFL.txt)）を同梱しています。フォント単体での販売は禁止されており、著作権表示とライセンス保持が必要です（Reserved Font Name の指定はありません）。

## 文字の組ごとのファイル

元の書体の全 8,201 字を 11 組に分け、`unicode-range` で必要な組だけを読みます（4 ウェイトで 44 ファイル）。

| 組                   | 入れる字                                                    |
| -------------------- | ----------------------------------------------------------- |
| `common`             | 画面の決まった文の字、英数字、かな、よく使う記号と漢字      |
| `kanji-1`〜`kanji-5` | 残りの漢字を、使う頻度の高い順に 150・200・250・350・450 字 |
| `kanji-6`〜`kanji-9` | めずらしい漢字を文字コード順に 4 等分                       |
| `other`              | ギリシャ文字・キリル文字・ヘブライ文字・そのほかの記号      |

- 正本: どの字をどの組が担当するかは [subsets.json](subsets.json) が持ちます。`fonts.css`・`subsets/`・`sources.json` の `subsetFiles` は [font_subsets.py](../../../scripts/font_subsets.py) が元の書体と `subsets.json` から生成するため、直接編集しません。同じ入力からは同じファイルになります。
- 画面の文に `common` にない字を足すと `check-fonts.py` が失敗します。`python3 scripts/font_subsets.py` を実行すると、その字と、一緒に置く字（「α」なら「ά」なども）を `common` へ移して作り直すので、変わったファイルをコミットします。
- 画面の文の字は、ソースの文字列から近似して集めます。行の途中から始まる `//` コメントの字も拾うため、画面に出ない字で失敗することがあります。`\u3042` のような書き方の字は拾わないため、画面の文には字をそのまま書きます。
- 頻度の順: [googlefonts/nam-files の `japanese_default.txt`](https://github.com/googlefonts/nam-files/blob/80f8e537a43ff6754810666709740dc18de8a17f/slices/japanese_default.txt)を加工して使っています。
  - 元のデータ: Copyright 2017-2022 Google Inc.、[Apache License 2.0](../../../public/fonts/mplus-rounded-1c/OFL.txt)（本文と加工の内容は `OFL.txt` の後半にあり、ビルドにも同梱します）。元のリポジトリに NOTICE はありません。
  - 加工: この書体にある字だけを残し、画面の決まった文の字と、一緒に置く字を `common` に移したうえで、120 組を漢字の 9 組などにまとめ直しました。`kanji-6`〜`kanji-9` は文字コード順に並べ替えています。
  - 結果は `subsets.json` と `fonts.css` の範囲の指定に入ります。元のデータと頻度の順は配信しません。
- 分けても見た目を変えないための決まり:
  - 字形の置き換えや字間の調整で組み合わさる字（英数字どうし、「ά」と「α」、`fi` など）は同じ組に置きます。どの字を一緒に置くかは、書体の規則から `font_subsets.py` が求めます。異体字の対応表と縦書き用の字形も残します。
  - 結合文字は全部の組に入れます。範囲が重なるのはこの字だけで、`fonts.css` の最後に書く `common` が優先されます。
  - Android や Linux のブラウザ（FreeType）は、ファイル内の決まった字の形から線をそろえる高さを決めます。その基準の字を、担当しない組のファイルにも入れます（`unicode-range` には書きません）。
- ファイル数: 配備の検査は、配信物全体を 64 ファイルまで（HTML・JS・CSS などを含む）、フォントは独立したファイルに限っています。組を増やすときはこの上限に注意します。Vite は 4KB 未満のファイルを CSS に埋め込み、CSP の `font-src 'self'` で読めなくなるため、`check-fonts.py` が小さすぎるファイルを拒みます。

## ブラウザ確認と小さい文字の平滑化（`gasp` 補正）

2026-10-21 に小さい文字の可読性を改善するため描画設定を補正しました（公式フォントの新バージョンではなく、ローカルな描画テーブル補正です）。

- 元の 4 ウェイトは `gasp` version 0 / `{65535: 0x0002}` でしたが、接続ブラウザで同じ字形・幅・サイズを比較したうえで滑らかに表示された 2 列目の `version 1 / {65535: 0x000A}`（グレースケール＋対称 ClearType 平滑化、hinting 追加なし）を全ウェイトに適用しました（※全 OS で同一の描画結果を保証するものではありません）。
- `gasp` と `head.checkSumAdjustment` 以外の全テーブルが元 WOFF2 と一致することを検証しています（保持テーブルのダイジェストは tag 順に `tag(ASCII) + length(4-byte big-endian) + table bytes` を連結し、`gasp` を除外して `head` の offset 8..11 の checksum だけを 0 に正規化して算出）。再現する場合は補正前の WOFF2（統合コミット `733c34e50f4bab48d3b95c3efff71e17d7aa954e`）と `font-requirements.txt` を用意し、`originalWOFF2SHA256` 照合のうえ FontTools の `TTFont(path, recalcTimestamp=False)` で `gasp` を更新します。

```sh
python3 -m pip install -r font-requirements.txt

# 分けたファイルの作り直し（画面の文に新しい字を足したとき）
python3 scripts/font_subsets.py

# 整合性チェック（フロントエンド CI でも実行）
python3 scripts/check-fonts.py

# ブラウザ描画検証（ローカル Vite 18081 + Chromium / Playwright 環境が必要）
python3 -m pip install -r visual-requirements.txt
python3 scripts/font-qa.py --output /tmp/mypage-font-qa
```
