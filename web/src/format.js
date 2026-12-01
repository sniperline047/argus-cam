/**
 * Times, dates, durations and plain-words labels. Days and clock times are worked out in the house's time zone
 * (from /api/me), falling back to the device's own zone until it is known. Everything here is pure apart from that
 * one setting and the clock correction set by configureTime.
 */

const DAYS = ['Sun', 'Mon', 'Tue', 'Wed', 'Thu', 'Fri', 'Sat'];
const MONTHS = ['Jan', 'Feb', 'Mar', 'Apr', 'May', 'Jun', 'Jul', 'Aug', 'Sep', 'Oct', 'Nov', 'Dec'];
const SKEW_MS = 2 * 60000;

let zone;
let clockOffset = 0;
const formatters = new Map();

/** Whether a time zone name is one this browser knows. */
export function validZone(name) {
  if (!name || typeof name !== 'string') return false;
  try {
    new Intl.DateTimeFormat('en-GB', { timeZone: name });
    return true;
  } catch {
    return false;
  }
}

/**
 * Sets the house's time zone and corrects the clock: when this device's clock is more than two minutes away from the
 * server's `serverNow`, "now" follows the server. Unknown or missing values fall back to the device.
 */
export function configureTime({ timeZone, serverNow, deviceNow = Date.now() } = {}) {
  zone = validZone(timeZone) ? timeZone : undefined;
  const server = toDate(serverNow);
  const diff = server ? server.getTime() - deviceNow : 0;
  clockOffset = Math.abs(diff) > SKEW_MS ? diff : 0;
}

/** The zone in use, or undefined for the device's own zone. */
export function currentZone() {
  return zone;
}

/** "Now", corrected to the server's clock when the device's clock is wrong. */
export function now() {
  return new Date(Date.now() + clockOffset);
}

function formatter(tz) {
  const key = tz;
  let f = formatters.get(key);
  if (!f) {
    f = new Intl.DateTimeFormat('en-GB', {
      timeZone: key, hourCycle: 'h23', year: 'numeric', month: 'numeric', day: 'numeric',
      hour: 'numeric', minute: 'numeric', second: 'numeric', weekday: 'short',
    });
    formatters.set(key, f);
  }
  return f;
}

/** The calendar parts of a moment in the house's zone (the device's own zone when none is set): {year, month (1-12), day, hour, minute, second, weekday (0-6)}. */
export function zoneParts(value, tz = zone) {
  const d = toDate(value);
  if (!d) return null;
  if (!tz) {
    return { year: d.getFullYear(), month: d.getMonth() + 1, day: d.getDate(), hour: d.getHours(), minute: d.getMinutes(), second: d.getSeconds(), weekday: d.getDay() };
  }
  const out = {};
  for (const p of formatter(tz).formatToParts(d)) {
    if (p.type === 'weekday') out.weekday = DAYS.indexOf(p.value);
    else if (p.type !== 'literal') out[p.type] = Number(p.value);
  }
  if (out.hour === 24) out.hour = 0;
  return out;
}

function offsetAt(ms, tz) {
  const p = zoneParts(ms, tz);
  return Date.UTC(p.year, p.month - 1, p.day, p.hour, p.minute, p.second) - Math.floor(ms / 1000) * 1000;
}

/** Turns a Date, a number of milliseconds or an RFC 3339 string into a Date, or null. */
export function toDate(value) {
  if (value === null || value === undefined || value === '' || typeof value === 'boolean') return null;
  const d = value instanceof Date ? value : new Date(value);
  return Number.isNaN(d.getTime()) ? null : d;
}

function clock(h, m, s) {
  const hh = h % 12 === 0 ? 12 : h % 12;
  return `${hh}:${String(m).padStart(2, '0')}${s === undefined ? '' : `:${String(s).padStart(2, '0')}`} ${h < 12 ? 'am' : 'pm'}`;
}

/** "9:31 pm". */
export function formatTime(value) {
  const p = zoneParts(value);
  return p ? clock(p.hour, p.minute) : '';
}

/** "9:31:04 pm", used only for the playback stamp. */
export function formatTimeSeconds(value) {
  const p = zoneParts(value);
  return p ? clock(p.hour, p.minute, p.second) : '';
}

/** "Fri 27 Nov". */
export function formatDate(value) {
  const p = zoneParts(value);
  return p ? `${DAYS[p.weekday]} ${p.day} ${MONTHS[p.month - 1]}` : '';
}

