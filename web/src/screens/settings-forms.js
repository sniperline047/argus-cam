/** Alerts, Recording, the camera list and one camera's settings. Changes show at once and go back with a toast if refused. */

import { h, icon, reconcile, setText } from '../dom.js';
import { store, app, saveSettings, navigate } from '../context.js';
import { cameraSwitchChange, recordingWords, cloudWords, alertsGoNowhere, plainDetail, cameraStorage, holdsWords, nextCapGB, diskNearlyFull, senderName, activityOnlyWords, noCamerasDetail } from '../store.js';
import { formatBytes, formatClockMinutes, parseHHMM, toHHMM } from '../format.js';
import { segmented, pageHeader, section, skeleton, stepperRow, switchRow, valueRow, navRow, emptyState, button, linkButton, banner, whileBusy } from '../components/ui.js';
import { toast } from '../components/feedback.js';
import { addressWords, stateWord, AWAY_REASON } from '../camera-words.js';
import { addCameraAction, reasonLine, switchOff, removeCamera } from '../components/camera-parts.js';

const pending = new Set();

/** Sends a settings change optimistically through the shared saver; `doing` reads like "turn on motion alerts". */
function change(key, delta, doing) {
  pending.add(key);
  return saveSettings(delta, doing).finally(() => {
    pending.delete(key);
    store.set({ pending: { ...store.get().pending, [key]: false } });
  });
}

function onOff(v) {
  return v ? 'on' : 'off';
}

const MODE_NOTES = {
  off: 'Nothing is recorded.',
  always: 'Cameras record all the time. When the space is full, the oldest video is replaced.',
  motion: 'Records a short clip around each motion.',
};

/** A base for settings screens: subscribes, shows skeletons until settings arrive. */
export class SettingsForm extends HTMLElement {
  connectedCallback() {
    this.className = `screen screen-form ${this.screenClass}`;
    this.header = pageHeader({ title: this.pageTitle, backHref: this.backHref || '#/settings', backLabel: this.backLabel || 'Back to settings' });
    this.content = h('div', { class: 'form-body' });
    this.loading = h('div', {}, ...skeleton('row', 4));
    this.paused = banner('info');
    this.paused.setAttribute('role', 'status');
    this.append(this.header, this.paused, this.loading, this.content);
    this.content.hidden = true;
    this.unsub = store.subscribe(() => this.render());
    app.refresh('settings');
    this.render();
  }

  disconnectedCallback() {
    this.unsub();
  }

  render() {
    const s = store.get();
    if (!s.settings || !s.camerasLoaded) return;
    if (!this.built) {
      this.built = true;
      this.build(s);
    }
    this.loading.hidden = true;
    this.content.hidden = false;
    this.paused.set(s.reachable ? '' : "Can't connect to Argus", s.reachable ? '' : 'Changes are paused until it is back.');
    this.content.inert = !s.reachable;
    this.content.classList.toggle('is-paused', !s.reachable);
    this.update(s);
  }
}

/** The recording line for one camera row, from what the server reports. */
function recordingState(s, c) {
  return recordingWords(s.settings, c, s.recStatus, s.atHome, true);
}

/** One switch per camera, the camera's name leading to its own settings; the switches line up in one column. */
function cameraSwitches(container, s, key, verb) {
  reconcile(container, s.cameras, (c) => c.id, (c) => switchRow({ label: c.name, href: `#/settings/cameras/${c.id}`, linkLabel: `Settings for ${c.name}`, focusKey: `${key}-${c.id}`, onChange: (v) => {
    const cur = store.get();
    change(`${key}:${c.id}`, cameraSwitchChange(cur.settings, c.id, key, v), `${v ? 'turn on' : 'turn off'} ${verb} for ${c.name}`);
  } }), (row, c) => {
    row.setLabel(c.name, `Settings for ${c.name}`);
    row.set(!!s.settings.cameras?.[c.id]?.[key], pending.has(`${key}:${c.id}`));
    if (key !== 'recording') return;
    const w = recordingState(s, c);
    row.setSub(['recording', 'waiting', 'motion'].includes(w.state) ? w.text : '');
  });
}

class AlertsScreen extends SettingsForm {
  get screenClass() { return 'screen-alerts'; }
  get pageTitle() { return 'Alerts'; }

