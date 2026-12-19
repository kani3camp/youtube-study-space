"""terraform.ymlの検査対象SHAとPlan/Apply対象SHAの一致、および資格情報の分離を検証する。"""
from contextlib import redirect_stdout
import importlib.util
import io
import os
import subprocess
from itertools import product
from pathlib import Path
import sys
import tempfile
import unittest
from unittest.mock import patch

from test_ci_workflows import ROOT, load

TERRAFORM_MODE = "${{ inputs.operation == 'apply' && 'normal-apply' || 'normal-plan' }}"

sys.path.insert(0, str(ROOT / 'infra/gcp/tests'))
import test_terraform_source as fixtures

spec = importlib.util.spec_from_file_location('terraform_source_pin', ROOT / '.github/scripts/terraform_source_pin.py')
resolver = importlib.util.module_from_spec(spec)
spec.loader.exec_module(resolver)


class SelectedValidationSourceTest(unittest.TestCase):
    def environment(self, **changes):
        env = fixtures.env() | {'NORMAL_MODE': 'normal-plan',
                                'NORMAL_EXPECTED_SHA': '', 'GITHUB_TOKEN': 'FIXTURE_TOKEN'}
        env.pop('NORMAL_SOURCE_SHA')
        return env | changes

    def test_branch_moves_after_selection_but_validation_and_plan_stay_on_selected_commit(self):
        fixture = fixtures.SourceBoundary()
        with tempfile.TemporaryDirectory() as temporary:
            control, target, env = fixture.fixture(temporary)
            selected_sha = fixture.git(target, 'rev-parse', 'HEAD')
            output = Path(temporary) / 'output'
            env = self.environment(GITHUB_SHA=env['GITHUB_SHA'], NORMAL_SOURCE_BRANCH='feature/selected',
                                   GITHUB_OUTPUT=str(output))
            reply = {'ref': 'refs/heads/feature/selected', 'object': {'type': 'commit', 'sha': selected_sha}}
            with patch.object(resolver.source, 'github', return_value=reply) as api:
                checked = resolver.resolve(env)
                # The target HEAD moves while checks are running.
                (target / 'infra/gcp/environments/dev/main.tf').write_text('# later commit, not checked')
                fixture.git(target, 'add', '.')
                fixture.git(target, '-c', 'user.name=fixture', '-c', 'user.email=fixture@example.invalid',
                            '-c', 'core.hooksPath=/dev/null', '-c', 'commit.gpgsign=false', 'commit', '-qm', 'later')
                self.assertNotEqual(checked, fixture.git(target, 'rev-parse', 'HEAD'))
                validation = Path(temporary) / 'validation'
                fixture.git(Path(temporary), 'clone', '--local', str(target), str(validation))
                fixture.git(validation, 'checkout', '--detach', checked)
                self.assertEqual(fixture.git(validation, 'rev-parse', 'HEAD'), selected_sha)
                self.assertEqual((validation / 'infra/gcp/environments/dev/main.tf').read_text(), '# selected source')
                self.assertNotEqual((validation / 'infra/gcp/environments/dev/main.tf').read_text(),
                                    (control / 'infra/gcp/environments/dev/main.tf').read_text())
                for mode in ('normal-plan', 'normal-apply'):
                    pinned = env | {'NORMAL_EXPECTED_SHA': checked, 'NORMAL_SOURCE_BRANCH': '', 'NORMAL_MODE': mode}
                    resolver.ops.context(pinned)
                    with patch.object(resolver.source, 'require_branch_commit') as proof:
                        planned = resolver.source.resolve(pinned)
                    proof.assert_called_once_with(pinned, checked)
                    self.assertEqual(planned['sha'], checked)
                api.assert_called_once()  # Branch HEAD is never resolved a second time.

    def test_explicit_sha_and_default_source_are_passed_through_without_branch_lookup(self):
        with tempfile.TemporaryDirectory() as temporary:
            for requested in ('', 'b' * 40):
                env = self.environment(NORMAL_EXPECTED_SHA=requested, GITHUB_OUTPUT=str(Path(temporary) / 'output'))
                with patch.object(resolver.source, 'require_branch_commit') as proof, \
                        patch.object(resolver.source, 'github', side_effect=AssertionError('no branch lookup')):
                    self.assertEqual(resolver.resolve(env), requested or env['GITHUB_SHA'])
                self.assertEqual(proof.call_count, int(bool(requested)))

    def test_prod_still_requires_exact_controller_main_sha(self):
        env = self.environment(NORMAL_TARGET='prod', GITHUB_REF='refs/heads/main',
            GITHUB_WORKFLOW_REF=resolver.ops.CALLER + 'refs/heads/main', NORMAL_EXPECTED_SHA='a' * 40)
        with patch.object(resolver.source, 'resolve', side_effect=AssertionError('prod is controller SHA')):
            self.assertEqual(resolver.resolve(env), env['GITHUB_SHA'])
        for change in ({'NORMAL_EXPECTED_SHA': ''}, {'NORMAL_EXPECTED_SHA': 'b' * 40},
                       {'NORMAL_SOURCE_BRANCH': 'feature/source'}):
            with self.subTest(change=change), self.assertRaises(ValueError):
                resolver.resolve(env | change)

    def test_every_request_is_an_owner_dispatch_of_terraform_yml(self):
        for changes in ({'GITHUB_EVENT_NAME': 'pull_request'},
                        {'GITHUB_WORKFLOW_REF': 'kani3camp/youtube-study-space/.github/workflows/ci.yml@refs/heads/dev'},
                        {'GITHUB_RUN_ATTEMPT': '2'}):
            env = self.environment(**changes)
            with self.subTest(changes=changes), \
                    patch.object(resolver.source, 'resolve', side_effect=AssertionError('no target lookup')), \
                    self.assertRaises(ValueError):
                resolver.resolve(env)

    def test_dev_caller_pins_only_the_dispatched_dev_commit_and_terraform_yml_stays_owner_only(self):
        delegate = {'GITHUB_ACTOR': 'chee-su', 'GITHUB_ACTOR_ID': '370935761', 'GITHUB_TRIGGERING_ACTOR': 'chee-su'}
        owner = {'GITHUB_ACTOR': 'kani3camp', 'GITHUB_ACTOR_ID': '54093651', 'GITHUB_TRIGGERING_ACTOR': 'kani3camp'}
        dev_caller = {'GITHUB_WORKFLOW_REF': resolver.ops.terraform_actors.DEV_CALLER}
        for actor in (delegate, owner):
            with tempfile.TemporaryDirectory() as temporary:
                env = self.environment(GITHUB_OUTPUT=str(Path(temporary) / 'output'), **(actor | dev_caller))
                with patch.object(resolver.source, 'github', side_effect=AssertionError('no branch lookup')), \
                        patch.object(resolver.source, 'require_branch_commit', side_effect=AssertionError('no SHA lookup')):
                    self.assertEqual(resolver.resolve(env), env['GITHUB_SHA'])
            for changes in ({'NORMAL_SOURCE_BRANCH': 'feature/source'}, {'NORMAL_EXPECTED_SHA': 'b' * 40},
                            {'GITHUB_REF': 'refs/heads/feature/x'},
                            {'NORMAL_TARGET': 'prod', 'GITHUB_REF': 'refs/heads/main', 'NORMAL_EXPECTED_SHA': 'a' * 40}):
                with self.subTest(actor=actor['GITHUB_ACTOR'], changes=changes), \
                        patch.object(resolver.source, 'resolve', side_effect=AssertionError('no target lookup')), \
                        self.assertRaises(ValueError):
                    resolver.resolve(self.environment(**(actor | dev_caller | changes)))
        # The delegate never pins a source through terraform.yml, on any ref or target.
        for changes in ({}, {'GITHUB_REF': 'refs/heads/feature/x',
                             'GITHUB_WORKFLOW_REF': resolver.ops.CALLER + 'refs/heads/feature/x'},
                        {'NORMAL_TARGET': 'prod', 'GITHUB_REF': 'refs/heads/main',
                         'GITHUB_WORKFLOW_REF': resolver.ops.CALLER + 'refs/heads/main', 'NORMAL_EXPECTED_SHA': 'a' * 40}):
            with self.subTest(terraform_yml=changes), \
                    patch.object(resolver.source, 'resolve', side_effect=AssertionError('no target lookup')), \
                    self.assertRaises(ValueError):
                resolver.resolve(self.environment(**(delegate | changes)))

    def test_untrusted_context_and_selector_failure_publish_no_validation_sha(self):
        for changes in ({'GITHUB_ACTOR_ID': '0'}, {'NORMAL_EXPECTED_SHA': 'invalid'},
                        {'NORMAL_SOURCE_BRANCH': 'feature/source', 'NORMAL_EXPECTED_SHA': 'b' * 40}):
            with self.subTest(changes=changes), tempfile.TemporaryDirectory() as temporary:
                output = Path(temporary) / 'output'
                env = self.environment(GITHUB_OUTPUT=str(output), **changes)
                reply = {'ref': 'refs/heads/feature/source', 'object': {'type': 'commit', 'sha': 'c' * 40}}
                with patch.dict(os.environ, env, clear=True), patch.object(resolver.source, 'github', return_value=reply), \
                        redirect_stdout(io.StringIO()) as log:
                    self.assertEqual(resolver.main(), 1)
                self.assertFalse(output.exists())
                self.assertNotIn('FIXTURE_TOKEN', log.getvalue())

    def test_resolver_publishes_one_sha_for_the_entire_pipeline(self):
        with tempfile.TemporaryDirectory() as temporary:
            output = Path(temporary) / 'output'
            with patch.dict(os.environ, self.environment(GITHUB_OUTPUT=str(output)), clear=True):
                self.assertEqual(resolver.main(), 0)
            outputs = dict(line.split('=', 1) for line in output.read_text().splitlines())
            self.assertEqual(outputs['validation_sha'], 'a' * 40)

    def test_workflow_checks_and_operations_share_sha_but_keep_separate_credentials(self):
        workflow = load(ROOT / '.github/workflows/terraform.yml')
        jobs = workflow['jobs']
        # PR Plans never select a source; only owner dispatches reach the resolver.
        self.assertEqual(jobs['select']['if'], "${{ github.event_name == 'workflow_dispatch' }}")
        checkout = next(step for step in jobs['select']['steps']
                        if step.get('uses', '').startswith('actions/checkout@'))
        self.assertEqual(checkout['with'],
                         {'ref': '${{ github.sha }}', 'fetch-depth': 0, 'persist-credentials': False})
        selection = next(step for step in jobs['select']['steps'] if step.get('id') == 'source')
        self.assertEqual(selection['run'], 'python3 .github/scripts/terraform_source_pin.py')
        self.assertEqual(selection['env'], {
            'NORMAL_TARGET': '${{ steps.select.outputs.target }}', 'NORMAL_MODE': TERRAFORM_MODE,
            'NORMAL_EXPECTED_SHA': "${{ inputs.environment == 'production' && github.sha || inputs.source_sha }}",
            'NORMAL_SOURCE_BRANCH': '${{ inputs.source_branch }}', 'GITHUB_TOKEN': '${{ github.token }}'})
        pinned = '${{ needs.select.outputs.validation_sha }}'
        self.assertEqual(jobs['validate']['uses'], './.github/workflows/ci-gcp-terraform.yml')
        self.assertEqual(jobs['validate']['with'], {'source_sha': pinned})
        validation = load(ROOT / '.github/workflows/ci-gcp-terraform.yml')
        checkout = validation['jobs']['validate']['steps'][2]
        self.assertEqual(checkout['with'], {'ref': '${{ inputs.source_sha }}', 'path': '.ci-source', 'persist-credentials': False})
        for name in ('select', 'validate'):
            self.assertNotIn('id-token', jobs[name].get('permissions', workflow['permissions']))
            self.assertNotIn('environment', jobs[name])
            self.assertNotIn('secrets', jobs[name])
        for name, mode in (('core-plan', 'normal-plan'), ('core-apply', 'normal-apply')):
            call = jobs[name]
            self.assertEqual(call['uses'], './.github/workflows/gcp-terraform-authenticated.yml')
            self.assertEqual(call['with'], {'target': '${{ needs.select.outputs.target }}', 'mode': mode,
                                            'expected_sha': pinned, 'source_branch': ''})
            self.assertEqual(call['permissions'], {'contents': 'read', 'id-token': 'write'})
        self.assertIn('validate', jobs['core-plan']['needs'])
        self.assertEqual(jobs['core-plan']['if'], "${{ inputs.operation == 'plan' && (inputs.component == 'all' || inputs.component == 'core') }}")
        self.assertEqual(jobs['core-apply']['needs'], ['select', 'validate', 'mypage-plan'])
        self.assertIn("needs.validate.result == 'success'", jobs['core-apply']['if'])
        self.assertTrue(jobs['core-apply']['if'].startswith('${{ !cancelled() && '))
        self.assertNotIn('always()', jobs['core-apply']['if'])
        reusable = load(ROOT / '.github/workflows/gcp-terraform-authenticated.yml')
        for role in ('normal_plan', 'normal_apply'):
            steps = reusable['jobs'][role]['steps']
            self.assertEqual(steps[0]['with']['ref'], '${{ github.sha }}')
            self.assertEqual(steps[1]['with']['ref'], '${{ needs.preflight.outputs.source_sha }}')


    def test_gate_accepts_only_the_selected_operation_after_successful_validation(self):
        command = load(ROOT / '.github/workflows/terraform.yml')['jobs']['gate']['steps'][0]['run']
        statuses = ('success', 'skipped', 'failure', 'cancelled')
        for operation, selection, validation, plan, apply in product(
                ('plan', 'apply', 'destroy'), statuses, statuses, statuses, statuses):
            expected = selection == validation == 'success' and (
                (operation == 'plan' and plan == 'success' and apply == 'skipped') or
                (operation == 'apply' and plan == 'skipped' and apply == 'success'))
            result = subprocess.run(['bash', '-c', command], capture_output=True,
                env={'PATH': os.environ.get('PATH', os.defpath), 'OPERATION': operation,
                     'COMPONENT': 'core', 'MYPAGE_STAGE': 'disabled',
                     'MYPAGE_PLAN_RESULT': 'skipped', 'MYPAGE_APPLY_RESULT': 'skipped',
                     'SELECT_RESULT': selection, 'VALIDATE_RESULT': validation,
                     'CORE_PLAN_RESULT': plan, 'CORE_APPLY_RESULT': apply})
            with self.subTest(operation=operation, results=(selection, validation, plan, apply)):
                self.assertEqual(result.returncode == 0, expected)


if __name__ == '__main__':
    unittest.main()
