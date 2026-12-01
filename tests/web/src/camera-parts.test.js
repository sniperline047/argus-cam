import test from 'node:test';
import assert from 'node:assert/strict';
import { installDom } from '../support/fake-dom.js';

async function parts(t) {
  const dom = installDom();
  t.after(() => dom.restore());
  return { dom, ...(await import('../../../web/src/components/camera-parts.js')), ...(await import('../../../web/src/components/ui.js')) };
}

test('Add camera is a link when a camera can be added, and a switched-off button with its reason when not', async (t) => {
  const { addCameraAction } = await parts(t);
  const link = addCameraAction({ atHome: true, count: 3 });
  assert.equal(link.tagName, 'A');
  assert.equal(link.getAttribute('href'), '#/settings/cameras/add');
  assert.equal(link.textContent, 'Add camera');
  assert.equal(link.dataset.reason, '');

  for (const [opts, reason] of [[{ atHome: false, count: 3 }, 'Argus is away from home'], [{ atHome: true, count: 16 }, 'There are already 16 cameras, the most Argus can keep.']]) {
    const off = addCameraAction(opts);
    const button = off.querySelector('button');
    assert.equal(button.disabled, true);
    assert.equal(off.dataset.reason, reason);
    const line = off.querySelector('.disabled-reason');
    assert.equal(line.textContent, reason, 'the reason is on the page, not only for screen readers');
    assert.equal(button.getAttribute('aria-describedby'), line.id);
    assert.equal(off.querySelector('a'), null, 'no way in while it cannot work');
  }
});

test('switching controls off shows one reason and ties it to each; switching on gives a box its hint back', async (t) => {
  const { reasonLine, switchOff, button } = await parts(t);
  const { h } = await import('../../../web/src/dom.js');
  const line = reasonLine();
  const b = button({ label: 'Check' });
  const input = h('input', { type: 'text', 'aria-describedby': 'hint-1', dataset: { hint: 'hint-1' } });
  assert.equal(line.hidden, true);
  switchOff(line, [b, input], 'Argus is away from home');
  assert.equal(line.hidden, false);
  assert.equal(line.textContent, 'Argus is away from home');
  assert.deepEqual([b.disabled, input.disabled], [true, true]);
  assert.deepEqual([b.getAttribute('aria-describedby'), input.getAttribute('aria-describedby')], [line.id, line.id]);
  switchOff(line, [b, input], '');
  assert.equal(line.hidden, true);
  assert.deepEqual([b.disabled, input.disabled], [false, false]);
  assert.equal(b.getAttribute('aria-describedby'), null);
  assert.equal(input.getAttribute('aria-describedby'), 'hint-1');
});

test('a working button says what it is doing, stays in place, and gets its own words back', async (t) => {
  const { setWorking, setPrimary, button, isBusy } = await parts(t);
  const b = button({ label: 'Look for cameras', kind: 'primary' });
  setWorking(b, true, 'Looking');
  assert.equal(b.textContent, 'Looking');
  assert.equal(isBusy(b), true);
  assert.equal(b.disabled, false, 'it keeps the focus while it works');
  setWorking(b, false);
  assert.equal(b.textContent, 'Look for cameras');
  assert.equal(isBusy(b), false);
  setPrimary(b, false);
  assert.deepEqual([b.classList.contains('btn-primary'), b.classList.contains('btn-secondary')], [false, true]);
  setPrimary(b, true);
  assert.deepEqual([b.classList.contains('btn-primary'), b.classList.contains('btn-secondary')], [true, false]);
});

test('the address box asks a phone for digits and the dot, and is named for a screen reader', async (t) => {
  const { addressCheck } = await parts(t);
  const check = addressCheck({ label: 'New address', focusPrefix: 'x' });
  assert.equal(check.input.getAttribute('inputmode'), 'decimal');
  assert.equal(check.input.getAttribute('type'), 'text', 'not a number box: an address is not a number');
  assert.equal(check.input.getAttribute('autocomplete'), 'off');
  const label = check.field.querySelector('label');
  assert.equal(label.textContent, 'New address');
  assert.equal(label.getAttribute('for'), check.input.id);
  assert.equal(check.field.querySelector(`#${check.input.getAttribute('aria-describedby')}`).textContent, 'Four numbers with dots between them, like 192.168.1.20.');
  assert.equal(check.passed(), null);
  assert.equal(check.result.getAttribute('role'), 'status');
});
