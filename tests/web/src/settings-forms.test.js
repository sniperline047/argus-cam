import test from 'node:test';
import assert from 'node:assert/strict';
import { settle, same } from '../support/fake-dom.js';
import { pressOk, pressArrow, tap, dialogButton } from '../support/input.js';
import { createHub, camera } from '../support/fake-hub.js';
import { openScreen, START } from '../support/camera-screens.js';

const LIST = 'hc-screen-cameras';
const ONE = 'hc-screen-camera-settings';
const GB = 2 ** 30;
const household = () => [camera(1, 'Patio'), camera(2, 'Cabin', { state: 'offline', recordedBytes: 1.5 * GB }), camera(3, 'Garden', { state: 'starting' })];
const one = (id) => ({ name: 'camera-settings', id, query: {} });

test('the Cameras list shows each camera\'s name, address and state, with Add camera under it', async (t) => {
  const { screen, by } = await openScreen(t, LIST, { hub: createHub({ cameras: household() }) });
  const rows = screen.sec.card.children;
  assert.deepEqual(rows.map((r) => r.getAttribute('aria-label')), ['Patio, address 192.0.2.11, live', 'Cabin, address 192.0.2.12, offline', 'Garden, address 192.0.2.13']);
  assert.deepEqual(rows.map((r) => r.getAttribute('href')), ['#/settings/cameras/cam1', '#/settings/cameras/cam2', '#/settings/cameras/cam3']);
  const state = (row) => row.querySelector('.status');
  assert.equal(state(rows[0]).textContent, 'Live');
  assert.equal(state(rows[1]).textContent, 'Offline');
  assert.equal(state(rows[1]).classList.contains('status-warning'), true, 'yellow only on the offline word');
  assert.equal(state(rows[0]).classList.contains('status-warning'), false);
  assert.equal(state(rows[2]).hidden, true, 'no word before the first search');
  assert.equal(by('add-camera').tagName, 'A');
  assert.equal(by('add-camera').getAttribute('href'), '#/settings/cameras/add');
});

test('away from home the list says no camera is live or offline, and Add camera is switched off with the reason', async (t) => {
  const hub = createHub({ cameras: household(), atHome: false });
  const { screen, by, said, reload } = await openScreen(t, LIST, { hub });
  assert.deepEqual(screen.sec.card.children.map((r) => r.querySelector('.status').hidden), [true, true, true]);
  assert.equal(by('add-camera').tagName, 'BUTTON');
  assert.equal(by('add-camera').disabled, true);
  assert.ok(said().includes('Argus is away from home'));
  hub.atHome = true;
  reload();
  assert.equal(by('add-camera').tagName, 'A', 'back home it is a way in again');
  assert.equal(said().includes('Argus is away from home'), false);
});

test('with no cameras an admin is invited to add the first one', async (t) => {
  const hub = createHub();
  const { screen, by, said, reload, shown } = await openScreen(t, LIST, { hub });
  assert.ok(said().includes('No cameras yet'));
  assert.ok(said().includes('Add your first camera to start watching.'));
  assert.equal(by('add-camera').getAttribute('href'), '#/settings/cameras/add');
  assert.equal(screen.querySelectorAll('[data-focus-key="add-camera"]').filter(shown).length, 1, 'one Add camera, not two');
  hub.cameras.push(camera(1, 'Patio'));
  reload();
  assert.equal(said().includes('No cameras yet'), false);
  assert.equal(screen.querySelectorAll('[data-focus-key="add-camera"]').filter(shown).length, 1);
});

test('the list follows the hub while it is open, and a focused row keeps its place', async (t) => {
  const hub = createHub({ cameras: household() });
  const { dom, screen, by, reload } = await openScreen(t, LIST, { hub });
  const patio = by('cam-cam1');
  patio.focus();
  hub.cameras.push(camera(4, 'Garage'));
  hub.cameras.splice(1, 1);
  hub.cameras[0].address = '192.0.2.77';
  reload();
  assert.deepEqual(screen.sec.card.children.map((r) => r.querySelector('.row-title').textContent), ['Patio', 'Garden', 'Garage']);
  same(by('cam-cam1'), patio, 'the same row, not a new one');
  same(dom.document.activeElement, patio);
  assert.equal(patio.querySelector('.row-sub').textContent, '192.0.2.77');
});

