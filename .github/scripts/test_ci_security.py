"""セキュリティ検査(脆弱性スキャン)が検証できないときに失敗する書き方になっているか、メンテナンス用の認証情報が分離されているかをテストする。

目的: 脆弱性スキャンが黙って成功扱いになる、メンテナンス用ワークフローが認証情報を残したまま動く、といった書き間違いを防ぐ。
使われる場面: CI Repository ワークフローの contracts 検査(.github/ci-validation/validate.sh が `unittest discover -p 'test_ci_*.py'` で実行)。
失敗したとき: CI Repository が失敗し、PRをマージできない。
なくした場合: スキャナーの方針とメンテナンス認証の分離が、自動では確かめられなくなる。認証境界の検査は test_ci_workflows.py などとも一部重なる。
"""
import os
import subprocess
import unittest

from test_ci_workflows import ROOT, load


class SecurityPolicyTest(unittest.TestCase):
    def blocking_step(self, job, predicate):
        steps = [step for step in job['steps'] if predicate(step)]
        self.assertEqual(len(steps), 1, 'The security check must execute exactly once')
        self.assertIs(job.get('continue-on-error', False), False)
        step = steps[0]
        self.assertNotIn('if', step)
        self.assertIs(step.get('continue-on-error', False), False)
        return step

    def test_source_dependency_scans_block_vulnerable_changes(self):
        for workflow, job, command in (
            ('ci-frontend.yml', 'mypage-check', 'pnpm audit --audit-level=high'),
            ('ci-system.yml', 'go-vulnerability-check', 'govulncheck -test ./...'),
        ):
            with self.subTest(scanner=command):
                self.blocking_step(load(ROOT / '.github/workflows' / workflow)['jobs'][job],
                                   lambda step: step.get('run', '').strip() == command)

    def test_each_deployable_image_rejects_high_and_critical_findings_including_unfixed(self):
        jobs = load(ROOT / '.github/workflows/ci-system.yml')['jobs']
        for name, image, dockerfile in (
            ('mypage-container', 'mypage-api:ci', 'system/Dockerfile.mypage-api'),
            ('mypage-operator-container', 'mypage-maintenance-operator:ci',
             'system/Dockerfile.mypage-maintenance-operator'),
        ):
            with self.subTest(image=image):
                job = jobs[name]
                build = self.blocking_step(job, lambda step: step.get('run', '').startswith('docker build '))
                self.assertIn('--file ' + dockerfile + ' --tag ' + image + ' ', build['run'])
                scan = self.blocking_step(job, lambda step: step.get('uses', '').startswith('aquasecurity/trivy-action@'))
                options = scan['with']
                self.assertEqual(options['image-ref'], image)
                self.assertEqual(options['scanners'], 'vuln')
                self.assertEqual(set(options['vuln-type'].split(',')), {'os', 'library'})
                self.assertEqual(set(options['severity'].split(',')), {'HIGH', 'CRITICAL'})
                self.assertIs(options['ignore-unfixed'], False)
                self.assertEqual(str(options['exit-code']), '1')

    def test_maintenance_uses_wif_after_checkout_without_saved_credentials(self):
        caller = load(ROOT / '.github/workflows/mypage-maintenance.yml')
        self.assertEqual(set(caller['on']), {'workflow_dispatch'})
        self.assertEqual(caller['permissions'], {})
        self.assertEqual(caller['jobs']['transition']['uses'],
                         './.github/workflows/mypage-maintenance-authenticated.yml')
        self.assertEqual(set(caller['jobs']['transition']['secrets']), {'MYPAGE_MAINTENANCE_WIF_PROVIDER'})
        workflow = load(ROOT / '.github/workflows/mypage-maintenance-authenticated.yml')
        self.assertEqual(set(workflow['on']), {'workflow_call'})
        self.assertNotEqual(workflow.get('permissions', {}).get('id-token'), 'write')
        job = workflow['jobs']['transition']
        self.assertEqual(job['permissions']['id-token'], 'write')
        self.assertEqual(job['environment'], 'mypage-maintenance-${{ inputs.environment }}')
        auth = self.blocking_step(job, lambda step: step.get('uses', '').startswith('google-github-actions/auth@'))
        self.assertEqual(auth['with']['workload_identity_provider'],
                         '${{ secrets.MYPAGE_MAINTENANCE_WIF_PROVIDER }}')
        self.assertEqual(auth['with']['service_account'],
                         'mypage-maintenance-invoker@${{ steps.target.outputs.project }}.iam.gserviceaccount.com')
        for step in job['steps']:
            self.assertNotIn('credentials_json', step.get('with', {}))
            if 'uses' in step:
                self.assertRegex(step['uses'], r'@[0-9a-f]{40}$')
        checkout = next(step for step in job['steps']
                        if step.get('uses', '').startswith('actions/checkout@'))
        guard = job['steps'][0]
        self.assertMaintenanceGuardRejectsBeforeCredentials(guard['run'])
        self.assertLess(job['steps'].index(guard), job['steps'].index(auth))
        self.assertLess(job['steps'].index(checkout), job['steps'].index(auth))
        self.assertIs(checkout['with']['persist-credentials'], False)

    def assertMaintenanceGuardRejectsBeforeCredentials(self, script):
        """Execute the real guard: only the owner's first run of the reviewed workflow on the target ref."""
        def run(**changes):
            target = changes.pop('TARGET', 'development')
            ref = {'development': 'refs/heads/dev',
                   'production': 'refs/heads/main'}.get(target, 'refs/heads/main')
            env = {'PATH': os.environ.get('PATH', os.defpath), 'GITHUB_OUTPUT': os.devnull,
                   'TARGET': target, 'ENABLED': 'false', 'GITHUB_EVENT_NAME': 'workflow_dispatch',
                   'GITHUB_REPOSITORY_ID': '340900071', 'GITHUB_REPOSITORY_OWNER_ID': '54093651',
                   'GITHUB_ACTOR_ID': '54093651', 'GITHUB_TRIGGERING_ACTOR': 'kani3camp',
                   'GITHUB_RUN_ATTEMPT': '1', 'GITHUB_REF': ref,
                   'GITHUB_WORKFLOW_REF': 'kani3camp/youtube-study-space/.github/workflows/mypage-maintenance.yml@' + ref}
            env.update(changes)
            return subprocess.run(['bash', '-c', script], env=env, capture_output=True).returncode
        for target in ('development', 'production'):
            for enabled in ('true', 'false'):
                self.assertEqual(run(TARGET=target, ENABLED=enabled), 0, (target, enabled))
        dev = 'refs/heads/dev'
        caller = 'kani3camp/youtube-study-space/.github/workflows/'
        for changes in ({'ENABLED': 'maybe'}, {'TARGET': 'staging'}, {'GITHUB_ACTOR_ID': '1'},
                        {'GITHUB_TRIGGERING_ACTOR': 'other'}, {'GITHUB_RUN_ATTEMPT': '2'},
                        {'GITHUB_EVENT_NAME': 'push'}, {'GITHUB_REPOSITORY_ID': '1'},
                        # Each environment only from its own ref.
                        {'GITHUB_REF': 'refs/heads/main', 'GITHUB_WORKFLOW_REF': caller + 'mypage-maintenance.yml@refs/heads/main'},
                        {'TARGET': 'production', 'GITHUB_REF': dev,
                         'GITHUB_WORKFLOW_REF': caller + 'mypage-maintenance.yml@' + dev},
                        {'GITHUB_WORKFLOW_REF': caller + 'ci.yml@' + dev}):
            with self.subTest(changes=changes):
                self.assertNotEqual(run(**changes), 0)



