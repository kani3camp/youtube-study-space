import Translate, { translate } from '@docusaurus/Translate';
import useDocusaurusContext from '@docusaurus/useDocusaurusContext';
import Heading from '@theme/Heading';
import Layout from '@theme/Layout';
import menuJson from '../data/menu.json';
import MenuList from '../menu/MenuList';
import styles from '../menu/MenuPage.module.css';
import { parseMenuData } from '../menu/menu-data.ts';

// 形が崩れたデータでは、ビルドの時点で止める。
const menu = parseMenuData(menuJson);

export default function MenuPage() {
	const {
		i18n: { currentLocale },
	} = useDocusaurusContext();

	return (
		<Layout
			title={translate({ id: 'menu.title', message: 'メニュー' })}
			description={translate({
				id: 'menu.description',
				message: '配信のメニューの一覧です。品を押すと、注文のコマンドをコピーできます。',
			})}
		>
			<main className={styles.page}>
				<Heading as="h1">
					<Translate id="menu.title">メニュー</Translate>
				</Heading>
				<p className={styles.lead}>
					<Translate id="menu.lead">
						ライブチャットに「!order
						番号」と書き込むと、注文した品が席の左上に表示されます。品を押すと、そのコマンドをコピーできます。
					</Translate>
				</p>
				{menu.dataset === 'sample' && (
					<p className={styles.sampleNotice} role="note">
						<Translate id="menu.sampleNotice">
							見本のデータです。本物のメニューではありません。
						</Translate>
					</p>
				)}
				<MenuList data={menu} locale={currentLocale} />
				<ul className={styles.notes}>
					<li>
						<Translate id="menu.limitNote">
							注文できる回数には1日の上限があります。YouTubeメンバーは上限なしで注文できます。
						</Translate>
					</li>
					<li>
						<Translate id="menu.fictionNote">架空の注文です。料金はかかりません。</Translate>
					</li>
				</ul>
			</main>
		</Layout>
	);
}
