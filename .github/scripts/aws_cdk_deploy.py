#!/usr/bin/env python3
"""GitHub Actions から AwsCdkStack を diff/deploy するときの認証前検査と実行。

正本は aws-cdk/deploy/github-deploy-targets.json。AWS の信頼ポリシー（aws-cdk/lib/github-oidc-deploy-stack.ts）
も同じファイルから作るため、ここで許可する Environment・ref・workflow は信頼ポリシーの sub と一致する。

- context: 資格情報を得る前に、対象・モード・起動元（owner の初回 workflow_dispatch・ref・workflow・SHA）を検査する。
  `--require-vars` では Environment の変数（アカウント ID・ロール ARN・リージョン）の形と対象ロール名も検査する。
- identity: OIDC で得た資格情報が、期待するアカウントの対象ロールであることを確かめる。
- run: `cdk diff` / `cdk deploy` を AwsCdkStack だけに限定して実行する。差分・進捗はそのまま公開ログへ出し、
  デプロイ後のスタック出力の値だけを省く。

検査の結果として公開ログに出すのは固定の理由コードだけで、入力値や API 応答は出さない。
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
    """Environment の変数は秘密ではないが、取り違え（別アカウント・別ロール）を認証前に拒否する。"""
    account = env.get('AWS_CDK_ACCOUNT_ID', '')
    need(re.fullmatch(r'[0-9]{12}', account) is not None, 'account-var')
    need(env.get('AWS_CDK_DEPLOY_ROLE_ARN') == f"arn:aws:iam::{account}:role/{target['roleName']}", 'role-var')
    need(re.fullmatch(r'[a-z]{2}(-[a-z]+)+-[0-9]', env.get('AWS_CDK_REGION', '')) is not None, 'region-var')


def check_identity(identity: dict, env: dict, target: dict) -> None:
    account = env.get('AWS_CDK_ACCOUNT_ID', '')
    need(identity.get('Account') == account, 'identity-account')
    arn = identity.get('Arn', '')
    prefix = f"arn:aws:sts::{account}:assumed-role/{target['roleName']}/"
    need(arn.startswith(prefix) and '/' not in arn[len(prefix):] and len(arn) > len(prefix), 'identity-role')


def cdk_command(config: dict, target: dict, mode: str, approve: bool) -> list[str]:
    stack = config['stackName']
    command = ['pnpm', 'exec', 'cdk', mode, stack,
               # 依存スタックや GitHub OIDC 信頼スタックを巻き込まない。
               '--exclusively']
    for key, value in target['parameters'].items():
        command += ['--parameters', f'{stack}:{key}={value}']
    if mode == 'deploy':
        # 既定では IAM・セキュリティグループの拡大を含む変更を止める（CI に TTY はないため確認できず失敗する）。
        # 差分をログで確認したうえで、明示的に承認した実行だけ never にする。
        command += ['--require-approval', 'never' if approve else 'broadening',
                    '--progress', 'events']
    return command


def filter_outputs(lines, stack: str, write) -> None:
    """デプロイ後の `Outputs:` ブロック（エンドポイント URL・ARN など）の値だけを公開ログから省く。

    出力は秘密ではないが、公開ログに残す必要もない。差分・進捗・エラーはそのまま出す。
    CI モードの CDK は進捗も stdout に書くため、ストリームの分離ではなく行単位で省く。
    """
    omitting = False
    omitted = 0
    for line in lines:
        if omitting and line.startswith(stack + '.'):
            omitted += 1
            continue
        if omitting:
            write(f'(stack outputs omitted from the public log: {omitted})\n')
            omitting = False
        if line.rstrip('\r\n') == 'Outputs:':
            omitting, omitted = True, 0
            continue
        write(line)
    if omitting:
        write(f'(stack outputs omitted from the public log: {omitted})\n')


def run(config: dict, target: dict, mode: str, approve: bool) -> int:
    command = cdk_command(config, target, mode, approve)
    env = dict(os.environ, CDK_DISABLE_CLI_TELEMETRY='true', CDK_DISABLE_VERSION_CHECK='true',
               FORCE_COLOR='0', NO_COLOR='1')
    with subprocess.Popen(command, cwd=CDK_DIR, env=env, stdout=subprocess.PIPE,
                          stderr=subprocess.STDOUT, text=True, bufsize=1) as process:
        def write(text):
            sys.stdout.write(text)
            sys.stdout.flush()
        filter_outputs(process.stdout, config['stackName'], write)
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
            code = run(config, target, mode, approve)
            print(f'AWS_CDK_{mode.upper()}: ' + ('PASS' if code == 0 else 'FAIL'))
            return code
        raise Stop('usage')
    except Stop as stop:
        print(f'::error::AWS CDK deploy stopped: {stop}', file=sys.stderr)
        return 1


if __name__ == '__main__':
    sys.exit(main(sys.argv))
