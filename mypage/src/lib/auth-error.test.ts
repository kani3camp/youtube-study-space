import { describe, expect, it } from 'vitest'
import { isEndedSessionError } from './auth-error'

const failure = (code: string) =>
	Object.assign(new Error('synthetic'), { code })

describe('isEndedSessionError', () => {
	it.each([
		['auth/user-token-expired', true],
		['auth/user-disabled', true],
		['auth/invalid-user-token', true],
		['auth/invalid-refresh-token', true],
		['auth/network-request-failed', false],
		['auth/internal-error', false],
		['auth/too-many-requests', false],
	])('%s は失効として扱うか: %s', (code, ended) => {
		expect(isEndedSessionError(failure(code))).toBe(ended)
	})
})
