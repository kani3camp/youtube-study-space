"""PRから実行するMyPageのPlan(変更計画の確認)が、所有者の同一リポジトリPRだけを受け付け、何も適用できないことをテストする。

目的: 外部フォークや他人のPR、本番環境の信頼設定、Apply用の成果物の出力など、PRのPlanが危険な動きをしてしまう不具合を検出する。
使われる場面: infra/mypage-platform/scripts/check-local.sh の `unittest discover`。CI GCP Terraform の terraform-tests(validate.sh 経由)で実行される。
失敗したとき: CI GCP Terraform が失敗し、PRをマージできない。
なくした場合: PRのPlanの安全条件が、自動では検査されなくなる。.github/scripts/test_ci_terraform.py はワークフローの書き方、こちらは認証条件を見ており、一部重なる。
"""
from contextlib import redirect_stdout
import base64
import io
import json
import os
from pathlib import Path
import subprocess
import sys
import tempfile
import unittest
from unittest.mock import patch

ROOT = Path(__file__).resolve().parents[3]
sys.path.insert(0, str(ROOT / 'infra/mypage-platform/scripts'))
import foundation_contract as c
import foundation_ops as ops


def pr_env():
    ref = 'refs/pull/42/merge'
    return {'GITHUB_REPOSITORY': c.REPOSITORY, 'GITHUB_REPOSITORY_ID': '340900071',
            'GITHUB_REPOSITORY_OWNER_ID': '54093651', 'GITHUB_EVENT_NAME': 'pull_request',
            'GITHUB_ACTOR': 'kani3camp', 'GITHUB_ACTOR_ID': '54093651', 'GITHUB_TRIGGERING_ACTOR': 'kani3camp',
            'GITHUB_RUN_ATTEMPT': '1', 'GITHUB_REF': ref, 'GITHUB_WORKFLOW_REF': c.WORKFLOWS + 'terraform.yml@' + ref,
            'GITHUB_SHA': 'a' * 40, 'MYPAGE_EXPECTED_SHA': 'a' * 40, 'MYPAGE_MODE': 'desired-plan',
            'MYPAGE_ROLE': 'plan', 'MYPAGE_PR_NUMBER': '42', 'MYPAGE_PR_HEAD_REPOSITORY': c.REPOSITORY,
            'TF_WORKSPACE': 'default'}


