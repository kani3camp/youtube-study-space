# GCS の raw チャットを含むスナップショット削除手順

[廃止 Runbook](raw-live-chat-archive-retirement-runbook.md) における GCS 操作の追加条件をまとめた手順書です。

> [!IMPORTANT]
> 混合 Firestore エクスポートには `live-chat-history` だけでなく `users` / `user-activities` / `order-history` も含まれるため、raw kind だけの部分削除やバケット全体への短期ライフサイクルは使いません。削除対象は raw を含む **最上位スナップショットプレフィックス全体** であり、その中の古い業務データバックアップも同時に失われます（新しいクリーンなスナップショットと共有エクスポート基盤は維持します）。

---

## Apply 前の必須条件

1. 対象環境の照合: 環境・認証プロジェクト・バケット設定を毎回照合します（DEV の観測結果を PROD へ流用しません）。
2. 流入停止の確認: 配備済みの producer / export と定期実行コレクションを確認し、raw データの再流入や予期しない再配備がないことを確認します。
3. クリーン世代の確認: 事前の読み取り専用 `preview` で、Firestore raw が `0` 件、バケットの versioning が無効、最後の raw スナップショットより新しいクリーンなスナップショットが 7 世代以上、最新エクスポートが 72 時間以内であることを確認します。
4. オブジェクト属性の棚卸し: バケットの location / storage class / soft delete / retention / lock、および全候補オブジェクトの generation・retention expiration・temporary/event hold・object retention 設定を非公開棚卸しに固定し、プレフィックス内の **すべてのオブジェクト** が削除可能（eligible）であることを確認します（候補の選定は `preview` が自動で行い、この棚卸しはその判定根拠の記録に使います）。
5. 復元可能性と費用レビュー: クリーンなスナップショットから復元できること、失う古いバックアップの範囲、復旧経路、完全削除（hard-delete）時期、リクエスト費用・soft-delete 保管費・COLDLINE 早期削除費用をレビューし、別途削除承認を得ます（Production の COLDLINE / 93 日保持は維持し、個々の実メタデータから判定します。retention 経過だけで storage-class 料金がなくなると仮定しないでください）。

> [!NOTE]
> `privacy-gcs-admin` は削除をウェーブ（wave）単位で行います。raw を含むプレフィックスのうち、**すべてのオブジェクト**が temporary / event-based hold を持たず、バケット retention（作成時刻 + 保持期間）・サーバー報告の retention expiration・object retention のいずれも 1 時間の時計ずれ余裕を含めて満了しているものだけを今回の候補にします。1 つでも条件を満たさないオブジェクトを含むプレフィックスは丸ごと次のウェーブへ残し、hold や retention 設定は変更しません。

ツールが検証しないもの（スナップショットの完全性・復元可能性・失う古いバックアップの範囲・費用承認）は、引き続き前節の条件として人間が確認します。

`preview` の主な出力:

| 項目 | 意味 |
| --- | --- |
| `candidate_raw_chat_snapshot_prefixes` / `candidate_object_count` / `candidate_bytes` | 今回のウェーブで削除するプレフィックス・オブジェクト・バイト数 |
| `oldest_candidate_prefix` / `newest_candidate_prefix` | 今回のウェーブの範囲 |
| `candidate_set_sha256` | 候補オブジェクト全件の名前・generation・サイズのダイジェスト（先頭 16 桁が確認トークンに入ります） |
| `retained_raw_chat_snapshot_prefixes` / `held_raw_chat_snapshot_prefixes` | retention 未満了 / hold のため今回残す raw プレフィックス数（hold は時間経過では外れないため、残る場合は原因を確認します） |
| `incomplete_metadata_raw_chat_snapshot_prefixes` | 作成時刻などのメタデータが欠けて判定できない raw プレフィックス数（1 件でもあれば `ready_to_apply=false`） |
| `next_raw_chat_deletable_at` / `last_raw_chat_deletable_at` | retention のため今回残る raw プレフィックスが最初に / 最後に候補になる時刻（秒単位に切り上げ。hold 中や判定できないものは含みません） |
| `candidate_storage_class_objects` / `candidate_early_deletion_objects` | 候補のストレージクラス別件数と、最低保存期間（NEARLINE 30 日 / COLDLINE 90 日 / ARCHIVE 365 日）未満のため早期削除料金がかかる件数（作成時刻基準の見積もり） |
| `bucket_retention_period` / `bucket_retention_locked` / `object_retention_mode` / `bucket_storage_class` | バケットの保持・ストレージ設定 |

