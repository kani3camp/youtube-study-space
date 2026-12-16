// Jest 1 回の実行専用の一時ディレクトリを用意し、終了時に丸ごと削除する。
//
// `new cdk.App()` は outdir 省略時に OS の一時ディレクトリへ `cdk.out*` を作り、
// 自動では消さない。テストごとに個別に消すのではなく、ワーカーと子プロセスが
// 参照する TMPDIR（Windows は TMP/TEMP）をこのディレクトリへ向けて、
// テストの書き方に依存せず出力を回収する。
//
// - 並行する複数の Jest 実行は mkdtemp で別々のディレクトリを得るため、互いの出力を消さない。
// - 削除するのは自分が作ったディレクトリだけ。`/tmp/cdk.out*` のような glob は使わない。
// - SIGKILL ではクリーンアップできない。その場合は `cdk-jest-*` が残る。
const fs = require('node:fs')
const os = require('node:os')
const path = require('node:path')

const DIR_PREFIX = 'cdk-jest-'
const ENV_KEY = 'CDK_JEST_TMPDIR'
const TMP_ENV_KEYS = ['TMPDIR', 'TMP', 'TEMP']
const SIGNAL_EXIT_CODES = { SIGINT: 130, SIGTERM: 143, SIGHUP: 129 }

let removeOnSignalAndExit = undefined

function removeOwnDir(dir) {
	// 環境変数が壊れていても、このモジュールが作った形のディレクトリ以外は消さない。
	if (!dir || !path.isAbsolute(dir) || !path.basename(dir).startsWith(DIR_PREFIX)) {
		return
	}
	fs.rmSync(dir, { recursive: true, force: true, maxRetries: 3, retryDelay: 100 })
}

function setup() {
	const dir = fs.mkdtempSync(path.join(fs.realpathSync(os.tmpdir()), DIR_PREFIX))
	process.env[ENV_KEY] = dir
	for (const key of TMP_ENV_KEYS) {
		process.env[key] = dir
	}

	// teardown が走らない終了（Ctrl-C、予期しない例外）でも自分のディレクトリを消す。
	removeOnSignalAndExit = () => {
		try {
			removeOwnDir(dir)
		} catch {
			// 終了処理中の失敗で元の終了理由を隠さない。
		}
	}
	process.once('exit', removeOnSignalAndExit)
	for (const [signal, code] of Object.entries(SIGNAL_EXIT_CODES)) {
		process.once(signal, () => process.exit(code))
	}
}

function teardown() {
	const dir = process.env[ENV_KEY]
	try {
		removeOwnDir(dir)
	} catch (error) {
		console.warn(`Jest 用の一時ディレクトリ ${dir} を削除できませんでした: ${error}`)
	}
	if (removeOnSignalAndExit) {
		process.removeListener('exit', removeOnSignalAndExit)
		removeOnSignalAndExit = undefined
	}
}

module.exports = { ENV_KEY, setup, teardown }
