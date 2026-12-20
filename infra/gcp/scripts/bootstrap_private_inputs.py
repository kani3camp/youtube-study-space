#!/usr/bin/env python3
"""Terraform の非公開入力を読む専用 WIF pool・Secret の容器・Secret 単位の accessor を、オーナーが Terraform の外で
用意し、読み戻して照合する。

目的: `.github/scripts/terraform_private_inputs.py` が使う読取主体（環境 × 対象ごとの専用 pool）と Secret を、
移行対象の Terraform 自身の Apply に頼らずに作り、余計な付与や、読取権限を自分に付け直せる主体がないことを確かめる。
使われる場面: オーナーの管理端末（gcloud の本人ログイン）で、手順書 infra/gcp/docs/terraform-private-inputs.md に沿って実行する。
`--check` は読み取りだけ。`--apply` は API の有効化、pool / provider の作成・condition の更新、Secret の容器の作成、
accessor の追加だけを行う。

- 順序: project・操作者・API を照合し、不足 API だけを先に有効化して再照合する。残りの資源（pool・pool 内の全 provider・Secret・Secret の IAM・版・project と上位の IAM・
  付与されたロールの権限）を読み、検証し終えるまで資源を変更しない。予定外の状態は書く前に停止し、自動では消さない。
  書き込みはすべて検証済みの固定の形で、途中で失敗したら完了した段階と残りを出して止まる。読み直しから計画し直すので、
  同じコマンドの再実行で続きから復旧できる。書き込みの後は全体を読み直して照合する。
- Secret の本文（版）は扱わない。追加も読み取りもしない（版の追加は手順書のとおりオーナーが別に行う）。
- provider の condition は各対象の正本から作る: Core DEV は bootstrap_normal_ops.condition()、Core 本番は
  bootstrap_production_normal_ops.CONDITION、MyPage は foundation_contract.input_reader_condition()（image build を含めない）。
  既存の condition は、明示の `--delegation` でも、正本のどれかと一致するときだけ置き換える。condition が無い既存の
  provider は未作成とみなさず停止する。委任の節は `--delegation delegated` の明示でだけ加える。
- accessor は Secret ごとに、その pool の `principal://.../subject/<repository_id>:<Environment>:<event>` だけ。
- 自動検査の限界: project と上位（folder / organization）の IAM の付与だけを見る。IAM Deny・principal access boundary・
  他の資源（service account・pool など）の IAM・それらを経由した成り済ましは評価しない。PASS は自動で確かめた範囲
  だけを意味し、残りはオーナーの確認が要る（実行のたびに出力する）。オーナー以外に本文の読取・付与の変更・読取用
  WIF の変更・成り済ましの権限があれば BLOCKED（終了コード 3）とし、取得元の切替の前提を満たさない。
- 例外は既定で無い。Google が project に自動で付ける service agent の公式ロール（SERVICE_AGENT_ROLES）だけを、
  オーナーが `--reviewed-service-agent-grant` で「project・主体・ロール・審査した危険な権限」の完全な組として
  実行のたびに明示したときに限り、BLOCKED の判定から外す。主体は対象 project の番号から作る完全な名前と完全一致で
  判定し（名前のパターンでは判定しない）、条件付きの付与・上位（folder / organization）の付与・別の project・
  別の主体・別のロール・審査した組に無い権限が 1 つでも増えたロールは外さない。Terraform の Apply SA や image build
  の SA など、この一覧に無い主体は例外にできない。現在の付与と一致しない組を渡すと書く前に停止する。
"""
from __future__ import annotations

import argparse
import hashlib
import importlib.util
import json
import os
from pathlib import Path
import re
import subprocess
import sys

import bootstrap_normal_ops as dev
import bootstrap_production_normal_ops as prod

