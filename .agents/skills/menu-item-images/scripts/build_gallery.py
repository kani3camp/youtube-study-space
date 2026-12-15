#!/usr/bin/env -S uv run --script
# /// script
# requires-python = ">=3.10"
# ///
"""作業ディレクトリの svg/ を、人がブラウザで確認するためのギャラリー HTML にする。

分類ごとの一覧に加え、配信画面（youtube-monitor/src/components/MenuBox.tsx）と同じ 76px の並びを表示する。
--old に既存アイテムの SVG を置いたディレクトリを渡すと、76px の並びに既存品を混ぜて
大きさや画風の差を確かめられる。HTML は作業ディレクトリに置き、SVG は相対パスで参照する。

使い方: build_gallery.py <作業ディレクトリ> [--old 既存SVGのディレクトリ] [--title タイトル]
"""
import argparse
import html
import json
import os
from pathlib import Path
import re
import tempfile
from urllib.parse import quote

TEMPLATE = """<!DOCTYPE html>
<html lang="ja"><head><meta charset="utf-8"><title>__TITLE__</title>
<style>
:root{--bg:#f6f5f2;--card:#fff;--text:#222;--muted:#777;--line:#e3e1dc}
body.dark{--bg:#1e1e1e;--card:#2b2b2b;--text:#eee;--muted:#aaa;--line:#3a3a3a}
*{box-sizing:border-box}
body{margin:0;padding:28px 32px 60px;background:var(--bg);color:var(--text);font-family:'Hiragino Maru Gothic ProN','Noto Sans JP',sans-serif}
h1{font-size:22px;margin:0 0 6px}h2{font-size:16px;margin:32px 0 12px}
.toolbar{display:flex;flex-wrap:wrap;gap:18px;align-items:center;margin:16px 0 4px;font-size:14px;position:sticky;top:0;background:var(--bg);padding:8px 0;z-index:1}
.toolbar label{display:flex;gap:6px;align-items:center;cursor:pointer}
.grid{display:grid;grid-template-columns:repeat(auto-fill,minmax(var(--size,180px),1fr));gap:12px}
.card{background:var(--card);border:1px solid var(--line);border-radius:12px;padding:10px;text-align:center}
.stage{aspect-ratio:1;border-radius:8px}.stage img{width:100%;height:100%;object-fit:contain}
body.checker .stage{background:repeating-conic-gradient(#ddd 0 25%,#fff 0 50%) 0 0/20px 20px}
body.dark.checker .stage{background:repeating-conic-gradient(#333 0 25%,#444 0 50%) 0 0/20px 20px}
.name{font-weight:700;margin-top:8px;font-size:14px}.meta{color:var(--muted);font-size:11px;margin-top:2px}
.monitor{background:rgba(30,30,30,.9);border-radius:12px;padding:18px 20px;display:flex;flex-wrap:wrap;gap:18px 20px}
.monitor .item{width:96px;text-align:center;color:#fff;font-size:12px}
.monitor .icon{width:76px;height:76px;margin:0 auto 4px}.monitor .icon img{width:100%;height:100%;object-fit:contain}
.monitor .item.old .label{color:#aaa}
</style></head><body>
<h1>__TITLE__</h1>
<div class="toolbar">
<label><input type="checkbox" id="dark"> 暗い背景</label>
<label><input type="checkbox" id="checker"> 透過をチェック柄で確認</label>
<label>大きさ <input type="range" id="size" min="100" max="400" value="180"> <span id="sizeVal">180px</span></label>
<label><input type="checkbox" id="mixOld" checked> 76px の並びに既存品を混ぜる</label>
</div>
<div id="sections"></div>
<h2>配信画面と同じ 76px</h2>
<div class="monitor" id="monitor"></div>
<script type="application/json" id="data">__DATA__</script>
<script>
const DATA = JSON.parse(document.getElementById('data').textContent);
const ROWS = DATA.rows;
const sec = document.getElementById('sections');
function append(parent, tag, className, text) {
  const node = document.createElement(tag);
  if (className) node.className = className;
  if (text !== undefined) node.textContent = text;
  parent.appendChild(node);
  return node;
}
function image(src, alt) {
  const img = document.createElement('img');
  img.setAttribute('src', src);
  img.setAttribute('alt', alt);
  return img;
}
[...new Set(ROWS.map(r => r.cat))].forEach((cat, i) => {
  const rs = ROWS.filter(r => r.cat === cat);
  append(sec, 'h2', '', `${cat}（${rs.length}）`);
  const grid = append(sec, 'div', 'grid');
  grid.id = 'g' + i;
  rs.forEach(r => {
    const card = append(grid, 'div', 'card');
    const stage = append(card, 'div', 'stage');
    const img = image(r.file, r.ja);
    img.setAttribute('loading', 'lazy');
    stage.appendChild(img);
    append(card, 'div', 'name', r.ja);
    append(card, 'div', 'meta', `${r.slug}.svg ・ ${r.kb}KB`);
  });
});
function renderMonitor() {
  const m = document.getElementById('monitor');
  m.replaceChildren();
  const items = document.getElementById('mixOld').checked ? DATA.monitor.mixed : DATA.monitor.only;
  items.forEach(x => {
    const item = append(m, 'div', x.old ? 'item old' : 'item');
    const icon = append(item, 'div', 'icon');
    icon.appendChild(image(x.file, x.ja));
    append(item, 'div', 'label', (x.old ? '（既存）' : '') + x.ja);
  });
}
renderMonitor();
document.getElementById('mixOld').onchange = renderMonitor;
document.getElementById('dark').onchange = e => document.body.classList.toggle('dark', e.target.checked);
document.getElementById('checker').onchange = e => document.body.classList.toggle('checker', e.target.checked);
const size = document.getElementById('size');
size.oninput = () => { document.body.style.setProperty('--size', size.value + 'px'); document.getElementById('sizeVal').textContent = size.value + 'px'; };
</script></body></html>
"""


