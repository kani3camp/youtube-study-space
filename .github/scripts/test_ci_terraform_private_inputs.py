"""Terraform の非公開入力の取得（.github/scripts/terraform_private_inputs.py）と、それを使う認証付き workflow の順序をテストする。

目的: Plan 照合鍵・managed inputs・MyPage の実行設定が、認証前の検査より先や、Terraform 用の AWS / GCP 認証の後に
読まれる、取得の失敗が旧経路や「未設定」に化ける、値やトークンがログ・ファイルに残る、image build の identity が
読める、といった退行を防ぐ。オーナーの読取主体の用意（infra/gcp/scripts/bootstrap_private_inputs.py）の判定も見る。
使われる場面: CI Repository の contracts 検査（.github/ci-validation/validate.sh の `unittest discover -p 'test_ci_*.py'`）。
失敗したとき: CI Repository が失敗し、PR をマージできない。
なくした場合: 非公開入力の取得順・fallback 禁止・Secret 単位の付与の契約が自動では検査されなくなる。
"""
import base64
from contextlib import redirect_stderr, redirect_stdout
import io
import json
import os
from pathlib import Path
import subprocess
import sys
import tempfile
import unittest
from unittest.mock import patch

from test_ci_workflows import ROOT, load

import terraform_private_inputs as inputs

sys.path.insert(0, str(ROOT / 'infra/gcp/scripts'))
import bootstrap_normal_ops as core_dev  # noqa: E402
import bootstrap_private_inputs as bootstrap  # noqa: E402

PAYLOADS = {'terraform-core-normal-inputs': '{"private":"core-wire-marker"}',
            'terraform-core-plan-integrity-key': 'private-core-key-marker',
            'terraform-mypage-plan-hmac-key': 'private-hmac-marker-' + 'k' * 32,
            'terraform-mypage-runtime-settings': '{"private":"runtime-marker"}'}
FEDERATED = 'private-federated-access-token-marker'
REQUEST_TOKEN = 'private-actions-request-token-marker'


def jwt(claims):
    body = base64.urlsafe_b64encode(json.dumps(claims).encode()).decode().rstrip('=')
    return 'header.' + body + '.signature-marker'


class Response:
    def __init__(self, value):
        self.raw = json.dumps(value).encode()

    def read(self, _limit=None):
        return self.raw

    def __enter__(self):
        return self

    def __exit__(self, *_):
        return False


def run_bootstrap(cloud, target, *, apply=False, mode='keep', reviews=(), runner=None):
    out, err = io.StringIO(), io.StringIO()
    with redirect_stdout(out), redirect_stderr(err):
        try:
            code = bootstrap.bootstrap(target, apply=apply, mode=mode, cloud=bootstrap.Cloud(runner or cloud),
                                       reviews=reviews)
        except ValueError as error:
            print('PRIVATE_INPUTS_BOOTSTRAP: STOP; reason=' + str(error), file=sys.stderr)
            code = 1
    return code, out.getvalue(), err.getvalue()


EVERY_RISKY = sorted(set().union(*bootstrap.RISKY.values()))
# Cloud Run の service agent が公式に持つ、審査対象の権限（https://cloud.google.com/iam/docs/roles-permissions/run）。
RUN_AGENT_RISKY = ['iam.serviceAccounts.actAs', 'iam.serviceAccounts.getAccessToken',
                   'iam.serviceAccounts.getOpenIdToken', 'iam.serviceAccounts.signBlob']
REAL_RUN = subprocess.run


def gcloud_process(cloud, fail_not_found_at=None):
    """FakeCloud を、本物の default_runner が呼ぶ subprocess.run の形にする（gcloud 以外はそのまま実行する）。

    見つからない読取と、`fail_not_found_at` 番目の書き込みは、gcloud と同じく終了コード 1 と NOT_FOUND を返す。
    """
    def run(args, **kwargs):
        if args[0] != 'gcloud':
            return REAL_RUN(args, **kwargs)
        writes = len(cloud.writes)
        if fail_not_found_at is not None and writes == fail_not_found_at:
            cloud.fail_at = writes
            try:
                cloud(args)
            except RuntimeError:
                cloud.fail_at = None
                return subprocess.CompletedProcess(args, 1, '', 'ERROR: (gcloud) NOT_FOUND: Requested entity was not found.\n')
            cloud.fail_at = None
        value = cloud(args)
        if value is None:
            return subprocess.CompletedProcess(args, 1, '', 'ERROR: (gcloud) NOT_FOUND: Requested entity was not found.\n')
        return subprocess.CompletedProcess(args, 0, json.dumps(value), '')
    return run


class FakeCloud:
    """gcloud の代わり。状態を持ち、書き込みを記録する（Google の表示名の上限も再現する）。"""

    def __init__(self, target):
        self.spec = inputs.TARGETS[target]
        self.owner = 'owner-operator@example.invalid'
        self.writes, self.fail_at = [], None
        self.services, self.pool, self.providers, self.secrets = set(), None, {}, {}
        self.ancestors = [{'type': 'project', 'id': self.spec['project'],
                           'policy': {'bindings': [{'role': 'roles/owner', 'members': ['user:' + self.owner]},
                                                   {'role': 'roles/viewer', 'members': [
                                                       'serviceAccount:mypage-foundation-plan@x.iam.gserviceaccount.com']}]}}]
        self.roles = {'roles/owner': EVERY_RISKY, 'roles/viewer': ['resourcemanager.projects.get'],
                      bootstrap.ACCESSOR: ['secretmanager.versions.access'],
                      'roles/resourcemanager.projectIamAdmin': ['resourcemanager.projects.setIamPolicy'],
                      'roles/iam.workloadIdentityPoolAdmin': ['iam.workloadIdentityPoolProviders.update'],
                      'organizations/1/roles/tokens': ['iam.serviceAccounts.getAccessToken'],
                      'roles/iam.serviceAccountAdmin': ['iam.serviceAccounts.get', 'iam.serviceAccounts.setIamPolicy'],
                      'roles/run.serviceAgent': ['run.services.get', 'storage.objects.create', *RUN_AGENT_RISKY]}

    def run_agent(self):
        return 'serviceAccount:service-' + self.spec['project_number'] + '@serverless-robot-prod.iam.gserviceaccount.com'

    def review(self, **changes):
        fields = {'project': self.spec['project'], 'member': self.run_agent(), 'role': 'roles/run.serviceAgent',
                  'permissions': ','.join(RUN_AGENT_RISKY)} | changes
        return ';'.join(key + '=' + fields[key] for key in ('project', 'member', 'role', 'permissions'))

    def make_pool(self, **changes):
        self.pool = {'name': 'projects/' + self.spec['project_number'] + '/locations/global/workloadIdentityPools/' + self.spec['pool'],
                     'state': 'ACTIVE', 'disabled': False} | changes

    def make_provider(self, *, condition, mapping=None, disabled=False, **oidc):
        if self.pool is None:
            self.make_pool()
        value = {'name': inputs.provider(self.spec), 'state': 'ACTIVE', 'disabled': disabled,
                 'oidc': {'issuerUri': bootstrap.ISSUER} | oidc, 'attributeMapping': mapping or dict(inputs.MAPPING)}
        if condition is not None:
            value['attributeCondition'] = condition
        self.providers['github-actions'] = value

    def add_versions(self):
        for name in inputs.secret_inputs(self.spec):
            item = self.spec['inputs'][name]
            if item['version'] is not None:
                self.secrets[item['secret']]['versions'][item['version']] = 'ENABLED'

    def write(self, args):
        if self.fail_at is not None and len(self.writes) == self.fail_at:
            raise RuntimeError('injected')
        self.writes.append(args)

    def __call__(self, argv):
        assert argv[0] == 'gcloud' and argv[-2:] == ['--format=json', '--quiet'], argv
        args = [item for item in argv[1:-2] if not item.startswith('--project=')]
        flags = dict(item[2:].split('=', 1) for item in argv[1:-2] if item.startswith('--') and '=' in item)
        number = self.spec['project_number']
        if args[:2] == ['projects', 'describe']:
            return {'projectId': self.spec['project'], 'projectNumber': number, 'lifecycleState': 'ACTIVE'}
        if args[:2] == ['auth', 'list']:
            return [{'account': self.owner, 'status': 'ACTIVE'}]
        if args[:2] == ['services', 'list']:
            return [{'config': {'name': name}} for name in sorted(self.services)]
        if args[:2] == ['services', 'enable']:
            self.write(argv[1:-2]); self.services.add(args[2]); return {}
        service = {'iam': 'iam.googleapis.com', 'secrets': 'secretmanager.googleapis.com'}.get(args[0])
        if service and service not in self.services:
            raise bootstrap.Rejected('api-disabled')
        if args[:3] == ['iam', 'workload-identity-pools', 'describe']:
            return self.pool
        if args[:3] == ['iam', 'workload-identity-pools', 'create']:
            if len(flags['display-name']) > 32:
                raise RuntimeError('INVALID_ARGUMENT: display name')
            self.write(argv[1:-2]); self.make_pool(); return {}
        if args[:4] == ['iam', 'workload-identity-pools', 'providers', 'list']:
            return [item for item in self.providers.values() if '--show-deleted' in args or item['state'] != 'DELETED']
        if args[:4] == ['iam', 'workload-identity-pools', 'providers', 'describe']:
            return self.providers.get(args[4])
        if args[:3] == ['iam', 'workload-identity-pools', 'providers'] and args[3] in ('create-oidc', 'update-oidc'):
            self.write(argv[1:-2])
            mapping = dict(item.split('=', 1) for item in flags['attribute-mapping'].split(','))
            self.make_provider(condition=flags['attribute-condition'], mapping=mapping)
            return {}
        if args[:2] == ['secrets', 'describe']:
            return {'name': 'projects/' + number + '/secrets/' + args[2]} if args[2] in self.secrets else None
        if args[:2] == ['secrets', 'create']:
            self.write(argv[1:-2]); self.secrets[args[2]] = {'members': set(), 'versions': {}}; return {}
        if args[:2] == ['secrets', 'get-iam-policy']:
            secret = self.secrets[args[2]]
            bindings = ([{'role': bootstrap.ACCESSOR, 'members': sorted(secret['members'])}] if secret['members'] else [])
            return {'etag': 'x', 'bindings': bindings + secret.get('extra', [])}
        if args[:2] == ['secrets', 'add-iam-policy-binding']:
            self.write(argv[1:-2]); self.secrets[args[2]]['members'].add(flags['member']); return {}
        if args[:3] == ['secrets', 'versions', 'describe']:
            state = self.secrets[flags['secret']]['versions'].get(args[3])
            return None if state is None else {'name': 'projects/' + number + '/secrets/' + flags['secret'] + '/versions/' + args[3], 'state': state}
        if args[:2] == ['projects', 'get-ancestors-iam-policy']:
            return self.ancestors
        if args[:3] == ['iam', 'roles', 'describe']:
            role = args[3] if args[3].startswith('roles/') else (
                ('projects/' + flags['project'] if 'project' in flags else 'organizations/' + flags['organization']) + '/roles/' + args[3])
            return {'includedPermissions': self.roles[role]} if role in self.roles else None
        raise AssertionError(args)


