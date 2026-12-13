# 生ライブチャット履歴アーカイブの廃止（現行仕様と再出現時の確認手順）

YouTube の生ライブチャット（`live-chat-history`）は永続保存しません。チャットコマンドの処理とモデレーションはメモリ上で行い、Study Space の業務データ（`users`・座席・work segment・作業時間・RP・注文・activity・membership）は従来どおり保持します。生チャットから新しい作業履歴を生成することもしません。

---

## 対象環境

| 環境 | GCP プロジェクト | Firestore エクスポートバケット |
| --- | --- | --- |
| `development` | `test-youtube-study-space` | `firestore-backup-test-youtube-study-space` |
| `production` | `youtube-study-space` | `firestore-backup-youtube-study-space` |

---

## 維持する不変条件

- **書き込み元がない**: Bot は生チャットを Firestore に書き込みません。リポジトリには `live-chat-history` へ書き込む API 自体を置きません。
- **Firestore は短期保持だけ**: 日次バッチは `collection-history-retention-days` より古い `live-chat-history` を削除し続けます。古い Bot などが再び書き込んだ場合の保険です。
- **BigQuery へ送らない**: 日次転送の対象は `user-activities` と `order-history` だけです。`shouldArchiveCollectionToBigQuery` は `live-chat-history` を常に拒否し、テストで固定しています。`firestore_export.live-chat-history` テーブルは撤去済みで、再作成しません。
- **GCS エクスポートに含めない**: 日次 Firestore エクスポートの対象は `users` / `user-activities` / `order-history` だけです。エクスポート先のバケット・`firestore_export` データセット・エクスポート用の Scheduler / Function / topic は業務データと共用なので、削除しません。
- **専用インデックスを置かない**: `firebase/firestore.indexes.json` に `live-chat-history` の複合インデックスを定義しません。MyPage の削除・dry-run が行う `author-channel-id` の一致検索は、単一フィールドのインデックスで足ります。
- **秘密・生情報を公開しない**: 認証情報 JSON とそのパス、生のオブジェクト名一覧、チャット本文はコミットや公開ログに出しません。

---

## 再出現の確認（read-only）

`system/` ディレクトリで、`.env` の `CREDENTIAL_FILE_LOCATION` に対象環境の認証情報を指定して実行します。`raw-chat-drain-audit` と `privacy-gcs-admin preview` は、認証情報のプロジェクトと引数で渡したプロジェクトが一致するかを照合します。`privacy-retention-audit` は引数を取らないので、出力の `config.project_id` が対象環境と一致することを確認してから結果を読みます。

```sh
go run ./cmd/raw-chat-drain-audit <environment> <project-id>
go run ./cmd/privacy-gcs-admin preview <environment> <project-id> <bucket>
go run ./cmd/privacy-retention-audit
```

| 確認項目 | 期待値 |
| --- | --- |
| `raw-chat-drain-audit` | `total_rows=0`, `drained=true` |
| `privacy-gcs-admin preview` | `raw_chat_absent=true`（Firestore raw 0 件、raw を含むスナップショット 0 件、versioning 無効、最新エクスポートが 72 時間以内） |
| `privacy-retention-audit` | `config.project_id` が対象環境と一致し、`bigquery.table_exists=false` |

`privacy-gcs-admin preview` が見るのは live の名前空間だけで、soft delete 中のオブジェクトは見ません。soft delete 側を確認するときは、閲覧権限で認証して `gcloud storage ls --soft-deleted 'gs://<bucket>/**'` を実行し、`/kind_live-chat-history/` を含むオブジェクトを数えます。

GCP 上の関連リソースの棚卸しには、`scripts/gcp/raw-chat-resource-inventory.sh <environment> <project-id>` を使います（read-only）。結果は公開せず、`dedicated` / `shared` / `uncertain` に分類します。共有リソースと、帰属が分からないリソースや IAM は削除しません。

---

## 再出現した場合

1. 書き込み元（古い Bot、手動ランナー、エクスポート設定の変更など）を特定して止めます。
2. 対応方針を Issue に記録し、削除などの処置はオーナーの個別承認を得てから行います。このリポジトリには、GCS / BigQuery の生チャットを削除するコマンドを置いていません。
3. GCS のエクスポートは業務データと混在している場合があります。その場合は、次の条件で処置を決めます。
   - raw kind だけの部分削除やバケット全体への短期ライフサイクルは使わず、削除する場合は最上位スナップショットプレフィックス全体を単位にする
   - バケットの retention・hold を外さない
   - 失う業務バックアップの範囲、新しいクリーンなスナップショットの有無、費用（早期削除料金・soft delete 保持）を確認してから承認を得る

   `privacy-gcs-admin preview` の `candidate_*` / `retained_*` / `held_*` / `next_raw_chat_deletable_at` は、その判断材料に使えます。
