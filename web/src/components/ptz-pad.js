/** The move pad: four buttons around a centre. Used on the phone and, in move mode, on the TV. */

import { h, icon, setText } from '../dom.js';

const DIRS = [
  ['up', 'chevronUp', 'Turn camera up'],
  ['left', 'chevronLeft', 'Turn camera left'],
  ['right', 'chevronRight', 'Turn camera right'],
  ['down', 'chevronDown', 'Turn camera down'],
];

/** Creates a pad. `onMove(direction)` returns a promise; while it runs the pressed button shows it is working. */
export function ptzPad({ onMove, tv = false }) {
  const note = h('p', { class: 'pad-note', 'aria-live': 'polite' });
  const buttons = {};
  const pad = h('div', { class: `pad${tv ? ' pad-tv' : ''}`, role: 'group', 'aria-label': tv ? 'Move the camera. Arrows turn it; OK or Back stops moving.' : 'Move the camera', tabindex: tv ? '-1' : null });
  for (const [dir, ic, label] of DIRS) {
    const b = h('button', { type: 'button', class: `pad-btn pad-${dir}`, 'aria-label': label, dataset: { focusKey: `pad-${dir}` } }, icon(ic));
    if (tv) b.tabIndex = -1;
    b.addEventListener('click', () => press(dir));
    buttons[dir] = b;
    pad.append(b);
  }
  pad.append(h('span', { class: 'pad-centre', text: tv ? 'Move' : '' }));

  async function press(dir) {
    const b = buttons[dir];
    if (b.dataset.busy) return;
    b.dataset.busy = '1';
    b.classList.add('pressed');
    setText(note, '');
    try {
      const msg = await onMove(dir);
      if (msg) setText(note, msg);
    } finally {
      delete b.dataset.busy;
      setTimeout(() => b.classList.remove('pressed'), 150);
    }
  }

  const el = h('div', { class: 'pad-wrap' }, pad, note);
  el.press = press;
  el.setNote = (t) => setText(note, t || '');
  return el;
}
