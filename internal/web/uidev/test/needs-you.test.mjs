// needs-you.test.mjs: a question that waits is seen and answered, on the shipped page booted on the fake DOM of pagedom.mjs.
// Needs you is in the sidebar on every page with how long the oldest question has waited, and a click on it brings that question
// forward in its session; a page that covers the conversation says so in a banner; a browser notification (off by default) comes once
// per question that waits too long while the page is out of sight; a replay never disables answering without saying so over the card,
// with a Go live; a new tab is shown as soon as the server made it, and what is sent to it while it starts
// waits for it instead of failing.
import test from 'node:test';
import assert from 'node:assert/strict';
import { boot, FakeEvent } from './pagedom.mjs';

const q = (id, agent, cmd) => ({ id, agent: agent || 'be-1', task: 'T1', cmd: cmd || 'go test ./...', why: 'run the tests', what: 'this command', cwd: '.', kind: 'command' });
const txt = el => (el ? el.textContent : '').replace(/\s+/g, ' ').trim();

test('Needs you is in the sidebar on every page with the count and the wait of the oldest question, and opens it in its session', async () => {
  const L = await boot({ two: true });
  assert.equal(L.$('#sInbox').hidden, true, 'nothing waits: no button');
  /* a question in the other session (b), while a is active and a page is shown */
  await L.frame('ev', { tab: 'b', ev: { seq: 50, t: 12, k: 'ask', q: q('q_b', 'fe-1', 'npm test') } });
  L.SL.views.show('settings'); await L.step(0.1);
  await L.step(1); L.advance(1000); await L.settle();
  const badge = L.$('#sInbox');
  assert.equal(badge.hidden, false, 'the button is there');
  assert.match(txt(badge), /Needs you · 1/);
  assert.match(L.$('#sInbox [data-needage]').textContent, /^\d+s$/, 'how long it has waited');
  assert.equal(L.$('.stab[data-sid="b"] .nb').textContent, '1', 'its session in the sidebar says so too');
  assert.equal(L.SL.sessions.active.id, 'a');
  badge.click(); await L.step(0.1); L.advance(100); await L.settle();
  assert.equal(L.SL.sessions.active.id, 'b', 'the question\'s session is active');
  assert.equal(L.$('#app').dataset.pv, 'chat', 'the conversation is shown');
  const strip = L.$('#qSlot .qstrip');
  assert.ok(strip, 'the question is on screen');
  assert.equal(L.doc.activeElement, strip, 'and has the focus');
  assert.match(txt(strip), /npm test/);
});

test('the button that shows a folded sidebar counts the questions of the other sessions', async () => {
  const L = await boot({ two: true });
  assert.equal(L.$('#sideBadge').hidden, true, 'nothing waits: no count');
  await L.frame('ev', { tab: 'b', ev: { seq: 50, t: 12, k: 'ask', q: q('q_b', 'fe-1', 'npm test') } });
  await L.step(1); L.advance(1000); await L.settle();
  assert.equal(L.$('#sideBadge').hidden, false, 'a question of b, while a is open, is counted');
  assert.equal(L.$('#sideBadge').textContent, '1');
  assert.match(L.$('#sideOpen').getAttribute('aria-label'), /1 question waits in other sessions/);
  L.SL.act.switchSession('b'); await L.step(0.1); L.advance(100); await L.settle();
  assert.equal(L.$('#sideBadge').hidden, true, 'the open session\'s own question is on screen: not counted');
});

test('a page that covers the conversation says a question waits, and its Answer brings it back', async () => {
  const L = await boot();
  await L.event('ask', { q: q('q_1') }); await L.step(0.2);
  L.SL.views.show('tools'); await L.step(0.1);
  assert.match(txt(L.$('#qBanner')), /be-1 asks: go test/);
  L.$('#qBanner').click(); await L.step(0.1); L.advance(100); await L.settle();
  assert.equal(L.$('#app').dataset.pv, 'chat');
});

