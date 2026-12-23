"""DEV 専用の配備入口(deploy-mypage-api-dev.yml・deploy-mypage-frontend-dev.yml)が使う DEV の GCP の権限を、オーナーが作る・止めるための手動スクリプト。既定は予定の表示だけ。

目的: 入口の許可リスト(foundation_contract.py の DEV_DISPATCHERS)のアカウントに、DEV の API イメージの登録・API の配備・画面の公開だけを開く。DEV 専用の入口だけの WIF pool を作り、配備用のサービスアカウントにはその個別の利用者だけを足す。オーナー用の pool・provider とその条件、本番、Operator、メンテナンス切替、Terraform の本人情報には触れない。
使われる場面: オーナーが Cloud Shell などで手動実行する(手順は docs/mypage/release/backend-ci.md)。ワークフローからは呼ばれない。
失敗したとき: 余分な provider や広い許可など、想定と違う現状を見つけたら、書き込む前に止まる。--revoke は、外したあとに許可が残っていれば失敗として知らせる。途中で止まったら同じコマンドをもう一度実行すると、残りだけを行う。
なくした場合: DEV 専用の入口の権限を作り直す・止める手順がなくなる。オーナー用の入口には影響しない。

使い方:
  python3 dev_dispatch_identity.py                   現状を読み、作る予定を表示する(書き込まない)
  python3 dev_dispatch_identity.py --apply           足りないものだけを作り、読み直して確かめる
  python3 dev_dispatch_identity.py --revoke          DEV 専用の入口の許可をすべて外す予定を表示する(書き込まない)
  python3 dev_dispatch_identity.py --revoke --apply  DEV 専用の入口の許可をすべて外し、残っていないことを確かめる
"""
import json
import shutil
import subprocess
import sys
import time

import foundation_contract as c

ISSUER = "https://token.actions.githubusercontent.com"
FEDERATION_ROLE = "roles/iam.workloadIdentityUser"
# サービスアカウントのトークンや鍵を作れるロール。プロジェクト全体に付くと、配備用の SA にも届く。
IMPERSONATION_ROLES = {FEDERATION_ROLE, "roles/iam.serviceAccountTokenCreator",
                       "roles/iam.serviceAccountOpenIdTokenCreator", "roles/iam.serviceAccountKeyAdmin"}
EVERYONE = {"allUsers", "allAuthenticatedUsers"}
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
    return (policy or {}).get("bindings", [])


def pool_of(member):
    """WIF の利用者(principal / principalSet)が属する pool の資源名。それ以外は None。"""
    kind, separator, name = member.partition("://iam.googleapis.com/")
    if not separator or kind.removeprefix("deleted:") not in ("principal", "principalSet"):
        return None
    return "/".join(name.split("/")[:6])


def dev_pools():
    return {pool_name(component) for component in COMPONENTS}


def owner_pools():
    return {c.release_provider(component).split("/providers/")[0] for component in COMPONENTS if component in c.RELEASES}


def account_policy(component):
    return gcloud(["iam", "service-accounts", "get-iam-policy", c.dev_dispatch_account(component)])


def held_members(component, policy):
    """この入口の利用者のうち、条件なしの正しいロールで許可済みのもの。"""
    return {member for item in bindings(policy) if item.get("role") == FEDERATION_ROLE and not item.get("condition")
            for member in item.get("members", []) if member in c.dev_dispatch_members(component)}


def unexpected_account_grants(component, policy):
    """SA を使える許可のうち、オーナー用の入口と DEV 専用の入口の個別の利用者以外のもの。"""
    known = set(c.dev_dispatch_members(component))
    if component in c.RELEASES:
        known.add(c.release_member(component))
    result = []
    for item in bindings(policy):
        for member in item.get("members", []):
            exact = item.get("role") == FEDERATION_ROLE and not item.get("condition") and member in known
            # イメージの登録用の SA は専用なので、ほかの許可は種類によらず想定外とする。
            reaches = (component == "image" or item.get("role") in IMPERSONATION_ROLES or
                       pool_of(member) is not None or member in EVERYONE)
            if reaches and not exact:
                result.append(c.dev_dispatch_account(component) + ": " + item["role"] + " / " + member)
    return result


def unexpected_shared_grants(pools):
    """プロジェクトと mypage リポジトリに直接付いた、pools の利用者への許可と、SA を使える広い許可。"""
    result = []
    for name, command in (("project", ["projects", "get-iam-policy", c.PROJECT]),
                          ("artifact-registry", ["artifacts", "repositories", "get-iam-policy", "mypage",
                                                 "--location=" + c.REGION])):
        for item in bindings(gcloud(command)):
            for member in item.get("members", []):
                federated = pool_of(member) is not None or member in EVERYONE
                if pool_of(member) in pools or (federated and item.get("role") in IMPERSONATION_ROLES):
                    result.append(name + ": " + item["role"] + " / " + member)
    return result


