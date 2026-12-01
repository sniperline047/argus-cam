/** One camera: the picture large, its control row, the move pad and the latest events. TV: full screen with hiding bars. */

import { h, icon, reconcile, setText } from '../dom.js';
import { store, api, isAdmin, mutate } from '../context.js';
import { routerProblems, eventWords, eventTarget, hasRecordings, awayWords } from '../store.js';
import { noteFor } from './live.js';
import { tileWords, isAway } from '../tile-state.js';
import { formatTime, now } from '../format.js';
import { soundSupported, showSoundControl } from '../sound.js';
import { pictureChoice, SMALLER_LINE } from '../picture.js';
import { recall, remember } from '../storage.js';
import { linkButton, pageHeader, emptyState, controlItem, controlRow } from '../components/ui.js';
import { toast } from '../components/feedback.js';
import { cameraTile } from '../components/camera-tile.js';
import { eventRow } from '../components/event-row.js';
import { ptzPad } from '../components/ptz-pad.js';
import { openTroubleshoot } from '../components/troubleshoot.js';

const BARS_MS = 5000;
const CLOCK_MS = 15000;

/** Sends one move. These cameras do not report their limits, so a refused move just says it did not move. */
async function moveCamera(id, dir) {
  const res = await mutate(() => api.move(id, dir));
  if (res.ok) return '';
  const e = res.error;
  if (e.kind === 'busy') return 'Still turning…';
  toast(e.kind === 'forbidden' ? 'Only an admin can move the cameras.' : "The camera didn't move. Try again.", 'error');
  return '';
}

/** Whether this browser can show an element full screen (iPhones cannot). */
function fullscreenWorks() {
  return !!document.fullscreenEnabled && typeof HTMLElement.prototype.requestFullscreen === 'function';
}

class CameraScreen extends HTMLElement {
  connectedCallback() {
    this.className = 'screen screen-camera';
    this.id_ = this.route.id;
    this.sharp = store.get().mode === 'wide' && recall('hc.sharp') === '1';
    this.moveMode = false;
    this.padOpen = false;
    this.soundOn = false;
    this.unsub = store.subscribe(() => this.render());
    this.render();
  }

  disconnectedCallback() {
    this.unsub();
    clearTimeout(this.barsTimer);
    clearInterval(this.clockTimer);
    if (this.wake) document.removeEventListener('pointermove', this.wake);
    this.wake = null;
  }

  async setSound(on) {
    this.soundOn = on;
    this.sound.setValue(on ? 'On' : 'Off');
    this.sound.setPressed(on);
    if (!this.tile.player) {
      this.tile.wantSound = on;
      return;
    }
    if (!(await this.tile.setSound(on)) && on) {
      this.soundOn = false;
      this.tile.wantSound = false;
      this.sound.setValue('Off');
      this.sound.setPressed(false);
      toast("Couldn't turn sound on. Try again.", 'error');
    }
  }

  /** Shows the Sound control only where it can work for this stream, and keeps the picture's sound in step. */
  updateSound() {
    const p = this.tile.player;
    const c = this.camera();
    const show = showSoundControl(soundSupported(), p && p.mseCodecs) && !!c && c.state !== 'offline' && !isAway(c.state, store.get().atHome);
    this.sound.hidden = !show;
    if (!show && this.soundOn) this.soundOn = false;
    this.sound.setValue(this.soundOn ? 'On' : 'Off');
    this.sound.setPressed(!!this.soundOn);
    this.tile.setSound(!!this.soundOn);
  }

  showWord() {
    const { kind, word } = tileWords(this.tile.view || 'connecting');
    this.statusWord.className = `status status-${kind}`;
    this.statusWord.hidden = !word;
    this.statusWord.replaceChildren(h('span', { class: 'dot', 'aria-hidden': 'true' }), word);
  }

  camera() {
    return store.get().cameras.find((c) => c.id === this.id_);
  }

  /** The control items shared by every layout. */
  buildControls(tv) {
    this.sound = controlItem({ value: 'Off', caption: 'Sound', focusKey: 'sound', ariaLabel: 'Sound', pressed: false, onClick: () => this.setSound(!this.soundOn) });
    this.sound.hidden = true;
    this.moveItem = controlItem({ glyph: 'move', caption: 'Move', focusKey: 'move', ariaLabel: 'Move the camera', onClick: () => (tv ? this.setMoveMode(true) : this.togglePad()) });
    this.trouble = controlItem({ glyph: 'help', caption: 'Troubleshoot', focusKey: 'troubleshoot', onClick: () => openTroubleshoot(this.id_) });
    this.earlier = controlItem({ glyph: 'clock', caption: 'Recordings', href: '#/recordings', focusKey: 'earlier' });
  }

