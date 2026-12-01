/** Activity rows for every event kind; selected ("Playing now") and focused. */

import { h, icon, setText, setAttr } from '../dom.js';
import { build } from '../router.js';

const THUMB = { motion: 'play', offline: 'cameraOff', online: 'camera', router_down: 'wifiOff', router_up: 'router', disk_low: 'storage', disk_ok: 'storage', recording_problem: 'alert', recording_ok: 'camera', camera_added: 'camera', camera_changed: 'camera', camera_removed: 'cameraOff' };

/** Creates an event row. `row.update({event, title, sub, target, selected})` keeps the same node for focus. */
export function eventRow() {
  const thumbIcon = h('span', { class: 'event-thumb', 'aria-hidden': 'true' });
  const title = h('span', { class: 'event-title' });
  const sub = h('span', { class: 'event-sub' });
  const row = h('a', { class: 'event-row' }, thumbIcon, h('span', { class: 'event-text' }, title, sub), icon('chevronRight', 'event-chevron'));
  row.update = ({ event, words, target, selected, focusKey }) => {
    const kind = event.kind;
    const glyph = kind === 'motion' && event.recorded !== true && (event.recorded === false || (target && target.name === 'camera')) ? 'camera' : THUMB[kind] || 'bell';
    if (row.dataset.glyph !== glyph) {
      row.dataset.kind = kind;
      row.dataset.glyph = glyph;
      thumbIcon.replaceChildren(icon(glyph));
    }
    setText(title, words.title);
    setText(sub, selected ? 'Playing now' : words.sub);
    setAttr(row, 'data-focus-key', focusKey || `event-${event.id}`);
    setAttr(row, 'aria-current', selected ? 'true' : null);
    if (target) {
      setAttr(row, 'href', build(target));
      row.removeAttribute('tabindex');
      row.classList.remove('event-static');
    } else {
      row.removeAttribute('href');
      setAttr(row, 'tabindex', '0');
      row.classList.add('event-static');
    }
  };
  return row;
}
