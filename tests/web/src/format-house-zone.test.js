import test from 'node:test';
import assert from 'node:assert/strict';
import * as f from '../../../web/src/format.js';
import * as t from '../../../web/src/timeline-math.js';

const H = 3600000;

function deviceIn(zone, fn) {
  const was = process.env.TZ;
  process.env.TZ = zone;
  try {
    return fn();
  } finally {
    f.configureTime({});
    if (was === undefined) delete process.env.TZ;
    else process.env.TZ = was;
  }
}

test('days follow the house zone from /api/me, not the device zone', () => {
  deviceIn('America/New_York', () => {
    f.configureTime({ timeZone: 'Pacific/Auckland' });
    const moment = '2026-11-30T11:30:00Z';
    assert.equal(f.dayKey(moment), '2026-12-01');
    assert.equal(f.formatTime(moment), '12:30 am');
    assert.equal(f.formatDate(moment), 'Tue 1 Dec');
    assert.equal(f.dayStart('2026-12-01').toISOString(), '2026-11-30T11:00:00.000Z');
    assert.equal(f.dayEnd('2026-12-01').toISOString(), '2026-12-01T11:00:00.000Z');
    assert.equal(f.dayLabel('2026-11-30', new Date('2026-11-30T12:00:00Z')), 'Yesterday');
    assert.equal(f.dayLabel('2026-12-01', new Date('2026-11-30T12:00:00Z')), 'Today');
  });
});

test('a clock change in the house zone gives a 23-hour day there', () => {
  deviceIn('Europe/London', () => {
    f.configureTime({ timeZone: 'America/New_York' });
    assert.equal(f.dayEnd('2026-03-08') - f.dayStart('2026-03-08'), 23 * H);
    assert.equal(f.dayStart('2026-03-08').toISOString(), '2026-03-08T05:00:00.000Z');
  });
});

test('timeline hour marks fall on the house zone hours, half-hour zones included', () => {
  deviceIn('America/New_York', () => {
    f.configureTime({ timeZone: 'Australia/Darwin' });
    const from = f.dayStart('2026-11-30').getTime();
    assert.equal(new Date(from).toISOString(), '2026-11-29T14:30:00.000Z');
    const ticks = t.hourTicks({ from, to: from + 24 * H }, 6);
    assert.deepEqual(ticks.map((x) => x.hour), [0, 6, 12, 18, 0]);
    assert.equal(ticks[0].fraction, 0);
  });
});

test('an unknown zone falls back to the device zone', () => {
  deviceIn('Europe/London', () => {
    f.configureTime({ timeZone: 'Mars/Olympus' });
    assert.equal(f.currentZone(), undefined);
    assert.equal(f.dayKey('2026-11-30T23:30:00Z'), '2026-11-30');
  });
});

test('"now" follows the server only when the device clock is more than two minutes off', () => {
  const device = Date.now();
  f.configureTime({ serverNow: new Date(device + 60000).toISOString(), deviceNow: device });
  assert.ok(Math.abs(f.now().getTime() - Date.now()) < 1000);
  f.configureTime({ serverNow: new Date(device + 10 * 60000).toISOString(), deviceNow: device });
  assert.ok(Math.abs(f.now().getTime() - (Date.now() + 10 * 60000)) < 1000);
  assert.equal(f.formatAgo(new Date(Date.now() + 10 * 60000 - 3 * 60000)), '3 minutes ago');
  f.configureTime({});
  assert.ok(Math.abs(f.now().getTime() - Date.now()) < 1000);
});
