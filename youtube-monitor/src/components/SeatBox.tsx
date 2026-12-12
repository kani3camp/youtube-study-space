/** @jsxImportSource @emotion/react */
import { css } from '@emotion/react'
import Image from 'next/image'
import {
	type FC,
	type SyntheticEvent,
	useEffect,
	useMemo,
	useState,
} from 'react'
import { validateString } from '../lib/common'
import { Constants } from '../lib/constants'
import { fontFamily } from '../lib/fonts'
import * as styles from '../styles/SeatBox.styles'
import {
	seatDisplayNameFontWeight,
	seatWorkNameTextFontWeight,
} from '../styles/seatBoxFontWeights'
import {
	seatBodyHorizontalPaddingEm,
	seatBorderWidthPx,
} from '../styles/seatBoxMetrics'
import type { Seat } from '../types/api'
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
	seatFontSizePx: number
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
	size: number
}

/**
 * プロフィール画像。再試行回数はこのコンポーネントが持つため、
 * 呼び出し側は利用者と src を key に渡し、利用者の交代や退室で回数を破棄する。
 */
const ProfileImage: FC<ProfileImageProps> = ({ src, size }) => {
	const reloadImage = useMemo(() => createImageReloader(), [])
	return (
		<Image
			alt="profile image"
			css={styles.profileImage}
			src={src}
			width={size}
			height={size}
			onError={(event) => reloadImage.onError(event, src)}
			onLoad={() => reloadImage.onLoad(src)}
			priority={true}
		/>
	)
}

let measureTextContext: CanvasRenderingContext2D | null | undefined

/** Test helper: reset the cached canvas context between isolated render checks. */
export function resetMeasureTextContextForTest(): void {
	measureTextContext = undefined
}

function getMeasureTextContext(): CanvasRenderingContext2D | null {
	if (typeof document === 'undefined') {
		return null
	}
	if (measureTextContext === undefined) {
		const canvas = document.createElement('canvas')
		measureTextContext = canvas.getContext('2d')
	}
	return measureTextContext
}

/** 座席の左右 border と seatBody の左右 padding を除いた、コンテンツの横幅 */
function generalSeatInnerContentWidthPx(
	seatWidthPx: number,
	seatFontSizePx: number,
): number {
	const horizontalBorderPx = 2 * seatBorderWidthPx
	const horizontalPaddingPx = 2 * seatBodyHorizontalPaddingEm * seatFontSizePx
	return Math.max(1, seatWidthPx - horizontalBorderPx - horizontalPaddingPx)
}

/** 一般席の1行テキストを座席幅に収める（作業名がある場合は作業名、ない場合は表示名を収める） */
function fitGeneralSeatLineFontSizePx(
	text: string,
	seatFontSizePx: number,
	lineWidthPx: number,
	fontWeight: number,
	baseEm = 0.8,
	minEm = 0.5,
): number {
	let fontSizePx = seatFontSizePx * baseEm
	if (text === '') {
		return fontSizePx
	}
	const context = getMeasureTextContext()
	if (context) {
		context.font = `${fontWeight} ${fontSizePx.toString()}px ${fontFamily}`
		const metrics = context.measureText(text)
		if (metrics.width > lineWidthPx) {
			fontSizePx *= lineWidthPx / metrics.width
			fontSizePx *= 0.95 // 計測値どおりだと収まりきらないため、少し余裕を持って縮小する
			if (fontSizePx < seatFontSizePx * minEm) {
				fontSizePx = seatFontSizePx * minEm
			}
		}
	}
	return fontSizePx
}

type GeneralSeatFontMeasurementState = {
	key: string
	value: number | null
}

function useFittedGeneralSeatLineFontSizePx({
	enabled,
	text,
	seatFontSizePx,
	lineWidthPx,
	fontWeight,
	baseEm,
	minEm,
}: {
	enabled: boolean
	text: string
	seatFontSizePx: number
	lineWidthPx: number
	fontWeight: number
	baseEm: number
	minEm: number
}): number {
	const initialFontSizePx = seatFontSizePx * baseEm
	const measurementKey = [
		enabled ? '1' : '0',
		text,
		seatFontSizePx.toString(),
		lineWidthPx.toString(),
		fontWeight.toString(),
		baseEm.toString(),
		minEm.toString(),
	].join('|')
	const [measurementState, setMeasurementState] =
		useState<GeneralSeatFontMeasurementState>({
			key: measurementKey,
			value: null,
		})
	const measuredFontSizePx =
		measurementState.key === measurementKey ? measurementState.value : null

	useEffect(() => {
		if (!enabled) {
			return
		}

		const measureFontSizePx = () =>
			fitGeneralSeatLineFontSizePx(
				text,
				seatFontSizePx,
				lineWidthPx,
				fontWeight,
				baseEm,
				minEm,
			)
		const updateMeasuredFontSize = () => {
			setMeasurementState({
				key: measurementKey,
				value: measureFontSizePx(),
			})
		}

		updateMeasuredFontSize()

		if (typeof document === 'undefined' || document.fonts === undefined) {
			return
		}

		let cancelled = false
		void document.fonts.ready.then(() => {
			if (cancelled) {
				return
			}
			updateMeasuredFontSize()
		})

		return () => {
			cancelled = true
		}
	}, [
		enabled,
		measurementKey,
		text,
		seatFontSizePx,
		lineWidthPx,
		fontWeight,
		baseEm,
		minEm,
	])

	return enabled ? (measuredFontSizePx ?? initialFontSizePx) : initialFontSizePx
}

