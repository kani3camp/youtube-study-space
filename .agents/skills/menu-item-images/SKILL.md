---
name: menu-item-images
description: YouTube Study Space の「!order」メニューに載せるアイテム画像（SVG）を企画・生成・トレース・レビューするときに使う。既存メニューと揃ったストック素材風のフラットなベクター画像を、gpt-image（Codex の image_gen）で作った透過 PNG を vtracer でトレースする方法で作り、品ごとに実物の大きさに合わせた縮尺で仕上げる。方法が古くなっていないかの見直し（新しいモデルとのベンチマーク比較）と、使った後の知見の書き戻しもこのスキルで行う。
---

# Menu Item Images

`!order` で注文できるメニューアイテムの画像を追加するためのスキル。企画（どの品を足すか）から、画像生成、SVG 化、大きさの調整、レビュー用ギャラリーの作成までを扱う。

## 最初に: 方法が古くなっていないか確かめる

画像生成モデルや SVG 化の手段は数か月で入れ替わるので、このスキルの方法も古くなる前提で使う。作業を始める前に [`references/method-comparison.md`](references/method-comparison.md) の「最終検証日」を見る。次のどれかに当てはまれば、まとまった数を作る前に [`references/self-improvement.md`](references/self-improvement.md) の手順で見直す。

- 最終検証日から 3 か月以上たっている。
- 新しい画像生成モデルや SVG 化の手段が出たと分かった。
- スクリプトが動かない、または描写の工夫では直らない品質の問題が繰り返し出る。

どれにも当てはまらなければ、いまの方法でそのまま作ってよい。

見直しでは、固定のベンチマーク 5 品（[`references/benchmark.tsv`](references/benchmark.tsv)）をいまの方法と候補の方法で作り、`scripts/compare_methods.py` で既存品と並べて比べる。切り替えるかどうかは管理人の確認を取ってから決める。

## 前提

- メニューは Firestore の `menu` コレクションで管理し、各ドキュメントに `code`、`name`、`image`（画像 URL）を持つ。画像は S3 に置く。
- 配信画面のメニュー欄（`youtube-monitor/src/components/MenuBox.tsx` の `<Image width={76} height={76} />`、`youtube-monitor/src/styles/Menu.styles.ts` の `image` は `object-fit: contain` で余白・枠線なし）ではアイコンを 76px 四方で表示する。メニュー表（注文番号と品の一覧画像）は [`menu-table`](../menu-table/SKILL.md) スキルでその都度作る。
- 既存アイテムの画風は、ストック素材風のフラットなベクターイラスト。グラデーションの陰影、輪郭線なし、透過背景、単品を中央に置いた、やや上からの斜め前の構図。

## ワークフロー

### 1. 現行メニューを確認する

追加候補が既存品と重ならないよう、最新のメニュー一覧（Firestore の `menu`、または最新のメニュー表画像）を確認する。名前だけでなく、76px で見たときに形や色が似すぎる品（例: 牛乳といちごミルク、水と水色のドリンク）にも注意する。

### 2. 候補を企画する

方向性と候補は、Codex（`codex exec`）や agy（`agy -p`）など複数のエージェントに同じプロンプトで出させて比べると偏りが減る。プロンプトには次を含める。

- 配信の前提（勉強・作業中の視聴者向けのバーチャル喫茶、実際の飲食はない、海外の視聴者もいる）
- 既存メニューの全品名（重複不可）
- 条件: 76px でも一目で分かる、既存品と形や色が被らない、落ち着いた喫茶の雰囲気に合う、お酒・タバコ・商品名・ブランドは不可、盛り合わせより主役がはっきりした単品
- 出力形式: `slug<TAB>日本語名<TAB>方向性<TAB>画像生成用の英語の描写`

選ぶときは、複数のエージェントが推した品を優先し、色と形がばらけるようにする。季節限定のように入れ替え制にできる枠は、常設のページ数を増やさずに品数を増やせる。

### 3. 作業ディレクトリと items.tsv を用意する

スキルディレクトリと作業ディレクトリ、既存品の SVG を置くディレクトリを変数で決めておく。以降のコマンドはリポジトリのルートで、そのまま実行できる。

```bash
SKILL_DIR=.agents/skills/menu-item-images
WORK="$HOME/Downloads/menu-items-YYYYMMDD"
REF_DIR="$HOME/Downloads/menu-refs-YYYYMMDD"
OLD_SVG_DIR="$HOME/Downloads/existing-menu-svgs"
```

作業ディレクトリはリポジトリの外に作る。スクリプトは次の構成を前提にする。

```
$WORK/
  items.tsv      候補の一覧（手で書く）
  png/           生成した透過 PNG（generate.sh が作る）
  svg/           トレースした SVG（trace_all.sh が作る）
  runs/          Codex のログ（実行ごとにディレクトリを分ける）
  gallery.html   レビュー用（build_gallery.py が作る）
```

`items.tsv` はヘッダーなし、タブ区切り、5 列（`slug`、`日本語名`、`分類`、`画像生成用の英語の描写`、`倍率`）。例:

```tsv
kashiwa-mochi	柏餅	spring	a white half-moon mochi folded in one smooth olive-green oak leaf	0.66
```

- 描写には、器・色・目印になる要素を具体的に書く。曖昧だと別の物に見える（例: 柏の葉を「broad lobed leaf」とだけ書くとレタスのように描かれた）。
- 倍率は、絵の最大辺が枠に占める割合。全品を枠いっぱいにせず、実物の大きさに合わせる。決め方は [`references/sizing.md`](references/sizing.md) を読む。

