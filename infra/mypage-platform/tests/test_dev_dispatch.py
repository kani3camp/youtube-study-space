"""DEV 専用の配備入口(deploy-mypage-*-dev.yml)が、許可リストのアカウントに DEV の API・画面だけを開くことをテストする。

目的: AI 用マシンアカウントへの許可が、本番・Operator・メンテナンス切替・Terraform・オーナー用の入口へ広がる事故と、オーナー用の条件が気づかないうちに変わる事故を防ぐ。クラウド認証情報は使わない。
使われる場面: infra/mypage-platform/scripts/check-local.sh の `unittest discover`。CI GCP Terraform の terraform-tests(validate.sh 経由)で実行される。
失敗したとき: CI GCP Terraform が失敗し、PRをマージできない。
なくした場合: DEV 専用の入口の許可の範囲と、オーナー用スクリプト dev_dispatch_identity.py の動作が確かめられなくなる。
"""
import contextlib
import copy
import hashlib
import io
import json
import os
from pathlib import Path
import subprocess
import sys
import tempfile
import unittest
from unittest.mock import patch

SCRIPTS = Path(__file__).resolve().parents[1] / "scripts"
sys.path.insert(0, str(SCRIPTS))

import backend_release as backend
import dev_dispatch_identity as identity
import dev_image_release as image
import foundation_contract as c
import hosting_release as hosting
import image_ops
import operator_release as operator

OWNER = {"GITHUB_ACTOR_ID": "54093651", "GITHUB_ACTOR": "kani3camp", "GITHUB_TRIGGERING_ACTOR": "kani3camp"}
MACHINE = {"GITHUB_ACTOR_ID": "370935761", "GITHUB_ACTOR": "chee-su", "GITHUB_TRIGGERING_ACTOR": "chee-su"}
SHA = "a" * 40
CHECKS = {"backend": backend.context, "hosting": hosting.context, "image": image.context}


def run_env(workflow, actor=MACHINE, **extra):
    return {"GITHUB_REPOSITORY": c.REPOSITORY, "GITHUB_REPOSITORY_ID": "340900071",
            "GITHUB_REPOSITORY_OWNER_ID": "54093651", "GITHUB_EVENT_NAME": "workflow_dispatch",
            "GITHUB_RUN_ATTEMPT": "1", "GITHUB_REF": c.REF, "GITHUB_WORKFLOW_REF": c.workflow_ref(workflow),
            "GITHUB_SHA": SHA, "GITHUB_RUN_ID": "1", "MYPAGE_BACKEND_EXPECTED_SHA": SHA,
            "MYPAGE_HOSTING_EXPECTED_SHA": SHA, "MYPAGE_IMAGE_EXPECTED_SHA": SHA,
            "MYPAGE_OPERATOR_EXPECTED_SHA": SHA, "MYPAGE_EXPECTED_SHA": SHA} | actor | extra


ENTRIES = {"backend": "deploy-mypage-api-dev.yml", "hosting": "deploy-mypage-frontend-dev.yml",
           "image": "deploy-mypage-api-dev.yml"}


