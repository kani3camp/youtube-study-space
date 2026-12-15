"""上流ブロック中だけ FSL 検証を省略し、復活や他の失敗は CI を落とす一時ガードの契約。

ネットワークへは出ない。上流 API の応答は固定値で与え、固定版 fslc の取得は実際の install.sh を
偽の curl（上流ブロック時と同じく HTML を返す）で動かして確かめる。

削除条件: fsl_upstream_guard.py と同じ（上流 ymm-oss/fsl の復活、または信頼できる取得元への切り替え）。
"""
import contextlib
import http.client
import importlib.util
import io
import json
import os
from pathlib import Path
import stat
import tempfile
import unittest
from unittest import mock

ROOT = Path(__file__).resolve().parents[2]
spec = importlib.util.spec_from_file_location('fsl_upstream_guard', Path(__file__).with_name('fsl_upstream_guard.py'))
guard = importlib.util.module_from_spec(spec)
spec.loader.exec_module(guard)
yaml_spec = importlib.util.spec_from_file_location('codeql_source', ROOT / '.github/codeql/validate-source.py')
yaml_source = importlib.util.module_from_spec(yaml_spec)
yaml_spec.loader.exec_module(yaml_source)
load = yaml_source.load_yaml

# 2026-11-25 以降に GET /repos/ymm-oss/fsl が返している応答。
BLOCKED_RESPONSE = (403, json.dumps({
    'message': 'Repository access blocked',
    'block': {'reason': 'tos', 'created_at': '2026-11-25T00:11:58Z', 'html_url': 'https://github.com/tos'},
}).encode())
AVAILABLE_RESPONSE = (200, json.dumps({'full_name': 'ymm-oss/fsl', 'disabled': False, 'archived': False}).encode())
DISABLED_HTML = b'<!DOCTYPE html><html><body>This repository has been disabled. by GitHub Staff</body></html>'


def responding(*responses):
    return lambda: guard.query_upstream(iter(responses).__next__, sleep=lambda _: None)


def executable(path, body):
    path.write_text(body)
    path.chmod(path.stat().st_mode | stat.S_IXUSR)


class FakeDisabledDownload:
    """install.sh を変えずに、上流が HTML を返す状況を再現する PATH を用意する。"""

    def __enter__(self):
        self.tmp = tempfile.TemporaryDirectory()
        base = Path(self.tmp.name)
        bin_dir = base / 'bin'
        bin_dir.mkdir()
        html = base / 'disabled.html'
        html.write_bytes(DISABLED_HTML)
        executable(bin_dir / 'uname', '#!/bin/sh\ncase "$1" in -s) echo Linux;; -m) echo x86_64;; esac\n')
        executable(bin_dir / 'curl', '#!/bin/sh\nwhile [ "$#" -gt 0 ]; do\n'
                   '  if [ "$1" = -o ]; then cp "' + str(html) + '" "$2"; exit 0; fi\n  shift\ndone\nexit 2\n')
        self.tool_root = base / 'tools'
        self.patch = mock.patch.dict(os.environ, {
            'PATH': f'{bin_dir}{os.pathsep}{os.environ["PATH"]}',
            'FSL_TOOL_DIR': str(self.tool_root),
            guard.TOKEN_ENV: 'must-not-reach-child-processes',
        })
        self.patch.start()
        return self

    def __exit__(self, *exc):
        self.patch.stop()
        self.tmp.cleanup()


class Outcome:
    def __init__(self, upstream, install, verify=lambda: 0):
        self.calls = []
        self.cleaned = 0
        self.upstream, self._install, self._verify = upstream, install, verify

    def install(self):
        self.calls.append('install')
        return self._install()

    def verify(self):
        self.calls.append('verify')
        return self._verify()

    def cleanup(self):
        self.cleaned += 1

    def run(self, cleanup=None, task=guard.VERIFY_TASK):
        out, err = io.StringIO(), io.StringIO()
        with tempfile.TemporaryDirectory() as tmp, contextlib.redirect_stderr(err):
            summary, output = Path(tmp) / 'summary.md', Path(tmp) / 'output'
            code = guard.run(self.upstream, self.install, self.verify, str(summary), out,
                             cleanup or self.cleanup, task=task, output_path=str(output))
            text = summary.read_text() if summary.exists() else ''
            self.output = output.read_text() if output.exists() else ''
        return code, out.getvalue(), err.getvalue(), text


