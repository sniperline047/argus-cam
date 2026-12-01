/**
 * `hc-timeline`: the day timeline. Shows recorded stretches, motion marks (merged when close), offline stretches and
 * the playhead with its time bubble. Left/Right move one minute (faster when held); Up/Down leave it. Fires
 * "hc-seek" with {time} when the user settles on a time.
 */

import { h, setText, setAttr } from '../dom.js';
import { formatTime } from '../format.js';
import * as tm from '../timeline-math.js';

const SETTLE_MS = 450;

class Timeline extends HTMLElement {
  constructor() {
    super();
    this.d = { dayFrom: 0, dayTo: 0, segments: [], motion: [], offline: [], playhead: 0 };
    this.zoom = 'near';
    this.repeats = 0;
  }

  connectedCallback() {
    if (this.built) return;
    this.built = true;
    this.layer = h('div', { class: 'tl-layer', 'aria-hidden': 'true' });
    this.marks = h('div', { class: 'tl-marks', 'aria-hidden': 'true' });
    this.head = h('span', { class: 'tl-head', 'aria-hidden': 'true' });
    this.bubble = h('span', { class: 'tl-bubble', 'aria-hidden': 'true' });
    this.track = h('div', { class: 'tl-track', role: 'slider', tabindex: '0', 'aria-label': 'Time of day', dataset: { arrows: 'own', focusKey: 'timeline' } },
      this.layer, this.marks, this.head, this.bubble);
    this.labels = h('div', { class: 'tl-labels', 'aria-hidden': 'true' });
    this.zoomBtn = h('button', { type: 'button', class: 'btn btn-secondary tl-zoom', dataset: { focusKey: 'timeline-zoom' } });
    this.zoomBtn.addEventListener('click', () => this.setZoom(this.zoom === 'day' ? this.baseZoom || 'near' : 'day'));
    this.legend = h('div', { class: 'tl-legend' },
      h('span', { class: 'tl-key' }, h('span', { class: 'tl-swatch tl-swatch-rec', 'aria-hidden': 'true' }), 'Recorded'),
      h('span', { class: 'tl-key' }, h('span', { class: 'tl-swatch tl-swatch-motion', 'aria-hidden': 'true' }), 'Motion'),
      h('span', { class: 'tl-key' }, h('span', { class: 'tl-swatch tl-swatch-off', 'aria-hidden': 'true' }), 'Camera was offline'),
      h('span', { class: 'tl-key' }, h('span', { class: 'tl-swatch tl-swatch-none', 'aria-hidden': 'true' }), 'Not recorded'));
    this.append(this.track, this.labels, h('div', { class: 'tl-foot' }, this.legend, this.zoomBtn));

    this.track.addEventListener('keydown', (e) => this.onKey(e));
    this.track.addEventListener('focus', () => this.scrollIntoView({ block: 'nearest', inline: 'nearest' }));
    this.track.addEventListener('keyup', () => { this.repeats = 0; });
    this.track.addEventListener('pointerdown', (e) => this.onPointer(e));
    this.ro = new ResizeObserver(() => this.render());
    this.ro.observe(this.track);
    this.render();
  }

  disconnectedCallback() {
    if (this.ro) this.ro.disconnect();
    this.ro = null;
    this.built = false;
    this.replaceChildren();
  }

  /** Sets {dayFrom, dayTo, segments:[{start,end}], motion:[ms], offline:[{start,end}], playhead} in ms. */
  set(d) {
    const newDay = d.dayFrom !== undefined && (d.dayFrom !== this.d.dayFrom || d.segments !== this.d.segments);
    this.d = { ...this.d, ...d };
    if (newDay) {
      this.baseZoom = tm.defaultZoom(this.d.segments || []);
      if (d.dayFrom !== this.shownDay) this.zoom = this.baseZoom;
      this.shownDay = d.dayFrom;
      this.anchor = null;
    }
    if (this.built) this.render();
  }

  /** Moves the playhead without firing a seek, for example while a video plays. Only the head moves unless the window does. */
  setPlayhead(t) {
    if (this.dragging || this.settleTimer) return;
    this.d.playhead = t;
    if (!this.built) return;
    const win = this.window();
    if (this.drawn && win.from === this.drawn.from && win.to === this.drawn.to && this.track.clientWidth === this.drawn.width) this.renderHead(win, this.drawn.width);
    else this.render();
  }

  renderHead(win, width) {
    const d = this.d;
    const x = tm.timeToFraction(d.playhead, win) * width;
    this.head.style.left = `${x}px`;
    const text = formatTime(d.playhead);
    if (this.bubble.textContent !== text) {
      setText(this.bubble, text);
      this.bubbleWidth = this.bubble.offsetWidth || 70;
    }
    this.bubble.style.left = `${tm.clampBubble(x, this.bubbleWidth || 70, width)}px`;
    setAttr(this.track, 'aria-valuenow', String(Math.round(d.playhead / 1000)));
    setAttr(this.track, 'aria-valuetext', text);
  }

  setZoom(z) {
    this.zoom = z;
    this.anchor = null;
    this.render();
  }

