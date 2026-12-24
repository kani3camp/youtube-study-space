"""MyPage基盤(Terraformで管理するサービスアカウント・Secret Manager・Artifact Registryなど)の固定ルールをまとめ、環境(dev/本番)ごとに検査する部品。認証情報やクラウドへの接続は使わない。

目的: 認証の条件・許可するリソース・Plan結果の判定ルールを1か所に決め、各スクリプトとテストが同じルールで判断できるようにする。
使われる場面: 単体では実行されない。foundation_ops.py・runtime_contract.py・backend_release.py などの配備スクリプトと、infra/mypage-platform/tests/ のテスト、Terraformのテスト(*.tftest.hcl)、terraform.yml(REFの取得)から読み込まれる。
失敗したとき: このファイル自体は部品なので、ルール違反は読み込んだスクリプトの失敗として現れる。
なくした場合: MyPage基盤のほぼ全スクリプトとテストが動かなくなる。
"""
from __future__ import annotations

import hashlib
import hmac
import json
import os
import re
from datetime import datetime
from pathlib import Path

TARGET = os.environ.get("MYPAGE_TARGET", "development")
TARGETS = {
    "development": {
        "project": "test-youtube-study-space", "project_number": "48101442817",
        "region": "asia-southeast2", "ref": "refs/heads/dev",
        "state": "dev", "environment": "development", "github_environment": "mypage-dev",
        "origin": "https://test--study-space.web.app", "max_instances": 1, "ga4_id": "G-E31NHW939V",
        "hosting_site": "test--study-space", "backend_host": "mypage-api-eu5mhkcewq-et.a.run.app",
    },
    "production": {
        "project": "youtube-study-space", "project_number": "906336399194",
        "region": "asia-northeast2", "ref": "refs/heads/main",
        "state": "prod", "environment": "production", "github_environment": "mypage-prod",
        "origin": "https://moku.work", "max_instances": 3, "ga4_id": "G-ZJ1VPVT2L2",
        # Cloud Runのホスト名は本番のServiceを作るまで決まらない。配備ワークフローが
        # GitHub Environmentの変数で受け取り、配備スクリプトが実資源の読み戻しと照合する。
        "hosting_site": "study-space", "backend_host": None,
    },
}
if TARGET not in TARGETS:
    raise ValueError("foundation-target")
CONFIG = TARGETS[TARGET]
PROJECT = CONFIG["project"]
PROJECT_NUMBER = CONFIG["project_number"]
REGION = CONFIG["region"]
REF = CONFIG["ref"]
ENVIRONMENT = CONFIG["environment"]
GITHUB_ENVIRONMENT = CONFIG["github_environment"]
ORIGIN = CONFIG["origin"]
MAX_INSTANCES = CONFIG["max_instances"]
GA4_ID = CONFIG["ga4_id"]
REPOSITORY = "kani3camp/youtube-study-space"
WORKFLOWS = REPOSITORY + "/.github/workflows/"


def workflow_ref(name):
    return WORKFLOWS + name + "@" + REF


