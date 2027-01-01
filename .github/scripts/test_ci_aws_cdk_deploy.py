"""AWS CDK を GitHub Actions + OIDC でデプロイする経路の認証境界をテストする。

目的: 公開リポジトリで、PR（fork を含む）から AWS 認証へ到達する経路、別ブランチ・別 workflow・別 actor からの
デプロイ、Environment の変数の取り違え、AwsCdkStack 以外（OIDC 信頼スタック）への deploy を防ぐ。
信頼ポリシー側（aud・sub・actor_id の完全一致、bootstrap ロールへの AssumeRole のみ）は
aws-cdk/test/github-oidc-deploy.test.ts が合成結果に対して固定する。
使われる場面: CI Repository ワークフローの contracts 検査(.github/ci-validation/validate.sh が `unittest discover -p 'test_ci_*.py'` で実行)。ローカルでも同じ方法で実行できる。
失敗したとき: CI Repository が失敗し、PRをマージできない。
"""
import contextlib
import fnmatch
import importlib.util
import io
import json
import os
from pathlib import Path
import re
import shlex
import subprocess
import sys
import tempfile
import unittest
from unittest import mock

from test_ci_workflows import ROOT, load

WORKFLOWS = ROOT / '.github/workflows'
spec = importlib.util.spec_from_file_location('aws_cdk_deploy', ROOT / '.github/scripts/aws_cdk_deploy.py')
deploy = importlib.util.module_from_spec(spec)
spec.loader.exec_module(deploy)
CONFIG = deploy.load_config()
CALLER = CONFIG['callerWorkflow']
DEV_CALLER = CONFIG['developmentCaller']['workflow']
WORKFLOW_PREFIX = 'kani3camp/youtube-study-space/.github/workflows/'
OWNER = {'GITHUB_ACTOR_ID': '54093651', 'GITHUB_TRIGGERING_ACTOR': 'kani3camp'}
AI = {'GITHUB_ACTOR_ID': '370935761', 'GITHUB_TRIGGERING_ACTOR': 'chee-su'}
# aws-cdk/test/github-oidc-deploy.test.ts も同じ一覧を読み、信頼ポリシーの合成で同じ値を拒否する。
INVALID_DEV_CALLERS = json.loads(
    (ROOT / 'aws-cdk/test/fixtures/development-caller-invalid.json').read_text(encoding='utf-8'))
REUSABLE = CONFIG['reusableWorkflow']
PINNED = re.compile(r'^[A-Za-z0-9_.-]+/[A-Za-z0-9_./-]+@[0-9a-f]{40}$')
DEV_ACCOUNT = '657533259235'
PROD_ACCOUNT = '652333062396'


def good_env(**changes):
    target_name = changes.get('AWS_CDK_TARGET', 'development')
    target = CONFIG['targets'].get(target_name, CONFIG['targets']['development'])
    account = target['account']
    ref = target['ref']
    mode = changes.get('AWS_CDK_MODE', 'deploy')
    approved_sha = 'a' * 40 if (target_name == 'production' and mode == 'deploy') else ''
    role_name = deploy.mode_role_name(target, mode)
    env = {
        'AWS_CDK_TARGET': 'development', 'AWS_CDK_MODE': 'deploy',
        'AWS_CDK_APPROVE_SECURITY_CHANGES': 'false', 'AWS_CDK_APPROVED_SHA': approved_sha,
        'AWS_CDK_EXPECTED_SHA': 'a' * 40,
        'GITHUB_EVENT_NAME': 'workflow_dispatch', 'GITHUB_REPOSITORY': 'kani3camp/youtube-study-space',
        'GITHUB_REPOSITORY_ID': '340900071', 'GITHUB_REPOSITORY_OWNER_ID': '54093651',
        'GITHUB_ACTOR_ID': '54093651', 'GITHUB_TRIGGERING_ACTOR': 'kani3camp', 'GITHUB_RUN_ATTEMPT': '1',
        'GITHUB_RUN_ID': '9876543210',
        'GITHUB_REF': ref, 'GITHUB_SHA': 'a' * 40,
        'GITHUB_WORKFLOW_REF': 'kani3camp/youtube-study-space/.github/workflows/' + CALLER + '@' + ref,
        'AWS_CDK_ACCOUNT_ID': account, 'AWS_CDK_REGION': target['region'],
        'AWS_REGION': target['region'], 'AWS_DEFAULT_REGION': target['region'],
        'AWS_CDK_DEPLOY_ROLE_ARN': f'arn:aws:iam::{account}:role/{role_name}',
    }
    env.update(changes)
    return env


def steps_of(job):
    return job['steps']


def index_of(steps, predicate):
    matches = [i for i, step in enumerate(steps) if predicate(step)]
    assert len(matches) == 1, matches
    return matches[0]


