"""ソースを固定して、対象環境(MYPAGE_TARGET。既定はDEV)でOperator imageを使うCloud Run Job(maintenance・メタデータ削除・メタデータ監視)のイメージだけを入れ替える。

目的: Operator imageを使うJobの更新で、イメージ以外が変わる・競合する更新を上書きする、といった事故を防ぐ。Job自体は実行しない。
使われる場面: MyPage Maintenance Operator Release ワークフロー(.github/workflows/mypage-operator-authenticated.yml)の context と deploy の各ステップ。
失敗したとき: Jobの更新が中断される。自動の再試行・巻き戻しはしない。途中で止まった場合は、記録のJobごとの状態と実際のJobを読み戻してから判断する。
なくした場合: mypage-operator-authenticated.yml の配備が動かなくなる。構造は backend_release.py と似ている。

補足: API Service・Hosting・Terraform・State・IAM・Cloud Schedulerには触れず、Jobを実行しない(maintenanceの実行はmaintenance modeを、メタデータ削除の実行はFirestoreを変更するため)。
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
import runtime_contract as runtime

COMPONENT = c.IMAGE_COMPONENTS['maintenance-operator']
CALLER = COMPONENT['caller']
REUSABLE = c.RELEASES['operator']['reusable']
ENVIRONMENT = c.release_environment('operator')
if CALLER != c.RELEASES['operator']['caller']:
    raise ValueError('operator-caller')
PACKAGE = ('projects/' + c.PROJECT + '/locations/' + c.REGION + '/repositories/mypage/packages/' +
           COMPONENT['package'])
REGISTRY = 'https://artifactregistry.googleapis.com/v1/' + PACKAGE
DIGEST = re.escape(runtime.OPERATOR_REPOSITORY) + r'@sha256:[a-f0-9]{64}'
JOB_PREFIX = 'projects/' + c.PROJECT + '/locations/' + c.REGION + '/jobs/'
RUN_API = 'https://run.googleapis.com/v2/'


def _metadata_job(mode):
    spec = runtime.METADATA_JOBS[mode]
    return {'serviceAccount': runtime.METADATA_RUNTIME_EMAIL, 'timeout': spec['timeout'],
            'command': [runtime.METADATA_COMMAND], 'args': list(spec['args'])}


# Operator imageを使うJobと、imageを除くTerraform所有の固定値。配備はこの順に1つずつ更新する。
# いずれかが無い・固定値と違う場合は、どのJobにも書き込む前に停止する。
JOBS = {
    'mypage-maintenance-operator': {
        'serviceAccount': 'mypage-maintenance-job@' + c.PROJECT + '.iam.gserviceaccount.com',
        'timeout': '60s', 'command': ['/app/mypage-maintenance-operator'], 'args': []},
    runtime.METADATA_JOBS['run']['name']: _metadata_job('run'),
    runtime.METADATA_JOBS['health']['name']: _metadata_job('health'),
}
JOB_NAMES = {name: JOB_PREFIX + name for name in JOBS}
JOB_URLS = {name: RUN_API + full for name, full in JOB_NAMES.items()}
JOB_PATCH_URLS = {name: url + '?allowMissing=false' for name, url in JOB_URLS.items()}
# 単一Jobの読み取りの既定値（maintenance Job）。
JOB_NAME = JOB_NAMES['mypage-maintenance-operator']
JOB_URL = JOB_URLS['mypage-maintenance-operator']
JOB_PATCH_URL = JOB_PATCH_URLS['mypage-maintenance-operator']
# deployの全体（事前検査・書き込み・最終の読み戻し）を共有期限に収める。ジョブの上限
# （10分）と配備用トークンの有効期間（600秒）から、checkout・認証と、失敗時も復旧用の
# 記録を残すアップロードの時間を除いた値。各通信のtimeoutは期限までの残りで打ち切る。
DEPLOY_BUDGET_SECONDS = 480
REQUEST_TIMEOUT_SECONDS = 30
GITHUB_TIMEOUT_SECONDS = 45
GIT_TIMEOUT_SECONDS = 60
# 最終の読み戻し（全Jobの再読とブランチHEADの再確認）と記録の保存に残す時間。
# 書き込みとその確認はこの手前で終え、更新後に検証できないまま期限を迎えないようにする。
FINAL_RESERVE_SECONDS = len(JOBS) * REQUEST_TIMEOUT_SECONDS + GITHUB_TIMEOUT_SECONDS + 5
# 各PATCHの前に、その送信と読み戻しに使える残り時間がこれ以上あることを要求する。
MIN_WRITE_SECONDS = 60
# メタデータ削除・監視のJobはOperator imageの /app/mypage-metadata-cleanup を起動する。
# image_source_shaのソースがこのコマンドをビルドして同梱することを、書き込みの前に確かめる。
METADATA_COMMAND_SOURCE = 'system/cmd/mypage-metadata-cleanup/main.go'
OPERATOR_DOCKERFILE = 'system/Dockerfile.mypage-maintenance-operator'
METADATA_BUILD_LINES = (
    '-o /out/mypage-metadata-cleanup ./cmd/mypage-metadata-cleanup',
    'COPY --from=build /out/mypage-metadata-cleanup /app/mypage-metadata-cleanup',
)
JOB_OPERATION = re.compile(r'projects/' + re.escape(c.PROJECT) + r'/locations/' + re.escape(c.REGION) +
                           r'/operations/[A-Za-z0-9_-]+')
JOB_OUTPUTS = frozenset({
    '@type', 'uid', 'generation', 'observedGeneration', 'createTime', 'updateTime',
    'deleteTime', 'expireTime', 'creator', 'lastModifier', 'terminalCondition',
    'conditions', 'executionCount', 'latestCreatedExecution', 'reconciling',
    'satisfiesPzs', 'startExecutionToken', 'runExecutionToken',
})


def context(env):
    """Reject every context except the owner's first manual run of the reviewed workflow."""
    expected = {
        'GITHUB_REPOSITORY': c.REPOSITORY, 'GITHUB_REPOSITORY_ID': '340900071',
        'GITHUB_REPOSITORY_OWNER_ID': '54093651', 'GITHUB_ACTOR_ID': '54093651',
        'GITHUB_ACTOR': 'kani3camp', 'GITHUB_TRIGGERING_ACTOR': 'kani3camp',
        'GITHUB_EVENT_NAME': 'workflow_dispatch', 'GITHUB_RUN_ATTEMPT': '1',
        'GITHUB_REF': c.REF, 'GITHUB_WORKFLOW_REF': CALLER,
    }
    c.need(all(env.get(k) == v for k, v in expected.items()), 'operator-context')
    c.need(re.fullmatch('[a-f0-9]{40}', env.get('GITHUB_SHA', '')), 'operator-source-sha')
    c.need(env.get('MYPAGE_OPERATOR_EXPECTED_SHA') == env['GITHUB_SHA'], 'operator-expected-sha')
    c.need(re.fullmatch('[0-9]+', env.get('GITHUB_RUN_ID', '')), 'operator-run-id')
    c.need(not any(env.get(key) for key in ('AWS_ACCESS_KEY_ID', 'AWS_SECRET_ACCESS_KEY',
                                          'AWS_SESSION_TOKEN')), 'operator-no-state-credentials')
    digest = env.get('MYPAGE_OPERATOR_IMAGE_DIGEST', '')
    source = env.get('MYPAGE_OPERATOR_IMAGE_SOURCE_SHA', '')
    c.need(bool(digest) == bool(source), 'operator-image-pair')
    if digest:
        c.need(re.fullmatch(DIGEST, digest), 'operator-release-digest')
        c.need(re.fullmatch(r'[a-f0-9]{40}', source), 'operator-release-source')


