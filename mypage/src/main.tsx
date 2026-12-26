import { RouterProvider } from '@tanstack/react-router'
import { createRoot } from 'react-dom/client'
import { createApp } from './app'
import { withCrashPage } from './crash-page'
import { initializeRuntime } from './firebase'
import { configuredPrivacy, type TagWindow } from './ga4-loader'
import { removeStaticHome, staticHomeID } from './static-home-marker'
import './style.css'

const root = document.getElementById('root')
if (root) {
	const router = withCrashPage(
		createApp(
			initializeRuntime(),
			undefined,
			configuredPrivacy(
				import.meta.env,
				window as unknown as TagWindow,
				document,
			),
		),
	)
	// 「/」のHTMLには、JavaScriptなしで読める静的トップが#rootの外にある。
	// ルートの描画が終わった同じコミットで取り除く。#root内に置くと、
	// 描画の前にReactが中身を消して空白のフレームが挟まる。
	const staticHome = document.getElementById(staticHomeID)
	if (staticHome) {
		const stop = router.subscribe('onRendered', () => {
			stop()
			removeStaticHome(staticHome, root)
		})
	}
	createRoot(root).render(<RouterProvider router={router} />)
}
