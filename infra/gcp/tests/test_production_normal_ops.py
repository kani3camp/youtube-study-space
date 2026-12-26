#!/usr/bin/env python3
"""Production normal-operation boundary: exact main, project and state isolation."""
from copy import deepcopy
import json
from pathlib import Path
import sys
import tempfile
import unittest
from unittest.mock import patch

sys.path.insert(0, str(Path(__file__).resolve().parents[1] / "scripts"))
import backup_retention
import primary_email_adoption
import terraform_normal_ops as ops

REPO = "kani3camp/youtube-study-space"
PROD = "youtube-study-space"
DEV = "test-youtube-study-space"


def context(target="prod", role="plan"):
    branch = "main" if target == "prod" else "dev"
    return {
        "GITHUB_EVENT_NAME": "workflow_dispatch",
        "GITHUB_REPOSITORY": REPO, "GITHUB_REPOSITORY_ID": "340900071",
        "GITHUB_REPOSITORY_OWNER_ID": "54093651", "GITHUB_ACTOR": "kani3camp",
        "GITHUB_ACTOR_ID": "54093651", "GITHUB_TRIGGERING_ACTOR": "kani3camp",
        "GITHUB_RUN_ATTEMPT": "1", "GITHUB_REF": "refs/heads/" + branch,
        "GITHUB_WORKFLOW_REF": REPO + "/.github/workflows/terraform.yml@refs/heads/" + branch,
        "GITHUB_SHA": "a" * 40, "NORMAL_EXPECTED_SHA": "a" * 40,
        "NORMAL_TARGET": target, "NORMAL_MODE": "normal-apply",
        "NORMAL_ROLE": role, "GITHUB_JOB": "normal_" + role,
        "GITHUB_RUN_ID": "1234", "TF_WORKSPACE": "default",
        "STATE_AWS_REGION": "ap-northeast-1",
    }


def native_plan(project=PROD):
    return {"format_version": "1.2", "terraform_version": ops.common.VERSION,
            "errored": False, "complete": True,
            "resource_changes": [{"address": "google_pubsub_topic.example",
                                  "mode": "managed", "provider_name": "registry.terraform.io/hashicorp/google",
                                  "type": "google_pubsub_topic",
                                  "change": {"actions": ["create"], "before": None,
                                             "after": {"project": project}}}]}


