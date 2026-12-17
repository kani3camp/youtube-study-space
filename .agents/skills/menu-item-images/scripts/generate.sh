#!/usr/bin/env bash
# items.tsv の各品を、Codex の内蔵 image_gen（gpt-image）で透過 PNG にする。
#
# 使い方: generate.sh <作業ディレクトリ> <参照画像ディレクトリ>
#   <作業ディレクトリ>/items.tsv   slug<TAB>日本語名<TAB>分類<TAB>英語の描写<TAB>倍率（ヘッダーなし）
#   <参照画像ディレクトリ>/*.png   画風の参照（作る品と無関係な既存品。render_refs.py で作る）
# 出力: <作業ディレクトリ>/png/<slug>.png。Codex のログは runs/<実行ごとのディレクトリ>/ に残る。
#
# 5 品ずつ codex exec を起動し、同時に 3 つまで動かす。この実行のログに利用枠の上限らしき出力を
# 見つけたら、新しいまとまりは起動しない。png/ に PNG がある品は飛ばすので、途中で止まっても
# 再実行で続きから作れる。作り直したい品は png/ のその PNG を消してから再実行する。
# 実行ごとに新しいディレクトリを使うので、前回の実行のログや PNG が今回の判定や出力に混ざらない。
# 未生成の品が残ったら終了コード 1 を返す。環境変数 CHUNK（既定 5）と PARALLEL（既定 3）で調整できる。
set -euo pipefail

WORK=$(cd "${1:?作業ディレクトリを指定してください}" && pwd)
REFS=$(cd "${2:?参照画像ディレクトリを指定してください}" && pwd)
CHUNK=${CHUNK:-5}
PARALLEL=${PARALLEL:-3}
RUN="$WORK/runs/$(date +%Y%m%d-%H%M%S)-$$"
mkdir -p "$WORK/png" "$RUN"

STYLE="The attached images are STYLE references only (do not copy their objects, colors or composition): clean flat vector illustration like stock clipart, smooth simple gradient shading with a few large soft highlight shapes, no outlines, no texture or noise, slightly elevated three-quarter front view, single centered subject, no text, fully transparent background, square 1:1, the subject fills about 85% of the canvas."

REF_ARGS=()
for f in "$REFS"/*.png; do
  [ -e "$f" ] || continue
  REF_ARGS+=(-i "$f")
done
[ ${#REF_ARGS[@]} -gt 0 ] || { echo "参照画像（*.png）がありません: $REFS" >&2; exit 1; }

# まだ PNG がない品だけをまとめる（最終行に改行がなくても読む）
: > "$RUN/todo.tsv"
while IFS=$'\t' read -r slug ja cat desc scale || [ -n "${slug:-}" ]; do
  [ -n "$slug" ] || continue
  [ -f "$WORK/png/$slug.png" ] || printf '%s\t%s\n' "$slug" "$desc" >> "$RUN/todo.tsv"
done < "$WORK/items.tsv"
if [ ! -s "$RUN/todo.tsv" ] || ! grep -q '[^[:space:]]' "$RUN/todo.tsv"; then
  echo "PNG: $(find "$WORK/png" -name '*.png' | wc -l | tr -d ' ') 枚、未生成: 0（ログ: ${RUN}）"
  exit 0
fi
(cd "$RUN" && split -l "$CHUNK" todo.tsv chunk_)

limit_hit() { grep -qiE 'usage limit|rate limit|quota exceeded|too many requests' "$RUN"/run_*/log.txt 2>/dev/null; }

run_chunk() {
  local c=$1 d="$RUN/run_$(basename "$1")" list=""
  while IFS=$'\t' read -r slug desc || [ -n "${slug:-}" ]; do
    [ -n "$slug" ] || continue
    list+="- ${slug}.png: ${desc}"$'\n'
  done < "$c"
  [ -n "$list" ] || return 0
  mkdir -p "$d"
  local prompt="Use your built-in image_gen tool (not the CLI). Generate the following images ONE BY ONE (one image_gen call per item), then copy each generated PNG into the current directory with the given filename. If one fails, continue with the rest.
${list}
Apply this to every image: ${STYLE}
Do nothing else. At the end, list the files you saved."
  printf '%s' "$prompt" | codex exec --skip-git-repo-check -s workspace-write -C "$d" "${REF_ARGS[@]}" - > "$d/log.txt" 2>&1 || true
  # このまとまりで頼んだ品だけを png/ に移す
  local n=0
  while IFS=$'\t' read -r slug _ || [ -n "${slug:-}" ]; do
    [ -n "$slug" ] || continue
    if [ -f "$d/$slug.png" ]; then cp "$d/$slug.png" "$WORK/png/"; n=$((n + 1)); fi
  done < "$c"
  echo "$(basename "$c"): $n 枚"
}

for c in "$RUN"/chunk_*; do
  [ -e "$c" ] || continue
  if [ ! -s "$c" ] || ! grep -q '[^[:space:]]' "$c"; then continue; fi
  if limit_hit; then echo "利用枠の上限らしき出力があるため、$(basename "$c") 以降を起動しません（ログ: ${RUN}）" >&2; break; fi
  while [ "$(jobs -rp | wc -l)" -ge "$PARALLEL" ]; do sleep 5; done
  # 待っている間に別のまとまりが上限に達したかもしれないので、起動直前にもう一度確かめる
  if limit_hit; then echo "利用枠の上限らしき出力があるため、$(basename "$c") 以降を起動しません（ログ: ${RUN}）" >&2; break; fi
  run_chunk "$c" &
done
wait

missing=0
while IFS=$'\t' read -r slug _ || [ -n "${slug:-}" ]; do
  [ -n "$slug" ] || continue
  [ -f "$WORK/png/$slug.png" ] || { echo "未生成: $slug" >&2; missing=$((missing + 1)); }
done < "$WORK/items.tsv"
echo "PNG: $(find "$WORK/png" -name '*.png' | wc -l | tr -d ' ') 枚、未生成: ${missing}（ログ: ${RUN}）"
[ "$missing" -eq 0 ]
