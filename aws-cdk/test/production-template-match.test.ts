import { spawnSync } from 'node:child_process'
import * as fs from 'node:fs'
import * as os from 'node:os'
import * as path from 'node:path'
import * as cdk from 'aws-cdk-lib'
import { configureApp } from '../lib/app'
import {
	checkProductionTemplateMatch,
	runProductionTemplateMatchCli,
	TEMPLATE_MATCH_RESULTS,
} from '../lib/production-template-match'

type Template = Record<string, any>

const synthesizeProductionTemplate = (): Template => {
	// 手作業手順の `pnpm cdk:synth AwsCdkStack` と同じ構成（必須パラメータの Rules を含む）で合成する。
	const app = new cdk.App()
	configureApp(app, false)
	return structuredClone(app.synth().getStackByName('AwsCdkStack').template) as Template
}

// CloudFormation の GetTemplate が日次バッチ SFN の DefinitionString にある非 ASCII を '?' に置き換えた読み戻しを再現する。
const withKnownSfnReadbackMangling = (template: Template): Template => {
	const mangled = structuredClone(template)
	const join = mangled.Resources.dailybatchsfn40EFB89E.Properties.DefinitionString['Fn::Join']
	join[1] = join[1].map((part: unknown) => (typeof part === 'string' ? part.replace(/[^\x00-\x7F]/g, '?') : part))
	return mangled
}

const getTemplateOutput = (template: Template): string =>
	JSON.stringify({ TemplateBody: template, StagesAvailable: ['Original', 'Processed'] })

