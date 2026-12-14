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
	// deploy の確認は、変更セットに変更があるときだけ求められる（変更セットが空なら toolkit-lib が確認を省く）。
	public deployConfirmationRequested = false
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
			this.deployConfirmationRequested = true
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
			// 権限変更の種類が分からないときは、権限を広げる変更として扱う。
			this.securityChangesSeen = true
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
		// 権限の変更があるのに変更なしとは扱わない（広げる変更も広げない変更も）。
		!(
			report.numStacksWithChanges === 0 &&
			report.permissionChanges !== PermissionChangeType.NONE
		)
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
// message と stack は読まない。公開するのは、ランナー自身の判定（承認の拒否・想定外の確認）を優先し、
// 次に外側の例外から順にたどって最初に分類できたもの 1 つだけ。
export const classifyFailure = (
	error: unknown,
	host: SilentDecisionIoHost,
): FailureCode => failureCandidates(error, host)[0]

const failureCandidates = (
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

// deploy の変更セット名。toolkit-lib は確認（CDK_TOOLKIT_I5060）の判定に使った変更セットを、実行時に名前で
// 引き直す。既定名（cdk-deploy-change-set）は手元の `cdk deploy` と共有され、判定のあとに置き換えられうるため、
// 実行ごとに一意な名前にする。toolkit-lib 1.46.2 は判定した変更セットの ID / ARN を公開しないため、ID では
// 結び付けられない（残るリスクは README の「残るリスク」）。
export const deployChangeSetName = (env: NodeJS.ProcessEnv): string => {
	const runId = env.GITHUB_RUN_ID ?? ''
	const attempt = env.GITHUB_RUN_ATTEMPT ?? ''
	if (!/^[1-9][0-9]{0,19}$/.test(runId) || !/^[1-9][0-9]{0,4}$/.test(attempt)) {
		throw new ToolkitError('InvalidRunIdentity', 'invalid run identity')
	}
	// CloudFormation の変更セット名: 英字で始まり、英数字とハイフンだけ、128 文字以内。
	return `gha-${runId}-${attempt}`
}

export const execute = async (
	toolkit: ToolkitLike,
	host: SilentDecisionIoHost,
	cx: ICloudAssemblySource,
	config: GitHubDeployTargets,
	target: GitHubDeployTarget,
	mode: Mode,
	changeSetName: string,
	diffMethod: DiffMethod = changeSetDiffMethod(target),
): Promise<string[]> => {
	const stacks = stackSelector(config.stackName)
	// deploy で確認が求められたら、変更セットに変更があった。確認なしで成功しても、何も変えなかったとは
	// 確定できない。toolkit-lib（1.46.2）は変更セットが空かどうかを判定する前に削除保護（termination
	// protection）を更新し、アセットも公開する。それを示す構造化された通知はなく（debug の文字列だけ）、
	// 空の変更セットとして noOp を返す。そのため deploy では NO_CHANGES を出さない。
	const deployChanges = (succeeded: boolean): string[] => [
		...(host.deployConfirmationRequested
			? ['CHANGES_PRESENT']
			: succeeded
				? ['CHANGES UNKNOWN']
				: []),
		...(host.securityChangesSeen ? ['SECURITY_CHANGES'] : []),
	]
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
			deploymentMethod: { method: 'change-set', changeSetName },
			// 渡さないパラメータ（AlarmEmail）は CloudFormation の前回値を使う。
			parameters: StackParameters.withExisting(target.parameters),
		})
		return [...deployChanges(true), 'RESULT ok']
	} catch (error) {
		return [
			...(mode === 'deploy' ? deployChanges(false) : []),
			`FAILURE ${classifyFailure(error, host)}`,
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

const CHANGE_STATES = ['NO_CHANGES', 'CHANGES_PRESENT', 'CHANGES UNKNOWN']

// 公開する行の組み合わせの規則（.github/scripts/aws_cdk_deploy.py の publishable と同じ）。
// - すべて許可した行で、重複しない。最後の行だけが RESULT。
// - FAILURE は最大 1 つ。FAILURE があれば RESULT failed、なければ RESULT ok。
// - 変更の状態（NO_CHANGES / CHANGES_PRESENT / CHANGES UNKNOWN）は、成功したときはちょうど 1 つ、失敗したときは 1 つまで。
// - SECURITY_CHANGES は CHANGES_PRESENT か CHANGES UNKNOWN と一緒のときだけ。
export const isPublishableSummary = (lines: readonly string[]): boolean => {
	const last = lines[lines.length - 1]
	const failures = lines.filter((line) => line.startsWith('FAILURE '))
	const states = lines.filter((line) => CHANGE_STATES.includes(line))
	return (
		lines.length > 0 &&
		lines.every((line) => PUBLISHED_LINES.includes(line)) &&
		new Set(lines).size === lines.length &&
		lines.slice(0, -1).every((line) => !line.startsWith('RESULT ')) &&
		failures.length <= 1 &&
		last === (failures.length === 0 ? 'RESULT ok' : 'RESULT failed') &&
		(failures.length === 0 ? states.length === 1 : states.length <= 1) &&
		(!lines.includes('SECURITY_CHANGES') ||
			lines.includes('CHANGES_PRESENT') ||
			lines.includes('CHANGES UNKNOWN'))
	)
}

export const assertPublishable = (lines: readonly string[]): void => {
	if (!isPublishableSummary(lines)) {
		throw new Error('summary-not-allowlisted')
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
			// 合成や認証より前に、実行ごとの変更セット名を確定する。
			const changeSetName = deployChangeSetName(env)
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
			lines = await execute(
				toolkit,
				host,
				cx,
				args.config,
				target,
				args.mode,
				changeSetName,
			)
		} catch (error) {
			lines = [`FAILURE ${classifyFailure(error, host)}`, 'RESULT failed']
		}
	}
	assertPublishable(lines)
	fs.writeFileSync(args.resultFile, `${lines.join('\n')}\n`, { mode: 0o600 })
	return lines[lines.length - 1] === 'RESULT ok' ? 0 : 1
}
