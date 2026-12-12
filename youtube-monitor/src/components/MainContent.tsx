import {
	collection,
	doc,
	getFirestore,
	onSnapshot,
	query,
	Timestamp,
} from 'firebase/firestore'
import { useRouter } from 'next/router'
import { type FC, useEffect, useMemo, useState } from 'react'
import api from '../lib/api-config'
import { useInterval } from '../lib/common'
import { Constants } from '../lib/constants'
import fetcher from '../lib/fetcher'
import {
	firestoreConstantsConverter,
	firestoreSeatConverter,
	firestoreWorkNameTrendConverter,
	getFirebaseApp,
} from '../lib/firestore'
import {
	handleConstantsSnapshot,
	handleSeatsSnapshot,
	handleWorkNameTrendSnapshot,
} from '../lib/snapshot-handlers'
import {
	buildRoomLayouts,
	desiredMaxSeatsByVacancyRate,
	desiredMemberMaxSeats,
} from '../rooms/max-seats'
import {
	getAllRooms,
	numSeatsInGeneralAllBasicRooms,
	numSeatsInMemberAllBasicRooms,
} from '../rooms/rooms-config'
import { mainContent } from '../styles/MainContent.styles'
import type {
	Menu,
	Seat,
	SetDesiredMaxSeatsResponse,
	WorkNameTrend,
} from '../types/api'
import type { RoomLayout } from '../types/room-layout'
import CenterLoading from './CenterLoading'
import Message from './Message'
import SeatsPage, { type LayoutPageProps } from './SeatsPage'
import TickerBoard from './TickerBoard'

const PAGING_INTERVAL_MSEC = Constants.pagingIntervalSeconds * 1000

type SeatsProps = {
	menuItems: Menu[]
	onReadError: (error: unknown) => void
}

