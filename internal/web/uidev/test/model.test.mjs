// model.test.mjs: the page's reducer (30-model.js) on the translator's golden UI streams (internal/web/translate/testdata/*.ui.jsonl)
// and on hand-made events of the agent tree (their types are in internal/web/wire/events.go).
import test from 'node:test';
import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import { context, load, plain } from './harness.mjs';

const GOLDEN = path.resolve(path.dirname(new URL(import.meta.url).pathname), '../../translate/testdata');
const goldens = fs.existsSync(GOLDEN) ? fs.readdirSync(GOLDEN).filter(f => f.endsWith('.ui.jsonl')) : [];
const read = f => fs.readFileSync(path.join(GOLDEN, f), 'utf8').split('\n').filter(Boolean).map(l => JSON.parse(l));

function setup() {
  const ctx = load(context({}), ['00-namespace.js', '00-util.js', 'api.js', '11-data-live.js', '20-clock.js', '30-model.js']);
  return ctx.SL;
}
/** The agents a stream talks about, as a roster: the main agent first, then each other agent as a child of it. */
function rosterOf(events) {
  const ids = ['main']; events.forEach(e => { const id = e.k === 'ask' ? e.q.agent : e.k === 'agent' || e.k === 'state' || e.k === 'tool' || e.k === 'use' ? e.id : null; if (id && !ids.includes(id)) ids.push(id); });
  return ids.map(id => (id === 'main' ? { id, depth: 0, model: 'm' } : { id, parent: 'main', depth: 1, name: id, work: 'code', model: 'm' }));
}
const session = (events, roster) => ({ id: 't', meta: { goalText: '' }, roster: roster || rosterOf(events) });
/** Every kind the reducer handles (local only from the page itself; tally only in a keyframe). */
const KNOWN = new Set('say sys local tool state agent plan verdict req use warm gov ckpt ask answer break compact stream diff goal final steer interrupt refuse more turn layers tally'.split(' '));

test('the golden streams exist', () => { assert.ok(goldens.length >= 2, 'no golden UI stream under ' + GOLDEN); });

for (const f of goldens) {
  test('golden ' + f + ': every kind is known, and the chat model and the world model agree', () => {
    const SL = setup(), evs = read(f), S = session(evs);
    evs.forEach(e => assert.ok(KNOWN.has(e.k), f + ': unknown kind ' + e.k));
    const world = SL.model.newModel(S, { noChat: true }), view = SL.model.newModel(S);
    evs.forEach(e => { SL.model.reduce(world, SL.model.clean(Object.assign({}, e))); SL.model.reduce(view, SL.model.clean(Object.assign({}, e))); });
    const sig = m => plain({ plan: m.plan, planText: m.planText, goal: m.goal, verdict: m.verdict, ckpts: m.ckpts, qs: m.qs.map(q => [q.id, q.answered, q.by]), ag: Object.fromEntries(m.order.map(id => [id, [m.ag[id].state, m.ag[id].life, m.ag[id].rd, m.ag[id].un, m.ag[id].out, m.ag[id].wr, m.ag[id].cost, m.ag[id].layers, m.ag[id].ratios.length]])), ttl: m.ttl, r429: m.r429, retries: m.retries, turn: m.turn });
    assert.deepEqual(sig(view), sig(world));
    const T = SL.calc.totals(world), sum = world.order.reduce((s, id) => s + (typeof world.ag[id].cost === 'number' ? world.ag[id].cost : 0), 0);
    assert.ok(Math.abs(T.cost - sum) < 1e-9, 'cost is the sum of the reported costs');
    const mids = Object.keys(view.mids); mids.forEach(mid => { const ends = evs.some(e => e.k === 'more' && e.mid === mid && e.end); if (ends) view.mids[mid].forEach(en => assert.equal(en.done, true, mid + ' ends')); });
    /* every child of a golden with agent events has a life */
    evs.filter(e => e.k === 'agent').forEach(e => assert.ok(world.ag[e.id] && world.ag[e.id].life, e.id + ' has its life'));
  });
}

