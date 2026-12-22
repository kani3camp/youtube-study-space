import * as fs from 'node:fs'
import * as path from 'node:path'

// GitHub Actions から CDK をデプロイするときの正本。
// 信頼ポリシー（このディレクトリの CDK）と認証前の検査（.github/scripts/aws_cdk_deploy.py）の
// 両方がこのファイルを読み、同じ値から OIDC subject・Environment・パラメータを導く。
export const GITHUB_DEPLOY_TARGETS_PATH = path.resolve(
	__dirname,
	'../deploy/github-deploy-targets.json',
)

export const PRODUCTION_DIFF_TEMPLATE_BUCKET_PREFIX = 'cdk-diff/'

// workflow を初回起動してよい GitHub アカウント。id は変わらない数値 ID（OIDC の actor_id）、
// login は triggering_actor の照合に使う。
export type GitHubDeployActor = {
	id: string
	login: string
}

// DEV だけをデプロイする専用の入口（最上位 workflow）。callerWorkflow（オーナー専用・DEV と本番）とは
// 別の workflow_ref を持つので、信頼ポリシーでは別の statement になり、本番の信頼には現れない。
export type GitHubDevelopmentCaller = {
	workflow: string
	allowedActors: GitHubDeployActor[]
}

export type GitHubDeployTarget = {
	githubEnvironment: string
	diffGithubEnvironment?: string
	ref: string
	// 信頼スタックの適用先と、ワークフローがデプロイする先（認証前の変数検査・認証後の STS 照合）を固定する。
	account: string
	region: string
	trustStackName: string
	roleName: string
	diffRoleName?: string
	diffFilePublishingRoleName?: string
	stackRoleName?: string
	diffStackRoleName?: string
	executionRoleName?: string
	sfnBoundaryPolicyName?: string
	parameters: Record<string, string>
}

export type GitHubDeployTargets = {
	repository: string
	repositoryId: string
	repositoryOwnerId: string
	ownerActorId: string
	ownerLogin: string
	callerWorkflow: string
	reusableWorkflow: string
	developmentCaller: GitHubDevelopmentCaller
	eventName: string
	subjectClaimKeys: string[]
	stackName: string
	targets: Record<string, GitHubDeployTarget>
}

export const loadGitHubDeployTargets = (
	file: string = GITHUB_DEPLOY_TARGETS_PATH,
): GitHubDeployTargets =>
	JSON.parse(fs.readFileSync(file, 'utf8')) as GitHubDeployTargets

// リポジトリ単位で OIDC の sub テンプレートがカスタマイズされている
// （docs/development/ci-cd-workflows.md の「現行の trust model」）。既定の
// `repo:<owner>/<repo>:environment:<name>` 形式は発行されないため、テンプレートの
// claim を同じ順序で `key:value` として連結した値と完全一致させる。値の `:` は GitHub と同じく
// `%3A` にエンコードする。
export const githubSubject = (
	config: GitHubDeployTargets,
	target: GitHubDeployTarget,
	environmentName: string = target.githubEnvironment,
	callerWorkflow: string = config.callerWorkflow,
): string => {
	const workflows = `${config.repository}/.github/workflows/`
	const claims: Record<string, string> = {
		repository_id: config.repositoryId,
		repository_owner_id: config.repositoryOwnerId,
		environment: environmentName,
		ref: target.ref,
		workflow_ref: `${workflows}${callerWorkflow}@${target.ref}`,
		job_workflow_ref: `${workflows}${config.reusableWorkflow}@${target.ref}`,
		event_name: config.eventName,
	}
	return config.subjectClaimKeys
		.map((key) => {
			const value = claims[key]
			if (value === undefined) {
				throw new Error(`Unsupported OIDC subject claim: ${key}`)
			}
			return `${key}:${value.replace(/:/g, '%3A')}`
		})
		.join(':')
}

const ACTOR_ID = /^[1-9][0-9]{0,19}$/
const ACTOR_LOGIN = /^[A-Za-z0-9][A-Za-z0-9-]{0,38}$/
const WORKFLOW_FILE = /^[a-z0-9][a-z0-9-]*\.yml$/

