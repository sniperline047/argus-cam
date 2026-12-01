/** `hc-camera-tile`: one camera's picture with its name and status. Sizes s, m, l. Light DOM. */

import { h, icon, setText, setAttr, setChildren } from '../dom.js';
import { app, store } from '../context.js';
import { lastSeenShort } from '../format.js';
import { tileView, tileWords, isAway } from '../tile-state.js';
import { hasNoPicture } from '../picture.js';
import { button } from './ui.js';
import { openTroubleshoot } from './troubleshoot.js';

const SWAP_WAIT_MS = 8000;
const RECHECK_MS = 250;
const RECHECK_TRIES = 40;

class CameraTile extends HTMLElement {
  constructor() {
    super();
    this.player = null;
    this.data = null;
    this.wantSound = false;
    this.onStatus = () => {
      this.rechecks = 0;
      this.render();
    };
  }

  connectedCallback() {
    if (!this.built) this.build();
    this.render();
  }

  disconnectedCallback() {
    clearTimeout(this.recheck);
    this.recheck = 0;
    this.detachPlayer();
  }

  build() {
    this.built = true;
    this.media = h('span', { class: 'tile-media' });
    this.overlay = h('span', { class: 'tile-overlay' });
    this.rec = h('span', { class: 'tile-badge', hidden: true }, h('span', { class: 'rec-dot', 'aria-hidden': 'true' }), 'Recording');
    this.norec = h('span', { class: 'tile-badge tile-badge-quiet', hidden: true }, 'Not recording');
    this.nameEl = h('span', { class: 'tile-name' });
    this.dot = h('span', { class: 'dot', 'aria-hidden': 'true' });
    this.word = h('span', { class: 'tile-word' });
    this.statusEl = h('span', { class: 'status' }, this.dot, this.word);
    this.link = h('a', { class: 'tile', href: '#' }, this.media, this.overlay, this.rec, this.norec, h('span', { class: 'tile-bar' }, this.nameEl, this.statusEl));
    this.seen = h('span', { class: 'tile-offline-seen' });
    this.troubleBtn = button({ label: 'Troubleshoot', size: 'sm', onClick: () => this.data && openTroubleshoot(this.data.camera.id) });
    this.offline = h('div', { class: 'tile-offline', hidden: true },
      icon('cameraOff', 'tile-offline-icon'), h('span', { class: 'tile-offline-title', text: 'Offline' }), this.seen, this.troubleBtn);
    this.awayTitle = h('span', { class: 'tile-offline-title' });
    this.awayDetail = h('span', { class: 'tile-away-detail' });
    this.away = h('div', { class: 'tile-offline tile-away', hidden: true }, icon('alert', 'tile-away-icon'), this.awayTitle, this.awayDetail);
    this.append(this.link, this.offline, this.away);
  }

  /** The sound wanted on this tile's picture; kept across a change of picture quality. */
  setSound(on) {
    this.wantSound = !!on;
    const p = this.player;
    return p && p.setSound ? p.setSound(this.wantSound) : Promise.resolve(true);
  }

  /**
   * Sets {camera, size, href, atHome, isAdmin, problems, stream, focusKey, interactive, recordingNote, awayWords} and
   * re-renders. `awayWords` ({title, detail}) makes an away tile say the whole message itself, for a screen that
   * shows one camera; without it an away tile only says it has no picture.
   */
  set(data) {
    this.data = data;
    if (this.built) this.render();
  }

  attachPlayer(stream) {
    const role = store.get().me && store.get().me.role;
    if (!app.players || (role !== 'viewer' && role !== 'admin')) return;
    if (hasNoPicture(stream)) {
      this.refuse(stream);
      return;
    }
    this.refused = '';
    if (this.player && this.player.dataset.stream === stream && this.player.parentNode === this.media) {
      this.dropIncoming();
      return;
    }
    if (!this.player) {
      this.player = app.players.acquire(stream);
      this.media.append(this.player);
      this.player.addEventListener('hc-status', this.onStatus);
      if (this.wantSound && this.player.setSound) this.player.setSound(true);
      return;
    }
    if (this.incoming && this.incoming.dataset.stream === stream) return;
    this.dropIncoming();
    const next = app.players.acquire(stream);
    this.incoming = next;
    next.classList.add('player-incoming');
    this.media.append(next);
    this.onIncoming = () => {
      if (next.status === 'live') this.swap();
      else if (next.noPicture) this.render();
    };
    next.addEventListener('hc-status', this.onIncoming);
    if (next.status === 'live') queueMicrotask(() => this.swap());
    clearTimeout(this.swapTimer);
    this.swapTimer = setTimeout(() => this.forceSwap(next), SWAP_WAIT_MS);
  }

  /**
   * Lets go of a stream this device cannot play, keeping whatever other picture is on the tile, and says so once
   * with "hc-no-picture" so the screen can ask for another stream.
   */
  refuse(stream) {
    this.dropIncoming();
    if (this.player && this.player.dataset.stream === stream) this.detachPlayer();
    if (app.players) app.players.drop(stream);
    if (this.refused === stream) return;
    this.refused = stream;
    queueMicrotask(() => this.dispatchEvent(new CustomEvent('hc-no-picture', { detail: stream, bubbles: true })));
  }

