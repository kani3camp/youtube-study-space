#!/usr/bin/env python3
"""Terraform の非公開入力を、認証付き job の中で取得して runner の非公開ディレクトリへ置く。

目的: Core の managed inputs（`plan_integrity_key` を含む）と、MyPage の Plan 照合鍵・実行設定を、GitHub
Environment の Secret ではなく Google Secret Manager に置き、信頼条件を満たす job だけが読めるようにする。
GitHub Environment には認証開始用の公開可能な識別情報だけを残す。
使われる場面: gcp-terraform-authenticated.yml と mypage-foundation-authenticated.yml の Plan / Apply job が、
認証前の検査（各対象の preflight / stage）の後、Terraform 用の AWS / GCP 認証より前に呼ぶ。取得した値の検証は
各対象の実行器（terraform_normal_ops.py / foundation_ops.py）が `read_staged` で読んで行う。

- 対象（`TARGETS`）ごとに、取得元（`source`）を明示する。`secret-manager` は専用 WIF pool の主体
  （`principal://.../subject/<repository_id>:<Environment>:<event>`）が、Secret 単位の accessor で、ここに固定した
  数値版だけを読む。`github-environment` は移行期間だけの旧経路で、オーナーの `terraform.yml` からだけ使える。
  旧経路への自動切替（fallback）はしない。取得元を変えるのはレビュー済みのこのファイルの変更だけ。
- Plan と Apply は同じ SHA のこのファイルを読むので、同じ数値版を使う。版の更新もこのファイルの変更で行う。
- 取得した値・アクセストークン・OIDC トークンは標準出力・job 出力・ログ・artifact に出さない。値は 0700 の
  非公開ディレクトリ内の 0600 のファイル 1 つだけに書き、各 job の cleanup が always で消す。トークンはメモリだけ。
- 失敗は固定の段階名だけを出して停止する。旧経路や空値には切り替えない。
- `-I` で実行するため、標準ライブラリだけを使う。
"""
from __future__ import annotations

import base64
import json
import os
from pathlib import Path
import re
import stat
import sys
import urllib.error
import urllib.parse
import urllib.request

REPOSITORY = 'kani3camp/youtube-study-space'
REPOSITORY_ID = '340900071'
OWNER_ID = '54093651'
WORKFLOWS = REPOSITORY + '/.github/workflows/'
# 旧経路（GitHub Environment Secret）を使ってよい唯一の caller。DEV 専用入口（terraform-dev.yml）などは使えない。
LEGACY_CALLER = 'terraform.yml'
FORMAT = 'terraform-private-inputs-v1'
MANIFEST = 'private-inputs.json'
SECRET_MANAGER = 'secret-manager'
GITHUB_ENVIRONMENT = 'github-environment'
SOURCES = (SECRET_MANAGER, GITHUB_ENVIRONMENT)
PROVIDER = 'github-actions'
# Secret Manager の payload 上限。Core の wire（48 KiB）もこの内側。
MAX_PAYLOAD = 64 * 1024
DISPATCH = 'workflow_dispatch'
PULL_REQUEST = 'pull_request'

DEV = {'project': 'test-youtube-study-space', 'project_number': '48101442817'}
PROD = {'project': 'youtube-study-space', 'project_number': '906336399194'}

