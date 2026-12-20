"""ワークフロー設計 4.5 の DEV GCP WIF condition 更新スクリプトを、偽の gcloud で実際に動かしてテストする。

目的: Core（terraform-normal）と MyPage（mypage-foundation）の 2 つの provider について、委任の扱い
（keep / owner-only / delegated）の明示を求め、両方の読み取りと更新後の値の判定を最初の更新より前に済ませること、
判定できないとき（読み取りの失敗・途中までの出力・空の値・委任の痕跡を含む未知の値・MyPage の CLI が扱いを受け付けない・
MyPage の keep で foundation_trust.py が読み直した値がこのスクリプトの読んだ値と違う）は 1 件も更新しないこと、更新が途中で止まったら両方を読み直して状態を表示し非 0 で止まることを固定する。
MyPage の候補を出す foundation_trust.py（#1897）が入る前のツリーでは、どの扱いでも 1 件も更新せずに止まることを確かめる。
偽の gcloud は、MyPage の keep で foundation_trust.py 自身が行う読み取り（describe --format=json）にも同じ状態で答え、
最初の describe の直後に値を変えて、2 回の取得の間の変化も再現する。
使われる場面: CI Repository ワークフローの contracts 検査(.github/ci-validation/validate.sh が `unittest discover -p 'test_ci_*.py'` で実行)。
失敗したとき: CI Repository が失敗し、PRをマージできない。
"""
import importlib.util
import json
import os
from pathlib import Path
import subprocess
import sys
import tempfile
import unittest
from unittest.mock import patch

from test_ci_workflows import ROOT

POOLS = ('terraform-normal', 'mypage-foundation')
MODES = ('keep', 'owner-only', 'delegated')
COMMAND_LINE = "WIF_DELEGATION=keep python3 - <<'PY'"
# An owner condition from before the reviewed values, with no delegation marker.
STALE = "assertion.repository_id == '340900071' && assertion.actor_id == '54093651'"
# An unknown condition that carries the DEV-only caller's name.
MARKED = "assertion.workflow_ref == 'kani3camp/youtube-study-space/.github/workflows/terraform-dev.yml@refs/heads/dev'"

FAKE_GCLOUD = r'''
import json
import os
import sys

args = sys.argv[1:]
if args[:3] != ['iam', 'workload-identity-pools', 'providers'] or args[3] not in ('describe', 'update-oidc'):
    sys.exit(90)
verb, rest = args[3], args[4:]
flags = dict(arg.split('=', 1) for arg in rest if arg.startswith('--') and '=' in arg)
if rest[0] != 'github-actions' or flags.get('--project') != 'test-youtube-study-space' or flags.get('--location') != 'global':
    sys.exit(91)
pool = flags['--workload-identity-pool']
name = 'projects/48101442817/locations/global/workloadIdentityPools/' + pool + '/providers/github-actions'
path = os.environ['FAKE_STATE']
with open(path) as file:
    state = json.load(file)
faults = state['faults']
state['calls'].append([verb, pool])
code = 0
if verb == 'describe':
    if flags.get('--format') != 'json':
        sys.exit(92)
    updated = pool in state['updated']
    provider = {'name': name, 'state': 'ACTIVE', 'attributeCondition': state['conditions'][pool]}
    if updated and pool in faults.get('readback', {}):
        provider['attributeCondition'] = faults['readback'][pool]
    elif pool in faults.get('describe', {}):
        provider = faults['describe'][pool]  # a whole replacement response, e.g. without attributeCondition
    if pool in faults.get('describe_fail', []) or (updated and pool in faults.get('describe_fail_after_update', [])):
        print(json.dumps(provider)[:30])  # partial output before a failure
        code = 1
    else:
        print(json.dumps(provider))
    # Someone else changes the condition right after the first read of this pool.
    if pool in faults.get('change_after_first_describe', {}) and state['calls'].count(['describe', pool]) == 1:
        state['conditions'][pool] = faults['change_after_first_describe'][pool]
else:
    if '--quiet' not in rest:
        sys.exit(93)
    fault = faults.get('update', {}).get(pool)
    if fault != 'rejected':
        state['conditions'][pool] = flags['--attribute-condition']
        state['updated'].append(pool)
    code = 1 if fault in ('rejected', 'applied') else 0
with open(path, 'w') as file:
    json.dump(state, file)
sys.exit(code)
'''


