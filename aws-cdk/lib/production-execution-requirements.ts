// 本番のイメージ更新で、CloudFormation の実行ロールに必要な操作をテンプレートから求め、ポリシーと比べる。
// 同じ比較を、CI（合成テンプレート + 見本の物理名）と本番の diff / deploy（合成テンプレート + 実際の物理名）で使う。
//
// 求め方:
// 1. 起点は、イメージ参照を持つ Lambda と ECS タスク定義。
// 2. 起点を直接参照するリソースは再評価の対象になる（変更セットにも Dynamic として載る）。
//    - タスク定義の Ref は置換で値が変わりうるので、参照側の更新ハンドラーの権限を必要とする。
//    - Lambda の Arn は FunctionName を固定しているので値が変わらない。ただし、値が同じなら更新ハンドラーが
//      呼ばれないという AWS の保証はなく、AWS::Logs::SubscriptionFilter は値が同じでも呼ばれる。
//      DEV の反映の記録で更新が出ないことを確かめた種類（REEVALUATED_ONLY）だけ、更新の権限を求めない。
// 3. 起点・再評価の対象・Outputs にある Fn::GetAtt は、参照先の読み取り権限を必要とする。
//    参照先そのものが変わらなくても、CloudFormation は実行ロールで読みに行く。
// 4. SSM の値を使うテンプレートのパラメータは、変更セットの作成時に解決する権限を必要とする。
// 分類していない種類が範囲に入ったら、推測せずに例外で止める。

type TemplateResource = { Type: string; Properties?: Record<string, unknown> }

// 権限の対象。'*' は Resource を絞れない操作。それ以外は論理 ID か、下の接頭辞付きのキー。
export const ANY_RESOURCE = '*'
export const ASSET_REPOSITORY = 'asset-repository'
export const logGroupKey = (functionLogicalId: string): string => `log-group:${functionLogicalId}`
export const ssmParameterKey = (name: string): string => `ssm-parameter:${name}`

type Target = (logicalId: string, resource: TemplateResource, resources: Record<string, TemplateResource>) => string[]
type HandlerContract = {
	// 公式のリソーススキーマ（handlers.<名前>.permissions）のうち、この操作で使うもの。
	handlers: readonly string[]
	required: ReadonlyArray<readonly [action: string, target: Target]>
	// スキーマにはあるが、この構成では使わないもの。absent のプロパティが 1 つでも現れたら、理由が崩れるので必須として扱う。
	// 配列の各要素は `Targets[].RoleArn` のように書く。
	unused: Readonly<Record<string, { absent: string | readonly string[] } | { reason: string }>>
}

const self: Target = (logicalId) => [logicalId]
const any: Target = () => [ANY_RESOURCE]
const assetRepository: Target = () => [ASSET_REPOSITORY]

const isRecord = (value: unknown): value is Record<string, unknown> =>
	value !== null && typeof value === 'object' && !Array.isArray(value)

type Reference = { logicalId: string; attribute?: string }

const referencesIn = (node: unknown): Reference[] => {
	if (Array.isArray(node)) return node.flatMap(referencesIn)
	if (!isRecord(node)) return []
	return Object.entries(node).flatMap(([key, value]): Reference[] => {
		if (key === 'Ref' && typeof value === 'string') return [{ logicalId: value }]
		if (key === 'Fn::GetAtt') {
			const [logicalId, ...attribute] = Array.isArray(value) ? value : String(value).split('.')
			return [{ logicalId: String(logicalId), attribute: attribute.map(String).join('.') }]
		}
		if (key === 'Fn::Sub') {
			const [text, variables] = Array.isArray(value) ? value : [value, {}]
			return [
				...[...String(text).matchAll(/\$\{([^!}][^}]*)\}/g)]
					.map((match) => match[1].split('.'))
					.filter(([logicalId]) => !isRecord(variables) || !(logicalId in variables))
					.map(([logicalId, ...attribute]) => ({
						logicalId,
						...(attribute.length > 0 && { attribute: attribute.join('.') }),
					})),
				...referencesIn(variables),
			]
		}
		return referencesIn(value)
	})
}

