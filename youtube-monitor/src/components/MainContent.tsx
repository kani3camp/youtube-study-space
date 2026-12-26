import { useRouter } from 'next/router'
import { type FC, useEffect, useMemo, useRef, useState } from 'react'
import type { MonitorFirestoreData } from '../hooks/use-monitor-firestore-data'
import { createDesiredMaxSeatsSender } from '../lib/desired-max-seats-sender'
import { getAllRooms } from '../rooms/rooms-config'
import CenterLoading from './CenterLoading'
import {
	buildLayoutPageProps,
	type DerivedRoomState,
	deriveRoomState,
	getQueryPageIndex,
	isSameRoom,
	normalizePageIndex,
	pageDisplayMilliseconds,
} from './main-content-derived'
import RoomPages from './RoomPages'
import type { LayoutPageProps } from './SeatsPage'

type SeatsProps = {
	data: MonitorFirestoreData
	onReadError: (error: unknown) => void
}

type RoomStateResult = {
	roomState: DerivedRoomState | undefined
	error: unknown
}

const Seats: FC<SeatsProps> = ({ data, onReadError }) => {
	const router = useRouter()
	const {
		menuItems,
		seatControlSync,
		generalSeats,
		memberSeats,
		constants,
		workNameTrend,
	} = data
	const [currentPageIndex, setCurrentPageIndex] = useState(0)
	const [maxSeatsSender] = useState(createDesiredMaxSeatsSender)

	const menuImageMap = useMemo(() => {
		const map = new Map<string, string>()
		for (const item of menuItems) {
			map.set(item.code, item.image || '/images/menu_default.svg')
		}
		return map
	}, [menuItems])

	useEffect(() => {
		if (process.env.NEXT_PUBLIC_API_KEY === undefined) {
			console.error(
				'配信画面を表示できません。NEXT_PUBLIC_API_KEY が設定されていません。',
			)
		}
	}, [])

	const { roomState, error: roomStateError } = useMemo<RoomStateResult>(() => {
		if (!constants) {
			return { roomState: undefined, error: undefined }
		}
		try {
			return {
				roomState: deriveRoomState(
					constants,
					generalSeats,
					memberSeats,
					getAllRooms(),
				),
				error: undefined,
			}
		} catch (error) {
			return { roomState: undefined, error }
		}
	}, [constants, generalSeats, memberSeats])

	useEffect(() => {
		if (roomStateError) {
			console.error('failed to review max seats', roomStateError)
			onReadError(roomStateError)
		}
	}, [onReadError, roomStateError])

	useEffect(() => {
		// 届く前の空の一覧や、回線が切れている間の古い値では送らない。送り直しもやめ、
		// サーバーとそろったときの値で改めて決める。
		if (!constants || !roomState || !seatControlSync) {
			maxSeatsSender.request(undefined)
			return
		}
		const { desiredGeneralMaxSeats, desiredMemberMaxSeats } = roomState
		if (
			desiredGeneralMaxSeats === constants.max_seats &&
			desiredMemberMaxSeats === constants.member_max_seats
		) {
			maxSeatsSender.request(undefined)
			return
		}

		console.log('sending request to change max_seats')
		console.log(`general: ${constants.max_seats} => ${desiredGeneralMaxSeats}`)
		console.log(
			`members-only: ${constants.member_max_seats} => ${desiredMemberMaxSeats}`,
		)
		maxSeatsSender.request(
			{ general: desiredGeneralMaxSeats, member: desiredMemberMaxSeats },
			seatControlSync,
		)
	}, [seatControlSync, constants, maxSeatsSender, roomState])

	useEffect(() => () => maxSeatsSender.request(undefined), [maxSeatsSender])

	const membershipEnabled = constants?.youtube_membership_enabled ?? false
	const pageCount =
		(roomState?.generalLayouts.length ?? 0) +
		(membershipEnabled ? (roomState?.memberLayouts.length ?? 0) : 0)
	const displayedPageIndex = normalizePageIndex(currentPageIndex, pageCount)
	const pageProps = useMemo(
		() =>
			buildLayoutPageProps({
				generalLayouts: roomState?.generalLayouts ?? [],
				memberLayouts: roomState?.memberLayouts ?? [],
				generalSeats,
				memberSeats,
				membershipEnabled,
				menuImageMap,
				displayedPageIndex,
			}),
		[
			displayedPageIndex,
			generalSeats,
			memberSeats,
			membershipEnabled,
			menuImageMap,
			roomState,
		],
	)

	const queryPage = router.query.page
	useEffect(() => {
		const queryPageIndex = getQueryPageIndex(queryPage, pageCount)
		if (queryPageIndex !== undefined) {
			setCurrentPageIndex(queryPageIndex)
		}
	}, [pageCount, queryPage])

	// 表示時間は「その部屋を表示し始めた時点」の着席状況で決め、次へ切り替える時刻を保持する。
	// 座席の更新や部屋の増減があっても、同じ部屋を表示している間は切り替える時刻を変えない。
	// 部屋の増減で表示中の部屋が入れ替わったときは、新しい部屋の着席状況で決め直す。
	const displayedPage = pageProps[displayedPageIndex]
	const queryPageIndex = getQueryPageIndex(queryPage, pageCount)
	const shownRoomRef = useRef<{ page: LayoutPageProps; switchAt: number }>(
		undefined,
	)
	useEffect(() => {
		// ?page= の固定表示と、切り替え先のないページ数では切り替えない。
		if (!displayedPage || queryPageIndex !== undefined || pageCount <= 1) {
			shownRoomRef.current = undefined
			return
		}
		if (
			!shownRoomRef.current ||
			!isSameRoom(shownRoomRef.current.page, displayedPage)
		) {
			shownRoomRef.current = {
				page: displayedPage,
				switchAt: performance.now() + pageDisplayMilliseconds(displayedPage),
			}
		}
		const id = setTimeout(() => {
			setCurrentPageIndex((displayedPageIndex + 1) % pageCount)
		}, shownRoomRef.current.switchAt - performance.now())
		return () => {
			clearTimeout(id)
		}
	}, [displayedPage, displayedPageIndex, pageCount, queryPageIndex])

	useEffect(() => {
		console.log('[currentPageIndex]:', displayedPageIndex)
	}, [displayedPageIndex])

	const allSeats = useMemo(
		() => generalSeats.concat(memberSeats),
		[generalSeats, memberSeats],
	)

	if (pageProps.length > 0) {
		return (
			<RoomPages
				pages={pageProps}
				currentPageIndex={displayedPageIndex}
				isPinned={queryPageIndex !== undefined}
				seats={allSeats}
				workNameTrend={workNameTrend}
				menuImageMap={menuImageMap}
			/>
		)
	}
	return <CenterLoading />
}

export default Seats
