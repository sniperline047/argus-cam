import test from 'node:test';
import assert from 'node:assert/strict';
import * as r from '../../../web/src/router.js';

test('parse reads every screen', () => {
  assert.deepEqual(r.parse('#/live'), { name: 'live', query: {} });
  assert.deepEqual(r.parse('#/camera/cam1'), { name: 'camera', id: 'cam1', query: {} });
  assert.deepEqual(r.parse('#/settings/cameras/cam2'), { name: 'camera-settings', id: 'cam2', query: {} });
  assert.deepEqual(r.parse('#/recordings?camera=cam1&day=2026-11-30'), { name: 'recordings', query: { camera: 'cam1', day: '2026-11-30' } });
  assert.equal(r.parse('#/settings/devices').name, 'devices');
});

test('parse falls back to Live for unknown or hostile hashes', () => {
  assert.equal(r.parse('').name, 'live');
  assert.equal(r.parse('#/nope').name, 'live');
  assert.equal(r.parse('#/camera/../x').name, 'live');
  assert.equal(r.parse('#/camera/<script>').name, 'live');
});

test('build is the inverse of parse', () => {
  for (const h of ['#/live', '#/camera/cam1', '#/activity?show=motion', '#/settings/storage', '#/settings/cameras/cam3', '#/waiting']) {
    assert.equal(r.build(r.parse(h)), h);
  }
  assert.equal(r.build({ name: 'recordings', query: { camera: 'cam1', day: '', t: null } }), '#/recordings?camera=cam1');
});

test('parent routes', () => {
  assert.deepEqual(r.parent({ name: 'camera', id: 'cam1' }), { name: 'live', query: {} });
  assert.equal(r.parent({ name: 'camera-settings', id: 'c' }).name, 'cameras');
  assert.equal(r.parent({ name: 'devices' }).name, 'settings');
  assert.equal(r.parent({ name: 'live' }), null);
});

test('tabOf', () => {
  assert.equal(r.tabOf({ name: 'camera' }), 'live');
  assert.equal(r.tabOf({ name: 'alerts' }), 'settings');
  assert.equal(r.tabOf({ name: 'waiting' }), null);
});

test('roles decide what may be opened', () => {
  assert.equal(r.allowed({ name: 'live' }, 'pending'), false);
  assert.equal(r.allowed({ name: 'waiting' }, 'pending'), true);
  assert.equal(r.allowed({ name: 'settings' }, 'viewer'), true);
  assert.equal(r.allowed({ name: 'devices' }, 'viewer'), false);
  assert.equal(r.allowed({ name: 'devices' }, 'admin'), true);
  assert.equal(r.allowed({ name: 'waiting' }, 'admin'), false);
  assert.equal(r.allowed({ name: 'live' }, 'blocked'), false);
  assert.equal(r.allowed({ name: 'live' }, undefined), false);
});

test('resolve sends each role to a screen it may see', () => {
  assert.equal(r.resolve({ name: 'devices', query: {} }, 'viewer').name, 'settings');
  assert.equal(r.resolve({ name: 'live', query: {} }, 'pending').name, 'waiting');
  assert.equal(r.resolve({ name: 'waiting', query: {} }, 'viewer').name, 'live');
  assert.equal(r.resolve({ name: 'alerts', query: {} }, 'admin').name, 'alerts');
});

test('the same four tabs for viewers and admins; none while waiting; no Settings on the TV rail', () => {
  assert.deepEqual(r.tabsFor('viewer'), ['live', 'activity', 'recordings', 'settings']);
  assert.deepEqual(r.tabsFor('admin'), r.tabsFor('viewer'));
  assert.deepEqual(r.tabsFor('pending'), []);
  assert.deepEqual(r.railTabs('admin', 'tv'), ['live', 'activity', 'recordings', 'settings'], 'an admin reaches Settings and Devices with the remote');
  assert.deepEqual(r.railTabs('viewer', 'tv'), ['live', 'activity', 'recordings'], 'a viewer on a TV sees no Settings, as before');
  assert.deepEqual(r.railTabs('viewer', 'wide'), ['live', 'activity', 'recordings', 'settings']);
  assert.deepEqual(r.railTabs('viewer', 'phone'), ['live', 'activity', 'recordings', 'settings']);
  assert.deepEqual(r.railTabs('admin', 'wide'), ['live', 'activity', 'recordings', 'settings']);
});

