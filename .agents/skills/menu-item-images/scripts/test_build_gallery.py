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
            work = Path(tmp) / "work"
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
                old_dir = Path(tmp) / "old"
                old_dir.mkdir()
                for name in old_files:
                    (old_dir / name).write_text("<svg/>", encoding="utf-8")
                argv += ["--old", str(old_dir)]

            with patch.object(sys, "argv", argv), redirect_stdout(io.StringIO()):
                build_gallery.main()
            return (work / "gallery.html").read_text(encoding="utf-8")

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


if __name__ == "__main__":
    unittest.main()
