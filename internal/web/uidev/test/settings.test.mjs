// settings.test.mjs: the eight Settings pages (98-ui-settings.js): the pages of an earlier version and where they went, the sections each
// page draws, the empty states, the filters, the model changes that wait for Apply, the rules in force, the ledger and the key tags, and the
// markup of every page with hostile text in every field the server fills. The Agents page's form is in settings-agents.test.mjs.
import test from 'node:test';
import assert from 'node:assert/strict';
import { page, EVIL, hasMarkup, scriptAttrs } from './pages-harness.mjs';

const MODULES = ['91-views-b.js', '98-ui-settings.js'];
/** Settings with the dialogs' helpers its Agents page draws its rows with. */
const WITH_SHEETS = ['91-views-b.js', '87b-ui-folder.js', '87-ui-sheets.js', '98-ui-settings.js'];
const plain = x => JSON.parse(JSON.stringify(x));
const setup = () => page({ modules: MODULES });
const session = o => Object.assign({ id: 'shop', name: 'shop', roster: [{ id: 'main', depth: 0, model: 'a/m' }, { id: 'be-1', parent: 'main', depth: 1, name: 'be-1', work: 'code', model: 'a/w' }], wm: {}, m: {}, meta: { model: 'a/m', mode: 'default', effort: 'default', budget: 0, roleModels: {}, rules: [], cwd: '/p', trustProject: true } }, o || {});
const MODELS = [
  { ref: 'a/cheap', ctx: 8000, in: 0.1, out: 0.4, tools: true, reasoning: false },
  { ref: 'a/big', ctx: 400000, in: 5, out: 25, tools: true, reasoning: true },
  { ref: 'b/unknown', ctx: 64000, in: null, out: null, tools: false, reasoning: false },
  { ref: 'b/fav', ctx: 128000, in: 1, out: 8, tools: true, reasoning: true },
];
const st = o => Object.assign({ q: '', tools: false, reasoning: false, favs: false, maxp: '', maxo: '', minc: '' }, o || {});

test('the model filters: words, tools, reasoning, favourites, input and output price, context; favourites first', () => {
  const { SL } = setup(), S = SL.toolkit.settings, favs = new Set(['b/fav']);
  const refs = f => S.modelRows(MODELS, st(f), favs).map(m => m.ref);
  assert.deepEqual(plain(refs()), ['b/fav', 'a/cheap', 'a/big', 'b/unknown']);
  assert.deepEqual(plain(refs({ q: 'A/ BIG' })), ['a/big'], 'every word, any case');
  assert.deepEqual(plain(refs({ tools: true })), ['b/fav', 'a/cheap', 'a/big']);
  assert.deepEqual(plain(refs({ reasoning: true })), ['b/fav', 'a/big']);
  assert.deepEqual(plain(refs({ favs: true })), ['b/fav']);
  assert.deepEqual(plain(refs({ maxp: '1' })), ['b/fav', 'a/cheap'], 'a model with no price is not under any price');
  assert.deepEqual(plain(refs({ maxo: '10' })), ['b/fav', 'a/cheap']);
  assert.deepEqual(plain(refs({ minc: '128000' })), ['b/fav', 'a/big']);
});

test('the "Run as CLI" line of Models names the output price flag, not the input price', () => {
  const { SL } = setup(), c = SL.toolkit.settings.modelsCli(st({ q: 'claude', tools: true, favs: true, all: true, maxo: '5', maxp: '3', minc: '128000' }));
  assert.equal(c.label, 'models claude --tools --fav --all --max-price 5 --min-context 128000');
  assert.deepEqual(plain(c.flags), { tools: true, fav: true, all: true, 'max-price': 5, 'min-context': '128000' });
  assert.deepEqual(plain(c.pos), { WORDS: 'claude' });
  assert.equal(SL.toolkit.settings.modelsCli(st()).label, 'models');
});

