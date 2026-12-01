/** The page's state and the pure rules that change it. Screens read from the store and re-render when it changes. */

import { cameraName, formatTime, formatDuration, dayKey, now } from './format.js';

/**
 * A tiny observable store. `set` merges a patch and tells subscribers; unchanged values do not notify, and a subscriber
 * removed while others are being told (a screen that just closed) is not called.
 */
export function createStore(initial) {
  let state = { ...initial };
  const subs = new Set();
  return {
    get: () => state,
    set(patch) {
      let changed = false;
      for (const k of Object.keys(patch)) {
        if (state[k] !== patch[k]) {
          changed = true;
          break;
        }
      }
      if (!changed) return;
      state = { ...state, ...patch };
      for (const fn of [...subs]) if (subs.has(fn)) fn(state);
    },
    subscribe(fn) {
      subs.add(fn);
      return () => subs.delete(fn);
    },
  };
}

/** The state the page starts with. */
export function initialState() {
  return {
    me: null,
    meLoaded: false,
    cameras: [],
    camerasLoaded: false,
    justAdded: null,
    atHome: true,
    ptzEnabled: false,
    reachable: true,
    events: [],
    eventsLoaded: false,
    newEvents: [],
    holdEvents: false,
    settings: null,
    senders: [],
    settingsLoaded: false,
    system: null,
    devices: null,
    recStatus: null,
    mode: 'phone',
    pending: {},
  };
}

/** Same data, same string: used to skip notifying when a poll brings nothing new. */
export function sameData(a, b) {
  return JSON.stringify(a) === JSON.stringify(b);
}

/** Folds a /api/cameras answer into a patch for the store. */
export function camerasPatch(state, data) {
  const cameras = (data.cameras || []).map((c) => ({ ...c, name: cameraName(c.name) }));
  const patch = { camerasLoaded: true, reachable: true, atHome: data.atHome !== false, ptzEnabled: !!data.ptzEnabled };
  if (!sameData(cameras, state.cameras)) patch.cameras = cameras;
  return patch;
}

/** The camera list with one camera replaced by a fresh answer for it (from "Check again"), names cut as usual. */
export function mergeCamera(cameras, fresh) {
  if (!fresh || !fresh.id) return cameras;
  return cameras.map((c) => (c.id === fresh.id ? { ...c, ...fresh, name: cameraName(fresh.name ?? c.name) } : c));
}

/** The camera list with one camera added, or replaced when its id is already there (a camera just saved or changed). */
export function withCamera(cameras, fresh) {
  if (!fresh || !fresh.id) return cameras;
  const entry = { ...fresh, name: cameraName(fresh.name) };
  if (!cameras.some((c) => c.id === fresh.id)) return [...cameras, entry];
  return cameras.map((c) => (c.id === fresh.id ? { ...c, ...entry } : c));
}

/** The camera list without one camera (just removed). */
export function withoutCamera(cameras, id) {
  return cameras.filter((c) => c.id !== id);
}

/**
 * Whether an event's camera is no longer in the list. Camera ids are never used again, so an id the list does not
 * have belongs to a camera that was removed. `listKnown` says the list has been read from Argus; when it is not
 * given, an empty list decides nothing (it may not have loaded yet).
 */
export function cameraRemoved(cameras, id, listKnown) {
  if (!id || !Array.isArray(cameras)) return false;
  const known = listKnown === undefined ? cameras.length > 0 : !!listKnown;
  return known && !cameras.some((c) => c.id === id);
}

/**
 * What each screen says while Argus is away from the home network: {title, detail}. The title is the same
 * everywhere; the detail says what that screen cannot do meanwhile and what still works. "system" is shown without
 * the title, so its detail is a whole sentence; "recordings-empty" (nothing stored) has no detail, because the
 * screen's own message says what is true about recording.
 */
export function awayWords(screen = 'live') {
  const title = 'Argus is away from the home network';
  switch (screen) {
    case 'camera': return { title, detail: "It can't see this camera right now. The picture comes back by itself when Argus is home again." };
    case 'recordings': return { title, detail: 'Nothing new is being recorded. You can still watch what was recorded before.' };
    case 'activity': return { title, detail: "Nothing new from the cameras will show here until it's home again." };
    case 'recordings-empty': return { title, detail: '' };
    case 'system': return { title, detail: "Argus can't see the cameras or record until it's back on the home network." };
    case 'check': return { title, detail: "It can't check the camera right now." };
    default: return { title, detail: "It can't see the cameras right now. Live pictures come back by themselves when it's home again." };
  }
}

