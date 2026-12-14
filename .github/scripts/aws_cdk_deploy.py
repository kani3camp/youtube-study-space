#!/usr/bin/env python3
"""GitHub Actions から AwsCdkStack を diff/deploy するときの認証前検査と実行。

正本は aws-cdk/deploy/github-deploy-targets.json。AWS の信頼ポリシー（aws-cdk/lib/github-oidc-deploy-stack.ts）
も同じファイルから作るため、ここで許可する Environment・ref・workflow は信頼ポリシーの sub と一致する。

- context: 資格情報を得る前に、対象・モード・起動元（owner の初回 workflow_dispatch・ref・workflow・SHA）と、
  セキュリティ変更の承認が確認済みの SHA に結び付いていることを検査する。`--require-vars` では Environment の変数
  （アカウント ID・ロール ARN・リージョン）が正本で固定した DEV のアカウント・リージョン・ロールと一致することも検査する。
- identity: OIDC で得た資格情報が、正本のアカウントの対象ロールであり、使うリージョンが正本と一致することを確かめる。
- run: toolkit-lib のランナー（aws-cdk/bin/github-deploy.ts）で AwsCdkStack だけを diff / deploy する。

公開ログには固定のコードだけを出す（PUBLISHED_LINES）。CDK の出力（差分本文・失敗理由・スタック出力・エラー本文・
docker build の出力）は stdout / stderr ごと捨て、ファイルにも残さない。ランナーは変更の有無・権限の拡大・失敗の種類を
toolkit-lib の構造化された値と例外の型から決め、固定コードだけを一時ディレクトリの結果ファイルに書く。ここではその行を
許可リストで確かめてから出力する。件数と詳細は AWS 側（CloudFormation の変更セットとイベント）で確認する。
"""
from __future__ import annotations

import json
import os
from pathlib import Path
import re
import subprocess
import sys
import tempfile

ROOT = Path(__file__).resolve().parents[2]
CDK_DIR = ROOT / 'aws-cdk'
CONFIG = CDK_DIR / 'deploy/github-deploy-targets.json'
MODES = ('diff', 'deploy')


class Stop(Exception):
    """検査に失敗した理由（固定文字列）。"""


def need(condition: bool, reason: str) -> None:
    if not condition:
        raise Stop(reason)


def load_config(path: Path = CONFIG) -> dict:
    return json.loads(path.read_text(encoding='utf-8'))


def selection(env: dict, config: dict) -> tuple[dict, str, bool]:
    name = env.get('AWS_CDK_TARGET', '')
    need(name in config['targets'], 'unsupported-target')
    mode = env.get('AWS_CDK_MODE', '')
    need(mode in MODES, 'unsupported-mode')
    approve = env.get('AWS_CDK_APPROVE_SECURITY_CHANGES', '')
    need(approve in ('true', 'false'), 'invalid-approval-flag')
    need(mode == 'deploy' or approve == 'false', 'approval-flag-requires-deploy')
    # セキュリティ変更の承認は、diff で確認したコミットにだけ有効にする（別のコミットへ流用させない）。
    approved_sha = env.get('AWS_CDK_APPROVED_SHA', '')
    if approve == 'true':
        need(re.fullmatch(r'[0-9a-f]{40}', approved_sha) is not None
             and approved_sha == env.get('GITHUB_SHA'), 'approved-sha-mismatch')
    else:
        need(approved_sha == '', 'approved-sha-without-approval')
    return config['targets'][name], mode, approve == 'true'


