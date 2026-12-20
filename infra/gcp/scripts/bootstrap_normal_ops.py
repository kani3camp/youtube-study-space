#!/usr/bin/env python3
"""DEV-only operator bootstrap; uses gcloud login, creates no credential keys."""
import json
import subprocess
import sys

import plan_read_access
import terraform_actors

PROJECT = 'test-youtube-study-space'
REPO = 'kani3camp/youtube-study-space'
# Catalogs are read from GCP on every bootstrap; grant only the explicit
# metadata/control-plane intersection, never these broad predefined roles.
CATALOGS = ['roles/run.admin', 'roles/cloudfunctions.developer', 'roles/cloudscheduler.admin',
    'roles/pubsub.editor', 'roles/artifactregistry.admin', 'roles/storage.admin',
    'roles/bigquery.admin', 'roles/monitoring.editor', 'roles/serviceusage.serviceUsageAdmin',
    'roles/logging.configWriter', 'roles/secretmanager.admin', 'roles/iam.serviceAccountAdmin']
ROOTS = {
    'run.services', 'run.jobs', 'run.configurations', 'run.revisions', 'run.routes',
    'run.locations', 'run.operations', 'cloudfunctions.functions', 'cloudfunctions.locations',
    'cloudfunctions.operations', 'cloudscheduler.jobs', 'cloudscheduler.locations',
    'cloudscheduler.operations', 'pubsub.topics', 'pubsub.subscriptions', 'pubsub.schemas',
    'pubsub.snapshots', 'artifactregistry.repositories', 'artifactregistry.locations',
    'artifactregistry.operations', 'storage.buckets', 'bigquery.datasets', 'bigquery.tables',
    'bigquery.routines', 'monitoring.alertPolicies', 'monitoring.notificationChannels',
    'monitoring.dashboards', 'monitoring.uptimeCheckConfigs', 'monitoring.services',
    'monitoring.slos', 'serviceusage.services', 'serviceusage.operations', 'logging.sinks',
    'logging.logMetrics', 'logging.buckets', 'logging.views', 'logging.settings',
    'secretmanager.secrets', 'secretmanager.locations', 'secretmanager.versions',
    'iam.serviceAccounts', 'iam.workloadIdentityPools', 'iam.workloadIdentityPoolProviders',
}
# Refresh and value-preserving import of the MyPage S04 log exclusion. Listing the
# family in ROOTS would also grant its writes, which no normal Plan may perform.
READ_ONLY = {'logging.exclusions.get'}
READ = {'get', 'list', 'getIamPolicy', 'getAttestationRules'}
WRITE = {'create', 'update', 'delete', 'setIamPolicy', 'enable', 'disable', 'use'}
MAPPING = {
    'google.subject': "assertion.repository_id + ':' + assertion.repository_owner_id + ':' + assertion.environment",
    **{'attribute.' + k: 'assertion.' + k for k in ('environment', 'event_name', 'job_workflow_ref',
        'ref', 'repository_id', 'repository_owner_id', 'workflow_ref')},
}
WORKFLOWS = 'kani3camp/youtube-study-space/.github/workflows/'
PR_REF = '^refs/pull/[1-9][0-9]{0,8}/merge$'


