/**
 * A small stand-in for the browser's document, enough to run the page's dialogs and screens under `node --test`.
 * It has no layout: every shown element gets a 300x40 box, one under the other in document order, unless a test
 * gives it one (`el.rect = {left, top, width, height}`).
 */

class FakeNode {
  constructor() {
    this.parentNode = null;
  }
}

class FakeText extends FakeNode {
  constructor(text) {
    super();
    this.nodeValue = String(text);
  }

  get textContent() {
    return this.nodeValue;
  }
}

function compile(selector) {
  return selector.split(',').map((part) => {
    let rest = part.trim();
    const tests = [];
    const tag = /^[a-zA-Z][\w-]*/.exec(rest);
    if (tag) {
      const name = tag[0].toUpperCase();
      tests.push((el) => el.tagName === name);
      rest = rest.slice(tag[0].length);
    }
    while (rest) {
      let m;
      if ((m = /^\.([\w-]+)/.exec(rest))) {
        const cls = m[1];
        tests.push((el) => el.classList.contains(cls));
      } else if ((m = /^#([\w-]+)/.exec(rest))) {
        const id = m[1];
        tests.push((el) => el.id === id);
      } else if ((m = /^\[([\w-]+)(?:="([^"]*)")?\]/.exec(rest))) {
        const [, name, value] = m;
        tests.push((el) => el.hasAttribute(name) && (value === undefined || el.getAttribute(name) === value));
      } else if ((m = /^:not\(\[([\w-]+)(?:="([^"]*)")?\]\)/.exec(rest))) {
        const [, name, value] = m;
        tests.push((el) => !(el.hasAttribute(name) && (value === undefined || el.getAttribute(name) === value)));
      } else {
        throw new Error(`fake DOM: selector not understood: ${selector}`);
      }
      rest = rest.slice(m[0].length);
    }
    return (el) => tests.every((t) => t(el));
  });
}

const dataName = (prop) => `data-${prop.replace(/[A-Z]/g, (c) => `-${c.toLowerCase()}`)}`;

class FakeElement extends FakeNode {
  constructor(tag) {
    super();
    this.tagName = String(tag || new.target.fakeTag || 'div').toUpperCase();
    this.childNodes = [];
    this.attrs = new Map();
    this.listeners = new Map();
    this.rect = null;
    this.style = {};
    if (this.tagName === 'INPUT') this.value = '';
    const el = this;
    this.dataset = new Proxy({}, {
      get: (_, prop) => (typeof prop === 'string' && el.attrs.has(dataName(prop)) ? el.attrs.get(dataName(prop)) : undefined),
      set: (_, prop, value) => {
        el.attrs.set(dataName(prop), String(value));
        return true;
      },
      has: (_, prop) => typeof prop === 'string' && el.attrs.has(dataName(prop)),
    });
    this.classList = {
      [Symbol.iterator]: () => el.className.split(/\s+/).filter(Boolean)[Symbol.iterator](),
      contains: (c) => el.className.split(/\s+/).includes(c),
      add: (c) => {
        if (!el.classList.contains(c)) el.className = `${el.className} ${c}`.trim();
      },
      remove: (c) => {
        el.className = el.className.split(/\s+/).filter((x) => x && x !== c).join(' ');
      },
      toggle: (c, on) => {
        const want = on === undefined ? !el.classList.contains(c) : !!on;
        if (want) el.classList.add(c);
        else el.classList.remove(c);
        return want;
      },
    };
  }

  get className() {
    return this.attrs.get('class') || '';
  }

  set className(v) {
    this.attrs.set('class', String(v));
  }

  get id() {
    return this.attrs.get('id') || '';
  }

  set id(v) {
    this.attrs.set('id', String(v));
  }

  get hidden() {
    return this.attrs.has('hidden');
  }

  set hidden(v) {
    if (v) this.attrs.set('hidden', '');
    else this.attrs.delete('hidden');
    document.lostFocusCheck();
  }

  get disabled() {
    return this.attrs.has('disabled');
  }

  set disabled(v) {
    if (v) this.attrs.set('disabled', '');
    else this.attrs.delete('disabled');
  }

  get open() {
    return this.attrs.has('open');
  }

  get children() {
    return this.childNodes.filter((n) => n instanceof FakeElement);
  }

  get firstElementChild() {
    return this.children[0] || null;
  }

  get nextElementSibling() {
    if (!this.parentNode) return null;
    const sibs = this.parentNode.children;
    return sibs[sibs.indexOf(this) + 1] || null;
  }

  get textContent() {
    return this.childNodes.map((n) => n.textContent).join('');
  }

  set textContent(v) {
    for (const n of this.childNodes) n.parentNode = null;
    this.childNodes = [];
    if (v !== '') this.append(String(v));
  }

  get isConnected() {
    let n = this;
    while (n.parentNode) n = n.parentNode;
    return n === document.documentElement;
  }

  setAttribute(k, v) {
    this.attrs.set(k, String(v));
  }

  getAttribute(k) {
    return this.attrs.has(k) ? this.attrs.get(k) : null;
  }

  hasAttribute(k) {
    return this.attrs.has(k);
  }

  removeAttribute(k) {
    this.attrs.delete(k);
  }

  addEventListener(type, fn) {
    if (!this.listeners.has(type)) this.listeners.set(type, []);
    this.listeners.get(type).push(fn);
  }

  removeEventListener(type, fn) {
    const list = this.listeners.get(type);
    if (list) this.listeners.set(type, list.filter((f) => f !== fn));
  }

  dispatchEvent(given) {
    const event = given.target ? given : { type: given.type, detail: given.detail, key: given.key, repeat: given.repeat, clientX: given.clientX, clientY: given.clientY, preventDefault() {}, ...(Object.getPrototypeOf(given) === Object.prototype ? given : {}), target: this };
    for (let n = this; n; n = n.parentNode) {
      for (const fn of [...(n.listeners.get(event.type) || [])]) fn.call(n, event);
      const prop = n[`on${event.type}`];
      if (typeof prop === 'function') prop.call(n, event);
    }
    document.fire(event.type, event);
    return true;
  }

  /** A press that comes with no place (a key, a script, a screen reader) unless `init` gives one. */
  click(init = {}) {
    if (this.disabled) return;
    this.dispatchEvent({ type: 'click', detail: 0, clientX: 0, clientY: 0, preventDefault() {}, ...init });
  }

  focus() {
    if (!this.isConnected || this.closest('[hidden]')) return;
    document.activeElement = this;
  }

  blur() {
    if (document.activeElement === this) document.activeElement = document.body;
  }

  scrollIntoView() {}

  getBoundingClientRect() {
    if (!this.isConnected || this.closest('[hidden]')) return { left: 0, top: 0, width: 0, height: 0 };
    if (this.rect) return this.rect;
    return { left: 0, top: document.all().indexOf(this) * 50, width: 300, height: 40 };
  }

  matches(selector) {
    return compile(selector).some((t) => t(this));
  }

  closest(selector) {
    for (let n = this; n; n = n.parentNode) if (n.matches(selector)) return n;
    return null;
  }

  contains(node) {
    for (let n = node; n; n = n.parentNode) if (n === this) return true;
    return false;
  }

  descendants() {
    return this.children.flatMap((c) => [c, ...c.descendants()]);
  }

  querySelectorAll(selector) {
    return this.descendants().filter((el) => el.matches(selector));
  }

  querySelector(selector) {
    return this.querySelectorAll(selector)[0] || null;
  }

  detach(node) {
    const from = node.parentNode;
    if (!from) return;
    const was = node instanceof FakeElement && node.isConnected;
    from.childNodes = from.childNodes.filter((n) => n !== node);
    node.parentNode = null;
    if (was) {
      for (const el of [node, ...node.descendants()]) if (typeof el.disconnectedCallback === 'function') el.disconnectedCallback();
      document.lostFocusCheck();
    }
  }

  adopt(node, index) {
    const n = node instanceof FakeNode ? node : new FakeText(node);
    this.detach(n);
    n.parentNode = this;
    if (index < 0 || index === undefined) this.childNodes.push(n);
    else this.childNodes.splice(index, 0, n);
    if (n instanceof FakeElement && n.isConnected) {
      for (const el of [n, ...n.descendants()]) if (typeof el.connectedCallback === 'function') el.connectedCallback();
    }
  }

  append(...nodes) {
    for (const n of nodes) this.adopt(n);
  }

  insertBefore(node, ref) {
    this.detach(node);
    this.adopt(node, ref ? this.childNodes.indexOf(ref) : -1);
  }

  before(node) {
    this.parentNode.insertBefore(node, this);
  }

  replaceChildren(...nodes) {
    for (const n of [...this.childNodes]) this.detach(n);
    this.append(...nodes);
  }

  remove() {
    if (this.parentNode) this.parentNode.detach(this);
  }

  pause() {}

  load() {}

  play() {
    return Promise.resolve();
  }

  showModal() {
    this.attrs.set('open', '');
  }

  close() {
    this.attrs.delete('open');
  }
}

const registry = new Map();

const document = {
  activeElement: null,
  documentElement: null,
  body: null,
  listeners: new Map(),
  createElement(tag) {
    const Cls = registry.get(tag);
    return Cls ? new Cls() : new FakeElement(tag);
  },
  createElementNS: (_, tag) => new FakeElement(tag),
  createTextNode: (text) => new FakeText(text),
  all() {
    return [this.documentElement, ...this.documentElement.descendants()];
  },
  getElementById(id) {
    return this.all().find((el) => el.id === id) || null;
  },
  querySelector(selector) {
    return this.documentElement.querySelector(selector);
  },
  querySelectorAll(selector) {
    return this.documentElement.querySelectorAll(selector);
  },
  addEventListener(type, fn) {
    if (!this.listeners.has(type)) this.listeners.set(type, []);
    this.listeners.get(type).push(fn);
  },
  removeEventListener(type, fn) {
    const list = this.listeners.get(type);
    if (list) this.listeners.set(type, list.filter((f) => f !== fn));
  },
  fire(type, event = {}) {
    for (const fn of [...(this.listeners.get(type) || [])]) fn({ type, ...event });
  },
  lostFocusCheck() {
    const a = this.activeElement;
    if (a && a !== this.body && (!a.isConnected || a.closest('[hidden]'))) this.activeElement = this.body;
  },
};

const customElements = {
  define(name, Cls) {
    Cls.fakeTag = name;
    registry.set(name, Cls);
  },
  get: (name) => registry.get(name),
};

const GLOBALS = { document, Node: FakeNode, Element: FakeElement, HTMLElement: FakeElement, customElements, CSS: { escape: (s) => String(s) } };

/**
 * Puts the stand-in document in place with the page's shell (the app, the screen, the toasts, the dialog), empty
 * and with nothing focused. Returns {document, screen, dialog, toasts, restore}; call `restore()` when the test is
 * done so other tests get back what they had.
 */
export function installDom() {
  if (globalThis.document === document) throw new Error('fake DOM: already installed; the test before did not restore it');
  const before = new Map(Object.keys(GLOBALS).map((k) => [k, Object.getOwnPropertyDescriptor(globalThis, k)]));
  for (const [k, v] of Object.entries(GLOBALS)) Object.defineProperty(globalThis, k, { configurable: true, writable: true, value: v });
  const html = new FakeElement('html');
  const body = new FakeElement('body');
  document.documentElement = html;
  document.body = body;
  document.activeElement = body;
  html.append(body);
  const el = (tag, attrs = {}) => {
    const e = new FakeElement(tag);
    for (const [k, v] of Object.entries(attrs)) e.setAttribute(k, v);
    return e;
  };
  const app = el('div', { id: 'app' });
  const screen = el('main', { id: 'screen', tabindex: '-1', 'data-focus-zone': 'main' });
  const toasts = el('div', { id: 'toasts' });
  const dialog = el('dialog', { id: 'dialog', class: 'dialog' });
  app.append(screen);
  body.append(app, toasts, dialog);
  return {
    document,
    screen,
    dialog,
    toasts,
    restore() {
      for (const [k, desc] of before) {
        if (desc) Object.defineProperty(globalThis, k, desc);
        else delete globalThis[k];
      }
    },
  };
}

/**
 * Puts a stand-in address bar in place (`location`, `history`, `window`), so screens that open another screen can
 * run. Returns {hash(), restore}; `hash()` is where the page now is.
 */
export function installNavigation(start = '#/live') {
  const names = ['location', 'history', 'window'];
  const before = new Map(names.map((k) => [k, Object.getOwnPropertyDescriptor(globalThis, k)]));
  const location = { hash: start, search: '' };
  const history = {
    state: { depth: 0 },
    pushState(state, _, hash) {
      this.state = state;
      location.hash = hash;
    },
    replaceState(state, _, hash) {
      this.state = state;
      location.hash = hash;
    },
  };
  const fakes = { location, history, window: { dispatchEvent() {}, addEventListener() {} } };
  for (const k of names) Object.defineProperty(globalThis, k, { configurable: true, writable: true, value: fakes[k] });
  return {
    hash: () => location.hash,
    restore() {
      for (const [k, desc] of before) {
        if (desc) Object.defineProperty(globalThis, k, desc);
        else delete globalThis[k];
      }
    },
  };
}

/**
 * Whether two values are the very same thing, for comparing elements. (When `assert.equal` fails on two elements it
 * tries to print everything that differs between two whole pages, which never ends.)
 */
export function same(a, b, message) {
  if (a !== b) throw new Error(message || 'expected the very same element');
}

/** Lets every promise that is ready run, so a press has had its effect before the test looks. */
export async function settle() {
  for (let i = 0; i < 20; i++) await Promise.resolve();
}
