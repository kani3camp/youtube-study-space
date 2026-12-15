#!/usr/bin/env -S uv run --script
# /// script
# requires-python = ">=3.10"
# dependencies = ["pillow", "resvg-py"]
# ///
"""トレースで模様や陰影が消えた品を探す。

items.tsv の各品について、png/ の元画像と svg/ のトレース結果を、絵の外接枠で切り抜いて
同じ大きさにそろえ、色の差が大きい画素の割合を出す。割合の大きい順に表示し、上位の品を
元画像とトレース結果を左右に並べた画像にする。数値は目安で、最終判断は画像を見て行う
（似た色の模様が消える、陰影が平らになる、といった崩れは割合が大きくなりやすい）。

使い方: check_trace.py <作業ディレクトリ> [out.jpg] [--top 10]
"""
import argparse
import os
import sys

from PIL import Image, ImageChops

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
import svgutil  # noqa: E402

S = 256
THRESHOLD = 40


def normalize(im: Image.Image, size: int = S) -> Image.Image:
    im = im.convert("RGBA")
    bbox = im.getchannel("A").point(lambda v: 255 if v >= 128 else 0).getbbox()
    if bbox is None:
        return Image.new("RGB", (size, size), (255, 255, 255))
    im = im.crop(bbox)
    bg = Image.new("RGBA", im.size, (255, 255, 255, 255))
    bg.alpha_composite(im)
    return bg.convert("RGB").resize((size, size), Image.LANCZOS)


def main() -> None:
    ap = argparse.ArgumentParser()
    ap.add_argument("work")
    ap.add_argument("out", nargs="?")
    ap.add_argument("--top", type=int, default=10)
    args = ap.parse_args()

    results = []
    for line in open(os.path.join(args.work, "items.tsv"), encoding="utf-8").read().splitlines():
        slug = line.split("\t")[0]
        png, svg = os.path.join(args.work, "png", slug + ".png"), os.path.join(args.work, "svg", slug + ".svg")
        if not slug or not (os.path.exists(png) and os.path.exists(svg)):
            continue
        a = normalize(Image.open(png))
        b = normalize(svgutil.render_square(svgutil.read(svg), 768))
        hist = ImageChops.difference(a, b).convert("L").histogram()
        ratio = sum(hist[THRESHOLD + 1:]) / (S * S)
        results.append((ratio, slug, png, svg))
    results.sort(reverse=True)
    for ratio, slug, _, svg in results:
        print(f"{slug:24s} 差の大きい画素 {ratio:6.1%}  {os.path.getsize(svg) // 1024}KB")

    if args.out and results:
        top = results[: args.top]
        cols = 5
        C = 220
        rows = (len(top) + cols - 1) // cols
        sheet = Image.new("RGB", (C * 2 * cols, C * rows), (255, 255, 255))
        for i, (_, _, png, svg) in enumerate(top):
            x, y = (i % cols) * 2 * C, (i // cols) * C
            sheet.paste(normalize(Image.open(png), C - 10), (x + 5, y + 5))
            sheet.paste(normalize(svgutil.render_square(svgutil.read(svg), 768), C - 10), (x + C + 5, y + 5))
        sheet.save(args.out, quality=88)
        print(f"{args.out}: 上位 {len(top)} 品（各組の左が元画像、右がトレース結果）")


if __name__ == "__main__":
    main()
