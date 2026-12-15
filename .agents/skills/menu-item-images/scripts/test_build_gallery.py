#!/usr/bin/env python3
"""build_gallery.py の HTML 埋め込みとモニター表示の回帰テスト。"""
from contextlib import redirect_stdout
import importlib.util
import io
import json
import os
from pathlib import Path
import re
import sys
import tempfile
import unittest
from unittest.mock import patch
from urllib.parse import quote, urljoin, urlparse
from urllib.request import url2pathname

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

    def _build_in(self, tmp, items, old_files=(), title=None, old_dir_name="old"):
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
            old_dir = tmp / old_dir_name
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

    def test_malicious_labels_and_title_are_escaped_and_rendered_via_dom(self):
        slug = "カフェ & 紅茶 #1 %20"
        label = "</script><svg onload=alert(1)><img src=x onerror=alert(1)>"
        category = 'cat" onmouseover="alert(1)'
        old_name = "old menu & tea #1.svg"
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

    def test_safe_json_for_html_escapes_script_and_html_characters(self):
        values = {
            "file": "svg/<img src=x onerror=alert(1)>.svg",
            "label": "</script><svg onload=alert(1)>",
            "amp": "a&b",
            "separators": "\u2028\u2029",
        }
        embedded = build_gallery.safe_json_for_html(values)
        for forbidden in ("<", ">", "&", "\u2028", "\u2029", "</script>"):
            self.assertNotIn(forbidden, embedded)
        self.assertEqual(json.loads(embedded), values)

    def test_to_url_path_encodes_reserved_characters_and_preserves_parent(self):
        self.assertEqual(
            build_gallery.to_url_path("../old/coffee #1?.svg"),
            "../old/coffee%20%231%3F.svg",
        )
        self.assertEqual(
            build_gallery.to_url_path("svg/100% ?# literal%20.svg"),
            "svg/100%25%20%3F%23%20literal%2520.svg",
        )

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
        slug = "スナック 100% #1 %20"
        old_name = "coffee #1 %20.svg"
        with tempfile.TemporaryDirectory() as tmp:
            page, work = self._build_in(
                Path(tmp),
                [[slug, "候補", "cat", "description", "0.7"]],
                old_files=[old_name],
            )
            data = self._data(page)
            candidate_file = data["rows"][0]["file"]
            old_file = data["monitor"]["mixed"][1]["file"]
            self.assertEqual(candidate_file, f"svg/{quote(slug, safe='')}.svg")
            self.assertEqual(old_file, f"../old/{quote(old_name, safe='')}")
            self.assertIn("%2520", candidate_file)
            self.assertIn("%2520", old_file)

            cases = [
                (candidate_file, work / "svg" / f"{slug}.svg"),
                (old_file, work.parent / "old" / old_name),
            ]
            for src, expected in cases:
                with self.subTest(src=src):
                    resolved = urljoin((work / "gallery.html").resolve().as_uri(), src)
                    parsed = urlparse(resolved)
                    self.assertEqual(parsed.scheme, "file")
                    self.assertEqual(parsed.query, "")
                    self.assertEqual(parsed.fragment, "")
                    raw_path = (
                        f"//{parsed.netloc}{parsed.path}"
                        if parsed.netloc
                        else parsed.path
                    )
                    self.assertEqual(
                        Path(url2pathname(raw_path)).resolve(), expected.resolve()
                    )

    def test_old_directory_with_brackets_is_treated_literally(self):
        with tempfile.TemporaryDirectory() as tmp:
            tmp_path = Path(tmp)
            sibling = tmp_path / "old1"
            sibling.mkdir()
            (sibling / "sibling.svg").write_text("<svg/>", encoding="utf-8")
            page, _ = self._build_in(
                tmp_path,
                [["candidate", "候補", "cat", "description", "0.7"]],
                old_files=["target.svg"],
                old_dir_name="old[1]",
            )
            data = self._data(page)
            self.assertEqual(
                [item["ja"] for item in data["monitor"]["mixed"]],
                ["候補", "target"],
            )
            self.assertNotIn("sibling", json.dumps(data, ensure_ascii=False))

    @unittest.skipIf(os.name == "nt", "Windows のファイル名では ? を使えない")
    def test_old_directory_with_question_mark_is_treated_literally(self):
        with tempfile.TemporaryDirectory() as tmp:
            tmp_path = Path(tmp)
            sibling = tmp_path / "old!"
            sibling.mkdir()
            (sibling / "sibling.svg").write_text("<svg/>", encoding="utf-8")
            page, _ = self._build_in(
                tmp_path,
                [["candidate", "候補", "cat", "description", "0.7"]],
                old_files=["target.svg"],
                old_dir_name="old?",
            )
            data = self._data(page)
            self.assertEqual(
                [item["ja"] for item in data["monitor"]["mixed"]],
                ["候補", "target"],
            )
            self.assertNotIn("sibling", json.dumps(data, ensure_ascii=False))

    def test_outside_and_broken_symlinks_are_excluded_for_candidates_and_old(self):
        with tempfile.TemporaryDirectory() as tmp:
            tmp_path = Path(tmp)
            work = tmp_path / "work"
            svg_dir = work / "svg"
            svg_sub = svg_dir / "nested"
            old_dir = tmp_path / "old"
            old_sub = old_dir / "nested"
            outside = tmp_path / "outside"
            for d in (svg_sub, old_sub, outside):
                d.mkdir(parents=True)

            outside_svg = outside / "secret.svg"
            outside_svg.write_text("<svg/>", encoding="utf-8")

            # 候補 SVG（通常ファイル・ディレクトリ内リンク・外リンク・壊れたリンク・ループ・非SVGリンク）
            (svg_dir / "good.svg").write_text("<svg/>", encoding="utf-8")
            (svg_sub / "inner.svg").write_text("<svg/>", encoding="utf-8")
            (svg_dir / "note.txt").write_text("not svg", encoding="utf-8")

            # 既存品 SVG
            (old_dir / "existing.svg").write_text("<svg/>", encoding="utf-8")
            (old_sub / "old-inner.svg").write_text("<svg/>", encoding="utf-8")
            (old_dir / "note.txt").write_text("not svg", encoding="utf-8")

            try:
                os.symlink(svg_sub / "inner.svg", svg_dir / "in-dir-link.svg")
                os.symlink(outside_svg, svg_dir / "escape.svg")
                os.symlink(svg_dir / "missing.svg", svg_dir / "broken.svg")
                os.symlink(svg_dir / "loop.svg", svg_dir / "loop.svg")
                os.symlink(svg_dir / "note.txt", svg_dir / "not-svg.svg")

                os.symlink(old_sub / "old-inner.svg", old_dir / "old-in-dir-link.svg")
                os.symlink(outside_svg, old_dir / "old-escape.svg")
                os.symlink(old_dir / "missing.svg", old_dir / "old-broken.svg")
                os.symlink(old_dir / "old-loop.svg", old_dir / "old-loop.svg")
                os.symlink(old_dir / "note.txt", old_dir / "old-not-svg.svg")
            except (OSError, NotImplementedError):
                self.skipTest("シンボリックリンクを作成できない環境")

            items = [
                ["good", "正常候補", "cat", "desc", "0.7"],
                ["in-dir-link", "内リンク候補", "cat", "desc", "0.7"],
                ["escape", "外リンク候補", "cat", "desc", "0.7"],
                ["broken", "壊れたリンク候補", "cat", "desc", "0.7"],
                ["loop", "ループ候補", "cat", "desc", "0.7"],
                ["not-svg", "非SVG候補", "cat", "desc", "0.7"],
            ]
            (work / "items.tsv").write_text(
                "".join("\t".join(row) + "\n" for row in items), encoding="utf-8"
            )

            argv = ["build_gallery.py", str(work), "--old", str(old_dir)]
            with patch.object(sys, "argv", argv), redirect_stdout(io.StringIO()):
                build_gallery.main()

            page = (work / "gallery.html").read_text(encoding="utf-8")
            data = self._data(page)

            # 候補は対象ディレクトリ内に実在する .svg のみ（ディレクトリ内リンクは許可）
            self.assertEqual(
                [row["slug"] for row in data["rows"]],
                ["good", "in-dir-link"],
            )
            # build_monitor_items は 5 件ごとと末尾に既存品を循環挿入するため、
            # 候補 11 件（挿入枠 3 回）で 2 件だけが循環することを確認する
            items_for_old = [
                ["good", f"正常候補{i}", "cat", "desc", "0.7"] for i in range(11)
            ]
            (work / "items.tsv").write_text(
                "".join("\t".join(row) + "\n" for row in items_for_old),
                encoding="utf-8",
            )
            with patch.object(sys, "argv", argv), redirect_stdout(io.StringIO()):
                build_gallery.main()
            page_old = (work / "gallery.html").read_text(encoding="utf-8")
            data_old = self._data(page_old)
            old_labels = [
                item["ja"] for item in data_old["monitor"]["mixed"] if item["old"]
            ]
            self.assertEqual(old_labels, ["existing", "old-in-dir-link", "existing"])
            serialized = json.dumps(data_old, ensure_ascii=False)
            for forbidden in (
                "secret",
                "escape",
                "broken",
                "loop",
                "not-svg",
            ):
                self.assertNotIn(forbidden, serialized)

    def test_candidate_slug_path_traversal_is_excluded(self):
        with tempfile.TemporaryDirectory() as tmp:
            tmp_path = Path(tmp)
            work = tmp_path / "work"
            svg_dir = work / "svg"
            svg_dir.mkdir(parents=True)
            (work / "outside.svg").write_text("<svg/>", encoding="utf-8")
            (svg_dir / "good.svg").write_text("<svg/>", encoding="utf-8")
            items = [
                ["good", "正常候補", "cat", "desc", "0.7"],
                ["../outside", "親ディレクトリ候補", "cat", "desc", "0.7"],
            ]
            (work / "items.tsv").write_text(
                "".join("\t".join(row) + "\n" for row in items), encoding="utf-8"
            )
            argv = ["build_gallery.py", str(work)]
            with patch.object(sys, "argv", argv), redirect_stdout(io.StringIO()):
                build_gallery.main()
            page = (work / "gallery.html").read_text(encoding="utf-8")
            data = self._data(page)
            self.assertEqual([row["slug"] for row in data["rows"]], ["good"])
            self.assertNotIn("outside", json.dumps(data, ensure_ascii=False))

    def test_directory_symlink_with_parent_traversal_resolves_src_to_verified_file(self):
        with tempfile.TemporaryDirectory() as tmp:
            tmp_path = Path(tmp)
            real_work = tmp_path / "real" / "work"
            svg_dir = real_work / "svg"
            svg_nested_deep = svg_dir / "nested" / "deep"
            old_root = tmp_path / "real" / "old_root"
            old_nested_deep = old_root / "nested" / "deep"
            alias_dir = tmp_path / "alias"
            for d in (svg_nested_deep, old_nested_deep, alias_dir):
                d.mkdir(parents=True)

            # 候補: dirlink -> nested/deep 経由で dirlink/../target を指定したとき、
            # 実ファイルは svg/nested/target.svg であり、字句上の svg/target.svg（おとり）ではない。
            expected_candidate = svg_dir / "nested" / "target.svg"
            expected_candidate.write_text("<svg id='verified-candidate'/>", encoding="utf-8")
            (svg_dir / "target.svg").write_text("<svg id='decoy-candidate'/>", encoding="utf-8")

            # 既存品: old_root/deep_link -> nested/deep 経由で --old に deep_link/.. を渡し、
            # さらに work も別階層のシンボリックリンク経由で渡す。
            expected_old = old_root / "nested" / "existing.svg"
            expected_old.write_text("<svg id='verified-old'/>", encoding="utf-8")
            (old_root / "existing.svg").write_text("<svg id='decoy-old'/>", encoding="utf-8")

            work_link = alias_dir / "work_link"
            try:
                os.symlink(real_work, work_link, target_is_directory=True)
                os.symlink(svg_nested_deep, svg_dir / "dirlink", target_is_directory=True)
                os.symlink(old_nested_deep, old_root / "deep_link", target_is_directory=True)
            except (OSError, NotImplementedError):
                self.skipTest("シンボリックリンクを作成できない環境")

            (real_work / "items.tsv").write_text(
                "dirlink/../target\t候補\tcat\tdesc\t0.7\n", encoding="utf-8"
            )
            old_arg = old_root / "deep_link" / ".."
            argv = ["build_gallery.py", str(work_link), "--old", str(old_arg)]
            stdout = io.StringIO()
            with patch.object(sys, "argv", argv), redirect_stdout(stdout):
                build_gallery.main()

            printed_path_str, summary = stdout.getvalue().strip().rsplit(": ", 1)
            self.assertEqual(summary, "1 品")
            # CLI が標準出力に表示したパスをそのまま基準 URL として使う（テスト側で resolve し直さない）
            gallery = Path(printed_path_str)
            self.assertTrue(gallery.is_absolute())
            data = self._data(gallery.read_text(encoding="utf-8"))
            self.assertEqual(len(data["rows"]), 1)
            candidate_src = data["rows"][0]["file"]
            old_items = [item for item in data["monitor"]["mixed"] if item["old"]]
            self.assertEqual([item["ja"] for item in old_items], ["existing"])
            old_src = old_items[0]["file"]

            for src, expected in (
                (candidate_src, expected_candidate),
                (old_src, expected_old),
            ):
                with self.subTest(src=src):
                    resolved_url = urljoin(gallery.as_uri(), src)
                    parsed = urlparse(resolved_url)
                    self.assertEqual(parsed.scheme, "file")
                    self.assertEqual(parsed.query, "")
                    self.assertEqual(parsed.fragment, "")
                    raw_path = (
                        f"//{parsed.netloc}{parsed.path}"
                        if parsed.netloc
                        else parsed.path
                    )
                    resolved_from_printed = Path(url2pathname(raw_path))
                    self.assertTrue(resolved_from_printed.is_file())
                    self.assertEqual(
                        resolved_from_printed,
                        expected.resolve(strict=True),
                    )

    def test_cli_printed_gallery_path_resolves_relative_old_src_when_work_is_symlink(self):
        with tempfile.TemporaryDirectory() as tmp:
            tmp_path = Path(tmp)
            real_work = tmp_path / "real" / "work"
            real_svg = real_work / "svg"
            real_old = tmp_path / "real" / "old"
            alias_dir = tmp_path / "alias"
            alias_decoy_old = alias_dir / "old"
            for d in (real_svg, real_old, alias_decoy_old):
                d.mkdir(parents=True)

            expected_candidate = real_svg / "item.svg"
            expected_candidate.write_text("<svg id='candidate'/>", encoding="utf-8")
            expected_old = real_old / "existing.svg"
            expected_old.write_text("<svg id='real-old'/>", encoding="utf-8")
            (alias_decoy_old / "existing.svg").write_text(
                "<svg id='alias-decoy-old'/>", encoding="utf-8"
            )
            (real_work / "items.tsv").write_text(
                "item\t候補\tcat\tdesc\t0.7\n", encoding="utf-8"
            )

            work_link = alias_dir / "work_link"
            try:
                os.symlink(real_work, work_link, target_is_directory=True)
            except (OSError, NotImplementedError):
                self.skipTest("シンボリックリンクを作成できない環境")

            argv = ["build_gallery.py", str(work_link), "--old", str(real_old)]
            stdout = io.StringIO()
            with patch.object(sys, "argv", argv), redirect_stdout(stdout):
                build_gallery.main()

            printed_path_str, summary = stdout.getvalue().strip().rsplit(": ", 1)
            self.assertEqual(summary, "1 品")
            gallery = Path(printed_path_str)
            self.assertEqual(gallery, (real_work / "gallery.html").resolve(strict=True))

            data = self._data(gallery.read_text(encoding="utf-8"))
            candidate_src = data["rows"][0]["file"]
            old_src = [item for item in data["monitor"]["mixed"] if item["old"]][0]["file"]

            for src, expected in (
                (candidate_src, expected_candidate),
                (old_src, expected_old),
            ):
                with self.subTest(src=src):
                    resolved_url = urljoin(gallery.as_uri(), src)
                    parsed = urlparse(resolved_url)
                    self.assertEqual(parsed.scheme, "file")
                    self.assertEqual(parsed.query, "")
                    self.assertEqual(parsed.fragment, "")
                    raw_path = (
                        f"//{parsed.netloc}{parsed.path}"
                        if parsed.netloc
                        else parsed.path
                    )
                    resolved_from_printed = Path(url2pathname(raw_path))
                    self.assertEqual(
                        resolved_from_printed,
                        expected.resolve(strict=True),
                    )

    def test_existing_gallery_html_symlink_is_replaced_without_overwriting_target(self):
        with tempfile.TemporaryDirectory() as tmp:
            tmp_path = Path(tmp)
            work = tmp_path / "work"
            svg_dir = work / "svg"
            old_dir = tmp_path / "old"
            outside = tmp_path / "outside"
            for d in (svg_dir, old_dir, outside):
                d.mkdir(parents=True)

            expected_candidate = svg_dir / "item.svg"
            expected_candidate.write_text("<svg id='candidate'/>", encoding="utf-8")
            expected_old = old_dir / "existing.svg"
            expected_old.write_text("<svg id='old'/>", encoding="utf-8")
            (work / "items.tsv").write_text(
                "item\t候補\tcat\tdesc\t0.7\n", encoding="utf-8"
            )

            outside_target = outside / "keep.html"
            outside_target.write_text("DO NOT OVERWRITE", encoding="utf-8")
            gallery_path = work / "gallery.html"
            try:
                os.symlink(outside_target, gallery_path)
            except (OSError, NotImplementedError):
                self.skipTest("シンボリックリンクを作成できない環境")

            argv = ["build_gallery.py", str(work), "--old", str(old_dir)]
            stdout = io.StringIO()
            with patch.object(sys, "argv", argv), redirect_stdout(stdout):
                build_gallery.main()

            # (a) リンク先ファイルが上書きされないこと
            self.assertEqual(
                outside_target.read_text(encoding="utf-8"), "DO NOT OVERWRITE"
            )
            # (b) work/gallery.html が通常ファイルとして生成され、CLI 表示パス基準の src が一致すること
            self.assertFalse(gallery_path.is_symlink())
            self.assertTrue(gallery_path.is_file())

            printed_path_str, summary = stdout.getvalue().strip().rsplit(": ", 1)
            self.assertEqual(summary, "1 品")
            gallery = Path(printed_path_str)
            self.assertEqual(gallery, gallery_path.resolve(strict=True))

            data = self._data(gallery.read_text(encoding="utf-8"))
            candidate_src = data["rows"][0]["file"]
            old_src = [item for item in data["monitor"]["mixed"] if item["old"]][0]["file"]

            for src, expected in (
                (candidate_src, expected_candidate),
                (old_src, expected_old),
            ):
                with self.subTest(src=src):
                    resolved_url = urljoin(gallery.as_uri(), src)
                    parsed = urlparse(resolved_url)
                    self.assertEqual(parsed.scheme, "file")
                    self.assertEqual(parsed.query, "")
                    self.assertEqual(parsed.fragment, "")
                    raw_path = (
                        f"//{parsed.netloc}{parsed.path}"
                        if parsed.netloc
                        else parsed.path
                    )
                    self.assertEqual(
                        Path(url2pathname(raw_path)),
                        expected.resolve(strict=True),
                    )


if __name__ == "__main__":
    unittest.main()