function keyOf(y, m, d) {
  return `${String(y).padStart(4, '0')}-${String(m).padStart(2, '0')}-${String(d).padStart(2, '0')}`;
}

/** The house's day "2026-11-30" for a moment. */
export function dayKey(value) {
  const p = zoneParts(value);
  return p ? keyOf(p.year, p.month, p.day) : '';
}

function parseKey(key) {
  const m = /^(\d{4})-(\d{2})-(\d{2})$/.exec(typeof key === 'string' ? key : '');
  if (!m) return null;
  const [y, mo, d] = [Number(m[1]), Number(m[2]), Number(m[3])];
  if (mo < 1 || mo > 12 || d < 1) return null;
  const check = new Date(Date.UTC(y, mo - 1, d));
  if (check.getUTCMonth() !== mo - 1 || check.getUTCDate() !== d) return null;
  return { y, mo, d };
}

/** The day key `n` days after (or before, when negative) a key, by the calendar. */
export function addDays(key, n) {
  const k = parseKey(key);
  if (!k) return '';
  const t = new Date(Date.UTC(k.y, k.mo - 1, k.d + n));
  return keyOf(t.getUTCFullYear(), t.getUTCMonth() + 1, t.getUTCDate());
}

/** Midnight at the start of a "YYYY-MM-DD" day in the house's zone, or null when the key is malformed. */
export function dayStart(key, tz = zone) {
  const k = parseKey(key);
  if (!k) return null;
  if (!tz) return new Date(k.y, k.mo - 1, k.d);
  const guess = Date.UTC(k.y, k.mo - 1, k.d);
  let t = guess - offsetAt(guess, tz);
  t = guess - offsetAt(t, tz);
  return new Date(t);
}

/** Midnight at the end of a day (the start of the next one). */
export function dayEnd(key, tz = zone) {
  return parseKey(key) ? dayStart(addDays(key, 1), tz) : null;
}

/** "Today", "Yesterday" or "Fri 27 Nov" for a day key, relative to now. */
export function dayLabel(key, at = now()) {
  const start = dayStart(key);
  if (!start) return '';
  const today = dayKey(at);
  if (key === today) return 'Today';
  if (key === addDays(today, -1)) return 'Yesterday';
  const k = parseKey(key);
  const wd = new Date(Date.UTC(k.y, k.mo - 1, k.d)).getUTCDay();
  return `${DAYS[wd]} ${k.d} ${MONTHS[k.mo - 1]}`;
}

/** "9:10 pm" when the moment was today, otherwise "Yesterday, 9:10 pm" or "Fri 27 Nov, 9:10 pm". */
export function formatWhen(value, at = now()) {
  const d = toDate(value);
  if (!d) return '';
  const key = dayKey(d);
  if (key === dayKey(at)) return formatTime(d);
  return `${dayLabel(key, at)}, ${formatTime(d)}`;
}

/** "Offline since 9:10 pm" (or with the day when it was another day); "Offline" when the time is unknown. */
export function offlineSince(value, at = now()) {
  const d = toDate(value);
  return d ? `Offline since ${formatWhen(d, at)}` : 'Offline';
}

function plural(n, word) {
  return `${n} ${word}${n === 1 ? '' : 's'}`;
}

/** "less than a minute", "20 minutes", "1 hour 5 minutes", "3 days". */
export function formatDuration(ms) {
  if (!Number.isFinite(ms) || ms < 0) return '';
  const minutes = Math.floor(ms / 60000);
  if (minutes < 1) return 'less than a minute';
  if (minutes < 60) return plural(minutes, 'minute');
  const hours = Math.floor(minutes / 60);
  const rest = minutes % 60;
  if (hours < 24) return rest ? `${plural(hours, 'hour')} ${plural(rest, 'minute')}` : plural(hours, 'hour');
  return plural(Math.floor(hours / 24), 'day');
}

/** "just now", "11 minutes ago", "8 hours ago", "3 days ago": one unit only, rounded down. */
export function formatAgo(value, at = now()) {
  const d = toDate(value);
  if (!d) return '';
  const ms = at.getTime() - d.getTime();
  if (ms < 60000) return 'just now';
  const minutes = Math.floor(ms / 60000);
  if (minutes < 60) return `${plural(minutes, 'minute')} ago`;
  const hours = Math.floor(minutes / 60);
  if (hours < 24) return `${plural(hours, 'hour')} ago`;
  return `${plural(Math.floor(hours / 24), 'day')} ago`;
}

