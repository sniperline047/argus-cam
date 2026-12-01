import test from 'node:test';
import assert from 'node:assert/strict';
import { createHub, camera } from '../support/fake-hub.js';
import { openScreen } from '../support/camera-screens.js';

const household = () => [camera(1, 'Patio'), camera(2, 'Cabin'), camera(3, 'Garden')];

test('an admin\'s Settings has a Cameras entry that says how many there are', async (t) => {
  const hub = createHub({ cameras: household() });
  const { by, reload } = await openScreen(t, 'hc-screen-settings', { hub });
  assert.equal(by('set-cameras').getAttribute('href'), '#/settings/cameras');
  assert.equal(by('set-cameras').textContent, 'Cameras3 cameras');
  hub.cameras.length = 1;
  reload();
  assert.equal(by('set-cameras').textContent, 'Cameras1 camera');
  hub.cameras.length = 0;
  reload();
  assert.equal(by('set-cameras').textContent, 'CamerasNo cameras yet');
});

test('a viewer never sees the Cameras entry, nor any way to add, change or remove a camera', async (t) => {
  const { screen, by } = await openScreen(t, 'hc-screen-settings', { hub: createHub({ cameras: household() }), me: { role: 'viewer', device: 'Living room TV' } });
  assert.equal(by('set-cameras'), null);
  assert.equal(screen.querySelectorAll('a').filter((a) => (a.getAttribute('href') || '').includes('cameras')).length, 0);
  assert.equal(/\bCameras\b|Add camera|\b[Aa]ddress\b|Remove/.test(screen.textContent), false);
  assert.match(screen.textContent, /Ask the owner to change settings\./);
});

test('a viewer who types a camera screen\'s address lands on Settings; a waiting device on its waiting screen', async () => {
  const r = await import('../../../web/src/router.js');
  for (const hash of ['#/settings/cameras', '#/settings/cameras/add', '#/settings/cameras/cam1', '#/settings/cameras/cam1/address']) {
    const asked = r.parse(hash);
    assert.equal(r.allowed(asked, 'viewer'), false, hash);
    assert.deepEqual(r.resolve(asked, 'viewer'), { name: 'settings', query: {} }, hash);
    assert.deepEqual(r.resolve(asked, 'pending'), { name: 'waiting', query: {} }, hash);
    assert.equal(r.allowed(asked, 'admin'), true, hash);
  }
});