REUSABLE_NAME = "mypage-foundation-authenticated.yml"
# Terraform Plan / Apply caller (the manual Terraform workflow).
CALLER = workflow_ref("terraform.yml")
REUSABLE = workflow_ref(REUSABLE_NAME)
# PR Plan: the owner's same-repository PR plans the DEV desired state with the
# manual Plan Environment and identity. It never takes the State lock and emits
# no commitment. Its ref is refs/pull/<n>/merge.
PR_REF = re.compile(r"refs/pull/([1-9][0-9]{0,8})/merge")
# 各imageは、それを配備するユースケースworkflowからだけbuildする。
# packageを分けることで、API配備がJob用imageを取り違えない。
IMAGE_COMPONENTS = {
    "api": {"package": "mypage-api", "dockerfile": "system/Dockerfile.mypage-api",
            "check": "system/scripts/check-mypage-image.sh", "caller": workflow_ref("deploy-mypage-api.yml")},
    "maintenance-operator": {"package": "mypage-maintenance-operator",
                             "dockerfile": "system/Dockerfile.mypage-maintenance-operator",
                             "check": "system/scripts/check-mypage-operator-image.sh",
                             "caller": workflow_ref("deploy-mypage-maintenance.yml")},
}
# アプリの配備単位。caller・reusable・SA・WIF pool の名前は DEV と本番で共通で、
# GitHub Environment だけが環境ごとの接頭辞（mypage-dev / mypage-prod）を持つ。
RELEASES = {
    "backend": {"caller": workflow_ref("deploy-mypage-api.yml"),
                "reusable": workflow_ref("mypage-backend-authenticated.yml"),
                "account_id": "mypage-backend-deploy", "pool": "mypage-backend"},
    "operator": {"caller": workflow_ref("deploy-mypage-maintenance.yml"),
                 "reusable": workflow_ref("mypage-operator-authenticated.yml"),
                 "account_id": "mypage-operator-deploy", "pool": "mypage-operator"},
    "hosting": {"caller": workflow_ref("deploy-mypage-frontend.yml"),
                "reusable": workflow_ref("mypage-hosting-authenticated.yml"),
                "account_id": "mypage-hosting-deploy", "pool": "mypage-hosting"},
}
RELEASE_PROVIDER = "github-actions"
# Google STS limits google.subject to 127 bytes, so the custom OIDC sub is not used.
RELEASE_SUBJECT = 'assertion.repository_id+":"+assertion.environment+":"+assertion.actor_id'


def release_environment(component):
    need(component in RELEASES, "release-component")
    return GITHUB_ENVIRONMENT + "-" + component


def release_account(component):
    need(component in RELEASES, "release-component")
    return RELEASES[component]["account_id"] + "@" + PROJECT + ".iam.gserviceaccount.com"


def release_provider(component):
    need(component in RELEASES, "release-component")
    return ("projects/" + PROJECT_NUMBER + "/locations/global/workloadIdentityPools/" +
            RELEASES[component]["pool"] + "/providers/" + RELEASE_PROVIDER)


def release_member(component):
    """The only principal that may impersonate the deployer SA: its own Environment and the owner."""
    need(component in RELEASES, "release-component")
    return ("principal://iam.googleapis.com/projects/" + PROJECT_NUMBER + "/locations/global/workloadIdentityPools/" +
            RELEASES[component]["pool"] + "/subject/340900071:" + release_environment(component) + ":54093651")


def release_condition(component):
    """Only the owner's first manual run of the component's Deploy workflow on the target ref.

    Pushes, PRs, other refs, identities, retries and the other environment remain denied.
    """
    need(component in RELEASES, "release-component")
    values = {"repository_id": "340900071", "repository_owner_id": "54093651",
              "actor_id": "54093651", "actor": "kani3camp", "repository": REPOSITORY,
              "ref": REF, "workflow_ref": RELEASES[component]["caller"],
              "job_workflow_ref": RELEASES[component]["reusable"],
              "event_name": "workflow_dispatch", "run_attempt": "1",
              "environment": release_environment(component)}
    values["sub"] = ":".join(key + ":" + values[key].replace(":", "%3A") for key in CLAIM_KEYS)
    condition = ("(" + " && ".join("assertion." + key + " == " + json.dumps(value) for key, value in values.items()) +
                 " && assertion.workflow_sha == assertion.job_workflow_sha)")
    need(len(condition) <= CONDITION_LIMIT, "release-condition-length")
    return condition


