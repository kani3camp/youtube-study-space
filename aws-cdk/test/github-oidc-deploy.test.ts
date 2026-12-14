import * as fs from 'node:fs'
import * as path from 'node:path'

import * as cdk from 'aws-cdk-lib'
import { Template } from 'aws-cdk-lib/assertions'

import { AwsCdkStack } from '../lib/aws-cdk-stack'
import {
	githubSubject,
	loadGitHubDeployTargets,
} from '../lib/github-deploy-targets'
import {
	bootstrapQualifierOf,
	GitHubOidcDeployStack,
} from '../lib/github-oidc-deploy-stack'

const config = loadGitHubDeployTargets()
const dev = config.targets.development
const ISSUER = 'token.actions.githubusercontent.com'

// CloudFormation の Fn::Join / Ref を、比較しやすい `${AWS::AccountId}` 形式の文字列へ戻す。
const render = (value: unknown): string => {
	if (typeof value === 'string') return value
	const node = value as Record<string, unknown>
	if (typeof node.Ref === 'string') return '${' + node.Ref + '}'
	const join = node['Fn::Join'] as [string, unknown[]] | undefined
	if (join) return join[1].map(render).join(join[0])
	throw new Error(`Unsupported intrinsic: ${JSON.stringify(value)}`)
}

const synthTrust = () => {
	const app = new cdk.App()
	const stack = new GitHubOidcDeployStack(app, dev.trustStackName, {
		config,
		target: dev,
		bootstrapQualifier: bootstrapQualifierOf(app),
	})
	return Template.fromStack(stack).toJSON() as {
		Parameters: Record<string, { AllowedValues?: string[]; Default?: string }>
		Resources: Record<string, { Type: string; Condition?: string; Properties: any }>
	}
}

