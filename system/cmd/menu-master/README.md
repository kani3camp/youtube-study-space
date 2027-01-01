# menu-master

注文メニューの正本（`menu.toml` と画像）を検査し、公開する `menu.json` を作る道具です。正本は非公開の場所に置き、Git で版を管理します。以下で「正本のブランチ」と呼ぶのは、公開する版を入れるブランチのことです。この道具は **S3 にも Firestore にも書きません**（`verify-public` は公開 URL を GET で読むだけです）。

```sh
cd system

# menu.toml を直したら、まず build。検査（番号と code の組・名前・画像）に通ったときだけ publish/menu.json を書く。
# --prev は前の版（正本のブランチ）を別のフォルダに展開したもの。git の操作はこの道具に入れない。
# 画像のフォルダの URL は実行時に渡す
MENU_IMAGE_BASE_URL=... go run ./cmd/menu-master build --dir "$MENU_DIR" --prev "$MENU_PREV"

# check は、書かずに検査だけする（PR の CI 向け）。
# コミット済みの publish/menu.json があれば、menu.toml と合っているかも見るので、画像の URL が要る
MENU_IMAGE_BASE_URL=... go run ./cmd/menu-master check --dir "$MENU_DIR" --prev "$MENU_PREV"

# 公開中の一覧・画像との照合（読むだけ）。URL は実行時に渡す
MENU_CATALOG_URL=... go run ./cmd/menu-master verify-public --dir "$MENU_DIR"           # 反映の前: 番号と code の組、公開したことのない品
MENU_CATALOG_URL=... go run ./cmd/menu-master verify-public --dir "$MENU_DIR" --images  # 反映の前: 上に加えて画像も全部
MENU_CATALOG_URL=... go run ./cmd/menu-master verify-public --dir "$MENU_DIR" --exact   # 反映の後: 一覧が同じ内容か
```

- **普段の手順は `build` から**です。`menu.toml` を直した直後は、古い `publish/menu.json` が残っているので、`check` は「menu.toml の検査には通りました。ただし publish/menu.json が古い（build がまだ）」と、menu.toml の誤りとは別の文で伝えて失敗します（終了コード1）。

- **前の版の指定は必須**です。`check` と `build` は `--prev` か `--initial`（最初の取り込みだけ）のどちらか1つが要ります。どちらも無い・両方は使い方の誤り（終了コード2）です。`--prev` の版に品が1つもない、前の版の番号や `code` が正しくない、`--dir` と同じフォルダ（シンボリックリンク経由を含む）を指している、のどれも落ちます（取りちがえると、どの番号も使い回せてしまうため）。
- **最初の取り込み（`--initial`）**は、前の版と比べられない代わりに、番号が **`code` の昇順の位置**（今の Bot と配信画面の番号の決め方）と全部同じで、**全品が販売中**でなければ落ちます。`check` / `build` / `verify-public` のどれでも同じです。
  - この検査が見るのは `menu.toml` の中だけです。品の抜けや余りは分からないので、**最初の取り込みでは、今の全品（Firestore の `menu`）と一致することを別に照合してください**（品の数と、番号・`code`・日本語名）。
  - Bot と配信画面の両方が一覧に切り替わり、切り戻しも要らなくなるまで、**Firestore の `menu` は最初の取り込みのときのまま変えない**でください。一覧を使っていない側と、切り戻した側は、その並び順の位置を番号にします。品を足したり消したりすると位置がずれ、画面に出た番号で別の品が届きます。
- `verify-public` は、公開中の一覧がまだ無いはずの最初の反映だけ `--initial`（一覧がすでにあれば落ちる）、反映の後は `--exact`（公開中の一覧が `publish/menu.json` とバイト単位で同じでなければ落ちる）を使います。両方は同時に使えません。`--exact` は、公開中の一覧と比べる前に、`publish/menu.json` が**今の `menu.toml` から作られる内容と同じ**かを確かめ、違えば「先に build を」と伝えて失敗します（`build` に落ちて古い `publish/menu.json` が残っていても、「公開できた」と誤解しないため）。
- `verify-public` は、通信の前に `publish/menu.json` を Bot と同じ判定（`core/menucatalog`）で検査します。全体の制限時間は3分で、URL にユーザー情報（`user:pass@`）があれば拒否します。結果に公開の URL は出しません。
- `--images` では、`images/` で管理している画像は**公開側がバイト単位で正本と同じ**ことまで確かめます。取り込んだ既存画像は正本に実物がないので、**取得・種類・SVG の形式の検査だけ**です（出力に枚数を分けて出します。「一致を確かめた」には一致した枚数だけを数え、違ったものは先に出します）。公開側の既存画像が別の正常な SVG に替わっていても、この道具では気づけません。
- SVG の値の書式は厳しめです。`fill="url(#g)"` のように書き、`url("#g")` のような**引用符つきは使えません**（落ちたら引用符を外す）。
- フォルダの読み書きはすべて `os.Root` を通し、`images/` などがシンボリックリンクでフォルダの外を指していても、外は読みません。`check` と `build` は、`images/` 自体がシンボリックリンクなら中を読まずに落とします（`--prev` 側も同じ）。`verify-public --images` は、`images/` がフォルダの外を指していると正本の画像を読めず、落ちます。

