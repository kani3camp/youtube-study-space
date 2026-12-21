#!/usr/bin/env python3
"""Credentialless contracts of the MyPage metadata cleanup alerts (module and DEV wiring).

Mock plans only: they prove the declared policy shape and the normal-operation
contract, not that an alert fires, a metric label value matches or mail arrives.
The production wiring is covered by test_production_readiness.py.
"""
from __future__ import annotations

from copy import deepcopy
import json
import os
from pathlib import Path
import re
import shutil
import subprocess
import sys
import tempfile
import unittest
from unittest.mock import patch

ROOT = Path(__file__).resolve().parents[3]
GCP = ROOT / "infra/gcp"
MODULE = GCP / "modules/mypage-metadata-cleanup-alerts"
sys.dont_write_bytecode = True
sys.path.insert(0, str(ROOT / ".github/scripts"))
sys.path.insert(0, str(GCP / "scripts"))
from terraform_plan_summary import build_summary
import terraform_normal_ops as ops

DEV_PROJECT = "test-youtube-study-space"
CHANNEL = f"projects/{DEV_PROJECT}/notificationChannels/10000000000000000009"
CHANNEL_ADDRESS = "module.notification_channels.google_monitoring_notification_channel.primary_email[0]"
PREFIX = "module.mypage_metadata_cleanup_alerts."
ALERTS = {
    "google_logging_metric.health_alert[0]",
    "google_monitoring_alert_policy.health_alert[0]",
    "google_monitoring_alert_policy.execution_failed[0]",
    'google_monitoring_alert_policy.missing_success["cleanup"]',
    'google_monitoring_alert_policy.missing_success["health"]',
}
# Documented limits of metric-absence conditions and alerting alignment.
MAX_ABSENCE_SECONDS = 84600
MAX_ALIGNMENT_PLUS_WINDOW_SECONDS = 90000
SCHEDULE_HOURS = {"mypage-metadata-health": 6, "mypage-metadata-cleanup": 12}
IGNORE = shutil.ignore_patterns(".terraform", ".terraform.lock.hcl", "*.tfstate*", "*.tfplan", "*.tfvars*")

DEV_TESTS = '''mock_provider "google" {}

run "default_creates_no_alerts" {
  command = plan
  assert {
    condition     = length(module.mypage_metadata_cleanup_alerts.policy_names) == 0
    error_message = "Alerts must stay absent until explicitly enabled."
  }
}

run "enabling_requires_the_owned_channel" {
  command = plan
  variables {
    mypage_metadata_cleanup_alerts_enabled = true
  }
  expect_failures = [var.mypage_metadata_cleanup_alerts_enabled]
}

run "enabled_with_the_owned_channel" {
  command = plan
  variables {
    manage_primary_email                   = true
    primary_email_address                  = "fixture@example.invalid"
    primary_email_channel_name             = "%(channel)s"
    mypage_metadata_cleanup_alerts_enabled = true
  }
  override_resource {
    target = %(address)s
    values = {
      id   = "%(channel)s"
      name = "%(channel)s"
    }
  }
}
''' % {"channel": CHANNEL, "address": CHANNEL_ADDRESS}


def credentialless_environment() -> dict[str, str]:
    return {
        key: value for key, value in os.environ.items()
        if not key.startswith(("AWS_", "GOOGLE_", "GCLOUD_", "GCP_", "CLOUDSDK_", "TF_"))
    } | {"TF_IN_AUTOMATION": "true", "TF_INPUT": "false", "TF_WORKSPACE": "default"}


def terraform_test_plans(target: Path) -> dict[str, dict]:
    shutil.copyfile(GCP / "environments/dev/.terraform.lock.hcl", target / ".terraform.lock.hcl")
    env = credentialless_environment()
    for args in (("init", "-backend=false", "-lockfile=readonly", "-input=false"), ("test", "-json", "-verbose")):
        result = subprocess.run(["terraform", f"-chdir={target}", *args], env=env,
                                capture_output=True, text=True, check=False)
        if result.returncode:
            raise RuntimeError("Metadata cleanup alert mock failed; raw output suppressed.")
    return {
        event["@testrun"]: event["test_plan"]
        for line in result.stdout.splitlines()
        if (event := json.loads(line)).get("type") == "test_plan"
    }


def seconds(duration: str) -> int:
    match = re.fullmatch(r"([0-9]+)s", duration)
    if match is None:
        raise AssertionError("Durations must be whole seconds.")
    return int(match.group(1))


