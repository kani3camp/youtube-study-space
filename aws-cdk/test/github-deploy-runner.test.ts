import * as fs from 'node:fs'
import * as os from 'node:os'
import * as path from 'node:path'
import {
	AbortError,
	BaseCredentials,
	DiffMethod,
	type IoRequest,
	PermissionChangeType,
	ToolkitError,
	Toolkit,
} from '@aws-cdk/toolkit-lib'
import * as cdk from 'aws-cdk-lib'
import * as iam from 'aws-cdk-lib/aws-iam'
import * as sns from 'aws-cdk-lib/aws-sns'
import {
	changeSetDiffMethod,
	classifyDiff,
	classifyFailure,
	deployChangeSetName,
	execute,
	isPublishableSummary,
	PUBLISHED_LINES,
	runFromEnvironment,
	SilentDecisionIoHost,
	securityApproval,
	stackSelector,
	type ToolkitLike,
} from '../lib/github-deploy-runner'
import { loadGitHubDeployTargets } from '../lib/github-deploy-targets'

const config = loadGitHubDeployTargets()
const target = config.targets.development
const SECRET = 'Zq9SecretValue123'
const SHA = 'a'.repeat(40)

// 公開してよい行の完全な列挙（.github/scripts/test_ci_aws_cdk_deploy.py と同じ）。
const ALLOWED_LINES = [
	'NO_CHANGES',
	'CHANGES_PRESENT',
	'CHANGES UNKNOWN',
	'SECURITY_CHANGES',
	'RESULT ok',
	'RESULT failed',
	'FAILURE security-approval-required',
	'FAILURE unexpected-prompt',
	'FAILURE prompt-declined',
	'FAILURE synth-failed',
	'FAILURE authentication-failed',
	'FAILURE bootstrap-required',
	'FAILURE change-set-creation-failed',
	'FAILURE asset-build-failed',
	'FAILURE asset-publish-failed',
	'FAILURE stack-deployment-failed',
	'FAILURE access-denied',
	'FAILURE cloudformation-validation-error',
	'FAILURE throttled',
	'FAILURE unclassified',
]

const expectPublishable = (lines: string[]) => {
	for (const line of lines) {
		expect(ALLOWED_LINES).toContain(line)
	}
	expect(isPublishableSummary(lines)).toBe(true)
	expect(lines.join('\n')).not.toContain(SECRET)
}

const CHANGE_SET_NAME = 'gha-123-1'

const request = <T>(
	code: string,
	data: unknown,
	defaultResponse: T,
): IoRequest<unknown, T> =>
	({
		time: new Date(),
		level: 'info',
		action: 'deploy',
		code,
		message: `${SECRET} Do you wish to deploy these changes?`,
		data,
		defaultResponse,
	}) as IoRequest<unknown, T>

const confirmDeploy = (permissionChangeType: unknown) =>
	request('CDK_TOOLKIT_I5060', { permissionChangeType, motivation: SECRET }, true)

describe('published lines', () => {
	test('the runner can publish exactly the allowlisted fixed codes', () => {
		expect([...PUBLISHED_LINES].sort()).toEqual([...ALLOWED_LINES].sort())
	})

	// .github/scripts/test_ci_aws_cdk_deploy.py の組み合わせの規則と同じ。
	test.each([
		[['NO_CHANGES', 'RESULT ok'], true],
		[['CHANGES_PRESENT', 'SECURITY_CHANGES', 'RESULT ok'], true],
		[['CHANGES UNKNOWN', 'SECURITY_CHANGES', 'RESULT ok'], true],
		[['FAILURE unclassified', 'RESULT failed'], true],
		[['CHANGES_PRESENT', 'SECURITY_CHANGES', 'FAILURE security-approval-required', 'RESULT failed'], true],
		// 成功には変更の状態がちょうど 1 つ必要。
		[['RESULT ok'], false],
		[['NO_CHANGES', 'CHANGES_PRESENT', 'RESULT ok'], false],
		[['NO_CHANGES', 'CHANGES_PRESENT', 'FAILURE unclassified', 'RESULT failed'], false],
		// FAILURE は 1 つまでで、RESULT failed と対になる。
		[['FAILURE throttled', 'FAILURE unclassified', 'RESULT failed'], false],
		[['NO_CHANGES', 'FAILURE throttled', 'RESULT ok'], false],
		[['NO_CHANGES', 'RESULT failed'], false],
		[['RESULT failed'], false],
		// SECURITY_CHANGES は変更あり・不明と一緒のときだけ。
		[['NO_CHANGES', 'SECURITY_CHANGES', 'RESULT ok'], false],
		[['SECURITY_CHANGES', 'FAILURE security-approval-required', 'RESULT failed'], false],
		// 重複・RESULT の位置・許可しない行。
		[['NO_CHANGES', 'NO_CHANGES', 'RESULT ok'], false],
		[['RESULT ok', 'NO_CHANGES'], false],
		[['NO_CHANGES', 'RESULT ok', 'RESULT ok'], false],
		[['NO_CHANGES', `FAILURE ${SECRET}`, 'RESULT failed'], false],
		[[], false],
	])('%j -> %s', (lines, expected) => {
		expect(isPublishableSummary(lines)).toBe(expected)
	})
})

