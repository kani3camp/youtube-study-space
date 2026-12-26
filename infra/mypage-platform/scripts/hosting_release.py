"""MyPageのWebページ(静的ファイル)を対象環境(MYPAGE_TARGET。既定はDEV)のFirebase Hostingへ公開し、公開後に読み直して確かめる。

目的: 想定外のファイル(非公開ファイルやAPIを隠すもの)が公開される、設定が黙って変わる、公開が競合する、といった事故を防ぐ。
使われる場面: MyPage Hosting Release ワークフロー(.github/workflows/mypage-hosting-authenticated.yml)の context・build・deploy の各ステップ。CI Frontend の mypage-check でも、ビルド結果の一覧検査(inventory)だけが読み込まれる。
失敗したとき: Hosting配備が中断される。自動の再試行・巻き戻しはしない。CI Frontend では inventory の失敗でPRをマージできない。
なくした場合: DEV Hosting配備ワークフローが動かなくなり、CI Frontend のビルド成果物の検査も失われる。

補足: 非特権ビルド、制限付きREST公開、再読み取りを行う。Firebase CLI探索・SA鍵・Terraform/IAM書き込み・バックエンド更新・ランタイムの秘密値・変更の自動再試行・自動ロールバックは扱わない。
"""
from __future__ import annotations

import gzip
import hashlib
import json
import os
from pathlib import Path
import re
import shutil
import subprocess
import sys
import time
import urllib.error
import urllib.request
from urllib.parse import urljoin

import foundation_contract as c

ROOT = Path(__file__).resolve().parents[3]
TARGET = c.TARGET
ENVIRONMENT = c.ENVIRONMENT
PROJECT = c.PROJECT
SITE = c.CONFIG['hosting_site']
# DEVはソースの固定値を使う。本番のホスト名はService作成後にしか決まらないため、配備ワークフローが
# GitHub Environmentの変数で渡し、context()で形式を、配備時にServiceの`uri`との一致を検査する。
BACKEND_HOST = c.CONFIG['backend_host'] or os.environ.get('MYPAGE_HOSTING_BACKEND_HOST', '')
SITE_PATTERN = re.compile(r'[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?')
BACKEND_HOST_PATTERN = re.compile(r'mypage-api-[a-z0-9]+-[a-z0-9]{2,4}\.a\.run\.app')
ORIGIN = c.ORIGIN
REPOSITORY = c.REPOSITORY
REF = c.REF
WORKFLOWS = c.WORKFLOWS
CALLER = c.RELEASES['hosting']['caller']
# Release scripts that share this dispatcher/ref/run admission.
COMPONENTS = frozenset({'hosting', 'backend'})
API = 'https://firebasehosting.googleapis.com/v1beta1/'
RUN = 'https://run.googleapis.com/v2/projects/' + PROJECT + '/locations/' + c.REGION + '/services/mypage-api'
MAX_FILE = 4 * 1024 * 1024
MAX_TOTAL = 20 * 1024 * 1024
IMMUTABLE = 'public, max-age=31536000, immutable'
POLICY_PAGES = {'/privacy': 'privacy.html', '/terms': 'terms.html'}
# 「/」は静的なトップ本文を持つindex.htmlで返す。ほかの経路のフォールバック（`**`）は、
# トップ本文が別の経路で表示されないよう、本文を持たないアプリ本体のこのファイルにする。
APP_SHELL = 'app.html'
EMPTY_APP_ROOT = b'<div id="root"></div>'
# 「/」のindex.htmlにだけある、#rootの外の静的トップ（mypage/src/static-home-marker.ts）。
STATIC_HOME = b'<div id="static-home">'
POLICY_REWRITES = [{'glob': route + '{,/}', 'path': '/' + filename}
                   for route, filename in POLICY_PAGES.items()]
POLICY_REDIRECTS = [{'glob': '/privacy_policy{,/}', 'statusCode': 302, 'location': '/privacy'}]
GA4_ID = c.GA4_ID
GA4_TAG = 'https://www.googletagmanager.com/gtag/js'
GA4_COLLECTION = frozenset({
    'https://www.google-analytics.com', 'https://region1.google-analytics.com',
})
GA4_SOURCES = {
    'script-src': frozenset({GA4_TAG}),
    'connect-src': GA4_COLLECTION,
    'img-src': GA4_COLLECTION,
}


