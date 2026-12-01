import test from 'node:test';
import assert from 'node:assert/strict';
import { installDom } from '../support/fake-dom.js';

async function open(t, me) {
  const dom = installDom();
  t.after(() => dom.restore());
  const { store } = await import('../../../web/src/context.js');
  await import('../../../web/src/screens/waiting.js');
  store.set({ me });
  const screen = dom.document.createElement('hc-screen-waiting');
  dom.screen.append(screen);
  t.after(() => screen.remove());
  return { dom, screen, store };
}

test('a waiting device with no name is called what the owner\'s list calls it', async (t) => {
  const { screen, store } = await open(t, { role: 'pending', device: '', code: '8827' });
  const { deviceLabel } = await import('../../../web/src/device-words.js');
  assert.equal(screen.name.textContent, 'Unnamed device');
  assert.equal(screen.name.textContent, deviceLabel({ name: '' }), 'the same words as the owner sees');
  assert.equal(screen.code.textContent, '8827');
  assert.equal(screen.code.getAttribute('aria-label'), 'Code 8 8 2 7');
  assert.equal(screen.textContent.includes('A new device'), false);
  store.set({ me: { role: 'pending', device: 'Nana\'s phone', code: '8827' } });
  assert.equal(screen.name.textContent, 'Nana\'s phone');
});

test('the waiting and blocked screens need only the role, the name and the code', async (t) => {
  const { screen, store } = await open(t, { role: 'pending', device: 'Living room TV', code: '4821' });
  assert.equal(screen.titleEl.textContent, 'This device is waiting for approval');
  assert.equal(screen.box.hidden, false);
  store.set({ me: { role: 'blocked' } });
  assert.equal(screen.titleEl.textContent, 'This device has been blocked');
  assert.equal(screen.box.hidden, true);
});
