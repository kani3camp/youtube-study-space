import { render, screen } from '@testing-library/react'
import { resetMeasureContextForTest } from '../hooks/use-measured-text'
import BgmLabel from './BgmLabel'

vi.mock('next/font/google', () => ({
	M_PLUS_Rounded_1c: () => ({ style: { fontFamily: 'mock-font' } }),
	Source_Code_Pro: () => ({ style: { fontFamily: 'mock-code-font' } }),
}))

/** 曲名が使える幅は 296px。全角1字=1em なら、21px では13字、17px では17字までが1行に入る。 */
const mockCharWidth = (charWidthPx: number) =>
	vi.spyOn(HTMLCanvasElement.prototype, 'getContext').mockReturnValue({
		font: '',
		measureText: (text: string) => ({ width: [...text].length * charWidthPx }),
	} as unknown as null)

const titleSize = (title: string) => screen.getByText(title).style.fontSize

afterEach(() => {
	vi.restoreAllMocks()
	resetMeasureContextForTest()
})

describe('BgmLabel', () => {
	test('keeps the title at 21px when it fits on one line', () => {
		mockCharWidth(100)
		render(<BgmLabel title={'あ'.repeat(13)} artist="作者" />)
		expect(titleSize('あ'.repeat(13))).toBe('21px')
	})

	test('shrinks the title until it fits on one line', () => {
		mockCharWidth(100)
		render(<BgmLabel title={'あ'.repeat(16)} artist="作者" />)
		// 296px × 0.98 ÷ 16字 = 18.1px
		expect(titleSize('あ'.repeat(16))).toBe('18px')
	})

	test('stops shrinking at 17px and leaves the rest to the ellipsis', () => {
		mockCharWidth(100)
		render(<BgmLabel title={'あ'.repeat(30)} artist="作者" />)
		expect(titleSize('あ'.repeat(30))).toBe('17px')
	})

	test('counts consecutive spaces once, as they are shown on screen', () => {
		mockCharWidth(100)
		render(<BgmLabel title={`雨の${' '.repeat(30)}午後`} artist="作者" />)
		expect(screen.getByText('雨の 午後').style.fontSize).toBe('21px')
	})

	test('goes back to 21px when a short title follows a long one', () => {
		mockCharWidth(100)
		const { rerender } = render(
			<BgmLabel title={'あ'.repeat(30)} artist="作者" />,
		)
		rerender(<BgmLabel title="雨の午後" artist="作者" />)
		expect(titleSize('雨の午後')).toBe('21px')
	})

	test('shows the artist at 17px on its own line', () => {
		mockCharWidth(100)
		render(<BgmLabel title="曲名" artist="作者" />)
		expect(screen.getByText('作者')).toHaveStyle({ fontSize: '17px' })
	})
})
