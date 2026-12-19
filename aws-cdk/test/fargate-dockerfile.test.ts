import * as fs from 'node:fs'
import * as path from 'node:path'

// 日次バッチのイメージ（linux/arm64）は amd64 のランナーでエミュレーションなしに作る。
// そのため Dockerfile.fargate は次の形を保つ:
// - RUN を含むステージはすべてビルドするホスト側（--platform=$BUILDPLATFORM）で動く
// - 最後のステージ（実行イメージ）には RUN がない
// - Go の GOARCH はビルドの対象（TARGETARCH）から決まり、固定値や上書きできる ARG にしない
// - GOARCH を決める前に ARG TARGETARCH を宣言し、ビルドの RUN で arm64 以外を拒む
// - 最後のステージはビルドの対象（linux/arm64）のまま（--platform=$BUILDPLATFORM にしない）
// どれかが崩れると、deploy ジョブでイメージのビルドが失敗するか、別アーキテクチャのバイナリが入る。
const DOCKERFILE_FARGATE = path.resolve(__dirname, '../../system/Dockerfile.fargate')

type Instruction = { keyword: string; args: string }
type Stage = { from: string; instructions: Instruction[] }

const parseStages = (content: string): Stage[] => {
	const logical: string[] = []
	let pending = ''
	for (const raw of content.split(/\r?\n/)) {
		const line = raw.trim()
		if (pending === '' && (line === '' || line.startsWith('#'))) continue
		if (line.endsWith('\\')) {
			pending += `${line.slice(0, -1)} `
			continue
		}
		logical.push(pending + line)
		pending = ''
	}
	if (pending !== '') logical.push(pending)

	const stages: Stage[] = []
	for (const line of logical) {
		const match = line.match(/^(\S+)\s*(.*)$/)
		if (!match) continue
		const keyword = match[1].toUpperCase()
		const args = match[2]
		if (keyword === 'FROM') {
			stages.push({ from: args, instructions: [] })
			continue
		}
		if (stages.length === 0) continue
		stages[stages.length - 1].instructions.push({ keyword, args })
	}
	return stages
}

const BUILD_PLATFORM = /(^|\s)--platform=(\$BUILDPLATFORM|\$\{BUILDPLATFORM\})(\s|$)/
const GOARCH_FROM_TARGET = /(^|\s)GOARCH=(\$TARGETARCH|\$\{TARGETARCH\})(\s|$)/

const crossCompileViolations = (content: string): string[] => {
	const stages = parseStages(content)
	if (stages.length < 2) return ['ビルドと実行のステージが分かれていない']
	const violations: string[] = []
	stages.forEach((stage, index) => {
		const hasRun = stage.instructions.some((instruction) => instruction.keyword === 'RUN')
		if (index === stages.length - 1) {
			if (hasRun) violations.push('最後のステージに RUN がある')
			if (BUILD_PLATFORM.test(stage.from)) violations.push('最後のステージが --platform=$BUILDPLATFORM になっている')
			return
		}
		if (hasRun && !BUILD_PLATFORM.test(stage.from)) {
			violations.push(`RUN を含むステージ ${index + 1} が --platform=$BUILDPLATFORM でない`)
		}
	})

	const goarchStages = stages.filter((stage) =>
		stage.instructions.some((instruction) => /(^|\s)GOARCH=/.test(instruction.args)))
	if (goarchStages.length === 0) violations.push('GOARCH を設定していない')
	for (const stage of goarchStages) {
		for (const instruction of stage.instructions) {
			if (instruction.keyword === 'ARG' && /^GOARCH(=|$)/.test(instruction.args)) {
				violations.push('GOARCH を ARG にしている（ビルド引数で上書きできる）')
				continue
			}
			if (/(^|\s)GOARCH=/.test(instruction.args) && !GOARCH_FROM_TARGET.test(instruction.args)) {
				violations.push(`GOARCH が TARGETARCH から決まっていない: ${instruction.keyword} ${instruction.args}`)
			}
		}
		const targetIndex = stage.instructions.findIndex((instruction) =>
			instruction.keyword === 'ARG' && instruction.args.trim() === 'TARGETARCH')
		const goarchIndex = stage.instructions.findIndex((instruction) =>
			instruction.keyword !== 'ARG' && /(^|\s)GOARCH=/.test(instruction.args))
		if (targetIndex < 0) {
			violations.push('GOARCH を使うステージで ARG TARGETARCH を（既定値なしで）宣言していない')
		} else if (goarchIndex >= 0 && targetIndex > goarchIndex) {
			violations.push('ARG TARGETARCH の宣言が GOARCH を決める行より後ろにある')
		}
		const rejectsNonArm64 = stage.instructions.some((instruction) =>
			instruction.keyword === 'RUN' && /test "\$GOARCH" = arm64 &&/.test(instruction.args))
		if (!rejectsNonArm64) violations.push('ビルドの RUN で GOARCH が arm64 であることを確かめていない')
	}
	return violations
}