test('the roster is a tree in its own order: the main agent first, each child after its parent; "mgr" of an older log is "main"', () => {
  const SL = setup();
  const r = SL.model.cleanRoster([{ id: 'mgr', depth: 0 }, { id: 'a', parent: 'mgr', depth: 1, name: 'a', work: 'research' }, { id: 'b', parent: 'main', depth: 1, name: 'b' }, { id: 'c', parent: 'b', depth: 2, name: 'c', work: 'test' }, { id: 'b', parent: 'main', depth: 1 }]);
  assert.deepEqual(plain(r.map(x => [x.id, x.parent, x.depth])), [['main', '', 0], ['a', 'main', 1], ['b', 'main', 1], ['c', 'b', 2]]);
  const m = SL.model.newModel(session([], r));
  assert.deepEqual(plain(m.order), ['main', 'a', 'b', 'c']);
  assert.deepEqual(plain(SL.model.children(m, 'main')), ['a', 'b']); assert.deepEqual(plain(SL.model.children(m, 'b')), ['c']);
  assert.deepEqual(plain(SL.model.below(m, 'main')), ['a', 'b', 'c']);
  assert.ok(SL.model.cleanRoster([{ id: 'x', parent: 'main', depth: 1 }]).some(x => x.id === 'main'), 'a roster without the main agent gets one');
});

test('agent: each event is the whole record of a child\'s life and replaces the last; an unknown state is closed; a child not in the roster joins under main', () => {
  const SL = setup(), m = SL.model.newModel(session([{ k: 'agent', id: 'cart' }]));
  SL.model.reduce(m, SL.model.clean({ t: 1, k: 'agent', id: 'cart', s: 'running', turns: 1, prompt: 'build the cart', brief: 'you own web/cart', worktree: '/w/cart', commit: 'abc' }));
  assert.equal(SL.model.lifeOf(m.ag.cart, m), 'running'); assert.equal(m.ag.cart.life.prompt, 'build the cart');
  SL.model.reduce(m, SL.model.clean({ t: 2, k: 'agent', id: 'cart', s: 'idle', turns: 1, report: 'done: 3 files', merge: { into: 'main', at: 2, applied: ['a', 'b', 'c'], files: 3 } }));
  const L = m.ag.cart.life;
  assert.equal(L.s, 'idle'); assert.equal(L.report, 'done: 3 files'); assert.equal(L.prompt, '', 'a field the event omits is empty, never "as before"');
  assert.deepEqual(plain(L.merge.applied), ['a', 'b', 'c']); assert.equal(L.merge.files, 3); assert.equal(L.merge.into, 'main');
  SL.model.reduce(m, SL.model.clean({ t: 3, k: 'agent', id: 'cart', s: '<img src=x>' }));
  assert.equal(m.ag.cart.life.s, 'closed');
  SL.model.reduce(m, SL.model.clean({ t: 4, k: 'agent', id: 'late', s: 'queued' }));
  assert.equal(m.ag.late.parent, 'main'); assert.ok(m.order.includes('late')); assert.equal(SL.model.lifeOf(m.ag.late, m), 'queued');
  SL.model.reduce(m, SL.model.clean({ t: 5, k: 'agent', id: 'late', s: 'running' }));
  SL.model.reduce(m, SL.model.clean({ t: 5, k: 'state', id: 'late', s: 'ask', doing: 'asks you' }));
  assert.equal(SL.model.lifeOf(m.ag.late, m), 'waiting', 'a running child that asks is waiting for the person');
  SL.model.reduce(m, SL.model.clean({ t: 6, k: 'agent', id: 'main', s: 'failed' }));
  assert.equal(m.ag.main.life, null, 'the main agent has no agent event');
});

test('a child\'s prose and tool calls go to its own channel, never the conversation; the main agent\'s say is the conversation', () => {
  const SL = setup(), m = SL.model.newModel(session([{ k: 'state', id: 'survey' }]));
  SL.model.reduce(m, SL.model.clean({ t: 1, k: 'say', who: 'main', text: 'I will', stream: true, rate: 240, mid: 'm1' }));
  SL.model.reduce(m, SL.model.clean({ t: 1.2, k: 'stream', id: 'survey', text: 'reading', rate: 240, mid: 'm2' }));
  SL.model.reduce(m, SL.model.clean({ t: 1.3, k: 'more', mid: 'm1', text: ' split it' }));
  SL.model.reduce(m, SL.model.clean({ t: 1.3, k: 'more', mid: 'm2', text: ' the code' }));
  SL.model.reduce(m, SL.model.clean({ t: 1.4, k: 'more', mid: 'nope', text: 'x' }));
  SL.model.reduce(m, SL.model.clean({ t: 1.5, k: 'more', mid: 'm1', text: '', end: true }));
  SL.model.reduce(m, SL.model.clean({ t: 2, k: 'tool', id: 'survey', name: 'Read', arg: 'a.go', out: '10 lines', ok: true }));
  const say = m.chan.main.find(e => e.k === 'say');
  assert.equal(say.text, 'I will split it'); assert.equal(say.done, true);
  assert.equal(m.streams.survey.text, 'reading the code');
  assert.deepEqual(plain(m.chan.survey.map(e => [e.k, e.text || e.name])), [['stream', 'reading the code'], ['tool', 'Read']]);
  assert.equal(m.chan.main.filter(e => e.k === 'stream' || e.k === 'tool').length, 0, 'nothing of the child is in the conversation');
  SL.model.reduce(m, SL.model.clean({ t: 3, k: 'say', who: 'mgr', text: 'an older log' }));
  assert.equal(m.chan.main.filter(e => e.k === 'say').length, 2, '"mgr" of an older log is the main agent');
});

