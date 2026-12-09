// chat-steps.test.mjs: the conversation with the main agent stays a conversation on the shipped page (84-ui-chat.js). The steps of the
// work between two messages (the main agent's tool calls, the harness's lines about the work) are one collapsed line that says how many
// there are and which tools ran, and opens on a click; a single step keeps its own row; /verbose opens every group. A page (Settings,
// Tools...) covers the conversation without unmounting it, and the conversation comes back as it was. A burst of child agents' lines says
// how many children it is about, and the row that counts the notices the rate limit held back opens to list them.
import test from 'node:test';
import assert from 'node:assert/strict';
import { boot, FakeEvent } from './pagedom.mjs';

const txt = el => (el ? el.textContent : '').replace(/\s+/g, ' ').trim();

test('the steps between two messages are one collapsed line that opens, and a single step keeps its own row', async () => {
  const L = await boot(), S = L.SL.sessions.active;
  await L.event('say', { who: 'you', text: 'add pagination' });
  await L.event('say', { who: 'main', text: 'Looking at the handler first.', stream: false });
  await L.event('tool', { id: 'main', name: 'Read', arg: 'api/catalog.go' });
  await L.event('tool', { id: 'main', name: 'Read', arg: 'api/catalog_test.go' });
  await L.event('tool', { id: 'main', name: 'Bash', arg: 'go test ./api/...' });
  await L.event('say', { who: 'main', text: 'The handler pages now.', stream: false });
  await L.event('tool', { id: 'main', name: 'Edit', arg: 'docs/api.md' });
  await L.event('say', { who: 'main', text: 'Done.', stream: false });
  await L.step(5);
  const groups = L.doc.querySelectorAll('#talk .agrp');
  assert.ok(groups.length >= 2, 'the steps are grouped');
  const many = groups.find(g => /Bash/.test(txt(g.querySelector('.agrp-h'))) && /Read/.test(txt(g.querySelector('.agrp-h'))));
  assert.ok(many, 'one group holds the three steps');
  assert.equal(many.classList.contains('one'), false);
  assert.match(txt(many.querySelector('.agrp-h')), /^› ?3 steps ?Read 2 · Bash/, 'it says how many steps and which tools');
  assert.equal(many.classList.contains('open'), false, 'closed');
  assert.equal(many.querySelectorAll('.agrp-b .msg.tool').length, 3, 'its rows are kept inside it');
  many.querySelector('.agrp-h').click(); await L.step(0.1);
  assert.equal(many.classList.contains('open'), true, 'a click opens it');
  assert.equal(many.querySelector('.agrp-h').getAttribute('aria-expanded'), 'true');
  const one = groups.find(g => /docs\/api\.md/.test(txt(g)));
  assert.ok(one && one.classList.contains('one'), 'a single step is its own row');
  const oh = one.querySelector('.agrp-h');
  assert.match(oh.getAttribute('aria-label') + ' ' + oh.title, /^1 step of the work/, 'one step is one step, to a screen reader too');
  assert.doesNotMatch(oh.getAttribute('aria-label') + ' ' + oh.title + ' ' + txt(oh), /\b1 steps\b/);
  /* the agent's messages and the person's are rows of the conversation, never inside a group */
  for (const m of L.doc.querySelectorAll('#talk .msg.say, #talk .msg.you')) assert.equal(m.closest('.agrp'), null);
  assert.equal(L.doc.querySelectorAll('#talk .msg.say').length, 3);
  /* /verbose opens every group, but one the person closed stays closed */
  many.querySelector('.agrp-h').click(); await L.step(0.1);
  S.ui.verbose = true; S.touch(); await L.step(0.1);
  for (const g of L.doc.querySelectorAll('#talk .agrp')) if (/Read/.test(txt(g.querySelector('.agrp-h')))) assert.equal(g.classList.contains('open'), false, 'a group the person closed stays closed');
  assert.deepEqual(L.errors, []);
});