test('the rules in force: the server\'s then the session\'s, a rule both carry once, the session one removable', () => {
  const { SL } = setup(), S = session({ meta: Object.assign(session().meta, { rules: [
    { effect: 'allow', rule: 'Bash(go test:*)', origin: '--allow flag' },
    { effect: 'deny', rule: 'Read(./.env)', origin: 'project config', file: '.sleipnir/config.json' },
    { effect: 'allow', rule: 'Bash(make:*)', origin: 'this session' }] }) });
  SL.D.extra.permissions = { rules: { allow: [{ rule: 'Bash(go test:*)', origin: '--allow flag' }], deny: [{ rule: 'Read(./.env)', origin: 'project config', file: '.sleipnir/config.json' }, { rule: 'Read(~/.ssh/**)', origin: 'built-in protection', fixed: true }], ask: [] } };
  const out = SL.toolkit.settings.rulesIn(S).map(r => r.effect + ' ' + r.rule + ' ' + (r.fixed ? 'locked' : 'removable'));
  assert.deepEqual(plain(out), ['deny Read(./.env) locked', 'deny Read(~/.ssh/**) locked', 'allow Bash(go test:*) removable', 'allow Bash(make:*) removable']);
});

test('how a provider\'s key is told, and what button its row gets', () => {
  const { SL } = setup(), k = SL.toolkit.settings.keyInfo;
  assert.deepEqual(plain(k({ key: 'none', state: 'no key' })), { txt: 'no key', cls: '', btn: 'in' });
  assert.deepEqual(plain(k({ key: 'none', state: 'no key needed' })), { txt: 'no key needed', cls: '', btn: '' });
  // the server's word for a local server (settings/providers.go keyNotNeeded): neither stored nor a Sign out button
  assert.deepEqual(plain(k({ key: 'not needed', state: 'no key needed' })), { txt: 'no key needed', cls: '', btn: '' });
  assert.deepEqual(plain(k({ key: 'env', env: 'X_KEY' })), { txt: '✓ env X_KEY', cls: 'ok', btn: 'out', env: true });
  assert.equal(k({ key: 'stored' }).txt, '✓ stored'); assert.equal(k({ key: 'signed in' }).txt, '✓ signed in');
});

test('the trust ledger gets the project of the tab when nobody said yes to it; a warning splits at its position', () => {
  const { SL } = setup(), S = SL.toolkit.settings;
  const T = { project: { dir: '/p', state: 'not trusted' }, files: [{ path: 'a' }, { path: 'b' }] };
  assert.deepEqual(plain(S.ledgerRows(T, [{ dir: '/q', files: 1, state: 'trusted (Oct 8)' }])).map(r => r.dir + ':' + r.state), ['/q:trusted (Oct 8)', '/p:not trusted']);
  assert.equal(S.ledgerRows({ project: { dir: '/q', state: 'trusted' }, files: [] }, [{ dir: '/q', state: 'trusted (x)' }]).length, 1);
  assert.deepEqual(plain(S.warningRow('.sleipnir/config.json:12: unknown key')), { where: '.sleipnir/config.json:12', text: 'unknown key' });
  assert.deepEqual(plain(S.warningRow('no position here')), { where: '', text: 'no position here' });
  assert.deepEqual(plain(S.promptCmds({ prompts: ['sum', 'mcp__fs__explain', { command: '/mcp__fs__x', description: 'does x' }, { name: 'y' }] }, 'fs')),
    [{ cmd: 'mcp__fs__sum', desc: '' }, { cmd: 'mcp__fs__explain', desc: '' }, { cmd: 'mcp__fs__x', desc: 'does x' }, { cmd: 'mcp__fs__y', desc: '' }]);
  assert.deepEqual(plain(S.configWarnings({ issues: [{ file: '.sleipnir/config.json', line: 12, col: 3, path: 'swarm.max_worker', message: 'unknown key', severity: 'warning' }, { message: 'no position' }] })),
    [{ where: '.sleipnir/config.json:12:3', text: 'swarm.max_worker: unknown key', sev: 'warning' }, { where: '', text: 'no position', sev: '' }]);
  assert.deepEqual(plain(S.configWarnings({ warnings: ['a.json:3: bad'] })), [{ where: 'a.json:3', text: 'bad' }], 'a server that sends only lines');
  assert.equal(S.dayTxt('2026-10-08'), 'Oct 8');
});

