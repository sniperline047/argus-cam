/**
 * The live picture: `hc-player`, built on the video engine's VideoRTC base class in MSE mode, and a pool that keeps
 * players alive while the user moves between screens. Loaded only after the device is known to be allowed to watch.
 */

import { VideoRTC } from '/rtc/video-rtc.js';
import { streamUrl } from '../api.js';
import { createPool } from '../pool.js';
import { soundSupported, streamHasSound } from '../sound.js';
import { meansNoPicture, markNoPicture, emptyTooLong, DECODE_TRIES } from '../picture.js';

const PARK_MS = 90000;
const STUCK_MS = 4000;
const START_MS = 8000;

/**
 * A live picture with a status: "connecting", "live", "reconnecting" or "idle". Fires "hc-status" on change. Once
 * `noPicture` is set this device cannot play the stream: the player has stopped and does not connect again.
 */
class HcPlayer extends VideoRTC {
  constructor() {
    super();
    this.mode = 'mse';
    this.media = soundSupported() ? 'video,audio' : 'video';
    this.visibilityCheck = false;
    this.onVisibility = () => {
      if (document.hidden) this.disconnectedCallback();
      else if (this.isConnected) this.connectedCallback();
    };
    this.status = 'connecting';
    this.everLive = false;
    this.lastTime = -1;
    this.stuckSince = 0;
    this.still = null;
    this.noPicture = false;
    this.hadPicture = false;
    this.emptySince = 0;
    this.decodeFailures = 0;
  }

  oninit() {
    super.oninit();
    this.video.controls = false;
    this.video.muted = true;
    this.video.setAttribute('aria-hidden', 'true');
    this.video.setAttribute('tabindex', '-1');
    this.video.className = 'player-video';
    this.video.addEventListener('playing', () => this.setStatus('live'));
    this.video.addEventListener('error', () => this.onVideoError());
    this.still = document.createElement('canvas');
    this.still.className = 'player-still';
    this.still.hidden = true;
    this.still.setAttribute('aria-hidden', 'true');
    this.append(this.still);
    this.watch = setInterval(() => this.check(), 1000);
    document.addEventListener('visibilitychange', this.onVisibility);
  }

  check() {
    if (!this.video || document.hidden) return;
    if ((this.status === 'connecting' || this.status === 'reconnecting') && this.ws && this.connectTS && Date.now() - this.connectTS > START_MS) {
      this.restart();
      return;
    }
    const t = this.video.currentTime;
    if (this.status === 'live' && this.watchPicture(t)) return;
    if (this.status === 'live') {
      if (t === this.lastTime) {
        if (!this.stuckSince) this.stuckSince = Date.now();
        else if (Date.now() - this.stuckSince > STUCK_MS) this.setStatus('reconnecting');
      } else {
        this.stuckSince = 0;
      }
    } else if (this.status === 'reconnecting' && t !== this.lastTime && this.lastTime >= 0 && !this.video.paused && this.video.readyState >= 3) {
      this.setStatus('live');
    }
    this.lastTime = t;
  }

  /** Notes whether the playing picture has a size; true when it stayed empty too long and the player gave up. */
  watchPicture(t) {
    if (this.video.videoWidth) {
      this.hadPicture = true;
      this.emptySince = 0;
      return false;
    }
    if (this.hadPicture || t === this.lastTime) return false;
    if (!this.emptySince) this.emptySince = Date.now();
    if (!emptyTooLong(this.emptySince, Date.now())) return false;
    this.giveUp();
    return true;
  }

  onVideoError() {
    const code = this.video && this.video.error ? this.video.error.code : 0;
    if (this.hadPicture || (code !== 3 && code !== 4)) return;
    this.decodeFailures += 1;
    if (this.decodeFailures >= DECODE_TRIES) queueMicrotask(() => this.giveUp());
  }

  /** Stops for good: this device cannot play this stream's picture. */
  giveUp() {
    if (this.noPicture) return;
    this.noPicture = true;
    markNoPicture(this.dataset.stream);
    this.ondisconnect();
    this.dispatchEvent(new CustomEvent('hc-status', { detail: this.status }));
  }