  build() {
    this.nowhere = banner('info');
    this.motion = section('Send motion alerts for');
    this.offline = switchRow({ label: 'A camera goes offline', sub: 'And when it comes back', focusKey: 'al-offline', onChange: (v) => change('offline', { problems: { cameraOffline: v } }, `turn ${onOff(v)} offline alerts`) });
    this.problems = section('Send an alert when', this.offline);
    this.motion.hidden = true;
    this.problems.setNote('When cameras drop together because the Wi-Fi is down, you get one alert for all of them.');
    this.quiet = switchRow({ label: 'No motion alerts at night', focusKey: 'al-quiet', onChange: (v) => change('quiet', { quietHours: { enabled: v } }, `turn ${onOff(v)} quiet hours`) });
    const step = (which) => (d) => {
      const q = store.get().settings.quietHours || {};
      const cur = parseHHMM(q[which]) ?? (which === 'from' ? 1320 : 420);
      change(`quiet-${which}`, { quietHours: { [which]: toHHMM(cur + d * 30) } }, 'change quiet hours');
    };
    this.from = stepperRow({ label: 'From', lessLabel: 'Start earlier', moreLabel: 'Start later', focusPrefix: 'q-from', onStep: step('from') });
    this.to = stepperRow({ label: 'Until', lessLabel: 'End earlier', moreLabel: 'End later', focusPrefix: 'q-to', onStep: step('to') });
    this.quietSec = section('Quiet hours', this.quiet, this.from, this.to);
    this.quietSec.setNote('Offline alerts still come at night.');
    this.senderSlot = h('div', { class: 'sender-slot' });
    this.content.append(this.nowhere, this.motion, this.problems, this.quietSec, this.senderSlot);
  }

  update(s) {
    const st = s.settings;
    this.motion.hidden = !s.cameras.length;
    cameraSwitches(this.motion.card, s, 'motionAlerts', 'motion alerts');
    this.offline.set(!!st.problems?.cameraOffline, pending.has('offline'));
    const q = st.quietHours || {};
    const from = parseHHMM(q.from) ?? 1320;
    const to = parseHHMM(q.to) ?? 420;
    this.quiet.set(!!q.enabled, pending.has('quiet'));
    this.quiet.setSub(`${formatClockMinutes(from)} to ${formatClockMinutes(to)}`);
    this.from.hidden = !q.enabled;
    this.to.hidden = !q.enabled;
    this.from.set(formatClockMinutes(from));
    this.to.set(formatClockMinutes(to));
    const nowhere = alertsGoNowhere(st);
    const only = activityOnlyWords();
    this.nowhere.set(nowhere ? only.title : '', nowhere ? only.body : '');
    const senders = s.senders && s.senders.length ? s.senders : [st.alertSender || 'log'];
    const key = `${senders.join()}|${nowhere}`;
    if (this.senderKey !== key) {
      this.senderKey = key;
      this.senderSeg = null;
      if (senders.length > 1) {
        this.senderSeg = segmented({ label: 'Send alerts to', focusPrefix: 'sender', value: st.alertSender, full: true, options: senders.map((v) => ({ value: v, label: v === 'log' ? 'Activity only' : v === 'ntfy' ? 'Phones' : 'Another app' })), onSelect: (v) => change('sender', { alertSender: v }, 'change where alerts go') });
        this.senderSlot.replaceChildren(h('section', { class: 'section' }, h('h2', { class: 'section-title', text: 'Send alerts to' }), this.senderSeg));
      } else if (nowhere) {
        this.senderSlot.replaceChildren();
      } else {
        const sec = section('', valueRow({ label: 'Alerts go to', value: senderName(senders[0]) }));
        if (senders[0] === 'log') sec.setNote(only.body);
        this.senderSlot.replaceChildren(sec);
      }
    }
    if (this.senderSeg) this.senderSeg.select(st.alertSender);
  }
}

customElements.define('hc-screen-alerts', AlertsScreen);

class StorageScreen extends SettingsForm {
  get screenClass() { return 'screen-storage'; }
  get pageTitle() { return 'Recording'; }