  /** The shown window. The six-hour window stays put while the playhead is well inside it, so playback only moves the head. */
  window() {
    const d = this.d;
    if (this.zoom === 'near' && Number.isFinite(this.anchor)) {
      const w = tm.nearWindow(this.anchor, d.dayFrom, d.dayTo);
      const margin = (w.to - w.from) * 0.1;
      const atEdge = (w.from > d.dayFrom && d.playhead < w.from + margin) || (w.to < d.dayTo && d.playhead > w.to - margin);
      if (d.playhead >= w.from && d.playhead <= w.to && !atEdge) return w;
    }
    this.anchor = d.playhead;
    return tm.zoomWindow(this.zoom, d.playhead, d.dayFrom, d.dayTo, d.segments || []);
  }

  onKey(e) {
    if (e.key !== 'ArrowLeft' && e.key !== 'ArrowRight') return;
    e.preventDefault();
    e.stopPropagation();
    this.repeats = e.repeat ? this.repeats + 1 : 0;
    this.moveTo(tm.stepTime(this.d.playhead, e.key === 'ArrowLeft' ? -1 : 1, this.repeats, this.d.dayFrom, this.d.dayTo));
  }

  moveTo(t) {
    this.d.playhead = t;
    this.render();
    clearTimeout(this.settleTimer);
    this.settleTimer = setTimeout(() => {
      this.settleTimer = 0;
      this.dispatchEvent(new CustomEvent('hc-seek', { detail: { time: this.d.playhead }, bubbles: true }));
    }, SETTLE_MS);
  }

  onPointer(e) {
    const r = this.track.getBoundingClientRect();
    const win = this.window();
    const at = (x) => tm.fractionToTime((x - r.left) / r.width, win);
    this.dragging = true;
    this.track.setPointerCapture(e.pointerId);
    this.moveTo(at(e.clientX));
    const move = (ev) => this.moveTo(at(ev.clientX));
    const up = () => {
      this.dragging = false;
      this.track.removeEventListener('pointermove', move);
      this.track.removeEventListener('pointerup', up);
      this.track.removeEventListener('pointercancel', up);
    };
    this.track.addEventListener('pointermove', move);
    this.track.addEventListener('pointerup', up);
    this.track.addEventListener('pointercancel', up);
  }

  render() {
    if (!this.built) return;
    const d = this.d;
    if (!(d.dayTo > d.dayFrom)) return;
    const win = this.window();
    const width = this.track.clientWidth || 1;

    const nodes = [];
    for (const s of tm.stretches(d.segments, win)) nodes.push(span('tl-rec', s));
    for (const s of tm.stretches(d.offline.map((o) => ({ start: o.start, end: o.end ?? Math.min(Date.now(), d.dayTo) })), win)) nodes.push(span('tl-off', s));
    this.layer.replaceChildren(...nodes);

    const marks = tm.mergeMarks(d.motion, win, width).map((m) => {
      const el = h('span', { class: m.count > 1 ? 'tl-mark tl-mark-many' : 'tl-mark' }, m.count > 1 ? String(m.count) : '');
      el.style.left = `${m.x}px`;
      return el;
    });
    this.marks.replaceChildren(...marks);

    this.drawn = { from: win.from, to: win.to, width };
    setText(this.bubble, formatTime(d.playhead));
    this.bubbleWidth = this.bubble.offsetWidth || 70;
    this.renderHead(win, width);
    setAttr(this.track, 'aria-valuemin', String(Math.round(d.dayFrom / 1000)));
    setAttr(this.track, 'aria-valuemax', String(Math.round(d.dayTo / 1000)));

    const whole = this.zoom === 'day';
    const step = whole ? 6 : width < 500 ? 2 : 1;
    const winSpan = win.to - win.from;
    const marksAt = winSpan < 2 * 3600000
      ? [{ fraction: 0, time: win.from }, { fraction: 0.5, time: win.from + winSpan / 2 }, { fraction: 1, time: win.to }]
      : tm.hourTicks(win, step);
    const ticks = marksAt.map((t) => {
      if (t.hour === undefined) {
        const el = h('span', { class: 'tl-label', text: formatTime(t.time) });
        el.style.left = `${t.fraction * 100}%`;
        if (t.fraction <= 0.001) el.classList.add('tl-label-start');
        if (t.fraction >= 0.999) el.classList.add('tl-label-end');
        return el;
      }
      const el = h('span', { class: 'tl-label', text: tm.hourLabel(t.hour) });
      el.style.left = `${t.fraction * 100}%`;
      if (t.fraction <= 0.001) el.classList.add('tl-label-start');
      if (t.fraction >= 0.999) el.classList.add('tl-label-end');
      return el;
    });
    this.labels.replaceChildren(...ticks);
    setText(this.zoomBtn, whole ? (this.baseZoom === 'fit' ? 'Show the recorded part' : 'Show 6 hours') : 'Show whole day');
  }
}

function span(cls, s) {
  const el = h('span', { class: cls });
  el.style.left = `${s.left * 100}%`;
  el.style.width = `${s.width * 100}%`;
  return el;
}

if (!customElements.get('hc-timeline')) customElements.define('hc-timeline', Timeline);