### 4. 画像を生成する

まず、画風の参照にする既存品の SVG を PNG にする。既存の SVG は S3 にある（Firestore の `image` の URL）。S3 移行前の版は private リポジトリの git 履歴にも残っている。手元に置いた既存 SVG のディレクトリを `$OLD_SVG_DIR` とし、リポジトリ外の SVG もそのまま指定できる。

```bash
"$SKILL_DIR/scripts/render_refs.py" "$REF_DIR" \
  "$OLD_SVG_DIR/pudding.svg" "$OLD_SVG_DIR/pancakes.svg" \
  "$OLD_SVG_DIR/hamburger.svg" "$OLD_SVG_DIR/melon-float.svg"
"$SKILL_DIR/scripts/generate.sh" "$WORK" "$REF_DIR"
```

`generate.sh` は Codex の内蔵 image_gen（gpt-image）を `codex exec` から呼び、5 品ずつ 3 並列で透過 PNG を作る。ChatGPT プランの利用枠で動くので、API キーや従量課金は要らない。PNG がすでにある品は飛ばすので、途中で止まっても再実行すれば続きから作る。作り直したい品は、`png/` のその PNG を消してから再実行する。未生成の品が残ると終了コード 1 を返す。プロンプトの書き方と参照画像の選び方は [`references/style-prompt.md`](references/style-prompt.md) を読む。

### 5. SVG にトレースする

```bash
"$SKILL_DIR/scripts/trace_all.sh" "$WORK"                               # 全品を items.tsv の倍率で
"$SKILL_DIR/scripts/trace.py" "$WORK/png/x.png" "$WORK/svg/x.svg" --preset light --scale 0.66   # 1 品だけ設定を変えて
```

アルファを二値化して縁のノイズを除き、余白を詰めて倍率どおりに配置してから vtracer でトレースする。倍率は 0 より大きく 1 以下（`trace_all.sh` は失敗した品があると終了コード 1 を返す）。プリセットは `standard`、`mid`（既定）、`light`、`detail`、`fine`。重すぎる（300KB 超）なら `light`、似た色の模様が消える（メロンパンの格子など）なら `detail`、それでも細部やグラデーションが消えるなら `fine` を試す。トレース後は、元の PNG と並べて模様が残っているか確かめる。

### 6. レビューする

```bash
"$SKILL_DIR/scripts/contact_sheet.py" "$WORK" "$WORK/sheet.jpg" --with \
  "$OLD_SVG_DIR/onigiri.svg" "$OLD_SVG_DIR/pancakes.svg"  # エージェントが一覧で確認する
"$SKILL_DIR/scripts/build_gallery.py" "$WORK" --old "$OLD_SVG_DIR"  # 人がブラウザで確認する
```

`contact_sheet.py` は既存品を先頭に同じ枠で並べた一覧画像を作る。`build_gallery.py` は分類ごとの一覧と、既存品を混ぜた 76px の並びを表示する HTML を作る（暗い背景、透過のチェック柄、表示サイズの切り替えつき）。

確認すること:

- 76px で何か分かるか。既存品や他の候補と見分けがつくか。
- 既存品と並べたとき、大きさの関係が自然か。数値で確かめるなら `$SKILL_DIR/scripts/measure.py`。
- トレースで大事な要素が消えていないか（模様、色のグラデーション、具材など）。`$SKILL_DIR/scripts/check_trace.py "$WORK" "$WORK/top.jpg"` で、元の PNG との差が大きい品を順に挙げ、上位を左右に並べた画像を作れる。上位の品を目で見て、崩れていれば `detail` などでトレースし直す。
- ファイルサイズ。目安は 300KB 以下。

うまくいかない品は、描写を具体的にして 2〜3 案を作り直し、並べて選ぶ。倍率だけ変えたいときは、トレースし直さずに `scripts/resize.py`（viewBox を張り直すだけでパスに触らない）を使う。

### 7. 登録する

採用した SVG を S3 に置き、Firestore の `menu` にドキュメントを追加する。本番データの変更なので、管理人の確認を取ってから行う。

登録時は、次の注文番号の条件を確認する。

- `code` の並び順に注意する。配信画面は Firestore を `code` の昇順で購読する一方、Bot は起動時に読み込んだ一覧のインデックス位置で `!order` を解決するため、既存品の間に新しい `code` を挟むと Bot を再起動するまで表示番号と注文番号がずれる。
- 登録後、Bot・配信画面で注文番号が一致することを確認する。貼ってあるメニュー表は [`menu-table`](../menu-table/SKILL.md) スキルで作り直す。

### 8. スキルに書き戻す

作業でわかった、次に役立つこと（新しい失敗と対処、新しい種類の品の倍率、スクリプトの修正）をスキルに反映し、`dev` 向けの PR にする。何をどこに書くかは [`references/self-improvement.md`](references/self-improvement.md) の「使った後に書き戻すこと」に従う。個々の作業記録は書かない。

## 方法を選んだ理由

gpt-image で PNG を作ってトレースする方法は、Gemini での SVG 直接生成や Nano Banana の SVG 化と比べて選んだ。比較の結果は [`references/method-comparison.md`](references/method-comparison.md) にある。別の方法を試すときも、同じ品で既存品と並べて比べる。

## スクリプトの実行環境

`scripts/*.py` は uv のインラインメタデータで依存（Pillow、vtracer、resvg-py）を宣言しているので、`uv` があればそのまま実行できる。`generate.sh` には Codex CLI（ChatGPT でログイン済み）が要る。
