"""operator_release.py(Operator imageを使うJobの配備)と operator_identity.py が、競合・失敗時に正しく止まるかをテストする。

目的: イメージ以外の設定が変わる、対象外のJobを更新する、Jobの一部だけを黙って更新する、競合した更新を上書きする、といった配備の不具合を検出する。クラウド認証情報は使わない。
使われる場面: infra/mypage-platform/scripts/check-local.sh の `unittest discover`。CI GCP Terraform の terraform-tests(validate.sh 経由)で実行される。.github/scripts/test_ci_deploy_workflows.py にも名前が出てくる。
失敗したとき: CI GCP Terraform が失敗し、PRをマージできない。
なくした場合: オペレーター配備スクリプトの安全装置が壊れても気づけなくなる。構造は test_backend_release.py と似ている。
"""
from copy import deepcopy
import json
from pathlib import Path
import tempfile
import unittest
from unittest.mock import patch

import operator_identity as identity
import operator_release as o


def environment():
    return {'GITHUB_REPOSITORY': o.c.REPOSITORY, 'GITHUB_REPOSITORY_ID': '340900071',
            'GITHUB_REPOSITORY_OWNER_ID': '54093651', 'GITHUB_ACTOR_ID': '54093651',
            'GITHUB_ACTOR': 'kani3camp', 'GITHUB_TRIGGERING_ACTOR': 'kani3camp',
            'GITHUB_EVENT_NAME': 'workflow_dispatch', 'GITHUB_RUN_ATTEMPT': '1',
            'GITHUB_REF': o.c.REF, 'GITHUB_WORKFLOW_REF': o.CALLER,
            'GITHUB_SHA': 'a' * 40, 'GITHUB_RUN_ID': '123',
            'MYPAGE_OPERATOR_EXPECTED_SHA': 'a' * 40, 'MYPAGE_OPERATOR_ACCESS_TOKEN': 'synthetic-token',
            'GITHUB_TOKEN': 'synthetic-github'}


def release():
    return {'image_source_sha': 'a' * 40,
            'image_digest': o.runtime.OPERATOR_REPOSITORY + '@sha256:' + 'b' * 64}


def legacy_image():
    # Before the first operator release, the Job still points at the API-bundled package.
    return o.runtime.REPOSITORY + '@sha256:' + 'c' * 64


MAINTENANCE = 'mypage-maintenance-operator'


def built_source():
    # The source files of a commit whose operator image contains /app/mypage-metadata-cleanup.
    root = Path(o.__file__).resolve().parents[3]
    return {o.METADATA_COMMAND_SOURCE: 'package main\n',
            o.OPERATOR_DOCKERFILE: (root / o.OPERATOR_DOCKERFILE).read_text()}


def job(*, after=False, image=None, name=MAINTENANCE):
    spec = o.JOBS[name]
    container = {
        'image': release()['image_digest'] if after else (image or legacy_image()),
        'command': list(spec['command']),
        'args': list(spec['args']),
        'resources': {'limits': {'cpu': '1', 'memory': '512Mi'}},
        'env': [
            {'name': 'GOOGLE_CLOUD_PROJECT', 'value': o.c.PROJECT},
            {'name': 'MYPAGE_ENVIRONMENT', 'value': 'development'},
        ],
    }
    return {
        'name': o.JOB_NAMES[name],
        'uid': 'synthetic-job-uid-' + name,
        'etag': 'new-job-etag' if after else 'old-job-etag',
        'generation': '2' if after else '1',
        'observedGeneration': '2' if after else '1',
        'updateTime': '2026-10-26T01:00:01Z' if after else '2026-10-26T01:00:00Z',
        'launchStage': 'GA',
        'labels': {'goog-terraform-provisioned': 'true', 'preserve': 'label'},
        'annotations': {'preserve': 'annotation'},
        'client': 'terraform',
        'clientVersion': '8.5.0',
        'executionCount': 8 if after else 7,
        'latestCreatedExecution': {'name': 'executions/new' if after else 'executions/old'},
        'reconciling': False,
        'terminalCondition': {'state': 'CONDITION_SUCCEEDED'},
        'template': {
            'taskCount': 1,
            'parallelism': 1,
            'template': {
                'serviceAccount': spec['serviceAccount'],
                'maxRetries': 0,
                'timeout': spec['timeout'],
                'executionEnvironment': 'EXECUTION_ENVIRONMENT_GEN2',
                'containers': [container],
            },
        },
    }


