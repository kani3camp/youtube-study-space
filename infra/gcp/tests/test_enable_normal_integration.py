#!/usr/bin/env python3
"""DEVの本人限定・任意ブランチ実行とPR Plan、Environmentのbranch制限解除の範囲を検証する。"""
from copy import deepcopy
from contextlib import redirect_stdout
import hashlib
import io
from pathlib import Path
import sys
import unittest
from unittest.mock import patch

sys.path.insert(0, str(Path(__file__).resolve().parents[1] / "scripts"))
import enable_normal_integration as op
import bootstrap_normal_ops as bootstrap
import terraform_actors

ACCOUNT = "123456789012"


def role(kind):
    provider = f"arn:aws:iam::{ACCOUNT}:oidc-provider/token.actions.githubusercontent.com"
    condition = {
        "StringEquals": {"token.actions.githubusercontent.com:aud": "sts.amazonaws.com",
                         "token.actions.githubusercontent.com:actor_id": "54093651"},
        "StringLike": {
            "token.actions.githubusercontent.com:sub":
                op.custom_subject(kind, op.LEGACY_AWS_REF)
        },
    }
    return {"RoleName": "youtube-study-space-terraform-dev-" + kind,
            "RoleId": "AROA" + kind,
            "Arn": f"arn:aws:iam::{ACCOUNT}:role/youtube-study-space-terraform-dev-{kind}",
            "AssumeRolePolicyDocument": {
                "Version": "2012-10-17",
                "Statement": [{"Effect": "Allow",
                               "Action": "sts:AssumeRoleWithWebIdentity",
                               "Principal": {"Federated": provider},
                               "Condition": condition}],
            }}


def environment(role, restricted=True):
    return {'id': 100 if role == 'plan' else 200, 'name': 'terraform-dev-' + role,
            'can_admins_bypass': True,
            'deployment_branch_policy': {'custom_branch_policies': True, 'protected_branches': False} if restricted else None,
            'protection_rules': [{'type': 'branch_policy'}] if restricted else []}


