"""MyPageのCloud Run(API・メンテナンスJob・メタデータ削除Jobとその起動スケジュール)について、環境ごとに許可する設定と変更を決め、Planが範囲内か検査する部品。認証情報・クラウドへの接続・秘密値は扱わない。

目的: 公開範囲・権限・環境変数・イメージなど、勝手に変わると危険な設定の変更を、Planの段階で拒否する。
使われる場面: 単体では実行されない。foundation_ops.py・backend_release.py・image_ops.py・check-foundation-native.py・check-read-metrics-native.py・check-secret-rotation-native.py と、infra/mypage-platform/tests/ のテストから読み込まれる。
失敗したとき: 部品なので、読み込んだスクリプトやテストの失敗として現れる(ワークフローの中断やCI失敗)。
なくした場合: MyPage基盤の配備スクリプトと検査・テストの大半が動かなくなる。
"""
from __future__ import annotations

from copy import deepcopy
import re

import foundation_contract as c


def commit_sha(value):
    return re.fullmatch(r"[a-f0-9]{40}", value) is not None

ORIGIN = c.ORIGIN
IMAGE_REGISTRY = c.REGION + "-docker.pkg.dev/" + c.PROJECT + "/mypage/"
REPOSITORY = IMAGE_REGISTRY + "mypage-api"
OPERATOR_REPOSITORY = IMAGE_REGISTRY + "mypage-maintenance-operator"
# 移行中のJobは、旧API同梱imageと専用operator imageのどちらかを指す。
# 初回Operator配備でJobが専用packageへ移ったことを確認してから旧packageを外す。
OPERATOR_DEPLOYER = "mypage-operator-deploy@" + c.PROJECT + ".iam.gserviceaccount.com"
MAINTENANCE_JOB_IMAGE = "(?:" + re.escape(REPOSITORY) + "|" + re.escape(OPERATOR_REPOSITORY) + r")@sha256:[a-f0-9]{64}"
SERVICE = c.MODULE + ".google_cloud_run_v2_service.api[0]"
FIRESTORE = c.MODULE + ".google_project_iam_member.firestore_user[0]"
INVOKER = c.MODULE + ".google_cloud_run_v2_service_iam_member.public_invoker[0]"
MAINTENANCE_OPERATOR_SA = c.MODULE + ".google_service_account.maintenance_operator[0]"
MAINTENANCE_INVOKER_SA = c.MODULE + ".google_service_account.maintenance_invoker[0]"
MAINTENANCE_ROLE = c.MODULE + ".google_project_iam_custom_role.maintenance_firestore[0]"
MAINTENANCE_FIRESTORE = c.MODULE + ".google_project_iam_member.maintenance_firestore[0]"
MAINTENANCE_POOL = c.MODULE + ".google_iam_workload_identity_pool.maintenance_github[0]"
MAINTENANCE_PROVIDER = c.MODULE + ".google_iam_workload_identity_pool_provider.maintenance_github[0]"
MAINTENANCE_WIF = c.MODULE + ".google_service_account_iam_member.maintenance_workload_identity[0]"
MAINTENANCE_JOB = c.MODULE + ".google_cloud_run_v2_job.maintenance_operator[0]"
MAINTENANCE_JOB_INVOKER = c.MODULE + ".google_cloud_run_v2_job_iam_member.maintenance_invoker[0]"
MAINTENANCE_READ_ROLE = c.MODULE + ".google_project_iam_custom_role.maintenance_execution_read[0]"
MAINTENANCE_JOB_READER = c.MODULE + ".google_cloud_run_v2_job_iam_member.maintenance_reader[0]"
MAINTENANCE_IMAGE_ROLE = c.MODULE + ".google_project_iam_custom_role.maintenance_image_release[0]"
MAINTENANCE_IMAGE_BINDING = c.MODULE + ".google_cloud_run_v2_job_iam_member.maintenance_image_release[0]"
MAINTENANCE_IMAGE_ACT_AS = c.MODULE + ".google_service_account_iam_member.maintenance_image_release_act_as[0]"
OPERATOR_IMAGE_BINDING = c.MODULE + ".google_cloud_run_v2_job_iam_member.operator_image_release[0]"
OPERATOR_IMAGE_ACT_AS = c.MODULE + ".google_service_account_iam_member.operator_image_release_act_as[0]"
MAINTENANCE_FIXED_IAM_MEMBERS = {MAINTENANCE_FIRESTORE, MAINTENANCE_JOB_INVOKER, MAINTENANCE_JOB_READER, OPERATOR_IMAGE_BINDING, OPERATOR_IMAGE_ACT_AS}
# 公開メタデータの削除（run）と独立監視（health）。2つのJobは同じOperator imageの
# /app/mypage-metadata-cleanup を同じ専用SAで起動し、引数・timeout・起動時刻だけが違う。
METADATA_RUNTIME_EMAIL = "mypage-metadata-cleanup@" + c.PROJECT + ".iam.gserviceaccount.com"
METADATA_SCHEDULER_EMAIL = "mypage-metadata-scheduler@" + c.PROJECT + ".iam.gserviceaccount.com"
METADATA_COMMAND = "/app/mypage-metadata-cleanup"
METADATA_JOBS = {
    "run": {"resource": "metadata_cleanup", "name": "mypage-metadata-cleanup", "args": ["-mode=run"],
            "timeout": "720s", "schedule": "17 3,15 * * *",
            "description": "Runs MyPage public metadata cleanup every 12 hours."},
    "health": {"resource": "metadata_health", "name": "mypage-metadata-health", "args": ["-mode=health"],
               "timeout": "60s", "schedule": "47 2,8,14,20 * * *",
               "description": "Checks MyPage public metadata cleanup health every 6 hours."},
}
METADATA_SA = c.MODULE + ".google_service_account.metadata_cleanup[0]"
METADATA_SCHEDULER_SA = c.MODULE + ".google_service_account.metadata_scheduler[0]"
METADATA_ROLE = c.MODULE + ".google_project_iam_custom_role.metadata_cleanup[0]"
METADATA_FIRESTORE = c.MODULE + ".google_project_iam_member.metadata_cleanup[0]"
METADATA_INVOKER_ROLE = c.MODULE + ".google_project_iam_custom_role.metadata_cleanup_invoker[0]"
METADATA_JOB = {mode: c.MODULE + ".google_cloud_run_v2_job." + spec["resource"] + "[0]" for mode, spec in METADATA_JOBS.items()}
METADATA_JOB_INVOKER = {mode: c.MODULE + ".google_cloud_run_v2_job_iam_member." + spec["resource"] + "_scheduler[0]"
                        for mode, spec in METADATA_JOBS.items()}
METADATA_SCHEDULE = {mode: c.MODULE + ".google_cloud_scheduler_job." + spec["resource"] + "[0]" for mode, spec in METADATA_JOBS.items()}
METADATA_IMAGE_BINDING = {mode: c.MODULE + ".google_cloud_run_v2_job_iam_member.operator_" + spec["resource"] + "_release[0]"
                          for mode, spec in METADATA_JOBS.items()}
METADATA_IMAGE_ACT_AS = c.MODULE + ".google_service_account_iam_member.operator_metadata_cleanup_act_as[0]"
METADATA_FIXED_IAM_MEMBERS = {METADATA_FIRESTORE, METADATA_IMAGE_ACT_AS, *METADATA_JOB_INVOKER.values(), *METADATA_IMAGE_BINDING.values()}
# 連携を消す権限。APIと削除Jobの2つのSAだけに付ける。
LINK_REMOVAL_ROLE = c.MODULE + ".google_project_iam_custom_role.link_removal[0]"
LINK_REMOVAL_MEMBERS = {c.MODULE + ".google_project_iam_member.link_removal_api[0]": c.EMAIL,
                        c.MODULE + ".google_project_iam_member.link_removal_cleanup[0]": METADATA_RUNTIME_EMAIL}
METADATA_JOB_FULL_NAMES = {mode: "projects/" + c.PROJECT + "/locations/" + c.REGION + "/jobs/" + spec["name"]
                           for mode, spec in METADATA_JOBS.items()}
# Job IAM member（Scheduler起動・Operator配備）が指すJob。readの後は完全パスで記録される。
METADATA_JOB_IAM_TARGET = {address: mode for mode in METADATA_JOBS
                           for address in (METADATA_JOB_INVOKER[mode], METADATA_IMAGE_BINDING[mode])}
# Production deployer identities (DEV's equivalents are owner-created outside this State).
RELEASE_COMPONENTS = ("backend", "operator", "hosting")
RELEASE_SA = {name: c.MODULE + ".google_service_account." + name + "_deployer[0]" for name in RELEASE_COMPONENTS}
RELEASE_POOL = {name: c.MODULE + ".google_iam_workload_identity_pool." + name + "_release[0]" for name in RELEASE_COMPONENTS}
RELEASE_PROVIDER = {name: c.MODULE + ".google_iam_workload_identity_pool_provider." + name + "_release[0]" for name in RELEASE_COMPONENTS}
RELEASE_FEDERATION = {name: c.MODULE + ".google_service_account_iam_member." + name + "_release_federation[0]" for name in RELEASE_COMPONENTS}
BACKEND_RELEASE_ROLE = c.MODULE + ".google_project_iam_custom_role.backend_release[0]"
BACKEND_RELEASE_ACT_AS = c.MODULE + ".google_service_account_iam_member.backend_release_act_as[0]"
RELEASE_REGISTRY_READER = {name: c.MODULE + ".google_artifact_registry_repository_iam_member." + name + "_release_reader[0]"
                           for name in ("backend", "operator")}