class AdmissionTest(unittest.TestCase):
    def test_allowlist_is_exact_immutable_ids(self):
        self.assertEqual(c.DEV_DISPATCHERS, {"54093651": "kani3camp", "370935761": "chee-su"})
        self.assertEqual(set(c.DEV_DISPATCHES), {"backend", "hosting", "image"})

    def test_dev_entries_admit_only_allowed_accounts_on_their_first_run(self):
        for component, check in CHECKS.items():
            for actor in (OWNER, MACHINE):
                with self.subTest(component=component, actor=actor["GITHUB_ACTOR"]):
                    check(run_env(ENTRIES[component], actor))
            for change in ({"GITHUB_ACTOR_ID": "1"}, {"GITHUB_ACTOR": "kani3camp"}, {"GITHUB_TRIGGERING_ACTOR": "kani3camp"},
                           {"GITHUB_ACTOR_ID": "54093651"}, {"GITHUB_ACTOR_ID": ""}, {"GITHUB_RUN_ATTEMPT": "2"},
                           {"GITHUB_EVENT_NAME": "pull_request"}, {"GITHUB_EVENT_NAME": "push"},
                           {"GITHUB_REF": "refs/heads/main"}, {"GITHUB_REF": "refs/heads/feature"},
                           {"GITHUB_REPOSITORY_ID": "1"}, {"GITHUB_SHA": "b" * 40},
                           {"GITHUB_WORKFLOW_REF": c.WORKFLOWS + ENTRIES[component] + "@refs/heads/feature"},
                           {"GITHUB_WORKFLOW_REF": c.workflow_ref("ci.yml")}):
                with self.subTest(component=component, change=change), self.assertRaises(ValueError):
                    check(run_env(ENTRIES[component]) | change)

    def test_entries_are_not_interchangeable(self):
        for component, workflow in (("backend", "deploy-mypage-frontend-dev.yml"), ("hosting", "deploy-mypage-api-dev.yml"),
                                    ("image", "deploy-mypage-frontend-dev.yml"), ("image", "deploy-mypage-api.yml")):
            for actor in (OWNER, MACHINE):
                with self.subTest(component=component, workflow=workflow), self.assertRaises(ValueError):
                    CHECKS[component](run_env(workflow, actor))

    def test_machine_account_stays_refused_by_every_owner_only_operation(self):
        image_env = {"MYPAGE_MODE": "image-build", "MYPAGE_ROLE": "apply", "TF_WORKSPACE": "default",
                     "MYPAGE_GCP_SERVICE_ACCOUNT": "mypage-foundation-apply@" + c.PROJECT + ".iam.gserviceaccount.com",
                     "MYPAGE_GCP_WIF_PROVIDER": "projects/1/locations/global/workloadIdentityPools/mypage-foundation/providers/github-actions"}
        terraform = {"MYPAGE_MODE": "desired-apply", "TF_WORKSPACE": "default"}
        cases = (
            ("api", backend.context, "deploy-mypage-api.yml", {}),
            ("frontend", hosting.context, "deploy-mypage-frontend.yml", {}),
            ("operator", operator.context, "deploy-mypage-maintenance.yml", {}),
            ("api-image", image_ops.preflight, "deploy-mypage-api.yml", image_env | {"MYPAGE_IMAGE_COMPONENT": "api"}),
            ("operator-image", image_ops.preflight, "deploy-mypage-maintenance.yml",
             image_env | {"MYPAGE_IMAGE_COMPONENT": "maintenance-operator"}),
            ("terraform-plan", lambda env: c.context(env, "plan"), "terraform.yml", terraform | {"MYPAGE_MODE": "desired-plan"}),
            ("terraform-apply", lambda env: c.context(env, "apply"), "terraform.yml", terraform),
        )
        for name, check, workflow, extra in cases:
            with self.subTest(operation=name):
                check(run_env(workflow, OWNER, **extra))
                with self.assertRaises(ValueError):
                    check(run_env(workflow, MACHINE, **extra))
        # DEV 専用の入口からは、オーナーでも Operator・Terraform・Apply 用の本人情報を使えない。
        for name, check, _, extra in cases[2:]:
            for workflow in ENTRIES.values():
                with self.subTest(operation=name, workflow=workflow), self.assertRaises(ValueError):
                    check(run_env(workflow, OWNER, **extra))

    def test_only_dev_entries_name_a_provider_and_owner_entries_keep_the_environment_variable(self):
        for component, module in (("backend", backend), ("hosting", hosting)):
            for workflow, expected in ((c.RELEASES[component]["caller"], None),
                                       (c.DEV_DISPATCHES[component]["caller"], c.dev_dispatch_provider(component))):
                with self.subTest(component=component, workflow=workflow), tempfile.TemporaryDirectory() as directory:
                    output = Path(directory) / "output"
                    module.publish_target({"GITHUB_WORKFLOW_REF": workflow, "GITHUB_OUTPUT": str(output)})
                    values = dict(line.split("=", 1) for line in output.read_text().splitlines())
                    self.assertEqual(values.get("workload_identity_provider"), expected)
                    self.assertEqual(values["service_account"], c.release_account(component))
                    self.assertEqual(values["project"], "test-youtube-study-space")