test('one camera: its address with Change address, and Remove saying what else goes', async (t) => {
  const { by, said, nav } = await openScreen(t, ONE, { hub: createHub({ cameras: household() }), route: one('cam2') });
  assert.ok(said().includes('192.0.2.12'));
  assert.ok(said().includes('Also deletes its recordings (1.5 GB).'));
  assert.equal(by('cs-address').disabled, false);
  by('cs-address').click();
  assert.equal(nav.hash(), '#/settings/cameras/cam2/address');
});

test('Remove asks first: the question opens on Cancel, says the size, and OK twice removes nothing', async (t) => {
  const hub = createHub({ cameras: household() });
  const { dom, by, wait } = await openScreen(t, ONE, { hub, route: one('cam2') });
  by('cs-remove').focus();
  pressOk(dom);
  await settle();
  assert.equal(dom.dialog.open, true);
  assert.equal(dom.document.getElementById('dialog-title').textContent, 'Remove Cabin?');
  assert.equal(dom.document.getElementById('dialog-body').textContent, "Its recordings (1.5 GB) will be deleted and can't be brought back.");
  assert.equal(dom.document.getElementById('dialog-facts').textContent, 'Address192.0.2.12');
  same(dom.document.activeElement, dialogButton(dom, 'Cancel'));
  assert.equal(dialogButton(dom, 'Remove').classList.contains('btn-danger-fill'), true);
  wait(1000);
  pressOk(dom);
  await settle();
  assert.equal(dom.dialog.open, false);
  same(dom.document.activeElement, by('cs-remove'), 'focus is back where it was');
  assert.deepEqual(hub.changes(), []);
});

test('one tap cannot confirm Remove, a held OK cannot, and neither can pressing whatever has focus', async (t) => {
  const hub = createHub({ cameras: household() });
  const { dom, by, wait } = await openScreen(t, ONE, { hub, route: one('cam2') });
  tap(dom, by('cs-remove'), 300, 400);
  await settle();
  wait(100);
  tap(dom, dialogButton(dom, 'Remove'), 301, 401);
  await settle();
  assert.equal(dom.dialog.open, true, 'the second tap of a double tap is not an answer');
  wait(5000);
  tap(dom, dialogButton(dom, 'Remove'), 299, 399);
  await settle();
  assert.equal(dom.dialog.open, true, 'nor a later tap in the same place');
  tap(dom, dialogButton(dom, 'Cancel'), 300, 470);
  await settle();

  by('cs-remove').focus();
  for (let i = 0; i < 200; i++) {
    const el = dom.document.activeElement;
    if (el && el.tagName === 'BUTTON') el.click();
    await settle();
    wait(35);
  }
  assert.deepEqual(hub.changes(), []);
  assert.equal(hub.cameras.length, 3);
});

test('a confirmed Remove removes that camera, reads the list again at once and goes back to the list', async (t) => {
  const hub = createHub({ cameras: household() });
  const { dom, by, wait, refreshed, nav, store } = await openScreen(t, ONE, { hub, route: one('cam2'), at: '#/settings/cameras/cam2' });
  by('cs-remove').focus();
  pressOk(dom);
  await settle();
  wait(1000);
  pressArrow(dom);
  dialogButton(dom, 'Remove').focus();
  pressOk(dom);
  await settle();
  assert.deepEqual(hub.changes(), ['DELETE /api/cameras/cam2']);
  assert.deepEqual(refreshed.filter((x) => x !== 'settings'), ['cameras']);
  assert.deepEqual(store.get().cameras.map((c) => c.id), ['cam1', 'cam3']);
  assert.equal(dom.toasts.textContent, 'Cabin was removed.');
  assert.equal(nav.hash(), '#/settings/cameras');
});

