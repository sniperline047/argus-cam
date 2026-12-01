import test from 'node:test';
import assert from 'node:assert/strict';
import * as t from '../../../web/src/timeline-math.js';
import { configureTime, dayStart } from '../../../web/src/format.js';

const H = 3600000;
const M = 60000;
const day = { from: 0, to: 24 * H };

test('time and position convert both ways and clamp', () => {
  assert.equal(t.timeToFraction(12 * H, day), 0.5);
  assert.equal(t.timeToFraction(-5, day), 0);
  assert.equal(t.timeToFraction(30 * H, day), 1);
  assert.equal(t.fractionToTime(0.25, day), 6 * H);
  assert.equal(t.fractionToTime(2, day), 24 * H);
  assert.equal(t.timeToFraction(5, { from: 1, to: 1 }), 0);
});

test('near window is six hours around the playhead and stays inside the day', () => {
  assert.deepEqual(t.nearWindow(12 * H, 0, 24 * H), { from: 9 * H, to: 15 * H });
  assert.deepEqual(t.nearWindow(1 * H, 0, 24 * H), { from: 0, to: 6 * H });
  assert.deepEqual(t.nearWindow(23 * H, 0, 24 * H), { from: 18 * H, to: 24 * H });
  assert.deepEqual(t.zoomWindow('day', 5, 0, 24 * H), day);
  assert.deepEqual(t.nearWindow(1 * H, 0, 4 * H), { from: 0, to: 4 * H });
});

test('marks closer than 8px merge with a count', () => {
  const marks = t.mergeMarks([10 * H, 10 * H + M, 20 * H, 10 * H + 2 * M], day, 960);
  assert.equal(marks.length, 2);
  assert.equal(marks[0].count, 3);
  assert.equal(marks[0].time, 10 * H);
  assert.equal(marks[1].count, 1);
  assert.equal(t.mergeMarks([30 * H], day, 960).length, 0);
});

test('the bubble never leaves the track', () => {
  assert.equal(t.clampBubble(5, 80, 400), 0);
  assert.equal(t.clampBubble(200, 80, 400), 160);
  assert.equal(t.clampBubble(398, 80, 400), 320);
  assert.equal(t.clampBubble(10, 500, 400), 0);
});

test('holding an arrow speeds up and stops at the ends of the day', () => {
  assert.equal(t.stepSize(0), M);
  assert.equal(t.stepSize(6), 5 * M);
  assert.equal(t.stepSize(20), 15 * M);
  assert.equal(t.stepTime(0, -1, 0, 0, 24 * H), 0);
  assert.equal(t.stepTime(24 * H - 30000, 1, 0, 0, 24 * H), 24 * H);
  assert.equal(t.stepTime(H, 1, 0, 0, 24 * H), H + M);
});

test('stretches are clipped to the window', () => {
  const s = t.stretches([{ start: 8 * H, end: 10 * H }, { start: 20 * H, end: 21 * H }], { from: 9 * H, to: 15 * H });
  assert.equal(s.length, 1);
  assert.equal(s[0].left, 0);
  assert.ok(Math.abs(s[0].width - 1 / 6) < 1e-9);
});

test('findSegment finds the segment or the next one', () => {
  const segs = [{ id: 'a', start: 0, end: 10000 }, { id: 'b', start: 20000, end: 30000 }];
  assert.deepEqual(t.findSegment(segs, 5000), { segment: segs[0], offset: 5 });
  assert.deepEqual(t.findSegment(segs, 15000), { segment: segs[1], offset: 0 });
  assert.equal(t.findSegment(segs, 40000), null);
  assert.equal(t.nextSegment(segs, segs[0]), segs[1]);
  assert.equal(t.nextSegment(segs, segs[1]), null);
});

test('nextMotion skips the motion being watched', () => {
  assert.equal(t.nextMotion([1000, 5000, 9000], 4000), 9000);
  assert.equal(t.nextMotion([1000], 4000), null);
});

test('hour ticks and labels', () => {
  const from = new Date(2026, 10, 30).getTime();
  const ticks = t.hourTicks({ from, to: from + 24 * H }, 6);
  assert.deepEqual(ticks.map((x) => x.hour), [0, 6, 12, 18, 0]);
  assert.equal(t.hourLabel(0), 'Midnight');
  assert.equal(t.hourLabel(12), 'Noon');
  assert.equal(t.hourLabel(18), '6 pm');
  assert.equal(t.hourLabel(6), '6 am');
});