---

## ガード付きコマンドの実行

`system/` ディレクトリから、[対象と実行境界](raw-live-chat-archive-retirement-runbook.md#対象と実行境界) の値を明示して実行します。

```sh
# 読み取り専用の事前確認（raw 件数・今回のウェーブの候補数・残る raw 数・クリーン世代数・安全性チェック・確認トークンを出力）
go run ./cmd/privacy-gcs-admin preview <environment> <project-id> <bucket>
```

前節の追加条件と人間の承認がすべて揃った場合のみ、直前の `preview` 出力値を使って適用します（本番環境では `--allow-production` も必須）。

```sh
go run ./cmd/privacy-gcs-admin apply \
  <environment> <project-id> <bucket> \
  --expected-prefixes <preview-count> \
  --expected-objects <preview-count> \
  --confirm '<exact-preview-token>'
```

実行時は直前に再スキャンし、候補のプレフィックス数・オブジェクト数・確認トークン（ウェーブの範囲・残る raw 数・候補オブジェクト集合のダイジェストを含む）のいずれかが `preview` と異なるか、安全性チェック（Firestore raw 0 件・versioning 無効・メタデータ完全・7 世代以上のクリーン世代・最新スナップショット 72 時間以内）を満たさなくなっていたら停止します。

削除はプレフィックスを 1 つずつ完結させ、各プレフィックス内では non-raw オブジェクトを先に削除して raw マーカーを最後まで残します。各オブジェクトはスキャンした generation がまだ live の場合だけ削除し（スキャン後に上書きされたオブジェクトは precondition 失敗として停止）、generation のないオブジェクトは削除しません。失敗したプレフィックスで停止して後続のプレフィックスには進まないため、部分的に壊れるのは最大 1 プレフィックスで、そのプレフィックスも raw マーカーが残る限り次の `preview` で再発見されます。削除後は、ウェーブのプレフィックスに live オブジェクトが残っていないことと、live の raw プレフィックス集合がウェーブ外の raw プレフィックス集合と完全に一致することを確認し、一致しなければ失敗として終了します。apply 出力の `post_check` は次のウェーブの承認には使えません（確認トークンを出さず `ready_to_apply=false` 固定）。

production のように retention がある環境では、retention 中のプレフィックスが候補から外れるため、1 回の apply で raw がすべて消えるとは限りません。`next_raw_chat_deletable_at` 以降に改めて `preview` から実行し、raw プレフィックスが 0 件になるまでウェーブを繰り返します（ウェーブごとに前節の条件と承認を確認します）。

---

## 結果の確認と記録

- 削除状態の区別: 本番名前空間から raw プレフィックスが消えた状態（live 削除成功）と、バケットの実メタデータ上の soft-delete 期間経過による完全削除（hard deletion）を区別して記録します。`preview` で raw プレフィックスが 0 件なら削除を繰り返しません。
- 公開記録の範囲: 公開記録には集約件数・バイト数、eligibility 範囲、保持バックアップのカバー範囲、費用、非公開マニフェスト参照のみを残し、生オブジェクト名・設定全文・トークン・業務データは公開ログや成果物に出しません。
- 移行完了後は一時的な `DELETE` 機能を撤去します（一般のバックアップ保持ポリシーは raw アーカイブ廃止とは独立して管理します）。