test('every page shows hostile text of the server as text', () => {
  const { SL } = page({ modules: WITH_SHEETS }), X = SL.D.extra, G = SL.G, D = SL.D, S = session({ name: EVIL });
  S.meta.model = EVIL; S.meta.rules = [{ effect: 'allow', rule: EVIL, origin: EVIL, file: EVIL, note: EVIL }]; S.meta.roleModels = { judge: EVIL }; S.roster[1].model = EVIL; S.roster[1].name = EVIL; S.meta.cwd = EVIL;
  D.modelsNote = EVIL; D.models = [{ ref: EVIL, ctx: 1000, in: 1, out: 2, tools: true, reasoning: true }]; D.modelErrors = [EVIL]; D.serviceOrder = ['judge', EVIL]; D.efforts = ['default', EVIL];
  X.permissions = { modes: [{ id: EVIL, danger: false, text: EVIL }, { id: 'yolo' + EVIL, danger: true, text: EVIL }], order: [EVIL], managerWrites: { text: EVIL, note: EVIL }, testsPreset: { summary: EVIL, rules: [EVIL] }, rules: { allow: [{ rule: EVIL, origin: EVIL, file: EVIL, note: EVIL }], deny: [], ask: [] } };
  X.trust = { project: { dir: EVIL, state: 'changed: ' + EVIL, savedDay: EVIL, digest: EVIL, unlocks: EVIL }, files: [{ path: EVIL, kind: EVIL, bytes: EVIL, hash: EVIL }], covers: EVIL, ledger: [], question: { options: [EVIL] } };
  G.trustDirs = [{ dir: EVIL, files: EVIL, state: 'changed since your yes: ' + EVIL }];
  G.mcp = [{ name: EVIL, origin: EVIL, transport: EVIL, state: 'running', tools: [EVIL] }, { name: 'f', origin: 'o', transport: 't', state: 'failed: ' + EVIL, tools: [] }];
  X.mcp = { servers: [{ name: EVIL, command: EVIL, args: [EVIL], server: EVIL, describe: EVIL, error: EVIL, note: EVIL, prompts: [{ command: EVIL, description: EVIL }], envRefs: [EVIL] }], sessionNote: EVIL };
  G.mcpOut = { [EVIL]: { t: 'approved ' + EVIL, cls: EVIL } };
  X.skills = [{ name: EVIL, summary: EVIL, source: EVIL, scope: EVIL, youOnly: true, note: EVIL, argumentHint: EVIL }]; X.skillsBudget = { used: EVIL, tokens: EVIL, note: EVIL };
  X.commands = [{ name: EVIL, description: EVIL, argumentHint: EVIL, source: EVIL }]; X.hooks = { events: [EVIL], configured: [{ event: EVIL, matcher: EVIL, command: EVIL, timeout: EVIL, origin: EVIL, purpose: EVIL }] };
  G.providers = [{ id: EVIL, name: EVIL, base: EVIL, key: 'env', env: EVIL, state: EVIL, keyWhere: EVIL, dialect: EVIL, usedBy: EVIL, who: EVIL, recommended: true }, { id: EVIL + '2', name: 'n', base: 'b', key: 'none', state: 'no key' }]; X.providerNote = EVIL;
  X.config = { layers: [{ kind: EVIL, source: EVIL, state: EVIL, trusted: EVIL }], precedence: EVIL, effective: [{ key: EVIL, value: EVIL, layer: EVIL, file: EVIL, note: EVIL, below: { [EVIL]: EVIL } }], issues: [{ file: EVIL, line: 3, path: EVIL, message: EVIL, severity: EVIL }], risks: [{ file: EVIL, message: EVIL }], valid: EVIL, ok: false };
  SL.live.hello = { server: { addr: EVIL }, defaults: {}, ui: {} };
  D.agents = { saved: { models: [{ model: EVIL, work: [EVIL], command: EVIL, args: [EVIL] }, { model: 'acp:' + EVIL, command: EVIL, args: [EVIL] }], maxDepth: 2 }, session: { models: [{ model: EVIL, work: ['code'] }] }, defaults: { models: [], maxConcurrent: 64, maxTotal: 1000, maxDepth: 3, maxChildren: 32 }, kinds: ['code', EVIL], file: EVIL, sources: { [EVIL]: EVIL }, ignored: [EVIL], note: EVIL }; SL.live.addr = EVIL;
  SL.settings.title = EVIL;
  const ST = SL.toolkit.settings.newState({ page: 'models' }); ST.models.q = EVIL; ST.cfg.q = EVIL; ST.perm.arg = EVIL; ST.perm.res = { d: EVIL, why: EVIL, cls: EVIL }; ST.perm.danger = EVIL;
  const seen = [], T = SL.toolkit.settings;
  for (const [what, fns] of [['page', T.pages], ['part', T.parts]]) Object.keys(fns).forEach(name => {
    const html = fns[name](S, ST);
    assert.ok(!hasMarkup(html), 'the ' + name + ' ' + what + ' holds an element made of hostile text');
    assert.deepEqual(plain(scriptAttrs(html)), [], 'the ' + name + ' ' + what + ' has an attribute that runs script');
    if (html.includes('&lt;img')) seen.push(what + ':' + name);
  });
  ['models', 'agents', 'permissions', 'providers', 'skills', 'config'].forEach(n => assert.ok(seen.includes('page:' + n), 'the hostile text reaches the ' + n + ' page, as text'));
  ['roles', 'trust', 'mcp'].forEach(n => assert.ok(seen.includes('part:' + n), 'the hostile text reaches the ' + n + ' part, as text'));
});

