/** Building blocks shared by the screens: buttons, segmented controls, switches, rows, banners, empty states, headers. */

import { h, icon, setText, setAttr } from '../dom.js';

let uid = 0;

/**
 * A button. kind: primary, secondary, quiet, danger, danger-fill; size: sm (32), lg (44) or the default 40. With
 * `disabledReason` it is disabled and the reason is shown as visible text under it (the returned element is then a
 * wrapper holding both).
 */
export function button({ label, kind = 'secondary', size, iconName, onClick, ariaLabel, cls = '', focusKey, disabledReason }) {
  const b = h('button', { type: 'button', class: buttonClass(kind, size, cls), 'aria-label': ariaLabel, dataset: focusKey ? { focusKey } : undefined, on: onClick ? { click: onClick } : undefined },
    iconName ? icon(iconName) : null, label ? h('span', { class: 'btn-label', text: label }) : null);
  if (!disabledReason) return b;
  b.disabled = true;
  const id = `why-${++uid}`;
  b.setAttribute('aria-describedby', id);
  return h('span', { class: 'btn-with-reason' }, b, h('span', { class: 'disabled-reason', id, text: disabledReason }));
}

function buttonClass(kind, size, cls) {
  return ['btn', size === 'sm' ? 'btn-sm' : `btn-${kind}`, size === 'lg' ? 'btn-lg' : '', cls].filter(Boolean).join(' ');
}

/** A link that looks like a button, named for what it does. */
export function linkButton({ label, href, kind = 'secondary', size, iconName, cls = '', focusKey }) {
  return h('a', { href, class: buttonClass(kind, size, cls), dataset: focusKey ? { focusKey } : undefined },
    iconName ? icon(iconName) : null, h('span', { class: 'btn-label', text: label }));
}

/**
 * The Button's loading state: shows the button as busy without changing its size or taking focus away from it.
 * While busy, presses are ignored by `whileBusy`.
 */
export function setBusy(b, busy) {
  setAttr(b, 'aria-busy', busy ? 'true' : null);
  setAttr(b, 'aria-disabled', busy ? 'true' : null);
}

/** Whether a button is in its loading state. */
export function isBusy(b) {
  return !!b && b.getAttribute('aria-busy') === 'true';
}

/**
 * Runs an action with buttons in their loading state from the press until it has finished (its confirmation and its
 * request); a press on any of them meanwhile does nothing.
 */
export async function whileBusy(buttons, run) {
  if (buttons.some(isBusy)) return;
  for (const b of buttons) setBusy(b, true);
  try {
    await run();
  } finally {
    for (const b of buttons) setBusy(b, false);
  }
}

/**
 * A segmented control: one choice among a few short options, in one bordered group. `full` stretches it to the
 * gutter (equal segments); `scroll` lets a long row scroll sideways. Returns the group with `select(value)`,
 * `setDisabled(reason)` and `append(node)` for an extra segment (such as "Pick another day").
 */
export function segmented({ label, options, value, onSelect, focusPrefix, full = false, scroll = false }) {
  const group = h('div', { class: `segmented${full ? ' segmented-full' : ''}${scroll ? ' segmented-scroll' : ''}`, role: 'radiogroup', 'aria-label': label });
  const segs = options.map((o) => {
    const b = h('button', { type: 'button', role: 'radio', class: 'segment', 'aria-checked': 'false', dataset: { value: o.value, focusKey: `${focusPrefix || label}-${o.value}` } },
      h('span', { class: 'segment-label', text: o.label }));
    b.addEventListener('click', () => {
      if (b.getAttribute('aria-checked') === 'true') return;
      group.select(o.value, false);
      onSelect(o.value);
    });
    return b;
  });
  group.append(...segs);
  if (scroll) {
    const fade = () => group.classList.toggle('fade-end', group.scrollLeft + group.clientWidth < group.scrollWidth - 2);
    group.addEventListener('scroll', fade, { passive: true });
    group.addEventListener('focusin', (e) => {
      if (e.target.classList && e.target.classList.contains('segment')) e.target.scrollIntoView({ block: 'nearest', inline: 'nearest' });
    });
    group.fade = fade;
    requestAnimationFrame(fade);
  }
  let shown = null;
  group.select = (v, scrollTo = true) => {
    const changed = String(v) !== shown;
    shown = String(v);
    for (const s of segs) {
      const on = s.dataset.value === String(v);
      setAttr(s, 'aria-checked', on ? 'true' : 'false');
      if (on && changed && scrollTo && scroll && s.offsetParent) s.scrollIntoView({ block: 'nearest', inline: 'nearest' });
    }
  };
  group.setDisabled = (reason) => {
    for (const s of segs) s.disabled = !!reason;
  };
  group.select(value);
  const wrap = scroll ? h('div', { class: 'segmented-wrap' }, group) : group;
  if (wrap !== group) {
    wrap.select = group.select;
    wrap.setDisabled = group.setDisabled;
    wrap.group = group;
  }
  return wrap;
}

