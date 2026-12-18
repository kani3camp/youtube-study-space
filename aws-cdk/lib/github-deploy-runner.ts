import { execFileSync } from 'node:child_process'
import * as fs from 'node:fs'
import * as path from 'node:path'
import * as util from 'node:util'
import {
	BaseCredentials,
	CachedCloudAssembly,
	DiffMethod,
	ExpandStackSelection,
	type ICloudAssemblySource,
	type IIoHost,
	type IoMessage,
	type IoRequest,
	PermissionChangeType,
	StackParameters,
	StackSelectionStrategy,
	type StackSelector,
	type SuccessfulDeployStackResult,
	Toolkit,
	ToolkitError,
} from '@aws-cdk/toolkit-lib'
import { DefaultStackSynthesizer } from 'aws-cdk-lib'
import {
	isDevelopmentTarget,
	productionRoles,
	type GitHubDeployTarget,
	type GitHubDeployTargets,
} from './github-deploy-targets'
import {
	ALLOWED_PRODUCTION_LAMBDA_IDS,
	ALLOWED_PRODUCTION_SFN_POLICY_IDS,
	assertExecutionRoleReady,
	PRODUCTION_BATCH_TASK_DEFINITION,
	PRODUCTION_EXECUTION_POLICY_NAME,
	type StackResourceSummary,
} from './github-production-execution'

// GitHub Actions から AwsCdkStack を diff / deploy する。公開ログに出してよいのは次の固定コードだけで、
// CDK の出力（差分本文・失敗理由・スタック出力・エラー本文）はこのプロセスから一切書き出さない。
// toolkit-lib の IoHost を通らない出力（docker build など）もあるため、呼び出し側
// （.github/scripts/aws_cdk_deploy.py）が stdout / stderr を捨て、結果ファイルの行を許可リストで検証する。
export const FAILURE_CODES = [
	'security-approval-required',
	'disallowed-production-change',
	'execution-role-unverified',
	'unexpected-prompt',
	'prompt-declined',
	'synth-failed',
	'authentication-failed',
	'bootstrap-required',
	'change-set-creation-failed',
	'asset-build-failed',
	'asset-publish-failed',
	'stack-deployment-failed',
	'access-denied',
	'cloudformation-validation-error',
	'throttled',
	'unclassified',
] as const
export type FailureCode = (typeof FAILURE_CODES)[number]

export const PUBLISHED_LINES: readonly string[] = [
	'NO_CHANGES',
	'CHANGES_PRESENT',
	'CHANGES UNKNOWN',
	'SECURITY_CHANGES',
	'RESULT ok',
	'RESULT failed',
	...FAILURE_CODES.map((code) => `FAILURE ${code}`),
]

export type Mode = 'diff' | 'deploy'

// CDK_TOOLKIT_I4002（スタックごとの差分）から取り出すのは判定用の 2 値だけ。差分本文や件数は保持しない。
export type DiffReport = {
	numStacksWithChanges: number
	permissionChanges: string
}

export type ProductionTemplates = {
	deployed: Record<string, unknown>
	synthesized: Record<string, unknown>
	deployedParameters?: Readonly<Record<string, string>>
}

export type ProductionGuardContext = {
	stackName: string
	target: GitHubDeployTarget
	templates?: ProductionTemplates
	bootstrapQualifier?: string
}

const BOOTSTRAP_QUALIFIER_PATTERN = /^[A-Za-z0-9_-]{1,10}$/

export const resolveBootstrapQualifier = (context?: Record<string, unknown>): string => {
	const raw = context?.['@aws-cdk/core:bootstrapQualifier']
	const qualifier = raw === undefined ? DefaultStackSynthesizer.DEFAULT_QUALIFIER : raw
	if (typeof qualifier !== 'string' || !BOOTSTRAP_QUALIFIER_PATTERN.test(qualifier)) {
		throw new ToolkitError('DisallowedProductionChange', 'invalid bootstrap qualifier')
	}
	return qualifier
}

// テンプレート差分の検査結果。秘密値や差分本文は保持せず、許可対象 ID の判定結果だけを保持する。
export type ProductionTemplateDiffSummary = {
	valid: boolean
	validLambdaImageIds: ReadonlySet<string>
	validBatchImageChange: boolean
	unchangedSfnPolicyIds: ReadonlySet<string>
	unchangedResourceIds: ReadonlySet<string>
	unchangedResourceTypes: ReadonlyMap<string, string>
	arnReferenceDependents: ReadonlyMap<string, ReadonlyMap<string, ReadonlySet<string>>>
	// 合成側と適用済みの両方で型が AWS::CDK::Metadata で、Properties.Analytics の文字列だけが異なるリソース。
	changedCdkMetadataIds: ReadonlySet<string>
}

export type PreparedChangeSet = {
	id: string
	changeSet: NonNullable<SuccessfulDeployStackResult['changeSet']>
}

export type ProductionCfnClient = {
	getDeployedTemplate(): Promise<Record<string, unknown>>
	getDeployedParameters(): Promise<Record<string, string>>
	getChangeSetTemplate(changeSetId: string): Promise<Record<string, unknown>>
	describeChangeSet(changeSetId: string): Promise<PreparedChangeSet['changeSet']>
	purgeExistingGhaChangeSets(): Promise<void>
	deleteChangeSet(changeSetIdOrName: string): Promise<void>
}

const isRecord = (value: unknown): value is Record<string, unknown> =>
	typeof value === 'object' && value !== null && !Array.isArray(value)

const withoutKey = (obj: Record<string, unknown>, omitted: string): Record<string, unknown> => {
	const copy: Record<string, unknown> = {}
	for (const [key, value] of Object.entries(obj)) {
		if (key !== omitted) {
			copy[key] = value
		}
	}
	return copy
}

const normalizeTemplateSection = (section: unknown): Record<string, unknown> =>
	isRecord(section) ? section : {}

const DIRECT_PRODUCTION_CHANGE_IDS: ReadonlySet<string> = new Set([
	...ALLOWED_PRODUCTION_LAMBDA_IDS,
	...ALLOWED_PRODUCTION_SFN_POLICY_IDS,
	PRODUCTION_BATCH_TASK_DEFINITION.logicalId,
])

const CONDITIONAL_ARN_PROPAGATION_TARGETS: ReadonlyMap<string, ReadonlySet<string>> = new Map([
	['AWS::Lambda::Permission', new Set(['FunctionName', 'SourceArn'])],
	['AWS::SNS::Subscription', new Set(['Endpoint'])],
])

// テンプレート本文が完全に一致する既存リソースについて、Properties 内の Fn::GetAtt(..., Arn) 参照だけを
// 依存関係として保持する。変更セットの CausingEntity を信頼するだけでなく、この実グラフ上の直接辺と
// 変更済み Lambda からの到達可能性を後で突き合わせる。
const collectArnReferenceDependents = (
	resources: Record<string, unknown>,
	unchangedResourceIds: ReadonlySet<string>,
): ReadonlyMap<string, ReadonlyMap<string, ReadonlySet<string>>> => {
	const dependents = new Map<string, Map<string, Set<string>>>()
	for (const logicalId of unchangedResourceIds) {
		if (DIRECT_PRODUCTION_CHANGE_IDS.has(logicalId)) continue
		const resource = resources[logicalId]
		if (!isRecord(resource) || !isRecord(resource.Properties)) continue
		for (const [propertyName, propertyValue] of Object.entries(resource.Properties)) {
			const visit = (node: unknown): void => {
				if (Array.isArray(node)) {
					for (const value of node) visit(value)
					return
				}
				if (!isRecord(node)) return
				const getAtt = node['Fn::GetAtt']
				if (
					Array.isArray(getAtt) &&
					getAtt.length === 2 &&
					typeof getAtt[0] === 'string' &&
					getAtt[1] === 'Arn'
				) {
					const source = getAtt[0]
					const targets = dependents.get(source) ?? new Map<string, Set<string>>()
					const properties = targets.get(logicalId) ?? new Set<string>()
					properties.add(propertyName)
					targets.set(logicalId, properties)
					dependents.set(source, targets)
				}
				for (const value of Object.values(node)) visit(value)
			}
			visit(propertyValue)
		}
	}
	return dependents
}

const isEmptyDiffSection = (section: unknown): boolean => {
	if (section === undefined || section === null) return true
	if (!isRecord(section)) return false
	if (typeof section.isEmpty === 'boolean') return section.isEmpty
	if (typeof section.differenceCount === 'number') return section.differenceCount === 0
	if (isRecord(section.diffs)) return Object.keys(section.diffs).length === 0
	return false
}

// テンプレート内の任意の位置にある Fn::Transform マクロを再帰的に検出する。
export const containsFnTransform = (node: unknown): boolean => {
	if (Array.isArray(node)) {
		return node.some(containsFnTransform)
	}
	if (!isRecord(node)) {
		return false
	}
	for (const [key, value] of Object.entries(node)) {
		if (key === 'Fn::Transform') {
			return true
		}
		if (containsFnTransform(value)) {
			return true
		}
	}
	return false
}

// 許可するイメージ URI は自アカウント・自リージョンの CDK bootstrap ECR リポジトリの 64 桁 hex タグのみ。
export const extractBootstrapImageTag = (
	value: unknown,
	target: GitHubDeployTarget,
	bootstrapQualifier = DefaultStackSynthesizer.DEFAULT_QUALIFIER,
): string | undefined => {
	if (!BOOTSTRAP_QUALIFIER_PATTERN.test(bootstrapQualifier)) {
		return undefined
	}
	const subPrefix = `\${AWS::AccountId}.dkr.ecr.\${AWS::Region}.\${AWS::URLSuffix}/cdk-${bootstrapQualifier}-container-assets-\${AWS::AccountId}-\${AWS::Region}:`
	if (isRecord(value)) {
		const keys = Object.keys(value)
		if (keys.length === 1 && keys[0] === 'Fn::Sub' && typeof value['Fn::Sub'] === 'string') {
			const expr = value['Fn::Sub']
			const tag = expr.slice(subPrefix.length)
			if (expr.startsWith(subPrefix) && /^[0-9a-f]{64}$/.test(tag)) {
				return tag
			}
		}
		return undefined
	}
	if (typeof value === 'string') {
		const literalPrefix = `${target.account}.dkr.ecr.${target.region}.amazonaws.com/cdk-${bootstrapQualifier}-container-assets-${target.account}-${target.region}:`
		const tag = value.slice(literalPrefix.length)
		if (value.startsWith(literalPrefix) && /^[0-9a-f]{64}$/.test(tag)) {
			return tag
		}
	}
	return undefined
}

export const isAllowedBootstrapImageUri = (
	value: unknown,
	target: GitHubDeployTarget,
	bootstrapQualifier = DefaultStackSynthesizer.DEFAULT_QUALIFIER,
): boolean => extractBootstrapImageTag(value, target, bootstrapQualifier) !== undefined

