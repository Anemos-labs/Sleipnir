// true-counts.test.mjs: a long run on the shipped page. The page keeps bounded lists (the newest cache anomalies and compactions), and
// every number it shows is a count of all of them: the Cache page and the Settings & tools menu's badge, with a keyframe's tally added
// for the ones the server's snapshot no longer carries.
import test from 'node:test';
import assert from 'node:assert/strict';
import { boot } from './pagedom.mjs';

const ROSTER = [{ id: 'main', depth: 0, model: 'm' }, { id: 'be-1', parent: 'main', depth: 1, name: 'be-1', work: 'code', model: 'm' }, { id: 'fe-1', parent: 'main', depth: 1, name: 'fe-1', work: 'code', model: 'm' }];
const snapshot = (keyframe, events) => ({ tab: { id: 'a', sid: 's-a', name: 'a', cwd: '/p/a', gen: 1, order: 0 }, gen: 1, seq: events.length, now: 20, meta: { model: 'm', mode: 'default', startedAt: 1760000000000 }, roster: ROSTER, keyframe, events, hist: [], questions: [] });
const brk = (t, quiet) => ({ t, k: 'break', id: 'be-1', kind: 'low_hit', read: 0, expected: 9000, why: 'the endpoint did not serve it', quiet: !!quiet });
const cmp = t => ({ t, k: 'compact', id: 'fe-1', from: 9000, to: 3000, pct: -66 });

test('a long run: the Cache page and the menu show totals, and say when a list shows only the newest', async () => {
  const keyframe = [brk(1, true), brk(2, true), cmp(3), { t: 6, k: 'tally', breaks: 6440, loud: 3, compacts: 1012 }];
  const events = [brk(7, true), brk(8, false), cmp(9), cmp(10)].map((e, i) => Object.assign({ seq: i + 1 }, e));
  const L = await boot({ route: (m, p) => p === '/api/sessions/a/snapshot' ? snapshot(keyframe, events) : undefined });
  await L.step(1);
  L.$('#menuBtn').click(); await L.settle();
  assert.equal(L.$('#navMenu [data-go="cache"] .tag').textContent, '4', 'the menu counts the anomalies a person is told of, the evicted ones too');
  L.SL.ui.nav.closeMenu();
  L.SL.views.show('cache'); await L.step(0.1);
  const cache = L.$('#views').textContent;
  assert.match(cache, /1,015 so far/, 'compactions: all of them');
  assert.match(cache, /Unexpected cache misses6,444the newest 4 shown/, 'anomalies: all of them, and the list says it shows the newest');
  assert.match(cache, /1,015 compactions/); assert.match(cache, /6,444 unexpected misses/);
});

test('a small run says no more than it has: the newest are all of them', async () => {
  const L = await boot();
  await L.event('compact', { id: 'fe-1', from: 9000, to: 3000, pct: -66 });
  await L.step(3);
  L.SL.views.show('cache'); await L.step(0.1);
  assert.match(L.$('#views').textContent, /Folding the conversation1 so far/);
  assert.doesNotMatch(L.$('#views').textContent, /newest/);
});
