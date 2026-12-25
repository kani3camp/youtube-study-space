#!/usr/bin/env python3
"""GitHub Actions から AwsCdkStack を diff/deploy するときの認証前検査と実行。

正本は aws-cdk/deploy/github-deploy-targets.json。AWS の信頼ポリシー（aws-cdk/lib/github-oidc-deploy-stack.ts）
も同じファイルから作るため、ここで許可する Environment・ref・workflow は信頼ポリシーの sub と一致する。

- context: 資格情報を得る前に、対象・モード・起動元（入口の workflow と許可された actor の初回 workflow_dispatch・ref・SHA）と、
  セキュリティ変更の承認が確認済みの SHA に結び付いていることを検査する。`--require-vars` では Environment の変数
  （アカウント ID・ロール ARN・リージョン）が正本で固定した対象環境のアカウント・リージョン・ロールと一致することも検査する。
- identity: OIDC で得た資格情報が、正本のアカウントの対象ロールであり、使うリージョンが正本と一致することを確かめる。
- run: toolkit-lib のランナー（aws-cdk/bin/github-deploy.ts）で AwsCdkStack だけを diff / deploy する。

公開ログには固定のコードだけを出す（PUBLISHED_LINES）。CDK の出力（差分本文・失敗理由・スタック出力・エラー本文・
docker build の出力）は stdout / stderr ごと捨て、ファイルにも残さない。ランナーは変更の有無・権限の拡大・失敗の種類を
toolkit-lib の構造化された値と例外の型から決め、固定コードだけを一時ディレクトリの結果ファイルに書く。ここではその行を
許可リストで確かめてから出力する。Job Summary には、同じ行と固定の説明（SUMMARY_DESCRIPTIONS）だけを書く。
件数と詳細は AWS 側（CloudFormation の変更セットとイベント）で確認する。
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
    need(name != 'production' or approve == 'false', 'production-security-approval-unsupported')
    # 本番 deploy とセキュリティ変更の承認は、diff で確認したコミットにだけ有効にする（別のコミットへ流用させない）。
    approved_sha = env.get('AWS_CDK_APPROVED_SHA', '')
    if approve == 'true' or (name == 'production' and mode == 'deploy'):
        need(re.fullmatch(r'[0-9a-f]{40}', approved_sha) is not None
             and approved_sha == env.get('GITHUB_SHA'), 'approved-sha-mismatch')
    else:
        need(approved_sha == '', 'approved-sha-without-approval')
    return config['targets'][name], mode, approve == 'true'


ACTOR_ID = re.compile(r'[1-9][0-9]{0,19}')
ACTOR_LOGIN = re.compile(r'[A-Za-z0-9][A-Za-z0-9-]{0,38}')
WORKFLOW_FILE = re.compile(r'[a-z0-9][a-z0-9-]*\.yml')


def development_caller(config: dict) -> tuple[str, dict]:
    """DEV 専用の入口の workflow と、そこから初回起動してよい actor（数値 ID → login）。

    信頼ポリシー（aws-cdk/lib/github-deploy-targets.ts の developmentCaller）と同じ規則で、値の型とキーの集合まで
    確かめる。actor は id と login だけを持つ dict で、どちらも文字列。id・login はそれぞれ重複せず、先頭はオーナー。
    正本の JSON がこの規則から外れていたら、認証前に止める。
    """
    caller = config.get('developmentCaller')
    need(isinstance(caller, dict) and set(caller) == {'workflow', 'allowedActors'}, 'development-caller')
    workflow = caller['workflow']
    need(isinstance(workflow, str) and WORKFLOW_FILE.fullmatch(workflow) is not None
         and workflow not in (config['callerWorkflow'], config['reusableWorkflow']), 'development-caller')
    actors = caller['allowedActors']
    need(isinstance(actors, list) and len(actors) > 0, 'allowed-actors')
    result = {}
    for actor in actors:
        need(isinstance(actor, dict) and set(actor) == {'id', 'login'}, 'allowed-actors')
        actor_id, login = actor['id'], actor['login']
        need(isinstance(actor_id, str) and ACTOR_ID.fullmatch(actor_id) is not None
             and isinstance(login, str) and ACTOR_LOGIN.fullmatch(login) is not None, 'allowed-actors')
        need(actor_id not in result and login not in result.values(), 'allowed-actors')
        result[actor_id] = login
    need(actors[0]['id'] == config['ownerActorId'] and actors[0]['login'] == config['ownerLogin'], 'allowed-actors')
    return workflow, result


def check_context(env: dict, config: dict) -> dict:
    """レビュー済みの入口 workflow を、その入口で許された actor が対象ブランチから手動で初回起動した実行だけを通す。

    - オーナー専用の入口（callerWorkflow）: DEV と本番。actor はオーナーだけ。
    - DEV 専用の入口（developmentCaller）: DEV だけ。actor はその許可リスト。権限を広げる変更の承認は受け付けない
      （承認はオーナー専用の入口でだけ使える）。
    """
    target, _, approve = selection(env, config)
    ref = target['ref']
    workflows = config['repository'] + '/.github/workflows/'
    need(env.get('GITHUB_EVENT_NAME') == config['eventName'], 'event')
    need(env.get('GITHUB_REPOSITORY') == config['repository'], 'repository')
    need(env.get('GITHUB_REPOSITORY_ID') == config['repositoryId'], 'repository-id')
    need(env.get('GITHUB_REPOSITORY_OWNER_ID') == config['repositoryOwnerId'], 'owner-id')
    need(env.get('GITHUB_REF') == ref, 'ref')
    # reusable workflow の中でも GITHUB_WORKFLOW_REF は呼び出し元（最上位）の workflow を指す。
    workflow_ref = env.get('GITHUB_WORKFLOW_REF')
    dev_workflow, dev_actors = development_caller(config)
    if workflow_ref == workflows + config['callerWorkflow'] + '@' + ref:
        actors = {config['ownerActorId']: config['ownerLogin']}
    else:
        need(target is config['targets'].get('development')
             and workflow_ref == workflows + dev_workflow + '@' + ref, 'workflow')
        actors = dev_actors
        need(not approve, 'security-approval-requires-owner')
    actor_id = env.get('GITHUB_ACTOR_ID')
    need(actor_id in actors, 'actor')
    # 初回実行（attempt 1）なので、起動者は actor_id と同じアカウントでなければならない。
    need(env.get('GITHUB_TRIGGERING_ACTOR') == actors[actor_id], 'triggering-actor')
    need(env.get('GITHUB_RUN_ATTEMPT') == '1', 'run-attempt')
    # deploy の変更セット名（gha-<run id>-<attempt>）に使う。ランナーも同じ形を確かめる。
    need(re.fullmatch(r'[1-9][0-9]{0,19}', env.get('GITHUB_RUN_ID', '')) is not None, 'run-id')
    sha = env.get('GITHUB_SHA', '')
    need(re.fullmatch(r'[0-9a-f]{40}', sha) is not None and env.get('AWS_CDK_EXPECTED_SHA') == sha, 'sha')
    return target


def mode_environment(target: dict, mode: str) -> str:
    """本番では diff / deploy で別の GitHub Environment（と OIDC sub・ロール）を使う。"""
    if mode == 'diff' and 'diffGithubEnvironment' in target:
        return target['diffGithubEnvironment']
    return target['githubEnvironment']


def mode_role_name(target: dict, mode: str) -> str:
    if mode == 'diff' and 'diffRoleName' in target:
        return target['diffRoleName']
    return target['roleName']


def mode_stack_role_name(target: dict, mode: str) -> str | None:
    if mode == 'diff' and 'diffStackRoleName' in target:
        return target['diffStackRoleName']
    return target.get('stackRoleName')


def check_vars(env: dict, target: dict, mode: str | None = None) -> None:
    """Environment の変数は秘密ではないが、正本で固定した対象環境のアカウント・リージョン・ロール以外を認証前に拒否する。

    別アカウント（PROD など）に同名のロールを作り、その値を DEV の Environment に設定しても先へ進ませない。
    """
    resolved_mode = env.get('AWS_CDK_MODE', 'deploy') if mode is None else mode
    account = target['account']
    role_name = mode_role_name(target, resolved_mode)
    need(env.get('AWS_CDK_ACCOUNT_ID') == account, 'account-var')
    need(env.get('AWS_CDK_REGION') == target['region'], 'region-var')
    need(env.get('AWS_CDK_DEPLOY_ROLE_ARN') == f'arn:aws:iam::{account}:role/{role_name}', 'role-var')


def check_identity(identity: dict, env: dict, target: dict, mode: str | None = None) -> None:
    # configure-aws-credentials が設定したリージョンも正本と一致させる（CDK と AWS CLI が使う既定値）。
    resolved_mode = env.get('AWS_CDK_MODE', 'deploy') if mode is None else mode
    need(env.get('AWS_REGION') == target['region'] and env.get('AWS_DEFAULT_REGION') == target['region'],
         'identity-region')
    account = target['account']
    need(identity.get('Account') == account, 'identity-account')
    arn = identity.get('Arn', '')
    role_name = mode_role_name(target, resolved_mode)
    prefix = f'arn:aws:sts::{account}:assumed-role/{role_name}/'
    need(arn.startswith(prefix) and '/' not in arn[len(prefix):] and len(arn) > len(prefix), 'identity-role')


def check_stack_execution_role(stacks_response: dict, config: dict, target: dict) -> None:
    """本番 AwsCdkStack の既存 RoleARN が専用の制限実行ロールに切り替わっていることを確かめる。

    既定の CDK bootstrap 実行ロール（AdministratorAccess）のままでは、変更セットの作成・実行へ進ませない。
    """
    execution_role_name = target.get('executionRoleName')
    if not execution_role_name:
        return
    stacks = stacks_response.get('Stacks')
    need(isinstance(stacks, list) and len(stacks) == 1 and isinstance(stacks[0], dict), 'stack-execution-role')
    stack = stacks[0]
    account = target['account']
    region = target['region']
    stack_id = stack.get('StackId', '')
    stack_prefix = f"arn:aws:cloudformation:{region}:{account}:stack/{config['stackName']}/"
    need(isinstance(stack_id, str) and stack_id.startswith(stack_prefix)
         and re.fullmatch(r'[a-z0-9-]+', stack_id[len(stack_prefix):]) is not None, 'stack-execution-role')
    expected_role = f"arn:aws:iam::{account}:role/{execution_role_name}"
    need(stack.get('RoleARN') == expected_role, 'stack-execution-role')


def _run_aws_json(command: list[str], *, stop_code: str, env: dict | None = None) -> subprocess.CompletedProcess[str]:
    """AWS CLI 呼び出しのタイムアウト・起動失敗を固定コードへ変換し、公開ログへトレースバックを出さない。"""
    try:
        return subprocess.run(command, env=env, capture_output=True, text=True, timeout=60, check=False)
    except (subprocess.TimeoutExpired, OSError):
        raise Stop(stop_code) from None


def verify_production_stack_role(env: dict, config: dict, target: dict, mode: str) -> None:
    """本番ではモード別の専用 stack ロールを引き受けて AwsCdkStack の現行 RoleARN を確認する。"""
    stack_role_name = mode_stack_role_name(target, mode)
    execution_role_name = target.get('executionRoleName')
    if not stack_role_name and not execution_role_name:
        return
    need(bool(stack_role_name and execution_role_name), 'stack-execution-role')
    account = target['account']
    region = target['region']
    stack_role_arn = f"arn:aws:iam::{account}:role/{stack_role_name}"
    run_id = env.get('GITHUB_RUN_ID', '0')
    assume = _run_aws_json(
        ['aws', 'sts', 'assume-role', '--role-arn', stack_role_arn,
         '--role-session-name', f'aws-cdk-check-{run_id}', '--duration-seconds', '900',
         '--region', region, '--output', 'json'],
        stop_code='stack-role-assume')
    need(assume.returncode == 0, 'stack-role-assume')
    try:
        creds = json.loads(assume.stdout).get('Credentials', {})
    except ValueError:
        raise Stop('stack-role-assume') from None
    access_key = creds.get('AccessKeyId')
    secret_key = creds.get('SecretAccessKey')
    session_token = creds.get('SessionToken')
    need(all(isinstance(v, str) and v for v in (access_key, secret_key, session_token)), 'stack-role-assume')
    stack_env = {
        'PATH': env.get('PATH', os.defpath),
        'AWS_ACCESS_KEY_ID': access_key,
        'AWS_SECRET_ACCESS_KEY': secret_key,
        'AWS_SESSION_TOKEN': session_token,
        'AWS_REGION': region,
        'AWS_DEFAULT_REGION': region,
    }
    described = _run_aws_json(
        ['aws', 'cloudformation', 'describe-stacks', '--stack-name', config['stackName'],
         '--region', region, '--output', 'json'],
        stop_code='stack-execution-role', env=stack_env)
    need(described.returncode == 0, 'stack-execution-role')
    try:
        payload = json.loads(described.stdout)
    except ValueError:
        raise Stop('stack-execution-role') from None
    check_stack_execution_role(payload, config, target)


# 公開してよい行の完全な集合。aws-cdk/lib/github-deploy-runner.ts の PUBLISHED_LINES と同じ。
FAILURE_CODES = (
    'security-approval-required', 'disallowed-production-change', 'execution-role-unverified', 'unexpected-prompt',
    'prompt-declined', 'synth-failed',
    'authentication-failed', 'bootstrap-required', 'change-set-creation-failed', 'asset-build-failed',
    'asset-publish-failed', 'stack-deployment-failed', 'access-denied', 'cloudformation-validation-error',
    'throttled', 'unclassified',
)
PUBLISHED_LINES = frozenset(
    ['NO_CHANGES', 'CHANGES_PRESENT', 'CHANGES UNKNOWN', 'SECURITY_CHANGES', 'RESULT ok', 'RESULT failed']
    + [f'FAILURE {code}' for code in FAILURE_CODES])
CHANGE_STATES = frozenset(['NO_CHANGES', 'CHANGES_PRESENT', 'CHANGES UNKNOWN'])
FAILED = ['FAILURE unclassified', 'RESULT failed']
RESULT_LIMIT = 4096
# Job Summary に添える固定の説明。行の意味の正本は aws-cdk/README.md「公開ログに出すもの」の表。
SUMMARY_DESCRIPTIONS = {
    'NO_CHANGES': '変更なし',
    'CHANGES_PRESENT': '変更あり。権限を広げる変更を検出したときは `SECURITY_CHANGES` も出る',
    'CHANGES UNKNOWN': '変更の有無を確定できない（「変更なし」ではない）',
    'SECURITY_CHANGES': 'IAM・セキュリティグループの権限を広げる変更を含む（種類が分からない権限の変更も含む）',
    'FAILURE security-approval-required': '権限を広げる変更が承認されていないため、止めた',
    'FAILURE disallowed-production-change': '本番で許可した範囲の変更だと確かめられなかったため、止めた',
    'FAILURE execution-role-unverified': '本番の実行ロールの権限が正しいと確かめられなかったため、止めた',
    'FAILURE unexpected-prompt': 'CDK が想定外の確認を求めたため、拒否した',
    'FAILURE prompt-declined': 'CDK の確認が承認されず、中止した',
    'FAILURE synth-failed': 'CDK のテンプレートの合成に失敗した',
    'FAILURE authentication-failed': 'AWS の認証に失敗した',
    'FAILURE bootstrap-required': 'CDK bootstrap が済んでいないか、版が古い',
    'FAILURE change-set-creation-failed': 'CloudFormation の変更セットを正しく作れなかった',
    'FAILURE asset-build-failed': 'コンテナイメージなどのアセットのビルドに失敗した',
    'FAILURE asset-publish-failed': 'コンテナイメージなどのアセットの公開に失敗した',
    'FAILURE stack-deployment-failed': 'CloudFormation のスタックの配備に失敗した',
    'FAILURE access-denied': 'AWS の権限が足りず、操作を拒否された',
    'FAILURE cloudformation-validation-error': 'CloudFormation が検証エラーを返した',
    'FAILURE throttled': 'AWS の API の呼び出しが多すぎて制限された',
    'FAILURE unclassified': '失敗の種類を分類できない（実行結果を確認できなかったときも含む）',
}
# 終了状態の説明は、diff の成功を配備の成功と読み違えないようにモードごとに分ける。
SUMMARY_RESULTS = {
    'diff': {
        'RESULT ok': '成功。差分を確かめただけで、配備はしていない',
        'RESULT failed': '失敗。差分の確認が正常に終わらなかった（配備はしていない）',
    },
    'deploy': {
        'RESULT ok': '配備に成功',
        'RESULT failed': '配備に失敗。途中まで反映されたものがないかは AWS 側で確かめる',
    },
}
# ランナーに渡さない GitHub Actions のファイルコマンド。CDK やアプリのコードが Job Summary・出力・環境変数・PATH・
# 状態に書き込めないようにする（書き込むと、捨てた stdout / stderr を経ずに公開されうる）。
RUNNER_DROPPED_ENV = ('GITHUB_STEP_SUMMARY', 'GITHUB_OUTPUT', 'GITHUB_ENV', 'GITHUB_PATH', 'GITHUB_STATE')


def runner_command(target_name: str, mode: str, result_file: Path, outdir: Path) -> list[str]:
    # CDK は CLI ではなく toolkit-lib で動かす（aws-cdk/bin/github-deploy.ts）。差分の有無・権限の拡大・失敗を
    # 構造化された値と例外で判定し、CDK の出力の文字列は解析しない。
    # NOTE: pnpm exec / npx を挟まない。どちらも親ディレクトリの設定（node-options・script-shell など）を読み、
    # AWS 資格情報を持つプロセスで別のコードを動かせるため。aws-cdk/cdk.json の app も同じ形にしている。
    return ['node', 'node_modules/ts-node/dist/bin.js', '--prefer-ts-exts', 'bin/github-deploy.ts',
            target_name, mode, str(result_file), str(outdir)]


def publishable(lines: list[str], returncode: int) -> bool:
    """公開する行の組み合わせの規則。aws-cdk/lib/github-deploy-runner.ts の isPublishableSummary と同じ。

    - すべて許可した行で、重複しない。最後の行だけが RESULT で、終了コードと一致する。
    - FAILURE は最大 1 つ。FAILURE があれば RESULT failed、なければ RESULT ok。
    - 変更の状態（NO_CHANGES / CHANGES_PRESENT / CHANGES UNKNOWN）は、成功したときはちょうど 1 つ、失敗したときは 1 つまで。
    - SECURITY_CHANGES は CHANGES_PRESENT か CHANGES UNKNOWN と一緒のときだけ。
    """
    failures = [line for line in lines if line.startswith('FAILURE ')]
    states = [line for line in lines if line in CHANGE_STATES]
    return (
        len(lines) > 0
        and set(lines) <= PUBLISHED_LINES
        and len(lines) == len(set(lines))
        and not any(line.startswith('RESULT') for line in lines[:-1])
        and lines[-1] == ('RESULT ok' if returncode == 0 else 'RESULT failed')
        and len(failures) <= 1
        and lines[-1] == ('RESULT failed' if failures else 'RESULT ok')
        and (len(states) <= 1 if failures else len(states) == 1)
        and ('SECURITY_CHANGES' not in lines
             or 'CHANGES_PRESENT' in lines or 'CHANGES UNKNOWN' in lines)
    )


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
    if not publishable(lines, returncode):
        return FAILED
    return lines


def summary_text(lines: list[str], mode: str) -> str:
    """許可リストで確かめた行と、その固定の説明だけからなる Job Summary の本文。"""
    descriptions = {**SUMMARY_DESCRIPTIONS, **SUMMARY_RESULTS[mode]}
    rows = [f'| `{line}` | {descriptions[line]} |' for line in lines]
    return '\n'.join([f'### AWS CDK {mode} の結果', '', '| 行 | 説明 |', '| --- | --- |', *rows]) + '\n\n'


def write_summary(lines: list[str], mode: str) -> None:
    """read_result が返した行を Job Summary に追記する。手元の実行など、書き込み先がないときは何もしない。"""
    path = os.environ.get('GITHUB_STEP_SUMMARY')
    if not path:
        return
    try:
        with open(path, 'a', encoding='utf-8') as summary:
            summary.write(summary_text(lines, mode))
    except OSError:
        # NOTE: 同じ行はログに出ている。Job Summary に書けなくても、配備の成否の判定は変えない。
        pass


def runner_env(target: dict, environ: dict | None = None) -> dict:
    env = {name: value for name, value in (os.environ if environ is None else environ).items()
           if name not in RUNNER_DROPPED_ENV}
    # 認証後に設定された値に関わらず、正本のリージョンを使う（ランナーも既定リージョンに指定する）。
    env.update(AWS_REGION=target['region'], AWS_DEFAULT_REGION=target['region'])
    return env


def run(target_name: str, target: dict, mode: str, command=runner_command) -> int:
    env = runner_env(target)
    # 結果ファイルと cdk.out（合成したテンプレートとアセット）は一時ディレクトリに置き、終了時に必ず消す。
    with tempfile.TemporaryDirectory(prefix='aws-cdk-run-') as work:
        result_file = Path(work) / 'result'
        outdir = Path(work) / 'cdk.out'
        # CDK の出力は toolkit-lib の IoHost を通らないもの（docker build など）も含めてすべて捨てる。
        # 公開ログと Job Summary に書くのは、結果ファイルの固定コードを許可リストで確かめたものだけ。
        process = subprocess.run(command(target_name, mode, result_file, outdir), cwd=CDK_DIR, env=env,
                                 stdin=subprocess.DEVNULL, stdout=subprocess.DEVNULL,
                                 stderr=subprocess.DEVNULL, check=False)
        lines = read_result(result_file, process.returncode)
    for line in lines:
        print(line, flush=True)
    write_summary(lines, mode)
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
            _, mode, _ = selection(env, config)
            if len(argv) == 3:
                check_vars(env, target, mode)
            write_output('github_environment', mode_environment(target, mode))
            print('AWS_CDK_CONTEXT: PASS')
            return 0
        if command == 'identity' and len(argv) == 2:
            target = check_context(env, config)
            _, mode, _ = selection(env, config)
            check_vars(env, target, mode)
            result = _run_aws_json(['aws', 'sts', 'get-caller-identity', '--output', 'json'],
                                   stop_code='identity-call')
            need(result.returncode == 0, 'identity-call')
            try:
                identity = json.loads(result.stdout)
            except ValueError:
                raise Stop('identity-response') from None
            check_identity(identity, env, target, mode)
            verify_production_stack_role(env, config, target, mode)
            print('AWS_CDK_IDENTITY: PASS')
            return 0
        if command == 'run' and len(argv) == 2:
            target = check_context(env, config)
            _, mode, _ = selection(env, config)
            check_vars(env, target, mode)
            return run(env['AWS_CDK_TARGET'], target, mode)
        raise Stop('usage')
    except Stop as stop:
        print(f'::error::AWS CDK deploy stopped: {stop}', file=sys.stderr)
        return 1


if __name__ == '__main__':
    sys.exit(main(sys.argv))