/**
 * What Troubleshoot says after "Check again": empty when the camera is back, when it was checked while it is still
 * offline, and that no check is possible while Argus is away from the home network.
 */
export function checkResultWords(camera, at = now()) {
  if (camera && camera.state === 'away') {
    const w = awayWords('check');
    return `${w.title}. ${w.detail}`;
  }
  if (!camera || camera.state !== 'offline') return '';
  return `Still offline. Checked at ${formatTime(at)}.`;
}

/**
 * The quiet header line. Only two states exist for people: live and offline. Any offline camera makes the line say
 * how many are offline ("1 camera offline"); otherwise it counts the live cameras ("3 cameras live", "Camera live").
 * A camera counts as live when the server says so or its tile shows a picture (`showing`, a set of ids). While
 * nothing is decided yet (the server is starting) the line is empty, and so it is while Argus can't be reached
 * (`reachable` false: the banner says so, and the last count may no longer be true) and while Argus is away from
 * the home network (`atHome` false, or cameras reported "away": no camera is counted as live or offline). Returns
 * {text, kind: "ok" | "warning" | "none", offline: [ids]}.
 */
export function statusLine(cameras, showing = null, { reachable = true, atHome = true } = {}) {
  if (!reachable || !atHome || cameras.some((c) => c.state === 'away')) return { text: '', kind: 'none', offline: [] };
  const total = cameras.length;
  if (!total) return { text: 'No cameras yet', kind: 'none', offline: [] };
  const offline = cameras.filter((c) => c.state === 'offline').map((c) => c.id);
  if (offline.length) {
    const text = total === 1 ? 'Camera offline' : `${offline.length} ${offline.length === 1 ? 'camera' : 'cameras'} offline`;
    return { text, kind: 'warning', offline };
  }
  const live = cameras.filter((c) => c.state === 'live' || (showing && showing.has(c.id))).length;
  if (!live) return { text: '', kind: 'none', offline };
  return { text: total === 1 ? 'Camera live' : `${live} ${live === 1 ? 'camera' : 'cameras'} live`, kind: 'ok', offline };
}

/**
 * The routers that look down: either the latest router event says so, or two or more cameras behind it are all offline.
 * Returns [{id, name, cameras: [ids]}] in camera order.
 */
export function routerProblems(cameras, events = []) {
  const groups = new Map();
  for (const c of cameras) {
    if (!c.router) continue;
    const g = groups.get(c.router.id) || { id: c.router.id, name: c.router.name || 'router', cams: [] };
    g.cams.push(c);
    groups.set(c.router.id, g);
  }
  const latest = new Map();
  for (const e of events) {
    if ((e.kind === 'router_down' || e.kind === 'router_up') && e.router && !latest.has(e.router)) latest.set(e.router, e.kind);
  }
  const out = [];
  for (const g of groups.values()) {
    const allOff = g.cams.every((c) => c.state === 'offline');
    const said = latest.get(g.id);
    const down = allOff && (said === 'router_down' || (said !== 'router_up' && g.cams.length >= 2));
    if (down) out.push({ id: g.id, name: g.name, cameras: g.cams.map((c) => c.id) });
  }
  return out;
}

/**
 * Merges a fresh event page into what is shown. While `hold` is set (a row in the list has focus), the shown list stays
 * as it is and newer events wait in `newEvents`, so nothing moves under the focused row.
 */
export function mergeEvents(shown, incoming, hold) {
  if (!hold || !shown.length) return { events: incoming, newEvents: [] };
  const top = shown.reduce((m, e) => Math.max(m, e.id), -Infinity);
  return { events: shown, newEvents: incoming.filter((e) => e.id > top) };
}

/** "1 new event" / "3 new events". */
export function newEventsLabel(n) {
  return n === 1 ? '1 new event' : `${n} new events`;
}

/** The kinds each Activity filter shows. */
export const FILTERS = {
  all: null,
  motion: ['motion'],
  offline: ['offline', 'online', 'router_down', 'router_up'],
};

/** The events a filter keeps. */
export function filterEvents(events, filter) {
  const kinds = FILTERS[filter];
  return kinds ? events.filter((e) => kinds.includes(e.kind)) : events;
}

