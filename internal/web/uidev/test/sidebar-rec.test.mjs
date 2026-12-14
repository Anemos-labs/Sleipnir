// sidebar-rec.test.mjs: the sidebar's Recent list names a recorded session (80-ui-shell.js): the name the server gives it when it
// has one, else its first prompt in plain words, never the raw session id (a date-like string that reads as a random name).
// And the composer's reasoning-effort chip (next to the permission mode): it shows for a model that reasons, and picking a level
// posts /effort for the session.
import test from 'node:test';
import assert from 'node:assert/strict';
import { boot } from './pagedom.mjs';

test('background jobs show escaped Bash descriptions but keep control ids', async () => {
  const L = await boot(); await L.step(3); await L.settle();
  const jobs = [{ id: 'job_70', status: 'running', agent: 'main', description: 'Check <cart>', command: 'make check' },
    { id: 'job_71', status: 'exited', agent: 'main', command: 'npm test' }];
  const html = L.SL.ui.jobs.html({ meta: { jobs } });
  assert.match(html, /Bash · Check &lt;cart&gt;/);
  assert.match(html, /Bash · npm test/);
  assert.match(html, /data-joblog="job_71"/);
  assert.match(html, /data-stopjob="job_70"/);
});

const rec = (id, o) => Object.assign({ id, first: 'a first prompt', model: 'a/m', cost: 0.5, mb: 1.25, ageS: 90000, agents: 3, resumable: true, lastWritten: 1 }, o || {});

test('the Recent list: a recorded row shows its name, else its first prompt, never the raw id', async () => {
  const L = await boot(); await L.step(3); await L.settle();
  const SL = L.SL;
  SL.sessions.reg.recorded = [
    rec('rec-a', { name: 'my session', cwd: '/p/my' }),
    rec('rec-b', { cwd: '/p/other' }),
    rec('rec-c', { name: '', first: 'start by exploring this repo in detail', cwd: '/p/x' }),
  ];
  SL.bus.emit('recorded-changed'); await L.settle();
  const html = L.$('#sessList').innerHTML;
  assert.match(html, /my session/, 'a row with a name shows it');
  assert.match(html, /start by exploring this repo in detail/, 'a row without a name shows the first prompt');
  // The raw ids are data-rid only, never the visible label: the visible label of the unnamed row is its prompt.
  const label = id => { const b = html.split('data-rec="' + id + '"').find(p => p.startsWith('"') || true); return b; };
  assert.doesNotMatch(html.split('data-rec="rec-b"')[1]?.split('</button>')[0] || '', />rec-b</, 'the id is not the label');
  const named = html.split('data-rec="rec-a"')[1]?.split('</button>')[0] || '';
  assert.match(named, /my session/, 'the named row keeps its name');
});

test('the effort chip: shown for a model that reasons, hidden for one that does not; a pick posts /effort for the session', async () => {
  const L = await boot(); await L.step(3); await L.settle();
  const SL = L.SL, btn = L.$('#effBtn');
  assert.ok(btn, 'the composer has an effort button');
  assert.equal(btn.hidden, true, 'it stays hidden while the session\u2019s model is known not to reason');
  const mm = SL.D.models.find(m => m.ref === SL.sessions.active.meta.model);
  assert.ok(mm && mm.reasoning === false, 'the harness lists the session\u2019s model as one that does not reason');
  mm.reasoning = true;
  SL.loop.dirty = true; SL.sessions.active.touch(); L.step(2); await L.settle();
  assert.equal(btn.hidden, false, 'it shows for a model the catalogue lists as reasoning');
  assert.match(L.$('#modeTxt').textContent, /permissions/i);
  assert.match(L.$('#effTxt').textContent, /effort/i);
  assert.match(L.$('#modeBtn').getAttribute('aria-label'), /permissions: default/i);
  btn.click(); await L.settle();
  const menu = L.$('.effmenu');
  assert.ok(menu, 'clicking opens the effort menu');
  const item = [...menu.querySelectorAll('[data-eff]')].find(b => b.dataset.eff === 'high');
  assert.ok(item, 'the menu lists the levels');
  item.click(); await L.settle();
  const post = L.posts.find(p => p.path === '/api/sessions/a/effort');
  assert.ok(post, 'picking a level posts the effort change');
  assert.equal(post.body.level, 'high');
  assert.ok(!L.$('.effmenu'), 'the menu closes after a pick');
});

test('the effort chip: a model the catalogue does not know shows the chip rather than hide a control that may apply', async () => {
  const L = await boot(); await L.step(3); await L.settle();
  const SL = L.SL, S = SL.sessions.active;
  SL.D.models = SL.D.models.filter(m => m.ref !== S.meta.model);
  assert.equal(SL.D.model(S.meta.model), null, 'the catalogue does not know the session\u2019s model');
  SL.loop.dirty = true; L.step(2); await L.settle();
  assert.equal(L.$('#effBtn').hidden, false, 'an unknown model still shows the chip');
});
test('the effort menu applies a pick to the session it opened on, even if another session became active', async () => {
  const L = await boot({ two: true }); await L.step(3); await L.settle();
  const SL = L.SL;
  const mm = SL.D.models.find(m => m.ref === SL.sessions.active.meta.model);
  if (mm) mm.reasoning = true;
  SL.loop.dirty = true; L.step(2); await L.settle();
  const openId = SL.sessions.active.id;
  L.$('#effBtn').click(); await L.settle();
  // another session becomes active without a pointer press outside the menu (a deferred switch, a notification click)
  const other = SL.sessions.list.find(S => S.id !== openId);
  assert.ok(other, 'the page has a second session');
  SL.sessions.activate(other.id); await L.settle();
  assert.equal(SL.sessions.active.id, other.id, 'the switch took');
  assert.ok(L.$('#effMenu'), 'the effort menu stayed open over the switch');
  const item = [...L.$('#effMenu').querySelectorAll('[data-eff]')].find(b => b.dataset.eff === 'high');
  item.click(); await L.settle();
  const post = L.posts.find(p => p.path === '/api/sessions/' + openId + '/effort');
  assert.ok(post, 'the pick went to the session the menu opened on, not the active one');
  assert.equal(post.body.level, 'high');
});