def section_script():
    """The python body of the 4.5 bash block, exactly as the owner runs it."""
    text = (ROOT / 'docs/development/ci-cd-workflows.md').read_text()
    section = text[text.index('### 4.5 '):text.index('### 4.6 ')]
    block = section[section.index('```bash\n') + len('```bash\n'):]
    block = block[:block.index('\n```')]
    lines = block.splitlines()
    start = lines.index(COMMAND_LINE)
    end = lines.index('PY', start)
    return '\n'.join(lines[start + 1:end]) + '\n'


def load_core():
    path = ROOT / 'infra/gcp/scripts/bootstrap_normal_ops.py'
    spec = importlib.util.spec_from_file_location('bootstrap_normal_ops_wif_update', path)
    module = importlib.util.module_from_spec(spec)
    with patch.object(sys, 'path', [str(path.parent), *sys.path]):
        spec.loader.exec_module(module)
    return module


def load_mypage():
    path = ROOT / 'infra/mypage-platform/scripts/foundation_contract.py'
    spec = importlib.util.spec_from_file_location('foundation_contract_wif_update', path)
    module = importlib.util.module_from_spec(spec)
    with patch.dict(os.environ, {'MYPAGE_TARGET': 'development'}):
        spec.loader.exec_module(module)
    return module