class ProductionNormalOps(unittest.TestCase):
    def test_only_main_and_owner_can_enter_prod(self):
        for role in ("plan", "apply"):
            self.assertEqual(ops.context(context(role=role), role), "prod")
            for bad in (
                {"GITHUB_REF": "refs/heads/dev"},
                {"GITHUB_REF": "refs/heads/feature/foo",
                 "GITHUB_WORKFLOW_REF": REPO + "/.github/workflows/terraform.yml@refs/heads/feature/foo"},
                {"GITHUB_REF": "refs/tags/v1"},
                {"GITHUB_WORKFLOW_REF": REPO + "/.github/workflows/terraform.yml@refs/heads/dev"},
                {"GITHUB_ACTOR_ID": "100"},
                {"GITHUB_TRIGGERING_ACTOR": "someone-else"},
                {"GITHUB_RUN_ATTEMPT": "2"},
                {"GITHUB_SHA": "f" * 40},
                {"NORMAL_EXPECTED_SHA": "b" * 40},
                {"GITHUB_JOB": "migration_" + role},
                {"TF_WORKSPACE": "production"},
            ):
                with self.subTest(role=role, bad=bad), self.assertRaises(ValueError):
                    ops.context(context(role=role) | bad, role)


    def test_dev_workflow_branch_is_selected_by_environment_while_prod_stays_main(self):
        self.assertEqual(ops.context(context("dev")), "dev")
        branch = context("dev") | {
            "GITHUB_REF": "refs/heads/feature/safe",
            "GITHUB_WORKFLOW_REF": REPO + "/.github/workflows/terraform.yml@refs/heads/feature/safe",
        }
        self.assertEqual(ops.context(branch), "dev")
        with self.assertRaises(ValueError):
            ops.context(context("dev") | {"GITHUB_REF": "refs/heads/main",
                                        "GITHUB_WORKFLOW_REF": REPO + "/.github/workflows/terraform.yml@refs/heads/main"})

    def test_project_and_kind_are_pinned(self):
        self.assertEqual(ops.target_project(context()), PROD)
        self.assertEqual(ops.target_project(context("dev")), DEV)
        with self.assertRaises(ValueError):
            ops.target_project(context("staging"))
        for project in (PROD, DEV):
            p = native_plan(project)
            if project == PROD:
                self.assertEqual(ops.validate(p, {}, project=PROD)["create"], 1)
            else:
                with self.assertRaises(ValueError):
                    ops.validate(p, {}, project=PROD)
        with self.assertRaises(ValueError):
            ops.validate(native_plan(), {"google_pubsub_topic.example": ["delete"]}, project=PROD)

    def test_project_bearing_ids_and_nested_references_cannot_cross_to_dev(self):
        for kind, attributes in (
            ("google_service_account_iam_member", {"service_account_id": "projects/" + DEV + "/serviceAccounts/worker@" + DEV + ".iam.gserviceaccount.com"}),
            ("google_secret_manager_secret_iam_member", {"secret_id": "projects/" + DEV + "/secrets/example"}),
            ("google_cloud_scheduler_job", {"pubsub_target": [{"topic_name": "projects/" + DEV + "/topics/example"}]}),
            ("google_cloud_run_v2_service", {"template": [{"service_account": "worker@" + DEV + ".iam.gserviceaccount.com"}]}),
            ("google_service_account_iam_member", {"member": "principalSet://iam.googleapis.com/projects/67890/locations/global/workloadIdentityPools/pool/*"}),
            ("google_pubsub_subscription", {"topic": "https://pubsub.googleapis.com/v1/projects/" + DEV + "/topics/example"}),
        ):
            plan = native_plan()
            plan["resource_changes"][0]["type"] = kind
            for side in ("before", "after"):
                candidate = deepcopy(plan)
                candidate["resource_changes"][0]["change"][side] = {"project": PROD} | attributes
                with self.subTest(kind=kind, side=side), self.assertRaises(ValueError):
                    ops.validate(candidate, {}, project=PROD, project_number="12345")

    def test_project_number_aliases_and_local_service_agents_are_valid(self):
        for attributes in (
            {"service_account_id": "projects/" + PROD + "/serviceAccounts/worker@" + PROD + ".iam.gserviceaccount.com"},
            {"service_account_id": "projects/-/serviceAccounts/worker@" + PROD + ".iam.gserviceaccount.com"},
            {"member": "principalSet://iam.googleapis.com/projects/12345/locations/global/workloadIdentityPools/pool/*"},
            {"member": "serviceAccount:service-12345@gcp-sa-pubsub.iam.gserviceaccount.com"},
            {"service_account": "12345-compute@developer.gserviceaccount.com"},
        ):
            candidate = native_plan()
            candidate["resource_changes"][0]["change"]["after"].update(attributes)
            self.assertEqual(ops.validate(candidate, {}, project=PROD, project_number="12345")["create"], 1)
        with self.assertRaises(ValueError):
            ops.production_references({"secret_id": "projects/-/secrets/example"}, PROD, "12345")

    def test_container_image_projects_cannot_cross_production_boundary(self):
        for registry in ("asia-northeast1-docker.pkg.dev", "gcr.io", "asia.gcr.io", "us.gcr.io",
                         "gcr.io:443", "ASIA-NORTHEAST1-DOCKER.PKG.DEV:443", "gcr.io."):
            for project in (PROD, "12345", DEV, "foreign-project", "67890"):
                for suffix in (":stable", "@sha256:" + "a" * 64):
                    plan = native_plan()
                    item = plan["resource_changes"][0]
                    item["type"] = "google_cloud_run_v2_service"
                    item["change"] = {"actions": ["update"], "before": {"project": PROD},
                        "after": {"project": PROD, "template": [{"containers": [{
                            "image": registry + "/" + project + "/repo/image" + suffix}]}]}}
                    with self.subTest(registry=registry, project=project, suffix=suffix):
                        if project in (PROD, "12345"):
                            self.assertEqual(ops.validate(plan, {}, project=PROD, project_number="12345")["update"], 1)
                        else:
                            with self.assertRaises(ValueError):
                                ops.validate(plan, {}, project=PROD, project_number="12345")

    def test_app_engine_default_account_is_scoped_to_its_exact_project(self):
        for project in (PROD, DEV, "foreign-project", PROD + "-other"):
            email = project + "@appspot.gserviceaccount.com"
            for attributes in (
                {"service_account_email": email},
                {"service_account_id": "projects/" + PROD + "/serviceAccounts/" + email,
                 "member": "serviceAccount:" + email},
                {"service_account_id": "projects/-/serviceAccounts/" + email},
                {"template": [{"service_account": email}]},
            ):
                for side in ("before", "after"):
                    candidate = native_plan()
                    candidate["resource_changes"][0]["change"][side] = attributes
                    with self.subTest(project=project, attributes=attributes, side=side):
                        if project == PROD:
                            self.assertEqual(ops.validate(candidate, {}, project=PROD)["create"], 1)
                        else:
                            with self.assertRaises(ValueError):
                                ops.validate(candidate, {}, project=PROD)
        for reference in (
            "worker@" + PROD + ".appspot.gserviceaccount.com",
            "projects/foreign-project/serviceAccounts/" + PROD + "@appspot.gserviceaccount.com",
            "projects/-/serviceAccounts/12345",
        ):
            with self.subTest(reference=reference), self.assertRaises(ValueError):
                ops.production_references(reference, PROD, "12345")

    def test_globally_named_storage_references_require_live_prod_ownership(self):
        plan = native_plan()
        plan['resource_changes'][0]['type'] = 'google_storage_bucket_iam_member'
        plan['resource_changes'][0]['change']['after'] = {'bucket': 'fixture-bucket'}
        env = context() | {'NORMAL_PROJECT_NUMBER': '12345'}
        for project in ('12345', '67890'):
            with patch.object(ops.common, 'google', return_value={'name': 'fixture-bucket', 'projectNumber': project}):
                if project == '12345':
                    ops.verify_storage_ownership(env, plan)
                else:
                    with self.assertRaises(ValueError):
                        ops.verify_storage_ownership(env, plan)
        plan['resource_changes'][0]['type'] = 'google_storage_bucket'
        plan['resource_changes'][0]['change']['after'] = {'name': 'fixture-bucket', 'project': PROD}
        with patch.object(ops.common, 'google', side_effect=AssertionError('new bucket is not created yet')):
            ops.verify_storage_ownership(env, plan)
        plan['resource_changes'][0]['change']['actions'] = ['delete', 'create']
        plan['resource_changes'][0]['change']['before'] = {'name': 'fixture-old-bucket', 'project': PROD}
        with patch.object(ops.common, 'google', return_value={'name': 'fixture-old-bucket', 'projectNumber': '12345'}) as google:
            ops.verify_storage_ownership(env, plan)
            google.assert_called_once_with(env, 'storage.googleapis.com', 'storage/v1/b/fixture-old-bucket')
        plan['resource_changes'][0]['change']['after']['name'] = 'fixture-old-bucket'
        with patch.object(ops.common, 'google', return_value={'name': 'fixture-old-bucket', 'projectNumber': '67890'}), self.assertRaises(ValueError):
            ops.verify_storage_ownership(env, plan)
        plan['resource_changes'][0]['type'] = 'google_cloudfunctions_function'
        plan['resource_changes'][0]['change']['after'] = {'project': PROD, 'source_archive_bucket': 'fixture-bucket'}
        with patch.object(ops.common, 'google', return_value={'name': 'fixture-bucket', 'projectNumber': '67890'}), self.assertRaises(ValueError):
            ops.verify_storage_ownership(env, plan)

    def test_logging_metric_bucket_name_is_not_a_storage_bucket(self):
        env = context() | {'NORMAL_PROJECT_NUMBER': '12345'}
        logging_bucket = 'projects/' + PROD + '/locations/global/buckets/fixture-logs'
        def metric(name, **extra):
            values = {'project': PROD, 'bucket_name': name} | extra
            return {'resource_changes': [{'type': 'google_logging_metric', 'change': {
                'actions': ['no-op'], 'before': values, 'after': values}}]}
        with patch.object(ops.common, 'google', side_effect=AssertionError('not a Storage bucket')):
            for name in ('', logging_bucket):
                ops.verify_storage_ownership(env, metric(name))
        # Only that one field is exempt: GCS references stay checked everywhere.
        foreign = {'name': 'fixture-bucket', 'projectNumber': '67890'}
        with patch.object(ops.common, 'google', return_value=foreign), self.assertRaises(ValueError):
            ops.verify_storage_ownership(env, metric('', filter='gs://fixture-bucket/x'))
        for kind, key in (('google_cloudfunctions_function', 'source_archive_bucket'), ('google_storage_bucket_iam_member', 'bucket'),
                          ('google_pubsub_topic', 'bucket_name')):
            plan = {'resource_changes': [{'type': kind, 'change': {
                'actions': ['no-op'], 'before': {key: ''}, 'after': {key: ''}}}]}
            with self.subTest(kind=kind), self.assertRaises(ValueError):
                ops.verify_storage_ownership(env, plan)

    def test_logging_metric_bucket_must_belong_to_production(self):
        ops.production_references({'bucket_name': 'projects/' + PROD + '/locations/global/buckets/x'}, PROD, '12345')
        for project in (DEV, 'other-project'):
            with self.subTest(project=project), self.assertRaises(ValueError):
                ops.production_references({'bucket_name': 'projects/' + project + '/locations/global/buckets/x'}, PROD, '12345')

    def test_initial_noop_marker_cannot_come_from_mutation_partial_root_or_apply(self):
        item = native_plan()['resource_changes'][0]
        item['change']['actions'] = ['no-op']
        value = {'resource_changes': [deepcopy(item) for _ in range(30)]}
        # Native State groups for_each/count instances under one resource.
        before = {'state': {'resources': [
            {'mode': 'managed', 'instances': [{} for _ in range(12)]},
            {'mode': 'managed', 'instances': [{} for _ in range(7)]},
            *[{'mode': 'managed', 'instances': [{}]} for _ in range(11)],
        ]}}
        counts = {'no-op': 30, 'create': 0, 'update': 0, 'delete': 0, 'replace': 0, 'read': 0}
        env = context() | {'NORMAL_MODE': 'normal-plan'}
        self.assertTrue(ops.initial_production_noop(env, before, value, counts))
        self.assertFalse(ops.initial_production_noop(env | {'NORMAL_TARGET': 'dev'}, before, value, counts))
        self.assertFalse(ops.initial_production_noop(env | {'NORMAL_MODE': 'normal-apply'}, before, value, counts))
        self.assertFalse(ops.initial_production_noop(env, before, value, counts | {'create': 1}))
        self.assertFalse(ops.initial_production_noop(env, {'state': {'resources': []}}, value, counts))
        self.assertFalse(ops.initial_production_noop(env, before, value | {'resource_changes': []}, counts))
        self.assertFalse(ops.initial_production_noop(env, before, value | {'output_changes': {'v': {'actions': ['update']}}}, counts))
        partial = {'state': {'resources': [
            {'mode': 'managed', 'instances': [{}]} for _ in range(29)
        ] + [{'mode': 'data', 'instances': [{}]}]}}
        self.assertFalse(ops.initial_production_noop(env, partial, value, counts))

    def test_prod_private_inputs_cannot_select_dev_project(self):
        with patch.object(ops.common, "decode_input_transport",
                          return_value={"tfvars": {"project_id": PROD, "existing_resources": ["dataset"]},
                                        "plan_integrity_key": "0" * 64}):
            values, key = ops.inputs(context())
            self.assertEqual(values["project_id"], PROD)
            self.assertEqual(values["existing_resources"], ["dataset"])
            self.assertEqual(len(key), 32)
        with patch.object(ops.common, "decode_input_transport",
                          return_value={"tfvars": {"project_id": DEV},
                                        "plan_integrity_key": "0" * 64}):
            with self.assertRaises(ValueError):
                ops.inputs(context())

    def test_prod_review_is_explicit_and_default_empty(self):
        self.assertTrue(all(backup_retention.is_approval(value) for value in ops.review("prod").values()))
        # DEVの実ファイルにはレビュー済みの一回限りの削除指定を置ける。
        # 空の既定値の読み取りはfixtureで検証し、実際のPROD指定には削除を置かない。
        with patch.object(ops.selected_source, "read_file", return_value=b'{"destructive_changes":{}}'):
            self.assertEqual(ops.review("dev"), {})
        with self.assertRaises(ValueError):
            ops.review("staging")

    def test_state_reader_receives_exact_target(self):
        with patch.object(ops.common, "snapshot", return_value={"ok": True}) as snap:
            self.assertEqual(ops.snapshot(context(), Path("/tmp"), "before"), {"ok": True})
            self.assertEqual(snap.call_args.args[0]["NORMAL_TARGET"], "prod")
        with patch.object(ops.common, "snapshot", return_value={"ok": True}) as snap:
            ops.snapshot(context("dev"), Path("/tmp"), "before")
            self.assertEqual(snap.call_args.args[0]["NORMAL_TARGET"], "dev")

    def test_backend_key_and_root_never_cross_environments(self):
        with tempfile.TemporaryDirectory() as folder:
            root = Path(folder)
            for target in ("prod", "dev"):
                env = context(target)
                env.update({"STATE_BUCKET": "fixture-terraform-state", "STATE_ACCOUNT_ID": "123456789012"})
                tfroot = root / target
                tfroot.mkdir()
                with patch.object(ops, "source", return_value=tfroot), \
                     patch.object(ops.common, "terraform") as terraform:
                    out = ops.setup(env, root, {"project_id": ops.target_project(env)})
                self.assertEqual(out, tfroot)
                backend = (root / "backend.hcl").read_text()
                self.assertIn("youtube-study-space/" + target + "/terraform.tfstate", backend)
                self.assertIn("youtube-study-space/" + target + "/workspaces", backend)
                self.assertNotIn("youtube-study-space/" + ("dev" if target == "prod" else "prod") +
                                 "/terraform.tfstate", backend)
                terraform.assert_called_once()
                for temporary in ("terraform.rc", "inputs.tfvars.json", "backend.hcl"):
                    (root / temporary).unlink()

    def test_commitment_binds_target(self):
        value = native_plan()
        with patch.object(ops, "review", return_value={}):
            p1 = ops.commitment_payload(context(), {"project_id": PROD}, {"version": 1}, value)
            p2 = ops.commitment_payload(context("dev"), {"project_id": PROD}, {"version": 1}, value)
            self.assertNotEqual(p1, p2)
            self.assertEqual(p1["target"], "prod")
            digests = ops.commitment_components(context(), {"project_id": PROD}, {}, value, b"k" * 32)
            self.assertEqual(set(digests), set(ops.DIAGNOSTIC_SECTIONS))
            self.assertRegex(digests["source_run_mode"], r"^[0-9a-f]{64}$")

    def test_prod_identity_requires_prod_sa_and_denies_dev_scope(self):
        e = context()
        e.update({
            "STATE_ACCOUNT_ID": "123456789012",
            "BACKEND_ROLE_ARN": "arn:aws:iam::123456789012:role/youtube-study-space-terraform-prod-plan",
            "BACKEND_ROLE_ID": "AROAEXAMPLE",
            "GCP_SERVICE_ACCOUNT": "terraform-prod-normal-plan@" + PROD + ".iam.gserviceaccount.com",
        })
        perms = ["resourcemanager.projects.get", "pubsub.topics.create",
                 "pubsub.topics.update", "pubsub.topics.delete"]
        def google(_env, _service, name, data=None):
            if name == "v3/projects/" + PROD:
                return {"projectId": PROD, "state": "ACTIVE", "name": "projects/12345"}
            if name == "v3/projects/" + PROD + ":testIamPermissions":
                self.assertEqual(data, {"permissions": perms})
                return {"permissions": perms[:1]}
            if name == "v3/projects/" + DEV + ":testIamPermissions":
                return {"permissions": []}
            raise AssertionError(name)
        with patch.object(ops.common, "aws", return_value={
                    "Account": e["STATE_ACCOUNT_ID"], "UserId": "AROAEXAMPLE:session",
                    "Arn": "arn:aws:sts::123456789012:assumed-role/youtube-study-space-terraform-prod-plan/session"}), \
             patch.object(ops.common, "google", side_effect=google):
            ops.identity(e)
            e["GCP_SERVICE_ACCOUNT"] = "terraform-dev-normal-plan@" + DEV + ".iam.gserviceaccount.com"
            with self.assertRaises(ValueError):
                ops.identity(e)

    def test_prod_normal_inputs_are_repository_only_not_migration(self):
        # Only a one-time approval of shorter backup retention may be committed here.
        operations = json.loads((ops.REPO / "infra/gcp/environments/prod/normal-operations.json").read_text())
        self.assertEqual(set(operations), {"destructive_changes"})
        self.assertTrue(all(backup_retention.is_approval(value) for value in operations["destructive_changes"].values()))
        # normal.tfvars.json overrides the private managed inputs, so a selection
        # or observed metadata of the adopted resources must never appear in it.
        managed_only = primary_email_adoption.PRIVATE_KEYS | {
            "project_id", "existing_resources", "existing_resource_inputs", "own_runtime_wif_pool",
            "own_runtime_wif_provider", "runtime_wif_grant_keys", "runtime_wif_inventory",
            "owned_api_keys", "api_classification"}
        additions = json.loads((ops.REPO / "infra/gcp/environments/prod/normal.tfvars.json").read_text())
        self.assertEqual(set(additions) & managed_only, set())


if __name__ == "__main__":
    unittest.main()
