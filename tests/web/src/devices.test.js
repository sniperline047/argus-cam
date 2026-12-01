import test from 'node:test';
import assert from 'node:assert/strict';
import { installDom, settle } from '../support/fake-dom.js';
import { okDown, okUp, pressOk, pressArrow, tap, dialogButton } from '../support/input.js';

const START = 1_800_000_000_000;
const ago = (minutes) => new Date(START - minutes * 60000).toISOString();

function household() {
  return [
    { id: 'n1', name: 'iPhone', user: 'nana@example.com', role: 'pending', code: '4227', firstSeen: ago(3), lastSeen: ago(1) },
    { id: 'n2', name: 'iPhone', user: 'uncle@example.com', role: 'pending', code: '1775', firstSeen: ago(9), lastSeen: ago(2) },
    { id: 'n3', name: 'Guest Pixel', user: 'guest@example.com', role: 'pending', code: '9739', firstSeen: ago(20), lastSeen: ago(3) },
    { id: 'n4', name: 'Living room TV', user: 'papa@example.com', role: 'viewer', firstSeen: ago(900), lastSeen: ago(4) },
    { id: 'n5', name: "Papa's iPhone", user: 'papa@example.com', role: 'admin', firstSeen: ago(900), lastSeen: ago(5) },
    { id: 'n6', name: 'Neighbour laptop', user: 'someone@example.com', role: 'blocked', firstSeen: ago(900), lastSeen: ago(600) },
    { id: 'n7', name: '', user: '', role: 'blocked', firstSeen: ago(900), lastSeen: ago(700) },
  ];
}

/** The Devices screen on the stand-in document, with a made-up household behind a made-up server. */
async function open(t, devices = household(), me = { role: 'admin', local: true }) {
  const dom = installDom();
  t.mock.timers.enable({ apis: ['Date', 'setTimeout'], now: START });
  const sent = [];
  const fetchBefore = globalThis.fetch;
  globalThis.fetch = async (url, init) => {
    sent.push(`${init.method} ${url}${init.body ? ` ${init.body}` : ''}`);
    const role = /^\/api\/devices\/([^/]+)\/role$/.exec(url);
    const one = /^\/api\/devices\/([^/]+)$/.exec(url);
    if (role) devices.find((d) => d.id === role[1]).role = JSON.parse(init.body).role;
    else if (one && init.method === 'DELETE') devices.splice(devices.findIndex((d) => d.id === one[1]), 1);
    return { ok: true, status: 200, text: async () => '{"ok":true}' };
  };
  const { store, app } = await import('../../../web/src/context.js');
  await import('../../../web/src/screens/devices.js');
  const refreshBefore = app.refresh;
  app.refresh = async () => store.set({ devices: devices.map((d) => ({ ...d })) });
  store.set({ me, devices: null });
  const screen = dom.document.createElement('hc-screen-devices');
  dom.screen.append(screen);
  await settle();
  t.after(() => {
    screen.remove();
    app.refresh = refreshBefore;
    globalThis.fetch = fetchBefore;
    dom.restore();
  });
  const button = (key) => screen.querySelector(`[data-focus-key="${key}"]`);
  const names = (list) => list.children.map((row) => row.getAttribute('aria-label'));
  return { dom, screen, sent, store, app, devices, button, names, wait: (ms) => t.mock.timers.tick(ms), changes: () => sent.filter((s) => !s.startsWith('GET')) };
}

test('OK pressed twice on Approve or Block changes nothing: the question opens on Cancel', async (t) => {
  const { dom, button, changes, wait } = await open(t);
  for (const key of ['allow-n1', 'block-n1', 'unblock-n6', 'forget-n6']) {
    button(key).focus();
    pressOk(dom);
    await settle();
    assert.equal(dom.dialog.open, true, key);
    assert.equal(dom.document.activeElement, dialogButton(dom, 'Cancel'), `${key}: the question opens on Cancel`);
    wait(1000);
    pressOk(dom);
    await settle();
    assert.equal(dom.dialog.open, false, key);
    assert.equal(dom.document.activeElement, button(key), `${key}: focus is back on the same device's button`);
    wait(1000);
  }
  assert.deepEqual(changes(), []);
});

