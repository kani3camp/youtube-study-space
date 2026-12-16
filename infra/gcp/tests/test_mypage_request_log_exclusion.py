#!/usr/bin/env python3
"""MyPage S04 ログ除外の宣言・許可する Plan・権限カタログを資格情報なしで検証する。

mock の Plan だけを使うため、実環境の filter との一致や取り込みの完了は証明しない。
"""
from __future__ import annotations

from contextlib import redirect_stdout
from copy import deepcopy
import io
import json
import os
from pathlib import Path
import shutil
import subprocess
import sys
import tempfile
import unittest
from unittest.mock import Mock, patch

ROOT = Path(__file__).resolve().parents[3]
GCP = ROOT / "infra/gcp"
MODULE = GCP / "modules/mypage-request-log-exclusion"
sys.dont_write_bytecode = True
sys.path.insert(0, str(GCP / "scripts"))
import bootstrap_normal_ops as bootstrap
import bootstrap_production_normal_ops as production_bootstrap
import mypage_request_log_exclusion as exclusion
import terraform_normal_ops as ops

PROJECTS = {"dev": "test-youtube-study-space", "prod": "youtube-study-space"}
PROJECT_NUMBER = "100000000000"
IGNORE = shutil.ignore_patterns(".terraform", ".terraform.lock.hcl", "*.tfstate*", "*.tfplan", "*.tfvars*")

WIRING_TESTS = '''mock_provider "google" {}

run "default_is_inert" {
  command = plan
}

run "enabled_adopts_the_existing_exclusion" {
  command = plan
  variables {
    mypage_request_log_exclusion_enabled = true
  }
  # A mocked import needs the existing object it would have read.
  override_resource {
    target = %(address)s
    values = {
      id          = "%(id)s"
      description = "Existing operator documentation"
    }
  }
}
'''


def terraform_test_plans(target: Path) -> dict[str, dict]:
    shutil.copyfile(GCP / "environments/dev/.terraform.lock.hcl", target / ".terraform.lock.hcl")
    env = {
        key: value for key, value in os.environ.items()
        if not key.startswith(("AWS_", "GOOGLE_", "GCLOUD_", "GCP_", "CLOUDSDK_", "TF_"))
    } | {"TF_IN_AUTOMATION": "true", "TF_INPUT": "false", "TF_WORKSPACE": "default"}
    for args in (("init", "-backend=false", "-lockfile=readonly", "-input=false"), ("test", "-json", "-verbose")):
        result = subprocess.run(["terraform", f"-chdir={target}", *args], env=env,
                                capture_output=True, text=True, check=False)
        if result.returncode:
            raise RuntimeError("MyPage request-log exclusion mock failed; raw output suppressed.")
    return {
        event["@testrun"]: event["test_plan"]
        for line in result.stdout.splitlines()
        if (event := json.loads(line)).get("type") == "test_plan"
    }


def native(*changes):
    return {"format_version": "1.2", "terraform_version": ops.common.VERSION, "errored": False,
            "complete": True, "resource_changes": list(changes)}


def unrelated(actions, **change):
    return {"address": "google_pubsub_topic.other", "mode": "managed", "type": "google_pubsub_topic",
            "provider_name": "registry.terraform.io/hashicorp/google",
            "change": {"actions": actions, "before": {}, "after": {}, **change}}