// Lambda リソースの Metadata で変更を許可するのは aws:asset:path（かつ新イメージタグと一致する asset.<tag>）のみ。
const isAllowedLambdaMetadata = (
	deployedMetadata: unknown,
	synthesizedMetadata: unknown,
	expectedImageTag: string,
): boolean => {
	if (util.isDeepStrictEqual(deployedMetadata, synthesizedMetadata)) {
		return true
	}
	if (!isRecord(deployedMetadata) || !isRecord(synthesizedMetadata)) {
		return false
	}
	if (
		!util.isDeepStrictEqual(
			withoutKey(deployedMetadata, 'aws:asset:path'),
			withoutKey(synthesizedMetadata, 'aws:asset:path'),
		)
	) {
		return false
	}
	return synthesizedMetadata['aws:asset:path'] === `asset.${expectedImageTag}`
}

const isLambdaImageUriOnlyDiff = (
	resourceDiff: Record<string, unknown>,
	target: GitHubDeployTarget,
	bootstrapQualifier = DefaultStackSynthesizer.DEFAULT_QUALIFIER,
): boolean => {
	if (resourceDiff.isAddition === true || resourceDiff.isRemoval === true) return false
	const otherChanges = isRecord(resourceDiff.otherChanges) ? resourceDiff.otherChanges : {}
	const otherKeys = Object.keys(otherChanges)
	if (!otherKeys.every((key) => key === 'Metadata')) return false
	const propertyUpdates = isRecord(resourceDiff.propertyUpdates) ? resourceDiff.propertyUpdates : {}
	const propKeys = Object.keys(propertyUpdates)
	if (propKeys.length !== 1 || propKeys[0] !== 'Code') return false
	const codeDiff = propertyUpdates.Code
	if (!isRecord(codeDiff) || !isRecord(codeDiff.oldValue) || !isRecord(codeDiff.newValue)) {
		return false
	}
	const newCodeKeys = Object.keys(codeDiff.newValue)
	if (newCodeKeys.length !== 1 || newCodeKeys[0] !== 'ImageUri') return false
	if (!util.isDeepStrictEqual(withoutKey(codeDiff.oldValue, 'ImageUri'), withoutKey(codeDiff.newValue, 'ImageUri'))) {
		return false
	}
	const newTag = extractBootstrapImageTag(codeDiff.newValue.ImageUri, target, bootstrapQualifier)
	if (newTag === undefined) return false
	if (otherKeys.includes('Metadata')) {
		const mdDiff = otherChanges.Metadata
		if (!isRecord(mdDiff) || !isAllowedLambdaMetadata(mdDiff.oldValue, mdDiff.newValue, newTag)) {
			return false
		}
	}
	return true
}

const isBatchImageOnlyDiff = (
	resourceDiff: Record<string, unknown>,
	target: GitHubDeployTarget,
	bootstrapQualifier = DefaultStackSynthesizer.DEFAULT_QUALIFIER,
): boolean => {
	if (resourceDiff.isAddition === true || resourceDiff.isRemoval === true) return false
	const otherChanges = isRecord(resourceDiff.otherChanges) ? resourceDiff.otherChanges : {}
	// DailyBatchTaskDefinition の Metadata 変更は許可しない。
	if (Object.keys(otherChanges).length !== 0) return false
	const propertyUpdates = isRecord(resourceDiff.propertyUpdates) ? resourceDiff.propertyUpdates : {}
	const propKeys = Object.keys(propertyUpdates)
	if (propKeys.length !== 1 || propKeys[0] !== 'ContainerDefinitions') return false
	const cdDiff = propertyUpdates.ContainerDefinitions
	if (!isRecord(cdDiff) || !Array.isArray(cdDiff.oldValue) || !Array.isArray(cdDiff.newValue)) {
		return false
	}
	if (cdDiff.oldValue.length !== 1 || cdDiff.newValue.length !== 1) return false
	const oldContainer = cdDiff.oldValue[0]
	const newContainer = cdDiff.newValue[0]
	if (!isRecord(oldContainer) || !isRecord(newContainer)) return false
	if (!util.isDeepStrictEqual(withoutKey(oldContainer, 'Image'), withoutKey(newContainer, 'Image'))) {
		return false
	}
	return isAllowedBootstrapImageUri(newContainer.Image, target, bootstrapQualifier)
}

const isPureLambdaImageUriOnlyChange = (
	deployed: unknown,
	synthesized: unknown,
	target: GitHubDeployTarget,
	bootstrapQualifier = DefaultStackSynthesizer.DEFAULT_QUALIFIER,
): boolean => {
	if (!isRecord(deployed) || !isRecord(synthesized)) return false
	if (deployed.Type !== 'AWS::Lambda::Function' || synthesized.Type !== 'AWS::Lambda::Function') return false
	if (!isRecord(deployed.Properties) || !isRecord(synthesized.Properties)) return false
	if (!isRecord(deployed.Properties.Code) || !isRecord(synthesized.Properties.Code)) return false
	const newCodeKeys = Object.keys(synthesized.Properties.Code)
	if (newCodeKeys.length !== 1 || newCodeKeys[0] !== 'ImageUri') return false
	if (
		!util.isDeepStrictEqual(
			withoutKey(withoutKey(deployed, 'Metadata'), 'Properties'),
			withoutKey(withoutKey(synthesized, 'Metadata'), 'Properties'),
		)
	) {
		return false
	}
	if (
		!util.isDeepStrictEqual(
			withoutKey(deployed.Properties, 'Code'),
			withoutKey(synthesized.Properties, 'Code'),
		)
	) {
		return false
	}
	if (
		!util.isDeepStrictEqual(
			withoutKey(deployed.Properties.Code, 'ImageUri'),
			withoutKey(synthesized.Properties.Code, 'ImageUri'),
		)
	) {
		return false
	}
	const oldUri = deployed.Properties.Code.ImageUri
	const newUri = synthesized.Properties.Code.ImageUri
	const newTag = extractBootstrapImageTag(newUri, target, bootstrapQualifier)
	if (newTag === undefined || util.isDeepStrictEqual(oldUri, newUri)) {
		return false
	}
	return isAllowedLambdaMetadata(deployed.Metadata, synthesized.Metadata, newTag)
}

const isPureBatchImageOnlyChange = (
	deployed: unknown,
	synthesized: unknown,
	target: GitHubDeployTarget,
	bootstrapQualifier = DefaultStackSynthesizer.DEFAULT_QUALIFIER,
): boolean => {
	if (!isRecord(deployed) || !isRecord(synthesized)) return false
	if (deployed.Type !== 'AWS::ECS::TaskDefinition' || synthesized.Type !== 'AWS::ECS::TaskDefinition') return false
	if (!isRecord(deployed.Properties) || !isRecord(synthesized.Properties)) return false
	if (
		!Array.isArray(deployed.Properties.ContainerDefinitions) ||
		!Array.isArray(synthesized.Properties.ContainerDefinitions) ||
		deployed.Properties.ContainerDefinitions.length !== 1 ||
		synthesized.Properties.ContainerDefinitions.length !== 1
	) {
		return false
	}
	// DailyBatchTaskDefinition の Metadata を含め、ContainerDefinitions[0].Image 以外の変更をすべて拒否する。
	if (!util.isDeepStrictEqual(withoutKey(deployed, 'Properties'), withoutKey(synthesized, 'Properties'))) {
		return false
	}
	if (
		!util.isDeepStrictEqual(
			withoutKey(deployed.Properties, 'ContainerDefinitions'),
			withoutKey(synthesized.Properties, 'ContainerDefinitions'),
		)
	) {
		return false
	}
	const oldContainer = deployed.Properties.ContainerDefinitions[0]
	const newContainer = synthesized.Properties.ContainerDefinitions[0]
	if (!isRecord(oldContainer) || !isRecord(newContainer)) return false
	if (!util.isDeepStrictEqual(withoutKey(oldContainer, 'Image'), withoutKey(newContainer, 'Image'))) {
		return false
	}
	return (
		!util.isDeepStrictEqual(oldContainer.Image, newContainer.Image) &&
		isAllowedBootstrapImageUri(newContainer.Image, target, bootstrapQualifier)
	)
}

const isPureUnchangedSfnPolicy = (deployed: unknown, synthesized: unknown): boolean => {
	if (!isRecord(deployed) || !isRecord(synthesized)) return false
	if (deployed.Type !== 'AWS::IAM::Policy' || synthesized.Type !== 'AWS::IAM::Policy') return false
	return util.isDeepStrictEqual(deployed, synthesized)
}

// CDK が合成時に付ける利用状況の記録（CDKMetadata）。Properties.Analytics には合成した Node.js の版などが入るため、
// コードを変えなくても Node.js の版を上げるだけで値が変わる。AWS::CDK::Metadata は AWS 側の実体を持たず、
// 更新しても他のリソースに影響しないので、本番の検査では「両側とも AWS::CDK::Metadata 型で、
// Properties が Analytics の文字列 1 つだけ、それ以外の属性（Condition / Metadata / DependsOn 等）は完全一致」
// のときに限り、Analytics の値の違いを許す。判定は論理 ID ではなく両側の Type で行う。
const CDK_METADATA_RESOURCE_TYPE = 'AWS::CDK::Metadata'

const hasOnlyAnalyticsProperty = (resource: Record<string, unknown>): boolean => {
	const properties = resource.Properties
	if (!isRecord(properties)) return false
	const keys = Object.keys(properties)
	return keys.length === 1 && keys[0] === 'Analytics' && typeof properties.Analytics === 'string'
}

const isCdkMetadataAnalyticsOnlyChange = (deployed: unknown, synthesized: unknown): boolean => {
	if (!isRecord(deployed) || !isRecord(synthesized)) return false
	if (deployed.Type !== CDK_METADATA_RESOURCE_TYPE || synthesized.Type !== CDK_METADATA_RESOURCE_TYPE) return false
	if (!hasOnlyAnalyticsProperty(deployed) || !hasOnlyAnalyticsProperty(synthesized)) return false
	return util.isDeepStrictEqual(withoutKey(deployed, 'Properties'), withoutKey(synthesized, 'Properties'))
}

const DAILY_BATCH_SFN_LOGICAL_ID = 'dailybatchsfn40EFB89E'
// dailybatchsfn40EFB89E の完了通知（notify-on-success-sns）に含まれる既知の日本語 Message / Subject のみ。
// CloudFormation の GetTemplate はこれら非 ASCII 文字を '?' に置き換えて返すため、この 2 か所の値位置についてのみ
// 「合成側が非 ASCII かつ読み戻し側が '?'」を同一とみなす（それ以外の箇所や ASCII 改変、'?' 以外への置換は拒否）。
const KNOWN_SFN_COMPLETION_FRAGMENTS = [
	{ prefix: '"Message":"', text: 'すべて正常に終了しました。', suffix: '"' },
	{ prefix: '"Subject":"', text: '日次バッチ完了', suffix: '"' },
] as const

