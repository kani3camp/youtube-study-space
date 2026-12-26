"""ソースを固定して、対象環境(MYPAGE_TARGET。既定はDEV)のCloud Run(mypage-api)のコンテナイメージだけを入れ替える。

目的: バックエンド配備で、イメージ以外の設定が勝手に変わったり、競合する別の更新を上書きしたりする事故を防ぎ、配備前後の記録を残す。
使われる場面: MyPage Backend Release ワークフロー(.github/workflows/mypage-backend-authenticated.yml)の context と deploy の各ステップ。
失敗したとき: 配備が中断される。自動の再試行・巻き戻しはせず、記録を見て手で判断する。
なくした場合: mypage-backend-authenticated.yml の配備が動かなくなる。

補足: 秘密値の取得・IAM書き込み・Stateアクセスは行わない。
"""
from copy import deepcopy
import json
import os
from pathlib import Path
import re
import subprocess
import sys
import time

import foundation_contract as c
import hosting_release as hosting
import read_metrics_live as live
import read_metrics_v1 as v1
import runtime_contract as runtime

ROOT = Path(__file__).resolve().parents[3]
REGISTRY = ('https://artifactregistry.googleapis.com/v1/projects/' + c.PROJECT +
            '/locations/' + c.REGION + '/repositories/mypage/packages/mypage-api')

# 前の版へ戻すときに、その版のソースが持っていなければならない書式。
# (エラー名, ファイル, コード上の目印) の組で、すべてを満たす版だけを選べる。
# - login-format: ログイン状態を、連携ごとの世代と照合する。
# - support-format: 依頼の本人確認の記録を、受付に保存する。
# コミットの祖先関係では判定しない。同じ変更が dev と main に別のコミットとして入るため。
# 目印は書式を実際に使う文を選ぶ。名前を変えると、変えた後の版への復旧が上のエラー名で止まるので、
# ここも同じ PR で直す(変更前の版へも戻せるようにするかを、そのときに決める)。
ROLLBACK_FLOOR = (
    ('backend-rollback-login-format', 'system/core/mypage/firebase_boundary.go',
     'generation, ok := token.Claims[myPageLinkGenerationClaim].(string)'),
    ('backend-rollback-login-format', 'system/core/mypage/auth.go',
     'if !validOpaque(generation) || account.LinkGeneration != generation {'),
    ('backend-rollback-login-format', 'system/core/mypage/http.go',
     'if err := checkLinkGeneration(account, binding.LinkGeneration); err != nil {'),
    ('backend-rollback-support-format', 'system/core/mypage/support.go',
     'DeleteVerification *supportDeleteVerification'),
    ('backend-rollback-support-format', 'system/core/mypage/support_auth_store.go',
     'next.DeleteVerification = verification'),
)
GIT_TIMEOUT_SECONDS = 60
GO_COMMENT_OR_LITERAL = re.compile(
    r'//[^\n]*|/\*.*?\*/|`[^`]*`|"(?:\\.|[^"\\\n])*"|\'(?:\\.|[^\'\\\n])*\'', re.DOTALL)


CALLER = c.IMAGE_COMPONENTS['api']['caller']
if CALLER != c.RELEASES['backend']['caller']:
    raise ValueError('backend-caller')


def context(env):
    hosting.context(env | {'MYPAGE_HOSTING_EXPECTED_SHA': env.get('MYPAGE_BACKEND_EXPECTED_SHA', '')},
                    component='backend')
    c.need(not any(env.get(key) for key in ('AWS_ACCESS_KEY_ID', 'AWS_SECRET_ACCESS_KEY',
                                          'AWS_SESSION_TOKEN')), 'backend-no-state-credentials')
    digest = env.get('MYPAGE_BACKEND_IMAGE_DIGEST', '')
    source = env.get('MYPAGE_BACKEND_IMAGE_SOURCE_SHA', '')
    c.need(bool(digest) == bool(source), 'backend-image-pair')
    if digest:
        c.need(type(digest) is str and re.fullmatch(
            re.escape(runtime.REPOSITORY) + r'@sha256:[a-f0-9]{64}', digest),
            'backend-release-digest')
        c.need(type(source) is str and re.fullmatch(r'[a-f0-9]{40}', source),
               'backend-release-source')

