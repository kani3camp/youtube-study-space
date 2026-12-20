"""Actions ポリシーの除外リストと、ツリーのワークフロー一覧との突き合わせの契約。"""
import importlib.util
import json
from pathlib import Path
import subprocess
import sys
import tempfile
import unittest

SCRIPT = Path(__file__).with_name('check_workflow_policy_registration.py')
spec = importlib.util.spec_from_file_location('workflow_policy', SCRIPT)
check = importlib.util.module_from_spec(spec)
spec.loader.exec_module(check)


def policy(exclude, **overrides):
    document = {'name': check.POLICY_NAME, 'enforcement': 'active',
                'conditions': {'workflow_path': {'exclude': exclude, 'include': []}}}
    document.update(overrides)
    return document


class WorkflowPolicyRegistrationTest(unittest.TestCase):
    def test_tree_workflows_are_listed_by_repository_relative_path(self):
        workflows = check.repository_workflows()
        self.assertIn('.github/workflows/ci.yml', workflows)
        self.assertTrue(all(path.startswith('.github/workflows/') for path in workflows))

    def test_unregistered_workflows_are_reported_and_extra_entries_are_informational(self):
        tree = ['.github/workflows/ci.yml', '.github/workflows/new.yml']
        unregistered, extra = check.compare(policy(['.github/workflows/ci.yml', '.github/workflows/main-only.yml']), tree)
        self.assertEqual(unregistered, ['.github/workflows/new.yml'])
        self.assertEqual(extra, ['.github/workflows/main-only.yml'])
        self.assertEqual(check.compare(policy(tree), tree), ([], []))

    def test_unexpected_policy_shapes_are_rejected_instead_of_passing(self):
        for document in (
            policy([], name='Restrict Terraform execution'),
            policy([], enforcement='disabled'),
            policy([], conditions={'workflow_path': {'exclude': [], 'include': ['.github/workflows/ci.yml']}}),
            policy([], conditions={}),
            policy([], conditions={'workflow_path': ['invalid']}),
            policy([{}]),
            [],
        ):
            with self.subTest(document=document), self.assertRaises(ValueError):
                check.compare(document, ['.github/workflows/ci.yml'])

    def test_cli_fails_when_a_tree_workflow_is_missing(self):
        workflows = check.repository_workflows()
        with tempfile.TemporaryDirectory() as tmp:
            path = Path(tmp) / 'policy.json'
            path.write_text(json.dumps(policy(workflows)))
            result = subprocess.run([sys.executable, str(SCRIPT), str(path)], capture_output=True, text=True)
            self.assertEqual(result.returncode, 0, result.stderr)
            path.write_text(json.dumps(policy(workflows[1:])))
            result = subprocess.run([sys.executable, str(SCRIPT), str(path)], capture_output=True, text=True)
            self.assertEqual(result.returncode, 1)
            self.assertIn(workflows[0], result.stderr)

    def test_cli_requires_exactly_the_intentionally_unregistered_paths(self):
        first, second, *registered = check.repository_workflows()
        command = [sys.executable, str(SCRIPT),
                   '--expect-unregistered', first, '--expect-unregistered', second]
        cases = (
            (registered, 0, 'All other workflows'),
            (registered[1:], 1, registered[0]),
            (registered + [first], 1, first),
        )
        for exclusions, status, message in cases:
            with self.subTest(status=status, message=message):
                result = subprocess.run(command, input=json.dumps(policy(exclusions)), capture_output=True, text=True)
                self.assertEqual(result.returncode, status, result.stderr)
                self.assertIn(message, result.stdout if status == 0 else result.stderr)
                self.assertNotIn('All workflows in this tree are registered', result.stdout)

    def test_empty_or_whitespace_exclusions_are_rejected_but_other_branch_paths_stay_informational(self):
        tree = ['.github/workflows/ci.yml']
        for bad in ('', ' ', '\t\n', ' .github/workflows/ci.yml', '.github/workflows/ci.yml '):
            with self.subTest(bad=bad), self.assertRaises(ValueError):
                check.compare(policy(tree + [bad]), tree)
        self.assertEqual(check.compare(policy(tree + ['.github/workflows/main-only.yml']), tree),
                         ([], ['.github/workflows/main-only.yml']))

    def test_cli_rejects_empty_or_whitespace_entries_instead_of_passing(self):
        workflows = check.repository_workflows()
        for bad in ('', '   '):
            with self.subTest(bad=bad):
                result = subprocess.run([sys.executable, str(SCRIPT)], input=json.dumps(policy(workflows + [bad])),
                                        capture_output=True, text=True)
                self.assertEqual(result.returncode, 2, result.stdout)
                self.assertIn('empty or whitespace-padded', result.stderr)
                self.assertNotIn('registered', result.stdout)
                result = subprocess.run([sys.executable, str(SCRIPT), '--expect-unregistered', bad],
                                        input=json.dumps(policy(workflows)), capture_output=True, text=True)
                self.assertEqual(result.returncode, 2, result.stdout)
                self.assertIn('--expect-unregistered', result.stderr)
        # A legitimate path used only on another branch keeps the check green (informational).
        result = subprocess.run([sys.executable, str(SCRIPT)],
                                input=json.dumps(policy(workflows + ['.github/workflows/main-only.yml'])),
                                capture_output=True, text=True)
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertIn('info: excluded but not in this tree: .github/workflows/main-only.yml', result.stdout)

    def test_cli_rejects_invalid_policy_even_with_an_expected_missing_path(self):
        result = subprocess.run(
            [sys.executable, str(SCRIPT), '--expect-unregistered', check.repository_workflows()[0]],
            input=json.dumps(policy([{}])), capture_output=True, text=True,
        )
        self.assertEqual(result.returncode, 2)
        self.assertIn('workflow_path.exclude must be a list of paths', result.stderr)


if __name__ == '__main__':
    unittest.main()
