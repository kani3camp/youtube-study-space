import { defineConfig } from 'vitest/config'

export default defineConfig({
	test: {
		environment: 'jsdom',
		globals: true,
		include: ['src/**/*.test.{ts,tsx}'],
		setupFiles: ['./vitest.setup.ts'],
		fakeTimers: {
			// jsdom は <style> を足すたびに setImmediate で後処理を予約する。偽の時計に含めると、
			// 画面が残したタイマーを getTimerCount で数えられない。画面のコードは setImmediate を使わない。
			// 残りの2つは Vitest が既定で偽物にしないもの。この指定は既定を置き換えるため、並べて書く。
			toNotFake: [
				'setImmediate',
				'clearImmediate',
				'nextTick',
				'queueMicrotask',
			],
		},
	},
})
