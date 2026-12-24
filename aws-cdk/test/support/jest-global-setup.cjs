const { spawnSync } = require('node:child_process')
const path = require('node:path')
const isolatedTmpdir = require('./isolated-tmpdir.cjs')

// jest は型を検査せず（tsconfig.json の isolatedModules）、lib/ は tsc が出した .js を読む。
// `pnpm test` では pretest の tsc が済んでいる。jest を直接起動したときは、型の誤りや
// 古い .js を見逃さないよう、ここで同じ tsc を走らせる。
module.exports = () => {
	if (process.env.npm_lifecycle_event !== 'test') {
		const { status } = spawnSync(process.execPath, [require.resolve('typescript/bin/tsc')], {
			cwd: path.resolve(__dirname, '../..'),
			stdio: 'inherit',
		})
		if (status !== 0) {
			throw new Error('tsc が失敗したため、テストを始めません')
		}
	}
	isolatedTmpdir.setup()
}