  onopen() {
    const modes = super.onopen();
    this.onmessage = { picture: (msg) => meansNoPicture(msg) && queueMicrotask(() => this.giveUp()), ...this.onmessage };
    return modes;
  }

  onconnect() {
    if (this.noPicture) return false;
    const started = super.onconnect();
    if (started && this.status === 'idle') this.setStatus(this.everLive ? 'reconnecting' : 'connecting');
    return started;
  }

  onclose() {
    const again = super.onclose();
    if (again) this.setStatus(this.everLive ? 'reconnecting' : 'connecting');
    return again;
  }

  ondisconnect() {
    clearTimeout(this.reconnectTID);
    this.reconnectTID = 0;
    this.wsState = WebSocket.CLOSED;
    if (this.ws) {
      this.ws.close();
      this.ws = null;
    }
    this.pcState = WebSocket.CLOSED;
    if (this.pc) {
      this.pc.close();
      this.pc = null;
    }
    if (this.video) {
      this.video.removeAttribute('src');
      this.video.srcObject = null;
      this.video.load();
    }
    this.setStatus('idle');
  }

  keepStill() {
    const v = this.video;
    if (!v || !this.still || !v.videoWidth) return;
    try {
      this.still.width = v.videoWidth;
      this.still.height = v.videoHeight;
      this.still.getContext('2d').drawImage(v, 0, 0);
      this.still.hidden = false;
    } catch {
      this.still.hidden = true;
    }
  }

  setStatus(s) {
    if (s === 'reconnecting' && this.status === 'live') this.keepStill();
    if (s === 'live') {
      this.everLive = true;
      this.stuckSince = 0;
      if (this.still) this.still.hidden = true;
    }
    if (this.status === s) return;
    if (s === 'live') document.dispatchEvent(new Event('hc-picture-live'));
    this.status = s;
    this.dataset.status = s;
    this.dispatchEvent(new CustomEvent('hc-status', { detail: s }));
  }

  /** Whether the running stream carries sound (the engine answered with an audio codec). */
  get hasSound() {
    return streamHasSound(this.mseCodecs);
  }

  /** Turns the sound on or off; resolves false when the browser refused to play it. The picture never stops for it. */
  setSound(on) {
    if (!this.video || this.video.muted === !on) return Promise.resolve(true);
    this.video.muted = !on;
    if (!on) return Promise.resolve(true);
    return this.video.play().then(() => true, () => {
      this.video.muted = true;
      return false;
    });
  }

  /** Starts the stream again now, for example after the camera refused it while another stream was open. */
  restart() {
    if (this.status === 'live' || this.noPicture) return;
    clearTimeout(this.reconnectTID);
    this.reconnectTID = 0;
    const again = this.everLive ? 'reconnecting' : 'connecting';
    this.ondisconnect();
    this.connectTS = 0;
    this.setStatus(again);
    this.onconnect();
  }

  dispose() {
    clearInterval(this.watch);
    document.removeEventListener('visibilitychange', this.onVisibility);
    clearTimeout(this.disconnectTID);
    clearTimeout(this.reconnectTID);
    this.disconnectTID = 0;
    this.reconnectTID = 0;
    this.ondisconnect();
    this.remove();
  }
}

if (!customElements.get('hc-player')) customElements.define('hc-player', HcPlayer);

/**
 * Keeps one player per stream; players off screen are parked in a hidden element (three at most) and freed after
 * 90 seconds.
 */
export function createPlayerPool(park) {
  return createPool({
    create(stream) {
      const p = document.createElement('hc-player');
      p.dataset.stream = stream;
      p.src = streamUrl(stream);
      return p;
    },
    park(p) {
      if (!p.isConnected) park.append(p);
    },
    onScreen: (p) => p.isConnected && !park.contains(p),
    free: (p) => p.dispose(),
    later: (fn, ms) => setTimeout(fn, ms),
    cancel: (id) => clearTimeout(id),
    defer: (fn) => queueMicrotask(fn),
  });
}
