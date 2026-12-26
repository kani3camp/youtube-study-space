#!/usr/bin/env python3
"""バックアップの保持を短くする更新は、名指しの許可があり、単独のときだけ通る。"""
from copy import deepcopy
import json
from pathlib import Path
import re
import sys
import unittest
from unittest.mock import patch

sys.path.insert(0, str(Path(__file__).resolve().parents[1] / 'scripts'))
import backup_retention
import terraform_normal_ops as ops

BUCKET, SCHEDULE = backup_retention.BUCKET, backup_retention.SCHEDULE
DAY = 86400
PROJECT = ops.PROJECTS['prod']


def rule(age=14, classes=(), **extra):
    # The provider returns every unused condition as its zero value.
    condition = {'age': age, 'matches_storage_class': list(classes), 'with_state': 'ANY',
                 'num_newer_versions': 0, 'created_before': '', 'send_age_if_zero': False} | extra
    return {'action': [{'type': 'Delete', 'storage_class': ''}], 'condition': [condition]}


def bucket(retention=93, soft_delete=7, rules=(), **extra):
    return {'project': PROJECT, 'soft_delete_policy': [{'retention_duration_seconds': soft_delete * DAY}],
            'retention_policy': [{'retention_period': str(retention * DAY), 'is_locked': False}] if retention else [],
            'lifecycle_rule': list(rules), 'labels': {}, 'public_access_prevention': 'enforced'} | extra


def schedule(days):
    return {'project': PROJECT, 'retention': f'{days * DAY}s'}


def change(address, before, after, actions=('update',)):
    kind = address.split('.')[-2]
    return {'address': address, 'mode': 'managed', 'type': kind,
            'provider_name': 'registry.terraform.io/hashicorp/google',
            'change': {'actions': list(actions), 'before': before, 'after': after, 'after_unknown': {}}}


def plan(*changes):
    return {'format_version': '1.2', 'terraform_version': ops.common.VERSION, 'errored': False,
            'complete': True, 'resource_changes': list(changes)}


OFF = bucket(storage_class='COLDLINE')
NEW = bucket(14, rules=[rule(classes=['STANDARD'])], storage_class='STANDARD')
ALL = bucket(14, rules=[rule()], storage_class='STANDARD')
APPROVE_NEW = {BUCKET: {'update': {'retention_policy_seconds': 14 * DAY,
                                   'lifecycle_delete': [{'age': 14, 'matches_storage_class': ['STANDARD']}]}}}
APPROVE_ALL = {BUCKET: {'update': {'lifecycle_delete': [{'age': 14}]}}}
APPROVE_NATIVE = {SCHEDULE: {'update': {'retention_seconds': 14 * DAY}}}
STAGES = {
    'new exports': (change(BUCKET, OFF, NEW), APPROVE_NEW),
    'all exports': (change(BUCKET, NEW, ALL), APPROVE_ALL),
    'native backups': (change(SCHEDULE, schedule(20), schedule(14)), APPROVE_NATIVE),
}


def review(target, changes):
    raw = json.dumps({'destructive_changes': changes}).encode()
    with patch.object(ops.selected_source, 'read_file', return_value=raw):
        return ops.review(target)


