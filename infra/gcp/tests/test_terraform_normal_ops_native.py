#!/usr/bin/env python3
"""Real Core/Google-provider CRUD plans against an isolated loopback dummy API.

No cloud credentials/backend; all non-init egress is denied by a local proxy.
The dummy API contains only this fixture's invented Pub/Sub topic.
"""
import itertools
import json
import os
from copy import deepcopy
from http.server import BaseHTTPRequestHandler, HTTPServer
from pathlib import Path
import shutil
import subprocess
import sys
import tempfile
from threading import Thread
import unittest
from unittest.mock import patch
from urllib.parse import unquote

sys.path.insert(0, str(Path(__file__).resolve().parents[1] / 'scripts'))
import backup_retention
import terraform_normal_ops as ops
import test_terraform_source as source_fixture


class NativeCRUD(unittest.TestCase):
    def test_selected_source_is_used_by_native_terraform(self):
        with tempfile.TemporaryDirectory(prefix='selected-source-native-') as temporary:
            fixture = source_fixture.SourceBoundary()
            control, source, env = fixture.fixture(temporary)
            main = source / 'infra/gcp/environments/dev/main.tf'
            main.write_text('resource "terraform_data" "selected" { input = "source-only" }\n')
            fixture.git(source, 'add', '.')
            fixture.git(source, '-c', 'user.name=fixture', '-c', 'user.email=fixture@example.invalid',
                        '-c', 'core.hooksPath=/dev/null', '-c', 'commit.gpgsign=false', 'commit', '-qm', 'native source')
            env['NORMAL_EXPECTED_SHA'] = fixture.git(source, 'rev-parse', 'HEAD')
            env['NORMAL_SOURCE_SHA'] = env['NORMAL_EXPECTED_SHA']
            private = Path(temporary) / 'private'
            with patch.object(ops, 'REPO', control):
                tfroot = ops.source(env, private)
            cli = Path(temporary) / 'terraform.rc'
            cli.write_text('disable_checkpoint = true\n')
            clean = {'PATH': os.environ.get('PATH', os.defpath), 'TF_CLI_CONFIG_FILE': str(cli),
                     'CHECKPOINT_DISABLE': '1', 'TF_INPUT': 'false', 'TF_IN_AUTOMATION': 'true'}
            for args in (['init', '-backend=false', '-input=false'],
                         ['plan', '-input=false', '-out=native.tfplan']):
                result = subprocess.run(['terraform', *args], cwd=tfroot, env=clean, capture_output=True, timeout=60)
                self.assertEqual(result.returncode, 0, 'native source検証が失敗しました')
            result = subprocess.run(['terraform', 'show', '-json', 'native.tfplan'], cwd=tfroot,
                                    env=clean, capture_output=True, check=True, timeout=30)
            resource = json.loads(result.stdout)['planned_values']['root_module']['resources'][0]
            self.assertEqual(resource['type'], 'terraform_data')
            self.assertEqual(resource['values']['input'], 'source-only')

    def test_native_create_update_replace_delete_and_post_noop(self):
        topics = {}
        requests = []

        class API(BaseHTTPRequestHandler):
            def log_message(self, *_):
                pass

            def reply(self, value, status=200):
                raw = json.dumps(value).encode()
                self.send_response(status)
                self.send_header('Content-Type', 'application/json')
                self.send_header('Content-Length', str(len(raw)))
                self.end_headers(); self.wfile.write(raw)

            def do_GET(self):
                key = self.path.split('?', 1)[0].removeprefix('/v1/').lstrip('/')
                requests.append(('GET', key))
                self.reply(topics[key] if key in topics else {'error': {'code': 404}}, 200 if key in topics else 404)

            def do_PUT(self):
                key = self.path.split('?', 1)[0].removeprefix('/v1/').lstrip('/')
                value = json.loads(self.rfile.read(int(self.headers['Content-Length'])))
                topics[key] = value | {'name': key}
                requests.append(('PUT', key)); self.reply(topics[key])

            def do_PATCH(self):
                value = json.loads(self.rfile.read(int(self.headers['Content-Length'])))['topic']
                key = self.path.split('?', 1)[0].removeprefix('/v1/').lstrip('/')
                topics[key].update(value)
                requests.append(('PATCH', key)); self.reply(topics[key])

            def do_DELETE(self):
                key = self.path.split('?', 1)[0].removeprefix('/v1/').lstrip('/')
                topics.pop(key)
                requests.append(('DELETE', key)); self.reply({})

            def do_CONNECT(self):
                self.reply({'error': 'external egress denied'}, 403)

            do_POST = do_CONNECT

        server = HTTPServer(('127.0.0.1', 0), API)
        self.addCleanup(server.server_close)
        self.addCleanup(server.shutdown)
        Thread(target=server.serve_forever, daemon=True).start()
        endpoint = f'http://127.0.0.1:{server.server_port}/'
        with tempfile.TemporaryDirectory(prefix='normal-native-') as directory:
            root = Path(directory)
            terraform = shutil.which('terraform')
            self.assertIsNotNone(terraform)
            shutil.copyfile(ops.REPO / 'infra/gcp/environments/dev/.terraform.lock.hcl', root / '.terraform.lock.hcl')
            cli = root / 'terraform.rc'
            cli.write_text('disable_checkpoint = true\n')
            clean = {'PATH': os.environ.get('PATH', os.defpath), 'HOME': directory,
                'TMPDIR': directory, 'TF_CLI_CONFIG_FILE': str(cli), 'TF_INPUT': 'false',
                'TF_IN_AUTOMATION': 'true', 'CHECKPOINT_DISABLE': '1',
                'NO_PROXY': '127.0.0.1,localhost', 'no_proxy': '127.0.0.1,localhost'}
            (root / 'main.tf').write_text('''terraform {
  required_version = "= ''' + ops.common.VERSION + '''"
  required_providers { google = { source = "hashicorp/google" } }
}
provider "google" {
  project = "''' + ops.PROJECT + '''"
  access_token = "DUMMY_UNUSABLE_TOKEN"
  pubsub_custom_endpoint = "''' + endpoint + '''"
}
variable "name" { default = "fixture-a" }
variable "label" { default = "one" }
variable "enabled" { default = true }
resource "google_pubsub_topic" "probe" {
  count = var.enabled ? 1 : 0
  name = var.name
  project = "''' + ops.PROJECT + '''"
  labels = { verification = var.label }
}
''')
            def command(*args, codes=(0,)):
                environment = dict(clean)
                if args[0] != 'init':
                    environment.update({k: endpoint for k in ('HTTP_PROXY', 'HTTPS_PROXY', 'ALL_PROXY',
                        'http_proxy', 'https_proxy', 'all_proxy')})
                result = subprocess.run([terraform, '-chdir=' + directory, *args],
                    env=environment, capture_output=True, timeout=120)
                self.assertIn(result.returncode, codes, 'native fixture failed: ' + args[0] + '\n' + result.stderr.decode())
                return result.stdout
            command('init', '-backend=false', '-input=false', '-lockfile=readonly')
            schema = json.loads(command('providers', 'schema', '-json'))
            address = 'google_pubsub_topic.probe[0]'
            for phase, variables, actions in [
                ('create', [], ['create']),
                ('update', ['-var=label=two'], ['update']),
                ('replace', ['-var=label=two', '-var=name=fixture-b'], ['delete', 'create']),
                ('delete', ['-var=enabled=false'], ['delete'])]:
                with self.subTest(phase=phase):
                    command('plan', '-input=false', '-detailed-exitcode', *variables, '-out=saved.tfplan', codes=(2,))
                    p = json.loads(command('show', '-json', 'saved.tfplan'))
                    self.assertEqual(p['resource_changes'][0]['change']['actions'], actions)
                    approvals = {address: actions} if 'delete' in actions else {}
                    ops.validate(p, approvals)
                    self.assertEqual(ops.summarize_changes(p, schema), [
                        {'resource_type': 'google_pubsub_topic', 'actions': actions, 'count': 1}])
                    command('apply', '-input=false', 'saved.tfplan')
                    command('plan', '-input=false', '-detailed-exitcode', *variables, '-out=post.tfplan')
                    post = json.loads(command('show', '-json', 'post.tfplan'))
                    ops.validate(post, {}, post=True)
                    self.assertEqual(ops.summarize_changes(post, schema), [])
            self.assertEqual(topics, {})
            self.assertEqual([m for m, _ in requests if m != 'GET'], ['PUT', 'PATCH', 'DELETE', 'PUT', 'DELETE'])
            self.assertEqual(json.loads((root / 'terraform.tfstate').read_text())['resources'], [])

    def test_backup_retention_changes_update_in_place_and_reach_noop(self):
        """Pinned provider against loopback Storage/Firestore APIs, starting from observed settings."""
        bucket_name = 'fixture-retained-backup'
        schedule_name = f'projects/{ops.PROJECT}/databases/(default)/backupSchedules/00000000-0000-4000-8000-000000000001'
        bucket, schedule, writes = {}, {}, []
        clock = itertools.count(1)

        def observe():
            """The live API stamps these computed values on every write."""
            bucket.update(timeCreated='2026-01-01T00:00:00Z', updated=f'2026-01-02T00:00:{next(clock):02}Z')
            bucket['softDeletePolicy']['effectiveTime'] = '2026-01-01T00:00:00Z'
            bucket['retentionPolicy']['effectiveTime'] = bucket['updated']

        class API(BaseHTTPRequestHandler):
            def log_message(self, *_):
                pass

            def reply(self, value, status=200):
                raw = json.dumps(value).encode()
                self.send_response(status)
                self.send_header('Content-Type', 'application/json')
                self.send_header('Content-Length', str(len(raw)))
                self.end_headers(); self.wfile.write(raw)

            def value(self):
                return json.loads(self.rfile.read(int(self.headers['Content-Length'])))

            def do_GET(self):
                path = unquote(self.path.split('?', 1)[0])
                found = bucket if path.endswith('/b/' + bucket_name) else schedule if path.endswith(schedule_name) else None
                self.reply(found or {'error': {'code': 404}}, 200 if found else 404)

            def do_POST(self):
                value = self.value()
                if '/backupSchedules' in unquote(self.path):
                    schedule.update(value, name=schedule_name)
                    writes.append('schedule'); self.reply(schedule)
                else:
                    bucket.update(value, id=bucket_name, projectNumber='1')
                    writes.append('bucket'); observe(); self.reply(bucket)

            def do_PATCH(self):
                kind = 'schedule' if '/backupSchedules/' in unquote(self.path) else 'bucket'
                target = schedule if kind == 'schedule' else bucket
                for key, item in self.value().items():
                    if item is None:
                        target.pop(key, None)
                    else:
                        target[key] = item
                writes.append(kind)
                if kind == 'bucket':
                    observe()
                self.reply(target)

            def do_CONNECT(self):
                self.reply({'error': 'external egress denied'}, 403)

            do_DELETE = do_PUT = do_CONNECT

        server = HTTPServer(('127.0.0.1', 0), API)
        self.addCleanup(server.server_close)
        self.addCleanup(server.shutdown)
        Thread(target=server.serve_forever, daemon=True).start()
        endpoint = f'http://127.0.0.1:{server.server_port}/'
        with tempfile.TemporaryDirectory(prefix='backup-retention-native-') as directory:
            root = Path(directory)
            shutil.copyfile(ops.REPO / 'infra/gcp/environments/prod/.terraform.lock.hcl', root / '.terraform.lock.hcl')
            shutil.copytree(ops.REPO / 'infra/gcp/modules/retained-backup-bucket', root / 'bucket',
                            ignore=shutil.ignore_patterns('.terraform', '.terraform.lock.hcl', 'tests'))
            cli = root / 'terraform.rc'
            cli.write_text('disable_checkpoint = true\n')
            clean = {'PATH': os.environ.get('PATH', os.defpath), 'HOME': directory,
                'TMPDIR': directory, 'TF_CLI_CONFIG_FILE': str(cli), 'TF_INPUT': 'false',
                'TF_IN_AUTOMATION': 'true', 'CHECKPOINT_DISABLE': '1',
                'NO_PROXY': '127.0.0.1,localhost', 'no_proxy': '127.0.0.1,localhost'}
            # The production root's own stage logic, without its private inputs, imports or backend.
            source = (ops.REPO / 'infra/gcp/environments/prod/existing-resources.tf').read_text()
            stage = source.split('variable "backup_bucket_expiration" {', 1)[1].split('\nimport {', 1)[0]
            module = source.split('\nmodule "backup_bucket" {', 1)[1].split('\nimport {', 1)[0]
            provider = '''terraform {
  required_version = "= ''' + ops.common.VERSION + '''"
  required_providers { google = { source = "hashicorp/google" } }
}
provider "google" {
  project = "''' + ops.PROJECT + '''"
  access_token = "DUMMY_UNUSABLE_TOKEN"
  storage_custom_endpoint = "''' + endpoint + '''storage/v1/"
  firestore_custom_endpoint = "''' + endpoint + '''v1/"
}
'''
            # State written by a root and module that do not know these settings.
            (root / 'observed').mkdir()
            (root / 'observed/main.tf').write_text('''resource "google_storage_bucket" "retained" {
  project                     = "''' + ops.PROJECT + '''"
  name                        = "''' + bucket_name + '''"
  location                    = "ASIA-NORTHEAST2"
  storage_class               = "COLDLINE"
  force_destroy               = false
  uniform_bucket_level_access = true
  public_access_prevention    = "enforced"
  default_event_based_hold    = false
  requester_pays              = false
  soft_delete_policy { retention_duration_seconds = 604800 }
  retention_policy {
    retention_period = 8035200
    is_locked        = false
  }
  lifecycle { prevent_destroy = true }
}
''')
            observed = provider + '''resource "google_firestore_backup_schedule" "daily" {
  count     = 1
  project   = "''' + ops.PROJECT + '''"
  database  = "(default)"
  retention = "1728000s"
  daily_recurrence {}
  lifecycle { prevent_destroy = true }
}
module "backup_bucket" {
  count  = 1
  source = "./observed"
}
'''
            current = (provider + '''variable "project_id" { default = "''' + ops.PROJECT + '''" }
variable "region" { default = "asia-northeast2" }
variable "existing_resources" { default = ["backup_schedule", "backup_bucket"] }
locals {
  existing_metadata = {
    backup_schedule = { retention = "1728000s" }
    backup_bucket = {
      name = "''' + bucket_name + '''", location = "ASIA-NORTHEAST2", storage_class = "COLDLINE",
      retention_policy = { seconds = 8035200, locked = false }, soft_delete_seconds = 604800
    }
  }
}
variable "backup_bucket_expiration" {''' + stage + '\nmodule "backup_bucket" {'
                + module.replace('../../modules/retained-backup-bucket', './bucket'))

            def command(*args, codes=(0,)):
                environment = dict(clean)
                if args[0] != 'init':
                    environment.update({k: endpoint for k in ('HTTP_PROXY', 'HTTPS_PROXY', 'ALL_PROXY',
                        'http_proxy', 'https_proxy', 'all_proxy')})
                result = subprocess.run(['terraform', '-chdir=' + directory, *args],
                    env=environment, capture_output=True, timeout=120)
                self.assertIn(result.returncode, codes, 'native fixture failed: ' + args[0] + '\n' + result.stderr.decode())
                return result.stdout

            def delete_rule(**extra):
                return [{'action': {'type': 'Delete'}, 'condition': {'age': 14} | extra}]

            (root / 'main.tf').write_text(observed)
            command('init', '-backend=false', '-input=false', '-lockfile=readonly')
            command('apply', '-auto-approve', '-input=false')
            command('apply', '-refresh-only', '-auto-approve', '-input=false')
            (root / 'main.tf').write_text(current)
            command('init', '-backend=false', '-input=false', '-lockfile=readonly')
            writes.clear()
            # Neither setting is given: the new source must not change anything.
            command('plan', '-input=false', '-detailed-exitcode', '-out=unset.tfplan')
            ops.validate(json.loads(command('show', '-json', 'unset.tfplan')), {}, post=True)
            command('apply', '-input=false', 'unset.tfplan')
            self.assertEqual(writes, [])

            def saved(*variables):
                command('plan', '-input=false', '-detailed-exitcode', *variables, '-out=saved.tfplan', codes=(2,))
                return json.loads(command('show', '-json', 'saved.tfplan'))

            schema = json.loads(command('providers', 'schema', '-json'))

            def validate(plan, approval, **options):
                """Normal operations check every Plan against the State it was made from."""
                ops.validate(plan, approval, state=json.loads(command('state', 'pull')), provider_schema=schema, **options)

            def drifted(plan):
                """Attributes that the refresh found different from State."""
                return {key for item in plan.get('resource_drift', []) for key in item['change']['before']
                        if item['change']['before'][key] != item['change']['after'][key]}

            def refused_after_outside_change(variable):
                """A change made outside Terraform still stops the Plan when the update time moved too."""
                kept = deepcopy(bucket)
                for field, change in (
                    ('effective_labels', {'labels': {'owner': 'outside'}}),
                    ('public_access_prevention', {'iamConfiguration': kept['iamConfiguration'] | {'publicAccessPrevention': 'inherited'}}),
                    ('uniform_bucket_level_access', {'iamConfiguration': kept['iamConfiguration'] | {
                        'uniformBucketLevelAccess': {'enabled': False}}}),
                    ('retention_policy', {'retentionPolicy': kept['retentionPolicy'] | {'retentionPeriod': '86400'}}),
                    ('lifecycle_rule', {'lifecycle': {'rule': [{'action': {'type': 'Delete'}, 'condition': {'age': 1}}]}})):
                    bucket.update(deepcopy(change)); observe()
                    command('plan', '-input=false', '-detailed-exitcode', *variable, '-out=outside.tfplan', codes=(0, 2))
                    plan = json.loads(command('show', '-json', 'outside.tfplan'))
                    with self.subTest(outside=field):
                        self.assertLessEqual({field, 'updated'}, drifted(plan))
                        with self.assertRaises(ops.PlanRejected) as rejected:
                            validate(plan, {})
                        self.assertEqual(rejected.exception.reason, 'refresh-fields')
                    bucket.clear(); bucket.update(deepcopy(kept))

            skipped = saved('-var=backup_bucket_expiration=all_exports')
            with self.assertRaises(ops.PlanRejected):
                ops.validate(skipped, {backup_retention.BUCKET: {'update': {
                    'retention_policy_seconds': 1209600, 'lifecycle_delete': [{'age': 14}]}}})
            stages = backup_retention.STAGES
            for name, days, approval, changed, storage_class, retention, rules, native in [
                ('new_exports', None, stages['new_exports'], {'bucket'}, 'STANDARD', 1209600,
                 delete_rule(matchesStorageClass=['STANDARD']), '1728000s'),
                ('all_exports', None, stages['all_exports'], {'bucket'}, 'STANDARD', 1209600, delete_rule(), '1728000s'),
                ('all_exports', '14', stages['native_backups'], {'schedule'}, 'STANDARD', 1209600, delete_rule(), '1209600s'),
                ('off', None, {}, {'bucket', 'schedule'}, 'COLDLINE', 8035200, None, '1728000s')]:
                with self.subTest(expiration=name, native_days=days):
                    writes.clear()
                    variable = ['-var=backup_bucket_expiration=' + name]
                    if days:
                        variable.append('-var=native_backup_retention_days=' + days)
                    plan = saved(*variable)
                    self.assertEqual({tuple(item['change']['actions']) for item in plan['resource_changes']} - {('no-op',)},
                                     {('update',)})
                    if approval:
                        with self.assertRaises(ops.PlanRejected):
                            validate(plan, {})
                    validate(plan, approval)
                    command('apply', '-input=false', 'saved.tfplan')
                    self.assertEqual(set(writes), changed)
                    self.assertEqual(bucket['storageClass'], storage_class)
                    self.assertEqual(int(bucket['retentionPolicy']['retentionPeriod']), retention)
                    self.assertFalse(bucket['retentionPolicy'].get('isLocked', False))
                    self.assertEqual(int(bucket['softDeletePolicy']['retentionDurationSeconds']), 604800)
                    self.assertEqual((bucket.get('lifecycle') or {}).get('rule') or None, rules)
                    self.assertEqual(schedule['retention'], native)
                    command('plan', '-input=false', '-detailed-exitcode', *variable, '-out=post.tfplan')
                    post = json.loads(command('show', '-json', 'post.tfplan'))
                    # The pinned provider leaves the old update time in State after a bucket update.
                    self.assertEqual(drifted(post), {'updated'} if 'bucket' in changed else set())
                    validate(post, {}, post=True)
                    validate(post, {})
                    if name == 'new_exports':
                        refused_after_outside_change(variable)
                        # Going back from the first stage does not need a State refresh.
                        back = saved('-var=backup_bucket_expiration=off')
                        self.assertEqual(drifted(back), {'updated'})
                        validate(back, {})

    def test_production_primary_email_adoption_preserves_values_and_reaches_noop(self):
        """Pinned provider import of the prod root against a loopback Monitoring API."""
        project = ops.PROJECTS['prod']
        name = f'projects/{project}/notificationChannels/1234567890'
        channel = {'name': name, 'type': 'email', 'displayName': '[production] Study Space primary email',
                   'labels': {'email_address': 'fixture@example.invalid'}, 'enabled': True,
                   'userLabels': {'environment': 'production', 'managed_by': 'manual'}}
        requests = []

        class API(BaseHTTPRequestHandler):
            def log_message(self, *_):
                pass

            def reply(self, value, status=200):
                raw = json.dumps(value).encode()
                self.send_response(status)
                self.send_header('Content-Type', 'application/json')
                self.send_header('Content-Length', str(len(raw)))
                self.end_headers(); self.wfile.write(raw)

            def do_GET(self):
                key = self.path.split('?', 1)[0]
                requests.append(('GET', key))
                self.reply(channel if key == '/v3/' + name else {'error': {'code': 404}}, 200 if key == '/v3/' + name else 404)

            def do_CONNECT(self):
                requests.append((self.command, self.path))
                self.reply({'error': 'denied'}, 403)

            do_POST = do_PATCH = do_PUT = do_DELETE = do_CONNECT

        server = HTTPServer(('127.0.0.1', 0), API)
        self.addCleanup(server.server_close)
        self.addCleanup(server.shutdown)
        Thread(target=server.serve_forever, daemon=True).start()
        endpoint = f'http://127.0.0.1:{server.server_port}/'
        with tempfile.TemporaryDirectory(prefix='normal-native-email-') as directory:
            base = Path(directory)
            root = base / 'environments/prod'
            shutil.copytree(ops.REPO / 'infra/gcp/environments/prod', root,
                            ignore=shutil.ignore_patterns('.terraform', 'tests', '*.tfstate*', '*.tfplan', 'backend.hcl'))
            shutil.copytree(ops.REPO / 'infra/gcp/modules', base / 'modules',
                            ignore=shutil.ignore_patterns('.terraform', 'tests', 'source.zip'))
            # Override only the backend and provider endpoints of the real root.
            (root / 'native_override.tf').write_text('terraform {\n  backend "local" {}\n}\nprovider "google" {\n'
                '  access_token = "DUMMY_UNUSABLE_TOKEN"\n  monitoring_custom_endpoint = "' + endpoint + '"\n}\n')
            (base / 'inputs.tfvars.json').write_text(json.dumps({
                'manage_primary_email': True, 'primary_email_address': 'fixture@example.invalid',
                'primary_email_channel_name': name}))
            cli = base / 'terraform.rc'
            cli.write_text('disable_checkpoint = true\n')
            clean = {'PATH': os.environ.get('PATH', os.defpath), 'HOME': directory, 'TMPDIR': directory,
                     'TF_CLI_CONFIG_FILE': str(cli), 'TF_INPUT': 'false', 'TF_IN_AUTOMATION': 'true',
                     'CHECKPOINT_DISABLE': '1', 'NO_PROXY': '127.0.0.1,localhost', 'no_proxy': '127.0.0.1,localhost'}

            def command(*args, codes=(0,)):
                environment = dict(clean)
                if args[0] != 'init':
                    environment.update({k: endpoint for k in ('HTTP_PROXY', 'HTTPS_PROXY', 'ALL_PROXY',
                        'http_proxy', 'https_proxy', 'all_proxy')})
                result = subprocess.run(['terraform', '-chdir=' + str(root), *args],
                    env=environment, capture_output=True, timeout=120)
                self.assertIn(result.returncode, codes, 'native adoption fixture failed: ' + args[0])
                return result.stdout
            command('init', '-input=false', '-lockfile=readonly')
            variables = '-var-file=' + str(base / 'inputs.tfvars.json')
            command('plan', '-input=false', '-detailed-exitcode', variables, '-out=adopt.tfplan', codes=(2,))
            adopt = json.loads(command('show', '-json', 'adopt.tfplan'))
            change = adopt['resource_changes'][0]['change']
            self.assertEqual([item['address'] for item in adopt['resource_changes']],
                             ['module.notification_channels.google_monitoring_notification_channel.primary_email[0]'])
            self.assertEqual((change['actions'], change['importing']), (['update'], {'id': name}))
            self.assertEqual(change['before'], change['after'])
            ops.validate(adopt, {}, project=project, primary_email_channel=name)
            with self.assertRaises(ValueError):
                ops.validate(adopt, {}, project=project)
            command('apply', '-input=false', 'adopt.tfplan')
            command('plan', '-input=false', '-detailed-exitcode', variables, '-out=post.tfplan')
            post = json.loads(command('show', '-json', 'post.tfplan'))
            ops.validate(post, {}, post=True, project=project, primary_email_channel=name)
        # Adoption only reads the channel; nothing is written to the API.
        self.assertTrue(requests)
        self.assertEqual({method for method, _ in requests} - {'CONNECT'}, {'GET'})
        # The provider's token-info probe is the only proxied egress, and it is denied.
        self.assertLessEqual({path for method, path in requests if method == 'CONNECT'}, {'openidconnect.googleapis.com:443'})
        self.assertEqual({path for method, path in requests if method == 'GET'}, {'/v3/' + name})


if __name__ == '__main__':
    unittest.main()
