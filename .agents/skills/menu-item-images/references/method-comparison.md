# 生成方法の比較

最終検証日: 2026-12-11

[`benchmark.tsv`](benchmark.tsv) の 5 品（ホットココア、タピオカミルクティー、クロワッサン、みたらし団子、カレーライス）で比べた結果。見直しの手順は [`self-improvement.md`](self-improvement.md) にある。見直したら、この日付と下の表を書き換える。

## 検証したときの版

| 対象 | 版 |
| --- | --- |
| 画像生成（採用） | Codex CLI 内蔵の image_gen（gpt-image 系） |
| トレース（採用） | vtracer 1.0.0（Python） |
| Gemini | gemini-api CLI 0.7.0、gemini-nano-banana-3、gemini-4-carbon |

## 採用: gpt-image で PNG を作り、vtracer でトレース

- Codex CLI の内蔵 image_gen（gpt-image）で透過 PNG を作り、`scripts/trace.py` で SVG にする。
- 既存品の画風（グラデーションの陰影、ハイライト、輪郭線なし）に最も近く、複雑な料理も崩れなかった。
- ChatGPT プランの利用枠で動き、追加の費用がかからない。90 品を作っても枠の上限に当たらなかった。API で同じことをすると、gpt-image の高品質設定で 1 枚 35〜45 円ほど。
- SVG は 1 品 15〜330KB。

## 不採用にした方法

| 方法 | 結果 |
| --- | --- |
| Gemini（gemini-api CLI）の `--task svg_layering` | 中身はラスター画像を埋め込んだ SVG で、ベクターではない。1 品 5〜10MB |
| `--output-mime-type image/svg+xml` | API が受け付けない（jpeg と png のみ） |
| Gemini のテキストモデルに SVG を直接書かせる | 単純な品（ホットココア）はそれなりだが、複雑な料理は出力が途中で切れた |
| Nano Banana 3 で画像を SVG に変換 | 本物のベクターで軽い（17〜41KB）。単純な形はきれいだが、クロワッサンが抽象的な形になる、団子に顔のような模様が入るなど、複雑な食べ物が崩れた |
| Nano Banana 3 で画像を作って vtracer でトレース | 使える仕上がりだが、gpt-image の画像のほうが既存品の画風に近かった |

## トレースの設定

vtracer の設定は `trace.py` のプリセットにまとめている。

| プリセット | filter_speckle / color_precision / layer_difference | 使いどころ |
| --- | --- | --- |
| `standard` | 8 / 7 / 10 | 単純な品 |
| `mid` | 10 / 7 / 12 | 既定。多くの品はこれで足りる |
| `light` | 12 / 6 / 16 | 300KB を超える重い品。見た目がほぼ変わらずに半分ほどになる |
| `detail` | 16 / 8 / 6 | 似た色の模様が消える品（メロンパンの格子）。`fine` より軽く、縁のざらつきも出にくい |
| `fine` | 8 / 8 / 4 | 色の境目やグラデーションが消える品（肉まんのひだ、バタフライピーティーの色の変化）。重くなりやすい |

似た色どうしの模様や境目が消えるときに効くのは `color_precision` を 8 に上げることで、`layer_difference` を下げすぎると縁にざらつきが出てファイルも重くなる。`mid` で模様が消えたら、まず `detail` を試す。`detail` で重すぎる（300KB 超）ときは、`color_precision` を 8 のまま `filter_speckle` と `layer_difference` を上げる（例: 24 / 8 / 10）と、見た目を保ったまま軽くできることがある。

トレース前にアルファを二値化し、メディアンフィルタで縁のノイズを除いて、透明部分の色を消している。これをしないと、半透明の縁が黒い点として残る。
