// 共有する合成結果を読み取り専用にする。書き換えようとしたテストは、その場で TypeError になる。
export const deepFreeze = <T>(value: T): T => {
	if (value && typeof value === 'object' && !Object.isFrozen(value)) {
		Object.freeze(value)
		Object.values(value).forEach(deepFreeze)
	}
	return value
}