// JSON から読んだ値が、指定したキーだけを持つ（配列や null でない）オブジェクトか。
const isRecordWithKeys = (value: unknown, keys: string[]): value is Record<string, unknown> =>
	typeof value === 'object' &&
	value !== null &&
	!Array.isArray(value) &&
	Object.keys(value).length === keys.length &&
	keys.every((key) => Object.prototype.hasOwnProperty.call(value, key))

/**
 * DEV 専用の入口と、そこから初回起動してよい actor の数値 ID（信頼ポリシーの actor_id）を返す。
 *
 * 正本の JSON は型の保証なしに読むため、認証前の検査（.github/scripts/aws_cdk_deploy.py の
 * development_caller）と同じ規則で値の型とキーの集合まで確かめる。どれかに外れたら合成を止める。
 * - actor は id と login の 2 つのキーだけを持つオブジェクトで、どちらも文字列（数値の ID は拒否する）。
 * - id・login はそれぞれ重複せず、先頭はリポジトリのオーナー（ownerActorId / ownerLogin）。
 * - workflow はオーナー専用の入口・reusable と別のファイル名。
 */
export const developmentCaller = (
	config: GitHubDeployTargets,
): { workflow: string; actorIds: string[] } => {
	const caller: unknown = config.developmentCaller
	if (!isRecordWithKeys(caller, ['workflow', 'allowedActors'])) {
		throw new Error('Unsupported development caller')
	}
	const { workflow, allowedActors } = caller
	if (
		typeof workflow !== 'string' ||
		!WORKFLOW_FILE.test(workflow) ||
		workflow === config.callerWorkflow ||
		workflow === config.reusableWorkflow
	) {
		throw new Error('Unsupported development caller workflow')
	}
	if (!Array.isArray(allowedActors) || allowedActors.length === 0) {
		throw new Error('Unsupported allowed actors')
	}
	const ids: string[] = []
	const logins: string[] = []
	for (const actor of allowedActors as unknown[]) {
		if (
			!isRecordWithKeys(actor, ['id', 'login']) ||
			typeof actor.id !== 'string' ||
			typeof actor.login !== 'string' ||
			!ACTOR_ID.test(actor.id) ||
			!ACTOR_LOGIN.test(actor.login)
		) {
			throw new Error('Unsupported allowed actors')
		}
		ids.push(actor.id)
		logins.push(actor.login)
	}
	if (
		new Set(ids).size !== ids.length ||
		new Set(logins).size !== logins.length ||
		ids[0] !== config.ownerActorId ||
		logins[0] !== config.ownerLogin
	) {
		throw new Error('Allowed actors must start with the repository owner and be unique')
	}
	return { workflow, actorIds: ids }
}

const sameTargetIdentity = (
	a: GitHubDeployTarget | undefined,
	b: GitHubDeployTarget | undefined,
): boolean =>
	a !== undefined &&
	b !== undefined &&
	a.githubEnvironment === b.githubEnvironment &&
	a.account === b.account &&
	a.region === b.region &&
	a.roleName === b.roleName

export const isDevelopmentTarget = (
	config: GitHubDeployTargets,
	target: GitHubDeployTarget,
): boolean => sameTargetIdentity(target, config.targets.development)

export const isProductionTarget = (
	config: GitHubDeployTargets,
	target: GitHubDeployTarget,
): boolean => sameTargetIdentity(target, config.targets.production)

export const productionRoles = (target: GitHubDeployTarget) => {
	if (
		!target.diffGithubEnvironment ||
		!target.diffRoleName ||
		!target.diffFilePublishingRoleName ||
		!target.stackRoleName ||
		!target.diffStackRoleName ||
		!target.executionRoleName ||
		!target.sfnBoundaryPolicyName
	) {
		throw new Error('Missing production role')
	}
	const rolePrefix = `arn:aws:iam::${target.account}:role/`
	const policyPrefix = `arn:aws:iam::${target.account}:policy/`
	return {
		deploy: rolePrefix + target.roleName,
		diff: rolePrefix + target.diffRoleName,
		diffFilePublishing: rolePrefix + target.diffFilePublishingRoleName,
		stack: rolePrefix + target.stackRoleName,
		diffStack: rolePrefix + target.diffStackRoleName,
		execution: rolePrefix + target.executionRoleName,
		sfnBoundary: policyPrefix + target.sfnBoundaryPolicyName,
	}
}
