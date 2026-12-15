import { render, screen } from '@testing-library/react'
import type { ComponentPropsWithoutRef } from 'react'
import type { RuntimeRoomPreviewFixture } from './fixtures'
import type { OverlayZone } from './overlay-map'
import RuntimeRoomPreview from './RuntimeRoomPreview'

vi.mock('next/font/google', () => ({
	M_PLUS_Rounded_1c: vi.fn(() => ({
		style: { fontFamily: 'M PLUS Rounded 1c' },
		className: 'mock-font-class',
	})),
	Source_Code_Pro: vi.fn(() => ({
		style: { fontFamily: 'mock-source-code-pro' },
		className: 'mock-source-code-pro-class',
	})),
}))

vi.mock('next/image', () => ({
	__esModule: true,
	default: (props: ComponentPropsWithoutRef<'img'>) => {
		const { alt, src } = props
		return (
			<span
				role="img"
				aria-label={alt}
				data-src={typeof src === 'string' ? src : ''}
				data-next-image=""
			/>
		)
	},
}))

beforeAll(() => {
	vi.spyOn(HTMLCanvasElement.prototype, 'getContext').mockReturnValue(null)
})

function duplicateZoneFixture(zones: OverlayZone[]): RuntimeRoomPreviewFixture {
	return {
		usedSeats: [],
		overlayMap: {
			floor_image: '',
			font_size_ratio: 0.015,
			room_shape: { width: 1520, height: 1000 },
			seat_shape: { width: 140, height: 100 },
			partition_shapes: [],
			partitions: [],
			seats: [{ id: 1, x: 20, y: 20, rotate: 0 }],
			runtime_preview: {
				id: 'duplicate-seat-zone-test',
				name: 'Duplicate Seat Zone Test',
				description: 'test',
				runtime_profile: 'general',
				camera_profile: 'test',
				protected_visual_zones: [],
				seat_zones: zones,
				main_circulation: [],
				seat_zone_by_seat_id: { 1: 'SZ-dup' },
			},
		},
	}
}

test('shows duplicate Seat Zone IDs as FAIL and highlights the seat regardless of zone order', () => {
	const containingZone: OverlayZone = {
		id: 'SZ-dup',
		label: 'contains seat',
		shape: { type: 'rect', x: 0, y: 0, width: 200, height: 200 },
	}
	const nonContainingZone: OverlayZone = {
		id: 'SZ-dup',
		label: 'misses seat',
		shape: { type: 'rect', x: 500, y: 500, width: 200, height: 200 },
	}

	for (const zones of [
		[containingZone, nonContainingZone],
		[nonContainingZone, containingZone],
	]) {
		const { container, unmount } = render(
			<RuntimeRoomPreview fixtures={[duplicateZoneFixture(zones)]} />,
		)
		expect(screen.getByText(/FAIL — 一般席 140 × 100/)).toBeVisible()
		expect(
			screen.getByText('Seat Zone割当: 1→SZ-dup（Zone ID重複）'),
		).toBeVisible()
		expect(screen.getByText('Seat Zone外: なし')).toBeVisible()
		const seatBoundingRect = container.querySelector('svg rect')
		expect(seatBoundingRect).toHaveAttribute('stroke', '#e00000')
		unmount()
	}
})

test('does not collide React keys or emit console errors when zone IDs contain suffix patterns like SZ#2', () => {
	const consoleError = vi.spyOn(console, 'error').mockImplementation(() => {})
	try {
		const zones: OverlayZone[] = [
			{
				id: 'SZ',
				label: 'first SZ',
				shape: { type: 'rect', x: 0, y: 0, width: 200, height: 200 },
			},
			{
				id: 'SZ',
				label: 'second SZ',
				shape: { type: 'rect', x: 250, y: 0, width: 200, height: 200 },
			},
			{
				id: 'SZ#2',
				label: 'literal SZ#2',
				shape: { type: 'rect', x: 500, y: 0, width: 200, height: 200 },
			},
		]

		const { container, rerender } = render(
			<RuntimeRoomPreview fixtures={[duplicateZoneFixture(zones)]} />,
		)
		expect(container.querySelectorAll('svg polygon')).toHaveLength(3)

		rerender(
			<RuntimeRoomPreview
				fixtures={[duplicateZoneFixture([...zones].reverse())]}
			/>,
		)
		expect(container.querySelectorAll('svg polygon')).toHaveLength(3)
		expect(consoleError).not.toHaveBeenCalled()
	} finally {
		consoleError.mockRestore()
	}
})