test('the Agent tool rows carry the child they start; a child\'s start row of the conversation is marked', () => {
  const SL = setup(), m = SL.model.newModel(session([], [{ id: 'main', depth: 0 }, { id: 'cat', parent: 'main', depth: 1, name: 'cat' }, { id: 'tests', parent: 'cat', depth: 2, name: 'tests' }]));
  SL.model.reduce(m, SL.model.clean({ t: 1, k: 'tool', id: 'main', name: 'Agent', arg: 'spawn cat (code)', out: 'started', ok: true }));
  SL.model.reduce(m, SL.model.clean({ t: 1, k: 'tool', id: 'main', name: 'Agent', arg: 'wait cat', out: '', ok: true }));
  SL.model.reduce(m, SL.model.clean({ t: 2, k: 'tool', id: 'cat', name: 'Agent', arg: 'spawn tests (test)', out: '', ok: true }));
  SL.model.reduce(m, SL.model.clean({ t: 2, k: 'sys', ch: 'main', glyph: '+', text: 'started tests (test, m) for cat', ag: 'tests' }));
  SL.model.reduce(m, SL.model.clean({ t: 3, k: 'sys', ch: 'main', glyph: '✓', text: 'tests finished', ag: 'tests' }));
  assert.deepEqual(plain(m.chan.main.filter(e => e.k === 'tool').map(e => e.spawn)), ['cat', '']);
  assert.equal(m.chan.cat[0].spawn, 'tests');
  assert.deepEqual(plain(m.chan.main.filter(e => e.k === 'sys').map(e => e.start)), [true, false]);
  assert.equal(SL.model.spawnName('Bash', 'spawn x'), ''); assert.equal(SL.model.spawnName('Agent', 'send x'), '');
});

test('plan, verdict, goal, ckpt, answer, turn: the additive fields', () => {
  const SL = setup(), m = SL.model.newModel(session([{ k: 'state', id: 'fe-1' }]));
  SL.model.reduce(m, { t: 0, k: 'plan', steps: ['a', 'b', 'c'], st: ['done', 'doing', 'pending'] });
  assert.deepEqual(plain(m.planText), ['a', 'b', 'c']); assert.deepEqual(plain(m.plan), ['done', 'act', 'pending']);
  SL.model.reduce(m, { t: 0, k: 'verdict', text: 'not yet: x', kind: 'continue', left: ['tests pass'] });
  assert.equal(m.verdictKind, 'continue'); assert.deepEqual(plain(m.left), ['tests pass']);
  SL.model.reduce(m, { t: 0, k: 'goal', s: 'paused', objective: 'O', turns: 3, max: 20, paused: 'you paused it' });
  assert.equal(m.goal.state, 'paused'); assert.equal(m.goal.turns, 3); assert.equal(m.goal.paused, 'you paused it');
  SL.model.reduce(m, { t: 1, k: 'goal', s: 'active', objective: 'O', turns: 4, max: 20 });
  assert.equal(m.goal.paused, '');
  SL.model.reduce(m, { t: 1, k: 'ckpt', cid: 'c07', ts: '10:00:00', files: 0, note: 'turn', skipped: true });
  SL.model.reduce(m, { t: 2, k: 'ckpt', cid: 'c07', ts: '10:00:00', files: 2, note: 'turn', skipped: false, agents: ['fe-1'], add: 3, del: 1, at: 5 });
  assert.equal(m.ckpts.length, 1); assert.equal(m.ckpts[0].files, 2); assert.equal(m.ckpts[0].skipped, false); assert.deepEqual(plain(m.ckpts[0].agents), ['fe-1']);
  SL.model.reduce(m, { t: 3, k: 'ask', q: { id: 'q1', agent: 'fe-1', cmd: 'npm i', why: 'w', what: 'this command' } });
  assert.equal(SL.calc.openQuestion(m).id, 'q1'); assert.equal(m.chan['fe-1'].filter(e => e.k === 'ask').length, 1, 'the question is a row of the asking child\'s transcript');
  SL.model.reduce(m, { t: 4, k: 'answer', qid: 'q1', choice: 3, by: 'timeout' });
  assert.equal(SL.calc.openQuestion(m), null); assert.equal(m.qs[0].by, 'timeout');
  SL.model.reduce(m, { t: 5, k: 'final' }); assert.ok(m.final); assert.equal(SL.calc.turnRunning(m), false);
  SL.model.reduce(m, { t: 6, k: 'turn', s: 'start' }); assert.equal(m.final, null); assert.equal(SL.calc.turnRunning(m), true);
  SL.model.reduce(m, { t: 7, k: 'turn', s: 'end' }); assert.equal(SL.calc.turnRunning(m), false);
});