ROOT = Path(__file__).resolve().parents[3]
ACCESSOR = 'roles/secretmanager.secretAccessor'
SERVICES = ('iam.googleapis.com', 'sts.googleapis.com', 'secretmanager.googleapis.com')
ISSUER = 'https://token.actions.githubusercontent.com'
MODES = ('keep', 'owner-only', 'delegated')
# Google の上限: pool / provider の ID は 4〜32 文字（`gcp-` 始まりは予約）、表示名は 32 文字、condition は 4096 文字。
WIF_ID = re.compile(r'(?!gcp-)[a-z0-9][a-z0-9-]{2,30}[a-z0-9]')
SECRET_ID = re.compile(r'[A-Za-z0-9_-]{1,255}')
DISPLAY_NAME_LIMIT = 32
CONDITION_LIMIT = 4096
# オーナー以外が持っていてはならない権限（project と上位の IAM で付与されたもの）。分類名だけを出力する。
RISKY = {
    'payload-read': frozenset({'secretmanager.versions.access'}),
    # service account の IAM を変えられる主体は、自分に token の発行権限を付けて成り済ませる（impersonation と同じ到達先）。
    'iam-regrant': frozenset({'secretmanager.secrets.setIamPolicy', 'resourcemanager.projects.setIamPolicy',
                              'resourcemanager.folders.setIamPolicy', 'resourcemanager.organizations.setIamPolicy',
                              'iam.serviceAccounts.setIamPolicy',
                              'iam.roles.create', 'iam.roles.update', 'iam.roles.undelete'}),
    'reader-wif-change': frozenset({'iam.workloadIdentityPools.create', 'iam.workloadIdentityPools.update',
                                    'iam.workloadIdentityPools.delete', 'iam.workloadIdentityPools.undelete',
                                    'iam.workloadIdentityPoolProviders.create', 'iam.workloadIdentityPoolProviders.update',
                                    'iam.workloadIdentityPoolProviders.delete', 'iam.workloadIdentityPoolProviders.undelete'}),
    'impersonation': frozenset({'iam.serviceAccounts.getAccessToken', 'iam.serviceAccounts.signJwt',
                                'iam.serviceAccounts.signBlob', 'iam.serviceAccounts.getOpenIdToken',
                                'iam.serviceAccounts.implicitDelegation', 'iam.serviceAccounts.actAs',
                                'iam.serviceAccountKeys.create'}),
}
RISKY_PERMISSIONS = frozenset().union(*RISKY.values())
# オーナーの個別審査で BLOCKED から外せる、Google が既定で対象 project に付ける service agent の公式ロールと、その
# 主体（対象 project の番号を入れた完全な名前）。ここに無いロール・主体は例外にできない。追加は、Google の公式の
# 資料で「service agent・ロール・project への既定の付与」を確かめたレビュー済みの変更でだけ行う。
# 出典: https://cloud.google.com/iam/docs/service-agents（Google Cloud Run Service Agent:
# service-PROJECT_NUMBER@serverless-robot-prod.iam.gserviceaccount.com、roles/run.serviceAgent、Granted on the project）。
# このロールは公式の一覧で iam.serviceAccounts.actAs・getAccessToken・getOpenIdToken・signBlob を含む
# （https://cloud.google.com/iam/docs/roles-permissions/run）。審査の対象は、実行時に読んだロールの権限そのもの。
SERVICE_AGENT_ROLES = {'roles/run.serviceAgent': 'service-{number}@serverless-robot-prod.iam.gserviceaccount.com'}
REVIEW_FIELDS = ('project', 'member', 'role', 'permissions')
# 自動では確かめられず、取得元の切替の前にオーナーが環境ごとに確かめて記録する事項（PASS でも必ず出力する）。
OWNER_CONFIRMATIONS = (
    'IAM deny policies and principal access boundaries are not evaluated',
    'resource-level IAM outside these secrets and the project hierarchy (service accounts, WIF pools, other resources) is not evaluated',
    'impersonation or actAs chains granted on individual resources are not evaluated',
    'DEV and PROD are confirmed separately; a result for one environment never covers the other',
)


class Rejected(ValueError):
    """固定の理由名だけを持つ。値・応答・例外の本文は持たない。"""


def need(value, reason='rejected'):
    if not value:
        raise Rejected(reason)


def load_spec_module():
    path = ROOT / '.github/scripts/terraform_private_inputs.py'
    spec = importlib.util.spec_from_file_location('terraform_private_inputs', path)
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


inputs = load_spec_module()


def mypage_condition(target, delegated):
    env = {'PATH': os.environ.get('PATH', os.defpath), 'MYPAGE_TARGET': target, 'PYTHONDONTWRITEBYTECODE': '1'}
    args = [sys.executable, '-I', str(ROOT / 'infra/mypage-platform/scripts/foundation_contract.py'), 'input-reader-condition']
    result = subprocess.run(args + (['--delegated'] if delegated else []), env=env, capture_output=True, text=True, timeout=60)
    need(result.returncode == 0, 'mypage-condition')
    return result.stdout.rstrip('\n')


