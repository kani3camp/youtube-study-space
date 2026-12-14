import * as cdk from 'aws-cdk-lib'

import { AwsCdkStack } from './aws-cdk-stack'
import { executionStack, readInventory } from './github-production-execution'
import { loadGitHubDeployTargets, productionRoles } from './github-deploy-targets'
import {
	bootstrapQualifierOf,
	GitHubOidcDeployStack,
} from './github-oidc-deploy-stack'
import { requireNonEmptyStringParameters } from './required-parameter-guard'

// `-c githubOidcTrust=true` のときだけ GitHub OIDC 信頼スタックを合成する（AwsCdkStack は合成しない）。
// `-c productionAdminExecRole=true` は管理者が手元プロファイル（soraride-prod）から直接 CloudFormation を
// 呼び出し、AwsCdkStack の RoleARN を専用実行ロールへ切り替えるときだけ使う。
// 通常のローカル操作（スタック名を省いた `cdk diff` / `cdk deploy` を含む）と GitHub Actions のデプロイは、
// 常に AwsCdkStack だけを対象にする。
export const GITHUB_OIDC_TRUST_CONTEXT = 'githubOidcTrust'
export const PRODUCTION_ADMIN_EXEC_ROLE_CONTEXT = 'productionAdminExecRole'

// DefaultStackSynthesizer とバイト同一のテンプレート（BootstrapVersion / CheckBootstrapVersion を含む）と
// アセット公開先を保ちつつ、deploy/lookup の assumeRoleArn を未指定にして呼び出し元の管理者資格情報で
// CloudFormation へ専用実行ロール（youtube-study-space-aws-cdk-cfn-exec-prod）を直接 PassRole できるようにする。
// 共有 bootstrap の deploy-role は既定 cfn-exec-role 以外への PassRole を許可しないため、初回切替時に使う。
class DirectCredentialsProductionSynthesizer extends cdk.DefaultStackSynthesizer {
	constructor(executionRoleArn: string, qualifier: string) {
		super({
			qualifier,
			cloudFormationExecutionRole: executionRoleArn,
		})
	}

	protected emitArtifact(
		session: cdk.ISynthesisSession,
		options: cdk.SynthesizeStackArtifactOptions = {},
	): void {
		super.emitArtifact(session, {
			...options,
			assumeRoleArn: undefined,
			lookupRole: undefined,
		})
	}
}

export type ProductionDeployMode = false | 'diff' | 'deploy'

export const configureApp = (
	app: cdk.App,
	production: ProductionDeployMode | boolean = false,
): void => {
	const productionMode: ProductionDeployMode =
		production === true ? 'deploy' : production === false ? false : production
	if (app.node.tryGetContext('githubExecution') === 'production') {
		const config = loadGitHubDeployTargets()
		executionStack(app, config, readInventory(config), bootstrapQualifierOf(app))
		return
	}
	const trust = app.node.tryGetContext(GITHUB_OIDC_TRUST_CONTEXT)
	if (trust === true || trust === 'true') {
		const deployTargets = loadGitHubDeployTargets()
		for (const target of Object.values(deployTargets.targets)) {
			new GitHubOidcDeployStack(app, target.trustStackName, {
				config: deployTargets,
				target,
				bootstrapQualifier: bootstrapQualifierOf(app),
			})
		}
		return
	}

	/* If you don't specify 'env', this stack will be environment-agnostic.
	 * Account/Region-dependent features and context lookups will not work,
	 * but a single synthesized template can be deployed anywhere. */
	const adminExec = app.node.tryGetContext(PRODUCTION_ADMIN_EXEC_ROLE_CONTEXT)
	const useAdminDirectExec = !productionMode && (adminExec === true || adminExec === 'true')
	const roles =
		productionMode || useAdminDirectExec
			? productionRoles(loadGitHubDeployTargets().targets.production)
			: undefined
	const stackRoleArn = productionMode === 'diff' ? roles!.diffStack : roles?.stack
	const synthesizer = productionMode
		? new cdk.DefaultStackSynthesizer({
				deployRoleArn: stackRoleArn,
				lookupRoleArn: stackRoleArn,
				cloudFormationExecutionRole: roles!.execution,
			})
		: useAdminDirectExec
			? new DirectCredentialsProductionSynthesizer(roles!.execution, bootstrapQualifierOf(app))
			: undefined
	const stack = new AwsCdkStack(app, 'AwsCdkStack', synthesizer ? { synthesizer } : {})
	requireNonEmptyStringParameters(stack, [
		'GoogleCloudProject',
		'GcpWifAudience',
		'GcpWifServiceAccountEmail',
	])
}
