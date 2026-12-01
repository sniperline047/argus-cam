import test from 'node:test';
import assert from 'node:assert/strict';
import * as w from '../../../web/src/device-words.js';

const waiting = { id: 'n1', name: 'iPhone', user: 'nana@example.com', role: 'pending', code: '4227' };
const viewer = { id: 'n2', name: 'iPhone', user: 'papa@example.com', role: 'viewer' };
const blocked = { id: 'n3', name: 'Neighbour laptop', user: '', role: 'blocked' };

test('a device with no name has one name everywhere', () => {
  assert.equal(w.UNNAMED_DEVICE, 'Unnamed device');
  assert.equal(w.deviceLabel({ name: '' }), 'Unnamed device');
  assert.equal(w.deviceLabel({}), 'Unnamed device');
  assert.equal(w.deviceLabel(null), 'Unnamed device');
  assert.equal(w.deviceLabel({ name: 'Living room TV' }), 'Living room TV');
  assert.equal(w.roleWords({ name: '', role: 'pending', code: '1111' }, 'viewer').title, 'Approve Unnamed device?');
});

test('two devices with the same name are told apart by code and login', () => {
  assert.deepEqual(w.deviceFacts(waiting), [{ label: 'Code', value: '4227' }, { label: 'Signed in as', value: 'nana@example.com' }]);
  assert.deepEqual(w.deviceFacts(viewer), [{ label: 'Signed in as', value: 'papa@example.com' }]);
  assert.deepEqual(w.deviceFacts(blocked), []);
  assert.equal(w.deviceTag(waiting), 'iPhone (code 4227)');
  assert.equal(w.deviceTag(viewer), 'iPhone (papa@example.com)');
  assert.equal(w.deviceTag(blocked), 'Neighbour laptop');
  assert.equal(w.deviceSpoken(waiting), 'iPhone, code 4 2 2 7, signed in as nana@example.com');
  assert.equal(w.deviceSpoken(viewer), 'iPhone, signed in as papa@example.com');
  assert.notEqual(w.deviceSpoken(waiting), w.deviceSpoken({ ...waiting, id: 'n9', code: '1775' }), 'two waiting iPhones are spoken differently');
});

test('a code is only shown for a device that is waiting', () => {
  assert.deepEqual(w.deviceFacts({ ...viewer, code: '9999' }), [{ label: 'Signed in as', value: 'papa@example.com' }]);
  assert.equal(w.deviceTag({ ...blocked, code: '9999' }), 'Neighbour laptop');
});

test('the question and the message for each change', () => {
  const approve = w.roleWords(waiting, 'viewer');
  assert.equal(approve.title, 'Approve iPhone?');
  assert.equal(approve.body, "It will be able to watch the cameras. Approve only if this code is on the device's screen.");
  assert.equal(approve.confirm, 'Approve');
  assert.equal(approve.done, 'iPhone (code 4227) can now watch.');
  assert.equal(approve.danger, false);
  const again = w.roleWords(blocked, 'viewer');
  assert.equal(again.title, 'Approve Neighbour laptop?');
  assert.equal(again.body, 'It will be able to watch the cameras.');
  assert.equal(w.roleWords(viewer, 'admin').done, 'iPhone (papa@example.com) is now an admin.');
  assert.equal(w.roleWords({ ...viewer, role: 'admin' }, 'viewer').title, 'Make iPhone a viewer?');
  const block = w.roleWords(waiting, 'blocked');
  assert.equal(block.title, 'Block iPhone?');
  assert.equal(block.done, 'iPhone (code 4227) is blocked.');
  assert.equal(block.danger, true);
});

test('forgetting a blocked device says that the block goes too', () => {
  const plain = w.forgetWords(viewer);
  assert.equal(plain.title, 'Forget iPhone?');
  assert.equal(plain.body, 'If it opens Argus again, it will have to wait for approval.');
  assert.equal(plain.done, 'iPhone (papa@example.com) was removed.');
  assert.equal(plain.danger, true);
  const lifted = w.forgetWords(blocked);
  assert.match(lifted.body, /removes the block/);
  assert.match(lifted.body, /waiting for approval/);
  assert.notEqual(lifted.body, plain.body);
});

