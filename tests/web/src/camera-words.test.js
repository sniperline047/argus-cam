import test from 'node:test';
import assert from 'node:assert/strict';
import * as w from '../../../web/src/camera-words.js';

test('an address is tidied before it is judged: spaces go, a comma is a dot, leading zeros go', () => {
  assert.equal(w.tidyAddress(' 192.168. 1.20 '), '192.168.1.20');
  assert.equal(w.tidyAddress('192,168,1,20'), '192.168.1.20', 'some phone keypads only offer a comma');
  assert.equal(w.cleanAddress('192.168.001.020'), '192.168.1.20');
  assert.equal(w.cleanAddress(' 10.0.0.7 '), '10.0.0.7');
  assert.equal(w.cleanAddress('camera.local'), 'camera.local', 'what is not an address is left as typed');
  assert.equal(w.tidyAddress(null), '');
});

test('the page only judges the shape of an address, with a sentence that helps', () => {
  for (const ok of ['192.168.1.20', '10.0.0.1', '0.0.0.0', '255.255.255.255', ' 192.168.1.20 ', '192,168,1,20']) assert.equal(w.addressProblem(ok), '', ok);
  assert.equal(w.addressProblem(''), "Type the camera's address first.");
  assert.equal(w.addressProblem('   '), "Type the camera's address first.");
  for (const letters of ['camera.local', 'fe80::1', '192.168.1.20:554', 'http://192.168.1.20', '192.168.1.x']) {
    assert.equal(w.addressProblem(letters), 'An address has only numbers and dots, like 192.168.1.20.', letters);
  }
  for (const shape of ['192.168.1', '192.168.1.20.5', '192..1.20', '.168.1.20', '192.168.1.', '19216812']) {
    assert.equal(w.addressProblem(shape), 'An address is four numbers with dots between them, like 192.168.1.20.', shape);
  }
  for (const big of ['192.168.1.256', '999.1.1.1', '1.1.1.0256']) assert.equal(w.addressProblem(big), 'Each number in an address is between 0 and 255.', big);
});

test('a name needs 1 to 20 letters, counted as people count them', () => {
  assert.equal(w.nameProblem('Patio'), '');
  assert.equal(w.nameProblem('  '), 'Give the camera a name first.');
  assert.equal(w.nameProblem(''), 'Give the camera a name first.');
  assert.equal(w.nameProblem('x'.repeat(20)), '');
  assert.equal(w.nameProblem('x'.repeat(21)), 'A name can have up to 20 letters.');
  assert.equal(w.nameProblem('📷'.repeat(20)), '', 'twenty pictures are twenty letters');
  assert.equal(w.tidyName('  Back door '), 'Back door');
});

test('adding is off while away and when the list is full, each with its reason', () => {
  assert.equal(w.addBlocked({ atHome: true, count: 0 }), '');
  assert.equal(w.addBlocked({ atHome: true, count: 15 }), '');
  assert.equal(w.addBlocked({ atHome: false, count: 0 }), 'Argus is away from home');
  assert.equal(w.addBlocked({ atHome: true, count: 16 }), 'There are already 16 cameras, the most Argus can keep.');
  assert.equal(w.addBlocked({ atHome: false, count: 16 }), 'Argus is away from home', 'away is said first: it is the one that passes by itself');
  assert.equal(w.addBlocked(), '');
});

test('the three checks are always listed in order, with the hub\'s sentences', () => {
  const answer = { ok: true, checks: [
    { step: 'video', ok: true, detail: 'Both video streams are there.' },
    { step: 'reach', ok: true, detail: 'The camera answers at this address.' },
    { step: 'signin', ok: true, detail: 'The camera accepted the sign-in.' },
  ] };
  assert.deepEqual(w.checkLines(answer).map((l) => l.step), ['reach', 'signin', 'video']);
  assert.deepEqual(w.checkLines(answer).map((l) => l.text), ['The camera answers at this address.', 'The camera accepted the sign-in.', 'Both video streams are there.']);
  assert.equal(w.checkPassed(answer), true);
  assert.equal(w.checkTitle(answer), 'All three checks passed');
});