test('away from home: Change address is off with the reason, Remove still works', async (t) => {
  const hub = createHub({ cameras: household(), atHome: false });
  const { dom, by, said, wait, nav } = await openScreen(t, ONE, { hub, route: one('cam2'), at: '#/settings/cameras/cam2' });
  assert.equal(by('cs-address').disabled, true);
  assert.ok(said().includes('Argus is away from home'));
  by('cs-address').click();
  assert.equal(nav.hash(), '#/settings/cameras/cam2');
  assert.equal(by('cs-remove').disabled, false);
  by('cs-remove').click();
  await settle();
  wait(1000);
  dialogButton(dom, 'Remove').click();
  await settle();
  assert.deepEqual(hub.changes(), ['DELETE /api/cameras/cam2']);
  assert.equal(hub.cameras.length, 2);
});

test('a refused Remove shows the hub\'s sentence and keeps the camera; a camera already gone counts as removed', async (t) => {
  const hub = createHub({ cameras: household(), refuse: { 'DELETE /api/cameras/cam2': { status: 409, error: 'the recordings are being read right now; try again in a minute' } } });
  const { dom, by, wait, nav, store } = await openScreen(t, ONE, { hub, route: one('cam2'), at: '#/settings/cameras/cam2' });
  const confirm = async () => {
    by('cs-remove').click();
    await settle();
    wait(1000);
    dialogButton(dom, 'Remove').click();
    await settle();
  };
  await confirm();
  assert.equal(dom.toasts.textContent, 'The recordings are being read right now; try again in a minute.');
  assert.equal(store.get().cameras.length, 3);
  assert.equal(nav.hash(), '#/settings/cameras/cam2', 'still on the camera');
  assert.equal(by('cs-remove').getAttribute('aria-busy'), null, 'and Remove can be pressed again');

  hub.refuse['DELETE /api/cameras/cam2'] = { status: 404, error: 'unknown camera' };
  hub.cameras.splice(1, 1);
  wait(5000);
  await confirm();
  assert.equal(nav.hash(), '#/settings/cameras');
  assert.deepEqual(store.get().cameras.map((c) => c.id), ['cam1', 'cam3']);
});

test('Remove pressed twice asks once', async (t) => {
  const hub = createHub({ cameras: household() });
  const { dom, by } = await openScreen(t, ONE, { hub, route: one('cam2') });
  by('cs-remove').click();
  await settle();
  assert.equal(by('cs-remove').getAttribute('aria-busy'), 'true');
  const title = dom.document.getElementById('dialog-title');
  by('cs-remove').click();
  await settle();
  same(dom.document.getElementById('dialog-title'), title, 'the same question, not a second one');
  dialogButton(dom, 'Cancel').click();
  await settle();
  assert.equal(by('cs-remove').getAttribute('aria-busy'), null);
});

test('a camera removed elsewhere while its settings are open: a plain message and a way back', async (t) => {
  const hub = createHub({ cameras: household() });
  const { by, said, shown, reload } = await openScreen(t, ONE, { hub, route: one('cam2') });
  hub.cameras.splice(1, 1);
  reload();
  assert.ok(said().includes('This camera has been removed'));
  assert.equal(shown(by('cs-remove')), false);
  assert.equal(shown(by('cs-address')), false);
  assert.equal(by('back-to-cameras').getAttribute('href'), '#/settings/cameras');
});

test('with a remote: every control of one camera is a stop, in order, ending on Remove', async (t) => {
  const hub = createHub({ cameras: household() });
  const { dom, by } = await openScreen(t, ONE, { hub, route: one('cam2'), mode: 'tv' });
  const { moveFocus } = await import('../../../web/src/focus.js');
  const app = dom.document.getElementById('app');
  by('back').focus();
  const seen = ['back'];
  for (let i = 0; i < 12 && moveFocus(app, 'down'); i++) seen.push(dom.document.activeElement.dataset.focusKey);
  assert.deepEqual(seen, ['back', 'cs-rec', 'cs-motion', 'cs-address', 'cs-remove']);
});

