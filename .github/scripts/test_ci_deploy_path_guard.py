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
        for path in sorted(WORKFLOWS.glob('*.yml')):
            workflow = yaml_source.load_yaml(path)
            scopes = [workflow, *workflow.get('jobs', {}).values()]
            credentialed = any(
                isinstance(scope.get('permissions'), dict) and scope['permissions'].get('id-token') == 'write'
                or 'environment' in scope for scope in scopes)
            if credentialed:
                with self.subTest(workflow=path.name):
                    self.assertIsNotNone(category_of(f'.github/workflows/{path.name}'))

    def test_local_workflows_actions_and_scripts_used_by_the_cdk_deploy_are_flagged(self):
        """#1739 で追加される前は対象ファイルが無いため、存在する分だけ検査する。"""
        pending = ['.github/workflows/deploy-aws-cdk.yml']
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
        # A failing guard fails the required CI Gate; the label job never does.
        self.assertIn('deploy-path-guard', test_ci_results.gate.REQUIRED)
        self.assertIn('deploy-path-guard', self.jobs['ci-gate']['needs'])

    def test_label_job_has_only_label_permission_runs_no_code_and_never_fails(self):
        job = self.jobs['deploy-path-label']
        self.assertEqual(job['permissions'], {'pull-requests': 'write'})
        self.assertEqual(job['needs'], 'deploy-path-guard')
        self.assertIn("github.event.pull_request.head.repo.full_name == github.repository", job['if'])
        self.assertIn(f"contains(github.event.pull_request.labels.*.name, '{CONFIG['label']}')", job['if'])
        self.assertNotIn('deploy-path-label', test_ci_results.gate.REQUIRED)
        self.assertIn('deploy-path-label', test_ci_results.gate.DEPENDENCIES)
        for step in job['steps']:
            self.assertNotIn('uses', step)
            self.assertIs(step['continue-on-error'], True)
            self.assertIn(CONFIG['label'], step['run'])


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
