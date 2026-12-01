/** Shared objects every screen uses: the store, the API client, navigation and the player pool once it is loaded. */

import { createApi } from './api.js';
import { createStore, initialState, saverFor } from './store.js';
import { build } from './router.js';

export const api = createApi((url, init) => fetch(url, init));
export const store = createStore(initialState());

/** Filled in by app.js. */
export const app = {
  players: null,
  refresh: async () => {},
  back: () => {},
  failed: () => {},
};

/**
 * The one path for every call that changes something. Failures are handled in one place (app.failed): a lost
 * connection raises the banner, a refusal re-reads who this device is, and a toast says what did not happen.
 * Resolves {ok, value} or {ok: false, error}; screens never catch these themselves.
 */
export async function mutate(run, doing) {
  try {
    return { ok: true, value: await run() };
  } catch (error) {
    app.failed(error, doing);
    return { ok: false, error };
  }
}

/** Saves a settings change through the shared optimistic saver; `doing` reads like "turn on motion alerts". */
export function saveSettings(change, doing) {
  return saverFor(store).save(change, (c) => api.saveSettings(c), (e) => app.failed(e, doing));
}

/** Opens a route, adding a history entry unless `replace` is set. */
export function navigate(route, { replace = false } = {}) {
  const hash = build(route);
  if (location.hash === hash) return;
  const depth = (history.state && history.state.depth) || 0;
  if (replace) history.replaceState({ depth }, '', hash);
  else history.pushState({ depth: depth + 1 }, '', hash);
  window.dispatchEvent(new Event('hc-route'));
}

/** Whether the device is an admin. */
export function isAdmin() {
  const me = store.get().me;
  return !!me && me.role === 'admin';
}