test('the Permissions tester keeps its previous result while a check is on its way, and shows what the server said as text', () => {
  const { SL } = setup(), S = session(), ST = SL.toolkit.settings.newState({ page: 'permissions' });
  SL.D.extra.permissions = { modes: [], order: ['deny'], managerWrites: { text: 't', note: 'n' }, testsPreset: { summary: '', rules: [] }, rules: { allow: [], deny: [], ask: [] } };
  ST.perm.res = { d: 'ask', why: 'no rule matches', cls: 'warm' }; ST.perm.busy = true;
  const html = SL.toolkit.settings.pages.permissions(S, ST);
  assert.ok(html.includes('no rule matches') && html.includes('data-do="try" disabled'));
});

test('the projects nobody trusted, or that could not be read, are rows of the ledger with the server\'s word', () => {
  const { SL } = setup(), S = SL.toolkit.settings;
  const projects = [{ dir: '/a', trust: 'trusted', files: 3 }, { dir: '/b', trust: 'untrusted', files: 2 }, { dir: '/c', trust: 'partial', files: 9 }, { dir: '/d', trust: 'unreadable', files: 1 }, { dir: '/e', trust: 'changed', files: 4 }, { dir: '/f', trust: 'none' }, { dir: '/g', trust: 'partial' }, { dir: '/led', trust: 'partial' }];
  const rows = S.ledgerRows({ project: { dir: '/a', state: 'trusted' }, files: [] }, [{ dir: '/led', files: 2, state: 'trusted (Oct 8)' }], projects);
  assert.deepEqual(plain(rows.map(r => r.dir + ':' + r.state)), ['/led:trusted (Oct 8)', '/b:not trusted', '/c:partial', '/d:unreadable', '/e:changed since your yes', '/g:partial'], 'trusted and nothing-to-trust projects are not listed; a project in the ledger once');
  SL.D.extra.projects = projects; SL.D.extra.trust = { project: { dir: '/a', state: 'trusted' }, files: [], covers: '', ledger: [], question: { options: [] } }; SL.G.trustDirs = [];
  const page = S.parts.trust(session(), S.newState({ page: 'trust' }));
  const row = d => page.split('<tr><td class="bright mono">').find(p => p.startsWith(d + '</td>'));
  for (const [dir, word] of [['/c', 'partial'], ['/d', 'unreadable']]) {
    assert.match(row(dir), new RegExp('<span class="tag warm" title="[^"]*session only[^"]*">' + word + '</span>'), dir + ' shows the word in the tag style, with what it means');
    assert.match(row(dir), new RegExp('data-trust="' + dir + '" data-on="1">Trust these files'), dir + ' offers the trust step');
  }
  assert.match(row('/b'), /<span class="tag warm" title="">not trusted<\/span>|<span class="tag warm">not trusted<\/span>/);
});

