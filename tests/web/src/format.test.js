import test from 'node:test';
import assert from 'node:assert/strict';
import * as f from '../../../web/src/format.js';

const at = (h, m, s = 0, d = 30) => new Date(2026, 10, d, h, m, s);

test('formatTime writes 12-hour times with am/pm', () => {
  assert.equal(f.formatTime(at(21, 31)), '9:31 pm');
  assert.equal(f.formatTime(at(0, 5)), '12:05 am');
  assert.equal(f.formatTime(at(12, 0)), '12:00 pm');
  assert.equal(f.formatTime(null), '');
  assert.equal(f.formatTime('not a date'), '');
});

test('formatTimeSeconds adds seconds', () => {
  assert.equal(f.formatTimeSeconds(at(21, 31, 4)), '9:31:04 pm');
});

test('formatDate is "Fri 27 Nov"', () => {
  assert.equal(f.formatDate(at(10, 0, 0, 27)), 'Fri 27 Nov');
});

test('day keys round-trip and reject bad input', () => {
  assert.equal(f.dayKey(at(23, 59)), '2026-11-30');
  assert.equal(f.dayStart('2026-11-30').getTime(), new Date(2026, 10, 30).getTime());
  assert.equal(f.dayEnd('2026-11-30').getTime(), new Date(2026, 11, 1).getTime());
  assert.equal(f.dayStart('2026-02-31'), null);
  assert.equal(f.dayStart('../etc'), null);
});

test('dayLabel says Today, Yesterday or the date', () => {
  const now = at(9, 0);
  assert.equal(f.dayLabel('2026-11-30', now), 'Today');
  assert.equal(f.dayLabel('2026-11-29', now), 'Yesterday');
  assert.equal(f.dayLabel('2026-11-27', now), 'Fri 27 Nov');
  assert.equal(f.dayLabel('2026-12-01', new Date(2026, 11, 2)), 'Yesterday');
});

test('offlineSince shows the time today and the date otherwise', () => {
  const now = at(22, 0);
  assert.equal(f.offlineSince(at(21, 10), now), 'Offline since 9:10 pm');
  assert.equal(f.offlineSince(at(21, 10, 0, 29), now), 'Offline since Yesterday, 9:10 pm');
  assert.equal(f.offlineSince(at(21, 10, 0, 27), now), 'Offline since Fri 27 Nov, 9:10 pm');
  assert.equal(f.offlineSince(null, now), 'Offline');
});

test('formatDuration uses plain words', () => {
  assert.equal(f.formatDuration(30000), 'less than a minute');
  assert.equal(f.formatDuration(60000), '1 minute');
  assert.equal(f.formatDuration(20 * 60000), '20 minutes');
  assert.equal(f.formatDuration(65 * 60000), '1 hour 5 minutes');
  assert.equal(f.formatDuration(120 * 60000), '2 hours');
  assert.equal(f.formatDuration(3 * 86400000), '3 days');
  assert.equal(f.formatDuration(-1), '');
});

test('formatAgo', () => {
  const now = at(21, 42);
  assert.equal(f.formatAgo(at(21, 31), now), '11 minutes ago');
  assert.equal(f.formatAgo(at(21, 41, 30), now), 'just now');
});

test('formatBytes', () => {
  assert.equal(f.formatBytes(18 * 2 ** 30), '18 GB');
  assert.equal(f.formatBytes(1.5 * 2 ** 30), '1.5 GB');
  assert.equal(f.formatBytes(20 * 2 ** 30), '20 GB', 'the same gigabytes as the space setting');
  assert.equal(f.formatBytes(450 * 2 ** 20), '450 MB');
  assert.equal(f.formatBytes(0), '0 MB');
});

test('clock minutes and HH:MM', () => {
  assert.equal(f.formatClockMinutes(23 * 60), '11 pm');
  assert.equal(f.formatClockMinutes(6 * 60 + 30), '6:30 am');
  assert.equal(f.formatClockMinutes(-30), '11:30 pm');
  assert.equal(f.parseHHMM('22:00'), 1320);
  assert.equal(f.parseHHMM('24:00'), null);
  assert.equal(f.toHHMM(1440 + 30), '00:30');
});

