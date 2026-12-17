#!/usr/bin/env -S uv run --script
# /// script
# requires-python = ">=3.10"
# dependencies = ["pillow", "resvg-py"]
# ///
"""SVG を正方形の枠に描いたとき、絵が枠に対してどのくらいの大きさかを測る。

max は絵の最大辺 ÷ 枠の一辺で、trace.py / resize.py の --scale と同じ尺度。
非正方形の SVG は、配信画面と同じく縦横比を保って枠に収めた状態で測る。

使い方: measure.py a.svg b.svg ...
"""
import os
import sys

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
import svgutil  # noqa: E402

R = 512


def main() -> None:
    if len(sys.argv) < 2:
        raise SystemExit(__doc__)
    for f in sorted(sys.argv[1:]):
        name = os.path.splitext(os.path.basename(f))[0]
        bbox = svgutil.alpha_bbox(svgutil.render_square(svgutil.read(f), R))
        if bbox is None:
            print(f"{name}: 空")
            continue
        w, h = (bbox[2] - bbox[0]) / R, (bbox[3] - bbox[1]) / R
        print(f"{name:24s} max={max(w, h):.2f} w={w:.2f} h={h:.2f} {os.path.getsize(f) // 1024}KB")


if __name__ == "__main__":
    main()
