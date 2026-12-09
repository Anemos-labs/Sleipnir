// frontier-help.test.mjs: frontier help on the page. New session turns it on for the session (--frontier and its flags, sent as
// spec.frontier) only when it is checked; Settings › Agents keeps it for every session (POST /api/frontier), with a preset of when to
// ask that fills the words the agents are told.
import test from 'node:test';
import assert from 'node:assert/strict';
import { boot, FakeEvent } from './pagedom.mjs';

const plain = x => JSON.parse(JSON.stringify(x));
const PRESETS = [{ id: 'stuck', name: 'When stuck', text: 'Ask when stuck.' }, { id: 'architect', name: 'Architect', text: 'Ask for the plan.' }];
const view = saved => ({ saved: Object.assign({ enabled: false }, saved || {}), presets: PRESETS, agents: [{ id: 'claude-acp', name: 'Claude Code', program: 'claude', installed: true }, { id: 'codex-acp', name: 'Codex', program: 'codex', installed: false }], file: '~/.sleipnir/config.json' });

test('New session: off unless checked; checked, its box opens and the command line and the request carry it', async () => {
  const L = await boot({ route: (m, p) => (m === 'GET' && p === '/api/frontier' ? view() : undefined) });
  await L.step(1); L.SL.data.load('frontier'); await L.settle();
  L.SL.ui.dialogs.newSession({ cwd: '/p/a' }); await L.settle(); L.advance(200); await L.settle();
  const D = L.SL.ui.dialogs;
  assert.equal(L.$('#nsFrontier').checked, false); assert.equal(L.$('#nsFrBox').hidden, true);
  assert.equal(D.frontierSent({}), null, 'not checked: nothing is sent, the configuration decides');
  const cb = L.$('#nsFrontier'); cb.checked = true; cb.dispatchEvent(new FakeEvent('change', { bubbles: true })); await L.settle();
  assert.equal(L.$('#nsFrBox').hidden, false);
  const sel = L.$('#nsFrPreset'); sel.value = 'architect'; sel.dispatchEvent(new FakeEvent('change', { bubbles: true })); await L.settle();
  assert.equal(L.$('#nsFrGuidance').value, 'Ask for the plan.', 'a preset fills the words');
  assert.deepEqual(plain(D.frontierSent({ frontier: true, frontierGuidance: 'architect', 'frontier-access': 'read', frontierCalls: '3' })), { enabled: true, access: 'read', maxCalls: 3, guidance: 'architect' });
  assert.deepEqual(plain(D.frontierSent({ frontier: true, frontierGuidance: 'stuck' })), { enabled: true, access: 'question', guidance: 'stuck' }, 'what is shown is sent, the defaults too');
  assert.match(D.cliLine({ cwd: '/p', mode: 'default', frontier: true, frontierGuidance: 'architect' }), /--frontier --frontier-access question --frontier-guidance architect/);
  assert.deepEqual(L.errors, []);
});

test('Settings › Agents: the card turns frontier help on for every session and keeps a preset of when to ask', async () => {
  let saved = view();
  const L = await boot({ route: (m, p, init) => {
    if (m === 'GET' && p === '/api/frontier') return saved;
    if (m === 'GET' && p.startsWith('/api/agents')) return { saved: { models: [] }, defaults: { models: [], maxConcurrent: 64, maxTotal: 1000, maxDepth: 3, maxChildren: 32 }, kinds: ['code'], file: '~/.sleipnir/config.json', sources: {} };
    if (m === 'POST' && p === '/api/frontier') { saved = view(JSON.parse(init.body)); return { ok: true, view: saved }; }
    return undefined;
  } });
  await L.step(1); L.SL.ui.settingsPage('agents'); L.advance(100); await L.settle(); await L.step(1); await L.settle();
  const posts = () => L.posts.filter(p => p.path === '/api/frontier').map(p => p.body);
  assert.ok(L.$('[data-slot="settings.agents.frontier"]'), 'the card is on the Agents page');
  assert.equal(L.$('#frPreset'), null, 'off: nothing else to set');
  const on = L.$('#frEnabled'); on.checked = true; on.dispatchEvent(new FakeEvent('change', { bubbles: true })); await L.settle();
  assert.equal(posts().at(-1).enabled, true);
  assert.ok(L.$('#frPreset'), 'on: the rest shows');
  assert.match(L.$('[data-slot="settings.agents.frontier"]').textContent, /codex is not installed/);
  const sel = L.$('#frPreset'); sel.value = 'architect'; sel.dispatchEvent(new FakeEvent('change', { bubbles: true })); await L.settle();
  assert.deepEqual([posts().at(-1).enabled, posts().at(-1).guidance], [true, 'architect']);
  assert.equal(L.$('#frGuidance').textContent, 'Ask for the plan.', 'the words of the preset (the page harness reads a drawn textarea by its text)');
  L.$('[data-seg="fraccess"][data-v="read"]').click(); await L.settle();
  assert.equal(posts().at(-1).access, 'read');
  const ta = L.$('#frGuidance'); ta.value = 'only when a test fails twice'; ta.dispatchEvent(new FakeEvent('change', { bubbles: true })); await L.settle();
  assert.equal(posts().at(-1).guidance, 'only when a test fails twice', 'own words are kept as written');
  assert.deepEqual(L.errors, []);
});

