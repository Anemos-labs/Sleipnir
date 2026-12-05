// rewind.test.mjs: Rewind and Fork on the person's messages, on the shipped page booted on the fake DOM of pagedom.mjs. A message
// with a point in the log has both actions; Rewind asks the server for its plan and offers code and conversation, conversation only,
// or code only (code is offered only when a checkpoint has something to put back); the conversation rewind names the point and the
// generation, and puts the message back in the message box; Fork asks for a new tab from there.
// New session also starts a research, a deep scan or a pentest as a session of its own, which the sidebar marks.
import test from 'node:test';
import assert from 'node:assert/strict';
import { boot, FakeEvent } from './pagedom.mjs';

const txt = el => (el ? el.textContent : '').replace(/\s+/g, ' ').trim();
const rewinds = L => L.posts.filter(p => /\/rewind$/.test(p.path)).map(p => p.body);

async function page(plan) {
  const L = await boot({ route: (method, p) => {
    if (method === 'POST' && /\/rewind$/.test(p)) return plan;
    return undefined;
  } });
  await L.event('say', { who: 'you', text: 'add a cart', point: 42 }); await L.step(0.2);
  await L.event('say', { who: 'you', text: 'no point here' }); await L.step(0.2);
  return L;
}

test('a message with a point has Rewind and Fork; one without has neither', async () => {
  const L = await page({ ckpt: 'c02', fresh: false });
  const rows = L.doc.querySelectorAll('.msg.you');
  const withPoint = rows.find(r => /add a cart/.test(txt(r))), without = rows.find(r => /no point here/.test(txt(r)));
  assert.ok(withPoint.querySelector('[data-rewind="42"]') && withPoint.querySelector('[data-fork="42"]'));
  assert.equal(without.querySelector('[data-rewind]'), null);
});

test('Rewind offers three choices from the plan, and the conversation rewind names the point and puts the message back', async () => {
  const L = await page({ ckpt: 'c02', fresh: false });
  L.$('[data-rewind="42"]').click(); await L.settle();
  assert.deepEqual(rewinds(L)[0], { point: 42, gen: 1, what: 'plan' });
  const opts = L.doc.querySelectorAll('[data-rw]').map(b => [b.dataset.rw, !!b.disabled]);
  assert.deepEqual(opts, [['both', false], ['conversation', false], ['code', false]]);
  assert.match(txt(L.$('.sheet')), /checkpoint c02/);
  L.$('[data-rw="conversation"]').click(); await L.settle();
  assert.deepEqual(rewinds(L)[1], { point: 42, gen: 1, what: 'conversation' });
  assert.equal(L.$('#input').value, 'add a cart', 'the message is back in the message box');
});

test('/rewind N opens the dialog of the Nth message, as the terminal numbers them', async () => {
  const L = await page({ ckpt: 'c02', fresh: false });
  L.SL.palette.runLine('/rewind 1 both'); await L.settle();
  assert.match(txt(L.$('.sheet')), /add a cart/);
  assert.deepEqual(rewinds(L)[0], { point: 42, gen: 1, what: 'plan' });
});

test('a file that is left as it is is named with the reason and does not stop the restore; /rewind undo takes a restore back', async () => {
  const L = await boot({ route: (method, p) => {
    if (method === 'POST' && /\/rewind$/.test(p)) return { ckpt: 'c02', fresh: false };
    if (method === 'POST' && /\/ws\/restore$/.test(p)) return { id: 'c02', label: 'turn 2', time: '', scope: 'restore:x', files: [
      { path: 'made.txt', action: 'delete', outcome: 'planned', added: 0, removed: 1, to: 'removed' },
      { path: 'old.txt', action: 'delete', outcome: 'kept', added: 0, removed: 0, to: 'removed', reason: 'it is older than the command that put it there' }] };
    return undefined;
  } });
  await L.event('say', { who: 'you', text: 'add a cart', point: 42 }); await L.step(0.2);
  L.$('[data-rewind="42"]').click(); await L.settle(); L.$('[data-rw="code"]').click(); await L.settle();
  const sheet = txt(L.$('.sheet'));
  assert.match(sheet, /old\.txt ?left as it is ?– ?it is older than the command/); assert.match(sheet, /Restore 1 file/); assert.match(sheet, /1 file made since/);
  L.SL.ws.hasRestore = () => true; L.SL.palette.runLine('/rewind undo'); await L.settle();
  assert.ok(L.posts.some(p => /^restore\.undo:/.test((p.body || {}).scope || '')), 'the undo asks for its confirmation');
});

