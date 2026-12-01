import test from 'node:test';
import assert from 'node:assert/strict';
import { createPool } from '../../../web/src/pool.js';

function setup() {
  const log = [];
  const timers = new Map();
  let nextId = 1;
  const deferred = [];
  const onScreen = new Set();
  const pool = createPool({
    create: (stream) => ({ stream }),
    park: (p) => log.push(`park ${p.stream}`),
    onScreen: (p) => onScreen.has(p),
    free: (p) => log.push(`free ${p.stream}`),
    later: (fn) => { const id = nextId++; timers.set(id, fn); return id; },
    cancel: (id) => timers.delete(id),
    defer: (fn) => deferred.push(fn),
  });
  const flush = () => { while (deferred.length) deferred.shift()(); };
  const fire = () => { for (const [id, fn] of [...timers]) { timers.delete(id); fn(); } };
  return { pool, log, timers, onScreen, flush, fire };
}

test('one player per stream', () => {
  const { pool } = setup();
  assert.equal(pool.acquire('cam1_sd'), pool.acquire('cam1_sd'));
  assert.notEqual(pool.acquire('cam1_sd'), pool.acquire('cam1_hd'));
  assert.equal(pool.size(), 2);
});

test('a player taken back before the deferred check is not parked', () => {
  const { pool, log, onScreen, flush } = setup();
  const p = pool.acquire('cam1_sd');
  pool.release('cam1_sd');
  onScreen.add(p);
  flush();
  assert.deepEqual(log, []);
});

test('a parked player is freed after the wait, unless taken back', () => {
  const { pool, log, timers, flush, fire, onScreen } = setup();
  pool.acquire('cam1_sd');
  pool.release('cam1_sd');
  flush();
  assert.deepEqual(log, ['park cam1_sd']);
  assert.equal(timers.size, 1);
  const p = pool.acquire('cam1_sd');
  assert.equal(timers.size, 0, 'taking it back stops the timer');
  onScreen.add(p);
  fire();
  assert.equal(pool.size(), 1);
  onScreen.delete(p);
  pool.release('cam1_sd');
  flush();
  fire();
  assert.deepEqual(log, ['park cam1_sd', 'park cam1_sd', 'free cam1_sd']);
  assert.equal(pool.size(), 0);
  assert.notEqual(pool.acquire('cam1_sd'), p, 'a freed player is never handed out again');
});

test('releasing twice keeps one timer', () => {
  const { pool, timers, flush } = setup();
  pool.acquire('a');
  pool.release('a');
  pool.release('a');
  flush();
  assert.equal(timers.size, 1);
});

test('dropAll frees everything and stops timers', () => {
  const { pool, log, timers, flush } = setup();
  pool.acquire('a');
  pool.acquire('b');
  pool.release('a');
  flush();
  pool.dropAll();
  assert.equal(timers.size, 0);
  assert.equal(pool.size(), 0);
  assert.deepEqual(log, ['park a', 'free a', 'free b']);
});

test('drop frees one stream at once, even on screen', () => {
  const { pool, log, onScreen } = setup();
  const p = pool.acquire('cam1_sd');
  onScreen.add(p);
  pool.acquire('cam1_hd');
  pool.drop('cam1_sd');
  pool.drop('nothing');
  assert.deepEqual(log, ['free cam1_sd']);
  assert.equal(pool.has('cam1_sd'), false);
  assert.equal(pool.has('cam1_hd'), true);
});

test('a layout change: the new tile takes the player before the old tile lets go, and it stays on screen', () => {
  const { pool, log, onScreen, flush, timers } = setup();
  const p = pool.acquire('cam1_sd');
  onScreen.add(p);
  const again = pool.acquire('cam1_sd');
  assert.equal(again, p, 'the new tile gets the same player');
  pool.release('cam1_sd');
  flush();
  assert.deepEqual(log, [], 'not parked: it is showing in the new tile');
  assert.equal(timers.size, 0);
});

test('a layout change where the old tile lets go first: parked for a moment, then taken back without a new stream', () => {
  const { pool, log, onScreen, flush, timers } = setup();
  const p = pool.acquire('cam1_sd');
  pool.release('cam1_sd');
  flush();
  assert.deepEqual(log, ['park cam1_sd']);
  const back = pool.acquire('cam1_sd');
  onScreen.add(back);
  assert.equal(back, p);
  assert.equal(timers.size, 0, 'taking it back cancels freeing');
});

test('at most three players stay parked: leaving a screen of many pictures frees the ones parked longest', () => {
  const { pool, log, timers, flush } = setup();
  const streams = Array.from({ length: 16 }, (_, i) => `cam${i + 1}_sd`);
  for (const s of streams) pool.acquire(s);
  for (const s of streams) pool.release(s);
  flush();
  assert.equal(pool.size(), 3, 'three held warm');
  assert.equal(timers.size, 3);
  assert.deepEqual(log.filter((l) => l.startsWith('free')).length, 13);
  assert.deepEqual(streams.filter((s) => pool.has(s)), ['cam14_sd', 'cam15_sd', 'cam16_sd'], 'the ones let go last');
});

test('a player on screen never counts as parked, and a parked one taken back makes room again', () => {
  const { pool, log, onScreen, flush } = setup();
  const shown = pool.acquire('cam1_sd');
  onScreen.add(shown);
  for (const s of ['a', 'b', 'c']) {
    pool.acquire(s);
    pool.release(s);
  }
  flush();
  assert.equal(pool.size(), 4);
  onScreen.add(pool.acquire('a'));
  pool.acquire('d');
  pool.release('d');
  flush();
  assert.deepEqual(log.filter((l) => l.startsWith('free')), [], 'b, c and d are three');
  pool.acquire('e');
  pool.release('e');
  flush();
  assert.deepEqual(log.filter((l) => l.startsWith('free')), ['free b']);
  assert.equal(pool.has('cam1_sd'), true);
  assert.equal(pool.has('a'), true);
});

test('with three cameras nothing changes: two parked pictures both stay', () => {
  const { pool, log, flush } = setup();
  for (const s of ['cam1_sd', 'cam2_sd', 'cam3_sd']) pool.acquire(s);
  pool.release('cam2_sd');
  pool.release('cam3_sd');
  flush();
  assert.deepEqual(log, ['park cam2_sd', 'park cam3_sd']);
});

test('the streams of a camera that left the list are named, so their players can be freed at once', async () => {
  const { streamsGone } = await import('../../../web/src/pool.js');
  const cam = (n) => ({ id: `cam${n}`, sd: `cam${n}_sd`, hd: `cam${n}_hd` });
  assert.deepEqual(streamsGone([cam(1), cam(2), cam(3)], [cam(1), cam(3)]), ['cam2_sd', 'cam2_hd']);
  assert.deepEqual(streamsGone([cam(1)], [cam(1), cam(4)]), [], 'a new camera frees nothing');
  assert.deepEqual(streamsGone([cam(1), cam(2)], []), ['cam1_sd', 'cam1_hd', 'cam2_sd', 'cam2_hd']);
  assert.deepEqual(streamsGone([], [cam(1)]), []);
  assert.deepEqual(streamsGone(undefined, undefined), []);
});
