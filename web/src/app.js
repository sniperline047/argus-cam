/** Entry point: works out who this device is, picks the layout, polls the server, shows screens and handles keys. */

import { store, api, app, navigate } from './context.js';
import { parse, build, resolve, parent, tabOf } from './router.js';
import { camerasPatch, mergeEvents, waitingCount, sameData, saverFor } from './store.js';
import { chooseMode, tvChoice, shouldOfferTv } from './layout.js';
import { moveFocus, focusFirst, focusAfter, isResting } from './focus.js';
import { keyAction, screenKey } from './keys.js';
import { pollInterval, nextDelay, roleTransition, homeTransition, createGenerations, shared, pollPlan } from './poll.js';
import { streamsGone } from './pool.js';
import { friendlyMessage, failureAction } from './api.js';
import { configureTime } from './format.js';
import { recall, remember } from './storage.js';
import { banner } from './components/ui.js';
import { ask, dialogOpen, cancelDialog, toast } from './components/feedback.js';
import './components/nav.js';
import './screens/live.js';
import './screens/camera.js';
import './screens/activity.js';
import './screens/recordings.js';
import './screens/settings.js';
import './screens/devices.js';
import './screens/settings-forms.js';
import './screens/camera-setup.js';
import './screens/waiting.js';

const main = document.getElementById('screen');
const nav = document.getElementById('nav');
const shell = document.getElementById('app');
const serverBanner = banner('error');
document.getElementById('toasts').before(serverBanner);
serverBanner.classList.add('server-banner');

const gens = createGenerations();
let current = null;
let currentEl = null;
let usingKeys = false;
let firstInput = true;
let pollTimer = 0;
let polling = false;
let delay = 10000;
let routing = false;
let lastFocus = null;
const focusMemory = new Map();

function applyMode() {
  const choice = tvChoice(location.search, recall('hc.tv'));
  if (choice.remember === '1') remember('hc.tv', '1');
  if (choice.remember === '0') remember('hc.tv', null);
  const mode = chooseMode(window.innerWidth, choice.tv);
  document.documentElement.dataset.mode = mode;
  if (store.get().mode !== mode) store.set({ mode });
}

function role() {
  return store.get().me ? store.get().me.role : null;
}

function watching() {
  const r = role();
  return r === 'viewer' || r === 'admin';
}

function setReachable(ok) {
  if (store.get().reachable !== ok) store.set({ reachable: ok });
  document.documentElement.classList.toggle('is-stale', !ok);
  serverBanner.set(ok ? '' : "Can't connect to Argus. Retrying…");
}

async function loadMe() {
  const ticket = gens.begin('me');
  try {
    const me = await api.me();
    if (!gens.isLatest('me', ticket)) return true;
    setReachable(true);
    configureTime({ timeZone: me.timeZone, serverNow: me.now });
    const before = role();
    if (!sameData(me, store.get().me)) store.set({ me, meLoaded: true });
    if (before !== me.role) await onRoleChange(before, me.role);
    return true;
  } catch (e) {
    if (!gens.isLatest('me', ticket)) return true;
    if (e.kind === 'blocked') {
      const before = role();
      store.set({ me: { role: 'blocked' }, meLoaded: true });
      if (before !== 'blocked') await onRoleChange(before, 'blocked');
      return true;
    }
    if (e.kind === 'network') setReachable(false);
    return false;
  }
}

const reloadMe = shared(loadMe);

/** Handles a failed call in one place: banner when offline, re-reads the role when refused, a toast when asked. */
app.failed = (e, doing) => {
  const action = failureAction(e);
  if (action === 'offline') setReachable(false);
  if (action === 'recheck') reloadMe();
  if (doing !== undefined) toast(friendlyMessage(e, doing), 'error');
};

