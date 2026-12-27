import type { NextApiRequest, NextApiResponse } from 'next'

const getMock = vi.hoisted(() => vi.fn())
vi.mock('./menu-catalog-source', () => ({
	getMenuCatalogSource: () => ({ get: getMock }),
}))

import handler from '../pages/api/menu-catalog'

const response = () => {
	const res = {
		setHeader: vi.fn(),
		status: vi.fn().mockReturnThis(),
		json: vi.fn(),
		end: vi.fn(),
	}
	return res
}
const call = async (method: string, extra: Partial<NextApiRequest> = {}) => {
	const res = response()
	await handler(
		{ method, ...extra } as unknown as NextApiRequest,
		res as unknown as NextApiResponse,
	)
	return res
}

describe('menu catalog API route', () => {
	beforeEach(() => {
		getMock.mockReset()
	})

	test('says it is not configured so the screen keeps reading Firestore', async () => {
		getMock.mockResolvedValue({ configured: false })
		const res = await call('GET')
		expect(res.status).toHaveBeenCalledWith(200)
		expect(res.json).toHaveBeenCalledWith({ configured: false })
		expect(res.setHeader).toHaveBeenCalledWith('Cache-Control', 'no-store')
	})

	test('returns the accepted catalog as the minimal wire format', async () => {
		getMock.mockResolvedValue({
			configured: true,
			catalog: {
				items: [
					{
						number: 116,
						code: 'sample-tea',
						name: '見本の紅茶',
						image: 'https://images.example.com/sample-tea.svg',
						onSale: false,
					},
				],
			},
		})
		const res = await call('GET')
		expect(res.json).toHaveBeenCalledWith({
			configured: true,
			catalog: {
				schemaVersion: 1,
				items: [
					{
						number: 116,
						code: 'sample-tea',
						names: { ja: '見本の紅茶' },
						image: 'https://images.example.com/sample-tea.svg',
						onSale: false,
					},
				],
			},
		})
	})

	test('returns a null catalog while nothing has been read yet', async () => {
		getMock.mockResolvedValue({ configured: true, catalog: undefined })
		const res = await call('GET')
		expect(res.status).toHaveBeenCalledWith(200)
		expect(res.json).toHaveBeenCalledWith({ configured: true, catalog: null })
	})

	test.each(['POST', 'PUT', 'DELETE', 'PATCH'])(
		'refuses %s',
		async (method) => {
			const res = await call(method)
			expect(res.status).toHaveBeenCalledWith(405)
			expect(res.setHeader).toHaveBeenCalledWith('Allow', 'GET')
			expect(getMock).not.toHaveBeenCalled()
		},
	)

	test('does not let the request choose where to fetch from', async () => {
		getMock.mockResolvedValue({ configured: false })
		await call('GET', {
			query: { url: 'https://attacker.example.net/menu.json' },
			headers: { host: 'attacker.example.net', 'x-menu-url': 'https://x' },
			body: { url: 'https://attacker.example.net/menu.json' },
		})
		expect(getMock).toHaveBeenCalledWith()
	})

	test('answers with a fixed message when the source throws unexpectedly', async () => {
		getMock.mockRejectedValue(
			new Error('failed to reach https://catalog.example.com/private'),
		)
		const res = await call('GET')
		expect(res.status).toHaveBeenCalledWith(500)
		const body = JSON.stringify(res.json.mock.calls)
		expect(body).not.toContain('catalog.example.com')
	})
})