def clauses(callers=('terraform.yml',)):
    """DEV normal provider clauses: the owner's terraform.yml dispatch and PR Plan, and the DEV-only caller.

    A PR runs its own (owner-written) workflow code with the manual Plan
    Environment and identity, so the PR clause admits only `terraform-dev-plan`:
    Apply stays dispatch-only. `callers` lets the transition keep ci.yml.
    The DEV-only caller (terraform_actors.DEV_CALLER) admits terraform_actors.DEV_ACTORS,
    the owner and the delegates, only for its first manual dispatch from DEV_REF:
    no other branch or caller, no PR, no retry. A delegate appears in no other clause.
    """
    if len(callers) == 1:
        caller = "assertion.workflow_ref == '" + WORKFLOWS + callers[0] + "@' + assertion.ref"
    else:
        caller = 'assertion.workflow_ref in [' + ', '.join(
            "'" + WORKFLOWS + name + "@' + assertion.ref" for name in callers) + ']'
    reusable = "assertion.job_workflow_ref == '" + WORKFLOWS + "gcp-terraform-authenticated.yml@' + assertion.ref"
    dispatch = " && ".join([
        # DEVはownerの任意の非main branchを許可する。境界はactor・repository・初回実行の固定。
        "assertion.ref.startsWith('refs/heads/')", "assertion.ref != 'refs/heads/main'",
        "assertion.event_name == 'workflow_dispatch'", caller, reusable,
        "assertion.run_attempt == '1'",
        "assertion.environment in ['terraform-dev-plan', 'terraform-dev-apply']",
    ])
    pull_request = " && ".join([
        "assertion.ref.matches('" + PR_REF + "')", "assertion.event_name == 'pull_request'",
        "assertion.workflow_ref == '" + WORKFLOWS + "terraform.yml@' + assertion.ref", reusable,
        "assertion.environment == 'terraform-dev-plan'",
        "assertion.run_attempt.matches('^[1-9][0-9]*$')",
    ])
    # DEV専用callerはDEV_REF（dev）のterraform-dev.ymlの初回dispatchだけ。refを式で受けず固定値で照合する。
    ref = terraform_actors.DEV_REF
    actors = " || ".join(
        "(assertion.actor_id == '" + actor_id + "' && assertion.actor == '" + login + "')"
        for actor_id, login in sorted(terraform_actors.DEV_ACTORS.items()))
    dev_caller = " && ".join([
        "(" + actors + ")",
        "assertion.ref == '" + ref + "'", "assertion.event_name == 'workflow_dispatch'",
        "assertion.workflow_ref == '" + terraform_actors.DEV_CALLER + "'",
        "assertion.job_workflow_ref == '" + WORKFLOWS + "gcp-terraform-authenticated.yml@" + ref + "'",
        "assertion.run_attempt == '1'",
        "assertion.environment in ['terraform-dev-plan', 'terraform-dev-apply']",
    ])
    return {'dispatch': dispatch, 'pull_request': pull_request, 'dev_caller': dev_caller}


def condition(callers=('terraform.yml',), *, dev_caller=False):
    """The owner's clauses keep their owner actor; the DEV-only caller clause is a separate OR, only when asked.

    dev_caller=False is the owner-only condition reviewed before #1873 (initial build and recovery);
    dev_caller=True adds the delegation clause, which only §4.6 of the workflow design enables.
    """
    parts = clauses(callers)
    owner = " && ".join([
        "((" + parts['dispatch'] + ") || (" + parts['pull_request'] + "))",
        "assertion.actor_id == '" + terraform_actors.OWNER_ID + "'",
        "assertion.actor == '" + terraform_actors.OWNER_LOGIN + "'",
    ])
    admitted = "((" + owner + ") || (" + parts['dev_caller'] + "))" if dev_caller else owner
    return " && ".join([
        "assertion.repository_id == '340900071'", "assertion.repository_owner_id == '54093651'",
        admitted,
        "assertion.workflow_sha == assertion.sha", "assertion.job_workflow_sha == assertion.sha",
    ])


# 初期構築・復旧の既定はオーナーだけ。委任の節は、Secret 配布の保護を確かめた後に4.6で明示して加える。
OWNER_CONDITION = condition()
DELEGATED_CONDITION = condition(dev_caller=True)
CONDITIONS = {'owner-only': OWNER_CONDITION, 'delegated': DELEGATED_CONDITION}
# keep: 現在の委任の有無を保つ（初期構築・既存オーナー経路の復旧）。owner-only: 委任の節を外す（停止）。
# delegated: 委任の節を加える（4.6 の有効化だけ）。
MODES = ('keep', 'owner-only', 'delegated')


def delegation(actual):
    """現在の condition が予定した 2 つのどちらと完全一致するか（'owner-only' / 'delegated'）。どちらでもなければ None。"""
    return next((mode for mode, value in CONDITIONS.items() if actual == value), None)


