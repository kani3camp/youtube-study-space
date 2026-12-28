"""ブラウザで公開ページを移動し、キーボード操作での見出しへのフォーカスとTab順を確かめる手動用スクリプト。

目的: ページ移動後にキーボード利用者の位置が失われる、Tab順が乱れる、戻る・進むで状態が崩れる、といったアクセシビリティの退行を見逃さない。
使われる場面: ローカルで手動実行する(docs/mypage/design/README.md に手順)。ワークフローからは呼ばれない。
失敗したとき: 手元の確認が止まるだけで、CIには影響しない。
なくした場合: ルート移動時のフォーカス動作を機械的に確認する手段がなくなる。CIには組み込まれていない。

補足: ローカルVite(ポート18081)とChromium/Playwrightが必要。
"""
import argparse
import json

from playwright.sync_api import expect, sync_playwright

parser = argparse.ArgumentParser(description=__doc__)
parser.add_argument('--chromium', default='/usr/bin/chromium')
args = parser.parse_args()
base = 'http://127.0.0.1:18081'
results = []


def check_heading(page, path, title, scroll_y=0):
    expect(page).to_have_url(base + path)
    heading = page.locator('main').get_by_role('heading', level=1, name=title)
    expect(heading).to_be_focused()
    # リンクでの移動は先頭から始まる。戻る・進むでは、ブラウザが離れたときの位置へ戻す（反映が遅れることがあるので待つ）。
    page.wait_for_function('expected => Math.abs(scrollY - expected) <= 1', arg=scroll_y, timeout=5000)


with sync_playwright() as p:
    browser = p.chromium.launch(executable_path=args.chromium, headless=True)
    for width, height in [(1180, 757), (390, 844)]:
        context = browser.new_context(viewport={'width': width, 'height': height}, service_workers='block')
        page = context.new_page()
        errors, external = [], []
        page.on('pageerror', lambda error: errors.append(str(error)))

        def guard(route):
            if route.request.url.startswith(base + '/'):
                route.continue_()
            else:
                external.append(route.request.resource_type)
                route.abort()

        page.route('**/*', guard)
        page.goto(base + '/contact')
        expect(page.locator('main h1')).to_be_visible()
        # 初回表示では利用者のフォーカスを奪わない。
        expect(page.locator('body')).to_be_focused()
        for path, title, label in [
            ('/privacy', 'プライバシーポリシー', 'プライバシー'),
            ('/terms', '利用規約', '利用規約'),
            ('/contact', 'お問い合わせ', 'お問い合わせ'),
        ]:
            link = page.locator('footer').get_by_role('link', name=label, exact=True)
            link.focus()
            left_at = page.evaluate('scrollY')
            page.keyboard.press('Enter')
            check_heading(page, path, title)
            page.keyboard.press('Tab')
            # 見出しから始まるので、見出しより前のリンク（お問い合わせの「トップへ戻る」）は次のTabの行き先にならない。
            next_link = page.locator('main h1').locator('xpath=following::a[@href][ancestor::main][1]')
            expect(next_link).to_be_focused()
            results.append({'width': width, 'path': path, 'tabScrollY': page.evaluate('scrollY'), 'tabTargetInMain': True})

        # left_at は最後の移動（利用規約 → お問い合わせ）で離れた位置。どちらも先頭のままでは復元を確かめられない。
        page.evaluate('scrollTo(0, 200)')
        contact_left_at = page.evaluate('scrollY')
        assert left_at > 1 and contact_left_at > 1, ('pages must be scrolled before leaving', left_at, contact_left_at)
        page.go_back()
        check_heading(page, '/terms', '利用規約', left_at)
        page.go_forward()
        check_heading(page, '/contact', 'お問い合わせ', contact_left_at)

        # 同一ルートのクエリ（search）変更やダイアログの開閉で、本文へフォーカスを奪い返さない。
        cookie = page.get_by_role('button', name='Cookie設定', exact=True)
        cookie.focus()
        page.evaluate("history.pushState({}, '', '/contact?supportError=oauth_failed')")
        expect(page.locator('main [role="alert"]')).to_be_visible()
        expect(cookie).to_be_focused()
        page.evaluate("history.pushState({}, '', '/contact?supportError=oauth_failed#details')")
        expect(page).to_have_url(base + '/contact?supportError=oauth_failed#details')
        expect(cookie).to_be_focused()
        page.keyboard.press('Enter')
        expect(page.get_by_role('dialog', name='Cookie設定')).to_be_visible()
        page.keyboard.press('Escape')
        expect(cookie).to_be_focused()
        expect(page.get_by_role('dialog')).to_have_count(0)
        assert not errors and not external, (errors, external)
        context.close()
    browser.close()

print(json.dumps(results, ensure_ascii=False, indent=2))
print('PASS: footer keyboard navigation, main-content Tab order, back/forward, initial focus and Cookie dialog return (desktop/mobile; external requests=0).')
