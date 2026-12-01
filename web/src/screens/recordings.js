/**
 * Recordings: pick a camera, a day, then a time on the timeline; plays the recorded one-minute files. Today's list is
 * read again while it is shown, so playback carries on into minutes written after the screen opened.
 */

import { h, icon, reconcile, setText, setAttr } from '../dom.js';
import { store, api, navigate, isAdmin, app } from '../context.js';
import { segmentVideoUrl, friendlyMessage } from '../api.js';
import { recordingsView, anyCameraRecords, hasRecordings, noCamerasDetail, awayWords } from '../store.js';
import { dayKey, dayLabel, dayStart, dayEnd, formatTime, formatTimeSeconds, toDate, now } from '../format.js';
import * as tm from '../timeline-math.js';
import { segmented, emptyState, linkButton, pageHeader, skeleton, button, controlItem, controlRow, banner } from '../components/ui.js';
import { ask, toast } from '../components/feedback.js';
import { eventRow } from '../components/event-row.js';
import '../components/timeline.js';

const CONTROLS_MS = 4000;
const TODAY_REFRESH_MS = 60000;
const NEXT_MINUTE_RETRY_MS = 3000;

let savedPlace = null;

class RecordingsScreen extends HTMLElement {
  connectedCallback() {
    this.className = 'screen screen-recordings';
    this.q = { ...this.route.query };
    const back = tm.resumePlace(savedPlace, this.q, Date.now());
    savedPlace = null;
    if (back) {
      this.q.t = new Date(back.t).toISOString();
      this.resumePlaying = back.playing;
    }
    this.follow = 0;
    this.body = h('div', { class: 'recordings-body' });
    this.header = pageHeader({ title: 'Recordings' });
    this.awayBanner = banner('warning');
    this.append(this.header, this.awayBanner, this.body);
    this.unsub = store.subscribe((st) => this.onStore(st));
    this.showAway(store.get());
    this.state = 'loading';
    this.body.append(...skeleton('tile', 1), ...skeleton('timeline', 1));
    this.load();
  }

  disconnectedCallback() {
    if (this.video && this.current && Number.isFinite(this.playhead)) {
      savedPlace = { camera: this.q.camera, day: this.q.day, addressT: this.q.t, t: this.playhead, playing: !this.video.paused || this.waitingForNext, at: Date.now() };
    }
    this.follow++;
    this.unsub();
    clearTimeout(this.controlsTimer);
    clearTimeout(this.retryTimer);
    clearTimeout(this.nextTimer);
    clearInterval(this.todayTimer);
    if (this.video) this.unload();
  }

  /** Says once that Argus is away from the home network; what is already recorded stays watchable. */
  showAway(st) {
    const w = awayWords(hasRecordings(st.recStatus) ? 'recordings' : 'recordings-empty');
    this.awayBanner.set(st.atHome ? '' : w.title, w.detail);
    if (!st.atHome && this.waitingForNext) this.stopWaiting();
  }

  onStore(st) {
    this.showAway(st);
    if (this.state === 'error' && st.reachable) this.load();
    if (this.state === 'days-error' && st.reachable && !this.loadingDays) this.loadDays();
    if (this.state === 'off') {
      if (hasRecordings(st.recStatus)) this.load();
      else this.showOff(st.recStatus);
    }
    this.render();
  }

  routeChanged(route) {
    const q = route.query || {};
    if (this.state !== 'ready' || (q.camera === this.q.camera && q.day === this.q.day && q.t === this.q.t)) return;
    const cameraChanged = q.camera && q.camera !== this.q.camera;
    const dayChanged = q.day && q.day !== this.q.day;
    this.q = { ...this.q, ...q };
    if (cameraChanged) {
      this.shownCamera = null;
      this.render();
    } else if (dayChanged && this.days) {
      this.renderDayChips(q.day);
      this.loadDay(q.day);
    } else if (q.t && this.segments) {
      const t = new Date(q.t).getTime();
      if (Number.isFinite(t) && Math.abs(t - (this.playhead || 0)) > 1000) this.seek(t);
    }
  }

