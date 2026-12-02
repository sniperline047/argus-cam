import test from 'node:test';
import assert from 'node:assert/strict';
import * as s from '../../../web/src/store.js';
import { resolve, tabsFor } from '../../../web/src/router.js';

const cam = (id, state) => ({ id, name: id, state });

test('store notifies only on real changes', () => {
  const st = s.createStore({ a: 1 });
  let n = 0;
  const off = st.subscribe(() => n++);
  st.set({ a: 1 });
  st.set({ a: 2 });
  assert.equal(n, 1);
  off();
  st.set({ a: 3 });
  assert.equal(n, 1);
  assert.equal(st.get().a, 3);
});

test('camerasPatch keeps the same array when nothing changed and trims names', () => {
  const state = s.initialState();
  const p1 = s.camerasPatch(state, { atHome: true, ptzEnabled: false, cameras: [{ id: 'c', name: 'A very long camera name here', state: 'live' }] });
  assert.equal(p1.cameras[0].name.length, 20);
  const p2 = s.camerasPatch({ ...state, cameras: p1.cameras }, { atHome: true, cameras: [{ id: 'c', name: 'A very long camera name here', state: 'live' }] });
  assert.equal('cameras' in p2, false);
  assert.equal(p2.ptzEnabled, false);
  assert.equal(s.camerasPatch(state, { atHome: false, cameras: [] }).atHome, false);
});

test('statusLine', () => {
  assert.deepEqual(s.statusLine([cam('a', 'live'), cam('b', 'live'), cam('c', 'live')]), { text: '3 cameras live', kind: 'ok', offline: [] });
  assert.deepEqual(s.statusLine([cam('a', 'live'), cam('b', 'offline'), cam('c', 'live')]), { text: '1 camera offline', kind: 'warning', offline: ['b'] });
  assert.equal(s.statusLine([]).text, 'No cameras yet');
  assert.equal(s.statusLine([cam('a', 'offline')]).text, 'Camera offline');
});

test('mergeEvents holds the list still while a row has focus', () => {
  const shown = [{ id: 5 }, { id: 4 }];
  const incoming = [{ id: 7 }, { id: 6 }, { id: 5 }, { id: 4 }];
  assert.deepEqual(s.mergeEvents(shown, incoming, false), { events: incoming, newEvents: [] });
  assert.deepEqual(s.mergeEvents(shown, incoming, true), { events: shown, newEvents: [{ id: 7 }, { id: 6 }] });
  assert.deepEqual(s.mergeEvents([], incoming, true), { events: incoming, newEvents: [] });
  assert.equal(s.newEventsLabel(1), '1 new event');
  assert.equal(s.newEventsLabel(3), '3 new events');
});

test('filters and day groups', () => {
  const ev = [
    { id: 3, kind: 'motion', time: new Date(2026, 10, 30, 21).toISOString() },
    { id: 2, kind: 'offline', time: new Date(2026, 10, 30, 9).toISOString() },
    { id: 1, kind: 'online', time: new Date(2026, 10, 29, 9).toISOString() },
    { id: 0, kind: 'router_down', time: new Date(2026, 10, 29, 8).toISOString() },
  ];
  assert.deepEqual(s.filterEvents(ev, 'motion').map((e) => e.id), [3]);
  assert.deepEqual(s.filterEvents(ev, 'offline').map((e) => e.id), [2, 1], 'an event of a kind that no longer exists is not a camera going offline');
  assert.equal(s.filterEvents(ev, 'all').length, 4, 'but it still shows under All');
  assert.deepEqual(s.groupByDay(ev).map((g) => [g.day, g.events.length]), [['2026-11-30', 2], ['2026-11-29', 2]]);
});

test('eventWords uses the agreed wording', () => {
  const cams = [{ id: 'cam1', name: 'Patio' }];
  const t = (h, m) => new Date(2026, 10, 30, h, m).toISOString();
  const online = { id: 2, kind: 'online', camera: 'cam1', time: t(15, 25) };
  const offline = { id: 1, kind: 'offline', camera: 'cam1', time: t(15, 5) };
  const list = [online, offline];
  assert.deepEqual(s.eventWords({ kind: 'motion', camera: 'cam1', time: t(21, 31), recorded: true }, cams), { title: 'Patio', sub: 'Motion · 9:31 pm' });
  assert.deepEqual(s.eventWords({ kind: 'motion', camera: 'cam1', time: t(21, 31) }, cams), { title: 'Patio', sub: 'Motion · 9:31 pm · No recording' });
  assert.deepEqual(s.eventWords(offline, cams, list), { title: 'Patio', sub: 'Offline · 3:05 pm' });
  assert.equal(s.eventWords(online, cams, list).sub, 'Back online · 3:25 pm · Offline for 20 minutes');
  assert.equal(s.eventWords({ ...online, id: 9 }, cams, [{ ...online, id: 9 }]).sub, 'Back online · 3:25 pm');
  assert.deepEqual(s.eventWords({ kind: 'disk_low', time: t(9, 10) }, cams), { title: 'Storage', sub: 'Recording stopped: disk full · 9:10 am' });
  assert.deepEqual(s.eventWords({ kind: 'recording_problem', camera: 'cam1', time: t(9, 10) }, cams), { title: 'Patio', sub: 'Not recording · 9:10 am' });
  assert.equal(s.eventWords({ kind: 'recording_ok', camera: 'cam1', time: t(9, 10) }, cams).sub, 'Recording again · 9:10 am');
  assert.equal(s.eventWords({ kind: 'disk_ok', time: t(9, 10) }, cams).sub, 'Recording can continue · 9:10 am');
});

