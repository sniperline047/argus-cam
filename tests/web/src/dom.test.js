import nodeTest from 'node:test';
import assert from 'node:assert/strict';

class FakeNode {}

class FakeText extends FakeNode {
  constructor(text) {
    super();
    this.nodeValue = String(text);
  }

  get textContent() {
    return this.nodeValue;
  }
}

class FakeElement extends FakeNode {
  constructor(tag) {
    super();
    this.tagName = tag.toUpperCase();
    this.childNodes = [];
    this.parent = null;
    this.attrs = new Map();
    this.dataset = {};
    this.listeners = {};
    this.className = '';
  }

  get children() {
    return this.childNodes.filter((n) => n instanceof FakeElement);
  }

  get firstElementChild() {
    return this.children[0] || null;
  }

  get nextElementSibling() {
    if (!this.parent) return null;
    const sibs = this.parent.children;
    return sibs[sibs.indexOf(this) + 1] || null;
  }

  get textContent() {
    return this.childNodes.map((n) => n.textContent).join('');
  }

  set textContent(v) {
    this.childNodes = [new FakeText(v)];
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

  addEventListener(ev, fn) {
    (this.listeners[ev] ||= []).push(fn);
  }

  detach(node) {
    if (node.parent) node.parent.childNodes = node.parent.childNodes.filter((n) => n !== node);
    node.parent = this;
  }

  append(...nodes) {
    for (const n of nodes) {
      this.detach(n);
      this.childNodes.push(n);
    }
  }

  insertBefore(node, ref) {
    this.detach(node);
    const i = ref ? this.childNodes.indexOf(ref) : -1;
    if (i < 0) this.childNodes.push(node);
    else this.childNodes.splice(i, 0, node);
  }

  replaceChildren() {
    this.childNodes = [];
  }

  remove() {
    if (this.parent) this.parent.childNodes = this.parent.childNodes.filter((n) => n !== this);
    this.parent = null;
  }
}

const FAKES = {
  Node: FakeNode,
  document: {
    createElement: (tag) => new FakeElement(tag),
    createTextNode: (text) => new FakeText(text),
    createElementNS: (_, tag) => new FakeElement(tag),
  },
};

/** Runs a test with this file's stand-in document in place, and puts back what was there. */
function test(name, fn) {
  nodeTest(name, () => {
    const before = Object.keys(FAKES).map((k) => [k, Object.getOwnPropertyDescriptor(globalThis, k)]);
    for (const [k, v] of Object.entries(FAKES)) Object.defineProperty(globalThis, k, { configurable: true, writable: true, value: v });
    try {
      fn();
    } finally {
      for (const [k, desc] of before) {
        if (desc) Object.defineProperty(globalThis, k, desc);
        else delete globalThis[k];
      }
    }
  });
}

const { h, reconcile, setChildren, setText, setAttr, statusBadge } = await import('../../../web/src/dom.js');

const NASTY = ['<img src=x onerror=alert(1)>', '"><script>alert(1)</script>', "O'Brien & \"Sons\"", '‮evil.exe', 'x'.repeat(10000)];

test('inline styles are refused', () => {
  assert.throws(() => h('div', { style: 'color: red' }), /inline styles/);
  assert.throws(() => h('div', { style: { color: 'red' } }), /inline styles/);
  assert.doesNotThrow(() => h('div', { style: null }), 'a style left empty is ignored');
});

test('style written in other letter cases is refused too', () => {
  for (const key of ['Style', 'STYLE', 'sTyLe']) assert.throws(() => h('div', { [key]: 'color: red' }), /inline styles/, key);
  for (const key of ['style', 'Style']) assert.throws(() => setAttr(h('div'), key, 'color: red'), /inline styles/, key);
});

test('handler attributes and outside addresses are refused', () => {
  for (const key of ['onclick', 'onClick', 'ONLOAD', 'onerror']) assert.throws(() => h('img', { [key]: 'alert(1)' }), /handler/, key);
  assert.doesNotThrow(() => h('button', { on: { click() {} } }), 'the on: listeners object still works');
  for (const href of ['javascript:alert(1)', ' JavaScript:alert(1)', 'data:text/html,x', 'https://evil.example', '//evil.example', 'mailto:x@y']) {
    assert.throws(() => h('a', { href }), /page addresses/, href);
    assert.throws(() => setAttr(h('a'), 'href', href), /page addresses/, href);
  }
  assert.throws(() => h('img', { src: 'http://x/y.png' }), /page addresses/);
  for (const href of ['#/live', '/api/recordings/clip?camera=cam1', './x.css']) assert.doesNotThrow(() => h('a', { href }), href);
});

test('text always goes in as text, never as markup', () => {
  for (const text of NASTY) {
    const byProp = h('span', { text });
    assert.equal(byProp.childNodes.length, 1);
    assert.ok(byProp.childNodes[0] instanceof FakeText);
    assert.equal(byProp.textContent, text);
    const byChild = h('span', {}, text, 42, null, false, undefined, [text, ['deep']]);
    assert.ok(byChild.childNodes.every((n) => n instanceof FakeText));
    assert.equal(byChild.textContent, `${text}42${text}deep`);
    const el = h('div');
    setChildren(el, text);
    assert.equal(el.textContent, text);
    setText(el, text);
    assert.equal(el.textContent, text);
  }
  const badge = statusBadge('offline', NASTY[0]);
  assert.equal(badge.textContent, NASTY[0]);
  assert.equal(badge.childNodes[1] instanceof FakeText, true);
});

test('attributes and properties', () => {
  const el = h('button', { class: 'btn primary', hidden: true, disabled: 0, 'aria-label': NASTY[1], dataset: { key: 'k1' }, title: true, skip: false, gone: null });
  assert.equal(el.className, 'btn primary');
  assert.equal(el.hidden, true);
  assert.equal(el.disabled, false, 'a false-ish disabled leaves the button usable');
  assert.equal(el.getAttribute('aria-label'), NASTY[1]);
  assert.equal(el.dataset.key, 'k1');
  assert.equal(el.getAttribute('title'), '');
  assert.equal(el.hasAttribute('skip'), false);
  assert.equal(el.hasAttribute('gone'), false);
  let clicks = 0;
  const b = h('button', { on: { click: () => clicks++ } });
  b.listeners.click[0]();
  assert.equal(clicks, 1);
  const input = h('input', { value: '<b>' });
  assert.equal(input.value, '<b>');
  setAttr(el, 'aria-label', null);
  assert.equal(el.hasAttribute('aria-label'), false);
  setAttr(el, 'data-x', 5);
  assert.equal(el.getAttribute('data-x'), '5');
});

function list(container) {
  return container.children.map((n) => n.dataset.key);
}

test('reconcile keeps nodes by key, reorders, adds and removes', () => {
  const box = h('ul');
  let made = 0;
  const create = (item) => {
    made++;
    return h('li', { text: item.name });
  };
  const update = (node, item) => setText(node, item.name);
  reconcile(box, [{ id: 1, name: 'a' }, { id: 2, name: 'b' }, { id: 3, name: 'c' }], (x) => x.id, create, update);
  assert.deepEqual(list(box), ['1', '2', '3']);
  const [n1, n2, n3] = box.children;
  reconcile(box, [{ id: 3, name: 'C' }, { id: 1, name: 'a' }, { id: 4, name: 'd' }], (x) => x.id, create, update);
  assert.deepEqual(list(box), ['3', '1', '4']);
  assert.equal(box.children[0], n3, 'node 3 was reused');
  assert.equal(box.children[1], n1, 'node 1 was reused');
  assert.equal(n2.parent, null, 'node 2 was removed');
  assert.equal(n3.textContent, 'C', 'a kept node is updated');
  assert.equal(made, 4);
  reconcile(box, [], (x) => x.id, create, update);
  assert.deepEqual(list(box), []);
  reconcile(box, [{ id: 'x', name: NASTY[0] }], (x) => x.id, create);
  assert.equal(box.children[0].textContent, NASTY[0]);
});

test('reconcile leaves nodes without a key alone and keys by string', () => {
  const box = h('div');
  const fixed = h('p', { text: 'heading' });
  box.append(fixed);
  reconcile(box, [{ id: 1 }, { id: 2 }], (x) => x.id, () => h('div'));
  assert.ok(box.children.includes(fixed), 'an unkeyed node was removed');
  const before = box.children.filter((n) => n.dataset.key === '1')[0];
  reconcile(box, [{ id: '1' }, { id: 2 }], (x) => x.id, () => h('div'));
  assert.equal(box.children.filter((n) => n.dataset.key === '1')[0], before, 'the number 1 and the text "1" are the same key');
});

test('reconcile with the same key twice', () => {
  const box = h('ul');
  reconcile(box, [{ id: 1 }, { id: 2 }], (x) => x.id, () => h('li'));
  reconcile(box, [{ id: 1 }, { id: 1 }, { id: 2 }], (x) => x.id, () => h('li'));
  assert.equal(box.children.length, 3);
});