class AwsCdkDeployWorkflowTest(unittest.TestCase):
    def setUp(self):
        self.caller = load(WORKFLOWS / CALLER)
        self.dev_caller = load(WORKFLOWS / DEV_CALLER)
        self.reusable = load(WORKFLOWS / REUSABLE)

    def test_only_manual_dispatch_reaches_the_reusable_workflow(self):
        for caller in (self.caller, self.dev_caller):
            self.assertEqual(set(caller['on']), {'workflow_dispatch'})
            self.assertEqual(caller['permissions'], {'contents': 'read'})
        self.assertEqual(set(self.reusable['on']), {'workflow_call'})
        self.assertEqual(self.reusable['permissions'], {'contents': 'read'})
        callers = []
        for path in sorted(WORKFLOWS.glob('*.yml')):
            for name, job in load(path)['jobs'].items():
                if job.get('uses') == './.github/workflows/' + REUSABLE:
                    callers.append((path.name, name))
        self.assertEqual(sorted(callers), sorted([(CALLER, 'cdk'), (DEV_CALLER, 'cdk')]))

    def test_dispatch_choices_and_branch_pin_match_the_deploy_contract(self):
        inputs = self.caller['on']['workflow_dispatch']['inputs']
        self.assertEqual(inputs['environment']['options'], list(CONFIG['targets']))
        self.assertEqual(inputs['mode']['options'], list(deploy.MODES))
        self.assertEqual(inputs['mode']['default'], 'diff')
        self.assertIs(inputs['approve_security_changes']['default'], False)
        select = '\n'.join(step.get('run', '') for step in self.caller['jobs']['select']['steps'])
        pins = '|'.join(name + ':' + target['ref'] for name, target in CONFIG['targets'].items())
        self.assertIn('case "${TARGET}:${GITHUB_REF}" in\n  ' + pins + ') ;;', re.sub(r'\n +', '\n  ', select))
        cdk = self.caller['jobs']['cdk']
        self.assertEqual(set(cdk['needs']), {'select', 'validate'})
        self.assertEqual(cdk['permissions'], {'contents': 'read', 'id-token': 'write'})
        self.assertNotIn('secrets', cdk)
        self.assertIn('!cancelled()', cdk['if'])
        for need in cdk['needs']:
            self.assertIn('needs.' + need + ".result == 'success'", cdk['if'])
        self.assertEqual(cdk['with']['expected_sha'], '${{ github.sha }}')
        self.assertEqual(self.caller['jobs']['validate']['uses'], './.github/workflows/ci-infra.yml')

    def test_development_caller_deploys_only_development_without_security_approval(self):
        # DEV 専用の入口は mode と確認済みの SHA だけを受け付け、対象環境・承認を入力から選ばせない。
        inputs = self.dev_caller['on']['workflow_dispatch']['inputs']
        self.assertEqual(set(inputs), {'mode', 'diff_sha'})
        self.assertEqual(inputs['mode']['options'], list(deploy.MODES))
        self.assertEqual(inputs['mode']['default'], 'diff')
        jobs = self.dev_caller['jobs']
        self.assertEqual(set(jobs), {'select', 'validate', 'cdk'})
        self.assertEqual(jobs['validate']['uses'], './.github/workflows/ci-infra.yml')
        self.assertEqual(jobs['validate']['needs'], 'select')
        cdk = jobs['cdk']
        self.assertEqual(cdk['uses'], './.github/workflows/' + REUSABLE)
        self.assertEqual(set(cdk['needs']), {'select', 'validate'})
        self.assertEqual(cdk['permissions'], {'contents': 'read', 'id-token': 'write'})
        self.assertNotIn('secrets', cdk)
        self.assertIn('!cancelled()', cdk['if'])
        for need in cdk['needs']:
            self.assertIn('needs.' + need + ".result == 'success'", cdk['if'])
        self.assertEqual(cdk['with'], {
            'environment': 'development', 'mode': '${{ inputs.mode }}', 'approve_security_changes': False,
            'approved_sha': '', 'expected_sha': '${{ github.sha }}'})
        self.assertNotIn('secrets', str(self.dev_caller))
        self.assertNotIn('vars.', str(self.dev_caller))

    def test_development_caller_select_job_admits_only_the_allowlisted_first_dispatch_from_dev(self):
        # 認証前の検査（aws_cdk_deploy.py context）と同じ組を、CDK の検証より前の select でも要求する。
        script = next(step['run'] for step in self.dev_caller['jobs']['select']['steps']
                      if step.get('name', '').startswith('Require'))
        _, actors = deploy.development_caller(CONFIG)
        pairs = '|'.join(f'{actor_id}:{login}:1' for actor_id, login in actors.items())
        self.assertIn('\n  ' + pairs + ') ;;', re.sub(r'\n +', '\n  ', script))

        sha = 'a' * 40

        def passes(ref='refs/heads/dev', mode='diff', actor_id='370935761', login='chee-su', attempt='1',
                   diff_sha=None):
            env = {'PATH': os.environ['PATH'], 'GITHUB_REF': ref, 'MODE': mode, 'GITHUB_ACTOR_ID': actor_id,
                   'GITHUB_TRIGGERING_ACTOR': login, 'GITHUB_RUN_ATTEMPT': attempt, 'GITHUB_SHA': sha,
                   'DIFF_SHA': diff_sha if diff_sha is not None else sha if mode == 'deploy' else ''}
            return subprocess.run(['bash', '-c', script], env=env, capture_output=True, text=True).returncode == 0

        for mode in deploy.MODES:
            self.assertTrue(passes(mode=mode))
            self.assertTrue(passes(mode=mode, actor_id='54093651', login='kani3camp'))
        for changes in ({'ref': 'refs/heads/main'}, {'ref': 'refs/pull/1/merge'}, {'ref': 'refs/heads/dev2'},
                        {'mode': 'destroy'}, {'mode': ''}, {'attempt': '2'},
                        {'actor_id': '370935761', 'login': 'kani3camp'}, {'actor_id': '54093651', 'login': 'chee-su'},
                        {'actor_id': '1', 'login': 'someone'}, {'actor_id': '', 'login': ''}):
            with self.subTest(changes=changes):
                self.assertFalse(passes(**changes))
        # deploy は、差分を確かめたコミットが実行するコミットと同じときだけ進む。
        for mode, diff_sha in (('deploy', ''), ('deploy', 'b' * 40), ('deploy', sha[:7]), ('deploy', '*'),
                               ('diff', sha)):
            with self.subTest(mode=mode, diff_sha=diff_sha):
                self.assertFalse(passes(mode=mode, diff_sha=diff_sha))

    def test_owner_only_caller_keeps_its_dispatch_contract(self):
        # 旧入口（deploy-aws-cdk.yml）は DEV と本番を選べ、セキュリティ変更の承認もここでだけ受け付ける。
        inputs = self.caller['on']['workflow_dispatch']['inputs']
        self.assertEqual(set(inputs), {'environment', 'mode', 'approve_security_changes', 'approved_sha'})

    def test_pre_auth_synth_in_the_deploy_path_publishes_only_a_fixed_failure(self):
        # deploy の認証前検証（ci-infra.yml）では、合成したテンプレートと synth のエラー本文を公開ログに出さない。
        # 通常の PR の CI は従来どおり出力する。Environment の vars / secrets は synth の入力に入らない。
        infra = load(WORKFLOWS / 'ci-infra.yml')
        quiet = infra['on']['workflow_call']['inputs']['quiet_synth']
        self.assertEqual((quiet['type'], quiet['required'], quiet['default']), ('boolean', False, False))
        validate = self.caller['jobs']['validate']
        self.assertEqual(validate['with'], {'quiet_synth': True})
        self.assertNotIn('environment', validate)
        self.assertNotIn('secrets', validate)
        text = (WORKFLOWS / 'ci-infra.yml').read_text(encoding='utf-8')
        self.assertNotIn('vars.', text)
        self.assertNotIn('secrets.', text)
        callers = {}
        for path in sorted(WORKFLOWS.glob('*.yml')):
            for name, job in load(path)['jobs'].items():
                if job.get('uses') == './.github/workflows/ci-infra.yml':
                    callers[(path.name, name)] = job.get('with')
        self.assertEqual(callers, {(CALLER, 'validate'): {'quiet_synth': True},
                                   (DEV_CALLER, 'validate'): {'quiet_synth': True}, ('ci.yml', 'infra'): None})
        steps = steps_of(infra['jobs']['aws-cdk-test'])
        synth = [s for s in steps if 'cdk:synth' in s.get('run', '')]
        self.assertEqual([s.get('if') for s in synth],
                         ['${{ !inputs.quiet_synth }}', '${{ inputs.quiet_synth }}'])
        self.assertEqual(synth[0]['run'].strip(), 'pnpm cdk:synth')
        self.assertEqual(synth[1]['run'].strip().splitlines(), [
            'if ! pnpm cdk:synth --quiet >/dev/null 2>&1; then',
            '  echo "FAILURE synth-failed"',
            '  exit 1',
            'fi',
        ])

    def test_credentialed_job_checks_context_before_auth_and_identity_before_cdk(self):
        jobs = self.reusable['jobs']
        self.assertEqual(jobs['context']['permissions'], {'contents': 'read'})
        self.assertNotIn('environment', jobs['context'])
        job = jobs['cdk']
        self.assertEqual(job['needs'], 'context')
        self.assertEqual(job['environment'], '${{ needs.context.outputs.github_environment }}')
        self.assertEqual(job['permissions'], {'contents': 'read', 'id-token': 'write'})
        self.assertNotIn('secrets', str(self.reusable))
        steps = steps_of(job)
        checkout = index_of(steps, lambda s: s.get('uses', '').startswith('actions/checkout@'))
        guard = index_of(steps, lambda s: s.get('run', '').endswith('aws_cdk_deploy.py context --require-vars'))
        auth = index_of(steps, lambda s: s.get('uses', '').startswith('aws-actions/configure-aws-credentials@'))
        identity = index_of(steps, lambda s: s.get('run', '').endswith('aws_cdk_deploy.py identity'))
        run = index_of(steps, lambda s: s.get('run', '').endswith('aws_cdk_deploy.py run'))
        self.assertLess(checkout, guard)
        self.assertLess(guard, auth)
        self.assertLess(auth, identity)
        self.assertLess(identity, run)
        self.assertIs(steps[checkout]['with']['persist-credentials'], False)
        options = steps[auth]['with']
        self.assertEqual(options['role-to-assume'], '${{ vars.AWS_CDK_DEPLOY_ROLE_ARN }}')
        self.assertEqual(options['aws-region'], '${{ vars.AWS_CDK_REGION }}')
        self.assertIs(options['mask-aws-account-id'], True)
        self.assertNotIn('output-credentials', options)
        # 認証付きジョブではキャッシュを復元しない（キャッシュの内容が資格情報下の実行へ影響しないように）。
        for step in steps:
            self.assertNotIn('cache', step.get('with', {}))
        node = next(s for s in steps if s.get('uses', '').startswith('actions/setup-node@'))
        self.assertIs(node['with']['package-manager-cache'], False)
        # 日次バッチの arm64 イメージは Dockerfile.fargate でクロスコンパイルするので、エミュレーションを入れない
        # （遅いうえ、資格情報のあるジョブで動く外部イメージが増える）。Dockerfile 側の形は aws-cdk/test で検査する。
        for step in steps:
            self.assertNotRegex(str(step), r'(?i)qemu|binfmt')

    def test_credentialed_job_reads_no_package_configuration_from_the_repository_root(self):
        # pnpm・npm・Node.js は親ディレクトリの設定やモジュールも読む。直下に置いたファイルが、OIDC トークンや
        # AWS 資格情報を持つジョブで動かないように、取り出す範囲・起動のしかた・所有者の 3 つで防ぐ。
        steps = steps_of(self.reusable['jobs']['cdk'])
        checkout = next(s for s in steps if s.get('uses', '').startswith('actions/checkout@'))
        self.assertIs(checkout['with']['sparse-checkout-cone-mode'], False)
        self.assertEqual(checkout['with']['sparse-checkout'].split(),
                         ['/.github/scripts/', '/.node-version', '/aws-cdk/', '/system/'])
        commands = [s['run'] for s in steps if re.search(r'\b(pnpm|npm|npx|node)\b', s.get('run', ''))]
        self.assertEqual(commands, ['pnpm install --frozen-lockfile --ignore-workspace --ignore-pnpmfile'])
        app = json.loads((ROOT / 'aws-cdk/cdk.json').read_text(encoding='utf-8'))['app']
        runner = deploy.runner_command('development', 'diff', Path('/tmp/r'), Path('/tmp/o'))
        for command in (app.split(), runner):
            self.assertEqual(command[:2], ['node', 'node_modules/ts-node/dist/bin.js'])
        owned = {line.split()[0] for line in (ROOT / '.github/CODEOWNERS').read_text(encoding='utf-8').splitlines()
                 if line.strip() and not line.startswith('#')}
        self.assertLessEqual({'/.node-version', '/.npmrc', '/.pnpmfile.*', '/node_modules', '/package.json',
                              '/package-lock.json', '/pnpm-lock.yaml', '/pnpm-workspace.yaml', '/tsconfig*.json',
                              '/aws-cdk/', '/.github/scripts/'}, owned)

    def test_every_action_is_pinned_to_a_commit(self):
        for workflow in (self.caller, self.dev_caller, self.reusable):
            for job in workflow['jobs'].values():
                for step in job.get('steps', []):
                    if 'uses' in step:
                        self.assertRegex(step['uses'], PINNED)

    def test_credentialed_workflows_are_linted(self):
        script = (ROOT / '.github/ci-validation/validate.sh').read_text()
        line = next(l for l in script.splitlines() if '/opt/ci-tools/actionlint ' in l)
        patterns = [arg for arg in shlex.split(line) if arg.startswith('.github/workflows/')]
        # 資格情報を扱う workflow（id-token: write を持つもの）は、新設時も actionlint の対象から漏らさない。
        credentialed = {path.name for path in WORKFLOWS.glob('*.yml')
                        if any(job.get('permissions', {}).get('id-token') == 'write'
                               for job in load(path)['jobs'].values())}
        self.assertTrue({CALLER, DEV_CALLER, REUSABLE} <= credentialed)
        for name in sorted(credentialed):
            with self.subTest(workflow=name):
                self.assertTrue(any(fnmatch.fnmatch('.github/workflows/' + name, p) for p in patterns))


