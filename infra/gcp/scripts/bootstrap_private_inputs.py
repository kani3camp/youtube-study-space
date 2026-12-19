#!/usr/bin/env python3
"""Terraform の非公開入力を読む専用 WIF pool・Secret の容器・Secret 単位の accessor を、オーナーが Terraform の外で
用意し、読み戻して照合する。

目的: `.github/scripts/terraform_private_inputs.py` が使う読取主体（環境 × 対象ごとの専用 pool）と Secret を、
移行対象の Terraform 自身の Apply に頼らずに作り、余計な付与がないことを確かめる。
使われる場面: オーナーの管理端末（gcloud の本人ログイン）で、手順書 infra/gcp/docs/terraform-private-inputs.md に沿って実行する。
`--check` は読み取りだけ。`--apply` は pool / provider の作成・condition の更新、Secret の容器の作成、accessor の追加だけを行う。

- Secret の本文（版）は扱わない。追加も読み取りもしない（版の追加は手順書のとおりオーナーが別に行う）。
- provider の condition は各対象の正本から作る: Core DEV は bootstrap_normal_ops.condition()、Core 本番は
  bootstrap_production_normal_ops.CONDITION、MyPage は foundation_contract.input_reader_condition()（image build を含めない）。
- 委任（DEV 専用入口）の節は `--delegation delegated` の明示でだけ加える。既定の keep は現在の状態を保ち、
  未作成なら owner-only にする。予定外の condition は黙って置き換えず停止する。
- accessor は Secret ごとに、その pool の `principal://.../subject/<repository_id>:<Environment>:<event>` だけ。
  ほかの付与があれば停止する（自動では消さない）。Terraform・image build の SA がプロジェクトの付与で本文を読めないことも確かめる。
"""
from __future__ import annotations

import argparse
import importlib.util
import json
import os
from pathlib import Path
import subprocess
import sys

import bootstrap_normal_ops as dev
import bootstrap_production_normal_ops as prod

ROOT = Path(__file__).resolve().parents[3]
ACCESSOR = 'roles/secretmanager.secretAccessor'
SERVICES = ('iam.googleapis.com', 'sts.googleapis.com', 'secretmanager.googleapis.com')
ISSUER = 'https://token.actions.githubusercontent.com'
MODES = ('keep', 'owner-only', 'delegated')
# 本文を読めてはならない既存の identity（Terraform の通常 Plan / Apply と、image build を兼ねる MyPage の Apply）。
FORBIDDEN_READERS = {
    'test-youtube-study-space': ('terraform-dev-normal-plan', 'terraform-dev-normal-apply',
                                 'mypage-foundation-plan', 'mypage-foundation-apply'),
    'youtube-study-space': ('terraform-prod-normal-plan', 'terraform-prod-normal-apply',
                            'mypage-foundation-plan', 'mypage-foundation-apply'),
}


def load_spec_module():
    path = ROOT / '.github/scripts/terraform_private_inputs.py'
    spec = importlib.util.spec_from_file_location('terraform_private_inputs', path)
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


inputs = load_spec_module()


def need(value):
    if not value:
        raise ValueError('private input bootstrap rejected')


def mypage_condition(target, delegated):
    env = {'PATH': os.environ.get('PATH', os.defpath), 'MYPAGE_TARGET': target, 'PYTHONDONTWRITEBYTECODE': '1'}
    args = [sys.executable, '-I', str(ROOT / 'infra/mypage-platform/scripts/foundation_contract.py'), 'input-reader-condition']
    result = subprocess.run(args + (['--delegated'] if delegated else []), env=env, capture_output=True, text=True, timeout=60)
    need(result.returncode == 0)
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


def desired_condition(target, actual, mode):
    need(mode in MODES)
    values = conditions(target)
    if mode != 'keep':
        need(mode in values)
        return values[mode]
    for value in values.values():
        if actual == value:
            return value
    # 未作成ならオーナーだけ。予定外の既存値は、委任を黙って足し引きしないよう停止する。
    need(actual is None)
    return values['owner-only']


def run(args):
    result = subprocess.run(args, capture_output=True, text=True, timeout=120)
    if result.returncode:
        if 'NOT_FOUND' in result.stderr or 'not found' in result.stderr.lower():
            return None
        raise RuntimeError('bootstrap command failed')
    return json.loads(result.stdout) if result.stdout.strip() else {}


def gcloud(project, *args):
    scope = [] if args[:3] == ('iam', 'roles', 'describe') and args[3].startswith('roles/') else ['--project=' + project]
    return run(['gcloud', *args, *scope, '--format=json', '--quiet'])


def check_secret_policy(policy, members):
    """Secret の IAM は、この対象の accessor 主体の ACCESSOR だけ（条件なし）。それ以外があれば停止する。"""
    need(type(policy) is dict and type(policy.get('bindings', [])) is list)
    actual = set()
    for binding in policy.get('bindings', []):
        need(type(binding) is dict and 'condition' not in binding and binding.get('role') == ACCESSOR)
        need(type(binding.get('members')) is list)
        actual.update(binding['members'])
    need(actual == set(members))