test('eventTarget: a recorded motion opens Recordings; offline and back online open the camera', () => {
  const time = new Date(2026, 10, 30, 21, 10).toISOString();
  assert.deepEqual(s.eventTarget({ kind: 'offline', camera: 'cam2', time }), { name: 'camera', id: 'cam2', query: {} });
  assert.deepEqual(s.eventTarget({ kind: 'online', camera: 'cam2', time }), { name: 'camera', id: 'cam2', query: {} });
  assert.equal(s.eventTarget({ kind: 'disk_low', time }), null);
  assert.equal(s.eventTarget({ kind: 'router_down', router: 'r', time }), null, 'an event of a kind that no longer exists leads nowhere');
});

test('an event of a kind the page does not know, such as one from an earlier version, gets generic words', () => {
  const cams = [{ id: 'cam1', name: 'Patio' }];
  const time = new Date(2026, 10, 1, 10, 2).toISOString();
  for (const kind of ['router_down', 'router_up', 'something_new']) {
    assert.deepEqual(s.eventWords({ id: 3, kind, router: 'router1', time }, cams), { title: 'Argus', sub: '10:02 am' }, kind);
    assert.deepEqual(s.eventWords({ id: 3, kind, camera: 'cam1', time }, cams), { title: 'Patio', sub: '10:02 am' }, `${kind} about a camera`);
    assert.equal(s.eventTarget({ id: 3, kind, camera: 'cam1', time }, cams, true), null, kind);
    assert.equal(s.eventHasRecording({ id: 3, kind, time }), false, kind);
  }
  const list = [{ id: 4, kind: 'router_up', time }, { id: 3, kind: 'router_down', time }, { id: 2, kind: 'offline', camera: 'cam1', time }];
  assert.deepEqual(s.groupByDay(list).map((g) => g.events.length), [3]);
  assert.deepEqual(s.filterEvents(list, 'all').map((e) => e.id), [4, 3, 2]);
});

test('groupDevices and the admin-only waiting badge', () => {
  const devices = [{ id: 1, role: 'pending' }, { id: 2, role: 'viewer' }, { id: 3, role: 'blocked' }, { id: 4, role: 'admin' }];
  const g = s.groupDevices(devices);
  assert.deepEqual([g.waiting.length, g.allowed.length, g.blocked.length], [1, 2, 1]);
  assert.equal(s.waitingCount({ me: { role: 'admin' }, devices }), 1);
  assert.equal(s.waitingCount({ me: { role: 'viewer' }, devices }), 0);
  assert.equal(s.waitingCount({ me: { role: 'admin' }, devices: null }), 0);
});

test('applySettings deep-merges and cameraSwitchChange sends both switches', () => {
  const settings = { cameras: { cam1: { motionAlerts: true, recording: false } }, problems: { cameraOffline: true, routerDown: true }, recording: { mode: 'off', keepDays: 14 } };
  const change = s.cameraSwitchChange(settings, 'cam1', 'recording', true);
  assert.deepEqual(change, { cameras: { cam1: { motionAlerts: true, recording: true } } });
  const next = s.applySettings(settings, { ...change, problems: { routerDown: false }, recording: { mode: 'always' } });
  assert.deepEqual(next.problems, { cameraOffline: true, routerDown: false });
  assert.deepEqual(next.recording, { mode: 'always', keepDays: 14 });
  assert.equal(next.cameras.cam1.recording, true);
  assert.equal(settings.cameras.cam1.recording, false);
  assert.deepEqual(s.cameraSwitchChange({}, 'new', 'motionAlerts', true), { cameras: { new: { motionAlerts: true, recording: false } } });
});

test('optimisticSettings shows the change at once and rolls back when refused', async () => {
  const settings = { problems: { cameraOffline: true } };
  const st = s.createStore({ settings, senders: [] });
  const seen = [];
  st.subscribe((x) => seen.push(x.settings.problems.cameraOffline));
  let errors = 0;
  let release;
  const pending = new Promise((r) => { release = r; });
  const p = s.optimisticSettings(st, { problems: { cameraOffline: false } }, () => pending.then(() => { throw new Error('no'); }), () => errors++);
  assert.equal(st.get().settings.problems.cameraOffline, false);
  release();
  assert.equal(await p, false);
  assert.equal(st.get().settings, settings);
  assert.equal(errors, 1);
  assert.deepEqual(seen, [false, true]);
});

test('optimisticSettings keeps the server answer when accepted', async () => {
  const st = s.createStore({ settings: { quietHours: { enabled: false } }, senders: [] });
  const ok = await s.optimisticSettings(st, { quietHours: { enabled: true } }, async () => ({ settings: { quietHours: { enabled: true, from: '22:00' } }, senders: ['log'] }), () => {});
  assert.equal(ok, true);
  assert.deepEqual(st.get().settings, { quietHours: { enabled: true, from: '22:00' } });
  assert.deepEqual(st.get().senders, ['log']);
});