const isIntrinsic = (key: string): boolean => key === 'Ref' || key.startsWith('Fn::')

// 値そのものが 1 つの Ref / Fn::GetAtt のときだけ、その参照を返す。Fn::If や Fn::Join で組み立てた値は対象を決められない。
const directReference = (value: unknown): Reference | undefined => {
	const keys = isRecord(value) ? Object.keys(value) : []
	return keys.length === 1 && ['Ref', 'Fn::GetAtt'].includes(keys[0]) ? referencesIn(value)[0] : undefined
}

// プロパティが参照するロール。
const rolesIn =
	(...properties: string[]): Target =>
	(logicalId, resource, resources) =>
		properties.flatMap((property) =>
			[resource.Properties?.[property]].flat().map((value) => {
				const role = directReference(value)?.logicalId
				if (role === undefined || resources[role]?.Type !== 'AWS::IAM::Role') {
					throw new Error(`Unresolved role reference in ${logicalId}`)
				}
				return role
			}),
		)

// 購読の対象は、LogRetention を経由した Lambda の標準のロググループ（/aws/lambda/<関数名>）だけを認める。
const subscribedLogGroup: Target = (logicalId, resource, resources) => {
	const retention = directReference(resource.Properties?.LogGroupName)
	const name = retention && resources[retention.logicalId]?.Properties?.LogGroupName
	const [fn] = referencesIn(name)
	if (
		retention?.attribute !== 'LogGroupName' ||
		resources[retention.logicalId]?.Type !== 'Custom::LogRetention' ||
		fn === undefined ||
		JSON.stringify(name) !== JSON.stringify({ 'Fn::Join': ['', ['/aws/lambda/', { Ref: fn.logicalId }]] })
	) {
		throw new Error(`Unsupported log group reference in ${logicalId}`)
	}
	return [logGroupKey(fn.logicalId)]
}

const LAMBDA_READ = [
	['lambda:GetFunction', self],
	['lambda:GetFunctionCodeSigningConfig', self],
	['lambda:GetFunctionRecursionConfig', self],
	['lambda:GetRuntimeManagementConfig', self],
	['lambda:GetFunctionScalingConfig', self],
] as const

