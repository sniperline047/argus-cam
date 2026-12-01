/** Settings home (admin and the viewer's reduced version) and the System screen. */

import { h, icon } from '../dom.js';
import { store, isAdmin } from '../context.js';
import { alertsSummary, storageSummary, senderName, awayWords, ABOUT, MAKER, copyrightLine } from '../store.js';
import { devicesSummary } from '../device-words.js';
import { camerasSummary } from '../camera-words.js';
import { roleName, formatUptime, formatBytes } from '../format.js';
import { navRow, pageHeader, section, valueRow, skeleton } from '../components/ui.js';

/** How Argus itself is doing, in family words: [kind, text]. */
export function systemLine(s) {
  if (!s.reachable) return ['warning', "Can't connect"];
  if (!s.atHome) return ['warning', 'Away from home'];
  return ['ok', 'Working normally'];
}

/** "Pixel 7 · Admin" for the This device row; the machine running Argus is "Hub". */
export function deviceWords(me) {
  if (!me) return '';
  const name = me.local ? 'Hub' : me.device || 'This device';
  return `${name} · ${roleName(me.role)}`;
}

/** The About card: the logo, what Argus is, and where its name comes from. */
function aboutSection() {
  const words = h('div', { class: 'about-words' },
    h('p', { class: 'about-name', text: ABOUT.name }),
    h('p', { class: 'about-text', text: ABOUT.what }),
    h('p', { class: 'about-text', text: ABOUT.why }));
  return section('About', h('div', { class: 'about' }, h('img', { class: 'about-mark', src: '/icons/icon.svg', alt: '', width: 48, height: 48 }), words));
}

/** The footer under Settings: who made it, and the copyright line. */
function madeBy() {
  const made = h('p', { class: 'made-by', 'aria-label': `Made with love by ${MAKER}` },
    h('span', { 'aria-hidden': 'true', text: 'Made with' }),
    icon('heart', 'pixel-heart'),
    h('span', { 'aria-hidden': 'true', text: `by ${MAKER}` }));
  return h('footer', { class: 'app-footer' }, made, h('p', { text: copyrightLine(new Date().getFullYear()) }));
}

class SettingsScreen extends HTMLElement {
  connectedCallback() {
    this.className = 'screen screen-settings';
    this.unsub = store.subscribe(() => this.render());
    this.render();
  }

  disconnectedCallback() {
    this.unsub();
  }

  build(admin) {
    this.builtAdmin = admin;
    this.replaceChildren();
    this.device = valueRow({ label: 'This device' });
    if (!admin) {
      this.server = valueRow({ label: 'Argus' });
      const sec = section('', this.device, this.server);
      sec.setNote('Ask the owner to change settings.');
      this.append(pageHeader({ title: 'Settings' }), sec, aboutSection(), madeBy());
      return;
    }
    this.rows = {
      devices: navRow({ label: 'Devices', href: '#/settings/devices', focusKey: 'set-devices' }),
      alerts: navRow({ label: 'Alerts', href: '#/settings/alerts', focusKey: 'set-alerts' }),
      storage: navRow({ label: 'Recording', href: '#/settings/storage', focusKey: 'set-storage' }),
      cameras: navRow({ label: 'Cameras', href: '#/settings/cameras', focusKey: 'set-cameras' }),
      server: navRow({ label: 'System', href: '#/settings/server', focusKey: 'set-server' }),
    };
    this.append(pageHeader({ title: 'Settings' }), section('', this.device), section('', ...Object.values(this.rows)), aboutSection(), madeBy());
  }

  render() {
    const s = store.get();
    if (!s.me) return;
    const admin = isAdmin();
    if (this.builtAdmin !== admin) this.build(admin);
    const [kind, line] = systemLine(s);
    this.device.setValue(deviceWords(s.me));
    if (!admin) {
      this.server.setValue(line);
      return;
    }
    const devices = devicesSummary(s.devices);
    this.rows.devices.setSub(devices.text, devices.warn);
    this.rows.alerts.setSub(alertsSummary(s.settings, s.cameras));
    this.rows.storage.setSub(storageSummary(s.settings, s.cameras, s.recStatus));
    this.rows.cameras.setSub(s.camerasLoaded ? camerasSummary(s.cameras) : '');
    this.rows.server.setSub(line, kind !== 'ok');
  }
}

customElements.define('hc-screen-settings', SettingsScreen);

class ServerScreen extends HTMLElement {
  connectedCallback() {
    this.className = 'screen screen-server';
    this.status = valueRow({ label: 'Status' });
    this.version = valueRow({ label: 'Version' });
    this.uptime = valueRow({ label: 'Running for' });
    this.space = valueRow({ label: 'Free space' });
    this.alerts = valueRow({ label: 'Alerts go to' });
    this.remote = valueRow({ label: 'Access away from home' });
    this.log = valueRow({ label: 'Log file' });
    this.card = section('', this.status, this.version, this.uptime, this.space, this.alerts, this.remote, this.log);
    this.loading = h('div', {}, ...skeleton('row', 4));
    this.append(pageHeader({ title: 'System', backHref: '#/settings', backLabel: 'Back to settings' }), this.loading, this.card);
    this.unsub = store.subscribe(() => this.render());
    this.render();
  }

  disconnectedCallback() {
    this.unsub();
  }

  render() {
    const s = store.get();
    const sys = s.system;
    this.card.hidden = !sys;
    this.loading.hidden = !!sys;
    if (!sys) return;
    const [kind, line] = systemLine(s);
    this.status.setValue(line);
    this.card.setNote(kind === 'warning' && s.reachable && !s.atHome ? awayWords('system').detail : '');
    this.version.setValue(sys.version || '');
    this.uptime.setValue(formatUptime(sys.uptimeSeconds));
    this.space.setValue(sys.stateFreeBytes ? formatBytes(sys.stateFreeBytes) : 'Unknown');
    this.alerts.setValue(senderName(sys.alertSender));
    this.remote.setValue(sys.remoteAccess ? 'On' : 'Off');
    this.log.hidden = !sys.logFile;
    this.log.setValue(sys.logFile ? String(sys.logFile).split(/[\\/]/).pop() : '');
  }
}

customElements.define('hc-screen-server', ServerScreen);
