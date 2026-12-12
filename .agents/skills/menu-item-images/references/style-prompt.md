# 画像生成のプロンプトと参照画像

## 共通の画風指定

すべての品に、次の指定を付ける（`scripts/generate.sh` に組み込み済み）。

```
The attached images are STYLE references only (do not copy their objects, colors or composition):
clean flat vector illustration like stock clipart, smooth simple gradient shading with a few large
soft highlight shapes, no outlines, no texture or noise, slightly elevated three-quarter front view,
single centered subject, no text, fully transparent background, square 1:1,
the subject fills about 85% of the canvas.
```

最終的な大きさは `trace.py --scale` で決めるので、生成時は大きく描かせてよい（解像度を確保するため）。

## 参照画像

既存アイテムの SVG を 1024px の PNG に描画したものを、画風の参照として渡す。

- 作る品と**無関係な**既存品を選ぶ。似た品（コーヒーを作るときにコーヒー）を渡すと、構図や器までまねてしまう。
- これまではプリン、パンケーキ、ハンバーガー、クリームソーダの 4 枚を使った。食べ物・飲み物・皿・グラスがそろうので、画風が伝わりやすい。
- SVG から PNG への描画は `scripts/render_refs.py` で行う。

## 描写の書き方

- 器、色、目印になる要素を具体的に書く。80px で何か分かる決め手を必ず入れる（例: 年越しそばなら「大きなえび天」、みかんなら「半分むいた皮」）。
- 似た品と区別したいときは、違いを明示する（例: バタフライピーティーは「下が薄いピンク、上が水色のグラデーション、レモン添え」。水色一色だと既存の水と区別がつかない）。
- 液体を透明に見せたいときは「LIGHT, TRANSLUCENT, see-through」「clear ice cubes visible through the liquid」のように書く。書かないと不透明な濃い色で塗られやすい。
- 葉や布のように形が崩れやすいものは、質感を書く（例: 柏の葉は「smooth, not crinkled, not lettuce」）。
- 盛り合わせより単品。複数個を描かせるときは数を指定する（例: 「two」「three」）。

## よくある失敗

| 症状 | 対処 |
| --- | --- |
| 参照画像の品をそのまま描く | 参照を無関係な品に替える。「STYLE references only」を残す |
| 液体が不透明で重い | 「light, translucent, see-through」を足し、氷やグラス越しの見え方を描写する |
| 小さな品が何か分からない | 決め手の要素を大きく描かせる。倍率を上げるのは最後の手段 |
| 背景が透過していない | 生成し直す。`trace.py` はアルファで切り抜くので、白背景のままだと四角くなる |
