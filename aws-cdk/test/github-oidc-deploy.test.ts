import * as fs from 'node:fs'
import * as path from 'node:path'

import * as cdk from 'aws-cdk-lib'
import { Template } from 'aws-cdk-lib/assertions'

import { configureApp } from '../lib/app'
import { AwsCdkStack } from '../lib/aws-cdk-stack'
import {
	developmentCaller,
	githubSubject,
	loadGitHubDeployTargets,
	productionRoles,
	type GitHubDeployTarget,
} from '../lib/github-deploy-targets'
import {
	bootstrapQualifierOf,
	GitHubOidcDeployStack,
} from '../lib/github-oidc-deploy-stack'
import {
	executionStack,
	PRODUCTION_BATCH_CLUSTER,
	PRODUCTION_BATCH_TASK_DEFINITION,
	PRODUCTION_EVENT_RULES,
	PRODUCTION_EXECUTION_STACK_NAME,
	PRODUCTION_LAMBDA_TARGETS,
	PRODUCTION_SFN_POLICIES,
	PRODUCTION_SFN_TOPICS,
	type StackResourceSummary,
} from '../lib/github-production-execution'
import { sampleInventory } from './support/production-inventory'

const config = loadGitHubDeployTargets()
const dev = config.targets.development
const prod = config.targets.production
const ISSUER = 'token.actions.githubusercontent.com'
const DEV_ACCOUNT = '657533259235'
const PROD_ACCOUNT = '652333062396'
const REGION = 'ap-northeast-1'

// CloudFormation の Fn::Join / Ref を、比較しやすい `${AWS::AccountId}` 形式の文字列へ戻す。
const render = (value: unknown): string => {
	if (typeof value === 'string') return value
	const node = value as Record<string, unknown>
	if (typeof node.Ref === 'string') return '${' + node.Ref + '}'
	const join = node['Fn::Join'] as [string, unknown[]] | undefined
	if (join) return join[1].map(render).join(join[0])
	throw new Error(`Unsupported intrinsic: ${JSON.stringify(value)}`)
}

const synthTrust = (target: GitHubDeployTarget) => {
	const app = new cdk.App()
	const stack = new GitHubOidcDeployStack(app, target.trustStackName, {
		config,
		target,
		bootstrapQualifier: bootstrapQualifierOf(app),
	})
	return Template.fromStack(stack).toJSON() as {
		Parameters: Record<string, { AllowedValues?: string[]; Default?: string }>
		Resources: Record<string, { Type: string; Condition?: string; Properties: any }>
		Outputs?: Record<string, { Value: unknown }>
	}
}

describe('GitHubOidcDeployStack (development)', () => {
	const template = synthTrust(dev)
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

	test('trusts the owner-only caller for the owner and the DEV-only caller for its allowlist', () => {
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

		const expectedDevCallerSubject = expectedSubject.replace(
			'workflow_ref:kani3camp/youtube-study-space/.github/workflows/deploy-aws-cdk.yml@',
			'workflow_ref:kani3camp/youtube-study-space/.github/workflows/deploy-aws-cdk-dev.yml@',
		)
		expect(expectedDevCallerSubject).not.toBe(expectedSubject)
		expect(githubSubject(config, dev, dev.githubEnvironment, 'deploy-aws-cdk-dev.yml')).toBe(
			expectedDevCallerSubject,
		)

		const statements = role.AssumeRolePolicyDocument.Statement
		expect(statements).toHaveLength(2)
		const [ownerTrust, devCallerTrust] = statements
		for (const trust of statements) {
			expect(trust.Effect).toBe('Allow')
			expect(trust.Action).toBe('sts:AssumeRoleWithWebIdentity')
			expect(Object.keys(trust.Principal)).toEqual(['Federated'])
			expect(JSON.stringify(trust.Condition)).not.toMatch(/[*?]/)
			const [, created, existing] = trust.Principal.Federated['Fn::If']
			expect(created).toEqual({ 'Fn::GetAtt': ['GitHubOidcProvider', 'Arn'] })
			expect(render(existing)).toBe(
				`arn:\${AWS::Partition}:iam::${DEV_ACCOUNT}:oidc-provider/${ISSUER}`,
			)
		}
		// 完全一致だけ。StringLike やワイルドカード、他の演算子は使わない。
		// オーナー専用の入口（deploy-aws-cdk.yml）は、DEV でもオーナー 1 人の文字列のまま。
		expect(ownerTrust.Condition).toEqual({
			StringEquals: {
				[`${ISSUER}:aud`]: 'sts.amazonaws.com',
				[`${ISSUER}:sub`]: expectedSubject,
				[`${ISSUER}:actor_id`]: '54093651',
			},
		})
		// DEV 専用の入口（deploy-aws-cdk-dev.yml）だけが、オーナーと AI 用アカウント（chee-su）を許す。
		// StringEquals の配列は OR で、sub が入口を固定するので、許可リストは旧入口へ広がらない。
		expect(devCallerTrust.Condition).toEqual({
			StringEquals: {
				[`${ISSUER}:aud`]: 'sts.amazonaws.com',
				[`${ISSUER}:sub`]: expectedDevCallerSubject,
				[`${ISSUER}:actor_id`]: ['54093651', '370935761'],
			},
		})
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
					`arn:\${AWS::Partition}:iam::${DEV_ACCOUNT}:role/cdk-hnb659fds-${kind}-role-${DEV_ACCOUNT}-${REGION}`,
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
		// AwsCdkStack は環境非依存で合成し、デプロイ時の資格情報（DEV に固定）のアカウント・リージョンを使う。
		const resolved = [...needed].map((arn) =>
			arn
				.split('${AWS::AccountId}').join(DEV_ACCOUNT)
				.split('${AWS::Region}').join(REGION),
		)
		const granted = new Set<string>(
			role.Policies[0].PolicyDocument.Statement[0].Resource.map(render),
		)
		expect(resolved.filter((arn) => !granted.has(arn))).toEqual([])
		expect(needed.size).toBe(4)
	})
})