class RequestLogExclusionTest(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        cls.plans = {}
        with tempfile.TemporaryDirectory(prefix="mypage-request-log-exclusion-") as directory:
            base = Path(directory)
            shutil.copytree(MODULE, base / "modules" / MODULE.name, ignore=IGNORE)
            # Assertions in the module's own tests pin the declared filter of both environments.
            terraform_test_plans(base / "modules" / MODULE.name)
            for target in PROJECTS:
                # Stage only this wiring, so the mock needs no overrides for unrelated imports.
                root = base / "environments" / target
                (root / "tests").mkdir(parents=True)
                main = (GCP / "environments" / target / "main.tf").read_text()
                if '  backend "s3" {}\n' not in main:
                    raise AssertionError("The root backend declaration changed; update this staging.")
                (root / "main.tf").write_text(main.replace('  backend "s3" {}\n', ""))
                name = "mypage-request-log-exclusion.tf"
                shutil.copyfile(GCP / "environments" / target / name, root / name)
                (root / "tests/wiring.tftest.hcl").write_text(
                    WIRING_TESTS % {"address": exclusion.ADDRESS, "id": exclusion.import_id(PROJECTS[target])})
                cls.plans[target] = terraform_test_plans(root)

    def adoption(self, target):
        changes = self.plans[target]["enabled_adopts_the_existing_exclusion"]["resource_changes"]
        self.assertEqual([item["address"] for item in changes], [exclusion.ADDRESS])
        return deepcopy(changes[0])

    def validate(self, target, *changes, **options):
        return ops.validate(native(*changes), {}, project=PROJECTS[target], project_number=PROJECT_NUMBER, **options)

    def test_both_roots_are_inert_by_default_and_enabling_only_adopts(self):
        for target, project in PROJECTS.items():
            with self.subTest(target=target):
                self.assertEqual(self.plans[target]["default_is_inert"].get("resource_changes", []), [])
                item = self.adoption(target)
                self.assertEqual(item["change"]["importing"],
                                 {"id": f"projects/{project}/exclusions/mypage-sensitive-request-url"})
                self.assertEqual(item["change"]["actions"], ["no-op"])
                counts = self.validate(target, item, unrelated(["no-op"]))
                self.assertEqual(counts["no-op"], 2)
                self.assertEqual(sum(counts.values()), 2)

    def test_only_the_value_preserving_import_of_this_exclusion_is_accepted(self):
        mutations = {
            "other address": lambda item: item.update(address="google_logging_project_exclusion.other"),
            "other type": lambda item: item.update(type="google_logging_metric"),
            "other provider": lambda item: item.update(provider_name="registry.terraform.io/hashicorp/google-beta"),
            "other project": lambda item: item["change"].update(importing={"id": exclusion.import_id(PROJECTS["prod"])}),
            "other exclusion": lambda item: item["change"].update(importing={"id": exclusion.import_id(PROJECTS["dev"]) + "-2"}),
            "update": lambda item: item["change"].update(actions=["update"]),
            "disabled": lambda item: [item["change"][key].update(disabled=True) for key in ("before", "after")],
            "different live filter": lambda item: item["change"]["before"].update(filter="severity=INFO"),
        }
        for name, mutate in mutations.items():
            with self.subTest(case=name):
                item = self.adoption("dev")
                mutate(item)
                with self.assertRaises(ValueError):
                    self.validate("dev", item)

    def test_adoption_is_applied_alone_and_leaves_no_import_behind(self):
        for name, other in {"create": unrelated(["create"]),
                            "update": unrelated(["update"]),
                            "other import": unrelated(["no-op"], importing={"id": "other"})}.items():
            with self.subTest(case=name), self.assertRaises(ValueError):
                self.validate("dev", self.adoption("dev"), other)
        with self.subTest(case="import in the post-apply plan"), self.assertRaises(ValueError):
            self.validate("dev", self.adoption("dev"), post=True)

    def test_owned_exclusion_accepts_only_an_unchanged_enabled_state(self):
        owned = self.adoption("dev")
        del owned["change"]["importing"]
        values = owned["change"]["after"]
        self.assertEqual(self.validate("dev", owned, post=True)["no-op"], 1)
        # Other changes stay possible next to the owned, unchanged exclusion.
        self.assertEqual(self.validate("dev", owned, unrelated(["create"]))["create"], 1)
        disabled = values | {"disabled": True}
        rejected = {
            "create": {"actions": ["create"], "before": None},
            "update": {"actions": ["update"], "before": values | {"filter": "severity=INFO"}},
            "delete": {"actions": ["delete"], "after": None},
            "replace": {"actions": ["delete", "create"]},
            "disabled": {"before": disabled, "after": disabled},
        }
        for name, change in rejected.items():
            with self.subTest(case=name), self.assertRaises(ValueError):
                item = deepcopy(owned)
                item["change"].update(change)
                # Even a reviewed destructive change does not cover this exclusion.
                approved = {exclusion.ADDRESS: change["actions"]} if name in {"delete", "replace"} else {}
                ops.validate(native(item), approved, project=PROJECTS["dev"])
        with self.subTest(case="same exclusion at another address"), self.assertRaises(ValueError):
            self.validate("dev", owned | {"address": "google_logging_project_exclusion.other"})

    def test_import_count_is_published_without_address_id_or_values(self):
        item = self.adoption("dev")
        for changes, expected in (([item], ["GCP_NORMAL_PLAN: {\"changes\": []}", "GCP_NORMAL_IMPORTS: 1"]),
                                  ([unrelated(["no-op"])], ["GCP_NORMAL_PLAN: {\"changes\": []}"])):
            with self.subTest(expected=expected), tempfile.TemporaryDirectory() as directory:
                summary = Path(directory) / "summary.md"
                output = io.StringIO()
                with patch.object(ops.common, "terraform", return_value=Mock(stdout=b"{}")), redirect_stdout(output):
                    ops.report_plan({"GITHUB_STEP_SUMMARY": str(summary)}, Path(directory), Path(directory),
                                    native(*changes))
                self.assertEqual(output.getvalue().splitlines(), expected)
                self.assertEqual("Imports: 1" in summary.read_text(), len(expected) == 2)
                self.assertNotIn(exclusion.NAME, output.getvalue() + summary.read_text())
                self.assertNotIn("sensitive_request_url", output.getvalue() + summary.read_text())

    def test_exclusion_cannot_be_destroyed_by_a_plan(self):
        self.assertIn("prevent_destroy = true", (MODULE / "main.tf").read_text())

    def test_both_roles_gain_only_the_exclusion_read(self):
        read = {"logging.exclusions.get"}
        catalog = read | {"logging.exclusions." + verb for verb in ("list", "create", "update", "delete")}
        for roles in (bootstrap.selected_permissions(catalog, []),
                      production_bootstrap.production_permissions(catalog, set())):
            self.assertEqual({p for p in roles["plan"] if p.startswith("logging.exclusions.")}, read)
            self.assertEqual(set(roles["apply"]), read)


if __name__ == "__main__":
    unittest.main()
