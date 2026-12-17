import * as fs from 'node:fs'
import * as path from 'node:path'

import * as cdk from 'aws-cdk-lib'
import { Template } from 'aws-cdk-lib/assertions'

import { AwsCdkStack } from '../lib/aws-cdk-stack'
import { loadGitHubDeployTargets, productionRoles } from '../lib/github-deploy-targets'
import {
	type AppliedExecutionRole,
	assertExecutionRoleReady,
	executionPolicyDocument,
	PRODUCTION_BATCH_TASK_DEFINITION,
	PRODUCTION_EXECUTION_POLICY_NAME,
	PRODUCTION_LAMBDA_TARGETS,
	PRODUCTION_SCHEDULER_ROLE,
	resolveExecutionTargets,
} from '../lib/github-production-execution'
import {
	ATTRIBUTE_CONTRACTS,
	comparePermissions,
	logGroupKey,
	type PolicyDocument,
	REEVALUATED_ONLY,
	requiredExecutionPermissions,
	UPDATE_CONTRACTS,
} from '../lib/production-execution-requirements'
import { sampleInventory } from './support/production-inventory'

// 失敗時の出力は公開の CI ログに出る。ARN に実在のアカウント番号が入らないよう、架空の番号に差し替える。
const ACCOUNT = '000000000000'
const actual = loadGitHubDeployTargets()
const config = {
	...actual,
	targets: { ...actual.targets, production: { ...actual.targets.production, account: ACCOUNT } },
}
const inventory = () => sampleInventory(ACCOUNT)
const QUALIFIER = cdk.DefaultStackSynthesizer.DEFAULT_QUALIFIER
const LAMBDA_ID = PRODUCTION_LAMBDA_TARGETS[0].logicalId
const ACCOUNT_ARN = `${config.targets.production.region}:${ACCOUNT}`

const synthesized = Template.fromStack(new AwsCdkStack(new cdk.App(), config.stackName)).toJSON() as {
	Resources: Record<string, { Type: string; Properties: Record<string, any> }>
	Outputs: Record<string, unknown>
	Parameters: Record<string, unknown>
}
const template = () => structuredClone(synthesized)
const targets = resolveExecutionTargets(config, inventory(), QUALIFIER)
const policy = (): PolicyDocument =>
	structuredClone(
		executionPolicyDocument(config, targets, productionRoles(config.targets.production).sfnBoundary),
	)
const compare = (document = policy(), source: unknown = synthesized) =>
	comparePermissions(requiredExecutionPermissions(source), document, targets.arnByKey)

describe('official CloudFormation handler permissions', () => {
	const official = JSON.parse(
		fs.readFileSync(path.join(__dirname, 'fixtures/cloudformation-handler-permissions.json'), 'utf8'),
	) as { handlers: Record<string, Record<string, string[]>> }

	// 公式のスキーマにある操作は、必要か、使わない理由があるかのどちらかに必ず分類する。
	test.each([
		...Object.entries(UPDATE_CONTRACTS).map(([type, contract]) => ['update', type, contract] as const),
		...Object.entries(ATTRIBUTE_CONTRACTS).map(([type, contract]) => ['attribute', type, contract] as const),
	])('%s of %s classifies every declared permission exactly once', (_operation, type, contract) => {
		const declared = new Set(contract.handlers.flatMap((handler) => official.handlers[type][handler]))
		const required = contract.required.map(([action]) => action)
		expect([...required, ...Object.keys(contract.unused)].sort()).toEqual([...declared].sort())
	})
})