test('summaries for the Settings list', () => {
  const cams = [{ id: 'a' }, { id: 'b' }, { id: 'c' }];
  const settings = { cameras: { a: { motionAlerts: true, recording: true }, b: { motionAlerts: true, recording: true } }, problems: { cameraOffline: true }, recording: { mode: 'always' } };
  assert.equal(s.alertsSummary(settings, cams), 'Motion on 2 cameras · Offline alerts on');
  assert.equal(s.storageSummary(settings, cams, { notSetUp: true }), 'Not recording right now · Backup not set up');
  assert.equal(s.storageSummary({ ...settings, recording: { mode: 'off' } }, cams, null), 'Recording off · Backup not set up');
});

test('role-based navigation: pending sees only waiting, viewer gets four tabs and reduced settings', () => {
  assert.equal(resolve({ name: 'live', query: {} }, 'pending').name, 'waiting');
  assert.deepEqual(tabsFor('viewer'), ['live', 'activity', 'recordings', 'settings']);
  assert.equal(resolve({ name: 'storage', query: {} }, 'viewer').name, 'settings');
});

function deferred() {
  let resolve;
  let reject;
  const promise = new Promise((a, b) => {
    resolve = a;
    reject = b;
  });
  return { promise, resolve, reject };
}

const flush = () => new Promise((r) => setImmediate(r));

test('optimistic change: shown before the server answers, then the server answer wins', async () => {
  const st = s.createStore({ settings: { problems: { cameraOffline: true, routerDown: true } }, senders: ['log'] });
  const shown = [];
  st.subscribe((x) => shown.push(x.settings.problems));
  const answer = deferred();
  let sent;
  const done = s.optimisticSettings(st, { problems: { routerDown: false } }, (change) => {
    sent = change;
    return answer.promise;
  }, () => assert.fail('no error expected'));
  assert.deepEqual(sent, { problems: { routerDown: false } });
  assert.deepEqual(st.get().settings.problems, { cameraOffline: true, routerDown: false });
  answer.resolve({ settings: { problems: { cameraOffline: true, routerDown: false } }, senders: ['log', 'ntfy'] });
  assert.equal(await done, true);
  assert.deepEqual(st.get().senders, ['log', 'ntfy']);
  assert.deepEqual(shown.map((p) => p.routerDown), [false, false]);
});

test('optimistic change: an answer without settings keeps the shown change', async () => {
  const st = s.createStore({ settings: { recording: { mode: 'off', keepDays: 14 } }, senders: ['log'] });
  assert.equal(await s.optimisticSettings(st, { recording: { keepDays: 7 } }, async () => null, () => {}), true);
  assert.deepEqual(st.get().settings.recording, { mode: 'off', keepDays: 7 });
  assert.deepEqual(st.get().senders, ['log']);
  assert.equal(await s.optimisticSettings(st, { recording: { keepDays: 9 } }, async () => ({ settings: { recording: { mode: 'off', keepDays: 9 } } }), () => {}), true);
  assert.deepEqual(st.get().senders, ['log'], 'senders left out of the answer are kept');
});

test('optimistic change: a failure puts back exactly what was there and says why', async () => {
  const before = { cameras: { cam1: { motionAlerts: true, recording: true } }, quietHours: { enabled: false, from: '22:00', to: '07:00' } };
  const st = s.createStore({ settings: before, senders: [] });
  const errors = [];
  const refusal = Object.assign(new Error('refused'), { kind: 'refused' });
  const ok = await s.optimisticSettings(st, { quietHours: { enabled: true } }, async () => { throw refusal; }, (e) => errors.push(e));
  assert.equal(ok, false);
  assert.equal(st.get().settings, before);
  assert.deepEqual(before.quietHours, { enabled: false, from: '22:00', to: '07:00' }, 'the old settings object was changed in place');
  assert.deepEqual(errors, [refusal]);
});

test('two quick changes: the later one stays shown even if the earlier answer arrives last', async () => {
  const st = s.createStore({ settings: { problems: { cameraOffline: true } }, senders: [] });
  const first = deferred();
  const second = deferred();
  const a = s.optimisticSettings(st, { problems: { cameraOffline: false } }, () => first.promise, () => {});
  const b = s.optimisticSettings(st, { problems: { cameraOffline: true } }, () => second.promise, () => {});
  second.resolve({ settings: { problems: { cameraOffline: true } } });
  await b;
  first.resolve({ settings: { problems: { cameraOffline: false } } });
  await a;
  assert.equal(st.get().settings.problems.cameraOffline, true);
});

test('two quick changes: the earlier one failing does not undo the later one', async () => {
  const st = s.createStore({ settings: { problems: { cameraOffline: true, routerDown: true } }, senders: [] });
  const first = deferred();
  const a = s.optimisticSettings(st, { problems: { cameraOffline: false } }, () => first.promise, () => {});
  const b = s.optimisticSettings(st, { problems: { routerDown: false } }, async () => ({ settings: { problems: { cameraOffline: true, routerDown: false } } }), () => {});
  await b;
  first.reject(new Error('no'));
  await a;
  assert.equal(st.get().settings.problems.routerDown, false);
});

