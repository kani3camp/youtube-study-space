"""backend_release.py(DEVバックエンド配備)と backend_identity.py が、競合・失敗時に正しく止まるかをテストする。

目的: イメージ以外の設定が変わる、競合した更新を上書きする、失敗時に自動で再試行や巻き戻しをする、といった配備の不具合を検出する。クラウド認証情報は使わない。
使われる場面: infra/mypage-platform/scripts/check-local.sh の `unittest discover`。CI GCP Terraform の terraform-tests(validate.sh 経由)で実行される。
失敗したとき: CI GCP Terraform が失敗し、PRをマージできない。
なくした場合: バックエンド配備スクリプトの安全装置が壊れても気づけなくなる。
"""
from copy import deepcopy
import json
from pathlib import Path
import subprocess
import tempfile
import unittest
from unittest.mock import patch

import backend_release as b
import backend_identity as identity


def environment():
    return {'GITHUB_REPOSITORY': b.c.REPOSITORY, 'GITHUB_REPOSITORY_ID': '340900071',
            'GITHUB_REPOSITORY_OWNER_ID': '54093651', 'GITHUB_ACTOR_ID': '54093651',
            'GITHUB_ACTOR': 'kani3camp', 'GITHUB_TRIGGERING_ACTOR': 'kani3camp',
            'GITHUB_EVENT_NAME': 'workflow_dispatch', 'GITHUB_RUN_ATTEMPT': '1',
            'GITHUB_REF': b.c.REF, 'GITHUB_WORKFLOW_REF': b.CALLER,
            'GITHUB_SHA': 'a' * 40, 'GITHUB_RUN_ID': '123',
            'MYPAGE_BACKEND_EXPECTED_SHA': 'a' * 40, 'MYPAGE_BACKEND_ACCESS_TOKEN': 'synthetic-token'}


def release():
    return {'image_source_sha': 'a' * 40, 'image_digest': b.runtime.REPOSITORY + '@sha256:' + 'b' * 64,
            'hosting_backend_host': 'mypage-api-eu5mhkcewq-et.a.run.app'}


def old_image():
    return b.runtime.REPOSITORY + '@sha256:' + 'c' * 64


def service(*, after=False):
    value = release()
    revision = 'mypage-api-00002-new' if after else 'mypage-api-00001-old'
    env = {'GOOGLE_CLOUD_PROJECT': b.c.PROJECT, 'MYPAGE_ENVIRONMENT': 'development',
           'MYPAGE_PROJECT_NUMBER': b.c.PROJECT_NUMBER, 'MYPAGE_PUBLIC_ORIGIN': b.hosting.ORIGIN,
           'MYPAGE_HOSTING_BACKEND_HOST': value['hosting_backend_host']}
    return {'name': b.live.SERVICE_NAME, 'uid': 'synthetic-uid', 'etag': 'new' if after else 'old',
            'generation': '2' if after else '1', 'observedGeneration': '2' if after else '1',
            'updateTime': '2026-10-26T01:00:01Z' if after else '2026-10-26T01:00:00Z',
            'uri': 'https://' + value['hosting_backend_host'],
            'terminalCondition': {'state': 'CONDITION_SUCCEEDED'},
            'latestReadyRevision': revision, 'latestCreatedRevision': revision,
            'traffic': [{'type': 'TRAFFIC_TARGET_ALLOCATION_TYPE_LATEST', 'percent': 100}],
            'trafficStatuses': [{'type': 'TRAFFIC_TARGET_ALLOCATION_TYPE_LATEST', 'percent': 100,
                                 'revision': revision}],
            'futureConfig': {'preserve': True}, 'ingress': 'INGRESS_TRAFFIC_ALL',
            'template': {'serviceAccount': b.c.EMAIL, 'scaling': {'maxInstanceCount': 1},
                         'containers': [{'image': value['image_digest'] if after else old_image(),
                                         'env': [{'name': k, 'value': v} for k, v in env.items()] +
                                         [{'name': 'MYPAGE_OAUTH_CLIENT_SECRET', 'valueSource': {
                                             'secretKeyRef': {'secret': 'synthetic-secret-ref', 'version': '1'}}}]}]}}