RELEASE_PROJECT_ROLES = {
    c.MODULE + ".google_project_iam_member.backend_release_hosting_viewer[0]": ("backend", "roles/firebasehosting.viewer"),
    c.MODULE + ".google_project_iam_member.backend_release_quota[0]": ("backend", "roles/serviceusage.serviceUsageConsumer"),
    c.MODULE + ".google_project_iam_member.operator_release_quota[0]": ("operator", "roles/serviceusage.serviceUsageConsumer"),
    c.MODULE + ".google_project_iam_member.hosting_release_admin[0]": ("hosting", "roles/firebasehosting.admin"),
    c.MODULE + ".google_project_iam_member.hosting_release_quota[0]": ("hosting", "roles/serviceusage.serviceUsageConsumer"),
}
RELEASE_TITLES = {"backend": "Backend", "operator": "Operator", "hosting": "Hosting"}
RELEASE_SA_DESCRIPTIONS = {
    "backend": "Keyless GitHub deployer that updates only the mypage-api Service image.",
    "operator": "Keyless GitHub deployer that updates only the maintenance Job image.",
    "hosting": "Keyless GitHub deployer that publishes only the MyPage Hosting site.",
}
REGISTRY_FULL_NAME = "projects/" + c.PROJECT + "/locations/" + c.REGION + "/repositories/mypage"
PUBLIC_INVOKER_NAME = "projects/" + c.PROJECT + "/locations/" + c.REGION + "/services/mypage-api"
PUBLIC_INVOKER_IMPORT_ID = PUBLIC_INVOKER_NAME + " roles/run.invoker allUsers"
# After a read, the provider records Job IAM members with the full Job path, not the short name.
MAINTENANCE_JOB_FULL_NAME = "projects/" + c.PROJECT + "/locations/" + c.REGION + "/jobs/mypage-maintenance-operator"
FIELDS = {"image_digest", "project_number", "web_app_id", "public_origin",
          "oauth_client_id_version", "oauth_client_secret_version", "youtube_api_key_version", "image_source_sha", "hosting_backend_host", "previous_image_digest", "read_metrics_enabled", "read_metrics_from_revision"}


# google.subject must stay within Google STS's 127-byte limit. The repository's custom
# OIDC sub carries workflow_ref and job_workflow_ref (~360-450 bytes), so the provider
# uses the same short subject as the other MyPage identities (~50 bytes).
MAINTENANCE_SUBJECT = 'assertion.repository_id+":"+assertion.environment+":"+assertion.actor_id'
LEGACY_MAINTENANCE_SUBJECT = "assertion.sub"


def maintenance_provider_condition(*, legacy=False):
    transition = "kani3camp/youtube-study-space/.github/workflows/mypage-maintenance.yml@" + c.REF
    # Only the reviewed reusable job may authenticate (legacy: before the hardening).
    reusable = "kani3camp/youtube-study-space/.github/workflows/mypage-maintenance-authenticated.yml@" + c.REF
    return (
        "assertion.repository_id == '340900071' && assertion.repository_owner_id == '54093651' && "
        "assertion.actor_id == '54093651' && assertion.actor == 'kani3camp' && assertion.run_attempt == '1' && "
        "assertion.event_name == 'workflow_dispatch' && assertion.ref == '" + c.REF + "' && "
        "assertion.workflow_ref == '" + transition + "' && " +
        ("" if legacy else "assertion.job_workflow_ref == '" + reusable + "' && ") +
        "assertion.environment == 'mypage-maintenance-" + c.ENVIRONMENT + "' && "
        "assertion.workflow_sha == assertion.sha"
    )


def maintenance_provider_mapping(*, legacy=False):
    return {
        "attribute.actor": "assertion.actor",
        "attribute.actor_id": "assertion.actor_id",
        "attribute.environment": "assertion.environment",
        "attribute.event_name": "assertion.event_name",
        "attribute.ref": "assertion.ref",
        "attribute.repository_id": "assertion.repository_id",
        "attribute.repository_owner_id": "assertion.repository_owner_id",
        "attribute.run_attempt": "assertion.run_attempt",
        "attribute.sha": "assertion.sha",
        "attribute.workflow_ref": "assertion.workflow_ref",
        "attribute.workflow_sha": "assertion.workflow_sha",
        "google.subject": LEGACY_MAINTENANCE_SUBJECT if legacy else MAINTENANCE_SUBJECT,
    }


def reviewed_provider_update(address, change):
    """True only for the reviewed in-place fix of the existing maintenance provider.

    Exactly attribute_condition and attribute_mapping change, from the exact legacy
    values to the exact current values; nothing else, no unknowns, no replacement.
    """
    if (address != MAINTENANCE_PROVIDER or change.get("actions") != ["update"] or change.get("replace_paths")
            or change.get("importing")):
        return False
    before, after, unknown = change.get("before"), change.get("after"), change.get("after_unknown") or {}
    if type(before) is not dict or type(after) is not dict or type(unknown) is not dict or c.has_unknown(unknown):
        return False
    changed = {key for key in set(before) | set(after) if before.get(key) != after.get(key)}
    return (changed == {"attribute_condition", "attribute_mapping"} and
            before.get("attribute_condition") == maintenance_provider_condition(legacy=True) and
            before.get("attribute_mapping") == maintenance_provider_mapping(legacy=True) and
            after.get("attribute_condition") == maintenance_provider_condition() and
            after.get("attribute_mapping") == maintenance_provider_mapping())


def settings(value):
    optional = {"image_source_sha", "hosting_backend_host", "previous_image_digest", "read_metrics_enabled", "read_metrics_from_revision"}
    required = FIELDS - optional
    c.need(type(value) is dict and set(value) <= FIELDS and set(value) >= required, "runtime-settings-fields")
    defaults = {field: "" for field in FIELDS} | {"read_metrics_enabled": False}
    value = defaults | value
    # JSONの受入検査は、意図的にTerraformの型変換より厳しくする。
    c.need(type(value["read_metrics_enabled"]) is bool, "runtime-read-metrics-type")
    c.need(c.TARGET == "development" or (not value["read_metrics_enabled"] and value["read_metrics_from_revision"] == ""), "runtime-production-read-metrics")
    c.need(all(type(v) is str for k, v in value.items() if k != "read_metrics_enabled"), "runtime-settings-types")
    c.need(re.fullmatch(re.escape(REPOSITORY) + r"@sha256:[a-f0-9]{64}", value["image_digest"]), "runtime-image")
    c.need(value["image_source_sha"] == "" or re.fullmatch(r"[a-f0-9]{40}", value["image_source_sha"]), "runtime-image-source-sha")
    c.need(value["project_number"] == c.PROJECT_NUMBER, "runtime-project-number")
    c.need(re.fullmatch("1:" + value["project_number"] + r":web:[A-Za-z0-9]+", value["web_app_id"]), "runtime-app-project")
    c.need(value["public_origin"] == ORIGIN, "runtime-origin")
    for field in ("oauth_client_id_version", "oauth_client_secret_version", "youtube_api_key_version"):
        c.need(re.fullmatch(r"[1-9][0-9]*", value[field]), "runtime-secret-version")
    c.need(value["hosting_backend_host"] == "" or re.fullmatch(r"mypage-api-[a-z0-9-]+\.a\.run\.app", value["hosting_backend_host"]), "runtime-hosting-backend")
    c.need(value["previous_image_digest"] == "" or re.fullmatch(re.escape(REPOSITORY) + r"@sha256:[a-f0-9]{64}", value["previous_image_digest"]), "runtime-previous-image")
    c.need(value["read_metrics_from_revision"] == "" or re.fullmatch(r"mypage-api-[a-z0-9-]{1,50}", value["read_metrics_from_revision"]), "runtime-read-metrics-revision")
    return value


def declared(plan):
    """Planが自身の変数で宣言した構成（runtime_settings または None、public invoker）を返す。

    段階の選択値は無い。runtime_settingsがnullなら基盤資源だけ、値があれば実行系も、
    public_invokerがtrueならオーナー追加済みの公開invokerの取り込みも宣言する。
    """
    variables = plan.get("variables", {})
    c.need(type(variables) is dict, "plan-variables")
    raw = variables.get("runtime_settings", {}).get("value")
    public = variables.get("public_invoker", {}).get("value", False)
    c.need(type(public) is bool, "plan-public-invoker")
    value = None if raw is None else settings(raw)
    c.need(value is not None or not public, "plan-public-invoker")
    return value, public


