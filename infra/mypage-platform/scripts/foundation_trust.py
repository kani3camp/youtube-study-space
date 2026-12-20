"""MyPage基盤の GCP WIF provider（`mypage-foundation` / `github-actions`）と AWS State role（Plan / Apply）の
trust の候補を、委任の扱いに従って1つだけ出力する、オーナー用の補助。クラウドへの書き込みはしない。

目的: 現在の値を読むときは、取得に成功して中身も照合できた値だけを候補の生成に使う。取得の失敗・空・空白・不正な出力・
部分的な出力のあとの失敗を「未作成」と取り違えて、有効な委任を外す値（オーナーだけの値）を成功として出さない。
使われる場面: オーナーが認証済みの管理端末で実行する（infra/mypage-platform/README.md と workflow 設計 4.5 / 4.6）。
  keep: 現在の値を読み、委任の有無を保つ（オーナー経路の復旧。未作成なら止まる）。provider-condition keep に
    --expect-current-stdin を付けると、呼び出し元が先に読んだ condition を標準入力で受け取り、自分の取得値と厳密に
    一致するときだけ候補を出す（workflow 設計 4.5。呼び出し元の判定と別の取得の値を混ぜない）。
  initial: 初期構築。取得の不存在の応答に加え、一覧で不存在を独立に確かめたときだけ、オーナーだけの値。
  owner-only / delegated: 明示した値（読み取りはせず、認証も要らない）。delegated は DEV だけ。
失敗したとき: 標準出力には何も出さず、検査の名前だけを標準エラーに出して終了コード 1 で止まる。
なくした場合: 委任の有無を保つ復旧と初期構築の候補を、取得の成否を確かめて作る手段がなくなる。
"""
from __future__ import annotations

import json
import os
import shutil
import subprocess
import sys

import foundation_contract as c

POOL = "mypage-foundation"
PROVIDER = "github-actions"
MODES = ("keep", "initial", "owner-only", "delegated")
# 不存在の応答の印。権限エラーなど他の失敗は不存在とみなさない（一覧で独立にも確かめる）。
GCP_MISSING, GCP_DENIED = "NOT_FOUND", "PERMISSION_DENIED"
AWS_MISSING, AWS_DENIED = "(NoSuchEntity)", "AccessDenied"
MISSING = object()
# provider-condition keep だけに付けられる。呼び出し元が先に読んだ condition を標準入力で受け取って突き合わせる。
EXPECT_CURRENT = "--expect-current-stdin"


def pool_name():
    return "projects/" + c.PROJECT_NUMBER + "/locations/global/workloadIdentityPools/" + POOL


def provider_name():
    return pool_name() + "/providers/" + PROVIDER


def role_name(kind):
    c.need(kind in {"plan", "apply"}, "trust-kind")
    return "youtube-study-space-" + c.GITHUB_ENVIRONMENT + "-" + kind


def read(tool, arguments, *, missing=None, denied=None):
    """読み取りの結果。終了コード 0 で標準出力の全体が JSON のときだけ、その値を返す。

    missing を指定したときだけ、終了コードが 0 以外で標準出力が空、標準エラーに missing があり denied がない応答を
    MISSING として返す。標準出力に何か出たあとの失敗は、不存在の印があっても未作成とせず止まる（初期構築を、
    途中まで値を返した資源に使わない）。それ以外の失敗も、出力を使わずに止まる。
    """
    executable = (shutil.which(tool + ".cmd") or shutil.which(tool)) if os.name == "nt" else shutil.which(tool)
    c.need(executable is not None, "trust-read-tool")
    try:
        result = subprocess.run([executable, *arguments], capture_output=True, text=True, timeout=120)
    except (OSError, subprocess.SubprocessError):
        c.need(False, "trust-read-command")
    if result.returncode != 0:
        c.need(missing is not None and result.stdout == "" and missing in result.stderr and denied not in result.stderr,
               "trust-read-command")
        return MISSING
    try:
        return json.loads(result.stdout)
    except ValueError:
        c.need(False, "trust-read-output")


def gcloud(*arguments, missing=False):
    return read("gcloud", [*arguments, "--project=" + c.PROJECT, "--format=json", "--quiet"],
                missing=GCP_MISSING if missing else None, denied=GCP_DENIED)


def aws(*arguments, missing=False):
    return read("aws", [*arguments, "--output", "json"], missing=AWS_MISSING if missing else None, denied=AWS_DENIED)


def names(value, prefix):
    """gcloud の一覧の名前。一覧（list）で、全要素が対象のプロジェクトの名前を持つときだけ。"""
    c.need(type(value) is list and all(type(item) is dict and type(item.get("name")) is str and
                                       item["name"].startswith(prefix) for item in value), "trust-read-list")
    return {item["name"] for item in value}


def current_condition():
    """読み取りに成功した provider の condition（ACTIVE で、名前が一致し、空でない文字列）。"""
    provider = gcloud("iam", "workload-identity-pools", "providers", "describe", PROVIDER,
                      "--location=global", "--workload-identity-pool=" + POOL)
    c.need(type(provider) is dict and provider.get("name") == provider_name() and provider.get("state") == "ACTIVE",
           "trust-read-provider")
    # 欠落・空・空白・文字列以外は desired_delegation の keep が delegation-current-empty で止める。
    return provider.get("attributeCondition")


