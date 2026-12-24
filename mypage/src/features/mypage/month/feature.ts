import type { ComponentType } from 'react'
import type { TokenSource } from '../client'
import type { MyPageMemory } from '../memory'
import { createMonthLoader, MonthMemory } from './memory'
import { MonthCards } from './view'

export type MonthFeature = {
	memory: MonthMemory
	Cards: ComponentType<{ memory: MonthMemory }>
}
export type CreateMonthFeature = (
	tokens: TokenSource,
	request: typeof fetch,
	home: MyPageMemory,
) => MonthFeature

// 月の記録の入口。無効なビルドに月の記録の通信・表示・仮の案内文を含めないため、
// ほかのファイルからは型だけを参照し、値はfirebase.tsの設定の分岐からだけ使う。
export const createMonthFeature: CreateMonthFeature = (
	tokens,
	request,
	home,
) => ({
	memory: new MonthMemory(createMonthLoader(tokens, request), home),
	Cards: MonthCards,
})
