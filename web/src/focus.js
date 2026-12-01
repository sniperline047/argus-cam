/** Arrow-key navigation. `pickNext` is pure geometry; the rest wires it to the page. */

/** How far past the nearest row a candidate may sit and still count as that row, in pixels. */
const ROW_BAND = 24;

/**
 * Given the focused rectangle, candidate rectangles and a direction ("up", "down", "left", "right"), returns the index
 * of the candidate that should get focus, or -1. Candidates must lie in that direction. The nearest row (or column)
 * wins; within it, the candidate least to the side, so Down walks a screen top to bottom. Ties go to the top, then
 * the left. Left and Right prefer candidates level with the current one, so a row leads to the column beside it.
 */
export function pickNext(current, candidates, direction) {
  const cx = current.left + current.width / 2;
  const cy = current.top + current.height / 2;
  const curRight = current.left + current.width;
  const curBottom = current.top + current.height;
  const found = [];
  candidates.forEach((r, i) => {
    if (r.width === 0 && r.height === 0) return;
    const rx = r.left + r.width / 2;
    const ry = r.top + r.height / 2;
    const right = r.left + r.width;
    const bottom = r.top + r.height;
    let forward;
    let side;
    let level = true;
    if (direction === 'right' || direction === 'left') {
      forward = direction === 'right' ? r.left - curRight : current.left - right;
      if ((direction === 'right' ? rx <= cx : rx >= cx) || forward < -Math.min(r.width, current.width) / 2) return;
      const overlap = Math.min(bottom, curBottom) - Math.max(r.top, current.top);
      side = overlap > 0 ? 0 : Math.abs(ry - cy);
      level = overlap > 0;
    } else {
      forward = direction === 'down' ? r.top - curBottom : current.top - bottom;
      if ((direction === 'down' ? ry <= cy : ry >= cy) || forward < -Math.min(r.height, current.height) / 2) return;
      const overlap = Math.min(right, curRight) - Math.max(r.left, current.left);
      side = overlap > 0 ? 0 : Math.abs(rx - cx);
    }
    found.push({ i, forward: Math.max(forward, 0), side, top: r.top, left: r.left, level });
  });
  if (!found.length) return -1;
  if (direction === 'left' || direction === 'right') {
    const levelOnes = found.filter((f) => f.level);
    if (levelOnes.length) found.splice(0, found.length, ...levelOnes);
  }
  const nearest = Math.min(...found.map((f) => f.forward));
  let best = null;
  for (const f of found) {
    if (f.forward > nearest + ROW_BAND) continue;
    if (!best || f.side < best.side || (f.side === best.side && (f.forward < best.forward
      || (f.forward === best.forward && (f.top < best.top || (f.top === best.top && f.left < best.left)))))) best = f;
  }
  return best.i;
}

/**
 * Like pickNext, but candidates in the same zone as the focused element (the content, or the navigation) win; other
 * zones are tried only when nothing in this zone lies in that direction and `mayLeave` allows it.
 */
export function pickNextZoned(current, candidates, zones, currentZone, direction, mayLeave = true) {
  const same = [];
  candidates.forEach((r, i) => {
    if (zones[i] === currentZone) same.push(i);
  });
  const inZone = pickNext(current, same.map((i) => candidates[i]), direction);
  if (inZone >= 0) return same[inZone];
  return mayLeave ? pickNext(current, candidates, direction) : -1;
}

/**
 * Whether focus may leave its zone in a direction: toward the navigation (Down to the phone's bottom bar, Left to the
 * rail) and back out of it (Up from the bar, Right from the rail).
 */
export function mayLeaveZone(mode, zone, direction) {
  if (mode === 'phone') return (zone === 'main' && direction === 'down') || (zone === 'nav' && direction === 'up');
  return (zone === 'main' && direction === 'left') || (zone === 'nav' && direction === 'right');
}

