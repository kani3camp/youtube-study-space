import * as path from 'node:path'

/**
 * Firestoreなしで試すための見本の品。実在の品ではない。
 * 絵は tools/menu-image-generator/sample/ にある。
 * codeは必ず `sample-` で始める（docs-siteの検査が、本物との混在を見つけるため）。
 */
export const SAMPLE_DIR = path.resolve(__dirname, '../../sample')

export const SAMPLE_MENU = [
	{ code: 'sample-tea', name: '見本の紅茶', file: 'sample-tea.svg' },
	{ code: 'sample-cake', name: '見本のケーキ', file: 'sample-cake.svg' },
	{ code: 'sample-soup', name: '見本のスープ', file: 'sample-soup.svg' },
	{
		code: 'sample-icecream',
		name: '見本のアイスクリームソーダ・おおもり',
		file: 'sample-icecream.svg',
	},
	{ code: 'sample-toast', name: '見本のトースト', file: 'sample-toast.svg' },
] as const