/**
 * What an empty Activity list says: nothing at all yet; or, when events exist but none match the chosen filter, the
 * filter's own words. `offerAll` says whether to offer "Show everything".
 */
export function activityEmpty(allEvents, filter) {
  if (!allEvents || !allEvents.length) return { text: 'Nothing has happened yet', offerAll: false };
  if (filter === 'motion') return { text: 'No motion yet', offerAll: true };
  if (filter === 'offline') return { text: 'No camera has gone offline', offerAll: true };
  return { text: 'Nothing has happened yet', offerAll: false };
}

/** Groups newest-first events by local day: [{day, events}]. */
export function groupByDay(events) {
  const out = [];
  for (const e of events) {
    const day = dayKey(e.time);
    if (!out.length || out[out.length - 1].day !== day) out.push({ day, events: [] });
    out[out.length - 1].events.push(e);
  }
  return out;
}

/** How long the camera was offline before an "online" event, found from the older events in the list (newest first). */
export function offlineLength(events, online) {
  const i = events.indexOf(online);
  for (let j = i + 1; j < events.length; j++) {
    const e = events[j];
    if (e.camera !== online.camera) continue;
    if (e.kind === 'offline') return new Date(online.time) - new Date(e.time);
    if (e.kind === 'online') return null;
  }
  return null;
}

/** The name a camera no longer in the list had, from the event itself or from another event about it in the list. */
export function goneName(event, events = []) {
  if (!event.camera) return '';
  if (event.cameraName) return cameraName(event.cameraName);
  const named = events.find((e) => e.camera === event.camera && e.cameraName);
  return named ? cameraName(named.cameraName) : '';
}

/**
 * The title and subtitle of an Activity row, in the agreed wording. `listKnown` (the camera list has been read) lets
 * a row say "Removed camera" even when no camera is left.
 */
export function eventWords(event, cameras, events = [], listKnown) {
  const cam = cameras.find((c) => c.id === event.camera);
  const gone = cam ? '' : goneName(event, events);
  const removed = !cam && cameraRemoved(cameras, event.camera, listKnown);
  const camName = cam ? cam.name : removed ? (gone ? `${gone} (removed)` : 'Removed camera') : gone || (event.camera ? 'Camera' : '');
  const routerName = (cameras.find((c) => c.router && c.router.id === event.router) || {}).router?.name || 'Router';
  const t = formatTime(event.time);
  switch (event.kind) {
    case 'motion':
      return { title: camName || 'Motion', sub: event.recorded === true ? `Motion · ${t}` : `Motion · ${t} · No recording` };
    case 'offline':
      return { title: camName || 'A camera', sub: `Offline · ${t}` };
    case 'online': {
      const ms = offlineLength(events, event);
      return { title: camName || 'A camera', sub: ms === null ? `Back online · ${t}` : `Back online · ${t} · Offline for ${formatDuration(ms)}` };
    }
    case 'router_down':
      return { title: routerName, sub: `Wi-Fi down · ${t}` };
    case 'router_up':
      return { title: routerName, sub: `Wi-Fi back · ${t}` };
    case 'disk_low':
      return { title: 'Storage', sub: `Recording stopped: disk full · ${t}` };
    case 'disk_ok':
      return { title: 'Storage', sub: `Recording can continue · ${t}` };
    case 'recording_problem':
      return { title: camName || 'Recording', sub: `Not recording · ${t}` };
    case 'recording_ok':
      return { title: camName || 'Recording', sub: `Recording again · ${t}` };
    case 'camera_added':
      return { title: camName || 'Camera', sub: `Added · ${t}` };
    case 'camera_changed':
      return { title: camName || 'Camera', sub: `Address changed · ${t}` };
    case 'camera_removed':
      return { title: cam ? cam.name : gone || 'Camera', sub: `Removed · ${t}` };
    default:
      return { title: camName || 'Argus', sub: t };
  }
}

/**
 * Where an Activity row leads: a recorded motion opens Recordings at that moment; any other motion, offline or
 * back-online row opens that camera. A row about a camera that has been removed (`cameras` no longer lists it)
 * leads nowhere: its picture and its recordings are gone.
 */
