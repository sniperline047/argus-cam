/** Parts shared by the screens that add, change and remove cameras: the Add camera button, the address check, removing. */

import { h, icon, setText, setAttr } from '../dom.js';
import { store, api, app } from '../context.js';
import { refusalMessage } from '../api.js';
import { withoutCamera } from '../store.js';
import { addBlocked, addressProblem, cleanAddress, checkLines, checkPassed, checkTitle, sharpNote, hardwareLine, removeWords, ADDRESS_HINT, WAIT_WORDS } from '../camera-words.js';
import { button, linkButton, banner, setBusy, isBusy } from './ui.js';
import { confirmAction, toast } from './feedback.js';

let uid = 0;

/**
 * The Add camera button: a link to the Add camera screen, or, when a camera cannot be added now (Argus is away from
 * home, or the list is full), the button switched off with the reason under it. `el.dataset.reason` holds the
 * reason, so a screen can tell when to build it again.
 */
export function addCameraAction({ atHome = true, count = 0, kind = 'primary', focusKey = 'add-camera' } = {}) {
  const reason = addBlocked({ atHome, count });
  const el = reason
    ? button({ label: 'Add camera', kind, focusKey, disabledReason: reason })
    : linkButton({ label: 'Add camera', href: '#/settings/cameras/add', kind, focusKey });
  el.dataset.reason = reason;
  return el;
}

/** A line under a control that says why it is switched off; hidden while there is nothing to say. */
export function reasonLine() {
  return h('span', { class: 'disabled-reason', id: `off-${++uid}`, hidden: true });
}

/** Switches controls off with one visible reason (or back on with an empty one), and ties the reason to each. */
export function switchOff(line, controls, reason) {
  setText(line, reason || '');
  line.hidden = !reason;
  for (const c of controls) {
    c.disabled = !!reason;
    setAttr(c, 'aria-describedby', reason ? line.id : c.dataset.hint || null);
  }
}

/** Shows a button as working under other words ("Checking"), then back under its own. */
export function setWorking(b, working, words) {
  const label = b.querySelector('.btn-label');
  if (!b.dataset.label) b.dataset.label = label.textContent;
  setBusy(b, working);
  setText(label, working ? words : b.dataset.label);
}

/** Makes a button the screen's one primary button, or an ordinary one. */
export function setPrimary(b, on) {
  b.classList.toggle('btn-primary', on);
  b.classList.toggle('btn-secondary', !on);
}

/**
 * The address box with Check and what the check found. Returns the parts, for the screen to place: `field` (label,
 * box and hint), `button` (Check), `reason` (why Check is off) and `result` (the three checks). `address()` is what
 * is typed, tidied; `passed()` is the passing answer for exactly that address, or null; `setAddress(text)` fills
 * the box; `setOff(reason)` switches the box and Check off with a visible reason; `lock(on)` stops typing while
 * something is being saved; `refused(err)` shows a refusal that came with its checks; `clear()` forgets the answer.
 * `onChange` is called whenever what `passed()` would say may have changed. `reject(text)` may give a sentence for
 * an address this screen will not send to the hub.
 */
