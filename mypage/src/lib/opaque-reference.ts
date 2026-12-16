// サーバーが発行する不透明な参照（サポートチャレンジ・チャネル確認参照・
// 依頼の参照番号）は、いずれも64桁の小文字hexで受け渡す。
export function isOpaqueReference(value: string) {
	return /^[a-f0-9]{64}$/.test(value)
}
