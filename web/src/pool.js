/**
 * Keeps one live player per stream and parks players that left the screen, freeing them after a while. Pure
 * bookkeeping: the caller supplies how to make, park, check and free a player, and the timers.
 */

/**
 * The most players kept parked at once. Argus allows one device as many live pictures as there are cameras plus
 * four, so a full Live screen with three more held warm always fits, whatever the number of cameras.
 */
export const MAX_PARKED = 3;

/**
 * The stream names of cameras that were in the list before and are not now (a camera was removed). Their pictures
 * can never come back, so their players are freed at once.
 */
export function streamsGone(before, after) {
  const kept = new Set();
  for (const c of after || []) kept.add(c.sd).add(c.hd);
  const gone = [];
  for (const c of before || []) {
    for (const stream of [c.sd, c.hd]) if (stream && !kept.has(stream)) gone.push(stream);
  }
  return gone;
}

/**
 * Creates a pool. `deps`: create(stream), park(p), onScreen(p), free(p), later(fn, ms) → id, cancel(id), defer(fn).
 * At most `maxParked` players stay parked; one more frees the one parked longest.
 */
export function createPool(deps, parkMs = 90000, maxParked = MAX_PARKED) {
  const players = new Map();
  const timers = new Map();

  function stopTimer(stream) {
    if (timers.has(stream)) {
      deps.cancel(timers.get(stream));
      timers.delete(stream);
    }
  }

  function freeOldestParked() {
    while (timers.size > maxParked) {
      const stream = timers.keys().next().value;
      const p = players.get(stream);
      stopTimer(stream);
      players.delete(stream);
      if (p) deps.free(p);
    }
  }

  return {
    /** The player for a stream, made if needed; a parked player is taken back. */
    acquire(stream) {
      let p = players.get(stream);
      if (!p) {
        p = deps.create(stream);
        players.set(stream, p);
      }
      stopTimer(stream);
      return p;
    },
    /** Called when a player's place on screen goes away; if nobody took it back, it is parked, then freed later. */
    release(stream) {
      deps.defer(() => {
        const p = players.get(stream);
        if (!p || deps.onScreen(p)) return;
        deps.park(p);
        stopTimer(stream);
        timers.set(stream, deps.later(() => {
          timers.delete(stream);
          if (players.get(stream) === p && !deps.onScreen(p)) {
            players.delete(stream);
            deps.free(p);
          }
        }, parkMs));
        freeOldestParked();
      });
    },
    /** Frees one stream's player at once, wherever it is (for a camera that cannot send two streams together). */
    drop(stream) {
      const p = players.get(stream);
      stopTimer(stream);
      if (!p) return;
      players.delete(stream);
      deps.free(p);
    },
    /** Frees every player at once (the device lost its access, or left the home network). */
    dropAll() {
      for (const stream of [...timers.keys()]) stopTimer(stream);
      for (const p of players.values()) deps.free(p);
      players.clear();
    },
    size: () => players.size,
    has: (stream) => players.has(stream),
  };
}
