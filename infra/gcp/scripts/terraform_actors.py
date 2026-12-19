"""Core Terraform の手動 Plan/Apply を初回起動してよい GitHub アカウント（環境ごとの許可リスト）。

目的: 認証前の検査（terraform_normal_ops.py・gcp-terraform-authenticated.yml）、DEV の GCP WIF condition
（bootstrap_normal_ops.py）、DEV の AWS State role trust の監査（enable_normal_integration.py）が、同じ許可リストから
判断する。値は変わらない数値 ID（OIDC の actor_id）と login（actor / triggering_actor）の組。
使われる場面: 単体では実行しない。上記のスクリプトとテストが読み込む。

- オーナーは今までどおり（DEV は任意の非 main branch・対象ソースの選択・自分の PR の PR Plan、本番は main）。
- オーナー以外（委任先）は DEV だけ。起動元は DELEGATED_REF の terraform.yml の初回 workflow_dispatch に限り、
  対象ソースは実行元のコミット自身（別の branch・SHA を選ばない）。PR Plan は許可しない。
- 本番はオーナーだけ。本番の trust（bootstrap_production_normal_ops.py）はこのファイルを読まない。
"""
from __future__ import annotations

OWNER_ID = '54093651'
OWNER_LOGIN = 'kani3camp'
# 委任先が起動できる唯一の ref。dev はルールセットで PR とオーナーの Approve（CODEOWNERS）を経たコードだけになる。
DELEGATED_REF = 'refs/heads/dev'
DISPATCH_ACTORS = {
    'dev': {OWNER_ID: OWNER_LOGIN, '370935761': 'chee-su'},
    'prod': {OWNER_ID: OWNER_LOGIN},
}


def delegated(target: str = 'dev') -> dict[str, str]:
    """オーナー以外の許可 actor（ID → login）。本番は常に空。"""
    actors = DISPATCH_ACTORS[target]
    return {actor_id: login for actor_id, login in actors.items() if actor_id != OWNER_ID}


def is_owner(actor_id: object, login: object) -> bool:
    return actor_id == OWNER_ID and login == OWNER_LOGIN


def is_delegate(target: object, actor_id: object, login: object) -> bool:
    return target in DISPATCH_ACTORS and type(actor_id) is str and delegated(target).get(actor_id) == login


def main(argv: list[str], env: dict) -> int:
    """`delegate`: exit 0 only when the run's actor is a DEV delegate dispatching from DELEGATED_REF.

    gcp-terraform-authenticated.yml calls this before any credential so the allowlist is not copied into shell.
    """
    if argv[1:] != ['delegate']:
        return 2
    admitted = (env.get('GITHUB_REF') == DELEGATED_REF
                and is_delegate('dev', env.get('GITHUB_ACTOR_ID'), env.get('GITHUB_ACTOR')))
    return 0 if admitted else 1


if __name__ == '__main__':
    import os
    import sys
    sys.exit(main(sys.argv, dict(os.environ)))