const allowedSfnNonAsciiCharIndices = (synthesizedStr: string): Set<number> => {
	const allowed = new Set<number>()
	for (const { prefix, text, suffix } of KNOWN_SFN_COMPLETION_FRAGMENTS) {
		const full = `${prefix}${text}${suffix}`
		const pos = synthesizedStr.indexOf(full)
		if (pos === -1) continue
		// 同じ断片が複数箇所に現れる場合は許容しない。
		if (synthesizedStr.indexOf(full, pos + 1) !== -1) {
			return new Set()
		}
		const valueStart = Array.from(synthesizedStr.slice(0, pos + prefix.length)).length
		const valueLen = Array.from(text).length
		for (let i = valueStart; i < valueStart + valueLen; i++) {
			allowed.add(i)
		}
	}
	return allowed
}

const matchesKnownSfnCompletionString = (readbackStr: string, synthesizedStr: string): boolean => {
	if (readbackStr === synthesizedStr) return true
	const readChars = Array.from(readbackStr)
	const synChars = Array.from(synthesizedStr)
	if (readChars.length !== synChars.length) return false
	const allowed = allowedSfnNonAsciiCharIndices(synthesizedStr)
	if (allowed.size === 0) return false
	for (let i = 0; i < synChars.length; i++) {
		if (readChars[i] === synChars[i]) continue
		if (allowed.has(i) && /[^\x00-\x7F]/.test(synChars[i]) && readChars[i] === '?') continue
		return false
	}
	return true
}

const matchesKnownNonAsciiMangling = (readbackValue: unknown, synthesizedValue: unknown): boolean => {
	if (typeof readbackValue === 'string' && typeof synthesizedValue === 'string') {
		return matchesKnownSfnCompletionString(readbackValue, synthesizedValue)
	}
	if (Array.isArray(readbackValue) && Array.isArray(synthesizedValue)) {
		return (
			readbackValue.length === synthesizedValue.length &&
			readbackValue.every((item, index) => matchesKnownNonAsciiMangling(item, synthesizedValue[index]))
		)
	}
	if (isRecord(readbackValue) && isRecord(synthesizedValue)) {
		const readbackKeys = Object.keys(readbackValue)
		const synthesizedKeys = Object.keys(synthesizedValue)
		return (
			readbackKeys.length === synthesizedKeys.length &&
			readbackKeys.every(
				(key) =>
					Object.prototype.hasOwnProperty.call(synthesizedValue, key) &&
					matchesKnownNonAsciiMangling(readbackValue[key], synthesizedValue[key]),
			)
		)
	}
	return util.isDeepStrictEqual(readbackValue, synthesizedValue)
}

const isDailyBatchSfnOnlyNonAsciiDiff = (readback: unknown, synthesized: unknown): boolean => {
	if (!isRecord(readback) || !isRecord(synthesized)) return false
	if (
		readback.Type !== 'AWS::StepFunctions::StateMachine' ||
		synthesized.Type !== 'AWS::StepFunctions::StateMachine'
	) {
		return false
	}
	if (!isRecord(readback.Properties) || !isRecord(synthesized.Properties)) return false
	// DeletionPolicy / UpdateReplacePolicy / DependsOn / Metadata / Condition 等のリソース属性は完全一致を要求する。
	if (!util.isDeepStrictEqual(withoutKey(readback, 'Properties'), withoutKey(synthesized, 'Properties'))) {
		return false
	}
	if (
		!util.isDeepStrictEqual(
			withoutKey(readback.Properties, 'DefinitionString'),
			withoutKey(synthesized.Properties, 'DefinitionString'),
		)
	) {
		return false
	}
	return matchesKnownNonAsciiMangling(readback.Properties.DefinitionString, synthesized.Properties.DefinitionString)
}

// CloudFormation の GetTemplate（--change-set-name ... --template-stage Original）で読み戻した
// 変更セット自身のテンプレートを合成済みテンプレートと照合する。
// Resources 以外の全セクション、dailybatchsfn40EFB89E 以外の全リソース、および dailybatchsfn40EFB89E の
// DefinitionString 以外の属性は完全一致を要求し、DefinitionString の既知 Message / Subject の非 ASCII→'?'
// のみ同一とみなす。
export const matchesSynthesizedProductionTemplate = (
	readbackTemplate: unknown,
	synthesizedTemplate: unknown,
): boolean => {
	if (!isRecord(readbackTemplate) || !isRecord(synthesizedTemplate)) return false
	if (!isRecord(readbackTemplate.Resources) || !isRecord(synthesizedTemplate.Resources)) return false
	if (
		!util.isDeepStrictEqual(
			withoutKey(readbackTemplate, 'Resources'),
			withoutKey(synthesizedTemplate, 'Resources'),
		)
	) {
		return false
	}
	const readbackIds = Object.keys(readbackTemplate.Resources)
	const synthesizedIds = Object.keys(synthesizedTemplate.Resources)
	if (
		readbackIds.length !== synthesizedIds.length ||
		!readbackIds.every((id) => Object.prototype.hasOwnProperty.call(synthesizedTemplate.Resources, id))
	) {
		return false
	}
	for (const logicalId of synthesizedIds) {
		const readRes = readbackTemplate.Resources[logicalId]
		const synRes = synthesizedTemplate.Resources[logicalId]
		if (logicalId === DAILY_BATCH_SFN_LOGICAL_ID) {
			if (util.isDeepStrictEqual(readRes, synRes) || isDailyBatchSfnOnlyNonAsciiDiff(readRes, synRes)) {
				continue
			}
			return false
		}
		if (!util.isDeepStrictEqual(readRes, synRes)) {
			return false
		}
	}
	return true
}

// ChangeSet の IncludePropertyValues（動的参照の BeforeValue のみ等）をマージする fullDiff に依存せず、
// デプロイ済み Original テンプレートと合成済みテンプレートの全体を直接比較する。
// 許可するフィールド（7 Lambda の Code.ImageUri + 対応する aws:asset:path、DailyBatchTaskDefinition の
// ContainerDefinitions[0].Image、および日次バッチ SFN DefinitionString の既知非 ASCII→'?' 変換）を除き、
// 最上位キー（Rules / Description / Metadata 等）と全リソース・全属性（DeletionPolicy / DependsOn 等）の
// 完全一致を必須とする。
export const compareProductionTemplates = (
	deployedTemplate: unknown,
	synthesizedTemplate: unknown,
	target: GitHubDeployTarget,
	bootstrapQualifier = DefaultStackSynthesizer.DEFAULT_QUALIFIER,
): ProductionTemplateDiffSummary => {
	const empty: ProductionTemplateDiffSummary = {
		valid: false,
		validLambdaImageIds: new Set(),
		validBatchImageChange: false,
		unchangedSfnPolicyIds: new Set(),
		unchangedResourceIds: new Set(),
		unchangedResourceTypes: new Map(),
		arnReferenceDependents: new Map(),
		changedCdkMetadataIds: new Set(),
	}
	if (!isRecord(deployedTemplate) || !isRecord(synthesizedTemplate)) return empty
	if (!isRecord(deployedTemplate.Resources) || !isRecord(synthesizedTemplate.Resources)) return empty
	if (
		deployedTemplate.Transform !== undefined ||
		synthesizedTemplate.Transform !== undefined ||
		containsFnTransform(deployedTemplate) ||
		containsFnTransform(synthesizedTemplate)
	) {
		return empty
	}
	// Resources 以外の最上位キー（AWSTemplateFormatVersion / Description / Metadata / Parameters /
	// Rules / Mappings / Conditions / Outputs 等）の完全一致を検証する。
	if (
		!util.isDeepStrictEqual(
			withoutKey(deployedTemplate, 'Resources'),
			withoutKey(synthesizedTemplate, 'Resources'),
		)
	) {
		return empty
	}
	const deployedIds = Object.keys(deployedTemplate.Resources)
	const synthesizedIds = Object.keys(synthesizedTemplate.Resources)
	if (
		deployedIds.length !== synthesizedIds.length ||
		!deployedIds.every((id) => Object.prototype.hasOwnProperty.call(synthesizedTemplate.Resources, id))
	) {
		return empty
	}

	const validLambdaImageIds = new Set<string>()
	const batchId = PRODUCTION_BATCH_TASK_DEFINITION.logicalId
	let validBatchImageChange = false
	const unchangedSfnPolicyIds = new Set<string>()
	const unchangedResourceIds = new Set<string>()
	const unchangedResourceTypes = new Map<string, string>()
	const changedCdkMetadataIds = new Set<string>()

	for (const logicalId of synthesizedIds) {
		const deployedRes = deployedTemplate.Resources[logicalId]
		const synthesizedRes = synthesizedTemplate.Resources[logicalId]
		if (
			!isRecord(deployedRes) ||
			!isRecord(synthesizedRes) ||
			deployedRes.Type === 'AWS::CloudFormation::Stack' ||
			synthesizedRes.Type === 'AWS::CloudFormation::Stack'
		) {
			return empty
		}
		if (util.isDeepStrictEqual(deployedRes, synthesizedRes)) {
			unchangedResourceIds.add(logicalId)
			if (typeof synthesizedRes.Type === 'string') {
				unchangedResourceTypes.set(logicalId, synthesizedRes.Type)
			}
		}
		if (ALLOWED_PRODUCTION_LAMBDA_IDS.has(logicalId)) {
			if (util.isDeepStrictEqual(deployedRes, synthesizedRes)) {
				continue
			}
			if (isPureLambdaImageUriOnlyChange(deployedRes, synthesizedRes, target, bootstrapQualifier)) {
				validLambdaImageIds.add(logicalId)
				continue
			}
			return empty
		}
		if (logicalId === batchId) {
			if (util.isDeepStrictEqual(deployedRes, synthesizedRes)) {
				continue
			}
			if (isPureBatchImageOnlyChange(deployedRes, synthesizedRes, target, bootstrapQualifier)) {
				validBatchImageChange = true
				continue
			}
			return empty
		}
		if (ALLOWED_PRODUCTION_SFN_POLICY_IDS.has(logicalId)) {
			if (isPureUnchangedSfnPolicy(deployedRes, synthesizedRes)) {
				unchangedSfnPolicyIds.add(logicalId)
				continue
			}
			return empty
		}
		if (logicalId === DAILY_BATCH_SFN_LOGICAL_ID) {
			if (
				util.isDeepStrictEqual(deployedRes, synthesizedRes) ||
				isDailyBatchSfnOnlyNonAsciiDiff(deployedRes, synthesizedRes)
			) {
				continue
			}
			return empty
		}
		if (util.isDeepStrictEqual(deployedRes, synthesizedRes)) {
			continue
		}
		if (isCdkMetadataAnalyticsOnlyChange(deployedRes, synthesizedRes)) {
			changedCdkMetadataIds.add(logicalId)
			continue
		}
		// 許可リスト外の全リソースは全属性（DeletionPolicy / UpdateReplacePolicy / DependsOn / Metadata / Properties 等）
		// を含めて完全一致でなければ拒否する。
		return empty
	}

	return {
		valid: true,
		validLambdaImageIds,
		validBatchImageChange,
		unchangedSfnPolicyIds,
		unchangedResourceIds,
		unchangedResourceTypes,
		arnReferenceDependents: collectArnReferenceDependents(synthesizedTemplate.Resources, unchangedResourceIds),
		changedCdkMetadataIds,
	}
}

