#!/usr/bin/env python3
"""Terraform の非公開入力を読む専用 WIF pool・Secret の容器・Secret 単位の accessor を、オーナーが Terraform の外で
用意し、読み戻して照合する。

目的: `.github/scripts/terraform_private_inputs.py` が使う読取主体（環境 × 対象ごとの専用 pool）と Secret を、
移行対象の Terraform 自身の Apply に頼らずに作り、余計な付与や、読取権限を自分に付け直せる主体がないことを確かめる。
使われる場面: オーナーの管理端末（gcloud の本人ログイン）で、手順書 infra/gcp/docs/terraform-private-inputs.md に沿って実行する。
`--check` は読み取りだけ。`--apply` は API の有効化、pool / provider の作成・condition の更新、Secret の容器の作成、
accessor の追加だけを行う。

- 順序: 対象のすべて（project・API・pool・pool 内の全 provider・Secret・Secret の IAM・版・project と上位の IAM・
  付与されたロールの権限）を読み、検証し終えるまで 1 件も書かない。予定外の状態は書く前に停止し、自動では消さない。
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
    'iam-regrant': frozenset({'secretmanager.secrets.setIamPolicy', 'resourcemanager.projects.setIamPolicy',
                              'resourcemanager.folders.setIamPolicy', 'resourcemanager.organizations.setIamPolicy',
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
        return values['owner-only' if mode == 'keep' else mode]
    actual = existing.get('attributeCondition')
    # condition の無い（または空の）既存 provider は未作成ではない。黙って作り直さず停止する。
    need(type(actual) is str and actual != '', 'provider-condition-missing')
    need(actual in values.values(), 'provider-condition-unexpected')
    return actual if mode == 'keep' else values[mode]


def default_runner(args):
    """gcloud を実行し JSON を返す。見つからないときは None。それ以外の失敗は停止する（応答は出さない）。"""
    result = subprocess.run(args, capture_output=True, text=True, timeout=120)
    if result.returncode:
        if 'NOT_FOUND' in result.stderr or 'not found' in result.stderr.lower():
            return None
        raise Rejected('gcloud-failed')
    return json.loads(result.stdout) if result.stdout.strip() else {}


class Cloud:
    def __init__(self, runner=default_runner):
        self.runner = runner

    def read(self, project, *args, missing_ok=False, scope=True):
        value = self.runner(['gcloud', *args, *(['--project=' + project] if scope else []), '--format=json', '--quiet'])
        if value is None:
            need(missing_ok, 'read-missing')
        return value

    def write(self, args):
        self.runner(list(args))


def role_scope(role):
    """ロール名を describe の引数にする。predefined・project・organization のカスタムロール以外は停止する。"""
    if re.fullmatch(r'roles/[A-Za-z0-9_.]+', role):
        return ['iam', 'roles', 'describe', role]
    match = re.fullmatch(r'(projects|organizations)/([a-z0-9.:-]+)/roles/([A-Za-z0-9_.]+)', role)
    need(match is not None, 'role-name')
    flag = '--project=' if match.group(1) == 'projects' else '--organization='
    return ['iam', 'roles', 'describe', match.group(3), flag + match.group(2)]


def read_state(cloud, target):
    """対象のすべてを読む（書き込みはしない）。読めないものは停止する（見つからないことが許されるものを除く）。"""
    spec = inputs.TARGETS[target]
    project, pool = spec['project'], spec['pool']
    location = ('--workload-identity-pool=' + pool, '--location=global')
    state = {'project': cloud.read(project, 'projects', 'describe', project)}
    accounts = cloud.read(project, 'auth', 'list', '--filter=status:ACTIVE', scope=False)
    need(type(accounts) is list and len(accounts) == 1 and type(accounts[0]) is dict
         and type(accounts[0].get('account')) is str and accounts[0]['account'], 'operator-account')
    state['owner'] = 'user:' + accounts[0]['account']
    services = cloud.read(project, 'services', 'list', '--enabled')
    need(type(services) is list, 'services')
    state['services'] = {item.get('config', {}).get('name') for item in services if type(item) is dict}
    state['pool'] = cloud.read(project, 'iam', 'workload-identity-pools', 'describe', pool, '--location=global', missing_ok=True)
    state['providers'] = []
    state['provider'] = None
    if state['pool'] is not None:
        providers = cloud.read(project, 'iam', 'workload-identity-pools', 'providers', 'list', *location)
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
    described = state['project']
    need(type(described) is dict and described.get('projectId') == project
         and str(described.get('projectNumber')) == number and described.get('lifecycleState') == 'ACTIVE', 'project')
    writes = []
    for service in SERVICES:
        if service not in state['services']:
            writes.append(('enable ' + service, ['services', 'enable', service]))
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


def audit(target, state):
    """project と上位の IAM で、オーナー以外が危険な権限を持つかを分類する（条件付きの付与も持つとみなす）。"""
    found = {}
    for entry in state['ancestors']:
        for binding in entry['policy'].get('bindings', []):
            permissions = state['roles'][binding['role']]
            categories = {name for name, values in RISKY.items() if permissions & values}
            if not categories:
                continue
            for member in binding['members']:
                need(type(member) is str, 'ancestors')
                if member != state['owner']:
                    found.setdefault(member, set()).update(categories)
    return {shown(member): sorted(values) for member, values in found.items()}


def shown(member):
    """出力する主体名。人・グループ・ドメインの値は出さない。"""
    kind, _, _ = member.partition(':')
    if kind in ('user', 'group', 'domain') or member.startswith('deleted:user:') or member.startswith('deleted:group:'):
        return kind + ':<redacted:' + hashlib.sha256(member.encode()).hexdigest()[:8] + '>'
    return member


def bootstrap(target, *, apply=False, mode='keep', cloud=None):
    cloud = cloud or Cloud()
    spec = inputs.TARGETS[target]
    project = spec['project']
    state = read_state(cloud, target)
    writes, condition, pending = plan(target, state, mode)
    findings = audit(target, state)
    if writes and not apply:
        print('PRIVATE_INPUTS_BOOTSTRAP: NOT READY; target=' + target + '; nothing written; required: ' +
              '; '.join(label for label, _ in writes), file=sys.stderr)
        return 1
    if writes:
        print('PRIVATE_INPUTS_BOOTSTRAP: APPLY; target=' + target + '; all reads verified; writing ' + str(len(writes)) + ' step(s)')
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
        state = read_state(cloud, target)
        rewrites, condition, pending = plan(target, state, mode)
        need(not rewrites, 'readback')
        findings = audit(target, state)
    mode_name = next(key for key, value in conditions(target).items() if value == condition)
    for line in OWNER_CONFIRMATIONS:
        print('OWNER-CONFIRMATION-REQUIRED: ' + line)
    for member, categories in sorted(findings.items()):
        print('BLOCKING-GRANT: ' + member + ' -> ' + ','.join(categories))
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
          ' owner confirmations above are still required')
    return 0


def main(argv=None):
    parser = argparse.ArgumentParser()
    parser.add_argument('--target', required=True, choices=sorted(inputs.TARGETS))
    action = parser.add_mutually_exclusive_group(required=True)
    action.add_argument('--check', action='store_true')
    action.add_argument('--apply', action='store_true')
    parser.add_argument('--delegation', choices=MODES, default='keep')
    args = parser.parse_args(argv)
    try:
        return bootstrap(args.target, apply=args.apply, mode=args.delegation)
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
