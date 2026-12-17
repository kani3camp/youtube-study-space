# MyPage の検証の責任分担と整理方針（Lean 化）

> [!NOTE]
> この文書は MyPage の実装・検証範囲の整理（Lean 化）の方針と、検証責任の分担をまとめたものです。実環境への配備や一般公開の承認を示すものではありません。

## 整理の方針

- 目的: 現在の基本表示と安全な人的プライバシー運用に必要な実装・検証だけを保守対象に残します。
- 維持する不変条件: fresh YouTube OAuth によるチャンネル UID 識別、Firebase Auth / App Check、IDOR 拒否、ServiceAccessControl（SAC）の独立理由と fail-closed、削除中の再生成防止、古いレスポンスの破棄、7 暦日削除と再開可能性、環境分離、秘密情報の非公開。
- 対象外（Non-goals）: 本番配備・実データ削除・一般公開承認、および Premium 機能・詳細分析・管理画面 UI。

---

## 維持する境界と検証の責任分担

MyPage 専用 FSL は実装 conformance 未接続のため撤去し、以下の実装テストで各リスクを担保しています（既存の `SeatSession` conformance と `SeatAllocation` モデルは維持）。

| リスク（Failure mode） | 主な検証層 |
| --- | --- |
| OAuth 目的混同・二重 consume・発行中の失効 | Go `auth` / `support auth` / `access` Emulator integration |
| ログアウト・UID 変更・`pagehide` 後の旧レスポンス復活 | Vitest `memory` / `runtime` |
| `moderation` / `privacyDeletion` の独立性・古い許可の再使用 | `serviceaccess` unit / Firestore integration |
| ブラウザからサーバー専用データへのアクセス | Firestore Rules allow / deny |
| 削除対象の取り違え・部分更新・古い世代での再開 | Firestore transaction integration・checkpoint unit |
| Auth UID の再作成・停止/再開確認の欠落 | `current-store` integration |
| BigQuery の ACK 消失・SQL 対象混入・削除後の残存 | 実 SDK を使うローカル HTTP 試験・パラメータ / `COUNT` 再読 |

- App Check の扱い: 公式 Admin Go SDK へ委譲し、SDK が検証しない正確な `issuer` / project number / Web App ID / `iat` や claim 型 panic の安全な拒否だけを薄いラッパーで補っています（起動時 JWKS 取得と鍵更新の実可用性は実環境での確認事項です）。

---

## 削除運用であえて残した設計

詳細は [削除手順書](support-delete.md) と [人的 Privacy 運用](support-operator.md) を参照してください。

- 固定 29 checkpoint と短い実行ループ: ストアごとの削除 → 再確認、停止 → drain → 再開の位置を保持し、ACK 消失時に先頭から新規データを再削除しないようにしています（任意のワークフロー登録機能は持ちません）。
- checkpoint ファイルの owner 保持と排他ロック: 同一ファイルの二重起動を拒否し、別ファイルによる横入りもストア側の owner 照合で停止させます。消失・破損時は全旧実行の停止を確認する所有者回復まで保護を解除しません。
- owner / revision / generation / CAS と証跡結合: SAC 変更や別実行からの割り込みを検出し、保護解除を最終トランザクションで確定します。
- Auth creation timestamp の一時記録: 削除後に同じ UID で再作成されたアカウントを古い削除実行へ巻き込まないようにします（最終トランザクションで消去）。
- 手動確認項目: SDK で個別削除や不存在を証明できない実コピーおよび全ランタイムは、合成アダプターで完了済みとみなさず、所有者による手動確認項目として残します。
- 本番ロールバックの方針: 削除済みデータの復元ではなく、既知サービスリビジョンへの復帰、writer 停止、`privacyDeletion` 維持、同一 checkpoint からの前進復旧を組み合わせます。

---

## Terraform と CI の整理

- Terraform: provider が返す computed 属性全体の独自 allowlist を撤去し、型の妥当性は Terraform 本体の validate / mock test / plan に委ねつつ、重要な宣言値・許可リソース操作・State owner・保存済み Plan の HMAC 照合に集中しています。
- CI: 通常の MyPage 変更では元から FSL ジョブを動かしていないためルーティングは広げず、`mypage` ビルド内の `tsc` と重複していた Typecheck ステップを削除しました。

---

## 公開前に残っている実環境での確認事項と Phase 2

- 実環境での確認事項: DEV の fresh OAuth / App Check / Hosting 実経路、鍵更新可用性、Canon S01 / S04、原記録と集計結果の実データ照合、モニター / OBS 認証、費用と監視通知、D02 / D03・ログイン不要の人的窓口と返信到達、backup / vendor / log 棚卸し、最小 IAM、7 暦日削除と本番ロールバックの実受入。
- Phase 2 での再設計: 詳細履歴・Premium 分析、アプリ内プライバシー受付/返信、複数運用者向け OIDC / UI は仕様確定時に一から再設計します（撤去した独自フレームワークや FSL をそのまま戻す前提にはしません）。