test('a page covers the conversation and gives it back as it was: its rows, its draft and the side panel stay', async () => {
  const L = await boot(), SL = L.SL, app = L.$('#app');
  await L.event('say', { who: 'main', text: 'Hello there.', stream: false }); await L.step(2);
  await L.type('half a thought');
  assert.equal(app.dataset.pv, 'chat'); assert.equal(L.$('#topBack').hidden, true);
  SL.views.show('settings'); await L.step(0.1);
  assert.equal(app.dataset.pv, 'page', 'a page covers the conversation'); assert.equal(L.$('#topBack').hidden, false, 'with a way back');
  assert.ok(L.$('#talk .msg.say'), 'the conversation is still mounted under it');
  L.$('#topBack').click(); await L.step(0.1);
  assert.equal(app.dataset.pv, 'chat'); assert.equal(L.$('#input').value, 'half a thought', 'the draft is where it was');
  assert.match(txt(L.$('#talk')), /Hello there\./);
  assert.deepEqual(L.errors, []);
});

test('the main agent\'s spawn row stands for the child\'s card; its send and wait rows stay steps', async () => {
  const roster = [{ id: 'main', depth: 0, model: 'm' }, { id: 'cart', parent: 'main', depth: 1, name: 'cart', work: 'code', model: 'm' }];
  const L = await boot({ route: (m, p) => p === '/api/sessions/a/snapshot' ? { tab: { id: 'a', sid: 's-a', name: 'a', cwd: '/p/a', gen: 1, order: 0 }, gen: 1, seq: 3, now: 10, meta: { model: 'm', mode: 'default' }, roster, keyframe: [],
    events: [{ seq: 1, t: 1, k: 'tool', id: 'main', name: 'Agent', arg: 'spawn cart (code)', out: 'started', ok: true }, { seq: 2, t: 1.1, k: 'sys', ch: 'main', glyph: '+', text: 'started cart (code, m)', ag: 'cart' }, { seq: 3, t: 2, k: 'tool', id: 'main', name: 'Agent', arg: 'wait cart', out: '', ok: true }], hist: [], questions: [] } : undefined });
  await L.step(3);
  assert.equal(L.doc.querySelectorAll('#talk .acard[data-agent="cart"]').length, 1, 'one card, though two rows stand for it');
  assert.equal(L.doc.querySelectorAll('#talk .msg.tool').length, 1, 'the wait row is a step');
  assert.match(txt(L.$('#talk .msg.tool')), /Agent ?wait cart/);
  assert.deepEqual(L.errors, []);
});

test('the line a turn ends on says how long that turn ran and the tool calls of every agent, and keeps them when later turns end', async () => {
  const L = await boot({ two: true });
  let seq = 50; const at = (t, k, f) => L.frame('ev', { tab: 'a', ev: Object.assign({ seq: ++seq, t, k }, f) });
  await at(20, 'turn', { s: 'start' }); await at(21, 'tool', { id: 'main', name: 'Read', arg: 'a.go' }); await at(22, 'tool', { id: 'main', name: 'Bash', arg: 'go test' });
  await at(23, 'tool', { id: 'w1', name: 'Read', arg: 'c.go' });
  await at(25, 'final', {}); await at(25, 'turn', { s: 'end' });
  await at(100, 'turn', { s: 'start' }); await at(101, 'tool', { id: 'main', name: 'Read', arg: 'b.go' });
  await at(190, 'final', {}); await at(190, 'turn', { s: 'end' });
  await at(200, 'turn', { s: 'start' }); await at(203, 'final', {}); await at(203, 'turn', { s: 'end' });
  await L.step(210); await L.settle();
  const lines = () => Array.from(L.doc.querySelectorAll('#talk .msg.final')).map(txt);
  const want = ['5s · 3 tool calls', '1m30s · 1 tool call', '3s'];   /* a child's call counts; a turn with none says nothing of tools */
  assert.deepEqual(lines().map(x => x.replace(/ · \$.*$/, '')), want);
  L.SL.act.switchSession('b'); await L.step(0.1); L.SL.act.switchSession('a'); await L.step(0.1); await L.settle();
  assert.deepEqual(lines().map(x => x.replace(/ · \$.*$/, '')), want, 'drawn again, the lines say the same');
});

