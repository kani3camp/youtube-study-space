/**
 * 文字をクリップボードへコピーする。成功したら true。
 * Clipboard API が使えない環境（古い端末や許可のない埋め込み）では、選択してコピーする方法に切り替える。
 */
export async function copyText(text: string): Promise<boolean> {
	if (typeof navigator !== 'undefined' && navigator.clipboard?.writeText) {
		try {
			await navigator.clipboard.writeText(text);
			return true;
		} catch {
			// 許可がない場合などは、次の方法を試す。
		}
	}
	return copyBySelection(text);
}

function copyBySelection(text: string): boolean {
	const previouslyFocused = document.activeElement;
	const textarea = document.createElement('textarea');
	textarea.value = text;
	textarea.setAttribute('readonly', '');
	textarea.style.position = 'fixed';
	textarea.style.top = '0';
	textarea.style.opacity = '0';
	document.body.appendChild(textarea);
	textarea.select();
	textarea.setSelectionRange(0, text.length);
	let copied = false;
	try {
		copied = document.execCommand('copy');
	} catch {
		copied = false;
	}
	textarea.remove();
	if (previouslyFocused instanceof HTMLElement) {
		previouslyFocused.focus();
	}
	return copied;
}