class AwsCdkDeployGuardTest(unittest.TestCase):
    def test_owner_first_dispatch_from_the_target_branch_passes(self):
        target = deploy.check_context(good_env(), CONFIG)
        self.assertEqual(deploy.mode_environment(target, 'deploy'), 'aws-cdk-dev-deploy')
        self.assertEqual(deploy.mode_environment(target, 'diff'), 'aws-cdk-dev-deploy')
        deploy.check_vars(good_env(), target, 'deploy')

        prod_env = good_env(AWS_CDK_TARGET='production', AWS_CDK_MODE='deploy', AWS_CDK_APPROVED_SHA='a' * 40)
        prod_target = deploy.check_context(prod_env, CONFIG)
        self.assertEqual(deploy.mode_environment(prod_target, 'deploy'), 'aws-cdk-prod-deploy')
        self.assertEqual(deploy.mode_role_name(prod_target, 'deploy'), 'youtube-study-space-aws-cdk-deploy-prod')
        deploy.check_vars(prod_env, prod_target, 'deploy')

        prod_diff = good_env(AWS_CDK_TARGET='production', AWS_CDK_MODE='diff', AWS_CDK_APPROVED_SHA='')
        prod_diff_target = deploy.check_context(prod_diff, CONFIG)
        self.assertEqual(deploy.mode_environment(prod_diff_target, 'diff'), 'aws-cdk-prod-diff')
        self.assertEqual(deploy.mode_role_name(prod_diff_target, 'diff'), 'youtube-study-space-aws-cdk-diff-prod')
        deploy.check_vars(prod_diff, prod_diff_target, 'diff')

        # diff モードで deploy ロール、または deploy モードで diff ロールを渡した場合は認証前・認証後とも拒否する。
        with self.assertRaises(deploy.Stop):
            deploy.check_vars(
                good_env(AWS_CDK_TARGET='production', AWS_CDK_MODE='diff',
                         AWS_CDK_DEPLOY_ROLE_ARN=f"arn:aws:iam::{PROD_ACCOUNT}:role/{prod_target['roleName']}"),
                prod_target, 'diff')
        with self.assertRaises(deploy.Stop):
            deploy.check_vars(
                good_env(AWS_CDK_TARGET='production', AWS_CDK_MODE='deploy',
                         AWS_CDK_DEPLOY_ROLE_ARN=f"arn:aws:iam::{PROD_ACCOUNT}:role/{prod_target['diffRoleName']}"),
                prod_target, 'deploy')
        with self.assertRaises(deploy.Stop):
            deploy.check_identity(
                {'Account': PROD_ACCOUNT,
                 'Arn': f"arn:aws:sts::{PROD_ACCOUNT}:assumed-role/{prod_target['roleName']}/s"},
                prod_diff, prod_target, 'diff')
        deploy.check_identity(
            {'Account': PROD_ACCOUNT,
             'Arn': f"arn:aws:sts::{PROD_ACCOUNT}:assumed-role/{prod_target['diffRoleName']}/s"},
            prod_diff, prod_target, 'diff')

    def test_unexpected_context_is_rejected_before_credentials(self):
        workflows = 'kani3camp/youtube-study-space/.github/workflows/'
        for changes in (
            {'AWS_CDK_TARGET': 'staging'}, {'AWS_CDK_TARGET': ''}, {'AWS_CDK_MODE': 'destroy'},
            {'AWS_CDK_MODE': 'diff', 'AWS_CDK_APPROVE_SECURITY_CHANGES': 'true'},
            {'AWS_CDK_APPROVE_SECURITY_CHANGES': 'yes'},
            # 本番では dev ブランチ・approve_security_changes・approved_sha なしの deploy・diff への approved_sha を拒否。
            {'AWS_CDK_TARGET': 'production', 'GITHUB_REF': 'refs/heads/dev',
             'GITHUB_WORKFLOW_REF': workflows + CALLER + '@refs/heads/dev'},
            {'AWS_CDK_TARGET': 'production', 'AWS_CDK_MODE': 'deploy', 'AWS_CDK_APPROVED_SHA': ''},
            {'AWS_CDK_TARGET': 'production', 'AWS_CDK_MODE': 'deploy', 'AWS_CDK_APPROVED_SHA': 'b' * 40},
            {'AWS_CDK_TARGET': 'production', 'AWS_CDK_MODE': 'deploy', 'AWS_CDK_APPROVED_SHA': 'a' * 40,
             'AWS_CDK_APPROVE_SECURITY_CHANGES': 'true'},
            {'AWS_CDK_TARGET': 'production', 'AWS_CDK_MODE': 'diff', 'AWS_CDK_APPROVED_SHA': 'a' * 40},
            {'GITHUB_EVENT_NAME': 'pull_request'}, {'GITHUB_EVENT_NAME': 'pull_request_target'},
            {'GITHUB_EVENT_NAME': 'push'}, {'GITHUB_REPOSITORY': 'someone/youtube-study-space'},
            {'GITHUB_REPOSITORY_ID': '1'}, {'GITHUB_REPOSITORY_OWNER_ID': '1'}, {'GITHUB_ACTOR_ID': '1'},
            {'GITHUB_TRIGGERING_ACTOR': 'other'}, {'GITHUB_RUN_ATTEMPT': '2'},
            # deploy の変更セット名（gha-<run id>-<attempt>）に使えない run id。
            {'GITHUB_RUN_ID': ''}, {'GITHUB_RUN_ID': '0'}, {'GITHUB_RUN_ID': '12a'},
            {'GITHUB_RUN_ID': '1' * 21}, {'GITHUB_RUN_ID': '123\n'},
            {'GITHUB_REF': 'refs/heads/main', 'GITHUB_WORKFLOW_REF': workflows + CALLER + '@refs/heads/main'},
            {'GITHUB_REF': 'refs/pull/1/merge', 'GITHUB_WORKFLOW_REF': workflows + CALLER + '@refs/pull/1/merge'},
            {'GITHUB_WORKFLOW_REF': workflows + 'ci.yml@refs/heads/dev'},
            {'AWS_CDK_EXPECTED_SHA': 'b' * 40}, {'GITHUB_SHA': 'A' * 40, 'AWS_CDK_EXPECTED_SHA': 'A' * 40},
            # セキュリティ変更の承認は、このコミットの SHA を明示したときだけ。
            {'AWS_CDK_APPROVE_SECURITY_CHANGES': 'true'},
            {'AWS_CDK_APPROVE_SECURITY_CHANGES': 'true', 'AWS_CDK_APPROVED_SHA': 'b' * 40},
            {'AWS_CDK_APPROVE_SECURITY_CHANGES': 'true', 'AWS_CDK_APPROVED_SHA': 'a' * 39},
            {'AWS_CDK_APPROVED_SHA': 'a' * 40},
        ):
            with self.subTest(changes=changes), self.assertRaises(deploy.Stop):
                deploy.check_context(good_env(**changes), CONFIG)

    def assert_stops(self, reason, env, config=CONFIG):
        with self.assertRaises(deploy.Stop) as stopped:
            deploy.check_context(env, config)
        self.assertEqual(str(stopped.exception), reason)

    def dev_caller_env(self, **changes):
        return good_env(**({'GITHUB_WORKFLOW_REF': WORKFLOW_PREFIX + DEV_CALLER + '@refs/heads/dev'} | changes))

    def test_development_caller_admits_its_allowlist_for_development_diff_and_deploy(self):
        self.assertEqual(deploy.development_caller(CONFIG),
                         (DEV_CALLER, {'54093651': 'kani3camp', '370935761': 'chee-su'}))
        for actor in (OWNER, AI):
            for mode in deploy.MODES:
                with self.subTest(actor=actor, mode=mode):
                    target = deploy.check_context(self.dev_caller_env(AWS_CDK_MODE=mode, **actor), CONFIG)
                    self.assertIs(target, CONFIG['targets']['development'])
                    self.assertEqual(deploy.mode_environment(target, mode), 'aws-cdk-dev-deploy')

    def test_owner_only_caller_rejects_the_delegated_account_on_every_target(self):
        prod = {'AWS_CDK_TARGET': 'production', 'GITHUB_REF': 'refs/heads/main',
                'GITHUB_WORKFLOW_REF': WORKFLOW_PREFIX + CALLER + '@refs/heads/main'}
        for changes in (
            AI | {'AWS_CDK_MODE': 'diff'}, AI | {'AWS_CDK_MODE': 'deploy'},
            prod | AI | {'AWS_CDK_MODE': 'diff'},
            prod | AI | {'AWS_CDK_MODE': 'deploy', 'AWS_CDK_APPROVED_SHA': 'a' * 40},
        ):
            with self.subTest(changes=changes):
                self.assert_stops('actor', good_env(**changes))
        # オーナーは旧入口で DEV・本番・セキュリティ変更の承認を従来どおり使える。
        deploy.check_context(good_env(AWS_CDK_MODE='diff', **prod), CONFIG)
        deploy.check_context(good_env(AWS_CDK_APPROVE_SECURITY_CHANGES='true', AWS_CDK_APPROVED_SHA='a' * 40),
                             CONFIG)

    def test_development_caller_never_reaches_production_or_another_ref(self):
        for actor in (OWNER, AI):
            for changes in (
                # 本番を指定しても、DEV 専用の入口は本番の ref・workflow_ref のどちらでも通らない。
                {'AWS_CDK_TARGET': 'production', 'AWS_CDK_MODE': 'diff', 'GITHUB_REF': 'refs/heads/main',
                 'GITHUB_WORKFLOW_REF': WORKFLOW_PREFIX + DEV_CALLER + '@refs/heads/main'},
                {'AWS_CDK_TARGET': 'production', 'AWS_CDK_MODE': 'deploy', 'AWS_CDK_APPROVED_SHA': 'a' * 40,
                 'GITHUB_REF': 'refs/heads/main', 'GITHUB_WORKFLOW_REF': WORKFLOW_PREFIX + DEV_CALLER + '@refs/heads/main'},
                {'AWS_CDK_TARGET': 'production', 'AWS_CDK_MODE': 'diff'},
            ):
                with self.subTest(actor=actor, changes=changes), self.assertRaises(deploy.Stop):
                    deploy.check_context(self.dev_caller_env(**(changes | actor)), CONFIG)
            for ref in ('refs/heads/main', 'refs/heads/feature', 'refs/pull/1/merge'):
                with self.subTest(actor=actor, ref=ref):
                    self.assert_stops('ref', self.dev_caller_env(
                        GITHUB_REF=ref, GITHUB_WORKFLOW_REF=WORKFLOW_PREFIX + DEV_CALLER + '@' + ref, **actor))
            # sub に入る workflow_ref が DEV 専用の入口でも、ほかの ref の定義は使わせない。
            self.assert_stops('workflow', self.dev_caller_env(
                GITHUB_WORKFLOW_REF=WORKFLOW_PREFIX + DEV_CALLER + '@refs/heads/main', **actor))
            for workflow in ('ci.yml', 'deploy-aws-cdk-dev.yaml', REUSABLE):
                with self.subTest(actor=actor, workflow=workflow):
                    self.assert_stops('workflow', good_env(
                        GITHUB_WORKFLOW_REF=WORKFLOW_PREFIX + workflow + '@refs/heads/dev', **actor))

    def test_development_caller_requires_a_matching_first_dispatch(self):
        for changes in ({'GITHUB_ACTOR_ID': '370935761', 'GITHUB_TRIGGERING_ACTOR': 'kani3camp'},
                        {'GITHUB_ACTOR_ID': '54093651', 'GITHUB_TRIGGERING_ACTOR': 'chee-su'},
                        {'GITHUB_ACTOR_ID': '370935761', 'GITHUB_TRIGGERING_ACTOR': 'CHEE-SU'}):
            with self.subTest(changes=changes):
                self.assert_stops('triggering-actor', self.dev_caller_env(**changes))
        for changes in ({'GITHUB_ACTOR_ID': '1', 'GITHUB_TRIGGERING_ACTOR': 'someone'},
                        {'GITHUB_ACTOR_ID': '', 'GITHUB_TRIGGERING_ACTOR': ''},
                        {'GITHUB_ACTOR_ID': ' 370935761', 'GITHUB_TRIGGERING_ACTOR': 'chee-su'}):
            with self.subTest(changes=changes):
                self.assert_stops('actor', self.dev_caller_env(**changes))
        self.assert_stops('run-attempt', self.dev_caller_env(GITHUB_RUN_ATTEMPT='2', **AI))
        for event in ('pull_request', 'pull_request_target', 'push', 'workflow_call'):
            with self.subTest(event=event):
                self.assert_stops('event', self.dev_caller_env(GITHUB_EVENT_NAME=event, **AI))
        self.assert_stops('sha', self.dev_caller_env(AWS_CDK_EXPECTED_SHA='b' * 40, **AI))

    def test_security_approval_is_owner_only_through_the_owner_only_caller(self):
        # 権限を広げる変更の承認は、DEV 専用の入口では誰が起動しても受け付けない（入口の定義にも入力がない）。
        approve = {'AWS_CDK_APPROVE_SECURITY_CHANGES': 'true', 'AWS_CDK_APPROVED_SHA': 'a' * 40}
        for actor in (OWNER, AI):
            with self.subTest(actor=actor):
                self.assert_stops('security-approval-requires-owner', self.dev_caller_env(**(approve | actor)))
        self.assert_stops('actor', good_env(**(approve | AI)))
        deploy.check_context(good_env(**approve), CONFIG)

    def test_malformed_development_caller_contract_stops_every_caller_before_credentials(self):
        # 正本の JSON が規則から外れたら、DEV 専用の入口だけでなくオーナー専用の入口も認証前に止める（fail closed）。
        self.assertGreater(len(INVALID_DEV_CALLERS), 0)
        for invalid in INVALID_DEV_CALLERS:
            config = json.loads(json.dumps(CONFIG))
            config['developmentCaller'] = invalid['developmentCaller']
            with self.subTest(case=invalid['case']):
                with self.assertRaises(deploy.Stop):
                    deploy.development_caller(config)
                with self.assertRaises(deploy.Stop):
                    deploy.check_context(self.dev_caller_env(**AI), config)
                with self.assertRaises(deploy.Stop):
                    deploy.check_context(good_env(), config)
        config = json.loads(json.dumps(CONFIG))
        del config['developmentCaller']
        with self.assertRaises(deploy.Stop):
            deploy.development_caller(config)

    def test_security_approval_is_bound_to_this_commit(self):
        target, mode, approve = deploy.selection(good_env(
            AWS_CDK_APPROVE_SECURITY_CHANGES='true', AWS_CDK_APPROVED_SHA='a' * 40), CONFIG)
        self.assertEqual((mode, approve), ('deploy', True))
        # 最上位 workflow の select ジョブ（資格情報なし）でも同じ規則で止まることを、実際のスクリプトで確かめる。
        script = next(step['run'] for step in load(WORKFLOWS / CALLER)['jobs']['select']['steps']
                      if step.get('name', '').startswith('Require'))
        sha = 'a' * 40
        for target_name, ref, mode, approve, approved, ok in (
            ('development', 'refs/heads/dev', 'deploy', 'false', '', True),
            ('development', 'refs/heads/dev', 'diff', 'false', '', True),
            ('development', 'refs/heads/dev', 'deploy', 'true', sha, True),
            ('development', 'refs/heads/dev', 'deploy', 'true', '', False),
            ('development', 'refs/heads/dev', 'deploy', 'true', 'b' * 40, False),
            ('development', 'refs/heads/dev', 'deploy', 'false', sha, False),
            ('development', 'refs/heads/dev', 'diff', 'true', sha, False),
            ('production', 'refs/heads/main', 'diff', 'false', '', True),
            ('production', 'refs/heads/main', 'deploy', 'false', sha, True),
            ('production', 'refs/heads/main', 'deploy', 'false', '', False),
            ('production', 'refs/heads/main', 'deploy', 'false', 'b' * 40, False),
            ('production', 'refs/heads/main', 'deploy', 'true', sha, False),
            ('production', 'refs/heads/main', 'diff', 'false', sha, False),
            ('production', 'refs/heads/dev', 'diff', 'false', '', False),
            ('development', 'refs/heads/main', 'diff', 'false', '', False),
        ):
            env = {'PATH': os.environ.get('PATH', os.defpath), 'TARGET': target_name,
                   'GITHUB_REF': ref, 'GITHUB_SHA': sha, 'MODE': mode,
                   'APPROVE_SECURITY_CHANGES': approve, 'APPROVED_SHA': approved}
            with self.subTest(target=target_name, ref=ref, mode=mode, approve=approve, approved=approved):
                result = subprocess.run(['bash', '-c', script], env=env, capture_output=True)
                self.assertEqual(result.returncode == 0, ok)
        call = load(WORKFLOWS / CALLER)['jobs']['cdk']['with']
        self.assertEqual(call['approved_sha'], '${{ inputs.approved_sha }}')

    def test_the_deploy_targets_are_pinned_to_expected_accounts_and_regions(self):
        dev = CONFIG['targets']['development']
        prod = CONFIG['targets']['production']
        self.assertEqual((dev['account'], dev['region']), (DEV_ACCOUNT, 'ap-northeast-1'))
        self.assertEqual((prod['account'], prod['region']), (PROD_ACCOUNT, 'ap-northeast-1'))
        self.assertEqual(prod['githubEnvironment'], 'aws-cdk-prod-deploy')
        self.assertEqual(prod['diffGithubEnvironment'], 'aws-cdk-prod-diff')
        self.assertEqual(prod['roleName'], 'youtube-study-space-aws-cdk-deploy-prod')
        self.assertEqual(prod['diffRoleName'], 'youtube-study-space-aws-cdk-diff-prod')
        self.assertEqual(prod['diffFilePublishingRoleName'], 'youtube-study-space-aws-cdk-file-diff-prod')
        self.assertEqual(prod['stackRoleName'], 'youtube-study-space-aws-cdk-stack-prod')
        self.assertEqual(prod['diffStackRoleName'], 'youtube-study-space-aws-cdk-stack-diff-prod')
        self.assertEqual(prod['executionRoleName'], 'youtube-study-space-aws-cdk-cfn-exec-prod')
        self.assertEqual(prod['sfnBoundaryPolicyName'], 'youtube-study-space-aws-cdk-sfn-boundary-prod')

    def test_production_stack_execution_role_must_be_switched_from_admin_bootstrap(self):
        prod = CONFIG['targets']['production']
        good_stack_id = f'arn:aws:cloudformation:ap-northeast-1:{PROD_ACCOUNT}:stack/AwsCdkStack/1111-2222'
        good_role = f"arn:aws:iam::{PROD_ACCOUNT}:role/{prod['executionRoleName']}"
        deploy.check_stack_execution_role(
            {'Stacks': [{'StackId': good_stack_id, 'RoleARN': good_role}]}, CONFIG, prod)
        # DEV は専用実行ロール未設定なので no-op。
        deploy.check_stack_execution_role({}, CONFIG, CONFIG['targets']['development'])
        for response in (
            {},
            {'Stacks': []},
            {'Stacks': [{'StackId': good_stack_id}]},
            {'Stacks': [{'StackId': good_stack_id,
                         'RoleARN': f'arn:aws:iam::{PROD_ACCOUNT}:role/cdk-hnb659fds-cfn-exec-role-{PROD_ACCOUNT}-ap-northeast-1'}]},
            {'Stacks': [{'StackId': good_stack_id,
                         'RoleARN': f"arn:aws:iam::{DEV_ACCOUNT}:role/{prod['executionRoleName']}"}]},
            {'Stacks': [{'StackId': f'arn:aws:cloudformation:ap-northeast-1:{PROD_ACCOUNT}:stack/OtherStack/1111',
                         'RoleARN': good_role}]},
            {'Stacks': [{'StackId': good_stack_id, 'RoleARN': good_role},
                        {'StackId': good_stack_id, 'RoleARN': good_role}]},
        ):
            with self.subTest(response=response), self.assertRaises(deploy.Stop):
                deploy.check_stack_execution_role(response, CONFIG, prod)

    def test_aws_cli_timeout_and_oserror_stop_with_fixed_codes_without_traceback(self):
        prod_env = good_env(AWS_CDK_TARGET='production', AWS_CDK_MODE='deploy', AWS_CDK_APPROVED_SHA='a' * 40)
        prod_target = CONFIG['targets']['production']
        caller_ok = subprocess.CompletedProcess(
            args=['aws'], returncode=0,
            stdout=f'{{"Account":"{PROD_ACCOUNT}","Arn":"arn:aws:sts::{PROD_ACCOUNT}:assumed-role/{prod_target["roleName"]}/s"}}',
            stderr='')
        assume_ok = subprocess.CompletedProcess(
            args=['aws'], returncode=0,
            stdout='{"Credentials":{"AccessKeyId":"AKIA","SecretAccessKey":"S","SessionToken":"T"}}',
            stderr='')

        for exc in (subprocess.TimeoutExpired(cmd=['aws'], timeout=60), OSError('aws not found')):
            cases = [
                ('identity-call', [exc]),
                ('stack-role-assume', [caller_ok, exc]),
                ('stack-execution-role', [caller_ok, assume_ok, exc]),
            ]
            for expected_code, side_effect in cases:
                with self.subTest(exc=type(exc).__name__, expected_code=expected_code):
                    stderr = io.StringIO()
                    stdout = io.StringIO()
                    with mock.patch.dict(os.environ, prod_env, clear=True), \
                            mock.patch.object(deploy.subprocess, 'run', side_effect=side_effect), \
                            contextlib.redirect_stdout(stdout), contextlib.redirect_stderr(stderr):
                        rc = deploy.main(['aws_cdk_deploy.py', 'identity'])
                    self.assertEqual(rc, 1)
                    self.assertEqual(stdout.getvalue(), '')
                    self.assertEqual(stderr.getvalue(), f'::error::AWS CDK deploy stopped: {expected_code}\n')

    def test_environment_variables_must_name_the_pinned_dev_account_region_and_role(self):
        target = CONFIG['targets']['development']
        role = target['roleName']
        for changes in (
            {'AWS_CDK_ACCOUNT_ID': ''}, {'AWS_CDK_ACCOUNT_ID': '12345'},
            # 本番アカウントに同名ロールを作って DEV の Environment に設定した場合（整合していても拒否する）。
            {'AWS_CDK_ACCOUNT_ID': PROD_ACCOUNT, 'AWS_CDK_DEPLOY_ROLE_ARN': f'arn:aws:iam::{PROD_ACCOUNT}:role/{role}'},
            {'AWS_CDK_DEPLOY_ROLE_ARN': f'arn:aws:iam::{PROD_ACCOUNT}:role/{role}'},
            {'AWS_CDK_DEPLOY_ROLE_ARN': f'arn:aws:iam::{DEV_ACCOUNT}:role/Admin'},
            {'AWS_CDK_REGION': ''}, {'AWS_CDK_REGION': 'us-east-1'}, {'AWS_CDK_REGION': 'ap-northeast-1; echo'},
        ):
            with self.subTest(changes=changes), self.assertRaises(deploy.Stop):
                deploy.check_vars(good_env(**changes), target)

    def test_authenticated_identity_must_be_the_contract_role_in_the_expected_account(self):
        target = CONFIG['targets']['development']
        role = target['roleName']
        deploy.check_identity({'Account': DEV_ACCOUNT,
                               'Arn': f'arn:aws:sts::{DEV_ACCOUNT}:assumed-role/{role}/aws-cdk-1'},
                              good_env(), target)
        for identity, env in (
            ({'Account': PROD_ACCOUNT, 'Arn': f'arn:aws:sts::{PROD_ACCOUNT}:assumed-role/{role}/s'}, good_env()),
            # 変数を本番に揃えても、正本の DEV アカウントと照合する。
            ({'Account': PROD_ACCOUNT, 'Arn': f'arn:aws:sts::{PROD_ACCOUNT}:assumed-role/{role}/s'},
             good_env(AWS_CDK_ACCOUNT_ID=PROD_ACCOUNT)),
            ({'Account': DEV_ACCOUNT, 'Arn': f'arn:aws:sts::{DEV_ACCOUNT}:assumed-role/Other/s'}, good_env()),
            ({'Account': DEV_ACCOUNT, 'Arn': f'arn:aws:sts::{DEV_ACCOUNT}:assumed-role/{role}/'}, good_env()),
            ({'Account': DEV_ACCOUNT, 'Arn': f'arn:aws:iam::{DEV_ACCOUNT}:user/admin'}, good_env()),
            # 認証後に CDK・AWS CLI が使うリージョンも正本と一致させる。
            ({'Account': DEV_ACCOUNT, 'Arn': f'arn:aws:sts::{DEV_ACCOUNT}:assumed-role/{role}/s'},
             good_env(AWS_REGION='us-east-1')),
            ({'Account': DEV_ACCOUNT, 'Arn': f'arn:aws:sts::{DEV_ACCOUNT}:assumed-role/{role}/s'},
             good_env(AWS_DEFAULT_REGION='us-east-1')),
            ({'Account': DEV_ACCOUNT, 'Arn': f'arn:aws:sts::{DEV_ACCOUNT}:assumed-role/{role}/s'},
             {k: v for k, v in good_env().items() if k != 'AWS_REGION'}),
        ):
            with self.subTest(identity=identity), self.assertRaises(deploy.Stop):
                deploy.check_identity(identity, env, target)

    # 公開してよい行の完全な列挙（aws-cdk/test/github-deploy-runner.test.ts と同じ）。
    ALLOWED_LINES = {
        'NO_CHANGES', 'CHANGES_PRESENT', 'CHANGES UNKNOWN', 'SECURITY_CHANGES', 'RESULT ok', 'RESULT failed',
        'FAILURE security-approval-required', 'FAILURE disallowed-production-change',
        'FAILURE execution-role-unverified',
        'FAILURE unexpected-prompt', 'FAILURE prompt-declined',
        'FAILURE synth-failed', 'FAILURE authentication-failed', 'FAILURE bootstrap-required',
        'FAILURE change-set-creation-failed', 'FAILURE asset-build-failed', 'FAILURE asset-publish-failed',
        'FAILURE stack-deployment-failed', 'FAILURE access-denied', 'FAILURE cloudformation-validation-error',
        'FAILURE throttled', 'FAILURE unclassified',
    }
    SECRET = 'Zq9SecretValue123'

    def test_published_lines_are_exactly_the_fixed_codes_of_both_sides(self):
        self.assertEqual(deploy.PUBLISHED_LINES, self.ALLOWED_LINES)
        runner = (ROOT / 'aws-cdk/lib/github-deploy-runner.ts').read_text(encoding='utf-8')
        block = runner[runner.index('export const FAILURE_CODES = ['):runner.index('] as const')]
        self.assertEqual(tuple(re.findall(r"'([a-z-]+)'", block)), deploy.FAILURE_CODES)

    def test_runner_is_the_toolkit_lib_entry_for_the_application_stack(self):
        command = deploy.runner_command('development', 'diff', Path('/tmp/r'), Path('/tmp/o'))
        self.assertEqual(command, ['node', 'node_modules/ts-node/dist/bin.js', '--prefer-ts-exts', 'bin/github-deploy.ts',
                                   'development', 'diff', '/tmp/r', '/tmp/o'])
        self.assertTrue((ROOT / 'aws-cdk/bin/github-deploy.ts').is_file())
        # CDK CLI を呼ばない（出力の文字列を解析する経路を作らない）。
        self.assertNotIn('cdk', command[:3])

    # 別プロセスで deploy.run() を動かし、そのプロセスの fd 1 / 2 に実際に書かれたバイト列を捕まえる。
    # sys.stdout の差し替えでは、子プロセスや os.write が fd に直接書いたものを見落とすため。
    RUN_IN_PROCESS = (
        'import importlib.util, json, sys\n'
        'spec = importlib.util.spec_from_file_location("aws_cdk_deploy", sys.argv[1])\n'
        'deploy = importlib.util.module_from_spec(spec)\n'
        'spec.loader.exec_module(deploy)\n'
        'target = deploy.load_config()["targets"]["development"]\n'
        'def command(target_name, mode, result_file, outdir):\n'
        '    return [sys.executable, "-I", "-c", sys.argv[2], str(result_file), str(outdir)]\n'
        'sys.exit(deploy.run("development", target, sys.argv[3], command))\n'
    )

    def fake_runner_script(self, result: str | None, returncode: int) -> str:
        """CDK の代わりに、秘密値を stdout / stderr / fd / 孫プロセス / GitHub のファイルコマンドへ出し、指定した結果を書く。"""
        return (
            'import os, sys, subprocess\n'
            f'print({self.SECRET!r}); print({self.SECRET!r}, file=sys.stderr)\n'
            f'os.write(1, b"{self.SECRET}\\n"); os.write(2, b"{self.SECRET}\\n")\n'
            f'subprocess.run(["sh", "-c", "echo docker build {self.SECRET}; echo {self.SECRET} >&2"])\n'
            'for name in ("GITHUB_STEP_SUMMARY", "GITHUB_OUTPUT", "GITHUB_ENV", "GITHUB_PATH", "GITHUB_STATE"):\n'
            '    if os.environ.get(name):\n'
            f'        open(os.environ[name], "a").write({self.SECRET!r} + "\\n")\n'
            'os.makedirs(sys.argv[2], exist_ok=True)\n'
            f'result = {result!r}\n'
            'if result is not None:\n'
            '    open(sys.argv[1], "w").write(result)\n'
            f'sys.exit({returncode})\n'
        )

    def run_fake(self, result, returncode, mode='diff'):
        with tempfile.TemporaryDirectory() as work:
            files = {name: Path(work) / name for name in deploy.RUNNER_DROPPED_ENV}
            for path in files.values():
                path.write_bytes(b'')
            process = subprocess.run(
                [sys.executable, '-I', '-c', self.RUN_IN_PROCESS,
                 str(ROOT / '.github/scripts/aws_cdk_deploy.py'), self.fake_runner_script(result, returncode),
                 mode],
                env={**os.environ, **{name: str(path) for name, path in files.items()}},
                stdin=subprocess.DEVNULL, capture_output=True, timeout=60, check=False)
            written = {name: path.read_bytes() for name, path in files.items()}
        self.assertNotIn(self.SECRET.encode(), process.stdout + process.stderr)
        self.assertEqual(process.stderr, b'')
        lines = process.stdout.decode('ascii').splitlines()
        self.assertLessEqual(set(lines), self.ALLOWED_LINES)
        # ランナーには GitHub のファイルコマンドを渡さないので、ランナーが書こうとした値はどこにも残らない。
        # Job Summary にあるのは、ログに出した行と固定の説明だけ。ほかのファイルには何も書かれない。
        summary = written.pop('GITHUB_STEP_SUMMARY')
        self.assertNotIn(self.SECRET.encode(), summary)
        self.assertEqual(summary.decode('utf-8'), deploy.summary_text(lines, mode))
        for name, content in written.items():
            self.assertEqual(content, b'', name)
        return process.returncode, lines

    def test_four_runner_outcomes_are_published_as_fixed_codes_only(self):
        for result, returncode, expected_code in (
            ('NO_CHANGES\nRESULT ok\n', 0, 0),
            ('CHANGES_PRESENT\nRESULT ok\n', 0, 0),
            ('CHANGES_PRESENT\nSECURITY_CHANGES\nRESULT ok\n', 0, 0),
            ('CHANGES UNKNOWN\nSECURITY_CHANGES\nRESULT ok\n', 0, 0),
            ('CHANGES_PRESENT\nSECURITY_CHANGES\nFAILURE security-approval-required\nRESULT failed\n', 1, 1),
            ('FAILURE change-set-creation-failed\nRESULT failed\n', 1, 1),
        ):
            for mode in deploy.MODES:
                with self.subTest(result=result, mode=mode):
                    code, lines = self.run_fake(result, returncode, mode)
                    self.assertEqual(code, expected_code)
                    self.assertEqual(lines, result.splitlines())

    def test_summary_explains_every_published_line_with_fixed_text(self):
        for mode in deploy.MODES:
            for line in sorted(self.ALLOWED_LINES):
                with self.subTest(mode=mode, line=line):
                    heading, blank, header, rule, row, *rest = deploy.summary_text([line], mode).split('\n')
                    self.assertEqual((heading, blank, header, rule, rest),
                                     (f'### AWS CDK {mode} の結果', '', '| 行 | 説明 |', '| --- | --- |', ['', '']))
                    self.assertRegex(row, rf'^\| `{re.escape(line)}` \| [^|\n]+ \|$')

    def test_summary_does_not_overstate_what_a_line_means(self):
        def row(line, mode):
            return deploy.summary_text([line], mode).splitlines()[4]

        self.assertEqual(row('NO_CHANGES', 'diff'), '| `NO_CHANGES` | 変更なし |')
        for mode in deploy.MODES:
            # 変更の有無が分からないことを、変更なしと読ませない。
            self.assertIn('変更の有無を確定できない（「変更なし」ではない）', row('CHANGES UNKNOWN', mode))
            self.assertIn('種類が分からない権限の変更も含む', row('SECURITY_CHANGES', mode))
        # diff の成功を、配備の成功と読ませない。
        self.assertIn('配備はしていない', row('RESULT ok', 'diff'))
        self.assertIn('配備に成功', row('RESULT ok', 'deploy'))
        # deploy の失敗を、何も変わっていないと読ませない。
        self.assertIn('AWS 側で確かめる', row('RESULT failed', 'deploy'))

    def test_missing_or_unwritable_summary_changes_neither_the_log_nor_the_result(self):
        with tempfile.TemporaryDirectory() as work:
            destinations = [None, '', work, str(Path(work) / 'missing/summary')]
            if os.path.exists('/dev/full'):
                destinations.append('/dev/full')  # 開けるが、書き込みで失敗する
            for destination in destinations:
                for result, returncode in (
                    ('CHANGES_PRESENT\nRESULT ok\n', 0),
                    ('FAILURE stack-deployment-failed\nRESULT failed\n', 1),
                ):
                    with self.subTest(destination=destination, result=result):
                        env = {name: value for name, value in os.environ.items()
                               if name not in deploy.RUNNER_DROPPED_ENV}
                        if destination is not None:
                            env['GITHUB_STEP_SUMMARY'] = destination
                        process = subprocess.run(
                            [sys.executable, '-I', '-c', self.RUN_IN_PROCESS,
                             str(ROOT / '.github/scripts/aws_cdk_deploy.py'),
                             self.fake_runner_script(result, returncode), 'deploy'],
                            env=env, stdin=subprocess.DEVNULL, capture_output=True, timeout=60, check=False)
                        self.assertEqual((process.returncode, process.stdout.decode('ascii'), process.stderr),
                                         (returncode, result, b''))

    def test_contradictory_line_combinations_are_unclassified(self):
        for result, returncode in (
            ('RESULT ok\n', 0),  # 成功したのに変更の状態がない
            ('NO_CHANGES\nCHANGES_PRESENT\nRESULT ok\n', 0),  # 変更の状態が 2 つ
            ('NO_CHANGES\nCHANGES UNKNOWN\nFAILURE throttled\nRESULT failed\n', 1),
            ('FAILURE change-set-creation-failed\nFAILURE access-denied\nRESULT failed\n', 1),  # FAILURE が 2 つ
            ('NO_CHANGES\nFAILURE throttled\nRESULT ok\n', 0),  # FAILURE があるのに RESULT ok
            ('NO_CHANGES\nRESULT failed\n', 1),  # FAILURE がないのに RESULT failed
            ('RESULT failed\n', 1),
            ('NO_CHANGES\nSECURITY_CHANGES\nRESULT ok\n', 0),  # 変更なしなのに権限の拡大
            ('SECURITY_CHANGES\nFAILURE security-approval-required\nRESULT failed\n', 1),
        ):
            with self.subTest(result=result, returncode=returncode):
                self.assertFalse(deploy.publishable(result.splitlines(), returncode))
                code, lines = self.run_fake(result, returncode)
                self.assertEqual((code, lines), (1, ['FAILURE unclassified', 'RESULT failed']))

    def test_runner_gets_no_github_file_commands_and_the_pinned_region(self):
        target = CONFIG['targets']['development']
        environ = {'PATH': '/usr/bin', 'GITHUB_SHA': 'a' * 40, 'AWS_REGION': 'us-east-1',
                   **{name: '/tmp/x' for name in deploy.RUNNER_DROPPED_ENV}}
        env = deploy.runner_env(target, environ)
        self.assertEqual(set(deploy.RUNNER_DROPPED_ENV),
                         {'GITHUB_STEP_SUMMARY', 'GITHUB_OUTPUT', 'GITHUB_ENV', 'GITHUB_PATH', 'GITHUB_STATE'})
        self.assertEqual(env, {'PATH': '/usr/bin', 'GITHUB_SHA': 'a' * 40,
                               'AWS_REGION': 'ap-northeast-1', 'AWS_DEFAULT_REGION': 'ap-northeast-1'})

    def test_unexpected_runner_results_are_never_published(self):
        for result, returncode in (
            (None, 1),  # 結果ファイルがない
            (None, 0),
            ('', 0),
            ('NO_CHANGES\nRESULT ok', 0),  # 改行で終わらない
            (f'NO_CHANGES\n{self.SECRET}\nRESULT ok\n', 0),  # 許可していない行
            (f'FAILURE {self.SECRET}\nRESULT failed\n', 1),
            ('NO_CHANGES\nRESULT ok\n', 1),  # 終了コードと結果が食い違う
            ('FAILURE unclassified\nRESULT failed\n', 0),
            ('RESULT ok\nRESULT ok\n', 0),  # 重複
            ('RESULT ok\nNO_CHANGES\n', 0),  # RESULT が最後にない
            ('NO_CHANGES\n' * 2000 + 'RESULT ok\n', 0),  # 大きすぎる
            ('NO_CHANGES\r\nRESULT ok\n', 0),
        ):
            with self.subTest(result=result, returncode=returncode):
                code, lines = self.run_fake(result, returncode)
                self.assertEqual((code, lines), (1, ['FAILURE unclassified', 'RESULT failed']))

    def test_result_and_cdk_out_live_in_a_temporary_directory_that_is_removed(self):
        seen = []

        def command(target_name, mode, result_file, outdir):
            seen.append((result_file, outdir))
            script = ('import os, sys; os.makedirs(sys.argv[2]); open(os.path.join(sys.argv[2], "t"), "w").write("x");'
                      ' open(sys.argv[1], "w").write("NO_CHANGES\\nRESULT ok\\n")')
            return [sys.executable, '-I', '-c', script, str(result_file), str(outdir)]

        target = CONFIG['targets']['development']
        # CI で動かしたときに、このテスト自身の Job Summary へ書かない。
        with mock.patch.dict(os.environ, {'GITHUB_STEP_SUMMARY': ''}), contextlib.redirect_stdout(io.StringIO()):
            self.assertEqual(deploy.run('development', target, 'deploy', command), 0)
        result_file, outdir = seen[0]
        self.assertEqual(outdir.parent, result_file.parent)
        self.assertNotEqual(outdir.parent, deploy.CDK_DIR)
        self.assertFalse(result_file.parent.exists())


if __name__ == '__main__':
    unittest.main()
