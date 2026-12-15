#!/usr/bin/env python3
"""build_gallery.py の HTML 埋め込みとモニター表示の回帰テスト。"""
from contextlib import redirect_stdout
import importlib.util
import io
import json
from pathlib import Path
import re
import sys
import tempfile
import unittest
from unittest.mock import patch
from urllib.parse import unquote, urljoin, urlparse

SCRIPT = Path(__file__).with_name("build_gallery.py")
spec = importlib.util.spec_from_file_location("build_gallery", SCRIPT)
assert spec is not None and spec.loader is not None
build_gallery = importlib.util.module_from_spec(spec)
spec.loader.exec_module(build_gallery)

DATA_RE = re.compile(
    r'<script type="application/json" id="data">(.*?)</script>', re.DOTALL
)


class BuildGalleryTests(unittest.TestCase):
    def _build(self, items, old_files=(), title=None):
        with tempfile.TemporaryDirectory() as tmp:
            page, _ = self._build_in(Path(tmp), items, old_files, title)
            return page

    def _build_in(self, tmp, items, old_files=(), title=None):
        work = tmp / "work"
        svg_dir = work / "svg"
        svg_dir.mkdir(parents=True)
        (work / "items.tsv").write_text(
            "".join("\t".join(row) + "\n" for row in items), encoding="utf-8"
        )
        for slug in (row[0] for row in items):
            svg = svg_dir / f"{slug}.svg"
            svg.parent.mkdir(parents=True, exist_ok=True)
            svg.write_text("<svg/>", encoding="utf-8")

        argv = ["build_gallery.py", str(work)]
        if title is not None:
            argv += ["--title", title]
        if old_files:
            old_dir = tmp / "old"
            old_dir.mkdir()
            for name in old_files:
                (old_dir / name).write_text("<svg/>", encoding="utf-8")
            argv += ["--old", str(old_dir)]

        with patch.object(sys, "argv", argv), redirect_stdout(io.StringIO()):
            build_gallery.main()
        page = (work / "gallery.html").read_text(encoding="utf-8")
        return page, work

    def _data(self, page):
        match = DATA_RE.search(page)
        self.assertIsNotNone(match)
        payload = match.group(1)
        self.assertNotIn("<", payload)
        self.assertNotIn(">", payload)
        return json.loads(payload)

    def test_malicious_names_and_labels_are_escaped_and_rendered_via_dom(self):
        slug = "<img src=x onerror=alert(1)>"
        label = "</script><svg onload=alert(1)><img src=x onerror=alert(1)>"
        category = 'cat" onmouseover="alert(1)'
        old_name = "<svg onload=alert(1)>.svg"
        page = self._build(
            [[slug, label, category, "description", "0.7"]],
            old_files=[old_name],
            title="</title><script>alert(1)</script>",
        )

        data = self._data(page)
        self.assertEqual(data["rows"][0]["slug"], slug)
        self.assertEqual(data["rows"][0]["ja"], label)
        self.assertEqual(data["rows"][0]["cat"], category)
        self.assertEqual(data["monitor"]["mixed"][1]["ja"], old_name[:-4])

        self.assertNotIn("insertAdjacentHTML", page)
        self.assertNotIn("<img src=x onerror", page)
        self.assertNotIn("<svg onload", page)
        self.assertNotIn("</script><svg", page)
        self.assertNotIn("</script><img", page)
        self.assertNotIn("</title><script>alert(1)", page)
        self.assertEqual(page.count("</script>"), 2)

    def test_single_candidate_with_old_includes_existing_item(self):
        page = self._build(
            [["only-item", "候補", "cat", "description", "0.7"]],
            old_files=["old-item.svg"],
        )

        data = self._data(page)
        mixed = data["monitor"]["mixed"]
        self.assertEqual([item["old"] for item in mixed], [False, True])
        self.assertEqual(mixed[0]["ja"], "候補")
        self.assertEqual(mixed[1]["ja"], "old-item")
        self.assertEqual([item["ja"] for item in data["monitor"]["only"]], ["候補"])

    def test_special_characters_in_svg_paths_are_url_encoded(self):
        slug = "snack 100% ?#"
        old_name = "coffee #1.svg"
        with tempfile.TemporaryDirectory() as tmp:
            page, work = self._build_in(
                Path(tmp),
                [[slug, "候補", "cat", "description", "0.7"]],
                old_files=[old_name],
            )
            data = self._data(page)
            candidate_file = data["rows"][0]["file"]
            old_file = data["monitor"]["mixed"][1]["file"]
            self.assertEqual(candidate_file, "svg/snack%20100%25%20%3F%23.svg")
            self.assertEqual(old_file, "../old/coffee%20%231.svg")

            cases = [
                (candidate_file, work / "svg" / f"{slug}.svg"),
                (old_file, work.parent / "old" / old_name),
            ]
            for src, expected in cases:
                with self.subTest(src=src):
                    resolved = urljoin((work / "gallery.html").resolve().as_uri(), src)
                    parsed = urlparse(resolved)
                    self.assertEqual(parsed.query, "")
                    self.assertEqual(parsed.fragment, "")
                    self.assertEqual(
                        Path(unquote(parsed.path)).resolve(), expected.resolve()
                    )


if __name__ == "__main__":
    unittest.main()
