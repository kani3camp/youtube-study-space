#!/usr/bin/env -S uv run --script
# /// script
# requires-python = ">=3.10"
# dependencies = ["pillow", "resvg-py"]
# ///
"""既存アイテムの SVG を、画像生成の参照用に 1024px 四方の透過 PNG へ描画する。

非正方形の SVG も、縦横比を保って中央に置いた正方形の PNG にする。

使い方: render_refs.py <出力ディレクトリ> pudding.svg pancakes.svg ...
"""
import os
import sys

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
import svgutil  # noqa: E402


def main() -> None:
    if len(sys.argv) < 3:
        raise SystemExit(__doc__)
    out = sys.argv[1]
    os.makedirs(out, exist_ok=True)
    for f in sys.argv[2:]:
        dst = os.path.join(out, os.path.splitext(os.path.basename(f))[0] + ".png")
        svgutil.render_square(svgutil.read(f), 1024).save(dst)
        print(dst)


if __name__ == "__main__":
    main()
