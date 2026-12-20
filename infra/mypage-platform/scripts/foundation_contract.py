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
OWNER_ID = "54093651"
OWNER_LOGIN = "kani3camp"
# DEV専用のTerraform入口（terraform-dev.yml）を初回起動してよいアカウント（不変のID → login）。
# オーナーと委任先（AI用アカウント）。terraform.yml（手動Plan / Apply・PR Plan・本番）とimage build（Deploy
# ワークフロー）はオーナーだけのまま。委任先はtrustでもこの入口のsubの完全一致だけで許す。
DEV_CALLER_NAME = "terraform-dev.yml"
DEV_ACTORS = {OWNER_ID: OWNER_LOGIN, "370935761": "chee-su"}


def delegated_actors():
    """オーナー以外のDEV_ACTORS（ID → login）。"""
    return {actor_id: login for actor_id, login in DEV_ACTORS.items() if actor_id != OWNER_ID}


def admitted(actors, env):
    """起動者 = actor で、IDとloginの両方が文字列の登録済みの組。未登録のIDと欠けたloginをNone同士で一致させない。"""
    actor_id, login = env.get("GITHUB_ACTOR_ID"), env.get("GITHUB_ACTOR")
    return (type(actor_id) is str and type(login) is str and actor_id in actors and actors[actor_id] == login
            and env.get("GITHUB_TRIGGERING_ACTOR") == login)


def workflow_ref(name):
    return WORKFLOWS + name + "@" + REF


REUSABLE_NAME = "mypage-foundation-authenticated.yml"
# Terraform Plan / Apply caller (the manual Terraform workflow).
CALLER = workflow_ref("terraform.yml")
# DEV only: the DEV-only Terraform caller on REF (refs/heads/dev). Production has none.
DEV_CALLER = workflow_ref(DEV_CALLER_NAME) if TARGET == "development" else None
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
    if image:
        return image_component(env)["caller"]
    # DEV_CALLER only when the run claims it; context() then admits DEV_ACTORS instead of the owner.
    return DEV_CALLER if DEV_CALLER is not None and env.get("GITHUB_WORKFLOW_REF") == DEV_CALLER else CALLER


def pr_subject(number):
    need(type(number) is str and re.fullmatch(r"[1-9][0-9]{0,8}", number), "pr-number")
    ref = "refs/pull/" + number + "/merge"
    values = ("340900071", "54093651", GITHUB_ENVIRONMENT + "-plan", ref, WORKFLOWS + "terraform.yml@" + ref,
              WORKFLOWS + REUSABLE_NAME + "@" + ref, "pull_request")
    return ":".join(key + ":" + value.replace(":", "%3A") for key, value in zip(CLAIM_KEYS, values))


def subject(kind, event_name="workflow_dispatch", workflow=CALLER):
    # Every credentialed MyPage operation is a manual dispatch (PR Plans use pr_subject).
    need(kind in {"plan", "apply"} and event_name == "workflow_dispatch")
    callers = {CALLER} | {item["caller"] for item in IMAGE_COMPONENTS.values()}
    need(workflow in callers or (DEV_CALLER is not None and workflow == DEV_CALLER), "subject-workflow")
    values = ("340900071", "54093651", GITHUB_ENVIRONMENT + "-" + kind, REF, workflow, REUSABLE, event_name)
    return ":".join(key + ":" + value.replace(":", "%3A") for key, value in zip(CLAIM_KEYS, values))


# GCP rejects a provider attribute condition longer than this.
CONDITION_LIMIT = 4096


