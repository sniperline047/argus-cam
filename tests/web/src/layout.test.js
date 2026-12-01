import test from 'node:test';
import assert from 'node:assert/strict';
import * as l from '../../../web/src/layout.js';

test('chooseMode: phone under 600, wide above, TV only when chosen', () => {
  assert.equal(l.chooseMode(390, false), 'phone');
  assert.equal(l.chooseMode(599, false), 'phone');
  assert.equal(l.chooseMode(600, false), 'wide');
  assert.equal(l.chooseMode(1280, false), 'wide');
  assert.equal(l.chooseMode(1280, true), 'tv');
  assert.equal(l.chooseMode(390, true), 'tv');
});

test('tvChoice reads ?tv and the remembered value', () => {
  assert.deepEqual(l.tvChoice('?tv=1', null), { tv: true, remember: '1' });
  assert.deepEqual(l.tvChoice('?tv=0', '1'), { tv: false, remember: '0' });
  assert.deepEqual(l.tvChoice('', '1'), { tv: true, remember: null });
  assert.deepEqual(l.tvChoice('?x=1', null), { tv: false, remember: null });
});

test('TV layout is offered once, on a first arrow key, at 960px or wider', () => {
  const base = { firstInput: true, isArrow: true, width: 1280, offered: false, mode: 'wide' };
  assert.equal(l.shouldOfferTv(base), true);
  assert.equal(l.shouldOfferTv({ ...base, width: 959 }), false);
  assert.equal(l.shouldOfferTv({ ...base, offered: true }), false);
  assert.equal(l.shouldOfferTv({ ...base, isArrow: false }), false);
  assert.equal(l.shouldOfferTv({ ...base, firstInput: false }), false);
  assert.equal(l.shouldOfferTv({ ...base, mode: 'tv' }), false);
});

test('TV arrangements by camera count', () => {
  assert.deepEqual([1, 2, 3, 4, 5, 6].map(l.tvArrangement), ['one', 'two', 'three', 'four', 'six', 'six']);
  assert.equal(l.tvTileSize('three', 0), 'l');
  assert.equal(l.tvTileSize('three', 2), 'm');
  assert.equal(l.tvTileSize('four', 0), 'm');
});

test('wide columns', () => {
  assert.equal(l.wideColumns(3), 3, 'three cameras fill one row on a laptop');
  assert.equal(l.wideColumns(5), 3);
});

test('the boundary widths', () => {
  const cases = [[0, 'phone'], [599, 'phone'], [599.9, 'phone'], [600, 'wide'], [959, 'wide'], [960, 'wide'], [3840, 'wide']];
  for (const [w, mode] of cases) assert.equal(l.chooseMode(w, false), mode, String(w));
  for (const w of [0, 599, 600, 959, 960, 3840]) assert.equal(l.chooseMode(w, true), 'tv', `chosen TV at ${w}`);
  assert.equal(l.chooseMode(NaN, false), 'wide');
});

test('TV comes only from the address or the remembered choice', () => {
  assert.deepEqual(l.tvChoice('', '1'), { tv: true, remember: null });
  assert.deepEqual(l.tvChoice('', '0'), { tv: false, remember: null });
  assert.deepEqual(l.tvChoice('', null), { tv: false, remember: null });
  assert.deepEqual(l.tvChoice('?tv=0', '1'), { tv: false, remember: '0' });
  assert.deepEqual(l.tvChoice('?tv=1', '0'), { tv: true, remember: '1' });
  assert.deepEqual(l.tvChoice('?tv=yes', '1'), { tv: true, remember: null }, 'an unknown value changes nothing');
  assert.deepEqual(l.tvChoice('?tv=true', null), { tv: false, remember: null });
  assert.deepEqual(l.tvChoice('?tv=1&tv=0', null), { tv: true, remember: '1' }, 'the first value counts');
  assert.deepEqual(l.tvChoice('?other=1&tv=1', null), { tv: true, remember: '1' });
  assert.deepEqual(l.tvChoice(undefined, undefined), { tv: false, remember: null });
  assert.deepEqual(l.tvChoice('?tv=1', 'true'), { tv: true, remember: '1' });
  assert.deepEqual(l.tvChoice('', 'true'), { tv: false, remember: null }, 'only "1" counts as remembered');
});

test('the TV offer rule at its edges', () => {
  const base = { firstInput: true, isArrow: true, width: 960, offered: false, mode: 'wide' };
  assert.equal(!!l.shouldOfferTv(base), true);
  assert.equal(!!l.shouldOfferTv({ ...base, width: 959 }), false);
  assert.equal(!!l.shouldOfferTv({ ...base, firstInput: false }), false);
  assert.equal(!!l.shouldOfferTv({ ...base, isArrow: false }), false);
  assert.equal(!!l.shouldOfferTv({ ...base, offered: true }), false);
  assert.equal(!!l.shouldOfferTv({ ...base, mode: 'tv' }), false);
  assert.equal(!!l.shouldOfferTv({ ...base, mode: 'phone', width: 1200 }), true, 'a narrow mode with a wide screen is still offered');
  assert.equal(typeof l.shouldOfferTv(base), 'boolean');
});

test('tile sizes for every arrangement and slot', () => {
  const sizes = (n) => Array.from({ length: n }, (_, i) => l.tvTileSize(l.tvArrangement(n), i)).join('');
  assert.equal(sizes(1), 'l');
  assert.equal(sizes(2), 'll');
  assert.equal(sizes(3), 'lmm');
  assert.equal(sizes(4), 'mmmm');
  assert.equal(sizes(5), 'mmmmm');
  assert.equal(sizes(6), 'mmmmmm');
  assert.equal(l.tvArrangement(0), 'one');
  assert.equal(l.tvArrangement(9), 'nine');
  assert.deepEqual([0, 1, 2, 3, 4, 5, 6, 7].map(l.wideColumns), [2, 1, 2, 3, 2, 3, 3, 3]);
});

test('many cameras: three by three up to nine, four by four up to sixteen, and small tiles drop their extras', () => {
  assert.deepEqual([5, 6, 7, 8, 9, 10, 12, 16].map(l.tvArrangement), ['six', 'six', 'nine', 'nine', 'nine', 'sixteen', 'sixteen', 'sixteen']);
  for (const n of [7, 9, 10, 16]) assert.equal(new Set(Array.from({ length: n }, (_, i) => l.tvTileSize(l.tvArrangement(n), i))).size, 1, `${n}: every tile the same size`);
  assert.deepEqual([8, 9, 10, 12, 16].map(l.wideColumns), [3, 3, 4, 4, 4]);
  const compact = (mode) => [1, 3, 4, 6, 7, 9, 10, 16].filter((n) => l.compactTiles(mode, n));
  assert.deepEqual(compact('phone'), [], 'a phone keeps one column of full-size tiles');
  assert.deepEqual(compact('wide'), [10, 16]);
  assert.deepEqual(compact('tv'), [7, 9, 10, 16]);
});
