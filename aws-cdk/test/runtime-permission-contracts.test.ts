import * as fs from 'node:fs'
import * as path from 'node:path'

import * as cdk from 'aws-cdk-lib'

import { configureApp } from '../lib/app'

type Resource = { Type: string; Properties: Record<string, any> }

// 配備と同じ機能フラグ（cdk.json の context）で一度だけ合成する。各テストは読むだけにする。
const { context } = JSON.parse(fs.readFileSync(path.resolve(__dirname, '../cdk.json'), 'utf8'))
const app = new cdk.App({ context })
configureApp(app)
const resources = app.synth().getStackByName('AwsCdkStack').template.Resources as Record<string, Resource>

const ofType = (type: string) => Object.entries(resources).filter(([, resource]) => resource.Type === type)
const asList = <T>(value: T | T[] | undefined): T[] => (value === undefined ? [] : Array.isArray(value) ? value : [value])

// 論理 ID の末尾のハッシュを除いた名前。
const label = (logicalId: string) => logicalId.replace(/[0-9A-F]{8}$/, '')

// CloudFormation の組み込み関数を、読んで比べられる文字列へ変える。知らない書き方は見逃さずに落とす。
const render = (value: any): string => {
	if (typeof value === 'string') return value
	if (typeof value?.Ref === 'string') {
		const ref: string = value.Ref
		if (ref.startsWith('AWS::')) return `<${ref.slice('AWS::'.length)}>`
		return resources[ref]?.Type === 'AWS::ECS::TaskDefinition'
			? `arn:<Partition>:ecs:<Region>:<AccountId>:task-definition/${label(ref)}:1`
			: `<${label(ref)}>`
	}
	if (value?.['Fn::GetAtt']) return `<${label(value['Fn::GetAtt'][0])}.${value['Fn::GetAtt'][1]}>`
	if (typeof value?.['Fn::Sub'] === 'string') return value['Fn::Sub'].replace(/\$\{AWS::(\w+)\}/g, '<$1>')
	if (value?.['Fn::Join']) return value['Fn::Join'][1].map(render).join(value['Fn::Join'][0])
	if (value?.['Fn::Select']) {
		const [index, { 'Fn::Split': split }] = value['Fn::Select']
		return render(split[1]).split(split[0])[index]
	}
	throw new Error(`Unsupported intrinsic: ${JSON.stringify(value)}`)
}

const only = <T>(values: T[]): T => {
	expect(values).toHaveLength(1)
	return values[0]
}
const lambdaId = (functionName: string) =>
	only(ofType('AWS::Lambda::Function').filter(([, fn]) => fn.Properties.FunctionName === functionName))[0]
// Lambda の Ref は名前、Fn::GetAtt の Arn は ARN になる。ARN が必須の欄には functionNameOfArn を使う。
const functionNameOf = (reference: any): string => {
	const [id, attribute] = reference['Fn::GetAtt'] ?? [reference.Ref, 'Arn']
	expect({ type: resources[id]?.Type, attribute }).toEqual({ type: 'AWS::Lambda::Function', attribute: 'Arn' })
	return resources[id].Properties.FunctionName
}
const functionNameOfArn = (reference: any): string => {
	expect(reference).toHaveProperty(['Fn::GetAtt'])
	return functionNameOf(reference)
}

const APP_LAMBDAS = [
	'check_live_stream_status',
	'error_log_notify_discord',
	'set_desired_max_seats',
	'sns_notify_discord',
	'start_daily_batch',
	'update_work_name_trend',
	'youtube_organize_database',
]

