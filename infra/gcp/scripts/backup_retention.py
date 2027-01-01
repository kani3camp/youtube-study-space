"""バックアップが今より早く消えるようになる更新を見分け、名指しの許可と照合する。

対象は、バケットの保持ポリシー・soft delete の短縮、自動削除の追加・拡大、Firestore の
バックアップの保持日数の短縮です。許可には適用後の値を書くため、別の段階には使えません。
"""
import json

BUCKET = 'module.backup_bucket[0].google_storage_bucket.retained'
SCHEDULE = 'google_firestore_backup_schedule.daily[0]'
NEW_EXPORTS_RULE = {'age': 14, 'matches_storage_class': ['STANDARD']}
# 本番で許可できる段階。手順書の表と同じ内容にする。
STAGES = {
    'new_exports': {BUCKET: {'update': {'retention_policy_seconds': 1209600, 'lifecycle_delete': [NEW_EXPORTS_RULE]}}},
    'all_exports': {BUCKET: {'update': {'lifecycle_delete': [{'age': 14}]}}},
    'native_backups': {SCHEDULE: {'update': {'retention_seconds': 1209600}}},
}
# 公開の normal.tfvars.json だけで選ぶ値。managed 入力にあれば実行前に停止する。
PUBLIC_KEYS = frozenset({'backup_bucket_expiration', 'native_backup_retention_days'})


def _one(value):
    if type(value) is not list or len(value) > 1:
        raise ValueError('retention block rejected')
    return value[0] if value else {}


def _seconds(value):
    text = str(value if value is not None else 0).removesuffix('s')
    if not text.isdecimal():
        raise ValueError('retention duration rejected')
    return int(text)


def _known(mask):
    if isinstance(mask, dict):
        return all(_known(value) for value in mask.values())
    if isinstance(mask, list):
        return all(_known(value) for value in mask)
    return mask is False or mask is None


def _delete_rules(bucket):
    """自動削除の条件。効果のない既定値は除き、何も絞らない条件を短く表す。"""
    rules = []
    for rule in bucket.get('lifecycle_rule') or []:
        if _one(rule['action']).get('type') == 'Delete':
            condition = {key: value for key, value in _one(rule['condition']).items()
                         if value and (key, value) != ('with_state', 'ANY')}
            if 'matches_storage_class' in condition:
                condition['matches_storage_class'] = sorted(condition['matches_storage_class'])
            rules.append(condition)
    return rules


def _other_rules(bucket):
    return [rule for rule in bucket.get('lifecycle_rule') or [] if _one(rule['action']).get('type') != 'Delete']


def _locked(bucket):
    return bool(_one(bucket.get('retention_policy') or []).get('is_locked'))


def _split(rule):
    other = {key: value for key, value in rule.items() if key not in {'age', 'matches_storage_class'}}
    return other, rule.get('age', 0), set(rule.get('matches_storage_class', ()))


def _covers(old, new):
    """new が消すものを、old がすでに同じか早い時期に消しているか。"""
    (old_other, old_age, old_classes), (new_other, new_age, new_classes) = _split(old), _split(new)
    return (old_other == new_other and old_age <= new_age
            and (not old_classes or bool(new_classes) and new_classes <= old_classes))


def _only_changes(before, after, fields):
    """名指しした項目のほかに、変わる値がないか。"""
    return all(key in fields or before.get(key) == after.get(key) for key in before.keys() | after.keys())


def reductions(item):
    """この更新で短くなる値と、その適用後の値。短くならなければ空。"""
    change = item['change']
    if change['actions'] != ['update']:
        return {}
    before, after, unknown = change['before'], change['after'], change.get('after_unknown') or {}
    found, fields = {}, set()
    if item['type'] == 'google_firestore_backup_schedule':
        if not _known(unknown.get('retention')):
            raise ValueError('unknown retention rejected')
        if _seconds(after['retention']) < _seconds(before['retention']):
            found['retention_seconds'] = _seconds(after['retention'])
            fields.add('retention')
    elif item['type'] == 'google_storage_bucket':
        if not _known(unknown.get('lifecycle_rule')):
            raise ValueError('unknown lifecycle rejected')
        for block, field, name in (('retention_policy', 'retention_period', 'retention_policy_seconds'),
                                   ('soft_delete_policy', 'retention_duration_seconds', 'soft_delete_seconds')):
            mask = unknown.get(block)
            if not _known(mask if type(mask) is not list else [part.get(field) if type(part) is dict else part
                                                              for part in mask]):
                raise ValueError('unknown retention rejected')
            old, new = (_seconds(_one(values.get(block) or []).get(field)) for values in (before, after))
            if new < old:
                found[name] = new
                fields.add(block)
        old_rules, new_rules = _delete_rules(before), _delete_rules(after)
        added = [rule for rule in new_rules if not any(_covers(old, rule) for old in old_rules)]
        # 全クラスの自動削除は、新しい書き出しだけを消す段階が適用済みのときだけ始められる。
        if any(not _split(rule)[2] for rule in added) and old_rules != [NEW_EXPORTS_RULE]:
            raise ValueError('expiration stage skipped')
        if added:
            found['lifecycle_delete'] = new_rules
            fields.add('lifecycle_rule')
            # 新しい書き出しを見分けるクラスへの切り替えは、最初の段階に必要。
            if not old_rules and after.get('storage_class') in _split(new_rules[0])[2]:
                fields.add('storage_class')
        if found and (_locked(before) != _locked(after) or _other_rules(before) != _other_rules(after)):
            raise ValueError('unrelated bucket setting rejected')
    # 段階に必要な項目だけが変わる。pinned provider の計算値は、Plan では変わらない。
    if found and not (_only_changes(before, after, fields) and _known(unknown)):
        raise ValueError('unrelated change rejected')
    return found


def is_approval(value):
    """normal-operations.json に書ける、短縮の許可の形か。"""
    return (type(value) is dict and set(value) == {'update'}
            and type(value['update']) is dict and bool(value['update']))


def production_allows(approvals):
    """本番に置ける許可か。なし、または段階の1つと同じ内容だけ。"""
    def text(value):
        return json.dumps(value, sort_keys=True)
    return not approvals or text(approvals) in map(text, STAGES.values())