const EVERY = [
  { name: 'live', query: {} },
  { name: 'camera', id: 'cam1', query: {} },
  { name: 'camera', id: 'cam_2-b', query: { from: 'live' } },
  { name: 'activity', query: { filter: 'motion' } },
  { name: 'recordings', query: { camera: 'cam1', day: '2026-11-30', t: '2026-11-30T21:31:00.000Z' } },
  { name: 'settings', query: {} },
  { name: 'devices', query: {} },
  { name: 'alerts', query: {} },
  { name: 'storage', query: {} },
  { name: 'cameras', query: {} },
  { name: 'camera-settings', id: 'cam3', query: {} },
  { name: 'camera-add', query: {} },
  { name: 'camera-address', id: 'cam3', query: {} },
  { name: 'server', query: {} },
  { name: 'waiting', query: {} },
];

test('every route survives build then parse, and parse then build', () => {
  for (const route of EVERY) {
    const hash = r.build(route);
    assert.deepEqual(r.parse(hash), route, hash);
    assert.equal(r.build(r.parse(hash)), hash);
    assert.match(hash, /^#\/[a-z]/);
  }
  assert.equal(Object.keys(r.SCREENS).length, new Set(EVERY.map((x) => x.name)).size, 'a screen has no round-trip case');
});

test('deep links keep their query, and odd spellings of the hash still work', () => {
  const deep = r.parse('#/recordings?camera=cam2&day=2026-03-08&t=2026-03-08T07%3A30%3A00Z');
  assert.deepEqual(deep, { name: 'recordings', query: { camera: 'cam2', day: '2026-03-08', t: '2026-03-08T07:30:00Z' } });
  assert.equal(r.parse('#live').name, 'live');
  assert.equal(r.parse('activity').name, 'activity');
  assert.deepEqual(r.parse('#/activity?'), { name: 'activity', query: {} });
  assert.equal(r.parse('#/recordings?camera=a&camera=b').query.camera, 'b');
  assert.deepEqual(r.parse(''), { name: 'live', query: {} });
  assert.deepEqual(r.parse(null), { name: 'live', query: {} });
  assert.deepEqual(r.parse(undefined), { name: 'live', query: {} });
});

test('hostile or broken hashes land on Live with no query', () => {
  const hostile = [
    '#/<script>alert(1)</script>',
    '#/camera/<img src=x onerror=alert(1)>',
    '#/camera/cam1"><script>',
    'javascript:alert(1)',
    '#javascript:alert(1)',
    '#/camera/javascript:alert(1)',
    '#/camera/cam1%2F..%2Fsettings',
    '#/camera/cam1/../../settings/devices',
    '#/camera/%2e%2e',
    '#/settings/cameras/../devices',
    '#/settings/devices/',
    '#/camera/',
    '#/camera/cam 1',
    '#/camera/cam1/extra',
    '#/LIVE',
    '#/settings%2Fdevices',
    '#/' + 'a'.repeat(100000),
    '#/camera/' + 'b'.repeat(100000) + '!',
    '#/‮evil',
    '#/live\u0000',
  ];
  for (const hash of hostile) {
    const got = r.parse(hash);
    assert.equal(got.name, 'live', hash.slice(0, 60));
    assert.deepEqual(got.query, {}, hash.slice(0, 60));
    assert.equal('id' in got, false, hash.slice(0, 60));
  }
  const long = r.parse('#/camera/' + 'c'.repeat(5000));
  assert.equal(long.name, 'camera', 'a long but valid id still opens the camera screen');
  assert.equal(r.parse('#/live?x=<script>').query.x, '<script>', 'a query value stays text');
});

test('building with an id that is not an id cannot open another screen', () => {
  for (const id of ['../settings/devices', 'cam1#/settings/devices', '%2F', '']) {
    for (const name of ['camera', 'camera-settings']) {
      const back = r.parse(r.build({ name, id, query: {} }));
      assert.ok(back.name === name || back.name === 'live', `${name} ${id} became ${back.name}`);
      if (back.name === name) assert.equal(back.id, id);
    }
  }
  assert.equal(r.build({ name: 'nonsense' }), '#/live');
  assert.equal(r.build({ name: 'live', query: { a: '', b: null, c: 0 } }), '#/live?c=0');
});

test('Back from every screen', () => {
  const expect = {
    live: null, activity: null, recordings: null, settings: null, waiting: null,
    camera: 'live', devices: 'settings', alerts: 'settings', storage: 'settings', cameras: 'settings', server: 'settings',
    'camera-settings': 'cameras',
  };
  for (const [name, up] of Object.entries(expect)) {
    const p = r.parent({ name, id: 'cam1', query: { t: '1' } });
    assert.deepEqual(p, up ? { name: up, query: {} } : null, name);
  }
  let route = { name: 'camera-settings', id: 'cam1', query: {} };
  const chain = [];
  while (route) {
    chain.push(route.name);
    route = r.parent(route);
  }
  assert.deepEqual(chain, ['camera-settings', 'cameras', 'settings']);
  assert.equal(r.parent({ name: 'unknown' }), null);
  for (const name of Object.keys(expect)) {
    const p = r.parent({ name });
    if (p) assert.equal(r.tabOf(p), r.tabOf({ name }), `Back from ${name} changes tab`);
  }
});

test('every route for every role, including roles changing while open', () => {
  const roles = ['admin', 'viewer', 'pending', 'blocked', null, undefined, 'owner'];
  for (const route of EVERY) {
    for (const role of roles) {
      const got = r.resolve(route, role);
      assert.ok(r.allowed(got, role) || got.name === 'waiting', `${role} on ${route.name} lands on ${got.name}, which it may not open`);
      if (role === 'admin' || role === 'viewer') {
        assert.notEqual(got.name, 'waiting', `${role} sent to waiting from ${route.name}`);
        if (r.allowed(route, role)) assert.equal(got, route);
      } else {
        assert.equal(got.name, 'waiting', `${role} on ${route.name}`);
      }
      if (role === 'viewer' && r.SCREENS[route.name].role === 'admin') assert.equal(got.name, 'settings');
    }
  }
  let route = { name: 'camera-settings', id: 'cam1', query: {} };
  const seen = [];
  for (const role of ['admin', 'viewer', 'pending', 'blocked', 'viewer', 'admin']) {
    route = r.resolve(route, role);
    seen.push(route.name);
  }
  assert.deepEqual(seen, ['camera-settings', 'settings', 'waiting', 'waiting', 'live', 'live']);
  assert.deepEqual(r.tabsFor('blocked'), []);
  assert.deepEqual(r.tabsFor(undefined), []);
  assert.deepEqual(r.railTabs('admin', 'wide'), ['live', 'activity', 'recordings', 'settings']);
  assert.deepEqual(r.railTabs('pending', 'tv'), []);
});

test('build escapes an id so it cannot add to the query', () => {
  const back = r.parse(r.build({ name: 'camera', id: 'cam1?tv=1', query: {} }));
  assert.notDeepEqual(back, { name: 'camera', id: 'cam1', query: { tv: '1' } });
  assert.doesNotMatch(r.build({ name: 'camera', query: {} }), /undefined/);
});

test('the camera screens: Add camera is not mistaken for a camera, and Back from an address goes to that camera', () => {
  assert.deepEqual(r.parse('#/settings/cameras/add'), { name: 'camera-add', query: {} });
  assert.deepEqual(r.parse('#/settings/cameras/cam4'), { name: 'camera-settings', id: 'cam4', query: {} });
  assert.deepEqual(r.parse('#/settings/cameras/cam4/address'), { name: 'camera-address', id: 'cam4', query: {} });
  assert.equal(r.build({ name: 'camera-add', query: {} }), '#/settings/cameras/add');
  assert.equal(r.build({ name: 'camera-address', id: 'cam4', query: {} }), '#/settings/cameras/cam4/address');
  assert.equal(r.build({ name: 'camera-address', id: '../x', query: {} }), '#/live', 'a bad id leads to Live');
  assert.equal(r.parse('#/settings/cameras/cam4/address/more').name, 'live');
  assert.equal(r.parse('#/settings/cameras/add/more').name, 'live');
  assert.deepEqual(r.parent({ name: 'camera-address', id: 'cam4', query: {} }), { name: 'camera-settings', id: 'cam4', query: {} });
  assert.deepEqual(r.parent({ name: 'camera-add', query: {} }), { name: 'cameras', query: {} });
  assert.deepEqual(r.parent({ name: 'camera-settings', id: 'cam4', query: {} }), { name: 'cameras', query: {} });
  for (const name of ['camera-add', 'camera-address']) {
    assert.equal(r.tabOf({ name }), 'settings');
    assert.equal(r.allowed({ name }, 'admin'), true);
    assert.equal(r.allowed({ name }, 'viewer'), false);
    assert.equal(r.allowed({ name }, 'pending'), false);
    assert.equal(r.allowed({ name }, 'blocked'), false);
  }
});
