"""DEV 専用の Terraform 入口（.github/workflows/terraform-dev.yml）の起動条件・実行順・結果の判定をテストする。

目的: 委任先（AI 用アカウント）に許す入口を、DEV 固定・dev からの初回の手動実行・実行元のコミット自身に限り、
terraform.yml と同じ検査・認証付き reusable・Apply の順序を使うことを固定する。MyPage 側の受け入れ（#1897）が
入る前でも後でも、入口・認証前の検査・クラウド trust の判断が一致する（入る前は資格情報の取得前に止まる）ことも確かめる。
使われる場面: CI Repository ワークフローの contracts 検査(.github/ci-validation/validate.sh が `unittest discover -p 'test_ci_*.py'` で実行)。
失敗したとき: CI Repository が失敗し、PRをマージできない。
"""
import importlib.util
import json
import os
from itertools import product
from pathlib import Path
import subprocess
import unittest
from unittest.mock import patch

from test_ci_workflows import ROOT, load

DEV_CALLER = 'kani3camp/youtube-study-space/.github/workflows/terraform-dev.yml@refs/heads/dev'
OWNER = {'GITHUB_ACTOR': 'kani3camp', 'GITHUB_ACTOR_ID': '54093651', 'GITHUB_TRIGGERING_ACTOR': 'kani3camp'}
DELEGATE = {'GITHUB_ACTOR': 'chee-su', 'GITHUB_ACTOR_ID': '370935761', 'GITHUB_TRIGGERING_ACTOR': 'chee-su'}
CREDENTIALED = ('core-plan', 'mypage-plan', 'core-apply', 'mypage-apply')


def dispatch(**changes):
    values = {'GITHUB_EVENT_NAME': 'workflow_dispatch', 'GITHUB_REF': 'refs/heads/dev',
              'GITHUB_WORKFLOW_REF': DEV_CALLER, 'GITHUB_RUN_ATTEMPT': '1', 'GITHUB_SHA': 'a' * 40,
              'GITHUB_REPOSITORY': 'kani3camp/youtube-study-space', 'GITHUB_REPOSITORY_ID': '340900071',
              'GITHUB_REPOSITORY_OWNER_ID': '54093651'} | DELEGATE | changes
    return {key: value for key, value in values.items() if value is not None}  # None: unset


def foundation_contract():
    """A fresh MyPage contract for DEV (its module reads MYPAGE_TARGET at import)."""
    path = ROOT / 'infra/mypage-platform/scripts/foundation_contract.py'
    spec = importlib.util.spec_from_file_location('foundation_contract_terraform_dev', path)
    module = importlib.util.module_from_spec(spec)
    with patch.dict(os.environ, {'MYPAGE_TARGET': 'development'}):
        spec.loader.exec_module(module)
    return module


