/** @jsxImportSource @emotion/react */
import { useTranslation } from 'next-i18next/pages'
import { type FC, memo } from 'react'
import * as sidebarStyles from '../styles/Sidebar.styles'
import * as styles from '../styles/Usage.styles'
import { ChatIcon, SendArrowIcon } from './MonitorIcons'

const LEAVE_COMMAND = '!out'

const Usage: FC = () => {
	const { t } = useTranslation()
	const [beforeCommand, afterCommand] = t('usage.leave', {
		command: LEAVE_COMMAND,
	}).split(LEAVE_COMMAND)

	return (
		<div css={styles.usage}>
			<div css={sidebarStyles.heading}>
				<div css={[sidebarStyles.title, styles.title]}>
					{t('usage.description')}
				</div>
				<div css={[sidebarStyles.note, styles.leave]}>
					{beforeCommand}
					<span css={[sidebarStyles.command, styles.leaveCommand]}>
						{LEAVE_COMMAND}
					</span>
					{afterCommand}
				</div>
			</div>
			<div css={styles.chatBox}>
				<div css={styles.enter}>
					<ChatIcon />
					<div css={sidebarStyles.commandWithArgument}>
						<span css={sidebarStyles.command}>!in</span>
						<span>{t('usage.work')}</span>
					</div>
				</div>
				<div css={styles.sendButton}>
					<SendArrowIcon />
				</div>
			</div>
		</div>
	)
}

export default memo(Usage)
