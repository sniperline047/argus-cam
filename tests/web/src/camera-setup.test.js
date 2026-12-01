import test from 'node:test';
import assert from 'node:assert/strict';
import { settle, same } from '../support/fake-dom.js';
import { pressOk, pressArrow, tap, dialogButton } from '../support/input.js';
import { createHub, camera, passing, failing, wrongCamera, SAID } from '../support/fake-hub.js';
import { openScreen } from '../support/camera-screens.js';

const ADD = 'hc-screen-camera-add';
const ADDRESS = 'hc-screen-camera-address';
const household = () => [camera(1, 'Patio'), camera(2, 'Cabin'), camera(3, 'Garden')];

test('adding by looking: the search lists what it found, a camera is chosen, named, checked, saved and shown', async (t) => {
  const hub = createHub({ cameras: household(), found: [{ address: '192.0.2.20', label: 'IPC-2000' }, { address: '192.0.2.21', label: '' }] });
  const { screen, by, type, shown, said, refreshed, nav, store } = await openScreen(t, ADD, { hub });
  assert.equal(shown(by('add-search')), true);
  assert.equal(shown(by('add-save')), false, 'no Save before anything was checked');

  by('add-search').click();
  await settle();
  assert.deepEqual(hub.changes(), ['POST /api/cameras/search']);
  assert.equal(screen.foundTitle.textContent, '2 cameras found');
  assert.deepEqual(screen.foundRows.children.map((r) => r.textContent), ['IPC-2000192.0.2.20', 'Camera192.0.2.21']);
  assert.equal(shown(by('add-search')), false, 'the first step is gone');

  by('found-192.0.2.20').click();
  await settle();
  assert.equal(by('add-address').value, '192.0.2.20');
  assert.equal(shown(by('add-save')), false);
  type(by('add-name'), '  Garage ');
  by('add-check').click();
  await settle();
  assert.equal(hub.changes().at(-1), 'POST /api/cameras/test {"address":"192.0.2.20"}');
  assert.deepEqual(said().filter((x) => /camera answers|sign-in|video streams|checks passed|Hardware/.test(x)), [
    'All three checks passed', 'The camera answers at this address.', 'The camera accepted the sign-in.', 'Both video streams are there.', 'Hardware ID 02:00:00:00:01:09']);
  assert.equal(shown(by('add-save')), true, 'Save is offered after a passing check');
  assert.equal(by('add-save').disabled, false);

  by('add-save').click();
  await settle();
  assert.equal(hub.changes().at(-1), 'POST /api/cameras {"address":"192.0.2.20","name":"Garage"}');
  assert.deepEqual(refreshed.filter((x) => x !== 'settings'), ['cameras'], 'the camera list is read again at once, not at the next poll');
  assert.equal(store.get().cameras.at(-1).name, 'Garage');
  assert.equal(screen.doneTitle.textContent, 'Garage was added');
  const tile = screen.picture.querySelector('hc-camera-tile');
  assert.equal(tile.data.camera.id, 'cam4');
  assert.equal(tile.data.stream, 'cam4_sd', 'the new camera\'s small live picture');
  assert.equal(shown(by('add-done')), true);
  assert.equal(shown(by('add-undo')), true);

  by('add-done').click();
  assert.equal(nav.hash(), '#/settings/cameras', '"Looks right" leads back to the list');
  assert.equal(hub.cameras.length, 4);
});

test('adding by typing the address: no search is made, and "Remove it" undoes the new camera after asking', async (t) => {
  const hub = createHub({ cameras: household() });
  const { dom, screen, by, type, shown, wait } = await openScreen(t, ADD, { hub });
  by('add-manual').click();
  await settle();
  same(dom.document.activeElement, by('add-address'), 'ready to type');
  assert.equal(by('add-address').getAttribute('inputmode'), 'decimal', 'a phone shows digits and the dot');
  type(by('add-address'), ' 192.0.2.30 ');
  type(by('add-name'), 'Gate');
  by('add-check').click();
  await settle();
  by('add-save').click();
  await settle();
  assert.deepEqual(hub.changes(), ['POST /api/cameras/test {"address":"192.0.2.30"}', 'POST /api/cameras {"address":"192.0.2.30","name":"Gate"}']);
  assert.equal(screen.doneTitle.textContent, 'Gate was added');

  by('add-undo').click();
  await settle();
  assert.equal(dom.dialog.open, true);
  assert.equal(dom.document.getElementById('dialog-title').textContent, 'Remove Gate?');
  same(dom.document.activeElement, dialogButton(dom, 'Cancel'));
  wait(1000);
  dialogButton(dom, 'Remove').click();
  await settle();
  assert.equal(hub.changes().at(-1), 'DELETE /api/cameras/cam4');
  assert.equal(hub.cameras.length, 3);
  assert.equal(dom.toasts.textContent, 'Gate was removed.');
  assert.equal(shown(by('add-search')), true, 'back at the start, ready to add the right one');
  assert.equal(by('add-address').value, '');
});

