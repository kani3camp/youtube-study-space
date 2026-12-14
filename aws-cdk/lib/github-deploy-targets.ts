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
): string => {
	const workflows = `${config.repository}/.github/workflows/`
	const claims: Record<string, string> = {
		repository_id: config.repositoryId,
		repository_owner_id: config.repositoryOwnerId,
		environment: environmentName,
		ref: target.ref,
		workflow_ref: `${workflows}${config.callerWorkflow}@${target.ref}`,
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
