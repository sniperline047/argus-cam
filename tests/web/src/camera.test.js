import test from 'node:test';
import assert from 'node:assert/strict';
import { settle, same } from '../support/fake-dom.js';
import { createHub, camera } from '../support/fake-hub.js';
import { openScreen } from '../support/camera-screens.js';
import { markNoPicture, forgetPictures, SMALLER_LINE } from '../../../web/src/picture.js';

const household = () => [camera(1, 'Patio'), camera(2, 'Cabin'), camera(3, 'Garden')];
const watch = (id) => ({ name: 'camera', id, query: {} });

for (const mode of ['phone', 'tv']) {
  test(`the camera being watched is removed: a plain message and a way back, and its picture is let go (${mode})`, async (t) => {
    const hub = createHub({ cameras: household() });
    const { dom, screen, by, said, reload } = await openScreen(t, 'hc-screen-camera', { hub, route: watch('cam2'), mode, at: '#/camera/cam2' });
    await settle();
    assert.equal(screen.querySelectorAll('hc-camera-tile').length, 1);
    assert.equal(screen.querySelector('hc-camera-tile').data.camera.name, 'Cabin');

    hub.cameras.splice(1, 1);
    reload();
    assert.equal(screen.querySelectorAll('hc-camera-tile').length, 0, 'no tile is left asking for its picture');
    assert.deepEqual(said().filter((x) => /removed|list of cameras|See all/.test(x)), ['This camera has been removed', 'It is no longer in the list of cameras.', 'See all cameras']);
    const back = by('all-cameras');
    assert.equal(back.getAttribute('href'), '#/live');
    assert.equal(screen.querySelector('.back-link').getAttribute('href'), '#/live');

    back.focus();
    hub.cameras[0].state = 'offline';
    reload();
    reload();
    same(by('all-cameras'), back, 'later polls leave the message alone');
    same(dom.document.activeElement, back, 'so the way back keeps its focus');
    assert.equal(screen.handleKey({ key: 'ArrowDown' }, 'arrow'), false, 'and the keys are the page\'s again');
    assert.equal(screen.classList.contains('bars-hidden'), false);
  });
}

test('opening a camera that is not in the list says so at once', async (t) => {
  const hub = createHub({ cameras: household() });
  const gone = await openScreen(t, 'hc-screen-camera', { hub, route: watch('cam9'), at: '#/camera/cam9' });
  assert.ok(gone.said().includes('This camera has been removed'));
});

test('other cameras coming and going do not disturb the one being watched', async (t) => {
  const hub = createHub({ cameras: household() });
  const { screen, reload } = await openScreen(t, 'hc-screen-camera', { hub, route: watch('cam2'), at: '#/camera/cam2' });
  const tile = screen.querySelector('hc-camera-tile');
  hub.cameras.splice(0, 1);
  hub.cameras.push(camera(4, 'Garage'));
  reload();
  same(screen.querySelector('hc-camera-tile'), tile);
  assert.equal(tile.data.camera.id, 'cam2');
});

/** A stand-in for the player pool: hands out one made-up player per stream and notes what was asked for and freed. */
function fakePlayers(dom) {
  const made = new Map();
  const pool = {
    asked: [],
    freed: [],
    player: (stream) => made.get(stream),
    acquire(stream) {
      pool.asked.push(stream);
      if (!made.has(stream)) {
        const p = dom.document.createElement('div');
        p.dataset.stream = stream;
        p.status = 'connecting';
        p.video = { readyState: 0 };
        p.setSound = async () => true;
        p.restart = () => {};
        made.set(stream, p);
      }
      return made.get(stream);
    },
    release() {},
    drop(stream) {
      const p = made.get(stream);
      if (!p) return;
      pool.freed.push(stream);
      made.delete(stream);
      p.remove();
    },
    dropAll() {},
    has: (stream) => made.has(stream),
    size: () => made.size,
  };
  return pool;
}

function plays(p) {
  p.status = 'live';
  p.video.readyState = 4;
  p.dispatchEvent({ type: 'hc-status' });
}

/** What a real player does when the engine's answer shows this device cannot play the stream. */
function cannotPlay(p) {
  markNoPicture(p.dataset.stream);
  p.noPicture = true;
  p.status = 'idle';
  p.dispatchEvent({ type: 'hc-status' });
}

