// quiet-breaks.test.mjs: a cache break the terminal's chat would not say without /verbose (wire.Break.Quiet: the endpoint's own miss
// that cost less than a cent, or one past the first three) stays out of the conversation, the flash and the count of the shipped page;
// the Cache page keeps it, and the conversation shows it with /verbose on. A break that is said is counted, with a title that says what
// kind of break it was.
import test from 'node:test';
import assert from 'node:assert/strict';
import { boot } from './pagedom.mjs';

test('a quiet break is kept for the Cache page and /verbose, and leaves the flash and the count alone', async () => {
  const L = await boot();
  const S = L.SL.sessions.active, m = () => S.wm;
  const menuBadge = async () => { L.$('#menuBtn').click(); await L.settle(); const t = L.$('#navMenu [data-go="cache"] .tag'); const v = t ? t.textContent : ''; L.SL.ui.nav.closeMenu(); return v; };
  await L.event('break', { id: 'main', kind: 'low_hit', read: 0, expected: 1000, why: 'the prompt prefix did not change', missUsd: 0.0027, quiet: true });
  await L.step(0.1);
  assert.equal(m().anomalies.length, 1, 'the Cache page has it');
  assert.equal(m().anomalies[0].quiet, true);
  assert.ok(m().lastBreakT < -900, 'nothing is flashed');
  assert.equal(await menuBadge(), '', 'the menu counts no anomaly');
  await L.step(3);   /* the view reaches the time of the event */
  const row = S.m.chan.main.filter(e => e.k === 'break').slice(-1)[0];
  assert.ok(row && row.quiet, 'the row is there for /verbose');
  assert.match(L.SL.chat.rowHtml(row, S, S.m), /class="msg break[^"]*qbrk/, 'drawn as a quiet break: hidden unless /verbose is on');
  assert.equal(L.$('#talk').classList.contains('verbose'), false);
  S.ui.verbose = true; S.touch(); await L.step(0.1);
  assert.equal(L.$('#talk').classList.contains('verbose'), true, '/verbose on shows quiet breaks in the conversation');

  await L.event('break', { id: 'be-1', kind: 'drift', read: 0, expected: 5000, why: 'the prefix changed', layer: 'role' });
  await L.step(3);
  assert.ok(m().lastBreakT > -900, 'a break of the prompt is said');
  assert.equal(m().flash.kind, 'drift');
  assert.match(L.SL.ui.breakTitle(m().flash), /prompt prefix changed \(layer role\) without a declared rebase/);
  assert.match(L.SL.ui.breakTitle({ kind: 'low_hit' }), /did not change, the endpoint did not serve it/);
  assert.equal(S.m.chan['be-1'].filter(e => e.k === 'break').length, 1, 'a child\'s break is a row of its own transcript');
  assert.equal(await menuBadge(), '1', 'the menu counts the one that is said');
  assert.equal(m().anomalies.length, 2);
});
