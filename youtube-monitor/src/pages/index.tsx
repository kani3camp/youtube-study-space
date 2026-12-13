import {
	collection,
	getFirestore,
	onSnapshot,
	orderBy,
	query,
} from 'firebase/firestore'
import type { GetStaticProps } from 'next'
import { serverSideTranslations } from 'next-i18next/pages/serverSideTranslations'
import { type FC, useCallback, useEffect, useState } from 'react'
import BgmPlayer from '../components/BgmPlayer'
import Seats from '../components/MainContent'
import MonitorAccessStatus from '../components/MonitorAccessStatus'
import MonitorAuthGate from '../components/MonitorAuthGate'
import MonitorScreen from '../components/MonitorScreen'
import { useTimeTheme } from '../hooks/use-time-theme'
import { firestoreMenuConverter, getFirebaseApp } from '../lib/firestore'
import { reportMonitorAccessIssue } from '../lib/monitor-access-issues'
import {
	classifyMonitorFirestoreError,
	type MonitorFirestoreIssue,
} from '../lib/monitor-firestore-access'
import type { Menu } from '../types/api'

export const Monitor: FC = () => {
	const [menuItems, setMenuItems] = useState<Menu[]>([])
	const [readFailure, setReadFailure] = useState<MonitorFirestoreIssue | null>(
		null,
	)
	const presentation = useTimeTheme()
	const handleReadError = useCallback((error: unknown) => {
		setReadFailure((current) => current ?? classifyMonitorFirestoreError(error))
	}, [])
	useEffect(() => {
		if (readFailure) {
			void reportMonitorAccessIssue(readFailure)
		}
	}, [readFailure])

	useEffect(() => {
		if (readFailure) {
			return undefined
		}

		const app = getFirebaseApp()
		const db = getFirestore(app)

		const menuQuery = query(
			collection(db, 'menu'),
			orderBy('code', 'asc'),
		).withConverter(firestoreMenuConverter)

		const unsubscribe = onSnapshot(
			menuQuery,
			(querySnapshot) => {
				const items: Menu[] = []
				for (const doc of querySnapshot.docs) {
					items.push(doc.data())
				}
				setMenuItems(items)
			},
			handleReadError,
		)

		return () => {
			unsubscribe()
		}
	}, [handleReadError, readFailure])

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
			menuItems={menuItems}
			bgm={<BgmPlayer />}
			rooms={<Seats menuItems={menuItems} onReadError={handleReadError} />}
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