test('a check that fails shows the three sentences and does not offer Save', async (t) => {
  const hub = createHub({ tests: { '192.0.2.40': failing('192.0.2.40') } });
  const { by, type, shown, said } = await openScreen(t, ADD, { hub });
  by('add-manual').click();
  type(by('add-address'), '192.0.2.40');
  type(by('add-name'), 'Shed');
  by('add-check').click();
  await settle();
  const lines = said();
  assert.ok(lines.includes('A check did not pass'));
  assert.ok(lines.includes(SAID.signInRefused));
  assert.ok(lines.includes(SAID.videoSkipped));
  assert.equal(shown(by('add-save')), false);
  assert.equal(hub.changes().length, 1, 'nothing was saved');
});

test('Save belongs to the address that was checked: changing the address takes it away', async (t) => {
  const { by, type, shown } = await openScreen(t, ADD);
  by('add-manual').click();
  type(by('add-address'), '192.0.2.50');
  type(by('add-name'), 'Shed');
  by('add-check').click();
  await settle();
  assert.equal(shown(by('add-save')), true);
  type(by('add-address'), '192.0.2.51');
  assert.equal(shown(by('add-save')), false);
  type(by('add-address'), '192.0.2.50');
  assert.equal(shown(by('add-save')), false, 'typing the old address back is not a new check');
});

test('Save is switched off, with the reason, until the camera has a name', async (t) => {
  const { hub, by, type, shown, said } = await openScreen(t, ADD);
  by('add-manual').click();
  type(by('add-address'), '192.0.2.50');
  by('add-check').click();
  await settle();
  assert.equal(shown(by('add-save')), true);
  assert.equal(by('add-save').disabled, true);
  assert.ok(said().includes('Give the camera a name first.'));
  by('add-save').click();
  await settle();
  assert.equal(hub.changes().length, 1);
  type(by('add-name'), 'Shed');
  assert.equal(by('add-save').disabled, false);
  assert.equal(said().includes('Give the camera a name first.'), false);
});

test('an address that cannot be one gets a helpful sentence and is not sent to the hub', async (t) => {
  const { hub, by, type, said, dom } = await openScreen(t, ADD);
  by('add-manual').click();
  for (const [typed, sentence] of [
    ['', "Type the camera's address first."],
    ['camera.local', 'An address has only numbers and dots, like 192.168.1.20.'],
    ['192.168.1', 'An address is four numbers with dots between them, like 192.168.1.20.'],
    ['192.168.1.999', 'Each number in an address is between 0 and 255.'],
  ]) {
    type(by('add-address'), typed);
    by('add-check').click();
    await settle();
    assert.ok(said().includes(sentence), typed);
    assert.equal(by('add-address').getAttribute('aria-invalid'), 'true');
    same(dom.document.activeElement, by('add-address'));
  }
  assert.deepEqual(hub.changes(), []);
  type(by('add-address'), '192.168.1.9');
  assert.equal(by('add-address').getAttribute('aria-invalid'), null, 'the complaint goes as soon as typing goes on');
});

test('every refusal shows the hub\'s own sentence, with a way to go on', async (t) => {
  const hub = createHub({ cameras: household(), refuse: { 'POST /api/cameras/search': { status: 429, error: SAID.busy } } });
  const { screen, by, type, shown, said } = await openScreen(t, ADD, { hub });
  const banner = () => screen.problem.querySelector('.banner-title').textContent;

  by('add-search').click();
  await settle();
  assert.equal(banner(), 'This device is already looking for a camera or checking one; wait for that to finish.');
  assert.equal(shown(by('add-search')), true, 'still on the first step');
  assert.equal(shown(by('add-manual')), true);
  assert.equal(by('add-search').getAttribute('aria-busy'), null, 'and it can be pressed again');

  by('add-manual').click();
  assert.equal(shown(screen.problem), false, 'the old refusal does not follow to the next step');
  const refusal = () => screen.check.result.querySelector('.banner-title').textContent;

  hub.refuse['POST /api/cameras/test'] = { status: 400, error: SAID.notHome };
  type(by('add-address'), '10.9.9.9');
  type(by('add-name'), 'Shed');
  by('add-check').click();
  await settle();
  assert.equal(refusal(), "That address is not on the home network; a camera's address starts like the hub's own, 192.168.1.…");
  assert.equal(shown(by('add-save')), false);

  type(by('add-address'), '192.0.2.11');
  by('add-check').click();
  await settle();
  assert.equal(refusal(), 'Another camera in the list already has that address.');

  hub.refuse['POST /api/cameras/test'] = { status: 429, error: SAID.busy };
  type(by('add-address'), '192.0.2.60');
  by('add-check').click();
  await settle();
  assert.equal(refusal(), 'This device is already looking for a camera or checking one; wait for that to finish.');
  assert.equal(shown(by('add-save')), false);
  assert.equal(by('add-check').getAttribute('aria-busy'), null);

  by('add-check').click();
  await settle();
  assert.equal(shown(by('add-save')), true);

  hub.refuse['POST /api/cameras'] = { status: 429, error: SAID.busy };
  by('add-save').click();
  await settle();
  assert.equal(banner(), 'This device is already looking for a camera or checking one; wait for that to finish.');
  assert.equal(shown(by('add-save')), true, 'the check still stands, so Save can be pressed again');

  hub.refuse['POST /api/cameras'] = { status: 400, error: SAID.name };
  by('add-save').click();
  await settle();
  assert.equal(banner(), 'The name must have 1 to 20 characters.');
  assert.equal(shown(by('add-save')), true);

  hub.refuse['POST /api/cameras'] = { status: 409, error: 'this camera is already in the list, as Cabin' };
  by('add-save').click();
  await settle();
  assert.equal(banner(), 'This camera is already in the list, as Cabin.');

  hub.refuse['POST /api/cameras'] = { status: 500, error: SAID.notSaved };
  by('add-save').click();
  await settle();
  assert.equal(banner(), 'The change could not be made, and nothing was changed; try again.');

  hub.refuse['POST /api/cameras'] = { status: 500 };
  by('add-save').click();
  await settle();
  assert.equal(banner(), "Couldn't save the camera. Try again.", 'no sentence from the hub: the usual plain words');
  assert.equal(hub.cameras.length, 3);
  assert.equal(said().includes('Camera added'), false);
});

