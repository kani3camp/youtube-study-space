#!/usr/bin/env -S uv run --script
# /// script
# requires-python = ">=3.10"
# dependencies = ["pillow", "resvg-py"]
# ///
"""生成方法ごとのベンチマーク結果を、同じ枠で並べた比較画像にする。

<ベンチマークディレクトリ>/<方法名>/svg/<slug>.svg（または <方法名>/<slug>.svg）を、
references/benchmark.tsv の品の順に 1 方法 1 行で並べる。--ref に既存品の SVG を渡すと、
先頭行に並べて画風を比べられる。各マスには SVG のサイズを、行の端には合計を書く。
SVG がない品は空欄にする（その方法で作れなかったことが分かるように）。

使い方: compare_methods.py <ベンチマークディレクトリ> out.jpg [--ref pudding.svg pancakes.svg ...]
"""
import argparse
import io
import os

import resvg_py
from PIL import Image, ImageDraw, ImageFont

C = 220
LABEL_W = 180
FONTS = ["/System/Library/Fonts/ヒラギノ角ゴシック W3.ttc", "/usr/share/fonts/opentype/noto/NotoSansCJK-Regular.ttc"]
BENCH = os.path.join(os.path.dirname(os.path.abspath(__file__)), "..", "references", "benchmark.tsv")


def font(size: int):
    for f in FONTS:
        if os.path.exists(f):
            return ImageFont.truetype(f, size)
    return ImageFont.load_default()


def render(path: str, size: int) -> Image.Image:
    return Image.open(io.BytesIO(bytes(resvg_py.svg_to_bytes(svg_path=path, width=size, height=size)))).convert("RGBA")


def main() -> None:
    ap = argparse.ArgumentParser()
    ap.add_argument("bench")
    ap.add_argument("out")
    ap.add_argument("--ref", nargs="*", default=[])
    args = ap.parse_args()

    items = [l.rstrip("\n").split("\t")[:2] for l in open(BENCH, encoding="utf-8") if l.strip()]
    methods = sorted(d for d in os.listdir(args.bench) if os.path.isdir(os.path.join(args.bench, d)))
    rows = ([("（既存品）", [(f, os.path.basename(f)) for f in args.ref])] if args.ref else [])
    for m in methods:
        cells = []
        for slug, _ in items:
            cand = [os.path.join(args.bench, m, "svg", slug + ".svg"), os.path.join(args.bench, m, slug + ".svg")]
            cells.append((next((c for c in cand if os.path.exists(c)), None), slug))
        rows.append((m, cells))

    cols = max(len(items), len(args.ref))
    sheet = Image.new("RGB", (LABEL_W + C * cols, 36 + C * len(rows)), (240, 242, 248))
    d, f14, f12 = ImageDraw.Draw(sheet), font(14), font(12)
    for j, (_, ja) in enumerate(items):
        d.text((LABEL_W + j * C + 8, 10), ja, fill=(60, 60, 60), font=f14)
    for i, (name, cells) in enumerate(rows):
        y = 36 + i * C
        total = 0
        for j, (path, _) in enumerate(cells):
            x = LABEL_W + j * C
            d.rectangle([x + 6, y + 6, x + C - 6, y + C - 6], fill=(255, 255, 255))
            if path is None:
                d.text((x + 14, y + C // 2), "なし", fill=(200, 80, 80), font=f14)
                continue
            im = render(path, C - 44)
            sheet.paste(im, (x + 22, y + 10), im)
            kb = os.path.getsize(path) // 1024
            total += kb
            d.text((x + 12, y + C - 26), f"{kb}KB", fill=(120, 120, 120), font=f12)
        d.text((10, y + C // 2 - 16), name, fill=(40, 40, 40), font=f14)
        if name != "（既存品）":
            d.text((10, y + C // 2 + 6), f"計 {total}KB", fill=(120, 120, 120), font=f12)
    sheet.save(args.out, quality=88)
    print(args.out)


if __name__ == "__main__":
    main()