test('trusting goes through the trust step: it gets the whole challenge, and only the id it resolves is sent', async () => {
  const challenge = { dir: '/p', files: [{ path: 'AGENTS.md', kind: 'instructions', bytes: 10, hash: 'ab' }, { path: '/p/' + EVIL, kind: 'unread' }], partial: true, confirm: 'cf_the_challenge', digest: 'd' };
  const seen = [];
  const mk = trustStep => { const t = page({ modules: MODULES, routes: call => call.path.startsWith('/api/trust/challenge') ? { status: 200, body: challenge } : call.path === '/api/trust' ? { status: 200, body: { ok: true } } : { status: 404, body: { error: 'x', code: 'not_found' } } }); if (trustStep) t.SL.ui.trustStep = trustStep; return t; };
  const posts = t => t.fetch.calls.filter(c => c.method === 'POST' && c.path === '/api/trust');
  // no step: nothing is trusted, the person is told
  let t = mk(null); assert.equal(await t.SL.toolkit.settings.trustFlow('/p'), false); assert.equal(posts(t).length, 0); assert.match(t.toasts[0][0], /nothing was trusted/);
  // declined
  t = mk(async () => null); assert.equal(await t.SL.toolkit.settings.trustFlow('/p'), false); assert.equal(posts(t).length, 0);
  // yes: the step got the challenge as the server sent it (the unread path included), and its id is what is sent
  t = mk(async (ch, o) => { seen.push([ch, o]); return ch.confirm; });
  assert.equal(await t.SL.toolkit.settings.trustFlow('/p'), true);
  assert.deepEqual(plain(seen[0][0]), challenge); assert.deepEqual(plain(seen[0][1]), { dir: '/p' });
  assert.equal(posts(t).length, 1); assert.equal(posts(t)[0].headers['X-Confirm'], 'cf_the_challenge'); assert.deepEqual(plain(posts(t)[0].body), { dir: '/p', on: true });
  assert.deepEqual(plain(t.fetch.calls.map(c => c.path)), ['/api/trust/challenge?dir=%2Fp', '/api/trust'], 'no confirmation of the page\'s own is asked for');
  // the id the step resolves is the one sent, even when it is not the challenge's
  t = mk(async () => 'cf_other'); await t.SL.toolkit.settings.trustFlow('/p'); assert.equal(posts(t)[0].headers['X-Confirm'], 'cf_other');
  // the server refuses the challenge: no step, no trust
  const bad = page({ modules: MODULES, routes: () => ({ status: 403, body: { error: 'start a session in one of the listed projects', code: 'not_a_project' } }) });
  let stepped = false; bad.SL.ui.trustStep = async () => { stepped = true; return 'x'; };
  assert.equal(await bad.SL.toolkit.settings.trustFlow('/nope'), false); assert.equal(stepped, false); assert.deepEqual(plain(bad.toasts), [['start a session in one of the listed projects', 'warm']]);
  const f = t.SL.toolkit.settings.forgetSpec([{ dir: '/a' }, { dir: EVIL }]); assert.match(f.text, /<b>2<\/b> directories/); assert.ok(!hasMarkup(f.detail)); assert.equal(f.danger, true);
});

