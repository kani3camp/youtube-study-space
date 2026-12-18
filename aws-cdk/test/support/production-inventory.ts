import { loadGitHubDeployTargets } from '../../lib/github-deploy-targets'
import {
	PRODUCTION_BATCH_CLUSTER,
	PRODUCTION_BATCH_TASK_DEFINITION,
	PRODUCTION_EVENT_RULES,
	PRODUCTION_LAMBDA_TARGETS,
	PRODUCTION_LOG_SUBSCRIPTIONS,
	PRODUCTION_SCHEDULER_ROLE,
	PRODUCTION_SFN_POLICIES,
	PRODUCTION_SFN_TOPICS,
	type StackResourceSummary,
} from '../../lib/github-production-execution'

const { account: PROD_ACCOUNT, region: REGION } = loadGitHubDeployTargets().targets.production

// list-stack-resources の応答の見本。物理名はすべて架空の値。
export const sampleInventory = (account: string = PROD_ACCOUNT): StackResourceSummary[] => [
	...PRODUCTION_LAMBDA_TARGETS.flatMap(({ logicalId, functionName, serviceRoleLogicalId }, idx) => [
		{
			LogicalResourceId: logicalId,
			ResourceType: 'AWS::Lambda::Function',
			PhysicalResourceId: functionName,
			ResourceStatus: 'UPDATE_COMPLETE',
		},
		{
			LogicalResourceId: serviceRoleLogicalId,
			ResourceType: 'AWS::IAM::Role',
			PhysicalResourceId: `AwsCdkStack-lambdaRole${idx}-ABC123`,
			ResourceStatus: 'CREATE_COMPLETE',
		},
	]),
	{
		LogicalResourceId: PRODUCTION_BATCH_CLUSTER.logicalId,
		ResourceType: 'AWS::ECS::Cluster',
		PhysicalResourceId: 'AwsCdkStack-BatchCluster-ABC123',
		ResourceStatus: 'UPDATE_COMPLETE',
	},
	{
		LogicalResourceId: PRODUCTION_BATCH_TASK_DEFINITION.logicalId,
		ResourceType: 'AWS::ECS::TaskDefinition',
		PhysicalResourceId: `arn:aws:ecs:${REGION}:${account}:task-definition/${PRODUCTION_BATCH_TASK_DEFINITION.family}:12`,
		ResourceStatus: 'UPDATE_COMPLETE',
	},
	{
		LogicalResourceId: PRODUCTION_BATCH_TASK_DEFINITION.executionRoleLogicalId,
		ResourceType: 'AWS::IAM::Role',
		PhysicalResourceId: 'AwsCdkStack-DailyBatchExecRole-EX123',
		ResourceStatus: 'CREATE_COMPLETE',
	},
	{
		LogicalResourceId: PRODUCTION_BATCH_TASK_DEFINITION.taskRoleLogicalId,
		ResourceType: 'AWS::IAM::Role',
		PhysicalResourceId: 'AwsCdkStack-DailyBatchTaskRole-TK123',
		ResourceStatus: 'CREATE_COMPLETE',
	},
	...PRODUCTION_SFN_POLICIES.flatMap(({ policyLogicalId, roleLogicalId }, idx) => [
		{
			LogicalResourceId: policyLogicalId,
			ResourceType: 'AWS::IAM::Policy',
			PhysicalResourceId: `AwsCd-sfnpo-POL${idx}`,
			ResourceStatus: 'UPDATE_COMPLETE',
		},
		{
			LogicalResourceId: roleLogicalId,
			ResourceType: 'AWS::IAM::Role',
			PhysicalResourceId: `AwsCdkStack-sfnRole${idx}-SFN123`,
			ResourceStatus: 'CREATE_COMPLETE',
		},
	]),
	{
		LogicalResourceId: PRODUCTION_SFN_TOPICS[0],
		ResourceType: 'AWS::SNS::Topic',
		PhysicalResourceId: `arn:aws:sns:${REGION}:${account}:AwsCdkStack-AlarmsTopic-ALM123`,
		ResourceStatus: 'CREATE_COMPLETE',
	},
	{
		LogicalResourceId: PRODUCTION_SFN_TOPICS[1],
		ResourceType: 'AWS::SNS::Topic',
		PhysicalResourceId: `arn:aws:sns:${REGION}:${account}:AwsCdkStack-BatchCompletionTopic-CMP123`,
		ResourceStatus: 'CREATE_COMPLETE',
	},
	...PRODUCTION_EVENT_RULES.map((logicalId, idx) => ({
		LogicalResourceId: logicalId,
		ResourceType: 'AWS::Events::Rule',
		PhysicalResourceId: `AwsCdkStack-rule${idx}-EVT123`,
		ResourceStatus: 'UPDATE_COMPLETE',
	})),
	...PRODUCTION_LOG_SUBSCRIPTIONS.map(({ logicalId }) => ({
		LogicalResourceId: logicalId,
		ResourceType: 'AWS::Logs::SubscriptionFilter',
		PhysicalResourceId: 'sample-subscription-filter',
		ResourceStatus: 'UPDATE_COMPLETE',
	})),
	{
		LogicalResourceId: PRODUCTION_SCHEDULER_ROLE,
		ResourceType: 'AWS::IAM::Role',
		PhysicalResourceId: 'AwsCdkStack-DailyBatchSchedulerRole-SCH123',
		ResourceStatus: 'CREATE_COMPLETE',
	},
	// Custom Resource Lambda や無関係なロールがインベントリにあっても取り込まれないことを確かめる。
	{
		LogicalResourceId: 'LogRetentionaae0aa3c5b4d4f87b02d85b201efdd8aFD4BFC8A',
		ResourceType: 'AWS::Lambda::Function',
		PhysicalResourceId: 'AwsCdkStack-LogRetention-XYZ',
		ResourceStatus: 'CREATE_COMPLETE',
	},
	{
		LogicalResourceId: 'CustomVpcRestrictDefaultSGCustomResourceProviderRole26592FE0',
		ResourceType: 'AWS::IAM::Role',
		PhysicalResourceId: 'AwsCdkStack-CustomVpcRole-XYZ',
		ResourceStatus: 'CREATE_COMPLETE',
	},
]
