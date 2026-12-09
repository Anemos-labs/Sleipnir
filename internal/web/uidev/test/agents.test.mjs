// agents.test.mjs: the child agents on the shipped page (84b-ui-agents.js, 96-ui-nav.js). A child of the main agent is a card in the
// conversation where it started; a child's own child is a card inside its parent's card once that is open; a card says the child's
// state (its agent events), its last line while it runs and its report when it is done, opens and closes from its head, and has nothing
// to type into. The Agents tab of the side panel lists the whole tree in order, indented by depth; a row shows its card (its ancestors'
// cards open). ctrl+g shows and hides the panel on that tab, wherever the focus is.
import test from 'node:test';
import assert from 'node:assert/strict';
import { boot, FakeEvent } from './pagedom.mjs';

const txt = el => (el ? el.textContent : '').replace(/\s+/g, ' ').trim();
const ROSTER = [
  { id: 'main', depth: 0, model: 'anthropic/big' },
  { id: 'survey', parent: 'main', depth: 1, name: 'survey', work: 'research', model: 'anthropic/small', isolation: 'readonly', spawn: 1 },
  { id: 'cat', parent: 'main', depth: 1, name: 'cat', work: 'code', model: 'anthropic/big', isolation: 'worktree', spawn: 2 },
  { id: 'tests', parent: 'cat', depth: 2, name: 'tests', work: 'test', model: 'anthropic/small', isolation: 'shared', spawn: 3 },
];
let seq = 0;
const e = (t, k, f) => Object.assign({ seq: ++seq, t, k }, f);
function events() {
  seq = 0;
  return [
    e(0.5, 'say', { who: 'you', text: 'build it' }),
    e(1, 'say', { who: 'main', text: 'Starting two children.', stream: false }),
    e(1, 'agent', { id: 'survey', s: 'running', turns: 1, prompt: 'map the API' }),
    e(1, 'sys', { ch: 'main', glyph: '+', text: 'started survey (research, anthropic/small)', ag: 'survey' }),
    e(2, 'agent', { id: 'cat', s: 'running', turns: 1, prompt: 'write the catalogue', brief: 'you own api/catalog', worktree: '/w/cat' }),
    e(2, 'sys', { ch: 'main', glyph: '+', text: 'started cat (code, anthropic/big)', ag: 'cat' }),
    e(2.5, 'stream', { id: 'cat', text: 'Writing the handler.', rate: 10000 }),
    e(3, 'tool', { id: 'cat', name: 'Agent', arg: 'spawn tests (test)', out: 'started', ok: true }),
    e(3, 'agent', { id: 'tests', s: 'running', turns: 1, prompt: 'table tests' }),
    e(3, 'sys', { ch: 'main', glyph: '+', text: 'started tests (test, anthropic/small) for cat', ag: 'tests' }),
    e(3.5, 'tool', { id: 'tests', name: 'Read', arg: 'api/catalog/items.go', out: '31 lines', ok: true }),
    e(4, 'agent', { id: 'survey', s: 'idle', turns: 1, report: 'API: GET /items?page&size' }),
    e(4, 'state', { id: 'cat', s: 'tool', doing: 'Bash go test ./api/catalog/...' }),
    e(4, 'use', { id: 'cat', rd: 100, un: 10, out: 5, wr: 0, cost: 0.03, saved: 0 }),
  ];
}
const snapshot = () => ({ tab: { id: 'a', sid: 's-a', name: 'a', cwd: '/p/a', gen: 1, order: 0 }, gen: 1, seq: 20, now: 10, meta: { model: 'anthropic/big', mode: 'default', startedAt: 1760000000000 }, roster: ROSTER, keyframe: [], events: events(), hist: [], questions: [] });
async function page() {
  const L = await boot({ route: (m, p) => p === '/api/sessions/a/snapshot' ? snapshot() : undefined });
  await L.step(5);
  return L;
}
/** One more event on the stream, after the snapshot's (its seq and its time follow theirs). */
let more = 100;
const send = (L, k, f) => L.frame('ev', { tab: 'a', ev: Object.assign({ seq: ++more, t: 10 + more / 100, k }, f) });
const card = (L, id, root) => (root || L.doc).querySelector('.acard[data-agent="' + id + '"]');

test('each child of the main agent is a card in the conversation, where it started; a grandchild is not', async () => {
  const L = await page();
  const top = L.doc.querySelectorAll('#talk > .acard').map(c => c.dataset.agent);
  assert.deepEqual(top, ['survey', 'cat'], 'in the order they started');
  assert.equal(card(L, 'tests'), null, 'the grandchild waits inside its parent\'s card, which is closed');
  const kids = L.doc.querySelectorAll('#talk > *');
  assert.ok(kids.indexOf(card(L, 'survey')) > kids.findIndex(x => /Starting two children/.test(txt(x))), 'after what the agent said before starting it');
  assert.deepEqual(L.errors, []);
});