describe('IAM roles', () => {
	const statementsOf = (document: any): any[] => asList(document.Statement)

	// 付与先がこのスタックのロールへの Ref でなければ、どのロールの許可か決められないので落とす。
	const roleIdOf = (reference: any): string => {
		if (resources[reference?.Ref]?.Type !== 'AWS::IAM::Role') {
			throw new Error(`Unsupported policy attachment: ${JSON.stringify(reference)}`)
		}
		return reference.Ref
	}

	type Grant = { roleId: string } & ({ managedPolicy: string } | { action: string; resource: string })

	// スタックにあるすべてのロールへの付与の一覧。ロールごとの検査と横断の検査の両方で使う。
	const allGrants = (): Grant[] => {
		const attached = [
			...ofType('AWS::IAM::Role').flatMap(([roleId, role]) =>
				asList<any>(role.Properties.Policies).map((policy) => ({ roleId, document: policy.PolicyDocument })),
			),
			...['AWS::IAM::Policy', 'AWS::IAM::ManagedPolicy', 'AWS::IAM::RolePolicy']
				.flatMap(ofType)
				.flatMap(([, { Properties: p }]) => {
					expect([p.Users, p.Groups]).toEqual([undefined, undefined])
					const attachments = [...asList(p.Roles), ...asList(p.RoleName)]
					// 付与先のない許可は、どのロールの検査にも現れないので落とす。
					expect(attachments).not.toEqual([])
					return attachments.map((reference) => ({
						roleId: roleIdOf(reference),
						document: p.PolicyDocument,
					}))
				}),
		]
		return [
			...ofType('AWS::IAM::Role').flatMap(([roleId, role]) =>
				asList(role.Properties.ManagedPolicyArns).map((arn) => ({ roleId, managedPolicy: render(arn) })),
			),
			...attached.flatMap(({ roleId, document }) =>
				statementsOf(document).flatMap((statement) => {
					// NotAction / NotResource / Condition などは一覧に表せないので、使う前にここで見直す。
					expect(Object.keys(statement).sort()).toEqual(['Action', 'Effect', 'Resource'])
					expect(statement.Effect).toBe('Allow')
					return asList<string>(statement.Action).flatMap((action) =>
						asList(statement.Resource).map((resource) => ({ roleId, action, resource: render(resource) })),
					)
				}),
			),
		]
	}

	// ロールに付いた許可を「操作 対象」の一覧にする。
	const grantsOf = (roleId: string): string[] =>
		allGrants()
			.filter((grant) => grant.roleId === roleId)
			.map((grant) => ('managedPolicy' in grant ? `managed ${grant.managedPolicy}` : `${grant.action} ${grant.resource}`))
			.sort()

	const trustOf = (roleId: string) => {
		const statement = only(statementsOf(resources[roleId].Properties.AssumeRolePolicyDocument))
		expect(statement).toMatchObject({ Effect: 'Allow', Action: 'sts:AssumeRole' })
		return { principal: statement.Principal, condition: statement.Condition }
	}

	const roleOfLambda = (functionName: string): string =>
		resources[lambdaId(functionName)].Properties.Role['Fn::GetAtt'][0]
	const taskDefinition = () => only(ofType('AWS::ECS::TaskDefinition'))[1].Properties
	const roleByLabel = (name: string) => only(ofType('AWS::IAM::Role').filter(([id]) => label(id) === name))[0]

	const BASIC_LOGGING_POLICY = 'arn:<Partition>:iam::aws:policy/service-role/AWSLambdaBasicExecutionRole'
	const BASIC_LOGGING = `managed ${BASIC_LOGGING_POLICY}`
	const LAMBDA_GRANTS: Record<string, string[]> = {
		start_daily_batch: ['states:StartExecution <dailybatchsfn>'],
		update_work_name_trend: [
			'secretsmanager:DescribeSecret <YoutubeStudySpaceSecret>',
			'secretsmanager:GetSecretValue <YoutubeStudySpaceSecret>',
		],
	}

	test.each(APP_LAMBDAS)('%s can only write its logs and use its reviewed AWS permissions', (functionName) => {
		const roleId = roleOfLambda(functionName)
		expect(grantsOf(roleId)).toEqual([BASIC_LOGGING, ...(LAMBDA_GRANTS[functionName] ?? [])].sort())
		expect(trustOf(roleId)).toEqual({ principal: { Service: 'lambda.amazonaws.com' }, condition: undefined })
	})

	test('no two application Lambdas share a role', () => {
		expect(new Set(APP_LAMBDAS.map(roleOfLambda)).size).toBe(APP_LAMBDAS.length)
	})

	test('the batch container itself has no AWS permission', () => {
		const roleId = taskDefinition().TaskRoleArn['Fn::GetAtt'][0]
		expect(grantsOf(roleId)).toEqual([])
		expect(trustOf(roleId)).toEqual({ principal: { Service: 'ecs-tasks.amazonaws.com' }, condition: undefined })
	})

	test('the batch execution role can only pull the image and write the batch log', () => {
		const roleId = taskDefinition().ExecutionRoleArn['Fn::GetAtt'][0]
		const repository =
			'arn:<Partition>:ecr:<Region>:<AccountId>:repository/cdk-hnb659fds-container-assets-<AccountId>-<Region>'
		expect(grantsOf(roleId)).toEqual([
			`ecr:BatchCheckLayerAvailability ${repository}`,
			`ecr:BatchGetImage ${repository}`,
			'ecr:GetAuthorizationToken *',
			`ecr:GetDownloadUrlForLayer ${repository}`,
			'logs:CreateLogStream <BatchLogGroup.Arn>',
			'logs:PutLogEvents <BatchLogGroup.Arn>',
		])
		expect(trustOf(roleId)).toEqual({ principal: { Service: 'ecs-tasks.amazonaws.com' }, condition: undefined })
	})

	test('the scheduler role is assumed only by EventBridge Scheduler and only starts the daily batch', () => {
		const roleId = only(ofType('AWS::Scheduler::Schedule'))[1].Properties.Target.RoleArn['Fn::GetAtt'][0]
		expect(grantsOf(roleId)).toEqual([
			'lambda:InvokeFunction <startdailybatch.Arn>',
			'lambda:InvokeFunction <startdailybatch.Arn>:*',
		])
		expect(trustOf(roleId)).toEqual({ principal: { Service: 'scheduler.amazonaws.com' }, condition: undefined })
	})

	const STATE_MACHINES = ['dailybatchsfn', 'manualresetdailytotalsfn', 'manualupdaterpsfn', 'manualtransferbqsfn']
	test.each(STATE_MACHINES)('%s can only run the batch task and publish to its notification topics', (name) => {
		const [, stateMachine] = only(ofType('AWS::StepFunctions::StateMachine').filter(([id]) => label(id) === name))
		const roleId = stateMachine.Properties.RoleArn['Fn::GetAtt'][0]
		const eventRule = 'arn:<Partition>:events:<Region>:<AccountId>:rule/StepFunctionsGetEventsForECSTaskRule'
		expect(grantsOf(roleId)).toEqual(
			[
				'ecs:RunTask arn:<Partition>:ecs:<Region>:<AccountId>:task-definition/DailyBatchTaskDefinition:*',
				// 実行中のタスクの ARN は事前に決まらず、ログ配信の操作は対象を絞れない。
				'ecs:DescribeTasks *',
				'ecs:StopTask *',
				...[
					'CreateLogDelivery',
					'DeleteLogDelivery',
					'DescribeLogGroups',
					'DescribeResourcePolicies',
					'GetLogDelivery',
					'ListLogDeliveries',
					'PutResourcePolicy',
					'UpdateLogDelivery',
				].map((action) => `logs:${action} *`),
				`events:DescribeRule ${eventRule}`,
				`events:PutRule ${eventRule}`,
				`events:PutTargets ${eventRule}`,
				'iam:PassRole <DailyBatchTaskDefinitionExecutionRole.Arn>',
				'iam:PassRole <DailyBatchTaskDefinitionTaskRole.Arn>',
				'sns:Publish <AlarmsTopic>',
				...(name === 'dailybatchsfn' ? ['sns:Publish <BatchCompletionTopic>'] : []),
			].sort(),
		)
		const { principal, condition } = trustOf(roleId)
		expect(principal).toEqual({ Service: 'states.amazonaws.com' })
		expect(condition).toEqual({
			StringEquals: { 'aws:SourceAccount': { Ref: 'AWS::AccountId' } },
			ArnLike: { 'aws:SourceArn': expect.anything() },
		})
		expect(render(condition.ArnLike['aws:SourceArn'])).toBe('arn:<Partition>:states:<Region>:<AccountId>:stateMachine:*')
	})

	test('every role in the stack belongs to a reviewed workload', () => {
		const reviewed = [
			...APP_LAMBDAS.map(roleOfLambda),
			taskDefinition().TaskRoleArn['Fn::GetAtt'][0],
			taskDefinition().ExecutionRoleArn['Fn::GetAtt'][0],
			roleByLabel('DailyBatchSchedulerRole'),
			...STATE_MACHINES.map((name) => roleByLabel(`${name}Role`)),
			// ここから下は CDK と API Gateway が使うロール。
			roleByLabel('youtubestudyspacerestapiCloudWatchRole'),
			roleByLabel('LogRetentionaae0aa3c5b4d4f87b02d85b201efdd8aServiceRole'),
			roleByLabel('CustomVpcRestrictDefaultSGCustomResourceProviderRole'),
		]
		expect(ofType('AWS::IAM::Role').map(([id]) => id).sort()).toEqual(reviewed.sort())
	})

	test('only update_work_name_trend can read a Secrets Manager value', () => {
		const readsSecret = (pattern: string) =>
			new RegExp(`^${pattern.replace(/[.+^${}()|[\]\\]/g, '\\$&').replace(/\*/g, '.*').replace(/\?/g, '.')}$`, 'i').test(
				'secretsmanager:GetSecretValue',
			)
		// 管理ポリシーの中身はテンプレートにないので、秘密の値を読めないと分かっているものだけを認める。
		const withoutSecretAccess = [
			BASIC_LOGGING_POLICY,
			'arn:<Partition>:iam::aws:policy/service-role/AmazonAPIGatewayPushToCloudWatchLogs',
		]
		const readers = allGrants()
			.filter((grant) =>
				'managedPolicy' in grant ? !withoutSecretAccess.includes(grant.managedPolicy) : readsSecret(grant.action),
			)
			.map(({ roleId }) => roleId)
		expect(readers).toEqual([roleOfLambda('update_work_name_trend')])
		expect(ofType('AWS::SecretsManager::ResourcePolicy')).toEqual([])
	})
})