test('a poll landing while a change is in flight', async () => {
  const st = s.createStore({ ...s.initialState(), settings: { problems: { cameraOffline: true } } });
  const answer = deferred();
  const done = s.optimisticSettings(st, { problems: { cameraOffline: false } }, () => answer.promise, () => {});
  st.set(s.camerasPatch(st.get(), { atHome: true, cameras: [{ id: 'cam1', name: 'Patio', state: 'live' }] }));
  await flush();
  assert.equal(st.get().settings.problems.cameraOffline, false, 'a cameras poll undid the shown change');
  assert.equal(st.get().cameras.length, 1);
  answer.resolve({ settings: { problems: { cameraOffline: false } } });
  assert.equal(await done, true);
  assert.equal(st.get().settings.problems.cameraOffline, false);
  assert.equal(st.get().cameras[0].name, 'Patio');
});

test('store.set with an empty patch or the same values does not notify', () => {
  const st = s.createStore({ a: 1, list: [1] });
  let n = 0;
  st.subscribe(() => n++);
  st.set({});
  st.set({ a: 1 });
  st.set({ list: st.get().list });
  assert.equal(n, 0);
  st.set({ list: [1] });
  assert.equal(n, 1, 'a new array is a change even with the same contents');
  const order = [];
  const off = st.subscribe(() => {
    order.push('first');
    off();
  });
  st.subscribe(() => order.push('second'));
  st.set({ a: 2 });
  st.set({ a: 3 });
  assert.deepEqual(order, ['first', 'second', 'second'], 'a subscriber leaving during a notification');
});

test('role changes between polls: what each role is shown', () => {
  const devices = [{ id: 'a', role: 'pending' }, { id: 'b', role: 'pending' }, { id: 'c', role: 'viewer' }];
  const counts = ['admin', 'viewer', 'pending', 'blocked'].map((role) => s.waitingCount({ me: { role }, devices }));
  assert.deepEqual(counts, [2, 0, 0, 0]);
  assert.equal(s.waitingCount({ me: null, devices }), 0);
  let route = { name: 'devices', query: {} };
  const seen = [];
  for (const role of ['admin', 'viewer', 'pending', 'blocked']) {
    route = resolve(route, role);
    seen.push(`${role}:${route.name}:${tabsFor(role).length}`);
  }
  assert.deepEqual(seen, ['admin:devices:4', 'viewer:settings:4', 'pending:waiting:0', 'blocked:waiting:0']);
});

test('camerasPatch handles an empty or odd answer', () => {
  const state = s.initialState();
  const p = s.camerasPatch(state, {});
  assert.equal(p.camerasLoaded, true);
  assert.equal(p.atHome, true, 'a missing atHome is read as at home');
  assert.equal(p.ptzEnabled, false);
  assert.equal('cameras' in p, false, 'no cameras and none before is not a change');
  const named = s.camerasPatch(state, { cameras: [{ id: 'x', name: '' }, { id: 'y', name: null }, { id: 'z', name: '   ' }] });
  assert.deepEqual(named.cameras.map((c) => c.name), ['Camera', 'Camera', 'Camera']);
});

test('names with markup, quotes, right-to-left marks and great length stay plain text', () => {
  const nasty = ['<img src=x onerror=alert(1)>', '"><script>alert(1)</script>', "O'Brien's \"patio\"", '‮gnp.exe', 'كاميرا الحديقة', '&lt;b&gt;', 'x'.repeat(5000)];
  const cams = nasty.map((name, i) => ({ id: `cam${i + 1}`, name, state: 'offline' }));
  const patched = s.camerasPatch(s.initialState(), { cameras: cams }).cameras;
  patched.forEach((c, i) => {
    const want = nasty[i].trim().length > 20 ? `${nasty[i].trim().slice(0, 19)}…` : nasty[i].trim();
    assert.equal(c.name, want, 'names are only cut, never changed');
  });
  for (const c of patched) {
    const words = s.eventWords({ kind: 'offline', camera: c.id, time: new Date(2026, 10, 30, 21, 10).toISOString() }, patched);
    assert.equal(words.title, c.name);
    assert.equal(words.sub, 'Offline · 9:10 pm');
  }
  const groups = s.groupDevices(nasty.map((name, i) => ({ id: `d${i}`, name, role: 'pending', code: '<b>1</b>' })));
  assert.equal(groups.waiting.length, nasty.length);
  assert.equal(groups.waiting[0].name, nasty[0]);
  assert.equal(groups.waiting[0].code, '<b>1</b>');
});

test('cameraName never cuts a character in half', () => {
  const name = s.camerasPatch(s.initialState(), { cameras: [{ id: 'c', name: '📷'.repeat(15) }] }).cameras[0].name;
  assert.equal(name.isWellFormed(), true);
});

test('eventWords for every kind with missing parts never says undefined', () => {
  const t = new Date(2026, 10, 30, 21, 10).toISOString();
  for (const kind of ['motion', 'offline', 'online', 'router_down', 'router_up', 'disk_low', 'disk_ok', 'recording_problem', 'recording_ok', 'something_new', undefined]) {
    for (const ev of [{ kind, time: t }, { kind, time: null }, { kind, camera: 'cam9', time: 'garbage' }, { kind }]) {
      const w = s.eventWords(ev, []);
      for (const part of [w.title, w.sub]) {
        assert.equal(typeof part, 'string');
        assert.doesNotMatch(part, /undefined|NaN|Invalid Date|null/, `${kind}: ${part}`);
      }
      assert.ok(w.title.length > 0, `${kind} has no title`);
    }
  }
});