# DEV 専用の入口（deploy-mypage-*-dev.yml）。オーナーのほかに AI 用マシンアカウントも起動できる。
# 上の RELEASES（オーナー用の入口）の pool・provider・条件・許可は変えず、DEV 専用の入口だけの pool に分ける。
# NOTE: google.subject は pool の中でだけ区別される。pool を共用すると、片方の provider が発行した本人情報が
# もう片方の入口への許可にも一致し得るため、入口とコンポーネントごとに pool を分け、provider は1つだけにする。
# 本番・Operator・メンテナンス切替・Terraform の入口はここに加えない。
DEV_DISPATCHERS = {"54093651": "kani3camp", "370935761": "chee-su"}  # 不変の actor ID → login
DEV_DISPATCH_PROVIDER = "github-actions-dev"
DEV_DISPATCHES = {
    "backend": RELEASES["backend"] | {"caller": workflow_ref("deploy-mypage-api-dev.yml"),
                                      "pool": "mypage-dev-backend"},
    "hosting": RELEASES["hosting"] | {"caller": workflow_ref("deploy-mypage-frontend-dev.yml"),
                                      "pool": "mypage-dev-hosting"},
    # API image の登録だけを行う専用の本人情報。Terraform の Apply 用 SA は使わない。
    "image": {"caller": workflow_ref("deploy-mypage-api-dev.yml"),
              "reusable": workflow_ref("mypage-image-authenticated.yml"),
              "account_id": "mypage-image-push", "pool": "mypage-dev-image"},
}


def dev_dispatch(component):
    need(TARGET == "development", "dev-dispatch-target")
    need(component in DEV_DISPATCHES, "dev-dispatch-component")
    return DEV_DISPATCHES[component]


def dev_dispatch_environment(component):
    dev_dispatch(component)
    return GITHUB_ENVIRONMENT + "-" + component


def dev_dispatch_account(component):
    return dev_dispatch(component)["account_id"] + "@" + PROJECT + ".iam.gserviceaccount.com"


def dev_dispatch_provider(component):
    return ("projects/" + PROJECT_NUMBER + "/locations/global/workloadIdentityPools/" +
            dev_dispatch(component)["pool"] + "/providers/" + DEV_DISPATCH_PROVIDER)


def dev_dispatch_members(component):
    """The exact principals (one per allowed account) that may impersonate the component's DEV SA."""
    prefix = ("principal://iam.googleapis.com/projects/" + PROJECT_NUMBER + "/locations/global/workloadIdentityPools/" +
              dev_dispatch(component)["pool"] + "/subject/340900071:" + dev_dispatch_environment(component) + ":")
    return [prefix + actor_id for actor_id in DEV_DISPATCHERS]


def dev_dispatch_condition(component):
    """Only an allowed account's first manual run of the DEV-only entry workflow on dev."""
    entry = dev_dispatch(component)
    values = {"repository_id": "340900071", "repository_owner_id": "54093651", "repository": REPOSITORY,
              "ref": REF, "workflow_ref": entry["caller"], "job_workflow_ref": entry["reusable"],
              "event_name": "workflow_dispatch", "run_attempt": "1",
              "environment": dev_dispatch_environment(component)}
    values["sub"] = ":".join(key + ":" + values[key].replace(":", "%3A") for key in CLAIM_KEYS)
    actors = " || ".join("(assertion.actor_id == " + json.dumps(actor_id) + " && assertion.actor == " +
                         json.dumps(login) + ")" for actor_id, login in DEV_DISPATCHERS.items())
    condition = ("(" + " && ".join("assertion." + key + " == " + json.dumps(value) for key, value in values.items()) +
                 " && (" + actors + ") && assertion.workflow_sha == assertion.job_workflow_sha)")
    need(len(condition) <= CONDITION_LIMIT, "dev-dispatch-condition-length")
    return condition


def is_dev_dispatch(env, component):
    return (TARGET == "development" and component in DEV_DISPATCHES and
            env.get("GITHUB_WORKFLOW_REF") == DEV_DISPATCHES[component]["caller"])