def maintenance_resource_contract(value=None):
    operator_email = "mypage-maintenance-job@" + c.PROJECT + ".iam.gserviceaccount.com"
    invoker_email = "mypage-maintenance-invoker@" + c.PROJECT + ".iam.gserviceaccount.com"
    resources = {
        MAINTENANCE_OPERATOR_SA: {"project": c.PROJECT, "account_id": "mypage-maintenance-job",
                                  "display_name": "MyPage maintenance state operator",
                                  "description": "Keyless Cloud Run Job identity for the fixed maintenance operator.",
                                  "disabled": False, "deletion_policy": "PREVENT"},
        MAINTENANCE_INVOKER_SA: {"project": c.PROJECT, "account_id": "mypage-maintenance-invoker",
                                 "display_name": "MyPage maintenance GitHub invoker",
                                 "description": "Federated identity limited to invoking the maintenance Job.",
                                 "disabled": False, "deletion_policy": "PREVENT"},
        MAINTENANCE_ROLE: {"project": c.PROJECT, "role_id": "mypageMaintenanceOperator",
                           "title": "MyPage maintenance control writer",
                           "description": "Minimum Firestore entity permissions for the maintenance control document.",
                           "stage": "GA", "deletion_policy": "PREVENT",
                           "permissions": ["datastore.databases.get", "datastore.entities.create", "datastore.entities.get", "datastore.entities.update"]},
        MAINTENANCE_FIRESTORE: {"project": c.PROJECT, "role": "projects/" + c.PROJECT + "/roles/mypageMaintenanceOperator", "member": "serviceAccount:" + operator_email},
        MAINTENANCE_POOL: {"project": c.PROJECT, "workload_identity_pool_id": "mypage-maintenance", "display_name": "MyPage maintenance GitHub",
                           "description": "Environment-scoped GitHub Actions trust for maintenance Job invocation.",
                           "disabled": False, "mode": "FEDERATION_ONLY", "deletion_policy": "PREVENT"},
        MAINTENANCE_PROVIDER: {"project": c.PROJECT, "workload_identity_pool_id": "mypage-maintenance", "workload_identity_pool_provider_id": "github",
                               "display_name": "MyPage maintenance workflow",
                               "description": "GitHub OIDC provider restricted to the reviewed maintenance workflow.",
                               "disabled": False, "deletion_policy": "PREVENT"},
        MAINTENANCE_WIF: {"role": "roles/iam.workloadIdentityUser"},
        MAINTENANCE_JOB: {"project": c.PROJECT, "name": "mypage-maintenance-operator", "location": c.REGION,
                          "deletion_policy": "PREVENT", "deletion_protection": True, "launch_stage": "GA"},
        MAINTENANCE_JOB_INVOKER: {"project": c.PROJECT, "location": c.REGION, "name": "mypage-maintenance-operator", "role": "roles/run.jobsExecutorWithOverrides", "member": "serviceAccount:" + invoker_email},
        MAINTENANCE_READ_ROLE: {"project": c.PROJECT, "role_id": "mypageMaintenanceExecutionRead",
                                "title": "MyPage maintenance execution reader",
                                "description": "Allows the maintenance invoker to read the fixed Job and wait for its execution.",
                                "stage": "GA", "deletion_policy": "PREVENT",
                                "permissions": ["run.executions.get", "run.jobs.get"]},
        MAINTENANCE_JOB_READER: {"project": c.PROJECT, "location": c.REGION, "name": "mypage-maintenance-operator",
                                 "role": "projects/" + c.PROJECT + "/roles/mypageMaintenanceExecutionRead",
                                 "member": "serviceAccount:" + invoker_email},
    }
    # Job imageの更新者は両環境とも専用Operator deployerだけ（DEVのSAはオーナー作成、
    # 本番のSAはrelease_resource_contractが宣言する）。契約は削除を一切許可しない。
    # DEVの既存ロールは、作成時の説明文のまま更新しない。
    resources |= {
        MAINTENANCE_IMAGE_ROLE: {"project": c.PROJECT, "role_id": "mypageMaintenanceImageRelease",
                                 "title": "MyPage maintenance image release",
                                 "description": ("Allows the existing backend deployer to read and update only the maintenance Cloud Run Job."
                                                 if c.TARGET == "development" else
                                                 "Allows the Operator deployer to read and update only the maintenance Cloud Run Job."),
                                 "stage": "GA", "deletion_policy": "PREVENT",
                                 "permissions": ["run.jobs.get", "run.jobs.update"]},
        OPERATOR_IMAGE_BINDING: {"project": c.PROJECT, "location": c.REGION, "name": "mypage-maintenance-operator",
                                 "role": "projects/" + c.PROJECT + "/roles/mypageMaintenanceImageRelease",
                                 "member": "serviceAccount:" + OPERATOR_DEPLOYER},
        OPERATOR_IMAGE_ACT_AS: {"service_account_id": "projects/" + c.PROJECT + "/serviceAccounts/" + operator_email,
                                "role": "roles/iam.serviceAccountUser",
                                "member": "serviceAccount:" + OPERATOR_DEPLOYER},
    }
    if value is not None:
        resources[MAINTENANCE_PROVIDER] |= {
            "attribute_condition": maintenance_provider_condition(),
            "attribute_mapping": maintenance_provider_mapping(),
            "oidc": [{"issuer_uri": "https://token.actions.githubusercontent.com", "allowed_audiences": []}],
        }
        resources[MAINTENANCE_WIF] |= {
            "service_account_id": "projects/" + c.PROJECT + "/serviceAccounts/" + invoker_email,
            "member": "principalSet://iam.googleapis.com/projects/" + c.PROJECT_NUMBER + "/locations/global/workloadIdentityPools/mypage-maintenance/attribute.workflow_ref/kani3camp/youtube-study-space/.github/workflows/mypage-maintenance.yml@" + c.REF,
        }
        resources[MAINTENANCE_JOB]["template"] = [{
            "task_count": 1, "parallelism": 1,
            "template": [{
                "service_account": operator_email, "max_retries": 0, "timeout": "60s",
                "execution_environment": "EXECUTION_ENVIRONMENT_GEN2",
                "containers": [{
                    "image": value["image_digest"], "command": ["/app/mypage-maintenance-operator"], "args": [],
                    "resources": [{"limits": {"cpu": "1", "memory": "512Mi"}}],
                    "env": [
                        {"name": "GOOGLE_CLOUD_PROJECT", "value": c.PROJECT},
                        {"name": "MYPAGE_ENVIRONMENT", "value": c.ENVIRONMENT},
                    ],
                }],
            }],
        }]
    return resources


def metadata_scheduler_target(mode):
    """Schedulerが呼ぶ固定のCloud Run Admin API v2 jobs.run。引数の上書きは送らない（本文は{}）。"""
    return [{
        "uri": "https://run.googleapis.com/v2/" + METADATA_JOB_FULL_NAMES[mode] + ":run",
        "http_method": "POST", "body": "e30=", "headers": {"Content-Type": "application/json"},
        "oauth_token": [{"service_account_email": METADATA_SCHEDULER_EMAIL,
                         "scope": "https://www.googleapis.com/auth/cloud-platform"}],
        "oidc_token": [],
    }]


def metadata_cleanup_resource_contract(value=None):
    """公開メタデータ削除・監視の期待資源。runtimeを宣言したときだけ、両環境で同じ形で宣言する。"""
    resources = {
        METADATA_SA: {"project": c.PROJECT, "account_id": "mypage-metadata-cleanup",
                      "display_name": "MyPage metadata cleanup runner",
                      "description": "Keyless Cloud Run Job identity for MyPage public metadata cleanup and health.",
                      "disabled": False, "deletion_policy": "PREVENT"},
        METADATA_SCHEDULER_SA: {"project": c.PROJECT, "account_id": "mypage-metadata-scheduler",
                                "display_name": "MyPage metadata cleanup scheduler",
                                "description": "Cloud Scheduler identity limited to running the metadata cleanup and health Jobs.",
                                "disabled": False, "deletion_policy": "PREVENT"},
        # deleteを含めない。databases.getはトランザクション、logEntries.createは健全性シグナル用。
        METADATA_ROLE: {"project": c.PROJECT, "role_id": "mypageMetadataCleanup",
                        "title": "MyPage metadata cleanup runner",
                        "description": "Firestore entity read/write without delete and health log writes for MyPage metadata cleanup.",
                        "stage": "GA", "deletion_policy": "PREVENT",
                        "permissions": ["datastore.databases.get", "datastore.entities.create", "datastore.entities.get",
                                        "datastore.entities.list", "datastore.entities.update", "logging.logEntries.create"]},
        METADATA_FIRESTORE: {"project": c.PROJECT, "role": "projects/" + c.PROJECT + "/roles/mypageMetadataCleanup",
                             "member": "serviceAccount:" + METADATA_RUNTIME_EMAIL},
        # runWithOverridesを含めない。Schedulerは宣言どおりの引数でだけ起動できる。
        METADATA_INVOKER_ROLE: {"project": c.PROJECT, "role_id": "mypageMetadataCleanupInvoker",
                                "title": "MyPage metadata cleanup invoker",
                                "description": "Allows Cloud Scheduler to run the metadata cleanup Jobs without overrides.",
                                "stage": "GA", "deletion_policy": "PREVENT", "permissions": ["run.jobs.run"]},
        METADATA_IMAGE_ACT_AS: {"service_account_id": "projects/" + c.PROJECT + "/serviceAccounts/" + METADATA_RUNTIME_EMAIL,
                                "role": "roles/iam.serviceAccountUser", "member": "serviceAccount:" + OPERATOR_DEPLOYER},
    }
    for mode, spec in METADATA_JOBS.items():
        resources[METADATA_JOB[mode]] = {"project": c.PROJECT, "name": spec["name"], "location": c.REGION,
                                         "deletion_policy": "PREVENT", "deletion_protection": True, "launch_stage": "GA"}
        resources[METADATA_JOB_INVOKER[mode]] = {
            "project": c.PROJECT, "location": c.REGION, "name": spec["name"],
            "role": "projects/" + c.PROJECT + "/roles/mypageMetadataCleanupInvoker",
            "member": "serviceAccount:" + METADATA_SCHEDULER_EMAIL}
        # Operator deployerは、maintenance Jobと同じimage更新ロールをJobごとに持つ。
        resources[METADATA_IMAGE_BINDING[mode]] = {
            "project": c.PROJECT, "location": c.REGION, "name": spec["name"],
            "role": "projects/" + c.PROJECT + "/roles/mypageMaintenanceImageRelease",
            "member": "serviceAccount:" + OPERATOR_DEPLOYER}
        resources[METADATA_SCHEDULE[mode]] = {
            "project": c.PROJECT, "region": c.REGION, "name": spec["name"], "description": spec["description"],
            "schedule": spec["schedule"], "time_zone": "Etc/UTC", "paused": False, "attempt_deadline": "30s",
            "deletion_policy": "PREVENT", "http_target": metadata_scheduler_target(mode),
            "app_engine_http_target": [], "pubsub_target": []}
        if value is not None:
            resources[METADATA_JOB[mode]]["template"] = [{
                "task_count": 1, "parallelism": 1,
                "template": [{
                    "service_account": METADATA_RUNTIME_EMAIL, "max_retries": 0, "timeout": spec["timeout"],
                    "execution_environment": "EXECUTION_ENVIRONMENT_GEN2",
                    "containers": [{
                        "image": value["image_digest"], "command": [METADATA_COMMAND], "args": list(spec["args"]),
                        "resources": [{"limits": {"cpu": "1", "memory": "512Mi"}}],
                        "env": [
                            {"name": "GOOGLE_CLOUD_PROJECT", "value": c.PROJECT},
                            {"name": "MYPAGE_ENVIRONMENT", "value": c.ENVIRONMENT},
                        ],
                    }],
                }],
            }]
    return resources


