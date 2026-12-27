# menu-master

注文メニューの正本（`menu.toml` と画像）を検査し、公開する `menu.json` を作る道具です。正本は、メニュー専用の非公開リポジトリに置きます。この道具は **S3 にも Firestore にも書きません**（`verify-public` は公開 URL を GET で読むだけです）。

```sh
cd system

# menu.toml を直したら、まず build。検査（番号と code の組・名前・画像）に通ったときだけ publish/menu.json を書く。
# --prev は前の版（正本の main）を別のフォルダに展開したもの。git の操作はこの道具に入れない。
# 画像のフォルダの URL は実行時に渡す
MENU_IMAGE_BASE_URL=... go run ./cmd/menu-master build --dir "$MENU_REPO" --prev "$MENU_REPO_MAIN"

# check は、書かずに検査だけする（PR の CI 向け。コミット済みの publish/menu.json が menu.toml と合っているかも見る）
go run ./cmd/menu-master check --dir "$MENU_REPO" --prev "$MENU_REPO_MAIN"

# 公開中の一覧・画像との照合（読むだけ）。URL は実行時に渡す
MENU_CATALOG_URL=... go run ./cmd/menu-master verify-public --dir "$MENU_REPO"           # 番号と code の組
MENU_CATALOG_URL=... go run ./cmd/menu-master verify-public --dir "$MENU_REPO" --images  # 反映の前: 画像も全部
MENU_CATALOG_URL=... go run ./cmd/menu-master verify-public --dir "$MENU_REPO" --exact   # 反映の後: 一覧が同じ内容か
```

- **普段の手順は `build` から**です。`menu.toml` を直した直後は、古い `publish/menu.json` が残っているので、`check` は「menu.toml の検査には通りました。ただし publish/menu.json が古い（build がまだ）」と、menu.toml の誤りとは別の文で伝えて失敗します（終了コード1）。

- **前の版の指定は必須**です。`check` と `build` は `--prev` か `--initial`（最初の取り込みだけ）のどちらか1つが要ります。どちらも無い・両方は使い方の誤り（終了コード2）です。`--prev` の版に品が1つもない、前の版の番号や `code` が正しくない、`--dir` と同じフォルダ（シンボリックリンク経由を含む）を指している、のどれも落ちます（取りちがえると、どの番号も使い回せてしまうため）。
- `verify-public` は、公開中の一覧がまだ無いはずの最初の反映だけ `--initial`（一覧がすでにあれば落ちる）、反映の後は `--exact`（公開中の一覧が `publish/menu.json` とバイト単位で同じでなければ落ちる）を使います。両方は同時に使えません。`--exact` は、公開中の一覧と比べる前に、`publish/menu.json` が**今の `menu.toml` から作られる内容と同じ**かを確かめ、違えば「先に build を」と伝えて失敗します（`build` に落ちて古い `publish/menu.json` が残っていても、「公開できた」と誤解しないため）。
- `verify-public` は、通信の前に `publish/menu.json` を Bot と同じ判定（`core/menucatalog`）で検査します。全体の制限時間は3分で、URL にユーザー情報（`user:pass@`）があれば拒否します。結果に公開の URL は出しません。
- `--images` では、`images/` で管理している画像は**公開側がバイト単位で正本と同じ**ことまで確かめます。取り込んだ既存画像は正本に実物がないので、**取得・種類・SVG の形式の検査だけ**です（出力に枚数を分けて出します。「一致を確かめた」には一致した枚数だけを数え、違ったものは先に出します）。公開側の既存画像が別の正常な SVG に替わっていても、この道具では気づけません。
- SVG の値の書式は厳しめです。`fill="url(#g)"` のように書き、`url("#g")` のような**引用符つきは使えません**（落ちたら引用符を外す）。
- `images/` が、シンボリックリンクでフォルダの外を指すと、`check` は中を読まずに落とします。`--prev` 側は、`check` が前の版として落とします。`verify-public` は、`images/` 自体がシンボリックリンクだと正本の画像を読めず、落ちます。
- フォルダの読み書きはすべて `os.Root` を通し、`images/` などがシンボリックリンクでフォルダの外を指していても、外は読みません（`images/` 自体がシンボリックリンクなら落とします）。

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
- 番号が1から始まらない・抜ける・重複する。`code` の重複・使えない文字。
- 名前: 4言語のどれかが空、前後に空白・改行、制御文字。同じ言語の名前が、ほかの品（終了した品も）と同じ。日本語名が20文字超（9文字超は警告）。
- 画像: `images/` の新しい画像がない、前の版の `images/` の画像の中身が変わった・消えた、シンボリックリンク、300KB 超、SVG として読めない。
- SVG は XML として読み、許した要素・属性・`style` の項目と、同じファイル内の参照（`#id`）だけを通す。`script` / `style` / `image` / `foreignObject` / `a` / `filter` などの要素、`on*` の属性、外部を指す `href` と `url()`、`DOCTYPE` / `ENTITY`、`viewBox` のない `<svg>` は落とす。許可の一覧は `svg.go` の `svgElements` / `svgAttributes` / `svgStyleProperties`。
- SVG の値は、参照を持てるもの（`fill` `stroke` `stop-color` は `none`・色・`url(#id)`、`clip-path` `mask` は `none` か `url(#id)`、`transform` は変換の関数と数字）を許した書式だけにし、それ以外の関数・引用符・`url()`（`image-set()` など）は属性でも `style` でも落とす。いちばん外側は `<svg>` 1つだけで、前後に要素や文字があれば落とす。
- `publish/menu.json` があるときは、`menu.toml` から作り直した結果と同じか（`check` に画像の URL が要る）。

## 生成物

`schemaVersion` / `dataset` / `items[number, code, names, image, onSale]`。番号順で、日時は入れない。同じ入力からは同じバイト列になる。`dataset` は、全品の `code` が `sample-` で始まれば `sample`、1つも始まらなければ `real`（混ぜると落ちる）。生成物は、Bot が使う `core/menucatalog.Parse` で受け入れられることを毎回確かめる。

## 公開の URL

`MENU_IMAGE_BASE_URL`（画像のフォルダの `https` URL）と `MENU_CATALOG_URL`（公開中の `menu.json` の `https` URL）は、引数（`--image-base-url` / `--catalog-url`）か環境変数で渡します。リポジトリ・テスト・エラーメッセージには書きません。テストは架空の品と `example.com` だけを使います。
