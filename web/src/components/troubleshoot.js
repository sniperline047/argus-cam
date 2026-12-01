/** The Troubleshoot sheet for an offline camera: when it was last seen, three plain steps and "Check again". */

import { h, setText } from '../dom.js';
import { store, api, app, isAdmin } from '../context.js';
import { mergeCamera, checkResultWords, checkFailedWords } from '../store.js';
import { lastSeenLong } from '../format.js';
import { button, setBusy, isBusy } from './ui.js';
import { openDialog, toast } from './feedback.js';

const STEPS = [
  'Check the camera has power: its light should be on.',
  'Check the Wi-Fi router is on. If other cameras are also offline, restart the router.',
  'If the camera was moved, bring it closer to the router.',
];

/** Opens the sheet (a bottom sheet on the phone, a dialog elsewhere) for one camera. */
export function openTroubleshoot(id) {
  const cam = store.get().cameras.find((c) => c.id === id);
  if (!cam) return Promise.resolve(null);
  let unsub = null;
  let wasAway = false;
  return openDialog({
    labelledBy: 'trouble-title',
    sheet: store.get().mode === 'phone',
    wide: true,
    onClose: () => unsub && unsub(),
    build(close) {
      const title = h('h2', { class: 'dialog-title', id: 'trouble-title', text: `${cam.name} is offline` });
      const meta = h('p', { class: 'trouble-meta', text: lastSeenLong(cam.lastSeen) });
      meta.hidden = !cam.lastSeen;
      const steps = h('ol', { class: 'trouble-steps' }, ...STEPS.map((t, i) => h('li', { class: 'trouble-step' }, h('span', { class: 'trouble-num', 'aria-hidden': 'true', text: String(i + 1) }), h('span', { text: t }))));
      const address = isAdmin() && cam.address ? h('p', { class: 'trouble-details', text: `Address ${cam.address}` }) : null;
      const result = h('p', { class: 'trouble-result', role: 'status' });
      const backOnline = (c) => {
        close(true);
        toast(`${c.name} is back online`);
      };
      const check = button({ label: 'Check again', kind: 'primary', focusKey: 'check-again', onClick: async () => {
        if (isBusy(check)) return;
        setBusy(check, true);
        setText(check.querySelector('.btn-label'), 'Checking');
        try {
          const fresh = await api.check(id);
          const s = store.get();
          store.set({ cameras: mergeCamera(s.cameras, fresh) });
          if (fresh && fresh.state !== 'offline' && fresh.state !== 'away') backOnline(fresh);
          else setText(result, checkResultWords(fresh || { state: 'offline' }));
        } catch (e) {
          if (e.kind !== 'busy') {
            app.failed(e);
            setText(result, checkFailedWords(e));
          }
        } finally {
          setBusy(check, false);
          setText(check.querySelector('.btn-label'), 'Check again');
        }
      } });
      const closeBtn = button({ label: 'Close', kind: 'secondary', focusKey: 'close', onClick: () => close(null) });
      unsub = store.subscribe((s) => {
        const c = s.cameras.find((x) => x.id === id);
        if (!c && s.camerasLoaded) {
          close(null);
          toast(`${cam.name} was removed`);
          return;
        }
        if (!c || isBusy(check)) return;
        if (c.state === 'live') {
          backOnline(c);
          return;
        }
        const away = c.state === 'away';
        check.hidden = away;
        if (away) setText(result, checkResultWords(c));
        else if (wasAway) setText(result, '');
        wasAway = away;
      });
      return {
        nodes: [title, meta, steps, address, h('div', { class: 'dialog-actions' }, check, closeBtn), result],
        focus: check,
      };
    },
  });
}
