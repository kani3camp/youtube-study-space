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
// 通常のローカル操作（スタック名を省いた `cdk diff` / `cdk deploy` を含む）と GitHub Actions のデプロイは、
// 常に AwsCdkStack だけを対象にする。
export const GITHUB_OIDC_TRUST_CONTEXT = 'githubOidcTrust'

export const configureApp = (app: cdk.App, production = false): void => {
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
	const roles = production ? productionRoles(loadGitHubDeployTargets().targets.production) : undefined
	const stack = new AwsCdkStack(app, 'AwsCdkStack', roles ? {
		synthesizer: new cdk.DefaultStackSynthesizer({
			deployRoleArn: roles.stack,
			lookupRoleArn: roles.stack,
			cloudFormationExecutionRole: roles.execution,
		}),
	} : {})
	requireNonEmptyStringParameters(stack, [
		'GoogleCloudProject',
		'GcpWifAudience',
		'GcpWifServiceAccountEmail',
	])
}