def conditions(target):
    """対象の reviewed な condition（owner-only と、DEV 専用入口があるツリーの DEV では delegated）。"""
    if target == 'core-dev':
        values = {'owner-only': dev.condition()}
        try:
            values['delegated'] = dev.condition(dev_caller=True)
        except TypeError:
            pass  # DEV 専用入口がまだ無いツリー。
        return values
    if target == 'core-prod':
        return {'owner-only': prod.CONDITION}
    mypage = 'development' if target == 'mypage-dev' else 'production'
    values = {'owner-only': mypage_condition(mypage, False)}
    if target == 'mypage-dev':
        try:
            values['delegated'] = mypage_condition(mypage, True)
        except ValueError:
            pass
    return values


def desired_condition(target, existing, mode):
    """`existing` は provider の describe（未作成なら None）。既存の condition は正本と一致するときだけ置き換える。"""
    need(mode in MODES, 'mode')
    values = conditions(target)
    need(mode == 'keep' or mode in values, 'delegation-unavailable')
    if existing is None:
        need(mode != 'delegated', 'delegation-requires-provider')
        return values['owner-only']
    actual = existing.get('attributeCondition')
    # condition の無い（または空の）既存 provider は未作成ではない。黙って作り直さず停止する。
    need(type(actual) is str and actual != '', 'provider-condition-missing')
    need(actual in values.values(), 'provider-condition-unexpected')
    return actual if mode == 'keep' else values[mode]


class NotFound(Rejected):
    """gcloud が対象を見つけられなかった。読取の `missing_ok` だけが「未作成」と読む。"""


def default_runner(args):
    """gcloud を実行し JSON を返す。失敗は停止する（応答は出さない）。

    「見つからない」は NotFound として区別するだけで、成功には変えない。未作成とみなすかは Cloud.read の
    `missing_ok` が決め、書き込みでは常に失敗になる（書き込みの NOT_FOUND を完了と数えない）。権限不足の応答は、
    本文に not found を含んでいても NotFound にしない（読めない資源を未作成と誤って作り直さない）。
    """
    result = subprocess.run(args, capture_output=True, text=True, timeout=120)
    if result.returncode:
        stderr = result.stderr
        denied = 'PERMISSION_DENIED' in stderr or 'denied' in stderr.lower()
        if not result.stdout and not denied and ('NOT_FOUND' in stderr or 'not found' in stderr.lower()):
            raise NotFound('not-found')
        raise Rejected('gcloud-failed')
    if not result.stdout.strip():
        return EMPTY_OUTPUT
    value = json.loads(result.stdout)
    need(value is not None, 'gcloud-null')
    return value


EMPTY_OUTPUT = object()


class Cloud:
    def __init__(self, runner=default_runner):
        self.runner = runner

    def read(self, project, *args, missing_ok=False, scope=True):
        try:
            value = self.runner(['gcloud', *args, *(['--project=' + project] if scope else []), '--format=json', '--quiet'])
        except NotFound:
            value = None
        need(value is not EMPTY_OUTPUT, 'read-empty')
        if value is None:
            need(missing_ok, 'read-missing')
        return value

    def write(self, args):
        """書き込み。NotFound を含むすべての失敗は呼び出し側へ伝わり、PARTIAL で以後を止める。"""
        value = self.runner(list(args))
        need(value is not None, 'write-failed')


def role_scope(role):
    """ロール名を describe の引数にする。predefined・project・organization のカスタムロール以外は停止する。"""
    if re.fullmatch(r'roles/[A-Za-z0-9_.]+', role):
        return ['iam', 'roles', 'describe', role]
    match = re.fullmatch(r'(projects|organizations)/([a-z0-9.:-]+)/roles/([A-Za-z0-9_.]+)', role)
    need(match is not None, 'role-name')
    flag = '--project=' if match.group(1) == 'projects' else '--organization='
    return ['iam', 'roles', 'describe', match.group(3), flag + match.group(2)]


