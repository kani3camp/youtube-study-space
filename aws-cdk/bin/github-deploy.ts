import * as path from 'node:path'
import { runFromEnvironment } from '../lib/github-deploy-runner'
import { loadGitHubDeployTargets } from '../lib/github-deploy-targets'

// .github/scripts/aws_cdk_deploy.py から、stdout / stderr を捨てて起動する。
// 使い方: github-deploy <target> <diff|deploy> <result-file> <outdir>
const [targetName, mode, resultFile, outdir] = process.argv.slice(2)

if (
	process.argv.length !== 6 ||
	(mode !== 'diff' && mode !== 'deploy') ||
	!path.isAbsolute(resultFile) ||
	!path.isAbsolute(outdir)
) {
	process.exitCode = 2
} else {
	runFromEnvironment(
		{
			config: loadGitHubDeployTargets(),
			targetName,
			mode,
			resultFile,
			outdir,
			appDirectory: path.resolve(__dirname, '..'),
		},
		process.env,
	).then(
		(code) => {
			process.exitCode = code
		},
		() => {
			// 結果ファイルを書けなかった。呼び出し側は結果がないことを失敗として扱う。
			process.exitCode = 1
		},
	)
}
