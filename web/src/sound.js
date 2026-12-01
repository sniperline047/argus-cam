/**
 * Sound for live pictures. The engine sends the cameras' sound as FLAC in MP4, so sound works only where the browser's
 * MediaSource accepts that, and only for a stream that actually carries an audio track once it starts.
 */

/** Whether this browser can play the cameras' sound at all (FLAC in MP4 through MediaSource). */
export function soundSupported(g = globalThis) {
  for (const MS of [g.ManagedMediaSource, g.MediaSource]) {
    try {
      if (MS && typeof MS.isTypeSupported === 'function' && MS.isTypeSupported('audio/mp4; codecs="flac"')) return true;
    } catch {
      return false;
    }
  }
  return false;
}

/** Whether a started stream has sound, from the codec list the engine answered with (for example "avc1.640029,flac"). */
export function streamHasSound(codecs) {
  return typeof codecs === 'string' && codecs.split(',').some((c) => /^(flac|mp4a|opus)/i.test(c.trim()));
}

/** Whether to show the Sound control for a player: the browser can play it and the stream has a sound track. */
export function showSoundControl(supported, codecs) {
  return !!supported && streamHasSound(codecs);
}
