import {
	createMemoryHistory,
	createRootRoute,
	createRouter,
	RouterContextProvider,
} from '@tanstack/react-router'
import type { ReactNode } from 'react'
import { renderToStaticMarkup } from 'react-dom/server'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { createApp } from './app'
import { PrivacyPolicy, PublicPolicyContact, TermsOfUse } from './policies'
import { OPERATOR_NAME, type PublicPolicyConfig } from './public-policy-config'
import { BrowserRuntime } from './runtime'
import { renderStaticPolicies } from './static-pages'

beforeEach(() => vi.stubEnv('VITE_FIREBASE_PROJECT_ID', undefined))
afterEach(() => vi.unstubAllEnvs())

function markup(children: ReactNode) {
	const router = createRouter({
		routeTree: createRootRoute(),
		history: createMemoryHistory(),
	})
	return renderToStaticMarkup(
		<RouterContextProvider router={router}>{children}</RouterContextProvider>,
	)
}
// 施行日とお問い合わせ先が未設定の状態。
const unset: PublicPolicyConfig = { operatorName: OPERATOR_NAME }
const publicValues: PublicPolicyConfig = {
	operatorName: 'Synthetic Service & "Friends"',
	contactURL: 'https://contact.example.invalid/form',
	effectiveDate: '2026-10-07',
	privacyRevisedDate: '2026-12-01',
}

