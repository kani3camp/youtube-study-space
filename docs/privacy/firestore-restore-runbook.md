# Firestore をバックアップ（控え）から復元する手順

Firestore の記録が消えた・壊れたときに、日次の控え（マネージドバックアップ）から必要な分だけを戻す、所有者向けの手順です。

> [!IMPORTANT]
> 控えを丸ごと戻しません。控えの後に削除した人の記録と、利用制限の前の状態まで戻るためです。別のデータベースへ復元し、必要な文書だけを写します。

- 控えの中身を調べて写す文書を決めるところ（手順 1〜5）までは、今の `(default)` の記録を変えずに進められます。
- 選んだ文書だけを写す道具は、まだありません。用意できるまで、手順 6 で止めます。
- 対象は Firestore だけです。Firebase Authentication の利用者と BigQuery の履歴は、この控えに入っていません。
- チャンネル ID・文書の中身・復元先の画面を、GitHub・チャット・公開ログに貼りません。作業の記録は、本人だけが読める非公開の場所に置きます。

## すぐに止める条件

次のどれかに当たれば、先へ進まず、書き込みを止めたまま所有者が判断します。

- 今の `service-access-controls` が消えている、壊れている、または読めない。控えの後に削除した人と、利用制限の今の状態を確かめられません。
- 削除の依頼を処理している途中である。先に[削除手順](../mypage/support-delete.md)の状態を確かめます。
- 控えの後に受けた削除・訂正の記録がそろわない。
- 壊れた時刻より前の控えがない。または、作業が終わる前に控えの期限が切れる。

## 手順

### 1. 書き込みを止める