test('back online says how long the camera was away, from older events of that camera only', () => {
  const at = (h, m) => new Date(2026, 10, 30, h, m).toISOString();
  const events = [
    { id: 5, kind: 'online', camera: 'cam1', time: at(22, 0) },
    { id: 4, kind: 'offline', camera: 'cam2', time: at(21, 50) },
    { id: 3, kind: 'offline', camera: 'cam1', time: at(20, 55) },
    { id: 2, kind: 'online', camera: 'cam1', time: at(20, 0) },
    { id: 1, kind: 'offline', camera: 'cam1', time: at(19, 0) },
  ];
  assert.equal(s.eventWords(events[0], [{ id: 'cam1', name: 'Patio' }], events).sub, 'Back online · 10:00 pm · Offline for 1 hour 5 minutes');
  assert.equal(s.eventWords(events[3], [{ id: 'cam1', name: 'Patio' }], events).sub, 'Back online · 8:00 pm · Offline for 1 hour');
  assert.equal(s.offlineLength([events[0]], events[0]), null);
  assert.equal(s.offlineLength([events[0], events[3]], events[0]), null, 'an earlier return means the outage start is not in the list');
  assert.equal(s.offlineLength(events, { kind: 'online', camera: 'cam1', time: at(23, 0) }), null, 'an event not in the list');
});

test('summaries with no data and odd counts', () => {
  assert.equal(s.alertsSummary(null, []), '');
  assert.equal(s.storageSummary(undefined, [], null), '');
  const cams = [{ id: 'a' }];
  assert.equal(s.alertsSummary({ cameras: { a: { motionAlerts: true } }, problems: {} }, cams), 'Motion on 1 camera · Offline alerts off');
  assert.equal(s.alertsSummary({ cameras: {}, problems: { routerDown: true } }, cams), 'Motion alerts off · Offline alerts off', 'the retired router switch counts for nothing');
  assert.equal(s.storageSummary({ cameras: { a: { recording: true } }, recording: { mode: 'motion' } }, cams, { cloud: 'error' }), 'Not recording right now · Backup not working');
  assert.equal(s.storageSummary({ cameras: { a: { recording: false } }, recording: { mode: 'always' } }, cams, { cloud: 'on' }), 'No camera set to record · Backup set up', 'a value not in the contract reads as set up, never working');
  assert.equal(s.storageSummary({ cameras: { gone: { recording: true } }, recording: { mode: 'always' } }, cams, null), 'No camera set to record · Backup not set up', 'a camera no longer listed is not counted');
});

test('mergeEvents while holding: nothing older or equal leaks into the new list', () => {
  const shown = [{ id: 9 }, { id: 8 }];
  assert.deepEqual(s.mergeEvents(shown, [{ id: 9 }, { id: 8 }], true).newEvents, []);
  assert.deepEqual(s.mergeEvents(shown, [], true), { events: shown, newEvents: [] });
  assert.deepEqual(s.mergeEvents(shown, [], false), { events: [], newEvents: [] });
  assert.equal(s.newEventsLabel(0), '0 new events');
});

test('applySettings ignores nothing and keeps arrays and nulls as given', () => {
  const settings = { alertSender: 'log', cameras: { a: { motionAlerts: true, recording: true } } };
  const next = s.applySettings(settings, { alertSender: 'ntfy', cameras: { b: { recording: true } }, extra: null, list: [1, 2] });
  assert.equal(next.alertSender, 'ntfy');
  assert.deepEqual(next.cameras, { a: { motionAlerts: true, recording: true }, b: { recording: true } });
  assert.equal(next.extra, null);
  assert.deepEqual(next.list, [1, 2]);
  assert.deepEqual(settings.cameras, { a: { motionAlerts: true, recording: true } });
  assert.deepEqual(s.applySettings({}, {}), {});
});

test('alertsGoNowhere ignores the retired router switch', () => {
  assert.equal(s.alertsGoNowhere({ problems: { routerDown: true }, alertSender: 'log' }), false);
});

test('while Argus cannot be reached the header claims nothing about the cameras', () => {
  const cams = [cam('a', 'live'), cam('b', 'live'), cam('c', 'live')];
  assert.deepEqual(s.statusLine(cams, new Set(['a']), { reachable: false }), { text: '', kind: 'none', offline: [] });
  assert.equal(s.statusLine(cams, null, { reachable: true }).text, '3 cameras live');
});

test('family wording: no settings files, key names or app names', () => {
  assert.equal(s.cloudWords(null).note, 'A cloud copy keeps motion clips safe if the hub is lost or stolen.');
  assert.equal(s.cloudWords(null).value, 'Not set up');
  assert.deepEqual(s.activityOnlyWords(), { title: 'Alerts show in Activity', body: 'They are not sent to any phone.' });
  assert.equal(s.senderName('log'), 'Activity only');
  assert.doesNotMatch(`${s.activityOnlyWords().title} ${s.activityOnlyWords().body} ${s.senderName('log')}`, /set up|until/i, 'nothing here is waiting to be finished');
  assert.equal(s.senderName('ntfy'), 'Phone notifications');
  assert.equal(s.recordingsView({ mode: 'off', hasRecordings: false }, { admin: true, tv: true }).detail, 'Use a phone or computer to turn it on.');
  assert.equal(s.recordingsView({ mode: 'off', hasRecordings: false }, { admin: false, tv: true }).detail, 'Ask the owner to turn it on.');
  assert.equal(s.checkFailedWords({ kind: 'server' }), 'Something went wrong. Try again.');
  assert.equal(s.checkFailedWords({ kind: 'network' }), "Can't connect to Argus right now.");
  assert.doesNotMatch(s.noCamerasDetail(true), /settings file/i);
});