const isUnchangedResourceDiff = (resourceDiff: unknown): boolean => {
	if (resourceDiff === undefined || resourceDiff === null) return true
	if (!isRecord(resourceDiff)) return false
	if (resourceDiff.isAddition === true || resourceDiff.isRemoval === true || resourceDiff.isDifferent === true) {
		return false
	}
	const propertyUpdates = isRecord(resourceDiff.propertyUpdates) ? resourceDiff.propertyUpdates : {}
	const otherChanges = isRecord(resourceDiff.otherChanges) ? resourceDiff.otherChanges : {}
	return Object.keys(propertyUpdates).length === 0 && Object.keys(otherChanges).length === 0
}

// CDK_TOOLKIT_I5060 が渡す templateDiffs を検査し、本番で許可する変更（既存 Lambda 7 本の
// Code.ImageUri・DailyBatchTaskDefinition の ContainerDefinitions[0].Image・変更なしの 4 SFN Policy）
// だけが揃っているかを判定する。templates が与えられたときは ChangeSet の IncludePropertyValues
// マージに影響されない純粋テンプレート比較を正として使用する。
export const inspectProductionTemplateDiff = (
	templateDiffs: unknown,
	stackName: string,
	target: GitHubDeployTarget,
	templates?: ProductionTemplates,
	bootstrapQualifier = DefaultStackSynthesizer.DEFAULT_QUALIFIER,
): ProductionTemplateDiffSummary => {
	const empty: ProductionTemplateDiffSummary = {
		valid: false,
		validLambdaImageIds: new Set(),
		validBatchImageChange: false,
		unchangedSfnPolicyIds: new Set(),
		unchangedResourceIds: new Set(),
		unchangedResourceTypes: new Map(),
		arnReferenceDependents: new Map(),
		changedCdkMetadataIds: new Set(),
	}
	if (!isRecord(templateDiffs)) return empty
	const stackNames = Object.keys(templateDiffs)
	if (stackNames.length !== 1 || stackNames[0] !== stackName) return empty
	const stackDiff = templateDiffs[stackName]
	if (!isRecord(stackDiff)) return empty
	if (
		!isEmptyDiffSection(stackDiff.transform) ||
		!isEmptyDiffSection(stackDiff.unknown) ||
		!isEmptyDiffSection(stackDiff.metadata) ||
		!isEmptyDiffSection(stackDiff.conditions) ||
		!isEmptyDiffSection(stackDiff.mappings) ||
		!isEmptyDiffSection(stackDiff.parameters) ||
		!isEmptyDiffSection(stackDiff.outputs)
	) {
		return empty
	}
	if (isRecord(stackDiff.iamChanges) && stackDiff.iamChanges.hasChanges === true) return empty
	if (isRecord(stackDiff.securityGroupChanges) && stackDiff.securityGroupChanges.hasChanges === true) {
		return empty
	}

	if (templates !== undefined) {
		return compareProductionTemplates(templates.deployed, templates.synthesized, target, bootstrapQualifier)
	}

	const resources = isRecord(stackDiff.resources) && isRecord(stackDiff.resources.diffs)
		? stackDiff.resources.diffs
		: undefined
	if (resources === undefined) return empty

	const validLambdaImageIds = new Set<string>()
	for (const logicalId of ALLOWED_PRODUCTION_LAMBDA_IDS) {
		const rd = resources[logicalId]
		if (isRecord(rd) && rd.isDifferent === true && isLambdaImageUriOnlyDiff(rd, target, bootstrapQualifier)) {
			validLambdaImageIds.add(logicalId)
		}
	}

	const batchRd = resources[PRODUCTION_BATCH_TASK_DEFINITION.logicalId]
	const validBatchImageChange =
		isRecord(batchRd) && batchRd.isDifferent === true && isBatchImageOnlyDiff(batchRd, target, bootstrapQualifier)

	const unchangedSfnPolicyIds = new Set<string>()
	for (const policyId of ALLOWED_PRODUCTION_SFN_POLICY_IDS) {
		if (isUnchangedResourceDiff(resources[policyId])) {
			unchangedSfnPolicyIds.add(policyId)
		}
	}

	return {
		valid: true,
		validLambdaImageIds,
		validBatchImageChange,
		unchangedSfnPolicyIds,
		unchangedResourceIds: new Set(),
		unchangedResourceTypes: new Map(),
		arnReferenceDependents: new Map(),
		changedCdkMetadataIds: new Set(),
	}
}

// テンプレート自体に Transform（マクロ）、任意の場所の Fn::Transform、またはネストスタックが含まれていないことを確かめる。
export const assertProductionTemplateStructure = (template: unknown): void => {
	if (!isRecord(template) || !isRecord(template.Resources)) {
		throw new ToolkitError('DisallowedProductionChange', 'invalid synthesized template')
	}
	if (template.Transform !== undefined || containsFnTransform(template)) {
		throw new ToolkitError('DisallowedProductionChange', 'template transforms are disallowed in production')
	}
	for (const resource of Object.values(template.Resources)) {
		if (!isRecord(resource) || resource.Type === 'AWS::CloudFormation::Stack') {
			throw new ToolkitError('DisallowedProductionChange', 'nested stacks are disallowed in production')
		}
	}
}

// AWS CLI は値のない項目を null で返す。SDK と同じく項目なしにそろえる。配列の要素の null は欠落を隠すため拒否する。
const omitNullFields = (node: unknown): unknown => {
	if (Array.isArray(node)) {
		return node.map((value) => {
			if (value === null) {
				throw new ToolkitError('DisallowedProductionChange', 'null entry in change set description')
			}
			return omitNullFields(value)
		})
	}
	if (!isRecord(node)) return node
	return Object.fromEntries(
		Object.entries(node)
			.filter(([, value]) => value !== null)
			.map(([key, value]) => [key, omitNullFields(value)]),
	)
}

const CHANGE_SET_HEADER_KEYS = [
	'ChangeSetId',
	'ChangeSetName',
	'StackId',
	'StackName',
	'Status',
	'ExecutionStatus',
	'ParentChangeSetId',
	'RootChangeSetId',
] as const

// DescribeChangeSet の全ページを 1 つにまとめる。途中で切れた応答や、ページ間で食い違う応答は全件として扱わない。
export const mergeChangeSetPages = (pages: readonly unknown[]): PreparedChangeSet['changeSet'] => {
	const reject = (reason: string): never => {
		throw new ToolkitError('DisallowedProductionChange', reason)
	}
	const normalized = pages.map(omitNullFields).filter(isRecord)
	if (normalized.length === 0 || normalized.length !== pages.length) {
		reject('invalid change set description')
	}
	const [first] = normalized
	const changes: unknown[] = []
	normalized.forEach((page, index) => {
		if ((page.NextToken !== undefined) !== index < normalized.length - 1) {
			reject('incomplete change set description')
		}
		if (!CHANGE_SET_HEADER_KEYS.every((key) => util.isDeepStrictEqual(page[key], first[key]))) {
			reject('inconsistent change set description')
		}
		if (!Array.isArray(page.Changes)) {
			return reject('missing changes in change set description')
		}
		changes.push(...page.Changes)
	})
	return { ...withoutKey(first, 'NextToken'), Changes: changes } as PreparedChangeSet['changeSet']
}

// 読み直した変更セットが、Toolkit が作成し、これから実行するものと同一で、実行可能であることを確かめる。
export const assertDescribesPreparedChangeSet = (
	described: PreparedChangeSet['changeSet'],
	prepared: PreparedChangeSet,
): void => {
	if (
		described.ChangeSetId !== prepared.id ||
		described.ChangeSetName !== prepared.changeSet.ChangeSetName ||
		described.StackId !== prepared.changeSet.StackId ||
		described.StackName !== prepared.changeSet.StackName ||
		described.Status !== 'CREATE_COMPLETE' ||
		described.ExecutionStatus !== 'AVAILABLE'
	) {
		throw new ToolkitError('DisallowedProductionChange', 'described change set is not the prepared one')
	}
}

// 実行予定の変更セットの実パラメータが、正本パラメータおよび既存スタックのパラメータ値と一致することを検証する。
// パラメータ値だけを変更する更新（AlarmEmail / WIF パラメータ等）は実行前に拒否する。
export const validateProductionChangeSetParameters = (
	changeSet: NonNullable<SuccessfulDeployStackResult['changeSet']>,
	target: GitHubDeployTarget,
	deployedParameters: Readonly<Record<string, string>>,
	synthesizedTemplate: Record<string, unknown>,
): void => {
	const reject: (reason: string) => never = (reason: string): never => {
		throw new ToolkitError('DisallowedProductionChange', reason)
	}
	const templateParamKeys = new Set(Object.keys(normalizeTemplateSection(synthesizedTemplate.Parameters)))
	const params = changeSet.Parameters
	if (!Array.isArray(params)) {
		if (templateParamKeys.size === 0) return
		return reject('missing change set parameters')
	}
	const seen = new Set<string>()
	for (const param of params) {
		const key = param.ParameterKey
		if (typeof key !== 'string' || !templateParamKeys.has(key) || seen.has(key)) {
			return reject('unexpected change set parameter')
		}
		seen.add(key)
		if (!Object.prototype.hasOwnProperty.call(deployedParameters, key)) {
			return reject('missing deployed stack parameter')
		}
		const deployedValue = deployedParameters[key]
		if (Object.prototype.hasOwnProperty.call(target.parameters, key)) {
			const expected = target.parameters[key]
			if (param.ParameterValue !== expected || deployedValue !== expected) {
				return reject('target parameter value mismatch')
			}
		} else if (param.UsePreviousValue === true) {
			if (param.ParameterValue !== undefined && param.ParameterValue !== deployedValue) {
				return reject('parameter value modified')
			}
		} else if (param.ParameterValue !== deployedValue) {
			return reject('parameter value modified')
		}
	}
	if (seen.size !== templateParamKeys.size) {
		return reject('incomplete change set parameters')
	}
}

const ALLOWED_LAMBDA_SCOPES = new Set(['Properties', 'Metadata'])
const ALLOWED_BATCH_REPLACEMENTS = new Set(['True', 'False', 'Conditional'])
const ALLOWED_CDK_METADATA_REPLACEMENTS = new Set(['False', 'Conditional'])
const ALLOWED_CDK_METADATA_RECREATIONS = new Set(['Never', 'Conditionally'])