def need(value, label='contract'):
    if not value:
        raise ValueError(label)


def canonical(value):
    return json.dumps(value, sort_keys=True, separators=(',', ':'), allow_nan=False).encode()


def sha(data):
    return hashlib.sha256(data).hexdigest()


def context(env, *, component='hosting'):
    """Admit only the first manual run of the component's Deploy workflow.

    The owner's workflow admits only the owner; the DEV-only entry also admits
    the accounts in c.DEV_DISPATCHERS.
    """
    need(component in COMPONENTS, 'execution-component')
    expected = {
        'GITHUB_REPOSITORY': REPOSITORY, 'GITHUB_REPOSITORY_ID': '340900071',
        'GITHUB_REPOSITORY_OWNER_ID': '54093651',
        'GITHUB_EVENT_NAME': 'workflow_dispatch', 'GITHUB_RUN_ATTEMPT': '1',
        'GITHUB_REF': REF,
    } | c.release_dispatcher(env, component)
    need(all(env.get(k) == v for k, v in expected.items()), 'execution-context')
    need(re.fullmatch('[a-f0-9]{40}', env.get('GITHUB_SHA', '')), 'source-sha')
    need(env.get('MYPAGE_HOSTING_EXPECTED_SHA') == env['GITHUB_SHA'], 'expected-sha')
    need(re.fullmatch('[0-9]+', env.get('GITHUB_RUN_ID', '')), 'run-id')
    need(SITE_PATTERN.fullmatch(SITE), 'hosting-site')
    need(BACKEND_HOST_PATTERN.fullmatch(BACKEND_HOST), 'hosting-backend-host')


def publish_target(env):
    """Expose the source-defined auth target to the workflow; never derived from inputs."""
    output = env.get('GITHUB_OUTPUT')
    if output:
        with open(output, 'a', encoding='utf-8') as stream:
            stream.writelines(key + '=' + value + '\n' for key, value in c.auth_outputs(env, 'hosting').items())


def context_command(env):
    context(env)
    publish_target(env)


def directory(env):
    base = Path(env['RUNNER_TEMP']).resolve()
    need(not base.is_relative_to(ROOT), 'private-workspace')
    return base / 'mypage-hosting-release'


def command(args, *, env=None, cwd=ROOT, timeout=600):
    result = subprocess.run(args, env=env, cwd=cwd, stdout=subprocess.PIPE,
                            stderr=subprocess.PIPE, timeout=timeout)
    need(result.returncode == 0, 'local-command')
    return result.stdout


def allowed_path(name):
    return name in {'index.html', APP_SHELL, 'favicon.png', 'fonts/mplus-rounded-1c/OFL.txt', *POLICY_PAGES.values()} or bool(
        re.fullmatch(r'assets/[A-Za-z0-9][A-Za-z0-9._-]*-[A-Za-z0-9_-]{8,}\.(js|css|woff2)', name))


def inventory(dist):
    need(dist.is_dir() and not dist.is_symlink(), 'dist')
    files = {}
    for p in sorted(dist.rglob('*')):
        need(not p.is_symlink(), 'symlink')
        if p.is_dir():
            continue
        name = p.relative_to(dist).as_posix()
        need(p.is_file() and allowed_path(name), 'asset-path')
        need(0 < p.stat().st_size <= MAX_FILE, 'asset-size')
        data = p.read_bytes()
        files[name] = {'bytes': len(data), 'sha256': sha(data)}
    need(len(files) <= 64 and {'index.html', APP_SHELL, *POLICY_PAGES.values()} <= files.keys(), 'asset-count')
    # フォールバックは本文のない殻、「/」は本文入りであること。取り違えると別経路でトップが一瞬表示される。
    shell, top = (dist / APP_SHELL).read_bytes(), (dist / 'index.html').read_bytes()
    need(EMPTY_APP_ROOT in shell and STATIC_HOME not in shell and
         EMPTY_APP_ROOT in top and STATIC_HOME + b'<' in top, 'app-shell-split')
    need(sum(f['bytes'] for f in files.values()) <= MAX_TOTAL, 'release-size')
    need(sum(n.endswith('.js') for n in files) == 1 and
         sum(n.endswith('.css') for n in files) == 1, 'entry-assets')
    return files


