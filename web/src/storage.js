/** Remembered per-device choices. Every read and write is guarded, so blocked storage never breaks a screen. */

function defaultStore() {
  return globalThis.localStorage;
}

/** Reads a remembered value, or null. Even reading `localStorage` itself can throw when site data is blocked. */
export function recall(key, store) {
  try {
    const s = store === undefined ? defaultStore() : store;
    return s ? s.getItem(key) : null;
  } catch {
    return null;
  }
}

/** Remembers a value; null forgets it. Returns false when the browser refused. */
export function remember(key, value, store) {
  try {
    const s = store === undefined ? defaultStore() : store;
    if (!s) return false;
    if (value === null || value === undefined) s.removeItem(key);
    else s.setItem(key, String(value));
    return true;
  } catch {
    return false;
  }
}
