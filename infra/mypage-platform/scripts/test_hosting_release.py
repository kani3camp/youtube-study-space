"""hosting_release.py(DEV Hosting公開)が、不正な入力や失敗時に正しく止まるかをテストする。

目的: 非公開ファイルの公開、リダイレクトでの認証情報の漏洩、公開の競合、失敗後の勝手な再試行などを検出する。偽のファイルシステムとAPIを使い、クラウドには接続しない。
使われる場面: infra/mypage-platform/scripts/check-local.sh の `unittest discover`。CI GCP Terraform の terraform-tests(validate.sh 経由)で実行される。
失敗したとき: CI GCP Terraform が失敗し、PRをマージできない。
なくした場合: Hosting公開スクリプトの安全装置が壊れても気づけなくなる。
"""
import copy
import json
from pathlib import Path
import tempfile
import time
import unittest
from unittest.mock import patch

import hosting_release as h


def environment():
    return {'GITHUB_REPOSITORY': h.REPOSITORY, 'GITHUB_REPOSITORY_ID': '340900071',
            'GITHUB_REPOSITORY_OWNER_ID': '54093651', 'GITHUB_ACTOR_ID': '54093651',
            'GITHUB_ACTOR': 'kani3camp', 'GITHUB_TRIGGERING_ACTOR': 'kani3camp',
            'GITHUB_EVENT_NAME': 'workflow_dispatch', 'GITHUB_RUN_ATTEMPT': '1',
            'GITHUB_REF': h.REF, 'GITHUB_WORKFLOW_REF': h.CALLER,
            'GITHUB_SHA': 'a' * 40,
            'MYPAGE_HOSTING_EXPECTED_SHA': 'a' * 40, 'GITHUB_RUN_ID': '123',
            'MYPAGE_HOSTING_ACCESS_TOKEN': 'synthetic-token', 'GITHUB_TOKEN': 'synthetic-github'}


def hosting():
    return {'headers': [{'glob': '**', 'headers': {
        'Content-Security-Policy': "default-src 'none'", 'Cache-Control': 'no-store',
        'X-Content-Type-Options': 'nosniff', 'Referrer-Policy': 'no-referrer'}}],
        'redirects': h.POLICY_REDIRECTS,
            'rewrites': [{'glob': '/api/**', 'run': {'serviceId': 'mypage-api', 'region': 'asia-southeast2'}},
                     *h.POLICY_REWRITES, {'glob': '**', 'path': '/app.html'}]}