def link_removal_resource_contract():
    """連携を消す権限の期待資源。文書の読み書きと、利用者の一覧・作成・更新は含めない。"""
    role = "projects/" + c.PROJECT + "/roles/mypageLinkRemoval"
    return {
        LINK_REMOVAL_ROLE: {"project": c.PROJECT, "role_id": "mypageLinkRemoval", "title": "MyPage link removal",
                            "description": "Deletes MyPage account link documents and their Firebase Authentication users.",
                            "stage": "GA", "deletion_policy": "PREVENT",
                            "permissions": ["datastore.entities.delete", "firebaseauth.users.delete"]},
    } | {address: {"project": c.PROJECT, "role": role, "member": "serviceAccount:" + email}
         for address, email in LINK_REMOVAL_MEMBERS.items()}


def validate_link_removal_resource(address, after, unknown, actions):
    if address == LINK_REMOVAL_ROLE:
        c.need(after.get("deletion_policy") == "PREVENT" and
               (after.get("deleted") is None if actions == ["create"] else after.get("deleted") in {None, False}),
               "link-removal-role-deleted")
    else:
        c.need(not c.has_unknown(unknown.get("condition")), "link-removal-iam-unknown")


def metadata_job_mode(job):
    """Job設定の名前から run / health を求める（他の名前は拒否）。"""
    c.need(type(job) is dict, "metadata-job-shape")
    modes = [mode for mode, spec in METADATA_JOBS.items() if job.get("name") in {spec["name"], METADATA_JOB_FULL_NAMES[mode]}]
    c.need(len(modes) == 1, "metadata-job-name")
    return modes[0]


# メタデータJobで設定してよいキー。ここにないキーは未設定（空）かつ既知でなければならない。
# 作業ディレクトリ・ボリューム・ポート・プローブ・ラベル・実行トークンなど、宣言にない
# 設定で実行内容が変わるのを防ぐ。providerが新しい任意属性を足しても未設定なら通る。
METADATA_JOB_KEYS = {"project", "name", "location", "deletion_policy", "deletion_protection", "launch_stage", "template"}
# Job本体の計算値（APIとproviderが埋める出力）。値の中身は検査しない。
METADATA_JOB_COMPUTED = {
    "conditions", "create_time", "creator", "delete_time", "effective_annotations", "effective_labels", "etag",
    "execution_count", "expire_time", "generation", "id", "last_modifier", "latest_created_execution",
    "observed_generation", "reconciling", "terminal_condition", "terraform_labels", "uid", "update_time",
}
METADATA_EXECUTION_KEYS = {"task_count", "parallelism", "template"}
METADATA_TASK_KEYS = {"service_account", "max_retries", "timeout", "execution_environment", "containers"}
METADATA_CONTAINER_KEYS = {"image", "command", "args", "env", "resources"}
# providerが任意かつ計算値として扱うブロック。設定しなければ作成時はunknownになるが、
# 既知の値が入っている場合は他の未承認の設定と同じく空でなければならない。
METADATA_CONTAINER_COMPUTED_BLOCKS = {"startup_probe"}
METADATA_ENV_KEYS = {"name", "value"}
METADATA_RESOURCES_KEYS = {"limits"}


def nested_unknown(unknown, key):
    """after_unknownの入れ子ブロック（要素1つのlist）を取り出す。"""
    child = unknown.get(key) if type(unknown) is dict else None
    if type(child) is list and len(child) == 1 and type(child[0]) is dict:
        return child[0]
    return {}


def only_declared(value, unknown, declared, check, computed=frozenset(), may_be_unknown=frozenset()):
    """宣言したキーと計算値以外は、未設定（空）かつ既知でなければならない。

    may_be_unknownのキーは、作成時のunknownだけを認める（既知なら空であること）。
    """
    unknown = unknown if type(unknown) is dict else {}
    for key in set(value) | set(unknown):
        if key in declared or key in computed:
            continue
        c.need(value.get(key) in (None, "", False, [], {}) and
               (key in may_be_unknown or not c.has_unknown(unknown.get(key))), check)


def validate_metadata_job(mode, after, value, actions, unknown=None):
    spec = METADATA_JOBS[mode]
    unknown = unknown if type(unknown) is dict else {}
    only_declared(after, unknown, METADATA_JOB_KEYS, "metadata-job-setting", METADATA_JOB_COMPUTED)
    template = one(after.get("template"), "metadata-job-template")
    template_unknown = nested_unknown(unknown, "template")
    only_declared(template, template_unknown, METADATA_EXECUTION_KEYS, "metadata-job-setting")
    c.need(template.get("task_count") == 1 and template.get("parallelism") == 1, "metadata-job-single-task")
    task = one(template.get("template"), "metadata-job-task")
    task_unknown = nested_unknown(template_unknown, "template")
    only_declared(task, task_unknown, METADATA_TASK_KEYS, "metadata-job-setting")
    c.need(task.get("service_account") == METADATA_RUNTIME_EMAIL and task.get("max_retries") == 0 and
           task.get("timeout") == spec["timeout"] and task.get("execution_environment") == "EXECUTION_ENVIRONMENT_GEN2",
           "metadata-job-runtime")
    container = one(task.get("containers"), "metadata-job-container")
    only_declared(container, nested_unknown(task_unknown, "containers"), METADATA_CONTAINER_KEYS, "metadata-job-setting",
                  may_be_unknown=METADATA_CONTAINER_COMPUTED_BLOCKS)
    image = container.get("image")
    # 作成後のimageはDeploy Maintenance Operatorが所有する（専用packageか、作成時のAPI bootstrap）。
    c.need(type(image) is str and re.fullmatch(MAINTENANCE_JOB_IMAGE, image), "metadata-job-image")
    if actions == ["create"]:
        c.need(image == value["image_digest"], "metadata-job-bootstrap-image")
    c.need(container.get("command") == [METADATA_COMMAND] and container.get("args") == spec["args"], "metadata-job-command")
    environment = container.get("env")
    c.need(type(environment) is list and all(type(item) is dict for item in environment), "metadata-job-environment")
    env = {item.get("name"): item.get("value") for item in environment}
    c.need(len(env) == len(environment) and
           env == {"GOOGLE_CLOUD_PROJECT": c.PROJECT, "MYPAGE_ENVIRONMENT": c.ENVIRONMENT} and
           not any(item.get("value_source") for item in environment), "metadata-job-environment")
    for item in environment:
        only_declared(item, {}, METADATA_ENV_KEYS, "metadata-job-environment")
    resources = one(container.get("resources"), "metadata-job-resources")
    only_declared(resources, {}, METADATA_RESOURCES_KEYS, "metadata-job-setting")
    c.need(resources.get("limits") == {"cpu": "1", "memory": "512Mi"}, "metadata-job-limits")


def validate_metadata_resource(address, after, unknown, value, actions):
    """固定値の一致は呼び出し元が検査する。ここでは入れ子の設定・削除保護・unknownを確かめる。"""
    if address in {METADATA_SA, METADATA_SCHEDULER_SA}:
        c.need(after.get("disabled") is False and after.get("deletion_policy") == "PREVENT",
               "metadata-service-account-disabled")
    elif address in {METADATA_ROLE, METADATA_INVOKER_ROLE}:
        c.need(after.get("deletion_policy") == "PREVENT" and
               (after.get("deleted") is None if actions == ["create"] else after.get("deleted") in {None, False}),
               "metadata-role-deleted")
    elif address in METADATA_FIXED_IAM_MEMBERS:
        c.need(not c.has_unknown(unknown.get("condition")), "metadata-iam-unknown")
    elif address in METADATA_JOB.values():
        mode = next(mode for mode, item in METADATA_JOB.items() if item == address)
        validate_metadata_job(mode, after, value, actions, unknown)
    elif address in METADATA_SCHEDULE.values():
        retry = one(after.get("retry_config"), "metadata-schedule-retry")
        retry_unknown = one(unknown.get("retry_config") or [{}], "metadata-schedule-retry")
        # 失敗した起動は再試行しない（Job側もmax_retries=0）。retry_countが0でも
        # max_retry_durationが正なら再試行されるため、両方を既知の0に固定する。
        # backoffの各値（min/max_backoff_duration・max_doublings）は再試行しない限り使われない。
        c.need(retry.get("retry_count") == 0 and retry.get("max_retry_duration") == "0s" and
               not c.has_unknown({key: retry_unknown.get(key) for key in ("retry_count", "max_retry_duration")}),
               "metadata-schedule-retry")
    else:
        c.need(False, "metadata-resource-address")


def validate_cicd_metadata_job_refresh(address, before, after, value):
    """Operator配備によるimageの入れ替えだけを受け入れる。実行による出力値の変化は無視する。"""
    c.need(type(before) is dict and type(after) is dict, "metadata-job-refresh-shape")
    mode = next(mode for mode, item in METADATA_JOB.items() if item == address)
    validate_metadata_job(mode, before, value, ["no-op"])
    validate_metadata_job(mode, after, value, ["no-op"])
    c.need(metadata_job_mode(before) == metadata_job_mode(after) == mode, "metadata-job-refresh-config")
    c.need(maintenance_job_configuration(before) == maintenance_job_configuration(after),
           "metadata-job-refresh-config")


