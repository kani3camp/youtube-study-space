const RealDate = globalThis.Date

const LOCAL_DATE_TIME = /^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}(?::\d{2})?$/

/**
 * 見本の表示中だけ、現在時刻を startsAt から始める。時計は進み続ける。
 * startsAt は時差を付けずに書き、どのタイムゾーンで開いても同じ時刻を表示する。
 * 「2026-12-12T10:27:20」の形でない値のときは、本当の時刻を使う。
 * 戻り値を呼ぶと元の Date に戻る。別の見本の時計が始まっていれば、それを止めない。
 */
export const startStoryClock = (startsAt: string): (() => void) => {
	const offsetMs = LOCAL_DATE_TIME.test(startsAt)
		? new RealDate(startsAt).getTime() - RealDate.now()
		: 0
	const now = () => RealDate.now() + offsetMs

	const StoryDate = new Proxy(RealDate, {
		construct: (target, args, newTarget) =>
			Reflect.construct(target, args.length === 0 ? [now()] : args, newTarget),
		get: (target, property, receiver) =>
			property === 'now' ? now : Reflect.get(target, property, receiver),
	})
	globalThis.Date = StoryDate

	return () => {
		if (globalThis.Date === StoryDate) {
			globalThis.Date = RealDate
		}
	}
}