test('clip span is a minute either side, inside the day', () => {
  assert.deepEqual(t.clipSpan(30000, 0, 24 * H), { from: 0, to: 90000 });
});

function inZone(zone, fn) {
  configureTime({ timeZone: zone });
  try {
    return fn();
  } finally {
    configureTime({});
  }
}

test('time to position and back gives the same time', () => {
  const win = { from: Date.UTC(2026, 10, 30, 5), to: Date.UTC(2026, 10, 30, 11) };
  for (let i = 0; i <= 360; i += 7) {
    const tm = win.from + i * M + 1234;
    if (tm > win.to) continue;
    assert.equal(t.fractionToTime(t.timeToFraction(tm, win), win), tm);
  }
  for (const f of [0, 0.25, 0.5, 1]) assert.equal(t.timeToFraction(t.fractionToTime(f, win), win), f);
  assert.equal(t.fractionToTime(-1, win), win.from);
  assert.equal(t.fractionToTime(2, win), win.to);
  assert.equal(t.timeToFraction(5, { from: 10, to: 10 }), 0, 'an empty window does not divide by zero');
  assert.equal(t.timeToFraction(5, { from: 10, to: 0 }), 0);
});

test('merging marks: chains, exact gaps and counts', () => {
  const win = { from: 0, to: 1000 };
  const at = (...xs) => xs.map((x) => x);
  const merged = t.mergeMarks(at(0, 5, 10, 15, 30), win, 1000);
  assert.deepEqual(merged.map((m) => [m.x, m.count]), [[0, 2], [10, 2], [30, 1]], 'a merge is measured from the first mark of the group');
  assert.deepEqual(merged[0].times, [0, 5]);
  assert.deepEqual(t.mergeMarks([0, 8], win, 1000).map((m) => m.count), [1, 1], 'exactly 8px apart stays two marks');
  assert.deepEqual(t.mergeMarks([0, 7.99], win, 1000).map((m) => m.count), [2]);
  assert.deepEqual(t.mergeMarks([30, 0, 5], win, 1000).map((m) => m.time), [0, 30], 'unsorted times are sorted');
  assert.deepEqual(t.mergeMarks([], win, 1000), []);
  assert.deepEqual(t.mergeMarks([-1, 1001], win, 1000), [], 'marks outside the window are left out');
  assert.deepEqual(t.mergeMarks([0, 1000], win, 1000).map((m) => m.x), [0, 1000], 'both ends are kept');
  assert.equal(t.mergeMarks([0, 500, 1000], win, 0)[0].count, 3, 'a track of no width merges everything');
  const many = Array.from({ length: 500 }, (_, i) => i);
  const total = t.mergeMarks(many, { from: 0, to: 499 }, 100).reduce((n, m) => n + m.count, 0);
  assert.equal(total, 500, 'no mark is lost when merging');
  const original = [3, 1, 2];
  t.mergeMarks(original, win, 1000);
  assert.deepEqual(original, [3, 1, 2], 'the caller\'s list is not reordered');
});

test('the time bubble at both edges and in between', () => {
  assert.equal(t.clampBubble(0, 80, 400), 0);
  assert.equal(t.clampBubble(39, 80, 400), 0);
  assert.equal(t.clampBubble(40, 80, 400), 0);
  assert.equal(t.clampBubble(41, 80, 400), 1);
  assert.equal(t.clampBubble(200, 80, 400), 160);
  assert.equal(t.clampBubble(360, 80, 400), 320);
  assert.equal(t.clampBubble(361, 80, 400), 320);
  assert.equal(t.clampBubble(400, 80, 400), 320);
  assert.equal(t.clampBubble(-50, 80, 400), 0);
  assert.equal(t.clampBubble(9999, 80, 400), 320);
  assert.equal(t.clampBubble(200, 400, 400), 0, 'a bubble as wide as the track sits at its start');
  assert.equal(t.clampBubble(200, 500, 400), 0);
});