test('the row that counts the notices the rate limit held back opens to list each of them, as text', async () => {
  const L = await boot();
  await L.event('say', { who: 'you', text: 'go' });
  await L.event('sys', { ch: 'main', glyph: '◇', text: '3 more notices', more: [
    { glyph: '⚠', text: 'compaction rejected (stale) · the thread moved', ag: 'be-1' },
    { glyph: '✓', text: 'background job j1 finished: make · 2 s', ag: 'fe-1' },
    { glyph: '◇', text: '<img src=x onerror=alert(1)>' }] });
  await L.step(1);
  const row = L.doc.querySelector('#talk .msg.sys.smore');
  assert.ok(row, 'the counting row is drawn');
  const sum = row.querySelector('details summary');
  assert.equal(txt(sum), '3 more notices');
  const items = row.querySelectorAll('details li').map(li => [txt(li.querySelector('.sg')), txt(li.querySelectorAll('span')[1])]);
  assert.deepEqual(items, [['⚠', 'be-1 compaction rejected (stale) · the thread moved'], ['✓', 'fe-1 background job j1 finished: make · 2 s'], ['◇', '<img src=x onerror=alert(1)>']], 'each held notice, with its agent, as text');
  assert.equal(row.querySelector('img'), null);
  assert.deepEqual(L.errors, []);
});

test('a burst of child agents\' ends and merges is one line that says how many children and names the first ones', async () => {
  const L = await boot(), kids = ['c1', 'c2', 'c3', 'c4', 'c5'];
  await L.frame('roster', { tab: 'a', v: 2, roster: [{ id: 'main', depth: 0, model: 'm', spawn: 0 }].concat(kids.map(id => ({ id, parent: 'main', depth: 1, name: id, work: 'code', model: 'm', spawn: 1 }))) });
  await L.event('say', { who: 'you', text: 'fan out' });
  for (const id of kids) {
    await L.event('sys', { ch: 'main', glyph: '✓', text: id + ' finished · done', ag: id });
    await L.event('sys', { ch: 'main', glyph: '▸', text: 'merged 1 file of ' + id + ' into main · ' + id + '.go', ag: id });
  }
  await L.step(1);
  const g = L.doc.querySelectorAll('#talk .agrp').find(x => /updates/.test(txt(x.querySelector('.agrp-h'))));
  assert.ok(g, 'the lines are one group');
  assert.match(txt(g.querySelector('.agrp-h')), /10 updates of 5 child agents: c1, c2, c3 and 2 more/);
  assert.equal(g.querySelectorAll('.agrp-b .msg.sys').length, 10, 'it opens to every line');
  assert.deepEqual(L.errors, []);
});

test('a running call that finishes refused inside a collapsed group shows the refusal in the group header, without a rebuild', async () => {
  const L = await boot();
  await L.event('say', { who: 'you', text: 'go' });
  await L.event('tool', { id: 'main', name: 'Bash', arg: 'rm -rf /', tid: 'c1', running: true });
  await L.event('tool', { id: 'main', name: 'Read', arg: 'a.go', tid: 'c2', running: true });
  await L.step(5);
  const groups = L.doc.querySelectorAll('#talk .agrp');
  const g = Array.from(groups).find(x => /Bash/.test(txt(x.querySelector('.agrp-h'))));
  assert.ok(g, 'the two running steps are one group');
  assert.equal(g.classList.contains('open'), false, 'collapsed');
  assert.doesNotMatch(txt(g.querySelector('.agrp-h')), /refused/);
  /* the refusal arrives as the end of the running call: the group's cached count and its header follow it */
  await L.event('tool', { id: 'main', name: 'Bash', arg: 'rm -rf /', tid: 'c1', out: '', ok: false, refused: true, reason: 'dangerous' });
  await L.step(0.1);
  assert.match(txt(g.querySelector('.agrp-h')), /1 refused/, 'the collapsed group says the refusal');
  assert.match(txt(g), /refused: dangerous/, 'the row itself shows it too');
  assert.deepEqual(L.errors, []);
});

