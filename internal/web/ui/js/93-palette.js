/* 93-palette.js: SL.palette, the command registry (slash commands, views, sessions, `sleipnir ...` commands), the palette dialog and the `/` menu's
 * source. Every slash command dispatches its real action on the active session; the long tail opens the runner. The `/` list is the
 * active tab's (the built-ins, then its custom commands, skills and MCP prompts); a line without a page handler goes to the server
 * (POST .../command), whose output is shown as a local card. `@` completes from the server's walk of the project. */
(function (SL) {
  'use strict';
  const U = SL.u, { $, $$, esc, mk, fmtUsd, fmtK } = U, D = SL.D, calc = SL.calc, ui = SL.ui = SL.ui || {};
  const S_ = () => SL.sessions.active;
  const local = (title, html) => { const S = S_(); if (S.replay) { ui.toast('go live first: a replay never changes the session', 'warm'); return; } S.add({ k: 'local', title, html }); S.touch(); };
  const rowsT = rows => '<table>' + rows.map(r => '<tr><td>' + r[0] + '</td><td>' + r[1] + '</td></tr>').join('') + '</table>';
  /** Run fn when an action's request succeeded. */
  const onOk = (r, fn) => { if (r && r.ok === false) { if (r.why) ui.toast(r.why, 'warm'); return; } if (r && r.done) r.done.then(x => { if (x && x.ok) fn(x.data || {}); }); else fn({}); };
  /** The build of the server, as /status says it (hello.server). */
  const srvBuild = () => { const v = SL.live && SL.live.hello && SL.live.hello.server; return v ? 'sleipnir ' + (v.build || v.version || '') : ''; };

  /* ---------- slash commands: name -> handler(arg) ---------- */
  const H = {
    '/loop': a => {
      const S = S_(), g = S.wm.goal, control = a.toLowerCase();
      if (control === 'status') return ui.sheets.goal();
      if (['stop', 'clear', 'pause', 'resume'].includes(control)) {
        if (!g.loop && (g.state === 'active' || g.state === 'paused')) { const why = 'Use /goal to control an ordinary goal.'; ui.toast(why, 'warm'); return { ok: false, why }; }
        return H['/goal'](control === 'stop' ? 'clear' : control);
      }
      if (!a && g.loop) return g.state === 'paused' ? SL.act.resumeGoal() : ui.sheets.goal();
      const current = g.state === 'active' || g.state === 'paused' ? S.meta.goalText || g.objective : '';
      if (!a && !current) return serverLine('/loop'); // only the host knows whether a task exists
      return H['/goal']('loop forever: ' + (a || current));
    },
    '/goal': a => { if (a && a !== 'status') { const w = a.split(/\s+/)[0]; if (w === 'pause') return SL.act.pauseGoal(); if (w === 'resume') return SL.act.resumeGoal(); if (w === 'clear') return SL.act.clearGoal(); const r = SL.act.setGoal(a); if (r && r.ok === false) { if (r.why && !r.fixture) ui.toast(r.why, 'warm'); return r; } if (r && r.done) r.done.then(x => { if (x && x.ok) ui.sheets.goal(a.trim()); }); else ui.sheets.goal(a.trim()); return r; } ui.sheets.goal(); },
    '/new': () => newChat(), '/clear': () => newChat(),
    '/resume': a => { if (a) { const r = SL.act.resumeSession(a); if (r && r.ok === false) ui.toast(r.why, 'warm'); } else ui.dialogs.resume(); },
    '/sessions': () => SL.views.show('sessions'),
    '/compact': a => { ui.compactDialog(); if (a) { const i = $('#cpIn'); if (i) i.value = a; } },
    '/rewind': a => { if (ui.rewind && /^\d+(\s|$)/.test(a || '')) ui.rewind.nth(parseInt(a, 10)); else if (a === 'undo') onOk(SL.act.undoRewind(), () => ui.toast('the last restore of files is undone', 'ok')); else if (a) ui.ws.restore(a); else ui.ws.setCp(null, 'checkpoints'); },
    '/diff': a => ui.ws.diff(a),
    '/exit': () => ui.closeSessionAsk(S_()),
    '/model': a => { const m = a && D.models.find(x => x.ref === a); if (m) onOk(SL.act.setModel(m.ref), d => ui.toast(d.restarted ? 'the session starts again on ' + m.ref : 'model: ' + m.ref + ' (the conversation carries over)', 'ok')); else ui.settingsPage('models'); },
    /* a level the server does not take is refused in its words (as the terminal's /effort refuses it), not answered by a page */
    '/effort': a => { if (a) onOk(SL.act.setEffort(a), d => ui.toast('effort: ' + (d.requested || a) + (d.applied && d.applied !== d.requested ? ' · this model: ' + d.applied : ''))); else ui.settingsPage('models'); },
    /* as the terminal's: the model named, or this session's when none is; one the catalogue does not list is said, not opened as a page */
    '/fav': a => { const want = a || S_().meta.model || '', m = want && D.models.find(x => x.ref === want); if (m) { SL.act.favModel(m.ref); ui.toast((SL.G.favs.has(m.ref) ? 'starred ' : 'unstarred ') + m.ref); } else if (a) ui.toast('/fav: ' + a + ' is not a model of the catalogue; Settings › Models lists them', 'warm'); else ui.settingsPage('models'); },
    '/login': () => ui.settingsPage('providers'),
    '/budget': a => { if (a) { const r = SL.act.setBudget(a); if (r && r.ok === false) ui.toast(r.why, 'err'); else onOk(r, () => ui.toast(a === 'off' ? 'budget: off' : 'budget: $' + parseFloat(a).toFixed(2), 'ok')); } else ui.settingsPage('budget'); },
    '/cost': () => { const S = S_(), c = calc.totals(S.wm); local('/cost', rowsT([['input, uncached', fmtK(c.un)], ['input, read from the cache', fmtK(c.read)], ['cache write', fmtK(c.wr)], ['output', fmtK(c.out)], ['cache hit ratio', c.pct + '%']].concat(c.plan ? [['cost', U.fmtSpend(c, 4) + U.planTag(c)], ['billed', fmtUsd(c.cost, 4) + ' of ' + (S.meta.budget ? fmtUsd(S.meta.budget, 2) : 'no budget')]] : [['cost', fmtUsd(c.cost, 4) + ' of ' + (S.meta.budget ? fmtUsd(S.meta.budget, 2) : 'no budget')]]).concat(SL.settings.cache === 'full' ? [['saved, est. at list price', fmtUsd(c.saved, 3)]] : []))); },
    '/stats': () => SL.views.show('cache'), '/context': () => ui.sheets.context(),
    '/status': () => { const S = S_(), c = calc.totals(S.wm); local('/status', rowsT([['model', esc(S.meta.model)], ['mode', esc(S.meta.mode)], ['session', esc(S.sid)]].concat(S.meta.sessionDir ? [['session directory', esc(S.meta.sessionDir)]] : []).concat([['budget', S.meta.budget ? fmtUsd(S.meta.budget, 2) : 'off'], ['cost', U.fmtSpend(c, 4) + U.planTag(c)], ['agents', S.roster.length > 1 ? 'the main agent + ' + (S.roster.length - 1) + ' child agent' + (S.roster.length === 2 ? '' : 's') + ' · ' + calc.active(S.wm) + ' at work' : 'the main agent'], ['version', esc(srvBuild())]]))); },
    '/mode': a => { if (a) { if (a === 'bypass' || a === 'yolo') ui.sheets.mode(a); else { const r = SL.act.setMode(a); if (r && r.ok === false) ui.toast(r.why, 'err'); else onOk(r, () => ui.toast('mode: ' + a)); } } else ui.settingsPage('permissions'); },
    '/plan': a => { const r = SL.act.setMode('plan'); if (r && r.ok === false) return ui.toast(r.why, 'warm'); onOk(r, () => { ui.toast('plan mode: read-only'); if (a) SL.act.send(a); }); },
    '/allow': a => { if (!a) return ui.toast('/allow needs a rule, e.g. tests or Bash(go test:*)', 'warm'); onOk(SL.act.allowRule(a, '/allow'), () => ui.toast('allowed this session: ' + a, 'ok')); },
    '/permissions': () => ui.settingsPage('permissions'), '/trust': () => ui.settingsPage('trust'),
    '/roles': a => { const m = /^(\w+)=(\S+)$/.exec(a || ''); if (m) onOk(SL.act.setRoleModel(m[1], m[2]), () => ui.toast(m[1] + ' runs on ' + m[2], 'ok')); else if (a) ui.toast('usage: /roles role=provider/model (compactor, judge, fallback, embedder, reranker or vision)', 'warm'); else ui.settingsPage('models'); },
    '/restart': a => { const flags = U.splitArgs(a); if (!flags.length) return ui.settingsPage('agents'); const S = S_(); ui.confirm({ title: 'Start again', text: 'Restart <b>' + esc(S.name) + '</b> with <span class="mono">' + esc(flags.map(f => /\s/.test(f) ? '"' + f + '"' : f).join(' ')) + '</span>? The current run is closed (its checkpoints stay) and the conversation carries over.', ok: 'Restart', danger: true, run: () => onOk(SL.act.restart(flags), () => ui.toast('started again: ' + flags.join(' '), 'ok')) }); },
    '/agents': a => { if (a) serverLine('/agents ' + a, '/agents'); else if (ui.panel) ui.panel.show('agents'); },
    /* the lines that wait for the turn are the server's (meta.queued): it lists, drops and clears them as the terminal does */
    '/queue': a => serverLine('/queue' + (a ? ' ' + a : ''), '/queue'),
    '/steer': a => { if (!a) return ui.toast('/steer needs text: tell the running turn something', 'warm'); onOk(SL.act.steer('main', a), () => ui.toast('steer sent to the main agent')); },
    '/verbose': a => { if (a && a !== 'on' && a !== 'off') return ui.toast('usage: /verbose [on|off]', 'warm'); const S = S_(), on = a ? a === 'on' : S.ui.verbose === false; S.ui.verbose = on; S.touch(); ui.toast(on ? 'verbose on: the steps of the work show open, with every cache miss of the endpoint' : 'verbose off: the steps of the work fold into one line between two messages', on ? 'ok' : 'quiet'); },
    '/anim': a => { if (a && a !== 'on' && a !== 'off') return ui.toast('usage: /anim [on|off]', 'warm'); const on = a ? a === 'on' : ui.still(); SL.act.setMotion(on ? 'full' : 'reduce'); ui.applyMotion(); ui.toast('motion ' + (on ? 'on' : 'off')); },
    '/jobs': a => { if (a) serverLine('/jobs ' + a, '/jobs'); else ui.jobs.open(); },
    '/browser': a => { if (a) serverLine('/browser ' + a, '/browser'); else if (ui.panel) ui.panel.show('browser'); },
    '/cwd': () => { const S = S_(); local('/cwd', '<code>' + esc(S.meta.cwd) + '</code>'); },
    /* the session's own project map (the pinned shared layer), with a way to run a fresh survey */
    '/recon': a => serverLine('/recon' + (a ? ' ' + a : ''), '/recon', '<div class="row2" style="margin:6px 0 0"><button class="btn sm" type="button" data-cli="recon">Run a fresh survey</button></div>'),
    '/plugins': a => { if (a) serverLine('/plugins ' + a, '/plugins ' + a); else SL.views.show('plugins'); },
    '/skills': () => ui.settingsPage('skills'), '/mcp': a => { if (a) serverLine('/mcp ' + a, '/mcp ' + a); else ui.settingsPage('mcp'); }, '/help': () => ui.sheets.help(),
  };
  function newChat() { const S = S_(); ui.confirm({ title: 'Start again, empty', text: 'Clear <b>' + esc(S.name) + '</b>: the conversation starts again, empty, with the same model and mode. Checkpoints stay.', ok: 'Start again', danger: true, run: () => onOk(SL.act.newChat(), () => ui.toast('started again, empty', 'ok')) }); }
  /** A line the server runs (custom commands, skills, MCP prompts, /mcp reconnect, /recon): its output becomes a local card;
   *  an unknown command is the server's sentence (with its "did you mean"). */
  function serverLine(line, title, extra) {
    const S = S_(); if (S.replay) { ui.toast('go live first: a replay never changes the session', 'warm'); return; }
    const r = SL.act.command(line); if (r && r.ok === false) { if (r.why) ui.toast(r.why, 'warm'); return; }
    /* the card is titled by the line as typed (/research status x, not /research), cut to a line */
    if (line.startsWith(title || '\u0000') && line.length > title.length) title = line.length > 80 ? line.slice(0, 79) + '…' : line;
    r.done.then(x => { if (!x.ok) { ui.toast(x.message, x.status === 404 ? 'err' : 'warm'); return; } const d = x.data || {}; if (d.output) local(d.title || title || line.split(' ')[0], '<pre>' + esc(d.output) + '</pre>' + (extra || '')); else if (extra && !d.sent) local(title || line, extra); });
  }

  /* ---------- the registry ---------- */
  let items = [];
  /** whether a view's plugin is on (SL.plugins, 98c-ui-plugins.js): a view that is turned off leaves the palette */
  const viewOn = v => !SL.plugins || SL.plugins.viewOn(v);
  function build() {
    items = [];
    D.slash.forEach(c => items.push({ g: c.group || 'commands', name: c.cmd, args: c.args, d: c.desc, slash: true, live: !!H[c.cmd] || !!c.custom, custom: !!c.custom }));
    const GO = { chat: 'the conversation with the main agent', cache: SL.settings.cache === 'full' ? 'cost, cache, savings, the six layers' : 'the prompt by layer, requests, anomalies', sessions: 'live and recorded sessions: resume, replay, prune', research: 'deep research runs and the wikis they publish', scan: 'deep scans of a repository', pentest: 'penetration tests of a live target', tools: 'every sleipnir command, with a form', schedule: 'goals that run at set times', plugins: 'turn parts of Sleipnir on and off', memory: 'what the agents remember between sessions', settings: 'models, agents, budget, permissions and the rest' };
    SL.views.V.order.concat(['runner']).forEach(n => { const def = SL.views.V.reg[n]; if (!def || n === 'workspace' || n === 'chat' || !viewOn(n)) return; items.push({ g: 'go to', name: n === 'runner' ? 'Run a command' : def.title, d: GO[n] || 'open the ' + def.title + ' view', view: n, live: true }); });
    items.push({ g: 'go to', name: 'Agents', d: 'the side panel: every agent of the session, as a tree (ctrl+g)', fn: () => ui.nav.go('agents'), live: true });
    items.push({ g: 'go to', name: 'Browser', d: 'the side panel: the session\'s browser live, to watch the agents and point at the page (/browser)', fn: () => ui.nav.go('browser'), live: true });
    [['changes', 'Changes', 'the files the agents changed, by agent, with the diff and its attribution gutter'], ['files', 'Files', 'the project\'s files, as of any checkpoint'], ['checkpoints', 'Checkpoints', '/rewind: diff and restore, with a preview']].filter(() => viewOn('workspace')).forEach(([id, t, d]) => items.push({ g: 'go to', name: t, d, fn: () => ui.nav.go(id), live: true }));
    [['models', 'Models', 'the session\'s model, the service roles and the effort'], ['agents', 'Agents', 'which models child agents run on, for which work, and the limits of the tree'], ['budget', 'Budget', 'what this session spent, and its limit'], ['permissions', 'Permissions & trust', 'what runs without asking, and this project\'s own files'], ['providers', 'Connections', 'providers, sign-in and tool servers (MCP)'], ['skills', 'Skills & extensions', 'skills, your commands and hooks'], ['config', 'Configuration', 'which file set each value'], ['look', 'Appearance', 'theme, motion and keys']].forEach(([id, t, d]) => items.push({ g: 'settings', name: 'Settings › ' + t, d, fn: () => ui.settingsPage(id), live: true }));
    items.push({ g: 'go to', name: 'Conversation', d: 'the conversation with the main agent, and its message box', fn: () => ui.nav.go('chat'), live: true });
    items.push({ g: 'sessions', name: 'New session…', d: 'start another sleipnir session (all the chat flags)', fn: () => ui.dialogs.newSession(), live: true }, { g: 'sessions', name: 'Resume a session…', d: 'a recorded session, with ↺', fn: () => ui.dialogs.resume(), live: true }, { g: 'sessions', name: 'Needs you (inbox)', d: 'open questions in every session', fn: () => ui.inbox.toggle(), live: true }, { g: 'sessions', name: 'Rename this session…', d: 'a name for the tab', fn: () => ui.dialogs.rename(S_()), live: true }, { g: 'sessions', name: 'Pin or unpin this session', d: 'sleipnir web reopens a pinned session when it starts, unless it needs your confirmation', fn: () => { const r = SL.act.pinSession(); if (r && r.ok === false) ui.toast(r.why, 'warm'); }, live: true }, { g: 'sessions', name: 'Close this session…', d: 'stops its agents; the log stays on disk', fn: () => ui.closeSessionAsk(S_()), live: true });
    SL.sessions.list.forEach(S => items.push({ g: 'sessions', name: 'Switch to ' + S.name, d: S.meta.cwd + ' · ' + S.state(), fn: () => SL.act.switchSession(S.id), live: true, dyn: true }));
    if (!SL.sessions.list.length) items.push({ g: 'sessions', name: 'Switch to', d: '', fn: () => {}, live: false, dyn: true, hidden: true });
    items.push({ g: 'help', name: 'Help and keys', d: 'what the page does, and its keys', fn: () => ui.sheets.help(), live: true });
    D.spec.commands.forEach(c => items.push({ g: 'the program (sleipnir ...)', name: 'sleipnir ' + c.path.join(' '), d: c.summary || '', cli: c.path, live: true }));
  }
  function filter(q, slashOnly) {
    if (!items.length || items.some(x => x.dyn)) build(); q = (q || '').toLowerCase().replace(/^\//, '').replace(/^sleipnir\s+/, '').trim(); const pool = (slashOnly ? items.filter(c => c.slash) : items).filter(c => !c.hidden);
    if (!q) return pool.slice();
    const sc = c => { const n = c.name.toLowerCase().replace(/^\/|^sleipnir /, ''); if (n === q) return 0; if (n.indexOf(q) === 0) return 1; if (n.indexOf(q) >= 0) return 2; if (q.length >= 3 && (c.d || '').toLowerCase().indexOf(q) >= 0) return 3; return 9; };
    return pool.map(c => [sc(c), c]).filter(x => x[0] < 9).sort((a, b) => a[0] - b[0]).map(x => x[1]);
  }
  function listHtml(list, idx) {
    if (!list.length) return '<ul class="cmds"><li class="none">No command matches.</li></ul>'; let g = null, out = '<ul class="cmds" role="presentation">';
    list.forEach((c, i) => { if (c.g !== g) { g = c.g; out += '<li class="grp" role="presentation">' + esc(g) + '</li>'; } out += '<li role="presentation"><button class="cmd" type="button" role="option" aria-selected="' + (i === idx) + '" data-i="' + i + '"><span class="cn">' + esc(c.name) + '</span>' + (c.args ? '<span class="ca">' + esc(c.args) + '</span>' : '') + '<span class="cd">' + esc(c.d || '') + '</span>' + (c.live ? '<span class="live" title="does something in this page" aria-label="works in this page">●</span>' : '') + '</button></li>'; });
    return out + '</ul>';
  }
  function run(c, arg) {
    if (c.view) return SL.views.show(c.view); if (c.fn) return c.fn(arg); if (c.cli) return ui.openCommand(c.cli);
    const f = H[c.name]; if (f) f(arg || ''); else if (c.slash) serverLine(c.name + (arg ? ' ' + arg : ''), c.name); else ui.toast(c.name + ': nothing to run', 'warm');
  }
  function runLine(line) {
    const parts = line.trim().split(/\s+/), n = parts[0].toLowerCase(), arg = line.trim().slice(parts[0].length).trim();
    if (H[n]) return H[n](arg); const c = items.find(x => x.name === n) || (build(), items.find(x => x.name === n)); if (c) return run(c, arg);
    serverLine(line.trim(), parts[0]);   /* the server knows the tab's own commands; an unknown one answers with its sentence */
  }
  /** The project's paths for @ completion (GET .../complete, at most 50, cached per tab and prefix); [] while they load. */
  const done = {}, asked = {};
  /** The project's paths that complete `prefix` (for `@`): the answer the server gave within FRESH_MS, else what it gave before (or the
   *  nearest shorter prefix's) while it is asked again; a change of the workspace forgets the session's answers. 'files-ready' says a
   *  new answer is in. */
  const FRESH_MS = 5000, KEEP = 200;
  const clock = () => (SL.palette && typeof SL.palette.clock === 'function' ? SL.palette.clock() : Date.now());
  function files(prefix) {
    const S = S_(); if (!S || S.readOnly) return []; prefix = String(prefix || ''); const k = S.id + '|' + prefix, d = done[k];
    if (d && clock() - d.at < FRESH_MS) return d.paths;
    if (!asked[k]) {
      asked[k] = true;
      SL.api.get(SL.api.tab(S.id) + '/complete?prefix=' + encodeURIComponent(prefix) + '&limit=50').then(r => {
        delete asked[k]; if (r.ok || !done[k]) { delete done[k]; done[k] = { paths: r.ok && r.data && Array.isArray(r.data.paths) ? r.data.paths : [], at: r.ok ? clock() : 0 }; }
        const ks = Object.keys(done); if (ks.length > KEEP) ks.slice(0, ks.length - KEEP).forEach(x => { delete done[x]; });
        SL.bus.emit('files-ready', k);
      });
    }
    if (d) return d.paths;
    const near = Object.keys(done).filter(x => x.indexOf(S.id + '|') === 0 && prefix.indexOf(x.slice(S.id.length + 1)) === 0).sort((a, b) => b.length - a.length)[0];
    return near ? done[near].paths : [];
  }
  SL.bus.on('plugins-changed', () => { if (items.length) build(); });
  SL.bus.on('ws-changed', S => { const p = (S && S.id ? S.id : '') + '|'; Object.keys(done).forEach(x => { if (!S || x.indexOf(p) === 0) delete done[x]; }); });

  /* ---------- the dialog (Search in the sidebar, Command palette in the menu) ---------- */
  function open(q) {
    ui.closeModal(true); build(); const st = { items: [], idx: 0 };
    ui.modal({ title: 'Command palette', cls: 'pal', color: 'var(--fe)', focus: '#palIn', body: '<input id="palIn" type="text" role="combobox" aria-expanded="true" aria-controls="palList" placeholder="Type a command or a view: model, mode, stats, runner, prune, doctor ..." aria-label="Filter commands" autocomplete="off" spellcheck="false"><div id="palList" role="listbox"></div><div class="pf"><span><kbd>↑</kbd> <kbd>↓</kbd> choose</span><span><kbd>⏎</kbd> run</span><span><kbd>esc</kbd> close</span><span style="margin-left:auto"><span class="ok">●</span> acts in this page</span></div>',
      onMount(b, sc, close) {
        const inp = $('#palIn', b); inp.value = q || '';
        const upd = () => { st.items = filter(inp.value, false); st.idx = Math.min(st.idx, Math.max(0, st.items.length - 1)); const l = $('#palList', b); l.innerHTML = listHtml(st.items, st.idx); const s = l.querySelector('[aria-selected="true"]'); if (s) s.scrollIntoView({ block: 'nearest' }); };
        sc.listen(inp, 'input', () => { st.idx = 0; upd(); }); sc.listen($('#palList', b), 'click', e => { const x = e.target.closest('.cmd'); if (x) { const c = st.items[+x.dataset.i]; close(); run(c, ''); } });
        sc.listen(inp, 'keydown', e => { if (e.key === 'ArrowDown') { e.preventDefault(); st.idx = Math.min(st.items.length - 1, st.idx + 1); upd(); } else if (e.key === 'ArrowUp') { e.preventDefault(); st.idx = Math.max(0, st.idx - 1); upd(); } else if (e.key === 'Enter') { e.preventDefault(); const raw = inp.value.trim(), c = st.items[st.idx]; close(); if (c) run(c, raw.charAt(0) === '/' && raw.indexOf(c.name) === 0 ? raw.slice(c.name.length).trim() : ''); else if (raw.charAt(0) === '/') runLine(raw); } });
        upd(); inp.focus(); inp.select();
      } });
  }
  SL.palette = { open, filter, listHtml, run, runLine, files, build, H, local };
})(SL);