test('the six-hour window at the start and the end of the day, and zooming', () => {
  const from = 0;
  const to = 24 * H;
  assert.deepEqual(t.nearWindow(0, from, to), { from: 0, to: 6 * H });
  assert.deepEqual(t.nearWindow(2 * H, from, to), { from: 0, to: 6 * H });
  assert.deepEqual(t.nearWindow(3 * H, from, to), { from: 0, to: 6 * H });
  assert.deepEqual(t.nearWindow(3 * H + M, from, to), { from: M, to: 6 * H + M });
  assert.deepEqual(t.nearWindow(21 * H, from, to), { from: 18 * H, to: 24 * H });
  assert.deepEqual(t.nearWindow(24 * H, from, to), { from: 18 * H, to: 24 * H });
  assert.deepEqual(t.nearWindow(-H, from, to), { from: 0, to: 6 * H }, 'a playhead before the day');
  assert.deepEqual(t.nearWindow(30 * H, from, to), { from: 18 * H, to: 24 * H }, 'a playhead after the day');
  assert.deepEqual(t.nearWindow(H, 0, 4 * H), { from: 0, to: 4 * H }, 'a day shorter than six hours is shown whole');
  assert.deepEqual(t.zoomWindow('day', 5 * H, from, to), { from, to });
  assert.deepEqual(t.zoomWindow('near', 12 * H, from, to), { from: 9 * H, to: 15 * H });
  assert.deepEqual(t.zoomWindow('anything else', 12 * H, from, to), { from: 9 * H, to: 15 * H });
  for (let p = 0; p <= 24 * H; p += 37 * M) {
    const w = t.nearWindow(p, from, to);
    assert.ok(w.from >= from && w.to <= to && w.to - w.from === 6 * H, `playhead ${p}`);
    assert.ok(p < from || p > to || (p >= w.from && p <= w.to), `the playhead ${p} is outside its own window`);
  }
});

test('a day with a clock change: windows, ticks and stepping', () => {
  inZone('America/New_York', () => {
    const from = dayStart('2026-03-08').getTime();
    const to = dayStart('2026-03-09').getTime();
    assert.equal(to - from, 23 * H);
    const ticks = t.hourTicks({ from, to }, 1);
    const hours = ticks.map((x) => x.hour);
    assert.equal(hours.includes(2), false, '2 am does not exist on this day');
    assert.equal(hours.length, 24, 'midnight to midnight is 23 real hours, 24 marks with both ends');
    for (let i = 1; i < ticks.length; i++) assert.ok(ticks[i].fraction > ticks[i - 1].fraction);
    assert.equal(ticks[0].fraction, 0);
    assert.equal(ticks[ticks.length - 1].fraction, 1);
    const w = t.nearWindow(to - H, from, to);
    assert.equal(w.to, to);
    assert.equal(w.to - w.from, 6 * H);
    assert.equal(t.stepTime(to - 30 * 1000, 1, 0, from, to), to);

    const fallFrom = dayStart('2026-11-01').getTime();
    const fallTo = dayStart('2026-11-02').getTime();
    assert.equal(fallTo - fallFrom, 25 * H);
    const fall = t.hourTicks({ from: fallFrom, to: fallTo }, 1).map((x) => x.hour);
    assert.equal(fall.filter((h) => h === 1).length, 2, '1 am happens twice');
    assert.equal(fall.length, 26);
    const every3 = t.hourTicks({ from: fallFrom, to: fallTo }, 3).map((x) => x.hour);
    assert.deepEqual(every3, [0, 3, 6, 9, 12, 15, 18, 21, 0]);
  });
});

test('empty, single-segment and back-to-back days', () => {
  const win = { from: 0, to: 24 * H };
  assert.deepEqual(t.stretches([], win), []);
  assert.equal(t.findSegment([], 5), null);
  assert.equal(t.nextSegment([], {}), null);
  assert.equal(t.nextMotion([], 0), null);
  const one = [{ start: 6 * H, end: 7 * H }];
  const [only] = t.stretches(one, win);
  assert.equal(only.left, 0.25);
  assert.ok(Math.abs(only.width - 1 / 24) < 1e-12);
  assert.deepEqual(t.findSegment(one, 6 * H + 30 * 1000), { segment: one[0], offset: 30 });
  assert.deepEqual(t.findSegment(one, 5 * H), { segment: one[0], offset: 0 });
  assert.equal(t.findSegment(one, 7 * H), null, 'the end of the last segment has nothing after it');
  assert.equal(t.nextSegment(one, one[0]), null);
  assert.equal(t.nextSegment(one, { start: 6 * H, end: 7 * H }), null, 'nothing starts after it');
  const pair = [{ start: 0, end: H }, { start: H, end: 2 * H }];
  assert.equal(t.findSegment(pair, H).segment, pair[1], 'a moment on the join plays the later segment');
  assert.deepEqual(t.stretches([{ start: -H, end: 25 * H }], win), [{ left: 0, width: 1 }]);
  assert.deepEqual(t.stretches([{ start: 5 * H, end: 5 * H }, { start: 9 * H, end: 8 * H }], win), [], 'empty and backwards segments are skipped');
});

