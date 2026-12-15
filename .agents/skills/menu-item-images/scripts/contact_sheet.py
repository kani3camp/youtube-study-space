#!/usr/bin/env -S uv run --script
# /// script
# requires-python = ">=3.10"
# dependencies = ["pillow", "resvg-py"]
# ///
"""作業ディレクトリの svg/ を items.tsv の順に並べた一覧画像を作る（レビュー用）。

--with に既存アイテムの SVG を渡すと、先頭に同じ大きさの枠で並べるので、大きさの関係を比べられる。

使い方: contact_sheet.py <作業ディレクトリ> out.jpg [--with onigiri.svg pancakes.svg ...]
"""
import argparse
import os
import sys

from PIL import Image, ImageDraw, ImageFont

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
import svgutil  # noqa: E402

C = 200
COLS = 8
FONTS = ["/System/Library/Fonts/ヒラギノ角ゴシック W3.ttc", "/usr/share/fonts/opentype/noto/NotoSansCJK-Regular.ttc"]


def font():
    for f in FONTS:
        if os.path.exists(f):
            return ImageFont.truetype(f, 14)
    return ImageFont.load_default()


def main() -> None:
    ap = argparse.ArgumentParser()
    ap.add_argument("work")
    ap.add_argument("out")
    ap.add_argument("--with", dest="extra", nargs="*", default=[])
    args = ap.parse_args()

    cells = [(f, "（既存）" + os.path.splitext(os.path.basename(f))[0]) for f in args.extra]
    for line in open(os.path.join(args.work, "items.tsv"), encoding="utf-8").read().splitlines():
        p = line.split("\t")
        if len(p) >= 2 and os.path.exists(os.path.join(args.work, "svg", p[0] + ".svg")):
            cells.append((os.path.join(args.work, "svg", p[0] + ".svg"), p[1]))
    rows = (len(cells) + COLS - 1) // COLS
    sheet = Image.new("RGB", (C * COLS, C * rows), (240, 242, 248))
    d, ft = ImageDraw.Draw(sheet), font()
    for i, (f, label) in enumerate(cells):
        x, y = (i % COLS) * C + 6, (i // COLS) * C + 6
        d.rectangle([x, y, x + C - 12, y + C - 12], fill=(255, 255, 255))
        im = svgutil.render_square(svgutil.read(f), C - 40)
        sheet.paste(im, (x + 14, y + 4), im)
        d.text((x + 6, y + C - 32), label, fill=(80, 80, 80), font=ft)
    sheet.save(args.out, quality=88)
    print(args.out)


if __name__ == "__main__":
    main()