def read_project(cloud, target):
    spec = inputs.TARGETS[target]
    project, number = spec['project'], spec['project_number']
    state = {'project': cloud.read(project, 'projects', 'describe', project)}
    accounts = cloud.read(project, 'auth', 'list', '--filter=status:ACTIVE', scope=False)
    need(type(accounts) is list and len(accounts) == 1 and type(accounts[0]) is dict
         and type(accounts[0].get('account')) is str and accounts[0]['account'], 'operator-account')
    state['owner'] = 'user:' + accounts[0]['account']
    services = cloud.read(project, 'services', 'list', '--enabled')
    need(type(services) is list and all(type(item) is dict and type(item.get('config')) is dict
         and type(item['config'].get('name')) is str and item['config']['name'] for item in services), 'services')
    state['services'] = {item['config']['name'] for item in services}
    described = state['project']
    need(type(described) is dict and described.get('projectId') == project
         and str(described.get('projectNumber')) == number and described.get('lifecycleState') == 'ACTIVE', 'project')
    writes = []
    for service in SERVICES:
        if service not in state['services']:
            writes.append(('enable ' + service, ['services', 'enable', service]))
    for _, args in writes:
        validate_write(target, args)
    return state, writes


def read_state(cloud, target, state):
    """対象のすべてを読む（書き込みはしない）。読めないものは停止する（見つからないことが許されるものを除く）。"""
    spec = inputs.TARGETS[target]
    project, pool = spec['project'], spec['pool']
    location = ('--workload-identity-pool=' + pool, '--location=global')
    state['pool'] = cloud.read(project, 'iam', 'workload-identity-pools', 'describe', pool, '--location=global', missing_ok=True)
    state['providers'] = []
    state['provider'] = None
    if state['pool'] is not None:
        providers = cloud.read(project, 'iam', 'workload-identity-pools', 'providers', 'list', '--show-deleted', *location)
        need(type(providers) is list, 'providers')
        state['providers'] = providers
        state['provider'] = cloud.read(project, 'iam', 'workload-identity-pools', 'providers', 'describe', inputs.PROVIDER,
                                       *location, missing_ok=True)
    state['secrets'] = {}
    for name in inputs.secret_inputs(spec):
        item = spec['inputs'][name]
        secret = cloud.read(project, 'secrets', 'describe', item['secret'], missing_ok=True)
        entry = {'secret': secret, 'policy': None, 'version': None}
        if secret is not None:
            entry['policy'] = cloud.read(project, 'secrets', 'get-iam-policy', item['secret'])
            if item['version'] is not None:
                entry['version'] = cloud.read(project, 'secrets', 'versions', 'describe', item['version'],
                                              '--secret=' + item['secret'], missing_ok=True)
        state['secrets'][name] = entry
    # project とその上位（folder / organization）の IAM。読めなければ上位の付与を確かめられないので停止する。
    ancestors = cloud.read(project, 'projects', 'get-ancestors-iam-policy', project)
    need(type(ancestors) is list and ancestors and type(ancestors[0]) is dict
         and ancestors[0].get('type') == 'project' and ancestors[0].get('id') == project, 'ancestors')
    state['ancestors'] = ancestors
    roles = {}
    for entry in ancestors:
        need(type(entry) is dict and type(entry.get('policy')) is dict, 'ancestors')
        bindings = entry['policy'].get('bindings', [])
        need(type(bindings) is list, 'ancestors')
        for binding in bindings:
            need(type(binding) is dict and type(binding.get('role')) is str and type(binding.get('members')) is list,
                 'ancestors')
            if binding['role'] not in roles:
                described = cloud.read(project, *role_scope(binding['role']), scope=False)
                permissions = described.get('includedPermissions') if type(described) is dict else None
                # 権限の一覧が読めないロールを「権限なし」とみなさない。
                need(type(permissions) is list and all(type(item) is str for item in permissions), 'role-permissions')
                roles[binding['role']] = frozenset(permissions)
    state['roles'] = roles
    return state


def check_secret_policy(policy, members):
    """Secret の IAM が、この対象の accessor 主体の ACCESSOR だけ（条件なし）であること。不足は呼び出し側が補う。"""
    need(type(policy) is dict and type(policy.get('bindings', [])) is list, 'secret-policy')
    actual = set()
    for binding in policy.get('bindings', []):
        need(type(binding) is dict and 'condition' not in binding and binding.get('role') == ACCESSOR, 'secret-policy-role')
        need(type(binding.get('members')) is list, 'secret-policy')
        actual.update(binding['members'])
    need(actual <= set(members), 'secret-policy-member')
    return actual


