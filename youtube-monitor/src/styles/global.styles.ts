import { css as globalStyles } from '@emotion/react'
import { fontFamily } from '../lib/fonts'
import { monitorColorRegistrations } from './MonitorPalette.styles'

export const globalStyle = globalStyles`
  ${monitorColorRegistrations}

  html {
    font-family: ${fontFamily};
    font-size: xx-large;
  }

  body {
    margin: 0;
  }
`
