# AGENTS.md

This file is the repository-wide operating contract for coding agents. Tool-specific instruction files must defer to this file and contain only tool-specific additions. Keep product/user documentation in the relevant README or docs.

## Communication and Safety

- ユーザーへの説明、PRでのやり取り、プロジェクトのドキュメントは、別の指定がない限り日本語で記述する。
- External mutations require user authorization. The standing authorization under **Merge boundary** covers only PR merges within the assigned scope. It grants no authority for other external operations. A direct request to create/edit/push a branch, commit, pull request, deploy, or other external state counts as authorization for the requested scope; do not ask again for the same operation. Obtain new authorization before expanding beyond that scope or performing a materially different destructive/production operation.
- Do not expose, log, copy, or move credentials/secrets into client-readable locations.
- Preserve important `NOTE` comments.

## Start Every Task

1. Read `README.md`, this file, and only the task-relevant package/docs files.
2. Start normal development work from the latest `dev` on a **fresh branch for that PR**. Never reuse the head branch of a merged or closed PR for new work.
3. If the work fits one PR, target `dev`, not `main`, unless the user explicitly requests another base. Set the base explicitly when creating the PR.
4. If the work intentionally spans multiple PRs, create a dedicated integration branch first and target each PR at that branch (or stack them on predecessors inside that dedicated branch). Name the integration branch and any stacked predecessor branches under `integration/`. Document the stack, its order, and the base relationship in every affected PR. Do not use `dev` as the merge target for the intermediate PRs, and do not create a chain whose final integration depends on merging them directly into `dev`.
5. Before substantial implementation, establish a task contract in working notes:
   - **Goal**: observable outcome.
   - **Invariants**: behavior/data/security/UX that must stay true.
   - **Non-goals**: nearby work intentionally excluded.
   - **Acceptance criteria**: externally observable completion conditions.
   - **Verification**: deterministic checks proving those conditions.
6. Resolve ambiguity from current code, tests, docs, and existing contracts first. Ask for user judgment only when materially different product semantics remain possible.

## Documentation and Comment Lifecycle

- Git管理するドキュメントとコードコメントは、実装後も保守する現行仕様・不変条件・罠・設計理由（Why）・開発手順・運用/復旧手順など、恒久的に参照するものに限定する。
- 個別の変更タスクの実装計画、調査メモ、進捗、作業チェックリスト、実行/検証記録、レビュー専用コメントはGitHub IssueまたはPRで管理する。計画だけのMarkdownや一時的な作業記録、PR作成時点の文脈に依存する一人称表現をリポジトリへ追加しない。
- コードコメントは「修正前は〜だった」のような変更履歴の語りではなく、現行コードの不変条件や設計意図を記述する。
- 段階移行や互換期間など、やむを得ず一時的な記述や暫定対応をコミットする場合は、削除条件（何が完了したら消すか）を明記し、条件達成時に必ず削除する。
- 実装PRでは、確定した仕様・設計判断・再利用する手順を既存の正本へ反映する。個々の実行結果や未完了事項はIssue/PRへ残し、必要なら恒久ドキュメントから参照する。未実装の計画を現行仕様として記載しない。
- タスク契約などのローカル作業メモは追跡対象にしない。既存文書の整理では、現在も必要な仕様・手順・設計根拠を失わないよう確認し、一括削除しない。

## Canonical Sources

Do not hard-code volatile versions or duplicate package metadata in agent guidance.

- Node.js version: root `.node-version` / `.nvmrc` and each package's `engines`.
- pnpm version: each package's `packageManager`.
- Go version/dependencies: `system/go.mod` and tool-specific `go.mod` files.
- CI behavior and path routing: `.github/workflows/` and `.github/scripts/detect-ci-paths.sh`.
- Firestore rules/configuration: `firebase/`.
- User-facing commands and behavior: implementation/tests plus the maintained docs site.

Major areas:

- `system/`: Go backend, repository/application logic, batch/Lambda entrypoints. See [`system/AI_COLLABORATION_GUIDE.md`](system/AI_COLLABORATION_GUIDE.md) for package-specific details.
- `youtube-monitor/`: Next.js livestream UI. **It currently also participates in max-seat control**, so layout changes are not always display-only.
- `mypage/`: React/TypeScript/Vite frontend for MyPage (`mypage/README.md`, `docs/mypage/README.md`).
- `firebase/`: Firestore rules and emulator configuration.
- `aws-cdk/`: AWS infrastructure.
- `infra/`: Terraform infrastructure for GCP (`infra/gcp/`), MyPage Cloud Run/API platform (`infra/mypage-platform/`), and MyPage OAuth TTL (`infra/mypage-oauth-ttl/`).
- `docs-site/`: Docusaurus documentation.
- `tools/`: standalone operational/development tools.

