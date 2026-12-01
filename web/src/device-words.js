/** Words and order for the family's devices: one name per device, what tells two apart, and each question asked about one. Pure. */

import { groupDevices } from './store.js';

/** What a device that gave no name is called, on its own waiting screen and in the owner's list. */
export const UNNAMED_DEVICE = 'Unnamed device';

/** The name a device is shown by. */
export function deviceLabel(d) {
  return (d && d.name) || UNNAMED_DEVICE;
}

function codeOf(d) {
  return d && d.role === 'pending' && d.code ? String(d.code) : '';
}

/**
 * What tells a device apart from another with the same name, as [{label, value}]: its approval code while it waits,
 * and the login it is signed in with.
 */
export function deviceFacts(d) {
  const out = [];
  if (codeOf(d)) out.push({ label: 'Code', value: codeOf(d) });
  if (d && d.user) out.push({ label: 'Signed in as', value: d.user });
  return out;
}

/** The name with what tells it apart, for a message: "iPhone (code 4227)", "iPhone (nana@example.com)" or the name. */
export function deviceTag(d) {
  const name = deviceLabel(d);
  if (codeOf(d)) return `${name} (code ${codeOf(d)})`;
  return d && d.user ? `${name} (${d.user})` : name;
}

/** The device as a screen reader says it on a button: the name, its code digit by digit, and its login. */
export function deviceSpoken(d) {
  const parts = [deviceLabel(d)];
  if (codeOf(d)) parts.push(`code ${codeOf(d).split('').join(' ')}`);
  if (d && d.user) parts.push(`signed in as ${d.user}`);
  return parts.join(', ');
}

/**
 * The words for giving a device a role (or blocking it), by its current role: {title, body, confirm, done, danger}.
 * `done` names the device with what tells it apart, so the message says which one was changed.
 */
export function roleWords(d, role) {
  const name = deviceLabel(d);
  const tag = deviceTag(d);
  if (role === 'viewer' && (d.role === 'pending' || d.role === 'blocked')) {
    const check = codeOf(d) ? " Approve only if this code is on the device's screen." : '';
    return { title: `Approve ${name}?`, body: `It will be able to watch the cameras.${check}`, confirm: 'Approve', done: `${tag} can now watch.`, danger: false };
  }
  if (role === 'viewer') return { title: `Make ${name} a viewer?`, body: "It will still watch the cameras, but won't be able to change settings.", confirm: 'Make viewer', done: `${tag} is now a viewer.`, danger: false };
  if (role === 'admin') return { title: `Make ${name} an admin?`, body: 'It will also be able to change settings and approve devices.', confirm: 'Make admin', done: `${tag} is now an admin.`, danger: false };
  return { title: `Block ${name}?`, body: "It won't be able to open Argus.", confirm: 'Block', done: `${tag} is blocked.`, danger: true };
}

/** What a row says in place of its Options when this device may not change that admin. */
export const HUB_ONLY = 'This admin can only be changed on the hub.';

/**
 * Whether this device may lower, block or forget a device, as the server decides it: any device that is not an
 * admin; an admin only when it became one after this device did. An admin with no recorded time (`adminSince`)
 * counts as the earliest of all, so nobody may change it and two such admins cannot change each other. The hub's
 * own page (`me.local`) may change anyone.
 */
export function mayChange(me, devices, d) {
  if (!d || d.role !== 'admin') return true;
  if (me && me.local) return true;
  const own = me && me.id ? (devices || []).find((x) => x.id === me.id) : null;
  if (!own || own.role !== 'admin' || !d.adminSince) return false;
  return !own.adminSince || new Date(own.adminSince).getTime() < new Date(d.adminSince).getTime();
}

/**
 * The choices in a device's Options list, as [{label, value, kind}]. Only what this device may do is listed: an
 * admin it may not change has no choices at all, and its row says HUB_ONLY instead of offering Options.
 */
export function optionChoices(d, allowed = true) {
  if (!allowed) return [];
  const out = [];
  if (d.role !== 'viewer') out.push({ label: 'Make viewer', value: 'viewer' });
  if (d.role !== 'admin') out.push({ label: 'Make admin', value: 'admin' });
  out.push({ label: 'Block', value: 'blocked', kind: 'danger' }, { label: 'Forget', value: 'forget', kind: 'danger' });
  return out;
}

/** The words for forgetting a device. Forgetting a blocked device also lifts its block, and the question says so. */
export function forgetWords(d) {
  const name = deviceLabel(d);
  const body = d.role === 'blocked'
    ? 'This also removes the block. If it opens Argus again, it will show up as a new device waiting for approval.'
    : 'If it opens Argus again, it will have to wait for approval.';
  return { title: `Forget ${name}?`, body, confirm: 'Forget', done: `${deviceTag(d)} was removed.`, danger: true };
}

/**
 * The Settings row for Devices: {text, warn}. Someone waiting comes first. Otherwise it counts the devices that can
 * watch; blocked ones are not counted.
 */
export function devicesSummary(devices) {
  if (!devices) return { text: '', warn: false };
  const g = groupDevices(devices);
  const waiting = g.waiting.length;
  if (waiting) return { text: `${waiting} waiting for approval`, warn: true };
  if (!devices.length) return { text: 'No other devices yet', warn: false };
  const n = g.allowed.length;
  if (!n) return { text: 'No approved devices', warn: false };
  return { text: `${n} ${n === 1 ? 'device' : 'devices'}`, warn: false };
}

/**
 * The order a list is shown in while its screen stays open: devices already shown keep their places and new ones go
 * to the end, so nothing moves under a finger when a device makes contact. `shownIds` is the order last shown.
 */
export function keepOrder(shownIds, devices) {
  const place = new Map((shownIds || []).map((id, i) => [id, i]));
  const rank = (d, i) => (place.has(d.id) ? place.get(d.id) : place.size + i);
  return (devices || []).map((d, i) => ({ d, at: rank(d, i) })).sort((a, b) => a.at - b.at).map((x) => x.d);
}
