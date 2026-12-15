# MyPage メタデータ削除のアラート

MyPage の公開メタデータを削除する Cloud Run Job（`mypage-metadata-cleanup`、12 時間ごと）と、その監視用の Job（`mypage-metadata-health`、6 時間ごと）について、失敗・沈黙・健全性の警告を環境の主要メール通知先へ通知します。Job、Scheduler、実行 SA は [`infra/mypage-platform`](../../../mypage-platform/README.md) が管理し、このモジュールはアラートだけを持ちます。コマンドとシグナルの仕様は [メタデータ削除の監視](../../../../docs/mypage/release/metadata-monitoring.md) を参照してください。

## 作るもの

`enabled = true` のときだけ、次の 5 つを作ります。既定（`false`）では何も作りません。

| 資源 | 条件 | 意味 |
| --- | --- | --- |
| `google_logging_metric.health_alert` と `google_monitoring_alert_policy.health_alert` | ログ名 `projects/<project>/logs/mypage-metadata-cleanup-health`、`resource.type = cloud_run_job`、`jsonPayload.alert = true` のエントリ数が 0 を超える | 健全性シグナルの警告（`never_succeeded`・`run_failed`・`stale_heartbeat`・`retention_deadline` など）。Job 名と `reason` ごとに分けて通知します |
| `google_monitoring_alert_policy.execution_failed` | `run.googleapis.com/job/completed_execution_count` の `result` が `succeeded` 以外（2 つの Job、環境のリージョン） | Job の実行の失敗。タイムアウト・終了コード 1・取り消しを含みます。沈黙の条件（`succeeded` の不在）の補集合にして、失敗の値の綴りに依存しません |
| `google_monitoring_alert_policy.missing_success["health"]` | `health` の `result = succeeded` の実行が 13 時間ない（`condition_absent`） | 監視の沈黙。6 時間ごとの実行を 1 回落としても通知せず、2 回続けて落ちると通知します。回復（成功の再開）も通知します |
| `google_monitoring_alert_policy.missing_success["cleanup"]` | `run` の `result = succeeded` の実行が 23.5 時間ない（`condition_absent`） | 削除の沈黙。健全性の判定（23 時間）とは別の経路で、日次の削除が止まったことを検知します。回復も通知します |

設計の理由は次のとおりです。

- **沈黙の検知に Job の組み込み指標を使う**: Scheduler の停止や起動権限の欠落ではログも失敗も出ません。`health` は Cloud Logging への書き込みが受理されなかった場合に終了コード 1 で終わるため、`succeeded` の実行は「監視が動き、シグナルが受理された」ことを意味します。標準出力の結果行は数えません。
- **警告にはログベースの指標を使う**: ログ一致のアラート（`condition_matched_log`）は、作成に `logging.notificationRules.create` を必要とします。通常の Plan/Apply 用カスタムロールにはこの権限がありません。ログベースの指標（`logging.logMetrics.*`）とアラートポリシー（`monitoring.alertPolicies.*`）は通常の Apply 用ロールの範囲にあるため、権限を広げずに作れます。
- **出来事のアラートを毎回通知する**: 失敗と警告の条件は、10 分の移動合計が 0 を超える状態を 60 秒続けたときに成立します。データが途切れると閉じる設定（`EVALUATION_MISSING_DATA_INACTIVE`、自動クローズ 30 分）にしているため、次の失敗や警告でもう一度通知します。出来事のアラートは開始だけを通知し、閉じたことは通知しません（閉じるのは回復ではなく、データが途切れたためです）。沈黙のアラートは開始と回復の両方を通知します。
- **不在の枠の上限**: 不在の条件の枠は最大 23.5 時間、整列の期間との合計は最大 25 時間です（Cloud Monitoring の制限）。

## 有効にする条件と順序

- 最初の `run` が成功するまで、`health` は `never_succeeded` を警告します。有効化は、その環境で最初の `run` が成功した後に行います。
- 不在の条件は、ポリシーを作成・変更した後に対象の時系列へ 1 点以上書き込まれてから評価が始まります。それまでに Job が止まっても通知されないため、有効化の手順では両 Job の Apply 後の成功を期限付きで確かめます。
- 削除（DELETED）された Job の指標は不在の評価から外れます。Job の削除や改名は、このモジュールの Job 名と合わせてレビューしてください。
- 通知先は、同じ project で Terraform が所有する通知先だけを受け付けます（`precondition`）。このモジュールは通知先を作りません。

root 側の有効化の入力と手順は [GCP Terraform の README](../../README.md#mypage-メタデータ削除のアラート) を参照してください。

## 検証

`python3 -B infra/gcp/tests/test_mypage_metadata_cleanup_alerts.py` が、このモジュールの mock plan（`tests/contract.tftest.hcl`）と DEV root の結線を検証し、作成の Plan が通常経路の検査を通ることを確かめます。本番 root の結線は `infra/gcp/tests/test_production_readiness.py` が検証します。どちらも資格情報を使わない mock で、宣言した条件・通知先・通常経路の検査の結果を確かめます。実際の指標の値、アラートの発火、メールの到達は、[有効化の手順](../../README.md#mypage-メタデータ削除のアラート)で確かめます。
