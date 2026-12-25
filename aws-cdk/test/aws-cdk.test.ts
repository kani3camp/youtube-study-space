import * as fs from 'node:fs'
import * as os from 'node:os'
import * as path from 'node:path'

import * as cdk from 'aws-cdk-lib'
import { Match, Template } from 'aws-cdk-lib/assertions'

import { AwsCdkStack } from '../lib/aws-cdk-stack'
import { deepFreeze } from './support/deep-freeze'

const REPO_SYSTEM_DIR = path.resolve(__dirname, '../../system')

// 合成は重いので 1 回だけ行い、テスト間で共有する。書き換えが他のテストへ影響しないよう凍結する。
const synthesizeTemplate = () => {
	const app = new cdk.App()
	const stack = new AwsCdkStack(app, 'TestStack')

	return Template.fromJSON(deepFreeze(Template.fromStack(stack).toJSON()))
}

// Step Functions の Catch の ResultPath と Parameters のうち、このスタックが使う形だけを再現する。
const applyResultPath = (input: object, output: object, resultPath: string | null = '$'): object => {
	if (resultPath === null) return input
	if (resultPath === '$') return output
	const [, key] = /^\$\.(\w+)$/.exec(resultPath) ?? []
	if (key === undefined) throw new Error(`Unsupported ResultPath: ${resultPath}`)
	return { ...input, [key]: output }
}

const resolvePayload = (payload: Record<string, string>, input: object, context: object) =>
	Object.fromEntries(
		Object.entries(payload).map(([key, value]) => {
			if (!key.endsWith('.$')) return [key, value]
			const [root, ...keys] = value.split('.')
			let resolved: unknown = root === '$$' ? context : input
			for (const name of keys) {
				if (resolved === null || typeof resolved !== 'object' || !(name in resolved)) {
					throw new Error(`Unresolved path: ${value}`)
				}
				resolved = (resolved as Record<string, unknown>)[name]
			}
			return [key.slice(0, -2), resolved]
		}),
	)

