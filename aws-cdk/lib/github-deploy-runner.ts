import * as fs from 'node:fs'
import * as path from 'node:path'
import {
	BaseCredentials,
	DiffMethod,
	ExpandStackSelection,
	type ICloudAssemblySource,
	type IIoHost,
	type IoMessage,
	type IoRequest,
	PermissionChangeType,
	StackParameters,
	StackSelectionStrategy,
	type StackSelector,
	Toolkit,
	ToolkitError,
} from '@aws-cdk/toolkit-lib'
import type {
	GitHubDeployTarget,
	GitHubDeployTargets,
} from './github-deploy-targets'

// GitHub Actions から AwsCdkStack を diff / deploy する。公開ログに出してよいのは次の固定コードだけで、
// CDK の出力（差分本文・失敗理由・スタック出力・エラー本文）はこのプロセスから一切書き出さない。
// toolkit-lib の IoHost を通らない出力（docker build など）もあるため、呼び出し側
// （.github/scripts/aws_cdk_deploy.py）が stdout / stderr を捨て、結果ファイルの行を許可リストで検証する。
export const FAILURE_CODES = [
	'security-approval-required',
	'unexpected-prompt',
	'prompt-declined',
	'synth-failed',
	'authentication-failed',
	'bootstrap-required',
	'change-set-creation-failed',
	'asset-build-failed',
	'asset-publish-failed',
	'stack-deployment-failed',
	'access-denied',
	'cloudformation-validation-error',
	'throttled',
	'unclassified',
] as const
export type FailureCode = (typeof FAILURE_CODES)[number]

export const PUBLISHED_LINES: readonly string[] = [
	'NO_CHANGES',
	'CHANGES_PRESENT',
	'CHANGES UNKNOWN',
	'SECURITY_CHANGES',
	'RESULT ok',
	'RESULT failed',
	...FAILURE_CODES.map((code) => `FAILURE ${code}`),
]

export type Mode = 'diff' | 'deploy'

// CDK_TOOLKIT_I4002（スタックごとの差分）から取り出すのは判定用の 2 値だけ。差分本文や件数は保持しない。
export type DiffReport = {
	numStacksWithChanges: number
	permissionChanges: string
}

// 出力をしない IoHost。判定に使うフラグだけを記録し、確認プロンプトは `--require-approval broadening`
// （承認したときは `never`）と同じ規則で答える。それ以外のプロンプトは拒否する（fail-closed）。
export class SilentDecisionIoHost implements IIoHost {
	public readonly diffReports: DiffReport[] = []
	public securityChangesSeen = false
	public securityApprovalRequired = false
	public unexpectedPrompt = false

	constructor(private readonly approveSecurityChanges: boolean) {}

	public async notify(msg: IoMessage<unknown>): Promise<void> {
		if (msg.code !== 'CDK_TOOLKIT_I4002') {
			return
		}
		const data = msg.data as {
			numStacksWithChanges?: unknown
			permissionChanges?: unknown
		}
		this.diffReports.push({
			numStacksWithChanges:
				typeof data?.numStacksWithChanges === 'number'
					? data.numStacksWithChanges
					: -1,
			permissionChanges:
				typeof data?.permissionChanges === 'string'
					? data.permissionChanges
					: 'unknown',
		})
	}

	public async requestResponse<T>(msg: IoRequest<unknown, T>): Promise<T> {
		if (msg.code === 'CDK_TOOLKIT_I5060') {
			const type = (msg.data as { permissionChangeType?: unknown })
				?.permissionChangeType
			if (type === PermissionChangeType.BROADENING) {
				this.securityChangesSeen = true
				if (!this.approveSecurityChanges) {
					this.securityApprovalRequired = true
					return false as T
				}
				return true as T
			}
			if (
				type === PermissionChangeType.NONE ||
				type === PermissionChangeType.NON_BROADENING
			) {
				return true as T
			}
			// 権限変更の種類が分からないときは承認しない。
			this.securityApprovalRequired = !this.approveSecurityChanges
			return this.approveSecurityChanges as T
		}
		this.unexpectedPrompt = true
		if (typeof msg.defaultResponse === 'boolean') {
			return false as T
		}
		// 真偽値以外の入力（MFA トークンなど）は求めない。値を返さずに止める。
		throw new ToolkitError('UnexpectedPrompt', 'unexpected prompt')
	}
}