describe('public policy rendering', () => {
	it.each([
		['/privacy_policy', false],
		['/privacy_policy', true],
		[
			'/privacy_policy?next=https://example.invalid&code=synthetic#synthetic',
			false,
		],
		[
			'/privacy_policy?next=https://example.invalid&code=synthetic#synthetic',
			true,
		],
	] as const)(
		'replaces the published OAuth policy URL %s with the public privacy route (maintenance=%s)',
		async (entry, maintenance) => {
			const request = vi.fn<typeof fetch>()
			const runtime = new BrowserRuntime(
				null,
				{ privacy: 'synthetic-v1', terms: 'synthetic-v1' },
				request,
				'LOGIN_UNAVAILABLE',
			)
			if (maintenance) runtime.maintenance.markActive()
			const history = createMemoryHistory({ initialEntries: ['/', entry] })
			const router = createApp(runtime, history)
			router.update({ isServer: false, origin: 'https://example.invalid' })
			await router.load()
			expect(router.state.location.href).toBe('/privacy')
			expect(history.length).toBe(2)
			expect(router.state.matches.at(-1)?.routeId).toBe('/privacy')
			const Policy = router.routesById['/privacy'].options.component
			if (!Policy) throw new Error('Privacy route missing')
			expect(markup(<Policy />)).toContain('<h1>プライバシーポリシー</h1>')
			expect(request).not.toHaveBeenCalled()
		},
	)
	it.each(['/privacy', '/terms', '/contact'])(
		'keeps the canonical public policy route available without login: %s',
		async (entry) => {
			const request = vi.fn<typeof fetch>()
			const runtime = new BrowserRuntime(
				null,
				{ privacy: 'synthetic-v1', terms: 'synthetic-v1' },
				request,
				'LOGIN_UNAVAILABLE',
			)
			const router = createApp(
				runtime,
				createMemoryHistory({ initialEntries: [entry] }),
			)
			await router.load()
			expect(router.state.location.href).toBe(entry)
			expect(router.state.matches.at(-1)?.routeId).toBe(entry)
			expect(request).not.toHaveBeenCalled()
		},
	)
	it('renders the complete policy documents and their links in static HTML', () => {
		vi.stubEnv('VITE_FIREBASE_PROJECT_ID', 'test-youtube-study-space')
		const [privacy, terms] = renderStaticPolicies()
		expect(privacy).toMatchObject({
			filename: 'privacy.html',
			title: 'プライバシーポリシー',
		})
		expect(terms).toMatchObject({ filename: 'terms.html', title: '利用規約' })
		expect(privacy.body).toContain(markup(<PrivacyPolicy />))
		expect(privacy.body).toContain('オンライン作業部屋（Online Study Space')
		const deletion = privacy.body
			.split('<h2 id="data-deletion">')[1]
			?.split('<h2')[0]
		expect(deletion).toContain(
			'href="#contact">第16節のお問い合わせフォーム</a>',
		)
		expect(deletion).not.toContain('href="/contact"')
		expect(privacy.body).toContain(
			'<h2 id="contact">第16節 運営者・お問い合わせ</h2>',
		)
		expect(terms.body).toContain(markup(<TermsOfUse />))
		for (const { body } of [privacy, terms]) {
			expect(body).toContain('href="/contact"')
			expect(body).not.toContain('<script')
			// 概要欄から開かれるため、Phase 1 まではヘッダーにマイページへの入口を出さない。
			const header = body.split('</header>')[0]
			expect(header).toContain('オンライン作業部屋')
			expect(header).not.toContain('<a')
			expect(header).not.toContain('マイページ')
		}
	})
	it('keeps unknown public paths as not found', async () => {
		const runtime = new BrowserRuntime(
			null,
			{ privacy: 'synthetic-v1', terms: 'synthetic-v1' },
			vi.fn<typeof fetch>(),
			'LOGIN_UNAVAILABLE',
		)
		const router = createApp(
			runtime,
			createMemoryHistory({ initialEntries: ['/unknown-policy'] }),
		)
		await router.load()
		expect(router.state.location.href).toBe('/unknown-policy')
		expect(router.state.matches.some((match) => match._notFound)).toBe(true)
	})
	it('shows public policy text without release notes or unconfigured values', () => {
		const privacy = markup(<PrivacyPolicy config={unset} />)
		const terms = markup(<TermsOfUse config={unset} />)
		for (const html of [privacy, terms]) {
			expect(html).not.toMatch(/公開前|公開承認済み|要確定|遅滞なく|非公開検証/)
			expect(html).not.toContain('施行日')
			expect(html).not.toContain('最終改定日')
			expect(html).not.toContain('<time')
		}
		expect(privacy.match(/<h2(?: id="[^"]+")?>第[0-9]+節/g)).toHaveLength(17)
		expect(terms.match(/<h2>/g)).toHaveLength(18)
		expect(terms).toContain(
			'本規約は日本法に準拠し、日本法に従って解釈されます。',
		)
		expect(terms).not.toContain('専属的合意管轄裁判所')
		expect(terms).toContain('訴訟の管轄裁判所は、法令の定めに従います。')
		expect(terms).toContain('故意または重過失')
		expect(terms).toContain('当事者間の合意に優先して適用される法令')
		expect(terms).toContain('その規定が本規約に優先します。')
		expect(terms).toContain('href="/privacy"')
		expect(terms).not.toContain('app.notion.com')
	})
	it('preserves receipt-based deletion, purpose-bound proof and metadata retention distinctions', () => {
		const html = markup(<PrivacyPolicy config={unset} />)
		expect(html).toContain('遅くとも受付から7日以内に削除します。')
		expect(html).toContain('この期限は依頼の受付時点から数えます。')
		expect(html).toContain(
			'通常のログインとは別にGoogle（YouTube）の認証手続きを行っていただきます。',
		)
		expect(html).toContain(
			'認証操作だけでデータの削除やすべてのログイン状態の解除が実行されることはありません。',
		)
		expect(html).toContain('取得から30日以内に更新または削除します。')
		expect(html).toContain(
			'利用のないチャンネルについても、期限内の削除の対象とします。',
		)
		expect(html).toContain('マイページでのログイン状態がすぐには終了しない場合')
		expect(html).toContain(
			'保存データ全体の削除をご希望の場合は、<a href="#data-deletion">第12節</a>の方法でご依頼ください。',
		)
	})
	it('shows the approved purpose of counting work names by kind for internal improvement', () => {
		const html = markup(<PrivacyPolicy config={unset} />)
		const purposes = html.split('<h2>第3節')[1]?.split('<h2>第4節')[0]
		expect(purposes).toContain(
			'<li>利用者が入力した作業名をもとに、作業の種類ごとの件数を時間帯別に集計し、特定の利用者を識別できない形で、運営内部で本サービスの改善に使うため</li>',
		)
	})
	it('shows the approved purpose of turning usage records into statistics for improvement and operation', () => {
		const html = markup(<PrivacyPolicy config={unset} />)
		const purposes = html.split('<h2>第3節')[1]?.split('<h2>第4節')[0]
		expect(purposes).toContain(
			'<li>入室・退室の時刻や作業時間などの本サービスの利用記録を、特定の利用者を識別できない統計に加工して、本サービスの改善や運営の判断に使うため</li>',
		)
	})
	it('applies to everyone who posts in the live chat or supports the channel, not only command users', () => {
		const html = markup(<PrivacyPolicy config={unset} />)
		const about = html.split('<h2>第1節')[1]?.split('<h2>第2節')[0]
		expect(about).toContain(
			'このポリシーは、マイページを利用する方だけでなく、本サービスのYouTubeのライブ配信のチャットに投稿する方（本サービスのコマンドを使わない方を含みます）や、メンバーシップへの加入・スーパーチャットなどの支援を行う方にも適用されます。',
		)
	})
	it('discloses that the member list in YouTube Studio is used only for totals and deleted afterwards', () => {
		const html = markup(<PrivacyPolicy config={unset} />)
		const records = html
			.split('<h3>2.2 本サービスの利用記録</h3>')[1]
			?.split('<h3>')[0]
		expect(records).toContain(
			'<li>YouTube Studioで運営者が確認できる、メンバーシップの会員の情報（加入の時期など）。人数の合計を出すために書き出して使い、集計後に削除します</li>',
		)
		const purposes = html.split('<h2>第3節')[1]?.split('<h2>第4節')[0]
		expect(purposes).toContain(
			'<li>メンバーシップを続けている方の人数や割合を、特定の利用者を識別できない形で集計し、運営の判断に使うため</li>',
		)
	})
	it('discloses moderation notifications to an external chat service, their retention and deletion', () => {
		const html = markup(<PrivacyPolicy config={unset} />)
		const notifications = html
			.split(
				'<h3 id="operator-notifications">運営者・モデレーターへの通知</h3>',
			)[1]
			?.split('<h2>第9節')[0]
		expect(notifications).toContain(
			'米国の事業者が提供する外部のチャットサービスを使って',
		)
		// 宛先ごとの通知の項目は docs/privacy/bot-discord-notification-inventory.md の棚卸しに合わせる。
		const [toModerators, toOperator] = (
			notifications?.split('<p>運営者向けの通知</p>') ?? []
		).map((part) => part.split('<p>モデレーター向けの通知</p>').at(-1) ?? '')
		expect(toModerators).toContain(
			'<li>発言の本文またはチャンネルの表示名が、あらかじめ定めたルールに該当したとき（投稿者をブロックした場合と、確認のために知らせる場合）：該当したルール、チャンネルの表示名、チャンネルID（チャンネルのURL）、発言の本文、日時</li>',
		)
		// モデレーター向けの !report の写しには、チャンネルIDを入れない。
		expect(toModerators).toContain(
			'<li>運営者への連絡のコマンド（「!report」）が使われたとき：チャンネルの表示名、連絡の本文</li>',
		)
		// !kick・!block は休憩を除いた作業時間、!check は経過時間と残り時間を送る。
		expect(toModerators).toContain(
			'（「!kick」「!block」。メンバー席を含みます）：操作した人の表示名、席番号、チャンネルの表示名、チャンネルID（チャンネルのURL）、作業名、その入室での作業時間（休憩を除きます）</li>',
		)
		expect(toModerators).toContain(
			'（「!check」。メンバー席を含みます）：操作した人の表示名、席番号、チャンネルの表示名、チャンネルID（チャンネルのURL）、作業名、入室からの経過時間、自動で退室するまでの残り時間</li>',
		)
		expect(toOperator).toContain(
			'<li>運営者への連絡のコマンド（「!report」）が使われたとき：チャンネルの表示名、チャンネルID、連絡の本文</li>',
		)
		expect(toOperator).toContain(
			'<li>同じ利用者がコマンドを送り続け、上限を超えて受け付けなかったコマンドが一定の回数に達したとき：チャンネルID（チャンネルのURL）、コマンドの区分。発言の本文と表示名は送りません</li>',
		)
		expect(toOperator).toContain(
			'YouTubeから受け取った支援の情報の全体（種類、日時、金額、メッセージID、チャンネルの表示名、チャンネルID（チャンネルのURL）、プロフィール画像のURL、コメントなど）',
		)
		// エラーの通知と検算の通知は、送る条件と項目が違うので別の項目にする。
		expect(toOperator).toContain(
			'<li>処理中にエラーが起きたとき：エラーの内容（外部サービスから返された応答の詳細を含む場合があります）。エラーの内容に対象の利用者のチャンネルIDが含まれる場合は、それも送ります</li>',
		)
		expect(toOperator).toContain(
			'<li>退室時の作業時間の検算で、決めた差を超える食い違いがあったとき：対象の利用者のチャンネルID、席番号、作業時間の秒数</li>',
		)
		expect(toOperator).toContain(
			'<li>ライブチャットへの返信に失敗したとき：返信の種類（「!in」など）、返信の文字数、エラーの要約（種類など）。失敗が続く場合は、続いている時間、連続した件数、始まった時刻、その間に出たエラーの種類も送ります。返信の本文、表示名、作業名は送りません</li>',
		)
		expect(toOperator).toContain(
			'<li>モデレーターへの連絡の転送に失敗したとき：モデレーター向けの通知の文字数とエラーの要約（種類など）。連絡の本文と表示名は送りません</li>',
		)
		const usage = html
			.split('<h3>2.2 本サービスの利用記録</h3>')[1]
			?.split('<h3>')[0]
		expect(usage).toContain(
			'支援の情報（金額、コメントなど）。運営者への通知に使います（<a href="#operator-notifications">第8節</a>）',
		)
		const services = html.split('<h2>第9節')[1]?.split('<h2>第10節')[0]
		expect(services).toContain(
			'<li>運営者・モデレーターへの通知に使うチャットサービス</li>',
		)
		const retention = html.split('<h2>第10節')[1]?.split('<h2>第11節')[0]
		expect(retention).toContain(
			'は、外部のチャットサービス上に保存されます。チャンネルの表示名、チャンネルID、発言の本文など、YouTubeから取得した情報を含む通知は、運営者が取得から30日以内に削除します。',
		)
		const deletion = html
			.split('第12節 保存データの削除')[1]
			?.split('<h2>第13節')[0]
		expect(deletion).toContain(
			'バックアップなどの複製や、運営者・モデレーターへの通知も削除対象として確認します。',
		)
	})
	it('names the United States for foreign providers and offers the legally required information on request', () => {
		const html = markup(<PrivacyPolicy config={unset} />)
		const sending = html
			.split('<h3 id="ai-processing">AIサービスへの送信</h3>')[1]
			?.split('<h3 id="operator-notifications">')[0]
		expect(sending).toContain(
			'OpenAIは米国の事業者です。送信した情報は米国で取り扱われる場合があります。この送信は、個人情報の保護に関する法律に定める外国にある第三者への提供（取り扱いを委託する場合を含みます）に当たる場合があります。',
		)
		expect(sending).toContain('法令で定める情報は、ご請求に応じて提供します。')
		const notifications = html
			.split('<h3 id="operator-notifications">')[1]
			?.split('<h2>第9節')[0]
		expect(notifications).toContain(
			'通知は米国で取り扱われる場合があります。この送信は、個人情報の保護に関する法律に定める外国にある第三者への提供（取り扱いを委託する場合を含みます）に当たる場合があります。提供する事業者の名前、その事業者が講じている個人情報の保護のための措置、米国の個人情報の保護に関する制度など、法令で定める情報は、ご請求に応じて提供します。ご請求は',
		)
		const purposes = html.split('<h2>第3節')[1]?.split('<h2>第4節')[0]
		expect(purposes).toContain(
			'<li>メンバーシップへの加入やスーパーチャットなどの支援を確認するため</li>',
		)
		const safeguards = html.split('<h2>第14節')[1]?.split('<h2')[0]
		expect(safeguards).toContain(
			'国外で情報を取り扱う場合の安全管理（外的環境の把握）：',
		)
		expect(safeguards).toContain(
			'米国の個人情報の保護に関する制度を把握したうえで、安全管理のための措置を講じます。',
		)
	})
	it('declares adherence to the Google API Limited Use requirements with a link', () => {
		const html = markup(<PrivacyPolicy />)
		expect(html).toContain(
			'Google APIから受け取った情報は、Limited Use（利用の制限）の要件を含む',
		)
		expect(html).toContain(
			'href="https://developers.google.com/terms/api-services-user-data-policy"',
		)
	})
	it('explains how to request action after a Google disconnect', () => {
		const html = markup(<PrivacyPolicy config={unset} />)
		expect(html).toContain(
			'連携解除後のログイン状態の解除や保存データの削除をご希望の場合は、<a href="#contact">第16節のお問い合わせフォーム</a>へご連絡ください。',
		)
		expect(html).toContain(
			'チャンネルIDと作業履歴は、Google連携の解除だけでは削除されません。',
		)
		expect(html).toContain(
			'マイページのアカウント情報とチャンネルとの関連付けを削除',
		)
	})
	it('uses one wording for channel association and links every privacy request to the shared contact form', () => {
		const privacy = markup(<PrivacyPolicy config={unset} />)
		const terms = markup(<TermsOfUse config={unset} />)
		for (const html of [privacy, terms]) expect(html).not.toMatch(/ひも付/)
		expect(terms).toContain('同じチャンネルIDに関連付けられたまま')
		expect(privacy).toContain(
			'問題がある場合は、<a href="#contact">第16節のお問い合わせフォーム</a>へご連絡ください。',
		)
		expect(privacy).not.toContain('問い合わせ窓口へご連絡ください。')
	})
	it('names the public operator in the privacy contact section', () => {
		const html = markup(<PrivacyPolicy config={unset} />)
		expect(html).toContain('<h2 id="contact">第16節 運営者・お問い合わせ</h2>')
		expect(html).toContain('運営者の公開表記：らいど開発')
	})
	it('explains fresh YouTube authorization and individual guidance in the privacy policy', () => {
		const Policy = PrivacyPolicy
		const html = markup(<Policy config={unset} />)
		expect(html).toContain(
			'通常のログインとは別にGoogle（YouTube）の認証手続きを行っていただきます。',
		)
		expect(html).toContain(
			'認証操作だけでデータの削除やすべてのログイン状態の解除が実行されることはありません。',
		)
		expect(html).toContain(
			'Google連携を解除済みなどでログインや本人確認を利用できない場合も',
		)
		expect(html).toContain('個別の確認方法をご案内します。')
		expect(html).toMatch(
			/マイページへのログイン[もは][^。]*条件ではありません。/,
		)
	})
	it('links the terms to request guidance and explains public chat', () => {
		const html = markup(<TermsOfUse config={unset} />)
		expect(html).toContain(
			'YouTubeのライブチャットに入力した内容は他の視聴者にも公開されます。',
		)
		expect(html).toContain('href="/contact">お問い合わせフォーム</a>')
		expect(html).toContain('href="/privacy#contact">プライバシーポリシー</a>')
		expect(html).not.toContain('専用窓口')
		expect(html).not.toMatch(/OAuth|Firebase|Google Cloud/)
		expect(html).toContain(
			'故意または重過失による損害については、第2項の制限を適用しません。',
		)
		expect(html).toContain(
			'運営者の責めに帰すべき事由がある場合を除き、運営者は、本サービスの利用または利用不能により利用者に生じた損害について責任を負いません。',
		)
		expect(html).toContain(
			'運営者が軽過失により損害賠償責任を負う場合、その賠償額は、通常かつ直接の損害に限り、かつ、当該損害が発生した月に利用者が運営者に支払った利用料金の額（無料利用の場合は1,000円）を上限とします。',
		)
		expect(html).toContain('親権者等の法定代理人の同意')
		expect(html).toContain('法定代理人の同意があったものとみなします。')
		expect(html).toContain(
			'運営者が入力情報を利用（複製、公衆送信等を含みます。）することを許諾するものとします。',
		)
	})
	it.each([
		[
			'test-youtube-study-space',
			'1FAIpQLScKyaOQSxKIxs1znN72MlrDwHmJoQ94MnEuUK9UKD_fgqHEzg',
		],
		[
			'youtube-study-space',
			'1FAIpQLSfTvdRD8r3QPOBMNjNwixzaITe5ca-BPst--ZOoK1aFZXAy2Q',
		],
	])(
		'selects the public request form for %s without login',
		(project, form) => {
			vi.stubEnv('VITE_FIREBASE_PROJECT_ID', project)
			vi.stubEnv(
				'VITE_PUBLIC_CONTACT_URL',
				'https://contact.example.invalid/other',
			)
			const html = markup(
				<>
					<PrivacyPolicy />
					<TermsOfUse />
				</>,
			)
			expect(
				html.split(`href="https://docs.google.com/forms/d/e/${form}/viewform"`),
			).toHaveLength(2)
			expect(html).toContain('>お問い合わせフォーム')
			expect(html).not.toContain('contact.example.invalid/other')
		},
	)
	it('keeps explicit Analytics opt-in separate from necessary Firebase communication', () => {
		const html = markup(<PrivacyPolicy config={unset} />)
		expect(html).toContain('アクセス解析は初期設定で無効です。')
		expect(html).toContain('「アクセス解析を許可」を選んだ場合に限り')
		expect(html).toContain(
			'許可前の閲覧や操作の情報を、許可後にさかのぼって送信することはありません。',
		)
		expect(html).toContain(
			'サービスに必要な通信は、任意のアクセス解析を許可しない場合も行われます。',
		)
		expect(html).toContain(
			'Google シグナル、利用者を識別するGA4のUser-IDは利用しません。',
		)
	})
	it('shows the configured destination and the shared effective date', () => {
		const privacy = markup(<PrivacyPolicy config={publicValues} />)
		const terms = markup(<TermsOfUse config={publicValues} />)
		expect(privacy).toContain('Synthetic Service &amp; &quot;Friends&quot;')
		expect(privacy).toContain(
			'最終改定日：<time dateTime="2026-12-01">2026-12-01</time>',
		)
		expect(terms).not.toContain('最終改定日')
		expect(privacy).toContain('href="/contact">お問い合わせ</a>')
		expect(privacy).toContain('href="https://contact.example.invalid/form"')
		expect(terms).not.toContain('href="https://contact.example.invalid/form"')
		for (const html of [privacy, terms]) {
			expect(html).not.toMatch(/公開前|公開承認済み|要確定|遅滞なく|非公開検証/)
			expect(html).toContain('<time dateTime="2026-10-07">2026-10-07</time>')
		}
		expect(terms).toContain('訴訟の管轄裁判所は、法令の定めに従います。')
		expect(terms).not.toContain('専属的合意管轄裁判所')
	})
	it('shows the published privacy revision date only on the privacy policy', () => {
		const privacy = markup(<PrivacyPolicy />)
		const terms = markup(<TermsOfUse />)
		expect(privacy).toContain(
			'施行日：<time dateTime="2026-11-22">2026-11-22</time>',
		)
		expect(privacy).toContain(
			'最終改定日：<time dateTime="2026-12-24">2026-12-24</time>',
		)
		expect(terms).toContain(
			'施行日：<time dateTime="2026-11-22">2026-11-22</time>',
		)
		expect(terms).not.toContain('最終改定日')
	})
	it('discloses what is sent to OpenAI, what is not, and how it is retained', () => {
		const html = markup(<PrivacyPolicy config={unset} />)
		const terms = markup(<TermsOfUse config={unset} />)
		expect(html).toContain(
			'ライブチャットのメッセージは、指示の解析、使い方の案内が必要かどうかの判定、ライブチャットの秩序の維持などに利用します。',
		)
		const purposes = html.split('<h2>第3節')[1]?.split('<h2>第4節')[0]
		expect(purposes).toContain(
			'<li>利用者が入力した作業名を集計し、どのような作業が多いかの傾向を配信画面などに表示するため</li>',
		)
		expect(purposes).toContain(
			'<li>使い方に困っている利用者へ、ライブチャットで案内を返すため</li><li>入室のコマンドに書かれた入室時間（「30分」など）を読み取り、作業名と分けて入室できるようにするため</li>',
		)
		const sending = html
			.split('<h3 id="ai-processing">AIサービスへの送信</h3>')[1]
			?.split('<h2>第9節')[0]
		expect(sending).toContain(
			'OpenAIが提供するAPIへ情報を送信することがあります。この送信は、任意のアクセス解析を許可しない場合も行われます。</p>',
		)
		expect(sending).toContain(
			'<li>作業の傾向の集計：入室中の利用者が入力した作業名</li>',
		)
		expect(sending).toContain(
			'<li>入室のコマンドに書かれた入室時間の読み取り：そのコマンドに入力された作業名（例：「!in 数学 30分」なら「数学 30分」。「!in」は送らず、時間の書き方も含みます）</li>',
		)
		expect(sending).toContain(
			'使い方の案内が必要かどうかの判定：ライブチャットのメッセージの本文</li>',
		)
		expect(sending).toContain(
			'表示名、ハンドル、チャンネルID、プロフィール画像を付け加えることはありません。ただし、作業名やメッセージの本文に個人情報が書かれている場合は、その内容も送信されます。',
		)
		expect(sending).toContain(
			'本サービスは、OpenAI側に応答が保存されない方法で送信します。また、送信した情報をAIモデルの学習に使うことを許可しません。ただし、不正利用の監視のため、OpenAIのシステムに原則として最長30日間保存される場合があります。',
		)
		const services = html.split('<h2>第9節')[1]?.split('<h2>第10節')[0]
		expect(services).toContain(
			'<li>Google アナリティクス 4</li><li>OpenAI（OpenAI API）</li>',
		)
		const retention = html.split('<h2>第10節')[1]?.split('<h2>第11節')[0]
		expect(retention).toContain(
			'<a href="#ai-processing">第8節の「AIサービスへの送信」</a>をご覧ください。',
		)
		const deletion = html
			.split('第12節 保存データの削除')[1]
			?.split('<h2>第13節')[0]
		expect(deletion).toContain(
			'OpenAIへ送信する情報には、利用者を識別する情報を付け加えていません。そのため、不正利用の監視のためにOpenAIが一時的に保存する情報（<a href="#ai-processing">第8節</a>）を、本サービスから個別に削除することはできません。',
		)
		// 利用規約は改定しない。
		expect(terms).not.toContain('OpenAI')
	})
	it('shows only the contact page link when no shared destination is configured', () => {
		const html = markup(<PublicPolicyContact config={unset} />)
		expect(html).toContain('href="/contact">お問い合わせ</a>')
		expect(html).not.toContain('準備中')
		expect(html.match(/href=/g)).toHaveLength(1)
		expect(html).not.toContain('本人確認が完了')
	})
	it('ignores retired public policy build settings', () => {
		for (const [field, value] of Object.entries({
			VITE_PUBLIC_OPERATOR_NAME: 'synthetic-retired-operator',
			VITE_PUBLIC_CONTACT_URL: 'mailto:retired@example.invalid',
			VITE_PUBLIC_PRIVACY_EFFECTIVE_DATE: '2000-01-01',
			VITE_PUBLIC_TERMS_EFFECTIVE_DATE: '2000-01-02',
			VITE_PUBLIC_JURISDICTION: 'synthetic-retired-court',
		}))
			vi.stubEnv(field, value)
		const html = markup(
			<>
				<PrivacyPolicy />
				<TermsOfUse />
			</>,
		)
		expect(html).not.toContain('synthetic-retired')
		expect(html).not.toContain('retired@example.invalid')
		expect(html).not.toMatch(/2000-01-0[12]/)
		expect(html).toContain('運営者の公開表記：らいど開発')
	})
	it('shows configured contact destinations without opening a login or executing a request', () => {
		vi.stubEnv('VITE_FIREBASE_PROJECT_ID', 'youtube-study-space')
		const request = vi.fn<typeof fetch>()
		const runtime = new BrowserRuntime(
			null,
			{ privacy: 'synthetic-v1', terms: 'synthetic-v1' },
			request,
			'LOGIN_UNAVAILABLE',
		)
		const router = createApp(runtime, createMemoryHistory())
		const Contact = router.routesById['/contact'].options.component
		if (!Contact) throw new Error('Contact route missing')
		const html = renderToStaticMarkup(
			<RouterContextProvider router={router}>
				<Contact />
			</RouterContextProvider>,
		)
		expect(
			html.match(
				/href="https:\/\/docs\.google\.com\/forms\/d\/e\/1FAIpQLSfTvdRD8r3QPOBMNjNwixzaITe5ca-BPst--ZOoK1aFZXAy2Q\/viewform"/g,
			),
		).toHaveLength(1)
		expect(html).toContain(
			'ご依頼の受付後は、原則として通常のログインとは別のGoogle認証手続きで、対象のYouTubeチャンネルを確認します。',
		)
		expect(html).toContain(
			'Google連携を解除済みなどで認証手続きを利用できない場合も',
		)
		expect(html).toContain('個別の確認方法をご案内します。')
		expect(html).not.toContain('supportChallenge')
		expect(request).not.toHaveBeenCalled()
	})
	it('preserves a support failure when the client router validates normalized search again', () => {
		const runtime = new BrowserRuntime(
			null,
			{ privacy: 'synthetic-v1', terms: 'synthetic-v1' },
			vi.fn<typeof fetch>(),
			'LOGIN_UNAVAILABLE',
		)
		const router = createApp(runtime, createMemoryHistory())
		const validate = router.routesById['/contact'].options.validateSearch
		if (typeof validate !== 'function')
			throw new Error('Contact search missing')
		const normalized = validate({ supportError: 'oauth_denied' })
		expect(normalized).toEqual({ supportError: true })
		expect(validate(normalized)).toEqual(normalized)
		expect(validate({ supportError: 'private-provider-detail' })).toEqual({
			supportError: undefined,
		})
	})
	it('shows only allowlisted support OAuth failures after contact route search normalization', async () => {
		const renderContact = async (entry: string) => {
			const runtime = new BrowserRuntime(
				null,
				{ privacy: 'synthetic-v1', terms: 'synthetic-v1' },
				vi.fn<typeof fetch>(),
				'LOGIN_UNAVAILABLE',
			)
			const router = createApp(
				runtime,
				createMemoryHistory({ initialEntries: [entry] }),
			)
			const Contact = router.routesById['/contact'].options.component
			if (!Contact) throw new Error('Contact route missing')
			await router.load()
			return renderToStaticMarkup(
				<RouterContextProvider router={router}>
					<Contact />
				</RouterContextProvider>,
			)
		}
		const failure = await renderContact('/contact?supportError=oauth_denied')
		expect(failure).toContain('YouTubeでの本人確認を完了できませんでした。')
		expect(failure).toContain('届いた本人確認リンクをもう一度開いてください。')
		const untrusted = await renderContact(
			'/contact?supportError=private-provider-detail',
		)
		expect(untrusted).not.toContain('本人確認を完了できませんでした。')
		expect(untrusted).not.toContain('private-provider-detail')
	})
})
