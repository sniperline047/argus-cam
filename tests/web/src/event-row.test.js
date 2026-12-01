import test from 'node:test';
import assert from 'node:assert/strict';
import { settle } from '../support/fake-dom.js';
import { createHub, camera } from '../support/fake-hub.js';
import { openScreen, START } from '../support/camera-screens.js';

const at = (minutesAgo) => new Date(START - minutesAgo * 60_000).toISOString();
const rows = (screen) => screen.latestRows.querySelectorAll('.event-row');
const words = (row) => [row.querySelector('.event-title').textContent, row.querySelector('.event-sub').textContent];

test('events of kinds the page does not know, as an earlier version recorded them, show as plain rows that lead nowhere', async (t) => {
  const hub = createHub({ cameras: [camera(1, 'Patio')] });
  const { screen } = await openScreen(t, 'hc-screen-live', { hub, at: '#/live', mode: 'wide' });
  const { store } = await import('../../../web/src/context.js');
  store.set({ events: [
    { id: 4, kind: 'router_up', router: 'router1', time: at(1), recorded: false },
    { id: 3, kind: 'router_down', router: 'router1', time: at(2), recorded: false },
    { id: 2, kind: 'offline', camera: 'cam1', time: at(3), recorded: false },
  ] });
  await settle();

  assert.equal(screen.latest.hidden, false);
  const [up, down, offline] = rows(screen);
  assert.equal(rows(screen).length, 3, 'every event has its row');
  for (const [row, kind] of [[up, 'router_up'], [down, 'router_down']]) {
    const [title, sub] = words(row);
    assert.equal(title, 'Argus', kind);
    assert.doesNotMatch(`${title} ${sub}`, /undefined|null|NaN|router|Wi-Fi|_/i, kind);
    assert.ok(sub.length > 0, `${kind} says when it happened`);
    assert.equal(row.dataset.kind, kind);
    assert.equal(row.dataset.glyph, 'bell', `${kind} gets the general picture`);
    assert.equal(row.hasAttribute('href'), false, `${kind} leads nowhere`);
    assert.equal(row.classList.contains('event-static'), true, kind);
  }
  assert.equal(words(offline)[0], 'Patio');
  assert.match(words(offline)[1], /^Offline · /);
  assert.equal(offline.getAttribute('href'), '#/camera/cam1');
  assert.equal(offline.dataset.glyph, 'cameraOff');
});

test('a row keeps its node and changes its picture when its event changes kind', async (t) => {
  await openScreen(t, 'hc-screen-live', { hub: createHub({ cameras: [camera(1, 'Patio')] }), at: '#/live' });
  const { eventRow } = await import('../../../web/src/components/event-row.js');
  const row = eventRow();
  const time = at(5);
  row.update({ event: { id: 9, kind: 'motion', camera: 'cam1', time, recorded: true }, words: { title: 'Patio', sub: 'Motion' }, target: { name: 'recordings', query: { camera: 'cam1' } } });
  assert.equal(row.dataset.glyph, 'play');
  assert.equal(row.getAttribute('data-focus-key'), 'event-9');
  assert.ok(row.getAttribute('href').startsWith('#/recordings'));
  row.update({ event: { id: 9, kind: 'motion', camera: 'cam1', time, recorded: true }, words: { title: 'Patio', sub: 'Motion' }, target: { name: 'recordings', query: { camera: 'cam1' } }, selected: true });
  assert.equal(row.querySelector('.event-sub').textContent, 'Playing now');
  assert.equal(row.getAttribute('aria-current'), 'true');
  row.update({ event: { id: 9, kind: 'disk_low', time }, words: { title: 'Storage', sub: 'Recording stopped' }, target: null, focusKey: 'latest-9' });
  assert.equal(row.dataset.glyph, 'storage');
  assert.equal(row.getAttribute('data-focus-key'), 'latest-9');
  assert.equal(row.hasAttribute('href'), false);
  assert.equal(row.getAttribute('tabindex'), '0');
});