def release_dispatcher(env, component):
    """入口と起動者について、この実行に求める値。許可リストを使うのは DEV 専用の入口だけ。"""
    if not is_dev_dispatch(env, component):
        need(component in RELEASES, "release-component")
        return {"GITHUB_WORKFLOW_REF": RELEASES[component]["caller"], "GITHUB_ACTOR_ID": "54093651",
                "GITHUB_ACTOR": "kani3camp", "GITHUB_TRIGGERING_ACTOR": "kani3camp"}
    actor_id = env.get("GITHUB_ACTOR_ID")
    need(actor_id in DEV_DISPATCHERS, "dev-dispatch-actor")
    login = DEV_DISPATCHERS[actor_id]
    return {"GITHUB_WORKFLOW_REF": DEV_DISPATCHES[component]["caller"], "GITHUB_ACTOR_ID": actor_id,
            "GITHUB_ACTOR": login, "GITHUB_TRIGGERING_ACTOR": login}


def auth_outputs(env, component):
    """ワークフローの認証ステップへ渡す、ソースで決めた認証先。入力からは作らない。

    DEV 専用の入口だけ provider を出力する。オーナー用の入口は Environment の変数を使い続ける。
    """
    if is_dev_dispatch(env, component):
        return {"service_account": dev_dispatch_account(component), "project": PROJECT,
                "workload_identity_provider": dev_dispatch_provider(component)}
    return {"service_account": release_account(component), "project": PROJECT}


# 環境ルートが呼ぶ唯一のmodule。count/for_eachを持たない。
MODULE = "module.platform"
STATE_KEY = "youtube-study-space/mypage-platform/" + CONFIG["state"] + "/terraform.tfstate"
WORKSPACE_PREFIX = "youtube-study-space/mypage-platform/" + CONFIG["state"] + "/workspaces"
EMAIL = "mypage-api@" + PROJECT + ".iam.gserviceaccount.com"
SECRETS = ("oauth_client_id", "oauth_client_secret", "youtube_api_key")
SECRET_IDS = dict(zip(SECRETS, ("mypage-oauth-client-id", "mypage-oauth-client-secret", "mypage-youtube-api-key")))
CLAIM_KEYS = ("repository_id", "repository_owner_id", "environment", "ref", "workflow_ref", "job_workflow_ref", "event_name")


class ContractError(ValueError):
    """ソースで定義した固定の検査ラベルだけを使い、拒否した値は含めない。"""


def need(value, check="contract"):
    if not value:
        raise ContractError(check)


def canonical(value):
    return json.dumps(value, sort_keys=True, separators=(",", ":"), allow_nan=False).encode()


def image_component(env):
    component = env.get("MYPAGE_IMAGE_COMPONENT")
    need(component in IMAGE_COMPONENTS, "image-component")
    return IMAGE_COMPONENTS[component]


def caller(env, *, image=False):
    return image_component(env)["caller"] if image else CALLER


def pr_subject(number):
    need(type(number) is str and re.fullmatch(r"[1-9][0-9]{0,8}", number), "pr-number")
    ref = "refs/pull/" + number + "/merge"
    values = ("340900071", "54093651", GITHUB_ENVIRONMENT + "-plan", ref, WORKFLOWS + "terraform.yml@" + ref,
              WORKFLOWS + REUSABLE_NAME + "@" + ref, "pull_request")
    return ":".join(key + ":" + value.replace(":", "%3A") for key, value in zip(CLAIM_KEYS, values))


def subject(kind, event_name="workflow_dispatch", workflow=CALLER):
    # Every credentialed MyPage operation is an owner's manual dispatch.
    need(kind in {"plan", "apply"} and event_name == "workflow_dispatch")
    need(workflow in {CALLER} | {item["caller"] for item in IMAGE_COMPONENTS.values()}, "subject-workflow")
    values = ("340900071", "54093651", GITHUB_ENVIRONMENT + "-" + kind, REF, workflow, REUSABLE, event_name)
    return ":".join(key + ":" + value.replace(":", "%3A") for key, value in zip(CLAIM_KEYS, values))


# GCP rejects a provider attribute condition longer than this.
CONDITION_LIMIT = 4096