  async load() {
    if (this.loadingNow) return;
    this.loadingNow = true;
    clearTimeout(this.retryTimer);
    let status;
    try {
      status = await api.recordingStatus();
    } catch (e) {
      this.loadingNow = false;
      if (!this.isConnected) return;
      app.failed(e);
      this.showError("Couldn't load the recordings", 'Trying again by itself.');
      this.retryTimer = setTimeout(() => this.load(), 10000);
      return;
    }
    this.loadingNow = false;
    store.set({ recStatus: status });
    if (!this.isConnected) return;
    if (recordingsView(status).kind !== 'timeline') {
      this.state = 'off';
      this.offKey = null;
      this.showOff(status);
      return;
    }
    this.state = 'ready';
    this.build();
    this.render();
  }

  /** The message when nothing is stored: what is true, and one button named for what it does (admins only). */
  showOff(status) {
    const s = store.get();
    const tv = s.mode === 'tv';
    const v = recordingsView(status, { admin: isAdmin(), tv, anyOn: anyCameraRecords(s.settings), atHome: s.atHome });
    if (v.kind === 'timeline') return;
    const key = JSON.stringify(v);
    if (key === this.offKey) return;
    this.offKey = key;
    const actions = [];
    if (v.action) actions.push(linkButton({ label: v.action.label, href: v.action.href, focusKey: 'rec-action' }));
    if (v.checkAgain) actions.push(button({ label: 'Check again', focusKey: 'check-again', onClick: () => this.load() }));
    this.body.replaceChildren(emptyState({ iconName: 'clock', text: v.text, detail: v.detail, action: actions }));
    if (tv && !actions.length) this.focusRail();
  }

  /** On the TV, with nothing to press here, focus goes to this screen's item in the rail so it stays visible. */
  focusRail() {
    const a = document.activeElement;
    if (a && a !== document.body && a.isConnected && !this.contains(a) && a.id !== 'screen') return;
    const item = document.querySelector('#nav [aria-current="page"]');
    if (item && !item.hidden) item.focus();
  }

  showError(text, detail) {
    this.state = 'error';
    this.body.replaceChildren(emptyState({ iconName: 'alert', text, detail, action: button({ label: 'Try again', focusKey: 'try-again', onClick: () => this.load() }) }));
  }

  build() {
    this.cameraChips = h('div', { class: 'chip-slot' });
    this.dayChips = h('div', { class: 'chip-slot' });
    this.video = h('video', { class: 'rec-video', playsinline: '', preload: 'metadata', muted: '' });
    this.video.muted = true;
    this.stamp = h('p', { class: 'rec-stamp-row' });
    this.noVideo = h('div', { class: 'rec-novideo', hidden: true });
    this.playItem = controlItem({ glyph: 'play', caption: 'Play', focusKey: 'play', ariaLabel: 'Play', onClick: () => this.togglePlay() });
    this.playItem.classList.add('play-item');
    const rewind = controlItem({ glyph: 'rewind', caption: 'Rewind 10 s', focusKey: 'rewind', onClick: () => this.rewind() });
    const skip = controlItem({ glyph: 'skip', caption: 'Skip 10 s', focusKey: 'skip', onClick: () => this.jumpBy(10) });
    this.nextMotionItem = controlItem({ glyph: 'chevronRight', caption: 'Next motion', focusKey: 'next-motion', onClick: () => this.jumpToNextMotion() });
    this.nextMotionItem.classList.add('tv-only');
    this.save = h('a', { class: 'control-item phone-wide-only', 'aria-label': 'Save this minute to this device', download: '', hidden: true, dataset: { focusKey: 'save' } },
      h('span', { class: 'control-glyph' }, icon('download')), h('span', { class: 'control-caption', text: 'Save' }));
    this.controls = controlRow('Playback', rewind, this.playItem, skip, this.nextMotionItem, this.save);
    this.controls.classList.add('rec-controls');
    this.nothing = h('div', { class: 'rec-nothing', hidden: true });
    this.picture = h('div', { class: 'rec-picture' }, this.video, this.noVideo, this.nothing);
    this.timeline = document.createElement('hc-timeline');
    this.timeline.addEventListener('hc-seek', (e) => this.seek(e.detail.time));
    this.motionRows = h('div', { class: 'card event-list' });
    this.motionEmpty = h('p', { class: 'section-note', text: 'No motion on this day.' });
    this.motion = h('section', { class: 'section rec-motion' }, h('h2', { class: 'section-title', text: 'Motion on this day' }), this.motionRows, this.motionEmpty);
    this.pickers = h('div', { class: 'rec-pickers' }, this.cameraChips, this.dayChips);
    this.body.replaceChildren(this.pickers, h('div', { class: 'rec-main' }, this.picture, this.stamp, this.controls), this.timeline, this.motion);

    this.video.addEventListener('loadedmetadata', () => this.applySeek());
    this.video.addEventListener('timeupdate', () => this.onTime());
    this.video.addEventListener('play', () => this.updatePlay());
    this.video.addEventListener('pause', () => this.updatePlay());
    this.video.addEventListener('ended', () => this.playNext());
    this.video.addEventListener('error', () => this.onVideoError());
    this.addEventListener('keydown', () => this.wakeControls());
    this.addEventListener('pointermove', () => this.wakeControls());
    this.wakeControls();
    clearInterval(this.todayTimer);
    this.todayTimer = setInterval(() => this.refreshToday(), TODAY_REFRESH_MS);
  }

