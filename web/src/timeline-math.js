/** The day timeline's maths: windows, positions, merged marks, the time bubble and stepping. Pure, times in ms. */

import { zoneHour, msIntoHour } from './format.js';

const MIN = 60000;
const HOUR = 60 * MIN;

/** A position from 0 to 1 for a time within a window {from, to}, clamped. */
export function timeToFraction(t, win) {
  const span = win.to - win.from;
  if (span <= 0) return 0;
  return Math.min(1, Math.max(0, (t - win.from) / span));
}

/** The time at a position from 0 to 1 within a window. */
export function fractionToTime(f, win) {
  const c = Math.min(1, Math.max(0, f));
  return Math.round(win.from + c * (win.to - win.from));
}

/** The whole day as a window. */
export function dayWindow(dayFrom, dayTo) {
  return { from: dayFrom, to: dayTo };
}

/** The zoomed window: three hours either side of the playhead, slid back inside the day at its edges. */
export function nearWindow(playhead, dayFrom, dayTo, half = 3 * HOUR) {
  const span = Math.min(half * 2, dayTo - dayFrom);
  let from = playhead - span / 2;
  from = Math.max(dayFrom, Math.min(from, dayTo - span));
  return { from, to: from + span };
}

/** Milliseconds recorded in a list of segments. */
export function recordedTotal(segments) {
  return segments.reduce((sum, s) => sum + Math.max(0, s.end - s.start), 0);
}

/**
 * A window that fits what was recorded: from the first segment's start to the last one's end, with a little room on
 * both sides, at least 15 minutes wide, inside the day. Null when nothing was recorded.
 */
export function fitWindow(segments, dayFrom, dayTo) {
  if (!segments.length) return null;
  const first = Math.min(...segments.map((s) => s.start));
  const last = Math.max(...segments.map((s) => s.end));
  const room = Math.max((last - first) * 0.1, 2 * MIN);
  let from = first - room;
  let to = last + room;
  const min = 15 * MIN;
  if (to - from < min) {
    const mid = (first + last) / 2;
    from = mid - min / 2;
    to = mid + min / 2;
  }
  from = Math.max(dayFrom, from);
  to = Math.min(dayTo, to);
  return { from, to };
}

/** The zoom a day starts at: fit to what exists when under an hour was recorded, otherwise six hours. */
export function defaultZoom(segments) {
  const total = recordedTotal(segments);
  return total > 0 && total < HOUR ? 'fit' : 'near';
}

/** The window for a zoom level: "fit" (what was recorded), "near" (six hours) or "day". */
export function zoomWindow(zoom, playhead, dayFrom, dayTo, segments = []) {
  if (zoom === 'day') return dayWindow(dayFrom, dayTo);
  if (zoom === 'fit') {
    const w = fitWindow(segments, dayFrom, dayTo);
    if (w && playhead >= w.from && playhead <= w.to) return w;
  }
  return nearWindow(playhead, dayFrom, dayTo);
}

/**
 * Turns motion times into marks on a track `width` pixels wide. Marks closer than `minGap` pixels merge into one with a
 * count; the merged mark sits at its first time. Marks outside the window are left out.
 */
export function mergeMarks(times, win, width, minGap = 8) {
  const sorted = times.filter((t) => t >= win.from && t <= win.to).sort((a, b) => a - b);
  const out = [];
  for (const t of sorted) {
    const x = timeToFraction(t, win) * width;
    const last = out[out.length - 1];
    if (last && x - last.x < minGap) {
      last.count += 1;
      last.times.push(t);
    } else {
      out.push({ x, time: t, count: 1, times: [t] });
    }
  }
  return out;
}

/** The bubble's left edge so a bubble of `bubbleWidth` centred on `x` never leaves a track of `trackWidth`. */
export function clampBubble(x, bubbleWidth, trackWidth) {
  if (bubbleWidth >= trackWidth) return 0;
  return Math.min(trackWidth - bubbleWidth, Math.max(0, x - bubbleWidth / 2));
}

