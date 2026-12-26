"""ブラウザ(Chromium)で、英字・日本語フォントが実際に正しく描画されることと、フォントの取得に失敗したときの代替表示を確認する手動用スクリプト。

目的: フォントが読めない場合でも文字が崩れず、外部へ余計な通信もしていないことを、実際の画面で目視前に確かめる。
使われる場面: ローカルで手動実行する(手順は mypage/src/assets/fonts/README.md と docs/mypage/design/README.md)。ワークフローからは呼ばれない。
失敗したとき: 手元の確認が止まるだけで、CIには影響しない。
なくした場合: フォントのブラウザ描画の手動確認ができなくなる。ファイル自体を検査する check-fonts.py とは別だが、フォント周りの確認として役割が近い。

補足: ローカルVite(ポート18081)とChromium/Playwright、font-requirements.txt の導入が必要。`--output` で結果の保存先を指定する。
"""
import argparse
import json
from pathlib import Path

from playwright.sync_api import sync_playwright

import font_subsets as fs

parser = argparse.ArgumentParser(description=__doc__)
parser.add_argument('--output', default='/tmp/mypage-font-qa')
parser.add_argument('--chromium', default='/usr/bin/chromium')
args = parser.parse_args()
out = Path(args.output)
out.mkdir(parents=True, exist_ok=True)
base = 'http://127.0.0.1:18081/'
faces = {400: 'Regular', 500: 'Medium', 600: 'Bold', 700: 'Bold', 800: 'ExtraBold'}
# 種類ごとの確認用の文字。decomposed は「か」と結合濁点、variation は異体字セレクタ付きの「辻」。
samples = {
    'latin': 'MyPage 0123456789',
    'ja': 'オンライン作業部屋 今日 累計 読書',
    'rare': '憂鬱 薔薇 齷齪 髙﨑 𠮷野家',
    'decomposed': 'か\u3099',
    'variation': '辻\U000e0103',
}
manifest = fs.read_json('subsets.json')


def expected_files(weight):
    """確認用の文字を担当する組のファイル。結合文字は、付く相手の字の組から読む。"""
    codepoints = {ord(character) for text in samples.values() for character in text}
    return {
        fs.subset_file(weight, name)
        for name, value in manifest['unicodeRanges'].items()
        if name == fs.COMMON or codepoints & fs.parse_ranges(value)
    }


results = []

with sync_playwright() as p:
    browser = p.chromium.launch(executable_path=args.chromium, headless=True, args=['--no-sandbox'])
    for width in [320, 390, 1440]:
        for mode in ['loaded', 'font-failure']:
            context = browser.new_context(viewport={'width': width, 'height': 960}, locale='ja-JP', service_workers='block')
            page = context.new_page()
            errors, external, font_requests = [], [], []
            page.on('pageerror', lambda error: errors.append(str(error)))

            def guard(route):
                url = route.request.url
                if not url.startswith((base, 'data:')):
                    external.append(route.request.resource_type)
                    route.abort()
                elif '.woff2' in url:
                    font_requests.append(url.rsplit('/', 1)[-1])
                    if mode == 'font-failure':
                        route.abort()
                    else:
                        route.continue_()
                else:
                    route.continue_()

            page.route('**/*', guard)
            page.goto(base + 'visual.html?state=work')
            page.get_by_role('heading', name='マイページ', exact=True).wait_for()
            page.evaluate('document.fonts.ready')
            screen_requests = list(font_requests)
            page.evaluate('''(samples) => {
                const probes = document.createElement('div');
                probes.id = 'font-qa'; probes.setAttribute('aria-hidden', 'true');
                for (const weight of [400, 500, 600, 700, 800]) {
                    for (const [lang, text] of samples) {
                        const span = document.createElement('span');
                        span.id = `font-${lang}-${weight}`;
                        span.style.cssText = `font-size:24px;font-weight:${weight};display:block;`;
                        span.textContent = text; probes.append(span);
                    }
                }
                document.body.append(probes);
            }''', list(samples.items()))
            page.evaluate('document.fonts.ready')
            session = context.new_cdp_session(page)
            session.send('DOM.enable')
            session.send('CSS.enable')
            doc = session.send('DOM.getDocument')['root']['nodeId']
            probes = []
            for weight, suffix in faces.items():
                for lang in samples:
                    selector = f'#font-{lang}-{weight}'
                    node = session.send('DOM.querySelector', {'nodeId': doc, 'selector': selector})['nodeId']
                    rendered = session.send('CSS.getPlatformFontsForNode', {'nodeId': node})['fonts']
                    assert rendered and sum(font['glyphCount'] for font in rendered) > 0, (width, mode, lang, weight)
                    if mode == 'loaded':
                        assert all(font['isCustomFont'] and font['postScriptName'] == 'RoundedMplus1c-' + suffix for font in rendered), (width, lang, weight, rendered)
                    else:
                        assert all(not font['isCustomFont'] for font in rendered), (width, lang, weight, rendered)
                    probes.append({'language': lang, 'weight': weight, 'renderedFonts': rendered})
            font_faces = page.evaluate('Array.from(document.fonts).map(f => ({family:f.family,weight:f.weight,status:f.status}))')
            common = {fs.subset_file(weight, fs.COMMON) for weight in [400, 500, 700, 800]}
            expected = set().union(*(expected_files(weight) for weight in [400, 500, 700, 800]))
            assert len(font_requests) == len(set(font_requests)), (width, mode, font_requests)
            # 決まった文とよく使う字だけの画面では、よく使う文字のファイルだけを読む。
            if mode == 'loaded':
                assert set(screen_requests) <= common, (width, screen_requests)
                # 確認用の文字を足した後は、その字を担当する組だけを足して読む。
                assert set(font_requests) == expected, (width, sorted(set(font_requests) ^ expected))
            else:
                # 取得に失敗すると、結合文字を持つほかの組も試すため、余分な要求は許す。
                assert expected <= set(font_requests), (width, sorted(expected - set(font_requests)))
            requested = 'loaded' if mode == 'loaded' else 'error'
            statuses = {face['status'] for face in font_faces}
            assert requested in statuses and statuses <= {'unloaded', requested}, (mode, font_faces)
            page.evaluate('document.querySelector("#font-qa").remove()')
            assert not page.evaluate('document.documentElement.scrollWidth > innerWidth'), (width, mode, 'overflow')
            assert not errors and not external, (width, mode, errors, external)
            avatar = page.get_by_role('button', name='アカウントを開く')
            avatar.click()
            page.get_by_role('button', name='ログアウト', exact=True).wait_for()
            page.keyboard.press('Escape')
            assert avatar.evaluate('(el) => el === document.activeElement')
            page.screenshot(path=str(out / f'{mode}-{width}.png'), full_page=True)
            results.append({'width': width, 'mode': mode, 'faces': font_faces, 'probes': probes, 'screenFontRequests': screen_requests, 'fontRequests': font_requests, 'pageErrors': errors, 'externalRequests': external})
            context.close()
    browser.close()

(out / 'report.json').write_text(json.dumps(results, ensure_ascii=False, indent=2))
print('PASS: real Latin/Japanese/rare kanji Regular/Medium/Bold/ExtraBold, 320/390/1440, offline load/failure, overflow and account keyboard access.')