test('use, warm, gov, layers: counters and costs; a subtree costs what its agents cost', () => {
  const SL = setup(), m = SL.model.newModel(session([], [{ id: 'main', depth: 0 }, { id: 'a', parent: 'main', depth: 1 }, { id: 'b', parent: 'a', depth: 2 }]));
  SL.model.reduce(m, { t: 1, k: 'use', id: 'a', rd: 900, un: 100, out: 50, wr: 100, cost: 0.25, saved: 0.1 });
  SL.model.reduce(m, { t: 1, k: 'use', id: 'b', rd: 0, un: 100, out: 5, wr: 0, cost: 0.05, saved: 0 });
  SL.model.reduce(m, { t: 1, k: 'use', id: 'main', rd: 0, un: 100, out: 5, wr: 0, cost: 1, saved: 0 });
  const c = SL.calc.agent(m.ag.a); assert.equal(c.cost, 0.25); assert.equal(c.saved, 0.1); assert.equal(c.wr, 100); assert.equal(c.pct, 90);
  assert.ok(Math.abs(SL.calc.subtree(m, 'a').cost - 0.3) < 1e-9); assert.ok(Math.abs(SL.calc.totals(m).cost - 1.3) < 1e-9);
  SL.model.reduce(m, { t: 2, k: 'warm', ttl: 300 }); assert.equal(m.ttl, 300); assert.equal(SL.calc.warmLeft(m, 12), 290);
  SL.model.reduce(m, { t: 2, k: 'gov', rpm: 40, r429: 2, retries: 3 }); assert.equal(m.r429, 2); assert.equal(m.retries, 3);
  SL.model.reduce(m, { t: 2, k: 'layers', id: 'a', toks: [1, 2, 3, 4, 5, 6] }); assert.deepEqual(plain(m.ag.a.layers), [1, 2, 3, 4, 5, 6]);
});

test('compact: the moment the planner decided at (warm or cold) and the mode are kept with the compaction, in the agent\'s channel and for the Cache page; anything else is dropped', () => {
  const SL = setup(), m = SL.model.newModel(session([{ k: 'state', id: 'be-1' }]));
  SL.model.reduce(m, { t: 1, k: 'compact', id: 'be-1', from: 9000, to: 1000, pct: -89, moment: 'cold', mode: 'fork' });
  SL.model.reduce(m, { t: 2, k: 'compact', id: 'be-1', from: 8000, to: 900, pct: -89, moment: 'warm', mode: 'mask' });
  SL.model.reduce(m, { t: 3, k: 'compact', id: 'be-1', from: 7000, to: 800, pct: -89, mode: 'emergency' });
  SL.model.reduce(m, { t: 4, k: 'compact', id: 'be-1', from: 6000, to: 700, pct: -88, moment: '<img src=x>', mode: '<img src=x>' });
  SL.model.reduce(m, { t: 5, k: 'compact', id: 'be-1', from: 5000, to: 600, pct: -88 });
  const moments = ['cold', 'warm', '', '', ''], modes = ['fork', 'mask', 'emergency', '', ''];
  assert.deepEqual(plain(m.compactions.map(c => c.moment)), moments); assert.deepEqual(plain(m.compactions.map(c => c.mode)), modes);
  assert.deepEqual(plain(m.chan['be-1'].filter(e => e.k === 'compact').map(e => e.moment)), moments);
  assert.deepEqual(plain(m.chan['be-1'].filter(e => e.k === 'compact').map(e => e.mode)), modes);
  SL.model.reduce(m, { t: 6, k: 'compact', id: 'main', from: 5000, to: 600, pct: -88 });
  assert.equal(m.chan.main.filter(e => e.k === 'compact').length, 1, 'the main agent\'s is a row of the conversation');
  // hit_worth must ride through the reducer into both outputs: the render helpers receive what reduce kept, so a dropped field would
  // show the free-rewrite note the server said was not worth it. An event without the field keeps the field absent (older events).
  SL.model.reduce(m, { t: 7, k: 'compact', id: 'be-1', from: 9000, to: 1000, pct: -89, moment: 'cold', mode: 'fork', hit_worth: false });
  const last = m.compactions[m.compactions.length - 1];
  assert.equal(last.hit_worth, false, 'the Cache page\'s entry keeps the worth');
  const row = m.chan['be-1'].filter(e => e.k === 'compact').slice(-1)[0];
  assert.equal(row.hit_worth, false, 'the conversation row keeps the worth');
  assert.equal(SL.calc.compactNote(last, false), 'fork compaction', 'the note the row earns says how it folded, not that it was free');
  assert.equal('hit_worth' in m.compactions[0], false, 'an event without the field leaves the field absent');
});