/** The step for a held arrow key: one minute, then five after 6 repeats, then fifteen after 16. */
export function stepSize(repeats) {
  if (repeats >= 16) return 15 * MIN;
  if (repeats >= 6) return 5 * MIN;
  return MIN;
}

/** Moves the playhead by one step in a direction (-1 or 1), staying inside the day. */
export function stepTime(t, dir, repeats, dayFrom, dayTo) {
  return Math.min(dayTo, Math.max(dayFrom, t + dir * stepSize(repeats)));
}

/** Recorded stretches as fractions of the window: [{left, width}] for segments that overlap it. */
export function stretches(segments, win) {
  const out = [];
  for (const s of joinSegments(segments)) {
    const a = Math.max(s.start, win.from);
    const b = Math.min(s.end, win.to);
    if (b <= a) continue;
    out.push({ left: timeToFraction(a, win), width: timeToFraction(b, win) - timeToFraction(a, win) });
  }
  return out;
}

/** Segments that overlap or touch (within a second) joined into continuous stretches {start, end}, in time order. */
export function joinSegments(segments) {
  const sorted = [...segments].sort((a, b) => a.start - b.start);
  const out = [];
  for (const s of sorted) {
    const last = out[out.length - 1];
    if (last && s.start <= last.end + 1000) last.end = Math.max(last.end, s.end);
    else out.push({ start: s.start, end: s.end });
  }
  return out;
}

/** Where to start playing a segment when playback runs on into it from the one before: after its covered seconds. */
export function joinOffset(segment) {
  const skip = Number(segment && segment.skip);
  return Number.isFinite(skip) && skip > 0 ? skip : 0;
}

/** The stamp to show: never earlier than the last one during continuous play; any time after a seek. */
export function nextStamp(previous, t, continuous) {
  return continuous && Number.isFinite(previous) && t < previous ? previous : t;
}

/**
 * Finds what to play for a moment: the segment that contains it (with the offset into it in seconds), or the next one
 * after it starting at zero. Where two segments overlap, the earlier one plays unless the moment is within its last
 * half second. Returns null when nothing is recorded at or after that moment. Segments are in time order.
 */
export function findSegment(segments, t) {
  for (let i = 0; i < segments.length; i++) {
    const s = segments[i];
    if (t >= s.start && t < s.end) {
      const next = segments[i + 1];
      if (next && t >= next.start && s.end - t <= 500) return { segment: next, offset: (t - next.start) / 1000 };
      return { segment: s, offset: (t - s.start) / 1000 };
    }
    if (s.start > t) return { segment: s, offset: 0 };
  }
  return null;
}

/** Whether a motion row is "Playing now": the playhead is inside that event (to its end, or 30 s when it has none). */
export function playingNow(playhead, motion) {
  if (!Number.isFinite(playhead) || !motion || !Number.isFinite(motion.time)) return false;
  const end = Number.isFinite(motion.end) && motion.end > motion.time ? motion.end : motion.time + 30000;
  return playhead >= motion.time && playhead <= end;
}

/** Whether two segments are the same recording file. Lists are read again while the screen is open, so compare ids. */
export function sameSegment(a, b) {
  if (!a || !b) return false;
  return a === b || (a.id !== undefined && a.id !== null && a.id === b.id);
}

/**
 * The segment after one, or null. The one given may come from an older copy of the list: it is found by id, and when
 * it is no longer listed, the first segment that starts after it is next.
 */
export function nextSegment(segments, current) {
  if (!current) return null;
  const i = segments.findIndex((s) => sameSegment(s, current));
  if (i >= 0) return i + 1 < segments.length ? segments[i + 1] : null;
  if (!Number.isFinite(current.start)) return null;
  return segments.find((s) => s.start > current.start) || null;
}

/**
 * Whether a next minute can still be written after the newest file: only on today, and only while Argus is on the
 * home network (away from it nothing is recorded, so waiting would never end).
 */
