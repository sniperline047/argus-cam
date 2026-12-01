import test from 'node:test';
import assert from 'node:assert/strict';
import { createApi, ApiError, errorKind, friendlyMessage, serverSentence, refusalMessage, buildUrl, clipUrl, segmentVideoUrl, streamUrl } from '../../../web/src/api.js';

function fakeFetch(answers) {
  const calls = [];
  const fn = async (url, init) => {
    calls.push({ url, init });
    const a = typeof answers === 'function' ? answers(url, init) : answers;
    if (a instanceof Error) throw a;
    return { ok: a.status >= 200 && a.status < 300, status: a.status, text: async () => a.body ?? '' };
  };
  fn.calls = calls;
  return fn;
}

test('GET requests ask for JSON and parse the answer', async () => {
  const f = fakeFetch({ status: 200, body: '{"role":"admin"}' });
  const api = createApi(f);
  assert.deepEqual(await api.me(), { role: 'admin' });
  assert.equal(f.calls[0].url, '/api/me');
  assert.equal(f.calls[0].init.method, 'GET');
  assert.equal(f.calls[0].init.body, undefined);
});

test('PUT and POST send JSON bodies to the right paths', async () => {
  const f = fakeFetch({ status: 200, body: '{"ok":true}' });
  const api = createApi(f);
  await api.saveSettings({ problems: { routerDown: false } });
  await api.setRole('n/X Y', 'viewer');
  await api.forget('abc');
  assert.equal(f.calls[0].init.method, 'PUT');
  assert.equal(f.calls[0].init.headers['Content-Type'], 'application/json');
  assert.equal(f.calls[0].init.body, '{"problems":{"routerDown":false}}');
  assert.equal(f.calls[1].url, '/api/devices/n%2FX%20Y/role');
  assert.equal(f.calls[1].init.body, '{"role":"viewer"}');
  assert.equal(f.calls[2].init.method, 'DELETE');
});

test('events query leaves out empty values', async () => {
  const f = fakeFetch({ status: 200, body: '{"events":[]}' });
  await createApi(f).events({ limit: 200, camera: '', day: undefined });
  assert.equal(f.calls[0].url, '/api/events?limit=200');
});

test('JSON errors become ApiError with kind and message', async () => {
  const api = createApi(fakeFetch({ status: 403, body: '{"error":"this device is not allowed to do that"}' }));
  await assert.rejects(api.devices(), (e) => e instanceof ApiError && e.kind === 'forbidden' && e.status === 403 && e.message === 'this device is not allowed to do that');
});

test('plain-text errors are kept, and a blocked device is told apart', async () => {
  const api = createApi(fakeFetch({ status: 403, body: 'this device is blocked\n' }));
  await assert.rejects(api.me(), (e) => e.kind === 'blocked' && e.message === 'this device is blocked');
});

test('network failures are kind network', async () => {
  const api = createApi(fakeFetch(new TypeError('Failed to fetch')));
  await assert.rejects(api.cameras(), (e) => e.kind === 'network' && e.status === 0);
});

test('recording status 404 means not set up yet; other errors still throw', async () => {
  assert.deepEqual(await createApi(fakeFetch({ status: 404, body: '404 page not found' })).recordingStatus(), { enabled: false, notSetUp: true });
  await assert.rejects(createApi(fakeFetch({ status: 500, body: '' })).recordingStatus(), (e) => e.kind === 'server');
  const ok = await createApi(fakeFetch({ status: 200, body: '{"enabled":true,"mode":"always"}' })).recordingStatus();
  assert.equal(ok.enabled, true);
});

test('errorKind', () => {
  assert.equal(errorKind(0), 'network');
  assert.equal(errorKind(404), 'notFound');
  assert.equal(errorKind(429), 'busy');
  assert.equal(errorKind(503), 'unavailable');
  assert.equal(errorKind(400), 'refused');
  assert.equal(errorKind(502), 'server');
});

