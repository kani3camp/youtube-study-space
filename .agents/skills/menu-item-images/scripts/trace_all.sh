#!/usr/bin/env bash
# items.tsv の倍率で、png/ の全品を svg/ にトレースする。
#
# 使い方: trace_all.sh <作業ディレクトリ> [プリセット]
#   プリセットは trace.py と同じ（standard / mid / light / detail / fine、既定 mid）。
#   品ごとに設定を変えたいときは、あとから trace.py を個別に実行する。
# PNG がない品やトレースに失敗した品があれば、件数を表示して終了コード 1 を返す。
set -euo pipefail

WORK=$(cd "${1:?作業ディレクトリを指定してください}" && pwd)
PRESET=${2:-mid}
HERE=$(cd "$(dirname "$0")" && pwd)
mkdir -p "$WORK/svg"

pids=()
slugs=()
failed=0
while IFS=$'\t' read -r slug ja cat desc scale || [ -n "${slug:-}" ]; do
  [ -n "$slug" ] || continue
  if [ ! -f "$WORK/png/$slug.png" ]; then echo "PNG がありません: $slug" >&2; failed=$((failed + 1)); continue; fi
  while [ "$(jobs -rp | wc -l)" -ge 6 ]; do sleep 1; done
  "$HERE/trace.py" "$WORK/png/$slug.png" "$WORK/svg/$slug.svg" --preset "$PRESET" --scale "${scale:-0.94}" &
  pids+=("$!")
  slugs+=("$slug")
done < "$WORK/items.tsv"

# bash 3.2 は set -u の下で空配列を展開できないので、要素数で守る
if [ ${#pids[@]} -gt 0 ]; then
  for i in "${!pids[@]}"; do
    if ! wait "${pids[$i]}"; then echo "トレースに失敗: ${slugs[$i]}" >&2; failed=$((failed + 1)); fi
  done
fi
if [ "$failed" -gt 0 ]; then echo "失敗: $failed 品" >&2; exit 1; fi