Prefer the closest package README/config and the closest nested `AGENTS.md` if one is added later.

## Task-specific Contracts

Read these before changing the corresponding behavior:

| Change area | Required reference | Why |
| --- | --- | --- |
| Seat state/allocation semantics | [`formal-spec/README.md`](formal-spec/README.md), [`formal-spec/fsl/README.md`](formal-spec/fsl/README.md) | Distinguishes executable/linked specifications from specifications that are not yet connected to implementation tests. Never weaken a specification just to make CI pass. |
| Firestore repository/application semantics | [`firebase/README.md`](firebase/README.md) | Distinguishes normal Go tests, Firestore Emulator integration tests, and client security-rule behavior. |
| Data storage, forwarding, retention, or deletion | [`docs/privacy/`](docs/privacy/) | Privacy runbooks define retained vs retired data paths and migration constraints. |
| Monitor layout (including room/seat layout behavior) or room definitions | [`youtube-monitor/README.md`](youtube-monitor/README.md), [`docs/development/architecture.md`](docs/development/architecture.md) | The monitor computes desired seat counts and may send control requests. |
| MyPage frontend, API, or release config | マイページの意思決定の照合（下記）、[`docs/mypage/README.md`](docs/mypage/README.md), [`docs/mypage/release/README.md`](docs/mypage/release/README.md) | Distinguishes product decisions, implemented behavior, credentialless release-config checks, and live-environment E2E/release gates. Local checks do not prove live readiness or release approval. |
| AWS CDK / OIDC deploy path | [`aws-cdk/README.md`](aws-cdk/README.md), [`docs/development/ci-cd-workflows.md`](docs/development/ci-cd-workflows.md) | Defines OIDC trust conditions, production least-privilege execution role and `diff`/`deploy` separation, pre-execution change-set inspection, and `deploy-path` guard boundaries. |
| GCP / MyPage Terraform & authenticated workflows | [`infra/gcp/README.md`](infra/gcp/README.md), [`infra/mypage-platform/README.md`](infra/mypage-platform/README.md), [`infra/gcp/docs/terraform-authentication-boundary.md`](infra/gcp/docs/terraform-authentication-boundary.md) | Separates credentialless local/CI validation from owner-authenticated normal/protected Plan/Apply boundaries, isolated per-environment States, Environment/OIDC trust, protected destructive changes, and non-secret input rules. |
| Promotional/SNS/thumbnail design | [`docs/design/DESIGN.md`](docs/design/DESIGN.md) | Brand/production guidance only; it is not the livestream UI implementation specification. |
| GitHub PR review handling | Canonical source per area: [`formal-spec/`](formal-spec/) for seat state/allocation; Notion via Notion MCP search/fetch for Notion-designed areas (e.g. mypage); GitHub for implementation/test/deploy state | Check the area's canonical source before judging review threads; escalate diffs that stay undecidable after cross-checking spec against implementation evidence. If Notion MCP is unavailable, keep reviewing what GitHub evidence can decide and hold only Notion-dependent judgments, naming the reference and why it is unconfirmed. |

### マイページの意思決定の照合

1. マイページの調査・設計・仕様提案・実装・レビューに着手する前と、オーナーに改めて判断を求める前に、Notion MCP で「マイページ｜意思決定索引」を検索し、対象の判断を探す。該当する仕様書・決定記録の節を原文で読み、決定日、現行の状態、後続の変更や補足、採用しなかった案とその理由、受容したリスク、再検討条件を確かめる。検索の抜粋や他のエージェントの報告は参照先を探す手がかりに使う。索引と正本に差があれば正本を優先する。
2. 索引に該当項目がない、または索引を参照できない場合は、「マイページ｜構想・事業設計」の Current Canon マップや対象テーマから正本を直接探す。それでも照合できない場合や正本同士の矛盾が解消しない場合は、参照先と確認できなかった理由を示し、その情報に依存する判断だけを保留する。未登録・参照不能を未決定と扱わず、実装・テスト・配備の状態は GitHub の証拠で確認する。
3. 判断を伴う作業の依頼・報告とオーナーへの判断依頼には、既存の判断（状態、決定日、出典と該当節）、今回確認した事実、前回判断時との具体的な差、再判断の要否を含める。現行の判断に従い、既知の懸念だけで採用済みの判断を問い直したり、見送った案を再提案したりしない。再検討を求めるときは、判断に影響する新事実や再検討条件が成立した根拠を示す。設計上のリスク受容、規約適合の確認、公開承認はそれぞれ個別の根拠で確認する。
4. 新たな判断が確定したら、認められた書き込み範囲で、決定日・状態・理由・見送った案・受容したリスク・再検討条件を該当の正本に記録し、索引の参照先と状態を更新する。書き込み権限がなければ、更新先と記録内容を権限のある担当に共有する。公開リポジトリへのコミットや公開の Issue・PR には、非公開の Notion URL・判断の内容・個人情報・一時的な内部経緯を載せず、公開可能な根拠だけを記載する。