test('OK pressed three times, or ten, on Options never makes a viewer an admin', async (t) => {
  const { dom, button, changes, devices, wait } = await open(t);
  for (const key of ['change-n4', 'change-n5']) {
    button(key).focus();
    for (let i = 0; i < 10; i++) {
      pressOk(dom);
      await settle();
      wait(700);
    }
  }
  assert.deepEqual(changes(), []);
  assert.equal(devices.find((d) => d.id === 'n4').role, 'viewer');
  assert.equal(devices.find((d) => d.id === 'n5').role, 'admin');
});

test('the Options list opens on Cancel and its choices lead to a question that opens on Cancel too', async (t) => {
  const { dom, button, changes, wait } = await open(t);
  button('change-n4').focus();
  pressOk(dom);
  await settle();
  assert.equal(dom.document.activeElement, dialogButton(dom, 'Cancel'));
  assert.ok(dialogButton(dom, 'Make admin'));
  wait(1000);
  pressArrow(dom);
  dialogButton(dom, 'Make admin').focus();
  pressOk(dom);
  await settle();
  assert.equal(dom.document.getElementById('dialog-title').textContent, 'Make Living room TV an admin?');
  assert.equal(dom.document.activeElement, dialogButton(dom, 'Cancel'), 'the second question opens on Cancel as well');
  pressOk(dom);
  await settle();
  assert.equal(dom.dialog.open, false, 'the quick OK right after choosing is taken by Cancel');
  assert.deepEqual(changes(), []);
});

test('a held OK approves nobody', async (t) => {
  const { dom, button, changes, devices, wait } = await open(t);
  button('allow-n1').focus();
  okDown(dom);
  for (let i = 0; i < 200; i++) {
    await settle();
    wait(35);
    okDown(dom, true);
  }
  await settle();
  assert.deepEqual(changes(), []);
  assert.equal(dom.dialog.open, true, 'the question is still there, unanswered');
  assert.equal(dom.document.activeElement, dialogButton(dom, 'Cancel'));
  okUp(dom);
  assert.deepEqual(devices.filter((d) => d.role === 'pending').map((d) => d.id), ['n1', 'n2', 'n3']);
});

test('pressing whatever has focus every 35 ms, as the rehearsal did, approves nobody', async (t) => {
  const { dom, button, changes, devices, wait } = await open(t);
  button('allow-n1').focus();
  for (let i = 0; i < 300; i++) {
    const el = dom.document.activeElement;
    if (el && el.tagName === 'BUTTON') el.click();
    await settle();
    wait(35);
  }
  assert.deepEqual(changes(), []);
  assert.equal(devices.filter((d) => d.role === 'pending').length, 3);
});

test('a double tap on Approve or Block does not go through, even when the confirming button opens under the finger', async (t) => {
  const { dom, button, changes, wait } = await open(t);
  for (const [key, label] of [['allow-n1', 'Approve'], ['block-n3', 'Block']]) {
    tap(dom, button(key), 200, 367);
    await settle();
    assert.equal(dom.dialog.open, true);
    wait(120);
    tap(dom, dialogButton(dom, label), 201, 366);
    await settle();
    assert.equal(dom.dialog.open, true, `${label}: the second tap of a double tap is not an answer`);
    wait(3000);
    tap(dom, dialogButton(dom, label), 199, 369);
    await settle();
    assert.equal(dom.dialog.open, true, `${label}: nor is a slow second tap in the same place`);
    tap(dom, dialogButton(dom, 'Cancel'), 200, 420);
    await settle();
  }
  assert.deepEqual(changes(), []);
});

