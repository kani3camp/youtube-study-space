#!/usr/bin/env -S uv run --script
# /// script
# requires-python = ">=3.10"
# dependencies = ["pillow", "resvg-py"]
# ///
"""SVG の viewBox を張り直して、絵の最大辺が枠の SCALE 倍になるようにする。

パスには触らないので、トレースし直さずに大きさだけを変えられる。絵の中心を枠の中心に合わせる。
出力は正方形の viewBox と、同じ値の width / height を持つ（非正方形の SVG も正方形にする）。

使い方: resize.py in.svg out.svg 0.70
"""
import os
import sys

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
import svgutil  # noqa: E402

R = 1024


def main() -> None:
    if len(sys.argv) != 4:
        raise SystemExit(__doc__)
    src, dst = sys.argv[1], sys.argv[2]
    scale = svgutil.check_scale(float(sys.argv[3]))
    svg = svgutil.read(src)
    try:
        vx, vy, vw, vh = svgutil.viewbox(svg)
    except ValueError as e:
        raise SystemExit(f"{src}: {e}")
    im = svgutil.render_viewbox(svg, R)
    bbox = svgutil.alpha_bbox(im)
    if bbox is None:
        raise SystemExit(f"{src}: 描画しても何も見えません")
    # 画素座標 -> viewBox 座標（render_viewbox は viewBox を画像全体に対応させる）
    sx, sy = vw / im.width, vh / im.height
    x0, y0, x1, y1 = vx + bbox[0] * sx, vy + bbox[1] * sy, vx + bbox[2] * sx, vy + bbox[3] * sy
    side = max(x1 - x0, y1 - y0) / scale
    cx, cy = (x0 + x1) / 2, (y0 + y1) / 2
    svg = svgutil.set_root_attrs(svg, viewBox=f"{cx - side / 2:.1f} {cy - side / 2:.1f} {side:.1f} {side:.1f}", width=str(R), height=str(R))
    svgutil.write(dst, svg)
    print(f"{dst}: scale {scale}")


if __name__ == "__main__":
    main()
