/** What a camera tile shows, decided from the server's state and what its player is really doing. Pure. */

/**
 * The tile's view: "away", "offline", "nopicture", "live", "reconnecting", "connecting" or "starting". While Argus is away from
 * the home network (`atHome` false, or the server reports the camera as "away") every tile is "away": nothing is
 * known about any camera, so none says Live or Offline. Otherwise a tile whose picture is playing is "live" whatever
 * the server last said, except when the server says the camera is offline. "starting" is the time before the
 * server's first search, when no status word is shown. "nopicture" is a camera that is there but whose picture this
 * device cannot play (`noPicture`).
 */
export function tileView({ state, atHome = true, attached = false, playerStatus = 'connecting', frames = false, noPicture = false }) {
  if (isAway(state, atHome)) return 'away';
  if (state === 'offline') return 'offline';
  if (noPicture && !attached) return 'nopicture';
  if (attached && playerStatus === 'live' && frames) return 'live';
  if (attached && playerStatus === 'reconnecting') return 'reconnecting';
  if (state === 'starting') return 'starting';
  return 'connecting';
}

/** Whether a camera cannot be looked at because Argus is away from the home network. */
export function isAway(state, atHome = true) {
  return !atHome || state === 'away';
}

/**
 * The status word, its kind, and the overlay line for a view. An away tile has no status word and no attention
 * colour: the screen says once that Argus is away, and each tile only says it has no picture.
 */
export function tileWords(view) {
  switch (view) {
    case 'offline': return { kind: 'warning', word: 'Offline', overlay: null };
    case 'away': return { kind: 'muted', word: '', overlay: 'No picture right now' };
    case 'nopicture': return { kind: 'muted', word: '', overlay: "This device cannot show this camera's picture" };
    case 'live': return { kind: 'ok', word: 'Live', overlay: '' };
    case 'reconnecting': return { kind: 'muted', word: 'Reconnecting…', overlay: '' };
    case 'starting': return { kind: 'muted', word: '', overlay: '' };
    default: return { kind: 'muted', word: 'Connecting…', overlay: '' };
  }
}
