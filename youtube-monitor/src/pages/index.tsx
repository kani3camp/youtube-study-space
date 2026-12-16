import type { GetStaticProps } from 'next'
import { serverSideTranslations } from 'next-i18next/pages/serverSideTranslations'
import { type FC, useEffect } from 'react'
import BgmPlayer from '../components/BgmPlayer'
import Seats from '../components/MainContent'
import MonitorAccessStatus from '../components/MonitorAccessStatus'
import MonitorAuthGate from '../components/MonitorAuthGate'
import MonitorScreen from '../components/MonitorScreen'
import { useMonitorFirestoreData } from '../hooks/use-monitor-firestore-data'
import { useTimeTheme } from '../hooks/use-time-theme'
import { reportMonitorAccessIssue } from '../lib/monitor-access-issues'

export const Monitor: FC = () => {
	const monitorData = useMonitorFirestoreData()
	const presentation = useTimeTheme()
	const { readFailure } = monitorData

	useEffect(() => {
		if (readFailure) {
			void reportMonitorAccessIssue(readFailure)
		}
	}, [readFailure])

	if (readFailure) {
		return (
			<MonitorAccessStatus
				title="配信画面を表示できません"
				detail="ライブチャット、または緊急連絡フォームからご連絡ください。"
			/>
		)
	}

	return (
		<MonitorScreen
			presentation={presentation}
			menuItems={monitorData.menuItems}
			bgm={<BgmPlayer />}
			rooms={<Seats data={monitorData} onReadError={monitorData.onReadError} />}
		/>
	)
}

const Home: FC = () => (
	<MonitorAuthGate>
		<Monitor />
	</MonitorAuthGate>
)

export const getStaticProps: GetStaticProps = async ({ locale }) => ({
	props: {
		...(await serverSideTranslations(locale ?? 'ja', ['common'])),
	},
})

export default Home