def provider_condition():
    """Exact condition for the owner-managed `mypage-foundation` WIF provider.

    Dispatch: the custom `sub` already pins Environment, ref, caller, reusable
    and event, so each allowed (Environment, caller) pair is one exact `sub`.
    Plan admits only the Terraform caller; Apply admits the Terraform caller and
    each image's own Deploy workflow.

    PR Plan: the owner's PR may use only the Plan Environment. The ref differs
    per PR, so the clause binds the caller and reusable to the token's own
    `refs/pull/<n>/merge` ref instead of listing exact subjects. Push is never
    admitted.
    """
    pairs = [("plan", CALLER), ("apply", CALLER)]
    pairs += [("apply", item["caller"]) for _, item in sorted(IMAGE_COMPONENTS.items())]
    subjects = [subject(kind, "workflow_dispatch", workflow) for kind, workflow in pairs]
    common = {"repository_id": "340900071", "repository_owner_id": "54093651",
              "actor_id": "54093651", "actor": "kani3camp", "repository": REPOSITORY,
              "ref": REF, "job_workflow_ref": REUSABLE, "event_name": "workflow_dispatch",
              "run_attempt": "1"}
    dispatch = (" && ".join("assertion." + key + " == " + json.dumps(value) for key, value in common.items()) +
                " && assertion.workflow_sha == assertion.job_workflow_sha" +
                " && assertion.sub in " + json.dumps(subjects, separators=(", ", ": ")))
    values = {"repository_id": "340900071", "repository_owner_id": "54093651", "actor_id": "54093651",
              "actor": "kani3camp", "repository": REPOSITORY, "event_name": "pull_request",
              "environment": GITHUB_ENVIRONMENT + "-plan"}
    pull_request = (" && ".join("assertion." + key + " == " + json.dumps(value) for key, value in values.items()) +
                    " && assertion.run_attempt.matches('^[1-9][0-9]*$')" +
                    " && assertion.ref.matches(" + json.dumps("^" + PR_REF.pattern + "$") + ")" +
                    " && assertion.workflow_ref == " + json.dumps(WORKFLOWS + "terraform.yml@") + " + assertion.ref" +
                    " && assertion.job_workflow_ref == " + json.dumps(WORKFLOWS + REUSABLE_NAME + "@") + " + assertion.ref" +
                    " && assertion.workflow_sha == assertion.job_workflow_sha")
    # Production trust stays main-only: a PR never plans Production.
    condition = "(" + dispatch + ") || (" + pull_request + ")" if TARGET == "development" else dispatch
    need(len(condition) <= CONDITION_LIMIT, "provider-condition-length")
    return condition


def trust_policy(account, kind):
    need(re.fullmatch(r"[0-9]{12}", account))
    principal = {"Federated": f"arn:aws:iam::{account}:oidc-provider/token.actions.githubusercontent.com"}
    # Apply is dispatch-only; Plan also admits the owner's PR Plan.
    statements = [{
        "Effect": "Allow", "Action": "sts:AssumeRoleWithWebIdentity", "Principal": principal,
        "Condition": {"StringEquals": {"token.actions.githubusercontent.com:aud": "sts.amazonaws.com",
                                        "token.actions.githubusercontent.com:sub": subject(kind),
                                        # 変更されないactorの照合はSTSでも行う。ワークフロー内の検査だけでは変更できてしまう。
                                        "token.actions.githubusercontent.com:actor_id": "54093651"}},
    }]
    if kind == "plan" and TARGET == "development":
        # The PR number varies, so only it is a wildcard. Production stays main-only.
        pattern = pr_subject("1").replace("refs/pull/1/merge", "refs/pull/*/merge")
        statements.append({
            "Effect": "Allow", "Action": "sts:AssumeRoleWithWebIdentity", "Principal": principal,
            "Condition": {"StringEquals": {"token.actions.githubusercontent.com:aud": "sts.amazonaws.com",
                                            "token.actions.githubusercontent.com:actor_id": "54093651"},
                          "StringLike": {"token.actions.githubusercontent.com:sub": pattern}},
        })
    return {"Version": "2012-10-17", "Statement": statements}


