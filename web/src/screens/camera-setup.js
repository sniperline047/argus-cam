/** Add camera (look for cameras or type an address, check, save, confirm the picture) and Change address. Admins only. */

import { h, icon, reconcile, setText } from '../dom.js';
import { store, api, app, navigate } from '../context.js';
import { refusalMessage } from '../api.js';
import { withCamera } from '../store.js';
import { addBlocked, nameProblem, tidyName, foundList, foundWords, foundTitle, addressWords, addressChangedWords, refusedSaveWords, sameAddressProblem, AWAY_REASON, NAME_HINT, SEARCH_EMPTY, WAIT_WORDS } from '../camera-words.js';
import { button, linkButton, banner, emptyState, valueRow, section, whileBusy, isBusy } from '../components/ui.js';
import { toast } from '../components/feedback.js';
import { cameraTile } from '../components/camera-tile.js';
import { addressCheck, reasonLine, switchOff, setWorking, setPrimary, removeCamera } from '../components/camera-parts.js';
import { SettingsForm } from './settings-forms.js';

/** One camera a search found, as a row to press. */
function foundRow(onPick) {
  const title = h('span', { class: 'row-title' });
  const sub = h('span', { class: 'row-sub' });
  const row = h('button', { type: 'button', class: 'row row-nav found-row' }, h('span', { class: 'row-text' }, title, sub), icon('chevronRight', 'row-chevron'));
  row.update = (f, off) => {
    const w = foundWords(f);
    setText(title, w.title);
    setText(sub, w.sub);
    row.dataset.focusKey = `found-${f.address}`;
    row.setAttribute('aria-label', `${w.title}, address ${w.sub}. Use this camera`);
    row.disabled = !!off;
    row.onclick = () => onPick(f);
  };
  return row;
}

class AddCameraScreen extends SettingsForm {
  get screenClass() { return 'screen-camera-add'; }
  get pageTitle() { return 'Add camera'; }
  get backHref() { return '#/settings/cameras'; }
  get backLabel() { return 'Back to cameras'; }