  wakeControls() {
    this.classList.remove('controls-hidden');
    clearTimeout(this.controlsTimer);
    if (store.get().mode !== 'tv') return;
    this.controlsTimer = setTimeout(() => {
      if (!this.controls.contains(document.activeElement)) this.classList.add('controls-hidden');
    }, CONTROLS_MS);
  }

  togglePlay() {
    if (this.waitingForNext) {
      this.stopWaiting();
      return;
    }
    const more = this.current && (tm.nextSegment(this.segments || [], this.current) || tm.nextMinuteCanCome({ day: this.q.day, today: dayKey(now()), atHome: store.get().atHome }));
    if (this.video.ended && more) this.playNext();
    else if (this.video.paused) this.video.play().catch(() => {});
    else this.video.pause();
  }

  /** Stops carrying on into the next minute (the person paused, picked another time, or left). */
  stopWaiting() {
    this.follow++;
    this.waitingForNext = false;
    this.updatePlay();
  }

  updatePlay() {
    const paused = this.video.paused && !this.waitingForNext;
    this.playItem.querySelector('.control-glyph').replaceChildren(icon(paused ? 'play' : 'pause'));
    this.playItem.setCaption(paused ? 'Play' : 'Pause');
    this.playItem.setLabel(paused ? 'Play' : 'Pause');
  }

  /** With no cameras there is nothing to pick: one message, until a camera is added. */
  showNoCameras() {
    if (this.state === 'empty') return;
    if (this.video) this.unload();
    clearInterval(this.todayTimer);
    this.state = 'empty';
    this.shownCamera = null;
    this.chipsKey = null;
    this.body.replaceChildren(emptyState({ iconName: 'cameraOff', text: 'No cameras yet', detail: noCamerasDetail(isAdmin()) }));
  }

  render() {
    const s = store.get();
    if (this.state === 'empty' && s.cameras.length) {
      this.state = 'ready';
      this.build();
    }
    if (this.state !== 'ready' && this.state !== 'days-error') return;
    if (!s.camerasLoaded) return;
    if (!s.cameras.length) {
      this.showNoCameras();
      return;
    }
    const kept = s.cameras.some((c) => c.id === this.q.camera);
    const camera = kept ? this.q.camera : s.cameras[0].id;
    if (!kept && this.shownCamera && this.shownCamera === this.q.camera) {
      toast(`${this.shownName || 'That camera'} was removed. Showing ${s.cameras[0].name}.`);
    }
    this.shownName = s.cameras.find((c) => c.id === camera).name;
    const chipsKey = s.cameras.map((c) => `${c.id}:${c.name}`).join('|');
    const sameCamera = camera === this.shownCamera;
    if (!sameCamera || chipsKey !== this.chipsKey) {
      const hadFocus = this.cameraChips.contains(document.activeElement);
      this.chipsKey = chipsKey;
      this.shownCamera = camera;
      this.q.camera = camera;
      this.cameraChips.replaceChildren(segmented({ label: 'Camera', focusPrefix: 'rec-camera', value: camera, scroll: true, options: s.cameras.map((c) => ({ value: c.id, label: c.name })), onSelect: (v) => {
        this.q = { camera: v, day: this.q.day, t: this.playhead ? new Date(this.playhead).toISOString() : undefined };
        this.sync();
        this.render();
      } }));
      if (hadFocus) this.cameraChips.querySelector('[role="radio"][aria-checked="true"]')?.focus();
      if (sameCamera) return;
      this.focusChosenCamera();
      this.loadDays();
    }
  }