test('compactNote: a compaction says its price only when the planner decided on its moment; one nobody planned says how it was made, or nothing', () => {
  const SL = setup(), note = (c, long) => SL.calc.compactNote(c, long);
  assert.equal(note({ moment: 'cold' }, false), 'cache rewritten while cold: free');
  assert.equal(note({ moment: 'cold' }, true), 'the cache was cold, so the rewrite cost nothing extra');
  assert.equal(note({ moment: 'warm' }, false), 'a declared, priced rebase');
  assert.equal(note({ moment: 'warm' }, true), 'the cache was warm: a declared, priced rebase');
  assert.equal(note({ moment: 'warm', mode: 'fork' }, false), 'a declared, priced rebase', 'a known moment is the whole note');
  // A cold rewrite of a negligible cache (a ~2% hit) is noise: it says how the thread was folded, not that the rewrite was free.
  for (const long of [false, true]) {
    assert.equal(note({ moment: 'cold', hit_worth: false, mode: 'fork' }, long), 'fork compaction');
    assert.equal(note({ moment: 'cold', hit_worth: false, mode: 'mask' }, long), 'mask compaction');
    assert.equal(note({ moment: 'cold', hit_worth: false }, long), '', 'no mode to say when the hit was negligible');
  }
  assert.equal(note({ moment: 'cold', hit_worth: true }, false), 'cache rewritten while cold: free', 'a meaningful hit still claims the free rewrite');
  for (const long of [false, true]) {
    assert.equal(note({ moment: '', mode: 'emergency' }, long), 'emergency compaction');
    assert.equal(note({ mode: 'mask' }, long), 'mask compaction');
    assert.equal(note({ mode: 'fork' }, long), 'fork compaction');
    for (const c of [{}, { moment: '', mode: '' }, { moment: 'lukewarm', mode: 'both' }, { moment: 7, mode: '<img src=x>' }, null, undefined]) {
      assert.equal(note(c, long), '', 'no claim of a price or a rebase for ' + JSON.stringify(c));
    }
  }
});

test('req: the mark of a request (a new epoch, a rebase) is kept beside its ratio for the Cache page, bounded with it; anything else is no mark', () => {
  const SL = setup(), m = SL.model.newModel(session([{ k: 'state', id: 'be-1' }])), A = m.ag['be-1'];
  [[0.9, undefined], [0.1, 'epoch'], [0.95, ''], [0.2, 'rebase'], [0.9, '<img src=x>'], [0.9, 7]].forEach(([ratio, mark], i) => SL.model.reduce(m, { t: i, k: 'req', id: 'be-1', ratio, mark }));
  assert.deepEqual(plain(A.rmarks), ['', 'epoch', '', 'rebase', '', '']); assert.equal(A.rmarks.length, A.ratios.length);
  for (let i = 0; i < 700; i++) SL.model.reduce(m, { t: 10 + i, k: 'req', id: 'be-1', ratio: 0.9, mark: i % 100 === 0 ? 'epoch' : undefined, hist: true });
  assert.equal(A.ratios.length, 400); assert.equal(A.rmarks.length, 400); assert.equal(A.nreq, 706);
  assert.equal(A.rmarks.filter(x => x).length, 4, 'the marks that stay are those of the requests that stay (the series is cut at its oldest end, both together)');
});