async function onRoleChange(before, now) {
  const t = roleTransition(before, now);
  if (t.reroute && t.dropPlayers) {
    currentEl = null;
    current = null;
    renderRoute();
  }
  if (t.dropPlayers && app.players) app.players.dropAll();
  if (t.clearAdminData) store.set({ devices: null, system: null });
  if (t.startWatching) await startWatching();
  if (watching()) loadSettings();
  delay = pollInterval(now);
  if (!polling) schedulePoll(0);
  if (t.reroute && !t.dropPlayers) {
    currentEl = null;
    current = null;
    renderRoute();
  }
}

async function startWatching() {
  if (app.players) return;
  try {
    const { createPlayerPool } = await import('./components/player.js');
    app.players = createPlayerPool(document.getElementById('player-park'));
    store.set({ playersReady: true });
  } catch {
    toast("Live pictures can't start right now. Try reloading the page.", 'error');
  }
}

async function load(kind, run, apply, onFail) {
  const ticket = gens.begin(kind);
  try {
    const data = await run();
    if (gens.isLatest(kind, ticket)) apply(data);
    return true;
  } catch (e) {
    if (!gens.isLatest(kind, ticket)) return true;
    app.failed(e);
    if (onFail) onFail(e);
    return e.kind !== 'network';
  }
}

function loadCameras() {
  return load('cameras', () => api.cameras(), (data) => {
    setReachable(true);
    const patch = camerasPatch(store.get(), data);
    const change = homeTransition(store.get().atHome, patch.atHome);
    store.set(patch);
    if (change.dropPlayers && app.players) app.players.dropAll();
  });
}

function loadEvents() {
  return load('events', () => api.events({ limit: 200 }).catch((e) => {
    if (e.kind === 'unavailable') return { events: [] };
    throw e;
  }), (data) => {
    const s = store.get();
    const merged = mergeEvents(s.events, data.events || [], s.holdEvents);
    const patch = { eventsLoaded: true, eventsError: false };
    if (!sameData(merged.events, s.events)) patch.events = merged.events;
    if (!sameData(merged.newEvents, s.newEvents)) patch.newEvents = merged.newEvents;
    store.set(patch);
  }, () => store.set({ eventsError: true }));
}

function loadDevices() {
  if (role() !== 'admin') return Promise.resolve(true);
  return load('devices', () => api.devices(), (data) => {
    if (!sameData(data.devices, store.get().devices)) store.set({ devices: data.devices || [] });
  });
}

function loadSettings() {
  if (!watching()) return Promise.resolve(true);
  return load('settings', () => api.settings(), (data) => {
    const settings = saverFor(store).incoming(data.settings);
    store.set({ settings, senders: data.senders || [], settingsLoaded: true });
  });
}

function loadSystem() {
  if (role() !== 'admin') return Promise.resolve(true);
  return load('system', () => api.system(), (data) => store.set({ system: data }));
}

function loadRecStatus() {
  return load('recStatus', () => api.recordingStatus(), (data) => store.set({ recStatus: data }));
}

app.refresh = async (what) => {
  if (what === 'devices') return loadDevices();
  if (what === 'settings') return Promise.all([loadSettings(), loadSystem()]);
  if (what === 'recStatus') return loadRecStatus();
  if (what === 'cameras') return Promise.all([loadCameras(), loadSettings()]);
  return poll();
};

const LOADERS = { cameras: () => loadCameras(), events: () => loadEvents(), recordings: () => loadRecStatus(), devices: () => loadDevices(), settings: () => loadSettings() };

async function poll() {
  const okMe = await reloadMe();
  const rest = pollPlan(role()).filter((k) => k !== 'me');
  const results = await Promise.all(rest.map((k) => LOADERS[k]()));
  return okMe && results.every(Boolean);
}

function stopPolling() {
  clearTimeout(pollTimer);
  pollTimer = 0;
}

function schedulePoll(ms) {
  stopPolling();
  if (document.hidden) return;
  pollTimer = setTimeout(tick, ms);
}