## Quality Ownership

Generation may be probabilistic; acceptance must be deterministic whenever practical.

When implementation or review reveals a repeatable failure mode, fix the instance and, as part of completing that fix, choose the cheapest reliable prevention layer:

1. regression/integration/contract test for observable behavior;
2. security rule, schema, or data constraint for access/data invariants;
3. formatter/linter/static analysis for mechanical rules;
4. CI/path-routing check for workflow invariants;
5. `AGENTS.md` for agent decisions that cannot be encoded reliably elsewhere;
6. architecture boundary when the invalid state should be impossible by construction.

Do not rely on self-review alone for a repeatable problem that a machine can reject. Avoid tests coupled to implementation trivia; prefer one named externally observable contract per test and semantic assertions over weak existence/truthiness checks.

## Validation by Area

Run the smallest set that fully covers the changed contract, then let GitHub Actions remain the final repository gate.

### Go backend (`system/`)

```sh
cd system
go test -shuffle=on ./...
golangci-lint run --timeout=5m --config=.golangci.yml
I18N_BASELINE=ja go generate ./...
```

When changing i18n source, locales, or generation, regenerate the typed artifacts. After generation, verify there is no unintended generated diff. For Firestore repository/application behavior that depends on Emulator semantics, run the repository's emulator script when applicable **from the repository root**:

```sh
bash .github/scripts/run-firestore-integration-tests.sh
```

For transactional behavior, verify both commit and rollback/atomicity where failure can leave partial state.

`go run ./cmd/youtube-bot` is **not** a normal verification command. It connects to configured external services and can post notifications/chat responses and mutate state. Use it only when the requested verification explicitly includes an authorized real-environment smoke test, after confirming the target project.

### YouTube monitor (`youtube-monitor/`)

```sh
cd youtube-monitor
pnpm check
pnpm test
pnpm build:ci
```

Read `youtube-monitor/README.md` for the environment variables required by `pnpm build:ci` and the CI-safe dummy values. `pnpm build` and `pnpm start` are operational commands that also validate locally provisioned runtime image/audio assets. Keep room configurations and layouts sharing domain/data behavior unless the requirement is intentionally configuration-specific. When shared behavior changes, cover each affected layout and room configuration rather than assuming one rendering path represents all of them.

### MyPage frontend (`mypage/`)

```sh
cd mypage
pnpm check
pnpm typecheck
pnpm test
pnpm build
```

For credentialless release public-config manifest validation, run from the repository root:

```sh
node mypage/scripts/check-release-config.mjs --file docs/mypage/release/public-config.example.json
```

See [`mypage/README.md`](mypage/README.md) and [`docs/mypage/release/README.md`](docs/mypage/release/README.md) for additional security, font, and Hosting checks.

### AWS CDK (`aws-cdk/`)

```sh
cd aws-cdk
pnpm test
pnpm cdk:synth
```

When changing the GitHub OIDC trust stack, production execution role, deploy runner, or related workflows, also run credentialless OIDC synth and the workflow/guard contract tests:

```sh
# In aws-cdk/
pnpm cdk:synth -c githubOidcTrust=true

# From repository root
python3 .github/scripts/test_ci_aws_cdk_deploy.py
python3 .github/scripts/test_ci_deploy_path_guard.py
```

The production execution role stack (`-c githubExecution=production`) reads live stack inventory via owner AWS credentials and is covered credentiallessly by `pnpm test` (`test/github-oidc-deploy.test.ts`, `test/github-deploy-runner.test.ts`). Do not deploy infrastructure unless the requested scope explicitly authorizes that deployment.

### Terraform infrastructure (`infra/`)

Run credentialless local checks from the repository root:

```sh
bash infra/mypage-platform/scripts/check-local.sh
bash infra/mypage-oauth-ttl/scripts/check-local.sh
```

For `infra/gcp/`, run the credentialless `fmt`/`init`/`validate` and Python contract test commands listed under「ローカル検証」in [`infra/gcp/README.md`](infra/gcp/README.md), and read `.github/ci-validation/validate.sh` for the static and native validation suites that CI runs.

Do not run authenticated `terraform apply` or mutate remote State unless explicitly authorized; normal Plan/Apply runs through the protected GitHub Actions workflow (`terraform.yml`).