def publish_target(env):
    """Expose the source-defined auth target to the workflow; never derived from inputs."""
    output = env.get('GITHUB_OUTPUT')
    if output:
        with open(output, 'a', encoding='utf-8') as stream:
            stream.write('service_account=' + c.release_account('operator') + '\n')
            stream.write('project=' + c.PROJECT + '\n')


def receipt(env):
    """Independently re-read this run's record before it is preserved as verified."""
    record = json.loads(Path(env['RECORD']).read_bytes())
    c.need(record.get('schemaVersion') == 2 and record.get('sourceSHA') == env['GITHUB_SHA'] and
           record.get('environment') == c.ENVIRONMENT and
           record.get('readback') == 'passed', 'operator-receipt')
    jobs = record.get('jobs')
    c.need(type(jobs) is list and [job.get('name') if type(job) is dict else None for job in jobs] == list(JOBS) and
           all(job.get('status') in ('confirmed', 'unchanged') for job in jobs), 'operator-receipt-jobs')
    c.need(type(record.get('imageDigest')) is str and re.fullmatch(DIGEST, record['imageDigest']),
           'operator-receipt-image')


def registry_tag(token, source, timeout=REQUEST_TIMEOUT_SECONDS):
    import urllib.request
    request = urllib.request.Request(REGISTRY + '/tags/' + source,
                                     headers={'Authorization': 'Bearer ' + token})
    with urllib.request.build_opener(live.NoRedirect()).open(request, timeout=timeout) as response:
        data = response.read(65537)
    c.need(len(data) <= 65536, 'operator-registry-size')
    return json.loads(data)


