#!/usr/bin/env python3
"""上流 ymm-oss/fsl のブロック中だけ FSL 検証の省略を許す一時的な CI ガード。

FSL ジョブは固定版 fslc を GitHub の ymm-oss/fsl Release から取得し、固定チェックサムで
検証する。上流が GitHub によりブロックされている間は Release asset の代わりに HTML が返り、
チェックサム検証が必ず失敗する（https://github.com/kani3camp/youtube-study-space/issues/1737）。

- ``run``: CI の FSL ジョブ用。上流のブロックを API で確認でき、かつ固定版 fslc を取得できない
  ときだけ、検証を省略した旨を warning と job summary に出して成功する。上流が復活していれば
  一時回避の削除を求めて失敗する。それ以外（ブロックされていないのに取得・チェックサム検証に
  失敗、上流の状態を判定できない、仕様の検証が失敗）は失敗する。
- ``report``: Formal Spec Report workflow 用。``run`` と同じ判定で、検証の代わりに全仕様の
  HTML レポートを生成する。省略したときは GITHUB_OUTPUT に ``skipped=true`` を書き、後続の
  artifact アップロードを飛ばせるようにする（古いレポートを新しいものとして出さない）。
- ``watch``: path routing に左右されない定期確認用。上流が復活していれば失敗する。

固定チェックサムと取得元は変えない。省略するときは取得に失敗した tool ディレクトリを消し、
空の fslc キャッシュが保存されて上流の復活後も本物の fslc がキャッシュされない状態を防ぐ。

削除条件: 上流 ymm-oss/fsl が復活するか、信頼できる取得元に切り替えたら、このファイルと
test_ci_fsl_upstream_guard.py、formal-spec-upstream-watch.yml を削除し、FSL ジョブを
run-formal-spec-tests.sh の直接実行に、formal-spec-report.yml を report.sh の直接実行に戻す。あわせて Actions ポリシー
「Block unregistered workflows」の除外リストから formal-spec-upstream-watch.yml を外す
（詳細は上記 issue）。
"""
import argparse
import http.client
import json
import os
from pathlib import Path
import shutil
import subprocess
import sys
import time
import urllib.error
import urllib.request

UPSTREAM = 'ymm-oss/fsl'
API_URL = f'https://api.github.com/repos/{UPSTREAM}'
TRACKING_ISSUE = 'https://github.com/kani3camp/youtube-study-space/issues/1737'
BLOCKED_MESSAGE = 'Repository access blocked'

BLOCKED = 'blocked'
AVAILABLE = 'available'
UNKNOWN = 'unknown'

ROOT = Path(__file__).resolve().parents[2]
FSL_ROOT = ROOT / 'formal-spec/fsl'
INSTALL_SCRIPT = FSL_ROOT / 'scripts/install.sh'
VERIFY_SCRIPT = ROOT / '.github/scripts/run-formal-spec-tests.sh'
REPORT_SCRIPT = FSL_ROOT / 'scripts/report.sh'
# 上流の確認にだけ使う。検証対象のコードを実行する子プロセスへは渡さない。
TOKEN_ENV = 'GITHUB_TOKEN'



class Task:
    """固定版 fslc を使う作業と、上流ブロックで省略したときの表示。"""

    def __init__(self, skipped, title, result):
        self.skipped = skipped
        self.summary = (f'### {title}\n\n上流 `{UPSTREAM}` が GitHub によりブロックされており、'
                        f'固定版 `fslc` を取得できないため、**{skipped}**。{result}\n\n'
                        f'一時回避の追跡: {TRACKING_ISSUE}\n')


VERIFY_TASK = Task('FSL の検証は上流ブロックのため実行していません', 'Formal Spec (FSL): 検証を実行していません',
                   'このジョブの成功は形式仕様の検証結果ではありません。')
REPORT_TASK = Task('FSL の HTML レポートは上流ブロックのため生成していません',
                   'Formal Spec Report: レポートを生成していません',
                   'artifact `fsl-spec-reports` はアップロードしていません。')

RECOVERED = (f'上流 {UPSTREAM} のブロックが解除されています。一時回避を外して通常の検証に戻すこと'
             f'（fsl_upstream_guard.py の削除条件と {TRACKING_ISSUE} を参照）。')


def classify(status, body):
    """GitHub API の応答を上流の状態に分類する。断定できない応答は UNKNOWN にする。"""
    try:
        data = json.loads(body)
    except (TypeError, ValueError):
        return UNKNOWN
    if not isinstance(data, dict):
        return UNKNOWN
    if (status in (403, 451) and data.get('message') == BLOCKED_MESSAGE
            and isinstance(data.get('block'), dict)):
        return BLOCKED
    if (status == 200 and str(data.get('full_name', '')).lower() == UPSTREAM
            and data.get('disabled') is not True):
        return AVAILABLE
    return UNKNOWN


def fetch(url=API_URL, token=None, timeout=15):
    """(HTTP status, body) を返す。HTTP エラーも応答として返し、通信失敗は例外にする。"""
    headers = {
        'Accept': 'application/vnd.github+json',
        'X-GitHub-Api-Version': '2022-11-28',
        'User-Agent': 'fsl-upstream-guard',
    }
    if token:
        headers['Authorization'] = f'Bearer {token}'
    request = urllib.request.Request(url, headers=headers)
    try:
        with urllib.request.urlopen(request, timeout=timeout) as response:
            return response.status, response.read()
    except urllib.error.HTTPError as error:
        return error.code, error.read()


