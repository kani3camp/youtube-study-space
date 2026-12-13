import { useTranslation } from 'next-i18next/pages'
import { type FC, memo, useMemo, useState } from 'react'
import { useInterval } from '../lib/common'
import { componentBackground, componentStyle } from '../styles/common.style'
import * as styles from '../styles/Menu.styles'
import type { Menu } from '../types/api'
import MenuBox, { type MenuBoxProps } from './MenuBox'

const DEFAULT_MENU_IMAGE = '/images/menu_default.svg'

export type MenuItemAndImage = {
	item: Menu
	imageUrl: string
}

type MenuDisplayProps = {
	menuItems: Menu[]
}

const MenuDisplay: FC<MenuDisplayProps> = ({ menuItems }) => {
	const PAGING_INTERVAL_SEC = 5

	const { t } = useTranslation()

	const [pageIndex, setPageIndex] = useState<number>(0)

	const menuBoxList = useMemo(() => {
		const itemAndImages: MenuItemAndImage[] = menuItems.map((item) => ({
			item,
			imageUrl: item.image || DEFAULT_MENU_IMAGE,
		}))
		const boxes: Omit<MenuBoxProps, 'display'>[] = []
		for (let i = 0; i < itemAndImages.length; i += 2) {
			const second = itemAndImages[i + 1] ?? null
			boxes.push({
				first: itemAndImages[i],
				firstNumber: i + 1,
				second,
				secondNumber: second ? i + 2 : null,
			})
		}
		return boxes
	}, [menuItems])

	// 表示中のページがなくなったら最初に戻し、次の切り替えで2ページ目へ進める。
	if (pageIndex > 0 && pageIndex >= menuBoxList.length) {
		setPageIndex(0)
	}

	useInterval(() => {
		if (menuBoxList.length > 0) {
			setPageIndex((current) => (current + 1) % menuBoxList.length)
		}
	}, PAGING_INTERVAL_SEC * 1000)

	return (
		<div css={[styles.shape, componentBackground]}>
			<div css={[styles.menu, componentStyle]}>
				<h4 css={styles.menuTitle}>{t('menu.title')}</h4>

				<div
					id={'menuBoxContainer'}
					style={{
						position: 'relative',
						width: '100%',
						height: '100%',
						overflow: 'hidden',
					}}
				>
					{menuBoxList.map((props, index) => (
						<MenuBox
							key={props.first.item.code}
							first={props.first}
							firstNumber={props.firstNumber}
							second={props.second}
							secondNumber={props.secondNumber}
							display={index === pageIndex}
						/>
					))}
				</div>

				<div css={styles.notice}>{t('menu.notice')}</div>
			</div>
		</div>
	)
}

export default memo(MenuDisplay)
