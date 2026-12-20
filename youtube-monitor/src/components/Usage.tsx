/** @jsxImportSource @emotion/react */
import { useTranslation } from 'next-i18next/pages'
import { type FC, memo } from 'react'
import * as sidebarStyles from '../styles/Sidebar.styles'
import * as styles from '../styles/Usage.styles'
import { ChatIcon, SendArrowIcon } from './MonitorIcons'

const ENTER_COMMAND = '!in'
const LEAVE_COMMAND = '!out'

const Usage: FC = () => {
	const { t } = useTranslation()
	const [beforeCommand, afterCommand] = t('usage.leave', {
		command: LEAVE_COMMAND,
	}).split(LEAVE_COMMAND)
	const [beforeExample, afterExample] = t('usage.optionalWork', {
		example: ENTER_COMMAND,
	}).split(ENTER_COMMAND)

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
					<span css={sidebarStyles.command}>{ENTER_COMMAND}</span>
				</div>
				<div css={styles.sendButton}>
					<SendArrowIcon />
				</div>
			</div>
			<p css={[sidebarStyles.note, styles.workHint]}>
				{beforeExample}
				<span css={sidebarStyles.commandWithArgument}>
					<span css={sidebarStyles.command}>{ENTER_COMMAND}</span>{' '}
					<span>{t('usage.workExample')}</span>
				</span>
				{afterExample}
			</p>
		</div>
	)
}

export default memo(Usage)
