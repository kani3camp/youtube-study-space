"""MyPage基盤の trust の候補を作る foundation_trust.py を、文書のコマンドのまま偽の gcloud / aws で動かしてテストする。

目的: 取得の失敗・空・空白・不正な出力・部分的な出力のあとの失敗を未作成と取り違え、有効な委任を外すオーナーだけの値を
成功として出す不具合と、初期構築の不存在を権限エラー・不完全な一覧・途中まで値を返した失敗から推測する不具合、
呼び出し元（workflow 設計 4.5）が先に読んだ condition と別の取得の値から候補を作る不具合を検出する。
使われる場面: infra/mypage-platform/scripts/check-local.sh の `unittest discover`。CI GCP Terraform の terraform-tests(validate.sh 経由)。
失敗したとき: CI GCP Terraform が失敗し、PRをマージできない。
なくした場合: 復旧や初期構築の手順が、読み取りに失敗したときにも候補を出すようになっても、自動では検出されない。
"""
import json
import os
from pathlib import Path
import re
import subprocess
import sys
import tempfile
import unittest

ROOT = Path(__file__).resolve().parents[3]
SCRIPTS = ROOT / 'infra/mypage-platform/scripts'
sys.path.insert(0, str(SCRIPTS))
import foundation_contract as c
import foundation_trust as t

ACCOUNT = '123456789012'
README = ROOT / 'infra/mypage-platform/README.md'
COMMAND = 'MYPAGE_TARGET=development python3 infra/mypage-platform/scripts/foundation_trust.py '
# 偽のクラウドの CLI。規則（tool と、argv にすべて含まれる語）の最初の一致の応答を返し、呼び出しを記録する。
FAKE = '''import json, os, sys
tool = os.path.basename(sys.argv[0])
with open(os.environ['FAKE_CLOUD_LOG'], 'a') as log:
    log.write(json.dumps([tool, *sys.argv[1:]]) + '\\n')
for rule in json.load(open(os.environ['FAKE_CLOUD_SPEC'])):
    if rule['tool'] == tool and all(word in sys.argv[1:] for word in rule['match']):
        sys.stdout.write(rule.get('stdout', ''))
        sys.stderr.write(rule.get('stderr', ''))
        sys.exit(rule.get('rc', 0))
sys.stderr.write('unexpected call\\n')
sys.exit(99)
'''
WRITES = {'update-oidc', 'create-oidc', 'create', 'update', 'delete', 'update-assume-role-policy', 'create-role'}


def documented_commands():
    """README の bash ブロックにある foundation_trust.py の行（アカウント ID を差し替えたもの）。"""
    blocks = re.findall(r'```bash\n(.*?)```', README.read_text(), re.S)
    lines = [line.strip() for block in blocks for line in block.splitlines()]
    return {line.removeprefix(COMMAND): line.replace('<AWS アカウント ID>', ACCOUNT)
            for line in lines if line.startswith(COMMAND)}


def provider(condition, **override):
    value = {'name': t.provider_name(), 'state': 'ACTIVE', 'attributeCondition': condition,
             'attributeMapping': {'google.subject': 'assertion.sub'}} | override
    return {key: item for key, item in value.items() if item is not None}


def role(kind, document, account=ACCOUNT):
    name = t.role_name(kind)
    return {'Role': {'Path': '/', 'RoleName': name, 'RoleId': 'AROAEXAMPLE', 'Arn': f'arn:aws:iam::{account}:role/{name}',
                     'AssumeRolePolicyDocument': document}}


def reply(value=None, rc=0, stderr='', raw=None):
    return {'stdout': raw if raw is not None else ('' if value is None else json.dumps(value)), 'rc': rc, 'stderr': stderr}


GCP_DESCRIBE = ['providers', 'describe', 'github-actions', '--workload-identity-pool=mypage-foundation',
                '--project=test-youtube-study-space', '--location=global', '--format=json']