class DocsPublishBoundaryTest(unittest.TestCase):
    """利用ガイドの公開: 第三者コードを動かす build は書き込めず、公開する deploy は何も動かさない。"""

    def setUp(self):
        self.workflow = load(ROOT / '.github/workflows/deploy-docs.yml')
        self.jobs = self.workflow['jobs']

    def test_build_cannot_write_and_leaves_no_credentials_while_deploy_runs_nothing_of_ours(self):
        self.assertEqual(self.workflow['permissions'], {'contents': 'read'})
        self.assertEqual(set(self.jobs), {'build', 'deploy'})
        build, deploy = self.jobs['build'], self.jobs['deploy']
        self.assertEqual(build['permissions'], {'contents': 'read'})
        checkout = next(step for step in build['steps'] if step.get('uses', '').startswith('actions/checkout@'))
        self.assertIs(checkout['with']['persist-credentials'], False)
        self.assertEqual(deploy['needs'], 'build')
        self.assertEqual(deploy['permissions'], {'pages': 'write', 'id-token': 'write'})
        self.assertEqual(deploy['environment']['name'], 'github-pages')
        self.assertEqual([step['uses'].split('@')[0] for step in deploy['steps']], ['actions/deploy-pages'])
        for step in (step for job in self.jobs.values() for step in job['steps'] if 'uses' in step):
            self.assertRegex(step['uses'], r'^[A-Za-z0-9_.-]+/[A-Za-z0-9_./-]+@[0-9a-f]{40}$')
