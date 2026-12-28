async function loadFontsModule({
	mPlusFontFamily,
}: {
	mPlusFontFamily: string
}) {
	vi.resetModules()
	vi.doMock('next/font/google', () => ({
		M_PLUS_Rounded_1c: vi.fn(() => ({
			style: { fontFamily: mPlusFontFamily },
			className: 'mock-font-class',
		})),
	}))

	return import('./fonts')
}

afterEach(() => {
	vi.resetModules()
	vi.doUnmock('next/font/google')
})

test('fontClassName returns the className from next/font', async () => {
	const { fontClassName } = await loadFontsModule({
		mPlusFontFamily: 'M PLUS Rounded 1c',
	})

	expect(fontClassName).toBe('mock-font-class')
})

test('fontFamily normalizes an unquoted single family name', async () => {
	const { fontFamily } = await loadFontsModule({
		mPlusFontFamily: 'M PLUS Rounded 1c',
	})

	expect(fontFamily).toBe('"M PLUS Rounded 1c"')
})

test('fontFamily preserves an already quoted family list', async () => {
	const { fontFamily } = await loadFontsModule({
		mPlusFontFamily: '"M PLUS Rounded 1c", "M PLUS Rounded 1c Fallback"',
	})

	expect(fontFamily).toBe('"M PLUS Rounded 1c", "M PLUS Rounded 1c Fallback"')
})

test('fontFamily escapes backslashes and double quotes inside unquoted family names', async () => {
	const { fontFamily } = await loadFontsModule({
		mPlusFontFamily: 'Weird\\Font "X"',
	})

	expect(fontFamily).toBe('"Weird\\\\Font \\"X\\""')
})
