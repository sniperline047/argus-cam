import test from 'node:test';
import assert from 'node:assert/strict';
import { installDom } from '../support/fake-dom.js';

const BROWSER_OWN = ['remove', 'append', 'prepend', 'before', 'after', 'replaceWith', 'replaceChildren', 'focus', 'blur', 'click', 'closest', 'matches', 'contains',
  'animate', 'scroll', 'scrollTo', 'scrollBy', 'scrollIntoView', 'attachShadow', 'cloneNode', 'normalize', 'insertBefore', 'appendChild', 'removeChild',
  'querySelector', 'querySelectorAll', 'getAttribute', 'setAttribute', 'removeAttribute', 'hasAttribute', 'toggleAttribute', 'addEventListener',
  'removeEventListener', 'dispatchEvent', 'requestFullscreen', 'showPopover', 'hidePopover', 'togglePopover', 'getBoundingClientRect', 'title', 'hidden',
  'id', 'className', 'classList', 'dataset', 'style', 'lang', 'dir', 'slot', 'role', 'children', 'part', 'inert', 'translate', 'draggable', 'tabIndex', 'nonce'];

const ELEMENTS = ['hc-screen-live', 'hc-screen-camera', 'hc-screen-activity', 'hc-screen-recordings', 'hc-screen-settings', 'hc-screen-server', 'hc-screen-devices',
  'hc-screen-alerts', 'hc-screen-storage', 'hc-screen-cameras', 'hc-screen-camera-settings', 'hc-screen-camera-add', 'hc-screen-camera-address', 'hc-screen-waiting',
  'hc-camera-tile', 'hc-nav', 'hc-timeline'];

test('no screen or component gives a method the name of one the browser already has on every element', async (t) => {
  const dom = installDom();
  t.after(() => dom.restore());
  for (const m of ['live', 'camera', 'activity', 'recordings', 'settings', 'devices', 'settings-forms', 'camera-setup', 'waiting']) await import(`../../../web/src/screens/${m}.js`);
  await import('../../../web/src/components/nav.js');
  const problems = [];
  for (const tag of ELEMENTS) {
    const Cls = customElements.get(tag);
    assert.ok(Cls, `${tag} is defined`);
    for (let p = Cls.prototype; p && p !== HTMLElement.prototype; p = Object.getPrototypeOf(p)) {
      for (const name of Object.getOwnPropertyNames(p)) if (BROWSER_OWN.includes(name)) problems.push(`${tag}: ${name}()`);
    }
  }
  assert.deepEqual(problems, [], 'such a method would run whenever the page removes or focuses the element');
});