describe('production execution role against the synthesized AwsCdkStack', () => {
	test('grants exactly what an image-only update needs', () => {
		expect(compare()).toEqual({ missing: [], excess: [] })
	})

	test('requires the reads and updates that follow a Lambda image change', () => {
		const required = requiredExecutionPermissions(synthesized)
		expect([...required].filter((permission) => /^(events|logs):/.test(permission)).sort()).toEqual(
			[
				...['1minute85A956C2', '15minutesA7F8B756'].flatMap((rule) => [
					`events:DescribeRule ${rule}`,
					`events:ListTagsForResource ${rule}`,
					`events:ListTargetsByRule ${rule}`,
				]),
				...PRODUCTION_LAMBDA_TARGETS.filter((fn) => fn.functionName !== 'error_log_notify_discord').flatMap(
					(fn) => [
						`logs:DescribeSubscriptionFilters ${logGroupKey(fn.logicalId)}`,
						`logs:PutSubscriptionFilter ${logGroupKey(fn.logicalId)}`,
					],
				),
			].sort(),
		)
		expect(required).toContain(`iam:GetRole ${PRODUCTION_SCHEDULER_ROLE}`)
	})

	// 更新が出ないことを確かめた再評価だけの種類に、書き込みの権限を求めない。
	test('does not ask for writes on resources that are only re-evaluated', () => {
		const services = new Set([...requiredExecutionPermissions(synthesized)].map((entry) => entry.split(':')[0]))
		expect([...services].sort()).toEqual(['ec2', 'ecr', 'ecs', 'events', 'iam', 'lambda', 'logs', 'ssm'])
	})

	test('every allowed action on every resource is individually needed', () => {
		policy().Statement.forEach((statement, index) => {
			if (statement.Effect !== 'Allow') return
			for (const action of [statement.Action].flat()) {
				for (const resource of [statement.Resource].flat()) {
					const reduced = policy()
					const target = reduced.Statement[index]
					const same = (arn: string) => arn === resource || arn === `${resource}:*` || `${arn}:*` === resource
					reduced.Statement.splice(
						index,
						1,
						{ ...target, Action: [target.Action].flat().filter((entry) => entry !== action) },
						{ ...target, Action: action, Resource: [target.Resource].flat().filter((arn) => !same(arn)) },
					)
					expect({ action, resource, missing: compare(reduced).missing.length }).toEqual({
						action,
						resource,
						missing: 1,
					})
				}
			}
		})
	})

	// Allow の過不足の比較は Deny と Condition を見ない。どちらも実効権限を変えるため、全体をここで固定する。
	test('has exactly the reviewed denies and conditions', () => {
		const statements = policy().Statement
		const inRegion = { StringEquals: { 'aws:RequestedRegion': 'ap-northeast-1' } }
		const passedTo = (service: string) => ({ StringEquals: { 'iam:PassedToService': service } })
		expect(
			statements
				.filter(({ Effect, Condition }) => Effect === 'Allow' && Condition !== undefined)
				.map(({ Action, Condition }) => [Action, Condition]),
		).toEqual([
			['iam:PassRole', passedTo('lambda.amazonaws.com')],
			['ec2:DescribeSecurityGroups', inRegion],
			['ecs:TagResource', { StringEquals: { 'ecs:CreateAction': 'RegisterTaskDefinition' } }],
			[['ecs:DescribeTaskDefinition', 'ecs:DeregisterTaskDefinition'], inRegion],
			['iam:PassRole', passedTo('ecs-tasks.amazonaws.com')],
			[
				'iam:PutRolePolicy',
				{ ArnEquals: { 'iam:PermissionsBoundary': productionRoles(config.targets.production).sfnBoundary } },
			],
		])
		expect(statements.filter(({ Effect }) => Effect !== 'Allow')).toEqual(
			['lambda:Layer', 'lambda:VpcIds', 'lambda:SubnetIds', 'lambda:SecurityGroupIds'].map((key) => ({
				Effect: 'Deny',
				Action: 'lambda:UpdateFunctionConfiguration',
				Resource: '*',
				Condition: { Null: { [key]: 'false' } },
			})),
		)
		const keys = new Set(statements.flatMap((statement) => Object.keys(statement)))
		expect([...keys].sort()).toEqual(['Action', 'Condition', 'Effect', 'Resource'])
	})

	test.each([
		['an unneeded action', 'events:PutRule', `arn:aws:events:${ACCOUNT_ARN}:rule/AwsCdkStack-rule0-EVT123`],
		['a wildcard action', 'logs:*', `arn:aws:logs:${ACCOUNT_ARN}:log-group:/aws/lambda/start_daily_batch`],
		['an unscoped resource', 'iam:GetRole', '*'],
		['a log group outside the stack', 'logs:PutSubscriptionFilter', `arn:aws:logs:${ACCOUNT_ARN}:log-group:*`],
	])('reports %s as excess', (_label, Action, Resource) => {
		const widened = policy()
		widened.Statement.push({ Effect: 'Allow', Action, Resource })
		expect(compare(widened)).toEqual({ missing: [], excess: [`${Action} ${Resource}`] })
	})

	// ハンドラーのスキーマに載っていない権限も、対象まで含めて比べる。
	test.each([
		['ssm:GetParameters', 1],
		['lambda:GetFunctionConfiguration', 7],
		['iam:GetRolePolicy', 4],
	])('%s cannot be widened to every resource', (action, scopedTargets) => {
		const added = policy()
		added.Statement.push({ Effect: 'Allow', Action: action, Resource: '*' })
		expect(compare(added)).toEqual({ missing: [], excess: [`${action} *`] })

		const replaced = policy()
		for (const statement of replaced.Statement) {
			statement.Action = [statement.Action].flat().filter((entry) => entry !== action)
		}
		replaced.Statement.push({ Effect: 'Allow', Action: action, Resource: '*' })
		const { missing, excess } = compare(replaced)
		expect(missing).toHaveLength(scopedTargets)
		expect(excess).toEqual([`${action} *`])
	})

	test('a scoped grant cannot be replaced by a wildcard', () => {
		const widened = policy()
		const events = widened.Statement.find((statement) => statement.Action.includes('events:DescribeRule'))!
		events.Resource = '*'
		const { missing, excess } = compare(widened)
		expect(missing).toHaveLength(6)
		expect(excess).toHaveLength(3)
	})
})

