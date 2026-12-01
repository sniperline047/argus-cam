/** Devices: approve waiting devices by their code, change roles, block, approve again and forget, each with a confirmation. */

import { h, reconcile, setText } from '../dom.js';
import { store, api, app, mutate } from '../context.js';
import { groupDevices, isSelf } from '../store.js';
import { deviceLabel, deviceFacts, deviceSpoken, roleWords, forgetWords, keepOrder, mayChange, optionChoices, HUB_ONLY } from '../device-words.js';
import { formatAgo, roleName } from '../format.js';
import { pageHeader, emptyState, skeleton, whileBusy, button } from '../components/ui.js';
import { ask, confirmAction, toast } from '../components/feedback.js';

async function act(run, done, doing) {
  const res = await mutate(run, doing);
  if (res.ok) toast(done);
  await app.refresh('devices');
}

async function setRole(d, role) {
  const words = roleWords(d, role);
  if (!(await confirmAction({ title: words.title, facts: deviceFacts(d), body: words.body, confirm: words.confirm, danger: words.danger }))) return;
  await act(() => api.setRole(d.id, role), words.done, `change ${deviceLabel(d)}`);
}

async function forget(d) {
  const words = forgetWords(d);
  if (!(await confirmAction({ title: words.title, facts: deviceFacts(d), body: words.body, confirm: words.confirm, danger: words.danger }))) return;
  await act(() => api.forget(d.id), words.done, `forget ${deviceLabel(d)}`);
}

async function options(d) {
  const choices = optionChoices(d, mayChange(store.get().me, store.get().devices, d));
  if (!choices.length) return;
  const v = await ask({ title: deviceLabel(d), facts: deviceFacts(d), body: `${roleName(d.role)} · Last used ${formatAgo(d.lastSeen)}`, choices, careful: true });
  if (v === 'forget') await forget(d);
  else if (v) await setRole(d, v);
}

/**
 * A button that changes one device. When its row goes, focus rests on the nearest row, not on the same button of
 * another device.
 */
function deviceButton(opts) {
  const b = button(opts);
  b.dataset.focusAfter = 'row';
  return b;
}

/** Marks a row as a place where focus may rest: it can hold focus, and pressing OK on it does nothing. */
function restingRow(el) {
  el.setAttribute('tabindex', '-1');
  el.setAttribute('role', 'group');
  el.setAttribute('data-focus-rest', '');
  return el;
}

function waitingCard() {
  const name = h('span', { class: 'device-name' });
  const sub = h('span', { class: 'row-sub' });
  const user = h('span', { class: 'row-sub' });
  const code = h('span', { class: 'device-code' });
  const approve = deviceButton({ label: 'Approve', kind: 'primary', size: 'lg' });
  const block = deviceButton({ label: 'Block', kind: 'secondary', size: 'lg' });
  const el = restingRow(h('div', { class: 'card card-pad device-waiting' },
    h('div', { class: 'device-top' },
      h('span', { class: 'row-text' },
        h('span', { class: 'attention-label' }, h('span', { class: 'dot dot-warning', 'aria-hidden': 'true' }), 'Waiting for approval'),
        name, user, sub),
      h('div', { class: 'device-code-box' }, h('span', { class: 'row-sub', text: 'Its code' }), code)),
    h('div', { class: 'device-actions' }, approve, block)));
  el.update = (d) => {
    const spoken = deviceSpoken(d);
    setText(name, deviceLabel(d));
    setText(user, d.user ? `Signed in as ${d.user}` : '');
    user.hidden = !d.user;
    setText(sub, `Opened Argus ${formatAgo(d.firstSeen || d.lastSeen)}`);
    setText(code, d.code || '----');
    code.setAttribute('aria-label', `Code ${(d.code || '').split('').join(' ')}`);
    el.setAttribute('aria-label', `${spoken}, waiting for approval`);
    approve.dataset.focusKey = `allow-${d.id}`;
    block.dataset.focusKey = `block-${d.id}`;
    approve.setAttribute('aria-label', `Approve ${spoken}`);
    block.setAttribute('aria-label', `Block ${spoken}`);
    approve.onclick = () => whileBusy([approve, block], () => setRole(d, 'viewer'));
    block.onclick = () => whileBusy([approve, block], () => setRole(d, 'blocked'));
  };
  return el;
}

function allowedRow() {
  const name = h('span', { class: 'row-title' });
  const sub = h('span', { class: 'row-sub' });
  const hubOnly = h('span', { class: 'row-sub', text: HUB_ONLY, hidden: true });
  const more = deviceButton({ label: 'Options', size: 'sm' });
  const el = restingRow(h('div', { class: 'row device-row' }, h('span', { class: 'row-text' }, name, sub, hubOnly), more));
  el.update = (d) => {
    const self = isSelf(d, store.get().me, store.get().devices);
    const locked = !self && !mayChange(store.get().me, store.get().devices, d);
    const spoken = deviceSpoken(d);
    setText(name, deviceLabel(d));
    const used = self ? 'This device' : `Last used ${formatAgo(d.lastSeen)}`;
    setText(sub, `${roleName(d.role)} · ${used}${d.user ? ` · ${d.user}` : ''}`);
    el.setAttribute('aria-label', `${spoken}, ${roleName(d.role)}`);
    hubOnly.hidden = !locked;
    more.hidden = self || locked;
    more.dataset.focusKey = `change-${d.id}`;
    more.setAttribute('aria-label', `Options for ${spoken}`);
    more.onclick = () => whileBusy([more], () => options(d));
  };
  return el;
}

