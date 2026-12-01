import test from 'node:test';
import assert from 'node:assert/strict';
import { settle } from '../support/fake-dom.js';
import { createHub, camera } from '../support/fake-hub.js';
import { openScreen } from '../support/camera-screens.js';

test('the Troubleshoot sheet closes by itself, saying why, when its camera is removed', async (t) => {
  const hub = createHub({ cameras: [camera(1, 'Patio'), camera(2, 'Cabin', { state: 'offline' })] });
  const { dom, reload } = await openScreen(t, 'hc-screen-live', { hub, at: '#/live' });
  const { openTroubleshoot } = await import('../../../web/src/components/troubleshoot.js');
  const closed = openTroubleshoot('cam2');
  await settle();
  assert.equal(dom.dialog.open, true);
  assert.equal(dom.document.getElementById('trouble-title').textContent, 'Cabin is offline');
  hub.cameras[0].state = 'offline';
  reload();
  assert.equal(dom.dialog.open, true, 'another camera changing leaves it open');
  hub.cameras.splice(1, 1);
  reload();
  assert.equal(dom.dialog.open, false);
  assert.equal(await closed, null);
  assert.equal(dom.toasts.textContent, 'Cabin was removed');
});

test('Troubleshoot for a camera that is not in the list opens nothing', async (t) => {
  const { dom } = await openScreen(t, 'hc-screen-live', { hub: createHub({ cameras: [camera(1, 'Patio')] }), at: '#/live' });
  const { openTroubleshoot } = await import('../../../web/src/components/troubleshoot.js');
  assert.equal(await openTroubleshoot('cam7'), null);
  assert.equal(dom.dialog.open, false);
});