describe('deploy change set name', () => {
	test('is unique per run attempt and satisfies the CloudFormation name rule', () => {
		const name = deployChangeSetName({ GITHUB_RUN_ID: '9876543210', GITHUB_RUN_ATTEMPT: '2' })
		expect(name).toBe('gha-9876543210-2')
		expect(name).toMatch(/^[a-zA-Z][-a-zA-Z0-9]{0,127}$/)
		expect(name).not.toBe('cdk-deploy-change-set')
	})

	test.each([
		[{}],
		[{ GITHUB_RUN_ID: '123' }],
		[{ GITHUB_RUN_ATTEMPT: '1' }],
		[{ GITHUB_RUN_ID: '0', GITHUB_RUN_ATTEMPT: '1' }],
		[{ GITHUB_RUN_ID: '123', GITHUB_RUN_ATTEMPT: '0' }],
		[{ GITHUB_RUN_ID: '12_3', GITHUB_RUN_ATTEMPT: '1' }],
		[{ GITHUB_RUN_ID: '123', GITHUB_RUN_ATTEMPT: '1\n' }],
		[{ GITHUB_RUN_ID: '1'.repeat(21), GITHUB_RUN_ATTEMPT: '1' }],
	])('rejects %j', (env) => {
		expect(() => deployChangeSetName(env)).toThrow(ToolkitError)
	})
})

describe('toolkit options', () => {
	test('diff uses a change set and never falls back to a template comparison', () => {
		const method = changeSetDiffMethod(target)
		expect(method.method).toBe('change-set')
		expect(method.options).toEqual({
			fallbackToTemplate: false,
			parameters: target.parameters,
		})
	})

	test('only AwsCdkStack is selected, without its dependencies', () => {
		expect(stackSelector(config.stackName)).toEqual({
			strategy: 'pattern-must-match-single',
			patterns: ['AwsCdkStack'],
			expand: 'none',
		})
	})
})

describe('deploy confirmation matches --require-approval broadening / never', () => {
	const cases: Array<[unknown, boolean, boolean, boolean]> = [
		// [permissionChangeType, approved, response, securityApprovalRequired]
		[PermissionChangeType.BROADENING, false, false, true],
		[PermissionChangeType.BROADENING, true, true, false],
		[PermissionChangeType.NON_BROADENING, false, true, false],
		[PermissionChangeType.NONE, false, true, false],
		[PermissionChangeType.NONE, true, true, false],
		['something-new', false, false, true],
		[undefined, false, false, true],
	]
	test.each(cases)('%s approved=%s', async (type, approved, response, required) => {
		const host = new SilentDecisionIoHost(approved)
		await expect(host.requestResponse(confirmDeploy(type))).resolves.toBe(response)
		expect(host.securityApprovalRequired).toBe(required)
		expect(host.unexpectedPrompt).toBe(false)
	})

	test('every other prompt is declined, even when its default is to confirm', async () => {
		for (const approved of [false, true]) {
			const host = new SilentDecisionIoHost(approved)
			for (const code of ['CDK_TOOLKIT_I5050', 'CDK_TOOLKIT_I7010', 'CDK_TOOLKIT_I9999']) {
				await expect(host.requestResponse(request(code, {}, true))).resolves.toBe(false)
			}
			await expect(
				host.requestResponse(request('CDK_SDK_I1100', {}, '123456')),
			).rejects.toThrow()
			expect(host.unexpectedPrompt).toBe(true)
		}
	})
})