describe('GitHubOidcDeployStack (production)', () => {
	const template = synthTrust(prod)
	const resources = template.Resources
	const deployRole = resources.GitHubCdkDeployRole.Properties
	const stackRole = resources.ProductionStackRole.Properties
	const diffRole = resources.GitHubCdkDiffRole.Properties
	const diffFilePublishingRole = resources.ProductionDiffFilePublishingRole.Properties
	const diffStackRole = resources.ProductionDiffStackRole.Properties
	const roles = productionRoles(prod)
	const assetsBucket = `cdk-hnb659fds-assets-${PROD_ACCOUNT}-${REGION}`
	const assetsBucketArn = `arn:aws:s3:::${assetsBucket}`

	const iamWildcardMatch = (pattern: string, value: string): boolean => {
		const escaped = pattern.replace(/[.+^${}()|[\]\\]/g, '\\$&').replace(/\*/g, '.*').replace(/\?/g, '.')
		return new RegExp(`^${escaped}$`).test(value)
	}
	const statementMatchesActionAndResource = (stmt: any, action: string, resourceArn: string): boolean => {
		const actions: string[] = Array.isArray(stmt.Action) ? stmt.Action : [stmt.Action]
		const resList: string[] = (Array.isArray(stmt.Resource) ? stmt.Resource : [stmt.Resource]).map(render)
		return (
			actions.some((a) => iamWildcardMatch(a, action)) &&
			resList.some((r) => iamWildcardMatch(r, resourceArn))
		)
	}

	test('treats a cloned production target value identically (no reference-identity reliance)', () => {
		const clonedProdTemplate = synthTrust({ ...prod })
		expect(clonedProdTemplate.Resources.ProductionStackRole).toBeDefined()
		expect(clonedProdTemplate.Resources.ProductionDiffStackRole).toBeDefined()
		expect(clonedProdTemplate.Resources.ProductionDiffFilePublishingRole).toBeDefined()
		expect(clonedProdTemplate.Resources.GitHubCdkDiffRole).toBeDefined()
		expect(clonedProdTemplate.Resources.GitHubCdkDeployRole.Properties.Policies[0].PolicyName).toBe(
			'AssumeProductionRolesOnly',
		)
	})

	test('defines separated deploy and diff OIDC/stack/file-publishing roles plus an optional OIDC provider', () => {
		expect(Object.values(resources).map((r) => r.Type).sort()).toEqual([
			'AWS::IAM::OIDCProvider',
			'AWS::IAM::Role',
			'AWS::IAM::Role',
			'AWS::IAM::Role',
			'AWS::IAM::Role',
			'AWS::IAM::Role',
		])
		expect(deployRole.RoleName).toBe('youtube-study-space-aws-cdk-deploy-prod')
		expect(stackRole.RoleName).toBe('youtube-study-space-aws-cdk-stack-prod')
		expect(diffRole.RoleName).toBe('youtube-study-space-aws-cdk-diff-prod')
		expect(diffFilePublishingRole.RoleName).toBe('youtube-study-space-aws-cdk-file-diff-prod')
		expect(diffStackRole.RoleName).toBe('youtube-study-space-aws-cdk-stack-diff-prod')
		expect(deployRole.ManagedPolicyArns).toBeUndefined()
		expect(stackRole.ManagedPolicyArns).toBeUndefined()
		expect(diffRole.ManagedPolicyArns).toBeUndefined()
		expect(diffFilePublishingRole.ManagedPolicyArns).toBeUndefined()
		expect(diffStackRole.ManagedPolicyArns).toBeUndefined()
	})

	test('trusts distinct exact OIDC subjects for aws-cdk-prod-deploy and aws-cdk-prod-diff on main', () => {
		const expectedDeploySubject = [
			'repository_id:340900071',
			'repository_owner_id:54093651',
			'environment:aws-cdk-prod-deploy',
			'ref:refs/heads/main',
			'workflow_ref:kani3camp/youtube-study-space/.github/workflows/deploy-aws-cdk.yml@refs/heads/main',
			'job_workflow_ref:kani3camp/youtube-study-space/.github/workflows/aws-cdk-authenticated.yml@refs/heads/main',
			'event_name:workflow_dispatch',
		].join(':')
		const expectedDiffSubject = expectedDeploySubject.replace(
			'environment:aws-cdk-prod-deploy',
			'environment:aws-cdk-prod-diff',
		)
		expect(githubSubject(config, prod)).toBe(expectedDeploySubject)
		expect(githubSubject(config, prod, prod.diffGithubEnvironment)).toBe(expectedDiffSubject)

		const [deployTrust] = deployRole.AssumeRolePolicyDocument.Statement
		expect(deployTrust.Condition).toEqual({
			StringEquals: {
				[`${ISSUER}:aud`]: 'sts.amazonaws.com',
				[`${ISSUER}:sub`]: expectedDeploySubject,
				[`${ISSUER}:actor_id`]: '54093651',
			},
		})
		const [diffTrust] = diffRole.AssumeRolePolicyDocument.Statement
		expect(diffTrust.Condition).toEqual({
			StringEquals: {
				[`${ISSUER}:aud`]: 'sts.amazonaws.com',
				[`${ISSUER}:sub`]: expectedDiffSubject,
				[`${ISSUER}:actor_id`]: '54093651',
			},
		})
		expect(JSON.stringify(deployTrust.Condition)).not.toMatch(/[*?]/)
		expect(JSON.stringify(diffTrust.Condition)).not.toMatch(/[*?]/)
	})

	test('never trusts the DEV-only caller or its delegated account', () => {
		// 本番の各ロールの信頼はオーナー専用の入口の statement 1 つだけ。
		for (const trusted of [deployRole, diffRole]) {
			expect(trusted.AssumeRolePolicyDocument.Statement).toHaveLength(1)
		}
		const text = JSON.stringify(template)
		expect(text).not.toContain(config.developmentCaller.workflow)
		expect(text).not.toContain('370935761')
		expect(text).not.toContain('chee-su')
	})

	test('deploy role and diff role assume strictly separated least-privilege roles (never admin bootstrap deploy)', () => {
		const deployGranted = deployRole.Policies[0].PolicyDocument.Statement[0].Resource.map(render)
		expect(deployGranted).toEqual([
			`arn:\${AWS::Partition}:iam::${PROD_ACCOUNT}:role/cdk-hnb659fds-file-publishing-role-${PROD_ACCOUNT}-${REGION}`,
			`arn:\${AWS::Partition}:iam::${PROD_ACCOUNT}:role/cdk-hnb659fds-image-publishing-role-${PROD_ACCOUNT}-${REGION}`,
			roles.stack,
		])
		expect(JSON.stringify(deployGranted)).not.toContain('deploy-role')
		expect(JSON.stringify(deployGranted)).not.toContain('lookup-role')
		expect(JSON.stringify(deployGranted)).not.toContain('cfn-exec-role')

		// diff ロールは diff 専用の file-publishing と diff 専用 stack ロールだけを引き受け、
		// 共有 bootstrap ロール（file-publishing / image-publishing / deploy / lookup）を一切引き受けない。
		const diffGranted = diffRole.Policies[0].PolicyDocument.Statement[0].Resource.map(render)
		expect(diffGranted).toEqual([roles.diffFilePublishing, roles.diffStack])
		expect(JSON.stringify(diffGranted)).not.toContain('cdk-hnb659fds-')
		expect(JSON.stringify(diffGranted)).not.toContain('image-publishing')
		expect(JSON.stringify(diffGranted)).not.toContain(roles.stack)
	})

	test('diff identity cannot write or delete deploy S3 objects (zip assets or root templates) in IAM', () => {
		const [filePubTrust] = diffFilePublishingRole.AssumeRolePolicyDocument.Statement
		expect(filePubTrust).toEqual({
			Effect: 'Allow',
			Action: 'sts:AssumeRole',
			Principal: { AWS: { 'Fn::GetAtt': ['GitHubCdkDiffRole', 'Arn'] } },
		})

		const allDiffStatements = [
			...diffRole.Policies[0].PolicyDocument.Statement,
			...diffFilePublishingRole.Policies[0].PolicyDocument.Statement,
			...diffStackRole.Policies[0].PolicyDocument.Statement,
		] as any[]

		// s3:Delete* は diff のどのロールにも付与されない。
		expect(JSON.stringify(allDiffStatements)).not.toContain('s3:Delete')

		const deployOnlyObjects = [
			`${assetsBucketArn}/deadbeef0123456789abcdef.zip`,
			`${assetsBucketArn}/deadbeef0123456789abcdef.json`,
			`${assetsBucketArn}/cdk-diff/evil.zip`,
		]
		for (const objectArn of deployOnlyObjects) {
			for (const action of ['s3:PutObject', 's3:DeleteObject', 's3:AbortMultipartUpload']) {
				const allowed = allDiffStatements.some(
					(s) => s.Effect === 'Allow' && statementMatchesActionAndResource(s, action, objectArn),
				)
				expect({ objectArn, action, allowed }).toEqual({ objectArn, action, allowed: false })
			}
		}

		// cdk-diff/*.json への PutObject だけが許可される。
		const diffTemplateArn = `${assetsBucketArn}/cdk-diff/abc123.json`
		expect(
			diffFilePublishingRole.Policies[0].PolicyDocument.Statement.some(
				(s: any) => s.Effect === 'Allow' && statementMatchesActionAndResource(s, 's3:PutObject', diffTemplateArn),
			),
		).toBe(true)
		const listStmt = diffFilePublishingRole.Policies[0].PolicyDocument.Statement.find(
			(s: any) => s.Action === 's3:ListBucket',
		)
		expect(listStmt.Condition).toEqual({ StringLike: { 's3:prefix': ['cdk-diff/*.json'] } })
	})

	test('diff stack role allows stack-scoped DescribeChangeSet and scopes CreateChangeSet/TemplateUrl, denies IMPORT, and never executes change sets', () => {
		const [trust] = diffStackRole.AssumeRolePolicyDocument.Statement
		expect(trust).toEqual({
			Effect: 'Allow',
			Action: 'sts:AssumeRole',
			Principal: { AWS: { 'Fn::GetAtt': ['GitHubCdkDiffRole', 'Arn'] } },
		})
		const statements = diffStackRole.Policies[0].PolicyDocument.Statement as any[]
		const serialized = JSON.stringify(statements)
		expect(serialized).not.toContain('ExecuteChangeSet')
		expect(serialized).not.toContain('gha-*')
		expect(serialized).not.toContain('UpdateStack')
		expect(serialized).not.toContain('CreateStack')
		expect(serialized).not.toContain('DeleteStack')

		// 本番 CDK diff で名前条件付き DescribeChangeSet が AccessDenied となったため、AwsCdkStack ARN だけに限定する。
		const generalRead = statements.find((s) => Array.isArray(s.Action) && s.Action.includes('cloudformation:DescribeStacks'))
		expect(generalRead.Action).toContain('cloudformation:DescribeChangeSet')
		expect(generalRead.Resource).toBe(
			`arn:aws:cloudformation:${REGION}:${PROD_ACCOUNT}:stack/AwsCdkStack/*`,
		)
		expect(generalRead.Condition).toBeUndefined()
		expect(statements.filter((s) => s.Action === 'cloudformation:DescribeChangeSet')).toEqual([])

		const create = statements.find((s) => s.Effect === 'Allow' && s.Action === 'cloudformation:CreateChangeSet')
		expect(create.Condition.ArnEquals).toEqual({ 'cloudformation:RoleArn': roles.execution })
		expect(create.Condition.Null).toEqual({ 'cloudformation:ImportResourceTypes': 'true' })
		expect(create.Condition.StringLike['cloudformation:ChangeSetName']).toEqual([
			'cdk-diff-change-set-*',
			`arn:aws:cloudformation:${REGION}:${PROD_ACCOUNT}:changeSet/cdk-diff-change-set-*/*`,
		])
		expect(create.Condition.StringLike['cloudformation:TemplateUrl']).toEqual([
			`https://s3.${REGION}.amazonaws.com/${assetsBucket}/cdk-diff/*.json`,
			`https://${assetsBucket}.s3.${REGION}.amazonaws.com/cdk-diff/*.json`,
		])

		const denyImport = statements.find(
			(s) => s.Effect === 'Deny' && s.Action === 'cloudformation:CreateChangeSet' && s.Condition?.Null?.['cloudformation:ImportResourceTypes'] === 'false',
		)
		expect(denyImport).toBeDefined()

		const s3Get = statements.find((s) => s.Effect === 'Allow' && s.Action === 's3:GetObject')
		expect(s3Get.Resource).toBe(`${assetsBucketArn}/cdk-diff/*.json`)
	})

	test('both stack roles may read only the execution role in IAM', () => {
		for (const id of ['ProductionStackRole', 'ProductionDiffStackRole']) {
			const statements = resources[id].Properties.Policies[0].PolicyDocument.Statement as any[]
			expect(statements.filter((s) => JSON.stringify(s.Action).includes('iam:'))).toEqual([
				{
					Effect: 'Allow',
					Resource: productionRoles(prod).execution,
					Action: ['iam:GetRole', 'iam:ListRolePolicies', 'iam:ListAttachedRolePolicies', 'iam:GetRolePolicy'],
				},
				{
					Effect: 'Allow',
					Resource: productionRoles(prod).execution,
					Action: 'iam:PassRole',
					Condition: { StringEquals: { 'iam:PassedToService': 'cloudformation.amazonaws.com' } },
				},
			])
		}
	})

	test('production deploy stack role scopes gha-* change sets, TemplateUrl, denies IMPORT and cdk-diff/*, and pins RoleArn', () => {
		const [trust] = stackRole.AssumeRolePolicyDocument.Statement
		expect(trust).toEqual({
			Effect: 'Allow',
			Action: 'sts:AssumeRole',
			Principal: { AWS: { 'Fn::GetAtt': ['GitHubCdkDeployRole', 'Arn'] } },
		})
		const statements = stackRole.Policies[0].PolicyDocument.Statement as any[]
		const stackArn = `arn:aws:cloudformation:${REGION}:${PROD_ACCOUNT}:stack/AwsCdkStack/*`
		const readStmt = statements.find((s) => Array.isArray(s.Action) && s.Action.includes('cloudformation:DescribeStacks'))
		expect(readStmt.Action).toContain('cloudformation:ListChangeSets')

		const create = statements.find((s) => s.Effect === 'Allow' && s.Action === 'cloudformation:CreateChangeSet')
		expect(create.Resource).toBe(stackArn)
		expect(create.Condition.ArnEquals).toEqual({ 'cloudformation:RoleArn': roles.execution })
		expect(create.Condition.Null).toEqual({ 'cloudformation:ImportResourceTypes': 'true' })
		expect(create.Condition.StringLike['cloudformation:ChangeSetName']).toEqual([
			'gha-*',
			`arn:aws:cloudformation:${REGION}:${PROD_ACCOUNT}:changeSet/gha-*/*`,
		])
		expect(create.Condition.StringLike['cloudformation:TemplateUrl']).toEqual([
			`https://s3.${REGION}.amazonaws.com/${assetsBucket}/*.json`,
			`https://${assetsBucket}.s3.${REGION}.amazonaws.com/*.json`,
		])

		const denyImport = statements.find(
			(s) => s.Effect === 'Deny' && s.Action === 'cloudformation:CreateChangeSet' && s.Condition?.Null?.['cloudformation:ImportResourceTypes'] === 'false',
		)
		expect(denyImport).toBeDefined()
		const denyDiffTemplateUrl = statements.find(
			(s) =>
				s.Effect === 'Deny' &&
				s.Action === 'cloudformation:CreateChangeSet' &&
				Array.isArray(s.Condition?.StringLike?.['cloudformation:TemplateUrl']),
		)
		expect(denyDiffTemplateUrl.Condition.StringLike['cloudformation:TemplateUrl']).toEqual([
			`https://s3.${REGION}.amazonaws.com/${assetsBucket}/cdk-diff/*`,
			`https://${assetsBucket}.s3.${REGION}.amazonaws.com/cdk-diff/*`,
		])
		const denyDiffS3Get = statements.find((s) => s.Effect === 'Deny' && s.Action === 's3:GetObject')
		expect(denyDiffS3Get.Resource).toBe(`${assetsBucketArn}/cdk-diff/*`)

		const executeStmt = statements.find((s) => s.Action === 'cloudformation:ExecuteChangeSet')
		expect(executeStmt.Resource).toBe(stackArn)
		expect(executeStmt.Condition.StringLike['cloudformation:ChangeSetName']).toEqual([
			'gha-*',
			`arn:aws:cloudformation:${REGION}:${PROD_ACCOUNT}:changeSet/gha-*/*`,
		])

		const passRole = statements.find((s) => s.Action === 'iam:PassRole')
		expect(passRole).toEqual({
			Effect: 'Allow',
			Resource: roles.execution,
			Action: 'iam:PassRole',
			Condition: { StringEquals: { 'iam:PassedToService': 'cloudformation.amazonaws.com' } },
		})

		// 直接の UpdateStack / CreateStack / DeleteStack は許可しない。
		const serialized = JSON.stringify(statements)
		expect(serialized).not.toContain('UpdateStack')
		expect(serialized).not.toContain('CreateStack')
		expect(serialized).not.toContain('DeleteStack')
	})

	test('production deploy and diff modes emit identical templates while isolating diff template uploads under cdk-diff/*.json', () => {
		const normalApp = new cdk.App()
		configureApp(normalApp, false)
		const normalTemplate = normalApp.synth().getStackByName(config.stackName).template

		const deployApp = new cdk.App()
		configureApp(deployApp, 'deploy')
		const deployAssembly = deployApp.synth()
		const deployArtifact = deployAssembly.getStackByName(config.stackName)
		expect(deployArtifact.assumeRoleArn).toBe(roles.stack)
		expect(deployArtifact.lookupRole?.arn).toBe(roles.stack)
		expect(deployArtifact.cloudFormationExecutionRoleArn).toBe(roles.execution)
		expect(deployArtifact.template).toEqual(normalTemplate)

		const diffApp = new cdk.App()
		configureApp(diffApp, 'diff')
		const diffAssembly = diffApp.synth()
		const diffArtifact = diffAssembly.getStackByName(config.stackName)
		expect(diffArtifact.assumeRoleArn).toBe(roles.diffStack)
		expect(diffArtifact.lookupRole?.arn).toBe(roles.diffStack)
		expect(diffArtifact.cloudFormationExecutionRoleArn).toBe(roles.execution)
		// diff の合成テンプレートは通常 / deploy とバイト同一（zip アセットの S3Key に cdk-diff/ が混入しない）。
		expect(diffArtifact.template).toEqual(normalTemplate)
		expect(diffArtifact.stackTemplateAssetObjectUrl).toMatch(
			/^s3:\/\/cdk-hnb659fds-assets-\$\{AWS::AccountId\}-\$\{AWS::Region\}\/cdk-diff\/[0-9a-f]{64}\.json$/,
		)

		// diff アセットマニフェストの .template.json だけが cdk-diff/*.json + diffFilePublishingRole へ向き、
		// toolkit-lib が diff で公開対象にするファイルアセット（.template.json）はすべて diff ロールの権限内に収まる。
		const diffTemplateRoles = new Set<string>([diffArtifact.assumeRoleArn!, diffArtifact.lookupRole!.arn])
		let templateEntries = 0
		let zipEntries = 0
		for (const dependency of diffArtifact.dependencies) {
			const manifest = JSON.parse(
				fs.readFileSync(path.resolve(diffAssembly.directory, (dependency as any).file), 'utf8'),
			)
			for (const asset of Object.values<any>(manifest.files ?? {})) {
				const dest = Object.values<any>(asset.destinations)[0]
				if (asset.source.path.endsWith('.template.json')) {
					templateEntries++
					expect(dest.objectKey).toMatch(/^cdk-diff\/[0-9a-f]{64}\.json$/)
					expect(dest.assumeRoleArn).toBe(roles.diffFilePublishing)
					diffTemplateRoles.add(dest.assumeRoleArn)
				} else {
					zipEntries++
					expect(dest.objectKey).not.toMatch(/^cdk-diff\//)
				}
			}
		}
		expect(templateEntries).toBe(1)
		expect(zipEntries).toBeGreaterThan(0)
		const diffGranted = new Set<string>(diffRole.Policies[0].PolicyDocument.Statement[0].Resource.map(render))
		expect([...diffTemplateRoles].filter((arn) => !diffGranted.has(arn))).toEqual([])

		const needed = new Set<string>([deployArtifact.assumeRoleArn!, deployArtifact.lookupRole!.arn])
		for (const dependency of deployArtifact.dependencies) {
			const manifest = JSON.parse(
				fs.readFileSync(path.resolve(deployAssembly.directory, (dependency as any).file), 'utf8'),
			)
			for (const kind of ['files', 'dockerImages']) {
				for (const asset of Object.values<any>(manifest[kind] ?? {})) {
					for (const destination of Object.values<any>(asset.destinations)) {
						needed.add(destination.assumeRoleArn)
					}
				}
			}
		}
		const resolved = [...needed].map((arn) =>
			arn
				.split('${AWS::AccountId}').join(PROD_ACCOUNT)
				.split('${AWS::Region}').join(REGION)
				.split('${AWS::Partition}').join('aws'),
		)
		const granted = new Set<string>(
			deployRole.Policies[0].PolicyDocument.Statement[0].Resource
				.map(render)
				.map((arn: string) => arn.split('${AWS::Partition}').join('aws')),
		)
		expect(resolved.filter((arn) => !granted.has(arn))).toEqual([])
		expect(needed.size).toBe(3)
	})
})

describe('AwsCdkGitHubExecutionProd (least-privilege execution role and SFN permissions boundary)', () => {
	const synthExecution = (inventory = sampleInventory()) => {
		const app = new cdk.App()
		const stack = executionStack(app, config, inventory)
		return Template.fromStack(stack).toJSON() as {
			Resources: Record<string, { Type: string; Properties: any }>
			Outputs: Record<string, { Value: unknown }>
		}
	}

	test('production resource allowlist matches the synthesized AwsCdkStack 1-to-1', () => {
		const app = new cdk.App()
		const stack = new AwsCdkStack(app, config.stackName)
		const resources = Template.fromStack(stack).toJSON().Resources as Record<
			string,
			{ Type: string; Properties: any }
		>

		// 7 image Lambdas (excluding Custom Resource providers without FunctionName)
		const userLambdaIds = Object.entries(resources)
			.filter(([, r]) => r.Type === 'AWS::Lambda::Function' && typeof r.Properties?.FunctionName === 'string')
			.map(([id]) => id)
			.sort()
		expect(PRODUCTION_LAMBDA_TARGETS.map((t) => t.logicalId).sort()).toEqual(userLambdaIds)
		for (const entry of PRODUCTION_LAMBDA_TARGETS) {
			const fn = resources[entry.logicalId]
			expect(fn.Type).toBe('AWS::Lambda::Function')
			expect(fn.Properties.FunctionName).toBe(entry.functionName)
			expect(fn.Properties.Role).toEqual({ 'Fn::GetAtt': [entry.serviceRoleLogicalId, 'Arn'] })
			expect(resources[entry.serviceRoleLogicalId].Type).toBe('AWS::IAM::Role')
		}

		// Batch TaskDefinition & its two roles
		const td = resources[PRODUCTION_BATCH_TASK_DEFINITION.logicalId]
		expect(td.Type).toBe('AWS::ECS::TaskDefinition')
		expect(td.Properties.Family).toBe(PRODUCTION_BATCH_TASK_DEFINITION.family)
		expect(td.Properties.ExecutionRoleArn).toEqual({
			'Fn::GetAtt': [PRODUCTION_BATCH_TASK_DEFINITION.executionRoleLogicalId, 'Arn'],
		})
		expect(td.Properties.TaskRoleArn).toEqual({
			'Fn::GetAtt': [PRODUCTION_BATCH_TASK_DEFINITION.taskRoleLogicalId, 'Arn'],
		})

		// Exactly the 4 SFN IAM::Policy resources referencing DailyBatchTaskDefinition
		const referencingPolicies = Object.entries(resources)
			.filter(
				([id, r]) =>
					id !== PRODUCTION_BATCH_TASK_DEFINITION.logicalId &&
					JSON.stringify(r).includes(PRODUCTION_BATCH_TASK_DEFINITION.logicalId),
			)
			.map(([id, r]) => ({ id, type: r.Type }))
		expect(referencingPolicies.every((p) => p.type === 'AWS::IAM::Policy')).toBe(true)
		expect(referencingPolicies.map((p) => p.id).sort()).toEqual(
			PRODUCTION_SFN_POLICIES.map((p) => p.policyLogicalId).sort(),
		)
		for (const entry of PRODUCTION_SFN_POLICIES) {
			const pol = resources[entry.policyLogicalId]
			expect(pol.Properties.Roles).toEqual([{ Ref: entry.roleLogicalId }])
			expect(resources[entry.roleLogicalId].Type).toBe('AWS::IAM::Role')
		}

		// SNS topics used by the 4 SFN policies
		for (const topicId of PRODUCTION_SFN_TOPICS) {
			expect(resources[topicId].Type).toBe('AWS::SNS::Topic')
		}
	})

	test('defines only the execution role and SFN permissions boundary with strict scoping', () => {
		const template = synthExecution()
		expect(Object.values(template.Resources).map((r) => r.Type).sort()).toEqual([
			'AWS::IAM::ManagedPolicy',
			'AWS::IAM::Role',
		])

		const role = template.Resources.ExecutionRole.Properties
		const boundary = template.Resources.SfnRolePermissionsBoundary.Properties
		expect(role.RoleName).toBe('youtube-study-space-aws-cdk-cfn-exec-prod')
		expect(boundary.ManagedPolicyName).toBe('youtube-study-space-aws-cdk-sfn-boundary-prod')

		// Confused-deputy protection on CloudFormation trust policy
		expect(role.AssumeRolePolicyDocument.Statement).toEqual([
			{
				Effect: 'Allow',
				Action: 'sts:AssumeRole',
				Principal: { Service: 'cloudformation.amazonaws.com' },
				Condition: {
					StringEquals: { 'aws:SourceAccount': PROD_ACCOUNT },
					ArnLike: {
						'aws:SourceArn': `arn:aws:cloudformation:${REGION}:${PROD_ACCOUNT}:stack/AwsCdkStack/*`,
					},
				},
			},
		])

		const statements = role.Policies[0].PolicyDocument.Statement as any[]
		const lambdaUpdate = statements.find((s) => Array.isArray(s.Action) && s.Action.includes('lambda:UpdateFunctionCode'))
		expect(lambdaUpdate.Action).toContain('lambda:GetFunctionConfiguration')
		expect(lambdaUpdate.Resource).toHaveLength(7)
		expect(lambdaUpdate.Resource).toEqual(
			PRODUCTION_LAMBDA_TARGETS.map((t) => `arn:aws:lambda:${REGION}:${PROD_ACCOUNT}:function:${t.functionName}`),
		)

		const lambdaPass = statements.find(
			(s) => s.Action === 'iam:PassRole' && s.Condition?.StringEquals?.['iam:PassedToService'] === 'lambda.amazonaws.com',
		)
		expect(lambdaPass.Resource).toHaveLength(7)
		expect(JSON.stringify(lambdaPass.Resource)).not.toContain('CustomVpc')
		expect(JSON.stringify(lambdaPass.Resource)).not.toContain('LogRetention')

		const ecsRegister = statements.find((s) => Array.isArray(s.Action) && s.Action.includes('ecs:RegisterTaskDefinition'))
		expect(ecsRegister).toEqual({
			Effect: 'Allow',
			Action: ['ecs:RegisterTaskDefinition', 'ecs:ListTagsForResource'],
			Resource: `arn:aws:ecs:${REGION}:${PROD_ACCOUNT}:task-definition/${PRODUCTION_BATCH_TASK_DEFINITION.family}:*`,
		})

		const ecsTag = statements.find((s) => s.Action === 'ecs:TagResource')
		expect(ecsTag).toEqual({
			Effect: 'Allow',
			Action: 'ecs:TagResource',
			Resource: `arn:aws:ecs:${REGION}:${PROD_ACCOUNT}:task-definition/${PRODUCTION_BATCH_TASK_DEFINITION.family}:*`,
			Condition: { StringEquals: { 'ecs:CreateAction': 'RegisterTaskDefinition' } },
		})

		const ecsDescribeDeregister = statements.find(
			(s) => Array.isArray(s.Action) && s.Action.includes('ecs:DeregisterTaskDefinition'),
		)
		expect(ecsDescribeDeregister).toEqual({
			Effect: 'Allow',
			Action: ['ecs:DescribeTaskDefinition', 'ecs:DeregisterTaskDefinition'],
			Resource: '*',
			Condition: { StringEquals: { 'aws:RequestedRegion': REGION } },
		})

		const describeSecurityGroups = statements.filter((s) => JSON.stringify(s.Action).includes('ec2:'))
		expect(describeSecurityGroups).toEqual([
			{
				Effect: 'Allow',
				Action: 'ec2:DescribeSecurityGroups',
				Resource: '*',
				Condition: { StringEquals: { 'aws:RequestedRegion': REGION } },
			},
		])
		const describeClusters = statements.filter((s) => s.Action === 'ecs:DescribeClusters')
		expect(describeClusters).toEqual([
			{
				Effect: 'Allow',
				Action: 'ecs:DescribeClusters',
				Resource: [`arn:aws:ecs:${REGION}:${PROD_ACCOUNT}:cluster/AwsCdkStack-BatchCluster-ABC123`],
			},
		])
		expect(JSON.stringify(describeClusters)).not.toContain('*')
		const getRole = statements.filter((s) => s.Action === 'iam:GetRole')
		expect(getRole).toHaveLength(1)
		expect(getRole[0].Resource).toEqual([
			`arn:aws:iam::${PROD_ACCOUNT}:role/AwsCdkStack-DailyBatchExecRole-EX123`,
			`arn:aws:iam::${PROD_ACCOUNT}:role/AwsCdkStack-DailyBatchTaskRole-TK123`,
			...PRODUCTION_LAMBDA_TARGETS.map(
				(_, idx) => `arn:aws:iam::${PROD_ACCOUNT}:role/AwsCdkStack-lambdaRole${idx}-ABC123`,
			),
			`arn:aws:iam::${PROD_ACCOUNT}:role/AwsCdkStack-DailyBatchSchedulerRole-SCH123`,
		])
		expect(getRole[0].Resource).toHaveLength(10)
		expect(JSON.stringify(getRole)).not.toContain('*')

		expect(statements.filter((s) => JSON.stringify(s.Action).includes('events:'))).toEqual([
			{
				Effect: 'Allow',
				Action: ['events:DescribeRule', 'events:ListTargetsByRule', 'events:ListTagsForResource'],
				Resource: PRODUCTION_EVENT_RULES.map(
					(_, idx) => `arn:aws:events:${REGION}:${PROD_ACCOUNT}:rule/AwsCdkStack-rule${idx}-EVT123`,
				),
			},
		])
		expect(statements.filter((s) => JSON.stringify(s.Action).includes('logs:'))).toEqual([
			{
				Effect: 'Allow',
				Action: ['logs:DescribeSubscriptionFilters', 'logs:PutSubscriptionFilter'],
				Resource: [
					'sns_notify_discord',
					'start_daily_batch',
					'set_desired_max_seats',
					'youtube_organize_database',
					'check_live_stream_status',
					'update_work_name_trend',
				].flatMap((name) => {
					const arn = `arn:aws:logs:${REGION}:${PROD_ACCOUNT}:log-group:/aws/lambda/${name}`
					return [arn, `${arn}:*`]
				}),
			},
		])

		// UpdateFunctionConfiguration の多層防御: Layer / VPC / Subnet / SecurityGroup はキーごとに別 Deny で拒否する。
		for (const key of ['lambda:Layer', 'lambda:VpcIds', 'lambda:SubnetIds', 'lambda:SecurityGroupIds']) {
			const denyStmt = statements.find(
				(s) =>
					s.Effect === 'Deny' &&
					s.Action === 'lambda:UpdateFunctionConfiguration' &&
					s.Resource === '*' &&
					s.Condition?.Null?.[key] === 'false',
			)
			expect(denyStmt).toBeDefined()
			// 各 Deny ステートメントは 1 キーだけを持つ（AND 評価による抜け穴を防ぐ）。
			expect(Object.keys(denyStmt.Condition.Null)).toEqual([key])
		}

		// 許可対象の 7 Lambda が実際にイメージ形式で Layer / VPC を使っていないことを合成結果で固定する。
		const appCheck = new cdk.App()
		const appStackCheck = new AwsCdkStack(appCheck, config.stackName)
		const appTemplateResources = Template.fromStack(appStackCheck).toJSON().Resources as Record<
			string,
			{ Properties: any }
		>
		for (const targetFn of PRODUCTION_LAMBDA_TARGETS) {
			const props = appTemplateResources[targetFn.logicalId].Properties
			expect(props.PackageType).toBe('Image')
			expect(props.VpcConfig).toBeUndefined()
			expect(props.Layers).toBeUndefined()
		}

		const ecsPass = statements.find(
			(s) => s.Action === 'iam:PassRole' && s.Condition?.StringEquals?.['iam:PassedToService'] === 'ecs-tasks.amazonaws.com',
		)
		expect(ecsPass.Resource).toEqual([
			`arn:aws:iam::${PROD_ACCOUNT}:role/AwsCdkStack-DailyBatchExecRole-EX123`,
			`arn:aws:iam::${PROD_ACCOUNT}:role/AwsCdkStack-DailyBatchTaskRole-TK123`,
		])

		// SFN inline policy writes MUST require the SFN Permissions Boundary!
		const putPolicy = statements.find((s) => s.Action === 'iam:PutRolePolicy')
		expect(putPolicy.Resource).toHaveLength(4)
		expect(putPolicy.Condition).toEqual({
			ArnEquals: { 'iam:PermissionsBoundary': { Ref: 'SfnRolePermissionsBoundary' } },
		})

		// Dangerous IAM / infra actions must NEVER be granted to the execution role
		const serialized = JSON.stringify(statements)
		for (const forbidden of [
			'iam:DeleteRolePolicy',
			'iam:AttachRolePolicy',
			'iam:CreateRole',
			'iam:DeleteRole',
			'iam:UpdateAssumeRolePolicy',
			'iam:PutRolePermissionsBoundary',
			'iam:DeleteRolePermissionsBoundary',
			'iam:CreatePolicyVersion',
			'lambda:CreateFunction',
			'lambda:DeleteFunction',
			'lambda:AddPermission',
			'lambda:RemovePermission',
			'events:Put',
			'events:RemoveTargets',
			'logs:DeleteSubscriptionFilter',
			'sns:',
			'secretsmanager:',
			'apigateway:',
			'scheduler:',
			'states:',
		]) {
			expect(serialized).not.toContain(forbidden)
		}
	})

	test('execution role resolves BootstrapVersion via the single CDK bootstrap SSM parameter only', () => {
		const template = synthExecution()
		const statements = template.Resources.ExecutionRole.Properties.Policies[0].PolicyDocument.Statement as any[]
		// BootstrapVersion（AWS::SSM::Parameter::Value<String>）の解決は、当該パラメータ 1 つへの
		// ssm:GetParameters だけで足りる。{{resolve:ssm:...}} 動的参照用の ssm:GetParameter や
		// ssm:* / parameter/* のような広い許可は持たせない。
		const ssmStatements = statements.filter((s) => JSON.stringify(s.Action).includes('ssm:'))
		expect(ssmStatements).toHaveLength(1)
		expect(ssmStatements[0]).toEqual({
			Effect: 'Allow',
			Action: 'ssm:GetParameters',
			Resource: `arn:aws:ssm:${REGION}:${PROD_ACCOUNT}:parameter/cdk-bootstrap/hnb659fds/version`,
		})
		expect(JSON.stringify(ssmStatements)).not.toContain('*')
	})

	test('a custom bootstrap qualifier redirects the BootstrapVersion SSM parameter ARN', () => {
		const app = new cdk.App()
		const stack = executionStack(app, config, sampleInventory(), 'qualifier')
		const statements =
			Template.fromStack(stack).toJSON().Resources.ExecutionRole.Properties.Policies[0].PolicyDocument
				.Statement as any[]
		const ssmStatements = statements.filter((s) => JSON.stringify(s.Action).includes('ssm:'))
		expect(ssmStatements).toEqual([
			{
				Effect: 'Allow',
				Action: 'ssm:GetParameters',
				Resource: `arn:aws:ssm:${REGION}:${PROD_ACCOUNT}:parameter/cdk-bootstrap/qualifier/version`,
			},
		])
	})

	test('SFN permissions boundary covers every action required by all 4 SFN policies in AwsCdkStack', () => {
		const app = new cdk.App()
		const appStack = new AwsCdkStack(app, config.stackName)
		const appResources = Template.fromStack(appStack).toJSON().Resources as Record<
			string,
			{ Type: string; Properties: any }
		>
		const boundaryStatements = synthExecution().Resources.SfnRolePermissionsBoundary.Properties.PolicyDocument
			.Statement as Array<{ Action: string | string[]; Resource: string | string[] }>
		const boundaryActions = new Set(
			boundaryStatements.flatMap((s) => (Array.isArray(s.Action) ? s.Action : [s.Action])),
		)

		for (const { policyLogicalId } of PRODUCTION_SFN_POLICIES) {
			const policyStatements = appResources[policyLogicalId].Properties.PolicyDocument.Statement as Array<{
				Action: string | string[]
			}>
			for (const stmt of policyStatements) {
				const actions = Array.isArray(stmt.Action) ? stmt.Action : [stmt.Action]
				for (const action of actions) {
					expect(boundaryActions.has(action)).toBe(true)
				}
			}
		}
		// Boundary must stay narrowly scoped (no admin / IAM mutation / secrets / lambda / s3)
		for (const forbidden of ['*', 'iam:PutRolePolicy', 'iam:CreateRole', 'secretsmanager:', 'lambda:', 's3:', 'cloudformation:']) {
			expect(boundaryActions.has(forbidden)).toBe(false)
		}
	})

	test('AwsCdkStack SSM parameter and dynamic-reference contract matches the execution role', () => {
		const app = new cdk.App()
		const appTemplate = Template.fromStack(new AwsCdkStack(app, config.stackName)).toJSON() as {
			Parameters: Record<string, { Type: string; Default?: unknown }>
		}
		const ssmParameters = Object.entries(appTemplate.Parameters)
			.filter(([, parameter]) => parameter.Type.startsWith('AWS::SSM::Parameter::Value'))
			.map(([name, parameter]) => ({ name, type: parameter.Type, default: parameter.Default }))
		expect(ssmParameters).toEqual([
			{
				name: 'BootstrapVersion',
				type: 'AWS::SSM::Parameter::Value<String>',
				default: '/cdk-bootstrap/hnb659fds/version',
			},
		])

		const dynamicReferences: string[] = []
		const findDynamicReferences = (value: unknown, location: string): void => {
			if (typeof value === 'string') {
				if (value.includes('{{resolve:')) dynamicReferences.push(location)
				return
			}
			if (Array.isArray(value)) {
				value.forEach((entry, index) => findDynamicReferences(entry, `${location}[${index}]`))
				return
			}
			if (value && typeof value === 'object') {
				for (const [key, entry] of Object.entries(value)) {
					findDynamicReferences(entry, `${location}.${key}`)
				}
			}
		}
		findDynamicReferences(appTemplate, '$')
		expect(dynamicReferences).toEqual([])

		const statements = synthExecution().Resources.ExecutionRole.Properties.Policies[0].PolicyDocument
			.Statement as any[]
		const ssmStatements = statements.filter((s) => JSON.stringify(s.Action).includes('ssm:'))
		expect(ssmStatements).toEqual([
			{
				Effect: 'Allow',
				Action: 'ssm:GetParameters',
				Resource: `arn:aws:ssm:${REGION}:${PROD_ACCOUNT}:parameter/cdk-bootstrap/hnb659fds/version`,
			},
		])
	})

	test('every Fn::GetAtt in all Outputs and the 12 deploy targets has a reviewed read contract', () => {
		const app = new cdk.App()
		const appTemplate = Template.fromStack(new AwsCdkStack(app, config.stackName)).toJSON() as {
			Resources: Record<string, { Type: string }>
			Outputs: Record<string, unknown>
		}
		expect(Object.keys(appTemplate.Outputs)).toHaveLength(11)
		const targetIds = [
			...PRODUCTION_LAMBDA_TARGETS.map((target) => target.logicalId),
			PRODUCTION_BATCH_TASK_DEFINITION.logicalId,
			...PRODUCTION_SFN_POLICIES.map((policy) => policy.policyLogicalId),
		]
		expect(targetIds).toHaveLength(12)

		type GetAttContract = {
			owner: string
			targetLogicalId: string
			targetType: string
			attribute: string
		}
		const actual: GetAttContract[] = []
		const collect = (value: unknown, owner: string): void => {
			if (Array.isArray(value)) {
				for (const entry of value) collect(entry, owner)
				return
			}
			if (!value || typeof value !== 'object') return
			for (const [key, entry] of Object.entries(value)) {
				if (key === 'Fn::GetAtt') {
					const [targetLogicalId, attribute] = entry as [string, string]
					actual.push({
						owner,
						targetLogicalId,
						targetType: appTemplate.Resources[targetLogicalId].Type,
						attribute,
					})
				}
				collect(entry, owner)
			}
		}
		for (const [outputName, output] of Object.entries(appTemplate.Outputs)) {
			collect(output, `Output:${outputName}`)
		}
		for (const targetId of targetIds) collect(appTemplate.Resources[targetId], `Resource:${targetId}`)

		const roleGetAtt = (owner: string, targetLogicalId: string): GetAttContract => ({
			owner,
			targetLogicalId,
			targetType: 'AWS::IAM::Role',
			attribute: 'Arn',
		})
		const expected: GetAttContract[] = [
			{
				owner: 'Output:BatchClusterArn',
				targetLogicalId: PRODUCTION_BATCH_CLUSTER.logicalId,
				targetType: 'AWS::ECS::Cluster',
				attribute: 'Arn',
			},
			{
				owner: 'Output:BatchSecurityGroupId',
				targetLogicalId: 'BatchSecurityGroup77EC865F',
				targetType: 'AWS::EC2::SecurityGroup',
				attribute: 'GroupId',
			},
			...PRODUCTION_LAMBDA_TARGETS.map((target) =>
				roleGetAtt(`Resource:${target.logicalId}`, target.serviceRoleLogicalId),
			),
			roleGetAtt(
				`Resource:${PRODUCTION_BATCH_TASK_DEFINITION.logicalId}`,
				PRODUCTION_BATCH_TASK_DEFINITION.executionRoleLogicalId,
			),
			roleGetAtt(
				`Resource:${PRODUCTION_BATCH_TASK_DEFINITION.logicalId}`,
				PRODUCTION_BATCH_TASK_DEFINITION.taskRoleLogicalId,
			),
			...PRODUCTION_SFN_POLICIES.flatMap(({ policyLogicalId }) => [
				roleGetAtt(
					`Resource:${policyLogicalId}`,
					PRODUCTION_BATCH_TASK_DEFINITION.executionRoleLogicalId,
				),
				roleGetAtt(
					`Resource:${policyLogicalId}`,
					PRODUCTION_BATCH_TASK_DEFINITION.taskRoleLogicalId,
				),
			]),
		]
		const byContract = (a: GetAttContract, b: GetAttContract): number =>
			`${a.owner}:${a.targetLogicalId}:${a.attribute}`.localeCompare(
				`${b.owner}:${b.targetLogicalId}:${b.attribute}`,
			)
		expect(actual.sort(byContract)).toEqual(expected.sort(byContract))
	})

	test('role-switch Metadata target is an unreferenced leaf and README uses the same target', () => {
		const leafLogicalId = 'DailyBatchFailedAlarmF893E37D'
		const app = new cdk.App()
		const appTemplate = Template.fromStack(new AwsCdkStack(app, config.stackName)).toJSON() as {
			Resources: Record<string, { Type: string }>
			Outputs: Record<string, unknown>
		}
		expect(appTemplate.Resources[leafLogicalId]?.Type).toBe('AWS::CloudWatch::Alarm')

		const references: string[] = []
		const findReferences = (value: unknown, location: string): void => {
			if (Array.isArray(value)) {
				value.forEach((entry, index) => findReferences(entry, `${location}[${index}]`))
				return
			}
			if (!value || typeof value !== 'object') return
			for (const [key, entry] of Object.entries(value)) {
				const nextLocation = `${location}.${key}`
				if (key === 'Ref' && entry === leafLogicalId) references.push(nextLocation)
				if (key === 'Fn::GetAtt') {
					const referencedId = Array.isArray(entry) ? entry[0] : String(entry).split('.')[0]
					if (referencedId === leafLogicalId) references.push(nextLocation)
				}
				if (key === 'Fn::Sub') {
					const subString = Array.isArray(entry) ? entry[0] : entry
					if (
						typeof subString === 'string' &&
						new RegExp(`\\$\\{${leafLogicalId}(?:[.}])`).test(subString)
					) {
						references.push(nextLocation)
					}
				}
				findReferences(entry, nextLocation)
			}
		}
		for (const [logicalId, resource] of Object.entries(appTemplate.Resources)) {
			if (logicalId !== leafLogicalId) findReferences(resource, `$.Resources.${logicalId}`)
		}
		findReferences(appTemplate.Outputs, '$.Outputs')
		expect(references).toEqual([])

		const readme = fs.readFileSync(path.resolve(__dirname, '../README.md'), 'utf8')
		expect(readme).toContain(`(b) 単一リソース（\`${leafLogicalId}\`）`)
		expect(readme).toContain('.ResourceChange.ResourceType == "AWS::CloudWatch::Alarm"')
		expect(readme).not.toContain('BatchLogGroupFA0EEAC1')
	})

	test('rejects unexpected, unhealthy or malformed production inventory entries', () => {
		const mutate = (fn: (inv: StackResourceSummary[]) => void) => {
			const inv = sampleInventory()
			fn(inv)
			return () => executionStack(new cdk.App(), config, inv)
		}
		expect(mutate((inv) => { inv[0].PhysicalResourceId = 'wrong_lambda_name' })).toThrow(/Unexpected inventory/)
		expect(mutate((inv) => { inv[1].PhysicalResourceId = 'NotAwsCdkStack-Role' })).toThrow(/Unexpected inventory/)
		expect(mutate((inv) => { inv[0].ResourceStatus = 'DELETE_COMPLETE' })).toThrow(/Unexpected inventory/)
		expect(mutate((inv) => {
			const td = inv.find((r) => r.LogicalResourceId === PRODUCTION_BATCH_TASK_DEFINITION.logicalId)!
			td.PhysicalResourceId = `arn:aws:ecs:${REGION}:${PROD_ACCOUNT}:task-definition/OtherFamily:1`
		})).toThrow(/Unexpected inventory/)
		expect(mutate((inv) => { inv.pop(); inv.splice(0, 1) })).toThrow(/Unexpected inventory/)
	})

	test('rejects a missing or malformed BatchCluster inventory entry', () => {
		const withoutCluster = sampleInventory().filter(
			(r) => r.LogicalResourceId !== PRODUCTION_BATCH_CLUSTER.logicalId,
		)
		expect(() => executionStack(new cdk.App(), config, withoutCluster)).toThrow(
			`Unexpected inventory for ${PRODUCTION_BATCH_CLUSTER.logicalId}`,
		)

		for (const physicalId of [
			'',
			'OtherStack-BatchCluster-ABC123',
			'AwsCdkStack-BatchCluster/ABC123',
			`arn:aws:ecs:${REGION}:${PROD_ACCOUNT}:cluster/AwsCdkStack-BatchCluster-ABC123`,
		]) {
			const inventory = sampleInventory()
			inventory.find((r) => r.LogicalResourceId === PRODUCTION_BATCH_CLUSTER.logicalId)!.PhysicalResourceId =
				physicalId
			expect(() => executionStack(new cdk.App(), config, inventory)).toThrow(
				`Unexpected inventory for ${PRODUCTION_BATCH_CLUSTER.logicalId}`,
			)
		}
	})

	test('deploy target contract stays pinned for both development and production', () => {
		expect(Object.keys(config.targets)).toEqual(['development', 'production'])
		expect(config.stackName).toBe('AwsCdkStack')
		expect([dev.githubEnvironment, dev.ref, dev.account, dev.region]).toEqual([
			'aws-cdk-dev-deploy',
			'refs/heads/dev',
			DEV_ACCOUNT,
			REGION,
		])
		expect([prod.githubEnvironment, prod.ref, prod.account, prod.region]).toEqual([
			'aws-cdk-prod-deploy',
			'refs/heads/main',
			PROD_ACCOUNT,
			REGION,
		])
		expect(dev.parameters).toEqual({
			GoogleCloudProject: 'test-youtube-study-space',
			GcpWifAudience:
				'//iam.googleapis.com/projects/48101442817/locations/global/workloadIdentityPools/aws-runtime/providers/aws-provider',
			GcpWifServiceAccountEmail: 'test-youtube-study-space@appspot.gserviceaccount.com',
		})
		expect(prod.parameters).toEqual({
			GoogleCloudProject: 'youtube-study-space',
			GcpWifAudience:
				'//iam.googleapis.com/projects/906336399194/locations/global/workloadIdentityPools/aws-runtime/providers/aws-provider',
			GcpWifServiceAccountEmail: 'youtube-study-space@appspot.gserviceaccount.com',
		})
		for (const workflow of [
			config.callerWorkflow,
			config.developmentCaller.workflow,
			config.reusableWorkflow,
		]) {
			expect(fs.existsSync(path.resolve(__dirname, '../../.github/workflows', workflow))).toBe(true)
		}
	})
})

describe('CDK app stack selection', () => {
	const stacksOf = (context?: Record<string, unknown>, production = false) => {
		const app = new cdk.App({ context })
		configureApp(app, production)
		return app.synth().stacks.map((stack) => [stack.stackName, stack.environment.name])
	}

	test('ordinary synth, diff and deploy see only AwsCdkStack', () => {
		expect(stacksOf()).toEqual([['AwsCdkStack', 'aws://unknown-account/unknown-region']])
		expect(stacksOf({ githubOidcTrust: 'false' })).toEqual([
			['AwsCdkStack', 'aws://unknown-account/unknown-region'],
		])
		expect(stacksOf(undefined, true)).toEqual([
			['AwsCdkStack', 'aws://unknown-account/unknown-region'],
		])
	})

	test('the trust stacks are synthesized only on request for the pinned accounts and regions', () => {
		expect(stacksOf({ githubOidcTrust: 'true' })).toEqual([
			['AwsCdkGitHubDeployDev', `aws://${DEV_ACCOUNT}/${REGION}`],
			['AwsCdkGitHubDeployProd', `aws://${PROD_ACCOUNT}/${REGION}`],
		])
	})

	test('productionAdminExecRole emits a byte-identical template with direct caller credentials and production execution role', () => {
		const defaultApp = new cdk.App()
		configureApp(defaultApp, false)
		const defaultArtifact = defaultApp.synth().getStackByName('AwsCdkStack')

		const adminApp = new cdk.App({ context: { productionAdminExecRole: 'true' } })
		configureApp(adminApp, false)
		const adminArtifact = adminApp.synth().getStackByName('AwsCdkStack')

		expect(adminArtifact.template).toEqual(defaultArtifact.template)
		expect(adminArtifact.assumeRoleArn).toBeUndefined()
		expect(adminArtifact.lookupRole).toBeUndefined()
		expect(adminArtifact.cloudFormationExecutionRoleArn).toBe(productionRoles(prod).execution)
	})

	test('execution stack name is pinned', () => {
		expect(PRODUCTION_EXECUTION_STACK_NAME).toBe('AwsCdkGitHubExecutionProd')
	})

	test('rejects a malformed target account or region', () => {
		for (const changes of [{ account: '12345' }, { region: 'tokyo' }, { account: '' }]) {
			const app = new cdk.App()
			expect(
				() =>
					new GitHubOidcDeployStack(app, 'Trust', {
						config,
						target: { ...dev, ...changes },
						bootstrapQualifier: 'hnb659fds',
					}),
			).toThrow('Unsupported deploy target account or region')
		}
	})
})

describe('developmentCaller', () => {
	type InvalidCase = { case: string; developmentCaller: unknown }
	// 認証前の検査（.github/scripts/test_ci_aws_cdk_deploy.py）も同じ一覧を読み、同じ値を拒否する。
	const invalidCases = JSON.parse(
		fs.readFileSync(path.resolve(__dirname, 'fixtures/development-caller-invalid.json'), 'utf8'),
	) as InvalidCase[]
	const withCaller = (value: unknown, omit = false) => {
		const copy = JSON.parse(JSON.stringify(config)) as Record<string, unknown>
		if (omit) delete copy.developmentCaller
		else copy.developmentCaller = value
		return copy as unknown as typeof config
	}

	test('reads the DEV-only caller and its owner-first allowlist', () => {
		expect(developmentCaller(config)).toEqual({
			workflow: 'deploy-aws-cdk-dev.yml',
			actorIds: ['54093651', '370935761'],
		})
	})

	test.each(invalidCases.map((invalid) => [invalid.case, invalid.developmentCaller]))(
		'rejects %s and refuses to synthesize either trust stack',
		(_name, value) => {
			const copy = withCaller(value)
			expect(() => developmentCaller(copy)).toThrow()
			for (const name of ['development', 'production'] as const) {
				const target = copy.targets[name]
				expect(
					() =>
						new GitHubOidcDeployStack(new cdk.App(), target.trustStackName, {
							config: copy,
							target,
							bootstrapQualifier: 'hnb659fds',
						}),
				).toThrow()
			}
		},
	)

	test('rejects a contract without the DEV-only caller', () => {
		expect(() => developmentCaller(withCaller(undefined, true))).toThrow()
	})

	test('changes only the DEV trust: production synthesizes identically for any allowlist', () => {
		const synth = (copy: typeof config, name: 'development' | 'production') => {
			const target = copy.targets[name]
			const stack = new GitHubOidcDeployStack(new cdk.App(), target.trustStackName, {
				config: copy,
				target,
				bootstrapQualifier: 'hnb659fds',
			})
			return JSON.stringify(Template.fromStack(stack).toJSON())
		}
		const ownerOnly = withCaller({
			workflow: 'deploy-aws-cdk-dev.yml',
			allowedActors: [{ id: '54093651', login: 'kani3camp' }],
		})
		const wider = withCaller({
			workflow: 'another-dev-caller.yml',
			allowedActors: [
				{ id: '54093651', login: 'kani3camp' },
				{ id: '370935761', login: 'chee-su' },
				{ id: '123456', login: 'someone' },
			],
		})
		for (const copy of [ownerOnly, wider]) {
			expect(synth(copy, 'production')).toBe(synth(config, 'production'))
			expect(synth(copy, 'development')).not.toBe(synth(config, 'development'))
		}
	})
})
