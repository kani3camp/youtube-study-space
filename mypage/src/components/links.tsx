import type { ReactNode } from 'react'

// マイページ本体と公開ページ（policies / contact / app）で共有するリンク部品。
// 公開ページから features/mypage 側への逆依存を作らないため、この層に置く。

export const guideURL =
	'https://kani3camp.github.io/youtube-study-space/docs/essential'

// 画面では「使い方」と短く出し、読み上げはほかのページの「使い方・コマンド」とそろえる。
export function GuideLink() {
	return (
		<ExternalLink href={guideURL}>
			使い方<span className="sr-only">・コマンド</span>
		</ExternalLink>
	)
}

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