/**
 * A list of choices, one per row, for options that need a sentence each. One selection mark: a ring with a dot.
 * `el.select(value)`; `onSelect(value)` on a press.
 */
export function radioList({ label, options, value, onSelect, focusPrefix }) {
  const el = h('div', { class: 'card radio-list', role: 'radiogroup', 'aria-label': label });
  const rows = options.map((o) => {
    const r = h('button', { type: 'button', role: 'radio', class: 'row radio-row', dataset: { value: o.value, focusKey: `${focusPrefix}-${o.value}` } },
      h('span', { class: 'radio-mark', 'aria-hidden': 'true' }),
      h('span', { class: 'row-text' }, h('span', { class: 'row-title', text: o.label }), o.sub ? h('span', { class: 'row-sub', text: o.sub }) : null));
    r.addEventListener('click', () => {
      el.select(o.value);
      onSelect(o.value);
    });
    return r;
  });
  el.append(...rows);
  el.select = (v) => {
    for (const r of rows) setAttr(r, 'aria-checked', r.dataset.value === String(v) ? 'true' : 'false');
  };
  el.select(value);
  return el;
}

/**
 * A switch row: label (or a link to more settings when `href` is given), optional subtitle and the switch on the
 * row's trailing edge. The TV adds the word On or Off. `row.set(checked, pending)` updates it.
 */
export function switchRow({ label, sub, checked, onChange, focusKey, href, linkLabel }) {
  const id = `sw-${++uid}`;
  const word = h('span', { class: 'switch-word', 'aria-hidden': 'true' });
  const sw = h('button', { type: 'button', role: 'switch', class: 'switch', 'aria-labelledby': id, dataset: focusKey ? { focusKey } : undefined },
    h('span', { class: 'switch-track', 'aria-hidden': 'true' }, h('span', { class: 'switch-thumb' })));
  const subEl = h('span', { class: 'row-sub' });
  const whyId = `${id}-why`;
  const why = h('span', { class: 'disabled-reason', id: whyId, hidden: true });
  const titleText = h('span', { id, text: label });
  const title = href
    ? h('a', { href, class: 'row-title row-title-link', 'aria-label': linkLabel || label, dataset: focusKey ? { focusKey: `${focusKey}-open` } : undefined }, titleText, icon('chevronRight'))
    : h('span', { class: 'row-title' }, titleText);
  const row = h('div', { class: 'row row-switch' }, h('span', { class: 'row-text' }, title, subEl, why), word, sw);
  row.setDisabled = (reason) => {
    sw.disabled = !!reason;
    setText(why, reason || '');
    why.hidden = !reason;
    setAttr(sw, 'aria-describedby', reason ? whyId : null);
    row.classList.toggle('row-disabled', !!reason);
  };
  sw.addEventListener('click', () => onChange(sw.getAttribute('aria-checked') !== 'true'));
  row.set = (on, pending) => {
    setAttr(sw, 'aria-checked', on ? 'true' : 'false');
    setText(word, on ? 'On' : 'Off');
    setAttr(row, 'data-pending', pending ? 'true' : null);
  };
  row.setLabel = (text, aria) => {
    setText(titleText, text);
    if (href) setAttr(title, 'aria-label', aria || text);
  };
  row.setSub = (text) => {
    setText(subEl, text || '');
    subEl.hidden = !text;
  };
  row.setSub(sub);
  row.set(checked);
  return row;
}