test('stepping and clips at the very ends of the day', () => {
  const from = 0;
  const to = 24 * H;
  assert.equal(t.stepTime(0, -1, 0, from, to), 0);
  assert.equal(t.stepTime(to, 1, 20, from, to), to);
  assert.equal(t.stepTime(30 * M, -1, 16, from, to), 15 * M);
  assert.deepEqual([0, 5, 6, 15, 16, 100].map(t.stepSize), [M, M, 5 * M, 5 * M, 15 * M, 15 * M]);
  assert.deepEqual(t.clipSpan(0, from, to), { from: 0, to: M });
  assert.deepEqual(t.clipSpan(to, from, to), { from: to - M, to });
  assert.deepEqual(t.clipSpan(12 * H, from, to), { from: 12 * H - M, to: 12 * H + M });
});

test('hour labels for every hour', () => {
  const labels = Array.from({ length: 24 }, (_, h) => t.hourLabel(h));
  assert.equal(labels[0], 'Midnight');
  assert.equal(labels[12], 'Noon');
  assert.equal(labels[1], '1 am');
  assert.equal(labels[11], '11 am');
  assert.equal(labels[13], '1 pm');
  assert.equal(labels[23], '11 pm');
  for (const l of labels) assert.doesNotMatch(l, /^0 |NaN|undefined/);
});

test('W10: Rewind 10 s at the start of a file after a gap goes to the end of the file before it', () => {
  const S = 1000;
  const first = { start: 0, end: 60 * S };
  const second = { start: 300 * S, end: 360 * S };
  const segs = [first, second];
  assert.equal(t.rewindTarget(segs, 302 * S, 10), 50 * S, 'the last ten seconds before the gap, not the same spot again');
  assert.equal(t.rewindTarget(segs, 330 * S, 10), 320 * S, 'inside a file it is plain ten seconds');
  assert.equal(t.rewindTarget(segs, 5 * S, 10, 0), 0, 'never before the day starts');
  assert.equal(t.rewindTarget([second], 302 * S, 10, 0), 292 * S, 'nothing earlier: plain ten seconds');
  const found = t.findSegment(segs, t.rewindTarget(segs, 302 * S, 10));
  assert.equal(found.segment, first);
});

test('W2: today\'s list is read again when playback reaches what was known; other days never', () => {
  const segs = [{ start: 0, end: 60000 }, { start: 60000, end: 120000 }];
  assert.equal(t.shouldRefreshDay({ day: '2026-11-30', today: '2026-11-30', segments: segs, t: 70000 }), true, 'playing the last known minute');
  assert.equal(t.shouldRefreshDay({ day: '2026-11-30', today: '2026-11-30', segments: segs, t: 10000 }), false, 'more is already known');
  assert.equal(t.shouldRefreshDay({ day: '2026-11-29', today: '2026-11-30', segments: segs, t: 70000 }), false);
  assert.equal(t.shouldRefreshDay({ day: '2026-11-30', today: '2026-11-30', segments: [], t: 0 }), true);
  assert.equal(t.shouldRefreshDay({ day: '2026-11-30', today: '2026-12-01', segments: segs, t: 70000 }), false, 'after midnight the old day is complete');
});

test('the file after the one playing is found in a list read again since (same id, new object)', () => {
  const old = [{ id: 'a', start: 0, end: 62000 }];
  const fresh = [{ id: 'a', start: 0, end: 62000 }, { id: 'b', start: 60000, end: 122000 }];
  assert.equal(t.nextSegment(fresh, old[0]), fresh[1]);
  assert.equal(t.sameSegment(old[0], fresh[0]), true);
  assert.equal(t.sameSegment(old[0], fresh[1]), false);
  assert.equal(t.sameSegment({ start: 0 }, { start: 0 }), false, 'without ids only the same object matches');
  const gone = { id: 'x', start: 100000, end: 160000 };
  assert.equal(t.nextSegment(fresh, gone), null, 'nothing starts after a file that has gone');
  assert.equal(t.nextSegment(fresh, { id: 'y', start: 30000, end: 90000 }), fresh[1], 'a file that has gone is followed by the first one after it');
  assert.equal(t.nextSegment([...fresh, { id: 'c', start: 120000, end: 180000 }], gone).id, 'c');
  assert.equal(t.nextSegment(fresh, null), null);
});

