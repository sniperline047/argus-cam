import test from 'node:test';
import assert from 'node:assert/strict';
import { pickNext, pickNextZoned, mayLeaveZone, keyDirection, isBackKey, mayCrossGroups, preferChecked, afterGone, isResting, focusAfter, moveFocus } from '../../../web/src/focus.js';
import { installDom } from '../support/fake-dom.js';

const rect = (left, top, width, height) => ({ left, top, width, height });

test('picks the nearest element in the direction', () => {
  const cur = rect(0, 0, 100, 50);
  const cands = [rect(120, 0, 100, 50), rect(240, 0, 100, 50), rect(0, 80, 100, 50)];
  assert.equal(pickNext(cur, cands, 'right'), 0);
  assert.equal(pickNext(cur, cands, 'down'), 2);
  assert.equal(pickNext(cur, cands, 'left'), -1);
  assert.equal(pickNext(cur, cands, 'up'), -1);
});

test('the nearest row wins, even when it is off to the side', () => {
  const cur = rect(0, 100, 100, 50);
  const diagonal = rect(110, 0, 100, 50);
  const level = rect(400, 100, 100, 50);
  assert.equal(pickNext(cur, [diagonal, level], 'right'), 1, 'Right prefers what is level with you');
  assert.equal(pickNext(cur, [diagonal], 'right'), 0, 'and takes the diagonal one when nothing is level');
  const allTheTime = rect(16, 60, 150, 48);
  const switches = [rect(420, 140, 64, 48), rect(420, 200, 64, 48), rect(420, 260, 64, 48)];
  const fewerDays = rect(30, 360, 48, 48);
  assert.equal(pickNext(allTheTime, [fewerDays, ...switches], 'down'), 1, 'Down from "All the time" reaches the first camera switch, not the stepper');
});

test('rail to content: Right from a rail item reaches the big tile', () => {
  const railItem = rect(10, 200, 120, 80);
  const big = rect(170, 100, 700, 400);
  const small = rect(900, 100, 340, 190);
  assert.equal(pickNext(railItem, [big, small], 'right'), 0);
});

test('without overlap the nearest row wins over a farther one that is less to the side', () => {
  const allow = rect(32, 304, 220, 50);
  const nextRowChange = rect(392, 424, 92, 44);
  const laterRowAllow = rect(313, 538, 75, 44);
  assert.equal(pickNext(allow, [laterRowAllow, nextRowChange], 'down'), 1);
});

test('ignores zero-size candidates', () => {
  assert.equal(pickNext(rect(0, 0, 10, 10), [rect(50, 0, 0, 0)], 'right'), -1);
});

test('keys', () => {
  assert.equal(keyDirection('ArrowLeft'), 'left');
  assert.equal(keyDirection('a'), null);
  assert.equal(isBackKey('Escape'), true);
  assert.equal(isBackKey('Backspace'), true);
  assert.equal(isBackKey('Unidentified', 461), true);
  assert.equal(isBackKey('Enter'), false);
});

test('zoned: stays in the content before jumping to the navigation', () => {
  const allow = rect(32, 300, 220, 50);
  const change = rect(390, 420, 90, 44);
  const navLive = rect(0, 640, 128, 60);
  assert.equal(pickNextZoned(allow, [change, navLive], ['main', 'nav'], 'main', 'down'), 0);
  assert.equal(pickNextZoned(change, [allow, navLive], ['main', 'nav'], 'main', 'down'), 1);
});

test('zoned: focus leaves a zone only toward the navigation and back', () => {
  const chip = rect(800, 20, 180, 50);
  const railLive = rect(10, 60, 120, 80);
  assert.equal(pickNextZoned(chip, [railLive], ['nav'], 'main', 'down', mayLeaveZone('tv', 'main', 'down')), -1);
  assert.equal(pickNextZoned(chip, [railLive], ['nav'], 'main', 'left', mayLeaveZone('tv', 'main', 'left')), 0);
  assert.equal(mayLeaveZone('phone', 'main', 'down'), true);
  assert.equal(mayLeaveZone('phone', 'main', 'left'), false);
  assert.equal(mayLeaveZone('wide', 'nav', 'right'), true);
  assert.equal(mayLeaveZone('phone', 'nav', 'up'), true);
});