describe('diff decisions', () => {
	test('only the decision flags of a stack diff are kept', async () => {
		const host = new SilentDecisionIoHost(false)
		await host.notify({
			time: new Date(),
			level: 'result',
			action: 'diff',
			code: 'CDK_TOOLKIT_I4002',
			message: SECRET,
			data: {
				numStacksWithChanges: 1,
				permissionChanges: PermissionChangeType.BROADENING,
				formattedDiff: { diff: SECRET, security: SECRET },
				diffs: { AwsCdkStack: SECRET },
			},
		})
		await host.notify({ time: new Date(), level: 'info', action: 'diff', message: SECRET, data: SECRET })
		expect(host.diffReports).toEqual([{ numStacksWithChanges: 1, permissionChanges: 'broadening' }])
		expect(JSON.stringify(host)).not.toContain(SECRET)
	})

	const report = (numStacksWithChanges: number, permissionChanges: string) => [
		{ numStacksWithChanges, permissionChanges },
	]
	const diffs = (isEmpty: boolean) => ({ AwsCdkStack: { isEmpty } })
	test.each([
		// I4002 の値を正とし、戻り値の TemplateDiff が空なら変更なしである向きだけを確かめる。
		[report(0, 'none'), diffs(true), ['NO_CHANGES']],
		// CDK のメタデータや化けた文字だけの変更は、CLI と同じく変更なしとする。
		[report(0, 'none'), diffs(false), ['NO_CHANGES']],
		[report(1, 'none'), diffs(false), ['CHANGES_PRESENT']],
		[report(1, 'non-broadening'), diffs(false), ['CHANGES_PRESENT']],
		[report(1, 'broadening'), diffs(false), ['CHANGES_PRESENT', 'SECURITY_CHANGES']],
		// 以下は整合しないので確定しない。
		[report(1, 'none'), diffs(true), ['CHANGES UNKNOWN']],
		[report(0, 'broadening'), diffs(false), ['CHANGES UNKNOWN', 'SECURITY_CHANGES']],
		[report(0, 'non-broadening'), diffs(false), ['CHANGES UNKNOWN']],
		[report(0, 'non-broadening'), diffs(true), ['CHANGES UNKNOWN']],
		[report(2, 'none'), diffs(false), ['CHANGES UNKNOWN']],
		[report(-1, 'none'), diffs(false), ['CHANGES UNKNOWN']],
		[report(1, 'unknown'), diffs(false), ['CHANGES UNKNOWN', 'SECURITY_CHANGES']],
		[[], diffs(false), ['CHANGES UNKNOWN']],
		[[...report(0, 'none'), ...report(0, 'none')], diffs(true), ['CHANGES UNKNOWN']],
		[report(0, 'none'), {}, ['CHANGES UNKNOWN']],
		[report(0, 'none'), { ...diffs(true), Other: { isEmpty: true } }, ['CHANGES UNKNOWN']],
		[report(0, 'none'), { Other: { isEmpty: true } }, ['CHANGES UNKNOWN']],
	])('%j %j', (reports, templateDiffs, expected) => {
		const lines = classifyDiff(reports, templateDiffs, 'AwsCdkStack')
		expect(lines).toEqual(expected)
		expectPublishable([...lines, 'RESULT ok'])
	})
})

