"""元のM PLUS Rounded 1c(太さごとのWOFF2)を、画面に要る分だけ読めるように文字の組ごとのファイルへ分ける。

目的: 書体の見た目を変えずに、最初に読む文字データを小さくする。
使われる場面: 開発者が手元で `python scripts/font_subsets.py` を実行する。画面の文に「よく使う文字」にない字を足して
check-fonts.py が失敗したときも、これを実行すると足りない字を common へ移して作り直す。check-fonts.py は同じ関数で照合する。
失敗したとき: 分けたファイルが作り直されない。CIには直接影響しない。
なくした場合: 分けたファイルを作り直せず、check-fonts.py も動かない。

入力: src/assets/fonts/ の元のWOFF2・subsets.json(どの字をどの組に入れるか)・画面のソース。
出力: 同じフォルダの subsets/*.woff2・fonts.css・subsets.json・sources.json の subsetFiles。同じ入力からは同じ結果になる。
"""

import hashlib
import io
import json
import re
import unicodedata
from concurrent.futures import ProcessPoolExecutor
from functools import lru_cache
from pathlib import Path

from fontTools import subset
from fontTools.ttLib import TTFont


ROOT = Path(__file__).resolve().parents[1]
FONTS = ROOT / "src/assets/fonts"
SUBSETS = FONTS / "subsets"
COMMON = "common"
# 日時の整形などで、ソースに書かれずに画面へ出る字。
RUNTIME_TEXT = "0123456789年月日時分秒曜火水木金土午前後"
# AndroidやLinuxのブラウザ(FreeType)は、同じファイルにある次の字の形から線をそろえる高さを決める。
# 欠けると同じ字形でも横線の濃さや位置が変わるため、その字を担当しない組のファイルにも入れる。
# FreeTypeの src/autofit の afblue.dat(CJK・LATIN・GREEK・CYRILLIC・HEBREW)と afscript.h にある字。元の書体にない字は無視される。
HINT_KANJI = "个为主些人他以们你來個們军到同和囗因地大它对對就已席想意愿我既时星是時景會有来民為照现現理生用田當看着置者能自舰著裡要說说軍过还这进這進過道還那配里開雷露面顾齊"
HINT_LETTERS = "0CEHLOQSTUZbcdefghijknopqrsuvxyz²³¹ʰʲʳʸˢˣΒΓΔΕΖΘΞΟΩαβγδεζηθιλμξοπρστφχψωБВЕЗОПСШЭезнопрсуфхшבדהחטךכםןסףץצקᴱᴴᴸᴼᵀᵁᵇᵈᵉᵍᵏᵒᵖᵢᵣᵤᵥᵦᵧᵨᵩᶜᶠᶻ⁰ⁱ⁵⁷₀₁₂₃₅₇₈ₐₑₒₓₕₖₗₙₚₛⱼ"


def parse_ranges(value):
    codepoints = set()
    for part in value.split(", "):
        first, _, last = part.removeprefix("U+").partition("-")
        codepoints.update(range(int(first, 16), int(last or first, 16) + 1))
    return codepoints


def format_ranges(codepoints):
    ranges = []
    for codepoint in sorted(codepoints):
        if ranges and ranges[-1][1] == codepoint - 1:
            ranges[-1][1] = codepoint
        else:
            ranges.append([codepoint, codepoint])
    return ", ".join(f"U+{a:X}" if a == b else f"U+{a:X}-{b:X}" for a, b in ranges)


def is_mark(codepoint):
    return unicodedata.category(chr(codepoint)).startswith("M")


