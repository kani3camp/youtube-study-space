import { execFileSync } from 'node:child_process'
import * as cdk from 'aws-cdk-lib'
import * as iam from 'aws-cdk-lib/aws-iam'
import type { GitHubDeployTargets } from './github-deploy-targets'
import { productionRoles } from './github-deploy-targets'

export const PRODUCTION_EXECUTION_STACK_NAME = 'AwsCdkGitHubExecutionProd'

// 既存の画像 Lambda 7 本とその実行ロール。Custom Resource の provider とその実行ロールは含めない。
export const PRODUCTION_LAMBDA_TARGETS = [
	{
		logicalId: 'snsnotifydiscordF72A1D21',
		functionName: 'sns_notify_discord',
		serviceRoleLogicalId: 'snsnotifydiscordServiceRole388ECA04',
	},
	{
		logicalId: 'startdailybatchA334E498',
		functionName: 'start_daily_batch',
		serviceRoleLogicalId: 'startdailybatchServiceRoleF959402A',
	},
	{
		logicalId: 'setdesiredmaxseats77D5E3F2',
		functionName: 'set_desired_max_seats',
		serviceRoleLogicalId: 'setdesiredmaxseatsServiceRole7EF411E5',
	},
	{
		logicalId: 'youtubeorganizedatabase6FB356AB',
		functionName: 'youtube_organize_database',
		serviceRoleLogicalId: 'youtubeorganizedatabaseServiceRoleC9CE516B',
	},
	{
		logicalId: 'checklivestreamstatusEAC797E5',
		functionName: 'check_live_stream_status',
		serviceRoleLogicalId: 'checklivestreamstatusServiceRoleD94CA2B4',
	},
	{
		logicalId: 'updateworknametrend3D36A6F7',
		functionName: 'update_work_name_trend',
		serviceRoleLogicalId: 'updateworknametrendServiceRole001CD307',
	},
	{
		logicalId: 'errorlognotifydiscordD302659E',
		functionName: 'error_log_notify_discord',
		serviceRoleLogicalId: 'errorlognotifydiscordServiceRole2F5B3E55',
	},
] as const

export const PRODUCTION_BATCH_CLUSTER = {
	logicalId: 'BatchClusterA79F2586',
} as const

export const PRODUCTION_BATCH_TASK_DEFINITION = {
	logicalId: 'DailyBatchTaskDefinitionAEB1F48E',
	family: 'AwsCdkStackDailyBatchTaskDefinition4E62A151',
	executionRoleLogicalId: 'DailyBatchTaskDefinitionExecutionRole613A09FF',
	taskRoleLogicalId: 'DailyBatchTaskDefinitionTaskRole627BBAC2',
} as const

// DailyBatchTaskDefinition 置換時に CloudFormation が動的参照として再評価する 4 つの SFN インラインポリシー。
export const PRODUCTION_SFN_POLICIES = [
	{
		policyLogicalId: 'dailybatchsfnRoleDefaultPolicy8F5531A6',
		roleLogicalId: 'dailybatchsfnRoleAA7A1262',
	},
	{
		policyLogicalId: 'manualresetdailytotalsfnRoleDefaultPolicy4AE0ABDF',
		roleLogicalId: 'manualresetdailytotalsfnRoleAFA91DB2',
	},
	{
		policyLogicalId: 'manualupdaterpsfnRoleDefaultPolicyBF54487B',
		roleLogicalId: 'manualupdaterpsfnRole96C5FB84',
	},
	{
		policyLogicalId: 'manualtransferbqsfnRoleDefaultPolicy38A80C68',
		roleLogicalId: 'manualtransferbqsfnRole65B79FF5',
	},
] as const

export const PRODUCTION_SFN_TOPICS = [
	'AlarmsTopicABBEC356',
	'BatchCompletionTopic44B58221',
] as const

export const ALLOWED_PRODUCTION_LAMBDA_IDS: ReadonlySet<string> = new Set(
	PRODUCTION_LAMBDA_TARGETS.map((entry) => entry.logicalId),
)

