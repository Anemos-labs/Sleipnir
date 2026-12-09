/* 11-data-live.js: SL.D, SL.G and SL.data: the page's catalogues as live caches over the API.
 *
 * SL.D keeps the field names the views read; its values come from the server. Reads are synchronous: a cache that has not arrived yet
 * reads as its empty shape (an empty list, a zero), and when it arrives SL.G.ver is bumped and the loop re-renders through the views'
 * own update hooks. The tables that are the UI's own copy (the five modes, the keys list, the names and colours of the six prompt
 * layers) live here as constants; nothing here is invented data.
 *
 * SL.data.load(name, opts) fills one cache (names below); SL.data.forPage(page) loads what a Settings page or a Tools view reads. */
(function (SL) {
  'use strict';

  /* ---- the UI's own tables ---- */
  const MODES = [
    { id: 'default', desc: 'reads and read-only commands go through; everything else asks', danger: 0 },
    { id: 'accept-edits', desc: 'also edits inside the project, build and test commands, and reads of public websites; ask and deny rules still win', danger: 0 },
    { id: 'plan', desc: 'read-only: public websites are read; writes, the rest of the network and commands that are not provably read-only are refused', danger: 0 },
    { id: 'bypass', desc: 'no questions, except about the very dangerous (sudo, deleting the workspace, a forced push, disk tools, shutdown); deny rules still apply', danger: 1 },
    { id: 'yolo', desc: 'asks nothing at all, the very dangerous included; deny rules and guarded paths still refuse. For sandboxes only', danger: 2 },
  ];
  /** The six prompt layers G0..G5 as the page draws them (the hot tail is folded into G5). Token sizes come from the model. */
  const LAYERS = [
    { id: 'G0', name: 'constitution', note: 'the constitution and the universal tool list (every agent Sleipnir runs sends the same tools array, byte for byte)', col: 'var(--mgr)' },
    { id: 'G1', name: 'shared pin', note: 'the project map (recon) and the instruction files: AGENTS.md, the skills listing', col: 'var(--be)' },
    { id: 'G2', name: 'agent pin', note: 'the instructions every agent Sleipnir runs is given, the same bytes for each of them (a child agent\'s own assignment comes in its first turn; an external ACP agent runs in its own process, with its own prompt)', col: 'var(--fe)' },
    { id: 'G3', name: 'notes', note: "the agent's private notes, rewritten at a compaction", col: 'var(--ts)' },
    { id: 'G4', name: 'spine', note: 'the summary spine: what compactions folded away', col: 'var(--warm)' },
    { id: 'G5', name: 'thread', note: 'the conversation and tool results, verbatim, append-only between rebases', col: 'var(--rv)' },
  ];
  /** The keys the Help sheet and Settings › Keys list: the message box's own keys, ctrl+g and Esc. The first column holds keys and nothing
   *  else: `·` between alternatives, a space between keys that are pressed one after another, the key's name as people write it (Enter,
   *  Esc, ctrl+k, shift+Left); what a key does goes in the second column. help-keys.test.mjs fails when a key named here is one the page
   *  does nothing with (internal/parity/testdata/keys-web.json). */
  const SHORTCUTS = [
    ['Enter', 'send the message (while a turn runs, it waits for the turn to end)'],
    ['\\ at end of line · alt+enter · ctrl+j', 'a newline in the message'],
    ['Up / Down', 'in the message box: recall the lines sent before'],
    ['ctrl+r', 'in the message box: search the lines sent before'],
    ['/', 'in the message box: the commands of the session'],
    ['@', 'in the message box: complete a path from the project tree'],
    ['shift+tab', 'in the message box: step the permission mode default → accept-edits → plan (never bypass or yolo)'],
    ['ctrl+g', 'show or hide the Agents panel: the tree of the session\u2019s agents'],
    ['Esc', 'close a dialog, a menu or the side panel; leave a field'],
  ];
  const ZERO6 = [0, 0, 0, 0, 0, 0];

  /** The model the layer getters read: the active tab's view model, else its world model. */
  const curModel = () => { const S = SL.sessions && SL.sessions.active; return S ? (S.m || S.wm) : null; };
  const toks = (m, id) => { const A = m && m.ag[id]; return A && Array.isArray(A.layers) && A.layers.length === 6 ? A.layers : null; };

  const X = {
    permissions: null, trust: null, mcp: null, skills: [], skillsBudget: null, commands: [], hooks: null, providers: [], providerNote: '',
    config: null, schedule: null, projects: [], doctor: { endpoints: [] }, update: null,
    /** The next run time of a cron expression from the memo of GET /api/schedule/next; undefined while unknown (the request starts). */
    cronNext(expr) {
      const k = String(expr || '').trim(); if (!k) return undefined;
      if (Object.prototype.hasOwnProperty.call(cron, k)) return cron[k];
      cron[k] = undefined; SL.api.get('/api/schedule/next?cron=' + encodeURIComponent(k)).then(r => { cron[k] = r.ok ? r.data : { ok: false, error: r.message }; bump('cron'); });
      return undefined;
    },
  };
  const cron = {};

  const D = {
    live: true,
    models: [], roleModels: {}, efforts: [], serviceRoles: [], serviceOrder: [], agents: null,
    modes: MODES, shortcuts: SHORTCUTS,
    rules: [], testsPreset: [],
    skills: [],
    prices: { main: { in: 0, cached: 0, out: 0 }, child: { in: 0, cached: 0, out: 0 }, sample: false },
    spec: { commands: [], chatSlash: [], exitCodes: [] },
    /** The slash commands of the active tab (GET .../slash), else the spec's built-ins. */
    get slash() { const S = SL.sessions && SL.sessions.active; const own = S && slashOf[S.id]; return own || D.spec.chatSlash || []; },
    /** The six layers with the active tab's main agent's latest token sizes (G0..G2 are shared by every agent Sleipnir runs; an external ACP agent has its own prompt). */
    get layers() { const t = toks(curModel(), 'main') || ZERO6; return LAYERS.map((l, i) => ({ id: l.id, name: l.name, tok: t[i], note: l.note, col: l.col })); },
    /** G5 by agent: {id: tokens}. */
    get g5() { const m = curModel(), out = {}; if (m) m.order.forEach(id => { const t = toks(m, id); if (t) out[id] = t[5]; }); return out; },
    extra: X,
    /* fields a reader may still look up: always empty here, because the live caches (SL.G, SL.data) hold this data */
    recorded: [], schedule: [], outputs: {}, mcp: [], providers: [], config: [], trustFiles: [],
  };
  /** The token sizes of an agent's latest prompt by layer, else six zeros. */
  D.layerToks = id => (toks(curModel(), id) || ZERO6).slice();
  D.model = ref => D.models.find(m => m.ref === ref) || null;
  D.output = () => null;
  D.ctx = () => ({});
  D.packSync = () => {};
  D.LAYERS = LAYERS;
  const slashOf = {};

  /** State shared by every session. */
  const G = SL.G = {
    ver: 0, mcp: [], favs: new Set(), trust: [], trustDirs: [], providers: [], schedule: [], roleModels: {}, history: [], runs: [],
    sched: { jobs: [], daemon: {}, logs: [], n: 0 },
  };

  const bump = what => { G.ver++; if (SL.loop) SL.loop.dirty = true; if (SL.bus) SL.bus.emit('data', what); };
  const day = d => { const m = /^\d{4}-(\d\d)-(\d\d)/.exec(d || ''); return m ? ['Jan', 'Feb', 'Mar', 'Apr', 'May', 'Jun', 'Jul', 'Aug', 'Sep', 'Oct', 'Nov', 'Dec'][+m[1] - 1] + ' ' + (+m[2]) : (d || ''); };
  const tabPath = id => '/api/sessions/' + encodeURIComponent(String(id));
  const activeId = () => { const S = SL.sessions && SL.sessions.active; return S && !S.placeholder && !S.recorded ? S.id : null; };

  /* ---- mappers from the server's views to the shapes the views read ---- */
  const map = {
    models(v) {
      D.models = (v.models || []).map(r => ({ ref: r.ref, provider: r.provider, ctx: r.ctx || 0, in: r.in == null ? null : r.in, out: r.out == null ? null : r.out, cached: r.cached == null ? null : r.cached, tools: !!r.tools, reasoning: !!r.reasoning, fav: !!r.fav, plan: !!r.plan, sample: false }));
      G.favs = new Set(v.favs || D.models.filter(m => m.fav).map(m => m.ref));
      D.models.forEach(m => { m.fav = G.favs.has(m.ref); });
      /* the service roles (compactor, judge, fallback, embedder, reranker, vision): models that serve the session rather than an agent */
      D.serviceRoles = (Array.isArray(v.roles) ? v.roles : []).filter(x => x && typeof x.name === 'string').map(x => ({ name: x.name, desc: String(x.desc || '') }));
      D.serviceOrder = Array.isArray(v.roleOrder) && v.roleOrder.length ? v.roleOrder.filter(x => typeof x === 'string') : D.serviceRoles.map(x => x.name);
      D.roleModels = Object.assign({}, v.roleModels || {}); G.roleModels = Object.assign({}, D.roleModels); D.embedders = (v.embedders || []).slice(); D.rerankers = (v.rerankers || []).slice(); D.vision = (v.vision || []).slice();
      D.efforts = (v.efforts || []).slice(); D.modelErrors = (v.errors || []).slice(); D.suggested = typeof v.suggested === 'string' ? v.suggested : ''; D.modelsNote = v.configNote || ''; D.saved = v.saved && typeof v.saved === 'object' ? Object.assign({}, v.saved) : {}; D.saveFile = v.saveFile || ''; D.memorySemantic = typeof v.memorySemantic === 'string' && v.memorySemantic ? v.memorySemantic : 'roles'; D.images = v.images && typeof v.images === 'object' ? Object.assign({ attached: 0, describe: true }, v.images) : { attached: 0, describe: true };
      SL.bus.emit('models-changed');
    },
    providers(v) {
      X.providers = (v.providers || []).slice(); X.providerNote = v.providerNote || '';
      G.providers = X.providers.map(p => Object.assign({}, p)); D.providers = G.providers;
    },
    projects(v) { X.projects = (v.projects || []).map(p => Object.assign({ root: p.dir }, p)); },
    recorded(v) {
      const reg = SL.sessions && SL.sessions.reg; if (!reg) return;
      reg.recorded = (v.recorded || []).map(r => Object.assign({}, r, { first: r.first || '', agents: r.agents || 0, mb: r.mb || 0 })).sort((a, b) => a.ageS - b.ageS);
      reg.recordedMb = typeof v.mb === 'number' ? v.mb : null;
      D.recorded = reg.recorded;
      SL.bus.emit('recorded-changed');
    },
    cli(v) { D.spec = { generatedFrom: v.generatedFrom || '', generator: v.generator || '', commands: v.commands || [], chatSlash: v.chatSlash || [], exitCodes: v.exitCodes || [] }; },
    permissions(v) {
      X.permissions = v; const r = v.rules || {};
      D.rules = [].concat(r.deny || [], r.ask || [], r.allow || []).map(x => Object.assign({ fixed: true }, x));
      D.testsPreset = (v.testsPreset && v.testsPreset.rules) || [];
    },
    trust(v) {
      X.trust = v;
      G.trust = (v.files || []).map(f => ({ file: f.path, hash: String(f.hash || '').slice(0, 8), state: 'trusted', kind: f.kind, bytes: f.bytes }));
      D.trustFiles = G.trust.map(t => [t.file, t.hash]);
      G.trustDirs = (v.ledger || []).map(l => ({ dir: l.dir, files: l.files, saved: l.saved, now: l.now, state: l.state === 'trusted' ? 'trusted (' + day(l.saved) + ')' : /^changed/.test(l.state) ? 'changed since your yes: ' + (l.now || l.state.replace(/^changed:\s*/, '')) : /^gone/.test(l.state) ? 'gone: ' + (l.now || 'directory is gone') : l.state }));
      SL.bus.emit('trust-changed');
    },
    mcp(v) {
      X.mcp = v;
      G.mcp = (v.servers || []).map(s => ({ name: s.name, origin: s.origin || s.from || '', transport: s.transport, state: s.state, tools: s.tools || [], raw: s }));
      D.mcp = G.mcp; SL.bus.emit('mcp-changed');
    },
    skills(v) {
      X.skills = (v.skills || []).slice(); X.skillsBudget = v.skillsBudget || null; X.commands = (v.commands || []).slice(); X.hooks = v.hooks || null;
      D.skills = X.skills.map(s => ({ name: s.name, desc: s.summary, from: s.source + (s.youOnly ? ' (you only)' : '') }));
    },
    config(v) { X.config = v; D.config = (v.effective || []).map(r => [r.key, typeof r.value === 'string' ? r.value : JSON.stringify(r.value), r.layer + (r.file && r.file !== 'built-in' ? ' · ' + r.file : '')]); },
    schedule(v) {
      X.schedule = v; G.sched = { jobs: (v.jobs || []).slice(), daemon: v.daemon || {}, logs: (v.logs || []).slice(), n: (v.jobs || []).length };
      G.schedule = G.sched.jobs; D.schedule = G.sched.jobs;
    },
    doctor(v) { X.doctor = { endpoints: (v.endpoints || []).slice() }; },
    runs(v) { G.runs = (v.runs || []).map(r => ({ id: r.id, cmd: r.cmd, exit: r.exit, ms: r.ms, path: r.path, flags: r.flags, running: !!r.running })); },
    update(v) { X.update = v; },
    /** The delegation policy (GET /api/agents: wire.AgentsView): saved, the running session's, the defaults, the kinds of work, sources. */
    /** The command reviewer as the user's file saves it (GET /api/review: wire.ReviewView). */
    review(v) { D.review = { saved: v.saved || { level: 'off' }, file: String(v.file || '') }; },
    /** Frontier help as the user's file saves it, the presets and the agents it knows (GET /api/frontier: wire.FrontierView). */
    frontier(v) { D.frontier = { saved: v.saved || { enabled: false }, presets: Array.isArray(v.presets) ? v.presets.slice() : [], agents: Array.isArray(v.agents) ? v.agents.slice() : [], file: String(v.file || '') }; },
    /** The machine and the resources settings (GET /api/machine: wire.MachineView). */
    machine(v) { D.machine = { facts: v.facts || {}, resources: v.resources || {}, sources: v.sources && typeof v.sources === 'object' ? Object.assign({}, v.sources) : {}, share: v.share || {}, context: String(v.context || ''), file: String(v.file || '') }; },
    agents(v) { D.agents = { saved: v.saved || { models: [] }, session: v.session || null, defaults: v.defaults || {}, kinds: Array.isArray(v.kinds) ? v.kinds.slice() : [], file: String(v.file || ''), sources: v.sources && typeof v.sources === 'object' ? Object.assign({}, v.sources) : {}, ignored: Array.isArray(v.ignored) ? v.ignored.slice() : [], note: String(v.note || '') }; },
  };

  /* ---- what each cache reads ---- */
  const ROUTES = {
    models: (tab) => '/api/models' + (tab ? '?tab=' + encodeURIComponent(tab) : ''), providers: () => '/api/providers', projects: () => '/api/projects', recorded: () => '/api/recorded', cli: () => '/api/cli',
    schedule: () => '/api/schedule', doctor: () => '/api/doctor/endpoints', runs: () => '/api/runs', update: () => '/api/update', machine: () => '/api/machine', frontier: () => '/api/frontier', review: () => '/api/review',
    agents: () => { const t = activeId(); return '/api/agents' + (t ? '?tab=' + encodeURIComponent(t) : ''); },
    permissions: id => tabPath(id) + '/permissions', trust: id => tabPath(id) + '/trust', mcp: id => tabPath(id) + '/mcp', skills: id => tabPath(id) + '/skills', config: id => tabPath(id) + '/config',
  };
  const PER_TAB = new Set(['permissions', 'trust', 'mcp', 'skills', 'config']);
  const inflight = {}, loaded = {};

  /**
   * Fill one cache from the server. name: models providers projects recorded cli schedule doctor runs update agents machine frontier review (global) or permissions
   * trust mcp skills config (per tab: opts.tab, else the active tab) or slash (per tab). Resolves true when the cache was filled.
   * A failure leaves the previous value and is reported with an err toast only when opts.loud is set.
   */
  function load(name, opts) {
    opts = opts || {};
    if (name === 'slash') return loadSlash(opts.tab || activeId(), opts);
    const route = ROUTES[name]; if (!route) return Promise.resolve(false);
    const tab = PER_TAB.has(name) ? (opts.tab || activeId()) : null;
    if (PER_TAB.has(name) && !tab) return Promise.resolve(false);
    const key = name + '|' + (tab || '');
    if (inflight[key] && !opts.force) return inflight[key];
    // the models view carries the selected tab's fields (its images, saved models and effort levels): ask for that tab's, and
    // drop the answer when the person moved to another tab while it was in flight
    const want = name === 'models' ? (opts.tab || activeId()) : null;
    const p = SL.api.get(route(name === 'models' ? want : tab)).then(r => {
      delete inflight[key];
      if (!r.ok) { if (opts.loud && r.status) SL.ui && SL.ui.toast && SL.ui.toast(r.message, 'err'); return false; }
      if (tab && tab !== activeId() && !opts.keep) return false;   // the person switched tabs meanwhile: the per-tab cache belongs to the active tab
      if (want && want !== activeId()) return false;               // the models view belongs to the tab it was asked for
      try { map[name](r.data || {}); } catch (e) { console.error('data ' + name, e); return false; }
      loaded[key] = Date.now(); bump(name); return true;
    });
    inflight[key] = p; return p;
  }
  function loadSlash(tab, opts) {
    if (!tab) return Promise.resolve(false);
    const key = 'slash|' + tab; if (inflight[key] && !(opts && opts.force)) return inflight[key];
    const p = SL.api.get(tabPath(tab) + '/slash').then(r => { delete inflight[key]; if (!r.ok) return false; slashOf[tab] = (r.data && r.data.slash) || []; bump('slash'); if (SL.palette && SL.palette.build) SL.palette.build(); return true; });
    inflight[key] = p; return p;
  }
  /** Forget what belongs to a tab that went away. */
  function forget(tab) { delete slashOf[tab]; }

  /** The caches a page reads (loaded when the page opens, then every 30 s while it is open). */
  const PAGES = {
    models: ['models'], roles: ['models'], agents: ['agents', 'models', 'frontier'], budget: [], permissions: ['permissions', 'review'], trust: ['trust', 'projects'], mcp: ['mcp'],
    skills: ['skills'], providers: ['providers'], config: ['config'], look: [], machine: ['machine'],
    settings: ['models', 'agents', 'providers', 'permissions', 'trust', 'mcp', 'skills', 'config'],
    tools: ['cli', 'schedule', 'doctor', 'runs'], runner: ['cli', 'runs'], doctor: ['doctor', 'models'], schedule: ['schedule', 'projects', 'models'], sessions: ['recorded'],
  };
  function forPage(page, opts) { return Promise.all((PAGES[page] || []).map(n => load(n, opts))); }
  /** Per-tab caches after the active tab changed (only those already loaded once, so that a page that was never opened costs nothing).
   *  It runs on every 'activated' event, whatever changed the tab (a click, a closed or dropped tab, a resume). With no live tab active
   *  (a recorded session, the placeholder) the per-tab caches read as their empty shapes rather than the previous tab's. */
  function onSwitch() {
    if (!SL.api) return;
    const tab = activeId();
    if (!tab) {
      PER_TAB.forEach(n => { if (Object.keys(loaded).some(k => k.indexOf(n + '|') === 0)) { try { map[n]({}); bump(n); } catch (e) { console.error('data ' + n, e); } } });
      return;
    }
    loadSlash(tab);
    PER_TAB.forEach(n => { if (Object.keys(loaded).some(k => k.indexOf(n + '|') === 0)) load(n, { tab }); });
    if (Object.keys(loaded).some(k => k.indexOf('models|') === 0)) load('models', { force: true });   // the tab's images, saved models and effort levels are its own
  }

  if (SL.bus) SL.bus.on('activated', onSwitch);

  SL.D = D;
  SL.data = { load, forPage, onSwitch, forget, PAGES, map, X, LAYERS, MODES, loaded };
})(SL);