export function eventTarget(event, cameras = null, listKnown) {
  if (!event.camera || !['motion', 'offline', 'online'].includes(event.kind)) return null;
  if (cameraRemoved(cameras, event.camera, listKnown)) return null;
  if (event.kind === 'motion' && event.recorded === true) return { name: 'recordings', query: { camera: event.camera, day: dayKey(event.time), t: event.time } };
  return { name: 'camera', id: event.camera, query: {} };
}

/** Whether an event's row offers a recording to watch (a motion row only when the server says it was recorded). */
export function eventHasRecording(event) {
  return event.kind === 'motion' && event.recorded === true;
}

/** Whether the settings say a camera should be recording right now (recording is on and that camera is switched on). */
export function shouldRecord(settings, id) {
  if (!settings || !settings.recording || settings.recording.mode === 'off' || !settings.recording.mode) return false;
  return !!(settings.cameras && settings.cameras[id] && settings.cameras[id].recording);
}

/** Splits devices into waiting, allowed and blocked, keeping the server's order. */
export function groupDevices(devices) {
  const out = { waiting: [], allowed: [], blocked: [] };
  for (const d of devices || []) {
    if (d.role === 'pending') out.waiting.push(d);
    else if (d.role === 'blocked') out.blocked.push(d);
    else out.allowed.push(d);
  }
  return out;
}

/**
 * Whether a device row is this device: by id once /api/me gives one; until then by name, and only when exactly one
 * device has that name.
 */
export function isSelf(d, me, devices) {
  if (!me || me.local) return false;
  if (me.id) return d.id === me.id;
  if (!me.device || d.name !== me.device) return false;
  return (devices || []).filter((x) => x.name === me.device).length === 1;
}

/** How many devices wait for approval; only admins ever see the number. */
export function waitingCount(state) {
  if (!state.me || state.me.role !== 'admin' || !state.devices) return 0;
  return state.devices.filter((d) => d.role === 'pending').length;
}

/** Deep-merges a settings change (same shape as PUT /api/settings) into settings, returning a new object. */
export function applySettings(settings, change) {
  const out = { ...settings };
  for (const [k, v] of Object.entries(change)) {
    if (k === 'cameras') {
      out.cameras = { ...(settings.cameras || {}) };
      for (const [id, sw] of Object.entries(v)) out.cameras[id] = { ...(out.cameras[id] || {}), ...sw };
    } else if (v && typeof v === 'object' && !Array.isArray(v)) {
      out[k] = { ...(settings[k] || {}), ...v };
    } else {
      out[k] = v;
    }
  }
  return out;
}

/** The change that sets one camera field; the server replaces a camera's entry, so all its current fields are sent. */
export function cameraSwitchChange(settings, id, key, value) {
  const cur = (settings && settings.cameras && settings.cameras[id]) || {};
  const entry = { ...cur, motionAlerts: !!cur.motionAlerts, recording: !!cur.recording };
  entry[key] = value;
  return { cameras: { [id]: entry } };
}

/** Every leaf of a change as [path, value], for example ["problems.routerDown", false]. */
export function leaves(change, prefix = '') {
  const out = [];
  for (const [k, v] of Object.entries(change || {})) {
    const path = prefix ? `${prefix}.${k}` : k;
    if (v && typeof v === 'object' && !Array.isArray(v)) out.push(...leaves(v, path));
    else out.push([path, v]);
  }
  return out;
}

/** The value at a dotted path, or undefined. */
export function getPath(obj, path) {
  let cur = obj;
  for (const k of path.split('.')) {
    if (cur === null || typeof cur !== 'object' || !Object.hasOwn(cur, k)) return undefined;
    cur = cur[k];
  }
  return cur;
}

/** A copy of obj with the value at a dotted path set (or removed when value is undefined). */
export function setPath(obj, path, value) {
  const [k, ...rest] = path.split('.');
  const base = obj && typeof obj === 'object' ? obj : {};
  const out = { ...base };
  if (!rest.length) {
    if (value === undefined) delete out[k];
    else out[k] = value;
  } else {
    out[k] = setPath(base[k], rest.join('.'), value);
  }
  return out;
}

/**
 * Saves settings changes so they show at once. Each setting (each leaf path) remembers which request last changed
 * it; an answer or a rollback only touches the settings for which that request is still the latest, so two quick
 * changes never undo each other. A refused change goes back to the last value the server confirmed.
 */