/** A navigation row with a chevron. `row.setSub(text, warn)` updates the subtitle. */
export function navRow({ label, sub, href, focusKey, warn }) {
  const subEl = h('span', { class: 'row-sub' });
  const titleEl = h('span', { class: 'row-title', text: label });
  const row = h('a', { href, class: 'row row-nav', dataset: focusKey ? { focusKey } : undefined },
    h('span', { class: 'row-text' }, titleEl, subEl), icon('chevronRight', 'row-chevron'));
  row.setSub = (text, isWarn) => {
    setText(subEl, text || '');
    subEl.classList.toggle('warn', !!isWarn);
    subEl.hidden = !text;
  };
  row.setLabel = (text) => setText(titleEl, text);
  row.setSub(sub, warn);
  return row;
}

/** A key-value row: label on the left, the value on the trailing edge; a long value moves under the label. */
export function valueRow({ label, value, sub }) {
  const valueEl = h('span', { class: 'row-value' });
  const subEl = h('span', { class: 'row-sub' });
  const titleEl = h('span', { class: 'row-title', text: label });
  const row = h('div', { class: 'row row-kv' }, h('span', { class: 'row-text' }, titleEl, subEl), valueEl);
  row.setValue = (v, s) => {
    setText(valueEl, v || '');
    setText(subEl, s || '');
    subEl.hidden = !s;
  };
  row.setLabel = (text) => setText(titleEl, text);
  row.setValue(value, sub);
  return row;
}

/**
 * A stepper: one bordered group [− value +]. `onStep(delta)`; `el.set(text, canDown, canUp, reason)` shows why a
 * button is off, as text under it.
 */
export function stepper({ label, onStep, lessLabel, moreLabel, focusPrefix }) {
  const value = h('span', { class: 'stepper-value', 'aria-live': 'polite' });
  const reasonId = `why-${++uid}`;
  const reason = h('span', { class: 'disabled-reason', id: reasonId, hidden: true });
  const less = h('button', { type: 'button', class: 'stepper-btn', 'aria-label': lessLabel, dataset: { focusKey: `${focusPrefix}-less` }, on: { click: () => onStep(-1) } }, icon('minus'));
  const more = h('button', { type: 'button', class: 'stepper-btn', 'aria-label': moreLabel, dataset: { focusKey: `${focusPrefix}-more` }, on: { click: () => onStep(1) } }, icon('plus'));
  const el = h('div', { class: 'stepper-wrap' }, h('div', { class: 'stepper', role: 'group', 'aria-label': label }, less, value, more), reason);
  el.set = (text, canDown = true, canUp = true, why = '') => {
    setText(value, text);
    less.disabled = !canDown;
    more.disabled = !canUp;
    setText(reason, why);
    reason.hidden = !why;
    for (const b of [less, more]) setAttr(b, 'aria-describedby', b.disabled && why ? reasonId : null);
  };
  return el;
}

/** A row holding a label on the left and a stepper on the trailing edge. */
export function stepperRow({ label, sub, ...opts }) {
  const st = stepper({ label, ...opts });
  const subEl = h('span', { class: 'row-sub', text: sub || '', hidden: !sub });
  const row = h('div', { class: 'row row-stepper' }, h('span', { class: 'row-text' }, h('span', { class: 'row-title', text: label }), subEl), st);
  row.set = st.set;
  row.setSub = (text) => {
    setText(subEl, text || '');
    subEl.hidden = !text;
  };
  return row;
}

const BANNER_ICON = { info: 'info', warning: 'alert', error: 'alert' };

/** A banner: info, warning or error. `el.set(title, detail)`; hidden when title is empty. */
export function banner(kind = 'warning') {
  const title = h('span', { class: 'banner-title' });
  const detail = h('span', { class: 'banner-detail' });
  const el = h('div', { class: `banner banner-${kind}`, role: kind === 'error' ? 'alert' : null },
    icon(BANNER_ICON[kind] || 'alert'), h('span', { class: 'banner-text' }, title, detail));
  el.set = (t, d) => {
    setText(title, t || '');
    setText(detail, d || '');
    detail.hidden = !d;
    el.hidden = !t;
  };
  el.set('');
  return el;
}

