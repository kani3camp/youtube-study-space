import { useRouter } from 'next/router'
import { type FC, useEffect, useMemo, useRef, useState } from 'react'
import type { MonitorFirestoreData } from '../hooks/use-monitor-firestore-data'
import api from '../lib/api-config'
import fetcher from '../lib/fetcher'
import { getAllRooms } from '../rooms/rooms-config'
import type { SetDesiredMaxSeatsResponse } from '../types/api'
import CenterLoading from './CenterLoading'
import {
	buildLayoutPageProps,
	type DerivedRoomState,
	deriveRoomState,
	getQueryPageIndex,
	normalizePageIndex,
	pageDisplayMilliseconds,
} from './main-content-derived'
import RoomPages from './RoomPages'

type SeatsProps = {
	data: MonitorFirestoreData
	onReadError: (error: unknown) => void
}

type RoomStateResult = {
	roomState: DerivedRoomState | undefined
	error: unknown
}

const requestMaxSeatsUpdate = async (
	desiredGeneralMaxSeats: number,
	desiredMemberMaxSeats: number,
) => {
	// fetcher は設定不足のとき Promise を返す前に例外を投げるため、try で囲む。
	// 席数変更の失敗は Firestore の読み取りエラーとして扱わず、購読と表示を続ける。
	try {
		await fetcher<SetDesiredMaxSeatsResponse>(api.setDesiredMaxSeats, {
			method: 'POST',
			body: JSON.stringify({
				desired_max_seats: desiredGeneralMaxSeats,
				desired_member_max_seats: desiredMemberMaxSeats,
			}),
		})
		console.log('request succeeded')
	} catch (error) {
		console.error('request failed', error)
	}
}

const Seats: FC<SeatsProps> = ({ data, onReadError }) => {
	const router = useRouter()
	const { menuItems, generalSeats, memberSeats, constants, workNameTrend } =
		data
	const [currentPageIndex, setCurrentPageIndex] = useState(0)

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
		if (!constants || !roomState) {
			return
		}
		const { desiredGeneralMaxSeats, desiredMemberMaxSeats } = roomState
		if (
			desiredGeneralMaxSeats === constants.max_seats &&
			desiredMemberMaxSeats === constants.member_max_seats
		) {
			return
		}

		console.log('sending request to change max_seats')
		console.log(`general: ${constants.max_seats} => ${desiredGeneralMaxSeats}`)
		console.log(
			`members-only: ${constants.member_max_seats} => ${desiredMemberMaxSeats}`,
		)
		void requestMaxSeatsUpdate(desiredGeneralMaxSeats, desiredMemberMaxSeats)
	}, [constants, roomState])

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

	// 表示時間は「そのページを表示し始めた時点」の着席状況で決める。座席が更新されても
	// タイマーを引き直さないため、更新が続いても切り替えは止まらない。表示中に着席・
	// 退室があっても、そのページの残り時間は変わらない。
	const displayedPageRef = useRef(pageProps[displayedPageIndex])
	useEffect(() => {
		displayedPageRef.current = pageProps[displayedPageIndex]
	}, [displayedPageIndex, pageProps])

	const queryPageIndex = getQueryPageIndex(queryPage, pageCount)
	useEffect(() => {
		// ?page= の固定表示と、切り替え先のないページ数では切り替えない。
		if (queryPageIndex !== undefined || pageCount <= 1) {
			return
		}
		const id = setTimeout(() => {
			setCurrentPageIndex((displayedPageIndex + 1) % pageCount)
		}, pageDisplayMilliseconds(displayedPageRef.current))
		return () => {
			clearTimeout(id)
		}
	}, [displayedPageIndex, pageCount, queryPageIndex])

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
				seats={allSeats}
				workNameTrend={workNameTrend}
				menuImageMap={menuImageMap}
			/>
		)
	}
	return <CenterLoading />
}

export default Seats