test('a Save the hub refuses because its own check failed shows the checks it sent, says so once, and takes Save away', async (t) => {
  const hub = createHub({ cameras: household() });
  const { screen, by, type, shown, said } = await openScreen(t, ADD, { hub });
  by('add-manual').click();
  type(by('add-address'), '192.0.2.60');
  type(by('add-name'), 'Shed');
  by('add-check').click();
  await settle();
  assert.equal(shown(by('add-save')), true);

  hub.tests['192.0.2.60'] = failing('192.0.2.60');
  by('add-save').click();
  await settle();
  assert.equal(hub.changes().at(-1), 'POST /api/cameras {"address":"192.0.2.60","name":"Shed"}');
  assert.equal(screen.problem.querySelector('.banner-title').textContent, 'The camera was not saved.');
  const lines = said();
  assert.ok(lines.includes('A check did not pass'));
  assert.equal(lines.filter((x) => x === SAID.signInRefused).length, 1, 'the hub\'s sentence is on screen, once');
  assert.ok(lines.includes(SAID.videoSkipped));
  assert.equal(shown(by('add-save')), false, 'and Save is gone again');
  assert.equal(hub.cameras.length, 3);

  delete hub.tests['192.0.2.60'];
  by('add-check').click();
  await settle();
  assert.equal(shown(screen.problem), true, 'a new check does not hide why the save failed until it is tried again');
  assert.equal(shown(by('add-save')), true);
  by('add-save').click();
  await settle();
  assert.equal(hub.cameras.length, 4);
});

test('a search the hub could not send says so in its words, and both ways on are still there', async (t) => {
  const hub = createHub({ found: [{ address: '192.0.2.20', label: 'IPC-2000' }], refuse: { 'POST /api/cameras/search': { status: 502, error: SAID.searchFailed } } });
  const { screen, by, shown, dom } = await openScreen(t, ADD, { hub });
  const banner = () => screen.problem.querySelector('.banner-title').textContent;
  by('add-search').click();
  await settle();
  assert.equal(banner(), 'Argus could not look for cameras just now; try again, or enter the address instead.');
  assert.equal(shown(by('add-search')), true);
  assert.equal(by('add-search').disabled, false);
  assert.equal(shown(by('add-manual')), true);
  assert.equal(dom.toasts.textContent, '', 'said once, in place');
  assert.equal(screen.classList.contains('is-stale'), false);

  by('add-search').click();
  await settle();
  assert.equal(shown(screen.problem), false, 'a search that works clears it');
  assert.equal(shown(by('found-192.0.2.20')), true);

  hub.refuse['POST /api/cameras/search'] = { status: 502, error: SAID.searchFailed };
  by('add-again').click();
  await settle();
  assert.equal(banner(), 'Argus could not look for cameras just now; try again, or enter the address instead.');
  assert.equal(shown(by('found-192.0.2.20')), true, 'what was found before stays');
  assert.equal(shown(by('add-instead')), true);
});

test('while a check runs, Start again is switched off; a search set off anyway gets the hub\'s "one at a time" sentence', async (t) => {
  const hub = createHub();
  const { screen, by, type, shown } = await openScreen(t, ADD, { hub });
  by('add-manual').click();
  type(by('add-address'), '192.0.2.20');
  type(by('add-name'), 'Garage');
  const release = hub.hold();
  by('add-check').click();
  by('add-check').click();
  await settle();
  assert.equal(by('add-restart').disabled, true);
  assert.deepEqual(hub.changes(), ['POST /api/cameras/test {"address":"192.0.2.20"}'], 'one check');

  assert.equal(screen.handleKey({}, 'back'), true, 'Back still leads out of the step');
  by('add-search').click();
  await settle();
  assert.equal(screen.problem.querySelector('.banner-title').textContent, 'This device is already looking for a camera or checking one; wait for that to finish.');
  assert.equal(shown(by('add-search')), true);
  release();
  await settle();
  assert.equal(by('add-restart').disabled, false);
  by('add-search').click();
  await settle();
  assert.equal(shown(screen.problem), false, 'once the check is over the search works');
});

