import type { ReactNode } from 'react'

// マイページ本体と公開ページ（policies / contact / app）で共有するリンク部品。
// 公開ページから features/mypage 側への逆依存を作らないため、この層に置く。

export const guideURL =
	'https://kani3camp.github.io/youtube-study-space/docs/essential'

export function ExternalLink({
	href,
	children,
	primary = false,
}: {
	href: string
	children: ReactNode
	primary?: boolean
}) {
	return (
		<a
			className={primary ? 'button primary' : 'external-link'}
			href={href}
			target="_blank"
			rel="noopener noreferrer"
		>
			{children}
			<span aria-hidden="true"> ↗</span>
			<span className="sr-only">（別タブで開く）</span>
		</a>
	)
}
