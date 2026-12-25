import Translate, { translate } from '@docusaurus/Translate';
import useBaseUrl from '@docusaurus/useBaseUrl';
import { type JSX, useState } from 'react';
import { copyText } from './copy-text.ts';
import styles from './MenuList.module.css';
import type { MenuData } from './menu-data.ts';
import { localizedName, orderCommand, REMOVE_COMMAND } from './menu-text.ts';

type Notice = { kind: 'copied' | 'failed'; command: string };

type MenuListProps = {
	data: MenuData;
	locale: string;
};

/** 品を押すと、その品を注文するコマンドをクリップボードへ入れる一覧。 */
export default function MenuList({ data, locale }: MenuListProps): JSX.Element {
	const [notice, setNotice] = useState<Notice | null>(null);

	async function copy(command: string): Promise<void> {
		const copied = await copyText(command);
		setNotice({ kind: copied ? 'copied' : 'failed', command });
	}

	const copiedCommand = notice?.kind === 'copied' ? notice.command : null;

	return (
		<>
			{/* コピーの結果。ページの流れの中にあり、画面を下へ送っても上に残る（下のボタンには重ならない）。 */}
			<div className={styles.statusSlot} role="status" aria-live="polite">
				{notice && (
					<div className={styles.statusBody} data-kind={notice.kind}>
						<span>
							{notice.kind === 'copied' ? (
								<Translate id="menu.copied">
									コピーしました。チャットに貼って送ってください。
								</Translate>
							) : (
								<Translate id="menu.copyFailed">
									コピーできませんでした。次のコマンドをチャットに書き込んでください。
								</Translate>
							)}
						</span>
						<code className={styles.statusCommand}>{notice.command}</code>
					</div>
				)}
			</div>

			{data.items.length === 0 ? (
				<p className={styles.empty}>
					<Translate id="menu.empty">メニューは準備中です。</Translate>
				</p>
			) : (
				<ul
					className={styles.grid}
					aria-label={translate({ id: 'menu.listLabel', message: 'メニューの一覧' })}
				>
					{data.items.map((item) => {
						const name = localizedName(item, locale);
						const command = orderCommand(item.number);
						return (
							<li key={item.code} className={styles.cell}>
								<MenuImageButton
									command={command}
									copied={copiedCommand === command}
									onCopy={copy}
									image={item.image}
									name={name.text}
									lang={name.lang}
								/>
							</li>
						);
					})}
				</ul>
			)}

			<p className={styles.removeRow}>
				<span>
					<Translate id="menu.removeLabel">注文した品を下げてもらう</Translate>
				</span>
				<button
					type="button"
					className={styles.removeButton}
					data-copied={copiedCommand === REMOVE_COMMAND}
					onClick={() => copy(REMOVE_COMMAND)}
				>
					<code>{REMOVE_COMMAND}</code>
				</button>
			</p>
		</>
	);
}

type MenuImageButtonProps = {
	command: string;
	copied: boolean;
	onCopy: (command: string) => void;
	image: string;
	name: string;
	lang: string;
};

function MenuImageButton({
	command,
	copied,
	onCopy,
	image,
	name,
	lang,
}: MenuImageButtonProps): JSX.Element {
	const src = useBaseUrl(image);
	return (
		<button
			type="button"
			className={styles.card}
			data-copied={copied}
			onClick={() => onCopy(command)}
		>
			<span className={styles.tile}>
				{/* 名前を隣に文字で出すので、絵は読み上げない。 */}
				<img src={src} alt="" width={88} height={88} loading="lazy" decoding="async" />
			</span>
			<span className={styles.name} lang={lang}>
				{name}
			</span>
			<code className={styles.command}>{command}</code>
		</button>
	);
}