test('a sign-in that passes without a hardware ID can still be saved, and the hub\'s sentence about it is shown', async (t) => {
  const unsure = passing('192.0.2.75', { hardwareId: '' });
  unsure.checks[1].detail = SAID.signInUnsure;
  const hub = createHub({ tests: { '192.0.2.75': unsure } });
  const { by, type, shown, said } = await openScreen(t, ADD, { hub });
  by('add-manual').click();
  type(by('add-address'), '192.0.2.75');
  type(by('add-name'), 'Shed');
  by('add-check').click();
  await settle();
  const lines = said();
  assert.ok(lines.includes('All three checks passed'));
  assert.ok(lines.includes(SAID.signInUnsure));
  assert.equal(lines.some((x) => /^Hardware ID/.test(x)), false, 'no empty "Hardware ID" line');
  assert.equal(shown(by('add-save')), true);
  by('add-save').click();
  await settle();
  assert.equal(hub.cameras.length, 1);
});

test('the connection lost while saving: the hub finishes anyway, and the camera is taken up when the list shows it', async (t) => {
  const hub = createHub({ cameras: household() });
  const { screen, by, type, shown, reload } = await openScreen(t, ADD, { hub });
  by('add-manual').click();
  type(by('add-address'), '192.0.2.20');
  type(by('add-name'), 'Garage');
  by('add-check').click();
  await settle();
  hub.refuse['POST /api/cameras'] = { status: 0 };
  by('add-save').click();
  await settle();
  assert.equal(screen.problem.querySelector('.banner-title').textContent, "Couldn't save the camera. Argus isn't connected.");
  assert.equal(shown(by('add-save')), true);
  reload();
  assert.equal(shown(by('add-save')), true, 'nothing new in the list: still waiting to be saved');

  hub.cameras.push(camera(4, 'Garage', { address: '192.0.2.20' }));
  reload();
  assert.equal(screen.doneTitle.textContent, 'Garage was added');
  assert.equal(shown(by('add-done')), true);
  assert.equal(screen.picture.querySelector('hc-camera-tile').data.camera.id, 'cam4');
  assert.equal(shown(screen.problem), false);
});

test('a lost save is not taken up for another address, nor after starting again', async (t) => {
  const hub = createHub({ cameras: household() });
  const { by, type, shown, reload } = await openScreen(t, ADD, { hub });
  by('add-manual').click();
  type(by('add-address'), '192.0.2.20');
  type(by('add-name'), 'Garage');
  by('add-check').click();
  await settle();
  hub.refuse['POST /api/cameras'] = { status: 0 };
  by('add-save').click();
  await settle();
  type(by('add-address'), '192.0.2.21');
  hub.cameras.push(camera(4, 'Garage', { address: '192.0.2.20' }));
  reload();
  assert.equal(shown(by('add-done')), false);
  assert.equal(shown(by('add-check')), true);
});

test('a camera removed and added again is a new camera, and the page shows the new one', async (t) => {
  const hub = createHub({ cameras: household() });
  const { dom, screen, by, type, wait } = await openScreen(t, ADD, { hub });
  const add = async () => {
    by('add-manual').click();
    type(by('add-address'), '192.0.2.30');
    type(by('add-name'), 'Gate');
    by('add-check').click();
    await settle();
    by('add-save').click();
    await settle();
  };
  await add();
  assert.equal(screen.picture.querySelector('hc-camera-tile').data.camera.id, 'cam4');
  by('add-undo').click();
  await settle();
  wait(1000);
  dialogButton(dom, 'Remove').click();
  await settle();
  await add();
  const tile = screen.picture.querySelector('hc-camera-tile');
  assert.equal(tile.data.camera.id, 'cam5', 'a new id');
  assert.equal(tile.data.stream, 'cam5_sd', 'and its own picture, not the removed one\'s');
});

test('at 16 cameras Add is switched off with the reason, and the hub\'s refusal is shown if it comes first', async (t) => {
  const many = Array.from({ length: 15 }, (_, i) => camera(i + 1, `Camera ${i + 1}`));
  const hub = createHub({ cameras: many });
  const { screen, by, type, said, reload } = await openScreen(t, ADD, { hub });
  by('add-manual').click();
  type(by('add-address'), '192.0.2.99');
  type(by('add-name'), 'Last');
  by('add-check').click();
  await settle();
  hub.refuse['POST /api/cameras'] = { status: 409, error: SAID.full };
  by('add-save').click();
  await settle();
  assert.equal(screen.problem.querySelector('.banner-title').textContent, 'There are already 16 cameras.');

  hub.cameras.push(camera(16, 'Camera 16'));
  reload();
  assert.equal(by('add-check').disabled, true);
  assert.equal(by('add-save').disabled, true);
  assert.ok(said().includes('There are already 16 cameras, the most Argus can keep.'));
});

