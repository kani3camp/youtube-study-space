"""デプロイ経路の目印: 対象パスの漏れ・誤検知・仕組み自体の変更の検知と、CI 上の出力を検証する。"""
import importlib.util
import json
import os
from pathlib import Path
import re
import subprocess
import sys
import tempfile
import unittest

import test_ci_results

ROOT = Path(__file__).resolve().parents[2]
SCRIPT = ROOT / '.github/scripts/deploy_path_guard.py'
spec = importlib.util.spec_from_file_location('deploy_path_guard', SCRIPT)
guard = importlib.util.module_from_spec(spec)
spec.loader.exec_module(guard)
spec = importlib.util.spec_from_file_location('codeql_source', ROOT / '.github/codeql/validate-source.py')
yaml_source = importlib.util.module_from_spec(spec)
spec.loader.exec_module(yaml_source)
CONFIG = guard.parse_config((ROOT / guard.CONFIG).read_text(encoding='utf-8'))
WORKFLOWS = ROOT / '.github/workflows'


def category_of(path, config=CONFIG):
    results = guard.classify([path], config)
    return results[0][0]['id'] if results else None


def credentialed_workflows(directory):
    """OIDC トークン（id-token: write）か Environment を使うワークフローのファイル名を返す。"""
    names = []
    for path in sorted([*directory.glob('*.yml'), *directory.glob('*.yaml')]):
        workflow = yaml_source.load_yaml(path)
        scopes = [workflow, *workflow.get('jobs', {}).values()]
        if any(isinstance(scope.get('permissions'), dict) and scope['permissions'].get('id-token') == 'write'
               or 'environment' in scope for scope in scopes):
            names.append(path.name)
    return names


