/* 98-ui-settings.js: Settings, eight pages in three groups. A page reads the session or the shared state and changes it only through SL.act
 * (or the server's own routes where the answer is the point), so a change made here shows everywhere at once: the mode menu, the top bar,
 * the status line, the conversation.
 *   this session   Models · Budget · Permissions & trust
 *   every session  Defaults (the model, permission mode and GitHub access a new session starts with) · Agents · Connections (providers
 *                  and tool servers) · Skills & extensions · Configuration   (and a way to Plugins)
 * Each page says at its head which it changes: this session only, or every session (with the file it writes), or this browser.
 *   this browser   Appearance
 * The pages of an earlier version (roles, trust, mcp, run) are parts of these: ui.settingsPage(<old id>) opens the page that has them and
 * brings their first section into view (ALIAS). A switch here that a plugin also owns (built-in skills) says that it is the plugin and
 * leads to it on the Plugins page. The Agents page edits the delegation policy (GET and POST /api/agents): which models child agents may
 * run on, for which kinds of work, the limits of the agent tree, and the external agents with the commands that start them; keeping a
 * command of an external agent needs the confirmation the server asks for (agents.external:<d16>).
 * Text from files, servers and models is data: it goes through esc(). A provider key typed in the Providers page is sent once and never
 * comes back: the page only learns which providers are connected. Nothing a page shows or keeps is a secret. */
