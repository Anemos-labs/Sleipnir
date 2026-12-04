// settings-agents.test.mjs: Settings › Agents (98-ui-settings.js) on the shipped page booted on the fake DOM: the delegation policy the
// configuration has (GET /api/agents) becomes the form (#agentsForm: a row .agm-row per model with its kinds of work, the limits with the
// defaults as placeholders, the external agents), an edit is saved whole (POST /api/agents {policy}) with #agentsSave, and a policy that
// adds an external agent's command is confirmed for the scope the server names (428 confirm_required, agents.external:...) before it is
// sent again; a confirmation the person declines saves nothing and says so.
import test from 'node:test';
import assert from 'node:assert/strict';
import { boot, FakeEvent } from './pagedom.mjs';

const VIEW = { saved: { models: [{ model: 'anthropic/haiku', work: ['test', 'research'], maxConcurrent: 4 }], maxDepth: 2 },
  session: { models: [], maxConcurrent: 64, maxTotal: 1000, maxDepth: 3, maxChildren: 32 },
  defaults: { models: [], maxConcurrent: 64, maxTotal: 1000, maxDepth: 3, maxChildren: 32 }, kinds: ['plan', 'code', 'test', 'review', 'research', 'docs'],
  file: '~/.sleipnir/config.json', sources: { 'agents.models': '~/.sleipnir/config.json' } };

async function open(o) {
  o = o || {}; const asked = [];
  const L = await boot({ route(method, p, init) {
    if (method === 'GET' && p === '/api/agents/registry') return { agents: [{ id: 'opencode', name: 'OpenCode', how: 'installed', command: 'opencode acp' }, { id: 'auggie', name: 'Auggie', how: 'npx', command: 'npx -y auggie' }, { id: 'cursor', name: 'Cursor', how: 'no', why: 'Cursor is not installed: put cursor-agent on PATH' }] };
    if (method === 'GET' && p.startsWith('/api/agents')) return JSON.parse(JSON.stringify(VIEW));
    if (method === 'POST' && p === '/api/confirm') return { id: 'cid-' + JSON.parse(init.body).scope, scope: JSON.parse(init.body).scope, expires_in: 60 };
    if (method === 'POST' && p === '/api/agents') {
      const body = JSON.parse(init.body), confirmed = (init.headers || {})['X-Confirm'];
      if (body.policy.models.some(m => /^acp:/.test(m.model)) && !confirmed) return { _status: 428, error: 'keeping this command needs your confirmation', code: 'confirm_required', detail: { scope: 'agents.external:0123456789abcdef', reasons: ['runs claude-acp --stdio'] } };
      return { ok: true, file: '~/.sleipnir/config.json', saved: body.policy };
    }
    return undefined;
  } });
  L.SL.api.cfg.askConfirm = async q => { asked.push(q); return o.decline ? false : true; };
  L.SL.ui.settingsPage('agents'); await L.step(0.2); await L.settle();
  return Object.assign(L, { asked });
}
const fire = (el, type) => el.dispatchEvent(new FakeEvent(type, { bubbles: true }));
const saves = L => L.posts.filter(p => p.path === '/api/agents');

test('the policy of the configuration is the form: a row per model with its kinds, the limits with the defaults as placeholders', async () => {
  const L = await open();
  assert.ok(L.$('#agentsForm'), 'the form is drawn');
  const rows = L.doc.querySelectorAll('#agentsForm .agm-row');
  assert.equal(rows.length, 1);
  assert.equal(rows[0].querySelector('.agm-model').value, 'anthropic/haiku');
  assert.deepEqual(rows[0].querySelectorAll('[data-agk]').filter(c => c.checked).map(c => c.dataset.agk), ['test', 'research']);
  assert.equal(rows[0].querySelector('[data-agm="max"]').value, '4');
  assert.equal(L.$('#agc-maxDepth').value, '2'); assert.equal(L.$('#agc-maxConcurrent').getAttribute('placeholder'), '64');
  assert.equal(L.$('#agOff').checked, true, 'child agents are on');
  assert.equal(L.$('#agentsSave').disabled, true, 'nothing to save yet');
  assert.deepEqual(L.errors, []);
});

test('an edit is saved whole: a model added for code work, a limit changed', async () => {
  const L = await open();
  L.$('[data-do="ag-add"]').click(); await L.settle();
  const row = L.doc.querySelectorAll('#agentsForm .agm-row')[1], m = row.querySelector('.agm-model');
  m.value = 'anthropic/sonnet'; fire(m, 'input');
  const code = row.querySelector('[data-agk="code"]'); code.checked = true; fire(code, 'change');
  const cap = L.$('#agc-maxConcurrent'); cap.value = '6'; fire(cap, 'input');
  await L.settle();
  assert.equal(L.$('#agentsSave').disabled, false, 'there is something to save');
  L.$('#agentsSave').click(); await L.settle(); await L.step(0.1);
  const s = saves(L); assert.equal(s.length, 1);
  assert.deepEqual(s[0].body.policy.models, [{ model: 'anthropic/haiku', work: ['test', 'research'], maxConcurrent: 4 }, { model: 'anthropic/sonnet', work: ['code'] }]);
  assert.equal(s[0].body.policy.maxConcurrent, 6); assert.equal(s[0].body.policy.maxDepth, 2);
  assert.equal(s[0].confirm, '', 'no confirmation for models of providers');
  assert.equal(L.asked.length, 0);
  assert.deepEqual(L.errors, []);
});

