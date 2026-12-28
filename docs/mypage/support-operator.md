# 人的 Privacy 運用手順

ログインできない利用者からのプライバシー請求（削除・全ログイン解除・開示）を受け付け、本人確認から実施・完了報告までを行う運用手順です。

## 全体の流れ

1. 窓口からの案内: 公開のプライバシーポリシー・利用規約・`/contact` から、ログイン不要で返信可能な人的窓口へ案内します（連絡先の実値、D02 適合性、公開文面の承認は公開前の確認項目です）。
2. 受付の記録: 所有者が受付時刻・依頼 ID・申告されたチャンネル・目的（`delete` / `revoke` / `disclosure`）を非公開の場所に記録し、CLI で `SupportRequest` を作成します（本文や連絡先は人的窓口に留めます）。削除期限は受付から **7 暦日** とし、チャレンジを再発行しても延長しません。
3. 本人確認（fresh YouTube OAuth）: 発行したチャレンジに結び付いた新しい YouTube OAuth でチャンネル所有権を確認します。通常ログインや Firebase セッションだけでは代用しません（サポート目的のフローでは Custom Token や WebAccount を作成せず、通常ログインが ServiceAccessControl で制限中でも本人確認できます）。
4. 参照番号の照合: 処置の前に、[受付元と確認結果の照合](#受付元と確認結果の照合)を済ませます（削除・全ログイン解除・開示のすべて）。
5. 処置の実施: 非公開 CLI と Runbook で環境・プロジェクト・チャンネル・確認済み依頼を固定し、削除・連携解除・開示を実施します（[削除手順](support-delete.md) の未完了項目を完了扱いせず、`revoke` / 開示も受付作成だけで完了とせず実処置の証跡を残します）。
6. 結果の返信: 元の返信可能な人的窓口から結果を返します（Firebase ユーザー削除後のアプリ内返信を前提にせず、`revoke` / 開示の操作と到達確認を非公開記録に残し、未実行を完了扱いにしません）。

---

## 非公開の受付 CLI（`cmd/mypage-support-operator`）

`create`・`inspect`・`recover` の各操作は `--execute` を付けたときだけ所有者の ADC / GCP IAM へ接続します（DEV は `test-youtube-study-space`、Production は `youtube-study-space`、Production 時は `--allow-production` が必須）。権限は既存のサーバー側 IAM で検証し、Google Operator OIDC や CLI 指定の operator 名では権限を作りません。

- 入力形式: パーミッション `0600` の非公開 JSON ファイルに、`requestId`（64 桁の 16 進数）、`targetChannel`、`acceptedAt`（UTC・マイクロ秒精度）を指定します。申告チャンネルは確認前の候補であり、権限を付与するものではありません（本文や連絡先はコピーしません）。
- 状態の維持: 受付作成と `recover` はトランザクション内で元の受付時刻と 7 日期限を維持します。

```sh
# system/ で実行（--execute なしはオフライン入力確認のみ）
MYPAGE_ENVIRONMENT=development GOOGLE_CLOUD_PROJECT=test-youtube-study-space \
  go run ./cmd/mypage-support-operator --action create --environment development \
  --project test-youtube-study-space --purpose delete --request-file /private/path/intake.json

# 明示実行（handoff は新規 0600 ファイルへ保存し、標準出力には出さない）
MYPAGE_ENVIRONMENT=development GOOGLE_CLOUD_PROJECT=test-youtube-study-space \
  go run ./cmd/mypage-support-operator --action create --environment development \
  --project test-youtube-study-space --purpose delete --request-file /private/path/intake.json \
  --execute --handoff-file /private/path/new-handoff.json
```

### 案内・照合・再発行（`recover`）

- 本人確認の案内: `handoff` に出力されたチャレンジを、対象環境の `/login?supportChallenge=...` として依頼者へ非公開に案内し、同じ目的・チャンネルで fresh OAuth を完了してもらいます。完了後は、下の「受付元と確認結果の照合」を済ませてから、サーバー側 `SupportRequest` の証拠参照を削除 CLI の非公開マニフェストへ転記します。
- ACK / handoff 消失時の復旧: 新しい受付を作り直さず、同じ `requestId` で `--action inspect` を実行して新規 `handoff` ファイルから Receipt / Revision を確認します。未検証状態であれば、入力に `expectedReceiptVersion` を加えて `--action recover` を実行し、元の期限を変えずにチャレンジを再発行します（`verified` / `claimed` / 完了済みの受付は巻き戻しません）。

### 受付元と確認結果の照合

使う番号は 3 つで、互いに代用できません。

- 受付参照: `handoff` ファイルの `RequestRef`。`support-requests` の文書 ID で、削除マニフェストの `requestRef` に書く値です。
- 依頼 ID: 受付 CLI の入力と非公開の記録にある `requestId`。文書の `requestId` と同じ値です。
- 参照番号: 本人確認の完了画面に出る番号。文書の `proofRef` と同じ値で、削除マニフェストの `proofRef` に書きます。

1. 本人確認のリンクは、受付時に人的窓口で記録した連絡先へ、案内メールで送ります。案内メールでは、完了画面の参照番号を、画面を閉じる前にコピーし、同じ連絡先からこの案内メールに返信してもらうよう伝えます。控える前に画面が消えた場合も、同じメールで知らせてもらいます。こちらから参照番号は知らせません。
2. 所有者は、対象プロジェクトの Firestore で、`RequestRef` を文書 ID として `support-requests` の文書を開きます。`requestId`・`environment`・`purpose`・`targetChannel` が非公開の記録と一致し、`status` が `verified` であることを確かめます（`inspect` は `awaiting_proof` の受付だけが対象です）。
3. 番号が、案内を送ったのと同じ連絡先から、同じ案内メールへの返信で届き、文書の `proofRef` と全桁一致したときだけ、処置へ進みます。照合した日時と結果は、非公開の記録に残します。

- 返信がない・一致しない・番号が消えた・別の連絡先から届いた・案内メールへの返信以外で届いた場合は、処置せずに保留します。番号が一致しても、[削除手順](support-delete.md)などの開始条件を満たさなければ同じ扱いです。
- 確認済みの受付には `recover` でチャレンジを再発行できず、番号を画面に出し直す操作もありません。受付の書き換え・手での削除・受付の作り直しで進めず、止めて所有者の判断を仰ぎます。やり直しを承認する場合は、方法、旧受付の扱い、受付元への案内を決めて記録してから始めます。
- 保留中も、元の受付時刻と 7 暦日の期限（削除の `deleteBy` を含む）は変えません。間に合わないおそれがあれば、期限の前に所有者へ引き継ぎ、受付元へ状況を知らせます。

※アプリ内受付/状態照会/返信 UI や独自 Operator OIDC などは撤去済みです（管理画面や複数運用者が必要になった段階で再設計します）。既存の GitHub / GCP 実行権限を、ユーザーの fresh OAuth 本人確認と混同しないでください。

---

## Google側で連携を解除した利用者への対応

公開の「お問い合わせ」ページから環境別フォームへ案内し、申告された環境・対象チャンネル・依頼目的を確認します。

- 本人確認は原則として対象チャンネルに対する新しい YouTube OAuth（fresh OAuth）で行い、通常ログインだけでは実行しません。
- Google 連携を解除済みで OAuth を利用できない場合も個別に案内し、チャンネル URL の申告だけで操作を行わないでください。別の本人確認の基準が決まるまでは、処置せずに保留します。
- 保存データ全体の削除を希望する場合は、[削除手順](support-delete.md) へ切り替えます。
- マイページにログインできる人の連携解除は、アカウント管理の「連携を解除する」を案内します（[仕様](README.md#本人の操作による連携の解除)）。以下の手動の手順は、ログインできない人や、利用制限中で解除できない人からの依頼に使います。

### 手動でマイページの連携情報を取り除く（暫定運用）

この手順はマイページ全体のメンテナンス切り替え、トークン失効までの待機（発行時刻を特定できない場合は最低 2 時間）、Firebase Console での手作業を伴う暫定運用です。正式手順化と fresh OAuth 不可時の本人確認の最低基準は、一般公開前に別途決定します。

1. 対象の確認: 返信可能な窓口で「連携解除のみの依頼」であることと対象環境（開発: `test-youtube-study-space` / 本番: `youtube-study-space`）を確認し、[参照番号の照合](#受付元と確認結果の照合)が済んでいることを確かめます。Firebase Authentication と Firestore の両画面で同じプロジェクト・同じチャンネル ID を確認し、作業者を 1 名に固定して作業開始前のメンテナンス状態を記録します。
2. メンテナンス有効化とユーザー無効化: [メンテナンスモード](maintenance-mode.md) を有効にし、通常の個人 API と新規ログインが止まったことを確認します。切替前から進行していた読み取り・更新・トークン発行の完了を待ってから、対象 UID の Firebase Authentication ユーザーが存在すれば無効化し、読み戻して反映を確認します（確認に失敗したら先に進みません）。
3. マイページ連携文書の削除: Firestore の `web-accounts/{channelId}` を文書単位で削除し、削除されたことを読み戻して確認します。OAuth 一時文書のうち対象チャンネルと一致する通常ログイン用の文書が残っていれば削除します（※サポート依頼、利用制御、ライブチャット由来の `users` や作業履歴には触れません）。
4. トークン有効期間の経過待機: メンテナンスを維持したまま、最後に発行され得た Custom Token と ID トークンの両方の有効期間が過ぎるのを確認します。発行時刻を特定できない場合は、処理完了およびユーザー無効化の確認時点から **最低 2 時間**（Custom Token の交換期限 + ID トークンの有効期間）待機します（途中で発行や交換が判明した場合は、そのトークンの失効も待ちます。参考: [セッション管理](https://firebase.google.com/docs/auth/admin/manage-sessions) / [Custom Token](https://firebase.google.com/docs/auth/admin/create-custom-tokens)）。
5. Auth ユーザー削除と復帰: 対象 UID の Firebase Authentication ユーザーを削除し、Authentication と `web-accounts` の両方に対象がないことを確認します（すでに削除済みなら不存在を確認して次へ進みます）。作業者がこの手順で有効にしたメンテナンスだけを解除し、受付元へ結果を返信します（途中で失敗した場合は完了と案内せず、対象と状態を再確認してから再開します）。

### リリース前の開発環境での動作確認

専用の試験用 YouTube チャンネルでライブチャットから作業履歴を作ったうえでマイページにログインし、別ブラウザに古いログインを残した状態で上記手順を実施して以下を確認します。

- Firestore と Firebase Authentication を読み戻し、マイページのアカウント情報と関連付けが残っていないこと。
- メンテナンス解除後、古いログイン状態が残ったブラウザから個人 API が拒否されること（試験用チャンネルで改めて連携・ログインし直した後も、古いブラウザのセッションからは利用できないこと）。
- ライブチャット由来のチャンネル ID と既存の作業履歴は残っており、再連携したマイページで同じ作業履歴を確認できること。
- 未ログインのブラウザから環境に対応した問い合わせフォームへ到達し、運営者側で試験回答を送受信できること。
