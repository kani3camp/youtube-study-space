"""MyPageに同梱しているフォントファイルが記録どおりの状態であり、破損や改変がないかをオフラインで検査する。

目的: フォントの差し替えや分け方のミスで、一部の字だけ別の書体で出る・字幅や太さが変わる・余計なファイルまで読む、といった事故を防ぐ。
使われる場面: CI Frontend ワークフロー(.github/workflows/ci-frontend.yml)の mypage-check ジョブの「Validate local font rendering and integrity」ステップ。
失敗したとき: CI Frontend が失敗し、PRをマージできない。画面の文に新しい字を足したことが原因なら、
`python scripts/font_subsets.py` を実行して、作り直されたファイルをコミットする。
なくした場合: 同梱フォントの改変や破損、字の抜けが自動では見つからなくなる。ブラウザで実際の表示を見る font-qa.py とは別の検査(こちらはファイル自体の検査)。

補足: 実行の前に font-requirements.txt を導入する(fontTools が必要)。
"""

import hashlib
import io
import unicodedata
from concurrent.futures import ProcessPoolExecutor

from fontTools.ttLib import TTFont

import font_subsets as fs


# Viteはこれより小さいファイルをCSSへ埋め込む。CSPのfont-src 'self'は埋め込みを許さないため、読めなくなる。
VITE_INLINE_LIMIT = 4096


def preserved_tables_sha256(font):
    """gasp以外の全テーブルを含め、head.checkSumAdjustmentだけを正規化する。"""
    digest = hashlib.sha256()
    for tag in sorted(set(font.keys()) - {"GlyphOrder", "gasp"}):
        data = font.getTableData(tag)
        if tag == "head":
            data = data[:8] + bytes(4) + data[12:]
        digest.update(tag.encode("ascii"))
        digest.update(len(data).to_bytes(4, "big"))
        digest.update(data)
    return digest.hexdigest()


def check_sources(sources):
    """分ける前の書体が、登録した由来のままであること。"""
    assert [face["weight"] for face in sources["faces"]] == [400, 500, 700, 800]
    for face in sources["faces"]:
        path = fs.FONTS / face["woff2File"]
        data = path.read_bytes()
        assert len(data) == face["woff2Bytes"], path.name
        assert hashlib.sha256(data).hexdigest() == face["woff2SHA256"], path.name
        with TTFont(path, recalcTimestamp=False) as font:
            # 意味を解釈するアクセスで遅延再コンパイルが始まる前に、元のテーブルを読む。
            assert preserved_tables_sha256(font) == face["preservedTablesSHA256"], path.name
            assert font.flavor == "woff2", path.name
            assert font["gasp"].version == 1, path.name
            assert font["gasp"].gaspRange == {65535: 0x000A}, path.name
            assert len(font.getGlyphOrder()) == face["glyphs"], path.name
            assert font["OS/2"].usWeightClass == face["weight"], path.name
        print(f"{path.name}: smoothing v1/0x000A; original tables preserved")


def characters(codepoints):
    return " ".join(f"{chr(c)}(U+{c:04X})" for c in sorted(codepoints)[:20])


def check_ranges(available, manifest):
    """元の書体のどの字も、ちょうど1つの組が担当すること。結合文字だけは全部の組が担当する。"""
    marks = {c for c in available if unicodedata.category(chr(c)).startswith("M")}
    assert fs.parse_ranges(manifest["markUnicodeRange"]) == marks, "結合文字の範囲"
    seen = set(marks)
    for name, value in manifest["unicodeRanges"].items():
        codepoints = fs.parse_ranges(value)
        overlap = codepoints & seen
        assert not overlap, f"{name}: 範囲の重なり {characters(overlap)}"
        seen |= codepoints
        # 「e」と結合文字のように分けて書かれた字も、1文字の「é」と同じ形で出せること。
        parts = codepoints | marks
        separated = {
            c for c in available - parts
            if set(map(ord, unicodedata.normalize("NFD", chr(c)))) <= parts
        }
        assert not separated, f"{name}: 合成後の字が別の組にある {characters(separated)}"
    assert seen == available, f"担当の組がない字・元の書体にない字 {characters(seen ^ available)}"


def check_common(available, manifest):
    """決まった文だけの画面では common 以外を読まないこと。"""
    common = fs.parse_ranges(manifest["unicodeRanges"][fs.COMMON])
    missing = (fs.screen_text() & available) - common
    assert not missing, (
        f"画面の文の字が {fs.COMMON} にない: {characters(missing)}\n"
        "python scripts/font_subsets.py を実行し、作り直されたファイルをコミットする。"
    )
    # 最初に使える書体は空白を持つ面で決まり、行の基準の高さもその面から取られる。
    assert ord(" ") in common


