/** @jsxImportSource @emotion/react */

import Image from 'next/image'
import { useTranslation } from 'next-i18next/pages'
import {
	type FC,
	useCallback,
	useLayoutEffect,
	useMemo,
	useRef,
	useState,
} from 'react'
import { type ImageRetry, useImageRetry } from '../hooks/use-image-retry'
import { useMeasuredText } from '../hooks/use-measured-text'
import { validateString } from '../lib/common'
import { isRemoteMenuImage } from '../lib/menu-image'
import {
	fitSingleLineSize,
	fitWorkNameSize,
	type MeasureEm,
	withBreakOpportunities,
} from '../lib/seat-text-fit'
import * as styles from '../styles/SeatBox.styles'
import {
	seatRegularFontWeight,
	seatStrongFontWeight,
} from '../styles/seatBoxFontWeights'
import { generalSeatMetrics, memberSeatMetrics } from '../styles/seatBoxMetrics'
import type { Seat } from '../types/api'
import { LeafIcon } from './MonitorIcons'
import RetryingImage from './RetryingImage'
import { SeatState } from './SeatsPage'

export type SeatProps = {
	globalSeatId: number
	isUsed: boolean
	memberOnly: boolean
	hoursRemaining: number
	/** 分からないときは null。時間を出さない。 */
	minutesRemaining: number | null
	hoursElapsed: number
	/** 分からないときは null。時間を出さない。 */
	minutesElapsed: number | null
	/** 予定の時間のうち、過ぎた割合（0〜1）。分からないときは null */
	elapsedRatio: number | null
	processingSeat: Seat | undefined
	seatPosition: {
		x: number
		y: number
		rotate: number
	}
	seatShape: {
		widthPx: number
		heightPx: number
	}
	menuImageMap: Map<string, string>
}

/** プロフィール画像を、間隔を空けずに読み込み直す最大回数 */
export const MAX_IMAGE_RELOAD_ATTEMPTS = 3

type FittedTextProps = {
	text: string
	/** 基準の大きさの座席での、1行の幅（px） */
	lineWidthPx: number
	memberOnly: boolean
}

const WorkName: FC<FittedTextProps> = ({ text, lineWidthPx, memberOnly }) => {
	const { workNameSizes } = memberOnly ? memberSeatMetrics : generalSeatMetrics
	const computeSize = useCallback(
		(measureEm: MeasureEm) =>
			fitWorkNameSize(text, lineWidthPx, workNameSizes, measureEm),
		[text, lineWidthPx, workNameSizes],
	)
	const sizePx = useMeasuredText(seatStrongFontWeight, computeSize)
	const ref = useRef<HTMLDivElement>(null)
	const [isTruncated, setIsTruncated] = useState(false)
	// 折り返しは文字の大きさのほか、フォントやページの表示でも変わるため、描画のたびに確かめる。
	useLayoutEffect(() => {
		const { scrollHeight = 0, clientHeight = 0 } = ref.current ?? {}
		// 非表示のページでは測れない。省略がなくても、文字の高さの分だけ scrollHeight が少し大きい。
		if (clientHeight > 0) {
			setIsTruncated(scrollHeight > clientHeight * 1.25)
		}
	})
	const breakableText = useMemo(() => withBreakOpportunities(text), [text])
	return (
		<div
			ref={ref}
			// 省略した3行目は2行目のすぐ下に隠れている。切り取る範囲を広げると、その上端が見える。
			css={[
				styles.workName,
				!isTruncated && styles.descenderSpace,
				isTruncated && !memberOnly && styles.ellipsisSpace,
			]}
			data-testid="seat-work-name"
			style={{ fontSize: styles.seatPx(sizePx) }}
		>
			{breakableText}
		</div>
	)
}

type DisplayNameProps = FittedTextProps & {
	/** 作業名がないときは、空いた場所を使って名前を大きくする。 */
	isAlone: boolean
	menuImageSrc: string | undefined
	menuImageRetry: ImageRetry
}