test('the footer names the maker and the year it is shown in', () => {
  assert.equal(s.copyrightLine(2026), `© 2026 ${s.MAKER}. MIT License.`);
  assert.equal(s.ABOUT.name, 'Argus');
  assert.ok(s.ABOUT.what.length > 0 && s.ABOUT.why.length > 0);
});

test('away from home every screen says the same one thing, in plain words', () => {
  const screens = ['live', 'camera', 'recordings', 'activity', 'system', 'check'];
  for (const screen of screens) {
    const w = s.awayWords(screen);
    assert.equal(w.title, 'Argus is away from the home network', screen);
    assert.ok(w.detail.length > 10 && w.detail.endsWith('.'), screen);
    assert.doesNotMatch(w.detail, /\b(minutes?|hours?|soon|shortly)\b/i, 'no promise of when');
    assert.doesNotMatch(`${w.title} ${w.detail}`, /gateway|router|MAC|server|hub|offline|\blive\b(?! pictures)|unavailable|error|\/api\//i, screen);
  }
  assert.deepEqual(s.awayWords(), s.awayWords('live'));
  assert.deepEqual(s.awayWords('recordings-empty'), { title: 'Argus is away from the home network', detail: '' }, 'with nothing stored the screen itself says what is true about recording');
  assert.match(s.awayWords('system').detail, /^Argus can't see the cameras or record/, 'shown without the title, so it names Argus');
  assert.match(s.awayWords('live').detail, /can't see the cameras/);
  assert.match(s.awayWords('live').detail, /come back by themselves/);
  assert.match(s.awayWords('camera').detail, /comes back by itself/);
  assert.match(s.awayWords('recordings').detail, /still watch what was recorded before/);
});

test('away from home the camera list claims nothing: no camera counted live or offline', () => {
  const state = s.initialState();
  const home = { atHome: true, cameras: [{ id: 'a', name: 'Patio', state: 'live' }, { id: 'b', name: 'Cabin', state: 'offline' }] };
  const away = { atHome: false, cameras: home.cameras.map((c) => ({ ...c, state: 'away' })) };

  const gone = { ...state, ...s.camerasPatch(state, away) };
  assert.equal(gone.atHome, false);
  assert.deepEqual(gone.cameras.map((c) => c.state), ['away', 'away']);
  assert.deepEqual(s.statusLine(gone.cameras, null, { atHome: gone.atHome }), { text: '', kind: 'none', offline: [] });
  assert.deepEqual(s.statusLine(gone.cameras), { text: '', kind: 'none', offline: [] }, 'the states alone are enough');
  assert.deepEqual(s.statusLine(home.cameras, new Set(['a']), { atHome: false }), { text: '', kind: 'none', offline: [] }, 'even an old list with a picture set');

  const back = { ...gone, ...s.camerasPatch(gone, home) };
  assert.equal(back.atHome, true, 'the next answer from home is enough: no reload');
  assert.deepEqual(back.cameras.map((c) => c.state), ['live', 'offline']);
  assert.deepEqual(s.statusLine(back.cameras, null, { atHome: back.atHome }), { text: '1 camera offline', kind: 'warning', offline: ['b'] });
});

test('away from home: checking a camera, recording and an empty Recordings screen say so', () => {
  const check = s.checkResultWords({ state: 'away' });
  assert.equal(check, "Argus is away from the home network. It can't check the camera right now.");
  assert.doesNotMatch(check, /still offline|back online/i);

  const settings = { recording: { mode: 'always' }, cameras: { a: { recording: true } } };
  assert.equal(s.recordingWords(settings, { id: 'a', recording: false, state: 'away' }, null).text, 'Recording will start when Argus is back home');
  assert.equal(s.recordingWords(settings, { id: 'a', recording: false, state: 'live' }, null, false).state, 'waiting');
  assert.equal(s.recordingWords(settings, { id: 'a', recording: false, state: 'live' }, null, true).text, 'Not recording right now', 'back home it follows the camera again');

  const none = { mode: 'always', recordingNow: false, hasRecordings: false };
  for (const admin of [true, false]) {
    const v = s.recordingsView(none, { admin, atHome: false });
    assert.equal(v.text, 'Nothing recorded yet');
    assert.equal(v.detail, 'Recording starts by itself when Argus is back on the home network.');
    assert.equal(v.action, null);
    assert.equal(v.checkAgain, false, 'nothing to press that could not help');
  }
  assert.equal(s.recordingsView(none, { admin: true, anyOn: false, atHome: false }).detail, 'No camera is set to record.', 'no promise that recording will start when no camera is set to');
  assert.equal(s.recordingsView({ mode: 'off', hasRecordings: false }, { admin: true, atHome: false }).text, 'Recording is off');
  assert.equal(s.recordingsView({ mode: 'always', hasRecordings: true }, { atHome: false }).kind, 'timeline', 'what was recorded before stays watchable');
  assert.equal(s.recordingsView(none, { admin: true, atHome: true }).detail, 'Not recording right now.');
});

test('the list with a camera added, changed or taken out', () => {
  const cams = [{ id: 'cam1', name: 'Patio', address: '192.0.2.11' }, { id: 'cam2', name: 'Cabin', address: '192.0.2.12' }];
  const added = s.withCamera(cams, { id: 'cam3', name: '  Garage  ', address: '192.0.2.20' });
  assert.deepEqual(added.map((c) => c.name), ['Patio', 'Cabin', 'Garage']);
  assert.equal(cams.length, 2, 'the old list is left alone');
  const changed = s.withCamera(cams, { id: 'cam2', name: 'Cabin', address: '192.0.2.80' });
  assert.deepEqual(changed.map((c) => c.address), ['192.0.2.11', '192.0.2.80']);
  assert.equal(s.withCamera(cams, null), cams);
  assert.equal(s.withCamera(cams, { name: 'no id' }), cams);
  assert.equal(s.withCamera(cams, { id: 'cam9', name: 'x'.repeat(30) }).at(-1).name.length, 20, 'a long name is cut as everywhere');
  assert.deepEqual(s.withoutCamera(cams, 'cam1').map((c) => c.id), ['cam2']);
  assert.deepEqual(s.withoutCamera(cams, 'cam9').map((c) => c.id), ['cam1', 'cam2']);
});

test('adding, changing and removing a camera each have their words in Activity', () => {
  const cams = [{ id: 'cam1', name: 'Patio' }];
  const t = new Date(2026, 11, 1, 18, 5).toISOString();
  assert.deepEqual(s.eventWords({ kind: 'camera_added', camera: 'cam1', time: t }, cams), { title: 'Patio', sub: 'Added · 6:05 pm' });
  assert.deepEqual(s.eventWords({ kind: 'camera_changed', camera: 'cam1', time: t }, cams), { title: 'Patio', sub: 'Address changed · 6:05 pm' });
  assert.deepEqual(s.eventWords({ kind: 'camera_removed', camera: 'cam4', time: t }, cams), { title: 'Camera', sub: 'Removed · 6:05 pm' }, 'not "Removed camera, Removed"');
  for (const kind of ['camera_added', 'camera_changed', 'camera_removed']) {
    assert.equal(s.eventTarget({ kind, camera: 'cam1', time: t }, cams), null, `${kind} leads nowhere`);
    for (const ev of [{ kind }, { kind, camera: 'cam9', time: 'garbage' }]) assert.doesNotMatch(Object.values(s.eventWords(ev, [])).join(' '), /undefined|NaN|Invalid Date|null/);
  }
});

test('what a removed camera left in Activity is named plainly and leads nowhere', () => {
  const cams = [{ id: 'cam1', name: 'Patio' }];
  const t = new Date(2026, 11, 1, 18, 5).toISOString();
  assert.equal(s.cameraRemoved(cams, 'cam4'), true);
  assert.equal(s.cameraRemoved(cams, 'cam1'), false);
  assert.equal(s.cameraRemoved([], 'cam4'), false, 'an empty list may just not have loaded');
  assert.equal(s.cameraRemoved(cams, undefined), false);
  assert.equal(s.eventWords({ kind: 'motion', camera: 'cam4', time: t, recorded: true }, cams).title, 'Removed camera');
  assert.equal(s.eventWords({ kind: 'motion', camera: 'cam4', time: t }, []).title, 'Camera', 'never the hub\'s own id for it');
  assert.equal(s.eventTarget({ kind: 'motion', camera: 'cam4', time: t, recorded: true }, cams), null, 'its recordings went with it');
  assert.equal(s.eventTarget({ kind: 'offline', camera: 'cam4', time: t }, cams), null);
  assert.deepEqual(s.eventTarget({ kind: 'offline', camera: 'cam1', time: t }, cams), { name: 'camera', id: 'cam1', query: {} });
  assert.equal(s.eventTarget({ kind: 'motion', camera: 'cam1', time: t, recorded: true }, cams).name, 'recordings');
  assert.deepEqual(s.eventTarget({ kind: 'offline', camera: 'cam4', time: t }), { name: 'camera', id: 'cam4', query: {} }, 'without a list, as before');
});

test('"No cameras yet": an admin is invited to add one, a viewer to ask the owner', () => {
  assert.equal(s.noCamerasDetail(true), 'Add your first camera to start watching.');
  assert.equal(s.noCamerasDetail(false), 'Ask the owner to add one.');
});

test('with the list read and no camera left, every camera in Activity is a removed one', () => {
  const t = new Date(2026, 11, 1, 18, 5).toISOString();
  assert.equal(s.cameraRemoved([], 'cam4', true), true);
  assert.equal(s.cameraRemoved([], 'cam4', false), false);
  assert.equal(s.cameraRemoved([{ id: 'cam1' }], 'cam4', false), false, 'a list that was not read decides nothing');
  assert.equal(s.cameraRemoved([{ id: 'cam4' }], 'cam4', true), false);
  assert.equal(s.eventWords({ kind: 'motion', camera: 'cam4', time: t, recorded: true }, [], [], true).title, 'Removed camera');
  assert.equal(s.eventWords({ kind: 'motion', camera: 'cam4', time: t }, [], [], false).title, 'Camera');
  assert.equal(s.eventTarget({ kind: 'motion', camera: 'cam4', time: t, recorded: true }, [], true), null, 'no way into a camera that is gone');
  assert.deepEqual(s.eventTarget({ kind: 'offline', camera: 'cam4', time: t }, [], false), { name: 'camera', id: 'cam4', query: {} });
  assert.deepEqual(s.eventWords({ kind: 'camera_removed', camera: 'cam4', time: t }, [], [], true), { title: 'Camera', sub: 'Removed · 6:05 pm' });
  const cams = [{ id: 'cam1', name: 'Patio' }];
  const left = { kind: 'camera_removed', camera: 'cam4', cameraName: 'Garage', time: t };
  assert.deepEqual(s.eventWords(left, cams, [left], true), { title: 'Garage', sub: 'Removed · 6:05 pm' }, 'the row names the camera that left');
  assert.equal(s.eventWords({ kind: 'motion', camera: 'cam4', time: t, recorded: false }, cams, [left], true).title, 'Garage (removed)', 'its older rows take the name from that row');
  assert.equal(s.eventWords({ kind: 'camera_added', camera: 'cam4', cameraName: 'Garage', time: t }, cams, [], true).title, 'Garage (removed)');
  assert.equal(s.eventWords({ kind: 'camera_added', camera: 'cam4', cameraName: 'Garage', time: t }, [], [], false).title, 'Garage', 'before the list is read nothing is called removed');
  assert.equal(s.eventWords({ kind: 'camera_added', camera: 'cam1', cameraName: 'Old name', time: t }, cams, [], true).title, 'Patio', 'a camera still in the list keeps its name of today');
  assert.equal(s.eventWords({ kind: 'motion', camera: 'cam5', time: t }, cams, [left], true).title, 'Removed camera', 'another removed camera does not borrow the name');
});

test('cloud backup says when the last clip was uploaded and how many wait, only when the hub tells', () => {
  const at = new Date('2026-12-02T10:00:00Z');
  const ok = (extra) => s.cloudWords({ cloud: 'ok', ...extra }, at);
  assert.equal(ok({ cloudLastUpload: '2026-12-02T09:58:00Z', cloudWaiting: 0 }).uploads, 'Last clip uploaded 2 minutes ago · 0 waiting');
  assert.equal(ok({ cloudLastUpload: '2026-12-02T09:59:30Z', cloudWaiting: 1 }).uploads, 'Last clip uploaded just now · 1 waiting');
  assert.equal(ok({ cloudLastUpload: '2026-12-02T07:00:00Z', cloudWaiting: 12 }).uploads, 'Last clip uploaded 3 hours ago · 12 waiting');
  assert.equal(ok({ cloudLastUpload: '2026-11-30T10:00:00Z', cloudWaiting: 240 }).uploads, 'Last clip uploaded 2 days ago · 240 waiting');
  assert.equal(ok({ cloudWaiting: 0 }).uploads, 'No clip has been uploaded yet · 0 waiting');
  assert.equal(ok({ cloudLastUpload: null, cloudWaiting: 3 }).uploads, 'No clip has been uploaded yet · 3 waiting');
  assert.equal(ok({ cloudLastUpload: 'not a time', cloudWaiting: 3 }).uploads, 'No clip has been uploaded yet · 3 waiting');
  assert.deepEqual(ok({ cloudLastUpload: '2026-12-02T09:58:00Z', cloudWaiting: 0 }), { short: 'Backup working', value: 'Working', note: '', uploads: 'Last clip uploaded 2 minutes ago · 0 waiting', ok: true });

  assert.deepEqual(ok({}), { short: 'Backup working', value: 'Working', note: '', uploads: '', ok: true }, 'a viewer or an older hub: as before');
  assert.equal(ok({ cloudLastUpload: '2026-12-02T09:58:00Z' }).uploads, '', 'a time without a count says nothing');
  for (const bad of ['3', -1, 1.5, NaN, null]) assert.equal(ok({ cloudLastUpload: '2026-12-02T09:58:00Z', cloudWaiting: bad }).uploads, '');

  const failing = s.cloudWords({ cloud: 'error', cloudLastUpload: '2026-12-02T07:00:00Z', cloudWaiting: 12 }, at);
  assert.equal(failing.note, "Cloud backup isn't working. It will try again by itself.", 'the error keeps its own words');
  assert.equal(failing.uploads, 'Last clip uploaded 3 hours ago · 12 waiting');
  assert.equal(s.cloudWords({ cloud: 'error', cloudWaiting: 4 }, at).uploads, 'No clip has been uploaded yet · 4 waiting');
  assert.equal(s.cloudWords({ cloud: 'error' }, at).uploads, '');

  for (const st of [null, { cloud: 'off', cloudWaiting: 2 }, { cloud: 'waiting', cloudWaiting: 2 }, { notSetUp: true, cloud: 'ok', cloudWaiting: 2 }]) {
    assert.equal(s.cloudWords(st, at).uploads, '');
  }
  assert.equal(s.cloudWords({ cloud: 'waiting', cloudWaiting: 2 }, at).note, 'Nothing has been uploaded yet.');
  assert.equal(s.storageSummary({ recording: { mode: 'off' }, cameras: {} }, [], { cloud: 'ok', cloudLastUpload: '2026-12-02T09:58:00Z', cloudWaiting: 0 }), 'Recording off · Backup working');
});