class TrustTest(unittest.TestCase):
    def test_dev_provider_conditions_pin_every_claim_and_pair_each_id_with_its_login(self):
        for component, workflow in ENTRIES.items():
            condition = c.dev_dispatch_condition(component)
            with self.subTest(component=component):
                for text in ('assertion.repository_id == "340900071"', 'assertion.repository_owner_id == "54093651"',
                             'assertion.ref == "refs/heads/dev"', 'assertion.event_name == "workflow_dispatch"',
                             'assertion.run_attempt == "1"', 'assertion.environment == "mypage-dev-' + component + '"',
                             'assertion.workflow_ref == ' + json.dumps(c.workflow_ref(workflow)),
                             'assertion.job_workflow_ref == ' + json.dumps(c.DEV_DISPATCHES[component]["reusable"]),
                             'assertion.workflow_sha == assertion.job_workflow_sha', 'assertion.sub == '):
                    self.assertIn(text, condition)
                self.assertIn('((assertion.actor_id == "54093651" && assertion.actor == "kani3camp") || '
                              '(assertion.actor_id == "370935761" && assertion.actor == "chee-su"))', condition)
                self.assertEqual(condition.count(" || "), 1)
                for absent in ("matches", "startsWith", "refs/heads/main", "mypage-prod", "foundation", "operator", "pull_request"):
                    self.assertNotIn(absent, condition)
                self.assertLessEqual(len(condition), c.CONDITION_LIMIT)

    def test_dev_identities_never_reuse_an_owner_only_one(self):
        self.assertEqual(c.dev_dispatch_account("image"), "mypage-image-push@test-youtube-study-space.iam.gserviceaccount.com")
        for component in c.DEV_DISPATCHES:
            self.assertNotEqual(c.DEV_DISPATCH_PROVIDER, c.RELEASE_PROVIDER)
            self.assertEqual([member.rsplit("/subject/", 1)[1] for member in c.dev_dispatch_members(component)],
                             ["340900071:mypage-dev-" + component + ":" + actor for actor in ("54093651", "370935761")])
            for name in ("mypage-foundation", "mypage-operator", "mypage-maintenance"):
                self.assertNotIn(name, c.dev_dispatch_provider(component) + c.dev_dispatch_account(component))
        # google.subject は pool の中でだけ区別される。DEV 専用の pool は、互いにもオーナー用とも共用しない。
        pools = [entry["pool"] for entry in (*c.DEV_DISPATCHES.values(), *c.RELEASES.values())]
        self.assertEqual(len(pools), len(set(pools)))

    def test_owner_only_trust_is_unchanged_in_both_environments(self):
        # オーナー用の条件・許可・AWS State の信頼の全文のハッシュ。オーナー用の trust を意図して変えるときだけ更新する。
        expected = {"development": "965f44974731aef1055035b1694c1cd62c6cd27ee094ca17ece6064889213571", "production": "84312fab11724f7828e741616b529267dffb42b8a40b9cd590841fb6433103ee"}
        code = ("import json, foundation_contract as c; print(json.dumps([[n, c.release_condition(n), c.release_member(n), "
                "c.release_provider(n), c.release_account(n)] for n in sorted(c.RELEASES)] + [c.provider_condition(), "
                "c.trust_policy('1' * 12, 'plan'), c.trust_policy('1' * 12, 'apply')], sort_keys=True))")
        for target, digest in expected.items():
            with self.subTest(target=target):
                output = self.run_target(target, code)
                self.assertNotIn("370935761", output)
                self.assertEqual(hashlib.sha256(output.encode()).hexdigest(), digest)

    def test_production_has_no_dev_dispatch(self):
        code = """
import json
import foundation_contract as c
import hosting_release as h, dev_image_release as i
result = {}
def attempt(name, call):
    try:
        call(); result[name] = 'admitted'
    except ValueError as error:
        result[name] = str(error)
sha = 'a' * 40
for workflow, component in (('deploy-mypage-api-dev.yml', 'backend'), ('deploy-mypage-frontend-dev.yml', 'hosting'),
                            ('deploy-mypage-api.yml', 'backend'), ('deploy-mypage-frontend.yml', 'hosting')):
    env = {'GITHUB_REPOSITORY': c.REPOSITORY, 'GITHUB_REPOSITORY_ID': '340900071', 'GITHUB_REPOSITORY_OWNER_ID': '54093651',
           'GITHUB_ACTOR_ID': '370935761', 'GITHUB_ACTOR': 'chee-su', 'GITHUB_TRIGGERING_ACTOR': 'chee-su',
           'GITHUB_EVENT_NAME': 'workflow_dispatch', 'GITHUB_RUN_ATTEMPT': '1', 'GITHUB_REF': c.REF, 'GITHUB_RUN_ID': '1',
           'GITHUB_WORKFLOW_REF': c.workflow_ref(workflow), 'GITHUB_SHA': sha, 'MYPAGE_HOSTING_EXPECTED_SHA': sha,
           'MYPAGE_IMAGE_EXPECTED_SHA': sha}
    attempt(workflow, lambda: h.context(env, component=component))
    attempt('image:' + workflow, lambda: i.context(env))
attempt('condition', lambda: c.dev_dispatch_condition('image'))
attempt('member', lambda: c.dev_dispatch_members('backend'))
print(json.dumps(result))
"""
        result = json.loads(self.run_target("production", code, MYPAGE_HOSTING_BACKEND_HOST="mypage-api-abc123def4-dt.a.run.app"))
        self.assertEqual(len(result), 10)
        self.assertNotIn("admitted", result.values())

    @staticmethod
    def run_target(target, code, **extra):
        env = {key: value for key, value in os.environ.items() if not key.startswith(("MYPAGE_", "GITHUB_"))}
        result = subprocess.run([sys.executable, "-c", code], capture_output=True, text=True, timeout=60,
                                env=env | {"MYPAGE_TARGET": target, "PYTHONPATH": str(SCRIPTS)} | extra)
        if result.returncode != 0:
            raise AssertionError(result.stderr[-2000:])
        return result.stdout