def v1service(*, after=False):
    api = service(after=after)
    return {'apiVersion': 'serving.knative.dev/v1', 'kind': 'Service',
            'metadata': {'uid': api['uid'], 'generation': int(api['generation']), 'name': 'mypage-api',
                         'namespace': b.c.PROJECT, 'resourceVersion': 'new-rv' if after else 'old-rv'},
            'spec': {'template': {'spec': {'containers': deepcopy(api['template']['containers'])}},
                     'preserve': {'future': True}},
            'status': {'latestReadyRevisionName': api['latestReadyRevision'],
                       'latestCreatedRevisionName': api['latestCreatedRevision'],
                       'conditions': [{'type': 'Ready', 'status': 'True'}]}}


class BackendReleaseTest(unittest.TestCase):
    def test_windows_bootstrap_supports_native_gh_executable(self):
        class Result:
            returncode = 0
            stdout = '{}'
        def which(name):
            return 'synthetic-gh.exe' if name == 'gh' else None
        with patch.object(identity.os, 'name', 'nt'), patch.object(identity.shutil, 'which', side_effect=which), \
             patch.object(identity.subprocess, 'run', return_value=Result()) as run:
            identity.command('gh', ['api', 'synthetic'])
            self.assertEqual(run.call_args.args[0][0], 'synthetic-gh.exe')


    def test_smoke_verifies_host_boundary_and_app_check_not_arbitrary_rejection(self):
        def response(url):
            direct = url.startswith('https://mypage-api-')
            return (400 if direct else 403, {'Cache-Control': 'private, no-store'},
                    json.dumps({'error': {'code': 'INVALID_REQUEST' if direct else 'APP_CHECK_REQUIRED'}}).encode())
        with patch.object(b, 'public_get', side_effect=response), \
             patch.object(b.hosting, 'http', return_value=(200, {}, b'<html>synthetic</html>')):
            b.smoke()
        for invalid in ((200, {}, b'{}'), (403, {'Cache-Control': 'no-store'}, b'{"error":{"code":"UNKNOWN"}}'),
                        (400, {'Cache-Control': 'no-store'}, b'upstream html')):
            with self.subTest(response=invalid), patch.object(b, 'public_get', return_value=invalid), \
                 self.assertRaises((ValueError, b.c.ContractError)):
                b.smoke()

    def test_new_identity_is_bound_to_exact_dev_source_actor_and_environment(self):
        condition = identity.condition()
        for text in ('assertion.ref == ' + json.dumps(b.c.REF),
                     'assertion.workflow_ref == ' + json.dumps(identity.CALLER),
                     'assertion.job_workflow_ref == ' + json.dumps(identity.REUSABLE),
                     'assertion.actor_id == "54093651"', 'assertion.run_attempt == "1"',
                     'assertion.event_name == "workflow_dispatch"',
                     'assertion.environment == "mypage-dev-backend"',
                     'assertion.workflow_sha == assertion.job_workflow_sha'):
            self.assertIn(text, condition)
        self.assertEqual(set(identity.PERMISSIONS), {'run.services.get', 'run.services.update'})
        self.assertNotIn('mypage-foundation', condition)
        self.assertLessEqual(len(condition), b.c.CONDITION_LIMIT)
        for absent in ('push', ' || ', '/ci.yml@'):
            self.assertNotIn(absent, condition)

    def test_rejects_unauthorized_context_before_any_cloud_access(self):
        b.context(environment())
        for key, value in [('GITHUB_REF', 'refs/heads/main'), ('GITHUB_ACTOR_ID', '0'),
                           ('GITHUB_RUN_ATTEMPT', '2'), ('GITHUB_EVENT_NAME', 'pull_request'),
                           ('GITHUB_EVENT_NAME', 'push'), ('GITHUB_WORKFLOW_REF', b.c.CALLER),
                           ('GITHUB_WORKFLOW_REF', b.c.workflow_ref('deploy-mypage-frontend.yml')),
                           ('MYPAGE_BACKEND_EXPECTED_SHA', 'b' * 40),
                           ('AWS_ACCESS_KEY_ID', 'synthetic-private')]:
            with self.subTest(key=key), self.assertRaises(ValueError):
                b.context(environment() | {key: value})

    def test_manual_release_resolves_exact_source_tag_without_json(self):
        given = environment()
        self.assertEqual(b.declaration(given)['image_digest'], '')
        prefix = b.REGISTRY.removeprefix('https://artifactregistry.googleapis.com/v1/') + '/versions/'
        with patch.object(b, 'registry_tag', return_value={'version': prefix + 'sha256:' + 'b' * 64}):
            self.assertEqual(b.declaration(given, 'synthetic-token')['image_digest'], release()['image_digest'])
        with patch.object(b, 'registry_tag', return_value={'version': prefix + 'sha256:' + 'bad'}), self.assertRaises(ValueError):
            b.declaration(given, 'synthetic-token')
        rollback = given | {'MYPAGE_BACKEND_IMAGE_SOURCE_SHA': 'f' * 40,
                            'MYPAGE_BACKEND_IMAGE_DIGEST': release()['image_digest']}
        b.context(rollback)

    def test_only_image_changes_and_original_resource_version_is_preserved(self):
        original = v1service()
        payload = b.payload(original, service(), release())
        expected = deepcopy(original)
        expected.pop('status')
        expected['spec']['template']['spec']['containers'][0]['image'] = release()['image_digest']
        self.assertEqual(payload, expected)
        self.assertEqual(original, v1service())
        self.assertEqual(payload['metadata']['resourceVersion'], 'old-rv')

    def test_new_revision_must_preserve_all_config_including_unknown_fields(self):
        b.validate_result(service(after=True), service(), release())
        changes = [lambda x: x['template']['containers'][0]['env'].pop(),
                   lambda x: x['template']['scaling'].update(maxInstanceCount=3),
                   lambda x: x['futureConfig'].update(preserve=False),
                   lambda x: x['template'].update(serviceAccount='other'),
                   lambda x: x.update(generation='3'),
                   lambda x: x['traffic'][0].update(percent=90)]
        for mutate in changes:
            after = service(after=True)
            mutate(after)
            with self.subTest(mutate=mutate), self.assertRaises(ValueError):
                b.validate_result(after, service(), release())

    def execute(self, *, moved=False, conflict=False, lost=False, unhealthy=False, smoke=False,
                service_unchanged=False):
        before = service(after=service_unchanged)
        after = deepcopy(before) if service_unchanged else service(after=True)
        if unhealthy:
            after['terminalCondition']['state'] = 'CONDITION_FAILED'
        service_calls = []
        live_gets = 0
        with tempfile.TemporaryDirectory() as directory:
            env = environment() | {'RUNNER_TEMP': directory}
            path = Path(directory) / 'mypage-backend-release-record.json'

            def live_request(_token, _url):
                nonlocal live_gets
                live_gets += 1
                if moved and live_gets == 2:
                    return before | {'etag': 'foreign'}
                return after if service_calls else before

            def v1request(token, body=None):
                if body is None:
                    return v1service(after=bool(service_calls) or service_unchanged)
                service_calls.append(deepcopy(body))
                self.assertTrue(path.is_file())
                self.assertEqual(json.loads(path.read_bytes())['publishStatus'], 'unknown')
                if conflict or lost:
                    raise ValueError('synthetic-conflict' if conflict else 'synthetic-lost-response')
                return v1service(after=True)

            def no_job_access(*_args, **_kwargs):
                raise AssertionError('The API release must never read or update the maintenance Job')

            host = {'name': 'sites/test--study-space/releases/old',
                    'version': {'name': 'sites/test--study-space/versions/old'}}
            with patch.object(b, 'declaration', return_value=release()), patch.object(b, 'verify_source'), \
                 patch.object(b, 'registry'), patch.object(b.hosting, 'verify_head'), \
                 patch.object(b.hosting, 'current', return_value=host), \
                 patch.object(b.live, 'request', side_effect=live_request), \
                 patch.object(b.v1, 'request', side_effect=v1request), \
                 patch('urllib.request.OpenerDirector.open', side_effect=no_job_access), \
                 patch.object(b, 'smoke', side_effect=ValueError('synthetic-smoke') if smoke else None):
                if any((moved, conflict, lost, unhealthy, smoke)):
                    with self.assertRaises(ValueError):
                        b.deploy(env)
                else:
                    b.deploy(env)
            record = json.loads(path.read_bytes()) if path.exists() else None
        return service_calls, record

    def test_release_updates_once_and_records_revision_digest_pair(self):
        calls, record = self.execute()
        self.assertEqual(len(calls), 1)
        self.assertEqual(record['publishStatus'], 'confirmed')
        self.assertEqual(record['publicReadback'], 'passed')
        self.assertNotIn('stateReadback', record)
        self.assertEqual(record['previousImageDigest'], old_image())
        self.assertEqual(record['schemaVersion'], 4)
        self.assertFalse(any(key.startswith('maintenanceJob') for key in record))

    def test_unchanged_service_is_recorded_without_any_write(self):
        calls, record = self.execute(service_unchanged=True)
        self.assertEqual(calls, [])
        self.assertEqual(record['publishStatus'], 'unchanged')
        self.assertEqual(record['publicReadback'], 'passed')

    def test_competing_configuration_prevents_write(self):
        calls, record = self.execute(moved=True)
        self.assertEqual(calls, [])
        self.assertIsNone(record)

    def test_conflict_and_lost_response_never_retry_and_preserve_recovery_record(self):
        for option in ('conflict', 'lost'):
            with self.subTest(option=option):
                calls, record = self.execute(**{option: True})
                self.assertEqual(len(calls), 1)
                self.assertEqual(record['publishStatus'], 'unknown')
                self.assertEqual(record['previousRevision'], 'mypage-api-00001-old')

    def test_unhealthy_or_failed_smoke_stops_without_rollback(self):
        for option in ('unhealthy', 'smoke'):
            with self.subTest(option=option):
                calls, record = self.execute(**{option: True})
                self.assertEqual(len(calls), 1)
                self.assertEqual(record['publicReadback'], 'pending')
                self.assertNotIn('stateReadback', record)