export function createSettingsSaver(store) {
  let seq = 0;
  const latest = new Map();
  let confirmed = null;

  function overlayPending(settings) {
    let out = settings;
    const shown = store.get().settings;
    for (const path of latest.keys()) out = setPath(out, path, getPath(shown, path));
    return out;
  }

  return {
    /** Settings that came from the server outside a save (a fresh load); pending changes stay shown. */
    incoming(settings) {
      confirmed = settings;
      return latest.size ? overlayPending(settings) : settings;
    },
    /** Whether any setting under a path prefix is waiting for the server. */
    isPending(prefix) {
      for (const path of latest.keys()) if (path === prefix || path.startsWith(`${prefix}.`)) return true;
      return false;
    },
    async save(change, send, onError) {
      const id = ++seq;
      const before = store.get().settings;
      if (!latest.size || confirmed === null) confirmed = before;
      const paths = leaves(change).map(([p]) => p);
      for (const p of paths) latest.set(p, id);
      store.set({ settings: applySettings(before, change) });
      const mine = () => paths.filter((p) => latest.get(p) === id);
      try {
        const res = await send(change);
        const owned = mine();
        for (const p of owned) latest.delete(p);
        if (res && res.settings && id === seq) {
          confirmed = res.settings;
          const patch = { settings: overlayPending(res.settings) };
          if (res.senders) patch.senders = res.senders;
          store.set(patch);
        } else if (res && res.settings) {
          let next = store.get().settings;
          for (const p of paths) confirmed = setPath(confirmed, p, getPath(res.settings, p));
          for (const p of owned) next = setPath(next, p, getPath(res.settings, p));
          store.set({ settings: next });
        } else if (confirmed) {
          for (const p of owned) confirmed = setPath(confirmed, p, getPath(store.get().settings, p));
        }
        return true;
      } catch (e) {
        const owned = mine();
        for (const p of owned) latest.delete(p);
        if (owned.length === paths.length && !latest.size && confirmed === before) {
          store.set({ settings: before });
        } else {
          let next = store.get().settings;
          for (const p of owned) next = setPath(next, p, getPath(confirmed, p));
          store.set({ settings: next });
        }
        onError(e);
        return false;
      }
    },
  };
}

const savers = new WeakMap();

/** The settings saver that belongs to a store. */
export function saverFor(store) {
  let s = savers.get(store);
  if (!s) {
    s = createSettingsSaver(store);
    savers.set(store, s);
  }
  return s;
}

/**
 * Shows a settings change at once, then sends it. If the server refuses, the settings it changed go back and `onError`
 * is called with the error. Resolves true when the server accepted.
 */
export function optimisticSettings(store, change, send, onError) {
  return saverFor(store).save(change, send, onError);
}

/** Whether some alert is switched on but the only place alerts go is the server's own log, where nobody sees them. */
export function alertsGoNowhere(settings) {
  if (!settings) return false;
  const anyOn = Object.values(settings.cameras || {}).some((c) => c && c.motionAlerts) || !!(settings.problems && settings.problems.cameraOffline);
  const sender = settings.alertSender || 'log';
  return anyOn && sender === 'log';
}

/** "Motion on 2 cameras · Offline alerts on" for the Settings list. */
export function alertsSummary(settings, cameras) {
  if (!settings) return '';
  const on = cameras.filter((c) => settings.cameras?.[c.id]?.motionAlerts).length;
  const motion = on === 0 ? 'Motion alerts off' : on === 1 ? 'Motion on 1 camera' : `Motion on ${on} cameras`;
  const problems = settings.problems?.cameraOffline ? 'Offline alerts on' : 'Offline alerts off';
  return `${motion} · ${problems}`;
}

/** "Recording 3 cameras · Backup not set up" for the Settings list. */
export function storageSummary(settings, cameras, recStatus) {
  if (!settings) return '';
  const mode = settings.recording?.mode || 'off';
  const on = cameras.filter((c) => settings.cameras?.[c.id]?.recording).length;
  const now = cameras.filter((c) => c.recording === true).length;
  let rec;
  if (now) rec = now === 1 ? 'Recording 1 camera' : `Recording ${now} cameras`;
  else if (mode === 'off') rec = 'Recording off';
  else if (on === 0) rec = 'No camera set to record';
  else rec = 'Not recording right now';
  return `${rec} · ${cloudWords(recStatus).short}`;
}

/**
 * Cloud backup in words: {short, value, note, ok}. "off" is not set up, "waiting" (or any value not known yet) is set
 * up with nothing uploaded, "ok" is working, "error" is not working.
 */
