import type { FC } from 'react'
import { Constants } from '../lib/constants'
import * as styles from '../styles/BackgroundImage.styles'
import RetryingImage from './RetryingImage'

const BACKGROUND_IMAGE_URL = '/images/background/4167307_214.jpg'

const BackgroundImage: FC = () => (
	<div css={styles.frame}>
		<RetryingImage
			src={BACKGROUND_IMAGE_URL}
			numImmediateRetries={1}
			css={styles.backgroundImage}
			alt="background image"
			width={Constants.screenWidth}
			height={Constants.screenHeight}
			priority={true}
		/>
	</div>
)

export default BackgroundImage
