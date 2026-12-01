/** Hash routes: parsing, building, parents and which tab a route belongs to. Pure. */

/** Every screen the page knows, with its tab and the role it needs. */
export const SCREENS = {
  live: { tab: 'live', role: 'viewer' },
  camera: { tab: 'live', role: 'viewer', parent: 'live' },
  activity: { tab: 'activity', role: 'viewer' },
  recordings: { tab: 'recordings', role: 'viewer' },
  settings: { tab: 'settings', role: 'viewer' },
  devices: { tab: 'settings', role: 'admin', parent: 'settings' },
  alerts: { tab: 'settings', role: 'admin', parent: 'settings' },
  storage: { tab: 'settings', role: 'admin', parent: 'settings' },
  cameras: { tab: 'settings', role: 'admin', parent: 'settings' },
  'camera-add': { tab: 'settings', role: 'admin', parent: 'cameras' },
  'camera-settings': { tab: 'settings', role: 'admin', parent: 'cameras' },
  'camera-address': { tab: 'settings', role: 'admin', parent: 'camera-settings', parentKeepsId: true },
  server: { tab: 'settings', role: 'admin', parent: 'settings' },
  waiting: { tab: null, role: 'pending' },
};

const PATHS = [
  [/^live$/, () => ({ name: 'live' })],
  [/^camera\/([A-Za-z0-9_-]+)$/, (m) => ({ name: 'camera', id: m[1] })],
  [/^activity$/, () => ({ name: 'activity' })],
  [/^recordings$/, () => ({ name: 'recordings' })],
  [/^settings$/, () => ({ name: 'settings' })],
  [/^settings\/devices$/, () => ({ name: 'devices' })],
  [/^settings\/alerts$/, () => ({ name: 'alerts' })],
  [/^settings\/storage$/, () => ({ name: 'storage' })],
  [/^settings\/cameras$/, () => ({ name: 'cameras' })],
  [/^settings\/cameras\/add$/, () => ({ name: 'camera-add' })],
  [/^settings\/cameras\/([A-Za-z0-9_-]+)$/, (m) => ({ name: 'camera-settings', id: m[1] })],
  [/^settings\/cameras\/([A-Za-z0-9_-]+)\/address$/, (m) => ({ name: 'camera-address', id: m[1] })],
  [/^settings\/server$/, () => ({ name: 'server' })],
  [/^waiting$/, () => ({ name: 'waiting' })],
];

/** Parses "#/camera/cam1?x=1" into {name, id?, query}. Unknown hashes become the Live screen. */
export function parse(hash) {
  const raw = String(hash || '').replace(/^#\/?/, '');
  const [path, qs = ''] = raw.split('?');
  const query = {};
  for (const [k, v] of new URLSearchParams(qs)) query[k] = v;
  for (const [re, make] of PATHS) {
    const m = re.exec(path);
    if (m) return { ...make(m), query };
  }
  return { name: 'live', query: {} };
}

/** Builds the hash for a route; empty query values are left out, and a bad id leads to Live. */
export function build(route) {
  const name = route.name;
  const idOk = typeof route.id === 'string' && /^[A-Za-z0-9_-]+$/.test(route.id);
  let path;
  if (name === 'camera') path = idOk ? `camera/${route.id}` : 'live';
  else if (name === 'camera-settings') path = idOk ? `settings/cameras/${route.id}` : 'live';
  else if (name === 'camera-address') path = idOk ? `settings/cameras/${route.id}/address` : 'live';
  else if (name === 'camera-add') path = 'settings/cameras/add';
  else if (['devices', 'alerts', 'storage', 'cameras', 'server'].includes(name)) path = `settings/${name}`;
  else path = SCREENS[name] ? name : 'live';
  const q = new URLSearchParams();
  for (const [k, v] of Object.entries(route.query || {})) {
    if (v !== undefined && v !== null && v !== '') q.set(k, String(v));
  }
  const qs = q.toString();
  return `#/${path}${qs ? `?${qs}` : ''}`;
}

/**
 * The route Back leads to when there is no earlier page in this tab's history, or null at a top-level tab. A screen
 * about one camera's address goes back to that camera's settings.
 */
export function parent(route) {
  const info = SCREENS[route.name];
  if (!info || !info.parent) return null;
  if (info.parentKeepsId) return { name: info.parent, id: route.id, query: {} };
  return { name: info.parent, query: {} };
}

/** The tab a route is shown under ("live", "activity", "recordings", "settings"), or null. */
export function tabOf(route) {
  return SCREENS[route.name] ? SCREENS[route.name].tab : null;
}

const RANK = { blocked: 0, pending: 1, viewer: 2, admin: 3 };

/** Whether a role may open a route. Pending devices may only see the waiting screen. */
export function allowed(route, role) {
  const info = SCREENS[route.name];
  if (!info) return false;
  if (role === 'pending' || role === 'blocked' || !RANK[role]) return route.name === 'waiting';
  if (route.name === 'waiting') return false;
  return RANK[role] >= RANK[info.role];
}

/** The route a role actually lands on: the asked route if allowed, otherwise the nearest one it may see. */
export function resolve(route, role) {
  if (allowed(route, role)) return route;
  if (role !== 'viewer' && role !== 'admin') return { name: 'waiting', query: {} };
  if (tabOf(route) === 'settings') return { name: 'settings', query: {} };
  return { name: 'live', query: {} };
}

/** The tabs in the navigation; the same four for everyone who may watch. */
export function tabsFor(role) {
  if (role !== 'viewer' && role !== 'admin') return [];
  return ['live', 'activity', 'recordings', 'settings'];
}

/**
 * The tabs in the navigation for a layout. On the TV a viewer has no Settings (there is nothing there to do with a
 * remote); an admin keeps it, so devices can be approved and settings changed from the sofa.
 */
export function railTabs(role, mode) {
  const tabs = tabsFor(role);
  return mode === 'tv' && role !== 'admin' ? tabs.filter((t) => t !== 'settings') : tabs;
}