def declaration(env, token=None):
    """Resolve a verified registry tag; never read or update a per-release JSON file."""
    source = env.get('MYPAGE_BACKEND_IMAGE_SOURCE_SHA') or env['GITHUB_SHA']
    digest = env.get('MYPAGE_BACKEND_IMAGE_DIGEST', '')
    if not digest and token:
        tag = registry_tag(token, source)
        version = tag.get('version', '')
        prefix = REGISTRY.removeprefix('https://artifactregistry.googleapis.com/v1/') + '/versions/'
        c.need(version.startswith(prefix + 'sha256:') and
               re.fullmatch(r'[a-f0-9]{64}', version.removeprefix(prefix + 'sha256:')),
               'backend-tag-digest')
        digest = runtime.REPOSITORY + '@' + version.removeprefix(prefix)
    if digest:
        c.need(re.fullmatch(re.escape(runtime.REPOSITORY) + r'@sha256:[a-f0-9]{64}', digest),
               'backend-release-digest')
    return {'image_digest': digest, 'image_source_sha': source,
            'hosting_backend_host': hosting.BACKEND_HOST}

def publish_target(env):
    """Expose the source-defined auth target to the workflow; never derived from inputs."""
    output = env.get('GITHUB_OUTPUT')
    if output:
        with open(output, 'a', encoding='utf-8') as stream:
            stream.writelines(key + '=' + value + '\n' for key, value in c.auth_outputs(env, 'backend').items())


def receipt(env):
    """Independently re-read this run's record before it is preserved as verified."""
    record = json.loads(Path(env['RECORD']).read_bytes())
    c.need(record.get('schemaVersion') == 4 and record.get('sourceSHA') == env['GITHUB_SHA'] and
           record.get('environment') == c.ENVIRONMENT and
           record.get('publishStatus') in ('confirmed', 'unchanged') and
           record.get('publicReadback') == 'passed', 'backend-receipt')
    c.need(type(record.get('imageDigest')) is str and
           re.fullmatch(re.escape(runtime.REPOSITORY) + r'@sha256:[a-f0-9]{64}', record['imageDigest']),
           'backend-receipt-image')
    c.need(not any(key.startswith('maintenanceJob') for key in record), 'backend-receipt-scope')


def source_git(*args):
    """手元の履歴だけを読む。取り寄せはしない。"""
    try:
        result = subprocess.run(['git', *args], cwd=ROOT, stdout=subprocess.PIPE,
                                stderr=subprocess.DEVNULL, timeout=GIT_TIMEOUT_SECONDS)
    except (OSError, subprocess.SubprocessError):
        raise ValueError('backend-rollback-git') from None
    return result.returncode, result.stdout


def go_code(data):
    """コメントと文字列の中身を除き、空白をそろえた Go のコードを返す。"""
    text = GO_COMMENT_OR_LITERAL.sub(
        lambda match: ' ' if match[0].startswith('/') else '""', data.decode('utf-8', 'replace'))
    return ' '.join(text.split())


def verify_rollback_source(source, head):
    """実行 ref の履歴にあり、今の記録の書式を扱える版だけを通す。確かめられなければ止める。"""
    # 履歴が途中で切れていると祖先かどうかを判定できない。checkout の fetch-depth: 0 が前提で、
    # ここで --depth 付きの fetch をすると、その前提を自分で壊す。
    code, shallow = source_git('rev-parse', '--is-shallow-repository')
    c.need(code == 0 and shallow.strip() == b'false', 'backend-rollback-history')
    code, _ = source_git('cat-file', '-e', source + '^{commit}')
    c.need(code == 0, 'backend-rollback-source-missing')
    code, _ = source_git('merge-base', '--is-ancestor', source, head)
    c.need(code in (0, 1), 'backend-rollback-history')
    c.need(code == 0, 'backend-rollback-not-ancestor')
    for label, path, marker in ROLLBACK_FLOOR:
        code, data = source_git('cat-file', 'blob', source + ':' + path)
        c.need(code == 0 and marker in go_code(data), label)


def verify_source(env, value):
    hosting.verify_head(env)
    source = value['image_source_sha']
    if source != env['GITHUB_SHA']:
        # An operator-approved rollback must use an immutable tag from an
        # ancestor commit, never an arbitrary image from another branch.
        verify_rollback_source(source, env['GITHUB_SHA'])


def registry_tag(token, source):
    import urllib.request
    request = urllib.request.Request(REGISTRY + '/tags/' + source,
                                     headers={'Authorization': 'Bearer ' + token})
    with urllib.request.build_opener(live.NoRedirect()).open(request, timeout=30) as response:
        data = response.read(65537)
    c.need(len(data) <= 65536, 'backend-registry-size')
    return json.loads(data)


def registry(token, value):
    tag = registry_tag(token, value['image_source_sha'])
    c.need(tag.get('version') == REGISTRY.removeprefix('https://artifactregistry.googleapis.com/v1/') +
           '/versions/' + value['image_digest'].split('@')[1], 'backend-source-digest')

