/** @jsxImportSource @emotion/react */

import Image from 'next/image'
import { useTranslation } from 'next-i18next/pages'
import {
	type FC,
	type SyntheticEvent,
	useCallback,
	useLayoutEffect,
	useMemo,
	useRef,
	useState,
} from 'react'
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
import RankBadge from './RankBadge'
import { SeatState } from './SeatsPage'

export type SeatProps = {
	globalSeatId: number
	isUsed: boolean
	memberOnly: boolean
	hoursRemaining: number
	minutesRemaining: number
	hoursElapsed: number
	minutesElapsed: number
	/** 予定の時間のうち、過ぎた割合（0〜1） */
	elapsedRatio: number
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

/** 同一画像の読み込み失敗時に再試行する最大回数 */
export const MAX_IMAGE_RELOAD_ATTEMPTS = 3

/**
 * 画像の読み込み失敗時に、キャッシュバスター付きで再試行するハンドラを作る。
 * 画像ごとの再試行回数が上限に達したら、それ以上は再試行しない。
 * 読み込みに成功した画像の回数は onLoad で戻し、長時間の稼働中に一時的な失敗が
 * 積み重なっても再試行できるようにする。
 */
export function createImageReloader(
	maxAttempts: number = MAX_IMAGE_RELOAD_ATTEMPTS,
) {
	const attempts = new Map<string, number>()
	return {
		onError: (
			event: SyntheticEvent<HTMLImageElement, Event>,
			imageSrc: string,
		): void => {
			const attempted = attempts.get(imageSrc) ?? 0
			if (attempted >= maxAttempts) {
				console.error(`giving up loading image: ${imageSrc}`)
				return
			}
			attempts.set(imageSrc, attempted + 1)
			console.error(`retrying to load image... ${imageSrc}`)
			// next/image が付ける srcset が残っていると、ブラウザは src を候補にしない。
			event.currentTarget.removeAttribute('srcset')
			event.currentTarget.src = `${imageSrc}?${Date.now().toString()}`
		},
		onLoad: (imageSrc: string): void => {
			attempts.delete(imageSrc)
		},
	}
}

type ProfileImageProps = {
	src: string
}

/**
 * プロフィール画像。再試行回数はこのコンポーネントが持つため、
 * 呼び出し側は利用者と src を key に渡し、利用者の交代や退室で回数を破棄する。
 */
const ProfileImage: FC<ProfileImageProps> = ({ src }) => {
	const reloadImage = useMemo(() => createImageReloader(), [])
	return (
		<Image
			alt="profile image"
			css={styles.profileImage}
			src={src}
			width={memberSeatMetrics.avatarSize}
			height={memberSeatMetrics.avatarSize}
			onError={(event) => reloadImage.onError(event, src)}
			onLoad={() => reloadImage.onLoad(src)}
			priority={true}
		/>
	)
}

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
			css={[styles.workName, !isTruncated && styles.descenderSpace]}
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
	/** 注文の絵を読み込めなかったとき。呼び出し側が絵を外し、名前の幅を戻す。 */
	onMenuImageError: () => void
}

const DisplayName: FC<DisplayNameProps> = ({
	text,
	lineWidthPx,
	memberOnly,
	isAlone,
	menuImageSrc,
	onMenuImageError,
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
			alt="menu item"
			src={menuImageSrc}
			onError={onMenuImageError}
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
	// 読み込みに失敗した注文の絵（利用者, 入室時刻, 絵の URL）。同じ入室の間は、作業・休憩・再開と
	// 更新されても外したままにする。どれかが変わった時点で忘れ、次からはまた出す。
	const menuImageKey =
		seat && `${seat.user_id}|${seat.entered_at.seconds}|${orderedImageSrc}`
	const [failedMenuImage, setFailedMenuImage] = useState<string>()
	if (failedMenuImage !== undefined && failedMenuImage !== menuImageKey) {
		setFailedMenuImage(undefined)
	}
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
	const showRank = appearance.rank_visible
	const showStars = !showRank && appearance.num_stars > 0
	const hasWorkName = validateString(workName)
	// 注文した絵は休憩中でも表示する。読み込めなかった絵は外し、名前の幅を戻す。
	const menuImageSrc =
		failedMenuImage === menuImageKey ? undefined : orderedImageSrc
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
	const accentColor = { backgroundColor: appearance.top_bar_color }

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
				lineWidthPx={textWidthPx - (menuImageSrc ? MENU_IMAGE_SPACE_PX : 0)}
				memberOnly={memberOnly}
				isAlone={!hasWorkName}
				menuImageSrc={menuImageSrc}
				onMenuImageError={() => setFailedMenuImage(menuImageKey)}
			/>
		</>
	)

	// 一般席は幅が足りないため、ランクや★と並ぶときは葉だけにする。
	const showBreakLabel = memberOnly || !(showRank || showStars)

	return (
		<div
			css={[styles.seat, isBreak && styles.breakSeat]}
			style={frameStyle}
			data-seat-state={seat.state}
		>
			<div
				css={memberOnly ? styles.memberSeatNumber : styles.generalSeatNumber}
				style={accentColor}
			>
				<span css={styles.seatNumberText}>{globalSeatId}</span>
			</div>
			<div
				data-testid="seat-accent-bar"
				data-schema-version={appearance.schema_version}
				css={memberOnly ? styles.memberAccentBar : styles.generalAccentBar}
				style={accentColor}
			/>

			<div css={memberOnly ? styles.memberBadges : styles.generalBadges}>
				{isBreak && (
					<div css={styles.breakBadge} role="img" aria-label={t('seat.break')}>
						<LeafIcon />
						{showBreakLabel && t('seat.break')}
					</div>
				)}
				{showStars && (
					<div css={styles.starsBadge}>{`★×${appearance.num_stars}`}</div>
				)}
				{showRank && <RankBadge rank={appearance.rank} />}
			</div>

			{memberOnly ? (
				<>
					<div css={styles.memberBody}>
						{hasProfileImage && (
							<ProfileImage
								key={`${seat.user_id}|${seat.user_profile_image_url}`}
								src={seat.user_profile_image_url}
							/>
						)}
						<div css={styles.memberText}>{texts}</div>
					</div>
					<div css={styles.memberTime}>
						<div css={styles.memberTimeTrack}>
							<div
								css={styles.memberTimeProgress}
								data-testid="seat-time-progress"
								style={{
									width: `${100 * props.elapsedRatio}%`,
								}}
							/>
						</div>
						<div css={styles.memberTimeLabels}>
							<div>
								{formatDuration(props.hoursElapsed, props.minutesElapsed)}
							</div>
							<div>
								{t('seat.remaining', {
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