def declaration(env, token=None, deadline=None):
    """Resolve the exact-source tag of the operator package; never read a release JSON file."""
    source = env.get('MYPAGE_OPERATOR_IMAGE_SOURCE_SHA') or env['GITHUB_SHA']
    digest = env.get('MYPAGE_OPERATOR_IMAGE_DIGEST', '')
    if not digest and token:
        timeout = REQUEST_TIMEOUT_SECONDS if deadline is None else remaining(deadline, 'operator-deploy-budget')
        version = registry_tag(token, source, timeout).get('version', '')
        prefix = PACKAGE + '/versions/'
        c.need(re.fullmatch(re.escape(prefix) + r'sha256:[a-f0-9]{64}', version), 'operator-tag-digest')
        digest = runtime.OPERATOR_REPOSITORY + '@' + version.removeprefix(prefix)
    if digest:
        c.need(re.fullmatch(DIGEST, digest), 'operator-release-digest')
    return {'image_digest': digest, 'image_source_sha': source}


def registry(token, value, deadline):
    tag = registry_tag(token, value['image_source_sha'], remaining(deadline, 'operator-deploy-budget'))
    c.need(tag.get('version') == PACKAGE + '/versions/' + value['image_digest'].split('@')[1],
           'operator-source-digest')


def job_short_name(job):
    """Return the Job's short name if it is one of the fixed Operator image Jobs."""
    c.need(type(job) is dict and type(job.get('name')) is str, 'operator-job-boundary')
    name = job['name'].removeprefix(JOB_PREFIX)
    c.need(name in JOBS and job['name'] == JOB_NAMES[name], 'operator-job-boundary')
    return name


def job_mutable_configuration(job):
    """Return the complete writable Job resource while excluding only documented output metadata."""
    name = job_short_name(job)
    result = deepcopy({key: item for key, item in job.items()
                       if key not in JOB_OUTPUTS and key != 'etag'})
    c.need(result.get('name') == JOB_NAMES[name] and type(result.get('template')) is dict,
           'operator-job-boundary')
    return result


def job_configuration(job):
    """Stable comparison that ignores executions, reconciliation status and etag."""
    return live.compact(job_mutable_configuration(job))


