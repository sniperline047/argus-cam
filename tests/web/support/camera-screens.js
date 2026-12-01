/** Opens one of the page's screens on the stand-in document, in front of the made-up hub, for the camera tests. */

import { installDom, installNavigation, settle } from './fake-dom.js';
import { createHub } from './fake-hub.js';

export const START = 1_800_000_000_000;

const SCREENS = ['live', 'camera', 'settings', 'settings-forms', 'camera-setup', 'recordings'];

/**
 * Puts a screen (`tag`, with its `route`) on the page for a device (`me`) in front of a hub. Returns the screen, the
 * hub, what was read again (`refreshed`), and helpers: `by(key)` finds a control by its focus key, `type(input,
 * text)` types, `shown(el)` says whether an element is on screen, `wait(ms)` lets time pass, `reload()` is what the
 * next poll does. `before(dom)` runs once the stand-in document exists and before the screen is made. A question
 * another test left open is closed first, so it cannot take the focus later.
 */
export async function openScreen(t, tag, { hub = createHub(), me = { role: 'admin', local: true }, route = { name: tag, query: {} }, mode = 'phone', at = '#/settings/cameras', before } = {}) {
  const dom = installDom();
  if (before) before(dom);
  const nav = installNavigation(at);
  const missing = ['ResizeObserver', 'requestAnimationFrame'].filter((k) => !(k in globalThis));
  if (missing.includes('ResizeObserver')) globalThis.ResizeObserver = class { observe() {} disconnect() {} };
  if (missing.includes('requestAnimationFrame')) globalThis.requestAnimationFrame = () => 0;
  const { cancelDialog } = await import('../../../web/src/components/feedback.js');
  cancelDialog();
  t.mock.timers.enable({ apis: ['Date', 'setTimeout', 'setInterval'], now: START });
  const fetchBefore = globalThis.fetch;
  globalThis.fetch = (url, init) => hub.fetch(url, init);
  const { store, app } = await import('../../../web/src/context.js');
  const { camerasPatch, initialState } = await import('../../../web/src/store.js');
  for (const name of SCREENS) await import(`../../../web/src/screens/${name}.js`);
  const refreshBefore = app.refresh;
  const refreshed = [];
  const reload = () => store.set(camerasPatch(store.get(), hub.list()));
  app.refresh = async (what) => {
    refreshed.push(what || 'everything');
    reload();
  };
  dom.document.documentElement.dataset.mode = mode;
  store.set({ ...initialState(), me, meLoaded: true, mode, settings: { recording: { mode: 'off' }, cameras: {} }, settingsLoaded: true, eventsLoaded: true, devices: [] });
  reload();
  const screen = dom.document.createElement(tag);
  screen.route = route;
  t.after(() => {
    cancelDialog();
    screen.remove();
    app.refresh = refreshBefore;
    globalThis.fetch = fetchBefore;
    nav.restore();
    dom.restore();
    for (const k of missing) delete globalThis[k];
  });
  dom.screen.append(screen);
  await settle();
  const shown = (el) => !!el && el.isConnected && !el.closest('[hidden]');
  return {
    dom,
    nav,
    hub,
    screen,
    store,
    app,
    refreshed,
    reload,
    shown,
    by: (key) => screen.querySelector(`[data-focus-key="${key}"]`),
    type(input, text) {
      input.value = text;
      input.dispatchEvent({ type: 'input' });
    },
    wait: (ms) => t.mock.timers.tick(ms),
    said: () => screen.descendants().filter((el) => shown(el) && !el.children.length && el.textContent).map((el) => el.textContent),
  };
}