def translate(package):
    files = inventory(package / 'dist')
    (package / 'paths.json').write_bytes(canonical(sorted(files)))
    command(['node', 'mypage/scripts/hosting-release-config.mjs',
             str(package / 'public-config.json'), str(package / 'paths.json'),
             str(package / 'hosting.json'), TARGET])
    return json.loads((package / 'hosting.json').read_bytes())


def drop_retired_policy_settings(config):
    # 同意版と公開文面の値はソースの定数になった。既存のGitHub Environment変数に残る
    # 旧項目だけを移行期間として取り除き、それ以外の未知項目は標準の検証処理で拒否する。
    config.pop('publicPolicy', None)
    for section in ('deployment', 'backend'):
        for key in ('privacyVersion', 'termsVersion'):
            config.get(section, {}).pop(key, None)
    for key in ('VITE_PRIVACY_POLICY_VERSION', 'VITE_TERMS_VERSION'):
        config.get('frontend', {}).pop(key, None)


def configure_analytics(config):
    frontend = config['frontend']
    # Accept the existing GitHub Environment manifest during migration.
    frontend.pop('VITE_MYPAGE_ANALYTICS_READY', None)
    frontend.update(VITE_MYPAGE_GA4_ID=GA4_ID, VITE_MYPAGE_PUBLIC_ORIGIN=ORIGIN)
    inventory = config['hosting']['inventory']
    inventory['analyticsApproved'] = True
    for key, directive in (('script', 'script-src'), ('connect', 'connect-src'), ('image', 'img-src')):
        sources = GA4_SOURCES[directive]
        inventory[key] = list(dict.fromkeys(inventory[key] + sorted(sources)))


def monthly_history(environment):
    """月の記録を画面に含めるビルド設定。確認のため DEV だけに付け、本番のビルドには渡さない。

    本番へ出すときは、サーバー側（system/cmd/mypage-server/main.go）と一緒に変える。
    """
    return {'VITE_MYPAGE_MONTHLY_HISTORY': 'true'} if environment == 'development' else {}


def build(env):
    context(env)
    package = directory(env)
    package.mkdir(mode=0o700)  # Never replace a previous attempt's artifact.
    raw = env['MYPAGE_HOSTING_PUBLIC_CONFIG_JSON'].encode()
    need(len(raw) <= 65536, 'public-config-size')
    config = json.loads(raw)
    drop_retired_policy_settings(config)
    configure_analytics(config)
    # 値をビルド環境変数に使う前に、標準の検証処理を実行する。
    (package / 'public-config.json').write_bytes(canonical(config))
    # 候補への変換時に、対象環境の識別情報とアクセス解析の設定も検証する。
    (package / 'paths.json').write_bytes(canonical([]))
    command(['node', 'mypage/scripts/hosting-release-config.mjs',
             str(package / 'public-config.json'), str(package / 'paths.json'),
             str(package / 'hosting.json'), TARGET])
    check_ga4_csp(json.loads((package / 'hosting.json').read_bytes()))
    build_env = {k: v for k, v in env.items() if not k.startswith('VITE_') and
                 k not in {'MYPAGE_HOSTING_PUBLIC_CONFIG_JSON', 'GITHUB_TOKEN',
                           'GH_TOKEN', 'GOOGLE_APPLICATION_CREDENTIALS'}}
    build_env.update(config['frontend'] | monthly_history(ENVIRONMENT))
    need(not list((ROOT / 'mypage').glob('.env*')), 'ambient-vite-config')
    command(['pnpm', 'build'], cwd=ROOT / 'mypage', env=build_env)
    shutil.copytree(ROOT / 'mypage/dist', package / 'dist', dirs_exist_ok=True)
    hosting = translate(package)
    files = inventory(package / 'dist')
    release = {'schemaVersion': 1, 'sourceSHA': env['GITHUB_SHA'],
               'runID': env['GITHUB_RUN_ID'], 'createdAt': int(time.time()),
               'publicConfigSHA256': sha(canonical(config)),
               'hostingSHA256': sha(canonical(hosting)), 'files': files}
    (package / 'release.json').write_bytes(canonical(release))
    digest = sha(canonical(release))
    with open(env['GITHUB_OUTPUT'], 'a', encoding='utf-8') as output:
        output.write('digest=' + digest + '\n')
    print(ENVIRONMENT + ' Hosting package prepared; no cloud credentials or deployment.')


