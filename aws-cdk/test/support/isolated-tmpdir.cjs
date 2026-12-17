// Jest 1 回の実行専用の一時ディレクトリを用意し、終了時に丸ごと削除する。
//
// `new cdk.App()` は outdir 省略時に OS の一時ディレクトリへ `cdk.out*` を作り、
// 自動では消さない。テストごとに個別に消すのではなく、ワーカーと子プロセスが
// 参照する TMPDIR（Windows は TMP/TEMP）をこのディレクトリへ向けて、
// テストの書き方に依存せず出力を回収する。
//
// - 並行する複数の Jest 実行は mkdtemp で別々のディレクトリを得るため、互いの出力を消さない。
// - 削除するのは mkdtemp が返した自分のディレクトリだけ。環境変数や glob から削除先を決めない。
// - SIGKILL ではクリーンアップできない。その場合は `cdk-jest-*` が残る。
const fs = require('node:fs')
const os = require('node:os')
const path = require('node:path')

const TMP_ENV_KEYS = ['TMPDIR', 'TMP', 'TEMP']
const SIGNAL_EXIT_CODES = { SIGINT: 130, SIGTERM: 143, SIGHUP: 129 }

// setup が作ったものだけを持つ。teardown はこれ以外を消さず、環境変数とハンドラも元に戻す。
let current

function removeDir(dir) {
	fs.rmSync(dir, { recursive: true, force: true, maxRetries: 3, retryDelay: 100 })
}

function setup() {
	const dir = fs.mkdtempSync(path.join(fs.realpathSync(os.tmpdir()), 'cdk-jest-'))
	const savedEnv = TMP_ENV_KEYS.map((key) => [key, process.env[key]])
	for (const key of TMP_ENV_KEYS) {
		process.env[key] = dir
	}

	// teardown が走らない終了（Ctrl-C、予期しない例外）でも自分のディレクトリを消す。
	const onExit = () => {
		try {
			removeDir(dir)
		} catch {
			// 終了処理中の失敗で元の終了理由を隠さない。
		}
	}
	const signalListeners = Object.entries(SIGNAL_EXIT_CODES).map(([signal, code]) => [signal, () => process.exit(code)])
	process.once('exit', onExit)
	for (const [signal, listener] of signalListeners) {
		process.once(signal, listener)
	}
	current = { dir, savedEnv, onExit, signalListeners }
}

function teardown() {
	if (!current) {
		return
	}
	const { dir, savedEnv, onExit, signalListeners } = current
	current = undefined

	// --watchAll は globalSetup を再実行する。削除済みのパスを指したままにしない。
	for (const [key, value] of savedEnv) {
		if (value === undefined) {
			delete process.env[key]
		} else {
			process.env[key] = value
		}
	}
	process.removeListener('exit', onExit)
	for (const [signal, listener] of signalListeners) {
		process.removeListener(signal, listener)
	}
	try {
		removeDir(dir)
	} catch (error) {
		console.warn(`Jest 用の一時ディレクトリ ${dir} を削除できませんでした: ${error}`)
	}
}

module.exports = { setup, teardown }
