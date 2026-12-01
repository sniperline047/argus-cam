/** Live: every camera, the quiet status line, the Wi-Fi banner and the latest activity. Phone, tablet/laptop and TV. */

import { h, icon, reconcile, setText } from '../dom.js';
import { store, isAdmin } from '../context.js';
import { statusLine, routerProblems, eventWords, eventTarget, recordingWords, noCamerasDetail, awayWords } from '../store.js';
import { recall, remember } from '../storage.js';
import { formatClock, formatAgo } from '../format.js';
import { tvArrangement, tvTileSize, wideColumns, compactTiles } from '../layout.js';
import { banner, skeleton, emptyState } from '../components/ui.js';
import { cameraTile } from '../components/camera-tile.js';
import { eventRow } from '../components/event-row.js';
import { openTroubleshoot } from '../components/troubleshoot.js';
import { addCameraAction } from '../components/camera-parts.js';
import { addBlocked } from '../camera-words.js';

const TICK_MS = 15000;

/** Whether a tile shows "Not recording": only when the camera should record now and is not. */
export function noteFor(s, c) {
  const w = recordingWords(s.settings, c, s.recStatus, s.atHome, isAdmin());
  return w.state === 'waiting' ? w.text : '';
}

/** What OK does for the focused element, for the TV hint bar. */
function okHint(el) {
  if (!(el instanceof Element)) return 'Open';
  if (el.closest('hc-camera-tile')) return el.closest('.tile-offline') ? 'Troubleshoot' : 'Open this camera';
  const row = el.closest('.event-row');
  if (row) return (row.getAttribute('href') || '').startsWith('#/camera/') ? 'Open this camera' : 'Play recording';
  const tab = el.closest('.nav-link');
  if (tab) return `Go to ${tab.textContent.trim()}`;
  return 'Open';
}

/** The Wi-Fi banner for cameras that dropped together behind one router: one fact, one banner. */
export function wifiWords(problem, cameras) {
  const names = cameras.filter((c) => problem.cameras.includes(c.id)).map((c) => c.name);
  const list = names.length > 1 ? `${names.slice(0, -1).join(', ')} and ${names[names.length - 1]}` : names[0] || 'Its cameras';
  return { title: `${problem.name} Wi-Fi is down`, detail: `${list} ${names.length === 1 ? 'is' : 'are'} offline. Check the router is on.` };
}

/** A box that keeps the cameras behind one router together under its one banner. */
function routerGroup() {
  const b = banner('warning');
  const tiles = h('div', { class: 'router-group-tiles' });
  const el = h('section', { class: 'router-group', 'aria-label': 'Cameras behind a Wi-Fi router that is down' }, b, tiles);
  el.banner = b;
  el.tiles = tiles;
  return el;
}

class LiveScreen extends HTMLElement {
  connectedCallback() {
    this.className = 'screen screen-live';
    this.statusDot = h('span', { class: 'dot', 'aria-hidden': 'true' });
    this.statusText = h('span');
    this.statusLink = h('button', { type: 'button', class: 'quiet-link', hidden: true, dataset: { focusKey: 'status' } });
    this.statusLink.addEventListener('click', () => {
      if (this.firstOffline) openTroubleshoot(this.firstOffline);
    });
    this.status = h('p', { class: 'header-status header-status-empty', role: 'status' }, this.statusDot, this.statusText, this.statusLink);
    this.clock = h('span', { class: 'live-clock tv-only' });
    this.awayBanner = banner('warning');
    this.routerBanner = banner('warning');
    this.grid = h('div', { class: 'tile-grid' });
    this.latestRows = h('div', { class: 'card event-list' });
    this.latest = h('section', { class: 'section latest', 'aria-label': 'Latest activity' },
      h('div', { class: 'section-head' }, h('h2', { class: 'section-title', text: 'Latest' }), h('a', { href: '#/activity', class: 'quiet-link', text: 'See all', dataset: { focusKey: 'see-all' } })),
      this.latestRows);
    this.hints = h('div', { class: 'tv-hints tv-only' },
      h('span', { class: 'tv-hint' }, icon('move'), 'Arrows choose'),
      h('span', { class: 'tv-hint' }, h('span', { class: 'key', text: 'OK' }), this.okText = h('span', { text: 'Open this camera' })));
    this.onFocus = (e) => setText(this.okText, okHint(e.target));
    document.addEventListener('focusin', this.onFocus);
    this.header = h('header', { class: 'page-header live-header' });
    this.buildHeader();
    this.body = h('div', { class: 'live-body' }, this.latest, this.grid);
    this.append(this.header, this.awayBanner, this.routerBanner, this.body, this.hints);
    this.unsub = store.subscribe(() => this.render());
    this.grid.addEventListener('hc-view', () => this.updateStatus());
    this.tick = setInterval(() => this.onTick(), TICK_MS);
    this.render();
  }

  disconnectedCallback() {
    document.removeEventListener('focusin', this.onFocus);
    this.unsub();
    clearInterval(this.tick);
  }

  /** The header: the brand on the phone, the title elsewhere, with the status line. */
  buildHeader() {
    const mode = store.get().mode;
    this.headerMode = mode;
    if (mode === 'phone') {
      this.header.replaceChildren(h('h1', { class: 'brand' }, h('img', { class: 'brand-mark', src: '/icons/icon.svg', alt: '', width: 28, height: 28 }), 'Argus'), this.status);
    } else {
      this.header.replaceChildren(h('h1', { class: 'page-title', text: 'Live' }), h('div', { class: 'header-trailing' }, this.status, this.clock));
    }
  }

