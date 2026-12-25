# 現行ストアの Privacy 削除 CLI

この手順は、所有者が非公開の端末から個人データ削除を実施するためのものです。

> [!IMPORTANT]
> コードのマージやローカル試験は、実データ削除の承認や実環境受入の根拠にはなりません。受付から **7 暦日** の期限は、OAuth のやり直しや再試行で延長しないでください。

---

## 実装と確認の分担

`cmd/mypage-support-delete` は `--execute` を付けた場合のみ、所有者の既存 ADC / GCP IAM で固定プロジェクトへ接続します（実行用の新しい権限・SA・Operator OIDC は作りません）。

| 対象 | 処理内容と確認ポイント |
| --- | --- |
| 確認済み SupportRequest | 初回 Acquire で受付 ID・索引・OAuth 参照・確認情報とその形式を照合します。その結び付けを保持する実行 checkpoint、proof claim、`privacyDeletion` を同じトランザクションで確保します |
| Firestore | 現行の固定コレクションを直接操作します。対象クエリの先頭ページを繰り返し削除し、各ページで所有者・世代を照合して完了前に全ストアを再読み取りします |
| Firebase Auth | チャンネル ID と同じ UID のみを対象にします。`cutoff`（`privacyDeletion` を有効にした時刻）から 65 分たつまでは始めず、`MANUAL_GATE_REQUIRED` で止まります。無効化前に creation timestamp を保存して別アカウント生成（re-incarnation）の混入を防ぎ、削除後に不存在を再読み取りして確認します |
| BigQuery | 固定 `firestore_export` の 2 テーブル（`user-activity-history` / `order-history`）と `tmp` のみを対象にします。メタデータで存在・所有フィールドを確認し、パラメータ化 `DELETE`、安定ジョブ ID による ACK 消失照合、`COUNT` による対象 0 件確認を行います。前のジョブが失敗で終わったと確認できた場合だけ、番号付きの新しいジョブ ID で送り直します（[BigQuery ジョブの失敗と再実行](#bigquery-ジョブの失敗と再実行)）。廃止済みの `live-chat-history` は削除対象にせず、先にメタデータで不存在（404）を確認します。テーブルが存在する場合や確認がエラーになる場合（403 など）は、このステップを完了させずに停止します |
| Writer / BFF キャッシュ | 所有者が全実行系の停止・完了待ち（drain）、キャッシュ破棄、古いキュー・import・restore の排除を実確認し、非公開の確認記録に残します |
| Legacy / Backup / Vendor / Log | 自動削除済みとみなさず、所有者が実棚卸しと処置を行ってスコープ別の非公開記録へ参照を残します（未確認の `unknown` がある場合は停止） |

`supportdelete.Engine` は固定 29 checkpoint を順番に実行する短いループであり、任意のワークフロー登録機能や旧合成ストアは撤去済みです。

---

## 初回実行前の準備

1. [人的 Privacy 運用](support-operator.md) で受付を記録し、同じ目的・チャンネルの fresh YouTube OAuth を確認します（通常の Firebase セッションでは代用しません）。確認時に保存された受付内の確認記録を初回 checkpoint の確保に使います。旧形式の受付は消費済み OAuth が残っている間だけ照合できます。消去済みの旧受付は初回開始を停止します。既存のチャレンジ再発行や受付復旧は本人確認前の受付が対象です。
   - 初回 checkpoint の確保には、対象チャンネルの受付が今回の 1 件だけであることが必要です。満たさない場合は競合として断り、checkpoint・proof claim・`privacyDeletion` を書きません。初回確保の前に、関連する OAuth 試行の帰属も確認します。
2. 対象環境・認証プロジェクト・チャンネル・`request` / `proof` / `execution` 参照を非公開に照合します（DEV は `test-youtube-study-space`、Production は `youtube-study-space`。認証情報ファイル・エミュレーター・矛盾するプロジェクト指定は CLI が拒否します）。
3. [削除対象一覧](support-delete-inventory.md) をもとに、稼働中リビジョン/インスタンス、配信 PC の Bot、AWS Batch / SFN、手動 runner、export / restore、ベンダー側のコピーを調査します（旧合成 checkpoint が実環境に存在しないことも配備前に確認します）。
4. パーミッション `0600` の通常ファイルにマニフェストを保存します（`schemaVersion: 1`、`operation: delete`、`target`、`requestRef`、`executionRef`、`proofRef`、同値の `confirmation` を設定。UID や参照を CLI 引数・公開ログ・PR に貼らないでください）。`proofRef` は、[受付元と確認結果の照合](support-operator.md#受付元と確認結果の照合)で一致したものだけを記入します。この照合と、[同じチャンネルの別の受付](#同じチャンネルの別の受付)の確認が済むまで `--execute` しません。
5. `--execute` の前に、実行と同じ所有者の ADC で BigQuery を事前確認します。`firestore_export` データセットのメタデータが `200`、廃止済みの `live-chat-history` テーブルのメタデータが `404` であることを確かめます。所有者 ADC には、データセットのメタデータ取得権限に加え、データセットまたはプロジェクトのレベルで `bigquery.tables.get` が必要です（ないとテーブル確認が `403` になり、BigQuery ステップは完了せずに停止します）。`curl` には `-q` を最初の引数として付け、既定の設定ファイル（`~/.curlrc` など）を読ませません。設定に `verbose` などがあると、アクセストークンが標準エラーに出るためです。テーブルが `200` の場合は実行せず、[生ライブチャット履歴アーカイブの廃止](../privacy/raw-live-chat-archive-retirement-runbook.md#再出現した場合) の手順に従います。

```sh
# 対象環境のプロジェクト ID を指定。トークンはコマンド引数に出さず、標準入力からヘッダーとして渡す
# -q（必ず最初の引数）で ~/.curlrc などの既定の設定を読まない。設定に verbose などがあると、-sS でもトークン入りのヘッダーが標準エラーに出るため
project=test-youtube-study-space
base="https://bigquery.googleapis.com/bigquery/v2/projects/${project}/datasets/firestore_export"
gcloud auth application-default print-access-token | sed 's/^/Authorization: Bearer /' |
  curl -q -sS -o /dev/null -w 'dataset: %{http_code}\n' -H @- "${base}"                          # 200 であること
gcloud auth application-default print-access-token | sed 's/^/Authorization: Bearer /' |
  curl -q -sS -o /dev/null -w 'live-chat-history: %{http_code}\n' -H @- "${base}/tables/live-chat-history"  # 404 であること
```


```sh
# system/ で実行（既定の plan モードは ADC 探索・読み取り・変更を行いません）
MYPAGE_ENVIRONMENT=development GOOGLE_CLOUD_PROJECT=test-youtube-study-space \
  go run ./cmd/mypage-support-delete --manifest /private/path/request.json

# 初回実行（privacyDeletion と checkpoint を確保し、確認条件が未設定なら MANUAL_GATE_REQUIRED で停止）
MYPAGE_ENVIRONMENT=development GOOGLE_CLOUD_PROJECT=test-youtube-study-space \
  go run ./cmd/mypage-support-delete --manifest /private/path/request.json \
  --execute --checkpoint /private/path/checkpoint.json
```

※Production 環境では環境変数・プロジェクトの両方を本番用に切り替え、`--allow-production` を追加します（これは操作意図の確認であり、対象データやバックアップの削除承認そのものではありません）。

### 同じチャンネルの別の受付

初回の `--execute` の前に 1〜6 を、checkpoint を確保した後に 7・8 を確かめます。Firestore は読むだけにします。

1. 受付 CLI の `create`・`recover` を新しく起動せず、実行中の処理の終了を確かめます。停止は writer の再開まで続けます。窓口での依頼の受領と期限の管理は止めません。
2. 次の条件で検索します。
   - `support-requests`: `targetChannel` が対象チャンネル
   - `oauth-transactions`: `channel.channelId` が対象チャンネル、`support.requestRef` が今回の受付参照、`support.requestId` が今回の依頼 ID（別々に検索）
   - `oauth-transactions`（チャンネルの条件なし）: `purpose` が `support` で、`status` が `pending` か `processing`（別々に検索）
   - `support-delete-executions`: `selector.target.channelID` が対象チャンネル
3. 見つかった文書を次のように分けます。
   - 今回の依頼: 今回の受付と、`support.requestRef`・`support.requestId` の両方が今回の受付に一致する試行。
   - 通常ログイン: `support` が null か未設定で、`purpose` が `login`・未設定・空文字のどれかの `oauth-transactions`。削除処理の対象なので、開始の妨げにしません。
   - 未確定: チャンネルの条件なしの検索で見つかり、今回以外の受付に属する試行。6 に従います。
   - 別の受付: 今回以外の受付、それに属する試行（未確定を除く）、今回以外の実行。
   - 不明: 上のどれとも確定できないもの。`support.requestRef` と `support.requestId` の片方だけが一致するものや、`purpose` が null のものを含みます。
4. 別の受付があれば、受付ごとに次の関連文書を調べ、非公開の記録と照合して、対応済み・重複・本人確認前・実行中のどれかを記録します。
   - `support-request-ids`・`support-challenges`: `requestRef`
   - `oauth-transactions`: 受付の `oauthTransactionId`（文書 ID）、`support.requestRef`、`support.requestId`
   - `support-delete-executions`: `selector.requestRef`
   - `support-delete-proof-claims`: `requestRef`、受付の `proofRef`（文書 ID）
5. 別の受付か不明なものが 1 件でもあれば、初回の `--execute` を始めずに保留し、所有者の判断を仰ぎます。受付 CLI には受付を閉じる・取り除く操作がないため、文書を手で消しません。実行中の受付は、文書も利用停止も変えずに引き継ぎます。所有者が承認した整理のあとは、2 からやり直します。
6. 発行済みのリンクによる本人確認は、受付 CLI を止めている間も進みます。未確定の試行は、対象チャンネルがまだ決まっていないため、終わるか `expiresAt` を過ぎるまで待ちます。そのうえで初回の `--execute` の直前に 2 と 3 をもう一度行い、別の受付・不明なもの・期限内の未確定の試行がないことを確かめます。
7. 初回の `--execute` で checkpoint を確保し、全 writer の停止と開始済み処理の終了を確かめたら、消去に進む次の `--execute`（`--gates` を付けるもの）の前に、2 と 3 を必ずもう一度行います。期限内の未確定の試行は、6 と同じように待ってから検索し直します。`support-delete-executions` は、文書 ID が今回の `executionRef` で、`selector` が保存済みの checkpoint と一致するものだけを今回の実行として扱います。
8. 初回の `--execute` の後に別の受付か不明なものが見つかった場合は、次の `--execute` を始めず、利用停止も解除せずに、所有者の判断を仰ぎます。

元の受付時刻と 7 暦日の期限（`deleteBy`）は、保留・整理・再検索では変えません。受付を記録する時点でも別の受付を確かめ、間に合わないおそれがあれば期限の前に所有者へ引き継ぎます。

---

## 所有者Gate

最初の `--execute` で `privacyDeletion` を有効にした後、65 分待ってから writer を止め、`gates.json` を作って再実行します。発行済みのログイン用トークン（Custom Token）は 1 時間有効で、API を止めても使えるため、切れる前に Firebase の利用者を消すと作り直されることがあります。`privacyDeletion` が有効な間は新しいトークンを渡さないので、この間に MyPage や Bot を止めておく必要はありません。ただし、受付の作成とチャレンジの再発行は、最初の `--execute` の前から writer の再開まで止めます。保護だけでは防げず、待っている間に別の受付ができると、消去へ進めなくなるためです。`cutoff` は checkpoint ファイルで確かめます。

この待機も、受付から 7 暦日の期限に含まれます。最初の `--execute`（保護の開始）は、遅くとも次の時刻までに行います。

> 期限（受付 + 168 時間）− 待機 65 分 − 残りの作業の見込み − やり直しの余裕

- 残りの作業は、writer の停止と終了の確認、`gates.json` の確認項目、削除と再読み取り、writer の再開です。準備の調査で見込みを出します。見込みが立たないときは、期限の 24 時間前までに始めます。
- すでにこの時刻を過ぎている、または途中で足りなくなると分かったときは、その時点ですぐに運営者へ、期限・今の段階・残りの作業を知らせます。間に合わないことを理由に、待機や確認を省いたり、削除を止めたりしません。

checkpoint の `selector` / `generation` / `cutoff` を完全一致で転記した `0600` JSON を作成し、`OwnerDeletionGates` スキーマで実測・確認結果を記録します（ファイル内の宣言だけを第三者検証や自動削除の証拠として公開しないでください）。

- `expiresAt`: 現在から 1 時間以内の期限（期限や世代が変わった場合は実状態を再確認）。
- `writersStoppedAt`: MyPage（mint / metadata / flight）、Bot、Batch、受付作成・チャレンジ再発行などの手動処理、import、Auth 作成を含む全 writer を停止し、開始済み処理の終了を確認した時刻。
- `cachePurgedAt`: 全 BFF インスタンス/リビジョンのキャッシュを破棄した時刻（保護開始後のインスタンス再起動と実行中処理の終了確認を用い、旧リビジョンを再稼働させない）。
- `restoreExcludedAt`: 古いキュー、スナップショット、copy / import / restore が対象を再生成しないことを確認した時刻（停止確認の 3 時刻は `cutoff` 以降にします。[消去の後に対象が見つかった場合](#消去の後に対象が見つかった場合)は、見つけた時刻より後にします）。
- `manual`: `legacy-mappings`、`backups-exports`、`derived-vendor`、`platform-logs` の各項目について、`status`（`completed` または不存在を確認した `absent`）、64 桁 16 進数の非公開 `evidenceRef`、`cutoff` 以降の `observedAt` を記録します（未確認なら `unknown` のまま停止）。[消去の後に対象が見つかった場合](#消去の後に対象が見つかった場合)は、4 項目すべてを確かめ直し、見つけた時刻より後の `observedAt` にします。
  - `legacy-mappings` の `absent` は、チャンネル UID 以外の旧 UID・テナント・共有アカウントが存在しないことまで含みます（存在した場合はこの CLI で推測削除せず、同じ依頼と期限のもとで別途帰属確認と処置を行います）。
- `writersResumedAt`: `resume` 段階に到達するまでは未設定/ゼロを必須とします（非ゼロなら副作用の前に拒否）。全 `inspect` 完了後に CLI が `resume` Gate で停止したことを checkpoint で確認し、古いジョブやキューを破棄した状態で writer を再開・照合した時刻（checkpoint 更新時刻以降）を記録します（早期再開が判明した場合は時刻だけ書き換えず、全 writer の停止・drain と再生成データ調査をやり直します）。

消去に進む前に、[同じチャンネルの別の受付](#同じチャンネルの別の受付)の 7 を済ませます。

```sh
MYPAGE_ENVIRONMENT=development GOOGLE_CLOUD_PROJECT=test-youtube-study-space \
  go run ./cmd/mypage-support-delete --manifest /private/path/request.json \
  --execute --checkpoint /private/path/checkpoint.json --gates /private/path/gates.json
```

### 部分失敗と checkpoint ファイルの取り扱い

- 部分失敗時は `privacyDeletion` を有効のまま残し、同じマニフェストと非公開 checkpoint ファイルで再実行します（進捗の正式な基準は Firestore 上の状態とします）。
- 強制終了や通信の失敗の後は、手元の checkpoint が Firestore の進捗より古いことがあります。手元の状態が不明なら、先に gates を付けずに同じ checkpoint で再実行して更新し、`privacyDeletion` と進捗を確かめてから、確認記録（`gates.json`）を作ります。
- checkpoint ファイルはランダムな owner 識別子を保持し、実行中は排他ロックされます。別ファイルで同じ実行へ参加すると owner 競合で停止し、`cursor` の編集によるスキップもできません。
- 実行中のコピー・置換・別端末への持ち出しは禁止です。ファイルが消失・破損した場合は owner を推測せず、全旧 CLI や依存ジョブの停止を確認して所有者回復を完了するまで保護を維持します。
- 受付の確認記録と proof claim は最終トランザクションまで保持します。OAuth 記録の TTL 消去後も、確保済みの対象と同じ checkpoint で再開します。
- 初回開始には確認済みの受付が必要です。再取得・各ステップの照合・所有者回復・完了時に、初回確保時と同じ有効な受付、受付索引、存在する OAuth の帰属と確認情報、実行と受付に対応する proof claim を読み直します。受付の取消、差し替え、破損や必要な記録の欠落を検知した場合は処理を止め、保護と checkpoint を維持します。
- 検索結果は削除候補です。ページごとに同じトランザクションで全候補を照合してから消去します。月次集計は対象チャンネルと月から求めた文書 ID の一致が必要です。ログイン OAuth は旧形式を含め対象チャンネルに限り、サポート OAuth の未消費の試行は受付参照・受付 ID・環境・目的を照合します。
- writer の停止と処理中の書き込みの完了を確認した後、座席や主データを消去する前に、対象チャンネル・受付参照・受付 ID から OAuth 候補を全ページ照合し、受付の関連索引や証跡の重複も検査します。消去・残存検査と同じ検索条件で、同じチャンネルの別受付（未確認を含む）や別実行が見つかった場合も、座席の消去に進まず保護と checkpoint を維持します。事前検査では候補を消去しません。
- `privacyDeletion` だけでは別 ID での受付作成を防げません。人的窓口での依頼受領と期限管理は続け、受付作成 CLI などの書き込みは writer 再開まで停止してください。事前検査は検索ごとに行い、検査後の書き込みを排除しません。消去時にも各ページを再照合しますが、検査後に作成された別受付は主データの消去後に初めて検出されることがあります。
- 未消費のサポート OAuth は、受付作成後、本人確認の確定前に作られた試行だけを整理します。受付参照と受付 ID の両方が一致し、環境・目的・状態・同意時刻・期限・参照形式に矛盾がないことが条件です。誤ったチャンネルを選んだ試行、チャレンジ再発行前の試行、別タブから確定後にコールバックが届いた試行も対象です。他の受付から証跡として参照されている場合や、別チャンネルの削除処理から見つかった場合は停止します。
- 開始と確定の順序は Firestore の文書作成時刻と受付の更新時刻で判定します。アプリが確認時刻を取得してから確認が確定するまでにも試行は作成され得ます。確認済みの受付は初回確保まで書き換えないでください。初回確保時の上限を Firestore の checkpoint 内の `receiptBinding.verifiedCommit` に固定し、取消から復旧しても上限を延ばしません。
- 確認済み受付に追加の受付索引やチャレンジがある場合、別受付が同じ証跡を参照している場合、帰属が不明な場合は、当該ページを消去せず停止します。所有者が元の受付と関連文書を照合し、矛盾を解消するまで再開しないでください。既に確定した別のページの削除は巻き戻りません。完了時には当該受付への参照を再確認し、残存検査後の新しいログインや別受付をチャンネルで再走査しません。

### 消去の後に対象が見つかった場合

消去の後の `inspect` で、Firestore か Firebase Auth に対象が残っていると、CLI は `DELETION_INCOMPLETE` で止まり、進捗（`cursor`）を `0` に戻して、見つけた時刻を Firestore の実行文書の `remainingSince` に残します。その実行では消去しません。停止し忘れた writer が書き戻した可能性があるため、所有者が次の順で確かめ直します。

1. 書き戻しの検出かどうかを確かめます。gates を付けずに再実行して手元の checkpoint を更新します。消去へ進んだ後なのに `cursor` が `0` なら検出で、`updatedAt` が見つけた時刻です（正式な基準は Firestore の実行文書で、検出した実行には `remainingSince` があります）。この時刻を非公開の記録に控えます。
2. 書き込んだ経路を調べ、全 writer の停止と開始済み処理の終了、キャッシュの破棄、古いキュー・import・restore の排除を、実環境でもう一度確かめます。`manual` の 4 項目も、書き戻しで増えたコピーがないかを確かめ直します。
3. `gates.json` の停止確認の 3 時刻、`manual` の 4 項目の `observedAt`、`expiresAt` を、実際に確かめ直した時刻で作り直します。3 時刻と 4 項目は、すべて 1 で控えた時刻より後にします。見つけた時刻以前（同じ時刻を含む）の確認や、欠けた項目・`unknown` の項目が 1 つでもあると、CLI は完了まで、どの段階でも `MANUAL_GATE_REQUIRED` で止まります。確かめずに時刻だけを書き換えないでください。
4. [同じチャンネルの別の受付](#同じチャンネルの別の受付)の 7 をもう一度行います。別の受付や不明なものがあれば 8 に従い、再実行しません。
5. 同じマニフェストと checkpoint ファイルに `--gates` を付けて再実行します。CLI は最初のステップから、消去と確認をすべてやり直します。

- `privacyDeletion`、受付、`cutoff`、7 暦日の期限（`deleteBy`）は変わりません。間に合わないおそれがあれば、その時点で運営者へ知らせます。
- 読み取りの失敗では `0` に戻りません。`inspect` の途中で止まった場合は、次の実行で `inspect` を先頭からやり直します。
- 別の Firebase 利用者として作り直されていた場合と、削除用の Auth の照合記録が失われていた場合は、その利用者を消さずに止まります。同じチャンネルの別の受付が見つかった場合は `0` に戻りますが、再実行しても座席や主データの消去の前に止まります。どれも所有者の判断を仰ぎます。
- BigQuery に対象の行が残っている場合は `0` に戻さず、止まり続けます（[BigQuery ジョブの失敗と再実行](#bigquery-ジョブの失敗と再実行)）。
- writer の再開を確認する段階（`resume`）以降では戻りません。

### BigQuery ジョブの失敗と再実行

- ジョブ ID は、1 件目が `mypage_delete_<操作 ID>_<テーブル名>`、2〜5 件目がその末尾に `_attempt_2`〜`_attempt_5` を付けたものです。操作 ID は `<executionRef>:delete:bigquery`（末尾に改行を付けない）の SHA-256（小文字の 16 進数）、テーブル名は `-` を `_` に置き換えたものです。操作 ID とジョブの内容（チャンネル ID を含む）は公開ログや PR に貼らないでください。
- 手作業でジョブを照会するときは、`firestore_export` データセットと同じ `location` を指定します。違う場所を照会すると、存在するジョブも 404 になります。
- `DELETE` の失敗で CLI が `DELETION_INCOMPLETE` で止まったら、権限や割り当てなどの原因を直し、[所有者 Gate](#所有者gate) の `expiresAt` を確かめてから、同じマニフェストと checkpoint ファイルに `--gates` を付けて再実行します。CLI は 1 件目から順に照合し、成功したジョブがあればその結果を使い、`DONE` かつ失敗と確認できたジョブの次の番号だけを送ります。実行中のジョブは待ち、状態を読めないジョブがあれば送り直さずに止まります。
- CLI は、ジョブの実行が長い場合や失敗の種類によって、その回の制限時間（10 分）まで待って止まることがあります。この時点では、CLI は成否を確認できていません。同じ手順で再実行すると既存のジョブを照合し、失敗が確定していた場合だけ送り直します。
- 送り直すのは通常、次の実行です。ただし、送信の応答だけが失われると SDK が同じ ID を送り直し、そのジョブの失敗がすでに確定していれば、同じ実行の中で次の番号へ進むことがあります。1 回の実行で複数の番号が使われることもあります。
- 送り直しは、1 つの実行のテーブルごとに、1 件目を含めて 5 件までです。5 件とも失敗すると、原因を直しても CLI は新しいジョブを送りません。CLI の出力の `code` は同じ `DELETION_INCOMPLETE` なので、再実行しても進まない場合は、非公開の端末で 1 件目から順にジョブの `status.state` と `status.errorResult` を確かめます。
- 5 件とも失敗していた場合は、保護と checkpoint を維持したまま、受付から 7 暦日の期限の前に所有者の判断を仰ぎます。checkpoint の編集、別の `executionRef` での開始、手作業の `DELETE` で先へ進めないでください。
- ジョブが成功したのに対象の行が残っている場合は、送り直さずに止まり続けます。writer の停止漏れや再投入を調べ、所有者の判断を仰ぎます。

---

## 完了・復旧

- API が受付内に新形式の確認記録を書き込む前に、所有者はその形式を扱える削除 CLI を用意し、旧 CLI の実行と再試行経路を停止します。復旧時も新形式を扱える削除 CLI を使います。
- この上限を保存する CLI の導入後は、復旧時にも同じ形式を読める版を使います。受付との結び付けはあるものの上限を持たない checkpoint では、受付の更新が proof claim 作成より前の場合だけ、その時刻を上限に使います。確保後に書き換えられていて上限が分からない場合は、残存する未消費試行を消去せず停止します。
- 進行中の削除と復旧では、開始した時点より古い版の CLI を使いません。古い版は、消去の後に対象が見つかった実行の続きや、止まった `inspect` のやり直しを正しく扱えません。検出の記録がある実行は、それを知らない版では開けません。
- CLI の切り替え前に、対象環境で受付の結び付けを持たない開始済み checkpoint が残っていないことを確認します。残っている場合は切り替えを保留し、所有者が既存の承認・対象・処理済み範囲を確認した上で完了、または個別の回復を判断します。新版は初回確保時の根拠を現在の受付から推測できないため、結び付けのない実行では保護と checkpoint を維持して停止します。完了済みの記録は従来どおり同じ実行の ACK 照合に使えます。
- BigQuery は一つのステップで複数の対象テーブルを処理します。ステップの前後で受付と claim を照合するため、途中の取消は後続テーブルへの `DELETE` 送信までに検知できない場合があります。中断する場合は CLI の新規起動と再試行を止め、実行中の CLI を終了させます。送信済みや ACK 不明の BigQuery ジョブは、テーブルごとに 1 件目のジョブ ID と `_attempt_2`〜`_attempt_5` をすべて照合し、終了と副作用を確認してから次の処置を判断します（`location` の指定は [BigQuery ジョブの失敗と再実行](#bigquery-ジョブの失敗と再実行)に従います。前の番号が失敗で終わるまで次の番号は送られないため、まだ存在しない番号があっても異常ではありません。読み取りの権限エラーは、不存在や失敗の証拠にしません）。CLI 終了後も外部ジョブが進行し得るため、結果が確定するまで保護を維持します。

- 完了処理: 全ストアの `inspect` と writer 再開確認が揃った後にだけ進めます。現在の受付・実行・claim・SAC 世代・受付索引・残存 OAuth の帰属を消去と同じトランザクションで照合します。Auth generation 記録や OAuth・受付内の確認記録・関連参照を消去して最小限の完了記録へ置き換え、`privacyDeletion` を解除します（`moderation` と SAC 世代は独立して保持します）。完了 ACK 消失時は完了 binding を読み、再削除へ戻らないようにします。
- 本番適用と復旧方針: 本番実施前に DEV 専用データで失敗・再開・対象隔離・ロールバックを実受入します。CLI の中断や不明な結果が出たときに保護を手動解除しないでください。削除済みデータの復元は前提とせず、サービス停止・保護維持・同一 checkpoint からの前進復旧を行います（バックエンドイメージと Hosting は既知リビジョンへ戻せる状態を維持し、旧 writer からの再生成を防ぎます）。
- 個別削除不可な領域の扱い: バックアップ・PITR・soft-delete・エクスポート・ベンダー領域で個別削除ができない場合、本番名前空間に存在しないこと（不在）と完全削除（hard deletion）を区別し、7 暦日要件と整合しない復元可能なコピーが残るなら `completed` にはしません。

※検証責任の分担として、トランザクション原子性・対象隔離・世代・CAS は Emulator、Auth 再作成と resume Gate は current-store integration、BQ ジョブ・パラメータ・再読はローカル SDK HTTP 試験、ACK 消失・再開位置・完了後の新規利用保護は checkpoint 単体テストで担保しています（実環境確認の完了は別途確認が必要です）。
