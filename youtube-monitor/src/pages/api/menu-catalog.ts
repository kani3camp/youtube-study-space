import type { NextApiRequest, NextApiResponse } from 'next'
import { menuCatalogToWire } from '../../lib/menu-catalog'
import { getMenuCatalogSource } from '../../server/menu-catalog-source'

/**
 * 配信画面へ注文メニューの一覧を中継する。
 *
 * 取得先は環境変数 `MENU_CATALOG_URL` で決まり、リクエストの内容（クエリ・ヘッダー・本文）は使わない。
 * 応答に取得先の URL は含めない。取得先の設定がなければ `{ configured: false }` を返し、
 * 配信画面は今までどおり Firestore の `menu` を使う。
 */
export default async function handler(
	req: NextApiRequest,
	res: NextApiResponse,
): Promise<void> {
	res.setHeader('Cache-Control', 'no-store')
	if (req.method !== 'GET') {
		res.setHeader('Allow', 'GET')
		res.status(405).end()
		return
	}
	try {
		const snapshot = await getMenuCatalogSource().get()
		if (!snapshot.configured) {
			res.status(200).json({ configured: false })
			return
		}
		res.status(200).json({
			configured: true,
			catalog: snapshot.catalog ? menuCatalogToWire(snapshot.catalog) : null,
		})
	} catch {
		// 取得元は失敗を例外にしない。想定外でも、原因の文面は返さない。
		res.status(500).json({ error: 'menu catalog is unavailable' })
	}
}