test('cameraName keeps at most 20 characters', () => {
  assert.equal(f.cameraName('Patio'), 'Patio');
  assert.equal(f.cameraName('A very long camera name indeed').length, 20);
  assert.equal(f.cameraName(''), 'Camera');
});

test('roleName', () => {
  assert.equal(f.roleName('pending'), 'Waiting for approval');
  assert.equal(f.roleName('x'), 'Unknown');
});

function inZone(zone, fn) {
  f.configureTime({ timeZone: zone });
  try {
    return fn();
  } finally {
    f.configureTime({});
  }
}

const BAD = [null, undefined, '', 'garbage', NaN, Infinity, -Infinity, {}, [], 'Invalid Date', new Date('x'), '2026-02-30', true];
const NO_JUNK = /undefined|NaN|Invalid Date|null|\[object/;

test('times either side of midnight and noon', () => {
  assert.equal(f.formatTime(at(23, 59)), '11:59 pm');
  assert.equal(f.formatTime(at(0, 0)), '12:00 am');
  assert.equal(f.formatTime(at(11, 59)), '11:59 am');
  assert.equal(f.formatTime(at(12, 1)), '12:01 pm');
  assert.equal(f.formatTimeSeconds(at(0, 0, 9)), '12:00:09 am');
  assert.equal(f.formatTime(at(23, 59, 59).getTime()), '11:59 pm', 'milliseconds are accepted');
});

test('the same moment reads by the browser zone, not the server zone', () => {
  const moment = '2026-11-30T11:30:00Z';
  const auckland = inZone('Pacific/Auckland', () => [f.dayKey(moment), f.formatTime(moment), f.formatDate(moment)]);
  const newYork = inZone('America/New_York', () => [f.dayKey(moment), f.formatTime(moment), f.formatDate(moment)]);
  assert.deepEqual(auckland, ['2026-12-01', '12:30 am', 'Tue 1 Dec']);
  assert.deepEqual(newYork, ['2026-11-30', '6:30 am', 'Mon 30 Nov']);
  const late = '2026-11-30T23:30:00Z';
  inZone('Australia/Darwin', () => {
    assert.equal(f.dayKey(late), '2026-12-01', 'past the server midnight in UTC, already tomorrow in Darwin');
    assert.equal(f.dayLabel(f.dayKey(late), new Date('2026-12-01T03:00:00Z')), 'Today');
    assert.equal(f.formatWhen(late, new Date('2026-11-30T20:00:00Z')), '9:00 am', 'both moments are 1 Dec in Darwin');
    assert.equal(f.formatWhen(late, new Date('2026-11-30T12:00:00Z')), 'Tue 1 Dec, 9:00 am');
  });
});

test('day labels: Today, Yesterday, then the date, across month and year ends', () => {
  inZone('Europe/London', () => {
    const now = new Date('2027-01-01T00:05:00Z');
    assert.equal(f.dayLabel('2027-01-01', now), 'Today');
    assert.equal(f.dayLabel('2026-12-31', now), 'Yesterday');
    assert.equal(f.dayLabel('2026-12-30', now), 'Wed 30 Dec');
    assert.equal(f.dayLabel('2027-01-02', now), 'Sat 2 Jan', 'a day ahead is not Tomorrow');
    assert.equal(f.dayLabel('2026-11-27', new Date('2026-11-30T12:00:00Z')), 'Fri 27 Nov');
    const march = new Date('2026-03-01T08:00:00Z');
    assert.equal(f.dayLabel('2026-02-28', march), 'Yesterday');
  });
});

test('days with a clock change are 23 or 25 hours long and still label right', () => {
  inZone('America/New_York', () => {
    const springStart = f.dayStart('2026-03-08');
    assert.equal(f.dayEnd('2026-03-08') - springStart, 23 * 3600000);
    assert.equal(f.dayEnd('2026-11-01') - f.dayStart('2026-11-01'), 25 * 3600000);
    assert.equal(f.dayKey(new Date(f.dayEnd('2026-03-08').getTime() - 1)), '2026-03-08');
    assert.equal(f.dayLabel('2026-03-07', new Date('2026-03-08T08:30:00Z')), 'Yesterday');
    assert.equal(f.formatTime('2026-03-08T07:30:00Z'), '3:30 am');
    assert.equal(f.formatTime('2026-11-01T05:30:00Z'), '1:30 am');
    assert.equal(f.formatTime('2026-11-01T06:30:00Z'), '1:30 am', 'the repeated hour reads the same');
    assert.equal(f.formatDuration(new Date('2026-11-01T06:30:00Z') - new Date('2026-11-01T05:30:00Z')), '1 hour', 'durations follow real time, not the wall clock');
  });
  inZone('Australia/Lord_Howe', () => {
    assert.equal(f.dayEnd('2026-10-04') - f.dayStart('2026-10-04'), 23.5 * 3600000);
  });
});

test('offline since: today, yesterday, older, and unknown', () => {
  const now = at(22, 0);
  assert.equal(f.offlineSince(at(21, 10), now), 'Offline since 9:10 pm');
  assert.equal(f.offlineSince(at(23, 50, 0, 29), now), 'Offline since Yesterday, 11:50 pm');
  assert.equal(f.offlineSince(at(9, 5, 0, 27), now), 'Offline since Fri 27 Nov, 9:05 am');
  assert.equal(f.offlineSince(at(0, 0), now), 'Offline since 12:00 am');
  for (const bad of [null, undefined, '', 'garbage', NaN, Infinity, new Date('x')]) assert.equal(f.offlineSince(bad, now), 'Offline', String(bad));
});

test('durations at their edges', () => {
  const cases = [
    [0, 'less than a minute'],
    [59999, 'less than a minute'],
    [60000, '1 minute'],
    [59 * 60000 + 59999, '59 minutes'],
    [3600000, '1 hour'],
    [3600000 + 60000, '1 hour 1 minute'],
    [2 * 3600000 + 30 * 60000, '2 hours 30 minutes'],
    [24 * 3600000 - 1, '23 hours 59 minutes'],
    [24 * 3600000, '1 day'],
    [47 * 3600000, '1 day'],
    [400 * 24 * 3600000, '400 days'],
  ];
  for (const [ms, want] of cases) assert.equal(f.formatDuration(ms), want, String(ms));
  for (const bad of [-1, NaN, Infinity, null, undefined, '5 minutes', '60000']) assert.equal(f.formatDuration(bad), '', String(bad));
  assert.equal(f.formatAgo(at(21, 59, 30), at(22, 0)), 'just now');
  assert.equal(f.formatAgo(at(22, 30), at(22, 0)), 'just now', 'a time in the future reads as just now');
  assert.equal(f.formatUptime(3 * 3600), '3 hours');
  assert.equal(f.formatUptime(-5), '');
});

test('nothing ever shows undefined, NaN or Invalid Date', () => {
  const now = at(22, 0);
  for (const bad of BAD) {
    const outputs = {
      formatTime: f.formatTime(bad),
      formatTimeSeconds: f.formatTimeSeconds(bad),
      formatDate: f.formatDate(bad),
      dayKey: f.dayKey(bad),
      dayLabel: f.dayLabel(bad, now),
      formatWhen: f.formatWhen(bad, now),
      offlineSince: f.offlineSince(bad, now),
      formatDuration: f.formatDuration(bad),
      formatAgo: f.formatAgo(bad, now),
      formatBytes: f.formatBytes(bad),
      formatUptime: f.formatUptime(bad),
      roleName: f.roleName(bad),
    };
    for (const [name, out] of Object.entries(outputs)) {
      assert.equal(typeof out, 'string', `${name}(${String(bad)})`);
      assert.doesNotMatch(out, NO_JUNK, `${name}(${String(bad)}) = ${out}`);
    }
    assert.equal(f.dayStart(bad), null, String(bad));
    assert.equal(f.dayEnd(bad), null, String(bad));
  }
  for (const key of ['2026-11-31', '26-11-30', '2026-1-3', ' 2026-11-30', '2026-11-30T00:00']) {
    assert.equal(f.dayStart(key), null, key);
    assert.equal(f.dayLabel(key, now), '', key);
  }
  assert.equal(f.formatClock(new Date('x')).includes('NaN'), false);
});

test('day keys with an impossible month are refused', () => {
  for (const key of ['2026-13-01', '2026-00-10', '2026-99-01']) {
    assert.equal(f.dayStart(key), null, key);
    assert.equal(f.dayLabel(key, at(12, 0)), '', key);
  }
});

test('clock-minute helpers with bad input', () => {
  for (const bad of [NaN, undefined, null, 'x']) {
    assert.doesNotMatch(f.formatClockMinutes(bad), NO_JUNK, String(bad));
    assert.doesNotMatch(f.toHHMM(bad), NO_JUNK, String(bad));
  }
});

test('clock minutes wrap and parse strictly', () => {
  assert.equal(f.formatClockMinutes(0), '12 am');
  assert.equal(f.formatClockMinutes(1440), '12 am');
  assert.equal(f.formatClockMinutes(-30), '11:30 pm');
  assert.equal(f.formatClockMinutes(12 * 60), '12 pm');
  assert.equal(f.toHHMM(1439), '23:59');
  assert.equal(f.toHHMM(-1), '23:59');
  for (const bad of ['24:00', '7:00', '07:5', '07:60', ' 07:00', '07:00 ', '0700', null, undefined, 700]) assert.equal(f.parseHHMM(bad), null, String(bad));
  assert.equal(f.parseHHMM('00:00'), 0);
  assert.equal(f.parseHHMM('23:59'), 1439);
});

test('camera, device and role words keep markup as plain text', () => {
  assert.equal(f.cameraName('<b>Patio</b>'), '<b>Patio</b>');
  assert.equal(f.cameraName('  "Back" & side  '), '"Back" & side');
  assert.equal(f.cameraName('‮evil.exe'), '‮evil.exe');
  assert.equal(f.cameraName('x'.repeat(21)), `${'x'.repeat(19)}…`);
  assert.equal(f.cameraName('x'.repeat(20)), 'x'.repeat(20));
  assert.equal(f.cameraName(42), '42');
  assert.equal(f.roleName('<script>'), 'Unknown');
});

test('roleName for names that are object keys', () => {
  for (const key of ['constructor', 'toString', '__proto__', 'hasOwnProperty']) assert.equal(f.roleName(key), 'Unknown', key);
});

test('sizes', () => {
  assert.equal(f.formatBytes(1), '1 MB');
  assert.equal(f.formatBytes(2 ** 30 - 1), '1024 MB');
  assert.equal(f.formatBytes(2 ** 30), '1 GB');
  assert.equal(f.formatBytes(1.25 * 2 ** 30), '1.3 GB');
  assert.equal(f.formatBytes(9.96 * 2 ** 30), '10 GB');
  assert.equal(f.formatBytes(2500 * 2 ** 30), '2500 GB');
});

test('"Last used" and "Last seen" use one unit and plain day words', () => {
  const at = (d, h, m) => new Date(2026, 10, d, h, m);
  assert.equal(f.formatAgo(at(30, 13, 30), at(30, 22, 0)), '8 hours ago', 'no "8 hours 30 minutes"');
  assert.equal(f.formatAgo(at(30, 21, 0), at(30, 22, 0)), '1 hour ago');
  assert.equal(f.formatAgo(at(27, 22, 0), at(30, 22, 0)), '3 days ago');
  assert.equal(f.lastSeenShort(at(30, 13, 43), at(30, 15, 0)), 'Last seen 1:43 pm');
  assert.equal(f.lastSeenShort(at(29, 13, 43), at(30, 15, 0)), 'Last seen yesterday, 1:43 pm');
  assert.equal(f.lastSeenShort(null), '');
  assert.equal(f.lastSeenLong(at(30, 13, 43), at(30, 15, 0)), 'Last seen today at 1:43 pm');
  assert.equal(f.lastSeenLong(at(29, 13, 43), at(30, 15, 0)), 'Last seen yesterday at 1:43 pm');
  assert.equal(f.lastSeenLong(at(27, 13, 43), at(30, 15, 0)), 'Last seen Fri 27 Nov at 1:43 pm');
});