test('the list of every open question stays one click away', async () => {
  const L = await boot();
  await L.event('ask', { q: q('q_1') }); await L.step(0.2);
  L.SL.ui.inbox.toggle(L.$('#sInbox')); await L.settle();
  assert.ok(L.$('.ibxpop'), 'the inbox opens');
  assert.match(txt(L.$('.ibxpop')), /go test/);
});

test('a replay says over the question that an answer takes the view live, and the answer goes through', async () => {
  const L = await boot();
  await L.event('ask', { q: q('q_1') }); await L.step(0.2);
  const S = L.SL.sessions.active; S.seek(S.vt, false); S.touch(); await L.step(0.1);
  const ban = L.$('#qSlot .qreplay');
  assert.ok(ban && !ban.hidden, 'the banner is shown');
  assert.match(txt(ban), /Replay: ?the view shows the past; an answer takes it live ?Go live/);
  await L.step(2);
  assert.equal(L.SL.ui.approvals.tryKey('1'), true, 'a key answers in a replay');
  assert.equal(S.replay, null, 'the answer took the view live');
});

test('No, and tell Sleipnir what to do instead sends the typed text, keeps it over a redraw, and never sends an empty one', async () => {
  const L = await boot(), answers = () => L.posts.filter(p => /\/answer$/.test(p.path));
  await L.event('ask', { q: q('q_1') }); await L.step(0.2); await L.step(2);
  assert.equal(L.SL.ui.approvals.tryKey('3'), true);
  let inp = L.$('#qSlot .tellIn'); assert.ok(inp, 'the box for the instruction opens');
  L.$('#qSlot .tellSend').click(); await L.settle();
  assert.equal(answers().length, 0, 'an empty instruction is not sent');
  inp.value = 'use port 8081'; inp.dispatchEvent(new FakeEvent('input'));
  const slot = L.$('#qSlot'); slot._k = ''; await L.step(0.1);   /* the strip is drawn again */
  inp = L.$('#qSlot .tellIn'); assert.equal(inp && inp.value, 'use port 8081', 'the text survives a redraw');
  L.$('#qSlot .tellSend').click(); await L.settle();
  assert.deepEqual(answers().map(p => p.body), [{ choice: 3, note: 'use port 8081' }]);
});

test('Back (Esc) from the instruction box puts the focus on the question\'s No again, not nowhere', async () => {
  const L = await boot();
  await L.event('ask', { q: q('q_1') }); await L.step(0.2); await L.step(2);
  L.focus('#qSlot .qopt'); L.press('esc'); await L.settle();
  assert.equal(L.doc.activeElement, L.$('#qSlot .tellIn'), 'Esc on the card opens the box for the instruction');
  L.press('esc'); await L.settle();
  assert.ok(!L.$('#qSlot .tellIn'), 'Esc in the box goes back to the choices');
  assert.equal(L.doc.activeElement, L.$('#qSlot .qopt.no'), 'the focus is on No, where the keyboard left the card');
});

/** A browser's Notification, recorded: the permission it has and asks for, and every notification made. */
function fakeNotification(perm, answer) {
  const made = [];
  class N { constructor(title, o) { this.title = title; this.o = o; this.closed = false; made.push(this); } close() { this.closed = true; } }
  N.permission = perm; N.asked = 0; N.requestPermission = () => { N.asked++; N.permission = answer; return Promise.resolve(answer); };
  return { N, made };
}

