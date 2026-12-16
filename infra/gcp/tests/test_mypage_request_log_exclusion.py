#!/usr/bin/env python3
"""MyPage S04 ログ除外の宣言・取り込みの契約・権限カタログを資格情報なしで検証する。

mock の Plan だけを使うため、実環境の filter との一致や取り込みの完了は証明しない。
"""
from __future__ import annotations

from copy import deepcopy
import json
import os
from pathlib import Path
import shutil
import subprocess
import sys
import tempfile
import unittest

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
            # Assertions in the module's own tests pin the exact filter of both environments.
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
            "replace": lambda item: item["change"].update(actions=["delete", "create"]),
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

    def test_exclusion_cannot_be_destroyed_by_a_plan(self):
        self.assertIn("prevent_destroy = true", (MODULE / "main.tf").read_text())

    def test_roles_gain_exclusion_metadata_but_never_log_entries(self):
        read = {"logging.exclusions.get", "logging.exclusions.list"}
        write = {"logging.exclusions.create", "logging.exclusions.update", "logging.exclusions.delete"}
        catalog = read | write | {"logging.logEntries.list"}
        for roles in (bootstrap.selected_permissions(catalog, []),
                      production_bootstrap.production_permissions(catalog, set())):
            self.assertEqual({p for p in roles["plan"] if p.startswith("logging.exclusions.")}, read)
            self.assertEqual(set(roles["apply"]), read | write)
            self.assertNotIn("logging.logEntries.list", roles["plan"])


if __name__ == "__main__":
    unittest.main()