/** An empty state: icon, a short title, an optional sentence and action. `inCard` lays it out inside a card. */
export function emptyState({ iconName = 'clock', text, detail, action, inCard = false }) {
  const actions = Array.isArray(action) ? action.filter(Boolean) : action ? [action] : [];
  return h('div', { class: `empty${inCard ? ' empty-in-card' : ''}` }, icon(iconName, 'empty-icon'), h('p', { class: 'empty-text', text }),
    detail ? h('p', { class: 'empty-detail', text: detail }) : null,
    actions.length ? h('div', { class: 'empty-actions' }, ...actions) : null);
}

/** Skeleton blocks that hold the space of what will load. */
export function skeleton(kind, count = 1) {
  return Array.from({ length: count }, () => h('div', { class: `skeleton skeleton-${kind}`, 'aria-hidden': 'true' }));
}

/** A page header: optional back button whose glyph sits on the gutter, the title, and optional trailing items. */
export function pageHeader({ title, backHref, backLabel, trailing }) {
  const t = h('h1', { class: 'page-title', text: title });
  const el = h('header', { class: 'page-header' },
    backHref ? h('a', { href: backHref, class: 'back-link', 'aria-label': backLabel || 'Back', dataset: { focusKey: 'back' } }, icon('chevronLeft')) : null,
    t, trailing ? h('div', { class: 'header-trailing' }, trailing) : null);
  el.setTitle = (text) => setText(t, text);
  return el;
}

/**
 * A titled section: an optional caps heading, one card holding `body`, and an optional footer note aligned with the
 * card's text. `section.note` is the note element (hidden while empty).
 */
export function section(title, ...body) {
  const note = h('p', { class: 'section-note', hidden: true });
  const card = h('div', { class: 'card' }, ...body);
  const el = h('section', { class: 'section' }, title ? h('h2', { class: 'section-title', text: title }) : null, card, note);
  el.card = card;
  el.note = note;
  el.setNote = (text, warn = false) => {
    setText(note, text || '');
    note.hidden = !text;
    note.classList.toggle('warn', !!warn);
  };
  return el;
}

/**
 * One item of the camera control row: the current value (or a glyph) over a caption. `item.setValue(text)` changes
 * the value; `item.setBusy(true)` shows "…" in the same width.
 */
export function controlItem({ value, glyph, caption, href, onClick, focusKey, ariaLabel, pressed }) {
  const valueEl = glyph ? h('span', { class: 'control-glyph' }, icon(glyph)) : h('span', { class: 'control-value', text: value || '' });
  const capEl = h('span', { class: 'control-caption', text: caption });
  const el = href
    ? h('a', { href, class: 'control-item', dataset: focusKey ? { focusKey } : undefined, 'aria-label': ariaLabel }, valueEl, capEl)
    : h('button', { type: 'button', class: 'control-item', dataset: focusKey ? { focusKey } : undefined, 'aria-label': ariaLabel, 'aria-pressed': pressed === undefined ? null : String(!!pressed) }, valueEl, capEl);
  if (onClick) el.addEventListener('click', () => {
    if (el.getAttribute('aria-busy') === 'true') return;
    onClick();
  });
  let current = value || '';
  el.setValue = (text) => {
    current = text;
    if (el.getAttribute('aria-busy') !== 'true') setText(valueEl, text);
  };
  el.setBusy = (busy) => {
    setAttr(el, 'aria-busy', busy ? 'true' : null);
    if (!glyph) setText(valueEl, busy ? '…' : current);
  };
  el.setPressed = (on) => setAttr(el, 'aria-pressed', on ? 'true' : 'false');
  el.setCaption = (text) => setText(capEl, text);
  el.setLabel = (text) => setAttr(el, 'aria-label', text);
  return el;
}

/** The row of camera controls. */
export function controlRow(label, ...items) {
  return h('div', { class: 'control-row', role: 'group', 'aria-label': label }, ...items);
}