def baseline(service, value, *, target=False):
    revision = live.ready(service)
    c.need(service.get('uri') == 'https://' + value['hosting_backend_host'], 'backend-uri')
    container = runtime.one(service['template'].get('containers'), 'backend-container')
    image = container.get('image')
    c.need(type(image) is str and re.fullmatch(
        re.escape(runtime.REPOSITORY) + r'@sha256:[a-f0-9]{64}', image),
        'backend-serving-image')
    if target:
        c.need(image == value['image_digest'], 'backend-target-image')
    entries = container.get('env', [])
    c.need(type(entries) is list and all(type(x) is dict and type(x.get('name')) is str for x in entries)
           and len({x['name'] for x in entries}) == len(entries), 'backend-env')
    values = {x['name']: x.get('value') for x in entries}
    c.need(values.get('MYPAGE_PROJECT_NUMBER') == c.PROJECT_NUMBER, 'backend-project-number')
    c.need(values.get('MYPAGE_ENVIRONMENT') == c.ENVIRONMENT and
           values.get('GOOGLE_CLOUD_PROJECT') == c.PROJECT and
           values.get('MYPAGE_PUBLIC_ORIGIN') == hosting.ORIGIN and
           values.get('MYPAGE_HOSTING_BACKEND_HOST') == value['hosting_backend_host'] and
           values.get('MYPAGE_READ_METRICS') in (None, 'false'), 'backend-runtime-boundary')
    c.need(service['template'].get('serviceAccount') == c.EMAIL and
           service['template'].get('scaling', {}).get('maxInstanceCount') == c.MAX_INSTANCES and
           service['template'].get('scaling', {}).get('minInstanceCount', 0) == 0,
           'backend-runtime-boundary')
    c.need(service.get('scaling', {}).get('maxInstanceCount', c.MAX_INSTANCES) == c.MAX_INSTANCES and
           service.get('scaling', {}).get('minInstanceCount', 0) == 0, 'backend-service-scaling')
    traffic = runtime.one(service.get('traffic'), 'backend-traffic')
    c.need(traffic == {'type': 'TRAFFIC_TARGET_ALLOCATION_TYPE_LATEST', 'percent': 100},
           'backend-traffic')
    return revision, values.get('MYPAGE_PROJECT_NUMBER')

def payload(original, before, value):
    _, number = baseline(before, value)
    v1.identity(original, before | {'projectNumber': number})
    result = deepcopy(original)
    result.pop('status', None)
    template = result['spec']['template']
    c.need(not template.get('metadata', {}).get('name'), 'backend-fixed-revision')
    container = runtime.one(template['spec'].get('containers'), 'backend-v1-container')
    current = runtime.one(before['template'].get('containers'), 'backend-v2-container').get('image')
    c.need(container.get('image') == current, 'backend-v1-image')
    c.need(current != value['image_digest'], 'backend-already-serving')
    container['image'] = value['image_digest']
    return result

def validate_result(after, before, value):
    c.need(baseline(after, value, target=True)[0] != baseline(before, value)[0], 'backend-new-revision')
    c.need(after['uid'] == before['uid'] and int(after['generation']) == int(before['generation']) + 1
           and after['etag'] != before['etag'] and
           c.registry_timestamp(after['updateTime']) > c.registry_timestamp(before['updateTime']),
           'backend-result-generation')
    expected = deepcopy(before)
    expected['template']['containers'][0]['image'] = value['image_digest']
    c.need(live.api_configuration(after) == live.api_configuration(expected), 'backend-result-config')


def public_get(url):
    # リダイレクトを追わず、アプリケーションデータを保持せず、実認証情報を使わない。
    import urllib.error
    import urllib.request
    c.need(url in (hosting.ORIGIN + '/api/mypage',
                   'https://' + hosting.BACKEND_HOST + '/api/mypage'), 'backend-smoke-url')
    try:
        with urllib.request.build_opener(live.NoRedirect()).open(url, timeout=30) as response:
            return response.status, response.headers, response.read(65537)
    except urllib.error.HTTPError as error:
        return error.code, error.headers, error.read(65537)


def smoke():
    # 直接URLはApp Checkより前のHost検証で拒否される。両方のアプリケーション拒否を確認する。
    # 上流から返る任意の400/403だけでは証拠にならない。
    for url, wanted_status, wanted_code in (
        (hosting.ORIGIN + '/api/mypage', 403, 'APP_CHECK_REQUIRED'),
        ('https://' + hosting.BACKEND_HOST + '/api/mypage', 400, 'INVALID_REQUEST'),
    ):
        status, headers, data = public_get(url)
        c.need(len(data) <= 65536 and status == wanted_status and
               json.loads(data).get('error', {}).get('code') == wanted_code and
               'no-store' in {part.strip().lower() for part in headers.get('Cache-Control', '').split(',')},
               'backend-anonymous-smoke')
    for route in ('/', '/mypage'):
        status, _, data = hosting.http(hosting.ORIGIN + route)
        c.need(status == 200 and b'<html' in data.lower(), 'backend-hosting-smoke')