# 対象ごとの固定値。`version` は Secret の数値版（`latest` は使わない）。`None` は「意図的に未設定」で、
# `optional` の入力（MyPage の初回基盤構築の実行設定）だけに許す。`events` はその入力を読めるイベント。
# `legacy` は旧経路で値を受け取る環境変数名（workflow が GitHub Environment Secret から渡す）。
# `sources` はその入力を持つ取得元（省略時は両方）。Core の Plan 照合鍵は Secret Manager では managed inputs と
# 別の Secret に置き、PR の主体には付与しない（PR Plan は照合鍵を使わない）。旧経路では従来どおり wire の中にある。
# 削除条件: 4 対象すべてが `secret-manager` になり旧 Environment Secret を撤去したら、`github-environment`
# と `legacy`・workflow の旧経路 step・reusable の旧 Secret 宣言を消す（infra/gcp/docs/terraform-private-inputs.md）。
TARGETS = {
    'core-dev': DEV | {
        'pool': 'core-tf-inputs', 'reusable': 'gcp-terraform-authenticated.yml',
        'environments': {'plan': 'terraform-dev-plan', 'apply': 'terraform-dev-apply'},
        'source': GITHUB_ENVIRONMENT,
        'inputs': {
            'normal_inputs': {'secret': 'terraform-core-normal-inputs', 'version': '1',
                              'events': (DISPATCH, PULL_REQUEST), 'legacy': 'LEGACY_NORMAL_INPUTS'},
            # Secret Manager では wire から鍵を除き、鍵だけを別の Secret にする。PR Plan は commitment を作らないので読まない。
            'plan_integrity_key': {'secret': 'terraform-core-plan-integrity-key', 'version': '1',
                                   'events': (DISPATCH,), 'sources': (SECRET_MANAGER,)},
        },
    },
    'core-prod': PROD | {
        'pool': 'core-tf-inputs', 'reusable': 'gcp-terraform-authenticated.yml',
        'environments': {'plan': 'terraform-prod-plan', 'apply': 'terraform-prod-apply'},
        'source': GITHUB_ENVIRONMENT,
        'inputs': {
            'normal_inputs': {'secret': 'terraform-core-normal-inputs', 'version': '1',
                              'events': (DISPATCH,), 'legacy': 'LEGACY_NORMAL_INPUTS'},
            # Secret Manager では wire から鍵を除き、鍵だけを別の Secret にする。PR Plan は commitment を作らないので読まない。
            'plan_integrity_key': {'secret': 'terraform-core-plan-integrity-key', 'version': '1',
                                   'events': (DISPATCH,), 'sources': (SECRET_MANAGER,)},
        },
    },
    'mypage-dev': DEV | {
        'pool': 'mypage-tf-inputs', 'reusable': 'mypage-foundation-authenticated.yml',
        'environments': {'plan': 'mypage-dev-plan', 'apply': 'mypage-dev-apply'},
        'source': GITHUB_ENVIRONMENT,
        'inputs': {
            # PR Plan は commitment を作らないので、照合鍵を読まない。
            'plan_hmac_key': {'secret': 'terraform-mypage-plan-hmac-key', 'version': '1',
                              'events': (DISPATCH,), 'legacy': 'LEGACY_PLAN_HMAC_KEY'},
            'runtime_settings': {'secret': 'terraform-mypage-runtime-settings', 'version': '1', 'optional': True,
                                 'events': (DISPATCH, PULL_REQUEST), 'legacy': 'LEGACY_RUNTIME_SETTINGS'},
        },
    },
    'mypage-prod': PROD | {
        'pool': 'mypage-tf-inputs', 'reusable': 'mypage-foundation-authenticated.yml',
        'environments': {'plan': 'mypage-prod-plan', 'apply': 'mypage-prod-apply'},
        'source': GITHUB_ENVIRONMENT,
        'inputs': {
            'plan_hmac_key': {'secret': 'terraform-mypage-plan-hmac-key', 'version': '1',
                              'events': (DISPATCH,), 'legacy': 'LEGACY_PLAN_HMAC_KEY'},
            'runtime_settings': {'secret': 'terraform-mypage-runtime-settings', 'version': '1', 'optional': True,
                                 'events': (DISPATCH,), 'legacy': 'LEGACY_RUNTIME_SETTINGS'},
        },
    },
}
PHASES = frozenset({'context', 'directory', 'oidc', 'claims', 'exchange', 'access', 'payload', 'write', 'legacy',
                    'source', 'manifest'})


class Stop(Exception):
    """固定の段階名だけを持つ。拒否した値・応答・例外の本文は持たない。"""

    def __init__(self, phase):
        if phase not in PHASES:
            phase = 'context'
        self.phase = phase
        super().__init__(phase)


def need(condition, phase):
    if not condition:
        raise Stop(phase)


def target_spec(name):
    need(type(name) is str and name in TARGETS, 'context')
    return TARGETS[name]


def provider(spec):
    return ('projects/' + spec['project_number'] + '/locations/global/workloadIdentityPools/' + spec['pool'] +
            '/providers/' + PROVIDER)


def subject(spec, role, event):
    return REPOSITORY_ID + ':' + spec['environments'][role] + ':' + event


def principal(spec, role, event):
    """Secret の accessor に付与する唯一の形。pool の広い principalSet は使わない。"""
    return ('principal://iam.googleapis.com/projects/' + spec['project_number'] + '/locations/global/workloadIdentityPools/' +
            spec['pool'] + '/subject/' + subject(spec, role, event))


def wanted(spec, source, event):
    """取得元 `source` で、イベント `event` の job が読む入力名（固定値だけから決まる）。"""
    return sorted(key for key, item in spec['inputs'].items()
                  if event in item['events'] and source in item.get('sources', SOURCES))


