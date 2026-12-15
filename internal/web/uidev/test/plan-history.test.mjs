// plan-history.test.mjs: the plan above the chat has a Clear button (finished steps are kept against the agent's own rewrites, so
// only the person drops them), which asks first and sends /goal clear-plan; and a compaction's row carries the compactor's summary
// of where the work stands.
import test from 'node:test';
import assert from 'node:assert/strict';
import { boot } from './pagedom.mjs';

test('fractional estimates show 100% only when finished', async () => {
  const L = await boot();
  const eff = [.1, .15, .1, .05, .05, .05, .05, .1];
  const steps = eff.map((_, i) => 'Step ' + i), st = steps.map(() => 'done');
  await L.event('plan', { steps, st, eff }); await L.step(0.2);
  assert.equal(L.$('#planTgl .ppct').textContent, '100%');
  await L.event('plan', { steps: [...steps, 'Check'], st: [...st, 'act'], eff: [...eff, .001] }); await L.step(0.2);
  assert.match(L.$('#planTgl').textContent, /99%/);
});

test('long plans open on unfinished work and can show the full numbered history', async () => {
  const L = await boot();
  const steps = [...Array.from({ length: 49 }, (_, i) => 'Case ' + i), 'Check delivery', 'Verify'];
  const st = [...Array(49).fill('done'), 'act', 'pending'];
  await L.event('plan', { steps, st }); await L.step(0.2);
  L.$('#planTgl').click(); await L.settle();
  const rows = () => L.doc.querySelectorAll('#planBox .plist li');
  assert.equal(rows().length, 2);
  assert.match(rows()[0].textContent, /50\. Check delivery/);
  L.$('[data-plan-history]').click(); await L.settle();
  assert.equal(rows().length, 51);
  assert.match(rows()[0].textContent, /1\. Case 0/);
  L.$('[data-plan-history]').click(); await L.settle();
  assert.equal(rows().length, 2);
  await L.event('plan', { steps, st: steps.map(() => 'done') }); await L.step(0.2);
  assert.equal(rows().length, 51);
  assert.equal(L.$('[data-plan-history]'), null);
  assert.deepEqual(L.errors, []);
});

test('Clear the plan asks, then sends clear-plan', async () => {
  const L = await boot();
  await L.event('plan', { steps: ['read the spec', 'write the parser'], st: ['done', 'act'] }); await L.step(0.2);
  L.$('#planTgl').click(); await L.settle();
  const btn = L.$('[data-plan-clear]');
  assert.ok(btn, 'the open plan has a Clear button');
  btn.click(); await L.settle();
  assert.match(L.$('#overlayHost').textContent, /finished steps included/);
  assert.equal(L.posts.filter(p => p.path.endsWith('/goal')).length, 0, 'nothing is sent before the confirmation');
  L.$('#overlayHost [data-ok]').click(); await L.settle();
  assert.deepEqual(L.posts.filter(p => p.path.endsWith('/goal')).map(p => p.body.action), ['clear-plan']);
  await L.event('plan', { steps: [], st: [] }); await L.step(0.2); /* what the server sends for the plan.clear it logs */
  assert.equal(L.SL.sessions.active.m.plan.length, 0, 'the plan is empty');
  assert.equal(L.$('#planBox').hidden, true, 'no goal and no plan: the box goes');
  assert.deepEqual(L.errors, []);
});

test('a compaction row shows the compactor summary under it', async () => {
  const L = await boot();
  const sum = 'Wrote the list endpoint; its test passes. Next: paging.';
  await L.event('compact', { id: 'main', from: 40000, to: 9000, pct: -78, summary: sum }); await L.step(0.2);
  const rows = L.doc.querySelectorAll('.msg.compact');
  assert.equal(rows.at(-1).querySelector('.csum').textContent, sum);
  await L.event('compact', { id: 'main', from: 30000, to: 9000, pct: -70 }); await L.step(0.2);
  assert.equal(L.doc.querySelectorAll('.msg.compact').at(-1).querySelector('.csum'), null, 'no summary, no paragraph');
});

test('a step fold names its finished step on the compaction row', async () => {
  const L = await boot();
  await L.event('compact', { id: 'main', from: 40000, to: 9000, pct: -78, step: 'write the parser' }); await L.step(0.2);
  assert.match(L.doc.querySelectorAll('.msg.compact').at(-1).textContent, /step done: write the parser/);
  assert.deepEqual(L.errors, []);
});