function tvLive() {
  const items = [
    { name: 'rail-live', zone: 'nav', r: rect(16, 120, 108, 72) },
    { name: 'rail-activity', zone: 'nav', r: rect(16, 204, 108, 72) },
    { name: 'rail-recordings', zone: 'nav', r: rect(16, 288, 108, 72) },
    { name: 'large', zone: 'main', r: rect(204, 36, 728, 410) },
    { name: 'small-top', zone: 'main', r: rect(948, 36, 300, 197) },
    { name: 'small-bottom', zone: 'main', r: rect(948, 249, 300, 197) },
    { name: 'latest-1', zone: 'main', r: rect(204, 470, 1044, 64) },
    { name: 'latest-2', zone: 'main', r: rect(204, 546, 1044, 64) },
  ];
  return items;
}

function step(items, from, direction, mode = 'tv') {
  const cur = items.find((x) => x.name === from);
  const others = items.filter((x) => x !== cur);
  const leave = mayLeaveZone(mode, cur.zone, direction);
  const i = pickNextZoned(cur.r, others.map((x) => x.r), others.map((x) => x.zone), cur.zone, direction, leave);
  return i < 0 ? null : others[i].name;
}

test('TV Live: one large and two small tiles, the latest rows and the rail', () => {
  const items = tvLive();
  const moves = [
    ['large', 'right', 'small-top'],
    ['small-top', 'down', 'small-bottom'],
    ['small-bottom', 'left', 'large'],
    ['small-top', 'left', 'large'],
    ['small-bottom', 'down', 'latest-1'],
    ['large', 'down', 'latest-1'],
    ['latest-1', 'down', 'latest-2'],
    ['latest-2', 'down', null],
    ['latest-1', 'up', 'large'],
    ['large', 'up', null],
    ['small-top', 'right', null],
    ['large', 'left', 'rail-live'],
    ['latest-1', 'left', 'rail-recordings'],
    ['rail-live', 'down', 'rail-activity'],
    ['rail-recordings', 'down', null],
    ['rail-activity', 'right', 'large'],
    ['rail-live', 'up', null],
  ];
  for (const [from, dir, want] of moves) assert.equal(step(items, from, dir), want, `${from} ${dir}`);
});

test('the same layout always gives the same answer, whatever was pressed before', () => {
  const items = tvLive();
  const first = items.map((x) => ['up', 'down', 'left', 'right'].map((d) => step(items, x.name, d)));
  for (let round = 0; round < 5; round++) {
    const again = items.map((x) => ['up', 'down', 'left', 'right'].map((d) => step(items, x.name, d)));
    assert.deepEqual(again, first);
  }
});

test('when two candidates score the same, the top one wins, then the left one', () => {
  const cur = rect(0, 100, 100, 100);
  const a = rect(200, 50, 100, 100);
  const b = rect(200, 150, 100, 100);
  assert.equal(pickNext(cur, [a, b], 'right'), 0);
  assert.equal(pickNext(cur, [b, a], 'right'), 1);
  const bar = rect(0, 0, 400, 50);
  assert.equal(pickNext(bar, [rect(200, 100, 50, 50), rect(20, 100, 50, 50)], 'down'), 1, 'same row: the left one');
});

test('a list with a side panel', () => {
  const rows = [0, 1, 2, 3, 4, 5].map((i) => rect(0, i * 70, 600, 60));
  const panel = [rect(640, 0, 260, 50), rect(640, 60, 260, 50)];
  const all = [...rows, ...panel];
  const from = (i, dir) => pickNext(all[i], all.filter((_, j) => j !== i), dir);
  const idx = (i, got) => (got < 0 ? -1 : got >= i ? got + 1 : got);
  assert.equal(idx(0, from(0, 'right')), 6, 'first row right reaches the panel beside it');
  assert.equal(idx(4, from(4, 'right')), 7, 'a lower row right reaches the nearest panel button');
  assert.equal(idx(7, from(7, 'left')), 1, 'the panel button left reaches the row it overlaps');
  assert.equal(idx(6, from(6, 'down')), 7);
  assert.equal(idx(7, from(7, 'down')), 2, 'nothing under the last panel button: the nearest lower row is taken');
  assert.equal(idx(5, from(5, 'down')), -1);
});

