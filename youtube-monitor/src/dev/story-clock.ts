/**
 * 見本の表示中だけ、現在時刻を startsAt から始める。時計は進み続ける。
 * 戻り値を呼ぶと元の Date に戻る。
 */
export const startStoryClock = (startsAt: string): (() => void) => {
	const RealDate = globalThis.Date
	const offsetMs = new RealDate(startsAt).getTime() - RealDate.now()
	const now = () => RealDate.now() + offsetMs

	globalThis.Date = new Proxy(RealDate, {
		construct: (target, args, newTarget) =>
			Reflect.construct(target, args.length === 0 ? [now()] : args, newTarget),
		get: (target, property, receiver) =>
			property === 'now' ? now : Reflect.get(target, property, receiver),
	})

	return () => {
		globalThis.Date = RealDate
	}
}
