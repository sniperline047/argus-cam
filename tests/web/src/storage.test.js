import test from 'node:test';
import assert from 'node:assert/strict';
import { recall, remember } from '../../../web/src/storage.js';

const blocked = { getItem() { throw new Error('blocked'); }, setItem() { throw new Error('blocked'); }, removeItem() { throw new Error('blocked'); } };

function memory() {
  const m = new Map();
  return { getItem: (k) => (m.has(k) ? m.get(k) : null), setItem: (k, v) => m.set(k, v), removeItem: (k) => m.delete(k) };
}

test('blocked storage reads as nothing and never throws', () => {
  assert.equal(recall('hc.tv', blocked), null);
  assert.equal(remember('hc.tv', '1', blocked), false);
  assert.equal(remember('hc.tv', null, blocked), false);
  assert.equal(recall('hc.tv', undefined), null);
});

test('remember, recall and forget', () => {
  const s = memory();
  assert.equal(remember('hc.tv', 1, s), true);
  assert.equal(recall('hc.tv', s), '1');
  remember('hc.tv', null, s);
  assert.equal(recall('hc.tv', s), null);
});

test('W1: when even reading localStorage throws, the page still gets an answer', () => {
  const desc = Object.getOwnPropertyDescriptor(globalThis, 'localStorage');
  Object.defineProperty(globalThis, 'localStorage', { configurable: true, get() { throw new Error('SecurityError: access is denied'); } });
  try {
    assert.equal(recall('hc.tv'), null);
    assert.equal(remember('hc.tv', '1'), false);
  } finally {
    if (desc) Object.defineProperty(globalThis, 'localStorage', desc);
    else delete globalThis.localStorage;
  }
});
