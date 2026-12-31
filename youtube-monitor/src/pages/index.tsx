import type { GetServerSideProps } from 'next'
import { serverSideTranslations } from 'next-i18next/pages/serverSideTranslations'
import { type FC, useEffect, useMemo } from 'react'
import BgmPlayer from '../components/BgmPlayer'
import Seats from '../components/MainContent'
import MonitorAccessStatus from '../components/MonitorAccessStatus'
import MonitorAuthGate from '../components/MonitorAuthGate'
import MonitorScreen from '../components/MonitorScreen'
import RecoveringErrorBoundary from '../components/RecoveringErrorBoundary'
import { useMenuCatalog } from '../hooks/use-menu-catalog'
import { useMonitorFirestoreData } from '../hooks/use-monitor-firestore-data'
import { useTimeTheme } from '../hooks/use-time-theme'
import { resolveMenuView } from '../lib/menu-view'
import { reportMonitorAccessIssue } from '../lib/monitor-access-issues'

const unavailableStatus = (
	<MonitorAccessStatus
		title="配信画面を表示できません"
		detail="ライブチャット、または緊急連絡フォームからご連絡ください。"
	/>
)

type MonitorProps = {
	/** 一覧（menu.json）の取得先が設定されているか。サーバーが配信画面を返すときに決める。 */
	menuCatalogConfigured?: boolean
}

export const Monitor: FC<MonitorProps> = ({
	menuCatalogConfigured = false,
}) => {
	const monitorData = useMonitorFirestoreData()
	const presentation = useTimeTheme()
	const { readFailure } = monitorData
	// 一覧の取得先が設定されていれば、メニュー欄と席の絵は一覧から。Firestore の購読はそのまま残す。
	const menuSource = useMenuCatalog(menuCatalogConfigured)
	const { menuItems: firestoreMenuItems } = monitorData
	const menuView = useMemo(
		() => resolveMenuView(menuSource, firestoreMenuItems),
		[menuSource, firestoreMenuItems],
	)
	const roomData = useMemo(
		() => ({ ...monitorData, menuItems: menuView.imageItems }),
		[monitorData, menuView.imageItems],
	)

	useEffect(() => {
		if (readFailure) {
			void reportMonitorAccessIssue(readFailure)
		}
	}, [readFailure])

	if (readFailure) {
		return unavailableStatus
	}

	return (
		<MonitorScreen
			presentation={presentation}
			menuItems={menuView.displayItems}
			bgm={<BgmPlayer />}
			rooms={
				<RecoveringErrorBoundary name="rooms">
					<Seats data={roomData} onReadError={monitorData.onReadError} />
				</RecoveringErrorBoundary>
			}
		/>
	)
}

const Home: FC<MonitorProps> = ({ menuCatalogConfigured }) => (
	<RecoveringErrorBoundary name="monitor" fallback={unavailableStatus}>
		<MonitorAuthGate>
			<Monitor menuCatalogConfigured={menuCatalogConfigured} />
		</MonitorAuthGate>
	</RecoveringErrorBoundary>
)

// 一覧の取得先の有無は、ビルド時ではなく、配信画面を返す時点のサーバーの環境変数で決める。
// 画面に渡すのは有無だけで、取得先の URL やホスト名は渡さない。
export const getServerSideProps: GetServerSideProps<MonitorProps> = async ({
	locale,
}) => ({
	props: {
		...(await serverSideTranslations(locale ?? 'ja', ['common'])),
		menuCatalogConfigured: Boolean(process.env.MENU_CATALOG_URL?.trim()),
	},
})

export default Home