// CloudFormation の実際の DescribeChangeSet 結果とテンプレート差分の両方を突き合わせ、
// 許可対象以外の変更（新規作成・削除・ネットワーク・その他 IAM・Lambda 権限・API・シークレット・
// Scheduler・マクロ/ネスト・SFN IAM::Policy 本文の改変）を実行前に拒否する。
export const validateProductionChangeSet = (
	changeSet: NonNullable<SuccessfulDeployStackResult['changeSet']>,
	templateSummary: ProductionTemplateDiffSummary | undefined,
): void => {
	const reject = (reason: string): never => {
		throw new ToolkitError('DisallowedProductionChange', reason)
	}
	if (templateSummary === undefined || !templateSummary.valid) {
		reject('invalid template diff summary')
	}
	const summary = templateSummary!
	if (changeSet.NextToken !== undefined) {
		reject('paginated change set is disallowed')
	}
	if (changeSet.ParentChangeSetId !== undefined || changeSet.RootChangeSetId !== undefined) {
		reject('nested change set is disallowed')
	}
	const changes = changeSet.Changes
	if (!Array.isArray(changes) || changes.length === 0) {
		reject('empty change set')
	}

	const hasBatchTaskDefinitionChange = changes!.some(
		(change) =>
			change.Type === 'Resource' &&
			change.ResourceChange?.LogicalResourceId === PRODUCTION_BATCH_TASK_DEFINITION.logicalId,
	)
	const changedLambdaIds = new Set<string>()
	for (const change of changes!) {
		const logicalId = change.ResourceChange?.LogicalResourceId
		if (
			change.Type === 'Resource' &&
			change.ResourceChange?.Action === 'Modify' &&
			logicalId !== undefined &&
			summary.validLambdaImageIds.has(logicalId)
		) {
			changedLambdaIds.add(logicalId)
		}
	}
	const replacementByLogicalId = new Map<string, string | undefined>()
	for (const change of changes!) {
		if (change.Type === 'Resource' && change.ResourceChange?.LogicalResourceId !== undefined) {
			replacementByLogicalId.set(change.ResourceChange.LogicalResourceId, change.ResourceChange.Replacement)
		}
	}
	// Lambda の Arn から始まる参照閉包だけを下流伝播の起点にする。変更セットに実際に存在しない
	// Lambda や、到達可能でも直接の参照元ではないリソースを CausingEntity に指定できない。
	const reachableArnSources = new Set(changedLambdaIds)
	const queue = [...changedLambdaIds]
	for (let index = 0; index < queue.length; index++) {
		const source = queue[index]
		for (const dependent of summary.arnReferenceDependents.get(source)?.keys() ?? []) {
			if (reachableArnSources.has(dependent)) continue
			reachableArnSources.add(dependent)
			queue.push(dependent)
		}
	}

	for (const change of changes!) {
		if (change.Type !== 'Resource' || change.ResourceChange === undefined) {
			reject('non-resource change is disallowed')
		}
		const rc = change.ResourceChange!
		if (rc.ChangeSetId !== undefined) {
			reject('nested stack change is disallowed')
		}
		if (rc.Action !== 'Modify') {
			reject('only Modify action is allowed')
		}
		const scope = rc.Scope
		const details = rc.Details
		if (!Array.isArray(scope) || scope.length === 0 || !Array.isArray(details) || details.length === 0) {
			reject('missing change scope or details')
		}
		const logicalId = rc.LogicalResourceId ?? ''

		if (ALLOWED_PRODUCTION_LAMBDA_IDS.has(logicalId)) {
			if (
				rc.ResourceType !== 'AWS::Lambda::Function' ||
				rc.Replacement !== 'False' ||
				!scope!.every((s) => ALLOWED_LAMBDA_SCOPES.has(s))
			) {
				reject('disallowed lambda change')
			}
			let hasCodeProperty = false
			for (const detail of details!) {
				const attr = detail.Target?.Attribute
				if (attr === 'Properties') {
					if (detail.Target?.Name !== 'Code' || detail.ChangeSource !== 'DirectModification') {
						reject('disallowed lambda property change')
					}
					hasCodeProperty = true
				} else if (attr !== 'Metadata') {
					reject('disallowed lambda attribute change')
				}
			}
			if (!hasCodeProperty || !summary.validLambdaImageIds.has(logicalId)) {
				reject('lambda change is not limited to Code.ImageUri')
			}
			continue
		}

		if (logicalId === PRODUCTION_BATCH_TASK_DEFINITION.logicalId) {
			if (
				rc.ResourceType !== 'AWS::ECS::TaskDefinition' ||
				!ALLOWED_BATCH_REPLACEMENTS.has(rc.Replacement ?? '') ||
				!scope!.every((s) => s === 'Properties')
			) {
				reject('disallowed task definition change')
			}
			let hasContainerDefinitions = false
			for (const detail of details!) {
				if (
					detail.Target?.Attribute !== 'Properties' ||
					detail.Target?.Name !== 'ContainerDefinitions' ||
					detail.ChangeSource !== 'DirectModification'
				) {
					reject('disallowed task definition property change')
				}
				hasContainerDefinitions = true
			}
			if (!hasContainerDefinitions || !summary.validBatchImageChange) {
				reject('task definition change is not limited to ContainerDefinitions[0].Image')
			}
			continue
		}

		if (ALLOWED_PRODUCTION_SFN_POLICY_IDS.has(logicalId)) {
			if (
				!hasBatchTaskDefinitionChange ||
				rc.ResourceType !== 'AWS::IAM::Policy' ||
				rc.Replacement !== 'False' ||
				!scope!.every((s) => s === 'Properties')
			) {
				reject('disallowed sfn policy change')
			}
			let hasPolicyDocumentReference = false
			for (const detail of details!) {
				if (
					detail.Target?.Attribute !== 'Properties' ||
					detail.Target?.Name !== 'PolicyDocument' ||
					(detail.Evaluation !== 'Dynamic' && detail.Evaluation !== 'Static') ||
					detail.ChangeSource !== 'ResourceReference' ||
					detail.CausingEntity !== PRODUCTION_BATCH_TASK_DEFINITION.logicalId
				) {
					reject('sfn policy change must be a resource reference to DailyBatchTaskDefinition')
				}
				hasPolicyDocumentReference = true
			}
			if (!hasPolicyDocumentReference || !summary.unchangedSfnPolicyIds.has(logicalId)) {
				reject('sfn policy template document was modified')
			}
			continue
		}

		// テンプレート比較で「両側とも AWS::CDK::Metadata 型、Analytics の値だけが違う」と確かめたリソースに限り、
		// Properties.Analytics の直接の変更だけを許す。CloudFormation は AWS::CDK::Metadata の Analytics の変更を
		// Replacement=Conditional / RequiresRecreation=Conditionally / Evaluation=Static / ChangeSource=DirectModification
		// として返す（DEV の実測）。AWS::CDK::Metadata は AWS 側の実体を持たないので、Conditional も許す。
		// Replacement=True、RequiresRecreation=Always、他の属性・プロパティ、参照による変更（CausingEntity あり）は拒否する。
		if (summary.changedCdkMetadataIds.has(logicalId)) {
			if (
				rc.ResourceType !== CDK_METADATA_RESOURCE_TYPE ||
				!ALLOWED_CDK_METADATA_REPLACEMENTS.has(rc.Replacement ?? 'False') ||
				!scope!.every((s) => s === 'Properties')
			) {
				reject('disallowed cdk metadata change')
			}
			for (const detail of details!) {
				if (
					detail.Target?.Attribute !== 'Properties' ||
					detail.Target?.Name !== 'Analytics' ||
					!ALLOWED_CDK_METADATA_RECREATIONS.has(detail.Target?.RequiresRecreation ?? '') ||
					detail.Evaluation !== 'Static' ||
					detail.ChangeSource !== 'DirectModification' ||
					detail.CausingEntity !== undefined
				) {
					reject('cdk metadata change must be limited to a static Properties.Analytics update')
				}
			}
			continue
		}

		// Lambda Permission / SNS Subscription の観測済み Conditional は、ARN 参照プロパティと
		// 実テンプレートの型・プロパティに限定する。参照元も非置換なので実行時 ARN は変わらない。
		const expectedResourceType = summary.unchangedResourceTypes.get(logicalId)
		const hasAllowedReplacement =
			rc.Replacement === undefined ||
			rc.Replacement === 'False' ||
			(rc.Replacement === 'Conditional' && CONDITIONAL_ARN_PROPAGATION_TARGETS.has(rc.ResourceType ?? ''))
		if (
			changedLambdaIds.size > 0 &&
			summary.unchangedResourceIds.has(logicalId) &&
			expectedResourceType !== undefined &&
			expectedResourceType === rc.ResourceType &&
			hasAllowedReplacement
		) {
			let isPureArnPropagation = true
			for (const detail of details!) {
				const causingEntity = detail.CausingEntity
				const source = causingEntity?.endsWith('.Arn') ? causingEntity.slice(0, -'.Arn'.length) : undefined
				const targetName = detail.Target?.Name
				const sourceReplacement = source === undefined ? undefined : replacementByLogicalId.get(source)
				const hasAllowedConditionalTarget =
					rc.Replacement !== 'Conditional' ||
					CONDITIONAL_ARN_PROPAGATION_TARGETS.get(expectedResourceType)?.has(targetName ?? '') === true
				if (
					detail.Target?.Attribute !== 'Properties' ||
					detail.Evaluation !== 'Dynamic' ||
					detail.ChangeSource !== 'ResourceAttribute' ||
					source === undefined ||
					!reachableArnSources.has(source) ||
					summary.arnReferenceDependents.get(source)?.get(logicalId)?.has(targetName ?? '') !== true ||
					(sourceReplacement !== undefined && sourceReplacement !== 'False') ||
					!hasAllowedConditionalTarget
				) {
					isPureArnPropagation = false
					break
				}
			}
			if (isPureArnPropagation) continue
		}

		reject('resource outside production allowlist')
	}
}

const assumeRoleForCloudFormation = (
	roleArn: string,
	region: string,
	sessionName: string,
): NodeJS.ProcessEnv => {
	const raw = execFileSync(
		'aws',
		[
			'sts',
			'assume-role',
			'--role-arn',
			roleArn,
			'--role-session-name',
			sessionName,
			'--duration-seconds',
			'900',
			'--region',
			region,
			'--output',
			'json',
		],
		{ encoding: 'utf8', stdio: ['ignore', 'pipe', 'ignore'] },
	)
	const creds = (JSON.parse(raw) as { Credentials?: Record<string, string> }).Credentials
	if (!creds?.AccessKeyId || !creds?.SecretAccessKey || !creds?.SessionToken) {
		throw new ToolkitError('AssumeRoleFailed', 'failed to assume stack role')
	}
	return {
		PATH: process.env.PATH,
		AWS_ACCESS_KEY_ID: creds.AccessKeyId,
		AWS_SECRET_ACCESS_KEY: creds.SecretAccessKey,
		AWS_SESSION_TOKEN: creds.SessionToken,
		AWS_REGION: region,
		AWS_DEFAULT_REGION: region,
	}
}