終了コード: `0` 通った / `1` 検査・照合に落ちた / `2` 使い方か読み書きの失敗。エラーは「どの品の・何が・どう直せばよいか」を日本語で出します。

## 正本の形

```toml
[[item]]
code    = "sample-herb-tea"            # 半角の小文字・数字・ハイフン。変えない・消さない
number  = 32                           # 1から抜けのない続き番号。変えない
on_sale = true                         # 止めるときは false（行も画像も消さない）
image   = "images/sample-herb-tea.svg" # 新しい画像。取り込む既存の画像は "coffee.svg"（menu/ の下の名前）
season  = "winter"                     # 通年の品では省く。menu.json には出さない
[item.names]
ja = "見本のハーブ茶"                  # ほかに en / ko / zh-Hant。4言語すべて必須
```

## 検査で落とすもの

- **番号と `code` の組**: `--prev` の版にある組が、変わった・消えた・別の品に使われた。`verify-public` は、同じ規則を公開中の一覧にもあてる。
- **最初の一覧（`--initial`）**: 番号が `code` の昇順の位置と違う。販売中でない品がある。
- **発売前の品**: `--prev` の版にない品が `on_sale = false`。`menu.json` には販売していない品の名前と画像も入るので、発売するときまで `menu.toml` に足さない。前の版からある品は、`on_sale = false` にして残せる。
- **公開したことのない品の終了**: `verify-public` で、公開中の一覧にない品が `on_sale = false`。販売中として正本のブランチに入れたまま公開しなかった品は、`--prev` との比較では見つからない。**反映の前に必ず `verify-public` を通す**（反映の後に使う `--exact` は、この検査をしない）。落ちたときは「公開しなかった品を取りやめる」の手順を使う。
- 番号が1から始まらない・抜ける・重複する。`code` の重複・使えない文字。
- 名前: 4言語のどれかが空、前後に空白・改行、制御文字。同じ言語の名前が、ほかの品（終了した品も）と同じ。日本語名が20文字超（9文字超は警告）。
- 画像: `images/` の新しい画像がない、前の版の `images/` の画像の中身が変わった・消えた、シンボリックリンク、300KB 超、SVG として読めない。
- SVG は XML として読み、許した要素・属性・`style` の項目と、同じファイル内の参照（`#id`）だけを通す。`script` / `style` / `image` / `foreignObject` / `a` / `filter` などの要素、`on*` の属性、外部を指す `href` と `url()`、`DOCTYPE` / `ENTITY`、`viewBox` のない `<svg>` は落とす。許可の一覧は `svg.go` の `svgElements` / `svgAttributes` / `svgStyleProperties`。
- SVG の値は、参照を持てるもの（`fill` `stroke` `stop-color` は `none`・色・`url(#id)`、`clip-path` `mask` は `none` か `url(#id)`、`transform` `gradientTransform` は変換の関数と数字）を許した書式だけにし、それ以外の関数・引用符・`url()`（`image-set()` など）は属性でも `style` でも落とす。いちばん外側は `<svg>` 1つだけで、前後に要素や文字があれば落とす。
- `publish/menu.json` があるときは、`menu.toml` から作り直した結果と同じか（`check` に画像の URL が要る）。

## 公開しなかった品を取りやめる

販売中として正本のブランチに入れた品を、公開しないまま取りやめる（延期する）ときは、`on_sale = false` にせず、その品を `menu.toml` から消します。公開していない番号は視聴者に見えていないので、消しても、別の品に使ってもかまいません。

1. その品を足した変更を正本のブランチから戻す。後ろの番号の品もまだ公開していなければ、番号を詰める。
2. その PR の `check` と `build` では、`--prev` に正本のブランチの最新ではなく、**公開中の版のコミット**を展開したフォルダを指定する（最新と比べると「品が消えています」で落ちる）。
3. いつもどおり、反映の前に `verify-public` を通す。

次のときは消さずに、**その品を `on_sale = true` で公開できるまで、次の版の公開を待ちます**。公開した後なら終了にできます。

- 後ろの番号の品が、すでに公開されている。消すと番号に穴が空いて `build` が落ち、詰めると公開済みの番号が変わる。この道具で作った一覧は番号に抜けがないので、手で直した一覧を公開したときにしか起きない。
- 前に公開したことがある（公開中の一覧を古い版に戻した）。番号を見た人がいるので、別の品に使えない。

## 生成物

`schemaVersion` / `dataset` / `items[number, code, names, image, onSale]`。番号順で、日時は入れない。同じ入力からは同じバイト列になる。`dataset` は、全品の `code` が `sample-` で始まれば `sample`、1つも始まらなければ `real`（混ぜると落ちる）。生成物は、Bot が使う `core/menucatalog.Parse` で受け入れられることを毎回確かめる。

## 公開の URL

`MENU_IMAGE_BASE_URL`（画像のフォルダの `https` URL）と `MENU_CATALOG_URL`（公開中の `menu.json` の `https` URL）は、引数（`--image-base-url` / `--catalog-url`）か環境変数で渡します。リポジトリ・テスト・エラーメッセージには書きません。テストは架空の品と `example.com` だけを使います。
