import { getImageRetryDelayMs } from './image-retry'

describe('getImageRetryDelayMs', () => {
	const delaysSec = (src: string) =>
		[1, 2, 3, 4, 5, 6, 7, 8, 100].map(
			(numFailures) => getImageRetryDelayMs(src, numFailures) / 1_000,
		)

	test('waits at most 30 seconds for an image served with the monitor', () => {
		expect(delaysSec('/images/rooms/a.png')).toEqual([
			5, 10, 20, 30, 30, 30, 30, 30, 30,
		])
	})

	test('waits up to 5 minutes for an external image', () => {
		expect(delaysSec('https://yt3.ggpht.com/a.png')).toEqual([
			5, 10, 20, 40, 80, 160, 300, 300, 300,
		])
	})
})