def provider_problems(details, spec):
    """既存 provider の、condition 以外の形。予定外なら停止する（自動では直さない）。"""
    audience = 'https://iam.googleapis.com/' + inputs.provider(spec)
    oidc = details.get('oidc')
    need(details.get('name') == inputs.provider(spec), 'provider-name')
    need(details.get('state') == 'ACTIVE' and details.get('disabled', False) is False, 'provider-state')
    need(type(oidc) is dict and oidc.get('issuerUri') == ISSUER, 'provider-issuer')
    # 既定の audience（provider の完全名）以外を受け付けると、別の用途のトークンが通る。
    need(oidc.get('allowedAudiences', []) in ([], [audience]), 'provider-audience')
    # 固定の JWKS は issuer の鍵の更新を外れ、別の鍵で署名したトークンを通しうる。
    need(not oidc.get('jwksJson'), 'provider-jwks')
    need(details.get('attributeMapping') == inputs.MAPPING, 'provider-mapping')


def plan(target, state, mode):
    """読んだ状態を検証し、必要な書き込み（固定の形）と、まだ有効でない版を返す。予定外なら書く前に停止する。"""
    spec = inputs.TARGETS[target]
    project, pool, number = spec['project'], spec['pool'], spec['project_number']
    writes = []
    location = ['--workload-identity-pool=' + pool, '--location=global']
    pool_name = 'projects/' + number + '/locations/global/workloadIdentityPools/' + pool
    if state['pool'] is None:
        writes.append(('create pool ' + pool, ['iam', 'workload-identity-pools', 'create', pool, '--location=global',
                                               '--display-name=' + display_name(target)]))
    else:
        details = state['pool']
        need(type(details) is dict and details.get('name') == pool_name, 'pool-name')
        need(details.get('state') == 'ACTIVE' and details.get('disabled', False) is False, 'pool-state')
        # この pool の provider は 1 つだけ。別の provider があれば、その主体も Secret の subject と同じ形を作りうる。
        names = []
        for item in state['providers']:
            need(type(item) is dict, 'providers')
            need(item.get('state') != 'DELETED', 'pool-deleted-provider')
            names.append(item.get('name'))
        need(set(names) <= {inputs.provider(spec)}, 'pool-other-provider')
    existing = state['provider']
    if existing is not None:
        need(type(existing) is dict, 'provider')
        provider_problems(existing, spec)
    condition = desired_condition(target, existing, mode)
    if existing is None or existing.get('attributeCondition') != condition:
        mapping = ','.join(key + '=' + value for key, value in inputs.MAPPING.items())
        writes.append(('create provider' if existing is None else 'update provider condition',
                       ['iam', 'workload-identity-pools', 'providers', 'update-oidc' if existing else 'create-oidc',
                        inputs.PROVIDER, *location, '--issuer-uri=' + ISSUER, '--attribute-mapping=' + mapping,
                        '--attribute-condition=' + condition]))
    pending = []
    for name in inputs.secret_inputs(spec):
        item = spec['inputs'][name]
        members = inputs.accessors(spec, name)
        entry = state['secrets'][name]
        current = set()
        if entry['secret'] is None:
            writes.append(('create secret ' + item['secret'],
                           ['secrets', 'create', item['secret'], '--replication-policy=automatic']))
        else:
            need(type(entry['secret']) is dict and entry['secret'].get('name') == 'projects/' + number + '/secrets/' + item['secret'],
                 'secret-name')
            current = check_secret_policy(entry['policy'], members)
        for member in members:
            if member not in current:
                writes.append(('add accessor ' + item['secret'] + ' ' + member.rsplit('/subject/', 1)[1],
                               ['secrets', 'add-iam-policy-binding', item['secret'], '--member=' + member,
                                '--role=' + ACCESSOR, '--condition=None']))
        if item['version'] is not None:
            version = entry['version']
            expected = 'projects/' + number + '/secrets/' + item['secret'] + '/versions/' + item['version']
            if not (type(version) is dict and version.get('name') == expected and version.get('state') == 'ENABLED'):
                pending.append(name)
    for _, args in writes:
        validate_write(target, args)
    return writes, condition, pending