/** The index of the rectangle whose centre is nearest to a rectangle's centre, or -1 when there are none. */
export function nearestIndex(rect, rects) {
  const cx = rect.left + rect.width / 2;
  const cy = rect.top + rect.height / 2;
  let best = -1;
  let bestD = Infinity;
  rects.forEach((r, i) => {
    if (r.width === 0 && r.height === 0) return;
    const d = Math.hypot(r.left + r.width / 2 - cx, r.top + r.height / 2 - cy);
    if (d < bestD) {
      bestD = d;
      best = i;
    }
  });
  return best;
}

/** The direction for a key, or null. */
export function keyDirection(key) {
  return { ArrowUp: 'up', ArrowDown: 'down', ArrowLeft: 'left', ArrowRight: 'right' }[key] || null;
}

/** Whether a key event means "Back": Escape, Backspace, a browser Back key, or the TV remote codes some sets send. */
export function isBackKey(key, keyCode) {
  return key === 'Escape' || key === 'Backspace' || key === 'BrowserBack' || key === 'GoBack' || keyCode === 461 || keyCode === 10009;
}

/**
 * Whether Left or Right may move from the focused element to a candidate. Past either end of a row of choices, or
 * of a device's row, focus goes only to something level with it or to the navigation (`sameZone` false), never up
 * or down a row. `fromGroup`/`toGroup` are the rows (or null).
 */
export function mayCrossGroups({ current, rect, fromGroup, toGroup, direction, sameZone = true }) {
  if (direction !== 'left' && direction !== 'right') return true;
  if (!fromGroup || fromGroup === toGroup || !sameZone) return true;
  return Math.min(rect.top + rect.height, current.top + current.height) - Math.max(rect.top, current.top) > 0;
}

/** For one choice in a row of choices, the chosen one of that row, so focus lands on what is selected. */
export function preferChecked(el) {
  if (!el || !el.getAttribute || el.getAttribute('role') !== 'radio' || !el.closest) return el;
  const group = el.closest('[role="radiogroup"]');
  const checked = group && group.querySelector('[role="radio"][aria-checked="true"]');
  return checked && !checked.disabled ? checked : el;
}

/**
 * Whether an element is a resting place: a row that does nothing when pressed, where focus waits after the button
 * that had it is gone. An arrow key from it goes to the first button inside it.
 */
export function isResting(el) {
  return !!el && !!el.hasAttribute && el.hasAttribute('data-focus-rest');
}

/**
 * Where focus goes when the element that had it is gone: "rest" for a button marked `data-focus-after` and for a
 * resting place itself, so focus never moves to the same button of a different row; "nearest" for everything else.
 */
export function afterGone(el) {
  if (!el || !el.dataset) return 'nearest';
  return el.dataset.focusAfter || isResting(el) ? 'rest' : 'nearest';
}

let lastMove = null;

const FOCUSABLE = 'button:not([disabled]), a[href], input:not([disabled]), select:not([disabled]), [tabindex]:not([tabindex="-1"])';

/** The focusable elements inside a root that are visible on screen. */
export function focusables(root) {
  return [...root.querySelectorAll(FOCUSABLE)].filter((el) => {
    if (el.closest('[hidden], [inert]')) return false;
    const r = el.getBoundingClientRect();
    return r.width > 0 && r.height > 0;
  });
}

