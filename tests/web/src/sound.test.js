import test from 'node:test';
import assert from 'node:assert/strict';
import { soundSupported, streamHasSound, showSoundControl } from '../../../web/src/sound.js';

const ms = (flac) => ({ isTypeSupported: (t) => flac && t === 'audio/mp4; codecs="flac"' });

test('sound needs a MediaSource that accepts FLAC in MP4', () => {
  assert.equal(soundSupported({}), false, 'no MediaSource at all');
  assert.equal(soundSupported({ MediaSource: ms(false) }), false);
  assert.equal(soundSupported({ MediaSource: ms(true) }), true);
  assert.equal(soundSupported({ ManagedMediaSource: ms(true) }), true, 'iPhone and iPad Safari 17.1 and later');
  assert.equal(soundSupported({ MediaSource: { isTypeSupported() { throw new Error('x'); } } }), false);
  assert.equal(typeof soundSupported(), 'boolean', 'Node has no MediaSource');
  assert.equal(soundSupported(), false);
});

test('a stream has sound only when the engine answered with an audio codec', () => {
  assert.equal(streamHasSound('avc1.640029,flac'), true);
  assert.equal(streamHasSound('avc1.640029'), false);
  assert.equal(streamHasSound(''), false);
  assert.equal(streamHasSound(undefined), false);
  assert.equal(showSoundControl(true, 'avc1.640029,flac'), true);
  assert.equal(showSoundControl(false, 'avc1.640029,flac'), false);
  assert.equal(showSoundControl(true, 'avc1.640029'), false);
});