def readers_without_access(project, policy, describe):
    """既存の Terraform・image build の SA に、本文を読む権限を持つプロジェクトの付与がないこと。"""
    names = {'serviceAccount:' + name + '@' + project + '.iam.gserviceaccount.com' for name in FORBIDDEN_READERS[project]}
    for binding in policy.get('bindings', []):
        if not names & set(binding.get('members', [])):
            continue
        permissions = describe(binding['role']).get('includedPermissions', [])
        need('secretmanager.versions.access' not in permissions)


def provider_matches(details, condition):
    return (type(details) is dict and details.get('state') == 'ACTIVE' and details.get('disabled', False) is False
            and details.get('oidc', {}).get('issuerUri') == ISSUER
            and details.get('attributeMapping') == inputs.MAPPING
            and details.get('attributeCondition') == condition)


def bootstrap(target, *, apply=False, mode='keep'):
    spec = inputs.TARGETS[target]
    project, pool = spec['project'], spec['pool']
    described = gcloud(project, 'projects', 'describe', project)
    need(described and described.get('projectId') == project and str(described.get('projectNumber')) == spec['project_number']
         and described.get('lifecycleState') == 'ACTIVE')
    enabled = {item.get('config', {}).get('name') for item in gcloud(project, 'services', 'list', '--enabled') or []}
    for service in SERVICES:
        if service not in enabled:
            need(apply)
            gcloud(project, 'services', 'enable', service)
    location = ('--workload-identity-pool=' + pool, '--location=global')
    if gcloud(project, 'iam', 'workload-identity-pools', 'describe', pool, '--location=global') is None:
        need(apply)
        gcloud(project, 'iam', 'workload-identity-pools', 'create', pool, '--location=global',
               '--display-name=Terraform private inputs (' + target + ')')
    existing = gcloud(project, 'iam', 'workload-identity-pools', 'providers', 'describe', inputs.PROVIDER, *location)
    condition = desired_condition(target, existing.get('attributeCondition') if existing else None, mode)
    if not provider_matches(existing, condition):
        need(apply)
        mapping = ','.join(key + '=' + value for key, value in inputs.MAPPING.items())
        gcloud(project, 'iam', 'workload-identity-pools', 'providers', 'update-oidc' if existing else 'create-oidc',
               inputs.PROVIDER, *location, '--issuer-uri=' + ISSUER, '--attribute-mapping=' + mapping,
               '--attribute-condition=' + condition)
        existing = gcloud(project, 'iam', 'workload-identity-pools', 'providers', 'describe', inputs.PROVIDER, *location)
    need(provider_matches(existing, condition) and existing.get('name') == inputs.provider(spec))
    missing = []
    for name, item in sorted(spec['inputs'].items()):
        members = inputs.accessors(spec, name)
        if gcloud(project, 'secrets', 'describe', item['secret']) is None:
            need(apply)
            gcloud(project, 'secrets', 'create', item['secret'], '--replication-policy=automatic')
        policy = gcloud(project, 'secrets', 'get-iam-policy', item['secret']) or {}
        current = {member for binding in policy.get('bindings', []) if binding.get('role') == ACCESSOR
                   and 'condition' not in binding for member in binding.get('members', [])}
        for member in members:
            if member not in current:
                need(apply)
                gcloud(project, 'secrets', 'add-iam-policy-binding', item['secret'], '--member=' + member,
                       '--role=' + ACCESSOR, '--condition=None')
        check_secret_policy(gcloud(project, 'secrets', 'get-iam-policy', item['secret']) or {}, members)
        if item['version'] is not None:
            version = gcloud(project, 'secrets', 'versions', 'describe', item['version'], '--secret=' + item['secret'])
            if not version or version.get('state') != 'ENABLED':
                missing.append(name)
    readers_without_access(project, gcloud(project, 'projects', 'get-iam-policy', project),
                           lambda role: gcloud(project, 'iam', 'roles', 'describe', role) or {})
    mode_name = next(key for key, value in conditions(target).items() if value == condition)
    if missing:
        # 版はオーナーが手順書のとおり追加する。この段階では取得元を secret-manager に切り替えない。
        print('PRIVATE_INPUTS_BOOTSTRAP: PENDING; target=' + target + '; delegation=' + mode_name +
              '; pinned versions not enabled for: ' + ','.join(missing))
        return 2
    print('PRIVATE_INPUTS_BOOTSTRAP: PASS; target=' + target + '; delegation=' + mode_name +
          '; provider, accessors and pinned versions verified; no payload read')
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
    except Exception:
        print('PRIVATE_INPUTS_BOOTSTRAP: STOP; operator authentication, unexpected IAM or readback failed', file=sys.stderr)
        return 1


if __name__ == '__main__':
    raise SystemExit(main())