def provider_condition(*, dev_caller=False):
    """Exact condition for the owner-managed `mypage-foundation` WIF provider.

    dev_caller=False is the owner-only condition reviewed before #1873 (initial build and the owner's
    recovery); dev_caller=True appends the DEV-only caller clause, which only the explicit `delegated`
    step of the workflow design 4.6 applies (DEV only).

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
    # Production trust stays main-only and owner-only: a PR never plans Production.
    condition = "(" + dispatch + ") || (" + pull_request + ")" if TARGET == "development" else dispatch
    if dev_caller:
        condition += " || (" + dev_caller_clause() + ")"
    need(len(condition) <= CONDITION_LIMIT, "provider-condition-length")
    return condition


def dev_caller_clause():
    """DEV only: the first manual dispatch of DEV_CALLER (Plan or Apply) by DEV_ACTORS, nothing else.

    The owner's dispatch and PR clauses stay unchanged and owner-only. Image builds,
    PR Plans and terraform.yml never admit a delegate, so the `sub` list names only
    DEV_CALLER for the Plan and Apply Environments.
    """
    need(TARGET == "development" and DEV_CALLER is not None, "dev-caller-target")
    who = " || ".join("(assertion.actor_id == " + json.dumps(actor_id) + " && assertion.actor == " + json.dumps(login) + ")"
                      for actor_id, login in sorted(DEV_ACTORS.items()))
    # The exact `sub` already pins repository/owner ID, Environment, ref, caller,
    # reusable and event; the rest keeps the condition within CONDITION_LIMIT.
    common = {"repository": REPOSITORY, "run_attempt": "1"}
    subjects = [subject(kind, workflow=DEV_CALLER) for kind in ("plan", "apply")]
    return ("(" + who + ") && " +
            " && ".join("assertion." + key + " == " + json.dumps(value) for key, value in common.items()) +
            " && assertion.workflow_sha == assertion.job_workflow_sha" +
            " && assertion.sub in " + json.dumps(subjects, separators=(", ", ": ")))


# IAM's default quota for a role trust policy, counted without whitespace. The DEV Plan role carries
# the most statements; staying within the default keeps the role free of a quota increase.
TRUST_POLICY_LIMIT = 2048


def trust_policy_length(policy):
    return len(re.sub(r"\s", "", json.dumps(policy)))


def trust_policy(account, kind, *, dev_caller=False):
    """AWS State role trust. dev_caller=False is the owner-only trust reviewed before #1873; dev_caller=True
    adds the DEV-only caller statement (DEV only, the explicit `delegated` step of the workflow design 4.6)."""
    need(re.fullmatch(r"[0-9]{12}", account))
    need(kind in {"plan", "apply"}, "trust-kind")
    need(not dev_caller or TARGET == "development", "dev-caller-target")
    principal = {"Federated": f"arn:aws:iam::{account}:oidc-provider/token.actions.githubusercontent.com"}
    aud = {"token.actions.githubusercontent.com:aud": "sts.amazonaws.com"}

    def statement(condition):
        return {"Effect": "Allow", "Action": "sts:AssumeRoleWithWebIdentity", "Principal": principal, "Condition": condition}

    owner = {"StringEquals": aud | {"token.actions.githubusercontent.com:sub": subject(kind),
                                    # 変更されないactorの照合はSTSでも行う。ワークフロー内の検査だけでは変更できてしまう。
                                    "token.actions.githubusercontent.com:actor_id": OWNER_ID}}
    # The PR number varies, so only it is a wildcard. Production stays main-only.
    pattern = pr_subject("1").replace("refs/pull/1/merge", "refs/pull/*/merge")
    if not dev_caller:
        # Apply is dispatch-only; the DEV Plan also admits the owner's PR Plan in a second statement.
        statements = [statement(owner)]
        if kind == "plan" and TARGET == "development":
            statements.append(statement({"StringEquals": aud | {"token.actions.githubusercontent.com:actor_id": OWNER_ID},
                                         "StringLike": {"token.actions.githubusercontent.com:sub": pattern}}))
    elif kind == "plan":
        # The owner's manual Plan and PR Plan share one owner-only statement: the same aud and owner
        # actor_id, and a `sub` list of the exact manual subject and the PR pattern. The PR number varies,
        # so only it is a wildcard; the manual subject has none, so StringLike matches it exactly.
        exact = subject(kind)
        need("*" not in exact and "?" not in exact, "trust-exact-subject")
        statements = [statement({"StringEquals": aud | {"token.actions.githubusercontent.com:actor_id": OWNER_ID},
                                 "StringLike": {"token.actions.githubusercontent.com:sub": [exact, pattern]}})]
    else:
        # Apply is dispatch-only: the owner's exact statement stays as it is.
        statements = [statement(owner)]
    if dev_caller:
        # DEV_CALLER is a separate statement, so the owner's statement keeps its single actor and DEV_ACTORS
        # reach only the exact DEV_CALLER subject. AWS STS checks aud, sub and actor_id but not run_attempt
        # or who re-ran the job; the initial-run and dispatcher = actor checks are context() before any
        # credential and the GCP WIF condition.
        statements.append(statement({"StringEquals": aud | {
            "token.actions.githubusercontent.com:sub": subject(kind, workflow=DEV_CALLER),
            "token.actions.githubusercontent.com:actor_id": sorted(DEV_ACTORS)}}))
    policy = {"Version": "2012-10-17", "Statement": statements}
    need(trust_policy_length(policy) <= TRUST_POLICY_LIMIT, "trust-policy-length")
    return policy


# GCP WIF / AWS trust の委任の扱い（Core の bootstrap_normal_ops の 3 つに、初期構築の initial を加えた 4 つ）。
# keep: 読み取りに成功した現在値の委任の有無を保つ（オーナー経路の復旧。委任を加えも外しもしない。未作成では止まる）。
# initial: 未作成の資源の初期構築。不存在を独立に確かめたときだけオーナーだけの値。
# owner-only: 委任の節・文を外す（停止）。delegated: 加える（Secret 配布の保護を確かめた後の、workflow 設計 4.6 の
# 明示の操作だけ。DEV だけ）。
# keep と initial は現在の資源の読み取りが要るため、このモジュールではなく foundation_trust.py が扱う。
DELEGATION_MODES = ("keep", "owner-only", "delegated")
READBACK_MODES = ("keep", "initial")


def provider_conditions():
    """予定した provider condition（mode → 値）。本番には委任がないため owner-only だけ。"""
    values = {"owner-only": provider_condition()}
    if TARGET == "development":
        values["delegated"] = provider_condition(dev_caller=True)
    return values


def trust_policies(account, kind):
    """予定した AWS State role の trust（mode → 値）。本番には委任がないため owner-only だけ。"""
    values = {"owner-only": trust_policy(account, kind)}
    if TARGET == "development":
        values["delegated"] = trust_policy(account, kind, dev_caller=True)
    return values


def delegation_mode(candidates, actual):
    """actual が予定した値のどれと完全一致するか（'owner-only' / 'delegated'）。どれでもなければ None。"""
    return next((mode for mode, value in candidates.items() if actual == value), None)


def desired_delegation(candidates, actual, mode="keep"):
    """更新後の値。keep は現在の委任の有無を保ち、委任を新しく加えることも、有効な委任を外すこともない。

    keep の actual は、読み取りに成功した現在値だけ（foundation_trust.py）。未作成・空・空白・型の違う値は、
    取得の失敗と区別できないため受け付けずに止まる（未作成からの初期構築は initial の明示だけ）。現在値が予定の
    どれとも一致しない場合、委任の痕跡（DEV 専用 caller や委任先の ID・login）を含まない古いオーナー条件なら
    オーナーだけにする。痕跡を含む未知の値は、委任を黙って外したり残したりしないよう停止し、owner-only か
    delegated の明示を求める。
    """
    need(mode in DELEGATION_MODES and (mode == "keep" or mode in candidates), "delegation-mode")
    if mode != "keep":
        return candidates[mode]
    need(type(actual) is type(candidates["owner-only"]) and
         (actual.strip() != "" if isinstance(actual, str) else bool(actual)), "delegation-current-empty")
    current = delegation_mode(candidates, actual)
    if current:
        return candidates[current]
    text = actual if isinstance(actual, str) else json.dumps(actual)
    markers = [DEV_CALLER_NAME, *delegated_actors(), *delegated_actors().values()]
    need(not any(marker in text for marker in markers), "delegation-unknown")
    return candidates["owner-only"]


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
                "GITHUB_RUN_ATTEMPT": "1",
                "GITHUB_REF": REF, "GITHUB_WORKFLOW_REF": caller(env, image=image), "TF_WORKSPACE": "default"}
    need(env.get("GITHUB_EVENT_NAME") == "workflow_dispatch", "event-name")
    need(all(env.get(k) == v for k, v in expected.items()))
    # Initial run: the dispatching account is the actor. terraform.yml and image builds stay
    # owner-only; only DEV_CALLER (DEV, REF) admits DEV_ACTORS.
    dev_caller = not image and DEV_CALLER is not None and env.get("GITHUB_WORKFLOW_REF") == DEV_CALLER
    need(admitted(DEV_ACTORS if dev_caller else {OWNER_ID: OWNER_LOGIN}, env), "actor")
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


def cli_mode(arguments):
    """CLI の委任の扱い。DEV では owner-only / delegated の明示が必須（省略すると判定できないため止まる）。

    本番は委任がないため省略してよい（owner-only と同じ）。keep と initial は現在の資源の読み取りが要るため、
    このモジュールでは扱わず、標準入力も読まずに止まる（foundation_trust.py を使う）。
    """
    need(len(arguments) <= 1, "foundation-contract-command")
    if not arguments:
        need(TARGET == "production", "delegation-mode-required")
        return "owner-only"
    need(arguments[0] not in READBACK_MODES, "delegation-readback-required")
    return arguments[0]


def input_reader_condition(delegated=False):
    """非公開入力（Plan 照合鍵・実行設定）を Secret Manager から読む専用 WIF pool（`mypage-tf-inputs`）の condition。

    Terraform の caller（オーナーの `terraform.yml` の手動 Plan / Apply と、DEV の PR Plan）だけを許す。
    `mypage-foundation` provider と違い、image build の Deploy workflow（IMAGE_COMPONENTS の caller）は含めない。
    image build は同じ Apply SA を使うが、この pool の主体にはならないので Secret を読めない。
    delegated=True は DEV 専用入口（DEV_CALLER）の初回 dispatch を DEV_ACTORS に許す節を加える。DEV 専用入口が
    無いツリーや本番では停止する。既定はオーナーだけ（初期構築・復旧）。
    """
    owner = {"repository_id": "340900071", "repository_owner_id": "54093651", "actor_id": "54093651",
             "actor": "kani3camp", "repository": REPOSITORY, "ref": REF, "job_workflow_ref": REUSABLE,
             "event_name": "workflow_dispatch", "run_attempt": "1"}
    subjects = [subject(kind, "workflow_dispatch", CALLER) for kind in ("plan", "apply")]
    clauses = ["(" + " && ".join("assertion." + key + " == " + json.dumps(value) for key, value in owner.items()) +
               " && assertion.workflow_sha == assertion.job_workflow_sha" +
               " && assertion.sub in " + json.dumps(subjects, separators=(", ", ": ")) + ")"]
    if TARGET == "development":
        values = {"repository_id": "340900071", "repository_owner_id": "54093651", "actor_id": "54093651",
                  "actor": "kani3camp", "repository": REPOSITORY, "event_name": "pull_request",
                  "environment": GITHUB_ENVIRONMENT + "-plan"}
        clauses.append("(" + " && ".join("assertion." + key + " == " + json.dumps(value) for key, value in values.items()) +
                       " && assertion.run_attempt.matches('^[1-9][0-9]*$')" +
                       " && assertion.ref.matches(" + json.dumps("^" + PR_REF.pattern + "$") + ")" +
                       " && assertion.workflow_ref == " + json.dumps(WORKFLOWS + "terraform.yml@") + " + assertion.ref" +
                       " && assertion.job_workflow_ref == " + json.dumps(WORKFLOWS + REUSABLE_NAME + "@") + " + assertion.ref" +
                       " && assertion.workflow_sha == assertion.job_workflow_sha)")
    if delegated:
        dev_caller = globals().get("DEV_CALLER")
        actors = globals().get("DEV_ACTORS")
        need(TARGET == "development" and isinstance(dev_caller, str) and isinstance(actors, dict) and actors,
             "reader-delegation-unavailable")
        who = " || ".join("(assertion.actor_id == " + json.dumps(actor_id) + " && assertion.actor == " + json.dumps(login) + ")"
                          for actor_id, login in sorted(actors.items()))
        dev_subjects = [subject(kind, "workflow_dispatch", dev_caller) for kind in ("plan", "apply")]
        clauses.append("((" + who + ") && assertion.repository == " + json.dumps(REPOSITORY) +
                       " && assertion.run_attempt == \"1\" && assertion.workflow_sha == assertion.job_workflow_sha" +
                       " && assertion.sub in " + json.dumps(dev_subjects, separators=(", ", ": ")) + ")")
    condition = " || ".join(clauses)
    for item in IMAGE_COMPONENTS.values():
        need(item["caller"] not in condition, "reader-condition-image-caller")
    need(len(condition) <= CONDITION_LIMIT, "reader-condition-length")
    return condition


if __name__ == "__main__":
    import sys
    # Print-only helper for the owner; it performs no cloud call and reads no current value.
    # keep / initial (which read the current resource) are foundation_trust.py.
    arguments = sys.argv[1:]
    if arguments[:1] == ["provider-condition"]:
        mode = cli_mode(arguments[1:])
        print(desired_delegation(provider_conditions(), None, mode))
    elif arguments in (["input-reader-condition"], ["input-reader-condition", "--delegated"]):
        print(input_reader_condition(delegated=len(arguments) == 2))
    elif len(arguments) in {3, 4} and arguments[0] == "trust-policy" and arguments[2] in {"plan", "apply"}:
        mode = cli_mode(arguments[3:])
        print(json.dumps(desired_delegation(trust_policies(arguments[1], arguments[2]), None, mode), indent=2))
    else:
        need(False, "foundation-contract-command")