### Documentation (`docs-site/` and repository docs)

Use the package scripts defined in `docs-site/package.json` for lint/typecheck/build. Inspect scripts before assuming whether a command writes files.

For repository-wide Markdown link and ephemeral-note guardrails, run from the repository root:

```sh
python3 .github/scripts/test_check_doc_references.py
python3 .github/scripts/check-doc-references.py
```

### CI and path routing

When changing `.github/workflows/**`, `.github/actions/**`, or CI path detection, test the routing contract as well as syntax:

```sh
bash .github/scripts/test-detect-ci-paths.sh
```

A new file/path that should trigger existing validation must be classified by CI. Do not let a new area silently bypass its deterministic checks.

## Implementation Rules That Matter Across the Repository

- Include useful context when returning external/dependency errors.
- Preserve error identity when callers depend on it, including errors returned from transaction callbacks. In Go, keep `errors.Is` working through wrappers.
- Use Firestore transactions where a business invariant spans multiple reads/writes or collections.
- Keep server-only configuration and credentials behind server authorization boundaries. A public client contract should expose only the minimum explicit fields it needs.
- Avoid unrelated refactors in a behavioral/security fix unless they are required to make the invariant enforceable.

## Pull Requests

- Choose the base branch, and structure work split across multiple PRs, as described in **Start Every Task** steps 3 and 4.
- **Merge boundary**:
  - **Standing authorization**: Within the scope of work assigned by the owner, agents may merge PRs under the three tiers below, subject to all common merge conditions. An explicit hold, refusal, or narrower instruction from the owner takes precedence, even after approval.
  - **Identity and owner approval**: Agents act on GitHub only through the AI machine account (a write collaborator with no ruleset bypass), never through the owner's account. **Owner approval** means an `APPROVED` GitHub review by the repository owner (`kani3camp`, matched by immutable user ID) whose `commit_id` equals the PR's current `head` SHA, with no later owner review that is not an approval. Reviews by the machine account or any other account never count as owner approval. Agents post reviews as `COMMENT` only (never `APPROVE` or `REQUEST_CHANGES`) and never dismiss reviews.
  - **Fail-closed classification**: Never rely on the `deploy-path` label alone (`Deploy Path Guard` warns on a path list and `Deploy Path Label` is a best-effort advisory job outside `CI Gate`). Always inspect the PR's actual diff content and both pre-rename and post-rename paths, whether or not `.github/CODEOWNERS` matches them. Whenever classification is ambiguous, treat the PR as the stricter tier; if even that cannot be determined, fail closed and leave merging to a human.
  - **Owner-only PRs (agents must never merge, even with owner approval)**:
    - PRs targeting `main` (production releases). The `main` ruleset's update restriction enforces this.
    - PRs whose `base` is a deploy-target branch: a branch where a merge (push) alone automatically starts a deploy, publish, or Apply. A branch from which deploys start only by manual dispatch (for example, development-environment deploys from `dev`) is not a deploy-target branch. If this cannot be determined for a branch, treat it as a deploy-target branch.
  - **Owner-approval PRs**: These categories apply to every base, including dedicated integration branches and stacked predecessor branches. `.github/CODEOWNERS` assigns their paths to the owner, and the `dev` and `integration branch` rulesets (`require_code_owner_review`) block the merge until the owner approves. A PR in which the pre-rename or post-rename path of any changed file matches a pattern in the base's `.github/CODEOWNERS` is an owner-approval PR regardless of the change's content. A change that falls into a category without matching a CODEOWNERS pattern still belongs to it; add the path to `.github/CODEOWNERS` in the same PR. An agent may merge such a PR only with owner approval in addition to every condition under **Conditionally agent-mergeable PRs**; chat cannot substitute for owner approval, and no further permission is needed once the owner approves the current head.
    - Deploy, infrastructure, CI/CD, production release/deployment config, and deployed image definition PRs (beyond `Deploy Path Guard` / `deploy-path` paths: `aws-cdk/`, `infra/`, `.github/workflows/`, `.github/actions/`, `.github/scripts/`, deployment scripts, release/deployment configs, repository-root Node.js/npm/pnpm configuration that packages inherit, and Dockerfiles including `system/Dockerfile.mypage-maintenance-operator`, `system/Dockerfile.mypage-api`, `system/Dockerfile.lambda`, `system/Dockerfile.fargate`).
    - PRs modifying any agent instructions, rules, or skill definitions (`AGENTS.md`, `.github/copilot-instructions.md`, `CLAUDE.md`, `.cursor/rules/`, `system/.cursor/rules/`, `.agents/`, etc.) or `.github/CODEOWNERS`.
    - PRs modifying authorization or security rules (`firebase/firestore.rules`, etc.).
    - PRs modifying privacy and deletion documents ([`docs/privacy/`](docs/privacy/) and the deletion documents listed in `.github/CODEOWNERS`) or the dedicated deletion implementations that `.github/CODEOWNERS` assigns to the owner (deletion intake, execution, intake authorization, and resurrection prevention). Retention and deletion processing inside ordinary writers (such as retention-period deletion in `system/core/workspaceapp/batch.go`) is outside this category; the independent review checks such changes against `docs/privacy/` and [`docs/mypage/support-delete-inventory.md`](docs/mypage/support-delete-inventory.md).
  - **Ordinary PRs**: If neither tier above applies, agents may merge without per-PR chat permission or GitHub approval. Classify routine dependency updates, including Dependabot PRs, by the same target and diff rules.
  - **Intermediate integration-branch PRs**: A PR whose `base` is a dedicated integration branch created under **Start Every Task** step 4, or a stacked predecessor branch inside that integration branch, is eligible on the same terms as a `dev`-targeted PR, judged against its own `base`, only when all of the following hold; otherwise fail closed.
    - The stack/base relationship is documented in the PR.
    - `base` is neither `dev` nor `main`, is not a deploy-target branch, and is not a branch that a workflow, GitHub Environment branch policy, or OIDC/WIF trust condition names individually as a deploy source (or matches with a branch pattern used to restrict deploys, such as `release/*`). Permissions that allow any non-`main` branch but still require the owner's own manual dispatch do not count. If this cannot be determined for a branch, fail closed.
    - `base`, including a stacked predecessor branch, is named under `integration/` so that the `integration branch` ruleset applies, and its `.github/CODEOWNERS` is identical to the one on `dev` immediately before merging.
    - Classify the PR by its entire `base...head` diff (including content brought in by sync merges from `dev` or a lower stacked branch). A sync PR that carries owner-approval paths, even if they are already on `dev`, is an owner-approval PR.
    - Also classify it by the planned merge result relative to the current `base` (for example, `git merge-tree --write-tree <base> <head>` followed by `git diff --name-status -M <base> <result-tree>`, checking both pre-rename and post-rename paths). This catches edits that reach an owner-approval path through a rename made on the `base` side, which `base...head` does not show. If the merge result cannot be computed or inspected, fail closed.
    - **Final integration PR**: The final PR from the integration branch into `dev` follows the same rules as any other `dev`-targeted PR. Classify it by its entire diff against `dev`, and require fresh CI and an independent review on its own `head` SHA, regardless of how the intermediate PRs were classified or merged.
    - **Base changes**: If a PR's `base` changes (for example, GitHub retargets it after a predecessor merges), earlier classification, CI, and review no longer count. Re-run them against the new `base`.
  - **Conditionally agent-mergeable PRs**: Ordinary PRs and owner-approval PRs targeting `dev` or an eligible integration/predecessor branch may be merged by an agent **only when all of the following hold immediately before merging**. Below, "the base" means the PR's `base`: `dev` for a `dev`-targeted PR, or the integration/predecessor branch for an intermediate integration-branch PR.
    1. **Scope and tier**: The PR is within the assigned scope, no owner instruction precludes merging, and the PR is either ordinary or has the required current owner approval. Owner-only PRs are always excluded.
    2. **PR target & head state**: `base` is `dev` or an eligible integration/predecessor branch, there are no merge conflicts, and the current PR `base` and `head` SHA are pinned for all checks below (any new push invalidates prior review and requires fresh review and re-verification).
    3. **CI pass criteria (PR CI Run bound to this PR, its current `base`, and current `head` SHA)**: On a passing `pull_request` CI Run corresponding to this PR, its current `base`, and the current PR `head` SHA (accounting for GitHub Actions' `pull_request` test merge commit), `CI Gate`, all required checks, and every selected check for the changed scope (excluding non-gating advisory jobs) have succeeded, with only expected out-of-scope `skipped` checks from path detection (per [`.github/scripts/check-ci-results.py`](.github/scripts/check-ci-results.py)). Non-gating advisory jobs such as `Deploy Path Label` are outside `CI Gate` (not counted in selected checks regardless of failure, cancellation, timeout, or skip) and do not substitute for diff-based classification.
    4. **Independent review & PR-wide clearance**: (a) An independent review (separate agent or separate session from implementation) has completed on the **current PR `head` SHA** (any subsequent push requires fresh review on the new `head` SHA), and (b) **across the entire PR** (including other reviewers and earlier review threads), there are zero unresolved `issue (blocking):`, `todo:`, or required `chore:` items (aligned with [`.github/copilot-instructions.md`](.github/copilot-instructions.md)).
    5. **Immediate, direct, SHA-pinned merge into the base only**: Merge only when the PR can be merged **immediately and directly into its base** with explicit `head` SHA verification (e.g., `gh pr merge --match-head-commit <SHA>`). `--match-head-commit` pins only the `head`; confirm the `base` separately immediately before merging. If merging would defer execution (such as GitHub auto-merge `--auto` or merge queue enrollment), or if the merge target cannot be guaranteed to remain that base at merge time, fail closed and leave merging to a human.
    6. **GitHub agrees without bypass**: GitHub shows the PR as mergeable for the machine account (`mergeStateStatus`, and `reviewDecision` when a review is required). Never use admin or bypass merges.
  - Creation, review, and updating remain allowed within authorized scope. Deploy, Terraform, and other credentialed workflows are dispatched by the owner; agents prepare the workflow, ref, and inputs and do not dispatch them. The only exceptions are the DEV-only entry points below.
    - **DEV AWS CDK**: While the owner keeps it enabled, agents may dispatch `deploy-aws-cdk-dev.yml` from `dev` through the AI machine account when a DEV deployment is within the assigned scope. Run `mode=diff` first, and run `mode=deploy` with `diff_sha` set to the commit whose diff was checked, only when `dev` still points to it. If the diff reports `SECURITY_CHANGES`, or the deploy stops with `security-approval-required`, do not work around it; hand it to the owner. Never use Re-run; dispatch again instead.
    - **DEV MyPage**: While the owner keeps them enabled, agents may dispatch `deploy-mypage-api-dev.yml` and `deploy-mypage-frontend-dev.yml` from `dev` through the AI machine account when a DEV deployment is within the assigned scope. When deploying both, deploy the API first and the frontend after it succeeds. Never use Re-run; if a run fails after it may have written, check its release record and the live state before dispatching again.
    - Everything else stays with the owner: production, `deploy-aws-cdk.yml` (including `approve_security_changes`), applying the trust stack or the MyPage DEV identities (`dev_dispatch_identity.py`), Terraform, the owner's MyPage deploy workflows (`deploy-mypage-api.yml`, `deploy-mypage-frontend.yml`), and the maintenance workflows (`deploy-mypage-maintenance.yml`, `mypage-maintenance.yml`).
- Keep commits and PRs coherent. Split independent concerns rather than creating a review mega-bundle.
- Start every PR description with a `## 何が問題か` section, before the goal: in 2–4 lines that a reader can follow without the code, say when it happens, what goes wrong, who is affected, and whether it is happening now or is only possible. For a new feature or an update, say why it is needed instead. Do not open with function names or PR/task numbers, and never include personal information or describe how to exploit an unfixed weakness. Dependabot PRs are exempt.
- After that section, PR descriptions should state the goal, key invariants/non-goals, migration/deploy ordering when relevant, and the checks actually run.
- Never claim a check ran locally when it only ran in GitHub Actions.
- Before merging/rebasing stacked/integration-branch PRs, re-check that each PR contains only its intended delta.

## Pull Request Reviews

All review agents (Copilot, Claude, Codex, Antigravity, etc.) follow these shared review standards:

- レビューコメントと要約は別の指定がない限り日本語で記述する。
- **優先順位**: correctness、security、data integrity、既存契約・回帰を最優先する。CI・formatter・linter が機械的に担保している事項、賞賛のみのコメント、価値の低い nitpick は避ける。
- **重大度の明示**: 指摘には重大度と意図を明示する（例: Conventional Comments の `issue (blocking):` / `suggestion:` / `question:` / `todo:` / `chore:` / `note:`）。変更スコープ外の無関係なリファクタ提案は blocking に混ぜない。
- **blocking 判定のリスク比例原則**: 本番ランタイム、IAM・権限、認証、データ整合性、セキュリティ（XSS・インジェクション・境界逸脱）の不具合は厳格に `issue (blocking):` として止める。一方、開発専用ツール・ローカルスクリプト・スキル・テスト補助における極端な人工入力や発生確率の極めて低いエッジケースは、実害や安全上の脅威がない限り `suggestion:` / `note:` に留め、リスクに見合わない修正と再レビューの反復を避ける。
- **事実と正本の突合**: PR 本文の「何が問題か」/ Goal / Invariants / Non-goals / Verification を鵜呑みにせず、実 diff・CI 結果・対象領域の正本（`Task-specific Contracts` 参照）と突き合わせる。
- **周辺コードと再利用の確認**: 変更箇所単体だけでなく、呼び出し元・共有ロジックを使う各レイアウトやルーム構成・類似分岐に同じ不具合がないか確認する。既存の共通ユーティリティ（例: `system/core/timeutil` など）や既存テストヘルパーで簡潔に置き換えられる箇所も確認する。
- **Go 変更の重点観点**: Firestore トランザクション境界、エラーラップと `errors.Is` / `errors.As` の互換性、テストの並行安全性（別ゴルーチン内での `t.FailNow` / `require.*` 呼び出し等）を重点確認する。
- **一時的記述の排除**: 恒久ドキュメントやコードコメントに、PR作成時点限りの文脈・レビュー専用メモ・削除条件のない暫定記述が残っていないか確認する。
- **マージ境界**: エージェントは GitHub 上では AI 用のマシンアカウント（write の collaborator で、ルールセットの bypass なし）としてだけ操作し、オーナーのアカウントを使わない。オーナーから依頼された担当範囲内の PR のマージには、以下の 3 区分と共通条件に従う恒常的な許可がある。承認後もオーナーの明示的な保留・拒否・範囲の制限を優先する。この許可はレビュー・更新などマージ以外の外部操作には及ばない。GitHub auto-merge（`--auto` 等）、およびマージキュー登録等の遅延実行は禁止とする。エージェントのレビューは `COMMENT` だけで投稿し、`APPROVE`・`REQUEST_CHANGES`・レビューの取り消しはしない。分類は `deploy-path` ラベルの有無や `.github/CODEOWNERS` の一致に依存せず実差分と改名前後のパスから行い、境界が曖昧なら厳しい側に倒し、それも決められなければ fail-closed で人間に委ねる。詳細は `Pull Requests` 参照。
  - **オーナーの Approve**: オーナー（`kani3camp`、不変のユーザー ID で照合）による `APPROVED` のレビューで、その `commit_id` が現在の PR `head` SHA と一致し、その後にオーナー自身が Approve 以外のレビューを出していないもの。マシンアカウントや他のアカウントのレビューは数えない。
  - **オーナーだけがマージする PR**: `main` 向け PR と配備先の枝向けの PR は、オーナーの Approve があってもエージェントはマージしない（`main` はルールセットの更新制限で強制する）。配備先の枝 = マージ（push）だけでデプロイ・公開・Apply が自動で起動する枝。手動の起動でだけ配備が始まる枝（`dev` からの開発環境への配備など）は該当しない。判断がつかない枝は配備先の枝として扱う。
  - **オーナーの Approve が要る PR**: デプロイ・インフラ・CI/CD・配備設定・リポジトリ直下の Node.js/npm/pnpm の設定（配下のパッケージが親の設定として読むもの）・Dockerfile 定義（`aws-cdk/`・`infra/`・`.github/workflows/`・`.github/actions/`・`.github/scripts/`・`system/Dockerfile.*` 等）、全エージェント指示・ルール・スキル定義と CODEOWNERS（`AGENTS.md`・`.github/copilot-instructions.md`・`CLAUDE.md`・`.cursor/rules/`・`system/.cursor/rules/`・`.agents/`・`.github/CODEOWNERS` 等）、認可・セキュリティルール（`firebase/firestore.rules` 等）、プライバシーと削除の文書（`docs/privacy/` と `.github/CODEOWNERS` が持つ削除の文書）と `.github/CODEOWNERS` がオーナーに割り当てる削除の専用実装（削除の受付・実行・受付の認可・再生成の防止）を変更する PR。`base` を問わない（統合ブランチ・スタック内の前段の枝向けも含む）。`.github/CODEOWNERS` に一致するパスは、`dev` と `integration branch` のルールセット（`require_code_owner_review`）がオーナーの Approve までマージを止める。変更したファイルの改名前・改名後のどちらかのパスが `base` の `.github/CODEOWNERS` に一致すれば、変更の中身にかかわらずオーナーの Approve が要る。一致しなくても意味の上でこれらに当たる変更は同じ扱いにし、同じ PR で `.github/CODEOWNERS` にパスを足す。通常の Writer に含まれる保持・削除の処理（`system/core/workspaceapp/batch.go` の保持期限の削除など）はこの分類に入れず、独立レビューで `docs/privacy/` と `docs/mypage/support-delete-inventory.md` に照らして確かめる。チャットの許可では代替できない。現在の `head` SHA に対する有効なオーナーの GitHub Approve があれば追加の許可は不要。
  - **通常 PR**: 上のどちらにも該当しない PR は、個別のチャット許可も GitHub Approve も不要。Dependabot を含む通常の依存更新も、マージ先と実差分がこの条件を満たす場合に限り通常 PR として扱う。
  - **統合ブランチ向けの途中の PR**: `Start Every Task` 4 の専用統合ブランチ（またはスタック内の前段の枝）向けの PR は、次をすべて満たす場合に限り、自身の `base` に対して `dev` 向け PR と同じ条件で扱う（満たさなければ fail-closed）。スタックと `base` の関係が PR に明記されている。`base` が `dev`・`main`・配備先の枝のどれでもなく、workflow・Environment のブランチ制限・OIDC/WIF trust で配備元として個別に名指し（配備を絞るためのブランチパターン（`release/*` など）に一致する枝を含む）されている枝でもない（オーナー本人の手動 dispatch が要る「任意の非 `main` ブランチ」の許可は該当しない。判断がつかない枝は fail-closed）。`base` が前段の枝も含めて `integration/` で始まる名前で `integration branch` のルールセットの対象になっており、その `.github/CODEOWNERS` がマージ直前に `dev` と同じである。分類は `base...head` の差分全体で行い、`dev` や下の枝からの同期で入った変更も含める（オーナーの Approve が要るパスを運ぶ同期 PR は、すでに `dev` にある内容でもオーナーの Approve が要る）。加えて現在の `base` と予定するマージ結果の差分（例: `git merge-tree --write-tree <base> <head>` の結果を `git diff --name-status -M <base> <結果の tree>` で改名前後のパスまで確かめる）でも分類する。`base` 側の改名でオーナーの Approve が要るパスへ変更が届く場合は `base...head` に現れないためで、マージ結果を出せない・確かめられない場合は fail-closed。統合ブランチから `dev` への最後の PR はほかの `dev` 向け PR と同じく差分全体で判定し、途中の PR の扱いにかかわらず自身の `head` SHA で CI と独立レビューをやり直す。`base` が変わった後は分類・CI・レビューをやり直す。
  - **マージの共通条件**: マージ直前に (1) 依頼された担当範囲内でオーナーの指示に反せず、通常 PR または必要なオーナーの Approve が有効な重要領域の PR であること、(2) `base` が `dev` または対象の統合ブランチ／前段の枝・競合なし・対象 PR / 現在の `base` / 現在の PR `head` SHA に対応する成功した PR CI Run で `CI Gate`・必須チェック・選択されたチェック（`Deploy Path Label` 等の非ゲーティング補助ジョブを除く）が全成功し想定どおりの対象外 `skipped` のみであること、(3) 現在の PR `head` SHA に対する別エージェントまたは別セッションの独立レビュー完了（追加 push 時は再レビュー必須）かつ PR 全体（他レビュアー・過去スレッド含む）で未解決の `issue (blocking):`・`todo:`・必須 `chore:` が 0 件、(4) GitHub が bypass なしでマージ可能と示していること（`mergeStateStatus`、レビューが要る場合は `reviewDecision`）、を確認したうえで `gh pr merge --match-head-commit <SHA>` 等によりその `base` へ即時・直接マージできる場合のみ実行してよい（`--match-head-commit` が固定するのは `head` だけなので、`base` はマージ直前に別途確かめる。マージ先がその `base` のままであることを保証できない場合は fail-closed で人間に委ねる）。admin・bypass によるマージはしない。デプロイ・Terraform など資格情報を使うワークフローの起動はオーナーが行い、エージェントは起動するワークフロー・ref・入力を渡すだけにする。例外は DEV 専用の入口だけで、オーナーが有効にしている間は、担当範囲に DEV への配備が含まれるとき、エージェントが AI 用のマシンアカウントで `dev` から起動してよい。AWS CDK は `deploy-aws-cdk-dev.yml`（先に `mode=diff`。`mode=deploy` は、`dev` が差分を確かめたコミットのままのときだけ、その SHA を `diff_sha` に渡して実行する。差分に `SECURITY_CHANGES` が出たら `deploy` せず、`security-approval-required` で止まったら回避せず、オーナーに渡す。Re-run は使わず起動し直す）。MyPage は `deploy-mypage-api-dev.yml` と `deploy-mypage-frontend-dev.yml`（両方を配備するときは API を先にし、成功してから画面を配備する。Re-run は使わず、書き込んだ可能性のある失敗では配備記録と実際の状態を確かめてから起動し直す）。本番、`deploy-aws-cdk.yml`（`approve_security_changes` を含む）、信頼スタックと MyPage の DEV の本人情報（`dev_dispatch_identity.py`）の適用、Terraform、オーナー用の MyPage の配備（`deploy-mypage-api.yml`・`deploy-mypage-frontend.yml`）、メンテナンス（`deploy-mypage-maintenance.yml`・`mypage-maintenance.yml`）はオーナーだけのままにする。
