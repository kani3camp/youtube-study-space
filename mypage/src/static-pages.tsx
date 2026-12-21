import {
	createMemoryHistory,
	createRootRoute,
	createRouter,
	RouterContextProvider,
} from '@tanstack/react-router'
import type { ReactNode } from 'react'
import { renderToStaticMarkup } from 'react-dom/server'
import { PublicFooter } from './components/public-footer'
import {
	POLICY_PAGES_SHOW_MYPAGE_ENTRY,
	SiteHeader,
} from './components/site-header'
import { PublicHome } from './home'
import { PrivacyPolicy, TermsOfUse } from './policies'
import { liveURLForProject } from './youtube-channel'

// JavaScriptなしで読める公開ページ。アプリ本体（app.tsx）の公開ページと同じ部品を描画する。
function renderPublicPage(page: ReactNode) {
	const router = createRouter({
		routeTree: createRootRoute(),
		history: createMemoryHistory(),
	})
	return renderToStaticMarkup(
		<RouterContextProvider router={router}>{page}</RouterContextProvider>,
	)
}

export function renderStaticPolicies() {
	return [
		{
			filename: 'privacy.html',
			title: 'プライバシーポリシー',
			Policy: PrivacyPolicy,
		},
		{ filename: 'terms.html', title: '利用規約', Policy: TermsOfUse },
	].map(({ filename, title, Policy }) => ({
		filename,
		title,
		body: renderPublicPage(
			<div className="app-shell public-shell">
				<SiteHeader serviceOnly={!POLICY_PAGES_SHOW_MYPAGE_ENTRY} />
				<Policy />
			</div>,
		),
	}))
}

// トップ（/）だけに配信する静的HTML。アプリ本体のルート（Root）が公開ページに付ける
// ヘッダーとフッターも含め、JavaScriptが動いた後の見た目と同じ構成にする。
export function renderStaticHome() {
	return renderPublicPage(
		<div className="app-shell public-shell">
			<SiteHeader />
			<PublicHome
				liveURL={liveURLForProject(import.meta.env.VITE_FIREBASE_PROJECT_ID)}
			/>
			<PublicFooter />
		</div>,
	)
}