def families(paths):
    """同じ組に置く字の集まりを、書体の規則から求める。別のファイルに分かれると、字間や合成した形が変わる。

    「ά」と「α」のような合成前後の字、「fi」のように1つの字形になる字、字間を調整する字どうしをまとめる。
    結合文字は全部の組に入るので含めない。
    """
    links = []
    for path in paths:
        with TTFont(path) as font:
            characters = {}
            for codepoint, glyph in font.getBestCmap().items():
                characters.setdefault(glyph, set()).add(codepoint)
                links.append({codepoint, *map(ord, unicodedata.normalize("NFD", chr(codepoint)))})
            for lookup in font["GSUB"].table.LookupList.Lookup:
                for table in lookup.SubTable if lookup.LookupType == 4 else ():
                    for first, ligatures in table.ligatures.items():
                        for ligature in ligatures:
                            glyphs = (first, *ligature.Component, ligature.LigGlyph)
                            links.append(set().union(*(characters.get(g, set()) for g in glyphs)))
            for lookup in font["GPOS"].table.LookupList.Lookup:
                for table in lookup.SubTable if lookup.LookupType == 2 else ():
                    assert table.Format == 1, "字ごとの字間の表だけを扱う"
                    glyphs = set(table.Coverage.glyphs)
                    glyphs |= {r.SecondGlyph for pairs in table.PairSet for r in pairs.PairValueRecord}
                    links.append(set().union(*(characters.get(g, set()) for g in glyphs)))
    family_of = {}
    for link in links:
        merged = {c for c in link if not is_mark(c)}
        for codepoint in list(merged):
            merged |= family_of.get(codepoint, set())
        for codepoint in merged:
            family_of[codepoint] = merged
    return family_of


def missing_from_common(needed, manifest):
    marks = parse_ranges(manifest["markUnicodeRange"])
    return needed - marks - parse_ranges(manifest["unicodeRanges"][COMMON])


def move_to_common(needed, manifest, family_of):
    """commonにない字を、同じ組に置く字ごとcommonへ移す。"""
    moved = set()
    for codepoint in missing_from_common(needed, manifest):
        moved |= family_of[codepoint]
    moved = missing_from_common(moved, manifest)
    ranges = manifest["unicodeRanges"]
    for name, value in ranges.items():
        codepoints = parse_ranges(value)
        ranges[name] = format_ranges(codepoints | moved if name == COMMON else codepoints - moved)
    return moved


def screen_text():
    """画面の決まった文に出る字。行の途中のコメントやコードの字も含む(足りないより多い側に倒す)。"""
    files = [ROOT / "index.html", ROOT / "src/style.css", ROOT / "scripts/static-pages.ts"]
    files += [
        path
        for pattern in ("*.ts", "*.tsx")
        for path in (ROOT / "src").rglob(pattern)
        if ".test." not in path.name and path.name not in {"visual.tsx", "fixture.ts"}
    ]
    characters = set(RUNTIME_TEXT)
    for path in files:
        text = re.sub(r"/\*.*?\*/", "", path.read_text(encoding="utf-8"), flags=re.S)
        characters |= set(re.sub(r"^\s*//.*$", "", text, flags=re.M))
    return {ord(character) for character in characters}


def read_json(name):
    return json.loads((FONTS / name).read_text(encoding="utf-8"))


def write_json(name, value):
    text = json.dumps(value, ensure_ascii=False, indent="\t")
    # Biomeの整形に合わせ、1要素の配列は1行にする。
    text = re.sub(r"\[\n\t*(\"[^\"\n]*\")\n\t*\]", r"[\1]", text)
    (FONTS / name).write_text(text + "\n", encoding="utf-8")


def subset_file(weight, name):
    return f"m-plus-rounded-1c-{weight}-{name}.woff2"


@lru_cache(maxsize=1)
def source_sfnt(path):
    """繰り返し読むため、圧縮を解いた元の書体を持っておく。"""
    with TTFont(path, recalcTimestamp=False, recalcBBoxes=False) as font:
        font.flavor = None
        output = io.BytesIO()
        font.save(output)
    return output.getvalue()


def variation_selectors(font):
    return {
        selector
        for table in font["cmap"].tables
        if table.format == 14
        for selector in table.uvsDict
    }


def build_subset(path, codepoints):
    """元の書体から、指定した字だけを残したsfntを作る。字形・字幅・字形の置き換えと位置の規則は変えない。"""
    font = TTFont(io.BytesIO(source_sfnt(path)), recalcTimestamp=False, recalcBBoxes=False)
    options = subset.Options()
    options.layout_features = ["*"]
    options.name_IDs = ["*"]
    options.name_languages = ["*"]
    options.name_legacy = True
    options.notdef_outline = True
    options.prune_unicode_ranges = False
    # 左右が対の記号を自動で足すと、CSSの範囲とファイルの字がずれる。対は同じ組に入れておく。
    options.bidi_closure = False
    subsetter = subset.Subsetter(options)
    # 異体字セレクタを渡さないと、異体字の対応表が消える。
    subsetter.populate(unicodes=codepoints | variation_selectors(font))
    subsetter.subset(font)
    output = io.BytesIO()
    font.save(output)
    return output.getvalue()


