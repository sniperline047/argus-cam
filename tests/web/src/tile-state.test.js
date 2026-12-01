import test from 'node:test';
import assert from 'node:assert/strict';
import { tileView, tileWords, isAway } from '../../../web/src/tile-state.js';

test('Live only with an attached player showing frames', () => {
  assert.equal(tileView({ state: 'live', attached: true, playerStatus: 'live', frames: true }), 'live');
  assert.equal(tileView({ state: 'live', attached: false, playerStatus: 'live', frames: true }), 'connecting', 'a player parked elsewhere is not this tile\'s picture');
  assert.equal(tileView({ state: 'live', attached: true, playerStatus: 'live', frames: false }), 'connecting', 'no frames yet');
  assert.equal(tileView({ state: 'live', attached: true, playerStatus: 'reconnecting', frames: false }), 'reconnecting');
  assert.equal(tileView({ state: 'live' }), 'connecting');
});

test('only Live and Offline: a playing picture says Live; starting shows no word', () => {
  assert.equal(tileView({ state: 'starting', attached: true, playerStatus: 'live', frames: true }), 'live');
  assert.equal(tileView({ state: 'starting' }), 'starting');
  assert.equal(tileWords('starting').word, '');
  for (const v of ['offline', 'away', 'live', 'reconnecting', 'connecting', 'starting']) {
    assert.doesNotMatch(`${tileWords(v).word} ${tileWords(v).overlay || ''}`, /can't check|can't be checked|status unknown|camera server/i, v);
  }
  assert.equal(tileWords('away').overlay, 'No picture right now');
});

test('offline and away win over the player', () => {
  assert.equal(tileView({ state: 'offline', attached: true, playerStatus: 'live', frames: true }), 'offline');
  assert.equal(tileView({ state: 'live', atHome: false, attached: true, playerStatus: 'live', frames: true }), 'away');
});

test('only an offline camera uses the attention colour on its tile', () => {
  assert.equal(tileWords('offline').kind, 'warning');
  assert.equal(tileWords('live').kind, 'ok');
  for (const v of ['away', 'connecting', 'reconnecting', 'starting']) assert.equal(tileWords(v).kind, 'muted', v);
});

test('away from home no tile says Live, Offline or that it is connecting, whatever was last known', () => {
  for (const state of ['live', 'offline', 'starting', 'away']) {
    for (const playerStatus of ['live', 'connecting', 'reconnecting', 'idle']) {
      assert.equal(tileView({ state, atHome: false, attached: true, playerStatus, frames: true }), 'away', `${state}/${playerStatus}`);
    }
  }
  assert.equal(tileView({ state: 'away', atHome: true, attached: true, playerStatus: 'live', frames: true }), 'away', 'the server saying away is enough');
  const w = tileWords('away');
  assert.equal(w.word, '', 'no status word: the screen says once that Argus is away');
  assert.doesNotMatch(`${w.word} ${w.overlay}`, /live|offline|connecting|unavailable/i);
  assert.equal(isAway('live', false), true);
  assert.equal(isAway('away', true), true);
  assert.equal(isAway('away'), true);
  assert.equal(isAway('live', true), false);
  assert.equal(isAway('offline'), false);
});

test('back home a tile follows the camera and its picture again', () => {
  assert.equal(tileView({ state: 'live', atHome: true }), 'connecting');
  assert.equal(tileView({ state: 'live', atHome: true, attached: true, playerStatus: 'live', frames: true }), 'live');
  assert.equal(tileView({ state: 'offline', atHome: true }), 'offline');
  assert.equal(tileView({ state: 'starting', atHome: true }), 'starting');
});

test('a camera this device cannot play says so instead of Live or Connecting', () => {
  assert.equal(tileView({ state: 'live', noPicture: true }), 'nopicture');
  assert.equal(tileView({ state: 'starting', noPicture: true }), 'nopicture');
  assert.equal(tileView({ state: 'live', noPicture: true, attached: true, playerStatus: 'live', frames: true }), 'live', 'another picture already on the tile stays');
  assert.equal(tileView({ state: 'offline', noPicture: true }), 'offline');
  assert.equal(tileView({ state: 'live', atHome: false, noPicture: true }), 'away');
  const w = tileWords('nopicture');
  assert.equal(w.word, '');
  assert.equal(w.kind, 'muted', 'nothing is wrong with the camera, so no attention colour');
  assert.equal(w.overlay, "This device cannot show this camera's picture");
});
