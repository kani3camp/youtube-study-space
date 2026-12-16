import * as cdk from 'aws-cdk-lib'
import { spawnSync } from 'node:child_process'
import * as fs from 'node:fs'
import * as os from 'node:os'
import * as path from 'node:path'

// Jest の globalSetup（test/support/isolated-tmpdir.cjs）が、テストの書き方に依存せず
// 一時ファイルを実行ごとのディレクトリへ集める契約を守っていることを確かめる。
describe('Jest 実行ごとの一時ディレクトリ', () => {
	const isolatedDir = fs.realpathSync(process.env.CDK_JEST_TMPDIR ?? '')

	test('os.tmpdir() が実行専用ディレクトリを指す', () => {
		expect(path.basename(isolatedDir)).toMatch(/^cdk-jest-/)
		expect(fs.realpathSync(os.tmpdir())).toBe(isolatedDir)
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