class ReleaseTest(unittest.TestCase):
    def test_rejects_wrong_context_before_cloud_access(self):
        h.context(environment())
        for key, value in [('GITHUB_REF', 'refs/heads/main'), ('GITHUB_EVENT_NAME', 'pull_request'),
                           ('GITHUB_RUN_ATTEMPT', '2'), ('GITHUB_ACTOR_ID', '123'),
                           ('GITHUB_EVENT_NAME', 'push'), ('MYPAGE_HOSTING_EXPECTED_SHA', 'b' * 40),
                           ('GITHUB_WORKFLOW_REF', h.WORKFLOWS + 'ci.yml@' + h.REF),
                           ('GITHUB_WORKFLOW_REF', h.WORKFLOWS + 'deploy-mypage-api.yml@' + h.REF)]:
            with self.subTest(key=key), self.assertRaises(ValueError):
                h.context(environment() | {key: value})
        # Each component admits only its own reviewed Deploy workflows.
        for component, caller in (('backend', h.WORKFLOWS + 'ci.yml@' + h.REF),
                                  ('backend', h.WORKFLOWS + 'unrelated.yml@' + h.REF),
                                  ('backend', h.WORKFLOWS + 'deploy-mypage-api.yml@refs/heads/main'),
                                  ('operator', h.WORKFLOWS + 'deploy-mypage-maintenance.yml@' + h.REF)):
            with self.subTest(component=component, caller=caller), self.assertRaises(ValueError):
                h.context(environment() | {'GITHUB_WORKFLOW_REF': caller}, component=component)

    def make_dist(self, base):
        dist = base / 'dist'
        (dist / 'assets').mkdir(parents=True)
        for name, data in [('index.html', b'<!doctype html><div id="static-home"><main>home</main></div><div id="root"></div>'),
                           (h.APP_SHELL, b'<!doctype html><div id="root"></div>'), ('assets/index-12345678.js', b'console.log(1)'),
                           ('assets/index-12345678.css', b'body{}')]:
            (dist / name).write_bytes(data)
        for filename in h.POLICY_PAGES.values():
            (dist / filename).write_text(f'<!doctype html><main>{filename}</main>')
        return dist

    def test_artifact_inventory_rejects_private_files_api_shadowing_and_maps(self):
        for name in ['.env', 'api/mypage', 'assets/index-12345678.js.map', 'private.json', 'other.png']:
            with self.subTest(name=name), tempfile.TemporaryDirectory() as temp:
                dist = self.make_dist(Path(temp))
                h.inventory(dist)
                target = dist / name
                target.parent.mkdir(exist_ok=True)
                target.write_bytes(b'synthetic-private')
                with self.assertRaises(ValueError):
                    h.inventory(dist)

    def test_artifact_binds_files_source_run_config_and_age(self):
        with tempfile.TemporaryDirectory() as temp:
            package = Path(temp)
            self.make_dist(package)
            config = {'synthetic': 'public-only'}
            rest = hosting()
            (package / 'public-config.json').write_bytes(h.canonical(config))
            (package / 'hosting.json').write_bytes(h.canonical(rest))
            (package / 'paths.json').write_bytes(h.canonical(sorted(h.inventory(package / 'dist'))))
            release = {'schemaVersion': 1, 'sourceSHA': 'a' * 40, 'runID': '123',
                       'createdAt': int(time.time()), 'files': h.inventory(package / 'dist'),
                       'publicConfigSHA256': h.sha(h.canonical(config)), 'hostingSHA256': h.sha(h.canonical(rest))}
            def save(value):
                (package / 'release.json').write_bytes(h.canonical(value))
                return environment() | {'MYPAGE_HOSTING_PACKAGE_DIGEST': h.sha(h.canonical(value))}
            env = save(release)
            with patch.object(h, 'translate', return_value=rest):
                h.validate_package(package, env)
                for key, value in [('sourceSHA', 'b' * 40), ('runID', '124'), ('createdAt', int(time.time()) - 1801)]:
                    with self.subTest(key=key), self.assertRaises(ValueError):
                        h.validate_package(package, save(release | {key: value}))
                save(release)
                (package / 'dist/index.html').write_bytes(b'changed')
                with self.assertRaises(ValueError):
                    h.validate_package(package, env)

    def test_authentication_never_follows_redirect_or_foreign_urls(self):
        with self.assertRaises(ValueError):
            h.http('https://attacker.invalid/', token='synthetic-private')
        self.assertIsNone(h.NoRedirect().redirect_request(None, None, 307, '', {}, 'https://attacker.invalid/'))

    def test_configuration_changes_are_not_hidden_by_asset_cache_updates(self):
        rest = hosting()
        more = copy.deepcopy(rest)
        more['headers'].append({'glob': '/assets/index-12345678.js', 'headers': {'Cache-Control': h.IMMUTABLE}})
        self.assertEqual(h.stable_config(rest), h.stable_config(more))
        more['headers'][0]['headers']['Content-Security-Policy'] += '; script-src *'
        self.assertNotEqual(h.stable_config(rest), h.stable_config(more))
        more['headers'][1]['headers']['Other'] = 'hidden'
        with self.assertRaises(ValueError):
            h.stable_config(more)

    def test_only_policy_routes_can_change_between_hosting_releases(self):
        candidate = hosting()
        current = {k: v for k, v in candidate.items() if k != 'redirects'}
        current['rewrites'] = [current['rewrites'][0], {'glob': '**', 'path': '/index.html'}]
        self.assertTrue(h.hosting_settings_match(current, candidate))
        self.assertTrue(h.hosting_settings_match(candidate, candidate))
        current['rewrites'].insert(1, {'glob': '/custom', 'path': '/index.html'})
        self.assertFalse(h.hosting_settings_match(current, candidate))
        self.assertFalse(h.hosting_settings_match(candidate | {'redirects': []}, candidate))

    def test_existing_dev_manifest_gets_ga4_without_a_dispatch_input(self):
        config = {'frontend': {'VITE_MYPAGE_ANALYTICS_READY': 'false', 'VITE_FIREBASE_APP_ID': 'synthetic'},
                  'hosting': {'inventory': {'script': ['https://www.google.com/recaptcha/'],
                                            'connect': [], 'image': [], 'frame': ['https://frame.example']}}}
        h.configure_analytics(config)
        h.configure_analytics(config)
        self.assertEqual(config['frontend'], {'VITE_MYPAGE_GA4_ID': 'G-E31NHW939V',
                         'VITE_MYPAGE_PUBLIC_ORIGIN': h.ORIGIN, 'VITE_FIREBASE_APP_ID': 'synthetic'})
        self.assertEqual(config['hosting']['inventory']['connect'], sorted(h.GA4_COLLECTION))
        self.assertEqual(config['hosting']['inventory']['script'], ['https://www.google.com/recaptcha/', h.GA4_TAG])
        self.assertTrue(config['hosting']['inventory']['analyticsApproved'])
        self.assertEqual(config['hosting']['inventory']['frame'], ['https://frame.example'])

    def test_only_the_development_build_includes_the_month_history(self):
        def built(environment_name, ambient):
            manifest = {'frontend': {}, 'hosting': {'inventory': {'script': [], 'connect': [], 'image': []}}}
            with tempfile.TemporaryDirectory() as temp:
                env = environment() | ambient | {
                    'RUNNER_TEMP': temp, 'GITHUB_OUTPUT': str(Path(temp) / 'output'),
                    'MYPAGE_HOSTING_PUBLIC_CONFIG_JSON': json.dumps(manifest)}

                def command(args, *, env=None, **_):
                    if args == ['pnpm', 'build']:
                        builds.append(env)
                    else:
                        Path(args[4]).write_text('{}')

                builds = []
                with patch.object(h, 'ENVIRONMENT', environment_name), patch.object(h, 'command', command), \
                        patch.object(h, 'check_ga4_csp'), patch.object(h, 'translate', return_value={}), \
                        patch.object(h, 'inventory', return_value={}), patch.object(h.shutil, 'copytree'):
                    h.build(env)
                self.assertEqual(len(builds), 1)
                return builds[0]

        self.assertEqual(built('development', {})['VITE_MYPAGE_MONTHLY_HISTORY'], 'true')
        # 実行環境に値が紛れ込んでいても、本番のビルドには渡さない。
        self.assertNotIn('VITE_MYPAGE_MONTHLY_HISTORY',
                         built('production', {'VITE_MYPAGE_MONTHLY_HISTORY': 'true'}))

    def test_fallback_switches_from_index_to_app_shell_only_through_the_transition_rule(self):
        candidate = hosting()
        before = copy.deepcopy(candidate)
        before['rewrites'][-1] = {'glob': '**', 'path': '/index.html'}
        self.assertTrue(h.hosting_settings_match(before, candidate))
        # 規約ルール追加前の設定（旧フォールバック）も、初回の公開では受け入れる。
        legacy = {k: v for k, v in before.items() if k != 'redirects'}
        legacy['rewrites'] = [before['rewrites'][0], before['rewrites'][-1]]
        self.assertTrue(h.hosting_settings_match(legacy, candidate))
        # 規約ルールなしで/app.htmlの版は公開されたことがないため、受け入れない。
        never_published = {k: v for k, v in candidate.items() if k != 'redirects'}
        never_published['rewrites'] = [candidate['rewrites'][0], candidate['rewrites'][-1]]
        self.assertFalse(h.hosting_settings_match(never_published, candidate))
        arbitrary = copy.deepcopy(candidate)
        arbitrary['rewrites'][-1] = {'glob': '**', 'path': '/privacy.html'}
        self.assertFalse(h.hosting_settings_match(arbitrary, candidate))
        # 候補側が「/」と同じindex.htmlへ戻るのは受け付けない。
        regress = copy.deepcopy(candidate)
        regress['rewrites'][-1] = {'glob': '**', 'path': '/index.html'}
        with self.assertRaises(ValueError):
            h.hosting_settings_match(candidate, regress)

    def test_inventory_requires_the_top_page_and_the_empty_app_shell_to_be_split(self):
        with tempfile.TemporaryDirectory() as temp:
            dist = self.make_dist(Path(temp))
            h.inventory(dist)
            (dist / h.APP_SHELL).write_bytes((dist / 'index.html').read_bytes())
            with self.assertRaisesRegex(ValueError, 'app-shell-split'):
                h.inventory(dist)
            (dist / h.APP_SHELL).write_bytes(b'<!doctype html><div id="root"></div>')
            (dist / 'index.html').write_bytes(b'<!doctype html><div id="root"></div>')
            with self.assertRaisesRegex(ValueError, 'app-shell-split'):
                h.inventory(dist)
            (dist / 'index.html').unlink()
            with self.assertRaises(ValueError):
                h.inventory(dist)

    def test_existing_dev_manifest_drops_only_retired_policy_settings(self):
        manifest = json.loads((h.ROOT / 'docs/mypage/release/public-config.example.json').read_text())
        legacy = copy.deepcopy(manifest)
        legacy['publicPolicy'] = {'VITE_PUBLIC_JURISDICTION': 'retired'}
        for section in ('deployment', 'backend'):
            legacy[section] |= {'privacyVersion': 'dev-draft-p', 'termsVersion': 'dev-draft-t'}
        legacy['frontend'] |= {'VITE_PRIVACY_POLICY_VERSION': 'dev-draft-p', 'VITE_TERMS_VERSION': 'dev-draft-t'}
        h.drop_retired_policy_settings(legacy)
        self.assertEqual(legacy, manifest)
        unknown = copy.deepcopy(manifest)
        unknown['frontend']['VITE_PUBLIC_CONTACT_URL'] = 'mailto:retired@example.invalid'
        h.drop_retired_policy_settings(unknown)
        self.assertIn('VITE_PUBLIC_CONTACT_URL', unknown['frontend'])

    def test_only_fixed_ga4_sources_can_change_on_analytics_activation(self):
        disabled = hosting()
        csp = disabled['headers'][0]['headers']
        csp['Content-Security-Policy'] += "; script-src 'self'; connect-src 'self'; img-src 'self'"
        enabled = copy.deepcopy(disabled)
        active_csp = enabled['headers'][0]['headers']
        for directive, sources in h.GA4_SOURCES.items():
            base = directive + " 'self'"
            active_csp['Content-Security-Policy'] = active_csp['Content-Security-Policy'].replace(
                base, base + ' ' + ' '.join(sorted(sources)))
        h.check_ga4_csp(enabled)
        self.assertEqual(h.stable_config(disabled), h.stable_config(enabled))
        with self.assertRaises(ValueError):
            h.check_ga4_csp(disabled)
        active_csp['Content-Security-Policy'] += ' https://unrelated.example'
        self.assertNotEqual(h.stable_config(disabled), h.stable_config(enabled))

    def test_backend_accepts_omitted_false_but_requires_actual_ready_traffic(self):
        value = {'latestReadyRevision': 'projects/p/locations/l/services/s/revisions/r',
                 'latestCreatedRevision': 'projects/p/locations/l/services/s/revisions/r',
                 'terminalCondition': {'state': 'CONDITION_SUCCEEDED'},
                 'trafficStatuses': [{'revision': 'r', 'percent': 100}],
                 'uri': 'https://mypage-api-eu5mhkcewq-et.a.run.app'}
        with patch.object(h, 'cloud', return_value=value):
            self.assertEqual(h.backend('synthetic-token'), value)
        for change in [{'reconciling': True}, {'latestCreatedRevision': 'other'},
                       {'terminalCondition': {'state': 'CONDITION_FAILED'}},
                       {'trafficStatuses': [{'revision': 'foreign', 'percent': 100}]}]:
            with self.subTest(change=change), patch.object(h, 'cloud', return_value=value | change), self.assertRaises(ValueError):
                h.backend('synthetic-token')

    def publication(self, package, *, moved=False, upload_foreign=False, upload_failure=False, smoke_failure=False, lost_ack=False,
                    first_publish=False, old_type='DEPLOY', old_fallback='/index.html', real_current=False, expect=None):
        env = environment() | {'RUNNER_TEMP': str(package.parent), 'MYPAGE_HOSTING_PACKAGE_DIGEST': 'b' * 64}
        rest = hosting()
        csp = rest['headers'][0]['headers']
        for directive, sources in h.GA4_SOURCES.items():
            csp['Content-Security-Policy'] += '; ' + directive + ' ' + ' '.join(sorted(sources))
        release = {'files': h.inventory(package / 'dist')}
        config = {'deployment': {'projectNumber': '123'}, 'frontend': {}}
        # 旧リビジョンに残る同意版の環境変数は照合対象にしない。
        api = {'latestReadyRevision': 'projects/p/locations/l/services/s/revisions/r',
               'template': {'containers': [{'env': [
                   {'name': 'MYPAGE_PRIVACY_VERSION', 'value': 'retired-p'},
                   {'name': 'MYPAGE_TERMS_VERSION', 'value': 'retired-t'},
                   {'name': 'MYPAGE_PUBLIC_ORIGIN', 'value': h.ORIGIN}]}]}}
        old = {'name': 'sites/' + h.SITE + '/releases/old', 'version': {'name': 'sites/' + h.SITE + '/versions/old'},
               'type': old_type}
        name = 'sites/' + h.SITE + '/versions/new'
        calls = []
        state = {'current': None if first_publish else old, 'reads': 0}
        def current(token, types=None):
            state['reads'] += 1
            if moved and state['reads'] == 2:
                return old | {'name': 'sites/' + h.SITE + '/releases/foreign'}
            return state['current']
        def request(url, token, *, method='GET', body=None):
            calls.append((method, url))
            if url.endswith('/sites/' + h.SITE):
                return {'name': 'projects/' + h.PROJECT + '/sites/' + h.SITE, 'defaultUrl': h.ORIGIN}
            if url.endswith('/versions/old'):
                legacy = {k: v for k, v in rest.items() if k != 'redirects'}
                legacy['rewrites'] = [legacy['rewrites'][0], {'glob': '**', 'path': old_fallback}]
                return {'status': 'FINALIZED', 'config': legacy}
            if url.endswith('/versions'):
                return {'name': name}
            if url.endswith(':populateFiles'):
                hashes = list(body['files'].values())
                return {'uploadUrl': 'https://attacker.invalid/' if upload_foreign else
                        'https://upload-firebasehosting.googleapis.com/upload/' + name + '/files',
                        'uploadRequiredHashes': hashes}
            if method == 'PATCH':
                return {'name': name, 'status': 'FINALIZED'}
            if '/releases?' in url:
                state['current'] = {'name': 'sites/' + h.SITE + '/releases/new', 'version': {'name': name}, 'type': 'DEPLOY'}
                if lost_ack:
                    raise ValueError('synthetic-lost-response')
                return state['current']
            raise AssertionError('Unexpected fake cloud call')
        def cloud(url, token, *, method='GET', body=None):
            # 実際のcurrent()を通すため、リリース一覧の応答だけを加える。
            if '/releases?pageSize=1' in url:
                return {'releases': [state['current']]}
            return request(url, token, method=method, body=body)
        def upload(*args, **kwargs):
            if upload_failure:
                raise ValueError('cloud-http-503')
            return 200, {}, b''
        with patch.object(h, 'directory', return_value=package), patch.object(h, 'validate_package', return_value=(release, config, rest)), \
             patch.object(h, 'verify_head'), patch.object(h, 'backend', return_value=api), \
             patch.object(h, 'verify_public', side_effect=ValueError('smoke') if smoke_failure else None), \
             patch.object(h, 'current', **({'wraps': h.current} if real_current else {'side_effect': current})), \
             patch.object(h, 'cloud', side_effect=cloud if real_current else h.cloud):
            if expect:
                with self.assertRaisesRegex(ValueError, expect):
                    h.deploy(env, request=request, transport=upload)
                return calls, package.parent / 'mypage-hosting-release-record.json'
            try:
                h.deploy(env, request=request, transport=upload)
            except ValueError:
                self.assertTrue(moved or upload_foreign or upload_failure or smoke_failure or lost_ack)
            else:
                self.assertFalse(moved or upload_foreign or upload_failure or smoke_failure or lost_ack)
        return calls, package.parent / 'mypage-hosting-release-record.json'

    def test_stages_before_single_live_publish_and_preserves_rollback_receipt(self):
        with tempfile.TemporaryDirectory() as temp:
            package = Path(temp) / 'package'
            self.make_dist(package)
            calls, receipt = self.publication(package)
            writes = [url for method, url in calls if method == 'POST' and '/releases?' in url]
            self.assertEqual(len(writes), 1)
            self.assertEqual(json.loads(receipt.read_bytes())['publicReadback'], 'passed')
            self.assertEqual(json.loads(receipt.read_bytes())['previousVersion'], 'sites/' + h.SITE + '/versions/old')

    def test_never_published_site_gets_one_release_without_previous_references(self):
        with tempfile.TemporaryDirectory() as temp:
            package = Path(temp) / 'package'
            self.make_dist(package)
            calls, receipt = self.publication(package, first_publish=True)
            self.assertEqual(sum(method == 'POST' and '/releases?' in url for method, url in calls), 1)
            self.assertFalse(any(url.endswith('/versions/old') for _, url in calls))
            record = json.loads(receipt.read_bytes())
            self.assertEqual((record['previousRelease'], record['previousVersion']), (None, None))
            self.assertEqual(record['publicReadback'], 'passed')

    def test_current_release_is_absent_only_for_an_empty_complete_listing(self):
        for listing, expected in (({}, None), ({'releases': []}, None)):
            with self.subTest(listing=listing), patch.object(h, 'cloud', return_value=listing):
                self.assertIs(h.current('synthetic-token'), expected)
        for listing in ({'releases': [], 'nextPageToken': 'x'}, {'releases': 'x'},
                        {'releases': [{'type': 'SITE_DISABLE', 'name': 'sites/' + h.SITE + '/releases/x'}]},
                        {'releases': [{'type': 'SYNTHETIC_UNKNOWN', 'name': 'sites/' + h.SITE + '/releases/x',
                                       'version': {'name': 'sites/' + h.SITE + '/versions/x'}}]},
                        {'releases': [{'name': 'sites/' + h.SITE + '/releases/x',
                                       'version': {'name': 'sites/' + h.SITE + '/versions/x'}}]}):
            with self.subTest(listing=listing), patch.object(h, 'cloud', return_value=listing), \
                    self.assertRaises(ValueError):
                h.current('synthetic-token')

    def test_rollback_release_is_live_but_only_deploy_confirms_our_own_release(self):
        rollback = {'type': 'ROLLBACK', 'name': 'sites/' + h.SITE + '/releases/r',
                    'version': {'name': 'sites/' + h.SITE + '/versions/v'}}
        with patch.object(h, 'cloud', return_value={'releases': [rollback]}):
            self.assertEqual(h.current('synthetic-token'), rollback)
            with self.assertRaisesRegex(ValueError, 'current-release'):
                h.current('synthetic-token', ('DEPLOY',))
        # ロールバックのリリースでも版の名前の形式は同じ基準で検査する。
        with patch.object(h, 'cloud', return_value={'releases': [rollback | {'version': {'name': 'x'}}]}), \
                self.assertRaisesRegex(ValueError, 'version-name'):
            h.current('synthetic-token')

    def test_release_after_a_console_rollback_gets_the_same_settings_check_as_a_deploy(self):
        for release_type in ('DEPLOY', 'ROLLBACK'):
            with self.subTest(release_type=release_type, config='allowed'), tempfile.TemporaryDirectory() as temp:
                package = Path(temp) / 'package'
                self.make_dist(package)
                calls, receipt = self.publication(package, old_type=release_type, real_current=True)
                self.assertEqual(sum(method == 'POST' and '/releases?' in url for method, url in calls), 1)
                self.assertEqual(json.loads(receipt.read_bytes())['publicReadback'], 'passed')
            with self.subTest(release_type=release_type, config='not allowed'), tempfile.TemporaryDirectory() as temp:
                package = Path(temp) / 'package'
                self.make_dist(package)
                calls, receipt = self.publication(package, old_type=release_type, old_fallback='/privacy.html',
                                                  real_current=True, expect='hosting-settings-changed')
                self.assertFalse(any(method == 'POST' for method, _ in calls))

    def test_moved_release_foreign_upload_or_failed_upload_cannot_publish(self):
        for option in ('moved', 'upload_foreign', 'upload_failure'):
            with self.subTest(option=option), tempfile.TemporaryDirectory() as temp:
                package = Path(temp) / 'package'
                self.make_dist(package)
                calls, receipt = self.publication(package, **{option: True})
                self.assertFalse(any('/releases?' in url for _, url in calls))
                self.assertFalse(receipt.exists())

    def test_smoke_failure_preserves_published_receipt_without_retry_or_rollback(self):
        with tempfile.TemporaryDirectory() as temp:
            package = Path(temp) / 'package'
            self.make_dist(package)
            calls, receipt = self.publication(package, smoke_failure=True)
            self.assertEqual(sum('/releases?' in url for _, url in calls), 1)
            self.assertEqual(json.loads(receipt.read_bytes())['publicReadback'], 'pending')

    def test_lost_publish_response_retains_unknown_and_rollback_refs_without_retry(self):
        with tempfile.TemporaryDirectory() as temp:
            package = Path(temp) / 'package'
            self.make_dist(package)
            calls, receipt = self.publication(package, lost_ack=True)
            self.assertEqual(sum('/releases?' in url for _, url in calls), 1)
            record = json.loads(receipt.read_bytes())
            self.assertEqual(record['publishStatus'], 'unknown')
            self.assertEqual(record['previousVersion'], 'sites/' + h.SITE + '/versions/old')

    def test_public_smoke_requires_application_rejection_not_arbitrary_upstream_403(self):
        with tempfile.TemporaryDirectory() as temp:
            dist = self.make_dist(Path(temp))
            release = {'files': h.inventory(dist)}
            rest = hosting()
            mode = {'code': 'APP_CHECK_REQUIRED', 'cache': 'no-store, private'}
            def public(url):
                name = url.removeprefix(h.ORIGIN + '/')
                if name == 'api/mypage':
                    return 403, {'Cache-Control': mode['cache']}, h.canonical({'error': {'code': mode['code']}})
                if name == 'privacy_policy':
                    return mode.get('redirect', 302), {'Location': '/privacy'}, b''
                name = h.POLICY_PAGES.get('/' + name, name)
                if name == '':
                    name = 'index.html'
                if name in ('mypage', 'login'):
                    name = h.APP_SHELL
                headers = dict(rest['headers'][0]['headers'])
                if name.endswith('.html'):
                    headers['Content-Type'] = 'text/html; charset=utf-8'
                if mode.get('empty_policy') and url == h.ORIGIN + '/privacy':
                    name = 'index.html'
                if name.startswith('assets/'):
                    headers['Cache-Control'] = h.IMMUTABLE
                return 200, headers, (dist / name).read_bytes()
            with patch.object(h, 'http', side_effect=public):
                h.verify_public(release, rest)
                mode['redirect'] = 200
                with self.assertRaisesRegex(ValueError, 'public-policy-redirect'):
                    h.verify_public(release, rest)
                del mode['redirect']
                mode['empty_policy'] = True
                with self.assertRaisesRegex(ValueError, 'public-policy-html'):
                    h.verify_public(release, rest)
                del mode['empty_policy']
                mode['cache'] = 'private, no-store'
                h.verify_public(release, rest)
                for cache in ('private', 'no-store, private, public', 'max-age=60', ''):
                    mode['cache'] = cache
                    with self.subTest(cache=cache), self.assertRaises(ValueError):
                        h.verify_public(release, rest)
                mode['cache'] = 'no-store, private'
                mode['code'] = 'UPSTREAM_FORBIDDEN'
                with self.assertRaises(ValueError):
                    h.verify_public(release, rest)


if __name__ == '__main__':
    unittest.main()
