import Translate, { translate } from '@docusaurus/Translate';
import useBaseUrl from '@docusaurus/useBaseUrl';
import { type JSX, useEffect, useRef, useState } from 'react';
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
	const failedCommandRef = useRef<HTMLElement>(null);

	// コピーに失敗したときは、手で写せるようコマンドの文字を選択状態にする。
	// 成功したときは、前回の選択が残らないよう解除する。
	useEffect(() => {
		const selection = window.getSelection();
		const element = failedCommandRef.current;
		if (notice?.kind === 'failed' && element) {
			const range = document.createRange();
			range.selectNodeContents(element);
			selection?.removeAllRanges();
			selection?.addRange(range);
		} else if (notice?.kind === 'copied') {
			selection?.removeAllRanges();
		}
	}, [notice]);

	async function copy(command: string): Promise<void> {
		const copied = await copyText(command);
		setNotice({ kind: copied ? 'copied' : 'failed', command });
	}

	const copiedCommand = notice?.kind === 'copied' ? notice.command : null;

	if (data.items.length === 0) {
		return (
			<p className={styles.empty}>
				<Translate id="menu.empty">今はメニューがありません。</Translate>
			</p>
		);
	}

	return (
		<>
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

			<div
				className={styles.status}
				data-visible={notice !== null}
				role="status"
				aria-live="polite"
			>
				{notice && (
					<div className={styles.statusBody} data-kind={notice.kind}>
						<span>
							{notice.kind === 'copied' ? (
								<Translate id="menu.copied">コピーしました。チャットに貼ってください。</Translate>
							) : (
								<Translate id="menu.copyFailed">
									コピーできませんでした。次の文字を、チャットに書き込んでください。
								</Translate>
							)}
						</span>
						<code
							ref={failedCommandRef as React.RefObject<HTMLElement>}
							className={styles.statusCommand}
						>
							{notice.command}
						</code>
					</div>
				)}
			</div>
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
