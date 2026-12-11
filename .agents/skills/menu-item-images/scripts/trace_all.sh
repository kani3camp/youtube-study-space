#!/usr/bin/env bash
# items.tsv の倍率で、png/ の全品を svg/ にトレースする。
#
# 使い方: trace_all.sh <作業ディレクトリ> [プリセット]
#   プリセットは trace.py と同じ（standard / mid / light / fine、既定 mid）。
#   品ごとに設定を変えたいときは、あとから trace.py を個別に実行する。
set -euo pipefail

WORK=$(cd "${1:?作業ディレクトリを指定してください}" && pwd)
PRESET=${2:-mid}
HERE=$(cd "$(dirname "$0")" && pwd)
mkdir -p "$WORK/svg"

while IFS=$'\t' read -r slug ja cat desc scale; do
  [ -n "$slug" ] || continue
  if [ ! -f "$WORK/png/$slug.png" ]; then echo "PNG がありません: $slug" >&2; continue; fi
  while [ "$(jobs -rp | wc -l)" -ge 6 ]; do sleep 1; done
  "$HERE/trace.py" "$WORK/png/$slug.png" "$WORK/svg/$slug.svg" --preset "$PRESET" --scale "${scale:-0.94}" &
done < "$WORK/items.tsv"
wait