export function nextMinuteCanCome({ day, today, atHome = true }) {
  return day === today && atHome !== false;
}

/**
 * What to play after a finished file. When the list has nothing after it yet (the next minute is still being
 * written), reads the list again with `refresh()` and keeps looking every `retryMs` for as long as `keepTrying()`
 * holds. Resolves the segment to play, or null once `keepTrying()` says to stop.
 */
export async function nextToPlay({ finished, segments, refresh, keepTrying, wait, retryMs = 3000 }) {
  let refreshed = false;
  for (;;) {
    const next = nextSegment(segments(), finished);
    if (next) return next;
    if (!keepTrying()) return null;
    if (refreshed) {
      await wait(retryMs);
      if (!keepTrying()) return null;
    }
    await refresh();
    refreshed = true;
  }
}

/**
 * Where a rebuilt Recordings screen picks up (the layout changed, for example a phone turned sideways): the place
 * saved when the old screen went away, if that was at most `maxAgeMs` ago and the address still names the same
 * camera, day and time. Returns {t, playing} or null.
 */
export function resumePlace(saved, query, nowMs, maxAgeMs = 5000) {
  if (!saved || !query || !Number.isFinite(saved.t)) return null;
  const age = nowMs - saved.at;
  if (!(age >= 0 && age <= maxAgeMs)) return null;
  const same = (a, b) => (a ?? '') === (b ?? '');
  if (!same(saved.camera, query.camera) || !same(saved.day, query.day) || !same(saved.addressT, query.t)) return null;
  return { t: saved.t, playing: !!saved.playing };
}

/** The first motion time after `t` (more than two seconds later), or null. */
export function nextMotion(times, t) {
  const after = times.filter((m) => m > t + 2000).sort((a, b) => a - b);
  return after.length ? after[0] : null;
}

/**
 * Hour labels for a window, in the house's zone: [{fraction, hour}] at every `stepHours` within it. The ends of a whole day are labelled
 * by the caller ("Midnight").
 */
export function hourTicks(win, stepHours) {
  const out = [];
  let t = win.from + ((HOUR - msIntoHour(win.from)) % HOUR);
  for (; t <= win.to; t += HOUR) {
    const h = zoneHour(t);
    if (h % stepHours === 0) out.push({ fraction: timeToFraction(t, win), time: t, hour: h });
  }
  return out;
}

/** The label for an hour: "Midnight", "Noon", "6 am", "6 pm". */
export function hourLabel(h) {
  if (h === 0) return 'Midnight';
  if (h === 12) return 'Noon';
  return `${h % 12} ${h < 12 ? 'am' : 'pm'}`;
}

/** The span for "Save this clip": one minute either side of the playhead, inside the day. */
export function clipSpan(t, dayFrom, dayTo) {
  return { from: Math.max(dayFrom, t - MIN), to: Math.min(dayTo, t + MIN) };
}

/**
 * Where "Rewind 10 s" lands: ten seconds back when that moment was recorded; when it falls in a gap, the last
 * `seconds` of the recording before the gap (so it never lands back on the same spot); the day's start otherwise.
 */
export function rewindTarget(segments, t, seconds, dayFrom = -Infinity) {
  const target = t - seconds * 1000;
  if (segments.some((s) => target >= s.start && target < s.end)) return Math.max(dayFrom, target);
  let prev = null;
  for (const s of segments) if (s.end <= t && (!prev || s.end > prev.end)) prev = s;
  if (!prev) return Math.max(dayFrom, target);
  return Math.max(dayFrom, prev.start, prev.end - seconds * 1000);
}

/**
 * Whether the list of recordings for a day should be fetched again: only for today, when nothing is known after
 * the moment being played (the list was read when the screen opened and newer minutes have been written since).
 */
export function shouldRefreshDay({ day, today, segments, t }) {
  if (!day || day !== today) return false;
  if (!segments || !segments.length) return true;
  const last = segments[segments.length - 1];
  return !Number.isFinite(t) || t >= last.start;
}