def backend_policy(bucket, kind):
    need(kind in {"plan", "apply"} and re.fullmatch(r"[a-z0-9][a-z0-9.-]{1,61}[a-z0-9]", bucket))
    arn = "arn:aws:s3:::" + bucket
    return {"Version": "2012-10-17", "Statement": [
        {"Sid": "MyPageDefaultState", "Effect": "Allow", "Action": ["s3:GetObject"] + (["s3:PutObject"] if kind == "apply" else []), "Resource": arn + "/" + STATE_KEY},
        {"Sid": "MyPageNativeLock", "Effect": "Allow", "Action": ["s3:GetObject", "s3:PutObject", "s3:DeleteObject"], "Resource": arn + "/" + STATE_KEY + ".tflock"},
        {"Sid": "MyPageDiscovery", "Effect": "Allow", "Action": "s3:ListBucket", "Resource": arn,
         "Condition": {"StringEquals": {"s3:prefix": [STATE_KEY, STATE_KEY + ".tflock", WORKSPACE_PREFIX + "/"]}}},
    ]}


# 手動Terraform（terraform.yml）が呼ぶ唯一のMyPage操作。環境ごとの宣言を常にそのままPlan/Applyする。
MODES = ("desired-plan", "desired-apply")


def validate_mode(mode):
    need(mode in MODES, "mypage-mode")


def pr_context(env):
    """Admit only the owner's same-repository PR Plan of the DEV desired state."""
    need(TARGET == "development", "pr-plan-target")
    expected = {"GITHUB_REPOSITORY": REPOSITORY, "GITHUB_REPOSITORY_ID": "340900071",
                "GITHUB_REPOSITORY_OWNER_ID": "54093651", "GITHUB_EVENT_NAME": "pull_request",
                "GITHUB_ACTOR": "kani3camp", "GITHUB_ACTOR_ID": "54093651",
                "MYPAGE_PR_HEAD_REPOSITORY": REPOSITORY, "MYPAGE_MODE": "desired-plan",
                "TF_WORKSPACE": "default"}
    need(all(env.get(k) == v for k, v in expected.items()), "pr-plan-context")
    need(re.fullmatch(r"[1-9][0-9]*", env.get("GITHUB_RUN_ATTEMPT", "")) is not None, "pr-plan-attempt")
    match = PR_REF.fullmatch(env.get("GITHUB_REF", ""))
    need(match is not None and match[1] == env.get("MYPAGE_PR_NUMBER"), "pr-plan-ref")
    need(env.get("GITHUB_WORKFLOW_REF") == WORKFLOWS + "terraform.yml@" + env["GITHUB_REF"], "pr-plan-caller")
    sha = env.get("GITHUB_SHA", "")
    need(re.fullmatch(r"[a-f0-9]{40}", sha) and env.get("MYPAGE_EXPECTED_SHA") == sha, "pr-plan-sha")


def is_pr(env):
    return env.get("GITHUB_EVENT_NAME") == "pull_request"


def context(env, kind, *, image=False):
    if is_pr(env):
        need(kind == "plan" and not image, "pr-plan-role")
        return pr_context(env)
    need(kind in {"plan", "apply"})
    expected = {"GITHUB_REPOSITORY": REPOSITORY, "GITHUB_REPOSITORY_ID": "340900071",
                "GITHUB_REPOSITORY_OWNER_ID": "54093651", "GITHUB_EVENT_NAME": "workflow_dispatch",
                "GITHUB_ACTOR": "kani3camp", "GITHUB_ACTOR_ID": "54093651",
                "GITHUB_TRIGGERING_ACTOR": "kani3camp", "GITHUB_RUN_ATTEMPT": "1",
                "GITHUB_REF": REF, "GITHUB_WORKFLOW_REF": caller(env, image=image), "TF_WORKSPACE": "default"}
    need(env.get("GITHUB_EVENT_NAME") == "workflow_dispatch", "event-name")
    need(all(env.get(k) == v for k, v in expected.items()))
    sha = env.get("GITHUB_SHA", "")
    need(re.fullmatch(r"[a-f0-9]{40}", sha) and env.get("MYPAGE_EXPECTED_SHA") == sha)
    if image:
        need(kind == "apply" and env.get("MYPAGE_MODE") == "image-build")
    else:
        validate_mode(env.get("MYPAGE_MODE"))
        need(kind != "apply" or env["MYPAGE_MODE"].endswith("-apply"))


