import { css, keyframes } from '@emotion/react'
import { monitorColor } from './MonitorPalette.styles'
import { roomFrame } from './SeatsPage.styles'

const centerLoadingSpin = keyframes`
    to {
        transform: rotate(360deg);
    }
`

export const CenterLoading = css`
	position: absolute;
	top: 0;
	left: 0;
	${roomFrame}
	display: flex;
	justify-content: center;
	align-items: center;
	flex-direction: column;
	background-color: ${monitorColor('ground')};
	color: ${monitorColor('ink')};
	font-size: 1.5rem;
`

export const spinner = css`
	width: 72px;
	height: 72px;
	margin-bottom: 16px;
	border: 6px solid ${monitorColor('track')};
	border-top-color: ${monitorColor('command')};
	border-radius: 9999px;
	animation: ${centerLoadingSpin} 0.9s linear infinite;
`