test('a hostile project path and a hostile unread entry of the ledger are text on the Trust page', () => {
  const { SL } = setup(), S = SL.toolkit.settings;
  SL.D.extra.projects = [{ dir: '/p/' + EVIL, trust: 'partial', files: EVIL }, { dir: '/q/' + EVIL, trust: 'unreadable' }];
  SL.D.extra.trust = { project: { dir: '/p/' + EVIL, state: 'partial' }, files: [{ path: EVIL, kind: 'unread', bytes: EVIL, hash: EVIL }], covers: EVIL, ledger: [], question: { options: [EVIL] } };
  const html = S.parts.trust(session(), S.newState({ page: 'trust' }));
  assert.ok(!hasMarkup(html)); assert.deepEqual(plain(scriptAttrs(html)), []); assert.ok(html.includes('&lt;img'));
});

test('model changes wait to be applied together: only the ones that differ from what runs now, in the order of the roles', () => {
  const { SL } = setup(), S = session(), pend = SL.toolkit.settings.pendingModels;
  assert.deepEqual(plain(pend(S, { judge: 'a/big', default: 'a/m' })), [['judge', 'a/big']], 'the session already runs on a/m');
  assert.deepEqual(plain(pend(S, { judge: 'a/big', default: 'a/cheap' })), [['default', 'a/cheap'], ['judge', 'a/big']]);
  assert.deepEqual(plain(pend(S, { judge: '' })), []);
  assert.deepEqual(plain(pend(S, null)), []);
  assert.deepEqual(plain(SL.toolkit.settings.targetsOf().map(t => t[0])), ['default', 'compactor', 'judge', 'fallback', 'embedder', 'reranker', 'vision'], 'the session\'s model and the six service roles');
});