class DeployPathScopeTest(unittest.TestCase):
    def test_aws_cdk_deploy_path_is_flagged_including_files_added_by_the_oidc_deploy(self):
        expected = {
            # The whole CDK project: code synthesized with the admin role, the deploy target
            # contract, dependencies, the tests that pin the trust policy, and the runbook.
            'aws-cdk/lib/aws-cdk-stack.ts': 'aws-cdk-app',
            'aws-cdk/lib/github-oidc-deploy-stack.ts': 'aws-cdk-app',
            'aws-cdk/bin/github-deploy.ts': 'aws-cdk-app',
            'aws-cdk/deploy/github-deploy-targets.json': 'aws-cdk-app',
            'aws-cdk/package.json': 'aws-cdk-app',
            'aws-cdk/pnpm-lock.yaml': 'aws-cdk-app',
            'aws-cdk/cdk.json': 'aws-cdk-app',
            'aws-cdk/test/github-oidc-deploy.test.ts': 'aws-cdk-app',
            'aws-cdk/README.md': 'aws-cdk-app',
            '.github/workflows/deploy-aws-cdk.yml': 'aws-cdk-workflows',
            '.github/workflows/deploy-aws-cdk-dev.yml': 'aws-cdk-workflows',
            '.github/workflows/aws-cdk-authenticated.yml': 'aws-cdk-workflows',
            '.github/workflows/ci-infra.yml': 'aws-cdk-workflows',
            '.github/scripts/aws_cdk_deploy.py': 'aws-cdk-workflows',
            '.github/scripts/test_ci_aws_cdk_deploy.py': 'aws-cdk-workflows',
            '.node-version': 'aws-cdk-build-inputs',
            'system/Dockerfile.lambda': 'aws-cdk-build-inputs',
            'system/Dockerfile.fargate': 'aws-cdk-build-inputs',
            'system/.dockerignore': 'aws-cdk-build-inputs',
            '.github/workflows/terraform.yml': 'other-credentialed-workflows',
            '.github/workflows/deploy-mypage-api.yml': 'other-credentialed-workflows',
            '.github/workflows/deploy-mypage-api-dev.yml': 'other-credentialed-workflows',
            '.github/workflows/deploy-mypage-frontend-dev.yml': 'other-credentialed-workflows',
            '.github/workflows/mypage-image-authenticated.yml': 'other-credentialed-workflows',
            '.github/workflows/mypage-hosting-authenticated.yml': 'other-credentialed-workflows',
            '.github/workflows/mypage-maintenance.yml': 'other-credentialed-workflows',
            '.github/workflows/deploy-docs.yml': 'other-credentialed-workflows',
        }
        for path, category in expected.items():
            with self.subTest(path=path):
                self.assertEqual(category_of(path), category)

    def test_the_guard_flags_changes_to_itself(self):
        for path in ('.github/scripts/deploy-paths.json', '.github/scripts/deploy_path_guard.py',
                     '.github/scripts/test_ci_deploy_path_guard.py', '.github/scripts/check-ci-results.py',
                     '.github/workflows/ci.yml'):
            with self.subTest(path=path):
                self.assertTrue((ROOT / path).is_file())
                self.assertEqual(category_of(path), 'guard')

    def test_ordinary_application_docs_and_ci_paths_are_not_flagged(self):
        for path in ('system/core/app.go', 'system/go.mod', 'system/Dockerfile.mypage-api',
                     'youtube-monitor/src/app.ts', 'mypage/src/main.tsx', 'docs-site/docs/intro.md',
                     'docs/development/ci-cd-workflows.md', 'README.md', 'infra/gcp/main.tf',
                     'aws-cdk', 'aws-cdk-tools/lib/app.ts', 'tools/aws-cdk/x.ts', 'node-version',
                     '.github/workflows/ci-system.yml', '.github/workflows/codeql-advanced.yml',
                     '.github/workflows/sub/deploy-x.yml', '.github/scripts/detect-ci-paths.sh',
                     '.github/actions/prepare-ci-validation/action.yml'):
            with self.subTest(path=path):
                self.assertIsNone(category_of(path))

    def test_every_workflow_that_can_obtain_credentials_or_an_environment_is_flagged(self):
        names = credentialed_workflows(WORKFLOWS)
        self.assertIn('terraform.yml', names)
        for name in names:
            with self.subTest(workflow=name):
                self.assertIsNotNone(category_of(f'.github/workflows/{name}'))

    def test_yaml_extension_workflows_are_enumerated_and_flagged(self):
        with tempfile.TemporaryDirectory() as temporary:
            directory = Path(temporary)
            credentialed = 'jobs:\n  deploy:\n    runs-on: ubuntu-latest\n    permissions:\n      id-token: write\n'
            (directory / 'release.yaml').write_text(credentialed, encoding='utf-8')
            (directory / 'x-authenticated.yaml').write_text(credentialed, encoding='utf-8')
            (directory / 'lint.yaml').write_text('jobs:\n  lint:\n    runs-on: ubuntu-latest\n', encoding='utf-8')
            # The enumeration sees .yaml files, so an uncovered credentialed one would fail the test above.
            self.assertEqual(credentialed_workflows(directory), ['release.yaml', 'x-authenticated.yaml'])
        self.assertIsNone(category_of('.github/workflows/release.yaml'))
        for path, category in {'.github/workflows/x-authenticated.yaml': 'other-credentialed-workflows',
                               '.github/workflows/deploy-x.yaml': 'other-credentialed-workflows',
                               '.github/workflows/terraform.yaml': 'other-credentialed-workflows',
                               '.github/workflows/mypage-maintenance.yaml': 'other-credentialed-workflows',
                               '.github/workflows/deploy-aws-cdk.yaml': 'aws-cdk-workflows',
                               '.github/workflows/deploy-aws-cdk-dev.yaml': 'aws-cdk-workflows',
                               '.github/workflows/aws-cdk-authenticated.yaml': 'aws-cdk-workflows',
                               '.github/workflows/ci-infra.yaml': 'aws-cdk-workflows',
                               '.github/workflows/ci.yaml': 'guard'}.items():
            with self.subTest(path=path):
                self.assertEqual(category_of(path), category)

    def test_local_workflows_actions_and_scripts_used_by_the_cdk_deploy_are_flagged(self):
        """#1739 で追加される前は対象ファイルが無いため、存在する分だけ検査する。"""
        pending = ['.github/workflows/deploy-aws-cdk.yml', '.github/workflows/deploy-aws-cdk-dev.yml']
        visited = set()
        while pending:
            path = pending.pop()
            if path in visited or not (ROOT / path).is_file():
                continue
            visited.add(path)
            text = (ROOT / path).read_text(encoding='utf-8')
            used = [match + '/action.yml' if match.startswith('.github/actions/') else match
                    for match in re.findall(r'uses:\s*\./(\.github/(?:workflows/[\w.-]+|actions/[\w.-]+))', text)]
            used += re.findall(r'\.github/scripts/[\w.-]+\.(?:py|sh|mjs)', text)
            for target in used:
                with self.subTest(source=path, target=target):
                    self.assertEqual(category_of(target), 'aws-cdk-workflows')
            pending += used

    def test_patterns_match_whole_paths_and_star_stays_within_one_directory(self):
        pattern = guard.compile_pattern('.github/workflows/*-authenticated.yml')
        self.assertTrue(pattern.fullmatch('.github/workflows/x-authenticated.yml'))
        self.assertFalse(pattern.fullmatch('.github/workflows/a/x-authenticated.yml'))
        self.assertFalse(pattern.fullmatch('.github/workflows/x-authenticated.yml.bak'))
        self.assertTrue(guard.compile_pattern('aws-cdk/**').fullmatch('aws-cdk/a/b\nc.ts'))
        for bad in ('', '/aws-cdk/**', 'aws-cdk\\x', None):
            with self.subTest(bad=bad), self.assertRaises(guard.ConfigError):
                guard.compile_pattern(bad)

    def test_malformed_config_is_rejected(self):
        valid = json.loads((ROOT / guard.CONFIG).read_text(encoding='utf-8'))
        broken = [
            'not json', '[]', json.dumps({**valid, 'extra': 1}), json.dumps({**valid, 'label': 'Deploy Path'}),
            json.dumps({**valid, 'categories': []}),
            json.dumps({**valid, 'categories': valid['categories'] + valid['categories'][:1]}),
            json.dumps({**valid, 'categories': [{**valid['categories'][0], 'patterns': []}]}),
            json.dumps({**valid, 'categories': [{**valid['categories'][0], 'review': ''}]}),
        ]
        for text in broken:
            with self.subTest(text=text[:40]), self.assertRaises(guard.ConfigError):
                guard.parse_config(text)


