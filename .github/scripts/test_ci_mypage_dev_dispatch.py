"""MyPage の DEV 専用の入口(deploy-mypage-*-dev.yml)が、DEV だけを、保護されたファイルだけで配備する書き方になっているかをテストする。

目的: AI 用マシンアカウントも起動できる入口から、本番・Operator・Terraform の Apply 用の本人情報・Secret に届く、資格情報を持つジョブがオーナーの Approve を経ないファイルを実行する、といった書き間違いを防ぐ。
使われる場面: CI Repository ワークフローの contracts 検査(.github/ci-validation/validate.sh が `unittest discover -p 'test_ci_*.py'` で実行)。ローカルでも同じ方法で実行できる。
失敗したとき: CI Repository が失敗し、PRをマージできない。
なくした場合: 入口の書き方の間違いが自動では見つからなくなる。クラウド側の条件は infra/mypage-platform/tests/test_dev_dispatch.py が見る。
"""
import fnmatch
import os
import re
import subprocess
import unittest

from test_ci_workflows import ROOT, load

WORKFLOWS = ROOT / '.github/workflows'
API, FRONTEND = 'deploy-mypage-api-dev.yml', 'deploy-mypage-frontend-dev.yml'
IMAGE = 'mypage-image-authenticated.yml'
SCRIPTS = 'python3 infra/mypage-platform/scripts/'
OWNER = {'GITHUB_ACTOR_ID': '54093651', 'GITHUB_TRIGGERING_ACTOR': 'kani3camp'}
MACHINE = {'GITHUB_ACTOR_ID': '370935761', 'GITHUB_TRIGGERING_ACTOR': 'chee-su'}
DIGEST = {'IMAGE_DIGEST': 'registry/mypage-api@sha256:' + 'd' * 64, 'IMAGE_SOURCE_SHA': 'a' * 40}


def owned_patterns():
    lines = (ROOT / '.github/CODEOWNERS').read_text(encoding='utf-8').splitlines()
    return [line.split()[0] for line in lines if line.strip() and not line.startswith('#')]


def owner_reviewed(path):
    return any(path.startswith(pattern) if pattern.endswith('/') else fnmatch.fnmatchcase(path, pattern)
               for pattern in owned_patterns() if pattern.startswith('/'))


def credentialed_job(name):
    jobs = [job for job in load(WORKFLOWS / name)['jobs'].values()
            if job.get('permissions', {}).get('id-token') == 'write']
    assert len(jobs) == 1, name
    return jobs[0]


