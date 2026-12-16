import * as cdk from 'aws-cdk-lib'
import { spawnSync } from 'node:child_process'
import * as fs from 'node:fs'
import * as os from 'node:os'
import * as path from 'node:path'

const isolatedTmpdir = require('./support/isolated-tmpdir.cjs') as { setup(): void; teardown(): void }

const TMP_ENV_KEYS = ['TMPDIR', 'TMP', 'TEMP']

// Jest の globalSetup（test/support/isolated-tmpdir.cjs）が、テストの書き方に依存せず
// 一時ファイルを実行ごとのディレクトリへ集める契約を守っていることを確かめる。
describe('Jest 実行ごとの一時ディレクトリ', () => {
	const isolatedDir = fs.realpathSync(os.tmpdir())

	test('os.tmpdir() が実行専用ディレクトリを指す', () => {
		expect(path.basename(isolatedDir)).toMatch(/^cdk-jest-/)
	})

	test('outdir を省略した cdk.App の合成出力が実行専用ディレクトリ内に作られる', () => {
		const app = new cdk.App()
		expect(path.dirname(fs.realpathSync(app.outdir))).toBe(isolatedDir)
	})

	test('子プロセスの一時ディレクトリも実行専用ディレクトリを指す', () => {
		const child = spawnSync(process.execPath, ['-p', "require('node:fs').realpathSync(require('node:os').tmpdir())"], {
			encoding: 'utf8',
		})
		expect(child.status).toBe(0)
		expect(child.stdout.trim()).toBe(isolatedDir)
	})
})

// --watchAll は globalSetup / globalTeardown を同じプロセスで繰り返す。
describe('isolated-tmpdir の setup / teardown', () => {
	const snapshotEnv = () => TMP_ENV_KEYS.map((key) => process.env[key])
	const listenerCounts = () => ['exit', 'SIGINT', 'SIGTERM', 'SIGHUP'].map((event) => process.listenerCount(event))
	let originalEnv: (string | undefined)[]

	beforeEach(() => {
		originalEnv = snapshotEnv()
	})
	afterEach(() => {
		TMP_ENV_KEYS.forEach((key, i) => {
			if (originalEnv[i] === undefined) delete process.env[key]
			else process.env[key] = originalEnv[i]
		})
	})

	test('繰り返しても毎回のディレクトリが消え、環境変数とハンドラが元に戻る', () => {
		delete process.env.TEMP // 未設定だったものは未設定に戻る
		const envBefore = snapshotEnv()
		const listenersBefore = listenerCounts()

		for (let run = 0; run < 2; run++) {
			isolatedTmpdir.setup()
			const dir = process.env.TMPDIR as string
			expect(fs.statSync(dir).isDirectory()).toBe(true)

			isolatedTmpdir.teardown()
			expect(fs.existsSync(dir)).toBe(false)
			expect(snapshotEnv()).toEqual(envBefore)
			expect(listenerCounts()).toEqual(listenersBefore)
		}
	})

	test('環境変数を別のディレクトリへ書き換えられても、自分が作ったディレクトリだけを消す', () => {
		const other = fs.mkdtempSync(path.join(os.tmpdir(), 'not-owned-'))
		try {
			isolatedTmpdir.setup()
			const own = process.env.TMPDIR as string
			// 削除先を環境変数から決める実装なら、ここで書き換わったディレクトリを消してしまう。
			for (const [key, value] of Object.entries(process.env)) {
				if (value === own) process.env[key] = other
			}

			isolatedTmpdir.teardown()
			expect(fs.existsSync(other)).toBe(true)
			expect(fs.existsSync(own)).toBe(false)
		} finally {
			fs.rmSync(other, { recursive: true, force: true })
		}
	})
})