def release_resource_contract():
    """本番の配備用本人情報（Backend / Operator / Hosting）。DEVでは空。

    Cloud Run Service上の配備者バインディング（Backend の mypageBackendRelease、
    Hosting の roles/run.viewer）はCIにService IAMの変更権限を渡さないためオーナーが付与し、
    この契約には含めない。
    """
    if c.TARGET != "production":
        return {}
    resources = {}
    for name in RELEASE_COMPONENTS:
        account = c.release_account(name)
        title = RELEASE_TITLES[name]
        resources[RELEASE_SA[name]] = {
            "project": c.PROJECT, "account_id": c.RELEASES[name]["account_id"],
            "display_name": "MyPage " + title + " release", "description": RELEASE_SA_DESCRIPTIONS[name],
            "disabled": False, "deletion_policy": "PREVENT"}
        resources[RELEASE_POOL[name]] = {
            "project": c.PROJECT, "workload_identity_pool_id": c.RELEASES[name]["pool"],
            "display_name": "MyPage " + title + " release",
            "description": "Environment-scoped GitHub Actions trust for the MyPage " + title + " deploy.",
            "disabled": False, "mode": "FEDERATION_ONLY", "deletion_policy": "PREVENT"}
        resources[RELEASE_PROVIDER[name]] = {
            "project": c.PROJECT, "workload_identity_pool_id": c.RELEASES[name]["pool"],
            "workload_identity_pool_provider_id": c.RELEASE_PROVIDER,
            "display_name": "MyPage " + title + " workflow",
            "description": "GitHub OIDC provider restricted to the reviewed " + title + " deploy.",
            "disabled": False, "deletion_policy": "PREVENT",
            "attribute_condition": c.release_condition(name),
            "attribute_mapping": {"google.subject": c.RELEASE_SUBJECT},
            "oidc": [{"issuer_uri": "https://token.actions.githubusercontent.com", "allowed_audiences": []}]}
        resources[RELEASE_FEDERATION[name]] = {
            "service_account_id": "projects/" + c.PROJECT + "/serviceAccounts/" + account,
            "role": "roles/iam.workloadIdentityUser", "member": c.release_member(name)}
    resources[BACKEND_RELEASE_ROLE] = {
        "project": c.PROJECT, "role_id": "mypageBackendRelease", "title": "MyPage Backend release",
        "description": "Allows the Backend deployer to read and update the mypage-api Service it is bound on.",
        "stage": "GA", "deletion_policy": "PREVENT", "permissions": ["run.services.get", "run.services.update"]}
    resources[BACKEND_RELEASE_ACT_AS] = {
        "service_account_id": "projects/" + c.PROJECT + "/serviceAccounts/" + c.EMAIL,
        "role": "roles/iam.serviceAccountUser", "member": "serviceAccount:" + c.release_account("backend")}
    for name, address in RELEASE_REGISTRY_READER.items():
        resources[address] = {"project": c.PROJECT, "location": c.REGION, "repository": "mypage",
                              "role": "roles/artifactregistry.reader",
                              "member": "serviceAccount:" + c.release_account(name)}
    for address, (name, role) in RELEASE_PROJECT_ROLES.items():
        resources[address] = {"project": c.PROJECT, "role": role, "member": "serviceAccount:" + c.release_account(name)}
    return resources


def validate_release_resource(address, after, unknown, actions):
    """固定値の一致は呼び出し元が検査する。ここでは削除保護とunknownの扱いだけを確かめる。"""
    if address in RELEASE_SA.values():
        c.need(after.get("disabled") is False and after.get("deletion_policy") == "PREVENT",
               "release-service-account-disabled")
    elif address == BACKEND_RELEASE_ROLE:
        c.need(after.get("deletion_policy") == "PREVENT" and
               (after.get("deleted") is None if actions == ["create"] else after.get("deleted") in {None, False}),
               "release-role-deleted")
    elif address in RELEASE_PROVIDER.values():
        oidc = one(after.get("oidc"), "release-provider-oidc")
        empty_options(oidc, ("jwks_json",))
        c.need(not c.has_unknown({k: unknown.get(k) for k in ("attribute_condition", "attribute_mapping", "oidc")}),
               "release-provider-unknown")
    else:
        c.need(not c.has_unknown(unknown.get("condition")), "release-iam-unknown")


def resource_contract(*, runtime=True, public=True, value=None):
    """宣言された構成の期待資源。runtime=Falseは基盤だけ、publicは公開invokerの取り込みを含む。"""
    c.need(runtime or not public, "runtime-public-without-service")
    resources = c.resource_contract()
    if not runtime:
        return resources
    resources |= maintenance_resource_contract(value)
    resources |= metadata_cleanup_resource_contract(value)
    resources |= link_removal_resource_contract()
    resources |= release_resource_contract()
    resources |= {
        FIRESTORE: {"project": c.PROJECT, "role": "roles/datastore.user", "member": "serviceAccount:" + c.EMAIL},
        SERVICE: {"project": c.PROJECT, "name": "mypage-api", "location": c.REGION,
                  "ingress": "INGRESS_TRAFFIC_ALL", "deletion_policy": "PREVENT",
                  "deletion_protection": True, "invoker_iam_disabled": False, "launch_stage": "GA"},
    }
    if public:
        resources[INVOKER] = {"project": c.PROJECT, "location": c.REGION, "name": "mypage-api",
                              "role": "roles/run.invoker", "member": "allUsers"}
    return resources


def public_invoker_import_config():
    # 取り込めるのは承認済みのこのメンバーだけとし、入力値は埋め込まない。
    return 'import {\n  to = ' + INVOKER + '\n  id = "' + PUBLIC_INVOKER_IMPORT_ID + '"\n}\n'


# Cloud Run APIが番号固定の版で読むSecret（env名 → (Secret ID, runtime_settingsのフィールド)）。
PINNED_SECRET_ENV = {
    "MYPAGE_OAUTH_CLIENT_ID": ("mypage-oauth-client-id", "oauth_client_id_version"),
    "MYPAGE_OAUTH_CLIENT_SECRET": ("mypage-oauth-client-secret", "oauth_client_secret_version"),
    "MYPAGE_YOUTUBE_API_KEY": ("mypage-youtube-api-key", "youtube_api_key_version"),
}


def plain_environment(value):
    env = {"GOOGLE_CLOUD_PROJECT": c.PROJECT, "MYPAGE_ENVIRONMENT": c.ENVIRONMENT, "MYPAGE_REGION": c.REGION,
           "MYPAGE_SIGNER_EMAIL": c.EMAIL, "MYPAGE_INFRASTRUCTURE_READY": "true"}
    for name, field in (("MYPAGE_PROJECT_NUMBER", "project_number"), ("MYPAGE_WEB_APP_ID", "web_app_id"),
                        ("MYPAGE_PUBLIC_ORIGIN", "public_origin")):
        env[name] = value[field]
    if value["hosting_backend_host"]:
        env["MYPAGE_HOSTING_BACKEND_HOST"] = value["hosting_backend_host"]
    if value["read_metrics_enabled"]:
        env["MYPAGE_READ_METRICS"] = "true"
    return env


def one(value, check):
    c.need(type(value) is list and len(value) == 1 and type(value[0]) is dict, check)
    return value[0]


def empty_options(value, names):
    for name in names:
        c.need(value.get(name) in (None, "", False, 0, [], {}), "runtime-unsupported-option")


def validate_planned_revision(after, desired, service, actions, check):
    """作成時はリビジョン固定を認めず、no-opでは完全一致するReadyリビジョンだけを公開できる。"""
    if not desired:
        return
    c.need(actions == ["no-op"] and type(desired) is str, check)
    ready = after.get("latest_ready_revision")
    prefix = "projects/" + c.PROJECT + "/locations/" + c.REGION + "/services/" + service + "/revisions/"
    if type(ready) is str and ready.startswith(prefix):
        ready = ready[len(prefix):]
    c.need(type(ready) is str and desired == ready
           and re.fullmatch(re.escape(service) + r"-[a-z0-9-]{1,50}", desired), check)


def validate_maintenance_resource(address, after, unknown, value, actions):
    operator_email = "mypage-maintenance-job@" + c.PROJECT + ".iam.gserviceaccount.com"
    invoker_email = "mypage-maintenance-invoker@" + c.PROJECT + ".iam.gserviceaccount.com"
    if address in {MAINTENANCE_OPERATOR_SA, MAINTENANCE_INVOKER_SA}:
        c.need(after.get("disabled") is False and after.get("deletion_policy") == "PREVENT",
               "maintenance-service-account-disabled")
        return
    if address in {MAINTENANCE_ROLE, MAINTENANCE_IMAGE_ROLE, MAINTENANCE_READ_ROLE}:
        # deletedはプロバイダーの計算値なので、作成時だけunknownになる。
        # 既存ロールのno-opでは、毎回既知のfalseでなければならない。
        c.need(after.get("deletion_policy") == "PREVENT" and
               (after.get("deleted") is None if actions == ["create"] else after.get("deleted") in {None, False}),
               "maintenance-role-deleted")
        return
    if address == MAINTENANCE_POOL:
        c.need(after.get("display_name") == "MyPage maintenance GitHub", "maintenance-pool-display")
        return
    if address == MAINTENANCE_PROVIDER:
        c.need(not c.has_unknown({k: unknown.get(k) for k in ("attribute_condition", "attribute_mapping", "oidc")}), "maintenance-provider-unknown")
        c.need(after.get("attribute_condition") == maintenance_provider_condition(), "maintenance-provider-condition")
        c.need(after.get("attribute_mapping") == maintenance_provider_mapping(), "maintenance-provider-mapping")
        oidc = one(after.get("oidc"), "maintenance-provider-oidc")
        empty_options(oidc, ("jwks_json",))
        c.need(oidc.get("issuer_uri") == "https://token.actions.githubusercontent.com"
               and oidc.get("allowed_audiences") in (None, []), "maintenance-provider-issuer")
        return
    if address == MAINTENANCE_WIF:
        c.need(after.get("service_account_id") in {
            "projects/" + c.PROJECT + "/serviceAccounts/" + invoker_email,
            "projects/-/serviceAccounts/" + invoker_email,
        }, "maintenance-wif-service-account")
        expected_member = "principalSet://iam.googleapis.com/projects/" + c.PROJECT_NUMBER + "/locations/global/workloadIdentityPools/mypage-maintenance/attribute.workflow_ref/kani3camp/youtube-study-space/.github/workflows/mypage-maintenance.yml@" + c.REF
        c.need(after.get("member") == expected_member, "maintenance-wif-member")
        return
    if address in MAINTENANCE_FIXED_IAM_MEMBERS:
        c.need(not c.has_unknown(unknown.get("condition")), "maintenance-iam-unknown")
        return
    if address in {MAINTENANCE_JOB}:
        template = one(after.get("template"), "maintenance-job-template")
        c.need(template.get("task_count") == 1 and template.get("parallelism") == 1, "maintenance-job-single-task")
        task = one(template.get("template"), "maintenance-job-task")
        c.need(task.get("service_account") == operator_email and task.get("max_retries") == 0 and task.get("timeout") == "60s"
               and task.get("execution_environment") == "EXECUTION_ENVIRONMENT_GEN2", "maintenance-job-runtime")
        container = one(task.get("containers"), "maintenance-job-container")
        expected_command = "/app/mypage-maintenance-operator"
        image = container.get("image")
        c.need(type(image) is str and re.fullmatch(MAINTENANCE_JOB_IMAGE, image),
               "maintenance-job-image")
        if actions == ["create"]:
            # 初回作成だけはレビュー済みのAPI bootstrap digestを使う（以降はCI/CDが所有）。
            c.need(image == value["image_digest"], "maintenance-job-bootstrap-image")
        c.need(container.get("command") == [expected_command] and not container.get("args"), "maintenance-job-image-command")
        environment = container.get("env")
        c.need(type(environment) is list and all(type(item) is dict for item in environment), "maintenance-job-environment")
        env = {item.get("name"): item.get("value") for item in environment}
        c.need(len(env) == len(environment), "maintenance-job-environment")
        c.need(env == {"GOOGLE_CLOUD_PROJECT": c.PROJECT, "MYPAGE_ENVIRONMENT": c.ENVIRONMENT}, "maintenance-job-environment")
        resources = one(container.get("resources"), "maintenance-job-resources")
        c.need(resources.get("limits") == {"cpu": "1", "memory": "512Mi"}, "maintenance-job-limits")
        return