  build(s) {
    this.mode = segmented({ label: 'When to record', focusPrefix: 'rec-mode', value: s.settings.recording?.mode || 'off', full: true, options: [
      { value: 'off', label: 'Off' },
      { value: 'always', label: 'Always' },
      { value: 'motion', label: 'Motion only' },
    ], onSelect: (v) => change('mode', { recording: { mode: v } }, 'change when to record') });
    this.modeNote = h('p', { class: 'section-note' });
    this.list = section('Cameras');
    this.cap = stepperRow({ label: 'Total space', lessLabel: 'Less space', moreLabel: 'More space', focusPrefix: 'cap', onStep: (d) => this.stepCap(d) });
    this.meterFill = h('span', { class: 'meter-fill' });
    this.meter = h('div', { class: 'meter', role: 'img' }, this.meterFill);
    this.used = h('span');
    this.free = h('span');
    this.total = h('div', { class: 'storage-total' }, this.meter, h('div', { class: 'storage-total-line' }, this.used, this.free));
    this.perCamera = h('div', { class: 'card', hidden: true });
    this.storageNote = h('p', { class: 'section-note' });
    this.storage = h('section', { class: 'section' }, h('h2', { class: 'section-title', text: 'Storage' }), h('div', { class: 'card' }, this.cap, this.total), this.perCamera, this.storageNote);
    this.cloud = valueRow({ label: 'Cloud backup' });
    this.backup = section('Backup', this.cloud);
    this.uploads = h('p', { class: 'section-note', hidden: true });
    this.backup.append(this.uploads);
    this.content.append(
      h('section', { class: 'section' }, h('h2', { class: 'section-title', text: 'When to record' }), this.mode, this.modeNote),
      this.list, this.storage, this.backup);
    app.refresh('recStatus');
  }

  capGB(s) {
    const r = s.recStatus;
    const fromSettings = Number(s.settings.recording?.capGB);
    if (Number.isFinite(fromSettings) && fromSettings > 0) return fromSettings;
    if (r && Number.isFinite(r.capBytes) && r.capBytes > 0) return Math.round(r.capBytes / 2 ** 30);
    return 20;
  }

  maxGB(s) {
    const r = s.recStatus;
    return r && Number.isFinite(r.maxCapGB) && r.maxCapGB > 0 ? r.maxCapGB : Infinity;
  }

  stepCap(d) {
    const s = store.get();
    const cur = this.capGB(s);
    const next = nextCapGB(cur, d, this.maxGB(s));
    if (next === cur) return;
    change('cap', { recording: { capGB: next } }, 'change the space for recordings').then(() => app.refresh('recStatus'));
  }

  update(s) {
    const st = s.settings;
    const mode = st.recording?.mode || 'off';
    this.mode.select(mode);
    setText(this.modeNote, MODE_NOTES[mode] || '');
    this.list.hidden = !s.cameras.length;
    cameraSwitches(this.list.card, s, 'recording', 'recording');
    this.list.setNote(mode === 'off' ? 'These cameras record when recording is turned on.' : '');

    const r = s.recStatus && !s.recStatus.notSetUp ? s.recStatus : null;
    const cap = this.capGB(s);
    const max = this.maxGB(s);
    this.cap.set(`${cap} GB`, cap > 1, cap < max, cap >= max ? 'This is all the free space on the disk.' : '');
    const cams = r && Array.isArray(r.cameras) ? r.cameras : [];
    const usedBytes = cams.reduce((sum, c) => sum + (Number(c.usedBytes) || 0), 0) || (r && Number(r.usedBytes)) || 0;
    const capBytes = (r && Number(r.capBytes)) || cap * 2 ** 30;
    const pct = Math.min(100, Math.round((usedBytes / capBytes) * 100)) || 0;
    this.meterFill.style.width = `${pct}%`;
    const diskFull = diskNearlyFull(r);
    this.meter.classList.toggle('is-warning', diskFull);
    this.meter.setAttribute('aria-label', `${formatBytes(usedBytes)} of ${formatBytes(capBytes)} used`);
    setText(this.used, `${formatBytes(usedBytes)} of ${formatBytes(capBytes)} used`);
    const freeBytes = r && Number.isFinite(r.diskFreeBytes) ? r.diskFreeBytes : s.system?.stateFreeBytes;
    setText(this.free, freeBytes ? `${formatBytes(freeBytes)} free on the disk` : '');
    this.storageNote.classList.toggle('warn', diskFull);
    setText(this.storageNote, diskFull
      ? 'The disk is full, so recording has stopped. Lower the total space or free space on the disk.'
      : "The space is shared equally between the cameras. When a camera's share is full, its oldest video is replaced.");

    const configured = s.cameras.map((c) => ({ c, st: cameraStorage(r, c.id) })).filter((x) => x.st);
    this.perCamera.hidden = !configured.length;
    reconcile(this.perCamera, configured, ({ c }) => c.id, () => valueRow({ label: '' }), (row, { c, st: cs }) => {
      row.setLabel(c.name);
      const share = Number(cs.shareBytes) || 0;
      row.setValue(holdsWords(cs.holdsSeconds), share ? `${formatBytes(Number(cs.usedBytes) || 0)} of ${formatBytes(share)} used` : '');
    });

    const cw = cloudWords(r);
    this.cloud.setValue(cw.value);
    const why = r && r.cloud === 'error' ? plainDetail(r.cloudDetail) : '';
    this.backup.setNote(why ? `${cw.note} ${why}` : cw.note);
    setText(this.uploads, cw.uploads);
    this.uploads.hidden = !cw.uploads;
  }
}