// リソースを変更する操作。
export const UPDATE_CONTRACTS: Readonly<Record<string, HandlerContract>> = {
	'AWS::Lambda::Function': {
		handlers: ['read', 'update'],
		required: [
			...LAMBDA_READ,
			['lambda:UpdateFunctionConfiguration', self],
			['lambda:UpdateFunctionCode', self],
			['iam:PassRole', rolesIn('Role')],
			['ecr:BatchGetImage', assetRepository],
			['ecr:GetDownloadUrlForLayer', assetRepository],
		],
		unused: {
			'lambda:PutFunctionConcurrency': { reason: '同時実行数が変わるときだけ使う。本番の差分検査は同時実行数の変更を拒否する' },
			'lambda:DeleteFunctionConcurrency': { reason: '同時実行数が変わるときだけ使う。本番の差分検査は同時実行数の変更を拒否する' },
			'lambda:TagResource': { absent: 'Tags' },
			'lambda:UntagResource': { absent: 'Tags' },
			's3:GetObject': { absent: 'Code.S3Bucket' },
			's3:GetObjectVersion': { absent: 'Code.S3Bucket' },
			'ec2:DescribeSecurityGroups': { absent: 'VpcConfig' },
			'ec2:DescribeSubnets': { absent: 'VpcConfig' },
			'ec2:DescribeVpcs': { absent: 'VpcConfig' },
			'elasticfilesystem:DescribeMountTargets': { absent: 'FileSystemConfigs' },
			's3files:ListMountTargets': { absent: 'FileSystemConfigs' },
			'kms:CreateGrant': { absent: 'KmsKeyArn' },
			'kms:Decrypt': { absent: 'KmsKeyArn' },
			'kms:DescribeKey': { absent: 'KmsKeyArn' },
			'kms:GenerateDataKey': { absent: 'KmsKeyArn' },
			'lambda:PutRuntimeManagementConfig': { absent: 'RuntimeManagementConfig' },
			'lambda:AssociateRuntimeAlias': { absent: 'RuntimeManagementConfig' },
			'lambda:PutFunctionCodeSigningConfig': { absent: 'CodeSigningConfigArn' },
			'lambda:DeleteFunctionCodeSigningConfig': { absent: 'CodeSigningConfigArn' },
			'lambda:GetCodeSigningConfig': { absent: 'CodeSigningConfigArn' },
			'lambda:PutFunctionRecursionConfig': { absent: 'RecursiveLoop' },
			'lambda:PutFunctionScalingConfig': { absent: 'FunctionScalingConfig' },
			'lambda:PublishVersion': { absent: 'PublishToLatestPublished' },
			'lambda:PassCapacityProvider': { absent: 'CapacityProviderConfig' },
		},
	},
	// イメージの更新は置換（新しいリビジョンの登録と、古いリビジョンの登録解除）になる。
	'AWS::ECS::TaskDefinition': {
		handlers: ['create', 'update', 'delete'],
		required: [
			['ecs:RegisterTaskDefinition', self],
			['ecs:TagResource', self],
			['ecs:ListTagsForResource', self],
			['ecs:DescribeTaskDefinition', any],
			['ecs:DeregisterTaskDefinition', any],
			['iam:GetRole', rolesIn('ExecutionRoleArn', 'TaskRoleArn')],
			['iam:PassRole', rolesIn('ExecutionRoleArn', 'TaskRoleArn')],
		],
		unused: { 'ecs:UntagResource': { absent: 'Tags' } },
	},
	'AWS::IAM::Policy': {
		handlers: ['update'],
		required: [['iam:PutRolePolicy', rolesIn('Roles')]],
		unused: {
			'iam:DeleteRolePolicy': { reason: 'ポリシー名か対象のロールが変わるときだけ使う。本番の差分検査は本文の変更を拒否する' },
			'iam:PutUserPolicy': { absent: 'Users' },
			'iam:DeleteUserPolicy': { absent: 'Users' },
			'iam:PutGroupPolicy': { absent: 'Groups' },
			'iam:DeleteGroupPolicy': { absent: 'Groups' },
		},
	},
	'AWS::Logs::SubscriptionFilter': {
		handlers: ['update'],
		required: [
			['logs:DescribeSubscriptionFilters', subscribedLogGroup],
			['logs:PutSubscriptionFilter', subscribedLogGroup],
		],
		// 宛先が Lambda のときは、ロールを渡さず Lambda 側の許可で配信する。
		unused: { 'iam:PassRole': { absent: 'RoleArn' } },
	},
}

// Lambda の Arn を参照しているが、7 本すべてのイメージを更新した DEV の反映の記録で、更新が 1 件も出なかった種類。
// AWS の保証ではなく観測した事実なので、確かめていない種類は足さない。更新が呼ばれるようになると、その種類の更新権限が
// ないため反映が失敗する。DEV か本番の反映のイベントで更新が出たら、UPDATE_CONTRACTS へ移して権限を足す。
export const REEVALUATED_ONLY: ReadonlySet<string> = new Set([
	'AWS::ApiGateway::Method',
	'AWS::Events::Rule',
	'AWS::IAM::Policy',
	'AWS::Lambda::Permission',
	'AWS::SNS::Subscription',
	'AWS::Scheduler::Schedule',
])