def desired_condition(actual, mode='keep'):
    """更新後の condition。keep は委任を加えも外しもしない。

    actual は、provider が本当に未作成（不存在を確かめた）なら None、存在すれば読み取った condition。
    keep で現在値が予定のどちらとも一致しない場合（未作成、または #1873 以前の古いオーナー条件）は
    オーナーだけにする。空・空白・文字列以外は読み取りの失敗と区別できないため止まる。委任の痕跡
    （DEV 専用 caller や委任先の ID・login）を含む未知の値は、委任を黙って外さないよう停止し、owner-only か
    delegated の明示を求める。
    """
    need(mode in MODES)
    if mode != 'keep':
        return CONDITIONS[mode]
    need(actual is None or (isinstance(actual, str) and actual.strip() != ''))
    current = delegation(actual)
    if current:
        return CONDITIONS[current]
    markers = [terraform_actors.DEV_CALLER_NAME, *terraform_actors.delegated(), *terraform_actors.delegated().values()]
    need(actual is None or not any(marker in actual for marker in markers))
    return OWNER_CONDITION


def need(value):
    if not value:
        raise ValueError("bootstrap verification rejected")


def selected_permissions(catalog, baseline):
    need(all(p.rsplit('.', 1)[-1] in READ for p in baseline))
    read, write = set(baseline), set(baseline)
    for permission in catalog:
        root, verb = permission.rsplit('.', 1)
        if permission in READ_ONLY:
            read.add(permission)
            write.add(permission)
            continue
        if root not in ROOTS:
            continue
        if verb in READ:
            read.add(permission)
            write.add(permission)
        if verb in WRITE:
            # Authentication bootstrap stays outside normal Terraform. A
            # shared unprivileged runtime SA supplies bounded actAs below.
            if root in {'iam.workloadIdentityPools', 'iam.workloadIdentityPoolProviders'}:
                continue
            if root == 'iam.serviceAccounts' and verb not in {'create', 'update', 'delete'}:
                continue
            if root == 'secretmanager.versions':
                continue
            write.add(permission)
    forbidden = {'iam.serviceAccounts.getAccessToken', 'iam.serviceAccountKeys.create',
        'resourcemanager.projects.setIamPolicy', 'secretmanager.versions.access',
        'secretmanager.versions.add', 'storage.objects.get', 'storage.objects.delete',
        'bigquery.tables.getData', 'bigquery.tables.updateData', 'bigquery.jobs.create'}
    need(not (write & forbidden) and read <= write)
    # Plan uses the reviewed static definition; adding Plan families must never
    # feed the dynamic Apply catalog/root selection above.
    return {'plan': plan_read_access.definition()['includedPermissions'], 'apply': sorted(write)}


def run(args, *, data=None, missing=False):
    result = subprocess.run(args, input=data, capture_output=True, text=True, timeout=120)
    if missing and result.returncode and ('NOT_FOUND' in result.stderr or 'does not exist' in result.stderr):
        return None
    if result.returncode:
        raise RuntimeError('bootstrap command failed')
    return json.loads(result.stdout) if result.stdout.strip() else {}


def gcloud(*args, missing=False):
    scope = [] if args[:3] == ('iam', 'roles', 'describe') and args[3].startswith('roles/') else ['--project=' + PROJECT]
    return run(['gcloud', *args, *scope, '--format=json', '--quiet'], missing=missing)


def wif_delegation(argv):
    """初期構築・復旧での委任の扱い。既定は keep（現在の委任の有無を保つ）。

    委任を加える delegated はここでは受け付けない（4.6 の手順だけが加える）。
    """
    values = [a.removeprefix('--wif-delegation=') for a in argv if a.startswith('--wif-delegation=')]
    need(len(values) <= 1 and set(argv) - {'--check'} <= {'--wif-delegation=' + v for v in values})
    mode = values[0] if values else 'keep'
    need(mode in ('keep', 'owner-only'))
    return mode