test('the Settings row counts the devices that can watch, not the blocked ones', () => {
  const allowed = (n) => Array.from({ length: n }, (_, i) => ({ id: `a${i}`, role: i % 2 ? 'admin' : 'viewer' }));
  const blockedOnes = [{ id: 'b1', role: 'blocked' }, { id: 'b2', role: 'blocked' }];
  assert.deepEqual(w.devicesSummary([...allowed(12), ...blockedOnes]), { text: '12 devices', warn: false });
  assert.deepEqual(w.devicesSummary([...allowed(1), ...blockedOnes]), { text: '1 device', warn: false });
  assert.deepEqual(w.devicesSummary([blockedOnes[0]]), { text: 'No approved devices', warn: false });
  assert.deepEqual(w.devicesSummary([]), { text: 'No other devices yet', warn: false });
  assert.deepEqual(w.devicesSummary(null), { text: '', warn: false });
  assert.deepEqual(w.devicesSummary([...allowed(3), ...blockedOnes, { id: 'p1', role: 'pending' }, { id: 'p2', role: 'pending' }]), { text: '2 waiting for approval', warn: true });
});

test('a list keeps its order while it is open; new devices go to the end', () => {
  const a = { id: 'a' };
  const b = { id: 'b' };
  const c = { id: 'c' };
  assert.deepEqual(w.keepOrder([], [a, b, c]), [a, b, c], 'the first time, the order the server gave');
  assert.deepEqual(w.keepOrder(['a', 'b', 'c'], [c, a, b]), [a, b, c], 'a device that made contact does not jump to the top');
  assert.deepEqual(w.keepOrder(['a', 'b'], [c, b, a]), [a, b, c], 'a new device goes under the ones already shown');
  assert.deepEqual(w.keepOrder(['a', 'b', 'c'], [c, a]), [a, c], 'a device that is gone leaves the others in order');
  const d = { id: 'd' };
  assert.deepEqual(w.keepOrder(['a'], [d, c, a]), [a, d, c], 'several new ones keep the order the server gave them');
  assert.deepEqual(w.keepOrder(undefined, undefined), []);
});

test('an admin may only lower, block or forget admins that became admins after it', () => {
  const owner = { id: 'o', role: 'admin', adminSince: '2026-11-01T10:00:00Z' };
  const aunt = { id: 'a', role: 'admin', adminSince: '2026-11-20T10:00:00.000000001Z' };
  const twin = { id: 't', role: 'admin', adminSince: '2026-11-20T10:00:00Z' };
  const old1 = { id: 'x', role: 'admin' };
  const old2 = { id: 'y', role: 'admin' };
  const tv = { id: 'v', role: 'viewer' };
  const waitingOne = { id: 'p', role: 'pending', code: '1234' };
  const gone = { id: 'b', role: 'blocked' };
  const all = [owner, aunt, twin, old1, old2, tv, waitingOne, gone];
  const as = (d) => ({ id: d.id, role: d.role });
  assert.equal(w.mayChange(as(owner), all, aunt), true, 'an earlier admin over a later one');
  assert.equal(w.mayChange(as(aunt), all, owner), false, 'a later admin over an earlier one');
  assert.equal(w.mayChange(as(twin), all, { ...twin, id: 't2' }), false, 'made admins at the same moment');
  assert.equal(w.mayChange(as(old1), all, owner), true, 'an admin from before times were kept counts as the earliest');
  assert.equal(w.mayChange(as(owner), all, old1), false, 'and nobody may change it');
  assert.equal(w.mayChange(as(old1), all, old2), false, 'two of them cannot change each other');
  for (const me of [owner, aunt, old1]) {
    for (const d of [tv, waitingOne, gone]) assert.equal(w.mayChange(as(me), all, d), true, 'any admin may change a device that is not an admin');
  }
  assert.equal(w.mayChange({ role: 'admin', local: true }, all, old1), true, 'the hub\'s own page may change anyone');
  assert.equal(w.mayChange({ role: 'admin', local: true, id: '' }, all, owner), true);
  assert.equal(w.mayChange({ id: 'nobody', role: 'admin' }, all, aunt), false, 'a device that is not in the list');
  assert.equal(w.mayChange({ role: 'admin' }, all, aunt), false, 'no id yet: nothing is offered');
  assert.equal(w.mayChange(null, all, aunt), false);
  assert.equal(w.mayChange(as(tv), all, aunt), false, 'not an admin');
});

test('the Options list holds only what this device may do', () => {
  const labels = (d, allowed) => w.optionChoices(d, allowed).map((c) => c.label);
  assert.deepEqual(labels({ role: 'viewer' }), ['Make admin', 'Block', 'Forget']);
  assert.deepEqual(labels({ role: 'admin' }), ['Make viewer', 'Block', 'Forget']);
  assert.deepEqual(labels({ role: 'admin' }, false), [], 'nothing is shown disabled: the row says it can only be changed on the hub');
  assert.equal(w.HUB_ONLY, 'This admin can only be changed on the hub.');
});