describe('who can invoke the Lambdas', () => {
	test('each Lambda accepts calls only from its own trigger in this stack', () => {
		const callers = ofType('AWS::Lambda::Permission').map(([, { Properties: p }]) => {
			expect(p.Action).toBe('lambda:InvokeFunction')
			expect(p.FunctionUrlAuthType).toBeUndefined()
			return `${functionNameOf(p.FunctionName)} <- ${p.Principal} ${render(p.SourceArn)}`
		})
		const api = 'arn:<Partition>:execute-api:<Region>:<AccountId>:<youtubestudyspacerestapi>'
		const logSource = (name: string) =>
			`error_log_notify_discord <- logs.amazonaws.com arn:<Partition>:logs:<Region>:<AccountId>:log-group:<${name}LogRetention.LogGroupName>:*`
		expect(callers.sort()).toEqual(
			[
				'check_live_stream_status <- events.amazonaws.com <1minute.Arn>',
				'youtube_organize_database <- events.amazonaws.com <1minute.Arn>',
				'update_work_name_trend <- events.amazonaws.com <15minutes.Arn>',
				'sns_notify_discord <- sns.amazonaws.com <AlarmsTopic>',
				'sns_notify_discord <- sns.amazonaws.com <BatchCompletionTopic>',
				`set_desired_max_seats <- apigateway.amazonaws.com ${api}/<youtubestudyspacerestapiDeploymentStagedefault>/POST/set_desired_max_seats`,
				`set_desired_max_seats <- apigateway.amazonaws.com ${api}/test-invoke-stage/POST/set_desired_max_seats`,
				...[
					'checklivestreamstatus',
					'setdesiredmaxseats',
					'snsnotifydiscord',
					'startdailybatch',
					'updateworknametrend',
					'youtubeorganizedatabase',
				].map(logSource),
			].sort(),
		)
	})

	test('no Lambda has a public function URL', () => {
		expect(ofType('AWS::Lambda::Url')).toEqual([])
	})
})