// 変更の有無は CDK_TOOLKIT_I4002 の numStacksWithChanges（`cdk diff --fail` の終了コードと同じ値）を正とする。
// toolkit.diff() の戻り値の TemplateDiff は、CDK のメタデータや CloudFormation が化かす非 ASCII 文字の変更を
// 含んだままのことがあるため、「戻り値が空なら変更なし」の向きだけを整合として確かめる。
export const classifyDiff = (
	reports: readonly DiffReport[],
	diffs: Readonly<Record<string, { isEmpty: boolean }>>,
	stackName: string,
): string[] => {
	const names = Object.keys(diffs)
	const report = reports.length === 1 ? reports[0] : undefined
	const diff = names.length === 1 ? diffs[stackName] : undefined
	const lines: string[] = []
	const knownPermission = (
		[
			PermissionChangeType.NONE,
			PermissionChangeType.NON_BROADENING,
			PermissionChangeType.BROADENING,
		] as string[]
	).includes(report?.permissionChanges ?? '')
	const broadening =
		report?.permissionChanges === PermissionChangeType.BROADENING
	const consistent =
		report !== undefined &&
		diff !== undefined &&
		knownPermission &&
		(report.numStacksWithChanges === 0 || report.numStacksWithChanges === 1) &&
		!(diff.isEmpty && report.numStacksWithChanges !== 0) &&
		!(broadening && report.numStacksWithChanges === 0)
	if (!consistent) {
		lines.push('CHANGES UNKNOWN')
	} else {
		lines.push(
			report.numStacksWithChanges === 0 ? 'NO_CHANGES' : 'CHANGES_PRESENT',
		)
	}
	if (broadening || (report !== undefined && !knownPermission)) {
		lines.push('SECURITY_CHANGES')
	}
	return lines
}

const FAILURE_BY_ERROR_NAME: Readonly<Record<string, FailureCode>> = {
	AssemblyError: 'synth-failed',
	NoStacksMatched: 'synth-failed',
	AmbiguousStackSelection: 'synth-failed',
	ChangeSetCreationFailed: 'change-set-creation-failed',
	AssetBuildFailed: 'asset-build-failed',
	AssetPublishFailed: 'asset-publish-failed',
	DeploymentError: 'stack-deployment-failed',
	BootstrapStackRequired: 'bootstrap-required',
	InsufficientBootstrapStackVersion: 'bootstrap-required',
	OutdatedBootstrapStack: 'bootstrap-required',
	NoCredentials: 'authentication-failed',
	NoBaseCredentials: 'authentication-failed',
	AssumeRoleFailed: 'authentication-failed',
	UnexpectedPrompt: 'unexpected-prompt',
	// AWS SDK の例外名（cause の先）
	AccessDenied: 'access-denied',
	AccessDeniedException: 'access-denied',
	UnauthorizedOperation: 'access-denied',
	ExpiredToken: 'authentication-failed',
	ExpiredTokenException: 'authentication-failed',
	InvalidClientTokenId: 'authentication-failed',
	ValidationError: 'cloudformation-validation-error',
	Throttling: 'throttled',
	ThrottlingException: 'throttled',
	TooManyRequestsException: 'throttled',
}

// 例外の種類（toolkit-lib のエラー型と名前、cause をたどった先の AWS SDK 例外の名前）だけを固定コードに対応付ける。
// message と stack は読まない。
export const classifyFailure = (
	error: unknown,
	host: SilentDecisionIoHost,
): FailureCode[] => {
	const codes: FailureCode[] = []
	const add = (code: FailureCode | undefined) => {
		if (code !== undefined && !codes.includes(code)) {
			codes.push(code)
		}
	}
	if (host.securityApprovalRequired) {
		add('security-approval-required')
	}
	if (host.unexpectedPrompt) {
		add('unexpected-prompt')
	}
	let current: unknown = error
	for (let depth = 0; depth < 8 && current !== null && typeof current === 'object'; depth++) {
		if (ToolkitError.isAbortError(current) && codes.length === 0) {
			add('prompt-declined')
		}
		if (ToolkitError.isAuthenticationError(current)) {
			add('authentication-failed')
		}
		if (ToolkitError.isAssemblyError(current)) {
			add('synth-failed')
		}
		if (ToolkitError.isBootstrapError(current)) {
			add('bootstrap-required')
		}
		if (ToolkitError.isDeploymentError(current)) {
			add('stack-deployment-failed')
		}
		const name = (current as { name?: unknown }).name
		if (typeof name === 'string' && Object.prototype.hasOwnProperty.call(FAILURE_BY_ERROR_NAME, name)) {
			add(FAILURE_BY_ERROR_NAME[name])
		}
		current = (current as { cause?: unknown }).cause
	}
	if (codes.length === 0) {
		add('unclassified')
	}
	return codes
}