class PrivateInputsTest(unittest.TestCase):
    def setUp(self):
        self.temporary = tempfile.TemporaryDirectory()
        self.addCleanup(self.temporary.cleanup)
        self.runner_temp = Path(self.temporary.name)
        self.private = self.runner_temp / 'gcp-normal-private'
        self.private.mkdir(mode=0o700)

    def env(self, target='core-dev', role='plan', event='workflow_dispatch', **changes):
        spec = inputs.TARGETS[target]
        ref = 'refs/pull/7/merge' if event == 'pull_request' else ('refs/heads/main' if target.endswith('prod') else 'refs/heads/dev')
        values = {'PRIVATE_INPUTS_TARGET': target, 'PRIVATE_INPUTS_ROLE': role, 'GITHUB_EVENT_NAME': event,
                  'GITHUB_REPOSITORY': inputs.REPOSITORY, 'GITHUB_REPOSITORY_ID': '340900071',
                  'GITHUB_REPOSITORY_OWNER_ID': '54093651', 'GITHUB_SHA': 'a' * 40, 'GITHUB_REF': ref,
                  'GITHUB_WORKFLOW_REF': inputs.WORKFLOWS + 'terraform.yml@' + ref,
                  'GITHUB_ACTOR': 'kani3camp', 'GITHUB_ACTOR_ID': '54093651', 'GITHUB_RUN_ID': '99',
                  'GITHUB_RUN_ATTEMPT': '1', 'RUNNER_TEMP': str(self.runner_temp),
                  'ACTIONS_ID_TOKEN_REQUEST_URL': 'https://token.invalid/request?x=1',
                  'ACTIONS_ID_TOKEN_REQUEST_TOKEN': REQUEST_TOKEN}
        values['_claims'] = {
            'aud': 'https://iam.googleapis.com/' + inputs.provider(spec),
            'iss': 'https://token.actions.githubusercontent.com', 'repository_id': '340900071',
            'repository_owner_id': '54093651', 'repository': inputs.REPOSITORY,
            'environment': spec['environments'][role], 'event_name': event, 'ref': ref, 'sha': 'a' * 40,
            'workflow_sha': 'a' * 40, 'job_workflow_sha': 'a' * 40,
            'job_workflow_ref': inputs.WORKFLOWS + spec['reusable'] + '@' + ref,
            'workflow_ref': values['GITHUB_WORKFLOW_REF'], 'actor_id': '54093651', 'run_id': '99', 'run_attempt': '1'}
        values.update(changes)
        return values

    def fake_cloud(self, env, *, sts=200, access=200, payloads=None, crc=None, name=None, claims=None):
        """Return (urlopen, calls). Each call is (url, body or None)."""
        calls = []
        payloads = PAYLOADS if payloads is None else payloads
        spec = inputs.TARGETS[env['PRIVATE_INPUTS_TARGET']]

        def urlopen(request, timeout=None):
            url = request.full_url
            calls.append((url, request.data))
            if url.startswith('https://token.invalid/'):
                self.assertEqual(request.get_header('Authorization'), 'Bearer ' + REQUEST_TOKEN)
                return Response({'value': jwt(claims or env['_claims'])})
            if url == 'https://sts.googleapis.com/v1/token':
                if sts != 200:
                    raise inputs.urllib.error.HTTPError(url, sts, 'private-sts-reason', None, io.BytesIO(b'private-body'))
                body = json.loads(request.data)
                self.assertEqual(body['audience'], '//iam.googleapis.com/' + inputs.provider(spec))
                return Response({'access_token': FEDERATED, 'token_type': 'Bearer'})
            self.assertEqual(request.get_header('Authorization'), 'Bearer ' + FEDERATED)
            if access != 200:
                raise inputs.urllib.error.HTTPError(url, access, 'private-access-reason', None, io.BytesIO(b'private-body'))
            secret = url.split('/secrets/')[1].split('/versions/')[0]
            version = url.split('/versions/')[1].removesuffix(':access')
            data = payloads[secret].encode()
            return Response({'name': name or ('projects/' + spec['project_number'] + '/secrets/' + secret + '/versions/' + version),
                             'payload': {'data': base64.b64encode(data).decode(),
                                         'dataCrc32c': str(inputs.crc32c(data) if crc is None else crc)}})
        return urlopen, calls

    def run_cli(self, argv, env, urlopen=None, sources=None):
        out, err = io.StringIO(), io.StringIO()
        patches = [patch.object(inputs.urllib.request, 'urlopen', side_effect=urlopen or self.fail_network)]
        for target, source in (sources or {}).items():
            patches.append(patch.dict(inputs.TARGETS[target], {'source': source}))
        for item in patches:
            item.start()
        try:
            with redirect_stdout(out), redirect_stderr(err):
                code = inputs.main(['terraform_private_inputs.py', *argv], {k: v for k, v in env.items() if not k.startswith('_')})
        finally:
            for item in reversed(patches):
                item.stop()
        return code, out.getvalue(), err.getvalue()

    def fail_network(self, *_args, **_kwargs):
        raise AssertionError('no network call expected')

    def assert_nothing_private(self, *texts):
        for text in texts:
            for marker in (*PAYLOADS.values(), FEDERATED, REQUEST_TOKEN, 'signature-marker', 'private-'):
                self.assertNotIn(marker, text)

    # --- fixed configuration -------------------------------------------------

    def test_targets_pin_numeric_versions_per_secret_and_keep_pr_and_production_bounded(self):
        self.assertEqual(set(inputs.TARGETS), {'core-dev', 'core-prod', 'mypage-dev', 'mypage-prod'})
        sys.path.insert(0, str(ROOT / 'infra/mypage-platform/scripts'))
        import foundation_contract
        for name, spec in inputs.TARGETS.items():
            with self.subTest(target=name):
                self.assertIn(spec['source'], inputs.SOURCES)
                mypage = foundation_contract.TARGETS['production' if name.endswith('prod') else 'development']
                self.assertEqual((spec['project'], spec['project_number']), (mypage['project'], mypage['project_number']))
                self.assertEqual(spec['pool'], name.split('-')[0] + '-tf-inputs')
                for key, item in spec['inputs'].items():
                    version = item['version']
                    self.assertTrue(version is None and item.get('optional') is True
                                    or isinstance(version, str) and version.isdigit() and not version.startswith('0'))
                    self.assertTrue(item['secret'].startswith('terraform-'))
                    # Production and every Plan/Apply key are dispatch-only; a PR never reads a key.
                    if name.endswith('prod') or key in ('plan_hmac_key', 'plan_integrity_key'):
                        self.assertEqual(item['events'], (inputs.DISPATCH,))
                    for member in inputs.accessors(spec, key):
                        self.assertTrue(member.startswith('principal://iam.googleapis.com/projects/' + spec['project_number'] +
                                                          '/locations/global/workloadIdentityPools/' + spec['pool'] + '/subject/340900071:'))
                        self.assertNotIn('principalSet', member)
                        self.assertFalse(member.endswith('-apply:pull_request'))
        # MyPage never reads a Terraform managed-inputs secret, and Core never reads MyPage's.
        self.assertEqual(set(inputs.TARGETS['core-dev']['inputs']), {'normal_inputs', 'plan_integrity_key'})
        # Core's key is a separate secret only on Secret Manager; the legacy wire still carries it.
        for name in ('core-dev', 'core-prod'):
            spec = inputs.TARGETS[name]
            self.assertEqual(spec['inputs']['plan_integrity_key']['sources'], (inputs.SECRET_MANAGER,))
            self.assertNotIn('legacy', spec['inputs']['plan_integrity_key'])
            self.assertEqual(inputs.wanted(spec, inputs.GITHUB_ENVIRONMENT, inputs.DISPATCH), ['normal_inputs'])
            self.assertEqual(inputs.wanted(spec, inputs.SECRET_MANAGER, inputs.DISPATCH), ['normal_inputs', 'plan_integrity_key'])
        self.assertEqual(inputs.wanted(inputs.TARGETS['core-dev'], inputs.SECRET_MANAGER, inputs.PULL_REQUEST), ['normal_inputs'])
        self.assertEqual(set(inputs.TARGETS['mypage-dev']['inputs']), {'plan_hmac_key', 'runtime_settings'})

    # --- Secret Manager read --------------------------------------------------

    def test_fetch_reads_only_the_pinned_versions_and_writes_one_private_file(self):
        for target in ('core-dev', 'mypage-prod'):
            with self.subTest(target=target):
                directory = self.runner_temp / (target + '-private')
                directory.mkdir(mode=0o700)
                env = self.env(target)
                urlopen, calls = self.fake_cloud(env)
                code, out, err = self.run_cli(['fetch', str(directory)], env, urlopen, {target: inputs.SECRET_MANAGER})
                self.assertEqual(code, 0, err)
                self.assert_nothing_private(out, err)
                self.assertEqual(sorted(p.name for p in directory.iterdir()), [inputs.MANIFEST])
                manifest = directory / inputs.MANIFEST
                self.assertEqual(manifest.stat().st_mode & 0o777, 0o600)
                spec = inputs.TARGETS[target]
                urls = [url for url, _ in calls]
                self.assertEqual(urls[1], 'https://sts.googleapis.com/v1/token')
                expected = sorted('https://secretmanager.googleapis.com/v1/projects/' + spec['project'] + '/secrets/' + item['secret'] +
                                  '/versions/' + item['version'] + ':access' for item in spec['inputs'].values())
                self.assertEqual(sorted(urls[2:]), expected)
                with patch.dict(inputs.TARGETS[target], {'source': inputs.SECRET_MANAGER}):
                    values = inputs.read_staged(directory, target, 'plan', 'workflow_dispatch')
                self.assertEqual(values, {key: PAYLOADS[item['secret']] for key, item in spec['inputs'].items()})
                # Tokens stay in memory: nothing but the manifest exists and it holds no token.
                for marker in (FEDERATED, REQUEST_TOKEN, 'signature-marker'):
                    self.assertNotIn(marker, manifest.read_text())

    def test_every_read_failure_stops_without_a_manifest_or_private_diagnostics(self):
        cases = {
            'exchange': dict(sts=403),
            'access': dict(access=403),
            'payload': dict(crc=1),
        }
        for phase, change in cases.items():
            with self.subTest(phase=phase):
                env = self.env('mypage-dev')
                urlopen, _ = self.fake_cloud(env, **change)
                code, out, err = self.run_cli(['fetch', str(self.private)], env, urlopen, {'mypage-dev': inputs.SECRET_MANAGER})
                self.assertEqual(code, 1)
                self.assertIn('phase=' + phase, err)
                self.assert_nothing_private(out, err)
                self.assertFalse((self.private / inputs.MANIFEST).exists())
        env = self.env('mypage-dev')
        for name, payloads in (('wrong-version', None), ('empty', dict(PAYLOADS, **{'terraform-mypage-runtime-settings': ''}))):
            with self.subTest(case=name):
                urlopen, _ = self.fake_cloud(env, payloads=payloads,
                                             name='projects/48101442817/secrets/terraform-mypage-plan-hmac-key/versions/2' if payloads is None else None)
                code, _, err = self.run_cli(['fetch', str(self.private)], env, urlopen, {'mypage-dev': inputs.SECRET_MANAGER})
                self.assertEqual(code, 1)
                self.assertIn('phase=payload', err)
                self.assertFalse((self.private / inputs.MANIFEST).exists())

    def test_claims_for_another_environment_or_caller_never_reach_google_sts(self):
        env = self.env('core-dev', role='apply')
        for key, value in (('environment', 'terraform-dev-plan'), ('job_workflow_ref', inputs.WORKFLOWS + 'evil.yml@refs/heads/dev'),
                           ('workflow_ref', inputs.WORKFLOWS + 'evil.yml@refs/heads/dev'), ('repository_id', '1'),
                           ('aud', 'sts.amazonaws.com')):
            with self.subTest(claim=key):
                urlopen, calls = self.fake_cloud(env, claims=env['_claims'] | {key: value})
                code, _, err = self.run_cli(['fetch', str(self.private)], env, urlopen, {'core-dev': inputs.SECRET_MANAGER})
                self.assertEqual(code, 1)
                self.assertIn('phase=claims', err)
                self.assertNotIn('https://sts.googleapis.com/v1/token', [url for url, _ in calls])

    def test_production_and_apply_never_read_for_a_pull_request(self):
        for target, role in (('core-prod', 'plan'), ('mypage-prod', 'plan'), ('core-dev', 'apply'), ('mypage-dev', 'apply')):
            with self.subTest(target=target, role=role):
                env = self.env(target, role=role, event='pull_request')
                code, _, err = self.run_cli(['fetch', str(self.private)], env, None, {target: inputs.SECRET_MANAGER})
                self.assertEqual(code, 1)
                self.assertIn('phase=context', err)

    def test_pr_plan_reads_runtime_settings_but_never_the_mypage_plan_key(self):
        env = self.env('mypage-dev', event='pull_request')
        urlopen, calls = self.fake_cloud(env)
        code, _, err = self.run_cli(['fetch', str(self.private)], env, urlopen, {'mypage-dev': inputs.SECRET_MANAGER})
        self.assertEqual(code, 0, err)
        self.assertFalse(any('terraform-mypage-plan-hmac-key' in url for url, _ in calls))
        with patch.dict(inputs.TARGETS['mypage-dev'], {'source': inputs.SECRET_MANAGER}):
            self.assertEqual(set(inputs.read_staged(self.private, 'mypage-dev', 'plan', 'pull_request')), {'runtime_settings'})

    def test_core_pr_plan_reads_the_keyless_inputs_but_never_the_plan_key(self):
        env = self.env('core-dev', event='pull_request')
        urlopen, calls = self.fake_cloud(env)
        code, _, err = self.run_cli(['fetch', str(self.private)], env, urlopen, {'core-dev': inputs.SECRET_MANAGER})
        self.assertEqual(code, 0, err)
        self.assertFalse(any('terraform-core-plan-integrity-key' in url for url, _ in calls))
        self.assertTrue(any('terraform-core-normal-inputs' in url for url, _ in calls))
        with patch.dict(inputs.TARGETS['core-dev'], {'source': inputs.SECRET_MANAGER}):
            self.assertEqual(inputs.read_staged(self.private, 'core-dev', 'plan', 'pull_request'),
                             {'normal_inputs': PAYLOADS['terraform-core-normal-inputs']})
        # The accessors of the key never include a PR subject; the keyless inputs keep the DEV PR Plan subject.
        spec = inputs.TARGETS['core-dev']
        self.assertFalse(any(m.endswith(':pull_request') for m in inputs.accessors(spec, 'plan_integrity_key')))
        self.assertIn(inputs.principal(spec, 'plan', 'pull_request'), inputs.accessors(spec, 'normal_inputs'))
        # A dispatch on Secret Manager stages both; the legacy path stages only the wire (key inside, as before).
        (self.private / inputs.MANIFEST).unlink()
        env = self.env('core-dev')
        urlopen, calls = self.fake_cloud(env)
        self.assertEqual(self.run_cli(['fetch', str(self.private)], env, urlopen, {'core-dev': inputs.SECRET_MANAGER})[0], 0)
        with patch.dict(inputs.TARGETS['core-dev'], {'source': inputs.SECRET_MANAGER}):
            self.assertEqual(set(inputs.read_staged(self.private, 'core-dev', 'plan', 'workflow_dispatch')),
                             {'normal_inputs', 'plan_integrity_key'})
        (self.private / inputs.MANIFEST).unlink()
        legacy = self.env('core-dev', LEGACY_NORMAL_INPUTS='legacy-wire')
        self.assertEqual(self.run_cli(['stage-legacy', str(self.private)], legacy, None, {'core-dev': inputs.GITHUB_ENVIRONMENT})[0], 0)
        with patch.dict(inputs.TARGETS['core-dev'], {'source': inputs.GITHUB_ENVIRONMENT}):
            self.assertEqual(inputs.read_staged(self.private, 'core-dev', 'plan', 'workflow_dispatch'), {'normal_inputs': 'legacy-wire'})

    def test_only_a_reviewed_optional_unset_skips_the_read(self):
        runtime = dict(inputs.TARGETS['mypage-dev']['inputs']['runtime_settings'], version=None)
        key = dict(inputs.TARGETS['mypage-dev']['inputs']['plan_hmac_key'], version=None)
        env = self.env('mypage-dev', event='pull_request')
        with patch.dict(inputs.TARGETS['mypage-dev']['inputs'], {'runtime_settings': runtime}):
            code, _, err = self.run_cli(['fetch', str(self.private)], env, None, {'mypage-dev': inputs.SECRET_MANAGER})
            self.assertEqual(code, 0, err)
            with patch.dict(inputs.TARGETS['mypage-dev'], {'source': inputs.SECRET_MANAGER}):
                self.assertEqual(inputs.read_staged(self.private, 'mypage-dev', 'plan', 'pull_request'), {'runtime_settings': None})
        (self.private / inputs.MANIFEST).unlink()
        with patch.dict(inputs.TARGETS['mypage-dev']['inputs'], {'plan_hmac_key': key}):
            code, _, err = self.run_cli(['fetch', str(self.private)], self.env('mypage-dev'), None, {'mypage-dev': inputs.SECRET_MANAGER})
        self.assertEqual(code, 1)
        self.assertIn('phase=source', err)

    # --- explicit source, no fallback ---------------------------------------

    def test_sources_are_exclusive_and_a_failed_read_never_uses_the_legacy_secret(self):
        env = self.env('core-dev', LEGACY_NORMAL_INPUTS='legacy-private-value')
        urlopen, _ = self.fake_cloud(env, access=403)
        code, _, _ = self.run_cli(['fetch', str(self.private)], env, urlopen, {'core-dev': inputs.SECRET_MANAGER})
        self.assertEqual(code, 1)
        self.assertFalse((self.private / inputs.MANIFEST).exists())
        code, _, err = self.run_cli(['stage-legacy', str(self.private)], env, None, {'core-dev': inputs.SECRET_MANAGER})
        self.assertEqual(code, 1)
        self.assertIn('phase=source', err)
        code, _, err = self.run_cli(['fetch', str(self.private)], env, None, {'core-dev': inputs.GITHUB_ENVIRONMENT})
        self.assertEqual(code, 1)
        self.assertIn('phase=source', err)
        with tempfile.NamedTemporaryFile('r') as output:
            code, _, _ = self.run_cli(['source'], env | {'GITHUB_OUTPUT': output.name}, None, {'core-dev': inputs.SECRET_MANAGER})
            self.assertEqual((code, output.read()), (0, 'source=secret-manager\n'))

    def test_legacy_path_is_only_the_owners_terraform_caller(self):
        env = self.env('mypage-dev', LEGACY_PLAN_HMAC_KEY='k' * 32, LEGACY_RUNTIME_SETTINGS='')
        code, _, err = self.run_cli(['stage-legacy', str(self.private)], env, None, {'mypage-dev': inputs.GITHUB_ENVIRONMENT})
        self.assertEqual(code, 0, err)
        with patch.dict(inputs.TARGETS['mypage-dev'], {'source': inputs.GITHUB_ENVIRONMENT}):
            # The legacy empty runtime settings keep their meaning (base-only); the key is required.
            self.assertEqual(inputs.read_staged(self.private, 'mypage-dev', 'plan', 'workflow_dispatch'),
                             {'plan_hmac_key': 'k' * 32, 'runtime_settings': None})
        for change in ({'GITHUB_WORKFLOW_REF': inputs.WORKFLOWS + 'terraform-dev.yml@refs/heads/dev'},
                       {'GITHUB_ACTOR_ID': '370935761', 'GITHUB_ACTOR': 'chee-su'},
                       {'LEGACY_PLAN_HMAC_KEY': ''}):
            with self.subTest(change=sorted(change)):
                (self.private / inputs.MANIFEST).unlink(missing_ok=True)
                code, _, err = self.run_cli(['stage-legacy', str(self.private)], env | change, None,
                                            {'mypage-dev': inputs.GITHUB_ENVIRONMENT})
                self.assertEqual(code, 1)
                self.assertFalse((self.private / inputs.MANIFEST).exists())

    def test_legacy_pr_plan_never_carries_the_mypage_plan_key(self):
        env = self.env('mypage-dev', event='pull_request', LEGACY_RUNTIME_SETTINGS='', LEGACY_PLAN_HMAC_KEY='')
        sources = {'mypage-dev': inputs.GITHUB_ENVIRONMENT}
        code, _, err = self.run_cli(['stage-legacy', str(self.private)], env, None, sources)
        self.assertEqual(code, 0, err)
        with patch.dict(inputs.TARGETS['mypage-dev'], sources):
            self.assertEqual(inputs.read_staged(self.private, 'mypage-dev', 'plan', 'pull_request'), {'runtime_settings': None})
        # A key that reaches the PR step is a wiring error: stop without staging anything.
        (self.private / inputs.MANIFEST).unlink()
        code, out, err = self.run_cli(['stage-legacy', str(self.private)], env | {'LEGACY_PLAN_HMAC_KEY': 'k' * 32}, None, sources)
        self.assertEqual(code, 1)
        self.assertIn('phase=legacy', err)
        self.assertFalse((self.private / inputs.MANIFEST).exists())
        self.assertNotIn('k' * 32, out + err)
        # The workflow withholds the Environment secret from the PR Plan step itself.
        steps = load(ROOT / '.github/workflows/mypage-foundation-authenticated.yml')['jobs']['foundation_plan']['steps']
        stage = next(step for step in steps if 'stage-legacy' in step.get('run', ''))
        self.assertEqual(stage['env']['LEGACY_PLAN_HMAC_KEY'],
                         "${{ github.event_name != 'pull_request' && secrets.MYPAGE_PLAN_HMAC_KEY || '' }}")

    # --- private directory and staged file -----------------------------------

    def test_private_directory_and_staged_file_are_owner_only(self):
        env = self.env('core-dev', LEGACY_NORMAL_INPUTS='x')
        loose = self.runner_temp / 'loose'
        loose.mkdir(mode=0o755)
        loose.chmod(0o755)
        nested = self.private / 'nested'
        nested.mkdir(mode=0o700)
        link = self.runner_temp / 'link'
        link.symlink_to(self.private)
        for directory in (loose, nested, link, Path('relative')):
            with self.subTest(directory=directory.name):
                code, _, err = self.run_cli(['stage-legacy', str(directory)], env, None, {'core-dev': inputs.GITHUB_ENVIRONMENT})
                self.assertEqual(code, 1)
                self.assertIn('phase=directory', err)
        code, _, _ = self.run_cli(['stage-legacy', str(self.private)], env, None, {'core-dev': inputs.GITHUB_ENVIRONMENT})
        self.assertEqual(code, 0)
        code, _, err = self.run_cli(['stage-legacy', str(self.private)], env, None, {'core-dev': inputs.GITHUB_ENVIRONMENT})
        self.assertEqual(code, 1)  # never overwritten
        with patch.dict(inputs.TARGETS['core-dev'], {'source': inputs.GITHUB_ENVIRONMENT}):
            for target, role, event in (('core-prod', 'plan', 'workflow_dispatch'), ('core-dev', 'apply', 'workflow_dispatch'),
                                        ('core-dev', 'plan', 'pull_request')):
                with self.subTest(target=target, role=role, event=event), self.assertRaises(inputs.Stop):
                    inputs.read_staged(self.private, target, role, event)
            (self.private / inputs.MANIFEST).chmod(0o644)
            with self.assertRaises(inputs.Stop):
                inputs.read_staged(self.private, 'core-dev', 'plan', 'workflow_dispatch')
        (self.private / inputs.MANIFEST).chmod(0o600)
        with patch.dict(inputs.TARGETS['core-dev'], {'source': inputs.SECRET_MANAGER}), self.assertRaises(inputs.Stop):
            inputs.read_staged(self.private, 'core-dev', 'plan', 'workflow_dispatch')

    # --- reader identity conditions ------------------------------------------

    def test_mypage_reader_admits_terraform_callers_but_never_image_builds(self):
        for target in ('development', 'production'):
            result = subprocess.run([sys.executable, '-I', 'infra/mypage-platform/scripts/foundation_contract.py',
                                     'input-reader-condition'], cwd=ROOT, capture_output=True, text=True,
                                    env={'PATH': os.environ.get('PATH', os.defpath), 'MYPAGE_TARGET': target})
            with self.subTest(target=target):
                self.assertEqual(result.returncode, 0, result.stderr)
                condition = result.stdout
                self.assertNotIn('deploy-mypage-', condition)
                self.assertIn('terraform.yml', condition)
                self.assertIn('"54093651"', condition)
                self.assertNotIn('370935761', condition)
                self.assertEqual('pull_request' in condition, target == 'development')
                self.assertLessEqual(len(condition.strip()), 4096)
        # The foundation provider (shared with image builds) does admit the Deploy callers. Read it through the
        # function rather than the CLI, whose arguments differ before and after the DEV delegation change (#1897).
        script = ('import sys; sys.path.insert(0, "infra/mypage-platform/scripts"); import foundation_contract as c; '
                  'print(c.provider_condition()); print("DEV_CALLER=" + str(getattr(c, "DEV_CALLER", None)))')
        provider = subprocess.run([sys.executable, '-I', '-c', script], cwd=ROOT, capture_output=True, text=True,
                                  env={'PATH': os.environ.get('PATH', os.defpath), 'MYPAGE_TARGET': 'development'})
        self.assertEqual(provider.returncode, 0, provider.stderr)
        self.assertIn('deploy-mypage-api.yml', provider.stdout)
        # --delegated adds only the DEV entry for DEV_ACTORS, and only where that entry exists (never production).
        has_dev_caller = 'DEV_CALLER=None' not in provider.stdout
        for target in ('development', 'production'):
            result = subprocess.run([sys.executable, '-I', 'infra/mypage-platform/scripts/foundation_contract.py',
                                     'input-reader-condition', '--delegated'], cwd=ROOT, capture_output=True, text=True,
                                    env={'PATH': os.environ.get('PATH', os.defpath), 'MYPAGE_TARGET': target})
            with self.subTest(target=target, delegated=True):
                if target == 'development' and has_dev_caller:
                    self.assertEqual(result.returncode, 0, result.stderr)
                    self.assertIn('terraform-dev.yml', result.stdout)
                    self.assertIn('370935761', result.stdout)
                    self.assertNotIn('deploy-mypage-', result.stdout)
                    self.assertLessEqual(len(result.stdout.strip()), 4096)
                else:
                    self.assertNotEqual(result.returncode, 0)
                    self.assertEqual(result.stdout, '')

    def test_core_reader_mirrors_the_reviewed_normal_conditions(self):
        values = bootstrap.conditions('core-dev')
        self.assertEqual(values['owner-only'], core_dev.condition())
        self.assertNotIn('370935761', values['owner-only'])
        if 'delegated' in values:
            self.assertIn('terraform-dev.yml', values['delegated'])
        self.assertEqual(bootstrap.conditions('core-prod'), {'owner-only': bootstrap.prod.CONDITION})
        owner = values['owner-only']
        self.assertEqual(bootstrap.desired_condition('core-dev', None, 'keep'), owner)
        self.assertEqual(bootstrap.desired_condition('core-dev', {'attributeCondition': owner}, 'keep'), owner)
        # An unknown, changed or missing condition is never replaced, not even by an explicit mode.
        for existing in ({'attributeCondition': owner + ' || true'}, {}, {'attributeCondition': ''}):
            for mode in ('keep', 'owner-only'):
                with self.subTest(existing=existing, mode=mode), self.assertRaises(ValueError):
                    bootstrap.desired_condition('core-dev', existing, mode)
        with self.assertRaises(ValueError):
            bootstrap.desired_condition('core-prod', None, 'delegated')

    def test_bootstrap_commands_meet_google_limits_and_readback_passes_for_every_target(self):
        for target in inputs.TARGETS:
            with self.subTest(target=target):
                cloud = FakeCloud(target)
                code, out, err = run_bootstrap(cloud, target, apply=True)
                # Versions are added by the owner afterwards, so a fresh setup ends PENDING.
                self.assertEqual(code, 2, err)
                self.assertIn('PENDING', out)
                spec = inputs.TARGETS[target]
                kinds = [tuple(args[:4]) for args in cloud.writes]
                self.assertEqual(kinds.count(('services', 'enable', 'iam.googleapis.com', '--project=' + spec['project'])), 1)
                for args in cloud.writes:
                    flags = dict(item[2:].split('=', 1) for item in args if item.startswith('--') and '=' in item)
                    self.assertLessEqual(len(flags.get('display-name', '')), 32)
                    self.assertLessEqual(len(flags.get('attribute-condition', '')), 4096)
                    if args[:3] == ['iam', 'workload-identity-pools', 'create']:
                        self.assertRegex(args[3], r'^[a-z0-9][a-z0-9-]{2,30}[a-z0-9]$')
                        self.assertTrue(flags['display-name'])
                    if args[:2] == ['secrets', 'add-iam-policy-binding']:
                        self.assertEqual((flags['role'], flags['condition']), (bootstrap.ACCESSOR, 'None'))
                        self.assertNotIn('principalSet', flags['member'])
                # The PR principal never reaches a key secret (Core or MyPage).
                for name, item in spec['inputs'].items():
                    if 'key' in name:
                        self.assertFalse(any(m.endswith(':pull_request') for m in cloud.secrets.get(item['secret'], {}).get('members', ())))
                # A second run reads the same state and writes nothing.
                before = len(cloud.writes)
                self.assertEqual(run_bootstrap(cloud, target)[0], 2)
                self.assertEqual(len(cloud.writes), before)
                cloud.add_versions()
                code, out, _ = run_bootstrap(cloud, target)
                self.assertEqual(code, 0)
                self.assertIn('PASS (automatic checks only)', out)
                for line in bootstrap.OWNER_CONFIRMATIONS:
                    self.assertIn('OWNER-CONFIRMATION-REQUIRED: ' + line, out)
        # The display name Google rejects (over 32 characters) is refused before any write.
        with self.assertRaises(ValueError):
            bootstrap.validate_write('mypage-prod', ['iam', 'workload-identity-pools', 'create', 'mypage-tf-inputs',
                                                     '--location=global', '--display-name=Terraform private inputs (mypage-prod)'])

    def test_bootstrap_writes_nothing_until_every_object_is_read_and_verified(self):
        owner = bootstrap.conditions('mypage-dev')['owner-only']
        spec = inputs.TARGETS['mypage-dev']
        foundation = 'serviceAccount:mypage-foundation-apply@test-youtube-study-space.iam.gserviceaccount.com'
        pool_set = 'principalSet://iam.googleapis.com/projects/48101442817/locations/global/workloadIdentityPools/mypage-tf-inputs/*'
        cases = {
            'extra-accessor': lambda c: c.secrets.update({'terraform-mypage-plan-hmac-key': {'members': {foundation}, 'versions': {}}}),
            'pool-wide-accessor': lambda c: c.secrets.update({'terraform-mypage-runtime-settings': {'members': {pool_set}, 'versions': {}}}),
            'other-role': lambda c: c.secrets.update({'terraform-mypage-plan-hmac-key': {'members': set(), 'versions': {},
                                                                                         'extra': [{'role': 'roles/secretmanager.admin', 'members': [foundation]}]}}),
            'conditional': lambda c: c.secrets.update({'terraform-mypage-plan-hmac-key': {'members': set(), 'versions': {},
                                                                                         'extra': [{'role': bootstrap.ACCESSOR, 'members': inputs.accessors(spec, 'plan_hmac_key'),
                                                                                                    'condition': {'expression': 'true'}}]}}),
            'provider-without-condition': lambda c: c.make_provider(condition=None),
            'provider-empty-condition': lambda c: c.make_provider(condition=''),
            'provider-unexpected-condition': lambda c: c.make_provider(condition=owner + ' || true'),
            'provider-audience': lambda c: c.make_provider(condition=owner, allowedAudiences=['sts.amazonaws.com']),
            'provider-jwks': lambda c: c.make_provider(condition=owner, jwksJson='{"keys":[]}'),
            'provider-mapping': lambda c: c.make_provider(condition=owner, mapping={'google.subject': 'assertion.sub'}),
            'provider-disabled': lambda c: c.make_provider(condition=owner, disabled=True),
            'other-provider': lambda c: (c.make_provider(condition=owner), c.providers.update({'other': {'name': inputs.provider(spec).replace('github-actions', 'other')}})),
            'pool-disabled': lambda c: c.make_pool(disabled=True),
            'pool-deleted': lambda c: c.make_pool(state='DELETED'),
            'unreadable-role': lambda c: c.ancestors[0]['policy']['bindings'].append({'role': 'projects/test-youtube-study-space/roles/unknown', 'members': [foundation]}),
            'unreadable-ancestors': lambda c: setattr(c, 'ancestors', None),
        }
        for name, change in cases.items():
            for mode in ('keep', 'owner-only'):
                with self.subTest(case=name, mode=mode):
                    cloud = FakeCloud('mypage-dev')
                    cloud.services.update(bootstrap.SERVICES)
                    change(cloud)
                    code, out, err = run_bootstrap(cloud, 'mypage-dev', apply=True, mode=mode)
                    self.assertEqual(code, 1)
                    self.assertIn('STOP', err)
                    self.assertEqual(cloud.writes, [])

    def test_api_enable_requires_readback_before_resource_changes(self):
        cloud = FakeCloud('core-dev')

        def stale_services(args):
            value = cloud(args)
            return [] if args[1:3] == ['services', 'list'] else value

        code, _, err = run_bootstrap(cloud, 'core-dev', apply=True, runner=stale_services)
        self.assertEqual(code, 1)
        self.assertIn('services-readback', err)
        self.assertEqual([args[:3] for args in cloud.writes],
                         [['services', 'enable', service] for service in bootstrap.SERVICES])

    def test_deleted_provider_blocks_even_after_api_reactivation(self):
        cloud = self.ready('core-dev')
        cloud.providers['other'] = {'name': inputs.provider(cloud.spec) + '-other', 'state': 'DELETED'}
        for disabled in (False, True):
            with self.subTest(disabled=disabled):
                cloud.writes.clear()
                if disabled:
                    cloud.services.remove('iam.googleapis.com')
                code, _, err = run_bootstrap(cloud, 'core-dev', apply=True)
                self.assertEqual(code, 1)
                self.assertIn('pool-deleted-provider', err)
                self.assertEqual([args[:3] for args in cloud.writes],
                                 [['services', 'enable', 'iam.googleapis.com']] if disabled else [])

    def test_delegation_requires_both_sources_and_ready_existing_resources(self):
        target = 'core-dev'
        modes = {'owner-only': 'owner', 'delegated': 'delegate'}
        with patch.object(bootstrap, 'conditions', return_value=modes), \
                patch.dict(bootstrap.inputs.TARGETS[target], source=inputs.SECRET_MANAGER), \
                patch.dict(bootstrap.inputs.TARGETS['mypage-dev'], source=inputs.SECRET_MANAGER):
            for case in ('core-dev', 'mypage-dev', 'provider', 'api', 'blocked', 'pending', 'accessor', 'ready'):
                with self.subTest(case=case):
                    cloud = self.ready(target)
                    cloud.writes.clear()
                    secret = next(iter(cloud.secrets.values()))
                    if case == 'provider':
                        cloud.providers.clear()
                    elif case == 'api':
                        cloud.services.clear()
                    elif case == 'blocked':
                        cloud.ancestors[0]['policy']['bindings'].append(
                            {'role': bootstrap.ACCESSOR, 'members': ['user:other@example.invalid']})
                    elif case == 'pending':
                        secret['versions'].clear()
                    elif case == 'accessor':
                        secret['members'].clear()
                    with patch.dict(bootstrap.inputs.TARGETS.get(case, {}), source=inputs.GITHUB_ENVIRONMENT):
                        code, _, err = run_bootstrap(cloud, target, apply=True, mode='delegated')
                    if case == 'ready':
                        self.assertEqual(code, 0, err)
                        self.assertEqual(len(cloud.writes), 1)
                        self.assertEqual(cloud.providers[inputs.PROVIDER]['attributeCondition'], 'delegate')
                    else:
                        self.assertEqual(code, 1, err)
                        self.assertEqual(cloud.writes, [])
                    if case in ('blocked', 'pending'):
                        cloud.make_provider(condition='delegate')
                        code, _, err = run_bootstrap(cloud, target, apply=True, mode='owner-only')
                        self.assertEqual(code, 3 if case == 'blocked' else 2, err)
                        self.assertEqual(cloud.providers[inputs.PROVIDER]['attributeCondition'], 'owner')

    def test_bootstrap_partial_failure_reports_progress_and_a_rerun_recovers(self):
        cloud = FakeCloud('core-dev')
        cloud.fail_at = 4
        code, out, err = run_bootstrap(cloud, 'core-dev', apply=True)
        self.assertEqual(code, 1)
        self.assertIn('PARTIAL', err)
        self.assertIn('completed: create pool core-tf-inputs', err)
        self.assertIn('failed: create provider', err)
        self.assertEqual(len(cloud.writes), 4)
        cloud.fail_at = None
        code, _, err = run_bootstrap(cloud, 'core-dev', apply=True)
        self.assertEqual(code, 2, err)
        resumed = cloud.writes[4:]
        self.assertEqual(resumed[0][:5], ['iam', 'workload-identity-pools', 'providers', 'create-oidc', 'github-actions'])
        self.assertFalse(any(args[:2] == ['services', 'enable'] for args in resumed))
        # Check mode never writes and says what is missing.
        fresh = FakeCloud('core-prod')
        code, _, err = run_bootstrap(fresh, 'core-prod')
        self.assertEqual(code, 1)
        self.assertIn('NOT READY', err)
        self.assertEqual(fresh.writes, [])

    def test_bootstrap_blocks_when_others_can_read_regrant_change_the_reader_or_impersonate(self):
        spec = inputs.TARGETS['mypage-dev']
        pr_principal = ('principalSet://iam.googleapis.com/projects/48101442817/locations/global/workloadIdentityPools/'
                        'mypage-foundation/attribute.environment/mypage-dev-plan')
        apply_sa = 'serviceAccount:mypage-foundation-apply@test-youtube-study-space.iam.gserviceaccount.com'
        for name, binding, folder, expected in (
            ('pr-principal-reader', {'role': bootstrap.ACCESSOR, 'members': [pr_principal]}, False, 'payload-read'),
            ('apply-sa-regrant', {'role': 'roles/resourcemanager.projectIamAdmin', 'members': [apply_sa]}, False, 'iam-regrant'),
            ('conditional-wif-admin', {'role': 'roles/iam.workloadIdentityPoolAdmin', 'members': [apply_sa],
                                       'condition': {'expression': 'request.time < timestamp("2000-01-01T00:00:00Z")'}}, False,
             'reader-wif-change'),
            ('inherited-token-creator', {'role': 'organizations/1/roles/tokens', 'members': ['user:someone@example.invalid']}, True,
             'impersonation'),
            # Service account の IAM を変えられれば、自分に token の発行権限を付けて成り済ませる。
            ('service-account-iam-admin', {'role': 'roles/iam.serviceAccountAdmin', 'members': [apply_sa]}, False, 'iam-regrant'),
        ):
            with self.subTest(case=name):
                cloud = FakeCloud('mypage-dev')
                run_bootstrap(cloud, 'mypage-dev', apply=True)
                cloud.add_versions()
                if folder:
                    cloud.ancestors.append({'type': 'organization', 'id': '1', 'policy': {'bindings': [binding]}})
                else:
                    cloud.ancestors[0]['policy']['bindings'].append(binding)
                writes = len(cloud.writes)
                code, out, _ = run_bootstrap(cloud, 'mypage-dev')
                self.assertEqual(code, 3)
                self.assertIn('BLOCKED', out)
                self.assertIn('-> ' + expected, out)
                self.assertNotIn('someone@example.invalid', out)
                self.assertNotIn(cloud.owner, out)
                self.assertNotIn('PASS', out)
                self.assertEqual(len(cloud.writes), writes)
        self.assertTrue(spec)

    def ready(self, target='mypage-dev'):
        cloud = FakeCloud(target)
        cloud.services.update(bootstrap.SERVICES)
        run_bootstrap(cloud, target, apply=True)
        cloud.add_versions()
        self.assertEqual(run_bootstrap(cloud, target)[0], 0)
        return cloud

    def test_cloud_run_service_agent_is_blocked_unless_the_owner_passes_the_exact_reviewed_grant(self):
        for target in inputs.TARGETS:
            with self.subTest(target=target):
                cloud = self.ready(target)
                cloud.ancestors[0]['policy']['bindings'].append({'role': 'roles/run.serviceAgent', 'members': [cloud.run_agent()]})
                writes = len(cloud.writes)
                # Default deny: the official role still makes the target BLOCKED, and the exact tuple is only offered.
                code, out, _ = run_bootstrap(cloud, target)
                self.assertEqual(code, 3)
                self.assertIn('BLOCKING-GRANT: ' + cloud.run_agent() + ' -> impersonation', out)
                self.assertIn('REVIEWABLE-SERVICE-AGENT-GRANT: ' + cloud.review(), out)
                self.assertNotIn('OWNER-REVIEWED', out)
                # The owner's explicit, complete tuple excludes exactly that grant, and every run says so.
                code, out, err = run_bootstrap(cloud, target, reviews=[cloud.review()])
                self.assertEqual(code, 0, err)
                self.assertIn('OWNER-REVIEWED-SERVICE-AGENT-GRANT: ' + cloud.review(), out)
                self.assertIn('owner-reviewed service-agent grants: 1', out)
                self.assertNotIn('BLOCKING-GRANT', out)
                self.assertEqual(len(cloud.writes), writes)

    def test_a_reviewed_grant_never_covers_another_project_identity_role_or_permission(self):
        cloud = self.ready('core-dev')
        agent = cloud.run_agent()
        apply_sa = 'serviceAccount:terraform-dev-normal-apply@test-youtube-study-space.iam.gserviceaccount.com'
        build_sa = 'serviceAccount:mypage-foundation-apply@test-youtube-study-space.iam.gserviceaccount.com'
        prod_agent = 'serviceAccount:service-906336399194@serverless-robot-prod.iam.gserviceaccount.com'
        cloud.ancestors[0]['policy']['bindings'].append({'role': 'roles/run.serviceAgent', 'members': [agent]})
        rejected = {
            'other-project': (cloud.review(project='youtube-study-space'), 'reviewed-grant-project'),
            'production-agent-on-dev': (cloud.review(member=prod_agent), 'reviewed-grant-member'),
            'terraform-apply-sa': (cloud.review(member=apply_sa), 'reviewed-grant-member'),
            'image-build-sa': (cloud.review(member=build_sa), 'reviewed-grant-member'),
            'name-pattern-only': (cloud.review(member='serviceAccount:service-1@serverless-robot-prod.iam.gserviceaccount.com'),
                                  'reviewed-grant-member'),
            'owner-role': (cloud.review(role='roles/owner'), 'reviewed-grant-role'),
            'custom-role': (cloud.review(role='projects/test-youtube-study-space/roles/runAgent'), 'reviewed-grant-role'),
            'non-risky-permission': (cloud.review(permissions=','.join(RUN_AGENT_RISKY + ['run.services.get'])),
                                     'reviewed-grant-permissions'),
            'extra-permission': (cloud.review(permissions=','.join(sorted(RUN_AGENT_RISKY + ['iam.serviceAccounts.signJwt']))),
                                 'reviewed-grant-unmatched'),
            'missing-permission': (cloud.review(permissions=','.join(RUN_AGENT_RISKY[1:])), 'reviewed-grant-unmatched'),
            'unsorted': (cloud.review(permissions=','.join(reversed(RUN_AGENT_RISKY))), 'reviewed-grant-format'),
            'field-order': ('role=roles/run.serviceAgent;' + cloud.review().split(';', 1)[1], 'reviewed-grant-format'),
        }
        for name, (review, reason) in rejected.items():
            with self.subTest(case=name):
                writes = len(cloud.writes)
                code, out, err = run_bootstrap(cloud, 'core-dev', apply=True, reviews=[review])
                self.assertEqual(code, 1)
                self.assertIn('reason=' + reason, err)
                self.assertNotIn('PASS', out)
                self.assertEqual(len(cloud.writes), writes)
        code, _, err = run_bootstrap(cloud, 'core-dev', reviews=[cloud.review(), cloud.review()])
        self.assertEqual(code, 1)
        self.assertIn('reason=reviewed-grant-duplicate', err)

    def test_a_reviewed_grant_stops_when_the_live_grant_changes_shape(self):
        agent_binding = lambda c, **extra: {'role': 'roles/run.serviceAgent', 'members': [c.run_agent()]} | extra
        cases = {
            'conditional': lambda c: c.ancestors[0]['policy']['bindings'].append(agent_binding(c, condition={'expression': 'true'})),
            'inherited-from-organization': lambda c: c.ancestors.append(
                {'type': 'organization', 'id': '1', 'policy': {'bindings': [agent_binding(c)]}}),
            'role-gained-a-permission': lambda c: (c.ancestors[0]['policy']['bindings'].append(agent_binding(c)),
                                                   c.roles['roles/run.serviceAgent'].append('iam.serviceAccounts.signJwt')),
            'grant-removed': lambda c: None,
        }
        for name, change in cases.items():
            for apply in (False, True):
                with self.subTest(case=name, apply=apply):
                    cloud = FakeCloud('mypage-dev')
                    cloud.roles['roles/run.serviceAgent'] = list(cloud.roles['roles/run.serviceAgent'])
                    cloud.services.update(bootstrap.SERVICES)
                    change(cloud)
                    code, out, err = run_bootstrap(cloud, 'mypage-dev', apply=apply, reviews=[cloud.review()])
                    self.assertEqual(code, 1)
                    self.assertIn('reason=reviewed-grant-unmatched', err)
                    self.assertNotIn('OWNER-REVIEWED', out)
                    self.assertEqual(cloud.writes, [])
        # A reviewed agent that also holds another risky role stays BLOCKED for that other grant.
        cloud = self.ready('mypage-dev')
        cloud.ancestors[0]['policy']['bindings'] += [agent_binding(cloud),
                                                     {'role': 'roles/iam.serviceAccountAdmin', 'members': [cloud.run_agent()]}]
        code, out, _ = run_bootstrap(cloud, 'mypage-dev', reviews=[cloud.review()])
        self.assertEqual(code, 3)
        self.assertIn('BLOCKING-GRANT: ' + cloud.run_agent() + ' -> iam-regrant', out)
        # The official role misgranted to the Terraform identity is never reviewable.
        cloud = self.ready('mypage-dev')
        apply_sa = 'serviceAccount:mypage-foundation-apply@test-youtube-study-space.iam.gserviceaccount.com'
        cloud.ancestors[0]['policy']['bindings'].append({'role': 'roles/run.serviceAgent', 'members': [apply_sa]})
        code, out, _ = run_bootstrap(cloud, 'mypage-dev')
        self.assertEqual(code, 3)
        self.assertIn('BLOCKING-GRANT: ' + apply_sa, out)
        self.assertNotIn('REVIEWABLE-SERVICE-AGENT-GRANT', out)

    def test_cli_takes_each_reviewed_grant_explicitly_and_has_none_by_default(self):
        with patch.object(bootstrap, 'bootstrap', return_value=0) as called:
            self.assertEqual(bootstrap.main(['--target', 'core-dev', '--check']), 0)
            self.assertEqual(called.call_args.kwargs['reviews'], [])
            self.assertEqual(bootstrap.main(['--target', 'core-dev', '--check', '--reviewed-service-agent-grant', 'a',
                                             '--reviewed-service-agent-grant', 'b']), 0)
            self.assertEqual(called.call_args.kwargs['reviews'], ['a', 'b'])
        # Only Google's official Cloud Run service agent role is in the reviewed catalog.
        self.assertEqual(set(bootstrap.SERVICE_AGENT_ROLES), {'roles/run.serviceAgent'})

    def test_not_found_means_missing_only_for_reads_that_allow_it(self):
        def process(code, stderr):
            return patch.object(bootstrap.subprocess, 'run', return_value=subprocess.CompletedProcess([], code, '', stderr))
        cloud = bootstrap.Cloud()
        with process(1, 'ERROR: NOT_FOUND: Requested entity was not found.'):
            self.assertIsNone(cloud.read('p', 'secrets', 'describe', 's', missing_ok=True))
            with self.assertRaisesRegex(bootstrap.Rejected, 'read-missing'):
                cloud.read('p', 'secrets', 'get-iam-policy', 's')
            with self.assertRaises(bootstrap.NotFound):
                cloud.write(['gcloud', 'secrets', 'add-iam-policy-binding', 's'])
        # A denial that mentions "not found" is never read as missing (it would be re-created blindly).
        with process(1, 'ERROR: PERMISSION_DENIED: Permission denied (or the resource was not found).'):
            with self.assertRaisesRegex(bootstrap.Rejected, 'gcloud-failed'):
                cloud.read('p', 'secrets', 'describe', 's', missing_ok=True)
        with process(0, ''):
            with self.assertRaises(bootstrap.Rejected):
                cloud.read('p', 'secrets', 'get-iam-policy', 's')
            cloud.write(['gcloud', 'services', 'enable', 'x'])
        for code, stdout in ((1, 'partial'), (0, 'null'), (0, '  ')):
            with patch.object(bootstrap.subprocess, 'run', return_value=subprocess.CompletedProcess([], code, stdout, 'NOT_FOUND')):
                with self.assertRaises(bootstrap.Rejected):
                    cloud.read('p', 'secrets', 'describe', 's', missing_ok=True)
        with self.assertRaisesRegex(bootstrap.Rejected, 'write-failed'):
            bootstrap.Cloud(lambda _args: None).write(['gcloud', 'services', 'enable', 'x'])

    def test_a_not_found_write_is_partial_and_stops_every_later_step(self):
        for failed in range(4, 9):
            with self.subTest(failed_write=failed):
                cloud = FakeCloud('core-dev')
                with patch.object(bootstrap.subprocess, 'run', side_effect=gcloud_process(cloud, failed)):
                    code, out, err = run_bootstrap(cloud, 'core-dev', apply=True, runner=bootstrap.default_runner)
                self.assertEqual(code, 1)
                self.assertIn('PARTIAL', err)
                self.assertEqual(len(cloud.writes), failed)
                self.assertNotIn('PASS', out)
                self.assertNotIn('PENDING', out)
                # The rerun reads afresh and completes from the failed step.
                with patch.object(bootstrap.subprocess, 'run', side_effect=gcloud_process(cloud)):
                    code, _, err = run_bootstrap(cloud, 'core-dev', apply=True, runner=bootstrap.default_runner)
                self.assertEqual(code, 2, err)

    # --- workflow order ---------------------------------------------------------

    def test_reusables_read_private_inputs_after_checks_and_before_terraform_credentials(self):
        jobs = {('gcp-terraform-authenticated.yml', 'normal_plan'): ('terraform_normal_ops.py', 'stage', 'plan'),
                ('gcp-terraform-authenticated.yml', 'normal_apply'): ('terraform_normal_ops.py', 'stage', 'apply'),
                ('mypage-foundation-authenticated.yml', 'foundation_plan'): ('foundation_ops.py', 'preflight', 'plan'),
                ('mypage-foundation-authenticated.yml', 'foundation_apply'): ('foundation_ops.py', 'preflight', 'apply')}
        legacy = {'GCP_TERRAFORM_MANAGED_INPUTS_JSON', 'MYPAGE_PLAN_HMAC_KEY', 'MYPAGE_RUNTIME_SETTINGS_JSON'}
        for (name, job_name), (executor, check, role) in jobs.items():
            job = load(ROOT / '.github/workflows' / name)['jobs'][job_name]
            steps = job['steps']
            with self.subTest(workflow=name, job=job_name):
                for key in legacy:
                    self.assertNotIn('secrets.' + key, json.dumps(job.get('env', {})))

                def index(predicate):
                    found = [i for i, step in enumerate(steps) if predicate(step)]
                    self.assertEqual(len(found), 1)
                    return found[0]

                run = lambda text: (lambda step: text in step.get('run', ''))
                uses = lambda text: (lambda step: text in step.get('uses', ''))
                order = [index(run(executor + ' ' + check)), index(run('terraform_private_inputs.py source')),
                         index(run('terraform_private_inputs.py fetch')), index(run('terraform_private_inputs.py stage-legacy')),
                         index(run(executor + ' inputs')), index(run(executor + ' oidc')),
                         index(uses('aws-actions/configure-aws-credentials')), index(uses('google-github-actions/auth'))]
                self.assertEqual(order, sorted(order))
                fetch, stage = steps[order[2]], steps[order[3]]
                self.assertEqual(fetch['if'], "${{ steps.private_source.outputs.source == 'secret-manager' }}")
                self.assertEqual(stage['if'], "${{ steps.private_source.outputs.source == 'github-environment' }}")
                self.assertEqual(fetch['env']['PRIVATE_INPUTS_ROLE'], role)
                self.assertEqual(stage['env']['PRIVATE_INPUTS_ROLE'], role)
                self.assertNotIn('secrets.', json.dumps(fetch))
                self.assertTrue(fetch['run'].startswith('python3 -I '))
                # Only the explicit legacy step may read the old Environment secrets.
                for i, step in enumerate(steps):
                    if i != order[3]:
                        self.assertFalse(any('secrets.' + key in json.dumps(step) for key in legacy), step.get('name'))
        image = load(ROOT / '.github/workflows/mypage-foundation-authenticated.yml')['jobs']['image_build']
        self.assertNotIn('terraform_private_inputs', json.dumps(image))
        self.assertFalse(any('secrets.' + key in json.dumps(image) for key in legacy))
        for deploy in ('deploy-mypage-api.yml', 'deploy-mypage-maintenance.yml'):
            text = (ROOT / '.github/workflows' / deploy).read_text()
            self.assertFalse(legacy & {word for word in legacy if word in text}, deploy)


if __name__ == '__main__':
    unittest.main()
