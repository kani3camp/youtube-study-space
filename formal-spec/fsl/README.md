# FSL formal specifications

YouTube Study Space の形式仕様を FSL で検証するための隔離されたツール層です。

## バージョン固定と出自

`fslc` は、上流 FSL（[gitlab.com/fsl-lang/fsl](https://gitlab.com/fsl-lang/fsl)）の**固定したコミット**のソースから [`scripts/install.sh`](scripts/install.sh) で組み立てます。公開済みのバイナリは使いません（上流の GitLab では v4.2.0 のバイナリを公開していません）。上流の `install.sh`（`curl | bash`）も使いません。

| ファイル | 内容 |
| --- | --- |
| `VERSION` | 組み立てる FSL の版（タグ名）。組み立てた `fslc --version` が一致しなければ失敗します |
| `SOURCE_COMMIT` | 取得するコミットの SHA。タグ名ではなくこの SHA で取得し、取得後の `HEAD` が一致しなければ失敗します |
| `RUST_TOOLCHAIN` | 組み立てに使う Rust の版（完全な版番号）。上流のリリース workflow と同じ版です |

`SOURCE_COMMIT` は `VERSION` のタグが指すコミットです。出自は次で確かめられます（GitHub の web-flow 鍵 `968479A1AFF927E37D1A566BB5690EEEBB952194` による署名が検証できます）。

```bash
commit="$(cat formal-spec/fsl/SOURCE_COMMIT)"
git ls-remote https://gitlab.com/fsl-lang/fsl.git "refs/tags/$(cat formal-spec/fsl/VERSION)^{}"   # SOURCE_COMMIT と一致する
git init verify-fsl && cd verify-fsl
git fetch --depth 1 https://gitlab.com/fsl-lang/fsl.git "$commit"
curl -fsSL https://github.com/web-flow.gpg | gpg --import
git verify-commit "$commit"   # Primary key fingerprint が上記と一致する
```

### 固定できているもの・できていないもの

- 固定している: ソース（コミット SHA）、依存 crate（上流の `Cargo.lock` のチェックサムを `--locked` で強制）、Z3（`z3-src` crate が同梱するソースを crate のチェックサムで検証してビルドし、ビルド中に Z3 を別途ダウンロードしない）、Rust のコンパイラ（完全な版番号）。
- 固定していない: C/C++ コンパイラと `cmake`（実行環境のもの。CI では `ubuntu-24.04` の runner image）、rustup が取得する Rust ツールチェーンのハッシュ（rustup が HTTPS で取得するマニフェストで検証する）、`gitlab.com` と crates.io の可用性、git のコミット ID が SHA-1 であること。
- 組み立ては再現可能ではなく、同じコミットからでもバイナリのバイト列は環境で変わり得ます。そのため実行ファイル単位のチェックサム（`SHA256SUMS`）は持たず、コミットと依存の固定で代えています。出自の根拠は「署名を確認したコミットから、ロックされた依存だけで組み立てた」ことです。
- 組み立ての内容を変え得る環境変数と cargo の設定は切り離します。`Z3_SRC_SOURCE_DIR`（設定されていると `--locked` でも別の Z3 ソースが使われる）、`Z3_SYS_*`、`RUSTFLAGS` 系、`RUSTC_WRAPPER` 系、`CARGO_PROFILE_*` / `CARGO_TARGET_*` / `CARGO_PATCH_*` / `CARGO_SOURCE_*`、`CARGO_BUILD_TARGET` は組み立て中だけ無効にし、`CARGO_HOME` も組み立てごとの空のものにして利用者の `config.toml` や認証情報を読みません。作業ディレクトリはリポジトリ外の一時領域（`TMPDIR`）に作り、親ディレクトリの `.cargo/config.toml` も拾いません。`CC` / `CXX` / `CFLAGS` などコンパイラの選択と `CARGO_BUILD_JOBS` は利用者の指定を尊重します。
- 組み立てでは上流のビルドスクリプトと依存 crate のコードが実行されます。固定したコミットと `Cargo.lock` の範囲に限られますが、更新するときはその差分を信頼できる範囲で確認してください。

FSL の更新は通常の依存更新として、`VERSION`・`SOURCE_COMMIT`・必要なら `RUST_TOOLCHAIN`（上流の `.github/workflows/release.yml` と同じ版）と、全仕様の検証結果を同じ PR で確認してください。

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

対応している FSL 開発環境は Linux x86_64 / arm64 と macOS Apple Silicon です。組み立てには `git`、`rustup`、`cmake`、C++ コンパイラが必要で、初回は同梱の Z3 のコンパイルを含めて数十分かかることがあります。CPU やメモリを抑えたいときは `CARGO_BUILD_JOBS=4 nice -n 19 bash formal-spec/fsl/scripts/install.sh` のように実行します。`fslc` は `formal-spec/fsl/.tools/<コミット SHA>-rust<Rust の版>/fslc` に置かれ、固定コミット・Rust の版のものがあり `--version` が成功して版が一致すれば再利用されます（`FSL_TOOL_DIR` は相対パスでも動き、実行ファイルのパスは絶対パスで返ります）。`rustup` は `RUST_TOOLCHAIN` の版を `RUSTUP_HOME` へ入れます（既定のツールチェーンが未設定のときだけ、それを既定にします）。生成した conformance JSON / HTML は `formal-spec/fsl/generated/` に置かれ、どちらもコミットされません。

環境変数:

- `FSLC`: 既存の `fslc` 実行ファイルを明示する
- `FSL_TOOL_DIR`: 組み立てた `fslc` の置き場所を変更する
- `CARGO_BUILD_JOBS` / `CARGO_HOME` / `RUSTUP_HOME`: 組み立ての並列数と、Rust ツールチェーン・依存 crate の置き場所（既定ではホスト全体の `~/.cargo` / `~/.rustup`）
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

### CI での `fslc` の組み立てとキャッシュ

`Formal Spec (FSL)` job と `Formal Spec Report` workflow は、どちらも [`setup-fslc`](../../.github/actions/setup-fslc/action.yml) で `fslc` を用意します。組み立てた `fslc` は Actions のキャッシュに保存します。キーは OS・アーキテクチャ・コミット SHA・Rust の版・`install.sh` のハッシュで、保存するのは `.tools/<コミット SHA>-rust<Rust の版>` だけです。キーのどれかが変わると組み立て直します。キャッシュがあれば組み立てを省き、版の表示だけ確かめて使います。

- PR の実行で保存したキャッシュは、その PR の ref からしか読めません。信頼できない PR が保存した `fslc` が `dev` / `main` の実行に渡ることはありません。`dev` で保存したキャッシュは PR から読めます。
- `dev` のキャッシュは `workflow_dispatch` で CI を `dev` に対して実行すると保存されます（この repository の CI は `push` では動きません）。キャッシュは 7 日間使われないと破棄され、その間に `dev` のキャッシュがないと、各 PR の初回の実行が組み立てから始まります。
- 復元した実行ファイルの内容は検証しません。キャッシュへ書き込めるのは信頼できる実行だけという前提です。

## Review report

`Formal Spec Report` workflow は形式仕様が変わったPRで全`specs/*.fsl`に対して、検証と同じ既定深度で`fslc html`を実行し、自己完結HTML群をGitHub Actions artifact `fsl-spec-reports`として14日間保持します。main formal gateと分離することで、検証・conformanceのgateにレポート生成コストを重複させません。

レポートは state / action / property、requirement metadata、検証結果、witness などを CLI なしでレビューするための補助資料です。どれか1つでも HTML 生成に失敗した場合は `Formal Spec Report` workflow 自体が失敗します。

Linux バイナリは Ubuntu 24.04 ABI を前提としているため、専用 CI job は `ubuntu-24.04` を使います。

## 境界

FSL は本番依存ではありません。Go / Firestore / Lambda / ECS から FSL を呼び出さず、形式仕様の導入・撤去が本番成果物に波及しない状態を維持します。Go conformance adapter も `formalspec` build tag のテスト専用コードであり、通常ビルドには含まれません。