def job_request(token, body=None, *, url=JOB_URL, missing_ok=False, timeout=REQUEST_TIMEOUT_SECONDS):
    import urllib.error
    import urllib.request
    # Operator SA has only Job-level permissions; project-wide operations are never read.
    c.need(url in JOB_URLS.values() or url in JOB_PATCH_URLS.values(), 'operator-job-url')
    c.need(type(token) is str and bool(token), 'operator-job-credential')
    c.need(type(timeout) in (int, float) and 0 < timeout <= REQUEST_TIMEOUT_SECONDS, 'operator-job-timeout')
    c.need((body is None and url in JOB_URLS.values()) or (body is not None and url in JOB_PATCH_URLS.values()),
           'operator-job-url')
    request = urllib.request.Request(
        url,
        data=None if body is None else c.canonical(body),
        method='GET' if body is None else 'PATCH',
        headers={'Authorization': 'Bearer ' + token,
                 'Content-Type': 'application/json; charset=utf-8'})
    try:
        with urllib.request.build_opener(live.NoRedirect()).open(request, timeout=timeout) as response:
            data = response.read(1024 * 1024 + 1)
    except urllib.error.HTTPError as error:
        if missing_ok and body is None and error.code == 404:
            return None
        label = 'operator-job-conflict' if error.code in (409, 412) else 'operator-job-api-failed'
        raise c.ContractError(label) from None
    c.need(len(data) <= 1024 * 1024, 'operator-job-response-size')
    value = json.loads(data)
    c.need(type(value) is dict, 'operator-job-response')
    return value


def read_job(token, name, deadline):
    """Read one fixed Job; a missing Job stops the release before any write."""
    job = job_request(token, url=JOB_URLS[name], missing_ok=True, timeout=remaining(deadline, 'operator-deploy-budget'))
    c.need(job is not None, 'operator-job-missing')
    c.need(job.get('name') == JOB_NAMES[name], 'operator-job-boundary')
    return job


def job_baseline(job, value, *, target=False):
    name = job_short_name(job)
    spec = JOBS[name]
    c.need(type(job.get('uid')) is str and job['uid'] and
           not job.get('deleteTime') and not job.get('expireTime') and
           job.get('launchStage') == 'GA', 'operator-job-boundary')
    generation = job.get('generation')
    c.need(type(generation) is str and generation.isdigit() and int(generation) >= 1 and
           job.get('observedGeneration') == generation and
           job.get('reconciling', False) is False and
           job.get('terminalCondition', {}).get('state') == 'CONDITION_SUCCEEDED',
           'operator-job-ready')
    etag = job.get('etag')
    c.need(type(etag) is str and 0 < len(etag) <= 1024 and '\n' not in etag and '\r' not in etag,
           'operator-job-etag')
    template = job.get('template')
    c.need(type(template) is dict and template.get('taskCount') == 1 and template.get('parallelism') == 1,
           'operator-job-template')
    task = template.get('template')
    c.need(type(task) is dict and
           task.get('serviceAccount') == spec['serviceAccount'] and
           task.get('maxRetries') == 0 and task.get('timeout') == spec['timeout'] and
           task.get('executionEnvironment') == 'EXECUTION_ENVIRONMENT_GEN2',
           'operator-job-task')
    container = runtime.one(task.get('containers'), 'operator-job-container')
    image = container.get('image')
    # The current image may still be the API bootstrap package Terraform used at
    # creation; a release target is always the dedicated operator package (checked in context()).
    c.need(type(image) is str and re.fullmatch(runtime.MAINTENANCE_JOB_IMAGE, image),
           'operator-job-image')
    if target:
        c.need(image == value['image_digest'], 'operator-job-target-image')
    c.need(container.get('command') == spec['command'] and
           (container.get('args') or []) == spec['args'], 'operator-job-command')
    entries = container.get('env')
    c.need(type(entries) is list and all(type(entry) is dict for entry in entries), 'operator-job-env')
    env = {entry.get('name'): entry.get('value') for entry in entries}
    c.need(len(env) == len(entries) and env == {
        'GOOGLE_CLOUD_PROJECT': c.PROJECT,
        'MYPAGE_ENVIRONMENT': c.ENVIRONMENT,
    }, 'operator-job-env')
    resources = container.get('resources', {})
    c.need(resources.get('limits') == {'cpu': '1', 'memory': '512Mi'}, 'operator-job-resources')
    return image


def job_payload(before, value):
    current = job_baseline(before, value)
    c.need(current != value['image_digest'], 'operator-job-already-serving')
    result = job_mutable_configuration(before)
    result['etag'] = before['etag']
    runtime.one(result['template']['template'].get('containers'),
                'operator-job-container')['image'] = value['image_digest']
    return result