def deploy(env):
    context(env)
    token = env['MYPAGE_BACKEND_ACCESS_TOKEN']
    value = declaration(env, token)
    verify_source(env, value)
    registry(token, value)
    before = live.request(token, live.SERVICE_URL)
    current_image = runtime.one(before['template'].get('containers'), 'backend-container').get('image')
    unchanged = current_image == value['image_digest']
    previous, number = baseline(before, value, target=unchanged)
    hosting_before = hosting.current(token)
    # 配備後の疎通確認はHosting経由の配信を前提とする。未公開のサイトでは書き込み前に停止する。
    c.need(hosting_before is not None, 'backend-hosting-unpublished')
    c.need(live.request(token, live.SERVICE_URL) == before, 'backend-moved')
    hosting.verify_head(env)
    c.need(hosting.current(token) == hosting_before, 'backend-hosting-moved')
    # The maintenance Job is a separate deploy unit (Deploy Maintenance Operator);
    # this release never reads or updates it.
    record = {'schemaVersion': 4, 'environment': c.ENVIRONMENT, 'sourceSHA': env['GITHUB_SHA'],
              'workflowRun': 'https://github.com/' + c.REPOSITORY + '/actions/runs/' + env['GITHUB_RUN_ID'],
              'imageSourceSHA': value['image_source_sha'], 'imageDigest': value['image_digest'],
              'previousImageDigest': current_image, 'previousRevision': previous,
              'hostingRelease': hosting_before['name'], 'hostingVersion': hosting_before['version']['name'],
              'backendRevision': None, 'publishStatus': 'unknown', 'publicReadback': 'pending',
              'authenticatedE2E': 'unverified'}
    path = Path(env['RUNNER_TEMP']) / 'mypage-backend-release-record.json'

    def save():
        path.write_bytes(c.canonical(record))

    save()  # Persist recovery references before the Cloud Run Service mutates.
    after = before
    if unchanged:
        record.update(backendRevision=previous, publishStatus='unchanged')
        save()
    else:
        original = v1.request(token)
        wanted = payload(original, before, value)
        c.need(live.request(token, live.SERVICE_URL) == before, 'backend-moved')
        result = v1.request(token, wanted)  # Original resourceVersion; no retry.
        c.need(result.get('metadata', {}).get('uid') == before['uid'] and
               str(result['metadata'].get('generation')) == str(int(before['generation']) + 1),
               'backend-update-response')
        record['publishStatus'] = 'accepted'
        save()
        deadline = time.monotonic() + 300
        while True:
            after = live.request(token, live.SERVICE_URL)
            if not after.get('reconciling', False):
                validate_result(after, before, value)
                break
            c.need(time.monotonic() < deadline, 'backend-ready-timeout')
            time.sleep(2)
        final_v1 = v1.request(token)
        c.need(v1.configuration(final_v1) == v1.configuration(wanted), 'backend-v1-result-config')
        v1.identity(final_v1, after | {'projectNumber': number})
        record.update(backendRevision=live.ready(after), publishStatus='confirmed')
        save()

    smoke()
    c.need(live.request(token, live.SERVICE_URL) == after, 'backend-superseded')
    c.need(hosting.current(token) == hosting_before, 'backend-hosting-moved')
    hosting.verify_head(env)
    record['publicReadback'] = 'passed'
    save()
    print(c.ENVIRONMENT + ' Backend Service serves the verified immutable image; maintenance Job and Terraform untouched.')


def main():
    os.umask(0o077)
    try:
        c.need(sys.argv[1:] in (['context'], ['deploy'], ['receipt']), 'backend-command')
        if sys.argv[1] == 'context':
            context(os.environ)
            declaration(os.environ)
            publish_target(os.environ)
        elif sys.argv[1] == 'receipt':
            receipt(os.environ)
        else:
            deploy(os.environ)
        return 0
    except Exception as error:
        label = str(error) if type(error) in (ValueError, c.ContractError) and re.fullmatch('[a-z0-9-]+', str(error)) else 'execution'
        print('::error::' + c.ENVIRONMENT + ' Backend STOP: ' + label + '. No automatic retry or rollback.', file=sys.stderr)
        return 1


if __name__ == '__main__':
    sys.exit(main())
