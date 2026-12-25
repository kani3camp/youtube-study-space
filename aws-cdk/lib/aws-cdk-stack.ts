import * as cdk from 'aws-cdk-lib'
import { Construct } from 'constructs'
import * as lambda from 'aws-cdk-lib/aws-lambda'
import * as iam from 'aws-cdk-lib/aws-iam'
import { Platform } from 'aws-cdk-lib/aws-ecr-assets'
import * as ecr_assets from 'aws-cdk-lib/aws-ecr-assets'
import * as ecs from 'aws-cdk-lib/aws-ecs'
import * as ec2 from 'aws-cdk-lib/aws-ec2'
import * as sfn from 'aws-cdk-lib/aws-stepfunctions'
import * as sfn_tasks from 'aws-cdk-lib/aws-stepfunctions-tasks'
import * as path from 'path'
import { aws_apigateway } from 'aws-cdk-lib'
import * as events from 'aws-cdk-lib/aws-events'
import * as targets from 'aws-cdk-lib/aws-events-targets'
import { PassthroughBehavior } from 'aws-cdk-lib/aws-apigateway'
import * as logs from 'aws-cdk-lib/aws-logs'
import { LambdaDestination } from 'aws-cdk-lib/aws-logs-destinations'
import * as cloudwatch from 'aws-cdk-lib/aws-cloudwatch'
import * as sns from 'aws-cdk-lib/aws-sns'
import * as subs from 'aws-cdk-lib/aws-sns-subscriptions'
import * as cw_actions from 'aws-cdk-lib/aws-cloudwatch-actions'
import * as scheduler from 'aws-cdk-lib/aws-scheduler'
import * as secretsmanager from 'aws-cdk-lib/aws-secretsmanager'

export type AwsCdkStackProps = cdk.StackProps & {
	systemDir?: string
}

const DEFAULT_SYSTEM_DIR = path.resolve(__dirname, '../../system')
const DOCKERFILE_LAMBDA = 'Dockerfile.lambda'
const DOCKERFILE_FARGATE = 'Dockerfile.fargate'
// ローカルQAの記録や導入済みツールを、イメージ作成用のコンテキストに含めない。
const LOCAL_CONTEXT_EXCLUDES = ['**/node_modules']
// Lambda と Fargate のビルド入力を分離し、片方の cmd 変更で他方の asset hash が変わらないようにする。
// 共通パッケージ（core/, internal/, go.mod, go.sum）は両方に含める。
const LAMBDA_CONTEXT_EXCLUDES = [
	...LOCAL_CONTEXT_EXCLUDES,
	'/cmd/batch',
	`/${DOCKERFILE_FARGATE}`,
]
const FARGATE_CONTEXT_EXCLUDES = [
	...LOCAL_CONTEXT_EXCLUDES,
	'/cmd/lambda',
	`/${DOCKERFILE_LAMBDA}`,
]

// 全 Lambda で同じ build context / Dockerfile / platform を共有しているため、CDK は
// 既に asset を de-dup している。ヘルパーは宣言の明確化とビルド時間の予測性向上を
// 目的とし、`entrypoint` だけを差し替える。`entrypoint` は Lambda imageConfig 側の
// 設定で asset fingerprint には寄与しないので、複数関数分の asset は 1 つに共有される。
const createLambdaImageCode = (systemDir: string, binaryName: string) =>
	lambda.DockerImageCode.fromImageAsset(systemDir, {
		file: DOCKERFILE_LAMBDA,
		exclude: LAMBDA_CONTEXT_EXCLUDES,
		platform: Platform.LINUX_AMD64,
		entrypoint: [`/app/${binaryName}`],
	})