export const readDeployedStackParameters = (
	config: GitHubDeployTargets,
	target: GitHubDeployTarget,
	roleArn: string,
	runId: string,
): Record<string, string> => {
	const raw = execFileSync(
		'aws',
		[
			'cloudformation',
			'describe-stacks',
			'--stack-name',
			config.stackName,
			'--region',
			target.region,
			'--output',
			'json',
		],
		{
			encoding: 'utf8',
			env: assumeRoleForCloudFormation(roleArn, target.region, `aws-cdk-params-${runId}`),
			stdio: ['ignore', 'pipe', 'ignore'],
		},
	)
	const parsed = JSON.parse(raw) as {
		Stacks?: Array<{
			StackId?: string
			Parameters?: Array<{ ParameterKey?: string; ParameterValue?: string }>
		}>
	}
	const stacks = parsed.Stacks
	const prefix = `arn:aws:cloudformation:${target.region}:${target.account}:stack/${config.stackName}/`
	if (!Array.isArray(stacks) || stacks.length !== 1 || !stacks[0].StackId?.startsWith(prefix)) {
		throw new ToolkitError('DisallowedProductionChange', 'unexpected deployed stack')
	}
	const result: Record<string, string> = {}
	for (const param of stacks[0].Parameters ?? []) {
		if (typeof param.ParameterKey === 'string' && typeof param.ParameterValue === 'string') {
			result[param.ParameterKey] = param.ParameterValue
		}
	}
	return result
}

// 本番の実行ロールが、合成したテンプレートのイメージ更新を最後まで実行できることを、変更セットの実行前に確かめる。
// 実際の物理名と適用済みのポリシーを読み、CI と同じ比較（assertExecutionRoleReady）をする。
// 読めないときも確かめられていないので、同じ固定コードで止める。
export const verifyProductionExecutionRole = (
	config: GitHubDeployTargets,
	target: GitHubDeployTarget,
	stackRoleArn: string,
	runId: string,
	synthesizedTemplate: unknown,
	bootstrapQualifier: string,
): void => {
	try {
		const env = assumeRoleForCloudFormation(stackRoleArn, target.region, `aws-cdk-exec-role-${runId}`)
		const aws = (...args: string[]): Record<string, unknown> =>
			JSON.parse(
				execFileSync('aws', [...args, '--region', target.region, '--output', 'json'], {
					encoding: 'utf8',
					env,
					stdio: ['ignore', 'pipe', 'ignore'],
					maxBuffer: 16 * 1024 * 1024,
				}),
			)
		// NextToken は AWS CLI がたどる。残っていれば一覧が途中で切れている。
		const listed = aws('cloudformation', 'list-stack-resources', '--stack-name', config.stackName)
		if (listed.NextToken != null || !Array.isArray(listed.StackResourceSummaries)) {
			throw new Error('Incomplete inventory response')
		}
		const readRole = (command: string, ...args: string[]) =>
			aws('iam', command, '--role-name', target.executionRoleName!, ...args)
		assertExecutionRoleReady(
			config,
			synthesizedTemplate,
			listed.StackResourceSummaries as StackResourceSummary[],
			{
				role: readRole('get-role'),
				inlinePolicies: readRole('list-role-policies'),
				attachedPolicies: readRole('list-attached-role-policies'),
				policy: readRole('get-role-policy', '--policy-name', PRODUCTION_EXECUTION_POLICY_NAME),
			},
			bootstrapQualifier,
		)
	} catch {
		// 原因には ARN や物理名が入りうるため、cause にも残さない。
		throw new ToolkitError('ExecutionRoleUnverified', 'production execution role is not ready')
	}
}

// 本番専用 stack ロールを引き受け、デプロイ済みテンプレート/パラメータ取得、変更セット本体のテンプレート取得、
// 既存 gha-* 変更セットの事前掃除、および拒否済み変更セットの削除を行う。
export const createAwsCliProductionCfnClient = (
	config: GitHubDeployTargets,
	target: GitHubDeployTarget,
	runId: string,
): ProductionCfnClient => {
	const stackRoleArn = productionRoles(target).stack
	const assumedEnv = (): NodeJS.ProcessEnv =>
		assumeRoleForCloudFormation(stackRoleArn, target.region, `aws-cdk-guard-${runId}`)

	const getTemplate = (extraArgs: string[]): Record<string, unknown> => {
		const raw = execFileSync(
			'aws',
			[
				'cloudformation',
				'get-template',
				'--stack-name',
				config.stackName,
				...extraArgs,
				'--template-stage',
				'Original',
				'--region',
				target.region,
				'--output',
				'json',
			],
			{ encoding: 'utf8', env: assumedEnv(), stdio: ['ignore', 'pipe', 'ignore'] },
		)
		const body = (JSON.parse(raw) as { TemplateBody?: unknown }).TemplateBody
		const parsed = typeof body === 'string' ? JSON.parse(body) : body
		if (!isRecord(parsed)) {
			throw new ToolkitError('DisallowedProductionChange', 'invalid cloudformation template')
		}
		return parsed
	}

	const deleteOne = (changeSetIdOrName: string): void => {
		execFileSync(
			'aws',
			[
				'cloudformation',
				'delete-change-set',
				'--stack-name',
				config.stackName,
				'--change-set-name',
				changeSetIdOrName,
				'--region',
				target.region,
			],
			{ encoding: 'utf8', env: assumedEnv(), stdio: ['ignore', 'ignore', 'ignore'] },
		)
	}

	return {
		async getDeployedTemplate(): Promise<Record<string, unknown>> {
			return getTemplate([])
		},
		async getDeployedParameters(): Promise<Record<string, string>> {
			return readDeployedStackParameters(config, target, stackRoleArn, runId)
		},
		async getChangeSetTemplate(changeSetId: string): Promise<Record<string, unknown>> {
			return getTemplate(['--change-set-name', changeSetId])
		},
		async describeChangeSet(changeSetId: string): Promise<PreparedChangeSet['changeSet']> {
			const env = assumedEnv()
			const pages: unknown[] = []
			let nextToken: string | undefined
			do {
				if (pages.length >= 20) {
					throw new ToolkitError('DisallowedProductionChange', 'too many change set description pages')
				}
				const raw = execFileSync(
					'aws',
					[
						'cloudformation',
						'describe-change-set',
						'--stack-name',
						config.stackName,
						'--change-set-name',
						changeSetId,
						'--region',
						target.region,
						'--output',
						'json',
						// 自動のページ送りに頼らず NextToken を自分で確かめる。
						'--no-paginate',
						...(nextToken ? ['--next-token', nextToken] : []),
					],
					{ encoding: 'utf8', env, stdio: ['ignore', 'pipe', 'ignore'], maxBuffer: 16 * 1024 * 1024 },
				)
				const page = JSON.parse(raw) as { NextToken?: string | null }
				pages.push(page)
				nextToken = page?.NextToken ?? undefined
			} while (nextToken)
			return mergeChangeSetPages(pages)
		},
		async purgeExistingGhaChangeSets(): Promise<void> {
			const env = assumedEnv()
			let nextToken: string | undefined
			for (let page = 0; page < 20; page++) {
				const args = [
					'cloudformation',
					'list-change-sets',
					'--stack-name',
					config.stackName,
					'--region',
					target.region,
					'--output',
					'json',
					'--no-paginate',
					...(nextToken ? ['--next-token', nextToken] : []),
				]
				const raw = execFileSync('aws', args, { encoding: 'utf8', env, stdio: ['ignore', 'pipe', 'ignore'] })
				const listed = JSON.parse(raw) as {
					Summaries?: Array<{ ChangeSetId?: string; ChangeSetName?: string }>
					NextToken?: string
				}
				for (const summary of listed.Summaries ?? []) {
					if (typeof summary.ChangeSetName === 'string' && summary.ChangeSetName.startsWith('gha-')) {
						deleteOne(summary.ChangeSetId ?? summary.ChangeSetName)
					}
				}
				if (!listed.NextToken) return
				nextToken = listed.NextToken
			}
			throw new ToolkitError('ChangeSetCreationFailed', 'too many change set pages')
		},
		async deleteChangeSet(changeSetIdOrName: string): Promise<void> {
			deleteOne(changeSetIdOrName)
		},
	}
}

// 出力をしない IoHost。判定に使うフラグだけを記録し、確認プロンプトは `--require-approval broadening`
// （承認したときは `never`）と同じ規則で答える。本番 deploy では許可外の差分・権限変更も拒否する（fail-closed）。
export class SilentDecisionIoHost implements IIoHost {
	public readonly diffReports: DiffReport[] = []
	private readonly results: Pick<SuccessfulDeployStackResult, 'type' | 'noOp' | 'stackArn' | 'changeSet'>[] = []
	public securityChangesSeen = false
	// deploy の確認は、変更セットに変更があるときだけ求められる（変更セットが空なら toolkit-lib が確認を省く）。
	public deployConfirmationRequested = false
	public securityApprovalRequired = false
	public disallowedProductionChange = false
	public unexpectedPrompt = false
	public productionTemplateDiff: ProductionTemplateDiffSummary | undefined = undefined

	constructor(
		private readonly approveSecurityChanges: boolean,
		private readonly productionGuard?: ProductionGuardContext,
	) {}

	public get productionTemplates(): ProductionTemplates | undefined {
		return this.productionGuard?.templates
	}

	public async notify(msg: IoMessage<unknown>): Promise<void> {
		// execute: false の結果は確認に使った変更セットを含む。出力値や差分本文は保持しない。
		if (msg.code === 'CDK_TOOLKIT_I5900') {
			const { type, noOp, stackArn, changeSet } = msg.data as SuccessfulDeployStackResult
			this.results.push({ type, noOp, stackArn, changeSet })
			return
		}
		if (msg.code !== 'CDK_TOOLKIT_I4002') {
			return
		}
		const data = msg.data as {
			numStacksWithChanges?: unknown
			permissionChanges?: unknown
		}
		this.diffReports.push({
			numStacksWithChanges:
				typeof data?.numStacksWithChanges === 'number'
					? data.numStacksWithChanges
					: -1,
			permissionChanges:
				typeof data?.permissionChanges === 'string'
					? data.permissionChanges
					: 'unknown',
		})
	}

	// 判定後に同名の変更セットへ差し替えられても、名前から ID を引き直さない。
	public preparedChangeSet(
		target: GitHubDeployTarget,
		stack: string,
		name: string,
	): PreparedChangeSet | undefined {
		const result = this.results[0]
		const change = result?.changeSet
		const prefix = `arn:aws:cloudformation:${target.region}:${target.account}:`
		const matches = (arn: unknown, resourcePath: string): arn is string =>
			typeof arn === 'string' &&
			arn.startsWith(prefix + resourcePath) &&
			/^[a-zA-Z0-9-]+$/.test(arn.slice((prefix + resourcePath).length))
		if (
			this.results.length === 1 &&
			result.type === 'did-deploy-stack' &&
			!this.unexpectedPrompt &&
			!this.securityApprovalRequired &&
			!this.disallowedProductionChange
		) {
			if (result.noOp === true && change === undefined && !this.deployConfirmationRequested) {
				return undefined
			}
			if (
				result.noOp === false &&
				this.deployConfirmationRequested &&
				change?.Status === 'CREATE_COMPLETE' &&
				change.ExecutionStatus === 'AVAILABLE' &&
				change.StackName === stack &&
				change.StackId === result.stackArn &&
				matches(change.StackId, `stack/${stack}/`) &&
				change.ChangeSetName === name &&
				matches(change.ChangeSetId, `changeSet/${name}/`)
			) {
				return { id: change.ChangeSetId, changeSet: change }
			}
		}
		throw new ToolkitError('ChangeSetCreationFailed', 'invalid preparation result')
	}

