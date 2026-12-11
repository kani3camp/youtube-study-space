#!/usr/bin/env -S uv run --script
# /// script
# requires-python = ">=3.10"
# dependencies = ["pillow", "resvg-py"]
# ///
"""SVG を正方形の枠に描いたとき、絵が枠に対してどのくらいの大きさかを測る。

max は絵の最大辺 ÷ 枠の一辺で、trace.py / resize.py の --scale と同じ尺度。

使い方: measure.py a.svg b.svg ...
"""
import io
import os
import sys

import resvg_py
from PIL import Image

R = 512


def main() -> None:
    if len(sys.argv) < 2:
        raise SystemExit(__doc__)
    for f in sorted(sys.argv[1:]):
        im = Image.open(io.BytesIO(bytes(resvg_py.svg_to_bytes(svg_path=f, width=R, height=R)))).convert("RGBA")
        if im.size != (R, R):  # 正方形でない SVG は contain で枠に収める
            im.thumbnail((R, R))
            c = Image.new("RGBA", (R, R))
            c.paste(im, ((R - im.width) // 2, (R - im.height) // 2))
            im = c
        bbox = im.getchannel("A").point(lambda v: 255 if v > 20 else 0).getbbox()
        if bbox is None:
            print(f"{os.path.basename(f)}: 空")
            continue
        w, h = (bbox[2] - bbox[0]) / R, (bbox[3] - bbox[1]) / R
        kb = os.path.getsize(f) // 1024
        print(f"{os.path.splitext(os.path.basename(f))[0]:24s} max={max(w, h):.2f} w={w:.2f} h={h:.2f} {kb}KB")


if __name__ == "__main__":
    main()