def confirm_provider_absent():
    """初期構築: describe の不存在に加え、削除済みを含む一覧でも不存在を確かめる。権限エラーは不存在としない。"""
    c.need(gcloud("iam", "workload-identity-pools", "providers", "describe", PROVIDER, "--location=global",
                  "--workload-identity-pool=" + POOL, missing=True) is MISSING, "trust-initial-exists")
    providers = gcloud("iam", "workload-identity-pools", "providers", "list", "--location=global",
                       "--workload-identity-pool=" + POOL, "--show-deleted", missing=True)
    if providers is MISSING:
        # pool も未作成: 削除済みを含む pool の一覧で確かめる。
        pools = gcloud("iam", "workload-identity-pools", "list", "--location=global", "--show-deleted")
        c.need(pool_name() not in names(pools, "projects/" + c.PROJECT_NUMBER + "/locations/global/workloadIdentityPools/"),
               "trust-initial-exists")
        return
    c.need(provider_name() not in names(providers, pool_name() + "/providers/"), "trust-initial-exists")


def current_trust(account, kind):
    """読み取りに成功した role の trust（名前と ARN が対象の account の role に一致し、文が 1 つ以上ある）。"""
    name = role_name(kind)
    value = aws("iam", "get-role", "--role-name", name)
    role = value.get("Role") if type(value) is dict else None
    c.need(type(role) is dict and role.get("RoleName") == name and
           role.get("Arn") == "arn:aws:iam::" + account + ":role/" + name, "trust-read-role")
    document = role.get("AssumeRolePolicyDocument")
    c.need(type(document) is dict and type(document.get("Statement")) is list and document["Statement"],
           "delegation-current-empty")
    return document


def confirm_role_absent(account, kind):
    """初期構築: 対象の account であることを確かめ、get-role の不存在に加えて全件の一覧でも不存在を確かめる。"""
    identity = aws("sts", "get-caller-identity")
    c.need(type(identity) is dict and identity.get("Account") == account, "trust-read-account")
    name = role_name(kind)
    c.need(aws("iam", "get-role", "--role-name", name, missing=True) is MISSING, "trust-initial-exists")
    # AWS CLI は既定で全ページを取得する。続きの印が残る一覧は不完全として扱う。
    listed = aws("iam", "list-roles")
    c.need(type(listed) is dict and type(listed.get("Roles")) is list and
           not listed.get("IsTruncated") and "NextToken" not in listed and "Marker" not in listed and
           all(type(role) is dict and type(role.get("RoleName")) is str for role in listed["Roles"]), "trust-read-list")
    c.need(all(role["RoleName"] != name for role in listed["Roles"]), "trust-initial-exists")


def expected_condition():
    """呼び出し元が先に読んだ condition（標準入力の全体をそのまま。空・空白は受け付けない）。"""
    try:
        expected = sys.stdin.read()
    except (OSError, ValueError):
        c.need(False, "trust-expected-current")
    c.need(expected.strip() != "", "trust-expected-current")
    return expected


def candidate(arguments):
    """候補の値。読み取りと照合がすべて成功したときだけ返す（途中の失敗は ContractError）。"""
    if len(arguments) in {2, 3} and arguments[0] == "provider-condition":
        mode, candidates = arguments[1], c.provider_conditions()
        c.need(mode in MODES, "delegation-mode")
        expect = len(arguments) == 3
        c.need(not expect or (arguments[2] == EXPECT_CURRENT and mode == "keep"), "foundation-trust-command")
        if mode == "initial":
            confirm_provider_absent()
            return candidates["owner-only"]
        if mode != "keep":
            return c.desired_delegation(candidates, None, mode)
        expected = expected_condition() if expect else None
        current = current_condition()
        # 呼び出し元の判定に使った値と、この取得の値が 1 文字でも違えば、どちらから作った候補も出さない。
        c.need(not expect or current == expected, "trust-read-changed")
        return c.desired_delegation(candidates, current, mode)
    if len(arguments) == 4 and arguments[0] == "trust-policy" and arguments[2] in {"plan", "apply"}:
        account, kind, mode = arguments[1:]
        candidates = c.trust_policies(account, kind)
        c.need(mode in MODES, "delegation-mode")
        if mode == "initial":
            confirm_role_absent(account, kind)
            return candidates["owner-only"]
        return c.desired_delegation(candidates, current_trust(account, kind) if mode == "keep" else None, mode)
    c.need(False, "foundation-trust-command")


def main(arguments):
    try:
        value = candidate(arguments)
    except c.ContractError as error:
        print("foundation-trust: " + str(error), file=sys.stderr)
        return 1
    sys.stdout.write((value if isinstance(value, str) else json.dumps(value, indent=2)) + "\n")
    return 0


if __name__ == "__main__":
    sys.exit(main(sys.argv[1:]))
