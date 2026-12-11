#!/usr/bin/env -S uv run --script
# /// script
# requires-python = ">=3.10"
# dependencies = ["resvg-py"]
# ///
"""既存アイテムの SVG を、画像生成の参照用に 1024px の透過 PNG へ描画する。

使い方: render_refs.py <出力ディレクトリ> pudding.svg pancakes.svg ...
"""
import os
import sys

import resvg_py


def main() -> None:
    if len(sys.argv) < 3:
        raise SystemExit(__doc__)
    out = sys.argv[1]
    os.makedirs(out, exist_ok=True)
    for f in sys.argv[2:]:
        dst = os.path.join(out, os.path.splitext(os.path.basename(f))[0] + ".png")
        with open(dst, "wb") as fp:
            fp.write(bytes(resvg_py.svg_to_bytes(svg_path=f, width=1024, height=1024)))
        print(dst)


if __name__ == "__main__":
    main()
