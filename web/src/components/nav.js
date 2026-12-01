/** `hc-nav`: the phone's bottom bar or the side rail (tablet, laptop and TV). The waiting badge, and on the TV the words under it, are for admins only. */

import { h, icon, setText, setAttr } from '../dom.js';
import { railTabs } from '../router.js';

const TABS = {
  live: { label: 'Live', icon: 'camera', href: '#/live' },
  activity: { label: 'Activity', icon: 'bell', href: '#/activity' },
  recordings: { label: 'Recordings', icon: 'clock', href: '#/recordings' },
  settings: { label: 'Settings', icon: 'sliders', href: '#/settings' },
};

class Nav extends HTMLElement {
  connectedCallback() {
    if (this.built) return;
    this.built = true;
    this.nav = h('nav', { class: 'nav', 'aria-label': 'Sections' });
    this.logo = h('span', { class: 'nav-logo' }, h('img', { class: 'brand-mark', src: '/icons/icon.svg', alt: 'Argus', width: 32, height: 32 }), h('span', { class: 'nav-brand', 'aria-hidden': 'true', text: 'Argus' }));
    this.links = {};
    for (const [key, t] of Object.entries(TABS)) {
      const badge = h('span', { class: 'nav-badge nav-badge-empty', 'aria-hidden': 'true' });
      const note = h('span', { class: 'nav-note', 'aria-hidden': 'true', hidden: true });
      const a = h('a', { href: t.href, class: `nav-link nav-${key}`, dataset: { focusKey: `nav-${key}`, tab: key } }, h('span', { class: 'nav-icon' }, icon(t.icon), badge), h('span', { class: 'nav-label', text: t.label }), note);
      a.badge = badge;
      a.note = note;
      this.links[key] = a;
    }
    this.nav.append(this.logo, ...Object.values(this.links));
    this.append(this.nav);
  }

  /** Updates the active tab, the visible tabs for the role and layout, and the waiting badge. */
  update({ role, mode, tab, waiting }) {
    if (!this.built) this.connectedCallback();
    const shown = railTabs(role, mode);
    this.hidden = shown.length === 0;
    for (const [key, a] of Object.entries(this.links)) {
      a.hidden = !shown.includes(key);
      setAttr(a, 'aria-current', key === tab ? 'page' : null);
    }
    const s = this.links.settings;
    s.badge.classList.toggle('nav-badge-empty', !waiting);
    setText(s.badge, waiting ? String(waiting) : '');
    setText(s.note, waiting ? `${waiting} waiting` : '');
    s.note.hidden = !waiting;
    setAttr(s.badge, 'aria-hidden', 'true');
    setAttr(s, 'aria-label', waiting ? `Settings, ${waiting} waiting for approval` : null);
  }
}

if (!customElements.get('hc-nav')) customElements.define('hc-nav', Nav);
