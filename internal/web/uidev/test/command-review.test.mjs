// command-review.test.mjs: the command review card of Settings › Permissions & trust. Off, it offers the level alone; on, the model,
// reasoning (said with its latency) and the threshold, each saved at once in the user's file (POST /api/review).
import test from 'node:test';
import assert from 'node:assert/strict';
import { boot, FakeEvent } from './pagedom.mjs';

const view = saved => ({ saved: Object.assign({ level: 'off' }, saved || {}), file: '~/.sleipnir/config.json' });

test('the card turns review on, picks its model and reasoning, and moves its threshold', async () => {
  let saved = view();
  const L = await boot({ route: (m, p, init) => {
    if (m === 'GET' && p === '/api/review') return saved;
    if (m === 'POST' && p === '/api/review') { saved = view(JSON.parse(init.body)); return { ok: true, view: saved }; }
    return undefined;
  } });
  await L.step(1); L.SL.ui.settingsPage('permissions'); L.advance(100); await L.settle(); await L.step(1); await L.settle();
  const posts = () => L.posts.filter(p => p.path === '/api/review').map(p => p.body);
  assert.ok(L.$('[data-slot="settings.permissions.review"]'), 'the card is on the Permissions page');
  assert.equal(L.$('#rvModel'), null, 'off: the level alone');
  L.$('[data-seg="rvlevel"][data-v="risky"]').click(); await L.settle();
  assert.equal(posts().at(-1).level, 'risky');
  assert.ok(L.$('#rvModel') && L.$('#rvReason') && L.$('#rvThr'), 'on: the rest shows');
  assert.match(L.$('[data-slot="settings.permissions.review"]').textContent, /about two seconds per reviewed command/);
  const rs = L.$('#rvReason'); rs.checked = true; rs.dispatchEvent(new FakeEvent('change', { bubbles: true })); await L.settle();
  assert.deepEqual([posts().at(-1).level, posts().at(-1).reasoning], ['risky', true]);
  assert.match(L.$('[data-slot="settings.permissions.review"]').textContent, /several seconds per reviewed command/);
  const th = L.$('#rvThr'); th.value = '0.7'; th.dispatchEvent(new FakeEvent('input', { bubbles: true })); await L.settle();
  assert.equal(L.$('#rvThrV').textContent, '70%', 'the slider says its value while it moves');
  th.dispatchEvent(new FakeEvent('change', { bubbles: true })); await L.settle();
  assert.equal(posts().at(-1).threshold, 0.7);
  assert.deepEqual(L.errors, []);
});

test('saves of the card go one at a time, each over what the previous one saved', async () => {
  let saved = view({ level: 'risky' }), release = null;
  const L = await boot({ route: (m, p, init) => {
    if (m === 'GET' && p === '/api/review') return saved;
    if (m === 'POST' && p === '/api/review') {
      const v = view(JSON.parse(init.body));
      return new Promise(res => { release = () => { saved = v; res({ ok: true, view: v }); }; });
    }
    return undefined;
  } });
  await L.step(1); L.SL.ui.settingsPage('permissions'); L.advance(100); await L.settle(); await L.step(1); await L.settle();
  const posts = () => L.posts.filter(p => p.path === '/api/review').map(p => p.body);
  assert.equal(L.$('#rvThr').getAttribute('max'), '1', 'the slider reaches every threshold the file accepts');
  const rs = L.$('#rvReason'); rs.checked = true; rs.dispatchEvent(new FakeEvent('change', { bubbles: true })); await L.settle();
  const th = L.$('#rvThr'); th.value = '0.7'; th.dispatchEvent(new FakeEvent('change', { bubbles: true })); await L.settle();
  assert.equal(posts().length, 1, 'the second change waits for the first save');
  release(); await L.settle(); await L.settle();
  assert.equal(posts().length, 2);
  assert.deepEqual([posts()[1].reasoning, posts()[1].threshold], [true, 0.7], 'the second save keeps the first one\'s change');
  release(); await L.settle();
  assert.deepEqual(L.errors, []);
});

test('a change queued while a save is in flight is still saved after Settings is left', async () => {
  let saved = view({ level: 'risky' }), release = null;
  const L = await boot({ route: (m, p, init) => {
    if (m === 'GET' && p === '/api/review') return saved;
    if (m === 'POST' && p === '/api/review') {
      const v = view(JSON.parse(init.body));
      return new Promise(res => { release = () => { saved = v; res({ ok: true, view: v }); }; });
    }
    return undefined;
  } });
  await L.step(1); L.SL.ui.settingsPage('permissions'); L.advance(100); await L.settle(); await L.step(1); await L.settle();
  const posts = () => L.posts.filter(p => p.path === '/api/review').map(p => p.body);
  const rs = L.$('#rvReason'); rs.checked = true; rs.dispatchEvent(new FakeEvent('change', { bubbles: true })); await L.settle();
  const th = L.$('#rvThr'); th.value = '0.8'; th.dispatchEvent(new FakeEvent('change', { bubbles: true })); await L.settle();
  assert.equal(posts().length, 1, 'the second change waits');
  assert.equal(L.SL.ui.nav.go('chat'), true); await L.settle();
  assert.equal(L.$('#app').dataset.pv, 'chat', 'Settings is left');
  release(); await L.settle(); await L.settle();
  assert.equal(posts().length, 2, 'the queued change is still sent');
  assert.deepEqual([posts()[1].reasoning, posts()[1].threshold], [true, 0.8]);
  release(); await L.settle();
  assert.deepEqual(L.errors, []);
});

test('a change made in Settings opened again waits for the save the earlier view left in flight, and keeps both changes', async () => {
  let saved = view({ level: 'risky' }), release = null;
  const L = await boot({ route: (m, p, init) => {
    if (m === 'GET' && p === '/api/review') return saved;
    if (m === 'POST' && p === '/api/review') {
      const v = view(JSON.parse(init.body));
      return new Promise(res => { release = () => { saved = v; res({ ok: true, view: v }); }; });
    }
    return undefined;
  } });
  const open = async () => { L.SL.ui.settingsPage('permissions'); L.advance(100); await L.settle(); await L.step(1); await L.settle(); };
  await L.step(1); await open();
  const posts = () => L.posts.filter(p => p.path === '/api/review').map(p => p.body);
  const rs = L.$('#rvReason'); rs.checked = true; rs.dispatchEvent(new FakeEvent('change', { bubbles: true })); await L.settle();
  assert.equal(L.SL.ui.nav.go('chat'), true); await L.settle();
  await open(); // Settings again, the first save still on its way
  const th = L.$('#rvThr'); th.value = '0.8'; th.dispatchEvent(new FakeEvent('change', { bubbles: true })); await L.settle();
  assert.equal(posts().length, 1, 'the change of the new view waits for the earlier save');
  release(); await L.settle(); await L.settle();
  assert.equal(posts().length, 2);
  assert.deepEqual([posts()[1].reasoning, posts()[1].threshold], [true, 0.8], 'sent over what the first save left: neither change is lost');
  release(); await L.settle();
  assert.deepEqual(L.errors, []);
});
