import { Link } from '@tanstack/react-router'

// 公開ページ共通のフッター。アプリ本体（Root）と、JavaScriptなしで読める静的トップが同じ部品を使う。
// onOpenCookieはJavaScriptが動くときだけ渡される。静的HTMLでは見た目だけを同一にする。
export function PublicFooter({ onOpenCookie }: { onOpenCookie?: () => void }) {
	return (
		<footer className="site-footer public-footer">
			<Link to="/privacy">プライバシー</Link>
			<Link to="/terms">利用規約</Link>
			<button type="button" onClick={onOpenCookie}>
				Cookie設定
			</button>
			<Link to="/contact">お問い合わせ</Link>
		</footer>
	)
}
