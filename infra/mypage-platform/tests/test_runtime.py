"""runtime_contract.py(Cloud Runの許可設定)と image_ops.py のイメージ受け入れをテストする。クラウドには接続しない。

目的: メンテナンス用の権限が広がる、公開設定や環境変数や容量が許可なく変わる、別のコミットのイメージが受け入れられる、といった不具合を検出する。
使われる場面: infra/mypage-platform/scripts/check-local.sh の `unittest discover`。CI GCP Terraform の terraform-tests(validate.sh 経由)で実行される。他のテストから部品も読み込まれる。
失敗したとき: CI GCP Terraform が失敗し、PRをマージできない。
なくした場合: Cloud Runの許可ルールの変更が、自動では検査されなくなる。test_foundation.py と対象が一部重なる。
"""
from copy import deepcopy
import json
import re
from pathlib import Path
import sys
import unittest
from unittest.mock import patch

ROOT = Path(__file__).resolve().parents[3]
sys.path.insert(0, str(ROOT / "infra/mypage-platform/scripts"))
import foundation_contract as c
import image_ops
import runtime_contract as r


DAY = 24 * 60
# EvaluateMetadataCleanupHealth warns once the last successful scan started this long ago.
HEARTBEAT_MINUTES = 23 * 60


def daily_minutes(schedule):
    """Minutes after 00:00 UTC of a fixed daily "M H1,H2,... * * *" schedule."""
    minute, hours, *rest = schedule.split()
    assert rest == ["*", "*", "*"] and minute.isdigit()
    return sorted(int(hour) * 60 + int(minute) for hour in hours.split(","))


def missed_run_gaps(run, health):
    """Missed run launches whose stale heartbeat no health check observes before the next run."""
    runs = [day * DAY + m for day in range(4) for m in daily_minutes(run)]
    checks = [day * DAY + m for day in range(4) for m in daily_minutes(health)]
    gaps = []
    for index in range(1, len(runs) - 1):
        last_success, missed, next_run = runs[index - 1], runs[index], runs[index + 1]
        stale = last_success + HEARTBEAT_MINUTES
        if not any(stale <= check < next_run for check in checks):
            gaps.append(missed % DAY)
    return gaps


METADATA_RETRY = {"retry_count": 0, "max_retry_duration": "0s", "min_backoff_duration": "5s",
                  "max_backoff_duration": "3600s", "max_doublings": 5}


def fixture(public=False, *, missing_maintenance=False, missing_metadata=False):
    """宣言済み実行系のPlan。既存のmaintenance・メタデータ削除の境界はno-op、それ以外は作成として組み立てる。

    missing_maintenance=Trueでは逆に、既存の実行系を保ったままmaintenance境界だけを作成する。
    missing_metadata=Trueでは、既存の実行系を保ったままメタデータ削除の境界だけを作成する。
    """
    value = r.settings(json.loads((ROOT / "infra/mypage-platform/environments/dev/tests/runtime-settings.fixture.json").read_text()))
    after = r.resource_contract(runtime=True, public=public, value=value)
    container = {"image": value["image_digest"], "ports": [{"name": "http1", "container_port": 8080}],
                 "resources": [{"limits": {"cpu": "1", "memory": "512Mi"}, "cpu_idle": True, "startup_cpu_boost": False}],
                 "startup_probe": [{"initial_delay_seconds": 0, "timeout_seconds": 1, "period_seconds": 10,
                                    "failure_threshold": 3, "tcp_socket": [{"port": 8080}]}],
                 "env": [{"name": k, "value": v} for k, v in r.plain_environment(value).items()]}
    for name, secret, field in (("MYPAGE_OAUTH_CLIENT_ID", "mypage-oauth-client-id", "oauth_client_id_version"),
                                ("MYPAGE_OAUTH_CLIENT_SECRET", "mypage-oauth-client-secret", "oauth_client_secret_version"),
                                ("MYPAGE_YOUTUBE_API_KEY", "mypage-youtube-api-key", "youtube_api_key_version")):
        container["env"].append({"name": name, "value_source": [{"secret_key_ref": [{"secret": secret, "version": value[field]}]}]})
    after[r.SERVICE].update(scaling=[{"min_instance_count": 0, "max_instance_count": 1, "scaling_mode": "AUTOMATIC"}],
                            traffic=[{"type": "TRAFFIC_TARGET_ALLOCATION_TYPE_LATEST", "percent": 100}],
                            template=[{"service_account": c.EMAIL, "timeout": "30s", "max_instance_request_concurrency": 40,
                                       "execution_environment": "EXECUTION_ENVIRONMENT_GEN2", "scaling": [{"min_instance_count": 0, "max_instance_count": 1}],
                                       "containers": [container]}])
    maintenance, metadata = set(r.maintenance_resource_contract()), set(r.metadata_cleanup_resource_contract())

    def action(address):
        if missing_maintenance:
            return ["create"] if address in maintenance else ["no-op"]
        if missing_metadata:
            return ["create"] if address in metadata else ["no-op"]
        return ["no-op"] if address in maintenance | metadata | set(r.link_removal_resource_contract()) else ["create"]

    result = {"format_version": "1.2", "complete": True, "errored": False,
            "variables": {"runtime_settings": {"value": value}, "public_invoker": {"value": public}},
            "resource_changes": [{"address": address, "mode": "managed", "provider_name": "registry.terraform.io/hashicorp/google",
                                  "change": {"actions": action(address), "after": values, "after_unknown": {}}} for address, values in after.items()]}
    for item in result["resource_changes"]:
        if item["address"] in {r.MAINTENANCE_ROLE, r.METADATA_ROLE, r.LINK_REMOVAL_ROLE} and item["change"]["actions"] == ["no-op"]:
            item["change"]["after"]["deleted"] = False
        if item["address"] in r.METADATA_SCHEDULE.values():
            # backoffの各値はproviderの計算値。作成時はunknown、既存ならAPIの既定値になる。
            if item["change"]["actions"] == ["create"]:
                item["change"]["after"]["retry_config"] = [{"retry_count": 0, "max_retry_duration": "0s"}]
                item["change"]["after_unknown"] = {"retry_config": [{key: True for key in METADATA_RETRY
                                                                     if key not in {"retry_count", "max_retry_duration"}}],
                                                   "state": True}
            else:
                item["change"]["after"].update(retry_config=[dict(METADATA_RETRY)], state="ENABLED")
    if public:
        change = next(x['change'] for x in result['resource_changes'] if x['address'] == r.INVOKER)
        change.update(actions=['no-op'], importing={'id': r.PUBLIC_INVOKER_IMPORT_ID})
    return result


def service(plan):
    return next(item["change"] for item in plan["resource_changes"] if item["address"] == r.SERVICE)


def rotation_plan(*, drift=False, old=("1", "2", "3"), new=("7", "8", "3")):
    """番号固定のSecret版だけをTerraformが差し替えるPlan（他資源はno-op）。

    old はStateの版、new はruntime_settingsの版（OAuthクライアントID・シークレット・APIキーの順）。
    """
    plan = fixture(public=True)
    for item in plan["resource_changes"]:
        # 公開Invokerは取り込み済み（Stateにある）とし、importは伴わない。
        item["change"]["actions"] = ["no-op"]
        item["change"].pop("importing", None)
    fields = [field for _, field in r.PINNED_SECRET_ENV.values()]
    plan["variables"]["runtime_settings"]["value"].update(zip(fields, new))
    item = next(item for item in plan["resource_changes"] if item["address"] == r.SERVICE)
    after = item["change"]["after"]
    after.update(uid="fixed-service-uid")
    after["template"][0]["containers"][0]["image"] = r.REPOSITORY + "@sha256:" + "c" * 64
    for entry in after["template"][0]["containers"][0]["env"]:
        if entry["name"] in r.PINNED_SECRET_ENV:
            entry["value_source"][0]["secret_key_ref"][0]["version"] = dict(zip(fields, new))[r.PINNED_SECRET_ENV[entry["name"]][1]]
    before = r.with_secret_versions(after, dict(zip(fields, old)))
    before.update(etag="synthetic-etag", generation="6", observed_generation="6", reconciling=False,
                  latest_ready_revision="mypage-api-00006-abc", latest_created_revision="mypage-api-00006-abc")
    item["change"].update(actions=["update"], before=before, after_unknown={
        "etag": True, "generation": True, "observed_generation": True, "reconciling": True,
        "latest_ready_revision": True, "latest_created_revision": True})
    if drift:
        # CI/CDが配備した新しいimageをrefreshで観測し、計画はその状態から始まる。
        state = deepcopy(before)
        state.update(generation="1", observed_generation="1")
        state["template"][0]["containers"][0]["image"] = r.REPOSITORY + "@sha256:" + "a" * 64
        plan["resource_drift"] = [{"address": r.SERVICE, "mode": "managed",
                                   "provider_name": "registry.terraform.io/hashicorp/google",
                                   "change": {"actions": ["update"], "before": state, "after": deepcopy(before)}}]
    return plan, item


