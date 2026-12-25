import Link from '@docusaurus/Link';
import Translate, { translate } from '@docusaurus/Translate';
import useBaseUrl from '@docusaurus/useBaseUrl';
import useDocusaurusContext from '@docusaurus/useDocusaurusContext';
import Heading from '@theme/Heading';
import Layout from '@theme/Layout';
import clsx from 'clsx';
import type { JSX } from 'react';
import HowToJoin from '../home/HowToJoin';
import { LIVE_URL } from '../home/live-url';
import styles from './index.module.css';

function Hero(): JSX.Element {
	const {
		i18n: { currentLocale, defaultLocale },
	} = useDocusaurusContext();

	return (
		<header className={styles.hero}>
			<div className={styles.heroInner}>
				<div>
					<Heading as="h1" className={styles.heading}>
						<Translate id="homepage.heading" description="The main heading of the homepage">
							チャットで席に座れる、オンライン作業部屋
						</Translate>
					</Heading>
					<p className={styles.lead}>
						<Translate id="homepage.lead" description="What the place is, under the main heading">
							YouTubeライブ「オンライン自習室」で24時間開いています。勉強・仕事・読書・創作・家事など、何でもOKです。
						</Translate>
					</p>
					<div className={styles.actions}>
						<Link
							className={clsx('button button--lg', styles.action, styles.primary)}
							href={LIVE_URL}
						>
							<Translate id="homepage.enterYouTube" description="Enter YouTube button text">
								YouTubeライブで入室する
							</Translate>
						</Link>
						<Link
							className={clsx('button button--lg', styles.action, styles.secondary)}
							to="/docs/essential"
						>
							<Translate id="homepage.commandList" description="Command list button text">
								コマンド一覧
							</Translate>
						</Link>
						<Link className={clsx('button button--lg', styles.action, styles.secondary)} to="/menu">
							<Translate id="homepage.menu" description="Menu button text">
								メニューを見る
							</Translate>
						</Link>
					</div>
					<ul className={styles.points}>
						<li>
							<Translate id="homepage.noCamera">アプリ・カメラ・マイク不要</Translate>
						</li>
						<li>
							<Translate id="homepage.comeAndGo">出入り自由</Translate>
						</li>
						<li>
							<Translate id="homepage.justWatching">見るだけでも歓迎</Translate>
						</li>
						{/* 配信画面とBotの返事は日本語なので、ほかの言語で読む人にだけ先に知らせる。 */}
						{currentLocale !== defaultLocale && (
							<li>
								<Translate id="homepage.screenLanguage">画面とBotの返事は日本語</Translate>
							</li>
						)}
					</ul>
				</div>
				<figure className={styles.screen}>
					<img
						src={useBaseUrl('/img/readme-hero.webp')}
						width={1200}
						height={675}
						fetchPriority="high"
						alt={translate({
							id: 'homepage.screenAlt',
							message:
								'配信画面の見本。雨の降る窓辺の部屋に机と椅子が並び、使っている人の席には番号と作業名の札、空いている席には「!」と席番号の札がある。右側に時計と作業タイマー、下に着席中の人数がある。',
						})}
					/>
					<figcaption>
						<Translate id="homepage.screenCaption">
							配信画面の例（表示は見本のデータです）
						</Translate>
					</figcaption>
				</figure>
			</div>
		</header>
	);
}

export default function Home(): JSX.Element {
	return (
		<Layout
			title={translate({
				id: 'homepage.title',
				message: 'YouTubeオンライン作業部屋 コマンド一覧',
				description: 'The title of the homepage',
			})}
			description={translate({
				id: 'homepage.description',
				message:
					'YouTubeライブのチャットに「!in」と打つだけで、画面の席に座れる24時間オンライン作業部屋（オンライン自習室）です。アプリ・カメラ・マイク不要、出入り自由。入り方とコマンドの一覧をまとめています。',
				description: 'The description of the homepage',
			})}
		>
			<Hero />
			<main className={styles.main}>
				<HowToJoin />
				<p className={styles.more}>
					<Link to="/docs/essential">
						<Translate id="homepage.moreCommands">席を選ぶなど、ほかのコマンド</Translate>
					</Link>
				</p>
			</main>
		</Layout>
	);
}