def bootstrap():
    mode = wif_delegation(sys.argv[1:])
    project = gcloud('projects', 'describe', PROJECT)
    need(project['projectId'] == PROJECT and project['lifecycleState'] == 'ACTIVE')
    number = project['projectNumber']
    # The retired migration trust (terraform-ci pool, ci.yml caller) is disabled
    # and is no precondition. The normal provider's own condition is checked below.
    baseline = []
    for role in ('terraformCiRead', 'terraformDevRuntimePoolReadV1'):
        baseline.extend(gcloud('iam', 'roles', 'describe', role)['includedPermissions'])
    catalog = set()
    for role in CATALOGS:
        catalog.update(gcloud('iam', 'roles', 'describe', role)['includedPermissions'])
    permissions = selected_permissions(catalog, baseline)
    if '--check' in sys.argv:
        print(json.dumps({'project': PROJECT, 'roles': permissions,
            'wif_branch_authorization': 'owner-any-non-main-branch-or-owner-pr-plan',
            'wif_delegation': mode,
            'runtime_sa': 'terraform-dev-workload',
            'github_environments': ['terraform-dev-plan', 'terraform-dev-apply']}, indent=2))
        return
    # Fail before any write until the separate Plan-only migration has run.
    # Never update the old shared Plan role or migrate bindings in this bootstrap.
    plan_role = gcloud('iam', 'roles', 'describe', plan_read_access.ROLE_ID)
    need(plan_role.get('stage') == 'GA' and not plan_role.get('deleted')
         and sorted(plan_role['includedPermissions']) == permissions['plan'])
    current_policy = gcloud('projects', 'get-iam-policy', PROJECT)
    plan_member = 'serviceAccount:terraform-dev-normal-plan@' + PROJECT + '.iam.gserviceaccount.com'
    need(plan_read_access.grants(current_policy, plan_member) == {plan_read_access.ROLE})
    apply_member = 'serviceAccount:terraform-dev-normal-apply@' + PROJECT + '.iam.gserviceaccount.com'
    apply_roles = plan_read_access.grants(current_policy, apply_member)
    need(apply_roles == {f'projects/{PROJECT}/roles/terraformNormalApply',
                         f'projects/{PROJECT}/roles/monitorAuthConfigWrite'})
    # 未知の委任条件で停止する際に Apply ロールだけが更新されないよう、書き込み前に検査する。
    pool = 'terraform-normal'
    pool_exists = gcloud('iam', 'workload-identity-pools', 'describe', pool, '--location=global', missing=True)
    need(pool_exists is None or bool(pool_exists))  # 空の応答は不存在ではなく読み取りの失敗
    provider = None
    if pool_exists:
        provider = gcloud('iam', 'workload-identity-pools', 'providers', 'describe', 'github-actions',
            '--workload-identity-pool=' + pool, '--location=global', missing=True)
    current = None
    if provider is not None:
        # describe が成功した既存の provider は未作成と扱わない。空の応答や condition の欠落は keep で止まる。
        need(bool(provider))
        current = provider.get('attributeCondition')
        current = '' if current is None else current  # 欠落・null も None（未作成）にしない
    normal_condition = desired_condition(current, mode)
    for kind, allowed in permissions.items():
        if kind == 'plan':
            continue
        role = 'terraformNormal' + kind.title()
        existing = gcloud('iam', 'roles', 'describe', role, missing=True)
        gcloud('iam', 'roles', 'update' if existing else 'create', role,
            '--permissions=' + ','.join(allowed), '--stage=GA', '--title=Terraform DEV normal ' + kind)
        need(sorted(gcloud('iam', 'roles', 'describe', role)['includedPermissions']) == allowed)
    runtime = 'terraform-dev-workload@' + PROJECT + '.iam.gserviceaccount.com'
    if not gcloud('iam', 'service-accounts', 'describe', runtime, missing=True):
        gcloud('iam', 'service-accounts', 'create', 'terraform-dev-workload', '--display-name=Terraform DEV workload runtime')
    if not pool_exists:
        gcloud('iam', 'workload-identity-pools', 'create', pool, '--location=global', '--display-name=Terraform DEV normal')
    mapping = ','.join(k + '=' + v for k, v in MAPPING.items())
    gcloud('iam', 'workload-identity-pools', 'providers', 'update-oidc' if provider is not None else 'create-oidc',
        'github-actions', '--workload-identity-pool=' + pool, '--location=global',
        '--issuer-uri=https://token.actions.githubusercontent.com', '--attribute-mapping=' + mapping,
        '--attribute-condition=' + normal_condition)
    readback = gcloud('iam', 'workload-identity-pools', 'providers', 'describe', 'github-actions',
        '--workload-identity-pool=' + pool, '--location=global')
    need(readback['attributeCondition'] == normal_condition and readback['attributeMapping'] == MAPPING)
    runtime_policy = gcloud('projects', 'get-iam-policy', PROJECT)
    need(not any('serviceAccount:' + runtime in b['members'] for b in runtime_policy['bindings']))
    for kind in ('plan', 'apply'):
        roles = [plan_read_access.ROLE if kind == 'plan' else f'projects/{PROJECT}/roles/terraformNormalApply']
        name = 'terraform-dev-normal-' + kind
        email = name + '@' + PROJECT + '.iam.gserviceaccount.com'
        existing = gcloud('iam', 'service-accounts', 'describe', email, missing=True)
        if not existing:
            gcloud('iam', 'service-accounts', 'create', name, '--display-name=Terraform DEV normal ' + kind)
        need(gcloud('iam', 'service-accounts', 'describe', email)['email'] == email)
        keys = gcloud('iam', 'service-accounts', 'keys', 'list', '--iam-account=' + email)
        need(all(k.get('keyType') != 'USER_MANAGED' for k in keys))
        principal = f'principalSet://iam.googleapis.com/projects/{number}/locations/global/workloadIdentityPools/{pool}/attribute.environment/terraform-dev-{kind}'
        gcloud('iam', 'service-accounts', 'add-iam-policy-binding', email,
            '--member=' + principal, '--role=roles/iam.workloadIdentityUser')
        trust = gcloud('iam', 'service-accounts', 'get-iam-policy', email)
        need(any(b['role'] == 'roles/iam.workloadIdentityUser' and b['members'] == [principal] for b in trust['bindings']))
        for role_name in roles:
            gcloud('projects', 'add-iam-policy-binding', PROJECT, '--member=serviceAccount:' + email,
                   '--role=' + role_name, '--condition=None')
        if kind == 'apply':
            gcloud('iam', 'service-accounts', 'add-iam-policy-binding', runtime,
                '--member=serviceAccount:' + email, '--role=roles/iam.serviceAccountUser')
            policy = gcloud('iam', 'service-accounts', 'get-iam-policy', runtime)
            need(any(b['role'] == 'roles/iam.serviceAccountUser' and b['members'] == ['serviceAccount:' + email]
                       for b in policy['bindings']))
        policy = gcloud('projects', 'get-iam-policy', PROJECT)
        actual = {b['role'] for b in policy['bindings'] if 'serviceAccount:' + email in b['members'] and 'condition' not in b}
        need(actual == (set(roles) if kind == 'plan' else apply_roles))
        environment = 'terraform-dev-' + kind
        run(['gh', 'secret', 'set', 'GCP_TERRAFORM_NORMAL_SERVICE_ACCOUNT', '--repo', REPO, '--env', environment], data=email)
        run(['gh', 'secret', 'set', 'GCP_TERRAFORM_NORMAL_WIF_PROVIDER', '--repo', REPO, '--env', environment], data=readback['name'])
        names = run(['gh', 'api', f'repos/{REPO}/environments/{environment}/secrets'])
        need({'GCP_TERRAFORM_NORMAL_SERVICE_ACCOUNT', 'GCP_TERRAFORM_NORMAL_WIF_PROVIDER'} <= {s['name'] for s in names['secrets']})
        print('BOOTSTRAP: PASS; DEV normal ' + kind + '; IAM/WIF readback and Environment secret names verified')
    print('BOOTSTRAP: PASS; no keys; production and migration identities unchanged')


if __name__ == '__main__':
    try:
        bootstrap()
    except Exception:
        print('BOOTSTRAP: STOP; operator authentication/permissions or readback failed', file=sys.stderr)
        raise SystemExit(1)
