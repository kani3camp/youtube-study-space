#!/usr/bin/env -S uv run --script
# /// script
# requires-python = ">=3.10"
# ///
"""作業ディレクトリの svg/ を、人がブラウザで確認するためのギャラリー HTML にする。

分類ごとの一覧に加え、配信画面と同じ 80px の並びを表示する。--old に既存アイテムの SVG を
置いたディレクトリを渡すと、80px の並びに既存品を混ぜて大きさや画風の差を確かめられる。
HTML は作業ディレクトリに置き、SVG は相対パスで参照する。

使い方: build_gallery.py <作業ディレクトリ> [--old 既存SVGのディレクトリ] [--title タイトル]
"""
import argparse
import glob
import html
import json
import os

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
.monitor .icon{width:80px;height:80px;margin:0 auto 4px}.monitor .icon img{width:100%;height:100%;object-fit:contain}
.monitor .item.old .label{color:#aaa}
</style></head><body>
<h1>__TITLE__</h1>
<div class="toolbar">
<label><input type="checkbox" id="dark"> 暗い背景</label>
<label><input type="checkbox" id="checker"> 透過をチェック柄で確認</label>
<label>大きさ <input type="range" id="size" min="100" max="400" value="180"> <span id="sizeVal">180px</span></label>
<label><input type="checkbox" id="mixOld" checked> 80px の並びに既存品を混ぜる</label>
</div>
<div id="sections"></div>
<h2>配信画面と同じ 80px</h2>
<div class="monitor" id="monitor"></div>
<script>
const ROWS = __ROWS__, OLD = __OLD__;
const sec = document.getElementById('sections');
[...new Set(ROWS.map(r => r.cat))].forEach((cat, i) => {
  const rs = ROWS.filter(r => r.cat === cat);
  sec.insertAdjacentHTML('beforeend', `<h2>${cat}（${rs.length}）</h2><div class="grid" id="g${i}"></div>`);
  rs.forEach(r => document.getElementById('g' + i).insertAdjacentHTML('beforeend',
    `<div class="card"><div class="stage"><img src="${r.file}" alt="${r.ja}" loading="lazy"></div><div class="name">${r.ja}</div><div class="meta">${r.slug}.svg ・ ${r.kb}KB</div></div>`));
});
function renderMonitor() {
  const m = document.getElementById('monitor'); m.innerHTML = '';
  let list = ROWS.map(r => ({src: r.file, ja: r.ja, old: false}));
  if (document.getElementById('mixOld').checked && OLD.length) {
    const out = []; list.forEach((x, i) => { out.push(x); if (i % 5 === 4) { const o = OLD[((i / 5) | 0) % OLD.length]; out.push({src: o.file, ja: o.name, old: true}); } }); list = out;
  }
  list.forEach(x => m.insertAdjacentHTML('beforeend', `<div class="item ${x.old ? 'old' : ''}"><div class="icon"><img src="${x.src}" alt="${x.ja}"></div><div class="label">${x.old ? '（既存）' : ''}${x.ja}</div></div>`));
}
renderMonitor();
document.getElementById('mixOld').onchange = renderMonitor;
document.getElementById('dark').onchange = e => document.body.classList.toggle('dark', e.target.checked);
document.getElementById('checker').onchange = e => document.body.classList.toggle('checker', e.target.checked);
const size = document.getElementById('size');
size.oninput = () => { document.body.style.setProperty('--size', size.value + 'px'); document.getElementById('sizeVal').textContent = size.value + 'px'; };
</script></body></html>
"""


def main() -> None:
    ap = argparse.ArgumentParser()
    ap.add_argument("work")
    ap.add_argument("--old")
    ap.add_argument("--title", default="メニュー候補")
    args = ap.parse_args()

    out = os.path.join(args.work, "gallery.html")
    rows = []
    for line in open(os.path.join(args.work, "items.tsv"), encoding="utf-8").read().splitlines():
        p = line.split("\t")
        svg = os.path.join(args.work, "svg", p[0] + ".svg")
        if len(p) >= 3 and os.path.exists(svg):
            rows.append(dict(file=f"svg/{p[0]}.svg", slug=p[0], ja=html.escape(p[1]), cat=html.escape(p[2]), kb=os.path.getsize(svg) // 1024))
    old = []
    if args.old:
        for f in sorted(glob.glob(os.path.join(args.old, "*.svg"))):
            old.append(dict(file=os.path.relpath(f, args.work), name=os.path.splitext(os.path.basename(f))[0]))
    page = TEMPLATE.replace("__TITLE__", html.escape(args.title)).replace("__ROWS__", json.dumps(rows, ensure_ascii=False)).replace("__OLD__", json.dumps(old, ensure_ascii=False))
    with open(out, "w", encoding="utf-8") as f:
        f.write(page)
    print(f"{out}: {len(rows)} 品")


if __name__ == "__main__":
    main()