  build(mode) {
    this.builtFor = mode;
    this.replaceChildren();
    this.tile = cameraTile({ camera: this.camera() });
    this.tile.classList.add('camera-picture');
    this.tile.addEventListener('hc-view', () => {
      this.showWord();
      this.updateSound();
    });
    this.tile.addEventListener('hc-no-picture', () => this.render());
    this.recLine = h('p', { class: 'rec-line', hidden: true });
    this.smallerLine = h('p', { class: 'rec-line', text: SMALLER_LINE, hidden: true });
    this.statusWord = h('span', { class: 'status' });
    this.rec = h('span', { class: 'status status-rec', hidden: true }, h('span', { class: 'rec-dot', 'aria-hidden': 'true' }), 'Recording');
    this.buildControls(mode === 'tv');
    if (mode === 'tv') return this.buildTv();

    this.header = pageHeader({ title: '', backHref: '#/live', backLabel: 'Back to all cameras', trailing: this.statusWord });
    const full = h('button', { type: 'button', class: 'btn btn-overlay full-btn', 'aria-label': 'Full screen', dataset: { focusKey: 'fullscreen' } }, icon('fullscreen'));
    this.fullBtn = full;
    full.addEventListener('click', () => {
      if (document.fullscreenElement) document.exitFullscreen();
      else this.picture.requestFullscreen?.().catch(() => {});
    });
    this.picture = h('div', { class: 'picture-wrap' }, this.tile, full);
    this.quality = controlItem({ value: this.sharp ? 'HD' : 'SD', caption: 'Quality', focusKey: 'quality', ariaLabel: `Picture quality: ${this.sharp ? 'HD' : 'SD'}`, onClick: () => {
      this.sharp = !this.sharp;
      if (store.get().mode === 'wide') remember('hc.sharp', this.sharp ? '1' : '0');
      this.quality.setValue(this.sharp ? 'HD' : 'SD');
      this.quality.setLabel(`Picture quality: ${this.sharp ? 'HD' : 'SD'}`);
      this.render();
    } });
    this.controls = controlRow('Camera controls', this.quality, this.sound, this.moveItem, this.trouble, this.earlier);
    const controls = this.controls;
    this.pad = ptzPad({ onMove: (dir) => moveCamera(this.id_, dir) });
    this.latestRows = h('div', { class: 'card event-list' });
    this.latestEmpty = h('p', { class: 'section-note', text: 'Nothing has happened on this camera yet.' });
    this.latest = h('section', { class: 'section latest' },
      h('div', { class: 'section-head' }, h('h2', { class: 'section-title', text: 'Latest on this camera' }), h('a', { href: '#/activity', class: 'quiet-link', text: 'See all', dataset: { focusKey: 'see-all' } })),
      this.latestRows, this.latestEmpty);
    this.append(this.header, h('div', { class: 'camera-layout' }, h('div', { class: 'camera-main' }, this.picture, this.smallerLine, this.recLine), h('div', { class: 'camera-side' }, controls, this.pad, this.latest)));
    return undefined;
  }

  buildTv() {
    this.nameEl = h('h1', { class: 'page-title' });
    this.clock = h('span', { class: 'num' });
    this.top = h('div', { class: 'tv-bar tv-top' }, h('div', { class: 'tv-top-side' }, this.nameEl, this.statusWord, this.rec, this.clock));
    this.line = h('p', { class: 'tv-line' });
    const all = controlItem({ glyph: 'chevronLeft', caption: 'All cameras', href: '#/live', focusKey: 'all-cameras' });
    this.buttons = controlRow('Camera controls', all, this.sound, this.moveItem, this.trouble, this.earlier);
    this.bottom = h('div', { class: 'tv-bar tv-bottom' }, this.line, this.buttons);
    this.pad = ptzPad({ tv: true, onMove: (dir) => moveCamera(this.id_, dir) });
    this.pad.classList.add('tv-pad');
    this.append(h('div', { class: 'tv-full' }, this.tile, this.top, this.pad, this.bottom));
    if (this.wake) document.removeEventListener('pointermove', this.wake);
    this.wake = () => this.showBars();
    document.addEventListener('pointermove', this.wake);
    clearInterval(this.clockTimer);
    this.clockTimer = setInterval(() => setText(this.clock, formatTime(now())), CLOCK_MS);
    this.showBars();
    return undefined;
  }

  togglePad() {
    this.padOpen = !this.padOpen;
    this.moveItem.setPressed(this.padOpen);
    this.render();
  }

  showBars() {
    this.classList.remove('bars-hidden');
    clearTimeout(this.barsTimer);
    this.barsTimer = setTimeout(() => {
      if (!this.moveMode && !this.away) this.classList.add('bars-hidden');
    }, BARS_MS);
  }

  setMoveMode(on) {
    this.moveMode = on;
    this.classList.toggle('move-mode', on);
    this.pad.setNote('');
    this.render();
    if (!on) this.moveItem.focus();
    else this.pad.querySelector('.pad').focus();
    this.showBars();
  }