describe('Dockerfile.fargate cross-compiles the arm64 batch image without emulation', () => {
	test('the checked-in Dockerfile keeps the cross-compile shape', () => {
		expect(crossCompileViolations(fs.readFileSync(DOCKERFILE_FARGATE, 'utf-8'))).toEqual([])
	})

	test('the checker rejects a build stage that runs on the target platform', () => {
		const emulated = [
			'FROM golang:1@sha256:0 AS build',
			'ARG TARGETARCH',
			'ENV GOARCH=${TARGETARCH}',
			'RUN test "$GOARCH" = arm64 && go build -o /out/batch ./cmd/batch',
			'FROM distroless@sha256:1',
			'COPY --from=build /out/batch /app/batch',
		].join('\n')
		expect(crossCompileViolations(emulated)).toEqual(['RUN を含むステージ 1 が --platform=$BUILDPLATFORM でない'])
	})

	test('the checker rejects RUN in the final stage', () => {
		const runInFinal = [
			'FROM --platform=$BUILDPLATFORM golang:1@sha256:0 AS build',
			'ARG TARGETARCH',
			'ENV GOARCH=${TARGETARCH}',
			'RUN test "$GOARCH" = arm64 && go build -o /out/batch ./cmd/batch',
			'FROM distroless@sha256:1',
			'COPY --from=build /out/batch /app/batch',
			'RUN \\',
			'  chmod +x /app/batch',
		].join('\n')
		expect(crossCompileViolations(runInFinal)).toEqual(['最後のステージに RUN がある'])
	})

	test('the checker rejects a fixed or overridable GOARCH', () => {
		const fixed = [
			'FROM --platform=$BUILDPLATFORM golang:1@sha256:0 AS build',
			'ARG GOARCH=arm64',
			'ENV CGO_ENABLED=0 GOARCH=${GOARCH}',
			'RUN test "$GOARCH" = arm64 && go build -o /out/batch ./cmd/batch',
			'FROM distroless@sha256:1',
			'COPY --from=build /out/batch /app/batch',
		].join('\n')
		expect(crossCompileViolations(fixed)).toEqual([
			'GOARCH を ARG にしている（ビルド引数で上書きできる）',
			'GOARCH が TARGETARCH から決まっていない: ENV CGO_ENABLED=0 GOARCH=${GOARCH}',
			'GOARCH を使うステージで ARG TARGETARCH を（既定値なしで）宣言していない',
		])
	})

	test('the checker rejects a final stage moved to the build platform', () => {
		const hostFinal = [
			'FROM --platform=$BUILDPLATFORM golang:1@sha256:0 AS build',
			'ARG TARGETARCH',
			'ENV GOARCH=${TARGETARCH}',
			'RUN test "$GOARCH" = arm64 && go build -o /out/batch ./cmd/batch',
			'FROM --platform=$BUILDPLATFORM distroless@sha256:1',
			'COPY --from=build /out/batch /app/batch',
		].join('\n')
		expect(crossCompileViolations(hostFinal)).toEqual(['最後のステージが --platform=$BUILDPLATFORM になっている'])
	})

	test('the checker rejects TARGETARCH declared after GOARCH and a missing arm64 guard', () => {
		const lateTarget = [
			'FROM --platform=$BUILDPLATFORM golang:1@sha256:0 AS build',
			'ENV GOARCH=${TARGETARCH}',
			'ARG TARGETARCH',
			'RUN go build -o /out/batch ./cmd/batch',
			'FROM distroless@sha256:1',
			'COPY --from=build /out/batch /app/batch',
		].join('\n')
		expect(crossCompileViolations(lateTarget)).toEqual([
			'ARG TARGETARCH の宣言が GOARCH を決める行より後ろにある',
			'ビルドの RUN で GOARCH が arm64 であることを確かめていない',
		])
	})
})