test('a card says the child\'s state, its work, its model, its last line while it runs and its report when it is done', async () => {
  const L = await page(), s = card(L, 'survey'), c = card(L, 'cat');
  assert.equal(s.dataset.life, 'idle'); assert.match(txt(s.querySelector('.ac-h')), /survey ?research ?small ?Done/);
  assert.equal(txt(s.querySelector('.ac-l')), 'API: GET /items?page&size', 'its report');
  assert.equal(c.dataset.life, 'running'); assert.match(txt(c.querySelector('.ac-h')), /cat ?code ?big ?Running ?1 agent/);
  assert.match(txt(c.querySelector('.ac-h')), /\$0\.03/, 'what it cost');
  assert.doesNotMatch(txt(c.querySelector('.ac-h')), /with children/, 'its child has cost nothing yet');
  /* once its child costs something, the card says its own cost and, labelled, the two together, as the terminal's Agents page does */
  await send(L, 'use', { id: 'tests', rd: 50, un: 5, out: 2, wr: 0, cost: 0.02, saved: 0 }); await L.step(1);
  assert.match(txt(c.querySelector('.ac-h')), /\$0\.03 · \$0\.05 with children/);
  assert.match(L.SL.agents.treeHtml(L.SL.sessions.active, L.SL.sessions.active.m), /\$0\.03 · \$0\.05 with children/, 'and so does its row of the Agents tab');
  await send(L, 'agent', { id: 'cat', s: 'failed', turns: 1, error: 'the tests did not pass' }); await L.step(2);
  assert.equal(c.dataset.life, 'failed'); assert.equal(txt(c.querySelector('.ac-l')), 'the tests did not pass');
  await send(L, 'agent', { id: 'cat', s: 'running', turns: 2 }); await send(L, 'state', { id: 'cat', s: 'ask', doing: 'asks you' }); await L.step(2);
  assert.equal(c.dataset.life, 'waiting', 'a running child that asks you waits for your answer');
  assert.deepEqual(L.errors, []);
});

test('a card opens its child in a pane of its own: the task, its transcript, its children\'s cards; back is the conversation where it was', async () => {
  const L = await page(), S = L.SL.sessions.active, c = card(L, 'cat'), h = c.querySelector('.ac-h');
  assert.match(h.getAttribute('aria-label'), /Open it in a pane of its own/);
  assert.equal(L.$('#agentPane').hidden, true);
  h.click(); await L.step(1);
  const P = L.$('#agentPane');
  assert.equal(P.hidden, false); assert.ok(L.$('#chat').classList.contains('focus'), 'the conversation and its message box give way');
  assert.equal(S.ui.focus, 'cat'); assert.equal(L.SL.agents.focused, 'cat');
  assert.match(txt(P.querySelector('.ap-head')), /cat ?code ?big ?Running ?1 agent/);
  assert.match(txt(P.querySelector('.ap-path')), /Main agent ?› ?cat/);
  assert.match(txt(P.querySelector('.ac-task')), /Task ?write the catalogue/); assert.match(txt(P.querySelector('.ac-task')), /Role ?you own api\/catalog/);
  assert.match(txt(P.querySelector('.ac-log')), /Writing the handler\./, 'its own prose');
  const inner = card(L, 'tests', P);
  assert.ok(inner, 'its child is a card in its pane');
  assert.equal(P.querySelectorAll('input, textarea, select, [contenteditable]').length, 0, 'a child is observed, never steered');
  // a child's card in the pane opens that child's own pane; the path goes back up
  inner.querySelector('.ac-h').click(); await L.step(1);
  assert.equal(S.ui.focus, 'tests');
  assert.match(txt(P.querySelector('.ap-path')), /Main agent ?› ?cat ?› ?tests/);
  assert.match(txt(P.querySelector('.ac-log')), /Read ?api\/catalog\/items\.go/, 'the grandchild\'s tool call is in its own pane');
  P.querySelector('[data-ap-go="cat"]').click(); await L.step(1);
  assert.equal(S.ui.focus, 'cat', 'a parent of the path opens it');
  // back: the conversation as it was, its message box again
  P.querySelector('.ap-back').click(); await L.step(1);
  assert.equal(P.hidden, true); assert.ok(!L.$('#chat').classList.contains('focus')); assert.equal(S.ui.focus, '');
  assert.ok(card(L, 'cat'), 'the card is where it was'); assert.equal(c.querySelector('.ac-b').hidden, true, 'nothing opened inside the conversation');
  // Esc in the pane goes back too
  h.click(); await L.step(1); assert.equal(P.hidden, false);
  P.querySelector('.ap-body').dispatchEvent(new FakeEvent('keydown', { bubbles: true, key: 'Escape' })); await L.step(1);
  assert.equal(P.hidden, true, 'Esc closed it');
  assert.deepEqual(L.errors, []);
});