test('a grid: no wrapping at the edges', () => {
  const grid = [];
  for (let row = 0; row < 3; row++) for (let col = 0; col < 3; col++) grid.push(rect(col * 220, row * 140, 200, 120));
  const go = (i, dir) => {
    const others = grid.filter((_, j) => j !== i);
    const got = pickNext(grid[i], others, dir);
    return got < 0 ? -1 : grid.indexOf(others[got]);
  };
  assert.equal(go(4, 'up'), 1);
  assert.equal(go(4, 'down'), 7);
  assert.equal(go(4, 'left'), 3);
  assert.equal(go(4, 'right'), 5);
  assert.equal(go(2, 'right'), -1);
  assert.equal(go(3, 'left'), -1);
  assert.equal(go(0, 'up'), -1);
  assert.equal(go(8, 'down'), -1);
  assert.equal(go(5, 'right'), -1, 'the end of a row does not wrap to the next row');
});

test('very different sizes: a wide bar and small buttons', () => {
  const bar = rect(0, 0, 1200, 60);
  const buttons = [rect(20, 100, 60, 60), rect(600, 100, 60, 60), rect(1100, 100, 60, 60)];
  assert.equal(pickNext(bar, buttons, 'down'), 0, 'every button overlaps the bar; the nearest row ties and the first wins');
  assert.equal(pickNext(buttons[2], [bar], 'up'), 0);
  const tall = rect(0, 0, 80, 1000);
  const right = [rect(100, 900, 50, 50), rect(100, 10, 50, 50)];
  assert.equal(pickNext(tall, right, 'right'), 1, 'both beside the tall bar: the top one');
});

test('hidden, empty and odd candidate sets', () => {
  const cur = rect(0, 0, 100, 100);
  assert.equal(pickNext(cur, [], 'right'), -1);
  assert.equal(pickNext(cur, [rect(200, 0, 0, 0)], 'right'), -1, 'a hidden (zero-size) element is never picked');
  assert.equal(pickNext(cur, [rect(200, 0, 0, 0), rect(400, 0, 100, 100)], 'right'), 1);
  assert.equal(pickNext(cur, [rect(0, 0, 100, 100)], 'right'), -1, 'an element in the same place is not in any direction');
  assert.equal(pickNext(cur, [rect(200, 0, 100, 100)], 'sideways'), -1);
  assert.equal(pickNextZoned(cur, [], [], 'main', 'right'), -1);
  assert.equal(pickNextZoned(cur, [rect(200, 0, 100, 100)], ['nav'], 'main', 'right', false), -1);
  assert.equal(pickNextZoned(cur, [rect(200, 0, 100, 100)], ['nav'], 'main', 'right', true), 0);
});

test('touching and slightly overlapping neighbours still count', () => {
  const cur = rect(0, 0, 100, 100);
  assert.equal(pickNext(cur, [rect(100, 0, 100, 100)], 'right'), 0, 'touching');
  assert.equal(pickNext(cur, [rect(60, 0, 100, 100)], 'right'), 0, 'overlapping by less than half');
  assert.equal(pickNext(cur, [rect(40, 0, 100, 100)], 'right'), -1, 'overlapping by more than half is not to the right');
});

test('phone: the bottom bar is reached with Down and left with Up only', () => {
  const items = [
    { name: 'tile-1', zone: 'main', r: rect(16, 80, 358, 201) },
    { name: 'tile-2', zone: 'main', r: rect(16, 297, 358, 201) },
    { name: 'tab-live', zone: 'nav', r: rect(0, 776, 97, 68) },
    { name: 'tab-activity', zone: 'nav', r: rect(97, 776, 97, 68) },
  ];
  assert.equal(step(items, 'tile-2', 'down', 'phone'), 'tab-live');
  assert.equal(step(items, 'tile-1', 'down', 'phone'), 'tile-2');
  assert.equal(step(items, 'tab-live', 'up', 'phone'), 'tile-2');
  assert.equal(step(items, 'tab-live', 'right', 'phone'), 'tab-activity');
  assert.equal(step(items, 'tile-1', 'left', 'phone'), null);
  for (const mode of ['phone', 'wide', 'tv']) {
    for (const zone of ['main', 'nav']) {
      for (const dir of ['up', 'down', 'left', 'right']) {
        const want = mode === 'phone' ? (zone === 'main' && dir === 'down') || (zone === 'nav' && dir === 'up') : (zone === 'main' && dir === 'left') || (zone === 'nav' && dir === 'right');
        assert.equal(mayLeaveZone(mode, zone, dir), want, `${mode} ${zone} ${dir}`);
      }
    }
  }
  assert.equal(mayLeaveZone(undefined, 'main', 'left'), true, 'with no mode set the wide rules apply');
});

