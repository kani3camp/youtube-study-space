import * as cdk from 'aws-cdk-lib'
import { Template } from 'aws-cdk-lib/assertions'

import { AwsCdkStack } from '../lib/aws-cdk-stack'

// `cdk diff` / `cdk deploy` は公開リポジトリの Actions ログへテンプレート差分を出す。
// 実行時の秘密値（トークン・API キー・Webhook URL など）はテンプレートに置かず、
// Secrets Manager の名前や WIF の識別子のような公開してよい参照だけを渡す。
// 新しい環境変数・パラメータを足すときは、値が秘密でないことを確認してからこの一覧へ追加する。
const ALLOWED_RUNTIME_ENVIRONMENT = new Set([
	'GOOGLE_CLOUD_PROJECT',
	'GCP_WIF_AUDIENCE',
	'GCP_WIF_SERVICE_ACCOUNT_EMAIL',
	'AWS_REGION',
	'AWS_DEFAULT_REGION',
	'STATE_MACHINE_ARN',
	'SECRET_NAME',
	// Step Functions のコンテナ上書き（ジョブ選択と進捗ログの切り替え）。
	'JOB',
	'BATCH_PROGRESS_LOG_ONLY',
])
const ALLOWED_PARAMETERS = new Set([
	'AlarmEmail',
	'GoogleCloudProject',
	'GcpWifAudience',
	'GcpWifServiceAccountEmail',
	'BootstrapVersion',
])
const SECRET_LIKE = [
	/discord(app)?\.com\/api\/webhooks/i,
	/hooks\.slack\.com/i,
	/sk-[A-Za-z0-9_-]{16,}/,
	/AKIA[0-9A-Z]{16}/,
	/-----BEGIN [A-Z ]*PRIVATE KEY-----/,
	/"private_key"/,
	/AIza[0-9A-Za-z_-]{30,}/,
	/gh[pousr]_[A-Za-z0-9]{20,}/,
]

describe('AwsCdkStack log exposure', () => {
	const app = new cdk.App()
	const stack = new AwsCdkStack(app, 'AwsCdkStack')
	const template = Template.fromStack(stack).toJSON()
	const text = JSON.stringify(template)

	test('passes only reviewed non-secret runtime environment variables', () => {
		const names = new Set<string>()
		for (const resource of Object.values<any>(template.Resources)) {
			if (resource.Type === 'AWS::Lambda::Function') {
				for (const name of Object.keys(resource.Properties.Environment?.Variables ?? {})) {
					names.add(name)
				}
			}
			if (resource.Type === 'AWS::ECS::TaskDefinition') {
				for (const container of resource.Properties.ContainerDefinitions) {
					expect(container.Secrets).toBeUndefined()
					for (const variable of container.Environment ?? []) names.add(variable.Name)
				}
			}
		}
		for (const match of text.matchAll(/\\"Name\\":\\"([A-Z_]+)\\"/g)) names.add(match[1])
		expect([...names].filter((name) => !ALLOWED_RUNTIME_ENVIRONMENT.has(name))).toEqual([])
		expect(names.has('SECRET_NAME')).toBe(true)
	})

	test('takes only reviewed non-secret parameters', () => {
		expect(
			Object.keys(template.Parameters).filter((name) => !ALLOWED_PARAMETERS.has(name)),
		).toEqual([])
	})

	test('the Secrets Manager secret value is generated in AWS, not in the template', () => {
		const secrets = Object.values<any>(template.Resources).filter(
			(resource) => resource.Type === 'AWS::SecretsManager::Secret',
		)
		expect(secrets).toHaveLength(1)
		expect(secrets[0].Properties.SecretString).toBeUndefined()
		const apiKeys = Object.values<any>(template.Resources).filter(
			(resource) => resource.Type === 'AWS::ApiGateway::ApiKey',
		)
		expect(apiKeys).toHaveLength(1)
		expect(apiKeys[0].Properties.Value).toBeUndefined()
	})

	test('contains no credential-shaped literal', () => {
		for (const pattern of SECRET_LIKE) {
			expect(text).not.toMatch(pattern)
		}
	})
})