test('an external agent\'s command is confirmed for the scope the server names, then sent again with it', async () => {
  const L = await open();
  L.$('[data-do="agx-add"]').click(); await L.settle();
  const set = (f, v) => { const i = L.$('.agx-row [data-agxf="' + f + '"]'); i.value = v; fire(i, 'input'); fire(i, 'change'); };
  set('name', 'claude'); set('command', 'claude-acp'); set('args', '--stdio'); await L.settle();
  L.$('#agentsSave').click(); await L.settle(); await L.step(0.1); await L.settle();
  assert.equal(L.asked.length, 1, 'the person is asked'); assert.equal(L.asked[0].scope, 'agents.external:0123456789abcdef');
  const s = saves(L); assert.equal(s.length, 2, 'refused, then sent again');
  assert.equal(s[1].confirm, 'cid-agents.external:0123456789abcdef', 'with an id for exactly that scope');
  const ext = s[1].body.policy.models.find(m => m.model === 'acp:claude');
  assert.ok(ext, 'the external agent is a model acp:NAME'); assert.equal(ext.command, 'claude-acp'); assert.deepEqual(ext.args, ['--stdio']);
  assert.deepEqual(L.errors, []);
});

test('a declined confirmation saves nothing and says so', async () => {
  const L = await open({ decline: true });
  L.$('[data-do="agx-add"]').click(); await L.settle();
  for (const [f, v] of [['name', 'claude'], ['command', 'claude-acp']]) { const i = L.$('.agx-row [data-agxf="' + f + '"]'); i.value = v; fire(i, 'input'); fire(i, 'change'); }
  await L.settle();
  L.$('#agentsSave').click(); await L.settle(); await L.step(0.1); await L.settle();
  assert.equal(saves(L).length, 1, 'only the refused request');
  assert.match(L.$('.agbar').textContent, /Not saved: the command of the external agent was not confirmed/);
});

test('turning child agents off is a switch, and what is sent says so', async () => {
  const L = await open();
  const off = L.$('#agOff'); off.checked = false; fire(off, 'change'); await L.settle();
  L.$('#agentsSave').click(); await L.settle(); await L.step(0.1);
  assert.equal(saves(L)[0].body.policy.off, true);
});

test('the review mode and a model\'s family are saved with the policy; the default cross-family is not written', async () => {
  const L = await open();
  assert.equal(L.$('[data-seg="agreview"][data-v="cross-family"]').getAttribute('aria-pressed'), 'true', 'cross-family is the default');
  const fam = L.doc.querySelectorAll('#agentsForm .agm-row')[0].querySelector('[data-agm="family"]');
  assert.equal(fam.value, '', 'no family saved: read from the reference');
  fam.value = 'anthropic'; fire(fam, 'input');
  L.$('[data-seg="agreview"][data-v="any"]').click(); await L.settle();
  assert.equal(L.$('[data-seg="agreview"][data-v="any"]').getAttribute('aria-pressed'), 'true');
  L.$('#agentsSave').click(); await L.settle(); await L.step(0.1);
  const s = saves(L); assert.equal(s.length, 1);
  assert.equal(s[0].body.policy.review, 'any');
  assert.equal(s[0].body.policy.models[0].family, 'anthropic');
  L.$('[data-seg="agreview"][data-v="cross-family"]').click(); await L.settle();
  L.$('#agentsSave').click(); await L.settle(); await L.step(0.1);
  assert.equal(saves(L)[1].body.policy.review, undefined, 'the default is not written');
  assert.deepEqual(L.errors, []);
});

test('an agent of the ACP registry is added by its id, with the command the registry names; one that needs installing says why', async () => {
  const L = await open();
  L.$('[data-do="agx-reg"]').click(); await L.settle();
  const text = L.$('.reglist').textContent;
  assert.match(text, /Installed.*OpenCode.*Run through npx or uvx.*Auggie.*Need installing.*Cursor is not installed/s);
  assert.equal(L.$('[data-regadd="cursor"]'), null, 'what cannot start cannot be added');
  L.$('[data-regadd="opencode"]').click(); await L.settle(); L.SL.ui.closeModal();
  L.$('#agentsSave').click(); await L.settle(); await L.step(0.1); await L.settle();
  assert.deepEqual(saves(L)[1].body.policy.models.find(m => /^acp:/.test(m.model)), { model: 'acp:opencode' });
  assert.deepEqual(L.errors, []);
});

test('a Settings control drawn again keeps the focus: Sign in… that became Sign out after a key was saved', async () => {
  let rows = [{ id: 'acme', name: 'Acme', base: 'https://a.example/v1', key: 'none', state: 'no key' }, { id: 'zed', name: 'Zed', base: 'https://z.example/v1', key: 'none', state: 'no key' }];
  const L = await boot({ route: (m, p) => m === 'GET' && p === '/api/providers' ? { providers: rows } : undefined });
  L.SL.ui.settingsPage('providers'); await L.step(0.2); await L.settle();
  const before = L.$('button[data-prov="zed"]'); assert.ok(before, 'the row of zed has its button'); before.focus();
  rows = [rows[0], Object.assign({}, rows[1], { key: 'stored', state: 'connected' })];
  await L.SL.data.load('providers'); await L.step(0.2); await L.settle();
  const after = L.$('button[data-prov="zed"]');
  assert.ok(after !== before, 'the page was drawn again');
  assert.match(after.textContent, /Sign out/);
  assert.ok(L.doc.activeElement === after, 'the focus is on the same row\'s button, not on ' + L.doc.activeElement.localName);
});