GCP_PROVIDERS = ['providers', 'list', '--workload-identity-pool=mypage-foundation', '--show-deleted', '--format=json']
GCP_POOLS = ['workload-identity-pools', 'list', '--show-deleted', '--format=json']
NOT_FOUND = 'ERROR: (gcloud.iam.workload-identity-pools.providers.describe) NOT_FOUND: Requested entity was not found.\n'
DENIED = 'ERROR: (gcloud.iam.workload-identity-pools.providers.describe) PERMISSION_DENIED: Permission denied.\n'
NO_ROLE = 'An error occurred (NoSuchEntity) when calling the GetRole operation: The role cannot be found.\n'
AWS_DENIED = 'An error occurred (AccessDenied) when calling the GetRole operation: not authorized.\n'


class FoundationTrustTest(unittest.TestCase):
    def setUp(self):
        self.work = tempfile.TemporaryDirectory()
        self.addCleanup(self.work.cleanup)
        directory = Path(self.work.name)
        for tool in ('gcloud', 'aws'):
            path = directory / 'bin' / tool
            path.parent.mkdir(exist_ok=True)
            path.write_text('#!' + sys.executable + '\n' + FAKE)
            path.chmod(0o755)
        self.spec, self.log = directory / 'spec.json', directory / 'calls.log'
        self.commands = documented_commands()

    def run_command(self, key, rules, *, path=None):
        """README の行をそのまま bash で実行する（リポジトリルート、偽の gcloud / aws を PATH の先頭に置く）。"""
        self.spec.write_text(json.dumps(rules))
        self.log.write_text('')
        env = os.environ | {'FAKE_CLOUD_SPEC': str(self.spec), 'FAKE_CLOUD_LOG': str(self.log),
                            'PATH': path if path is not None else str(Path(self.work.name) / 'bin') + os.pathsep + os.environ['PATH']}
        result = subprocess.run(['bash', '-c', self.commands[key]], cwd=ROOT, env=env, capture_output=True, text=True, timeout=60)
        calls = [json.loads(line) for line in self.log.read_text().splitlines()]
        # The helper only reads: no call may create, update or delete anything.
        self.assertFalse([call for call in calls if WRITES & set(call[1:])], calls)
        return result, calls

    def assert_stops(self, key, rules, check=None):
        result, calls = self.run_command(key, rules)
        self.assertEqual(result.returncode, 1, result.stderr)
        self.assertEqual(result.stdout, '')
        if check:
            self.assertIn('foundation-trust: ' + check, result.stderr)
        return calls

    def assert_prints(self, key, rules, expected):
        result, calls = self.run_command(key, rules)
        self.assertEqual(result.returncode, 0, result.stderr)
        if isinstance(expected, str):
            self.assertEqual(result.stdout, expected + '\n')
        else:
            self.assertEqual(json.loads(result.stdout), expected)
        return calls

    def test_readme_lists_every_read_and_initial_command_without_a_pipe(self):
        expected = {'provider-condition keep', 'trust-policy <AWS アカウント ID> plan keep',
                    'trust-policy <AWS アカウント ID> apply keep', 'provider-condition initial',
                    'trust-policy <AWS アカウント ID> plan initial', 'trust-policy <AWS アカウント ID> apply initial'}
        self.assertLessEqual(expected, set(self.commands))
        for line in self.commands.values():
            self.assertNotIn('|', line)
            self.assertNotIn('<', line)

    def test_keep_prints_only_after_a_successful_read_of_the_provider(self):
        gcp = c.provider_conditions()
        legacy = gcp['owner-only'].replace('assertion.run_attempt == "1"', 'assertion.run_attempt == "2"')
        for current, expected in ((gcp['owner-only'], gcp['owner-only']), (gcp['delegated'], gcp['delegated']),
                                  (legacy, gcp['owner-only'])):
            with self.subTest(current=current[-30:]):
                calls = self.assert_prints('provider-condition keep',
                                           [{'tool': 'gcloud', 'match': GCP_DESCRIBE, **reply(provider(current))}], expected)
                self.assertEqual(len(calls), 1)
        full = json.dumps(provider(gcp['delegated']))
        failures = {
            # An enabled delegation behind a failed read: the reviewed pipe printed the owner-only value here.
            'exit 42, nothing printed': (reply(rc=42, stderr='ERROR: transient\n'), 'trust-read-command'),
            'exit 42 after the full value': (reply(raw=full, rc=42), 'trust-read-command'),
            'exit 42 after part of the value': (reply(raw=full[:len(full) // 2], rc=42), 'trust-read-command'),
            'exit 0, part of the value': (reply(raw=full[:len(full) // 2]), 'trust-read-output'),
            'exit 0, empty': (reply(raw=''), 'trust-read-output'),
            'exit 0, blank': (reply(raw=' \n\t\n'), 'trust-read-output'),
            'exit 0, not JSON': (reply(raw=gcp['delegated']), 'trust-read-output'),
            'not found': (reply(rc=1, stderr=NOT_FOUND), 'trust-read-command'),
            'permission denied': (reply(rc=1, stderr=DENIED), 'trust-read-command'),
            'empty condition': (reply(provider('')), 'delegation-current-empty'),
            'blank condition': (reply(provider('  \n')), 'delegation-current-empty'),
            'no condition': (reply(provider(None)), 'delegation-current-empty'),
            'condition not a string': (reply(provider(['x'])), 'delegation-current-empty'),
            'deleted provider': (reply(provider(gcp['delegated'], state='DELETED')), 'trust-read-provider'),
            'no state': (reply(provider(gcp['delegated'], state=None)), 'trust-read-provider'),
            'other provider': (reply(provider(gcp['delegated'], name=t.pool_name() + '/providers/other')), 'trust-read-provider'),
            'a list': (reply([provider(gcp['delegated'])]), 'trust-read-provider'),
            'unknown delegation': (reply(provider(gcp['owner-only'] + ' || (assertion.actor == "chee-su")')), 'delegation-unknown'),
        }
        for name, (response, check) in failures.items():
            with self.subTest(name):
                self.assert_stops('provider-condition keep', [{'tool': 'gcloud', 'match': GCP_DESCRIBE, **response}], check)

    def run_expect(self, args, rules, stdin):
        """workflow 設計 4.5 と同じく、先に読んだ condition を標準入力で渡して foundation_trust.py を実行する。"""
        self.spec.write_text(json.dumps(rules))
        self.log.write_text('')
        env = os.environ | {'MYPAGE_TARGET': 'development', 'FAKE_CLOUD_SPEC': str(self.spec), 'FAKE_CLOUD_LOG': str(self.log),
                            'PATH': str(Path(self.work.name) / 'bin') + os.pathsep + os.environ['PATH']}
        result = subprocess.run([sys.executable, str(SCRIPTS / 'foundation_trust.py'), *args], cwd=ROOT, env=env,
                                input=stdin, capture_output=True, text=True, timeout=60)
        calls = [json.loads(line) for line in self.log.read_text().splitlines()]
        self.assertFalse([call for call in calls if WRITES & set(call[1:])], calls)
        return result, calls

    def test_keep_with_an_expected_condition_decides_only_from_an_identical_read(self):
        gcp = c.provider_conditions()
        legacy = gcp['owner-only'].replace('assertion.run_attempt == "1"', 'assertion.run_attempt == "2"')
        marked = gcp['owner-only'] + ' || (assertion.actor == "chee-su")'
        args = ['provider-condition', 'keep', t.EXPECT_CURRENT]

        def describe(condition):
            return [{'tool': 'gcloud', 'match': GCP_DESCRIBE, **reply(provider(condition))}]
        # The same value read twice: the candidate keeps that value's delegation.
        for current, expected in ((gcp['owner-only'], gcp['owner-only']), (gcp['delegated'], gcp['delegated']),
                                  (legacy, gcp['owner-only'])):
            with self.subTest(current=current[-30:]):
                result, calls = self.run_expect(args, describe(current), current)
                self.assertEqual((result.returncode, result.stdout), (0, expected + '\n'), result.stderr)
                self.assertEqual(len(calls), 1)
        # The caller decided from one value, this read returned another: neither candidate is printed.
        # Each of these would otherwise be a valid keep candidate that changes the delegation behind the caller's back.
        for name, (caller, current) in {
                'owner-only, then delegated': (gcp['owner-only'], gcp['delegated']),
                'delegated, then owner-only': (gcp['delegated'], gcp['owner-only']),
                'unknown with a delegation marker, then owner-only': (marked, gcp['owner-only']),
                'owner-only, then an old owner value': (gcp['owner-only'], legacy),
                'a trailing newline': (gcp['owner-only'] + '\n', gcp['owner-only']),
                'surrounding blanks': (' ' + gcp['owner-only'], gcp['owner-only'])}.items():
            with self.subTest(name):
                result, calls = self.run_expect(args, describe(current), caller)
                self.assertEqual((result.returncode, result.stdout), (1, ''))
                self.assertIn('foundation-trust: trust-read-changed', result.stderr)
                self.assertEqual(len(calls), 1)
        # A failed read still stops on its own, even when the expected value would match.
        result, _ = self.run_expect(args, [{'tool': 'gcloud', 'match': GCP_DESCRIBE,
                                            **reply(raw=json.dumps(provider(gcp['owner-only'])), rc=42)}], gcp['owner-only'])
        self.assertEqual((result.returncode, result.stdout), (1, ''))
        self.assertIn('foundation-trust: trust-read-command', result.stderr)
        # No expected value, or the flag outside provider-condition keep: nothing is read and nothing is printed.
        for flagged, stdin, check in (
                (args, '', 'trust-expected-current'),
                (args, ' \n', 'trust-expected-current'),
                (['provider-condition', 'owner-only', t.EXPECT_CURRENT], gcp['owner-only'], 'foundation-trust-command'),
                (['provider-condition', 'delegated', t.EXPECT_CURRENT], gcp['owner-only'], 'foundation-trust-command'),
                (['provider-condition', 'initial', t.EXPECT_CURRENT], gcp['owner-only'], 'foundation-trust-command'),
                (['provider-condition', 'keep', '--expect-current'], gcp['owner-only'], 'foundation-trust-command'),
                (['trust-policy', ACCOUNT, 'plan', 'keep', t.EXPECT_CURRENT], '{}', 'foundation-trust-command')):
            with self.subTest(args=flagged, stdin=stdin):
                result, calls = self.run_expect(flagged, describe(gcp['owner-only']), stdin)
                self.assertEqual((result.returncode, result.stdout), (1, ''))
                self.assertIn('foundation-trust: ' + check, result.stderr)
                self.assertEqual(calls, [])

    def test_keep_prints_only_after_a_successful_read_of_the_role(self):
        for kind in ('plan', 'apply'):
            key = f'trust-policy <AWS アカウント ID> {kind} keep'
            match = ['iam', 'get-role', '--role-name', t.role_name(kind), '--output', 'json']
            trust = c.trust_policies(ACCOUNT, kind)
            for current in ('owner-only', 'delegated'):
                with self.subTest(kind=kind, current=current):
                    self.assert_prints(key, [{'tool': 'aws', 'match': match, **reply(role(kind, trust[current]))}], trust[current])
            full = json.dumps(role(kind, trust['delegated']))
            statements = dict(trust['delegated'], Statement=[])
            failures = {
                'exit 42, nothing printed': (reply(rc=42), 'trust-read-command'),
                'exit 42 after the full value': (reply(raw=full, rc=42), 'trust-read-command'),
                'exit 254 after part of the value': (reply(raw=full[:200], rc=254), 'trust-read-command'),
                'exit 0, part of the value': (reply(raw=full[:200]), 'trust-read-output'),
                'exit 0, empty': (reply(raw=''), 'trust-read-output'),
                'exit 0, blank': (reply(raw='  \n'), 'trust-read-output'),
                'no such role': (reply(rc=254, stderr=NO_ROLE), 'trust-read-command'),
                'access denied': (reply(rc=254, stderr=AWS_DENIED), 'trust-read-command'),
                'only the policy document': (reply(trust['delegated']), 'trust-read-role'),
                'other account': (reply(role(kind, trust['delegated'], account='210987654321')), 'trust-read-role'),
                'empty document': (reply(role(kind, {})), 'delegation-current-empty'),
                'no statement': (reply(role(kind, statements)), 'delegation-current-empty'),
                'document as text': (reply(role(kind, json.dumps(trust['delegated']))), 'delegation-current-empty'),
            }
            for name, (response, check) in failures.items():
                with self.subTest(kind=kind, failure=name):
                    self.assert_stops(key, [{'tool': 'aws', 'match': match, **response}], check)

    def test_initial_needs_a_definite_absence_confirmed_by_a_complete_list(self):
        owner = c.provider_conditions()['owner-only']
        missing = {'tool': 'gcloud', 'match': GCP_DESCRIBE, **reply(rc=1, stderr=NOT_FOUND)}
        other = {'name': t.pool_name() + '/providers/other', 'state': 'ACTIVE'}
        pools_prefix = 'projects/' + c.PROJECT_NUMBER + '/locations/global/workloadIdentityPools/'
        # Not yet created: the provider (or the pool too) is absent from the list including deleted ones.
        calls = self.assert_prints('provider-condition initial',
                                   [missing, {'tool': 'gcloud', 'match': GCP_PROVIDERS, **reply([other])}], owner)
        self.assertEqual([call[4] for call in calls], ['describe', 'list'])
        self.assert_prints('provider-condition initial',
                           [missing, {'tool': 'gcloud', 'match': GCP_PROVIDERS, **reply(rc=1, stderr=NOT_FOUND)},
                            {'tool': 'gcloud', 'match': GCP_POOLS, **reply([{'name': pools_prefix + 'other'}])}], owner)
        failures = {
            'provider exists': [{'tool': 'gcloud', 'match': GCP_DESCRIBE, **reply(provider(owner))}],
            'describe denied': [{'tool': 'gcloud', 'match': GCP_DESCRIBE, **reply(rc=1, stderr=DENIED)}],
            # Denied wins over not found even when the list would confirm the absence.
            'describe not found and denied': [{'tool': 'gcloud', 'match': GCP_DESCRIBE, **reply(rc=1, stderr=NOT_FOUND + DENIED)},
                                              {'tool': 'gcloud', 'match': GCP_PROVIDERS, **reply([])}],
            'describe fails otherwise': [{'tool': 'gcloud', 'match': GCP_DESCRIBE, **reply(rc=42)}],
            # A failure after part of a value is never an absence, even with the not-found marker and a confirming list.
            'describe not found after part of a value': [
                {'tool': 'gcloud', 'match': GCP_DESCRIBE, **reply(raw='{"name": "' + t.provider_name(), rc=1, stderr=NOT_FOUND)},
                {'tool': 'gcloud', 'match': GCP_PROVIDERS, **reply([other])}],
            'describe not found after a blank line': [
                {'tool': 'gcloud', 'match': GCP_DESCRIBE, **reply(raw='\n', rc=1, stderr=NOT_FOUND)},
                {'tool': 'gcloud', 'match': GCP_PROVIDERS, **reply([other])}],
            'provider list not found after part of it': [
                missing, {'tool': 'gcloud', 'match': GCP_PROVIDERS, **reply(raw='[{"name": ', rc=1, stderr=NOT_FOUND)},
                {'tool': 'gcloud', 'match': GCP_POOLS, **reply([{'name': pools_prefix + 'other'}])}],
            'list denied': [missing, {'tool': 'gcloud', 'match': GCP_PROVIDERS, **reply(rc=1, stderr=DENIED)}],
            'list fails after part of it': [missing, {'tool': 'gcloud', 'match': GCP_PROVIDERS, **reply(raw='[{"name": ', rc=42)}],
            'list is part of it': [missing, {'tool': 'gcloud', 'match': GCP_PROVIDERS, **reply(raw='[{"name": ')}],
            'list empty output': [missing, {'tool': 'gcloud', 'match': GCP_PROVIDERS, **reply(raw='')}],
            'list shows it': [missing, {'tool': 'gcloud', 'match': GCP_PROVIDERS, **reply([other, provider(owner)])}],
            'list shows it deleted': [missing, {'tool': 'gcloud', 'match': GCP_PROVIDERS,
                                                **reply([provider(owner, state='DELETED')])}],
            'list not a list': [missing, {'tool': 'gcloud', 'match': GCP_PROVIDERS, **reply({'providers': []})}],
            'list item without a name': [missing, {'tool': 'gcloud', 'match': GCP_PROVIDERS, **reply([{'state': 'ACTIVE'}])}],
            'list of another pool': [missing, {'tool': 'gcloud', 'match': GCP_PROVIDERS,
                                               **reply([{'name': pools_prefix + 'x/providers/github-actions'}])}],
            'pool list denied': [missing, {'tool': 'gcloud', 'match': GCP_PROVIDERS, **reply(rc=1, stderr=NOT_FOUND)},
                                 {'tool': 'gcloud', 'match': GCP_POOLS, **reply(rc=1, stderr=DENIED)}],
            'pool list shows the pool': [missing, {'tool': 'gcloud', 'match': GCP_PROVIDERS, **reply(rc=1, stderr=NOT_FOUND)},
                                         {'tool': 'gcloud', 'match': GCP_POOLS, **reply([{'name': t.pool_name()}])}],
            'pool list of another project': [missing, {'tool': 'gcloud', 'match': GCP_PROVIDERS, **reply(rc=1, stderr=NOT_FOUND)},
                                             {'tool': 'gcloud', 'match': GCP_POOLS,
                                              **reply([{'name': 'projects/1/locations/global/workloadIdentityPools/x'}])}],
        }
        for name, rules in failures.items():
            with self.subTest(name):
                self.assert_stops('provider-condition initial', rules)

    def test_initial_role_needs_the_account_a_definite_absence_and_a_complete_list(self):
        for kind in ('plan', 'apply'):
            key = f'trust-policy <AWS アカウント ID> {kind} initial'
            name = t.role_name(kind)
            identity = {'tool': 'aws', 'match': ['sts', 'get-caller-identity', '--output', 'json'],
                        **reply({'UserId': 'AIDA', 'Account': ACCOUNT, 'Arn': f'arn:aws:iam::{ACCOUNT}:user/owner'})}
            missing = {'tool': 'aws', 'match': ['iam', 'get-role', '--role-name', name], **reply(rc=254, stderr=NO_ROLE)}
            listed = {'Roles': [{'RoleName': 'youtube-study-space-other', 'Arn': 'x'}]}
            roles = ['iam', 'list-roles', '--output', 'json']
            calls = self.assert_prints(key, [identity, missing, {'tool': 'aws', 'match': roles, **reply(listed)}],
                                       c.trust_policies(ACCOUNT, kind)['owner-only'])
            self.assertEqual([call[1:3] for call in calls], [['sts', 'get-caller-identity'], ['iam', 'get-role'], ['iam', 'list-roles']])
            failures = {
                # Each check stops on its own: the later reads would confirm the absence.
                'other account': [dict(identity, **reply({'Account': '210987654321'})), missing,
                                  {'tool': 'aws', 'match': roles, **reply(listed)}],
                'identity fails': [dict(identity, **reply(rc=255))],
                'role exists': [identity, dict(missing, **reply(role(kind, c.trust_policies(ACCOUNT, kind)['owner-only'])))],
                'get-role denied': [identity, dict(missing, **reply(rc=254, stderr=AWS_DENIED))],
                'get-role not found and denied': [identity, dict(missing, **reply(rc=254, stderr=NO_ROLE + AWS_DENIED)),
                                                  {'tool': 'aws', 'match': roles, **reply(listed)}],
                'get-role fails otherwise': [identity, dict(missing, **reply(rc=42))],
                'get-role not found after part of a value': [identity, dict(missing, **reply(raw='{"Role": {', rc=254, stderr=NO_ROLE)),
                                                             {'tool': 'aws', 'match': roles, **reply(listed)}],
                'list denied': [identity, missing, {'tool': 'aws', 'match': roles, **reply(rc=254, stderr=AWS_DENIED)}],
                'list fails after part of it': [identity, missing, {'tool': 'aws', 'match': roles, **reply(raw='{"Roles": [', rc=255)}],
                'list is part of it': [identity, missing, {'tool': 'aws', 'match': roles, **reply(raw='{"Roles": [')}],
                'list truncated': [identity, missing, {'tool': 'aws', 'match': roles, **reply(listed | {'IsTruncated': True})}],
                'list with a next token': [identity, missing, {'tool': 'aws', 'match': roles, **reply(listed | {'NextToken': 'n'})}],
                'list with a marker': [identity, missing, {'tool': 'aws', 'match': roles, **reply(listed | {'Marker': 'm'})}],
                'list shows it': [identity, missing, {'tool': 'aws', 'match': roles,
                                                      **reply({'Roles': [*listed['Roles'], {'RoleName': name}]})}],
                'list without roles': [identity, missing, {'tool': 'aws', 'match': roles, **reply({})}],
                'list item without a name': [identity, missing, {'tool': 'aws', 'match': roles, **reply({'Roles': [{}]})}],
            }
            for failure, rules in failures.items():
                with self.subTest(kind=kind, failure=failure):
                    self.assert_stops(key, rules)

    def test_explicit_modes_call_no_cloud_tool_and_production_has_no_delegation(self):
        def run(args, target='development', path=None):
            env = os.environ | {'MYPAGE_TARGET': target, 'FAKE_CLOUD_SPEC': str(self.spec), 'FAKE_CLOUD_LOG': str(self.log),
                                'PATH': path or str(Path(self.work.name) / 'bin') + os.pathsep + os.environ['PATH']}
            self.spec.write_text('[]')
            self.log.write_text('')
            return subprocess.run([sys.executable, 'foundation_trust.py', *args], cwd=SCRIPTS, env=env,
                                  capture_output=True, text=True, timeout=60)
        for mode, value in c.provider_conditions().items():
            result = run(['provider-condition', mode])
            self.assertEqual((result.returncode, result.stdout), (0, value + '\n'), result.stderr)
            self.assertEqual(self.log.read_text(), '')
        for kind in ('plan', 'apply'):
            for mode, value in c.trust_policies(ACCOUNT, kind).items():
                result = run(['trust-policy', ACCOUNT, kind, mode])
                self.assertEqual(json.loads(result.stdout), value)
                self.assertEqual(self.log.read_text(), '')
        # A missing tool, an unknown mode, a bad account or a missing mode print nothing.
        empty = Path(self.work.name) / 'empty'
        empty.mkdir()
        for args, check, path, target in (
                (['provider-condition', 'keep'], 'trust-read-tool', str(empty), 'development'),
                (['provider-condition', 'enable'], 'delegation-mode', None, 'development'),
                (['provider-condition'], 'foundation-trust-command', None, 'development'),
                (['trust-policy', ACCOUNT, 'plan'], 'foundation-trust-command', None, 'development'),
                (['trust-policy', '12345', 'plan', 'owner-only'], 'contract', None, 'development'),
                (['provider-condition', 'delegated'], 'delegation-mode', None, 'production'),
                (['trust-policy', ACCOUNT, 'apply', 'delegated'], 'delegation-mode', None, 'production')):
            with self.subTest(args=args, target=target):
                result = run(args, target=target, path=path)
                self.assertEqual((result.returncode, result.stdout), (1, ''))
                self.assertIn('foundation-trust: ' + check, result.stderr)
                self.assertEqual(self.log.read_text(), '')
        # Production keep reads the production names and keeps the owner-only value.
        script = ("import json, foundation_contract as c, foundation_trust as t; "
                  "print(json.dumps([t.provider_name(), t.role_name('plan'), c.provider_condition()]))")
        name, role_name, condition = json.loads(subprocess.run([sys.executable, '-c', script], cwd=SCRIPTS,
                                                               env=os.environ | {'MYPAGE_TARGET': 'production'},
                                                               capture_output=True, text=True, check=True).stdout)
        self.assertEqual((name.split('/')[1], role_name), ('906336399194', 'youtube-study-space-mypage-prod-plan'))
        self.spec.write_text(json.dumps([{'tool': 'gcloud', 'match': ['describe', '--project=youtube-study-space'],
                                          **reply(provider(condition, name=name))}]))
        env = os.environ | {'MYPAGE_TARGET': 'production', 'FAKE_CLOUD_SPEC': str(self.spec), 'FAKE_CLOUD_LOG': str(self.log),
                            'PATH': str(Path(self.work.name) / 'bin') + os.pathsep + os.environ['PATH']}
        result = subprocess.run([sys.executable, 'foundation_trust.py', 'provider-condition', 'keep'], cwd=SCRIPTS, env=env,
                                capture_output=True, text=True, timeout=60)
        self.assertEqual((result.returncode, result.stdout), (0, condition + '\n'), result.stderr)

    def test_docs_never_pipe_a_current_value_or_ask_for_a_dev_trust_without_a_mode(self):
        """README・配備文書・workflow 設計 1 / 4.3 / 4.4 の MyPage の trust の呼び出し（4.5 / 4.6 は Core の PR の範囲）。"""
        design = (ROOT / 'docs/development/ci-cd-workflows.md').read_text()
        sections = [design.split('\n## 2.')[0], design[design.index('### 4.3'):design.index('### 4.5')]]
        texts = {'README': README.read_text(), 'backend-ci': (ROOT / 'docs/mypage/release/backend-ci.md').read_text(),
                 'design': '\n'.join(sections)}
        for name, text in texts.items():
            text = text.replace('<AWS アカウント ID>', 'ACCOUNT').replace('<account>', 'ACCOUNT')
            with self.subTest(name):
                self.assertFalse('trust_policy()' in text, name)
                self.assertIsNone(re.search(r'\|\s*(MYPAGE_TARGET=\S+\s+)?python3?\s+\S*foundation_(contract|trust)\.py', text))
                for line in text.splitlines():
                    for match in re.finditer(r'foundation_(contract|trust)\.py`?\s+(provider-condition|trust-policy)\b([^`\n]*)', line):
                        script, command, rest = match.groups()
                        words = rest.split()
                        mode = (words[2:3] if command == 'trust-policy' else words[:1]) or [None]
                        if 'MYPAGE_TARGET=production' in line and script == 'contract' and mode == [None]:
                            continue  # Production has no delegation; foundation_contract.py prints owner-only.
                        allowed = {'owner-only', 'delegated'} if script == 'contract' else set(t.MODES)
                        self.assertIn(mode[0], allowed | {m + ',' for m in allowed}, line)


if __name__ == '__main__':
    unittest.main()
