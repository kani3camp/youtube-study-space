import * as cdk from 'aws-cdk-lib'
import * as iam from 'aws-cdk-lib/aws-iam'
import { Construct } from 'constructs'

import {
	developmentCaller,
	githubSubject,
	isDevelopmentTarget,
	isProductionTarget,
	PRODUCTION_DIFF_TEMPLATE_BUCKET_PREFIX,
	productionRoles,
	type GitHubDeployTarget,
	type GitHubDeployTargets,
} from './github-deploy-targets'
import { EXECUTION_ROLE_READ_ACTIONS } from './github-production-execution'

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
 *   オーナー専用の入口（callerWorkflow）の statement は actor_id をオーナー 1 人に固定する。
 *   DEV だけは、DEV 専用の入口（developmentCaller）の workflow_ref を sub に持つ statement を別に足し、
 *   その入口の許可リストの actor_id だけを許す。本番の信頼にはこの statement を作らない。
 * - 許可するのは、正本で固定した対象アカウント・リージョンの 配備・アセット用ロールへの sts:AssumeRole だけ。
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

		const production = isProductionTarget(config, target)
		const kinds = production ? ['file-publishing', 'image-publishing'] : CDK_BOOTSTRAP_ROLE_KINDS
		const bootstrapRoleArns = kinds.map(
			(kind) =>
				`arn:${cdk.Aws.PARTITION}:iam::${target.account}:role/cdk-${bootstrapQualifier}-${kind}-role-${target.account}-${target.region}`,
		)

		if (production) bootstrapRoleArns.push(productionRoles(target).stack)

		const oidcTrustStatement = (
			environmentName: string,
			callerWorkflow: string = config.callerWorkflow,
			actorId: string | string[] = config.ownerActorId,
		) => ({
			Effect: 'Allow',
			Action: 'sts:AssumeRoleWithWebIdentity',
			Principal: { Federated: providerArn },
			Condition: {
				StringEquals: {
					[`${GITHUB_OIDC_ISSUER}:aud`]: STS_AUDIENCE,
					[`${GITHUB_OIDC_ISSUER}:sub`]: githubSubject(config, target, environmentName, callerWorkflow),
					// 変わらない数値 ID も STS 側で照合する（ワークフロー内の検査だけに頼らない）。
					// 配列は StringEquals の OR で、sub が固定する入口の許可リストのどれか 1 人と一致させる。
					[`${GITHUB_OIDC_ISSUER}:actor_id`]: actorId,
				},
			},
		})
		// DEV 専用の入口の statement。正本の検査に外れたら合成を止める（本番でも検査はするが statement は作らない）。
		const devCaller = developmentCaller(config)
		const developmentTrust =
			!production && isDevelopmentTarget(config, target)
				? [oidcTrustStatement(target.githubEnvironment, devCaller.workflow, devCaller.actorIds)]
				: []

		const role = new iam.CfnRole(this, 'GitHubCdkDeployRole', {
			roleName: target.roleName,
			description: production
				? `GitHub Actions ${target.githubEnvironment} deploys ${config.stackName} via production stack and asset publishing roles.`
				: `GitHub Actions ${target.githubEnvironment} deploys ${config.stackName} via CDK bootstrap roles.`,
			maxSessionDuration: 3600,
			assumeRolePolicyDocument: {
				Version: '2012-10-17',
				Statement: [oidcTrustStatement(target.githubEnvironment), ...developmentTrust],
			},
			policies: [
				{
					policyName: production ? 'AssumeProductionRolesOnly' : 'AssumeCdkBootstrapRolesOnly',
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

		if (production) {
			const roles = productionRoles(target)
			const resource = `arn:aws:cloudformation:${target.region}:${target.account}:`
			const stack = resource + `stack/${config.stackName}/*`
			const execution = roles.execution
			const bootstrapVersionParam = `arn:aws:ssm:${target.region}:${target.account}:parameter/cdk-bootstrap/${bootstrapQualifier}/version`
			const assetsBucketName = `cdk-${bootstrapQualifier}-assets-${target.account}-${target.region}`
			const assetsBucketArn = `arn:aws:s3:::${assetsBucketName}`
			const diffPrefix = PRODUCTION_DIFF_TEMPLATE_BUCKET_PREFIX
			const templateAssetObjects = `${assetsBucketArn}/*.json`
			const diffTemplateAssetObjects = `${assetsBucketArn}/${diffPrefix}*.json`
			const diffPrefixAnyObject = `${assetsBucketArn}/${diffPrefix}*`
			const s3ViaServiceCondition = {
				StringEquals: { 'kms:ViaService': `s3.${target.region}.amazonaws.com` },
			}
			const accountKmsKeys = `arn:${cdk.Aws.PARTITION}:kms:${target.region}:${target.account}:key/*`
			const templateUrlPatterns = (objectGlob: string) => [
				`https://s3.${target.region}.amazonaws.com/${assetsBucketName}/${objectGlob}`,
				`https://${assetsBucketName}.s3.${target.region}.amazonaws.com/${objectGlob}`,
			]
			// ExecuteChangeSet は RoleArn 条件をサポートしない。作成時の明示と専用名（gha-*）、
			// さらに diff 専用ロールからの ExecuteChangeSet 排除で分離する。
			const changeSetNamePatterns = (patterns: string[]) =>
				patterns.flatMap((name) => [name, resource + 'changeSet/' + name + '/*'])
			const nameCondition = (patterns: string[]) => ({
				StringLike: {
					'cloudformation:ChangeSetName': changeSetNamePatterns(patterns),
				},
			})

			const stackRole = new iam.CfnRole(this, 'ProductionStackRole', {
				roleName: target.stackRoleName,
				description: `Scoped CloudFormation deploy change-set role for ${config.stackName} production deploys.`,
				maxSessionDuration: 3600,
				assumeRolePolicyDocument: {
					Version: '2012-10-17',
					Statement: [{ Effect: 'Allow', Action: 'sts:AssumeRole', Principal: { AWS: role.attrArn } }],
				},
				policies: [
					{
						policyName: 'ManageApplicationChangeSets',
						policyDocument: {
							Version: '2012-10-17',
							Statement: [
								{
									Effect: 'Allow',
									Resource: stack,
									Action: [
										'cloudformation:DescribeStacks',
										'cloudformation:GetTemplate',
										'cloudformation:DescribeStackEvents',
										'cloudformation:DescribeChangeSet',
										'cloudformation:ListStackResources',
										'cloudformation:ListChangeSets',
									],
								},
								{
									Effect: 'Allow',
									Resource: stack,
									Action: 'cloudformation:CreateChangeSet',
									Condition: {
										StringLike: {
											'cloudformation:ChangeSetName': changeSetNamePatterns(['gha-*']),
											'cloudformation:TemplateUrl': templateUrlPatterns('*.json'),
										},
										ArnEquals: { 'cloudformation:RoleArn': execution },
										Null: { 'cloudformation:ImportResourceTypes': 'true' },
									},
								},
								{
									// IMPORT 型変更セット（ResourcesToImport 指定）は明示的に拒否する。
									Effect: 'Deny',
									Resource: stack,
									Action: 'cloudformation:CreateChangeSet',
									Condition: { Null: { 'cloudformation:ImportResourceTypes': 'false' } },
								},
								{
									// diff 専用プレフィックスに置かれたテンプレートは deploy から参照・作成させない。
									Effect: 'Deny',
									Resource: stack,
									Action: 'cloudformation:CreateChangeSet',
									Condition: {
										StringLike: {
											'cloudformation:TemplateUrl': templateUrlPatterns(`${diffPrefix}*`),
										},
									},
								},
								{
									Effect: 'Allow',
									Resource: stack,
									Action: 'cloudformation:DeleteChangeSet',
									Condition: nameCondition(['gha-*']),
								},
								{
									Effect: 'Allow',
									Resource: stack,
									Action: 'cloudformation:ExecuteChangeSet',
									Condition: nameCondition(['gha-*']),
								},
								{
									// 実行前に、実行ロールの実効権限がコードのポリシーだけで決まることを確かめるための読み取り。
									Effect: 'Allow',
									Resource: execution,
									Action: EXECUTION_ROLE_READ_ACTIONS,
								},
								{
									Effect: 'Allow',
									Resource: execution,
									Action: 'iam:PassRole',
									Condition: { StringEquals: { 'iam:PassedToService': 'cloudformation.amazonaws.com' } },
								},
								{
									Effect: 'Allow',
									Action: ['ssm:GetParameter', 'ssm:GetParameters'],
									Resource: bootstrapVersionParam,
								},
								{
									Effect: 'Allow',
									Action: 's3:GetObject',
									Resource: templateAssetObjects,
								},
								{
									Effect: 'Deny',
									Action: 's3:GetObject',
									Resource: diffPrefixAnyObject,
								},
								{
									Effect: 'Allow',
									Action: ['kms:Decrypt', 'kms:DescribeKey'],
									Resource: accountKmsKeys,
									Condition: s3ViaServiceCondition,
								},
							],
						},
					},
				],
			})

			// 本番 diff 専用 OIDC ロール・diff 専用テンプレート公開ロール・diff 専用 stack ロール
			// （aws-cdk-prod-diff 限定、bootstrap の file-publishing / image-publishing には触れず、
			// ExecuteChangeSet なし・gha-* なし・zip アセットへの書込/削除なし）。
			const diffRole = new iam.CfnRole(this, 'GitHubCdkDiffRole', {
				roleName: target.diffRoleName,
				description: `GitHub Actions ${target.diffGithubEnvironment} diffs ${config.stackName} using isolated diff-only roles.`,
				maxSessionDuration: 3600,
				assumeRolePolicyDocument: {
					Version: '2012-10-17',
					Statement: [oidcTrustStatement(target.diffGithubEnvironment!)],
				},
				policies: [
					{
						policyName: 'AssumeProductionDiffRolesOnly',
						policyDocument: {
							Version: '2012-10-17',
							Statement: [
								{
									Effect: 'Allow',
									Action: 'sts:AssumeRole',
									Resource: [roles.diffFilePublishing, roles.diffStack],
								},
							],
						},
					},
				],
			})

			const diffFilePublishingRole = new iam.CfnRole(this, 'ProductionDiffFilePublishingRole', {
				roleName: target.diffFilePublishingRoleName,
				description: `Scoped S3 template publisher for ${config.stackName} production diffs (${diffPrefix}*.json only, no delete, no zip assets).`,
				maxSessionDuration: 3600,
				assumeRolePolicyDocument: {
					Version: '2012-10-17',
					Statement: [{ Effect: 'Allow', Action: 'sts:AssumeRole', Principal: { AWS: diffRole.attrArn } }],
				},
				policies: [
					{
						policyName: 'PublishDiffTemplatesOnly',
						policyDocument: {
							Version: '2012-10-17',
							Statement: [
								{
									Effect: 'Allow',
									Action: ['s3:GetBucketLocation', 's3:GetEncryptionConfiguration'],
									Resource: assetsBucketArn,
								},
								{
									Effect: 'Allow',
									Action: 's3:ListBucket',
									Resource: assetsBucketArn,
									Condition: { StringLike: { 's3:prefix': [`${diffPrefix}*.json`] } },
								},
								{
									Effect: 'Allow',
									Action: ['s3:PutObject', 's3:AbortMultipartUpload'],
									Resource: diffTemplateAssetObjects,
								},
								{
									Effect: 'Allow',
									Action: [
										'kms:Encrypt',
										'kms:Decrypt',
										'kms:ReEncrypt*',
										'kms:GenerateDataKey*',
										'kms:DescribeKey',
									],
									Resource: accountKmsKeys,
									Condition: s3ViaServiceCondition,
								},
							],
						},
					},
				],
			})

			const diffStackRole = new iam.CfnRole(this, 'ProductionDiffStackRole', {
				roleName: target.diffStackRoleName,
				description: `Scoped CloudFormation diff change-set role for ${config.stackName} production diffs (no ExecuteChangeSet).`,
				maxSessionDuration: 3600,
				assumeRolePolicyDocument: {
					Version: '2012-10-17',
					Statement: [{ Effect: 'Allow', Action: 'sts:AssumeRole', Principal: { AWS: diffRole.attrArn } }],
				},
				policies: [
					{
						policyName: 'InspectApplicationChangeSetsOnly',
						policyDocument: {
							Version: '2012-10-17',
							Statement: [
								{
									Effect: 'Allow',
									Resource: stack,
									Action: [
										'cloudformation:DescribeStacks',
										'cloudformation:GetTemplate',
										'cloudformation:DescribeStackEvents',
										'cloudformation:DescribeChangeSet',
										'cloudformation:ListStackResources',
									],
								},
								{
									Effect: 'Allow',
									Resource: stack,
									Action: 'cloudformation:CreateChangeSet',
									Condition: {
										StringLike: {
											'cloudformation:ChangeSetName': changeSetNamePatterns(['cdk-diff-change-set-*']),
											'cloudformation:TemplateUrl': templateUrlPatterns(`${diffPrefix}*.json`),
										},
										ArnEquals: { 'cloudformation:RoleArn': execution },
										Null: { 'cloudformation:ImportResourceTypes': 'true' },
									},
								},
								{
									// IMPORT 型変更セット（ResourcesToImport 指定）は明示的に拒否する。
									Effect: 'Deny',
									Resource: stack,
									Action: 'cloudformation:CreateChangeSet',
									Condition: { Null: { 'cloudformation:ImportResourceTypes': 'false' } },
								},
								{
									Effect: 'Allow',
									Resource: stack,
									Action: 'cloudformation:DeleteChangeSet',
									Condition: nameCondition(['cdk-diff-change-set-*']),
								},
								{
									// 実行前に、実行ロールの実効権限がコードのポリシーだけで決まることを確かめるための読み取り。
									Effect: 'Allow',
									Resource: execution,
									Action: EXECUTION_ROLE_READ_ACTIONS,
								},
								{
									Effect: 'Allow',
									Resource: execution,
									Action: 'iam:PassRole',
									Condition: { StringEquals: { 'iam:PassedToService': 'cloudformation.amazonaws.com' } },
								},
								{
									Effect: 'Allow',
									Action: ['ssm:GetParameter', 'ssm:GetParameters'],
									Resource: bootstrapVersionParam,
								},
								{
									Effect: 'Allow',
									Action: 's3:GetObject',
									Resource: diffTemplateAssetObjects,
								},
								{
									Effect: 'Allow',
									Action: ['kms:Decrypt', 'kms:DescribeKey'],
									Resource: accountKmsKeys,
									Condition: s3ViaServiceCondition,
								},
							],
						},
					},
				],
			})

			new cdk.CfnOutput(this, 'GitHubCdkDiffRoleArn', {
				value: diffRole.attrArn,
				description: `Set as Environment variable AWS_CDK_DEPLOY_ROLE_ARN of ${target.diffGithubEnvironment}.`,
			})
			new cdk.CfnOutput(this, 'ProductionDiffFilePublishingRoleArn', {
				value: diffFilePublishingRole.attrArn,
				description: `Scoped S3 diff template publishing role assumed by ${target.diffRoleName}.`,
			})
			new cdk.CfnOutput(this, 'ProductionStackRoleArn', {
				value: stackRole.attrArn,
				description: `Scoped CloudFormation deploy change-set role assumed by ${target.roleName}.`,
			})
			new cdk.CfnOutput(this, 'ProductionDiffStackRoleArn', {
				value: diffStackRole.attrArn,
				description: `Scoped CloudFormation diff-only change-set role assumed by ${target.diffRoleName}.`,
			})
		}

		new cdk.CfnOutput(this, 'GitHubCdkDeployRoleArn', {
			value: role.attrArn,
			description: `Set as Environment variable AWS_CDK_DEPLOY_ROLE_ARN of ${target.githubEnvironment}.`,
		})
	}
}
