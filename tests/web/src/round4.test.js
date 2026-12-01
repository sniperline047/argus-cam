import test from 'node:test';
import assert from 'node:assert/strict';
import * as t from '../../../web/src/timeline-math.js';
import { pickNext } from '../../../web/src/focus.js';

const M = 60000;
const H = 60 * M;

test('a day with under an hour recorded starts zoomed to fit what exists', () => {
  const segs = [{ start: 6 * H, end: 6 * H + M }, { start: 6 * H + 2 * M, end: 6 * H + 3 * M }];
  assert.equal(t.recordedTotal(segs), 2 * M);
  assert.equal(t.defaultZoom(segs), 'fit');
  assert.equal(t.defaultZoom([{ start: 0, end: 2 * H }]), 'near');
  assert.equal(t.defaultZoom([]), 'near');
  const w = t.fitWindow(segs, 0, 24 * H);
  assert.ok(w.from <= 6 * H && w.to >= 6 * H + 3 * M, 'covers everything recorded');
  assert.equal(w.to - w.from, 15 * M, 'at least fifteen minutes wide');
  assert.deepEqual(t.zoomWindow('fit', 6 * H + M, 0, 24 * H, segs), w);
  assert.deepEqual(t.zoomWindow('fit', 20 * H, 0, 24 * H, segs), t.nearWindow(20 * H, 0, 24 * H), 'a playhead outside the recording falls back to six hours');
  assert.equal(t.fitWindow([], 0, 24 * H), null);
  const edge = t.fitWindow([{ start: 0, end: M }], 0, 24 * H);
  assert.ok(edge.from >= 0, 'stays inside the day');
});

test('three minutes of recording is visible: the fitted window makes them wide on the track', () => {
  const segs = [{ start: 6 * H, end: 6 * H + 3 * M }];
  const w = t.zoomWindow('fit', 6 * H + M, 0, 24 * H, segs);
  const [s] = t.stretches(segs, w);
  assert.ok(s.width * 960 > 100, `drawn ${Math.round(s.width * 960)}px wide on a 960px track`);
});

test('TV Live: Right from the large tile goes to the top small tile', () => {
  const big = { left: 170, top: 100, width: 700, height: 400 };
  const top = { left: 900, top: 100, width: 340, height: 190 };
  const bottom = { left: 900, top: 310, width: 340, height: 190 };
  assert.equal(pickNext(big, [bottom, top], 'right'), 1);
  assert.equal(pickNext(big, [top, bottom], 'right'), 0);
});

import { alertsGoNowhere } from '../../../web/src/store.js';

test('alerts switched on with only the log to send to go nowhere', () => {
  assert.equal(alertsGoNowhere({ cameras: { a: { motionAlerts: true } }, alertSender: 'log' }), true);
  assert.equal(alertsGoNowhere({ problems: { cameraOffline: true } }), true, 'no sender named means the log');
  assert.equal(alertsGoNowhere({ problems: { cameraOffline: true }, alertSender: 'ntfy' }), false);
  assert.equal(alertsGoNowhere({ cameras: { a: { motionAlerts: false } }, problems: { cameraOffline: false, routerDown: false }, alertSender: 'log' }), false, 'nothing switched on');
  assert.equal(alertsGoNowhere(null), false);
});

import { statusLine, recordingsView } from '../../../web/src/store.js';
import { tileWords } from '../../../web/src/tile-state.js';

test('the summary counts only cameras showing a picture', () => {
  const cams = [{ id: 'a', state: 'live' }, { id: 'b', state: 'live' }, { id: 'c', state: 'live' }];
  assert.equal(statusLine(cams, new Set(['a', 'b', 'c'])).text, '3 cameras live');
  const starting = cams.map((c) => ({ ...c, state: 'starting' }));
  assert.equal(statusLine(starting, new Set(['a', 'b'])).text, '2 cameras live', 'before the first search only pictures count');
  assert.equal(statusLine(cams).text, '3 cameras live', 'without the picture set, the server state alone');
});

test('a connecting tile says so once, in its name bar only', () => {
  assert.equal(tileWords('connecting').overlay, '');
  assert.equal(tileWords('reconnecting').overlay, '');
  assert.equal(tileWords('connecting').word, 'Connecting…');
});

test('"Recording has just started": the next step is to check again, not Settings', () => {
  const v = recordingsView({ mode: 'always', recordingNow: true, hasRecordings: false }, { admin: true });
  assert.deepEqual([v.detail, v.checkAgain, v.action], ['Recording has just started. Check again in a minute.', true, null]);
  const off = recordingsView({ mode: 'always', recordingNow: false, hasRecordings: false }, { admin: true, anyOn: false });
  assert.deepEqual([off.checkAgain, off.action.label], [false, 'Choose cameras']);
});
