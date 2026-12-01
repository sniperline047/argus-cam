import test from 'node:test';
import assert from 'node:assert/strict';
import { whileBusy, isBusy, setBusy } from '../../../web/src/components/ui.js';

function fakeButton() {
  const attrs = new Map();
  return {
    getAttribute: (k) => (attrs.has(k) ? attrs.get(k) : null),
    setAttribute: (k, v) => attrs.set(k, String(v)),
    hasAttribute: (k) => attrs.has(k),
    removeAttribute: (k) => attrs.delete(k),
  };
}

test('a second press while the request is in flight does nothing', async () => {
  const allow = fakeButton();
  const block = fakeButton();
  let release;
  let runs = 0;
  const first = whileBusy([allow, block], () => { runs++; return new Promise((r) => { release = r; }); });
  assert.equal(isBusy(allow), true);
  assert.equal(isBusy(block), true, 'the other button of the same card waits too');
  assert.equal(allow.getAttribute('aria-disabled'), 'true');
  await whileBusy([allow], () => { runs++; });
  await whileBusy([block], () => { runs++; });
  assert.equal(runs, 1);
  release();
  await first;
  assert.equal(isBusy(allow), false);
  assert.equal(allow.hasAttribute('aria-disabled'), false);
  await whileBusy([allow], () => { runs++; });
  assert.equal(runs, 2);
});

test('the loading state ends even when the action fails', async () => {
  const b = fakeButton();
  await assert.rejects(whileBusy([b], async () => { throw new Error('no'); }));
  assert.equal(isBusy(b), false);
  setBusy(b, true);
  assert.equal(isBusy(b), true);
});