def check_context(env: dict, config: dict) -> dict:
    """owner が対象ブランチから手動で初回起動した、レビュー済み workflow の実行だけを通す。"""
    target, _, _ = selection(env, config)
    ref = target['ref']
    workflows = config['repository'] + '/.github/workflows/'
    need(env.get('GITHUB_EVENT_NAME') == config['eventName'], 'event')
    need(env.get('GITHUB_REPOSITORY') == config['repository'], 'repository')
    need(env.get('GITHUB_REPOSITORY_ID') == config['repositoryId'], 'repository-id')
    need(env.get('GITHUB_REPOSITORY_OWNER_ID') == config['repositoryOwnerId'], 'owner-id')
    need(env.get('GITHUB_ACTOR_ID') == config['ownerActorId'], 'actor')
    need(env.get('GITHUB_TRIGGERING_ACTOR') == config['ownerLogin'], 'triggering-actor')
    need(env.get('GITHUB_RUN_ATTEMPT') == '1', 'run-attempt')
    need(env.get('GITHUB_REF') == ref, 'ref')
    # reusable workflow の中でも GITHUB_WORKFLOW_REF は呼び出し元（最上位）の workflow を指す。
    need(env.get('GITHUB_WORKFLOW_REF') == workflows + config['callerWorkflow'] + '@' + ref, 'workflow')
    sha = env.get('GITHUB_SHA', '')
    need(re.fullmatch(r'[0-9a-f]{40}', sha) is not None and env.get('AWS_CDK_EXPECTED_SHA') == sha, 'sha')
    return target


def check_vars(env: dict, target: dict) -> None:
    """Environment の変数は秘密ではないが、正本で固定した DEV のアカウント・リージョン・ロール以外を認証前に拒否する。

    別アカウント（PROD など）に同名のロールを作り、その値を DEV の Environment に設定しても先へ進ませない。
    """
    account = target['account']
    need(env.get('AWS_CDK_ACCOUNT_ID') == account, 'account-var')
    need(env.get('AWS_CDK_REGION') == target['region'], 'region-var')
    need(env.get('AWS_CDK_DEPLOY_ROLE_ARN') == f"arn:aws:iam::{account}:role/{target['roleName']}", 'role-var')


def check_identity(identity: dict, env: dict, target: dict) -> None:
    # configure-aws-credentials が設定したリージョンも正本と一致させる（CDK と AWS CLI が使う既定値）。
    need(env.get('AWS_REGION') == target['region'] and env.get('AWS_DEFAULT_REGION') == target['region'],
         'identity-region')
    account = target['account']
    need(identity.get('Account') == account, 'identity-account')
    arn = identity.get('Arn', '')
    prefix = f"arn:aws:sts::{account}:assumed-role/{target['roleName']}/"
    need(arn.startswith(prefix) and '/' not in arn[len(prefix):] and len(arn) > len(prefix), 'identity-role')


# 公開してよい行の完全な集合。aws-cdk/lib/github-deploy-runner.ts の PUBLISHED_LINES と同じ。
FAILURE_CODES = (
    'security-approval-required', 'unexpected-prompt', 'prompt-declined', 'synth-failed',
    'authentication-failed', 'bootstrap-required', 'change-set-creation-failed', 'asset-build-failed',
    'asset-publish-failed', 'stack-deployment-failed', 'access-denied', 'cloudformation-validation-error',
    'throttled', 'unclassified',
)
PUBLISHED_LINES = frozenset(
    ['NO_CHANGES', 'CHANGES_PRESENT', 'CHANGES UNKNOWN', 'SECURITY_CHANGES', 'RESULT ok', 'RESULT failed']
    + [f'FAILURE {code}' for code in FAILURE_CODES])
FAILED = ['FAILURE unclassified', 'RESULT failed']
RESULT_LIMIT = 4096


def runner_command(target_name: str, mode: str, result_file: Path, outdir: Path) -> list[str]:
    # CDK は CLI ではなく toolkit-lib で動かす（aws-cdk/bin/github-deploy.ts）。差分の有無・権限の拡大・失敗を
    # 構造化された値と例外で判定し、CDK の出力の文字列は解析しない。
    return ['pnpm', 'exec', 'ts-node', '--prefer-ts-exts', 'bin/github-deploy.ts',
            target_name, mode, str(result_file), str(outdir)]