class DevWifConditionUpdateTest(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        cls.script = section_script()
        core = load_core()
        mypage = load_mypage()
        cls.explicit = (ROOT / 'infra/mypage-platform/scripts/foundation_trust.py').exists()
        cls.values = {'terraform-normal': dict(core.CONDITIONS)}
        if cls.explicit:
            cls.values['mypage-foundation'] = mypage.provider_conditions()
        else:
            cls.values['mypage-foundation'] = {'owner-only': mypage.provider_condition()}

    def setUp(self):
        self.directory = tempfile.TemporaryDirectory()
        self.addCleanup(self.directory.cleanup)
        base = Path(self.directory.name)
        bin_dir = base / 'bin'
        bin_dir.mkdir()
        fake = bin_dir / 'gcloud'
        fake.write_text('#!' + sys.executable + '\n' + FAKE_GCLOUD)
        fake.chmod(0o755)
        self.state_path = base / 'state.json'
        self.path = str(bin_dir) + os.pathsep + os.defpath

    def need_explicit(self):
        if not self.explicit:
            self.skipTest('this tree has no MyPage foundation_trust.py (before #1897)')

    def value(self, pool, mode):
        return self.values[pool][mode]

    def run_script(self, mode, conditions, **faults):
        self.state_path.write_text(json.dumps({'conditions': dict(conditions), 'faults': faults,
                                               'calls': [], 'updated': []}))
        env = {'PATH': self.path, 'PYTHONDONTWRITEBYTECODE': '1', 'FAKE_STATE': str(self.state_path)}
        if mode is not None:
            env['WIF_DELEGATION'] = mode
        result = subprocess.run([sys.executable, '-'], input=self.script, cwd=ROOT, capture_output=True, text=True, env=env)
        state = json.loads(self.state_path.read_text())
        return result, state

    def updates(self, state):
        return [pool for verb, pool in state['calls'] if verb == 'update-oidc']

    def assert_nothing_updated(self, result, state):
        self.assertNotEqual(result.returncode, 0, result.stdout)
        self.assertEqual(self.updates(state), [])
        self.assertIn('nothing was updated', result.stderr)
        self.assertNotIn('PASS', result.stdout)

    def test_the_documented_command_names_the_mode_explicitly(self):
        self.assertIn(COMMAND_LINE, (ROOT / 'docs/development/ci-cd-workflows.md').read_text())
        self.assertIn("os.environ.get('WIF_DELEGATION')", self.script)
        self.assertNotIn('CORE_DELEGATION', (ROOT / 'docs/development/ci-cd-workflows.md').read_text())

    def test_a_missing_or_unknown_mode_reads_and_updates_nothing(self):
        conditions = {pool: self.value(pool, 'owner-only') for pool in POOLS}
        for mode in (None, '', 'KEEP', 'owner_only', 'delegate'):
            with self.subTest(mode=mode):
                result, state = self.run_script(mode, conditions)
                self.assert_nothing_updated(result, state)
                self.assertEqual(state['calls'], [])

    def test_before_explicit_mypage_modes_every_mode_updates_nothing(self):
        if self.explicit:
            self.skipTest('this tree has the MyPage foundation_trust.py (#1897)')
        conditions = {'terraform-normal': STALE, 'mypage-foundation': self.value('mypage-foundation', 'owner-only')}
        for mode in MODES:
            with self.subTest(mode=mode):
                self.assert_nothing_updated(*self.run_script(mode, conditions))

    def test_keep_preserves_each_providers_delegation_and_only_rewrites_what_differs(self):
        self.need_explicit()
        cases = (
            ({'terraform-normal': 'owner-only', 'mypage-foundation': 'owner-only'}, [], 'absent', 'absent'),
            ({'terraform-normal': STALE, 'mypage-foundation': STALE}, list(POOLS), 'absent', 'absent'),
            ({'terraform-normal': 'delegated', 'mypage-foundation': 'owner-only'}, [], 'present', 'absent'),
            ({'terraform-normal': 'owner-only', 'mypage-foundation': 'delegated'}, [], 'absent', 'present'),
            ({'terraform-normal': STALE, 'mypage-foundation': 'delegated'}, ['terraform-normal'], 'absent', 'present'),
        )
        for current, updated, core_caller, mypage_caller in cases:
            conditions = {pool: self.values[pool].get(value, value) for pool, value in current.items()}
            with self.subTest(current=current):
                result, state = self.run_script('keep', conditions)
                self.assertEqual(result.returncode, 0, result.stderr)
                self.assertEqual(self.updates(state), updated)
                for pool, caller in zip(POOLS, (core_caller, mypage_caller)):
                    want = self.value(pool, 'delegated' if caller == 'present' else 'owner-only')
                    self.assertEqual(state['conditions'][pool], want)
                    self.assertIn(pool + ': condition readback PASS', result.stdout)
                    self.assertIn(pool + ': condition readback PASS' + ('' if pool in updated else ' (unchanged)')
                                  + '; dev_caller=' + caller, result.stdout)

    def test_explicit_modes_set_both_providers(self):
        self.need_explicit()
        for mode, start, caller in (('delegated', 'owner-only', 'present'), ('owner-only', 'delegated', 'absent'),
                                    ('owner-only', MARKED, 'absent'), ('delegated', MARKED, 'present')):
            conditions = {pool: self.values[pool].get(start, start) for pool in POOLS}
            with self.subTest(mode=mode, start=start[:20]):
                result, state = self.run_script(mode, conditions)
                self.assertEqual(result.returncode, 0, result.stderr)
                self.assertEqual(self.updates(state), list(POOLS))
                for pool in POOLS:
                    self.assertEqual(state['conditions'][pool], self.value(pool, mode))
                    self.assertIn(pool + ': condition readback PASS; dev_caller=' + caller, result.stdout)

    def test_any_undecidable_provider_stops_before_the_first_update(self):
        self.need_explicit()
        owner = {pool: self.value(pool, 'owner-only') for pool in POOLS}
        cases = (
            # keep cannot tell whether an unknown marked condition is delegated: neither provider changes,
            # even though the other one (read first or second) would need an update.
            ('keep', {'terraform-normal': STALE, 'mypage-foundation': MARKED}, {}),
            ('keep', {'terraform-normal': MARKED, 'mypage-foundation': STALE}, {}),
            # A failed read, even with partial output, or an empty read is never used.
            ('delegated', owner, {'describe_fail': ['mypage-foundation']}),
            ('delegated', owner, {'describe_fail': ['terraform-normal']}),
            # An existing provider whose condition is missing, null or blank is a failed read, never uncreated.
            ('delegated', owner, {'describe': {'mypage-foundation': {'name': 'x', 'state': 'ACTIVE'}}}),
            ('keep', {'terraform-normal': STALE, 'mypage-foundation': STALE},
             {'describe': {'mypage-foundation': {'name': 'x', 'state': 'ACTIVE', 'attributeCondition': ' '}}}),
            ('keep', {'terraform-normal': STALE, 'mypage-foundation': STALE},
             {'describe': {'terraform-normal': {'name': 'x', 'state': 'ACTIVE', 'attributeCondition': None}}}),
            ('owner-only', owner, {'describe': {'terraform-normal': {}}}),
            ('owner-only', owner, {'describe': {'terraform-normal': []}}),
        )
        for mode, conditions, faults in cases:
            with self.subTest(mode=mode, faults=faults, conditions=sorted(conditions.values())[0][:20]):
                result, state = self.run_script(mode, conditions, **faults)
                self.assert_nothing_updated(result, state)
                self.assertEqual(state['conditions'], conditions)

    def test_keep_never_decides_mypage_from_a_second_read_that_differs(self):
        self.need_explicit()
        # Each change between this script's read and foundation_trust.py's read would make a candidate that differs
        # from the value read here: adding a delegation, removing one, or dropping an unknown marked condition.
        # Core is stale and would need an update too, so nothing at all may be written.
        mypage = self.values['mypage-foundation']
        for first, second in ((mypage['owner-only'], mypage['delegated']), (mypage['delegated'], mypage['owner-only']),
                              (MARKED, mypage['owner-only'])):
            conditions = {'terraform-normal': STALE, 'mypage-foundation': first}
            with self.subTest(first=first[-24:], second=second[-24:]):
                result, state = self.run_script('keep', conditions,
                                                change_after_first_describe={'mypage-foundation': second})
                self.assert_nothing_updated(result, state)
                self.assertIn('WIF condition not decided (CalledProcessError)', result.stderr)
                self.assertEqual(state['conditions'], {'terraform-normal': STALE, 'mypage-foundation': second})
                self.assertEqual(state['calls'].count(['describe', 'mypage-foundation']), 2)
        # An unchanged second read still lets keep repair the stale Core value and keep MyPage as it is.
        for current, caller in (('owner-only', 'absent'), ('delegated', 'present')):
            conditions = {'terraform-normal': STALE, 'mypage-foundation': mypage[current]}
            with self.subTest(unchanged=current):
                result, state = self.run_script('keep', conditions,
                                                change_after_first_describe={'mypage-foundation': mypage[current]})
                self.assertEqual(result.returncode, 0, result.stderr)
                self.assertEqual(self.updates(state), ['terraform-normal'])
                self.assertIn('mypage-foundation: condition readback PASS (unchanged); dev_caller=' + caller, result.stdout)

    def test_a_failed_second_update_reports_both_providers_and_a_rerun_completes(self):
        self.need_explicit()
        owner = {pool: self.value(pool, 'owner-only') for pool in POOLS}
        result, state = self.run_script('delegated', owner, update={'mypage-foundation': 'rejected'})
        self.assertNotEqual(result.returncode, 0)
        self.assertEqual(self.updates(state), list(POOLS))
        self.assertIn('terraform-normal: condition readback PASS; dev_caller=present', result.stdout)
        self.assertNotIn('mypage-foundation: condition readback PASS', result.stdout)
        self.assertIn('stopped at mypage-foundation (CalledProcessError)', result.stderr)
        self.assertIn('terraform-normal: now=planned; dev_caller=present', result.stderr)
        self.assertIn('mypage-foundation: now=before; dev_caller=absent', result.stderr)
        self.assertIn('4.5「途中で止まったとき」', result.stderr)
        # Re-running the same mode from the partial state updates only what is left.
        partial = state['conditions']
        result, state = self.run_script('delegated', partial)
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertEqual(self.updates(state), ['mypage-foundation'])
        self.assertIn('terraform-normal: condition readback PASS (unchanged); dev_caller=present', result.stdout)
        # Abandoning the enablement returns both to the owner-only values they had before.
        result, state = self.run_script('owner-only', partial)
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertEqual(state['conditions'], owner)

    def test_an_update_that_fails_after_applying_or_reads_back_wrong_is_classified_by_rereading(self):
        self.need_explicit()
        delegated = {pool: self.value(pool, 'delegated') for pool in POOLS}
        cases = (
            ({'update': {'mypage-foundation': 'applied'}}, 'CalledProcessError', 'now=planned; dev_caller=absent'),
            ({'readback': {'mypage-foundation': STALE}}, 'readback mismatch', 'now=other; dev_caller=unknown'),
            ({'describe_fail_after_update': ['mypage-foundation']}, 'CalledProcessError', 'now=unreadable; dev_caller=unknown'),
        )
        for faults, reason, mypage_state in cases:
            with self.subTest(faults=faults):
                result, state = self.run_script('owner-only', delegated, **faults)
                self.assertNotEqual(result.returncode, 0)
                self.assertIn('stopped at mypage-foundation (' + reason + ')', result.stderr)
                self.assertIn('terraform-normal: now=planned; dev_caller=absent', result.stderr)
                self.assertIn('mypage-foundation: ' + mypage_state, result.stderr)
                self.assertNotIn('mypage-foundation: condition readback PASS', result.stdout)

    def test_a_failed_first_update_stops_before_the_second(self):
        self.need_explicit()
        owner = {pool: self.value(pool, 'owner-only') for pool in POOLS}
        result, state = self.run_script('delegated', owner, update={'terraform-normal': 'rejected'})
        self.assertNotEqual(result.returncode, 0)
        self.assertEqual(self.updates(state), ['terraform-normal'])
        self.assertEqual(state['conditions'], owner)
        self.assertIn('terraform-normal: now=before; dev_caller=absent', result.stderr)
        self.assertIn('mypage-foundation: now=before; dev_caller=absent', result.stderr)


if __name__ == '__main__':
    unittest.main()
