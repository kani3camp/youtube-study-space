#!/usr/bin/env python3
"""デプロイ経路に関わるファイルを変更した PR を、CI の警告とジョブサマリーで目立たせる。

マージは止めない（見落とし防止のための目印）。対象パスは deploy-paths.json を正本とし、
PR 側と基準ブランチ側の一覧を合わせて判定する。一覧を絞る変更を同じ PR に含めても、
基準ブランチの一覧に載っているファイルは引き続き警告される。

  deploy_path_guard.py classify PATH ...  一覧で判定した結果を JSON で表示する（ローカル確認用）
  deploy_path_guard.py report             GitHub Actions の pull_request で差分を判定し、
                                          警告・サマリー・出力 matched=true|false を書く
"""
import json
import os
from pathlib import Path
import re
import subprocess
import sys

CONFIG = '.github/scripts/deploy-paths.json'
TITLE = 'デプロイ経路の変更'
# 1 ステップの warning アノテーションは 10 件まで表示される。1 件は全体の警告に使う。
FILE_ANNOTATION_LIMIT = 9
# GitHub のジョブサマリーは 1 ステップ 1 MiB まで。超えると丸ごと表示されないため、余裕を持たせる。
SUMMARY_BYTE_LIMIT = 512 * 1024
SUMMARY_OMISSION_RESERVE = 512
CHECKLIST = (
    '変更が PR の目的に必要な範囲に収まっていて、説明のないデプロイ経路の変更がないこと。',
    '資格情報・権限・デプロイ先が広がっていないこと（OIDC trust、`permissions`、Environment、'
    '`aws-cdk/deploy/github-deploy-targets.json`、IAM）。',
    '資格情報を取得する前の検査やテストが弱められていないこと（`if` 条件、`continue-on-error`、'
    'テストの削除や緩和）。',
    '依存の追加・更新は、出所と差分が妥当であること（`package.json`・ロックファイル）。',
    'この目印の仕組み（`deploy-paths.json`・判定スクリプト・`ci.yml` のジョブ）を変えている場合は、'
    '検知の範囲が狭まっていないこと。',
)


class ConfigError(ValueError):
    pass


def compile_pattern(pattern):
    """`**` は `/` を含む任意の文字列、`*` は `/` を含まない任意の文字列に一致する。"""
    if not isinstance(pattern, str) or not pattern or pattern.startswith('/') or '\\' in pattern:
        raise ConfigError(f'Invalid pattern: {pattern!r}')
    parts = re.split(r'(\*\*|\*)', pattern)
    regex = ''.join('.*' if part == '**' else '[^/]*' if part == '*' else re.escape(part)
                    for part in parts)
    return re.compile(regex, re.DOTALL)


def parse_config(text):
    try:
        data = json.loads(text)
    except json.JSONDecodeError as error:
        raise ConfigError(f'{CONFIG} is not valid JSON: {error}') from error
    if not isinstance(data, dict) or set(data) != {'label', 'categories'}:
        raise ConfigError(f'{CONFIG} must have exactly "label" and "categories"')
    label = data['label']
    if not isinstance(label, str) or not re.fullmatch(r'[a-z0-9][a-z0-9-]*', label):
        raise ConfigError('label must be a lowercase label name')
    categories = data['categories']
    if not isinstance(categories, list) or not categories:
        raise ConfigError('categories must be a non-empty list')
    seen = set()
    result = []
    for category in categories:
        if not isinstance(category, dict) or set(category) != {'id', 'title', 'review', 'patterns'}:
            raise ConfigError('each category needs exactly id, title, review and patterns')
        if not all(isinstance(category[key], str) and category[key] for key in ('id', 'title', 'review')):
            raise ConfigError('id, title and review must be non-empty strings')
        if category['id'] in seen:
            raise ConfigError(f'duplicate category id: {category["id"]}')
        seen.add(category['id'])
        patterns = category['patterns']
        if not isinstance(patterns, list) or not patterns:
            raise ConfigError(f'{category["id"]}: patterns must be a non-empty list')
        for pattern in patterns:
            compile_pattern(pattern)
        result.append({**category, 'patterns': list(patterns)})
    return {'label': label, 'categories': result}