test('sys: the rows of the feed-style events are rows of the conversation, bounded like any other', () => {
  const SL = setup(), m = SL.model.newModel(session([{ k: 'state', id: 'be-1' }]));
  SL.model.reduce(m, SL.model.clean({ t: 1, k: 'sys', ch: 'main', glyph: '⚠', text: 'budget nearly spent' }));
  SL.model.reduce(m, SL.model.clean({ t: 2, k: 'sys', ch: 'mgr', glyph: '↺', text: 'be-1 merged into main', ag: 'be-1' }));
  assert.deepEqual(plain(m.chan.main.map(e => [e.k, e.glyph, e.ag || ''])), [['sys', '⚠', ''], ['sys', '↺', 'be-1']]);
  for (let i = 0; i < SL.model.CHAN_CAP + 700; i++) SL.model.reduce(m, { t: 3 + i, k: 'sys', ch: 'main', glyph: '✓', text: 'background job j' + i + ' finished: make' });
  assert.ok(m.chan.main.length <= SL.model.CHAN_CAP, 'the channel holds ' + m.chan.main.length);
  assert.ok(m.folded.main >= 500, 'the rows that left are counted');
});

test('the reducer counts what its bounded lists let go, and a tally adds what a keyframe stands for', () => {
  const SL = setup(), m = SL.model.newModel(session([{ k: 'state', id: 'be-1' }]));
  for (let i = 0; i < 600; i++) SL.model.reduce(m, { t: i, k: 'break', id: 'be-1', kind: 'low_hit', read: 0, expected: 10, why: 'w', quiet: i % 2 === 0 });
  for (let i = 0; i < 520; i++) SL.model.reduce(m, { t: i, k: 'compact', id: 'be-1', from: 10, to: 1, pct: -90 });
  SL.model.reduce(m, { t: 700, k: 'tally', breaks: 40, loud: 10, compacts: 7 });
  const c = SL.calc.counts(m);
  assert.equal(c.anomalies, 640); assert.equal(c.loud, 310); assert.equal(c.compactions, 527);
  assert.equal(c.kept.anomalies, 500); assert.equal(c.kept.compactions, 500);
});

test('addAgent adds a child to a running model once, and moves it where the roster puts it', () => {
  const SL = setup(), m = SL.model.newModel(session([]));
  SL.model.addAgent(m, { id: 'c', parent: 'main', depth: 1, name: 'c', work: 'code', model: 'x', spawn: 4 });
  SL.model.addAgent(m, { id: 'c', parent: 'main', depth: 1, name: 'c', work: 'code', model: 'x', spawn: 4 });
  assert.deepEqual(plain(m.order), ['main', 'c']); assert.ok(Array.isArray(m.chan.c));
  SL.model.addAgent(m, { id: 'd', parent: 'c', depth: 2, name: 'd', work: 'test', model: 'x' });
  assert.equal(m.ag.d.parent, 'c'); assert.equal(m.ag.d.depth, 2);
  SL.model.reduce(m, { t: 5, k: 'state', id: 'c', s: 'edit', doing: 'Edit a.go' }); assert.equal(m.ag.c.state, 'edit');
  assert.equal(SL.calc.active(m), 1, 'a child seen at work is running');
});

test('a fork counts once in the spend of every session: what it carried from its source is the source’s', () => {
  const SL = setup(), sess = (id, evs) => { const S = { id, meta: { goalText: '', budget: 0 }, roster: [{ id: 'main', depth: 0, model: 'm' }] }; S.wm = SL.model.newModel(S, { noChat: true }); evs.forEach(e => SL.model.reduce(S.wm, SL.model.clean(Object.assign({}, e)))); return S; };
  const source = sess('a', [{ k: 'use', id: 'main', t: 1, rd: 0, un: 100, out: 10, cost: 1 }]);
  const fork = sess('b', [{ k: 'use', id: 'main', t: 1, rd: 0, un: 80, out: 8, cost: 0.6 }, { k: 'say', who: 'sys', t: 2, glyph: '⑂', origin: true, text: 'A fork of a.', carried: 0.6 },
    { k: 'use', id: 'main', t: 3, rd: 0, un: 120, out: 12, cost: 0.85 }]);
  const rewound = sess('c', [{ k: 'use', id: 'main', t: 1, rd: 0, un: 80, out: 8, cost: 0.5 }, { k: 'say', who: 'sys', t: 2, glyph: '⑂', origin: true, text: 'Rewound to before “x”.' }]);
  const r = SL.calc.pageSpend([source, fork, rewound]);
  assert.ok(Math.abs(r.spent - (1 + 0.25 + 0.5)) < 1e-9, 'spent ' + r.spent + ': the fork adds what it spent after the fork, a rewind all it has');
  assert.ok(Math.abs(r.carried - 0.6) < 1e-9);
  assert.equal(SL.calc.totals(fork.wm).cost, 0.85, 'the fork’s own figure still includes what it carried');
});