def validate_job_result(after, before, value):
    job_baseline(after, value, target=True)
    c.need(job_short_name(after) == job_short_name(before) and
           after['uid'] == before['uid'] and
           int(after['generation']) == int(before['generation']) + 1 and
           after['etag'] != before['etag'] and
           c.registry_timestamp(after['updateTime']) > c.registry_timestamp(before['updateTime']),
           'operator-job-result')
    expected = job_mutable_configuration(before)
    runtime.one(expected['template']['template'].get('containers'),
                'operator-job-container')['image'] = value['image_digest']
    c.need(job_configuration(after) == live.compact(expected), 'operator-job-result-config')


def same_job_configuration(current, expected):
    return (type(current) is dict and current.get('uid') == expected.get('uid') and
            job_configuration(current) == job_configuration(expected))


def remaining(deadline, check, limit=REQUEST_TIMEOUT_SECONDS):
    """Seconds left before the shared deadline, bounded by one request's timeout."""
    left = deadline - time.monotonic()
    c.need(left > 0, check)
    return min(limit, left)


def start_job_update(token, before, value, deadline):
    # A PATCH is sent only while there is time left to confirm it by readback.
    c.need(deadline - time.monotonic() >= MIN_WRITE_SECONDS, 'operator-deploy-budget')
    operation = job_request(token, job_payload(before, value), url=JOB_PATCH_URLS[job_short_name(before)],
                            timeout=remaining(deadline, 'operator-deploy-budget'))
    name = operation.get('name')
    c.need(type(name) is str and JOB_OPERATION.fullmatch(name), 'operator-job-operation')
    c.need(not operation.get('error'), 'operator-job-operation')
    return operation


def wait_job_update(token, operation, before, value, deadline=None):
    # Polling the LRO needs project-level run.operations.get. The Job itself reports
    # completion: generation advances and reconciling clears, then the exact result
    # (image, configuration, uid) is validated. Only a finished operation's error is used.
    if deadline is None:
        deadline = time.monotonic() + 300
    url = JOB_URLS[job_short_name(before)]
    c.need(not operation.get('error'), 'operator-job-operation')
    while True:
        after = job_request(token, url=url, timeout=remaining(deadline, 'operator-job-ready-timeout'))
        generation_advanced = (type(after.get('generation')) is str and after['generation'].isdigit() and
                               int(after['generation']) > int(before['generation']))
        if generation_advanced and not after.get('reconciling', False):
            validate_job_result(after, before, value)
            return after
        c.need(time.monotonic() < deadline, 'operator-job-ready-timeout')
        time.sleep(2)


def git_source(args, timeout=GIT_TIMEOUT_SECONDS):
    result = subprocess.run(['git', *args], cwd=hosting.ROOT, stdout=subprocess.PIPE,
                            stderr=subprocess.DEVNULL, timeout=timeout)
    return result.returncode, result.stdout


def verify_source(env, value, deadline):
    """Apply the Backend release's source rule within the shared deadline.

    The branch HEAD must still be the reviewed SHA, and a rollback may only select
    an immutable tag built from an ancestor commit, never an image from another branch.
    """
    hosting.verify_head(env, timeout=remaining(deadline, 'operator-deploy-budget', GITHUB_TIMEOUT_SECONDS))
    source = value['image_source_sha']
    if source != env['GITHUB_SHA']:
        hosting.command(['git', 'fetch', '--no-tags', '--depth=1', 'origin', source],
                        timeout=remaining(deadline, 'operator-deploy-budget', GIT_TIMEOUT_SECONDS))
        hosting.command(['git', 'merge-base', '--is-ancestor', source, env['GITHUB_SHA']],
                        timeout=remaining(deadline, 'operator-deploy-budget', GIT_TIMEOUT_SECONDS))


