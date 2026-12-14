import * as cdk from 'aws-cdk-lib'
import * as iam from 'aws-cdk-lib/aws-iam'
import { Construct } from 'constructs'

import {
	githubSubject,
	type GitHubDeployTarget,
	type GitHubDeployTargets,
} from './github-deploy-targets'

export const GITHUB_OIDC_ISSUER = 'token.actions.githubusercontent.com'
export const STS_AUDIENCE = 'sts.amazonaws.com'
// CDK bootstrap が作る、デプロイに必要なロールだけ。cfn-exec-role は CloudFormation だけが引き受ける。
export const CDK_BOOTSTRAP_ROLE_KINDS = [
	'deploy',
	'file-publishing',
	'image-publishing',
	'lookup',
] as const

export type GitHubOidcDeployStackProps = cdk.StackProps & {
	config: GitHubDeployTargets
	target: GitHubDeployTarget
	// AwsCdkStack を合成した App と同じ bootstrap qualifier。
	bootstrapQualifier: string
}

export const bootstrapQualifierOf = (scope: Construct): string =>
	scope.node.tryGetContext('@aws-cdk/core:bootstrapQualifier') ??
	cdk.DefaultStackSynthesizer.DEFAULT_QUALIFIER

/**
 * GitHub Actions の OIDC で引き受ける、CDK デプロイ専用の IAM ロール（と必要なら OIDC プロバイダー）。
 *
 * - 信頼ポリシーは aud・カスタム sub・actor_id の完全一致だけを許可する（ワイルドカードなし）。
 * - 許可するのは、正本で固定した DEV アカウント・リージョンの CDK bootstrap ロールへの sts:AssumeRole だけ。
 *
 * 自分自身の信頼を書き換えられないよう、GitHub のワークフローはこのスタックをデプロイしない
 * （`cdk deploy AwsCdkStack --exclusively` だけを実行する）。管理者が手元の資格情報で一度だけ適用する。
 * App では `-c githubOidcTrust=true` を指定したときだけ合成する（lib/app.ts）。
 */
export class GitHubOidcDeployStack extends cdk.Stack {
	constructor(scope: Construct, id: string, props: GitHubOidcDeployStackProps) {
		const { config, target, bootstrapQualifier, ...stackProps } = props
		if (!/^[0-9]{12}$/.test(target.account) || !/^[a-z]{2}(-[a-z]+)+-[0-9]$/.test(target.region)) {
			throw new Error('Unsupported deploy target account or region')
		}
		super(scope, id, {
			// 対象アカウント・リージョン以外の資格情報では CDK がデプロイを拒否する。ARN にも同じ値を埋め込む。
			env: { account: target.account, region: target.region },
			// bootstrap ロールではなく、適用する管理者の資格情報で直接デプロイする。
			synthesizer: new cdk.CliCredentialsStackSynthesizer({
				qualifier: bootstrapQualifier,
			}),
			description:
				'GitHub Actions OIDC trust for deploying AwsCdkStack through CDK bootstrap roles only.',
			analyticsReporting: false,
			...stackProps,
		})
		if (!/^[A-Za-z0-9_-]{1,10}$/.test(bootstrapQualifier)) {
			throw new Error('Unsupported CDK bootstrap qualifier')
		}

		// OIDC プロバイダーはアカウントに 1 つ（URL 単位）しか作れない。既存の Terraform State 用ロールなどが
		// すでに作っている場合は false を指定し、同じ ARN の既存プロバイダーを信頼する。
		const createProvider = new cdk.CfnParameter(
			this,
			'CreateGitHubOidcProvider',
			{
				type: 'String',
				allowedValues: ['true', 'false'],
				description:
					'true only when this account has no token.actions.githubusercontent.com OIDC provider yet.',
			},
		)
		const shouldCreateProvider = new cdk.CfnCondition(
			this,
			'ShouldCreateGitHubOidcProvider',
			{
				expression: cdk.Fn.conditionEquals(createProvider.valueAsString, 'true'),
			},
		)
		const provider = new iam.CfnOIDCProvider(this, 'GitHubOidcProvider', {
			url: `https://${GITHUB_OIDC_ISSUER}`,
			clientIdList: [STS_AUDIENCE],
		})
		provider.cfnOptions.condition = shouldCreateProvider
		provider.applyRemovalPolicy(cdk.RemovalPolicy.RETAIN)

		const providerArn = cdk.Fn.conditionIf(
			shouldCreateProvider.logicalId,
			provider.attrArn,
			`arn:${cdk.Aws.PARTITION}:iam::${target.account}:oidc-provider/${GITHUB_OIDC_ISSUER}`,
		)

		const bootstrapRoleArns = CDK_BOOTSTRAP_ROLE_KINDS.map(
			(kind) =>
				`arn:${cdk.Aws.PARTITION}:iam::${target.account}:role/cdk-${bootstrapQualifier}-${kind}-role-${target.account}-${target.region}`,
		)

		const role = new iam.CfnRole(this, 'GitHubCdkDeployRole', {
			roleName: target.roleName,
			description: `GitHub Actions ${target.githubEnvironment} deploys ${config.stackName} via CDK bootstrap roles.`,
			maxSessionDuration: 3600,
			assumeRolePolicyDocument: {
				Version: '2012-10-17',
				Statement: [
					{
						Effect: 'Allow',
						Action: 'sts:AssumeRoleWithWebIdentity',
						Principal: { Federated: providerArn },
						Condition: {
							StringEquals: {
								[`${GITHUB_OIDC_ISSUER}:aud`]: STS_AUDIENCE,
								[`${GITHUB_OIDC_ISSUER}:sub`]: githubSubject(config, target),
								// 変わらない owner の数値 ID も STS 側で照合する（ワークフロー内の検査だけに頼らない）。
								[`${GITHUB_OIDC_ISSUER}:actor_id`]: config.ownerActorId,
							},
						},
					},
				],
			},
			policies: [
				{
					policyName: 'AssumeCdkBootstrapRolesOnly',
					policyDocument: {
						Version: '2012-10-17',
						Statement: [
							{
								Effect: 'Allow',
								Action: 'sts:AssumeRole',
								Resource: bootstrapRoleArns,
							},
						],
					},
				},
			],
		})

		new cdk.CfnOutput(this, 'GitHubCdkDeployRoleArn', {
			value: role.attrArn,
			description: `Set as Environment variable AWS_CDK_DEPLOY_ROLE_ARN of ${target.githubEnvironment}.`,
		})
	}
}
