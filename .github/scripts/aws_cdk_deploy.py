#!/usr/bin/env python3
"""GitHub Actions から AwsCdkStack を diff/deploy するときの認証前検査と実行。

正本は aws-cdk/deploy/github-deploy-targets.json。AWS の信頼ポリシー（aws-cdk/lib/github-oidc-deploy-stack.ts）
も同じファイルから作るため、ここで許可する Environment・ref・workflow は信頼ポリシーの sub と一致する。

- context: 資格情報を得る前に、対象・モード・起動元（owner の初回 workflow_dispatch・ref・workflow・SHA）と、
  セキュリティ変更の承認が確認済みの SHA に結び付いていることを検査する。`--require-vars` では Environment の変数
  （アカウント ID・ロール ARN・リージョン）が正本で固定した DEV のアカウント・リージョン・ロールと一致することも検査する。
- identity: OIDC で得た資格情報が、正本のアカウントの対象ロールであり、使うリージョンが正本と一致することを確かめる。
- run: `cdk diff` / `cdk deploy` を AwsCdkStack だけに限定し、正本のリージョンで実行する。

公開ログには固定のコードと件数だけを出す。CDK の出力（差分本文・失敗理由・スタック出力・エラー本文）は、
論理 ID・型・状態のような一部の文字列も含めて公開しない。複数行の値の続きはリソース行と区別できないため、
文字列を許可リストで通す方式は採らない。件数が出力の解釈に依存して確定できないときは UNKNOWN を出す。
詳細は AWS 側（CloudFormation の変更セットとイベント）で確認する。
"""
from __future__ import annotations

import json
import os
from pathlib import Path
import re
import subprocess
import sys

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


def cdk_command(config: dict, target: dict, mode: str, approve: bool) -> list[str]:
    stack = config['stackName']
    command = ['pnpm', 'exec', 'cdk', mode, stack,
               # 依存スタックや GitHub OIDC 信頼スタックを巻き込まない。
               '--exclusively', '--region', target['region'],
               # diff も deploy も変更セットで計算する。diff は変更セットを作れなければテンプレート比較に切り替えず失敗する。
               '--method', 'change-set']
    for key, value in target['parameters'].items():
        command += ['--parameters', f'{stack}:{key}={value}']
    if mode == 'deploy':
        # 既定では IAM・セキュリティグループの拡大を含む変更を止める（CI に TTY はないため確認できず失敗する）。
        # 変更セット（AWS 側）で内容を確認し、確認したコミットを明示して承認した実行だけ never にする。
        command += ['--require-approval', 'never' if approve else 'broadening']
    return command


ANSI = re.compile(r'\x1b\[[0-9;]*[A-Za-z]')
# cdk diff のリソース行（`[~] AWS::Lambda::Function <path> <LogicalId> [影響]`）。件数を数えるためだけに使い、
# 型・論理 ID などの文字列は公開しない。
DIFF_RESOURCE = re.compile(
    r'^\[(?P<op>[+~←-])\] (?:AWS|Custom)::[A-Za-z0-9]+(?:::[A-Za-z0-9]+)* (?:\S+ )?'
    r'(?P<id>(?!(?:replace|destroy|orphan|import)(?: |$))[A-Za-z][A-Za-z0-9]{0,254})'
    r'(?: (?P<impact>may be replaced|replace|destroy|orphan|import))?'
    r'(?: \(OR move (?:from|to) \S+ via refactoring\))? *$')
DIFF_KINDS = {'+': 'add', '~': 'modify', '-': 'remove', '←': 'import'}
STACKS_WITH_DIFFERENCES = re.compile(r'^(?:✨ +)?Number of stacks with differences: (\d+)$')
SECURITY_HEADINGS = ('IAM Statement Changes', 'IAM Policy Changes', 'Security Group Changes')
# 失敗の分類。出力の本文は公開せず、該当した固定コードだけを出す。
FAILURE_CODES = (
    ('terminal (TTY) is not attached', 'security-approval-required'),
    ('AccessDenied', 'access-denied'),
    ('is not authorized to perform', 'access-denied'),
    ('ValidationError', 'cloudformation-validation-error'),
    ('Failed to build asset', 'asset-build-failed'),
    ('Failed to publish asset', 'asset-publish-failed'),
    ('ROLLBACK', 'stack-rolled-back'),
)