class ImageReleaseTest(unittest.TestCase):
    """Docker と Registry の応答だけを偽物にし、封をしたイメージ以外が登録されないことを確かめる。"""
    DIGEST = "sha256:" + "d" * 64

    def setUp(self):
        directory = tempfile.TemporaryDirectory()
        self.addCleanup(directory.cleanup)
        self.root = Path(directory.name)
        self.commands, self.tag_exists, self.revision = [], False, SHA
        for target, name, value in ((image_ops, "run", self.docker), (image_ops.ops, "request", self.registry)):
            patcher = patch.object(target, name, value)
            patcher.start()
            self.addCleanup(patcher.stop)
        silence = contextlib.redirect_stdout(io.StringIO())
        silence.__enter__()
        self.addCleanup(silence.__exit__, None, None, None)

    def env(self, **extra):
        return run_env(ENTRIES["image"], RUNNER_TEMP=str(self.root), GITHUB_OUTPUT=str(self.root / "output"),
                       MYPAGE_IMAGE_ACCESS_TOKEN="synthetic-token", **extra)

    def docker(self, arguments, *, input_value=None):
        self.commands.append(arguments[:2])
        if arguments[:2] == ["docker", "save"]:
            Path(arguments[3]).write_bytes(b"synthetic-image")
        if arguments[:2] == ["docker", "push"]:
            self.tag_exists = True
        if arguments[:3] == ["docker", "image", "inspect"]:
            if "Labels" in arguments[4]:
                return json.dumps({"org.opencontainers.image.revision": self.revision})
            return json.dumps([image.images.runtime.REPOSITORY + "@" + self.DIGEST])
        return ""

    def registry(self, url, token):
        self.assertEqual(token, "synthetic-token")
        if "/tags/" not in url:
            return {"name": image_ops.PREFIX, "format": "DOCKER", "mode": "STANDARD_REPOSITORY",
                    "dockerConfig": {"immutableTags": True}}
        self.assertTrue(url.endswith("/packages/mypage-api/tags/" + SHA))
        if not self.tag_exists:
            raise image_ops.ops.urllib.error.HTTPError(url, 404, "", {}, None)
        return {"version": image_ops.PREFIX + "/packages/mypage-api/versions/" + self.DIGEST}

    def outputs(self):
        return dict(line.split("=", 1) for line in (self.root / "output").read_text().splitlines())

    def test_build_never_logs_in_and_push_publishes_only_the_sealed_api_image(self):
        image.build(self.env())
        self.assertNotIn(["docker", "login"], self.commands)
        self.assertNotIn(["docker", "push"], self.commands)
        sealed = self.outputs()["archive_sha256"]
        self.commands.clear()
        image.push(self.env(MYPAGE_IMAGE_ARCHIVE_SHA256=sealed))
        self.assertEqual(self.outputs()["image_digest"], image.images.runtime.REPOSITORY + "@" + self.DIGEST)
        # 資格情報を持つジョブは、リポジトリの検査スクリプトやビルドを実行しない。
        self.assertEqual({command[0] for command in self.commands}, {"docker"})
        self.assertNotIn(["docker", "build"], self.commands)

    def test_push_stops_before_login_for_another_archive_revision_or_an_existing_tag(self):
        image.build(self.env())
        sealed = self.outputs()["archive_sha256"]
        for name, setup, env in (
            ("archive", lambda: None, self.env(MYPAGE_IMAGE_ARCHIVE_SHA256="0" * 64)),
            ("no-archive-digest", lambda: None, self.env()),
            ("revision", lambda: setattr(self, "revision", "b" * 40), self.env(MYPAGE_IMAGE_ARCHIVE_SHA256=sealed)),
            ("tag", lambda: setattr(self, "tag_exists", True), self.env(MYPAGE_IMAGE_ARCHIVE_SHA256=sealed)),
            ("state-credentials", lambda: None, self.env(MYPAGE_IMAGE_ARCHIVE_SHA256=sealed, AWS_ACCESS_KEY_ID="synthetic")),
        ):
            self.commands.clear()
            self.revision, self.tag_exists = SHA, False
            setup()
            with self.subTest(case=name), self.assertRaises(ValueError):
                image.push(env)
            self.assertNotIn(["docker", "login"], self.commands)