class RollbackSourceTest(unittest.TestCase):
    """実際の git リポジトリで、deploy-existing が選べる版の条件を確かめる。"""

    def setUp(self):
        directory = tempfile.TemporaryDirectory()
        self.addCleanup(directory.cleanup)
        self.directory = Path(directory.name)
        self.repo = self.directory / 'repo'
        self.repo.mkdir()
        self.git('init', '-q', '-b', 'dev')
        # 現行ソースを使い、目印と実装のずれもここで検出する。
        self.files = {path: (b.ROOT / path).read_text(encoding='utf-8')
                      for _, path, _ in b.ROLLBACK_FLOOR}

    def git(self, *args, cwd=None):
        identity_args = ('-c', 'user.name=test', '-c', 'user.email=test@example.invalid',
                         '-c', 'commit.gpgsign=false', '-c', 'core.hooksPath=/dev/null')
        return subprocess.run(['git', *identity_args, *args], cwd=cwd or self.repo, check=True,
                              stdout=subprocess.PIPE, stderr=subprocess.PIPE).stdout.decode().strip()

    def commit(self, *labels, note='', omit=None):
        """labels の条件だけを満たす版を作る。満たさない条件の目印は、コメントと文字列にだけ残す。"""
        for label, path, marker in b.ROLLBACK_FLOOR:
            target = self.repo / path
            target.parent.mkdir(parents=True, exist_ok=True)
            text = self.files[path]
            self.assertIn(marker, text)
            if label not in labels:
                text = text.replace(marker, '_ = 0')
                text += '\n// ' + marker + '\n/*\n' + marker + '\n*/\nvar _ = `' + marker + '`\nvar _ = "' + marker + '"\n'
            target.write_text(text, encoding='utf-8')
            if path == omit:
                target.unlink()
        (self.repo / 'note').write_text(note, encoding='utf-8')
        self.git('add', '-A')
        self.git('commit', '-q', '--allow-empty', '-m', 'synthetic')
        return self.git('rev-parse', 'HEAD')

    def verify(self, source, head, *, repo=None):
        env = environment() | {'GITHUB_SHA': head}
        with patch.object(b, 'ROOT', repo or self.repo), patch.object(b.hosting, 'verify_head') as verify_head:
            b.verify_source(env, release() | {'image_source_sha': source})
        verify_head.assert_called_once_with(env)

    def refused(self, label, source, head, **options):
        with self.assertRaisesRegex(ValueError, '^' + label + '$'):
            self.verify(source, head, **options)

    def test_rollback_requires_both_formats_in_the_source_itself(self):
        login, support = 'backend-rollback-login-format', 'backend-rollback-support-format'
        self.assertEqual({label for label, _, _ in b.ROLLBACK_FLOOR}, {login, support})
        neither = self.commit()
        login_only = self.commit(login)
        both = self.commit(login, support)
        support_only = self.commit(support)
        head = self.commit(login, support, note='head')
        self.verify(both, head)
        self.refused(login, neither, head)
        self.refused(support, login_only, head)
        self.refused(login, support_only, head)

    def test_every_floor_marker_is_required(self):
        labels = {label for label, _, _ in b.ROLLBACK_FLOOR}
        for label, path, marker in b.ROLLBACK_FLOOR:
            with self.subTest(path=path):
                missing_file = self.commit(*labels, note=path, omit=path)
                self.commit(*labels)
                (self.repo / path).write_text(self.files[path].replace(marker, '_ = 0'), encoding='utf-8')
                self.git('commit', '-q', '-am', 'synthetic')
                missing_marker = self.git('rev-parse', 'HEAD')
                head = self.commit(*labels, note='head ' + path)
                self.refused(label, missing_file, head)
                self.refused(label, missing_marker, head)

    def test_formats_picked_into_another_branch_are_accepted_without_the_original_commits(self):
        labels = {label for label, _, _ in b.ROLLBACK_FLOOR}
        base = self.commit()
        original = self.commit(*labels)
        self.git('switch', '-q', '-c', 'main', base)
        unrelated = self.commit(note='main')
        self.git('cherry-pick', '--strategy-option=theirs', original)
        picked = self.git('rev-parse', 'HEAD')
        head = self.commit(*labels, note='head')
        self.assertNotEqual(picked, original)
        self.verify(picked, head)
        self.refused('backend-rollback-login-format', unrelated, head)
        # 両方の書式があっても、実行 ref の履歴にない版は選べない。
        self.refused('backend-rollback-not-ancestor', original, head)

    def test_incomplete_or_unreadable_history_is_refused_without_fetching(self):
        labels = {label for label, _, _ in b.ROLLBACK_FLOOR}
        source = self.commit(*labels)
        head = self.commit(*labels, note='head')
        url = self.repo.as_uri()
        shallow = self.directory / 'shallow'
        self.git('clone', '-q', '--depth=2', '--branch=dev', url, str(shallow))
        # depth=2 なので両方の版が手元にあり、祖先の判定だけなら通ってしまう。
        (shallow / '.git/shallow').write_text(source + '\n', encoding='utf-8')
        self.refused('backend-rollback-history', source, head, repo=shallow)

        full = self.directory / 'full'
        self.git('clone', '-q', '--branch=dev', url, str(full))
        self.verify(source, head, repo=full)
        self.assertFalse((full / '.git/shallow').exists())
        # 取り寄せ元にしかない版は、取り寄せずに断る。
        self.git('switch', '-q', '-c', 'later')
        later = self.commit(*labels, note='later')
        self.refused('backend-rollback-source-missing', later, head, repo=full)
        self.refused('backend-rollback-source-missing', 'f' * 40, head, repo=full)
        self.refused('backend-rollback-history', source, 'f' * 40, repo=full)
        # 取り寄せ元へつながらなくても、手元の履歴だけで判定できる。
        self.git('remote', 'set-url', 'origin', (self.directory / 'gone').as_uri(), cwd=full)
        self.verify(source, head, repo=full)

        outside = self.directory / 'outside'
        outside.mkdir()
        with patch.dict('os.environ', {'GIT_CEILING_DIRECTORIES': str(self.directory)}):
            self.refused('backend-rollback-history', source, head, repo=outside)
        for error in (subprocess.TimeoutExpired('git', 1), FileNotFoundError('git')):
            with self.subTest(error=error), patch.object(b.subprocess, 'run', side_effect=error):
                self.refused('backend-rollback-git', source, head)

    def test_deploying_the_branch_head_does_not_inspect_history(self):
        with patch.object(b.subprocess, 'run', side_effect=AssertionError('unexpected git')):
            self.verify('a' * 40, 'a' * 40)


if __name__ == '__main__':
    unittest.main()