export const ALLOWED_PRODUCTION_SFN_POLICY_IDS: ReadonlySet<string> = new Set(
	PRODUCTION_SFN_POLICIES.map((entry) => entry.policyLogicalId),
)

export type StackResourceSummary = {
	LogicalResourceId: string
	ResourceType: string
	PhysicalResourceId: string
	ResourceStatus: string
}

const HEALTHY_RESOURCE_STATUSES = new Set(['CREATE_COMPLETE', 'UPDATE_COMPLETE'])
const GENERATED_IAM_ROLE_NAME = /^AwsCdkStack-[A-Za-z0-9_+=,.@-]{1,52}$/
const GENERATED_ECS_CLUSTER_NAME = /^AwsCdkStack-[A-Za-z0-9_-]{1,243}$/

// 管理者が専用スタックを明示したときだけ、確認済み StackId で全ページを取得する。
export function readInventory(
	config: GitHubDeployTargets,
	profile = 'soraride-prod',
): StackResourceSummary[] {
	const target = config.targets.production
	const aws = (...args: string[]) =>
		JSON.parse(
			execFileSync(
				'aws',
				[...args, '--region', target.region, '--profile', profile, '--output', 'json', '--no-cli-pager'],
				{ encoding: 'utf8', stdio: ['ignore', 'pipe', 'pipe'] },
			),
		)
	const { Account } = aws('sts', 'get-caller-identity')
	if (Account !== target.account) {
		throw new Error('Unexpected inventory account')
	}
	const { Stacks } = aws('cloudformation', 'describe-stacks', '--stack-name', config.stackName)
	const id = Stacks?.[0]?.StackId as string | undefined
	const prefix = `arn:aws:cloudformation:${target.region}:${target.account}:stack/${config.stackName}/`
	if (
		!Array.isArray(Stacks) ||
		Stacks.length !== 1 ||
		!id?.startsWith(prefix) ||
		!/^[a-z0-9-]+$/.test(id.slice(prefix.length)) ||
		!['UPDATE_COMPLETE', 'CREATE_COMPLETE', 'UPDATE_ROLLBACK_COMPLETE'].includes(Stacks[0].StackStatus)
	) {
		throw new Error('Unexpected inventory stack')
	}
	const listed = aws('cloudformation', 'list-stack-resources', '--stack-name', id)
	if (listed.NextToken !== undefined || !Array.isArray(listed.StackResourceSummaries)) {
		throw new Error('Incomplete inventory response')
	}
	return listed.StackResourceSummaries as StackResourceSummary[]
}

