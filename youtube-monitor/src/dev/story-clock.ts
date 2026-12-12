const RealDate = globalThis.Date

/**
 * 見本の表示中だけ、現在時刻を startsAt から始める。時計は進み続ける。
 * startsAt は時差を付けずに書き、どのタイムゾーンで開いても同じ時刻を表示する。
 * 日時として読めない値のときは、本当の時刻を使う。
 * 戻り値を呼ぶと元の Date に戻る。別の見本の時計が始まっていれば、それを止めない。
 */
export const startStoryClock = (startsAt: string): (() => void) => {
	const startsAtMs = new RealDate(startsAt).getTime()
	const offsetMs = Number.isNaN(startsAtMs) ? 0 : startsAtMs - RealDate.now()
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
