"""Execute the same fail-closed result policy used by CI Gate."""
import copy
import json
import os
from pathlib import Path
import subprocess
import sys
import unittest

import importlib.util
SCRIPT = Path(__file__).with_name('check-ci-results.py')
spec = importlib.util.spec_from_file_location('ci_results', SCRIPT)
gate = importlib.util.module_from_spec(spec)
spec.loader.exec_module(gate)


class GateResultsTest(unittest.TestCase):
    def fixture(self, **outputs):
        needs = {name: {'result': 'skipped'} for name in gate.DEPENDENCIES}
        needs['changes'] = {'result': 'success', 'outputs': dict.fromkeys(gate.GROUPS, 'false') | outputs}
        needs['repository']['result'] = 'success'
        needs['deploy-path-guard']['result'] = 'success'
        return needs

    def test_unselected_domains_can_skip_and_no_operation_dependency_exists(self):
        gate.validate(self.fixture())
        # CI has no credentialed operation left; an extra dependency is rejected.
        with self.assertRaises(ValueError):
            gate.validate(self.fixture() | {'operations': {'result': 'skipped'}})

    def test_all_selected_domains_must_succeed(self):
        needs = self.fixture(all='true')
        for name in gate.DOMAIN_GROUPS:
            needs[name]['result'] = 'success'
        gate.validate(needs)
        for name in gate.DOMAIN_GROUPS:
            changed = copy.deepcopy(needs)
            changed[name]['result'] = 'skipped'
            with self.subTest(name=name), self.assertRaises(ValueError):
                gate.validate(changed)

    def test_each_path_group_requires_its_selected_module(self):
        for name, groups in gate.DOMAIN_GROUPS.items():
            for group in groups:
                needs = self.fixture(**{group: 'true'})
                with self.subTest(name=name, group=group), self.assertRaises(ValueError):
                    gate.validate(needs)

    def test_every_failure_or_cancellation_reaches_gate_including_reusables(self):
        for name in gate.DEPENDENCIES:
            for result in ('failure', 'cancelled', '', 'unknown', None):
                needs = self.fixture()
                needs[name]['result'] = result
                with self.subTest(name=name, result=result), self.assertRaises(ValueError):
                    gate.validate(needs)

    def test_detection_repository_or_deploy_path_guard_skip_cannot_pass(self):
        for name in ('changes', 'repository', 'deploy-path-guard'):
            needs = self.fixture()
            needs[name]['result'] = 'skipped'
            with self.subTest(name=name), self.assertRaises(ValueError):
                gate.validate(needs)

    def test_missing_dependencies_or_detection_outputs_fail_closed(self):
        for name in gate.DEPENDENCIES:
            needs = self.fixture()
            del needs[name]
            with self.subTest(dependency=name), self.assertRaises(ValueError):
                gate.validate(needs)
        for group in gate.GROUPS:
            for bad in (None, '', 'TRUE', True):
                needs = self.fixture()
                if bad is None:
                    del needs['changes']['outputs'][group]
                else:
                    needs['changes']['outputs'][group] = bad
                with self.subTest(group=group, bad=bad), self.assertRaises(ValueError):
                    gate.validate(needs)

    def test_deploy_path_label_is_best_effort(self):
        for result in ('success', 'skipped'):
            needs = self.fixture()
            needs['deploy-path-label']['result'] = result
            with self.subTest(result=result):
                gate.validate(needs)

    def test_terraform_only_selection_requires_terraform_and_repository(self):
        needs = self.fixture(gcp_terraform='true')
        needs['gcp-terraform-validate']['result'] = 'success'
        gate.validate(needs)

    def test_real_gate_entrypoint_returns_nonzero_on_bad_or_missing_json(self):
        for payload, expected in ((json.dumps(self.fixture()), 0), ('{}', 1), ('not-json', 1), ('[]', 1)):
            env = dict(os.environ, CI_NEEDS=payload)
            result = subprocess.run([sys.executable, str(SCRIPT)], env=env, capture_output=True)
            self.assertEqual(result.returncode, expected, result.stderr)
