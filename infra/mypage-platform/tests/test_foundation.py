"""MyPage基盤の受け入れ検査(foundation_contract.py と foundation_ops.py)をテストする。

目的: 想定外のリソース・削除・公開アクセス・外部の認証主体を含むPlanを通してしまう不具合や、認証条件(実行者・ブランチ・コミット)のゆるみを検出する。
使われる場面: infra/mypage-platform/scripts/check-local.sh の `unittest discover`。CI GCP Terraform の terraform-tests(validate.sh 経由)で実行される。他のテストから部品も読み込まれる。
失敗したとき: CI GCP Terraform が失敗し、PRをマージできない。
なくした場合: MyPage基盤の許可範囲ルールの変更が、自動では検査されなくなる。他のテスト(test_runtime.py など)と対象が一部重なる。
"""
from copy import deepcopy
from contextlib import redirect_stderr, redirect_stdout
import io
import hashlib
import json
import os
from pathlib import Path
import re
import subprocess
import sys
import tempfile
import unittest
from unittest.mock import patch

ROOT = Path(__file__).resolve().parents[3]
sys.path.insert(0, str(ROOT / 'infra/mypage-platform/scripts'))
import foundation_contract as c
import foundation_ops as ops


def plan_fixture():
    changes = []
    for address, values in c.resource_contract().items():
        changes.append({'address': address, 'mode': 'managed', 'provider_name': 'registry.terraform.io/hashicorp/google',
                        'change': {'actions': ['create'], 'after': deepcopy(values), 'after_unknown': {}}})
    return {'format_version': '1.2', 'complete': True, 'errored': False,
            'variables': {'runtime_settings': {'value': None}, 'public_invoker': {'value': False}},
            'resource_changes': changes}


def refreshed_metadata_fixture():
    plan = plan_fixture()
    plan['resource_drift'] = []
    for item in plan['resource_changes']:
        if item['address'].endswith('.google_service_account.runtime'):
            item['change']['actions'] = ['no-op']
        if '.google_secret_manager_secret.' not in item['address']:
            continue
        item['change']['actions'] = ['no-op']
        item['change']['after'].update(annotations={}, labels={}, version_aliases={})
        drift = deepcopy(item)
        drift['change']['actions'] = ['update']
        drift['change']['before'] = deepcopy(drift['change']['after'])
        drift['change']['before'].update(annotations=None, labels=None, version_aliases=None)
        plan['resource_drift'].append(drift)
    return plan


def sts_allows(policy, claims):
    """Evaluate a trust policy the way AWS STS does for the conditions it uses: any statement whose
    every operator and key matches (StringEquals: one listed value equals the claim; StringLike: one
    listed pattern matches with `*` and `?` wildcards). A missing claim never matches."""
    def like(pattern, value):
        return re.fullmatch(re.escape(pattern).replace(r'\*', '.*').replace(r'\?', '.'), value, re.S) is not None
    tests = {'StringEquals': lambda expected, value: expected == value, 'StringLike': like}
    def matches(operator, key, expected):
        value = claims.get(key.removeprefix('token.actions.githubusercontent.com:'))
        return value is not None and any(tests[operator](item, value) for item in
                                         (expected if isinstance(expected, list) else [expected]))
    return any(statement['Effect'] == 'Allow' and statement['Action'] == 'sts:AssumeRoleWithWebIdentity' and
               all(matches(operator, key, expected) for operator, values in statement['Condition'].items()
                   for key, expected in values.items())
               for statement in policy['Statement'])