class ClassifyTest(unittest.TestCase):
    def test_only_the_explicit_block_response_counts_as_blocked(self):
        self.assertEqual(guard.classify(*BLOCKED_RESPONSE), guard.BLOCKED)
        self.assertEqual(guard.classify(451, BLOCKED_RESPONSE[1]), guard.BLOCKED)
        self.assertEqual(guard.classify(*AVAILABLE_RESPONSE), guard.AVAILABLE)
        for status, body in (
            (403, b'{"message": "API rate limit exceeded for 192.0.2.1."}'),
            (403, b'{"message": "Repository access blocked"}'),
            (403, b'{"message": "Resource not accessible by integration", "block": {"reason": "tos"}}'),
            (200, BLOCKED_RESPONSE[1]),
            (404, b'{"message": "Not Found"}'),
            (502, b'<html>Bad gateway</html>'),
            (200, DISABLED_HTML),
            (200, b'{"full_name": "someone/else"}'),
            (200, b'{"full_name": "ymm-oss/fsl", "disabled": true}'),
            (200, b'[]'),
        ):
            with self.subTest(status=status, body=body):
                self.assertEqual(guard.classify(status, body), guard.UNKNOWN)

    def test_transient_failures_are_retried_and_unresolved_state_stays_unknown(self):
        def failing():
            raise OSError('connection reset')
        def truncated():
            raise http.client.IncompleteRead(b'{"mess')
        calls = iter([failing, truncated, lambda: BLOCKED_RESPONSE])
        state, _ = guard.query_upstream(lambda: next(calls)(), sleep=lambda _: None)
        self.assertEqual(state, guard.BLOCKED)
        calls = iter([lambda: (502, b'bad gateway'), lambda: AVAILABLE_RESPONSE])
        state, _ = guard.query_upstream(lambda: next(calls)(), sleep=lambda _: None)
        self.assertEqual(state, guard.AVAILABLE)
        state, _ = guard.query_upstream(truncated, sleep=lambda _: None)
        self.assertEqual(state, guard.UNKNOWN)
        state, detail = guard.query_upstream(failing, sleep=lambda _: None)
        self.assertEqual(state, guard.UNKNOWN)
        self.assertIn('connection reset', detail)


class RunTest(unittest.TestCase):
    def test_blocked_upstream_skips_with_a_visible_warning_and_summary(self):
        with FakeDisabledDownload() as fake:
            outcome = Outcome(responding(BLOCKED_RESPONSE), guard.install_pinned_fslc)
            code, out, err, summary = outcome.run(cleanup=guard.remove_failed_install)
            # 空の tool ディレクトリを残すと actions/cache が保存し、上流の復活後も本物の fslc が入らない。
            self.assertFalse(fake.tool_root.exists())
        self.assertEqual(code, 0)
        self.assertEqual(outcome.calls, ['install'])
        self.assertIn('fslc checksum mismatch', err)
        self.assertRegex(out, r'^::warning::FSL の検証は上流ブロックのため実行していません')
        self.assertIn('FSL の検証は上流ブロックのため実行していません', summary)
        self.assertIn(guard.TRACKING_ISSUE, summary)

    def test_recovered_upstream_fails_and_asks_to_remove_the_workaround(self):
        outcome = Outcome(responding(AVAILABLE_RESPONSE), lambda: True)
        code, out, _, summary = outcome.run()
        self.assertEqual(code, 1)
        self.assertEqual(outcome.calls, ['install'])
        self.assertRegex(out, r'^::error::.*一時回避を外して通常の検証に戻すこと')
        self.assertNotIn('::warning::', out)
        self.assertEqual(summary, '')

    def test_checksum_mismatch_without_a_confirmed_block_fails(self):
        with FakeDisabledDownload():
            outcome = Outcome(responding(AVAILABLE_RESPONSE), guard.install_pinned_fslc)
            code, out, err, summary = outcome.run()
        self.assertEqual(code, 1)
        self.assertIn('fslc checksum mismatch', err)
        self.assertRegex(out, r'^::error::.*チェックサム検証に失敗')
        self.assertNotIn('::warning::', out)
        self.assertEqual(summary, '')

    def test_undetermined_upstream_never_skips(self):
        outcome = Outcome(responding(*[(403, b'{"message": "API rate limit exceeded"}')] * 3), lambda: False)
        code, out, _, summary = outcome.run()
        self.assertEqual(code, 1)
        self.assertEqual(outcome.calls, [])
        self.assertRegex(out, r'^::error::')
        self.assertEqual(summary, '')

    def test_available_pinned_tool_is_still_verified_while_blocked(self):
        for verify_code in (0, 1):
            with self.subTest(verify_code=verify_code):
                outcome = Outcome(responding(BLOCKED_RESPONSE), lambda: True, lambda: verify_code)
                code, out, _, summary = outcome.run()
                self.assertEqual(code, verify_code)
                self.assertEqual(outcome.calls, ['install', 'verify'])
                self.assertNotIn('::warning::', out)
                self.assertEqual(summary, '')

    def test_failed_install_cleanup_keeps_unrelated_files_in_the_tool_root(self):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp) / 'tools'
            version = (guard.FSL_ROOT / 'VERSION').read_text().strip()
            (root / version).mkdir(parents=True)
            (root / version / '.fslc-linux-x64.partial').write_text('html')
            guard.remove_failed_install({'FSL_TOOL_DIR': str(root)})
            self.assertFalse(root.exists())
            (root / version).mkdir(parents=True)
            (root / 'keep').write_text('unrelated')
            guard.remove_failed_install({'FSL_TOOL_DIR': str(root)})
            self.assertEqual([path.name for path in root.iterdir()], ['keep'])

    def test_only_the_skip_path_cleans_the_tool_directory(self):
        for upstream, install in ((AVAILABLE_RESPONSE, lambda: True), (AVAILABLE_RESPONSE, lambda: False),
                                  (BLOCKED_RESPONSE, lambda: True)):
            outcome = Outcome(responding(upstream), install)
            outcome.run()
            self.assertEqual(outcome.cleaned, 0)
        outcome = Outcome(responding(BLOCKED_RESPONSE), lambda: False)
        outcome.run()
        self.assertEqual(outcome.cleaned, 1)

    def test_annotations_cannot_inject_extra_workflow_commands(self):
        out = io.StringIO()
        guard.annotate('error', '100% broken\r\n::warning::injected', out)
        self.assertEqual(out.getvalue(), '::error::100%25 broken%0D%0A::warning::injected\n')
        self.assertEqual(out.getvalue().count('\n'), 1)

    def test_child_processes_do_not_receive_the_api_token(self):
        with mock.patch.dict(os.environ, {guard.TOKEN_ENV: 'secret-token'}):
            self.assertNotIn(guard.TOKEN_ENV, guard.child_env())