def read_result(result_file: Path, returncode: int) -> list[str]:
    """ランナーが書いた結果を、許可した固定コードの並びとして確かめる。それ以外は中身を出さずに失敗にする。"""
    try:
        with open(result_file, 'rb') as result:
            data = result.read(RESULT_LIMIT + 1)
    except OSError:
        return FAILED
    try:
        text = data.decode('ascii')
    except UnicodeDecodeError:
        return FAILED
    if len(data) > RESULT_LIMIT or not text.endswith('\n'):
        return FAILED
    lines = text[:-1].split('\n')
    if (not set(lines) <= PUBLISHED_LINES or len(lines) != len(set(lines))
            or lines[-1] != ('RESULT ok' if returncode == 0 else 'RESULT failed')
            or any(line.startswith('RESULT') for line in lines[:-1])):
        return FAILED
    return lines


def run(target_name: str, target: dict, mode: str, command=runner_command) -> int:
    env = dict(os.environ,
               # 認証後に設定された値に関わらず、正本のリージョンを使う（ランナーも既定リージョンに指定する）。
               AWS_REGION=target['region'], AWS_DEFAULT_REGION=target['region'])
    # 結果ファイルと cdk.out（合成したテンプレートとアセット）は一時ディレクトリに置き、終了時に必ず消す。
    with tempfile.TemporaryDirectory(prefix='aws-cdk-run-') as work:
        result_file = Path(work) / 'result'
        outdir = Path(work) / 'cdk.out'
        # CDK の出力は toolkit-lib の IoHost を通らないもの（docker build など）も含めてすべて捨てる。
        # 公開ログに書くのは、結果ファイルの固定コードを許可リストで確かめたものだけ。
        process = subprocess.run(command(target_name, mode, result_file, outdir), cwd=CDK_DIR, env=env,
                                 stdin=subprocess.DEVNULL, stdout=subprocess.DEVNULL,
                                 stderr=subprocess.DEVNULL, check=False)
        lines = read_result(result_file, process.returncode)
    for line in lines:
        print(line, flush=True)
    return 0 if lines[-1] == 'RESULT ok' else 1


def write_output(name: str, value: str) -> None:
    path = os.environ.get('GITHUB_OUTPUT')
    if path:
        with open(path, 'a', encoding='utf-8') as output:
            output.write(f'{name}={value}\n')


def main(argv: list[str]) -> int:
    config = load_config()
    env = dict(os.environ)
    command = argv[1] if len(argv) > 1 else ''
    try:
        if command == 'context' and len(argv) in (2, 3):
            need(len(argv) == 2 or argv[2] == '--require-vars', 'usage')
            target = check_context(env, config)
            if len(argv) == 3:
                check_vars(env, target)
            write_output('github_environment', target['githubEnvironment'])
            print('AWS_CDK_CONTEXT: PASS')
            return 0
        if command == 'identity' and len(argv) == 2:
            target = check_context(env, config)
            check_vars(env, target)
            result = subprocess.run(['aws', 'sts', 'get-caller-identity', '--output', 'json'],
                                    capture_output=True, text=True, timeout=60, check=False)
            need(result.returncode == 0, 'identity-call')
            try:
                identity = json.loads(result.stdout)
            except ValueError:
                raise Stop('identity-response') from None
            check_identity(identity, env, target)
            print('AWS_CDK_IDENTITY: PASS')
            return 0
        if command == 'run' and len(argv) == 2:
            target = check_context(env, config)
            check_vars(env, target)
            _, mode, _ = selection(env, config)
            return run(env['AWS_CDK_TARGET'], target, mode)
        raise Stop('usage')
    except Stop as stop:
        print(f'::error::AWS CDK deploy stopped: {stop}', file=sys.stderr)
        return 1


if __name__ == '__main__':
    sys.exit(main(sys.argv))