async function tick() {
  if (polling) return;
  polling = true;
  let ok = false;
  try {
    ok = await poll();
  } finally {
    polling = false;
  }
  delay = nextDelay(delay, ok, pollInterval(role()));
  schedulePoll(delay);
}

function updateNav() {
  const s = store.get();
  nav.update({ role: role(), mode: s.mode, tab: current ? tabOf(current) : null, waiting: waitingCount(s) });
  shell.classList.toggle('no-nav', nav.hidden);
}

function renderRoute() {
  const r = role();
  if (!r) return;
  const asked = parse(location.hash);
  const route = resolve(asked, r);
  const hash = build(route);
  if (hash !== location.hash) history.replaceState(history.state || { depth: 0 }, '', hash);

  const sameScreen = current && current.name === route.name && current.id === route.id;
  if (sameScreen && currentEl) {
    current = route;
    if (currentEl.routeChanged) currentEl.routeChanged(route);
    updateNav();
    return;
  }
  if (current && document.activeElement && document.activeElement.dataset.focusKey) {
    focusMemory.set(build({ ...current, query: {} }), document.activeElement.dataset.focusKey);
  }
  routing = true;
  lastFocus = null;
  current = route;
  const el = document.createElement(`hc-screen-${route.name}`);
  el.route = route;
  main.replaceChildren(el);
  currentEl = el;
  main.scrollTop = 0;
  window.scrollTo(0, 0);
  updateNav();
  if (route.name === 'settings' || route.name === 'server') loadSystem();
  if (route.name === 'settings') {
    loadSettings();
    loadRecStatus();
  }
  const from = document.activeElement;
  main.focus({ preventScroll: true });
  requestAnimationFrame(() => {
    routing = false;
    if (!keyboardish()) return;
    if (focusFirst(main, focusMemory.get(build({ ...route, query: {} })))) return;
    if (from && from.isConnected && nav.contains(from)) from.focus();
  });
}

/** Whether someone is using keys or a remote, so there must always be one visible focused element. */
function keyboardish() {
  return usingKeys || store.get().mode === 'tv';
}

function goBack() {
  if (history.state && history.state.depth > 0) {
    history.back();
    return;
  }
  const p = current && parent(current);
  if (p) navigate(p, { replace: true });
  else if (current && current.name !== 'live' && current.name !== 'waiting') navigate({ name: 'live', query: {} }, { replace: true });
}
app.back = goBack;

async function offerTv() {
  remember('hc.tvOffered', '1');
  const yes = await ask({
    title: 'Use the TV layout?',
    body: 'Bigger pictures and text, made for a TV remote. This device will remember the choice.',
    choices: [{ label: 'Use the TV layout', value: true, kind: 'primary' }],
    cancelLabel: 'Not now',
  });
  if (yes) {
    remember('hc.tv', '1');
    applyMode();
  }
}

function onKey(e) {
  usingKeys = true;
  const t = e.target;
  const typing = !!t && (t.tagName === 'INPUT' || t.tagName === 'TEXTAREA' || t.tagName === 'SELECT');
  const staticRow = !!t && !!t.getAttribute && t.getAttribute('tabindex') === '0' && t.tagName !== 'BUTTON' && t.tagName !== 'A';
  const action = keyAction({ key: e.key, keyCode: e.keyCode, dialogOpen: dialogOpen(), typing, oneLine: !!t && t.tagName === 'INPUT', staticRow, repeat: e.repeat });
  if (action.type === 'hold') {
    e.preventDefault();
    return;
  }
  if (firstInput) {
    firstInput = false;
    if (action.type === 'move' && watching() && shouldOfferTv({ firstInput: true, isArrow: true, width: window.innerWidth, offered: recall('hc.tvOffered') === '1', mode: store.get().mode })) {
      e.preventDefault();
      offerTv();
      return;
    }
  }
  if (action.type === 'dialog-cancel') {
    e.preventDefault();
    cancelDialog();
    return;
  }
  if (action.type === 'dialog-move') {
    e.preventDefault();
    moveFocus(document.querySelector('dialog[open]'), action.direction);
    return;
  }
  const kind = screenKey(action, e.key, dialogOpen());
  if (kind && currentEl && currentEl.handleKey && currentEl.handleKey(e, kind)) {
    e.preventDefault();
    return;
  }
  if (action.type === 'back') {
    e.preventDefault();
    goBack();
  } else if (action.type === 'move') {
    if (moveFocus(shell, action.direction) || store.get().mode === 'tv') e.preventDefault();
  } else if (action.type === 'activate') {
    e.preventDefault();
    t.click();
  }
}