test('approving takes a move and OK, says which device it was, and leaves focus off the next device', async (t) => {
  const { dom, screen, button, changes, names, wait } = await open(t);
  const approve = button('allow-n1');
  approve.focus();
  const where = approve.getBoundingClientRect();
  pressOk(dom);
  await settle();
  wait(1000);
  pressArrow(dom);
  dialogButton(dom, 'Approve').focus();
  pressOk(dom);
  await settle();
  assert.deepEqual(changes(), ['POST /api/devices/n1/role {"role":"viewer"}']);
  assert.equal(dom.toasts.textContent, 'iPhone (code 4227) can now watch.');
  assert.equal(approve.isConnected, false, 'the approved card is gone from the waiting list');
  assert.deepEqual(names(screen.waitList), ['iPhone, code 1 7 7 5, signed in as uncle@example.com, waiting for approval', 'Guest Pixel, code 9 7 3 9, signed in as guest@example.com, waiting for approval']);

  const { focusAfter } = await import('../../../web/src/focus.js');
  const rested = focusAfter(approve, where);
  assert.equal(rested, dom.document.activeElement);
  assert.notEqual(rested.tagName, 'BUTTON', 'focus rests on a row, never on a button of another device');
  assert.equal(rested.hasAttribute('data-focus-rest'), true);
  pressOk(dom);
  pressOk(dom);
  await settle();
  assert.equal(dom.dialog.open, false, 'OK on the resting row does nothing');
  assert.equal(changes().length, 1);
});

test('every button that changes a device hands focus to a resting row when it goes', async (t) => {
  const { screen } = await open(t);
  const buttons = screen.querySelectorAll('button');
  assert.equal(buttons.length, 3 * 2 + 2 + 2 * 2);
  for (const b of buttons) assert.equal(b.dataset.focusAfter, 'row', b.getAttribute('aria-label'));
  const rows = screen.querySelectorAll('[data-focus-rest]');
  assert.equal(rows.length, 7);
  for (const row of rows) {
    assert.notEqual(row.tagName, 'BUTTON');
    assert.equal(row.getAttribute('tabindex'), '-1', 'it can hold focus but is not a stop of its own');
    assert.equal(row.getAttribute('role'), 'group');
  }
});

