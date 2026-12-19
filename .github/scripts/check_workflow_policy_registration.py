#!/usr/bin/env python3
"""Actions ポリシー「Block unregistered workflows」に、全ワークフローが登録されているか確かめる。

ポリシーの除外リストにないワークフローは startup_failure で起動しない。ポリシーの実体は
GitHub API の向こうにあり、認証なしの CI からは読めないため、ワークフローを追加・改名する
PR ではオーナーがマージ前に次を実行する。

    gh api repos/kani3camp/youtube-study-space/actions/policies/10289 \
      | python3 .github/scripts/check_workflow_policy_registration.py

既定では未登録のワークフローがあれば exit 1。後日登録する入口がある場合は
--expect-unregistered で未登録のパスの全件を指定できる（3.6）。除外リストにだけある
項目は、他ブランチ（main など）で必要な場合があるため情報として表示する。ただし空文字・
空白だけ・前後に空白のある項目は、どのワークフローとも一致しない設定の不備として exit 2 にする。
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


def valid_path(path):
    return isinstance(path, str) and path != '' and path == path.strip()


def compare(policy, workflows):
    """(未登録, 除外リストにだけある項目) を返す。想定外のポリシーは ValueError にする。"""
    if not isinstance(policy, dict) or policy.get('name') != POLICY_NAME:
        raise ValueError(f'expected the "{POLICY_NAME}" policy JSON')
    if policy.get('enforcement') != 'active':
        raise ValueError(f'policy enforcement is {policy.get("enforcement")!r}, expected active')
    conditions = policy.get('conditions')
    if not isinstance(conditions, dict) or not isinstance(conditions.get('workflow_path'), dict):
        raise ValueError('conditions.workflow_path is missing or invalid')
    paths = conditions['workflow_path']
    if paths.get('include'):
        raise ValueError('workflow_path.include is set; this check assumes the policy targets every workflow')
    excluded = paths.get('exclude')
    if not isinstance(excluded, list) or not all(isinstance(path, str) for path in excluded):
        raise ValueError('workflow_path.exclude must be a list of paths')
    # 空文字・空白だけ・前後に空白のある項目はどのワークフローとも一致せず、他ブランチ用の
    # 正当なパスとも区別できない。情報表示に流さず、設定の不備として止める。
    invalid = [path for path in excluded if not valid_path(path)]
    if invalid:
        raise ValueError(f'workflow_path.exclude has empty or whitespace-padded entries: {invalid!r}')
    excluded = set(excluded)
    return sorted(set(workflows) - excluded), sorted(excluded - set(workflows))


def main(argv=None):
    parser = argparse.ArgumentParser(description=__doc__.splitlines()[0])
    parser.add_argument('policy_json', nargs='?', help='policy JSON file (default: stdin)')
    parser.add_argument('--expect-unregistered', action='append', default=[], metavar='PATH',
                        help='require exactly these repository-relative paths to be unregistered (repeatable)')
    args = parser.parse_args(argv)
    invalid = [path for path in args.expect_unregistered if not valid_path(path)]
    if invalid:
        print(f'error: --expect-unregistered needs a repository-relative path: {invalid!r}', file=sys.stderr)
        return 2
    try:
        text = Path(args.policy_json).read_text() if args.policy_json else sys.stdin.read()
        unregistered, extra = compare(json.loads(text), repository_workflows())
    except (OSError, ValueError) as error:
        print(f'error: {error}', file=sys.stderr)
        return 2
    for path in extra:
        print(f'info: excluded but not in this tree: {path}')
    expected = set(args.expect_unregistered)
    missing = set(unregistered)
    for path in sorted(missing & expected):
        print(f'info: intentionally unregistered (startup_failure): {path}')
    for path in sorted(missing - expected):
        print(f'error: not in the "{POLICY_NAME}" exclude list (startup_failure): {path}', file=sys.stderr)
    for path in sorted(expected - missing):
        print(f'error: expected unregistered path is registered or absent from this tree: {path}', file=sys.stderr)
    if missing != expected:
        return 1
    if expected:
        print('All other workflows in this tree are registered.')
    else:
        print(f'All workflows in this tree are registered in "{POLICY_NAME}".')
    return 0


if __name__ == '__main__':
    sys.exit(main())
