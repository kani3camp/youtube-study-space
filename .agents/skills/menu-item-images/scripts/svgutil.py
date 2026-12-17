"""メニュー画像スクリプト共通の SVG 読み取りと描画。

配信画面は SVG を正方形の枠へ object-fit: contain で表示する。ここでの描画もそれに合わせ、
非正方形の SVG は縦横比を保って枠に収め、中央に置く。
"""
import io
import re

import resvg_py
from PIL import Image

_ROOT = re.compile(r"<svg\b[^>]*>", re.S)
_NUM = r"[-+]?(?:\d+\.?\d*|\.\d+)(?:[eE][-+]?\d+)?"


def _root(svg: str) -> re.Match:
    m = _ROOT.search(svg)
    if not m:
        raise ValueError("<svg> 要素がありません")
    return m


def _attr(tag: str, name: str) -> str | None:
    m = re.search(rf'\s{name}\s*=\s*(["\'])(.*?)\1', tag, re.S)
    return m.group(2) if m else None


def set_root_attrs(svg: str, **attrs: str) -> str:
    """ルートの <svg> の属性を置き換える（なければ足す）。"""
    m = _root(svg)
    tag = m.group(0)
    for name in attrs:
        tag = re.sub(rf'\s{name}\s*=\s*(["\']).*?\1', "", tag, flags=re.S)
    end = "/>" if tag.endswith("/>") else ">"
    extra = "".join(f' {k}="{v}"' for k, v in attrs.items())
    tag = tag[: -len(end)].rstrip() + extra + end
    return svg[: m.start()] + tag + svg[m.end():]


def viewbox(svg: str) -> tuple[float, float, float, float]:
    """viewBox（カンマ区切りも可）を返す。なければ width / height から作る。"""
    tag = _root(svg).group(0)
    vb = _attr(tag, "viewBox")
    if vb:
        nums = [float(n) for n in re.findall(_NUM, vb)]
        if len(nums) == 4 and nums[2] > 0 and nums[3] > 0:
            return nums[0], nums[1], nums[2], nums[3]
        raise ValueError(f"viewBox を読めません: {vb!r}")
    w, h = _attr(tag, "width"), _attr(tag, "height")
    if w and h and re.fullmatch(rf"\s*{_NUM}(px)?\s*", w) and re.fullmatch(rf"\s*{_NUM}(px)?\s*", h):
        return 0.0, 0.0, float(re.match(_NUM, w.strip()).group(0)), float(re.match(_NUM, h.strip()).group(0))
    raise ValueError("viewBox も数値の width / height もありません")


def _render_raw(svg: str, width: int) -> Image.Image:
    return Image.open(io.BytesIO(bytes(resvg_py.svg_to_bytes(svg_string=svg, width=width)))).convert("RGBA")


def render_viewbox(svg: str, width: int) -> Image.Image:
    """viewBox の範囲がちょうど画像全体に対応するように描画する（座標換算用）。"""
    _, _, vw, vh = viewbox(svg)
    return _render_raw(set_root_attrs(svg, width=f"{vw:g}", height=f"{vh:g}"), width)


def render_square(svg: str, size: int) -> Image.Image:
    """配信画面と同じく、size 四方の枠へ縦横比を保って収め、中央に置いて描画する。"""
    im = _render_raw(svg, size * 2)
    im.thumbnail((size, size), Image.LANCZOS)
    canvas = Image.new("RGBA", (size, size), (0, 0, 0, 0))
    canvas.paste(im, ((size - im.width) // 2, (size - im.height) // 2))
    return canvas


def read(path: str) -> str:
    with open(path, encoding="utf-8") as f:
        return f.read()


def write(path: str, text: str) -> None:
    with open(path, "w", encoding="utf-8") as f:
        f.write(text)


def alpha_bbox(im: Image.Image, threshold: int = 20) -> tuple[int, int, int, int] | None:
    return im.getchannel("A").point(lambda v: 255 if v > threshold else 0).getbbox()


def check_scale(scale: float) -> float:
    if not 0 < scale <= 1:
        raise SystemExit(f"倍率は 0 より大きく 1 以下で指定してください（絵の最大辺 ÷ 枠の一辺）: {scale}")
    return scale