const DisplayName: FC<DisplayNameProps> = ({
	text,
	lineWidthPx,
	memberOnly,
	isAlone,
	menuImageSrc,
	menuImageRetry,
}) => {
	const { nameSize, nameOnlySize } = memberOnly
		? memberSeatMetrics
		: generalSeatMetrics
	const computeSize = useCallback(
		(measureEm: MeasureEm) =>
			isAlone
				? fitSingleLineSize(
						text,
						lineWidthPx,
						nameOnlySize,
						nameSize,
						measureEm,
					)
				: nameSize,
		[isAlone, text, lineWidthPx, nameOnlySize, nameSize],
	)
	const sizePx = useMeasuredText(seatRegularFontWeight, computeSize)

	const menuImage = menuImageSrc && (
		<Image
			key={menuImageRetry.attempt}
			// 読み込めない間は見せずに読み込み直し、読み込めたらそのまま見せる。
			alt={menuImageRetry.hasFailed ? '' : 'menu item'}
			src={menuImageSrc}
			onError={menuImageRetry.onError}
			onLoad={menuImageRetry.onLoad}
			// 見えない画像は、eager でないと読み込まれない。
			loading={menuImageRetry.hasFailed ? 'eager' : 'lazy'}
			style={menuImageRetry.hasFailed ? { display: 'none' } : undefined}
			unoptimized={isRemoteMenuImage(menuImageSrc)}
			css={memberOnly ? styles.memberMenuImage : styles.generalMenuImage}
			width={30}
			height={30}
		/>
	)
	return (
		<div css={styles.nameRow} style={{ fontSize: styles.seatPx(sizePx) }}>
			{!memberOnly && menuImage}
			<span css={styles.displayName}>{text}</span>
			{memberOnly && menuImage}
		</div>
	)
}

/** メニュー画像と名前の間隔も含めて、名前の幅から差し引く。 */
const MENU_IMAGE_SPACE_PX = 30

const formatDuration = (hours: number, minutes: number): string =>
	hours > 0 ? `${hours}h ${minutes % 60}m` : `${Math.max(minutes, 0)}m`