const Seats: FC<SeatsProps> = ({ menuItems, onReadError }) => {
	const router = useRouter()

	const [latestGeneralSeats, setLatestGeneralSeats] = useState<Seat[]>([])
	const [latestMemberSeats, setLatestMemberSeats] = useState<Seat[]>([])
	const [latestGeneralMaxSeats, setLatestGeneralMaxSeats] = useState<number>()
	const [latestMemberMaxSeats, setLatestMemberMaxSeats] = useState<number>()
	const [latestMinVacancyRate, setLatestMinVacancyRate] = useState<number>()
	const [currentPageIndex, setCurrentPageIndex] = useState<number>(0)
	const [latestGeneralLayouts, setGeneralLayouts] = useState<RoomLayout[]>([])
	const [latestMemberLayouts, setMemberLayouts] = useState<RoomLayout[]>([])
	const [pageProps, setPageProps] = useState<LayoutPageProps[]>([])
	const [latestYoutubeMembershipEnabled, setLatestYoutubeMembershipEnabled] =
		useState<boolean>()
	const [latestFixedMaxSeatsEnabled, setLatestFixedMaxSeatsEnabled] =
		useState<boolean>()
	const [latestWorkNameTrend, setLatestWorkNameTrend] = useState<WorkNameTrend>(
		{
			ranking: [],
			ranked_at: Timestamp.now(),
		},
	)

	// menu_codeから画像URLへのマッピングを作成
	const menuImageMap = useMemo(() => {
		const map = new Map<string, string>()
		for (const item of menuItems) {
			map.set(item.code, item.image || '/images/menu_default.svg')
		}
		return map
	}, [menuItems])

	// biome-ignore lint/correctness/useExhaustiveDependencies: initFirestore は初期化時のみ呼ぶ意図的な設計
	useEffect(() => {
		if (process.env.NEXT_PUBLIC_API_KEY === undefined) {
			console.error(
				'配信画面を表示できません。NEXT_PUBLIC_API_KEY が設定されていません。',
			)
		}

		return initFirestore()
	}, [onReadError])

	useInterval(() => {
		refreshPageIndex()
	}, PAGING_INTERVAL_MSEC)

	// biome-ignore lint/correctness/useExhaustiveDependencies: changePage は引数の currentPageIndex のみで十分
	useEffect(() => {
		console.log('[currentPageIndex]:', currentPageIndex)
		changePage(currentPageIndex)
	}, [currentPageIndex])

	/**
	 * URLのクエリパラメータにpageが指定されており、かつ座席データも読み込めていたらそのページを表示する。
	 */
	// biome-ignore lint/correctness/useExhaustiveDependencies: getQueryPageIndex の依存は設計上 router と pageProps.length に限定
	useEffect(() => {
		if (router && pageProps.length > 0) {
			if (router.query.page !== undefined) {
				const queryPageIndex = getQueryPageIndex()
				if (queryPageIndex !== undefined) {
					setCurrentPageIndex(queryPageIndex)
				}
			}
		}
	}, [router, pageProps.length])

	/**
	 * 入室状況もしくはレイアウト編成に変更があったら、全ページを更新する。
	 */
	// biome-ignore lint/correctness/useExhaustiveDependencies: これらの依存関係は意図的に指定
	useEffect(() => {
		updatePageProps()
	}, [
		latestGeneralSeats,
		latestMemberSeats,
		latestGeneralLayouts,
		latestMemberLayouts,
		menuImageMap,
	])

	/**
	 * 入室状況やシステム設定が変更されたら、座席数を見直す。
	 * システム設定（max_seats, min_vacancy_rate等）は、システム管理者が手動で更新しない限り初期化時のみ変更される。
	 */
	// biome-ignore lint/correctness/useExhaustiveDependencies: これらの依存関係は意図的に指定
	useEffect(() => {
		reviewMaxSeats().catch((error: unknown) => {
			console.error('failed to review max seats', error)
			onReadError(error)
		})
	}, [
		latestGeneralSeats,
		latestMemberSeats,
		latestGeneralMaxSeats,
		latestMemberMaxSeats,
		latestMinVacancyRate,
		latestYoutubeMembershipEnabled,
		latestFixedMaxSeatsEnabled,
	])

	const getQueryPageIndex = (): number | undefined => {
		const queryPageNum = router.query.page
		console.debug('queryPageNum:', queryPageNum)
		if (
			queryPageNum !== undefined &&
			Number(queryPageNum) > 0 &&
			Number(queryPageNum) <= pageProps.length
		) {
			return Number(queryPageNum) - 1
		}
		return undefined
	}

	const refreshPageIndex = () => {
		if (pageProps.length > 0) {
			const queryPageIndex: number | undefined = getQueryPageIndex()
			if (queryPageIndex !== undefined) {
				setCurrentPageIndex(queryPageIndex)
			} else {
				const newPageIndex = (currentPageIndex + 1) % pageProps.length
				setCurrentPageIndex(newPageIndex)
			}
		}
	}

	const initFirestore = (): (() => void) => {
		const app = getFirebaseApp()
		const db = getFirestore(app)

		const constantsConverter = firestoreConstantsConverter
		const seatConverter = firestoreSeatConverter
		const workNameTrendConverter = firestoreWorkNameTrendConverter

		const generalSeatsQuery = query(collection(db, 'seats')).withConverter(
			seatConverter,
		)
		const unsubscribers = [
			onSnapshot(
				generalSeatsQuery,
				(querySnapshot) =>
					handleSeatsSnapshot(
						querySnapshot,
						setLatestGeneralSeats,
						onReadError,
					),
				onReadError,
			),
		]
		const memberSeatsQuery = query(
			collection(db, 'member-seats'),
		).withConverter(seatConverter)
		unsubscribers.push(
			onSnapshot(
				memberSeatsQuery,
				(querySnapshot) =>
					handleSeatsSnapshot(querySnapshot, setLatestMemberSeats, onReadError),
				onReadError,
			),
		)

		const workNameTrendQuery = query(
			collection(db, 'work-name-trend'),
		).withConverter(workNameTrendConverter)
		unsubscribers.push(
			onSnapshot(
				workNameTrendQuery,
				(querySnapshot) =>
					handleWorkNameTrendSnapshot(
						querySnapshot,
						setLatestWorkNameTrend,
						onReadError,
					),
				onReadError,
			),
		)

		unsubscribers.push(
			onSnapshot(
				doc(db, 'config', 'constants').withConverter(constantsConverter),
				(snapshot) =>
					handleConstantsSnapshot(
						snapshot,
						(constants) => {
							setLatestGeneralMaxSeats(constants.max_seats)
							setLatestMemberMaxSeats(constants.member_max_seats)
							setLatestMinVacancyRate(constants.min_vacancy_rate)
							setLatestYoutubeMembershipEnabled(
								constants.youtube_membership_enabled,
							)
							setLatestFixedMaxSeatsEnabled(constants.fixed_max_seats_enabled)
						},
						onReadError,
					),
				onReadError,
			),
		)

		return () => {
			for (const unsubscribe of unsubscribers) {
				unsubscribe()
			}
		}
	}

	/**
	 * Changes the page to be displayed.
	 * @param pageIndex The index number of the page you want to display next (starting from 0)
	 */
	const changePage = (pageIndex: number) => {
		const snapshotPageProps = [...pageProps]
		const currentPageIndex =
			pageIndex + 1 > snapshotPageProps.length ? 0 : pageIndex
		const newPageProps: LayoutPageProps[] = snapshotPageProps.map(
			(page, index) => {
				if (index === currentPageIndex) {
					page.display = true
				} else {
					page.display = false
				}
				return page
			},
		)
		setPageProps(newPageProps)
	}

	const layoutPagesMemo = useMemo(
		() =>
			pageProps.map((pageProp) => (
				<SeatsPage
					key={`${pageProp.memberOnly ? 'member' : 'general'}-${pageProp.firstSeatId}`}
					firstSeatId={pageProp.firstSeatId}
					roomLayout={pageProp.roomLayout}
					usedSeats={pageProp.usedSeats}
					display={pageProp.display}
					memberOnly={pageProp.memberOnly}
					menuImageMap={menuImageMap}
				/>
			)),
		[pageProps, menuImageMap],
	)

	/**
	 * 座席数の見直しを行う。
	 * 座席数の増減が必要な場合は、APIにリクエストを送信し、ルーム数を調整する。
	 */
	const reviewMaxSeats = async () => {
		// 関数の開始時にすべての状態のスナップショットを取る
		const snapshotGeneralMaxSeats = latestGeneralMaxSeats
		const snapshotGeneralSeats = [...latestGeneralSeats]
		const snapshotMemberMaxSeats = latestMemberMaxSeats
		const snapshotMemberSeats = [...latestMemberSeats]
		const snapshotMinVacancyRate = latestMinVacancyRate
		const snapshotMembershipEnabled = latestYoutubeMembershipEnabled
		const snapshotFixedMaxSeatsEnabled = latestFixedMaxSeatsEnabled

		if (
			snapshotGeneralMaxSeats === undefined ||
			snapshotMemberMaxSeats === undefined ||
			snapshotMinVacancyRate === undefined ||
			snapshotMembershipEnabled === undefined ||
			snapshotFixedMaxSeatsEnabled === undefined
		) {
			return
		}

		const allRooms = getAllRooms()
		const generalBasicRoomSeats = numSeatsInGeneralAllBasicRooms()
		const memberBasicRoomSeats = numSeatsInMemberAllBasicRooms()
		const finalDesiredGeneralMaxSeats = snapshotFixedMaxSeatsEnabled
			? generalBasicRoomSeats
			: desiredMaxSeatsByVacancyRate(
					snapshotGeneralSeats.length,
					snapshotMinVacancyRate,
					generalBasicRoomSeats,
					allRooms.generalTemporaryRooms,
				)
		const finalDesiredMemberMaxSeats = desiredMemberMaxSeats(
			snapshotMembershipEnabled,
			snapshotFixedMaxSeatsEnabled,
			snapshotMemberSeats.length,
			snapshotMinVacancyRate,
			memberBasicRoomSeats,
			allRooms.memberTemporaryRooms,
		)

		if (
			finalDesiredGeneralMaxSeats !== snapshotGeneralMaxSeats ||
			finalDesiredMemberMaxSeats !== snapshotMemberMaxSeats
		) {
			console.log('sending request to change max_seats')
			console.log(
				`general: ${snapshotGeneralMaxSeats} => ${finalDesiredGeneralMaxSeats}`,
			)
			console.log(
				`members-only: ${snapshotMemberMaxSeats} => ${finalDesiredMemberMaxSeats}`,
			)
			await requestMaxSeatsUpdate(
				finalDesiredGeneralMaxSeats,
				finalDesiredMemberMaxSeats,
			)
		}

		// TODO: レイアウト的にmaxSeatsより大きい番号の席が含まれそうであれば、それらの席は表示しない

		// 席数変更リクエストはすぐには反映されないため、変更前の席数に合わせてレイアウトを表示する。
		// 変更前の席数に対して基本レイアウトだけでは足りない場合は、臨時レイアウトを追加する。
		setGeneralLayouts(
			buildRoomLayouts(
				allRooms.generalBasicRooms,
				allRooms.generalTemporaryRooms,
				snapshotGeneralMaxSeats,
				snapshotFixedMaxSeatsEnabled,
			),
		)

		if (snapshotMembershipEnabled) {
			setMemberLayouts(
				buildRoomLayouts(
					allRooms.memberBasicRooms,
					allRooms.memberTemporaryRooms,
					snapshotMemberMaxSeats,
					snapshotFixedMaxSeatsEnabled,
				),
			)
		}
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
		} catch (e) {
			console.error('request failed', e)
		}
	}

	/**
	 * 全ページのプロパティを再構成する。
	 */
	const updatePageProps = () => {
		// take snapshot
		const snapshotGeneralLayouts = [...latestGeneralLayouts]
		const snapshotMemberLayouts = [...latestMemberLayouts]
		const snapshotGeneralSeats = [...latestGeneralSeats]
		const snapshotMemberSeats = [...latestMemberSeats]
		const snapshotCurrentPageIndex = currentPageIndex
		const snapshotYoutubeMembershipEnabled = latestYoutubeMembershipEnabled

		let sumSeatsGeneral = 0
		let sumSeatsMember = 0
		const mapFunc =
			(member_only: boolean) =>
			(layout: RoomLayout): LayoutPageProps => {
				const numSeats = layout.seats.length
				const firstSeatIdInLayout = member_only
					? sumSeatsMember + 1
					: sumSeatsGeneral + 1 // not index
				if (member_only) {
					sumSeatsMember += numSeats
				} else {
					sumSeatsGeneral += numSeats
				}
				const LastSeatIdInLayout = member_only
					? sumSeatsMember
					: sumSeatsGeneral // not index
				const usedSeatsInLayout: Seat[] = (
					member_only ? snapshotMemberSeats : snapshotGeneralSeats
				).filter(
					(seat) =>
						firstSeatIdInLayout <= seat.seat_id &&
						seat.seat_id <= LastSeatIdInLayout,
				)

				return {
					roomLayout: layout,
					firstSeatId: firstSeatIdInLayout,
					usedSeats: usedSeatsInLayout,
					display: false, // set later in this function
					memberOnly: member_only,
					menuImageMap,
				}
			}

		const newGeneralPageProps: LayoutPageProps[] = snapshotGeneralLayouts.map(
			mapFunc(false),
		)

		let newPageProps: LayoutPageProps[] = [...newGeneralPageProps]
		if (snapshotYoutubeMembershipEnabled) {
			const newMemberPageProps: LayoutPageProps[] = snapshotMemberLayouts.map(
				mapFunc(true),
			)
			newPageProps = newGeneralPageProps.concat(newMemberPageProps)
		}

		const pageIndexToDisplay =
			newPageProps.length > snapshotCurrentPageIndex
				? snapshotCurrentPageIndex
				: 0
		for (let i = 0; i < newPageProps.length; i++) {
			if (i === pageIndexToDisplay) {
				newPageProps[i].display = true
			} else {
				newPageProps[i].display = false
			}
		}
		setPageProps(newPageProps)

		if (currentPageIndex >= newPageProps.length) {
			setCurrentPageIndex(0)
		}
	}

	const messageMemo = useMemo(
		() => (
			<Message
				currentPageIndex={currentPageIndex}
				currentPagesLength={pageProps.length}
				currentPageIsMember={
					pageProps.length > 0 && currentPageIndex < pageProps.length
						? pageProps[currentPageIndex].memberOnly
						: false
				}
				seats={latestGeneralSeats.concat(latestMemberSeats)}
			/>
		),
		[currentPageIndex, latestGeneralSeats, latestMemberSeats, pageProps],
	)

	const tickerMemo = useMemo(
		() => <TickerBoard workNameTrend={latestWorkNameTrend} />,
		[latestWorkNameTrend],
	)

	if (pageProps.length > 0) {
		return (
			<div css={mainContent}>
				{layoutPagesMemo}
				{messageMemo}
				{tickerMemo}
			</div>
		)
	}
	return <CenterLoading />
}

export default Seats
