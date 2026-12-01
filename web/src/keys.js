/** What a key press means for the page, worked out without touching the page. Pure. */

import { keyDirection, isBackKey } from './focus.js';

/**
 * Decides what a key does. Returns {type, direction}, where type is one of:
 * "dialog-cancel" (Back while a dialog is open: it closes as if cancelled), "dialog-move" (arrows inside a dialog),
 * "back", "move" (arrow navigation), "activate" (OK on a focusable row that is not a button or link), "hold" (OK
 * being held down: it presses nothing, so a held OK never answers a question or presses a second button) or "none".
 * While typing, Left and Right stay with the text; in a one-line box (`oneLine`) Up and Down still move on, so a TV
 * remote can leave the box.
 */
export function keyAction({ key, keyCode, dialogOpen = false, typing = false, oneLine = false, staticRow = false, repeat = false }) {
  const direction = keyDirection(key);
  const back = isBackKey(key, keyCode) && !(typing && key === 'Backspace');
  if (repeat && key === 'Enter' && !typing) return { type: 'hold', direction: null };
  if (dialogOpen) {
    if (back) return { type: 'dialog-cancel', direction: null };
    if (direction) return { type: 'dialog-move', direction };
    return { type: 'none', direction: null };
  }
  if (back) return { type: 'back', direction: null };
  if (direction && (!typing || (oneLine && (direction === 'up' || direction === 'down')))) return { type: 'move', direction };
  if (key === 'Enter' && staticRow) return { type: 'activate', direction: null };
  return { type: 'none', direction: null };
}

/**
 * Which key the open screen may handle first: "back", "arrow" or "ok", or null. While a dialog is open the screen
 * gets nothing, so OK always reaches the dialog's focused button.
 */
export function screenKey(action, key, dialogOpen = false) {
  if (dialogOpen || !action) return null;
  if (action.type === 'back') return 'back';
  if (action.type === 'move') return 'arrow';
  return key === 'Enter' ? 'ok' : null;
}