describe('production template match check', () => {
	const synthesized = synthesizeProductionTemplate()
	const synthesizedText = JSON.stringify(synthesized)
	const deployed = withKnownSfnReadbackMangling(synthesized)

	test('the fixture contains the known SFN non-ASCII readback and the required-parameter rule', () => {
		expect(JSON.stringify(deployed)).not.toBe(synthesizedText)
		expect(synthesized.Rules?.RequireGoogleCloudProject).toBeDefined()
	})

	test('accepts a deployed template that differs only by the known SFN non-ASCII -> ? readback', () => {
		expect(checkProductionTemplateMatch(getTemplateOutput(deployed), synthesizedText)).toBe(
			TEMPLATE_MATCH_RESULTS.match,
		)
		expect(checkProductionTemplateMatch(getTemplateOutput(synthesized), synthesizedText)).toBe(
			TEMPLATE_MATCH_RESULTS.match,
		)
		// TemplateBody が JSON 文字列で返る形式も同じく扱う。
		const stringBody = JSON.stringify({ TemplateBody: JSON.stringify(deployed) })
		expect(checkProductionTemplateMatch(stringBody, synthesizedText)).toBe(TEMPLATE_MATCH_RESULTS.match)
	})

	test('rejects removal of a required-parameter rule from the synthesized template', () => {
		const withoutRule = structuredClone(synthesized)
		delete withoutRule.Rules.RequireGoogleCloudProject
		expect(checkProductionTemplateMatch(getTemplateOutput(deployed), JSON.stringify(withoutRule))).toBe(
			TEMPLATE_MATCH_RESULTS.mismatch,
		)
	})

	test.each([
		['Parameters', (t: Template) => (t.Parameters.GoogleCloudProject.Description = 'changed')],
		['Outputs', (t: Template) => (t.Outputs = { ...(t.Outputs ?? {}), Added: { Value: 'x' } })],
		['Conditions', (t: Template) => (t.Conditions = { ...(t.Conditions ?? {}), Added: { 'Fn::Equals': ['a', 'b'] } })],
		['Description', (t: Template) => (t.Description = 'changed')],
		['Metadata', (t: Template) => (t.Metadata = { ...(t.Metadata ?? {}), Added: 'x' })],
	])('rejects a top-level %s change', (_section, mutate) => {
		const changed = structuredClone(synthesized)
		mutate(changed)
		expect(checkProductionTemplateMatch(getTemplateOutput(deployed), JSON.stringify(changed))).toBe(
			TEMPLATE_MATCH_RESULTS.mismatch,
		)
	})

	test('rejects a resource change and a temporary Metadata key left on the deployed template', () => {
		const leftover = structuredClone(deployed)
		leftover.Resources.BatchLogGroupFA0EEAC1.Metadata = {
			...(leftover.Resources.BatchLogGroupFA0EEAC1.Metadata ?? {}),
			'role-switch': '1',
		}
		expect(checkProductionTemplateMatch(getTemplateOutput(leftover), synthesizedText)).toBe(
			TEMPLATE_MATCH_RESULTS.mismatch,
		)
	})

	test('treats malformed input as invalid rather than a match', () => {
		for (const [deployedText, synthesizedInput] of [
			['not json', synthesizedText],
			[getTemplateOutput(deployed), 'not json'],
			[JSON.stringify(deployed), synthesizedText], // get-template の出力ではなくテンプレート本体
			[JSON.stringify({ TemplateBody: 'not json' }), synthesizedText],
			[JSON.stringify({ TemplateBody: {} }), synthesizedText],
		]) {
			expect(checkProductionTemplateMatch(deployedText, synthesizedInput)).toBe(TEMPLATE_MATCH_RESULTS.invalid)
		}
		expect(runProductionTemplateMatchCli(['only-one'], () => '{}')).toBe(TEMPLATE_MATCH_RESULTS.invalid)
		expect(
			runProductionTemplateMatchCli(['a', 'b'], () => {
				throw new Error('ENOENT')
			}),
		).toBe(TEMPLATE_MATCH_RESULTS.invalid)
	})

	test('CLI exits 0/1/2 with only a fixed result line', () => {
		const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'template-match-cli-'))
		try {
			const deployedFile = path.join(dir, 'deployed.json')
			const synthesizedFile = path.join(dir, 'synthesized.json')
			const withoutRuleFile = path.join(dir, 'without-rule.json')
			fs.writeFileSync(deployedFile, getTemplateOutput(deployed))
			fs.writeFileSync(synthesizedFile, synthesizedText)
			const withoutRule = structuredClone(synthesized)
			delete withoutRule.Rules.RequireGoogleCloudProject
			fs.writeFileSync(withoutRuleFile, JSON.stringify(withoutRule))

			const run = (...args: string[]) =>
				spawnSync(process.execPath, [path.resolve(__dirname, '../bin/check-production-template-match.js'), ...args], {
					encoding: 'utf8',
				})

			const matched = run(deployedFile, synthesizedFile)
			expect(matched.status).toBe(0)
			expect(matched.stdout).toBe('TEMPLATE_MATCH\n')
			expect(matched.stderr).toBe('')

			const mismatched = run(deployedFile, withoutRuleFile)
			expect(mismatched.status).toBe(1)
			expect(mismatched.stdout).toBe('')
			expect(mismatched.stderr).toBe('TEMPLATE_MISMATCH\n')

			for (const args of [[deployedFile], [deployedFile, path.join(dir, 'missing.json')], [synthesizedFile, synthesizedFile]]) {
				const invalid = run(...args)
				expect(invalid.status).toBe(2)
				expect(invalid.stdout).toBe('')
				expect(invalid.stderr).toBe('TEMPLATE_INPUT_INVALID\n')
			}
		} finally {
			fs.rmSync(dir, { recursive: true, force: true })
		}
	})

	// README の手順と同じ呼び出し方（pnpm スクリプト経由）で確かめる。pnpm は非ゼロの終了コードを 1 にまとめるため、
	// 不一致と入力不正は出力行で区別する。
	test('published pnpm script exits zero only on match and prints only the fixed result line', () => {
		const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'template-match-pnpm-'))
		try {
			const deployedFile = path.join(dir, 'deployed.json')
			const synthesizedFile = path.join(dir, 'synthesized.json')
			const withoutRuleFile = path.join(dir, 'without-rule.json')
			fs.writeFileSync(deployedFile, getTemplateOutput(deployed))
			fs.writeFileSync(synthesizedFile, synthesizedText)
			const withoutRule = structuredClone(synthesized)
			delete withoutRule.Rules.RequireGoogleCloudProject
			fs.writeFileSync(withoutRuleFile, JSON.stringify(withoutRule))

			const execPath = process.env.npm_execpath
			const [command, prefix] =
				execPath && path.basename(execPath).includes('pnpm')
					? [process.execPath, [execPath]]
					: ['pnpm', [] as string[]]
			const run = (...args: string[]) =>
				spawnSync(command, [...prefix, '--silent', 'prod:check-template-match', ...args], {
					cwd: path.resolve(__dirname, '..'),
					encoding: 'utf8',
				})

			const matched = run(deployedFile, synthesizedFile)
			expect(matched.status).toBe(0)
			expect(matched.stdout).toBe('TEMPLATE_MATCH\n')
			expect(matched.stderr).toBe('')

			const mismatched = run(deployedFile, withoutRuleFile)
			expect(mismatched.status).not.toBe(0)
			expect(mismatched.stdout).toBe('')
			expect(mismatched.stderr).toBe('TEMPLATE_MISMATCH\n')

			const invalid = run(synthesizedFile, synthesizedFile)
			expect(invalid.status).not.toBe(0)
			expect(invalid.stdout).toBe('')
			expect(invalid.stderr).toBe('TEMPLATE_INPUT_INVALID\n')
		} finally {
			fs.rmSync(dir, { recursive: true, force: true })
		}
	}, 180_000)
})