const SeatBox: FC<SeatProps> = (props) => {
	const processingSeat = props.isUsed ? props.processingSeat : undefined
	if (props.isUsed && processingSeat === undefined) {
		throw new Error(
			`Seat ${props.globalSeatId.toString()} is marked used without processingSeat`,
		)
	}

	const workName = processingSeat?.work_name ?? ''
	const isBreak = processingSeat?.state === SeatState.Break
	const displayName = processingSeat?.user_display_name ?? ''
	const menuCode = processingSeat?.menu_code ?? ''
	const appearance = processingSeat?.appearance
	const numStars = appearance?.num_stars ?? 0
	const showRankBadge = appearance?.rank_visible ?? false
	const profileImageUrl = processingSeat?.user_profile_image_url ?? ''
	const currentWorkName = workName
	const hasWorkName = currentWorkName !== ''
	const hasMemberWorkName = props.memberOnly && validateString(currentWorkName)
	const menuImageSrc =
		processingSeat && !isBreak && validateString(menuCode)
			? props.menuImageMap.get(menuCode)
			: undefined
	const hasProfileImage =
		processingSeat !== undefined &&
		props.memberOnly &&
		validateString(profileImageUrl)
	const profileImageSize = hasMemberWorkName
		? Constants.memberSmallIconSize
		: Constants.memberBigIconSize

	const remainingLabel =
		props.hoursRemaining > 0
			? `あと${props.hoursRemaining}h ${props.minutesRemaining % 60}m`
			: `あと${Math.max(props.minutesRemaining, 0)}m`
	const elapsedLabel =
		props.hoursElapsed > 0
			? `${props.hoursElapsed}h ${props.minutesElapsed % 60}m`
			: `${Math.max(props.minutesElapsed, 0)}m`
	const accentBarStyle = appearance
		? css`
				background-color: ${appearance.top_bar_color};
				mask-image: linear-gradient(
					rgba(0, 0, 0, 1) 0%,
					rgba(0, 0, 0, 0.5) 30%,
					rgba(0, 0, 0, 0) 100%
				);
			`
		: css`
				background-color: rgba(0, 0, 0, 0);
			`

	const seatIdLabel = props.isUsed
		? `${props.globalSeatId}`
		: props.memberOnly
			? `/${props.globalSeatId}`
			: `!${props.globalSeatId}`

	const generalInnerContentWidthPx = generalSeatInnerContentWidthPx(
		props.seatShape.widthPx,
		props.seatFontSizePx,
	)
	const generalSeatCanAutoFit = props.isUsed && !props.memberOnly

	// 文字幅に応じて作業名のフォントサイズを調整。
	// 下限は同席のユーザー名と同じ 0.63 em に揃える（これ以上は縮めず ellipsis に任せる）。
	const generalWorkNameFontSizePx = useFittedGeneralSeatLineFontSizePx({
		enabled: generalSeatCanAutoFit && hasWorkName,
		text: currentWorkName,
		seatFontSizePx: props.seatFontSizePx,
		lineWidthPx: generalInnerContentWidthPx,
		fontWeight: seatWorkNameTextFontWeight,
		baseEm: 0.95,
		minEm: 0.63,
	})

	// メンバー席・空席では使わない（一般席ブロック内でのみ参照）。0 は未使用プレースホルダ。
	const generalDisplayNameAutoFontSizePx = useFittedGeneralSeatLineFontSizePx({
		enabled: generalSeatCanAutoFit && !hasWorkName,
		text: displayName,
		seatFontSizePx: props.seatFontSizePx,
		lineWidthPx: generalInnerContentWidthPx,
		fontWeight: seatDisplayNameFontWeight,
		baseEm: 0.8,
		minEm: 0.5,
	})
	const generalDisplayNameFontSizePx = generalSeatCanAutoFit
		? hasWorkName
			? props.seatFontSizePx * 0.63
			: generalDisplayNameAutoFontSizePx
		: 0

	return (
		<div
			key={props.globalSeatId}
			css={styles.seat}
			style={{
				left: `${props.seatPosition.x}%`,
				top: `${props.seatPosition.y}%`,
				transform: `rotate(${props.seatPosition.rotate}deg)`,
				width: `${props.seatShape.widthPx}px`,
				height: `${props.seatShape.heightPx}px`,
				fontSize: `${props.seatFontSizePx}px`,
				backgroundColor: props.isUsed
					? Constants.seatBackgroundColor
					: Constants.vacantSeatBackgroundColor,
			}}
		>
			{/* Accent Bar */}
			{appearance && (
				<div
					data-testid="seat-accent-bar"
					data-schema-version={appearance.schema_version}
					css={[styles.accentBar, accentBarStyle]}
					style={{
						height: `${Math.max(
							18,
							Math.round(props.seatShape.heightPx / 5),
						)}px`,
					}}
				/>
			)}

			{/* ★Mark */}
			{!showRankBadge && numStars > 0 && (
				<div
					css={styles.starsBadge}
					style={{
						fontSize: `${props.seatFontSizePx * 0.45}px`,
					}}
				>
					{`★×${numStars}`}
				</div>
			)}

			<div css={styles.seatBody}>
				{props.isUsed && (
					<div css={styles.headerRow}>
						<div css={styles.headerLeft}>
							<div
								css={
									props.memberOnly ? styles.memberSeatId : styles.generalSeatId
								}
							>
								{seatIdLabel}
							</div>

							{isBreak && (
								<div
									css={styles.breakBadge}
									style={{
										fontSize: `${props.seatFontSizePx * 0.45}px`,
										borderRadius: `${props.seatFontSizePx / 2}px`,
										padding: `${props.seatFontSizePx * 0.08}px ${props.seatFontSizePx * 0.18}px`,
									}}
								>
									休み
								</div>
							)}

							{menuImageSrc && !isBreak && (
								<Image
									alt="menu item"
									src={menuImageSrc}
									css={styles.menuItem}
									width={Math.ceil(props.seatFontSizePx * 1.0)}
									height={Math.ceil(props.seatFontSizePx * 1.0)}
								/>
							)}
						</div>

						{showRankBadge && appearance && (
							<RankBadge
								rank={appearance.rank}
								fontSizePx={
									props.seatFontSizePx * (props.memberOnly ? 0.68 : 0.6)
								}
							/>
						)}
					</div>
				)}

				{props.isUsed ? (
					props.memberOnly ? (
						<>
							<div css={styles.memberContent}>
								<div css={styles.memberMain}>
									{/* work name */}
									{hasWorkName && (
										<div css={styles.memberWorkNameFrame}>
											<div
												css={styles.memberWorkName}
												style={{ fontSize: `${props.seatFontSizePx * 0.93}px` }}
											>
												{currentWorkName}
											</div>
										</div>
									)}

									{/* identity */}
									<div css={styles.memberIdentityRow}>
										{hasProfileImage && (
											<ProfileImage
												key={`${processingSeat.user_id}|${profileImageUrl}`}
												src={profileImageUrl}
												size={profileImageSize}
											/>
										)}
										<div
											css={styles.memberDisplayName}
											style={{
												fontSize: `${props.seatFontSizePx * (hasWorkName ? 0.63 : 0.78)}px`,
											}}
										>
											{displayName}
										</div>
									</div>
								</div>
							</div>

							{/* time elapsed */}
							<div css={styles.timeElapsed}>{elapsedLabel}</div>

							{/* time remaining */}
							<div css={styles.timeRemaining}>{remainingLabel}</div>
						</>
					) : (
						<div css={styles.generalContent}>
							{hasWorkName && (
								<div
									css={styles.generalWorkName}
									style={{ fontSize: `${generalWorkNameFontSizePx}px` }}
								>
									{currentWorkName}
								</div>
							)}
							<div
								css={styles.generalDisplayName}
								style={{ fontSize: `${generalDisplayNameFontSizePx}px` }}
							>
								{displayName}
							</div>
						</div>
					)
				) : (
					<div css={styles.emptyContent}>
						<div
							css={styles.emptySeatCommand}
							style={{
								fontSize: `${props.seatFontSizePx * (props.memberOnly ? 1.75 : 1.65)}px`,
							}}
						>
							{seatIdLabel}
						</div>
					</div>
				)}
			</div>
		</div>
	)
}

export default SeatBox