class CiWiringTest(unittest.TestCase):
    def setUp(self):
        self.jobs = yaml_source.load_yaml(WORKFLOWS / 'ci.yml')['jobs']

    def test_guard_job_reads_only_and_cannot_be_silenced(self):
        job = self.jobs['deploy-path-guard']
        self.assertNotIn('if', job)
        self.assertNotIn('needs', job)
        self.assertEqual(job['permissions'], {'contents': 'read'})
        self.assertEqual(job['outputs'], {'matched': '${{ steps.guard.outputs.matched }}'})
        checkout = job['steps'][0]
        self.assertEqual(checkout['with'], {'fetch-depth': 0, 'persist-credentials': False})
        step = next(s for s in job['steps'] if s.get('id') == 'guard')
        self.assertEqual(step['run'], 'python3 -I .github/scripts/deploy_path_guard.py report')
        self.assertNotIn('if', step)
        self.assertNotIn('continue-on-error', step)
        self.assertEqual(step['env'], {'BASE_SHA': '${{ github.event.pull_request.base.sha }}',
                                       'HEAD_SHA': '${{ github.event.pull_request.head.sha }}'})
        self.assertEqual(checkout['uses'], 'actions/checkout@3d3c42e5aac5ba805825da76410c181273ba90b1')

    def gate_accepts(self, results):
        """Actions が CI Gate に渡すのは、ci.yml で CI Gate の needs に挙げたジョブの結果だけ。"""
        gate = test_ci_results.gate
        needs = {name: {'result': results.get(name, 'skipped')} for name in self.jobs['ci-gate']['needs']}
        needs['changes']['outputs'] = dict.fromkeys(gate.GROUPS, 'false')
        try:
            gate.validate(needs)
        except ValueError:
            return False
        return True

    def test_guard_failure_fails_ci_gate_but_label_failure_or_cancellation_never_does(self):
        healthy = {'changes': 'success', 'repository': 'success', 'deploy-path-guard': 'success'}
        self.assertTrue(self.gate_accepts(healthy))
        for result in ('failure', 'cancelled', 'skipped'):
            with self.subTest(guard=result):
                self.assertFalse(self.gate_accepts(healthy | {'deploy-path-guard': result}))
            with self.subTest(label=result):
                self.assertTrue(self.gate_accepts(healthy | {'deploy-path-label': result}))
        self.assertIn('deploy-path-label', test_ci_results.gate.ADVISORY)
        self.assertNotIn('deploy-path-label', self.jobs['ci-gate']['needs'])
        self.assertNotIn('deploy-path-label', test_ci_results.gate.DEPENDENCIES)
        # No other job may wait on the label job, or its failure would skip that job.
        for name, job in self.jobs.items():
            needs = job.get('needs', [])
            with self.subTest(job=name):
                self.assertNotIn('deploy-path-label', [needs] if isinstance(needs, str) else needs)

    def test_label_job_has_only_label_permission_runs_no_code_and_never_fails(self):
        job = self.jobs['deploy-path-label']
        self.assertEqual(job['permissions'], {'pull-requests': 'write'})
        self.assertEqual(job['needs'], 'deploy-path-guard')
        self.assertEqual(job['if'], "${{ github.event_name == 'pull_request' && "
                                    "github.event.pull_request.head.repo.full_name == github.repository }}")
        [step] = job['steps']
        self.assertNotIn('uses', step)
        self.assertIs(step['continue-on-error'], True)
        self.assertEqual(step['env']['LABEL'], CONFIG['label'])