describe('template changes that need a permission review', () => {
	const extraLambdaId = 'newfunction00000000'
	const lambdaArn = { 'Fn::GetAtt': [LAMBDA_ID, 'Arn'] }

	test('a new image Lambda is reported as missing', () => {
		const changed = template()
		changed.Resources[extraLambdaId] = structuredClone(changed.Resources[LAMBDA_ID])
		changed.Resources[extraLambdaId].Properties.FunctionName = 'new_function'
		expect(compare(policy(), changed).missing).toContain(`lambda:UpdateFunctionCode ${extraLambdaId}`)
	})

	test('a new event rule is reported as missing', () => {
		const changed = template()
		changed.Resources.NewRule = { Type: 'AWS::Events::Rule', Properties: { Targets: [{ Arn: lambdaArn, Id: 'T' }] } }
		changed.Resources.NewPermission = {
			Type: 'AWS::Lambda::Permission',
			Properties: { FunctionName: lambdaArn, SourceArn: { 'Fn::GetAtt': ['NewRule', 'Arn'] } },
		}
		expect(compare(policy(), changed).missing).toEqual([
			'events:DescribeRule NewRule',
			'events:ListTagsForResource NewRule',
			'events:ListTargetsByRule NewRule',
		])
	})

	test.each([
		['Lambda VPC', LAMBDA_ID, 'VpcConfig', `ec2:DescribeVpcs ${LAMBDA_ID}`],
		['Lambda tags', LAMBDA_ID, 'Tags', `lambda:TagResource ${LAMBDA_ID}`],
		[
			'task definition tags',
			PRODUCTION_BATCH_TASK_DEFINITION.logicalId,
			'Tags',
			`ecs:UntagResource ${PRODUCTION_BATCH_TASK_DEFINITION.logicalId}`,
		],
	])('%s makes the permission excluded for its absence required', (_label, logicalId, property, expected) => {
		const changed = template()
		changed.Resources[logicalId].Properties[property] = {}
		expect(compare(policy(), changed).missing).toContain(expected)
	})

	test.each([
		['the rule itself', (rule: Record<string, any>) => (rule.RoleArn = 'role')],
		['a later target', (rule: Record<string, any>) => rule.Targets.push({ Arn: 'bus', Id: 'T', RoleArn: 'role' })],
	])('a role on %s makes iam:PassRole required for the event rule', (_label, change) => {
		const changed = template()
		change(changed.Resources['1minute85A956C2'].Properties)
		expect(compare(policy(), changed).missing).toEqual(['iam:PassRole 1minute85A956C2'])
	})

	// 中身や対象を決められない書き方は、必要な権限を見逃さないように止める。
	const either = (a: unknown, b: unknown) => ({ 'Fn::If': ['Condition', a, b] })
	const RULE = '1minute85A956C2'
	const SUBSCRIPTION = 'SnsNotifyDiscordErrorLogSubscriptionAA79DAD1'
	const TASK = PRODUCTION_BATCH_TASK_DEFINITION.logicalId
	test.each<[string, string, (properties: Record<string, any>) => void, string]>([
		['a conditional target list', RULE, (p) => (p.Targets = either(p.Targets, [])), 'Unsupported property shape'],
		[
			'a conditional target with a role on one side',
			RULE,
			(p) => p.Targets.push(either({ Arn: 'bus', Id: 'T', RoleArn: 'role' }, { Ref: 'AWS::NoValue' })),
			'Unsupported property shape',
		],
		['conditional Lambda code', LAMBDA_ID, (p) => (p.Code = either(p.Code, {})), 'Unsupported property shape'],
		[
			'a joined log group name',
			SUBSCRIPTION,
			(p) => (p.LogGroupName = { 'Fn::Join': ['', [p.LogGroupName, '-other']] }),
			'Unsupported log group reference',
		],
		[
			'a conditional log group name',
			SUBSCRIPTION,
			(p) => (p.LogGroupName = either(p.LogGroupName, '/other')),
			'Unsupported log group reference',
		],
		['a conditional Lambda role', LAMBDA_ID, (p) => (p.Role = either(p.Role, 'role')), 'Unresolved role reference'],
		['a literal task role', TASK, (p) => (p.TaskRoleArn = 'role'), 'Unresolved role reference'],
	])('%s stops instead of being missed', (_label, logicalId, change, message) => {
		const changed = template()
		change(changed.Resources[logicalId].Properties)
		expect(() => requiredExecutionPermissions(changed)).toThrow(message)
	})

	test('another SSM-backed template parameter is reported as missing', () => {
		const changed = template()
		changed.Parameters.Extra = { Type: 'AWS::SSM::Parameter::Value<String>', Default: '/other' }
		expect(compare(policy(), changed).missing).toEqual(['ssm:GetParameters ssm-parameter:/other'])
	})

	test.each([
		['a dependent', { Type: 'AWS::SQS::Queue', Properties: { Target: lambdaArn } }, undefined],
		['an attribute source', { Type: 'AWS::SQS::Queue', Properties: {} }, { Value: { 'Fn::GetAtt': ['New', 'Arn'] } }],
		['a Fn::Sub attribute source', { Type: 'AWS::SQS::Queue', Properties: {} }, { Value: { 'Fn::Sub': '${New.Arn}' } }],
	])('an unclassified type used as %s stops instead of being guessed', (_label, resource, output) => {
		const changed = template()
		changed.Resources.New = resource as never
		if (output) changed.Outputs.New = output
		expect(() => requiredExecutionPermissions(changed)).toThrow('Unclassified resource type AWS::SQS::Queue')
	})

	test('a Lambda without a fixed name breaks the re-evaluation-only assumption', () => {
		const changed = template()
		delete changed.Resources[LAMBDA_ID].Properties.FunctionName
		expect(() => requiredExecutionPermissions(changed)).toThrow('Unstable Lambda reference')
	})

	test('a subscription outside the Lambda log groups is not assumed', () => {
		const changed = template()
		changed.Resources.SnsNotifyDiscordErrorLogSubscriptionAA79DAD1.Properties.LogGroupName = '/other'
		expect(() => requiredExecutionPermissions(changed)).toThrow('Unsupported log group reference')
	})

	test('every re-evaluated type is still present in the template', () => {
		const types = new Set(Object.values(synthesized.Resources).map((resource) => resource.Type))
		expect([...REEVALUATED_ONLY].filter((type) => !types.has(type))).toEqual([])
	})
})