class ReportTest(unittest.TestCase):
    def test_blocked_upstream_skips_reports_and_tells_the_upload_step(self):
        with FakeDisabledDownload() as fake:
            outcome = Outcome(responding(BLOCKED_RESPONSE), guard.install_pinned_fslc)
            code, out, _, summary = outcome.run(cleanup=guard.remove_failed_install, task=guard.REPORT_TASK)
            self.assertFalse(fake.tool_root.exists())
        self.assertEqual(code, 0)
        self.assertEqual(outcome.calls, ['install'])
        self.assertRegex(out, r'^::warning::FSL の HTML レポートは上流ブロックのため生成していません')
        self.assertIn('FSL の HTML レポートは上流ブロックのため生成していません', summary)
        self.assertIn('アップロードしていません', summary)
        self.assertEqual(outcome.output, 'skipped=true\n')

    def test_reports_never_skip_unless_the_block_is_confirmed(self):
        for upstream, install in ((AVAILABLE_RESPONSE, lambda: True), (AVAILABLE_RESPONSE, lambda: False)):
            outcome = Outcome(responding(upstream), install)
            code, out, _, summary = outcome.run(task=guard.REPORT_TASK)
            self.assertEqual(code, 1)
            self.assertNotIn('::warning::', out)
            self.assertEqual((summary, outcome.output), ('', ''))
        outcome = Outcome(responding(*[(500, b'oops')] * 3), lambda: False)
        self.assertEqual(outcome.run(task=guard.REPORT_TASK)[0], 1)
        self.assertEqual(outcome.calls, [])
        # ブロック中でも検証済みの fslc があれば通常どおり生成し、アップロード側には省略を伝えない。
        for report_code in (0, 1):
            outcome = Outcome(responding(BLOCKED_RESPONSE), lambda: True, lambda: report_code)
            self.assertEqual(outcome.run(task=guard.REPORT_TASK)[0], report_code)
            self.assertEqual(outcome.calls, ['install', 'verify'])
            self.assertEqual(outcome.output, '')

    def test_generate_reports_covers_every_spec_and_stops_on_failure(self):
        specs = sorted(path.stem for path in (guard.FSL_ROOT / 'specs').glob('*.fsl'))
        self.assertGreaterEqual(len(specs), 2)
        with tempfile.TemporaryDirectory() as tmp:
            log = Path(tmp) / 'calls'
            script = Path(tmp) / 'report.sh'
            script.write_text('printf "%s %s\\n" "$1" "${GITHUB_TOKEN:-none}" >> "$REPORT_LOG"\n'
                              '[ "$1" != "$FAIL_SPEC" ] || exit 7\n')
            env = {'REPORT_LOG': str(log), guard.TOKEN_ENV: 'secret', 'FAIL_SPEC': ''}
            with mock.patch.object(guard, 'REPORT_SCRIPT', script), mock.patch.dict(os.environ, env):
                self.assertEqual(guard.generate_reports(), 0)
                self.assertEqual(log.read_text().split('\n')[:-1], [f'{spec} none' for spec in specs])
                log.unlink()
                os.environ['FAIL_SPEC'] = specs[0]
                self.assertEqual(guard.generate_reports(), 7)
                self.assertEqual(log.read_text(), f'{specs[0]} none\n')