/** "Last seen 1:43 pm", "Last seen yesterday, 1:43 pm" or "Last seen Fri 27 Nov, 1:43 pm"; empty when unknown. */
export function lastSeenShort(value, at = now()) {
  const d = toDate(value);
  if (!d) return '';
  const key = dayKey(d);
  if (key === dayKey(at)) return `Last seen ${formatTime(d)}`;
  const label = dayLabel(key, at);
  return `Last seen ${label === 'Yesterday' ? 'yesterday' : label}, ${formatTime(d)}`;
}

/** "Last seen today at 1:43 pm", "Last seen yesterday at 1:43 pm", "Last seen Fri 27 Nov at 1:43 pm"; empty when unknown. */
export function lastSeenLong(value, at = now()) {
  const d = toDate(value);
  if (!d) return '';
  const label = dayLabel(dayKey(d), at);
  const day = label === 'Today' ? 'today' : label === 'Yesterday' ? 'yesterday' : label;
  return `Last seen ${day} at ${formatTime(d)}`;
}

/** "Sun 30 Nov · 9:42 pm" for the TV header clock. */
export function formatClock(at = now()) {
  const d = toDate(at);
  return d ? `${formatDate(d)} · ${formatTime(d)}` : '';
}

const MIB = 2 ** 20;
const GIB = 2 ** 30;

/** "18 GB", "450 MB", "0 MB", counted as the server counts its space setting (a gigabyte is 2^30 bytes). */
export function formatBytes(n) {
  if (!Number.isFinite(n) || n <= 0) return '0 MB';
  const gb = n / GIB;
  if (gb >= 10) return `${Math.round(gb)} GB`;
  if (gb >= 1) return `${gb.toFixed(1).replace(/\.0$/, '')} GB`;
  return `${Math.max(1, Math.round(n / MIB))} MB`;
}

/** "3 hours", "2 days" for an uptime in seconds. */
export function formatUptime(seconds) {
  if (!Number.isFinite(seconds) || seconds < 0) return '';
  return formatDuration(seconds * 1000);
}

function wrapMinutes(minutes) {
  if (typeof minutes !== 'number' || !Number.isFinite(minutes)) return null;
  return ((Math.round(minutes) % 1440) + 1440) % 1440;
}

/** Minutes since midnight to "11 pm" / "6:30 am"; empty for a bad number. */
export function formatClockMinutes(minutes) {
  const m = wrapMinutes(minutes);
  if (m === null) return '';
  const h = Math.floor(m / 60);
  const mm = m % 60;
  const hh = h % 12 === 0 ? 12 : h % 12;
  return `${hh}${mm ? `:${String(mm).padStart(2, '0')}` : ''} ${h < 12 ? 'am' : 'pm'}`;
}

/** "22:00" to minutes since midnight, or null. */
export function parseHHMM(text) {
  const m = /^([01]\d|2[0-3]):([0-5]\d)$/.exec(typeof text === 'string' ? text : '');
  return m ? Number(m[1]) * 60 + Number(m[2]) : null;
}

/** Minutes since midnight to "22:00"; empty for a bad number. */
export function toHHMM(minutes) {
  const m = wrapMinutes(minutes);
  if (m === null) return '';
  return `${String(Math.floor(m / 60)).padStart(2, '0')}:${String(m % 60).padStart(2, '0')}`;
}

/** Cuts a camera name to the 20 characters the design allows, never splitting a character. */
export function cameraName(name) {
  const n = String(name ?? '').trim() || 'Camera';
  const chars = Array.from(n);
  return chars.length > 20 ? `${chars.slice(0, 19).join('')}…` : n;
}

const ROLES = new Map([['admin', 'Admin'], ['viewer', 'Viewer'], ['pending', 'Waiting for approval'], ['blocked', 'Blocked']]);

/** The words for a device role. */
export function roleName(role) {
  return ROLES.get(role) || 'Unknown';
}

/** The hour (0-23) of a moment in the house's zone. */
export function zoneHour(value) {
  const p = zoneParts(value);
  return p ? p.hour : 0;
}

/** The minute and second within the hour of a moment in the house's zone, in milliseconds. */
export function msIntoHour(value) {
  const p = zoneParts(value);
  const d = toDate(value);
  return p ? (p.minute * 60 + p.second) * 1000 + (d.getTime() % 1000) : 0;
}