test('back and arrow keys, including TV remotes', () => {
  for (const [key, code] of [['Escape'], ['Backspace'], ['BrowserBack'], ['GoBack'], ['Unidentified', 461], ['Unidentified', 10009]]) assert.equal(isBackKey(key, code), true, `${key} ${code}`);
  for (const [key, code] of [['Enter'], ['ArrowLeft'], ['b'], ['Unidentified', 8], [undefined, undefined]]) assert.equal(isBackKey(key, code), false, `${key} ${code}`);
  assert.equal(keyDirection('arrowup'), null);
  assert.equal(keyDirection('Up'), null);
  assert.equal(keyDirection(undefined), null);
});

test('Right from the last day chip goes neither up into the camera chips nor down to the controls', () => {
  const cameras = {};
  const days = {};
  const today = rect(400, 200, 120, 56);
  const cabin = rect(560, 120, 120, 56);
  assert.equal(mayCrossGroups({ current: today, rect: cabin, fromGroup: days, toGroup: cameras, direction: 'right' }), false);
  assert.equal(mayCrossGroups({ current: today, rect: rect(560, 210, 120, 56), fromGroup: days, toGroup: cameras, direction: 'right' }), true, 'a choice level with it is fine');
  assert.equal(mayCrossGroups({ current: today, rect: cabin, fromGroup: days, toGroup: days, direction: 'right' }), true);
  assert.equal(mayCrossGroups({ current: today, rect: rect(600, 300, 120, 72), fromGroup: days, toGroup: null, direction: 'right' }), false, 'not down to the Play control');
  assert.equal(mayCrossGroups({ current: today, rect: rect(10, 100, 120, 96), fromGroup: days, toGroup: null, direction: 'left', sameZone: false }), true, 'Left still reaches the rail');
  assert.equal(mayCrossGroups({ current: today, rect: cabin, fromGroup: null, toGroup: cameras, direction: 'right' }), true, 'outside a row of choices nothing changes');
  assert.equal(mayCrossGroups({ current: today, rect: cabin, fromGroup: days, toGroup: cameras, direction: 'up' }), true, 'Up and Down are not limited');
});

test('focus landing in a row of choices goes to the chosen one', () => {
  const make = (checked) => ({ checked, disabled: false, getAttribute: (n) => (n === 'role' ? 'radio' : null), closest: () => group });
  const patio = make(false);
  const cabin = make(true);
  const group = { querySelector: () => cabin };
  assert.equal(preferChecked(patio), cabin);
  const button = { getAttribute: () => null, closest: () => null };
  assert.equal(preferChecked(button), button);
  assert.equal(preferChecked(null), null);
});

function deviceList(dom) {
  const make = (tag, attrs = {}, ...children) => {
    const el = dom.document.createElement(tag);
    for (const [k, v] of Object.entries(attrs)) el.setAttribute(k, v);
    el.append(...children);
    return el;
  };
  const back = make('a', { href: '#/settings' });
  const rows = ['a', 'b', 'c'].map((id) => make('div', { 'data-focus-rest': '', tabindex: '-1', id: `row-${id}` },
    make('button', { 'data-focus-after': 'row', id: `approve-${id}` }), make('button', { 'data-focus-after': 'row', id: `block-${id}` })));
  const other = make('button', { id: 'other' });
  dom.screen.append(back, ...rows, other);
  return { back, rows, other, byId: (id) => dom.document.getElementById(id) };
}

test('a button that changes one device is never followed by the same button of another device', () => {
  const dom = installDom();
  try {
    const { rows, byId } = deviceList(dom);
    assert.equal(afterGone(byId('approve-a')), 'rest');
    assert.equal(afterGone(rows[0]), 'rest', 'a resting row that goes hands on to another resting row');
    assert.equal(afterGone(byId('other')), 'nearest');
    assert.equal(afterGone(null), 'nearest');
    assert.equal(isResting(rows[0]), true);
    assert.equal(isResting(byId('approve-a')), false);

    const gone = byId('approve-a');
    const where = gone.getBoundingClientRect();
    rows[0].remove();
    assert.equal(dom.document.activeElement, dom.document.body);
    const rested = focusAfter(gone, where);
    assert.equal(rested, rows[1], 'the row that moved into its place, not that row\'s Approve');
    assert.equal(dom.document.activeElement, rows[1]);

    rows[1].remove();
    rows[2].remove();
    assert.equal(focusAfter(gone, where), dom.screen.querySelector('a'), 'no row left: the top of the screen, still not a device button');
  } finally {
    dom.restore();
  }
});

