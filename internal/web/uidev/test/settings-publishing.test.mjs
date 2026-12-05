// settings-publishing.test.mjs: publishing (--git) in Settings (98-ui-settings.js) on the shipped page booted on the fake DOM. Defaults
// keeps the mode of new sessions (POST /api/permissions/git) and leaves the open session alone; the open session's own mode is chosen
// on its Permissions & trust page, staged for its next start (PATCH .../launch {git}), and the page says what it runs with and what it
// takes when it starts again (meta git and nextGit).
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

test('the session\'s own publishing is staged on its Permissions page, which says what it takes when it starts again', async () => {
  const L = await open('permissions');
  const card = () => L.$('[data-slot="settings.permissions.git"]').textContent;
  assert.deepEqual(pressed(L, 'sessgit'), ['local']);
  assert.match(card(), /This session’s GitHub access: Off\./);
  assert.equal(L.$('[data-do="git-restart"]'), null, 'nothing staged: nothing to start again for');
  L.$('[data-seg="sessgit"][data-v="fork"]').click(); await L.settle();
  assert.deepEqual(launches(L).map(p => [p.path, p.body]), [['/api/sessions/a/launch', { git: 'fork' }]]);
  await L.frame('meta', { tab: 'a', patch: { nextGit: 'fork' }, v: 2 }); await L.step(0.2);
  assert.deepEqual(pressed(L, 'sessgit'), ['fork']);
  assert.match(card(), /This session’s GitHub access: Off; it takes Fork only when it starts again\./);
  assert.ok(L.$('[data-do="git-restart"]'), 'the start that applies it is a click away');
  L.$('[data-do="git-restart"]').click(); await L.settle();
  const ask = L.$('#overlayHost').textContent;
  assert.match(ask, /GitHub access is Fork only from then on/, 'the confirmation names the access as the page does');
  assert.deepEqual(L.errors, []);
});