test('with no file changed since the message, the code choices are off; Fork asks for a new tab', async () => {
  const L = await page({ ckpt: '', fresh: true });
  L.$('[data-rewind="42"]').click(); await L.settle();
  const off = L.doc.querySelectorAll('[data-rw]').filter(b => b.disabled).map(b => b.dataset.rw);
  assert.deepEqual(off, ['both', 'code']);
  assert.match(txt(L.$('.sheet')), /starts the conversation empty/);
  L.$('[data-rwfork]').click(); await L.settle();
  assert.deepEqual(rewinds(L).pop(), { point: 42, gen: 1, what: 'fork' });
});

test('New session starts a research as a session of its own: no first goal, then the research in the new tab; the sidebar marks it', async () => {
  const L = await boot({ route: (method, p) => {
    if (method === 'POST' && p === '/api/sessions') return { tab: { id: 'research-x', name: 'research x', cwd: '/p/a', gen: 1, order: 3 } };
    if (method === 'GET' && /\/api\/sessions\/research-x\/snapshot$/.test(p)) return { tab: { id: 'research-x', sid: 's-x', name: 'research x', cwd: '/p/a', gen: 1, order: 3 }, gen: 1, seq: 0, now: 1, meta: { model: 'm' }, roster: [], keyframe: [], events: [], hist: [], questions: [] };
    return undefined;
  } });
  L.SL.ui.dialogs.newSession({ cwd: '/p/a' }); await L.settle();
  L.$('[data-seg="kind"][data-v="research"]').click(); await L.settle();
  assert.equal(L.$('#nsChatGoal').hidden, true, 'the first goal gives way to the question');
  const q = L.$('#nsKQ'); q.value = 'how do caches work'; q.dispatchEvent(new FakeEvent('input', { bubbles: true }));
  L.$('#nsStart').click(); for (let i = 0; i < 5; i++) { L.advance(300); await L.settle(); }
  const made = L.posts.find(p => p.path === '/api/sessions');
  assert.ok(made && !made.body.goalText, 'the session starts without a goal');
  const run = L.posts.find(p => p.path === '/api/sessions/research-x/research');
  assert.deepEqual(run && run.body, { action: 'start', question: 'how do caches work', depth: 'standard' });
  assert.equal(L.SL.ui.sessionKind.get('research-x'), '', 'nothing is marked until the server says the run started');
  await L.frame('tab', { op: 'update', tab: { id: 'research-x', name: 'research-x', run: 'research' } }); await L.step(0.2);
  assert.equal(L.SL.ui.sessionKind.get('research-x'), 'research', 'the server says what the session was started for');
  assert.ok(L.$('.stab[data-sid="research-x"] .skind'), 'the sidebar marks it');
});

