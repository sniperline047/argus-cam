import test from 'node:test';
import assert from 'node:assert/strict';
import { keyAction, screenKey } from '../../../web/src/keys.js';

test('Back closes an open dialog, whichever Back key the remote sends', () => {
  for (const k of [{ key: 'Escape' }, { key: 'Backspace' }, { key: 'GoBack' }, { key: 'BrowserBack' }, { key: 'Unidentified', keyCode: 461 }, { key: 'XF86Back', keyCode: 10009 }]) {
    assert.equal(keyAction({ ...k, dialogOpen: true }).type, 'dialog-cancel', JSON.stringify(k));
  }
});

test('arrows move inside an open dialog; OK is left to the button', () => {
  assert.deepEqual(keyAction({ key: 'ArrowDown', dialogOpen: true }), { type: 'dialog-move', direction: 'down' });
  assert.equal(keyAction({ key: 'Enter', dialogOpen: true }).type, 'none');
});

test('without a dialog: Back, arrows and OK on a row', () => {
  assert.equal(keyAction({ key: 'Escape' }).type, 'back');
  assert.deepEqual(keyAction({ key: 'ArrowLeft' }), { type: 'move', direction: 'left' });
  assert.equal(keyAction({ key: 'Enter', staticRow: true }).type, 'activate');
  assert.equal(keyAction({ key: 'Enter' }).type, 'none');
  assert.equal(keyAction({ key: 'a' }).type, 'none');
});

test('in a one-line text box Up and Down move on, so a remote can leave it; Left and Right stay with the text', () => {
  assert.deepEqual(keyAction({ key: 'ArrowDown', typing: true, oneLine: true }), { type: 'move', direction: 'down' });
  assert.deepEqual(keyAction({ key: 'ArrowUp', typing: true, oneLine: true }), { type: 'move', direction: 'up' });
  assert.equal(keyAction({ key: 'ArrowLeft', typing: true, oneLine: true }).type, 'none');
  assert.equal(keyAction({ key: 'ArrowRight', typing: true, oneLine: true }).type, 'none');
  assert.equal(keyAction({ key: 'ArrowDown', typing: true }).type, 'none', 'any other box keeps all four arrows');
  assert.equal(keyAction({ key: 'Backspace', typing: true, oneLine: true }).type, 'none', 'Backspace still deletes');
  assert.equal(keyAction({ key: 'Enter', typing: true, oneLine: true, repeat: true }).type, 'none');
});

test('typing keeps Backspace and the arrows for the text box', () => {
  assert.equal(keyAction({ key: 'Backspace', typing: true }).type, 'none');
  assert.equal(keyAction({ key: 'ArrowLeft', typing: true }).type, 'none');
  assert.equal(keyAction({ key: 'Escape', typing: true }).type, 'back');
  assert.equal(keyAction({ key: 'Backspace', typing: true, dialogOpen: true }).type, 'none');
});

test('while a dialog is open the screen gets no keys, so OK reaches the dialog button the first time', () => {
  for (const key of ['Enter', 'ArrowDown', 'Escape', 'a']) {
    const action = keyAction({ key, dialogOpen: true });
    assert.equal(screenKey(action, key, true), null, key);
  }
  assert.equal(screenKey(keyAction({ key: 'Enter' }), 'Enter'), 'ok');
  assert.equal(screenKey(keyAction({ key: 'ArrowUp' }), 'ArrowUp'), 'arrow');
  assert.equal(screenKey(keyAction({ key: 'Escape' }), 'Escape'), 'back');
  assert.equal(screenKey(keyAction({ key: 'a' }), 'a'), null);
});

test('a held OK presses nothing, in a dialog or on the page', () => {
  assert.equal(keyAction({ key: 'Enter', repeat: true, dialogOpen: true }).type, 'hold');
  assert.equal(keyAction({ key: 'Enter', repeat: true }).type, 'hold');
  assert.equal(keyAction({ key: 'Enter', repeat: true, staticRow: true }).type, 'hold');
  assert.equal(screenKey(keyAction({ key: 'Enter', repeat: true }), 'Enter'), 'ok', 'the screen is not asked either: the page stops at "hold" first');
  assert.equal(keyAction({ key: 'Enter', repeat: false, dialogOpen: true }).type, 'none', 'a press of its own is left to the button');
  assert.equal(keyAction({ key: 'Enter', repeat: true, typing: true }).type, 'none', 'a text box keeps its own keys');
  assert.deepEqual(keyAction({ key: 'ArrowDown', repeat: true }), { type: 'move', direction: 'down' }, 'a held arrow still moves');
  assert.deepEqual(keyAction({ key: 'ArrowDown', repeat: true, dialogOpen: true }), { type: 'dialog-move', direction: 'down' });
  assert.equal(keyAction({ key: 'Escape', repeat: true, dialogOpen: true }).type, 'dialog-cancel', 'a held Back still only cancels');
});
