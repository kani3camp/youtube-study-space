import type { FC } from 'react'
import { monitorColor } from '../styles/MonitorPalette.styles'
import * as styles from '../styles/Timer.styles'

/** タイマーの後ろの雲と星。タイマーの文字を載せる円もここで描く。 */
const SkyBackdrop: FC = () => (
	<svg
		viewBox="0 0 400 448"
		width="400"
		height="448"
		aria-hidden="true"
		css={styles.backdrop}
	>
		<path
			fill={monitorColor('cloud')}
			d="M0 324Q50 308 74 368Q106 351 143 390Q176 366 212 394Q250 370 280 390Q310 337 348 349Q365 317 400 313V448H0Z"
		/>
		<circle cx="200" cy="242" r="144" fill={monitorColor('surface')} />
		<path
			fill={monitorColor('ground')}
			d="M0 364Q35 351 61 387Q99 373 124 402Q156 389 195 416Q235 386 264 403Q285 368 327 382Q355 344 400 362V448H0Z"
		/>
		<path
			fill={monitorColor('star')}
			d="M54 99Q56 114 69 116Q56 118 54 133Q52 118 39 116Q52 114 54 99M309 383Q310 393 319 394Q310 395 309 405Q308 395 299 394Q308 393 309 383"
		/>
		<path
			fill={monitorColor('twinkle')}
			d="M347 105Q349 115 357 117Q349 119 347 129Q345 119 337 117Q345 115 347 105M30 291Q31 300 39 301Q31 302 30 311Q29 302 21 301Q29 300 30 291"
		/>
		<g css={styles.livelyStars}>
			<path
				fill={monitorColor('star')}
				d="M367 292Q369 304 380 306Q369 308 367 320Q365 308 354 306Q365 304 367 292"
			/>
			<circle cx="78" cy="88" r="3.5" fill={monitorColor('twinkle')} />
			<circle cx="369" cy="138" r="4" fill={monitorColor('star')} />
			<circle cx="92" cy="394" r="4" fill={monitorColor('twinkle')} />
		</g>
	</svg>
)

export default SkyBackdrop