def display_name(target):
    return 'TF private inputs ' + target


def validate_write(target, args):
    """書き込みの引数を、実行する前に Google の制約と固定の形で確かめる（全件を確かめてから 1 件目を書く）。"""
    spec = inputs.TARGETS[target]
    need(type(args) is list and args and all(type(item) is str and item and '\n' not in item for item in args), 'write-shape')
    flags = {}
    for item in args:
        if item.startswith('--'):
            key, _, value = item.partition('=')
            flags[key] = value
    allowed = {'--location', '--display-name', '--workload-identity-pool', '--issuer-uri', '--attribute-mapping',
               '--attribute-condition', '--replication-policy', '--member', '--role', '--condition'}
    need(set(flags) <= allowed, 'write-flag')
    if args[:2] == ['services', 'enable']:
        need(len(args) == 3 and args[2] in SERVICES, 'write-service')
    elif args[:3] == ['iam', 'workload-identity-pools', 'create']:
        need(args[3] == spec['pool'] and WIF_ID.fullmatch(args[3]) is not None, 'write-pool-id')
        need(0 < len(flags.get('--display-name', '')) <= DISPLAY_NAME_LIMIT, 'write-display-name')
    elif args[:3] == ['iam', 'workload-identity-pools', 'providers']:
        need(args[3] in ('create-oidc', 'update-oidc') and args[4] == inputs.PROVIDER
             and WIF_ID.fullmatch(args[4]) is not None, 'write-provider-id')
        need(flags.get('--workload-identity-pool') == spec['pool'] and flags.get('--issuer-uri') == ISSUER, 'write-provider')
        need(all(',' not in key + value for key, value in inputs.MAPPING.items()), 'write-mapping')
        need(0 < len(flags.get('--attribute-condition', '')) <= CONDITION_LIMIT
             and flags['--attribute-condition'] in conditions(target).values(), 'write-condition')
    elif args[:2] == ['secrets', 'create']:
        need(SECRET_ID.fullmatch(args[2]) is not None and flags == {'--replication-policy': 'automatic'}, 'write-secret')
    elif args[:2] == ['secrets', 'add-iam-policy-binding']:
        name = next((key for key in inputs.secret_inputs(spec) if spec['inputs'][key]['secret'] == args[2]), None)
        need(name is not None and flags.get('--role') == ACCESSOR and flags.get('--condition') == 'None'
             and flags.get('--member') in inputs.accessors(spec, name), 'write-accessor')
    else:
        need(False, 'write-kind')


def service_agent_member(target, role):
    """公式の service agent ロールに対応する、対象 project の service agent の完全な主体名（一覧に無ければ None）。"""
    template = SERVICE_AGENT_ROLES.get(role)
    return None if template is None else 'serviceAccount:' + template.format(number=inputs.TARGETS[target]['project_number'])


def format_review(key):
    project, member, role, permissions = key
    return ';'.join(name + '=' + value for name, value in zip(REVIEW_FIELDS, (project, member, role, ','.join(permissions))))


def parse_review(value):
    """`project=<id>;member=<主体>;role=<ロール>;permissions=<権限,...>`（この順・権限は昇順で重複なし）だけを受け付ける。"""
    need(type(value) is str and value and '\n' not in value, 'reviewed-grant-format')
    parts = value.split(';')
    need(len(parts) == len(REVIEW_FIELDS), 'reviewed-grant-format')
    fields = []
    for name, part in zip(REVIEW_FIELDS, parts):
        key, sep, item = part.partition('=')
        need(sep == '=' and key == name and item != '', 'reviewed-grant-format')
        fields.append(item)
    permissions = fields[3].split(',')
    need(all(permissions) and permissions == sorted(set(permissions)), 'reviewed-grant-format')
    need(set(permissions) <= RISKY_PERMISSIONS, 'reviewed-grant-permissions')
    return (fields[0], fields[1], fields[2], tuple(permissions))


def check_reviews(target, reviews):
    """オーナーが渡した審査済みの組を、読み取りの前に固定の一覧と照らす（一覧に無い主体・ロール・project は停止）。"""
    project = inputs.TARGETS[target]['project']
    keys = [parse_review(value) for value in reviews]
    need(len(set(keys)) == len(keys), 'reviewed-grant-duplicate')
    for key_project, member, role, _ in keys:
        need(key_project == project, 'reviewed-grant-project')
        need(role in SERVICE_AGENT_ROLES, 'reviewed-grant-role')
        need(member == service_agent_member(target, role), 'reviewed-grant-member')
    return frozenset(keys)