def safe_json_for_html(value) -> str:
    """JSON を HTML の <script> 内に安全に埋め込める形にする。"""
    return (
        json.dumps(value, ensure_ascii=False)
        .replace("&", "\\u0026")
        .replace("<", "\\u003c")
        .replace(">", "\\u003e")
        .replace("\u2028", "\\u2028")
        .replace("\u2029", "\\u2029")
    )


def to_url_path(path: str) -> str:
    """相対ファイルパスを、各セグメントを URL エンコードした src 用パスにする。"""
    normalized = path.replace(os.sep, "/")
    if os.altsep:
        normalized = normalized.replace(os.altsep, "/")
    return "/".join(
        segment if segment == ".." else quote(segment, safe="")
        for segment in normalized.split("/")
    )


def build_monitor_items(rows, old):
    only = [dict(file=r["file"], ja=r["ja"], old=False) for r in rows]
    if not old:
        return only, [dict(x) for x in only]

    mixed = []
    old_index = 0
    for index, item in enumerate(only):
        mixed.append(dict(item))
        if index % 5 == 4 or index == len(only) - 1:
            existing = old[old_index % len(old)]
            mixed.append(dict(file=existing["file"], ja=existing["name"], old=True))
            old_index += 1
    return only, mixed


def render_page(rows, old, title) -> str:
    only, mixed = build_monitor_items(rows, old)
    data = safe_json_for_html(
        {
            "rows": rows,
            "monitor": {"only": only, "mixed": mixed},
        }
    )
    replacements = {
        "TITLE": html.escape(title, quote=True),
        "DATA": data,
    }
    return re.sub(
        r"__(TITLE|DATA)__",
        lambda match: replacements[match.group(1)],
        TEMPLATE,
    )


def resolve_svg_within(path: Path, base_dir_resolved: Path) -> Path | None:
    """path が base_dir_resolved 配下の実在する .svg ファイルなら実パスを返す。

    対象ディレクトリ外を指すシンボリックリンク、壊れたリンク、ループするリンク、
    ディレクトリや .svg 以外へのリンクは None を返す。
    """
    try:
        resolved = path.resolve(strict=True)
    except (OSError, RuntimeError):
        return None
    if not resolved.is_file() or resolved.suffix.lower() != ".svg":
        return None
    if not resolved.is_relative_to(base_dir_resolved):
        return None
    return resolved


def write_gallery_file(out: Path, content: str) -> Path:
    """gallery.html を一時ファイル経由で通常ファイルとして安全に置き換える。

    既存の gallery.html がシンボリックリンクであってもリンク先を上書きせず、
    out 自体を通常ファイルへ差し替える。
    """
    tmp_path: Path | None = None
    try:
        with tempfile.NamedTemporaryFile(
            mode="w",
            encoding="utf-8",
            dir=out.parent,
            prefix=f".{out.name}.",
            suffix=".tmp",
            delete=False,
        ) as f:
            tmp_path = Path(f.name)
            f.write(content)
        os.replace(tmp_path, out)
        tmp_path = None
    finally:
        if tmp_path is not None:
            tmp_path.unlink(missing_ok=True)
    return out.resolve(strict=True)


def main() -> None:
    ap = argparse.ArgumentParser()
    ap.add_argument("work")
    ap.add_argument("--old")
    ap.add_argument("--title", default="メニュー候補")
    args = ap.parse_args()

    work_dir = Path(args.work)
    out_dir_resolved = work_dir.resolve(strict=True)
    out = out_dir_resolved / "gallery.html"
    svg_dir = work_dir / "svg"
    svg_dir_resolved = svg_dir.resolve(strict=True) if svg_dir.is_dir() else None

    rows = []
    with (work_dir / "items.tsv").open(encoding="utf-8") as f:
        lines = f.read().splitlines()
    if svg_dir_resolved is not None:
        for line in lines:
            p = line.split("\t")
            if len(p) < 3 or not p[0]:
                continue
            svg = svg_dir / f"{p[0]}.svg"
            resolved = resolve_svg_within(svg, svg_dir_resolved)
            if resolved is not None:
                rows.append(dict(
                    file=to_url_path(os.path.relpath(resolved, out_dir_resolved)),
                    slug=p[0],
                    ja=p[1],
                    cat=p[2],
                    kb=resolved.stat().st_size // 1024,
                ))
    old = []
    if args.old:
        old_dir = Path(args.old)
        if old_dir.is_dir():
            old_dir_resolved = old_dir.resolve(strict=True)
            for f in sorted(old_dir.iterdir(), key=lambda p: p.name):
                if f.suffix != ".svg":
                    continue
                resolved = resolve_svg_within(f, old_dir_resolved)
                if resolved is None:
                    continue
                old.append(dict(
                    file=to_url_path(os.path.relpath(resolved, out_dir_resolved)),
                    name=f.stem,
                ))
    page = render_page(rows, old, args.title)
    out_resolved = write_gallery_file(out, page)
    print(f"{out_resolved}: {len(rows)} 品")


if __name__ == "__main__":
    main()