const SeatBox: FC<SeatProps> = (props) => {
	const { t } = useTranslation()
	const { globalSeatId, isUsed, memberOnly, seatPosition, seatShape } = props
	const seat = isUsed ? props.processingSeat : undefined
	const orderedImageSrc =
		seat && validateString(seat.menu_code)
			? props.menuImageMap.get(seat.menu_code)
			: undefined
	// 読み込めなかった注文の絵は、作業・休憩・再開と更新されても、読み込み直せるまで外したままにする。
	// 利用者・入室時刻・絵の URL のどれかが変わった時点で失敗を忘れ、また出す。
	const menuImageRetry = useImageRetry(
		orderedImageSrc,
		orderedImageSrc &&
			`${seat?.user_id}|${seat?.entered_at?.seconds}|${orderedImageSrc}`,
	)
	if (isUsed && seat === undefined) {
		throw new Error(
			`Seat ${globalSeatId.toString()} is marked used without processingSeat`,
		)
	}

	const metrics = memberOnly ? memberSeatMetrics : generalSeatMetrics
	const seatScale = Math.min(
		seatShape.widthPx / metrics.width,
		seatShape.heightPx / metrics.height,
	)
	const frameStyle = {
		'--seat-scale': seatScale,
		left: `${seatPosition.x}%`,
		top: `${seatPosition.y}%`,
		transform: `rotate(${seatPosition.rotate}deg)`,
		width: `${seatShape.widthPx}px`,
		height: `${seatShape.heightPx}px`,
	}

	if (seat === undefined) {
		return (
			<div css={[styles.seat, styles.vacantSeat]} style={frameStyle}>
				<span
					css={
						memberOnly
							? styles.memberVacantCommand
							: styles.generalVacantCommand
					}
				>
					{`${memberOnly ? '/' : '!'}${globalSeatId}`}
				</span>
			</div>
		)
	}

	const { appearance, work_name: workName } = seat
	const isBreak = seat.state === SeatState.Break
	const numStars = appearance?.num_stars ?? 0
	const showStars = numStars > 0
	const hasWorkName = validateString(workName)
	// 注文した絵は休憩中でも表示する。読み込めない間は外し、名前の幅を戻す。
	const showsMenuImage = orderedImageSrc && !menuImageRetry.hasFailed
	const hasProfileImage =
		memberOnly && validateString(seat.user_profile_image_url)

	// 基準より横長の座席では、その分だけ1行を長くできる。
	const cardWidthPx = seatShape.widthPx / seatScale
	const textWidthPx = memberOnly
		? cardWidthPx -
			memberSeatMetrics.bodyLeft -
			memberSeatMetrics.bodyRight -
			(hasProfileImage
				? memberSeatMetrics.avatarSize + memberSeatMetrics.avatarGap
				: 0)
		: cardWidthPx - 2 * generalSeatMetrics.bodyInlinePadding
	const accentColor = appearance && {
		backgroundColor: appearance.top_bar_color,
	}

	const texts = (
		<>
			{hasWorkName && (
				<WorkName
					text={workName}
					lineWidthPx={textWidthPx}
					memberOnly={memberOnly}
				/>
			)}
			<DisplayName
				text={seat.user_display_name}
				lineWidthPx={textWidthPx - (showsMenuImage ? MENU_IMAGE_SPACE_PX : 0)}
				memberOnly={memberOnly}
				isAlone={!hasWorkName}
				menuImageSrc={orderedImageSrc}
				menuImageRetry={menuImageRetry}
			/>
		</>
	)

	// 一般席は幅が足りないため、★と並ぶときは葉だけにする。
	const showBreakLabel = memberOnly || !showStars

	return (
		<div
			css={[styles.seat, isBreak && styles.breakSeat]}
			style={frameStyle}
			data-seat-state={seat.state}
		>
			<div
				css={[
					memberOnly ? styles.memberSeatNumber : styles.generalSeatNumber,
					!accentColor && styles.plainSeatNumber,
				]}
				style={accentColor ?? undefined}
			>
				<span css={styles.seatNumberText}>{globalSeatId}</span>
			</div>
			{accentColor && (
				<div
					data-testid="seat-accent-bar"
					data-schema-version={appearance.schema_version}
					css={memberOnly ? styles.memberAccentBar : styles.generalAccentBar}
					style={accentColor}
				/>
			)}

			<div css={memberOnly ? styles.memberBadges : styles.generalBadges}>
				{isBreak && (
					<div css={styles.breakBadge} role="img" aria-label={t('seat.break')}>
						<LeafIcon />
						{showBreakLabel && t('seat.break')}
					</div>
				)}
				{showStars && <div css={styles.starsBadge}>{`★×${numStars}`}</div>}
			</div>

			{memberOnly ? (
				<>
					<div css={styles.memberBody}>
						{hasProfileImage && (
							<RetryingImage
								// 前の利用者の絵や失敗を、次の利用者に引き継がない。
								key={`${seat.user_id}|${seat.user_profile_image_url}`}
								alt="profile image"
								css={styles.profileImage}
								src={seat.user_profile_image_url}
								width={memberSeatMetrics.avatarSize}
								height={memberSeatMetrics.avatarSize}
								numImmediateRetries={MAX_IMAGE_RELOAD_ATTEMPTS}
								priority={true}
							/>
						)}
						<div css={styles.memberText}>{texts}</div>
					</div>
					<div css={styles.memberTime}>
						<div css={styles.memberTimeTrack}>
							{props.elapsedRatio !== null && (
								<div
									css={styles.memberTimeProgress}
									data-testid="seat-time-progress"
									style={{
										width: `${100 * props.elapsedRatio}%`,
									}}
								/>
							)}
						</div>
						<div css={styles.memberTimeLabels}>
							<div>
								{props.minutesElapsed !== null &&
									formatDuration(props.hoursElapsed, props.minutesElapsed)}
							</div>
							<div>
								{props.minutesRemaining !== null &&
									t('seat.remaining', {
										time: formatDuration(
											props.hoursRemaining,
											props.minutesRemaining,
										),
									})}
							</div>
						</div>
					</div>
				</>
			) : (
				<div css={styles.generalBody}>{texts}</div>
			)}
		</div>
	)
}

export default SeatBox
