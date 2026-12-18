#!/usr/bin/env python3
"""番号固定のSecret版だけを差し替えるTerraformのモック計画を、実際の受け入れ検査に通して確かめる。

目的: OAuthクライアントの入れ替えなどで版番号だけを変えた計画（差し替えと戻し）が、Serviceのupdate 1件として
受け入れられ、Plan要約に変わる版だけが出ることを、実際のTerraform出力で確認する。
使われる場面: infra/mypage-platform/scripts/check-local.sh から dev と prod に対して呼ばれ、CI GCP Terraform の terraform-tests(validate.sh 経由)で実行される。terraform コマンドが必要。
失敗したとき: check-local.sh が失敗し、CI GCP Terraform が失敗してPRをマージできない。
なくした場合: 版の差し替えの計画をTerraformの実出力で確かめる手段がなくなる。tests/test_runtime.py が作り物のデータで同じ受け入れ規則を試しているため、一部重なる。薄い呼び出し役で、check-local.sh からだけ使われる。
"""
import json
from pathlib import Path
import subprocess
import sys

from foundation_contract import need
import runtime_contract as r

envdir = sys.argv[1] if len(sys.argv) > 1 else "dev"
need(envdir in ("dev", "prod"), "rotation-native-environment")
root = Path(__file__).resolve().parents[1] / "environments" / envdir
result = subprocess.run(["terraform", "test", "-filter=tests/secret-version-rotation.tftest.hcl", "-verbose", "-json"],
                        cwd=root, capture_output=True, text=True, timeout=180)
need(result.returncode == 0, "rotation-native-tests")
plans = [event["test_plan"] for line in result.stdout.splitlines()
         if (event := json.loads(line)).get("type") == "test_plan"]
need(len(plans) == 2, "rotation-native-plan-count")
fixture = json.loads((root / "tests/runtime-settings.fixture.json").read_text())
rotated = {"oauth_client_id_version": "7", "oauth_client_secret_version": "8"}
for rendered, (value, before, after) in zip(plans, ((fixture | rotated, ("1", "2"), ("7", "8")),
                                                    (fixture, ("7", "8"), ("1", "2")))):
    # 既存のネイティブチェッカーと同様に、テスト描画用メタデータを変換する。
    # プロバイダーが生成したaction・before/after・unknownは書き換えない。
    envelope = {"format_version": rendered["plan_format_version"], "complete": True, "errored": False,
                "variables": {"runtime_settings": {"value": value}, "public_invoker": {"value": False}},
                "resource_changes": rendered.get("resource_changes", []),
                "resource_drift": rendered.get("resource_drift", []),
                "output_changes": rendered.get("output_changes", {}),
                "deferred_changes": rendered.get("deferred_changes", [])}
    # root outputの変化も差し替えの契約で検査するため、実出力を引き継ぎ、空でないことを確かめる。
    need(envelope["output_changes"] and
         all(change["actions"] == ["no-op"] for change in envelope["output_changes"].values()),
         "rotation-native-outputs")
    writes = [item["address"] for item in envelope["resource_changes"] if item["change"]["actions"] != ["no-op"]]
    need(writes == [r.SERVICE], "rotation-native-writes")
    need(r.validate_plan(envelope) == {"resources": len(envelope["resource_changes"]), "creates": 0},
         "rotation-native-admission")
    need(r.secret_version_changes(envelope) == [
        {"env": "MYPAGE_OAUTH_CLIENT_ID", "before": before[0], "after": after[0]},
        {"env": "MYPAGE_OAUTH_CLIENT_SECRET", "before": before[1], "after": after[1]},
    ], "rotation-native-summary")
print("Native mocked pinned Secret version rotation and rollback Plans each admitted one Service update; no cloud I/O.")