export function cloudWords(recStatus) {
  const c = recStatus && !recStatus.notSetUp ? recStatus.cloud : 'off';
  if (!c || c === 'off') return { short: 'Backup not set up', value: 'Not set up', note: 'A cloud copy keeps motion clips safe if the hub is lost or stolen.', ok: false };
  if (c === 'ok') return { short: 'Backup working', value: 'Working', note: '', ok: true };
  if (c === 'error') return { short: 'Backup not working', value: 'Not working', note: "Cloud backup isn't working. It will try again by itself.", ok: false };
  return { short: 'Backup set up', value: 'Set up', note: "Nothing has been uploaded yet.", ok: false };
}

/** Whether anything has ever been recorded and kept, from the newer field or, before it exists, the older one. */
export function hasRecordings(recStatus) {
  if (!recStatus || recStatus.notSetUp) return false;
  if (typeof recStatus.hasRecordings === 'boolean') return recStatus.hasRecordings;
  return !!recStatus.enabled;
}

/** Whether any camera is switched on to record in the settings. */
export function anyCameraRecords(settings) {
  return Object.values((settings && settings.cameras) || {}).some((c) => c && c.recording);
}

/**
 * What the Recordings screen shows: {kind: "timeline"} whenever anything is stored (even with recording now off), else
 * {kind: "message", text, detail, action: {label, href} | null, checkAgain}. Buttons are named for what they do; a
 * viewer is told to ask the owner and gets no button. While Argus is away from the home network (`atHome` false)
 * and a camera is set to record, the message says recording starts by itself, with nothing to press.
 */
export function recordingsView(recStatus, { admin = false, tv = false, anyOn = true, atHome = true } = {}) {
  if (hasRecordings(recStatus)) return { kind: 'timeline' };
  const mode = (recStatus && !recStatus.notSetUp && recStatus.mode) || 'off';
  const canAct = admin && !tv;
  if (mode === 'off') {
    return {
      kind: 'message',
      text: 'Recording is off',
      detail: !admin ? 'Ask the owner to turn it on.' : tv ? 'Use a phone or computer to turn it on.' : 'Turn it on to keep video from your cameras.',
      action: canAct ? { label: 'Turn on recording', href: '#/settings/storage' } : null,
      checkAgain: false,
    };
  }
  if (recStatus && recStatus.recordingNow) {
    return { kind: 'message', text: 'Nothing recorded yet', detail: 'Recording has just started. Check again in a minute.', action: null, checkAgain: true };
  }
  if (!atHome && anyOn) return { kind: 'message', text: 'Nothing recorded yet', detail: 'Recording starts by itself when Argus is back on the home network.', action: null, checkAgain: false };
  if (!admin) return { kind: 'message', text: 'Nothing recorded yet', detail: 'Recordings will appear here once a camera starts recording.', action: null, checkAgain: false };
  if (!anyOn) {
    return { kind: 'message', text: 'Nothing recorded yet', detail: 'No camera is set to record.', action: canAct ? { label: 'Choose cameras', href: '#/settings/storage' } : null, checkAgain: false };
  }
  return { kind: 'message', text: 'Nothing recorded yet', detail: 'Not recording right now.', action: null, checkAgain: false };
}

/** Where alerts go, in words. */
export function senderName(sender) {
  return { log: 'Activity only', ntfy: 'Phone notifications', webhook: 'Another app' }[sender] || sender || '';
}

/** The Alerts screen's words while alerts are kept in Activity and sent nowhere else: {title, body}. */
export function activityOnlyWords() {
  return { title: 'Alerts show in Activity', body: 'They are not sent to any phone.' };
}

/** What the Troubleshoot sheet says when "Check again" failed. */
export function checkFailedWords(err) {
  return err && err.kind === 'network' ? "Can't connect to Argus right now." : 'Something went wrong. Try again.';
}

/** The detail under "No cameras yet": an admin is invited to add the first one, anyone else to ask the owner. */
export function noCamerasDetail(admin) {
  return admin ? 'Add your first camera to start watching.' : 'Ask the owner to add one.';
}

/**
 * A note from the server made safe to show: addresses and API paths are taken out, so only the plain sentence is
 * left. Empty when nothing readable remains.
 */