/** A controlled Date: the page's agoAt reads Date.now(), so the test moves time by setting the clock instead of waiting. */
function clockedDate(start) {
  const Real = Date; let now = start;
  class D extends Real {
    constructor(...a) { super(...(a.length ? a : [now])); }
    static now() { return now; }
  }
  D.set = v => { now = v; };
  return D;
}

test('a row left open says when it happened when the pointer reaches it, not only when it was drawn', async () => {
  const T = Date.now(), D = clockedDate(T);
  const L = await boot({ globals: { Date: D } });
  // a history row carries its real time (at), the path agoAt reads for a row that is not "just now" by the session clock
  await L.event('say', { who: 'you', text: 'hello', at: T });
  await L.step(0.1);
  const rows = L.doc.querySelectorAll('#talk .msg.you');
  const row = rows[rows.length - 1];   // the row just sent: the snapshot's older line is before it
  assert.ok(row);
  assert.match(row.getAttribute('title') || '', /just now/, 'drawn a moment ago');
  // an hour passes with the row still on screen; the pointer reaches it
  D.set(T + 3600000);
  row.dispatchEvent(new FakeEvent('mouseover', { bubbles: true }));
  await L.step(0.1);
  assert.match(row.getAttribute('title') || '', /hour ago/, 'the hover title is worked out now, not at draw time');
  assert.deepEqual(L.errors, []);
});

test('a running Agent spawn call whose row is a card keeps the card when the call finishes', async () => {
  const L = await boot();
  // the roster already has the child: the spawn row's card stands in the conversation while the call runs
  await L.event('say', { who: 'you', text: 'build it' });
  await L.event('agent', { id: 'scout', s: 'queued', turns: 0, prompt: 'scout the repo' });
  await L.event('tool', { id: 'main', name: 'Agent', arg: 'spawn scout (research)', tid: 's1', running: true });
  await L.step(0.1);
  const card = L.doc.querySelector('#talk .acard[data-agent="scout"]');
  assert.ok(card, 'the card stands where the spawn row is');
  // the call finishes: the completion redraw keeps the card (the card's own update path refreshes it)
  await L.event('tool', { id: 'main', name: 'Agent', arg: 'spawn scout (research)', tid: 's1', out: 'started scout', ok: true });
  await L.step(0.1);
  const still = L.doc.querySelector('#talk .acard[data-agent="scout"]');
  assert.ok(still, 'the card is still in the conversation after the completion redraw');
  assert.equal(L.doc.querySelectorAll('#talk .msg.tool[data-tid="s1"]').length, 0, 'no ordinary tool row took its place');
  assert.equal(L.SL.agents.reveal('scout'), true, 'the child opens through the Agents panel');
  assert.deepEqual(L.errors, []);
});

