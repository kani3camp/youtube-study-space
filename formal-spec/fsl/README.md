# FSL formal specifications

YouTube Study Space の形式仕様を FSL で検証するための隔離されたツール層です。

## バージョン固定

`VERSION` に FSL の Release tag、`SHA256SUMS` に公式 Release asset の SHA-256 を固定しています。CI は `latest` を追従せず、固定バージョンの native `fslc` を取得してハッシュを検証します。

FSL の更新は通常の依存更新として、バージョン・checksum・全仕様の検証結果を同じ PR で確認してください。

## ローカル検証

全 FSL 仕様を検証する場合:

```bash
bash formal-spec/fsl/scripts/verify.sh
```

`SeatSession` の conformance vector 生成から Go 実装との照合まで含めた CI 相当の検証:

```bash
bash .github/scripts/run-formal-spec-tests.sh
```

人間向けの自己完結 HTML レポートを生成する場合は、spec basename を渡します。省略時は `seat_session` です。

```bash
bash formal-spec/fsl/scripts/report.sh seat_session
bash formal-spec/fsl/scripts/report.sh seat_allocation
```

対応している FSL 開発環境は Linux x86_64 / arm64 と macOS Apple Silicon です。`fslc` は `formal-spec/fsl/.tools/` にキャッシュされ、生成した conformance JSON / HTML は `formal-spec/fsl/generated/` に置かれ、どちらもコミットされません。

環境変数:

- `FSLC`: 既存の `fslc` 実行ファイルを明示する
- `FSL_TOOL_DIR`: ダウンロード先を変更する
- `FSL_VERIFY_DEPTH`: BMCの検証深度を変更する（既定8）
- `FSL_CONFORMANCE_DEPTH`: SeatSession conformance vector の探索 depth を変更する（既定 4）
- `FSL_REPORT_DEPTH`: HTMLレポートの検証深度を変更する（既定8）
- `FSL_GENERATED_DIR`: conformance JSON の生成先を変更する


## Requirement traceability

`SeatSession` の `REQ-SEAT-*`、`SeatAllocation` の `REQ-ALLOC-*` は、FSLの標準形式である`@requirement(id, text)`で操作・不変条件・遷移条件に付けます。検証ツールの診断やHTMLレポートから、それぞれの宣言がどの要件に対応するかを追跡できます。

requirement metadata は検証そのものの代替ではありません。契約の意味は action / invariant の式で検証し、ID と説明はレビュー時のトレーサビリティとして使います。

## CI gate

PR の `Formal Spec (FSL)` job では `specs/*.fsl` 全体に対して `check` と bounded verification を実行します。

```text
all specs: fslc check
all specs: fslc verify --depth 8 --vacuity error
SeatSession: fslc conformance --depth 4
SeatSession: Go conformance adapter (build tag: formalspec)
```

`SeatSession` は実 Go adapter まで接続済みです。`SeatAllocation` はまず高位の割当安全条件を独立した有限モデルとして検証し、実装 conformance は Firestore transaction / WorkspaceApp 境界を壊さず接続できる方法を別途設計します。未接続のモデルの検証結果を、実装との一致の証明とは扱いません。

Go adapter は FSL の `conformance.v1` JSON を読み、各 reachable state / action instance について `SeatDoc` の実装結果を照合します。`requires_failed` の vector では Go 側も error を返し、`SeatDoc` が変更されないことまで確認します。仕様で新しい outcome が現れた場合は自動で skip せず、分類を要求して失敗します。

### 上流ブロック中の一時回避

固定版 `fslc` の取得元である `ymm-oss/fsl` は GitHub によりブロックされており、Release asset の代わりに HTML が返るためチェックサム検証が失敗します（[#1737](https://github.com/kani3camp/youtube-study-space/issues/1737)）。その間、CI の `Formal Spec (FSL)` job は [`fsl_upstream_guard.py`](../../.github/scripts/fsl_upstream_guard.py) を経由して実行します。

- `GET /repos/ymm-oss/fsl` が `Repository access blocked` を返し、かつ固定版 `fslc` を取得できないときだけ、検証を省略して warning と job summary に「FSL の検証は上流ブロックのため実行していない」と表示します。この job の成功は形式仕様の検証結果ではありません。省略するときは取得に失敗した `.tools` を消し、空のキャッシュを保存しません（`actions/cache` は同じキーを上書きしないため、保存すると上流の復活後も本物の `fslc` がキャッシュされません）。
- 上流が復活した場合、ブロックされていないのに取得・チェックサム検証に失敗した場合、上流の状態を判定できない場合、仕様の検証が失敗した場合は job が失敗します。
- `Formal Spec Report` workflow も同じガード（`report` サブコマンド）を経由します。省略したときは warning と summary に「FSL の HTML レポートは上流ブロックのため生成していません」と表示し、artifact `fsl-spec-reports` はアップロードしません。
- path routing に左右されないよう、`Formal Spec Upstream Watch` workflow が毎日上流の状態を確認し、復活していれば失敗します。
- 固定チェックサムと取得元は変えていません。ローカルの `run-formal-spec-tests.sh` も従来どおりです。

削除条件: 上流 `ymm-oss/fsl` が復活するか、信頼できる取得元に切り替えたら、ガードとそのテスト、`formal-spec-upstream-watch.yml`、この節を削除し、`Formal Spec (FSL)` job を `run-formal-spec-tests.sh` の直接実行に、`formal-spec-report.yml` を `report.sh` の直接実行に戻します（`paths` のガードと Upload の `if` も外します）。`formal-spec-upstream-watch.yml` は Actions ポリシー「Block unregistered workflows」の除外リストに登録して起動しているため、削除するときは除外リストからも外します（[CI / Deploy workflow 設計](../../docs/development/ci-cd-workflows.md) の「3.6 Actions の実行保護」）。

## Review report

`Formal Spec Report` workflow は形式仕様が変わったPRで全`specs/*.fsl`に対して、検証と同じ既定深度で`fslc html`を実行し、自己完結HTML群をGitHub Actions artifact `fsl-spec-reports`として14日間保持します。main formal gateと分離することで、検証・conformanceのgateにレポート生成コストを重複させません。

レポートは state / action / property、requirement metadata、検証結果、witness などを CLI なしでレビューするための補助資料です。どれか1つでも HTML 生成に失敗した場合は `Formal Spec Report` workflow 自体が失敗します。

Linux バイナリは Ubuntu 24.04 ABI を前提としているため、専用 CI job は `ubuntu-24.04` を使います。

## 境界

FSL は本番依存ではありません。Go / Firestore / Lambda / ECS から FSL を呼び出さず、形式仕様の導入・撤去が本番成果物に波及しない状態を維持します。Go conformance adapter も `formalspec` build tag のテスト専用コードであり、通常ビルドには含まれません。
