#!/usr/bin/env python3
"""Credentialless production root/preflight contracts; no live readiness claim."""
from __future__ import annotations

from copy import deepcopy
import json
import os
import re
import shutil
import subprocess
import sys
import tempfile
import textwrap
import unittest
from pathlib import Path

ROOT = Path(__file__).resolve().parents[3]
GCP = ROOT / "infra/gcp"
WORKFLOW = ROOT / ".github/workflows/gcp-terraform-authenticated.yml"
sys.dont_write_bytecode = True
sys.path.insert(0, str(ROOT / ".github/scripts"))
sys.path.insert(0, str(GCP / "scripts"))
from terraform_plan_summary import build_summary
import terraform_normal_ops as ops


def credentialless_environment() -> dict[str, str]:
    # Do not let local credentials, Terraform inputs or CLI flags affect the mock.
    return {
        key: value for key, value in os.environ.items()
        if not key.startswith(("AWS_", "GOOGLE_", "GCLOUD_", "GCP_", "CLOUDSDK_", "TF_"))
    } | {"TF_IN_AUTOMATION": "true", "TF_INPUT": "false", "TF_WORKSPACE": "default"}


class ProductionReadinessTest(unittest.TestCase):
    def preflight(self, mode="normal-plan", **overrides):
        from test_terraform_authenticated_workflow import TerraformAuthenticatedWorkflowTest
        guard = TerraformAuthenticatedWorkflowTest()
        guard.text = WORKFLOW.read_text()
        result = guard.run_preflight(**({
            "TARGET": "prod", "MODE": mode, "GITHUB_REF": "refs/heads/main",
            "GITHUB_WORKFLOW_REF": "kani3camp/youtube-study-space/.github/workflows/terraform.yml@refs/heads/main",
        } | overrides))
        return result, dict(line.split("=", 1) for line in result.outputs.splitlines())

    def assert_stops_before_job_inputs(self, mode="plan", **overrides):
        result, outputs = self.preflight(mode, **overrides)
        self.assertNotEqual(result.returncode, 0)
        self.assertEqual(outputs, {}, "Rejected production inputs must not produce executable job inputs.")
        return result

    def test_backend_example_uses_only_prod_paths_and_private_placeholders(self):
        source = (GCP / "environments/prod/backend.hcl.example").read_text()
        assignments = dict(re.findall(r"(?m)^([a-z_]+)\s*=\s*(.+)$", source))
        self.assertEqual(assignments, {
            "bucket": '"REPLACE_WITH_PERSONAL_TERRAFORM_STATE_BUCKET"',
            "key": '"youtube-study-space/prod/terraform.tfstate"',
            "region": '"REPLACE_WITH_STATE_BUCKET_AWS_REGION"',
            "encrypt": "true", "use_lockfile": "true",
            "workspace_key_prefix": '"youtube-study-space/prod/workspaces"',
            "allowed_account_ids": '["REPLACE_WITH_STATE_AWS_ACCOUNT_ID"]',
        })

    def test_production_normal_requires_main_before_authentication(self):
        for mode in ("normal-plan", "normal-apply"):
            result, _ = self.preflight(mode)
            self.assertEqual(result.returncode, 0, result.stdout + result.stderr)
            self.assert_stops_before_job_inputs(mode, GITHUB_RUN_ATTEMPT="2")
            self.assert_stops_before_job_inputs(mode, GITHUB_REF="refs/heads/dev")
        for mode in ("migration-plan", "migration-apply", "normal-e2e", "plan", "apply", "security-probe", "email-adoption", "quota-create", "current-state-read"):
            self.assert_stops_before_job_inputs(mode)

    def test_readiness_runs_inside_required_credentialless_gcp_ci(self):
        source = (ROOT / ".github/workflows/ci-gcp-terraform.yml").read_text()
        self.assertIn("workflow_call:", source)
        self.assertIn("contents: read", source)
        for forbidden in ("id-token:", "secrets:", "environment:", "workflow_dispatch:",
                          "pull_request_target", "upload-artifact", "configure-aws-credentials", "google-github-actions/auth",
                          "terraform apply", "terraform import", "-backend-config"):
            self.assertNotIn(forbidden, source)
        for action in re.findall(r"(?m)^\s+uses: (\S+)", source):
            # Only the reviewed same-repository action may be unpinned; external actions are SHA-pinned.
            if action.startswith("./"):
                self.assertEqual(action, "./.github/actions/prepare-ci-validation")
            else:
                self.assertRegex(action, r"@[0-9a-f]{40}$")
        # The checks run inside the isolated validation container.
        self.assertIn("if run_validation terraform-static; then", source)
        self.assertIn('run_validation terraform-tests "$shard"', source)
        isolated = (ROOT / ".github/ci-validation/validate.sh").read_text()
        terraform = isolated.split("  terraform-tests)\n", 1)[1].split("\n    ;;", 1)[0]
        for command in (
            "python3 infra/gcp/tests/test_production_readiness.py",
            "python3 infra/gcp/tests/test_production_backend_packet.py",
            "python3 infra/gcp/tests/test_production_execution_contract.py",
        ):
            self.assertIn(command, terraform)