def validate_package(package, env):
    need(not package.is_symlink(), 'package-symlink')
    need({p.name for p in package.iterdir()} ==
         {'dist', 'release.json', 'hosting.json', 'paths.json', 'public-config.json'}, 'package-files')
    for p in package.iterdir():
        need(not p.is_symlink(), 'package-symlink')
        if p.is_file():
            need(p.stat().st_size <= 65536, 'metadata-size')
    release = json.loads((package / 'release.json').read_bytes())
    need(sha(canonical(release)) == env['MYPAGE_HOSTING_PACKAGE_DIGEST'], 'package-digest')
    need(set(release) == {'schemaVersion', 'sourceSHA', 'runID', 'createdAt',
                         'publicConfigSHA256', 'hostingSHA256', 'files'}, 'package-schema')
    need(release['schemaVersion'] == 1 and release['sourceSHA'] == env['GITHUB_SHA'] and
         release['runID'] == env['GITHUB_RUN_ID'], 'package-origin')
    need(type(release['createdAt']) is int and 0 <= time.time() - release['createdAt'] <= 1800, 'package-age')
    need(inventory(package / 'dist') == release['files'], 'package-content')
    config = json.loads((package / 'public-config.json').read_bytes())
    need(sha(canonical(config)) == release['publicConfigSHA256'], 'package-config')
    previous = (package / 'hosting.json').read_bytes()
    hosting = translate(package)
    need(canonical(json.loads(previous)) == canonical(hosting) and
         sha(canonical(hosting)) == release['hostingSHA256'], 'package-hosting')
    return release, config, hosting


class NoRedirect(urllib.request.HTTPRedirectHandler):
    def redirect_request(self, req, fp, code, msg, headers, newurl):
        # 匿名の応答検査で転送先を確認できるよう、追従せずに応答を返す。
        return None


def http(url, *, token=None, method='GET', body=None, binary=False, github=False, timeout=45):
    if token:
        need(url.startswith(API) or url == RUN or
             url.startswith('https://upload-firebasehosting.googleapis.com/upload/sites/' + SITE + '/versions/') or
             (github and url == 'https://api.github.com/repos/' + REPOSITORY + '/git/ref/heads/' + REF.removeprefix('refs/heads/')),
             'credential-destination')
    else:
        need(url.startswith(ORIGIN + '/'), 'public-destination')
    headers = {'Accept-Encoding': 'identity', 'User-Agent': 'mypage-hosting-ci'}
    if token:
        headers['Authorization'] = 'Bearer ' + token
        if not github:
            headers['x-goog-user-project'] = PROJECT
    if body is not None:
        headers['Content-Type'] = 'application/octet-stream' if binary else 'application/json'
        body = body if binary else canonical(body)
    request = urllib.request.Request(url, data=body, method=method, headers=headers)
    try:
        with urllib.request.build_opener(NoRedirect()).open(request, timeout=timeout) as response:
            data = response.read(MAX_FILE + 1)
            need(len(data) <= MAX_FILE, 'http-size')
            return response.status, dict(response.headers), data
    except urllib.error.HTTPError as error:
        # プロバイダーの応答・認証ヘッダー・URL・ユーザーデータは出力しない。
        if not token and method == 'GET':
            data = error.read(MAX_FILE + 1)
            need(len(data) <= MAX_FILE, 'http-size')
            return error.code, dict(error.headers), data
        raise ValueError('cloud-http-' + str(error.code)) from None


def cloud(url, token, *, method='GET', body=None):
    status, _, raw = http(url, token=token, method=method, body=body)
    need(200 <= status < 300, 'cloud-status')
    return json.loads(raw) if raw else {}


# 公開中の版を持つリリースの種別。ROLLBACKは、コンソールで旧版へ戻したときにできる新しいリリースで、
# DEPLOYと同じく、公開中の版（FINALIZEDの版の設定）を指す。SITE_DISABLEなど版を持たない種別や
# 未知の種別は、公開中の状態を判断できないため拒む。
LIVE_RELEASE_TYPES = ('DEPLOY', 'ROLLBACK')


