import test from 'node:test';
import assert from 'node:assert/strict';
import { installDom, settle } from '../support/fake-dom.js';
import { okDown, okUp, pressOk, pressArrow, tap, dialogButton } from '../support/input.js';

const START = 1_800_000_000_000;

async function load() {
  const dom = installDom();
  try {
    return await import('../../../web/src/components/feedback.js');
  } finally {
    dom.restore();
  }
}

async function page(t) {
  const dom = installDom();
  t.mock.timers.enable({ apis: ['Date', 'setTimeout'], now: START });
  t.after(() => dom.restore());
  const feedback = await import('../../../web/src/components/feedback.js');
  const opener = dom.document.createElement('button');
  opener.textContent = 'Approve';
  dom.screen.append(opener);
  opener.focus();
  return { dom, opener, ...feedback, wait: (ms) => t.mock.timers.tick(ms) };
}

function answerOf(promise) {
  const box = { settled: false, value: undefined };
  promise.then((v) => {
    box.settled = true;
    box.value = v;
  });
  return box;
}

test('a press is refused just after the dialog opened, while a key is held, and in the place of the opening tap', async () => {
  const { pressAllowed, SETTLE_MS, SAME_PLACE_PX } = await load();
  const byKey = { at: 1000, point: null };
  assert.equal(pressAllowed(byKey, { at: 1000 + SETTLE_MS - 1, point: null, repeat: false }), false, 'too soon');
  assert.equal(pressAllowed(byKey, { at: 1000 + SETTLE_MS, point: null, repeat: false }), true);
  assert.equal(pressAllowed(byKey, { at: 60000, point: null, repeat: true }), false, 'a held key never answers, however long it is held');
  const byTap = { at: 1000, point: { x: 200, y: 367 } };
  assert.equal(pressAllowed(byTap, { at: 60000, point: { x: 201, y: 366 }, repeat: false }), false, 'the same place, even much later');
  assert.equal(pressAllowed(byTap, { at: 60000, point: { x: 200 + SAME_PLACE_PX - 1, y: 367 }, repeat: false }), false);
  assert.equal(pressAllowed(byTap, { at: 60000, point: { x: 200, y: 367 + SAME_PLACE_PX }, repeat: false }), true, 'a tap somewhere else');
  assert.equal(pressAllowed(byTap, { at: 60000, point: null, repeat: false }), true, 'a key or a screen reader press has no place');
  assert.equal(pressAllowed(byTap, { at: 1100, point: { x: 20, y: 20 }, repeat: false }), false, 'a quick second tap somewhere else is still too soon');
});

test('the newest tap or key says how a dialog was opened and how a choice was pressed', async () => {
  const { createGestures } = await load();
  const g = createGestures();
  assert.deepEqual(g.opening(5), { at: 5, point: null });
  g.pointer(10, 20);
  assert.deepEqual(g.opening(6), { at: 6, point: { x: 10, y: 20 } });
  assert.deepEqual(g.press({ detail: 1, clientX: 11, clientY: 21 }, 7), { at: 7, point: { x: 11, y: 21 }, repeat: false });
  g.keyDown(false);
  assert.deepEqual(g.opening(8), { at: 8, point: null }, 'opened with a key: no place');
  assert.deepEqual(g.press({ detail: 0, clientX: 0, clientY: 0 }, 9), { at: 9, point: null, repeat: false });
  g.keyDown(true);
  assert.equal(g.press({ detail: 0 }, 10).repeat, true, 'a press that arrives while a key repeats');
  assert.equal(g.press({ detail: 1, clientX: 1, clientY: 1 }, 10).repeat, false, 'a tap is never a key repeat');
  g.keyUp();
  assert.equal(g.press({ detail: 0 }, 11).repeat, false, 'the key came up');
});

