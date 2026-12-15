#!/usr/bin/env python3
"""generate.sh の空実行・再実行・空チャンクスキップの回帰テスト。"""
import os
from pathlib import Path
import shutil
import stat
import subprocess
import tempfile
import unittest

SCRIPT = Path(__file__).with_name("generate.sh")


def _write_executable(path: Path, content: str) -> None:
    path.write_text(content, encoding="utf-8")
    path.chmod(path.stat().st_mode | stat.S_IXUSR | stat.S_IXGRP | stat.S_IXOTH)


class GenerateShTests(unittest.TestCase):
    def setUp(self) -> None:
        if os.name == "nt":
            self.skipTest("Windows 環境では bash スクリプトの回帰テストを省略")
        self.bash = shutil.which("bash")
        if self.bash is None:
            self.skipTest("bash が利用できない環境")

    def _prepare_work(self, tmp: Path, items, existing_slugs=()):
        work = tmp / "work"
        refs = tmp / "refs"
        (work / "png").mkdir(parents=True)
        refs.mkdir(parents=True)
        (refs / "ref.png").write_bytes(b"PNG")
        (work / "items.tsv").write_text(
            "".join("\t".join(row) + "\n" for row in items),
            encoding="utf-8",
        )
        for slug in existing_slugs:
            (work / "png" / f"{slug}.png").write_bytes(b"PNG")
        return work, refs

    def _install_codex_stub(self, bin_dir: Path, calls_file: Path) -> None:
        stub = """#!/usr/bin/env bash
set -euo pipefail
printf 'call\\n' >> "$STUB_CODEX_CALLS"
work_dir=""
while [ "$#" -gt 0 ]; do
  if [ "$1" = "-C" ]; then
    shift
    work_dir="$1"
  fi
  shift || true
done
prompt=$(cat)
if [ -n "$work_dir" ]; then
  while IFS= read -r line; do
    case "$line" in
      "- "*.png:*)
        fname="${line#- }"
        fname="${fname%%:*}"
        printf 'PNG' > "$work_dir/$fname"
        ;;
    esac
  done <<< "$prompt"
fi
"""
        _write_executable(bin_dir / "codex", stub)
        self.assertFalse(calls_file.exists())

    def _run_generate(self, work: Path, refs: Path, bin_dir: Path, calls_file: Path):
        env = os.environ.copy()
        env["PATH"] = f"{bin_dir}{os.pathsep}{env.get('PATH', '')}"
        env["STUB_CODEX_CALLS"] = str(calls_file)
        return subprocess.run(
            [self.bash, str(SCRIPT), str(work), str(refs)],
            env=env,
            capture_output=True,
            text=True,
            check=False,
        )

    def _call_count(self, calls_file: Path) -> int:
        if not calls_file.exists():
            return 0
        return len(calls_file.read_text(encoding="utf-8").splitlines())

    def test_all_pngs_existing_skips_codex_and_exits_zero(self):
        with tempfile.TemporaryDirectory() as tmp:
            tmp_path = Path(tmp)
            items = [
                ["item-a", "品A", "cat", "a cup of tea", "0.8"],
                ["item-b", "品B", "cat", "a slice of cake", "0.8"],
            ]
            work, refs = self._prepare_work(
                tmp_path, items, existing_slugs=("item-a", "item-b")
            )
            bin_dir = tmp_path / "bin"
            bin_dir.mkdir()
            calls_file = tmp_path / "codex_calls.log"
            self._install_codex_stub(bin_dir, calls_file)

            result = self._run_generate(work, refs, bin_dir, calls_file)
            self.assertEqual(result.returncode, 0, msg=result.stderr)
            self.assertEqual(self._call_count(calls_file), 0)
            chunks = list((work / "runs").glob("*/chunk_*"))
            self.assertEqual(chunks, [])

    def test_rerun_after_generation_does_not_invoke_codex(self):
        with tempfile.TemporaryDirectory() as tmp:
            tmp_path = Path(tmp)
            items = [
                ["item-a", "品A", "cat", "a cup of tea", "0.8"],
                ["item-b", "品B", "cat", "a slice of cake", "0.8"],
            ]
            work, refs = self._prepare_work(
                tmp_path, items, existing_slugs=("item-a",)
            )
            bin_dir = tmp_path / "bin"
            bin_dir.mkdir()
            calls_file = tmp_path / "codex_calls.log"
            self._install_codex_stub(bin_dir, calls_file)

            first = self._run_generate(work, refs, bin_dir, calls_file)
            self.assertEqual(first.returncode, 0, msg=first.stderr)
            self.assertEqual(self._call_count(calls_file), 1)
            self.assertTrue((work / "png" / "item-b.png").is_file())

            second = self._run_generate(work, refs, bin_dir, calls_file)
            self.assertEqual(second.returncode, 0, msg=second.stderr)
            self.assertEqual(self._call_count(calls_file), 1)

    def test_empty_and_whitespace_chunks_are_skipped_by_loop(self):
        with tempfile.TemporaryDirectory() as tmp:
            tmp_path = Path(tmp)
            items = [
                ["item-a", "品A", "cat", "a cup of tea", "0.8"],
            ]
            work, refs = self._prepare_work(tmp_path, items)
            bin_dir = tmp_path / "bin"
            bin_dir.mkdir()
            calls_file = tmp_path / "codex_calls.log"
            self._install_codex_stub(bin_dir, calls_file)

            # split が空チャンクと空白のみのチャンクを混ぜて作ってもループ側でスキップすることを確認する
            split_stub = """#!/usr/bin/env bash
set -euo pipefail
: > chunk_aa
printf '   \\n\\t\\n' > chunk_ab
cp todo.tsv chunk_ac
"""
            _write_executable(bin_dir / "split", split_stub)

            result = self._run_generate(work, refs, bin_dir, calls_file)
            self.assertEqual(result.returncode, 0, msg=result.stderr)
            self.assertEqual(self._call_count(calls_file), 1)
            self.assertTrue((work / "png" / "item-a.png").is_file())


if __name__ == "__main__":
    unittest.main()
