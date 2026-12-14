"""AWS CDK を GitHub Actions + OIDC でデプロイする経路の認証境界をテストする。

目的: 公開リポジトリで、PR（fork を含む）から AWS 認証へ到達する経路、別ブランチ・別 workflow・別 actor からの
デプロイ、Environment の変数の取り違え、AwsCdkStack 以外（OIDC 信頼スタック）への deploy を防ぐ。
信頼ポリシー側（aud・sub・actor_id の完全一致、bootstrap ロールへの AssumeRole のみ）は
aws-cdk/test/github-oidc-deploy.test.ts が合成結果に対して固定する。
使われる場面: CI Repository ワークフローの contracts 検査(.github/ci-validation/validate.sh が `unittest discover -p 'test_ci_*.py'` で実行)。ローカルでも同じ方法で実行できる。
失敗したとき: CI Repository が失敗し、PRをマージできない。
"""
import fnmatch
import importlib.util
import re
import shlex
import unittest

from test_ci_workflows import ROOT, load

WORKFLOWS = ROOT / '.github/workflows'
spec = importlib.util.spec_from_file_location('aws_cdk_deploy', ROOT / '.github/scripts/aws_cdk_deploy.py')
deploy = importlib.util.module_from_spec(spec)
spec.loader.exec_module(deploy)
CONFIG = deploy.load_config()
CALLER = CONFIG['callerWorkflow']
REUSABLE = CONFIG['reusableWorkflow']
PINNED = re.compile(r'^[A-Za-z0-9_.-]+/[A-Za-z0-9_./-]+@[0-9a-f]{40}$')