class FakeGcloud:
    """dev_dispatch_identity.py が使う gcloud の命令だけを、メモリ上の状態で再現する。"""

    def __init__(self):
        self.accounts = {c.release_account(name): self.owner_policy(name) for name in ("backend", "hosting")}
        self.pools = {name: {} for name in ("mypage-backend", "mypage-hosting", "mypage-operator", "mypage-foundation")}
        for name in ("backend", "hosting"):
            # DEV の実物は手作業で作られ、括弧・並び順・run_attempt の有無が正本と違う。
            terms = [term for term in c.release_condition(name)[1:-1].split(" && ") if "run_attempt ==" not in term]
            self.pools["mypage-" + name]["github-actions"] = {
                "attributeCondition": " && ".join(reversed(terms)), "attributeMapping": {"google.subject": c.RELEASE_SUBJECT},
                "oidc": {"issuerUri": identity.ISSUER}}
        self.repository, self.project, self.keys, self.disabled = [], [], [], set()
        self.writes, self.fail_at = [], None

    @staticmethod
    def owner_policy(name):
        return [{"role": identity.FEDERATION_ROLE, "members": [c.release_member(name)]}]

    @staticmethod
    def pool_member(pool, name="*", kind="principalSet"):
        return kind + "://iam.googleapis.com/projects/" + c.PROJECT_NUMBER + "/locations/global/workloadIdentityPools/" + pool + "/" + name

    def add(self, bindings, role, member):
        for item in bindings:
            if item["role"] == role:
                if member not in item["members"]:
                    item["members"].append(member)
                return
        bindings.append({"role": role, "members": [member]})

    def __call__(self, arguments, *, attempts=1):
        options = dict(item.split("=", 1) for item in arguments if item.startswith("--"))
        words = [item for item in arguments if not item.startswith("--")]
        action, target = " ".join(words), words[-1]
        if any(verb in words for verb in ("create", "create-oidc", "add-iam-policy-binding", "remove-iam-policy-binding")):
            if self.fail_at == len(self.writes):
                raise c.ContractError("dev-identity-command")
            self.writes.append((action, options))
        pools = "projects/" + c.PROJECT_NUMBER + "/locations/global/workloadIdentityPools/"
        if action.startswith("projects describe"):
            return {"projectNumber": c.PROJECT_NUMBER}
        if action.startswith("projects get-iam-policy"):
            return {"bindings": self.project}
        if action == "iam service-accounts list":
            return [{"email": email} | ({"disabled": True} if email in self.disabled else {}) for email in self.accounts]
        if action.startswith("iam service-accounts keys list"):
            return self.keys
        if action.startswith("iam service-accounts get-iam-policy"):
            return {"bindings": copy.deepcopy(self.accounts[target])}
        if action.startswith("iam service-accounts create"):
            self.accounts[target + "@" + c.PROJECT + ".iam.gserviceaccount.com"] = []
        elif action.startswith("iam service-accounts add-iam-policy-binding"):
            self.add(self.accounts[target], options["--role"], options["--member"])
        elif action.startswith("iam service-accounts remove-iam-policy-binding"):
            item = next(item for item in self.accounts[target] if item["role"] == options["--role"] and not item.get("condition"))
            item["members"].remove(options["--member"])
            if not item["members"]:
                self.accounts[target].remove(item)
        elif action == "iam workload-identity-pools list":
            return [{"name": pools + name, "state": "ACTIVE"} for name in self.pools]
        elif action.startswith("iam workload-identity-pools create"):
            c.need(target not in self.pools, "pool-exists")
            self.pools[target] = {}
        elif action == "iam workload-identity-pools providers list":
            pool = options["--workload-identity-pool"]
            return [{"name": pools + pool + "/providers/" + name, "state": "ACTIVE"} | value
                    for name, value in self.pools[pool].items()]
        elif action.startswith("iam workload-identity-pools providers create-oidc"):
            key, value = options["--attribute-mapping"].split("=", 1)
            self.pools[options["--workload-identity-pool"]][target] = {
                "attributeCondition": options["--attribute-condition"], "attributeMapping": {key: value},
                "oidc": {"issuerUri": options["--issuer-uri"]}}
        elif action.startswith("artifacts repositories get-iam-policy"):
            return {"bindings": copy.deepcopy(self.repository)}
        elif action.startswith("artifacts repositories add-iam-policy-binding"):
            self.add(self.repository, options["--role"], options["--member"])
        else:
            raise AssertionError(action)