	public async requestResponse<T>(msg: IoRequest<unknown, T>): Promise<T> {
		if (msg.code === 'CDK_TOOLKIT_I5060') {
			this.deployConfirmationRequested = true
			const data = msg.data as { permissionChangeType?: unknown; templateDiffs?: unknown } | undefined
			const type = data?.permissionChangeType
			if (this.productionGuard !== undefined) {
				if (type !== PermissionChangeType.NONE) {
					if (type !== PermissionChangeType.NON_BROADENING) {
						this.securityChangesSeen = true
					}
					this.disallowedProductionChange = true
					return false as T
				}
				const summary = inspectProductionTemplateDiff(
					data?.templateDiffs,
					this.productionGuard.stackName,
					this.productionGuard.target,
					this.productionGuard.templates,
					this.productionGuard.bootstrapQualifier,
				)
				this.productionTemplateDiff = summary
				if (!summary.valid) {
					this.disallowedProductionChange = true
					return false as T
				}
				return true as T
			}
			if (type === PermissionChangeType.BROADENING) {
				this.securityChangesSeen = true
				if (!this.approveSecurityChanges) {
					this.securityApprovalRequired = true
					return false as T
				}
				return true as T
			}
			if (
				type === PermissionChangeType.NONE ||
				type === PermissionChangeType.NON_BROADENING
			) {
				return true as T
			}
			// 権限変更の種類が分からないときは、権限を広げる変更として扱う。
			this.securityChangesSeen = true
			this.securityApprovalRequired = !this.approveSecurityChanges
			return this.approveSecurityChanges as T
		}
		this.unexpectedPrompt = true
		if (typeof msg.defaultResponse === 'boolean') {
			return false as T
		}
		// 真偽値以外の入力（MFA トークンなど）は求めない。値を返さずに止める。
		throw new ToolkitError('UnexpectedPrompt', 'unexpected prompt')
	}
}

// 変更の有無は CDK_TOOLKIT_I4002 の numStacksWithChanges（`cdk diff --fail` の終了コードと同じ値）を正とする。
// toolkit.diff() の戻り値の TemplateDiff は、CDK のメタデータや CloudFormation が化かす非 ASCII 文字の変更を
// 含んだままのことがあるため、「戻り値が空なら変更なし」の向きだけを整合として確かめる。
export const classifyDiff = (
	reports: readonly DiffReport[],
	diffs: Readonly<Record<string, { isEmpty: boolean }>>,
	stackName: string,
): string[] => {
	const names = Object.keys(diffs)
	const report = reports.length === 1 ? reports[0] : undefined
	const diff = names.length === 1 ? diffs[stackName] : undefined
	const lines: string[] = []
	const knownPermission = (
		[
			PermissionChangeType.NONE,
			PermissionChangeType.NON_BROADENING,
			PermissionChangeType.BROADENING,
		] as string[]
	).includes(report?.permissionChanges ?? '')
	const broadening =
		report?.permissionChanges === PermissionChangeType.BROADENING
	const consistent =
		report !== undefined &&
		diff !== undefined &&
		knownPermission &&
		(report.numStacksWithChanges === 0 || report.numStacksWithChanges === 1) &&
		!(diff.isEmpty && report.numStacksWithChanges !== 0) &&
		// 権限の変更があるのに変更なしとは扱わない（広げる変更も広げない変更も）。
		!(
			report.numStacksWithChanges === 0 &&
			report.permissionChanges !== PermissionChangeType.NONE
		)
	if (!consistent) {
		lines.push('CHANGES UNKNOWN')
	} else {
		lines.push(
			report.numStacksWithChanges === 0 ? 'NO_CHANGES' : 'CHANGES_PRESENT',
		)
	}
	if (broadening || (report !== undefined && !knownPermission)) {
		lines.push('SECURITY_CHANGES')
	}
	return lines
}

const FAILURE_BY_ERROR_NAME: Readonly<Record<string, FailureCode>> = {
	AssemblyError: 'synth-failed',
	NoStacksMatched: 'synth-failed',
	AmbiguousStackSelection: 'synth-failed',
	ChangeSetCreationFailed: 'change-set-creation-failed',
	DisallowedProductionChange: 'disallowed-production-change',
	ExecutionRoleUnverified: 'execution-role-unverified',
	AssetBuildFailed: 'asset-build-failed',
	AssetPublishFailed: 'asset-publish-failed',
	DeploymentError: 'stack-deployment-failed',
	BootstrapStackRequired: 'bootstrap-required',
	InsufficientBootstrapStackVersion: 'bootstrap-required',
	OutdatedBootstrapStack: 'bootstrap-required',
	NoCredentials: 'authentication-failed',
	NoBaseCredentials: 'authentication-failed',
	AssumeRoleFailed: 'authentication-failed',
	UnexpectedPrompt: 'unexpected-prompt',
	// AWS SDK の例外名（cause の先）
	AccessDenied: 'access-denied',
	AccessDeniedException: 'access-denied',
	UnauthorizedOperation: 'access-denied',
	ExpiredToken: 'authentication-failed',
	ExpiredTokenException: 'authentication-failed',
	InvalidClientTokenId: 'authentication-failed',
	ValidationError: 'cloudformation-validation-error',
	Throttling: 'throttled',
	ThrottlingException: 'throttled',
	TooManyRequestsException: 'throttled',
}

// 例外の種類（toolkit-lib のエラー型と名前、cause をたどった先の AWS SDK 例外の名前）だけを固定コードに対応付ける。
// message と stack は読まない。公開するのは、ランナー自身の判定（許可外の本番変更・承認の拒否・想定外の確認）を
// 優先し、次に外側の例外から順にたどって最初に分類できたもの 1 つだけ。
export const classifyFailure = (
	error: unknown,
	host: SilentDecisionIoHost,
): FailureCode => failureCandidates(error, host)[0]

const failureCandidates = (
	error: unknown,
	host: SilentDecisionIoHost,
): FailureCode[] => {
	const codes: FailureCode[] = []
	const add = (code: FailureCode | undefined) => {
		if (code !== undefined && !codes.includes(code)) {
			codes.push(code)
		}
	}
	if (host.disallowedProductionChange) {
		add('disallowed-production-change')
	}
	if (host.securityApprovalRequired) {
		add('security-approval-required')
	}
	if (host.unexpectedPrompt) {
		add('unexpected-prompt')
	}
	let current: unknown = error
	for (let depth = 0; depth < 8 && current !== null && typeof current === 'object'; depth++) {
		if (ToolkitError.isAbortError(current) && codes.length === 0) {
			add('prompt-declined')
		}
		if (ToolkitError.isAuthenticationError(current)) {
			add('authentication-failed')
		}
		if (ToolkitError.isAssemblyError(current)) {
			add('synth-failed')
		}
		if (ToolkitError.isBootstrapError(current)) {
			add('bootstrap-required')
		}
		if (ToolkitError.isDeploymentError(current)) {
			add('stack-deployment-failed')
		}
		const name = (current as { name?: unknown }).name
		if (typeof name === 'string' && Object.prototype.hasOwnProperty.call(FAILURE_BY_ERROR_NAME, name)) {
			add(FAILURE_BY_ERROR_NAME[name])
		}
		current = (current as { cause?: unknown }).cause
	}
	if (codes.length === 0) {
		add('unclassified')
	}
	return codes
}

export const stackSelector = (stackName: string): StackSelector => ({
	strategy: StackSelectionStrategy.PATTERN_MUST_MATCH_SINGLE,
	patterns: [stackName],
	// --exclusively と同じく、依存スタックや GitHub OIDC 信頼スタックを巻き込まない。
	expand: ExpandStackSelection.NONE,
})

// toolkit-lib の DiffMethod.ChangeSet は deploy の StackParameters.withExisting と異なり、
// 未指定パラメータを前回値（UsePreviousValue）ではなくテンプレート既定値で評価する。
// そのため AlarmEmail などの既存パラメータ値をデプロイ済みスタックから引き継ぎ、diff と deploy で
// 実効パラメータ値を一致させる。
export const diffParameters = (
	target: GitHubDeployTarget,
	deployedParameters?: Readonly<Record<string, string>>,
): Record<string, string> => ({
	...(deployedParameters ?? {}),
	...target.parameters,
})

// 変更セットを作れないときにテンプレート比較へ切り替えない（既定では切り替わる）。
export const changeSetDiffMethod = (
	target: GitHubDeployTarget,
	deployedParameters?: Readonly<Record<string, string>>,
): DiffMethod =>
	DiffMethod.ChangeSet({
		fallbackToTemplate: false,
		parameters: diffParameters(target, deployedParameters),
	})

export type ToolkitLike = Pick<Toolkit, 'diff' | 'deploy'>

// DEV の既定名との衝突を避け、本番ではさらにこの名前を含む変更セット ARN を検証する。
export const deployChangeSetName = (env: NodeJS.ProcessEnv): string => {
	const runId = env.GITHUB_RUN_ID ?? ''
	const attempt = env.GITHUB_RUN_ATTEMPT ?? ''
	if (!/^[1-9][0-9]{0,19}$/.test(runId) || !/^[1-9][0-9]{0,4}$/.test(attempt)) {
		throw new ToolkitError('InvalidRunIdentity', 'invalid run identity')
	}
	// CloudFormation の変更セット名: 英字で始まり、英数字とハイフンだけ、128 文字以内。
	return `gha-${runId}-${attempt}`
}

