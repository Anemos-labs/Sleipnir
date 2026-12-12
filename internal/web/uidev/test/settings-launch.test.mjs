// settings-launch.test.mjs: the Agents & running page of Settings (98-ui-settings.js) on the shipped page booted on the fake DOM. Every
// start setting of an open session can be changed there and applies at once: the child-agent caps are saved for the session (PATCH
// .../launch {agents}), the rest as the run settings of its start (PATCH .../launch), and it starts again with its conversation.
import test from 'node:test';
import assert from 'node:assert/strict';
import { boot } from './pagedom.mjs';

async function open() {
  const L = await boot({});
  await L.frame('meta', { tab: 'a', patch: { agents: { models: [{ model: 'p/m', work: ['code'] }], maxConcurrent: 3 }, compactAt: 0, noMemory: false, sandbox: '', sandboxNetwork: false, frontier: { enabled: false } }, v: 1 });
  L.SL.ui.settingsPage('launch'); await L.step(0.2); await L.settle();
  return L;
}
const restarts = L => L.posts.filter(p => p.method === 'POST' && /\/restart$/.test(p.path));
const set = (L, sel, v) => { const el = L.$(sel); if (typeof v === 'boolean') el.checked = v; else el.value = v; };

test('the child-agent caps of the open session are saved for it, and it starts again with its conversation', async () => {
  const L = await open();
  assert.equal(L.$('#ln-maxConcurrent').value, '3', 'the page shows what the session runs with');
  set(L, '#ln-maxConcurrent', '8'); set(L, '#ln-maxDepth', '2');
  L.$('[data-do="launch-agents"]').click(); await L.settle(); await L.step(0.2); await L.settle();
  const ls = L.posts.filter(p => p.method === 'PATCH' && /\/launch$/.test(p.path));
  assert.deepEqual(ls.map(p => p.body), [{ agents: { models: [{ model: 'p/m', work: ['code'] }], maxConcurrent: 8, maxDepth: 2 } }], 'the models stay, the caps change');
  assert.deepEqual(restarts(L).map(p => [p.body.kind, p.body.fresh]), [['restart', false]]);
  assert.deepEqual(L.errors, []);
});

test('compaction, memory, the sandbox and frontier help apply as one start again with only the changed flags', async () => {
  const L = await open();
  L.$('[data-do="launch-run"]').click(); await L.settle();
  assert.deepEqual(restarts(L), [], 'nothing changed: nothing restarts');
  set(L, '#lnCompact', '40'); set(L, '#lnMemory', false); set(L, '#lnSandbox', 'docker'); set(L, '#lnFrontier', true);
  L.$('[data-do="launch-run"]').click(); await L.settle();
  const ls = L.posts.filter(p => p.method === 'PATCH' && /\/launch$/.test(p.path));
  assert.deepEqual(ls.map(p => p.body), [{ compactAt: 40, noMemory: true, sandbox: 'docker', frontier: true }], 'only what changed is staged');
  await L.step(0.2); await L.settle();
  assert.deepEqual(restarts(L).map(p => [p.body.kind, p.body.fresh]), [['restart', false]], 'and the session starts again with its conversation');
  set(L, '#lnCompact', '95'); const before = L.posts.length;
  L.$('[data-do="launch-run"]').click(); await L.settle();
  assert.equal(L.posts.length, before, 'a share outside 10 to 90 is refused');
  assert.match(L.$('#toasts').textContent, /10 to 90/);
  assert.deepEqual(L.errors, []);
});
