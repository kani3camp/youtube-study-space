"""MyPage基盤のPlan要約(GitHub Actionsのジョブサマリー)が、値や名前を出さずに作られるかをテストする。

目的: 検証を通ったPlanだけが要約され、フィールド名・値・不明な項目が公開サマリーに漏れる事故を検出する。
使われる場面: infra/mypage-platform/scripts/check-local.sh の `unittest discover`。CI GCP Terraform の terraform-tests(validate.sh 経由)で実行される。
失敗したとき: CI GCP Terraform が失敗し、PRをマージできない。
なくした場合: Plan要約の情報漏れ防止が壊れても気づけなくなる。
"""
from contextlib import redirect_stdout
import io
import json
from pathlib import Path
import tempfile
import unittest
from unittest.mock import patch

from test_foundation import c, ops, plan_fixture, refreshed_metadata_fixture, ROOT
from test_runtime import fixture as runtime_fixture, rotation_plan


class PlanSummaryTest(unittest.TestCase):
    def test_unknown_addresses_or_actions_never_create_a_partial_summary(self):
        for field, value in (('address', 'PRIVATE|<script>bad</script>'),
                             ('actions', ['PRIVATE|<script>bad</script>'])):
            plan = plan_fixture()
            item = plan['resource_changes'][-1]
            if field == 'address':
                item[field] = value
            else:
                item['change'][field] = value
            with self.subTest(field=field), tempfile.TemporaryDirectory() as directory:
                summary = Path(directory) / 'summary'
                with self.assertRaises(c.ContractError):
                    ops.publish_plan_summary({'GITHUB_STEP_SUMMARY': str(summary)}, plan)
                self.assertFalse(summary.exists())

    def test_counts_and_grouping_never_publish_plan_fields_names_or_values(self):
        for runtime, plan in ((False, plan_fixture()),
                              (False, refreshed_metadata_fixture()),
                              (True, runtime_fixture(public=True))):
            marker = 'PRIVATE|<script>untrusted</script>\n# markdown'
            plan['outputs'] = {'secret': {'value': marker}}
            plan['terraform_version'] = marker
            # The metadata Jobs accept no setting outside their declared shape, so the
            # marker rides in a provider-computed output there.
            def field(item):
                return 'etag' if item['address'] in ops.runtime_contract.METADATA_JOB.values() else 'private_metadata'
            for item in plan['resource_changes']:
                item['type'] = marker  # Even the native type field is not trusted for publication.
                item['change']['after'][field(item)] = marker
            for item in plan.get('resource_drift', []):
                item['change']['before'][field(item)] = marker
                item['change']['after'][field(item)] = marker
            ops.runtime_contract.validate_plan(plan)
            with self.subTest(runtime=runtime), tempfile.TemporaryDirectory() as directory:
                summary = Path(directory) / 'summary'
                ops.publish_plan_summary({'GITHUB_STEP_SUMMARY': str(summary)}, plan)
                text = summary.read_text()
                creates = sum(item['change']['actions'] == ['create'] for item in plan['resource_changes'])
                self.assertIn(f'| create | {creates} |', text)
                self.assertIn(f'| drift | {len(plan.get("resource_drift", []))} |', text)
                self.assertIn('| Resource type | Actions | Count |', text)
                self.assertIn('| `google_secret_manager_secret` |', text)
                self.assertIn('Runtime: declared' if runtime else 'Runtime: **not declared**', text)
                self.assertIn('Public invoker: adopted' if runtime else 'Public invoker: not declared', text)
                if runtime:
                    self.assertIn('| import | 1 |', text)
                    self.assertIn('| `google_cloud_run_v2_service` |', text)
                for private in (marker, c.PROJECT, c.EMAIL, *c.SECRET_IDS.values()):
                    self.assertNotIn(private, text)
                for item in plan['resource_changes']:
                    self.assertNotIn(item['address'], text)

    def test_secret_version_change_publishes_only_env_names_and_version_numbers(self):
        plan, _ = rotation_plan(old=("1", "2", "3"), new=("7", "8", "3"))
        ops.runtime_contract.validate_plan(plan)
        with tempfile.TemporaryDirectory() as directory:
            summary = Path(directory) / 'summary'
            ops.publish_plan_summary({'GITHUB_STEP_SUMMARY': str(summary)}, plan)
            text = summary.read_text()
        self.assertIn('| update | 1 |', text)
        self.assertIn('| `google_cloud_run_v2_service` | update | 1 |', text)
        self.assertIn('### Pinned Secret version changes', text)
        self.assertIn('| `MYPAGE_OAUTH_CLIENT_ID` | 1 | 7 |', text)
        self.assertIn('| `MYPAGE_OAUTH_CLIENT_SECRET` | 2 | 8 |', text)
        self.assertNotIn('MYPAGE_YOUTUBE_API_KEY', text)
        for private in (c.PROJECT, c.EMAIL, *c.SECRET_IDS.values()):
            self.assertNotIn(private, text)
        # 版を差し替えないPlanには、この節を出さない。
        with tempfile.TemporaryDirectory() as directory:
            summary = Path(directory) / 'summary'
            ops.publish_plan_summary({'GITHUB_STEP_SUMMARY': str(summary)}, runtime_fixture(public=True))
            self.assertNotIn('Pinned Secret version changes', summary.read_text())

    def test_prepare_publishes_after_all_checks_and_only_for_the_plan_role(self):
        for role, rejected, pr in (('plan', None, False), ('apply', None, False), ('plan', None, True),
                                   ('plan', 'contract', False), ('plan', 'ownership', False), ('plan', 'state', False),
                                   ('plan', 'contract', True), ('plan', 'ownership', True), ('plan', 'state', True)):
            with self.subTest(role=role, rejected=rejected, pr=pr), tempfile.TemporaryDirectory() as directory:
                root = Path(directory)
                summary = root / 'summary'
                env = {'MYPAGE_ROLE': role, 'MYPAGE_MODE': 'desired-plan' if role == 'plan' else 'desired-apply',
                       'MYPAGE_STATE_ACCOUNT': '123456789012', 'MYPAGE_BACKEND_ROLE_ID': 'FIXTURE_ROLE',
                       'GITHUB_EVENT_NAME': 'pull_request' if pr else 'workflow_dispatch',
                       'GITHUB_SHA': 'a' * 40,
                       'GITHUB_OUTPUT': str(root / 'output'), 'GITHUB_STEP_SUMMARY': str(summary)}
                plan = plan_fixture()
                if rejected == 'contract':
                    plan['resource_changes'][0]['change']['actions'] = ['delete']
                (root / 'foundation.tfplan').write_bytes(b'private saved plan')
                def run(args, **kwargs):
                    if args[:3] == ['aws', 'sts', 'get-caller-identity']:
                        return json.dumps({'Account': '123456789012', 'UserId': 'FIXTURE_ROLE:session',
                            'Arn': 'arn:aws:sts::123456789012:assumed-role/youtube-study-space-' + c.GITHUB_ENVIRONMENT + '-' + role + '/session'})
                    if args[:2] == ['terraform', 'version']:
                        return json.dumps({'terraform_version': (ROOT / 'infra/mypage-platform/.terraform-version').read_text().strip()})
                    return json.dumps(plan) if args[:2] == ['terraform', 'show'] else ''
                ownership_error = c.ContractError('ownership') if rejected == 'ownership' else None
                staged = {'runtime_settings': None} | ({} if pr else {'plan_hmac_key': 'k' * 32})
                with patch.object(c, 'context'), patch.object(ops, 'service_exists', return_value=False), \
                     patch.object(ops, 'staged_inputs', return_value=staged), \
                     patch.object(ops, 'directory', return_value=root), patch.object(ops, 'run', side_effect=run), \
                     patch.object(ops, 'state_version', side_effect=['v1', 'v2' if rejected == 'state' else 'v1']), \
                     patch.object(ops, 'reject_unowned_resources', side_effect=ownership_error), \
                     redirect_stdout(io.StringIO()):
                    if rejected:
                        with self.assertRaises(c.ContractError):
                            ops.prepare(env)
                    else:
                        ops.prepare(env)
                self.assertEqual(summary.exists(), role == 'plan' and rejected is None)
                if summary.exists():
                    self.assertNotIn('commitment', summary.read_text())
                    if pr:
                        self.assertIn('Nothing from this run can be applied', summary.read_text())
                        self.assertNotIn('| Resource type |', summary.read_text())
                        self.assertFalse((root / 'output').exists())
                        self.assertFalse((root / 'prepared.json').exists())
                    else:
                        self.assertIn('| Resource type |', summary.read_text())
                        self.assertIn('commitment=', (root / 'output').read_text())


if __name__ == '__main__':
    unittest.main()