test('a careful dialog is put where none of its choices is under the opening tap', async () => {
  const { choosePlace, clearOf, SAME_PLACE_PX } = await load();
  const button = { left: 50, top: 340, width: 300, height: 44 };
  assert.equal(clearOf({ x: 200, y: 367 }, button, 0), false);
  assert.equal(clearOf({ x: 200, y: 330 }, button, 0), true);
  assert.equal(clearOf({ x: 200, y: 330 }, button, SAME_PLACE_PX), false, 'near counts as under');
  assert.equal(clearOf({ x: 200, y: 340 - SAME_PLACE_PX - 1 }, button, SAME_PLACE_PX), true);
  const rects = { '': [button], 'dialog-high': [{ ...button, top: 120 }], 'dialog-low': [{ ...button, top: 560 }] };
  const asked = [];
  const rectsAt = (place) => {
    asked.push(place);
    return rects[place];
  };
  assert.equal(choosePlace(null, rectsAt), '', 'opened with a key: the middle');
  assert.deepEqual(asked, []);
  assert.equal(choosePlace({ x: 200, y: 600 }, rectsAt), '', 'the tap was nowhere near: the middle');
  assert.equal(choosePlace({ x: 200, y: 367 }, rectsAt), 'dialog-high', 'the button would open under the finger: move up');
  assert.equal(choosePlace({ x: 200, y: 367 }, (p) => (p === 'dialog-high' ? [{ ...button, top: 330 }] : rects[p])), 'dialog-low');
  assert.equal(choosePlace({ x: 200, y: 367 }, () => [button]), '', 'nowhere is clear: the middle, and the tap is refused by its place');
});

test('a careful question opens on Cancel, so OK pressed again cancels it', async (t) => {
  const { dom, opener, confirmAction, wait } = await page(t);
  const answer = answerOf(confirmAction({ title: 'Approve iPhone?', body: 'It will be able to watch the cameras.', confirm: 'Approve' }));
  assert.equal(dom.dialog.open, true);
  assert.equal(dom.document.activeElement, dialogButton(dom, 'Cancel'));
  wait(2000);
  pressOk(dom);
  await settle();
  assert.deepEqual(answer, { settled: true, value: false });
  assert.equal(dom.dialog.open, false);
  assert.equal(dom.document.activeElement, opener, 'focus goes back to the button that asked');
});

test('a careful question is answered by a move and then OK', async (t) => {
  const { dom, confirmAction, wait } = await page(t);
  const answer = answerOf(confirmAction({ title: 'Approve iPhone?', confirm: 'Approve' }));
  wait(2000);
  pressArrow(dom);
  dialogButton(dom, 'Approve').focus();
  pressOk(dom);
  await settle();
  assert.deepEqual(answer, { settled: true, value: true });
});

test('the confirming button takes no press while the dialog has only just opened', async (t) => {
  const { dom, confirmAction, SETTLE_MS, wait } = await page(t);
  const answer = answerOf(confirmAction({ title: 'Block iPhone?', confirm: 'Block', danger: true }));
  const block = dialogButton(dom, 'Block');
  block.click();
  wait(SETTLE_MS - 1);
  block.click();
  await settle();
  assert.equal(answer.settled, false);
  assert.equal(dom.dialog.open, true);
  wait(1);
  block.click();
  await settle();
  assert.deepEqual(answer, { settled: true, value: true });
});

test('a held OK never answers a careful question, even with the confirming button focused', async (t) => {
  const { dom, confirmAction, wait } = await page(t);
  const answer = answerOf(confirmAction({ title: 'Approve iPhone?', confirm: 'Approve' }));
  wait(2000);
  const approve = dialogButton(dom, 'Approve');
  approve.focus();
  dom.document.fire('keydown', { key: 'Enter', repeat: true });
  approve.click();
  await settle();
  assert.equal(answer.settled, false, 'a press that arrives while the key repeats is refused by the dialog itself');
  for (let i = 0; i < 40; i++) {
    okDown(dom, true);
    wait(35);
  }
  await settle();
  assert.equal(answer.settled, false);
  okUp(dom);
  pressOk(dom);
  await settle();
  assert.deepEqual(answer, { settled: true, value: true }, 'let go and pressed again: a press of its own');
});