/** Moves focus from the active element in a direction within a root. Returns true when focus moved. */
export function moveFocus(root, direction) {
  const list = focusables(root);
  if (!list.length) return false;
  const active = document.activeElement;
  const resting = !!active && active !== root && root.contains(active) && isResting(active);
  const inside = resting ? list.find((el) => active.contains(el)) : null;
  if (inside) {
    inside.focus();
    inside.scrollIntoView({ block: 'nearest', inline: 'nearest' });
    return true;
  }
  if (!active || (!list.includes(active) && !resting)) {
    const content = root.querySelector('[data-focus-zone="main"]');
    const first = (content && focusables(content)[0]) || list[0];
    first.focus();
    first.scrollIntoView({ block: 'nearest', inline: 'nearest' });
    return true;
  }
  const back = { left: 'right', right: 'left', up: 'down', down: 'up' }[direction];
  if (lastMove && lastMove.to === active && lastMove.direction === back && lastMove.from.isConnected && list.includes(lastMove.from)) {
    const from = lastMove.from;
    lastMove = { from: active, to: from, direction };
    from.focus();
    from.scrollIntoView({ block: 'nearest', inline: 'nearest' });
    return true;
  }
  const zoneOf = (el) => el.closest('[data-focus-zone]')?.dataset.focusZone || '';
  const zone = zoneOf(active);
  const groupOf = (el) => el.closest('[role="radiogroup"], [data-focus-rest]');
  const fromGroup = groupOf(active);
  const current = active.getBoundingClientRect();
  const others = list.filter((el) => el !== active && mayCrossGroups({ current, rect: el.getBoundingClientRect(), fromGroup, toGroup: groupOf(el), direction, sameZone: zoneOf(el) === zone }));
  const leave = mayLeaveZone(document.documentElement.dataset.mode, zone, direction);
  const i = pickNextZoned(current, others.map((el) => el.getBoundingClientRect()), others.map(zoneOf), zone, direction, leave);
  if (i < 0) return false;
  lastMove = { from: active, to: others[i], direction };
  others[i].focus();
  others[i].scrollIntoView({ block: 'nearest', inline: 'nearest' });
  return true;
}

/** Focuses the element with a remembered focus key in a root, or the first focusable one. */
export function focusFirst(root, key) {
  if (!root) return null;
  const keyed = key ? root.querySelector(`[data-focus-key="${CSS.escape(key)}"]`) : null;
  const el = preferChecked(keyed && focusables(root).includes(keyed) ? keyed : root.querySelector('[data-autofocus]') || focusables(root)[0]);
  if (el) el.focus({ preventScroll: false });
  return el || null;
}

/**
 * Focuses the focusable element nearest to where something used to be (a removed row, a closed dialog's opener),
 * preferring the content over the navigation. Returns the element focused, or null.
 */
export function focusNearest(rect, root = document.getElementById('app')) {
  if (!root || !rect || (rect.width === 0 && rect.height === 0)) return null;
  const content = root.querySelector('[data-focus-zone="main"]');
  const list = (content && focusables(content).length ? focusables(content) : focusables(root));
  const i = nearestIndex(rect, list.map((el) => el.getBoundingClientRect()));
  if (i < 0) return null;
  list[i].focus({ preventScroll: true });
  list[i].scrollIntoView({ block: 'nearest', inline: 'nearest' });
  return list[i];
}

function shown(el) {
  if (!el || el.closest('[hidden], [inert]')) return false;
  const r = el.getBoundingClientRect();
  return r.width > 0 && r.height > 0;
}

/**
 * Focuses what takes over from an element that is gone (a removed row's button, a closed dialog's opener). A button
 * that changes something for one device is marked `data-focus-after`: focus then rests on the nearest resting place
 * (a row marked `data-focus-rest`, which does nothing when pressed), or at the top of the screen when there is
 * none, and never on the nearest button, which would do the same thing to a different device. Anything else hands
 * focus to the nearest element. Returns the element focused, or null.
 */
export function focusAfter(el, rect, root = document.getElementById('app')) {
  if (afterGone(el) === 'nearest') return focusNearest(rect, root);
  if (!root) return null;
  const rests = [...root.querySelectorAll('[data-focus-rest]')].filter(shown);
  const i = rect ? nearestIndex(rect, rests.map((r) => r.getBoundingClientRect())) : -1;
  const target = rests[i < 0 ? 0 : i];
  if (!target) return focusFirst(root.querySelector('[data-focus-zone="main"]') || root);
  target.focus({ preventScroll: true });
  target.scrollIntoView({ block: 'nearest', inline: 'nearest' });
  return target;
}