def summarize(lines, stack: str, mode: str, returncode: int) -> list[str]:
    """CDK の出力から、公開してよい固定コードと件数だけを作る。出力の文字列は一切返さない。"""
    counts = {'add': 0, 'modify': 0, 'remove': 0, 'import': 0, 'replace': 0}
    logical_ids = []
    stacks_with_differences = []
    in_resources = False
    security_changes = no_changes = False
    failures = []
    total = 0
    for raw in lines:
        total += 1
        line = ANSI.sub('', raw).rstrip('\r\n')
        text = line.strip()
        for needle, code in FAILURE_CODES:
            if needle in line and code not in failures:
                failures.append(code)
        if text in SECURITY_HEADINGS:
            security_changes = True
        if text == stack + ' (no changes)' or text.endswith(' ' + stack + ' (no changes)'):
            no_changes = True
        match = STACKS_WITH_DIFFERENCES.match(text)
        if match:
            stacks_with_differences.append(int(match[1]))
        # リソース行は `cdk diff` の Resources 節の中だけで数える。節は空行で終わる。
        if mode == 'diff':
            if line == 'Resources':
                in_resources = True
                continue
            if in_resources and not text:
                in_resources = False
            if in_resources and not line.startswith((' ', '│', '└', '├')):
                match = DIFF_RESOURCE.match(line)
                if match:
                    counts[DIFF_KINDS[match['op']]] += 1
                    logical_ids.append(match['id'])
                    if match['impact'] in ('replace', 'may be replaced'):
                        counts['replace'] += 1

    report = []
    if mode == 'diff' and returncode == 0:
        changed = sum(counts[kind] for kind in ('add', 'modify', 'remove', 'import'))
        # CDK 自身の集計と一致し、論理 ID が重複しないときだけ件数を確定する。
        consistent = (len(stacks_with_differences) == 1
                      and stacks_with_differences[0] in (0, 1)
                      and (stacks_with_differences[0] == 1) == (changed > 0)
                      and len(logical_ids) == len(set(logical_ids)))
        if consistent:
            report.append('CHANGES ' + ' '.join(f'{kind}={counts[kind]}' for kind in counts))
        else:
            report.append('CHANGES UNKNOWN')
        if consistent and changed == 0:
            report.append('NO_CHANGES')
    if mode == 'deploy' and returncode == 0 and no_changes:
        report.append('NO_CHANGES')
    if security_changes:
        report.append('SECURITY_CHANGES')
    if returncode == 0:
        report.append('RESULT ok')
    else:
        report += [f'FAILURE {code}' for code in failures or ['unclassified']]
        report.append('RESULT failed')
    report.append(f'OUTPUT_LINES {total}')
    return report


def run(config: dict, target: dict, mode: str, approve: bool) -> int:
    command = cdk_command(config, target, mode, approve)
    env = dict(os.environ, CDK_DISABLE_CLI_TELEMETRY='true', CDK_DISABLE_VERSION_CHECK='true',
               FORCE_COLOR='0', NO_COLOR='1',
               # 認証後に設定された値に関わらず、正本のリージョンを使う。
               AWS_REGION=target['region'], AWS_DEFAULT_REGION=target['region'])
    # CDK の出力は runner のメモリだけで扱い、公開ログには固定コードと件数だけを書く。
    with subprocess.Popen(command, cwd=CDK_DIR, env=env, stdout=subprocess.PIPE,
                          stderr=subprocess.STDOUT, text=True, errors='replace') as process:
        output = process.stdout.readlines()
    for line in summarize(output, config['stackName'], mode, process.returncode):
        print(line, flush=True)
    return process.returncode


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
            _, mode, approve = selection(env, config)
            return run(config, target, mode, approve)
        raise Stop('usage')
    except Stop as stop:
        print(f'::error::AWS CDK deploy stopped: {stop}', file=sys.stderr)
        return 1


if __name__ == '__main__':
    sys.exit(main(sys.argv))