class LabelStepTest(unittest.TestCase):
    """ラベルのステップを、gh を偽物に差し替えて実行する。"""
    JUDGED = {'JUDGED_HEAD_SHA': 'a' * 40, 'JUDGED_BASE_REF': 'dev', 'JUDGED_BASE_SHA': 'b' * 40}

    def setUp(self):
        step = yaml_source.load_yaml(WORKFLOWS / 'ci.yml')['jobs']['deploy-path-label']['steps'][0]
        self.script = step['run']
        self.label = step['env']['LABEL']
        self.temporary = tempfile.TemporaryDirectory()
        self.bin = Path(self.temporary.name) / 'bin'
        self.bin.mkdir()
        fake = self.bin / 'gh'
        # GET は FAKE_PR（なければ失敗）を返し、書き込みは記録して FAKE_WRITE_STATUS で終わる。
        fake.write_text('#!/usr/bin/env bash\n'
                        'if [[ "$*" == *"--method"* ]]; then echo "$*" >>"$FAKE_LOG"; exit "${FAKE_WRITE_STATUS:-0}"; fi\n'
                        'echo "$*" >>"$FAKE_LOG"\n'
                        '[[ -n "${FAKE_PR:-}" ]] || exit 1\n'
                        'printf \'%s\\n\' "$FAKE_PR"\n', encoding='utf-8')
        fake.chmod(0o755)
        self.log = Path(self.temporary.name) / 'log'

    def tearDown(self):
        self.temporary.cleanup()

    def run_step(self, matched, current=None, write_status=0):
        if current is not None:
            current = '\t'.join(current)
        self.log.write_text('', encoding='utf-8')
        environment = {'PATH': f'{self.bin}:{os.environ["PATH"]}', 'FAKE_LOG': str(self.log),
                       'FAKE_PR': current or '', 'FAKE_WRITE_STATUS': str(write_status), 'LABEL': self.label,
                       'MATCHED': matched, 'PR_NUMBER': '7', 'REPOSITORY': 'owner/repo', 'GH_TOKEN': 'unused'}
        result = subprocess.run(['bash', '--noprofile', '--norc', '-eo', 'pipefail', '-c', self.script], env=os.environ | self.JUDGED | environment,
                                capture_output=True, text=True, timeout=30)
        writes = [line for line in self.log.read_text(encoding='utf-8').splitlines() if '--method' in line]
        return result, writes

    def current(self, labeled, **changes):
        values = {'head': 'a' * 40, 'ref': 'dev', 'base': 'b' * 40} | changes
        return [values['head'], values['ref'], values['base'], 'true' if labeled else 'false']

    def test_adds_or_removes_only_when_the_current_labels_differ(self):
        cases = [('true', False, 'POST'), ('true', True, None), ('false', True, 'DELETE'), ('false', False, None)]
        for matched, labeled, expected in cases:
            with self.subTest(matched=matched, labeled=labeled):
                result, writes = self.run_step(matched, self.current(labeled))
                self.assertEqual(result.returncode, 0, result.stderr)
                if expected is None:
                    self.assertEqual(writes, [])
                else:
                    [write] = writes
                    self.assertTrue(write.startswith(f'api --method {expected} repos/owner/repo/issues/7/labels'))
                    self.assertIn(self.label, write)

    def test_stale_run_never_writes_after_head_or_base_changed(self):
        for change in ({'head': 'c' * 40}, {'ref': 'main'}, {'base': 'c' * 40}):
            for matched, labeled in (('true', False), ('false', True)):
                with self.subTest(change=change, matched=matched):
                    result, writes = self.run_step(matched, self.current(labeled, **change))
                    self.assertEqual(result.returncode, 0, result.stderr)
                    self.assertEqual(writes, [])
                    self.assertIn('::notice', result.stdout)

    def test_api_errors_and_missing_judgement_only_notice(self):
        for matched, current, status in (('true', None, 0), ('', self.current(False), 0),
                                         ('true', self.current(False), 1)):
            with self.subTest(matched=matched, current=current, status=status):
                result, _ = self.run_step(matched, current, write_status=status)
                self.assertEqual(result.returncode, 0, result.stderr)
                self.assertIn('::notice title=Deploy Path Label::', result.stdout)