describe('failure classification reads only error types and names', () => {
	const awsError = (name: string) => Object.assign(new Error(SECRET), { name })
	test.each([
		// 外側の例外から順にたどり、最初に分類できたもの 1 つだけを公開する。
		[
			ToolkitError.withCause('ChangeSetCreationFailed', SECRET, awsError('AccessDenied')),
			'change-set-creation-failed',
		],
		[ToolkitError.withCause('X', SECRET, awsError('AccessDenied')), 'access-denied'],
		[new ToolkitError('AssetPublishFailed', SECRET), 'asset-publish-failed'],
		[new ToolkitError('AssetBuildFailed', SECRET), 'asset-build-failed'],
		[
			ToolkitError.withCause('X', SECRET, awsError('ValidationError')),
			'cloudformation-validation-error',
		],
		[ToolkitError.withCause('X', SECRET, awsError('ThrottlingException')), 'throttled'],
		[new AbortError('RollbackAborted', SECRET), 'prompt-declined'],
		[awsError('ExpiredToken'), 'authentication-failed'],
		[new ToolkitError('InvalidRunIdentity', SECRET), 'unclassified'],
		[new Error(SECRET), 'unclassified'],
		[SECRET, 'unclassified'],
		[undefined, 'unclassified'],
	])('%#', (error, expected) => {
		const code = classifyFailure(error, new SilentDecisionIoHost(false))
		expect(code).toBe(expected)
		expectPublishable([`FAILURE ${code}`, 'RESULT failed'])
	})

	test('a declined security confirmation is reported as such', async () => {
		const host = new SilentDecisionIoHost(false)
		await host.requestResponse(confirmDeploy(PermissionChangeType.BROADENING))
		expect(classifyFailure(new AbortError('DeployAborted', SECRET), host)).toBe(
			'security-approval-required',
		)
	})

	test('an unexpected prompt outranks the error it caused', async () => {
		const host = new SilentDecisionIoHost(false)
		await host.requestResponse(request('CDK_TOOLKIT_I5050', {}, true))
		expect(
			classifyFailure(ToolkitError.withCause('X', SECRET, awsError('ThrottlingException')), host),
		).toBe('unexpected-prompt')
	})
})

describe('execute with a toolkit double', () => {
	const cx = {} as never

	test('deploy runs the change set of this run attempt with existing parameters kept', async () => {
		const deploy = jest.fn().mockResolvedValue({ stacks: [] })
		const toolkit = { diff: jest.fn(), deploy } as unknown as ToolkitLike
		const lines = await execute(
			toolkit,
			new SilentDecisionIoHost(false),
			cx,
			config,
			target,
			'deploy',
			deployChangeSetName({ GITHUB_RUN_ID: '9876543210', GITHUB_RUN_ATTEMPT: '3' }),
		)
		// 確認が求められずに終わっても、何も変えなかったとは確定できない。
		expect(lines).toEqual(['CHANGES UNKNOWN', 'RESULT ok'])
		const options = deploy.mock.calls[0][1]
		expect(options.stacks).toEqual(stackSelector('AwsCdkStack'))
		// 既定名（cdk-deploy-change-set）ではなく、実行ごとの名前を使う。
		expect(options.deploymentMethod).toEqual({
			method: 'change-set',
			changeSetName: 'gha-9876543210-3',
		})
		expect(options.parameters.keepExistingParameters).toBe(true)
		expect(Object.fromEntries(options.parameters.parameters)).toEqual(target.parameters)
	})

	// toolkit.deploy() と同じく、確認で false が返れば DeployAborted を投げる。
	const deployAsking = (permissionChangeType: string) =>
		({
			diff: jest.fn(),
			deploy: jest.fn(async function (this: unknown) {
				const confirmed = await host.requestResponse(confirmDeploy(permissionChangeType))
				process.stdout.write(`${SECRET}\n`)
				if (!confirmed) {
					throw new AbortError('DeployAborted', SECRET)
				}
				return { stacks: [] }
			}),
		}) as unknown as ToolkitLike
	let host: SilentDecisionIoHost
	test.each([
		// 確認が求められた（変更セットに変更があった）ので、どれも CHANGES_PRESENT になる。
		[
			'broadening',
			false,
			['CHANGES_PRESENT', 'SECURITY_CHANGES', 'FAILURE security-approval-required', 'RESULT failed'],
		],
		['broadening', true, ['CHANGES_PRESENT', 'SECURITY_CHANGES', 'RESULT ok']],
		[
			'something-new',
			false,
			['CHANGES_PRESENT', 'SECURITY_CHANGES', 'FAILURE security-approval-required', 'RESULT failed'],
		],
		['something-new', true, ['CHANGES_PRESENT', 'SECURITY_CHANGES', 'RESULT ok']],
		['non-broadening', false, ['CHANGES_PRESENT', 'RESULT ok']],
		['none', false, ['CHANGES_PRESENT', 'RESULT ok']],
	])('deploy %s approved=%s', async (type, approved, expected) => {
		host = new SilentDecisionIoHost(approved as boolean)
		const write = jest.spyOn(process.stdout, 'write').mockImplementation(() => true)
		try {
			const lines = await execute(deployAsking(type as string), host, cx, config, target, 'deploy', CHANGE_SET_NAME)
			expect(lines).toEqual(expected)
			expectPublishable(lines)
		} finally {
			write.mockRestore()
		}
	})

	// toolkit-lib 1.46.2 の deploy-stack.js（changeSetDeployment）と同じ順序の二重化: 変更セットを作り、空かどうかを
	// 判定する前に削除保護を更新し、空なら確認（CDK_TOOLKIT_I5060）を出さずに noOp で終わる。削除保護の更新は
	// debug の文字列でしか通知されない。
	test('a deploy that only changes termination protection is never reported as NO_CHANGES', async () => {
		const host = new SilentDecisionIoHost(false)
		const stack = { terminationProtection: true }
		const deploy = jest.fn(async () => {
			const desired = false
			if (stack.terminationProtection !== desired) {
				// ioHelper.defaults.debug(): code も data もない文字列だけの通知。
				await host.notify({
					time: new Date(),
					level: 'debug',
					action: 'deploy',
					message: 'Updating termination protection from true to false for stack AwsCdkStack',
					data: undefined,
				})
				stack.terminationProtection = desired
			}
			// テンプレートに差分がないので変更セットは空になり、確認は出ない。
			await host.notify({
				time: new Date(),
				level: 'info',
				action: 'deploy',
				code: 'CDK_TOOLKIT_I5900',
				message: 'AwsCdkStack (no changes)',
				data: { type: 'did-deploy-stack', noOp: true, outputs: {}, stackArn: SECRET },
			})
			return { stacks: [] }
		})
		const toolkit = { diff: jest.fn(), deploy } as unknown as ToolkitLike
		const lines = await execute(toolkit, host, cx, config, target, 'deploy', CHANGE_SET_NAME)
		expect(stack.terminationProtection).toBe(false)
		expect(lines).not.toContain('NO_CHANGES')
		expect(lines).toEqual(['CHANGES UNKNOWN', 'RESULT ok'])
		expectPublishable(lines)
	})

	test('a deploy that fails before the confirmation reports no change state', async () => {
		const deploy = jest.fn(async () => {
			throw ToolkitError.withCause('X', SECRET, Object.assign(new Error(SECRET), { name: 'ExpiredToken' }))
		})
		const toolkit = { diff: jest.fn(), deploy } as unknown as ToolkitLike
		const lines = await execute(toolkit, new SilentDecisionIoHost(false), cx, config, target, 'deploy', CHANGE_SET_NAME)
		expect(lines).toEqual(['FAILURE authentication-failed', 'RESULT failed'])
		expectPublishable(lines)
	})

	test('diff passes the change-set method and the single-stack selector', async () => {
		const diff = jest.fn(async () => {
			throw ToolkitError.withCause('ChangeSetCreationFailed', SECRET, new Error(SECRET))
		})
		const toolkit = { diff, deploy: jest.fn() } as unknown as ToolkitLike
		const lines = await execute(toolkit, new SilentDecisionIoHost(false), cx, config, target, 'diff', CHANGE_SET_NAME)
		expect(lines).toEqual(['FAILURE change-set-creation-failed', 'RESULT failed'])
		expect(diff).toHaveBeenCalledWith(cx, {
			stacks: stackSelector('AwsCdkStack'),
			method: changeSetDiffMethod(target),
		})
	})
})

