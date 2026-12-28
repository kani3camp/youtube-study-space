import { Link } from '@tanstack/react-router'
import { ExternalLink, guideURL } from './components/links'
import { homeServiceName } from './static-home-marker'

// トップページ（/）の本文。アプリ本体と、JavaScriptなしで読める静的HTMLが同じ部品を使い、文言を二重に持たない。
// Googleのサービス確認では、公開トップにサービスの説明・YouTubeデータの用途・
// プライバシーポリシーへのリンクが必要。リンクはJavaScriptなしでも使える共有フッターにある。
// 用途の説明は、スマホで最初のボタンを押し下げないよう、ボタンの下に置く。
// 日本語を読めない審査担当者のため、末尾に英語の要約（目的・Limited Use・プライバシーポリシー）を置く。
// 実装の事実（ログインと、サポート依頼の本人確認でチャンネルを確認するだけ）と食い違う内容は書かない。
// 「投稿・編集・削除しない」はこの権限に限った言い方にする（配信のBotはライブチャットに投稿する。ポリシー第4節と同じ）。
// Limited Useの文は審査で一字一句の一致を見られるため、リンクを含めても本文が途切れない通常のリンクにする。
export function PublicHome({ liveURL }: { liveURL: string | null }) {
	return (
		<main className="main-content public-page">
			<p className="eyebrow">{homeServiceName}</p>
			<h1>自分のペースで、少しずつ。</h1>
			<p>
				オンライン作業部屋は、YouTubeライブチャットで入室・休憩・退室しながら、いっしょに作業する場所です。
			</p>
			<p>
				マイページでは、現在の作業と、今日・今週・累計・直近7日の作業時間、今月のふり返り（カレンダーと日ごとの記録）を確認できます。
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
			<p>
				ログインのとき、ご自身のYouTubeチャンネルを確認するため、読み取りだけの許可をお願いしています。
			</p>
			<section className="home-english" lang="en">
				<p>
					This is the account page for viewers of the &quot;Online Study
					Space&quot; YouTube livestream.
				</p>
				<p>
					We use the read-only YouTube scope (youtube.readonly) to confirm which
					YouTube channel is yours when you sign in (that channel is then linked
					to your study records from the livestream) and when you verify your
					identity for a support request. This permission is read-only: it is
					never used to post, edit or delete anything on your YouTube account.
				</p>
				<p>
					Online Study Space&apos;s use of information received from Google APIs
					will adhere to{' '}
					<a href="https://developers.google.com/terms/api-services-user-data-policy">
						Google API Services User Data Policy
					</a>
					, including the Limited Use requirements.
				</p>
				<p>
					<Link to="/privacy">Privacy Policy</Link>
				</p>
			</section>
		</main>
	)
}
