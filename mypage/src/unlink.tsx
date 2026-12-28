import { Link } from '@tanstack/react-router'
import { useEffect, useRef, useState } from 'react'

// 連携の解除の説明・確認・実行。成功後の画面の移動は、ログアウトの状態を見る呼び出し元に任せる。
export function UnlinkSection({ unlink }: { unlink: () => Promise<void> }) {
	const [step, setStep] = useState<'idle' | 'confirming' | 'sending'>('idle')
	const [failed, setFailed] = useState(false)
	const confirmation = useRef<HTMLParagraphElement>(null)
	const opener = useRef<HTMLButtonElement>(null)
	const sending = useRef(false)
	const mounted = useRef(true)
	const returnFocus = useRef(false)
	useEffect(() => {
		mounted.current = true
		return () => {
			mounted.current = false
		}
	}, [])
	useEffect(() => {
		if (step === 'confirming') confirmation.current?.focus()
		else if (step === 'idle' && returnFocus.current) {
			returnFocus.current = false
			opener.current?.focus()
		}
	}, [step])
	const submit = async () => {
		if (sending.current) return
		sending.current = true
		setFailed(false)
		setStep('sending')
		try {
			await unlink()
		} catch {
			if (mounted.current) {
				setFailed(true)
				setStep('confirming')
			}
		} finally {
			sending.current = false
		}
	}
	return (
		<section className="unlink-section" aria-labelledby="unlink-heading">
			<h2 id="unlink-heading">連携の解除</h2>
			<p>
				YouTubeチャンネルとマイページの連携を解除し、マイページのログイン用の情報を削除します。すべての端末からログアウトします。
			</p>
			<ul>
				<li>
					作業履歴や作業時間は消えません。もう一度ログインすると、これまでどおり見られます。
				</li>
				<li>作業部屋は、これまでどおり利用できます。</li>
				<li>
					作業履歴も含めて削除したい場合は、
					<Link to="/contact">お問い合わせ</Link>からご依頼ください。
				</li>
				<li>Google側のアクセス許可は、この操作では取り消されません。</li>
			</ul>
			{step === 'idle' ? (
				<button
					ref={opener}
					className="button"
					type="button"
					onClick={() => setStep('confirming')}
				>
					連携を解除する
				</button>
			) : (
				<div className="unlink-confirmation">
					<p ref={confirmation} tabIndex={-1}>
						<strong>連携を解除しますか？</strong>
					</p>
					<p>作業履歴は消えません。</p>
					{failed && (
						<p role="alert">
							連携を解除できたか確認できませんでした。少し待ってから、もう一度お試しください。
						</p>
					)}
					<div className="unlink-actions">
						<button
							className="button primary"
							type="button"
							disabled={step === 'sending'}
							onClick={() => void submit()}
						>
							{step === 'sending' ? '解除しています…' : '解除する'}
						</button>
						<button
							className="button"
							type="button"
							disabled={step === 'sending'}
							onClick={() => {
								returnFocus.current = true
								setFailed(false)
								setStep('idle')
							}}
						>
							やめる
						</button>
					</div>
				</div>
			)}
		</section>
	)
}
