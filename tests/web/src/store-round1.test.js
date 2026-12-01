import test from 'node:test';
import assert from 'node:assert/strict';
import * as s from '../../../web/src/store.js';

function deferred() {
  let resolve;
  let reject;
  const promise = new Promise((a, b) => { resolve = a; reject = b; });
  return { promise, resolve, reject };
}

test('isSelf by id, then by a unique name only', () => {
  const devices = [{ id: 'a', name: 'TV' }, { id: 'b', name: 'TV' }, { id: 'c', name: 'Phone' }];
  assert.equal(s.isSelf(devices[1], { id: 'b', device: 'TV' }, devices), true);
  assert.equal(s.isSelf(devices[0], { id: 'b', device: 'TV' }, devices), false);
  assert.equal(s.isSelf(devices[0], { device: 'TV' }, devices), false, 'two devices share the name: neither is hidden');
  assert.equal(s.isSelf(devices[2], { device: 'Phone' }, devices), true);
  assert.equal(s.isSelf(devices[2], { local: true, device: 'Phone' }, devices), false);
  assert.equal(s.isSelf(devices[2], null, devices), false);
});

test('two changes to different settings in flight: each answer and failure touches only its own setting', async () => {
  const st = s.createStore({ settings: { problems: { cameraOffline: true, routerDown: true } }, senders: [] });
  const a = deferred();
  const b = deferred();
  const pa = s.optimisticSettings(st, { problems: { cameraOffline: false } }, () => a.promise, () => {});
  const pb = s.optimisticSettings(st, { problems: { routerDown: false } }, () => b.promise, () => {});
  a.reject(new Error('no'));
  await pa;
  assert.deepEqual(st.get().settings.problems, { cameraOffline: true, routerDown: false }, 'only the failed setting went back');
  b.resolve({ settings: { problems: { cameraOffline: true, routerDown: false } } });
  await pb;
  assert.deepEqual(st.get().settings.problems, { cameraOffline: true, routerDown: false });
});

test('same setting twice, later request fails after the earlier succeeded: back to the earlier value', async () => {
  const st = s.createStore({ settings: { recording: { keepDays: 14 } }, senders: [] });
  const a = deferred();
  const b = deferred();
  const pa = s.optimisticSettings(st, { recording: { keepDays: 15 } }, () => a.promise, () => {});
  const pb = s.optimisticSettings(st, { recording: { keepDays: 16 } }, () => b.promise, () => {});
  a.resolve({ settings: { recording: { keepDays: 15 } } });
  await pa;
  assert.equal(st.get().settings.recording.keepDays, 16, 'the newer change stays shown while it is in flight');
  b.reject(new Error('no'));
  await pb;
  assert.equal(st.get().settings.recording.keepDays, 15);
});

test('a fresh settings load keeps changes still in flight', async () => {
  const st = s.createStore({ settings: { problems: { routerDown: true }, quietHours: { enabled: false } }, senders: [] });
  const saver = s.saverFor(st);
  const a = deferred();
  const pa = saver.save({ problems: { routerDown: false } }, () => a.promise, () => {});
  const loaded = saver.incoming({ problems: { routerDown: true }, quietHours: { enabled: true } });
  assert.deepEqual(loaded, { problems: { routerDown: false }, quietHours: { enabled: true } });
  assert.equal(saver.isPending('problems'), true);
  a.resolve({ settings: { problems: { routerDown: false }, quietHours: { enabled: true } } });
  await pa;
  assert.equal(saver.isPending('problems'), false);
});

test('camera changes keep name and order when the server has them', () => {
  const settings = { cameras: { cam1: { motionAlerts: true, recording: false, name: 'Patio', order: 2 } } };
  assert.deepEqual(s.cameraSwitchChange(settings, 'cam1', 'recording', true), { cameras: { cam1: { motionAlerts: true, recording: true, name: 'Patio', order: 2 } } });
  assert.deepEqual(s.cameraSwitchChange(settings, 'cam1', 'name', 'Front'), { cameras: { cam1: { motionAlerts: true, recording: false, name: 'Front', order: 2 } } });
});