export const execute = async (
	toolkit: ToolkitLike,
	host: SilentDecisionIoHost,
	cx: ICloudAssemblySource,
	config: GitHubDeployTargets,
	target: GitHubDeployTarget,
	mode: Mode,
	changeSetName: string,
	diffMethod: DiffMethod = changeSetDiffMethod(target),
	productionCfnClient?: ProductionCfnClient,
	verifyExecutionRole?: () => void,
): Promise<string[]> => {
	const stacks = stackSelector(config.stackName)
	const production = !isDevelopmentTarget(config, target)
	const requireExecutionRole = (): void => {
		if (verifyExecutionRole === undefined) {
			throw new ToolkitError('ExecutionRoleUnverified', 'missing execution role verification')
		}
		verifyExecutionRole()
	}
	let diffLines: string[] = []
	// deploy で確認が求められたら、変更セットに変更があった。確認なしで成功しても、何も変えなかったとは
	// 確定できない。toolkit-lib（1.46.2）は変更セットが空かどうかを判定する前に削除保護（termination
	// protection）を更新し、アセットも公開する。それを示す構造化された通知はなく（debug の文字列だけ）、
	// 空の変更セットとして noOp を返す。そのため deploy では NO_CHANGES を出さない。
	const deployChanges = (succeeded: boolean): string[] => [
		...(host.deployConfirmationRequested
			? ['CHANGES_PRESENT']
			: succeeded
				? ['CHANGES UNKNOWN']
				: []),
		...(host.securityChangesSeen ? ['SECURITY_CHANGES'] : []),
	]
	try {
		if (mode === 'diff') {
			const diffs = await toolkit.diff(cx, { stacks, method: diffMethod })
			diffLines = classifyDiff(host.diffReports, diffs, config.stackName)
			// 差分の結果は残したまま、deploy が途中で権限不足になる状態を失敗として伝える。
			if (production) requireExecutionRole()
			return [...diffLines, 'RESULT ok']
		}
		if (production) {
			const templates = host.productionTemplates
			if (
				productionCfnClient === undefined ||
				templates === undefined ||
				templates.deployedParameters === undefined
			) {
				throw new ToolkitError(
					'DisallowedProductionChange',
					'missing production verification context',
				)
			}
			requireExecutionRole()
			// 管理者ロール等で過去に作成された gha-* 変更セットが残っていないように、作成前に一掃する。
			await productionCfnClient.purgeExistingGhaChangeSets()
		}
		await toolkit.deploy(cx, {
			stacks,
			deploymentMethod: { method: 'change-set', changeSetName, ...(production && { execute: false }) },
			// 渡さないパラメータ（AlarmEmail）は CloudFormation の前回値を使う。
			parameters: StackParameters.withExisting(target.parameters),
		})
		if (production) {
			const prepared = host.preparedChangeSet(target, config.stackName, changeSetName)
			if (prepared !== undefined) {
				const templates = host.productionTemplates!
				const client = productionCfnClient!
				try {
					// S3 経由で CloudFormation が実際に受け取った変更セット自身の Original テンプレートを
					// 合成結果と照合し（dailybatchsfn40EFB89E の既知日本語→'?' のみ許容）、
					// さらに変更セットの実パラメータもデプロイ済みスタック・正本と照合する。
					const changeSetTemplate = await client.getChangeSetTemplate(prepared.id)
					assertProductionTemplateStructure(changeSetTemplate)
					if (!matchesSynthesizedProductionTemplate(changeSetTemplate, templates.synthesized)) {
						throw new ToolkitError(
							'DisallowedProductionChange',
							'change set template does not match synthesized template',
						)
					}
					// NOTE: 内容の検査には prepared.changeSet を使わない。Toolkit は IncludePropertyValues 付きの応答を
					// 合成するが、その応答は実際には変わらないリソースも変更として含むことがある。
					// プロパティ値なしで読み直した標準の一覧（全件）を正とする。
					const changeSet = await client.describeChangeSet(prepared.id)
					assertDescribesPreparedChangeSet(changeSet, prepared)
					validateProductionChangeSetParameters(
						changeSet,
						target,
						templates.deployedParameters!,
						templates.synthesized,
					)
					validateProductionChangeSet(changeSet, host.productionTemplateDiff)
				} catch (validationError) {
					try {
						await client.deleteChangeSet(prepared.id)
					} catch {
						// 拒否済み変更セットの削除失敗で元の DisallowedProductionChange を握りつぶさない。
					}
					throw validationError
				}
				await toolkit.deploy(cx, {
					stacks,
					deploymentMethod: { method: 'execute-change-set', changeSetName: prepared.id },
				})
			}
		}
		return [...deployChanges(true), 'RESULT ok']
	} catch (error) {
		return [
			...(mode === 'deploy' ? deployChanges(false) : diffLines),
			`FAILURE ${classifyFailure(error, host)}`,
			'RESULT failed',
		]
	}
}

// セキュリティ変更の承認は、diff で確認したコミットと実行中のコミットが一致するときだけ有効にする。
// 呼び出し側でも認証前に同じ検査をしており、ここでは不一致なら承認しない側に倒す。
const approvedCommit = (env: NodeJS.ProcessEnv): boolean => {
	const approved = env.AWS_CDK_APPROVED_SHA ?? ''
	return (
		env.AWS_CDK_MODE === 'deploy' &&
		/^[0-9a-f]{40}$/.test(approved) &&
		approved === env.GITHUB_SHA
	)
}

export const securityApproval = (env: NodeJS.ProcessEnv): boolean =>
	env.AWS_CDK_APPROVE_SECURITY_CHANGES === 'true' && approvedCommit(env)

const CHANGE_STATES = ['NO_CHANGES', 'CHANGES_PRESENT', 'CHANGES UNKNOWN']

// 公開する行の組み合わせの規則（.github/scripts/aws_cdk_deploy.py の publishable と同じ）。
// - すべて許可した行で、重複しない。最後の行だけが RESULT。
// - FAILURE は最大 1 つ。FAILURE があれば RESULT failed、なければ RESULT ok。
// - 変更の状態（NO_CHANGES / CHANGES_PRESENT / CHANGES UNKNOWN）は、成功したときはちょうど 1 つ、失敗したときは 1 つまで。
// - SECURITY_CHANGES は CHANGES_PRESENT か CHANGES UNKNOWN と一緒のときだけ。
export const isPublishableSummary = (lines: readonly string[]): boolean => {
	const last = lines[lines.length - 1]
	const failures = lines.filter((line) => line.startsWith('FAILURE '))
	const states = lines.filter((line) => CHANGE_STATES.includes(line))
	return (
		lines.length > 0 &&
		lines.every((line) => PUBLISHED_LINES.includes(line)) &&
		new Set(lines).size === lines.length &&
		lines.slice(0, -1).every((line) => !line.startsWith('RESULT ')) &&
		failures.length <= 1 &&
		last === (failures.length === 0 ? 'RESULT ok' : 'RESULT failed') &&
		(failures.length === 0 ? states.length === 1 : states.length <= 1) &&
		(!lines.includes('SECURITY_CHANGES') ||
			lines.includes('CHANGES_PRESENT') ||
			lines.includes('CHANGES UNKNOWN'))
	)
}

export const assertPublishable = (lines: readonly string[]): void => {
	if (!isPublishableSummary(lines)) {
		throw new Error('summary-not-allowlisted')
	}
}

export type RunnerArgs = {
	config: GitHubDeployTargets
	targetName: string
	mode: Mode
	resultFile: string
	outdir: string
	appDirectory: string
}

export const runFromEnvironment = async (
	args: RunnerArgs,
	env: NodeJS.ProcessEnv,
): Promise<number> => {
	const target = args.config.targets[args.targetName]
	let lines: string[]
	const production = target !== undefined && !isDevelopmentTarget(args.config, target)
	const productionDeploy = production && args.mode === 'deploy'
	if (
		target === undefined ||
		(productionDeploy && !approvedCommit(env)) ||
		(production && env.AWS_CDK_APPROVE_SECURITY_CHANGES === 'true')
	) {
		lines = ['FAILURE unclassified', 'RESULT failed']
	} else {
		let host = new SilentDecisionIoHost(production ? false : securityApproval(env))
		try {
			// 合成や認証より前に、実行ごとの変更セット名を確定する。
			const changeSetName = deployChangeSetName(env)
			const productionCfnClient = productionDeploy
				? createAwsCliProductionCfnClient(args.config, target, env.GITHUB_RUN_ID ?? '0')
				: undefined
			const cdkJson = JSON.parse(
				fs.readFileSync(path.join(args.appDirectory, 'cdk.json'), 'utf8'),
			) as { app: string; context?: Record<string, unknown> }
			const bootstrapQualifier = resolveBootstrapQualifier(cdkJson.context)
			const createToolkit = (ioHost: SilentDecisionIoHost) =>
				new Toolkit({
					ioHost,
					emojis: false,
					color: false,
					// `--region` と同じく、正本のリージョンを既定にする。
					sdkConfig: {
						baseCredentials: BaseCredentials.awsCliCompatible({
							defaultRegion: target.region,
						}),
					},
				})
			const synthToolkit = createToolkit(host)
			const cx = await synthToolkit.fromCdkApp(cdkJson.app, {
				workingDirectory: args.appDirectory,
				outdir: args.outdir,
				lookups: false,
				env: production ? { CDK_GITHUB_PRODUCTION_MODE: args.mode } : {},
			})
			// 本番の作成・実行で同じ合成結果を使い、Transform / Fn::Transform やネストスタックがないことも確かめる。
			// NOTE: Toolkit.synth() は使わない。表示のためにキャッシュ中のテンプレートから Rules.CheckBootstrapVersion を
			// 取り除くため、CloudFormation へ送るテンプレートと異なるものを比較・確認に使うことになる。
			await using assembly = production ? new CachedCloudAssembly(await cx.produce()) : undefined
			const synthesizedTemplate = assembly?.cloudAssembly.getStackByName(args.config.stackName).template
			let activeToolkit = synthToolkit
			if (productionCfnClient !== undefined) {
				assertProductionTemplateStructure(synthesizedTemplate)
				const [deployedTemplate, deployedParameters] = await Promise.all([
					productionCfnClient.getDeployedTemplate(),
					productionCfnClient.getDeployedParameters(),
				])
				host = new SilentDecisionIoHost(false, {
					stackName: args.config.stackName,
					target,
					templates: {
						deployed: deployedTemplate,
						synthesized: synthesizedTemplate as Record<string, unknown>,
						deployedParameters,
					},
					bootstrapQualifier,
				})
				activeToolkit = createToolkit(host)
			}
			let deployedDiffParameters: Record<string, string> | undefined
			if (args.mode === 'diff') {
				const diffReadRoleArn = production
					? productionRoles(target).diffStack
					: `arn:aws:iam::${target.account}:role/cdk-${bootstrapQualifier}-deploy-role-${target.account}-${target.region}`
				try {
					deployedDiffParameters = readDeployedStackParameters(
						args.config,
						target,
						diffReadRoleArn,
						env.GITHUB_RUN_ID ?? '0',
					)
				} catch (error) {
					// 本番 diff では既存パラメータ（AlarmEmail 等）の引き継ぎ失敗を黙殺せず停止する。
					if (production) {
						throw error
					}
				}
			}
			lines = await execute(
				activeToolkit,
				host,
				assembly ?? cx,
				args.config,
				target,
				args.mode,
				changeSetName,
				changeSetDiffMethod(target, deployedDiffParameters),
				productionCfnClient,
				production
					? () =>
							verifyProductionExecutionRole(
								args.config,
								target,
								productionRoles(target)[args.mode === 'diff' ? 'diffStack' : 'stack'],
								env.GITHUB_RUN_ID ?? '0',
								synthesizedTemplate,
								bootstrapQualifier,
							)
					: undefined,
			)
		} catch (error) {
			lines = [`FAILURE ${classifyFailure(error, host)}`, 'RESULT failed']
		}
	}
	assertPublishable(lines)
	fs.writeFileSync(args.resultFile, `${lines.join('\n')}\n`, { mode: 0o600 })
	return lines[lines.length - 1] === 'RESULT ok' ? 0 : 1
}