def refuse(items, code, label="想定外の許可"):
    for item in items:
        print(label + ": " + item, file=sys.stderr)
    c.need(not items, code)


def provider_list(pool):
    return gcloud(["iam", "workload-identity-pools", "providers", "list", "--location=global",
                   "--workload-identity-pool=" + pool]) or []


def provider(component):
    """DEV 専用の pool にあるただ1つの provider。あれば、ソースの定義と一致していなければならない。"""
    listed = provider_list(c.dev_dispatch(component)["pool"])
    c.need([item.get("name") for item in listed] in ([], [c.dev_dispatch_provider(component)]), "dev-identity-extra-provider")
    found = listed[0] if listed else None
    if found is not None:
        oidc = found.get("oidc", {})
        c.need(found.get("state") == "ACTIVE" and not found.get("disabled", False) and
               found.get("attributeCondition") == c.dev_dispatch_condition(component) and
               found.get("attributeMapping") == {"google.subject": c.RELEASE_SUBJECT} and
               oidc.get("issuerUri") == ISSUER and not oidc.get("allowedAudiences") and not oidc.get("jwksJson"),
               "dev-identity-provider-drift")
    return found


def clauses(condition):
    """&& だけでつないだ条件を、括弧・並び順・引用符・空白の違いを除いた項の集合にする。"""
    text = "".join((condition or "").replace("'", '"').split())
    if "||" in text or "?" in text:
        return set()
    return set(text.replace("(", "").replace(")", "").split("&&"))


def owner_provider_problems():
    """オーナー用の pool に、正本(foundation_contract.py)と同じ条件の provider が1つだけあることを確かめる。

    別の provider や条件の緩んだ provider があると、配備用の SA のオーナー用の許可に一致する本人情報を作れるため。
    NOTE: DEV のオーナー用 provider は手作業で作られ、条件の書き方と run_attempt の有無が正本と違うものがある。
    そのため文字列の一致は求めず、run_attempt 以外のすべての項を含むことを見る（項が多いぶんには狭くなるだけ）。
    """
    problems = []
    for component in COMPONENTS:
        if component not in c.RELEASES:
            continue
        pool, expected = c.RELEASES[component]["pool"], c.release_provider(component)
        listed = provider_list(pool)
        problems += [pool + ": 余分な provider " + str(item.get("name")) for item in listed if item.get("name") != expected]
        found = [item for item in listed if item.get("name") == expected]
        if len(found) != 1:
            problems.append(pool + ": provider " + c.RELEASE_PROVIDER + " がない")
            continue
        oidc = found[0].get("oidc") or {}
        if oidc.get("issuerUri") != ISSUER or oidc.get("jwksJson"):
            problems.append(pool + ": 発行元が違う")
        mapped = "".join(((found[0].get("attributeMapping") or {}).get("google.subject") or "").replace("'", '"').split())
        if mapped != c.RELEASE_SUBJECT:
            problems.append(pool + ": google.subject の対応づけが違う")
        missing = clauses(c.release_condition(component)) - clauses(found[0].get("attributeCondition")) - {'assertion.run_attempt=="1"'}
        if missing:
            problems.append(pool + ": 受入条件に足りない項 " + ", ".join(sorted(missing)))
    return problems


def existing_account(component):
    return find(["iam", "service-accounts", "list"], "email", c.dev_dispatch_account(component))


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
    if account is None:
        return False
    repository = bindings(gcloud(["artifacts", "repositories", "get-iam-policy", "mypage", "--location=" + c.REGION]))
    member = "serviceAccount:" + c.dev_dispatch_account("image")
    held = [item for item in repository if member in item.get("members", [])]
    c.need(all(item["role"] == IMAGE_ROLE and not item.get("condition") for item in held), "dev-identity-image-role")
    project = gcloud(["projects", "get-iam-policy", c.PROJECT])
    c.need(not any(member in item.get("members", []) for item in bindings(project)), "dev-identity-image-project-role")
    keys = gcloud(["iam", "service-accounts", "keys", "list", "--iam-account=" + c.dev_dispatch_account("image"),
                   "--managed-by=user"])
    c.need(not keys, "dev-identity-image-key")
    return bool(held)


