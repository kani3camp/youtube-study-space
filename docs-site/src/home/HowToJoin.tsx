import Link from '@docusaurus/Link';
import Translate from '@docusaurus/Translate';
import useBaseUrl from '@docusaurus/useBaseUrl';
import Heading from '@theme/Heading';
import type { CSSProperties, JSX } from 'react';
import CopyCommand from './CopyCommand';
import styles from './HowToJoin.module.css';
import { LIVE_URL } from './live-url';

/** 手順の絵に出す席の番号。絵の中の札の位置（HowToJoin.module.css の --seat-x/--seat-y）と合わせる。 */
const SEAT_NUMBER = 58;

/** 入り方の3つの手順。絵は配信画面の絵の一部を使い、読み上げは文字だけで足りるようにする。 */
export default function HowToJoin(): JSX.Element {
	const screen = { '--screen': `url(${useBaseUrl('/img/readme-hero.webp')})` } as CSSProperties;

	return (
		<section aria-labelledby="how-to-join" className={styles.section} style={screen}>
			<Heading as="h2" id="how-to-join" className={styles.title}>
				<Translate id="homepage.howToJoin">入り方</Translate>
			</Heading>
			<ol className={styles.steps}>
				<li className={styles.step}>
					<div className={styles.picture} data-scene="live" aria-hidden="true">
						<span className={styles.video}>
							<span className={styles.live}>LIVE</span>
						</span>
						<span className={styles.chat}>
							<i />
							<i />
							<i />
							<i />
							<b>!in</b>
						</span>
					</div>
					<Heading as="h3" className={styles.stepTitle}>
						<Translate id="homepage.step1">ライブを開く</Translate>
					</Heading>
					<Link className={styles.command} href={LIVE_URL}>
						<Translate id="homepage.openLive">YouTubeライブ</Translate>
					</Link>
					<p className={styles.note}>
						{/* 配信のチャットの設定（登録者のみ）に合わせた文。設定を変えたら、この homepage.subscribersOnly だけを直す。 */}
						<Translate id="homepage.subscribersOnly">
							スパム防止のため、チャットに書き込めるのはチャンネル登録者だけです。
						</Translate>
					</p>
				</li>
				<li className={styles.step}>
					<div className={styles.picture} data-scene="seat" aria-hidden="true">
						<span className={styles.seat}>
							<small>{SEAT_NUMBER}</small>
							<b>
								<Translate id="homepage.exampleTask">読書</Translate>
							</b>
							<span>
								<Translate id="homepage.you">あなた</Translate>
							</span>
						</span>
					</div>
					<Heading as="h3" className={styles.stepTitle}>
						<Translate id="homepage.step2">チャットに送って席に座る</Translate>
					</Heading>
					<CopyCommand command="!in" />
					<p className={styles.note}>
						<Translate
							id="homepage.withTask"
							values={{
								command: (
									<code>
										!in <Translate id="homepage.exampleTask">読書</Translate>
									</code>
								),
							}}
						>
							{'{command} のように、作業名も付けられます。席にはYouTubeの表示名が出ます。'}
						</Translate>
					</p>
				</li>
				<li className={styles.step}>
					<div className={styles.picture} data-scene="seat" aria-hidden="true">
						<span className={styles.seat} data-vacant="true">
							!{SEAT_NUMBER}
						</span>
					</div>
					<Heading as="h3" className={styles.stepTitle}>
						<Translate id="homepage.step3">終わったら退室する</Translate>
					</Heading>
					<CopyCommand command="!out" />
				</li>
			</ol>
		</section>
	);
}
