import { Link } from '@tanstack/react-router'
import { ExternalLink, guideURL } from './components/links'

// トップページ（/）の本文。アプリ本体と、JavaScriptなしで読める静的HTMLが同じ部品を使い、文言を二重に持たない。
// Googleのサービス確認では、公開トップにサービスの説明・YouTubeデータの用途・
// プライバシーポリシーへのリンクが必要なため、利用者に見える本文としてここに置く。
export function PublicHome({ liveURL }: { liveURL: string | null }) {
	return (
		<main className="main-content public-page">
			<p className="eyebrow">オンライン作業部屋</p>
			<h1>自分のペースで、少しずつ。</h1>
			<p>
				オンライン作業部屋は、YouTubeライブチャットで入室・休憩・退室しながら、いっしょに作業する場所です。
			</p>
			<p>
				マイページでは、現在の作業と、今日・今週・累計・直近7日の作業時間を確認できます。
			</p>
			<p>
				マイページへのログインでは、Googleの画面でYouTube Data
				APIの読み取り専用権限への同意をお願いしています。この権限は、ログインする方ご自身のYouTubeチャンネルを確認するために使います。YouTubeに動画やコメントを投稿したり、編集したり、削除したりすることはありません。
			</p>
			<p>
				取り扱う情報の詳細は、
				<Link to="/privacy">プライバシーポリシー</Link>と
				<Link to="/terms">利用規約</Link>
				をご確認ください。
			</p>
			<div className="hero-links">
				<Link className="button primary" to="/login">
					マイページへ
				</Link>
				{liveURL && (
					<ExternalLink href={liveURL}>YouTubeライブを開く</ExternalLink>
				)}
				<ExternalLink href={guideURL}>使い方・コマンド</ExternalLink>
			</div>
		</main>
	)
}
