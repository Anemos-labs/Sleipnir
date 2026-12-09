// session-switch-pages.test.mjs: a page that shows one session's answers (the deep scan, the Permissions tester) draws the next
// session's when another tab is shown, and the Schedule form's cron check settles every caller, so Add never waits forever.
import test from 'node:test';
import assert from 'node:assert/strict';
import { boot, FakeEvent } from './pagedom.mjs';
import { answer } from './fsfake.mjs';

const run = slug => ({ slug, commit: 'abc', depth: 'standard', phase: 'done', wanted: 4, files: 3, funcs: 9, shards: 1, mapped: 1, hunted: 1, leads: 0, open: 0, confirmed: 0, created: 1 });

test('the deep scan shows the scans of the session on screen, not those of the one before', async () => {
  const L = await boot({ two: true, route(m, p) {
    if (p === '/api/sessions/a/scan' && m === 'GET') return { runs: [run('scan-of-a')], on: true, sandbox: true, depths: [] };
    if (p === '/api/sessions/b/scan' && m === 'GET') return { runs: [], on: true, sandbox: true, depths: [] };
    if (/^\/api\/sessions\/a\/scan\/[^/?]+$/.test(p)) return Object.assign(run('scan-of-a'), { counts: {}, shards: [], points: [], problems: [], findings: [] });
    if (p === '/api/sandbox') return { docker: true };
    return undefined;
  } });
  L.SL.views.show('scan'); await L.settle(); L.advance(100); await L.settle();
  assert.match(L.$('.sc-list').textContent, /scan-of-a/);
  L.SL.act.switchSession('b'); await L.settle(); L.advance(100); await L.settle();
  assert.doesNotMatch(L.$('.sc-list').textContent, /scan-of-a/, 'the other session has no scan');
  assert.match(L.$('.sc-list').textContent, /No scan yet/);
  assert.deepEqual(L.errors, []);
});

test('the Permissions tester forgets the answer it got for another session', async () => {
  const L = await boot({ two: true, route(m, p) {
    if (m === 'POST' && p === '/api/sessions/a/permissions/check') return { d: 'allow', why: 'ANSWER-OF-A', cls: 'ok' };
    return undefined;
  } });
  L.SL.views.show('settings', { page: 'permissions' }); await L.step(0.1); await L.settle();
  L.$('#tryArg').value = 'go test ./...'; L.$('[data-do="try"]').click(); await L.settle();
  assert.match(L.$('.setpage').textContent, /ANSWER-OF-A/);
  L.SL.act.switchSession('b'); await L.step(0.1); await L.settle();
  assert.doesNotMatch(L.$('.setpage').textContent, /ANSWER-OF-A/, 'session b was never checked');
  assert.deepEqual(L.errors, []);
});

test('Add waits for the cron check of what the box holds, even when the box changes while it waits', async () => {
  const L = await boot({ route: (method, p) => {
    const m = method === 'GET' && /^\/api\/fs\/dirs\?path=(.*)$/.exec(p); if (m) return answer(decodeURIComponent(m[1]));
    if (method === 'GET' && p === '/api/schedule') return { jobs: [], daemon: { running: false, owner: 'none', every: '30s', timeout: '', line: '' }, logs: [] };
    if (method === 'GET' && /^\/api\/schedule\/next/.test(p)) return { ok: true, next: '2026-10-12T09:00:00Z' };
    if (method === 'POST' && p === '/api/confirm') return { id: 'cid-1' };
    if (method === 'POST' && p === '/api/schedule/jobs') return { id: 'j1', next: '2026-10-12T09:00:00Z' };
    return undefined;
  } });
  L.SL.views.show('schedule'); await L.settle(); L.advance(300); await L.settle();
  const cron = L.$('#sCron'); cron.value = '0 9 * * 1'; L.$('#sGoal').value = 'tidy the notes';
  L.$('#sAdd').click(); await L.settle();                                   // Add waits for the check of 0 9 * * 1 (150 ms away)
  cron.value = '0 10 * * 1'; cron.dispatchEvent(new FakeEvent('input', { bubbles: true })); await L.settle();   // that check is replaced
  L.advance(500); await L.settle(); L.advance(500); await L.settle();
  const added = L.posts.filter(x => x.path === '/api/schedule/jobs').at(-1);
  assert.ok(added, 'the job was added: the replaced check settled Add too');
  assert.equal(added.body.cron, '0 10 * * 1', 'the expression sent is the one that was checked');
  assert.deepEqual(L.errors, []);
});