class FoundationTest(unittest.TestCase):
    def test_noop_provider_metadata_does_not_need_an_allowlist(self):
        plan = plan_fixture()
        resource = plan["resource_changes"][0]
        resource["change"]["actions"] = ["no-op"]
        resource["change"]["after"]["future_provider_metadata"] = {"revision": 42}
        observation = deepcopy(resource)
        observation["change"].update(actions=["update"], before={"old_metadata": None})
        plan["resource_drift"] = [observation]
        c.validate_plan(plan)
        for action in (["delete"], ["delete", "create"], ["update"]):
            rejected = deepcopy(plan)
            rejected["resource_changes"][0]["change"]["actions"] = action
            with self.subTest(action=action), self.assertRaises(c.ContractError):
                c.validate_plan(rejected)
        changed = deepcopy(plan)
        changed["resource_drift"][0]["change"]["before"] = {}
        self.assertNotEqual(c.commitment(plan, "v", "a" * 40, "k" * 32),
                            c.commitment(changed, "v", "a" * 40, "k" * 32))

    def test_every_environment_declares_its_runtime_without_a_stage_selection(self):
        for environment in ('dev', 'prod'):
            root = ROOT / 'infra/mypage-platform/environments' / environment
            self.assertFalse((root / 'desired-stage.txt').exists())
            text = (root / 'main.tf').read_text()
            self.assertNotIn('variable "stage"', text)
            self.assertNotIn('count', text.split('module "platform"', 1)[1].split('}', 1)[0])
        module = (ROOT / 'infra/mypage-platform/modules/runtime/main.tf').read_text()
        self.assertNotIn('var.stage', module)
        self.assertEqual(c.MODES, ('desired-plan', 'desired-apply'))
        for mode in c.MODES:
            c.validate_mode(mode)
        for retired in ('foundation-plan', 'registry-apply', 'maintenance-operator-plan', 'maintenance-upgrade-apply',
                        'runtime-private-plan', 'runtime-public-apply', '', None):
            with self.subTest(mode=retired), self.assertRaisesRegex(c.ContractError, '^mypage-mode$'):
                c.validate_mode(retired)

    def test_maintenance_creates_require_every_fixed_name_to_be_unowned(self):
        project = c.PROJECT
        expected = {
            ops.runtime_contract.MAINTENANCE_OPERATOR_SA: f'https://iam.googleapis.com/v1/projects/{project}/serviceAccounts/mypage-maintenance-job@{project}.iam.gserviceaccount.com',
            ops.runtime_contract.MAINTENANCE_INVOKER_SA: f'https://iam.googleapis.com/v1/projects/{project}/serviceAccounts/mypage-maintenance-invoker@{project}.iam.gserviceaccount.com',
            ops.runtime_contract.MAINTENANCE_ROLE: f'https://iam.googleapis.com/v1/projects/{project}/roles/mypageMaintenanceOperator',
            ops.runtime_contract.MAINTENANCE_READ_ROLE: f'https://iam.googleapis.com/v1/projects/{project}/roles/mypageMaintenanceExecutionRead',
            ops.runtime_contract.MAINTENANCE_POOL: f'https://iam.googleapis.com/v1/projects/{c.PROJECT_NUMBER}/locations/global/workloadIdentityPools/mypage-maintenance',
            ops.runtime_contract.MAINTENANCE_PROVIDER: f'https://iam.googleapis.com/v1/projects/{c.PROJECT_NUMBER}/locations/global/workloadIdentityPools/mypage-maintenance/providers/github',
            ops.runtime_contract.MAINTENANCE_JOB: f'https://run.googleapis.com/v2/projects/{project}/locations/asia-southeast2/jobs/mypage-maintenance-operator',
        }
        plan = {'resource_changes': [
            {'address': address, 'change': {'actions': ['create']}} for address in expected
        ]}

        def absent(url, _token):
            raise ops.urllib.error.HTTPError(url, 404, 'not found', None, None)

        with patch.object(ops, 'request', side_effect=absent) as request:
            ops.reject_unowned_resources({'MYPAGE_GCP_ACCESS_TOKEN': 'private-token'}, plan)
        self.assertEqual({call.args[0] for call in request.call_args_list}, set(expected.values()))

        for address in expected:
            with self.subTest(address=address), patch.object(ops, 'request', return_value={}):
                with self.assertRaises(ValueError):
                    ops.reject_unowned_resources(
                        {'MYPAGE_GCP_ACCESS_TOKEN': 'private-token'},
                        {'resource_changes': [{'address': address, 'change': {'actions': ['create']}}]},
                    )

    def test_metadata_cleanup_creates_require_every_fixed_name_to_be_unowned(self):
        project, region, r = c.PROJECT, c.REGION, ops.runtime_contract
        expected = {
            r.METADATA_SA: f'https://iam.googleapis.com/v1/projects/{project}/serviceAccounts/mypage-metadata-cleanup@{project}.iam.gserviceaccount.com',
            r.METADATA_SCHEDULER_SA: f'https://iam.googleapis.com/v1/projects/{project}/serviceAccounts/mypage-metadata-scheduler@{project}.iam.gserviceaccount.com',
            r.METADATA_ROLE: f'https://iam.googleapis.com/v1/projects/{project}/roles/mypageMetadataCleanup',
            r.METADATA_INVOKER_ROLE: f'https://iam.googleapis.com/v1/projects/{project}/roles/mypageMetadataCleanupInvoker',
            r.METADATA_JOB['run']: f'https://run.googleapis.com/v2/projects/{project}/locations/{region}/jobs/mypage-metadata-cleanup',
            r.METADATA_JOB['health']: f'https://run.googleapis.com/v2/projects/{project}/locations/{region}/jobs/mypage-metadata-health',
            r.METADATA_SCHEDULE['run']: f'https://cloudscheduler.googleapis.com/v1/projects/{project}/locations/{region}/jobs/mypage-metadata-cleanup',
            r.METADATA_SCHEDULE['health']: f'https://cloudscheduler.googleapis.com/v1/projects/{project}/locations/{region}/jobs/mypage-metadata-health',
        }
        plan = {'resource_changes': [{'address': address, 'change': {'actions': ['create']}} for address in expected]}

        def absent(url, _token):
            raise ops.urllib.error.HTTPError(url, 404, 'not found', None, None)

        with patch.object(ops, 'request', side_effect=absent) as request:
            ops.reject_unowned_resources({'MYPAGE_GCP_ACCESS_TOKEN': 'private-token'}, plan)
        self.assertEqual({call.args[0] for call in request.call_args_list}, set(expected.values()))
        for address in expected:
            single = {'resource_changes': [{'address': address, 'change': {'actions': ['create']}}]}
            with self.subTest(address=address, outcome='exists'), patch.object(ops, 'request', return_value={}), \
                 self.assertRaisesRegex(ValueError, '^unowned-resource-exists$'):
                ops.reject_unowned_resources({'MYPAGE_GCP_ACCESS_TOKEN': 'private-token'}, single)

            def forbidden(url, _token):
                raise ops.urllib.error.HTTPError(url, 403, 'denied', None, None)

            with self.subTest(address=address, outcome='forbidden'), patch.object(ops, 'request', side_effect=forbidden), \
                 self.assertRaisesRegex(ValueError, '^unowned-resource-lookup$'):
                ops.reject_unowned_resources({'MYPAGE_GCP_ACCESS_TOKEN': 'private-token'}, single)

    def test_new_maintenance_image_role_is_collision_checked_before_apply(self):
        address = ops.runtime_contract.MAINTENANCE_IMAGE_ROLE
        plan = {"resource_changes": [{"address": address, "change": {"actions": ["create"]}}]}
        env = {"MYPAGE_GCP_ACCESS_TOKEN": "private-token"}
        with patch.object(ops, "request", return_value={}) as request:
            with self.assertRaises(ValueError):
                ops.reject_unowned_resources(env, plan)
        self.assertTrue(request.call_args.args[0].endswith("/roles/mypageMaintenanceImageRelease"))

    def test_runtime_settings_do_not_consume_per_build_release_manifest(self):
        fixture = ROOT / 'infra/mypage-platform/environments/dev/tests/runtime-settings.fixture.json'
        value = json.loads(fixture.read_text())
        env = {'MYPAGE_GCP_WIF_PROVIDER':
               'projects/' + value['project_number'] + '/locations/global/workloadIdentityPools/mypage-foundation/providers/github-actions'}
        with tempfile.TemporaryDirectory() as directory, patch.object(ops, 'REPO', Path(directory)):
            file = Path(directory) / 'infra/mypage-platform/environments/dev/runtime-release.json'
            file.parent.mkdir(parents=True)
            before = ops.parse_runtime_settings(json.dumps(value), env)
            self.assertEqual(before['image_digest'], value['image_digest'])
            self.assertEqual(before['hosting_backend_host'], 'mypage-api-eu5mhkcewq-et.a.run.app')
            self.assertEqual(before['previous_image_digest'], '')
            file.write_text('{"image_digest":"bogus","image_source_sha":"bogus"}')
            self.assertEqual(ops.parse_runtime_settings(json.dumps(value), env), before)

    def test_retired_runtime_secret_keys_are_ignored_but_other_unknowns_fail(self):
        value = json.loads((ROOT / 'infra/mypage-platform/environments/dev/tests/runtime-settings.fixture.json').read_text())
        env = {'MYPAGE_GCP_WIF_PROVIDER':
               'projects/' + value['project_number'] + '/locations/global/workloadIdentityPools/mypage-foundation/providers/github-actions'}
        clean = ops.parse_runtime_settings(json.dumps(value), env)
        legacy = value | {
            'maintenance_operator_enabled': True,
            'maintenance_operator_image_digest': 'private-retired-digest',
            'maintenance_operator_image_source_sha': 'private-retired-source',
            'history_coverage_json': '[{"start":"2026-10-01T00:00:00Z","end":"2026-10-02T00:00:00Z"}]',
            # 同意版はソースの定数になった。既存Secretに残る値は検査も転記もしない。
            'privacy_version': 'dev-draft-p',
            'terms_version': 'dev-draft-t',
        }
        self.assertEqual(ops.parse_runtime_settings(json.dumps(legacy), env), clean)
        self.assertNotIn('privacy_version', clean)
        self.assertNotIn('terms_version', clean)
        with self.assertRaisesRegex(c.ContractError, '^runtime-settings-fields$'):
            ops.parse_runtime_settings(json.dumps(value | {'unreviewed': 'x'}), env)
    def test_service_lookup_distinguishes_absence_from_other_failures(self):
        env = {'MYPAGE_GCP_ACCESS_TOKEN': 'private-token'}
        with patch.object(ops, 'request', return_value={'name': 'existing'}) as request:
            self.assertTrue(ops.service_exists(env))
        self.assertTrue(request.call_args.args[0].endswith(
            '/projects/' + c.PROJECT + '/locations/' + c.REGION + '/services/mypage-api'))

        def absent(url, _token):
            raise ops.urllib.error.HTTPError(url, 404, 'not found', None, None)

        with patch.object(ops, 'request', side_effect=absent):
            self.assertFalse(ops.service_exists(env))
        for code in (401, 403, 500):
            def failed(url, _token, code=code):
                raise ops.urllib.error.HTTPError(url, code, 'failed', None, None)

            with self.subTest(code=code), patch.object(ops, 'request', side_effect=failed), \
                    self.assertRaisesRegex(c.ContractError, '^runtime-service-lookup$'):
                ops.service_exists(env)

    def prepare_plan_arguments(self, *, settings, service):
        """Run prepare with fixed native/cloud stubs; return (terraform plan args, import file written)."""
        value = json.loads((ROOT / 'infra/mypage-platform/environments/dev/tests/runtime-settings.fixture.json').read_text())
        env = {'MYPAGE_ROLE': 'plan', 'MYPAGE_MODE': 'desired-plan', 'GITHUB_EVENT_NAME': 'workflow_dispatch',
               'MYPAGE_STATE_ACCOUNT': '123456789012', 'MYPAGE_BACKEND_ROLE_ID': 'FIXTURE_ROLE',
               'GITHUB_SHA': 'a' * 40,
               'MYPAGE_GCP_WIF_PROVIDER': 'projects/' + c.PROJECT_NUMBER + '/locations/global/workloadIdentityPools/mypage-foundation/providers/github-actions'}
        staged = {'plan_hmac_key': 'k' * 32, 'runtime_settings': json.dumps(value) if settings else None}
        commands = []
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            work = root / 'source/environments/dev'
            work.mkdir(parents=True)
            env['GITHUB_OUTPUT'] = str(root / 'output')
            (root / 'foundation.tfplan').write_bytes(b'synthetic saved plan')
            if settings:
                (root / 'runtime-settings.json').write_bytes(c.canonical({'runtime_settings': ops.parse_runtime_settings(staged['runtime_settings'], env)}))

            def run(args, **kwargs):
                commands.append(args)
                if args[:3] == ['aws', 'sts', 'get-caller-identity']:
                    return json.dumps({'Account': '123456789012', 'UserId': 'FIXTURE_ROLE:session',
                                       'Arn': 'arn:aws:sts::123456789012:assumed-role/youtube-study-space-' + c.GITHUB_ENVIRONMENT + '-plan/s'})
                if args[:2] == ['terraform', 'version']:
                    return json.dumps({'terraform_version': (ROOT / 'infra/mypage-platform/.terraform-version').read_text().strip()})
                declared = {'runtime_settings': {'value': ops.parse_runtime_settings(staged['runtime_settings'], env)},
                            'public_invoker': {'value': service}}
                return json.dumps({'variables': declared}) if args[:2] == ['terraform', 'show'] else ''

            with patch.object(c, 'context'), patch.object(ops, 'directory', return_value=root), \
                    patch.object(ops, 'staged_inputs', return_value=staged), \
                    patch.object(ops, 'run', side_effect=run), patch.object(ops, 'state_version', return_value='absent'), \
                    patch.object(ops, 'service_exists', return_value=service), \
                    patch.object(ops, 'verify_runtime_inputs') as inputs, \
                    patch.object(ops, 'verify_owner_public_invoker') as owner, \
                    patch.object(ops, 'validate_plan', return_value=({'resources': 0, 'creates': 0}, ())), \
                    patch.object(ops, 'reject_unowned_resources'), redirect_stdout(io.StringIO()):
                ops.prepare(env)
            imported = (work / 'owner-public-invoker-import.tf').exists()
            public_file = root / ops.PUBLIC_INVOKER_FILE
            public = json.loads(public_file.read_text()) if public_file.exists() else None
            passed = any(arg == '-var-file=' + str(public_file) for args in commands for arg in args)
            self.assertEqual(passed, public is not None)
        self.assertEqual(inputs.called, settings)
        self.assertEqual(owner.called, service)
        return next(args for args in commands if args[:2] == ['terraform', 'plan']), (imported, public)

    def test_prepare_declares_runtime_and_public_invoker_only_from_external_facts(self):
        # 初回構築: Secret値・imageがまだ無い → 基盤だけ。
        args, imported = self.prepare_plan_arguments(settings=False, service=False)
        self.assertFalse(any(arg.startswith('-var') for arg in args))
        self.assertEqual(imported, (False, None))
        # runtime settingsが揃った → 実行系を作るが、まだ無いServiceの公開invokerは宣言しない。
        args, imported = self.prepare_plan_arguments(settings=True, service=False)
        self.assertEqual([arg for arg in args if arg.startswith('-var')][0].split('=', 1)[0], '-var-file')
        self.assertEqual(len([arg for arg in args if arg.startswith('-var')]), 1)
        self.assertEqual(imported, (False, None))
        # Serviceが実在する（DEVの現状）→ オーナーの公開invokerを検証してimportする。
        args, imported = self.prepare_plan_arguments(settings=True, service=True)
        # CLIの-varは未変換の文字列としてPlanに残るため、真偽値のJSON var-fileで渡す。
        self.assertFalse(any(arg.startswith('-var=') for arg in args))
        self.assertEqual(imported, (True, {'public_invoker': True}))
        # 既存Serviceに対して実行設定が欠けたら、実行系を消すPlanを作らずに停止する。
        with self.assertRaisesRegex(c.ContractError, '^runtime-settings-required$'):
            self.prepare_plan_arguments(settings=False, service=True)

    def test_only_an_explicit_unset_means_a_base_only_plan(self):
        # None is only the reviewed explicit unset (initial foundation build). A staged
        # string, including an empty one, is validated and never treated as unset.
        self.assertIsNone(ops.parse_runtime_settings(None, {}))
        for raw in ('', 'x' * 65537, '{', 'null'):
            with self.subTest(size=len(raw)), self.assertRaises(ValueError):
                ops.parse_runtime_settings(raw, {})
        # Without a staged manifest (e.g. a failed Secret Manager read) nothing is read from env.
        with tempfile.TemporaryDirectory() as directory:
            env = {'MYPAGE_ROLE': 'plan', 'GITHUB_EVENT_NAME': 'workflow_dispatch',
                   'MYPAGE_RUNTIME_SETTINGS_JSON': '', 'MYPAGE_PLAN_HMAC_KEY': 'k' * 32}
            with patch.object(ops, 'directory', return_value=Path(directory)):
                with self.assertRaisesRegex(c.ContractError, '^private-inputs-staged$'):
                    ops.runtime_settings(env)
                with self.assertRaisesRegex(c.ContractError, '^private-inputs-staged$'):
                    ops.plan_hmac_key(env)

    def test_preflight_reads_no_private_input_and_inputs_writes_settings_only_when_provided(self):
        value = json.loads((ROOT / 'infra/mypage-platform/environments/dev/tests/runtime-settings.fixture.json').read_text())
        env = {
            'GITHUB_REPOSITORY': c.REPOSITORY, 'GITHUB_REPOSITORY_ID': '340900071',
            'GITHUB_REPOSITORY_OWNER_ID': '54093651', 'GITHUB_EVENT_NAME': 'workflow_dispatch',
            'GITHUB_ACTOR': 'kani3camp', 'GITHUB_ACTOR_ID': '54093651', 'GITHUB_TRIGGERING_ACTOR': 'kani3camp',
            'GITHUB_RUN_ATTEMPT': '1', 'GITHUB_REF': c.REF, 'GITHUB_WORKFLOW_REF': c.CALLER,
            'TF_WORKSPACE': 'default', 'GITHUB_SHA': 'a' * 40, 'MYPAGE_EXPECTED_SHA': 'a' * 40,
            'MYPAGE_MODE': 'desired-plan', 'MYPAGE_ROLE': 'plan',
            'MYPAGE_STATE_ACCOUNT': '123456789012', 'MYPAGE_STATE_BUCKET': 'synthetic-state-bucket',
            'MYPAGE_BACKEND_ROLE_ARN': 'arn:aws:iam::123456789012:role/youtube-study-space-mypage-dev-plan',
            'MYPAGE_BACKEND_ROLE_ID': 'AROA' + 'A' * 17,
            'MYPAGE_GCP_SERVICE_ACCOUNT': 'mypage-foundation-plan@' + c.PROJECT + '.iam.gserviceaccount.com',
            'MYPAGE_GCP_WIF_PROVIDER': 'projects/' + value['project_number'] + '/locations/global/workloadIdentityPools/mypage-foundation/providers/github-actions',
            # Retired step-env transport: present values must never be read.
            'MYPAGE_PLAN_HMAC_KEY': 'retired-env-key-that-must-not-be-read-at-all',
            'MYPAGE_RUNTIME_SETTINGS_JSON': '{"retired": true}',
        }
        expected = ops.parse_runtime_settings(json.dumps(value), env)
        inputs = ops.private_inputs_module()
        source = inputs.TARGETS['mypage-dev']['source']
        for settings, key in ((True, 'k' * 32), (False, 'k' * 32), (True, None), (True, 'short')):
            with self.subTest(settings=settings, key=key), tempfile.TemporaryDirectory() as directory:
                root = Path(directory) / 'private'

                def copytree(_source, destination, **_kwargs):
                    (destination / 'environments/dev').mkdir(parents=True)

                with patch.object(ops, 'directory', return_value=root), patch.object(ops.shutil, 'copytree', side_effect=copytree):
                    ops.preflight(env)
                self.assertFalse((root / 'runtime-settings.json').exists())
                staged = {'runtime_settings': json.dumps(value) if settings else None}
                if key is not None:
                    staged['plan_hmac_key'] = key
                versions = {name: inputs.TARGETS['mypage-dev']['inputs'][name]['version'] for name in staged}
                inputs.write_manifest(root, inputs.manifest('mypage-dev', 'plan', 'workflow_dispatch', source, staged,
                                                            versions if source == inputs.SECRET_MANAGER else {}))
                with patch.object(ops, 'directory', return_value=root), redirect_stdout(io.StringIO()) as output:
                    if key is None:
                        with self.assertRaisesRegex(c.ContractError, '^private-inputs-staged$'):
                            ops.validate_inputs(env)
                        continue
                    if key == 'short':
                        with self.assertRaisesRegex(c.ContractError, '^private-inputs-plan-key$'):
                            ops.validate_inputs(env)
                        continue
                    ops.validate_inputs(env)
                self.assertIn('::add-mask::' + key, output.getvalue())
                if settings:
                    written = json.loads((root / 'runtime-settings.json').read_text())
                    self.assertEqual(written, {'runtime_settings': expected})
                else:
                    self.assertFalse((root / 'runtime-settings.json').exists())
                # The import is decided only after the credentialed Service lookup.
                self.assertFalse((root / 'source/environments/dev/owner-public-invoker-import.tf').exists())

    def test_plan_key_that_could_escape_the_log_mask_is_rejected_before_any_output(self):
        """The key is joined raw to `::add-mask::`, so only one printable ASCII line may reach it."""
        value = json.loads((ROOT / 'infra/mypage-platform/environments/dev/tests/runtime-settings.fixture.json').read_text())
        env = {
            'GITHUB_REPOSITORY': c.REPOSITORY, 'GITHUB_REPOSITORY_ID': '340900071',
            'GITHUB_REPOSITORY_OWNER_ID': '54093651', 'GITHUB_EVENT_NAME': 'workflow_dispatch',
            'GITHUB_ACTOR': 'kani3camp', 'GITHUB_ACTOR_ID': '54093651', 'GITHUB_TRIGGERING_ACTOR': 'kani3camp',
            'GITHUB_RUN_ATTEMPT': '1', 'GITHUB_REF': c.REF, 'GITHUB_WORKFLOW_REF': c.CALLER,
            'TF_WORKSPACE': 'default', 'GITHUB_SHA': 'a' * 40, 'MYPAGE_EXPECTED_SHA': 'a' * 40,
            'MYPAGE_MODE': 'desired-plan', 'MYPAGE_ROLE': 'plan', 'MYPAGE_STATE_ACCOUNT': '123456789012',
            'MYPAGE_GCP_WIF_PROVIDER': 'projects/' + value['project_number'] + '/locations/global/workloadIdentityPools/mypage-foundation/providers/github-actions',
        }
        inputs = ops.private_inputs_module()
        source = inputs.TARGETS['mypage-dev']['source']
        secret = 'SYNTHETICKEYPARTONE' + 'x' * 16
        tail = 'SYNTHETICKEYPARTTWO' + 'y' * 16
        bad = {'newline': secret + '\n' + tail, 'carriage-return': secret + '\r' + tail, 'crlf': secret + '\r\n' + tail,
               'workflow-escape': secret + '%0A' + tail, 'percent': secret + '%' + tail, 'space': secret + ' ' + tail,
               'tab': secret + '\t' + tail, 'nul': secret + '\x00' + tail, 'unicode-separator': secret + '\u2028' + tail,
               'non-ascii': secret + 'é' + tail, 'trailing-newline': secret + tail + '\n', 'too-long': secret * 40}
        good = 'Base64+/Like_Key-' + 'Z' * 20 + '=='
        for name, key in (*bad.items(), ('good', good)):
            with self.subTest(case=name), tempfile.TemporaryDirectory() as directory:
                root = Path(directory) / 'private'
                root.mkdir(mode=0o700)
                staged = {'plan_hmac_key': key, 'runtime_settings': None}
                versions = {item: inputs.TARGETS['mypage-dev']['inputs'][item]['version'] for item in staged}
                inputs.write_manifest(root, inputs.manifest('mypage-dev', 'plan', 'workflow_dispatch', source, staged,
                                                            versions if source == inputs.SECRET_MANAGER else {}))
                out, err = io.StringIO(), io.StringIO()
                with patch.object(ops, 'directory', return_value=root), patch.dict(os.environ, env, clear=True), \
                        patch.object(sys, 'argv', ['foundation_ops.py', 'inputs']), redirect_stdout(out), redirect_stderr(err):
                    code = ops.main()
                printed = out.getvalue() + err.getvalue()
                if name == 'good':
                    self.assertEqual(code, 0, printed)
                    self.assertEqual(out.getvalue().splitlines()[0], '::add-mask::' + good)
                    continue
                self.assertEqual(code, 1)
                self.assertIn('check=private-inputs-plan-key', err.getvalue())
                self.assertNotIn('::add-mask::', printed)
                # No fragment of the synthetic key reaches the public log.
                for fragment in ('SYNTHETICKEY', 'x' * 8, 'y' * 8):
                    self.assertNotIn(fragment, printed)

    def plan_error_entries(self, native):
        private = 'private-command-output-and-credential-marker'
        result = ops.subprocess.CompletedProcess(['terraform', private], 1, '', native)
        output, errors = io.StringIO(), io.StringIO()
        with patch.object(sys, 'argv', ['foundation_ops.py', 'execute']), \
                patch.object(ops.subprocess, 'run', return_value=result), \
                patch.object(ops, 'prepare', side_effect=lambda env: ops.run(['terraform', private], check='terraform-plan')), \
                redirect_stdout(output), redirect_stderr(errors):
            self.assertEqual(ops.main(), 1)
        line = next(item for item in output.getvalue().splitlines() if item.startswith('Terraform plan errors: '))
        return json.loads(line.removeprefix('Terraform plan errors: ').removesuffix('.')), output.getvalue() + errors.getvalue()

    def test_native_plan_failures_publish_only_public_error_addresses_and_status(self):
        private = 'private-command-output-and-credential-marker'
        job_iam = 'module.platform.google_cloud_run_v2_job_iam_member.maintenance_invoker[0]'
        secret_address = 'module.platform.private_secret.credential_marker'
        plain = (
            # -no-color: Terraform 1.16 prints plain diagnostics without box characters.
            "Error: Error reading thing: googleapi: Error 403: " + private + " with " + secret_address + ",\n\n"
            "  with " + secret_address + ",\n"
            "  with module.platform.google_service_account.maintenance_operator[98765432101234567890],\n"
            "  on body-text line 7\n"
            "  with " + job_iam + ",\n"
            "  on ../../modules/runtime/main.tf line 1, in resource \"x\" \"y\":\n"
            "   1: resource \"x\" \"y\" { " + private + " }\n\n"
            "Warning: not an error Error 404\n\n  with module.platform.google_service_account.maintenance_operator[0],\n\n"
            "Error: " + private + " without address or status\n\n"
            "Error: Error 418 " + private + "\n\n  with " + secret_address + ",\n\n"
            "Error: missing status\n\n  with module.platform.google_iam_workload_identity_pool.maintenance_github[0],\n"
            "  on ../../modules/runtime/main.tf line 2:\n\n"
            "Error: Error 403 undefined index\n\n"
            "  with module.platform.google_service_account.maintenance_operator[98765432101234567890],\n"
            "  on ../../modules/runtime/main.tf line 3:\n\n"
            "Error: Error 403 location-less body line\n\n  with " + job_iam + ",\n")
        entries, printed = self.plan_error_entries(plain)
        self.assertEqual(entries, [
            {'address': job_iam, 'status': '403'},
            {'address': '<withheld>', 'status': '<withheld>'},
            {'address': '<withheld>', 'status': '<withheld>'},
            {'address': 'module.platform.google_iam_workload_identity_pool.maintenance_github[0]', 'status': '<withheld>'},
            {'address': '<withheld>', 'status': '403'},
            {'address': '<withheld>', 'status': '403'},
        ])
        self.assertNotIn(private, printed)
        self.assertNotIn(secret_address, printed)
        self.assertNotIn('98765432101234567890', printed)
        boxed = ("\u2577\n\u2502 Error: googleapi: Error 409: " + private + "\n\u2502 \n"
                 "\u2502   with " + job_iam + ",\n\u2502   on ../../modules/runtime/main.tf line 4:\n\u2575\n")
        entries, printed = self.plan_error_entries(boxed)
        self.assertEqual(entries, [{'address': job_iam, 'status': '409'}])
        self.assertNotIn(private, printed)

    def test_native_plan_failures_publish_only_fixed_diagnostic_labels(self):
        private = 'private-command-output-and-credential-marker'
        cases = (
            ("Permission 'run.services.get' denied", 'terraform-plan-permission-run.services.get'),
            ("Permission 'iam.googleapis.com/workloadIdentityPools.getAttestationRules' denied",
             'terraform-plan-permission-iam.workloadIdentityPools.getAttestationRules'),
            ("Permission 'iam.googleapis.com/workloadIdentityPools.get' denied", 'terraform-plan-permission-iam.workloadIdentityPools.get'),
            ("Permission 'private.googleapis.com/unreviewed.permission' denied", 'terraform-plan'),
            ("Permission 'private.unreviewed.permission' denied", 'terraform-plan'),
            ('SERVICE_DISABLED', 'terraform-plan-api-disabled'),
            ('Error acquiring the state lock', 'terraform-plan-state-lock'),
            ('Error: Invalid value for variable', 'terraform-plan-variable-validation'),
            ('Error: Invalid function argument', 'terraform-plan-function-argument'),
            ('Error: Invalid provider configuration', 'terraform-plan-provider-configuration'),
            ('Error: Unsupported argument', 'terraform-plan-unsupported-argument'),
            ('unclassified native error', 'terraform-plan'),
        )
        for native, expected in cases:
            with self.subTest(native=native):
                result = ops.subprocess.CompletedProcess(['terraform', private], 1, private, native + '\n' + private)
                output, stdout = io.StringIO(), io.StringIO()
                with patch.object(sys, 'argv', ['foundation_ops.py', 'execute']), \
                        patch.object(ops.subprocess, 'run', return_value=result), \
                        patch.object(ops, 'prepare', side_effect=lambda env: ops.run(['terraform', private], check='terraform-plan')), \
                        redirect_stderr(output), redirect_stdout(stdout):
                    self.assertEqual(ops.main(), 1)
                self.assertIn('check=' + expected + '.', output.getvalue())
                printed = output.getvalue() + stdout.getvalue()
                self.assertNotIn(private, printed)
                for unreviewed in ('private.unreviewed.permission', 'private.googleapis.com/unreviewed.permission', 'unreviewed.permission'):
                    self.assertNotIn(unreviewed, printed)
        success = ops.subprocess.CompletedProcess(['terraform'], 0, private, '')
        with patch.object(ops.subprocess, 'run', return_value=success):
            self.assertEqual(ops.run(['terraform'], check='terraform-plan'), private)

    def test_runtime_inputs_match_exact_source_digest_and_enabled_metadata_only(self):
        value = json.loads((ROOT / 'infra/mypage-platform/environments/dev/tests/runtime-settings.fixture.json').read_text())
        env = {'GITHUB_SHA': 'a' * 40, 'MYPAGE_GCP_ACCESS_TOKEN': 'private-token-marker'}
        prefix = 'projects/' + c.PROJECT + '/locations/asia-southeast2/repositories/mypage/packages/mypage-api'
        tag = {'version': prefix + '/versions/sha256:' + value['image_digest'].split('@sha256:')[1]}
        with patch.object(ops, 'request', side_effect=[tag, *[{'state': 'ENABLED'} for _ in range(3)]]) as request:
            ops.verify_runtime_inputs(env, value)
        urls = [call.args[0] for call in request.call_args_list]
        self.assertEqual(urls[0], 'https://artifactregistry.googleapis.com/v1/' + prefix + '/tags/' + env['GITHUB_SHA'])
        self.assertEqual(urls[1:], [
            'https://secretmanager.googleapis.com/v1/projects/' + c.PROJECT + '/secrets/' + secret + '/versions/' + value[field]
            for secret, field in [('mypage-oauth-client-id', 'oauth_client_id_version'),
                                  ('mypage-oauth-client-secret', 'oauth_client_secret_version'),
                                  ('mypage-youtube-api-key', 'youtube_api_key_version')]])
        self.assertTrue(all(':access' not in url for url in urls))
        for responses, expected in (
            ([{'version': 'private-rejected-image-marker'}], 'runtime-source-image-digest'),
            ([tag, {'state': 'private-rejected-state-marker'}], 'runtime-secret-version-enabled'),
        ):
            output = io.StringIO()
            with patch.object(sys, 'argv', ['foundation_ops.py', 'execute']), \
                    patch.object(ops, 'request', side_effect=responses), \
                    patch.object(ops, 'prepare', side_effect=lambda ignored: ops.verify_runtime_inputs(env, value)), \
                    redirect_stderr(output):
                self.assertEqual(ops.main(), 1)
            self.assertIn('check=' + expected + '.', output.getvalue())
            self.assertNotIn('private-', output.getvalue())

    def test_terraform_bootstrap_image_source_may_be_an_ancestor(self):
        value = json.loads((ROOT / 'infra/mypage-platform/environments/dev/tests/runtime-settings.fixture.json').read_text())
        value['image_source_sha'] = 'b' * 40
        env = {'GITHUB_SHA': 'a' * 40, 'MYPAGE_GCP_ACCESS_TOKEN': 'private-token-marker'}
        prefix = 'projects/' + c.PROJECT + '/locations/asia-southeast2/repositories/mypage/packages/mypage-api'
        tag = {'version': prefix + '/versions/sha256:' + value['image_digest'].split('@sha256:')[1]}
        with patch.object(ops, 'run', side_effect=['', '']) as run, \
                patch.object(ops, 'request', side_effect=[tag, *[{'state': 'ENABLED'} for _ in range(3)]]) as request:
            ops.verify_runtime_inputs(env, value)
        self.assertEqual(run.call_args_list[0].args[0], ['git', 'fetch', '--no-tags', '--depth=1', 'origin', 'b' * 40])
        self.assertTrue(request.call_args_list[0].args[0].endswith('/tags/' + 'b' * 40))
        self.assertEqual(run.call_args_list[1].args[0],
                         ['git', 'merge-base', '--is-ancestor', 'b' * 40, env['GITHUB_SHA']])
        with patch.object(ops, 'run', side_effect=['', ValueError('unreviewed-ancestor')]), \
             patch.object(ops, 'request') as request:
            with self.assertRaises(ValueError):
                ops.verify_runtime_inputs(env, value)
            request.assert_not_called()
        for source in ['--upload-pack=private', 'b' * 39, 'B' * 40]:
            with self.subTest(source=source), patch.object(ops, 'run') as run:
                with self.assertRaisesRegex(c.ContractError, '^runtime-image-source-sha$'):
                    ops.verify_runtime_inputs(env, value | {'image_source_sha': source})
                run.assert_not_called()

    def test_public_invoker_preflight_requires_the_exact_unconditional_owner_binding(self):
        env = {'MYPAGE_GCP_ACCESS_TOKEN': 'private-token-marker'}
        valid = {'bindings': [{'role': 'roles/run.invoker', 'members': ['allUsers']}]}
        with patch.object(ops, 'request', return_value=valid) as request:
            ops.verify_owner_public_invoker(env)
        self.assertTrue(request.call_args.args[0].endswith('/services/mypage-api:getIamPolicy?options.requestedPolicyVersion=3'))
        for policy in ({}, {'bindings': [{'role': 'roles/run.admin', 'members': ['allUsers']}]},
                       {'bindings': [{'role': 'roles/run.invoker', 'members': ['allUsers'], 'condition': {'expression': 'true'}}]},
                       {'bindings': valid['bindings'] + [{'role': 'roles/run.admin', 'members': ['allAuthenticatedUsers']}]}):
            with self.subTest(policy=policy), patch.object(ops, 'request', return_value=policy), self.assertRaisesRegex(c.ContractError, '^runtime-owner-public-invoker$'):
                ops.verify_owner_public_invoker(env)

    def test_base_plan_adds_only_the_immutable_environment_repository(self):
        plan = plan_fixture()
        address = 'module.platform.google_artifact_registry_repository.mypage'
        for item in plan['resource_changes']:
            item['change']['actions'] = ['create'] if item['address'] == address else ['no-op']
        plan['resource_changes'].sort(key=lambda item: item['address'] == address)
        self.assertEqual(c.validate_plan(plan), {'resources': 9, 'creates': 1})
        for key, bad in (
            ('project', 'youtube-study-space'), ('location', 'asia-northeast2'), ('repository_id', 'gcf-artifacts'),
            ('format', 'NPM'), ('mode', 'REMOTE_REPOSITORY'), ('cleanup_policy_dry_run', False),
            ('docker_config', [{'immutable_tags': False}]), ('remote_repository_config', [{'description': 'unreviewed'}]),
            ('virtual_repository_config', [{'upstream_policies': []}]), ('cleanup_policies', [{'id': 'delete'}]),
        ):
            rejected = deepcopy(plan)
            rejected['resource_changes'][-1]['change']['after'][key] = bad
            with self.subTest(field=key), self.assertRaises(ValueError):
                c.validate_plan(rejected)
        for actions in (['update'], ['delete'], ['delete', 'create']):
            rejected = deepcopy(plan)
            rejected['resource_changes'][-1]['change']['actions'] = actions
            with self.subTest(actions=actions), self.assertRaises(ValueError):
                c.validate_plan(rejected)

    def test_post_apply_noop_accepts_only_the_same_secret_resource_name(self):
        plan = plan_fixture()
        for item in plan['resource_changes']:
            item['change']['actions'] = ['no-op']
            if '.google_secret_manager_secret_iam_member.' in item['address']:
                short = item['change']['after']['secret_id']
                item['change']['after']['secret_id'] = 'projects/' + c.PROJECT + '/secrets/' + short
        original = deepcopy(plan)
        self.assertEqual(c.validate_plan(plan), {'resources': 9, 'creates': 0})
        self.assertEqual(plan, original)
        iam = next(i for i, item in enumerate(plan['resource_changes'])
                   if '.google_secret_manager_secret_iam_member.' in item['address'])
        for rejected in (
            'projects/youtube-study-space/secrets/mypage-oauth-client-id',
            'projects/' + c.PROJECT + '/secrets/other-secret',
            'projects/' + c.PROJECT + '/secrets/mypage-oauth-client-id/versions/1',
            'untrusted/prefix/mypage-oauth-client-id',
            'projects/123456789/secrets/mypage-oauth-client-id',
        ):
            changed = deepcopy(plan)
            changed['resource_changes'][iam]['change']['after']['secret_id'] = rejected
            with self.subTest(rejected=rejected), self.assertRaises(ValueError):
                c.validate_plan(changed)
        # Secretメタデータ資源の短い名前の仕様を緩めない。
        metadata = next(item for item in plan['resource_changes'] if '.google_secret_manager_secret.' in item['address'])
        metadata['change']['after']['secret_id'] = 'projects/' + c.PROJECT + '/secrets/mypage-oauth-client-id'
        with self.assertRaises(ValueError):
            c.validate_plan(plan)

    def test_rejected_plan_values_never_enter_public_diagnostics(self):
        plan = plan_fixture()
        private = 'private-project-and-secret-payload-marker'
        plan['resource_changes'][0]['change']['after']['project'] = private
        output = io.StringIO()
        with patch.object(sys, 'argv', ['foundation_ops.py', 'execute']), \
                patch.object(ops, 'prepare', side_effect=lambda env: c.validate_plan(plan)), \
                redirect_stderr(output):
            self.assertEqual(ops.main(), 1)
        self.assertIn('check=resource-value-project', output.getvalue())
        self.assertNotIn(private, output.getvalue())

    def test_only_nine_expected_base_resources_are_admitted(self):
        self.assertEqual(c.validate_plan(plan_fixture()), {'resources': 9, 'creates': 9})
        changes = plan_fixture()['resource_changes']
        changes[0]['change']['actions'] = ['no-op']
        self.assertEqual(c.validate_plan(plan_fixture() | {'resource_changes': changes})['creates'], 8)

    def test_rejects_deletion_public_access_foreign_principals_secret_versions_and_unknowns(self):
        mutations = [
            lambda p: p['resource_changes'][0]['change'].update(actions=['delete', 'create']),
            lambda p: p['resource_changes'][0]['change'].update(actions=['update']),
            lambda p: p['resource_changes'].append({'address': 'google_cloud_run_v2_service_iam_member.public_invoker'}),
            lambda p: p['resource_changes'].append({'address': 'google_secret_manager_secret_version.raw_value'}),
            lambda p: p['resource_changes'][0]['change']['after'].update(project='youtube-study-space'),
            lambda p: p['resource_changes'][-2]['change']['after'].update(member='allUsers'),
            lambda p: p['resource_changes'][-2]['change']['after'].update(condition=[{'expression': 'true'}]),
            lambda p: p['resource_changes'][0]['change']['after_unknown'].update(account_id=True),
            lambda p: p['resource_changes'].pop(),
            lambda p: p.update(complete=False),
            lambda p: p.update(resource_drift=[{'address': 'unreviewed'}]),
            lambda p: p['resource_changes'].append({'address': 'module.platform.google_cloud_run_v2_service.api[0]'}),
            lambda p: p['resource_changes'][1]['change']['after']['replication'][0].update(user_managed=[{}]),
        ]
        for mutate in mutations:
            plan = plan_fixture()
            mutate(plan)
            with self.subTest(mutation=mutate), self.assertRaises(ValueError):
                c.validate_plan(plan)

    def test_private_plan_commitment_binds_changes_source_and_state(self):
        plan = plan_fixture()
        key = 'private-key-for-synthetic-tests-only'
        digest = c.commitment(plan, 'absent', 'a' * 40, key)
        self.assertEqual(digest, c.commitment(plan | {'timestamp': 'later'}, 'absent', 'a' * 40, key))
        for changed, version, sha in ((plan | {'applyable': False}, 'absent', 'a' * 40), (plan, 'new-version', 'a' * 40), (plan, 'absent', 'b' * 40), (plan | {'resource_drift': [{'address': 'changed'}]}, 'absent', 'a' * 40)):
            self.assertNotEqual(digest, c.commitment(changed, version, sha, key))

    def test_provider_actions_cannot_bypass_resource_boundary(self):
        plan = plan_fixture() | {'action_invocations': [{'address': 'action.google_arbitrary.call'}]}
        with self.assertRaises(ValueError):
            c.validate_plan(plan)

    def test_nested_false_unknown_masks_are_known_but_nested_true_is_rejected(self):
        plan = plan_fixture()
        secret = next(x for x in plan['resource_changes'] if '.google_secret_manager_secret.' in x['address'])
        secret['change']['after_unknown']['replication'] = [{'auto': [{'customer_managed_encryption': []}]}]
        c.validate_plan(plan)
        secret['change']['after_unknown']['replication'][0]['auto'][0]['customer_managed_encryption'] = True
        with self.assertRaises(ValueError):
            c.validate_plan(plan)

    def test_every_credentialed_operation_is_a_manual_dispatch_from_its_own_workflow(self):
        env = {
            'GITHUB_REPOSITORY': c.REPOSITORY, 'GITHUB_REPOSITORY_ID': '340900071',
            'GITHUB_REPOSITORY_OWNER_ID': '54093651', 'GITHUB_EVENT_NAME': 'workflow_dispatch',
            'GITHUB_ACTOR': 'kani3camp', 'GITHUB_ACTOR_ID': '54093651',
            'GITHUB_TRIGGERING_ACTOR': 'kani3camp', 'GITHUB_RUN_ATTEMPT': '1',
            'GITHUB_REF': c.REF, 'TF_WORKSPACE': 'default', 'GITHUB_SHA': 'a' * 40,
            'MYPAGE_EXPECTED_SHA': 'a' * 40, 'MYPAGE_MODE': 'image-build',
        }
        for component, item in c.IMAGE_COMPONENTS.items():
            image = env | {'MYPAGE_IMAGE_COMPONENT': component, 'GITHUB_WORKFLOW_REF': item['caller']}
            with self.subTest(component=component):
                c.context(image, 'apply', image=True)
                # No push or other event can build or deploy an application image.
                for event in ('push', 'pull_request', 'workflow_run'):
                    with self.assertRaises(ValueError):
                        c.context(image | {'GITHUB_EVENT_NAME': event}, 'apply', image=True)
                # Each image is built only by the Deploy workflow of its own use case.
                for other in [c.CALLER] + [x['caller'] for x in c.IMAGE_COMPONENTS.values() if x is not item]:
                    with self.assertRaises(ValueError):
                        c.context(image | {'GITHUB_WORKFLOW_REF': other}, 'apply', image=True)
        for bad in ('', 'mypage-api', 'all'):
            with self.subTest(component=bad), self.assertRaises(ValueError):
                c.context(env | {'MYPAGE_IMAGE_COMPONENT': bad, 'GITHUB_WORKFLOW_REF': c.CALLER}, 'apply', image=True)
        with self.assertRaises(ValueError):
            c.subject('apply', 'push')
        # DEV Apply: the owner's terraform.yml / image statement, then (delegated only) the separate
        # DEV_CALLER statement.
        self.assertEqual(c.trust_policy('123456789012', 'apply')['Statement'],
                         c.trust_policy('123456789012', 'apply', dev_caller=True)['Statement'][:1])
        apply = c.trust_policy('123456789012', 'apply', dev_caller=True)['Statement']
        self.assertEqual(len(apply), 2)
        self.assertEqual(apply[0]['Condition']['StringEquals']['token.actions.githubusercontent.com:sub'], c.subject('apply'))
        self.assertEqual(apply[1]['Condition']['StringEquals']['token.actions.githubusercontent.com:sub'],
                         c.subject('apply', workflow=c.DEV_CALLER))

    def test_provider_condition_pairs_each_environment_caller_and_exact_subject(self):
        condition = c.provider_condition(dev_caller=True)
        self.assertLessEqual(len(condition), c.CONDITION_LIMIT)
        # The second clause is the owner's PR Plan (test_pr_plan.py), the last the DEV-only caller,
        # which only the delegated condition carries.
        tail = ' || (' + c.dev_caller_clause() + ')'
        self.assertTrue(condition.endswith(tail))
        owner = condition[:-len(tail)]
        self.assertEqual(owner, c.provider_condition())
        self.assertTrue(owner.startswith('(') and owner.count(') || (') == 1)
        dispatch = condition[1:condition.index(') || (')]
        prefix, listed = dispatch.split(' && assertion.sub in ')
        expected = [('plan', c.CALLER), ('apply', c.CALLER)] + [
            ('apply', item['caller']) for _, item in sorted(c.IMAGE_COMPONENTS.items())]
        # The clause list is exact, so image callers never reach the Plan Environment.
        self.assertEqual(json.loads(listed), [c.subject(kind, 'workflow_dispatch', workflow)
                                              for kind, workflow in expected])
        for clause in ('assertion.repository_id == "340900071"', 'assertion.actor_id == "54093651"',
                       'assertion.ref == ' + json.dumps(c.REF),
                       'assertion.job_workflow_ref == ' + json.dumps(c.REUSABLE),
                       'assertion.event_name == "workflow_dispatch"', 'assertion.run_attempt == "1"',
                       'assertion.workflow_sha == assertion.job_workflow_sha'):
            self.assertIn(clause, prefix)
        self.assertNotIn('||', dispatch)
        self.assertNotIn('push', condition)

    def dev_env(self, **changes):
        return {'GITHUB_REPOSITORY': c.REPOSITORY, 'GITHUB_REPOSITORY_ID': '340900071',
                'GITHUB_REPOSITORY_OWNER_ID': '54093651', 'GITHUB_EVENT_NAME': 'workflow_dispatch',
                'GITHUB_ACTOR': 'chee-su', 'GITHUB_ACTOR_ID': '370935761', 'GITHUB_TRIGGERING_ACTOR': 'chee-su',
                'GITHUB_RUN_ATTEMPT': '1', 'GITHUB_REF': c.REF, 'GITHUB_WORKFLOW_REF': c.DEV_CALLER,
                'TF_WORKSPACE': 'default', 'GITHUB_SHA': 'a' * 40, 'MYPAGE_EXPECTED_SHA': 'a' * 40,
                'MYPAGE_MODE': 'desired-plan'} | changes

    def test_owner_clauses_and_statements_are_unchanged_by_the_dev_caller(self):
        # The owner-only DEV condition is exactly the one reviewed before #1873 (2646 characters), and
        # removing the DEV-only caller clause from the delegated condition yields it. The owner's AWS
        # statements keep one actor. The DEV Apply owner statement is the one reviewed before #1873; in
        # the delegated trust the DEV Plan owner statements are merged into one with the same meaning
        # (test_trust_admits_only_*).
        apply_owner = c.trust_policy('123456789012', 'apply', dev_caller=True)['Statement'][0]
        self.assertEqual(hashlib.sha256(json.dumps(apply_owner, sort_keys=True).encode()).hexdigest(),
                         '3efe6e0975eba2f708c8d509e34d43c10a314060d3a34f77d8837215fc8f7711')
        before = c.provider_condition()
        self.assertEqual(c.provider_condition(dev_caller=True), before + ' || (' + c.dev_caller_clause() + ')')
        self.assertEqual(len(before), 2646)
        self.assertEqual(hashlib.sha256(before.encode()).hexdigest(),
                         '7dc59ceaf50480716485a1140d4a44da981f733ddabec91f25a27525d9dcdd96')
        self.assertNotIn('370935761', before)
        self.assertNotIn(c.DEV_CALLER_NAME, before)
        # The owner-only DEV trust is the one reviewed before #1873, byte for byte (Plan: the owner's
        # manual Plan and PR Plan statements; Apply: the owner's statement).
        self.assertEqual([hashlib.sha256(json.dumps(c.trust_policy('123456789012', kind), sort_keys=True).encode()).hexdigest()
                          for kind in ('plan', 'apply')],
                         ['d1196b2e55472d3bcfd27e4662131b17ef4914440b77130c4c710a83991454e7',
                          'a4ae36d10ee9e2fc06d810ac488019fb04b1d6b289ee7b64fdbc80932d7ab61c'])
        for kind in ('plan', 'apply'):
            self.assertNotIn(c.DEV_CALLER_NAME, json.dumps(c.trust_policy('123456789012', kind)))
            self.assertNotIn('370935761', json.dumps(c.trust_policy('123456789012', kind)))
            statements = c.trust_policy('123456789012', kind, dev_caller=True)['Statement']
            for statement in statements[:-1]:
                self.assertEqual(statement['Condition']['StringEquals']['token.actions.githubusercontent.com:actor_id'], '54093651')
                self.assertNotIn(c.DEV_CALLER_NAME, json.dumps(statement))

    def test_trust_admits_only_the_owner_paths_and_the_dev_caller_for_dev_actors(self):
        owner, delegate = c.OWNER_ID, '370935761'
        subjects = {'manual-plan': c.subject('plan'), 'manual-apply': c.subject('apply'),
                    'dev-plan': c.subject('plan', workflow=c.DEV_CALLER),
                    'dev-apply': c.subject('apply', workflow=c.DEV_CALLER),
                    'pr-1': c.pr_subject('1'), 'pr-42': c.pr_subject('42'), 'pr-max': c.pr_subject('999999999'),
                    # The PR pattern never stretches to the Apply Environment or a dispatch.
                    'pr-apply': c.pr_subject('42').replace('mypage-dev-plan', 'mypage-dev-apply'),
                    'pr-dispatch': c.pr_subject('42').replace('event_name:pull_request', 'event_name:workflow_dispatch')}
        subjects |= {'image-' + name: c.subject('apply', workflow=item['caller']) for name, item in c.IMAGE_COMPONENTS.items()}
        actors = {'owner': owner, 'delegate': delegate, 'unregistered': '999999999', 'empty': ''}
        allowed = {'plan': {('owner', 'manual-plan'), ('owner', 'pr-1'), ('owner', 'pr-42'), ('owner', 'pr-max'),
                            ('owner', 'dev-plan'), ('delegate', 'dev-plan')},
                   'apply': {('owner', 'manual-apply'), ('owner', 'dev-apply'), ('delegate', 'dev-apply')}}
        for kind, expected in allowed.items():
            policy = c.trust_policy('123456789012', kind, dev_caller=True)
            admitted = {(who, name) for who, actor_id in actors.items() for name, sub in subjects.items()
                        if sts_allows(policy, {'aud': 'sts.amazonaws.com', 'sub': sub, 'actor_id': actor_id})}
            self.assertEqual(admitted, expected, kind)
            # The owner-only trust admits exactly the owner's paths: no DEV_CALLER subject for anyone.
            owner_only = c.trust_policy('123456789012', kind)
            admitted = {(who, name) for who, actor_id in actors.items() for name, sub in subjects.items()
                        if sts_allows(owner_only, {'aud': 'sts.amazonaws.com', 'sub': sub, 'actor_id': actor_id})}
            self.assertEqual(admitted, {item for item in expected if not item[1].startswith('dev-')}, kind)
            # aud, sub and actor_id are each required.
            for claims in ({'aud': 'other', 'sub': subjects['dev-' + kind], 'actor_id': delegate},
                           {'aud': 'sts.amazonaws.com', 'sub': subjects['dev-' + kind]},
                           {'aud': 'sts.amazonaws.com', 'actor_id': owner}):
                with self.subTest(kind=kind, claims=claims):
                    self.assertFalse(sts_allows(policy, claims))

    def test_trust_policies_fit_the_iam_default_quota_and_reject_an_oversized_one(self):
        self.assertEqual(c.TRUST_POLICY_LIMIT, 2048)
        for kind in ('plan', 'apply'):
            for mode in ('owner-only', 'delegated'):
                printed = subprocess.run([sys.executable, 'foundation_contract.py', 'trust-policy', '123456789012', kind, mode],
                                         cwd=ROOT / 'infra/mypage-platform/scripts', env=os.environ | {'MYPAGE_TARGET': 'development'},
                                         capture_output=True, text=True, check=True).stdout
                # IAM counts the policy without whitespace; the printed policy is the one applied.
                self.assertEqual(len(re.sub(r'\s', '', printed)), c.trust_policy_length(json.loads(printed)))
                self.assertLessEqual(c.trust_policy_length(json.loads(printed)), c.TRUST_POLICY_LIMIT, (kind, mode))
        # A larger DEV_ACTORS list that would exceed the quota is refused instead of printed.
        many = c.DEV_ACTORS | {str(100000000 + n): 'synthetic-' + str(n) for n in range(40)}
        with patch.object(c, 'DEV_ACTORS', many), self.assertRaisesRegex(c.ContractError, 'trust-policy-length'):
            c.trust_policy('123456789012', 'plan', dev_caller=True)

    def test_dev_caller_reaches_only_its_own_terraform_plan_and_apply_subjects(self):
        self.assertEqual(c.DEV_ACTORS, {'54093651': 'kani3camp', '370935761': 'chee-su'})
        self.assertEqual(c.delegated_actors(), {'370935761': 'chee-su'})
        self.assertEqual(c.DEV_CALLER, c.WORKFLOWS + 'terraform-dev.yml@refs/heads/dev')
        clause = c.dev_caller_clause()
        prefix, listed = clause.split(' && assertion.sub in ')
        # Only terraform-dev.yml on refs/heads/dev for the Plan and Apply Environments: no image build,
        # no PR and never the owner's terraform.yml subject.
        self.assertEqual(json.loads(listed), [c.subject('plan', workflow=c.DEV_CALLER), c.subject('apply', workflow=c.DEV_CALLER)])
        for subject in json.loads(listed):
            self.assertIn('ref:refs/heads/dev:workflow_ref:' + c.WORKFLOWS + 'terraform-dev.yml@refs/heads/dev', subject)
            self.assertIn('event_name:workflow_dispatch', subject)
            self.assertNotIn('/terraform.yml@', subject)
        for item in c.IMAGE_COMPONENTS.values():
            self.assertNotIn(item['caller'], clause)
        for part in ('((assertion.actor_id == "370935761" && assertion.actor == "chee-su") || '
                     '(assertion.actor_id == "54093651" && assertion.actor == "kani3camp"))',
                     'assertion.run_attempt == "1"', 'assertion.workflow_sha == assertion.job_workflow_sha',
                     'assertion.repository == ' + json.dumps(c.REPOSITORY)):
            self.assertIn(part, prefix)
        self.assertNotIn('pull_request', clause)
        # The delegate appears only in the DEV-only caller clause and statement.
        self.assertEqual(c.provider_condition(dev_caller=True).count('370935761'), 1)
        for kind in ('plan', 'apply'):
            statements = c.trust_policy('123456789012', kind, dev_caller=True)['Statement']
            dev = statements[-1]['Condition']['StringEquals']
            self.assertEqual(dev, {'token.actions.githubusercontent.com:aud': 'sts.amazonaws.com',
                                   'token.actions.githubusercontent.com:sub': c.subject(kind, workflow=c.DEV_CALLER),
                                   'token.actions.githubusercontent.com:actor_id': ['370935761', '54093651']})
            self.assertNotIn('StringLike', statements[-1]['Condition'])
            self.assertEqual(json.dumps(statements).count('370935761'), 1)
        for args in (('plan', 'pull_request', c.DEV_CALLER), ('plan', 'workflow_dispatch', c.WORKFLOWS + 'terraform-dev.yml@refs/heads/main')):
            with self.subTest(args=args), self.assertRaises(ValueError):
                c.subject(*args)

    def test_dev_caller_admits_dev_actors_but_terraform_yml_and_image_builds_stay_owner_only(self):
        owner = {'GITHUB_ACTOR': 'kani3camp', 'GITHUB_ACTOR_ID': '54093651', 'GITHUB_TRIGGERING_ACTOR': 'kani3camp'}
        for actor in ({}, owner):
            c.context(self.dev_env(**actor), 'plan')
            c.context(self.dev_env(MYPAGE_MODE='desired-apply', **actor), 'apply')
            for key, bad in (('GITHUB_TRIGGERING_ACTOR', 'someone-else'), ('GITHUB_ACTOR_ID', '999999999'),
                             ('GITHUB_RUN_ATTEMPT', '2'), ('GITHUB_REF', 'refs/heads/feature/x'),
                             ('GITHUB_WORKFLOW_REF', c.WORKFLOWS + 'terraform-dev.yml@refs/heads/feature/x'),
                             ('GITHUB_EVENT_NAME', 'pull_request'), ('MYPAGE_EXPECTED_SHA', 'b' * 40)):
                with self.subTest(actor=actor, key=key), self.assertRaises(ValueError):
                    c.context(self.dev_env(**(actor | {key: bad})), 'plan')
        # A delegate's ID never pairs with the owner's login, or the reverse.
        for mixed in ({'GITHUB_ACTOR': 'kani3camp', 'GITHUB_TRIGGERING_ACTOR': 'kani3camp'}, {'GITHUB_ACTOR_ID': '54093651'}):
            with self.subTest(mixed=mixed), self.assertRaises(ValueError):
                c.context(self.dev_env(**mixed), 'plan')
        # The delegate never runs MyPage through the owner's terraform.yml.
        for mode, kind in (('desired-plan', 'plan'), ('desired-apply', 'apply')):
            with self.subTest(mode=mode), self.assertRaises(ValueError):
                c.context(self.dev_env(GITHUB_WORKFLOW_REF=c.CALLER, MYPAGE_MODE=mode), kind)
        # Image builds stay owner-only and come only from their own Deploy workflow, never from terraform-dev.yml.
        for component, item in c.IMAGE_COMPONENTS.items():
            image = self.dev_env(MYPAGE_MODE='image-build', GITHUB_WORKFLOW_REF=item['caller'], MYPAGE_IMAGE_COMPONENT=component)
            with self.subTest(component=component), self.assertRaises(ValueError):
                c.context(image, 'apply', image=True)
            c.context(image | owner, 'apply', image=True)
            for actor in ({}, owner):
                with self.subTest(component=component, actor=actor), self.assertRaises(ValueError):
                    c.context(image | actor | {'GITHUB_WORKFLOW_REF': c.DEV_CALLER}, 'apply', image=True)

    def test_unregistered_actor_with_missing_login_is_never_admitted(self):
        # dict.get(unknown) is None and an absent login is None: never treat them as a match.
        for caller in (c.DEV_CALLER, c.CALLER):
            for actor_id in ('999999999', '370935761', '54093651', None):
                env = self.dev_env(GITHUB_WORKFLOW_REF=caller, GITHUB_ACTOR_ID=actor_id)
                env = {k: v for k, v in env.items() if k not in ('GITHUB_ACTOR', 'GITHUB_TRIGGERING_ACTOR') and v is not None}
                with self.subTest(caller=caller, actor_id=actor_id), self.assertRaises(ValueError):
                    c.context(env, 'plan')
        for component, item in c.IMAGE_COMPONENTS.items():
            image = self.dev_env(MYPAGE_MODE='image-build', GITHUB_WORKFLOW_REF=item['caller'],
                                 MYPAGE_IMAGE_COMPONENT=component, GITHUB_ACTOR_ID='999999999')
            del image['GITHUB_ACTOR'], image['GITHUB_TRIGGERING_ACTOR']
            with self.subTest(component=component), self.assertRaises(ValueError):
                c.context(image, 'apply', image=True)
        self.assertFalse(c.admitted(c.DEV_ACTORS, {'GITHUB_ACTOR_ID': '999999999'}))
        self.assertFalse(c.admitted({c.OWNER_ID: c.OWNER_LOGIN}, {}))

    def test_production_has_no_dev_caller_and_admits_only_the_owner(self):
        script = ("import hashlib, json, foundation_contract as c\n"
                  "env = {'GITHUB_REPOSITORY': c.REPOSITORY, 'GITHUB_REPOSITORY_ID': '340900071', "
                  "'GITHUB_REPOSITORY_OWNER_ID': '54093651', 'GITHUB_EVENT_NAME': 'workflow_dispatch', "
                  "'GITHUB_RUN_ATTEMPT': '1', 'GITHUB_REF': c.REF, "
                  "'TF_WORKSPACE': 'default', 'GITHUB_SHA': 'a' * 40, 'MYPAGE_EXPECTED_SHA': 'a' * 40, "
                  "'MYPAGE_MODE': 'desired-plan'}\n"
                  "actors = {'owner': ('54093651', 'kani3camp'), 'delegate': ('370935761', 'chee-su')}\n"
                  "callers = {'terraform': c.CALLER, 'dev': c.WORKFLOWS + 'terraform-dev.yml@' + c.REF}\n"
                  "admitted = {}\n"
                  "for who, (actor_id, login) in actors.items():\n"
                  "    for name, caller in callers.items():\n"
                  "        value = env | {'GITHUB_ACTOR': login, 'GITHUB_ACTOR_ID': actor_id, 'GITHUB_TRIGGERING_ACTOR': login, 'GITHUB_WORKFLOW_REF': caller}\n"
                  "        try:\n            c.context(value, 'plan'); admitted[who + ':' + name] = True\n"
                  "        except ValueError:\n            admitted[who + ':' + name] = False\n"
                  "condition = c.provider_condition()\n"
                  "print(json.dumps({'dev_caller': c.DEV_CALLER, 'admitted': admitted, 'condition': condition, "
                  "'digest': hashlib.sha256(condition.encode()).hexdigest(), "
                  "'trust': [c.trust_policy('123456789012', k) for k in ('plan', 'apply')]}))")
        result = subprocess.run([sys.executable, '-c', script], cwd=ROOT / 'infra/mypage-platform/scripts',
                                env=os.environ | {'MYPAGE_TARGET': 'production'},
                                capture_output=True, text=True, check=True)
        value = json.loads(result.stdout)
        self.assertIsNone(value['dev_caller'])
        self.assertEqual(value['admitted'], {'owner:terraform': True, 'owner:dev': False,
                                             'delegate:terraform': False, 'delegate:dev': False})
        # Production condition is the one reviewed before #1873.
        self.assertEqual(value['digest'], 'd00932630cbf101d0d3c496995c32fa994611c02fe625e7c99b92043ee3ea8ff')
        for text in (value['condition'], json.dumps(value['trust'])):
            for absent in ('370935761', 'chee-su', 'terraform-dev.yml'):
                self.assertNotIn(absent, text)
        # Production trust is the one reviewed before #1873, byte for byte.
        self.assertEqual([hashlib.sha256(json.dumps(policy, sort_keys=True).encode()).hexdigest() for policy in value['trust']],
                         ['50e9d674dd16eb6a558f990c9edfb93790b5ce9525e67aa61e3eeb3018076d6a',
                          '64ff2811f8b334e60906518df7fb652d20b29d564c8e8aa67f241eb9a76f1bc7'])
        for policy in value['trust']:
            self.assertLessEqual(c.trust_policy_length(policy), c.TRUST_POLICY_LIMIT)
            self.assertEqual(len(policy['Statement']), 1)
            self.assertEqual(policy['Statement'][0]['Condition']['StringEquals']['token.actions.githubusercontent.com:actor_id'], '54093651')

    def test_keep_never_adds_a_delegation_and_keeps_an_enabled_one_or_stops(self):
        # The owner's recovery uses keep: it neither adds the DEV-only caller nor drops an enabled one. Only an
        # explicit owner-only / delegated changes it (workflow design 4.5 / 4.6); initial is foundation_trust.py.
        gcp = c.provider_conditions()
        aws = {kind: c.trust_policies('123456789012', kind) for kind in ('plan', 'apply')}
        self.assertEqual(gcp, {'owner-only': c.provider_condition(), 'delegated': c.provider_condition(dev_caller=True)})
        for candidates in (gcp, *aws.values()):
            owner, delegated = candidates['owner-only'], candidates['delegated']
            with self.subTest(candidates=type(owner).__name__):
                # owner-only and delegated: keep returns the same mode.
                self.assertEqual(c.desired_delegation(candidates, deepcopy(owner)), owner)
                self.assertEqual(c.desired_delegation(candidates, deepcopy(delegated)), delegated)
                self.assertEqual(c.delegation_mode(candidates, deepcopy(delegated)), 'delegated')
                self.assertIsNone(c.delegation_mode(candidates, None))
                # The explicit modes ignore the current value.
                for actual in (None, owner, delegated):
                    self.assertEqual(c.desired_delegation(candidates, actual, 'owner-only'), owner)
                    self.assertEqual(c.desired_delegation(candidates, actual, 'delegated'), delegated)
                for mode in ('', 'enable', None, 'Delegated'):
                    with self.subTest(mode=mode), self.assertRaisesRegex(c.ContractError, 'delegation-mode'):
                        c.desired_delegation(candidates, owner, mode)
        # keep never reads a missing, empty, blank or wrongly typed value as "not yet created": a failed read
        # looks the same, and the owner-only value would drop an enabled delegation.
        for candidates, absent in ((gcp, (None, '', ' ', '\n\t', {}, ['x'])),
                                   *((aws[kind], (None, {}, '', '{}', [], gcp['owner-only'])) for kind in aws)):
            for actual in absent:
                with self.subTest(actual=repr(actual)[:30]), self.assertRaisesRegex(c.ContractError, 'delegation-current-empty'):
                    c.desired_delegation(candidates, actual)
        # An older owner condition without any trace of the delegation is replaced by the owner-only one.
        legacy = c.provider_condition().replace('assertion.run_attempt == "1"', 'assertion.run_attempt == "2"')
        self.assertEqual(c.desired_delegation(gcp, legacy), gcp['owner-only'])
        legacy_trust = deepcopy(aws['apply']['owner-only'])
        legacy_trust['Statement'][0]['Condition']['StringEquals']['token.actions.githubusercontent.com:sub'] += '-old'
        self.assertEqual(c.desired_delegation(aws['apply'], legacy_trust), aws['apply']['owner-only'])
        # An unknown value carrying the DEV-only caller or a delegate stops: keep cannot tell whether the
        # delegation is enabled, so it never silently drops nor keeps it.
        unknown = [gcp['delegated'] + ' ', gcp['owner-only'] + ' || (assertion.actor_id == "370935761")',
                   gcp['owner-only'].replace('kani3camp', 'chee-su'), 'terraform-dev.yml']
        for actual in unknown:
            with self.subTest(actual=actual[-40:]), self.assertRaisesRegex(c.ContractError, 'delegation-unknown'):
                c.desired_delegation(gcp, actual)
        # The merged owner-only Plan statement without the DEV-only caller is an owner trust with no trace of
        # the delegation, so keep returns the owner-only trust reviewed before #1873.
        merged = deepcopy(aws['plan']['delegated'])
        del merged['Statement'][-1]
        self.assertEqual(c.desired_delegation(aws['plan'], merged), aws['plan']['owner-only'])
        # The DEV-only caller statement next to the unmerged owner Plan statements, or with a changed actor
        # list, is not one of the planned trusts.
        extra = deepcopy(aws['plan']['owner-only'])
        extra['Statement'].append(deepcopy(aws['plan']['delegated']['Statement'][-1]))
        narrowed = deepcopy(aws['apply']['delegated'])
        narrowed['Statement'][-1]['Condition']['StringEquals']['token.actions.githubusercontent.com:actor_id'] = ['370935761']
        for kind, actual in (('plan', extra), ('apply', narrowed)):
            with self.subTest(kind=kind), self.assertRaisesRegex(c.ContractError, 'delegation-unknown'):
                c.desired_delegation(aws[kind], actual)

    def test_contract_cli_prints_only_explicit_modes_and_never_reads_a_current_value(self):
        # foundation_contract.py stays print-only: keep / initial need a read of the current resource, which is
        # foundation_trust.py. Piping a current value into it must not produce a candidate.
        def run(args, stdin='', target='development'):
            return subprocess.run([sys.executable, 'foundation_contract.py', *args], input=stdin,
                                  cwd=ROOT / 'infra/mypage-platform/scripts', env=os.environ | {'MYPAGE_TARGET': target},
                                  capture_output=True, text=True)
        owner, delegated = c.provider_condition(), c.provider_condition(dev_caller=True)
        commands = {'provider-condition': (['provider-condition'], lambda out: out.strip(), lambda v: v,
                                           {'owner-only': owner, 'delegated': delegated})}
        for kind in ('plan', 'apply'):
            commands['trust-policy ' + kind] = (['trust-policy', '123456789012', kind], json.loads, json.dumps,
                                                c.trust_policies('123456789012', kind))
        for name, (args, parse, show, candidates) in commands.items():
            with self.subTest(command=name):
                # DEV without a mode cannot tell whether the delegation is enabled: it prints nothing and stops.
                result = run(args)
                self.assertNotEqual(result.returncode, 0)
                self.assertEqual(result.stdout, '')
                self.assertIn('delegation-mode-required', result.stderr)
                # Explicit modes do not read stdin.
                for mode, value in candidates.items():
                    self.assertEqual(parse(run([*args, mode], stdin='not read').stdout), value)
                # keep / initial print nothing whatever stdin holds (empty, the delegated value, or nothing at all).
                for mode in ('keep', 'initial'):
                    for current in ('', show(candidates['delegated']), show(candidates['owner-only'])):
                        result = run([*args, mode], stdin=current)
                        self.assertNotEqual(result.returncode, 0)
                        self.assertEqual(result.stdout, '')
                        self.assertIn('delegation-readback-required', result.stderr)
                for bad in ([*args, 'enable'], [*args, 'owner-only', 'extra']):
                    result = run(bad)
                    self.assertNotEqual(result.returncode, 0)
                    self.assertEqual(result.stdout, '')
        # Production has no delegation: the mode may be omitted, and delegated is refused.
        script = ("import json, foundation_contract as c; "
                  "print(json.dumps({'condition': c.provider_condition(), 'plan': c.trust_policy('123456789012', 'plan')}))")
        production = json.loads(subprocess.run([sys.executable, '-c', script], cwd=ROOT / 'infra/mypage-platform/scripts',
                                               env=os.environ | {'MYPAGE_TARGET': 'production'},
                                               capture_output=True, text=True, check=True).stdout)
        for mode in ([], ['owner-only']):
            self.assertEqual(run(['provider-condition', *mode], target='production').stdout.strip(), production['condition'])
            self.assertEqual(json.loads(run(['trust-policy', '123456789012', 'plan', *mode], target='production').stdout),
                             production['plan'])
        for args in (['provider-condition', 'delegated'], ['trust-policy', '123456789012', 'plan', 'delegated']):
            result = run(args, target='production')
            self.assertNotEqual(result.returncode, 0)
            self.assertIn('delegation-mode', result.stderr)
        script = "import foundation_contract as c; c.provider_condition(dev_caller=True)"
        result = subprocess.run([sys.executable, '-c', script], cwd=ROOT / 'infra/mypage-platform/scripts',
                                env=os.environ | {'MYPAGE_TARGET': 'production'}, capture_output=True, text=True)
        self.assertIn('dev-caller-target', result.stderr)

    def test_exact_actor_ref_and_sha_before_credentials(self):
        env = {'GITHUB_REPOSITORY': c.REPOSITORY, 'GITHUB_REPOSITORY_ID': '340900071',
               'GITHUB_REPOSITORY_OWNER_ID': '54093651', 'GITHUB_EVENT_NAME': 'workflow_dispatch',
               'GITHUB_ACTOR': 'kani3camp', 'GITHUB_ACTOR_ID': '54093651', 'GITHUB_TRIGGERING_ACTOR': 'kani3camp',
               'GITHUB_RUN_ATTEMPT': '1', 'GITHUB_REF': c.REF, 'GITHUB_WORKFLOW_REF': c.CALLER,
               'TF_WORKSPACE': 'default', 'GITHUB_SHA': 'a' * 40, 'MYPAGE_EXPECTED_SHA': 'a' * 40,
               'MYPAGE_MODE': 'desired-plan'}
        c.context(env, 'plan')
        for key, bad in (('GITHUB_EVENT_NAME', 'pull_request'), ('GITHUB_REF', 'refs/heads/main'),
                         ('GITHUB_ACTOR_ID', '1234'), ('GITHUB_RUN_ATTEMPT', '2'), ('MYPAGE_EXPECTED_SHA', 'b' * 40),
                         ('MYPAGE_MODE', 'runtime-public-plan')):
            with self.subTest(key=key), self.assertRaises(ValueError):
                c.context(env | {key: bad}, 'plan')
        with self.assertRaises(ValueError):
            c.context(env, 'apply')

    def test_backend_actions_cannot_cross_state_or_delete_state(self):
        for kind in ('plan', 'apply'):
            policy = c.backend_policy('synthetic-state-bucket', kind)
            state, lock, listing = policy['Statement']
            self.assertEqual(state['Resource'], 'arn:aws:s3:::synthetic-state-bucket/' + c.STATE_KEY)
            self.assertNotIn('s3:DeleteObject', state['Action'])
            self.assertEqual('s3:PutObject' in state['Action'], kind == 'apply')
            self.assertEqual(lock['Resource'], state['Resource'] + '.tflock')
            self.assertFalse(any('*' in value for value in listing['Condition']['StringEquals']['s3:prefix']))
            for dev_caller in (False, True):
                condition = c.trust_policy('123456789012', kind, dev_caller=dev_caller)['Statement'][0]['Condition']
                conditions = condition['StringEquals']
                self.assertEqual(conditions['token.actions.githubusercontent.com:actor_id'], '54093651')
                # The delegated DEV Plan lists the owner's exact manual subject first, before the PR pattern
                # (test_pr_plan.py).
                exact = (condition['StringLike']['token.actions.githubusercontent.com:sub'][0] if kind == 'plan' and dev_caller
                         else conditions['token.actions.githubusercontent.com:sub'])
                self.assertEqual(exact, c.subject(kind))
                self.assertIn(c.REF, exact)
                self.assertNotIn('*', json.dumps(conditions))

    def test_state_absence_requires_a_successful_exact_prefix_listing(self):
        env = {'MYPAGE_STATE_BUCKET': 'synthetic-state-bucket', 'MYPAGE_STATE_ACCOUNT': '123456789012'}
        listing = {'IsTruncated': False, 'Prefix': c.STATE_KEY, 'Contents': []}
        with patch.object(ops, 'run', return_value=json.dumps(listing)) as command:
            self.assertEqual(ops.state_version(env), 'absent')
            self.assertEqual(command.call_count, 1)
            self.assertIn('list-objects-v2', command.call_args.args[0])
        with patch.object(ops, 'run', side_effect=ValueError('AccessDenied')):
            with self.assertRaises(ValueError):
                ops.state_version(env)