def secret_inputs(spec):
    """Secret Manager に置く入力名（読取主体の準備と読み戻しの対象）。"""
    return sorted(key for key, item in spec['inputs'].items() if SECRET_MANAGER in item.get('sources', SOURCES))


def accessors(spec, name):
    """入力 `name` の Secret に付与する accessor の主体（Plan / Apply × 許可イベント）。PR は Plan だけ。"""
    item = spec['inputs'][name]
    members = []
    for role in ('plan', 'apply'):
        for event in item['events']:
            if event == PULL_REQUEST and role != 'plan':
                continue
            members.append(principal(spec, role, event))
    return sorted(members)


MAPPING = {'google.subject': "assertion.repository_id + ':' + assertion.environment + ':' + assertion.event_name"}


def crc32c(data):
    # Castagnoli（反転多項式 0x82F63B78）。Secret Manager の dataCrc32c と照合する。
    crc = 0xFFFFFFFF
    for byte in data:
        crc ^= byte
        for _ in range(8):
            crc = (crc >> 1) ^ (0x82F63B78 if crc & 1 else 0)
    return crc ^ 0xFFFFFFFF


def context(env):
    """認証前の公開情報の検査。actor / ref / SHA / caller の詳細な照合は各対象の preflight が先に済ませている。"""
    spec = target_spec(env.get('PRIVATE_INPUTS_TARGET'))
    role = env.get('PRIVATE_INPUTS_ROLE')
    need(role in ('plan', 'apply'), 'context')
    exact = {'GITHUB_REPOSITORY': REPOSITORY, 'GITHUB_REPOSITORY_ID': REPOSITORY_ID,
             'GITHUB_REPOSITORY_OWNER_ID': OWNER_ID}
    need(all(env.get(key) == value for key, value in exact.items()), 'context')
    event = env.get('GITHUB_EVENT_NAME')
    need(event in (DISPATCH, PULL_REQUEST) and (event == DISPATCH or role == 'plan'), 'context')
    need(event == DISPATCH or spec['project'] == DEV['project'], 'context')
    need(re.fullmatch(r'[0-9a-f]{40}', env.get('GITHUB_SHA', '')) is not None, 'context')
    return spec, role, event


def private_directory(env, raw):
    """各対象の preflight / stage が作った 0700 のディレクトリ（RUNNER_TEMP の直下）だけを受け付ける。"""
    need(type(raw) is str and raw.startswith('/'), 'directory')
    runner_temp = Path(env.get('RUNNER_TEMP', '')).resolve()
    path = Path(raw)
    need(str(runner_temp) != '/' and not path.is_symlink() and path.resolve().parent == runner_temp, 'directory')
    info = path.lstat()
    need(stat.S_ISDIR(info.st_mode) and info.st_uid == os.geteuid() and info.st_mode & 0o777 == 0o700, 'directory')
    need(not (path / MANIFEST).exists() and not (path / MANIFEST).is_symlink(), 'directory')
    return path


def write_manifest(directory, value):
    raw = json.dumps(value, sort_keys=True, separators=(',', ':'), allow_nan=False).encode()
    try:
        fd = os.open(directory / MANIFEST, os.O_WRONLY | os.O_CREAT | os.O_EXCL | os.O_NOFOLLOW, 0o600)
    except OSError:
        raise Stop('write') from None
    with os.fdopen(fd, 'wb') as stream:
        stream.write(raw)
        stream.flush()
        os.fsync(stream.fileno())


def manifest(spec_name, role, event, source, values, versions):
    return {'format': FORMAT, 'target': spec_name, 'role': role, 'event': event, 'source': source,
            'versions': versions, 'values': values}


def http_json(request, phase):
    try:
        with urllib.request.urlopen(request, timeout=30) as response:
            raw = response.read(MAX_PAYLOAD * 2 + 4096)
    except urllib.error.HTTPError as error:
        try:
            error.close()
        except Exception:
            pass
        raise Stop(phase) from None
    except Exception:
        raise Stop(phase) from None
    try:
        value = json.loads(raw)
    except Exception:
        raise Stop(phase) from None
    need(type(value) is dict, phase)
    return value


def github_oidc(env, audience):
    url = env.get('ACTIONS_ID_TOKEN_REQUEST_URL', '')
    token = env.get('ACTIONS_ID_TOKEN_REQUEST_TOKEN', '')
    need(url.startswith('https://') and token, 'oidc')
    request = urllib.request.Request(url + '&audience=' + urllib.parse.quote(audience, safe=''),
                                     headers={'Authorization': 'Bearer ' + token})
    value = http_json(request, 'oidc').get('value')
    need(type(value) is str and value.count('.') == 2, 'oidc')
    return value


