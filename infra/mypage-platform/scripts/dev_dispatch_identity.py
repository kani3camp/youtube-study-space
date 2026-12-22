"""DEV 専用の配備入口(deploy-mypage-api-dev.yml・deploy-mypage-frontend-dev.yml)が使う DEV の GCP の権限を、オーナーが作る・止めるための手動スクリプト。既定は予定の表示だけ。

目的: 入口の許可リスト(foundation_contract.py の DEV_DISPATCHERS)のアカウントに、DEV の API イメージの登録・API の配備・画面の公開だけを開く。既存の provider とその条件、本番、Operator、メンテナンス切替、Terraform の本人情報には触れない。
使われる場面: オーナーが Cloud Shell などで手動実行する(手順は docs/mypage/release/backend-ci.md)。ワークフローからは呼ばれない。
失敗したとき: 想定と違う現状を見つけたら、書き込む前に止まる。途中で止まったら同じコマンドをもう一度実行すると、残りだけを行う。
なくした場合: DEV 専用の入口の権限を作り直す・止める手順がなくなる。オーナー用の入口には影響しない。

使い方:
  python3 dev_dispatch_identity.py                   現状を読み、作る予定を表示する(書き込まない)
  python3 dev_dispatch_identity.py --apply           足りないものだけを作り、読み直して確かめる
  python3 dev_dispatch_identity.py --revoke          オーナー以外の許可を外す予定を表示する(書き込まない)
  python3 dev_dispatch_identity.py --revoke --apply  オーナー以外の許可を外し、読み直して確かめる
"""
import json
import shutil
import subprocess
import sys
import time

import foundation_contract as c

OWNER_ID = "54093651"
ISSUER = "https://token.actions.githubusercontent.com"
FEDERATION_ROLE = "roles/iam.workloadIdentityUser"
# イメージの登録に使う、mypage リポジトリ1つだけの権限。イメージとタグの削除はできない。
IMAGE_ROLE = "roles/artifactregistry.writer"
COMPONENTS = ("image", "backend", "hosting")
COMMON = ["--project=" + c.PROJECT, "--quiet", "--format=json"]
# 作った直後のサービスアカウントは、許可の追加先からまだ見えないことがある。
RETRIES, RETRY_SECONDS = 6, 10


def gcloud(arguments, *, attempts=1):
    executable = shutil.which("gcloud")
    c.need(executable is not None, "dev-identity-tool")
    for attempt in range(attempts):
        result = subprocess.run([executable, *arguments, *COMMON], text=True, capture_output=True, timeout=180)
        if result.returncode == 0:
            return json.loads(result.stdout) if result.stdout.strip() else None
        if attempt + 1 < attempts:
            time.sleep(RETRY_SECONDS)
    print("gcloud " + " ".join(arguments[:4]) + ":\n" + result.stderr[-1500:], file=sys.stderr)
    raise c.ContractError("dev-identity-command")


def find(arguments, key, value):
    """一覧の取得完了で有無を確かめる。403 から不存在を推測しない。"""
    matches = [item for item in gcloud(arguments) or [] if item.get(key) == value]
    c.need(len(matches) <= 1, "dev-identity-ambiguous")
    return matches[0] if matches else None


def pool_name(component):
    return c.dev_dispatch_provider(component).split("/providers/")[0]


def bindings(policy):
    result = (policy or {}).get("bindings", [])
    c.need(not any(item.get("condition") for item in result), "dev-identity-conditional-binding")
    return result


def members(policy, role):
    return {member for item in bindings(policy) if item.get("role") == role for member in item.get("members", [])}


def account_policy(component):
    return gcloud(["iam", "service-accounts", "get-iam-policy", c.dev_dispatch_account(component)])


def provider(component):
    """DEV 専用の provider。あれば、ソースの定義と一致していなければならない。"""
    name = c.dev_dispatch_provider(component)
    found = find(["iam", "workload-identity-pools", "providers", "list", "--location=global",
                  "--workload-identity-pool=" + c.dev_dispatch(component)["pool"]], "name", name)
    if found is not None:
        oidc = found.get("oidc", {})
        c.need(found.get("state") == "ACTIVE" and not found.get("disabled", False) and
               found.get("attributeCondition") == c.dev_dispatch_condition(component) and
               found.get("attributeMapping") == {"google.subject": c.RELEASE_SUBJECT} and
               oidc.get("issuerUri") == ISSUER and not oidc.get("allowedAudiences") and not oidc.get("jwksJson"),
               "dev-identity-provider-drift")
    return found


def existing_account(component):
    account = find(["iam", "service-accounts", "list"], "email", c.dev_dispatch_account(component))
    c.need(account is None or not account.get("disabled", False), "dev-identity-account-disabled")
    return account


def existing_pool(component):
    pool = find(["iam", "workload-identity-pools", "list", "--location=global"], "name", pool_name(component))
    c.need(pool is None or (pool.get("state") == "ACTIVE" and not pool.get("disabled", False)),
           "dev-identity-pool-state")
    return pool


def confirm_project():
    c.need(c.TARGET == "development", "dev-identity-target")
    project = gcloud(["projects", "describe", c.PROJECT])
    c.need(str(project.get("projectNumber")) == c.PROJECT_NUMBER, "dev-identity-project")


