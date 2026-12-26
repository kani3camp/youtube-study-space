import type { AnyRouter } from '@tanstack/react-router'

// 画面の描画に失敗したときの案内。アプリの状態を信用できないため、
// リンクもルーターを通さず、ページを読み直して開く。エラーの内容は表示しない。
function CrashPage() {
	return (
		<main className="main-content public-page">
			<section className="card" role="alert">
				<h1>画面を表示できませんでした</h1>
				<p>
					まずは再読み込みをお試しください。直らない場合は、お問い合わせからご連絡ください。保存済みの作業記録には影響ありません。
				</p>
				<div className="hero-links">
					<button
						className="button primary"
						type="button"
						onClick={() => window.location.reload()}
					>
						再読み込み
					</button>
					<a className="button" href="/contact">
						お問い合わせ
					</a>
				</div>
			</section>
		</main>
	)
}

export function withCrashPage<T extends AnyRouter>(router: T): T {
	router.update({ ...router.options, defaultErrorComponent: CrashPage })
	return router
}
