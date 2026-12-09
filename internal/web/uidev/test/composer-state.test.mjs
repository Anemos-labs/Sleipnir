// composer-state.test.mjs: the composer's GitHub switches follow the server once a local choice is applied, pasted text reaches
// commands and the history as the text itself, and "how long ago" counts from the session's real start.
import test from 'node:test';
import assert from 'node:assert/strict';
import { boot, FakeEvent } from './pagedom.mjs';

const LOG = Array.from({ length: 20 }, (_, i) => 'line ' + (i + 1)).join('\n');
const paste = async (L, inp, text) => { const ev = new FakeEvent('paste', { bubbles: true, cancelable: true }); ev.clipboardData = { getData: () => text }; inp.dispatchEvent(ev); await L.settle(); };

test('a local delivery choice holds until the server reports it, then the switches follow the server again', async () => {
  const L = await boot(), S = L.SL.sessions.active, fx = L.$('#autoFixCI');
  fx.checked = true; fx.dispatchEvent(new FakeEvent('change', { bubbles: true }));
  await L.type('repair this'); L.press('enter'); await L.settle();
  S.setMeta({ autoFix: false, autoMerge: false }); await L.settle();
  assert.equal(fx.checked, true, 'a meta frame of the old state does not move the switch under a queued choice');
  S.setMeta({ autoFix: true, autoMerge: false }); await L.settle();
  assert.equal(fx.checked, true);
  S.setMeta({ autoFix: false, autoMerge: false }); await L.settle();
  assert.equal(fx.checked, false, 'once the server holds the choice, a later change of its state (/delivery off) moves the switch');
  assert.deepEqual(L.errors, []);
});

test('pasted text reaches a slash command and the history as the text, not the chip', async () => {
  const L = await boot(), S = L.SL.sessions.active; await L.step(1);
  const inp = L.focus('#input');
  await L.type('look at this: '); await paste(L, inp, LOG);
  assert.match(inp.value, /\[pasted text #1 \+20 lines\]/);
  L.press('enter'); await L.settle();
  assert.equal(S.hist.at(-1), 'look at this: ' + LOG, 'the history keeps the text: the chip would mean nothing once the paste is gone');
  await L.type('/goal fix '); await paste(L, inp, LOG);
  L.press('enter'); await L.settle();
  const goal = L.posts.filter(p => p.path.endsWith('/goal')).at(-1);
  assert.ok(goal, 'the goal was sent'); assert.match(goal.body.text, /line 20/, 'the command gets the pasted text');
  assert.doesNotMatch(goal.body.text, /pasted text #/);
  assert.deepEqual(L.errors, []);
});

test('how long ago an entry happened counts from the session start, and says nothing when it is unknown', async () => {
  const L = await boot(), U = L.SL.u, S = L.SL.sessions.active;
  S.meta.startedAt = Date.now() - 2 * 3600 * 1000;
  assert.equal(U.agoAt(S, { t: 0 }), '2 hours ago');
  assert.equal(U.agoAt(S, { t: 3600 }), '1 hour ago');
  assert.equal(U.agoAt({ meta: { t0: 40000 } }, { t: 5 }), '', 'a time of day (meta.t0) is no moment');
  assert.equal(U.agoAt(S, { at: Date.now() - 10 * 1000 }), 'just now');
});
