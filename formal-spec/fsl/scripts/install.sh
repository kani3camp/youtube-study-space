#!/usr/bin/env bash

# 固定したコミットの上流ソースから fslc を組み立て、実行ファイルのパスを標準出力へ出す。
# 取得元・コミット・ツールチェーンの固定と、その理由は formal-spec/fsl/README.md を参照。

set -euo pipefail

script_dir="$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)"
fsl_root="$(cd -- "$script_dir/.." && pwd)"
version="$(tr -d '[:space:]' <"$fsl_root/VERSION")"
commit="$(tr -d '[:space:]' <"$fsl_root/SOURCE_COMMIT")"
toolchain="$(tr -d '[:space:]' <"$fsl_root/RUST_TOOLCHAIN")"
tool_root="${FSL_TOOL_DIR:-$fsl_root/.tools}"
repository="https://gitlab.com/fsl-lang/fsl.git"

if [[ ! "$commit" =~ ^[0-9a-f]{40}$ ]]; then
	echo "SOURCE_COMMIT must be a full 40-character commit SHA: $commit" >&2
	exit 2
fi
if [[ ! "$version" =~ ^v[0-9]+\.[0-9]+\.[0-9]+$ ]]; then
	echo "VERSION must look like v1.2.3: $version" >&2
	exit 2
fi
if [[ ! "$toolchain" =~ ^[0-9]+\.[0-9]+\.[0-9]+$ ]]; then
	echo "RUST_TOOLCHAIN must be an exact version like 1.88.0: $toolchain" >&2
	exit 2
fi

case "$(uname -s):$(uname -m)" in
	Linux:x86_64|Linux:aarch64|Linux:arm64|Darwin:arm64)
		;;
	*)
		echo "Unsupported platform for fslc: $(uname -s) $(uname -m)" >&2
		exit 2
		;;
esac

install_dir="$tool_root/$commit"
binary="$install_dir/fslc"
expected_version="fslc ${version#v}"

# 組み立て済みの実行ファイルは、固定コミットのディレクトリにあり、版の表示が一致するときだけ使う。
if [[ -x "$binary" ]] && [[ "$("$binary" --version 2>/dev/null || true)" == "$expected_version" ]]; then
	echo "$binary"
	exit 0
fi

for tool in git rustup cmake; do
	if ! command -v "$tool" >/dev/null 2>&1; then
		echo "$tool is required to build fslc (see formal-spec/fsl/README.md)" >&2
		exit 2
	fi
done
if ! command -v "${CXX:-c++}" >/dev/null 2>&1; then
	echo "A C++ compiler is required to build the vendored Z3 (see formal-spec/fsl/README.md)" >&2
	exit 2
fi

mkdir -p "$tool_root"
work="$(mktemp -d "$tool_root/.build.XXXXXX")"
trap 'rm -rf "$work"' EXIT

# タグ名ではなくコミット SHA で取得し、取得結果が固定コミットと一致しなければ失敗する。
echo "Fetching FSL ${version} source at ${commit}" >&2
export GIT_TERMINAL_PROMPT=0
git init -q "$work/src" >&2
git -C "$work/src" fetch -q --depth 1 "$repository" "$commit" >&2
git -C "$work/src" checkout -q --detach FETCH_HEAD >&2
actual_commit="$(git -C "$work/src" rev-parse HEAD)"
if [[ "$actual_commit" != "$commit" ]]; then
	echo "Fetched commit mismatch: expected=$commit actual=$actual_commit" >&2
	exit 1
fi

# Rust は完全な版番号で固定する。Cargo.lock の版・チェックサムを変えないよう --locked で組み立てる。
export RUSTUP_TOOLCHAIN="$toolchain"
rustup toolchain install "$toolchain" --profile minimal --no-self-update >&2
actual_rustc="$(rustc --version)"
if [[ "$actual_rustc" != "rustc $toolchain "* ]]; then
	echo "Unexpected Rust toolchain: expected=$toolchain actual=$actual_rustc" >&2
	exit 1
fi

echo "Building fslc with $actual_rustc (vendored Z3 is compiled from source; this takes several minutes)" >&2
(
	cd "$work/src/rust"
	CARGO_TARGET_DIR="$work/target" cargo build --release --locked -p fslc-rust >&2
)

built="$work/target/release/fslc"
actual_version="$("$built" --version)"
if [[ "$actual_version" != "$expected_version" ]]; then
	echo "Built fslc reports an unexpected version: expected=$expected_version actual=$actual_version" >&2
	exit 1
fi

mkdir -p "$install_dir"
tmp="$(mktemp "$install_dir/.fslc.XXXXXX")"
trap 'rm -rf "$work" "$tmp"' EXIT
cp "$built" "$tmp"
chmod 0755 "$tmp"
mv "$tmp" "$binary"

echo "$binary"
