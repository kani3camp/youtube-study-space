import { type FC, useCallback } from 'react'
import { useMeasuredText } from '../hooks/use-measured-text'
import { isRemoteMenuImage } from '../lib/menu-image'
import { fitSingleLineSize, type MeasureEm } from '../lib/seat-text-fit'
import * as styles from '../styles/Menu.styles'
import * as sidebarStyles from '../styles/Sidebar.styles'
import type { MenuItemAndImage } from './MenuDisplay'
import RetryingImage from './RetryingImage'

type MenuCardProps = {
	itemAndImage: MenuItemAndImage
	number: number
}

const MenuCard: FC<MenuCardProps> = ({
	itemAndImage: { item, imageUrl },
	number,
}) => {
	const computeSize = useCallback(
		(measureEm: MeasureEm) =>
			fitSingleLineSize(
				item.name,
				styles.menuNameWidthPx,
				styles.menuNameMaxSizePx,
				styles.menuNameMinSizePx,
				measureEm,
			),
		[item.name],
	)
	const nameSizePx = useMeasuredText(styles.menuNameFontWeight, computeSize)
	return (
		<div css={styles.card}>
			<RetryingImage
				src={imageUrl}
				unoptimized={isRemoteMenuImage(imageUrl)}
				alt="menu item"
				width={76}
				height={76}
				css={styles.image}
			/>
			<div css={styles.name} style={{ fontSize: nameSizePx }}>
				{item.name}
			</div>
			<div css={[styles.command, sidebarStyles.commandWithArgument]}>
				<span>!order</span>
				<span>{number}</span>
			</div>
		</div>
	)
}

export type MenuBoxProps = {
	first: MenuItemAndImage
	firstNumber: number
	second: MenuItemAndImage | null
	secondNumber: number | null
	display: boolean
}

const MenuBox: FC<MenuBoxProps> = ({
	first,
	firstNumber,
	second,
	secondNumber,
	display,
}) => (
	<div css={styles.page} style={{ display: display ? 'flex' : 'none' }}>
		<MenuCard itemAndImage={first} number={firstNumber} />
		{second && secondNumber ? (
			<MenuCard itemAndImage={second} number={secondNumber} />
		) : (
			<div css={styles.emptyCard} />
		)}
	</div>
)

export default MenuBox
