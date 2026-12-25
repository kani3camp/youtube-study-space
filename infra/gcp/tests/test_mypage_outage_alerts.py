#!/usr/bin/env python3
"""Credentialless contracts of the MyPage outage alerts (module and DEV wiring).

Mock plans only: they prove the declared policy shape and the normal-operation
contract, not that an alert fires or mail arrives. The production wiring is
covered by test_production_readiness.py.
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
from urllib.parse import unquote

ROOT = Path(__file__).resolve().parents[3]
GCP = ROOT / "infra/gcp"
MODULE = GCP / "modules/mypage-outage-alerts"
RUNBOOK = ROOT / "docs/mypage/release/e2e.md"
sys.dont_write_bytecode = True
sys.path.insert(0, str(ROOT / ".github/scripts"))
sys.path.insert(0, str(GCP / "scripts"))
from terraform_plan_summary import build_summary
import terraform_normal_ops as ops

DEV_PROJECT = "test-youtube-study-space"
CHANNEL = f"projects/{DEV_PROJECT}/notificationChannels/10000000000000000009"
CHANNEL_ADDRESS = "module.notification_channels.google_monitoring_notification_channel.primary_email[0]"
PREFIX = "module.mypage_outage_alerts."
CHECK = "google_monitoring_uptime_check_config.public[0]"
UNREACHABLE = "google_monitoring_alert_policy.unreachable[0]"
API_ERRORS = "google_monitoring_alert_policy.api_errors[0]"
ALERTS = {CHECK, UNREACHABLE, API_ERRORS}
MONTH_SECONDS = 31 * 24 * 3600
FREE_CHECK_EXECUTIONS = 1_000_000
IGNORE = shutil.ignore_patterns(".terraform", ".terraform.lock.hcl", "*.tfstate*", "*.tfplan", "*.tfvars*")

DEV_TESTS = '''mock_provider "google" {}

run "default_creates_no_alerts" {
  command = plan
  assert {
    condition     = length(module.mypage_outage_alerts.policy_names) == 0
    error_message = "Alerts must stay absent until explicitly enabled."
  }
}

run "enabling_requires_the_owned_channel" {
  command = plan
  variables {
    mypage_outage_alerts_enabled = true
  }
  expect_failures = [var.mypage_outage_alerts_enabled]
}

run "enabled_with_the_owned_channel" {
  command = plan
  variables {
    manage_primary_email         = true
    primary_email_address        = "fixture@example.invalid"
    primary_email_channel_name   = "%(channel)s"
    mypage_outage_alerts_enabled = true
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
            raise RuntimeError("Outage alert mock failed; raw output suppressed.")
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


def heading_anchors(markdown: str) -> set[str]:
    """GitHub anchors of the headings: lower case, punctuation dropped, spaces to hyphens."""
    prose = re.sub(r"(?ms)^```.*?^```$", "", markdown)
    return {re.sub(r"[^\w\- ]", "", heading.strip().lower()).replace(" ", "-")
            for heading in re.findall(r"(?m)^#{1,6} (.+)$", prose)}


def threshold(resource: dict) -> dict:
    return resource["change"]["after"]["conditions"][0]["condition_threshold"][0]


def longest_violation(events: list[float], window: int, allowed: int) -> int:
    """Seconds in a row during which the trailing window holds more than `allowed` failures."""
    longest = current = 0
    for now in range(int(max(events)) + window + 1):
        count = sum(now - window < event <= now for event in events)
        current = current + 1 if count > allowed else 0
        longest = max(longest, current)
    return longest


class OutageAlertsTest(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        with tempfile.TemporaryDirectory(prefix="mypage-outage-alerts-") as directory:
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
            for name in ("notification-channels.tf", "mypage-outage-alerts.tf"):
                shutil.copyfile(GCP / "environments/dev" / name, root / name)
            (root / "tests/wiring.tftest.hcl").write_text(DEV_TESTS)
            for name in ("monitoring-notification-channels", "mypage-outage-alerts"):
                shutil.copytree(GCP / "modules" / name, Path(directory) / "modules" / name, ignore=IGNORE)
            cls.dev_plans = terraform_test_plans(root)

    def alerts(self, plan: dict, prefix: str = "") -> dict[str, dict]:
        return {item["address"].removeprefix(prefix): item for item in plan["resource_changes"]
                if item["address"].removeprefix(prefix) in ALERTS}

    def enabled(self) -> dict[str, dict]:
        return self.alerts(self.module_plans["enabled_alerts_notify_the_owned_channel"])

    def test_default_module_and_dev_root_have_no_resource_actions(self):
        for plan in (self.module_plans["default_is_inert"], self.dev_plans["default_creates_no_alerts"]):
            summary = build_summary(plan, environment="dev", git_sha="0" * 40, policy="plan-only")
            self.assertEqual(summary["resources"], [])
            self.assertTrue(all(count == 0 for count in summary["counts"].values()))

    def test_check_reads_the_status_contract_and_not_the_app_shell(self):
        check = self.enabled()[CHECK]["change"]["after"]
        path = check["http_check"][0]["path"]
        # The API documents this path as public; a renamed path or field must fail here.
        openapi = (ROOT / "docs/mypage/openapi.yaml").read_text()
        self.assertIn(f"  {path}:\n    get:\n", openapi)
        field = re.fullmatch(r'"(\w+)":', check["content_matchers"][0]["content"])
        self.assertIsNotNone(field)
        self.assertRegex(openapi, rf"(?m)^    MaintenanceStatus:\n(?: {{6,}}.*\n)*      required: \[{field[1]}\]\n")

    def test_check_outlasts_a_cold_start_within_the_free_allotment(self):
        check = self.enabled()[CHECK]["change"]["after"]
        # Startup is bounded to 10 seconds and the status read to 5.
        self.assertGreaterEqual(seconds(check["timeout"]), 15)
        # Monitoring requires three locations; each of these has one checker.
        regions = check["selected_regions"]
        self.assertEqual(len(set(regions)), len(regions))
        self.assertGreaterEqual(len(regions), 3)
        self.assertNotIn("USA", regions)
        executions = MONTH_SECONDS // seconds(check["period"]) * len(regions)
        self.assertLess(executions, FREE_CHECK_EXECUTIONS / 10)

    def test_one_failed_round_or_one_location_does_not_open_the_unreachable_alert(self):
        alerts = self.enabled()
        condition = threshold(alerts[UNREACHABLE])
        period = seconds(alerts[CHECK]["change"]["after"]["period"])
        self.assertEqual((condition["comparison"], condition["threshold_value"]), ("COMPARISON_GT", 1))
        aggregation = condition["aggregations"][0]
        self.assertEqual((aggregation["per_series_aligner"], aggregation["cross_series_reducer"]),
                         ("ALIGN_NEXT_OLDER", "REDUCE_COUNT_FALSE"))
        self.assertGreater(seconds(aggregation["alignment_period"]), period)
        self.assertEqual(aggregation["group_by_fields"], ["resource.label.host"])
        # A failed round is the latest result for one period. While results keep
        # arriving, two locations must still fail after the next round. Two locations
        # fail within one period, so mail leaves in about ten minutes.
        self.assertGreater(seconds(condition["duration"]), period)
        self.assertLessEqual(period + seconds(condition["duration"]), 11 * 60)

    def test_api_error_alert_ignores_a_burst_and_catches_continued_failures(self):
        condition = threshold(self.enabled()[API_ERRORS])
        self.assertEqual(condition["comparison"], "COMPARISON_GT")
        aggregation = condition["aggregations"][0]
        # One total for the Service: errors spread over revisions and status codes add up.
        self.assertEqual((aggregation["per_series_aligner"], aggregation["cross_series_reducer"],
                          aggregation["group_by_fields"]),
                         ("ALIGN_SUM", "REDUCE_SUM", ["resource.label.service_name"]))
        window = seconds(aggregation["alignment_period"])
        duration, allowed = seconds(condition["duration"]), condition["threshold_value"]

        def opens(events):
            return longest_violation(events, window, allowed) >= duration

        self.assertFalse(opens([0]))
        # A deployment blip: several visitors, each with the client's quick retries.
        self.assertFalse(opens([visitor + retry for visitor in range(0, 30, 5) for retry in (0, 0.5, 1.5, 11.5)]))
        # Failures spaced out like this are a documented limit of the alert.
        self.assertFalse(opens([180 * turn for turn in range(20)]))
        # One visitor whose session check keeps failing through its automatic retries.
        self.assertTrue(opens([0, 0.5, 1.5, 11.5, 41.5, 101.5, 221.5]))
        # Nobody visits, but the three uptime locations keep receiving 5xx.
        self.assertTrue(opens([start + 300 * turn for turn in range(4) for start in (0, 100, 200)]))
        self.assertLessEqual(duration, 10 * 60)
        # A burst must not open the alert after its data stops.
        self.assertEqual(condition["evaluation_missing_data"], "EVALUATION_MISSING_DATA_INACTIVE")

    def test_alerts_notify_opening_and_closing_without_repeats(self):
        alerts = self.enabled()
        for address, auto_close in ((UNREACHABLE, "604800s"), (API_ERRORS, "1800s")):
            with self.subTest(address=address):
                strategy = alerts[address]["change"]["after"]["alert_strategy"][0]
                self.assertEqual(strategy["notification_prompts"], ["OPENED", "CLOSED"])
                self.assertFalse(strategy["notification_channel_strategy"])
                self.assertEqual(strategy["auto_close"], auto_close)
        # Quiet checkers are not a recovery.
        self.assertEqual(threshold(alerts[UNREACHABLE])["evaluation_missing_data"], "EVALUATION_MISSING_DATA_NO_OP")

    def test_mail_points_to_an_existing_runbook_section(self):
        for address in (UNREACHABLE, API_ERRORS):
            with self.subTest(address=address):
                content = self.enabled()[address]["change"]["after"]["documentation"][0]["content"]
                self.assertIn("最初に見る所", content)
                self.assertIn("https://outage-test.example", content)
                section, path, anchor = re.search(
                    r"\[([^\]]+)\]\(https://github\.com/kani3camp/youtube-study-space/blob/dev/([^)#]+)#([^)]+)\)",
                    content).groups()
                self.assertEqual(ROOT / path, RUNBOOK)
                self.assertIn(f"\n## {section}\n", RUNBOOK.read_text())
                self.assertEqual({unquote(anchor)}, heading_anchors(f"## {section}"))
                self.assertIn(unquote(anchor), heading_anchors(RUNBOOK.read_text()))

    def test_dev_wiring_creates_alerts_notifying_the_owned_channel_through_the_normal_contract(self):
        changes = self.dev_plans["enabled_with_the_owned_channel"]["resource_changes"]
        alerts = self.alerts(self.dev_plans["enabled_with_the_owned_channel"], PREFIX)
        self.assertEqual(set(alerts), ALERTS)
        for address, item in alerts.items():
            with self.subTest(address=address):
                self.assertEqual(item["change"]["actions"], ["create"])
                after = item["change"]["after"]
                self.assertTrue(after["display_name"].startswith("[development] "))
                if item["type"] == "google_monitoring_alert_policy":
                    self.assertEqual(after["notification_channels"], [CHANNEL])
        self.assertEqual(alerts[CHECK]["change"]["after"]["monitored_resource"][0]["labels"],
                         {"project_id": DEV_PROJECT, "host": "test--study-space.web.app"})
        self.assertIn('resource.labels.location = "asia-southeast2"', threshold(alerts[API_ERRORS])["filter"])
        # The DEV channel is already owned, so in a real Plan it is a no-op.
        channel = deepcopy(next(item for item in changes if item["address"] == CHANNEL_ADDRESS))
        channel["change"].pop("importing")
        channel["change"].update(actions=["no-op"], before=channel["change"]["after"],
                                 before_sensitive=channel["change"]["after_sensitive"])
        native = {"format_version": "1.2", "terraform_version": ops.common.VERSION, "errored": False,
                  "complete": True, "resource_changes": [channel, *alerts.values()]}
        counts = ops.validate(native, {}, project=DEV_PROJECT)
        self.assertEqual((counts["create"], counts["no-op"], counts["update"], counts["delete"]), (3, 1, 0, 0))

    def test_public_tfvars_carry_the_enable_flag(self):
        for target, project in (("dev", DEV_PROJECT), ("prod", "youtube-study-space")):
            transport = {"schema_version": "gcp-migration-inputs-v1", "manifest": {}, "plan_integrity_key": "a" * 64,
                         "tfvars": {"project_id": project}}
            environment = {"NORMAL_TARGET": target, "NORMAL_INPUTS_JSON": json.dumps(transport)}
            public = json.dumps({"mypage_outage_alerts_enabled": True}).encode()
            with self.subTest(target=target), patch.object(ops.common, "decode_input_transport", return_value=transport), \
                    patch.object(ops.selected_source, "read_file", return_value=public):
                self.assertEqual(ops.inputs(environment)[0],
                                 {"project_id": project, "mypage_outage_alerts_enabled": True})


if __name__ == "__main__":
    unittest.main()
