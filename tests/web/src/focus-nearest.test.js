import test from 'node:test';
import assert from 'node:assert/strict';
import { nearestIndex } from '../../../web/src/focus.js';

const rect = (left, top, width, height) => ({ left, top, width, height });

test('the nearest remaining element takes focus when the focused one goes away', () => {
  const removed = rect(32, 300, 220, 50);
  const others = [rect(8, 16, 48, 48), rect(392, 420, 92, 44), rect(32, 380, 220, 50)];
  assert.equal(nearestIndex(removed, others), 2);
  assert.equal(nearestIndex(removed, []), -1);
  assert.equal(nearestIndex(removed, [rect(0, 0, 0, 0)]), -1);
});