def claims_of(jwt):
    part = jwt.split('.')[1]
    try:
        value = json.loads(base64.urlsafe_b64decode(part + '=' * (-len(part) % 4)))
    except Exception:
        raise Stop('claims') from None
    need(type(value) is dict, 'claims')
    return value


def verify_claims(env, spec, role, event, claims, audience):
    """署名の検証と信頼条件は Google STS と WIF condition が行う。ここでは取り違えを交換前に止める。"""
    ref, sha = env.get('GITHUB_REF', ''), env['GITHUB_SHA']
    exact = {'aud': audience, 'iss': 'https://token.actions.githubusercontent.com',
             'repository_id': REPOSITORY_ID, 'repository_owner_id': OWNER_ID, 'repository': REPOSITORY,
             'environment': spec['environments'][role], 'event_name': event, 'ref': ref, 'sha': sha,
             'workflow_sha': sha, 'job_workflow_sha': sha,
             'job_workflow_ref': WORKFLOWS + spec['reusable'] + '@' + ref,
             'workflow_ref': env.get('GITHUB_WORKFLOW_REF'),
             'actor_id': env.get('GITHUB_ACTOR_ID'), 'run_id': env.get('GITHUB_RUN_ID'),
             'run_attempt': env.get('GITHUB_RUN_ATTEMPT')}
    need(all(type(value) is str and value and claims.get(key) == value for key, value in exact.items()), 'claims')


def exchange(spec, jwt):
    body = json.dumps({
        'grantType': 'urn:ietf:params:oauth:grant-type:token-exchange',
        'audience': '//iam.googleapis.com/' + provider(spec),
        'scope': 'https://www.googleapis.com/auth/cloud-platform',
        'requestedTokenType': 'urn:ietf:params:oauth:token-type:access_token',
        'subjectTokenType': 'urn:ietf:params:oauth:token-type:jwt',
        'subjectToken': jwt,
    }).encode()
    request = urllib.request.Request('https://sts.googleapis.com/v1/token', data=body, method='POST',
                                     headers={'Content-Type': 'application/json'})
    value = http_json(request, 'exchange')
    token = value.get('access_token')
    need(type(token) is str and token and value.get('token_type', 'Bearer').lower() == 'bearer', 'exchange')
    return token


def access(spec, item, token):
    """固定の数値版を 1 件だけ読む。`latest` や別の版・別の Secret への切替はしない。"""
    version = item['version']
    need(type(version) is str and re.fullmatch(r'[1-9][0-9]{0,9}', version) is not None, 'access')
    url = ('https://secretmanager.googleapis.com/v1/projects/' + spec['project'] + '/secrets/' + item['secret'] +
           '/versions/' + version + ':access')
    request = urllib.request.Request(url, headers={'Authorization': 'Bearer ' + token})
    value = http_json(request, 'access')
    expected = 'projects/' + spec['project_number'] + '/secrets/' + item['secret'] + '/versions/' + version
    need(value.get('name') == expected, 'payload')
    payload = value.get('payload')
    need(type(payload) is dict and type(payload.get('data')) is str, 'payload')
    try:
        data = base64.b64decode(payload['data'], validate=True)
        checksum = int(payload.get('dataCrc32c'))
    except Exception:
        raise Stop('payload') from None
    need(0 < len(data) <= MAX_PAYLOAD and crc32c(data) == checksum, 'payload')
    try:
        text = data.decode('utf-8')
    except UnicodeDecodeError:
        raise Stop('payload') from None
    return text


def fetch(env, raw_directory):
    spec, role, event = context(env)
    name = env['PRIVATE_INPUTS_TARGET']
    need(spec['source'] == SECRET_MANAGER, 'source')
    directory = private_directory(env, raw_directory)
    values, versions, token = {}, {}, None
    for key in wanted(spec, SECRET_MANAGER, event):
        item = spec['inputs'][key]
        if item['version'] is None:
            # 意図的な未設定は、このファイルで `optional` の入力に明示したときだけ。取得の失敗は未設定にしない。
            need(item.get('optional') is True, 'source')
            values[key], versions[key] = None, None
            continue
        if token is None:
            audience = 'https://iam.googleapis.com/' + provider(spec)
            jwt = github_oidc(env, audience)
            verify_claims(env, spec, role, event, claims_of(jwt), audience)
            token = exchange(spec, jwt)
            del jwt
        values[key], versions[key] = access(spec, item, token), item['version']
    token = None
    write_manifest(directory, manifest(name, role, event, SECRET_MANAGER, values, versions))
    print('PRIVATE_INPUTS: PASS; target=' + name + '; role=' + role + '; source=secret-manager; versions=' +
          json.dumps(versions, sort_keys=True))