class PrPlanTest(unittest.TestCase):
    def test_context_admits_only_the_owners_same_repository_attempts(self):
        c.context(pr_env(), 'plan')
        for key, bad in (('GITHUB_ACTOR_ID', '0'), *(("GITHUB_RUN_ATTEMPT", bad) for bad in ('', '0', '-1', '01', '2x')),
                         ('MYPAGE_PR_HEAD_REPOSITORY', 'fork/youtube-study-space'), ('MYPAGE_PR_NUMBER', '43'),
                         ('GITHUB_REF', 'refs/pull/42/head'), ('GITHUB_EVENT_NAME', 'pull_request_target'),
                         ('GITHUB_WORKFLOW_REF', c.CALLER), ('MYPAGE_MODE', 'desired-apply'),
                         ('MYPAGE_EXPECTED_SHA', 'b' * 40)):
            with self.subTest(key=key, bad=bad), self.assertRaises(ValueError):
                c.context(pr_env() | {key: bad}, 'plan')
        for attempt in ('1', '2', '10'):
            retry = pr_env() | {'GITHUB_RUN_ATTEMPT': attempt, 'GITHUB_TRIGGERING_ACTOR': 'trusted-collaborator'}
            c.context(retry, 'plan')
            for change in ({'GITHUB_ACTOR_ID': '0'}, {'GITHUB_ACTOR': 'other'}):
                with self.subTest(attempt=attempt, change=change), self.assertRaises(ValueError):
                    c.context(retry | change, 'plan')
            with self.assertRaises(ValueError):
                c.context(retry, 'apply')
        # A PR uses the manual Plan identity only: never Apply, never an image build.
        for kind in ('apply', 'pr-plan'):
            with self.assertRaises(ValueError):
                c.context(pr_env(), kind)
        with self.assertRaises(ValueError):
            c.context(pr_env(), 'plan', image=True)

    def test_only_the_plan_role_trusts_the_pr_and_every_claim_but_the_pr_number_is_fixed(self):
        # Owner-only (before #1873): the owner's exact dispatch statement, then the owner's PR pattern.
        dispatch, pr = c.trust_policy('123456789012', 'plan')['Statement']
        self.assertEqual(dispatch['Condition']['StringEquals']['token.actions.githubusercontent.com:sub'], c.subject('plan'))
        self.assertNotIn('StringLike', dispatch['Condition'])
        self.assertEqual(pr['Condition']['StringLike'], {'token.actions.githubusercontent.com:sub':
                                                         c.pr_subject('42').replace('refs/pull/42/merge', 'refs/pull/*/merge')})
        self.assertEqual(pr['Condition']['StringEquals']['token.actions.githubusercontent.com:actor_id'], '54093651')
        # Delegated: one owner-only statement for the owner's dispatch and PR Plan, then the separate
        # DEV-only caller (test_foundation.py).
        statements = c.trust_policy('123456789012', 'plan', dev_caller=True)['Statement']
        self.assertEqual(len(statements), 2)
        self.assertNotIn('pull_request', json.dumps(statements[1]))
        trust = statements[0]['Condition']
        exact, subject = trust['StringLike']['token.actions.githubusercontent.com:sub']
        self.assertEqual(exact, c.subject('plan'))
        self.assertNotIn('*', exact)
        self.assertNotIn('?', exact)
        self.assertNotIn('token.actions.githubusercontent.com:sub', trust['StringEquals'])
        self.assertEqual(subject, c.pr_subject('42').replace('refs/pull/42/merge', 'refs/pull/*/merge'))
        self.assertEqual(subject.count('*'), 3)
        self.assertIn('environment:mypage-dev-plan', subject)
        self.assertIn('job_workflow_ref:' + c.WORKFLOWS + 'mypage-foundation-authenticated.yml@refs/pull/*/merge', subject)
        self.assertIn('event_name:pull_request', subject)
        self.assertEqual(trust['StringEquals']['token.actions.githubusercontent.com:actor_id'], '54093651')
        # Apply stays dispatch-only.
        self.assertEqual(len(c.trust_policy('123456789012', 'apply')['Statement']), 1)
        apply = c.trust_policy('123456789012', 'apply', dev_caller=True)['Statement']
        self.assertEqual(len(apply), 2)
        for statement in apply:
            self.assertNotIn('StringLike', statement['Condition'])
            self.assertNotIn('pull_request', json.dumps(statement))
        with self.assertRaises(ValueError):
            c.backend_policy('example-bucket', 'pr-plan')

    def test_provider_condition_binds_the_pr_to_the_plan_environment_and_its_own_ref(self):
        condition = c.provider_condition(dev_caller=True)
        self.assertLessEqual(len(condition), c.CONDITION_LIMIT)
        tail = ' || (' + c.dev_caller_clause() + ')'
        self.assertTrue(condition.endswith(tail))
        self.assertEqual(condition.removesuffix(tail), c.provider_condition())
        # The DEV-only caller clause never admits a PR (test_foundation.py).
        self.assertNotIn('pull_request', tail)
        dispatch, pull_request = condition.removesuffix(tail).split(') || (')
        self.assertIn('assertion.event_name == "workflow_dispatch"', dispatch)
        self.assertNotIn('pull_request', dispatch)
        self.assertIn('assertion.run_attempt == "1"', dispatch)
        self.assertNotIn('assertion.run_attempt == "1"', pull_request)
        for clause in ('assertion.event_name == "pull_request"', 'assertion.actor_id == "54093651"',
                       "assertion.run_attempt.matches('^[1-9][0-9]*$')", 'assertion.environment == "mypage-dev-plan"',
                       'assertion.workflow_ref == ' + json.dumps(c.WORKFLOWS + 'terraform.yml@') + ' + assertion.ref',
                       'assertion.job_workflow_ref == ' + json.dumps(c.WORKFLOWS + 'mypage-foundation-authenticated.yml@') + ' + assertion.ref'):
            self.assertIn(clause, pull_request)
        self.assertNotIn('mypage-dev-apply', pull_request)
        self.assertNotIn('workflow_dispatch', pull_request)

    def test_production_trust_never_admits_a_pr(self):
        script = ("import json, foundation_contract as c; "
                  "print(json.dumps({'condition': c.provider_condition(), "
                  "'plan': c.trust_policy('123456789012', 'plan')}))")
        result = subprocess.run([sys.executable, '-c', script], cwd=ROOT / 'infra/mypage-platform/scripts',
                                env=os.environ | {'MYPAGE_TARGET': 'production'},
                                capture_output=True, text=True, check=True)
        value = json.loads(result.stdout)
        self.assertNotIn('pull_request', value['condition'])
        self.assertNotIn('||', value['condition'])
        self.assertIn('assertion.event_name == "workflow_dispatch"', value['condition'])
        self.assertEqual(len(value['plan']['Statement']), 1)
        self.assertNotIn('pull_request', json.dumps(value['plan']))

    def test_oidc_attempt_must_match_the_current_owner_attempt(self):
        ref = 'refs/pull/42/merge'
        claims = {'aud': 'sts.amazonaws.com', 'iss': 'https://token.actions.githubusercontent.com',
                  'sub': c.pr_subject('42'), 'repository_id': '340900071', 'repository_owner_id': '54093651',
                  'ref': ref, 'workflow_ref': c.WORKFLOWS + 'terraform.yml@' + ref,
                  'job_workflow_ref': c.WORKFLOWS + c.REUSABLE_NAME + '@' + ref,
                  'workflow_sha': 'a' * 40, 'job_workflow_sha': 'a' * 40,
                  'actor_id': '54093651', 'actor': 'kani3camp', 'environment': 'mypage-dev-plan',
                  'event_name': 'pull_request'}
        def token(attempt):
            body = base64.urlsafe_b64encode(json.dumps(claims | {'run_attempt': attempt}).encode()).decode().rstrip('=')
            return {'value': 'h.' + body + '.s'}
        for attempt in ('1', '2', '10'):
            env = pr_env() | {'GITHUB_RUN_ATTEMPT': attempt,
                              'ACTIONS_ID_TOKEN_REQUEST_URL': 'https://example.invalid/?x=1',
                              'ACTIONS_ID_TOKEN_REQUEST_TOKEN': 't'}
            with self.subTest(attempt=attempt), patch.object(ops, 'request', return_value=token(attempt)):
                ops.oidc(env)
            with patch.object(ops, 'request', return_value=token('3')), self.assertRaises(ValueError):
                ops.oidc(env)

    def test_dev_caller_oidc_expects_its_own_subject_and_actor(self):
        claims = {'aud': 'sts.amazonaws.com', 'iss': 'https://token.actions.githubusercontent.com',
                  'sub': c.subject('plan', workflow=c.DEV_CALLER), 'repository_id': '340900071',
                  'repository_owner_id': '54093651', 'ref': c.REF, 'workflow_ref': c.DEV_CALLER,
                  'job_workflow_ref': c.REUSABLE, 'workflow_sha': 'a' * 40, 'job_workflow_sha': 'a' * 40,
                  'run_attempt': '1', 'actor_id': '370935761', 'actor': 'chee-su', 'environment': 'mypage-dev-plan',
                  'event_name': 'workflow_dispatch'}
        def token(value):
            body = base64.urlsafe_b64encode(json.dumps(value).encode()).decode().rstrip('=')
            return {'value': 'h.' + body + '.s'}
        env = {'GITHUB_REPOSITORY': c.REPOSITORY, 'GITHUB_REPOSITORY_ID': '340900071',
               'GITHUB_REPOSITORY_OWNER_ID': '54093651', 'GITHUB_EVENT_NAME': 'workflow_dispatch',
               'GITHUB_ACTOR': 'chee-su', 'GITHUB_ACTOR_ID': '370935761', 'GITHUB_TRIGGERING_ACTOR': 'chee-su',
               'GITHUB_RUN_ATTEMPT': '1', 'GITHUB_REF': c.REF, 'GITHUB_WORKFLOW_REF': c.DEV_CALLER,
               'GITHUB_SHA': 'a' * 40, 'MYPAGE_EXPECTED_SHA': 'a' * 40, 'MYPAGE_MODE': 'desired-plan',
               'MYPAGE_ROLE': 'plan', 'TF_WORKSPACE': 'default',
               'ACTIONS_ID_TOKEN_REQUEST_URL': 'https://example.invalid/?x=1', 'ACTIONS_ID_TOKEN_REQUEST_TOKEN': 't'}
        with patch.object(ops, 'request', return_value=token(claims)), redirect_stdout(io.StringIO()):
            ops.oidc(env)
        # The owner's terraform.yml subject never satisfies a terraform-dev.yml run, nor another actor.
        for bad in (claims | {'actor_id': '54093651'}, claims | {'actor': 'kani3camp'},
                    claims | {'sub': c.subject('plan'), 'workflow_ref': c.CALLER}):
            with self.subTest(bad=bad), patch.object(ops, 'request', return_value=token(bad)), \
                    self.assertRaises(ValueError):
                ops.oidc(env)
        # A delegate never gets a PR Plan, even with otherwise valid PR claims.
        with self.assertRaises(ValueError):
            c.context(pr_env() | {'GITHUB_ACTOR': 'chee-su', 'GITHUB_ACTOR_ID': '370935761',
                                  'GITHUB_TRIGGERING_ACTOR': 'chee-su'}, 'plan')

    def test_plan_runs_without_the_lock_and_emits_nothing_an_apply_could_use(self):
        commands = []
        def run(args, *, cwd=None, codes=(0,), check='native-command'):
            commands.append(args)
            if args[:3] == ['aws', 'sts', 'get-caller-identity']:
                return json.dumps({'Account': '123456789012', 'UserId': 'AROA' + 'A' * 17 + ':session',
                                   'Arn': 'arn:aws:sts::123456789012:assumed-role/youtube-study-space-mypage-dev-plan/s'})
            if args[:2] == ['terraform', 'version']:
                return json.dumps({'terraform_version': (ROOT / 'infra/mypage-platform/.terraform-version').read_text().strip()})
            if args[:2] == ['terraform', 'show']:
                return json.dumps({'variables': {'runtime_settings': {'value': None}, 'public_invoker': {'value': False}}})
            return ''
        with tempfile.TemporaryDirectory() as temporary:
            env = pr_env() | {'RUNNER_TEMP': temporary, 'GITHUB_OUTPUT': str(Path(temporary) / 'output'),
                              'MYPAGE_STATE_ACCOUNT': '123456789012', 'MYPAGE_BACKEND_ROLE_ID': 'AROA' + 'A' * 17}
            ops.directory(env).mkdir(mode=0o700)
            # A PR Plan never receives the Plan HMAC key: only the runtime settings are staged.
            inputs = ops.private_inputs_module()
            inputs.write_manifest(ops.directory(env), inputs.manifest(
                'mypage-dev', 'plan', 'pull_request', inputs.TARGETS['mypage-dev']['source'], {'runtime_settings': None},
                {'runtime_settings': None} if inputs.TARGETS['mypage-dev']['source'] == inputs.SECRET_MANAGER else {}))
            with patch.object(ops, 'run', side_effect=run), patch.object(ops, 'state_version', return_value='absent'), \
                 patch.object(ops, 'service_exists', return_value=False), \
                 patch.object(c, 'validate_plan', return_value={'resources': 8, 'creates': 0}), \
                 patch.object(ops, 'reject_unowned_resources'), redirect_stdout(io.StringIO()) as output:
                ops.prepare(env)
            self.assertFalse(Path(env['GITHUB_OUTPUT']).exists())
            self.assertFalse((ops.directory(env) / 'prepared.json').exists())
        plans = [args for args in commands if args[:2] == ['terraform', 'plan']]
        self.assertEqual(len(plans), 1)
        self.assertIn('-lock=false', plans[0])
        self.assertFalse(any(arg.startswith('-lock-timeout') for arg in plans[0]))
        self.assertIn('Nothing from this run can be applied', output.getvalue())


if __name__ == '__main__':
    unittest.main()
