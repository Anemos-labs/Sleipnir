// settings-publishing.test.mjs: publishing (--git) in Settings (98-ui-settings.js) on the shipped page booted on the fake DOM. Defaults
// keeps the mode of new sessions (POST /api/permissions/git) and leaves the open session alone; the open session's own mode is chosen
// on its Permissions & trust page and applies at once: it is saved for the session (PATCH .../launch {git}) and the session starts again
// with its conversation (POST .../restart), never waiting for a next start.
import test from 'node:test';
import assert from 'node:assert/strict';
import { boot } from './pagedom.mjs';

const PERMS = { mode: 'default', modes: [], order: ['deny'], testsPreset: { summary: '', rules: [] }, rules: { allow: [], deny: [], ask: [] }, session: [], git: 'local', gitSaved: 'local', modeSaved: 'default' };

async function open(pageName) {
  const L = await boot({ route(method, p, init) {
    if (method === 'GET' && p === '/api/sessions/a/permissions') return JSON.parse(JSON.stringify(PERMS));
    if (method === 'POST' && p === '/api/permissions/git') return { ok: true, file: '~/.sleipnir/config.json', saved: JSON.parse(init.body).mode };
    return undefined;
  } });
  await L.frame('meta', { tab: 'a', patch: { git: 'local', nextGit: 'local' }, v: 1 });
  L.SL.ui.settingsPage(pageName); await L.step(0.2); await L.settle();
  return L;
}
const pressed = (L, name) => L.doc.querySelectorAll('[data-seg="' + name + '"]').filter(b => b.getAttribute('aria-pressed') === 'true').map(b => b.dataset.v);
const launches = L => L.posts.filter(p => p.method === 'PATCH' && /\/launch$/.test(p.path));

test('Publishing on Defaults saves the mode of new sessions and stages nothing for the open session', async () => {
  const L = await open('defaults');
  L.$('[data-seg="gitmode"][data-v="fork"]').click(); await L.settle();
  assert.deepEqual(L.posts.filter(p => p.path === '/api/permissions/git').map(p => p.body), [{ mode: 'fork' }]);
  assert.match(L.$('#toasts').textContent, /new sessions take GitHub access Fork only/, 'the toast names the access as the page does');
  assert.deepEqual(launches(L), [], 'the open session keeps what it runs with');
  assert.deepEqual(L.errors, []);
});

test('the session\'s own publishing applies at once: saved for the session, which starts again with its conversation', async () => {
  const L = await open('permissions');
  const card = () => L.$('[data-slot="settings.permissions.git"]').textContent;
  assert.deepEqual(pressed(L, 'sessgit'), ['local']);
  assert.match(card(), /This session’s GitHub access: Off\./);
  assert.doesNotMatch(card(), /when it starts again|next start/, 'nothing waits for a later start');
  L.$('[data-seg="sessgit"][data-v="fork"]').click(); await L.settle();
  assert.deepEqual(launches(L).map(p => [p.path, p.body]), [['/api/sessions/a/launch', { git: 'fork' }]]);
  const rs = L.posts.filter(p => p.method === 'POST' && /\/restart$/.test(p.path));
  assert.deepEqual(rs.map(p => [p.path, p.body.kind, p.body.fresh]), [['/api/sessions/a/restart', 'restart', false]], 'the session starts again at once, keeping its conversation');
  assert.match(L.$('#toasts').textContent, /GitHub access Fork only: applied/);
  assert.deepEqual(L.errors, []);
});
