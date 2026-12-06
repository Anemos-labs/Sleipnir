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
