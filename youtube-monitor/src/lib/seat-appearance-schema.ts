import type { Seat } from '../types/api'

export const seatAppearanceV2SchemaVersion = 2
export const seatAppearanceSchemaReadCapability = '2'

export type SeatAppearanceIssue = 'unsupported_version' | 'malformed_fields'

/**
 * 席の外見だけが読めないことを表すエラー。ほかの項目は読めているため、
 * 外見を除いた席を持つ。読み取り側は、席番号・人数の数えにこの席を残せる。
 */
export class InvalidSeatAppearanceError extends Error {
	readonly issue: SeatAppearanceIssue
	readonly seat: Seat

	constructor(message: string, issue: SeatAppearanceIssue, seat: Seat) {
		super(message)
		this.name = 'InvalidSeatAppearanceError'
		this.issue = issue
		this.seat = seat
	}
}