def query_upstream(fetcher, attempts=3, sleep=time.sleep):
    """一時的な失敗は再試行し、ブロック中か復活かを断定できたときだけその状態を返す。"""
    detail = 'no response'
    for attempt in range(attempts):
        if attempt:
            sleep(2 ** attempt)
        try:
            status, body = fetcher()
        except (OSError, http.client.HTTPException) as error:
            detail = f'request failed: {error}'
            continue
        state = classify(status, body)
        if state != UNKNOWN:
            return state, f'HTTP {status}'
        detail = f'HTTP {status}: {bytes(body)[:200]!r}'
    return UNKNOWN, detail


def child_env():
    env = dict(os.environ)
    env.pop(TOKEN_ENV, None)
    return env


def install_pinned_fslc():
    """固定版 fslc を既存の install.sh で取得・チェックサム検証する。"""
    result = subprocess.run(['bash', str(INSTALL_SCRIPT)], env=child_env(),
                            stdout=subprocess.PIPE, stderr=subprocess.PIPE, text=True)
    sys.stderr.write(result.stderr)
    return result.returncode == 0


def remove_failed_install(env=None):
    """install.sh と同じ規則で決まる install 先を消し、空になった tool ルートも消す。

    actions/cache は同じキーを上書きしないため、空の tool ディレクトリが保存されると上流の復活後も
    本物の fslc がキャッシュされない。tool ルートに他のファイルがあれば残す。
    """
    env = os.environ if env is None else env
    tool_root = Path(env.get('FSL_TOOL_DIR') or FSL_ROOT / '.tools')
    version = (FSL_ROOT / 'VERSION').read_text().strip()
    shutil.rmtree(tool_root / version, ignore_errors=True)
    try:
        tool_root.rmdir()
    except OSError:
        pass


def verify_formal_specs():
    return subprocess.run(['bash', str(VERIFY_SCRIPT)], env=child_env()).returncode


def generate_reports():
    """全仕様の自己完結 HTML レポートを生成する。1つでも失敗したらその終了コードを返す。"""
    for spec in sorted((FSL_ROOT / 'specs').glob('*.fsl')):
        code = subprocess.run(['bash', str(REPORT_SCRIPT), spec.stem], env=child_env()).returncode
        if code:
            return code
    return 0


def escape_command_data(message):
    """ワークフローコマンドのデータ部の規則どおりにエスケープし、改行で別コマンドを注入させない。"""
    return message.replace('%', '%25').replace('\r', '%0D').replace('\n', '%0A')


def annotate(level, message, out):
    out.write(f'::{level}::{escape_command_data(message)}\n')
    out.flush()


def append_summary(text, summary_path):
    if summary_path:
        with open(summary_path, 'a', encoding='utf-8') as summary:
            summary.write(text)


def run(query, install, verify, summary_path=None, out=sys.stdout, cleanup=remove_failed_install,
        task=VERIFY_TASK, output_path=None):
    state, detail = query()
    if state == UNKNOWN:
        annotate('error', f'上流 {UPSTREAM} の状態を判定できません（{detail}）。'
                 'ブロックを確認できないため FSL の検証・レポート生成は省略しません。', out)
        return 1
    installed = install()
    if state == AVAILABLE:
        if installed:
            annotate('error', RECOVERED, out)
        else:
            annotate('error', f'上流 {UPSTREAM} はブロックされていませんが、固定版 fslc の取得または'
                     'チェックサム検証に失敗しました。一時回避の対象外のため原因を調査してください。', out)
        return 1
    if installed:
        # 検証済みの固定版 fslc があれば、ブロック中でも通常どおり検証する。
        return verify()
    annotate('warning', f'{task.skipped}（{UPSTREAM}: {detail}）。追跡: {TRACKING_ISSUE}', out)
    cleanup()
    append_summary(task.summary, summary_path)
    # 後続ステップが省略を判別できるようにする。出力がなければ後続は通常どおり成果物を要求する。
    append_summary('skipped=true\n', output_path)
    return 0


def watch(query, summary_path=None, out=sys.stdout):
    state, detail = query()
    if state == BLOCKED:
        annotate('notice', f'上流 {UPSTREAM} は引き続きブロックされています（{detail}）。', out)
        append_summary(f'### FSL upstream\n\n`{UPSTREAM}` は引き続きブロック中です。追跡: {TRACKING_ISSUE}\n',
                       summary_path)
        return 0
    if state == AVAILABLE:
        annotate('error', RECOVERED, out)
        return 1
    annotate('error', f'上流 {UPSTREAM} の状態を判定できません（{detail}）。', out)
    return 1


def main(argv=None):
    parser = argparse.ArgumentParser(description=__doc__.splitlines()[0])
    parser.add_argument('command', choices=('run', 'report', 'watch'))
    args = parser.parse_args(argv)
    token = os.environ.get(TOKEN_ENV)

    def query():
        return query_upstream(lambda: fetch(token=token))

    summary_path = os.environ.get('GITHUB_STEP_SUMMARY')
    output_path = os.environ.get('GITHUB_OUTPUT')
    if args.command == 'run':
        return run(query, install_pinned_fslc, verify_formal_specs, summary_path, output_path=output_path)
    if args.command == 'report':
        return run(query, install_pinned_fslc, generate_reports, summary_path, task=REPORT_TASK,
                   output_path=output_path)
    return watch(query, summary_path)


if __name__ == '__main__':
    sys.exit(main())