def current(token, types=LIVE_RELEASE_TYPES):
    """Return the live release, or None for a site that has never been published."""
    listing = cloud(API + 'sites/' + SITE + '/releases?pageSize=1', token)
    releases = listing.get('releases', [])
    need(type(releases) is list, 'current-release')
    if not releases:
        need(not listing.get('nextPageToken'), 'current-release')
        return None
    need(len(releases) == 1 and releases[0].get('type') in types, 'current-release')
    item = releases[0]
    need(re.fullmatch('sites/' + SITE + '/releases/[A-Za-z0-9_-]+', item.get('name', '')), 'release-name')
    name = item.get('version', {}).get('name', '')
    need(re.fullmatch('sites/' + SITE + '/versions/[A-Za-z0-9_-]+', name), 'version-name')
    return item


def backend(token):
    value = cloud(RUN, token)
    # 前後比較のため、サイズ制限付きの応答全体を保持する。公開はしない。
    ready = value.get('latestReadyRevision', '')
    need(isinstance(ready, str) and ready and ready == value.get('latestCreatedRevision') and
         value.get('reconciling', False) is False and
         value.get('terminalCondition', {}).get('state') == 'CONDITION_SUCCEEDED' and
         len(value.get('trafficStatuses', [])) == 1 and
         value['trafficStatuses'][0].get('percent') == 100 and
         value['trafficStatuses'][0].get('revision') == ready.rsplit('/', 1)[-1], 'backend-ready')
    need(value.get('uri') == 'https://' + BACKEND_HOST, 'backend-uri')
    return value


def verify_head(env, timeout=45):
    url = 'https://api.github.com/repos/' + REPOSITORY + '/git/ref/heads/' + REF.removeprefix('refs/heads/')
    _, _, data = http(url, token=env['GITHUB_TOKEN'], github=True, timeout=timeout)
    need(json.loads(data)['object']['sha'] == env['GITHUB_SHA'], 'branch-moved')


def stable_config(config):
    # 不変アセットのキャッシュ規則と、GA4の固定送信先だけを比較から除く。
    need(set(config) in ({'headers', 'rewrites'}, {'headers', 'rewrites', 'redirects'}),
         'hosting-config-scope')
    headers = config['headers']
    need(isinstance(headers, list) and sum(x.get('glob') == '**' for x in headers) == 1, 'hosting-headers')
    for h in headers:
        need(set(h) == {'glob', 'headers'}, 'hosting-header-schema')
        if h['glob'] != '**':
            need(h['glob'].startswith('/assets/') and allowed_path(h['glob'][1:]) and
                 h['headers'] == {'Cache-Control': IMMUTABLE}, 'hosting-cache-rule')
    global_headers = next(h['headers'] for h in headers if h['glob'] == '**').copy()
    csp = global_headers['Content-Security-Policy']
    directives = []
    for item in csp.split('; '):
        directive, *sources = item.split(' ')
        allowed = GA4_SOURCES.get(directive, ())
        directives.append(' '.join([directive, *(source for source in sources if source not in allowed)]))
    global_headers['Content-Security-Policy'] = '; '.join(directives)
    return {'headers': global_headers, 'rewrites': config['rewrites'],
            'redirects': config.get('redirects', [])}


def hosting_settings_match(current_config, candidate_config):
    current_settings = stable_config(current_config)
    candidate_settings = stable_config(candidate_config)
    rewrites = candidate_settings['rewrites']
    # 初回の公開時だけ、規約ルール追加前の設定も許可する。
    need(candidate_settings['redirects'] == POLICY_REDIRECTS and
         rewrites[-3:] == [*POLICY_REWRITES, {'glob': '**', 'path': '/' + APP_SHELL}],
         'hosting-policy-routes')
    # 一時的な移行許可。公開履歴に存在した設定だけを、配備前の状態として受け入れる:
    #   - 規約ルールあり、`**`が/index.html（このPR以前の最新）
    #   - 規約ルールなし、`**`が/index.html（規約ルール追加前。初回の公開時だけ）
    # 規約ルールなしで`**`が/app.htmlの版は公開されたことがないため、許可しない。
    # 削除条件: 開発・本番の両方で`**`が/app.htmlの版が公開済みになったら、old_fallbackに関する2行を削除する。
    # 削除後に公開版を旧設定へ手動で戻した場合は、次の配備が'hosting-settings-changed'で止まる。
    # 復旧手順は docs/mypage/release/README.md の「Hosting のフォールバック設定の移行」を参照。
    old_fallback = {'glob': '**', 'path': '/index.html'}
    allowed = [
        candidate_settings,
        candidate_settings | {'rewrites': rewrites[:-1] + [old_fallback]},
        candidate_settings | {'redirects': [], 'rewrites': rewrites[:-3] + [old_fallback]},
    ]
    return current_settings in allowed


