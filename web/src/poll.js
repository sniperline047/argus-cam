/** Rules for polling the server and reacting to role changes. Pure; app.js does the timers and requests. */

/** The normal pause between polls for a role: 10 s while watching, 5 s while waiting, 30 s while blocked. */
export function pollInterval(role) {
  if (role === 'viewer' || role === 'admin') return 10000;
  if (role === 'pending') return 5000;
  return 30000;
}

/**
 * What each poll asks for: who am I always; cameras, events, the recording status (so "not recording" can say why)
 * and the settings (so a change made on another device shows here) while watching; the device list for admins.
 */
export function pollPlan(role) {
  if (role === 'admin') return ['me', 'cameras', 'events', 'recordings', 'settings', 'devices'];
  if (role === 'viewer') return ['me', 'cameras', 'events', 'recordings', 'settings'];
  return ['me'];
}

/** The next pause: back to the normal one after a success, doubling after a failure up to one minute. */
export function nextDelay(previous, ok, base) {
  if (ok) return base;
  const from = Math.max(previous || base, base);
  return Math.min(60000, from * 2);
}

/** What changes when the device's role changes. */
export function roleTransition(before, now) {
  const watching = (r) => r === 'viewer' || r === 'admin';
  return {
    dropPlayers: watching(before) && !watching(now),
    clearAdminData: before === 'admin' && now !== 'admin',
    startWatching: watching(now) && !watching(before),
    reroute: before !== now,
  };
}

/**
 * What changes when Argus leaves or returns to the home network, as told by two camera answers in a row: leaving
 * frees every live picture at once, so nothing keeps asking for video that cannot come; returning needs nothing,
 * because the tiles ask for their pictures again by themselves.
 */
export function homeTransition(before, now) {
  return { dropPlayers: !!before && !now, returned: !before && !!now };
}

/**
 * Numbers requests per kind so only the newest answer is used: `begin(kind)` gives a ticket, `isLatest(kind, ticket)`
 * says whether no newer request of that kind started since.
 */
export function createGenerations() {
  const gens = new Map();
  return {
    begin(kind) {
      const n = (gens.get(kind) || 0) + 1;
      gens.set(kind, n);
      return n;
    },
    isLatest(kind, ticket) {
      return gens.get(kind) === ticket;
    },
  };
}

/** Shares one running call: while a call is running, asking again returns the same promise. */
export function shared(fn) {
  let running = null;
  return () => {
    if (!running) running = Promise.resolve().then(fn).finally(() => { running = null; });
    return running;
  };
}