test('anything else that goes still hands focus to the nearest element', () => {
  const dom = installDom();
  try {
    const { rows, other, byId } = deviceList(dom);
    const where = other.getBoundingClientRect();
    other.remove();
    assert.equal(focusAfter(other, where), byId('block-c'));
    assert.equal(rows.includes(dom.document.activeElement), false);
  } finally {
    dom.restore();
  }
});

test('a hidden resting row is passed over', () => {
  const dom = installDom();
  try {
    const { rows, byId } = deviceList(dom);
    const gone = byId('approve-a');
    const where = gone.getBoundingClientRect();
    rows[0].remove();
    rows[1].hidden = true;
    assert.equal(focusAfter(gone, where), rows[2]);
  } finally {
    dom.restore();
  }
});

test('an arrow key from a resting row goes into that row first', () => {
  const dom = installDom();
  try {
    const { rows, byId } = deviceList(dom);
    dom.document.documentElement.dataset.mode = 'wide';
    rows[1].focus();
    assert.equal(moveFocus(dom.document.getElementById('app'), 'down'), true);
    assert.equal(dom.document.activeElement, byId('approve-b'), 'its own first button, not a button of the row below');
    rows[1].focus();
    moveFocus(dom.document.getElementById('app'), 'up');
    assert.equal(dom.document.activeElement, byId('approve-b'));
  } finally {
    dom.restore();
  }
});

test('Left and Right from a device\'s button never jump to another device\'s row', () => {
  const dom = installDom();
  try {
    const make = (tag, attrs, rect, ...children) => {
      const el = dom.document.createElement(tag);
      for (const [k, v] of Object.entries(attrs)) el.setAttribute(k, v);
      el.rect = rect;
      el.append(...children);
      return el;
    };
    const rect = (left, top, width, height) => ({ left, top, width, height });
    const app = dom.document.getElementById('app');
    dom.document.documentElement.dataset.mode = 'tv';
    const navItem = make('a', { href: '#/live', id: 'rail' }, rect(20, 300, 100, 80));
    const nav = make('div', { 'data-focus-zone': 'nav' }, rect(0, 0, 140, 1080), navItem);
    app.insertBefore(nav, dom.screen);
    dom.screen.rect = rect(140, 0, 1780, 1080);
    const waitingBlock = make('button', { id: 'block-waiting' }, rect(360, 200, 120, 60));
    const waiting = make('div', { 'data-focus-rest': '', tabindex: '-1' }, rect(170, 100, 1700, 180), make('button', { id: 'approve-waiting' }, rect(190, 200, 150, 60)), waitingBlock);
    const options = make('button', { id: 'options' }, rect(1700, 420, 140, 60));
    const allowed = make('div', { 'data-focus-rest': '', tabindex: '-1' }, rect(170, 400, 1700, 100), options);
    const blockedApprove = make('button', { id: 'approve-blocked' }, rect(1540, 620, 140, 60));
    const blockedForget = make('button', { id: 'forget-blocked' }, rect(1700, 620, 140, 60));
    const blocked = make('div', { 'data-focus-rest': '', tabindex: '-1' }, rect(170, 600, 1700, 100), blockedApprove, blockedForget);
    dom.screen.append(waiting, allowed, blocked);

    options.focus();
    assert.equal(moveFocus(app, 'left'), true);
    assert.equal(dom.document.activeElement, navItem, 'nothing is level with Options: Left leaves for the rail, not for a blocked or waiting device');
    options.focus();
    assert.equal(moveFocus(app, 'right'), false);
    assert.equal(dom.document.activeElement, options);

    blockedForget.focus();
    moveFocus(app, 'left');
    assert.equal(dom.document.activeElement, blockedApprove, 'inside one row Left and Right still work');
    moveFocus(app, 'left');
    assert.equal(dom.document.activeElement, navItem);

    options.focus();
    moveFocus(app, 'down');
    assert.equal(dom.document.activeElement, blockedForget, 'Up and Down still go from row to row');
    options.focus();
    moveFocus(app, 'up');
    assert.equal(dom.document.activeElement, waitingBlock);
  } finally {
    delete dom.document.documentElement.dataset.mode;
    dom.restore();
  }
});