test('friendlyMessage reads plainly', () => {
  assert.equal(friendlyMessage(new ApiError('server', 500, 'x'), 'turn on motion alerts'), "Couldn't turn on motion alerts. Try again.");
  assert.match(friendlyMessage(new ApiError('network', 0, 'x'), 'save'), /Argus isn't connected/);
  assert.match(friendlyMessage(new ApiError('forbidden', 403, 'x'), 'save'), /isn't allowed/);
});

test('URL helpers escape their parts', () => {
  assert.equal(buildUrl('/a', { b: 'x y', c: null }), '/a?b=x+y');
  assert.equal(segmentVideoUrl('../x'), '/api/recordings/segments/..%2Fx/video');
  assert.equal(streamUrl('cam1_sd'), '/rtc/api/ws?src=cam1_sd');
  assert.equal(clipUrl('cam1', Date.UTC(2026, 10, 30, 21, 0), Date.UTC(2026, 10, 30, 21, 2)), '/api/recordings/clip?camera=cam1&from=2026-11-30T21%3A00%3A00.000Z&to=2026-11-30T21%3A02%3A00.000Z');
});

test('every call uses the agreed method, path, headers and body', async () => {
  const f = fakeFetch({ status: 200, body: '{}' });
  const api = createApi(f);
  const cases = [
    [() => api.me(), 'GET', '/api/me', undefined],
    [() => api.cameras(), 'GET', '/api/cameras', undefined],
    [() => api.events({ camera: 'cam1', limit: 50 }), 'GET', '/api/events?camera=cam1&limit=50', undefined],
    [() => api.events(), 'GET', '/api/events', undefined],
    [() => api.settings(), 'GET', '/api/settings', undefined],
    [() => api.saveSettings({ recording: { keepDays: 7 } }), 'PUT', '/api/settings', '{"recording":{"keepDays":7}}'],
    [() => api.system(), 'GET', '/api/system', undefined],
    [() => api.devices(), 'GET', '/api/devices', undefined],
    [() => api.setRole('tv', 'blocked'), 'POST', '/api/devices/tv/role', '{"role":"blocked"}'],
    [() => api.forget('tv'), 'DELETE', '/api/devices/tv', undefined],
    [() => api.move('cam2', 'up'), 'POST', '/api/cameras/cam2/ptz', '{"direction":"up"}'],
    [() => api.recordingStatus(), 'GET', '/api/recordings/status', undefined],
    [() => api.recordingDays('cam1'), 'GET', '/api/recordings/days?camera=cam1', undefined],
    [() => api.segments('cam1', '2026-11-30'), 'GET', '/api/recordings/segments?camera=cam1&day=2026-11-30', undefined],
  ];
  for (const [call, method, url, body] of cases) {
    f.calls.length = 0;
    await call();
    assert.equal(f.calls.length, 1, `${method} ${url}: one request`);
    const { url: got, init } = f.calls[0];
    assert.equal(got, url);
    assert.equal(init.method, method, url);
    assert.equal(init.credentials, 'same-origin', url);
    assert.equal(init.headers.Accept, 'application/json', url);
    assert.equal(init.body, body, url);
    if (body === undefined) assert.equal('Content-Type' in init.headers, false, `${url}: no Content-Type without a body`);
    else assert.equal(init.headers['Content-Type'], 'application/json', url);
    assert.equal('mode' in init && init.mode !== 'same-origin' && init.mode !== undefined, false, url);
  }
});

test('nothing is ever sent to another origin, whatever the ids hold', async () => {
  const f = fakeFetch({ status: 200, body: '{}' });
  const api = createApi(f);
  const hostile = ['//evil.example', '../../api/system', 'a?role=admin', 'a#x', 'https://evil.example/x', '\\\\evil.example', '%2F%2Fevil', ' tv ', '<script>'];
  for (const id of hostile) {
    await api.setRole(id, 'viewer');
    await api.forget(id);
    await api.move(id, 'left');
    await api.recordingDays(id);
    await api.segments(id, '2026-11-30');
    await api.events({ camera: id, day: id });
  }
  for (const { url } of f.calls) {
    assert.ok(url.startsWith('/api/'), url);
    assert.ok(!url.startsWith('//'), url);
    const parsed = new URL(url, 'https://argus.example');
    assert.equal(parsed.origin, 'https://argus.example', url);
    assert.ok(parsed.pathname.startsWith('/api/'), `${url} leaves the API`);
  }
  const roleCalls = f.calls.filter((c) => c.init.method === 'POST' && c.url.endsWith('/role'));
  for (const c of roleCalls) {
    const path = new URL(c.url, 'https://argus.example').pathname;
    assert.match(path, /^\/api\/devices\/[^/]+\/role$/, `an id escaped its path segment: ${c.url}`);
  }
  for (const u of [segmentVideoUrl('//evil.example/x'), clipUrl('//evil', 0, 60000), streamUrl('//evil&src=other')]) {
    assert.equal(new URL(u, 'https://argus.example').origin, 'https://argus.example', u);
  }
  assert.equal(new URL(streamUrl('cam1_sd&src=x'), 'https://h.example').searchParams.getAll('src').length, 1);
});

test('status codes map to kinds and plain messages', async () => {
  const cases = [
    [400, '{"error":"recording mode must be always, motion or off"}', 'refused', 'Couldn\'t save. Try again.'],
    [403, '{"error":"this device is not allowed to do that"}', 'forbidden', "Couldn't save. This device isn't allowed to do that."],
    [403, 'this device is blocked\n', 'blocked', 'This device has been blocked.'],
    [404, '{"error":"unknown camera"}', 'notFound', "Couldn't save. Try again."],
    [421, 'unknown host\n', 'wrongAddress', "Couldn't save. Try again."],
    [429, '{"error":"camera is still moving"}', 'busy', "Couldn't save. Wait a moment and try again."],
    [500, '{"error":"the settings could not be saved"}', 'server', "Couldn't save. Try again."],
    [502, '', 'server', "Couldn't save. Try again."],
    [503, '{"error":"settings are not available"}', 'unavailable', "Couldn't save. Argus is starting up. Try again."],
  ];
  for (const [status, body, kind, words] of cases) {
    const api = createApi(fakeFetch({ status, body }));
    await assert.rejects(api.saveSettings({}), (e) => {
      assert.ok(e instanceof ApiError, `${status}`);
      assert.equal(e.kind, kind, `${status}`);
      assert.equal(e.status, status);
      assert.equal(friendlyMessage(e, 'save'), words, `${status}`);
      assert.ok(e.message.length > 0 && !/undefined|null/.test(e.message), `${status}: ${e.message}`);
      return true;
    });
  }
  const offline = createApi(fakeFetch(new TypeError('Failed to fetch')));
  await assert.rejects(offline.cameras(), (e) => e.kind === 'network' && friendlyMessage(e, 'load the cameras') === "Couldn't load the cameras. Argus isn't connected.");
});

test('unreadable answers', async () => {
  assert.equal(await createApi(fakeFetch({ status: 200, body: '<html>proxy page</html>' })).cameras(), null);
  assert.equal(await createApi(fakeFetch({ status: 200, body: '' })).cameras(), null);
  const brokenBody = createApi(async () => ({ ok: true, status: 200, text: async () => { throw new Error('stream cut'); } }));
  assert.equal(await brokenBody.me(), null);
  await assert.rejects(createApi(fakeFetch({ status: 500, body: '<html><b>Bad gateway</b></html>' })).me(), (e) => {
    assert.equal(e.kind, 'server');
    assert.equal(friendlyMessage(e), 'Something went wrong. Try again.');
    return true;
  });
  await assert.rejects(createApi(fakeFetch({ status: 418, body: '' })).me(), (e) => e.message === 'request failed (418)' && e.kind === 'server');
  await assert.rejects(createApi(fakeFetch({ status: 400, body: '{"error":' })).me(), (e) => e.kind === 'refused' && e.message === '{"error":');
});

test('friendlyMessage never shows the server text or an empty kind', () => {
  for (const err of [null, undefined, {}, new Error('raw <b>detail</b>'), new ApiError('weird', 999, 'x')]) {
    const m = friendlyMessage(err, 'turn sound on');
    assert.equal(m, "Couldn't turn sound on. Try again.");
  }
  assert.equal(friendlyMessage(null), 'Something went wrong. Try again.');
  assert.equal(friendlyMessage(new ApiError('blocked', 403, 'x'), 'anything'), 'This device has been blocked.');
});

test('recording status: only a 404 means not set up', async () => {
  for (const [status, kind] of [[403, 'forbidden'], [500, 'server'], [503, 'unavailable'], [400, 'refused']]) {
    await assert.rejects(createApi(fakeFetch({ status, body: '{"error":"x"}' })).recordingStatus(), (e) => e.kind === kind, String(status));
  }
  await assert.rejects(createApi(fakeFetch(new Error('offline'))).recordingStatus(), (e) => e.kind === 'network');
  assert.deepEqual(await createApi(fakeFetch({ status: 404, body: '404 page not found\n' })).recordingStatus(), { enabled: false, notSetUp: true });
  assert.deepEqual(await createApi(fakeFetch({ status: 200, body: '{"enabled":true}' })).recordingStatus(), { enabled: true });
});

test('errorKind edge cases', () => {
  assert.equal(errorKind(0), 'network');
  assert.equal(errorKind(403), 'forbidden');
  assert.equal(errorKind(403, 'This Device Is BLOCKED'), 'blocked');
  assert.equal(errorKind(401), 'forbidden');
  assert.equal(errorKind(421), 'wrongAddress');
  assert.equal(errorKind(undefined), 'server');
});

test('buildUrl leaves out empty values and keeps zero and false', () => {
  assert.equal(buildUrl('/api/events', { a: '', b: null, c: undefined }), '/api/events');
  assert.equal(buildUrl('/api/events', { limit: 0, flag: false }), '/api/events?limit=0&flag=false');
  assert.equal(buildUrl('/api/events', { day: '2026-11-30', q: 'a b&c=d' }), '/api/events?day=2026-11-30&q=a+b%26c%3Dd');
  assert.equal(clipUrl('cam1', Date.UTC(2026, 10, 30, 8), Date.UTC(2026, 10, 30, 8, 2)), '/api/recordings/clip?camera=cam1&from=2026-11-30T08%3A00%3A00.000Z&to=2026-11-30T08%3A02%3A00.000Z');
});

test('the camera routes use the agreed methods, paths and bodies', async () => {
  const f = fakeFetch({ status: 200, body: '{"ok":true}' });
  const api = createApi(f);
  await api.searchCameras();
  await api.testCamera('192.0.2.20');
  await api.addCamera('192.0.2.20', 'Garage');
  await api.changeCameraAddress('cam 4/x', '192.0.2.21');
  await api.removeCamera('cam4');
  assert.deepEqual(f.calls.map((c) => `${c.init.method} ${c.url} ${c.init.body ?? ''}`.trim()), [
    'POST /api/cameras/search',
    'POST /api/cameras/test {"address":"192.0.2.20"}',
    'POST /api/cameras {"address":"192.0.2.20","name":"Garage"}',
    'PATCH /api/cameras/cam%204%2Fx {"address":"192.0.2.21"}',
    'DELETE /api/cameras/cam4',
  ]);
  for (const c of f.calls) assert.equal(c.init.credentials, 'same-origin');
});

test('a refusal keeps the whole answer, so the checks that came with it can be shown', async () => {
  const api = createApi(fakeFetch({ status: 409, body: '{"error":"the camera did not pass the check","checks":[{"step":"reach","ok":false,"detail":"Nothing answers at this address."}]}' }));
  const err = await api.addCamera('192.0.2.20', 'Garage').catch((e) => e);
  assert.ok(err instanceof ApiError);
  assert.equal(err.status, 409);
  assert.equal(err.message, 'the camera did not pass the check');
  assert.equal(err.data.checks[0].detail, 'Nothing answers at this address.');
  const plain = await createApi(fakeFetch({ status: 502, body: 'bad gateway' })).searchCameras().catch((e) => e);
  assert.equal(plain.data, null);
  const lost = await createApi(fakeFetch(new Error('offline'))).searchCameras().catch((e) => e);
  assert.equal(lost.data, null);
});

test('the hub\'s own sentence is shown as a sentence; without one, or when the device itself is the problem, the usual words', () => {
  const said = (status, error) => new ApiError(errorKind(status, error), status, error, { error });
  assert.equal(serverSentence(said(409, 'there are already 16 cameras')), 'There are already 16 cameras.');
  assert.equal(serverSentence(said(409, 'Argus is away from home, so it cannot reach the cameras')), 'Argus is away from home, so it cannot reach the cameras.');
  assert.equal(serverSentence(said(400, '  that is the hub itself!  ')), 'That is the hub itself!');
  assert.equal(serverSentence(new ApiError('server', 500, 'request failed (500)', null)), '');
  assert.equal(serverSentence(new ApiError('server', 500, 'x', { error: 42 })), '');
  assert.equal(serverSentence(null), '');
  assert.ok(serverSentence(said(409, 'x'.repeat(900))).length <= 301);

  assert.equal(refusalMessage(said(409, 'there are already 16 cameras'), 'save the camera'), 'There are already 16 cameras.');
  assert.equal(refusalMessage(said(429, 'a search is already running'), 'look for cameras'), 'A search is already running.');
  assert.equal(refusalMessage(said(404, 'unknown camera'), 'remove Cabin'), 'Unknown camera.');
  assert.equal(refusalMessage(new ApiError('server', 500, 'request failed (500)', null), 'save the camera'), "Couldn't save the camera. Try again.");
  assert.equal(refusalMessage(new ApiError('network', 0, 'Argus did not answer'), 'save the camera'), "Couldn't save the camera. Argus isn't connected.");
  assert.equal(refusalMessage(said(403, 'admins only'), 'save the camera'), "Couldn't save the camera. This device isn't allowed to do that.");
  assert.equal(refusalMessage(said(403, 'this device is blocked'), 'save the camera'), 'This device has been blocked.');
});