def good_env(**changes):
    target = CONFIG['targets']['development']
    env = {
        'AWS_CDK_TARGET': 'development', 'AWS_CDK_MODE': 'deploy',
        'AWS_CDK_APPROVE_SECURITY_CHANGES': 'false', 'AWS_CDK_EXPECTED_SHA': 'a' * 40,
        'GITHUB_EVENT_NAME': 'workflow_dispatch', 'GITHUB_REPOSITORY': 'kani3camp/youtube-study-space',
        'GITHUB_REPOSITORY_ID': '340900071', 'GITHUB_REPOSITORY_OWNER_ID': '54093651',
        'GITHUB_ACTOR_ID': '54093651', 'GITHUB_TRIGGERING_ACTOR': 'kani3camp', 'GITHUB_RUN_ATTEMPT': '1',
        'GITHUB_REF': 'refs/heads/dev', 'GITHUB_SHA': 'a' * 40,
        'GITHUB_WORKFLOW_REF': 'kani3camp/youtube-study-space/.github/workflows/' + CALLER + '@refs/heads/dev',
        'AWS_CDK_ACCOUNT_ID': '111111111111', 'AWS_CDK_REGION': 'ap-northeast-1',
        'AWS_CDK_DEPLOY_ROLE_ARN': 'arn:aws:iam::111111111111:role/' + target['roleName'],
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
        self.reusable = load(WORKFLOWS / REUSABLE)

    def test_only_manual_dispatch_reaches_the_reusable_workflow(self):
        self.assertEqual(set(self.caller['on']), {'workflow_dispatch'})
        self.assertEqual(self.caller['permissions'], {'contents': 'read'})
        self.assertEqual(set(self.reusable['on']), {'workflow_call'})
        self.assertEqual(self.reusable['permissions'], {'contents': 'read'})
        callers = []
        for path in sorted(WORKFLOWS.glob('*.yml')):
            for name, job in load(path)['jobs'].items():
                if job.get('uses') == './.github/workflows/' + REUSABLE:
                    callers.append((path.name, name))
        self.assertEqual(callers, [(CALLER, 'cdk')])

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
        qemu = next(s for s in steps if s.get('uses', '').startswith('docker/setup-qemu-action@'))
        self.assertIs(qemu['with']['cache-image'], False)
        self.assertRegex(qemu['with']['image'], r'@sha256:[0-9a-f]{64}$')

    def test_every_action_is_pinned_to_a_commit(self):
        for workflow in (self.caller, self.reusable):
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
        self.assertTrue({CALLER, REUSABLE} <= credentialed)
        for name in sorted(credentialed):
            with self.subTest(workflow=name):
                self.assertTrue(any(fnmatch.fnmatch('.github/workflows/' + name, p) for p in patterns))


class AwsCdkDeployGuardTest(unittest.TestCase):
    def test_owner_first_dispatch_from_the_target_branch_passes(self):
        target = deploy.check_context(good_env(), CONFIG)
        self.assertEqual(target['githubEnvironment'], 'aws-cdk-dev-deploy')
        deploy.check_vars(good_env(), target)

    def test_unexpected_context_is_rejected_before_credentials(self):
        workflows = 'kani3camp/youtube-study-space/.github/workflows/'
        for changes in (
            {'AWS_CDK_TARGET': 'production'}, {'AWS_CDK_TARGET': ''}, {'AWS_CDK_MODE': 'destroy'},
            {'AWS_CDK_MODE': 'diff', 'AWS_CDK_APPROVE_SECURITY_CHANGES': 'true'},
            {'AWS_CDK_APPROVE_SECURITY_CHANGES': 'yes'},
            {'GITHUB_EVENT_NAME': 'pull_request'}, {'GITHUB_EVENT_NAME': 'pull_request_target'},
            {'GITHUB_EVENT_NAME': 'push'}, {'GITHUB_REPOSITORY': 'someone/youtube-study-space'},
            {'GITHUB_REPOSITORY_ID': '1'}, {'GITHUB_REPOSITORY_OWNER_ID': '1'}, {'GITHUB_ACTOR_ID': '1'},
            {'GITHUB_TRIGGERING_ACTOR': 'other'}, {'GITHUB_RUN_ATTEMPT': '2'},
            {'GITHUB_REF': 'refs/heads/main', 'GITHUB_WORKFLOW_REF': workflows + CALLER + '@refs/heads/main'},
            {'GITHUB_REF': 'refs/pull/1/merge', 'GITHUB_WORKFLOW_REF': workflows + CALLER + '@refs/pull/1/merge'},
            {'GITHUB_WORKFLOW_REF': workflows + 'ci.yml@refs/heads/dev'},
            {'AWS_CDK_EXPECTED_SHA': 'b' * 40}, {'GITHUB_SHA': 'A' * 40, 'AWS_CDK_EXPECTED_SHA': 'A' * 40},
        ):
            with self.subTest(changes=changes), self.assertRaises(deploy.Stop):
                deploy.check_context(good_env(**changes), CONFIG)

    def test_environment_variables_must_name_the_contract_role(self):
        target = CONFIG['targets']['development']
        for changes in (
            {'AWS_CDK_ACCOUNT_ID': ''}, {'AWS_CDK_ACCOUNT_ID': '12345'},
            {'AWS_CDK_DEPLOY_ROLE_ARN': 'arn:aws:iam::222222222222:role/' + target['roleName']},
            {'AWS_CDK_DEPLOY_ROLE_ARN': 'arn:aws:iam::111111111111:role/Admin'},
            {'AWS_CDK_REGION': ''}, {'AWS_CDK_REGION': 'ap-northeast-1; echo'},
        ):
            with self.subTest(changes=changes), self.assertRaises(deploy.Stop):
                deploy.check_vars(good_env(**changes), target)

    def test_authenticated_identity_must_be_the_contract_role_in_the_expected_account(self):
        target = CONFIG['targets']['development']
        role = target['roleName']
        deploy.check_identity({'Account': '111111111111',
                               'Arn': f'arn:aws:sts::111111111111:assumed-role/{role}/aws-cdk-1'},
                              good_env(), target)
        for identity in (
            {'Account': '222222222222', 'Arn': f'arn:aws:sts::222222222222:assumed-role/{role}/s'},
            {'Account': '111111111111', 'Arn': 'arn:aws:sts::111111111111:assumed-role/Other/s'},
            {'Account': '111111111111', 'Arn': f'arn:aws:sts::111111111111:assumed-role/{role}/'},
            {'Account': '111111111111', 'Arn': 'arn:aws:iam::111111111111:user/admin'},
        ):
            with self.subTest(identity=identity), self.assertRaises(deploy.Stop):
                deploy.check_identity(identity, good_env(), target)

    def test_cdk_runs_only_the_application_stack_and_gates_security_changes(self):
        target = CONFIG['targets']['development']
        stack = CONFIG['stackName']
        parameters = []
        for key, value in target['parameters'].items():
            parameters += ['--parameters', f'{stack}:{key}={value}']
        self.assertEqual(deploy.cdk_command(CONFIG, target, 'diff', False),
                         ['pnpm', 'exec', 'cdk', 'diff', stack, '--exclusively', *parameters])
        self.assertEqual(deploy.cdk_command(CONFIG, target, 'deploy', False),
                         ['pnpm', 'exec', 'cdk', 'deploy', stack, '--exclusively', *parameters,
                          '--require-approval', 'broadening', '--progress', 'events'])
        approved = deploy.cdk_command(CONFIG, target, 'deploy', True)
        self.assertEqual(approved[approved.index('--require-approval') + 1], 'never')
        for command in (deploy.cdk_command(CONFIG, target, 'deploy', True),
                        deploy.cdk_command(CONFIG, target, 'diff', False)):
            self.assertNotIn(target['trustStackName'], command)
            self.assertFalse({'--all', '--yes', '-v', '--verbose', '--debug', '--trace'} & set(command))

    def test_only_stack_output_values_are_omitted_from_the_public_log(self):
        stack = CONFIG['stackName']
        lines = ['Stack AwsCdkStack\n', 'IAM Statement Changes\n', ' ✅  AwsCdkStack\n', 'Outputs:\n',
                 f'{stack}.ApiEndpointUrl = https://example.execute-api.ap-northeast-1.amazonaws.com/default/\n',
                 f'{stack}.BatchVpcId = vpc-0123\n', 'Stack ARN:\n', 'arn:aws:cloudformation:***\n']
        written = []
        deploy.filter_outputs(lines, stack, written.append)
        log = ''.join(written)
        self.assertNotIn('execute-api', log)
        self.assertNotIn('vpc-0123', log)
        self.assertIn('IAM Statement Changes', log)
        self.assertIn('(stack outputs omitted from the public log: 2)', log)
        self.assertIn('Stack ARN:', log)
        written = []
        deploy.filter_outputs(['Outputs:\n', f'{stack}.X = y\n'], stack, written.append)
        self.assertEqual(written, ['(stack outputs omitted from the public log: 1)\n'])


if __name__ == '__main__':
    unittest.main()