describe('max seats API', () => {
	test('exposes only POST /set_desired_max_seats, and only CORS preflight works without the API key', () => {
		const pathOf = (reference: any): string => {
			if (reference['Fn::GetAtt']?.[1] === 'RootResourceId') return ''
			const { ParentId, PathPart } = resources[reference.Ref].Properties
			return `${pathOf(ParentId)}/${PathPart}`
		}
		const methods = ofType('AWS::ApiGateway::Method').map(([, { Properties: p }]) => ({
			route: `${p.HttpMethod} ${pathOf(p.ResourceId) || '/'}`,
			apiKeyRequired: p.ApiKeyRequired ?? false,
			integration: p.Integration.Type,
		}))
		expect(methods.sort((a, b) => a.route.localeCompare(b.route))).toEqual([
			{ route: 'OPTIONS /', apiKeyRequired: false, integration: 'MOCK' },
			{ route: 'OPTIONS /set_desired_max_seats', apiKeyRequired: false, integration: 'MOCK' },
			{ route: 'POST /set_desired_max_seats', apiKeyRequired: true, integration: 'AWS_PROXY' },
		])
		expect(ofType('AWS::ApiGatewayV2::Api')).toEqual([])
	})

	test('POST reaches only the set_desired_max_seats Lambda', () => {
		const [, post] = only(ofType('AWS::ApiGateway::Method').filter(([, m]) => m.Properties.HttpMethod === 'POST'))
		expect(render(post.Properties.Integration.Uri)).toBe(
			'arn:<Partition>:apigateway:<Region>:lambda:path/2015-03-31/functions/<setdesiredmaxseats.Arn>/invocations',
		)
	})

	test('the one API key works on the deployed stage through the usage plan', () => {
		const [apiId, api] = only(ofType('AWS::ApiGateway::RestApi'))
		const [stageId, stage] = only(ofType('AWS::ApiGateway::Stage'))
		const [keyId, key] = only(ofType('AWS::ApiGateway::ApiKey'))
		const [planId, plan] = only(ofType('AWS::ApiGateway::UsagePlan'))
		const [, planKey] = only(ofType('AWS::ApiGateway::UsagePlanKey'))
		expect(key.Properties.Enabled).toBe(true)
		// 未指定なら HEADER（呼び出し側が x-api-key ヘッダーで渡す）。
		expect(api.Properties.ApiKeySourceType ?? 'HEADER').toBe('HEADER')
		expect(stage.Properties.RestApiId).toEqual({ Ref: apiId })
		expect(resources[stage.Properties.DeploymentId.Ref]).toMatchObject({
			Type: 'AWS::ApiGateway::Deployment',
			Properties: { RestApiId: { Ref: apiId } },
		})
		expect(plan.Properties.ApiStages).toMatchObject([{ ApiId: { Ref: apiId }, Stage: { Ref: stageId } }])
		expect(planKey.Properties).toEqual({ KeyId: { Ref: keyId }, KeyType: 'API_KEY', UsagePlanId: { Ref: planId } })
	})
})

