#!/usr/bin/env python3
"""Actions ポリシー「Block unregistered workflows」に、全ワークフローが登録されているか確かめる。

ポリシーの除外リストにないワークフローは startup_failure で起動しない。ポリシーの実体は
GitHub API の向こうにあり、認証なしの CI からは読めないため、ワークフローを追加・改名する
PR ではオーナーがマージ前に次を実行する。

    gh api repos/kani3camp/youtube-study-space/actions/policies/10289 \
      | python3 .github/scripts/check_workflow_policy_registration.py

未登録のワークフローがあれば exit 1。除外リストにだけある項目は、ポリシーが全ブランチに
効くため他ブランチ（main など）で必要な場合があり、情報として表示するだけにする。
"""
import argparse
import json
from pathlib import Path
import sys

POLICY_NAME = 'Block unregistered workflows'
ROOT = Path(__file__).resolve().parents[2]


def repository_workflows(root=ROOT):
    workflows = root / '.github/workflows'
    return sorted(path.relative_to(root).as_posix() for path in workflows.iterdir()
                  if path.is_file() and path.suffix in {'.yml', '.yaml'})


def compare(policy, workflows):
    """(未登録, 除外リストにだけある項目) を返す。想定外のポリシーは ValueError にする。"""
    if not isinstance(policy, dict) or policy.get('name') != POLICY_NAME:
        raise ValueError(f'expected the "{POLICY_NAME}" policy JSON')
    if policy.get('enforcement') != 'active':
        raise ValueError(f'policy enforcement is {policy.get("enforcement")!r}, expected active')
    paths = (policy.get('conditions') or {}).get('workflow_path') or {}
    if paths.get('include'):
        raise ValueError('workflow_path.include is set; this check assumes the policy targets every workflow')
    excluded = paths.get('exclude')
    if not isinstance(excluded, list):
        raise ValueError('workflow_path.exclude is missing')
    excluded = set(excluded)
    return sorted(set(workflows) - excluded), sorted(excluded - set(workflows))


def main(argv=None):
    parser = argparse.ArgumentParser(description=__doc__.splitlines()[0])
    parser.add_argument('policy_json', nargs='?', help='policy JSON file (default: stdin)')
    args = parser.parse_args(argv)
    try:
        text = Path(args.policy_json).read_text() if args.policy_json else sys.stdin.read()
        unregistered, extra = compare(json.loads(text), repository_workflows())
    except (OSError, ValueError) as error:
        print(f'error: {error}', file=sys.stderr)
        return 2
    for path in extra:
        print(f'info: excluded but not in this tree: {path}')
    for path in unregistered:
        print(f'error: not in the "{POLICY_NAME}" exclude list (startup_failure): {path}', file=sys.stderr)
    if unregistered:
        return 1
    print(f'All workflows in this tree are registered in "{POLICY_NAME}".')
    return 0


if __name__ == '__main__':
    sys.exit(main())
