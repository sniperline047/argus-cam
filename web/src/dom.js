/** Small, safe DOM helpers. Text always goes in as text; there is no HTML parsing, no style, no handler attribute and no outside address. */

const SVG = 'http://www.w3.org/2000/svg';

/**
 * Creates an element. `props` sets attributes, except: `class`, `text` (textContent), `on` ({event: fn}),
 * `dataset`, and boolean/property values for `hidden`, `disabled`, `value`. Children may be nodes, strings or arrays.
 */
export function h(tag, props = {}, ...children) {
  const el = document.createElement(tag);
  for (const [k, v] of Object.entries(props || {})) {
    if (v === undefined || v === null || v === false) continue;
    checkAttribute(k, v);
    if (k === 'class') el.className = v;
    else if (k === 'text') el.textContent = v;
    else if (k === 'on') for (const [ev, fn] of Object.entries(v)) el.addEventListener(ev, fn);
    else if (k === 'dataset') Object.assign(el.dataset, v);
    else if (k === 'hidden' || k === 'disabled') el[k] = !!v;
    else if (k === 'value') el.value = v;
    else el.setAttribute(k, v === true ? '' : String(v));
  }
  append(el, children);
  return el;
}

function append(el, children) {
  for (const c of children.flat(Infinity)) {
    if (c === null || c === undefined || c === false) continue;
    el.append(c instanceof Node ? c : document.createTextNode(String(c)));
  }
}

