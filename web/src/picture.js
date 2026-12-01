/**
 * Pictures this device cannot show. A browser that cannot play a stream's video format is answered by the video
 * engine with sound only, or with a refusal; either way the picture would stay empty. The page remembers such a
 * stream until it is opened again and stops asking for it, so a camera screen can show the smaller picture instead.
 */

const unshowable = new Set();

/** How long a picture may play with no size at all before it counts as empty. */
export const EMPTY_MS = 4000;

/** How many times in a row the browser may fail to decode a picture it never showed before the page gives up. */
export const DECODE_TRIES = 2;

/** The line a camera screen shows while the smaller picture stands in for the sharp one. */
export const SMALLER_LINE = 'This device cannot play the sharp picture, so the smaller one is showing.';

/** Whether the engine's answer (for example `video/mp4; codecs="avc1.640029,flac"`) names a video format. */
export function answerHasPicture(answer) {
  return typeof answer === 'string' && /(^|[",\s])(avc1|hvc1|hev1)\./i.test(answer);
}

/** Whether a message from the engine means this device can never show the stream's picture. */
export function meansNoPicture(msg) {
  if (!msg || typeof msg.value !== 'string') return false;
  if (msg.type === 'mse') return !answerHasPicture(msg.value);
  return msg.type === 'error' && /^mse:.*codecs not matched/i.test(msg.value);
}

/** Whether a playing picture that has never had a size has been empty for too long. */
export function emptyTooLong(since, now, limit = EMPTY_MS) {
  return since > 0 && now - since > limit;
}

/** Remembers that this device cannot show a stream's picture. */
export function markNoPicture(stream) {
  if (stream) unshowable.add(stream);
}

/** Whether this device is known not to show a stream's picture. */
export function hasNoPicture(stream) {
  return !!stream && unshowable.has(stream);
}

/** Forgets everything learned, as opening the page again does. */
export function forgetPictures() {
  unshowable.clear();
}

/**
 * Which picture a camera screen asks for: the sharp one only when it is wanted and this device can show it. `fell`
 * is true when the smaller picture is standing in for a sharp one this device cannot play.
 */
export function pictureChoice(camera, wantSharp) {
  const sharpFails = hasNoPicture(camera.hd);
  const sharp = !!wantSharp && !sharpFails;
  return { stream: sharp ? camera.hd : camera.sd, sharp, sharpFails, fell: sharpFails && !hasNoPicture(camera.sd) };
}