export const stackSelector = (stackName: string): StackSelector => ({
	strategy: StackSelectionStrategy.PATTERN_MUST_MATCH_SINGLE,
	patterns: [stackName],
	// --exclusively と同じく、依存スタックや GitHub OIDC 信頼スタックを巻き込まない。
	expand: ExpandStackSelection.NONE,
})

// 変更セットを作れないときにテンプレート比較へ切り替えない（既定では切り替わる）。
export const changeSetDiffMethod = (target: GitHubDeployTarget): DiffMethod =>
	DiffMethod.ChangeSet({
		fallbackToTemplate: false,
		parameters: target.parameters,
	})

export type ToolkitLike = Pick<Toolkit, 'diff' | 'deploy'>

export const execute = async (
	toolkit: ToolkitLike,
	host: SilentDecisionIoHost,
	cx: ICloudAssemblySource,
	config: GitHubDeployTargets,
	target: GitHubDeployTarget,
	mode: Mode,
	diffMethod: DiffMethod = changeSetDiffMethod(target),
): Promise<string[]> => {
	const stacks = stackSelector(config.stackName)
	try {
		if (mode === 'diff') {
			const diffs = await toolkit.diff(cx, { stacks, method: diffMethod })
			return [
				...classifyDiff(host.diffReports, diffs, config.stackName),
				'RESULT ok',
			]
		}
		await toolkit.deploy(cx, {
			stacks,
			deploymentMethod: { method: 'change-set' },
			// 渡さないパラメータ（AlarmEmail）は CloudFormation の前回値を使う。
			parameters: StackParameters.withExisting(target.parameters),
		})
		return [
			...(host.securityChangesSeen ? ['SECURITY_CHANGES'] : []),
			'RESULT ok',
		]
	} catch (error) {
		return [
			...(host.securityChangesSeen ? ['SECURITY_CHANGES'] : []),
			...classifyFailure(error, host).map((code) => `FAILURE ${code}`),
			'RESULT failed',
		]
	}
}

// セキュリティ変更の承認は、diff で確認したコミットと実行中のコミットが一致するときだけ有効にする。
// 呼び出し側でも認証前に同じ検査をしており、ここでは不一致なら承認しない側に倒す。
export const securityApproval = (env: NodeJS.ProcessEnv): boolean => {
	const approved = env.AWS_CDK_APPROVED_SHA ?? ''
	return (
		env.AWS_CDK_MODE === 'deploy' &&
		env.AWS_CDK_APPROVE_SECURITY_CHANGES === 'true' &&
		/^[0-9a-f]{40}$/.test(approved) &&
		approved === env.GITHUB_SHA
	)
}

export const assertPublishable = (lines: readonly string[]): void => {
	for (const line of lines) {
		if (!PUBLISHED_LINES.includes(line)) {
			throw new Error('summary-not-allowlisted')
		}
	}
}

export type RunnerArgs = {
	config: GitHubDeployTargets
	targetName: string
	mode: Mode
	resultFile: string
	outdir: string
	appDirectory: string
}

export const runFromEnvironment = async (
	args: RunnerArgs,
	env: NodeJS.ProcessEnv,
): Promise<number> => {
	const target = args.config.targets[args.targetName]
	let lines: string[]
	if (target === undefined) {
		lines = ['FAILURE unclassified', 'RESULT failed']
	} else {
		const host = new SilentDecisionIoHost(securityApproval(env))
		try {
			const toolkit = new Toolkit({
				ioHost: host,
				emojis: false,
				color: false,
				// `--region` と同じく、正本のリージョンを既定にする。
				sdkConfig: {
					baseCredentials: BaseCredentials.awsCliCompatible({
						defaultRegion: target.region,
					}),
				},
			})
			const cdkJson = JSON.parse(
				fs.readFileSync(path.join(args.appDirectory, 'cdk.json'), 'utf8'),
			) as { app: string }
			const cx = await toolkit.fromCdkApp(cdkJson.app, {
				workingDirectory: args.appDirectory,
				outdir: args.outdir,
				lookups: false,
			})
			lines = await execute(toolkit, host, cx, args.config, target, args.mode)
		} catch (error) {
			lines = [
				...classifyFailure(error, host).map((code) => `FAILURE ${code}`),
				'RESULT failed',
			]
		}
	}
	assertPublishable(lines)
	fs.writeFileSync(args.resultFile, `${lines.join('\n')}\n`, { mode: 0o600 })
	return lines[lines.length - 1] === 'RESULT ok' ? 0 : 1
}
