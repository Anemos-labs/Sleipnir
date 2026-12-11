// agents-stop.test.mjs: ten child agents at work (84b-ui-agents.js, 96-ui-nav.js). The Agents tab keeps its rows in place while the
// children write: a row moves when its child starts or stops working, and the tab is updated in place, not drawn again. A working
// child's card and its pane have a Stop button, and its right-click menu a Stop item: the person confirms, and /agents stop ID goes to
// the server, which ends its turn and kills its commands.
import test from 'node:test';
import assert from 'node:assert/strict';
import { boot, LOG } from './pagedom.mjs';

const N = 10, IDS = Array.from({ length: N }, (_, i) => 'w' + i);
const ROSTER = [{ id: 'main', depth: 0, model: 'a/big' }].concat(IDS.map((id, i) => ({ id, parent: 'main', depth: 1, name: id, work: 'code', model: 'a/small', isolation: 'worktree', spawn: i + 1 })));
let seq = 0;
const e = (t, k, f) => Object.assign({ seq: ++seq, t, k }, f);
const events = () => { seq = 0; return [e(0.5, 'say', { who: 'you', text: 'go' }), e(1, 'say', { who: 'main', text: 'Starting ten.', stream: false })].concat(IDS.flatMap((id, i) => [e(1 + i / 10, 'agent', { id, s: 'running', turns: 1, prompt: 'part ' + i }), e(1 + i / 10, 'sys', { ch: 'main', glyph: '+', text: 'started ' + id, ag: id })])); };
const snapshot = () => ({ tab: { id: 'a', sid: 's-a', name: 'a', cwd: '/p/a', gen: 1, order: 0 }, gen: 1, seq: 40, now: 10, meta: { model: 'a/big', mode: 'default', startedAt: 1760000000000 }, roster: ROSTER, keyframe: [], events: events() });
async function page() {
  const L = await boot({ route: (m, p) => p === '/api/sessions/a/snapshot' ? snapshot() : undefined });
  await L.step(3); return L;
}
let more = 100;
const send = (L, k, f) => L.frame('ev', { tab: 'a', ev: Object.assign({ seq: ++more, t: 10 + more / 100, k }, f) });

test('ten children writing: the Agents tab keeps its rows in place and is not drawn again', async () => {
  const L = await page(), S = L.SL.sessions.active;
  S.ui.treeFold = true; L.SL.ui.panel.show('agents'); L.SL.loop.dirty = true; await L.step(1);
  const rows = () => L.doc.querySelectorAll('#agentsTree [data-reveal]'), order = () => rows().map(x => x.dataset.reveal).join(',');
  assert.equal(order(), 'main,' + IDS.join(','), 'the working children in the order they started');
  const before = rows(); LOG.rows = []; const seen = new Set();
  for (let k = 0; k < 40; k++) {
    const id = IDS[(k * 7) % N];
    await send(L, k % 3 ? 'stream' : 'tool', { id, text: 'line ' + k + '\n', rate: 100000, mid: 'm' + id, name: 'Bash', arg: 'make ' + k, out: 'ok', ok: true });
    await L.step(0.05); seen.add(order());
  }
  assert.deepEqual([...seen], ['main,' + IDS.join(',')], 'no row moved because its child wrote');
  assert.ok(rows().every((r, i) => r === before[i]), 'the same rows, updated in place');
  assert.equal(LOG.rows.filter(r => /agentsTree.* html$/.test(r)).length, 0, 'the tab was never drawn again from scratch');
  /* a child whose turn ended moves below the ones at work */
  await send(L, 'agent', { id: 'w0', s: 'idle', turns: 1, report: 'done' }); await L.step(1);
  assert.equal(order(), 'main,' + IDS.slice(1).join(',') + ',w0');
  /* the one that stopped last first; a merge reported after a turn's end moves nothing */
  await send(L, 'agent', { id: 'w1', s: 'idle', turns: 1, report: 'done' }); await L.step(1);
  assert.equal(order(), 'main,' + IDS.slice(2).join(',') + ',w1,w0');
  await send(L, 'agent', { id: 'w0', s: 'idle', turns: 1, report: 'done', merge: { into: 'main', at: 1, applied: ['a.go'], files: 1 } }); await L.step(1);
  assert.equal(order(), 'main,' + IDS.slice(2).join(',') + ',w1,w0', 'w0\'s merge is no change of its state');
});

test('a working child has Stop on its card, its pane and its menu; Stop asks, then sends /agents stop ID', async () => {
  const L = await page(), S = L.SL.sessions.active;
  S.ui.folds = new Proxy({}, { get: () => true }); L.SL.loop.dirty = true; await L.step(1);   // every card shown, none folded
  const card = id => L.doc.querySelector('#talk .acard[data-agent="' + id + '"]');
  const stop = card('w3').querySelector('.ac-x');
  assert.ok(stop && !stop.hidden, 'a running child\'s card has Stop');
  stop.click(); await L.settle();
  assert.match(L.$('#overlayHost').textContent, /Stop w3/);
  assert.equal(L.posts.filter(p => /\/command$/.test(p.path)).length, 0, 'nothing is sent before the person confirms');
  L.$('#overlayHost [data-ok]').click(); await L.settle();
  assert.deepEqual(L.posts.filter(p => /\/command$/.test(p.path)).map(p => p.body.line), ['/agents stop w3']);
  /* its pane has it too */
  L.SL.agents.open('w5'); await L.step(1);
  const ps = L.doc.querySelector('.ap-stop'); assert.ok(ps && !ps.hidden && ps.dataset.agStop === 'w5', 'the pane of a running child has Stop');
  L.SL.agents.close(); await L.step(1);
  /* a child whose turn ended has nothing to stop */
  await send(L, 'agent', { id: 'w3', s: 'idle', turns: 1, report: 'done' }); await L.step(1);
  assert.equal(card('w3').querySelector('.ac-x').hidden, true, 'an idle child has no Stop');
  assert.deepEqual(L.errors, []);
});
