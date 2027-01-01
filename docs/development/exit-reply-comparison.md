# 退室の返事の比較

退室の返事の新しい文を半分の人にだけ出し、また来てくれる人が増えるかを比べます。実装は `system/core/workspaceapp/exit_reply.go` です。

| 試し | 対象 | 新しい文に足すもの | 分け方に混ぜる文字 |
| --- | --- | --- | --- |
| 自動退室 | 退室予定の時刻が来て、自動で退室した人 | 時間が来たことと、入り直し方（一般席は `!in`、メンバー限定席は `/in`） | `auto-exit-reply:` |
| 自分で退室 | `!out` で退室した人 | 今日の合計・累計・連続日数 | `self-exit-reply:` |

モデレーターによる退室（`!kick`・`!block`）、席数の削減による退室、席の移動は、どちらの対象にもなりません。1投稿（200文字）に収まらないときは、新しい文を出す組にも元の文を返します。中国語（繁体字）か韓国語で返事をする人の `!out` には、どちらの組でも、元の文の訳を返します（`reply.go`）。

## 自分で退室した人への文

値は、直後の `!info` と同じ計算で求め、一致します。日付は日本時間です。返事のための Firestore の読み取りはありません。

| 場合 | 出すもの |
| --- | --- |
| 初めての退室 | 今日の合計 |
| 連続1日目、または連続の状態が記録されていない | 今日の合計・累計 |
| 連続2日目以降 | 今日の合計・累計・連続日数 |

- 0時をまたいだ作業では、今日の合計は0時からの分だけ、累計と「+ 分」は全部です。日付が変わった後の退室は、連続2日目以降になります。初めての退室では今日の合計だけ、連続の状態が記録されていない人では累計までなのは、変わりません。
- 席の移動は、前の席の退室として記録されます。初めての入室で席を移った人は、最後の退室で累計も出ます。

## 分け方

上の表の文字と利用者 ID をつなぎ、SHA-256 の先頭の1バイトが偶数の人に新しい文を、奇数の人に元の文を出します。混ぜる文字が違うので、2つの試しと、初めての発言への案内（`first_chat_welcome.go`。利用者 ID だけで分ける）は、互いに独立に分かれます。だれに出したかは保存しません。

## 比べ方

BigQuery の `firestore_export.user-activity-history` で同じ組を再現し、組ごとの合計だけを見ます。個人の一覧は出しません。数えるのは、期間内の最初の退室から7日以内（168時間ちょうどを含む）にまた入室した人です。

先に、使える期間を決めます。

1. 次の SQL で日ごとの件数を見て、BigQuery へ転送済みの最後の日と、欠けた日がないかを確かめます。転送は1日1回、前の日の分だけなので、今日の分はありません。

   ```sql
   SELECT DATE(taken_at, 'Asia/Tokyo') AS day, COUNT(*) AS activities
   FROM `PROJECT_ID.firestore_export.user-activity-history`
   WHERE taken_at >= @from
   GROUP BY day
   ORDER BY day
   ```

2. 件数がない日や、前後より大きく少ない日は、`history-transfer-gap-audit`（[`system/README.md`](../../system/README.md) の「転送が抜けた日」）で Firestore と比べます。Firestore の行が保持期間を過ぎて消えると比べられないので、試しの間に定期的に確かめます。
3. `@to` を、転送済みと確かめた最後の日の翌日0時（日本時間）から7日引いた時刻にします。`@from` から `@to` の7日後までに欠けた日があれば、その日を含まない期間に区切ります。

```sql
-- @salt: 'auto-exit-reply:' または 'self-exit-reply:'
-- @from: 新しい文が本番に出た時刻、@to: 上の3で決めた時刻
WITH activity AS (
  SELECT DISTINCT user_id, activity_type, taken_at, seat_id, is_member_seat
  FROM `PROJECT_ID.firestore_export.user-activity-history`
  WHERE taken_at >= @from AND taken_at < TIMESTAMP_ADD(@to, INTERVAL 7 DAY)
),
exits AS (
  SELECT a.user_id, MIN(a.taken_at) AS exited_at
  FROM activity AS a
  -- 席の移動は、前の席の退室と、別の席への入室が同じ時刻で記録される
  LEFT JOIN activity AS moved
    ON moved.user_id = a.user_id AND moved.activity_type = 'enter-room' AND moved.taken_at = a.taken_at
    AND (moved.seat_id != a.seat_id OR moved.is_member_seat != a.is_member_seat)
  WHERE a.activity_type = 'exit-room' AND a.taken_at < @to AND moved.user_id IS NULL
  GROUP BY a.user_id
),
results AS (
  SELECT exits.user_id, COUNT(b.user_id) > 0 AS returned
  FROM exits
  LEFT JOIN activity AS b
    ON b.user_id = exits.user_id AND b.activity_type = 'enter-room'
    AND b.taken_at > exits.exited_at AND b.taken_at <= TIMESTAMP_ADD(exits.exited_at, INTERVAL 7 DAY)
  GROUP BY exits.user_id
)
SELECT
  -- 新しい文を出す組に割り付けた人か。実際に見たかではない
  MOD(TO_CODE_POINTS(SHA256(CONCAT(@salt, user_id)))[OFFSET(0)], 2) = 0 AS assigned,
  COUNT(*) AS users,
  COUNTIF(returned) AS returned_users
FROM results
GROUP BY assigned
```

- 席の移動は、同じ時刻に別の席へ入室したかで見分けます。退室と同じ時刻に別の席へ入り直した人は、移動と区別できません。
- 退室の記録に、自動か本人かの区別はありません。上の SQL は、どちらの試しも退室した人全員で比べます。両方の組に同じように混ざるので比べ方は偏りませんが、差は実際より小さく見えます。
- 中国語か韓国語で返した人は、どちらの組でも同じ文を見ます。返した言語は保存しないので、SQL では除けません。両方の組に同じように混ざり、差は実際より小さく見えます。
- 自動退室の文は毎分の整理の Lambda、自分で退室の文は Bot が出します。`@from` は、それぞれを配備した時刻にします。

## 終わらせる条件

本番に出してから6〜8週間で比べます。比べるのは人数ではなく、組ごとの割合（`returned_users / users`）です。組の人数は同じとは限らないためです。新しい文の組の割合が高ければ全員に出し、差がなければ元の短い文に戻します。どちらかに決めたら、分け方（`exitReplyComparison`）、使わなくなった方の文、この文書を削除します。
