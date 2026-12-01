/** Activity: everything that happened, newest first, grouped by day, with a filter. TV adds a details panel. */

import { h, reconcile, setText, icon } from '../dom.js';
import { store, navigate } from '../context.js';
import { filterEvents, groupByDay, eventWords, eventTarget, newEventsLabel, activityEmpty, awayWords } from '../store.js';
import { dayLabel, formatWhen, dayKey, now } from '../format.js';
import { segmented, emptyState, skeleton, pageHeader, linkButton, button, banner } from '../components/ui.js';
import { eventRow } from '../components/event-row.js';

const FILTER_OPTIONS = [
  { value: 'all', label: 'Everything' },
  { value: 'motion', label: 'Motion' },
  { value: 'offline', label: 'Offline' },
];

class ActivityScreen extends HTMLElement {
  connectedCallback() {
    this.className = 'screen screen-activity';
    this.filter = ['all', 'motion', 'offline'].includes(this.route.query.show) ? this.route.query.show : 'all';
    this.chips = segmented({ label: 'Show', focusPrefix: 'show', value: this.filter, options: FILTER_OPTIONS, full: store.get().mode === 'phone', onSelect: (v) => {
      this.filter = v;
      navigate({ name: 'activity', query: v === 'all' ? {} : { show: v } }, { replace: true });
      this.render();
    } });
    this.newBtn = button({ label: 'New events', size: 'sm', focusKey: 'new-events', onClick: () => {
      store.set({ holdEvents: false });
      const s = store.get();
      store.set({ events: [...s.newEvents, ...s.events], newEvents: [] });
    } });
    this.newBtn.hidden = true;
    this.list = h('div', { class: 'activity-list' });
    this.detail = h('aside', { class: 'activity-detail tv-only', 'aria-live': 'polite' });
    this.todayNote = h('p', { class: 'muted today-note', hidden: true }, 'Nothing has happened today. Earlier days are below.');
    this.awayBanner = banner('warning');
    this.append(pageHeader({ title: 'Activity' }), this.awayBanner, this.chips, h('div', { class: 'new-events-slot' }, this.newBtn), this.todayNote, h('div', { class: 'activity-body' }, this.list, this.detail));
    this.list.addEventListener('focusin', (e) => {
      store.set({ holdEvents: true });
      const row = e.target.closest('.event-row');
      if (row) this.showDetail(row.dataset.eventId);
    });
    this.list.addEventListener('focusout', (e) => {
      if (!this.list.contains(e.relatedTarget)) store.set({ holdEvents: false });
    });
    this.unsub = store.subscribe(() => this.render());
    this.render();
  }

  disconnectedCallback() {
    this.unsub();
    store.set({ holdEvents: false });
  }

  routeChanged(route) {
    const show = ['all', 'motion', 'offline'].includes(route.query.show) ? route.query.show : 'all';
    if (show === this.filter) return;
    this.filter = show;
    this.chips.select(show);
    this.render();
  }

  showDetail(id) {
    const s = store.get();
    const e = s.events.find((x) => String(x.id) === String(id));
    if (!e) return;
    const words = eventWords(e, s.cameras, s.events, s.camerasLoaded);
    const target = eventTarget(e, s.cameras, s.camerasLoaded);
    const recorded = target && target.name === 'recordings';
    this.detail.replaceChildren(
      h('div', { class: 'detail-picture' }, icon(recorded ? 'play' : e.kind === 'offline' ? 'cameraOff' : 'camera')),
      h('p', { class: 'detail-title', text: `${words.sub.split(' · ')[0]} · ${words.title}` }),
      h('p', { class: 'detail-when', text: formatWhen(e.time) }),
      target ? h('p', { class: 'tv-hint' }, h('span', { class: 'key', text: 'OK' }), recorded ? 'Play recording' : 'Open this camera') : null);
  }

  render() {
    const s = store.get();
    const away = awayWords('activity');
    this.awayBanner.set(s.atHome ? '' : away.title, away.detail);
    this.newBtn.hidden = !s.newEvents.length;
    setText(this.newBtn.querySelector('.btn-label'), newEventsLabel(s.newEvents.length));
    if (!s.eventsLoaded && (s.eventsError || !s.reachable)) {
      this.list.replaceChildren(emptyState({ iconName: 'alert', text: "Couldn't load the activity", detail: 'Trying again by itself.' }));
      return;
    }
    if (!s.eventsLoaded) {
      if (!this.list.querySelector('.skeleton')) this.list.replaceChildren(...skeleton('row', 5));
      return;
    }
    const events = filterEvents(s.events, this.filter);
    this.todayNote.hidden = !events.length || dayKey(events[0].time) === dayKey(now());
    if (!events.length) {
      const { text, offerAll } = activityEmpty(s.events, this.filter);
      const action = offerAll ? linkButton({ label: 'Show everything', href: '#/activity', focusKey: 'show-all' }) : null;
      const key = `${text}|${!!action}`;
      if (this.emptyKey !== key || !this.list.querySelector('.empty')) {
        this.emptyKey = key;
        this.list.replaceChildren(emptyState({ iconName: 'bell', text, action }));
      }
      return;
    }
    this.list.querySelector('.empty')?.remove();
    this.emptyKey = null;
    for (const sk of this.list.querySelectorAll('.skeleton')) sk.remove();
    const groups = groupByDay(events);
    reconcile(this.list, groups, (g) => g.day, () => h('section', { class: 'section day-group' }, h('h2', { class: 'section-title' }), h('div', { class: 'card event-list day-rows' })), (sec, g) => {
      setText(sec.firstChild, dayLabel(g.day));
      reconcile(sec.lastChild, g.events, (e) => e.id, () => eventRow(), (row, e) => {
        row.dataset.eventId = String(e.id);
        row.update({ event: e, words: eventWords(e, s.cameras, s.events, s.camerasLoaded), target: eventTarget(e, s.cameras, s.camerasLoaded) });
      });
    });
    if (!this.detail.firstChild && events[0]) this.showDetail(events[0].id);
  }
}

customElements.define('hc-screen-activity', ActivityScreen);