export class AwsCdkStack extends cdk.Stack {
	constructor(scope: Construct, id: string, props?: AwsCdkStackProps) {
		const { systemDir = DEFAULT_SYSTEM_DIR, ...stackProps } = props ?? {}
		super(scope, id, stackProps)

		const alarmEmail = new cdk.CfnParameter(this, 'AlarmEmail', {
			type: 'String',
			default: '',
			description:
				'Optional email address for SNS subscription on AlarmsTopic (CloudWatch alarms). Confirm the subscription in email after deploy when specified.',
		})
		const hasAlarmEmail = new cdk.CfnCondition(this, 'HasAlarmEmail', {
			expression: cdk.Fn.conditionNot(
				cdk.Fn.conditionEquals(alarmEmail.valueAsString, ''),
			),
		})

		// =========================
		// Google Cloud authentication migration
		// =========================
		const googleCloudProject = new cdk.CfnParameter(
			this,
			'GoogleCloudProject',
			{
				type: 'String',
				default: '',
				description:
					'Google Cloud project ID used by AWS workloads authenticated through WIF.',
			},
		)
		const gcpWifAudience = new cdk.CfnParameter(this, 'GcpWifAudience', {
			type: 'String',
			default: '',
			description:
				'Full Workload Identity Federation provider audience.',
		})
		const gcpWifServiceAccountEmail = new cdk.CfnParameter(
			this,
			'GcpWifServiceAccountEmail',
			{
				type: 'String',
				default: '',
				description:
					'Google service account email impersonated through WIF.',
			},
		)
		const googleAuthEnvironment = {
			GOOGLE_CLOUD_PROJECT: googleCloudProject.valueAsString,
			GCP_WIF_AUDIENCE: gcpWifAudience.valueAsString,
			GCP_WIF_SERVICE_ACCOUNT_EMAIL: gcpWifServiceAccountEmail.valueAsString,
		}

		// =========================
		// Secrets Manager
		// =========================
		const openaiApiKeySecret = new secretsmanager.Secret(
			this,
			'YoutubeStudySpaceSecret',
			{
				secretName: 'youtube-study-space-secret',
				description: 'Youtube Study Space Secret',
			},
		)

		// =========================
		// ECS/Fargate: Daily Batch
		// =========================
		// VPC: Public Subnet のみ、NATなし（コスト最小）
		const vpc = new ec2.Vpc(this, 'BatchVpc', {
			natGateways: 0,
			subnetConfiguration: [
				{
					name: 'public',
					subnetType: ec2.SubnetType.PUBLIC,
				},
			],
		})

		// 最小限のegressのみ許可するSG
		const batchSecurityGroup = new ec2.SecurityGroup(
			this,
			'BatchSecurityGroup',
			{
				vpc,
				allowAllOutbound: false,
				description: 'Minimal egress for Fargate batch',
			},
		)
		// HTTPS (外部API/GCP等)
		batchSecurityGroup.addEgressRule(
			ec2.Peer.anyIpv4(),
			ec2.Port.tcp(443),
			'HTTPS to internet',
		)
		// VPC DNS リゾルバ (169.254.169.253) への TCP/UDP 53
		batchSecurityGroup.addEgressRule(
			ec2.Peer.ipv4('169.254.169.253/32'),
			ec2.Port.tcp(53),
			'DNS TCP to VPC resolver',
		)
		batchSecurityGroup.addEgressRule(
			ec2.Peer.ipv4('169.254.169.253/32'),
			ec2.Port.udp(53),
			'DNS UDP to VPC resolver',
		)
		// ECS Task メタデータ/credential (169.254.170.2:80)
		batchSecurityGroup.addEgressRule(
			ec2.Peer.ipv4('169.254.170.2/32'),
			ec2.Port.tcp(80),
			'ECS task metadata/credentials',
		)

		const cluster = new ecs.Cluster(this, 'BatchCluster', { vpc })

		const batchLogGroup = new logs.LogGroup(this, 'BatchLogGroup', {
			retention: logs.RetentionDays.INFINITE,
		})

		const batchImageAsset = new ecr_assets.DockerImageAsset(
			this,
			'BatchImage',
			{
				directory: systemDir,
				file: DOCKERFILE_FARGATE,
				exclude: FARGATE_CONTEXT_EXCLUDES,
				platform: Platform.LINUX_ARM64,
			},
		)

		const taskDefinition = new ecs.FargateTaskDefinition(
			this,
			'DailyBatchTaskDefinition',
			{
				cpu: 256,
				memoryLimitMiB: 512,
				runtimePlatform: {
					cpuArchitecture: ecs.CpuArchitecture.ARM64,
					operatingSystemFamily: ecs.OperatingSystemFamily.LINUX,
				},
			},
		)
		const batchContainer = taskDefinition.addContainer('daily-batch', {
			image: ecs.ContainerImage.fromDockerImageAsset(batchImageAsset),
			logging: ecs.LogDrivers.awsLogs({
				logGroup: batchLogGroup,
				streamPrefix: 'daily-batch',
			}),
			environment: {
				...googleAuthEnvironment,
				// ECS/Fargate でも AWS_REGION は基本入るが、念のため DEFAULT もセット
				AWS_REGION: cdk.Stack.of(this).region,
				AWS_DEFAULT_REGION: cdk.Stack.of(this).region,
			},
		})

		// SNS topic for CloudWatch alarms and subscription to Discord notify Lambda
		const alarmsTopic = new sns.Topic(this, 'AlarmsTopic', {
			displayName: 'youtube-study-space-alarms',
		})
		// Unified SNS consumer Lambda for all infra/app alerts
		const snsNotifyDiscordFunction = new lambda.DockerImageFunction(
			this,
			'sns_notify_discord',
			{
				functionName: 'sns_notify_discord',
				code: createLambdaImageCode(systemDir, 'sns_notify_discord'),
				timeout: cdk.Duration.seconds(30),
				reservedConcurrentExecutions: 1,
				environment: googleAuthEnvironment,
			},
		)
		alarmsTopic.addSubscription(
			new subs.LambdaSubscription(snsNotifyDiscordFunction),
		)
		const batchCompletionTopic = new sns.Topic(this, 'BatchCompletionTopic', {
			displayName: 'youtube-study-space-batch-completion',
		})
		batchCompletionTopic.addSubscription(
			new subs.LambdaSubscription(snsNotifyDiscordFunction),
		)
		const alarmEmailSubscription = new sns.CfnSubscription(
			this,
			'AlarmsTopicEmailSubscription',
			{
				topicArn: alarmsTopic.topicArn,
				protocol: 'email',
				endpoint: alarmEmail.valueAsString,
			},
		)
		alarmEmailSubscription.cfnOptions.condition = hasAlarmEmail

		// Helper to create a common Lambda Errors>0 alarm wired to SNS
		const createLambdaErrorAlarm = (
			fn: lambda.FunctionBase,
			id: string,
			description: string,
		) => {
			const alarm = new cloudwatch.Alarm(this, id, {
				metric: fn.metricErrors({
					statistic: 'sum',
					period: cdk.Duration.minutes(5),
				}),
				threshold: 0,
				evaluationPeriods: 1,
				comparisonOperator:
					cloudwatch.ComparisonOperator.GREATER_THAN_THRESHOLD,
				treatMissingData: cloudwatch.TreatMissingData.NOT_BREACHING,
				alarmDescription: description,
			})
			alarm.addAlarmAction(new cw_actions.SnsAction(alarmsTopic))
			return alarm
		}

		createLambdaErrorAlarm(
			snsNotifyDiscordFunction,
			'SnsNotifyDiscordErrorsAlarm',
			'Lambda sns_notify_discord errors > 0',
		)

		// 参照用の出力（後続PRでStep Functionsから使用）
		new cdk.CfnOutput(this, 'BatchClusterArn', {
			value: cluster.clusterArn,
			exportName: 'BatchClusterArn',
		})
		new cdk.CfnOutput(this, 'DailyBatchTaskDefinitionArn', {
			value: taskDefinition.taskDefinitionArn,
			exportName: 'DailyBatchTaskDefinitionArn',
		})
		new cdk.CfnOutput(this, 'BatchSecurityGroupId', {
			value: batchSecurityGroup.securityGroupId,
			exportName: 'BatchSecurityGroupId',
		})
		const publicSubnetIds = vpc.selectSubnets({
			subnetType: ec2.SubnetType.PUBLIC,
		}).subnetIds
		new cdk.CfnOutput(this, 'BatchPublicSubnetIds', {
			value: cdk.Fn.join(',', publicSubnetIds),
			exportName: 'BatchPublicSubnetIds',
		})
		new cdk.CfnOutput(this, 'BatchVpcId', {
			value: vpc.vpcId,
			exportName: 'BatchVpcId',
		})

		// =========================
		// Step Functions: Daily Batch Orchestration
		// =========================
		// RunTask.sync で Fargate タスクを直列実行（JOB=reset → update-rp → transfer-bq）
		const runTaskCommon: sfn_tasks.EcsRunTaskProps = {
			cluster: cluster,
			taskDefinition: taskDefinition,
			launchTarget: new sfn_tasks.EcsFargateLaunchTarget({
				platformVersion: ecs.FargatePlatformVersion.LATEST,
			}),
			assignPublicIp: true,
			securityGroups: [batchSecurityGroup],
			resultPath: sfn.JsonPath.DISCARD,
			integrationPattern: sfn.IntegrationPattern.RUN_JOB,
		}
		const batchProgressLogOnly = {
			name: 'BATCH_PROGRESS_LOG_ONLY',
			value: 'true',
		}

		const resetDailyTotalTask = new sfn_tasks.EcsRunTask(
			this,
			'reset-daily-total',
			{
				...runTaskCommon,
				containerOverrides: [
					{
						containerDefinition: batchContainer,
						environment: [
							{ name: 'JOB', value: 'reset-daily-total' },
							batchProgressLogOnly,
						],
					},
				],
			},
		)
		const updateRpTask = new sfn_tasks.EcsRunTask(this, 'update-rp', {
			...runTaskCommon,
			containerOverrides: [
				{
					containerDefinition: batchContainer,
					environment: [
						{ name: 'JOB', value: 'update-rp' },
						batchProgressLogOnly,
					],
				},
			],
		})
		const transferBqTask = new sfn_tasks.EcsRunTask(this, 'transfer-bq', {
			...runTaskCommon,
			containerOverrides: [
				{
					containerDefinition: batchContainer,
					environment: [
						{ name: 'JOB', value: 'transfer-bq' },
						batchProgressLogOnly,
					],
				},
			],
		})

		// Manual-run tasks must be separate instances (states cannot be reused across graphs)
		const manualResetDailyTotalTask = new sfn_tasks.EcsRunTask(
			this,
			'manual-reset-daily-total',
			{
				...runTaskCommon,
				containerOverrides: [
					{
						containerDefinition: batchContainer,
						environment: [{ name: 'JOB', value: 'reset-daily-total' }],
					},
				],
			},
		)
		const manualUpdateRpTask = new sfn_tasks.EcsRunTask(
			this,
			'manual-update-rp',
			{
				...runTaskCommon,
				containerOverrides: [
					{
						containerDefinition: batchContainer,
						environment: [{ name: 'JOB', value: 'update-rp' }],
					},
				],
			},
		)
		const manualTransferBqTask = new sfn_tasks.EcsRunTask(
			this,
			'manual-transfer-bq',
			{
				...runTaskCommon,
				containerOverrides: [
					{
						containerDefinition: batchContainer,
						environment: [{ name: 'JOB', value: 'transfer-bq' }],
					},
				],
			},
		)

		// 日付境界ずれ対策として 15 秒待ってから開始
		const wait15s = new sfn.Wait(this, 'wait-00:00:15', {
			time: sfn.WaitTime.duration(cdk.Duration.seconds(15)),
		})

		const notifyOnFailure = new sfn_tasks.SnsPublish(
			this,
			'notify-on-failure-sns',
			{
				topic: alarmsTopic,
				message: sfn.TaskInput.fromObject({
					workflow: 'daily-batch',
					executionArn: sfn.JsonPath.stringAt('$$.Execution.Id'),
					failure: sfn.JsonPath.objectAt('$.jobFailure'),
				}),
				subject: 'daily-batch failed',
				resultPath: sfn.JsonPath.DISCARD,
			},
		)
		notifyOnFailure.next(new sfn.Fail(this, 'daily-batch-job-failed'))

		const notifyOnSuccess = new sfn_tasks.SnsPublish(
			this,
			'notify-on-success-sns',
			{
				topic: batchCompletionTopic,
				subject: '日次バッチ完了',
				message: sfn.TaskInput.fromText('すべて正常に終了しました。'),
				resultPath: sfn.JsonPath.DISCARD,
			},
		)

		const definition = sfn.Chain.start(wait15s)
			.next(
				resetDailyTotalTask.addCatch(notifyOnFailure, {
					resultPath: '$.jobFailure',
				}),
			)
			.next(
				updateRpTask.addCatch(notifyOnFailure, {
					resultPath: '$.jobFailure',
				}),
			)
			.next(
				transferBqTask.addCatch(notifyOnFailure, {
					resultPath: '$.jobFailure',
				}),
			)
			.next(notifyOnSuccess)

		const dailyBatchStateMachine = new sfn.StateMachine(
			this,
			'daily-batch-sfn',
			{
				definitionBody: sfn.DefinitionBody.fromChainable(definition),
				tracingEnabled: false,
				logs: {
					destination: new logs.LogGroup(this, 'DailyBatchSfnLogs', {
						retention: logs.RetentionDays.INFINITE,
					}),
					level: sfn.LogLevel.ERROR,
				},
				timeout: cdk.Duration.hours(3),
			},
		)

		// CloudWatch alarm: Step Functions ExecutionsFailed > 0
		const failedMetric = dailyBatchStateMachine.metricFailed({
			statistic: 'sum',
			period: cdk.Duration.minutes(5),
		})
		const sfnFailedAlarm = new cloudwatch.Alarm(this, 'DailyBatchFailedAlarm', {
			metric: failedMetric,
			threshold: 0,
			evaluationPeriods: 1,
			comparisonOperator: cloudwatch.ComparisonOperator.GREATER_THAN_THRESHOLD,
			treatMissingData: cloudwatch.TreatMissingData.NOT_BREACHING,
			alarmDescription: 'Daily batch Step Functions failed executions > 0',
		})
		sfnFailedAlarm.addAlarmAction(new cw_actions.SnsAction(alarmsTopic))

		// NOTE: ステートマシン全体の timeout に達した実行は TIMED_OUT で終わる。各ジョブの Catch では
		// 受けられず、ExecutionsFailed ではなく ExecutionsTimedOut に数えられるため、別のアラームで知らせる。
		const timedOutMetric = dailyBatchStateMachine.metricTimedOut({
			statistic: 'sum',
			period: cdk.Duration.minutes(5),
		})
		const sfnTimedOutAlarm = new cloudwatch.Alarm(
			this,
			'DailyBatchTimedOutAlarm',
			{
				metric: timedOutMetric,
				threshold: 0,
				evaluationPeriods: 1,
				comparisonOperator:
					cloudwatch.ComparisonOperator.GREATER_THAN_THRESHOLD,
				treatMissingData: cloudwatch.TreatMissingData.NOT_BREACHING,
				alarmDescription: 'Daily batch Step Functions timed out executions > 0',
			},
		)
		sfnTimedOutAlarm.addAlarmAction(new cw_actions.SnsAction(alarmsTopic))

		new cdk.CfnOutput(this, 'DailyBatchStateMachineArn', {
			value: dailyBatchStateMachine.stateMachineArn,
			exportName: 'DailyBatchStateMachineArn',
		})

		// Manual one-off runners (no JSON input): 3 dedicated state machines
		// NOTE: 通知の本文は Catch が $.jobFailure に残した失敗の内容を参照する。ResultPath を DISCARD にすると
		// 参照先がなく、通知を送る前に実行が止まる。通知の後は、定時の日次バッチと同じく失敗で終わらせる。
		const manualResetNotify = new sfn_tasks.SnsPublish(
			this,
			'manual-reset-notify-on-failure',
			{
				topic: alarmsTopic,
				message: sfn.TaskInput.fromObject({
					workflow: 'manual-reset-daily-total',
					stateName: sfn.JsonPath.stringAt('$$.State.Name'),
					executionArn: sfn.JsonPath.stringAt('$$.Execution.Id'),
					failure: sfn.JsonPath.objectAt('$.jobFailure'),
				}),
				subject: 'manual-reset-daily-total failed',
				resultPath: sfn.JsonPath.DISCARD,
			},
		)
		manualResetNotify.next(new sfn.Fail(this, 'manual-reset-daily-total-job-failed'))
		const manualResetDefinition = manualResetDailyTotalTask.addCatch(
			manualResetNotify,
			{ resultPath: '$.jobFailure' },
		)
		const manualResetDailyTotalSfn = new sfn.StateMachine(
			this,
			'manual-reset-daily-total-sfn',
			{
				definitionBody: sfn.DefinitionBody.fromChainable(manualResetDefinition),
				tracingEnabled: false,
				logs: {
					destination: new logs.LogGroup(this, 'ManualResetDailyTotalSfnLogs', {
						retention: logs.RetentionDays.INFINITE,
					}),
					level: sfn.LogLevel.ERROR,
				},
				timeout: cdk.Duration.hours(3),
			},
		)
		new cdk.CfnOutput(this, 'ManualResetDailyTotalStateMachineArn', {
			value: manualResetDailyTotalSfn.stateMachineArn,
			exportName: 'ManualResetDailyTotalStateMachineArn',
		})

		const manualUpdateNotify = new sfn_tasks.SnsPublish(
			this,
			'manual-update-notify-on-failure',
			{
				topic: alarmsTopic,
				message: sfn.TaskInput.fromObject({
					workflow: 'manual-update-rp',
					stateName: sfn.JsonPath.stringAt('$$.State.Name'),
					executionArn: sfn.JsonPath.stringAt('$$.Execution.Id'),
					failure: sfn.JsonPath.objectAt('$.jobFailure'),
				}),
				subject: 'manual-update-rp failed',
				resultPath: sfn.JsonPath.DISCARD,
			},
		)
		manualUpdateNotify.next(new sfn.Fail(this, 'manual-update-rp-job-failed'))
		const manualUpdateDefinition = manualUpdateRpTask.addCatch(
			manualUpdateNotify,
			{ resultPath: '$.jobFailure' },
		)
		const manualUpdateRpSfn = new sfn.StateMachine(
			this,
			'manual-update-rp-sfn',
			{
				definitionBody: sfn.DefinitionBody.fromChainable(
					manualUpdateDefinition,
				),
				tracingEnabled: false,
				logs: {
					destination: new logs.LogGroup(this, 'ManualUpdateRpSfnLogs', {
						retention: logs.RetentionDays.INFINITE,
					}),
					level: sfn.LogLevel.ERROR,
				},
				timeout: cdk.Duration.hours(3),
			},
		)
		new cdk.CfnOutput(this, 'ManualUpdateRpStateMachineArn', {
			value: manualUpdateRpSfn.stateMachineArn,
			exportName: 'ManualUpdateRpStateMachineArn',
		})

		const manualTransferNotify = new sfn_tasks.SnsPublish(
			this,
			'manual-transfer-notify-on-failure',
			{
				topic: alarmsTopic,
				message: sfn.TaskInput.fromObject({
					workflow: 'manual-transfer-bq',
					stateName: sfn.JsonPath.stringAt('$$.State.Name'),
					executionArn: sfn.JsonPath.stringAt('$$.Execution.Id'),
					failure: sfn.JsonPath.objectAt('$.jobFailure'),
				}),
				subject: 'manual-transfer-bq failed',
				resultPath: sfn.JsonPath.DISCARD,
			},
		)
		manualTransferNotify.next(new sfn.Fail(this, 'manual-transfer-bq-job-failed'))
		const manualTransferDefinition = manualTransferBqTask.addCatch(
			manualTransferNotify,
			{ resultPath: '$.jobFailure' },
		)
		const manualTransferBqSfn = new sfn.StateMachine(
			this,
			'manual-transfer-bq-sfn',
			{
				definitionBody: sfn.DefinitionBody.fromChainable(
					manualTransferDefinition,
				),
				tracingEnabled: false,
				logs: {
					destination: new logs.LogGroup(this, 'ManualTransferBqSfnLogs', {
						retention: logs.RetentionDays.INFINITE,
					}),
					level: sfn.LogLevel.ERROR,
				},
				timeout: cdk.Duration.hours(3),
			},
		)
		new cdk.CfnOutput(this, 'ManualTransferBqStateMachineArn', {
			value: manualTransferBqSfn.stateMachineArn,
			exportName: 'ManualTransferBqStateMachineArn',
		})

		// EventBridge Scheduler: 00:00 JST (= UTC 15:00) → start_daily_batch Lambda
		const schedulerRole = new iam.Role(this, 'DailyBatchSchedulerRole', {
			assumedBy: new iam.ServicePrincipal('scheduler.amazonaws.com'),
		})
		// start_daily_batch Lambda to start SFN with idempotent name
		const startDailyBatchFunction = new lambda.DockerImageFunction(
			this,
			'start_daily_batch',
			{
				functionName: 'start_daily_batch',
				code: createLambdaImageCode(systemDir, 'start_daily_batch'),
				timeout: cdk.Duration.seconds(15),
				reservedConcurrentExecutions: 1,
				environment: {
					STATE_MACHINE_ARN: dailyBatchStateMachine.stateMachineArn,
				},
			},
		)
		startDailyBatchFunction.grantInvoke(schedulerRole)
		dailyBatchStateMachine.grantStartExecution(startDailyBatchFunction)

		new scheduler.CfnSchedule(
			this,
			'DailyBatchScheduler',
			{
				flexibleTimeWindow: { mode: 'OFF' },
				scheduleExpression: 'cron(0 15 * * ? *)',
				target: {
					arn: startDailyBatchFunction.functionArn,
					roleArn: schedulerRole.roleArn,
					retryPolicy: {
						maximumRetryAttempts: 0,
					},
				},
				name: 'daily-batch-00-00-jst',
				description: 'Start daily batch SFN with idempotent name',
				state: 'ENABLED',
			},
		)

		createLambdaErrorAlarm(
			startDailyBatchFunction,
			'StartDailyBatchErrorsAlarm',
			'Lambda start_daily_batch errors > 0',
		)

		// Lambda function
		const setDesiredMaxSeatsFunction = new lambda.DockerImageFunction(
			this,
			'set_desired_max_seats',
			{
				functionName: 'set_desired_max_seats',
				code: createLambdaImageCode(systemDir, 'set_desired_max_seats'),
				timeout: cdk.Duration.seconds(20),
				reservedConcurrentExecutions: undefined,
				environment: googleAuthEnvironment,
			},
		)
		createLambdaErrorAlarm(
			setDesiredMaxSeatsFunction,
			'SetDesiredMaxSeatsErrorsAlarm',
			'Lambda set_desired_max_seats errors > 0',
		)

		const youtubeOrganizeDatabaseFunction = new lambda.DockerImageFunction(
			this,
			'youtube_organize_database',
			{
				functionName: 'youtube_organize_database',
				code: createLambdaImageCode(systemDir, 'youtube_organize_database'),
				timeout: cdk.Duration.seconds(50),
				reservedConcurrentExecutions: 1,
				environment: googleAuthEnvironment,
			},
		)
		createLambdaErrorAlarm(
			youtubeOrganizeDatabaseFunction,
			'YoutubeOrganizeDatabaseErrorsAlarm',
			'Lambda youtube_organize_database errors > 0',
		)

		const checkLiveStreamStatusFunction = new lambda.DockerImageFunction(
			this,
			'check_live_stream_status',
			{
				functionName: 'check_live_stream_status',
				code: createLambdaImageCode(systemDir, 'check_live_stream_status'),
				timeout: cdk.Duration.seconds(20),
				reservedConcurrentExecutions: undefined,
				environment: googleAuthEnvironment,
			},
		)
		createLambdaErrorAlarm(
			checkLiveStreamStatusFunction,
			'CheckLiveStreamStatusErrorsAlarm',
			'Lambda check_live_stream_status errors > 0',
		)

		const updateWorkNameTrendFunction = new lambda.DockerImageFunction(
			this,
			'update_work_name_trend',
			{
				functionName: 'update_work_name_trend',
				code: createLambdaImageCode(systemDir, 'update_work_name_trend'),
				timeout: cdk.Duration.minutes(5),
				reservedConcurrentExecutions: 1,
				environment: {
					...googleAuthEnvironment,
					SECRET_NAME: openaiApiKeySecret.secretName,
				},
			},
		)
		openaiApiKeySecret.grantRead(updateWorkNameTrendFunction)
		createLambdaErrorAlarm(
			updateWorkNameTrendFunction,
			'UpdateWorkNameTrendErrorsAlarm',
			'Lambda update_work_name_trend errors > 0',
		)

		const errorLogNotifyDiscordFunction = new lambda.DockerImageFunction(
			this,
			'error_log_notify_discord',
			{
				functionName: 'error_log_notify_discord',
				code: createLambdaImageCode(systemDir, 'error_log_notify_discord'),
				timeout: cdk.Duration.seconds(30),
				environment: googleAuthEnvironment,
			},
		)
		createLambdaErrorAlarm(
			errorLogNotifyDiscordFunction,
			'ErrorLogNotifyDiscordErrorsAlarm',
			'Lambda error_log_notify_discord errors > 0',
		)

		const errorLogFilterPattern = logs.FilterPattern.stringValue(
			'$.level',
			'=',
			'ERROR',
		)

		const addErrorLogSubscriptionFilter = (
			constructId: string,
			targetFunction: lambda.Function,
		) => {
			new logs.SubscriptionFilter(this, constructId, {
				logGroup: targetFunction.logGroup,
				destination: new LambdaDestination(errorLogNotifyDiscordFunction),
				filterPattern: errorLogFilterPattern,
				filterName: 'error-level-to-discord',
			})
		}

		addErrorLogSubscriptionFilter(
			'StartDailyBatchErrorLogSubscription',
			startDailyBatchFunction,
		)
		addErrorLogSubscriptionFilter(
			'SetDesiredMaxSeatsErrorLogSubscription',
			setDesiredMaxSeatsFunction,
		)
		addErrorLogSubscriptionFilter(
			'YoutubeOrganizeDatabaseErrorLogSubscription',
			youtubeOrganizeDatabaseFunction,
		)
		addErrorLogSubscriptionFilter(
			'CheckLiveStreamStatusErrorLogSubscription',
			checkLiveStreamStatusFunction,
		)
		addErrorLogSubscriptionFilter(
			'UpdateWorkNameTrendErrorLogSubscription',
			updateWorkNameTrendFunction,
		)
		addErrorLogSubscriptionFilter(
			'SnsNotifyDiscordErrorLogSubscription',
			snsNotifyDiscordFunction,
		)

		// API Gateway用ロググループ
		const restApiLogAccessLogGroup = new logs.LogGroup(
			this,
			'RestApiLogAccessLogGroup',
			{
				retention: logs.RetentionDays.INFINITE,
			},
		)

		// API Gateway
		const restApi = new aws_apigateway.RestApi(
			this,
			'youtube-study-space-rest-api',
			{
				deployOptions: {
					stageName: 'default',
					// NOTE: 要求・応答の全文を実行ログに残さない。INFO は成功した要求も含む全イベントを
					// 記録するので、エラーだけを残す ERROR にする。成功した要求はアクセスログで追う。
					dataTraceEnabled: false,
					loggingLevel: aws_apigateway.MethodLoggingLevel.ERROR,
					accessLogDestination: new aws_apigateway.LogGroupLogDestination(
						restApiLogAccessLogGroup,
					),
					accessLogFormat: aws_apigateway.AccessLogFormat.clf(),
				},
				restApiName: 'youtube-study-space-rest-api',
				defaultMethodOptions: { apiKeyRequired: true },
				defaultCorsPreflightOptions: {
					allowOrigins: aws_apigateway.Cors.ALL_ORIGINS,
					allowMethods: aws_apigateway.Cors.ALL_METHODS,
					allowHeaders: aws_apigateway.Cors.DEFAULT_HEADERS,
					statusCode: 200,
				},
				cloudWatchRole: true,
			},
		)

		const apiKey = restApi.addApiKey('youtube-study-space-api-key', {
			apiKeyName: `youtube-study-space-api-key`,
		})

		// const plan = restApi.addUsagePlan("UsagePlan");
		const plan = restApi.addUsagePlan('UsagePlan', {
			name: `youtube-study-space`,
		})
		plan.addApiKey(apiKey)
		plan.addApiStage({ stage: restApi.deploymentStage })

		const apiSetDesiredMaxSeats = restApi.root.addResource(
			'set_desired_max_seats',
		)
		apiSetDesiredMaxSeats.addMethod(
			'POST',
			new aws_apigateway.LambdaIntegration(setDesiredMaxSeatsFunction, {
				passthroughBehavior: PassthroughBehavior.WHEN_NO_MATCH,
			}),
			{
				methodResponses: [
					{
						statusCode: '200',
						responseModels: {
							'application/json': aws_apigateway.Model.EMPTY_MODEL,
						},
						responseParameters: {
							'method.response.header.Access-Control-Allow-Origin': true,
						},
					},
				],
			},
		)

		// APIエンドポイントURLを出力
		new cdk.CfnOutput(this, 'ApiEndpointUrl', {
			value: restApi.url,
			description: 'The URL of the API Gateway endpoint',
			exportName: 'YoutubeStudySpaceApiEndpointUrl',
		})

		// EventBridge
		new events.Rule(this, '1minute', {
			schedule: events.Schedule.rate(cdk.Duration.minutes(1)),
			targets: [
				new targets.LambdaFunction(youtubeOrganizeDatabaseFunction, {
					retryAttempts: 0,
				}),
				new targets.LambdaFunction(checkLiveStreamStatusFunction, {
					retryAttempts: 0,
				}),
			],
		})

		new events.Rule(this, '15minutes', {
			schedule: events.Schedule.rate(cdk.Duration.minutes(15)),
			targets: [new targets.LambdaFunction(updateWorkNameTrendFunction)],
		})
	}
}