  /** Keys the TV screen takes before normal navigation. Returns true when the key was used up. */
  handleKey(e, kind) {
    if (this.builtFor !== 'tv') return false;
    const hidden = this.classList.contains('bars-hidden');
    this.showBars();
    if (hidden && kind !== 'back') return true;
    if (this.moveMode) {
      if (kind === 'back' || e.key === 'Enter') {
        this.setMoveMode(false);
        return true;
      }
      const dir = { ArrowUp: 'up', ArrowDown: 'down', ArrowLeft: 'left', ArrowRight: 'right' }[e.key];
      if (dir) {
        this.pad.press(dir);
        return true;
      }
    }
    return false;
  }

  render() {
    const s = store.get();
    const mode = s.mode === 'tv' ? 'tv' : 'normal';
    const c = this.camera();
    if (s.camerasLoaded && !c) {
      if (this.builtFor === 'gone') return;
      this.builtFor = 'gone';
      this.moveMode = false;
      this.classList.remove('move-mode', 'bars-hidden');
      clearTimeout(this.barsTimer);
      clearInterval(this.clockTimer);
      if (this.wake) document.removeEventListener('pointermove', this.wake);
      this.wake = null;
      this.replaceChildren(pageHeader({ title: 'Camera', backHref: '#/live', backLabel: 'Back to all cameras' }),
        emptyState({ iconName: 'cameraOff', text: 'This camera has been removed', detail: 'It is no longer in the list of cameras.', action: linkButton({ label: 'See all cameras', href: '#/live', focusKey: 'all-cameras' }) }));
      return;
    }
    if (!c) return;
    if (this.builtFor !== mode) this.build(mode);
    const problems = routerProblems(s.cameras, s.events);
    const choice = pictureChoice(c, mode === 'tv' ? this.tvSharp : this.sharp);
    if (mode === 'tv' && !this.tvSharp) {
      this.tvSharp = true;
      queueMicrotask(() => this.render());
    }
    const note = noteFor(s, c);
    const away = isAway(c.state, s.atHome);
    const wasAway = !!this.away;
    this.away = away;
    this.tile.set({ camera: c, size: 'l', atHome: s.atHome, isAdmin: isAdmin(), problems, stream: choice.stream, interactive: false, recordingNote: note, awayWords: awayWords('camera') });
    setText(this.recLine, note);
    this.recLine.hidden = !note;
    const offline = c.state === 'offline' && !away;
    const smaller = choice.fell && !offline && !away;
    const canMove = isAdmin() && s.ptzEnabled && !offline && !away;
    this.showWord();
    this.rec.hidden = !c.recording || offline || away;
    this.earlier.setAttribute('href', `#/recordings?camera=${encodeURIComponent(c.id)}`);
    this.earlier.hidden = !isAdmin() && !hasRecordings(s.recStatus);
    this.trouble.hidden = !offline;
    this.moveItem.hidden = !canMove;
    if (offline || away) this.sound.hidden = true;

    if (mode === 'tv') {
      if (away !== wasAway) this.showBars();
      setText(this.nameEl, c.name);
      setText(this.clock, formatTime(now()));
      this.pad.hidden = !this.moveMode;
      this.buttons.hidden = this.moveMode;
      setText(this.line, this.moveMode ? 'Arrows turn the camera · OK or Back: stop moving' : smaller ? SMALLER_LINE : '');
      this.line.hidden = !this.moveMode && !smaller;
      if (this.moveMode && !canMove) this.setMoveMode(false);
      return;
    }

    this.smallerLine.hidden = !smaller;
    const leaving = choice.sharpFails && !this.quality.hidden && document.activeElement === this.quality;
    this.quality.hidden = offline || away || choice.sharpFails;
    if (leaving) [...this.controls.children].find((item) => !item.hidden)?.focus();
    this.fullBtn.hidden = offline || away || !fullscreenWorks();
    this.controls.hidden = [...this.controls.children].every((item) => item.hidden);
    if (!canMove && this.padOpen) {
      this.padOpen = false;
      this.moveItem.setPressed(false);
    }
    this.pad.hidden = !this.padOpen;
    this.header.setTitle(c.name);
    const mine = s.events.filter((e) => e.camera === c.id).slice(0, 3);
    this.latest.hidden = !s.eventsLoaded;
    this.latestEmpty.hidden = mine.length > 0;
    this.latestRows.hidden = !mine.length;
    reconcile(this.latestRows, mine, (e) => e.id, () => eventRow(), (row, e) => {
      const words = eventWords(e, s.cameras, s.events, s.camerasLoaded);
      const parts = words.sub.split(' · ');
      const t = eventTarget(e, s.cameras, s.camerasLoaded);
      row.update({ event: e, words: { title: parts[0], sub: parts.slice(1).join(' · ') }, target: t && t.name === 'camera' ? null : t });
    });
  }
}

customElements.define('hc-screen-camera', CameraScreen);
