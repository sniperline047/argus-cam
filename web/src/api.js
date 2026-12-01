/** Talking to Argus. `createApi` takes a fetch function so the logic can be tested with a fake. */

/** An answer the page could not use, with a kind the screens can act on. `data` is the answer's JSON body, or null. */
export class ApiError extends Error {
  constructor(kind, status, message, data = null) {
    super(message);
    this.name = 'ApiError';
    this.kind = kind;
    this.status = status;
    this.data = data;
  }
}

/** Maps an HTTP status to a kind: network, forbidden, blocked, notFound, wrongAddress, busy, unavailable, refused or server. */
export function errorKind(status, text = '') {
  if (status === 0) return 'network';
  if (status === 403) return /blocked/i.test(text) ? 'blocked' : 'forbidden';
  if (status === 401) return 'forbidden';
  if (status === 404) return 'notFound';
  if (status === 421) return 'wrongAddress';
  if (status === 429) return 'busy';
  if (status === 503) return 'unavailable';
  if (status === 400) return 'refused';
  return 'server';
}

/** Plain words for an error, for a toast. `doing` reads like "turn on motion alerts". */
export function friendlyMessage(err, doing) {
  const kind = err && err.kind;
  const what = doing ? `Couldn't ${doing}.` : 'Something went wrong.';
  if (kind === 'network') return `${what} Argus isn't connected.`;
  if (kind === 'forbidden') return `${what} This device isn't allowed to do that.`;
  if (kind === 'blocked') return 'This device has been blocked.';
  if (kind === 'busy') return `${what} Wait a moment and try again.`;
  if (kind === 'unavailable') return `${what} Argus is starting up. Try again.`;
  return `${what} Try again.`;
}

/**
 * The sentence Argus itself gave for refusing, tidied to read as one (a capital first letter and a full stop), or ""
 * when it gave none.
 */
export function serverSentence(err) {
  const said = err && err.data && typeof err.data.error === 'string' ? err.data.error.trim() : '';
  if (!said) return '';
  const text = said.length > 300 ? `${said.slice(0, 299)}…` : said;
  const first = text.charAt(0).toUpperCase() + text.slice(1);
  return /[.!?…]$/.test(first) ? first : `${first}.`;
}

/**
 * What to say when Argus refused something: its own sentence when it gave one, otherwise the usual plain words. A
 * lost connection and a device that is not allowed keep the usual words, which say what to do about them.
 */
export function refusalMessage(err, doing) {
  const kind = err && err.kind;
  if (kind === 'network' || kind === 'forbidden' || kind === 'blocked' || kind === 'wrongAddress') return friendlyMessage(err, doing);
  return serverSentence(err) || friendlyMessage(err, doing);
}

/**
 * What the page does about a failed call: "offline" (show the "Can't connect to Argus" banner), "recheck"
 * (read /api/me again, the device's role may have changed) or "show" (a toast is enough).
 */
export function failureAction(err) {
  const kind = err && err.kind;
  if (kind === 'network') return 'offline';
  if (kind === 'forbidden' || kind === 'blocked' || kind === 'wrongAddress') return 'recheck';
  return 'show';
}

/** Builds the URL for a path and query object, leaving out empty values. */
export function buildUrl(path, query) {
  const q = new URLSearchParams();
  for (const [k, v] of Object.entries(query || {})) {
    if (v !== undefined && v !== null && v !== '') q.set(k, String(v));
  }
  const qs = q.toString();
  return qs ? `${path}?${qs}` : path;
}

/** Creates the API client around a fetch function. */
export function createApi(fetchFn) {
  async function request(method, path, { query, body } = {}) {
    const init = { method, headers: { Accept: 'application/json' }, credentials: 'same-origin' };
    if (body !== undefined) {
      init.headers['Content-Type'] = 'application/json';
      init.body = JSON.stringify(body);
    }
    let res;
    try {
      res = await fetchFn(buildUrl(path, query), init);
    } catch (e) {
      throw new ApiError('network', 0, 'Argus did not answer');
    }
    const text = await res.text().catch(() => '');
    let data = null;
    if (text) {
      try {
        data = JSON.parse(text);
      } catch {
        data = null;
      }
    }
    if (!res.ok) {
      const message = (data && data.error) || text.trim() || `request failed (${res.status})`;
      throw new ApiError(errorKind(res.status, message), res.status, message, data);
    }
    return data;
  }

  const enc = encodeURIComponent;
  return {
    request,
    me: () => request('GET', '/api/me'),
    cameras: () => request('GET', '/api/cameras'),
    events: (query) => request('GET', '/api/events', { query }),
    settings: () => request('GET', '/api/settings'),
    saveSettings: (change) => request('PUT', '/api/settings', { body: change }),
    system: () => request('GET', '/api/system'),
    devices: () => request('GET', '/api/devices'),
    setRole: (id, role) => request('POST', `/api/devices/${enc(id)}/role`, { body: { role } }),
    forget: (id) => request('DELETE', `/api/devices/${enc(id)}`),
    check: (id) => request('POST', `/api/cameras/${enc(id)}/check`),
    searchCameras: () => request('POST', '/api/cameras/search'),
    testCamera: (address) => request('POST', '/api/cameras/test', { body: { address } }),
    addCamera: (address, name) => request('POST', '/api/cameras', { body: { address, name } }),
    changeCameraAddress: (id, address) => request('PATCH', `/api/cameras/${enc(id)}`, { body: { address } }),
    removeCamera: (id) => request('DELETE', `/api/cameras/${enc(id)}`),
    move: (id, direction) => request('POST', `/api/cameras/${enc(id)}/ptz`, { body: { direction } }),
    recordingStatus: async () => {
      try {
        return await request('GET', '/api/recordings/status');
      } catch (e) {
        if (e.kind === 'notFound') return { enabled: false, notSetUp: true };
        throw e;
      }
    },
    recordingDays: (camera) => request('GET', '/api/recordings/days', { query: { camera } }),
    segments: (camera, day) => request('GET', '/api/recordings/segments', { query: { camera, day } }),
  };
}

/** The URL of one recorded segment's video. */
export function segmentVideoUrl(id) {
  return `/api/recordings/segments/${encodeURIComponent(id)}/video`;
}

/** The download URL for a clip between two moments (the server allows at most 10 minutes). */
export function clipUrl(camera, from, to) {
  return buildUrl('/api/recordings/clip', { camera, from: new Date(from).toISOString(), to: new Date(to).toISOString() });
}

/** The live video WebSocket path for a stream name. */
export function streamUrl(stream) {
  return `/rtc/api/ws?src=${encodeURIComponent(stream)}`;
}