def variation_glyphs(font, codepoints):
    return {
        (codepoint, selector): glyph
        for table in font["cmap"].tables
        if table.format == 14
        for selector, pairs in table.uvsDict.items()
        for codepoint, glyph in pairs
        if codepoint in codepoints
    }


def appearance(font, glyph):
    """見た目を決める輪郭と、横・縦の送り幅。"""
    coordinates, ends, flags = font["glyf"][glyph].getCoordinates(font["glyf"])[:3]
    return list(coordinates), list(ends), bytes(flags), font["hmtx"][glyph], font["vmtx"][glyph]


def name_records(font):
    return {
        (item.platformID, item.platEncID, item.langID, item.nameID, item.toBytes())
        for item in font["name"].names
    }


def check_subset(job):
    """1つの組のファイルが、元の書体の字形・字幅・太さ・滑らかさを保ち、決まった手順の結果と一致すること。"""
    source_path, path, codepoints, contents, record = job
    data = path.read_bytes()
    assert {"bytes": len(data), "sha256": hashlib.sha256(data).hexdigest()} == record, f"{path.name}: sources.jsonの記録"
    assert len(data) >= VITE_INLINE_LIMIT, f"{path.name}: ViteがCSSへ埋め込む大きさ"
    expected = TTFont(io.BytesIO(fs.build_subset(source_path, contents)))
    font = TTFont(io.BytesIO(data))
    assert font.flavor == "woff2", path.name
    assert set(font.keys()) == set(expected.keys()), f"{path.name}: テーブルの一覧"
    for tag in set(font.keys()) - {"GlyphOrder", "head"}:
        assert font.getTableData(tag) == expected.getTableData(tag), f"{path.name}: {tag}"

    source = TTFont(io.BytesIO(fs.source_sfnt(source_path)))
    glyphs, source_glyphs = font.getBestCmap(), source.getBestCmap()
    assert set(glyphs) == contents & set(source_glyphs), f"{path.name}: 入っている字"
    pairs = [(glyphs[c], source_glyphs[c]) for c in codepoints]
    variations, source_variations = (
        variation_glyphs(item, codepoints) for item in (font, source)
    )
    assert variations.keys() == source_variations.keys(), f"{path.name}: 異体字"
    pairs += [(variations[key], source_variations[key]) for key in variations]
    for glyph, source_glyph in pairs:
        assert appearance(font, glyph) == appearance(source, source_glyph), (path.name, source_glyph)
    for tag, fields in {
        "head": ("unitsPerEm", "xMin", "yMin", "xMax", "yMax", "macStyle"),
        "hhea": ("ascent", "descent", "lineGap"),
        "OS/2": ("usWeightClass", "sTypoAscender", "sTypoDescender", "sTypoLineGap",
                 "usWinAscent", "usWinDescent", "fsSelection"),
        "post": ("underlinePosition", "underlineThickness"),
        "gasp": ("version", "gaspRange"),
    }.items():
        for field in fields:
            assert getattr(font[tag], field) == getattr(source[tag], field), (path.name, tag, field)
    # 著作権表示・ライセンス・PostScript名。
    assert name_records(font) == name_records(source), f"{path.name}: name"
    return path.name


def check_fonts():
    sources = fs.read_json("sources.json")
    manifest = fs.read_json("subsets.json")
    check_sources(sources)
    with TTFont(fs.FONTS / sources["faces"][0]["woff2File"]) as font:
        available = set(font.getBestCmap())
    check_ranges(available, manifest)
    check_common(available, manifest)

    weights = [face["weight"] for face in sources["faces"]]
    assert (fs.FONTS / "fonts.css").read_text(encoding="utf-8") == fs.render_css(weights, manifest), "fonts.css"
    records = sources["subsetFiles"]
    contents, assigned = fs.file_codepoints(manifest), fs.css_codepoints(manifest)
    jobs = [
        (fs.FONTS / face["woff2File"], fs.SUBSETS / fs.subset_file(face["weight"], name),
         assigned[name], contents[name], records.get(fs.subset_file(face["weight"], name)))
        for face in sources["faces"]
        for name in contents
    ]
    expected = {job[1].name for job in jobs}
    assert records.keys() == expected == {path.name for path in fs.SUBSETS.iterdir()}, "ファイルの一覧"
    with ProcessPoolExecutor(max_workers=2) as executor:
        checked = list(executor.map(check_subset, jobs, chunksize=len(contents)))
    print(f"{len(checked)} subset files: every character once, outlines, metrics and smoothing preserved")


if __name__ == "__main__":
    check_fonts()