test('the pane keeps the focus on its path when its child changes; the conversation\'s ways in leave the pane', async () => {
  const L = await page(), S = L.SL.sessions.active, P = L.$('#agentPane');
  L.SL.agents.open('tests'); await L.step(1);
  const link = P.querySelector('[data-ap-go="cat"]');
  await send(L, 'agent', { id: 'tests', s: 'idle', turns: 1, report: 'tables pass' }); await L.step(1);
  assert.match(txt(P.querySelector('.ap-head')), /Done/);
  assert.ok(P.querySelector('[data-ap-go="cat"]') === link, 'the path\'s links are the same elements: a status change keeps the focus on one');
  // Show where it started: the conversation comes back with the card
  L.SL.agents.reveal('cat'); await L.step(1);
  assert.equal(S.ui.focus, '', 'the pane gave way'); assert.equal(P.hidden, true);
  // the message box: a way to write to the main agent leaves the pane
  L.SL.agents.open('cat'); await L.step(1); assert.equal(P.hidden, false);
  L.SL.ui.messageManager('About cat: '); await L.step(1);
  assert.equal(P.hidden, true, 'writing to the main agent shows the message box'); assert.equal(L.$('#input').value, 'About cat: ');
  // the main agent's row of the Agents tab, from another page, is the conversation
  L.SL.agents.open('cat'); await L.step(1);
  L.SL.views.show('plugins'); await L.step(0.5); L.SL.ui.panel.show('agents'); await L.step(0.5);
  L.doc.querySelectorAll('#panelBody .at-row')[0].click(); await L.step(0.5);
  assert.equal(L.SL.views.current.name, 'chat', 'back to the conversation'); assert.equal(P.hidden, true);
  assert.deepEqual(L.errors, []);
});

test('the pane follows its child: a new line of its transcript and its state as they come', async () => {
  const L = await page(), P = L.$('#agentPane');
  card(L, 'cat').querySelector('.ac-h').click(); await L.step(1);
  await send(L, 'tool', { id: 'cat', name: 'Bash', arg: 'go test ./api/catalog/...', out: 'ok', ok: true }); await L.step(1);
  assert.match(txt(P.querySelector('.ac-log')), /go test \.\/api\/catalog/);
  await send(L, 'agent', { id: 'cat', s: 'idle', turns: 1, report: 'catalogue done' }); await L.step(1);
  assert.match(txt(P.querySelector('.ap-head')), /Done/); assert.match(txt(P.querySelector('.ac-end')), /Report ?catalogue done/);
  assert.deepEqual(L.errors, []);
});

test('the last line follows the child: its streamed words while it writes, else its state\'s line', async () => {
  const L = await page(), c = card(L, 'cat');
  await send(L, 'state', { id: 'cat', s: 'edit', doing: 'Edit api/catalog/items.go' }); await L.step(1);
  assert.equal(txt(c.querySelector('.ac-l')), 'Edit api/catalog/items.go');
  await send(L, 'stream', { id: 'cat', text: 'first line\nnow the paging', rate: 1000, mid: 'm9' }); await L.step(1);
  assert.equal(txt(c.querySelector('.ac-l')), 'now the paging');
});

