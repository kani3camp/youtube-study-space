#!/usr/bin/env -S uv run --script
# /// script
# requires-python = ">=3.10"
# dependencies = ["pillow", "resvg-py"]
# ///
"""SVG の viewBox を張り直して、絵の最大辺が枠の SCALE 倍になるようにする。

パスには触らないので、トレースし直さずに大きさだけを変えられる。絵の中心を枠の中心に合わせる。

使い方: resize.py in.svg out.svg 0.70
"""
import io
import re
import sys

import resvg_py
from PIL import Image

R = 1024


def main() -> None:
    if len(sys.argv) != 4:
        raise SystemExit(__doc__)
    src, dst, scale = sys.argv[1], sys.argv[2], float(sys.argv[3])
    svg = open(src).read()
    m = re.search(r'viewBox="([-\d. ]+)"', svg)
    if not m:
        raise SystemExit(f"{src}: viewBox がありません")
    vx, vy, vw, vh = map(float, m.group(1).split())
    png = resvg_py.svg_to_bytes(svg_string=svg, width=R, height=R)
    bbox = Image.open(io.BytesIO(bytes(png))).getchannel("A").point(lambda v: 255 if v > 20 else 0).getbbox()
    x0, y0, x1, y1 = (vx + bbox[0] / R * vw, vy + bbox[1] / R * vh, vx + bbox[2] / R * vw, vy + bbox[3] / R * vh)
    side = max(x1 - x0, y1 - y0) / scale
    cx, cy = (x0 + x1) / 2, (y0 + y1) / 2
    svg = svg.replace(m.group(0), f'viewBox="{cx - side / 2:.1f} {cy - side / 2:.1f} {side:.1f} {side:.1f}"', 1)
    with open(dst, "w") as f:
        f.write(svg)
    print(f"{dst}: scale {scale}")


if __name__ == "__main__":
    main()