def stage_legacy(env, raw_directory):
    """移行期間だけの旧経路。オーナーの terraform.yml からだけ、Environment Secret の値を置く。"""
    spec, role, event = context(env)
    name = env['PRIVATE_INPUTS_TARGET']
    need(spec['source'] == GITHUB_ENVIRONMENT, 'source')
    ref = env.get('GITHUB_REF', '')
    need(env.get('GITHUB_WORKFLOW_REF') == WORKFLOWS + LEGACY_CALLER + '@' + ref, 'legacy')
    need(env.get('GITHUB_ACTOR_ID') == OWNER_ID and env.get('GITHUB_ACTOR') == 'kani3camp', 'legacy')
    # このイベントで読まない入力（PR Plan の照合鍵など）の値が渡っていれば、workflow の受け渡しの誤りとして止める。
    # 使わない値でも step の環境に置かない（workflow は該当イベントで空を渡す）。
    keep = set(wanted(spec, GITHUB_ENVIRONMENT, event))
    for key, item in spec['inputs'].items():
        if 'legacy' in item and key not in keep:
            need(env.get(item['legacy'], '') == '', 'legacy')
    directory = private_directory(env, raw_directory)
    values = {}
    for key in wanted(spec, GITHUB_ENVIRONMENT, event):
        item = spec['inputs'][key]
        value = env.get(item['legacy'], '')
        need(type(value) is str and len(value.encode()) <= MAX_PAYLOAD, 'legacy')
        if value == '':
            # 旧経路の空値は、従来どおり optional の入力だけ「未設定」と読む。必須の入力は停止する。
            need(item.get('optional') is True, 'legacy')
            value = None
        values[key] = value
    write_manifest(directory, manifest(name, role, event, GITHUB_ENVIRONMENT, values, {}))
    print('PRIVATE_INPUTS: PASS; target=' + name + '; role=' + role + '; source=github-environment (legacy)')


def source(env):
    """取得元（公開情報）を job 出力へ。workflow はこの値で、どちらか一方の step だけを実行する。"""
    spec = target_spec(env.get('PRIVATE_INPUTS_TARGET'))
    need(spec['source'] in SOURCES, 'source')
    with open(env['GITHUB_OUTPUT'], 'a', encoding='utf-8') as output:
        output.write('source=' + spec['source'] + '\n')


def read_staged(directory, target, role, event):
    """各対象の実行器が呼ぶ。置かれた入力を返す（値は検証しない。検証は各実行器の責務）。

    返り値は入力名 → 文字列または None（明示的な未設定）。その event で読まない入力は含まない。
    """
    spec = target_spec(target)
    path = Path(directory) / MANIFEST
    need(not path.is_symlink() and path.is_file(), 'manifest')
    info = path.lstat()
    need(info.st_uid == os.geteuid() and info.st_mode & 0o777 == 0o600, 'manifest')
    try:
        value = json.loads(path.read_bytes())
    except Exception:
        raise Stop('manifest') from None
    need(type(value) is dict and set(value) == {'format', 'target', 'role', 'event', 'source', 'versions', 'values'},
         'manifest')
    need(value['format'] == FORMAT and value['target'] == target and value['role'] == role and value['event'] == event,
         'manifest')
    need(value['source'] == spec['source'], 'manifest')
    expected = set(wanted(spec, value['source'], event))
    values = value['values']
    need(type(values) is dict and set(values) == expected, 'manifest')
    for key, item in values.items():
        need(type(item) is str or (item is None and spec['inputs'][key].get('optional') is True), 'manifest')
    if value['source'] == SECRET_MANAGER:
        need(value['versions'] == {key: spec['inputs'][key]['version'] for key in expected}, 'manifest')
    return values


def main(argv, env):
    try:
        if argv[1:] == ['source']:
            source(env)
        elif len(argv) == 3 and argv[1] == 'fetch':
            fetch(env, argv[2])
        elif len(argv) == 3 and argv[1] == 'stage-legacy':
            stage_legacy(env, argv[2])
        else:
            raise Stop('context')
        return 0
    except Stop as error:
        print('PRIVATE_INPUTS: STOP; phase=' + error.phase + '; values and provider responses suppressed', file=sys.stderr)
        return 1
    except Exception:
        print('PRIVATE_INPUTS: STOP; phase=internal; values and provider responses suppressed', file=sys.stderr)
        return 1


if __name__ == '__main__':
    sys.exit(main(sys.argv, dict(os.environ)))
