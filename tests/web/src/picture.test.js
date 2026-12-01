import test from 'node:test';
import assert from 'node:assert/strict';
import { answerHasPicture, meansNoPicture, emptyTooLong, markNoPicture, hasNoPicture, forgetPictures, pictureChoice, EMPTY_MS, SMALLER_LINE } from '../../../web/src/picture.js';

const cam = { id: 'cam1', sd: 'cam1_sd', hd: 'cam1_hd' };

test('an answer from the engine has a picture only when it names a video format', () => {
  assert.equal(answerHasPicture('video/mp4; codecs="avc1.640029,flac"'), true);
  assert.equal(answerHasPicture('video/mp4; codecs="hvc1.1.6.L153.B0"'), true);
  assert.equal(answerHasPicture('video/mp4; codecs="flac,hev1.1.6.L93.B0"'), true);
  assert.equal(answerHasPicture('avc1.640029'), true);
  assert.equal(answerHasPicture('video/mp4; codecs="flac"'), false, 'sound only: the picture would stay empty');
  assert.equal(answerHasPicture('video/mp4; codecs="mp4a.40.2,opus"'), false);
  assert.equal(answerHasPicture('video/mp4; codecs=""'), false);
  assert.equal(answerHasPicture(''), false);
  assert.equal(answerHasPicture(undefined), false);
});

test('sound only, or a refusal over formats, means this device cannot show the picture; other trouble does not', () => {
  assert.equal(meansNoPicture({ type: 'mse', value: 'video/mp4; codecs="flac"' }), true);
  assert.equal(meansNoPicture({ type: 'mse', value: 'video/mp4; codecs="avc1.640029,flac"' }), false);
  assert.equal(meansNoPicture({ type: 'error', value: 'mse: streams: codecs not matched: video:H265 => video:H264' }), true);
  assert.equal(meansNoPicture({ type: 'error', value: 'mse: stream not found' }), false, 'a camera that cannot be reached is not a format problem');
  assert.equal(meansNoPicture({ type: 'error', value: 'webrtc: streams: codecs not matched' }), false);
  assert.equal(meansNoPicture({ type: 'mse' }), false);
  assert.equal(meansNoPicture(null), false);
});

test('a playing picture with no size counts as empty only after a while', () => {
  assert.equal(emptyTooLong(0, 99999), false, 'not started counting');
  assert.equal(emptyTooLong(1000, 1000 + EMPTY_MS), false);
  assert.equal(emptyTooLong(1000, 1001 + EMPTY_MS), true);
});

test('the smaller picture stands in for a sharp one this device cannot play', (t) => {
  t.after(forgetPictures);
  forgetPictures();
  assert.deepEqual(pictureChoice(cam, false), { stream: 'cam1_sd', sharp: false, sharpFails: false, fell: false });
  assert.deepEqual(pictureChoice(cam, true), { stream: 'cam1_hd', sharp: true, sharpFails: false, fell: false });

  markNoPicture('cam1_hd');
  assert.equal(hasNoPicture('cam1_hd'), true);
  assert.equal(hasNoPicture('cam2_hd'), false, 'learned per camera: another camera may send a format this device plays');
  assert.deepEqual(pictureChoice(cam, true), { stream: 'cam1_sd', sharp: false, sharpFails: true, fell: true });
  assert.deepEqual(pictureChoice(cam, false), { stream: 'cam1_sd', sharp: false, sharpFails: true, fell: true });

  markNoPicture('cam1_sd');
  assert.equal(pictureChoice(cam, true).fell, false, 'nothing is standing in when the smaller picture cannot play either');
  assert.equal(pictureChoice(cam, true).stream, 'cam1_sd');

  markNoPicture('');
  markNoPicture(undefined);
  assert.equal(hasNoPicture(''), false);
  assert.equal(hasNoPicture(undefined), false);
  forgetPictures();
  assert.equal(hasNoPicture('cam1_hd'), false);
});

test('the line is plain words', () => {
  assert.doesNotMatch(SMALLER_LINE, /H\.?26[45]|codec|HEVC|stream|SD|HD/);
});