function blockedRow() {
  const name = h('span', { class: 'row-title' });
  const sub = h('span', { class: 'row-sub' });
  const approve = deviceButton({ label: 'Approve', size: 'sm' });
  const forgetBtn = deviceButton({ label: 'Forget', size: 'sm' });
  const el = restingRow(h('div', { class: 'row device-row' }, h('span', { class: 'row-text' }, name, sub), h('span', { class: 'row-actions' }, approve, forgetBtn)));
  el.update = (d) => {
    const spoken = deviceSpoken(d);
    setText(name, deviceLabel(d));
    const used = d.lastSeen ? `Last used ${formatAgo(d.lastSeen)}` : 'Blocked';
    setText(sub, `${used}${d.user ? ` · ${d.user}` : ''}`);
    el.setAttribute('aria-label', `${spoken}, blocked`);
    approve.dataset.focusKey = `unblock-${d.id}`;
    forgetBtn.dataset.focusKey = `forget-${d.id}`;
    approve.setAttribute('aria-label', `Approve ${spoken}`);
    forgetBtn.setAttribute('aria-label', `Forget ${spoken}`);
    approve.onclick = () => whileBusy([approve, forgetBtn], () => setRole(d, 'viewer'));
    forgetBtn.onclick = () => whileBusy([approve, forgetBtn], () => forget(d));
  };
  return el;
}

class DevicesScreen extends HTMLElement {
  connectedCallback() {
    this.className = 'screen screen-devices';
    this.waitTitle = h('h2', { class: 'section-title' });
    this.waitNote = h('p', { class: 'device-warning', text: "Approve a device only if its code is on that device's screen." });
    this.waitList = h('div', { class: 'device-list' });
    this.allowTitle = h('h2', { class: 'section-title' });
    this.allowList = h('div', { class: 'card device-list-card' });
    this.blockTitle = h('h2', { class: 'section-title' });
    this.blockList = h('div', { class: 'card device-list-card' });
    this.waitSec = h('section', { class: 'section' }, this.waitTitle, this.waitNote, this.waitList);
    this.allowSec = h('section', { class: 'section' }, this.allowTitle, this.allowList);
    this.blockSec = h('section', { class: 'section' }, this.blockTitle, this.blockList);
    this.empty = emptyState({ iconName: 'device', text: 'No other devices yet', detail: 'When someone opens Argus on a new phone or TV, it will appear here for you to approve.' });
    this.lead = h('p', { class: 'page-lead' });
    this.loading = h('div', {}, ...skeleton('row', 3));
    this.append(pageHeader({ title: 'Devices', backHref: '#/settings', backLabel: 'Back to settings' }),
      this.lead, this.loading, this.empty, this.waitSec, this.allowSec, this.blockSec);
    this.shown = { waiting: [], allowed: [], blocked: [] };
    this.unsub = store.subscribe(() => this.render());
    app.refresh('devices');
    this.render();
  }

  /** One list of the screen in the order it keeps while the screen is open. */
  ordered(kind, devices) {
    const list = keepOrder(this.shown[kind], devices);
    this.shown[kind] = list.map((d) => d.id);
    return list;
  }

  disconnectedCallback() {
    this.unsub();
  }

  render() {
    setText(this.lead, store.get().ptzEnabled
      ? 'Viewers can watch the cameras. Admins can also change settings, approve devices and move the cameras.'
      : 'Viewers can watch the cameras. Admins can also change settings and approve devices.');
    const list = store.get().devices;
    this.loading.hidden = !!list;
    if (!list) {
      this.empty.hidden = true;
      this.waitSec.hidden = this.allowSec.hidden = this.blockSec.hidden = true;
      return;
    }
    const g = groupDevices(list);
    this.empty.hidden = list.length > 0;
    this.waitSec.hidden = !g.waiting.length;
    this.allowSec.hidden = !g.allowed.length;
    this.blockSec.hidden = !g.blocked.length;
    setText(this.waitTitle, `New · ${g.waiting.length}`);
    setText(this.allowTitle, `Approved · ${g.allowed.length}`);
    setText(this.blockTitle, `Blocked · ${g.blocked.length}`);
    reconcile(this.waitList, this.ordered('waiting', g.waiting), (d) => d.id, waitingCard, (el, d) => el.update(d));
    reconcile(this.allowList, this.ordered('allowed', g.allowed), (d) => d.id, allowedRow, (el, d) => el.update(d));
    reconcile(this.blockList, this.ordered('blocked', g.blocked), (d) => d.id, blockedRow, (el, d) => el.update(d));
  }
}

customElements.define('hc-screen-devices', DevicesScreen);