describe('AwsCdkStack', () => {
	const template = synthesizeTemplate()
	const allResources = template.toJSON().Resources as Record<
		string,
		{
			Type: string
			Properties?: {
				RetentionInDays?: number
			}
		}
	>

	const stateMachineDefinitions = Object.values(
		template.findResources('AWS::StepFunctions::StateMachine'),
	).map(({ Properties }) => {
		const [separator, parts] = Properties.DefinitionString['Fn::Join'] as [
			string,
			Array<string | { Ref?: string }>,
		]
		return JSON.parse(
			parts
				.map((part) => {
					if (typeof part === 'string') return part
					if (part.Ref === 'AWS::Partition') return 'aws'
					return part.Ref ?? 'resource-arn'
				})
				.join(separator),
		)
	})

	test('keeps the daily batch schedule invariant', () => {
		template.hasResourceProperties('AWS::Scheduler::Schedule', {
			Name: 'daily-batch-00-00-jst',
			ScheduleExpression: 'cron(0 15 * * ? *)',
			State: 'ENABLED',
			FlexibleTimeWindow: {
				Mode: 'OFF',
			},
			Target: {
				RetryPolicy: {
					MaximumRetryAttempts: 0,
				},
			},
		})
	})

	test('publishes one Discord completion only after all scheduled batch jobs succeed', () => {
		const completionTopic = template.getResourceId('AWS::SNS::Topic', {
			Properties: { DisplayName: 'youtube-study-space-batch-completion' },
		})
		const notifier = template.getResourceId('AWS::Lambda::Function', {
			Properties: { FunctionName: 'sns_notify_discord' },
		})
		const completionSubscriptions = template.findResources('AWS::SNS::Subscription', {
			Properties: { TopicArn: { Ref: completionTopic } },
		})
		expect(Object.values(completionSubscriptions)).toMatchObject([
			{ Properties: { Protocol: 'lambda', Endpoint: { 'Fn::GetAtt': [notifier, 'Arn'] } } },
		])

		const jobs = ['reset-daily-total', 'update-rp', 'transfer-bq']
		const daily = stateMachineDefinitions.find(({ StartAt }) => StartAt === 'wait-00:00:15')
		expect(daily.States[daily.StartAt].Next).toBe(jobs[0])
		const successState = 'notify-on-success-sns'
		for (const [index, job] of jobs.entries()) {
			expect(daily.States[job]).toMatchObject({
				Type: 'Task',
				Resource: 'arn:aws:states:::ecs:runTask.sync',
				Next: jobs[index + 1] ?? successState,
				Catch: [{
					ErrorEquals: ['States.ALL'],
					ResultPath: '$.jobFailure',
					Next: 'notify-on-failure-sns',
				}],
				Parameters: {
					Overrides: {
						ContainerOverrides: [{
							Name: 'daily-batch',
							Environment: [
								{ Name: 'JOB', Value: job },
								{ Name: 'BATCH_PROGRESS_LOG_ONLY', Value: 'true' },
							],
						}],
					},
				},
			})
		}
		expect(daily.States[successState]).toMatchObject({
			Type: 'Task',
			Resource: 'arn:aws:states:::sns:publish',
			End: true,
			Parameters: {
				TopicArn: completionTopic,
				Subject: '日次バッチ完了',
				Message: 'すべて正常に終了しました。',
			},
		})
		expect(daily.States[daily.States['notify-on-failure-sns'].Next]).toMatchObject({ Type: 'Fail' })
		for (const { States } of stateMachineDefinitions.filter((machine) => machine !== daily)) {
			expect(JSON.stringify(States)).not.toContain(completionTopic)
			expect(JSON.stringify(States)).not.toContain('BATCH_PROGRESS_LOG_ONLY')
		}
	})

	test.each(['ExecutionsFailed', 'ExecutionsTimedOut'])(
		'notifies AlarmsTopic when the scheduled daily batch reports %s',
		(metricName) => {
			const alarmsTopic = template.getResourceId('AWS::SNS::Topic', {
				Properties: { DisplayName: 'youtube-study-space-alarms' },
			})
			const { Value: dailyBatchArn } = Object.values(
				template.findOutputs('DailyBatchStateMachineArn'),
			)[0]
			template.hasResourceProperties('AWS::CloudWatch::Alarm', {
				Namespace: 'AWS/States',
				MetricName: metricName,
				Dimensions: [{ Name: 'StateMachineArn', Value: dailyBatchArn }],
				Statistic: 'Sum',
				Period: 300,
				EvaluationPeriods: 1,
				Threshold: 0,
				ComparisonOperator: 'GreaterThanThreshold',
				TreatMissingData: 'notBreaching',
				AlarmActions: [{ Ref: alarmsTopic }],
			})
		},
	)

	test('disables retry for all 1 minute rule targets', () => {
		const resources = template.toJSON().Resources as Record<
			string,
			{
				Type: string
				Properties?: {
					ScheduleExpression?: string
					Targets?: Array<{
						RetryPolicy?: {
							MaximumRetryAttempts?: number
						}
					}>
				}
			}
		>
		const oneMinuteRules = Object.values(resources).filter(
			(resource) =>
				resource.Type === 'AWS::Events::Rule' &&
				resource.Properties?.ScheduleExpression === 'rate(1 minute)',
		)
		expect(oneMinuteRules).toHaveLength(1)
		const [oneMinuteRule] = oneMinuteRules
		const targets = oneMinuteRule?.Properties?.Targets

		expect(oneMinuteRule).toBeDefined()
		expect(targets).toBeDefined()
		expect(targets).toHaveLength(2)
		for (const target of targets ?? []) {
			expect(target.RetryPolicy).toEqual({
				MaximumRetryAttempts: 0,
			})
		}
	})

	describe.each([
		['manual-reset-daily-total', 'manual-reset-notify-on-failure'],
		['manual-update-rp', 'manual-update-notify-on-failure'],
		['manual-transfer-bq', 'manual-transfer-notify-on-failure'],
	])('%s state machine', (job, notify) => {
		const { States } = stateMachineDefinitions.find(({ StartAt }) => StartAt === job)

		test('publishes the job failure to AlarmsTopic and then fails the execution', () => {
			const alarmsTopic = template.getResourceId('AWS::SNS::Topic', {
				Properties: { DisplayName: 'youtube-study-space-alarms' },
			})
			expect(States[job]).toMatchObject({
				Type: 'Task',
				End: true,
				Catch: [{ ErrorEquals: ['States.ALL'], ResultPath: '$.jobFailure', Next: notify }],
			})
			expect(States[notify]).toMatchObject({
				Type: 'Task',
				Resource: 'arn:aws:states:::sns:publish',
				Parameters: { TopicArn: alarmsTopic, Subject: `${job} failed` },
			})
			expect(States[States[notify].Next]).toEqual({ Type: 'Fail' })
		})

		// パスが 1 つでも解決できないと、Step Functions は通知を送る前に実行を止める。
		// Cause は必ず付くとは限らないため、ない場合も確かめる。
		test.each([
			['with a cause', { Error: 'States.TaskFailed', Cause: '{"StoppedReason":"Essential container in task exited"}' }],
			['without a cause', { Error: 'States.TaskFailed' }],
		])('resolves the notification for an empty input and an error %s', (_name, errorOutput) => {
			const context = { State: { Name: notify }, Execution: { Id: 'execution-arn' } }
			const input = applyResultPath({}, errorOutput, States[job].Catch[0].ResultPath)
			expect(resolvePayload(States[notify].Parameters.Message, input, context)).toEqual({
				workflow: job,
				stateName: notify,
				executionArn: 'execution-arn',
				failure: errorOutput,
			})
		})
	})

	test('keeps API Gateway protected by an API key', () => {
		template.hasResourceProperties('AWS::ApiGateway::Method', {
			HttpMethod: 'POST',
			ApiKeyRequired: true,
			Integration: {
				Type: 'AWS_PROXY',
			},
		})
		template.hasOutput('ApiEndpointUrl', {})
	})

	test('API Gateway logs errors and access without full request and response data', () => {
		const stages = Object.values(template.findResources('AWS::ApiGateway::Stage'))
		expect(stages).toHaveLength(1)
		// メソッド単位の上書きで全文の記録が戻ることも防ぐため、設定全体を比べる。
		expect(stages[0].Properties.MethodSettings).toEqual([
			{
				HttpMethod: '*',
				ResourcePath: '/*',
				DataTraceEnabled: false,
				LoggingLevel: 'ERROR',
			},
		])
		expect(stages[0].Properties.AccessLogSetting).toEqual({
			DestinationArn: {
				'Fn::GetAtt': [expect.stringMatching(/^RestApiLogAccessLogGroup/), 'Arn'],
			},
			Format: expect.any(String),
		})
	})

	test('keeps the Fargate task definition runtime invariant', () => {
		template.hasResourceProperties('AWS::ECS::TaskDefinition', {
			Cpu: '256',
			Memory: '512',
			RuntimePlatform: {
				CpuArchitecture: 'ARM64',
				OperatingSystemFamily: 'LINUX',
			},
		})
	})

	test('exposes the required batch outputs', () => {
		template.hasOutput('BatchClusterArn', {})
		template.hasOutput('DailyBatchTaskDefinitionArn', {})
		template.hasOutput('BatchSecurityGroupId', {})
		template.hasOutput('BatchVpcId', {})
		template.hasOutput('DailyBatchStateMachineArn', {})
		template.hasOutput(
			'BatchPublicSubnetIds',
			Match.objectLike({
				Export: {
					Name: 'BatchPublicSubnetIds',
				},
			}),
		)
	})

	test('keeps all CloudWatch log groups at infinite retention', () => {
		const logGroups = Object.values(allResources).filter(
			(resource) => resource.Type === 'AWS::Logs::LogGroup',
		)

		expect(logGroups.length).toBeGreaterThan(0)
		for (const logGroup of logGroups) {
			expect(logGroup.Properties?.RetentionInDays).toBeUndefined()
		}
	})

	test('defines AlarmEmail template parameter for SNS email backstop', () => {
		template.hasParameter('AlarmEmail', { Type: 'String', Default: '' })
	})

	test('defines WIF parameters and propagates them to Google Cloud workloads', () => {
		template.hasParameter('GoogleCloudProject', { Type: 'String', Default: '' })
		template.hasParameter('GcpWifAudience', { Type: 'String', Default: '' })
		template.hasParameter('GcpWifServiceAccountEmail', {
			Type: 'String',
			Default: '',
		})

		const json = template.toJSON() as {
			Resources?: Record<
				string,
				{
					Type?: string
					Properties?: {
						FunctionName?: string
						Environment?: {
							Variables?: Record<string, unknown>
						}
					}
				}
			>
		}
		const credentialUsingLambdas = new Set([
			'sns_notify_discord',
			'set_desired_max_seats',
			'youtube_organize_database',
			'check_live_stream_status',
			'update_work_name_trend',
			'error_log_notify_discord',
		])
		const lambdaResources = Object.values(json.Resources ?? {}).filter(
			(resource) =>
				resource.Type === 'AWS::Lambda::Function' &&
				credentialUsingLambdas.has(resource.Properties?.FunctionName ?? ''),
		)
		expect(lambdaResources).toHaveLength(credentialUsingLambdas.size)
		for (const resource of lambdaResources) {
			expect(resource.Properties?.Environment?.Variables).toEqual(
				expect.objectContaining({
					GOOGLE_CLOUD_PROJECT: { Ref: 'GoogleCloudProject' },
					GCP_WIF_AUDIENCE: { Ref: 'GcpWifAudience' },
					GCP_WIF_SERVICE_ACCOUNT_EMAIL: {
						Ref: 'GcpWifServiceAccountEmail',
					},
				}),
			)
		}

		template.hasResourceProperties('AWS::ECS::TaskDefinition', {
			ContainerDefinitions: Match.arrayWith([
				Match.objectLike({
					Environment: Match.arrayWith([
						{
							Name: 'GOOGLE_CLOUD_PROJECT',
							Value: { Ref: 'GoogleCloudProject' },
						},
						{
							Name: 'GCP_WIF_AUDIENCE',
							Value: { Ref: 'GcpWifAudience' },
						},
						{
							Name: 'GCP_WIF_SERVICE_ACCOUNT_EMAIL',
							Value: { Ref: 'GcpWifServiceAccountEmail' },
						},
					]),
				}),
			]),
		})
	})

	test('removes legacy DynamoDB credential reads and gateway endpoint', () => {
		const json = template.toJSON() as {
			Resources?: Record<
				string,
				{
					Type?: string
					Properties?: {
						ServiceName?: unknown
					}
				}
			>
		}
		const resources = json.Resources ?? {}
		const serialized = JSON.stringify(resources)

		expect(serialized).not.toContain('dynamodb:GetItem')
		expect(serialized).not.toContain('arn:aws:dynamodb:*:*:table/secrets')

		const dynamodbGatewayEndpoints = Object.values(resources).filter(
			(resource) =>
				resource.Type === 'AWS::EC2::VPCEndpoint' &&
				JSON.stringify(resource.Properties?.ServiceName).includes('dynamodb'),
		)
		expect(dynamodbGatewayEndpoints).toHaveLength(0)
	})

	test('subscribes AlarmsTopic to email and Lambda notifier', () => {
		const json = template.toJSON() as {
			Conditions?: Record<string, unknown>
			Resources?: Record<
				string,
				{
					Type?: string
					Condition?: string
					Properties?: { Protocol?: string }
				}
			>
		}
		const alarmsTopic = template.getResourceId('AWS::SNS::Topic', {
			Properties: { DisplayName: 'youtube-study-space-alarms' },
		})
		const subs = template.findResources('AWS::SNS::Subscription', {
			Properties: { TopicArn: { Ref: alarmsTopic } },
		})
		expect(Object.keys(subs).length).toBe(2)
		expect(json.Conditions).toHaveProperty('HasAlarmEmail')
		template.hasResourceProperties('AWS::SNS::Subscription', {
			Protocol: 'email',
		})
		template.hasResourceProperties('AWS::SNS::Subscription', {
			Protocol: 'lambda',
		})
		const emailSubscription = Object.values(json.Resources ?? {}).find(
			(resource) =>
				resource.Type === 'AWS::SNS::Subscription' &&
				resource.Properties?.Protocol === 'email',
		)
		expect(emailSubscription?.Condition).toBe('HasAlarmEmail')
	})

	test('creates error_log_notify_discord Lambda and target ERROR subscription filters', () => {
		const json = template.toJSON() as {
			Resources?: Record<
				string,
				{
					Type?: string
					Properties?: {
						FunctionName?: string
						Principal?: string
					}
				}
			>
		}
		const resources = json.Resources ?? {}
		const lambdaNames = Object.values(resources)
			.filter((r) => r.Type === 'AWS::Lambda::Function')
			.map((r) => r.Properties?.FunctionName)
		expect(lambdaNames).toContain('error_log_notify_discord')

		const filters = Object.values(resources).filter(
			(r) => r.Type === 'AWS::Logs::SubscriptionFilter',
		)
		const filterIds = Object.entries(resources)
			.filter(([, r]) => r.Type === 'AWS::Logs::SubscriptionFilter')
			.map(([id]) => id)
		const expectedFilterIdPrefixes = [
			'StartDailyBatchErrorLogSubscription',
			'SetDesiredMaxSeatsErrorLogSubscription',
			'YoutubeOrganizeDatabaseErrorLogSubscription',
			'CheckLiveStreamStatusErrorLogSubscription',
			'UpdateWorkNameTrendErrorLogSubscription',
			'SnsNotifyDiscordErrorLogSubscription',
		]
		expect(filters.length).toBeGreaterThanOrEqual(
			expectedFilterIdPrefixes.length,
		)
		for (const expectedPrefix of expectedFilterIdPrefixes) {
			expect(filterIds.some((id) => id.startsWith(expectedPrefix))).toBe(true)
		}
		expect(
			filterIds.some((id) =>
				id.startsWith('ErrorLogNotifyDiscordErrorLogSubscription'),
			),
		).toBe(false)

		const logRetentionCustomResources = Object.values(resources).filter(
			(r) => r.Type === 'Custom::LogRetention',
		)
		expect(logRetentionCustomResources.length).toBeGreaterThanOrEqual(6)

		const logsInvokePerms = Object.values(resources).filter(
			(r) =>
				r.Type === 'AWS::Lambda::Permission' &&
				r.Properties?.Principal === 'logs.amazonaws.com',
		)
		expect(logsInvokePerms.length).toBeGreaterThanOrEqual(3)
	})

	test('every Lambda function has an Errors > 0 alarm wired to AWS/Lambda metric', () => {
		const json = template.toJSON() as {
			Resources?: Record<
				string,
				{
					Type?: string
					Properties?: {
						FunctionName?: string
						MetricName?: string
						Namespace?: string
						Threshold?: number
						ComparisonOperator?: string
						Dimensions?: Array<{ Name?: string; Value?: unknown }>
					}
				}
			>
		}
		const resources = json.Resources ?? {}

		// 対象 Lambda: スタックで明示的に FunctionName を付与しているユーザー Lambda のみ。
		// CDK 内部の LogRetention 用 Lambda などは FunctionName を持たないため自然に除外される。
		const targetLambdaEntries = Object.entries(resources).filter(
			([, r]) =>
				r.Type === 'AWS::Lambda::Function' &&
				typeof r.Properties?.FunctionName === 'string',
		)
		expect(targetLambdaEntries.length).toBeGreaterThan(0)

		const errorsAlarms = Object.values(resources).filter(
			(r) =>
				r.Type === 'AWS::CloudWatch::Alarm' &&
				r.Properties?.MetricName === 'Errors' &&
				r.Properties?.Namespace === 'AWS/Lambda' &&
				r.Properties?.Threshold === 0 &&
				r.Properties?.ComparisonOperator === 'GreaterThanThreshold',
		)

		const referencedLambdaLogicalIds = new Set<string>()
		for (const alarm of errorsAlarms) {
			for (const d of alarm.Properties?.Dimensions ?? []) {
				if (d.Name !== 'FunctionName') continue
				const value = d.Value as
					| { Ref?: string; 'Fn::GetAtt'?: [string, string] }
					| undefined
				if (value && typeof value.Ref === 'string') {
					referencedLambdaLogicalIds.add(value.Ref)
				}
				if (value && Array.isArray(value['Fn::GetAtt'])) {
					referencedLambdaLogicalIds.add(value['Fn::GetAtt'][0])
				}
			}
		}

		for (const [lid, r] of targetLambdaEntries) {
			expect({
				functionName: r.Properties?.FunctionName,
				hasErrorsAlarm: referencedLambdaLogicalIds.has(lid),
			}).toEqual({
				functionName: r.Properties?.FunctionName,
				hasErrorsAlarm: true,
			})
		}
	})
})