  onTick() {
    setText(this.clock, formatClock());
    const s = store.get();
    if (s.eventsLoaded && s.mode !== 'phone') this.renderLatest(s);
  }

  /** The status line counts a camera as live when its tile shows a picture or the server says so. */
  updateStatus() {
    const s = store.get();
    if (!s.camerasLoaded) return;
    const tiles = [...this.grid.querySelectorAll('hc-camera-tile')];
    const showing = new Set(tiles.filter((t) => t.view === 'live' && t.data).map((t) => t.data.camera.id));
    const line = s.cameras.length ? statusLine(s.cameras, showing, { reachable: s.reachable, atHome: s.atHome }) : { text: '', kind: 'none', offline: [] };
    this.status.classList.toggle('header-status-empty', !line.text);
    this.statusDot.className = `dot${line.kind === 'ok' ? ' dot-ok' : line.kind === 'warning' ? ' dot-warning' : ''}`;
    this.firstOffline = line.offline[0] || null;
    const asLink = line.kind === 'warning' && s.mode !== 'tv';
    this.statusLink.hidden = !asLink;
    this.statusText.hidden = asLink;
    setText(asLink ? this.statusLink : this.statusText, line.text);
    if (asLink) this.statusLink.setAttribute('aria-label', `${line.text}. Troubleshoot`);
  }

  render() {
    const s = store.get();
    const mode = s.mode;
    if (mode !== this.headerMode) this.buildHeader();
    setText(this.clock, formatClock());
    if (!s.camerasLoaded) {
      const n = Number(recall('hc.cameraCount')) || 3;
      if (!this.grid.querySelector('.skeleton')) this.grid.replaceChildren(...skeleton('tile', n));
      this.grid.dataset.count = String(n);
      this.latest.hidden = true;
      return;
    }
    remember('hc.cameraCount', s.cameras.length);
    for (const sk of this.grid.querySelectorAll('.skeleton')) sk.remove();

    const problems = routerProblems(s.cameras, s.events);
    const grouped = mode !== 'tv' && problems.length > 0;
    if (problems.length && !grouped) {
      const w = wifiWords(problems[0], s.cameras);
      this.routerBanner.set(w.title, w.detail);
    } else {
      this.routerBanner.set('');
    }
    const away = awayWords('live');
    this.awayBanner.set(s.atHome ? '' : away.title, away.detail);

    const n = s.cameras.length;
    const arrangement = tvArrangement(n);
    this.grid.dataset.count = String(n);
    this.grid.dataset.arrangement = arrangement;
    this.grid.dataset.columns = String(wideColumns(n));
    if (!n) {
      const admin = isAdmin();
      const key = `${admin}|${admin ? addBlocked({ atHome: s.atHome, count: 0 }) : ''}`;
      if (key !== this.emptyKey || !this.grid.querySelector('.empty')) {
        this.emptyKey = key;
        this.grid.replaceChildren(emptyState({ iconName: 'camera', text: 'No cameras yet', detail: noCamerasDetail(admin), action: admin ? addCameraAction({ atHome: s.atHome, count: 0 }) : null }));
      }
      this.updateStatus();
      this.latest.hidden = true;
      return;
    }
    this.grid.querySelector('.empty')?.remove();
    const admin = isAdmin();
    const setTile = (tile, c, i) => {
      const size = mode === 'tv' ? tvTileSize(arrangement, i) : mode === 'phone' ? 's' : 'm';
      tile.classList.toggle('slot-large', mode === 'tv' && i === 0 && (arrangement === 'three' || arrangement === 'one'));
      tile.classList.toggle('tile-compact', compactTiles(mode, n));
      tile.set({ camera: c, size, href: `#/camera/${c.id}`, atHome: s.atHome, isAdmin: admin, problems, stream: c.sd, focusKey: `tile-${c.id}`, recordingNote: noteFor(s, c) });
    };
    const items = [];
    const placed = new Set();
    s.cameras.forEach((c, i) => {
      const group = grouped ? problems.find((p) => p.cameras.includes(c.id)) : null;
      if (!group) items.push({ key: c.id, camera: c, i });
      else if (!placed.has(group.id)) {
        placed.add(group.id);
        items.push({ key: `router-${group.id}`, group });
      }
    });
    reconcile(this.grid, items, (x) => x.key, (x) => (x.group ? routerGroup() : cameraTile({ camera: x.camera })), (el, x) => {
      if (!x.group) {
        setTile(el, x.camera, x.i);
        return;
      }
      const w = wifiWords(x.group, s.cameras);
      el.banner.set(w.title, w.detail);
      const cams = s.cameras.map((c, i) => ({ c, i })).filter(({ c }) => x.group.cameras.includes(c.id));
      reconcile(el.tiles, cams, ({ c }) => c.id, ({ c }) => cameraTile({ camera: c }), (tile, { c, i }) => setTile(tile, c, i));
    });
    this.updateStatus();
    this.renderLatest(s);
  }

  renderLatest(s) {
    const mode = s.mode;
    const latest = s.events.slice(0, mode === 'wide' ? 3 : 1);
    this.latest.hidden = !s.eventsLoaded || !latest.length;
    if (!latest.length) return;
    reconcile(this.latestRows, latest, (e) => e.id, () => eventRow(), (row, e) => {
      const words = eventWords(e, s.cameras, s.events, s.camerasLoaded);
      const sub = mode === 'phone' ? words.sub : `${words.sub} · ${formatAgo(e.time)}`;
      row.update({ event: e, words: { ...words, sub }, target: eventTarget(e, s.cameras, s.camerasLoaded), focusKey: `latest-${e.id}` });
    });
  }
}

customElements.define('hc-screen-live', LiveScreen);