  build() {
    this.step = 'choose';
    this.found = null;
    this.addedId = null;

    this.searchBtn = button({ label: 'Look for cameras', kind: 'primary', focusKey: 'add-search', onClick: () => this.search() });
    this.manualBtn = button({ label: 'Enter the address', focusKey: 'add-manual', onClick: () => this.enterAddress('') });
    this.chooseReason = reasonLine();
    this.choose = h('div', { class: 'setup-step' },
      h('p', { class: 'page-lead', text: "Argus can look for cameras on your home network, or you can type a camera's address yourself." }),
      h('div', { class: 'setup-actions' }, this.searchBtn, this.manualBtn), this.chooseReason);

    this.foundTitle = h('h2', { class: 'section-title' });
    this.foundRows = h('div', { class: 'card' });
    this.foundSome = h('section', { class: 'section' }, this.foundTitle, this.foundRows, h('p', { class: 'section-note', text: 'Choose the camera to add.' }));
    this.foundNone = h('div', { class: 'card' }, emptyState({ iconName: 'camera', text: SEARCH_EMPTY.text, detail: SEARCH_EMPTY.detail, inCard: true }));
    this.againBtn = button({ label: 'Look again', focusKey: 'add-again', onClick: () => this.search() });
    this.insteadBtn = button({ label: 'Enter the address instead', focusKey: 'add-instead', onClick: () => this.enterAddress('') });
    this.foundReason = reasonLine();
    this.foundStep = h('div', { class: 'setup-step' }, this.foundSome, this.foundNone, h('div', { class: 'setup-actions' }, this.againBtn, this.insteadBtn), this.foundReason);

    this.check = addressCheck({ focusPrefix: 'add', onChange: () => this.update(store.get()) });
    this.nameInput = h('input', { type: 'text', class: 'text-input', id: 'add-name', maxlength: '20', autocomplete: 'off', enterkeyhint: 'done', 'aria-describedby': 'add-name-hint', dataset: { focusKey: 'add-name', hint: 'add-name-hint' } });
    this.nameInput.addEventListener('input', () => this.update(store.get()));
    const nameField = h('div', { class: 'name-edit' }, h('label', { class: 'row-title', for: 'add-name', text: 'Name' }), this.nameInput,
      h('span', { class: 'disabled-reason', id: 'add-name-hint', text: NAME_HINT }));
    this.saveBtn = button({ label: 'Save', kind: 'primary', focusKey: 'add-save', onClick: () => this.save() });
    this.saveReason = reasonLine();
    this.saveBox = h('div', { class: 'setup-actions-box', hidden: true }, h('div', { class: 'setup-actions' }, this.saveBtn), this.saveReason);
    this.startAgain = button({ label: 'Start again', kind: 'quiet', focusKey: 'add-restart', onClick: () => this.restart() });
    this.details = h('div', { class: 'setup-step' },
      section('', this.check.field, nameField),
      h('div', { class: 'setup-actions-box' }, h('div', { class: 'setup-actions' }, this.check.button), this.check.reason),
      this.check.result, this.saveBox);
    this.restartRow = h('div', { class: 'setup-actions' }, this.startAgain);

    this.doneTitle = h('p', { class: 'setup-done-title' });
    this.picture = h('div', { class: 'setup-picture' });
    this.looksRight = button({ label: 'Looks right', kind: 'primary', focusKey: 'add-done', onClick: () => this.finish() });
    this.removeIt = button({ label: 'Remove it', focusKey: 'add-undo', onClick: () => whileBusy([this.removeIt, this.looksRight], () => this.undo()) });
    this.lost = null;
    this.doneShown = h('div', { class: 'setup-step' }, this.doneTitle,
      h('p', { class: 'page-lead', text: 'Check that this is the picture from the right camera.' }),
      this.picture, h('div', { class: 'setup-actions' }, this.looksRight, this.removeIt));
    this.doneGone = emptyState({ iconName: 'cameraOff', text: 'This camera has been removed', action: linkButton({ label: 'See all cameras', href: '#/settings/cameras', focusKey: 'back-to-cameras' }) });
    this.done = h('div', { class: 'setup-step' }, this.doneShown, this.doneGone);

    this.status = h('p', { class: 'setup-status', role: 'status', hidden: true });
    this.problem = banner('error');
    this.content.append(this.choose, this.foundStep, this.details, this.done, this.status, this.problem, this.restartRow);
  }

  say(text) {
    setText(this.status, text || '');
    this.status.hidden = !text;
  }

  /** Shows a step and puts focus on the first thing to do there. */
  go(step) {
    this.step = step;
    this.problem.set('');
    this.header.setTitle(step === 'done' ? 'Camera added' : 'Add camera');
    this.update(store.get());
    const first = { choose: this.searchBtn, found: this.foundRows.firstElementChild || this.againBtn, details: this.check.input, done: this.looksRight }[step];
    if (first && !first.disabled) first.focus();
  }

  restart() {
    this.found = null;
    this.lost = null;
    this.check.setAddress('');
    this.nameInput.value = '';
    this.go('choose');
  }

  enterAddress(address) {
    this.check.setAddress(address);
    this.go('details');
  }

  /** Back steps back inside the flow before it leaves the screen. */
  handleKey(e, kind) {
    if (kind !== 'back' || !this.built || this.saving) return false;
    if (this.step === 'details') {
      this.go(this.found ? 'found' : 'choose');
      return true;
    }
    if (this.step === 'found') {
      this.go('choose');
      return true;
    }
    return false;
  }

  search() {
    return whileBusy([this.searchBtn, this.againBtn], async () => {
      for (const b of [this.searchBtn, this.againBtn]) setWorking(b, true, 'Looking');
      this.problem.set('');
      this.say(WAIT_WORDS.search);
      try {
        this.found = foundList(await api.searchCameras());
        this.say('');
        this.go('found');
      } catch (e) {
        app.failed(e);
        this.say('');
        this.problem.set(refusalMessage(e, 'look for cameras'));
      } finally {
        for (const b of [this.searchBtn, this.againBtn]) setWorking(b, false);
      }
    });
  }