customElements.define('hc-screen-storage', StorageScreen);

/** One camera in the Cameras list: its name over its address, its state, and the way into its own settings. */
function cameraRow() {
  const title = h('span', { class: 'row-title' });
  const sub = h('span', { class: 'row-sub' });
  const word = h('span');
  const state = h('span', { class: 'status', hidden: true }, h('span', { class: 'dot', 'aria-hidden': 'true' }), word);
  const row = h('a', { href: '#/settings/cameras', class: 'row row-nav camera-row' }, h('span', { class: 'row-text' }, title, sub), state, icon('chevronRight', 'row-chevron'));
  row.update = (c, atHome) => {
    const st = stateWord(c, atHome);
    setText(title, c.name);
    setText(sub, addressWords(c));
    setText(word, st.word);
    state.className = `status status-${st.kind === 'none' ? 'muted' : st.kind}`;
    state.hidden = !st.word;
    row.setAttribute('href', `#/settings/cameras/${c.id}`);
    row.dataset.focusKey = `cam-${c.id}`;
    row.setAttribute('aria-label', `${c.name}, address ${addressWords(c)}${st.word ? `, ${st.word.toLowerCase()}` : ''}`);
  };
  return row;
}

class CamerasScreen extends SettingsForm {
  get screenClass() { return 'screen-cameras'; }
  get pageTitle() { return 'Cameras'; }

  build() {
    this.sec = section('');
    this.none = h('div', { class: 'card' });
    this.add = h('div', { class: 'setup-actions' });
    this.justAdded = navRow({ label: '', sub: 'Check that its picture is from the right camera.', href: '#/settings/cameras/add', focusKey: 'just-added' });
    this.justAddedSec = section('', this.justAdded);
    this.content.append(this.justAddedSec, this.sec, this.none, this.add);
  }

  /** Puts the Add camera button where it belongs (under the list, or in the empty message), rebuilt only when its reason changes. */
  placeAdd(s) {
    const empty = !s.cameras.length;
    const action = addCameraAction({ atHome: s.atHome, count: s.cameras.length });
    const key = `${empty}|${action.dataset.reason}`;
    if (key === this.addKey) return;
    this.addKey = key;
    if (empty) {
      this.add.replaceChildren();
      this.none.replaceChildren(emptyState({ iconName: 'camera', text: 'No cameras yet', detail: noCamerasDetail(true), action, inCard: true }));
    } else {
      this.none.replaceChildren();
      this.add.replaceChildren(action);
    }
  }

  update(s) {
    const empty = !s.cameras.length;
    this.sec.hidden = empty;
    this.none.hidden = !empty;
    this.add.hidden = empty;
    this.placeAdd(s);
    const fresh = s.justAdded && s.cameras.find((c) => c.id === s.justAdded);
    this.justAddedSec.hidden = !fresh;
    if (fresh) this.justAdded.setLabel(`${fresh.name} was just added`);
    reconcile(this.sec.card, s.cameras, (c) => c.id, cameraRow, (row, c) => row.update(c, s.atHome));
  }
}