class WatchTest(unittest.TestCase):
    def watch(self, *responses):
        out = io.StringIO()
        return guard.watch(responding(*responses), None, out), out.getvalue()

    def test_watch_passes_only_while_blocked_and_fails_on_recovery(self):
        code, out = self.watch(BLOCKED_RESPONSE)
        self.assertEqual(code, 0)
        self.assertTrue(out.startswith('::notice::'))
        code, out = self.watch(AVAILABLE_RESPONSE)
        self.assertEqual(code, 1)
        self.assertRegex(out, r'^::error::.*一時回避を外して通常の検証に戻すこと')
        code, out = self.watch(*[(500, b'oops')] * 3)
        self.assertEqual(code, 1)
        self.assertTrue(out.startswith('::error::'))


class WorkflowWiringTest(unittest.TestCase):
    def test_fsl_job_runs_through_the_guard_and_propagates_failure_to_ci_gate(self):
        job = load(ROOT / '.github/workflows/ci-tools.yml')['jobs']['formal-spec']
        self.assertNotIn('continue-on-error', job)
        runs = [step for step in job['steps'] if 'run' in step]
        self.assertEqual(len(runs), 1)
        self.assertEqual(runs[0]['run'], 'python3 .github/scripts/fsl_upstream_guard.py run')
        self.assertNotIn('continue-on-error', runs[0])
        self.assertEqual(runs[0]['env'], {guard.TOKEN_ENV: '${{ github.token }}'})
        checkout = next(step for step in job['steps'] if step.get('uses', '').startswith('actions/checkout@'))
        # 検証対象の子プロセスへ git の認証情報としてトークンを残さない。
        self.assertIs(checkout['with']['persist-credentials'], False)

    def test_report_workflow_runs_through_the_guard_and_uploads_only_generated_reports(self):
        workflow = load(ROOT / '.github/workflows/formal-spec-report.yml')
        self.assertIn('.github/scripts/fsl_upstream_guard.py', workflow['on']['pull_request']['paths'])
        job = workflow['jobs']['report']
        self.assertNotIn('continue-on-error', job)
        steps = job['steps']
        checkout = next(step for step in steps if step.get('uses', '').startswith('actions/checkout@'))
        self.assertIs(checkout['with']['persist-credentials'], False)
        runs = [step for step in steps if 'run' in step]
        self.assertEqual(len(runs), 1)
        generate = runs[0]
        self.assertEqual(generate['run'], 'python3 .github/scripts/fsl_upstream_guard.py report')
        self.assertEqual(generate['env'], {guard.TOKEN_ENV: '${{ github.token }}'})
        self.assertNotIn('continue-on-error', generate)
        self.assertNotIn('if', generate)
        upload = next(step for step in steps if step.get('uses', '').startswith('actions/upload-artifact@'))
        self.assertGreater(steps.index(upload), steps.index(generate))
        # 省略を明示されたときだけ飛ばし、出力がなければ成果物の欠落で失敗させる。
        self.assertEqual(upload['if'], "${{ steps.%s.outputs.skipped != 'true' }}" % generate['id'])
        self.assertEqual(upload['with']['if-no-files-found'], 'error')
        self.assertNotIn('continue-on-error', upload)

    def test_recovery_is_also_watched_outside_path_routing(self):
        workflow = load(ROOT / '.github/workflows/formal-spec-upstream-watch.yml')
        self.assertEqual(set(workflow['on']), {'schedule', 'workflow_dispatch'})
        self.assertEqual(len(workflow['on']['schedule']), 1)
        self.assertEqual(workflow['permissions'], {'contents': 'read'})
        steps = [step for job in workflow['jobs'].values() for step in job['steps']]
        runs = [step for step in steps if 'run' in step]
        self.assertEqual([step['run'] for step in runs], ['python3 .github/scripts/fsl_upstream_guard.py watch'])
        self.assertNotIn('continue-on-error', runs[0])
        uses = [step['uses'] for step in steps if 'uses' in step]
        self.assertTrue(uses)
        for action in uses:
            self.assertRegex(action, r'@[0-9a-f]{40}$')
        for job in workflow['jobs'].values():
            self.assertNotIn('continue-on-error', job)
            self.assertNotIn('if', job)


if __name__ == '__main__':
    unittest.main()