class ProductionMockPlanTest(unittest.TestCase):
    EXISTING_ADDRESSES = {
        "backup_schedule": "google_firestore_backup_schedule.daily[0]",
        "backup_bucket": "module.backup_bucket[0].google_storage_bucket.retained",
        "dataset": "module.retained_dataset[0].google_bigquery_dataset.retained",
        "order_history": "module.order_history[0].google_bigquery_table.retained",
        "user_activity_history": "module.user_activity_history[0].google_bigquery_table.retained",
        "export_topic": "module.export_topic[0].google_pubsub_topic.export",
        "export_scheduler": "module.export_scheduler[0].google_cloud_scheduler_job.export",
        "export_function": "module.export_function[0].google_cloudfunctions_function.export",
        **{f"quota_{key}": f'module.existing_youtube_quota_alerts.google_monitoring_alert_policy.existing["{key}"]'
           for key in ("minute_80", "day_80", "day_60")},
    }

    @classmethod
    def setUpClass(cls):
        # Copy only source and lock files into a fresh backendless tree; never a
        # live backend config, credentials, local state, tfvars or provider cache.
        with tempfile.TemporaryDirectory(prefix="prod-readiness-") as directory:
            target = Path(directory) / "environments/prod"
            target.mkdir(parents=True)
            for source in (GCP / "environments/prod").glob("*.tf"):
                shutil.copyfile(source, target / source.name)
            shutil.copyfile(GCP / "environments/prod/.terraform.lock.hcl", target / ".terraform.lock.hcl")
            shutil.copytree(GCP / "environments/prod/tests", target / "tests")
            for name in ("monitoring-notification-channels", "youtube-quota-alerts", "retained-backup-bucket",
                         "retained-bigquery-dataset", "retained-order-history", "retained-user-activity-history",
                         "firestore-export-topic", "firestore-export-scheduler", "firestore-export-function",
                         "runtime-aws-wif", "owned-project-apis", "monitor-auth",
                         "mypage-metadata-cleanup-alerts", "mypage-outage-alerts",
                         "mypage-request-log-exclusion"):
                shutil.copytree(GCP / "modules" / name, Path(directory) / "modules" / name,
                                ignore=shutil.ignore_patterns(".terraform", "node_modules", "source.zip", "*debug.log",
                                                             "*.tfstate*", "*.tfplan", "*.tfvars*"))
            env = credentialless_environment()
            for args in (("init", "-backend=false", "-lockfile=readonly", "-input=false"),
                         ("test", "-json", "-verbose")):
                result = subprocess.run(["terraform", f"-chdir={target}", *args], env=env,
                                        capture_output=True, text=True, check=False)
                if result.returncode:
                    raise RuntimeError("Production backendless mock failed; raw output suppressed.")
            cls.plans = {
                event["@testrun"]: event["test_plan"]
                for line in result.stdout.splitlines()
                if (event := json.loads(line)).get("type") == "test_plan"
            }

    def test_default_root_has_zero_resource_actions_imports_and_drift(self):
        summary = build_summary(self.plans["default_production_owns_nothing"],
                                environment="prod", git_sha="0" * 40, policy="import-only")
        self.assertTrue(summary["policy_passed"])
        self.assertEqual(summary["resources"], [])
        self.assertTrue(all(count == 0 for count in summary["counts"].values()))

    def existing_change(self, alias):
        changes = self.plans[f"one_existing_{alias}"]["resource_changes"]
        self.assertEqual(len(changes), 1)
        return changes[0]["change"]

    @staticmethod
    def has_sensitive_leaf(mask):
        if isinstance(mask, dict):
            return any(ProductionMockPlanTest.has_sensitive_leaf(value) for value in mask.values())
        if isinstance(mask, list):
            return any(ProductionMockPlanTest.has_sensitive_leaf(value) for value in mask)
        return mask is True

    def test_private_metadata_alone_cannot_activate_any_resource(self):
        summary = build_summary(self.plans["private_metadata_alone_does_not_activate_ownership"],
                                environment="prod", git_sha="0" * 40, policy="import-only")
        self.assertTrue(summary["policy_passed"])
        self.assertEqual(summary["resources"], [])
        self.assertTrue(all(count == 0 for count in summary["counts"].values()))

    def test_each_existing_alias_selects_only_one_exact_import_address(self):
        for alias, address in self.EXISTING_ADDRESSES.items():
            with self.subTest(alias=alias):
                summary = build_summary(self.plans[f"one_existing_{alias}"],
                                        environment="prod", git_sha="0" * 40, policy="import-only")
                self.assertTrue(summary["policy_passed"])
                self.assertEqual(summary["counts"], {
                    "import": 1, "no-op": 1, **{key: 0 for key in
                    ("create", "update", "delete", "replace", "read", "other", "drift")},
                })
                self.assertEqual([resource["address"] for resource in summary["resources"]], [address])
                change = self.existing_change(alias)
                self.assertEqual(change["importing"]["id"], change["after"]["id"])
                self.assertFalse(self.has_sensitive_leaf(change["after_sensitive"]))

    def test_cumulative_selection_keeps_all_eleven_addresses_without_creation(self):
        summary = build_summary(self.plans["cumulative_existing_resources"], environment="prod",
                                git_sha="0" * 40, policy="import-only")
        self.assertTrue(summary["policy_passed"])
        self.assertEqual(summary["counts"]["import"], 11)
        self.assertEqual(summary["counts"]["no-op"], 11)
        self.assertEqual({resource["address"] for resource in summary["resources"]},
                         set(self.EXISTING_ADDRESSES.values()))

    def test_existing_retention_location_and_table_schema_are_preserved(self):
        bucket = self.existing_change("backup_bucket")["after"]
        self.assertEqual((bucket["location"], bucket["storage_class"]), ("ASIA-NORTHEAST2", "COLDLINE"))
        self.assertEqual(bucket["retention_policy"], [{"retention_period": "8035200", "is_locked": False}])
        self.assertEqual(bucket["soft_delete_policy"][0]["retention_duration_seconds"], 604800)
        self.assertFalse(bucket["force_destroy"])
        self.assertTrue(bucket["uniform_bucket_level_access"])
        self.assertEqual(bucket["public_access_prevention"], "enforced")
        dataset = self.existing_change("dataset")["after"]
        self.assertEqual((dataset["dataset_id"], dataset["location"]), ("fixture_export", "asia-northeast2"))
        self.assertEqual(str(dataset["max_time_travel_hours"]), "168")
        self.assertFalse(dataset["delete_contents_on_destroy"])
        for alias, fields in (
            ("order_history", ["ordered_at", "seat_id", "user_id", "menu_code", "is_member_seat", "__key__", "__error__", "__has_error__"]),
            ("user_activity_history", ["seat_id", "taken_at", "activity_type", "user_id", "__key__", "__error__", "__has_error__", "is_member_seat"]),
        ):
            change = self.existing_change(alias)
            schema = json.loads(change["after"]["schema"])
            self.assertEqual([field["name"] for field in schema], fields)
            self.assertTrue(change["after"]["deletion_protection"])
            self.assertFalse(change["after_sensitive"].get("schema", False))
            if alias == "user_activity_history":
                self.assertEqual(schema[1]["description"], "Synthetic existing description")
            else:
                self.assertFalse(any("description" in field for field in schema))

    def test_export_chain_uses_existing_names_and_production_runtime_settings(self):
        function = self.existing_change("export_function")["after"]
        self.assertEqual((function["name"], function["runtime"], function["entry_point"]),
                         ("fixtureExistingFunction", "nodejs22", "scheduledFirestoreExport"))
        self.assertEqual((function["available_memory_mb"], function["timeout"],
                          function["min_instances"], function["max_instances"]), (512, 120, 0, 1))
        self.assertEqual(function["environment_variables"], {
            "YSS_EXPORT_ENVIRONMENT": "production", "YSS_EXPORT_PROJECT_ID": "youtube-study-space",
        })
        self.assertEqual(function["service_account_email"], "fixture-execution@youtube-study-space.iam.gserviceaccount.com")
        self.assertFalse(function["event_trigger"][0]["failure_policy"][0]["retry"])
        self.assertFalse(function.get("source_archive_bucket"))
        self.assertFalse(function.get("source_repository"))
        scheduler = self.existing_change("export_scheduler")["after"]
        self.assertEqual((scheduler["name"], scheduler["region"], scheduler["schedule"], scheduler["time_zone"]),
                         ("fixture-existing-scheduler", "asia-northeast2", "0 0 * * *", "Asia/Tokyo"))
        self.assertFalse(scheduler["paused"])
        self.assertEqual(scheduler["pubsub_target"][0]["topic_name"], function["event_trigger"][0]["resource"])
        self.assertEqual(scheduler["pubsub_target"][0]["data"], "c3RhcnQgZXhwb3J0")
        self.assertEqual(scheduler["retry_config"][0]["retry_count"], 3)
        topic = self.existing_change("export_topic")["after"]
        self.assertEqual(topic["name"], "fixture-existing-topic")
        self.assertEqual(topic["labels"], {})

    def test_existing_quota_keeps_distinct_dangling_references_and_documentation(self):
        for key, label, suffix in (("minute_80", "minute", "minute"), ("day_80", "high day", "day-high"),
                                   ("day_60", "warning day", "day-warning")):
            policy = self.existing_change(f"quota_{key}")["after"]
            self.assertEqual(policy["display_name"], f"Existing {label} fixture")
            self.assertEqual(policy["documentation"][0], {
                "content": f"Existing {label} documentation fixture", "mime_type": "text/markdown", "subject": None, "links": [],
            })
            self.assertEqual(policy["notification_channels"],
                             [f"projects/youtube-study-space/notificationChannels/fixture-missing-{suffix}"])
            self.assertTrue(policy["enabled"])
            self.assertEqual(policy["combiner"], "OR")
            condition = policy["conditions"][0]["condition_monitoring_query_language"][0]
            self.assertEqual(condition["duration"], "60s")
            self.assertEqual(condition["trigger"][0]["count"], 1)
            self.assertIn("resource.project_id=='youtube-study-space'", condition["query"])
            self.assertIn("0.6 '1'" if key == "day_60" else "0.8 '1'", condition["query"])
            self.assertEqual(policy["alert_strategy"][0]["auto_close"], "604800s")
            # Both shared-module resources must retain identical workload
            # behavior; only existing name/docs/references and import differ.
            legacy = next(resource["change"]["after"] for resource in
                          self.plans["quota_opt_in_is_a_create_not_an_import"]["resource_changes"]
                          if resource["address"].endswith(f'["{key}"]'))
            self.assertEqual(policy["conditions"][0]["condition_monitoring_query_language"],
                             legacy["conditions"][0]["condition_monitoring_query_language"])
            for attribute in ("alert_strategy", "combiner", "enabled", "severity", "user_labels"):
                self.assertEqual(policy[attribute], legacy[attribute])

    CHANNEL = "module.notification_channels.google_monitoring_notification_channel.primary_email[0]"
    ADOPTED = "projects/youtube-study-space/notificationChannels/10000000000000000009"

    def test_email_adoption_is_one_value_preserving_import_accepted_by_the_normal_contract(self):
        plan = self.plans["email_adoption_imports_the_existing_channel"]
        self.assertEqual([item["address"] for item in plan["resource_changes"]], [self.CHANNEL])
        change = plan["resource_changes"][0]["change"]
        self.assertEqual(change["importing"], {"id": self.ADOPTED})
        self.assertEqual(change["actions"], ["update"])
        self.assertEqual(change["before"], change["after"])
        self.assertEqual(change["after"]["user_labels"], {"environment": "production", "managed_by": "manual"})
        self.assertEqual(change["after_sensitive"]["labels"], {"email_address": True})
        self.assertFalse(change["after"]["force_delete"])
        # The test-run plan carries resource changes only; add the native envelope.
        native = {"format_version": "1.2", "terraform_version": ops.common.VERSION, "errored": False,
                  "complete": True, "resource_changes": plan["resource_changes"]}
        counts = ops.validate(native, {}, project="youtube-study-space", primary_email_channel=self.ADOPTED)
        self.assertEqual((counts["create"], counts["update"], counts["delete"]), (0, 1, 0))
        with self.assertRaises(ValueError):
            ops.validate(native, {}, project="youtube-study-space")

    def test_quota_repair_references_only_the_adopted_channel(self):
        for run, expected in (
            ("existing_quota_keeps_observed_references_while_channel_is_adopted", None),
            ("quota_repair_points_all_three_policies_at_the_adopted_channel", [self.ADOPTED]),
        ):
            changes = {item["address"]: item["change"] for item in self.plans[run]["resource_changes"]}
            for key, suffix in (("minute_80", "minute"), ("day_80", "day-high"), ("day_60", "day-warning")):
                with self.subTest(run=run, key=key):
                    policy = changes[self.EXISTING_ADDRESSES[f"quota_{key}"]]
                    self.assertEqual(policy["after"]["notification_channels"], expected or
                                     [f"projects/youtube-study-space/notificationChannels/fixture-missing-{suffix}"])
                    # Imported references keep their non-sensitive representation.
                    self.assertFalse(self.has_sensitive_leaf(policy["after_sensitive"].get("notification_channels")))

    def test_quota_opt_in_cannot_pass_the_existing_import_only_guard(self):
        summary = build_summary(self.plans["quota_opt_in_is_a_create_not_an_import"],
                                environment="prod", git_sha="0" * 40, policy="import-only")
        self.assertFalse(summary["policy_passed"])
        self.assertEqual(summary["counts"]["create"], 3)
        self.assertEqual(summary["counts"]["import"], 0)
        self.assertEqual({resource["address"] for resource in summary["resources"]}, {
            f'module.youtube_quota_alerts.google_monitoring_alert_policy.quota["{key}"]'
            for key in ("minute_80", "day_80", "day_60")
        })
        # The established creation path (also used by development) keeps its
        # original sensitive channel attribute and exact resource addresses.
        self.assertTrue(all(resource["change"]["after_sensitive"]["notification_channels"]
                            for resource in self.plans["quota_opt_in_is_a_create_not_an_import"]["resource_changes"]))

    METADATA_ALERTS = {
        "module.mypage_metadata_cleanup_alerts.google_logging_metric.health_alert[0]",
        "module.mypage_metadata_cleanup_alerts.google_monitoring_alert_policy.health_alert[0]",
        "module.mypage_metadata_cleanup_alerts.google_monitoring_alert_policy.execution_failed[0]",
        'module.mypage_metadata_cleanup_alerts.google_monitoring_alert_policy.missing_success["cleanup"]',
        'module.mypage_metadata_cleanup_alerts.google_monitoring_alert_policy.missing_success["health"]',
    }

    @staticmethod
    def native(changes):
        return {"format_version": "1.2", "terraform_version": ops.common.VERSION, "errored": False,
                "complete": True, "resource_changes": changes}

    def test_metadata_cleanup_alerts_are_created_only_after_the_channel_adoption(self):
        changes = self.plans["metadata_cleanup_alerts_notify_the_adopted_channel"]["resource_changes"]
        alerts = [item for item in changes if item["address"] in self.METADATA_ALERTS]
        self.assertEqual({item["address"] for item in alerts}, self.METADATA_ALERTS)
        self.assertEqual({item["address"] for item in changes} - self.METADATA_ALERTS, {self.CHANNEL})
        for item in alerts:
            with self.subTest(address=item["address"]):
                self.assertEqual(item["change"]["actions"], ["create"])
                self.assertNotIn("importing", item["change"])
                if item["type"] == "google_monitoring_alert_policy":
                    self.assertEqual(item["change"]["after"]["notification_channels"], [self.ADOPTED])
                    self.assertTrue(item["change"]["after"]["display_name"].startswith("[production] "))
        health = next(item for item in alerts if item["type"] == "google_logging_metric")["change"]["after"]
        self.assertIn('logName = "projects/youtube-study-space/logs/mypage-metadata-cleanup-health"', health["filter"])
        failed = next(item for item in alerts if item["address"].endswith("execution_failed[0]"))["change"]["after"]
        self.assertIn('resource.labels.location = "asia-northeast2"',
                      failed["conditions"][0]["condition_threshold"][0]["filter"])
        for item in alerts:
            if "missing_success" in item["address"]:
                with self.subTest(address=item["address"]):
                    self.assertIn('resource.labels.location = "asia-northeast2"',
                                  item["change"]["after"]["conditions"][0]["condition_absent"][0]["filter"])
        # The adoption is applied alone, so alerts cannot ride along its import.
        # The executor passes the live numeric project alias; use the same path.
        number = "123456789012"
        with self.assertRaises(ValueError):
            ops.validate(self.native(changes), {}, project="youtube-study-space", project_number=number,
                         primary_email_channel=self.ADOPTED)
        # Once adopted, the channel is a no-op and the creates pass the normal
        # contract, including the production project-reference checks.
        channel = deepcopy(next(item for item in changes if item["address"] == self.CHANNEL))
        channel["change"].pop("importing")
        channel["change"].update(actions=["no-op"], before=channel["change"]["after"],
                                 before_sensitive=channel["change"]["after_sensitive"])
        counts = ops.validate(self.native([channel, *alerts]), {}, project="youtube-study-space", project_number=number)
        self.assertEqual((counts["create"], counts["no-op"], counts["update"], counts["delete"]), (5, 1, 0, 0))

    OUTAGE_ALERTS = {
        "module.mypage_outage_alerts.google_monitoring_uptime_check_config.public[0]",
        "module.mypage_outage_alerts.google_monitoring_alert_policy.unreachable[0]",
        "module.mypage_outage_alerts.google_monitoring_alert_policy.api_errors[0]",
    }

    def test_outage_alerts_watch_production_and_pass_the_normal_contract(self):
        changes = self.plans["outage_alerts_notify_the_adopted_channel"]["resource_changes"]
        alerts = {item["address"]: item for item in changes if item["address"] != self.CHANNEL}
        self.assertEqual(set(alerts), self.OUTAGE_ALERTS)
        for item in alerts.values():
            with self.subTest(address=item["address"]):
                self.assertEqual(item["change"]["actions"], ["create"])
                self.assertTrue(item["change"]["after"]["display_name"].startswith("[production] "))
                if item["type"] == "google_monitoring_alert_policy":
                    self.assertEqual(item["change"]["after"]["notification_channels"], [self.ADOPTED])
        check, errors = (next(item["change"]["after"] for address, item in alerts.items() if address.endswith(name))
                         for name in ("public[0]", "api_errors[0]"))
        self.assertEqual(check["monitored_resource"][0]["labels"],
                         {"project_id": "youtube-study-space", "host": "moku.work"})
        self.assertIn('resource.labels.location = "asia-northeast2"',
                      errors["conditions"][0]["condition_threshold"][0]["filter"])
        channel = deepcopy(next(item for item in changes if item["address"] == self.CHANNEL))
        channel["change"].pop("importing")
        channel["change"].update(actions=["no-op"], before=channel["change"]["after"],
                                 before_sensitive=channel["change"]["after_sensitive"])
        counts = ops.validate(self.native([channel, *alerts.values()]), {}, project="youtube-study-space",
                              project_number="123456789012")
        self.assertEqual((counts["create"], counts["no-op"], counts["update"], counts["delete"]), (3, 1, 0, 0))


from test_production_runtime_ownership import ProductionRuntimeOwnership


if __name__ == "__main__":
    unittest.main()