export function executionStack(
	app: cdk.App,
	config: GitHubDeployTargets,
	resources: readonly StackResourceSummary[],
	bootstrapQualifier: string = cdk.DefaultStackSynthesizer.DEFAULT_QUALIFIER,
): cdk.Stack {
	const target = config.targets.production
	const { account, region } = target
	productionRoles(target)
	if (!/^[A-Za-z0-9_-]{1,10}$/.test(bootstrapQualifier)) {
		throw new Error('Unsupported CDK bootstrap qualifier')
	}

	const stack = new cdk.Stack(app, PRODUCTION_EXECUTION_STACK_NAME, {
		env: { account, region },
		synthesizer: new cdk.CliCredentialsStackSynthesizer({
			qualifier: bootstrapQualifier,
		}),
		description:
			'Least-privilege CloudFormation execution role and SFN permissions boundary for GitHub Actions production deploys.',
		analyticsReporting: false,
	})

	const findResource = (
		logicalId: string,
		expectedType: string,
		validatePhysicalId: (physicalId: string) => boolean,
	): string => {
		const matches = resources.filter((r) => r.LogicalResourceId === logicalId)
		const resource = matches[0]
		if (
			matches.length !== 1 ||
			resource.ResourceType !== expectedType ||
			!HEALTHY_RESOURCE_STATUSES.has(resource.ResourceStatus) ||
			typeof resource.PhysicalResourceId !== 'string' ||
			!validatePhysicalId(resource.PhysicalResourceId)
		) {
			throw new Error(`Unexpected inventory for ${logicalId}`)
		}
		return resource.PhysicalResourceId
	}

	const functionArns = PRODUCTION_LAMBDA_TARGETS.map(({ logicalId, functionName }) => {
		const physicalName = findResource(
			logicalId,
			'AWS::Lambda::Function',
			(physicalId) => physicalId === functionName,
		)
		return `arn:aws:lambda:${region}:${account}:function:${physicalName}`
	})
	const lambdaRoleArns = PRODUCTION_LAMBDA_TARGETS.map(({ serviceRoleLogicalId }) => {
		const physicalName = findResource(serviceRoleLogicalId, 'AWS::IAM::Role', (physicalId) =>
			GENERATED_IAM_ROLE_NAME.test(physicalId),
		)
		return `arn:aws:iam::${account}:role/${physicalName}`
	})

	const batchClusterName = findResource(
		PRODUCTION_BATCH_CLUSTER.logicalId,
		'AWS::ECS::Cluster',
		(physicalId) => GENERATED_ECS_CLUSTER_NAME.test(physicalId),
	)
	const batchClusterArn = `arn:aws:ecs:${region}:${account}:cluster/${batchClusterName}`

	const taskDefPrefix = `arn:aws:ecs:${region}:${account}:task-definition/${PRODUCTION_BATCH_TASK_DEFINITION.family}:`
	findResource(
		PRODUCTION_BATCH_TASK_DEFINITION.logicalId,
		'AWS::ECS::TaskDefinition',
		(physicalId) =>
			physicalId.startsWith(taskDefPrefix) && /^[1-9][0-9]*$/.test(physicalId.slice(taskDefPrefix.length)),
	)
	const ecsExecutionRoleArn = `arn:aws:iam::${account}:role/${findResource(
		PRODUCTION_BATCH_TASK_DEFINITION.executionRoleLogicalId,
		'AWS::IAM::Role',
		(physicalId) => GENERATED_IAM_ROLE_NAME.test(physicalId),
	)}`
	const ecsTaskRoleArn = `arn:aws:iam::${account}:role/${findResource(
		PRODUCTION_BATCH_TASK_DEFINITION.taskRoleLogicalId,
		'AWS::IAM::Role',
		(physicalId) => GENERATED_IAM_ROLE_NAME.test(physicalId),
	)}`

	const sfnRoleArns = PRODUCTION_SFN_POLICIES.map(({ policyLogicalId, roleLogicalId }) => {
		findResource(policyLogicalId, 'AWS::IAM::Policy', (physicalId) => physicalId.length > 0)
		const roleName = findResource(roleLogicalId, 'AWS::IAM::Role', (physicalId) =>
			GENERATED_IAM_ROLE_NAME.test(physicalId),
		)
		return `arn:aws:iam::${account}:role/${roleName}`
	})

	const topicPrefix = `arn:aws:sns:${region}:${account}:AwsCdkStack-`
	const sfnTopicArns = PRODUCTION_SFN_TOPICS.map((logicalId) =>
		findResource(
			logicalId,
			'AWS::SNS::Topic',
			(physicalId) =>
				physicalId.startsWith(topicPrefix) &&
				/^[A-Za-z0-9_-]+$/.test(physicalId.slice(topicPrefix.length)),
		),
	)

	// 4 つの SFN ロールに設定する Permissions Boundary。
	// ExecutionRole の iam:PutRolePolicy はこの境界が付いた 4 ロールだけに制限し、
	// インラインポリシー書き換えによる権限昇格を AWS IAM 側でも上限で塞ぐ。
	const sfnBoundary = new iam.CfnManagedPolicy(stack, 'SfnRolePermissionsBoundary', {
		managedPolicyName: target.sfnBoundaryPolicyName,
		description: `Permissions boundary for the 4 Step Functions roles of ${config.stackName}.`,
		policyDocument: {
			Version: '2012-10-17',
			Statement: [
				{
					Effect: 'Allow',
					Action: 'ecs:RunTask',
					Resource: `${taskDefPrefix}*`,
				},
				{
					Effect: 'Allow',
					Action: [
						'ecs:DescribeTasks',
						'ecs:StopTask',
						'logs:CreateLogDelivery',
						'logs:DeleteLogDelivery',
						'logs:DescribeLogGroups',
						'logs:DescribeResourcePolicies',
						'logs:GetLogDelivery',
						'logs:ListLogDeliveries',
						'logs:PutResourcePolicy',
						'logs:UpdateLogDelivery',
					],
					Resource: '*',
					Condition: { StringEquals: { 'aws:RequestedRegion': region } },
				},
				{
					Effect: 'Allow',
					Action: 'iam:PassRole',
					Resource: [ecsExecutionRoleArn, ecsTaskRoleArn],
					Condition: { StringEquals: { 'iam:PassedToService': 'ecs-tasks.amazonaws.com' } },
				},
				{
					Effect: 'Allow',
					Action: ['events:DescribeRule', 'events:PutRule', 'events:PutTargets'],
					Resource: `arn:aws:events:${region}:${account}:rule/StepFunctionsGetEventsForECSTaskRule`,
				},
				{
					Effect: 'Allow',
					Action: 'sns:Publish',
					Resource: sfnTopicArns,
				},
			],
		},
	})

	const executionRole = new iam.CfnRole(stack, 'ExecutionRole', {
		roleName: target.executionRoleName,
		description: `Least-privilege CloudFormation execution role for ${config.stackName} Lambda/batch image updates.`,
		assumeRolePolicyDocument: {
			Version: '2012-10-17',
			Statement: [
				{
					Effect: 'Allow',
					Action: 'sts:AssumeRole',
					Principal: { Service: 'cloudformation.amazonaws.com' },
					Condition: {
						StringEquals: { 'aws:SourceAccount': account },
						ArnLike: {
							'aws:SourceArn': `arn:aws:cloudformation:${region}:${account}:stack/${config.stackName}/*`,
						},
					},
				},
			],
		},
		policies: [
			{
				policyName: 'UpdateLambdaAndBatchImagesOnly',
				policyDocument: {
					Version: '2012-10-17',
					Statement: [
						{
							Effect: 'Allow',
							Resource: functionArns,
							Action: [
								'lambda:GetFunction',
								'lambda:GetFunctionConfiguration',
								'lambda:GetFunctionCodeSigningConfig',
								'lambda:GetFunctionRecursionConfig',
								'lambda:GetRuntimeManagementConfig',
								'lambda:GetFunctionScalingConfig',
								'lambda:UpdateFunctionConfiguration',
								'lambda:UpdateFunctionCode',
							],
						},
						{
							Effect: 'Allow',
							Resource: lambdaRoleArns,
							Action: 'iam:PassRole',
							Condition: { StringEquals: { 'iam:PassedToService': 'lambda.amazonaws.com' } },
						},
						{
							Effect: 'Allow',
							Action: ['ecr:BatchGetImage', 'ecr:GetDownloadUrlForLayer'],
							Resource: `arn:aws:ecr:${region}:${account}:repository/cdk-${bootstrapQualifier}-container-assets-${account}-${region}`,
						},
						{
							// AwsCdkStack は DefaultStackSynthesizer が付ける BootstrapVersion パラメータ
							// （AWS::SSM::Parameter::Value<String>, /cdk-bootstrap/<qualifier>/version）を持ち、
							// CloudFormation は変更セット作成時に指定実行ロール（このロール）で SSM パラメータ値を
							// 解決する。UsePreviousValue を指定しても最新値を読み直すため、変更セット作成ごとに必要。
							// テンプレートに {{resolve:ssm:...}} 動的参照はなく、実行時は変更セット作成時の値を
							// 使うため、GetParameter（動的参照用）や広いリソースは許可しない。
							Effect: 'Allow',
							Action: 'ssm:GetParameters',
							Resource: `arn:aws:ssm:${region}:${account}:parameter/cdk-bootstrap/${bootstrapQualifier}/version`,
						},
						{
							// Output BatchSecurityGroupId の Fn::GetAtt(GroupId) 評価に必要な読み取り。
							Effect: 'Allow',
							Action: 'ec2:DescribeSecurityGroups',
							Resource: '*',
							Condition: { StringEquals: { 'aws:RequestedRegion': region } },
						},
						{
							// Output BatchClusterArn の Fn::GetAtt(Arn) 評価は対象クラスタだけに限定する。
							Effect: 'Allow',
							Action: 'ecs:DescribeClusters',
							Resource: [batchClusterArn],
						},
						{
							// RegisterTaskDefinition と ListTagsForResource は対象バッチのファミリー ARN に限定する。
							Effect: 'Allow',
							Action: ['ecs:RegisterTaskDefinition', 'ecs:ListTagsForResource'],
							Resource: `${taskDefPrefix}*`,
						},
						{
							// AWS::ECS::TaskDefinition の create ハンドラはタスク定義登録時に ecs:TagResource を
							// 要求するため、対象ファミリー ARN かつ RegisterTaskDefinition 経由に限定して許可する。
							Effect: 'Allow',
							Action: 'ecs:TagResource',
							Resource: `${taskDefPrefix}*`,
							Condition: { StringEquals: { 'ecs:CreateAction': 'RegisterTaskDefinition' } },
						},
						{
							// AWS IAM の仕様上、DescribeTaskDefinition と DeregisterTaskDefinition は
							// task-definition ARN でのリソース絞り込みに非対応のため、リージョン条件付き "*" とする。
							Effect: 'Allow',
							Action: ['ecs:DescribeTaskDefinition', 'ecs:DeregisterTaskDefinition'],
							Resource: '*',
							Condition: { StringEquals: { 'aws:RequestedRegion': region } },
						},
						{
							Effect: 'Allow',
							Resource: [ecsExecutionRoleArn, ecsTaskRoleArn],
							Action: 'iam:PassRole',
							Condition: { StringEquals: { 'iam:PassedToService': 'ecs-tasks.amazonaws.com' } },
						},
						{
							// Lambda・TaskDefinition・SFN Policy の Role: Fn::GetAtt(Arn) 評価に必要な読み取り。
							Effect: 'Allow',
							Resource: [ecsExecutionRoleArn, ecsTaskRoleArn, ...lambdaRoleArns],
							Action: 'iam:GetRole',
						},
						{
							Effect: 'Allow',
							Resource: sfnRoleArns,
							Action: 'iam:PutRolePolicy',
							Condition: { ArnEquals: { 'iam:PermissionsBoundary': sfnBoundary.ref } },
						},
						{
							Effect: 'Allow',
							Resource: sfnRoleArns,
							Action: 'iam:GetRolePolicy',
						},
						// 許可対象の 7 Lambda はすべてコンテナイメージ形式で Layer / VPC を使わない。
						// UpdateFunctionConfiguration による多層防御として、各条件キーが 1 つでも指定されたら拒否する
						// （IAM の Condition は AND 評価のためキーごとに別 Deny ステートメントへ分ける）。
						{
							Effect: 'Deny',
							Action: 'lambda:UpdateFunctionConfiguration',
							Resource: '*',
							Condition: { Null: { 'lambda:Layer': 'false' } },
						},
						{
							Effect: 'Deny',
							Action: 'lambda:UpdateFunctionConfiguration',
							Resource: '*',
							Condition: { Null: { 'lambda:VpcIds': 'false' } },
						},
						{
							Effect: 'Deny',
							Action: 'lambda:UpdateFunctionConfiguration',
							Resource: '*',
							Condition: { Null: { 'lambda:SubnetIds': 'false' } },
						},
						{
							Effect: 'Deny',
							Action: 'lambda:UpdateFunctionConfiguration',
							Resource: '*',
							Condition: { Null: { 'lambda:SecurityGroupIds': 'false' } },
						},
					],
				},
			},
		],
	})

	new cdk.CfnOutput(stack, 'ExecutionRoleArn', {
		value: executionRole.attrArn,
		description: `Assign as CloudFormation RoleARN of ${config.stackName} before enabling GitHub Actions production deploys.`,
	})
	new cdk.CfnOutput(stack, 'SfnRolePermissionsBoundaryArn', {
		value: sfnBoundary.ref,
		description: 'Attach as PermissionsBoundary on the 4 Step Functions roles of AwsCdkStack.',
	})

	return stack
}