test('a fork whose source was rewound still leaves out what it carried; one whose source was closed counts all it has', () => {
  const SL = setup(), sess = (id, sid, evs) => { const S = { id, sid, meta: { goalText: '', budget: 0 }, roster: [{ id: 'main', depth: 0, model: 'm' }] }; S.wm = SL.model.newModel(S, { noChat: true }); evs.forEach(e => SL.model.reduce(S.wm, SL.model.clean(Object.assign({}, e)))); return S; };
  const fork = sess('b', 's-fork', [{ k: 'use', id: 'main', t: 1, rd: 0, un: 80, out: 8, cost: 0.6 }, { k: 'say', who: 'sys', t: 2, glyph: '⑂', origin: true, text: 'A fork of a.', carried: 0.6, carriedFrom: 's-old' },
    { k: 'use', id: 'main', t: 3, rd: 0, un: 120, out: 12, cost: 0.85 }]);
  // the source, rewound to a point after the fork's: the session it goes on in runs the same log up to there, and counts it
  const rewound = sess('a', 's-new', [{ k: 'use', id: 'main', t: 1, rd: 0, un: 100, out: 10, cost: 0.8 }, { k: 'say', who: 'sys', t: 2, glyph: '⑂', origin: true, text: 'Rewound to before “x”.', continues: 's-old' }]);
  let r = SL.calc.pageSpend([rewound, fork]);
  assert.ok(Math.abs(r.spent - (0.8 + 0.25)) < 1e-9, 'spent ' + r.spent + ': the rewound source counts what came before the fork, once');
  assert.ok(Math.abs(r.carried - 0.6) < 1e-9);
  // the source closed: nothing on the page counts what the fork carried, so the fork counts it
  r = SL.calc.pageSpend([fork]);
  assert.ok(Math.abs(r.spent - 0.85) < 1e-9, 'spent ' + r.spent + ': with its source gone the fork counts all it has');
  assert.equal(r.carried, 0);
  const source = sess('a', 's-old', [{ k: 'use', id: 'main', t: 1, rd: 0, un: 100, out: 10, cost: 1 }]);
  r = SL.calc.pageSpend([source, fork]);
  assert.ok(Math.abs(r.spent - 1.25) < 1e-9, 'spent ' + r.spent + ': the source still runs the log the fork copied');
});

test('a running call that ends refused, or saving a memory note, is counted like a call that arrived whole', () => {
  const SL = setup(), m = SL.model.newModel(session([]));
  SL.model.reduce(m, SL.model.clean({ t: 1, k: 'tool', id: 'main', name: 'Bash', arg: 'rm -rf /', tid: 'c1', running: true }));
  SL.model.reduce(m, SL.model.clean({ t: 1, k: 'tool', id: 'main', name: 'memory', arg: 'save', tid: 'c2', running: true }));
  assert.equal(m.refused, 0); assert.equal(m.mem, 0);
  SL.model.reduce(m, SL.model.clean({ t: 2, k: 'tool', id: 'main', name: 'Bash', arg: 'rm -rf /', tid: 'c1', ok: false, refused: true, reason: 'denied' }));
  SL.model.reduce(m, SL.model.clean({ t: 2, k: 'tool', id: 'main', name: 'memory', arg: 'save', tid: 'c2', out: 'saved', mem: true }));
  assert.equal(m.refused, 1, 'the refusal is counted'); assert.equal(m.mem, 1, 'the memory note is counted');
  const whole = SL.model.newModel(session([]));
  SL.model.reduce(whole, SL.model.clean({ t: 2, k: 'tool', id: 'main', name: 'Bash', arg: 'x', ok: false, refused: true }));
  SL.model.reduce(whole, SL.model.clean({ t: 2, k: 'tool', id: 'main', name: 'memory', arg: 'save', mem: true }));
  assert.equal(whole.refused, m.refused); assert.equal(whole.mem, m.mem);
});