class DevDispatchTest(unittest.TestCase):
    def test_entries_are_manual_and_offer_no_environment_or_build_only(self):
        api, frontend = load(WORKFLOWS / API), load(WORKFLOWS / FRONTEND)
        for workflow in (api, frontend):
            self.assertEqual(set(workflow['on']), {'workflow_dispatch'})
            self.assertEqual(workflow['permissions'], {'contents': 'read'})
        inputs = api['on']['workflow_dispatch']['inputs']
        self.assertEqual(set(inputs), {'mode', 'image_digest', 'image_source_sha'})
        self.assertEqual(inputs['mode']['options'], ['build-and-deploy', 'deploy-existing'])
        self.assertFalse(frontend['on']['workflow_dispatch'])

    def test_entries_reach_only_the_development_image_api_and_hosting_units(self):
        api, frontend = load(WORKFLOWS / API)['jobs'], load(WORKFLOWS / FRONTEND)['jobs']
        self.assertEqual({name: job.get('uses') for name, job in api.items()}, {
            'select': None, 'validate': './.github/workflows/ci-system.yml',
            'build': './.github/workflows/' + IMAGE, 'deploy': './.github/workflows/mypage-backend-authenticated.yml'})
        self.assertEqual({name: job.get('uses') for name, job in frontend.items()}, {
            'select': None, 'validate': './.github/workflows/ci-frontend.yml',
            'hosting': './.github/workflows/mypage-hosting-authenticated.yml'})
        self.assertEqual(api['deploy']['with']['environment'], 'development')
        self.assertEqual(frontend['hosting']['with'], {'environment': 'development', 'expected_sha': '${{ github.sha }}'})
        self.assertEqual(api['build']['with'], {'expected_sha': '${{ github.sha }}'})
        self.assertEqual(api['deploy']['with']['expected_sha'], '${{ github.sha }}')
        for name in (API, FRONTEND, IMAGE):
            text = (WORKFLOWS / name).read_text(encoding='utf-8')
            for absent in ('secrets.', 'secrets:', 'mypage-dev-apply', 'mypage-prod', "'production'"):
                with self.subTest(workflow=name, absent=absent):
                    self.assertNotIn(absent, text)

    def test_validation_precedes_every_credential_and_a_cancel_never_starts_a_deploy(self):
        api, frontend = load(WORKFLOWS / API)['jobs'], load(WORKFLOWS / FRONTEND)['jobs']
        self.assertEqual(api['validate']['needs'], 'select')
        self.assertEqual(api['validate']['with'], {'system': True, 'firestore_integration': True})
        self.assertEqual(api['build']['needs'], ['select', 'validate'])
        self.assertEqual(api['deploy']['needs'], ['select', 'validate', 'build'])
        for text in ('!cancelled()', "needs.select.result == 'success'", "needs.validate.result == 'success'"):
            self.assertIn(text, api['deploy']['if'])
        self.assertEqual(frontend['validate']['needs'], 'select')
        self.assertEqual(frontend['validate']['with'], {'youtube_monitor': False, 'docs_site': False, 'mypage': True})
        self.assertEqual(frontend['hosting']['needs'], ['select', 'validate'])

    def test_selection_admits_only_the_first_run_of_an_allowed_account_on_dev(self):
        base = {'GITHUB_REF': 'refs/heads/dev', 'GITHUB_RUN_ATTEMPT': '1'}
        build = {'MODE': 'build-and-deploy', 'IMAGE_DIGEST': '', 'IMAGE_SOURCE_SHA': ''}
        rejected = ({'GITHUB_ACTOR_ID': '1'}, {'GITHUB_ACTOR_ID': '54093651'}, {'GITHUB_TRIGGERING_ACTOR': 'kani3camp'},
                    {'GITHUB_RUN_ATTEMPT': '2'}, {'GITHUB_REF': 'refs/heads/main'}, {'GITHUB_REF': 'refs/heads/feature'})
        for name in (API, FRONTEND):
            for actor in (OWNER, MACHINE):
                with self.subTest(workflow=name, actor=actor):
                    self.assertEqual(self.select(name, base | build | actor), 0)
            for change in rejected:
                with self.subTest(workflow=name, change=change):
                    self.assertNotEqual(self.select(name, base | build | MACHINE | change), 0)
        self.assertEqual(self.select(API, base | MACHINE | DIGEST | {'MODE': 'deploy-existing'}), 0)
        for change in (DIGEST, {'MODE': 'deploy-existing'}, {'MODE': 'build-only'},
                       {'MODE': 'deploy-existing', 'IMAGE_DIGEST': DIGEST['IMAGE_DIGEST']}):
            with self.subTest(change=change):
                self.assertNotEqual(self.select(API, base | build | MACHINE | change), 0)

    def select(self, name, env):
        run = load(WORKFLOWS / name)['jobs']['select']['steps'][-1]['run']
        return subprocess.run(['bash', '-c', run], env={'PATH': os.environ['PATH']} | env,
                              capture_output=True, text=True, timeout=30).returncode

    def test_image_is_built_without_credentials_and_pushed_by_its_own_identity(self):
        workflow = load(WORKFLOWS / IMAGE)
        self.assertEqual(set(workflow['on']), {'workflow_call'})
        self.assertEqual(workflow['permissions'], {})
        self.assertEqual(workflow['env']['MYPAGE_TARGET'], 'development')
        build, push = workflow['jobs']['build'], workflow['jobs']['push']
        self.assertEqual(build['permissions'], {'contents': 'read'})
        self.assertNotIn('environment', build)
        self.assertEqual(push['permissions'], {'contents': 'read', 'id-token': 'write'})
        self.assertEqual(push['environment'], 'mypage-dev-image')
        self.assertEqual([step['run'] for step in build['steps'] if 'run' in step],
                         [SCRIPTS + 'dev_image_release.py context', SCRIPTS + 'dev_image_release.py build'])
        steps = push['steps']
        self.assertEqual([step['run'] for step in steps if 'run' in step],
                         [SCRIPTS + 'dev_image_release.py context', SCRIPTS + 'dev_image_release.py push'])
        names = [step.get('uses', step.get('run', '')) for step in steps]
        context = names.index(SCRIPTS + 'dev_image_release.py context')
        auth = next(i for i, name in enumerate(names) if name.startswith('google-github-actions/auth@'))
        self.assertLess(context, auth)
        self.assertEqual(steps[auth]['with'], {
            'workload_identity_provider': '${{ steps.target.outputs.workload_identity_provider }}',
            'service_account': '${{ steps.target.outputs.service_account }}',
            'project_id': '${{ steps.target.outputs.project }}', 'create_credentials_file': False,
            'export_environment_variables': False, 'token_format': 'access_token', 'access_token_lifetime': '900s'})
        self.assertEqual(steps[-1]['env']['MYPAGE_IMAGE_ARCHIVE_SHA256'], '${{ needs.build.outputs.archive_sha256 }}')

    def test_shared_deployers_keep_the_owner_provider_unless_the_context_names_one(self):
        for name, variable in (('mypage-backend-authenticated.yml', 'MYPAGE_BACKEND_WIF_PROVIDER'),
                               ('mypage-hosting-authenticated.yml', 'MYPAGE_HOSTING_WIF_PROVIDER')):
            with self.subTest(workflow=name):
                auth = next(step for step in credentialed_job(name)['steps']
                            if step.get('uses', '').startswith('google-github-actions/auth@'))
                self.assertEqual(auth['with']['workload_identity_provider'],
                                 '${{ steps.target.outputs.workload_identity_provider || vars.' + variable + ' }}')

    def test_credentialed_jobs_run_only_owner_reviewed_files(self):
        # 資格情報を取れるジョブが実行してよいのは、CODEOWNERS がオーナーに割り当てたファイルだけ。
        for name, scripts in ((IMAGE, 'dev_image_release.py'), ('mypage-backend-authenticated.yml', 'backend_release.py'),
                              ('mypage-hosting-authenticated.yml', 'hosting_release.py')):
            job = credentialed_job(name)
            with self.subTest(workflow=name):
                for step in job['steps']:
                    if 'run' in step:
                        self.assertRegex(step['run'], '^' + re.escape(SCRIPTS + scripts) + ' (context|push|deploy)$')
                    self.assertNotIn('working-directory', step)
                self.assertTrue(owner_reviewed('/infra/mypage-platform/scripts/' + scripts))
        for name in (IMAGE, 'mypage-hosting-authenticated.yml'):
            checkout = next(step for step in credentialed_job(name)['steps']
                            if step.get('uses', '').startswith('actions/checkout@'))['with']
            self.assertIs(checkout['sparse-checkout-cone-mode'], False)
            self.assertIs(checkout['persist-credentials'], False)
            paths = checkout['sparse-checkout'].split()
            self.assertIn('/infra/mypage-platform/scripts/', paths)
            for path in paths:
                with self.subTest(workflow=name, path=path):
                    self.assertTrue(owner_reviewed(path))
                    self.assertTrue((ROOT / path[1:]).exists())

    def test_the_hosting_translation_imports_nothing_outside_the_reviewed_checkout(self):
        checkout = next(step for step in credentialed_job('mypage-hosting-authenticated.yml')['steps']
                        if step.get('uses', '').startswith('actions/checkout@'))['with']
        available = {ROOT / path[1:] for path in checkout['sparse-checkout'].split()}
        pending, seen = [ROOT / 'mypage/scripts/hosting-release-config.mjs'], set()
        while pending:
            path = pending.pop()
            self.assertIn(path, available)
            seen.add(path)
            for target in re.findall(r"""(?:from|import)\s*\(?\s*['"]([^'"]+)['"]""", path.read_text(encoding='utf-8')):
                if target.startswith('node:'):
                    continue
                self.assertTrue(target.startswith('.'), target)
                imported = (path.parent / target).resolve()
                if imported not in seen:
                    pending.append(imported)
        self.assertEqual(len(seen), 4)


if __name__ == '__main__':
    unittest.main()
