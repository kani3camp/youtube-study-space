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
import os
import re
import shlex
import subprocess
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
DEV_ACCOUNT = '657533259235'
PROD_ACCOUNT = '652333062396'


def good_env(**changes):
    target = CONFIG['targets']['development']
    env = {
        'AWS_CDK_TARGET': 'development', 'AWS_CDK_MODE': 'deploy',
        'AWS_CDK_APPROVE_SECURITY_CHANGES': 'false', 'AWS_CDK_APPROVED_SHA': '',
        'AWS_CDK_EXPECTED_SHA': 'a' * 40,
        'GITHUB_EVENT_NAME': 'workflow_dispatch', 'GITHUB_REPOSITORY': 'kani3camp/youtube-study-space',
        'GITHUB_REPOSITORY_ID': '340900071', 'GITHUB_REPOSITORY_OWNER_ID': '54093651',
        'GITHUB_ACTOR_ID': '54093651', 'GITHUB_TRIGGERING_ACTOR': 'kani3camp', 'GITHUB_RUN_ATTEMPT': '1',
        'GITHUB_REF': 'refs/heads/dev', 'GITHUB_SHA': 'a' * 40,
        'GITHUB_WORKFLOW_REF': 'kani3camp/youtube-study-space/.github/workflows/' + CALLER + '@refs/heads/dev',
        'AWS_CDK_ACCOUNT_ID': DEV_ACCOUNT, 'AWS_CDK_REGION': 'ap-northeast-1',
        'AWS_CDK_DEPLOY_ROLE_ARN': f'arn:aws:iam::{DEV_ACCOUNT}:role/' + target['roleName'],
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
            # セキュリティ変更の承認は、このコミットの SHA を明示したときだけ。
            {'AWS_CDK_APPROVE_SECURITY_CHANGES': 'true'},
            {'AWS_CDK_APPROVE_SECURITY_CHANGES': 'true', 'AWS_CDK_APPROVED_SHA': 'b' * 40},
            {'AWS_CDK_APPROVE_SECURITY_CHANGES': 'true', 'AWS_CDK_APPROVED_SHA': 'a' * 39},
            {'AWS_CDK_APPROVED_SHA': 'a' * 40},
        ):
            with self.subTest(changes=changes), self.assertRaises(deploy.Stop):
                deploy.check_context(good_env(**changes), CONFIG)

    def test_security_approval_is_bound_to_this_commit(self):
        target, mode, approve = deploy.selection(good_env(
            AWS_CDK_APPROVE_SECURITY_CHANGES='true', AWS_CDK_APPROVED_SHA='a' * 40), CONFIG)
        self.assertEqual((mode, approve), ('deploy', True))
        # 最上位 workflow の select ジョブ（資格情報なし）でも同じ規則で止まることを、実際のスクリプトで確かめる。
        script = next(step['run'] for step in load(WORKFLOWS / CALLER)['jobs']['select']['steps']
                      if step.get('name', '').startswith('Require'))
        sha = 'a' * 40
        for mode, approve, approved, ok in (
            ('deploy', 'false', '', True), ('diff', 'false', '', True), ('deploy', 'true', sha, True),
            ('deploy', 'true', '', False), ('deploy', 'true', 'b' * 40, False),
            ('deploy', 'false', sha, False), ('diff', 'true', sha, False),
        ):
            env = {'PATH': os.environ.get('PATH', os.defpath), 'TARGET': 'development',
                   'GITHUB_REF': 'refs/heads/dev', 'GITHUB_SHA': sha, 'MODE': mode,
                   'APPROVE_SECURITY_CHANGES': approve, 'APPROVED_SHA': approved}
            with self.subTest(mode=mode, approve=approve, approved=approved):
                result = subprocess.run(['bash', '-c', script], env=env, capture_output=True)
                self.assertEqual(result.returncode == 0, ok)
        call = load(WORKFLOWS / CALLER)['jobs']['cdk']['with']
        self.assertEqual(call['approved_sha'], '${{ inputs.approved_sha }}')

    def test_the_deploy_target_is_pinned_to_the_dev_account_and_region(self):
        target = CONFIG['targets']['development']
        self.assertEqual((target['account'], target['region']), (DEV_ACCOUNT, 'ap-northeast-1'))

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
        ):
            with self.subTest(identity=identity), self.assertRaises(deploy.Stop):
                deploy.check_identity(identity, env, target)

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

    def summary(self, lines):
        written = []
        result = deploy.summarize(lines, CONFIG['stackName'], written.append)
        return ''.join(written), result

    def test_public_log_keeps_only_resource_changes_and_events(self):
        log, result = self.summary([
            'Stack AwsCdkStack\n',
            'Resources\n',
            '[~] AWS::Lambda::Function sns_notify_discord snsnotifydiscordA1B2C3 \n',
            ' └─ [~] Environment\n',
            '     └─ [~] .Variables:\n',
            '         └─ [+] Added: .TOKEN\n',
            '[+] AWS::IAM::Role NewRole NewRoleD4E5F6\n',
            '[-] AWS::SNS::Topic OldTopic OldTopic123 destroy\n',
            # 削除されたリソースには construct path がない（実際の cdk diff の形式）。
            '[-] AWS::SNS::Topic RemovedTopic456 destroy\n',
            'IAM Statement Changes\n',
            '│ + │ arn:aws:iam::123456789012:role/x │ Allow │ sts:AssumeRole │\n',
            'AwsCdkStack | 1/3 | 12:00:00 PM | UPDATE_IN_PROGRESS   | AWS::Lambda::Function | '
            'sns_notify_discord/Resource (snsnotifydiscordA1B2C3) secret-reason-text\n',
            'AwsCdkStack | 2/3 | 12:00:01 PM | UPDATE_COMPLETE      | AWS::CloudFormation::Stack | AwsCdkStack \n',
        ])
        self.assertEqual(log.splitlines()[:6], [
            'CHANGE update AWS::Lambda::Function snsnotifydiscordA1B2C3',
            'CHANGE add AWS::IAM::Role NewRoleD4E5F6',
            'CHANGE remove AWS::SNS::Topic OldTopic123 destroy',
            'CHANGE remove AWS::SNS::Topic RemovedTopic456 destroy',
            'EVENT UPDATE_IN_PROGRESS AWS::Lambda::Function snsnotifydiscordA1B2C3',
            'EVENT UPDATE_COMPLETE AWS::CloudFormation::Stack AwsCdkStack',
        ])
        for hidden in ('TOKEN', '123456789012', 'secret-reason-text', 'sns_notify_discord/'):
            self.assertNotIn(hidden, log)
        self.assertIn('SECURITY_CHANGES present', log)
        self.assertTrue(result['security_changes'])

    def test_multiline_output_values_are_never_published(self):
        stack = CONFIG['stackName']
        log, _ = self.summary([
            'Outputs:\n', f'{stack}.ApiEndpointUrl = https://abc.execute-api.ap-northeast-1.amazonaws.com/default/\n',
            f'{stack}.Multi = first line\n', 'second-line-of-value\n', 'AKIAEXAMPLEEXAMPLE12\n',
            'Stack ARN:\n', 'arn:aws:cloudformation:ap-northeast-1:123456789012:stack/AwsCdkStack/x\n',
        ])
        for hidden in ('execute-api', 'second-line', 'AKIA', '123456789012', 'Outputs', 'Stack ARN'):
            self.assertNotIn(hidden, log)
        self.assertEqual(log, 'OMITTED_LINES 7\n')

    def test_errors_are_reduced_to_fixed_failure_codes(self):
        log, result = self.summary([
            'AwsCdkStack | 3/3 | 12:00:02 PM | UPDATE_FAILED        | AWS::Lambda::Function | '
            'fn/Resource (fnABC) Resource handler returned message: "token=supersecret"\n',
            '    at stack trace line with /home/runner/path\n',
            'AwsCdkStack | 4/4 | 12:00:03 PM | UPDATE_ROLLBACK_COMPLETE | AWS::CloudFormation::Stack | AwsCdkStack\n',
            '❌  AwsCdkStack failed: ValidationError: Parameter value secret-ish is invalid\n',
            'User: arn:aws:sts::123456789012:assumed-role/x is not authorized to perform: iam:PassRole\n',
            'AwsCdkStack: This deployment will make potentially sensitive changes, but terminal (TTY) '
            'is not attached so we are unable to get a confirmation from the user\n',
        ])
        for hidden in ('supersecret', '/home/runner', 'secret-ish', '123456789012', 'PassRole'):
            self.assertNotIn(hidden, log)
        self.assertIn('EVENT UPDATE_FAILED AWS::Lambda::Function fnABC', log)
        self.assertEqual(result['failures'], ['stack-rolled-back', 'cloudformation-validation-error',
                                              'access-denied', 'security-approval-required'])

    def test_unknown_formats_are_omitted(self):
        log, result = self.summary([
            'some future CDK message with value=abc\n', '\x1b[31m[~] colored but unknown\x1b[0m\n',
            'OtherStack | 1/1 | 12:00 | UPDATE_COMPLETE | AWS::S3::Bucket | b (bucketX) hidden\n',
            '[~] AWS::Lambda::Function path with spaces ...\n', '{"json": "blob"}\n',
            '[+] Output ApiEndpointUrl {"Value":"https://x"}\n',
        ])
        self.assertEqual(log, 'OMITTED_LINES 6\n')
        self.assertEqual(result['failures'], [])

if __name__ == '__main__':
    unittest.main()