test('shouldRecord follows the mode and the camera switch', () => {
  assert.equal(s.shouldRecord({ recording: { mode: 'always' }, cameras: { a: { recording: true } } }, 'a'), true);
  assert.equal(s.shouldRecord({ recording: { mode: 'off' }, cameras: { a: { recording: true } } }, 'a'), false);
  assert.equal(s.shouldRecord({ recording: { mode: 'motion' }, cameras: { a: { recording: false } } }, 'a'), false);
  assert.equal(s.shouldRecord(null, 'a'), false);
});

test('"Check again" result: nothing when the camera is back, otherwise when it was checked', () => {
  const at = new Date(2026, 10, 30, 14, 58);
  assert.equal(s.checkResultWords({ state: 'offline' }, at), 'Still offline. Checked at 2:58 pm.');
  assert.equal(s.checkResultWords({ state: 'live' }, at), '');
  assert.equal(s.checkResultWords(null, at), '');
  const cams = [{ id: 'a', name: 'Patio', state: 'offline' }, { id: 'b', name: 'Cabin', state: 'live' }];
  const merged = s.mergeCamera(cams, { id: 'a', name: 'Patio', state: 'live' });
  assert.equal(merged[0].state, 'live');
  assert.equal(merged[1], cams[1], 'other cameras are untouched');
  assert.equal(s.mergeCamera(cams, null), cams);
});

test('a screen that unsubscribes while others are being told is not called again', () => {
  const st = s.createStore({ mode: 'wide' });
  const calls = [];
  let offOld;
  st.subscribe((x) => {
    calls.push('app');
    if (x.mode === 'phone') offOld();
  });
  offOld = st.subscribe(() => calls.push('old screen'));
  st.set({ mode: 'phone' });
  assert.deepEqual(calls, ['app'], 'the closed Live screen did not render and steal the players back');
});