class MetadataCleanupAlertsTest(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        with tempfile.TemporaryDirectory(prefix="metadata-cleanup-alerts-") as directory:
            module = Path(directory) / "module"
            shutil.copytree(MODULE, module, ignore=IGNORE)
            cls.module_plans = terraform_test_plans(module)
            # The DEV wiring is staged with only the files it depends on, so the
            # mock does not need overrides for the root's unrelated imports.
            root = Path(directory) / "environments/dev"
            (root / "tests").mkdir(parents=True)
            main = (GCP / "environments/dev/main.tf").read_text()
            if '  backend "s3" {}\n' not in main:
                raise AssertionError("The DEV root backend declaration changed; update this staging.")
            (root / "main.tf").write_text(main.replace('  backend "s3" {}\n', ""))
            for name in ("notification-channels.tf", "mypage-metadata-cleanup-alerts.tf"):
                shutil.copyfile(GCP / "environments/dev" / name, root / name)
            (root / "tests/wiring.tftest.hcl").write_text(DEV_TESTS)
            for name in ("monitoring-notification-channels", "mypage-metadata-cleanup-alerts"):
                shutil.copytree(GCP / "modules" / name, Path(directory) / "modules" / name, ignore=IGNORE)
            cls.dev_plans = terraform_test_plans(root)

    def alerts(self, plan: dict, prefix: str = "") -> dict[str, dict]:
        return {item["address"].removeprefix(prefix): item for item in plan["resource_changes"]
                if item["address"].removeprefix(prefix) in ALERTS}

    def test_default_module_and_dev_root_have_no_resource_actions(self):
        for plan in (self.module_plans["default_is_inert"], self.dev_plans["default_creates_no_alerts"]):
            summary = build_summary(plan, environment="dev", git_sha="0" * 40, policy="plan-only")
            self.assertEqual(summary["resources"], [])
            self.assertTrue(all(count == 0 for count in summary["counts"].values()))

    def test_absence_windows_tolerate_schedule_jitter_within_documented_limits(self):
        policies = self.alerts(self.module_plans["development_alerts_notify_the_owned_channel"])
        for key, job in (("cleanup", "mypage-metadata-cleanup"), ("health", "mypage-metadata-health")):
            with self.subTest(job=job):
                condition = policies[f'google_monitoring_alert_policy.missing_success["{key}"]'][
                    "change"]["after"]["conditions"][0]["condition_absent"][0]
                window = seconds(condition["duration"])
                alignment = seconds(condition["aggregations"][0]["alignment_period"])
                self.assertIn(f'resource.labels.job_name = "{job}"', condition["filter"])
                self.assertLessEqual(window, MAX_ABSENCE_SECONDS)
                self.assertLessEqual(window + alignment, MAX_ALIGNMENT_PLUS_WINDOW_SECONDS)
                # A healthy schedule never leaves a gap of one interval plus slack.
                self.assertGreater(window, SCHEDULE_HOURS[job] * 3600 + alignment)
        health = policies['google_monitoring_alert_policy.missing_success["health"]']["change"]["after"]
        # Health tolerates one missed run, since it is the watcher of the cleanup.
        self.assertGreater(seconds(health["conditions"][0]["condition_absent"][0]["duration"]), 2 * 6 * 3600)

    def test_event_alerts_close_after_data_stops_so_the_next_event_notifies(self):
        policies = self.alerts(self.module_plans["development_alerts_notify_the_owned_channel"])
        for address in ("google_monitoring_alert_policy.health_alert[0]",
                        "google_monitoring_alert_policy.execution_failed[0]"):
            with self.subTest(address=address):
                after = policies[address]["change"]["after"]
                condition = after["conditions"][0]["condition_threshold"][0]
                self.assertEqual((condition["comparison"], condition["threshold_value"]), ("COMPARISON_GT", 0))
                self.assertEqual(condition["evaluation_missing_data"], "EVALUATION_MISSING_DATA_INACTIVE")
                # The sliding sum must outlast the retest, or one event never opens an alert.
                self.assertGreater(seconds(condition["aggregations"][0]["alignment_period"]),
                                   seconds(condition["duration"]))
                self.assertEqual(after["alert_strategy"][0]["auto_close"], "1800s")
                # Closing means data stopped, not recovery, so only openings notify.
                self.assertEqual(after["alert_strategy"][0]["notification_prompts"], ["OPENED"])
        failed = policies["google_monitoring_alert_policy.execution_failed[0]"]["change"]["after"]
        # The complement of the absence conditions: no failure spelling can be missed.
        self.assertIn('metric.labels.result != "succeeded"', failed["conditions"][0]["condition_threshold"][0]["filter"])

    def test_silence_alerts_notify_opening_and_recovery(self):
        policies = self.alerts(self.module_plans["development_alerts_notify_the_owned_channel"])
        for key in ("cleanup", "health"):
            with self.subTest(key=key):
                after = policies[f'google_monitoring_alert_policy.missing_success["{key}"]']["change"]["after"]
                self.assertEqual(after["alert_strategy"][0]["notification_prompts"], ["OPENED", "CLOSED"])

    def test_dev_wiring_creates_alerts_notifying_the_owned_channel_through_the_normal_contract(self):
        changes = self.dev_plans["enabled_with_the_owned_channel"]["resource_changes"]
        alerts = self.alerts(self.dev_plans["enabled_with_the_owned_channel"], PREFIX)
        self.assertEqual(set(alerts), ALERTS)
        for address, item in alerts.items():
            with self.subTest(address=address):
                self.assertEqual(item["change"]["actions"], ["create"])
                after = item["change"]["after"]
                if item["type"] == "google_monitoring_alert_policy":
                    self.assertEqual(after["notification_channels"], [CHANNEL])
                    self.assertTrue(after["display_name"].startswith("[development] "))
                    for condition in after["conditions"]:
                        for kind in ("condition_threshold", "condition_absent"):
                            for value in condition[kind]:
                                if "run.googleapis.com" in value["filter"]:
                                    self.assertIn('resource.labels.location = "asia-southeast2"', value["filter"])
                else:
                    self.assertIn(f'logName = "projects/{DEV_PROJECT}/logs/mypage-metadata-cleanup-health"',
                                  after["filter"])
        # The DEV channel is already owned, so in a real Plan it is a no-op.
        channel = deepcopy(next(item for item in changes if item["address"] == CHANNEL_ADDRESS))
        channel["change"].pop("importing")
        channel["change"].update(actions=["no-op"], before=channel["change"]["after"],
                                 before_sensitive=channel["change"]["after_sensitive"])
        native = {"format_version": "1.2", "terraform_version": ops.common.VERSION, "errored": False,
                  "complete": True, "resource_changes": [channel, *alerts.values()]}
        counts = ops.validate(native, {}, project=DEV_PROJECT)
        self.assertEqual((counts["create"], counts["no-op"], counts["update"], counts["delete"]), (5, 1, 0, 0))

    def test_public_tfvars_carry_the_enable_flag(self):
        for target, project in (("dev", DEV_PROJECT), ("prod", "youtube-study-space")):
            transport = {"schema_version": "gcp-migration-inputs-v1", "manifest": {}, "plan_integrity_key": "a" * 64,
                         "tfvars": {"project_id": project}}
            environment = {"NORMAL_TARGET": target}
            public = json.dumps({"mypage_metadata_cleanup_alerts_enabled": True}).encode()
            with self.subTest(target=target), patch.object(ops, "staged_input", return_value="staged"), patch.object(ops.common, "decode_input_transport", return_value=transport), \
                    patch.object(ops.selected_source, "read_file", return_value=public):
                self.assertEqual(ops.inputs(environment)[0],
                                 {"project_id": project, "mypage_metadata_cleanup_alerts_enabled": True})

    def test_disabling_requires_a_reviewed_delete_of_every_alert_resource(self):
        alerts = self.alerts(self.dev_plans["enabled_with_the_owned_channel"], PREFIX)
        deletes = []
        for item in alerts.values():
            item = deepcopy(item)
            item["change"].update(actions=["delete"], before=item["change"]["after"], after=None,
                                  before_sensitive=item["change"]["after_sensitive"], after_sensitive=False,
                                  after_unknown={})
            deletes.append(item)
        native = {"format_version": "1.2", "terraform_version": ops.common.VERSION, "errored": False,
                  "complete": True, "resource_changes": deletes}
        reviewed = {PREFIX + address: ["delete"] for address in sorted(ALERTS)}
        with patch.object(ops.selected_source, "read_file",
                          return_value=json.dumps({"destructive_changes": reviewed}).encode()):
            approved = ops.review("dev")
        self.assertEqual(ops.validate(native, approved, project=DEV_PROJECT)["delete"], 5)
        with self.assertRaises(ValueError):
            ops.validate(native, {}, project=DEV_PROJECT)
        for omitted in sorted(reviewed):
            with self.subTest(omitted=omitted), self.assertRaises(ValueError):
                ops.validate(native, {k: v for k, v in reviewed.items() if k != omitted}, project=DEV_PROJECT)


if __name__ == "__main__":
    unittest.main()