def maintenance_job_image(job):
    template = one(job.get("template"), "maintenance-job-template")
    task = one(template.get("template"), "maintenance-job-task")
    container = one(task.get("containers"), "maintenance-job-container")
    image = container.get("image")
    c.need(type(image) is str and re.fullmatch(MAINTENANCE_JOB_IMAGE, image),
           "maintenance-job-image")
    return image


def empty_list(value):
    """Treat the provider's null and [] as the same unset list; any other value is kept as-is."""
    return [] if value is None else value


def maintenance_job_configuration(job):
    """Return only Terraform-owned Job configuration; ignore execution/status metadata."""
    template = one(job.get("template"), "maintenance-job-template")
    task = one(template.get("template"), "maintenance-job-task")
    container = one(task.get("containers"), "maintenance-job-container")
    return {
        "project": job.get("project"),
        "name": job.get("name"),
        "location": job.get("location"),
        "deletion_policy": job.get("deletion_policy"),
        "deletion_protection": job.get("deletion_protection"),
        "launch_stage": job.get("launch_stage"),
        "template": {
            "task_count": template.get("task_count"),
            "parallelism": template.get("parallelism"),
            "task": {
                "service_account": task.get("service_account"),
                "max_retries": task.get("max_retries"),
                "timeout": task.get("timeout"),
                "execution_environment": task.get("execution_environment"),
                "container": {
                    "command": container.get("command"),
                    # providerは作成直後のStateでnull、refresh後に[]を返す。どちらも「指定なし」。
                    "args": empty_list(container.get("args")),
                    "resources": container.get("resources"),
                    "env": container.get("env"),
                },
            },
        },
    }


def validate_cicd_job_image_refresh(before, after, value):
    """Accept only CI-owned maintenance Job image refresh; executions may change output metadata."""
    c.need(type(before) is dict and type(after) is dict, "maintenance-job-refresh-shape")
    old_image, new_image = maintenance_job_image(before), maintenance_job_image(after)
    validate_maintenance_resource(MAINTENANCE_JOB, before, {}, value, ["no-op"])
    validate_maintenance_resource(MAINTENANCE_JOB, after, {}, value, ["no-op"])
    c.need(maintenance_job_configuration(before) == maintenance_job_configuration(after),
           "maintenance-job-refresh-config")
    return new_image



def validate_service(after, unknown, value, actions):
    # security入力だけknownを要求。revision等のprovider出力はTerraformに任せる。
    for template_mask in unknown.get("template", []) or []:
        c.need(not c.has_unknown({key: template_mask.get(key) for key in ("service_account", "timeout", "max_instance_request_concurrency", "execution_environment", "scaling")}), "runtime-config-unknown")
        for container_mask in template_mask.get("containers", []) or []:
            c.need(not c.has_unknown({key: container_mask.get(key) for key in ("image", "env", "command", "args", "resources")}), "runtime-config-unknown")
    scaling = one(after.get("scaling"), "runtime-service-scaling")
    c.need(scaling.get("min_instance_count") == 0 and scaling.get("max_instance_count") == (1 if c.TARGET == "development" else 3)
           and scaling.get("scaling_mode") == "AUTOMATIC", "runtime-service-capacity")
    empty_options(scaling, ("manual_instance_count",))
    traffic = one(after.get("traffic"), "runtime-traffic")
    c.need(traffic.get("type") == "TRAFFIC_TARGET_ALLOCATION_TYPE_LATEST" and traffic.get("percent") == 100, "runtime-latest-traffic")
    empty_options(traffic, ("tag",))
    validate_planned_revision(after, traffic.get("revision"), "mypage-api", actions, "runtime-traffic-revision")
    template = one(after.get("template"), "runtime-template")
    c.need(template.get("service_account") == c.EMAIL and template.get("timeout") == "30s"
           and template.get("max_instance_request_concurrency") == 40
           and template.get("execution_environment") == "EXECUTION_ENVIRONMENT_GEN2", "runtime-template-boundary")
    validate_planned_revision(after, template.get("revision"), "mypage-api", actions, "runtime-owned-revision")
    scaling = one(template.get("scaling"), "runtime-revision-scaling")
    c.need(scaling.get("min_instance_count") == 0 and scaling.get("max_instance_count") == (1 if c.TARGET == "development" else 3), "runtime-revision-capacity")
    container = one(template.get("containers"), "runtime-container")
    c.need(container.get("image") == value["image_digest"], "runtime-image-value")
    empty_options(container, ("command", "args"))
    probe = one(container.get("startup_probe"), "runtime-startup-probe")
    c.need(probe.get("initial_delay_seconds") == 0 and probe.get("timeout_seconds") == 1
           and probe.get("period_seconds") == 10 and probe.get("failure_threshold") == 3
           and probe.get("tcp_socket") == [{"port": 8080}], "runtime-startup-probe-value")
    port = one(container.get("ports"), "runtime-port")
    c.need(port == {"name": "http1", "container_port": 8080}, "runtime-port-value")
    resources = one(container.get("resources"), "runtime-resources")
    c.need(resources.get("limits") == {"cpu": "1", "memory": "512Mi"}
           and resources.get("cpu_idle") is True and resources.get("startup_cpu_boost") is False, "runtime-billing-resources")
    env = container.get("env")
    c.need(type(env) is list and all(type(e) is dict for e in env), "runtime-environment-shape")
    by_name = {e.get("name"): e for e in env}
    plain = plain_environment(value)
    secret = PINNED_SECRET_ENV
    c.need(len(by_name) == len(env) and set(by_name) == set(plain) | set(secret), "runtime-environment-set")
    for name, expected in plain.items():
        c.need(by_name[name].get("value") == expected and not by_name[name].get("value_source"), "runtime-environment-value")
    for name, (secret_id, field) in secret.items():
        c.need(not by_name[name].get("value"), "runtime-no-secret-payload")
        source = one(by_name[name].get("value_source"), "runtime-secret-source")
        c.need(one(source.get("secret_key_ref"), "runtime-secret-ref") == {"secret": secret_id, "version": value[field]}, "runtime-secret-pinned")


def service_image(service):
    container = one(one(service.get("template"), "runtime-image-template").get("containers"),
                    "runtime-image-container")
    image = container.get("image")
    # Terraform owns only the initial image. Every subsequent revision must be
    # an immutable digest in the fixed, environment-specific Artifact Registry.
    c.need(type(image) is str and re.fullmatch(
        re.escape(REPOSITORY) + r"@sha256:[a-f0-9]{64}", image),
        "runtime-serving-image")
    return image


def validate_cicd_image_refresh(before, after, value):
    """Allow CI-owned image revisions, never Terraform-owned config changes.

    Provider-computed revision metadata belongs to Terraform's native schema.
    Validate actual security configuration and relevant image provenance instead
    of restoring the retired full-field allowlist.
    """
    c.need(type(before) is dict and type(after) is dict, "runtime-refresh-shape")
    old_image, new_image = service_image(before), service_image(after)
    old_config = value | {"image_digest": old_image}
    old_env = one(one(before.get("template"), "runtime-refresh-template").get("containers"),
                  "runtime-refresh-container").get("env", [])
    c.need(type(old_env) is list, "runtime-refresh-env")
    if not any(entry.get("name") == "MYPAGE_HOSTING_BACKEND_HOST" for entry in old_env):
        # Historical initial Hosting binding is the sole permitted env addition.
        old_config["hosting_backend_host"] = ""
    # The State may still hold the retired consent-version env (both entries,
    # unchanged below). This observation does not accept them: the planned
    # after must drop them (retired_env_removal) or validate_service rejects it.
    validate_service(without_retired_env(before)[0], {}, old_config, ["no-op"])
    validate_service(without_retired_env(after)[0], {}, value | {"image_digest": new_image}, ["no-op"])
    # Keep only the configured security boundary stable. Revision/etag and
    # provider-normalized computed fields may legitimately differ.
    for key in ("project", "name", "location", "ingress", "deletion_policy",
                "deletion_protection", "invoker_iam_disabled", "launch_stage"):
        c.need(before.get(key) == after.get(key), "runtime-refresh-config")
    old_template = one(before.get("template"), "runtime-refresh-template")
    new_template = one(after.get("template"), "runtime-refresh-template")
    for key in ("service_account", "timeout", "max_instance_request_concurrency",
                "execution_environment", "scaling"):
        c.need(old_template.get(key) == new_template.get(key), "runtime-refresh-template-config")
    old_container = one(old_template.get("containers"), "runtime-refresh-container")
    new_container = one(new_template.get("containers"), "runtime-refresh-container")
    for key in ("ports", "resources", "startup_probe"):
        c.need(old_container.get(key) == new_container.get(key), "runtime-refresh-container-config")
    old_env, new_env = old_container.get("env"), new_container.get("env")
    c.need(type(new_env) is list, "runtime-refresh-env")
    if old_config["hosting_backend_host"] == "":
        # Permit only the original fixed Hosting host, not arbitrary env drift.
        c.need(old_env == [item for item in new_env
                           if item.get("name") != "MYPAGE_HOSTING_BACKEND_HOST"],
               "runtime-refresh-env")
    else:
        c.need(old_env == new_env, "runtime-refresh-env")
    if old_image != new_image:
        c.need(type(before.get("uid")) is str and before["uid"] == after.get("uid") and before["uid"],
               "runtime-image-identity")
        c.need(str(before.get("generation", "")).isdigit() and
               str(after.get("generation", "")).isdigit() and
               int(after["generation"]) > int(before["generation"]), "runtime-image-generation")
    return new_image


