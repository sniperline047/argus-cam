/** Adding, changing and removing cameras: what is typed, what may be pressed and every sentence shown. Pure. */

import { formatBytes } from './format.js';

/** The most cameras Argus keeps, as the hub counts them. */
export const CAMERA_LIMIT = 16;

/** Why Add, Check and Change address are switched off while the hub is away from the home network. */
export const AWAY_REASON = 'Argus is away from home';

/** The hint under an address box. */
export const ADDRESS_HINT = 'Four numbers with dots between them, like 192.168.1.20.';

/** The hint under a name box. */
export const NAME_HINT = 'Up to 20 letters. Everyone sees this name.';

/**
 * What is said while the hub works. A search takes a few seconds, a check up to about twenty-five, and saving a
 * camera or a new address up to a minute, because the video is started again for the new list.
 */
export const WAIT_WORDS = {
  search: 'Looking for cameras. This can take a few seconds.',
  check: 'Checking the camera. This can take up to half a minute.',
  add: 'Saving the camera. This can take up to a minute. Live pictures pause for a moment.',
  address: 'Saving the new address. This can take up to a minute. Live pictures pause for a moment.',
};

/** What was typed as an address, without spaces, and with commas as dots (some phone keyboards only offer a comma). */
export function tidyAddress(text) {
  return String(text ?? '').replace(/\s+/g, '').replace(/,/g, '.');
}

/**
 * A helpful sentence when what was typed cannot be a camera's address, or "" when it looks like one. Only the shape
 * is checked here (four numbers from 0 to 255 with dots between them); whether the address is in the home, free and
 * really a camera is for the hub to say.
 */
export function addressProblem(text) {
  const v = tidyAddress(text);
  if (!v) return "Type the camera's address first.";
  if (/[^0-9.]/.test(v)) return 'An address has only numbers and dots, like 192.168.1.20.';
  const parts = v.split('.');
  if (parts.length !== 4 || parts.some((p) => p === '')) return 'An address is four numbers with dots between them, like 192.168.1.20.';
  if (parts.some((p) => p.length > 3 || Number(p) > 255)) return 'Each number in an address is between 0 and 255.';
  return '';
}

/** The address as the hub wants it: no spaces and no leading zeros ("192.168.001.020" is "192.168.1.20"). */
export function cleanAddress(text) {
  const v = tidyAddress(text);
  return addressProblem(v) ? v : v.split('.').map((p) => String(Number(p))).join('.');
}

/** A sentence when the new address typed for a camera is the one it already has, or "". */
export function sameAddressProblem(camera, text) {
  const has = camera && camera.address;
  return has && cleanAddress(text) === has ? 'That is the address this camera has now. Type the new one.' : '';
}

/** A camera's name as typed, without the spaces around it. */
export function tidyName(text) {
  return String(text ?? '').trim();
}

/** A sentence when a name cannot be used, or "" when it can (1 to 20 letters). */
export function nameProblem(text) {
  const n = Array.from(tidyName(text)).length;
  if (!n) return 'Give the camera a name first.';
  if (n > 20) return 'A name can have up to 20 letters.';
  return '';
}

/**
 * Why a camera cannot be added right now, or "": the hub is away from home (it cannot reach any camera), or the
 * list is full.
 */
export function addBlocked({ atHome = true, count = 0 } = {}) {
  if (!atHome) return AWAY_REASON;
  if (count >= CAMERA_LIMIT) return `There are already ${CAMERA_LIMIT} cameras, the most Argus can keep.`;
  return '';
}

const STEPS = ['reach', 'signin', 'video'];

const STEP_WORDS = {
  reach: { ok: 'The camera answers at this address.', failed: 'Nothing answers at this address.', skipped: 'Not tried, because nothing answered.' },
  signin: { ok: 'The camera accepted the sign-in.', failed: 'The camera did not accept the sign-in.', skipped: 'Not tried, because the step before did not pass.' },
  video: { ok: 'Both video streams are there.', failed: 'The video could not be opened.', skipped: 'Not tried, because the step before did not pass.' },
};

/**
 * The three checks of a test answer as lines to show, always in the order reach, sign-in, video:
 * [{step, ok, skipped, text}]. The hub's own sentence is used; a step it left out reads as not tried. `skipped`
 * marks a step after the one that failed: it was not tried, which is not the same as failing.
 */
export function checkLines(result) {
  const given = Array.isArray(result && result.checks) ? result.checks : [];
  let failedBefore = false;
  return STEPS.map((step) => {
    const c = given.find((x) => x && x.step === step);
    const ok = !!c && c.ok === true;
    const said = c && typeof c.detail === 'string' ? c.detail.trim() : '';
    const skipped = !ok && failedBefore;
    const text = said || STEP_WORDS[step][ok ? 'ok' : c && !failedBefore ? 'failed' : 'skipped'];
    if (!ok) failedBefore = true;
    return { step, ok, skipped, text };
  });
}

