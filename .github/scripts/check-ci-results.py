#!/usr/bin/env python3
"""Fail closed on missing detection, failed callees, or skipped selected CI."""
import json
import os
import sys

GROUPS = (
    'system', 'room_image_prompt', 'menu_image_generator', 'video_maker_simulator',
    'figma_plugin', 'youtube_monitor', 'mypage', 'docs_site', 'aws_cdk', 'gcp_terraform',
    'node_projects', 'firestore_integration', 'formal_spec', 'all',
)
DOMAIN_GROUPS = {
    'system': ('system', 'firestore_integration'),
    'frontend': ('youtube_monitor', 'mypage', 'docs_site', 'node_projects'),
    'tools': ('room_image_prompt', 'menu_image_generator', 'video_maker_simulator',
              'figma_plugin', 'formal_spec', 'node_projects'),
    'infra': ('aws_cdk', 'node_projects'),
    'gcp-terraform-validate': ('gcp_terraform',),
}
# The deploy path guard only warns, but a broken guard must not go unnoticed.
REQUIRED = ('changes', 'repository', 'deploy-path-guard')
DEPENDENCIES = {*REQUIRED, *DOMAIN_GROUPS}
# CI jobs deliberately outside CI Gate: their failure, cancellation or timeout
# must never block a merge. The deploy path label is a best-effort extra.
ADVISORY = frozenset({'deploy-path-label'})


def validate(needs):
    if set(needs) != DEPENDENCIES:
        raise ValueError('CI Gate must receive every expected dependency')
    for name, job in needs.items():
        result = job.get('result')
        if result not in ('success', 'skipped'):
            raise ValueError(f'{name}: rejected result {result!r}')
    for name in REQUIRED:
        if needs[name]['result'] != 'success':
            raise ValueError(f'{name}: must succeed')
    outputs = needs['changes'].get('outputs', {})
    if set(outputs) != set(GROUPS) or any(value not in ('true', 'false') for value in outputs.values()):
        raise ValueError('Change detection outputs are missing or malformed')
    for name, groups in DOMAIN_GROUPS.items():
        selected = outputs['all'] == 'true' or any(outputs[group] == 'true' for group in groups)
        if selected and needs[name]['result'] != 'success':
            raise ValueError(f'{name}: selected validation must succeed')


def main():
    try:
        validate(json.loads(os.environ['CI_NEEDS']))
    except (KeyError, TypeError, ValueError, AttributeError) as error:
        print(f'::error::{error}', file=sys.stderr)
        return 1
    print('All selected CI validations succeeded.')
    return 0


if __name__ == '__main__':
    sys.exit(main())