def compress(sfnt):
    font = TTFont(io.BytesIO(sfnt), recalcTimestamp=False, recalcBBoxes=False)
    font.flavor = "woff2"
    output = io.BytesIO()
    font.save(output)
    return output.getvalue()


def css_codepoints(manifest):
    """組の名前 → CSSで担当する字。結合文字は、どの字に付いても同じ書体で出せるよう全部の組が担当する。"""
    marks = parse_ranges(manifest["markUnicodeRange"])
    return {
        name: parse_ranges(value) | marks
        for name, value in manifest["unicodeRanges"].items()
    }


def file_codepoints(manifest):
    """組の名前 → ファイルに入れる字。CSSで担当する字に、線をそろえる基準の字を足す。"""
    kanji = set(map(ord, HINT_KANJI))
    letters = set(map(ord, HINT_LETTERS))
    return {
        name: codepoints | kanji | (set() if name.startswith("kanji-") else letters)
        for name, codepoints in css_codepoints(manifest).items()
    }


def render_css(weights, manifest):
    # 先に書いた面ほど優先度が低い。結合文字だけは範囲が重なるので、commonを最後に置いて優先する。
    # 同じ組を4つの太さで続けて並べると、同じ範囲の繰り返しが配信時の圧縮で小さくなる。
    blocks = ["/* scripts/font_subsets.py が生成する。直接編集しない。 */\n"]
    for name, codepoints in reversed(css_codepoints(manifest).items()):
        for weight in weights:
            blocks.append(
                "@font-face {\n"
                '\tfont-family: "M PLUS Rounded 1c";\n'
                "\tfont-style: normal;\n"
                f"\tfont-weight: {weight};\n"
                "\tfont-display: swap;\n"
                f'\tsrc: url("./subsets/{subset_file(weight, name)}") format("woff2");\n'
                f"\tunicode-range:\n\t\t{format_ranges(codepoints)};\n"
                "}\n"
            )
    return "\n".join(blocks)


def _build(job):
    path, codepoints, output = job
    data = compress(build_subset(path, codepoints))
    output.write_bytes(data)
    return output.name, {"bytes": len(data), "sha256": hashlib.sha256(data).hexdigest()}


def main():
    sources = read_json("sources.json")
    manifest = read_json("subsets.json")
    for face in sources["faces"]:
        data = (FONTS / face["woff2File"]).read_bytes()
        assert hashlib.sha256(data).hexdigest() == face["woff2SHA256"], face["woff2File"]
    with TTFont(FONTS / sources["faces"][0]["woff2File"]) as font:
        available = set(font.getBestCmap())

    family_of = families(FONTS / face["woff2File"] for face in sources["faces"])
    moved = move_to_common(screen_text() & available, manifest, family_of)
    if moved:
        print("commonへ移した字:", "".join(map(chr, sorted(moved))))

    SUBSETS.mkdir(exist_ok=True)
    jobs = [
        (FONTS / face["woff2File"], codepoints, SUBSETS / subset_file(face["weight"], name))
        for face in sources["faces"]
        for name, codepoints in file_codepoints(manifest).items()
    ]
    with ProcessPoolExecutor(max_workers=2) as executor:
        built = dict(executor.map(_build, jobs, chunksize=len(manifest["unicodeRanges"])))
    for path in SUBSETS.iterdir():
        if path.name not in built:
            path.unlink()
    sources["subsetFiles"] = built
    write_json("subsets.json", manifest)
    write_json("sources.json", sources)
    weights = [face["weight"] for face in sources["faces"]]
    (FONTS / "fonts.css").write_text(render_css(weights, manifest), encoding="utf-8")
    print(f"{len(built)} files, {sum(item['bytes'] for item in built.values())} bytes")


if __name__ == "__main__":
    main()