test('a check passes only when the hub says so and all three steps did', () => {
  const steps = (a, b, c) => [{ step: 'reach', ok: a }, { step: 'signin', ok: b }, { step: 'video', ok: c }];
  assert.equal(w.checkPassed({ ok: true, checks: steps(true, true, true) }), true);
  assert.equal(w.checkPassed({ ok: false, checks: steps(true, true, true) }), false);
  assert.equal(w.checkPassed({ ok: true, checks: steps(true, false, true) }), false);
  assert.equal(w.checkPassed({ ok: true, checks: steps(true, true, true).slice(0, 2) }), false, 'a missing step is not a passed step');
  assert.equal(w.checkPassed({ ok: true }), false);
  assert.equal(w.checkPassed({ ok: 'true', checks: steps(true, true, true) }), false);
  assert.equal(w.checkPassed(null), false);
  assert.equal(w.checkTitle(null), 'A check did not pass');
});

test('a step with no sentence from the hub still reads as a sentence', () => {
  const lines = w.checkLines({ ok: false, checks: [{ step: 'reach', ok: true }, { step: 'signin', ok: false }] });
  assert.deepEqual(lines, [
    { step: 'reach', ok: true, skipped: false, text: 'The camera answers at this address.' },
    { step: 'signin', ok: false, skipped: false, text: 'The camera did not accept the sign-in.' },
    { step: 'video', ok: false, skipped: true, text: 'Not tried, because the step before did not pass.' },
  ]);
  assert.deepEqual(w.checkLines({ ok: false, checks: [{ step: 'reach', ok: false }] }).map((l) => l.skipped), [false, true, true], 'only the first step that did not pass is the failure');
  assert.equal(w.checkLines({}).map((l) => l.text).join(' '), 'Not tried, because nothing answered. Not tried, because the step before did not pass. Not tried, because the step before did not pass.');
  for (const l of w.checkLines({ checks: 'nonsense' })) assert.doesNotMatch(l.text, /undefined|null/);
});

test('the H265 line and the hardware ID line appear only when there is something to say', () => {
  assert.equal(w.sharpNote({ sharp: 'H265' }), 'The sharp picture may not show on some browsers. The small picture will.');
  assert.equal(w.sharpNote({ sharp: 'h265' }), 'The sharp picture may not show on some browsers. The small picture will.');
  assert.equal(w.sharpNote({ sharp: 'H264', small: 'H265' }), '');
  assert.equal(w.sharpNote({ sharp: '' }), '');
  assert.equal(w.sharpNote(null), '');
  assert.equal(w.hardwareLine({ hardwareId: '02:00:00:00:01:09' }), 'Hardware ID 02:00:00:00:01:09');
  assert.equal(w.hardwareLine({ hardwareId: '' }), '');
  assert.equal(w.hardwareLine({}), '');
});

test('what a search found: each camera once, by what it calls itself or "Camera"', () => {
  const list = w.foundList({ found: [{ address: '192.0.2.20', label: 'IPC-2000' }, { address: '192.0.2.21', label: '' }, { address: '192.0.2.20', label: 'again' }, { label: 'no address' }, null] });
  assert.deepEqual(list.map((f) => f.address), ['192.0.2.20', '192.0.2.21']);
  assert.deepEqual(w.foundWords(list[0]), { title: 'IPC-2000', sub: '192.0.2.20' });
  assert.deepEqual(w.foundWords(list[1]), { title: 'Camera', sub: '192.0.2.21' });
  assert.deepEqual(w.foundList({}), []);
  assert.deepEqual(w.foundList(null), []);
  assert.equal(w.foundTitle(1), '1 camera found');
  assert.equal(w.foundTitle(3), '3 cameras found');
});

test('the list says only Live or Offline, and nothing while away or starting', () => {
  assert.deepEqual(w.stateWord({ state: 'live' }), { word: 'Live', kind: 'ok' });
  assert.deepEqual(w.stateWord({ state: 'offline' }), { word: 'Offline', kind: 'warning' });
  assert.deepEqual(w.stateWord({ state: 'starting' }), { word: '', kind: 'none' });
  assert.deepEqual(w.stateWord({ state: 'away' }), { word: '', kind: 'none' });
  assert.deepEqual(w.stateWord({ state: 'live' }, false), { word: '', kind: 'none' }, 'away from home nothing is known');
  assert.equal(w.addressWords({ address: '192.0.2.11' }), '192.0.2.11');
  assert.equal(w.addressWords({ address: '' }), 'Not known yet');
  assert.equal(w.camerasSummary([]), 'No cameras yet');
  assert.equal(w.camerasSummary([{}]), '1 camera');
  assert.equal(w.camerasSummary([{}, {}, {}]), '3 cameras');
  assert.equal(w.camerasSummary(null), 'No cameras yet');
});

