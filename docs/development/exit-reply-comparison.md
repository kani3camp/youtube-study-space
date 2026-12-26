# 退室の返事の比較

退室の返事の新しい文を半分の人にだけ出し、また来てくれる人が増えるかを比べます。実装は `system/core/workspaceapp/exit_reply.go` です。

| 試し | 対象 | 新しい文に足すもの | 分け方に混ぜる文字 |
| --- | --- | --- | --- |
| 自動退室 | 退室予定の時刻が来て、自動で退室した人 | 時間が来たことと、入り直し方（一般席は `!in`、メンバー限定席は `/in`） | `auto-exit-reply:` |
| 自分で退室 | `!out` で退室した人 | 今日の合計・累計・連続日数 | `self-exit-reply:` |

モデレーターによる退室（`!kick`・`!block`）、席数の削減による退室、席の移動は、どちらの対象にもなりません。1投稿（200文字）に収まらないときは、新しい文を出す組にも元の文を返します。

## 自分で退室した人への文

値は、退室を確定した時刻で計算し、直後の `!info` と一致します。日付は日本時間です。返事のための Firestore の読み取りはありません。

| 場合 | 出すもの |
| --- | --- |
| 初めての退室 | 今日の合計 |
| 連続1日目、または連続の状態が記録されていない | 今日の合計・累計 |
| 連続2日目以降 | 今日の合計・累計・連続日数 |

- 0時をまたいだ作業では、今日の合計は0時からの分だけ、累計と「+ 分」は全部です。日付が変わった後の退室は、連続2日目以降になります。
- 席の移動は、前の席の退室として記録されます。初めての入室で席を移った人は、最後の退室で累計も出ます。

## 分け方

上の表の文字と利用者 ID をつなぎ、SHA-256 の先頭の1バイトが偶数の人に新しい文を、奇数の人に元の文を出します。混ぜる文字が違うので、2つの試しと、初めての発言への案内（`first_chat_welcome.go`。利用者 ID だけで分ける）は、互いに独立に分かれます。だれに出したかは保存しません。

## 比べ方

BigQuery の `firestore_export.user-activity-history` で同じ組を再現し、組ごとの合計だけを見ます。個人の一覧は出しません。次は、期間内の最初の退室から7日以内にまた入室した人の割合です。

```sql
-- @salt: 'auto-exit-reply:' または 'self-exit-reply:'
-- @from: 新しい文が本番に出た時刻、@to: 集計する時刻の7日以上前
WITH activity AS (
  SELECT DISTINCT user_id, activity_type, taken_at
  FROM `PROJECT_ID.firestore_export.user-activity-history`
  WHERE taken_at >= @from AND taken_at < TIMESTAMP_ADD(@to, INTERVAL 7 DAY)
),
exits AS (
  SELECT user_id, MIN(taken_at) AS exited_at
  FROM activity AS a
  WHERE activity_type = 'exit-room' AND taken_at < @to
    -- 席の移動は、退室と入室が同じ時刻で記録される
    AND NOT EXISTS (
      SELECT 1 FROM activity AS b
      WHERE b.user_id = a.user_id AND b.activity_type = 'enter-room' AND b.taken_at = a.taken_at
    )
  GROUP BY user_id
)
SELECT
  MOD(TO_CODE_POINTS(SHA256(CONCAT(@salt, user_id)))[OFFSET(0)], 2) = 0 AS shown,
  COUNT(*) AS users,
  COUNTIF(EXISTS (
    SELECT 1 FROM activity AS b
    WHERE b.user_id = exits.user_id AND b.activity_type = 'enter-room'
      AND b.taken_at > exits.exited_at AND b.taken_at < TIMESTAMP_ADD(exits.exited_at, INTERVAL 7 DAY)
  )) AS returned
FROM exits
GROUP BY shown
```

- 退室の記録に、自動か本人かの区別はありません。上の SQL は、どちらの試しも退室した人全員で比べます。両方の組に同じように混ざるので比べ方は偏りませんが、差は実際より小さく見えます。
- 自動退室の文は毎分の整理の Lambda、自分で退室の文は Bot が出します。`@from` は、それぞれを配備した時刻にします。

## 終わらせる条件

本番に出してから6〜8週間で比べます。また来る人が増えていれば全員に出し、差がなければ元の短い文に戻します。どちらかに決めたら、分け方（`exitReplyComparison`）、使わなくなった方の文、この文書を削除します。
