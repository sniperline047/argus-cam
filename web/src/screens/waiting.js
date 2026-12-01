/** The screen for a device that is waiting for approval (its name and 4-digit code) or blocked. Checks again by itself. */

import { h, setText } from '../dom.js';
import { store } from '../context.js';
import { deviceLabel } from '../device-words.js';

class WaitingScreen extends HTMLElement {
  connectedCallback() {
    this.className = 'screen screen-waiting';
    this.name = h('span', { class: 'waiting-name' });
    this.code = h('span', { class: 'waiting-code' });
    this.titleEl = h('h1', { class: 'waiting-title' });
    this.body = h('p', { class: 'waiting-body' });
    this.box = h('div', { class: 'card card-pad waiting-box' },
      h('span', { class: 'attention-label' }, h('span', { class: 'dot dot-warning', 'aria-hidden': 'true' }), 'Waiting'),
      h('span', { class: 'waiting-label', text: "On the owner's phone, this device is called" }), this.name,
      h('span', { class: 'waiting-label', text: 'Its code is' }), this.code);
    this.note = h('p', { class: 'muted waiting-note', text: 'This page checks again by itself.' });
    this.append(
      h('div', { class: 'page-header waiting-brand' }, h('span', { class: 'brand' }, h('img', { class: 'brand-mark', src: '/icons/icon.svg', alt: '', width: 28, height: 28 }), 'Argus')),
      h('div', { class: 'waiting-main', role: 'status' }, this.titleEl, this.body, this.box, this.note));
    this.unsub = store.subscribe(() => this.render());
    this.render();
  }

  disconnectedCallback() {
    this.unsub();
  }

  render() {
    const me = store.get().me || {};
    const blocked = me.role === 'blocked';
    setText(this.titleEl, blocked ? 'This device has been blocked' : 'This device is waiting for approval');
    setText(this.body, blocked ? 'Ask the owner if you think this is a mistake. If they approve it again, the cameras appear here by themselves.' : 'Ask the owner to approve this device.');
    this.box.hidden = blocked;
    setText(this.name, deviceLabel({ name: me.device }));
    setText(this.code, me.code || '····');
    this.code.setAttribute('aria-label', me.code ? `Code ${me.code.split('').join(' ')}` : 'No code yet');
  }
}

customElements.define('hc-screen-waiting', WaitingScreen);
