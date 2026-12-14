import { matchesSynthesizedProductionTemplate } from './github-deploy-runner'

// 本番 AwsCdkStack の手作業手順（README「差分ゼロ時の RoleARN 切り替え手順」）で、デプロイ済みテンプレートと
// 合成済みテンプレートの全体（Rules / Parameters / Outputs などの最上位セクションを含む）が一致するかを判定する。
// CloudFormation の GetTemplate が日次バッチ SFN の既知の日本語を '?' に置き換える箇所だけを許容し、
// それ以外の差分はすべて不一致とする（比較本体は matchesSynthesizedProductionTemplate）。
//
// 公開ログやターミナルに残るため、出力は下の固定行だけにする。テンプレート本文、パス、JSON の解析エラー
// （本文の断片を含みうる）は出力しない。
export const TEMPLATE_MATCH_RESULTS = {
	match: { exitCode: 0, line: 'TEMPLATE_MATCH' },
	mismatch: { exitCode: 1, line: 'TEMPLATE_MISMATCH' },
	invalid: { exitCode: 2, line: 'TEMPLATE_INPUT_INVALID' },
} as const

export type TemplateMatchResult = (typeof TEMPLATE_MATCH_RESULTS)[keyof typeof TEMPLATE_MATCH_RESULTS]

const MAX_INPUT_BYTES = 5 * 1024 * 1024

const isRecord = (value: unknown): value is Record<string, unknown> =>
	typeof value === 'object' && value !== null && !Array.isArray(value)

const parseTemplateObject = (text: string): Record<string, unknown> | undefined => {
	const parsed: unknown = JSON.parse(text)
	return isRecord(parsed) ? parsed : undefined
}

// `aws cloudformation get-template --output json` の出力から TemplateBody を取り出す。
// AWS CLI は JSON テンプレートの TemplateBody をオブジェクトに展開して出力するが、文字列のまま返る場合にも対応する。
const extractDeployedTemplate = (getTemplateOutput: string): Record<string, unknown> | undefined => {
	const output = parseTemplateObject(getTemplateOutput)
	if (!output) return undefined
	const body = output.TemplateBody
	if (typeof body === 'string') return parseTemplateObject(body)
	return isRecord(body) ? body : undefined
}

export const checkProductionTemplateMatch = (
	getTemplateOutput: string,
	synthesizedTemplateText: string,
): TemplateMatchResult => {
	let deployed: Record<string, unknown> | undefined
	let synthesized: Record<string, unknown> | undefined
	try {
		deployed = extractDeployedTemplate(getTemplateOutput)
		synthesized = parseTemplateObject(synthesizedTemplateText)
	} catch {
		return TEMPLATE_MATCH_RESULTS.invalid
	}
	if (!deployed || !synthesized || !isRecord(deployed.Resources) || !isRecord(synthesized.Resources)) {
		return TEMPLATE_MATCH_RESULTS.invalid
	}
	return matchesSynthesizedProductionTemplate(deployed, synthesized)
		? TEMPLATE_MATCH_RESULTS.match
		: TEMPLATE_MATCH_RESULTS.mismatch
}

export type TemplateFileReader = (filePath: string) => string

// 引数: <get-template の出力ファイル> <cdk.out/AwsCdkStack.template.json>
export const runProductionTemplateMatchCli = (
	args: readonly string[],
	readFile: TemplateFileReader,
): TemplateMatchResult => {
	if (args.length !== 2 || args.some((arg) => arg.length === 0)) {
		return TEMPLATE_MATCH_RESULTS.invalid
	}
	let getTemplateOutput: string
	let synthesizedTemplateText: string
	try {
		getTemplateOutput = readFile(args[0])
		synthesizedTemplateText = readFile(args[1])
	} catch {
		return TEMPLATE_MATCH_RESULTS.invalid
	}
	if (
		Buffer.byteLength(getTemplateOutput) > MAX_INPUT_BYTES ||
		Buffer.byteLength(synthesizedTemplateText) > MAX_INPUT_BYTES
	) {
		return TEMPLATE_MATCH_RESULTS.invalid
	}
	return checkProductionTemplateMatch(getTemplateOutput, synthesizedTemplateText)
}