describe('assertExecutionRoleReady', () => {
	const ready =
		(
			PolicyDocument: unknown,
			resources = inventory(),
			source: unknown = synthesized,
			overrides: Partial<AppliedExecutionRole> = {},
		) =>
		() =>
			assertExecutionRoleReady(
				config,
				source,
				resources,
				{
					role: { Role: { RoleName: config.targets.production.executionRoleName } },
					inlinePolicies: { PolicyNames: [PRODUCTION_EXECUTION_POLICY_NAME] },
					attachedPolicies: { AttachedPolicies: [] },
					policy: { PolicyDocument },
					...overrides,
				},
				QUALIFIER,
			)

	test.each<[string, Partial<AppliedExecutionRole>]>([
		['an attached managed policy', { attachedPolicies: { AttachedPolicies: [{ PolicyName: 'Extra' }] } }],
		['another inline policy', { inlinePolicies: { PolicyNames: [PRODUCTION_EXECUTION_POLICY_NAME, 'Extra'] } }],
		['a renamed inline policy', { inlinePolicies: { PolicyNames: ['Extra'] } }],
		[
			'more inline policies to list',
			{ inlinePolicies: { PolicyNames: [PRODUCTION_EXECUTION_POLICY_NAME], IsTruncated: true, Marker: 'm' } },
		],
		['more attached policies to list', { attachedPolicies: { AttachedPolicies: [], NextToken: 'n' } }],
		['an unreadable attachment list', { attachedPolicies: {} }],
		[
			'a permissions boundary',
			{
				role: {
					Role: {
						RoleName: config.targets.production.executionRoleName,
						PermissionsBoundary: { PermissionsBoundaryType: 'Policy' },
					},
				},
			},
		],
		['an unreadable role', { role: {} }],
	])('rejects %s even when the expected policy is applied', (_label, overrides) => {
		expect(ready(policy(), inventory(), synthesized, overrides)).toThrow('Unexpected policy on the execution role')
	})

	test('accepts the applied policy regardless of key order', () => {
		const reordered = JSON.parse(
			JSON.stringify(policy().Statement.map((s) => Object.fromEntries(Object.entries(s).reverse()))),
		)
		expect(ready({ Statement: reordered, Version: '2012-10-17' })).not.toThrow()
	})

	test('rejects an applied policy older or wider than the code', () => {
		const older = policy()
		older.Statement = older.Statement.filter((statement) => !statement.Action.includes('events:DescribeRule'))
		const wider = policy()
		wider.Statement.push({ Effect: 'Allow', Action: '*', Resource: '*' })
		for (const applied of [older, wider, undefined, {}]) {
			expect(ready(applied)).toThrow('Applied execution policy is out of date')
		}
	})

	test('rejects a template that needs more than the policy, and an unexpected inventory', () => {
		const changed = template()
		changed.Resources[LAMBDA_ID].Properties.VpcConfig = {}
		expect(ready(policy(), inventory(), changed)).toThrow('Execution policy does not match the template')
		expect(
			ready(policy(), inventory().filter((entry) => entry.LogicalResourceId !== PRODUCTION_SCHEDULER_ROLE)),
		).toThrow('Unexpected inventory')
	})
})

test('the inline policy stays within the IAM role quota even with the longest generated names', () => {
	// ロールのインラインポリシーの合計の上限（空白を除く 10,240 文字）。超えると適用時に初めて失敗する。
	const longest = inventory().map((entry) =>
		['AWS::IAM::Role', 'AWS::Events::Rule'].includes(entry.ResourceType)
			? { ...entry, PhysicalResourceId: entry.PhysicalResourceId.padEnd(64, 'X') }
			: entry,
	)
	const document = executionPolicyDocument(
		config,
		resolveExecutionTargets(config, longest, QUALIFIER),
		productionRoles(config.targets.production).sfnBoundary,
	)
	expect(JSON.stringify(document).length).toBeLessThanOrEqual(10_240)
})
