/**
 * A made-up hub for the camera screens' tests. It answers the camera routes the way docs/API.md says the real one
 * does (search, test, add, change address, remove, the list), with the real hub's sentences, keeps its own camera
 * list, and remembers what was sent.
 */

const AWAY = 'Argus is away from home, so it cannot reach the cameras';

/** The hub's sentences that the tests name. */
export const SAID = {
  away: AWAY,
  busy: 'this device is already looking for a camera or checking one; wait for that to finish',
  searchFailed: 'Argus could not look for cameras just now; try again, or enter the address instead',
  taken: 'another camera in the list already has that address',
  notHome: "that address is not on the home network; a camera's address starts like the hub's own, 192.168.1.…",
  full: 'there are already 16 cameras',
  name: 'the name must have 1 to 20 characters',
  notSaved: 'the change could not be made, and nothing was changed; try again',
  signInRefused: 'The camera did not accept the sign-in. It needs the same user name and password as the other cameras (CAMERA_USERNAME and CAMERA_PASSWORD in the settings file).',
  signInUnsure: 'The camera accepted the sign-in. Its hardware ID could not be confirmed, so Argus will not follow it if its address changes.',
  videoSkipped: 'Not tried, because the sign-in did not work.',
  wrongCamera: 'The device at this address is not this camera.',
};

/** The sentence of the first check that did not pass: what a refused add or change gives as its error. */
function firstFailed(res) {
  return (res.checks.find((c) => !c.ok) || {}).detail || '';
}

/** A test answer with all three checks passed. */
export function passing(address, extra = {}) {
  return {
    address,
    ok: true,
    checks: [
      { step: 'reach', ok: true, detail: 'The camera answers at this address.' },
      { step: 'signin', ok: true, detail: 'The camera accepted the sign-in.' },
      { step: 'video', ok: true, detail: 'Both video streams are there.' },
    ],
    hardwareId: '02:00:00:00:01:09',
    sharp: 'H264',
    small: 'H264',
    ...extra,
  };
}

/** A test answer where the sign-in was refused, so the video was not tried. */
export function failing(address) {
  return {
    address,
    ok: false,
    checks: [
      { step: 'reach', ok: true, detail: 'The camera answers at this address.' },
      { step: 'signin', ok: false, detail: SAID.signInRefused },
      { step: 'video', ok: false, detail: SAID.videoSkipped },
    ],
    hardwareId: '',
    sharp: '',
    small: '',
  };
}

/** A test answer for a camera that is there but is not the one whose address is being changed. */
export function wrongCamera(address) {
  return {
    address,
    ok: false,
    checks: [
      { step: 'reach', ok: true, detail: 'The camera answers at this address.' },
      { step: 'signin', ok: false, detail: SAID.wrongCamera },
      { step: 'video', ok: false, detail: SAID.videoSkipped },
    ],
    hardwareId: '',
    sharp: '',
    small: '',
  };
}

/** One camera as an admin's `/api/cameras` lists it. */
export function camera(n, name, extra = {}) {
  return { id: `cam${n}`, name, sd: `cam${n}_sd`, hd: `cam${n}_hd`, state: 'live', offlineSince: null, lastSeen: null, checkedAt: null, addressKnown: true, address: `192.0.2.${10 + n}`, recording: false, recordedBytes: 0, router: null, ...extra };
}

/**
 * Creates the hub. `cameras` is its list, `found` what a search finds, `tests` the test answer per address (a
 * passing one when not given), `changes` the test answer a change of address gets per address (the hub then knows
 * which camera it expects), `refuse` a map from "METHOD path" to {status, error, checks?} for one refusal each
 * (status 0 is a lost connection). `hold()` makes the next answer wait until the function it returns is called.
 * Like the real hub, it does one search, test, add or change at a time and refuses a second one meanwhile.
 */