class IdentityScriptTest(unittest.TestCase):
    def setUp(self):
        self.cloud = FakeGcloud()

    def run_script(self, *arguments):
        with patch.object(identity, "gcloud", self.cloud), contextlib.redirect_stdout(io.StringIO()) as output, \
                contextlib.redirect_stderr(io.StringIO()):
            identity.main(list(arguments))
        return output.getvalue()

    def test_preview_never_writes(self):
        self.assertIn("mypage-image-push", self.run_script())
        self.run_script("--revoke")
        self.assertEqual(self.cloud.writes, [])

    def test_apply_adds_only_the_dev_dispatch_grants_and_is_idempotent(self):
        before = copy.deepcopy(self.cloud.pools)
        owner = copy.deepcopy(self.cloud.accounts)
        self.run_script("--apply")
        writes = list(self.cloud.writes)
        self.assertEqual(self.cloud.repository, [{"role": "roles/artifactregistry.writer", "members": [
            "serviceAccount:mypage-image-push@test-youtube-study-space.iam.gserviceaccount.com"]}])
        self.assertEqual(self.cloud.project, [])
        for name in ("backend", "hosting", "image"):
            self.assertEqual(self.cloud.accounts[c.dev_dispatch_account(name)],
                             [{"role": "roles/iam.workloadIdentityUser", "members":
                               ([c.release_member(name)] if name in c.RELEASES else []) + c.dev_dispatch_members(name)}])
        # 既存の pool は変わらず、増えるのは DEV 専用の pool に1つずつの provider だけ。
        self.assertEqual({name: self.cloud.pools[name] for name in before}, before)
        self.assertEqual({name: list(self.cloud.pools[name]) for name in self.cloud.pools if name not in before},
                         {"mypage-dev-" + name: ["github-actions-dev"] for name in ("backend", "hosting", "image")})
        self.assertEqual(set(self.cloud.accounts) - set(owner), {c.dev_dispatch_account("image")})
        # 利用の許可は、条件つきの provider がそろったあとにだけ足す。
        kinds = ["grant" if "service-accounts add-iam-policy-binding" in action else "setup" for action, _ in writes]
        self.assertEqual(kinds, sorted(kinds, reverse=True))
        self.assertIn("変更はありません", self.run_script("--apply"))
        self.assertEqual(self.cloud.writes, writes)

    def test_rerun_after_any_partial_failure_reaches_the_same_state(self):
        self.run_script("--apply")
        complete, total = self.cloud, len(self.cloud.writes)
        for position in range(total):
            self.cloud = FakeGcloud()
            self.cloud.fail_at = position
            with self.subTest(position=position):
                with self.assertRaises(c.ContractError):
                    self.run_script("--apply")
                self.cloud.fail_at = None
                self.run_script("--apply")
                self.assertEqual((self.cloud.accounts, self.cloud.pools, self.cloud.repository),
                                 (complete.accounts, complete.pools, complete.repository))

    def test_revoke_closes_the_dev_entries_keeps_the_owner_entries_and_can_be_undone(self):
        self.run_script("--apply")
        enabled = copy.deepcopy(self.cloud.accounts)
        self.assertIn("残っていません", self.run_script("--revoke", "--apply"))
        self.assertNotIn("workloadIdentityPools/mypage-dev-", json.dumps(self.cloud.accounts))
        self.assertEqual(self.cloud.accounts[c.dev_dispatch_account("image")], [])
        for name in ("backend", "hosting"):
            self.assertEqual(self.cloud.accounts[c.release_account(name)], FakeGcloud.owner_policy(name))
        self.run_script("--apply")
        self.assertEqual(self.cloud.accounts, enabled)

    def test_revoke_also_removes_pool_wide_grants_of_the_dev_pools(self):
        for name in ("backend", "hosting", "image"):
            for role in (identity.FEDERATION_ROLE, "roles/iam.serviceAccountTokenCreator"):
                for scope in ("*", "attribute.actor/chee-su", "group/any"):
                    self.cloud = FakeGcloud()
                    self.run_script("--apply")
                    self.cloud.add(self.cloud.accounts[c.dev_dispatch_account(name)], role,
                                   FakeGcloud.pool_member("mypage-dev-" + name, scope))
                    with self.subTest(component=name, role=role, scope=scope):
                        self.run_script("--revoke", "--apply")
                        self.assertNotIn("workloadIdentityPools/mypage-dev-", json.dumps(self.cloud.accounts))

    def test_revoke_fails_when_any_other_path_to_the_accounts_remains(self):
        backend_account = c.release_account("backend")
        old_pool = FakeGcloud.pool_member("mypage-backend")
        dev_pool = FakeGcloud.pool_member("mypage-dev-backend")
        cases = {
            "owner-pool-wide": lambda cloud: cloud.add(cloud.accounts[backend_account], identity.FEDERATION_ROLE, old_pool),
            "conditional": lambda cloud: cloud.accounts[backend_account].append(
                {"role": identity.FEDERATION_ROLE, "members": [dev_pool], "condition": {"expression": "true"}}),
            "project": lambda cloud: cloud.add(cloud.project, "roles/viewer", dev_pool),
            "registry": lambda cloud: cloud.add(cloud.repository, "roles/artifactregistry.reader", dev_pool),
        }
        for name, change in cases.items():
            self.cloud = FakeGcloud()
            self.run_script("--apply")
            change(self.cloud)
            with self.subTest(case=name):
                with self.assertRaisesRegex(c.ContractError, "dev-identity-revoke-remaining"):
                    self.run_script("--revoke", "--apply")
                # 失敗として知らせる場合も、外せる許可は先に外してある。
                self.assertFalse(set(c.dev_dispatch_members("backend")) & {
                    member for item in self.cloud.accounts[backend_account] for member in item["members"]})
                with self.assertRaisesRegex(c.ContractError, "dev-identity-revoke-remaining"):
                    self.run_script("--revoke")

    def test_an_extra_provider_beside_the_enabled_one_stops(self):
        for name in ("backend", "hosting", "image"):
            self.cloud = FakeGcloud()
            self.run_script("--apply")
            self.cloud.pools["mypage-dev-" + name]["another"] = {"attributeCondition": "true"}
            for arguments in ([], ["--apply"]):
                with self.subTest(component=name, arguments=arguments), \
                        self.assertRaisesRegex(c.ContractError, "dev-identity-extra-provider"):
                    self.run_script(*arguments)

    def test_revoke_removes_every_dev_grant_even_when_an_account_is_disabled(self):
        self.run_script("--apply")
        self.cloud.disabled.add(c.dev_dispatch_account("image"))
        self.run_script("--revoke", "--apply")
        self.assertNotIn("workloadIdentityPools/mypage-dev-", json.dumps(self.cloud.accounts))

    def test_owner_pool_with_another_or_a_loosened_provider_stops_enabling_and_fails_after_revoking(self):
        owner = "mypage-backend"
        condition = FakeGcloud().pools[owner]["github-actions"]["attributeCondition"]
        cases = {
            "another": lambda pool: pool.update({"another": dict(pool["github-actions"])}),
            "loosened": lambda pool: pool["github-actions"].update(
                attributeCondition=condition.replace('assertion.actor_id == "54093651" && ', "")),
        }
        for name, change in cases.items():
            self.cloud = FakeGcloud()
            self.run_script("--apply")
            change(self.cloud.pools[owner])
            before = copy.deepcopy(self.cloud.pools)
            with self.subTest(case=name):
                self.cloud.writes.clear()
                with self.assertRaisesRegex(c.ContractError, "dev-identity-owner-provider"):
                    self.run_script("--apply")
                self.assertEqual(self.cloud.writes, [])
                with self.assertRaisesRegex(c.ContractError, "dev-identity-owner-provider"):
                    self.run_script("--revoke", "--apply")
                self.assertNotIn("workloadIdentityPools/mypage-dev-", json.dumps(self.cloud.accounts))
                self.assertEqual(self.cloud.pools, before)

    def test_unexpected_cloud_state_stops_before_any_write(self):
        member = "serviceAccount:" + c.dev_dispatch_account("image")

        def with_image(change):
            def mutate(cloud):
                cloud.accounts[c.dev_dispatch_account("image")] = []
                change(cloud)
            return mutate

        cases = {
            "provider-drift": lambda cloud: cloud.pools.update(
                {"mypage-dev-backend": {c.DEV_DISPATCH_PROVIDER: {"attributeCondition": "true"}}}),
            "missing-owner-provider": lambda cloud: cloud.pools["mypage-hosting"].clear(),
            "disabled-account": lambda cloud: cloud.disabled.add(c.release_account("backend")),
            "missing-backend": lambda cloud: cloud.accounts.pop(c.release_account("backend")),
            "project-wide-impersonation": lambda cloud: cloud.add(
                cloud.project, "roles/iam.serviceAccountTokenCreator", cloud.pool_member("another")),
            "project-dev-pool": lambda cloud: cloud.add(cloud.project, "roles/viewer", cloud.pool_member("mypage-dev-image")),
            "image-other-registry-role": with_image(lambda cloud: cloud.add(
                cloud.repository, "roles/artifactregistry.admin", member)),
            "image-project-role": with_image(lambda cloud: cloud.add(cloud.project, "roles/editor", member)),
            "image-key": with_image(lambda cloud: cloud.keys.append({"name": "key"})),
            "image-other-user": with_image(lambda cloud: cloud.add(
                cloud.accounts[c.dev_dispatch_account("image")], identity.FEDERATION_ROLE, "allUsers")),
            "image-service-account-user": with_image(lambda cloud: cloud.add(
                cloud.accounts[c.dev_dispatch_account("image")], "roles/iam.serviceAccountUser", "user:someone")),
        }
        for pool in ("mypage-backend", "mypage-dev-hosting"):
            cases["extra-provider-" + pool] = lambda cloud, pool=pool: cloud.pools.setdefault(pool, {}).update(
                {"another": {"attributeCondition": "true"}})
        # 既存の配備用の SA に、広い許可・別の pool・別の利用者・別のロールの許可が残っている場合。
        for component in ("backend", "hosting"):
            for name, role, grant in (
                    ("pool-wide", identity.FEDERATION_ROLE, FakeGcloud.pool_member("mypage-" + component)),
                    ("dev-pool-wide", identity.FEDERATION_ROLE, FakeGcloud.pool_member("mypage-dev-" + component)),
                    ("attribute", identity.FEDERATION_ROLE, FakeGcloud.pool_member("mypage-" + component, "attribute.actor/chee-su")),
                    ("other-pool", identity.FEDERATION_ROLE, FakeGcloud.pool_member("another", "subject/x", "principal")),
                    ("other-actor", identity.FEDERATION_ROLE, c.release_member(component).replace(":54093651", ":370935761")),
                    ("token-creator", "roles/iam.serviceAccountTokenCreator", c.release_member(component)),
                    ("everyone", "roles/iam.serviceAccountUser", "allAuthenticatedUsers")):
                cases[component + "-" + name] = lambda cloud, component=component, role=role, grant=grant: cloud.add(
                    cloud.accounts[c.release_account(component)], role, grant)
            cases[component + "-conditional"] = lambda cloud, component=component: cloud.accounts[
                c.release_account(component)][0].update(condition={"expression": "true"})
        for name, mutate in cases.items():
            self.cloud = FakeGcloud()
            mutate(self.cloud)
            with self.subTest(case=name), self.assertRaises(c.ContractError):
                self.run_script("--apply")
            self.assertEqual(self.cloud.writes, [], name)


if __name__ == "__main__":
    unittest.main()
