import * as fs from 'node:fs'
import * as os from 'node:os'
import * as path from 'node:path'
import {
	AbortError,
	BaseCredentials,
	DiffMethod,
	type IoRequest,
	PermissionChangeType,
	StackParameters,
	ToolkitError,
	Toolkit,
} from '@aws-cdk/toolkit-lib'
import * as cdk from 'aws-cdk-lib'
import { Template } from 'aws-cdk-lib/assertions'
import * as iam from 'aws-cdk-lib/aws-iam'
import * as sns from 'aws-cdk-lib/aws-sns'
import { configureApp } from '../lib/app'
import { AwsCdkStack } from '../lib/aws-cdk-stack'
import {
	assertDescribesPreparedChangeSet,
	assertProductionTemplateStructure,
	changeSetDiffMethod,
	classifyDiff,
	classifyFailure,
	compareProductionTemplates,
	containsFnTransform,
	createAwsCliProductionCfnClient,
	deployChangeSetName,
	diffParameters,
	execute,
	inspectProductionTemplateDiff,
	isAllowedBootstrapImageUri,
	isPublishableSummary,
	matchesSynthesizedProductionTemplate,
	mergeChangeSetPages,
	PUBLISHED_LINES,
	resolveBootstrapQualifier,
	runFromEnvironment,
	SilentDecisionIoHost,
	securityApproval,
	stackSelector,
	validateProductionChangeSet,
	validateProductionChangeSetParameters,
	verifyProductionExecutionRole,
	type ProductionCfnClient,
	type ToolkitLike,
} from '../lib/github-deploy-runner'
import { loadGitHubDeployTargets, productionRoles } from '../lib/github-deploy-targets'
import {
	executionPolicyDocument,
	PRODUCTION_BATCH_TASK_DEFINITION,
	PRODUCTION_LAMBDA_TARGETS,
	PRODUCTION_SFN_POLICIES,
	resolveExecutionTargets,
} from '../lib/github-production-execution'
import { sampleInventory } from './support/production-inventory'

