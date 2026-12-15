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
- **MyPage の削除は生テーブルの不存在を確認してから完了する**: BigQuery の削除ステップは `live-chat-history` を削除対象にしません。代わりに、inspect と削除のどちらでも、先に `firestore_export` データセットのメタデータが読めることと、`live-chat-history` テーブルのメタデータが 404 になることを確認します。テーブルが存在する場合（`ErrRawLiveChatTableReappeared`）、または確認がエラーになった場合（403 などは `ErrRawLiveChatTableUnverified`）は、ステップを完了させずに停止します。データセットが 404 のときもテーブルの不存在とはみなさず、停止します。`--execute` の前の事前確認は [MyPage の削除手順](../mypage/support-delete.md#初回実行前の準備) にあります。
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

`privacy-retention-audit` は BigQuery の `live-chat-history` テーブルのメタデータが読めた時点で、テーブルが存在すると判定します。その後の行集計が失敗した場合（再作成されたテーブルに `published_at` がない場合など）も、エラーメッセージに `reappeared` を含めて終了コード 1 で止まります。このときも再出現として扱います。

### GCS の soft delete 中オブジェクト

`privacy-gcs-admin preview` が見るのは live の名前空間だけで、soft delete 中のオブジェクトは見ません。soft delete 側は、閲覧権限で認証して次の手順で数えます。オブジェクト名の一覧は公開しないため、一時ファイルに書き出して件数だけを読み、確認後に削除します。

```sh
(
  incomplete() { echo "listing incomplete: $1; raw soft-deleted objects are NOT confirmed absent" >&2; exit "$2"; }
  listing="$(mktemp)" || incomplete "mktemp failed" 1
  trap 'rm -f "$listing"' EXIT
  trap 'incomplete "interrupted" 130' INT
  trap 'incomplete "terminated" 143' TERM
  gcloud storage ls --soft-deleted --exhaustive 'gs://<bucket>/**' >"$listing" ||
    incomplete "gcloud storage ls failed" 1
  count="$(awk '/\/kind_live-chat-history\// { n++ } END { print n + 0 }' "$listing")" ||
    incomplete "counting failed" 1
  case "$count" in
    '' | *[!0-9]*) incomplete "count is not a number" 1 ;;
  esac
  echo "listing complete: ${count} raw objects"
)
```

- サブシェルの `EXIT` trap で、どの終わり方でも一時ファイルを削除します。
- 列挙・集計の失敗、件数が数値でない場合、`INT` / `TERM` を受けた場合は、`listing incomplete: ...` を標準エラーに出し、非ゼロで終了します。
- `listing complete: N raw objects` は、列挙と集計がどちらも成功し、件数が数値として取れたときだけ出力します（終了コード 0）。
- 0 件の場合も、`awk` で数えているので終了コードは 0 です。
- soft delete 中のオブジェクトを列挙する API は、途中で空のページを返すことがあります。`--exhaustive` を付けないと、空ページ以降のページを読み飛ばすおそれがあります。
- **終了コード 0 で `listing complete:` が出たときだけ**、出力した件数を結果として採用します。`0 raw objects` なら、soft delete 中の raw オブジェクトは 0 件です。
- 終了コードが 0 以外のとき、または中断・タイムアウトしたときは、件数を判定しません。権限エラーや一時的な失敗のほか、一致するオブジェクトが 1 件もなくて終了する場合も、このコマンドだけでは 0 件と確認できないものとして扱います。この場合は再実行するか、`privacy-retention-audit` の出力で次の条件が**すべて**成り立つことを確認します。

  | 項目 | 条件 |
  | --- | --- |
  | `config.project_id` / `gcs.bucket_name` | 対象環境のプロジェクトと、確認したいバケットに一致する |
  | `gcs.attributes_inspection_error` | 空である（バケット属性を読めなかった場合、一覧の取得は行われていない） |
  | `gcs.objects.soft_deleted_listing_complete` | `true`（soft delete 中のオブジェクトの一覧を最後まで取得できた） |
  | `gcs.objects.soft_deleted_list_error` | 空である |
  | `gcs.objects.soft_deleted_object_count` | `0`（kind を問わず soft delete 中のオブジェクトが 0 件） |

  どちらも成立しない場合は、確認できていない状態として記録します。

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
