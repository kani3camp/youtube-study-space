#!/usr/bin/env -S uv run --script
# /// script
# requires-python = ">=3.10"
# dependencies = ["pillow", "vtracer"]
# ///
"""透過 PNG をメニュー用の SVG にトレースする。

アルファを二値化して縁のノイズを除き、余白を詰めて、絵の最大辺が枠の --scale 倍になるよう
正方形の中央に置いてから vtracer でトレースする。出力は viewBox 付きの 1024x1024 の SVG。

使い方: trace.py in.png out.svg [--preset mid] [--scale 0.85]
"""
import argparse
import io
import re

import vtracer
from PIL import Image, ImageFilter

PRESETS = {
    # filter_speckle, color_precision, layer_difference
    "standard": (8, 7, 10),
    "mid": (10, 7, 12),
    "light": (12, 6, 16),
    "detail": (16, 8, 6),
    "fine": (8, 8, 4),
}
SIZE = 1024


def prepare(src: str, scale: float) -> bytes:
    im = Image.open(src).convert("RGBA")
    # 半透明の縁を二値化し、小さな孤立ノイズをメディアンフィルタで消す
    alpha = im.getchannel("A").point(lambda v: 255 if v >= 128 else 0).filter(ImageFilter.MedianFilter(5))
    # 透明部分の色を消す（トレース時に縁へ色が混ざって黒い点になるのを防ぐ）
    rgb = Image.composite(im.convert("RGB"), Image.new("RGB", im.size, (0, 0, 0)), alpha)
    im = rgb.convert("RGBA")
    im.putalpha(alpha)
    bbox = alpha.getbbox()
    if bbox is None:
        raise SystemExit(f"{src}: 不透明な部分がありません")
    im = im.crop(bbox)
    side = int(max(im.size) / scale)
    canvas = Image.new("RGBA", (side, side), (0, 0, 0, 0))
    canvas.paste(im, ((side - im.width) // 2, (side - im.height) // 2))
    canvas = canvas.resize((SIZE, SIZE), Image.LANCZOS)
    canvas.putalpha(canvas.getchannel("A").point(lambda v: 255 if v >= 128 else 0))
    buf = io.BytesIO()
    canvas.save(buf, "PNG")
    return buf.getvalue()


def main() -> None:
    ap = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    ap.add_argument("src")
    ap.add_argument("dst")
    ap.add_argument("--preset", choices=PRESETS, default="mid")
    ap.add_argument("--scale", type=float, default=0.94, help="絵の最大辺が枠に占める割合（既定 0.94）")
    args = ap.parse_args()
    if not 0 < args.scale <= 1:
        raise SystemExit(f"--scale は 0 より大きく 1 以下で指定してください（絵の最大辺 ÷ 枠の一辺）: {args.scale}")

    fs, cp, ld = PRESETS[args.preset]
    svg = vtracer.Config(
        filter_speckle=fs, color_precision=cp, layer_difference=ld,
        corner_threshold=60, length_threshold=4.0, path_precision=1,
    ).convert_bytes(prepare(args.src, args.scale), "png")
    svg = re.sub(r"<!--.*?-->", "", svg, flags=re.S)
    svg = svg.replace(f'width="{SIZE}" height="{SIZE}">', f'viewBox="0 0 {SIZE} {SIZE}" width="{SIZE}" height="{SIZE}">', 1)
    with open(args.dst, "w", encoding="utf-8") as f:
        f.write(svg)
    print(f"{args.dst}: {len(svg) // 1024}KB, {svg.count('<path')} paths")


if __name__ == "__main__":
    main()
