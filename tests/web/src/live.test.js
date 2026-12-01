import test from 'node:test';
import assert from 'node:assert/strict';
import { settle, same } from '../support/fake-dom.js';
import { createHub, camera } from '../support/fake-hub.js';
import { openScreen } from '../support/camera-screens.js';

const LIVE = 'hc-screen-live';
const some = (n) => Array.from({ length: n }, (_, i) => camera(i + 1, `Camera ${i + 1}`));
const tiles = (screen) => screen.grid.querySelectorAll('hc-camera-tile');

test('no cameras, admin: "No cameras yet" with Add camera, said once', async (t) => {
  const { screen, by, said } = await openScreen(t, LIVE, { at: '#/live' });
  assert.equal(said().filter((x) => x === 'No cameras yet').length, 1, 'not in the header as well');
  assert.ok(said().includes('Add your first camera to start watching.'));
  assert.equal(by('add-camera').tagName, 'A');
  assert.equal(by('add-camera').getAttribute('href'), '#/settings/cameras/add');
  assert.equal(tiles(screen).length, 0);
  assert.equal(screen.latest.hidden, true);
});

test('no cameras, viewer: "No cameras yet. Ask the owner to add one." and nothing to press', async (t) => {
  const { screen, by, said } = await openScreen(t, LIVE, { me: { role: 'viewer', device: 'Living room TV' }, at: '#/live' });
  assert.deepEqual(said().filter((x) => /No cameras|owner/.test(x)), ['No cameras yet', 'Ask the owner to add one.']);
  assert.equal(by('add-camera'), null);
  assert.equal(screen.grid.querySelectorAll('a, button').length, 0);
});

test('no cameras and away from home: Add camera is switched off with the reason, and comes back with the hub', async (t) => {
  const hub = createHub({ atHome: false });
  const { by, said, reload } = await openScreen(t, LIVE, { hub, at: '#/live' });
  assert.equal(by('add-camera').tagName, 'BUTTON');
  assert.equal(by('add-camera').disabled, true);
  assert.ok(said().includes('Argus is away from home'));
  const before = by('add-camera');
  reload();
  same(by('add-camera'), before, 'a poll that changes nothing rebuilds nothing');
  hub.atHome = true;
  reload();
  assert.equal(by('add-camera').tagName, 'A');
  assert.equal(said().includes('Argus is away from home'), false);
});

test('the grid follows the list: a camera appears, one vanishes, the last one goes, one comes back', async (t) => {
  const hub = createHub({ cameras: some(3) });
  const { screen, by, said, reload } = await openScreen(t, LIVE, { hub, at: '#/live' });
  await settle();
  assert.deepEqual(tiles(screen).map((x) => x.data.camera.id), ['cam1', 'cam2', 'cam3']);
  const first = tiles(screen)[0];

  hub.cameras.push(camera(4, 'Garage'));
  reload();
  assert.deepEqual(tiles(screen).map((x) => x.data.camera.name), ['Camera 1', 'Camera 2', 'Camera 3', 'Garage']);
  same(tiles(screen)[0], first, 'the tiles that stay are the same tiles, so their pictures keep playing');

  hub.cameras.splice(1, 1);
  reload();
  assert.deepEqual(tiles(screen).map((x) => x.data.camera.id), ['cam1', 'cam3', 'cam4']);
  assert.equal(screen.grid.dataset.count, '3');

  hub.cameras.length = 0;
  reload();
  assert.equal(tiles(screen).length, 0);
  assert.ok(said().includes('No cameras yet'));
  assert.ok(by('add-camera'));

  hub.cameras.push(camera(5, 'Shed'));
  reload();
  assert.deepEqual(tiles(screen).map((x) => x.data.camera.name), ['Shed']);
  assert.equal(said().includes('No cameras yet'), false);
  assert.equal(by('add-camera'), null);
});

for (const mode of ['phone', 'wide', 'tv']) {
  test(`cameras that go offline together each keep their own tile, with no banner or box around them: ${mode}`, async (t) => {
    const hub = createHub({ cameras: [camera(1, 'Patio', { state: 'offline' }), camera(2, 'Cabin', { state: 'offline' }), camera(3, 'Garage')] });
    const { screen, said } = await openScreen(t, LIVE, { hub, at: '#/live', mode });
    const { store } = await import('../../../web/src/context.js');
    store.set({ events: [{ id: 2, kind: 'router_down', router: 'router1', time: new Date().toISOString() }, { id: 1, kind: 'offline', camera: 'cam1', time: new Date().toISOString() }] });
    await settle();
    assert.deepEqual(tiles(screen).map((x) => x.data.camera.id), ['cam1', 'cam2', 'cam3']);
    for (const tile of tiles(screen)) same(tile.parentNode, screen.grid, 'every tile sits in the grid itself');
    assert.equal(screen.querySelectorAll('.router-group').length, 0);
    assert.equal(said().some((x) => /Wi-Fi|router/i.test(x)), false, 'nothing is said about a router');
  });
}

const LAYOUTS = {
  phone: { key: 'count', want: { 0: '0', 1: '1', 2: '2', 3: '3', 4: '4', 6: '6', 16: '16' } },
  wide: { key: 'columns', want: { 0: '2', 1: '1', 2: '2', 3: '3', 4: '2', 6: '3', 16: '4' } },
  tv: { key: 'arrangement', want: { 0: 'one', 1: 'one', 2: 'two', 3: 'three', 4: 'four', 6: 'six', 16: 'sixteen' } },
};

for (const [mode, { key, want }] of Object.entries(LAYOUTS)) {
  test(`the grid is laid out for 0, 1, 2, 3, 4, 6 and 16 cameras: ${mode}`, async (t) => {
    const hub = createHub();
    const { screen, reload } = await openScreen(t, LIVE, { hub, mode, at: '#/live' });
    for (const [n, value] of Object.entries(want)) {
      const count = Number(n);
      hub.cameras.splice(0, hub.cameras.length, ...some(count));
      reload();
      assert.equal(screen.grid.dataset[key], value, `${n} cameras`);
      assert.equal(screen.grid.dataset.count, n);
      assert.equal(tiles(screen).length, count);
      assert.equal(tiles(screen).filter((x) => x.classList.contains('tile-compact')).length, count === 16 && mode !== 'phone' ? 16 : 0, `${n}: only a crowded grid is compact, never the phone's one column`);
      assert.equal(new Set(tiles(screen).map((x) => x.data.size)).size <= (mode === 'tv' && count === 3 ? 2 : 1), true, `${n}: tile sizes`);
      assert.equal(tiles(screen).filter((x) => x.classList.contains('slot-large')).length, mode === 'tv' && (count === 1 || count === 3) ? 1 : 0, `${n}: the large slot`);
      assert.equal(new Set(tiles(screen).map((x) => x.data.focusKey)).size, count, 'every tile can be reached by name');
    }
  });
}