describe('the real toolkit distinguishes the four diff states without reading text', () => {
	// 実際の合成と差分を行うため、CI の遅いランナーでも収まる時間にする。
	const TIMEOUT = 120_000
	let workdir: string
	let template: Record<string, any>
	const app = async (props: { outdir?: string }) => {
		const root = new cdk.App({ outdir: props.outdir })
		const stack = new cdk.Stack(root, 'AwsCdkStack', {
			synthesizer: new cdk.CliCredentialsStackSynthesizer(),
		})
		const topic = new sns.Topic(stack, 'Topic', { displayName: SECRET })
		const role = new iam.Role(stack, 'Role', {
			assumedBy: new iam.ServicePrincipal('lambda.amazonaws.com'),
		})
		topic.grantPublish(role)
		return root.synth()
	}
	const newToolkit = (host: SilentDecisionIoHost) =>
		new Toolkit({ ioHost: host, sdkConfig: { baseCredentials: BaseCredentials.none() } })
	let counter = 0
	const diffAgainst = async (old: Record<string, any> | undefined) => {
		const host = new SilentDecisionIoHost(false)
		const toolkit = newToolkit(host)
		counter++
		const file = path.join(workdir, `old-${counter}.json`)
		if (old !== undefined) {
			fs.writeFileSync(file, JSON.stringify(old))
		}
		const cx = await toolkit.fromAssemblyBuilder(app, { outdir: path.join(workdir, `out-${counter}`) })
		const lines = await execute(toolkit, host, cx, config, target, 'diff', CHANGE_SET_NAME, DiffMethod.LocalFile(file))
		expectPublishable(lines)
		return lines
	}

	beforeAll(async () => {
		workdir = fs.mkdtempSync(path.join(os.tmpdir(), 'github-deploy-runner-'))
		const toolkit = newToolkit(new SilentDecisionIoHost(false))
		const cx = await toolkit.fromAssemblyBuilder(app, { outdir: path.join(workdir, 'base') })
		const assembly = await toolkit.synth(cx)
		template = structuredClone(assembly.cloudAssembly.getStackByName('AwsCdkStack').template)
		await assembly.dispose()
	}, TIMEOUT)
	afterAll(() => fs.rmSync(workdir, { recursive: true, force: true }))

	test('no changes', async () => {
		expect(await diffAgainst(template)).toEqual(['NO_CHANGES', 'RESULT ok'])
	}, TIMEOUT)

	test('changes without security impact', async () => {
		const old = structuredClone(template)
		const topic = Object.keys(old.Resources).find((id) => old.Resources[id].Type === 'AWS::SNS::Topic') as string
		old.Resources[topic].Properties.DisplayName = 'old'
		expect(await diffAgainst(old)).toEqual(['CHANGES_PRESENT', 'RESULT ok'])
	}, TIMEOUT)

	test('broadened permissions', async () => {
		const old = structuredClone(template)
		for (const id of Object.keys(old.Resources)) {
			if (old.Resources[id].Type === 'AWS::IAM::Policy') {
				delete old.Resources[id]
			}
		}
		expect(await diffAgainst(old)).toEqual(['CHANGES_PRESENT', 'SECURITY_CHANGES', 'RESULT ok'])
	}, TIMEOUT)

	test('failure', async () => {
		expect(await diffAgainst(undefined)).toEqual(['FAILURE unclassified', 'RESULT failed'])
	}, TIMEOUT)
})

