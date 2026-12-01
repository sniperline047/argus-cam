/** Toasts in a polite live region, and dialogs (questions, and the phone's bottom sheet) on the native dialog element. */

import { h, icon, setChildren } from '../dom.js';
import { focusAfter, focusFirst } from '../focus.js';

let cancelCurrent = null;

const TOAST_MS = 4000;

/** How long after a careful dialog opens its choices take no press, so a double tap never answers it. */
export const SETTLE_MS = 400;

/** How near the tap that opened a dialog another tap still counts as the same place, in pixels. */
export const SAME_PLACE_PX = 48;

const PLACE_MARGIN = SAME_PLACE_PX + 8;

const PLACES = ['', 'dialog-high', 'dialog-low'];

/**
 * Whether a press on a choice of a careful dialog may go through. `opened` is {at, point}: when the dialog opened
 * and where the tap that opened it was (null when a key opened it). `press` is {at, point, repeat}. A press is
 * refused while the dialog has only just opened, while a key is being held down, and when it is a tap in the place
 * of the tap that opened the dialog.
 */
export function pressAllowed(opened, press) {
  if (press.repeat) return false;
  if (press.at - opened.at < SETTLE_MS) return false;
  if (opened.point && press.point && Math.hypot(press.point.x - opened.point.x, press.point.y - opened.point.y) < SAME_PLACE_PX) return false;
  return true;
}

/**
 * Remembers the newest tap or key press, so a dialog knows how it was opened and how a choice was pressed. A press
 * made with a key or by a screen reader has no place; one made while a key is being held down counts as a repeat.
 */
export function createGestures() {
  let last = null;
  return {
    pointer(x, y) {
      last = { point: { x, y }, repeat: false };
    },
    keyDown(repeat) {
      last = { point: null, repeat: !!repeat };
    },
    keyUp() {
      if (last) last = { ...last, repeat: false };
    },
    opening(at) {
      return { at, point: last ? last.point : null };
    },
    press(e, at) {
      const tapped = !!e && e.detail > 0;
      return { at, point: tapped ? { x: e.clientX, y: e.clientY } : null, repeat: !tapped && !!last && last.repeat };
    },
  };
}

/** Whether a point is at least `margin` pixels outside a rectangle. */
export function clearOf(point, rect, margin) {
  return point.x < rect.left - margin || point.x > rect.left + rect.width + margin
    || point.y < rect.top - margin || point.y > rect.top + rect.height + margin;
}

/**
 * Where a careful dialog sits so that none of its choices is under the tap that opened it: "" (the middle),
 * "dialog-high" or "dialog-low". `rectsAt(place)` gives the choices' rectangles with the dialog in that place. The
 * middle is kept when no place is clear; the choices still refuse a tap in the same place.
 */
export function choosePlace(point, rectsAt, margin = PLACE_MARGIN) {
  if (!point) return '';
  for (const place of PLACES) {
    if (rectsAt(place).every((r) => clearOf(point, r, margin))) return place;
  }
  return '';
}

const gestures = createGestures();

if (typeof document !== 'undefined' && document.addEventListener) {
  document.addEventListener('pointerdown', (e) => gestures.pointer(e.clientX, e.clientY), true);
  document.addEventListener('keydown', (e) => gestures.keyDown(e.repeat), true);
  document.addEventListener('keyup', () => gestures.keyUp(), true);
}

/** Shows a short message for 4 seconds. kind: success or error. */
export function toast(message, kind = 'success') {
  const host = document.getElementById('toasts');
  if (!host) return;
  const t = h('div', { class: `toast toast-${kind}` }, kind === 'error' ? icon('alert') : null, h('span', { text: message }));
  host.append(t);
  setTimeout(() => {
    t.classList.add('toast-leaving');
    setTimeout(() => t.remove(), 200);
  }, TOAST_MS);
}

/**
 * Opens the dialog with content built by `build(close, mayPress)`. `sheet` makes it a bottom sheet on the phone.
 * Resolves with the value given to `close(value)`, or null when cancelled (Back, Escape). `build` returns {nodes,
 * focus, guarded}: `focus` is the element to focus first, `guarded` the choices that change something. A guarded
 * choice asks `mayPress(event)` before it closes the dialog, and the dialog moves up or down so that no guarded
 * choice opens under the tap that opened it.
 */