  /** On the TV, the screen opens with focus on the chosen camera's chip, wherever it was opened from. */
  focusChosenCamera() {
    if (store.get().mode !== 'tv' || this.chipFocused) return;
    this.chipFocused = true;
    requestAnimationFrame(() => {
      const a = document.activeElement;
      const lost = !a || a === document.body || a.id === 'screen' || !a.isConnected || this.contains(a);
      const chip = this.cameraChips.querySelector('[role="radio"][aria-checked="true"]');
      if (lost && chip && this.isConnected) chip.focus();
    });
  }

  sync() {
    navigate({ name: 'recordings', query: this.q }, { replace: true });
  }

  async loadDays() {
    const camera = this.q.camera;
    this.loadingDays = true;
    let days;
    try {
      days = (await api.recordingDays(camera)).days || [];
    } catch (e) {
      this.loadingDays = false;
      if (camera !== this.q.camera || !this.isConnected) return;
      if (e.kind === 'network') app.failed(e);
      this.state = 'days-error';
      this.shownCamera = null;
      this.nothing.hidden = false;
      this.nothing.replaceChildren(emptyState({ iconName: 'alert', text: "Couldn't load the recorded days", detail: friendlyMessage(e).replace(/^Something went wrong\. /, ''),
        action: button({ label: 'Try again', focusKey: 'try-again', onClick: () => this.loadDays() }) }));
      return;
    }
    this.loadingDays = false;
    if (camera !== this.q.camera || !this.isConnected) return;
    this.state = 'ready';
    this.days = days;
    const cam = store.get().cameras.find((c) => c.id === camera);
    this.classList.toggle('has-nothing', !days.length);
    this.nothing.hidden = !!days.length;
    if (!days.length) {
      this.unload();
      this.showNoVideo('');
      setText(this.stamp, '');
      const name = cam ? cam.name : 'this camera';
      this.dayChips.replaceChildren();
      this.nothing.replaceChildren(emptyState({ iconName: 'cameraOff', text: `Nothing recorded on ${name} yet`,
        action: linkButton({ label: `Watch ${name} live`, href: `#/camera/${camera}`, focusKey: 'watch-live' }) }));
      this.timeline.hidden = true;
      this.motion.hidden = true;
      return;
    }
    this.timeline.hidden = false;
    this.motion.hidden = false;
    const day = days.includes(this.q.day) ? this.q.day : days[0];
    this.renderDayChips(day);
    this.loadDay(day);
  }

  renderDayChips(day) {
    const shown = this.days.slice(0, 3);
    if (!shown.includes(day)) shown.push(day);
    const chips = segmented({ label: 'Day', focusPrefix: 'rec-day', value: day, scroll: true, options: shown.map((d) => ({ value: d, label: dayLabel(d) })), onSelect: (v) => this.loadDay(v) });
    if (this.days.length > 3) {
      const more = h('button', { type: 'button', class: 'segment', 'aria-label': 'Pick another day', dataset: { focusKey: 'rec-day-more' } }, icon('calendar'));
      more.addEventListener('click', async () => {
        const v = await ask({ title: 'Pick a day', choices: this.days.slice(0, 30).map((d) => ({ label: dayLabel(d), value: d })) });
        if (v) {
          this.renderDayChips(v);
          this.loadDay(v);
        }
      });
      (chips.group || chips).append(more);
    }
    this.dayChips.replaceChildren(chips);
  }

  async fetchDay(camera, day) {
    const data = await api.segments(camera, day);
    const ms = (v) => toDate(v)?.getTime() ?? null;
    return {
      segments: (data.segments || []).map((x) => ({ id: x.id, start: ms(x.start), end: ms(x.end), skip: Number(x.skip) || 0 })).filter((x) => x.start !== null && x.end !== null),
      motion: (data.motion || []).map((m) => ({ id: m.id, time: ms(m.time), end: ms(m.end) })).filter((m) => m.time !== null),
      offline: (data.offline || []).map((o) => ({ start: ms(o.start), end: ms(o.end) })),
    };
  }

  /** Puts a fresh list for the shown day in place, keeping the file being played. */
  applyDay(data) {
    const currentId = this.current && this.current.id;
    this.segments = data.segments;
    this.motionTimes = data.motion;
    this.offline = data.offline;
    if (currentId) this.current = this.segments.find((x) => x.id === currentId) || this.current;
    this.timeline.set({ dayFrom: this.dayFrom, dayTo: this.dayTo, segments: this.segments, motion: this.motionTimes.map((m) => m.time), offline: this.offline });
    this.renderMotion();
  }