const SAFE_URL = /^(#|\/(?!\/)|\.\/)/;

/**
 * Refuses attributes that could carry style or script: any spelling of "style", any "on…" handler attribute, and
 * href/src values that do not start with "#", "/" or "./" (so no "javascript:" or other address).
 */
export function checkAttribute(name, value) {
  const k = String(name).toLowerCase();
  if (k === 'style') throw new Error('inline styles are not allowed');
  if (k !== 'on' && k.startsWith('on')) throw new Error(`event handler attributes are not allowed: ${name}`);
  if ((k === 'href' || k === 'src' || k === 'action' || k === 'formaction' || k === 'xlink:href') && !SAFE_URL.test(String(value).trim())) {
    throw new Error(`only page addresses are allowed in ${name}`);
  }
}

/** Replaces all children. */
export function setChildren(el, ...children) {
  el.replaceChildren();
  append(el, children);
}

/** Sets text only when it changed, so screen readers and layout are not disturbed. */
export function setText(el, text) {
  if (el.textContent !== text) el.textContent = text;
}

/** Sets or removes an attribute only when it changed. */
export function setAttr(el, name, value) {
  if (value !== null && value !== undefined && value !== false) checkAttribute(name, value);
  if (value === null || value === undefined || value === false) {
    if (el.hasAttribute(name)) el.removeAttribute(name);
  } else if (el.getAttribute(name) !== String(value)) {
    el.setAttribute(name, String(value));
  }
}

/**
 * Keyed update of a container's children: existing nodes are reused (so focus stays put), new ones are made with
 * `create(item)`, every kept node gets `update(node, item)`, and nodes for missing keys are removed. A repeated key
 * gets its own node.
 */
export function reconcile(container, items, keyOf, create, update) {
  const old = new Map();
  for (const n of [...container.children]) if (n.dataset.key !== undefined) old.set(n.dataset.key, n);
  let at = container.firstElementChild;
  const keep = new Set();
  for (const item of items) {
    let key = String(keyOf(item));
    for (let n = 2; keep.has(key); n++) key = `${String(keyOf(item))}#${n}`;
    let node = old.get(key);
    if (!node) {
      node = create(item);
      node.dataset.key = key;
    }
    if (update) update(node, item);
    keep.add(key);
    if (node !== at) container.insertBefore(node, at);
    else at = at.nextElementSibling;
  }
  for (const [key, node] of old) if (!keep.has(key)) node.remove();
}

const PATHS = {
  camera: ['M3 7h11a2 2 0 0 1 2 2v6a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2V7Z', 'm16 10.5 5-3v9l-5-3'],
  cameraOff: ['M3 7h11a2 2 0 0 1 2 2v6a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2V7Z', 'm16 10.5 5-3v9l-5-3', 'm3 3 18 18'],
  bell: ['M6 16V11a6 6 0 0 1 12 0v5l1.5 2h-15L6 16Z', 'M10 20.5h4'],
  clock: ['M12 3.5a8.5 8.5 0 1 0 0 17 8.5 8.5 0 0 0 0-17Z', 'M12 7.5V12l3 2'],
  sliders: ['M4 7h10', 'M18 7h2', 'M16 5a2 2 0 1 0 0 4 2 2 0 0 0 0-4Z', 'M4 17h2', 'M10 17h10', 'M8 15a2 2 0 1 0 0 4 2 2 0 0 0 0-4Z'],
  warn: ['M12 4 2.5 20h19L12 4Z', 'M12 10v4.5', 'M12 17.3v.2'],
  check: ['m5 12.5 4.5 4.5L19 7.5'],
  chevronRight: ['m9 6 6 6-6 6'],
  chevronLeft: ['m15 6-6 6 6 6'],
  chevronUp: ['m6 15 6-6 6 6'],
  chevronDown: ['m6 9 6 6 6-6'],
  move: ['M12 4v16', 'M4 12h16', 'm9 7 3-3 3 3', 'm9 17 3 3 3-3', 'm7 9-3 3 3 3', 'm17 9 3 3-3 3'],
  fullscreen: ['M4 9V4h5', 'M20 9V4h-5', 'M4 15v5h5', 'M20 15v5h-5'],
  download: ['M12 4v11', 'm7.5 11 4.5 4.5 4.5-4.5', 'M5 19.5h14'],
  soundOff: ['M4 9.5h3.5L12 6v12l-4.5-3.5H4v-5Z', 'm16 9.5 5 5', 'm21 9.5-5 5'],
  soundOn: ['M4 9.5h3.5L12 6v12l-4.5-3.5H4v-5Z', 'M16 9a4 4 0 0 1 0 6', 'M18.5 6.5a7.5 7.5 0 0 1 0 11'],
  hd: ['M5 5h14a2 2 0 0 1 2 2v10a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2V7a2 2 0 0 1 2-2Z', 'M7.5 15V9', 'M7.5 12h3.5', 'M11 15V9', 'M14.5 9v6h1a3 3 0 0 0 0-6h-1Z'],
  calendar: ['M6 5.5h12a2 2 0 0 1 2 2v10a2 2 0 0 1-2 2H6a2 2 0 0 1-2-2v-10a2 2 0 0 1 2-2Z', 'M4 10h16', 'M8.5 3.5v4', 'M15.5 3.5v4'],
  router: ['M4 14h16v5H4z', 'M8 14V9', 'M16 14V9', 'M7 16.5h.01', 'M10 16.5h.01'],
  more: ['M12 6h.01', 'M12 12h.01', 'M12 18h.01'],
  server: ['M4 5h16v6H4z', 'M4 13h16v6H4z', 'M8 8h.01', 'M8 16h.01'],
  rewind: ['M4 12a8 8 0 1 0 2.4-5.7', 'M4 4v4h4'],
  skip: ['M20 12a8 8 0 1 1-2.4-5.7', 'M20 4v4h-4'],
  minus: ['M5 12h14'],
  plus: ['M5 12h14', 'M12 5v14'],
  info: ['M12 3.5a8.5 8.5 0 1 0 0 17 8.5 8.5 0 0 0 0-17Z', 'M12 11v5', 'M12 8h.01'],
  help: ['M12 3.5a8.5 8.5 0 1 0 0 17 8.5 8.5 0 0 0 0-17Z', 'M9.6 9.4a2.5 2.5 0 0 1 4.8.9c0 1.7-2.4 2.2-2.4 3.7', 'M12 17h.01'],
  alert: ['M12 3.5a8.5 8.5 0 1 0 0 17 8.5 8.5 0 0 0 0-17Z', 'M12 8v4.5', 'M12 16h.01'],
  wifiOff: ['m3 3 18 18', 'M8.5 16.5a5 5 0 0 1 7 0', 'M5 12.5a10 10 0 0 1 4.2-2.3', 'M14.8 10.2a10 10 0 0 1 4.2 2.3', 'M12 20h.01'],
  storage: ['M4 7c0-1.7 3.6-3 8-3s8 1.3 8 3-3.6 3-8 3-8-1.3-8-3Z', 'M4 7v10c0 1.7 3.6 3 8 3s8-1.3 8-3V7', 'M4 12c0 1.7 3.6 3 8 3s8-1.3 8-3'],
  device: ['M8 3h8a2 2 0 0 1 2 2v14a2 2 0 0 1-2 2H8a2 2 0 0 1-2-2V5a2 2 0 0 1 2-2Z', 'M11 18h2'],
};

const FILLED = {
  play: 'M8 5.5v13l11-6.5-11-6.5Z',
  pause: 'M6 5h4.5v14H6zM13.5 5H18v14h-4.5z',
  heart: 'M4.5 3h6v3h-6ZM13.5 3h6v3h-6ZM1.5 6h21v6h-21ZM4.5 12h15v3h-15ZM7.5 15h9v3h-9ZM10.5 18h3v3h-3Z',
};

/** An inline SVG icon by name, hidden from screen readers. Colours come from CSS (currentColor). */
export function icon(name, cls = '') {
  const svg = document.createElementNS(SVG, 'svg');
  svg.setAttribute('viewBox', '0 0 24 24');
  svg.setAttribute('aria-hidden', 'true');
  svg.setAttribute('focusable', 'false');
  svg.setAttribute('class', `icon ${cls}`.trim());
  if (FILLED[name]) {
    const p = document.createElementNS(SVG, 'path');
    p.setAttribute('d', FILLED[name]);
    svg.setAttribute('fill', 'currentColor');
    svg.append(p);
    return svg;
  }
  svg.setAttribute('fill', 'none');
  svg.setAttribute('stroke', 'currentColor');
  svg.setAttribute('stroke-width', '2');
  svg.setAttribute('stroke-linecap', 'round');
  svg.setAttribute('stroke-linejoin', 'round');
  for (const d of PATHS[name] || []) {
    const p = document.createElementNS(SVG, 'path');
    p.setAttribute('d', d);
    svg.append(p);
  }
  return svg;
}

/** A dot plus a word, for status that never relies on colour alone. */
export function statusBadge(kind, word) {
  return h('span', { class: `status status-${kind}` }, h('span', { class: 'dot', 'aria-hidden': 'true' }), word);
}