// Issue #692: Docker アセット決定性テスト
//
// 目的: `cdk synth` の `dockerImages` キー（= ECR image tag）が、アプリコードと
// 無関係なローカル成果物・ドキュメント・エディタ設定の変更で変動しないことを担保する。
// `system/.dockerignore` が正しく build context から除外している限り、これらの
// 変更は asset fingerprint に寄与しないはず。
describe('Docker asset determinism (issue #692)', () => {
	const synthDockerImageKeysByDockerfile = (
		systemDir = REPO_SYSTEM_DIR,
	): { lambda: string; fargate: string } => {
		const outdir = fs.mkdtempSync(path.join(os.tmpdir(), 'cdk-692-'))
		try {
			const app = new cdk.App({ outdir })
			new AwsCdkStack(app, 'TestStack', { systemDir })
			const assembly = app.synth()
			const assetsPath = path.join(
				assembly.directory,
				'TestStack.assets.json',
			)
			const assets = JSON.parse(fs.readFileSync(assetsPath, 'utf-8')) as {
				dockerImages?: Record<string, { source: { dockerFile?: string; platform?: string } }>
			}
			const entries = Object.entries(assets.dockerImages ?? {})
			const lambdaEntry = entries.find(
				([, image]) => image.source.dockerFile === 'Dockerfile.lambda',
			)
			const fargateEntry = entries.find(
				([, image]) => image.source.dockerFile === 'Dockerfile.fargate',
			)
			expect(entries).toHaveLength(2)
			expect(lambdaEntry).toBeDefined()
			expect(fargateEntry).toBeDefined()
			// 日次バッチは ARM64 のタスクで動く。Dockerfile.fargate のクロスコンパイルもこの対象に合わせている
			expect(fargateEntry![1].source.platform).toBe('linux/arm64')
			return {
				lambda: lambdaEntry![0],
				fargate: fargateEntry![0],
			}
		} finally {
			fs.rmSync(outdir, { recursive: true, force: true })
		}
	}

	const synthDockerImageKeys = (systemDir = REPO_SYSTEM_DIR): string[] => {
		const { lambda, fargate } = synthDockerImageKeysByDockerfile(systemDir)
		return [lambda, fargate].sort()
	}

	const withTemporarySystemDir = <T>(fn: (systemDir: string) => T): T => {
		const tempRoot = fs.mkdtempSync(path.join(os.tmpdir(), 'cdk-692-system-'))
		const tempSystemDir = path.join(tempRoot, 'system')
		try {
			fs.cpSync(REPO_SYSTEM_DIR, tempSystemDir, {
				recursive: true,
				preserveTimestamps: true,
				filter: (source) => !path.relative(REPO_SYSTEM_DIR, source).split(path.sep).includes('node_modules'),
			})
			return fn(tempSystemDir)
		} finally {
			fs.rmSync(tempRoot, { recursive: true, force: true })
		}
	}

	// 変更前のコピーの合成結果。どのコピーも元は同じ内容なので、1 回だけ合成して比較の基準にする。
	let baselineKeysByDockerfile: Readonly<{ lambda: string; fargate: string }> | undefined
	const baselineImageKeysByDockerfile = () =>
		(baselineKeysByDockerfile ??= Object.freeze(withTemporarySystemDir(synthDockerImageKeysByDockerfile)))
	const baselineImageKeys = (): string[] => {
		const { lambda, fargate } = baselineImageKeysByDockerfile()
		return [lambda, fargate].sort()
	}

	// system/ の一時コピー配下だけを書き換え、リポジトリ実ファイルは一切変更しない。
	const writeTemporaryFile = (
		systemDir: string,
		relPath: string,
		content: Buffer | string,
	) => {
		const target = path.join(systemDir, relPath)
		const payload =
			typeof content === 'string' ? Buffer.from(content, 'utf-8') : content
		fs.mkdirSync(path.dirname(target), { recursive: true })
		fs.writeFileSync(target, payload)
	}

	test('staged Lambda and Fargate contexts omit local QA receipts and isolate cmd/Dockerfile inputs', () => {
		withTemporarySystemDir((systemDir) => {
			const receipts = [path.join('node_modules', '.qa-private', 'receipt.json'), path.join('tools', 'node_modules', 'local-only', 'receipt.json')]
			for (const receipt of receipts) writeTemporaryFile(systemDir, receipt, 'synthetic private receipt')
			const outdir = fs.mkdtempSync(path.join(os.tmpdir(), 'cdk-private-context-'))
			try {
				const app = new cdk.App({ outdir })
				new AwsCdkStack(app, 'TestStack', { systemDir })
				const assembly = app.synth()
				const assets = JSON.parse(fs.readFileSync(path.join(assembly.directory, 'TestStack.assets.json'), 'utf-8')) as {
					dockerImages: Record<string, { source: { directory: string; dockerFile: string } }>
				}
				const images = Object.values(assets.dockerImages)
				expect(images).toHaveLength(2)
				for (const image of images) {
					const staged = path.resolve(assembly.directory, image.source.directory)
					for (const receipt of receipts) expect(fs.existsSync(path.join(staged, receipt))).toBe(false)
					expect(fs.existsSync(path.join(staged, 'go.mod'))).toBe(true)
					expect(fs.existsSync(path.join(staged, 'go.sum'))).toBe(true)
					expect(fs.existsSync(path.join(staged, 'core', 'repository', 'monthly_work.go'))).toBe(true)
					expect(fs.existsSync(path.join(staged, 'core', 'i18n', 'locales'))).toBe(true)
					expect(fs.existsSync(path.join(staged, 'cmd', 'youtube-bot'))).toBe(false)
					if (image.source.dockerFile === 'Dockerfile.lambda') {
						expect(fs.existsSync(path.join(staged, 'cmd', 'lambda'))).toBe(true)
						expect(fs.existsSync(path.join(staged, 'Dockerfile.lambda'))).toBe(true)
						expect(fs.existsSync(path.join(staged, 'cmd', 'batch'))).toBe(false)
						expect(fs.existsSync(path.join(staged, 'Dockerfile.fargate'))).toBe(false)
					} else {
						expect(image.source.dockerFile).toBe('Dockerfile.fargate')
						expect(fs.existsSync(path.join(staged, 'cmd', 'batch'))).toBe(true)
						expect(fs.existsSync(path.join(staged, 'Dockerfile.fargate'))).toBe(true)
						expect(fs.existsSync(path.join(staged, 'cmd', 'lambda'))).toBe(false)
						expect(fs.existsSync(path.join(staged, 'Dockerfile.lambda'))).toBe(false)
					}
				}
			} finally {
				fs.rmSync(outdir, { recursive: true, force: true })
			}
		})
	})

	test('Lambda-only edits leave the Fargate asset tag unchanged, and batch-only edits leave the Lambda asset tag unchanged', () => {
		withTemporarySystemDir((systemDir) => {
			const baseline = baselineImageKeysByDockerfile()
			writeTemporaryFile(
				systemDir,
				path.join('cmd', 'lambda', 'sns_notify_discord', 'main.go'),
				'// synthetic lambda-only change\n',
			)
			const afterLambdaEdit = synthDockerImageKeysByDockerfile(systemDir)
			expect(afterLambdaEdit.lambda).not.toBe(baseline.lambda)
			expect(afterLambdaEdit.fargate).toBe(baseline.fargate)
		})

		withTemporarySystemDir((systemDir) => {
			const baseline = baselineImageKeysByDockerfile()
			writeTemporaryFile(
				systemDir,
				path.join('cmd', 'batch', 'main.go'),
				'// synthetic batch-only change\n',
			)
			const afterBatchEdit = synthDockerImageKeysByDockerfile(systemDir)
			expect(afterBatchEdit.fargate).not.toBe(baseline.fargate)
			expect(afterBatchEdit.lambda).toBe(baseline.lambda)
		})

		withTemporarySystemDir((systemDir) => {
			const baseline = baselineImageKeysByDockerfile()
			writeTemporaryFile(systemDir, 'Dockerfile.lambda', '# synthetic lambda dockerfile change\n')
			const afterLambdaDocker = synthDockerImageKeysByDockerfile(systemDir)
			expect(afterLambdaDocker.lambda).not.toBe(baseline.lambda)
			expect(afterLambdaDocker.fargate).toBe(baseline.fargate)
		})

		withTemporarySystemDir((systemDir) => {
			const baseline = baselineImageKeysByDockerfile()
			writeTemporaryFile(systemDir, 'Dockerfile.fargate', '# synthetic fargate dockerfile change\n')
			const afterFargateDocker = synthDockerImageKeysByDockerfile(systemDir)
			expect(afterFargateDocker.fargate).not.toBe(baseline.fargate)
			expect(afterFargateDocker.lambda).toBe(baseline.lambda)
		})
	})

	test('monthly writer source changes update both Docker asset tags', () => {
		withTemporarySystemDir((systemDir) => {
			const before = baselineImageKeys()
			writeTemporaryFile(systemDir, path.join('core', 'repository', 'monthly_work.go'), '// synthetic source fingerprint change\n')
			const after = synthDockerImageKeys(systemDir)
			expect(before).toHaveLength(2)
			expect(after).toHaveLength(2)
			for (const tag of after) expect(before).not.toContain(tag)
		})
	})

	test('dockerImages keys are identical across two consecutive synths', () => {
		withTemporarySystemDir((systemDir) => {
			const baselineKeys = synthDockerImageKeys(systemDir)
			// Docker アセットが少なくとも 1 つ存在することの sanity check
			expect(baselineKeys.length).toBeGreaterThan(0)

			const second = synthDockerImageKeys(systemDir)
			expect(second).toEqual(baselineKeys)
		})
	})

	test.each<{ name: string; rel: string; content: Buffer | string }>([
		{
			name: 'system/node_modules/.qa-receipt/ledger.json',
			rel: path.join('node_modules', '.qa-receipt', 'ledger.json'),
			content: 'synthetic private receipt must not enter the image context',
		},
		{
			name: 'system/tools/node_modules/installed-tool/index.js',
			rel: path.join('tools', 'node_modules', 'installed-tool', 'index.js'),
			content: 'synthetic local tool must not affect the image asset',
		},
		{
			name: 'system/youtube-bot (local go build artifact)',
			rel: 'youtube-bot',
			content: Buffer.from('local-build-artifact-test'),
		},
		{
			name: 'system/README.md',
			rel: 'README.md',
			content: '# temporary edit for test\n',
		},
		{
			name: 'system/AI_COLLABORATION_GUIDE.md',
			rel: 'AI_COLLABORATION_GUIDE.md',
			content: '# temporary edit for test\n',
		},
		{
			// `**/.cursor` が `.dockerignore` で除外されていることを担保する。
			// 新規作成はエージェントサンドボックス等で EPERM になる環境があるため、
			// 既存ファイル（system/.cursor/rules/specification.mdc）の内容を
			// 一時的に書き換えるアプローチに統一している。
			name: 'system/.cursor/rules/specification.mdc',
			rel: path.join('.cursor', 'rules', 'specification.mdc'),
			content: '// temporary edit for test\n',
		},
		{
			name: 'system/cmd/youtube-bot/main.go (local-only entrypoint; not built into images)',
			rel: path.join('cmd', 'youtube-bot', 'main.go'),
			content: '// temporary edit for test\n',
		},
	])(
		'dockerImages keys unaffected by changes to $name',
		({ rel, content }) => {
			withTemporarySystemDir((systemDir) => {
				const baselineKeys = baselineImageKeys()
				expect(baselineKeys.length).toBeGreaterThan(0)

				writeTemporaryFile(systemDir, rel, content)

				const keys = synthDockerImageKeys(systemDir)
				expect(keys).toEqual(baselineKeys)
			})
		},
	)
})
