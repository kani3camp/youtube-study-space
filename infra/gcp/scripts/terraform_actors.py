"""DEV 専用の Terraform 入口（`terraform-dev.yml`）を初回起動してよい GitHub アカウントの許可リスト。

目的: 認証前の検査（terraform_normal_ops.py・gcp-terraform-authenticated.yml・terraform-dev.yml）、DEV の GCP WIF
condition（bootstrap_normal_ops.py）、DEV の AWS State role trust の生成と監査（enable_normal_integration.py）が、同じ
許可リストと同じ固定の入口から判断する。値は変わらない数値 ID（OIDC の actor_id）と login（actor / triggering_actor）の組。
使われる場面: 上記のスクリプトとテストが読み込む。`dev-dispatch` は workflow から CLI として呼ぶ。

- `terraform.yml`（PR Plan・手動 Plan/Apply・本番）はオーナーだけ。このファイルの許可リストを使わない。
- `terraform-dev.yml` は DEV 固定・`workflow_dispatch` だけの入口。DEV_REF（`dev`）からの初回実行で、起動者 = actor が
  DEV_ACTORS（オーナーと委任先）にいる場合だけ通す。対象ソースは実行元のコミット自身（別の branch・SHA を選ばない）。
- クラウド trust は委任先を DEV_CALLER の `workflow_ref` / `sub` に完全一致する節・文だけで許す。オーナーの既存の節・文は
  変えない。本番の trust（bootstrap_production_normal_ops.py）はこのファイルを読まない。
"""
from __future__ import annotations

OWNER_ID = '54093651'
OWNER_LOGIN = 'kani3camp'
WORKFLOWS = 'kani3camp/youtube-study-space/.github/workflows/'
# 委任先が起動できる唯一の ref。dev はルールセットで PR とオーナーの Approve（CODEOWNERS）を経たコードだけになる。
DEV_REF = 'refs/heads/dev'
DEV_CALLER_NAME = 'terraform-dev.yml'
DEV_CALLER = WORKFLOWS + DEV_CALLER_NAME + '@' + DEV_REF
DEV_ACTORS = {OWNER_ID: OWNER_LOGIN, '370935761': 'chee-su'}


def delegated() -> dict[str, str]:
    """オーナー以外の DEV_ACTORS（ID → login）。"""
    return {actor_id: login for actor_id, login in DEV_ACTORS.items() if actor_id != OWNER_ID}


def is_owner(actor_id: object, login: object) -> bool:
    return type(actor_id) is str and type(login) is str and actor_id == OWNER_ID and login == OWNER_LOGIN


def is_dev_actor(actor_id: object, login: object) -> bool:
    # ID と login の両方が文字列で、登録済みの組と一致すること。未登録の ID と欠けた login を
    # dict.get の None 同士として一致させない。
    return type(actor_id) is str and type(login) is str and actor_id in DEV_ACTORS and DEV_ACTORS[actor_id] == login


def dev_dispatch(env: dict) -> bool:
    """`terraform-dev.yml` の、DEV_REF からの初回 workflow_dispatch で、起動者 = actor が DEV_ACTORS にいる。"""
    login = env.get('GITHUB_ACTOR')
    return (env.get('GITHUB_EVENT_NAME') == 'workflow_dispatch'
            and env.get('GITHUB_REF') == DEV_REF
            and env.get('GITHUB_WORKFLOW_REF') == DEV_CALLER
            and env.get('GITHUB_RUN_ATTEMPT') == '1'
            and is_dev_actor(env.get('GITHUB_ACTOR_ID'), login)
            and env.get('GITHUB_TRIGGERING_ACTOR') == login)


def main(argv: list[str], env: dict) -> int:
    """`dev-dispatch`: exit 0 only for an allowlisted actor's initial dispatch of DEV_CALLER.

    terraform-dev.yml and gcp-terraform-authenticated.yml call this before any credential so the
    allowlist is not copied into shell.
    """
    if argv[1:] != ['dev-dispatch']:
        return 2
    return 0 if dev_dispatch(env) else 1


if __name__ == '__main__':
    import os
    import sys
    sys.exit(main(sys.argv, dict(os.environ)))