test('Search, Check and Save each show that they are working and cannot be set off twice', async (t) => {
  const hub = createHub({ found: [{ address: '192.0.2.20', label: 'IPC-2000' }] });
  const { by, type, said } = await openScreen(t, ADD, { hub });

  let release = hub.hold();
  by('add-search').click();
  by('add-search').click();
  await settle();
  assert.equal(by('add-search').getAttribute('aria-busy'), 'true');
  assert.equal(by('add-search').textContent, 'Looking');
  assert.ok(said().includes('Looking for cameras. This can take a few seconds.'));
  release();
  await settle();
  assert.equal(hub.changes().length, 1, 'one search');
  assert.equal(by('add-search').getAttribute('aria-busy'), null);
  assert.equal(by('add-search').textContent, 'Look for cameras');

  by('found-192.0.2.20').click();
  type(by('add-name'), 'Garage');
  release = hub.hold();
  by('add-check').click();
  by('add-check').click();
  by('add-address').dispatchEvent({ type: 'keydown', key: 'Enter' });
  await settle();
  assert.equal(by('add-check').getAttribute('aria-busy'), 'true');
  assert.equal(by('add-check').textContent, 'Checking');
  assert.equal(by('add-address').readOnly, true, 'the address cannot change under a running check');
  assert.ok(said().includes('Checking the camera. This can take up to half a minute.'));
  release();
  await settle();
  assert.equal(hub.changes().length, 2, 'one check');
  assert.equal(by('add-check').textContent, 'Check');
  assert.equal(by('add-address').readOnly, false);

  release = hub.hold();
  by('add-save').click();
  by('add-save').click();
  await settle();
  assert.equal(by('add-save').getAttribute('aria-busy'), 'true');
  assert.equal(by('add-save').textContent, 'Saving');
  assert.equal(by('add-name').readOnly, true);
  assert.ok(said().includes('Saving the camera. This can take up to a minute. Live pictures pause for a moment.'));
  by('add-check').click();
  release();
  await settle();
  assert.deepEqual(hub.changes().map((s) => s.split(' ').slice(0, 2).join(' ')), ['POST /api/cameras/search', 'POST /api/cameras/test', 'POST /api/cameras']);
  assert.equal(hub.cameras.length, 1, 'one camera, not two');
});

test('an empty search says so and offers to look again or enter the address instead', async (t) => {
  const { hub, by, shown, said, dom } = await openScreen(t, ADD);
  by('add-search').click();
  await settle();
  assert.ok(said().includes('No new cameras found'));
  assert.ok(said().includes('Check the camera is switched on and joined to the home Wi-Fi, then look again.'));
  same(dom.document.activeElement, by('add-again'));
  by('add-again').click();
  await settle();
  assert.equal(hub.changes().length, 2);
  by('add-instead').click();
  assert.equal(shown(by('add-address')), true);
  assert.equal(by('add-address').value, '');
});

test('a camera whose sharp picture is H265 gets the one plain line about browsers', async (t) => {
  const hub = createHub({ tests: { '192.0.2.70': passing('192.0.2.70', { sharp: 'H265' }) } });
  const { by, type, said } = await openScreen(t, ADD, { hub });
  by('add-manual').click();
  type(by('add-address'), '192.0.2.70');
  by('add-check').click();
  await settle();
  assert.equal(said().filter((x) => /sharp picture/.test(x)).length, 1);
  assert.ok(said().includes('The sharp picture may not show on some browsers. The small picture will.'));
  type(by('add-address'), '192.0.2.71');
  by('add-check').click();
  await settle();
  assert.equal(said().some((x) => /sharp picture/.test(x)), false, 'and no line for an ordinary camera');
});

test('away from home: every way to add is switched off with the visible reason, on every step', async (t) => {
  const hub = createHub({ cameras: household(), found: [{ address: '192.0.2.20', label: 'IPC-2000' }] });
  const { screen, by, type, said, reload } = await openScreen(t, ADD, { hub });
  const reasons = () => said().filter((x) => x === 'Argus is away from home').length;

  hub.atHome = false;
  reload();
  assert.equal(by('add-search').disabled, true);
  assert.equal(by('add-manual').disabled, true);
  assert.equal(reasons(), 1);
  assert.equal(by('add-search').getAttribute('aria-describedby'), screen.chooseReason.id);
  by('add-search').click();
  by('add-manual').click();
  await settle();
  assert.deepEqual(hub.changes(), [], 'nothing is asked of the hub');

  hub.atHome = true;
  reload();
  assert.equal(by('add-search').disabled, false);
  assert.equal(reasons(), 0);
  by('add-search').click();
  await settle();
  hub.atHome = false;
  reload();
  assert.equal(by('found-192.0.2.20').disabled, true);
  assert.equal(by('add-again').disabled, true);
  assert.equal(reasons(), 1);

  hub.atHome = true;
  reload();
  by('found-192.0.2.20').click();
  type(by('add-name'), 'Garage');
  by('add-check').click();
  await settle();
  hub.atHome = false;
  reload();
  assert.equal(by('add-check').disabled, true);
  assert.equal(by('add-address').disabled, true);
  assert.equal(by('add-save').disabled, true);
  assert.equal(reasons(), 2, 'under Check and under Save');
  by('add-save').click();
  await settle();
  assert.equal(hub.cameras.length, 3);

  hub.atHome = true;
  reload();
  assert.equal(by('add-save').disabled, false, 'back home, the passed check still stands');
});

