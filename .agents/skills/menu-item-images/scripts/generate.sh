#!/usr/bin/env bash
# items.tsv の各品を、Codex の内蔵 image_gen（gpt-image）で透過 PNG にする。
#
# 使い方: generate.sh <作業ディレクトリ> <参照画像ディレクトリ>
#   <作業ディレクトリ>/items.tsv   slug<TAB>日本語名<TAB>分類<TAB>英語の描写<TAB>倍率（ヘッダーなし）
#   <参照画像ディレクトリ>/*.png   画風の参照（作る品と無関係な既存品。render_refs.py で作る）
# 出力: <作業ディレクトリ>/png/<slug>.png。Codex のログは runs/ に残る。
#
# 5 品ずつ codex exec を起動し、同時に 3 つまで動かす。利用枠の上限らしき出力を見つけたら、
# 新しいまとまりは起動しない。既に PNG がある品は飛ばすので、途中で止まっても再実行で続きから作れる。
# 環境変数 CHUNK（既定 5）と PARALLEL（既定 3）で調整できる。
set -euo pipefail

WORK=$(cd "${1:?作業ディレクトリを指定してください}" && pwd)
REFS=$(cd "${2:?参照画像ディレクトリを指定してください}" && pwd)
CHUNK=${CHUNK:-5}
PARALLEL=${PARALLEL:-3}
mkdir -p "$WORK/png" "$WORK/runs"

STYLE="The attached images are STYLE references only (do not copy their objects, colors or composition): clean flat vector illustration like stock clipart, smooth simple gradient shading with a few large soft highlight shapes, no outlines, no texture or noise, slightly elevated three-quarter front view, single centered subject, no text, fully transparent background, square 1:1, the subject fills about 85% of the canvas."

REF_ARGS=()
for f in "$REFS"/*.png; do REF_ARGS+=(-i "$f"); done
[ ${#REF_ARGS[@]} -gt 0 ] || { echo "参照画像がありません: $REFS" >&2; exit 1; }

# まだ PNG がない品だけをまとめる
TODO="$WORK/runs/todo.tsv"
: > "$TODO"
while IFS=$'\t' read -r slug ja cat desc scale; do
  [ -n "$slug" ] || continue
  [ -f "$WORK/png/$slug.png" ] || printf '%s\t%s\n' "$slug" "$desc" >> "$TODO"
done < "$WORK/items.tsv"
rm -f "$WORK"/runs/chunk_*
(cd "$WORK/runs" && split -l "$CHUNK" todo.tsv chunk_) || true

limit_hit() { grep -qiE 'usage limit|rate limit|quota exceeded|too many requests' "$WORK"/runs/*/log.txt 2>/dev/null; }

run_chunk() {
  local c=$1 d="$WORK/runs/run_$(basename "$1")" list=""
  mkdir -p "$d"
  while IFS=$'\t' read -r slug desc; do list+="- ${slug}.png: ${desc}"$'\n'; done < "$c"
  local prompt="Use your built-in image_gen tool (not the CLI). Generate the following images ONE BY ONE (one image_gen call per item), then copy each generated PNG into the current directory with the given filename. If one fails, continue with the rest.
${list}
Apply this to every image: ${STYLE}
Do nothing else. At the end, list the files you saved."
  printf '%s' "$prompt" | codex exec --skip-git-repo-check -s workspace-write -C "$d" "${REF_ARGS[@]}" - > "$d/log.txt" 2>&1 || true
  cp "$d"/*.png "$WORK/png/" 2>/dev/null || true
  echo "$(basename "$c"): $(ls "$d"/*.png 2>/dev/null | wc -l | tr -d ' ') 枚"
}

for c in "$WORK"/runs/chunk_*; do
  [ -e "$c" ] || continue
  if limit_hit; then echo "利用枠の上限らしき出力があるため、$(basename "$c") 以降を起動しません" >&2; break; fi
  while [ "$(jobs -rp | wc -l)" -ge "$PARALLEL" ]; do sleep 5; done
  run_chunk "$c" &
done
wait

missing=0
while IFS=$'\t' read -r slug _; do
  [ -n "$slug" ] || continue
  [ -f "$WORK/png/$slug.png" ] || { echo "未生成: $slug" >&2; missing=$((missing + 1)); }
done < "$WORK/items.tsv"
echo "PNG: $(ls "$WORK"/png/*.png 2>/dev/null | wc -l | tr -d ' ') 枚、未生成: $missing"