test('a nested row keeps its own hover title: the parent spawn card does not rewrite it with its own time', async () => {
  const T = Date.now(), D = clockedDate(T);
  const L = await boot({ globals: { Date: D } });
  // the roster has the child; its start line is history an hour old, so the card's row carries "1 hour ago" when drawn
  await L.event('agent', { id: 'scout', s: 'running', turns: 1, prompt: 'scout the repo' });
  await L.event('sys', { ch: 'main', glyph: '+', text: 'started scout (research, m)', ag: 'scout', at: T - 3600000 });
  await L.step(0.1);
  const card = L.doc.querySelector('#talk .acard[data-agent="scout"]');
  assert.ok(card, 'the child has a card in the conversation');
  L.SL.agents.toggle('scout');   // open it: its transcript shows inside the card
  await L.step(0.1);
  // a fresh child row, drawn a moment ago with its own time
  await L.event('tool', { id: 'scout', name: 'Read', arg: 'handler.go', out: '10 lines', ok: true, at: T });
  await L.step(0.1);
  const rows = card.querySelectorAll('.ac-log .msg.tool');
  const row = rows[rows.length - 1];
  assert.ok(row, 'the child\'s row is in the opened card');
  assert.match(row.getAttribute('title') || '', /just now/, 'the child\'s row was drawn a moment ago, with its own time');
  // an hour passes with both on screen; the pointer reaches the child's row
  D.set(T + 3600000);
  row.dispatchEvent(new FakeEvent('mouseover', { bubbles: true }));
  await L.step(0.1);
  const title = row.getAttribute('title') || '';
  assert.match(title, /1 hour ago/, 'the child\'s row says when IT happened when the pointer reaches it');
  assert.doesNotMatch(title, /2 hours ago/, 'the parent spawn card does not rewrite it with its own older time');
  assert.deepEqual(L.errors, []);
});

test('a long conversation opens on its last 100 rows, and the 100 before them are drawn above, in order, when asked', async () => {
  const L = await boot();
  for (let i = 0; i < 260; i++) await L.event('say', { who: i % 2 ? 'main' : 'you', text: 'line ' + i + '.', stream: false });
  await L.step(5);
  const lines = () => [...L.doc.querySelectorAll('#talk .msg.say, #talk .msg.you')].map(m => /line (\d+)\./.exec(txt(m))).filter(Boolean).map(x => +x[1]);
  let got = lines();
  assert.equal(got.length, 100, 'the last 100 rows are drawn');
  assert.equal(got[got.length - 1], 259);
  const b = L.doc.querySelector('#talk .foldmark [data-earlier]');
  assert.ok(b, 'the line above them offers the earlier rows');
  assert.match(txt(b), /^Show 100 earlier of 16\d$/, "how many come before them");
  b.click(); await L.step(0.1);
  got = lines();
  assert.equal(got.length, 200);
  assert.deepEqual(got, Array.from({ length: 200 }, (_, i) => 60 + i), 'drawn above the others, in the order they were said');
  L.doc.querySelector('#talk .foldmark [data-earlier]').click(); await L.step(0.1);
  assert.equal(lines().length, 260);
  assert.equal(L.doc.querySelector('#talk .foldmark'), null, 'nothing is left to show: the line goes');
  assert.deepEqual(L.errors, []);
});

test('a message that streams keeps its finished blocks: only the one being written is drawn again', async () => {
  const L = await boot();
  await L.event('say', { who: 'main', text: 'A first paragraph.\n\n| a | b |\n|---|---|\n| 1 | 2 |\n\nAnd now', stream: true, rate: 100000, mid: 'm1' });
  await L.step(1);
  const row = () => [...L.doc.querySelectorAll('#talk .msg.say')].pop();
  const table = row().querySelector('table'), first = row().querySelector('p');
  assert.ok(table && first, 'drawn while it streams');
  for (const more of [' the', ' rest of', ' the sentence', '.\n\nAnother', ' one.']) {
    await L.event('more', { mid: 'm1', text: more }); await L.step(0.5);
    assert.equal(row().querySelector('table'), table, 'the table is the same element: it is not rebuilt');
    assert.equal(row().querySelector('p'), first, 'nor is the first paragraph');
  }
  assert.match(row().textContent, /Another one\./);
  await L.event('more', { mid: 'm1', end: true }); await L.step(2);
  assert.match(row().textContent, /And now the rest of the sentence\./);
  assert.equal(row().querySelectorAll('.md-b').length, 0, 'the finished message is drawn whole');
  assert.deepEqual(L.errors, []);
});