def merge_configs(head, base):
    """PR 側の一覧を優先し、基準ブランチ側にだけあるパターンとカテゴリを足す。"""
    if base is None:
        return head
    categories = [dict(category, patterns=list(category['patterns'])) for category in head['categories']]
    by_id = {category['id']: category for category in categories}
    for category in base['categories']:
        if category['id'] in by_id:
            target = by_id[category['id']]['patterns']
            target.extend(p for p in category['patterns'] if p not in target)
        else:
            categories.append(dict(category, patterns=list(category['patterns'])))
    return {'label': head['label'], 'categories': categories}


def classify(paths, config):
    """各パスを最初に一致したカテゴリに入れる。一致したカテゴリだけを一覧の順で返す。"""
    compiled = [(category, [compile_pattern(p) for p in category['patterns']])
                for category in config['categories']]
    matched = {category['id']: [] for category in config['categories']}
    for path in paths:
        for category, patterns in compiled:
            if any(pattern.fullmatch(path) for pattern in patterns):
                matched[category['id']].append(path)
                break
    return [(category, matched[category['id']]) for category in config['categories']
            if matched[category['id']]]


def git(*args):
    return subprocess.run(['git', *args], check=True, capture_output=True).stdout


def changed_paths(base_sha, head_sha):
    # --no-renames: 対象外へ移したファイルも、元のパスで検知する。
    output = git('diff', '--no-renames', '--name-only', '-z', f'{base_sha}...{head_sha}')
    return [path.decode('utf-8', 'surrogateescape') for path in output.split(b'\0') if path]


def base_config(base_sha):
    """基準ブランチの一覧を返す。まだ存在しなければ None。読めなければ警告して None。"""
    exists = subprocess.run(['git', 'cat-file', '-e', f'{base_sha}:{CONFIG}'], capture_output=True)
    if exists.returncode != 0:
        return None
    try:
        return parse_config(git('show', f'{base_sha}:{CONFIG}').decode('utf-8'))
    except (ConfigError, UnicodeDecodeError) as error:
        annotate('warning', f'基準ブランチの {CONFIG} を読めないため、PR 側の一覧だけで判定しました: {error}')
        return None


def escape_data(value):
    # git のパスは UTF-8 でない場合がある（surrogateescape）。表示用に置き換えて出力の失敗を防ぐ。
    value = value.encode('utf-8', 'replace').decode('utf-8')
    return value.replace('%', '%25').replace('\r', '%0D').replace('\n', '%0A')


def escape_property(value):
    return escape_data(value).replace(':', '%3A').replace(',', '%2C')


def annotate(level, message, **properties):
    props = ','.join(f'{key}={escape_property(value)}' for key, value in properties.items())
    print(f'::{level}{" " + props if props else ""}::{escape_data(message)}', flush=True)


def summary_code(path):
    """パスを 1 行の <code> にする。HTML として解釈させず、制御文字も見える形にする。"""
    visible = []
    for char in path:
        if char in '&<>"\'`|*_[]\\':
            visible.append(f'&#{ord(char)};')
        elif ord(char) < 0x20 or ord(char) == 0x7f or 0xdc80 <= ord(char) <= 0xdcff:
            visible.append(f'&#92;u{{{ord(char):04x}}}')
        else:
            visible.append(char)
    return '<code>' + ''.join(visible) + '</code>'