customElements.define('hc-screen-cameras', CamerasScreen);

class CameraSettingsScreen extends SettingsForm {
  get screenClass() { return 'screen-camera-settings'; }
  get pageTitle() { return 'Camera'; }
  get backHref() { return '#/settings/cameras'; }
  get backLabel() { return 'Back to cameras'; }

  build() {
    const id = this.route.id;
    this.name = valueRow({ label: 'Name' });
    this.order = valueRow({ label: 'Order' });
    this.nameInput = h('input', { type: 'text', class: 'text-input', maxlength: '20', autocomplete: 'off', 'aria-label': 'Camera name', 'aria-describedby': 'cs-name-hint', dataset: { focusKey: 'cs-name' } });
    this.nameSave = button({ label: 'Save', focusKey: 'cs-name-save', onClick: () => this.saveName() });
    this.nameSave.disabled = true;
    this.nameEdit = h('div', { class: 'name-edit' }, h('label', { class: 'row-title', text: 'Name' }), h('div', { class: 'name-edit-row' }, this.nameInput, this.nameSave),
      h('span', { class: 'disabled-reason', id: 'cs-name-hint', text: 'Up to 20 letters. Everyone sees this name.' }));
    this.nameInput.addEventListener('input', () => this.updateSave());
    this.nameInput.addEventListener('keydown', (e) => {
      if (e.key === 'Enter' && !this.nameSave.disabled) this.saveName();
    });
    this.orderStep = stepperRow({ label: 'Order', lessLabel: 'Move earlier in the list', moreLabel: 'Move later in the list', focusPrefix: 'cs-order', onStep: (d) => this.move(d) });
    this.rec = switchRow({ label: 'Recording', focusKey: 'cs-rec', onChange: (v) => change(`recording:${id}`, cameraSwitchChange(store.get().settings, id, 'recording', v), `turn ${onOff(v)} recording`) });
    this.motion = switchRow({ label: 'Motion alerts', focusKey: 'cs-motion', onChange: (v) => change(`motionAlerts:${id}`, cameraSwitchChange(store.get().settings, id, 'motionAlerts', v), `turn ${onOff(v)} motion alerts`) });
    this.moving = valueRow({ label: 'Moving' });
    this.addressSub = h('span', { class: 'row-sub' });
    this.addressWhy = reasonLine();
    this.addressBtn = button({ label: 'Change address', size: 'sm', focusKey: 'cs-address', onClick: () => navigate({ name: 'camera-address', id, query: {} }) });
    this.address = h('div', { class: 'row device-row' }, h('span', { class: 'row-text' }, h('span', { class: 'row-title', text: 'Address' }), this.addressSub, this.addressWhy), this.addressBtn);
    this.removeSub = h('span', { class: 'row-sub' });
    this.removeBtn = button({ label: 'Remove', size: 'sm', focusKey: 'cs-remove', ariaLabel: 'Remove this camera', onClick: () => whileBusy([this.removeBtn], () => this.askRemove()) });
    this.removeRow = h('div', { class: 'row device-row' }, h('span', { class: 'row-text' }, h('span', { class: 'row-title', text: 'Remove this camera' }), this.removeSub), this.removeBtn);
    this.missing = emptyState({ iconName: 'cameraOff', text: 'This camera has been removed', action: linkButton({ label: 'See all cameras', href: '#/settings/cameras', focusKey: 'back-to-cameras' }) });
    this.fixed = section('', this.name, this.order);
    this.fixed.setNote("Names and order can't be changed here yet.");
    this.editCard = section('', this.nameEdit, this.orderStep);
    this.card = h('div', { class: 'form-body' }, this.fixed, this.editCard, section('', this.rec, this.motion), section('', this.address, this.moving), section('', this.removeRow));
    this.content.append(this.card, this.missing);
  }

  editable(s) {
    const cur = s.settings.cameras?.[this.route.id];
    return !!cur && Object.hasOwn(cur, 'name');
  }