export function openDialog({ build, labelledBy, describedBy, sheet = false, wide = false, onClose }) {
  const dlg = document.getElementById('dialog');
  if (cancelCurrent) cancelCurrent();
  return new Promise((resolve) => {
    const before = document.activeElement;
    const beforeRect = before && before !== document.body ? before.getBoundingClientRect() : null;
    const opened = gestures.opening(Date.now());
    let done = false;
    const finish = (v) => {
      if (done) return;
      done = true;
      cancelCurrent = null;
      if (onClose) onClose();
      dlg.close();
      dlg.className = 'dialog';
      resolve(v);
      if (before && before.isConnected && before !== document.body && before.id !== 'screen') before.focus();
      else if (!focusAfter(before, beforeRect)) focusFirst(document.getElementById('screen'));
    };
    cancelCurrent = () => finish(null);
    const { nodes, focus, guarded = [] } = build(finish, (e) => pressAllowed(opened, gestures.press(e, Date.now())));
    const base = `dialog${sheet ? ' sheet' : ''}${wide ? ' dialog-wide' : ''}`;
    dlg.className = base;
    setChildren(dlg, nodes);
    dlg.setAttribute('aria-labelledby', labelledBy);
    if (describedBy) dlg.setAttribute('aria-describedby', describedBy);
    else dlg.removeAttribute('aria-describedby');
    dlg.oncancel = (e) => {
      e.preventDefault();
      finish(null);
    };
    dlg.showModal();
    if (guarded.length) {
      const at = (place) => `${base}${place ? ` ${place}` : ''}`;
      dlg.className = at(choosePlace(opened.point, (place) => {
        dlg.className = at(place);
        return guarded.map((b) => b.getBoundingClientRect());
      }));
    }
    if (focus) focus.focus();
  });
}

/**
 * Asks a question in a modal dialog. `choices` is [{label, value, kind}]. Resolves with the chosen value, or null when
 * cancelled (Back, Escape or the cancel button). With more than one choice the buttons stack. `facts` is
 * [{label, value}], shown between the title and the body (what tells the thing asked about apart).
 *
 * `careful` is for questions whose answer changes who has access: the dialog opens with Cancel focused, so OK
 * pressed again, held down, or a second tap in the same place never answers it. The answer needs its own act: a
 * move and then OK, or a tap somewhere else, after the dialog has settled.
 */
export function ask({ title, body, facts = [], choices, cancelLabel = 'Cancel', careful = false }) {
  const said = [facts.length ? 'dialog-facts' : '', body ? 'dialog-body' : ''].filter(Boolean).join(' ');
  return openDialog({
    labelledBy: 'dialog-title',
    describedBy: said,
    build(close, mayPress) {
      const buttons = choices.map((c) => h('button', { type: 'button', class: `btn btn-${c.kind || 'secondary'}`, on: { click: (e) => {
        if (!careful || mayPress(e)) close(c.value);
      } } }, h('span', { class: 'btn-label', text: c.label })));
      const cancel = h('button', { type: 'button', class: 'btn btn-secondary', on: { click: () => close(null) } }, h('span', { class: 'btn-label', text: cancelLabel }));
      const stack = choices.length > 1;
      return {
        nodes: [
          h('h2', { class: 'dialog-title', id: 'dialog-title', text: title }),
          facts.length ? h('dl', { class: 'dialog-facts', id: 'dialog-facts' }, ...facts.map((f) => h('div', { class: 'dialog-fact' }, h('dt', { text: f.label }), h('dd', { text: f.value })))) : null,
          body ? h('p', { class: 'dialog-body', id: 'dialog-body', text: body }) : null,
          h('div', { class: `dialog-actions${stack ? ' dialog-actions-stack' : ''}` }, ...buttons, cancel),
        ],
        focus: careful ? cancel : buttons[0],
        guarded: careful ? buttons : [],
      };
    },
  });
}

/**
 * A yes/no confirmation of something that changes who has access. Resolves true only when confirmed. It is always
 * careful (see `ask`). A destructive confirmation is filled red.
 */
export async function confirmAction({ title, body, facts, confirm, danger = false }) {
  return (await ask({ title, body, facts, careful: true, choices: [{ label: confirm, value: true, kind: danger ? 'danger-fill' : 'primary' }] })) === true;
}

/** Closes the open dialog as if it was cancelled (the remote's Back, Escape or Backspace). */
export function cancelDialog() {
  if (cancelCurrent) cancelCurrent();
}

/** Whether a dialog is open. */
export function dialogOpen() {
  return !!document.querySelector('dialog[open]');
}