test('the hub\'s own away refusal is shown when the page had not heard yet', async (t) => {
  const hub = createHub();
  const { screen, by } = await openScreen(t, ADD, { hub });
  hub.atHome = false;
  by('add-search').click();
  await settle();
  assert.equal(screen.problem.querySelector('.banner-title').textContent, 'Argus is away from home, so it cannot reach the cameras.');
});

test('Back steps back through the flow before it leaves, and Start again clears what was typed', async (t) => {
  const hub = createHub({ found: [{ address: '192.0.2.20', label: 'IPC-2000' }] });
  const { screen, by, type, shown } = await openScreen(t, ADD, { hub });
  assert.equal(screen.handleKey({}, 'back'), false, 'on the first step Back leaves the screen');
  assert.equal(screen.handleKey({}, 'arrow'), false);
  by('add-search').click();
  await settle();
  by('found-192.0.2.20').click();
  assert.equal(shown(by('add-address')), true);
  assert.equal(screen.handleKey({}, 'back'), true);
  assert.equal(shown(by('found-192.0.2.20')), true, 'back to what was found');
  assert.equal(screen.handleKey({}, 'back'), true);
  assert.equal(shown(by('add-search')), true);
  assert.equal(screen.handleKey({}, 'back'), false);

  by('add-manual').click();
  type(by('add-address'), '192.0.2.20');
  type(by('add-name'), 'Garage');
  by('add-restart').click();
  assert.equal(shown(by('add-search')), true);
  by('add-manual').click();
  assert.equal(by('add-address').value, '');
  assert.equal(by('add-name').value, '');
  assert.equal(screen.handleKey({}, 'back'), true);
  assert.equal(shown(by('add-search')), true, 'with nothing found, Back from the address goes to the start');
});

test('with a remote: focus walks the form top to bottom and skips what is switched off or hidden', async (t) => {
  const { dom, by, type } = await openScreen(t, ADD, { mode: 'tv' });
  const { moveFocus } = await import('../../../web/src/focus.js');
  const app = dom.document.getElementById('app');
  const walk = (first) => {
    first.focus();
    const seen = [first.dataset.focusKey];
    for (let i = 0; i < 12 && moveFocus(app, 'down'); i++) seen.push(dom.document.activeElement.dataset.focusKey);
    return seen;
  };
  assert.deepEqual(walk(by('back')), ['back', 'add-search', 'add-manual']);
  by('add-manual').click();
  same(dom.document.activeElement, by('add-address'));
  assert.deepEqual(walk(by('back')), ['back', 'add-address', 'add-name', 'add-check', 'add-restart'], 'no Save in the order before a check passed');
  type(by('add-address'), '192.0.2.20');
  by('add-check').click();
  await settle();
  assert.deepEqual(walk(by('back')), ['back', 'add-address', 'add-name', 'add-check', 'add-restart'], 'Save is shown switched off, so it is not a stop');
  type(by('add-name'), 'Garage');
  assert.deepEqual(walk(by('back')), ['back', 'add-address', 'add-name', 'add-check', 'add-save', 'add-restart']);
  by('add-save').click();
  await settle();
  same(dom.document.activeElement, by('add-done'), 'after saving, focus is on "Looks right"');
  assert.deepEqual(walk(by('back')), ['back', 'add-done', 'add-undo']);
});

test('the new camera vanishing while its picture is being confirmed leaves a plain message and a way back', async (t) => {
  const hub = createHub();
  const { screen, by, type, shown, said, reload } = await openScreen(t, ADD, { hub });
  by('add-manual').click();
  type(by('add-address'), '192.0.2.20');
  type(by('add-name'), 'Garage');
  by('add-check').click();
  await settle();
  by('add-save').click();
  await settle();
  assert.equal(shown(by('add-done')), true);
  hub.cameras.length = 0;
  reload();
  assert.equal(shown(by('add-done')), false);
  assert.equal(shown(by('add-undo')), false);
  assert.ok(said().includes('This camera has been removed'));
  assert.equal(by('back-to-cameras').getAttribute('href'), '#/settings/cameras');
  assert.equal(screen.picture.children.length, 0, 'its picture is let go');
});

