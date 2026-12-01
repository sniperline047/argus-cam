import test from 'node:test';
import assert from 'node:assert/strict';
import * as p from '../../../web/src/poll.js';
import { failureAction, errorKind, ApiError } from '../../../web/src/api.js';

test('poll pauses by role', () => {
  assert.equal(p.pollInterval('admin'), 10000);
  assert.equal(p.pollInterval('viewer'), 10000);
  assert.equal(p.pollInterval('pending'), 5000);
  assert.equal(p.pollInterval('blocked'), 30000);
  assert.equal(p.pollInterval(null), 30000);
});

test('errors back off 10, 20, 40, 60 seconds and a success returns to 10', () => {
  let d = 10000;
  const seen = [];
  for (let i = 0; i < 5; i++) {
    d = p.nextDelay(d, false, 10000);
    seen.push(d);
  }
  assert.deepEqual(seen, [20000, 40000, 60000, 60000, 60000]);
  assert.equal(p.nextDelay(60000, true, 10000), 10000);
  assert.equal(p.nextDelay(30000, false, 30000), 60000);
});

test('role changes', () => {
  assert.deepEqual(p.roleTransition('admin', 'pending'), { dropPlayers: true, clearAdminData: true, startWatching: false, reroute: true });
  assert.deepEqual(p.roleTransition('viewer', 'admin'), { dropPlayers: false, clearAdminData: false, startWatching: false, reroute: true });
  assert.deepEqual(p.roleTransition('blocked', 'viewer'), { dropPlayers: false, clearAdminData: false, startWatching: true, reroute: true });
  assert.deepEqual(p.roleTransition(null, 'pending'), { dropPlayers: false, clearAdminData: false, startWatching: false, reroute: true });
  assert.equal(p.roleTransition('admin', 'admin').reroute, false);
});

test('an older answer never lands after a newer one', () => {
  const g = p.createGenerations();
  const first = g.begin('cameras');
  const second = g.begin('cameras');
  assert.equal(g.isLatest('cameras', first), false);
  assert.equal(g.isLatest('cameras', second), true);
  assert.equal(g.isLatest('events', g.begin('events')), true);
});

test('many callers share one /api/me reload', async () => {
  let calls = 0;
  let release;
  const reload = p.shared(() => { calls++; return new Promise((r) => { release = r; }); });
  const a = reload();
  const b = reload();
  await Promise.resolve();
  assert.equal(a, b);
  release('done');
  assert.equal(await a, 'done');
  assert.equal(calls, 1);
  const c = reload();
  await Promise.resolve();
  release('again');
  assert.equal(await c, 'again');
  assert.equal(calls, 2);
});

test('what a failed call leads to', () => {
  assert.equal(failureAction(new ApiError('network', 0, 'x')), 'offline');
  assert.equal(failureAction(new ApiError(errorKind(403, 'no'), 403, 'no')), 'recheck');
  assert.equal(failureAction(new ApiError(errorKind(401), 401, 'x')), 'recheck');
  assert.equal(failureAction(new ApiError(errorKind(421), 421, 'unknown host')), 'recheck');
  assert.equal(failureAction(new ApiError(errorKind(403, 'this device is blocked'), 403, 'x')), 'recheck');
  assert.equal(failureAction(new ApiError(errorKind(502), 502, 'x')), 'show');
  assert.equal(failureAction(null), 'show');
});

test('what each role polls', () => {
  assert.deepEqual(p.pollPlan('admin'), ['me', 'cameras', 'events', 'recordings', 'settings', 'devices']);
  assert.deepEqual(p.pollPlan('viewer'), ['me', 'cameras', 'events', 'recordings', 'settings'], 'settings are polled so a change made on another device shows here');
  assert.deepEqual(p.pollPlan('pending'), ['me']);
  assert.deepEqual(p.pollPlan('blocked'), ['me'], 'a blocked device keeps asking, slowly, so it can recover');
});

test('leaving the home network frees the live pictures once; coming home needs nothing dropped', () => {
  assert.deepEqual(p.homeTransition(true, false), { dropPlayers: true, returned: false });
  assert.deepEqual(p.homeTransition(false, false), { dropPlayers: false, returned: false }, 'still away: nothing more to drop');
  assert.deepEqual(p.homeTransition(false, true), { dropPlayers: false, returned: true });
  assert.deepEqual(p.homeTransition(true, true), { dropPlayers: false, returned: false });
});