test('the notification of a waiting question is off by default; on, it asks the browser once and is kept in this browser', async () => {
  const { N } = fakeNotification('default', 'granted');
  const L = await boot({ globals: { Notification: N } });
  assert.equal(L.SL.settings.notify, 'off');
  L.SL.views.show('settings'); await L.step(0.1);
  L.$('.snb[data-page="look"]').click(); await L.settle();
  const on = L.$('[data-seg="notify"][data-v="on"]'); assert.ok(on, 'Appearance has the setting');
  assert.equal(L.$('[data-seg="notify"][data-v="off"]').getAttribute('aria-pressed'), 'true');
  on.click(); await L.settle();
  assert.equal(N.asked, 1, 'the browser is asked from the click');
  assert.equal(L.SL.settings.notify, 'on');
  assert.match(L.store.get('sleipnir.web.settings'), /"notify":"on"/);
  const D = fakeNotification('denied', 'denied'), M = await boot({ globals: { Notification: D.N } });
  await M.SL.ui.approvals.setNotify(true);
  assert.equal(M.SL.settings.notify, 'off', 'a browser that blocks them leaves it off');
  assert.match(M.$('#toasts').textContent, /blocks notifications/);
});

test('one notification per question that waits the set seconds while the page is hidden; a click on it opens the question', async () => {
  const { N, made } = fakeNotification('granted', 'granted');
  const L = await boot({ globals: { Notification: N }, storage: { 'sleipnir.web.settings': JSON.stringify({ notify: 'on', notifyAfter: '10' }) } });
  L.doc.hidden = true;
  L.SL.views.show('cache'); await L.step(0.1);
  await L.event('ask', { q: q('q_1') }); await L.step(5);
  assert.equal(made.length, 0, 'not before 10 s');
  await L.step(6);
  assert.equal(made.length, 1, 'after 10 s');
  assert.match(made[0].title, /needs you/); assert.match(made[0].o.body, /be-1 wants to run a command: go test/); assert.equal(made[0].o.tag, 'sleipnir-q_1');
  await L.step(20);
  assert.equal(made.length, 1, 'once per question');
  L.doc.hidden = false; made[0].onclick(); await L.step(0.1); L.advance(100); await L.settle();
  assert.equal(L.doc.activeElement, L.$('#qSlot .qstrip'), 'the question has the focus');
  await L.event('answer', { qid: 'q_1', choice: 1, by: 'you' }); await L.step(0.1);
  assert.equal(made[0].closed, true, 'an answered question\'s notification goes');
  const V = fakeNotification('granted', 'granted'), P = await boot({ globals: { Notification: V.N }, storage: { 'sleipnir.web.settings': JSON.stringify({ notify: 'on', notifyAfter: '10' }) } });
  await P.event('ask', { q: q('q_1') }); await P.step(30);
  assert.equal(V.made.length, 0, 'a page in sight is not notified');
});

test('Start shows the new tab at once, and a line sent while it starts waits for it instead of failing', async () => {
  let starting = 2, snapOk = false;
  const L = await boot({ route: (m, p) => {
    if (m === 'POST' && p === '/api/sessions') return { _status: 201, tab: { id: 'c', sid: 's-c', name: 'shop', cwd: '/p/c', order: 2 } };
    if (p === '/api/sessions/c/snapshot') return snapOk ? undefined : { _status: 503, error: 'not yet', code: 'busy' };
    if (m === 'POST' && p === '/api/sessions/c/messages') return starting-- > 0 ? { _status: 409, error: 'the session is starting: try again in a moment', code: 'busy' } : { ok: true };
    if (p === '/api/sessions/c/ws/index') return { _status: 409, error: 'the session is starting: try again in a moment', code: 'busy' };
    return undefined;
  } });
  const r = L.SL.act.newSession({ cwd: '/p/c' }); await r.done; await L.settle();
  assert.equal(L.SL.sessions.active.id, 'c', 'the new tab is active as soon as the server made it');
  const sent = L.SL.act.send('add pagination'); await L.settle();
  for (let i = 0; i < 4; i++) { L.advance(1100); await L.settle(); }
  const res = await sent.done;
  assert.equal(res.ok, true, 'the line got through once the tab had started');
  assert.equal(L.posts.filter(x => x.path === '/api/sessions/c/messages').length, 3, 'sent again while the tab was starting');
  assert.doesNotMatch(L.$('#toasts').textContent, /is starting/, 'nothing says "try again in a moment"');
});

