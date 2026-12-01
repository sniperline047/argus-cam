import test from 'node:test';
import assert from 'node:assert/strict';
import { settle } from '../support/fake-dom.js';
import { createHub, camera } from '../support/fake-hub.js';
import { openScreen } from '../support/camera-screens.js';

const household = () => [camera(1, 'Patio'), camera(2, 'Cabin'), camera(3, 'Garden')];

async function open(t, hub, query = { camera: 'cam2' }) {
  const ctx = await openScreen(t, 'hc-screen-recordings', { hub, route: { name: 'recordings', query }, at: '#/recordings' });
  await settle();
  const chips = () => ctx.screen.cameraChips.querySelectorAll('[role="radio"]');
  return {
    ...ctx,
    names: () => chips().map((c) => c.textContent),
    chosen: () => (chips().find((c) => c.getAttribute('aria-checked') === 'true') || {}).textContent,
    dayReads: () => hub.sent.filter((s) => s.startsWith('GET /api/recordings/days')),
  };
}

test('the camera picker follows the list: a new camera is offered, a renamed one renamed, and the choice stays', async (t) => {
  const hub = createHub({ cameras: household() });
  const { names, chosen, dayReads, reload } = await open(t, hub);
  assert.deepEqual(names(), ['Patio', 'Cabin', 'Garden']);
  assert.equal(chosen(), 'Cabin');
  assert.deepEqual(dayReads(), ['GET /api/recordings/days?camera=cam2']);

  hub.cameras.push(camera(4, 'Garage'));
  hub.cameras[0].name = 'Front door';
  reload();
  await settle();
  assert.deepEqual(names(), ['Front door', 'Cabin', 'Garden', 'Garage']);
  assert.equal(chosen(), 'Cabin');
  assert.equal(dayReads().length, 1, 'the days of the camera being watched are not read again');
});

test('the camera whose recordings are open is removed: it is said, and the first camera is shown', async (t) => {
  const hub = createHub({ cameras: household() });
  const { dom, names, chosen, dayReads, reload } = await open(t, hub);
  hub.cameras.splice(1, 1);
  reload();
  await settle();
  assert.deepEqual(names(), ['Patio', 'Garden']);
  assert.equal(chosen(), 'Patio');
  assert.equal(dom.toasts.textContent, 'Cabin was removed. Showing Patio.');
  assert.equal(dayReads().at(-1), 'GET /api/recordings/days?camera=cam1');
  reload();
  await settle();
  assert.equal(dom.toasts.textContent, 'Cabin was removed. Showing Patio.', 'said once');
});

test('a link to a camera that is not there opens the first camera without a word', async (t) => {
  const { dom, chosen } = await open(t, createHub({ cameras: household() }), { camera: 'cam9' });
  assert.equal(chosen(), 'Patio');
  assert.equal(dom.toasts.textContent, '');
});

test('the last camera goes: one message; a camera is added: the pickers are back', async (t) => {
  const hub = createHub({ cameras: household() });
  const { screen, names, chosen, said, reload } = await open(t, hub);
  hub.cameras.length = 0;
  reload();
  await settle();
  assert.deepEqual(said().filter((x) => /No cameras|first camera/.test(x)), ['No cameras yet', 'Add your first camera to start watching.']);
  assert.equal(screen.querySelectorAll('[role="radio"]').length, 0);
  reload();
  assert.equal(screen.querySelectorAll('.empty').length, 1, 'later polls leave the message alone');

  hub.cameras.push(camera(5, 'Shed'));
  reload();
  await settle();
  assert.deepEqual(names(), ['Shed']);
  assert.equal(chosen(), 'Shed');
  assert.equal(said().includes('No cameras yet'), false);
});