function onClick(e) {
  const a = e.target.closest && e.target.closest('a[href^="#/"]');
  if (!a || e.defaultPrevented || e.button !== 0 || e.metaKey || e.ctrlKey || e.shiftKey || e.altKey) return;
  e.preventDefault();
  navigate(parse(a.getAttribute('href')));
}

function watchFocus() {
  document.addEventListener('focusin', (e) => {
    if (e.target instanceof Element && shell.contains(e.target) && e.target !== main) {
      lastFocus = { el: e.target, rect: e.target.getBoundingClientRect() };
    }
  });
  new MutationObserver(() => {
    if (routing || dialogOpen()) return;
    const a = document.activeElement;
    const restGone = !!a && isResting(a) && !!a.closest('[hidden]');
    const lost = !a || a === document.body || a === main || !a.isConnected || restGone;
    if (!lost) return;
    if (lastFocus && (!lastFocus.el.isConnected || restGone)) {
      const { el, rect } = lastFocus;
      lastFocus = null;
      if (focusAfter(el, rect, shell)) return;
    }
    if (keyboardish() && currentEl) focusFirst(main, current && focusMemory.get(build({ ...current, query: {} })));
  }).observe(shell, { childList: true, subtree: true, attributes: true, attributeFilter: ['hidden'] });
}

async function start() {
  applyMode();
  if (!history.state) history.replaceState({ depth: 0 }, '', location.hash || '#/live');
  window.addEventListener('resize', applyMode);
  window.addEventListener('popstate', renderRoute);
  window.addEventListener('hc-route', renderRoute);
  document.addEventListener('keydown', onKey);
  document.addEventListener('pointerdown', () => {
    usingKeys = false;
    firstInput = false;
  }, true);
  document.addEventListener('click', onClick);
  document.addEventListener('visibilitychange', () => {
    if (document.hidden) stopPolling();
    else schedulePoll(0);
  });
  watchFocus();
  const recheckNow = () => {
    if (!store.get().reachable && !polling) {
      delay = pollInterval(role());
      schedulePoll(0);
    }
  };
  document.addEventListener('hc-picture-live', recheckNow);
  window.addEventListener('online', recheckNow);
  let lastMode = store.get().mode;
  let lastCameras = store.get().cameras;
  store.subscribe((s) => {
    if (s.cameras !== lastCameras) {
      const gone = streamsGone(lastCameras, s.cameras);
      lastCameras = s.cameras;
      if (app.players) for (const stream of gone) app.players.drop(stream);
    }
    updateNav();
    if (s.mode !== lastMode) {
      lastMode = s.mode;
      currentEl = null;
      current = null;
      renderRoute();
      return;
    }
    const a = document.activeElement;
    if (keyboardish() && currentEl && !routing && !dialogOpen() && (!a || a === document.body || a === main)) {
      focusFirst(main, current && focusMemory.get(build({ ...current, query: {} })));
    }
  });
  await reloadMe();
  if (!store.get().me) {
    serverBanner.set("Can't connect to Argus. Retrying…");
    delay = nextDelay(delay, false, 10000);
    schedulePoll(delay);
    return;
  }
}

start();