class BranchAuthorizationTest(unittest.TestCase):
    def test_gcp_condition_is_branch_name_agnostic(self):
        condition = bootstrap.DELEGATED_CONDITION
        clauses = bootstrap.clauses()
        self.assertLessEqual(len(bootstrap.condition(op.CALLERS, dev_caller=True)), 4096)
        self.assertIn("assertion.ref.startsWith('refs/heads/')", condition)
        self.assertIn("assertion.ref != 'refs/heads/main'", condition)
        self.assertIn("assertion.workflow_ref == 'kani3camp/youtube-study-space/.github/workflows/terraform.yml@' + assertion.ref", condition)
        self.assertIn("' + assertion.ref", condition)
        self.assertIn("assertion.repository_id == '340900071'", condition)
        self.assertIn("assertion.job_workflow_sha == assertion.sha", condition)
        # The owner's clauses name no branch; only the DEV-only caller clause pins refs/heads/dev.
        for name in ('dispatch', 'pull_request'):
            self.assertNotIn("refs/heads/dev", clauses[name])
        self.assertEqual(condition.count("refs/heads/dev"), clauses['dev_caller'].count("refs/heads/dev"))
        self.assertNotIn("integration/gcp-terraform-normal-ops", condition)

    def owner_condition(self):
        clauses = bootstrap.clauses()
        owner = " && ".join(["((" + clauses['dispatch'] + ") || (" + clauses['pull_request'] + "))",
                             "assertion.actor_id == '54093651'", "assertion.actor == 'kani3camp'"])
        return owner, clauses['dev_caller']

    def test_owner_clauses_are_byte_identical_to_the_owner_only_condition(self):
        # The existing owner path is not widened: removing the DEV-only caller OR yields
        # exactly the owner-only condition reviewed before #1873 (1172 characters).
        owner, dev_caller = self.owner_condition()
        condition = bootstrap.DELEGATED_CONDITION
        self.assertEqual(condition.count("((" + owner + ") || (" + dev_caller + "))"), 1)
        before = condition.replace("((" + owner + ") || (" + dev_caller + "))", owner)
        self.assertEqual(len(before), 1172)
        self.assertEqual(hashlib.sha256(before.encode()).hexdigest(),
                         "0c8313338c7b0fe3b0b0500c72c36d435549ad4aacc616fa0bc1d3fe613a8681")
        self.assertNotIn('370935761', owner)
        self.assertNotIn('terraform-dev.yml', owner)
        # The owner-only default (initial build and recovery) is that same pre-#1873 string.
        self.assertEqual(bootstrap.OWNER_CONDITION, before)
        for marker in ('370935761', 'chee-su', 'terraform-dev.yml'):
            self.assertNotIn(marker, bootstrap.OWNER_CONDITION)

    def test_gcp_dev_caller_clause_is_the_first_dev_dispatch_of_terraform_dev_yml_only(self):
        self.assertEqual(terraform_actors.delegated(), {'370935761': 'chee-su'})
        self.assertEqual(terraform_actors.DEV_ACTORS, {'54093651': 'kani3camp', '370935761': 'chee-su'})
        _, dev_caller = self.owner_condition()
        workflows = 'kani3camp/youtube-study-space/.github/workflows/'
        for clause in ("((assertion.actor_id == '370935761' && assertion.actor == 'chee-su') || "
                       "(assertion.actor_id == '54093651' && assertion.actor == 'kani3camp'))",
                       "assertion.ref == 'refs/heads/dev'", "assertion.event_name == 'workflow_dispatch'",
                       "assertion.workflow_ref == '" + workflows + "terraform-dev.yml@refs/heads/dev'",
                       "assertion.job_workflow_ref == '" + workflows + "gcp-terraform-authenticated.yml@refs/heads/dev'",
                       "assertion.run_attempt == '1'",
                       "assertion.environment in ['terraform-dev-plan', 'terraform-dev-apply']"):
            self.assertIn(clause, dev_caller)
        # No PR, no ref taken from the token, no retry, no Production Environment, never terraform.yml.
        for absent in ('pull_request', 'assertion.ref.', "+ assertion.ref", 'matches(', 'terraform-prod',
                       '/terraform.yml@'):
            self.assertNotIn(absent, dev_caller)
        # The delegate appears only in the DEV-only caller clause.
        self.assertEqual(bootstrap.DELEGATED_CONDITION.count('370935761'), 1)
        self.assertEqual(bootstrap.DELEGATED_CONDITION.count('terraform-dev.yml'), 1)
        self.assertLessEqual(len(bootstrap.DELEGATED_CONDITION), 4096)

    def test_gcp_pr_clause_admits_only_the_plan_environment_from_terraform_yml(self):
        condition = bootstrap.DELEGATED_CONDITION
        dispatch, pull_request = bootstrap.clauses()['dispatch'], bootstrap.clauses()['pull_request']
        self.assertIn("assertion.event_name == 'workflow_dispatch'", dispatch)
        self.assertIn("assertion.event_name == 'pull_request'", pull_request)
        self.assertIn("assertion.environment == 'terraform-dev-plan'", pull_request)
        self.assertNotIn('terraform-dev-apply', pull_request)
        self.assertIn("assertion.ref.matches('^refs/pull/[1-9][0-9]{0,8}/merge$')", pull_request)
        self.assertIn("gcp-terraform-authenticated.yml@' + assertion.ref", pull_request)
        # The transitional ci.yml caller is never admitted for a PR.
        self.assertNotIn('ci.yml', bootstrap.clauses(op.CALLERS)['pull_request'])
        self.assertIn("assertion.run_attempt == '1'", dispatch)
        self.assertNotIn("assertion.run_attempt == '1'", pull_request)
        self.assertIn("assertion.run_attempt.matches('^[1-9][0-9]*$')", pull_request)
        # Owner and repository limits apply to both clauses (the owner ID also appears,
        # paired with its login, in the separate DEV-only caller clause).
        _, dev_caller = self.owner_condition()
        for clause in ("assertion.actor_id == '54093651'", "assertion.repository_id == '340900071'"):
            self.assertEqual(condition.count(clause) - dev_caller.count(clause), 1)
            self.assertNotIn(clause, dispatch)
            self.assertNotIn(clause, pull_request)

    def test_pr_subject_is_plan_only_and_terraform_yml_only(self):
        subject = op.custom_subject('plan', op.PR_AWS_REF, event_name='pull_request')
        self.assertIn('environment:terraform-dev-plan', subject)
        self.assertIn('event_name:pull_request', subject)
        self.assertIn('gcp-terraform-authenticated.yml@refs/pull/*/merge', subject)
        for args in (('apply', op.PR_AWS_REF, 'terraform.yml', 'pull_request'),
                     ('plan', op.PR_AWS_REF, 'ci.yml', 'pull_request'),
                     ('plan', op.PR_AWS_REF, 'terraform.yml', 'push')):
            with self.subTest(args=args), self.assertRaises(op.Stop):
                op.custom_subject(*args)

    def test_existing_aws_branch_agnostic_trust_is_read_only_valid(self):
        for kind in ("plan", "apply"):
            fixture = role(kind)
            original = deepcopy(fixture)
            op.audit_aws_role(fixture["AssumeRolePolicyDocument"], kind)
            self.assertEqual(fixture, original)
            invalid = deepcopy(fixture["AssumeRolePolicyDocument"])
            invalid["Statement"][0]["Condition"]["StringLike"][
                "token.actions.githubusercontent.com:sub"] = op.custom_subject(
                    kind, "refs/heads/dev")
            with self.assertRaises(op.Stop):
                op.audit_aws_role(invalid, kind)

    def test_plan_role_may_add_the_pr_subject_but_apply_role_may_not(self):
        pr_subject = op.custom_subject('plan', op.PR_AWS_REF, event_name='pull_request')
        for kind in ('plan', 'apply'):
            document = role(kind)['AssumeRolePolicyDocument']
            conditions = document['Statement'][0]['Condition']
            subject = pr_subject.replace('terraform-dev-plan', 'terraform-dev-' + kind)
            conditions['StringLike'][op.ISSUER + ':sub'] = [op.custom_subject(kind, op.LEGACY_AWS_REF), subject]
            if kind == 'plan':
                op.audit_aws_role(document, kind)
            else:
                with self.assertRaises(op.Stop):
                    op.audit_aws_role(document, kind)

    def test_aws_trust_admits_only_terraform_yml_and_rejects_the_retired_ci_yml_caller(self):
        self.assertEqual(op.CALLERS, ('terraform.yml',))
        for kind in ('plan', 'apply'):
            document = role(kind)['AssumeRolePolicyDocument']
            conditions = document['Statement'][0]['Condition']
            subjects = [op.custom_subject(kind, op.LEGACY_AWS_REF, caller) for caller in op.CALLERS]
            conditions['StringLike'][op.ISSUER + ':sub'] = subjects
            op.audit_aws_role(document, kind)
            retired = subjects[0].replace('terraform.yml@', 'ci.yml@')
            for value in (subjects + ['*'], subjects + [subjects[0]], subjects + [retired], [retired],
                          [subjects[0].replace('terraform.yml@', 'attacker.yml@')],
                          [subjects[0].replace('environment:terraform-dev-', 'environment:terraform-prod-')]):
                invalid = deepcopy(document)
                invalid['Statement'][0]['Condition']['StringLike'][op.ISSUER + ':sub'] = value
                with self.assertRaises(op.Stop):
                    op.audit_aws_role(invalid, kind)

    def test_aws_trust_rejects_wrong_repo_audience_principal_or_action(self):
        base = role("apply")["AssumeRolePolicyDocument"]
        mutations = [
            lambda p: p["Statement"][0]["Condition"]["StringLike"].update({
                "token.actions.githubusercontent.com:sub":
                    op.custom_subject("apply", op.LEGACY_AWS_REF).replace(
                        "repository_id:340900071", "repository_id:999999999")}),
            lambda p: p["Statement"][0]["Condition"]["StringEquals"].update({
                "token.actions.githubusercontent.com:aud": "wrong"}),
            lambda p: p["Statement"][0]["Principal"].update(Federated="wrong"),
            lambda p: p["Statement"][0].update(Action="sts:AssumeRole"),
        ]
        for mutate in mutations:
            candidate = deepcopy(base)
            mutate(candidate)
            with self.subTest(index=mutations.index(mutate)), self.assertRaises(op.Stop):
                op.audit_aws_role(candidate, "apply")

    def test_aws_federated_principal_array_is_audited(self):
        document = role("apply")["AssumeRolePolicyDocument"]
        trusted = document["Statement"][0]
        trusted["Principal"]["Federated"] = [trusted["Principal"]["Federated"]]
        op.audit_aws_role(document, "apply")
        # A second relaxed array-form grant must not be ignored.
        loose = deepcopy(trusted)
        loose["Condition"] = {"StringLike": {op.ISSUER + ":sub": "*"}}
        document["Statement"].append(loose)
        with self.assertRaises(op.Stop):
            op.audit_aws_role(document, "apply")

    def test_aws_rejects_all_unreviewed_webidentity_allow_shapes(self):
        base = role("apply")["AssumeRolePolicyDocument"]
        for alteration in (
            {"Principal": "*"},
            {"Principal": {"Federated": ["wrong", "other"]}},
            {"Action": "sts:*"},
            {"Action": "sts:assumerolewithwebidentity"},
            {"NotAction": "iam:*"},
            {"NotPrincipal": {"AWS": "*"}},
        ):
            candidate = deepcopy(base)
            candidate["Statement"].append(deepcopy(base["Statement"][0]) | alteration)
            with self.subTest(alteration=alteration), self.assertRaises(op.Stop):
                op.audit_aws_role(candidate, "apply")

    def test_aws_requires_native_immutable_owner_claim(self):
        for invalid in (None, "attacker", ["54093651", "attacker"]):
            candidate = role("apply")["AssumeRolePolicyDocument"]
            equals = candidate["Statement"][0]["Condition"]["StringEquals"]
            if invalid is None:
                del equals[op.ISSUER + ":actor_id"]
            else:
                equals[op.ISSUER + ":actor_id"] = invalid
            with self.subTest(invalid=invalid), self.assertRaises(op.Stop):
                op.audit_aws_role(candidate, "apply")

    def test_aws_trust_may_add_only_the_exact_dev_caller_statement(self):
        for kind in ("plan", "apply"):
            document = role(kind)["AssumeRolePolicyDocument"]
            original = deepcopy(document)
            self.assertFalse(op.audit_aws_role(document, kind))
            updated = op.with_dev_caller(document, kind)
            self.assertEqual(document, original)  # rendering never mutates the readback
            self.assertTrue(op.audit_aws_role(updated, kind))
            self.assertEqual(op.with_dev_caller(updated, kind), updated)  # idempotent
            owner, dev_caller = updated["Statement"]
            # The owner statement (terraform.yml, owner actor) is kept byte for byte.
            self.assertEqual(owner, original["Statement"][0])
            subject = op.custom_subject(kind, "refs/heads/dev", "terraform-dev.yml")
            self.assertIn("workflow_ref:kani3camp/youtube-study-space/.github/workflows/terraform-dev.yml@refs/heads/dev", subject)
            self.assertEqual(dev_caller["Condition"], {"StringEquals": {
                op.ISSUER + ":aud": "sts.amazonaws.com",
                op.ISSUER + ":sub": subject,
                op.ISSUER + ":actor_id": ["370935761", "54093651"]}})
            self.assertEqual(dev_caller["Principal"], owner["Principal"])
            for mutate in (
                lambda s: s["Condition"].update(StringLike={op.ISSUER + ":sub": op.custom_subject(kind, op.LEGACY_AWS_REF)}),
                lambda s: s["Condition"]["StringEquals"].update({op.ISSUER + ":actor_id": ["370935761", "54093651", "1"]}),
                lambda s: s["Condition"]["StringEquals"].update({op.ISSUER + ":actor_id": "370935761"}),
                # The delegate never gets the owner's terraform.yml subject.
                lambda s: s["Condition"]["StringEquals"].update({op.ISSUER + ":sub": op.custom_subject(kind, "refs/heads/dev")}),
                lambda s: s["Condition"]["StringEquals"].update({op.ISSUER + ":sub": subject.replace("refs/heads/dev", "refs/heads/feature")}),
                lambda s: s["Condition"]["StringEquals"].update({op.ISSUER + ":sub": op.custom_subject("plan", op.PR_AWS_REF, event_name="pull_request")}),
                lambda s: s["Condition"]["StringEquals"].pop(op.ISSUER + ":actor_id"),
                lambda s: s["Principal"].update(Federated="arn:aws:iam::999999999999:oidc-provider/token.actions.githubusercontent.com"),
            ):
                invalid = deepcopy(updated)
                mutate(invalid["Statement"][1])
                with self.subTest(kind=kind, index=mutate), self.assertRaises(op.Stop):
                    op.audit_aws_role(invalid, kind)
            twice = deepcopy(updated)
            twice["Statement"].append(deepcopy(dev_caller))
            with self.assertRaises(op.Stop):
                op.audit_aws_role(twice, kind)
            # The owner statement may not gain the delegate's actor ID either.
            widened = deepcopy(updated)
            widened["Statement"][0]["Condition"]["StringEquals"][op.ISSUER + ":actor_id"] = ["54093651", "370935761"]
            with self.assertRaises(op.Stop):
                op.audit_aws_role(widened, kind)

    def test_dev_caller_subject_is_dispatch_from_dev_only(self):
        for args in (("plan", "refs/heads/feature/x", "terraform-dev.yml"),
                     ("plan", op.LEGACY_AWS_REF, "terraform-dev.yml"),
                     ("plan", op.PR_AWS_REF, "terraform-dev.yml", "pull_request")):
            with self.subTest(args=args), self.assertRaises(op.Stop):
                op.custom_subject(*args)

    def test_render_aws_trust_reads_only(self):
        with patch.object(op, "aws", side_effect=[{"Account": ACCOUNT}, {"Role": role("apply")}]) as aws, \
                redirect_stdout(io.StringIO()) as log:
            op.print_aws_trust("apply")
        self.assertEqual([call.args[:2] for call in aws.call_args_list], [("sts", "get-caller-identity"), ("iam", "get-role")])
        self.assertTrue(op.audit_aws_role(op.json.loads(log.getvalue()), "apply"))

    def test_environment_read_accepts_existing_restriction_or_no_restriction(self):
        for role in ('plan', 'apply'):
            for restricted in (True, False):
                value = environment(role, restricted)
                with patch.object(op, 'gh', return_value=value):
                    endpoint, result = op.dev_environment(role)
                self.assertEqual(endpoint, f'repos/{op.REPO}/environments/terraform-dev-{role}')
                self.assertEqual(result, value)
        with patch.object(op, 'gh') as gh, self.assertRaises(op.Stop):
            op.dev_environment('prod-plan')
        gh.assert_not_called()

    def test_existing_environment_and_other_protections_cannot_be_silently_replaced(self):
        for change in ({'name': 'terraform-prod-plan'}, {'id': 'bad'},
                       {'deployment_branch_policy': {}},
                       {'protection_rules': [{'type': 'required_reviewers'}]},
                       {'protection_rules': [{'type': 'wait_timer', 'wait_timer': 5}]}):
            with patch.object(op, 'gh', return_value=environment('plan') | change), self.assertRaises(op.Stop):
                op.dev_environment('plan')
        value = environment('plan'); del value['deployment_branch_policy']
        with patch.object(op, 'gh', return_value=value), self.assertRaises(op.Stop):
            op.dev_environment('plan')

    def github_for_apply(self, history, restricted=True, operator=None):
        settings = {role: environment(role, restricted) for role in ('plan', 'apply')}
        def gh(*values, data=None):
            if values == ('user',):
                return operator if operator is not None else {'login': 'kani3camp', 'id': 54093651}
            if values == (f'repos/{op.REPO}/actions/oidc/customization/sub',):
                return {'use_default': False, 'include_claim_keys': list(op.CLAIM_KEYS)}
            method, endpoint = (values[1], values[2]) if values[0] == '-X' else ('GET', values[0])
            role = next((role for role in ('plan', 'apply')
                         if endpoint == f'repos/{op.REPO}/environments/terraform-dev-{role}'), None)
            self.assertIsNotNone(role)
            if method == 'PUT':
                self.assertEqual(data, {'deployment_branch_policy': None})
                settings[role] = environment(role, False)
                history.append((method, endpoint))
                return {}
            self.assertEqual(method, 'GET')
            return deepcopy(settings[role])
        return gh

    def test_apply_verifies_owner_and_opens_only_two_dev_environments(self):
        history = []
        def audited():
            self.assertEqual(history, [])
        output = io.StringIO()
        with patch.object(op, 'gh', side_effect=self.github_for_apply(history)), \
                patch.object(op, 'verify_aws', side_effect=audited) as aws, \
                patch.object(op, 'verify_gcp', side_effect=audited) as gcp, \
                patch.object(sys, 'argv', ['tool', '--apply']), redirect_stdout(output):
            op.main()
        aws.assert_not_called(); gcp.assert_not_called()
        self.assertEqual(history, [('PUT', f'repos/{op.REPO}/environments/terraform-dev-plan'),
                                   ('PUT', f'repos/{op.REPO}/environments/terraform-dev-apply')])
        self.assertIn('no branch restriction', output.getvalue())

    def test_apply_is_idempotent_and_preview_never_writes(self):
        for args, restricted in ((['tool'], True), (['tool', '--apply'], False)):
            history = []
            with patch.object(op, 'gh', side_effect=self.github_for_apply(history, restricted)), \
                    patch.object(op, 'verify_aws') as aws, patch.object(op, 'verify_gcp') as gcp, \
                    patch.object(sys, 'argv', args), redirect_stdout(io.StringIO()):
                op.main()
            self.assertEqual(history, [])
            aws.assert_not_called(); gcp.assert_not_called()

    def test_wrong_operator_or_failed_cloud_trust_prevents_all_environment_writes(self):
        for operator in ({'login': 'other', 'id': 54093651}, {'login': 'kani3camp', 'id': 0}):
            history = []
            with patch.object(op, 'gh', side_effect=self.github_for_apply(history, operator=operator)), \
                    patch.object(op, 'verify_aws') as aws, patch.object(op, 'verify_gcp'), \
                    patch.object(sys, 'argv', ['tool', '--apply']), self.assertRaises(op.Stop):
                op.main()
            self.assertEqual(history, []); aws.assert_not_called()
        for name in ('verify_aws', 'verify_gcp'):
            history = []
            with patch.object(op, 'gh', side_effect=self.github_for_apply(history)), \
                    patch.object(op, 'verify_aws'), patch.object(op, 'verify_gcp'), \
                    patch.object(op, name, side_effect=op.Stop('PRIVATE_CANARY')), \
                    patch.object(sys, 'argv', ['tool', '--apply', '--' + name.replace('_', '-')]), self.assertRaises(op.Stop):
                op.main()
            self.assertEqual(history, [])

    def test_failed_readback_is_not_reported_as_success(self):
        for change in ({'deployment_branch_policy': {'custom_branch_policies': True, 'protected_branches': False}},
                       {'id': 999}, {'can_admins_bypass': False}):
            history = []
            def read(role):
                value = environment(role, True)
                return (f'repos/{op.REPO}/environments/terraform-dev-{role}',
                        environment(role, False) | change if history else value)
            def update(endpoint, current):
                history.append(endpoint)
            output = io.StringIO()
            with patch.object(op, 'verify_operator'), patch.object(op, 'verify_oidc_template'), \
                    patch.object(op, 'verify_aws'), patch.object(op, 'verify_gcp'), \
                    patch.object(op, 'dev_environment', side_effect=read), \
                    patch.object(op, 'open_environment', side_effect=update), \
                    patch.object(sys, 'argv', ['tool', '--apply']), redirect_stdout(output), self.assertRaises(op.Stop):
                op.main()
            self.assertNotIn('no branch restriction', output.getvalue())

    def test_update_cannot_target_production_or_another_environment(self):
        for name in ('terraform-prod-plan', 'terraform-prod-apply', 'codeql-analysis'):
            with patch.object(op, 'gh') as gh, self.assertRaises(op.Stop):
                op.open_environment(f'repos/{op.REPO}/environments/{name}', environment('plan'))
            gh.assert_not_called()

    def test_optional_cloud_audits_are_read_only(self):
        aws_role_plan, aws_role_apply = role("plan"), role("apply")
        with patch.object(op, "aws", side_effect=[
                {"Account": ACCOUNT}, {"Role": aws_role_plan},
                {"Account": ACCOUNT}, {"Role": aws_role_apply}]), redirect_stdout(io.StringIO()) as log:
            op.verify_aws()
        self.assertIn("dev_caller=plan=absent,apply=absent", log.getvalue())

        provider = {"state": "ACTIVE",
                    "oidc": {"issuerUri": "https://token.actions.githubusercontent.com"},
                    "attributeMapping": bootstrap.MAPPING,
                    "attributeCondition": bootstrap.DELEGATED_CONDITION}
        with patch.object(op, "provider_details", return_value=provider):
            op.verify_gcp()

    def test_gcp_readback_rejects_named_branch_conditions(self):
        provider = {"state": "ACTIVE",
                    "oidc": {"issuerUri": "https://token.actions.githubusercontent.com"},
                    "attributeMapping": bootstrap.MAPPING,
                    "attributeCondition": bootstrap.DELEGATED_CONDITION}
        op.check_provider(provider)
        with self.assertRaises(op.Stop):
            op.check_provider(provider | {
                "attributeCondition": bootstrap.DELEGATED_CONDITION + " && assertion.ref == 'refs/heads/dev'"})

    def test_gcp_readback_admits_only_terraform_yml_and_rejects_the_retired_dual_caller(self):
        # The retired ci.yml caller was removed from the DEV trust; re-adding it must fail the audit.
        condition = bootstrap.DELEGATED_CONDITION
        self.assertEqual(condition, bootstrap.condition(op.CALLERS, dev_caller=True))
        self.assertNotIn('ci.yml', condition)
        provider = {'state': 'ACTIVE', 'oidc': {'issuerUri': 'https://token.actions.githubusercontent.com'},
                    'attributeMapping': bootstrap.MAPPING, 'attributeCondition': condition}
        op.check_provider(provider)
        for invalid in (bootstrap.condition(('ci.yml', 'terraform.yml')),
                        bootstrap.condition(('ci.yml', 'terraform.yml'), dev_caller=True),
                        condition.replace("assertion.actor_id == '54093651'", 'true'),
                        condition.replace('terraform.yml@', 'attacker.yml@'),
                        condition.replace('refs/heads/', 'refs/'),
                        condition.replace("assertion.environment == 'terraform-dev-plan'",
                                          "assertion.environment == 'terraform-dev-apply'"),
                        bootstrap.DELEGATED_CONDITION.replace('terraform.yml@', 'ci.yml@')):
            with self.assertRaises(op.Stop):
                op.check_provider(provider | {'attributeCondition': invalid})

    def test_gcp_readback_reports_whether_the_delegation_clause_is_present(self):
        provider = {'state': 'ACTIVE', 'oidc': {'issuerUri': 'https://token.actions.githubusercontent.com'},
                    'attributeMapping': bootstrap.MAPPING}
        for condition, present in ((bootstrap.OWNER_CONDITION, 'absent'),
                                   (bootstrap.DELEGATED_CONDITION, 'present')):
            with self.subTest(present=present), redirect_stdout(io.StringIO()) as log, \
                    patch.object(op, 'provider_details', return_value=provider | {'attributeCondition': condition}):
                op.verify_gcp()
            self.assertIn('dev_caller=' + present + '; mutation=0', log.getvalue())
        # A stopped delegation (owner-only) stays auditable, but the owner path is never loosened
        # and a named branch never enters the owner-only condition.
        for invalid in (bootstrap.OWNER_CONDITION.replace("assertion.actor_id == '54093651'", 'true'),
                        bootstrap.OWNER_CONDITION + " && assertion.ref == 'refs/heads/dev'",
                        bootstrap.OWNER_CONDITION.replace('terraform.yml@', 'ci.yml@')):
            with self.assertRaises(op.Stop):
                op.check_provider(provider | {'attributeCondition': invalid})

    def test_oidc_template_requires_ordered_custom_claims(self):
        exact = {"use_default": False, "include_claim_keys": list(op.CLAIM_KEYS)}
        with patch.object(op, "gh", return_value=exact):
            op.verify_oidc_template()
        for invalid in (
            {"use_default": True, "include_claim_keys": list(op.CLAIM_KEYS)},
            {"use_default": False, "include_claim_keys": list(reversed(op.CLAIM_KEYS))},
            {"use_default": False, "include_claim_keys": list(op.CLAIM_KEYS[:-1])},
        ):
            with patch.object(op, "gh", return_value=invalid), self.assertRaises(op.Stop):
                op.verify_oidc_template()

    def test_stop_phase_does_not_echo_provider_values(self):
        with patch.object(op, 'verify_operator'), patch.object(op, "verify_oidc_template",
                          side_effect=op.Stop("PRIVATE_CANARY")),              patch.object(sys, "argv", ["tool"]),              redirect_stdout(io.StringIO()) as output:
            with self.assertRaises(op.Stop):
                op.main()
        self.assertEqual(op.PHASE, "github_oidc_template")
        self.assertNotIn("PRIVATE_CANARY", output.getvalue())