def render_summary(results, label, limit=SUMMARY_BYTE_LIMIT):
    """件数と確認事項を先に出し、ファイルの一覧は UTF-8 のバイト数が limit に収まる分だけ出す。"""
    total = sum(len(paths) for _, paths in results)
    lines = [f'### {TITLE}（{total} 件）', '',
             'この PR はデプロイ経路に関わるファイルを変更しています。CI はマージを止めません。'
             f'マージ前にオーナーが次を確認してください（同じリポジトリの PR には `{label}` ラベルを付けます）。', '']
    lines += [f'- {category["title"]}: {len(paths)} 件' for category, paths in results]
    lines += ['', '**確認事項**', '']
    lines += [f'{number}. {item}' for number, item in enumerate(CHECKLIST, 1)]
    used = sum(len(line.encode('utf-8')) + 1 for line in lines)
    budget = limit - SUMMARY_OMISSION_RESERVE
    if used > budget:
        raise ConfigError('The summary limit cannot hold the counts and the checklist')
    shown = 0
    full = False
    for category, paths in results:
        block = ['', f'#### {category["title"]}（{len(paths)} 件）', '', category['review'], '']
        size = sum(len(line.encode('utf-8')) + 1 for line in block)
        if used + size > budget:
            break
        lines += block
        used += size
        for path in paths:
            line = f'- {summary_code(path)}'
            size = len(line.encode('utf-8')) + 1
            if used + size > budget:
                full = True
                break
            lines.append(line)
            used += size
            shown += 1
        if full:
            break
    if shown < total:
        lines += ['', f'ジョブサマリーの上限のため、ファイル {total - shown} 件の一覧を省略しました。'
                  'すべてのファイルは PR の「Files changed」で確認してください。']
    return '\n'.join(lines) + '\n'


def append(name, text):
    target = os.environ.get(name)
    if target:
        with open(target, 'a', encoding='utf-8') as file:
            file.write(text)


def report():
    config = parse_config(Path(CONFIG).read_text(encoding='utf-8'))
    if os.environ.get('GITHUB_EVENT_NAME') != 'pull_request':
        append('GITHUB_OUTPUT', 'matched=false\n')
        append('GITHUB_STEP_SUMMARY', f'### {TITLE}\n\nPR 以外の実行のため判定しません。\n')
        return 0
    base_sha, head_sha = os.environ.get('BASE_SHA', ''), os.environ.get('HEAD_SHA', '')
    if not (re.fullmatch(r'[0-9a-f]{40}', base_sha) and re.fullmatch(r'[0-9a-f]{40}', head_sha)):
        raise ConfigError('BASE_SHA and HEAD_SHA must be 40-character commit SHAs')
    config = merge_configs(config, base_config(base_sha))
    results = classify(changed_paths(base_sha, head_sha), config)
    append('GITHUB_OUTPUT', f'matched={"true" if results else "false"}\n')
    if not results:
        append('GITHUB_STEP_SUMMARY', f'### {TITLE}\n\nデプロイ経路に関わる変更はありません。\n')
        return 0
    total = sum(len(paths) for _, paths in results)
    titles = '、'.join(category['title'] for category, _ in results)
    annotate('warning', f'この PR はデプロイ経路に関わるファイルを {total} 件変更しています（{titles}）。'
             'マージ前にジョブサマリーの確認事項を確認してください。', title=TITLE)
    shown = 0
    for category, paths in results:
        for path in paths:
            if shown == FILE_ANNOTATION_LIMIT:
                break
            annotate('warning', category['review'], file=path, title=f'{TITLE}: {category["title"]}')
            shown += 1
    append('GITHUB_STEP_SUMMARY', render_summary(results, config['label']))
    return 0


def main(argv):
    try:
        if argv[:1] == ['classify']:
            config = parse_config(Path(CONFIG).read_text(encoding='utf-8'))
            print(json.dumps({category['id']: paths for category, paths in classify(argv[1:], config)},
                             ensure_ascii=False, indent=2))
            return 0
        if argv == ['report']:
            return report()
        print(__doc__, file=sys.stderr)
        return 2
    except (ConfigError, OSError, subprocess.CalledProcessError) as error:
        detail = error.stderr.decode('utf-8', 'replace').strip() if isinstance(
            error, subprocess.CalledProcessError) and error.stderr else error
        annotate('error', f'デプロイ経路の判定に失敗しました: {detail}', title=TITLE)
        return 1


if __name__ == '__main__':
    sys.exit(main(sys.argv[1:]))