  async loadDay(day) {
    const camera = this.q.camera;
    const keepClock = this.playhead ? this.playhead - (dayStart(dayKey(this.playhead))?.getTime() || 0) : null;
    this.q.day = day;
    let data;
    try {
      data = await this.fetchDay(camera, day);
    } catch (e) {
      this.showNoVideo(friendlyMessage(e, 'load this day'));
      return;
    }
    if (camera !== this.q.camera || day !== this.q.day || !this.isConnected) return;
    this.dayFrom = dayStart(day).getTime();
    this.dayTo = dayEnd(day).getTime();
    const asked = toDate(this.q.t)?.getTime() ?? null;
    let t;
    if (asked !== null && asked >= this.dayFrom && asked < this.dayTo) t = asked;
    else if (keepClock !== null) t = this.dayFrom + keepClock;
    else t = data.segments.length ? data.segments[data.segments.length - 1].start : this.dayFrom;
    this.current = null;
    this.applyDay(data);
    this.timeline.set({ playhead: t });
    const resume = !!this.resumePlaying;
    this.resumePlaying = false;
    this.seek(t, resume);
  }

  /** Reads today's list again when playback has reached its end; returns whether anything newer arrived. */
  async refreshToday() {
    if (this.refreshing || !this.segments || !tm.shouldRefreshDay({ day: this.q.day, today: dayKey(now()), segments: this.segments, t: this.playhead })) return false;
    this.refreshing = true;
    const camera = this.q.camera;
    const day = this.q.day;
    const before = this.segments.length ? this.segments[this.segments.length - 1].id : null;
    try {
      const data = await this.fetchDay(camera, day);
      if (camera !== this.q.camera || day !== this.q.day || !this.isConnected) return false;
      this.applyDay(data);
      const last = this.segments.length ? this.segments[this.segments.length - 1].id : null;
      return last !== before;
    } catch {
      return false;
    } finally {
      this.refreshing = false;
    }
  }

  renderMotion() {
    const list = [...(this.motionTimes || [])].sort((a, b) => b.time - a.time);
    this.motionEmpty.hidden = list.length > 0;
    this.motionRows.hidden = !list.length;
    this.nextMotionItem.hidden = tm.nextMotion(list.map((m) => m.time), this.playhead || this.dayFrom) === null;
    if (!list.length) {
      this.motionRows.replaceChildren();
      return;
    }
    reconcile(this.motionRows, list, (m) => m.id, () => eventRow(), (row, m) => {
      const recorded = (this.segments || []).some((sg) => m.time >= sg.start && m.time < sg.end);
      const playing = recorded && !!this.current && tm.playingNow(this.playhead, m);
      row.update({ event: { id: `m${m.id}`, kind: 'motion', recorded }, words: { title: formatTime(m.time), sub: recorded ? 'Play from here' : 'No recording' }, target: null, selected: playing });
      row.classList.toggle('event-unrecorded', !recorded);
      row.onclick = recorded ? () => this.seek(m.time) : null;
      row.onkeydown = recorded ? (e) => {
        if (e.key === 'Enter') this.seek(m.time);
      } : null;
    });
  }

  showNoVideo(text) {
    this.noVideo.hidden = !text;
    setText(this.noVideo, text || '');
  }

  seek(t, autoplay = true) {
    if (this.waitingForNext) this.stopWaiting();
    else this.follow++;
    this.playhead = t;
    this.continuous = false;
    this.lastStamp = t;
    this.q.t = new Date(t).toISOString();
    this.sync();
    this.timeline.setPlayhead(t);
    this.updateStamp(t);
    const found = tm.findSegment(this.segments || [], t);
    if (!found) {
      this.unload();
      this.updateSave();
      this.renderMotion();
      this.refreshToday().then((more) => {
        if (more && this.playhead === t) this.seek(t, autoplay);
      });
      this.showNoVideo('Nothing was recorded at this time.');
      return;
    }
    this.showNoVideo('');
    this.play(found.segment, found.offset, autoplay);
  }

  play(segment, offset, autoplay = true) {
    this.pendingSeek = { offset, autoplay };
    if (!tm.sameSegment(this.current, segment)) {
      this.current = segment;
      this.video.src = segmentVideoUrl(segment.id);
    } else {
      this.applySeek();
    }
    this.updateSave();
    this.renderMotion();
  }