LEGACY_OWNER_CONDITION = bootstrap.OWNER_CONDITION.replace(
    "assertion.run_attempt.matches('^[1-9][0-9]*$')", "assertion.run_attempt == '1'")


class WifDelegationModeTest(unittest.TestCase):
    """Owner-only initial build/recovery never adds the delegation clause, and never silently drops it."""

    def test_keep_preserves_the_current_delegation_state(self):
        self.assertNotEqual(LEGACY_OWNER_CONDITION, bootstrap.OWNER_CONDITION)
        for current, expected in ((None, bootstrap.OWNER_CONDITION),
                                  (bootstrap.OWNER_CONDITION, bootstrap.OWNER_CONDITION),
                                  # 4.5: refreshing an older owner condition stays owner-only.
                                  (LEGACY_OWNER_CONDITION, bootstrap.OWNER_CONDITION),
                                  (bootstrap.DELEGATED_CONDITION, bootstrap.DELEGATED_CONDITION)):
            with self.subTest(current=current and current[-40:]):
                self.assertEqual(bootstrap.desired_condition(current), expected)
                self.assertEqual(bootstrap.desired_condition(current, 'keep'), expected)

    def test_keep_stops_on_an_unknown_condition_with_delegation_traces(self):
        delegated = bootstrap.DELEGATED_CONDITION
        for current in (delegated.replace("assertion.run_attempt == '1'", "assertion.run_attempt == '2'"),
                        LEGACY_OWNER_CONDITION + " || assertion.workflow_ref == 'x/terraform-dev.yml@refs/heads/dev'",
                        LEGACY_OWNER_CONDITION + " || assertion.actor_id == '370935761'",
                        LEGACY_OWNER_CONDITION + " || assertion.actor == 'chee-su'",
                        123, ''.encode()):
            with self.subTest(current=str(current)[-60:]), self.assertRaises(ValueError):
                bootstrap.desired_condition(current)

    def test_keep_never_reads_an_empty_condition_as_an_uncreated_provider(self):
        # Only None (absence confirmed) is uncreated; an empty or blank read of an existing provider stops.
        for current in ('', ' ', '\n\t'):
            with self.subTest(current=repr(current)), self.assertRaises(ValueError):
                bootstrap.desired_condition(current)
            self.assertEqual(bootstrap.desired_condition(current, 'owner-only'), bootstrap.OWNER_CONDITION)

    def test_explicit_modes_add_or_remove_only_the_delegation_clause(self):
        for current in (None, LEGACY_OWNER_CONDITION, bootstrap.OWNER_CONDITION, bootstrap.DELEGATED_CONDITION):
            with self.subTest(current=current and current[-40:]):
                self.assertEqual(bootstrap.desired_condition(current, 'owner-only'), bootstrap.OWNER_CONDITION)
                self.assertEqual(bootstrap.desired_condition(current, 'delegated'), bootstrap.DELEGATED_CONDITION)
        for mode in ('', 'Delegated', 'present', None):
            with self.subTest(mode=mode), self.assertRaises(ValueError):
                bootstrap.desired_condition(bootstrap.OWNER_CONDITION, mode)

    def test_bootstrap_accepts_only_keep_or_owner_only(self):
        self.assertEqual(bootstrap.wif_delegation([]), 'keep')
        self.assertEqual(bootstrap.wif_delegation(['--check']), 'keep')
        self.assertEqual(bootstrap.wif_delegation(['--wif-delegation=owner-only']), 'owner-only')
        self.assertEqual(bootstrap.wif_delegation(['--check', '--wif-delegation=keep']), 'keep')
        for argv in (['--wif-delegation=delegated'], ['--wif-delegation='], ['--wif-delegation', 'owner-only'],
                     ['--wif-delegation=keep', '--wif-delegation=owner-only'], ['--unknown']):
            with self.subTest(argv=argv), self.assertRaises(ValueError):
                bootstrap.wif_delegation(argv)

    def run_bootstrap_until_provider_update(self, current, argv=(), *, reject_before_write=False, provider=None, pool=None):
        """Drive bootstrap() with read fakes and return the condition it would write to the provider.

        provider / pool override the describe responses (e.g. {} or a provider without attributeCondition).
        """
        apply_member = 'serviceAccount:terraform-dev-normal-apply@' + bootstrap.PROJECT + '.iam.gserviceaccount.com'
        plan_member = 'serviceAccount:terraform-dev-normal-plan@' + bootstrap.PROJECT + '.iam.gserviceaccount.com'
        policy = {'bindings': [
            {'role': bootstrap.plan_read_access.ROLE, 'members': [plan_member]},
            {'role': 'projects/' + bootstrap.PROJECT + '/roles/terraformNormalApply', 'members': [apply_member]},
            {'role': 'projects/' + bootstrap.PROJECT + '/roles/monitorAuthConfigWrite', 'members': [apply_member]}]}
        written = []
        verbs = self.provider_verbs = []

        class Written(Exception):
            pass

        def cloud(*args, missing=False):
            if args[:2] == ('projects', 'describe'):
                return {'projectId': bootstrap.PROJECT, 'lifecycleState': 'ACTIVE', 'projectNumber': '123'}
            if args[:3] == ('iam', 'roles', 'describe'):
                if args[3] == bootstrap.plan_read_access.ROLE_ID:
                    return {'stage': 'GA', 'includedPermissions': bootstrap.plan_read_access.definition()['includedPermissions']}
                return {'includedPermissions': ['resourcemanager.projects.get']}
            if args[:2] == ('projects', 'get-iam-policy'):
                return policy
            if reject_before_write and 'describe' not in args:
                self.fail('unexpected write before rejection: ' + repr(args[:4]))
            if args[:3] == ('iam', 'roles', 'update') or args[:3] == ('iam', 'service-accounts', 'describe'):
                return {'email': args[3]}
            if args[:3] == ('iam', 'workload-identity-pools', 'describe'):
                return {'name': 'pool'} if pool is None else pool
            if args[:4] == ('iam', 'workload-identity-pools', 'providers', 'describe'):
                if provider is not None:
                    return provider
                return None if current is None else {'attributeCondition': current}
            if args[:4] in (('iam', 'workload-identity-pools', 'providers', 'update-oidc'),
                            ('iam', 'workload-identity-pools', 'providers', 'create-oidc')):
                written.extend(a.removeprefix('--attribute-condition=') for a in args
                               if a.startswith('--attribute-condition='))
                verbs.append(args[3])
                raise Written
            raise AssertionError('unexpected call before the provider update: ' + repr(args[:4]))

        with patch.object(bootstrap, 'gcloud', side_effect=cloud), \
                patch.object(sys, 'argv', ['bootstrap', *argv]), self.assertRaises(ValueError if reject_before_write else Written):
            bootstrap.bootstrap()
        if reject_before_write:
            return
        self.assertEqual(len(written), 1)
        return written[0]

    def test_unknown_delegation_stops_bootstrap_before_any_write(self):
        self.run_bootstrap_until_provider_update(
            bootstrap.DELEGATED_CONDITION + ' && true', reject_before_write=True)

    def test_bootstrap_never_adds_and_never_silently_drops_the_delegation(self):
        for current, expected in ((None, bootstrap.OWNER_CONDITION),
                                  (LEGACY_OWNER_CONDITION, bootstrap.OWNER_CONDITION),
                                  (bootstrap.OWNER_CONDITION, bootstrap.OWNER_CONDITION),
                                  (bootstrap.DELEGATED_CONDITION, bootstrap.DELEGATED_CONDITION)):
            with self.subTest(current=current and current[-40:]):
                self.assertEqual(self.run_bootstrap_until_provider_update(current), expected)
        # Removing the delegation is an explicit choice.
        self.assertEqual(self.run_bootstrap_until_provider_update(
            bootstrap.DELEGATED_CONDITION, ['--wif-delegation=owner-only']), bootstrap.OWNER_CONDITION)

    def test_an_existing_provider_without_a_readable_condition_is_never_treated_as_uncreated(self):
        # keep stops before any write; it never falls back to the owner-only initial value or create-oidc.
        for provider in ({'name': 'p'}, {'name': 'p', 'attributeCondition': ''}, {'name': 'p', 'attributeCondition': ' '},
                         {'name': 'p', 'attributeCondition': None}):
            with self.subTest(provider=provider):
                self.run_bootstrap_until_provider_update(None, provider=provider, reject_before_write=True)
        # An empty describe response is a failed read in every mode, for the provider and for the pool.
        for argv in ((), ['--wif-delegation=owner-only']):
            with self.subTest(argv=argv):
                self.run_bootstrap_until_provider_update(None, argv, provider={}, reject_before_write=True)
                self.run_bootstrap_until_provider_update(None, argv, pool={}, reject_before_write=True)
        # An explicit owner-only still restores an existing provider in place (update, never create).
        self.assertEqual(self.run_bootstrap_until_provider_update(
            None, ['--wif-delegation=owner-only'], provider={'name': 'p'}), bootstrap.OWNER_CONDITION)
        self.assertEqual(self.provider_verbs, ['update-oidc'])
        # A provider confirmed absent (NOT_FOUND) is created with the owner-only value.
        self.assertEqual(self.run_bootstrap_until_provider_update(None), bootstrap.OWNER_CONDITION)
        self.assertEqual(self.provider_verbs, ['create-oidc'])


if __name__ == "__main__":
    unittest.main()
