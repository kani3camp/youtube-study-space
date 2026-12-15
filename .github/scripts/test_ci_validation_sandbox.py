"""Target tests must run without runner credentials, command files, or host access."""
import json
import os
import re
from pathlib import Path
import subprocess
import tempfile
import unittest

from test_ci_workflows import ROOT, load

REPOSITORY_KINDS = ('base-image', 'node-policy', 'docs', 'contracts')
TERRAFORM_KINDS = ('terraform-static', 'terraform-tests contracts', 'terraform-tests native')
IMAGE = 'yss-ci-validation:local'


class ValidationSandboxTest(unittest.TestCase):
    def jobs(self):
        # Only Terraform validation checks out a selected commit (terraform.yml).
        # Repository checks always validate the CI run's own commit on the runner.
        yield load(ROOT / '.github/workflows/ci-gcp-terraform.yml')['jobs']['validate']

    def repository_job(self):
        jobs = load(ROOT / '.github/workflows/ci-repository.yml')['jobs']
        self.assertEqual(set(jobs), {'validate'})
        return jobs['validate']

    def test_only_isolated_docker_execution_follows_target_checkout(self):
        for job in self.jobs():
            steps = job['steps']
            self.assertEqual(len(steps), 4)
            self.assertEqual(steps[0]['with'], {'ref': '${{ github.sha }}', 'persist-credentials': False})
            self.assertEqual(steps[1]['uses'], './.github/actions/prepare-ci-validation')
            self.assertEqual(steps[2]['with'], {'ref': '${{ inputs.source_sha }}', 'path': '.ci-source',
                                              'persist-credentials': False})
            self.assertEqual(steps[3]['env'], {'VALIDATION_SHA': '${{ inputs.source_sha }}'})
            self.assertNotIn('uses', steps[3])
            self.assertNotIn('if', steps[3])
            self.assertNotIn('continue-on-error', steps[3])

    def test_repository_builds_image_once_before_target_checkout(self):
        job = self.repository_job()
        self.assertEqual(job['timeout-minutes'], 10)
        action = load(ROOT / '.github/actions/prepare-ci-validation/action.yml')
        self.assertEqual(len(action['runs']['steps']), 1)
        self.assertEqual(action['runs']['steps'][0]['run'].count('docker build '), 1)
        self.assertEqual(sum(step.get('uses') == './.github/actions/prepare-ci-validation'
                             for step in job['steps']), 1)

    def run_docker_step(self, job, fail_kinds, delays=None):
        """Execute the actual workflow shell; Docker is a recording failure/log adversary."""
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            fake = root / 'docker'
            # Each call appends one record with a single O_APPEND write, so
            # concurrently running shards never interleave their records.
            fake.write_text('#!/usr/bin/env python3\nimport json,os,sys,time\n'
                'start = time.time()\n'
                'kind = " ".join(sys.argv[sys.argv.index("yss-ci-validation:local") + 1:])\n'
                'time.sleep(json.loads(os.environ["DELAYS"]).get(kind, 0))\n'
                'print("::error::untrusted-" + kind, flush=True)\n'
                'print("::stop-commands::attacker", flush=True)\n'
                'print("::attacker::", flush=True)\n'
                'print("::warning::stderr-" + kind, file=sys.stderr, flush=True)\n'
                'print("| injected row | PASS |", flush=True)\n'
                'record = json.dumps({"args": sys.argv[1:], "start": start, "end": time.time()}) + "\\n"\n'
                'fd = os.open(os.environ["ARGS_OUT"], os.O_WRONLY | os.O_APPEND | os.O_CREAT)\n'
                'os.write(fd, record.encode())\n'
                'os.close(fd)\n'
                'sys.exit(17 if kind in json.loads(os.environ["FAIL_KINDS"]) else 0)\n')
            fake.chmod(0o755)
            output = root / 'args'
            summary = root / 'summary'
            summary.write_text('host summary sentinel\n')
            result = subprocess.run(['bash', '--noprofile', '--norc', '-eo', 'pipefail', '-c', job['steps'][-1]['run']],
                env=os.environ | {'PATH': directory + os.pathsep + os.environ.get('PATH', os.defpath),
                    'GITHUB_WORKSPACE': directory, 'VALIDATION_SHA': 'a' * 40,
                    'ACTIONS_RUNTIME_TOKEN': 'RUNNER_TOKEN_CANARY', 'GITHUB_TOKEN': 'TOKEN_CANARY',
                    'GITHUB_ENV': 'HOST_COMMAND_FILE_CANARY', 'ARGS_OUT': str(output),
                    'GITHUB_STEP_SUMMARY': str(summary),
                    'FAIL_KINDS': json.dumps(fail_kinds), 'DELAYS': json.dumps(delays or {})},
                stdout=subprocess.PIPE, stderr=subprocess.STDOUT, text=True, timeout=30)
            records = [json.loads(line) for line in output.read_text().splitlines()]
            calls = [(record['args'], ' '.join(record['args'][record['args'].index(IMAGE) + 1:])) for record in records]
            self.timings = {kind: (record['start'], record['end']) for record, (_, kind) in zip(records, calls)}
            for args, kind in calls:
                self.assertEqual([args[i + 1] for i, arg in enumerate(args) if arg == '--env'],
                                 ['CI_SOURCE_SHA=' + 'a' * 40])
                self.assertEqual([args[i + 1] for i, arg in enumerate(args) if arg == '--mount'],
                                 ['type=bind,src=' + directory + '/.ci-source,dst=/source,readonly'])
                self.assertEqual([args[i + 1] for i, arg in enumerate(args) if arg == '--tmpfs'],
                                 ['/tmp:rw,exec,mode=1777', '/work:rw,exec,uid=10001,gid=10001,mode=0700'])
                for required in ('--read-only', '--cap-drop=ALL', '--security-opt=no-new-privileges', '--rm', '--init'):
                    self.assertIn(required, args)
                for forbidden in ('--privileged', '--env-file', '--pid=host', '--network=host', '-v'):
                    self.assertNotIn(forbidden, args)
                self.assertNotIn('docker.sock', ' '.join(args))
                self.assertNotIn('CANARY', ' '.join(args))
                if not kind.startswith('terraform-'):
                    self.assertIn('--network=none', args)
            # Model Actions' stop/resume protocol. Every stdout AND stderr line
            # from every container must stay inside the unpredictable envelope.
            lines = result.stdout.splitlines()
            self.assertTrue(lines[0].startswith('::stop-commands::'))
            marker = lines[0].removeprefix('::stop-commands::')
            self.assertRegex(marker, r'^[0-9a-f]{64}$')
            self.assertEqual(lines[-1], '::' + marker + '::')
            self.assertEqual(lines.count(lines[-1]), 1)
            for args, kind in calls:
                self.assertIn('::error::untrusted-' + kind, lines[1:-1])
                self.assertIn('::warning::stderr-' + kind, lines[1:-1])
                self.assertNotIn(marker, ' '.join(args))
            expected_summary = 'host summary sentinel\n'
            if job['name'] == 'Repository Validation':
                expected_summary += '### Repository validation\n\n| Validation | Result |\n| --- | --- |\n'
                for kind in REPOSITORY_KINDS:
                    status = 'FAIL (exit 17)' if kind in fail_kinds else 'PASS'
                    expected_summary += f'| {kind} | {status} |\n'
            self.assertEqual(summary.read_text(), expected_summary)
            self.assertNotIn('injected row', summary.read_text())
            return result, calls

    def test_target_cannot_receive_runner_tokens_or_writable_host_mounts_and_failures_propagate(self):
        for job in self.jobs():
            kinds = TERRAFORM_KINDS if job['name'] == 'GCP Terraform Validate' else REPOSITORY_KINDS
            for failures in ((), kinds):
                with self.subTest(job=job['name'], failures=failures):
                    result, calls = self.run_docker_step(job, failures)
                    self.assertEqual([kind for _, kind in calls][0], kinds[0])
                    self.assertCountEqual([kind for _, kind in calls], kinds)
                    self.assertEqual(result.returncode, 1 if failures else 0)

    def test_each_repository_failure_runs_all_four_cases_and_fails_ci_gate(self):
        import test_ci_results
        for kind in REPOSITORY_KINDS:
            with self.subTest(failed=kind):
                result, calls = self.run_docker_step(self.repository_job(), (kind,))
                self.assertEqual([case for _, case in calls], list(REPOSITORY_KINDS))
                self.assertEqual(result.returncode, 1)
                for case in REPOSITORY_KINDS:
                    self.assertIn(case + (': FAIL (exit 17)' if case == kind else ': PASS'), result.stdout)
                needs = test_ci_results.GateResultsTest().fixture()
                needs['repository']['result'] = 'failure' if result.returncode else 'success'
                gate = subprocess.run(['python3', str(test_ci_results.SCRIPT)],
                    env=os.environ | {'CI_NEEDS': json.dumps(needs)}, capture_output=True, text=True, timeout=30)
                self.assertNotEqual(gate.returncode, 0, gate.stdout)

    def test_each_terraform_failure_still_runs_every_validation_and_fails_ci_gate(self):
        import test_ci_results
        job = next(self.jobs())
        for kind in TERRAFORM_KINDS:
            with self.subTest(failed=kind):
                result, calls = self.run_docker_step(job, (kind,))
                self.assertCountEqual([case for _, case in calls], TERRAFORM_KINDS)
                self.assertEqual(result.returncode, 1)
                for case in TERRAFORM_KINDS:
                    self.assertEqual(result.stdout.count(case + (': FAIL (exit 17)' if case == kind else ': PASS')), 1)
                needs = test_ci_results.GateResultsTest().fixture(gcp_terraform='true')
                needs['gcp-terraform-validate']['result'] = 'failure' if result.returncode else 'success'
                gate = subprocess.run(['python3', str(test_ci_results.SCRIPT)],
                    env=os.environ | {'CI_NEEDS': json.dumps(needs)}, capture_output=True, text=True, timeout=30)
                self.assertNotEqual(gate.returncode, 0, gate.stdout)

    def test_shards_start_after_static_checks_finish_and_overlap(self):
        # contracts outlives native, so native's failure is collected out of completion order.
        # native also sleeps so it is still running when contracts starts; an instant native shard
        # can finish before contracts is spawned and break the overlap assertion.
        result, calls = self.run_docker_step(next(self.jobs()), ('terraform-tests native',),
                                             delays={'terraform-static': 0.5, 'terraform-tests native': 0.5,
                                                     'terraform-tests contracts': 1.5})
        self.assertEqual(result.returncode, 1)
        self.assertIn('terraform-tests native: FAIL (exit 17)', result.stdout)
        self.assertIn('terraform-tests contracts: PASS', result.stdout)
        static_end = self.timings['terraform-static'][1]
        (contracts_start, contracts_end), (native_start, native_end) = (
            self.timings['terraform-tests contracts'], self.timings['terraform-tests native'])
        self.assertLessEqual(static_end, min(contracts_start, native_start))
        self.assertLess(native_end, contracts_end)
        self.assertLess(contracts_start, native_end)
        # Each shard's output is printed as one contiguous block inside the envelope.
        lines = result.stdout.splitlines()
        for shard in ('contracts', 'native'):
            header = lines.index('=== terraform-tests ' + shard + ' output ===')
            self.assertEqual(lines[header + 1], '::error::untrusted-terraform-tests ' + shard)

    def test_entrypoint_rejects_missing_or_unknown_test_shards_before_running_anything(self):
        entrypoint = (ROOT / '.github/ci-validation/validate.sh').read_text()
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            source = root / 'source'
            source.mkdir()
            subprocess.run(['git', 'init', '-q', str(source)], check=True)
            subprocess.run(['git', '-C', str(source), '-c', 'user.name=CI test',
                            '-c', 'user.email=ci-test@example.invalid', 'commit', '--allow-empty', '-qm', 'fixture'], check=True)
            sha = subprocess.run(['git', '-C', str(source), 'rev-parse', 'HEAD'], check=True,
                                 capture_output=True, text=True).stdout.strip()
            fake = root / 'bin/terraform'
            fake.parent.mkdir()
            fake.write_text('#!/bin/sh\necho TERRAFORM_STARTED\nexit 99\n')
            fake.chmod(0o755)
            for shard in ((), ('unknown',)):
                with self.subTest(shard=shard):
                    work = root / ('work-' + '-'.join(shard))
                    script = entrypoint.replace('/source/', str(source) + '/').replace('/work/', str(work) + '/')
                    result = subprocess.run(['bash', '-s', '--', 'terraform-tests', *shard], input=script,
                        env=os.environ | {'HOME': str(root / 'home'), 'RUNNER_TEMP': str(root / 'tmp'), 'CI_SOURCE_SHA': sha,
                                          'PATH': str(fake.parent) + os.pathsep + os.environ.get('PATH', os.defpath)},
                        capture_output=True, text=True, timeout=30)
                    self.assertEqual(result.returncode, 2)
                    self.assertIn('Unknown terraform-tests shard', result.stderr)
                    self.assertNotIn('TERRAFORM_STARTED', result.stdout + result.stderr)

    def test_static_checks_finish_before_concurrent_test_shards_and_every_shard_runs(self):
        run = load(ROOT / '.github/workflows/ci-gcp-terraform.yml')['jobs']['validate']['steps'][-1]['run']
        self.assertEqual(run.count('docker run '), 1)
        # terraform-static runs in the foreground; only the test shards are started in the background.
        self.assertLess(run.index('if run_validation terraform-static; then'), run.index('shards=('))
        self.assertEqual(run.count(' &\n'), 1)
        self.assertIn('run_validation terraform-tests "$shard" > "${logs}/${shard}.log" 2>&1 &', run)
        workflow_shards = re.search(r'shards=\(([^)]*)\)', run).group(1).split()
        tests = self.entrypoint_kind('terraform-tests')
        entrypoint_shards = re.findall(r'(?m)^      ([a-z-]+)\)$', tests)
        self.assertEqual(workflow_shards, entrypoint_shards)
        self.assertEqual(sorted(workflow_shards), ['contracts', 'native'])
        self.assertIn('*) echo "Unknown terraform-tests shard" >&2; exit 2 ;;', tests)

    def test_container_uses_nonroot_user_and_rejects_a_different_commit_before_tests(self):
        dockerfile = (ROOT / '.github/ci-validation/Dockerfile').read_text()
        self.assertIn('USER 10001:10001', dockerfile)
        entrypoint = (ROOT / '.github/ci-validation/validate.sh').read_text()
        self.assertLess(entrypoint.index('Source SHA mismatch'), entrypoint.index('case "$1"'))
        self.assertIn('cp -R /source/. /work/repository/', entrypoint)
        self.assertIn('terraform -chdir=/source fmt -check -recursive infra/gcp', entrypoint)
        self.assertIn('terraform -chdir="/source/infra/gcp/environments/$env" validate', entrypoint)
        # Exercise the real SHA check with temporary paths instead of container
        # mount points. No target validation may start for a mismatched SHA.
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            source, work = root / 'source', root / 'work'
            source.mkdir()
            subprocess.run(['git', 'init', '-q', str(source)], check=True)
            subprocess.run(['git', '-C', str(source), '-c', 'user.name=CI test',
                            '-c', 'user.email=ci-test@example.invalid', 'commit', '--allow-empty', '-qm', 'fixture'], check=True)
            for kind in (*TERRAFORM_KINDS, *REPOSITORY_KINDS):
                script = entrypoint.replace('/source/', str(source) + '/').replace('/work/', str(work / kind.replace(' ', '-')) + '/')
                result = subprocess.run(['bash', '-s', '--', *kind.split()], input=script,
                    env=os.environ | {'HOME': str(root / 'home'), 'RUNNER_TEMP': str(root / 'tmp'),
                                      'CI_SOURCE_SHA': '0' * 40}, capture_output=True, text=True, timeout=30)
                self.assertEqual(result.returncode, 1)
                self.assertIn('Source SHA mismatch', result.stderr)


    def entrypoint_kind(self, kind):
        entrypoint = (ROOT / '.github/ci-validation/validate.sh').read_text()
        return entrypoint.split('\n  ' + kind + ')\n', 1)[1].split('\n    ;;', 1)[0]

    def test_fixed_terraform_checks_run_first_in_their_own_container_and_execute_no_target_code(self):
        # Regression: target tests used to run before fmt/validate in the same
        # writable copy, so a test could delete an invalid .tf and pass validation.
        static = self.entrypoint_kind('terraform-static')
        tests = self.entrypoint_kind('terraform-tests')
        for command in ('terraform -chdir=/source fmt -check -recursive infra/gcp',
                        'terraform -chdir="/source/infra/gcp/environments/$env" validate',
                        'providers lock', 'git diff --exit-code', 'cmp /source/infra/gcp/environments/dev/.terraform.lock.hcl'):
            self.assertIn(command, static)
            self.assertNotIn(command, tests)
        # Providers only from the HashiCorp registry namespace; no implied local mirror.
        self.assertIn('include = ["registry.terraform.io/hashicorp/*"]', static)
        self.assertIn('export TF_CLI_CONFIG_FILE=/work/terraformrc', static)
        self.assertNotIn('filesystem_mirror', static)
        # The only provider-starting step reads the read-only source and runs last.
        self.assertLess(static.index('providers lock'), static.index(' init -backend=false'))
        self.assertLess(static.index('cmp /source/'), static.index(' init -backend=false'))
        self.assertEqual(sum(line.rstrip().endswith(' validate') for line in static.splitlines()), 2)  # Core and MyPage roots
        self.assertEqual(static.rstrip().splitlines()[-1].strip(), 'done')
        # MyPage fixed checks also run on the read-only source after the lock checks.
        self.assertIn('terraform -chdir=/source fmt -check -recursive "infra/$layer"', static)
        for line in static.splitlines():
            if ' init ' in line or line.rstrip().endswith(' validate'):
                self.assertRegex(line, r'-chdir="/source/infra/(gcp|\$layer)/environments/\$env"')
                self.assertIn('TF_DATA_DIR="/work/', line)
        # The tests container prepares its own provider mirror for the native suites.
        self.assertIn('terraform -chdir="infra/gcp/environments/$env" init -backend=false -input=false -lockfile=readonly', tests)
        self.assertIn('python3 /opt/ci-tools/plan_policy.py --manifest /source/infra/gcp/policies/plan-metadata-read.json', static)
        self.assertIn('COPY ci-validation/plan_policy.py /opt/ci-tools/plan_policy.py',
                      (ROOT / '.github/ci-validation/Dockerfile').read_text())
        for target_code in ('node', 'bash ', '.github/scripts', 'infra/gcp/tests', 'infra/gcp/scripts'):
            self.assertNotIn(target_code, static)

    def test_fixed_policy_checker_ignores_target_python_and_rejects_payload_access(self):
        import shutil
        with tempfile.TemporaryDirectory() as temporary:
            root = Path(temporary)
            trusted = root / 'trusted/plan_policy.py'
            trusted.parent.mkdir()
            shutil.copyfile(ROOT / '.github/ci-validation/plan_policy.py', trusted)
            source = root / 'source'
            source.mkdir()
            (source / 'plan_policy.py').write_text('raise RuntimeError("TARGET_CODE_EXECUTED")')
            manifest = json.loads((ROOT / 'infra/gcp/policies/plan-metadata-read.json').read_text())
            secrets = next(f for f in manifest['families'] if f['id'] == 'secrets')
            secrets['permissions'] = sorted(secrets['permissions'] + ['secretmanager.versions.access'])
            data = source / 'manifest.json'
            data.write_text(json.dumps(manifest))
            result = subprocess.run(['python3', str(trusted), '--manifest', str(data)], cwd=source,
                                    capture_output=True, text=True, check=False)
            self.assertNotEqual(result.returncode, 0)
            self.assertIn('PLAN_POLICY: STOP', result.stderr)
            self.assertNotIn('TARGET_CODE_EXECUTED', result.stdout + result.stderr)

    def test_fresh_container_static_checks_reject_invalid_hcl_regardless_of_a_previous_test_run(self):
        entrypoint = (ROOT / '.github/ci-validation/validate.sh').read_text()
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            source = root / 'source'
            (source / 'infra/gcp').mkdir(parents=True)
            (source / 'infra/gcp/policies').mkdir()
            (source / 'infra/gcp/policies/plan-metadata-read.json').write_text(
                (ROOT / 'infra/gcp/policies/plan-metadata-read.json').read_text())
            (source / 'infra/gcp/invalid.tf').write_text('resource "terraform_data" "x" {\n  input =\n}\n')
            subprocess.run(['git', 'init', '-q', str(source)], check=True)
            subprocess.run(['git', '-C', str(source), 'add', '.'], check=True)
            subprocess.run(['git', '-C', str(source), '-c', 'user.name=CI test', '-c', 'user.email=ci-test@example.invalid',
                            'commit', '-qm', 'invalid HCL'], check=True)
            sha = subprocess.run(['git', '-C', str(source), 'rev-parse', 'HEAD'], check=True,
                                 capture_output=True, text=True).stdout.strip()
            # A previous container's writable copy (where a test removed the file)
            # is never reused: each kind copies the read-only source again.
            previous = root / 'work-tests/repository'
            previous.mkdir(parents=True)
            script = entrypoint.replace('/source', str(source)).replace('/work/', str(root / 'work-static') + '/')
            script = script.replace('/opt/ci-tools/plan_policy.py', str(ROOT / '.github/ci-validation/plan_policy.py'))
            result = subprocess.run(['bash', '-s', '--', 'terraform-static'], input=script,
                env=os.environ | {'HOME': str(root / 'home'), 'RUNNER_TEMP': str(root / 'tmp'), 'CI_SOURCE_SHA': sha,
                                  'CHECKPOINT_DISABLE': '1'},
                capture_output=True, text=True, timeout=60)
            self.assertNotEqual(result.returncode, 0)
            self.assertNotIn('Source SHA mismatch', result.stderr)
            self.assertIn('Invalid expression', result.stdout + result.stderr)
            self.assertTrue((root / 'work-static/repository/infra/gcp/invalid.tf').exists())


if __name__ == '__main__':
    unittest.main()
