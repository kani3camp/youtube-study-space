import { Link } from '@tanstack/react-router'

// 公開ページ共通のフッター。アプリ本体（Root）と、JavaScriptなしで読める静的トップが同じ部品を使う。
// onOpenCookieはJavaScriptが動くときだけ渡される。静的HTMLではCookie設定を開けないので、
// ボタンは無効にして、押せるのに反応しない状態を作らない。位置と大きさは変わらない。
export function PublicFooter({ onOpenCookie }: { onOpenCookie?: () => void }) {
	return (
		<footer className="site-footer public-footer">
			<Link to="/privacy">プライバシー</Link>
			<Link to="/terms">利用規約</Link>
			<button type="button" onClick={onOpenCookie} disabled={!onOpenCookie}>
				Cookie設定
			</button>
			<Link to="/contact">お問い合わせ</Link>
		</footer>
	)
}