def check_ga4_csp(hosting):
    csp = next(h['headers']['Content-Security-Policy'] for h in hosting['headers'] if h['glob'] == '**')
    directives = dict((parts[0], set(parts[1:])) for item in csp.split('; ') if (parts := item.split()))
    for directive, sources in GA4_SOURCES.items():
        need(sources <= directives.get(directive, set()), 'hosting-ga4-csp')


def deploy(env, *, request=cloud, transport=http):
    context(env)
    package = directory(env)
    release, config, hosting = validate_package(package, env)
    check_ga4_csp(hosting)
    verify_head(env)
    token = env['MYPAGE_HOSTING_ACCESS_TOKEN']
    site = request(API + 'projects/' + PROJECT + '/sites/' + SITE, token)
    need(site.get('defaultUrl') == 'https://' + SITE + '.web.app' and site.get('name', '').split('/')[1] in
         {PROJECT, config['deployment']['projectNumber']}, 'site-project')
    before = current(token)
    if before is not None:
        version = request(API + before['version']['name'], token)
        need(version.get('status') == 'FINALIZED' and
             hosting_settings_match(version['config'], hosting), 'hosting-settings-changed')
    api_before = backend(token)
    public_env = {x['name']: x.get('value') for x in api_before['template']['containers'][0]['env']
                  if x.get('name') == 'MYPAGE_PUBLIC_ORIGIN'}
    need(public_env == {'MYPAGE_PUBLIC_ORIGIN': ORIGIN}, 'backend-public-config')
    created = request(API + 'sites/' + SITE + '/versions', token, method='POST', body={
        'config': hosting, 'labels': {'deployment-tool': 'github-actions', 'source-sha': env['GITHUB_SHA'],
                                     'workflow-run': env['GITHUB_RUN_ID']}})
    name = created.get('name', '')
    need(re.fullmatch('sites/' + SITE + '/versions/[A-Za-z0-9_-]+', name), 'created-version')
    compressed = {}
    upload_files = {}
    for path in release['files']:
        data = gzip.compress((package / 'dist' / path).read_bytes(), mtime=0)
        digest = sha(data)
        compressed[digest] = data
        upload_files['/' + path] = digest
    populated = request(API + name + ':populateFiles', token, method='POST', body={'files': upload_files})
    upload_url = 'https://upload-firebasehosting.googleapis.com/upload/' + name + '/files'
    need(populated.get('uploadUrl') == upload_url, 'upload-destination')
    required = populated.get('uploadRequiredHashes', [])
    need(isinstance(required, list) and len(required) == len(set(required)) and
         all(h in compressed for h in required), 'upload-hashes')
    for digest in required:
        status, _, _ = transport(upload_url + '/' + digest, token=token, method='POST',
                                 body=compressed[digest], binary=True)
        need(200 <= status < 300, 'upload-status')
    finalized = request(API + name + '?updateMask=status', token, method='PATCH', body={'status': 'FINALIZED'})
    need(finalized.get('name') == name and finalized.get('status') == 'FINALIZED', 'finalize-readback')
    need(current(token) == before, 'hosting-moved')
    need(backend(token) == api_before, 'backend-moved')
    verify_head(env)
    record = {'schemaVersion': 1, 'environment': ENVIRONMENT, 'sourceSHA': env['GITHUB_SHA'],
              'workflowRun': 'https://github.com/' + REPOSITORY + '/actions/runs/' + env['GITHUB_RUN_ID'],
              'packageSHA256': env['MYPAGE_HOSTING_PACKAGE_DIGEST'], 'hostingRelease': None,
              'hostingVersion': name, 'previousRelease': before and before['name'],
              'previousVersion': before and before['version']['name'],
              'backendRevision': api_before['latestReadyRevision'].rsplit('/', 1)[-1],
              'analyticsEnabled': True, 'realGA4Verified': False,
              'publishStatus': 'unknown', 'publicReadback': 'pending'}
    record_path = Path(env['RUNNER_TEMP']) / 'mypage-hosting-release-record.json'
    # 実際の切替前に復旧用参照を永続化する。応答消失時も公開が成功した可能性がある。
    # unknownを維持し、この書き込みは再試行しない。
    record_path.write_bytes(canonical(record))
    published = request(API + 'sites/' + SITE + '/releases?versionName=' + name, token,
                        method='POST', body={'message': 'CI ' + ENVIRONMENT + ' MyPage ' + env['GITHUB_SHA']})
    need(published.get('version', {}).get('name') == name and published.get('type') == 'DEPLOY', 'release-response')
    record.update(hostingRelease=published.get('name'), publishStatus='confirmed')
    record_path.write_bytes(canonical(record))
    # 自分が作ったリリースの読み戻しなので、DEPLOYだけを受け入れる。
    need(current(token, ('DEPLOY',))['version']['name'] == name and backend(token) == api_before, 'post-release-state')
    verify_public(release, hosting)
    record['publicReadback'] = 'passed'
    record_path.write_bytes(canonical(record))
    print(ENVIRONMENT + ' Hosting release verified: ' + name + '; backend unchanged.')