const stateMachineDefinitions = () =>
	ofType('AWS::StepFunctions::StateMachine').map(([id, { Properties }]) => ({
		name: label(id),
		id,
		states: Object.entries<any>(JSON.parse(render(Properties.DefinitionString)).States),
	}))

describe('batch network access', () => {
	test('allows only HTTPS, the VPC DNS resolver and the ECS credential endpoint outbound, and nothing inbound', () => {
		const [, securityGroup] = only(ofType('AWS::EC2::SecurityGroup'))
		const egress = securityGroup.Properties.SecurityGroupEgress.map(
			({ Description, ...rule }: Record<string, unknown>) => rule,
		)
		expect(egress).toEqual([
			{ CidrIp: '0.0.0.0/0', IpProtocol: 'tcp', FromPort: 443, ToPort: 443 },
			{ CidrIp: '169.254.169.253/32', IpProtocol: 'tcp', FromPort: 53, ToPort: 53 },
			{ CidrIp: '169.254.169.253/32', IpProtocol: 'udp', FromPort: 53, ToPort: 53 },
			{ CidrIp: '169.254.170.2/32', IpProtocol: 'tcp', FromPort: 80, ToPort: 80 },
		])
		expect(securityGroup.Properties.SecurityGroupIngress).toBeUndefined()
		// 本体の外に別リソースとして規則を足す書き方も塞ぐ。
		for (const type of [
			'AWS::EC2::SecurityGroupIngress',
			'AWS::EC2::SecurityGroupEgress',
			'AWS::VPC::SecurityGroupIngressRule',
			'AWS::VPC::SecurityGroupEgressRule',
		]) {
			expect(ofType(type)).toEqual([])
		}
	})

	test('every batch task runs with only that security group', () => {
		const tasks = stateMachineDefinitions().flatMap(({ states }) =>
			states.filter(([, state]) => state.Resource?.includes(':ecs:runTask')),
		)
		expect(tasks).toHaveLength(6)
		for (const [, task] of tasks) {
			expect(task.Parameters.NetworkConfiguration.AwsvpcConfiguration.SecurityGroups).toEqual([
				'<BatchSecurityGroup.GroupId>',
			])
		}
	})
})