  savedName(s = store.get()) {
    const c = s.cameras.find((x) => x.id === this.route.id);
    return (s.settings.cameras?.[this.route.id]?.name || (c && c.name) || '').trim();
  }

  updateSave() {
    const v = this.nameInput.value.trim();
    this.nameSave.disabled = this.busyName || !v || v === this.savedName();
  }

  async saveName() {
    const id = this.route.id;
    const name = this.nameInput.value.trim();
    if (Array.from(name).length < 1 || Array.from(name).length > 20) {
      toast('A name needs 1 to 20 letters.', 'error');
      return;
    }
    this.busyName = true;
    this.updateSave();
    await change(`name:${id}`, cameraSwitchChange(store.get().settings, id, 'name', name), 'rename the camera');
    await app.refresh();
    this.busyName = false;
    this.updateSave();
  }

  /** Asks, then removes this camera and goes back to the list. Not called `remove`: that is the element's own method. */
  async askRemove() {
    const c = store.get().cameras.find((x) => x.id === this.route.id);
    if (!c || !(await removeCamera(c, { button: this.removeBtn }))) return;
    if (this.isConnected) navigate({ name: 'cameras', query: {} }, { replace: true });
  }

  async move(delta) {
    if (this.moving_) return;
    const s = store.get();
    const ids = s.cameras.map((c) => c.id);
    const i = ids.indexOf(this.route.id);
    const j = i + delta;
    if (i < 0 || j < 0 || j >= ids.length) return;
    const orders = ids.map((cid, k) => (Number.isInteger(s.settings.cameras?.[cid]?.order) ? s.settings.cameras[cid].order : k + 1));
    const [mine, theirs] = orders[i] === orders[j] ? [j + 1, i + 1] : [orders[j], orders[i]];
    const cameras = {
      [ids[i]]: cameraSwitchChange(s.settings, ids[i], 'order', mine).cameras[ids[i]],
      [ids[j]]: cameraSwitchChange(s.settings, ids[j], 'order', theirs).cameras[ids[j]],
    };
    this.moving_ = true;
    this.update(store.get());
    await change(`order:${this.route.id}`, { cameras }, 'move the camera in the list');
    await app.refresh();
    this.moving_ = false;
    this.update(store.get());
  }

  update(s) {
    const id = this.route.id;
    const i = s.cameras.findIndex((c) => c.id === id);
    this.missing.hidden = i >= 0;
    this.card.hidden = i < 0;
    if (i < 0) return;
    const c = s.cameras[i];
    const editable = this.editable(s);
    this.header.setTitle(c.name);
    this.fixed.hidden = editable;
    this.editCard.hidden = !editable;
    this.name.setValue(c.name);
    this.order.setValue(`${i + 1} of ${s.cameras.length}`);
    if (editable && document.activeElement !== this.nameInput && !this.busyName) this.nameInput.value = s.settings.cameras[id].name || c.name;
    this.updateSave();
    const busy = !!this.moving_;
    this.orderStep.set(busy ? '…' : `${i + 1} of ${s.cameras.length}`, !busy && i > 0, !busy && i < s.cameras.length - 1, i === 0 ? 'Already first.' : i === s.cameras.length - 1 ? 'Already last.' : '');
    const sw = s.settings.cameras?.[id] || {};
    this.rec.set(!!sw.recording, pending.has(`recording:${id}`));
    const w = recordingState(s, c);
    this.rec.setSub(w.state === 'all-off' ? (sw.recording ? 'Records when recording is turned on' : '') : ['recording', 'waiting', 'motion'].includes(w.state) ? w.text : '');
    this.motion.set(!!sw.motionAlerts, pending.has(`motionAlerts:${id}`));
    setText(this.addressSub, addressWords(c));
    switchOff(this.addressWhy, [this.addressBtn], s.atHome ? '' : AWAY_REASON);
    const bytes = Number(c.recordedBytes);
    setText(this.removeSub, Number.isFinite(bytes) && bytes > 0 ? `Also deletes its recordings (${formatBytes(bytes)}).` : bytes === 0 ? 'It has no recordings.' : 'Also deletes its recordings.');
    this.moving.setValue(s.ptzEnabled ? 'On' : 'Off');
  }
}

customElements.define('hc-screen-camera-settings', CameraSettingsScreen);