def resource_contract():
    """Terraform外の前提（Secret値・image）より前に必要で、常に宣言する基盤資源。"""
    resources = {"google_service_account.runtime": {"project": PROJECT, "account_id": "mypage-api"}}
    for name, secret_id in SECRET_IDS.items():
        resources["google_secret_manager_secret." + name] = {
            "project": PROJECT, "secret_id": secret_id, "deletion_protection": True,
            "replication": [{"auto": [{"customer_managed_encryption": []}], "user_managed": []}],
        }
        resources["google_secret_manager_secret_iam_member." + name + "_runtime"] = {
            "project": PROJECT, "secret_id": secret_id, "role": "roles/secretmanager.secretAccessor",
            "member": "serviceAccount:" + EMAIL,
        }
    resources["google_service_account_iam_member.runtime_signer"] = {
        "service_account_id": "projects/" + PROJECT + "/serviceAccounts/" + EMAIL,
        "role": "roles/iam.serviceAccountTokenCreator", "member": "serviceAccount:" + EMAIL,
    }
    resources["google_artifact_registry_repository.mypage"] = {
        "project": PROJECT, "location": REGION, "repository_id": "mypage",
        "description": "YouTube Study Space MyPage " + ENVIRONMENT + " images",
        "format": "DOCKER", "mode": "STANDARD_REPOSITORY",
        "cleanup_policy_dry_run": True, "docker_config": [{"immutable_tags": True}],
        "remote_repository_config": [], "virtual_repository_config": [], "cleanup_policies": [],
    }
    return {MODULE + "." + key: value for key, value in resources.items()}


def has_unknown(value):
    if isinstance(value, dict):
        return any(has_unknown(child) for child in value.values())
    if isinstance(value, list):
        return any(has_unknown(child) for child in value)
    need(value is None or type(value) is bool)
    return value is True


def registry_timestamp(value):
    need(type(value) is str, "registry-refresh-time-format")
    match = re.fullmatch(r"([0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2})(?:\.([0-9]{1,9}))?Z", value)
    need(match is not None, "registry-refresh-time-format")
    try:
        seconds = datetime.strptime(match[1], "%Y-%m-%dT%H:%M:%S")
    except ValueError:
        need(False, "registry-refresh-time-format")
    return seconds, int((match[2] or "").ljust(9, "0"))


def validate_refresh(plan, resources, state_only=None):
    """RefreshはStateの観測。provider出力の形は再定義せず、適用する操作と最終設定を検証する。

    state_only(address, planned_change) が属性名の集合を返す資源だけは、その属性を
    Terraform側のStateに取り込むupdateを許す（remote writeを伴わないreviewed遷移）。
    """
    planned = {item.get("address"): item for item in plan.get("resource_changes", [])}
    seen = set()
    for item in plan.get("resource_drift", []) or []:
        address = item.get("address")
        need(address in resources and address not in seen, "refresh-resource")
        seen.add(address)
        need(item.get("mode") == "managed" and item.get("provider_name") == "registry.terraform.io/hashicorp/google", "refresh-provider")
        change = item.get("change", {})
        need(change.get("actions") == ["update"] and not change.get("importing") and not change.get("replace_paths"), "refresh-action")
        # 変更を取り込むだけでありremote writeは行わない。最終desired値はvalidate_planで検査する。
        planned_change = planned.get(address, {}).get("change", {})
        allowed = state_only(address, planned_change) if state_only else None
        if not allowed:
            need(planned_change.get("actions") == ["no-op"], "refresh-planned-noop")
            need(planned_change.get("after") == change.get("after"), "refresh-planned-state")
        else:
            planned_after, observed = planned_change.get("after"), change.get("after")
            need(type(planned_after) is dict and type(observed) is dict, "refresh-planned-state")
            need({k: v for k, v in planned_after.items() if k not in allowed} ==
                 {k: v for k, v in observed.items() if k not in allowed}, "refresh-planned-state")