def review_key(target, state, index, binding, member, permissions):
    """この付与がオーナーの審査で外せる形なら、その完全な組を返す（外せない形なら None）。

    対象 project そのものへの条件なしの付与で、公式のロールと、その project の service agent の完全な主体名に
    一致するときだけ。審査の対象は、そのロールが今持つ危険な権限のすべて（増えれば別の組になり、外れない）。
    """
    entry = state['ancestors'][index]
    project = inputs.TARGETS[target]['project']
    if index != 0 or entry.get('type') != 'project' or entry.get('id') != project or 'condition' in binding:
        return None
    role = binding['role']
    if member != service_agent_member(target, role):
        return None
    return (project, member, role, tuple(sorted(permissions & RISKY_PERMISSIONS)))


def audit(target, state, reviews):
    """project と上位の IAM で、オーナー以外が危険な権限を持つかを分類する（条件付きの付与も持つとみなす）。

    オーナーが審査した組と完全に一致する付与だけを外す。

    返り値: (BLOCKED の主体と分類, 審査できるが未審査の組, 外した組)。渡された組のうち現在の付与と一致しないものが
    あれば、外せる組を出力してから書く前に停止する（古い審査・別の形への流用を黙って通さない）。
    """
    found, reviewable, accepted = {}, set(), set()
    for index, entry in enumerate(state['ancestors']):
        for binding in entry['policy'].get('bindings', []):
            permissions = state['roles'][binding['role']]
            categories = {name for name, values in RISKY.items() if permissions & values}
            if not categories:
                continue
            for member in binding['members']:
                need(type(member) is str, 'ancestors')
                if member == state['owner']:
                    continue
                key = review_key(target, state, index, binding, member, permissions)
                if key is not None and key in reviews:
                    accepted.add(key)
                    continue
                if key is not None:
                    reviewable.add(key)
                found.setdefault(member, set()).update(categories)
    if reviews - accepted:
        for key in sorted(reviewable):
            print('REVIEWABLE-SERVICE-AGENT-GRANT: ' + format_review(key))
        raise Rejected('reviewed-grant-unmatched')
    return ({shown(member): sorted(values) for member, values in found.items()}, sorted(reviewable), sorted(accepted))


def shown(member):
    """出力する主体名。人・グループ・ドメインの値は出さない。"""
    kind, _, _ = member.partition(':')
    if kind in ('user', 'group', 'domain') or member.startswith('deleted:user:') or member.startswith('deleted:group:'):
        return kind + ':<redacted:' + hashlib.sha256(member.encode()).hexdigest()[:8] + '>'
    return member


def execute_steps(cloud, target, project, writes, apply):
    if not apply:
        print('PRIVATE_INPUTS_BOOTSTRAP: NOT READY; target=' + target + '; nothing written; required: ' +
              '; '.join(label for label, _ in writes), file=sys.stderr)
        return 1
    print('PRIVATE_INPUTS_BOOTSTRAP: APPLY; target=' + target + '; writing ' + str(len(writes)) + ' step(s)')
    done = []
    for label, args in writes:
        try:
            cloud.write(['gcloud', *args, '--project=' + project, '--format=json', '--quiet'])
        except Exception:
            print('PRIVATE_INPUTS_BOOTSTRAP: PARTIAL; target=' + target + '; completed: ' + ('; '.join(done) or 'none') +
                  '; failed: ' + label + '; not started: ' + ('; '.join(l for l, _ in writes[len(done) + 1:]) or 'none') +
                  '; rerun the same --apply to continue from a fresh read, or --check to inspect', file=sys.stderr)
            return 1
        done.append(label)
    print('PRIVATE_INPUTS_BOOTSTRAP: completed: ' + '; '.join(done))
    return 0