class TerraformDevWorkflowTest(unittest.TestCase):
    def setUp(self):
        self.workflow = load(ROOT / '.github/workflows/terraform-dev.yml')
        self.jobs = self.workflow['jobs']
        self.terraform = load(ROOT / '.github/workflows/terraform.yml')['jobs']

    def step(self, job, name):
        return next(step for step in self.jobs[job]['steps'] if step.get('name') == name)

    def run_guard(self, env):
        step = self.step('select', "Require an approved actor's initial dispatch from dev and a supported selection")
        values = {'OPERATION': 'plan', 'COMPONENT': 'all'} | env
        return subprocess.run(['bash', '-c', step['run']], cwd=ROOT, capture_output=True, text=True,
                              env={'PATH': os.environ.get('PATH', os.defpath), 'PYTHONDONTWRITEBYTECODE': '1', **values})

    def test_only_a_manual_dev_run_with_fixed_choices_and_no_source_selection(self):
        self.assertEqual(set(self.workflow['on']), {'workflow_dispatch'})
        inputs = self.workflow['on']['workflow_dispatch']['inputs']
        self.assertEqual(list(inputs), ['operation', 'component', 'allow_mypage_deletions'])
        self.assertEqual(inputs['operation']['options'], ['plan', 'apply'])
        self.assertEqual(inputs['component']['options'], ['all', 'core', 'mypage'])
        self.assertIs(inputs['allow_mypage_deletions']['default'], False)
        self.assertEqual(self.workflow['permissions'], {'contents': 'read'})
        self.assertEqual(self.workflow['concurrency'], {'group': 'mypage-dev-cloud-run', 'cancel-in-progress': False})
        text = (ROOT / '.github/workflows/terraform-dev.yml').read_text()
        for absent in ('inputs.environment', 'source_branch: ${{', 'inputs.source_', 'production', 'pull_request',
                       'image-build', 'secrets: inherit'):
            self.assertNotIn(absent, text)

    def test_select_guard_admits_only_an_allowlisted_initial_dispatch_from_dev(self):
        for actor in (OWNER, DELEGATE):
            for operation, component in product(('plan', 'apply'), ('all', 'core', 'mypage')):
                with self.subTest(actor=actor['GITHUB_ACTOR'], operation=operation, component=component):
                    result = self.run_guard(dispatch(**actor) | {'OPERATION': operation, 'COMPONENT': component})
                    self.assertEqual(result.returncode, 0, result.stdout + result.stderr)
            for change in (
                {'GITHUB_REF': 'refs/heads/feature/x'},
                {'GITHUB_REF': 'refs/heads/feature/x', 'GITHUB_WORKFLOW_REF': DEV_CALLER.replace('refs/heads/dev', 'refs/heads/feature/x')},
                {'GITHUB_REF': 'refs/heads/main', 'GITHUB_WORKFLOW_REF': DEV_CALLER.replace('refs/heads/dev', 'refs/heads/main')},
                {'GITHUB_WORKFLOW_REF': 'kani3camp/youtube-study-space/.github/workflows/terraform.yml@refs/heads/dev'},
                {'GITHUB_EVENT_NAME': 'pull_request'}, {'GITHUB_RUN_ATTEMPT': '2'},
                {'GITHUB_TRIGGERING_ACTOR': 'someone-else'}, {'GITHUB_ACTOR_ID': '999999999'},
                {'OPERATION': 'destroy'}, {'COMPONENT': 'other'},
            ):
                with self.subTest(actor=actor['GITHUB_ACTOR'], change=change):
                    self.assertNotEqual(self.run_guard(dispatch(**actor) | change).returncode, 0)
        # An unregistered ID never matches an absent login (both "missing" values).
        for actor_id in ('999999999', '370935761', '54093651'):
            for login in (None, ''):
                with self.subTest(actor_id=actor_id, login=login):
                    env = dispatch(GITHUB_ACTOR_ID=actor_id, GITHUB_ACTOR=login, GITHUB_TRIGGERING_ACTOR=login)
                    self.assertNotEqual(self.run_guard(env).returncode, 0)

    def test_select_pins_the_dispatched_commit_before_validation_and_credentials(self):
        steps = self.jobs['select']['steps']
        names = [step.get('name') for step in steps]
        self.assertEqual(names[0], 'Record dispatch inputs')
        checkout = steps[1]
        self.assertTrue(checkout['uses'].startswith('actions/checkout@'))
        self.assertEqual(checkout['with'], {'ref': '${{ github.sha }}', 'fetch-depth': 0, 'persist-credentials': False})
        guard = names.index("Require an approved actor's initial dispatch from dev and a supported selection")
        pin = names.index('Pin the validation and Terraform source commit')
        self.assertLess(guard, pin)
        source = steps[pin]
        self.assertEqual(source['run'], 'python3 .github/scripts/terraform_source_pin.py')
        self.assertEqual(source['env'], {
            'NORMAL_TARGET': 'dev', 'NORMAL_MODE': "${{ inputs.operation == 'apply' && 'normal-apply' || 'normal-plan' }}",
            'NORMAL_EXPECTED_SHA': '', 'NORMAL_SOURCE_BRANCH': '', 'GITHUB_TOKEN': '${{ github.token }}'})
        self.assertEqual(self.jobs['validate'], {
            'name': 'Credentialless Terraform Validation', 'needs': 'select',
            'uses': './.github/workflows/ci-gcp-terraform.yml',
            'with': {'source_sha': '${{ needs.select.outputs.validation_sha }}'}})
        for name in ('select', 'validate', 'gate'):
            self.assertNotIn('permissions', self.jobs[name])
            self.assertNotIn('environment', self.jobs[name])
            self.assertNotIn('secrets', self.jobs[name])

    def test_credentialed_jobs_reuse_terraform_yml_reusables_order_and_secrets_for_dev(self):
        for name in CREDENTIALED:
            job, owner = self.jobs[name], self.terraform[name]
            with self.subTest(job=name):
                self.assertEqual(job['uses'], owner['uses'])
                self.assertEqual(job['secrets'], owner['secrets'])
                self.assertEqual(job['permissions'], {'contents': 'read', 'id-token': 'write'})
                self.assertEqual(job['needs'], owner['needs'])
        # Same selection and Apply ordering as terraform.yml; MyPage needs no ref-based skip (the ref is dev).
        for name in ('core-plan', 'core-apply', 'mypage-apply'):
            self.assertEqual(self.jobs[name]['if'], self.terraform[name]['if'])
        self.assertEqual(self.jobs['mypage-plan']['if'], "${{ inputs.component == 'all' || inputs.component == 'mypage' }}")
        pinned = '${{ needs.select.outputs.validation_sha }}'
        for name, mode in (('core-plan', 'normal-plan'), ('core-apply', 'normal-apply')):
            self.assertEqual(self.jobs[name]['with'], {'target': 'dev', 'mode': mode, 'expected_sha': pinned,
                                                       'source_branch': ''})
        self.assertEqual(self.jobs['mypage-plan']['with'], {
            'target': 'development', 'mode': 'desired-plan', 'expected_sha': '${{ github.sha }}',
            'operation': '${{ inputs.operation }}', 'allow_deletions': '${{ inputs.allow_mypage_deletions }}'})
        self.assertEqual(self.jobs['mypage-apply']['with'], {
            'target': 'development', 'mode': 'desired-apply', 'expected_sha': '${{ github.sha }}',
            'allow_deletions': '${{ inputs.allow_mypage_deletions }}'})

    def test_gate_requires_exactly_the_selected_jobs(self):
        command = self.jobs['gate']['steps'][0]['run']
        self.assertEqual(self.jobs['gate']['needs'], ['select', 'validate', *CREDENTIALED])
        self.assertEqual(self.jobs['gate']['if'], '${{ always() }}')
        statuses = ('success', 'skipped', 'failure')
        for operation, component, core_plan, mypage_plan, core_apply, mypage_apply in product(
                ('plan', 'apply'), ('all', 'core', 'mypage'), statuses, statuses, statuses, statuses):
            core = component in ('all', 'core')
            mypage = component in ('all', 'mypage')
            apply = operation == 'apply'
            want = {'core_plan': core and not apply, 'mypage_plan': mypage,
                    'core_apply': core and apply, 'mypage_apply': mypage and apply}
            got = {'core_plan': core_plan, 'mypage_plan': mypage_plan, 'core_apply': core_apply, 'mypage_apply': mypage_apply}
            expected = all((got[k] == 'success') if want[k] else (got[k] == 'skipped') for k in want)
            result = subprocess.run(['bash', '-c', command], capture_output=True, env={
                'PATH': os.environ.get('PATH', os.defpath), 'OPERATION': operation, 'COMPONENT': component,
                'SELECT_RESULT': 'success', 'VALIDATE_RESULT': 'success', 'CORE_PLAN_RESULT': core_plan,
                'MYPAGE_PLAN_RESULT': mypage_plan, 'CORE_APPLY_RESULT': core_apply, 'MYPAGE_APPLY_RESULT': mypage_apply})
            with self.subTest(operation=operation, component=component, results=got):
                self.assertEqual(result.returncode == 0, expected)
        for select, validate in (('failure', 'success'), ('success', 'skipped')):
            result = subprocess.run(['bash', '-c', command], capture_output=True, env={
                'PATH': os.environ.get('PATH', os.defpath), 'OPERATION': 'plan', 'COMPONENT': 'core',
                'SELECT_RESULT': select, 'VALIDATE_RESULT': validate, 'CORE_PLAN_RESULT': 'success',
                'MYPAGE_PLAN_RESULT': 'skipped', 'CORE_APPLY_RESULT': 'skipped', 'MYPAGE_APPLY_RESULT': 'skipped'})
            self.assertNotEqual(result.returncode, 0)

    def test_mypage_admission_matches_its_cloud_trust_in_every_merge_order(self):
        # MyPage accepts terraform-dev.yml in its own change (#1897). Before it, the MyPage
        # preflight rejects this caller before any credential and the MyPage trust does not name it;
        # after it, both admit it. Either way the caller, the preflight and the trust agree.
        # After #1897 the trust names the caller only in its delegated form (the explicit 4.6 step), never in
        # the owner-only form that initial build and recovery keep.
        contract = foundation_contract()
        if hasattr(contract, 'provider_conditions'):
            condition = contract.provider_conditions()['delegated']
            trust = json.dumps([contract.trust_policies('123456789012', kind)['delegated'] for kind in ('plan', 'apply')])
            owner_only = json.dumps([contract.provider_conditions()['owner-only']] +
                                    [contract.trust_policies('123456789012', kind)['owner-only'] for kind in ('plan', 'apply')])
            self.assertNotIn(DEV_CALLER, owner_only)
        else:
            condition = contract.provider_condition()
            trust = json.dumps([contract.trust_policy('123456789012', kind) for kind in ('plan', 'apply')])
        named = DEV_CALLER in condition
        self.assertEqual(DEV_CALLER in trust, named)
        for actor in (OWNER, DELEGATE):
            for kind, mode in (('plan', 'desired-plan'), ('plan', 'desired-apply')):
                env = dispatch(**actor) | {'MYPAGE_MODE': mode, 'MYPAGE_EXPECTED_SHA': 'a' * 40, 'TF_WORKSPACE': 'default'}
                try:
                    contract.context(env, kind)
                    admitted = True
                except contract.ContractError:
                    admitted = False
                with self.subTest(actor=actor['GITHUB_ACTOR'], mode=mode):
                    self.assertEqual(admitted, named)
        # In every order, the delegate never runs MyPage through the owner's terraform.yml.
        owner_caller = dispatch(GITHUB_WORKFLOW_REF='kani3camp/youtube-study-space/.github/workflows/terraform.yml@refs/heads/dev')
        with self.assertRaises(contract.ContractError):
            contract.context(owner_caller | {'MYPAGE_MODE': 'desired-plan', 'MYPAGE_EXPECTED_SHA': 'a' * 40,
                                             'TF_WORKSPACE': 'default'}, 'plan')


if __name__ == '__main__':
    unittest.main()