test('status line: only live and offline; the live count drops when anything is offline', () => {
  const c = (state, id = state + Math.random()) => ({ id, state });
  assert.deepEqual(s.statusLine([c('live'), c('live'), c('live')]), { text: '3 cameras live', kind: 'ok', offline: [] });
  assert.equal(s.statusLine([c('live')]).text, 'Camera live');
  assert.deepEqual(s.statusLine([c('live'), c('offline', 'x'), c('live')]), { text: '1 camera offline', kind: 'warning', offline: ['x'] });
  assert.equal(s.statusLine([c('offline'), c('offline'), c('live')]).text, '2 cameras offline');
  assert.equal(s.statusLine([c('offline')]).text, 'Camera offline');
  assert.deepEqual(s.statusLine([c('starting'), c('starting')]), { text: '', kind: 'none', offline: [] }, 'nothing decided yet: no words');
  assert.equal(s.statusLine([c('starting', 'a'), c('live')], new Set(['a'])).text, '2 cameras live', 'a playing picture counts as live');
  for (const states of [['starting'], ['live', 'starting'], ['offline', 'starting']]) {
    assert.doesNotMatch(s.statusLine(states.map((x) => c(x))).text, /can't|unknown|check/i);
  }
});

test('recording words come from what the server reports; the cause goes to admins only', () => {
  const settings = { recording: { mode: 'always' }, cameras: { a: { recording: true }, b: { recording: false } } };
  const status = { cameras: [{ id: 'a', recordingProblem: true, problemDetail: 'No video arrived from the camera.' }, { id: 'c', recordingProblem: true }] };
  assert.equal(s.recordingWords(settings, { id: 'a', recording: true }, null).text, 'Recording now');
  assert.equal(s.recordingWords(settings, { id: 'a', recording: false, state: 'offline' }, null).text, 'Recording will start when the camera is back online');
  assert.equal(s.recordingWords(settings, { id: 'a', recording: false, state: 'live' }, status).text, 'Not recording right now', 'family never reads the cause');
  assert.equal(s.recordingWords(settings, { id: 'a', recording: false, state: 'live' }, status, true, true).text, 'No video arrived from the camera.');
  assert.equal(s.recordingWords(settings, { id: 'a', recording: false, state: 'live' }, null, false).text, 'Recording will start when Argus is back home');
  assert.equal(s.recordingWords(settings, { id: 'b', recording: false }, status).state, 'off');
  assert.equal(s.recordingWords({ ...settings, recording: { mode: 'off' } }, { id: 'a', recording: false }, null).text, 'Recording is off for all cameras');
  const motion = s.recordingWords({ ...settings, recording: { mode: 'motion' } }, { id: 'a', recording: false, state: 'live' }, null);
  assert.deepEqual([motion.state, motion.text], ['motion', 'Records when motion is seen'], 'waiting for motion is not a problem');
});

test('W18: one camera\'s recording problem never shows on another camera', () => {
  const settings = { recording: { mode: 'always' }, cameras: { a: { recording: true }, b: { recording: true } } };
  const status = { cameras: [{ id: 'a', recordingProblem: true, problemDetail: 'Cabin keeps failing.' }, { id: 'b', recordingProblem: false }] };
  assert.equal(s.recordingWords(settings, { id: 'b', recording: false, state: 'live' }, status, true, true).text, 'Not recording right now');
  assert.doesNotMatch(s.recordingWords(settings, { id: 'b', recording: false, state: 'live' }, status, true, true).text, /Cabin/);
});

test('storage summary says recording only for cameras really recording', () => {
  const settings = { recording: { mode: 'always' }, cameras: { a: { recording: true }, b: { recording: true } } };
  assert.equal(s.storageSummary(settings, [{ id: 'a', recording: true }, { id: 'b', recording: false }], null), 'Recording 1 camera · Backup not set up');
  assert.equal(s.storageSummary(settings, [{ id: 'a' }, { id: 'b' }], { cloud: 'ok' }), 'Not recording right now · Backup working');
  assert.equal(s.storageSummary({ recording: { mode: 'always' }, cameras: {} }, [{ id: 'a' }], null), 'No camera set to record · Backup not set up');
});

test('cloud backup wording for every value, unknown values without a tick', () => {
  assert.equal(s.cloudWords(null).value, 'Not set up');
  assert.match(s.cloudWords({ cloud: 'off' }).note, /hub is lost or stolen/);
  assert.doesNotMatch(s.cloudWords({ cloud: 'off' }).note, /camera server/);
  assert.equal(s.cloudWords({ cloud: 'waiting' }).note, 'Nothing has been uploaded yet.');
  assert.deepEqual([s.cloudWords({ cloud: 'ok' }).value, s.cloudWords({ cloud: 'ok' }).ok], ['Working', true]);
  assert.equal(s.cloudWords({ cloud: 'error' }).value, 'Not working');
  assert.deepEqual(s.cloudWords({ cloud: 'something-new' }), s.cloudWords({ cloud: 'waiting' }));
});

test('the Recordings screen: what is true, one button named for what it does, none for a viewer', () => {
  assert.equal(s.recordingsView({ mode: 'off', hasRecordings: true }).kind, 'timeline', 'what was recorded earlier stays watchable');
  assert.equal(s.recordingsView({ enabled: true, mode: 'off' }).kind, 'timeline', 'before the new fields exist');
  const off = s.recordingsView({ mode: 'off', hasRecordings: false }, { admin: true });
  assert.deepEqual([off.text, off.detail, off.action], ['Recording is off', 'Turn it on to keep video from your cameras.', { label: 'Turn on recording', href: '#/settings/storage' }]);
  assert.equal(s.recordingsView({ mode: 'off', hasRecordings: false }, { admin: true, tv: true }).action, null);
  const viewer = s.recordingsView({ mode: 'off', hasRecordings: false });
  assert.deepEqual([viewer.detail, viewer.action], ['Ask the owner to turn it on.', null]);
  assert.equal(s.recordingsView({ notSetUp: true }).text, 'Recording is off');
  const none = s.recordingsView({ mode: 'always', recordingNow: false, hasRecordings: false }, { admin: true, anyOn: false });
  assert.deepEqual([none.text, none.detail, none.action.label], ['Nothing recorded yet', 'No camera is set to record.', 'Choose cameras']);
  assert.equal(s.recordingsView({ mode: 'always', hasRecordings: false }).detail, 'Recordings will appear here once a camera starts recording.');
  for (const st of [null, { mode: 'off' }, { mode: 'always' }, { enabled: false }]) {
    for (const admin of [true, false]) assert.doesNotMatch(JSON.stringify(s.recordingsView(st, { admin })), /not set up yet|undefined|Settings, then|camera server|Experimental/);
  }
});

test('holds words, the space stepper and the disk warning', () => {
  assert.equal(s.holdsWords(null), 'Not known yet');
  assert.equal(s.holdsWords(30 * 60), 'Holds about 30 minutes');
  assert.equal(s.holdsWords(5 * 3600), 'Holds about 5 hours');
  assert.equal(s.holdsWords(3600), 'Holds about 1 hour');
  assert.equal(s.holdsWords(3 * 86400 + 3600), 'Holds about 3 days');
  assert.equal(s.nextCapGB(20, 1), 25);
  assert.equal(s.nextCapGB(20, -1), 15);
  assert.equal(s.nextCapGB(10, 1), 15);
  assert.equal(s.nextCapGB(10, -1), 9);
  assert.equal(s.nextCapGB(1, -1), 1, 'never under 1 GB');
  assert.equal(s.nextCapGB(22, 1, 23), 23, 'never over what the disk can hold');
  assert.equal(s.nextCapGB(23, 1, 23), 23);
  assert.equal(s.nextCapGB(12, -1), 10, 'back onto the five-step');
  assert.equal(s.diskNearlyFull({ diskLow: true }), true);
  assert.equal(s.diskNearlyFull({ diskLow: false, cameras: [{ usedBytes: 99, shareBytes: 100 }] }), false, 'a full loop is normal, not a warning');
  assert.equal(s.cameraStorage({ cameras: [{ id: 'a', usedBytes: 1 }] }, 'a').usedBytes, 1);
  assert.equal(s.cameraStorage(null, 'a'), null);
});

test('motion rows: recorded opens Recordings with a play glyph; not recorded (or unknown) opens the camera live', () => {
  const time = new Date(2026, 10, 30, 6, 25).toISOString();
  assert.deepEqual(s.eventTarget({ kind: 'motion', camera: 'cam1', time, recorded: true }), { name: 'recordings', query: { camera: 'cam1', day: '2026-11-30', t: time } });
  assert.deepEqual(s.eventTarget({ kind: 'motion', camera: 'cam1', time, recorded: false }), { name: 'camera', id: 'cam1', query: {} });
  assert.deepEqual(s.eventTarget({ kind: 'motion', camera: 'cam1', time }), { name: 'camera', id: 'cam1', query: {} }, 'no field yet counts as not recorded');
  assert.equal(s.eventHasRecording({ kind: 'motion', recorded: true }), true);
  assert.equal(s.eventHasRecording({ kind: 'motion' }), false);
  assert.equal(s.eventHasRecording({ kind: 'offline', recorded: true }), false);
  assert.equal(s.eventWords({ kind: 'motion', camera: 'cam1', time, recorded: false }, [{ id: 'cam1', name: 'Patio' }]).sub, 'Motion · 6:25 am · No recording');
});
