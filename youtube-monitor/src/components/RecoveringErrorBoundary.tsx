import { Component, type ReactNode } from 'react'

/**
 * 最初の例外から描き直すまでの時間。例外が続くたびに2倍に延ばし、描き直してから
 * 最長の間隔より長く描けていたら、最初の間隔に戻す。
 */
export const RENDER_RETRY_BASE_DELAY_MS = 5_000
export const RENDER_RETRY_MAX_DELAY_MS = 60_000

type RecoveringErrorBoundaryProps = {
	/** ログに出す、囲んだ部分の名前 */
	name: string
	/** 描けない間の表示。省略すると何も出さない。 */
	fallback?: ReactNode
	children: ReactNode
}

type RecoveringErrorBoundaryState = {
	hasError: boolean
}

/**
 * 描画中の例外を囲んだ部分だけにとどめ、間隔を空けて描き直す。
 * 受け止めない例外は Next.js が画面全体をエラー画面に替え、開き直すまで残る。
 */
class RecoveringErrorBoundary extends Component<
	RecoveringErrorBoundaryProps,
	RecoveringErrorBoundaryState
> {
	state: RecoveringErrorBoundaryState = { hasError: false }
	private numErrors = 0
	/** 最後に描き直した時刻（performance.now()） */
	private retriedAt = 0
	private retryTimeoutId: number | undefined

	static getDerivedStateFromError(): RecoveringErrorBoundaryState {
		return { hasError: true }
	}

	componentDidCatch(error: unknown): void {
		console.error(`failed to render ${this.props.name}`, error)
		if (performance.now() - this.retriedAt > RENDER_RETRY_MAX_DELAY_MS) {
			this.numErrors = 0
		}
		const delay = Math.min(
			RENDER_RETRY_BASE_DELAY_MS * 2 ** this.numErrors,
			RENDER_RETRY_MAX_DELAY_MS,
		)
		this.numErrors += 1
		window.clearTimeout(this.retryTimeoutId)
		this.retryTimeoutId = window.setTimeout(() => {
			this.retriedAt = performance.now()
			this.setState({ hasError: false })
		}, delay)
	}

	componentWillUnmount(): void {
		window.clearTimeout(this.retryTimeoutId)
	}

	render(): ReactNode {
		return this.state.hasError
			? (this.props.fallback ?? null)
			: this.props.children
	}
}

export default RecoveringErrorBoundary
