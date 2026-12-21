import Translate, { translate } from '@docusaurus/Translate';
import { type JSX, useEffect, useState } from 'react';
import { copyText } from './copy-text';
import styles from './HowToJoin.module.css';

/** 「コピーしました」を元の表示に戻すまでの時間。 */
const COPIED_NOTICE_MS = 4000;

/** 押すと、見えているコマンドをそのままクリップボードへ入れるボタン。 */
export default function CopyCommand({ command }: { command: string }): JSX.Element {
	const [result, setResult] = useState<{ copied: boolean } | null>(null);

	// 失敗の案内は、手で入力し終えるまで読めるように残す。
	useEffect(() => {
		if (!result?.copied) return;
		const timer = setTimeout(() => setResult(null), COPIED_NOTICE_MS);
		return () => clearTimeout(timer);
	}, [result]);

	async function copy(): Promise<void> {
		// 同じ文のままだと読み上げられないため、いったん空にしてから結果を入れ直す。
		setResult(null);
		setResult({ copied: await copyText(command) });
	}

	return (
		<>
			<button type="button" className={styles.command} onClick={copy}>
				<code>{command}</code>
				<span className={styles.commandLabel}>
					{result === null && <Translate id="homepage.copy">コピー</Translate>}
					{result?.copied === true && <Translate id="homepage.copied">コピーしました</Translate>}
					{result?.copied === false && (
						<Translate id="homepage.copyFailed">コピーできません</Translate>
					)}
				</span>
			</button>
			<span className={styles.visuallyHidden} role="status">
				{result?.copied === true &&
					translate({
						id: 'homepage.copiedStatus',
						message: 'コピーしました。チャットに貼って送ってください。',
					})}
				{result?.copied === false &&
					translate(
						{
							id: 'homepage.copyFailedStatus',
							message: 'コピーできませんでした。チャットに {command} と入力してください。',
						},
						{ command }
					)}
			</span>
		</>
	);
}
