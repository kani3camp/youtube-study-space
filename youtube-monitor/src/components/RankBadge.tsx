/** @jsxImportSource @emotion/react */
import type { FC } from 'react'
import { LuCrown } from 'react-icons/lu'
import { getRankColor } from '../lib/rank-appearance'
import * as styles from '../styles/SeatBox.styles'

type RankBadgeProps = {
	rank: number
}

const RankBadge: FC<RankBadgeProps> = ({ rank }) => {
	const color = getRankColor(rank)
	if (color === undefined) {
		return null
	}

	return (
		<div
			aria-label={`ランク R${rank.toString()}`}
			role="img"
			css={styles.rankBadge}
			style={{ color }}
		>
			<LuCrown
				aria-hidden="true"
				css={styles.rankBadgeCrown}
				strokeWidth={2.4}
			/>
			<span>{`R${rank.toString()}`}</span>
		</div>
	)
}

export default RankBadge
