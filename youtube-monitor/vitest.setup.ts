import '@testing-library/jest-dom/vitest'

process.env.NEXT_PUBLIC_DEBUG ??= 'false'
process.env.NEXT_PUBLIC_ROOM_CONFIG ??= 'DEV'

// jsdom は canvas の描画に対応していない。文字の幅は、計測できないときの見積もりで決まる。
HTMLCanvasElement.prototype.getContext = () => null