1. 気づいた時刻、壊れた時刻の見込み、壊れた文書の種類を記録します。
2. [メンテナンスモード](../mypage/maintenance-mode.md)を有効にします。元の状態も記録します。
3. メンテナンスモードでは、Bot や定期処理は止まりません。[起動と再生成経路の調査先](../mypage/support-delete-inventory.md#起動と再生成経路の調査先)から、壊れた記録に書き込むものを選んで止め、実行中の処理が終わるのを待ちます。

### 2. 控えを選ぶ

日数は決め打ちせず、設定の値（`retention`）と、控えごとの期限（`expireTime`）を見ます。壊れた時刻より前で、いちばん新しい控えを選びます。控えの時点は `snapshotTime` です。`snapshotTime` は UTC です。この後の時刻の比較は、受付の記録も含めてすべて UTC にそろえます。

```sh
# 読むだけ。PROJECT_ID は対象環境のものを、毎回確かめて指定する
gcloud firestore databases describe --project=PROJECT_ID --database='(default)'
gcloud firestore backups schedules list --project=PROJECT_ID --database='(default)'
gcloud firestore backups list --project=PROJECT_ID
gcloud firestore backups describe --project=PROJECT_ID --location=LOCATION --backup=BACKUP_ID
```

選んだ控えの `database` が `(default)` を指し、`databaseUid` が今の `(default)` の `uid` と同じで、`state` が `READY` であることを確かめます。1 つでも違えば使いません。

### 3. 別のデータベースへ復元する

復元先には、控えの後に削除した人の記録も入ります。復元する前に、対象プロジェクトの Firestore を読める人・鍵・プログラムを調べます。プロジェクト全体にかかる権限は、復元先にも届きます。

- 所有者のほかに、人が読める権限や、使っていない鍵があれば、先に外します。
- プログラム用のサービスアカウントも、復元先を読めないようにします。権限を [`(default)` だけに絞る](https://firebase.google.com/docs/firestore/manage-databases#configure_per-database_access_permissions)か、復元先を消すまで、その権限で動くサービスを止めます。どちらにするかは所有者が決めます。
- どれかができない、または確かめられなければ、復元せずに止めます。

`NEW_DATABASE_ID` は、使われていない新しい名前にします（例: `restore-20270115`）。`(default)` を指定したり、空けるために `(default)` を消したりしません。

```sh
# 控えの大きさに応じた料金がかかる
gcloud firestore databases restore --project=PROJECT_ID \
  --source-backup=projects/PROJECT_ID/locations/LOCATION/backups/BACKUP_ID \
  --destination-database=NEW_DATABASE_ID
gcloud firestore operations list --project=PROJECT_ID --database=NEW_DATABASE_ID
```

`operations list` で、復元が `done: true` になり、エラーがないことを確かめてから、手順 4 へ進みます。

復元先を見るのは所有者だけにし、Bot・MyPage・モニターの接続先にしません。Security Rules でアクセスを開くことや、ほかへの書き出しもしません。TTL は復元先に引き継がれないので、期限切れの記録も自動では消えません。

### 4. 写す文書を選ぶ

壊れた文書だけを選びます。今の文書が正しく読めるなら、控えで上書きしません。控えの後に増えた作業時間などが消えます。

| 種類 | 扱い |
| --- | --- |
| `users` | 壊れた・消えた文書だけが候補です。ただし、下の「`users` を候補にする条件」をすべて満たす人だけです |
| `work-segments`・`user-activities`・`order-history` | 壊れた・消えた文書だけが候補です。保持期限を過ぎて BigQuery へ移した `user-activities`・`order-history` は、Firestore になくて正常なので写しません |
| `menu` | 壊れた文書だけが候補です。控えの後の変更を確かめます |
| `service-access-controls` | 写しません。今の状態を正とします |
| `web-accounts`・`oauth-transactions`・`support-` で始まるもの・`mypage-maintenance` | 写しません。解除したログインや、終わった受付が戻ります。`web-accounts` を失った人は、もう一度ログインすれば作り直せます |
| `config`・`_monitor-readers` | 写しません。古い設定・資格情報・許可が戻ります。壊れていれば、個別に設定し直します |
| `seats`・`member-seats`・席の制限・`live-chat-history` | 写しません。その時点だけの状態か、短期間で消す記録です |
| `work-months`・`work-name-trend`・`mypage-history-budgets` | 写しません。元の記録から作る値か、使い終わった記録です。`work-months` が写した記録と合わなくなるときは、作り直し方を所有者が決めるまで開けません |

表にない種類は、用途と、削除した人の記録が入るかを確かめるまで写しません。

**`users` を候補にする条件**: `users` には、累計の時間と、最後の入室・退室の時刻が入っています。控えの後に入退室した人の分をそのまま戻すと、次の退室での加算や、続けて作業した時間の判定がずれます。

- 今の `seats` と `member-seats` のどちらにも、その人の席がない。
- 復元先の `seats` と `member-seats` にもその人の席がなく、復元先の `users` の `last-exited` が `last-entered` 以後である（控えの時点で退室が済んでいる）。
- 控えの時点以後の入室・退室・休憩の記録がない（`user-activities`・`work-segments` で確かめる）。
- 今日と通算の累計が、残っている作業の区間と月の記録で説明できる。

1 つでも満たさない、または確かめられない人は候補から外し、所有者が個別に直し方を決めます。

### 5. 控えの後の削除・訂正・利用制限をあてる

候補から、次の人の文書をすべて外します。

1. 今の `service-access-controls` で、`updatedAt` が控えの時点（`snapshotTime`）以後の人。削除を終えた人の記録もここに残るので、`privacyDeletion` が無効でも外します。
2. 非公開の受付の記録で、控えの時点以後に、保存データの削除を依頼した人・処置した人。
3. 控えの時点をまたいで、削除を受け付けた・処置していた人。
4. 今の `service-access-controls` の世代・リビジョンが、復元先の同じ文書より進んでいる人。片方にしかない、または食い違う人も含めます。
5. 控えの時点以後に記録を訂正した人。訂正後の内容で戻せると確かめた文書だけ、候補へ戻します。ただし、1〜4 で外した人は、訂正後の内容が分かっても戻しません。

`updatedAt` は処理した側の時計の時刻で、削除専用でもありません。1 だけで決めず、2〜4 と必ず突き合わせます。1 と 4 には、利用制限とその解除だけの人も入ります。削除ではないと受付の記録で確かめた人だけを、1 と 4 の対象から除きます。どちらか分からない人は、外したままにします。

外した人数、写す文書の種類ごとの件数、控えの時点を記録します。写す文書と外す人の一覧は、非公開の場所にパーミッション `0600` で置きます。

### 6. 必要な文書だけを写す

**選んだ文書だけを写す道具は、まだありません。ここで止め、道具を用意します。** 本番で使う前に、レビューと DEV での練習を済ませます。道具には次の条件が要ります。

- 手順 5 の一覧にある文書だけを扱い、外した人の文書があれば、1 件も書かずに止まる。
- 書く前に、件数だけを表示する試し実行ができる。
- 今の文書が調べた時から変わっていれば、上書きしない。
- 写す前の内容と、写した文書の更新時刻を非公開に残し、終わった後に読み直して照合する。

Firestore の export / import で代用しません。import は、種類の単位でしか絞れず、同じ ID の今の文書を上書きします。削除した人の記録も戻ります。コンソールでの手作業の書き写しもしません。

### 7. 確かめて、復元先を消す

書き込みを止めたまま、次をすべて確かめます。1 つでも合わなければ、先へ進みません。

- 手順 5 で外した人の文書が、写した種類のどこにも戻っていない。
- `service-access-controls` の件数・世代・`updatedAt` が、写す前と同じである。
- 作業の間に受けた削除・利用制限も、手順 5 と同じように反映されている。
- 写した件数が一覧と同じである。
- 写した `users` が、手順 4 の条件を今も満たしている。

照合が終わったら、復元先のデータベースと手元の一覧をすぐに消します。消すまでは、復元先も[削除対象の複製](../mypage/support-delete-inventory.md)として扱います。新しい削除依頼が来たら、ここにも残っていると考えます。

```sh
# 取り消せない。NEW_DATABASE_ID が手順 3 で作った名前で、(default) でないことを確かめてから実行する
gcloud firestore databases delete --project=PROJECT_ID --database=NEW_DATABASE_ID
# 一覧から消えたことを確かめる
gcloud firestore databases list --project=PROJECT_ID
```

### 8. 再開する

復元先が消えたことを確かめるまで、止めた処理とサービスを再開しません。確かめたら、手順 1 と 3 で止めた処理とサービスを再開します。手順 3 で絞った権限を元に戻すかは、所有者が決めます。最後に、この作業で有効にしたメンテナンスだけを解除します。再開後に、Bot の入退室とマイページの表示を確かめます。

作業の記録には、日時・控えの時点・種類ごとの件数・確認結果だけを残します。チャンネル ID と文書の中身は残しません。

## 途中でやめる・戻す

- 手順 5 まで: `(default)` の記録は変えていません。復元先を消し、消えたことを確かめてから、止めた処理とメンテナンスを元に戻します。壊れた記録に書き込み続ける処理は、原因を直すまで再開しません。
- 手順 6 の途中: 書き込みを止めたままにします。写した後に変わっていない文書だけを、残しておいた写す前の内容へ戻します。外した人の記録が戻っていたら、開けずに所有者が削除の方法を決めます。

## 参考

- [Firestore のバックアップと復元](https://docs.cloud.google.com/firestore/native/docs/backups)
- [Firestore の export / import](https://docs.cloud.google.com/firestore/native/docs/manage-data/export-import)
- [データベースの管理](https://docs.cloud.google.com/firestore/native/docs/manage-databases)