def plan_resources(plan, value=None):
    """Planの宣言から期待資源を求める。値を渡すと各資源の固定値も含める。"""
    declared_value, public = declared(plan)
    return resource_contract(runtime=declared_value is not None, public=public, value=value)


def validate_plan(plan):
    value, _ = declared(plan)
    if value is None:
        return c.validate_plan(plan)
    if value["read_metrics_from_revision"]:
        from read_metrics_transition import validate_plan as validate_transition
        return validate_transition(plan, value)
    return validate_initial_plan(plan)


# Terraform-side attributes the Service may adopt without a remote write.
# #1466 added deletion_policy after the last DEV Apply, so the existing State
# holds no value or the provider default; Terraform plans an update that only
# records PREVENT in State (provider 8.5.0 skips the API update for it).
STATE_ONLY_SERVICE_ATTRIBUTES = {"deletion_policy": ({None, "DELETE"}, "PREVENT")}


def state_only_service_update(address, change):
    """Return the adopted attribute names for the reviewed Service State-only update, else None."""
    if (address != SERVICE or change.get("actions") != ["update"] or change.get("replace_paths")
            or change.get("importing")):
        return None
    before, after, unknown = change.get("before"), change.get("after"), change.get("after_unknown") or {}
    if type(before) is not dict or type(after) is not dict or type(unknown) is not dict or c.has_unknown(unknown):
        return None
    changed = {key for key in set(before) | set(after) if before.get(key) != after.get(key)}
    if not changed or not changed <= set(STATE_ONLY_SERVICE_ATTRIBUTES):
        return None
    if any(before.get(key) not in STATE_ONLY_SERVICE_ATTRIBUTES[key][0] or
           after.get(key) != STATE_ONLY_SERVICE_ATTRIBUTES[key][1] for key in changed):
        return None
    return changed


# 固定したCloud Runプロバイダーの出力専用属性。設定のupdateでunknownになり得るが、
# 設定そのものではない。template・env・secrets・identity・trafficは含めない。
SERVICE_COMPUTED = frozenset({
    "etag", "generation", "observed_generation", "update_time", "last_modifier",
    "latest_created_revision", "latest_ready_revision", "terminal_condition",
    "conditions", "traffic_statuses", "reconciling",
})

# 同意版はソースの定数（system/core/mypage/policy.go）になり、Backendはこの2変数を参照しない。
# 既存Serviceに残る2変数をTerraformが外すin-place updateだけを、レビュー済みの遷移として許す。
RETIRED_SERVICE_ENV = frozenset({"MYPAGE_PRIVACY_VERSION", "MYPAGE_TERMS_VERSION"})


def without_retired_env(service):
    """旧同意版envを除いたServiceのコピーと、除いたかどうかを返す。

    旧env は2変数がそろい、平文の版文字列を持つ既知の形だけを受け入れる。片方だけ、
    重複、Secret参照などは拒否する。
    """
    c.need(type(service) is dict, "runtime-retired-environment")
    copy = deepcopy(service)
    container = one(one(copy.get("template"), "runtime-retired-environment").get("containers"),
                    "runtime-retired-environment")
    env = container.get("env")
    c.need(type(env) is list and all(type(item) is dict for item in env), "runtime-retired-environment")
    retired = [item for item in env if item.get("name") in RETIRED_SERVICE_ENV]
    if not retired:
        return copy, False
    c.need(len(retired) == len(RETIRED_SERVICE_ENV) and {item["name"] for item in retired} == RETIRED_SERVICE_ENV and
           all(set(item) <= {"name", "value", "value_source"} and not item.get("value_source") and
               type(item.get("value")) is str and re.fullmatch(r"[A-Za-z0-9._-]{1,64}", item["value"])
               for item in retired), "runtime-retired-environment")
    container["env"] = [item for item in env if item.get("name") not in RETIRED_SERVICE_ENV]
    return copy, True


def retired_env_removal(address, change):
    """旧同意版env 2個を外すだけのService in-place updateなら、変わる属性名を返す。他はNone。

    beforeに2変数がそろい、afterには無く、それ以外の設定（image・他のenvとその順序・
    Secret参照・identity・traffic等）がbeforeと完全に同じであることを要求する。
    unknownはプロバイダーの出力専用属性だけに限る。2変数が消えた後は一致しないため、
    この許可は一度きりで自然に失効する。
    """
    if (address != SERVICE or change.get("actions") != ["update"] or change.get("replace_paths")
            or change.get("importing")):
        return None
    before, after, unknown = change.get("before"), change.get("after"), change.get("after_unknown") or {}
    if type(before) is not dict or type(after) is not dict or type(unknown) is not dict:
        return None
    try:
        if c.has_unknown({key: value for key, value in unknown.items() if key not in SERVICE_COMPUTED}):
            return None
        stripped, removed = without_retired_env(before)
        _, remaining = without_retired_env(after)
    except c.ContractError:
        return None
    if not removed or remaining or service_configuration(stripped) != service_configuration(after):
        return None
    return {key for key in set(before) | set(after) if before.get(key) != after.get(key)}


def service_configuration(service):
    """Serviceの設定部分（プロバイダーの出力専用属性を除いたもの）を返す。"""
    return {key: value for key, value in service.items() if key not in SERVICE_COMPUTED}


def pinned_secret_versions(service):
    """Serviceが参照する番号固定のSecret版を {runtime_settingsのフィールド: 版} で返す。

    3つのenvがそれぞれ1回だけあり、平文の値を持たず、自分のSecretの番号固定の版
    （`latest` は不可）を参照する既知の形だけを受け入れる。
    """
    c.need(type(service) is dict, "runtime-secret-version-source")
    container = one(one(service.get("template"), "runtime-secret-version-source").get("containers"),
                    "runtime-secret-version-source")
    env = container.get("env")
    c.need(type(env) is list and all(type(item) is dict for item in env), "runtime-secret-version-source")
    versions = {}
    for name, (secret_id, field) in PINNED_SECRET_ENV.items():
        entries = [item for item in env if item.get("name") == name]
        c.need(len(entries) == 1 and not entries[0].get("value"), "runtime-secret-version-source")
        source = one(entries[0].get("value_source"), "runtime-secret-version-source")
        ref = one(source.get("secret_key_ref"), "runtime-secret-version-source")
        c.need(set(ref) == {"secret", "version"} and ref["secret"] == secret_id and type(ref["version"]) is str and
               re.fullmatch(r"[1-9][0-9]*", ref["version"]) is not None, "runtime-secret-version-source")
        versions[field] = ref["version"]
    return versions


def with_secret_versions(service, versions):
    """番号固定のSecret版だけを versions に置き換えたServiceのコピーを返す。"""
    copy = deepcopy(service)
    for item in copy["template"][0]["containers"][0]["env"]:
        if item.get("name") in PINNED_SECRET_ENV:
            item["value_source"][0]["secret_key_ref"][0]["version"] = versions[PINNED_SECRET_ENV[item["name"]][1]]
    return copy


def secret_version_rotation(address, change):
    """番号固定のSecret版だけを差し替えるService in-place updateなら、変わる属性名を返す。他はNone。

    OAuthクライアントの入れ替え（別プロジェクトへの移行を含む）やSecret値の更新は、
    オーナーがSecretに新しい版を足し、runtime_settingsの版番号を変えて行う。この遷移は
    そのときTerraformが計画するupdateだけを受け入れる。
    - beforeとafterで少なくとも1つの版が違い、版をafterのものに置き換えたbeforeが、
      出力専用属性を除いてafterと完全に同じであること（image・他のenvとその順序・Secret ID・
      identity・traffic等は変えられない）。
    - 差し替え先の版がruntime_settingsと一致することは、validate_serviceがno-opの最終状態として検証する。
    - 版の上げ下げは問わない。同じ経路で元の版へ戻せる。
    - Terraform外（コンソール・gcloud）で版が変わった場合はrefreshのdriftとして現れ、この遷移ではなく
      validate_cicd_image_refreshが拒否する。
    """
    if (address != SERVICE or change.get("actions") != ["update"] or change.get("replace_paths")
            or change.get("importing")):
        return None
    before, after, unknown = change.get("before"), change.get("after"), change.get("after_unknown") or {}
    if type(before) is not dict or type(after) is not dict or type(unknown) is not dict:
        return None
    try:
        if c.has_unknown({key: value for key, value in unknown.items() if key not in SERVICE_COMPUTED}):
            return None
        old, new = pinned_secret_versions(before), pinned_secret_versions(after)
    except c.ContractError:
        return None
    if old == new or service_configuration(with_secret_versions(before, new)) != service_configuration(after):
        return None
    return {key for key in set(before) | set(after) if before.get(key) != after.get(key)}


def secret_version_changes(plan):
    """Planが差し替える番号固定のSecret版を、公開できる形（env名と版番号）で返す。

    validate_planを通ったPlanにだけ使う。Secretの値・Secret ID・プロジェクトは含めない。
    """
    for item in plan.get("resource_changes", []) or []:
        change = item.get("change", {})
        if secret_version_rotation(item.get("address"), change):
            old, new = pinned_secret_versions(change["before"]), pinned_secret_versions(change["after"])
            return [{"env": name, "before": old[field], "after": new[field]}
                    for name, (_, field) in PINNED_SECRET_ENV.items() if old[field] != new[field]]
    return []