test('New session: what it shows of saved frontier settings is what it sends, and a choice of the defaults overrides them', async () => {
  const saved = { enabled: false, access: 'read', guidance: 'architect', maxCalls: 9 };
  const D = (await boot()).SL.ui.dialogs;
  assert.deepEqual(plain(D.frontierSent({ frontier: true }, saved)), { enabled: true, access: 'read', guidance: 'architect' }, 'nothing chosen: the saved access and guidance, sent');
  assert.deepEqual(plain(D.frontierSent({ frontier: true, 'frontier-access': 'question', frontierGuidance: 'stuck' }, saved)), { enabled: true, access: 'question', guidance: 'stuck' },
    'question and the first preset chosen are sent, so the saved read and architect do not come back');
  assert.equal(D.frontierShown({}, saved).calls, 9, 'the questions shown when none is typed are the saved limit');
  assert.equal(D.frontierShown({}, {}).calls, 5);
});

test('New session: opened before the saved settings arrive, frontier help is drawn again with them; saved on, the session\'s own choices stay open', async () => {
  const L = await boot({ route: (m, p) => (m === 'GET' && p === '/api/frontier' ? view({ enabled: true, access: 'read', guidance: 'architect', maxCalls: 9 }) : undefined) });
  await L.step(1);
  L.SL.ui.dialogs.newSession({ cwd: '/p/a' }); await L.settle(); L.advance(200); await L.settle();
  const cb = L.$('#nsFrontier');
  assert.equal(cb.checked, true, 'saved on: checked'); assert.equal(cb.disabled, true, 'and turned off only in Settings');
  assert.equal(L.$('#nsFrBox').hidden, false, 'the session\'s access, questions and guidance can be chosen');
  assert.equal([...L.$('#nsFrPreset').querySelectorAll('option')].find(o => o.hasAttribute('selected')).getAttribute('value'), 'architect', 'the saved guidance, once the settings arrived');
  assert.equal(L.$('#nsFrCalls').getAttribute('placeholder'), '9');
  assert.equal(L.$('[data-seg="frontier-access"][data-v="read"]').getAttribute('aria-pressed'), 'true');
  L.$('[data-seg="frontier-access"][data-v="question"]').click(); await L.settle();
  assert.match(L.$('#nsCli').textContent, /--frontier --frontier-access question --frontier-guidance architect/, 'the command line carries the session\'s choice');
  assert.deepEqual(L.errors, []);
});

test('"my own words" holds: the words in the box become the guidance, in Settings › Agents and in New session', async () => {
  let saved = view({ enabled: true, guidance: 'architect' });
  const L = await boot({ route: (m, p, init) => {
    if (m === 'GET' && p === '/api/frontier') return saved;
    if (m === 'GET' && p.startsWith('/api/agents')) return { saved: { models: [] }, defaults: { models: [], maxConcurrent: 64, maxTotal: 1000, maxDepth: 3, maxChildren: 32 }, kinds: ['code'], file: '~/.sleipnir/config.json', sources: {} };
    if (m === 'POST' && p === '/api/frontier') { saved = view(JSON.parse(init.body)); return { ok: true, view: saved }; }
    return undefined;
  } });
  await L.step(1); L.SL.ui.settingsPage('agents'); L.advance(100); await L.settle(); await L.step(1); await L.settle();
  const selected = id => [...L.$(id).querySelectorAll('option')].find(o => o.hasAttribute('selected')).getAttribute('value');
  assert.equal(selected('#frPreset'), 'architect');
  L.$('#frGuidance').value = 'Ask for the plan.';   // a browser's box holds the drawn words; the page harness reads them as text only
  const sel = L.$('#frPreset'); sel.value = ''; sel.dispatchEvent(new FakeEvent('change', { bubbles: true })); await L.settle();
  const post = L.posts.filter(p => p.path === '/api/frontier').at(-1);
  assert.ok(post, 'the choice is saved'); assert.equal(post.body.guidance, 'Ask for the plan.', 'the words, not the preset id');
  assert.equal(selected('#frPreset'), '', 'drawn again, the card still says my own words');

  L.SL.ui.dialogs.newSession({ cwd: '/p/a' }); await L.settle(); L.advance(200); await L.settle();
  saved = view({ guidance: 'architect' }); L.SL.data.load('frontier'); await L.settle();
  const cb = L.$('#nsFrontier'); cb.checked = true; cb.dispatchEvent(new FakeEvent('change', { bubbles: true })); await L.settle();
  const ns = L.$('#nsFrPreset'); ns.value = 'architect'; ns.dispatchEvent(new FakeEvent('change', { bubbles: true })); await L.settle();
  L.$('#nsFrGuidance').value = 'Ask for the plan.';
  const ns2 = L.$('#nsFrPreset'); ns2.value = ''; ns2.dispatchEvent(new FakeEvent('change', { bubbles: true })); await L.settle();
  L.SL.data.load('frontier'); await L.settle();   // the saved settings arrive again: the box is drawn anew from the session's state
  assert.equal(selected('#nsFrPreset'), '', 'New session keeps my own words selected when it draws the box again');
  assert.equal(L.$('#nsFrGuidance').textContent, 'Ask for the plan.');
  assert.deepEqual(L.errors, []);
});
