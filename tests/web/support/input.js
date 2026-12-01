/**
 * Presses and taps for tests on the stand-in document. They do what the browser and the page's key handler
 * (app.js `onKey`) do together: a key first goes through `keyAction`, and unless that holds it back, OK presses the
 * focused button.
 */

import { keyAction } from '../../../web/src/keys.js';

function dialogOpen(dom) {
  return !!dom.document.querySelector('dialog[open]');
}

/** OK goes down. `repeat` is true for the presses a held key sends by itself. */
export function okDown(dom, repeat = false) {
  dom.document.fire('keydown', { key: 'Enter', repeat });
  const action = keyAction({ key: 'Enter', dialogOpen: dialogOpen(dom), repeat });
  const el = dom.document.activeElement;
  if (action.type !== 'hold' && el && el.tagName === 'BUTTON') el.click();
}

/** OK comes up. */
export function okUp(dom) {
  dom.document.fire('keyup', { key: 'Enter' });
}

/** One press of OK on whatever has focus. */
export function pressOk(dom) {
  okDown(dom);
  okUp(dom);
}

/** An arrow key inside an open dialog or on the page: only the fact that another key was pressed matters here. */
export function pressArrow(dom, key = 'ArrowUp') {
  dom.document.fire('keydown', { key, repeat: false });
  dom.document.fire('keyup', { key });
}

/** A tap or mouse click on an element at a place on the screen. */
export function tap(dom, el, x, y) {
  dom.document.fire('pointerdown', { clientX: x, clientY: y });
  el.click({ detail: 1, clientX: x, clientY: y });
}

/** The button of the open dialog with these words, or null. */
export function dialogButton(dom, label) {
  return dom.dialog.querySelectorAll('button').find((b) => b.textContent === label) || null;
}
