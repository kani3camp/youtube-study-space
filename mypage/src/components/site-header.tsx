import type { ReactNode } from 'react'

type IconName =
	'refresh' | 'info' | 'calendar' | 'history' | 'clock' | 'logout' | 'settings'

export function Icon({ name }: { name: IconName }) {
	const paths: Record<IconName, ReactNode> = {
		refresh: (
			<>
				<path d="M20 4v5h-5M4 20v-5h5" />
				<path d="M6 7a7 7 0 0 1 12-1l2 3M4 15l2 3a7 7 0 0 0 12-1" />
			</>
		),
		info: (
			<>
				<circle cx="12" cy="12" r="9" />
				<path d="M12 11v6M12 7v1" />
			</>
		),
		calendar: (
			<>
				<rect x="3" y="5" width="18" height="16" rx="3" />
				<path d="M7 3v4M17 3v4M3 11h18" />
			</>
		),
		history: (
			<>
				<path d="M3 4v5h5M3 9a9 9 0 1 1 0 7" />
				<path d="M12 7v5l3 2" />
			</>
		),
		clock: (
			<>
				<circle cx="12" cy="12" r="9" />
				<path d="M12 6v6l4 2" />
			</>
		),
		logout: (
			<>
				<path d="M9 4H5v16h4M9 12h12M17 8l4 4-4 4" />
			</>
		),
		settings: (
			<>
				<circle cx="12" cy="12" r="3" />
				<path d="M9.7 5L10.55 2.5 13.45 2.5 14.3 5A7.37 7.37 0 0 1 16.91 6.51L19.5 5.99 20.95 8.51 19.21 10.49A7.37 7.37 0 0 1 19.21 13.51L20.95 15.49 19.5 18.01 16.91 17.49A7.37 7.37 0 0 1 14.3 19L13.45 21.5 10.55 21.5 9.7 19A7.37 7.37 0 0 1 7.09 17.49L4.5 18.01 3.05 15.49 4.79 13.51A7.37 7.37 0 0 1 4.79 10.49L3.05 8.51 4.5 5.99 7.09 6.51A7.37 7.37 0 0 1 9.7 5Z" />
			</>
		),
	}
	return (
		<svg
			className="ui-icon"
			viewBox="0 0 24 24"
			fill="none"
			stroke="currentColor"
			strokeWidth="1.7"
			strokeLinecap="round"
			strokeLinejoin="round"
			aria-hidden="true"
		>
			{paths[name]}
		</svg>
	)
}

// プライバシーポリシーと利用規約のページから、マイページへの入口を出すかどうか。
// これらのページはライブ配信の概要欄から開かれる。マイページを配信で告知する Phase 1 までは、
// ヘッダーにトップ（「マイページへ」がある）へのリンクと「マイページ」の表示を出さない。
// ページの判定はルーターのルート（/privacy と /terms。大文字小文字を区別しない）に合わせる（app.tsx）。
// 削除条件: Phase 1 でマイページを告知するときに true にし、その後この定数と serviceOnly の分岐を消してよい。
// true にするときは、入口がないことを確かめるテスト（policies.test.tsx の静的 HTML と、
// app.test.tsx のログイン画面から開く場合・大文字のパス）も、入口があることを確かめる形に直す。
export const POLICY_PAGES_SHOW_MYPAGE_ENTRY = false

// YouTubeチャンネルのアイコン（「！」と目を閉じた雲）と同じ絵柄。public/favicon.pngも同じ形で、変えるときはそろえる。
function BrandMark() {
	return (
		<svg className="brand-mark" viewBox="0 0 800 800" aria-hidden="true">
			<rect width="800" height="800" fill="#8f53cb" />
			<g fill="#fff">
				<path d="M95 194h100l-12 259h-76z" />
				<circle cx="144" cy="560" r="54" />
				<rect x="232" y="352" width="550" height="214" rx="107" />
				<circle cx="547" cy="343" r="128" />
				<circle cx="391" cy="333" r="64" />
			</g>
			<g fill="none" stroke="#5a504b" strokeWidth="20" strokeLinecap="round">
				<path d="M303 415q67 30 134 0" />
				<path d="M538 415q67 30 134 0" />
			</g>
		</svg>
	)
}

export function SiteHeader({
	main = false,
	serviceOnly = false,
	children,
}: {
	// マイページ本体。ページ名は見出しとして読み上げだけに残す。
	main?: boolean
	// サービス名だけを出し、トップへのリンクと「マイページ」の表示を出さない。
	serviceOnly?: boolean
	children?: ReactNode
}) {
	if (serviceOnly)
		return (
			<header className="site-header">
				<div className="brand-lockup">
					<BrandMark />
					<div>
						<p className="brand-name">オンライン作業部屋</p>
					</div>
				</div>
				{children && <div className="header-actions">{children}</div>}
			</header>
		)
	return (
		<header className="site-header">
			<a
				className="brand-lockup"
				href="/"
				// 音声操作で見えている文字（ロゴの文言）を呼べるよう、表示と同じ並びを名前の先頭に含める。
				aria-label="オンライン作業部屋 マイページ トップへ"
			>
				<BrandMark />
				<div>
					<p className="brand-name">オンライン作業部屋</p>
					{main ? (
						<h1 className="sr-only">マイページ</h1>
					) : (
						<p className="brand-page">マイページ</p>
					)}
				</div>
			</a>
			{children && <div className="header-actions">{children}</div>}
		</header>
	)
}
