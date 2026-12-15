// ビルド済みの code.js を、Figma Plugin API の必要最小限を模した `figma` グローバルの上で実行し、
// UI へ送られるメッセージ（frameList / error）を外部から観測できる契約として検証する。
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { test } from 'node:test';
import vm from 'node:vm';

const compiledCode = readFileSync(new URL('../code.js', import.meta.url), 'utf8');

function seat(seatNumberText, x, y) {
  const children = seatNumberText === null ? [] : [{ type: 'TEXT', characters: seatNumberText }];
  return { type: 'INSTANCE', name: 'Seat', x, y, findChild: (predicate) => children.find(predicate) ?? null };
}

function frame(name, seats) {
  return { type: 'FRAME', name, findAll: (predicate) => seats.filter(predicate) };
}

async function extract(frames) {
  const posted = [];
  const notified = [];
  const figma = {
    showUI() {},
    notify: (message, options) => notified.push({ message, options }),
    ui: { onmessage: null, postMessage: (message) => posted.push(message) },
    currentPage: { findAll: (predicate) => frames.filter(predicate) },
  };
  vm.runInNewContext(compiledCode, { figma, __html__: '', console: { log() {} } });
  await figma.ui.onmessage({ type: 'getFrames' });
  // vm の別レルムで作られたオブジェクトを、このレルムの値として比較できるようにする。
  return { posted: JSON.parse(JSON.stringify(posted)), notified: JSON.parse(JSON.stringify(notified)) };
}

async function extractError(frames) {
  const { posted, notified } = await extract(frames);
  assert.equal(posted.length, 1);
  assert.equal(posted[0].type, 'error');
  assert.deepEqual(notified, [{ message: posted[0].message, options: { error: true } }]);
  return posted[0].message;
}

test('座席番号を数値として正規化し、座席番号の昇順でレイアウトを出力する', async () => {
  const { posted, notified } = await extract([
    frame('Room A', [seat('10', 30, 40.123456789012), seat(' 2 ', 10, 20), seat('01', 1, 2)]),
    frame('Room B', [seat('3', 5, 6)]),
  ]);

  assert.deepEqual(notified, []);

  assert.deepEqual(posted, [{
    type: 'frameList',
    frames: [
      {
        frameName: 'Room A',
        layoutStr: [
          '{id: 1, x: 1, y: 2, rotate: 0,},',
          '{id: 2, x: 10, y: 20, rotate: 0,},',
          '{id: 10, x: 30, y: 40.123456789, rotate: 0,},',
        ].join('\n'),
      },
      { frameName: 'Room B', layoutStr: '{id: 3, x: 5, y: 6, rotate: 0,},' },
    ],
  }]);
});

test('安全な整数の上限（Number.MAX_SAFE_INTEGER）までは座席番号として受け付ける', async () => {
  const { posted, notified } = await extract([frame('Room A', [seat('9007199254740991', 0, 0)])]);

  assert.deepEqual(notified, []);
  assert.deepEqual(posted, [{
    type: 'frameList',
    frames: [{ frameName: 'Room A', layoutStr: '{id: 9007199254740991, x: 0, y: 0, rotate: 0,},' }],
  }]);
});

test('表記が違っても同じ座席番号なら重複として扱い、フレーム名を含むエラーにする', async () => {
  const message = await extractError([frame('Room A', [seat('1', 0, 0), seat('01', 10, 0)])]);

  assert.match(message, /"Room A"/);
  assert.match(message, /座席番号 1 が重複/);
});

for (const invalidText of ['', '   ', 'A1', '1.5', '-1', '+1', '0', '00', '1e3', '0x10', '１', '1 2', '9007199254740992']) {
  test(`座席番号 ${JSON.stringify(invalidText)} は1以上の整数ではないためエラーにする`, async () => {
    const message = await extractError([frame('Room A', [seat('1', 0, 0), seat(invalidText, 10, 0)])]);

    assert.match(message, /"Room A"/);
    assert.match(message, /1以上の整数ではありません/);
  });
}

test('座席番号のTEXTノードがない場合は、フレーム名を含むエラーにする', async () => {
  const message = await extractError([frame('Room A', [seat(null, 0, 0)])]);

  assert.match(message, /"Room A"/);
  assert.match(message, /TEXTノードが見つかりません/);
});

test('一部のフレームで抽出に失敗した場合は、他のフレームの結果も送らない', async () => {
  const message = await extractError([
    frame('Room A', [seat('1', 0, 0)]),
    frame('Room B', [seat('x', 0, 0)]),
  ]);

  assert.match(message, /"Room B"/);
});