test('ten pages with plain names, grouped by scope; every id of the pages before still opens the page that has its sections', () => {
  const { SL } = page({ modules: ['83-ui-page.js'].concat(WITH_SHEETS) }), T = SL.toolkit.settings;
  assert.deepEqual(plain(T.PAGES.map(p => p[1])), ['Models', 'Budget', 'Agents & running', 'Permissions & trust', 'Defaults', 'Agents', 'Connections', 'Skills & extensions', 'Configuration', 'Appearance']);
  assert.deepEqual(plain(T.PAGES.map(p => p[2])), ['session', 'session', 'session', 'session', 'shared', 'shared', 'shared', 'shared', 'shared', 'browser'], 'the pages of one scope stand together');
  const opens = { models: 'models', roles: 'models', agents: 'agents', run: 'agents', budget: 'budget', permissions: 'permissions', trust: 'permissions', providers: 'providers', mcp: 'providers', skills: 'skills', config: 'config', look: 'look' };
  for (const [old, now] of Object.entries(opens)) assert.equal(T.pageOf(old), now, 'ui.settingsPage(\'' + old + '\') opens ' + now);
  for (const p of T.PAGES) {
    assert.ok(p[3].length > 20 && /\.$/.test(p[3]), p[0] + ': one sentence of what the page is for');
    assert.ok(p[5].length <= 28, p[0] + ': the few words under its name in the list fit');
    assert.ok(SL.pages.PAGES['settings.' + p[0]], p[0] + ' is a page of sections');
  }
  assert.equal(SL.pages.BY_ID['settings.trust.dirs'].page, 'settings.permissions', 'a section keeps its id on the page it joined');
  /* each page draws exactly the sections of its page */
  const S = session(), ST = T.newState({ page: 'models' });
  SL.D.extra.permissions = { modes: [], order: ['deny'], testsPreset: { summary: '', rules: [] }, rules: { allow: [], deny: [], ask: [] } };
  SL.D.agents = { saved: { models: [] }, session: { models: [] }, defaults: { models: [], maxConcurrent: 64, maxTotal: 1000, maxDepth: 3, maxChildren: 32 }, kinds: ['plan', 'code', 'test', 'review', 'research', 'docs'], file: '~/.sleipnir/config.json', sources: {} };
  for (const p of T.PAGES) {
    const html = T.pages[p[0]](Object.assign(S, { wm: { order: [], ag: {} } }), ST), slots = [...html.matchAll(/<section class="panel[^"]*" data-slot="([^"]+)"/g)].map(m => m[1]);
    assert.deepEqual(plain(slots), plain(SL.pages.PAGES['settings.' + p[0]].cards), p[0] + ': one section for each of its sections, in order');
  }
});

test('a tool server that is not running shows why, as /mcp does in the terminal, whether it failed or keeps trying', () => {
  const { SL } = page({ modules: WITH_SHEETS }), X = SL.D.extra, G = SL.G, T = SL.toolkit.settings;
  G.mcp = [{ name: 'stuck', origin: 'user config', transport: 'stdio', state: 'restarting', tools: [] }, { name: 'gone', origin: 'user config', transport: 'stdio', state: 'failed', tools: [] }, { name: 'ok', origin: 'user config', transport: 'stdio', state: 'running', tools: ['echo'] }];
  X.mcp = { servers: [{ name: 'stuck', error: 'initialize: no response within 4s' }, { name: 'gone', error: 'exec: not found' }, { name: 'ok', error: 'an old error' }] };
  const html = T.parts.mcp(session(), T.newState({ page: 'connections' }));
  assert.match(html, /<div class="mcpn warm mono">initialize: no response within 4s<\/div>/, 'a server that keeps trying says why it has not started');
  assert.match(html, /<div class="mcpn err mono">exec: not found<\/div>/, 'a server that failed says why');
  assert.doesNotMatch(html, /an old error/, 'a running server shows no error');
});

test('an empty list says what will appear there and what puts it there', () => {
  const { SL } = setup(), T = SL.toolkit.settings, S = session(), ST = T.newState({ page: 'models' });
  SL.G.mcp = []; SL.G.providers = []; SL.D.extra.skills = []; SL.D.extra.commands = []; SL.D.extra.hooks = { events: [], configured: [] }; SL.D.extra.config = null;
  SL.D.extra.trust = { project: { dir: '/p', state: 'trusted' }, files: [], covers: '', ledger: [], question: { options: [] } }; SL.G.trustDirs = []; SL.D.extra.projects = [];
  const text = h => h.replace(/<[^>]*>/g, ' ').replace(/\s+/g, ' ');
  assert.match(text(T.parts.mcp(S, ST)), /No tool server is configured\. A server you add under "mcp" in your configuration file/);
  assert.match(text(T.parts.providers(S, ST)), /No provider yet\. The providers of your configuration appear here/);
  const sk = text(T.parts.skills(S, ST));
  assert.match(sk, /No skill yet\. A folder with a SKILL\.md/); assert.match(sk, /No command of your own yet\. A markdown file/); assert.match(sk, /No hook is configured\. A hook you add/);
  assert.match(text(T.parts.config(S, ST)), /The configuration has not arrived yet\./);
  const tr = text(T.parts.trust(S, ST));
  assert.match(tr, /No directory yet\. A project appears here when you trust its files/); assert.match(tr, /no file of its own that the harness reads/);
  SL.D.models = []; assert.match(text(T.parts.models(S, ST)), /The catalogue is empty: the models of every provider you are signed in to appear here/);
});


test('a service role that needs a kind of model is offered only that kind, and its first choice says what it does without one', () => {
  const { SL } = page({ modules: WITH_SHEETS }), D = SL.D, S = session(), T = SL.toolkit.settings;
  D.models = MODELS; D.serviceOrder = ['compactor', 'judge', 'fallback', 'embedder', 'reranker', 'vision'];
  D.embedders = ['e/embed-small']; D.rerankers = []; D.vision = ['v/see'];
  S.meta.roleModels = {};
  const opts = r => { const html = T.parts.roles(S, T.newState({ page: 'roles' })), m = new RegExp('<select data-role="' + r + '"[^>]*>(.*?)</select>').exec(html); assert.ok(m, 'a list for ' + r); return [...m[1].matchAll(/<option([^>]*)>([^<]*)<\/option>/g)].map(x => { const v = /value="([^"]*)"/.exec(x[1]); return v && v[1] ? v[1] : x[2]; }); };
  assert.deepEqual(opts('embedder'), ['none: search by keyword', 'e/embed-small'], 'the embedder is offered the embedding models only');
  assert.deepEqual(opts('reranker'), ['none', 'no reranking model: no provider with a key offers one'], 'no reranker: said, and no chat model offered');
  assert.deepEqual(opts('vision'), ['none: each agent’s own model', 'v/see'], 'the vision role is offered the models that take images');
  assert.deepEqual(opts('judge'), ['the session’s model', 'a/cheap', 'a/big', 'b/unknown', 'b/fav'], 'the judge is offered the chat models');
  assert.equal(opts('compactor')[0], 'each agent’s own model');
  assert.equal(opts('fallback')[0], 'none');
  // the memory roles' first choice follows memory.semantic: provider takes the provider's own model of the kind, off uses neither
  D.memorySemantic = 'provider';
  assert.equal(opts('embedder')[0], 'the provider’s embedding model, if it lists one; else search by keyword');
  assert.equal(opts('reranker')[0], 'the provider’s reranking model, if it lists one; else none');
  D.memorySemantic = 'off';
  assert.match(opts('embedder')[0], /memory\.semantic is off/);
  assert.match(opts('reranker')[0], /memory\.semantic is off/);
  D.memorySemantic = 'roles';
  // a model a role already has stays in its list even when the catalogue does not offer it now
  S.meta.roleModels = { embedder: 'x/old-embed' };
  assert.ok(opts.call(null, 'embedder') && T.parts.roles(S, T.newState({ page: 'roles' })).includes('<option value="x/old-embed" selected>x/old-embed</option>'));
  // the lists are grouped by provider, Heimdallm's first, each model named without its provider (the group says it)
  D.models = [{ ref: 'a/cheap', provider: 'a' }, { ref: 'heimdallm/qwen/q1', provider: 'heimdallm' }]; SL.G.favs = new Set(['a/cheap']);
  D.providers = [{ id: 'heimdallm', name: 'Heimdallm' }, { id: 'a', name: 'Provider A' }];
  const html = T.parts.roles(S, T.newState({ page: 'roles' })), judge = new RegExp('<select data-role="judge"[^>]*>(.*?)</select>').exec(html)[1];
  assert.deepEqual([...judge.matchAll(/<optgroup label="([^"]*)">/g)].map(x => x[1]), ['Heimdallm', 'Provider A']);
  assert.match(judge, /<option value="heimdallm\/qwen\/q1" title="heimdallm\/qwen\/q1">q1<\/option>/, 'a model is named without its family');
  assert.match(judge, /<option value="a\/cheap" title="a\/cheap">★ cheap<\/option>/, 'a favorite is starred');
});

test('the catalogue chosen for the embedder, reranker or vision role lists the models of that kind, not the chat models', () => {
  const { SL } = page({ modules: WITH_SHEETS }), D = SL.D, S = session(), T = SL.toolkit.settings;
  D.models = MODELS; D.serviceOrder = ['compactor', 'judge', 'fallback', 'embedder', 'reranker', 'vision'];
  D.embedders = ['e/embed-small']; D.rerankers = []; D.vision = ['a/big'];
  const uses = role => { const ST = T.newState({ page: 'models' }); ST.models.role = role; return [...T.parts.models(S, ST).matchAll(/data-use="([^"]*)"/g)].map(m => m[1]); };
  assert.deepEqual(uses('judge'), ['a/cheap', 'a/big', 'b/unknown', 'b/fav'], 'a chat role: the chat models');
  assert.deepEqual(uses('embedder'), ['e/embed-small'], 'the embedder: the embedding models only');
  assert.deepEqual(uses('vision'), ['a/big'], 'the vision role: the models that take images, with what the catalogue knows of them');
  const ST = T.newState({ page: 'models' }); ST.models.role = 'reranker';
  const html = T.parts.models(S, ST);
  assert.deepEqual([...html.matchAll(/data-use="([^"]*)"/g)], [], 'no reranking model: no chat model is offered in its place');
  assert.match(html, /no reranking model: no provider with a key offers one/);
});