describe('runner entry', () => {
	test('security approval needs the flag and the approved SHA of this run', () => {
		const env = {
			AWS_CDK_MODE: 'deploy',
			AWS_CDK_APPROVE_SECURITY_CHANGES: 'true',
			AWS_CDK_APPROVED_SHA: SHA,
			GITHUB_SHA: SHA,
		}
		expect(securityApproval(env)).toBe(true)
		expect(securityApproval({ ...env, AWS_CDK_APPROVED_SHA: 'b'.repeat(40) })).toBe(false)
		expect(securityApproval({ ...env, AWS_CDK_APPROVED_SHA: '' , GITHUB_SHA: '' })).toBe(false)
		expect(securityApproval({ ...env, AWS_CDK_APPROVE_SECURITY_CHANGES: 'false' })).toBe(false)
		expect(securityApproval({ ...env, AWS_CDK_MODE: 'diff' })).toBe(false)
	})

	test('an unknown target writes only a fixed failure', async () => {
		const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'github-deploy-entry-'))
		try {
			const resultFile = path.join(dir, 'result')
			const code = await runFromEnvironment(
				{ config, targetName: 'production', mode: 'diff', resultFile, outdir: path.join(dir, 'out'), appDirectory: dir },
				{},
			)
			expect(code).toBe(1)
			expect(fs.readFileSync(resultFile, 'utf8')).toBe('FAILURE unclassified\nRESULT failed\n')
		} finally {
			fs.rmSync(dir, { recursive: true, force: true })
		}
	})

	test('a run without a valid run identity writes only a fixed failure', async () => {
		const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'github-deploy-entry-'))
		try {
			const resultFile = path.join(dir, 'result')
			const code = await runFromEnvironment(
				{ config, targetName: 'development', mode: 'deploy', resultFile, outdir: path.join(dir, 'out'), appDirectory: dir },
				{ GITHUB_RUN_ID: '123' },
			)
			expect(code).toBe(1)
			expect(fs.readFileSync(resultFile, 'utf8')).toBe('FAILURE unclassified\nRESULT failed\n')
		} finally {
			fs.rmSync(dir, { recursive: true, force: true })
		}
	})
})