class ReportTest(unittest.TestCase):
    """一時リポジトリで pull_request の判定を実際に動かす。"""

    def setUp(self):
        self.temporary = tempfile.TemporaryDirectory()
        self.repo = Path(self.temporary.name) / 'repo'
        self.repo.mkdir()
        self.git('init', '-q')
        self.write(guard.CONFIG, (ROOT / guard.CONFIG).read_text(encoding='utf-8'))
        self.write('README.md', 'base\n')
        self.write('aws-cdk/lib/app.ts', 'base\n')
        self.base = self.commit('base')

    def tearDown(self):
        self.temporary.cleanup()

    def git(self, *args):
        environment = {'GIT_CONFIG_GLOBAL': os.devnull, 'GIT_CONFIG_NOSYSTEM': '1', 'HOME': self.temporary.name}
        return subprocess.run(['git', '-c', 'user.name=test', '-c', 'user.email=test@example.invalid',
                               '-c', 'commit.gpgsign=false', *args],
                              cwd=self.repo, env=os.environ | environment,
                              check=True, capture_output=True, text=True).stdout.strip()

    def write(self, path, text):
        target = self.repo / path
        target.parent.mkdir(parents=True, exist_ok=True)
        target.write_text(text, encoding='utf-8')

    def commit(self, message):
        self.git('add', '-A')
        self.git('commit', '-q', '--allow-empty', '-m', message)
        return self.git('rev-parse', 'HEAD')

    def report(self, event='pull_request', base=None, head=None):
        files = {name: Path(self.temporary.name) / name for name in ('GITHUB_OUTPUT', 'GITHUB_STEP_SUMMARY')}
        for file in files.values():
            file.write_text('', encoding='utf-8')
        environment = {'GITHUB_EVENT_NAME': event, 'BASE_SHA': base or self.base,
                       'HEAD_SHA': head or self.git('rev-parse', 'HEAD')}
        result = subprocess.run([sys.executable, '-I', str(SCRIPT), 'report'], cwd=self.repo,
                                env=os.environ | environment | {k: str(v) for k, v in files.items()},
                                capture_output=True, text=True, timeout=60)
        return (result, files['GITHUB_OUTPUT'].read_text(encoding='utf-8'),
                files['GITHUB_STEP_SUMMARY'].read_text(encoding='utf-8'))

    def warnings(self, stdout):
        return [line for line in stdout.splitlines() if line.startswith('::warning')]

    def test_deploy_path_change_warns_with_file_annotations_and_summary(self):
        self.write('aws-cdk/lib/app.ts', 'head\n')
        self.write('README.md', 'head\n')
        self.commit('head')
        result, output, summary = self.report()
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertEqual(output, 'matched=true\n')
        warnings = self.warnings(result.stdout)
        self.assertEqual(len(warnings), 2)
        self.assertTrue(warnings[0].startswith(f'::warning title={guard.TITLE}::'))
        self.assertIn('1 件', warnings[0])
        self.assertTrue(warnings[1].startswith('::warning file=aws-cdk/lib/app.ts,title='))
        self.assertIn(f'### {guard.TITLE}（1 件）', summary)
        self.assertIn('- <code>aws-cdk/lib/app.ts</code>', summary)
        self.assertNotIn('README.md', summary)
        for item in guard.CHECKLIST:
            self.assertIn(item, summary)

    def test_unrelated_change_does_not_warn(self):
        self.write('README.md', 'head\n')
        self.commit('head')
        result, output, summary = self.report()
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertEqual(output, 'matched=false\n')
        self.assertEqual(self.warnings(result.stdout), [])
        self.assertIn('デプロイ経路に関わる変更はありません。', summary)

    def test_change_to_the_guard_itself_warns(self):
        self.write('.github/workflows/ci.yml', 'name: CI\n')
        self.commit('head')
        result, output, summary = self.report()
        self.assertEqual(output, 'matched=true\n', result.stderr)
        self.assertIn('- <code>.github/workflows/ci.yml</code>', summary)

    def test_narrowing_the_list_in_the_same_pr_still_warns_with_the_base_list(self):
        config = json.loads((self.repo / guard.CONFIG).read_text(encoding='utf-8'))
        for category in config['categories']:
            category['patterns'] = ['never/**']
        self.write(guard.CONFIG, json.dumps(config))
        self.write('aws-cdk/lib/app.ts', 'head\n')
        self.commit('head')
        result, output, summary = self.report()
        self.assertEqual(output, 'matched=true\n', result.stderr)
        self.assertIn(f'<code>{guard.CONFIG}</code>', summary)
        self.assertIn('<code>aws-cdk/lib/app.ts</code>', summary)

    def test_moving_or_deleting_a_deploy_file_warns_on_the_old_path(self):
        (self.repo / 'docs').mkdir()
        self.git('mv', 'aws-cdk/lib/app.ts', 'docs/app.ts')
        self.commit('head')
        result, output, summary = self.report()
        self.assertEqual(output, 'matched=true\n', result.stderr)
        self.assertIn('<code>aws-cdk/lib/app.ts</code>', summary)

    def test_unusual_file_names_cannot_inject_commands_or_markup(self):
        self.write('aws-cdk/a,b:c%d<e>*_\n::error::x.ts', 'head\n')
        self.commit('head')
        result, output, summary = self.report()
        self.assertEqual(output, 'matched=true\n', result.stderr)
        self.assertFalse(any(line.startswith('::error') for line in result.stdout.splitlines()))
        self.assertIn('file=aws-cdk/a%2Cb%3Ac%25d<e>*_%0A%3A%3Aerror%3A%3Ax.ts,', result.stdout)
        self.assertIn('<code>aws-cdk/a,b:c%d&#60;e&#62;&#42;&#95;&#92;u{000a}::error::x.ts</code>', summary)

    def test_summary_keeps_counts_and_checklist_and_lists_files_within_the_byte_limit(self):
        paths = [f'aws-cdk/lib/{"長い名前" * 40}{number:05}.ts' for number in range(5000)]
        results = guard.classify(paths + ['.github/workflows/ci.yml'], CONFIG)
        summary = guard.render_summary(results, CONFIG['label'])
        self.assertLessEqual(len(summary.encode('utf-8')), guard.SUMMARY_BYTE_LIMIT)
        head = summary.split('#### ', 1)[0]
        self.assertIn('（5001 件）', head)
        self.assertIn('- AWS CDK のアプリ・デプロイ先・依存: 5000 件', head)
        self.assertIn('- デプロイ経路の目印の仕組み: 1 件', head)
        for item in guard.CHECKLIST:
            self.assertIn(item, head)
        listed = summary.count('- <code>')
        self.assertGreater(listed, 0)
        self.assertLess(listed, 5000)
        self.assertIn(f'ファイル {5001 - listed} 件の一覧を省略しました', summary)
        # A small PR is listed in full without the omission note.
        small = guard.render_summary(guard.classify(paths[:3], CONFIG), CONFIG['label'])
        self.assertEqual(small.count('- <code>'), 3)
        self.assertNotIn('省略', small)

    def test_file_annotations_are_capped_and_the_summary_lists_every_file(self):
        for number in range(20):
            self.write(f'aws-cdk/lib/file{number:02}.ts', 'head\n')
        self.commit('head')
        result, _, summary = self.report()
        self.assertEqual(len(self.warnings(result.stdout)), 1 + guard.FILE_ANNOTATION_LIMIT)
        self.assertEqual(summary.count('- <code>aws-cdk/lib/file'), 20)

    def test_non_pull_request_runs_report_no_match(self):
        result, output, summary = self.report(event='workflow_dispatch', base='', head='')
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertEqual(output, 'matched=false\n')
        self.assertIn('PR 以外', summary)

    def test_missing_shas_or_a_broken_list_fail_the_job(self):
        result, output, _ = self.report(base='HEAD~1')
        self.assertEqual(result.returncode, 1)
        self.assertEqual(output, '')
        self.assertIn('::error', result.stdout)
        self.write(guard.CONFIG, '{}')
        self.commit('broken')
        result, output, _ = self.report()
        self.assertEqual(result.returncode, 1)
        self.assertEqual(output, '')

    def test_unreadable_base_list_falls_back_to_the_pr_list_with_a_warning(self):
        self.write(guard.CONFIG, '{}')
        base = self.commit('broken base')
        self.write(guard.CONFIG, (ROOT / guard.CONFIG).read_text(encoding='utf-8'))
        self.write('aws-cdk/lib/app.ts', 'head\n')
        self.commit('head')
        result, output, _ = self.report(base=base)
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertEqual(output, 'matched=true\n')
        self.assertIn('基準ブランチ', self.warnings(result.stdout)[0])


if __name__ == '__main__':
    unittest.main()