  save() {
    if (!this.check.passed() || nameProblem(this.nameInput.value)) return undefined;
    return whileBusy([this.saveBtn], async () => {
      const address = this.check.address();
      const name = tidyName(this.nameInput.value);
      this.saving = true;
      this.lost = null;
      setWorking(this.saveBtn, true, 'Saving');
      this.problem.set('');
      this.say(WAIT_WORDS.add);
      this.update(store.get());
      try {
        const cam = await api.addCamera(address, name);
        if (cam && cam.id) store.set({ cameras: withCamera(store.get().cameras, cam) });
        await app.refresh('cameras');
        const saved = store.get().cameras.find((c) => (cam && cam.id ? c.id === cam.id : c.address === address));
        this.addedId = saved ? saved.id : null;
        this.addedName = saved ? saved.name : name;
        this.saving = false;
        this.say('');
        if (this.isConnected) this.go('done');
        else if (this.addedId) store.set({ justAdded: this.addedId });
      } catch (e) {
        app.failed(e);
        this.check.refused(e);
        this.say('');
        this.problem.set(refusedSaveWords(refusalMessage(e, 'save the camera'), e, 'The camera was not saved.'));
        if (e.kind === 'network') this.lost = address;
      } finally {
        this.saving = false;
        setWorking(this.saveBtn, false);
        this.update(store.get());
      }
    });
  }

  finish() {
    store.set({ justAdded: null });
    navigate({ name: 'cameras', query: {} }, { replace: true });
  }

  async undo() {
    const c = store.get().cameras.find((x) => x.id === this.addedId);
    if (!c || !(await removeCamera(c, { button: this.removeIt }))) return;
    this.addedId = null;
    store.set({ justAdded: null });
    this.restart();
  }

  /**
   * A save whose answer was lost with the connection is still finished by the hub. When the camera then shows up in
   * the list at the address that was being saved, it is the one just added.
   */
  adoptLost(s) {
    if (!this.lost || this.saving || this.step !== 'details') return false;
    if (this.lost !== this.check.address()) {
      this.lost = null;
      return false;
    }
    const cam = s.cameras.find((c) => c.address === this.lost);
    if (!cam) return false;
    this.lost = null;
    this.addedId = cam.id;
    this.go('done');
    return true;
  }

  /** A camera whose save finished after the screen was left still gets its picture confirmed here. */
  adoptJustAdded(s) {
    if (this.step !== 'choose' || this.saving || !s.justAdded || !s.cameras.some((c) => c.id === s.justAdded)) return false;
    this.addedId = s.justAdded;
    this.go('done');
    return true;
  }

  update(s) {
    if (this.adoptLost(s) || this.adoptJustAdded(s)) return;
    const step = this.step;
    this.choose.hidden = step !== 'choose';
    this.foundStep.hidden = step !== 'found';
    this.details.hidden = step !== 'details';
    this.restartRow.hidden = step !== 'details';
    this.done.hidden = step !== 'done';
    const off = step === 'done' ? '' : addBlocked({ atHome: s.atHome, count: s.cameras.length });

    switchOff(this.chooseReason, [this.searchBtn, this.manualBtn], off);

    const found = this.found || [];
    this.foundSome.hidden = !found.length;
    this.foundNone.hidden = found.length > 0;
    setText(this.foundTitle, foundTitle(found.length));
    reconcile(this.foundRows, found, (f) => f.address, () => foundRow((f) => this.enterAddress(f.address)), (row, f) => row.update(f, off));
    switchOff(this.foundReason, [this.againBtn, this.insteadBtn], off);

    this.check.setOff(off);
    this.check.lock(!!this.saving);
    this.nameInput.readOnly = !!this.saving;
    this.nameInput.disabled = !!off;
    const passed = !!this.check.passed();
    setPrimary(this.check.button, !passed);
    this.saveBox.hidden = !passed;
    switchOff(this.saveReason, [this.saveBtn], passed ? off || nameProblem(this.nameInput.value) : '');
    this.startAgain.disabled = !!this.saving || isBusy(this.check.button);

    const cam = step === 'done' ? s.cameras.find((c) => c.id === this.addedId) : null;
    if (step !== 'done' && !this.tile) return;
    this.doneShown.hidden = !cam;
    this.doneGone.hidden = !!cam;
    if (!cam) {
      this.tile = null;
      this.picture.replaceChildren();
      return;
    }
    setText(this.doneTitle, `${cam.name} was added`);
    if (!this.tile) {
      this.tile = cameraTile({ camera: cam });
      this.picture.replaceChildren(this.tile);
    }
    this.tile.set({ camera: cam, size: 'm', atHome: s.atHome, isAdmin: true, problems: [], stream: cam.sd, interactive: false });
  }
}

