import { useTranslation } from 'next-i18next/pages'
import { type FC, memo, useMemo, useState } from 'react'
import { useInterval } from '../lib/common'
import * as styles from '../styles/Menu.styles'
import * as sidebarStyles from '../styles/Sidebar.styles'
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
		// 番号が明記された品はその番号を、ない品（Firestore の menu）は並び順を番号にする。
		const numberOf = (index: number) =>
			itemAndImages[index].item.number ?? index + 1
		const boxes: Omit<MenuBoxProps, 'display'>[] = []
		for (let i = 0; i < itemAndImages.length; i += 2) {
			const second = itemAndImages[i + 1] ?? null
			boxes.push({
				first: itemAndImages[i],
				firstNumber: numberOf(i),
				second,
				secondNumber: second ? numberOf(i + 1) : null,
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
		<div css={styles.menu}>
			<div css={sidebarStyles.heading}>
				<div css={[sidebarStyles.title, styles.title]}>{t('menu.title')}</div>
				<div css={[sidebarStyles.note, styles.notice]}>{t('menu.notice')}</div>
			</div>
			<div css={styles.pages}>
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
		</div>
	)
}

export default memo(MenuDisplay)