test('New session says that the plugin of a mode is off, and starting turns it on before the session is made', async () => {
  const L = await boot({ route: (method, p) => {
    if (method === 'POST' && p === '/api/plugins/scan') return { plugin: { id: 'scan', enabled: true }, restart: false };
    if (method === 'POST' && p === '/api/sessions') return { tab: { id: 'scan-x', name: 'scan x', cwd: '/p/a', gen: 1, order: 3 } };
    return undefined;
  } });
  L.SL.plugins.cat = { plugins: [{ id: 'scan', title: 'Deep scan', enabled: false, requires: ['goal'] }, { id: 'goal', title: 'Standing goals', enabled: true }] };
  L.SL.ui.dialogs.newSession({ cwd: '/p/a' }); await L.settle();
  assert.equal(L.$('#nsKindOff').hidden, true, 'a chat needs no plugin');
  L.$('[data-seg="kind"][data-v="scan"]').click(); await L.settle();
  assert.match(txt(L.$('#nsKindOff')), /Off in your settings: Deep scan\..*every session you start from now on/);
  assert.equal(txt(L.$('#nsStart')), 'Turn on and start the deep scan');
  assert.match(txt(L.$('#nsCli')), /sleipnir plugins enable scan/);
  L.$('#nsStart').click(); for (let i = 0; i < 5; i++) { L.advance(300); await L.settle(); }
  const paths = L.posts.map(p => p.path), on = paths.indexOf('/api/plugins/scan');
  assert.ok(on >= 0 && on < paths.indexOf('/api/sessions'), 'turned on first: ' + paths.join(' '));
  assert.deepEqual(L.posts[on].body, { enabled: true, scope: 'user' });
});

test('New session says where a plugin is turned off that the person\'s settings cannot turn on', async () => {
  const L = await boot({ route: (method, p) => {
    if (method === 'POST' && p === '/api/plugins/web') return { plugin: { id: 'web', enabled: false, layer: 'flag' }, restart: false };
    return undefined;
  } });
  L.SL.plugins.cat = { plugins: [{ id: 'research', title: 'Deep research', enabled: false, layer: 'default', requires: ['web'] }, { id: 'web', title: 'Web', enabled: false, layer: 'flag' }] };
  L.SL.ui.dialogs.newSession({ cwd: '/p/a' }); await L.settle();
  L.$('[data-seg="kind"][data-v="research"]').click(); await L.settle();
  assert.equal(txt(L.$('#nsKindOff')), 'Off by a command-line flag: Web. Your settings do not change that: see the Plugins page.');
  const q = L.$('#nsKQ'); q.value = 'how do caches work'; q.dispatchEvent(new FakeEvent('input', { bubbles: true }));
  L.$('#nsStart').click(); for (let i = 0; i < 5; i++) { L.advance(300); await L.settle(); }
  assert.match(txt(L.$('#nsErr')), /The Web plugin is turned off by a command-line flag, which your settings do not change/);
  assert.ok(!L.posts.some(p => p.path === '/api/sessions' || /^\/api\/plugins\//.test(p.path)), 'no session is made, and no setting changed');
});

test('after a restore, the list of checkpoints offers its undo, which a narrow panel shows', async () => {
  const L = await boot({ route: (method, p) => {
    if (/\/ws\/index$/.test(p)) return { version: 'v2', cps: [{ id: 'c1', label: 'turn 1', time: '10:00', skipped: true }, { id: 'c1s', label: 'before restoring c1', time: '10:01', safety: true, files: ['a.go'] }],
      tree: [], reviewed: [], reverted: [], restore: { to: 'c1', files: ['a.go'], at: 1, safety: 'c1s' } };
    return undefined;
  } });
  L.SL.ui.panel.show('checkpoints'); for (let i = 0; i < 4; i++) { L.advance(300); await L.settle(); await L.step(0.1); }
  const u = L.$('.ws-list .ws-undo [data-undorestore]');
  assert.ok(u, 'the undo is over the list: ' + txt(L.$('.ws-list')));
  assert.match(txt(L.$('.ws-list .ws-undo')), /Restored to before c1/);
  u.click(); for (let i = 0; i < 4; i++) { L.advance(300); await L.settle(); }
  assert.ok(L.posts.some(p => /^restore\.undo:/.test((p.body || {}).scope || '')), 'it undoes the restore, with its confirmation');
});