test('where the admin decides, two devices with the same name are told apart by code and login', async (t) => {
  const { dom, screen, button, wait } = await open(t);
  assert.equal(button('allow-n1').getAttribute('aria-label'), 'Approve iPhone, code 4 2 2 7, signed in as nana@example.com');
  assert.equal(button('allow-n2').getAttribute('aria-label'), 'Approve iPhone, code 1 7 7 5, signed in as uncle@example.com');
  assert.equal(button('block-n2').getAttribute('aria-label'), 'Block iPhone, code 1 7 7 5, signed in as uncle@example.com');
  assert.equal(button('change-n4').getAttribute('aria-label'), 'Options for Living room TV, signed in as papa@example.com');
  assert.match(screen.waitList.children[0].textContent, /Signed in as nana@example\.com/);

  button('allow-n2').focus();
  pressOk(dom);
  await settle();
  assert.equal(dom.document.getElementById('dialog-title').textContent, 'Approve iPhone?');
  assert.equal(dom.document.getElementById('dialog-facts').textContent, 'Code1775Signed in asuncle@example.com');
  assert.match(dom.document.getElementById('dialog-body').textContent, /Approve only if this code is on the device's screen\./);
  dialogButton(dom, 'Cancel').click();
  await settle();

  button('change-n4').focus();
  pressOk(dom);
  await settle();
  assert.equal(dom.document.getElementById('dialog-title').textContent, 'Living room TV');
  assert.equal(dom.document.getElementById('dialog-facts').textContent, 'Signed in aspapa@example.com');
  wait(1000);
  dialogButton(dom, 'Block').click();
  await settle();
  assert.equal(dom.document.getElementById('dialog-title').textContent, 'Block Living room TV?');
  assert.equal(dom.document.getElementById('dialog-facts').textContent, 'Signed in aspapa@example.com');
  dialogButton(dom, 'Cancel').click();
  await settle();
});

test('forgetting a blocked device says the block is removed; a nameless device has one name', async (t) => {
  const { dom, button, changes, names, screen, wait } = await open(t);
  assert.deepEqual(names(screen.blockList), ['Neighbour laptop, signed in as someone@example.com, blocked', 'Unnamed device, blocked']);
  button('forget-n6').focus();
  pressOk(dom);
  await settle();
  assert.equal(dom.document.getElementById('dialog-title').textContent, 'Forget Neighbour laptop?');
  assert.match(dom.document.getElementById('dialog-body').textContent, /removes the block/);
  wait(1000);
  dialogButton(dom, 'Forget').click();
  await settle();
  assert.deepEqual(changes(), ['DELETE /api/devices/n6']);
  assert.equal(dom.toasts.textContent, 'Neighbour laptop (someone@example.com) was removed.');
});

test('the lists keep their order while the screen is open, whoever makes contact', async (t) => {
  const { screen, devices, app, names } = await open(t);
  const before = names(screen.waitList);
  assert.equal(before[0], 'iPhone, code 4 2 2 7, signed in as nana@example.com, waiting for approval');
  const [first, second, third] = devices;
  devices.splice(0, 3, second, third, first);
  second.lastSeen = new Date(START).toISOString();
  devices.unshift({ id: 'n8', name: 'New tablet', user: 'aunt@example.com', role: 'pending', code: '0042', firstSeen: ago(0), lastSeen: ago(0) });
  await app.refresh();
  await settle();
  assert.deepEqual(names(screen.waitList), [...before, 'New tablet, code 0 0 4 2, signed in as aunt@example.com, waiting for approval'], 'nothing moved; the new device is at the end');
  const tv = devices.find((d) => d.id === 'n4');
  const phone = devices.find((d) => d.id === 'n5');
  devices.splice(devices.indexOf(tv), 1);
  devices.splice(devices.indexOf(phone) + 1, 0, tv);
  await app.refresh();
  await settle();
  assert.deepEqual(names(screen.allowList), ['Living room TV, signed in as papa@example.com, Viewer', "Papa's iPhone, signed in as papa@example.com, Admin"]);
});

test('a question left open while its device goes away gives focus to a row when it closes', async (t) => {
  const { dom, button, devices, app, changes } = await open(t);
  const approve = button('allow-n1');
  approve.focus();
  pressOk(dom);
  await settle();
  assert.equal(dom.dialog.open, true);
  devices.splice(0, 1);
  await app.refresh();
  await settle();
  assert.equal(approve.isConnected, false);
  dialogButton(dom, 'Cancel').click();
  await settle();
  const focused = dom.document.activeElement;
  assert.equal(focused.hasAttribute('data-focus-rest'), true, 'not the Approve button of the device that moved up');
  assert.notEqual(focused.tagName, 'BUTTON');
  assert.deepEqual(changes(), []);
});

function admins() {
  return [
    { id: 'old', name: "Owner's Pixel", user: 'owner@example.com', role: 'admin', firstSeen: ago(9000), lastSeen: ago(3) },
    { id: 'mid', name: "Papa's iPhone", user: 'papa@example.com', role: 'admin', adminSince: ago(500), firstSeen: ago(900), lastSeen: ago(5) },
    { id: 'new', name: "Aunt's tablet", user: 'aunt@example.com', role: 'admin', adminSince: ago(50), firstSeen: ago(900), lastSeen: ago(6) },
    { id: 'tv', name: 'Living room TV', user: 'papa@example.com', role: 'viewer', firstSeen: ago(900), lastSeen: ago(4) },
  ];
}

test('an admin is offered Options only for admins newer than it; the others say they are changed on the hub', async (t) => {
  const { dom, screen, button, changes, wait } = await open(t, admins(), { role: 'admin', id: 'mid', device: "Papa's iPhone", local: false });
  const row = (id) => button(`change-${id}`).parentNode;
  const lines = (id) => row(id).querySelectorAll('.row-sub').filter((n) => !n.hidden).map((n) => n.textContent);

  assert.equal(button('change-old').hidden, true, 'an admin from before this one: no Options at all');
  assert.equal(lines('old').at(-1), 'This admin can only be changed on the hub.');
  assert.equal(button('change-mid').hidden, true, 'its own row');
  assert.equal(lines('mid').includes('This admin can only be changed on the hub.'), false);
  assert.match(lines('mid')[0], /This device/);
  assert.equal(button('change-new').hidden, false, 'an admin made after it');
  assert.equal(lines('new').includes('This admin can only be changed on the hub.'), false);
  assert.equal(button('change-tv').hidden, false);
  assert.equal(screen.querySelectorAll('button').filter((b) => b.disabled || b.getAttribute('aria-disabled') === 'true').length, 0, 'nothing is shown disabled');

  button('change-old').onclick();
  await settle();
  assert.equal(dom.dialog.open, false, 'even a press that reached the hidden button opens nothing');

  button('change-new').focus();
  pressOk(dom);
  await settle();
  assert.deepEqual(dom.dialog.querySelectorAll('button').map((b) => b.textContent), ['Make viewer', 'Block', 'Forget', 'Cancel']);
  wait(1000);
  dialogButton(dom, 'Make viewer').click();
  await settle();
  wait(1000);
  dialogButton(dom, 'Make viewer').click();
  await settle();
  assert.deepEqual(changes(), ['POST /api/devices/new/role {"role":"viewer"}']);
});

test('the newest admin can change no other admin', async (t) => {
  const { button } = await open(t, admins(), { role: 'admin', id: 'new', device: "Aunt's tablet", local: false });
  assert.deepEqual(['old', 'mid', 'tv'].map((id) => button(`change-${id}`).hidden), [true, true, false]);
});

test('the hub\'s own page can change every admin', async (t) => {
  const onHub = await open(t, admins(), { role: 'admin', local: true, id: '' });
  assert.deepEqual(['old', 'mid', 'new', 'tv'].map((id) => onHub.button(`change-${id}`).hidden), [false, false, false, false]);
  assert.equal(onHub.screen.querySelectorAll('.row-sub').filter((n) => !n.hidden && n.textContent.includes('only be changed on the hub')).length, 0);
});

test('an admin from an old list, with no time kept, may change newer admins but not another old one', async (t) => {
  const list = [...admins(), { id: 'old2', name: 'Nana\'s phone', user: 'nana@example.com', role: 'admin', firstSeen: ago(9000), lastSeen: ago(7) }];
  const { button } = await open(t, list, { role: 'admin', id: 'old', device: "Owner's Pixel", local: false });
  assert.deepEqual(['mid', 'new', 'tv', 'old2'].map((id) => button(`change-${id}`).hidden), [false, false, false, true]);
});

test('the waiting card is short: the code sits beside the name and the warning is said once for the list', async (t) => {
  const { screen } = await open(t);
  const card = screen.waitList.children[0];
  assert.equal(card.children.length, 2, 'one block for who it is and its code, one for the two buttons');
  assert.equal(card.querySelector('.device-top').querySelector('.device-code').textContent, '4227');
  assert.equal(card.textContent.includes('Approve only if'), false);
  const notes = screen.querySelectorAll('.device-warning');
  assert.equal(notes.length, 1);
  assert.equal(notes[0].textContent, "Approve a device only if its code is on that device's screen.");
  assert.equal(notes[0].parentNode, screen.waitSec);
});
