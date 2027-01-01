#!/usr/bin/env bash

set -euo pipefail

readonly CI_GROUPS=(
	system
	room_image_prompt
	video_maker_simulator
	figma_plugin
	youtube_monitor
	mypage
	docs_site
	aws_cdk
	gcp_terraform
	node_projects
	firestore_integration
	formal_spec
	all
)

system=false
room_image_prompt=false
video_maker_simulator=false
figma_plugin=false
youtube_monitor=false
mypage=false
docs_site=false
aws_cdk=false
gcp_terraform=false
node_projects=false
firestore_integration=false
formal_spec=false
all=false

changed_paths=()
unmatched_paths=()
detection_reason='指定されたファイルパスで判定'

usage() {
	cat <<'EOF'
Usage:
  detect-ci-paths.sh [--paths PATH ...]

With --paths, PATH arguments are classified directly for local testing.
Without --paths, the script resolves paths from the GitHub event:
  - pull_request: BASE_SHA...HEAD_SHA
  - workflow_dispatch or an unsupported/incomplete event: all groups
EOF
}

set_all_groups() {
	system=true
	room_image_prompt=true
	video_maker_simulator=true
	figma_plugin=true
	youtube_monitor=true
	mypage=true
	docs_site=true
	aws_cdk=true
	gcp_terraform=true
	node_projects=true
	firestore_integration=true
	formal_spec=true
	all=true
}