// Fn::GetAtt の参照先を読む操作。
export const ATTRIBUTE_CONTRACTS: Readonly<Record<string, HandlerContract>> = {
	'AWS::Lambda::Function': {
		handlers: ['read'],
		required: LAMBDA_READ,
		unused: { 'kms:Decrypt': { absent: 'KmsKeyArn' } },
	},
	'AWS::IAM::Role': {
		handlers: ['read'],
		required: [['iam:GetRole', self]],
		unused: {
			'iam:ListAttachedRolePolicies': { reason: 'Arn の評価では使わない。この権限なしで Lambda とタスク定義の更新が成功している' },
			'iam:ListRolePolicies': { reason: 'Arn の評価では使わない。この権限なしで Lambda とタスク定義の更新が成功している' },
			'iam:GetRolePolicy': { reason: 'Arn の評価では使わない。この権限なしで Lambda とタスク定義の更新が成功している' },
		},
	},
	'AWS::Events::Rule': {
		handlers: ['read'],
		required: [
			['events:DescribeRule', self],
			['events:ListTargetsByRule', self],
			['events:ListTagsForResource', self],
		],
		unused: { 'iam:PassRole': { absent: ['RoleArn', 'Targets[].RoleArn'] } },
	},
	'AWS::ECS::Cluster': {
		handlers: ['read'],
		required: [['ecs:DescribeClusters', self]],
		unused: { 'kms:DescribeKey': { absent: 'Configuration' } },
	},
	'AWS::EC2::SecurityGroup': {
		handlers: ['read'],
		required: [['ec2:DescribeSecurityGroups', any]],
		unused: {},
	},
	// カスタムリソースの属性は、CloudFormation が保存した応答から評価される。
	'Custom::LogRetention': { handlers: [], required: [], unused: {} },
}

// 更新ハンドラーのスキーマには載っていないが、実行ロールに残している読み取り。対象は、組になる更新の操作と同じにする。
export const GRANTS_BEYOND_SCHEMA: Readonly<Record<string, { sameTargetsAs: string; reason: string }>> = {
	'lambda:GetFunctionConfiguration': {
		sameTargetsAs: 'lambda:UpdateFunctionCode',
		reason: '関数の更新完了の確認に使う読み取り。リソーススキーマには載っていない',
	},
	'iam:GetRolePolicy': {
		sameTargetsAs: 'iam:PutRolePolicy',
		reason: 'SFN ポリシーの書き込み後の読み取り。リソーススキーマでは create にだけ載っている',
	},
}

// 途中に組み込み関数（Fn::If など）があると、中身の有無を決められない。推測せずに例外で止める。
const hasPath = (node: unknown, [key, ...rest]: readonly string[]): boolean => {
	if (key === undefined) return true
	const name = key.replace(/\[\]$/, '')
	if (!isRecord(node) || Object.keys(node).some(isIntrinsic)) {
		throw new Error(`Unsupported property shape around ${name}`)
	}
	if (!(name in node)) return false
	const value = node[name]
	if (name === key) return hasPath(value, rest)
	if (!Array.isArray(value)) {
		throw new Error(`Unsupported property shape in ${name}`)
	}
	return value.map((item) => hasPath(item, rest)).includes(true)
}
const hasProperty = (resource: TemplateResource, dotted: string): boolean =>
	hasPath(resource.Properties ?? {}, dotted.split('.'))