const config = loadGitHubDeployTargets()
const target = config.targets.development
const prodTarget = config.targets.production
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
	'FAILURE disallowed-production-change',
	'FAILURE execution-role-unverified',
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
const executionRoleReady = () => {}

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
				{ config, targetName: 'staging', mode: 'diff', resultFile, outdir: path.join(dir, 'out'), appDirectory: dir },
				{},
			)
			expect(code).toBe(1)
			expect(fs.readFileSync(resultFile, 'utf8')).toBe('FAILURE unclassified\nRESULT failed\n')
		} finally {
			fs.rmSync(dir, { recursive: true, force: true })
		}
	})

	test('production deploy requires approved_sha and rejects approve_security_changes', async () => {
		const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'github-deploy-entry-prod-'))
		try {
			const resultFile = path.join(dir, 'result')
			for (const env of [
				{ AWS_CDK_MODE: 'deploy', GITHUB_SHA: SHA, AWS_CDK_APPROVED_SHA: '' },
				{ AWS_CDK_MODE: 'deploy', GITHUB_SHA: SHA, AWS_CDK_APPROVED_SHA: 'b'.repeat(40) },
				{
					AWS_CDK_MODE: 'deploy',
					GITHUB_SHA: SHA,
					AWS_CDK_APPROVED_SHA: SHA,
					AWS_CDK_APPROVE_SECURITY_CHANGES: 'true',
				},
			]) {
				const code = await runFromEnvironment(
					{ config, targetName: 'production', mode: 'deploy', resultFile, outdir: path.join(dir, 'out'), appDirectory: dir },
					env,
				)
				expect(code).toBe(1)
				expect(fs.readFileSync(resultFile, 'utf8')).toBe('FAILURE unclassified\nRESULT failed\n')
			}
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

const appliedExecutionPolicy = () =>
	executionPolicyDocument(
		config,
		resolveExecutionTargets(config, sampleInventory(), 'hnb659fds'),
		productionRoles(prodTarget).sfnBoundary,
	)

const executionRoleResponse = (
	args: string[],
	applied: unknown = appliedExecutionPolicy(),
	attachedPolicies: unknown[] = [],
): string => {
	if (args[1] === 'list-stack-resources') {
		expect(args[args.indexOf('--stack-name') + 1]).toBe(config.stackName)
		return JSON.stringify({ StackResourceSummaries: sampleInventory() })
	}
	expect([args[0], ...args.slice(2, 4)]).toEqual(['iam', '--role-name', prodTarget.executionRoleName])
	switch (args[1]) {
		case 'get-role':
			return JSON.stringify({ Role: { RoleName: prodTarget.executionRoleName } })
		case 'list-role-policies':
			return JSON.stringify({ PolicyNames: ['UpdateLambdaAndBatchImagesOnly'] })
		case 'list-attached-role-policies':
			return JSON.stringify({ AttachedPolicies: attachedPolicies })
		default:
			expect([args[1], ...args.slice(4, 6)]).toEqual([
				'get-role-policy',
				'--policy-name',
				'UpdateLambdaAndBatchImagesOnly',
			])
			return JSON.stringify({ PolicyDocument: applied })
	}
}

describe('production execution role is verified before anything is executed', () => {
	const failing = () => {
		throw new ToolkitError('ExecutionRoleUnverified', SECRET)
	}
	const client = () => ({
		getDeployedTemplate: jest.fn(),
		getDeployedParameters: jest.fn(),
		getChangeSetTemplate: jest.fn(),
		describeChangeSet: jest.fn(),
		purgeExistingGhaChangeSets: jest.fn(),
		deleteChangeSet: jest.fn(),
	})

	test.each([
		['a failed check', failing],
		['a missing check', undefined],
	])('diff keeps its result but fails on %s', async (_label, verify) => {
		const diff = jest.fn(async () => ({}))
		const lines = await execute(
			{ diff, deploy: jest.fn() } as unknown as ToolkitLike,
			new SilentDecisionIoHost(false),
			{} as never,
			config,
			prodTarget,
			'diff',
			CHANGE_SET_NAME,
			changeSetDiffMethod(prodTarget),
			undefined,
			verify,
		)
		expect(diff).toHaveBeenCalledTimes(1)
		expect(lines).toEqual(['CHANGES UNKNOWN', 'FAILURE execution-role-unverified', 'RESULT failed'])
		expectPublishable(lines)
	})

	test.each([
		['a failed check', failing],
		['a missing check', undefined],
	])('deploy stops before touching any change set on %s', async (_label, verify) => {
		const deploy = jest.fn()
		const cfnClient = client()
		const empty = { Resources: {} }
		const lines = await execute(
			{ diff: jest.fn(), deploy } as unknown as ToolkitLike,
			new SilentDecisionIoHost(false, {
				stackName: config.stackName,
				target: prodTarget,
				templates: { deployed: empty, synthesized: empty, deployedParameters: {} },
			}),
			{} as never,
			config,
			prodTarget,
			'deploy',
			CHANGE_SET_NAME,
			changeSetDiffMethod(prodTarget),
			cfnClient,
			verify,
		)
		expect(deploy).not.toHaveBeenCalled()
		expect(cfnClient.purgeExistingGhaChangeSets).not.toHaveBeenCalled()
		expect(lines).toEqual(['FAILURE execution-role-unverified', 'RESULT failed'])
		expectPublishable(lines)
	})

	describe('reading the applied state with the AWS CLI', () => {
		const roleArn = productionRoles(prodTarget).diffStack
		const synthesized = () => Template.fromStack(new AwsCdkStack(new cdk.App(), config.stackName)).toJSON()
		const credentials = () =>
			JSON.stringify({ Credentials: { AccessKeyId: 'x', SecretAccessKey: 'x', SessionToken: 'x' } })
		const verify = (respond: (args: string[]) => string, assumeRole: () => string = credentials) => {
			// eslint-disable-next-line @typescript-eslint/no-require-imports
			const spy = jest.spyOn(require('node:child_process'), 'execFileSync').mockImplementation(((_file: string, args: string[]) =>
				args[1] === 'assume-role' ? assumeRole() : respond(args)) as never)
			try {
				verifyProductionExecutionRole(config, prodTarget, roleArn, '123', synthesized(), 'hnb659fds')
				return spy.mock.calls.map(([, args]) => args as string[])
			} finally {
				spy.mockRestore()
			}
		}

		test('only reads, with the given stack role', () => {
			const calls = verify((args) => executionRoleResponse(args))
			expect(calls.map((args) => args.slice(0, 2).join(' '))).toEqual([
				'sts assume-role',
				'cloudformation list-stack-resources',
				'iam get-role',
				'iam list-role-policies',
				'iam list-attached-role-policies',
				'iam get-role-policy',
			])
			expect(calls[0]).toContain(roleArn)
		})

		test.each([
			['an outdated policy', (args: string[]) => executionRoleResponse(args, { Version: '2012-10-17', Statement: [] })],
			['an attached managed policy', (args: string[]) => executionRoleResponse(args, undefined, [{ PolicyName: SECRET }])],
			['a truncated resource list', () => JSON.stringify({ StackResourceSummaries: sampleInventory(), NextToken: 'n' })],
			['an unreadable policy', (args: string[]) => {
				if (args[1] === 'get-role-policy') throw new Error(SECRET)
				return executionRoleResponse(args)
			}],
			['a refused stack role', (args: string[]) => executionRoleResponse(args), () => {
				throw new Error(`AccessDenied ${SECRET}`)
			}],
		] as [string, (args: string[]) => string, (() => string)?][])('reports %s with a fixed error and no details', (_label, respond, assumeRole) => {
			let error: unknown
			try {
				verify(respond, assumeRole)
			} catch (caught) {
				error = caught
			}
			expect(error).toMatchObject({ name: 'ExecutionRoleUnverified' })
			expect((error as { cause?: unknown }).cause).toBeUndefined()
			expect(String(error)).not.toContain(SECRET)
			expect(classifyFailure(error, new SilentDecisionIoHost(false))).toBe('execution-role-unverified')
		})
	})
})

// 実行者の AWS 設定から切り離した、runFromEnvironment の通しテスト用の一時ディレクトリ。
const useIsolatedRunnerDirectory = (): (() => string) => {
	const TEST_ENV = {
		AWS_CONFIG_FILE: os.devNull,
		AWS_SHARED_CREDENTIALS_FILE: os.devNull,
		AWS_EC2_METADATA_DISABLED: 'true',
		// 型は tsc と ts-jest で検査済みなので、合成の子プロセスでは省いて時間を短くする。
		TS_NODE_TRANSPILE_ONLY: 'true',
		TS_NODE_COMPILER_OPTIONS: '{"rootDir":"."}',
	}
	const savedEnv = { ...process.env }
	let dir: string

	beforeEach(() => {
		dir = fs.mkdtempSync(path.join(os.tmpdir(), 'github-deploy-e2e-'))
		// 実行者の AWS 設定や資格情報を読まない。
		for (const key of Object.keys(process.env)) {
			if (key.startsWith('AWS_')) delete process.env[key]
		}
		Object.assign(process.env, TEST_ENV)
	})
	afterEach(() => {
		jest.restoreAllMocks()
		for (const key of Object.keys(process.env)) {
			if (!(key in savedEnv)) delete process.env[key]
		}
		Object.assign(process.env, savedEnv)
		fs.rmSync(dir, { recursive: true, force: true })
	})
	return () => dir
}

describe('production two-phase deploy and change-set inspection gate', () => {
	const PROD_STACK_ARN = `arn:aws:cloudformation:${prodTarget.region}:${prodTarget.account}:stack/AwsCdkStack/11111111-2222-3333-4444-555555555555`
	const PROD_CHANGESET_ARN = `arn:aws:cloudformation:${prodTarget.region}:${prodTarget.account}:changeSet/${CHANGE_SET_NAME}/aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee`
	const OLD_TAG = '0'.repeat(64)
	const NEW_TAG = 'f'.repeat(64)
	const subImageUri = (tag: string) => ({
		'Fn::Sub': `\${AWS::AccountId}.dkr.ecr.\${AWS::Region}.\${AWS::URLSuffix}/cdk-hnb659fds-container-assets-\${AWS::AccountId}-\${AWS::Region}:${tag}`,
	})

	const makeLambdaDiff = (oldTag = OLD_TAG, newTag = NEW_TAG) => ({
		isDifferent: true,
		isAddition: false,
		isRemoval: false,
		otherChanges: {
			Metadata: {
				oldValue: { 'aws:cdk:path': 'AwsCdkStack/sns_notify_discord/Resource', 'aws:asset:path': `asset.${oldTag}` },
				newValue: { 'aws:cdk:path': 'AwsCdkStack/sns_notify_discord/Resource', 'aws:asset:path': `asset.${newTag}` },
			},
		},
		propertyUpdates: {
			Code: {
				oldValue: { ImageUri: subImageUri(oldTag) },
				newValue: { ImageUri: subImageUri(newTag) },
			},
		},
	})

	const makeBatchDiff = (oldTag = OLD_TAG, newTag = NEW_TAG) => ({
		isDifferent: true,
		isAddition: false,
		isRemoval: false,
		otherChanges: {},
		propertyUpdates: {
			ContainerDefinitions: {
				oldValue: [{ Name: 'daily-batch', Essential: true, Image: subImageUri(oldTag) }],
				newValue: [{ Name: 'daily-batch', Essential: true, Image: subImageUri(newTag) }],
			},
		},
	})

	const makeTemplateDiffs = (resourceDiffs: Record<string, unknown>) => ({
		AwsCdkStack: {
			transform: undefined,
			unknown: { isEmpty: true },
			conditions: { isEmpty: true },
			mappings: { isEmpty: true },
			parameters: { isEmpty: true },
			outputs: { isEmpty: true },
			iamChanges: { hasChanges: false },
			securityGroupChanges: { hasChanges: false },
			resources: { diffs: resourceDiffs },
		},
	})

	const makeChangeSet = (changes: unknown[], extra: Record<string, unknown> = {}) => ({
		ChangeSetId: PROD_CHANGESET_ARN,
		ChangeSetName: CHANGE_SET_NAME,
		StackId: PROD_STACK_ARN,
		StackName: 'AwsCdkStack',
		Status: 'CREATE_COMPLETE',
		ExecutionStatus: 'AVAILABLE',
		Changes: changes,
		...extra,
	})

	const lambdaChange = (logicalId: string = PRODUCTION_LAMBDA_TARGETS[0].logicalId) => ({
		Type: 'Resource',
		ResourceChange: {
			Action: 'Modify',
			LogicalResourceId: logicalId,
			ResourceType: 'AWS::Lambda::Function',
			Replacement: 'False',
			Scope: ['Properties', 'Metadata'],
			Details: [
				{ Target: { Attribute: 'Properties', Name: 'Code' }, ChangeSource: 'DirectModification' },
				{ Target: { Attribute: 'Metadata' }, ChangeSource: 'DirectModification' },
			],
		},
	})

	const batchChange = () => ({
		Type: 'Resource',
		ResourceChange: {
			Action: 'Modify',
			LogicalResourceId: PRODUCTION_BATCH_TASK_DEFINITION.logicalId,
			ResourceType: 'AWS::ECS::TaskDefinition',
			Replacement: 'True',
			Scope: ['Properties'],
			Details: [
				{ Target: { Attribute: 'Properties', Name: 'ContainerDefinitions' }, ChangeSource: 'DirectModification' },
			],
		},
	})

	const sfnPolicyDynamicChange = (
		policyLogicalId: string = PRODUCTION_SFN_POLICIES[0].policyLogicalId,
		evaluation: 'Dynamic' | 'Static' = 'Dynamic',
	) => ({
		Type: 'Resource',
		ResourceChange: {
			Action: 'Modify',
			LogicalResourceId: policyLogicalId,
			ResourceType: 'AWS::IAM::Policy',
			Replacement: 'False',
			Scope: ['Properties'],
			Details: [
				{
					Target: { Attribute: 'Properties', Name: 'PolicyDocument' },
					Evaluation: evaluation,
					ChangeSource: 'ResourceReference',
					CausingEntity: PRODUCTION_BATCH_TASK_DEFINITION.logicalId,
				},
			],
		},
	})

	const ARN_PROPAGATION_TARGET_NAMES: Record<string, string> = {
		'AWS::Lambda::Permission': 'FunctionName',
		'AWS::SNS::Subscription': 'Endpoint',
		'AWS::Logs::SubscriptionFilter': 'DestinationArn',
		'AWS::Scheduler::Schedule': 'Target',
		'AWS::IAM::Policy': 'PolicyDocument',
		'AWS::ApiGateway::Method': 'Integration',
		'AWS::Events::Rule': 'Targets',
	}

	const arnPropagationDetail = (
		causingEntity: string,
		targetName: string,
		requiresRecreation = 'Never',
		overrides: Record<string, unknown> = {},
	) => ({
		Target: { Attribute: 'Properties', Name: targetName, RequiresRecreation: requiresRecreation },
		Evaluation: 'Dynamic',
		ChangeSource: 'ResourceAttribute',
		CausingEntity: `${causingEntity}.Arn`,
		...overrides,
	})

	const arnPropagationChange = (
		logicalId: string,
		resourceType: string,
		causingEntity: string,
		details: Record<string, unknown>[] = [
			arnPropagationDetail(causingEntity, ARN_PROPAGATION_TARGET_NAMES[resourceType]),
		],
	) => ({
		Type: 'Resource',
		ResourceChange: {
			Action: 'Modify',
			LogicalResourceId: logicalId,
			ResourceType: resourceType,
			Replacement: 'False',
			Scope: ['Properties'],
			Details: details,
		},
	})

	const withPropagationReplacement = (change: any, replacement: 'False' | 'Conditional') => {
		change.ResourceChange.Replacement = replacement
		for (const detail of change.ResourceChange.Details) {
			detail.Target.RequiresRecreation = replacement === 'Conditional' ? 'Conditionally' : 'Never'
		}
		return change
	}

	const EXPECTED_LAMBDA_ARN_PROPAGATION = [
		['snsnotifydiscordAllowInvokeAwsCdkStackAlarmsTopicB2B9E3CEEF84A8BA', 'snsnotifydiscordF72A1D21'],
		['snsnotifydiscordAlarmsTopic4E887A91', 'snsnotifydiscordF72A1D21'],
		['snsnotifydiscordAllowInvokeAwsCdkStackBatchCompletionTopic6498E581BABC9560', 'snsnotifydiscordF72A1D21'],
		['snsnotifydiscordBatchCompletionTopic1B160C97', 'snsnotifydiscordF72A1D21'],
		['DailyBatchSchedulerRoleDefaultPolicy18A5579B', 'startdailybatchA334E498'],
		['DailyBatchScheduler', 'startdailybatchA334E498'],
		['StartDailyBatchErrorLogSubscriptionCanInvokeLambdaA9383B08', 'errorlognotifydiscordD302659E'],
		['StartDailyBatchErrorLogSubscription15F2CD16', 'errorlognotifydiscordD302659E'],
		['SetDesiredMaxSeatsErrorLogSubscriptionCanInvokeLambdaB06A4477', 'errorlognotifydiscordD302659E'],
		['SetDesiredMaxSeatsErrorLogSubscription05011480', 'errorlognotifydiscordD302659E'],
		['YoutubeOrganizeDatabaseErrorLogSubscriptionCanInvokeLambda2FC5BB88', 'errorlognotifydiscordD302659E'],
		['YoutubeOrganizeDatabaseErrorLogSubscription19E28B42', 'errorlognotifydiscordD302659E'],
		['CheckLiveStreamStatusErrorLogSubscriptionCanInvokeLambdaFD97E787', 'errorlognotifydiscordD302659E'],
		['CheckLiveStreamStatusErrorLogSubscription2F4EEC92', 'errorlognotifydiscordD302659E'],
		['UpdateWorkNameTrendErrorLogSubscriptionCanInvokeLambda11B41E70', 'errorlognotifydiscordD302659E'],
		['UpdateWorkNameTrendErrorLogSubscription6B0E81D4', 'errorlognotifydiscordD302659E'],
		['SnsNotifyDiscordErrorLogSubscriptionCanInvokeLambda515C87CF', 'errorlognotifydiscordD302659E'],
		['SnsNotifyDiscordErrorLogSubscriptionAA79DAD1', 'errorlognotifydiscordD302659E'],
		['youtubestudyspacerestapisetdesiredmaxseatsPOSTApiPermissionAwsCdkStackyoutubestudyspacerestapi613F31FEPOSTsetdesiredmaxseats93B6EE8E', 'setdesiredmaxseats77D5E3F2'],
		['youtubestudyspacerestapisetdesiredmaxseatsPOSTApiPermissionTestAwsCdkStackyoutubestudyspacerestapi613F31FEPOSTsetdesiredmaxseats88AB7566', 'setdesiredmaxseats77D5E3F2'],
		['youtubestudyspacerestapisetdesiredmaxseatsPOST989C367D', 'setdesiredmaxseats77D5E3F2'],
		['1minute85A956C2', 'youtubeorganizedatabase6FB356AB'],
		['1minuteAllowEventRuleAwsCdkStackyoutubeorganizedatabase400362B75884F282', '1minute85A956C2'],
		['1minuteAllowEventRuleAwsCdkStackchecklivestreamstatusC1FF66151E4C0CF2', '1minute85A956C2'],
		['15minutesA7F8B756', 'updateworknametrend3D36A6F7'],
		['15minutesAllowEventRuleAwsCdkStackupdateworknametrend6767A12275639045', '15minutesA7F8B756'],
	] as const

	// IncludePropertyValues 付きの応答に現れる、実行しても変わらないリソースの形。
	const phantomChange = (logicalId: string, resourceType: string) => ({
		Type: 'Resource',
		ResourceChange: {
			Action: 'Modify',
			LogicalResourceId: logicalId,
			ResourceType: resourceType,
			Replacement: 'True',
			Scope: ['Properties'],
			Details: [
				{
					Target: {
						Attribute: 'Properties',
						Name: 'Name',
						RequiresRecreation: 'Always',
						BeforeValue: 'before',
						AfterValue: '{{changeSet:KNOWN_AFTER_APPLY}}',
					},
					Evaluation: 'Static',
					ChangeSource: 'DirectModification',
				},
			],
		},
	})

	let realSynthesizedTemplate: Record<string, any> | undefined
	const makeRealImageTemplateSummary = () => {
		if (realSynthesizedTemplate === undefined) {
			const app = new cdk.App({
				context: {
					'aws:cdk:enable-path-metadata': true,
					'aws:cdk:enable-asset-metadata': true,
				},
			})
			new AwsCdkStack(app, 'AwsCdkStack')
			realSynthesizedTemplate = app.synth().getStackByName('AwsCdkStack').template as Record<string, any>
		}
		const synthesized = structuredClone(realSynthesizedTemplate)
		const deployed = structuredClone(synthesized)
		for (const { logicalId } of PRODUCTION_LAMBDA_TARGETS) {
			deployed.Resources[logicalId].Properties.Code.ImageUri = subImageUri(OLD_TAG)
			deployed.Resources[logicalId].Metadata['aws:asset:path'] = `asset.${OLD_TAG}`
		}
		deployed.Resources[PRODUCTION_BATCH_TASK_DEFINITION.logicalId].Properties.ContainerDefinitions[0].Image =
			subImageUri(OLD_TAG)
		return {
			deployed,
			synthesized,
			summary: compareProductionTemplates(deployed, synthesized, prodTarget),
		}
	}

	const EVENT_PERMISSION_LAMBDA_ROOTS: Record<string, string> = {
		'1minuteAllowEventRuleAwsCdkStackyoutubeorganizedatabase400362B75884F282': 'youtubeorganizedatabase6FB356AB',
		'1minuteAllowEventRuleAwsCdkStackchecklivestreamstatusC1FF66151E4C0CF2': 'checklivestreamstatusEAC797E5',
		'15minutesAllowEventRuleAwsCdkStackupdateworknametrend6767A12275639045': 'updateworknametrend3D36A6F7',
	}
	const makeObservedDownstreamChanges = (synthesized: Record<string, any>) =>
		EXPECTED_LAMBDA_ARN_PROPAGATION.map(([logicalId, causingEntity]) => {
			const resourceType = synthesized.Resources[logicalId].Type as string
			const isConditional = resourceType === 'AWS::Lambda::Permission' || resourceType === 'AWS::SNS::Subscription'
			const requiresRecreation = isConditional ? 'Conditionally' : 'Never'
			const eventLambdaRoot = EVENT_PERMISSION_LAMBDA_ROOTS[logicalId]
			const details = [
				arnPropagationDetail(
					causingEntity,
					eventLambdaRoot === undefined ? ARN_PROPAGATION_TARGET_NAMES[resourceType] : 'SourceArn',
					requiresRecreation,
				),
			]
			if (eventLambdaRoot !== undefined) {
				details.push(arnPropagationDetail(eventLambdaRoot, 'FunctionName', requiresRecreation))
			}
			if (logicalId === '1minute85A956C2') {
				details.push(arnPropagationDetail('checklivestreamstatusEAC797E5', 'Targets'))
			}
			return withPropagationReplacement(
				arnPropagationChange(logicalId, resourceType, causingEntity, details),
				isConditional ? 'Conditional' : 'False',
			)
		})
	const makeObservedProductionChanges = (synthesized: Record<string, any>) => [
		...PRODUCTION_LAMBDA_TARGETS.map(({ logicalId }) => lambdaChange(logicalId)),
		batchChange(),
		...PRODUCTION_SFN_POLICIES.map(({ policyLogicalId }) => sfnPolicyDynamicChange(policyLogicalId, 'Static')),
		...makeObservedDownstreamChanges(synthesized),
	]

	test('validates bootstrap ECR image URIs and rejects external images', () => {
		expect(isAllowedBootstrapImageUri(subImageUri(NEW_TAG), prodTarget)).toBe(true)
		expect(
			isAllowedBootstrapImageUri(
				`${prodTarget.account}.dkr.ecr.${prodTarget.region}.amazonaws.com/cdk-hnb659fds-container-assets-${prodTarget.account}-${prodTarget.region}:${NEW_TAG}`,
				prodTarget,
			),
		).toBe(true)
		expect(isAllowedBootstrapImageUri('public.ecr.aws/evil/img:latest', prodTarget)).toBe(false)
		expect(
			isAllowedBootstrapImageUri(
				`657533259235.dkr.ecr.ap-northeast-1.amazonaws.com/cdk-hnb659fds-container-assets-657533259235-ap-northeast-1:${NEW_TAG}`,
				prodTarget,
			),
		).toBe(false)
		expect(isAllowedBootstrapImageUri({ 'Fn::Sub': 'not-bootstrap:latest' }, prodTarget)).toBe(false)
	})

	test('allows the observed 38-resource production change set through Toolkit and executes the verified ChangeSet ARN', async () => {
		const { deployed, synthesized } = makeRealImageTemplateSummary()
		// 既知の日本語→?化をデプロイ済み・変更セット読み戻しの両方に再現。
		const mangleSfn = (tpl: Record<string, any>) => {
			tpl.Resources.dailybatchsfn40EFB89E.Properties.DefinitionString['Fn::Join'][1] =
				tpl.Resources.dailybatchsfn40EFB89E.Properties.DefinitionString['Fn::Join'][1].map((part: unknown) =>
					typeof part === 'string' ? part.replace(/[^\x00-\x7F]/g, '?') : part,
				)
		}
		mangleSfn(deployed)
		const readbackMangled = structuredClone(synthesized)
		mangleSfn(readbackMangled)

		const deployedParameters: Record<string, string> = {
			...prodTarget.parameters,
			AlarmEmail: '',
			BootstrapVersion: '/cdk-bootstrap/hnb659fds/version',
		}
		const changeSetParams = Object.entries(deployedParameters).map(([ParameterKey, ParameterValue]) => ({
			ParameterKey,
			ParameterValue,
		}))

		const host = new SilentDecisionIoHost(false, {
			stackName: 'AwsCdkStack',
			target: prodTarget,
			templates: { deployed, synthesized, deployedParameters },
		})
		const templateDiffs = makeTemplateDiffs({
			...Object.fromEntries(PRODUCTION_LAMBDA_TARGETS.map(({ logicalId }) => [logicalId, makeLambdaDiff()])),
			[PRODUCTION_BATCH_TASK_DEFINITION.logicalId]: makeBatchDiff(),
			dailybatchsfn40EFB89E: { isDifferent: true, propertyUpdates: { DefinitionString: {} } },
		})
		const changeSet = makeChangeSet(makeObservedProductionChanges(synthesized), { Parameters: changeSetParams })
		const cfnClient: ProductionCfnClient = {
			getDeployedTemplate: jest.fn(async () => deployed),
			getDeployedParameters: jest.fn(async () => deployedParameters),
			getChangeSetTemplate: jest.fn(async () => readbackMangled),
			describeChangeSet: jest.fn(async () => changeSet as any),
			purgeExistingGhaChangeSets: jest.fn(async () => {}),
			deleteChangeSet: jest.fn(async () => {}),
		}

		const deploy = jest.fn(async (_cx: unknown, options: any) => {
			if (options.deploymentMethod.method === 'change-set') {
				expect(options.deploymentMethod).toEqual({
					method: 'change-set',
					changeSetName: CHANGE_SET_NAME,
					execute: false,
				})
				const confirmed = await host.requestResponse(
					request('CDK_TOOLKIT_I5060', { permissionChangeType: PermissionChangeType.NONE, templateDiffs }, true),
				)
				expect(confirmed).toBe(true)
				await host.notify({
					time: new Date(),
					level: 'info',
					action: 'deploy',
					code: 'CDK_TOOLKIT_I5900',
					message: 'prepared',
					data: { type: 'did-deploy-stack', noOp: false, outputs: {}, stackArn: PROD_STACK_ARN, changeSet },
				})
				return { stacks: [] }
			}
			expect(options.deploymentMethod).toEqual({
				method: 'execute-change-set',
				changeSetName: PROD_CHANGESET_ARN,
			})
			return { stacks: [] }
		})

		const lines = await execute(
			{ diff: jest.fn(), deploy } as unknown as ToolkitLike,
			host,
			{} as never,
			config,
			prodTarget,
			'deploy',
			CHANGE_SET_NAME,
			changeSetDiffMethod(prodTarget),
			cfnClient,
			executionRoleReady,
		)
		expect(lines).toEqual(['CHANGES_PRESENT', 'RESULT ok'])
		expect(cfnClient.getChangeSetTemplate).toHaveBeenCalledWith(PROD_CHANGESET_ARN)
		expect(deploy).toHaveBeenCalledTimes(2)
		expectPublishable(lines)
	})

	// 合成（cdk.json の app）・比較・確認・実行までを本物の Toolkit で通す。AWS CLI と Deployments だけを偽物にする。
	// - executed: 変更セットを実行する
	// - declined: Toolkit の確認で拒否し、Toolkit が変更セットを削除する
	// - deleted: 作成後の検査で拒否し、ランナーが変更セットを削除する
	type RunCase = {
		name: string
		outcome: 'executed' | 'declined' | 'deleted'
		alterDeployed?: (deployed: Record<string, any>) => void
		alterListed?: (listed: Record<string, any>) => void
	}
	describe.each<RunCase>([
		{ name: 'the deployed Rules and the plain change list match', outcome: 'executed' },
		{
			name: 'the deployed template lacks CheckBootstrapVersion',
			outcome: 'declined',
			alterDeployed: (deployed) => {
				delete deployed.Rules.CheckBootstrapVersion
			},
		},
		{
			name: 'the deployed CheckBootstrapVersion is altered',
			outcome: 'declined',
			alterDeployed: (deployed) => {
				deployed.Rules.CheckBootstrapVersion.Assertions[0].AssertDescription = 'altered'
			},
		},
		{
			name: 'the plain change list has one resource outside the allowlist',
			outcome: 'deleted',
			alterListed: (listed) => {
				listed.Changes.push(phantomChange('BatchSecurityGroup77EC865F', 'AWS::EC2::SecurityGroup'))
			},
		},
		{
			name: 'the described change set is a different one',
			outcome: 'deleted',
			alterListed: (listed) => {
				listed.ChangeSetId = PROD_CHANGESET_ARN.replace('aaaaaaaa', 'bbbbbbbb')
			},
		},
	])('runFromEnvironment when $name', ({ outcome, alterDeployed, alterListed }) => {
		const executes = outcome === 'executed'
		const directory = useIsolatedRunnerDirectory()

		test(executes ? 'executes the verified change set' : 'rejects before executing', async () => {
			const outdir = path.join(directory(), 'cdk.out')
			const resultFile = path.join(directory(), 'result')
			const readLocks = () => fs.readdirSync(outdir).filter((name) => name.endsWith('.lock'))
			// CloudFormation へ送られるのは cdk.out のファイルなので、期待値も Toolkit のオブジェクトではなくファイルから作る。
			const templateOnDisk = (): Record<string, any> =>
				JSON.parse(fs.readFileSync(path.join(outdir, 'AwsCdkStack.template.json'), 'utf8'))
			const mangled = (template: Record<string, any>): Record<string, any> =>
				JSON.parse(JSON.stringify(template).replace(/[^\x00-\x7F]/g, '?'))
			const deployedTemplate = () => {
				const deployed = mangled(templateOnDisk())
				for (const { logicalId } of PRODUCTION_LAMBDA_TARGETS) {
					deployed.Resources[logicalId].Properties.Code.ImageUri = subImageUri(OLD_TAG)
					deployed.Resources[logicalId].Metadata['aws:asset:path'] = `asset.${OLD_TAG}`
				}
				deployed.Resources[PRODUCTION_BATCH_TASK_DEFINITION.logicalId].Properties.ContainerDefinitions[0].Image =
					subImageUri(OLD_TAG)
				alterDeployed?.(deployed)
				return deployed
			}
			const parameters = Object.entries({
				...prodTarget.parameters,
				AlarmEmail: '',
				BootstrapVersion: '/cdk-bootstrap/hnb659fds/version',
			}).map(([ParameterKey, ParameterValue]) => ({ ParameterKey, ParameterValue }))

			// AWS CLI の応答（プロパティ値なし）。値のない項目は null になる。
			const listedChangeSet = () => {
				const listed = {
					...makeChangeSet(makeObservedProductionChanges(templateOnDisk()), { Parameters: parameters }),
					StatusReason: null,
					ParentChangeSetId: null,
					RootChangeSetId: null,
				}
				alterListed?.(listed)
				return listed
			}
			// Toolkit が合成する応答（IncludePropertyValues 付き）。実際には変わらないリソースも含む。
			const toolkitChangeSet = () => {
				const template = templateOnDisk()
				const changes = makeObservedProductionChanges(template)
				const listedIds = new Set<string>(changes.map((change) => change.ResourceChange.LogicalResourceId))
				const phantoms = Object.entries(template.Resources)
					.filter(([logicalId]) => !listedIds.has(logicalId))
					.slice(0, 20)
					.map(([logicalId, resource]) => phantomChange(logicalId, (resource as { Type: string }).Type))
				expect(phantoms).toHaveLength(20)
				return makeChangeSet([...changes, ...phantoms], { Parameters: parameters })
			}
			const deletedByRunner: string[] = []

			// eslint-disable-next-line @typescript-eslint/no-require-imports
			jest.spyOn(require('node:child_process'), 'execFileSync').mockImplementation(((file: string, args: string[]) => {
				expect(file).toBe('aws')
				switch (args[1]) {
					case 'assume-role':
						return JSON.stringify({ Credentials: { AccessKeyId: 'x', SecretAccessKey: 'x', SessionToken: 'x' } })
					case 'describe-stacks':
						return JSON.stringify({ Stacks: [{ StackId: PROD_STACK_ARN, Parameters: parameters }] })
					case 'list-stack-resources':
					case 'get-role':
					case 'list-role-policies':
					case 'list-attached-role-policies':
					case 'get-role-policy':
						return executionRoleResponse(args)
					case 'list-change-sets':
						return JSON.stringify({ Summaries: [] })
					case 'get-template':
						return JSON.stringify({
							TemplateBody: args.includes('--change-set-name') ? mangled(templateOnDisk()) : deployedTemplate(),
						})
					case 'describe-change-set':
						expect(args[args.indexOf('--change-set-name') + 1]).toBe(PROD_CHANGESET_ARN)
						expect(args).not.toContain('--include-property-values')
						return JSON.stringify(listedChangeSet())
					case 'delete-change-set':
						deletedByRunner.push(args[args.indexOf('--change-set-name') + 1])
						return ''
					default:
						throw new Error(`unexpected aws call: ${args[1]}`)
				}
			}) as never)

			const toolkitDir = path.dirname(require.resolve('@aws-cdk/toolkit-lib/package.json'))
			// toolkit-lib の内部パスを参照しているため、@aws-cdk/toolkit-lib の更新時に追随が必要。
			// eslint-disable-next-line @typescript-eslint/no-require-imports
			const { Deployments } = require(path.join(toolkitDir, 'lib/api/deployments/index.js'))
			const stub = (method: string, implementation: (...args: any[]) => unknown) =>
				jest.spyOn(Deployments.prototype, method).mockImplementation(implementation as never)
			stub('resolveEnvironment', async () => ({ account: prodTarget.account, region: prodTarget.region, name: 'prod' }))
			stub('isSingleAssetPublished', async () => true)
			stub('readCurrentTemplateWithNestedStacks', async () => ({
				deployedRootTemplate: deployedTemplate(),
				nestedStacks: {},
			}))
			stub('describeChangeSet', async () => ({ changeSet: toolkitChangeSet() }))
			const cleanupChangeSet = stub('cleanupChangeSet', async () => {})
			const methods: unknown[] = []
			const templates: unknown[] = []
			const locksInUse: number[] = []
			stub('deployStack', async ({ stack, deploymentMethod }) => {
				methods.push(deploymentMethod)
				templates.push(structuredClone(stack.template))
				locksInUse.push(readLocks().length)
				return {
					type: 'did-deploy-stack',
					noOp: false,
					outputs: {},
					stackArn: PROD_STACK_ARN,
					deleteFailures: [],
					stabilizingResources: [],
					...(deploymentMethod.method === 'change-set' && { changeSet: toolkitChangeSet() }),
				}
			})

			const code = await runFromEnvironment(
				{
					config,
					targetName: 'production',
					mode: 'deploy',
					resultFile,
					outdir,
					appDirectory: path.resolve(__dirname, '..'),
				},
				{
					AWS_CDK_MODE: 'deploy',
					AWS_CDK_APPROVED_SHA: SHA,
					GITHUB_SHA: SHA,
					GITHUB_RUN_ID: '123',
					GITHUB_RUN_ATTEMPT: '1',
				},
			)

			const prepare = { method: 'change-set', changeSetName: CHANGE_SET_NAME, execute: false }
			const result = fs.readFileSync(resultFile, 'utf8')
			if (executes) {
				expect(result).toBe('CHANGES_PRESENT\nRESULT ok\n')
				expect(code).toBe(0)
				expect(methods).toEqual([prepare, { method: 'execute-change-set', changeSetName: PROD_CHANGESET_ARN }])
				expect(cleanupChangeSet).not.toHaveBeenCalled()
			} else {
				expect(result).toBe('CHANGES_PRESENT\nFAILURE disallowed-production-change\nRESULT failed\n')
				expect(code).toBe(1)
				expect(methods).toEqual([prepare])
				expect(cleanupChangeSet).toHaveBeenCalledTimes(outcome === 'declined' ? 1 : 0)
			}
			expect(deletedByRunner).toEqual(outcome === 'deleted' ? [PROD_CHANGESET_ARN] : [])
			expect(templates).toEqual(methods.map(() => templateOnDisk()))
			// 使い終わるまで cdk.out のロックを保ち、終了後は残さない（cdk.out 自体は呼び出し側が消す）。
			expect(locksInUse.every((count) => count > 0)).toBe(true)
			expect(readLocks()).toEqual([])
		}, 120_000)
	})

	describe('runFromEnvironment in diff mode', () => {
		const directory = useIsolatedRunnerDirectory()

		test.each([
			['passes when the applied execution policy matches', undefined, ['CHANGES UNKNOWN', 'RESULT ok']],
			[
				'fails when the applied execution policy is outdated',
				{ Version: '2012-10-17', Statement: [] },
				['CHANGES UNKNOWN', 'FAILURE execution-role-unverified', 'RESULT failed'],
			],
		])('%s', async (_label, applied, expected) => {
			const resultFile = path.join(directory(), 'result')
			const assumed: string[] = []
			// eslint-disable-next-line @typescript-eslint/no-require-imports
			jest.spyOn(require('node:child_process'), 'execFileSync').mockImplementation(((_file: string, args: string[]) => {
				switch (args[1]) {
					case 'assume-role':
						assumed.push(args[args.indexOf('--role-arn') + 1])
						return JSON.stringify({ Credentials: { AccessKeyId: 'x', SecretAccessKey: 'x', SessionToken: 'x' } })
					case 'describe-stacks':
						return JSON.stringify({ Stacks: [{ StackId: PROD_STACK_ARN, Parameters: [] }] })
					case 'list-stack-resources':
					case 'get-role':
					case 'list-role-policies':
					case 'list-attached-role-policies':
					case 'get-role-policy':
						return executionRoleResponse(args, applied)
					default:
						throw new Error(`unexpected aws call: ${args[1]}`)
				}
			}) as never)
			const diff = jest.spyOn(Toolkit.prototype, 'diff').mockResolvedValue({})

			const code = await runFromEnvironment(
				{
					config,
					targetName: 'production',
					mode: 'diff',
					resultFile,
					outdir: path.join(directory(), 'cdk.out'),
					appDirectory: path.resolve(__dirname, '..'),
				},
				{ AWS_CDK_MODE: 'diff', GITHUB_SHA: SHA, GITHUB_RUN_ID: '123', GITHUB_RUN_ATTEMPT: '1' },
			)

			expect(fs.readFileSync(resultFile, 'utf8').trimEnd().split('\n')).toEqual(expected)
			expect(code).toBe(expected.length === 2 ? 0 : 1)
			expect(diff).toHaveBeenCalledTimes(1)
			// diff は、変更セットを実行できない diff 専用のロールだけを使う。
			expect(new Set(assumed)).toEqual(new Set([productionRoles(prodTarget).diffStack]))
		}, 120_000)
	})

	describe('the plain change set description read by the guard', () => {
		const page = (changes: unknown, extra: Record<string, unknown> = {}) =>
			({ ...makeChangeSet([]), Changes: changes, ...extra })
		const prepared = { id: PROD_CHANGESET_ARN, changeSet: makeChangeSet([]) } as any

		test('reads every page of the given ARN without property values', async () => {
			const calls: string[][] = []
			// eslint-disable-next-line @typescript-eslint/no-require-imports
			const spy = jest.spyOn(require('node:child_process'), 'execFileSync').mockImplementation(((_file: string, args: string[]) => {
				if (args[1] === 'assume-role') {
					return JSON.stringify({ Credentials: { AccessKeyId: 'x', SecretAccessKey: 'x', SessionToken: 'x' } })
				}
				calls.push(args)
				return JSON.stringify(
					args.includes('--next-token') ? page([batchChange()]) : page([lambdaChange()], { NextToken: 'page-2' }),
				)
			}) as never)
			try {
				const described = await createAwsCliProductionCfnClient(config, prodTarget, '123').describeChangeSet(PROD_CHANGESET_ARN)
				expect(described.Changes).toEqual([lambdaChange(), batchChange()])
				expect(described.NextToken).toBeUndefined()
				expect(calls).toHaveLength(2)
				for (const args of calls) {
					expect(args[1]).toBe('describe-change-set')
					expect(args[args.indexOf('--change-set-name') + 1]).toBe(PROD_CHANGESET_ARN)
					expect(args).toContain('--no-paginate')
					expect(args).not.toContain('--include-property-values')
				}
				expect(calls[1][calls[1].indexOf('--next-token') + 1]).toBe('page-2')
			} finally {
				spy.mockRestore()
			}
		})

		test.each([
			['no page', []],
			['a truncated last page', [page([lambdaChange()], { NextToken: 'more' })]],
			['pages of different change sets', [page([lambdaChange()], { NextToken: 'more' }), page([], { ChangeSetId: 'other' })]],
			['null Changes', [page(null)]],
			['a null change', [page([lambdaChange(), null])]],
			['a null page', [null]],
		])('rejects %s', (_label, pages) => {
			expect(() => mergeChangeSetPages(pages)).toThrow(
				expect.objectContaining({ name: 'DisallowedProductionChange' }),
			)
		})

		test('treats null fields as absent but never as approval', () => {
			const { summary } = makeRealImageTemplateSummary()
			const validate = (change: any, extra: Record<string, unknown> = {}) => () =>
				validateProductionChangeSet(mergeChangeSetPages([page([change], extra)]), summary)
			const withNull = (change: any, key: string) => ({
				...change,
				ResourceChange: { ...change.ResourceChange, [key]: null },
			})
			const nulls = { NextToken: null, ParentChangeSetId: null, RootChangeSetId: null }
			expect(validate(withNull(lambdaChange(), 'ChangeSetId'), nulls)).not.toThrow()
			for (const key of ['Action', 'LogicalResourceId', 'ResourceType', 'Replacement', 'Scope', 'Details']) {
				expect(validate(withNull(lambdaChange(), key), nulls)).toThrow(ToolkitError)
			}
			expect(validate({ Type: 'Resource', ResourceChange: null })).toThrow(ToolkitError)
			expect(() =>
				validateProductionChangeSetParameters(
					mergeChangeSetPages([page([lambdaChange()], { Parameters: null })]),
					prodTarget,
					{},
					{ Parameters: { AlarmEmail: {} } },
				),
			).toThrow(ToolkitError)
		})

		test.each([
			['ChangeSetId', 'other'],
			['ChangeSetName', 'gha-999-1'],
			['StackId', 'other'],
			['StackName', 'OtherStack'],
			['Status', 'CREATE_IN_PROGRESS'],
			['ExecutionStatus', 'UNAVAILABLE'],
		])('rejects a description whose %s differs', (key, value) => {
			expect(() => assertDescribesPreparedChangeSet(page([]) as any, prepared)).not.toThrow()
			for (const bad of [value, undefined]) {
				expect(() => assertDescribesPreparedChangeSet(page([], { [key]: bad }) as any, prepared)).toThrow(ToolkitError)
			}
		})
	})

	test('accepts the real 38-resource change set including Static SFN references and 26 Lambda Arn downstream changes', () => {
		const { synthesized, summary } = makeRealImageTemplateSummary()
		expect(summary.valid).toBe(true)
		expect(summary.validLambdaImageIds.size).toBe(PRODUCTION_LAMBDA_TARGETS.length)
		expect(summary.validBatchImageChange).toBe(true)

		const downstream = makeObservedDownstreamChanges(synthesized)
		expect(downstream).toHaveLength(26)
		const typeCounts = downstream.reduce<Record<string, number>>((counts, change) => {
			const type = change.ResourceChange.ResourceType
			counts[type] = (counts[type] ?? 0) + 1
			return counts
		}, {})
		expect(typeCounts).toEqual({
			'AWS::Events::Rule': 2,
			'AWS::Lambda::Permission': 13,
			'AWS::Logs::SubscriptionFilter': 6,
			'AWS::Scheduler::Schedule': 1,
			'AWS::IAM::Policy': 1,
			'AWS::SNS::Subscription': 2,
			'AWS::ApiGateway::Method': 1,
		})
		expect(
			downstream.filter((change) =>
				['1minuteAllowEventRuleAwsCdkStackyoutubeorganizedatabase400362B75884F282', '1minuteAllowEventRuleAwsCdkStackchecklivestreamstatusC1FF66151E4C0CF2', '15minutesAllowEventRuleAwsCdkStackupdateworknametrend6767A12275639045'].includes(
					change.ResourceChange.LogicalResourceId,
				),
			),
		).toHaveLength(3)

		const conditional = downstream.filter((change) => change.ResourceChange.Replacement === 'Conditional')
		expect(conditional).toHaveLength(15)
		expect(conditional.every((change) => ['AWS::Lambda::Permission', 'AWS::SNS::Subscription'].includes(change.ResourceChange.ResourceType))).toBe(true)
		expect(downstream.filter((change) => change.ResourceChange.Details.length > 1)).toHaveLength(4)
		const changes = makeObservedProductionChanges(synthesized)
		expect(changes).toHaveLength(38)
		expect(() => validateProductionChangeSet(makeChangeSet(changes) as any, summary)).not.toThrow()
	})

	// Node.js の版を上げると、CDK が付ける CDKMetadata の Analytics だけが変わる。
	// 型が両側とも AWS::CDK::Metadata で Analytics の値だけが違うときに限り許し、それ以外はこれまでどおり拒否する。
	describe('CDKMetadata Analytics drift from a Node.js upgrade', () => {
		const CDK_METADATA_ID = 'CDKMetadata'
		const OLD_ANALYTICS = 'v2:deflate64:built-with-older-node'
		const NEW_ANALYTICS = 'v2:deflate64:built-with-newer-node'
		const cdkMetadataResource = (analytics: string) => ({
			Type: 'AWS::CDK::Metadata',
			Properties: { Analytics: analytics },
			Metadata: { 'aws:cdk:path': 'AwsCdkStack/CDKMetadata/Default' },
			Condition: 'CDKMetadataAvailable',
		})
		const withCdkMetadata = (template: Record<string, any>, analytics: string) => {
			const copy = structuredClone(template)
			copy.Resources[CDK_METADATA_ID] = cdkMetadataResource(analytics)
			return copy
		}
		const makeTemplatesWithAnalyticsDrift = (imageUpdates = true) => {
			const real = makeRealImageTemplateSummary()
			const deployedBase = imageUpdates ? real.deployed : real.synthesized
			return {
				deployed: withCdkMetadata(deployedBase, OLD_ANALYTICS),
				synthesized: withCdkMetadata(real.synthesized, NEW_ANALYTICS),
			}
		}
		// DEV の AwsCdkStack に、Node.js の版だけを変えて合成したテンプレートで変更セットを作り（実行せずに削除）、
		// プロパティ値なしの DescribeChangeSet で観測した形。変更は CDKMetadata の 1 件だけだった。
		const cdkMetadataChange = (
			overrides: Record<string, unknown> = {},
			detailOverrides: Record<string, unknown> = {},
			targetOverrides: Record<string, unknown> = {},
		) => ({
			Type: 'Resource',
			ResourceChange: {
				Action: 'Modify',
				LogicalResourceId: CDK_METADATA_ID,
				ResourceType: 'AWS::CDK::Metadata',
				Replacement: 'Conditional',
				Scope: ['Properties'],
				Details: [
					{
						Target: { Attribute: 'Properties', Name: 'Analytics', RequiresRecreation: 'Conditionally', ...targetOverrides },
						Evaluation: 'Static',
						ChangeSource: 'DirectModification',
						...detailOverrides,
					},
				],
				...overrides,
			},
		})

		test('accepts the observed image change set plus the CDKMetadata Analytics update', () => {
			const { deployed, synthesized } = makeTemplatesWithAnalyticsDrift()
			const summary = compareProductionTemplates(deployed, synthesized, prodTarget)
			expect(summary.valid).toBe(true)
			expect([...summary.changedCdkMetadataIds]).toEqual([CDK_METADATA_ID])
			expect(summary.unchangedResourceIds.has(CDK_METADATA_ID)).toBe(false)
			expect(summary.validLambdaImageIds.size).toBe(PRODUCTION_LAMBDA_TARGETS.length)
			expect(summary.validBatchImageChange).toBe(true)
			const changes = [...makeObservedProductionChanges(synthesized), cdkMetadataChange()]
			expect(() => validateProductionChangeSet(makeChangeSet(changes) as any, summary)).not.toThrow()
		})

		test.each<[string, Record<string, unknown>, Record<string, unknown>]>([
			['Replacement=False and RequiresRecreation=Never', { Replacement: 'False' }, { RequiresRecreation: 'Never' }],
			['an omitted Replacement', { Replacement: undefined }, {}],
		])('also accepts the CDKMetadata Analytics update with %s', (_label, overrides, targetOverrides) => {
			const { deployed, synthesized } = makeTemplatesWithAnalyticsDrift()
			const summary = compareProductionTemplates(deployed, synthesized, prodTarget)
			const changes = [...makeObservedProductionChanges(synthesized), cdkMetadataChange(overrides, {}, targetOverrides)]
			expect(() => validateProductionChangeSet(makeChangeSet(changes) as any, summary)).not.toThrow()
		})

		test('accepts a change set that only updates CDKMetadata Analytics', () => {
			const { deployed, synthesized } = makeTemplatesWithAnalyticsDrift(false)
			const summary = compareProductionTemplates(deployed, synthesized, prodTarget)
			expect(summary.valid).toBe(true)
			expect(summary.validLambdaImageIds.size).toBe(0)
			expect(() => validateProductionChangeSet(makeChangeSet([cdkMetadataChange()]) as any, summary)).not.toThrow()
		})

		test('keeps an identical CDKMetadata out of the changed set', () => {
			const real = makeRealImageTemplateSummary()
			const summary = compareProductionTemplates(
				withCdkMetadata(real.deployed, OLD_ANALYTICS),
				withCdkMetadata(real.synthesized, OLD_ANALYTICS),
				prodTarget,
			)
			expect(summary.valid).toBe(true)
			expect(summary.changedCdkMetadataIds.size).toBe(0)
			// テンプレートで変わっていない CDKMetadata の変更は、変更セットに出ても許さない。
			expect(() =>
				validateProductionChangeSet(
					makeChangeSet([...makeObservedProductionChanges(real.synthesized), cdkMetadataChange()]) as any,
					summary,
				),
			).toThrow(ToolkitError)
		})

		test.each<[string, (deployed: Record<string, any>, synthesized: Record<string, any>) => void]>([
			['another property is added to CDKMetadata', (_d, s) => {
				s.Resources[CDK_METADATA_ID].Properties.Extra = 'x'
			}],
			['Analytics is not a string', (_d, s) => {
				s.Resources[CDK_METADATA_ID].Properties.Analytics = { 'Fn::Sub': 'x' }
			}],
			['the Condition attribute changes', (_d, s) => {
				s.Resources[CDK_METADATA_ID].Condition = 'Other'
			}],
			['the Metadata attribute changes', (_d, s) => {
				s.Resources[CDK_METADATA_ID].Metadata = { 'aws:cdk:path': 'AwsCdkStack/Other' }
			}],
			['a DependsOn attribute is added', (_d, s) => {
				s.Resources[CDK_METADATA_ID].DependsOn = [PRODUCTION_LAMBDA_TARGETS[0].logicalId]
			}],
			['the synthesized resource is no longer AWS::CDK::Metadata', (_d, s) => {
				s.Resources[CDK_METADATA_ID].Type = 'AWS::SNS::Topic'
			}],
			['the deployed resource was not AWS::CDK::Metadata', (d) => {
				d.Resources[CDK_METADATA_ID].Type = 'AWS::SNS::Topic'
			}],
			['a resource named CDKMetadata is not AWS::CDK::Metadata on either side', (d, s) => {
				d.Resources[CDK_METADATA_ID].Type = 'AWS::SNS::Topic'
				s.Resources[CDK_METADATA_ID].Type = 'AWS::SNS::Topic'
			}],
			['an existing SNS topic is turned into AWS::CDK::Metadata', (d, s) => {
				const logicalId = Object.keys(d.Resources).find((id) => d.Resources[id].Type === 'AWS::SNS::Topic')
				expect(logicalId).toBeDefined()
				s.Resources[logicalId!] = cdkMetadataResource(NEW_ANALYTICS)
			}],
		])('rejects the template comparison when %s', (_label, mutate) => {
			const { deployed, synthesized } = makeTemplatesWithAnalyticsDrift()
			mutate(deployed, synthesized)
			expect(compareProductionTemplates(deployed, synthesized, prodTarget).valid).toBe(false)
		})

		test.each<[string, unknown[]]>([
			['a non-allowlisted resource change is mixed in', [
				cdkMetadataChange(),
				{ Type: 'Resource', ResourceChange: { Action: 'Modify', LogicalResourceId: 'AlarmsTopic', ResourceType: 'AWS::SNS::Topic', Replacement: 'False', Scope: ['Properties'], Details: [{ Target: { Attribute: 'Properties', Name: 'DisplayName' }, ChangeSource: 'DirectModification' }] } },
			]],
			['a non-resource change is mixed in', [cdkMetadataChange(), { Type: 'Transform' }]],
			['CDKMetadata is reported as another resource type', [cdkMetadataChange({ ResourceType: 'AWS::Lambda::Function' })]],
			['CDKMetadata would be replaced', [cdkMetadataChange({ Replacement: 'True' })]],
			['CDKMetadata reports an unknown Replacement', [cdkMetadataChange({ Replacement: 'Maybe' })]],
			['Analytics always requires recreation', [cdkMetadataChange({}, {}, { RequiresRecreation: 'Always' })]],
			['RequiresRecreation is missing', [cdkMetadataChange({}, {}, { RequiresRecreation: undefined })]],
			['the change is evaluated dynamically', [cdkMetadataChange({}, { Evaluation: 'Dynamic' })]],
			['the Evaluation is missing', [cdkMetadataChange({}, { Evaluation: undefined })]],
			['a CausingEntity is reported', [cdkMetadataChange({}, { CausingEntity: PRODUCTION_LAMBDA_TARGETS[0].logicalId })]],
			['the change source is automatic', [cdkMetadataChange({}, { ChangeSource: 'Automatic' })]],
			['CDKMetadata is added', [cdkMetadataChange({ Action: 'Add' })]],
			['CDKMetadata is removed', [cdkMetadataChange({ Action: 'Remove' })]],
			['the change scope includes Metadata', [cdkMetadataChange({ Scope: ['Properties', 'Metadata'] })]],
			['a property other than Analytics changes', [cdkMetadataChange({}, {}, { Name: 'Extra' })]],
			['the Metadata attribute changes', [cdkMetadataChange({}, {}, { Attribute: 'Metadata', Name: undefined })]],
			['a second detail changes another property', [
				cdkMetadataChange({
					Details: [
						{ Target: { Attribute: 'Properties', Name: 'Analytics', RequiresRecreation: 'Conditionally' }, Evaluation: 'Static', ChangeSource: 'DirectModification' },
						{ Target: { Attribute: 'Properties', Name: 'Extra', RequiresRecreation: 'Conditionally' }, Evaluation: 'Static', ChangeSource: 'DirectModification' },
					],
				}),
			]],
			['the change is caused by a reference', [cdkMetadataChange({}, { ChangeSource: 'ResourceReference', CausingEntity: PRODUCTION_LAMBDA_TARGETS[0].logicalId })]],
			['the change has no details', [cdkMetadataChange({ Details: [] })]],
		])('rejects the change set when %s', (_label, extraChanges) => {
			const { deployed, synthesized } = makeTemplatesWithAnalyticsDrift()
			const summary = compareProductionTemplates(deployed, synthesized, prodTarget)
			expect(summary.valid).toBe(true)
			const changes = [...makeObservedProductionChanges(synthesized), ...extraChanges]
			expect(() => validateProductionChangeSet(makeChangeSet(changes) as any, summary)).toThrow(ToolkitError)
		})
	})

	test('allows an omitted Replacement only for a template-identical direct Lambda Arn dependent', () => {
		const { synthesized, summary } = makeRealImageTemplateSummary()
		const logicalId = 'snsnotifydiscordAllowInvokeAwsCdkStackAlarmsTopicB2B9E3CEEF84A8BA'
		const downstream: any = arnPropagationChange(
			logicalId,
			synthesized.Resources[logicalId].Type,
			'snsnotifydiscordF72A1D21',
		)
		delete downstream.ResourceChange.Replacement
		expect(() =>
			validateProductionChangeSet(
				makeChangeSet([lambdaChange('snsnotifydiscordF72A1D21'), downstream]) as any,
				summary,
			),
		).not.toThrow()
	})

	test('rejects downstream Arn propagation unless every detail and Replacement stays fail-closed', () => {
		const { synthesized, summary } = makeRealImageTemplateSummary()
		const logicalId = 'snsnotifydiscordAllowInvokeAwsCdkStackAlarmsTopicB2B9E3CEEF84A8BA'
		const root = 'snsnotifydiscordF72A1D21'
		const detail = (overrides: Record<string, unknown> = {}) => ({
			Target: { Attribute: 'Properties', Name: 'FunctionName', RequiresRecreation: 'Never' },
			Evaluation: 'Dynamic',
			ChangeSource: 'ResourceAttribute',
			CausingEntity: `${root}.Arn`,
			...overrides,
		})
		const cases: Array<[string, unknown[]]> = [
			['no Lambda update', [arnPropagationChange(logicalId, synthesized.Resources[logicalId].Type, root)]],
			...['True', 'Never'].map((replacement): [string, unknown[]] => {
				const change: any = arnPropagationChange(logicalId, synthesized.Resources[logicalId].Type, root)
				change.ResourceChange.Replacement = replacement
				return [`Replacement ${replacement}`, [lambdaChange(root), change]]
			}),
			['empty Details', [lambdaChange(root), arnPropagationChange(logicalId, synthesized.Resources[logicalId].Type, root, [])]],
			...[
				{ Evaluation: 'Static' },
				{ ChangeSource: 'DirectModification' },
				{ ChangeSource: 'ResourceReference' },
				{ ChangeSource: 'ParameterReference' },
				{ CausingEntity: root },
				{ CausingEntity: 'UnrelatedResource.Arn' },
			].map((overrides): [string, unknown[]] => [
				`invalid detail ${JSON.stringify(overrides)}`,
				[
					lambdaChange(root),
					arnPropagationChange(logicalId, synthesized.Resources[logicalId].Type, root, [detail(overrides)]),
				],
			]),
			[
				'one Static detail mixed into valid details',
				[
					lambdaChange(root),
					arnPropagationChange(logicalId, synthesized.Resources[logicalId].Type, root, [detail(), detail({ Evaluation: 'Static' })]),
				],
			],
		]
		for (const [_label, changes] of cases) {
			expect(() => validateProductionChangeSet(makeChangeSet(changes) as any, summary)).toThrow(ToolkitError)
		}
	})

	test('rejects Conditional outside exact observed types/properties and whenever an Arn source can be replaced', () => {
		const { summary } = makeRealImageTemplateSummary()
		const conditionalPermission = withPropagationReplacement(
			arnPropagationChange(
				'snsnotifydiscordAllowInvokeAwsCdkStackAlarmsTopicB2B9E3CEEF84A8BA',
				'AWS::Lambda::Permission',
				'snsnotifydiscordF72A1D21',
				[arnPropagationDetail('snsnotifydiscordF72A1D21', 'Principal', 'Conditionally')],
			),
			'Conditional',
		)
		const conditionalScheduler = withPropagationReplacement(
			arnPropagationChange('DailyBatchScheduler', 'AWS::Scheduler::Schedule', 'startdailybatchA334E498'),
			'Conditional',
		)
		const conditionalPolicy = withPropagationReplacement(
			arnPropagationChange(
				'DailyBatchSchedulerRoleDefaultPolicy18A5579B',
				'AWS::IAM::Policy',
				'startdailybatchA334E498',
			),
			'Conditional',
		)
		const conditionalRule = withPropagationReplacement(
			arnPropagationChange('1minute85A956C2', 'AWS::Events::Rule', 'youtubeorganizedatabase6FB356AB'),
			'Conditional',
		)
		const conditionalEventPermission = withPropagationReplacement(
			arnPropagationChange(
				'1minuteAllowEventRuleAwsCdkStackyoutubeorganizedatabase400362B75884F282',
				'AWS::Lambda::Permission',
				'1minute85A956C2',
				[
					arnPropagationDetail('1minute85A956C2', 'SourceArn', 'Conditionally'),
					arnPropagationDetail('youtubeorganizedatabase6FB356AB', 'FunctionName', 'Conditionally'),
				],
			),
			'Conditional',
		)
		const cases = [
			[lambdaChange('snsnotifydiscordF72A1D21'), conditionalPermission],
			[lambdaChange('startdailybatchA334E498'), conditionalScheduler],
			[lambdaChange('startdailybatchA334E498'), conditionalPolicy],
			[lambdaChange('youtubeorganizedatabase6FB356AB'), conditionalRule],
			[lambdaChange('youtubeorganizedatabase6FB356AB'), conditionalRule, conditionalEventPermission],
		]
		for (const changes of cases) {
			expect(() => validateProductionChangeSet(makeChangeSet(changes) as any, summary)).toThrow(ToolkitError)
		}
	})

	test('rejects unrelated resources, non-direct graph edges, and downstream roots without an actual Lambda update', () => {
		const { synthesized, summary } = makeRealImageTemplateSummary()
		const cases = [
			[
				lambdaChange('snsnotifydiscordF72A1D21'),
				arnPropagationChange('AlarmsTopicEmailSubscription', 'AWS::SNS::Subscription', 'snsnotifydiscordF72A1D21'),
			],
			[
				lambdaChange('youtubeorganizedatabase6FB356AB'),
				arnPropagationChange('StartDailyBatchErrorLogSubscription15F2CD16', 'AWS::Logs::SubscriptionFilter', '1minute85A956C2'),
			],
			[
				lambdaChange('snsnotifydiscordF72A1D21'),
				arnPropagationChange('StartDailyBatchErrorLogSubscription15F2CD16', 'AWS::Logs::SubscriptionFilter', 'errorlognotifydiscordD302659E'),
			],
		]
		for (const changes of cases) {
			expect(() => validateProductionChangeSet(makeChangeSet(changes) as any, summary)).toThrow(ToolkitError)
		}
	})

	test('rejects a statically tampered downstream IAM policy even with an otherwise valid Arn change entry', () => {
		const { deployed, synthesized } = makeRealImageTemplateSummary()
		synthesized.Resources.DailyBatchSchedulerRoleDefaultPolicy18A5579B.Properties.PolicyDocument.Statement[0].Action =
			'lambda:InvokeFunction*'
		const summary = compareProductionTemplates(deployed, synthesized, prodTarget)
		expect(summary.valid).toBe(false)
		const changes = [
			lambdaChange('startdailybatchA334E498'),
			arnPropagationChange(
				'DailyBatchSchedulerRoleDefaultPolicy18A5579B',
				'AWS::IAM::Policy',
				'startdailybatchA334E498',
			),
		]
		expect(() => validateProductionChangeSet(makeChangeSet(changes) as any, summary)).toThrow(ToolkitError)
	})

	test('skips execute-change-set when production prepared change set is a noOp', async () => {
		const deployedParameters: Record<string, string> = {
			...prodTarget.parameters,
			AlarmEmail: '',
			BootstrapVersion: '/cdk-bootstrap/hnb659fds/version',
		}
		const minimalTemplate = { Resources: {} }
		const host = new SilentDecisionIoHost(false, {
			stackName: 'AwsCdkStack',
			target: prodTarget,
			templates: { deployed: minimalTemplate, synthesized: minimalTemplate, deployedParameters },
		})
		const cfnClient: ProductionCfnClient = {
			getDeployedTemplate: jest.fn(async () => minimalTemplate),
			getDeployedParameters: jest.fn(async () => deployedParameters),
			getChangeSetTemplate: jest.fn(async () => minimalTemplate),
			describeChangeSet: jest.fn(),
			purgeExistingGhaChangeSets: jest.fn(async () => {}),
			deleteChangeSet: jest.fn(async () => {}),
		}
		const deploy = jest.fn(async () => {
			await host.notify({
				time: new Date(),
				level: 'info',
				action: 'deploy',
				code: 'CDK_TOOLKIT_I5900',
				message: 'noOp',
				data: { type: 'did-deploy-stack', noOp: true, outputs: {}, stackArn: PROD_STACK_ARN },
			})
			return { stacks: [] }
		})
		const lines = await execute(
			{ diff: jest.fn(), deploy } as unknown as ToolkitLike,
			host,
			{} as never,
			config,
			prodTarget,
			'deploy',
			CHANGE_SET_NAME,
			changeSetDiffMethod(prodTarget),
			cfnClient,
			executionRoleReady,
		)
		expect(lines).toEqual(['CHANGES UNKNOWN', 'RESULT ok'])
		expect(deploy).toHaveBeenCalledTimes(1)
		expectPublishable(lines)
	})

	test('execute() fails closed when production deploy is missing cfnClient, templates, or deployedParameters', async () => {
		const minimalTemplate = { Resources: {} }
		const deployedParameters = { ...prodTarget.parameters }
		const cfnClient: ProductionCfnClient = {
			getDeployedTemplate: jest.fn(),
			getDeployedParameters: jest.fn(),
			getChangeSetTemplate: jest.fn(),
			describeChangeSet: jest.fn(),
			purgeExistingGhaChangeSets: jest.fn(),
			deleteChangeSet: jest.fn(),
		}
		const cases: Array<{ label: string; host: SilentDecisionIoHost; client?: ProductionCfnClient }> = [
			{
				label: 'missing productionCfnClient',
				host: new SilentDecisionIoHost(false, {
					stackName: 'AwsCdkStack',
					target: prodTarget,
					templates: { deployed: minimalTemplate, synthesized: minimalTemplate, deployedParameters },
				}),
				client: undefined,
			},
			{
				label: 'missing templates',
				host: new SilentDecisionIoHost(false, { stackName: 'AwsCdkStack', target: prodTarget }),
				client: cfnClient,
			},
			{
				label: 'missing deployedParameters',
				host: new SilentDecisionIoHost(false, {
					stackName: 'AwsCdkStack',
					target: prodTarget,
					templates: { deployed: minimalTemplate, synthesized: minimalTemplate },
				}),
				client: cfnClient,
			},
		]
		for (const { host, client } of cases) {
			const deploy = jest.fn()
			const lines = await execute(
				{ diff: jest.fn(), deploy } as unknown as ToolkitLike,
				host,
				{} as never,
				config,
				prodTarget,
				'deploy',
				CHANGE_SET_NAME,
				changeSetDiffMethod(prodTarget),
				client,
				executionRoleReady,
			)
			expect(deploy).not.toHaveBeenCalled()
			expect(lines).toEqual(['FAILURE disallowed-production-change', 'RESULT failed'])
			expectPublishable(lines)
		}
	})

	test.each([
		['new resource Add', [lambdaChange(), { Type: 'Resource', ResourceChange: { Action: 'Add', LogicalResourceId: 'NewBucket', ResourceType: 'AWS::S3::Bucket', Replacement: 'False', Scope: ['Properties'], Details: [{ Target: { Attribute: 'Properties', Name: 'BucketName' } }] } }]],
		['resource Remove', [{ Type: 'Resource', ResourceChange: { Action: 'Remove', LogicalResourceId: PRODUCTION_LAMBDA_TARGETS[0].logicalId, ResourceType: 'AWS::Lambda::Function', Replacement: 'False', Scope: ['Properties'], Details: [{ Target: { Attribute: 'Properties', Name: 'Code' } }] } }]],
		['VPC / SecurityGroup change', [{ Type: 'Resource', ResourceChange: { Action: 'Modify', LogicalResourceId: 'BatchSecurityGroup77EC865F', ResourceType: 'AWS::EC2::SecurityGroup', Replacement: 'False', Scope: ['Properties'], Details: [{ Target: { Attribute: 'Properties', Name: 'SecurityGroupEgress' } }] } }]],
		['other IAM Role change', [{ Type: 'Resource', ResourceChange: { Action: 'Modify', LogicalResourceId: 'dailybatchsfnRoleAA7A1262', ResourceType: 'AWS::IAM::Role', Replacement: 'False', Scope: ['Properties'], Details: [{ Target: { Attribute: 'Properties', Name: 'AssumeRolePolicyDocument' } }] } }]],
		['Lambda Permission change', [{ Type: 'Resource', ResourceChange: { Action: 'Modify', LogicalResourceId: 'snsnotifydiscordAllowInvokeAwsCdkStackAlarmsTopicB2B9E3CEEF84A8BA', ResourceType: 'AWS::Lambda::Permission', Replacement: 'False', Scope: ['Properties'], Details: [{ Target: { Attribute: 'Properties', Name: 'Principal' } }] } }]],
		['API Gateway / Secrets / Scheduler change', [{ Type: 'Resource', ResourceChange: { Action: 'Modify', LogicalResourceId: 'YoutubeStudySpaceSecret0B4DBBEF', ResourceType: 'AWS::SecretsManager::Secret', Replacement: 'False', Scope: ['Properties'], Details: [{ Target: { Attribute: 'Properties', Name: 'Description' } }] } }]],
		['SFN IAM::Policy without DailyBatchTaskDefinition change', [sfnPolicyDynamicChange()]],
		['SFN IAM::Policy with Static/DirectModification change', [batchChange(), { Type: 'Resource', ResourceChange: { Action: 'Modify', LogicalResourceId: PRODUCTION_SFN_POLICIES[0].policyLogicalId, ResourceType: 'AWS::IAM::Policy', Replacement: 'False', Scope: ['Properties'], Details: [{ Target: { Attribute: 'Properties', Name: 'PolicyDocument' }, Evaluation: 'Static', ChangeSource: 'DirectModification' }] } }]],
		['Lambda property other than Code (Environment)', [{ Type: 'Resource', ResourceChange: { Action: 'Modify', LogicalResourceId: PRODUCTION_LAMBDA_TARGETS[0].logicalId, ResourceType: 'AWS::Lambda::Function', Replacement: 'False', Scope: ['Properties'], Details: [{ Target: { Attribute: 'Properties', Name: 'Environment' }, ChangeSource: 'DirectModification' }] } }]],
		['Lambda Code without DirectModification ChangeSource', [{ Type: 'Resource', ResourceChange: { Action: 'Modify', LogicalResourceId: PRODUCTION_LAMBDA_TARGETS[0].logicalId, ResourceType: 'AWS::Lambda::Function', Replacement: 'False', Scope: ['Properties'], Details: [{ Target: { Attribute: 'Properties', Name: 'Code' }, ChangeSource: 'ParameterReference' }] } }]],
		['Lambda Replacement: True', [{ Type: 'Resource', ResourceChange: { Action: 'Modify', LogicalResourceId: PRODUCTION_LAMBDA_TARGETS[0].logicalId, ResourceType: 'AWS::Lambda::Function', Replacement: 'True', Scope: ['Properties'], Details: [{ Target: { Attribute: 'Properties', Name: 'Code' }, ChangeSource: 'DirectModification' }] } }]],
		['TaskDefinition property other than ContainerDefinitions (ExecutionRoleArn)', [{ Type: 'Resource', ResourceChange: { Action: 'Modify', LogicalResourceId: PRODUCTION_BATCH_TASK_DEFINITION.logicalId, ResourceType: 'AWS::ECS::TaskDefinition', Replacement: 'True', Scope: ['Properties'], Details: [{ Target: { Attribute: 'Properties', Name: 'ExecutionRoleArn' }, ChangeSource: 'DirectModification' }] } }]],
		['TaskDefinition ContainerDefinitions without DirectModification ChangeSource', [{ Type: 'Resource', ResourceChange: { Action: 'Modify', LogicalResourceId: PRODUCTION_BATCH_TASK_DEFINITION.logicalId, ResourceType: 'AWS::ECS::TaskDefinition', Replacement: 'True', Scope: ['Properties'], Details: [{ Target: { Attribute: 'Properties', Name: 'ContainerDefinitions' }, ChangeSource: 'Automatic' }] } }]],
		['Nested stack ChangeSetId on resource', [{ Type: 'Resource', ResourceChange: { Action: 'Modify', LogicalResourceId: PRODUCTION_LAMBDA_TARGETS[0].logicalId, ResourceType: 'AWS::Lambda::Function', Replacement: 'False', Scope: ['Properties'], ChangeSetId: 'arn:nested', Details: [{ Target: { Attribute: 'Properties', Name: 'Code' }, ChangeSource: 'DirectModification' }] } }]],
		['Non-Resource change type (macro/transform)', [{ Type: 'Transform' }]],
	])('rejects disallowed change set before execution: %s', (_label, changes) => {
		const summary = inspectProductionTemplateDiff(
			makeTemplateDiffs({
				[PRODUCTION_LAMBDA_TARGETS[0].logicalId]: makeLambdaDiff(),
				[PRODUCTION_BATCH_TASK_DEFINITION.logicalId]: makeBatchDiff(),
			}),
			'AwsCdkStack',
			prodTarget,
		)
		expect(() => validateProductionChangeSet(makeChangeSet(changes) as any, summary)).toThrow(ToolkitError)
	})

	test('rejects tampered SFN IAM::Policy template content even if ChangeSet reports Dynamic ref', () => {
		const summary = inspectProductionTemplateDiff(
			makeTemplateDiffs({
				[PRODUCTION_BATCH_TASK_DEFINITION.logicalId]: makeBatchDiff(),
				[PRODUCTION_SFN_POLICIES[0].policyLogicalId]: {
					isDifferent: true,
					isAddition: false,
					isRemoval: false,
					propertyUpdates: { PolicyDocument: { oldValue: {}, newValue: { Statement: [] } } },
					otherChanges: {},
				},
			}),
			'AwsCdkStack',
			prodTarget,
		)
		expect(summary.unchangedSfnPolicyIds.has(PRODUCTION_SFN_POLICIES[0].policyLogicalId)).toBe(false)
		expect(() =>
			validateProductionChangeSet(makeChangeSet([batchChange(), sfnPolicyDynamicChange()]) as any, summary),
		).toThrow(ToolkitError)
	})

	test('rejects paginated or nested ChangeSet metadata and synthesized Transform / NestedStack', () => {
		const summary = inspectProductionTemplateDiff(
			makeTemplateDiffs({ [PRODUCTION_LAMBDA_TARGETS[0].logicalId]: makeLambdaDiff() }),
			'AwsCdkStack',
			prodTarget,
		)
		expect(() =>
			validateProductionChangeSet(makeChangeSet([lambdaChange()], { NextToken: 'page2' }) as any, summary),
		).toThrow(ToolkitError)
		expect(() =>
			validateProductionChangeSet(makeChangeSet([lambdaChange()], { ParentChangeSetId: 'arn:parent' }) as any, summary),
		).toThrow(ToolkitError)
		expect(() => assertProductionTemplateStructure({ Transform: 'AWS::Serverless-2016-10-31', Resources: {} })).toThrow(ToolkitError)
		expect(() =>
			assertProductionTemplateStructure({ Resources: { Nested: { Type: 'AWS::CloudFormation::Stack' } } }),
		).toThrow(ToolkitError)
		expect(() =>
			assertProductionTemplateStructure({ Resources: { Fn: { Type: 'AWS::Lambda::Function' } } }),
		).not.toThrow()
	})

	test('disallowed production change deletes the prepared ChangeSet and never calls execute-change-set', async () => {
		const app = new cdk.App()
		new AwsCdkStack(app, 'AwsCdkStack')
		const synthesized = structuredClone(app.synth().getStackByName('AwsCdkStack').template) as Record<string, any>
		const deployed = structuredClone(synthesized)
		deployed.Resources[PRODUCTION_BATCH_TASK_DEFINITION.logicalId].Properties.ContainerDefinitions[0].Image =
			subImageUri(OLD_TAG)
		const deployedParameters: Record<string, string> = {
			...prodTarget.parameters,
			AlarmEmail: '',
			BootstrapVersion: '/cdk-bootstrap/hnb659fds/version',
		}
		const goodParams = Object.entries(deployedParameters).map(([ParameterKey, ParameterValue]) => ({
			ParameterKey,
			ParameterValue,
		}))

		for (const deleteThrows of [false, true]) {
			const host = new SilentDecisionIoHost(false, {
				stackName: 'AwsCdkStack',
				target: prodTarget,
				templates: { deployed, synthesized, deployedParameters },
			})
			const templateDiffs = makeTemplateDiffs({
				[PRODUCTION_BATCH_TASK_DEFINITION.logicalId]: makeBatchDiff(),
			})
			const badChangeSet = makeChangeSet(
				[
					batchChange(),
					{
						Type: 'Resource',
						ResourceChange: {
							Action: 'Add',
							LogicalResourceId: 'RogueRole',
							ResourceType: 'AWS::IAM::Role',
							Replacement: 'False',
							Scope: ['Properties'],
							Details: [{ Target: { Attribute: 'Properties', Name: 'AssumeRolePolicyDocument' }, ChangeSource: 'DirectModification' }],
						},
					},
				],
				{ Parameters: goodParams },
			)
			const deleteChangeSet = jest.fn(async () => {
				if (deleteThrows) throw new Error('delete-failed')
			})
			const purgeExistingGhaChangeSets = jest.fn(async () => {})
			const cfnClient: ProductionCfnClient = {
				getDeployedTemplate: jest.fn(async () => deployed),
				getDeployedParameters: jest.fn(async () => deployedParameters),
				getChangeSetTemplate: jest.fn(async () => structuredClone(synthesized)),
				describeChangeSet: jest.fn(async () => badChangeSet as any),
				purgeExistingGhaChangeSets,
				deleteChangeSet,
			}
			const deploy = jest.fn(async () => {
				await host.requestResponse(
					request('CDK_TOOLKIT_I5060', { permissionChangeType: PermissionChangeType.NONE, templateDiffs }, true),
				)
				await host.notify({
					time: new Date(),
					level: 'info',
					action: 'deploy',
					code: 'CDK_TOOLKIT_I5900',
					message: 'prepared',
					data: { type: 'did-deploy-stack', noOp: false, outputs: {}, stackArn: PROD_STACK_ARN, changeSet: badChangeSet },
				})
				return { stacks: [] }
			})
			// cloned production target (value equality, not reference identity)
			const lines = await execute(
				{ diff: jest.fn(), deploy } as unknown as ToolkitLike,
				host,
				{} as never,
				config,
				{ ...prodTarget },
				'deploy',
				CHANGE_SET_NAME,
				changeSetDiffMethod(prodTarget),
				cfnClient,
				executionRoleReady,
			)
			expect(purgeExistingGhaChangeSets).toHaveBeenCalledTimes(1)
			expect(deploy).toHaveBeenCalledTimes(1)
			expect(deleteChangeSet).toHaveBeenCalledWith(PROD_CHANGESET_ARN)
			expect(lines).toEqual(['CHANGES_PRESENT', 'FAILURE disallowed-production-change', 'RESULT failed'])
			expectPublishable(lines)
		}
	})

	test('verifies the ChangeSet own Original template and rejects S3 template mismatch or parameter-value-only change', async () => {
		const app = new cdk.App()
		new AwsCdkStack(app, 'AwsCdkStack')
		const synthesized = structuredClone(app.synth().getStackByName('AwsCdkStack').template) as Record<string, any>
		const deployed = structuredClone(synthesized)
		deployed.Resources[PRODUCTION_BATCH_TASK_DEFINITION.logicalId].Properties.ContainerDefinitions[0].Image =
			subImageUri(OLD_TAG)

		const deployedParameters: Record<string, string> = {
			...prodTarget.parameters,
			AlarmEmail: '',
			BootstrapVersion: '/cdk-bootstrap/hnb659fds/version',
		}
		const goodParams = Object.entries(deployedParameters).map(([ParameterKey, ParameterValue]) => ({
			ParameterKey,
			ParameterValue,
		}))

		// 1) ChangeSet 自身のテンプレートが合成結果と食い違う（S3 差し替え等）場合は拒否して削除する。
		const tamperedS3Template = structuredClone(synthesized)
		tamperedS3Template.Resources[PRODUCTION_LAMBDA_TARGETS[0].logicalId].Properties.Timeout = 900
		const deleteOnTamper = jest.fn(async () => {})
		const cfnClientTampered: ProductionCfnClient = {
			getDeployedTemplate: jest.fn(async () => deployed),
			getDeployedParameters: jest.fn(async () => deployedParameters),
			getChangeSetTemplate: jest.fn(async () => tamperedS3Template),
			describeChangeSet: jest.fn(),
			purgeExistingGhaChangeSets: jest.fn(async () => {}),
			deleteChangeSet: deleteOnTamper,
		}
		const hostTampered = new SilentDecisionIoHost(false, {
			stackName: 'AwsCdkStack',
			target: prodTarget,
			templates: { deployed, synthesized, deployedParameters },
		})
		const deployTampered = jest.fn(async () => {
			await hostTampered.requestResponse(
				request('CDK_TOOLKIT_I5060', { permissionChangeType: PermissionChangeType.NONE, templateDiffs: makeTemplateDiffs({}) }, true),
			)
			await hostTampered.notify({
				time: new Date(),
				level: 'info',
				action: 'deploy',
				code: 'CDK_TOOLKIT_I5900',
				message: 'prepared',
				data: {
					type: 'did-deploy-stack',
					noOp: false,
					outputs: {},
					stackArn: PROD_STACK_ARN,
					changeSet: makeChangeSet([batchChange()], { Parameters: goodParams }),
				},
			})
			return { stacks: [] }
		})
		const tamperLines = await execute(
			{ diff: jest.fn(), deploy: deployTampered } as unknown as ToolkitLike,
			hostTampered,
			{} as never,
			config,
			prodTarget,
			'deploy',
			CHANGE_SET_NAME,
			changeSetDiffMethod(prodTarget),
			cfnClientTampered,
			executionRoleReady,
		)
		expect(deployTampered).toHaveBeenCalledTimes(1)
		expect(deleteOnTamper).toHaveBeenCalledWith(PROD_CHANGESET_ARN)
		expect(tamperLines).toEqual(['CHANGES_PRESENT', 'FAILURE disallowed-production-change', 'RESULT failed'])

		// 2) パラメータの値だけの変更（AlarmEmail や WIF パラメータの書き換え）は確実に拒否する。
		for (const mutatedParams of [
			goodParams.map((p) => (p.ParameterKey === 'AlarmEmail' ? { ...p, ParameterValue: 'attacker@example.com' } : p)),
			goodParams.map((p) => (p.ParameterKey === 'GoogleCloudProject' ? { ...p, ParameterValue: 'other-gcp-project' } : p)),
			[...goodParams, { ParameterKey: 'ExtraParam', ParameterValue: 'x' }],
		]) {
			expect(() =>
				validateProductionChangeSetParameters(
					makeChangeSet([batchChange()], { Parameters: mutatedParams }) as any,
					prodTarget,
					deployedParameters,
					synthesized,
				),
			).toThrow(ToolkitError)
		}
		expect(() =>
			validateProductionChangeSetParameters(
				makeChangeSet([batchChange()], { Parameters: goodParams }) as any,
				prodTarget,
				deployedParameters,
				synthesized,
			),
		).not.toThrow()
	})

	test('rejects top-level Metadata edits, disallowed resource Metadata edits, and Fn::Transform macros anywhere in a template', () => {
		const app = new cdk.App({
			context: {
				'aws:cdk:enable-path-metadata': true,
				'aws:cdk:enable-asset-metadata': true,
			},
		})
		new AwsCdkStack(app, 'AwsCdkStack')
		const synthesized = structuredClone(app.synth().getStackByName('AwsCdkStack').template) as Record<string, any>
		const lambdaId = PRODUCTION_LAMBDA_TARGETS[0].logicalId
		const batchId = PRODUCTION_BATCH_TASK_DEFINITION.logicalId
		// cdk synth 相当の Metadata が生成されていることを確認した上で検証する。
		expect(synthesized.Resources[lambdaId].Metadata?.['aws:asset:path']).toMatch(/^asset\.[0-9a-f]{64}$/)
		expect(synthesized.Resources[batchId].Metadata?.['aws:cdk:path']).toBeDefined()
		const deployed = structuredClone(synthesized)
		deployed.Resources[lambdaId].Properties.Code.ImageUri = subImageUri(OLD_TAG)
		deployed.Resources[lambdaId].Metadata['aws:asset:path'] = `asset.${OLD_TAG}`

		// Baseline (Lambda Code.ImageUri + matching aws:asset:path only) is valid.
		const baseline = compareProductionTemplates(deployed, synthesized, prodTarget)
		expect(baseline.valid).toBe(true)
		expect(baseline.validLambdaImageIds.has(PRODUCTION_LAMBDA_TARGETS[0].logicalId)).toBe(true)

		// 1) 最上位の Metadata の変更は拒否する。
		const withTopMetadata = structuredClone(synthesized)
		withTopMetadata.Metadata = { CustomTopKey: 'injected' }
		expect(compareProductionTemplates(deployed, withTopMetadata, prodTarget).valid).toBe(false)
		expect(
			inspectProductionTemplateDiff(
				{
					AwsCdkStack: {
						...makeTemplateDiffs({}).AwsCdkStack,
						metadata: { isEmpty: false },
					},
				},
				'AwsCdkStack',
				prodTarget,
			).valid,
		).toBe(false)

		// 2) リソース内の Metadata（aws:asset:path 以外のキー変更、または TaskDefinition/SFN ポリシーの Metadata 変更）は拒否する。
		const withLambdaExtraMeta = structuredClone(synthesized)
		withLambdaExtraMeta.Resources[PRODUCTION_LAMBDA_TARGETS[0].logicalId].Metadata['AWS::CloudFormation::Init'] = {}
		expect(
			compareProductionTemplates(deployed, withLambdaExtraMeta, prodTarget).validLambdaImageIds.has(
				PRODUCTION_LAMBDA_TARGETS[0].logicalId,
			),
		).toBe(false)

		const withBatchMeta = structuredClone(synthesized)
		deployed.Resources[PRODUCTION_BATCH_TASK_DEFINITION.logicalId].Properties.ContainerDefinitions[0].Image =
			subImageUri(OLD_TAG)
		withBatchMeta.Resources[PRODUCTION_BATCH_TASK_DEFINITION.logicalId].Metadata['extra'] = 'nope'
		expect(compareProductionTemplates(deployed, withBatchMeta, prodTarget).validBatchImageChange).toBe(false)

		// 3) リソースの中のマクロ（Fn::Transform）はどこにあっても拒否する。
		const withResourceMacro = structuredClone(synthesized)
		withResourceMacro.Resources[PRODUCTION_LAMBDA_TARGETS[0].logicalId].Properties.Environment = {
			Variables: {
				'Fn::Transform': { Name: 'AWS::Include', Parameters: { Location: 's3://bucket/injected.json' } },
			},
		}
		expect(containsFnTransform(withResourceMacro)).toBe(true)
		expect(() => assertProductionTemplateStructure(withResourceMacro)).toThrow(ToolkitError)
		expect(compareProductionTemplates(deployed, withResourceMacro, prodTarget).valid).toBe(false)
	})

	test('rejects any out-of-allowlist template changes (DeletionPolicy, UpdateReplacePolicy, DependsOn, Rules, Description, resource keys)', () => {
		const app = new cdk.App()
		new AwsCdkStack(app, 'AwsCdkStack')
		const synthesized = structuredClone(app.synth().getStackByName('AwsCdkStack').template) as Record<string, any>
		const deployed = structuredClone(synthesized)
		deployed.Resources[PRODUCTION_BATCH_TASK_DEFINITION.logicalId].Properties.ContainerDefinitions[0].Image =
			subImageUri(OLD_TAG)
		// 既知の SFN 完了メッセージ日本語→? 化は許容される。
		deployed.Resources.dailybatchsfn40EFB89E.Properties.DefinitionString['Fn::Join'][1] =
			deployed.Resources.dailybatchsfn40EFB89E.Properties.DefinitionString['Fn::Join'][1].map((part: unknown) =>
				typeof part === 'string' ? part.replace(/[^\x00-\x7F]/g, '?') : part,
			)
		expect(compareProductionTemplates(deployed, synthesized, prodTarget).valid).toBe(true)

		// 許可リスト外リソース（AlarmsTopic）の DeletionPolicy / UpdateReplacePolicy / DependsOn 変更を拒否する。
		const otherLogicalId = Object.keys(synthesized.Resources).find((id) => id.startsWith('AlarmsTopic'))!
		expect(otherLogicalId).toBeDefined()

		const withDeletionPolicy = structuredClone(synthesized)
		withDeletionPolicy.Resources[otherLogicalId].DeletionPolicy = 'Delete'
		expect(compareProductionTemplates(deployed, withDeletionPolicy, prodTarget).valid).toBe(false)

		const withUpdateReplacePolicy = structuredClone(synthesized)
		withUpdateReplacePolicy.Resources[otherLogicalId].UpdateReplacePolicy = 'Snapshot'
		expect(compareProductionTemplates(deployed, withUpdateReplacePolicy, prodTarget).valid).toBe(false)

		const withDependsOn = structuredClone(synthesized)
		withDependsOn.Resources[otherLogicalId].DependsOn = [PRODUCTION_BATCH_TASK_DEFINITION.logicalId]
		expect(compareProductionTemplates(deployed, withDependsOn, prodTarget).valid).toBe(false)

		// 最上位 Rules / Description の変更・追加を拒否する。
		const withRulesChange = structuredClone(synthesized)
		withRulesChange.Rules = { ...(withRulesChange.Rules ?? {}), ExtraRule: { Assertions: [] } }
		expect(compareProductionTemplates(deployed, withRulesChange, prodTarget).valid).toBe(false)

		const withDescription = structuredClone(synthesized)
		withDescription.Description = 'modified description'
		expect(compareProductionTemplates(deployed, withDescription, prodTarget).valid).toBe(false)

		// Resources のキー集合不一致（追加・削除）を拒否する。
		const withExtraResource = structuredClone(synthesized)
		withExtraResource.Resources.ExtraHiddenResource = { Type: 'AWS::SNS::Topic', Properties: {} }
		expect(compareProductionTemplates(deployed, withExtraResource, prodTarget).valid).toBe(false)

		// dailybatchsfn40EFB89E でも DeletionPolicy や ASCII 文字列の変更は拒否する。
		const withSfnDeletionPolicy = structuredClone(synthesized)
		withSfnDeletionPolicy.Resources.dailybatchsfn40EFB89E.DeletionPolicy = 'Retain'
		expect(compareProductionTemplates(deployed, withSfnDeletionPolicy, prodTarget).valid).toBe(false)

		const withSfnAsciiEdit = structuredClone(synthesized)
		withSfnAsciiEdit.Resources.dailybatchsfn40EFB89E.Properties.DefinitionString['Fn::Join'][1] =
			withSfnAsciiEdit.Resources.dailybatchsfn40EFB89E.Properties.DefinitionString['Fn::Join'][1].map(
				(part: unknown) => (typeof part === 'string' ? part.replace('notify-on-failure-sns', 'tampered-state') : part),
			)
		expect(compareProductionTemplates(deployed, withSfnAsciiEdit, prodTarget).valid).toBe(false)

		// dailybatchsfn40EFB89E でも既知の Message / Subject 以外の非 ASCII→? 化は拒否する。
		const synWithExtraNonAscii = structuredClone(synthesized)
		synWithExtraNonAscii.Resources.dailybatchsfn40EFB89E.Properties.DefinitionString['Fn::Join'][1][0] =
			synWithExtraNonAscii.Resources.dailybatchsfn40EFB89E.Properties.DefinitionString['Fn::Join'][1][0] + 'テスト'
		const depWithExtraMangled = structuredClone(synWithExtraNonAscii)
		depWithExtraMangled.Resources[PRODUCTION_BATCH_TASK_DEFINITION.logicalId].Properties.ContainerDefinitions[0].Image =
			subImageUri(OLD_TAG)
		depWithExtraMangled.Resources.dailybatchsfn40EFB89E.Properties.DefinitionString['Fn::Join'][1][0] =
			depWithExtraMangled.Resources.dailybatchsfn40EFB89E.Properties.DefinitionString['Fn::Join'][1][0].replace(
				/[^\x00-\x7F]/g,
				'?',
			)
		expect(compareProductionTemplates(depWithExtraMangled, synWithExtraNonAscii, prodTarget).valid).toBe(false)
	})

	test('matchesSynthesizedProductionTemplate accepts only known SFN Message/Subject non-ASCII -> ? readback and rejects all other diffs', () => {
		const app = new cdk.App()
		new AwsCdkStack(app, 'AwsCdkStack')
		const synthesized = structuredClone(app.synth().getStackByName('AwsCdkStack').template) as Record<string, any>

		// 正常系: 完全一致、および dailybatchsfn40EFB89E の既知 Message / Subject が '?' 化された読み戻しは通る。
		expect(matchesSynthesizedProductionTemplate(structuredClone(synthesized), synthesized)).toBe(true)
		const mangled = structuredClone(synthesized)
		mangled.Resources.dailybatchsfn40EFB89E.Properties.DefinitionString['Fn::Join'][1] =
			mangled.Resources.dailybatchsfn40EFB89E.Properties.DefinitionString['Fn::Join'][1].map((part: unknown) =>
				typeof part === 'string' ? part.replace(/[^\x00-\x7F]/g, '?') : part,
			)
		expect(matchesSynthesizedProductionTemplate(mangled, synthesized)).toBe(true)

		// 異常系 1: '?' 以外への置き換え（例: 'X'）は拒否する。
		const replacedWithX = structuredClone(synthesized)
		replacedWithX.Resources.dailybatchsfn40EFB89E.Properties.DefinitionString['Fn::Join'][1] =
			replacedWithX.Resources.dailybatchsfn40EFB89E.Properties.DefinitionString['Fn::Join'][1].map((part: unknown) =>
				typeof part === 'string' ? part.replace('日次バッチ完了', 'XXXXXXX') : part,
			)
		expect(matchesSynthesizedProductionTemplate(replacedWithX, synthesized)).toBe(false)

		// 異常系 2: DefinitionString 内の ASCII 改変は拒否する。
		const asciiMutated = structuredClone(mangled)
		asciiMutated.Resources.dailybatchsfn40EFB89E.Properties.DefinitionString['Fn::Join'][1] =
			asciiMutated.Resources.dailybatchsfn40EFB89E.Properties.DefinitionString['Fn::Join'][1].map((part: unknown) =>
				typeof part === 'string' ? part.replace('notify-on-failure-sns', 'notify-on-tamper-sns') : part,
			)
		expect(matchesSynthesizedProductionTemplate(asciiMutated, synthesized)).toBe(false)

		// 異常系 3: 他リソース・SFN の他属性・非 Resources セクションの改変は拒否する。
		const otherResMutated = structuredClone(mangled)
		otherResMutated.Resources[PRODUCTION_LAMBDA_TARGETS[0].logicalId].Properties.Timeout = 900
		expect(matchesSynthesizedProductionTemplate(otherResMutated, synthesized)).toBe(false)

		const sfnAttrMutated = structuredClone(mangled)
		sfnAttrMutated.Resources.dailybatchsfn40EFB89E.DeletionPolicy = 'Retain'
		expect(matchesSynthesizedProductionTemplate(sfnAttrMutated, synthesized)).toBe(false)

		const outputsMutated = structuredClone(mangled)
		outputsMutated.Outputs = { ...(outputsMutated.Outputs ?? {}), Tampered: { Value: 'x' } }
		expect(matchesSynthesizedProductionTemplate(outputsMutated, synthesized)).toBe(false)

		// 異常系 4: 逆向き（合成側が '?' で読み戻し側が日本語）は拒否する。
		expect(matchesSynthesizedProductionTemplate(synthesized, mangled)).toBe(false)
	})

	test('diff and deploy resolve identical effective parameter values when deployed stack has non-empty AlarmEmail', () => {
		const toolkitDir = path.dirname(require.resolve('@aws-cdk/toolkit-lib/package.json'))
		// toolkit-lib の内部パスを参照しているため、@aws-cdk/toolkit-lib の更新時に追随が必要。
		// eslint-disable-next-line @typescript-eslint/no-require-imports
		const { TemplateParameters } = require(path.join(toolkitDir, 'lib/api/deployments/cfn-api.js')) as {
			TemplateParameters: {
				fromTemplate(template: Record<string, unknown>): {
					supplyAll(updates: Record<string, string | undefined>): {
						values: Record<string, string>
						apiParameters: Array<{ ParameterKey: string; ParameterValue?: string; UsePreviousValue?: boolean }>
					}
					updateExisting(
						updates: Record<string, string | undefined>,
						previousValues: Record<string, string>,
					): {
						values: Record<string, string>
						apiParameters: Array<{ ParameterKey: string; ParameterValue?: string; UsePreviousValue?: boolean }>
					}
				}
			}
		}

		const app = new cdk.App()
		new AwsCdkStack(app, 'AwsCdkStack')
		const template = app.synth().getStackByName('AwsCdkStack').template as Record<string, unknown>
		const templateParams = TemplateParameters.fromTemplate(template)
		const deployedParameters: Record<string, string> = {
			...prodTarget.parameters,
			AlarmEmail: 'ops-alerts@example.com',
		}

		// deploy 側（StackParameters.withExisting + updateExisting）が使う実効パラメータ値
		const deployInput = StackParameters.withExisting(prodTarget.parameters)
		expect(deployInput.keepExistingParameters).toBe(true)
		const deployEffective = templateParams.updateExisting(
			Object.fromEntries(deployInput.parameters),
			deployedParameters,
		)
		expect(deployEffective.values.AlarmEmail).toBe('ops-alerts@example.com')
		expect(deployEffective.apiParameters).toContainEqual({
			ParameterKey: 'AlarmEmail',
			UsePreviousValue: true,
		})

		// diff 側（deployedParameters を引き継いだ changeSetDiffMethod）が使う実効パラメータ値
		const diffMethod = changeSetDiffMethod(prodTarget, deployedParameters)
		expect(diffParameters(prodTarget, deployedParameters).AlarmEmail).toBe('ops-alerts@example.com')
		const diffEffective = templateParams.supplyAll(
			(diffMethod.options as { parameters?: Record<string, string | undefined> }).parameters ?? {},
		)
		expect(diffEffective.values).toEqual(deployEffective.values)
		expect(diffEffective.apiParameters).toContainEqual({
			ParameterKey: 'AlarmEmail',
			ParameterValue: 'ops-alerts@example.com',
		})

		// 比較対象: deployedParameters を渡さない場合は toolkit-lib の supplyAll が Default の '' を使ってしまい不一致になる。
		const withoutExisting = templateParams.supplyAll(prodTarget.parameters)
		expect(withoutExisting.values.AlarmEmail).toBe('')
	})

	test('real DiffFormatter with IncludePropertyValues (BeforeValue-only and Before/AfterContext) passes unchanged SFN policies and rejects modified PolicyDocument', async () => {
		const toolkitDir = path.dirname(require.resolve('@aws-cdk/toolkit-lib/package.json'))
		// toolkit-lib の内部パスを参照しているため、@aws-cdk/toolkit-lib の更新時に追随が必要。
		// eslint-disable-next-line @typescript-eslint/no-require-imports
		const { DiffFormatter } = require(path.join(toolkitDir, 'lib/api/diff/index.js')) as {
			DiffFormatter: new (args: unknown) => {
				diffs: Record<string, any>
				formatSecurityDiff(): { permissionChangeType: PermissionChangeType }
				formatStackDiff(): unknown
			}
		}

		const app = new cdk.App()
		new AwsCdkStack(app, 'AwsCdkStack')
		const synthesized = structuredClone(app.synth().getStackByName('AwsCdkStack').template) as Record<string, any>

		const deployed = structuredClone(synthesized)
		deployed.Resources[PRODUCTION_BATCH_TASK_DEFINITION.logicalId].Properties.ContainerDefinitions[0].Image =
			subImageUri(OLD_TAG)
		// 既知の SFN 完了メッセージ日本語→?化をデプロイ済みテンプレートに再現。
		deployed.Resources.dailybatchsfn40EFB89E.Properties.DefinitionString['Fn::Join'][1] =
			deployed.Resources.dailybatchsfn40EFB89E.Properties.DefinitionString['Fn::Join'][1].map((part: unknown) =>
				typeof part === 'string' ? part.replace(/[^\x00-\x7F]/g, '?') : part,
			)

		const deployedParameters: Record<string, string> = {
			...prodTarget.parameters,
			AlarmEmail: '',
			BootstrapVersion: '/cdk-bootstrap/hnb659fds/version',
		}
		const changeSetParams = Object.entries(deployedParameters).map(([ParameterKey, ParameterValue]) => ({
			ParameterKey,
			ParameterValue,
		}))

		const policyDocObj = {
			Statement: [
				{
					Action: 'ecs:RunTask',
					Effect: 'Allow',
					Resource: `arn:aws:ecs:${prodTarget.region}:${prodTarget.account}:task-definition/${PRODUCTION_BATCH_TASK_DEFINITION.family}:*`,
				},
			],
		}
		// 実 CloudFormation の IncludePropertyValues 形式に合わせ、Before/AfterContext は Properties ラップ、
		// Target.BeforeValue / AfterValue はラップしない PolicyDocument JSON 文字列を使う。
		const beforePolicyDoc = JSON.stringify(policyDocObj)
		const beforeCtx = JSON.stringify({ Properties: { PolicyDocument: policyDocObj } })

		// 1) BeforeValue のみ（動的参照で AfterValue が欠落する実 CloudFormation 挙動）+ Before/AfterContext の両方で通過する。
		for (const variant of ['beforeValueOnly', 'beforeAndAfterContext'] as const) {
			const cs = makeChangeSet(
				[
					batchChange(),
					...PRODUCTION_SFN_POLICIES.map((p) => ({
						Type: 'Resource',
						ResourceChange: {
							Action: 'Modify',
							LogicalResourceId: p.policyLogicalId,
							ResourceType: 'AWS::IAM::Policy',
							Replacement: 'False',
							Scope: ['Properties'],
							BeforeContext: beforeCtx,
							...(variant === 'beforeAndAfterContext' ? { AfterContext: beforeCtx } : {}),
							Details: [
								{
									Target: {
										Attribute: 'Properties',
										Name: 'PolicyDocument',
										BeforeValue: beforePolicyDoc,
										...(variant === 'beforeAndAfterContext' ? { AfterValue: beforePolicyDoc } : {}),
									},
									Evaluation: 'Dynamic',
									ChangeSource: 'ResourceReference',
									CausingEntity: PRODUCTION_BATCH_TASK_DEFINITION.logicalId,
								},
							],
						},
					})),
				],
				{ Parameters: changeSetParams },
			)

			const formatter = new DiffFormatter({
				templateInfo: {
					oldTemplate: deployed,
					newTemplate: {
						template: synthesized,
						displayName: 'AwsCdkStack',
						stackName: 'AwsCdkStack',
						hierarchicalId: 'AwsCdkStack',
						assumeRoleArn: '',
						findMetadataByType: () => [],
					},
					changeSet: cs,
				},
			})
			const sec = formatter.formatSecurityDiff()
			formatter.formatStackDiff()
			if (variant === 'beforeValueOnly') {
				// fullDiff 単体では BeforeValue のみマージにより isDifferent=true になる実挙動を前提として確認。
				expect(formatter.diffs.AwsCdkStack.resources.diffs[PRODUCTION_SFN_POLICIES[0].policyLogicalId]?.isDifferent).toBe(true)
			}

			const host = new SilentDecisionIoHost(false, {
				stackName: 'AwsCdkStack',
				target: prodTarget,
				templates: { deployed, synthesized, deployedParameters },
			})
			const readbackMangled = structuredClone(synthesized)
			readbackMangled.Resources.dailybatchsfn40EFB89E.Properties.DefinitionString['Fn::Join'][1] =
				readbackMangled.Resources.dailybatchsfn40EFB89E.Properties.DefinitionString['Fn::Join'][1].map(
					(part: unknown) => (typeof part === 'string' ? part.replace(/[^\x00-\x7F]/g, '?') : part),
				)
			const cfnClient: ProductionCfnClient = {
				getDeployedTemplate: jest.fn(async () => deployed),
				getDeployedParameters: jest.fn(async () => deployedParameters),
				getChangeSetTemplate: jest.fn(async () => readbackMangled),
				describeChangeSet: jest.fn(async () => cs as any),
				purgeExistingGhaChangeSets: jest.fn(async () => {}),
				deleteChangeSet: jest.fn(async () => {}),
			}
			const deploy = jest.fn(async (_cx: unknown, options: any) => {
				if (options.deploymentMethod.method === 'change-set') {
					const ok = await host.requestResponse(
						request('CDK_TOOLKIT_I5060', { permissionChangeType: sec.permissionChangeType, templateDiffs: formatter.diffs }, true),
					)
					expect(ok).toBe(true)
					await host.notify({
						time: new Date(),
						level: 'info',
						action: 'deploy',
						code: 'CDK_TOOLKIT_I5900',
						message: 'prepared',
						data: { type: 'did-deploy-stack', noOp: false, outputs: {}, stackArn: PROD_STACK_ARN, changeSet: cs },
					})
				}
				return { stacks: [] }
			})
			const lines = await execute(
				{ diff: jest.fn(), deploy } as unknown as ToolkitLike,
				host,
				{} as never,
				config,
				prodTarget,
				'deploy',
				CHANGE_SET_NAME,
				changeSetDiffMethod(prodTarget),
				cfnClient,
				executionRoleReady,
			)
			expect(lines).toEqual(['CHANGES_PRESENT', 'RESULT ok'])
			expect(cfnClient.purgeExistingGhaChangeSets).toHaveBeenCalledTimes(1)
			expect(cfnClient.getChangeSetTemplate).toHaveBeenCalledWith(PROD_CHANGESET_ARN)
			expect(deploy).toHaveBeenCalledTimes(2)
			expect(deploy.mock.calls[1][1].deploymentMethod).toEqual({
				method: 'execute-change-set',
				changeSetName: PROD_CHANGESET_ARN,
			})
		}

		// 2) テンプレート側の SFN PolicyDocument を改変（権限追加・権限置換）した場合は確実に拒否する。
		for (const tamperMode of ['broadening', 'replaceStatement'] as const) {
			const tampered = structuredClone(synthesized)
			const stmts = tampered.Resources[PRODUCTION_SFN_POLICIES[0].policyLogicalId].Properties.PolicyDocument.Statement
			if (tamperMode === 'broadening') {
				stmts.push({ Effect: 'Allow', Action: 's3:GetObject', Resource: '*' })
			} else {
				stmts[stmts.length - 1] = { Effect: 'Allow', Action: 'sqs:SendMessage', Resource: '*' }
			}
			const pureSummary = compareProductionTemplates(deployed, tampered, prodTarget)
			expect(pureSummary.unchangedSfnPolicyIds.has(PRODUCTION_SFN_POLICIES[0].policyLogicalId)).toBe(false)

			const cs = makeChangeSet([
				batchChange(),
				sfnPolicyDynamicChange(PRODUCTION_SFN_POLICIES[0].policyLogicalId),
			])
			expect(() => validateProductionChangeSet(cs as any, pureSummary)).toThrow(ToolkitError)
		}
	})

	test('propagates custom bootstrapQualifier from synthesis through ProductionGuardContext to Lambda and ECS image validation', async () => {
		const customQualifier = 'customq1'
		expect(resolveBootstrapQualifier(undefined)).toBe('hnb659fds')
		expect(resolveBootstrapQualifier({ '@aws-cdk/core:bootstrapQualifier': customQualifier })).toBe(customQualifier)
		for (const invalid of ['', 'too-long-11', 'bad/char', 'hnb659fds*', 123]) {
			expect(() => resolveBootstrapQualifier({ '@aws-cdk/core:bootstrapQualifier': invalid })).toThrow(ToolkitError)
		}

		// カスタム qualifier で AwsCdkStack を本番 deploy モード合成する。
		const app = new cdk.App({
			context: {
				'@aws-cdk/core:bootstrapQualifier': customQualifier,
				'aws:cdk:enable-path-metadata': true,
				'aws:cdk:enable-asset-metadata': true,
			},
		})
		configureApp(app, 'deploy')
		const synthesized = structuredClone(app.synth().getStackByName('AwsCdkStack').template) as Record<string, any>

		const lambdaId = PRODUCTION_LAMBDA_TARGETS[0].logicalId
		const batchId = PRODUCTION_BATCH_TASK_DEFINITION.logicalId
		expect(synthesized.Resources[lambdaId].Properties.Code.ImageUri['Fn::Sub']).toContain(
			`/cdk-${customQualifier}-container-assets-`,
		)
		expect(synthesized.Resources[batchId].Properties.ContainerDefinitions[0].Image['Fn::Sub']).toContain(
			`/cdk-${customQualifier}-container-assets-`,
		)

		const customSubImageUri = (tag: string) => ({
			'Fn::Sub': `\${AWS::AccountId}.dkr.ecr.\${AWS::Region}.\${AWS::URLSuffix}/cdk-${customQualifier}-container-assets-\${AWS::AccountId}-\${AWS::Region}:${tag}`,
		})
		const deployed = structuredClone(synthesized)
		deployed.Resources[lambdaId].Properties.Code.ImageUri = customSubImageUri(OLD_TAG)
		deployed.Resources[lambdaId].Metadata['aws:asset:path'] = `asset.${OLD_TAG}`
		deployed.Resources[batchId].Properties.ContainerDefinitions[0].Image = customSubImageUri(OLD_TAG)

		// 既定 qualifier（不一致）では Lambda / ECS とも拒否される。
		const mismatched = compareProductionTemplates(deployed, synthesized, prodTarget)
		expect(mismatched.valid).toBe(false)

		// カスタム qualifier を ProductionGuardContext 経由で渡すと、合成〜execute() まで通しで通過する。
		const deployedParameters: Record<string, string> = {
			...prodTarget.parameters,
			AlarmEmail: '',
			BootstrapVersion: `/cdk-bootstrap/${customQualifier}/version`,
		}
		const changeSetParams = Object.entries(deployedParameters).map(([ParameterKey, ParameterValue]) => ({
			ParameterKey,
			ParameterValue,
		}))
		const changeSet = makeChangeSet(
			[
				lambdaChange(),
				batchChange(),
				...PRODUCTION_SFN_POLICIES.map((p) => sfnPolicyDynamicChange(p.policyLogicalId)),
			],
			{ Parameters: changeSetParams },
		)
		const host = new SilentDecisionIoHost(false, {
			stackName: 'AwsCdkStack',
			target: prodTarget,
			templates: { deployed, synthesized, deployedParameters },
			bootstrapQualifier: customQualifier,
		})
		const cfnClient: ProductionCfnClient = {
			getDeployedTemplate: jest.fn(async () => deployed),
			getDeployedParameters: jest.fn(async () => deployedParameters),
			getChangeSetTemplate: jest.fn(async () => structuredClone(synthesized)),
			describeChangeSet: jest.fn(async () => changeSet as any),
			purgeExistingGhaChangeSets: jest.fn(async () => {}),
			deleteChangeSet: jest.fn(async () => {}),
		}
		const deploy = jest.fn(async (_cx: unknown, options: any) => {
			if (options.deploymentMethod.method === 'change-set') {
				const ok = await host.requestResponse(
					request(
						'CDK_TOOLKIT_I5060',
						{ permissionChangeType: PermissionChangeType.NONE, templateDiffs: makeTemplateDiffs({}) },
						true,
					),
				)
				expect(ok).toBe(true)
				await host.notify({
					time: new Date(),
					level: 'info',
					action: 'deploy',
					code: 'CDK_TOOLKIT_I5900',
					message: 'prepared',
					data: { type: 'did-deploy-stack', noOp: false, outputs: {}, stackArn: PROD_STACK_ARN, changeSet },
				})
			}
			return { stacks: [] }
		})
		const lines = await execute(
			{ diff: jest.fn(), deploy } as unknown as ToolkitLike,
			host,
			{} as never,
			config,
			prodTarget,
			'deploy',
			CHANGE_SET_NAME,
			changeSetDiffMethod(prodTarget),
			cfnClient,
			executionRoleReady,
		)
		expect(lines).toEqual(['CHANGES_PRESENT', 'RESULT ok'])
		expect(deploy).toHaveBeenCalledTimes(2)
	})
})
