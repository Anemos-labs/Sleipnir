// changes-names.test.mjs: the Changes tab of the side panel names each group of files by the agent that wrote them as the cards and
// the Agents tab do: by its name, or by its id when another child has the same name (five writers all named "wr" were five groups
// called "wr").
import test from 'node:test';
import assert from 'node:assert/strict';
import { boot } from './pagedom.mjs';

const ROSTER = [{ id: 'main', depth: 0 }, { id: 'wr-1', parent: 'main', depth: 1, name: 'wr', work: 'code' }, { id: 'wr-2', parent: 'main', depth: 1, name: 'wr', work: 'code' },
  { id: 'lint-1', parent: 'main', depth: 1, name: 'lint', work: 'review' }];
const snap = { tab: { id: 'a', sid: 's-a', name: 'a', cwd: '/p/a', gen: 1, order: 0 }, gen: 1, seq: 1, now: 10, meta: { model: 'm', mode: 'default', startedAt: 1760000000000 }, roster: ROSTER,
  keyframe: [], events: [{ seq: 1, t: 2, k: 'say', who: 'you', text: 'hi' }], hist: [], questions: [] };
const ch = (path, ag) => ({ path, status: 'added', added: 1, removed: 0, agents: [ag], task: '' });
const tr = (path, owner) => ({ path, dir: path.split('/')[0], name: path.split('/')[1], kind: 'text', status: 'added', owner, cp: 'c01', add: 1, del: 0, size: 2, exists: true });
const index = { root: '/p/a', isolation: 'worktree', base: { id: 'base', label: 'before the session', time: '10:00:00' },
  cps: [{ id: 'c01', time: '10:01:00', at: 1, label: 'turn 1', skipped: false, files: ['out/w1.txt', 'out/w2.txt', 'out/l.txt'], agents: ['wr-1', 'wr-2', 'lint-1'], tasks: [], added: 3, removed: 0, nfiles: 3,
    changes: [ch('out/w1.txt', 'wr-1'), ch('out/w2.txt', 'wr-2'), ch('out/l.txt', 'lint-1')] }],
  tree: [tr('out/w1.txt', 'wr-1'), tr('out/w2.txt', 'wr-2'), tr('out/l.txt', 'lint-1')], reviewed: {}, reverted: [], version: 'v1' };

test('a group of Changes is named by the agent\'s id when another child has the same name, else by its name', async () => {
  const L = await boot({ route: (method, p) => p === '/api/sessions/a/snapshot' ? snap : /\/ws\/index$/.test(p) ? index : undefined });
  L.SL.ui.panel.show('changes'); await L.settle(); await L.step(0.5);
  const groups = [...L.doc.querySelectorAll('.wg .gid')].map(e => e.textContent);
  assert.deepEqual(groups.sort(), ['lint', 'wr-1', 'wr-2']);
});