test('Change address: check, then save; the hub\'s refusal of a different camera is shown', async (t) => {
  const hub = createHub({ cameras: household(), changes: { '192.0.2.80': wrongCamera('192.0.2.80') } });
  const { screen, by, type, shown, said, refreshed, nav, dom } = await openScreen(t, ADDRESS, { hub, route: { name: 'camera-address', id: 'cam2', query: {} }, at: '#/settings/cameras/cam2/address' });
  assert.deepEqual(said().filter((x) => /Cabin|192\.0\.2\.12/.test(x)), ['Cabin', '192.0.2.12']);
  assert.equal(screen.querySelector('.back-link').getAttribute('href'), '#/settings/cameras/cam2');
  assert.equal(shown(by('addr-save')), false);

  type(by('addr-address'), '192.0.2.80');
  by('addr-check').click();
  await settle();
  assert.equal(hub.changes().at(-1), 'POST /api/cameras/test {"address":"192.0.2.80"}');
  assert.equal(shown(by('addr-save')), true, 'a camera is there; only the hub knows whether it is this one');

  by('addr-save').click();
  await settle();
  assert.equal(hub.changes().at(-1), 'PATCH /api/cameras/cam2 {"address":"192.0.2.80"}');
  assert.equal(screen.problem.querySelector('.banner-title').textContent, 'The address was not changed.');
  assert.equal(said().filter((x) => x === 'The device at this address is not this camera.').length, 1);
  assert.equal(shown(by('addr-save')), false);
  assert.equal(hub.cameras[1].address, '192.0.2.12');
  assert.equal(nav.hash(), '#/settings/cameras/cam2/address', 'still here, with a way back in the header');

  delete hub.addressChanges['192.0.2.80'];
  by('addr-check').click();
  await settle();
  const release = hub.hold();
  by('addr-save').click();
  by('addr-save').click();
  await settle();
  assert.equal(by('addr-save').textContent, 'Saving');
  assert.ok(said().includes('Saving the new address. This can take up to a minute. Live pictures pause for a moment.'));
  release();
  await settle();
  assert.deepEqual(hub.changes().filter((s) => s.startsWith('PATCH')), ['PATCH /api/cameras/cam2 {"address":"192.0.2.80"}', 'PATCH /api/cameras/cam2 {"address":"192.0.2.80"}'], 'one refused, one accepted, none doubled');
  assert.equal(hub.cameras[1].address, '192.0.2.80');
  assert.deepEqual(refreshed.filter((x) => x !== 'settings'), ['cameras']);
  assert.equal(dom.toasts.textContent, 'Cabin now uses 192.0.2.80.');
  assert.equal(nav.hash(), '#/settings/cameras/cam2');
});

test('Change address: the address the camera already has gets a helpful sentence and is not sent', async (t) => {
  const hub = createHub({ cameras: household() });
  const { by, type, said, shown } = await openScreen(t, ADDRESS, { hub, route: { name: 'camera-address', id: 'cam2', query: {} } });
  type(by('addr-address'), '192.0.2.012');
  by('addr-check').click();
  await settle();
  assert.ok(said().includes('That is the address this camera has now. Type the new one.'));
  assert.deepEqual(hub.changes(), []);
  assert.equal(shown(by('addr-save')), false);
});

test('Change address: each refusal is shown in the hub\'s words, and Save can be tried again', async (t) => {
  const hub = createHub({ cameras: household() });
  const { screen, by, type, shown } = await openScreen(t, ADDRESS, { hub, route: { name: 'camera-address', id: 'cam2', query: {} } });
  const banner = () => screen.problem.querySelector('.banner-title').textContent;
  type(by('addr-address'), '192.0.2.80');
  by('addr-check').click();
  await settle();
  for (const [refusal, sentence] of [
    [{ status: 429, error: SAID.busy }, 'This device is already looking for a camera or checking one; wait for that to finish.'],
    [{ status: 409, error: SAID.away }, 'Argus is away from home, so it cannot reach the cameras.'],
    [{ status: 400, error: SAID.notHome }, "That address is not on the home network; a camera's address starts like the hub's own, 192.168.1.…"],
    [{ status: 500, error: SAID.notSaved }, 'The change could not be made, and nothing was changed; try again.'],
    [{ status: 0 }, "Couldn't change the address. Argus isn't connected."],
  ]) {
    hub.refuse['PATCH /api/cameras/cam2'] = refusal;
    by('addr-save').click();
    await settle();
    assert.equal(banner(), sentence);
    assert.equal(shown(by('addr-save')), true);
    assert.equal(by('addr-save').getAttribute('aria-busy'), null);
  }
  assert.equal(hub.cameras[1].address, '192.0.2.12');
});

test('Change address: leaving while it saves does not pull the screen back afterwards', async (t) => {
  const hub = createHub({ cameras: household() });
  const { screen, by, type, nav, dom } = await openScreen(t, ADDRESS, { hub, route: { name: 'camera-address', id: 'cam2', query: {} }, at: '#/settings/cameras/cam2/address' });
  type(by('addr-address'), '192.0.2.80');
  by('addr-check').click();
  await settle();
  const release = hub.hold();
  by('addr-save').click();
  await settle();
  screen.remove();
  globalThis.location.hash = '#/live';
  release();
  await settle();
  assert.equal(hub.cameras[1].address, '192.0.2.80', 'the hub finished the change');
  assert.equal(nav.hash(), '#/live');
  assert.equal(dom.toasts.textContent, 'Cabin now uses 192.0.2.80.', 'and it is still said');
});

test('Change address away from home is switched off with the reason; a removed camera gets a message and a way back', async (t) => {
  const hub = createHub({ cameras: household(), atHome: false });
  const { by, said, shown, reload } = await openScreen(t, ADDRESS, { hub, route: { name: 'camera-address', id: 'cam2', query: {} } });
  assert.equal(by('addr-address').disabled, true);
  assert.equal(by('addr-check').disabled, true);
  assert.ok(said().includes('Argus is away from home'));
  by('addr-check').click();
  await settle();
  assert.deepEqual(hub.changes(), []);

  hub.atHome = true;
  hub.cameras.splice(1, 1);
  reload();
  assert.equal(shown(by('addr-check')), false);
  assert.ok(said().includes('This camera has been removed'));
  assert.equal(by('back-to-cameras').getAttribute('href'), '#/settings/cameras');
});