class BackupRetentionReview(unittest.TestCase):
    def validate(self, approved, *changes, project=PROJECT):
        return ops.validate(plan(*deepcopy(changes)), approved, project=project)

    def rejected(self, approved, *changes, reason=None):
        with self.assertRaises(ValueError) as caught:
            self.validate(approved, *changes)
        if reason:
            self.assertEqual(getattr(caught.exception, 'reason', None), reason)

    def test_each_stage_needs_its_own_exact_approval(self):
        for name, (item, approval) in STAGES.items():
            with self.subTest(stage=name):
                self.assertEqual(self.validate(approval, item)['update'], 1)
                self.rejected({}, item, reason='retention-review')
                for other, (_, wrong) in STAGES.items():
                    if other != name:
                        self.rejected(wrong, item, reason='retention-review')

    def test_dev_changes_follow_the_same_rule(self):
        item, approval = deepcopy(STAGES['new exports'])
        for side in ('before', 'after'):
            item['change'][side]['project'] = ops.PROJECT
        self.assertEqual(self.validate(approval, item, project=ops.PROJECT)['update'], 1)
        with self.assertRaises(ValueError):
            self.validate({}, item, project=ops.PROJECT)

    def test_approval_left_after_the_apply_stops_the_next_plan(self):
        topic = change('google_pubsub_topic.other', {'project': PROJECT}, {'project': PROJECT})
        for _, approval in STAGES.values():
            self.rejected(approval, change(BUCKET, NEW, NEW, ('no-op',)))
            self.rejected(approval, topic)

    def test_shortening_cannot_share_a_plan_with_another_change(self):
        topic = change('google_pubsub_topic.other', {'project': PROJECT}, {'project': PROJECT})
        same = change('google_pubsub_topic.other', {'project': PROJECT}, {'project': PROJECT}, ('no-op',))
        created = change('google_pubsub_topic.new', None, {'project': PROJECT}, ('create',))
        for name, (item, approval) in STAGES.items():
            with self.subTest(stage=name):
                self.rejected(approval, item, topic, reason='retention-review')
                self.rejected(approval, created, item, reason='retention-review')
                self.assertEqual(self.validate(approval, item, same)['no-op'], 1)
        (new, approve_new), (native, approve_native) = STAGES['new exports'], STAGES['native backups']
        self.rejected(approve_new | approve_native, new, native, reason='retention-review')

    def test_shortening_cannot_change_anything_else_in_the_same_resource(self):
        lock = {'retention_policy': [{'retention_period': str(14 * DAY), 'is_locked': True}]}
        move = {'action': [{'type': 'SetStorageClass', 'storage_class': 'ARCHIVE'}], 'condition': [{'age': 1}]}
        for stage, extra in (
            ('new exports', {'public_access_prevention': 'inherited'}), ('new exports', {'labels': {'team': 'x'}}),
            ('new exports', {'soft_delete_policy': [{'retention_duration_seconds': 30 * DAY}]}),
            ('new exports', {'storage_class': 'ARCHIVE'}), ('new exports', lock),
            ('new exports', {'lifecycle_rule': NEW['lifecycle_rule'] + [move]}), ('new exports', {'added': True}),
            ('all exports', {'public_access_prevention': 'inherited'}), ('all exports', {'labels': {'team': 'x'}}),
            ('all exports', {'storage_class': 'NEARLINE'}), ('all exports', lock),
            ('native backups', {'database': 'other'}),
        ):
            item, approval = deepcopy(STAGES[stage])
            item['change']['after'].update(extra)
            with self.subTest(stage=stage, extra=extra):
                self.rejected(approval, item, reason='retention-review')
        for stage, (item, approval) in STAGES.items():
            item = deepcopy(item)
            item['change']['after_unknown'] = {'updated': True}
            with self.subTest(stage=stage, unknown=True):
                self.rejected(approval, item, reason='retention-review')

    def test_all_exports_cannot_start_without_the_limited_stage(self):
        standard = {'storage_class': 'STANDARD'}
        for before in (OFF, bucket(14, **standard), bucket(14, rules=[rule(30, ['STANDARD'])], **standard),
                       bucket(14, rules=[rule(classes=['NEARLINE'])], **standard),
                       bucket(14, rules=[rule(classes=['STANDARD', 'COLDLINE'])], **standard),
                       bucket(14, rules=[rule(classes=['STANDARD']), rule(classes=['NEARLINE'])], **standard)):
            item = change(BUCKET, before, ALL)
            for approval in (APPROVE_ALL, {BUCKET: {'update': {'retention_policy_seconds': 14 * DAY,
                                                               'lifecycle_delete': [{'age': 14}]}}}):
                self.rejected(approval, item, reason='retention-review')

    def test_every_way_to_delete_earlier_is_recognized(self):
        limited = [rule(classes=['STANDARD'])]
        before_limited = bucket(14, rules=limited)
        for name, before, after, reduced in (
            ('retention removed', bucket(), bucket(0), {'retention_policy_seconds': 0}),
            ('soft delete shortened', bucket(), bucket(soft_delete=0), {'soft_delete_seconds': 0}),
            ('younger age', before_limited, bucket(14, rules=[rule(7, ['STANDARD'])]),
             {'lifecycle_delete': [{'age': 7, 'matches_storage_class': ['STANDARD']}]}),
            ('another class', before_limited, bucket(14, rules=[rule(classes=['STANDARD', 'COLDLINE'])]),
             {'lifecycle_delete': [{'age': 14, 'matches_storage_class': ['COLDLINE', 'STANDARD']}]}),
            ('another condition', before_limited, bucket(14, rules=limited + [rule(0, ['COLDLINE'], created_before='2026-01-01')]),
             {'lifecycle_delete': [{'age': 14, 'matches_storage_class': ['STANDARD']},
                                   {'matches_storage_class': ['COLDLINE'], 'created_before': '2026-01-01'}]}),
        ):
            with self.subTest(change=name):
                self.assertEqual(backup_retention.reductions(change(BUCKET, before, after)), reduced)

    def test_changes_that_do_not_delete_earlier_need_no_approval(self):
        for name, address, before, after in (
            ('labels', BUCKET, OFF, bucket(labels={'team': 'fixture'})),
            ('longer retention', BUCKET, bucket(14), OFF),
            ('longer soft delete', BUCKET, OFF, bucket(soft_delete=14)),
            ('turned off', BUCKET, NEW, OFF),
            ('turned off after all exports', BUCKET, ALL, OFF),
            ('narrowed again', BUCKET, ALL, NEW),
            ('older age', BUCKET, NEW, bucket(14, rules=[rule(21, ['STANDARD'])])),
            ('longer native retention', SCHEDULE, schedule(14), schedule(20)),
        ):
            with self.subTest(change=name):
                topic = change('google_pubsub_topic.other', {'project': PROJECT}, {'project': PROJECT})
                self.assertEqual(self.validate({}, change(address, before, after), topic)['update'], 2)

    def test_unknown_values_are_rejected(self):
        for address, before, after, unknown in (
            (BUCKET, OFF, bucket(0), {'retention_policy': [{'retention_period': True}]}),
            (BUCKET, OFF, OFF, {'retention_policy': True}),
            (BUCKET, OFF, OFF, {'soft_delete_policy': [{'retention_duration_seconds': True}]}),
            (BUCKET, OFF, OFF, {'lifecycle_rule': [{'condition': [{'age': True}]}]}),
            (SCHEDULE, schedule(20), {'project': PROJECT}, {'retention': True}),
        ):
            item = change(address, before, after)
            item['change']['after_unknown'] = unknown
            with self.subTest(unknown=unknown):
                self.rejected({}, item, reason='retention-review')
        # A computed timestamp of soft delete does not hide the duration.
        item = change(BUCKET, OFF, OFF)
        item['change']['after_unknown'] = {'soft_delete_policy': [{'effective_time': True}]}
        self.assertEqual(self.validate({}, item)['update'], 1)

    def test_private_inputs_cannot_select_backup_retention(self):
        for target, project in ops.PROJECTS.items():
            for key, selected in (('backup_bucket_expiration', 'all_exports'), ('backup_bucket_expiration', 'off'),
                                  ('native_backup_retention_days', 14), ('native_backup_retention_days', None)):
                env = {'NORMAL_TARGET': target, 'NORMAL_INPUTS_JSON': '{}'}
                for tfvars, accepted in (({'project_id': project}, True), ({'project_id': project, key: selected}, False)):
                    with (self.subTest(target=target, key=key, accepted=accepted),
                          patch.object(ops, 'target_project', return_value=project),
                          patch.object(ops.selected_source, 'read_file', return_value=json.dumps({key: selected}).encode()),
                          patch.object(ops.common, 'decode_input_transport',
                                       return_value={'tfvars': tfvars, 'plan_integrity_key': '0' * 64})):
                        if accepted:
                            self.assertEqual(ops.inputs(env)[0][key], selected)
                        else:
                            with self.assertRaises(ValueError):
                                ops.inputs(env)

    def test_review_file_accepts_only_deletes_and_named_retention_values(self):
        def read(value):
            return review('dev', {BUCKET: value})
        for _, approval in STAGES.values():
            for value in approval.values():
                self.assertEqual(read(value), {BUCKET: value})
        self.assertEqual(read(['delete']), {BUCKET: ['delete']})
        for value in (['update'], {}, {'update': {}}, {'update': True}, {'delete': {'age': 14}},
                      {'update': {'age': 14}, 'delete': {}}, 'update', None):
            with self.subTest(value=value), self.assertRaises(ValueError):
                read(value)

    def test_production_accepts_only_the_documented_stages(self):
        for _, approval in STAGES.values():
            self.assertEqual(review('prod', approval), approval)
        for wrong in (
            {BUCKET: {'update': {'foo': 'bar'}}}, {'google_storage_bucket.other': APPROVE_NEW[BUCKET]},
            {BUCKET: {'update': {'retention_policy_seconds': '1209600', 'lifecycle_delete': [backup_retention.NEW_EXPORTS_RULE]}}},
            {BUCKET: {'update': {'retention_policy_seconds': 14 * DAY, 'lifecycle_delete': [
                {'age': 14, 'matches_storage_class': ['COLDLINE', 'STANDARD']}]}}},
            {BUCKET: {'update': {'lifecycle_delete': [{'age': 7}]}}}, {SCHEDULE: {'update': {'retention_seconds': 7 * DAY}}},
            APPROVE_NEW | APPROVE_NATIVE,
        ):
            with self.subTest(wrong=wrong), self.assertRaises(ValueError):
                review('prod', wrong)

    def test_runbook_shows_exactly_the_accepted_stages(self):
        text = (ops.REPO / 'infra/gcp/docs/production-readiness.md').read_text()
        section = text.split('### Plan が通る条件\n', 1)[1].split('\n### ', 1)[0]
        shown = [json.loads('{' + value + '}') for value in re.findall(r'`("[^`]+": \{.*\})`', section)]
        self.assertEqual(shown, list(backup_retention.STAGES.values()))
        self.assertEqual(shown, [approval for _, approval in STAGES.values()])


if __name__ == '__main__':
    unittest.main()