def enable_steps():
    refuse(unexpected_shared_grants(dev_pools() | owner_pools()), "dev-identity-unexpected-grant")
    refuse(owner_provider_problems(), "dev-identity-owner-provider", "想定外の provider")
    steps, grants = [], []
    for component in COMPONENTS:
        entry, email = c.dev_dispatch(component), c.dev_dispatch_account(component)
        account, pool = existing_account(component), existing_pool(component)
        c.need(account is None or not account.get("disabled", False), "dev-identity-account-disabled")
        policy = account_policy(component) if account is not None else None
        refuse(unexpected_account_grants(component, policy), "dev-identity-unexpected-grant")
        if component == "image":
            granted = image_scope(account)
            if account is None:
                steps.append(("サービスアカウント " + entry["account_id"] + " を作る",
                              ["iam", "service-accounts", "create", entry["account_id"],
                               "--display-name=MyPage DEV API image publisher"], 1))
            if not granted:
                steps.append(("Artifact Registry の mypage リポジトリだけに " + IMAGE_ROLE + " を付ける",
                              ["artifacts", "repositories", "add-iam-policy-binding", "mypage", "--location=" + c.REGION,
                               "--role=" + IMAGE_ROLE, "--member=serviceAccount:" + email], RETRIES))
        else:
            # 配備用の SA は backend_identity.py などで作ったもの。ここでは作らない。
            c.need(account is not None, "dev-identity-" + component + "-missing")
        if pool is None:
            steps.append(("WIF pool " + entry["pool"] + " を作る",
                          ["iam", "workload-identity-pools", "create", entry["pool"], "--location=global",
                           "--display-name=MyPage DEV entry " + component], 1))
        if pool is None or provider(component) is None:
            steps.append(("provider " + entry["pool"] + "/" + c.DEV_DISPATCH_PROVIDER + " を作る",
                          ["iam", "workload-identity-pools", "providers", "create-oidc", c.DEV_DISPATCH_PROVIDER,
                           "--location=global", "--workload-identity-pool=" + entry["pool"], "--issuer-uri=" + ISSUER,
                           "--attribute-mapping=google.subject=" + c.RELEASE_SUBJECT,
                           "--attribute-condition=" + c.dev_dispatch_condition(component)], 1))
        held = held_members(component, policy)
        for member in c.dev_dispatch_members(component):
            if member not in held:
                grants.append((email.split("@")[0] + " の利用を actor " + member.rsplit(":", 1)[1] + " に許可する",
                               ["iam", "service-accounts", "add-iam-policy-binding", email,
                                "--role=" + FEDERATION_ROLE, "--member=" + member], RETRIES))
    # 利用の許可は、条件つきの provider がそろってから最後に足す。
    return steps + grants


def revoke_steps():
    """DEV 専用の pool から3つの SA への許可を、広い許可も含めてすべて外す。pool・provider とほかの許可は残す。

    無効化された SA があっても止まらず、その SA も含めて外す。
    """
    steps = []
    for component in COMPONENTS:
        if existing_account(component) is None:
            continue
        email = c.dev_dispatch_account(component)
        for item in bindings(account_policy(component)):
            for member in item.get("members", []):
                if pool_of(member) in dev_pools() and not item.get("condition"):
                    steps.append((email.split("@")[0] + " の " + item["role"] + " を外す: " + member.split("/workloadIdentityPools/")[1],
                                  ["iam", "service-accounts", "remove-iam-policy-binding", email,
                                   "--role=" + item["role"], "--member=" + member], 1))
    return steps


def confirm_revoked():
    """DEV 専用の pool からの許可、3つの SA を使える想定外の許可、オーナー用の pool の想定外の provider がないことを確かめる。"""
    remaining = unexpected_shared_grants(dev_pools())
    for component in COMPONENTS:
        if existing_account(component) is not None:
            policy = account_policy(component)
            remaining += unexpected_account_grants(component, policy)
            remaining += [c.dev_dispatch_account(component) + ": " + member for member in sorted(held_members(component, policy))]
    refuse(remaining, "dev-identity-revoke-remaining")
    problems = owner_provider_problems()
    if problems:
        print("DEV 専用の入口の許可は外してあります。ただし、オーナー用の pool に想定外の provider があります。", file=sys.stderr)
    refuse(problems, "dev-identity-owner-provider", "想定外の provider")


def main(arguments):
    c.need(arguments in ([], ["--apply"], ["--revoke"], ["--revoke", "--apply"]), "dev-identity-arguments")
    revoke, write = "--revoke" in arguments, "--apply" in arguments
    plan = revoke_steps if revoke else enable_steps
    confirm_project()
    steps = plan()
    print("対象: " + c.PROJECT + "（DEV）。オーナー用の pool・provider・条件・許可は変えません。")
    for title, _, _ in steps:
        print("  - " + title)
    if steps and not write:
        print("予定の表示だけです。書き込みは行っていません。")
        return
    for title, command, attempts in steps:
        gcloud(command, attempts=attempts)
        print("済: " + title)
    c.need(not steps or plan() == [], "dev-identity-readback")
    if revoke:
        confirm_revoked()
        print("DEV 専用の入口からの許可は残っていません。")
    elif steps:
        print("反映を読み直して確かめました。")
    else:
        print("変更はありません（反映済みです）。")


if __name__ == "__main__":
    try:
        main(sys.argv[1:])
    except Exception as error:
        label = str(error) if type(error) is c.ContractError else type(error).__name__
        print("STOP: " + label + "。自動では再試行しません。原因を確かめてからもう一度実行すると、残りだけを行います。", file=sys.stderr)
        sys.exit(1)