test('the Agents tab lists the tree with the recently active first, indented by depth; a row opens its child\'s pane, the main agent\'s row the conversation', async () => {
  const L = await page(), SL = L.SL;
  SL.ui.panel.show('agents'); await L.step(0.5);
  assert.equal(L.$('#app').dataset.panel, 'open'); assert.equal(L.$('#panel').hidden, false);
  assert.equal(L.$('.ptab[data-ptab="agents"]').getAttribute('aria-selected'), 'true');
  let rows = L.doc.querySelectorAll('#panelBody .at-row');
  assert.deepEqual(rows.map(r => r.dataset.reveal), ['main', 'cat', 'tests', 'survey'], 'the children at work first, the done one last');
  assert.deepEqual(rows.map(r => /--d:(\d+)/.exec(r.getAttribute('style'))[1]), ['0', '1', '2', '1']);
  assert.deepEqual(rows.map(r => r.dataset.life), ['idle', 'running', 'running', 'idle']);
  assert.match(txt(L.$('#panelBody .at-head')), /3 child agents/);
  assert.ok(rows[0].classList.contains('cur'), 'the conversation is the main agent\'s');
  rows[2].click(); await L.step(0.5);
  assert.equal(SL.sessions.active.ui.focus, 'tests', 'its pane opened');
  assert.equal(L.$('#agentPane').hidden, false);
  assert.match(txt(L.$('#agentPane .ap-path')), /Main agent ?› ?cat ?› ?tests/);
  rows = L.doc.querySelectorAll('#panelBody .at-row');
  assert.ok(rows[2].classList.contains('cur') && !rows[0].classList.contains('cur'), 'its row is marked');
  rows[0].click(); await L.step(0.5);
  assert.equal(L.$('#agentPane').hidden, true, 'the main agent\'s row is the conversation'); assert.equal(SL.sessions.active.ui.focus, '');
  SL.ui.panel.close(); await L.step(0.1);
  assert.equal(L.$('#app').dataset.panel, 'closed');
  assert.deepEqual(L.errors, []);
});

test('ctrl+g shows and hides the Agents tab, from the message box too', async () => {
  const L = await page(), SL = L.SL;
  SL.ui.panel.show('changes'); SL.ui.panel.close(); await L.step(0.1);
  L.focus('#input');
  const ev = L.press('ctrl+g'); await L.step(0.1);
  assert.equal(ev.defaultPrevented, true);
  assert.equal(L.$('#app').dataset.panel, 'open'); assert.equal(SL.ui.panel.tab, 'agents');
  L.press('ctrl+g'); await L.step(0.1);
  assert.equal(L.$('#app').dataset.panel, 'closed');
  assert.equal(L.$('#input').value, '', 'nothing was typed');
});

test('four or more children at work are one row that opens; one that failed or ended stays in view', async () => {
  const L = await page();
  for (const id of ['w1', 'w2', 'w3', 'w4', 'w5']) {
    await send(L, 'agent', { id, s: id === 'w4' ? 'queued' : 'running', turns: 1, prompt: 'do ' + id });
    await send(L, 'sys', { ch: 'main', glyph: '+', text: 'started ' + id + ' (code, m)', ag: id });
  }
  await L.step(1);
  const hidden = () => L.doc.querySelectorAll('#talk > .acard').filter(c => c.hidden).map(c => c.dataset.agent);
  assert.match(txt(L.$('.acfold')), /5 working · 1 queued/);
  assert.deepEqual(hidden(), ['cat', 'w1', 'w2', 'w3', 'w4', 'w5']);
  await send(L, 'agent', { id: 'w1', s: 'failed', turns: 1, error: 'boom' }); await L.step(1);
  assert.deepEqual(hidden(), ['cat', 'w2', 'w3', 'w4', 'w5'], 'a child that failed is in view again');
  L.$('.acfold').click(); await L.settle();
  assert.deepEqual(hidden(), []);
  assert.match(L.SL.agents.treeHtml(L.SL.sessions.active, L.SL.sessions.active.m), /data-treefold[^]*5 working · 1 queued/);
  assert.deepEqual(L.errors, []);
});

test('the Agents tab lists the recently active first, not the order they started in: a child that moved last rises to the top', async () => {
  const L = await page(), SL = L.SL;
  SL.ui.panel.show('agents'); await L.step(0.5);
  const rows = () => L.doc.querySelectorAll('#panelBody .at-row[data-reveal]:not([data-treefold])');
  assert.deepEqual([...rows()].map(r => r.dataset.reveal), ['main', 'cat', 'tests', 'survey'], 'the children at work first');
  /* survey ended first and cat is still running; when survey starts again (the last event of all) it takes the top of the children */
  await send(L, 'agent', { id: 'survey', s: 'running', turns: 2, prompt: 'map the rest' }); await L.step(1);
  assert.deepEqual([...rows()].map(r => r.dataset.reveal), ['main', 'survey', 'cat', 'tests'], 'the child seen at work last leads the children at work');
  await send(L, 'agent', { id: 'survey', s: 'idle', turns: 2, report: 'done' }); await L.step(1);
  assert.deepEqual([...rows()].map(r => r.dataset.reveal), ['main', 'cat', 'tests', 'survey'], 'and sinks again once it is done');
  assert.deepEqual(L.errors, []);
});