def bootstrap(target, *, apply=False, mode='keep', cloud=None, reviews=()):
    cloud = cloud or Cloud()
    spec = inputs.TARGETS[target]
    project = spec['project']
    reviews = check_reviews(target, reviews)
    if mode == 'delegated':
        need(all(inputs.TARGETS[key]['source'] == inputs.SECRET_MANAGER for key in ('core-dev', 'mypage-dev')),
             'delegation-requires-migration')
    state, services = read_project(cloud, target)
    if services:
        # 無効な API の背後に既存資源が残り得る。未作成とはみなさず、有効化後に初めて資源を計画する。
        need(mode != 'delegated', 'delegation-requires-services')
        if execute_steps(cloud, target, project, services, apply):
            return 1
        state, remaining = read_project(cloud, target)
        need(not remaining, 'services-readback')
    state = read_state(cloud, target, state)
    writes, condition, pending = plan(target, state, mode)
    findings, reviewable, accepted = audit(target, state, reviews)
    if writes:
        if mode == 'delegated':
            need(not findings and not pending and len(writes) == 1 and writes[0][1][:4] ==
                 ['iam', 'workload-identity-pools', 'providers', 'update-oidc'], 'delegation-not-ready')
        if execute_steps(cloud, target, project, writes, apply):
            return 1
        state, remaining = read_project(cloud, target)
        need(not remaining, 'services-readback')
        state = read_state(cloud, target, state)
        rewrites, condition, pending = plan(target, state, mode)
        need(not rewrites, 'readback')
        findings, reviewable, accepted = audit(target, state, reviews)
    mode_name = next(key for key, value in conditions(target).items() if value == condition)
    for line in OWNER_CONFIRMATIONS:
        print('OWNER-CONFIRMATION-REQUIRED: ' + line)
    for key in accepted:
        print('OWNER-REVIEWED-SERVICE-AGENT-GRANT: ' + format_review(key))
    for member, categories in sorted(findings.items()):
        print('BLOCKING-GRANT: ' + member + ' -> ' + ','.join(categories))
    for key in reviewable:
        # 自動では外さない。オーナーが公式の資料と照らして審査し、外すと決めたときだけ、この組をそのまま渡す。
        print('REVIEWABLE-SERVICE-AGENT-GRANT: ' + format_review(key))
    if findings:
        print('PRIVATE_INPUTS_BOOTSTRAP: BLOCKED; target=' + target + '; delegation=' + mode_name +
              '; identities other than the operator can read payloads, re-grant IAM, change the reader WIF or impersonate'
              ' (project or ancestor IAM); do not switch this target to secret-manager'
              + ('; pinned versions not enabled for: ' + ','.join(pending) if pending else ''))
        return 3
    if pending:
        # 版はオーナーが手順書のとおり追加する。この段階では取得元を secret-manager に切り替えない。
        print('PRIVATE_INPUTS_BOOTSTRAP: PENDING; target=' + target + '; delegation=' + mode_name +
              '; pinned versions not enabled for: ' + ','.join(pending))
        return 2
    print('PRIVATE_INPUTS_BOOTSTRAP: PASS (automatic checks only); target=' + target + '; delegation=' + mode_name +
          '; pool, provider, accessors, pinned versions and project/ancestor grants verified; no payload read;'
          ' owner-reviewed service-agent grants: ' + str(len(accepted)) + '; owner confirmations above are still required')
    return 0


def main(argv=None):
    parser = argparse.ArgumentParser()
    parser.add_argument('--target', required=True, choices=sorted(inputs.TARGETS))
    action = parser.add_mutually_exclusive_group(required=True)
    action.add_argument('--check', action='store_true')
    action.add_argument('--apply', action='store_true')
    parser.add_argument('--delegation', choices=MODES, default='keep')
    # 既定は無し。オーナーが審査した組を 1 つずつ、実行のたびに明示する（リポジトリには承認を置かない）。
    parser.add_argument('--reviewed-service-agent-grant', action='append', default=[], dest='reviews')
    args = parser.parse_args(argv)
    try:
        return bootstrap(args.target, apply=args.apply, mode=args.delegation, reviews=args.reviews)
    except Rejected as error:
        print('PRIVATE_INPUTS_BOOTSTRAP: STOP; reason=' + str(error) + '; nothing written unless reported above',
              file=sys.stderr)
        return 1
    except Exception:
        print('PRIVATE_INPUTS_BOOTSTRAP: STOP; reason=internal; operator authentication, gcloud output or readback failed',
              file=sys.stderr)
        return 1


if __name__ == '__main__':
    raise SystemExit(main())