class RuntimeTest(unittest.TestCase):
    def test_maintenance_invoker_can_read_job_and_wait_without_deploy_or_firestore_access(self):
        plan = fixture(public=True)
        additions = {r.MAINTENANCE_READ_ROLE, r.MAINTENANCE_JOB_READER}
        for item in plan["resource_changes"]:
            item["change"]["actions"] = ["create"] if item["address"] in additions else ["no-op"]
        resources = {item["address"]: item["change"]["after"] for item in plan["resource_changes"]}
        self.assertEqual(set(resources[r.MAINTENANCE_READ_ROLE]["permissions"]),
                         {"run.jobs.get", "run.executions.get"})
        self.assertEqual(resources[r.MAINTENANCE_JOB_READER]["role"],
                         "projects/" + c.PROJECT + "/roles/mypageMaintenanceExecutionRead")
        self.assertEqual(resources[r.MAINTENANCE_JOB_READER]["member"],
                         "serviceAccount:mypage-maintenance-invoker@" + c.PROJECT + ".iam.gserviceaccount.com")
        self.assertEqual(resources[r.MAINTENANCE_JOB_INVOKER]["role"], "roles/run.jobsExecutorWithOverrides")
        self.assertEqual(r.validate_plan(plan),
                         {"resources": len(plan["resource_changes"]), "creates": 2})

        for address, field, wrong in (
            (r.MAINTENANCE_READ_ROLE, "permissions", ["run.jobs.get"]),
            (r.MAINTENANCE_READ_ROLE, "permissions", ["run.executions.get"]),
            (r.MAINTENANCE_READ_ROLE, "permissions", ["run.executions.get", "run.jobs.get", "run.jobs.update"]),
            (r.MAINTENANCE_READ_ROLE, "permissions", ["datastore.entities.get", "run.executions.get", "run.jobs.get"]),
            (r.MAINTENANCE_JOB_READER, "role", "roles/run.admin"),
            (r.MAINTENANCE_JOB_READER, "member", "allUsers"),
            (r.MAINTENANCE_JOB_READER, "member", "serviceAccount:other@" + c.PROJECT + ".iam.gserviceaccount.com"),
            (r.MAINTENANCE_JOB_READER, "project", "other-project"),
            (r.MAINTENANCE_JOB_READER, "location", "us-central1"),
        ):
            rejected = deepcopy(plan)
            item = next(item for item in rejected["resource_changes"] if item["address"] == address)
            item["change"]["after"][field] = wrong
            with self.subTest(address=address, field=field, wrong=wrong), self.assertRaises(c.ContractError):
                r.validate_plan(rejected)
        for address in additions:
            rejected = deepcopy(plan)
            rejected["resource_changes"] = [item for item in rejected["resource_changes"] if item["address"] != address]
            with self.subTest(missing=address), self.assertRaises(c.ContractError):
                r.validate_plan(rejected)

    def test_existing_public_runtime_can_add_only_the_exact_missing_maintenance_boundary(self):
        plan = fixture(public=True, missing_maintenance=True)
        maintenance = set(r.maintenance_resource_contract())
        self.assertEqual(r.validate_plan(plan), {"resources": len(plan["resource_changes"]), "creates": len(maintenance)})
        for item in plan["resource_changes"]:
            expected = ["create"] if item["address"] in maintenance else ["no-op"]
            self.assertEqual(item["change"]["actions"], expected)
        for actions in (["update"], ["delete", "create"]):
            rejected = deepcopy(plan)
            service(rejected)["actions"] = actions
            with self.subTest(actions=actions), self.assertRaisesRegex(c.ContractError, "runtime-resource-action"):
                r.validate_plan(rejected)
        rejected = deepcopy(plan)
        next(item for item in rejected["resource_changes"] if item["address"] == r.MAINTENANCE_JOB)["change"]["actions"] = ["update"]
        with self.assertRaisesRegex(c.ContractError, "runtime-resource-action"):
            r.validate_plan(rejected)

    def test_maintenance_wif_and_iam_capabilities_are_exact(self):
        mutations = (
            (r.MAINTENANCE_POOL,
             lambda item: item["change"]["after"].update(mode="TRUST_DOMAIN"),
             "runtime-resource-value-" + r.MAINTENANCE_POOL + "-mode"),
            (r.MAINTENANCE_POOL,
             lambda item: item["change"].update(after_unknown={"mode": True}),
             "runtime-resource-value-" + r.MAINTENANCE_POOL + "-mode"),
            (r.MAINTENANCE_PROVIDER,
             lambda item: item["change"]["after"]["oidc"][0].update(allowed_audiences=["https://example.invalid"]),
             "maintenance-provider-issuer"),
            (r.MAINTENANCE_PROVIDER,
             lambda item: item["change"].update(after_unknown={"oidc": [{"allowed_audiences": True}]}),
             "maintenance-provider-unknown"),
            (r.MAINTENANCE_PROVIDER,
             lambda item: item["change"]["after"]["oidc"][0].update(jwks_json="{}"),
             "runtime-unsupported-option"),
            (r.MAINTENANCE_WIF,
             lambda item: item["change"]["after"].update(condition=[{"expression": "true"}]),
             "runtime-resource-after"),
            (r.MAINTENANCE_FIRESTORE,
             lambda item: item["change"]["after"].update(condition=[{"expression": "true"}]),
             "runtime-resource-after"),
            (r.MAINTENANCE_JOB_INVOKER,
             lambda item: item["change"].update(after_unknown={"condition": True}),
             "maintenance-iam-unknown"),
            (r.MAINTENANCE_JOB_READER,
             lambda item: item["change"].update(after_unknown={"condition": True}),
             "maintenance-iam-unknown"),
            (r.OPERATOR_IMAGE_BINDING,
             lambda item: item["change"]["after"].update(member="serviceAccount:other@" + c.PROJECT + ".iam.gserviceaccount.com"),
             "runtime-resource-value-" + r.OPERATOR_IMAGE_BINDING + "-member"),
            (r.OPERATOR_IMAGE_BINDING,
             lambda item: item["change"]["after"].update(member="serviceAccount:mypage-backend-deploy@" + c.PROJECT + ".iam.gserviceaccount.com"),
             "runtime-resource-value-" + r.OPERATOR_IMAGE_BINDING + "-member"),
            (r.OPERATOR_IMAGE_ACT_AS,
             lambda item: item["change"]["after"].update(role="roles/iam.serviceAccountTokenCreator"),
             "runtime-resource-value-" + r.OPERATOR_IMAGE_ACT_AS + "-role"),
        )
        for address, mutate, check in mutations:
            rejected = fixture(public=True, missing_maintenance=True)
            item = next(item for item in rejected["resource_changes"] if item["address"] == address)
            mutate(item)
            with self.subTest(address=address, check=check), self.assertRaises(c.ContractError) as error:
                r.validate_plan(rejected)
            self.assertEqual(str(error.exception), check)

    def test_noop_revision_must_equal_the_exact_observed_ready_revision(self):
        cases = (
            (r.SERVICE, "mypage-api-ready", "runtime-owned-revision"),
        )
        for address, ready, check in cases:
            plan = fixture()
            item = next(item for item in plan["resource_changes"] if item["address"] == address)
            item["change"]["actions"] = ["no-op"]
            after = item["change"]["after"]
            after["latest_ready_revision"] = ready
            after["template"][0]["revision"] = ready
            after["traffic"][0]["revision"] = ready
            with self.subTest(address=address, revision="ready"):
                r.validate_plan(plan)

            rejected = deepcopy(plan)
            changed = next(item for item in rejected["resource_changes"] if item["address"] == address)
            changed["change"]["after"]["template"][0]["revision"] = ready + "-pinned"
            with self.subTest(address=address, revision="pinned"), self.assertRaises(c.ContractError) as error:
                r.validate_plan(rejected)
            self.assertEqual(str(error.exception), check)

    def test_maintenance_job_image_is_ci_owned_after_bootstrap(self):
        plan = fixture(public=True)
        item = next(item for item in plan["resource_changes"] if item["address"] == r.MAINTENANCE_JOB)
        item["change"]["actions"] = ["no-op"]
        item["change"]["after"]["template"][0]["template"][0]["containers"][0]["image"] = (
            r.REPOSITORY + "@sha256:" + "d" * 64
        )
        self.assertEqual(r.validate_plan(plan),
                         {"resources": len(plan["resource_changes"]), "creates": 11})
        # The dedicated operator package is accepted beside the legacy API package
        # until the first operator release has been verified.
        container = item["change"]["after"]["template"][0]["template"][0]["containers"][0]
        container["image"] = r.OPERATOR_REPOSITORY + "@sha256:" + "d" * 64
        r.validate_plan(plan)
        for foreign in (r.IMAGE_REGISTRY + "other@sha256:" + "d" * 64,
                        r.OPERATOR_REPOSITORY + ":latest"):
            container["image"] = foreign
            with self.subTest(image=foreign), self.assertRaisesRegex(c.ContractError, "^maintenance-job-image$"):
                r.validate_plan(plan)

        # 初回作成だけは、レビュー済みruntime settingsのAPI bootstrap digestと完全一致させる。
        created = fixture(public=True, missing_maintenance=True)
        job = next(item for item in created["resource_changes"] if item["address"] == r.MAINTENANCE_JOB)
        self.assertEqual(job["change"]["after"]["template"][0]["template"][0]["containers"][0]["image"],
                         created["variables"]["runtime_settings"]["value"]["image_digest"])
        self.assertEqual(r.validate_plan(created),
                         {"resources": len(created["resource_changes"]),
                          "creates": len(r.maintenance_resource_contract())})
        for other in (r.REPOSITORY + "@sha256:" + "e" * 64, r.OPERATOR_REPOSITORY + "@sha256:" + "e" * 64):
            rejected = deepcopy(created)
            next(item for item in rejected["resource_changes"] if item["address"] == r.MAINTENANCE_JOB)[
                "change"]["after"]["template"][0]["template"][0]["containers"][0]["image"] = other
            with self.subTest(image=other), self.assertRaisesRegex(c.ContractError, "^maintenance-job-bootstrap-image$"):
                r.validate_plan(rejected)

    def test_job_refresh_treats_provider_null_and_empty_list_as_the_same_unset_list(self):
        plan = fixture(public=True)
        value = r.settings(plan["variables"]["runtime_settings"]["value"])
        job = next(item["change"]["after"] for item in plan["resource_changes"] if item["address"] == r.MAINTENANCE_JOB)
        container = lambda state: state["template"][0]["template"][0]["containers"][0]
        before, after = deepcopy(job), deepcopy(job)
        container(before)["args"] = None
        container(after)["args"] = []
        r.validate_cicd_job_image_refresh(before, after, value)
        for field, changed in (("args", ["--unreviewed"]), ("command", ["/bin/sh"]), ("command", None)):
            moved = deepcopy(after)
            container(moved)[field] = changed
            with self.subTest(field=field), self.assertRaises(c.ContractError):
                r.validate_cicd_job_image_refresh(before, moved, value)

    def test_job_iam_members_accept_the_provider_full_job_path_after_a_read(self):
        bindings = (r.MAINTENANCE_JOB_INVOKER, r.MAINTENANCE_JOB_READER, r.OPERATOR_IMAGE_BINDING)
        plan = fixture(public=True)
        for item in plan["resource_changes"]:
            item["change"]["actions"] = ["no-op"]
            if item["address"] in bindings:
                item["change"]["after"]["name"] = r.MAINTENANCE_JOB_FULL_NAME
        present = {item["address"] for item in plan["resource_changes"]} & set(bindings)
        self.assertEqual(present, set(bindings))
        r.validate_plan(plan)
        for address in sorted(present):
            for wrong in ("projects/" + c.PROJECT + "/locations/" + c.REGION + "/jobs/other-job",
                          "projects/other-project/locations/" + c.REGION + "/jobs/mypage-maintenance-operator",
                          "projects/" + c.PROJECT + "/locations/us-central1/jobs/mypage-maintenance-operator",
                          r.PUBLIC_INVOKER_NAME):
                rejected = deepcopy(plan)
                next(item for item in rejected["resource_changes"] if item["address"] == address)["change"]["after"]["name"] = wrong
                with self.subTest(address=address, wrong=wrong), self.assertRaises(c.ContractError):
                    r.validate_plan(rejected)

    def provider_fix_plan(self):
        plan = fixture(public=True)
        for item in plan["resource_changes"]:
            item["change"]["actions"] = ["no-op"]
        item = next(item for item in plan["resource_changes"] if item["address"] == r.MAINTENANCE_PROVIDER)
        before = deepcopy(item["change"]["after"])
        before.update(attribute_condition=r.maintenance_provider_condition(legacy=True),
                      attribute_mapping=r.maintenance_provider_mapping(legacy=True))
        item["change"].update(actions=["update"], before=before)
        return plan, item

    def test_maintenance_provider_subject_fits_sts_and_requires_the_reusable_job(self):
        mapping = r.maintenance_provider_mapping()
        self.assertEqual(mapping["google.subject"], r.MAINTENANCE_SUBJECT)
        longest = "340900071:mypage-maintenance-development:54093651"
        self.assertLessEqual(len(longest.encode()), 127)
        self.assertIn("assertion.job_workflow_ref == 'kani3camp/youtube-study-space/.github/workflows/"
                      "mypage-maintenance-authenticated.yml@" + c.REF + "'", r.maintenance_provider_condition())
        self.assertNotIn("job_workflow_ref", r.maintenance_provider_condition(legacy=True))

    def test_only_the_reviewed_maintenance_provider_fix_is_accepted_as_an_update(self):
        plan, item = self.provider_fix_plan()
        self.assertTrue(r.reviewed_provider_update(r.MAINTENANCE_PROVIDER, item["change"]))
        self.assertEqual(r.validate_plan(plan), {"resources": len(plan["resource_changes"]), "creates": 0})
        for name, mutate in (
            ("other-before-condition", lambda ch: ch["before"].update(attribute_condition="true")),
            ("other-before-mapping", lambda ch: ch["before"]["attribute_mapping"].update({"attribute.extra": "assertion.sub"})),
            ("only-mapping", lambda ch: ch["before"].update(attribute_condition=r.maintenance_provider_condition())),
            ("after-mapping-extra", lambda ch: ch["after"]["attribute_mapping"].update({"attribute.extra": "assertion.sub"})),
            ("after-condition-widened", lambda ch: ch["after"].update(attribute_condition="true")),
            ("other-attribute", lambda ch: ch["after"].update(disabled=True)),
            ("unknown", lambda ch: ch.update(after_unknown={"attribute_condition": True})),
            ("replace", lambda ch: ch.update(replace_paths=[["attribute_mapping"]])),
            ("delete-create", lambda ch: ch.update(actions=["delete", "create"])),
        ):
            rejected, changed = self.provider_fix_plan()
            mutate(changed["change"])
            with self.subTest(name=name):
                self.assertFalse(r.reviewed_provider_update(r.MAINTENANCE_PROVIDER, changed["change"]))
                with self.assertRaises(c.ContractError):
                    r.validate_plan(rejected)
        self.assertFalse(r.reviewed_provider_update(r.MAINTENANCE_POOL, item["change"]))

    def state_only_plan(self):
        plan = fixture(public=True)
        for item in plan["resource_changes"]:
            item["change"]["actions"] = ["no-op"]
        item = next(item for item in plan["resource_changes"] if item["address"] == r.SERVICE)
        after = item["change"]["after"]
        after["deletion_policy"] = "PREVENT"
        before = deepcopy(after)
        before["deletion_policy"] = None
        item["change"].update(actions=["update"], before=before)
        return plan, item

    def test_only_the_reviewed_service_state_adoption_is_accepted_as_an_update(self):
        plan, item = self.state_only_plan()
        self.assertEqual(r.state_only_service_update(r.SERVICE, item["change"]), {"deletion_policy"})
        self.assertEqual(r.validate_plan(plan), {"resources": len(plan["resource_changes"]), "creates": 0})
        # The provider default recorded in State is adopted the same way.
        default_plan, default_item = self.state_only_plan()
        default_item["change"]["before"]["deletion_policy"] = "DELETE"
        self.assertEqual(r.state_only_service_update(r.SERVICE, default_item["change"]), {"deletion_policy"})
        r.validate_plan(default_plan)
        for mutate in (
            lambda change: change["after"].update(ingress="INGRESS_TRAFFIC_INTERNAL_ONLY"),
            lambda change: change["after"]["template"][0].update(timeout="60s"),
            lambda change: change["after"]["template"][0]["containers"][0].update(image=r.REPOSITORY + "@sha256:" + "e" * 64),
            lambda change: change["after"]["template"][0]["containers"][0]["env"].append({"name": "INJECTED", "value": "x"}),
            lambda change: change["after"]["traffic"][0].update(percent=50),
            lambda change: change["after"].update(deletion_policy="DELETE"),
            lambda change: change["before"].update(deletion_policy="ABANDON"),
            lambda change: change.update(after_unknown={"uri": True}),
            lambda change: change.update(replace_paths=[["name"]]),
            lambda change: change.update(actions=["delete", "create"]),
        ):
            rejected, changed = self.state_only_plan()
            mutate(changed["change"])
            with self.subTest(mutate=mutate):
                self.assertIsNone(r.state_only_service_update(r.SERVICE, changed["change"]))
                with self.assertRaises(c.ContractError):
                    r.validate_plan(rejected)
        # Never for any other resource, even with the same attribute change.
        other = deepcopy(item["change"])
        self.assertIsNone(r.state_only_service_update(r.MAINTENANCE_JOB, other))

    def test_refresh_drift_may_be_adopted_only_with_the_reviewed_state_attribute(self):
        _, item = self.state_only_plan()
        observed = deepcopy(item["change"]["before"])
        drift = {"address": r.SERVICE, "mode": "managed", "provider_name": "registry.terraform.io/hashicorp/google",
                 "change": {"actions": ["update"], "before": deepcopy(observed), "after": observed}}
        plan = {"resource_changes": [item], "resource_drift": [drift]}
        resources = {r.SERVICE: {}}
        c.validate_refresh(plan, resources, r.state_only_service_update)
        with self.assertRaisesRegex(c.ContractError, "^refresh-planned-noop$"):
            c.validate_refresh(plan, resources)
        moved = deepcopy(plan)
        moved["resource_drift"][0]["change"]["after"]["ingress"] = "INGRESS_TRAFFIC_INTERNAL_ONLY"
        with self.assertRaisesRegex(c.ContractError, "^refresh-planned-state$"):
            c.validate_refresh(moved, resources, r.state_only_service_update)

    RETIRED_ENV = [{"name": "MYPAGE_PRIVACY_VERSION", "value": "dev-draft-p"},
                   {"name": "MYPAGE_TERMS_VERSION", "value": "dev-draft-t"}]

    def retired_env_plan(self, *, drift=False):
        """既存Serviceの旧同意版env 2個だけをTerraformが外すPlan（他資源はno-op）。"""
        plan = fixture(public=True)
        for item in plan["resource_changes"]:
            item["change"]["actions"] = ["no-op"]
        item = next(item for item in plan["resource_changes"] if item["address"] == r.SERVICE)
        after = item["change"]["after"]
        after.update(uid="fixed-service-uid")
        after["template"][0]["containers"][0]["image"] = r.REPOSITORY + "@sha256:" + "c" * 64
        before = deepcopy(after)
        env = before["template"][0]["containers"][0]["env"]
        signer = next(i for i, entry in enumerate(env) if entry["name"] == "MYPAGE_SIGNER_EMAIL")
        env[signer + 1:signer + 1] = deepcopy(self.RETIRED_ENV)
        before.update(etag="synthetic-etag", generation="6", observed_generation="6", reconciling=False,
                      latest_ready_revision="mypage-api-00006-abc", latest_created_revision="mypage-api-00006-abc")
        # 更新で値が決まらない出力専用属性はafterに無く、after_unknownでtrueになる。
        item["change"].update(actions=["update"], before=before, after_unknown={
            "etag": True, "generation": True, "observed_generation": True, "reconciling": True,
            "latest_ready_revision": True, "latest_created_revision": True})
        if drift:
            # CI/CDが配備した新しいimageをrefreshで観測し、計画はその状態から始まる。
            state = deepcopy(before)
            state.update(generation="1", observed_generation="1")
            state["template"][0]["containers"][0]["image"] = value_image = r.REPOSITORY + "@sha256:" + "a" * 64
            self.assertNotEqual(value_image, after["template"][0]["containers"][0]["image"])
            plan["resource_drift"] = [{"address": r.SERVICE, "mode": "managed",
                                       "provider_name": "registry.terraform.io/hashicorp/google",
                                       "change": {"actions": ["update"], "before": state, "after": deepcopy(before)}}]
        return plan, item

    def test_only_the_exact_retired_consent_env_removal_is_accepted_as_an_update(self):
        for drift in (False, True):
            plan, item = self.retired_env_plan(drift=drift)
            self.assertEqual(r.retired_env_removal(r.SERVICE, item["change"]),
                             {"template", "etag", "generation", "observed_generation", "reconciling",
                              "latest_ready_revision", "latest_created_revision"})
            saved = deepcopy(plan)
            with self.subTest(drift=drift):
                self.assertEqual(r.validate_plan(plan), {"resources": len(plan["resource_changes"]), "creates": 0})
                self.assertEqual(plan, saved)
        # 位置に依らず、2変数がそろって外れるなら同じ遷移として扱う。
        plan, item = self.retired_env_plan()
        env = item["change"]["before"]["template"][0]["containers"][0]["env"]
        env[:] = [e for e in env if e["name"] not in r.RETIRED_SERVICE_ENV] + deepcopy(self.RETIRED_ENV)
        self.assertIsNotNone(r.retired_env_removal(r.SERVICE, item["change"]))
        r.validate_plan(plan)

    def test_retired_consent_env_removal_combined_with_any_other_change_is_rejected(self):
        before_env = lambda ch: ch["before"]["template"][0]["containers"][0]["env"]
        after_env = lambda ch: ch["after"]["template"][0]["containers"][0]["env"]
        for name, mutate in (
            ("image", lambda ch: ch["after"]["template"][0]["containers"][0].update(image=r.REPOSITORY + "@sha256:" + "e" * 64)),
            ("other-env-value", lambda ch: after_env(ch)[0].update(value="other")),
            ("other-env-added", lambda ch: after_env(ch).append({"name": "INJECTED", "value": "x"})),
            ("other-env-removed", lambda ch: after_env(ch).pop(0)),
            ("other-env-reordered", lambda ch: after_env(ch).reverse()),
            ("secret-version", lambda ch: after_env(ch)[-1]["value_source"][0]["secret_key_ref"][0].update(version="latest")),
            ("timeout", lambda ch: ch["after"]["template"][0].update(timeout="60s")),
            ("ingress", lambda ch: ch["after"].update(ingress="INGRESS_TRAFFIC_INTERNAL_ONLY")),
            ("traffic", lambda ch: ch["after"]["traffic"][0].update(percent=50)),
            ("deletion-policy", lambda ch: ch["after"].update(deletion_policy="DELETE")),
            ("uid", lambda ch: ch["after"].update(uid="other-service")),
            ("config-unknown", lambda ch: ch["after_unknown"].update(template=[{"containers": [{"env": True}]}])),
            ("uri-unknown", lambda ch: ch["after_unknown"].update(uri=True)),
            ("only-one-removed", lambda ch: after_env(ch).append(deepcopy(self.RETIRED_ENV[1]))),
            ("both-kept", lambda ch: after_env(ch).extend(deepcopy(self.RETIRED_ENV))),
            ("only-one-in-state", lambda ch: before_env(ch).remove(self.RETIRED_ENV[0])),
            ("duplicate-in-state", lambda ch: before_env(ch).append(deepcopy(self.RETIRED_ENV[0]))),
            ("secret-backed-in-state", lambda ch: next(e for e in before_env(ch) if e["name"] == "MYPAGE_TERMS_VERSION").update(
                value_source=[{"secret_key_ref": [{"secret": "mypage-oauth-client-secret", "version": "2"}]}])),
            ("replace-paths", lambda ch: ch.update(replace_paths=[["template"]])),
            ("delete-create", lambda ch: ch.update(actions=["delete", "create"])),
            ("create-delete", lambda ch: ch.update(actions=["create", "delete"])),
            ("importing", lambda ch: ch.update(importing={"id": "x"})),
        ):
            rejected, changed = self.retired_env_plan()
            mutate(changed["change"])
            with self.subTest(name=name):
                self.assertIsNone(r.retired_env_removal(r.SERVICE, changed["change"]))
                with self.assertRaises(c.ContractError):
                    r.validate_plan(rejected)
        # Never for any other resource.
        _, item = self.retired_env_plan()
        self.assertIsNone(r.retired_env_removal(r.MAINTENANCE_JOB, item["change"]))

    def test_retired_consent_env_allowance_expires_once_the_env_is_gone(self):
        # 2変数が消えた後のServiceでは一致する遷移が無く、通常のno-op契約に戻る。
        _, item = self.retired_env_plan()
        gone = deepcopy(item["change"])
        gone["before"]["template"][0]["containers"][0]["env"] = deepcopy(
            gone["after"]["template"][0]["containers"][0]["env"])
        self.assertIsNone(r.retired_env_removal(r.SERVICE, gone))
        # State に旧envが残ったままのno-op（削除しないPlan）は受け入れない。
        plan, item = self.retired_env_plan()
        item["change"].update(actions=["no-op"], after=deepcopy(item["change"]["before"]), after_unknown={})
        with self.assertRaisesRegex(c.ContractError, "^runtime-environment-set$"):
            r.validate_plan(plan)
        # refreshで観測しただけ（Planが外さない）でも同じく拒否する。
        plan, item = self.retired_env_plan(drift=True)
        item["change"].update(actions=["no-op"], after=deepcopy(item["change"]["before"]), after_unknown={})
        with self.assertRaisesRegex(c.ContractError, "^runtime-environment-set$"):
            r.validate_plan(plan)
        # 外すupdateは、refresh後のStateから始まらなければならない。
        plan, item = self.retired_env_plan(drift=True)
        plan["resource_drift"][0]["change"]["after"]["etag"] = "other-etag"
        with self.assertRaisesRegex(c.ContractError, "^runtime-retired-environment-refresh$"):
            r.validate_plan(plan)

    def test_only_a_pinned_secret_version_change_is_accepted_as_an_update(self):
        for drift in (False, True):
            for name, old, new in (("new-oauth-client", ("1", "2", "3"), ("7", "8", "3")),
                                   ("rollback", ("7", "8", "3"), ("1", "2", "3")),
                                   ("one-secret", ("1", "2", "3"), ("1", "9", "3")),
                                   ("api-key", ("1", "2", "3"), ("1", "2", "10"))):
                plan, item = rotation_plan(drift=drift, old=old, new=new)
                with self.subTest(drift=drift, name=name):
                    self.assertEqual(r.secret_version_rotation(r.SERVICE, item["change"]),
                                     {"template", "etag", "generation", "observed_generation", "reconciling",
                                      "latest_ready_revision", "latest_created_revision"})
                    saved = deepcopy(plan)
                    self.assertEqual(r.validate_plan(plan), {"resources": len(plan["resource_changes"]), "creates": 0})
                    self.assertEqual(plan, saved)
                    # 要約には、版が変わるenvだけが差し替え前後の版番号つきで出る。
                    self.assertEqual(r.secret_version_changes(plan), [
                        {"env": env, "before": before, "after": after}
                        for env, before, after in zip(r.PINNED_SECRET_ENV, old, new) if before != after])

    def test_secret_version_change_combined_with_any_other_change_is_rejected(self):
        after_env = lambda ch: ch["after"]["template"][0]["containers"][0]["env"]
        after_ref = lambda ch, name: next(e for e in after_env(ch) if e["name"] == name)["value_source"][0]["secret_key_ref"][0]
        for name, mutate in (
            ("image", lambda ch: ch["after"]["template"][0]["containers"][0].update(image=r.REPOSITORY + "@sha256:" + "e" * 64)),
            ("other-env-value", lambda ch: after_env(ch)[0].update(value="other")),
            ("other-env-added", lambda ch: after_env(ch).append({"name": "INJECTED", "value": "x"})),
            ("other-env-removed", lambda ch: after_env(ch).pop(0)),
            ("env-reordered", lambda ch: after_env(ch).reverse()),
            ("latest", lambda ch: after_ref(ch, "MYPAGE_OAUTH_CLIENT_ID").update(version="latest")),
            ("other-secret", lambda ch: after_ref(ch, "MYPAGE_OAUTH_CLIENT_ID").update(secret="mypage-oauth-client-secret")),
            ("plain-payload", lambda ch: next(e for e in after_env(ch) if e["name"] == "MYPAGE_OAUTH_CLIENT_SECRET").update(value="raw")),
            ("timeout", lambda ch: ch["after"]["template"][0].update(timeout="60s")),
            ("service-account", lambda ch: ch["after"]["template"][0].update(service_account="other@example.invalid")),
            ("ingress", lambda ch: ch["after"].update(ingress="INGRESS_TRAFFIC_INTERNAL_ONLY")),
            ("traffic", lambda ch: ch["after"]["traffic"][0].update(percent=50)),
            ("deletion-policy", lambda ch: ch["after"].update(deletion_policy="DELETE")),
            ("uid", lambda ch: ch["after"].update(uid="other-service")),
            ("config-unknown", lambda ch: ch["after_unknown"].update(template=[{"containers": [{"env": True}]}])),
            ("uri-unknown", lambda ch: ch["after_unknown"].update(uri=True)),
            ("replace-paths", lambda ch: ch.update(replace_paths=[["template"]])),
            ("delete-create", lambda ch: ch.update(actions=["delete", "create"])),
            ("create-delete", lambda ch: ch.update(actions=["create", "delete"])),
            ("importing", lambda ch: ch.update(importing={"id": "x"})),
        ):
            rejected, changed = rotation_plan()
            mutate(changed["change"])
            with self.subTest(name=name):
                self.assertIsNone(r.secret_version_rotation(r.SERVICE, changed["change"]))
                with self.assertRaises(c.ContractError):
                    r.validate_plan(rejected)
        # Never for any other resource.
        _, item = rotation_plan()
        self.assertIsNone(r.secret_version_rotation(r.MAINTENANCE_JOB, item["change"]))

    def test_secret_version_change_must_be_the_only_change_in_the_plan(self):
        """版の差し替えと同じPlanに、ほかの資源の作成・更新・取り込みを混ぜない。"""
        def item(plan, address):
            return next(x for x in plan["resource_changes"] if x["address"] == address)

        def provider_update(plan):
            fixed, provider = self.provider_fix_plan()
            item(plan, r.MAINTENANCE_PROVIDER)["change"] = provider["change"]

        accessor = c.MODULE + ".google_secret_manager_secret_iam_member.oauth_client_id_runtime"
        for name, mutate in (
            ("secret-accessor-create", lambda p: item(p, accessor)["change"].update(actions=["create"])),
            ("firestore-iam-create", lambda p: item(p, r.FIRESTORE)["change"].update(actions=["create"])),
            ("maintenance-provider-update", provider_update),
            ("public-invoker-import", lambda p: item(p, r.INVOKER)["change"].update(importing={"id": r.PUBLIC_INVOKER_IMPORT_ID})),
            ("other-replace-paths", lambda p: item(p, r.FIRESTORE)["change"].update(replace_paths=[["member"]])),
            ("other-moved", lambda p: item(p, r.FIRESTORE).update(previous_address=r.FIRESTORE + "x")),
            ("second-rotation", lambda p: p["resource_changes"].append(deepcopy(item(p, r.SERVICE)))),
            ("rotating-service-moved", lambda p: item(p, r.SERVICE).update(
                previous_address=c.MODULE + ".google_cloud_run_v2_service.old_api[0]")),
            ("rotating-service-deposed", lambda p: item(p, r.SERVICE).update(deposed="00000001")),
        ):
            for drift in (False, True):
                plan, _ = rotation_plan(drift=drift)
                mutate(plan)
                with self.subTest(name=name, drift=drift):
                    with self.assertRaisesRegex(c.ContractError, "^runtime-secret-rotation-alone$"):
                        r.validate_secret_rotation_scope(plan)
                    with self.assertRaises(c.ContractError):
                        r.validate_plan(plan)
        # root outputの作成・更新・削除も、差し替えと同じPlanに混ぜない。
        for actions in (["create"], ["update"], ["delete"]):
            for drift in (False, True):
                plan, _ = rotation_plan(drift=drift)
                plan["output_changes"] = {"environment": {"actions": ["no-op"]}, "service_url": {"actions": actions}}
                with self.subTest(output=actions, drift=drift):
                    with self.assertRaisesRegex(c.ContractError, "^runtime-secret-rotation-outputs$"):
                        r.validate_secret_rotation_scope(plan)
                    with self.assertRaises(c.ContractError):
                        r.validate_plan(plan)
        plan, _ = rotation_plan()
        plan["output_changes"] = {"environment": {"actions": ["no-op"]}, "service_url": {"actions": ["no-op"]}}
        self.assertIs(r.validate_secret_rotation_scope(plan), True)
        # 差し替えだけのPlanは範囲内。差し替えを含まないPlanは、この検査の対象外。
        plan, _ = rotation_plan()
        self.assertIs(r.validate_secret_rotation_scope(plan), True)
        self.assertIs(r.validate_secret_rotation_scope(self.provider_fix_plan()[0]), False)

    def test_secret_version_change_must_match_the_runtime_settings(self):
        # Planの版がruntime_settingsと食い違えば、updateの形が正しくても止める。
        plan, _ = rotation_plan()
        plan["variables"]["runtime_settings"]["value"]["oauth_client_id_version"] = "6"
        with self.assertRaisesRegex(c.ContractError, "^runtime-secret-pinned$"):
            r.validate_plan(plan)
        # 版が変わらないupdateは、この遷移に当たらない。
        _, item = rotation_plan(old=("1", "2", "3"), new=("1", "2", "3"))
        self.assertIsNone(r.secret_version_rotation(r.SERVICE, item["change"]))

    def test_secret_version_changed_outside_terraform_is_still_rejected(self):
        # コンソールやgcloudで版を変えた場合はrefreshのdriftとして現れ、受け入れない。
        plan, item = rotation_plan(drift=True)
        observation = plan["resource_drift"][0]["change"]
        observation["after"] = r.with_secret_versions(observation["after"], {
            "oauth_client_id_version": "7", "oauth_client_secret_version": "8", "youtube_api_key_version": "3"})
        item["change"]["before"] = deepcopy(observation["after"])
        item["change"].update(actions=["no-op"], after=deepcopy(observation["after"]), after_unknown={})
        # runtime_settingsを同じ版にそろえても、観測の前後でSecret参照が変わったことで止まる。
        with self.assertRaisesRegex(c.ContractError, "^runtime-(secret-pinned|refresh-env)$"):
            r.validate_plan(plan)
        # Terraform外で戻された版を、Terraformの差し替えで上書きする形でも受け入れない。
        plan, item = rotation_plan(drift=True)
        observation = plan["resource_drift"][0]["change"]
        observation["before"] = r.with_secret_versions(observation["before"], {
            "oauth_client_id_version": "7", "oauth_client_secret_version": "8", "youtube_api_key_version": "3"})
        self.assertIsNotNone(r.secret_version_rotation(r.SERVICE, item["change"]))
        with self.assertRaisesRegex(c.ContractError, "^runtime-(secret-pinned|refresh-env)$"):
            r.validate_plan(plan)
        # 差し替えのupdateは、refresh後のStateから始まらなければならない。
        plan, item = rotation_plan(drift=True)
        plan["resource_drift"][0]["change"]["after"]["etag"] = "other-etag"
        with self.assertRaisesRegex(c.ContractError, "^runtime-secret-rotation-refresh$"):
            r.validate_plan(plan)

    def noop_plan(self, public=True):
        plan = fixture(public)
        for item in plan["resource_changes"]:
            item["change"]["actions"] = ["no-op"]
        return plan

    def test_legacy_backend_job_release_bindings_are_removed_from_the_contract(self):
        resources = r.maintenance_resource_contract()
        self.assertNotIn(r.MAINTENANCE_IMAGE_BINDING, resources)
        self.assertNotIn(r.MAINTENANCE_IMAGE_ACT_AS, resources)
        self.assertIn(r.MAINTENANCE_IMAGE_ROLE, resources)
        self.assertIn(r.OPERATOR_IMAGE_BINDING, resources)
        self.assertIn(r.OPERATOR_IMAGE_ACT_AS, resources)
        text = (ROOT / "infra/mypage-platform/modules/runtime/main.tf").read_text()
        self.assertNotIn('"maintenance_image_release_act_as"', text)
        self.assertNotIn('resource "google_cloud_run_v2_job_iam_member" "maintenance_image_release"', text)
        # The Backend deployer never regains any access to the maintenance Job or its runtime SA.
        for block in text.split('\nresource "')[1:]:
            if block.startswith(("google_cloud_run_v2_job_iam_member", "google_service_account_iam_member\" \"operator")):
                self.assertNotIn("backend_deployer", block)
                self.assertNotIn("mypage-backend-deploy", block)

    def test_operator_image_resources_cannot_be_deleted(self):
        base = self.noop_plan()
        for address in (r.OPERATOR_IMAGE_BINDING, r.OPERATOR_IMAGE_ACT_AS, r.MAINTENANCE_IMAGE_ROLE):
            rejected = deepcopy(base)
            next(x for x in rejected["resource_changes"] if x["address"] == address)["change"]["actions"] = ["delete"]
            with self.subTest(address=address), self.assertRaises(c.ContractError):
                r.validate_plan(rejected)

    def test_only_the_operator_deployer_releases_the_job_image_in_both_environments(self):
        value = r.settings(json.loads((ROOT / "infra/mypage-platform/environments/dev/tests/runtime-settings.fixture.json").read_text()))
        for target in ("development", "production"):
            with self.subTest(target=target), patch.object(r.c, "TARGET", target):
                resources = r.maintenance_resource_contract(value)
                self.assertIn(r.MAINTENANCE_IMAGE_ROLE, resources)
                self.assertIn(r.OPERATOR_IMAGE_BINDING, resources)
                self.assertIn(r.OPERATOR_IMAGE_ACT_AS, resources)
                self.assertNotIn(r.MAINTENANCE_IMAGE_BINDING, resources)
                self.assertNotIn(r.MAINTENANCE_IMAGE_ACT_AS, resources)
                self.assertTrue(resources[r.OPERATOR_IMAGE_BINDING]["member"].startswith("serviceAccount:mypage-operator-deploy@"))

    def test_release_identities_are_declared_only_for_production(self):
        self.assertEqual(r.release_resource_contract(), {})
        self.assertFalse(set(r.resource_contract(runtime=True, public=True)) &
                         {address for group in (r.RELEASE_SA, r.RELEASE_POOL, r.RELEASE_PROVIDER, r.RELEASE_FEDERATION)
                          for address in group.values()})

    def test_runtime_with_and_without_public_invoker_has_exact_resources_and_pinned_secrets(self):
        for public in (False, True):
            plan = fixture(public)
            size = len(plan["resource_changes"])
            self.assertEqual(r.validate_plan(plan), {"resources": size, "creates": 11})
            for item in plan["resource_changes"]:
                item["change"]["actions"] = ["no-op"]
            self.assertEqual(r.validate_plan(plan), {"resources": size, "creates": 0})

    def test_without_runtime_settings_only_the_base_resources_are_admitted(self):
        runtime = fixture()
        base = deepcopy(runtime)
        base["variables"] = {"runtime_settings": {"value": None}, "public_invoker": {"value": False}}
        base["resource_changes"] = [item for item in runtime["resource_changes"] if item["address"] in c.resource_contract()]
        self.assertEqual(r.validate_plan(base), {"resources": len(c.resource_contract()), "creates": len(c.resource_contract())})
        self.assertEqual(set(r.plan_resources(base)), set(c.resource_contract()))
        # Runtime resources never appear without the reviewed runtime settings.
        for address in (r.SERVICE, r.MAINTENANCE_JOB, r.FIRESTORE, r.MAINTENANCE_POOL):
            rejected = deepcopy(base)
            rejected["resource_changes"].append(next(item for item in runtime["resource_changes"] if item["address"] == address))
            with self.subTest(address=address), self.assertRaisesRegex(c.ContractError, "^resource-address-mode$"):
                r.validate_plan(rejected)
        # The owner-managed public invoker can only be adopted together with the Service.
        for public in (True, "true", 1):
            rejected = deepcopy(base)
            rejected["variables"]["public_invoker"]["value"] = public
            with self.subTest(public=public), self.assertRaisesRegex(c.ContractError, "^plan-public-invoker$"):
                r.validate_plan(rejected)
        with self.assertRaisesRegex(c.ContractError, "^runtime-public-without-service$"):
            r.resource_contract(runtime=False, public=True)

    def test_runtime_desired_state_can_reconcile_exact_missing_maintenance_boundary(self):
        plan = fixture()
        maintenance = set(r.maintenance_resource_contract())
        for item in plan["resource_changes"]:
            item["change"]["actions"] = ["create"] if item["address"] in maintenance else ["no-op"]
            if item["address"] in {r.MAINTENANCE_ROLE, r.MAINTENANCE_IMAGE_ROLE} and item["change"]["actions"] == ["create"]:
                item["change"]["after"].pop("deleted", None)
        self.assertEqual(r.validate_plan(plan),
                         {"resources": len(plan["resource_changes"]), "creates": len(maintenance)})

        rejected = deepcopy(plan)
        binding = next(item for item in rejected["resource_changes"]
                       if item["address"] == r.OPERATOR_IMAGE_BINDING)
        binding["change"]["after"]["role"] = "roles/run.admin"
        with self.assertRaises(ValueError):
            r.validate_plan(rejected)

    def test_only_exact_owner_public_member_can_be_imported_without_cloud_writes(self):
        plan = fixture(public=True)
        self.assertEqual(r.public_invoker_import_config(), 'import {\n  to = ' + r.INVOKER + '\n  id = "' + r.PUBLIC_INVOKER_IMPORT_ID + '"\n}\n')
        qualified = deepcopy(plan)
        next(x['change'] for x in qualified['resource_changes'] if x['address'] == r.INVOKER)['after']['name'] = r.PUBLIC_INVOKER_NAME
        self.assertEqual(r.validate_plan(qualified), {'resources': len(qualified['resource_changes']), 'creates': 11})
        for mutate in (
            lambda p: next(x['change'] for x in p['resource_changes'] if x['address'] == r.INVOKER).update(actions=['create']),
            lambda p: next(x['change'] for x in p['resource_changes'] if x['address'] == r.INVOKER).update(importing={'id': 'private-other-resource'}),
            lambda p: next(x['change'] for x in p['resource_changes'] if x['address'] == r.INVOKER)['after'].update(role='roles/run.admin'),
            lambda p: next(x['change'] for x in p['resource_changes'] if x['address'] == r.INVOKER)['after'].update(member='allAuthenticatedUsers'),
        ):
            rejected = deepcopy(plan)
            mutate(rejected)
            with self.subTest(mutation=mutate), self.assertRaises(ValueError):
                r.validate_plan(rejected)
        key = 'private-key-for-synthetic-tests-only'
        other = deepcopy(plan)
        next(x['change'] for x in other['resource_changes'] if x['address'] == r.INVOKER).pop('importing')
        self.assertNotEqual(c.commitment(plan, 'state-version', 'a' * 40, key),
                            c.commitment(other, 'state-version', 'a' * 40, key))

    def test_ci_owned_image_drift_allows_multiple_revisions_without_terraform_update(self):
        plan = fixture(public=True)
        for item in plan["resource_changes"]:
            item["change"]["actions"] = ["no-op"]
            item["change"].pop("importing", None)
        settings = plan["variables"]["runtime_settings"]["value"]
        settings["hosting_backend_host"] = "mypage-api-observed-et.a.run.app"
        after = service(plan)["after"]
        after["template"][0]["containers"][0]["env"].append({
            "name": "MYPAGE_HOSTING_BACKEND_HOST", "value": settings["hosting_backend_host"]
        })
        before = deepcopy(after)
        before.update(uid="fixed-service-uid", generation="1")
        after.update(uid="fixed-service-uid", generation="6")
        after["template"][0]["containers"][0]["image"] = r.REPOSITORY + "@sha256:" + "c" * 64
        drift = deepcopy(next(item for item in plan["resource_changes"] if item["address"] == r.SERVICE))
        drift["change"].update(actions=["update"], before=before)

        job_item = next(item for item in plan["resource_changes"] if item["address"] == r.MAINTENANCE_JOB)
        job_before = deepcopy(job_item["change"]["after"])
        job_item["change"]["after"]["template"][0]["template"][0]["containers"][0]["image"] = (
            r.REPOSITORY + "@sha256:" + "d" * 64
        )
        job_drift = deepcopy(job_item)
        job_drift["change"].update(actions=["update"], before=job_before)
        plan["resource_drift"] = [drift, job_drift]
        saved = deepcopy(plan)
        self.assertEqual(r.validate_plan(plan),
                         {"resources": len(plan["resource_changes"]), "creates": 0})
        self.assertEqual(plan, saved)
        # Once Terraform has refreshed the state, it must not restore the old
        # bootstrap digest on a subsequent infrastructure Plan either.
        stable = deepcopy(plan)
        stable.pop("resource_drift")
        self.assertEqual(r.validate_plan(stable),
                         {"resources": len(plan["resource_changes"]), "creates": 0})
        def bad(mutator):
            candidate = deepcopy(plan)
            mutator(candidate)
            with self.assertRaises(ValueError):
                r.validate_plan(candidate)
        bad(lambda p: p["resource_drift"][0]["change"]["before"]["template"][0]["containers"][0]["env"][0].update(value="injected"))
        bad(lambda p: p["resource_drift"][0]["change"]["before"].update(uid="other-service"))
        bad(lambda p: p["resource_drift"][0]["change"]["after"].update(generation="1"))
        bad(lambda p: p["resource_drift"][0]["change"]["after"]["template"][0]["containers"][0].update(image="other/registry@sha256:" + "f" * 64))
        bad(lambda p: p["resource_drift"][1]["change"]["before"]["template"][0]["template"][0]["containers"][0]["env"][0].update(value="wrong-project"))
        bad(lambda p: service(p).update(actions=["update"]))
        bad(lambda p: p["resource_drift"][0]["change"]["after"]["template"][0]["containers"][0]["env"][0].update(value="unreviewed"))
        # Unknown/mismatched planned after cannot be used to bypass refresh.
        bad(lambda p: p["resource_drift"][0]["change"].update(after_unknown={"template": True}))


    def test_owner_added_hosting_backend_host_is_adopted_as_the_only_env_addition(self):
        # A new environment creates the Service before its *.a.run.app host is known.
        # The owner then adds only MYPAGE_HOSTING_BACKEND_HOST and records the same
        # value in the runtime settings; the next Plan adopts it without an update.
        plan = fixture(public=True)
        for item in plan["resource_changes"]:
            item["change"]["actions"] = ["no-op"]
            item["change"].pop("importing", None)
        settings = plan["variables"]["runtime_settings"]["value"]
        settings["hosting_backend_host"] = "mypage-api-observed-et.a.run.app"
        after = service(plan)["after"]
        before = deepcopy(after)
        before.update(uid="fixed-service-uid", generation="1")
        after.update(uid="fixed-service-uid", generation="2")
        after["template"][0]["containers"][0]["env"].append({
            "name": "MYPAGE_HOSTING_BACKEND_HOST", "value": settings["hosting_backend_host"]
        })
        drift = deepcopy(next(item for item in plan["resource_changes"] if item["address"] == r.SERVICE))
        drift["change"].update(actions=["update"], before=before)
        plan["resource_drift"] = [drift]
        self.assertEqual(r.validate_plan(deepcopy(plan)),
                         {"resources": len(plan["resource_changes"]), "creates": 0})
        for mutate in (
            # Any other env addition alongside the host stays rejected.
            lambda p: p["resource_drift"][0]["change"]["after"]["template"][0]["containers"][0]["env"].append(
                {"name": "MYPAGE_UNREVIEWED", "value": "x"}),
            # The added host must equal the reviewed runtime settings value.
            lambda p: p["resource_drift"][0]["change"]["after"]["template"][0]["containers"][0]["env"][-1].update(
                value="mypage-api-other-et.a.run.app"),
        ):
            rejected = deepcopy(plan)
            mutate(rejected)
            with self.subTest(mutation=mutate), self.assertRaises(ValueError):
                r.validate_plan(rejected)

    def test_security_capacity_image_and_environment_changes_are_rejected(self):
        changes = [
            lambda a: a.update(invoker_iam_disabled=True),
            lambda a: a["scaling"][0].update(max_instance_count=10),
            lambda a: a["template"][0].update(service_account="other@" + c.PROJECT + ".iam.gserviceaccount.com"),
            lambda a: a["template"][0]["containers"][0].update(image=r.REPOSITORY + ":latest"),
            lambda a: a["template"][0]["containers"][0].update(command=["/other-binary"]),
            lambda a: a["template"][0]["containers"][0]["env"].append({"name": "FIRESTORE_EMULATOR_HOST", "value": "other"}),
            lambda a: a["template"][0]["containers"][0]["env"][-1]["value_source"][0]["secret_key_ref"][0].update(version="latest"),
        ]
        for mutate in changes:
            plan = fixture()
            mutate(service(plan)["after"])
            with self.subTest(mutation=mutate), self.assertRaises(ValueError):
                r.validate_plan(plan)

    def test_updates_unknowns_new_resources_and_public_access_in_private_mode_stop(self):
        for mutate in (
            lambda p: service(p).update(actions=["update"]),
            lambda p: service(p).update(after_unknown={"template": [{"containers": [{"env": True}]}]}),
            lambda p: p["resource_changes"].append(deepcopy(fixture(public=True)["resource_changes"][-1])),
            lambda p: p.update(resource_drift=[{"address": r.SERVICE}]),
        ):
            plan = fixture()
            mutate(plan)
            with self.subTest(mutation=mutate), self.assertRaises(ValueError):
                r.validate_plan(plan)

    def test_image_job_cannot_obtain_state_credentials_or_run_as_other_source(self):
        env = {"GITHUB_REPOSITORY": c.REPOSITORY, "GITHUB_REPOSITORY_ID": "340900071", "GITHUB_REPOSITORY_OWNER_ID": "54093651",
               "GITHUB_EVENT_NAME": "workflow_dispatch", "GITHUB_ACTOR": "kani3camp", "GITHUB_ACTOR_ID": "54093651",
               "GITHUB_TRIGGERING_ACTOR": "kani3camp", "GITHUB_RUN_ATTEMPT": "1", "GITHUB_REF": c.REF,
               "GITHUB_WORKFLOW_REF": c.IMAGE_COMPONENTS["api"]["caller"], "TF_WORKSPACE": "default", "GITHUB_SHA": "a" * 40,
               "MYPAGE_EXPECTED_SHA": "a" * 40, "MYPAGE_MODE": "image-build", "MYPAGE_ROLE": "apply",
               "MYPAGE_IMAGE_COMPONENT": "api",
               "MYPAGE_GCP_SERVICE_ACCOUNT": "mypage-foundation-apply@" + c.PROJECT + ".iam.gserviceaccount.com",
               "MYPAGE_GCP_WIF_PROVIDER": "projects/123456789/locations/global/workloadIdentityPools/mypage-foundation/providers/github-actions"}
        image_ops.preflight(env)
        for key, bad in (("AWS_ACCESS_KEY_ID", "synthetic"), ("GITHUB_EVENT_NAME", "pull_request"),
                         ("GITHUB_RUN_ATTEMPT", "2"), ("MYPAGE_EXPECTED_SHA", "b" * 40), ("MYPAGE_ROLE", "plan")):
            with self.subTest(field=key), self.assertRaises(ValueError):
                image_ops.preflight(env | {key: bad})
        with self.assertRaises(ValueError):
            c.context(env, "apply")


    def metadata_item(self, plan, address):
        return next(item for item in plan["resource_changes"] if item["address"] == address)

    def test_existing_runtime_can_add_only_the_exact_metadata_cleanup_boundary(self):
        plan = fixture(public=True, missing_metadata=True)
        metadata = set(r.metadata_cleanup_resource_contract())
        self.assertEqual(len(metadata), 14)
        self.assertEqual(r.validate_plan(plan), {"resources": len(plan["resource_changes"]), "creates": len(metadata)})
        for item in plan["resource_changes"]:
            self.assertEqual(item["change"]["actions"], ["create"] if item["address"] in metadata else ["no-op"])
        # 既存のmaintenance JobとSAの設定・権限は変えない（更新・置換は拒否）。
        for address in (r.MAINTENANCE_JOB, r.MAINTENANCE_OPERATOR_SA, r.MAINTENANCE_ROLE, r.MAINTENANCE_FIRESTORE,
                        r.OPERATOR_IMAGE_BINDING, r.SERVICE):
            for actions in (["update"], ["delete", "create"]):
                rejected = deepcopy(plan)
                self.metadata_item(rejected, address)["change"]["actions"] = actions
                with self.subTest(address=address, actions=actions), self.assertRaises(c.ContractError):
                    r.validate_plan(rejected)
        for address in metadata:
            rejected = deepcopy(plan)
            rejected["resource_changes"] = [item for item in rejected["resource_changes"] if item["address"] != address]
            with self.subTest(missing=address), self.assertRaisesRegex(c.ContractError, "^runtime-resource-set$"):
                r.validate_plan(rejected)
            for actions in (["update"], ["delete", "create"]):
                rejected = deepcopy(plan)
                self.metadata_item(rejected, address)["change"]["actions"] = actions
                with self.subTest(address=address, actions=actions), \
                     self.assertRaisesRegex(c.ContractError, "^runtime-resource-action$"):
                    r.validate_plan(rejected)

    def link_removal_plan(self):
        """既存のruntimeに、連携を消す権限だけを足すPlan。"""
        plan = fixture(public=True)
        added = set(r.link_removal_resource_contract())
        for item in plan["resource_changes"]:
            if item["address"] in added:
                item["change"]["actions"] = ["create"]
                item["change"]["after"].pop("deleted", None)
            else:
                item["change"]["actions"] = ["no-op"]
        return plan

    def test_existing_runtime_can_add_only_the_link_removal_permissions(self):
        plan = self.link_removal_plan()
        self.assertEqual(r.validate_plan(plan)["creates"], 3)
        contract = r.link_removal_resource_contract()
        self.assertEqual(contract[r.LINK_REMOVAL_ROLE]["permissions"], ["datastore.entities.delete", "firebaseauth.users.delete"])
        self.assertEqual({values["member"] for address, values in contract.items() if address != r.LINK_REMOVAL_ROLE}, {
            "serviceAccount:" + c.EMAIL, "serviceAccount:mypage-metadata-cleanup@" + c.PROJECT + ".iam.gserviceaccount.com"})
        api, cleanup = r.LINK_REMOVAL_MEMBERS
        maintenance_sa = "serviceAccount:mypage-maintenance-job@" + c.PROJECT + ".iam.gserviceaccount.com"
        for address, change in (
            (r.LINK_REMOVAL_ROLE, {"permissions": ["datastore.entities.delete", "firebaseauth.users.delete", "firebaseauth.users.update"]}),
            (r.LINK_REMOVAL_ROLE, {"permissions": ["datastore.entities.delete"]}),
            (r.LINK_REMOVAL_ROLE, {"deletion_policy": "DELETE"}),
            (r.LINK_REMOVAL_ROLE, {"deleted": True}),
            (api, {"role": "roles/firebaseauth.admin"}),
            (api, {"member": maintenance_sa}),
            (cleanup, {"member": "allUsers"}),
            (cleanup, {"condition": [{"expression": "true"}]}),
        ):
            rejected = deepcopy(plan)
            self.metadata_item(rejected, address)["change"]["after"].update(change)
            with self.subTest(address=address, change=change), self.assertRaises(c.ContractError):
                r.validate_plan(rejected)
        for address in contract:
            for actions in (["update"], ["delete"], ["delete", "create"]):
                rejected = deepcopy(plan)
                self.metadata_item(rejected, address)["change"]["actions"] = actions
                with self.subTest(address=address, actions=actions), \
                     self.assertRaisesRegex(c.ContractError, "^runtime-resource-action$"):
                    r.validate_plan(rejected)

    def test_metadata_cleanup_privileges_and_schedule_are_exact(self):
        maintenance_sa = "serviceAccount:mypage-maintenance-job@" + c.PROJECT + ".iam.gserviceaccount.com"
        target = lambda after: after["http_target"][0]
        task = lambda after: after["template"][0]["template"][0]
        container = lambda after: task(after)["containers"][0]
        run, health = r.METADATA_JOB["run"], r.METADATA_JOB["health"]
        schedule = r.METADATA_SCHEDULE["run"]
        mutations = (
            (r.METADATA_ROLE, lambda a: a.update(permissions=sorted(a["permissions"] + ["datastore.entities.delete"]))),
            (r.METADATA_ROLE, lambda a: a.update(permissions=[x for x in a["permissions"] if x != "logging.logEntries.create"])),
            (r.METADATA_FIRESTORE, lambda a: a.update(member=maintenance_sa)),
            (r.METADATA_FIRESTORE, lambda a: a.update(role="roles/datastore.user")),
            (r.METADATA_FIRESTORE, lambda a: a.update(condition=[{"expression": "true"}])),
            (r.METADATA_INVOKER_ROLE, lambda a: a.update(permissions=["run.jobs.run", "run.jobs.runWithOverrides"])),
            (r.METADATA_JOB_INVOKER["run"], lambda a: a.update(role="roles/run.invoker")),
            (r.METADATA_JOB_INVOKER["run"], lambda a: a.update(role="roles/run.jobsExecutorWithOverrides")),
            (r.METADATA_JOB_INVOKER["health"], lambda a: a.update(member="allUsers")),
            (r.METADATA_JOB_INVOKER["health"], lambda a: a.update(name="mypage-maintenance-operator")),
            (r.METADATA_IMAGE_BINDING["run"], lambda a: a.update(member="serviceAccount:mypage-backend-deploy@" + c.PROJECT + ".iam.gserviceaccount.com")),
            (r.METADATA_IMAGE_ACT_AS, lambda a: a.update(role="roles/iam.serviceAccountTokenCreator")),
            (r.METADATA_IMAGE_ACT_AS, lambda a: a.update(service_account_id="projects/" + c.PROJECT + "/serviceAccounts/" + c.EMAIL)),
            (r.METADATA_SA, lambda a: a.update(disabled=True)),
            (r.METADATA_SCHEDULER_SA, lambda a: a.update(deletion_policy="DELETE")),
            (run, lambda a: container(a).update(args=["-mode=health"])),
            (health, lambda a: container(a).update(args=[])),
            (run, lambda a: container(a).update(command=["/app/mypage-maintenance-operator"])),
            (run, lambda a: task(a).update(service_account=maintenance_sa.removeprefix("serviceAccount:"))),
            (run, lambda a: task(a).update(timeout="60s")),
            (run, lambda a: task(a).update(max_retries=3)),
            (health, lambda a: container(a)["env"].append({"name": "FIRESTORE_EMULATOR_HOST", "value": "localhost:8080"})),
            (health, lambda a: container(a).update(image=r.REPOSITORY + "@sha256:" + "e" * 64)),
            (schedule, lambda a: a.update(paused=True)),
            (schedule, lambda a: a.update(schedule="17 3 * * *")),
            (schedule, lambda a: a.update(attempt_deadline="1800s")),
            (schedule, lambda a: a.update(region="us-central1")),
            (schedule, lambda a: a.update(retry_config=[{"retry_count": 3, "max_retry_duration": "0s"}])),
            (schedule, lambda a: a.update(retry_config=[{"retry_count": 0, "max_retry_duration": "3600s"}])),
            (schedule, lambda a: a.update(retry_config=[{"retry_count": 0}])),
            (schedule, lambda a: target(a).update(uri=target(a)["uri"].replace("mypage-metadata-cleanup", "mypage-maintenance-operator"))),
            (schedule, lambda a: target(a).update(body="eyJvdmVycmlkZXMiOnt9fQ==")),
            (schedule, lambda a: target(a).update(oauth_token=[], oidc_token=[{"service_account_email": r.METADATA_SCHEDULER_EMAIL, "audience": ""}])),
            (schedule, lambda a: target(a)["oauth_token"][0].update(service_account_email=r.METADATA_RUNTIME_EMAIL)),
            (r.METADATA_SCHEDULE["health"], lambda a: a.update(pubsub_target=[{"topic_name": "projects/x/topics/y"}])),
        )
        for address, mutate in mutations:
            rejected = fixture(public=True, missing_metadata=True)
            mutate(self.metadata_item(rejected, address)["change"]["after"])
            with self.subTest(address=address, mutate=mutate), self.assertRaises(c.ContractError):
                r.validate_plan(rejected)
        # 作成時は、Schedulerのretry_countとmax_retry_durationが既知の0であればよい（backoffはproviderの計算値）。
        for key in ("retry_count", "max_retry_duration"):
            unknown = fixture(public=True, missing_metadata=True)
            self.metadata_item(unknown, schedule)["change"]["after_unknown"]["retry_config"][0][key] = True
            with self.subTest(unknown=key), self.assertRaisesRegex(c.ContractError, "^metadata-schedule-retry$"):
                r.validate_plan(unknown)

    def test_metadata_jobs_and_schedules_match_the_command_contract(self):
        contract = r.metadata_cleanup_resource_contract(r.settings(fixture()["variables"]["runtime_settings"]["value"]))
        for mode, spec in r.METADATA_JOBS.items():
            job = contract[r.METADATA_JOB[mode]]["template"][0]["template"][0]
            with self.subTest(mode=mode):
                self.assertEqual(job["containers"][0]["command"], ["/app/mypage-metadata-cleanup"])
                self.assertEqual(job["containers"][0]["args"], ["-mode=" + mode])
                self.assertEqual(job["service_account"], "mypage-metadata-cleanup@" + c.PROJECT + ".iam.gserviceaccount.com")
                self.assertEqual(job["max_retries"], 0)
                uri = contract[r.METADATA_SCHEDULE[mode]]["http_target"][0]["uri"]
                self.assertEqual(uri, "https://run.googleapis.com/v2/projects/" + c.PROJECT + "/locations/" + c.REGION +
                                 "/jobs/" + spec["name"] + ":run")
        # runの上限は、コマンド自身の上限（削除予算10分 + 後処理1分）より長い。
        self.assertGreater(int(r.METADATA_JOBS["run"]["timeout"].removesuffix("s")), 11 * 60)
        self.assertGreater(int(r.METADATA_JOBS["health"]["timeout"].removesuffix("s")), 30)
        # runは12時間ごと（成功した走査の開始間隔を23時間未満に保つ）、healthは6時間ごと。
        self.assertEqual(daily_minutes(r.METADATA_JOBS["run"]["schedule"]), [3 * 60 + 17, 15 * 60 + 17])
        self.assertEqual(len(daily_minutes(r.METADATA_JOBS["health"]["schedule"])), 4)
        module = (ROOT / "infra/mypage-platform/modules/runtime/main.tf").read_text()
        for mode, spec in r.METADATA_JOBS.items():
            for text in ('name     = "' + spec["name"] + '"', 'timeout  = "' + spec["timeout"] + '"',
                         'schedule = "' + spec["schedule"] + '"', 'args     = ["-mode=' + mode + '"]'):
                with self.subTest(mode=mode, text=text):
                    self.assertIn(text, module)
        command = (ROOT / "system/cmd/mypage-metadata-cleanup/main.go").read_text()
        self.assertIn('modeRun    = "run"', command)
        self.assertIn('modeHealth = "health"', command)

    def test_metadata_first_apply_grant_covers_the_scheduler_resume_and_plan_stays_read_only(self):
        # 固定のgoogle providerはScheduler作成直後にpaused=falseでもresume（cloudscheduler.jobs.enable）を呼ぶ。
        lock = (ROOT / "infra/mypage-platform/environments/dev/.terraform.lock.hcl").read_text()
        self.assertIn('version     = "8.5.0"', lock)
        steps = (ROOT / "docs/mypage/release/metadata-monitoring.md").read_text().split("#### 初回の配備手順（オーナー作業）")[1]
        grant = next(line for line in steps.splitlines() if line.startswith("1. "))
        plan_read = next(line for line in steps.splitlines() if line.startswith("2. "))
        permissions = set(re.findall(r"`([a-z]+(?:\.[a-zA-Z]+)+)`", grant.split("を含めます")[0]))
        self.assertEqual(permissions, {
            "iam.serviceAccounts.create", "iam.roles.create", "resourcemanager.projects.setIamPolicy", "run.jobs.create",
            "run.jobs.setIamPolicy", "iam.serviceAccounts.setIamPolicy", "iam.serviceAccounts.actAs",
            "cloudscheduler.jobs.create", "cloudscheduler.jobs.enable"})
        # 恒久的な読み取りは、Plan / Apply / PR Plan SAに付与済みの既存ロールmypageRuntimeReadへ追加する。
        granted = plan_read.split("に追加し")[0]
        self.assertIn("`mypageRuntimeRead`", granted)
        self.assertEqual(set(re.findall(r"`(cloudscheduler\.[a-zA-Z.]+)`", granted)), {"cloudscheduler.jobs.get"})
        foundation = (ROOT / "infra/mypage-platform/docs/development-foundation.md").read_text()
        row = next(line for line in foundation.splitlines() if line.startswith("| `mypageRuntimeRead` |"))
        self.assertIn("`cloudscheduler.jobs.get`", row.split(" | ")[1])
        self.assertNotIn("cloudscheduler.jobs.enable", row)

    def test_metadata_resources_accept_the_real_provider_create_plan(self):
        # terraform show -json of a create-only plan by google provider 8.5.0 for the
        # module's 14 metadata resource blocks, with this test's project, region and
        # bootstrap image. The provider plans unset optional fields as null or [], and
        # the Jobs' startup_probe (optional+computed) as unknown.
        recorded = json.loads((ROOT / "infra/mypage-platform/tests/metadata-create-plan.provider-8.5.0.json").read_text())
        self.assertEqual(recorded["provider"], "registry.terraform.io/hashicorp/google 8.5.0")
        real = {item["address"]: item for item in recorded["resource_changes"]}
        self.assertEqual(set(real), set(r.metadata_cleanup_resource_contract()))
        for address in r.METADATA_JOB.values():
            self.assertIs(real[address]["change"]["after_unknown"]["template"][0]["template"][0]["containers"][0]["startup_probe"], True)
        plan = fixture(public=True, missing_metadata=True)
        for item in plan["resource_changes"]:
            if item["address"] in real:
                self.assertEqual(real[item["address"]]["type"], item["address"].rsplit(".", 2)[-2])
                item["change"] = deepcopy(real[item["address"]]["change"])
        self.assertEqual(r.validate_plan(plan)["creates"], 14)
        # A known startup probe is still an unapproved setting.
        rejected = deepcopy(plan)
        change = self.metadata_item(rejected, r.METADATA_JOB["run"])["change"]
        change["after"]["template"][0]["template"][0]["containers"][0]["startup_probe"] = [{"tcp_socket": [{"port": 8080}]}]
        change["after_unknown"]["template"][0]["template"][0]["containers"][0].pop("startup_probe")
        with self.assertRaisesRegex(c.ContractError, "^metadata-job-setting$"):
            r.validate_plan(rejected)

    def test_metadata_jobs_reject_settings_outside_the_declared_shape(self):
        def task(after):
            return after["template"][0]["template"][0]

        def container(after):
            return task(after)["containers"][0]

        # providerが未設定の任意属性をnullや空で出しても、作成も既存のno-opも通る。
        def unset(after):
            after.update(labels=None, annotations=None, client=None, run_execution_token=None, binary_authorization=[])
            after["template"][0].update(labels=None, delay_execution=None)
            task(after).update(volumes=[], vpc_access=[], encryption_key=None)
            container(after).update(working_dir=None, volume_mounts=[], ports=[], startup_probe=[], name=None)
            container(after)["env"] = [dict(item, value_source=[]) for item in container(after)["env"]]

        created = fixture(public=True, missing_metadata=True)
        existing = fixture(public=True)
        for plan in (created, existing):
            for address in r.METADATA_JOB.values():
                unset(self.metadata_item(plan, address)["change"]["after"])
        for address in r.METADATA_JOB.values():
            # 既存Jobの計算値（実行の出力・providerの既定ラベルなど）は中身を問わない。
            self.metadata_item(existing, address)["change"]["after"].update(
                etag="e", generation="2", execution_count=5, reconciling=False, uid="u",
                effective_labels={"goog-terraform-provisioned": "true"},
                terraform_labels={"goog-terraform-provisioned": "true"},
                conditions=[{"type": "Ready", "state": "CONDITION_SUCCEEDED"}],
                latest_created_execution=[{"name": "e1"}], terminal_condition=[{"state": "CONDITION_SUCCEEDED"}])
            self.metadata_item(created, address)["change"]["after_unknown"] = {
                "etag": True, "uid": True, "conditions": True, "template": [{"template": [{"containers": [{}]}]}]}
        self.assertEqual(r.validate_plan(created)["creates"], 14)
        r.validate_plan(existing)
        for name, mutate in (
            ("working_dir", lambda a: container(a).update(working_dir="/nonexistent")),
            ("volume_mounts", lambda a: container(a).update(volume_mounts=[{"name": "data", "mount_path": "/app"}])),
            ("volumes", lambda a: task(a).update(volumes=[{"name": "data", "empty_dir": [{"medium": "MEMORY"}]}])),
            ("ports", lambda a: container(a).update(ports=[{"container_port": 8080}])),
            ("startup_probe", lambda a: container(a).update(startup_probe=[{"tcp_socket": [{"port": 8080}]}])),
            ("depends_on", lambda a: container(a).update(depends_on=["sidecar"])),
            ("vpc_access", lambda a: task(a).update(vpc_access=[{"egress": "ALL_TRAFFIC"}])),
            ("template_labels", lambda a: a["template"][0].update(labels={"k": "v"})),
            ("delay_execution", lambda a: a["template"][0].update(delay_execution=True)),
            ("run_execution_token", lambda a: a.update(run_execution_token="t")),
            ("binary_authorization", lambda a: a.update(binary_authorization=[{"use_default": True}])),
            ("resources", lambda a: container(a)["resources"][0].update(startup_cpu_boost=True)),
            ("env_extra_field", lambda a: container(a)["env"][0].update(other="x")),
        ):
            for label, base in (("create", created), ("no-op", existing)):
                for address in r.METADATA_JOB.values():
                    rejected = deepcopy(base)
                    mutate(self.metadata_item(rejected, address)["change"]["after"])
                    with self.subTest(setting=name, action=label, job=address), self.assertRaises(c.ContractError):
                        r.validate_plan(rejected)
        # 作成時に値がunknownな未承認の設定も拒否する（Apply後に何が入るか分からない）。
        for path, mark in (
            ("working_dir", {"template": [{"template": [{"containers": [{"working_dir": True}]}]}]}),
            ("volumes", {"template": [{"template": [{"volumes": True}]}]}),
            ("labels", {"labels": True}),
        ):
            rejected = deepcopy(created)
            self.metadata_item(rejected, r.METADATA_JOB["run"])["change"]["after_unknown"] = mark
            with self.subTest(unknown=path), self.assertRaisesRegex(c.ContractError, "^metadata-job-setting$"):
                r.validate_plan(rejected)

    def test_health_detects_any_single_missed_run_before_the_next_run(self):
        source = (ROOT / "system/core/mypage/metadata_cleanup.go").read_text()
        self.assertIn("MetadataCleanupHeartbeat = 23 * time.Hour", source)
        run, health = r.METADATA_JOBS["run"]["schedule"], r.METADATA_JOBS["health"]["schedule"]
        self.assertEqual(missed_run_gaps(run, health), [])
        # A schedule that checks only between runs misses the gap: the next run's
        # success refreshes the heartbeat before any check sees it as stale.
        self.assertNotEqual(missed_run_gaps(run, "47 5,11,17,23 * * *"), [])
        # Health never starts while a run may still be executing (its 12-minute limit).
        limit = int(r.METADATA_JOBS["run"]["timeout"].removesuffix("s")) // 60
        for check in daily_minutes(health):
            for start in daily_minutes(run):
                with self.subTest(check=check, run=start):
                    self.assertFalse(0 <= (check - start) % DAY < limit)

    def test_metadata_job_image_is_operator_owned_after_creation(self):
        plan = fixture(public=True)
        for item in plan["resource_changes"]:
            item["change"]["actions"] = ["no-op"]
        drifts = []
        for mode, address in r.METADATA_JOB.items():
            item = self.metadata_item(plan, address)
            before = deepcopy(item["change"]["after"])
            item["change"]["after"]["template"][0]["template"][0]["containers"][0]["image"] = (
                r.OPERATOR_REPOSITORY + "@sha256:" + "d" * 64)
            drift = deepcopy(item)
            drift["change"].update(actions=["update"], before=before)
            drifts.append(drift)
        plan["resource_drift"] = drifts
        self.assertEqual(r.validate_plan(plan), {"resources": len(plan["resource_changes"]), "creates": 0})
        stable = deepcopy(plan)
        stable.pop("resource_drift")
        r.validate_plan(stable)
        for name, mutate in (
            ("foreign-image", lambda a: a["template"][0]["template"][0]["containers"][0].update(image=r.IMAGE_REGISTRY + "other@sha256:" + "d" * 64)),
            ("args", lambda a: a["template"][0]["template"][0]["containers"][0].update(args=["-mode=health"])),
            ("timeout", lambda a: a["template"][0]["template"][0].update(timeout="3600s")),
        ):
            rejected = deepcopy(plan)
            mutate(rejected["resource_drift"][0]["change"]["after"])
            mutate(self.metadata_item(rejected, r.METADATA_JOB["run"])["change"]["after"])
            with self.subTest(name=name), self.assertRaises(c.ContractError):
                r.validate_plan(rejected)

    def test_metadata_job_iam_members_accept_the_provider_full_job_path_after_a_read(self):
        plan = fixture(public=True)
        for item in plan["resource_changes"]:
            item["change"]["actions"] = ["no-op"]
        for address, mode in r.METADATA_JOB_IAM_TARGET.items():
            self.metadata_item(plan, address)["change"]["after"]["name"] = r.METADATA_JOB_FULL_NAMES[mode]
        r.validate_plan(plan)
        for address, mode in r.METADATA_JOB_IAM_TARGET.items():
            other = "health" if mode == "run" else "run"
            for wrong in (r.METADATA_JOB_FULL_NAMES[other], r.MAINTENANCE_JOB_FULL_NAME,
                          r.METADATA_JOB_FULL_NAMES[mode].replace(c.PROJECT, "other-project")):
                rejected = deepcopy(plan)
                self.metadata_item(rejected, address)["change"]["after"]["name"] = wrong
                with self.subTest(address=address, wrong=wrong), self.assertRaises(c.ContractError):
                    r.validate_plan(rejected)

if __name__ == "__main__":
    unittest.main()
