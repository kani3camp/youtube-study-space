#!/usr/bin/env node
import * as fs from 'node:fs'
import {
	runProductionTemplateMatchCli,
	TEMPLATE_MATCH_RESULTS,
	type TemplateMatchResult,
} from '../lib/production-template-match'

// 出力は固定の 1 行だけにする（テンプレート本文・パス・例外メッセージは出さない）。
let result: TemplateMatchResult = TEMPLATE_MATCH_RESULTS.invalid
try {
	result = runProductionTemplateMatchCli(process.argv.slice(2), (filePath) => fs.readFileSync(filePath, 'utf8'))
} catch {
	result = TEMPLATE_MATCH_RESULTS.invalid
}
if (result.exitCode === 0) {
	console.log(result.line)
} else {
	console.error(result.line)
}
process.exitCode = result.exitCode