def image_scope(account):
    """イメージ登録用の SA が、mypage リポジトリの1ロール以外を持たないことを確かめ、付与済みかを返す。"""
    repository = bindings(gcloud(["artifacts", "repositories", "get-iam-policy", "mypage", "--location=" + c.REGION]))
    if account is None:
        return False
    member = "serviceAccount:" + c.dev_dispatch_account("image")
    held = {item["role"] for item in repository if member in item.get("members", [])}
    c.need(held <= {IMAGE_ROLE}, "dev-identity-image-role")
    project = gcloud(["projects", "get-iam-policy", c.PROJECT])
    c.need(not any(member in item.get("members", []) for item in project.get("bindings", [])), "dev-identity-image-project-role")
    keys = gcloud(["iam", "service-accounts", "keys", "list", "--iam-account=" + c.dev_dispatch_account("image"),
                   "--managed-by=user"])
    c.need(not keys, "dev-identity-image-key")
    return bool(held)


def enable_steps():
    steps, grants = [], []
    for component in COMPONENTS:
        entry, email = c.dev_dispatch(component), c.dev_dispatch_account(component)
        account, pool = existing_account(component), existing_pool(component)
        if component == "image":
            granted = image_scope(account)
            if account is None:
                steps.append(("サービスアカウント " + entry["account_id"] + " を作る",
                              ["iam", "service-accounts", "create", entry["account_id"],
                               "--display-name=MyPage DEV API image publisher"], 1))
            if pool is None:
                steps.append(("WIF pool " + entry["pool"] + " を作る",
                              ["iam", "workload-identity-pools", "create", entry["pool"], "--location=global",
                               "--display-name=MyPage DEV image publisher"], 1))
            if not granted:
                steps.append(("Artifact Registry の mypage リポジトリだけに " + IMAGE_ROLE + " を付ける",
                              ["artifacts", "repositories", "add-iam-policy-binding", "mypage", "--location=" + c.REGION,
                               "--role=" + IMAGE_ROLE, "--member=serviceAccount:" + email], RETRIES))
        else:
            # 配備用の SA と pool は backend_identity.py などで作ったものを使い、ここでは作らない。
            c.need(account is not None and pool is not None, "dev-identity-" + component + "-missing")
        if pool is None or provider(component) is None:
            steps.append(("provider " + entry["pool"] + "/" + c.DEV_DISPATCH_PROVIDER + " を作る",
                          ["iam", "workload-identity-pools", "providers", "create-oidc", c.DEV_DISPATCH_PROVIDER,
                           "--location=global", "--workload-identity-pool=" + entry["pool"], "--issuer-uri=" + ISSUER,
                           "--attribute-mapping=google.subject=" + c.RELEASE_SUBJECT,
                           "--attribute-condition=" + c.dev_dispatch_condition(component)], 1))
        policy = account_policy(component) if account is not None else None
        held, wanted = members(policy, FEDERATION_ROLE), c.dev_dispatch_members(component)
        if component == "image":
            c.need(all(item.get("role") == FEDERATION_ROLE for item in bindings(policy)) and held <= set(wanted),
                   "dev-identity-image-federation")
        for member in wanted:
            if member not in held:
                grants.append((email.split("@")[0] + " の利用を actor " + member.rsplit(":", 1)[1] + " に許可する",
                               ["iam", "service-accounts", "add-iam-policy-binding", email,
                                "--role=" + FEDERATION_ROLE, "--member=" + member], RETRIES))
    # 利用の許可は、条件つきの provider がそろってから最後に足す。
    return steps + grants


def revoke_steps():
    """許可リストのうちオーナー以外が SA を使えないようにする。provider とほかの許可は残す。"""
    steps = []
    for component in COMPONENTS:
        if existing_account(component) is None:
            continue
        email, held = c.dev_dispatch_account(component), members(account_policy(component), FEDERATION_ROLE)
        for member in c.dev_dispatch_members(component):
            if member in held and not member.endswith(":" + OWNER_ID):
                steps.append((email.split("@")[0] + " の利用の許可を actor " + member.rsplit(":", 1)[1] + " から外す",
                              ["iam", "service-accounts", "remove-iam-policy-binding", email,
                               "--role=" + FEDERATION_ROLE, "--member=" + member], 1))
    return steps


def main(arguments):
    c.need(arguments in ([], ["--apply"], ["--revoke"], ["--revoke", "--apply"]), "dev-identity-arguments")
    plan = revoke_steps if "--revoke" in arguments else enable_steps
    confirm_project()
    steps = plan()
    print("対象: " + c.PROJECT + "（DEV）。既存の provider・条件・ほかの許可は変えません。")
    for title, _, _ in steps:
        print("  - " + title)
    if not steps:
        print("変更はありません（反映済みです）。")
        return
    if "--apply" not in arguments:
        print("予定の表示だけです。書き込みは行っていません。")
        return
    for title, command, attempts in steps:
        gcloud(command, attempts=attempts)
        print("済: " + title)
    c.need(plan() == [], "dev-identity-readback")
    print("反映を読み直して確かめました。")


if __name__ == "__main__":
    try:
        main(sys.argv[1:])
    except Exception as error:
        label = str(error) if type(error) is c.ContractError else type(error).__name__
        print("STOP: " + label + "。自動では再試行しません。もう一度実行すると、残りだけを行います。", file=sys.stderr)
        sys.exit(1)