/** Whether a test answer says the camera can be saved: the hub says so and each of the three checks passed. */
export function checkPassed(result) {
  return !!result && result.ok === true && checkLines(result).every((l) => l.ok);
}

/**
 * What the banner says when the hub refused to save: its own sentence, or, when that sentence is already on screen
 * as one of the checks that came with the refusal, only `outcome` ("The camera was not saved."), so nothing is said
 * twice.
 */
export function refusedSaveWords(sentence, err, outcome) {
  const checks = err && err.data && Array.isArray(err.data.checks) ? err.data.checks : null;
  if (!checks) return sentence;
  const plain = (t) => String(t || '').trim().replace(/[.!?…]+$/, '').toLowerCase();
  return checkLines({ checks }).some((l) => plain(l.text) === plain(sentence)) ? outcome : sentence;
}

/** The heading over the three checks. */
export function checkTitle(result) {
  return checkPassed(result) ? 'All three checks passed' : 'A check did not pass';
}

/**
 * The line about a camera whose sharp picture uses a format some browsers cannot show, or "" when there is nothing
 * to say.
 */
export function sharpNote(result) {
  return result && String(result.sharp || '').toUpperCase() === 'H265'
    ? 'The sharp picture may not show on some browsers. The small picture will.'
    : '';
}

/** The line that tells an admin which camera answered, or "" when the hub could not learn it. */
export function hardwareLine(result) {
  const id = result && typeof result.hardwareId === 'string' ? result.hardwareId.trim() : '';
  return id ? `Hardware ID ${id}` : '';
}

/** How one camera found by a search is listed: what it calls itself (or "Camera") over its address. */
export function foundWords(found) {
  const label = found && typeof found.label === 'string' ? found.label.trim() : '';
  return { title: label || 'Camera', sub: (found && found.address) || '' };
}

/** The cameras a search found that can be listed: those with an address, each once. */
export function foundList(answer) {
  const seen = new Set();
  const out = [];
  for (const f of (answer && Array.isArray(answer.found) ? answer.found : [])) {
    if (!f || typeof f.address !== 'string' || !f.address || seen.has(f.address)) continue;
    seen.add(f.address);
    out.push(f);
  }
  return out;
}

/** The heading over what a search found. */
export function foundTitle(n) {
  return n === 1 ? '1 camera found' : `${n} cameras found`;
}

/** What an empty search says. */
export const SEARCH_EMPTY = {
  text: 'No new cameras found',
  detail: 'Check the camera is switched on and joined to the home Wi-Fi, then look again.',
};

/**
 * A camera's state as one word for the list: {word, kind}. Only Live and Offline are ever said; while Argus is away
 * or still starting there is no word.
 */
export function stateWord(camera, atHome = true) {
  if (!camera || !atHome || camera.state === 'away') return { word: '', kind: 'none' };
  if (camera.state === 'offline') return { word: 'Offline', kind: 'warning' };
  if (camera.state === 'live') return { word: 'Live', kind: 'ok' };
  return { word: '', kind: 'none' };
}

/** A camera's address for an admin, or what to say when the hub does not know it. */
export function addressWords(camera) {
  return (camera && camera.address) || 'Not known yet';
}

/** "No cameras yet", "1 camera", "3 cameras" for the Settings list. */
export function camerasSummary(cameras) {
  const n = (cameras || []).length;
  if (!n) return 'No cameras yet';
  return n === 1 ? '1 camera' : `${n} cameras`;
}

/**
 * The words for removing a camera: {title, body, confirm, danger, done, facts}. The question says what else goes:
 * its recordings, with their size when the hub gave it, and that they cannot be brought back.
 */
export function removeWords(camera) {
  const name = (camera && camera.name) || 'this camera';
  const bytes = camera ? Number(camera.recordedBytes) : NaN;
  let body;
  if (Number.isFinite(bytes) && bytes > 0) body = `Its recordings (${formatBytes(bytes)}) will be deleted and can't be brought back.`;
  else if (bytes === 0) body = 'It has no recordings. If you add it again later, it starts as a new camera.';
  else body = "Its recordings will be deleted and can't be brought back.";
  return {
    title: `Remove ${name}?`,
    body,
    confirm: 'Remove',
    danger: true,
    done: `${name} was removed.`,
    facts: camera && camera.address ? [{ label: 'Address', value: camera.address }] : [],
  };
}

/** The toast after a camera's address was changed. */
export function addressChangedWords(camera) {
  return `${(camera && camera.name) || 'The camera'} now uses ${addressWords(camera)}.`;
}