def validate_plan(plan):
    need(plan.get("format_version") == "1.2", "plan-format")
    need(plan.get("complete") is True, "plan-complete")
    need(plan.get("errored") is False, "plan-errored")
    validate_refresh(plan, resource_contract())
    need(not plan.get("deferred_changes"), "deferred-changes")
    need(not plan.get("action_invocations") and not plan.get("deferred_action_invocations"), "provider-actions")
    need(all(item.get("status") == "pass" for item in plan.get("checks", []) or []), "plan-checks")
    contract, seen = resource_contract(), set()
    for item in plan.get("resource_changes", []):
        address = item.get("address")
        need(address in contract and address not in seen and item.get("mode") == "managed", "resource-address-mode")
        seen.add(address)
        need(item.get("provider_name") == "registry.terraform.io/hashicorp/google", "resource-provider")
        change = item["change"]
        need(change.get("actions") in [["create"], ["no-op"]] and not change.get("importing") and not change.get("replace_paths"), "resource-action")
        after = change.get("after")
        need(type(after) is dict and not after.get("condition"), "resource-after-condition")
        for key, value in contract[address].items():
            if key == "replication":
                # 自動レプリケーションだけを許可する。プロバイダーバージョンによっては空リストを省略する。
                replication = after.get(key)
                need(type(replication) is list and len(replication) == 1, "secret-replication")
                need(not replication[0].get("user_managed") and len(replication[0].get("auto", [])) == 1, "secret-auto-replication")
                need(not replication[0]["auto"][0].get("customer_managed_encryption"), "secret-encryption")
            elif key == "secret_id" and address in {
                MODULE + ".google_secret_manager_secret_iam_member." + name + "_runtime"
                for name in SECRET_IDS
            }:
                # Google 8.5.0では、作成・再取得後のIAM資源のSecret識別子を完全リソース名で保存する。
                # 同じプロジェクトとSecretの完全一致だけを受け入れ、任意の接尾辞で照合しない。
                need(after.get(key) in {value, "projects/" + PROJECT + "/secrets/" + value}, "resource-value-secret_id")
            else:
                # keyは固定の資源仕様から取り、Planからは取らない。
                need(after.get(key) == value, "resource-value-" + key)
            need(not has_unknown(change.get("after_unknown", {}).get(key)), "resource-unknown-" + key)
        if address.endswith("google_service_account.runtime"):
            need(after.get("disabled") in {None, False}, "runtime-disabled")
    need(seen == set(contract), "resource-set")
    return {"resources": len(seen), "creates": sum(x["change"]["actions"] == ["create"] for x in plan["resource_changes"])}


def commitment(plan, state_version, sha, key):
    need(type(key) is str and len(key) >= 32)
    # Terraformは依存元を順序なしのrelevant_attributesとして列挙し、ネイティブPlanごとに順序が変わり得る。
    # 各エントリーの内容と重複数を保持する。他の配列、特にaction列と属性パスの順序は維持する。
    stable = {k: v for k, v in plan.items() if k != "timestamp"}
    if "relevant_attributes" in stable:
        need(type(stable["relevant_attributes"]) is list, "plan-relevant-attributes")
        stable["relevant_attributes"] = sorted(stable["relevant_attributes"], key=canonical)
    return hmac.new(key.encode(), canonical({"plan": stable, "state_version": state_version, "source": sha}), hashlib.sha256).hexdigest()


if __name__ == "__main__":
    import sys
    # Print-only helper for the owner; it performs no cloud call.
    arguments = sys.argv[1:]
    if arguments == ["provider-condition"]:
        print(provider_condition())
    elif len(arguments) == 3 and arguments[0] == "trust-policy" and arguments[2] in {"plan", "apply"}:
        print(json.dumps(trust_policy(arguments[1], arguments[2]), indent=2))
    else:
        need(False, "foundation-contract-command")
