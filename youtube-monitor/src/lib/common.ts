import { useEffect, useRef } from 'react'
import type { RoomLayout } from '../types/room-layout'

export const useInterval = (
	callback: () => void,
	intervalMilliSec: number,
): void => {
	const callbackRef = useRef<() => void>(callback)
	useEffect(() => {
		callbackRef.current = callback
	}, [callback])

	// biome-ignore lint/correctness/useExhaustiveDependencies: interval is set once on mount; changing intervalMilliSec later is not intended
	useEffect(() => {
		const tick = () => {
			callbackRef.current()
		}
		const id = setInterval(tick, intervalMilliSec)
		return () => {
			clearInterval(id)
		}
	}, [])
}

/**
 * Number of seats of the given layouts.
 * @param layouts
 * @returns
 */
export const numSeatsOfRoomLayouts = (layouts: RoomLayout[]) => {
	let count = 0
	for (const layout of layouts) {
		if (layout) {
			count += layout.seats.length
		}
	}
	return count
}

export const validateString = (value: string | undefined | null): boolean =>
	value !== undefined && value !== null && value.trim() !== ''