test('the end of a running call bumps the entry revision each time: a second log holding the entry draws it too', () => {
  const SL = setup(), m = SL.model.newModel(session([]));
  SL.model.reduce(m, SL.model.clean({ t: 1, k: 'tool', id: 'main', name: 'Bash', arg: 'go test', tid: 'c1', running: true }));
  const e = m.running.find(r => r.tid === 'c1').e;
  assert.equal(e.dirty, undefined, 'the shared dirty flag is gone');
  assert.equal(e.rev, undefined, 'a running call has no revision yet');
  const seen = 0;
  SL.model.reduce(m, SL.model.clean({ t: 2, k: 'tool', id: 'main', name: 'Bash', arg: 'go test', tid: 'c1', out: 'ok', ok: true }));
  assert.equal(e.rev, 1, 'the end of the call bumps the revision'); assert.equal(e.running, undefined);
  assert.equal(m.running.length, 0, 'the running record is dropped once the call ends');
});

test('the end of a running call filters its images like the append path: a non-hex entry never reaches the entry', () => {
  const SL = setup(), m = SL.model.newModel(session([]));
  SL.model.reduce(m, SL.model.clean({ t: 1, k: 'tool', id: 'main', name: 'Bash', arg: 'screenshot', tid: 'c1', running: true }));
  const e = m.running.find(r => r.tid === 'c1').e;
  const hex = 'a'.repeat(64);
  // the completion carries one valid reference, one that is not a 64-char lowercase hex blob, and a non-string: only the
  // valid one is stored, as on the append path
  SL.model.reduce(m, SL.model.clean({ t: 2, k: 'tool', id: 'main', name: 'Bash', arg: 'screenshot', tid: 'c1', out: 'ok', ok: true, images: [hex, '../etc/passwd', 42] }));
  assert.deepEqual(e.images, [hex], 'only the valid hex reference is stored on the in-place path too');
  // an unbounded list is capped at 8, as on the append path
  const SL2 = setup(), m2 = SL2.model.newModel(session([]));
  SL2.model.reduce(m2, SL2.model.clean({ t: 1, k: 'tool', id: 'main', name: 'Bash', arg: 'screenshot', tid: 'c2', running: true }));
  const e2 = m2.running.find(r => r.tid === 'c2').e;
  const many = Array.from({ length: 12 }, () => 'b'.repeat(64));
  SL2.model.reduce(m2, SL2.model.clean({ t: 2, k: 'tool', id: 'main', name: 'Bash', arg: 'screenshot', tid: 'c2', out: 'ok', ok: true, images: many }));
  assert.equal(e2.images.length, 8, 'the in-place completion caps the pictures at 8');
});

test('a running call whose row was trimmed from the channel still shows its result: the completion appends as an ordinary row', () => {
  const SL = setup(), m = SL.model.newModel(session([]));
  const cap = SL.model.CHAN_CAP;
  // a running call starts on an otherwise empty channel: its row is the oldest entry, and m.running holds its record
  SL.model.reduce(m, SL.model.clean({ t: 1, k: 'tool', id: 'main', name: 'Bash', arg: 'long job', tid: 't1', running: true }));
  assert.equal(m.running.length, 1, 'the running call has its record');
  // rows keep coming: the channel grows past its cap and folds its oldest 500 entries, the running call's row among them
  for (let i = 0; i < cap; i++) SL.model.reduce(m, SL.model.clean({ t: 2 + i, k: 'sys', text: 'filler ' + i }));
  assert.ok(!m.chan.main.includes(m.running[0].e), 'the running call\'s entry is no longer in the channel');
  // the call was counted when it started: one call counts once
  const stepsAtStart = m.steps, callsAtStart = m.ag.main.calls;
  assert.equal(stepsAtStart, 1); assert.equal(callsAtStart, 1);
  // the call ends: its result must still reach the conversation as an ordinary row, not update a detached entry
  SL.model.reduce(m, SL.model.clean({ t: cap + 3, k: 'tool', id: 'main', name: 'Bash', arg: 'long job', tid: 't1', out: 'done', ok: true }));
  assert.equal(m.running.length, 0, 'the running record is gone');
  const e = m.chan.main[m.chan.main.length - 1];
  assert.equal(e.k, 'tool'); assert.equal(e.name, 'Bash'); assert.equal(e.out, 'done'); assert.ok(e.ok !== false, 'the result is shown');
  assert.equal(e.tid, 't1');
  assert.equal(m.steps, stepsAtStart, 'the trimmed completion does not count the call a second time');
  assert.equal(m.ag.main.calls, callsAtStart, 'the trimmed completion does not count the call a second time');
});