export function plainDetail(text) {
  if (typeof text !== 'string') return '';
  const cleaned = text
    .replace(/\([^)]*(?:\/api\/|\/rtc\/|:\/\/)[^)]*\)/gi, '')
    .replace(/\b(?:https?|wss?):\/\/\S+/gi, '')
    .replace(/(?:^|\s)\(?(?:GET|POST|PUT|DELETE)?\s*\/(?:api|rtc)\/\S*\)?/gi, ' ')
    .replace(/\(\s*\)/g, '')
    .replace(/\s+([.,;:])/g, '$1')
    .replace(/\s{2,}/g, ' ')
    .trim();
  return /[A-Za-z]/.test(cleaned) ? cleaned : '';
}

/** One camera's entry in the recording status, or null. */
export function cameraStorage(recStatus, id) {
  const list = recStatus && Array.isArray(recStatus.cameras) ? recStatus.cameras : [];
  return list.find((c) => c && c.id === id) || null;
}

/**
 * What to say about one camera's recording, from what the server reports, never from the switch alone:
 * {state: "recording" | "motion" | "waiting" | "off" | "all-off", text}. Only "waiting" means it should record and is
 * not. The reason a recording fails is shown to admins only; everyone else reads "Not recording right now".
 */
export function recordingWords(settings, camera, recStatus, atHome = true, admin = false) {
  const mode = settings?.recording?.mode || 'off';
  if (camera && camera.recording === true) return { state: 'recording', text: 'Recording now' };
  if (mode === 'off') return { state: 'all-off', text: 'Recording is off for all cameras' };
  if (!settings?.cameras?.[camera?.id]?.recording) return { state: 'off', text: 'Recording off' };
  if (camera && camera.state === 'offline') return { state: 'waiting', text: 'Recording will start when the camera is back online' };
  if (!atHome || (camera && camera.state === 'away')) return { state: 'waiting', text: 'Recording will start when Argus is back home' };
  const mine = cameraStorage(recStatus, camera?.id);
  const problem = !!(mine && mine.recordingProblem);
  if (mode === 'motion' && !problem) return { state: 'motion', text: 'Records when motion is seen' };
  const detail = admin && mine ? plainDetail(mine.problemDetail) : '';
  return { state: 'waiting', text: detail || 'Not recording right now' };
}

/** "Holds about 3 days" for how much time a camera's share of the space holds; "Not known yet" until it is. */
export function holdsWords(seconds) {
  if (!Number.isFinite(seconds) || seconds <= 0) return 'Not known yet';
  const hours = seconds / 3600;
  if (hours < 1) {
    const m = Math.max(1, Math.round(seconds / 60));
    return `Holds about ${m} ${m === 1 ? 'minute' : 'minutes'}`;
  }
  if (hours < 48) {
    const hr = Math.round(hours);
    return `Holds about ${hr} ${hr === 1 ? 'hour' : 'hours'}`;
  }
  const d = Math.round(hours / 24);
  return `Holds about ${d} days`;
}

/**
 * The next total space for recordings when stepping by `dir` (-1 or 1): 1 GB steps up to 10 GB, 5 GB steps above,
 * never under 1 GB and never over `max` (the most the disk can hold, when known).
 */
export function nextCapGB(current, dir, max = Infinity) {
  const cur = Math.max(1, Math.round(Number(current) || 1));
  let next;
  if (dir > 0) next = cur < 10 ? cur + 1 : Math.floor(cur / 5) * 5 + 5;
  else next = cur <= 10 ? cur - 1 : Math.ceil(cur / 5) * 5 - 5;
  const top = Number.isFinite(max) && max >= 1 ? Math.floor(max) : Infinity;
  return Math.min(top, Math.max(1, next));
}

/** Whether recording has stopped because the disk is full and no space could be freed. A full loop of recordings is normal and is not this. */
export function diskNearlyFull(recStatus) {
  return !!(recStatus && !recStatus.notSetUp && recStatus.diskLow === true);
}

/** The maker's name shown in the footer. */
export const MAKER = 'sniperline047';

/** The About card's words: what Argus is, and where the name comes from. */
export const ABOUT = {
  name: 'Argus',
  what: 'A private way to watch your home cameras. No ads, and the video stays on your own devices.',
  why: 'Named after the watchman of Greek myth, and after the dog who waited twenty years for Odysseus.',
};

/** The footer's copyright line for the given year. */
export function copyrightLine(year) {
  return `© ${year} ${MAKER}. MIT License.`;
}