(function (SL) {
  'use strict';
  const U = SL.u, { $, $$, esc, fmtK, fmtUsd, fmtN, agCol } = U, D = SL.D, G = SL.G, X = D.extra, calc = SL.calc, ui = SL.ui = SL.ui || {}, TK = SL.toolkit = SL.toolkit || {};
  const net = TK.net, arr = x => Array.isArray(x) ? x : [];
  /** The saves of the cards that write the user's file, one queue per card (queuedSave): they belong to the page, so that a save outlives
   *  the view that made it and a view opened again queues behind it. */
  const saveQueues = {};
  /** The pages: [id, title, group, what it is for (one sentence), the parts it draws (the pages of an earlier version, which name the
   *  data it loads), the few words the list of pages shows under its title]. */
  const PAGES = [
    ['models', 'Models', 'session', 'Choose the model the session runs on, the models of its service roles, and how hard they think.', ['models', 'roles'], 'session model, service roles'],
    ['budget', 'Budget', 'session', 'What this session has spent, by agent, and the most it may spend.', ['budget'], 'spend and its limit'],
    ['launch', 'Agents & running', 'session', 'How many child agents this session runs and how deep, and how it runs: compaction, the global memory, the sandbox of its commands and frontier help; a change applies at once.', ['launch'], 'child agents, sandbox'],
    ['permissions', 'Permissions & trust', 'session', 'What the agents may do without asking you, and whether this project’s own files are used.', ['permissions', 'trust'], 'what runs without asking'],
    ['defaults', 'Defaults', 'shared', 'What every new session starts with: its model, its permission mode, its GitHub access and the share of the machine its agents’ commands use. New session starts from these.', ['defaults'], 'model, mode, GitHub, machine'],
    ['agents', 'Agents', 'shared', 'Which models child agents may run on, for which kinds of work, and how large the agent tree may grow.', ['agents'], 'delegation and its limits'],
    ['providers', 'Connections', 'shared', 'Where the models are reached and whether you are signed in, and the tool servers (MCP) the agents can call.', ['providers', 'mcp'], 'providers, tool servers'],
    ['skills', 'Skills & extensions', 'shared', 'The skills the model can load, your own commands and the hooks around the tools, read from files.', ['skills'], 'skills, commands, hooks'],
    ['config', 'Configuration', 'shared', 'Which configuration file set each value, and what the configuration warns about.', ['config'], 'where each value came from'],
    ['look', 'Appearance', 'browser', 'The colour theme, how this page moves, its notifications and its keys.', ['look'], 'theme, motion, keys'],
  ];
  /** The page ids of an earlier version: old id -> [the page that has it now, the section to bring into view]. */
  const ALIAS = { roles: ['models', 'settings.roles.roles'], trust: ['permissions', 'settings.trust.project'], mcp: ['providers', 'settings.mcp.servers'], run: ['agents', 'settings.agents.policy'], git: ['permissions', 'settings.permissions.git'] };
  /** The page an id opens (an old id opens the page it joined; an unknown id the first page). */
  const pageOf = id => (ALIAS[id] ? ALIAS[id][0] : PAGES.some(p => p[0] === id) ? id : 'models');
  const GROUPS = { session: 'This session', shared: 'Every session', browser: 'This browser' };
  /** The plugins a control of Settings also is: the control says so and leads to it (plugin id, its title when there is no catalogue). */
  const PLUGIN_OF = { builtinSkills: ['builtin-skills', 'Built-in skills'] };
  /** "the Built-in skills plugin (on by default)" and the button that opens it on the Plugins page. */
  function pluginNote(k) {
    const [id, t] = PLUGIN_OF[k], p = SL.plugins && SL.plugins.find ? SL.plugins.find(id) : null, title = (p && p.title) || t;
    const st = p ? (p.core || p.enabled ? 'on' : 'off') + ' by default' : '';
    return '<span class="plgref">' + tag('plugin', 'info', 'this switch is the ' + title + ' plugin') + ' <span class="dim">the <b>' + esc(title) + '</b> plugin' + (st ? ', ' + st : '') + '</span> <button class="btn sm lnk" type="button" data-do="open-plugins" data-plg="' + esc(id) + '">Plugins ›</button></span>';
  }
  const EFFORTS = ['default', 'none', 'minimal', 'low', 'medium', 'high', 'xhigh', 'max'];
  const efforts = () => D.efforts && D.efforts.length ? D.efforts : EFFORTS;
  const tag = (t, c, title) => '<span class="tag ' + (c || '') + '"' + (title ? ' title="' + esc(title) + '"' : '') + '>' + esc(t) + '</span>';
  const seg = (name, list, cur, label) => '<div class="seg" role="group" aria-label="' + esc(label || name) + '">' + list.map(v => { const val = Array.isArray(v) ? v[0] : v, lab = Array.isArray(v) ? v[1] : v; return '<button type="button" data-seg="' + name + '" data-v="' + esc(val) + '" aria-pressed="' + (String(val) === String(cur)) + '">' + esc(lab) + '</button>'; }).join('') + '</div>';
  /** A row of a section: its label (and the command-line flag it stands for, as secondary text), what it does in a line, and the control. */
  const row = (l, inner, hint, id, flag) => '<div class="setrow"><div class="sl"><label' + (id ? ' for="' + id + '"' : '') + '>' + l + '</label>' + (flag ? '<span class="setflag mono">' + esc(flag) + '</span>' : '') + (hint ? '<small>' + hint + '</small>' : '') + '</div><div class="sc2">' + inner + '</div></div>';
  /** An empty state: what will appear here, and what starts it. */
  const empty = (what, how) => '<p class="stubnote setempty">' + what + (how ? ' <span class="dim">' + how + '</span>' : '') + '</p>';
  const card = (id, title, right, inner, cls, domId) => '<section class="panel setpanel ' + (cls || '') + '" data-slot="' + id + '"' + (domId ? ' id="' + domId + '"' : '') + '><div class="ph"><h2>' + title + '</h2><div class="r">' + (right || '') + '</div></div><div class="setcard">' + inner + '</div></section>';
  const cli = (path, label, attr) => '<button class="btn sm" type="button" data-cli="' + esc(path) + '"' + (attr || '') + ' title="run it in the command runner">Run as CLI <span class="mono">' + esc(label || path) + '</span></button>';
  const agColor = id => esc(agCol(id));
  /** A switch of a start flag: saved for the session (PATCH .../launch) and applied at once, the session starting again with its
   *  conversation (applyNow). */
  const sw = (k, on, label) => '<label class="tgl" title="applies at once: the session starts again with its conversation"><input type="checkbox" role="switch" id="rf-' + k + '" data-flag="' + k + '"' + (on ? ' checked' : '') + ' aria-label="' + esc(label) + '"><span class="trk"></span></label>';
  /** an agent's model as the catalogue names it: a model that is no ref of models (default: the catalogue) takes the one ref that ends
   *  with it; anything else is kept as it is */
  const refOf = (m, models) => { m = String(m || ''); const list = arr(models || D.models); if (!m || list.some(mm => mm.ref === m)) return m; const hit = list.filter(mm => mm.ref.endsWith('/' + m)); return hit.length === 1 ? hit[0].ref : m; };
  /** The roles a model is chosen for here: `default` (the session's own model, which the main agent runs on) and the service roles. */
  const ALL_ROLES = () => ['default'].concat(D.serviceOrder && D.serviceOrder.length ? D.serviceOrder : ['compactor', 'judge', 'fallback', 'embedder', 'reranker', 'vision']);
  const roleName = r => (r === 'default' ? 'the session' : r);
  /** The model role runs on in S now: the session's for default; a service role's own, else '' (it runs on the session's model). */
  const curModel = (S, role) => role === 'default' || role === 'main' ? S.meta.model : ((S.meta.roleModels || {})[role] || D.roleModels[role] || '');
  /** the model changes chosen and not yet applied, by session id (role → model): Apply sends them in one request, so the session starts
   *  again once however many roles change */
  const drafts = {};
  /** the changes of a draft that differ from what S runs now, as [role, model] in the order of the roles */
  const pendingModels = (S, d) => ALL_ROLES().filter(r => d && d[r] && d[r] !== curModel(S, r)).map(r => [r, d[r]]);
  /** the model a role shows on the pages: the one chosen for it, else the one it runs on */
  const shownModel = (S, role) => (drafts[S.id] || {})[role] || curModel(S, role);
  /** choose a model for a role, to be applied with the others; choosing what it runs on now takes the change back */
  const stageModel = (S, role, ref) => { const d = drafts[S.id] = drafts[S.id] || {}; if (!ref || ref === curModel(S, role)) delete d[role]; else d[role] = ref; };
  /** what "choose for" of the catalogue offers: the session's model and each service role */
  const targetsOf = () => ALL_ROLES().map(r => [r, roleName(r)]);
  /** the default a new session reads for a target of the catalogue, as GET /api/models says where it is kept */
  const savedFor = tg => { const r = String(tg || 'default'), sv = D.saved || {}; return { role: r, s: sv[r] || { key: r === 'default' ? 'models.default' : 'models.roles.' + r } }; };
  /** the line of the catalogue that says what a start reads for the target, from which file, and that a choice below is this session's only */
  const savedLine = (tg, name) => {
    if (!D.saved || !Object.keys(D.saved).length) return '<p class="stubnote warm" data-saved>The saved defaults could not be read: your configuration does not load (see <span class="mono">sleipnir config</span>). <b>Use</b> changes this session only.</p>';
    const { s } = savedFor(tg), file = D.saveFile || '~/.sleipnir/config.json', from = s.layer === 'flag' ? 'the --model this server was started with' : s.layer === 'env' ? 'the environment (' + String(s.from || '').replace(/^env:/, '') + ')' : s.from || '';
    const over = s.ref && s.layer && s.layer !== 'user' && s.layer !== 'defaults' ? ' <span class="warm">It outranks your file <span class="mono">' + esc(file) + '</span>: a Default saved there applies here only once ' + esc(s.key) + ' is removed from ' + (s.layer === 'flag' ? 'the command that starts the server' : s.layer === 'env' ? 'the environment' : 'that file') + '.</span>' : '';
    return '<p class="stubnote" data-saved>' + (s.ref ? 'Every start runs ' + esc(name) + ' on <b class="mono">' + esc(s.ref) + '</b>: <span class="mono">' + esc(s.key) + '</span> from <span class="mono">' + esc(from) + '</span>.' + over : 'No default is saved for ' + esc(name) + ' (<span class="mono">' + esc(s.key) + '</span>).') + ' <b>Use</b> changes this session only; <b>Default</b> keeps the model in <span class="mono">' + esc(file) + '</span>, so it survives a restart. ' + cli('models default', 'models default') + '</p>';
  };
  /** the model a target of the catalogue runs on now (cur) and shows (the one chosen for it) */
  const targetModel = (S, tg) => ({ cur: curModel(S, tg), shown: shownModel(S, tg) });
  const stageTarget = stageModel;
  /** the bar of the changes waiting to be applied, on Models ('' when there is none) */
  const pendingBar = S => {
    const p = pendingModels(S, drafts[S.id]), n = p.length; if (!n) return '';
    return '<div class="pendbar" role="status"><span class="pb-t"><b>' + n + ' change' + (n === 1 ? '' : 's') + '</b> to apply: ' + p.map(([r, m]) => '<b>' + esc(roleName(r)) + '</b> → <span class="mono">' + esc(m) + '</span>').join(' · ') + '</span>' +
      '<span class="pb-a"><button class="btn sm" type="button" data-do="models-discard">Discard</button> <button class="btn sm pri" type="button" data-do="models-apply">Apply</button></span></div>';
  };
  const hello = () => TK.hello() || {};
  /** the tab title badge as it is now: the person's choice, else the server's default (off when SLEIPNIR_BELL=0) */
  const titleOn = () => { const v = SL.settings.title; return v === 'on' || (v !== 'off' && !(hello().ui && hello().ui.bell === false)); };

  /* ---------------------------------------------------------------- the delegation policy (the Agents page) */
  /** The keys of the agents section of the configuration, by the field of the form that edits them (the Sources line names their files). */
  const AG_KEYS = { models: 'agents.models', maxConcurrent: 'agents.max_concurrent', maxTotal: 'agents.max_total', maxDepth: 'agents.max_depth', maxChildren: 'agents.max_children', off: 'agents.off', review: 'agents.review' };
  /** The review modes of the agents section (agents.review, --review): what an agent's changed code needs before the agent answers. */
  const AG_REVIEW = [['cross-family', 'cross-family'], ['any', 'any'], ['off', 'off']];
  /** memory.semantic: how memory searches (the memory tool's search, a goal's lessons) rank what they find. */
  const SEM_MODES = [['roles', 'roles'], ['provider', 'provider'], ['off', 'off']];
  const SEM_HELP = { roles: 'by meaning when the embedder (and reranker) roles name models, by keyword otherwise', provider: 'as roles, and an unset embedder or reranker takes the one the provider’s catalogue lists; the session names it at its start', off: 'by keyword only, whatever the roles say' };
  const AG_REVIEW_HELP = 'code an agent changed is reviewed by a child on a model of another family before it answers';
  const AG_CAPS = [['maxConcurrent', 'At once', 'the most child agents running at the same time in a session', '--agents-max'], ['maxTotal', 'In all', 'the most child agents a session starts over its life'], ['maxDepth', 'Depth', 'how deep delegation goes: the main agent is depth 0, and an agent at this depth starts no child', '--agents-depth'], ['maxChildren', 'Per agent', 'the most open children one agent has']];
  /** A whole number for a cap, or 0 (the default) for anything else. */
  const capOf = v => { const n = Math.floor(Number(v)); return isFinite(n) && n > 0 ? n : 0; };
  /** The form of a policy (wire.AgentPolicy): the models in order with their kinds of work and caps, the external agents (acp:NAME) apart
   *  with their commands, the caps as text ('' for the default) and off. */
  function agentForm(p) {
    p = p && typeof p === 'object' ? p : {}; const ms = arr(p.models);
    return {
      models: ms.filter(m => !/^acp:/.test(String(m.model || ''))).map(m => ({ model: String(m.model || ''), work: arr(m.work).map(String).filter(w => w !== 'any'), maxConcurrent: capOf(m.maxConcurrent), family: String(m.family || '') })),
      external: ms.filter(m => /^acp:/.test(String(m.model || ''))).map(m => ({ name: String(m.model).slice(4), command: String(m.command || ''), args: arr(m.args).map(a => /^[A-Za-z0-9_@%+=:,./-]+$/.test(String(a)) ? String(a) : '"' + String(a).replace(/(["\\])/g, '\\$1') + '"').join(' '), work: arr(m.work).map(String).filter(w => w !== 'any'), maxConcurrent: capOf(m.maxConcurrent) })),
      maxConcurrent: p.maxConcurrent ? String(p.maxConcurrent) : '', maxTotal: p.maxTotal ? String(p.maxTotal) : '', maxDepth: p.maxDepth ? String(p.maxDepth) : '', maxChildren: p.maxChildren ? String(p.maxChildren) : '', off: !!p.off,
      review: AG_REVIEW.some(([v]) => v === p.review) ? p.review : 'cross-family',
    };
  }
  /** The policy a form stands for (wire.AgentPolicy): rows without a model are left out, a model's kinds only when some are checked. */
  function agentPolicy(f) {
    const one = (model, x, extra) => Object.assign({ model }, x.work.length ? { work: x.work.slice() } : {}, x.maxConcurrent ? { maxConcurrent: x.maxConcurrent } : {}, extra || {});
    const p = { models: f.models.filter(x => x.model.trim()).map(x => one(x.model.trim(), x, String(x.family || '').trim() ? { family: String(x.family).trim() } : null)).concat(f.external.filter(x => x.name.trim()).map(x => one('acp:' + x.name.trim(), x, x.command.trim() ? { command: x.command.trim(), args: U.splitArgs(x.args || '') } : {}))) };
    AG_CAPS.forEach(([k]) => { if (capOf(f[k])) p[k] = capOf(f[k]); }); if (f.off) p.off = true; if (f.review && f.review !== 'cross-family') p.review = f.review;
    return p;
  }
  /** Why a form cannot be kept, or '': an external agent needs a name of plain letters (with no command, the ACP registry's is used), a model provider/model. */
  function agentProblem(f) {
    for (const x of f.models) { const m = x.model.trim(), fm = String(x.family || '').trim(); if (m && !/^[^\s/]+\/\S+$/.test(m)) return '“' + m + '” is not a model: write it as provider/model.'; if (fm && !/^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$/.test(fm)) return '“' + fm + '” is not a family: a short name of letters, digits, dot, dash.'; }
    for (const x of f.external) { if (!x.name.trim() && !x.command.trim()) continue; if (!/^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$/.test(x.name.trim())) return 'An external agent needs a short name (letters, digits, dot, dash).'; }
    return '';
  }
  /** The external agents of policy p whose command (or arguments) differ from base: keeping them needs the server's confirmation. */
  const externalChanges = (p, base) => arr(p.models).filter(m => /^acp:/.test(m.model) && !arr(base && base.models).some(b => b.model === m.model && (b.command || '') === (m.command || '') && JSON.stringify(arr(b.args)) === JSON.stringify(arr(m.args))));
  /** A policy in a few words: off, its models with their kinds, its caps. */
  /** p with each cap it leaves at zero (the default) set to the default's number, so two policies compare by what they do. */
  const withCaps = (p, defs) => { const o = Object.assign({}, p || {}); ['maxConcurrent', 'maxTotal', 'maxDepth', 'maxChildren'].forEach(k => { if (!o[k]) o[k] = (defs || {})[k] || 0; }); return o; };
  function policyWords(p, defs) {
    if (!p) return 'none';
    if (p.off) return 'delegation off: the main agent starts no child agent';
    const ms = arr(p.models), caps = AG_CAPS.map(([k, l]) => l.toLowerCase() + ' ' + (p[k] || ((defs || {})[k] ? (defs[k]) + ' (default)' : 'default'))).join(', ');
    return (ms.length ? ms.map(m => m.model + (arr(m.work).length ? ' for ' + m.work.join(', ') : ' for any work') + (m.maxConcurrent ? ', at most ' + m.maxConcurrent : '')).join('; ') : 'every child on the session’s own model') + ' · ' + caps;
  }

  /* ---------------------------------------------------------------- pure parts (also read by the tests) */
  /** the models a filter keeps, favourites first: words (all must appear), tools, reasoning, favourites, max input and output price, min context */
  function modelRows(list, st, favs) {
    const words = String(st.q || '').toLowerCase().split(/\s+/).filter(Boolean), maxp = parseFloat(st.maxp), maxo = parseFloat(st.maxo), minc = parseInt(st.minc, 10);
    return arr(list).filter(mm => words.every(w => mm.ref.toLowerCase().includes(w)) && (!st.tools || mm.tools) && (!st.reasoning || mm.reasoning) && (!st.favs || favs.has(mm.ref)) && (isNaN(maxp) || (mm.in != null && mm.in <= maxp)) && (isNaN(maxo) || (mm.out != null && mm.out <= maxo)) && (isNaN(minc) || mm.ctx >= minc)).sort((a, b) => (favs.has(b.ref) ? 1 : 0) - (favs.has(a.ref) ? 1 : 0));
  }
  /** The `sleipnir models` command line and request for the filters on the page (the CLI's --max-price is the OUTPUT price; it has no input-price flag). */
  function modelsCli(st) {
    const flags = {}, pos = {}, parts = ['models'], words = String(st.q || '').trim();
    if (words) { pos.WORDS = words; parts.push(words); }
    if (st.tools) { flags.tools = true; parts.push('--tools'); } if (st.reasoning) { flags.reasoning = true; parts.push('--reasoning'); } if (st.favs) { flags.fav = true; parts.push('--fav'); } if (st.all) { flags.all = true; parts.push('--all'); }
    if (st.maxo) { flags['max-price'] = parseFloat(st.maxo); parts.push('--max-price ' + st.maxo); } if (st.minc) { flags['min-context'] = String(st.minc); parts.push('--min-context ' + st.minc); }
    return { flags, pos, label: parts.join(' ') };
  }
  /** the rules in force: the server's (deny, ask, allow; built in, from a file, from the flags) then this session's, each with its origin. A rule both lists carry shows once: from the file when it is a configuration rule, from the session when the person can remove it. */
  const CONFIG_ORIGINS = /^(user config|project config|local config|built-in protection|default)/;
  function rulesIn(S) {
    const P = X.permissions && X.permissions.rules, out = [];
    if (P) ['deny', 'ask', 'allow'].forEach(eff => arr(P[eff]).forEach(r => out.push({ effect: eff, rule: r.rule, origin: r.origin, file: r.file || '', note: r.note || r.why || '', fixed: true })));
    else arr(D.rules).forEach(r => out.push(Object.assign({ fixed: true, file: '' }, r)));
    arr(S.meta.rules).forEach(r => {
      const i = out.findIndex(x => x.fixed && x.effect === r.effect && x.rule === r.rule);
      if (i >= 0) { if (CONFIG_ORIGINS.test(String(r.origin || '')) || CONFIG_ORIGINS.test(String(out[i].origin || ''))) return; out.splice(i, 1); }   // the same rule twice: one line
      out.push({ effect: r.effect, rule: r.rule, origin: r.origin, file: r.file || '', note: r.note || '', fixed: !!r.fixed });
    });
    return out;
  }
  /** 2026-10-08 as Oct 8 (anything else as it is) */
  const dayTxt = d => { const m = /^\d{4}-(\d\d)-(\d\d)/.exec(d || ''); return m ? ['Jan', 'Feb', 'Mar', 'Apr', 'May', 'Jun', 'Jul', 'Aug', 'Sep', 'Oct', 'Nov', 'Dec'][+m[1] - 1] + ' ' + (+m[2]) : String(d || ''); };
  /** how a provider's key is told on the page: the tag text and tone, and the button the row gets (in: Sign in…, out: Sign out, none) */
  function keyInfo(p) {
    if (p.key === 'not needed') return { txt: 'no key needed', cls: '', btn: '' };   // a local server: nothing to sign in to or out of
    if (p.key === 'none') return /no key needed/i.test(p.state || '') ? { txt: 'no key needed', cls: '', btn: '' } : { txt: 'no key', cls: '', btn: 'in' };
    if (p.key === 'env') return { txt: '✓ env ' + (p.env || ''), cls: 'ok', btn: 'out', env: true };
    if (p.key === 'signed in') return { txt: '✓ signed in', cls: 'ok', btn: 'out' };
    return { txt: '✓ stored', cls: 'ok', btn: 'out' };
  }
  /** A project's trust as the server words it (GET /api/projects: trusted, untrusted, changed, partial, unreadable) as the table shows it, or '' when there is nothing to trust. */
  const projectState = t => { const v = String(t == null ? '' : t); return v === 'trusted' || v === 'none' || v === '' ? '' : v === 'untrusted' ? 'not trusted' : v === 'changed' ? 'changed since your yes' : v; };
  /** What the two words that mean "not every file could be read" say; a yes for such a project holds for the session only. */
  const TRUST_WHY = { partial: 'not every file of this project could be scanned: a yes holds for this session only and is not remembered', unreadable: 'its files could not be read: a yes holds for this session only and is not remembered' };
  /** the trust ledger as the table draws it: the server's rows, then the projects nobody said yes to (the one of this tab, and the host's list: GET /api/projects), so that each can be trusted from here */
  function ledgerRows(T, dirs, projects) {
    const rows = arr(dirs).slice(), pr = T && T.project, have = d => rows.some(r => r.dir === d);
    if (pr && pr.dir && pr.state !== 'trusted' && !have(pr.dir)) rows.push({ dir: pr.dir, files: arr(T.files).length, state: pr.state && pr.state !== 'not trusted' ? projectState(pr.state) || pr.state : 'not trusted' });
    arr(projects).forEach(p => { const st = projectState(p && p.trust), dir = p && (p.dir || p.root); if (st && dir && !have(dir)) rows.push({ dir, files: p.files == null ? '' : p.files, state: st }); });
    return rows;
  }
  /** a warning of the configuration as {where, text}: "file:line: message" splits at the position, anything else is all message */
  function warningRow(w) { const m = /^(\S+?:\d+(?::\d+)?):\s*(.*)$/.exec(String(w)); return m ? { where: m[1], text: m[2] } : { where: '', text: String(w) }; }
  /** a located issue of the configuration ({file, line, col, path, message, severity}) as {where, text, sev} */
  const issueRow = i => ({ where: (i.file || '') + (i.line ? ':' + i.line + (i.col ? ':' + i.col : '') : ''), text: (i.path ? i.path + ': ' : '') + String(i.message || ''), sev: i.severity || '' });
  /** the warnings of the configuration: the server's located issues, or its warning lines when it sends no issues */
  const configWarnings = C => Array.isArray(C.issues) ? C.issues.map(issueRow) : arr(C.warnings).map(warningRow);
  /** the prompts of an MCP server as the slash commands they are: /mcp__server__name, each with its description */
  const promptCmds = (d, name) => arr(d && d.prompts).map(p => { const s = String(typeof p === 'string' ? p : (p && (p.command || p.cmd || p.name)) || ''); return s ? { cmd: /^\/?mcp__/.test(s) ? s.replace(/^\//, '') : 'mcp__' + name + '__' + s, desc: typeof p === 'string' ? '' : String((p && p.description) || '') } : null; }).filter(Boolean);
  /** the yes itself: the id the trust step resolved (the one of the challenge it showed), not a new one */
  const trustPost = (dir, id) => net.post('/api/trust', { dir, on: true }, { confirmId: id });
  /**
   * "Trust these files": the server's challenge goes to the trust step (ui.trustStep), which lists every file it sent, each path it could
   * not read, and says that a yes for a partial or unreadable project holds for the session only; its yes stays asleep until the whole
   * list is on screen. Only the id that step resolves is sent. Without the step nothing is trusted. Resolves true when it was.
   */
  async function trustFlow(dir) {
    const c = await net.get('/api/trust/challenge?dir=' + encodeURIComponent(dir)); if (!c.ok) { net.fail(c, 'the files could not be read'); return false; }
    if (typeof ui.trustStep !== 'function') { ui.toast('the trust step is not available here: nothing was trusted', 'err'); return false; }
    const id = await ui.trustStep(c.data || {}, { dir }); if (!id) return false;
    const r = await trustPost(dir, id), reload = () => { if (SL.data) { SL.data.load('trust', { force: true }); SL.data.load('projects', { force: true }); } };
    if (!r.ok) { net.fail(r, 'the files were not trusted'); reload(); return false; }
    reload(); ui.toast('trusted ' + dir, 'ok'); return true;
  }
  /** the confirm of "Forget all…": the directories it forgets */
  const forgetSpec = dirs => ({ title: 'Forget every directory', text: 'Forget the <b>' + dirs.length + '</b> director' + (dirs.length === 1 ? 'y' : 'ies') + ' you said yes to? Their own files are left out of the next session until you say yes again.', detail: '<span class="mono">' + esc(dirs.map(d => d.dir).join('\n')) + '</span>', ok: 'Forget them', danger: true });
  /** The words under the spend of the Budget page: spent, or what a plan's figure is (text). */
  const budLabel = c => U.planOnly(c) ? 'plan: ' + U.PLAN_HELP : c.plan ? 'spent, with plan usage ' + U.PLAN_HELP : 'spent';
  /** The words under the budget gauge (text): how much of the budget the bill used, and for a session that is all a plan's, that the plan
   *  counts against no budget. A session that mixes the two is measured by its bill, as its budget is. */
  const budNote = (c, budget) => U.planOnly(c) ? (budget ? fmtUsd(0, 2) + ' billed: the plan counts against no budget' : 'no limit; the plan counts against no budget')
    : budget ? Math.round(U.budgetPct(c, budget)) + '% used' + (c.plan ? ' (billed; the plan\'s part is not counted)' : '') : 'no limit';
  TK.settings = { trustFlow, trustPost, forgetSpec, projectState, TRUST_WHY, budLabel, budNote, modelRows, modelsCli, rulesIn, dayTxt, keyInfo, ledgerRows, warningRow, issueRow, configWarnings, promptCmds, curModel, pendingModels, PAGES, ALIAS, pageOf, PLUGIN_OF, refOf, drafts, targetsOf, targetModel, stageTarget, stageModel, agentForm, agentPolicy, agentProblem, externalChanges, policyWords, AG_KEYS };

  /* ---------------- the pages: pure builders of markup from the session S and the page state ST ---------------- */
  /** The parts of the pages, by the id each had as a page of its own: B.trust(S, ST) is the markup of the trust cards. */
  const B = {};

    /** the options of a model select: every model of the catalogue, with cur first when the catalogue does not have it; blank names the
     *  first option ('' value) when there is one (a service role that runs on the session's model) */
    const modelOpts = (cur, blank, refs, none) => U.modelOptions(refs || D.models.map(mm => mm.ref), cur, { blank: blank || null, none });
    /** the models a service role can run on: the embedder an embedding model, the reranker a reranking model, the vision role a model
     *  that takes images; every other role a chat model of the catalogue. null is the catalogue's chat models. */
    const ROLE_KIND = { embedder: ['embedders', 'no embedding model: no provider with a key offers one'], reranker: ['rerankers', 'no reranking model: no provider with a key offers one'], vision: ['vision', 'no model that takes images: no provider with a key offers one'] };
    const roleRefs = r => ROLE_KIND[r] ? (D[ROLE_KIND[r][0]] || []) : null;
    /** whether a model may run a role: an embedder, reranker or vision role takes only a model of its kind (a toast says why not) */
    const kindFits = (r, ref) => { const refs = roleRefs(r); if (!refs || refs.includes(ref)) return true; ui.toast(ref + ' is not ' + (r === 'embedder' ? 'an embedding model' : r === 'reranker' ? 'a reranking model' : 'a model that takes images') + ': ' + roleName(r) + ' runs only on one', 'warm'); return false; };
    /** what a service role does with no model of its own: the first option of its list */
    const ROLE_UNSET = { compactor: 'each agent’s own model', judge: 'the session’s model', fallback: 'none', embedder: 'none: search by keyword', reranker: 'none', vision: 'none: each agent’s own model' };
    /** a role's first choice: what it does with no model of its own; the memory roles' depends on memory.semantic (provider: the
     *  provider's own model of that kind when its catalogue lists one; off: the roles are not used) */
    const roleUnset = r => { const sem = D.memorySemantic || 'roles';
      if ((r === 'embedder' || r === 'reranker') && sem === 'off') return 'none: memory search is by keyword (memory.semantic is off)';
      if (r === 'embedder' && sem === 'provider') return 'the provider’s embedding model, if it lists one; else search by keyword';
      if (r === 'reranker' && sem === 'provider') return 'the provider’s reranking model, if it lists one; else none';
      return ROLE_UNSET[r] || 'the session’s model'; };
    B.models = (S, ST) => {
      const st = ST.models, favs = G.favs || new Set(), tgs = targetsOf(); if (!tgs.some(t => t[0] === st.role)) st.role = 'default';
      /* an embedder, reranker or vision role lists the models of its kind, not the chat models */
      const kind = roleRefs(st.role), chat = st.view ? st.view.models : D.models, all = kind ? kind.map(ref => arr(chat).find(mm => mm.ref === ref) || D.model(ref) || { ref, ctx: 0, in: null, out: null }) : chat;
      const tm = targetModel(S, st.role), cur = tm.cur, shown = tm.shown, rows = modelRows(all, st, favs), tgName = roleName(st.role);
      /* who runs on a model now: the session (the main agent and the children the policy leaves on it) and each service role */
      const users = ref => ALL_ROLES().filter(r => refOf(curModel(S, r), all) === ref).map(roleName);
      const errs = arr(st.view ? st.view.errors : D.modelErrors), cl = modelsCli(st);
      const opt = (list, v) => list.map(o => '<option value="' + o[0] + '"' + (v === o[0] ? ' selected' : '') + '>' + o[1] + '</option>').join('');
      const sel = (id, k, label, list, title) => '<label class="setsel" for="' + id + '"><span>' + label + '</span><select id="' + id + '" data-sel="' + k + '"' + (title ? ' title="' + title + '"' : '') + '>' + opt(list, st[k]) + '</select></label>';
      return card('settings.models.catalogue', 'The model catalogue', '', pendingBar(S) + '<div class="setfilter"><input id="mq" type="search" placeholder="Filter: every word must appear, any case" aria-label="Filter models" value="' + esc(st.q) + '" autocomplete="off"><div class="seg" role="group" aria-label="Filters"><button type="button" data-flt="tools" aria-pressed="' + st.tools + '">tools</button><button type="button" data-flt="reasoning" aria-pressed="' + st.reasoning + '">reasoning</button><button type="button" data-flt="favs" aria-pressed="' + st.favs + '">★ favourites</button><button type="button" data-flt="all" aria-pressed="' + st.all + '" title="include models that do not chat (--all)">all</button></div>' +
        '<button class="btn sm" type="button" data-do="refresh-models"' + (st.busy ? ' disabled' : '') + ' title="asks every provider again; the list is kept 6 h">' + (st.busy ? 'Fetching…' : 'Refresh the catalogue') + '</button></div>' +
        '<div class="setfilter">' + sel('mxp', 'maxp', 'Max input $/M', [['', 'any'], ['0.5', '0.5'], ['1', '1'], ['3', '3'], ['5', '5']]) + sel('mxo', 'maxo', 'Max output $/M', [['', 'any'], ['2', '2'], ['5', '5'], ['10', '10'], ['25', '25']], '--max-price: the price of the output') + sel('mnc', 'minc', 'Min context', [['', 'any'], ['64000', '64k'], ['128000', '128k'], ['400000', '400k']]) +
        '<label class="setsel" for="mrl"><span>Choose for</span><select id="mrl" data-sel="role">' + tgs.map(t => '<option value="' + esc(t[0]) + '"' + (st.role === t[0] ? ' selected' : '') + '>' + esc(t[1]) + '</option>').join('') + '</select></label></div>' +
        savedLine(st.role, tgName) + (D.modelsNote ? '<p class="stubnote warm">' + esc(D.modelsNote) + '</p>' : '') + (errs.length ? '<p class="stubnote warm">' + errs.length + ' source' + (errs.length === 1 ? '' : 's') + ' of the catalogue could not be read: ' + esc(errs.join(' · ')) + '</p>' : '') +
        '<div class="settable"><table class="tbl modtbl"><thead><tr><th></th><th>model</th><th class="r">context</th><th class="r">in $/M</th><th class="r">out $/M</th><th>tags</th><th>runs</th><th></th></tr></thead><tbody>' + rows.map(mm => '<tr class="' + (mm.ref === shown ? 'sel' : '') + (mm.ref === shown && shown !== cur ? ' pend' : '') + '"><td><button type="button" class="star' + (favs.has(mm.ref) ? ' on' : '') + '" data-fav="' + esc(mm.ref) + '" aria-pressed="' + favs.has(mm.ref) + '" aria-label="' + (favs.has(mm.ref) ? 'unstar ' : 'star ') + esc(mm.ref) + '">' + (favs.has(mm.ref) ? '★' : '☆') + '</button></td><td class="bright">' + esc(mm.ref) + '</td><td class="r"><span class="mlab">context </span>' + fmtK(mm.ctx) + '</td><td class="r">' + (mm.in == null ? '<span class="dim">price unknown</span>' : '<span class="mlab">in $/M </span>' + mm.in.toFixed(2)) + '</td><td class="r">' + (mm.out == null ? '' : '<span class="mlab">out $/M </span>' + mm.out.toFixed(2)) + '</td><td>' + (mm.plan ? tag('plan', 'ok', 'a ChatGPT plan covers its use: the prices are the API list prices of the same model, which the plan does not bill') : '') + (mm.tools ? tag('tools') : '') + (mm.reasoning ? tag('reasoning') : '') + '</td><td>' + users(mm.ref).map(r => '<span class="rrc">' + esc(r) + '</span>').join(' ') + '</td><td class="r nowrap"><button type="button" class="btn sm' + (mm.ref === shown ? '' : ' pri') + '" data-use="' + esc(mm.ref) + '"' + (mm.ref === shown ? ' disabled' : '') + '>' + (mm.ref === shown ? (shown === cur ? 'current' : 'chosen') : (mm.ref === cur ? 'Keep for ' : 'Use for ') + esc(tgName)) + '</button>' + (savedFor(st.role).s.ref === mm.ref ? ' <button type="button" class="btn sm" disabled title="every start runs ' + esc(tgName) + ' on it">default ✓</button>' : ' <button type="button" class="btn sm" data-def="' + esc(mm.ref) + '" title="keep it as the default of ' + esc(tgName) + ' in ' + esc(D.saveFile || '~/.sleipnir/config.json') + ': every start reads it">Default</button>') + '</td></tr>').join('') + (rows.length ? '' : '<tr><td colspan="8" class="dim">' + (arr(all).length ? 'No model matches these filters: clear the filter words or a chip.' : kind ? esc(ROLE_KIND[st.role][1]) + '.' : 'The catalogue is empty: the models of every provider you are signed in to appear here. Refresh the catalogue asks them again.') + '</td></tr>') + '</tbody></table></div>' +
        '<p class="stubnote">' + rows.length + ' of ' + arr(all).length + ' models, prices in dollars per million tokens. A model you choose applies at once: the main agent’s is switched in place, and a service role’s starts the session again, with its conversation. The models child agents run on are the Agents page’s. <b>plan</b>: covered by your ChatGPT plan, shown at the API list price. ' + cli('models', cl.label, ' data-cli-models') + '</p>');
    };
    B.roles = (S, ST) => {
      const ef = ST.eff[S.id] || {}, desc = r => ((D.serviceRoles || []).find(x => x.name === r) || {}).desc || '';
      const rowsH = ALL_ROLES().map(r => { const now = curModel(S, r), cur = shownModel(S, r), pend = cur !== now, unk = cur && (D.model(cur) || {}).in == null;
        return '<tr' + (pend ? ' class="pend"' : '') + '><td class="bright" style="width:130px"><b>' + esc(roleName(r)) + '</b></td><td class="dim">' + esc(r === 'default' ? 'the main agent, and the child agents the delegation policy leaves on it' : desc(r)) + '</td><td><select data-role="' + esc(r) + '" aria-label="model for ' + esc(roleName(r)) + '">' + modelOpts(cur, r === 'default' ? '' : roleUnset(r), roleRefs(r), ROLE_KIND[r] && ROLE_KIND[r][1]) + '</select>' + (pend ? ' ' + tag('now ' + (now || 'the session’s model'), 'warm', 'runs on it until the changes are applied') : '') + (unk ? ' ' + tag('price unknown', 'warm') : '') + '</td></tr>'; }).join('');
      const applied = ef.applied && ef.applied !== S.meta.effort ? ' · this model: <b>' + esc(ef.applied) + '</b>' : '';
      const img = D.images || { attached: 0, describe: true };
      const imgOpts = [[-1, 'none: every image reaches the model as its description'], [0, 'the newest one (default)']];
      for (let i = 1; i <= 20; i++) imgOpts.push([i, String(i)]);
      const imgFrom = img.attachedFrom ? ' from <span class="mono">' + esc(img.attachedFrom) + '</span>' : '';
      return card('settings.roles.roles', 'Service roles', cli('models', 'models'), pendingBar(S) + '<table class="tbl"><tbody>' + rowsH + '</tbody></table><p class="stubnote">A service role serves the session rather than an agent: it folds conversations (compactor), rules on a goal (judge), answers when a model fails (fallback), searches the memory by meaning (embedder, reranker) and reads pictures (vision). One left on the session’s model runs on it. A change applies at once: the session starts again with its conversation and goes on with its work. <span class="dim mono">--role-model ROLE=MODEL</span></p>' +
        row('Memory search', seg('semmem', SEM_MODES, D.memorySemantic || 'roles', 'Semantic memory'), esc(SEM_HELP[D.memorySemantic || 'roles'] || SEM_HELP.roles) + '; saved in ' + esc(D.saveFile || '~/.sleipnir/config.json') + ' for the sessions started next', '', 'memory.semantic')) +
        card('settings.roles.effort', 'Reasoning effort', '', row('Effort', seg('effort', efforts(), S.meta.effort, 'Reasoning effort'), 'how long the models think before they answer; each model takes the closest level it supports', '', '/effort') + '<p class="stubnote">Current: <b id="effNow">' + esc(S.meta.effort) + '</b>' + applied + '. Effort applies to the turns from now on; it never changes the cached prefix.</p>') +
        card('settings.roles.images', 'Images', '', row('Images kept as pictures', '<select id="imgAttached" aria-label="Images kept as pictures"' + (S.id ? '' : ' disabled title="open a session to save defaults for the sessions started after it"') + '>' + imgOpts.map(o => '<option value="' + o[0] + '"' + (Number(img.attached) === o[0] ? ' selected' : '') + '>' + esc(o[1]) + '</option>').join('') + '</select>', 'how many of the newest images one request still carries as pictures; the older ones, and those of earlier turns, are replaced in the model’s history by a description of each' + imgFrom + (S.id ? '' : '. No session is open: open one to save the default the sessions started after it take'), 'imgAttached', 'cache.attached_images') +
          row('Describe retired images', '<label class="tgl"><input type="checkbox" role="switch" id="imgDescribe"' + (img.describe ? ' checked' : '') + (S.id ? '' : ' disabled title="open a session to save defaults for the sessions started after it"') + ' aria-label="Describe retired images"><span class="trk"></span></label>', 'on (default): a retired image is replaced by a description a model writes for it; off: by a short placeholder, saving the request each image costs', 'imgDescribe', 'cache.describe_images') +
          '<p class="stubnote">Saved in ' + esc(D.saveFile || '~/.sleipnir/config.json') + '; the sessions started after it read it. ' + esc(img.applied || '') + '</p>');
    };
    /** The Agents page: the policy a new session reads (editable: the models, the limits, external agents), and the running session's. */
    B.agents = (S, ST) => {
      const A = ST.ag, V = D.agents, defs = (V && V.defaults) || {}, f = A.form, src = k => { const s = V && V.sources && V.sources[AG_KEYS[k]]; return s ? '<small class="agsrc">from <span class="mono">' + esc(s) + '</span></small>' : ''; };
      if (!V) return card('settings.agents.policy', 'Delegation', '', empty(A.err ? 'The policy could not be read: ' + esc(A.err) : 'Reading the policy…', 'GET /api/agents'));
      const kinds = ui.dialogs.agentKinds(), dirty = JSON.stringify(agentPolicy(f)) !== A.base, ext = externalChanges(agentPolicy(f), V.saved);
      const bar = '<div class="agbar" role="status">' + (A.msg ? '<span class="' + esc(A.msgCls || '') + '">' + esc(A.msg) + '</span>' : dirty ? '<span class="warm">Unsaved changes</span>' : '<span class="dim">Saved in <span class="mono">' + esc(V.file || '~/.sleipnir/config.json') + '</span></span>') + '<span class="sp"></span><button class="btn sm" type="button" data-do="agents-revert"' + (dirty ? '' : ' disabled') + '>Revert</button><button class="btn sm pri" type="button" id="agentsSave" data-do="agents-save"' + (dirty && !A.busy ? '' : ' disabled') + '>' + (A.busy ? 'Saving…' : 'Save') + '</button></div>';
      const ign = arr(V.ignored).length ? '<p class="stubnote warm">This project’s file sets ' + V.ignored.map(k => '<span class="mono">' + esc(k) + '</span>').join(', ') + ', which a session uses only once you trust the project’s files (Permissions &amp; trust).</p>' : '';
      const off = row('Child agents', '<label class="tgl"><input type="checkbox" role="switch" id="agOff" data-agf="off"' + (f.off ? '' : ' checked') + ' aria-label="Child agents on"><span class="trk"></span></label><span class="dim">' + (f.off ? 'off: the agent tool refuses to start children' : 'on') + '</span>', 'whether the main agent (and its children) may start child agents at all' + src('off'), 'agOff', '--no-agents');
      const review = row('Review', seg('agreview', AG_REVIEW, f.review, 'Review mode'), esc(AG_REVIEW_HELP) + (f.review === 'any' ? '; any: by any child' : f.review === 'off' ? '; off: no review' : '') + src('review'), '', '--review');
      const lonely = !f.off && (f.review || 'cross-family') === 'cross-family' && !arr(f.models).some(m => m && String(m.model || '').trim());
      const revWarn = lonely ? '<p class="stubnote warm" role="status">⚠ Cross-family review needs a model of another family to review on, and no model is listed below: every child runs on the session’s model, so nothing is reviewed. Add a model of another family, or choose <b>any</b>.</p>' : '';
      return card('settings.agents.policy', 'Delegation', '<span class="dim mono">agents.models</span>', bar + ign + off + '<div class="' + (f.off ? 'agdim' : '') + '">' + review + revWarn + '</div>' +
          '<div class="agmodels' + (f.off ? ' agdim' : '') + '"><div class="agh"><b>Models child agents may run on</b>' + src('models') + '<small>In order of preference for each kind of work; none checked means any kind. The family (who made the model) is what a cross-family review compares; empty: read from the reference.</small></div><div class="agm" id="agRows">' + ui.dialogs.agentRowsHtml(f.models, 'agM', { max: true, family: true }) + '</div><button type="button" class="btn sm" data-do="ag-add">+ Add a model</button></div>' +
          (V.note ? '<p class="stubnote">' + esc(V.note) + '</p>' : '') + '<p class="stubnote">Saving writes the <span class="mono">agents</span> section of <span class="mono">' + esc(V.file || '~/.sleipnir/config.json') + '</span>; sessions started afterwards read it. ' + cli('config', 'config') + '</p>', 'agform', 'agentsForm') +
        card('settings.agents.caps', 'Limits of the agent tree', '<span class="dim">an empty field takes the default</span>', '<div class="agcaps' + (f.off ? ' agdim' : '') + '">' + AG_CAPS.map(([k, l, d, flag]) => row(l, '<input type="number" min="0" step="1" id="agc-' + k + '" data-agf="' + k + '" value="' + esc(f[k]) + '" placeholder="' + esc(defs[k] ? String(defs[k]) : 'default') + '" aria-label="' + esc(l) + '" style="width:110px">', esc(d) + src(k), 'agc-' + k, flag)).join('') + '</div>') +
        card('settings.agents.external', 'External agents', '<span class="dim mono">acp:NAME</span>', '<p class="stubnote">An agent of another program that speaks the Agent Client Protocol, started with its command when a child is given to it. Its command runs on this machine: keeping a new or changed one asks you to confirm it.</p><div class="agx">' + (f.external.length ? f.external.map((x, i) => '<div class="agx-row" data-agx="' + i + '"><label>Name <input type="text" data-agxf="name" value="' + esc(x.name) + '" placeholder="claude" spellcheck="false" autocomplete="off"></label><label>Command <input type="text" class="mono" data-agxf="command" value="' + esc(x.command) + '" placeholder="as the ACP registry names it" spellcheck="false" autocomplete="off"></label><label>Arguments <input type="text" class="mono" data-agxf="args" value="' + esc(x.args) + '" placeholder="--acp" spellcheck="false" autocomplete="off"></label><span class="agm-work" role="group" aria-label="Kinds of work of ' + esc(x.name || 'this agent') + ' (none checked: any)">' + kinds.map(k => '<label class="agm-k"><input type="checkbox" data-agxk="' + esc(k) + '"' + (x.work.includes(k) ? ' checked' : '') + '> ' + esc(k) + '</label>').join('') + '</span><button type="button" class="btn sm" data-agxrm aria-label="Remove ' + esc(x.name || 'this external agent') + '">Remove</button></div>').join('') : '<p class="agm-none dim">No external agent.</p>') + '</div><button type="button" class="btn sm" data-do="agx-add">+ Add by its command</button> <button type="button" class="btn sm" data-do="agx-reg">Choose from the ACP registry…</button>' + (ext.length ? '<p class="stubnote warm">Saving will ask you to confirm the command' + (ext.length === 1 ? '' : 's') + ' of ' + ext.map(m => '<span class="mono">' + esc(m.model) + '</span>').join(', ') + ': ' + ext.map(m => '<span class="mono">' + esc(m.command ? [m.command].concat(arr(m.args)).join(' ') : 'as the ACP registry names it') + '</span>').join(' · ') + '.</p>' : '')) +
        frontierCard() +
        card('settings.agents.session', 'This session', S && S.meta && !S.placeholder ? '<span class="dim">' + esc(S.name) + '</span>' : '', V.session ? (policyWords(withCaps(V.session, defs), defs) === policyWords(withCaps(V.saved, defs), defs) ? '<p class="stubnote">It runs with the policy above.</p>' : '<p class="stubnote warm">It runs with a policy that differs from the one above: it started before a change, or with its own flags or its project’s file. It runs with:</p>') + '<p class="agpol">' + esc(policyWords(V.session, defs)) + '</p>' + (V.project && Object.keys(V.project).length ? '<p class="stubnote">Its project sets ' + Object.keys(V.project).sort().map(k => '<span class="mono">' + esc(k) + '</span> in <span class="mono">' + esc(V.project[k]) + '</span>').join(', ') + ' for the sessions in that folder.</p>' : '') + (S && S.id && !S.recorded && !S.placeholder ? '<div class="row2"><button class="btn sm" type="button" data-do="agents-stage" title="the policy of the form above, for this session, at once (PATCH launch, then a start again with its conversation)">Use the form for this session</button></div><p class="stubnote">The session starts again at once with the policy, keeps its conversation and goes on with its work.</p>' : '') : empty('No session is open.', 'The policy of a running session shows here.'));
    };
    /** Agents & running: the open session's own start settings. The delegation caps are its policy (PATCH launch), the rest the flags of a
     *  start again with its conversation (--compact-at, --no-memory, --sandbox, --sandbox-network, --frontier*); either applies at once. */
    B.launch = (S) => {
      const m = S.meta || {}, pol = m.agents || {}, defs = (D.agents && D.agents.defaults) || {}, live = S && S.id && !S.recorded && !S.placeholder;
      const fr = m.frontier || {}, frCfg = !!(D.frontier && D.frontier.saved && D.frontier.saved.enabled), net = !!m.sandboxNetwork;
      const num = (id, v, ph, label, min, max) => '<input id="' + id + '" type="number" min="' + min + '"' + (max ? ' max="' + max + '"' : '') + ' step="1" value="' + (v > 0 ? v : '') + '" placeholder="' + esc(ph) + '" aria-label="' + esc(label) + '" style="width:110px">';
      const tg = (id, on, label, dis) => '<label class="tgl"><input type="checkbox" role="switch" id="' + id + '"' + (on ? ' checked' : '') + (dis ? ' disabled title="' + esc(dis) + '"' : '') + ' aria-label="' + esc(label) + '"><span class="trk"></span></label>';
      const models = arr(pol.models), mline = models.length ? models.map(x => x.model + (arr(x.work).length ? ' for ' + x.work.join(', ') : '')).join('; ') : 'every child on the session’s own model';
      const apply = (k, t) => live ? '<div class="row2"><button class="btn pri sm" type="button" data-do="' + k + '" title="the session starts again at once with these settings and keeps its conversation">' + t + '</button></div>' : '<p class="stubnote">Open a running session to change these.</p>';
      const agents = card('settings.launch.agents', 'Child agents', '<span class="dim mono">/restart --agents-max</span>',
        row('Delegation', tg('lnOn', !pol.off, 'Delegation on'), 'off: the main agent starts no child agent', 'lnOn', '--no-agents') +
        AG_CAPS.map(([k, l, h, flag]) => row(l, num('ln-' + k, pol[k] || 0, defs[k] ? String(defs[k]) + ' (default)' : 'default', l, 1), h, 'ln-' + k, flag || '')).join('') +
        row('Review', '<select id="lnReview" aria-label="Review">' + AG_REVIEW.map(([v, l]) => '<option value="' + v + '"' + ((pol.review || 'cross-family') === v ? ' selected' : '') + '>' + esc(l) + '</option>').join('') + '</select>', AG_REVIEW_HELP, 'lnReview', '--review') +
        '<p class="stubnote">Models: ' + esc(mline) + '. Which models child agents may run on is in <button type="button" class="lnk" data-setgo="agents">Agents</button> (“Use the form for this session”).</p>' + apply('launch-agents', 'Apply to this session'));
      const run = card('settings.launch.run', 'How it runs', '<span class="dim mono">/restart</span>',
        row('Compact at', num('lnCompact', m.compactAt || 0, 'config (25)', 'Compact at percent', 10, 90) + ' %', 'compaction starts when an agent’s conversation fills this share of its model’s window, 10 to 90; empty: the configuration’s', 'lnCompact', '--compact-at') +
        row('Global memory', tg('lnMemory', !m.noMemory, 'Global memory'), 'off: the notes in ~/.sleipnir/MEMORY.md are neither shown to the agents nor saved', 'lnMemory', '--no-memory') +
        row('Sandbox', '<input id="lnSandbox" type="text" value="' + esc(m.sandbox || '') + '" placeholder="the host" aria-label="Sandbox" style="width:220px">', 'where commands run: empty on this machine, <span class="mono">docker</span> in a container of the project’s language, <span class="mono">docker=IMAGE</span> in one of IMAGE', 'lnSandbox', '--sandbox') +
        row('Sandbox network', tg('lnNet', net, 'Sandbox network'), 'the sandbox’s commands may use the network', 'lnNet', '--sandbox-network') +
        row('Frontier help', tg('lnFrontier', !!fr.enabled, 'Frontier help', frCfg ? 'on for every session in Agents › Frontier help' : ''), 'the agents may ask an external frontier agent one question at a time' + (frCfg ? '; on for every session (<button type="button" class="lnk" data-setgo="agents">Agents</button>)' : ''), 'lnFrontier', '--frontier') +
        row('What it sees', '<select id="lnFrAccess" aria-label="What a frontier agent sees"><option value="question"' + (fr.access !== 'read' ? ' selected' : '') + '>the question</option><option value="read"' + (fr.access === 'read' ? ' selected' : '') + '>question + read files</option></select>', 'read: it may read the asking agent’s folder, never change it', 'lnFrAccess', '--frontier-access') +
        row('Questions', num('lnFrCalls', fr.maxCalls || 0, '5', 'Frontier questions per session', 1), 'the most questions this session asks', 'lnFrCalls', '--frontier-calls') +
        apply('launch-run', 'Apply to this session'));
      return agents + run;
    };
    B.budget = (S, ST) => {
      const c = calc.totals(S.wm); return card('settings.budget.budget', 'This session’s budget', '', '<div class="bigrow"><div><div class="big num" id="budSpent">' + U.fmtSpend(c, 4) + '</div><small id="budSpentLbl">' + esc(budLabel(c)) + '</small></div><div><div class="big num dimv">' + (S.meta.budget ? fmtUsd(S.meta.budget, 2) : 'off') + '</div><small>budget</small></div><div class="gaugecol"><div class="gauge wide' + (c.plan ? ' plan' : '') + '"><i id="budBar" style="width:' + U.budgetPct(c, S.meta.budget) + '%"></i></div><small id="budPct">' + esc(budNote(c, S.meta.budget)) + '</small></div></div>' +
        row('Set the budget', '<input id="bIn" type="text" inputmode="decimal" value="' + (S.meta.budget ? S.meta.budget.toFixed(2) : 'off') + '" aria-label="Budget in dollars" style="width:110px"> <button class="btn pri" type="button" data-do="budget">Set</button> <button class="btn" type="button" data-do="budget-off">Off</button>', 'a number of dollars, or off; at the limit the turn and the goal pause', 'bIn', '--budget-usd · /budget')) +
        card('settings.budget.cost', 'Cost by agent', '<span class="dim mono">/cost</span>', '<table class="tbl" id="budTbl"><thead><tr><th>agent</th><th class="r">prompt tok</th><th class="r qfull">hit</th><th class="r">out tok</th><th class="r">cost</th></tr></thead><tbody></tbody></table><p class="stubnote qfull" style="margin:8px 0 0"><span id="budSavedLbl">Saved est. at list price</span>: <b id="budSaved"></b> (an estimate).</p><p class="stubnote" id="budUnpriced" hidden style="margin:8px 0 0"></p><p class="stubnote" style="margin:8px 0 0">Every figure derives from one table of tokens per agent, so this page, the top bar, the agent cards and the Cache page agree.</p>');
    };
    /** GitHub access (--git, permissions.git): what the agents may publish to a code host. Defaults keeps the mode of new sessions in the
     *  user's configuration; the Permissions page sets the open session's own (PATCH launch), which the session takes at once as it starts
     *  again with its conversation (applyNow). */
    /** The levels of GitHub access and their words (00-util.js). */
    const gitDefs = () => SL.u;
    /** Each level of GitHub access with what it lets the agents do; the one in force is marked. */
    const gitList = cur => { const { GIT_MODES, GIT_WORDS } = gitDefs(); return '<dl class="defmodes">' + GIT_MODES.map(([v, l]) => '<dt' + (v === cur ? ' class="on"' : '') + '>' + esc(l) + '</dt><dd' + (v === cur ? ' class="on"' : '') + '>' + esc(GIT_WORDS[v] || '') + '</dd>').join('') + '</dl>'; };
    /** GitHub access for every new session (Defaults): the git mode kept in the configuration, and where it comes from. */
    const gitRow = PM => { const cur = (PM && PM.gitSaved) || 'local'; return row('GitHub access', seg('gitmode', gitDefs().GIT_MODES, cur, 'GitHub access') + gitList(cur), 'what the agents of a new session may do on GitHub' + (PM && PM.gitFile ? ' <small class="agsrc">from <span class="mono">' + esc(PM.gitFile) + '</span></small>' : ''), '', 'permissions.git · --git'); };
    /** GitHub access on the Permissions page: what this session publishes as, and the mode a pick gives it at once (applyNow); the
     *  default of every new session is in Defaults. */
    const gitCard = (S, PM) => {
      const { GIT_MODES, gitName } = gitDefs(), saved = (PM && PM.gitSaved) || 'local', now = S.meta.git || (PM && PM.git) || 'local', next = S.meta.nextGit || now, live = S && S.id && !S.recorded && !S.placeholder;
      const own = live ? '<p class="stubnote">This session’s GitHub access: <b>' + esc(gitName(now)) + '</b>' + (next !== now ? '; it takes <b>' + esc(gitName(next)) + '</b> as it starts again' : '') + '.</p>' +
        row('This session', seg('sessgit', GIT_MODES, next, 'GitHub access of this session') + gitList(next), 'a pick applies at once: the session starts again with its conversation', '', '/restart --git') : '';
      return card('settings.permissions.git', 'GitHub access', '<span class="dim mono">--git</span>', own + '<p class="stubnote">What every new session takes is in <button type="button" class="lnk" data-setgo="defaults">Settings › Defaults</button> (now <b>' + esc(gitName(saved)) + '</b>).</p>');
    };
    /** The permission modes a new session can start in, each in plain words. */
    const DEF_MODES = [
      ['default', 'asks before anything that is not read-only: reading files and read-only commands go through, every edit and every other command asks'],
      ['accept-edits', 'edits inside the project, build and test commands, and reads of public websites go through; other commands still ask'],
      ['plan', 'read-only: the agents read, search the public web and plan; writes, the rest of the network and commands that are not provably read-only are refused'],
      ['bypass', 'asks nothing, except about the very dangerous (sudo, deleting the workspace, a forced push, disk tools, shutdown)'],
      ['yolo', 'asks nothing at all, the very dangerous included. For a sandbox or a throwaway machine'],
    ];
    /** What bypass and yolo still guard. */
    const GUARDS = 'Still in force in bypass and yolo: the built-in protections (private keys, cloud credentials, system folders and .git internals are never touched; .env and token files only when a rule of yours names them), your deny rules, GitHub access (Off publishes nothing) and the publish guard, which checks pushed commits, pull requests and issues for your prompts, home path, e-mail addresses and keys.';
    ui.defModes = { DEF_MODES, GUARDS };
    /** The Defaults page: what every new session starts with (the New session dialog starts from these), saved in the user's file. */
    B.defaults = (S, ST) => {
      const PM = X.permissions, file = D.saveFile || '~/.sleipnir/config.json', sv = savedFor('default').s, models = arr(D.models).map(m => m.ref);
      if (sv.ref && models.indexOf(sv.ref) < 0) models.unshift(sv.ref);
      const pick = ST.defModel != null ? ST.defModel : sv.ref || '';
      const modeSaved = (PM && PM.modeSaved) || 'default';
      const modelRow = row('Model', '<select id="defModel" aria-label="Default model"><option value=""' + (pick ? '' : ' selected') + (sv.ref ? ' disabled' : '') + '>none saved: the first the catalogue suggests</option>' + models.map(r => '<option' + (r === pick ? ' selected' : '') + '>' + esc(r) + '</option>').join('') + '</select>', 'the model the main agent of a new session runs on' + (sv.ref ? ' <small class="agsrc">now <span class="mono">' + esc(sv.ref) + '</span>' + (sv.layer && sv.layer !== 'user' ? ' from ' + esc(sv.layer) : '') + '</small>' : ''), 'defModel', 'models.default · --model');
      const modeRow = row('Permission mode', seg('defmode', DEF_MODES.map(([id]) => [id, (id === 'bypass' || id === 'yolo' ? '⚠ ' : '') + id]), modeSaved, 'Default permission mode') + '<dl class="defmodes">' + DEF_MODES.map(([id, words]) => '<dt class="mono' + (id === modeSaved ? ' on' : '') + '">' + esc(id) + '</dt><dd' + (id === modeSaved ? ' class="on"' : '') + '>' + esc(words) + '</dd>').join('') + '</dl>' + (modeSaved === 'bypass' || modeSaved === 'yolo' ? '<p class="stubnote warm defguard">' + esc(GUARDS) + '</p>' : ''), 'how much a new session does without asking; bypass and yolo are kept only once you confirm them' + (PM && PM.modeFile ? ' <small class="agsrc">from <span class="mono">' + esc(PM.modeFile) + '</span></small>' : ''), '', 'permissions.mode · --mode');
      return card('settings.defaults.start', 'What a new session starts with', '<span class="dim">saved in <span class="mono">' + esc(file) + '</span></span>', (PM ? '' : '<p class="stubnote">Reading what is saved…</p>') + modelRow + modeRow + gitRow(PM) +
        '<p class="stubnote">Each control saves at once in <span class="mono">' + esc(file) + '</span> (bypass and yolo after you confirm them). <b>New session</b> starts from these; a session already running keeps what it started with (change it on its own pages: Models, Permissions &amp; trust). Child agents and review are in <button type="button" class="lnk" data-setgo="agents">Agents</button>.</p>') + B.machine();
    };
    /** The frontier help card of Agents: off by default; the agents that may be asked, what they see, how many questions a session may
     *  ask and when to ask (a preset or the person's words), each control saved at once in the user's file (POST /api/frontier). */
    const frontierCard = () => {
      const F = D.frontier; if (!F) return card('settings.agents.frontier', 'Frontier help', '', '<p class="stubnote">Reading frontier help…</p>');
      const sv = F.saved || {}, on = !!sv.enabled, picked = arr(sv.agents), preset = F.presets.find(p => p.id === (sv.guidance || 'stuck'));
      const agents = F.agents.map(a => '<label class="agm-k"><input type="checkbox" data-fragent="' + esc(a.id) + '"' + (picked.length ? (picked.includes(a.id) ? ' checked' : '') : (a.installed ? ' checked' : '')) + '> ' + esc(a.name) + (a.installed ? '' : ' <small class="dim">(' + esc(a.program) + ' is not installed)</small>') + '</label>').join('');
      const text = preset ? preset.text : (sv.guidance || '');
      const rows = row('Frontier help', '<label class="tgl"><input id="frEnabled" type="checkbox"' + (on ? ' checked' : '') + '><span class="trk" aria-hidden="true"></span><span class="sr">frontier help on for every session</span></label>', 'every new session may ask an external frontier agent one question at a time; off, no agent can reach one, whatever it decides; a session can also turn it on with <span class="mono">--frontier</span>', 'frEnabled', 'agents.frontier.enabled') +
        (on ? row('Agents', '<span class="agm-work" role="group" aria-label="Frontier agents">' + agents + '</span>', 'none checked: the installed ones', '', 'agents.frontier.agents') +
          row('What they see', seg('fraccess', [['question', 'the question'], ['read', 'question + read files']], sv.access || 'question', 'What a frontier agent sees'), (sv.access === 'read' ? 'it may read the asking agent’s folder, never change it or run a command' : 'the text of the question alone: no project file, every tool it asks for refused'), '', 'agents.frontier.access') +
          row('Questions per session', '<input id="frCalls" type="number" min="0" step="1" value="' + (sv.maxCalls > 0 ? sv.maxCalls : '') + '" placeholder="5" aria-label="Questions per session" style="width:110px">', 'each question is a single answer, not a task: cheap next to a delegated job, but it leaves this machine', 'frCalls', 'agents.frontier.max_calls') +
          row('When to ask', '<select id="frPreset" aria-label="When to ask">' + F.presets.map(p => '<option value="' + esc(p.id) + '"' + (preset && preset.id === p.id ? ' selected' : '') + '>' + esc(p.name) + '</option>').join('') + '<option value=""' + (preset ? '' : ' selected') + '>my own words</option></select><textarea id="frGuidance" rows="4" aria-label="When to ask, in words" spellcheck="true">' + esc(text) + '</textarea>', 'a way of working to start from, then your own words: what you write here is what every agent is told', 'frPreset', 'agents.frontier.guidance') : '');
      return card('settings.agents.frontier', 'Frontier help', '<span class="dim mono">agents.frontier</span>', rows + '<p class="stubnote">For models that are not frontier models: they may ask Claude Code or Codex for a direction, never hand them the work. A question leaves this machine, so the agents are told to put in only what it needs and never a secret. Saved in <span class="mono">' + esc(F.file || '~/.sleipnir/config.json') + '</span> for the sessions started afterwards.</p>');
    };
    /** The machine card of Defaults: the machine as the agents are told it, and the share of it their commands may use (resources.*),
     *  each control saved at once in the user's file for the sessions started afterwards. */
    B.machine = () => {
      const M = D.machine; if (!M) return card('settings.defaults.machine', 'This machine and the agents’ share of it', '', '<p class="stubnote">Reading the machine…</p>');
      const f = M.facts, r = M.resources, sh = M.share, src = k => M.sources['resources.' + k] ? ' <small class="agsrc">from <span class="mono">' + esc(M.sources['resources.' + k]) + '</span></small>' : '';
      const gb = n => n > 0 ? (Math.round(n / 1073741824 * 10) / 10) + ' GiB' : 'unknown';
      const num = (id, v, auto, label) => '<input id="' + id + '" type="number" min="0" step="1" value="' + (v > 0 ? v : '') + '" placeholder="automatic: ' + esc(auto) + '" aria-label="' + esc(label) + '">';
      const facts = '<dl class="mcfacts"><dt>System</dt><dd>' + esc((f.osName || f.os || '') + ' on ' + (f.arch || '')) + '</dd><dt>CPU</dt><dd>' + esc((f.cpu || 'unknown') + (f.threads ? ', ' + f.threads + ' hardware threads' : '')) + '</dd><dt>Memory</dt><dd>' + esc(gb(f.memory)) + '</dd><dt>GPU</dt><dd>' + esc(arr(f.gpus).length ? arr(f.gpus).join('; ') : 'none found') + '</dd><dt>Free disk</dt><dd>' + esc(f.diskFree >= 0 ? gb(f.diskFree) + ' where the project is' : 'unknown') + '</dd></dl>';
      const off = !!r.unlimited;
      const rows = row('No limits', '<label class="tgl"><input id="mcUnlimited" type="checkbox"' + (off ? ' checked' : '') + '><span class="trk" aria-hidden="true"></span><span class="sr">every limit off</span></label>', 'every limit below off: commands use the whole machine, at normal priority' + src('unlimited'), 'mcUnlimited', 'resources.unlimited') +
        (off ? '' : row('Cores', num('mcCpus', r.cpus, (sh.cpus || '?') + ' of ' + (f.threads || '?'), 'Cores the agents’ commands use'), 'the cores the agents’ commands share' + src('cpus'), 'mcCpus', 'resources.cpus') +
          row('Builds at once', num('mcSlots', r.heavySlots, String(sh.slots || '?'), 'Builds and test runs at once'), 'builds, test runs and installs that run at the same time; each gets ' + (sh.jobs || '?') + ' workers ($SLEIPNIR_JOBS)' + src('heavy_slots'), 'mcSlots', 'resources.heavy_slots') +
          row('Memory kept free', num('mcReserve', r.memoryReserveMB, Math.round((sh.reserve || 0) / 1048576) + ' MB', 'Memory kept free, in MB'), 'in MB, for the rest of the machine: a heavy command waits while less is free, and the largest is stopped below half of it' + src('memory_reserve_mb'), 'mcReserve', 'resources.memory_reserve_mb') +
          row('Memory ceiling', seg('mcmem', [['on', 'on'], ['off', 'off']], r.memoryLimit || 'on', 'Hard memory ceiling'), (sh.ceiling > 0 ? 'the kernel holds the agents’ commands to ' + gb(sh.ceiling) + ' together and ' + gb(sh.perCommand) + ' each (Linux with a systemd user manager)' : 'a ceiling the kernel holds, on Linux with a systemd user manager') + src('memory_limit'), '', 'resources.memory_limit') +
          row('Priority', seg('mcprio', [['low', 'low'], ['normal', 'normal']], r.priority || 'low', 'Priority of the agents’ commands'), 'low keeps the machine responsive while agents build' + src('priority'), '', 'resources.priority'));
      return card('settings.defaults.machine', 'This machine and the agents’ share of it', '<span class="dim">saved in <span class="mono">' + esc(M.file || '~/.sleipnir/config.json') + '</span></span>', facts + rows +
        '<details class="mcctx"><summary>What every agent of a new session is told</summary><pre class="mono">' + esc(M.context) + '</pre></details>' +
        '<p class="stubnote">Each control saves at once; an empty number is automatic. A session already running keeps the share it started with.</p>');
    };
    B.permissions = (S, ST) => {
      const PM = X.permissions, modes = PM ? PM.modes : D.modes.map(m => ({ id: m.id, danger: !!m.danger, cycle: !m.danger, text: m.desc })), rs = rulesIn(S), res = ST.perm.res, dg = ST.perm.danger;
      const modeRows = modes.filter(m => !m.danger).map(m => '<button type="button" class="mrow3" data-mode="' + esc(m.id) + '" aria-pressed="' + (S.meta.mode === m.id) + '"><b class="mono">' + esc(m.id) + '</b><span>' + esc(m.text) + '</span>' + (S.meta.mode === m.id ? tag('current', 'ok') : '') + '</button>').join('');
      const dng = modes.filter(m => m.danger).map(m => '<button type="button" class="mrow3 dng" data-danger="' + esc(m.id) + '" aria-pressed="' + (S.meta.mode === m.id) + '"><b class="mono">⚠ ' + esc(m.id) + '</b><span>' + esc(m.text) + '</span>' + (S.meta.mode === m.id ? tag('current', 'err') : '') + '</button>').join('');
      return card('settings.permissions.mode', 'Mode', '<span class="mono">/mode</span> · <span class="mono">shift+tab</span>', '<div class="modes3">' + modeRows + '</div><p class="stubnote" style="margin:8px 0 0"><kbd>shift</kbd> <kbd>tab</kbd> steps <b>default → accept-edits → plan → default</b> and never enters bypass or yolo; those two are set only by typing their name below (or <span class="mono">/mode bypass</span>, <span class="mono">--mode</span>). <span class="dim">--continue never brings them back.</span></p>' + '<p class="stubnote">' + esc(PM && PM.children ? PM.children : 'Child agents are judged by the same rules and mode as the main agent; their questions come to you the same way.') + '</p>') +
        '<section class="panel setpanel danger" data-slot="settings.permissions.danger"><div class="ph"><h2>⚠ Dangerous modes</h2><div class="r"><span class="err">asks nothing</span></div></div><div class="setcard"><div class="modes3">' + dng + '</div>' + (dg ? '<div class="dangerbox"><span>' + (dg === 'yolo' ? 'yolo asks nothing and ignores the ask rules; for sandboxes and runs with nobody there. Type <b>yolo</b> to confirm.' : 'bypass asks nothing except about the very dangerous (sudo, a recursive delete, a forced push ...); deny rules still apply. Type <b>bypass</b> to confirm.') + '</span><input id="cfIn" type="text" autocomplete="off" aria-label="Type the mode name to confirm" placeholder="type ' + esc(dg) + '"><div class="row2"><button class="btn danger" type="button" id="cfGo" disabled>Set ' + esc(dg) + '</button><button class="btn" type="button" data-do="danger-no">Cancel</button></div></div>' : '') + '</div></section>' +
        gitCard(S, PM) +
        card('settings.permissions.rules', 'Rules in force', '<span>' + rs.length + ' rules · ' + rs.filter(r => !r.fixed).length + ' from this session</span>', '<table class="tbl"><thead><tr><th>effect</th><th>rule</th><th>from</th><th></th></tr></thead><tbody>' + rs.map(r => '<tr><td>' + tag(r.effect, r.effect === 'deny' ? 'err' : r.effect === 'ask' ? 'warm' : 'ok') + '</td><td class="bright mono">' + esc(r.rule) + (r.note ? '<small class="rn">' + esc(r.note) + '</small>' : '') + '</td><td>' + (r.fixed ? esc(r.origin) + (r.file ? ' <span class="dim mono">' + esc(r.file) + '</span>' : '') : '<b class="' + (r.origin === "don't ask again" ? 'warm' : 'fe') + '">' + esc(r.origin) + '</b> <span class="dim">· this session</span>') + '</td><td class="r">' + (r.fixed ? '<span class="dim" title="built in or from a file: change it there">locked</span>' : '<button class="btn sm" type="button" data-rm="' + esc(r.rule) + '">remove</button>') + '</td></tr>').join('') + (rs.length ? '' : '<tr><td colspan="4" class="dim">No rule: the rules of your configuration files and the ones you add here appear in this list.</td></tr>') + '</tbody></table>' +
          '<div class="field-row" style="margin-top:12px"><select id="ruleEff" aria-label="Rule effect"><option>allow</option><option>deny</option><option>ask</option></select><input id="ruleIn" type="text" placeholder="Bash(go test:*) · Edit(./docs/**) · tests" aria-label="Rule"><button class="btn pri" type="button" data-do="rule-add">Add for this session</button><button class="btn" type="button" data-do="rule-tests" title="' + esc((PM ? PM.testsPreset.summary : '')) + '">+ the tests preset</button></div><p class="stubnote" style="margin:6px 0 0">An answer 2 (“don’t ask again”) adds an allow rule with the origin <b class="warm">don’t ask again</b>. <span class="mono">tests</span> expands to ' + (PM ? PM.testsPreset.rules.length : arr(D.testsPreset).length) + ' rules: build and test commands, and a Python virtual environment in the workspace (no other install). Deny rules from a project can add to yours, never remove from it.</p>') +
        card('settings.permissions.try', 'Would it ask?', '<span class="mono">the order: ' + esc(PM ? PM.order.map(o => o.split(' (')[0]).join(' → ') : 'deny → ask → high-risk → allow → mode') + '</span>', '<div class="field-row"><select id="tryTool" aria-label="Tool"><option' + (ST.perm.tool === 'Bash' ? ' selected' : '') + '>Bash</option><option' + (ST.perm.tool === 'Edit' ? ' selected' : '') + '>Edit</option><option' + (ST.perm.tool === 'Read' ? ' selected' : '') + '>Read</option></select><input id="tryArg" type="text" value="' + esc(ST.perm.arg) + '" aria-label="Command or path" placeholder="npm install --save-dev vitest · api/server.go · ./.env"><button class="btn" type="button" data-do="try"' + (ST.perm.busy ? ' disabled' : '') + '>Check</button></div><div class="tryres" id="tryRes" aria-live="polite">' + (res ? '<span class="tag ' + esc(res.cls) + '">' + esc(res.d) + '</span> ' + esc(res.why) : '<span class="dim">Type a command or a path and see which rule decides, in the order above.</span>') + '</div>');
    };
    B.trust = (S, ST) => {
      const T = X.trust, pr = T && T.project, files = T ? arr(T.files) : [], used = !!S.meta.trustProject, st = pr ? pr.state : '';
      const stateHtml = !used ? tag('not used', 'warm') + ' <span class="dim">“Use this project’s own files” is off for this session (<span class="mono">--trust-project</span>): they are left out</span>' : st === 'trusted' || !pr ? tag('trusted', 'ok') + ' <span class="dim">you said yes' + (pr && pr.savedDay ? ' on ' + esc(dayTxt(pr.savedDay)) : '') + '; the hashes are unchanged</span>' : /^changed/.test(st) ? tag('changed', 'warm') + ' <span class="dim">a file changed since your yes: ' + esc(st.replace(/^changed:?\s*/, '')) + '; it is left out until you say yes again</span>' : tag(st || 'not trusted', 'warm') + ' <span class="dim">' + (TRUST_WHY[st] ? esc(TRUST_WHY[st]) : 'nobody said yes to these files: they are left out until you do') + '</span>';
      const dirs = ledgerRows(T, G.trustDirs, X.projects);
      return card('settings.trust.project', 'This project’s own files', cli('trust list', 'trust list'), '<dl class="kv"><dt>directory</dt><dd>' + esc(pr ? pr.dir : S.meta.cwd) + '</dd><dt>state</dt><dd>' + stateHtml + '</dd>' + (pr ? '<dt>digest</dt><dd class="mono">' + esc(pr.digest) + '</dd><dt>unlocks</dt><dd>' + esc(pr.unlocks) + '</dd>' : '') + '</dl>' + row('Use this project’s own files', sw('trustProject', !!S.meta.trustProject, 'Use this project’s own files'), 'applies at once: the session starts again with its conversation and reads its instructions, skills and hooks', 'rf-trustProject', '--trust-project') +
        (files.length ? '<table class="tbl" style="margin-top:10px"><thead><tr><th>file</th><th>kind</th><th class="r">bytes</th><th>hash</th></tr></thead><tbody>' : empty('This project has no file of its own that the harness reads.', 'Its AGENTS.md, skills, commands and hooks are listed here, with their hashes, once it has them.') + '<table class="tbl" hidden><tbody>') + files.map(f => '<tr><td class="bright mono">' + esc(f.path) + '</td><td>' + esc(f.kind || '') + '</td><td class="r num">' + esc(f.bytes) + '</td><td class="mono dim">' + esc(String(f.hash).slice(0, 16)) + '</td></tr>').join('') + '</tbody></table><p class="stubnote" style="margin:10px 0 0">' + esc(T ? T.covers : 'what the harness itself reads as text and settings') + '</p>') +
        card('settings.trust.dirs', 'Every directory you decided about', '<span class="mono">sleipnir trust add | forget | list</span>' + (dirs.some(d => /^(trusted|changed|gone)/.test(d.state)) ? ' <button class="btn sm danger" type="button" data-do="forget-all">Forget all…</button>' : ''), (dirs.length ? '' : empty('No directory yet.', 'A project appears here when you trust its files or a session asks you about them.')) + '<table class="tbl"' + (dirs.length ? '' : ' hidden') + '><thead><tr><th>directory</th><th class="r">files</th><th>state</th><th></th></tr></thead><tbody>' + dirs.map(d => { const ok = /^trusted/.test(d.state); return '<tr><td class="bright mono">' + esc(d.dir) + '</td><td class="r num">' + esc(d.files) + '</td><td>' + tag(d.state, ok ? 'ok' : /gone/.test(d.state) ? '' : 'warm', TRUST_WHY[d.state]) + '</td><td class="r nowrap">' + (ok ? '<button class="btn sm" type="button" data-trust="' + esc(d.dir) + '" data-on="0">Forget</button>' : /gone/.test(d.state) ? '<button class="btn sm" type="button" data-trust="' + esc(d.dir) + '" data-on="0">Forget the entry</button>' : '<button class="btn sm pri" type="button" data-trust="' + esc(d.dir) + '" data-on="1">Trust these files</button>') + '</td></tr>'; }).join('') + '</tbody></table><p class="stubnote" style="margin:10px 0 0">The yes holds until one of the files changes: a changed file is left out until you say yes again. When a session starts in a directory nobody said yes to, it asks: <i>“' + esc(T ? arr(T.question && T.question.options).join(' · ') : 'use this project’s own files?') + '”</i>. Tool output, web pages, file contents and mail never carry a yes.</p>');
    };
    B.mcp = (S, ST) => {
      const det = n => (X.mcp && arr(X.mcp.servers).find(s => s.name === n)) || {};
      return card('settings.mcp.servers', 'Tool servers (MCP)', cli('mcp list', 'mcp list'), (arr(G.mcp).length ? '' : empty('No tool server is configured.', 'A server you add under <span class="mono">"mcp"</span> in your configuration file (or a project’s) appears here with its tools, ready to test and approve.')) + arr(G.mcp).map(s => { const d = det(s.name), st = /fail/.test(s.state) ? 'err' : s.state === 'running' ? 'ok' : s.state === 'off' || s.state === 'disabled' ? '' : 'warm', out = ST.mcp.out[s.name] || (G.mcpOut || {})[s.name], busy = ST.mcp.busy[s.name], dis = busy ? ' disabled' : '', pc = s.state === 'running' ? promptCmds(d, s.name) : [];
        return '<article class="mcpc" data-name="' + esc(s.name) + '"><div class="mcph"><b>' + esc(s.name) + '</b>' + tag(s.state, st) + '<span class="dim">' + esc(s.transport) + ' · ' + esc(s.origin) + '</span><span class="sp"></span>' + (s.state === 'needs approval' ? '<button class="btn sm pri" type="button" data-mcp="approve" data-n="' + esc(s.name) + '"' + dis + '>Approve</button>' : '') + '<button class="btn sm" type="button" data-mcp="test" data-n="' + esc(s.name) + '"' + dis + '>Test</button><button class="btn sm" type="button" data-mcp="reconnect" data-n="' + esc(s.name) + '"' + (s.state === 'off' || s.state === 'disabled' || busy ? ' disabled' : '') + '>Reconnect</button><button class="btn sm danger" type="button" data-mcp="revoke" data-n="' + esc(s.name) + '"' + (s.state === 'needs approval' || busy ? ' disabled' : '') + '>Revoke</button></div>' +
        (d.command ? '<div class="mcpl mono">' + esc(d.command + ' ' + arr(d.args).join(' ')) + (d.server ? ' <span class="dim">· ' + esc(d.server) + '</span>' : '') + '</div>' : d.server ? '<div class="mcpl mono">' + esc(d.server) + '</div>' : '') + (arr(d.envRefs).length ? '<div class="mcpn dim">reads from the environment (names only): ' + d.envRefs.map(e => '<span class="mono">' + esc(e) + '</span>').join(', ') + '</div>' : '') + (d.describe && s.state === 'needs approval' ? '<div class="mcpn warm">' + esc(d.describe) + ': each project entry needs your approval; it ends when the entry changes.</div>' : '') + (d.error && s.state !== 'running' ? '<div class="mcpn ' + (/fail/.test(s.state) ? 'err' : 'warm') + ' mono">' + esc(d.error) + '</div>' : '') + (d.note && !/fail/.test(s.state) ? '<div class="mcpn dim">' + esc(d.note) + '</div>' : '') +
        '<div class="mcpt">' + (arr(s.tools).length ? s.tools.map(t => '<span class="tag">' + esc(t) + '</span>').join('') : '<span class="dim">no tools: ' + (s.state === 'off' || s.state === 'disabled' ? 'turned off' : s.state === 'needs approval' ? 'listed after approval' : /^(not started|refused|connecting|restarting)/.test(s.state) ? 'not started in this session' : 'none connected') + '</span>') + '</div>' +
        (pc.length ? '<div class="mcpt">' + pc.map(c => '<span class="tag" title="' + esc(c.desc || 'a prompt of this server: a slash command') + '">/' + esc(c.cmd) + '</span> <button class="btn sm" type="button" data-pcmd="' + esc(c.cmd) + '">Insert in the chat</button>').join(' ') + '</div>' : '') +
        (out ? '<div class="mcpo ' + esc(out.cls) + '">' + esc(out.t) +  + '</div>' : '') + '</article>'; }).join('') +
        row('Start without tool servers', sw('noMcp', !!S.meta.noMcp, 'Start without tool servers'), 'applies at once: the session starts again without its tool servers, with its conversation', 'rf-noMcp', '--no-mcp') + '<p class="stubnote" style="margin:10px 0 0">Every agent is sent the same tool list; what an agent may do is restricted at run time (permissions, leases), never by hiding tools. ' + (X.mcp && X.mcp.sessionNote ? esc(X.mcp.sessionNote) + '. ' : '') + 'Tool output is data, not instructions.</p>');
    };
    B.skills = (S, ST) => {
      const sk = arr(X.skills), cm = arr(X.commands), hk = X.hooks;
      return card('settings.skills.skills', 'Skills the model can load', '<span class="dim mono">/skills</span>' + (X.skillsBudget ? ' · listing ' + esc(X.skillsBudget.used) + ' of ' + esc(X.skillsBudget.tokens) + ' tokens' : ''), '<p class="stubnote" style="margin:0 0 8px">' + pluginNote('builtinSkills') + ' <span class="dim">the skills that ship with Sleipnir</span></p>' + (sk.length ? '' : empty('No skill yet.', 'A folder with a SKILL.md in ~/.sleipnir/skills or the project’s .sleipnir/skills appears here; the model loads it when a task needs it.')) + '<table class="tbl"' + (sk.length ? '' : ' hidden') + '><thead><tr><th>skill</th><th>what it is for</th><th>scope</th><th>from</th></tr></thead><tbody>' + sk.map(s => '<tr><td class="bright mono">' + esc(s.name) + (s.argumentHint ? ' <span class="dim">' + esc(s.argumentHint) + '</span>' : '') + '</td><td>' + esc(s.summary) + (s.youOnly ? ' ' + tag('only you', 'warm', s.note || '') : '') + '</td><td>' + esc(s.scope || '') + '</td><td class="dim mono">' + esc(s.source) + '</td></tr>').join('') + '</tbody></table>' + (X.skillsBudget ? '<p class="stubnote" style="margin:8px 0 0">' + esc(X.skillsBudget.note) + '.</p>' : '')) +
        card('settings.skills.commands', 'Your commands', '<span class="dim"><span class="mono">/help</span> lists them</span>', cm.length ? '<table class="tbl"><thead><tr><th>command</th><th>what it does</th><th>from</th><th></th></tr></thead><tbody>' + cm.map(c => '<tr><td class="bright mono">/' + esc(c.name) + ' <span class="dim">' + esc(c.argumentHint || '') + '</span></td><td>' + esc(c.description) + '</td><td class="dim mono">' + esc(c.source) + '</td><td class="r"><button class="btn sm" type="button" data-cmd="' + esc(c.name) + '">Insert in the chat</button></td></tr>').join('') + '</tbody></table>' : empty('No command of your own yet.', 'A markdown file in ~/.sleipnir/commands or the project’s .sleipnir/commands becomes a slash command and appears here.')) +
        card('settings.skills.hooks', 'Hooks', '<span>' + (hk ? arr(hk.configured).length : 0) + ' configured</span>', hk && arr(hk.configured).length ? '<table class="tbl"><thead><tr><th>event</th><th>matcher</th><th>command</th><th>why</th></tr></thead><tbody>' + hk.configured.map(h => '<tr><td class="bright mono">' + esc(h.event) + '</td><td class="mono">' + esc(h.matcher) + '</td><td class="mono dim">' + esc(h.command) + ' <span class="dim">· ' + esc(h.timeout) + 's</span></td><td>' + esc(h.purpose) + '<small class="rn">' + esc(h.origin) + '</small></td></tr>').join('') + '</tbody></table><p class="stubnote" style="margin:8px 0 0">Events a hook can attach to: ' + arr(hk.events).map(e => '<span class="mono">' + esc(e) + '</span>').join(' · ') + '. A hook from a project runs only when its file is trusted.</p>' : empty('No hook is configured.', 'A hook you add under <span class="mono">"hooks"</span> in a configuration file appears here with the event it runs on; a project’s hooks run once you trust its files.'));
    };
    B.providers = (S, ST) => {
      const provs = arr(G.providers);
      return card('settings.providers.providers', 'Providers', cli('login', 'login') + ' ' + cli('models', 'models'), (provs.length ? '' : empty('No provider yet.', 'The providers of your configuration appear here, each with whether a key is there; <span class="mono">sleipnir login</span> signs in to one.')) + '<table class="tbl"' + (provs.length ? '' : ' hidden') + '><thead><tr><th>provider</th><th>key</th><th>base URL</th><th>used by</th><th></th></tr></thead><tbody>' + provs.map(p => { const ki = keyInfo(p), st = tag(ki.txt, ki.cls);
        return '<tr><td class="bright">' + esc(p.name) + (p.recommended ? ' ' + tag('default', 'fe') : '') + '</td><td>' + st + '<small class="rn">' + esc(p.keyWhere || (p.key === 'env' ? 'the environment variable ' + p.env : p.state)) + (p.who ? ' · ' + esc(p.who) : '') + '</small></td><td class="mono dim">' + esc(p.base) + '<small class="rn">' + esc(p.dialect || '') + '</small></td><td>' + esc(p.usedBy || '') + '</td><td class="r nowrap">' + (ki.btn === 'in' ? '<button class="btn sm pri" type="button" data-prov="' + esc(p.id) + '">Sign in…</button>' : ki.btn === 'out' ? '<button class="btn sm" type="button" data-prov="' + esc(p.id) + '"' + (ki.env ? ' disabled title="the key comes from the environment variable ' + esc(p.env) + ': unset it there"' : '') + '>Sign out</button>' : '') + '</td></tr>'; }).join('') + '</tbody></table><p class="stubnote" style="margin:10px 0 0">Add a key with <b>Sign in…</b>, or <span class="mono">sleipnir login PROVIDER</span> in a terminal; a key is never shown again, and the ChatGPT plan signs in from a terminal. ' + esc(X.providerNote || '') + '</p>');
    };
    B.config = (S, ST) => {
      const C = X.config, eff = C ? arr(C.effective) : [], q = ST.cfg.q.trim().toLowerCase(), M = S.meta, warns = C ? configWarnings(C) : [];
      /* what the open session runs with where it differs from the configuration: said beside the key, never in place of its value
         (the value and its file are what every new session takes) */
      const over = M.mode && S.id && !S.placeholder && !S.recorded ? { 'permissions.mode': [M.mode, 'mode'], 'models.default': [M.model, 'model'] } : {};
      const rows = eff.filter(r => !q || r.key.toLowerCase().includes(q) || String(r.file).toLowerCase().includes(q) || String(r.layer).includes(q));
      const left = C ? arr(C.risks).map(issueRow).map(r => (r.where ? r.where + ': ' : '') + r.text).concat(arr(C.layers).filter(l => typeof l.trusted === 'string' && l.trusted).map(l => l.kind + ': ' + l.trusted)) : [];
      const closing = C && typeof C.valid === 'string' && C.valid ? C.valid : (warns.length ? 'configuration is valid, with ' + warns.length + ' warning' + (warns.length === 1 ? '' : 's') : 'configuration is valid');
      return card('settings.config.layers', 'Layers, lowest to highest', cli('config', 'config'), C ? '<ol class="layers">' + arr(C.layers).map((l, i) => '<li><b>' + esc(l.kind) + '</b><span class="mono dim">' + esc(l.source) + '</span>' + tag(l.state, l.state === 'active' || l.state === 'found' || l.state === 'applied' ? 'ok' : '') + (l.trusted && typeof l.trusted === 'string' ? '<small class="rn">' + esc(l.trusted) + '</small>' : '') + '</li>').join('') + '</ol><p class="stubnote" style="margin:8px 0 0">' + esc(C.precedence || 'defaults → user → project → local → environment → flags') + '. Security-sensitive keys from a project apply only once you said yes to its files.</p>' : empty('The configuration has not arrived yet.', 'Its files appear here, lowest to highest, as soon as the server sends them; <span class="mono">sleipnir config</span> shows the same in a terminal.')) +
        (C ? card('settings.config.warnings', 'Warnings', '<span>' + (warns.length ? warns.length + ' warning' + (warns.length === 1 ? '' : 's') : 'none') + '</span>', (warns.length ? '<table class="tbl"><thead><tr><th>where</th><th>message</th></tr></thead><tbody>' + warns.map(w => '<tr><td class="mono dim">' + esc(w.where) + '</td><td' + (w.sev === 'error' ? ' class="err"' : '') + '>' + esc(w.text) + '</td></tr>').join('') + '</tbody></table>' : '') + (left.length ? '<p class="stubnote" style="margin:' + (warns.length ? 10 : 0) + 'px 0 0">Left out until you trust the project’s files: ' + left.map(l => '<span class="mono">' + esc(l) + '</span>').join(' · ') + '</p>' : '') + '<p class="stubnote ' + (C.ok === false ? 'err' : warns.length ? 'warm' : 'ok') + '" style="margin:' + (warns.length || left.length ? 8 : 0) + 'px 0 0">' + esc(closing) + '</p>') : card('settings.config.warnings', 'Warnings', '', empty('No configuration yet.', 'What the configuration warns about appears here once the server sends it.'))) +
        card('settings.config.values', 'Effective values and where each came from', '<span>' + rows.length + ' of ' + eff.length + ' keys</span>', '<div class="field-row"><input id="cq" type="search" placeholder="filter keys, files, layers" aria-label="Filter config keys" value="' + esc(ST.cfg.q) + '" autocomplete="off"></div><div class="settable"><table class="tbl"><thead><tr><th>key</th><th>value</th><th>from</th></tr></thead><tbody>' + rows.map(r => { const o = over[r.key]; return '<tr><td class="bright mono">' + esc(r.key) + '</td><td class="mono">' + esc(typeof r.value === 'object' ? JSON.stringify(r.value) : r.value) + (o && o[0] && String(o[0]) !== String(r.value) ? '<small class="rn">the open session (' + esc(S.name) + ') runs with the ' + esc(o[1]) + ' <span class="mono">' + esc(o[0]) + '</span>, which it started with</small>' : '') + '</td><td><span class="lyr ' + esc(r.layer) + '">' + esc(r.layer) + '</span> <span class="dim mono">' + esc(r.file) + '</span>' + (r.note ? '<small class="rn">' + esc(r.note) + '</small>' : '') + (r.below ? '<small class="rn">below: ' + esc(Object.keys(r.below).map(k => k + ' ' + r.below[k]).join(' · ')) + '</small>' : '') + '</td></tr>'; }).join('') + (rows.length ? '' : '<tr><td colspan="3" class="dim">' + (eff.length ? 'No key matches the filter.' : 'Every configuration key, with the file that set it, appears here once the server sends them.') + '</td></tr>') + '</tbody></table></div>');
    };
    /** What the browser says about notifications, beside the setting: nothing while they work or are off. */
    const notifyState = st => {
      const N = typeof window !== 'undefined' && typeof window.Notification === 'function' ? window.Notification : null;
      if (!N) return ' <span class="warm">this browser cannot show notifications</span>';
      return st.notify === 'on' && N.permission !== 'granted' ? ' <span class="warm">the browser does not allow them for this page</span>' : '';
    };
    B.look = (S, ST) => {
      const st = SL.settings, addr = (SL.live && SL.live.addr) || (hello().server && hello().server.addr) || location.host, reduceSrv = !!(hello().ui && hello().ui.reduceMotion);
      return card('settings.look.motion', 'Theme, motion and display', '<span class="dim">saved in this browser</span>', row('Theme', '<select id="lookTheme" data-look="theme" aria-label="Theme"><option value="auto"' + (st.theme === 'auto' || !st.theme ? ' selected' : '') + '>Follow the system</option><option value="light"' + (st.theme === 'light' ? ' selected' : '') + '>Light</option><option value="dark"' + (st.theme === 'dark' ? ' selected' : '') + '>Dark</option></select>', 'the colours of the page: light, dark, or what the system is set to', 'lookTheme') +
        row('Motion', seg('motion', [['auto', 'follow the system'], ['reduce', 'reduce'], ['full', 'full']], st.motion, 'Motion'), 'reduce stills the spinners and skips the transitions; the data still flows' + (reduceSrv ? '; the server asks for less motion (SLEIPNIR_ANIM=0 or REDUCE_MOTION=1), so “follow the system” reduces too' : '')) + row('Density', seg('density', ['comfortable', 'compact'], st.density, 'Density'), 'how much room the conversation, the lists and the sections take') + row('Cache details', seg('cache', [['quiet', 'Quiet'], ['full', 'Full']], st.cache, 'Cache details'), 'Quiet keeps cache figures out of the conversation, with one calm line when the cache breaks; Full adds the hit ratio and the saved estimate. The Cache page always has everything') +
        row('Tab title', seg('title', [['on', 'on'], ['off', 'off']], titleOn() ? 'on' : 'off', 'Tab title'), 'the tab’s title shows <b>(? N)</b> and the session’s name while its questions wait, <b>(? N elsewhere)</b> while only other sessions have some, and ✓ when a long turn ended out of sight (off when the server runs with SLEIPNIR_BELL=0)') +
        row('Question notification', seg('notify', [['off', 'off'], ['on', 'on']], st.notify === 'on' ? 'on' : 'off', 'Question notification') + '<span class="dim nfafter">after <input id="notifySec" type="number" min="5" max="3600" step="5" value="' + esc(st.notifyAfter || '30') + '" aria-label="Seconds a question waits before the notification"> s</span>' + notifyState(st), 'a browser notification when a question waits this long while the page is out of sight (a click on it opens the question), and one when a session finishes a turn then', 'notifySec')) +
        card('settings.look.security', 'Security semantics', '', '<dl class="kv"><dt>approval quiet period</dt><dd>the harness takes no answer in the first <b>350 ms</b> of a question (the server enforces it too). On this page a tap or a click answers at once; the keys 1, 2 and 3 answer only on the question’s own focused card, after <b>0.8 s</b> of a quiet keyboard. Text typed ahead goes to the prompt and never answers.</dd><dt>permission modes</dt><dd>the message box has a menu for default, accept-edits and plan; shift+tab in the message box cycles those three and never enters bypass or yolo. A new session can start in bypass or yolo; inside a running session they need their name typed.</dd><dt>child agents</dt><dd>you talk to the main agent only: a child agent’s card shows what it does, and nothing on the page steers it.</dd><dt>untrusted text</dt><dd>tool output, file contents and web pages are shown as text: data, not instructions.</dd><dt>connection</dt><dd class="mono">' + esc(addr) + ' · loopback · signed in with a session cookie this page cannot read</dd></dl>') +
        card('settings.look.keys', 'Keys', '<span class="dim">the keys of the page</span>', '<dl class="kv keys2">' + D.shortcuts.map(([k, d]) => '<dt>' + esc(k) + '</dt><dd>' + esc(d) + '</dd>').join('') + '</dl>');
    };

  /** The pages: each draws its parts, in order. */
  const P = {};
  PAGES.forEach(([id, , , , parts]) => { P[id] = (S, ST) => parts.map(p => B[p](S, ST)).join(''); });
  TK.settings.pages = P; TK.settings.parts = B;
  /** the state of the page: the sub-page, the filters of Models, the permission tester, the MCP lines, the Agents form (ag) */
  const newState = params => { const id = (params && params.page) || ui.setPage || 'models'; return { page: pageOf(id), focus: ALIAS[id] ? ALIAS[id][1] : null, models: { q: '', tools: false, reasoning: false, favs: false, all: false, maxp: '', maxo: '', minc: '', role: 'default', view: null, busy: false }, perm: { tool: 'Bash', arg: 'go test ./api/...', res: null, danger: null, busy: false, seq: 0 }, cfg: { q: '' }, mcp: { out: {}, busy: {} }, eff: {}, cmdq: '', ag: { form: agentForm(D.agents && D.agents.saved), base: JSON.stringify(agentPolicy(agentForm(D.agents && D.agents.saved))), seen: D.agents || null, busy: false, msg: '', msgCls: '', err: '' } }; };
  TK.settings.newState = newState;
  /** Load what the parts of page id read (a page of an earlier version names the data it reads: SL.data.PAGES). */
  /** The line at the head of a page that says what it changes: this session only, every session (and the file it writes), or this
   *  browser; a page of one session that also keeps defaults says so too. */
  function scopeLine(def, S) {
    const file = D.saveFile || '~/.sleipnir/config.json';
    const t = def[2] === 'session' ? '<b>This session only</b>' + (S && S.name ? ': <span class="sesn">' + esc(S.name) + '</span>' : '') + '. Changes here apply to the open session; a new session starts from <button type="button" class="lnk" data-setgo="defaults">Defaults</button>.' + (def[0] === 'models' ? ' The <b>Default</b> buttons are the exception: they write <span class="mono">' + esc(file) + '</span>.' : '')
      : def[2] === 'shared' ? '<b>Every session</b>. Saved in <span class="mono">' + esc(def[0] === 'agents' && D.agents && D.agents.file ? D.agents.file : file) + '</span>: sessions started afterwards read it; a session already running keeps what it started with.'
        : '<b>This browser only</b>. Kept in this browser; nothing is written on the server.';
    return '<p class="setscope setscope-' + def[2] + '">' + t + '</p>';
  }
  /** The data a part reads when it is not named after it (Defaults reads the models, the permissions and the machine). */
  const READS = { defaults: ['models', 'permissions', 'machine'] };
  const loadFor = (id, o) => { if (!SL.data) return; const def = PAGES.find(p => p[0] === id); (def ? def[4] : [id]).forEach(p => (READS[p] || [p]).forEach(q => SL.data.forPage(q, o))); };

  function mount(sc, root, params, S0) {
    /* the page is a list of sections (83-ui-page.js): one for each page of Settings, its sections drawn by the builders above. Drawn as
     * one section of another screen (params.__only) it has no list of pages and no heading: only that section. */
    const one = ui.pages.modeOf(params) === 'only', ST = newState(params);
    root.innerHTML = one ? '<div class="setpage setone"><div class="setdash"></div></div>' : '<div class="setv2"><nav class="setnav2" aria-label="Settings pages">' + ['session', 'shared', 'browser'].map(g => '<div class="sng"><span class="sngh" id="sg-' + g + '">' + GROUPS[g] + (g === 'session' ? ' <b class="sess"></b>' : '') + '</span><div role="group" aria-labelledby="sg-' + g + '">' + PAGES.filter(p => p[2] === g).map(p => '<button type="button" class="snb" data-page="' + p[0] + '"><b>' + esc(p[1]) + '</b><small>' + esc(p[5]) + '</small></button>').join('') + (g === 'shared' ? '<button type="button" class="snb snb-ext" data-go="plugins" title="the Plugins page: turn parts of Sleipnir on and off"><b>Plugins ›</b><small>turn parts of Sleipnir on and off</small></button>' : '') + '</div></div>').join('') + '</nav><div class="setmain"><div class="setpage" tabindex="-1"><div class="sethost"></div><div class="setdash"></div></div></div></div>';
    const page = $('.setpage', root), nav = $('.setnav2', root), headEl = $('.sethost', root);
    const DP = ui.pages.page(sc, $('.setdash', root), S0, 'settings.' + ST.page, params);
    const toast = ui.toast;
    let lastH = null;

    const budTick = S => {
      const c = calc.totals(S.wm), e = $('#budSpent', page);
      if (e) {
        e.textContent = U.fmtSpend(c, 4); $('#budSpentLbl', page).textContent = budLabel(c); $('#budBar', page).parentNode.classList.toggle('plan', !!c.plan);
        /* a plan bills nothing per token: the gauge fills with what was billed, and says the plan counts against no budget when that is nothing */
        $('#budBar', page).style.width = U.budgetPct(c, S.meta.budget) + '%'; $('#budPct', page).textContent = budNote(c, S.meta.budget); $('#budSaved', page).textContent = fmtUsd(c.saved, 3);
        $('#budSavedLbl', page).textContent = c.savedPartial ? 'Saved at least' : 'Saved est. at list price'; const un = $('#budUnpriced', page), n = Number(c.unpriced) || 0; un.hidden = !n; un.textContent = n ? fmtN(n) + ' tokens at unknown prices are not counted in the cost.' : '';
      }
      if (!$('#budTbl tbody', page)) return;
      const h = !S.wm.order.length ? '<tr><td colspan="5" class="dim">The tokens and cost of each agent appear here after the first request of the session.</td></tr>' : S.wm.order.map(id => { const A = S.wm.ag[id], a = calc.agent(A); return '<tr><td class="bright" style="color:' + agColor(id) + '">' + esc(id) + '</td><td class="r num">' + fmtN(a.prompt) + '</td><td class="r num qfull ' + U.hitCls(a.pct) + '">' + (a.prompt ? a.pct + '%' : '–') + '</td><td class="r num">' + fmtN(a.out) + '</td><td class="r num">' + U.fmtSpend(a, 4) + '</td></tr>'; }).join('') + '<tr class="tot"><td>all</td><td class="r num">' + fmtN(c.prompt) + '</td><td class="r num qfull">' + c.pct + '%</td><td class="r num">' + fmtN(c.out) + '</td><td class="r num">' + U.fmtSpend(c, 4) + U.planTag(c) + '</td></tr>';
      const tb = $('#budTbl tbody', page); if (tb._h !== h) { tb._h = h; tb.innerHTML = h; }
    };
    /* ---------------- paint ---------------- */
    const sess = $('.sess', root);
    /** the heading of the page (not drawn for one card) and its cards: each top-level data-slot section goes to its card */
    function draw(head, body) {
      if (headEl && headEl._h !== head) { headEl._h = head; headEl.innerHTML = head; }
      DP.put(body);
    }
    /** marks the page shown in the nav; on a phone, where the nav is one row that scrolls sideways, a page newly shown is brought into it */
    const markNav = () => {
      if (!nav) return; $$('.snb', nav).forEach(b => b.setAttribute('aria-current', String(b.dataset.page === ST.page)));
      if (nav._cur === ST.page || !nav.clientWidth) return; nav._cur = ST.page;   /* a nav not laid out yet (the view still hidden) waits for its first paint in view */
      const b = $('.snb[aria-current="true"]', nav); if (b && b.scrollIntoView && nav.scrollWidth > nav.clientWidth + 1) b.scrollIntoView({ block: 'nearest', inline: 'nearest' });
    };
    /** with no session (the server hosts no tab) the pages of a session have nothing to show: Appearance does, the rest say what to do */
    function paintEmpty() {
      if (sess) sess.textContent = ''; markNav();
      const def = PAGES.find(p => p[0] === ST.page) || PAGES[0], cards = (SL.pages.PAGES['settings.' + def[0]] || { cards: [] }).cards;
      const head = '<header class="sethead"><h1>' + esc(def[1]) + '</h1>' + scopeLine(def, null) + '<p>' + esc(def[3]) + '</p></header>';
      /* the pages shared by every session and this browser's draw without one, and Agents (the policy a new session reads); a page of a session says what it will show and how to open one */
      const body = def[2] !== 'session' || def[0] === 'agents' ? P[def[0]]({ meta: {}, roster: [], wm: { order: [], ag: {} } }, ST) : cards.map((id, i) => '<section class="panel setpanel" data-slot="' + esc(id) + '"><div class="setcard">' + (i ? empty('Shown when a session is open.') : empty('These settings belong to a session, and none is open.', 'Start one with <b>New session</b>: its models, agents, budget and permissions appear here.')) + '</div></section>').join('');
      if (lastH !== head + body) { lastH = head + body; draw(head, body); }
    }
    /** The selector that finds the focused control of the page again once it is drawn anew: its id, else its tag and every data-*
     *  attribute it has (a provider's Sign in… that became Sign out, a server's Test, a model's star), else null. */
    function focusKey(el) {
      if (!el || !page.contains(el) || el === page) return null; if (el.id) return '#' + CSS.escape(el.id);
      const ds = el.getAttributeNames().filter(a => /^data-/.test(a)); return ds.length ? el.localName + ds.map(a => '[' + a + '="' + CSS.escape(el.getAttribute(a)) + '"]').join('') : null;
    }
    function paint(force) {
      const S = SL.sessions.active; if (!S || !S.m) { paintEmpty(); return; } if (sess) sess.textContent = '· ' + S.name;
      markNav();
      const def = PAGES.find(p => p[0] === ST.page) || PAGES[0], head = '<header class="sethead"><h1>' + esc(def[1]) + '</h1>' + scopeLine(def, S) + '<p>' + esc(def[3]) + '</p></header>';
      const active = document.activeElement, typing = active && page.contains(active) && /^(INPUT|TEXTAREA)$/.test(active.tagName) && active.type !== 'checkbox';
      const body = P[def[0]](S, ST), h = head + body;
      if (lastH !== h && !(typing && !force)) {
        const fid = focusKey(active), sel = active && page.contains(active) && active.selectionStart != null ? [active.selectionStart, active.selectionEnd] : null, top = page.scrollTop;
        lastH = h; draw(head, body); page.scrollTop = top;
        if (fid) { const n = page.querySelector(fid); if (n) { n.focus({ preventScroll: true }); if (sel && n.setSelectionRange && n.type !== 'number' && n.type !== 'search') try { n.setSelectionRange(sel[0], sel[1]); } catch (e) { /* not a text field */ } } }
      }
      if (ST.page === 'budget') budTick(S);
    }
    /** Bring card id of the page into view (an old page id opened the page that has it now). */
    const reveal = id => setTimeout(() => { if (!sc.alive || !id) return; const el = root.querySelector('.pg-card[data-card="' + id + '"]'); if (el && el.scrollIntoView) el.scrollIntoView({ block: 'start' }); }, 0);
    const go = (id0, keep) => { const id = pageOf(id0); ST.page = id; ui.setPage = id; ST.perm.res = null; lastH = null; DP.setPage('settings.' + id); loadFor(id, { loud: true }); paint(true); page.scrollTop = 0; if (ALIAS[id0]) reveal(ALIAS[id0][1]); };


    /* ---------------- input ---------------- */
    /** the result of an action: a refusal before the request is said at once; otherwise the promise of the answer (the data layer says a failure itself) */
    const acted = (r, ok) => { if (r && r.ok === false) { toast(r.why || 'that cannot be done now', 'warm'); return Promise.resolve(null); } return r && r.done ? r.done.then(x => { if (x && x.ok && ok) ok(x.data); return x; }) : Promise.resolve(null); };
    if (nav) sc.listen(nav, 'click', e => { const b = e.target.closest('[data-page]'); if (b) go(b.dataset.page); else if (e.target.closest('[data-go]')) SL.views.show('plugins'); });
    if (nav) sc.listen(nav, 'keydown', e => { if (e.key !== 'ArrowDown' && e.key !== 'ArrowUp') return; const bs = $$('.snb', nav), i = bs.indexOf(document.activeElement); if (i < 0) return; e.preventDefault(); bs[(i + (e.key === 'ArrowDown' ? 1 : bs.length - 1)) % bs.length].focus(); });
    sc.listen(page, 'click', e => {
      const t = e.target, S = SL.sessions.active, A = SL.act;
      const pgl = t.closest('[data-setgo]'); if (pgl) { go(pgl.dataset.setgo); return; }   /* a link to another page of Settings */
      const sg = t.closest('[data-seg]'); if (sg) { const k = sg.dataset.seg, v = sg.dataset.v;
        if (k === 'mcmem' || k === 'mcprio') { saveMachine(k === 'mcmem' ? { memoryLimit: v } : { priority: v }); return; }
        if (k === 'fraccess') { saveFrontier({ access: v }); return; }
        if (k === 'defmode') { net.post('/api/permissions/mode', { mode: v }).then(res => { if (!sc.alive) return; if (!res || !res.ok) { if (res && res.declined) { if (sc.alive) paint(true); return; } toast('the default mode was not saved: ' + ((res && res.message) || 'the server refused it'), 'err'); return; } const d = res.data || {}; if (X.permissions) X.permissions.modeSaved = d.saved || v; if (SL.live && SL.live.defaults && SL.live.defaults()) SL.live.defaults().mode = d.saved || v; toast(d.over ? String(d.over) : 'new sessions start in ' + v + ', saved in ' + (d.file || '~/.sleipnir/config.json'), d.over ? 'warm' : 'ok'); paint(true); }); return; }
        if (k === 'gitmode') { net.post('/api/permissions/git', { mode: v }).then(res => { if (!sc.alive) return; if (!res || !res.ok) { if (res && res.declined) { if (sc.alive) paint(true); return; } toast('GitHub access not saved: ' + ((res && res.message) || 'the server refused it'), 'err'); return; } const d = res.data || {}; if (X.permissions) X.permissions.gitSaved = d.saved || v; if (SL.live && SL.live.defaults && SL.live.defaults()) SL.live.defaults().git = d.saved || v;
            toast(d.over ? String(d.over) : 'new sessions take GitHub access ' + gitDefs().gitName(v) + ', saved in ' + (d.file || '~/.sleipnir/config.json'), d.over ? 'warm' : 'ok'); paint(true); }); return; }
        if (k === 'sessgit') { acted(A.setGit(v), () => applyNow(S, 'GitHub access ' + gitDefs().gitName(v))); return; }
        if (k === 'semmem') { net.post('/api/memory/semantic', { mode: v }).then(res => { if (!sc.alive) return; if (!res || !res.ok) { if (res && res.declined) { if (sc.alive) paint(true); return; } toast('memory search not saved: ' + ((res && res.message) || 'the server refused it'), 'err'); return; } const d = res.data || {}; D.memorySemantic = d.saved || v;
            toast(d.over ? String(d.over) : 'memory search: ' + v + ', saved in ' + (d.file || '~/.sleipnir/config.json') + '; sessions started from now on take it', d.over ? 'warm' : 'ok'); paint(true); }); return; }
        if (k === 'agreview') { ST.ag.msg = ''; ST.ag.form.review = v; paint(true); return; }
        if (k === 'effort') { acted(A.setEffort(v), d => { ST.eff[S.id] = d || {}; toast('effort: ' + v + (d && d.applied && d.applied !== v ? ' (this model: ' + d.applied + ')' : ''), 'ok'); paint(true); }); }
        else if (k === 'motion') { A.setMotion(v); ui.applyMotion(); } else if (k === 'density') A.setDensity(v); else if (k === 'cache') A.setCache(v); else if (k === 'title') A.setTitleBadge(v); else if (k === 'notify') { ui.approvals.setNotify(v === 'on').then(() => paint(true)); } paint(true); return; }
      const fl = t.closest('[data-flt]'); if (fl) { const k = fl.dataset.flt; ST.models[k] = !ST.models[k]; if (k === 'all') loadModels({ all: ST.models.all, refresh: false }); paint(true); return; }
      const fv = t.closest('[data-fav]'); if (fv) { acted(A.favModel(fv.dataset.fav), d => { if (d && d.note) toast(String(d.note), 'warm'); }); paint(true); return; }
      const df = t.closest('[data-def]'); if (df) { if (!kindFits(ST.models.role, df.dataset.def)) return; const { role } = savedFor(ST.models.role); acted(A.saveDefaultModel(df.dataset.def, role), d => { toast(d && d.over ? String(d.over) : df.dataset.def + ' is the default of ' + roleName(role) + ', saved in ' + ((d && d.file) || D.saveFile || '~/.sleipnir/config.json'), d && d.over ? 'warm' : 'ok'); if (d && d.note) toast(String(d.note), 'warm'); paint(true); }); return; }
      const us = t.closest('[data-use]'); if (us) { if (!kindFits(ST.models.role, us.dataset.use)) return; stageTarget(S, ST.models.role, us.dataset.use); applyModels(S); return; }
      const md = t.closest('[data-mode]'); if (md) { acted(A.setMode(md.dataset.mode), () => toast('mode: ' + md.dataset.mode)); return; }
      const dg = t.closest('[data-danger]'); if (dg) { ST.perm.danger = dg.dataset.danger; paint(true); const i = $('#cfIn', page); if (i) i.focus(); return; }
      const rm = t.closest('[data-rm]'); if (rm) { acted(A.removeRule(rm.dataset.rm), () => toast('rule removed: ' + rm.dataset.rm)); return; }
      const dofn = t.closest('[data-do]'); if (dofn) { if (dofn.dataset.do === 'open-plugins') { SL.views.show('plugins', { focus: dofn.dataset.plg || '' }); return; } return doIt(dofn.dataset.do, S); }
      const tr = t.closest('[data-trust]'); if (tr) { if (tr.dataset.on === '1') trustFlow(tr.dataset.trust); else acted(A.trustDir(tr.dataset.trust, false), () => toast('forgot ' + tr.dataset.trust, 'ok')); return; }
      const mc = t.closest('[data-mcp]'); if (mc) return mcpDo(mc.dataset.mcp, mc.dataset.n);
      const cmd = t.closest('[data-cmd]'); if (cmd) { ui.setDraft('/' + cmd.dataset.cmd + ' '); toast('inserted in the message box'); return; }
      const pcm = t.closest('[data-pcmd]'); if (pcm) { ui.setDraft('/' + pcm.dataset.pcmd + ' '); toast('inserted in the message box'); return; }
      if (agClick(t)) return;
      const pv = t.closest('[data-prov]'); if (pv) { const p = arr(G.providers).find(x => x.id === pv.dataset.prov); if (!p) return; if (keyInfo(p).btn === 'in') signIn(p); else signOut(p); return; }
      const cl = t.closest('[data-cli]'); if (cl) { if (cl.hasAttribute('data-cli-models')) { const c = modelsCli(ST.models); ui.runCli(['models'], c.flags, false, c.pos); } else ui.runCli(cl.dataset.cli.split(' ')); return; }
    });
    /** keep resources settings (the machine card of Defaults) in the user's file; the answer is the machine as a new session reads it */
    function saveMachine(body) {
      net.post('/api/machine', body).then(res => {
        if (!sc.alive) return;
        if (!res || !res.ok) { if (res && res.declined) { if (sc.alive) paint(true); return; } toast('not saved: ' + ((res && res.message) || 'the server refused it'), 'err'); paint(true); return; }
        const d = res.data || {}; if (d.view && SL.data) { SL.data.map.machine(d.view); }
        toast(d.over ? String(d.over) : 'saved for new sessions in ' + ((d.view && d.view.file) || '~/.sleipnir/config.json'), d.over ? 'warm' : 'ok'); paint(true);
      });
    }
    /** One card's saves go one at a time: a change made while a save is on its way waits (merged with any made after it) and is sent over
     *  the settings that save leaves, so that a later save never sends an earlier change's old value back. send returns a promise. */
    /* the queues are the page's (saveQueues), not this view's: a change queued while a save is in flight is still sent after the person
       leaves Settings, and one made in Settings opened again waits for it; each save is sent by the newest view's send, which repaints
       only a live view */
    function queuedSave(key, change, send) {
      const q = saveQueues[key] || (saveQueues[key] = { busy: false, next: null, send: null });
      q.next = Object.assign(q.next || {}, change); q.send = send;
      if (q.busy) return;
      const run = () => { const c = q.next; q.next = null; q.busy = !!c; if (c) Promise.resolve(q.send(c)).then(run, run); };
      run();
    }
    /** keep frontier help in the user's file: the saved settings with change over them (POST /api/frontier writes every key) */
    function saveFrontier(change) { queuedSave('frontier', change, postFrontier); }
    function postFrontier(change) {
      const F = D.frontier; if (!F) return null;
      const body = Object.assign({}, F.saved || {}, change);
      return net.post('/api/frontier', body).then(res => {
        if (!res || !res.ok) { if (res && res.declined) { if (sc.alive) paint(true); return; } toast('not saved: ' + ((res && res.message) || 'the server refused it'), 'err'); if (sc.alive) paint(true); return; }
        const d = res.data || {}; if (d.view && SL.data) SL.data.map.frontier(d.view);
        toast((body.enabled ? 'frontier help on' : 'frontier help off') + ' for new sessions, saved in ' + ((d.view && d.view.file) || '~/.sleipnir/config.json'), 'ok'); if (sc.alive) paint(true);
      });
    }
    /** keep the image-retention knobs in the user's file: change over them (POST .../image-settings writes only the fields it is given). */
    function saveImages(change) { queuedSave('images', change, postImages); }
    function postImages(change) {
      const S = SL.sessions && SL.sessions.active, sid = S && S.id; if (!sid) return null;
      return net.post('/api/sessions/' + encodeURIComponent(sid) + '/image-settings', change).then(res => {
        if (!res || !res.ok) {
          /* the refusal is reported wherever the person is now: the edit did not happen, and silence would hide it. The controls
             of the other session are not touched. A confirmation the person declined is no refusal: nothing is said. */
          if (!res || !res.declined) toast('not saved: ' + ((res && res.message) || 'the server refused it'), 'err');
          const cur = SL.sessions && SL.sessions.active;
          if (cur && cur.id === sid) {
            /* the refused edit is not the stored one: put the controls back to what is stored, or a cleared switch stays cleared
               while the card says it is on. A newer queued edit answers for itself when it runs. */
            const fx = document.getElementById('imgAttached'), fd = document.getElementById('imgDescribe');
            if (D.images) { if (fx) fx.value = String(D.images.attached); if (fd) fd.checked = !!D.images.describe; }
            if (sc.alive) paint(true);
          }
          if (SL.data) SL.data.load('models', { force: true });
          return;
        }
        /* the answer belongs to the tab it was asked for: if the person moved to another tab while it was in flight, the values
           of this one must not land on the other's card */
        const cur = SL.sessions && SL.sessions.active;
        if (!cur || cur.id !== sid) { if (SL.data) SL.data.load('models', { force: true }); return null; }
        const d = res.data || {}; D.images = Object.assign({}, D.images, { attached: d.attached, describe: d.describe, applied: d.applied });
        toast((d.attached < 0 ? 'no image stays as a picture' : d.attached === 0 ? 'the newest image stays as a picture' : d.attached + ' images stay as pictures') + ', saved in ' + (d.file || D.saveFile || '~/.sleipnir/config.json') + (d.applied ? '. ' + d.applied : ''), d.over || d.note ? 'warm' : 'ok');
        if (d.over) toast(String(d.over), 'warm');
        if (d.note) toast(String(d.note), 'warm');
        if (SL.data) SL.data.load('models', { force: true });
        if (sc.alive) paint(true);
      });
    }
    sc.listen(page, 'change', e => {
      if (e.target.id === 'imgAttached') { const n = Number(e.target.value); if (!isFinite(n) || n < -1 || n > 20) { toast('between -1 (none) and 20', 'warm'); return; } saveImages({ attached: Math.round(n) }); return; }
      if (e.target.id === 'imgDescribe') { saveImages({ describe: !!e.target.checked }); return; }
      if (e.target.id === 'frEnabled') { saveFrontier({ enabled: !!e.target.checked }); return; }
      if (e.target.id === 'frCalls') { const n = Math.floor(Number(e.target.value || 0)); if (!isFinite(n) || n < 0) { toast('a whole number, or empty for 5', 'warm'); return; } saveFrontier({ maxCalls: n }); return; }
      /* "my own words": the words in the box become the guidance (no longer a preset's id), so the choice holds when the card is drawn again */
      if (e.target.id === 'frPreset') { if (e.target.value) saveFrontier({ guidance: e.target.value }); else { const ta = $('#frGuidance', page), w = ta ? ta.value.trim() : ''; if (w) saveFrontier({ guidance: w }); if (ta) ta.focus(); } return; }
      if (e.target.id === 'frGuidance') { const t = e.target.value.trim(), p = (D.frontier.presets || []).find(x => x.text === t); saveFrontier({ guidance: p ? p.id : t }); return; }
      if (e.target.dataset && e.target.dataset.fragent) { const ids = $$('[data-fragent]', page).filter(x => x.checked).map(x => x.dataset.fragent); saveFrontier({ agents: ids }); return; }
      const mc = { mcCpus: 'cpus', mcSlots: 'heavySlots', mcReserve: 'memoryReserveMB' }[e.target.id];
      if (mc) { const n = Math.floor(Number(e.target.value || 0)); if (!isFinite(n) || n < 0) { toast('a whole number, or empty for automatic', 'warm'); return; } saveMachine({ [mc]: n }); return; }
      if (e.target.id === 'mcUnlimited') { saveMachine({ unlimited: !!e.target.checked }); return; }
      if (e.target.id === 'defModel') { const ref = e.target.value; if (!ref) return; ST.defModel = ref; acted(SL.act.saveDefaultModel(ref, 'default'), d => { ST.defModel = null; if (SL.live && SL.live.defaults && SL.live.defaults()) SL.live.defaults().model = ref; toast(d && d.over ? String(d.over) : ref + ' is the default model of new sessions, saved in ' + ((d && d.file) || D.saveFile || '~/.sleipnir/config.json'), d && d.over ? 'warm' : 'ok'); paint(true); }).then(x => { if (!x || !x.ok) { ST.defModel = null; paint(true); } }); return; }
      const t = e.target, S = SL.sessions.active, A = SL.act;
      if (t.dataset.sel) { ST.models[t.dataset.sel] = t.value; paint(true); } else if (t.dataset.role) { stageModel(S, t.dataset.role, t.value); applyModels(S); }
      else if (t.dataset.look === 'theme') { A.setTheme(t.value); paint(true); }
      else if (t.dataset.flag) { acted(A.setFlag(t.dataset.flag, t.checked), () => applyNow(SL.sessions.active, t.dataset.flag + ' ' + (t.checked ? 'on' : 'off'))); } else if (t.id === 'tryTool') ST.perm.tool = t.value;
      else if (agEdit(t, true)) { /* a switch or a kind of work of the Agents page */ }
      else if (t.id === 'notifySec') { A.setNotify(SL.settings.notify, t.value); t.value = SL.settings.notifyAfter; paint(true); }
    });
    sc.listen(page, 'input', e => {
      const t = e.target;
      if (t.id === 'mq') { ST.models.q = t.value; paintKeep(t); } else if (t.id === 'cq') { ST.cfg.q = t.value; paintKeep(t); } else if (t.id === 'cfIn') { $('#cfGo', page).disabled = t.value.trim() !== ST.perm.danger; } else if (t.id === 'tryArg') ST.perm.arg = t.value; else agEdit(t, false);
    });
    function paintKeep(inp) { const pos = inp.selectionStart, id = inp.id; paint(true); const n = $('#' + id, page); if (n) { n.focus(); try { n.setSelectionRange(pos, pos); } catch (e) { /* no caret in this type */ } } }
    sc.listen(page, 'keydown', e => { const t = e.target; SL.time.noteKey(); if (e.key === 'Enter') { if (t.id === 'bIn') { e.preventDefault(); doIt('budget', SL.sessions.active); } else if (t.id === 'ruleIn') { e.preventDefault(); doIt('rule-add', SL.sessions.active); } else if (t.id === 'tryArg') { e.preventDefault(); doIt('try', SL.sessions.active); } else if (t.id === 'cfIn' && !$('#cfGo', page).disabled) { e.preventDefault(); $('#cfGo', page).click(); } } });
    sc.listen(page, 'click', e => { if (e.target.id === 'cfGo') { const m = ST.perm.danger; ST.perm.danger = null; acted(SL.act.setMode(m, { confirm: m }), () => toast('mode: ' + m, 'err')); paint(true); } });

    /** apply the model changes chosen for S in one request: the session starts again once, or a model is switched in place */
    function applyModels(S) {
      const p = pendingModels(S, drafts[S.id]); if (!p.length) { delete drafts[S.id]; toast('no change to apply', 'warm'); paint(true); return; }
      const roles = {}; p.forEach(([r, m]) => { roles[r] = m; }); const n = p.length;
      acted(SL.act.setModels(roles), d => {
        const d0 = drafts[S.id] || {}; p.forEach(([r, m]) => { if (d0[r] === m) delete d0[r]; });
        toast(d && d.restarted ? 'the session starts again once with ' + n + ' change' + (n === 1 ? '' : 's') + ', and goes on with its work' : n === 1 ? roleName(p[0][0]) + ' runs on ' + p[0][1] : n + ' models changed', 'ok'); paint(true);
      });
    }
    /** A setting of S was saved for its start (PATCH launch): S starts again now with it, keeps its conversation and goes on with what it
     *  was doing (a turn or a goal carries over), so a change of the session's settings applies at once, never "at the next start". */
    /** The words a change of How it runs is named by in the toast. */
    const LAUNCH_WORDS = { compactAt: 'compact at', noMemory: 'global memory', sandbox: 'sandbox', sandboxNetwork: 'sandbox network', frontier: 'frontier help', frontierAccess: 'what frontier help sees', frontierCalls: 'frontier questions' };
    /** The fields of How it runs that differ from what S runs with (wire.LaunchPatch), or why the form cannot be applied. */
    function launchPatch(S) {
      const m = S.meta || {}, fr = m.frontier || {}, p = {}, v = id => $('#' + id, page), n = id => { const x = String(v(id).value).trim(); return x === '' ? 0 : Number(x); };
      const ca = n('lnCompact'); if (!Number.isInteger(ca) || (ca !== 0 && (ca < 10 || ca > 90))) return 'compact at: a whole number from 10 to 90, or empty';
      if (ca !== (m.compactAt || 0)) p.compactAt = ca;
      if (v('lnMemory').checked === !!m.noMemory) p.noMemory = !v('lnMemory').checked;
      const sb = v('lnSandbox').value.trim(); if (sb && !/^(docker|none|off)(=\S+)?$/.test(sb)) return 'sandbox: empty, docker or docker=IMAGE';
      if (sb !== (m.sandbox || '')) p.sandbox = sb;
      if (v('lnNet').checked !== !!m.sandboxNetwork) p.sandboxNetwork = v('lnNet').checked;
      if (!v('lnFrontier').disabled && v('lnFrontier').checked !== !!fr.enabled) p.frontier = v('lnFrontier').checked;
      const acc = v('lnFrAccess').value || 'question'; if (acc !== (fr.access || 'question')) p.frontierAccess = acc;
      const fc = n('lnFrCalls'); if (!Number.isInteger(fc) || fc < 0) return 'questions: a whole number, or empty';
      if (fc && fc !== (fr.maxCalls || 0)) p.frontierCalls = fc;
      return p;
    }
    function applyNow(S, what) {
      if (!S || S.placeholder || S.recorded) { paint(true); return; }
      acted(SL.act.restart([], S.id), () => toast(what + ': applied; the session starts again with its conversation and goes on', 'ok')).then(() => paint(true));
    }
    /* ---------------- the Agents page: the form edits ST.ag.form in place; a change of shape draws the page again ---------------- */
    /** the save bar says what the form holds now, without drawing the page again (a field keeps its caret) */
    function agBar() {
      const A = ST.ag, dirty = JSON.stringify(agentPolicy(A.form)) !== A.base, sv = $('#agentsSave', page), rv = page.querySelector('[data-do="agents-revert"]'), tx = page.querySelector('.agbar > span:first-child');
      if (sv) sv.disabled = !dirty || A.busy; if (rv) rv.disabled = !dirty;
      if (tx && !A.msg) { tx.className = dirty ? 'warm' : 'dim'; tx.textContent = dirty ? 'Unsaved changes' : 'Saved'; }
    }
    /** an edit of the Agents form (t: the field, the switch or the checkbox); changed: a change event. Returns true when it was one. */
    function agEdit(t, changed) {
      const A = ST.ag, f = A.form; if (!t.closest || !t.closest('[data-slot^="settings.agents"]')) return false;
      A.msg = '';
      if (t.dataset.agf === 'off') { f.off = !t.checked; paint(true); return true; }
      if (t.dataset.agf) { f[t.dataset.agf] = t.value.trim(); agBar(); return true; }
      if (t.dataset.agm || t.dataset.agk) { ui.dialogs.agentRowsEdit(f.models, t); agBar(); return true; }
      const xr = t.closest('.agx-row'); if (xr) { const x = f.external[+xr.dataset.agx]; if (!x) return true;
        if (t.dataset.agxf) x[t.dataset.agxf] = t.value; else if (t.dataset.agxk) { const k = t.dataset.agxk; x.work = x.work.filter(w => w !== k); if (t.checked) x.work.push(k); }
        if (changed && t.dataset.agxf === 'command') paint(true); else agBar(); return true; }
      return false;
    }
    /** The agents of the public ACP registry, by how each would start on this machine; one that can start is added to the form as an
     *  external agent (acp:ID), with the command the registry names. Nothing is installed or started here. */
    function pickExternal() {
      const GROUPS = [['installed', 'Installed', 'the program is on PATH'], ['fetch', 'Run through npx or uvx', 'the package is fetched the first time it starts'], ['no', 'Need installing', 'put the program on PATH, then look again']];
      ui.modal({ title: 'External agents', kicker: '', desc: '', wide: true, cls: 'regdlg', body: '<p class="cf-t">The agents of the public ACP registry. One you add is a model child agents may run on.</p><input type="search" class="inp" data-regq placeholder="Filter" aria-label="Filter the agents"><div class="reglist" aria-live="polite"><p class="stubnote">reading the registry…</p></div>',
        async onMount(b, dsc) {
          let all = []; const list = $('.reglist', b), q = $('[data-regq]', b), f = ST.ag.form, has = id => f.external.some(x => x.name.trim().toLowerCase() === id);
          const item = a => '<li class="regit"><div><b>' + esc(a.name || a.id) + '</b> <span class="mono dim">acp:' + esc(a.id) + '</span><small>' + esc(a.description || '') + '</small><small class="' + (a.how === 'no' ? 'warm' : 'mono') + '">' + esc(a.how === 'no' ? a.why : a.command) + '</small></div>' +
            (a.how === 'no' ? '' : has(a.id) ? '<span class="tag ok">added</span>' : '<button type="button" class="btn sm" data-regadd="' + esc(a.id) + '" aria-label="Add ' + esc(a.name || a.id) + '">Add</button>') + '</li>';
          const draw = () => {
            const w = q.value.trim().toLowerCase(), shown = all.filter(a => !w || (a.id + ' ' + a.name + ' ' + a.description).toLowerCase().includes(w));
            list.innerHTML = GROUPS.map(([g, l, d]) => { const xs = shown.filter(a => (a.how === 'npx' || a.how === 'uvx' ? 'fetch' : a.how) === g); return xs.length ? '<h3 class="lab">' + l + ' <span class="dim">' + xs.length + ' · ' + d + '</span></h3><ul>' + xs.map(item).join('') + '</ul>' : ''; }).join('') || '<p class="stubnote">No agent matches.</p>';
          };
          dsc.listen(q, 'input', draw);
          dsc.listen(list, 'click', e => { const a = e.target.closest('[data-regadd]'); if (!a) return; f.external.push({ name: a.dataset.regadd, command: '', args: '', work: [], maxConcurrent: 0 }); ST.ag.msg = ''; draw(); paint(true); });
          const r = await net.get('/api/agents/registry', { timeout: 20000 }); if (!dsc.alive) return;
          if (!r.ok) { list.innerHTML = '<p class="stubnote warm">' + esc(r.message || 'the registry could not be read') + '</p>'; return; }
          all = arr(r.data && r.data.agents).map(a => ({ id: String(a.id || ''), name: String(a.name || ''), description: String(a.description || ''), how: String(a.how || 'no'), command: String(a.command || ''), why: String(a.why || '') })); draw(); q.focus();
        } });
    }
    /** a button of the Agents page; true when it was one */
    function agClick(t) {
      const A = ST.ag, f = A.form;
      if (t.closest('[data-agrm],[data-agmv]') && t.closest('#agRows')) { A.msg = ''; if (ui.dialogs.agentRowsEdit(f.models, t)) paint(true); return true; }
      const xr = t.closest('[data-agxrm]'); if (xr) { A.msg = ''; f.external.splice(+xr.closest('.agx-row').dataset.agx, 1); paint(true); return true; }
      return false;
    }
    /** keep the form as the agents section of the user's configuration: POST /api/agents (an external agent's new command asks first) */
    async function saveAgents() {
      const A = ST.ag, why = agentProblem(A.form); if (why) { A.msg = why; A.msgCls = 'err'; paint(true); return; }
      const policy = agentPolicy(A.form); A.busy = true; A.msg = ''; paint(true);
      const r = await net.post('/api/agents', { policy }); A.busy = false; if (!sc.alive) return;
      if (!r.ok) { A.msg = r.declined ? 'Not saved: the command of the external agent was not confirmed.' : 'Not saved: ' + (r.message || 'the server refused it'); A.msgCls = r.declined ? 'warm' : 'err'; paint(true); return; }
      const d = r.data || {}; if (D.agents && d.saved) D.agents.saved = d.saved;
      A.form = agentForm(d.saved || policy); A.base = JSON.stringify(agentPolicy(A.form)); A.msg = 'Saved in ' + (d.file || 'your configuration') + (d.over ? '. ' + d.over : '') + (d.note ? '. ' + d.note : ''); A.msgCls = d.over ? 'warm' : 'ok';
      toast('the delegation policy was saved: new sessions read it', 'ok'); if (SL.data) SL.data.load('agents', { force: true }); paint(true);
    }
    /** fetch the catalogue again: all = include models that do not chat, refresh = ask every provider (network); the answer is this page's list */
    async function loadModels(o) {
      const st = ST.models; if (!o.all && !o.refresh) { st.view = null; paint(true); return; }
      st.busy = true; paint(true);
      const q = []; if (o.refresh) q.push('refresh=1'); if (o.all) q.push('all=1');
      const r = await net.get('/api/models?' + q.join('&')); st.busy = false;
      if (!sc.alive) return;
      if (r.ok && r.data) { if (o.refresh) { if (SL.data) await SL.data.load('models', { force: true }); toast('the catalogue was fetched again: ' + arr(r.data.models).length + ' models', 'ok'); } st.view = o.all ? r.data : null; }
      else { net.fail(r, 'the catalogue could not be fetched'); if (o.all) st.all = false; }
      paint(true);
    }
    async function doIt(k, S) {
      const A = SL.act;
      if (k === 'budget' || k === 'budget-off') { const v = k === 'budget-off' ? 'off' : $('#bIn', page).value.trim(), r = A.setBudget(v); if (r && r.ok === false) toast(r.why, 'err'); else acted(r, () => toast(v === 'off' ? 'budget: off' : 'budget: ' + fmtUsd(parseFloat(v), 2), 'ok')); paint(true); }
      else if (k === 'danger-no') { ST.perm.danger = null; paint(true); }
      else if (k === 'rule-add') { const eff = $('#ruleEff', page).value, text = $('#ruleIn', page).value, r = A[eff + 'Rule'](text); if (r && r.ok === false) toast(r.why, 'warm'); else acted(r, () => { toast(eff + ' this session: ' + text.trim() + ' (listed with the origin “this session”)', 'ok'); const i = $('#ruleIn', page); if (i) i.value = ''; }); paint(true); const i = $('#ruleIn', page); if (i) i.focus(); }
      else if (k === 'rule-tests') { const r = A.allowRule('tests'); acted(r, () => toast('allowed this session: tests (' + (r.added || (X.permissions ? X.permissions.testsPreset.rules.length : arr(D.testsPreset).length)) + ' rules)', 'ok')); paint(true); }
      else if (k === 'try') await checkPerm(S);
      else if (k === 'models-apply') applyModels(S);
      else if (k === 'models-discard') { delete drafts[S.id]; paint(true); }
      else if (k === 'agents-save') saveAgents();
      else if (k === 'agents-revert') { ST.ag.form = agentForm(D.agents && D.agents.saved); ST.ag.base = JSON.stringify(agentPolicy(ST.ag.form)); ST.ag.msg = ''; paint(true); }
      else if (k === 'ag-add') { ST.ag.form.models.push({ model: '', work: [], maxConcurrent: 0 }); ST.ag.msg = ''; paint(true); const ins = $$('#agRows .agm-model', page); if (ins.length) ins[ins.length - 1].focus(); }
      else if (k === 'agx-add') { ST.ag.form.external.push({ name: '', command: '', args: '', work: [], maxConcurrent: 0 }); ST.ag.msg = ''; paint(true); const ins = $$('.agx-row [data-agxf="name"]', page); if (ins.length) ins[ins.length - 1].focus(); }
      else if (k === 'agx-reg') pickExternal();
      else if (k === 'launch-agents') { const pol = Object.assign({}, S.meta.agents || {}, { off: !$('#lnOn', page).checked, review: $('#lnReview', page).value || 'cross-family' });
        AG_CAPS.forEach(([c]) => { const v = capOf($('#ln-' + c, page).value); if (v) pol[c] = v; else delete pol[c]; }); if (!pol.off) delete pol.off; if (pol.review === 'cross-family') delete pol.review; pol.models = arr(pol.models);
        acted(A.setAgents(pol), () => applyNow(S, 'child agents')); }
      else if (k === 'launch-run') { const p = launchPatch(S); if (typeof p === 'string') { toast(p, 'warm'); return; } const ks = Object.keys(p); if (!ks.length) { toast('no change to apply', 'warm'); return; }
        acted(A.setLaunch(p), () => applyNow(S, ks.map(x => LAUNCH_WORDS[x]).join(', '))); }
      else if (k === 'agents-stage') { const why = agentProblem(ST.ag.form); if (why) { toast(why, 'err'); return; } acted(A.setAgents(agentPolicy(ST.ag.form)), () => applyNow(S, 'the delegation policy')); }
      else if (k === 'refresh-models') loadModels({ all: ST.models.all, refresh: true });
      else if (k === 'forget-all') forgetAll();
    }
    /** "Would it ask?": the server's own classifier answers (it never prompts); the line keeps its previous text until the answer arrives */
    async function checkPerm(S) {
      ST.perm.tool = $('#tryTool', page).value; ST.perm.arg = $('#tryArg', page).value.trim();
      if (!ST.perm.arg) { ST.perm.res = null; paint(true); return; }
      const my = ++ST.perm.seq; ST.perm.busy = true; paint(true);
      const r = await net.post(net.tab(S, '/permissions/check'), { tool: ST.perm.tool, arg: ST.perm.arg });
      if (my !== ST.perm.seq || !sc.alive) return; ST.perm.busy = false;
      if (r.ok && r.data) ST.perm.res = { d: String(r.data.d), why: String(r.data.why), cls: ['ok', 'warm', 'err'].includes(r.data.cls) ? r.data.cls : 'warm' }; else net.fail(r, 'the check could not be made');
      paint(true);
    }
    /** Forget every directory (trust forget --all) after one confirmation that lists them */
    function forgetAll() {
      const dirs = arr(G.trustDirs).filter(d => /^(trusted|changed|gone)/.test(d.state)); if (!dirs.length) return;
      ui.confirm(Object.assign({}, forgetSpec(dirs), { run: async () => { const r = await net.post('/api/trust', { all: true, on: false }); if (!r.ok) { net.fail(r, 'the directories were not forgotten'); return; } if (SL.data) { SL.data.load('trust', { force: true }); SL.data.load('projects', { force: true }); } const n = r.data && r.data.forgot != null ? r.data.forgot : dirs.length; toast('forgot ' + n + ' director' + (n === 1 ? 'y' : 'ies'), 'warm'); } }));
    }
    function signOut(p) { acted(SL.act.setProvider(p.id, { key: 'none' }), () => toast('signed out of ' + p.name, 'ok')); }
    /** Sign in. A provider that takes a key: the key is typed here, sent once (with a confirmation) and kept in auth.json as `sleipnir
     *  login` keeps it; the server tries it first and keeps it only when the provider accepts it; it is never shown again. The ChatGPT
     *  plan signs in in a browser window that the terminal opens: the page shows the command and, when it was run, asks again. */
    function signIn(p) {
      if (!p.env) return signInTerminal(p);
      ui.modal({ title: 'Add a key for ' + p.name, kicker: 'provider key', desc: 'kept in ~/.sleipnir/auth.json, never shown again', color: 'var(--ok)', focus: '#pkIn',
        body: '<form class="pkf" autocomplete="off"><div class="field"><label for="pkIn">' + esc(p.name) + ' API key <span class="dim mono">(' + esc(p.env) + ')</span></label><input id="pkIn" type="password" autocomplete="off" spellcheck="false" aria-label="' + esc(p.name) + ' API key"></div>' +
          '<p class="stubnote">The key goes to this machine\'s Sleipnir once and is kept in <span class="mono">~/.sleipnir/auth.json</span> (mode 0600), as <span class="mono">sleipnir login ' + esc(p.id) + '</span> keeps it. ' + esc(p.name) + ' is asked first whether it takes the key; a key it refuses is not kept. A variable ' + esc(p.env) + ' set in the environment still wins.</p>' +
          '<div class="row2"><button class="btn pri" type="submit" data-pk-save>Save the key</button><button class="btn" type="button" data-close>Cancel</button></div><p class="pk-out" aria-live="polite"></p></form>',
        onMount(b, scm, close) {
          const f = $('form', b), inp = $('#pkIn', b), out = $('.pk-out', b), btn = $('[data-pk-save]', b);
          scm.listen(f, 'submit', async e => {
            e.preventDefault(); const key = inp.value.trim(); if (!key) { inp.focus(); return; }
            if (/\s/.test(key)) { out.textContent = 'a key is one word, as the provider shows it'; out.className = 'pk-out err'; return; }
            btn.disabled = true; out.textContent = 'asking ' + p.name + ' whether it takes the key…'; out.className = 'pk-out dim';
            const r = await net.post('/api/providers/' + encodeURIComponent(p.id) + '/key', { provider: p.id, key, check: true }, { confirm: 'key:' + p.id, timeout: 60000 });
            btn.disabled = false;
            if (!r.ok) { out.textContent = r.message || 'the key was not saved'; out.className = 'pk-out err'; inp.select(); return; }
            inp.value = ''; close();
            if (SL.data) { SL.data.load('providers', { force: true }); SL.data.load('models', { force: true }); }
            toast(p.name + ' is connected: its models are in the list now', 'ok');
          });
        } });
    }
    /** The ChatGPT plan's sign-in, which the terminal does: the command, and a check when it was run */
    function signInTerminal(p) {
      ui.modal({ title: 'Sign in to ' + p.name, kicker: 'terminal flow', desc: 'the ChatGPT plan signs in in a browser window', color: 'var(--ok)', body: '<p class="stubnote">Run this in a terminal; it asks for the key and stores it in <span class="mono">~/.sleipnir/auth.json</span>, or opens the ChatGPT sign-in and keeps it in <span class="mono">~/.sleipnir/chatgpt.json</span>, with mode 0600. This page then shows the provider as connected.</p><pre class="pre cli">sleipnir login ' + esc(p.id) + '</pre><div class="row2"><button class="btn" type="button" data-copy>Copy the command</button><button class="btn pri" type="button" data-done>I ran it: check again</button><button class="btn" type="button" data-close>Cancel</button></div>',
        onMount(b, scm, close) {
          scm.listen($('[data-copy]', b), 'click', () => U.copy('sleipnir login ' + p.id).then(ok => toast(ok ? 'command copied' : 'copy is not available here', ok ? 'ok' : 'warm')));
          scm.listen($('[data-done]', b), 'click', () => { close(); acted(SL.act.setProvider(p.id, {}), () => { const now = arr(G.providers).find(x => x.id === p.id); if (now && keyInfo(now).btn !== 'in') toast(p.name + ' now shows as connected', 'ok'); else toast(p.name + ' still has no key: run the command in a terminal first', 'warm'); }); });
        } });
    }
    /** approve, revoke, test or reconnect a tool server: the server's one line for its row, and a toast for what changed; an approval or a
     *  revocation applies at once (applyNow: the open session starts again with its conversation) */
    async function mcpDo(a, n) {
      const r = SL.act.setMcp(n, { action: a }); if (r && r.ok === false) { toast(r.why || 'that cannot be done now', 'warm'); return; }
      ST.mcp.busy[n] = a; paint(true);
      const res = await (r.done || Promise.resolve(null)); delete ST.mcp.busy[n]; if (!sc.alive) return;
      if (res && res.ok && res.data && res.data.t) { ST.mcp.out[n] = { t: String(res.data.t), cls: ['ok', 'warm', 'err'].includes(res.data.cls) ? res.data.cls : 'warm' };
        if (a === 'approve' || a === 'revoke') applyNow(SL.sessions.active, (a === 'approve' ? 'approved ' : 'revoked ') + n); else if (a === 'reconnect') { if (ST.mcp.out[n].cls === 'err') toast(n + ': reconnect failed again', 'err'); else toast('reconnected ' + n + ' ✓', 'ok'); } }
      paint(true);
    }
    sc.update(() => paint(false)); sc.frame(() => { if (ST.page === 'budget' && SL.loop.frameNo % 20 === 0) { const S = SL.sessions.active; if (S) budTick(S); } });
    /* the policy arrived or changed: a form nobody touched follows it */
    sc.on('data', w => { if (w !== 'agents' || !D.agents) return; const A = ST.ag; if (A.seen !== D.agents && JSON.stringify(agentPolicy(A.form)) === A.base) { A.form = agentForm(D.agents.saved); A.base = JSON.stringify(agentPolicy(A.form)); } A.seen = D.agents; paint(ST.page === 'agents'); });
    sc.on('mcp-changed', () => paint(false)); sc.on('trust-changed', () => paint(false)); sc.on('plugins-changed', () => paint(false)); sc.on('models-changed', () => paint(false));
    loadFor(ST.page, { loud: true });
    paint(true); if (ST.focus && !one) reveal(ST.focus);
  }
  SL.views.register({ name: 'settings', title: 'Settings', mount });
})(SL);