test('at the end of the newest file, playback waits for the next minute and then carries on', async () => {
  const a = { id: 'a', start: 0, end: 62000 };
  let list = [{ ...a }];
  let refreshes = 0;
  const waits = [];
  const next = await t.nextToPlay({
    finished: a,
    segments: () => list,
    refresh: async () => {
      refreshes++;
      list = refreshes < 3 ? [{ ...a }] : [{ ...a }, { id: 'b', start: 60000, end: 122000 }];
    },
    keepTrying: () => refreshes < 10,
    wait: async (ms) => waits.push(ms),
    retryMs: 3000,
  });
  assert.equal(next.id, 'b');
  assert.equal(refreshes, 3, 'read the list again until the new minute appeared');
  assert.deepEqual(waits, [3000, 3000], 'the first read is at once, then every few seconds');
});

test('the wait for the next minute stops when the person pauses, picks another time or the day is over', async () => {
  const a = { id: 'a', start: 0, end: 62000 };
  let going = true;
  let refreshes = 0;
  const next = await t.nextToPlay({
    finished: a,
    segments: () => [a],
    refresh: async () => {
      refreshes++;
    },
    keepTrying: () => going,
    wait: async () => {
      going = false;
    },
  });
  assert.equal(next, null);
  assert.equal(refreshes, 1);
  const already = await t.nextToPlay({ finished: a, segments: () => [a, { id: 'b', start: 60000, end: 120000 }], refresh: async () => assert.fail('no read needed'), keepTrying: () => false, wait: async () => {} });
  assert.equal(already.id, 'b', 'a listed next file plays even on an earlier day');
});

test('a rebuilt Recordings screen picks up where the old one was, only right after and at the same address', () => {
  const saved = { camera: 'cam1', day: '2026-11-30', addressT: '2026-11-30T10:00:00.000Z', t: 1000, playing: true, at: 50000 };
  const q = { camera: 'cam1', day: '2026-11-30', t: '2026-11-30T10:00:00.000Z' };
  assert.deepEqual(t.resumePlace(saved, q, 51000), { t: 1000, playing: true });
  assert.equal(t.resumePlace(saved, q, 60000), null, 'too long ago');
  assert.equal(t.resumePlace(saved, { ...q, camera: 'cam2' }, 51000), null, 'another camera was asked for');
  assert.equal(t.resumePlace(saved, { ...q, t: '2026-11-30T11:00:00.000Z' }, 51000), null, 'another time was asked for');
  assert.equal(t.resumePlace(null, q, 51000), null);
  assert.deepEqual(t.resumePlace({ ...saved, addressT: undefined, playing: false }, { camera: 'cam1', day: '2026-11-30' }, 51000), { t: 1000, playing: false });
});

test('away from home no next minute can come, so playback at the end of the newest file does not wait', async () => {
  assert.equal(t.nextMinuteCanCome({ day: '2026-12-01', today: '2026-12-01', atHome: true }), true);
  assert.equal(t.nextMinuteCanCome({ day: '2026-12-01', today: '2026-12-01' }), true, 'at home unless told otherwise');
  assert.equal(t.nextMinuteCanCome({ day: '2026-12-01', today: '2026-12-01', atHome: false }), false);
  assert.equal(t.nextMinuteCanCome({ day: '2026-11-30', today: '2026-12-01', atHome: true }), false, 'an earlier day is finished');

  const a = { id: 'a', start: 0, end: 62000 };
  let atHome = false;
  let waits = 0;
  let refreshes = 0;
  const waiting = () => t.nextToPlay({
    finished: a,
    segments: () => [a],
    refresh: async () => {
      refreshes++;
    },
    keepTrying: () => t.nextMinuteCanCome({ day: 'd', today: 'd', atHome }),
    wait: async () => {
      waits++;
      atHome = false;
    },
  });
  assert.equal(await waiting(), null);
  assert.equal(waits, 0, 'away: it gives up at once, with no wait that could never end');
  assert.equal(refreshes, 0);

  atHome = true;
  assert.equal(await waiting(), null, 'home, then away again during the wait: it stops');
  assert.equal(waits, 1);
  assert.equal(refreshes, 1);
});
