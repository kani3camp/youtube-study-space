import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import test from 'node:test';
import { isDeepStrictEqual } from 'node:util';

const read = (path) => JSON.parse(readFileSync(new URL(path, import.meta.url), 'utf8'));
const normalize = (index) => ({
  collectionGroup: index.collectionGroup,
  queryScope: index.queryScope,
  fields: index.fields.map((field) => ({ ...field, fieldPath: field.fieldPath.replaceAll('`', '') })),
});

test('deploys the composite index required by the MyPage snapshot query', () => {
  // エミュレーターは複合インデックスを要求しないため、Goのクエリテストでは削除を検出できない。
  const required = normalize(read('../docs/mypage/query-index.json'));
  assert.ok(read('./firestore.indexes.json').indexes.some((index) =>
    isDeepStrictEqual(normalize(index), required)));
});

test('keeps single-field indexes on the users fields the daily RP batch queries', () => {
  // 日次のRP更新は users を last-entered と last-exited の単一フィールド範囲条件で別々に問い合わせる。
  // 自動の単一フィールドインデックスが無効化されると、本番だけ問い合わせが失敗する。
  const overrides = read('./firestore.indexes.json').fieldOverrides ?? [];
  const disabled = overrides.filter((override) =>
    override.collectionGroup === 'users' &&
    ['last-entered', 'last-exited'].includes(override.fieldPath.replaceAll('`', '')));
  assert.deepEqual(disabled, []);
});