export function createHub({ cameras = [], atHome = true, found = [], tests = {}, changes = {}, refuse = {} } = {}) {
  const sent = [];
  let next = cameras.length + 1;
  let gate = null;
  let working = false;
  const hub = {
    cameras,
    atHome,
    found,
    tests,
    addressChanges: changes,
    refuse,
    sent,
    recStatus: { enabled: true, hasRecordings: true, mode: 'always', cameras: [] },
    changes: () => sent.filter((s) => !s.startsWith('GET')),
    list: () => ({ atHome: hub.atHome, ptzEnabled: false, cameras: hub.cameras.map((c) => ({ ...c, state: hub.atHome ? c.state : 'away' })) }),
    hold() {
      let open;
      gate = new Promise((resolve) => { open = resolve; });
      return () => {
        gate = null;
        open();
      };
    },
    async fetch(url, init) {
      const body = init.body ? JSON.parse(init.body) : null;
      const key = `${init.method} ${url}`;
      sent.push(`${key}${init.body ? ` ${init.body}` : ''}`);
      const answer = (status, data) => ({ ok: status >= 200 && status < 300, status, text: async () => JSON.stringify(data) });
      const one = /^\/api\/cameras\/([^/]+)$/.exec(url);
      const needsHome = key === 'POST /api/cameras/search' || key === 'POST /api/cameras/test' || key === 'POST /api/cameras' || (one && init.method === 'PATCH');
      if (needsHome && working) return answer(429, { error: SAID.busy });
      if (needsHome) working = true;
      try {
        if (gate) await gate;
        return hub.answer(key, url, init, body, one, needsHome, answer);
      } finally {
        if (needsHome) working = false;
      }
    },
    answer(key, url, init, body, one, needsHome, answer) {
      if (hub.refuse[key]) {
        const { status, ...data } = hub.refuse[key];
        delete hub.refuse[key];
        if (status === 0) throw new TypeError('the connection was lost');
        return answer(status, data);
      }
      if (needsHome && !hub.atHome) return answer(409, { error: AWAY });
      if (key === 'GET /api/cameras') return answer(200, hub.list());
      if (url === '/api/recordings/status') return answer(200, hub.recStatus);
      if (url.startsWith('/api/recordings/days')) return answer(200, { days: [] });
      if (key === 'POST /api/cameras/search') {
        const taken = new Set(hub.cameras.map((c) => c.address));
        return answer(200, { found: hub.found.filter((f) => !taken.has(f.address)) });
      }
      const test = (address) => hub.tests[address] || passing(address);
      if (key === 'POST /api/cameras/test') {
        if (hub.cameras.some((c) => c.address === body.address)) return answer(409, { error: SAID.taken });
        return answer(200, test(body.address));
      }
      if (key === 'POST /api/cameras') {
        if (hub.cameras.length >= 16) return answer(409, { error: SAID.full });
        const res = test(body.address);
        if (!res.ok) return answer(409, { error: firstFailed(res), checks: res.checks });
        const cam = camera(next++, body.name, { address: body.address });
        hub.cameras.push(cam);
        return answer(201, cam);
      }
      if (one && init.method === 'PATCH') {
        const cam = hub.cameras.find((c) => c.id === one[1]);
        if (!cam) return answer(404, { error: 'unknown camera' });
        if (cam.address === body.address) return answer(200, cam);
        const res = hub.addressChanges[body.address] || test(body.address);
        if (!res.ok) return answer(409, { error: firstFailed(res), checks: res.checks });
        cam.address = body.address;
        return answer(200, cam);
      }
      if (one && init.method === 'DELETE') {
        const i = hub.cameras.findIndex((c) => c.id === one[1]);
        if (i < 0) return answer(404, { error: 'unknown camera' });
        const [gone] = hub.cameras.splice(i, 1);
        return answer(200, { removed: gone.id, recordingsDeletedBytes: gone.recordedBytes || 0 });
      }
      return answer(200, { ok: true });
    },
  };
  return hub;
}
