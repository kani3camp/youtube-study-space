# 方法の見直しとスキルの更新

画像生成モデル、SVG 化の手段、CLI の仕様は数か月で変わる。このスキルの方法（gpt-image で PNG を作り vtracer でトレース）も、いずれ最善ではなくなる。次の手順で見直し、結果をスキルに反映する。

## 見直すタイミング

次のどれかに当てはまったら、まとまった数を作る前に見直す。

- [`method-comparison.md`](method-comparison.md) の「最終検証日」から 3 か月以上たっている。
- 新しい画像生成モデルや、SVG を直接作る・画像を SVG にするモデルやツールが出たと分かった。
- スクリプトが動かない（CLI のオプションが変わった、image_gen が使えない、vtracer の API が変わった）。
- 生成やトレースの品質に、描写の工夫では直らない問題が繰り返し出る。

当てはまらなければ、いまの方法でそのまま作ってよい。

## 見直しの手順

### 1. 候補を調べる

ウェブ検索や各 CLI のヘルプで、いま使える選択肢を調べる。少なくとも次の 4 種類を確認する。

- ラスター画像を作るモデル（gpt-image の新しい版、Gemini / Nano Banana の新しい版、ほか）。トレースの元画像として使う。
- SVG を直接書くモデル。
- 画像を SVG に変換するモデルやサービス。
- トレースの手段（vtracer の新しい版、ほかのトレーサー）。

前回に不採用だった方法も、版が上がっていれば候補に戻す。[`method-comparison.md`](method-comparison.md) に前回の理由がある。

### 2. ベンチマークを作る

[`benchmark.tsv`](benchmark.tsv) の 5 品を、いまの方法と各候補で作る。この 5 品は、単純な飲み物から、細かい要素がある飲み物、質感が大事なパン、同じ形が並ぶ和菓子、具材の多い皿の料理まで、失敗しやすい種類を一通り含むように選んである。比べやすさのため、品は入れ替えずに使い続ける（足すのはよい）。

方法ごとに `<ベンチマークディレクトリ>/<方法名>/svg/<slug>.svg` に置く。次のコマンドはリポジトリのルートで実行する。いまの方法は次のように作れる。

```bash
SKILL_DIR=.agents/skills/menu-item-images
BENCH_DIR="$HOME/Downloads/menu-benchmark-YYYYMMDD"
REF_DIR="$HOME/Downloads/menu-refs-YYYYMMDD"
OLD_SVG_DIR="$HOME/Downloads/existing-menu-svgs"

mkdir -p "$BENCH_DIR/current"
cp "$SKILL_DIR/references/benchmark.tsv" "$BENCH_DIR/current/items.tsv"
"$SKILL_DIR/scripts/generate.sh" "$BENCH_DIR/current" "$REF_DIR"
"$SKILL_DIR/scripts/trace_all.sh" "$BENCH_DIR/current"
```

候補の方法でも、大きさは `$SKILL_DIR/scripts/resize.py` で benchmark.tsv の倍率にそろえてから比べる。

### 3. 比べる

```bash
"$SKILL_DIR/scripts/compare_methods.py" "$BENCH_DIR" "$BENCH_DIR/compare.jpg" \
  --ref "$OLD_SVG_DIR/pudding.svg" "$OLD_SVG_DIR/pancakes.svg" \
  "$OLD_SVG_DIR/hamburger.svg" "$OLD_SVG_DIR/melon-float.svg"
```

方法ごとに 1 行、品ごとに 1 列で並び、先頭行に既存品が入る。次の観点で比べる。重要な順に並べてある。

1. 既存品と並べて画風がそろうか（グラデーションの陰影、ハイライト、輪郭線なし、構図）。
2. 形が崩れないか（クロワッサンの層、団子が顔に見えないか、カレーの具材）。
3. 76px で何か分かるか。
4. 1 品あたりのファイルサイズ（目安 300KB 以下）。
5. 費用と利用枠、自動化のしやすさ（CLI から一括で回せるか、透過背景で出せるか）。

### 4. 決めて反映する

- 画風と形の両方でいまの方法を上回り、費用や手間が許容できるなら切り替える。一部の種類だけ良い場合は、品の種類で使い分けてもよい。
- 切り替えるかどうかは、比較画像を管理人に見せて確認を取ってから決める。
- 切り替えない場合も、確認した候補と理由を `method-comparison.md` に書き、「最終検証日」を更新する。

## 使った後に書き戻すこと

メニュー画像を作るたびに、次に役立つことだけをスキルに書き戻す。

| わかったこと | 書き戻す先 |
| --- | --- |
| 描写の書き方のコツ、新しい失敗とその対処 | [`style-prompt.md`](style-prompt.md) |
| 新しい種類の品の倍率、既存品の実測値の変化 | [`sizing.md`](sizing.md) |
| スクリプトの不具合、CLI やライブラリの変更への対応 | `scripts/` と、使い方が変わるなら `SKILL.md` |
| 方法の比較結果 | [`method-comparison.md`](method-comparison.md) |
| 手順そのものの改善 | `SKILL.md` |

書き戻すときの決まり:

- 個々の作業記録（何品作った、いつ作った）は書かない。それは PR に残す。書くのは、次に同じ判断をするときに役立つ規則・理由・失敗例だけにする。
- 古くなった記述は、追記で上書きしたことにせず、書き換えるか消す。
- 変更は `dev` 向けの PR にする。スクリプトを変えたら、ベンチマークの 5 品で動くことを確かめる。