path_is_ci_config() {
	case "$1" in
		.github/dependabot.yml|.github/workflows/*|.github/codeql/*|.github/ci-validation/*|.github/scripts/detect-ci-paths.sh|.github/scripts/test-detect-ci-paths.sh|.github/scripts/check-ci-results.py|.github/scripts/terraform_source_pin.py|.github/scripts/install-ci-source-tools.sh|.github/scripts/aws_cdk_deploy.py|.github/scripts/test_ci_*.py|.github/scripts/run-firestore-integration-tests.sh|.github/scripts/base-image-*.mjs|.github/actions/*)
			return 0
			;;
		*)
			return 1
			;;
	esac
}

classify_path() {
	local path="$1"
	local matched=false

	if path_is_ci_config "$path"; then
		set_all_groups
		matched=true
	fi

	case "$path" in
		.github/scripts/check-doc-references.py|.github/scripts/test_check_doc_references.py)
			# These known helpers are covered by the always-running Repository docs check.
			matched=true
			;;
		system/*)
			system=true
			firestore_integration=true
			if [[ "$path" == system/Dockerfile* || "$path" == system/.dockerignore ]]; then
				aws_cdk=true
			fi
			case "$path" in
				system/core/repository/seat.go|system/core/repository/models.go|system/core/repository/seat_formalspec_test.go|system/core/timeutil/*)
					formal_spec=true
					;;
				# The MyPage frontend test compares its consent versions with these constants.
				system/core/mypage/policy.go)
					mypage=true
					;;
				# The MyPage API release only accepts rollback sources that contain the markers it reads from these files.
				system/core/mypage/firebase_boundary.go|system/core/mypage/auth.go|system/core/mypage/http.go|system/core/mypage/support.go|system/core/mypage/support_auth_store.go)
					gcp_terraform=true
					;;
				# The YouTube monitor tests read the generated room capacities and the shared golden cases.
				system/core/seatcapacity/*.json)
					youtube_monitor=true
					;;
				# The MyPage platform contract tests compare the Job modes, the heartbeat and the operator image with these files.
				system/cmd/mypage-metadata-cleanup/main.go|system/core/mypage/metadata_cleanup.go|system/Dockerfile.mypage-maintenance-operator)
					gcp_terraform=true
					;;
				# The YouTube monitor tests read the shared menu catalog golden cases.
				system/core/menucatalog/*.json)
					youtube_monitor=true
					;;
			esac
			matched=true
			;;
		formal-spec/*)
			formal_spec=true
			matched=true
			;;
		.github/scripts/run-formal-spec-tests.sh)
			formal_spec=true
			matched=true
			;;
		# Terraform helpers/tests share naming conventions. Keep non-prefixed
		# native/history/export witnesses explicit until their later relocation.
		.github/scripts/terraform_*.py|.github/scripts/test_terraform_*.py|.github/scripts/run_terraform_native_tests.py|.github/scripts/test_order_history.py|.github/scripts/test_user_activity_history*.py|.github/scripts/test_export_*.py|.github/scripts/test_youtube_quota_alerts.py|.github/scripts/test_backup_bucket.py|.github/scripts/test_notification_channels.py)
			gcp_terraform=true
			matched=true
			;;
		.agents/skills/room-art-direction/references/*|tools/room-image-prompt/*)
			room_image_prompt=true
			matched=true
			;;
		tools/video-maker/1000-minutes-simulator/*)
			video_maker_simulator=true
			matched=true
			;;
		tools/figma-plugin/room-layout-analyzer/*)
			figma_plugin=true
			matched=true
			;;
		youtube-monitor/*)
			youtube_monitor=true
			matched=true
			;;
		mypage/*|docs/mypage/*)
			mypage=true
			case "$path" in
				# The Go contract tests decode these shared fixtures.
				docs/mypage/fixtures/*)
					system=true
					;;
				# firebase/firestore.indexes.test.mjs requires this index in the deployed indexes.
				docs/mypage/query-index.json)
					firestore_integration=true
					;;
				# The MyPage platform contract tests read these release documents.
				docs/mypage/release/backend-ci.md|docs/mypage/release/metadata-monitoring.md|docs/mypage/release/public-config.example.json)
					gcp_terraform=true
					;;
			esac
			matched=true
			;;
		# 各パッケージの biome.json が "extends": "//" で継承する共通設定。
		biome.json)
			youtube_monitor=true
			mypage=true
			docs_site=true
			video_maker_simulator=true
			matched=true
			;;
		docs-site/*)
			docs_site=true
			matched=true
			;;
		firebase/*)
			firestore_integration=true
			matched=true
			;;
		aws-cdk/*)
			aws_cdk=true
			matched=true
			;;
		infra/mypage-platform/*|infra/mypage-oauth-ttl/*)
			gcp_terraform=true
			mypage=true
			matched=true
			;;
		infra/gcp/policies/*|infra/gcp/scripts/plan_read_access.py|infra/gcp/tests/test_plan_read_access.py|.github/ci-validation/plan_policy.py)
			gcp_terraform=true
			mypage=true
			matched=true
			;;
		infra/gcp/*)
			gcp_terraform=true
			matched=true
			;;
		.node-version|.nvmrc)
			node_projects=true
			matched=true
			;;
	esac

	if [[ "$matched" == false ]]; then
		case "$path" in
			.github/scripts/*)
				# New or renamed CI helpers must never silently bypass validation.
				# Ordinary documentation/application paths keep their narrow scope.
				set_all_groups
				;;
			*) unmatched_paths+=("$path") ;;
		esac
	fi
}

resolve_changed_paths() {
	if [[ "${1:-}" == "--paths" ]]; then
		shift
		changed_paths=("$@")
		return
	fi

	if [[ "${1:-}" == "--help" || "${1:-}" == "-h" ]]; then
		usage
		exit 0
	fi

	if [[ $# -gt 0 ]]; then
		usage >&2
		exit 2
	fi

	local event_name="${GITHUB_EVENT_NAME:-}"
	if [[ "$event_name" == "workflow_dispatch" ]]; then
		set_all_groups
		detection_reason='手動実行のため全グループを選択'
		return
	fi

	if [[ "$event_name" != "pull_request" ]]; then
		set_all_groups
		detection_reason='変更差分を判定できないイベントのため全グループを選択'
		return
	fi

	local base_sha="${BASE_SHA:-}"
	local head_sha="${HEAD_SHA:-}"
	if [[ -z "$base_sha" || -z "$head_sha" ]]; then
		set_all_groups
		detection_reason='PRの比較SHAが不足しているため全グループを選択'
		return
	fi

	local diff_file
	diff_file="$(mktemp)"
	if ! git diff --no-renames --name-only -z "$base_sha...$head_sha" >"$diff_file"; then
		rm -f "$diff_file"
		echo "::error::Failed to resolve changed paths from $base_sha...$head_sha" >&2
		exit 1
	fi
	changed_paths=()
	while IFS= read -r -d '' path; do
		changed_paths+=("$path")
	done <"$diff_file"
	rm -f "$diff_file"
	detection_reason='PRの変更差分で判定'
}

group_value() {
	case "$1" in
		system) printf '%s' "$system" ;;
		room_image_prompt) printf '%s' "$room_image_prompt" ;;
		video_maker_simulator) printf '%s' "$video_maker_simulator" ;;
		figma_plugin) printf '%s' "$figma_plugin" ;;
		youtube_monitor) printf '%s' "$youtube_monitor" ;;
		mypage) printf '%s' "$mypage" ;;
		docs_site) printf '%s' "$docs_site" ;;
		aws_cdk) printf '%s' "$aws_cdk" ;;
		gcp_terraform) printf '%s' "$gcp_terraform" ;;
		node_projects) printf '%s' "$node_projects" ;;
		firestore_integration) printf '%s' "$firestore_integration" ;;
		formal_spec) printf '%s' "$formal_spec" ;;
		all) printf '%s' "$all" ;;
		*)
			echo "Unknown CI group: $1" >&2
			exit 2
			;;
	esac
}

write_output() {
	local group="$1"
	local value
	value="$(group_value "$group")"

	if [[ -n "${GITHUB_OUTPUT:-}" ]]; then
		printf '%s=%s\n' "$group" "$value" >>"$GITHUB_OUTPUT"
	fi
	printf '%s=%s\n' "$group" "$value"
}

write_summary() {
	local summary_file="${GITHUB_STEP_SUMMARY:-}"
	[[ -n "$summary_file" ]] || return 0
	local group selected_groups=''
	for group in "${CI_GROUPS[@]}"; do
		if [[ "$group" != all && "$(group_value "$group")" == true ]]; then
			selected_groups+="${selected_groups:+、}\`$group\`"
		fi
	done
	if [[ "$all" == true ]]; then
		selected_groups='全グループ'
		if ((${#changed_paths[@]} > 0)); then
			detection_reason='CI設定の変更により全グループを選択'
		fi
	fi

	{
		echo "### CIの実行対象"
		echo
		printf '**選択グループ:** %s\n\n' "${selected_groups:-追加チェックなし}"
		printf '%s。共通のリポジトリチェックは常に実行します。\n' "$detection_reason"
		if ((${#changed_paths[@]} == 0)); then
			return 0
		fi
		echo
		echo '<details>'
		printf '<summary>変更ファイル: %s件 / グループ未対応: %s件</summary>\n\n' "${#changed_paths[@]}" "${#unmatched_paths[@]}"
		echo '**変更ファイル**'
		echo
		summary_paths "${changed_paths[@]}"
		if ((${#unmatched_paths[@]} > 0)); then
			echo
			echo '**グループ未対応のファイル**'
			echo
			summary_paths "${unmatched_paths[@]}"
		fi
		echo
		echo '</details>'
	} >>"$summary_file"
}

summary_paths() {
	# パス中のHTMLで折りたたみを閉じたり、表示内容を書き換えたりしない。
	# 改行等は表示用にエスケープし、1パスを1行で表示する。
	local path
	for path in "$@"; do
		path="${path//\\/\\\\}"
		path="${path//$'\n'/\\n}"
		path="${path//$'\r'/\\r}"
		path="${path//$'\t'/\\t}"
		printf '%s\n' "$path" | sed -e 's/\&/\&amp;/g' -e 's/</\&lt;/g' -e 's/>/\&gt;/g' \
			-e 's|^|- <code>|' -e 's|$|</code>|'
	done
}

resolve_changed_paths "$@"

if [[ "$all" == false ]]; then
	if ((${#changed_paths[@]} > 0)); then
		for path in "${changed_paths[@]}"; do
			classify_path "$path"
		done
	fi
else
	# A CI configuration change selects every group and is still shown in the summary.
	if ((${#changed_paths[@]} > 0)); then
		for path in "${changed_paths[@]}"; do
			if ! path_is_ci_config "$path"; then
				unmatched_paths+=("$path")
			fi
		done
	fi
fi

for group in "${CI_GROUPS[@]}"; do
	write_output "$group"
done
write_summary