  /** The download saves the one-minute file being played, as a single MP4. */
  updateSave() {
    const seg = this.current;
    this.save.hidden = !seg;
    if (!seg) return;
    const cam = store.get().cameras.find((c) => c.id === this.q.camera);
    setAttr(this.save, 'href', segmentVideoUrl(seg.id));
    setAttr(this.save, 'download', `${cam ? cam.name : 'Camera'} ${dayKey(seg.start)} ${formatTime(seg.start).replace(':', '.')}.mp4`);
  }

  applySeek() {
    const p = this.pendingSeek;
    if (!p) return;
    this.pendingSeek = null;
    this.video.currentTime = p.offset;
    if (p.autoplay) this.video.play().catch(() => {});
  }

  unload() {
    this.follow++;
    this.waitingForNext = false;
    this.current = null;
    this.pendingSeek = null;
    this.video.pause();
    this.video.removeAttribute('src');
    this.video.load();
    this.updatePlay();
  }

  /**
   * At the end of a file: the next one. On today, when the next minute is not listed yet, the list is read again every
   * few seconds until it is, unless the person pauses, picks another time or leaves.
   */
  async playNext() {
    const finished = this.current;
    if (!finished) return;
    const ticket = ++this.follow;
    const going = () => ticket === this.follow && this.isConnected && tm.nextMinuteCanCome({ day: this.q.day, today: dayKey(now()), atHome: store.get().atHome });
    this.waitingForNext = true;
    this.updatePlay();
    const next = await tm.nextToPlay({
      finished,
      segments: () => this.segments || [],
      refresh: () => this.refreshToday(),
      keepTrying: going,
      wait: (ms) => new Promise((resolve) => {
        clearTimeout(this.nextTimer);
        this.nextTimer = setTimeout(resolve, ms);
      }),
      retryMs: NEXT_MINUTE_RETRY_MS,
    });
    if (ticket !== this.follow) return;
    this.waitingForNext = false;
    if (next && this.isConnected) this.play(next, tm.joinOffset(next));
    else this.updatePlay();
  }

  /** A file that cannot be played (removed to make room, or broken): read the list again and carry on after it. */
  async onVideoError() {
    const bad = this.current;
    if (!bad) return;
    const camera = this.q.camera;
    const day = this.q.day;
    try {
      const data = await this.fetchDay(camera, day);
      if (camera !== this.q.camera || day !== this.q.day || !tm.sameSegment(this.current, bad)) return;
      this.applyDay(data);
    } catch {
      this.applyDay({ segments: this.segments, motion: this.motionTimes, offline: this.offline });
    }
    const after = tm.findSegment(this.segments.filter((x) => x.id !== bad.id), bad.end);
    if (after && after.segment.id !== bad.id) {
      this.current = null;
      this.play(after.segment, after.offset);
      return;
    }
    this.unload();
    this.showNoVideo("This part of the recording can't be played.");
  }

  jumpBy(seconds) {
    const t = (this.playhead || this.dayFrom) + seconds * 1000;
    this.seek(Math.min(this.dayTo, Math.max(this.dayFrom, t)));
  }

  rewind() {
    this.seek(Math.min(this.dayTo, tm.rewindTarget(this.segments || [], this.playhead || this.dayFrom, 10, this.dayFrom)));
  }

  jumpToNextMotion() {
    const t = tm.nextMotion((this.motionTimes || []).map((m) => m.time), this.playhead || this.dayFrom);
    if (t === null) toast('No more motion on this day.');
    else this.seek(t - 5000);
  }

  onTime() {
    if (!this.current || this.pendingSeek) return;
    const t = tm.nextStamp(this.lastStamp, this.current.start + this.video.currentTime * 1000, this.continuous);
    this.continuous = !this.video.paused;
    this.lastStamp = t;
    this.playhead = t;
    this.timeline.setPlayhead(t);
    this.updateStamp(t);
    const playing = (this.motionTimes || []).filter((m) => tm.playingNow(t, m)).map((m) => m.id).join();
    if (playing !== this.playingIds) {
      this.playingIds = playing;
      this.renderMotion();
    }
  }

  updateStamp(t) {
    setText(this.stamp, `${dayLabel(dayKey(t))} · ${formatTimeSeconds(t)}`);
  }
}

customElements.define('hc-screen-recordings', RecordingsScreen);