class RuntimeDriftDiagnosticTest(unittest.TestCase):
    def test_drift_detail_shows_only_fixed_addresses_and_action_names(self):
        secret = 'synthetic-private-value'
        service = 'module.platform.google_cloud_run_v2_service.api[0]'
        plan = {
            'resource_drift': [
                {'address': service, 'change': {'actions': ['update'], 'before': {'image': secret}, 'after': {'image': secret}}},
                {'address': 'module.other["' + secret + '"].x.y', 'change': {'actions': ['update']}},
            ],
            'resource_changes': [
                {'address': service, 'change': {'actions': ['update'], 'before': {'env': secret + '-old'}, 'after': {'env': secret}}},
                {'address': 'module.platform.google_cloud_run_v2_job.maintenance_operator[0]',
                 'change': {'actions': ['create'], 'after': {'image': secret}}},
                {'address': 'module.platform.google_service_account.runtime', 'change': {'actions': ['no-op']}},
            ],
        }
        output = io.StringIO()
        with redirect_stdout(output):
            ops.describe_runtime_drift(plan)
        text = output.getvalue()
        self.assertNotIn(secret, text)
        lines = dict(line.split(': ', 1) for line in text.strip().splitlines())
        detail = json.loads(lines['Terraform drift detail'].removesuffix('.'))
        self.assertEqual(detail, [
            {'address': service, 'actions': ['update'], 'plannedActions': ['update']},
            {'address': '<withheld>', 'actions': ['update'], 'plannedActions': ['<withheld>']},
        ])
        writes = json.loads(lines['Terraform planned writes'].removesuffix('.'))
        self.assertEqual([entry['address'] for entry in writes],
                         ['module.platform.google_cloud_run_v2_job.maintenance_operator[0]', service])
        self.assertEqual(json.loads(lines['Terraform drift summary'].removesuffix('.')),
                         {'observedResources': 2, 'plannedWrites': 2})
        updates = json.loads(lines['Terraform planned update attributes'].removesuffix('.'))
        self.assertEqual(updates, [{'address': service, 'actions': ['update'], 'attributes': ['env'], 'enumValues': {}}])

    def test_enum_values_are_shown_only_for_fixed_provider_values(self):
        self.assertEqual(ops.public_enum_values({'before': {'deletion_policy': 'DELETE'}, 'after': {'deletion_policy': 'PREVENT'}}),
                         {'deletion_policy': {'before': 'DELETE', 'after': 'PREVENT'}})
        self.assertEqual(ops.public_enum_values({'before': {}, 'after': {'deletion_policy': 'PREVENT'}}),
                         {'deletion_policy': {'before': None, 'after': 'PREVENT'}})
        self.assertEqual(ops.public_enum_values({'before': {'deletion_policy': 'synthetic-secret'}, 'after': {'deletion_policy': 'PREVENT'}}),
                         {'deletion_policy': {'before': '<withheld>', 'after': 'PREVENT'}})
        self.assertEqual(ops.public_enum_values({'before': {'env': 'a'}, 'after': {'env': 'b'}}), {})

    def test_update_attributes_are_schema_names_only(self):
        change = {'before': {'deletion_policy': None, 'launch_stage': 'GA', 'template': [{'env': 'old-secret'}],
                             'labels': {'private-key': 'x'}},
                  'after': {'deletion_policy': 'PREVENT', 'launch_stage': 'GA', 'template': [{'env': 'new-secret'}],
                            'labels': {'private-key': 'x'}, 'Weird Key': 1},
                  'after_unknown': {'uri': True, 'etag': False}}
        names = ops.changed_attributes(change)
        self.assertEqual(names, ['<withheld>', 'deletion_policy', 'template', 'uri'])
        self.assertNotIn('secret', json.dumps(names))
        self.assertEqual(ops.changed_attributes({'before': None, 'after': {}}), ['<withheld>'])

    def test_known_nested_structures_in_after_unknown_are_not_changes(self):
        same = {'template': [{'containers': [{'image': 'x'}]}], 'launch_stage': 'GA'}
        change = {'before': same | {'launch_stage': 'BETA'}, 'after': same,
                  'after_unknown': {'template': [{}], 'scaling': {'containers': [{}]}, 'labels': [False],
                                    'traffic': [{'percent': False, 'revision': True}]}}
        self.assertEqual(ops.changed_attributes(change), ['launch_stage', 'traffic'])


if __name__ == "__main__":
    unittest.main()