def verify_public(release, hosting):
    expected = next(h['headers'] for h in hosting['headers'] if h['glob'] == '**')
    for name, info in release['files'].items():
        status, headers, data = http(ORIGIN + '/' + name)
        need(status == 200 and sha(data) == info['sha256'], 'public-file-body')
        headers = {k.lower(): v for k, v in headers.items()}
        need(headers.get('cache-control') == (IMMUTABLE if name.startswith('assets/') else 'no-store'), 'public-cache')
        for key in ('Content-Security-Policy', 'X-Content-Type-Options', 'Referrer-Policy'):
            need(headers.get(key.lower()) == expected[key], 'public-security-header')
    for route, filename in (('/', 'index.html'), ('/mypage', APP_SHELL), ('/login', APP_SHELL)):
        status, headers, data = http(ORIGIN + route)
        need(status == 200 and sha(data) == release['files'][filename]['sha256'], 'public-route')
    for route, filename in POLICY_PAGES.items():
        status, headers, data = http(ORIGIN + route)
        headers = {k.lower(): v for k, v in headers.items()}
        need(status == 200 and sha(data) == release['files'][filename]['sha256'] and
             headers.get('content-type', '').split(';', 1)[0] == 'text/html' and
             headers.get('cache-control') == 'no-store', 'public-policy-html')
    status, headers, _ = http(ORIGIN + '/privacy_policy')
    location = {k.lower(): v for k, v in headers.items()}.get('location', '')
    need(status == 302 and urljoin(ORIGIN, location) == ORIGIN + '/privacy', 'public-policy-redirect')
    status, headers, data = http(ORIGIN + '/api/mypage')
    cache = {k.lower(): v for k, v in headers.items()}.get('cache-control', '')
    need(status == 403 and json.loads(data).get('error', {}).get('code') == 'APP_CHECK_REQUIRED' and
         {part.strip().lower() for part in cache.split(',')} == {'no-store', 'private'}, 'anonymous-api')


def main():
    try:
        need(len(sys.argv) == 2 and sys.argv[1] in {'context', 'build', 'deploy'}, 'arguments')
        {'context': context_command, 'build': build, 'deploy': deploy}[sys.argv[1]](dict(os.environ))
    except Exception as error:
        label = str(error) if type(error) is ValueError and re.fullmatch('[a-z0-9-]+', str(error)) else 'execution'
        print('::error::' + ENVIRONMENT + ' Hosting stopped: ' + label + '. No automatic retry or rollback.', file=sys.stderr)
        return 1
    return 0


if __name__ == '__main__':
    sys.exit(main())