test('one tap cannot remove the camera just added: the question opens on Cancel and a tap in the same place is not an answer', async (t) => {
  const hub = createHub();
  const { dom, by, type, wait } = await openScreen(t, ADD, { hub });
  by('add-manual').click();
  type(by('add-address'), '192.0.2.20');
  type(by('add-name'), 'Garage');
  by('add-check').click();
  await settle();
  by('add-save').click();
  await settle();

  tap(dom, by('add-undo'), 200, 500);
  await settle();
  assert.equal(dom.dialog.open, true);
  wait(120);
  tap(dom, dialogButton(dom, 'Remove'), 201, 499);
  await settle();
  assert.equal(dom.dialog.open, true, 'the second tap of a double tap');
  wait(3000);
  tap(dom, dialogButton(dom, 'Remove'), 199, 501);
  await settle();
  assert.equal(dom.dialog.open, true, 'nor a slow tap in the same place');
  tap(dom, dialogButton(dom, 'Cancel'), 200, 560);
  await settle();

  by('add-undo').focus();
  pressOk(dom);
  await settle();
  wait(1000);
  pressOk(dom);
  await settle();
  assert.equal(dom.dialog.open, false, 'OK twice lands on Cancel');
  assert.equal(hub.cameras.length, 1);

  pressOk(dom);
  await settle();
  wait(1000);
  pressArrow(dom);
  dialogButton(dom, 'Remove').focus();
  pressOk(dom);
  await settle();
  assert.equal(hub.cameras.length, 0, 'a move and then OK removes it');
});

test('the saving line and a refusal sit right under Save, above Start again', async (t) => {
  const { screen, by, shown } = await openScreen(t, ADD);
  const order = [...screen.content.children];
  assert.ok(order.indexOf(screen.details) < order.indexOf(screen.status));
  assert.ok(order.indexOf(screen.status) < order.indexOf(screen.problem));
  assert.ok(order.indexOf(screen.problem) < order.indexOf(screen.restartRow));
  assert.equal(shown(by('add-restart')), false, 'Start again belongs to the address step only');
  by('add-manual').click();
  assert.equal(shown(by('add-restart')), true);
});

test('leaving while a camera is being saved: the list points to it, and Add camera opens on its picture to confirm', async (t) => {
  const hub = createHub({ cameras: household() });
  const { dom, screen, by, type, shown, store } = await openScreen(t, ADD, { hub });
  by('add-manual').click();
  await settle();
  type(by('add-address'), '192.0.2.30');
  type(by('add-name'), 'Gate');
  by('add-check').click();
  await settle();
  const release = hub.hold();
  by('add-save').click();
  await settle();
  screen.remove();
  globalThis.location.hash = '#/settings/cameras';
  assert.equal(store.get().justAdded, null, 'nothing to confirm while the hub still works');
  release();
  await settle();
  assert.equal(hub.cameras.length, 4, 'the hub finished the add');
  assert.equal(store.get().justAdded, 'cam4');

  const list = dom.document.createElement('hc-screen-cameras');
  list.route = { name: 'cameras', query: {} };
  dom.screen.append(list);
  await settle();
  const note = list.querySelector('[data-focus-key="just-added"]');
  assert.equal(shown(note), true);
  assert.match(note.textContent, /^Gate was just addedCheck that its picture is from the right camera\./);
  assert.equal(note.getAttribute('href'), '#/settings/cameras/add');
  list.remove();

  const again = dom.document.createElement(ADD);
  again.route = { name: ADD, query: {} };
  dom.screen.append(again);
  await settle();
  const find = (key) => again.querySelector(`[data-focus-key="${key}"]`);
  assert.equal(again.doneTitle.textContent, 'Gate was added');
  assert.equal(again.picture.querySelector('hc-camera-tile').data.camera.id, 'cam4');
  assert.equal(shown(find('add-done')), true);
  assert.equal(shown(find('add-undo')), true, 'it can still be removed');
  assert.equal(shown(find('add-search')), false);
  find('add-done').click();
  assert.equal(store.get().justAdded, null, '"Looks right" settles it');
  again.remove();
});

test('a camera saved while the screen stayed open is confirmed there and leaves no reminder on the list', async (t) => {
  const hub = createHub({ cameras: household() });
  const { dom, by, type, shown, store } = await openScreen(t, ADD, { hub });
  by('add-manual').click();
  await settle();
  type(by('add-address'), '192.0.2.30');
  type(by('add-name'), 'Gate');
  by('add-check').click();
  await settle();
  by('add-save').click();
  await settle();
  assert.equal(shown(by('add-done')), true);
  assert.equal(store.get().justAdded, null);
  const list = dom.document.createElement('hc-screen-cameras');
  list.route = { name: 'cameras', query: {} };
  dom.screen.append(list);
  await settle();
  assert.equal(shown(list.querySelector('[data-focus-key="just-added"]')), false);
  list.remove();
});