async function watching(t, { mode = 'phone', sharpRemembered = false, me = { role: 'viewer', local: false } } = {}) {
  forgetPictures();
  const hadStorage = 'localStorage' in globalThis;
  const before = globalThis.localStorage;
  const kept = new Map(sharpRemembered ? [['hc.sharp', '1']] : []);
  globalThis.localStorage = { getItem: (k) => (kept.has(k) ? kept.get(k) : null), setItem: (k, v) => kept.set(k, v), removeItem: (k) => kept.delete(k) };
  const { app } = await import('../../../web/src/context.js');
  const playersBefore = app.players;
  t.after(() => {
    forgetPictures();
    app.players = playersBefore;
    if (hadStorage) globalThis.localStorage = before;
    else delete globalThis.localStorage;
  });
  const hub = createHub({ cameras: household() });
  let pool;
  const opened = await openScreen(t, 'hc-screen-camera', { hub, route: watch('cam2'), mode, at: '#/camera/cam2', me, before: (dom) => {
    pool = fakePlayers(dom);
    app.players = pool;
  } });
  await settle();
  return { ...opened, pool, tile: opened.screen.querySelector('hc-camera-tile') };
}

test('asking for the sharp picture on a device that cannot play it keeps the smaller one and says so', async (t) => {
  const { pool, tile, by, said, shown, screen, dom } = await watching(t, { me: { role: 'admin', local: false } });
  const small = pool.player('cam2_sd');
  plays(small);
  await settle();
  assert.equal(tile.view, 'live');
  assert.equal(said().includes(SMALLER_LINE), false);

  by('quality').focus();
  by('quality').click();
  await settle();
  const sharp = pool.player('cam2_hd');
  assert.ok(sharp, 'the sharp picture was asked for');
  same(tile.player, small, 'the smaller picture keeps playing meanwhile');

  cannotPlay(sharp);
  await settle();
  same(tile.player, small, 'the smaller picture never left the tile');
  assert.equal(small.isConnected, true);
  assert.equal(tile.view, 'live');
  assert.deepEqual(pool.freed, ['cam2_hd'], 'the sharp picture is let go for good');
  assert.ok(said().includes(SMALLER_LINE));
  assert.equal(shown(by('quality')), false, 'a control that cannot work here is not offered');
  assert.notEqual(dom.document.activeElement, dom.document.body, 'the focus moved to a control that is still there');
  assert.equal(shown(dom.document.activeElement), true);

  const asked = pool.asked.length;
  screen.render();
  screen.render();
  await settle();
  assert.equal(pool.asked.filter((x) => x === 'cam2_hd').length, 1, 'and it is not asked for again');
  assert.equal(pool.asked.length >= asked, true);
});

test('a TV falls back to the smaller picture by itself and says so in its bar', async (t) => {
  const { pool, tile, said } = await watching(t, { mode: 'tv' });
  const small = pool.player('cam2_sd');
  plays(small);
  await settle();
  const sharp = pool.player('cam2_hd');
  assert.ok(sharp, 'a TV asks for the sharp picture on its own');

  cannotPlay(sharp);
  await settle();
  same(tile.player, small);
  assert.equal(tile.view, 'live');
  assert.ok(said().includes(SMALLER_LINE));
  assert.equal(pool.asked.filter((x) => x === 'cam2_hd').length, 1);
});

test('a device that remembered the sharp picture but cannot play it gets the smaller one', async (t) => {
  const { pool, tile, said } = await watching(t, { mode: 'wide', sharpRemembered: true });
  assert.deepEqual(pool.asked.slice(0, 1), ['cam2_hd'], 'the remembered choice is tried first');
  assert.equal(pool.player('cam2_sd'), undefined);

  cannotPlay(pool.player('cam2_hd'));
  await settle();
  const small = pool.player('cam2_sd');
  assert.ok(small, 'the smaller picture was asked for instead');
  same(tile.player, small);
  plays(small);
  await settle();
  assert.equal(tile.view, 'live');
  assert.ok(said().includes(SMALLER_LINE));
});

test('a camera whose pictures this device cannot play at all says so plainly, once', async (t) => {
  const { pool, tile, said, screen, by, shown } = await watching(t);
  cannotPlay(pool.player('cam2_sd'));
  await settle();
  assert.equal(tile.view, 'nopicture');
  assert.equal(tile.player, null);
  assert.ok(said().includes("This device cannot show this camera's picture"));
  assert.equal(said().includes(SMALLER_LINE), false, 'nothing is standing in');
  assert.equal(said().some((x) => /^(Live|Connecting…)$/.test(x)), false);

  by('quality').click();
  await settle();
  cannotPlay(pool.player('cam2_hd'));
  await settle();
  const asked = pool.asked.length;
  screen.render();
  await settle();
  assert.equal(pool.asked.length, asked, 'no stream is asked for again');
  assert.equal(shown(by('quality')), false);
  assert.equal(tile.view, 'nopicture');
});

test('away from home or offline, the fallback line is not shown', async (t) => {
  const { pool, said, hub, reload, screen } = await watching(t);
  plays(pool.player('cam2_sd'));
  markNoPicture('cam2_hd');
  screen.render();
  await settle();
  assert.ok(said().includes(SMALLER_LINE));
  hub.cameras[1].state = 'offline';
  reload();
  await settle();
  assert.equal(said().includes(SMALLER_LINE), false);
});