test('children that share a name are told apart by their ids, as their questions and the terminal name them; a unique name stays', async () => {
  const roster = [
    { id: 'main', depth: 0, model: 'anthropic/big' },
    { id: 'wr-1', parent: 'main', depth: 1, name: 'wr', work: 'code', model: 'anthropic/big', spawn: 1 },
    { id: 'wr-2', parent: 'main', depth: 1, name: 'wr', work: 'code', model: 'anthropic/big', spawn: 1 },
    { id: 'lead-1', parent: 'main', depth: 1, name: 'lead', work: 'code', model: 'anthropic/big', spawn: 1 },
  ];
  seq = 0;
  const evs = [e(0.5, 'say', { who: 'you', text: 'go' })].concat(...roster.slice(1).map(r => [e(1, 'agent', { id: r.id, s: 'running', turns: 1, prompt: 'p' }),
    e(1, 'sys', { ch: 'main', glyph: '+', text: 'started ' + r.id + ' (code, anthropic/big)', ag: r.id })]));
  const snap = () => Object.assign(snapshot(), { roster, events: evs });
  const L = await boot({ route: (m, p) => p === '/api/sessions/a/snapshot' ? snap() : undefined });
  await L.step(5);
  assert.deepEqual(['wr-1', 'wr-2', 'lead-1'].map(id => txt(card(L, id).querySelector('.ac-n'))), ['wr-1', 'wr-2', 'lead']);
  assert.deepEqual(L.errors, []);
});

test('a message of a child agent\'s pane has the message entries of the right-click menu: copy it, quote it to the main agent', async () => {
  const L = await page(), P = L.$('#agentPane');
  L.SL.agents.open('cat'); await L.step(1);
  const msg = P.querySelector('.msg'); assert.ok(msg, 'the pane draws the child\'s line');
  msg.dispatchEvent(new FakeEvent('contextmenu', { bubbles: true, cancelable: true, button: 2, clientX: 40, clientY: 40 }));
  const items = L.$('.ctxmenu').querySelectorAll('.dmh,.dmi'), labels = items.map(n => txt(n));
  assert.deepEqual(labels.slice(0, 3), ['Message', 'Copy the text', 'Quote it in a reply'], labels.join(' | '));
  assert.ok(!labels.some(l => /Edit and send|Rewind|Fork/.test(l)), 'nothing of the main conversation: ' + labels.join(' | '));
  items.find(n => txt(n) === 'Quote it in a reply').dispatchEvent(new FakeEvent('click', { bubbles: true })); L.advance(100); await L.settle();
  assert.equal(P.hidden, true, 'quoting writes to the main agent, which leaves the pane');
  assert.match(L.$('#input').value, /^> Writing the handler\./);
});

test('a running call of a child that finishes while both its card and its pane hold it: the pane shows the output too', async () => {
  const L = await page(), c = card(L, 'cat');
  L.SL.agents.toggle('cat'); await L.step(1);                  // the card is open in the conversation: it holds its own log
  c.querySelector('.ac-h').click(); await L.step(1);          // and the pane holds cat's transcript beside it
  const P = L.$('#agentPane');
  assert.equal(P.hidden, false);
  const cardLog = c.querySelector('.ac-b .ac-log');
  assert.ok(cardLog, 'the card body holds its own log');
  const paneLog = P.querySelector('.ac-log');
  await send(L, 'tool', { id: 'cat', name: 'Bash', arg: 'go test ./...', tid: 'w9', running: true });
  await L.step(1);
  assert.match(txt(cardLog), /go test/, 'the running row is in the card');
  assert.match(txt(paneLog), /go test/, 'and in the pane');
  await send(L, 'tool', { id: 'cat', name: 'Bash', arg: 'go test ./...', tid: 'w9', out: 'ok: all tests passed', ok: true });
  await L.step(1);
  assert.match(txt(cardLog), /ok: all tests passed/, 'the card shows the finished call');
  assert.match(txt(paneLog), /ok: all tests passed/, 'the pane shows it too: each log draws the entry\'s revision once');
  assert.doesNotMatch(txt(paneLog), /◌/, 'the pane no longer shows it running');
  assert.deepEqual(L.errors, []);
});

test('a card\'s head opens a pane and claims no folding state; the agent tree is a group of rows, not a list without items', async () => {
  const L = await page(), c = card(L, 'cat'), h = c.querySelector('.ac-h');
  assert.equal(h.getAttribute('aria-expanded'), null, 'closed: no aria-expanded on a button that opens a pane');
  L.SL.agents.toggle('cat'); await L.step(1);
  assert.equal(h.getAttribute('aria-expanded'), null, 'unfolded by a script: still none, a click on the head does not fold it back');
  const tree = L.SL.agents.treeHtml(L.SL.sessions.active, L.SL.sessions.active.m);
  assert.doesNotMatch(tree, /role="list"/); assert.match(tree, /class="at-list" role="group"/);
  assert.deepEqual(L.errors, []);
});