test('a click answers at once, even right after typing; keys answer only on the focused card and once the keyboard is quiet', async () => {
  const L = await boot(), answers = () => L.posts.filter(p => /\/answer$/.test(p.path)).map(p => p.body.choice);
  await L.event('ask', { q: q('q_1') }); await L.step(0.05);
  L.SL.time.noteKey();   /* a key was just pressed: the keys of the card wait, a click does not */
  L.$('#qSlot .qopt[data-choice="1"]').click(); await L.settle();
  assert.deepEqual(answers(), [1], 'the first click answered');
  await L.event('answer', { qid: 'q_1', choice: 1, by: 'you' }); await L.event('ask', { q: q('q_2') }); await L.step(0.05);
  const strip = L.$('#qSlot .qstrip'); L.focus('#qSlot .qstrip'); assert.match(strip.textContent, /go test/);
  L.SL.time.noteKey(); L.press('1'); await L.settle();
  assert.deepEqual(answers(), [1], 'a key right after typing does not answer');
  await L.step(2);
  L.press('1'); await L.settle();
  assert.deepEqual(answers(), [1, 1], 'a key on the focused card answers once the keyboard is quiet');
});

test('the tab title counts the open session\'s questions by its name, and the others as elsewhere', async () => {
  const L = await boot({ two: true });
  await L.frame('ev', { tab: 'b', ev: { seq: 50, t: 12, k: 'ask', q: q('q_b', 'fe-1', 'npm test') } }); await L.step(0.2);
  assert.match(L.doc.title, /^\(\? 1 elsewhere\) /, 'a question of another session: ' + L.doc.title);
  await L.event('ask', { q: q('q_a') }); await L.step(0.2);
  assert.match(L.doc.title, /^\(\? 1\) a · /, 'the open session\'s own: ' + L.doc.title);
});

test('the scope names a child\'s copy of the project without its path, which is in the tooltip', async () => {
  const L = await boot();
  await L.event('ask', { q: Object.assign(q('q_1', 'web-1', 'npm ci'), { scope: 'cwd worktree web-1/ (in web-1\'s worktree /tmp/a/very/long/path/web-1)' }) }); await L.step(0.2);
  const sv = L.$('#qSlot .qsv');
  assert.equal(txt(sv), 'cwd worktree web-1/ (web-1’s own copy of the project)');
  assert.match(sv.innerHTML, /title="\/tmp\/a\/very\/long\/path\/web-1"/);
});

test('a session whose goal was paused by a stop reads paused in the sidebar, not done', async () => {
  const L = await boot();
  await L.event('goal', { s: 'active', objective: 'ship it' });
  await L.event('turn', { s: 'start' }); await L.event('final', {}); await L.event('turn', { s: 'end' });
  await L.event('goal', { s: 'paused', objective: 'ship it', paused: 'you stopped the run' });
  await L.step(0.5); await L.settle();
  assert.equal(L.SL.sessions.active.state(), 'paused');
  assert.match(txt(L.$('.stab[data-sid="a"]')), /paused/);
});

test('a dialog nothing opened gives the focus to the message box when it closes, not to the page body', async () => {
  const L = await boot();
  L.doc.body.focus();
  L.SL.ui.dialogs.newSession(); await L.settle();
  assert.ok(L.doc.activeElement !== L.doc.body, 'the dialog has the focus');
  L.press('esc'); await L.settle();
  assert.ok(!L.SL.ui.hasModal(), 'Esc closed the dialog');
  assert.ok(L.doc.activeElement === L.$('#input'), 'the message box has the focus, not ' + L.doc.activeElement.localName);
});

test('on a touch screen a dialog nothing opened leaves the message box alone when it closes: no on-screen keyboard pops up', async () => {
  const L = await boot({ touch: true });
  L.doc.body.focus();
  L.SL.ui.dialogs.newSession(); await L.settle();
  L.press('esc'); await L.settle();
  assert.ok(!L.SL.ui.hasModal(), 'Esc closed the dialog');
  assert.ok(L.doc.activeElement !== L.$('#input'), 'the message box did not take the focus');
});