def validate_secret_rotation_scope(plan):
    """Planが番号固定のSecret版を差し替えるなら、それがPlan全体で唯一の変更であることを求める。

    差し替えるPlanならTrue、差し替えを含まないPlanならFalseを返す。削除を取り除く前の
    Plan全体に使う。
    - 対象Serviceを含むすべての資源が、移動（previous_address）やdeposedを伴わないこと。
    - 対象Serviceのupdateがただ1つで、ほかの資源はすべてimport・置換を伴わないno-opであること
      （作成・更新・削除・公開Invokerの取り込みや、ほかのレビュー済み遷移との同時実行は認めない）。
    - root outputがすべてno-opであること（Job Summaryに出ない変化を承認の対象に混ぜない）。
    """
    changes = plan.get("resource_changes", []) or []
    c.need(type(changes) is list and all(type(item) is dict for item in changes), "runtime-plan-resources")
    rotating = [item for item in changes if secret_version_rotation(item.get("address"), item.get("change") or {})]
    if not rotating:
        return False
    c.need(len(rotating) == 1, "runtime-secret-rotation-alone")
    for item in changes:
        c.need(not item.get("previous_address") and not item.get("deposed"), "runtime-secret-rotation-alone")
        if item is rotating[0]:
            continue
        change = item.get("change") or {}
        c.need(change.get("actions") == ["no-op"] and not change.get("importing") and
               not change.get("replace_paths"), "runtime-secret-rotation-alone")
    outputs = plan.get("output_changes") or {}
    c.need(type(outputs) is dict and all(type(change) is dict and change.get("actions") == ["no-op"]
                                         for change in outputs.values()), "runtime-secret-rotation-outputs")
    return True


def reviewed_service_update(address, change):
    """Refresh検査に渡す、レビュー済みServiceのupdateで変わる属性名（無ければNone）。"""
    return (state_only_service_update(address, change) or retired_env_removal(address, change) or
            secret_version_rotation(address, change))


def validate_initial_plan(plan):
    value, public = declared(plan)
    c.need(value is not None, "runtime-plan-settings")
    expected = resource_contract(runtime=True, public=public, value=value)
    # 版の差し替えは、ほかの変更と同じPlanに混ぜない（foundation_opsは削除を除く前のPlanでも確かめる）。
    validate_secret_rotation_scope(plan)
    changes = plan.get("resource_changes", [])
    c.need(type(changes) is list, "runtime-plan-resources")
    base = set(c.resource_contract())
    foundation = deepcopy(plan)
    foundation["resource_changes"] = [item for item in changes if item.get("address") in base]
    foundation["resource_drift"] = []
    refreshed = deepcopy(plan)
    refreshed["resource_drift"] = list(plan.get("resource_drift", []) or [])
    c.validate_refresh(refreshed, expected, reviewed_service_update)
    planned = {item.get("address"): item.get("change", {}) for item in changes}
    # Native refresh must remain a no-op. Only the CI/CD-owned Service/Job
    # images and provider-computed metadata may drift; never mask config changes.
    for observation in refreshed["resource_drift"]:
        change = observation.get("change", {})
        if observation.get("address") == SERVICE:
            c.need(change.get("actions") == ["update"] and
                   not c.has_unknown(change.get("after_unknown")), "runtime-refresh-action")
            rotation = secret_version_rotation(SERVICE, planned.get(SERVICE, {}))
            # 版の差し替えを計画しているときも、refreshで観測したStateは差し替え前の版のまま
            # でなければならない。観測の検査には、計画のbeforeが持つ差し替え前の版を使う。
            observed = value | pinned_secret_versions(planned[SERVICE]["before"]) if rotation else value
            validate_cicd_image_refresh(change.get("before"), change.get("after"), observed)
            if retired_env_removal(SERVICE, planned.get(SERVICE, {})):
                # 旧env除去のupdateは、refresh後のStateそのものから始まらなければならない。
                c.need(planned[SERVICE].get("before") == change.get("after"), "runtime-retired-environment-refresh")
            if rotation:
                # 版の差し替えも、refresh後のStateそのものから始まらなければならない。
                c.need(planned[SERVICE].get("before") == change.get("after"), "runtime-secret-rotation-refresh")
        elif observation.get("address") == MAINTENANCE_JOB:
            c.need(change.get("actions") == ["update"] and
                   not c.has_unknown(change.get("after_unknown")), "runtime-refresh-action")
            validate_cicd_job_image_refresh(change.get("before"), change.get("after"), value)
        elif observation.get("address") in METADATA_JOB.values():
            c.need(change.get("actions") == ["update"] and
                   not c.has_unknown(change.get("after_unknown")), "runtime-refresh-action")
            validate_cicd_metadata_job_refresh(observation["address"], change.get("before"), change.get("after"), value)
    c.validate_plan(foundation)
    seen = set()
    for item in changes:
        address = item.get("address")
        c.need(address in expected and address not in seen, "runtime-resource-address")
        seen.add(address)
        if address in base:
            continue
        c.need(item.get("mode") == "managed" and item.get("provider_name") == "registry.terraform.io/hashicorp/google", "runtime-resource-provider")
        change = item.get("change", {})
        # 初回配備とno-opだけを許可する。配信リビジョンの更新には別途レビューした遷移を使い、
        # この検査の許可範囲を暗黙に広げない。例外は、remote writeを伴わない
        # ServiceのState取り込み（state_only_service_update）だけで、no-opとして検証する。
        state_only = bool(state_only_service_update(address, change))
        # 2つ目の例外は、旧同意版env 2個だけを外すServiceのin-place update（retired_env_removal）。
        # afterは他の設定と同じくno-opの最終状態として検証する（imageはCI/CDが所有）。
        retired_env = bool(retired_env_removal(address, change))
        # 3つ目の例外は、番号固定のSecret版だけを差し替えるServiceのin-place update
        # （secret_version_rotation）。afterは同じくno-opの最終状態として、runtime_settingsの版と照合する。
        rotation = bool(secret_version_rotation(address, change))
        actions = ["no-op"] if state_only or retired_env or rotation else change.get("actions")
        # 4つ目の例外は、既存のmaintenance providerを短いgoogle.subjectとjob_workflow_refへ
        # 直す、レビュー済みのin-place update（reviewed_provider_update）だけ。
        c.need((actions in [["create"], ["no-op"]] or reviewed_provider_update(address, change)) and
               not change.get("replace_paths"), "runtime-resource-action")
        # 欠けた実行系資源は同じexact契約で初回作成できる。State外の同名資源は
        # Apply前にfoundation_ops.reject_unowned_resourcesが拒否する。
        importing = change.get("importing")
        if address == INVOKER:
            # 公開invokerはオーナーが追加し、CIは固定IDのimportでStateへ取り込むだけ。
            c.need(change.get("actions") == ["no-op"], "runtime-invoker-owner-managed")
            if importing:
                c.need(importing == {"id": PUBLIC_INVOKER_IMPORT_ID}, "runtime-invoker-import")
        else:
            c.need(not importing, "runtime-resource-action")
        after, unknown = change.get("after"), change.get("after_unknown", {})
        c.need(type(after) is dict and not after.get("condition"), "runtime-resource-after")
        for key, expected_value in expected[address].items():
            if (address == MAINTENANCE_JOB or address in METADATA_JOB.values()) and key == "template":
                continue
            if address == MAINTENANCE_PROVIDER and key in {"attribute_condition", "attribute_mapping", "oidc"}:
                continue
            if address == MAINTENANCE_WIF and key in {"service_account_id", "member"}:
                continue
            if address == INVOKER and key == "name":
                valid = after.get(key) in {expected_value, PUBLIC_INVOKER_NAME}
            elif address in {MAINTENANCE_JOB_INVOKER, MAINTENANCE_JOB_READER, OPERATOR_IMAGE_BINDING} and key == "name":
                valid = after.get(key) in {expected_value, MAINTENANCE_JOB_FULL_NAME}
            elif address in METADATA_JOB_IAM_TARGET and key == "name":
                valid = after.get(key) in {expected_value, METADATA_JOB_FULL_NAMES[METADATA_JOB_IAM_TARGET[address]]}
            elif address in RELEASE_REGISTRY_READER.values() and key == "repository":
                # After a read, the provider records the repository with its full path.
                valid = after.get(key) in {expected_value, REGISTRY_FULL_NAME}
            elif address in RELEASE_PROVIDER.values() and key == "oidc":
                oidc = one(after.get(key), "release-provider-oidc")
                valid = (oidc.get("issuer_uri") == "https://token.actions.githubusercontent.com" and
                         oidc.get("allowed_audiences") in (None, []))
            else:
                valid = after.get(key) == expected_value
            c.need(valid and not c.has_unknown(unknown.get(key)), "runtime-resource-value-" + address + "-" + key)
        if address in maintenance_resource_contract():
            validate_maintenance_resource(address, after, unknown, value, change.get("actions"))
        elif address in metadata_cleanup_resource_contract():
            validate_metadata_resource(address, after, unknown, value, change.get("actions"))
        elif address in link_removal_resource_contract():
            validate_link_removal_resource(address, after, unknown, change.get("actions"))
        elif address in release_resource_contract():
            validate_release_resource(address, after, unknown, change.get("actions"))
        elif address == SERVICE:
            if actions == ["no-op"]:
                # ignore_changes makes the actual serving digest authoritative.
                # Never compare it to the stale initial bootstrap digest or
                # trigger an infrastructure rollback.
                validate_service(after, unknown, value | {"image_digest": service_image(after)}, actions)
            else:
                validate_service(after, unknown, value, change.get("actions"))
    c.need(seen == set(expected), "runtime-resource-set")
    return {"resources": len(seen), "creates": sum(item["change"]["actions"] == ["create"] for item in changes)}