describe('failure notification wiring', () => {
	// ほかのアラームの追加は妨げず、必要な失敗の指標だけを選んで厳しく確かめる。
	test('every Lambda error and failed daily batch raises an alarm wired to AlarmsTopic', () => {
		const [alarmsTopicId] = only(ofType('AWS::SNS::Topic').filter(([id]) => label(id) === 'AlarmsTopic'))
		const [dailyBatchId] = only(
			ofType('AWS::StepFunctions::StateMachine').filter(([id]) => label(id) === 'dailybatchsfn'),
		)
		const required = [
			...APP_LAMBDAS.map((name) => ({
				Namespace: 'AWS/Lambda',
				MetricName: 'Errors',
				Dimensions: [{ Name: 'FunctionName', Value: { Ref: lambdaId(name) } }],
			})),
			{
				Namespace: 'AWS/States',
				MetricName: 'ExecutionsFailed',
				Dimensions: [{ Name: 'StateMachineArn', Value: { Ref: dailyBatchId } }],
			},
		]
		const alarms = ofType('AWS::CloudWatch::Alarm').map(([, { Properties: p }]) => ({
			...p,
			ActionsEnabled: p.ActionsEnabled ?? true,
		}))
		for (const metric of required) {
			expect(alarms).toContainEqual(
				expect.objectContaining({
					...metric,
					Statistic: 'Sum',
					Threshold: 0,
					ComparisonOperator: 'GreaterThanThreshold',
					ActionsEnabled: true,
					AlarmActions: [{ Ref: alarmsTopicId }],
				}),
			)
		}
	})

	// 確かめるのは配線（Catch の行き先と宛先）だけ。通知の入力が組み立てられるかは見ない。
	test('the Catch of every batch job leads to an SNS publish state that targets AlarmsTopic', () => {
		for (const { name, states } of stateMachineDefinitions()) {
			const byName = Object.fromEntries(states)
			const jobs = states.filter(([, state]) => state.Resource?.includes(':ecs:runTask'))
			expect({ name, jobs: jobs.length }).toEqual({ name, jobs: name === 'dailybatchsfn' ? 3 : 1 })
			for (const [, job] of jobs) {
				const handler = only<any>(job.Catch)
				expect(handler.ErrorEquals).toEqual(['States.ALL'])
				expect(byName[handler.Next]).toMatchObject({
					Type: 'Task',
					Resource: 'arn:<Partition>:states:::sns:publish',
					Parameters: { TopicArn: '<AlarmsTopic>' },
				})
			}
		}
	})

	test('ERROR logs of every other application Lambda are subscribed by error_log_notify_discord', () => {
		const subscriptions = ofType('AWS::Logs::SubscriptionFilter').map(([, { Properties: p }]) => {
			expect(functionNameOfArn(p.DestinationArn)).toBe('error_log_notify_discord')
			expect(p.FilterPattern).toBe('{ $.level = "ERROR" }')
			const logGroupName = resources[p.LogGroupName['Fn::GetAtt'][0]].Properties.LogGroupName
			return functionNameOf(logGroupName['Fn::Join'][1][1])
		})
		expect(subscriptions.sort()).toEqual(APP_LAMBDAS.filter((name) => name !== 'error_log_notify_discord'))
	})
})

describe('scheduled work', () => {
	test('runs each scheduled Lambda at its fixed interval', () => {
		const rules = ofType('AWS::Events::Rule').map(([, { Properties: p }]) => ({
			schedule: p.ScheduleExpression,
			state: p.State,
			targets: p.Targets.map((target: any) => functionNameOfArn(target.Arn)).sort(),
		}))
		expect(rules.sort((a, b) => a.schedule.localeCompare(b.schedule))).toEqual([
			{ schedule: 'rate(1 minute)', state: 'ENABLED', targets: ['check_live_stream_status', 'youtube_organize_database'] },
			{ schedule: 'rate(15 minutes)', state: 'ENABLED', targets: ['update_work_name_trend'] },
		])
	})

	test('the daily schedule starts start_daily_batch, which starts the daily state machine', () => {
		const [, schedule] = only(ofType('AWS::Scheduler::Schedule'))
		expect(schedule.Properties).toMatchObject({
			ScheduleExpression: 'cron(0 15 * * ? *)',
			State: 'ENABLED',
			FlexibleTimeWindow: { Mode: 'OFF' },
		})
		// 未指定なら UTC。15:00 UTC が 00:00 JST にあたる。
		expect(schedule.Properties.ScheduleExpressionTimezone ?? 'UTC').toBe('UTC')
		expect(functionNameOfArn(schedule.Properties.Target.Arn)).toBe('start_daily_batch')
		const { id } = only(stateMachineDefinitions().filter(({ name }) => name === 'dailybatchsfn'))
		expect(resources[lambdaId('start_daily_batch')].Properties.Environment.Variables.STATE_MACHINE_ARN).toEqual({
			Ref: id,
		})
	})

	test.each(['youtube_organize_database', 'start_daily_batch', 'update_work_name_trend', 'sns_notify_discord'])(
		'%s never runs concurrently with itself',
		(functionName) => {
			expect(resources[lambdaId(functionName)].Properties.ReservedConcurrentExecutions).toBe(1)
		},
	)
})
