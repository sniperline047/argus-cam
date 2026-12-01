import test from 'node:test';
import assert from 'node:assert/strict';
import * as t from '../../../web/src/timeline-math.js';

const S = 1000;
const M = 60 * S;
const base = Date.UTC(2026, 10, 30, 1, 11, 0);
const a = { id: 'a', start: base, end: base + 62 * S, skip: 0 };
const b = { id: 'b', start: base + 60 * S, end: base + 122 * S, skip: 2 };
const segs = [a, b];

test('at a join the next file starts after its covered seconds, so nothing plays twice', () => {
  assert.equal(t.joinOffset(b), 2);
  assert.equal(t.joinOffset({}), 0, 'a missing skip counts as 0');
  assert.equal(t.joinOffset({ skip: -3 }), 0);
  const endOfA = a.start + 62 * S;
  const startOfB = b.start + t.joinOffset(b) * S;
  assert.equal(startOfB, endOfA, 'the picture carries on from exactly where the last file ended');
});

test('the stamp never moves backwards during continuous play, but follows any seek', () => {
  const lastOfA = a.start + 61.9 * S;
  const firstOfBWithoutSkip = b.start;
  assert.equal(t.nextStamp(lastOfA, firstOfBWithoutSkip, true), lastOfA);
  assert.equal(t.nextStamp(lastOfA, lastOfA + 100, true), lastOfA + 100);
  assert.equal(t.nextStamp(lastOfA, base, false), base, 'a seek backwards moves the stamp at once');
  assert.equal(t.nextStamp(undefined, base, true), base);
});

test('a moment covered by two segments plays from the earlier one unless within its last half second', () => {
  const inOverlap = base + 61 * S;
  assert.deepEqual(t.findSegment(segs, inOverlap), { segment: a, offset: 61 });
  const lastHalf = a.end - 400;
  assert.equal(t.findSegment(segs, lastHalf).segment, b);
  assert.equal(t.findSegment(segs, lastHalf).offset, (lastHalf - b.start) / S);
  assert.deepEqual(t.findSegment(segs, base + 90 * S), { segment: b, offset: 30 });
});

test('Rewind 10 s and Skip 10 s across a join land on the right moment by time', () => {
  const playhead = base + 58 * S;
  const skipTo = playhead + 10 * S;
  const found = t.findSegment(segs, skipTo);
  assert.equal(found.segment, b);
  assert.equal(found.segment.start + found.offset * S, skipTo);
  const rewindFrom = b.start + 5 * S;
  const back = t.findSegment(segs, rewindFrom - 10 * S);
  assert.equal(back.segment, a);
  assert.equal(back.segment.start + back.offset * S, rewindFrom - 10 * S);
});

test('overlapping segments draw as one continuous stretch', () => {
  assert.deepEqual(t.joinSegments(segs), [{ start: a.start, end: b.end }]);
  const win = { from: base, to: base + 4 * M };
  assert.equal(t.stretches(segs, win).length, 1);
  assert.equal(t.joinSegments([a, { start: base + 5 * M, end: base + 6 * M }]).length, 2, 'a real gap stays a gap');
  assert.deepEqual(t.joinSegments([b, a]), [{ start: a.start, end: b.end }], 'order does not matter');
});

test('"Playing now" only while the playhead is inside the event', () => {
  const m = { time: base + 30 * S };
  assert.equal(t.playingNow(base + 12 * S, m), false, '18 s before');
  assert.equal(t.playingNow(base + 30 * S, m), true);
  assert.equal(t.playingNow(base + 59 * S, m), true);
  assert.equal(t.playingNow(base + 61 * S, m), false);
  assert.equal(t.playingNow(base + 40 * S, { time: base + 30 * S, end: base + 35 * S }), false, 'past its end');
  assert.equal(t.playingNow(undefined, m), false);
});

import { pickNext } from '../../../web/src/focus.js';

test('TV Recordings: Right from "Next motion" goes to the motion list beside the video, not a camera chip above', () => {
  const nextMotion = { left: 420, top: 417, width: 120, height: 62 };
  const cameraChip = { left: 700, top: 30, width: 180, height: 48 };
  const motionRow = { left: 808, top: 400, width: 400, height: 100 };
  assert.equal(pickNext(nextMotion, [cameraChip, motionRow], 'right'), 1);
});

import { activityEmpty, filterEvents } from '../../../web/src/store.js';

test('Activity with events that do not match the filter names the filter, with Show everything', () => {
  const events = [{ id: 2, kind: 'motion', time: '2026-11-30T01:00:00Z' }, { id: 1, kind: 'motion', time: '2026-11-30T00:00:00Z' }];
  assert.equal(filterEvents(events, 'offline').length, 0);
  assert.deepEqual(activityEmpty(events, 'offline'), { text: 'No camera has gone offline', offerAll: true });
  assert.deepEqual(activityEmpty([{ id: 1, kind: 'offline' }], 'motion'), { text: 'No motion yet', offerAll: true });
  assert.deepEqual(activityEmpty([], 'motion'), { text: 'Nothing has happened yet', offerAll: false }, 'W17: no "Show everything" when there is nothing at all');
  assert.deepEqual(activityEmpty([], 'all'), { text: 'Nothing has happened yet', offerAll: false });
});

import { plainDetail, recordingsView } from '../../../web/src/store.js';

test('server notes never show API paths or addresses', () => {
  assert.equal(plainDetail('Recording on motion is not available yet (see GET /api/recordings/status).'), 'Recording on motion is not available yet.');
  assert.equal(plainDetail('Motion is checked by /api/motion/sensitivity every second'), 'Motion is checked by every second');
  assert.equal(plainDetail('Upload to https://bucket.example.com/x failed'), 'Upload to failed');
  assert.equal(plainDetail('/api/x'), '');
  assert.equal(plainDetail(undefined), '');
  assert.equal(plainDetail('The camera server is low on space.'), 'The camera server is low on space.');
  assert.doesNotMatch(recordingsView({ mode: 'always', recordingNow: false, detail: 'Waiting for /api/recordings/segments' }).detail, /\/api\//);
});