// `<action> <対象のキー>` の集合。
export const requiredExecutionPermissions = (template: unknown): ReadonlySet<string> => {
	if (!isRecord(template) || !isRecord(template.Resources)) {
		throw new Error('Invalid template')
	}
	const resources = template.Resources as Record<string, TemplateResource>
	const required = new Set<string>()
	const attributeSources = new Set<string>()

	const addContract = (contract: HandlerContract, logicalId: string): void => {
		const resource = resources[logicalId]
		for (const [action, target] of contract.required) {
			for (const key of target(logicalId, resource, resources)) required.add(`${action} ${key}`)
		}
		for (const [action, unused] of Object.entries(contract.unused)) {
			if ('absent' in unused && [unused.absent].flat().some((property) => hasProperty(resource, property))) {
				required.add(`${action} ${logicalId}`)
			}
		}
	}
	const addAttributes = (node: unknown): void => {
		for (const { logicalId, attribute } of referencesIn(node)) {
			if (attribute !== undefined && logicalId in resources) attributeSources.add(logicalId)
		}
	}
	const contractFor = (
		contracts: Readonly<Record<string, HandlerContract>>,
		logicalId: string,
	): HandlerContract => {
		const contract = contracts[resources[logicalId].Type]
		if (contract === undefined) {
			throw new Error(`Unclassified resource type ${resources[logicalId].Type} for ${logicalId}`)
		}
		return contract
	}

	const isImageLambda = (id: string): boolean =>
		resources[id]?.Type === 'AWS::Lambda::Function' && hasProperty(resources[id], 'Code.ImageUri')
	const isTaskDefinition = (id: string): boolean => resources[id]?.Type === 'AWS::ECS::TaskDefinition'

	for (const [logicalId, resource] of Object.entries(resources)) {
		const references = referencesIn(resource.Properties)
		const changed = isImageLambda(logicalId) || isTaskDefinition(logicalId)
		const followsTaskDefinition = references.some((reference) => isTaskDefinition(reference.logicalId))
		const followedLambdas = references.filter(
			(reference) => isImageLambda(reference.logicalId) && reference.attribute !== undefined,
		)
		if (!changed && !followsTaskDefinition && followedLambdas.length === 0) continue

		addAttributes(resource.Properties)
		if (changed || followsTaskDefinition || !REEVALUATED_ONLY.has(resource.Type)) {
			addContract(contractFor(UPDATE_CONTRACTS, logicalId), logicalId)
		}
		// 参照の値が変わらないのは、関数名を固定し、Arn だけを参照しているとき。
		for (const { logicalId: source, attribute } of followedLambdas) {
			if (attribute !== 'Arn' || typeof resources[source].Properties?.FunctionName !== 'string') {
				throw new Error(`Unstable Lambda reference from ${logicalId} to ${source}`)
			}
		}
	}
	addAttributes(template.Outputs)
	for (const source of attributeSources) addContract(contractFor(ATTRIBUTE_CONTRACTS, source), source)
	for (const parameter of Object.values(isRecord(template.Parameters) ? template.Parameters : {})) {
		if (isRecord(parameter) && String(parameter.Type).startsWith('AWS::SSM::Parameter::')) {
			required.add(`ssm:GetParameters ${ssmParameterKey(String(parameter.Default))}`)
		}
	}
	for (const [action, { sameTargetsAs }] of Object.entries(GRANTS_BEYOND_SCHEMA)) {
		for (const permission of [...required]) {
			const [paired, key] = permission.split(' ')
			if (paired === sameTargetsAs) required.add(`${action} ${key}`)
		}
	}
	return required
}

export type PolicyStatement = {
	Effect: string
	Action: string | string[]
	Resource: string | string[]
	Condition?: Record<string, unknown>
}
export type PolicyDocument = { Version: string; Statement: PolicyStatement[] }

const asList = (value: string | string[]): string[] => (Array.isArray(value) ? value : [value])

// ロググループの ARN には末尾の `:*` の有無で 2 つの書き方がある。同じロググループとして数える。
const canonicalArn = (arn: string): string =>
	/^arn:aws:logs:[^:]+:[^:]+:log-group:[^:*]+:\*$/.test(arn) ? arn.slice(0, -2) : arn

// 必要な操作とポリシーの Allow を突き合わせ、足りないものと余分なものを返す。
// 対象は完全一致で比べる。広いワイルドカードは「必要な対象の許可」と見なさず、両方に現れる。
export const comparePermissions = (
	required: ReadonlySet<string>,
	policy: PolicyDocument,
	arnByKey: ReadonlyMap<string, string>,
): { missing: string[]; excess: string[] } => {
	const granted = new Set(
		policy.Statement.filter((statement) => statement.Effect === 'Allow').flatMap((statement) =>
			asList(statement.Action).flatMap((action) =>
				asList(statement.Resource).map((resource) => `${action} ${canonicalArn(resource)}`),
			),
		),
	)
	const needed = new Map(
		[...required].map((permission) => {
			const [action, key] = permission.split(' ')
			return [`${action} ${arnByKey.get(key) ?? `unresolved:${key}`}`, permission]
		}),
	)
	return {
		missing: [...needed].filter(([resolved]) => !granted.has(resolved)).map(([, permission]) => permission).sort(),
		excess: [...granted].filter((grant) => !needed.has(grant)).sort(),
	}
}

const canonicalJson = (value: unknown): string =>
	JSON.stringify(value, (_key, node: unknown) =>
		isRecord(node) ? Object.fromEntries(Object.entries(node).sort(([a], [b]) => (a < b ? -1 : 1))) : node,
	)

export const samePolicyDocument = (a: unknown, b: unknown): boolean => canonicalJson(a) === canonicalJson(b)