def verify_metadata_command(value, deadline):
    """Reject an Operator image whose source does not build the metadata cleanup command.

    The image tag is the source SHA, so the source tree at that SHA is the build
    evidence: the command package exists and the operator Dockerfile builds and
    copies /app/mypage-metadata-cleanup. Readback alone cannot detect a missing binary.
    """
    source = value['image_source_sha']
    c.need(re.fullmatch(r'[a-f0-9]{40}', source), 'operator-release-source')
    code, _ = git_source(['cat-file', '-e', source + ':' + METADATA_COMMAND_SOURCE],
                         remaining(deadline, 'operator-deploy-budget', GIT_TIMEOUT_SECONDS))
    c.need(code == 0, 'operator-image-without-metadata-cleanup')
    code, dockerfile = git_source(['show', source + ':' + OPERATOR_DOCKERFILE],
                                  remaining(deadline, 'operator-deploy-budget', GIT_TIMEOUT_SECONDS))
    text = dockerfile.decode('utf-8', 'replace') if code == 0 else ''
    c.need(all(line in text for line in METADATA_BUILD_LINES), 'operator-image-without-metadata-cleanup')


def deploy(env):
    # One deadline covers the pre-checks, the writes and the final readback.
    deadline = time.monotonic() + DEPLOY_BUDGET_SECONDS
    # Writes and their confirmation end before the reserve kept for the final readback.
    write_deadline = deadline - FINAL_RESERVE_SECONDS
    context(env)
    # The branch HEAD is re-read through the GitHub API before and after the writes.
    c.need(env.get('GITHUB_TOKEN'), 'operator-github-token')
    token = env['MYPAGE_OPERATOR_ACCESS_TOKEN']
    value = declaration(env, token, deadline)
    verify_source(env, value, deadline)
    verify_metadata_command(value, deadline)
    registry(token, value, deadline)
    # Every Job must exist with its exact Terraform-owned configuration before any write.
    before = {name: read_job(token, name, deadline) for name in JOBS}
    current = {name: job_baseline(job, value) for name, job in before.items()}
    record = {'schemaVersion': 2, 'environment': c.ENVIRONMENT, 'sourceSHA': env['GITHUB_SHA'],
              'workflowRun': 'https://github.com/' + c.REPOSITORY + '/actions/runs/' + env['GITHUB_RUN_ID'],
              'imageSourceSHA': value['image_source_sha'], 'imageDigest': value['image_digest'],
              'jobs': [{'name': name, 'previousImageDigest': current[name],
                        'previousGeneration': before[name]['generation'],
                        'status': 'unchanged' if current[name] == value['image_digest'] else 'pending'}
                       for name in JOBS],
              'readback': 'pending'}
    path = Path(env['RUNNER_TEMP']) / 'mypage-operator-release-record.json'

    def save():
        path.write_bytes(c.canonical(record))

    save()  # Persist the recovery references before any Job mutates.
    after = dict(before)
    for entry in record['jobs']:
        name = entry['name']
        if entry['status'] == 'unchanged':
            continue
        c.need(write_deadline - time.monotonic() >= MIN_WRITE_SECONDS, 'operator-deploy-budget')
        current_job = job_request(token, url=JOB_URLS[name], timeout=remaining(write_deadline, 'operator-deploy-budget'))
        c.need(same_job_configuration(current_job, before[name]), 'operator-job-moved')
        operation = start_job_update(token, before[name], value, write_deadline)
        entry['status'] = 'accepted'
        save()
        after[name] = wait_job_update(token, operation, before[name], value, write_deadline)
        entry['status'] = 'confirmed'
        save()
    for name in JOBS:
        current_job = job_request(token, url=JOB_URLS[name], timeout=remaining(deadline, 'operator-final-readback-budget'))
        c.need(same_job_configuration(current_job, after[name]), 'operator-job-superseded')
    hosting.verify_head(env, timeout=remaining(deadline, 'operator-final-readback-budget', GITHUB_TIMEOUT_SECONDS))
    record['readback'] = 'passed'
    save()
    print(c.ENVIRONMENT + ' Operator image Jobs (' + ', '.join(JOBS) +
          ') use the verified immutable image; not executed, API untouched.')


def main():
    os.umask(0o077)
    try:
        c.need(sys.argv[1:] in (['context'], ['deploy'], ['receipt']), 'operator-command')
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
        print('::error::' + c.ENVIRONMENT + ' Operator STOP: ' + label + '. No automatic retry or rollback.', file=sys.stderr)
        return 1


if __name__ == '__main__':
    sys.exit(main())