test('Alerts and Recording hide their camera lists when there is no camera, and show them when one is added', async (t) => {
  const hub = createHub();
  const alerts = await openScreen(t, 'hc-screen-alerts', { hub });
  assert.equal(alerts.screen.motion.hidden, true);
  hub.cameras.push(camera(1, 'Patio'));
  alerts.reload();
  assert.equal(alerts.screen.motion.hidden, false);
  assert.equal(alerts.screen.motion.card.children.length, 1);
});

test('Remove shows that it is working while the hub removes the camera, and a camera with no recordings says so', async (t) => {
  const hub = createHub({ cameras: household() });
  const { dom, by, said, wait, nav } = await openScreen(t, ONE, { hub, route: one('cam1'), at: '#/settings/cameras/cam1' });
  assert.ok(said().includes('It has no recordings.'));
  by('cs-remove').click();
  await settle();
  wait(1000);
  assert.equal(dom.document.getElementById('dialog-body').textContent, 'It has no recordings. If you add it again later, it starts as a new camera.');
  const release = hub.hold();
  dialogButton(dom, 'Remove').click();
  await settle();
  assert.equal(by('cs-remove').textContent, 'Removing');
  assert.equal(by('cs-remove').getAttribute('aria-busy'), 'true');
  by('cs-remove').click();
  await settle();
  assert.equal(dom.dialog.open, false, 'no second question while it works');
  release();
  await settle();
  assert.deepEqual(hub.changes(), ['DELETE /api/cameras/cam1']);
  assert.equal(nav.hash(), '#/settings/cameras');
});

test('Recording shows under Cloud backup when the last clip was uploaded and how many wait', async (t) => {
  const { screen, store, said, shown } = await openScreen(t, 'hc-screen-storage', { hub: createHub() });
  const minutesAgo = (n) => new Date(START - n * 60000).toISOString();
  const show = (cloud) => store.set({ recStatus: { enabled: true, hasRecordings: true, mode: 'always', cameras: [], ...cloud } });
  const value = () => screen.cloud.querySelector('.row-value').textContent;

  show({ cloud: 'ok', cloudLastUpload: minutesAgo(2), cloudWaiting: 0 });
  assert.equal(value(), 'Working');
  assert.equal(shown(screen.uploads), true);
  assert.equal(screen.uploads.textContent, 'Last clip uploaded 2 minutes ago · 0 waiting');
  assert.equal(screen.uploads.classList.contains('warn'), false, 'no yellow: nothing needs attention');
  same(screen.uploads.parentNode, screen.backup);
  assert.equal(screen.backup.note.hidden, true);

  show({ cloud: 'ok', cloudWaiting: 3 });
  assert.equal(screen.uploads.textContent, 'No clip has been uploaded yet · 3 waiting');

  show({ cloud: 'error', cloudDetail: 'could not reach the storage service', cloudLastUpload: minutesAgo(185), cloudWaiting: 12 });
  assert.equal(value(), 'Not working');
  assert.equal(screen.backup.note.textContent, "Cloud backup isn't working. It will try again by itself. could not reach the storage service");
  assert.equal(screen.uploads.textContent, 'Last clip uploaded 3 hours ago · 12 waiting');
  const lines = said();
  assert.ok(lines.indexOf(screen.backup.note.textContent) < lines.indexOf(screen.uploads.textContent), 'the reason it is failing comes first');

  show({ cloud: 'ok' });
  assert.equal(value(), 'Working');
  assert.equal(screen.uploads.hidden, true, 'a viewer or an older hub: nothing more than before');
  assert.equal(screen.uploads.textContent, '');
  assert.equal(screen.backup.note.hidden, true);

  show({ cloud: 'off', cloudWaiting: 2 });
  assert.equal(screen.uploads.hidden, true);
  assert.equal(screen.backup.note.textContent, 'A cloud copy keeps motion clips safe if the hub is lost or stolen.');
});