customElements.define('hc-screen-camera-add', AddCameraScreen);

class CameraAddressScreen extends SettingsForm {
  get screenClass() { return 'screen-camera-address'; }
  get pageTitle() { return 'Change address'; }
  get backHref() { return `#/settings/cameras/${this.route.id}`; }
  get backLabel() { return 'Back to the camera'; }

  build() {
    this.camera = valueRow({ label: 'Camera' });
    this.now = valueRow({ label: 'Address now' });
    this.check = addressCheck({ label: 'New address', focusPrefix: 'addr', onChange: () => this.update(store.get()),
      reject: (text) => sameAddressProblem(store.get().cameras.find((c) => c.id === this.route.id), text) });
    this.saveBtn = button({ label: 'Save', kind: 'primary', focusKey: 'addr-save', onClick: () => this.save() });
    this.saveReason = reasonLine();
    this.saveBox = h('div', { class: 'setup-actions-box', hidden: true }, h('div', { class: 'setup-actions' }, this.saveBtn), this.saveReason);
    this.status = h('p', { class: 'setup-status', role: 'status', hidden: true });
    this.problem = banner('error');
    this.form = h('div', { class: 'setup-step' },
      section('', this.camera, this.now),
      h('p', { class: 'page-lead', text: 'Use this when the camera is still the same one but has a new address on the home network.' }),
      section('', this.check.field),
      h('div', { class: 'setup-actions-box' }, h('div', { class: 'setup-actions' }, this.check.button), this.check.reason),
      this.check.result, this.saveBox, this.status, this.problem);
    this.missing = emptyState({ iconName: 'cameraOff', text: 'This camera has been removed', action: linkButton({ label: 'See all cameras', href: '#/settings/cameras', focusKey: 'back-to-cameras' }) });
    this.content.append(this.form, this.missing);
  }

  save() {
    if (!this.check.passed()) return undefined;
    const id = this.route.id;
    return whileBusy([this.saveBtn], async () => {
      const address = this.check.address();
      this.saving = true;
      setWorking(this.saveBtn, true, 'Saving');
      this.problem.set('');
      setText(this.status, WAIT_WORDS.address);
      this.status.hidden = false;
      this.update(store.get());
      try {
        const cam = await api.changeCameraAddress(id, address);
        if (cam && cam.id) store.set({ cameras: withCamera(store.get().cameras, cam) });
        await app.refresh('cameras');
        toast(addressChangedWords(store.get().cameras.find((c) => c.id === id) || { ...cam, address }));
        if (this.isConnected) navigate({ name: 'camera-settings', id, query: {} }, { replace: true });
      } catch (e) {
        app.failed(e);
        this.check.refused(e);
        this.problem.set(refusedSaveWords(refusalMessage(e, 'change the address'), e, 'The address was not changed.'));
      } finally {
        this.saving = false;
        this.status.hidden = true;
        setWorking(this.saveBtn, false);
        if (this.isConnected) this.update(store.get());
      }
    });
  }

  update(s) {
    const cam = s.cameras.find((c) => c.id === this.route.id);
    this.missing.hidden = !!cam;
    this.form.hidden = !cam;
    if (!cam) return;
    this.camera.setValue(cam.name);
    this.now.setValue(addressWords(cam));
    const off = s.atHome ? '' : AWAY_REASON;
    this.check.setOff(off);
    this.check.lock(!!this.saving);
    const passed = !!this.check.passed();
    setPrimary(this.check.button, !passed);
    this.saveBox.hidden = !passed;
    switchOff(this.saveReason, [this.saveBtn], passed ? off : '');
  }
}

customElements.define('hc-screen-camera-address', CameraAddressScreen);