class OperatorReleaseTest(unittest.TestCase):
    def test_rejects_unauthorized_context_before_any_cloud_access(self):
        o.context(environment())
        for key, value in [('GITHUB_REF', 'refs/heads/main'), ('GITHUB_ACTOR_ID', '0'),
                           ('GITHUB_RUN_ATTEMPT', '2'), ('GITHUB_EVENT_NAME', 'push'),
                           ('GITHUB_EVENT_NAME', 'pull_request'),
                           ('GITHUB_WORKFLOW_REF', o.c.CALLER),
                           ('GITHUB_WORKFLOW_REF', o.c.workflow_ref('deploy-mypage-api.yml')),
                           ('MYPAGE_OPERATOR_EXPECTED_SHA', 'b' * 40),
                           ('AWS_ACCESS_KEY_ID', 'synthetic-private')]:
            with self.subTest(key=key, value=value), self.assertRaises(ValueError):
                o.context(environment() | {key: value})

    def test_identity_is_bound_to_the_manual_operator_workflow_only(self):
        condition = identity.condition()
        for text in ('assertion.ref == ' + json.dumps(o.c.REF),
                     'assertion.workflow_ref == ' + json.dumps(o.CALLER),
                     'assertion.job_workflow_ref == ' + json.dumps(o.REUSABLE),
                     'assertion.actor_id == "54093651"', 'assertion.run_attempt == "1"',
                     'assertion.event_name == "workflow_dispatch"',
                     'assertion.environment == "mypage-dev-operator"',
                     'assertion.workflow_sha == assertion.job_workflow_sha'):
            self.assertIn(text, condition)
        self.assertLessEqual(len(condition), o.c.CONDITION_LIMIT)
        for absent in ('push', 'pull_request', 'mypage-backend-authenticated.yml', ' || '):
            self.assertNotIn(absent, condition)
        workflow = Path(o.__file__).resolve().parents[3] / '.github/workflows/mypage-operator-authenticated.yml'
        self.assertTrue(o.REUSABLE.startswith(o.c.WORKFLOWS + workflow.name + '@'))

    def test_release_target_must_be_the_dedicated_operator_package(self):
        env = environment() | {'MYPAGE_OPERATOR_IMAGE_SOURCE_SHA': 'f' * 40}
        o.context(env | {'MYPAGE_OPERATOR_IMAGE_DIGEST': release()['image_digest']})
        for digest in (legacy_image(), '', o.runtime.OPERATOR_REPOSITORY + ':latest'):
            with self.subTest(digest=digest), self.assertRaises(ValueError):
                o.context(env | {'MYPAGE_OPERATOR_IMAGE_DIGEST': digest})

    def test_manual_release_resolves_exact_source_tag_of_operator_package(self):
        given = environment()
        self.assertEqual(o.declaration(given)['image_digest'], '')
        prefix = o.PACKAGE + '/versions/'
        with patch.object(o, 'registry_tag', return_value={'version': prefix + 'sha256:' + 'b' * 64}):
            self.assertEqual(o.declaration(given, 'synthetic-token')['image_digest'], release()['image_digest'])
        api_package = prefix.replace('/mypage-maintenance-operator/', '/mypage-api/')
        for version in (prefix + 'sha256:bad', api_package + 'sha256:' + 'b' * 64):
            with self.subTest(version=version), \
                 patch.object(o, 'registry_tag', return_value={'version': version}), \
                 self.assertRaises(ValueError):
                o.declaration(given, 'synthetic-token')

    def test_job_payload_preserves_all_writable_config_and_changes_only_image(self):
        before = job()
        payload = o.job_payload(before, release())
        expected = o.job_mutable_configuration(before)
        expected['etag'] = 'old-job-etag'
        expected['template']['template']['containers'][0]['image'] = release()['image_digest']
        self.assertEqual(payload, expected)
        self.assertEqual(payload['labels'], before['labels'])
        self.assertEqual(payload['annotations'], before['annotations'])
        for output in ('executionCount', 'latestCreatedExecution', 'generation',
                       'startExecutionToken', 'runExecutionToken'):
            self.assertNotIn(output, payload)
        self.assertEqual(before, job())

        # Output-only execution metadata may change independently of Job config.
        o.validate_job_result(job(after=True), before, release())
        for mutate in (
            lambda x: x['template']['template'].update(serviceAccount='other'),
            lambda x: x['template']['template']['containers'][0]['env'].pop(),
            lambda x: x['labels'].update(preserve='changed'),
            lambda x: x.update(generation='3'),
            lambda x: x.update(uid='other-job'),
        ):
            after = job(after=True)
            mutate(after)
            with self.subTest(mutate=mutate), self.assertRaises(ValueError):
                o.validate_job_result(after, before, release())

    def test_current_job_image_must_be_a_known_package(self):
        o.job_baseline(job(), release())
        o.job_baseline(job(image=o.runtime.OPERATOR_REPOSITORY + '@sha256:' + 'd' * 64), release())
        with self.assertRaises(ValueError):
            o.job_baseline(job(image=o.runtime.IMAGE_REGISTRY + 'other@sha256:' + 'd' * 64), release())

    def test_job_wait_tolerates_stale_get_until_generation_advances(self):
        operation = {'name': 'projects/' + o.c.PROJECT + '/locations/' + o.c.REGION + '/operations/synthetic',
                     'done': True}
        with patch.object(o, 'job_request', side_effect=[job(), job(after=True)]) as request, \
             patch.object(o.time, 'sleep'):
            self.assertEqual(o.wait_job_update('token', operation, job(), release()), job(after=True))
        self.assertEqual(request.call_count, 2)

    def test_job_wait_reads_only_the_job_never_the_project_operation(self):
        # The PATCH returns a pending LRO; the Operator SA cannot read project operations.
        operation = {'name': 'projects/' + o.c.PROJECT + '/locations/' + o.c.REGION + '/operations/synthetic',
                     'done': False}
        urls = []

        def request(token, body=None, *, url=o.JOB_URL, missing_ok=False, timeout=o.REQUEST_TIMEOUT_SECONDS):
            urls.append(url)
            return job(after=len(urls) >= 3) | ({'reconciling': True} if len(urls) == 3 else {})

        with patch.object(o, 'job_request', side_effect=request), patch.object(o.time, 'sleep'):
            self.assertEqual(o.wait_job_update('token', operation, job(), release()), job(after=True))
        self.assertEqual(urls, [o.JOB_URL] * 4)
        with self.assertRaisesRegex(ValueError, 'operator-job-url'):
            o.job_request('token', url='https://run.googleapis.com/v2/' + operation['name'])
        with self.assertRaisesRegex(ValueError, 'operator-job-operation'):
            o.wait_job_update('token', operation | {'error': {'code': 9}}, job(), release())

    def test_job_wait_rejects_failed_mismatched_or_stalled_updates_without_the_lro(self):
        # Without LRO polling, the Job readback is the only completion signal.
        operation = {'name': 'projects/' + o.c.PROJECT + '/locations/' + o.c.REGION + '/operations/synthetic',
                     'done': False}
        for name, final in (
                ('failed', job(after=True) | {'terminalCondition': {'state': 'CONDITION_FAILED'}}),
                ('observed-generation', job(after=True) | {'observedGeneration': '1'}),
                ('skipped-generation', job(after=True) | {'generation': '3', 'observedGeneration': '3'}),
                ('replaced-job', job(after=True) | {'uid': 'other-uid'})):
            with self.subTest(name=name), patch.object(o, 'job_request', return_value=final), \
                 patch.object(o.time, 'sleep'), self.assertRaises(ValueError):
                o.wait_job_update('token', operation, job(), release())
        for name, stalled in (('generation', job()), ('reconciling', job(after=True) | {'reconciling': True})):
            clock = iter(range(0, 1000, 100))
            with self.subTest(stalled=name), patch.object(o, 'job_request', return_value=stalled), \
                 patch.object(o.time, 'sleep'), patch.object(o.time, 'monotonic', side_effect=lambda: next(clock)), \
                 self.assertRaisesRegex(ValueError, 'operator-job-ready-timeout'):
                o.wait_job_update('token', operation, job(), release())

    def execute(self, *, moved=None, unchanged=(), superseded=False, without=None, missing=None,
                source_files=None, advance=None, error=None):
        """Run deploy() against fake Jobs. unchanged lists Jobs already serving the target image.

        advance(kind, name, timeout) returns the seconds a request takes on the fake clock
        (kind is head, git, get or patch). Every request's timeout must end by the deadline.
        """
        start = 1000.0
        now = [start]

        def tick(kind, name, timeout):
            self.assertLessEqual(timeout, start + o.DEPLOY_BUDGET_SECONDS - now[0])
            if advance:
                now[0] += advance(kind, name, timeout)

        before_jobs = {name: job(after=name in unchanged, name=name) for name in o.JOBS}
        after_jobs = {name: deepcopy(before_jobs[name]) if name in unchanged else job(after=True, name=name)
                      for name in o.JOBS}
        written, gets = [], {name: 0 for name in o.JOBS}
        by_url = {url: name for name, url in o.JOB_URLS.items()}
        by_patch = {url: name for name, url in o.JOB_PATCH_URLS.items()}
        with tempfile.TemporaryDirectory() as directory:
            env = environment() | {'RUNNER_TEMP': directory}
            if without:
                env.pop(without)
            path = Path(directory) / 'mypage-operator-release-record.json'

            def github(url, *, token=None, github=False, timeout=None):
                # The real branch HEAD check runs; only the HTTP transport is fake.
                self.assertTrue(0 < timeout <= o.GITHUB_TIMEOUT_SECONDS)
                tick('head', None, timeout)
                self.assertTrue(github and token == 'synthetic-github')
                self.assertTrue(url.endswith('/git/ref/heads/' + o.c.REF.removeprefix('refs/heads/')))
                return 200, {}, json.dumps({'object': {'sha': env['GITHUB_SHA']}}).encode()

            def jobrequest(token, body=None, *, url=o.JOB_URL, missing_ok=False, timeout=o.REQUEST_TIMEOUT_SECONDS):
                self.assertTrue(0 < timeout <= o.REQUEST_TIMEOUT_SECONDS)
                tick('patch' if body is not None else 'get', by_patch.get(url) or by_url.get(url), timeout)
                if body is not None:
                    name = by_patch[url]
                    entry = next(item for item in json.loads(path.read_bytes())['jobs'] if item['name'] == name)
                    self.assertEqual(entry['status'], 'pending')
                    self.assertEqual(body['name'], o.JOB_NAMES[name])
                    written.append((name, deepcopy(body)))
                    return {'name': 'projects/' + o.c.PROJECT + '/locations/' + o.c.REGION +
                            '/operations/synthetic', 'done': True}
                name = by_url[url]
                gets[name] += 1
                if name == missing:
                    self.assertTrue(missing_ok)
                    return None
                if name == moved and gets[name] == 2:
                    return before_jobs[name] | {'labels': {'foreign': 'change'}}
                done = any(item[0] == name for item in written)
                value = deepcopy(after_jobs[name] if done else before_jobs[name])
                if superseded and name == MAINTENANCE and done and gets[name] >= 4:
                    value['labels'] = {'foreign': 'change'}
                # An execution may change output-only counters at any time.
                value['executionCount'] += 10
                value['latestCreatedExecution'] = {'name': 'executions/concurrent'}
                return value

            files = source_files if source_files is not None else built_source()

            def git(args, timeout=None):
                # Only the git transport is fake; verify_metadata_command reads the source as in CI.
                self.assertTrue(0 < timeout <= o.GIT_TIMEOUT_SECONDS)
                tick('git', None, timeout)
                command, target = args[0], args[-1]
                sha, _, name = target.partition(':')
                self.assertEqual(sha, release()['image_source_sha'])
                if name not in files:
                    return 128, b''
                return 0, (b'' if command == 'cat-file' else files[name].encode())

            with patch.object(o, 'declaration', return_value=release()), \
                 patch.object(o, 'registry'), patch.object(o.hosting, 'http', side_effect=github), \
                 patch.object(o, 'git_source', side_effect=git), \
                 patch.object(o.time, 'monotonic', side_effect=lambda: now[0]), \
                 patch.object(o, 'job_request', side_effect=jobrequest), patch.object(o.time, 'sleep'):
                if error:
                    with self.assertRaisesRegex(ValueError, error):
                        o.deploy(env)
                elif moved or superseded or without or missing or source_files is not None:
                    with self.assertRaises(ValueError):
                        o.deploy(env)
                else:
                    o.deploy(env)
            record = json.loads(path.read_bytes()) if path.exists() else None
        return written, record

    def test_release_updates_every_operator_job_once_and_records_previous_images(self):
        written, record = self.execute()
        self.assertEqual([name for name, _ in written], list(o.JOBS))
        self.assertEqual(list(o.JOBS), [MAINTENANCE, 'mypage-metadata-cleanup', 'mypage-metadata-health'])
        for name, body in written:
            container = body['template']['template']['containers'][0]
            self.assertEqual(container['image'], release()['image_digest'])
            self.assertEqual(container['command'], o.JOBS[name]['command'])
            self.assertEqual(container['args'], o.JOBS[name]['args'])
        self.assertEqual(record['schemaVersion'], 2)
        self.assertEqual(record['readback'], 'passed')
        self.assertEqual(record['imageDigest'], release()['image_digest'])
        self.assertEqual(record['jobs'], [{'name': name, 'previousImageDigest': legacy_image(),
                                           'previousGeneration': '1', 'status': 'confirmed'} for name in o.JOBS])

    def test_release_updates_only_jobs_that_do_not_serve_the_target(self):
        # After Terraform creates the metadata Jobs with the API bootstrap image,
        # the maintenance Job may already serve the target image.
        written, record = self.execute(unchanged=(MAINTENANCE,))
        self.assertEqual([name for name, _ in written], ['mypage-metadata-cleanup', 'mypage-metadata-health'])
        self.assertEqual([entry['status'] for entry in record['jobs']], ['unchanged', 'confirmed', 'confirmed'])
        self.assertEqual(record['readback'], 'passed')

    def test_unchanged_jobs_are_recorded_without_write(self):
        written, record = self.execute(unchanged=tuple(o.JOBS))
        self.assertEqual(written, [])
        self.assertEqual([entry['status'] for entry in record['jobs']], ['unchanged'] * 3)
        self.assertEqual(record['readback'], 'passed')

    def test_missing_job_stops_before_any_write_or_record(self):
        for name in o.JOBS:
            with self.subTest(missing=name):
                written, record = self.execute(missing=name)
                self.assertEqual(written, [])
                self.assertIsNone(record)

    def test_missing_github_token_stops_before_any_job_write(self):
        written, record = self.execute(without='GITHUB_TOKEN')
        self.assertEqual(written, [])
        self.assertIsNone(record)

    def test_competing_job_change_prevents_write_and_late_change_fails_readback(self):
        written, record = self.execute(moved=MAINTENANCE)
        self.assertEqual(written, [])
        self.assertEqual([entry['status'] for entry in record['jobs']], ['pending'] * 3)
        # A change to a later Job stops before its write; earlier Jobs stay confirmed.
        written, record = self.execute(moved='mypage-metadata-health')
        self.assertEqual([name for name, _ in written], [MAINTENANCE, 'mypage-metadata-cleanup'])
        self.assertEqual([entry['status'] for entry in record['jobs']], ['confirmed', 'confirmed', 'pending'])
        self.assertEqual(record['readback'], 'pending')
        written, record = self.execute(superseded=True)
        self.assertEqual(len(written), 3)
        self.assertEqual(record['readback'], 'pending')

    def test_operator_image_without_the_metadata_command_is_rejected_before_any_write(self):
        dockerfile = built_source()[o.OPERATOR_DOCKERFILE]
        for name, files in (
            ('no-command-package', {o.OPERATOR_DOCKERFILE: dockerfile}),
            ('not-built', {o.METADATA_COMMAND_SOURCE: 'package main\n',
                           o.OPERATOR_DOCKERFILE: dockerfile.replace(o.METADATA_BUILD_LINES[0], '')}),
            ('not-copied', {o.METADATA_COMMAND_SOURCE: 'package main\n',
                            o.OPERATOR_DOCKERFILE: dockerfile.replace(o.METADATA_BUILD_LINES[1], '')}),
            ('no-dockerfile', {o.METADATA_COMMAND_SOURCE: 'package main\n'}),
        ):
            with self.subTest(source=name):
                written, record = self.execute(source_files=files)
                self.assertEqual(written, [])
                self.assertIsNone(record)
        # The current operator Dockerfile builds and ships the command.
        for line in o.METADATA_BUILD_LINES:
            self.assertIn(line, dockerfile)

    def test_no_job_is_patched_once_the_shared_budget_is_too_short(self):
        # The write window ends FINAL_RESERVE_SECONDS before the deadline.
        window = o.DEPLOY_BUDGET_SECONDS - o.FINAL_RESERVE_SECONDS
        # The first Job's write uses most of the window; the next PATCH would start
        # without time left to confirm it, so the release stops before writing it.
        written, record = self.execute(
            advance=lambda kind, name, timeout: window - o.MIN_WRITE_SECONDS + 1 if kind == 'patch' else 0,
            error='^operator-deploy-budget$')
        self.assertEqual([name for name, _ in written], [MAINTENANCE])
        self.assertEqual([entry['status'] for entry in record['jobs']], ['confirmed', 'pending', 'pending'])
        self.assertEqual(record['readback'], 'pending')
        # Slow pre-checks (inside the same deadline) leave no room for a write:
        # the release stops with every Job untouched and its recovery record saved.
        written, record = self.execute(
            advance=lambda kind, name, timeout: (window - o.MIN_WRITE_SECONDS) / 2 + 1 if kind == 'git' else 0,
            error='^operator-deploy-budget$')
        self.assertEqual(written, [])
        self.assertEqual([entry['status'] for entry in record['jobs']], ['pending'] * 3)
        # Pre-checks that pass the deadline stop before the record exists.
        written, record = self.execute(
            advance=lambda kind, name, timeout: o.DEPLOY_BUDGET_SECONDS if kind == 'head' else 0,
            error='^operator-deploy-budget$')
        self.assertEqual(written, [])
        self.assertIsNone(record)
        with self.assertRaisesRegex(ValueError, '^operator-deploy-budget$'), \
             patch.object(o.time, 'monotonic', return_value=1000.0 + o.DEPLOY_BUDGET_SECONDS - 1):
            o.start_job_update('token', job(), release(), 1000.0 + o.DEPLOY_BUDGET_SECONDS)

    def test_final_readback_fits_in_the_reserve_even_when_every_request_uses_its_timeout(self):
        # Writes that run up to the end of the write window still leave the final
        # readback (all Jobs and the branch HEAD) its worst case before the deadline.
        window = o.DEPLOY_BUDGET_SECONDS - o.FINAL_RESERVE_SECONDS
        state = {'writes': 0, 'heads': 0}

        def advance(kind, name, timeout):
            if kind == 'head':
                state['heads'] += 1
            if kind == 'patch':
                state['writes'] += 1
                # The last write is confirmed just before the write window closes.
                return (window - o.MIN_WRITE_SECONDS) / 2 if state['writes'] < 3 else 0
            final = state['writes'] == 3 and (kind == 'get' or state['heads'] == 2)
            return timeout if final else 0

        written, record = self.execute(advance=advance)
        self.assertEqual(len(written), 3)
        self.assertEqual(record['readback'], 'passed')
        self.assertGreaterEqual(o.FINAL_RESERVE_SECONDS,
                                len(o.JOBS) * o.REQUEST_TIMEOUT_SECONDS + o.GITHUB_TIMEOUT_SECONDS)
        # The whole step, with the reserve, stays inside the job's 10-minute limit
        # and the 600-second deployer token, leaving time for checkout, auth and upload.
        self.assertLessEqual(o.DEPLOY_BUDGET_SECONDS + 60, 600)
        guide = (Path(o.hosting.ROOT) / 'docs/mypage/release/backend-ci.md').read_text(encoding='utf-8')
        self.assertIn('合わせて ' + str(o.DEPLOY_BUDGET_SECONDS) + ' 秒', guide)
        self.assertIn('最後の ' + str(o.FINAL_RESERVE_SECONDS) + ' 秒', guide)

    def test_job_requests_use_at_most_the_remaining_budget(self):
        with patch.object(o.time, 'monotonic', return_value=100.0):
            self.assertEqual(o.remaining(105.0, 'operator-deploy-budget'), 5.0)
            self.assertEqual(o.remaining(1000.0, 'operator-deploy-budget'), o.REQUEST_TIMEOUT_SECONDS)
            with self.assertRaisesRegex(ValueError, '^operator-job-ready-timeout$'):
                o.remaining(100.0, 'operator-job-ready-timeout')
        for timeout in (0, -1, o.REQUEST_TIMEOUT_SECONDS + 1):
            with self.subTest(timeout=timeout), self.assertRaisesRegex(ValueError, '^operator-job-timeout$'):
                o.job_request('token', url=o.JOB_URL, timeout=timeout)

    def test_each_job_baseline_requires_its_own_terraform_owned_configuration(self):
        for name in o.JOBS:
            o.job_baseline(job(name=name), release())
        cleanup, health = 'mypage-metadata-cleanup', 'mypage-metadata-health'
        for name, mutate in (
            (cleanup, lambda x: x['template']['template']['containers'][0].update(args=['-mode=health'])),
            (health, lambda x: x['template']['template']['containers'][0].update(args=[])),
            (cleanup, lambda x: x['template']['template'].update(timeout='60s')),
            (health, lambda x: x['template']['template'].update(serviceAccount=o.JOBS[MAINTENANCE]['serviceAccount'])),
            (MAINTENANCE, lambda x: x['template']['template'].update(serviceAccount=o.JOBS[cleanup]['serviceAccount'])),
            (MAINTENANCE, lambda x: x['template']['template']['containers'][0].update(args=['-mode=run'])),
            (cleanup, lambda x: x.update(name=o.JOB_PREFIX + 'other-job')),
            (cleanup, lambda x: x.update(name='projects/other/locations/' + o.c.REGION + '/jobs/' + cleanup)),
        ):
            candidate = job(name=name)
            mutate(candidate)
            with self.subTest(name=name, mutate=mutate), self.assertRaises(ValueError):
                o.job_baseline(candidate, release())

    def test_job_requests_are_limited_to_the_fixed_jobs(self):
        for url in ('https://run.googleapis.com/v2/' + o.JOB_PREFIX + 'other-job',
                    o.JOB_URLS['mypage-metadata-cleanup'] + ':run',
                    'https://run.googleapis.com/v2/projects/' + o.c.PROJECT + '/locations/' + o.c.REGION + '/services/mypage-api'):
            with self.subTest(url=url), self.assertRaisesRegex(ValueError, '^operator-job-url$'):
                o.job_request('token', url=url)
        with self.assertRaisesRegex(ValueError, '^operator-job-url$'):
            o.job_request('token', {'name': 'x'}, url=o.JOB_URLS['mypage-metadata-health'])

    def test_receipt_requires_every_job_confirmed_or_unchanged(self):
        record = {'schemaVersion': 2, 'environment': o.c.ENVIRONMENT, 'sourceSHA': 'a' * 40, 'readback': 'passed',
                  'imageDigest': release()['image_digest'],
                  'jobs': [{'name': name, 'status': status} for name, status in
                           zip(o.JOBS, ('unchanged', 'confirmed', 'confirmed'))]}
        with tempfile.TemporaryDirectory() as directory:
            path = Path(directory) / 'record.json'
            env = {'RECORD': str(path), 'GITHUB_SHA': 'a' * 40}
            path.write_text(json.dumps(record))
            o.receipt(env)
            for mutate in (
                lambda x: x['jobs'][2].update(status='accepted'),
                lambda x: x['jobs'].pop(),
                lambda x: x['jobs'].reverse(),
                lambda x: x.update(schemaVersion=1),
                lambda x: x.update(readback='pending'),
            ):
                candidate = deepcopy(record)
                mutate(candidate)
                path.write_text(json.dumps(candidate))
                with self.subTest(mutate=mutate), self.assertRaises(ValueError):
                    o.receipt(env)

if __name__ == '__main__':
    unittest.main()