test('the remove question says what else goes, with the size of the recordings', () => {
  const big = w.removeWords({ id: 'cam2', name: 'Cabin', address: '192.0.2.12', recordedBytes: 3 * 2 ** 30 });
  assert.equal(big.title, 'Remove Cabin?');
  assert.equal(big.body, "Its recordings (3 GB) will be deleted and can't be brought back.");
  assert.equal(big.confirm, 'Remove');
  assert.equal(big.danger, true);
  assert.equal(big.done, 'Cabin was removed.');
  assert.deepEqual(big.facts, [{ label: 'Address', value: '192.0.2.12' }]);
  assert.equal(w.removeWords({ name: 'Cabin', recordedBytes: 200 * 2 ** 20 }).body, "Its recordings (200 MB) will be deleted and can't be brought back.");
  assert.equal(w.removeWords({ name: 'Cabin', recordedBytes: 0 }).body, 'It has no recordings. If you add it again later, it starts as a new camera.');
  assert.equal(w.removeWords({ name: 'Cabin' }).body, "Its recordings will be deleted and can't be brought back.", 'a size the hub did not give is not made up');
  assert.deepEqual(w.removeWords({ name: 'Cabin' }).facts, []);
  assert.equal(w.addressChangedWords({ name: 'Cabin', address: '192.0.2.80' }), 'Cabin now uses 192.0.2.80.');
});

test('what is said while waiting names how long each thing can take', () => {
  assert.equal(w.WAIT_WORDS.search, 'Looking for cameras. This can take a few seconds.');
  assert.equal(w.WAIT_WORDS.check, 'Checking the camera. This can take up to half a minute.');
  assert.equal(w.WAIT_WORDS.add, 'Saving the camera. This can take up to a minute. Live pictures pause for a moment.');
  assert.equal(w.WAIT_WORDS.address, 'Saving the new address. This can take up to a minute. Live pictures pause for a moment.');
});

test('a new address that is the one the camera has is caught before the hub is asked', () => {
  const cam = { id: 'cam2', address: '192.0.2.12' };
  assert.equal(w.sameAddressProblem(cam, '192.0.2.12'), 'That is the address this camera has now. Type the new one.');
  assert.equal(w.sameAddressProblem(cam, ' 192.0.2.012 '), 'That is the address this camera has now. Type the new one.');
  assert.equal(w.sameAddressProblem(cam, '192.0.2.13'), '');
  assert.equal(w.sameAddressProblem({ id: 'cam2', address: '' }, ''), '', 'a camera with no known address rejects nothing');
  assert.equal(w.sameAddressProblem(undefined, '192.0.2.12'), '');
});

test('a refused save says the hub\'s sentence once: not again in the banner when it is already one of the checks', () => {
  const checks = [
    { step: 'reach', ok: true, detail: 'The camera answers at this address.' },
    { step: 'signin', ok: false, detail: 'The device at this address is not this camera.' },
    { step: 'video', ok: false, detail: 'Not tried, because the sign-in did not work.' },
  ];
  const withChecks = { data: { error: 'The device at this address is not this camera.', checks } };
  assert.equal(w.refusedSaveWords('The device at this address is not this camera.', withChecks, 'The address was not changed.'), 'The address was not changed.');
  assert.equal(w.refusedSaveWords('the device at this address is not this camera', withChecks, 'The address was not changed.'), 'The address was not changed.', 'capitals and the full stop do not matter');
  assert.equal(w.refusedSaveWords('Something else went wrong.', withChecks, 'The address was not changed.'), 'Something else went wrong.', 'a sentence that is not among the checks is shown');
  assert.equal(w.refusedSaveWords('There are already 16 cameras.', { data: { error: 'there are already 16 cameras' } }, 'The camera was not saved.'), 'There are already 16 cameras.');
  assert.equal(w.refusedSaveWords("Couldn't save the camera. Try again.", null, 'The camera was not saved.'), "Couldn't save the camera. Try again.");
});
