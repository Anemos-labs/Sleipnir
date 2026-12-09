/* 98b-ui-tools.js: Tools. A catalogue of every `sleipnir` command as a card, in four groups; a card opens its own panel where there is one
 * (Sessions, Doctor, Schedule, and the Settings pages for models, trust, mcp, config and login) or the generic runner (a form from the real flags,
 * the command line, a streaming output pane and a result card). Doctor and Schedule are purpose-built views registered here.
 *
 * Doctor probes a real endpoint and Schedule edits the job list of this machine: both talk to the server, show what it answers, and ask for the
 * confirmation the server asks for. Output text from a probe, a job log or a file is data: it is escaped and never read as markup. */
(function (SL) {
  'use strict';
  const U = SL.u, { $, $$, esc, mk, fmtN } = U, D = SL.D, G = SL.G, ui = SL.ui = SL.ui || {}, TK = SL.toolkit = SL.toolkit || {};
  const X = () => D.extra || (D.extra = {}), net = TK.net;
  const reg = SL.views.register, arr = x => Array.isArray(x) ? x : [];
  ui.settingsPage = id => { ui.setPage = id; SL.views.show('settings', { page: id }); };
  const BUILT = {
    sessions: ['Sessions', () => SL.views.show('sessions')], doctor: ['Doctor', () => SL.views.show('doctor')], schedule: ['Schedule', () => SL.views.show('schedule')], daemon: ['Schedule', () => SL.views.show('schedule')],
    models: ['Settings › Models', () => ui.settingsPage('models')], trust: ['Settings › Trust', () => ui.settingsPage('trust')], mcp: ['Settings › MCP servers', () => ui.settingsPage('mcp')], config: ['Settings › Config layers', () => ui.settingsPage('config')],
    plugins: ['Plugins', () => SL.views.show('plugins')], login: ['Settings › Providers', () => ui.settingsPage('providers')], logout: ['Settings › Providers', () => ui.settingsPage('providers')], replay: ['Sessions', () => SL.views.show('sessions')], research: ['Research', () => SL.views.show('research')], watch: ['Sessions', () => SL.views.show('sessions')], inspect: ['Cache', () => SL.views.show('cache')],
  };
  /** a command from the palette or the catalogue: its own panel when it has one, the generic runner otherwise */
  ui.openCommand = path => { const b = path.length === 1 ? BUILT[path[0]] : null; if (b) b[1](); else ui.runCli(path); };
  const cmdsAll = () => (D.spec && D.spec.commands) || [];
  const top = () => cmdsAll().filter(c => c.path.length === 1), subsOf = n => cmdsAll().filter(c => c.path.length > 1 && c.path[0] === n);

  /* ---------------------------------------------------------------- the catalogue */
  /** One command of the catalogue as a row: what it is for in plain words, the command it is, its summary, its subcommands as chips, and
   *  its one action: its own page where it has one (and the command form beside it, quieter), else the runner's form. `words` are the
   *  filter's words: a subcommand they name is marked. */
  function cmdRow(c, subs, words) {
    const n = c.path[0], b = BUILT[n], R = SL.runner, many = subs.length > 10, hit = s => words.length && words.every(w => (s.path.join(' ') + ' ' + (s.summary || '')).toLowerCase().includes(w));
    const chips = subs.filter((s, i) => !many || i < 8 || hit(s)).map(s => '<button type="button" class="chip sub' + (hit(s) ? ' hit' : '') + '" data-sub="' + esc(s.path.join(' ')) + '" title="' + esc(s.summary || '') + '">' + esc(s.path.slice(1).join(' ')) + '</button>').join('');
    const more = many ? subs.filter((s, i) => !(i < 8 || hit(s))).length : 0;
    return '<li class="trow" data-cmd="' + esc(n) + '"><div class="tr-t"><b>' + esc(R.brief(c)) + '</b><span class="mono">sleipnir ' + esc(n) + '</span></div>' +
      '<p class="tr-s">' + esc(c.summary || '') + '</p>' + (subs.length ? '<div class="subs" aria-label="subcommands of ' + esc(n) + '">' + chips + (more ? '<button type="button" class="chip sub more" data-cli="' + esc(n) + '" title="every subcommand is in the runner’s list">+' + more + ' more</button>' : '') + '</div>' : '') +
      '<div class="tr-a">' + (b ? '<button type="button" class="btn sm" data-open="' + esc(n) + '">Open ' + esc(b[0]) + '</button><button type="button" class="lnk" data-cli="' + esc(n) + '" title="the form of sleipnir ' + esc(n) + ', from its flags">or as a command</button>' : '<button type="button" class="btn sm" data-cli="' + esc(n) + '" title="a form from the flags of sleipnir ' + esc(n) + '; the output streams here">Run…</button>') + '</div></li>';
  }
  /** The catalogue's cards for a filter: {cards: {card id: markup}, shown, total}. Each group of SL.runner.TASKS is a titled list in its
   *  card (two groups can share one); a group with nothing that matches is left out, and a card with nothing left says so. */
  function catalogue(q) {
    const R = SL.runner, words = String(q || '').toLowerCase().split(/\s+/).filter(Boolean), all = top(), out = {}, groups = R.TASKS.concat([R.OTHER]);
    const fits = c => !words.length || words.every(w => (c.path.join(' ') + ' ' + R.brief(c) + ' ' + (c.summary || '') + ' ' + R.taskOf(c)[1] + ' ' + subsOf(c.path[0]).map(s => s.path.slice(1).join(' ')).join(' ')).toLowerCase().includes(w));
    let shown = 0;
    groups.forEach(([, title, sub, card, names]) => {
      const list = (names.length ? names.map(n => all.find(c => c.path[0] === n)) : all.filter(c => R.taskOf(c) === R.OTHER)).filter(c => c && fits(c)); shown += list.length;
      if (!(card in out)) out[card] = '';
      if (list.length) out[card] += '<section class="tg"><div class="tgh"><h2>' + esc(title) + '</h2><span class="dim">' + esc(sub) + '</span></div><ul class="tlist">' + list.map(c => cmdRow(c, subsOf(c.path[0]), words)).join('') + '</ul></section>';
    });
    const none = cmdsAll().length ? (words.length ? 'Nothing here matches “' + esc(q) + '”.' : 'No command in this group.') : 'The command list comes from the server: it appears here once the page has it.';
    Object.keys(out).forEach(k => { if (!out[k]) out[k] = '<p class="stubnote tnone">' + none + '</p>'; });
    return { cards: out, shown, total: all.length };
  }
  TK.tools = { catalogue, cmdRow };
  reg({ name: 'tools', title: 'Commands', mount(sc, root, params, S0) {
    const st = { q: '' };
    const P = ui.pageHead(sc, root, S0 || SL.sessions.active, 'tools', params, { title: 'Commands', purpose: 'Every <span class="mono">sleipnir</span> command line, grouped by what it is for (the tools the agents call are under Plugins). Pick one: its own page opens, or a form built from its flags that runs it here and streams the output.', action: { label: 'Run a command…', title: 'the runner: every command in one list, with its form' }, onAction: () => SL.views.show('runner', {}) });
    P.fill({ 'tools.find': '<div class="toolbar tfind"><input id="tq" type="search" placeholder="find a command: replay, plugin, schedule, rl rollout …" aria-label="Find a command" autocomplete="off"><span class="dim tcount" aria-live="polite"></span></div>' });
    function draw() { const c = catalogue(st.q); P.fill(c.cards); const n = $('.tcount', root); if (n) n.textContent = st.q ? c.shown + ' of ' + c.total + ' commands' : c.total + ' commands'; }
    const box = P.slot('tools.find').querySelector('#tq');
    sc.listen(box, 'input', e => { st.q = e.target.value; draw(); });
    sc.listen(box, 'keydown', e => { if (e.key !== 'Enter') return; const f = root.querySelector('.trow [data-open], .trow .btn[data-cli]'); if (f) { e.preventDefault(); f.click(); } });   // Enter: the first command's action
    sc.listen(root, 'click', e => {
      const o = e.target.closest('[data-open]'); if (o && BUILT[o.dataset.open]) { BUILT[o.dataset.open][1](); return; }
      const c = e.target.closest('[data-cli]'); if (c) { ui.runCli([c.dataset.cli]); return; }
      const s = e.target.closest('[data-sub]'); if (s) { ui.runCli(s.dataset.sub.split(' ')); return; }
    });
    sc.update(() => { const n = cmdsAll().length; if (n !== st.n) { st.n = n; draw(); } });
    draw(); if (SL.data) SL.data.forPage('tools', { loud: true });
  } });

  /* ---------------------------------------------------------------- doctor: pure parts */
  /** One step of the probe as a row of the steps pane. */
  function stepHtml(s, showGroup) {
    const hit = s.in ? Math.round(s.cached / s.in * 100) : 0, isCache = /cache|warm|minp/.test(String(s.name));
    return (showGroup ? '<div class="dgrp">' + esc(s.grp) + '</div>' : '') + '<div class="dstep ' + (s.ok ? 'ok' : 'bad') + '"><span class="g">' + (s.ok ? '✓' : '✗') + '</span><b class="mono">' + esc(s.name) + '</b><span class="num ms">' + esc(s.ms) + ' ms</span><span class="num io">in ' + fmtN(Number(s.in) || 0) + (s.cached ? ' · cached ' + fmtN(Number(s.cached) || 0) : '') + ' · out ' + esc(s.out) + '</span>' + (isCache ? '<span class="hbar2" title="' + hit + '% of the prompt read from the cache"><i style="width:' + hit + '%"></i></span><span class="num hp">' + hit + '%</span>' : '') + '</div>';
  }
  /** "What this endpoint does": the verdict's pairs with their tone, and the summary card. */
  function verdictHtml(v) {
    const good = x => /^yes/i.test(x), tone = x => good(x) ? 'ok' : /^NO/.test(x) ? 'err' : '';
    return '<div class="dverd"><h3>What this endpoint does</h3><dl class="dkv">' + arr(v.kv).map(([k, x]) => '<dt>' + esc(k) + '</dt><dd class="' + tone(String(x)) + '">' + (good(String(x)) ? '✓ ' : /^NO/.test(String(x)) ? '✗ ' : '') + esc(x) + '</dd>').join('') + '</dl>' + (v.card ? '<div class="dsum">' + arr(v.card.rows).map(rw => '<span><small>' + esc(rw[0]) + '</small><b>' + esc(rw[1]) + '</b></span>').join('') + '</div>' : '') + '</div>';
  }
  const lineHtml = l => { const k = l.k === 'err' || l.k === 'bad' ? 'bad' : l.k === 'warn' ? 'warm' : 'dim'; return '<div class="dline ' + k + '">' + esc(l.t) + '</div>'; };
  /** The request a preset or a custom endpoint makes: the model, the base URL (custom, or the loopback test server) and --deep. */
  function doctorRequest(p, f) {
    const body = {}; const flags = f || {};
    if (flags.model) body.model = flags.model; if (flags['base-url']) body.baseUrl = flags['base-url']; body.deep = !!flags.deep;
    return body;
  }
  TK.doctor = { stepHtml, verdictHtml, lineHtml, doctorRequest };

  /* ---------------------------------------------------------------- doctor */
  reg({ name: 'doctor', title: 'Doctor', mount(sc, root, params, S0) {
    const presetsOf = eps => eps.map((e, i) => ({ id: 'e' + i, label: e.ref, sub: e.where, flags: { model: e.ref } })).concat([{ id: 'mock', label: 'mock-1 (a loopback test server)', sub: 'sleipnir mock on 127.0.0.1:8089: a real probe', flags: { 'base-url': 'http://127.0.0.1:8089/v1', model: 'mock-1', deep: true } }, { id: 'custom', label: 'another endpoint …', sub: 'a base URL and a model', flags: {} }]);
    let presets = presetsOf(arr(X().doctor && X().doctor.endpoints));
    const st = { p: presets[0], base: '', model: '', deep: true, steps: 0, lastGrp: '' };
    ui.pageHead(sc, root, S0 || SL.sessions.active, 'doctor', params, { title: 'Doctor', purpose: 'Send a few small, real requests to a model and see what its endpoint actually does: streaming, tool calls, usage and cost, and whether it caches the prompt.' }).fill({ 'doctor.form': '<section class="panel dv-form"><div class="ph"><h2>Probe an endpoint</h2><div class="r"><span class="mono">sleipnir doctor</span></div></div><div class="setcard"><p class="stubnote" style="margin:0 0 8px">Pick the model to test and run the probe. It uses your key and costs a few cents.</p><div class="fld"><label for="dEp">endpoint</label><div class="fc"><select id="dEp"></select><small class="hint dsub"></small></div></div><div class="fld" data-c hidden><label for="dBase" title="--base-url">base URL</label><div class="fc"><input id="dBase" type="text" placeholder="http://127.0.0.1:8000/v1" autocomplete="off"></div></div><div class="fld" data-c hidden><label for="dModel" title="--model">model</label><div class="fc"><input id="dModel" type="text" placeholder="a model name" autocomplete="off"><small class="hint">required with a base URL</small></div></div><div class="fld"><label title="--deep">longer probe</label><div class="fc"><label class="tgl"><input id="dDeep" type="checkbox" checked><span class="trk" aria-hidden="true"></span><span class="sr">longer probe (--deep)</span></label><small class="hint">also measures how the cache grows, the shortest prompt it caches, and warm-up</small></div></div><pre class="pre cli" id="dCl"></pre><div class="row2"><button class="btn pri" type="button" id="dRun">Run the probe</button><button class="btn" type="button" id="dCli">Open in the runner</button></div></div></section>',
      'doctor.out': '<section class="panel dv-out"><div class="ph"><h2>What the endpoint did</h2><div class="r"><span class="dstat dim">not run yet</span></div></div><div class="dmeter" hidden><i></i></div><div class="dbody"><div class="dsteps" aria-live="polite"><p class="ws-none">Nothing probed yet. Run the probe on the left: each request shows here as the endpoint answers, then a verdict of what it supports.</p></div><div class="dres"></div></div></section>' });
    const q = s => $(s, root), sel = q('#dEp'), cl = q('#dCl');
    const flags = () => st.p.id === 'custom' ? Object.assign({}, st.base ? { 'base-url': st.base } : {}, st.model ? { model: st.model } : {}, st.deep ? { deep: true } : {}) : Object.assign({}, st.p.flags, st.p.id === 'mock' ? {} : (st.deep ? { deep: true } : {}));
    const line = () => 'sleipnir doctor' + Object.keys(flags()).map(k => flags()[k] === true ? ' --' + k : ' --' + k + ' ' + flags()[k]).join('');
    function drawEps() { const cur = st.p && st.p.id; sel.innerHTML = presets.map(p => '<option value="' + p.id + '">' + esc(p.label) + '</option>').join(''); st.p = presets.find(p => p.id === cur) || presets[0]; sel.value = st.p.id; form(); }
    function form() { q('.dsub').textContent = st.p.sub || ''; $$('[data-c]', root).forEach(e => { e.hidden = st.p.id !== 'custom'; }); cl.textContent = line(); }
    const steps = q('.dsteps'), body = q('.dbody'), res = q('.dres'), meter = q('.dmeter'), stat = q('.dstat'), runBtn = q('#dRun');
    let verdict = null;
    const ctl = SL.runner.createRun({
      post: (req, opts) => net.post('/api/doctor', req, opts), cancel: id => TK.cancelRun(id),
      onLine: l => { steps.insertAdjacentHTML('beforeend', lineHtml(l)); body.scrollTop = body.scrollHeight; },
      onStep: s => {
        const grp = s.grp !== st.lastGrp; if (grp) st.lastGrp = s.grp; st.steps++;
        steps.insertAdjacentHTML('beforeend', stepHtml(s, grp && s.grp)); body.scrollTop = body.scrollHeight; $('i', meter).style.width = Math.round(100 * (1 - 1 / (1 + st.steps * 0.35))) + '%';
      },
      onVerdict: v => { verdict = v; arr(v.warn).forEach(w => steps.insertAdjacentHTML('beforeend', '<div class="dline warm">! ' + esc(w) + '</div>')); },
      onResult: r => {
        if (!sc.alive) return; runBtn.disabled = false; meter.hidden = true; const ok = r.exit === 0 && !r.canceled, ms = Number(r.ms) || 0;
        stat.innerHTML = r.canceled ? '<span class="warm">canceled</span>' : '<span class="' + (ok ? 'ok' : 'err') + '">' + (ok ? '✓ done' : '✗ exit ' + esc(r.exit)) + '</span><span>' + (ms < 1000 ? ms + ' ms' : (ms / 1000).toFixed(1) + ' s') + '</span>';
        if (verdict && ok) res.innerHTML = verdictHtml(Object.assign({}, verdict, { card: verdict.card || r.card }));
        else if (!ok && !r.canceled) res.innerHTML = '<div class="dverd bad"><h3>The probe could not run</h3><p>' + esc(lastBad || 'the probe failed; see the lines above') + '</p></div>';
        body.scrollTop = body.scrollHeight; if (TK.loadRuns) TK.loadRuns();
      },
    });
    let lastBad = '';   // the failure message is the last stderr line the probe printed
    sc.on('run', d => { if (d && d.id && d.id === ctl.id && d.lines) d.lines.forEach(l => { if (l.k === 'err' || l.k === 'bad') lastBad = String(l.t); }); ctl.frame(d); });
    sc.onUnmount(() => ctl.leave());   // the probe is stopped when the view goes away
    async function run() {
      if (ctl.open) return; const f = flags();
      if (st.p.id === 'custom' && (!f['base-url'] || !f.model)) { ui.toast('a custom endpoint needs --base-url and --model', 'warm'); return; }
      steps.innerHTML = ''; res.innerHTML = ''; verdict = null; lastBad = ''; st.steps = 0; st.lastGrp = ''; meter.hidden = false; $('i', meter).style.width = '0%'; runBtn.disabled = true; stat.innerHTML = '<span class="warm">probing …</span>';
      const req = doctorRequest(st.p, f), r = await ctl.start(req); if (!sc.alive) return; await after(r, req);
    }
    async function after(r, req) {
      if (r.state === 'started') return;
      if (r.state === 'confirm') {
        let acting = false;
        ui.confirm({ title: 'Probe the endpoint', kicker: 'confirm', text: 'The probe sends a few real requests to <b class="mono">' + esc(req.baseUrl || req.model || 'the endpoint') + '</b> with your key. It costs a few cents.', ok: 'Run the probe', danger: false,
          run: async () => { acting = true; runBtn.disabled = true; stat.innerHTML = '<span class="warm">probing …</span>'; const r2 = await ctl.confirmStart(r.scope); if (sc.alive) await after(r2, req); } });
        const cur = ui.modalState && ui.modalState.cur;
        if (cur) { const prev = cur.onClose; cur.onClose = () => { if (prev) prev(); sc.timeout(() => { if (!acting && ctl.phase === 'confirming') { ctl.declined(); runBtn.disabled = false; meter.hidden = true; stat.innerHTML = '<span class="dim">not run yet</span>'; } }, 0); }; }
        return;
      }
      runBtn.disabled = false; meter.hidden = true;
      if (r.state === 'refused') { stat.innerHTML = '<span class="err">✗ refused</span>'; ui.toast(r.message || 'the probe was refused', 'warm'); return; }
      stat.innerHTML = '<span class="dim">not run yet</span>'; net.fail(r.r, 'the probe could not be started');
    }
    sc.listen(sel, 'change', () => { st.p = presets.find(p => p.id === sel.value); form(); });
    sc.listen(root, 'input', e => { const t = e.target; if (t.id === 'dBase') st.base = t.value.trim(); else if (t.id === 'dModel') st.model = t.value.trim(); cl.textContent = line(); });
    sc.listen(root, 'change', e => { if (e.target.id === 'dDeep') { st.deep = e.target.checked; cl.textContent = line(); } });
    sc.listen(runBtn, 'click', run); sc.listen(q('#dCli'), 'click', () => ui.runCli(['doctor'], flags(), false));
    drawEps(); if (SL.data) SL.data.forPage('doctor', { loud: true });
    // the endpoints are the server's (configured models first); the data layer fills them when the view opens
    sc.on('data', w => { if (w === 'doctor' && st.p && !ctl.open) { presets = presetsOf(arr(X().doctor && X().doctor.endpoints)); drawEps(); } });
  } });

  /* ---------------------------------------------------------------- schedule: pure parts */
  const MON = /^\d{4}-(\d\d)-(\d\d)[T ](\d\d:\d\d)/;
  /** "10/12 07:00" from a server time ("2026-10-12 07:00"); a word like "never" stays as it is, nothing is a dash */
  const hm = iso => { if (!iso) return '–'; const m = MON.exec(String(iso)); return m ? m[1] + '/' + m[2] + ' ' + m[3] : String(iso); };
  /** how a job's last exit reads: {txt, bad, none, run, skip} ("ok" and 0 are a success, "no change" a slot its check skipped, "running" a run that is going, "-" and nothing mean it never ran) */
  const exitInfo = x => { const s = x == null ? '' : String(x).trim(); if (s === '' || s === '-') return { none: true, txt: '', bad: false }; if (s === '0' || s === 'ok') return { txt: 'ok', bad: false }; if (s === 'no change') return { txt: 'no change', bad: false, skip: true }; if (s === 'running') return { txt: 'running', bad: false, run: true }; return { txt: /^\d+$/.test(s) ? 'exit ' + s : s.slice(0, 40), bad: true }; };
  /** The daemon line: who runs it and the buttons that make sense. */
  function daemonHtml(d, o) {
    const ext = d.running && d.owner === 'external', every = (o && o.every) || '30s';
    return '<span class="' + (d.running ? 'ok' : 'warm') + '">' + (d.running ? (d.once ? '● one pass' : '● running') : '◌ stopped') + '</span>' + (d.running ? '<span class="dim">' + (d.pid ? 'pid ' + esc(d.pid) + ' · ' : '') + (d.every ? 'every ' + esc(d.every) + ' · ' : '') + esc(d.timeout || '1h0m0s per run') + (ext ? ' · another process holds it' : '') + '</span>' : '<label for="dmEvery" style="margin-right:4px">looks every</label><input id="dmEvery" type="text" value="' + esc(every) + '" aria-label="how often the daemon looks for due jobs" style="max-width:70px" autocomplete="off">') +
      '<button class="btn sm" type="button" data-dm' + (ext ? ' disabled title="a daemon outside this page holds the lock: stop it there"' : '') + '>' + (d.running ? (d.once ? 'Stop this pass' : 'Stop the scheduler') : 'Start the scheduler') + '</button><button class="btn sm" type="button" data-once title="sleipnir daemon --once: start what is due now, wait, exit">Run what is due now</button>';
  }
  /** what a job's runs may publish and where their commands run: "GitHub access Off", "GitHub access as configured", and the sandbox when there is one */
  const limitsTxt = j => 'GitHub access ' + (j.git ? U.gitName(j.git) : 'as configured') + (j.sandbox ? ' · sandbox ' + j.sandbox + (j.sandboxNetwork ? ' with network' : '') : '');
  /** One row of the jobs table. */
  function jobRow(j, o, nextTxt, stopped) {
    const ex = exitInfo(j.lastExit), when = j.lastRun && j.lastRun !== 'never' ? esc(hm(j.lastRun)) : (j.lastRun === 'never' ? '<span class="dim">never</span>' : '–');
    return '<tr class="' + (o.log === j.id ? 'sel' : '') + (j.paused ? ' paused' : '') + '"><td class="mono bright">' + esc(j.id) + '</td><td class="mono"><span class="cronx" tabindex="0" aria-label="cron ' + esc(j.cron) + '">' + esc(j.cron) + '</span></td><td class="bright jg">' + esc(j.goal) + '</td><td class="dim">' + esc(j.dir || j.cwd) + '<small class="rn">' + esc((j.model || 'default model') + ' · ' + (j.mode || 'default') + ' · ' + limitsTxt(j) + ' · $' + j.budgetUsd) + '</small>' + (j.check ? '<small class="rn mono" title="the change check: the run is skipped while it prints what it printed before">when changed: ' + esc(j.check) + '</small>' : '') + '</td><td>' + when + ' <span class="' + (ex.bad ? 'err' : ex.run ? 'warm' : ex.skip ? 'dim' : 'ok') + '">' + (ex.none ? '' : ex.run ? '● running' : (ex.bad ? '✗ ' : ex.skip ? '◌ ' : '✓ ') + esc(ex.txt)) + '</span></td><td class="num">' + (j.paused ? '<span class="tag warm" title="the daemon skips it until you resume it">paused</span>' : stopped ? '<span class="dim" title="when it is due, once the scheduler runs">due ' + esc(nextTxt) + '</span>' : esc(nextTxt)) + '</td><td class="r nowrap"><button class="btn sm" type="button" data-run="' + esc(j.id) + '"' + (ex.run ? ' disabled title="this job is running now"' : '') + '>Run now</button><button class="btn sm" type="button" data-edit="' + esc(j.id) + '">Edit</button><button class="btn sm" type="button" data-pause="' + esc(j.id) + '" data-to="' + (j.paused ? '0' : '1') + '">' + (j.paused ? 'Resume' : 'Pause') + '</button><button class="btn sm" type="button" data-lg="' + esc(j.id) + '">Log</button><button class="btn sm danger rmq" type="button" data-rm="' + esc(j.id) + '">Remove</button></td></tr>';
  }
  /** What the form asks for, checked the way the CLI checks it: the problems as [{field, text, kind}] (the server checks again). */
  function validateJob(f, cronOk) {
    const bad = [];
    if (!cronOk) bad.push({ field: 'sCron', text: 'the cron expression is not valid', kind: 'err' });
    if (!String(f.goal || '').trim()) bad.push({ field: 'sGoal', text: 'a goal is required', kind: 'warm' });
    if (!(parseFloat(f.budget) >= 0)) bad.push({ field: 'sBudget', text: 'the budget is a number of dollars, 0 for no limit', kind: 'err' });
    return bad;
  }
  /** The body of an add or an edit (bypass and yolo are not offered here, and the server refuses them). */
  const jobRequest = f => ({ cron: String(f.cron).trim(), goal: String(f.goal).trim(), dir: f.dir, model: f.model || '', mode: f.mode || '', budgetUsd: parseFloat(f.budget), check: String(f.check || '').trim(), git: f.git || '', sandbox: String(f.sandbox || '').trim(), sandboxNetwork: !!f.sandboxNet });
  TK.schedule = { hm, exitInfo, daemonHtml, jobRow, validateJob, jobRequest, limitsTxt };

  /* ---------------------------------------------------------------- schedule */
  const SCH = () => G.sched || (G.sched = { jobs: [], daemon: { running: false, owner: 'none', every: '30s', timeout: '', line: '' }, logs: [], n: 0 });
  const loadSchedule = () => SL.data ? SL.data.load('schedule', { force: true }) : Promise.resolve(false);
  reg({ name: 'schedule', title: 'Schedule', mount(sc, root, params, S0) {
    const st = { log: null, edit: null, every: '30s', next: new Map(), seq: 0 };
    const projects = () => { const p = arr(X().projects).map(x => x.dir || x.root).filter(Boolean); return p.length ? p : []; };
    /* the folder of a job: any folder that exists, typed and completed as in New session (a job's folder is not made) */
    const SD = { input: 'sDir', list: 'sDirList', state: 'sDirState', projects: 'sProjects', row: 'sDirRow' }, dirSt = { cwd: '' };
    let fm = null;
    const models = () => arr(D.models).map(m => m.ref);
    const P = ui.pageHead(sc, root, S0 || SL.sessions.active, 'schedule', params, { title: 'Schedule', purpose: 'Goals that run on their own at set times, as sessions without a terminal (<span class="mono">sleipnir schedule</span>). Nobody is there to answer, so an action that needs approval is refused.' });
    P.fill({ 'schedule.daemon': '<section class="panel"><div class="ph"><h2 title="sleipnir daemon">Scheduler</h2><div class="r dmn"></div></div><p class="dm-note"></p></section>',
      'schedule.jobs': '<section class="panel"><div class="ph"><h2>Jobs</h2><div class="r jn"></div></div><div class="setcard jobs"></div></section>',
      'schedule.add': '<section class="panel"><div class="ph"><h2 class="addh">Add a job</h2><div class="r"><span class="mono addm">schedule add</span></div></div><div class="setcard schadd"><div class="fld"><label for="sCron" title="a cron expression">when</label><div class="fc"><input id="sCron" type="text" value="0 9 * * 1-5" autocomplete="off" spellcheck="false"><small class="hint" id="sNext"></small></div></div><div class="fld"><label for="sGoal">goal</label><div class="fc"><textarea id="sGoal" rows="2" placeholder="what the run should do, judged on evidence"></textarea></div></div><div class="fld"><div class="fl"><label for="sDir" title="--cwd">folder</label>' + ui.help(ui.folder.helpText, 'the folder') + '</div><div class="fc">' + ui.folder.html('', SD) + '</div></div><div class="fld"><label for="sMode" title="--mode">permissions</label><div class="fc"><select id="sMode"><option value="">default</option><option>accept-edits</option><option>plan</option></select><small class="hint" id="sModeHint"></small></div></div><div class="fld"><label for="sGit" title="--git">publishing</label><div class="fc"><select id="sGit"><option value="">as configured (permissions.git)</option><option>local</option><option>fork</option><option>github</option></select><small class="hint">what the runs may publish to a code host: local publishes nothing</small></div></div><div class="fld"><label for="sBox" title="--sandbox">sandbox</label><div class="fc"><input id="sBox" type="text" class="mono" placeholder="docker or docker=IMAGE (empty: none)" autocomplete="off" spellcheck="false"><label class="tgl"><input id="sBoxNet" type="checkbox"><span class="trk" aria-hidden="true"></span><span class="sr">network in the sandbox (--sandbox-network)</span></label><small class="hint">optional: the commands of each run run in a container; the switch lets them use the network</small></div></div><div class="fld"><label for="sModel" title="--model">model</label><div class="fc"><select id="sModel"></select></div></div><div class="fld"><label for="sBudget" title="--budget-usd">budget ($)</label><div class="fc"><input id="sBudget" type="text" value="1" inputmode="decimal"></div></div><div class="fld"><label for="sCheck" title="--check">only when changed</label><div class="fc"><input id="sCheck" type="text" class="mono" placeholder="git ls-remote origin refs/heads/main" autocomplete="off" spellcheck="false"><small class="hint">optional: a shell command run in the folder before each due run, with no model; the run is skipped while it prints what it printed last time</small></div></div><div class="row2"><button class="btn pri" type="button" id="sAdd">Add the job</button><button class="btn" type="button" id="sCancel" hidden>Cancel</button></div></div></section>',
      'schedule.log': '<section class="panel"><div class="ph"><h2>Log</h2><div class="r lgh"></div></div><div class="slog"><div class="term" tabindex="0"><div class="tl dim">A job’s output shows here: press Log on a job, or Run now.</div></div></div></section>' });
    const q = s => $(s, root), S = () => SCH();
    ui.helpMount(root, sc); fm = ui.folder.mount(root, sc, dirSt, { ids: SD, projects: () => arr(X().projects), make: false, onState() {} });
    const nextOf = j => { const n = st.next.get(j.cron); return j.next ? hm(j.next) : n && n.ok ? hm(n.next) : '–'; };
    /** the directory and model lists (the server's projects and catalogue); what is chosen stays chosen, or prefer = {dir, model} */
    function fillSelects(prefer) {
      const box = $('#sDir', root), here = SL.sessions && SL.sessions.active && SL.sessions.active.meta ? SL.sessions.active.meta.cwd : '', ps = projects();
      // a job being edited has its folder; a new one starts in the active session's project, else in the first project
      const want = prefer ? prefer.dir : box.value.trim() ? null : here && ps.includes(here) ? here : ps[0];
      if (want != null && want !== box.value) { box.value = dirSt.cwd = want; box.dispatchEvent(new Event('input', { bubbles: true })); }
      const md = $('#sModel', root), mcur = prefer ? prefer.model : md.value;
      md.innerHTML = U.modelOptions(models(), mcur, { blank: 'the default model' });
    }
    const put = (el, h) => { if (el._h !== h) { el._h = h; el.innerHTML = h; } };   // a redraw of the same markup must not drop the focus or a half-typed value
    function draw() {
      const s = S(); put(q('.dmn'), daemonHtml(s.daemon, { every: st.every })); { const dn = q('.dm-note'), tx = s.daemon.running && s.daemon.once ? 'One pass: the jobs due now are starting. No later job starts on its own unless the scheduler is started.' : s.daemon.running ? 'Running: each job starts on its own at its next time.' : 'Stopped: no job starts on its own. The next times below are when a job is due once the scheduler runs; Run now starts one at once.'; if (dn && dn.textContent !== tx) dn.textContent = tx; }
      q('.jn').textContent = s.jobs.length + ' job' + (s.jobs.length === 1 ? '' : 's');
      put(q('.jobs'), s.jobs.length ? '<table class="tbl"><thead><tr><th>id</th><th>cron</th><th>goal</th><th>where</th><th>last run</th><th>next</th><th></th></tr></thead><tbody>' + s.jobs.map(j => jobRow(j, st, nextOf(j), !s.daemon.running)).join('') + '</tbody></table>' : '<p class="stubnote" style="margin:12px 0">No scheduled jobs yet. Add one below: while the scheduler runs, it starts each job at its time.</p>');
      q('.lgh').innerHTML = st.log ? '<span class="mono">' + esc(st.log) + '</span>' : '';
    }
    function setForm(j) {
      st.edit = j || null; const id = j ? j.id : null;
      q('.addh').textContent = j ? 'edit ' + id : 'Add a job'; q('.addm').textContent = j ? 'schedule edit' : 'schedule add'; q('#sAdd').textContent = j ? 'Save ' + id : 'Add the job'; q('#sCancel').hidden = !j;
      $('#sCron', root).value = j ? j.cron : $('#sCron', root).value; if (j) { $('#sGoal', root).value = j.goal; $('#sBudget', root).value = String(j.budgetUsd); $('#sMode', root).value = j.mode || ''; $('#sCheck', root).value = j.check || ''; }
      else $('#sCheck', root).value = '';
      $('#sGit', root).value = j ? j.git || '' : ''; $('#sBox', root).value = j ? j.sandbox || '' : ''; $('#sBoxNet', root).checked = !!(j && j.sandboxNetwork);
      fillSelects(j ? { dir: j.dir || '', model: j.model || '' } : null);
      modeHint(); nextHint();
    }
    function showLogText(j, l) {
      const term = $('.term', root); term.innerHTML = '';
      const hd = mk('div', { class: 'tl hd' }); hd.innerHTML = '<span class="prompt">$</span> '; hd.appendChild(document.createTextNode((l && l.file) || (j && j.log) || id0(j))); term.appendChild(hd);
      if (l && (l.text || l.file)) { const m = mk('div', { class: 'tl dim' }); m.textContent = (l.file || '') + ' · exit ' + (l.exit == null ? '' : l.exit); term.appendChild(m); const t = mk('div', { class: 'tl out' }); t.textContent = l.text || ''; term.appendChild(t); }
      else { const m = mk('div', { class: 'tl dim' }); m.textContent = 'no log yet for this job'; term.appendChild(m); }
    }
    const id0 = j => j ? '~/.sleipnir/schedule-logs/' + j.id + '-….log' : '';
    async function showLog(id) {
      st.log = id; const j = S().jobs.find(x => x.id === id), cached = S().logs.find(l => l.job === id); showLogText(j, cached); draw();
      const r = await net.get('/api/schedule/jobs/' + encodeURIComponent(id) + '/log'); if (!sc.alive || st.log !== id) return; if (r.ok && r.data) showLogText(j, r.data); else if (!net.quiet(r)) net.fail(r, 'the log could not be read');
    }
    /* run now: the job's own output as it prints; the view owns the process */
    let runId = '';
    const term = () => $('.term', root);
    const tracker = TK.tracker({
      line: l => { const t = term(), e = mk('div', { class: 'tl ' + (['ok', 'warn', 'bad', 'err', 'dim', 'head'].includes(l.k) ? l.k : 'out') }); e.textContent = String(l.t); t.appendChild(e); t.scrollTop = t.scrollHeight; },
      result: r => { if (!sc.alive) return; const j = S().jobs.find(x => x.id === st.log); runId = ''; q('.lgh').innerHTML = st.log ? '<span class="mono">' + esc(st.log) + '</span>' : ''; ui.toast(r.canceled ? 'job ' + (j ? j.id : '') + ' canceled' : 'job ' + (j ? j.id : '') + ' ran: exit ' + (r.exit === 0 ? 'ok' : r.exit), r.exit === 0 && !r.canceled ? 'ok' : 'warm'); loadSchedule().then(() => { if (sc.alive) draw(); }); },
    });
    sc.on('run', d => tracker.frame(d));
    sc.onUnmount(() => { if (runId) TK.cancelRun(runId); });
    async function runNow(id) {
      const j = S().jobs.find(x => x.id === id); if (!j) return; if (runId) { ui.toast('a job is running: wait for it or leave this view', 'warm'); return; }
      st.log = id; q('.lgh').innerHTML = '<span class="mono">' + esc(id) + ' · running</span>'; const t = term(); t.innerHTML = ''; draw();
      tracker.arm(); const r = await net.post('/api/schedule/jobs/' + encodeURIComponent(id) + '/run');
      if (!sc.alive) { if (r.ok && r.data && r.data.id) TK.cancelRun(r.data.id); return; }
      if (!r.ok) { tracker.abort(); q('.lgh').innerHTML = '<span class="mono">' + esc(id) + '</span>'; net.fail(r, 'the job could not be started'); return; }
      runId = r.data.id; const hd = mk('div', { class: 'tl hd' }); hd.innerHTML = '<span class="prompt">$</span> '; hd.appendChild(document.createTextNode(r.data.cmdline || id)); t.insertBefore(hd, t.firstChild); tracker.begin(runId);
    }
    /* the cron hint: the server parses it (debounced), the answer is kept per expression */
    let hintWait = [], hintT = 0;
    /** the line under the cron field: the next run, or what is wrong (the format is added when the server's error does not already say it) */
    function hintHtml(c) { const fmt = 'five fields (minute hour day month weekday) or @hourly @daily @weekly', e = c && c.error ? String(c.error) : '';
      return c && c.ok ? '<span class="ok">✓ next run ' + esc(hm(c.next)) + '</span>' : '<span class="err">✗ ' + (!e ? 'not a cron expression: ' + fmt : /five fields/i.test(e) ? esc(e) : esc(e) + ': ' + fmt) + '</span>'; }
    /** what the chosen mode lets an unattended run do: nobody is there to say yes, so default mode refuses builds and tests too */
    const MODE_HINT = { '': 'refuses edits, builds, tests and any command that needs a yes: nobody is there to give one',
      'accept-edits': 'edits inside the project, builds and tests; anything else that needs a yes is refused', plan: 'read-only: reports, changes nothing' };
    function modeHint() { const h = $('#sModeHint', root); if (h) h.textContent = (MODE_HINT[$('#sMode', root).value] || '') + ' · bypass and yolo cannot be scheduled from here'; }
    /** Whether the cron expression in the box is valid, said under it (the server's next run, cached per expression). Every caller's
     *  promise settles: one still waiting when the box changes takes the answer for what the box holds when it is checked. */
    function nextHint() {
      const v = $('#sCron', root).value.trim(), hint = $('#sNext', root), have = st.next.get(v);
      const settle = ok => { const w = hintWait; hintWait = []; w.forEach(f => f(ok)); return ok; };
      if (have || !v) { clearTimeout(hintT); ++st.seq; const c = have || { ok: false }; hint.innerHTML = hintHtml(c); return Promise.resolve(settle(!!c.ok)); }
      clearTimeout(hintT); const mine = ++st.seq;
      return new Promise(res => { hintWait.push(res); hintT = sc.timeout(async () => {
        const r = await net.get('/api/schedule/next?cron=' + encodeURIComponent(v)), c = r.ok && r.data ? r.data : null; if (c) st.next.set(v, c);
        if (mine !== st.seq) return;   // a newer check settles the waiting callers
        if (c && $('#sCron', root).value.trim() === v) hint.innerHTML = hintHtml(c);
        settle(!!(c && c.ok)); }, 150); });
    }
    /* one Add or Save at a time: a second click while the first is still checking or sending does nothing (each request the server
       takes is a job of its own) */
    let submitting = false;
    async function submit() {
      if (submitting) return; submitting = true;
      try { await submitOnce(); } finally { submitting = false; }
    }
    async function submitOnce() {
      const f = { cron: $('#sCron', root).value, goal: $('#sGoal', root).value, dir: $('#sDir', root).value.trim(), model: $('#sModel', root).value, mode: $('#sMode', root).value, budget: $('#sBudget', root).value, check: $('#sCheck', root).value, git: $('#sGit', root).value, sandbox: $('#sBox', root).value, sandboxNet: $('#sBoxNet', root).checked };
      const ok = await nextHint(); f.cron = $('#sCron', root).value;   // the expression that was checked: the box may have changed meanwhile
      const bad = validateJob(f, ok); if (bad.length) { ui.toast(bad[0].text, bad[0].kind); const e = document.getElementById(bad[0].field); if (e) e.focus(); return; }
      /* the folder is what the server says it is for the text in the box: a path that is no folder stops here, ~ is resolved */
      const where = await fm.ensure(), d = ui.folder.describe(where, { make: false });
      if (d.level === 'bad') { ui.toast(d.lead, 'err'); $('#sDir', root).focus(); return; }
      if (!where && !ui.folder.absolute(f.dir)) { ui.toast('The server could not check that folder: write its full path.', 'err'); $('#sDir', root).focus(); return; }
      if (where) f.dir = where.path;
      const body = jobRequest(f), editing = st.edit, btn = q('#sAdd'); btn.disabled = true;
      const r = editing ? await net.put('/api/schedule/jobs/' + encodeURIComponent(editing.id), body, { confirm: 'job.edit:' + editing.id }) : await net.post('/api/schedule/jobs', body, { confirm: 'job.add' });
      btn.disabled = false; if (!sc.alive) return;
      if (!r.ok) { net.fail(r, 'the job could not be saved'); return; }
      const j = r.data || {}; $('#sGoal', root).value = ''; $('#sCheck', root).value = ''; if (editing) setForm(null);
      await loadSchedule(); draw(); ui.toast(editing ? 'saved ' + editing.id + ': next run ' + hm(j.next) : 'added ' + (j.id || 'the job') + ': next run ' + hm(j.next), 'ok');
    }
    async function daemon(action) {
      const body = { action }; if (action === 'start') { const e = $('#dmEvery', root); body.every = (e && e.value.trim()) || st.every; st.every = body.every; }
      const r = await net.post('/api/schedule/daemon', body); if (!sc.alive) return; if (!r.ok) { net.fail(r, 'the daemon did not answer'); await loadSchedule(); draw(); return; }
      if (r.data) { SCH().daemon = r.data; }
      ui.toast(action === 'start' ? 'daemon started' : action === 'stop' ? 'daemon stopped: no job starts until it runs again' : (r.data && /due|ran|nothing/i.test(r.data.line || '') ? r.data.line : 'ran what is due'), action === 'stop' ? 'warm' : 'ok'); await loadSchedule(); draw();
    }
    sc.listen(root, 'click', e => {
      const t = e.target;
      if (t.closest('[data-dm]')) { daemon(S().daemon.running ? 'stop' : 'start'); return; }
      if (t.closest('[data-once]')) { daemon('once'); return; }
      const r = t.closest('[data-run]'); if (r) { runNow(r.dataset.run); return; } const l = t.closest('[data-lg]'); if (l) { showLog(l.dataset.lg); return; }
      const ed = t.closest('[data-edit]'); if (ed) { const j = S().jobs.find(x => x.id === ed.dataset.edit); if (j) { setForm(j); $('#sGoal', root).focus(); } return; }
      const pz = t.closest('[data-pause]'); if (pz) { (async () => { const id = pz.dataset.pause, on = pz.dataset.to === '1', rr = await net.post('/api/schedule/jobs/' + encodeURIComponent(id) + '/pause', { paused: on }); if (!sc.alive) return; if (!rr.ok) { net.fail(rr, 'the job could not be changed'); return; } ui.toast((on ? 'paused ' : 'resumed ') + id + (on ? ': the daemon skips it' : ''), on ? 'warm' : 'ok'); await loadSchedule(); draw(); })(); return; }
      const rm = t.closest('[data-rm]'); if (rm) { const j = S().jobs.find(x => x.id === rm.dataset.rm); if (!j) return; ui.confirm({ title: 'Remove the job', text: 'Remove <b>' + esc(j.id) + '</b> (' + esc(j.goal) + ')? Its past logs stay on disk.', ok: 'Remove it', danger: true, run: async () => { const rr = await net.del('/api/schedule/jobs/' + encodeURIComponent(j.id)); if (!sc.alive) return; if (!rr.ok) { net.fail(rr, 'the job could not be removed'); return; } if (st.log === j.id) st.log = null; if (st.edit && st.edit.id === j.id) setForm(null); await loadSchedule(); draw(); ui.toast('removed ' + j.id); } }); return; }
      if (t.closest('#sCancel')) { setForm(null); return; }
      if (t.closest('#sAdd')) submit();
    });
    sc.listen(root, 'change', e => { if (e.target.id === 'sMode') modeHint(); });
    sc.listen(root, 'input', e => { if (e.target.id === 'sCron') nextHint(); else if (e.target.id === 'dmEvery') st.every = e.target.value.trim(); });
    sc.on('models-changed', () => fillSelects());
    sc.on('data', w => { if (w === 'schedule') draw(); else if (w === 'projects' || w === 'models') fillSelects(); });
    fillSelects(); draw(); modeHint(); nextHint(); if (S().logs.length) showLog(S().logs[0].job); if (SL.data) SL.data.forPage('schedule', { loud: true });
  } });
})(SL);