  forceSwap(next) {
    if (this.incoming !== next) return;
    const old = this.player;
    this.swap();
    if (old && app.players) app.players.drop(old.dataset.stream);
    next.restart();
  }

  swap() {
    const next = this.incoming;
    if (!next) return;
    clearTimeout(this.swapTimer);
    next.removeEventListener('hc-status', this.onIncoming);
    this.incoming = null;
    next.classList.remove('player-incoming');
    this.letGo(this.player);
    this.player = next;
    next.addEventListener('hc-status', this.onStatus);
    if (this.wantSound && next.setSound) next.setSound(true);
    this.render();
  }

  letGo(p) {
    if (!p) return;
    if (p.setSound) p.setSound(false);
    p.removeEventListener('hc-status', this.onStatus);
    if (p.parentNode === this.media) p.remove();
    if (app.players) app.players.release(p.dataset.stream);
  }

  dropIncoming() {
    clearTimeout(this.swapTimer);
    if (!this.incoming) return;
    this.incoming.removeEventListener('hc-status', this.onIncoming);
    this.incoming.classList.remove('player-incoming');
    const p = this.incoming;
    this.incoming = null;
    this.letGo(p);
  }

  detachPlayer() {
    this.dropIncoming();
    const p = this.player;
    this.player = null;
    this.letGo(p);
  }

  render() {
    const d = this.data;
    if (!d || !this.built || !this.isConnected) return;
    const c = d.camera;
    const away = isAway(c.state, d.atHome !== false);
    const offline = c.state === 'offline' && !away;
    const wanted = d.stream || c.sd;
    if (!offline && !away && d.atHome) this.attachPlayer(wanted);
    else this.detachPlayer();
    const p = this.player;
    const attached = !!p && p.parentNode === this.media;
    const frames = attached && !!p.video && (p.video.readyState >= 2 || (p.status === 'live' && p.video.readyState >= 1));
    const view = tileView({ state: c.state, atHome: d.atHome, attached, playerStatus: p ? p.status : 'connecting', frames, noPicture: hasNoPicture(wanted) });
    if (view !== this.view) {
      this.view = view;
      queueMicrotask(() => this.dispatchEvent(new CustomEvent('hc-view', { detail: view, bubbles: true })));
    }
    if (attached && p.status === 'live' && view !== 'live') this.scheduleRecheck();

    for (const k of [...this.classList]) if (/^(size|view)-/.test(k)) this.classList.remove(k);
    this.classList.add('tile-host', `size-${d.size || 's'}`, `view-${view}`);
    if (d.interactive === false) {
      this.link.removeAttribute('href');
      this.link.setAttribute('tabindex', '-1');
    } else {
      setAttr(this.link, 'href', d.href || '#');
    }
    setAttr(this.link, 'data-focus-key', d.focusKey || null);
    setAttr(this.troubleBtn, 'data-focus-key', d.focusKey ? `${d.focusKey}-trouble` : null);
    setAttr(this.troubleBtn, 'aria-label', `Troubleshoot ${c.name}`);
    setText(this.nameEl, c.name);
    const words = tileWords(view);
    const { kind, word } = words;
    const whole = view === 'away' && d.awayWords ? d.awayWords : null;
    const overlay = whole ? '' : words.overlay;
    this.statusEl.className = `status status-${kind}`;
    this.statusEl.hidden = !word;
    setText(this.word, word);
    this.rec.hidden = !(c.recording && !offline && !away);
    this.norec.hidden = !(d.recordingNote && !offline && !away && !c.recording);
    const said = word || (view === 'away' ? words.overlay : '');
    setAttr(this.link, 'aria-label', `${c.name}${said ? `, ${said.replace('…', '').toLowerCase()}` : ''}${this.norec.hidden ? '' : ', not recording'}`);

    this.away.hidden = !whole;
    setText(this.awayTitle, whole ? whole.title : '');
    setText(this.awayDetail, whole ? whole.detail : '');
    this.offline.hidden = view !== 'offline';
    this.troubleBtn.hidden = d.interactive === false;
    setText(this.seen, view === 'offline' ? lastSeenShort(c.lastSeen) : '');
    this.seen.hidden = !c.lastSeen;
    const key = `${view}|${overlay}`;
    if (key === this.overlayKey) return;
    this.overlayKey = key;
    if (overlay) setChildren(this.overlay, h('span', { class: 'tile-wait', text: overlay }));
    else setChildren(this.overlay);
  }

  scheduleRecheck() {
    if (this.recheck || (this.rechecks || 0) >= RECHECK_TRIES) return;
    this.recheck = setTimeout(() => {
      this.recheck = 0;
      this.rechecks = (this.rechecks || 0) + 1;
      this.render();
    }, RECHECK_MS);
  }
}

if (!customElements.get('hc-camera-tile')) customElements.define('hc-camera-tile', CameraTile);

/** Creates a camera tile with its data. */
export function cameraTile(data) {
  const t = document.createElement('hc-camera-tile');
  t.set(data);
  return t;
}
