import { useEffect, useState } from 'react'

// チャンネル確認画面（app.tsx）とマイページ本体（features/mypage/view.tsx）で
// 共有するアバター表示。公開画面から features/mypage 側への逆依存を作らないため、
// この層に置く。
export function AccountAvatar({ url }: { url: string | null }) {
	const [imageFailed, setImageFailed] = useState(false)
	useEffect(() => setImageFailed(!url), [url])
	if (url?.startsWith('https://') && !imageFailed)
		return (
			<img
				src={url}
				alt=""
				referrerPolicy="no-referrer"
				onError={() => setImageFailed(true)}
			/>
		)
	return (
		<svg
			viewBox="0 0 24 24"
			fill="none"
			stroke="currentColor"
			strokeWidth="1.6"
			aria-hidden="true"
		>
			<circle cx="12" cy="8" r="3.5" />
			<path d="M5 21v-2a7 7 0 0 1 14 0v2" />
		</svg>
	)
}
