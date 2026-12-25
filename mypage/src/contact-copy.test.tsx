// @vitest-environment jsdom
import {
	createMemoryHistory,
	createRootRoute,
	createRouter,
	RouterContextProvider,
} from '@tanstack/react-router'
import { act } from 'react'
import { createRoot } from 'react-dom/client'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { ContactPage } from './contact'

const proof = 'a1'.repeat(32)
let unmount = () => {}

afterEach(() => {
	unmount()
	vi.unstubAllGlobals()
})

async function pressCopy(clipboard: unknown) {
	vi.stubGlobal('IS_REACT_ACT_ENVIRONMENT', true)
	vi.stubGlobal('navigator', { clipboard })
	const container = document.createElement('div')
	document.body.append(container)
	const root = createRoot(container)
	unmount = () => {
		act(() => root.unmount())
		container.remove()
	}
	const router = createRouter({
		routeTree: createRootRoute(),
		history: createMemoryHistory(),
	})
	await act(async () =>
		root.render(
			<RouterContextProvider router={router}>
				<ContactPage proofRef={proof} />
			</RouterContextProvider>,
		),
	)
	const status = () => container.querySelector('[role="status"]')?.textContent
	expect(status()).toBe('')
	const button = [...container.querySelectorAll('button')].find(
		(item) => item.textContent === '参照番号をコピー',
	)
	await act(async () => button?.click())
	const first = container.querySelector('[role="status"] > *')
	const message = status()
	// もう一度押して同じ結果になっても、読み上げの対象を新しくする。
	await act(async () => button?.click())
	expect(status()).toBe(message)
	expect(container.querySelector('[role="status"] > *')).not.toBe(first)
	return message
}

describe('copying the support reference', () => {
	it('copies the whole reference and announces the result', async () => {
		const writeText = vi.fn(async () => {})
		expect(await pressCopy({ writeText })).toBe('参照番号をコピーしました。')
		expect(writeText.mock.calls).toEqual([[proof], [proof]])
	})

	it.each([
		[
			'denied',
			{
				writeText: async () => {
					throw new Error('denied')
				},
			},
		],
		['unavailable', undefined],
	])(
		'selects the reference for manual copying when the clipboard is %s',
		async (_, clipboard) => {
			expect(await pressCopy(clipboard)).toBe(
				'自動でコピーできませんでした。上の参照番号を選んでコピーしてください。',
			)
			expect(window.getSelection()?.toString()).toBe(proof)
		},
	)
})
