import test from 'node:test';
import assert from 'node:assert/strict';
import { installDom } from '../support/fake-dom.js';

async function rail(t) {
  const dom = installDom();
  t.after(() => dom.restore());
  await import('../../../web/src/components/nav.js');
  const nav = dom.document.createElement('hc-nav');
  dom.document.getElementById('app').append(nav);
  const shown = () => Object.entries(nav.links).filter(([, a]) => !a.hidden).map(([key]) => key);
  return { nav, shown, settings: () => nav.links.settings };
}

test('on a TV an admin has Settings in the rail; a viewer does not', async (t) => {
  const { nav, shown } = await rail(t);
  nav.update({ role: 'admin', mode: 'tv', tab: 'live', waiting: 0 });
  assert.deepEqual(shown(), ['live', 'activity', 'recordings', 'settings']);
  nav.update({ role: 'viewer', mode: 'tv', tab: 'live', waiting: 0 });
  assert.deepEqual(shown(), ['live', 'activity', 'recordings']);
  nav.update({ role: 'viewer', mode: 'phone', tab: 'live', waiting: 0 });
  assert.deepEqual(shown(), ['live', 'activity', 'recordings', 'settings']);
});

test('devices waiting show on the Settings entry as a number and in words', async (t) => {
  const { nav, settings } = await rail(t);
  nav.update({ role: 'admin', mode: 'tv', tab: 'live', waiting: 2 });
  const s = settings();
  assert.equal(s.hidden, false);
  assert.equal(s.badge.textContent, '2');
  assert.equal(s.badge.classList.contains('nav-badge-empty'), false);
  assert.equal(s.note.textContent, '2 waiting');
  assert.equal(s.note.hidden, false);
  assert.equal(s.getAttribute('aria-label'), 'Settings, 2 waiting for approval');
  assert.equal(s.getAttribute('href'), '#/settings');

  nav.update({ role: 'admin', mode: 'tv', tab: 'settings', waiting: 0 });
  assert.equal(s.badge.classList.contains('nav-badge-empty'), true);
  assert.equal(s.note.hidden, true);
  assert.equal(s.note.textContent, '');
  assert.equal(s.getAttribute('aria-label'), null);
  assert.equal(s.getAttribute('aria-current'), 'page');
});