export function addressCheck({ label = 'Address', focusPrefix, onChange = () => {}, reject = () => '' }) {
  const id = `addr-${++uid}`;
  const input = h('input', { type: 'text', class: 'text-input', id, inputmode: 'decimal', autocomplete: 'off', autocapitalize: 'off', spellcheck: 'false', enterkeyhint: 'go', maxlength: '24',
    'aria-describedby': `${id}-hint`, dataset: { focusKey: `${focusPrefix}-address`, hint: `${id}-hint` } });
  const hint = h('span', { class: 'disabled-reason', id: `${id}-hint`, text: ADDRESS_HINT });
  const field = h('div', { class: 'name-edit' }, h('label', { class: 'row-title', for: id, text: label }), input, hint);
  const check = button({ label: 'Check', kind: 'primary', focusKey: `${focusPrefix}-check` });
  const reason = reasonLine();
  const refusal = banner('error');
  const title = h('p', { class: 'check-title' });
  const list = h('ul', { class: 'check-list' });
  const hardware = h('p', { class: 'check-extra' });
  const sharp = h('p', { class: 'check-extra' });
  const found = h('div', { class: 'check-found', hidden: true }, title, list, hardware, sharp);
  const working = h('p', { class: 'setup-status', hidden: true, text: WAIT_WORDS.check });
  const result = h('div', { class: 'check-result', role: 'status' }, working, refusal, found);

  let answer = null;
  let answerFor = '';
  let off = '';
  let locked = false;

  function problem(text) {
    setText(hint, text || ADDRESS_HINT);
    hint.classList.toggle('field-problem', !!text);
    setAttr(input, 'aria-invalid', text ? 'true' : null);
  }

  function show(res, address) {
    answer = res;
    answerFor = address;
    found.hidden = !res;
    if (!res) return;
    setText(title, checkTitle(res));
    list.replaceChildren(...checkLines(res).map((l) => h('li', { class: `check-line ${l.ok ? 'is-ok' : l.skipped ? 'is-skipped' : 'is-failed'}` },
      icon(l.ok ? 'check' : l.skipped ? 'minus' : 'alert'), h('span', { class: 'check-words', text: l.text }))));
    const hw = hardwareLine(res);
    setText(hardware, hw);
    hardware.hidden = !hw;
    const note = sharpNote(res);
    setText(sharp, note);
    sharp.hidden = !note;
  }

  const parts = {
    field,
    input,
    button: check,
    reason,
    result,
    address: () => cleanAddress(input.value),
    passed: () => (answer && checkPassed(answer) && answerFor === cleanAddress(input.value) ? answer : null),
    setAddress(text) {
      input.value = text || '';
      parts.clear();
    },
    setOff(why) {
      off = why || '';
      switchOff(reason, [input, check], off);
    },
    lock(on) {
      locked = !!on;
      input.readOnly = locked || isBusy(check);
    },
    refused(err) {
      const checks = err && err.data && Array.isArray(err.data.checks) ? err.data.checks : null;
      if (checks) show({ ok: false, checks }, cleanAddress(input.value));
    },
    clear() {
      show(null, '');
      refusal.set('');
      problem('');
    },
  };

  async function run() {
    if (isBusy(check) || off || locked) return;
    const wrong = addressProblem(input.value) || reject(input.value);
    refusal.set('');
    if (wrong) {
      show(null, '');
      problem(wrong);
      input.focus();
      onChange();
      return;
    }
    const address = cleanAddress(input.value);
    input.value = address;
    problem('');
    show(null, '');
    setWorking(check, true, 'Checking');
    input.readOnly = true;
    working.hidden = false;
    onChange();
    try {
      show(await api.testCamera(address), address);
    } catch (e) {
      app.failed(e);
      refusal.set(refusalMessage(e, 'check the camera'));
      parts.refused(e);
    } finally {
      setWorking(check, false);
      working.hidden = true;
      input.readOnly = locked;
      onChange();
    }
  }

  check.addEventListener('click', run);
  input.addEventListener('keydown', (e) => {
    if (e.key === 'Enter' && !e.repeat) run();
  });
  input.addEventListener('input', () => {
    if (hint.classList.contains('field-problem')) problem('');
    if (answer && answerFor !== cleanAddress(input.value)) show(null, '');
    refusal.set('');
    onChange();
  });
  return parts;
}

/**
 * Removes a camera after asking in the careful question (it opens on Cancel and says what else is deleted). Resolves
 * true when the camera is gone; the list is read again at once. A refusal shows the hub's own sentence. `button`,
 * the one that was pressed, reads "Removing" while the hub works.
 */
export async function removeCamera(camera, { button: pressed = null } = {}) {
  const words = removeWords(camera);
  if (!(await confirmAction({ title: words.title, facts: words.facts, body: words.body, confirm: words.confirm, danger: words.danger }))) return false;
  if (pressed) setWorking(pressed, true, 'Removing');
  try {
    try {
      await api.removeCamera(camera.id);
    } catch (e) {
      app.failed(e);
      if (e.kind !== 'notFound') {
        toast(refusalMessage(e, `remove ${camera.name}`), 'error');
        return false;
      }
    }
    store.set({ cameras: withoutCamera(store.get().cameras, camera.id) });
    toast(words.done);
    await app.refresh('cameras');
    return true;
  } finally {
    if (pressed) setWorking(pressed, false);
  }
}