describe('GitHubOidcDeployStack', () => {
	const template = synthTrust()
	const resources = Object.values(template.Resources)
	const role = resources.find((r) => r.Type === 'AWS::IAM::Role')!.Properties

	test('defines only the deploy role and an optional OIDC provider', () => {
		expect(resources.map((r) => r.Type).sort()).toEqual([
			'AWS::IAM::OIDCProvider',
			'AWS::IAM::Role',
		])
		const provider = resources.find((r) => r.Type === 'AWS::IAM::OIDCProvider')!
		expect(provider.Condition).toBe('ShouldCreateGitHubOidcProvider')
		expect(provider.Properties).toEqual({
			Url: `https://${ISSUER}`,
			ClientIdList: ['sts.amazonaws.com'],
		})
		// 既存プロバイダーの有無は適用者が明示する（既定値で誤って作成・共有しない）。
		expect(template.Parameters.CreateGitHubOidcProvider).toEqual(
			expect.objectContaining({ AllowedValues: ['true', 'false'] }),
		)
		expect(template.Parameters.CreateGitHubOidcProvider.Default).toBeUndefined()
		expect(Object.keys(template.Parameters)).toEqual(['CreateGitHubOidcProvider'])
		expect(role.RoleName).toBe('youtube-study-space-aws-cdk-deploy-dev')
		expect(role.ManagedPolicyArns).toBeUndefined()
		expect(role.PermissionsBoundary).toBeUndefined()
	})

	test('trusts only the exact dev Environment subject, audience and owner', () => {
		const expectedSubject = [
			'repository_id:340900071',
			'repository_owner_id:54093651',
			'environment:aws-cdk-dev-deploy',
			'ref:refs/heads/dev',
			'workflow_ref:kani3camp/youtube-study-space/.github/workflows/deploy-aws-cdk.yml@refs/heads/dev',
			'job_workflow_ref:kani3camp/youtube-study-space/.github/workflows/aws-cdk-authenticated.yml@refs/heads/dev',
			'event_name:workflow_dispatch',
		].join(':')
		expect(githubSubject(config, dev)).toBe(expectedSubject)

		const statements = role.AssumeRolePolicyDocument.Statement
		expect(statements).toHaveLength(1)
		const [trust] = statements
		expect(trust.Effect).toBe('Allow')
		expect(trust.Action).toBe('sts:AssumeRoleWithWebIdentity')
		expect(Object.keys(trust.Principal)).toEqual(['Federated'])
		// 完全一致だけ。StringLike やワイルドカード、他の演算子は使わない。
		expect(trust.Condition).toEqual({
			StringEquals: {
				[`${ISSUER}:aud`]: 'sts.amazonaws.com',
				[`${ISSUER}:sub`]: expectedSubject,
				[`${ISSUER}:actor_id`]: '54093651',
			},
		})
		expect(JSON.stringify(trust.Condition)).not.toMatch(/[*?]/)
		const [, created, existing] = trust.Principal.Federated['Fn::If']
		expect(created).toEqual({ 'Fn::GetAtt': ['GitHubOidcProvider', 'Arn'] })
		expect(render(existing)).toBe(
			'arn:${AWS::Partition}:iam::${AWS::AccountId}:oidc-provider/' + ISSUER,
		)
	})

	test('allows only sts:AssumeRole on the four CDK bootstrap roles', () => {
		expect(role.Policies).toHaveLength(1)
		const statements = role.Policies[0].PolicyDocument.Statement
		expect(statements).toHaveLength(1)
		const [grant] = statements
		expect(grant.Effect).toBe('Allow')
		expect(grant.Action).toBe('sts:AssumeRole')
		expect(grant.Condition).toBeUndefined()
		expect(grant.Resource.map(render)).toEqual(
			['deploy', 'file-publishing', 'image-publishing', 'lookup'].map(
				(kind) =>
					'arn:${AWS::Partition}:iam::${AWS::AccountId}:role/cdk-hnb659fds-' +
					kind +
					'-role-${AWS::AccountId}-${AWS::Region}',
			),
		)
	})

	test('grants every bootstrap role that deploying AwsCdkStack needs', () => {
		const app = new cdk.App()
		new AwsCdkStack(app, config.stackName)
		const assembly = app.synth()
		const artifact = assembly.getStackByName(config.stackName)
		const needed = new Set<string>([artifact.assumeRoleArn!, artifact.lookupRole!.arn])
		for (const dependency of artifact.dependencies) {
			const manifest = JSON.parse(
				fs.readFileSync(path.resolve(assembly.directory, (dependency as any).file), 'utf8'),
			)
			for (const kind of ['files', 'dockerImages']) {
				for (const asset of Object.values<any>(manifest[kind] ?? {})) {
					for (const destination of Object.values<any>(asset.destinations)) {
						needed.add(destination.assumeRoleArn)
					}
				}
			}
		}
		const granted = new Set<string>(
			role.Policies[0].PolicyDocument.Statement[0].Resource.map(render),
		)
		expect([...needed].filter((arn) => !granted.has(arn))).toEqual([])
		expect(needed.size).toBe(4)
	})

	test('the deploy target contract stays dev-only and branch-pinned', () => {
		expect(Object.keys(config.targets)).toEqual(['development'])
		// bin/aws-cdk.ts が作るアプリケーションスタックと同じ名前だけをデプロイする。
		expect(config.stackName).toBe('AwsCdkStack')
		expect(dev.githubEnvironment).toBe('aws-cdk-dev-deploy')
		expect(dev.ref).toBe('refs/heads/dev')
		// DEV の Lambda が本番 GCP を向かないよう、パラメータは DEV project の値だけ。
		expect(dev.parameters).toEqual({
			GoogleCloudProject: 'test-youtube-study-space',
			GcpWifAudience:
				'//iam.googleapis.com/projects/48101442817/locations/global/workloadIdentityPools/aws-runtime/providers/aws-provider',
			GcpWifServiceAccountEmail:
				'test-youtube-study-space@appspot.gserviceaccount.com',
		})
		for (const workflow of [config.callerWorkflow, config.reusableWorkflow]) {
			expect(
				fs.existsSync(path.resolve(__dirname, '../../.github/workflows', workflow)),
			).toBe(true)
		}
	})
})