test('a second tap in the place of the first never answers a careful question', async (t) => {
  const { dom, opener, confirmAction, wait } = await page(t);
  dom.document.fire('pointerdown', { clientX: 200, clientY: 367 });
  const answer = answerOf(confirmAction({ title: 'Approve iPhone?', confirm: 'Approve' }));
  const approve = dialogButton(dom, 'Approve');
  wait(150);
  tap(dom, approve, 201, 366);
  await settle();
  assert.equal(answer.settled, false, 'a double tap');
  wait(5000);
  tap(dom, approve, 204, 370);
  await settle();
  assert.equal(answer.settled, false, 'the same place again, much later');
  tap(dom, approve, 200, 520);
  await settle();
  assert.deepEqual(answer, { settled: true, value: true }, 'a tap on the button somewhere else');
  assert.equal(dom.document.activeElement, opener);
});

test('Cancel always works at once', async (t) => {
  const { dom, confirmAction } = await page(t);
  dom.document.fire('pointerdown', { clientX: 200, clientY: 367 });
  const answer = answerOf(confirmAction({ title: 'Forget iPhone?', confirm: 'Forget', danger: true }));
  tap(dom, dialogButton(dom, 'Cancel'), 200, 367);
  await settle();
  assert.deepEqual(answer, { settled: true, value: false });
});

test('every choice of a careful list is protected the same way', async (t) => {
  const { dom, ask, wait } = await page(t);
  const choices = [{ label: 'Make admin', value: 'admin' }, { label: 'Block', value: 'blocked', kind: 'danger' }, { label: 'Forget', value: 'forget', kind: 'danger' }];
  const answer = answerOf(ask({ title: 'Living room TV', body: 'Viewer', choices, careful: true }));
  assert.equal(dom.document.activeElement, dialogButton(dom, 'Cancel'));
  for (const label of ['Make admin', 'Block', 'Forget']) dialogButton(dom, label).click();
  await settle();
  assert.equal(answer.settled, false);
  wait(1000);
  dialogButton(dom, 'Make admin').click();
  await settle();
  assert.deepEqual(answer, { settled: true, value: 'admin' });
});

test('an ordinary question still opens on its first choice', async (t) => {
  const { dom, ask } = await page(t);
  const answer = answerOf(ask({ title: 'Use the TV layout?', choices: [{ label: 'Use the TV layout', value: true, kind: 'primary' }], cancelLabel: 'Not now' }));
  assert.equal(dom.document.activeElement, dialogButton(dom, 'Use the TV layout'));
  pressOk(dom);
  await settle();
  assert.deepEqual(answer, { settled: true, value: true });
});

test('the dialog says what it is about to a screen reader: title, what tells the device apart, and the body', async (t) => {
  const { dom, confirmAction, ask } = await page(t);
  confirmAction({ title: 'Approve iPhone?', facts: [{ label: 'Code', value: '4227' }, { label: 'Signed in as', value: 'nana@example.com' }], body: 'It will be able to watch the cameras.', confirm: 'Approve' });
  assert.equal(dom.dialog.getAttribute('aria-labelledby'), 'dialog-title');
  assert.equal(dom.dialog.getAttribute('aria-describedby'), 'dialog-facts dialog-body');
  assert.equal(dom.document.getElementById('dialog-facts').textContent, 'Code4227Signed in asnana@example.com');
  assert.equal(dom.document.getElementById('dialog-body').textContent, 'It will be able to watch the cameras.');
  dialogButton(dom, 'Cancel').click();
  ask({ title: 'Pick a day', choices: [{ label: 'Today', value: 't' }] });
  assert.equal(dom.dialog.hasAttribute('aria-describedby'), false);
  assert.equal(dom.document.getElementById('dialog-facts'), null);
});
