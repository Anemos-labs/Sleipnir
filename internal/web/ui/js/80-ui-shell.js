/* 80-ui-shell.js: the persistent chrome (SL.ui.shell): the sessions sidebar, the header of the main column (the session, its goal,
 * what it spent, how many child agents work), the banners (a replay with its controls, a recorded session, a snapshot that did not
 * load, a question while a page covers the conversation), the status line under the message box and the permission mode's menu. It is
 * mounted once, under the shell scope, and re-renders from the active session. */
(function (SL) {
  'use strict';
  const U = SL.u, { $, $$, esc, mk, fmtUsd, fmtSpend, planTag, spendOf, mmss } = U, calc = SL.calc;
  const ui = SL.ui = SL.ui || {};
  const ST_WORD = { run: 'running', ask: 'needs you', idle: 'ready', done: 'done', paused: 'paused' };
  /** The pushpin of a pinned session (the server reopens it when it starts). */
  const PIN_ICON = '<svg class="spn" viewBox="0 0 16 16" width="11" height="11" aria-hidden="true"><path d="M9.6 1.4l5 5-1.3.5-2.7 2.7.4 3.1-1.2 1.2-3.1-3.1-3.9 3.9-.7-.7 3.9-3.9-3.1-3.1 1.2-1.2 3.1.4 2.7-2.7z" fill="currentColor"/></svg>';
  ui.pinIcon = PIN_ICON;
  /** "; N tokens at unknown prices are not counted" when some are, else ''. */
  const unpricedNote = n => n > 0 ? '; ' + U.fmtN(n) + ' tokens at unknown prices are not counted' : '';
  /** A turn's model request without an answer for 45 s or more: "waiting for the model (1m 05s)". */
  ui.waitingFor = (A, vt) => { if (!A || A.reqSince == null || A.down || !['think', 'tool', 'edit', 'wait'].includes(A.state)) return ''; const s = vt - A.reqSince; if (s < 45) return ''; const n = Math.floor(s); return 'waiting for the model (' + (n < 60 ? n + 's' : Math.floor(n / 60) + 'm ' + String(n % 60).padStart(2, '0') + 's') + ')'; };

  /** The background jobs of a session (meta.jobs: the server's list, oldest first). */
  const jobsOf = S => (S && S.meta && Array.isArray(S.meta.jobs) ? S.meta.jobs : []);
  const jobName = j => 'Bash · ' + (j.description || j.command || j.id);
  /** A local address a job named, as a link that opens it in a new tab; anything that is not an http(s) address stays text. */
  const jobLink = u => (/^https?:\/\//.test(String(u)) ? '<a class="mono" href="' + esc(u) + '" target="_blank" rel="noopener noreferrer">' + esc(u) + '</a>' : '<span class="mono">' + esc(u) + '</span>');
  /** A job's state as a tag. */
  const jobTag = j => j.kind === 'stray' ? '<span class="tag warm">left running</span>' : j.status === 'running' ? '<span class="tag ok">running</span>' : j.status === 'killed' ? '<span class="tag warm">killed</span>' : '<span class="tag' + (j.exit ? ' err' : '') + '">exited ' + esc(String(j.exit == null ? '' : j.exit)) + '</span>';
  /** The rows of the jobs dialog: the background jobs, running ones first, each with its addresses under it, Output and Stop; then the
   *  strays (processes an agent's finished command left running: `server &` inside an ordinary command), each with its live processes
   *  and Stop. */
  function jobsHtml(S) {
    const all = jobsOf(S), js = all.filter(j => j.kind !== 'stray'), strays = all.filter(j => j.kind === 'stray');
    if (!all.length) return '<p class="stubnote">No background jobs. An agent starts one with <span class="mono">bash</span> and <span class="mono">run_in_background</span>: a dev server, a watcher, a long test run. When its output names a local address (<span class="mono">http://localhost:5173/</span>), the address shows here to open. A process an agent’s command leaves running (<span class="mono">server &amp;</span>) shows here too, to stop.</p>';
    const order = js.filter(j => j.status === 'running').concat(js.filter(j => j.status !== 'running'));
    const agent = j => '<td style="color:' + U.agCol(String(j.agent).replace(/[^A-Za-z0-9_-]/g, '_')) + ';font-weight:700">' + esc(j.agent) + '</td>';
    let h = '';
    if (order.length) h += '<h3 class="lab jh">background jobs <span class="dim">' + order.filter(j => j.status === 'running').length + ' running · ' + order.filter(j => j.status !== 'running').length + ' ended</span></h3><table class="tbl jobs"><thead><tr><th>job</th><th>agent</th><th>state</th><th></th></tr></thead><tbody>' + order.map(j => '<tr><td class="jobname"><strong>' + esc(jobName(j)) + '</strong><small class="mono dim">' + esc(j.id) + (j.description ? ' · ' + esc(j.command) : '') + '</small></td>' + agent(j) + '<td>' + jobTag(j) + '</td><td class="r nowrap"><button class="btn sm" type="button" data-joblog="' + esc(j.id) + '">Output</button>' + (j.status === 'running' ? ' <button class="btn sm" type="button" data-stopjob="' + esc(j.id) + '">Stop</button>' : '') + '</td></tr>' +
      (j.urls && j.urls.length ? '<tr class="jurls"><td colspan="4">' + j.urls.map(jobLink).join(' · ') + '</td></tr>' : '')).join('') + '</tbody></table>';
    if (strays.length) h += '<h3 class="lab jh">left running by finished commands <span class="dim">' + strays.length + ' process group' + (strays.length === 1 ? '' : 's') + ': ended when the agent’s run ends, or stop one now</span></h3><table class="tbl jobs strays"><thead><tr><th>group</th><th>agent</th><th>command</th><th>state</th><th></th></tr></thead><tbody>' + strays.map(j => '<tr><td class="mono bright">' + esc(j.id) + '</td>' + agent(j) + '<td class="mono">' + esc(j.command) + '</td><td>' + jobTag(j) + '</td><td class="r"><button class="btn sm" type="button" data-stopjob="' + esc(j.id) + '">Stop</button></td></tr>' +
      (j.procs && j.procs.length ? '<tr class="jurls"><td></td><td colspan="4">' + j.procs.map(p => '<div class="jproc mono"><span class="dim">pid ' + esc(String(p.pid)) + '</span> ' + esc(p.cmd) + '</div>').join('') + '</td></tr>' : '')).join('') + '</tbody></table>';
    return h;
  }
  /** The jobs dialog (the status bar's chip, /jobs): the session's background jobs and strays, live, with their addresses to open,
   *  a job's output (/jobs log ID) and Stop. */
  ui.jobs = {
    html: jobsHtml,
    open() {
      const S0 = SL.sessions.active; if (!S0) return;
      ui.modal({ title: 'Background jobs', kicker: '/jobs', desc: 'what the agents left running', wide: true, body: '<div class="jobsb">' + jobsHtml(S0) + '</div><div class="joblog" hidden><div class="tdl"><h3 class="lab">output of <span class="mono jlid"></span></h3><button class="btn sm" type="button" data-jlre>Refresh</button><button class="btn sm" type="button" data-jlx>Hide</button></div><pre class="tdpre"></pre></div>',
        onMount(b, scm) {
          const box = $('.jobsb', b), lg = $('.joblog', b); let last = box.innerHTML, cur = '';
          scm.update(S => { if (!S) return; const h = jobsHtml(S); if (h !== last) { last = h; box.innerHTML = h; } });
          const showLog = id => {
            cur = id; lg.hidden = false; $('.jlid', lg).textContent = jobName(jobsOf(S0).find(j => j.id === id) || { id }); const pre = $('pre', lg); if (!pre.textContent) pre.textContent = 'reading…';
            const r = SL.act.command('/jobs log ' + id); if (r && r.ok === false) { pre.textContent = r.why || 'the output could not be read'; return; }
            r.done.then(x => { if (!scm.alive || cur !== id) return; const near = pre.scrollHeight - pre.scrollTop - pre.clientHeight < 40; pre.textContent = x.ok ? String((x.data && x.data.output) || '').replace(/\s+$/, '') || '(no output yet)' : x.message || 'the output could not be read'; if (near) pre.scrollTop = pre.scrollHeight; });
          };
          scm.listen(b, 'click', e => {
            const lb = e.target.closest('[data-joblog]'); if (lb) { $('pre', lg).textContent = ''; showLog(lb.dataset.joblog); return; }
            if (e.target.closest('[data-jlre]')) { if (cur) showLog(cur); return; }
            if (e.target.closest('[data-jlx]')) { cur = ''; lg.hidden = true; return; }
            const btn = e.target.closest('[data-stopjob]'); if (!btn) return; const id = btn.dataset.stopjob; btn.disabled = true;
            const r = SL.act.command('/jobs stop ' + id); if (r && r.ok === false) { btn.disabled = false; if (r.why) ui.toast(r.why, 'warm'); return; }
            r.done.then(x => { if (!x.ok) { btn.disabled = false; ui.toast(x.message || 'the job could not be stopped', 'warm'); return; } const out = String((x.data && x.data.output) || '').trim(); ui.toast(out || 'stopped ' + id, /^stopped/.test(out) ? 'ok' : 'warm'); });
          });
        } });
    }
  };

  function mount(sc) {
    const H = { txt: {} };
    const txt = (key, el, v) => { if (el && H.txt[key] !== v) { H.txt[key] = v; el.textContent = v; } };
    const app = $('#app');

    /* ---- the header: the session's name and goal, what it spent, how many agents work ---- */
    sc.update((S, m) => {
      if (!S || !m) return; const c = calc.totals(m), meta = S.meta;
      const goalText = meta.goalText || (m.goal.state !== 'cleared' && m.goal.objective) || '', gst = goalText ? (m.goal.state === 'met' || m.goal.state === 'paused' ? m.goal.state : 'active') : 'none';
      txt('name', $('#topName'), S.placeholder ? 'Sleipnir' : S.name);
      const gb = $('#goalBtn'); gb.dataset.goal = gst; gb.hidden = S.placeholder;
      txt('goalT', $('#goalT'), goalText ? (gst === 'met' ? 'Goal met: ' : gst === 'paused' ? 'Paused: ' : '') + goalText : 'No goal');
      gb.title = goalText ? 'The goal (' + (gst === 'met' ? 'met' : gst) + '): ' + goalText + '. Opens the goal and its plan.' : 'No goal yet: talk with the agent, or type /goal to give it one. Opens the goal sheet.';
      /* what it spent against its budget; a plan's usage fills no budget */
      const only = U.planOnly(c), b = meta.budget, nA = calc.active(m), kids = calc.children(m).length;
      const bud = '<button type="button" class="tm-bud linkbtn" id="costBtn" aria-haspopup="dialog" aria-label="What this session spent: ' + esc(fmtSpend(c, 2)) + '. Opens the cost and the cache" title="' + esc(c.plan ? fmtSpend(c, 4) + ' ' + U.PLAN_HELP : fmtUsd(c.cost, 4) + ' at list prices' + unpricedNote(c.unpriced)) + (b && !only ? ', of a ' + fmtUsd(b, 2) + ' budget (--budget-usd)' : '') + '"><b>' + esc(fmtSpend(c, 2)) + '</b>' + planTag(c) + (b && !only ? '<span class="gauge" role="img" aria-label="budget used: ' + Math.round(U.budgetPct(c, b)) + '%"><i style="width:' + Math.max(2, U.budgetPct(c, b)) + '%"></i></span>' : '') + '</button>';
      const act = kids ? '<button type="button" class="tm-act linkbtn" data-panel-go="agents" title="the child agents: ' + kids + ' started, ' + nA + ' at work now (ctrl+g)">' + (nA ? '<svg class="spin" viewBox="0 0 16 16" width="13" height="13" aria-hidden="true"><circle cx="8" cy="8" r="5.5" fill="none" stroke="currentColor" stroke-opacity=".25" stroke-width="1.8"/><path d="M8 2.5a5.5 5.5 0 0 1 5.5 5.5" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round"/></svg>' + nA + ' of ' + kids + ' agents at work' : kids + ' agent' + (kids === 1 ? '' : 's')) + '</button>' : '';
      const slow = m.order.some(id => m.ag[id].down) ? '<span class="warm" title="requests per minute ' + (m.rpm || 0) + ', refused (429) ' + (m.r429 || 0) + ', retries ' + (m.retries || 0) + '">' + (m.order.some(id => m.ag[id].down && /429/.test(m.ag[id].down.why)) ? 'rate limited' : 'retrying') + '</span>' : '';
      /* a session that asks nothing says so in the header, also while a page covers the message box and its mode button */
      const mo = meta.mode === 'bypass' || meta.mode === 'yolo' ? '<span class="tm-mode" title="permission mode ' + meta.mode + ': ' + (meta.mode === 'yolo' ? 'it asks nothing at all' : 'it asks nothing, except about the very dangerous') + '; deny rules, guarded paths and the publishing limits still apply">' + meta.mode + '</span>' : '';
      const tm = S.placeholder ? '' : slow + act + mo + bud, te = $('#topMeta'); if (te._h !== tm) { te._h = tm; te.innerHTML = tm; }
      /* the banners: a snapshot that did not load, a replay (with its controls), a recorded session */
      const cut = S.truncated ? '<span class="warm">showing the first ' + U.fmtN(S.truncated) + ' events: the log has more</span>' : '', bn = $('#banner');
      let bh = '';
      if (S.loading) { const sec = Math.max(0, Math.ceil((S.loading.next - Date.now()) / 1000)); bh = '<b>Not loaded</b><span class="warm">could not load ' + esc(S.name) + ': ' + (sec ? 'retrying in ' + sec + ' s' : 'retrying') + '</span><span class="dim">' + esc(S.loading.why) + '</span>'; }
      else if (S.replay) bh = replayHtml(S) + cut;
      else if (S.recorded) bh = '<b>' + (S.follow ? 'Watching' : 'Recorded') + '</b><span class="dim">' + (S.follow ? esc(S.sid) + ' · read-only · the run belongs to another process' : esc(S.sid) + ' · a recorded session, read-only') + '</span>' + cut + '<span class="sp"></span>' + (S.follow ? '' : '<button class="btn sm" type="button" data-act="replay">Replay</button><button class="btn sm pri" type="button" data-act="resume">Resume</button>');
      bn.hidden = !bh; bn.classList.toggle('warn', !!S.loading); if (bn._h !== bh) { bn._h = bh; bn.innerHTML = bh; }
      const q = calc.openQuestion(S.wm), qb = $('#qBanner');   /* questions come from the world model: a replay never hides one */
      qb.hidden = !q; if (q) $('#qBannerT').textContent = (q.agent === 'main' ? 'The main agent' : q.agent) + ' asks: ' + q.cmd;
      renderSide(); renderFooter(S, m); paintMode(S);
      paintEff(S);
    });
    /** The replay bar: where the playhead is, play or pause, back and forward, the speed, a slider to seek, and Go live. */
    function replayHtml(S) {
      const r = S.replay, playing = r && r.playing;
      return '<b>Replay</b><div class="rp-ctl"><button class="btn sm" type="button" data-rp="home" aria-label="To the start">⏮</button><button class="btn sm" type="button" data-rp="back" aria-label="Back 10 seconds">−10 s</button><button class="btn sm" type="button" data-rp="play">' + (playing ? 'Pause' : 'Play') + '</button><button class="btn sm" type="button" data-rp="fwd" aria-label="Forward 10 seconds">+10 s</button>' +
        '<span class="seg" role="group" aria-label="Speed">' + [1, 2, 4, 8].map(x => '<button type="button" data-sp="' + x + '" aria-pressed="' + (r && r.speed === x) + '">' + x + '×</button>').join('') + '</span></div>' +
        '<input type="range" min="0" max="' + Math.max(1, Math.round(S.wt)) + '" step="1" value="' + Math.round(S.vt) + '" data-rp="seek" aria-label="Seek in the recording"><span class="num" data-rpt>' + mmss(S.vt) + ' / ' + mmss(S.wt) + '</span><span class="sp"></span>' +
        (S.recorded ? '<span class="dim">' + esc(S.sid) + ' · read-only</span>' + (S.follow ? '' : '<button class="btn sm pri" type="button" data-act="resume">Resume</button>') : '<button class="btn sm pri" type="button" data-act="live">Go live</button>');
    }
    sc.frame((dt, vt, S) => { if (!S || !S.replay) return; const t = $('[data-rpt]'), sl = $('[data-rp="seek"]'); if (t) txt('rpt', t, mmss(vt) + ' / ' + mmss(S.wt)); if (sl && document.activeElement !== sl) sl.value = String(Math.round(vt)); });
    sc.listen($('#banner'), 'click', e => {
      const S = SL.sessions.active; if (!S) return; const a = e.target.closest('[data-act]'), rp = e.target.closest('[data-rp]'), sp = e.target.closest('[data-sp]');
      if (a && a.dataset.act === 'live') { S.goLive(); S.touch(); return; }
      if (a && a.dataset.act === 'resume') { resumeRecorded(S.sid); return; }
      if (a && a.dataset.act === 'replay') { S.seek(0, true); S.touch(); return; }
      if (sp) { if (!S.replay) S.seek(S.vt, true); S.replay.speed = +sp.dataset.sp; S.replay.playing = true; S.touch(); return; }
      if (!rp || rp.dataset.rp === 'seek') return; const k = rp.dataset.rp;
      if (k === 'home') S.seek(0, false); else if (k === 'back') S.seek(Math.max(0, S.vt - 10), S.replay ? S.replay.playing : false); else if (k === 'fwd') S.seek(S.vt + 10, S.replay ? S.replay.playing : false);
      else if (k === 'play') { if (!S.replay) S.seek(S.vt, true); else S.replay.playing = !S.replay.playing; }
      S.touch();
    });
    /** Resume a recorded session as it ran (no New session dialog); the action's own fallback opens the dialog when it cannot be. */
    function resumeRecorded(sid) {
      const r = SL.act.resumeSession(sid); if (r && r.ok === false) ui.toast(r.why || 'that session cannot be resumed', 'warm');
    }
    sc.listen($('#banner'), 'input', e => { const sl = e.target.closest('[data-rp="seek"]'); if (!sl) return; const S = SL.sessions.active; S.seek(+sl.value, false); S.touch(); });
    sc.listen($('#goalBtn'), 'click', () => ui.sheets.goal());
    sc.listen($('#brand'), 'click', e => { e.preventDefault(); SL.views.show('chat'); });
    sc.listen($('#topMeta'), 'click', e => { if (e.target.closest('[data-panel-go]') && ui.panel) ui.panel.show('agents'); });
    sc.listen($('#qBanner'), 'click', () => { SL.views.show('chat'); sc.timeout(() => { const st = $('#qSlot .qstrip'); if (st) st.focus({ preventScroll: false }); }, 30); });
    sc.listen($('#topBack'), 'click', () => SL.views.show('chat'));
    sc.listen($('#sOpt'), 'click', e => ui.sessionMenu(e.currentTarget));

    /* ---- the sidebar: the sessions this server runs, then the recorded ones; Needs you, the spend of all, the connection ---- */
    const list = $('#sessList');
    /** The folder a session row names: the folder's own name, with the one above it when another session's folder has the same
     *  name (two sessions are told apart by where they work); nothing when the session is named after its folder and no other
     *  session works in a folder of that name (the name says it already). */
    function folderOf(S, live) {
      const seg = p => String(p || '').split('/').filter(Boolean), mine = seg(S.meta.cwd), base = mine[mine.length - 1] || '';
      if (!base) return '';
      const clash = live.some(o => o !== S && seg(o.meta.cwd).pop() === base);
      if (clash) return mine.length > 1 ? mine[mine.length - 2] + '/' + base : base;
      return S.name === base ? '' : base;
    }
    /** What run a session was started for (research, scan or pentest: the server says), else ''. */
    const KIND_WORD = { research: 'research', scan: 'scan', pentest: 'pentest' };
    const kindOf = S => (ui.sessionKind ? ui.sessionKind.get(S.id) : '') || '';
    function sessRow(S, sel, nq, live) {
      const st = S.state(), sub = S.placeholder ? '' : folderOf(S, live || []);
      return '<div class="stabw' + (sel ? ' sel' : '') + '" role="presentation" data-state="' + st + '"><button class="stab" type="button" data-sid="' + esc(S.id) + '" aria-current="' + (sel ? 'page' : 'false') + '" data-state="' + st + '" title="' + esc(S.name + ' · ' + S.meta.cwd + ' · ' + ST_WORD[st] + (st === 'paused' && S.wm && S.wm.goal && S.wm.goal.paused ? ': ' + S.wm.goal.paused + ' (/goal resume goes on)' : '') + (S.meta.headless && !S.recorded ? ' · headless job: nobody can answer' : '') + (S.pinned ? ' · pinned: sleipnir web reopens it when it starts' : '') + ' (double-click to rename, middle-click to close)') + '">' +
        '<span class="sdot" aria-hidden="true"></span><span class="stx-t"><span class="sn">' + (KIND_WORD[kindOf(S)] ? '<span class="skind" data-kind="' + kindOf(S) + '" title="a ' + KIND_WORD[kindOf(S)] + ' session">' + KIND_WORD[kindOf(S)] + '</span>' : '') + esc(S.name) + '</span>' + (S.placeholder ? '' : '<span class="ssub">' + (sub ? '<span class="sfold" title="' + esc(S.meta.cwd) + '">' + esc(sub) + '</span> · ' : '') + esc(ST_WORD[st]) + '</span>') + '</span>' + (S.pinned ? PIN_ICON : '') +
        (S.meta.mode === 'bypass' || S.meta.mode === 'yolo' ? '<span class="dgm" title="' + esc(S.meta.mode) + ' mode: this session does not ask before it acts">⚠<span class="sr"> ' + esc(S.meta.mode) + ' mode</span></span>' : '') +
        (nq ? '<span class="nb" title="a question waits for you">' + nq + '</span>' : '') + '<span class="sr">' + ST_WORD[st] + (nq ? ', ' + nq + ' question' + (nq > 1 ? 's' : '') + ' waiting' : '') + '</span></button>' +
        (S.placeholder ? '' : '<button class="stx" type="button" data-close="' + esc(S.id) + '" aria-label="Close ' + esc(S.name) + '" title="Close this session…"><svg viewBox="0 0 16 16" width="12" height="12" aria-hidden="true"><path d="M4 4l8 8M12 4l-8 8" stroke="currentColor" stroke-width="1.6" stroke-linecap="round"/></svg></button>') + '</div>';
    }
    function sideHtml() {
      const act = SL.sessions.active, nd = SL.sessions.needs(), live = SL.sessions.list.filter(S => !S.placeholder);
      let h = '<div class="side-sec">Sessions</div>' + (live.length ? live.map(S => sessRow(S, S === act, nd.filter(x => x.S === S).reduce((n, x) => n + (x.waiting || 1), 0), live)).join('') : '<p class="stubnote" style="padding:2px 10px">No session runs.</p>');
      const open = new Set(SL.sessions.list.map(S => S.sid)), rec = (SL.sessions.recorded || []).filter(r => r && !open.has(r.id)).slice(0, 6);
      if (rec.length) h += '<div class="side-sec">Recent</div><div class="side-rec">' + rec.map(r => '<div class="stabw"><button class="stab" type="button" data-rec="' + esc(r.id) + '" title="' + esc((r.name || r.first || r.id) + ' · ' + (r.cwd || '') + ': open it read-only, to replay or resume') + '"><span class="sdot" aria-hidden="true"></span><span class="stx-t"><span class="sn">' + esc(r.name || U.clip1(r.first, 60) || r.id) + '</span><span class="ssub">' + esc([(r.cwd || '').split('/').filter(Boolean).pop(), r.lastWritten ? ago(r.lastWritten) : ''].filter(Boolean).join(' · ')) + '</span></span></button></div>').join('') + '</div>';
      h += '<button type="button" class="side-more" data-more-rec title="every live and recorded session: resume, replay, prune">All sessions…</button>';
      return h;
    }
    const ago = ms => { const s = Math.max(0, (Date.now() - ms) / 1000); return s < 3600 ? Math.max(1, Math.round(s / 60)) + ' min ago' : s < 86400 ? Math.round(s / 3600) + ' h ago' : Math.round(s / 86400) + ' d ago'; };
    function renderSide() {
      paintVer();
      const nd = SL.sessions.needs(), sig = SL.sessions.list.map(S => S.id + S.name + S.state() + S.meta.mode + (S.pinned ? 'p' : '') + S.meta.cwd).join('|') + '#' + (SL.sessions.active && SL.sessions.active.id) + '#' + nd.map(x => x.S.id + x.q.id + ':' + x.waiting).join(',') + '#' + (SL.sessions.recorded || []).length + '#' + Math.floor(Date.now() / 60000);
      if (list._sig !== sig) { list._sig = sig; const fx = document.activeElement && list.contains(document.activeElement) ? document.activeElement.dataset.sid : null; list.innerHTML = sideHtml(); if (fx) { const b = list.querySelector('[data-sid="' + CSS.escape(fx) + '"]'); if (b) b.focus({ preventScroll: true }); } }
      /* Needs you: how many questions wait in every session, and how long the oldest has */
      const nq = nd.reduce((n, x) => n + (x.waiting || 1), 0), ib = $('#sInbox'), ih = nq ? '<span class="nyq" aria-hidden="true">?</span><span>Needs you · ' + nq + '</span><span class="nyage num" data-needage></span>' : '';
      /* while the sidebar is folded (always, on a phone) its button counts the questions of the other sessions: they are seen nowhere else */
      const act = SL.sessions.active, nqo = nd.filter(x => x.S !== act).reduce((n, x) => n + (x.waiting || 1), 0), sb = $('#sideBadge');
      sb.hidden = !nqo; sb.textContent = nqo ? String(nqo) : ''; $('#sideOpen').setAttribute('aria-label', 'Show the sidebar' + (nqo ? ': ' + nqo + (nqo === 1 ? ' question waits' : ' questions wait') + ' in other sessions' : ''));
      ib.hidden = !nq; if (ib._h !== ih) { ib._h = ih; ib.innerHTML = ih; ib.setAttribute('aria-label', nq + (nq === 1 ? ' question waits' : ' questions wait') + ' for you: open the oldest'); ib.title = 'open the question that has waited longest (switches to its session)'; if (ui.approvals && ui.approvals.paintAges) ui.approvals.paintAges(); }
      /* the spend of every session, beside a second one */
      const n = SL.sessions.list.filter(S => !S.placeholder).length, gb = $('#sBud'); gb.hidden = n < 2;
      if (n > 1) { const { spent, cap, plans, carried } = calc.pageSpend(SL.sessions.list); const h = '<button type="button" class="linkbtn" id="sBudBtn" style="color:inherit;text-decoration:none" aria-haspopup="dialog" title="spent by every session this page runs, each against its own budget' + (cap ? '; ' + esc(fmtUsd(cap, 2)) + ' is the sum of their budgets' : '') + (carried > 0 ? '; a fork counts from where it was forked, so what it carried from its source is counted once' : '') + '">' + n + ' sessions spent <b data-gbud>' + esc(fmtSpend({ cost: spent, plan: plans }, 2)) + '</b>' + (cap ? ' of ' + esc(fmtUsd(cap, 2)) + ' <span class="dim">budgets</span>' : '') + '</button>'; if (gb._h !== h) { gb._h = h; gb.innerHTML = h; } }
      paintConn();
    }
    /** The connection line: connected (the address in its tooltip), or reconnecting, disconnected (warm); a newer release when there is one. */
    function paintConn() {
      const L = SL.live, st = L.state, up = st === 'open' || st === 'connecting', c = $('#conn'), upd = SL.live.hello && SL.live.hello.update;
      const h = '<span class="on" aria-hidden="true"></span><span class="cx">' + (up ? 'Connected' : st === 'down' ? (L.stopped ? 'The server stopped' : 'Disconnected') : 'Reconnecting…') + '</span>' + (upd && upd.latest && upd.latest !== upd.current ? '<button class="tag ok upd" type="button" id="sUpd" title="' + esc(upd.notice || 'a newer release is out: sleipnir update installs it') + '">' + esc(upd.latest) + ' is out</button>' : '');
      c.classList.toggle('down', !up); if (c._h !== h) { c._h = h; c.innerHTML = h; }
      c.title = up ? 'connected to the Sleipnir server at ' + L.addr + ': served from loopback, with a launch token held in this tab' : st === 'down' ? 'the server at ' + L.addr + ' is gone: ' + (L.why || 'it stopped') + '; the page tries again every 2 s' : 'the stream from ' + L.addr + ' is down; the page reconnects by itself';
    }
    sc.on('conn', () => paintConn());
    /** The version beside the name: the short label (v0.2.28), the full build in its tooltip (hello.server). */
    function paintVer() { const v = $('#brandVer'), sv = SL.live.hello && SL.live.hello.server; if (!v || !sv) return; const t = sv.label || sv.version || ''; if (v.textContent !== t) { v.textContent = t; v.title = 'sleipnir ' + (sv.build || sv.version || ''); } }
    sc.on('sessions-changed', () => { list._sig = ''; renderSide(); }); sc.on('needs-changed', () => { list._sig = ''; renderSide(); }); sc.on('activated', () => { list._sig = ''; renderSide(); });
    sc.on('recorded-changed', () => { list._sig = ''; renderSide(); });
    sc.interval(() => { if (!document.hidden) { list._sig = ''; renderSide(); } }, 60000);
    /* a tab that did not load counts down to its next try: the banner is drawn again each second while it waits */
    sc.interval(() => { const S = SL.sessions.active; if (S && S.loading && !document.hidden) SL.loop.dirty = true; }, 1000);
    if (SL.data && SL.data.load) SL.data.load('recorded');
    /** The Close confirm. */
    ui.closeSessionAsk = S => { if (S.placeholder) return;
      ui.confirm({ title: 'Close the session', text: 'Close <b>' + esc(S.name) + '</b>? Its agents stop and it leaves the sidebar. The recorded log stays on disk and can be resumed.' + (S.pinned ? ' It is pinned: closing it unpins it, so it does not open again when the server starts.' : ''), detail: SL.sessions.list.length < 2 && !S.recorded ? '<span class="warm">This is the last session: it cannot be closed. Start another first.</span>' : (SL.calc.openQuestion(S.wm) ? '<span class="warm">A question is still open in this session; closing it refuses the command.</span>' : ''), ok: 'Close it', danger: true, run: () => { const r = SL.act.closeSession(S.id); if (r && r.ok === false) { ui.toast(r.why || 'the last session cannot be closed: start another first', 'warm'); return; }
        if (r && r.done) r.done.then(res => { if (!res || !res.ok) return; const ig = res.data && res.data.integration; if (ig && typeof ig === 'object' && ig.message) ui.toast(ig.message + (ig.applied === false && ig.hint ? ' (' + ig.hint + ')' : ''), ig.applied === false ? 'err' : 'ok'); else if (typeof ig === 'string' && ig) ui.toast(ig, / \(.*\)$/.test(ig) ? 'err' : 'ok'); else ui.toast('closed ' + S.name); }); } }); };
    sc.listen($('#side'), 'click', e => {
      const x = e.target.closest('[data-close]'); if (x) { const S = SL.sessions.get(x.dataset.close); if (S) ui.closeSessionAsk(S); return; }
      const t = e.target.closest('[data-sid]'); if (t) { SL.act.switchSession(t.dataset.sid); if (SL.views.current && SL.views.current.name !== 'chat') SL.views.show('chat'); if (ui.nav && ui.nav.closeSide) ui.nav.closeSide(); return; }
      const rc = e.target.closest('[data-rec]'); if (rc) { const r = SL.act.openRecorded(rc.dataset.rec); if (r && r.ok === false) ui.toast(r.why, 'warm'); if (ui.nav && ui.nav.closeSide) ui.nav.closeSide(); return; }
      if (e.target.closest('[data-more-rec]')) { SL.views.show('sessions'); return; }
      if (e.target.closest('#sUpd')) { if (ui.openCommand) ui.openCommand(['update']); else SL.views.show('tools'); return; }
      if (e.target.closest('#sNew')) ui.dialogs.newSession(); else if (e.target.closest('#sRes')) ui.dialogs.resume(); else if (e.target.closest('#sSearch')) SL.palette.open(''); else if (e.target.closest('#sInbox')) ui.approvals.goto(); else if (e.target.closest('#sBudBtn')) budgetPop(e.target.closest('#sBudBtn'));
    });
    sc.listen(list, 'dblclick', e => { const t = e.target.closest('[data-sid]'); if (t) { const S = SL.sessions.get(t.dataset.sid); if (S) ui.dialogs.rename(S); } });
    sc.listen(list, 'auxclick', e => { if (e.button !== 1) return; const t = e.target.closest('[data-sid]'); if (t) { e.preventDefault(); const S = SL.sessions.get(t.dataset.sid); if (S) ui.closeSessionAsk(S); } });
    sc.listen(list, 'keydown', e => {
      const bs = $$('.stab[data-sid]', list), i = bs.indexOf(document.activeElement);
      if ((e.key === 'ArrowDown' || e.key === 'ArrowUp') && i >= 0) { e.preventDefault(); bs[(i + (e.key === 'ArrowDown' ? 1 : bs.length - 1)) % bs.length].focus(); }
      else if (e.key === 'Home' && i >= 0) { e.preventDefault(); bs[0].focus(); } else if (e.key === 'End' && i >= 0) { e.preventDefault(); bs[bs.length - 1].focus(); }
      else if (e.key === 'F2' && i >= 0) { const S = SL.sessions.get(bs[i].dataset.sid); if (S) ui.dialogs.rename(S); }
      else if (e.key === 'Delete' && i >= 0) { const S = SL.sessions.get(bs[i].dataset.sid); if (S) ui.closeSessionAsk(S); }
    });
    /** What the open session spent, and how much of its prompt the cache served: the header's figure opens it (a tap on a phone). */
    function costPop(btn) {
      const ex = $('.costpop'); if (ex) { ex._off(); return; }
      const S = SL.sessions.active; if (!S || S.placeholder) return; const c = calc.totals(S.wm), b = S.meta.budget, only = U.planOnly(c);
      const row = (k, v) => '<tr><td>' + k + '</td><td class="r num">' + v + '</td></tr>';
      const p = mk('div', { class: 'popover costpop', role: 'dialog', 'aria-label': 'Cost and cache of ' + S.name },
        '<h3 style="margin:2px 4px 8px;font-size:14px">' + esc(S.name) + ': cost and cache</h3><table class="tbl"><tbody>' +
        row('spent', esc(fmtSpend(c, 4)) + planTag(c)) + row('budget', b && !only ? esc(fmtUsd(b, 2)) + ' <span class="dim">(' + Math.round(U.budgetPct(c, b)) + '% used)</span>' : '<span class="dim">' + (only ? 'a plan fills no budget' : 'none') + '</span>') +
        row('tokens', U.fmtK(c.prompt) + ' in · ' + U.fmtK(c.out) + ' out') +
        row('cache hit', c.prompt ? '<b>' + c.hit1 + '%</b> <span class="dim">of the prompt (' + U.fmtK(c.read) + ' of ' + U.fmtK(c.prompt) + ' tokens) read from the cache</span>' : '<span class="dim">no request yet</span>') +
        (c.saved > 0 ? row('saved by the cache', '≈ ' + esc(fmtUsd(c.saved, 3)) + ' <span class="dim">at list price, an estimate</span>') : '') +
        '</tbody></table><div class="row2" style="margin:8px 4px 2px"><button class="btn sm" type="button" data-costgo="budget">Budget and cost by agent</button><button class="btn sm" type="button" data-costgo="cache">The Cache page</button></div>');
      app.appendChild(p); const r = btn.getBoundingClientRect(), ar = app.getBoundingClientRect(); const w = Math.min(400, ar.width - 16); p.style.top = (r.bottom - ar.top + 6) + 'px'; p.style.width = w + 'px'; p.style.left = Math.max(8, Math.min(r.right - ar.left - w, ar.width - w - 8)) + 'px';
      /* the header is drawn again as the figure changes: Esc gives the focus to the button that is there now, not to the one that opened it */
      const cur = () => $('#costBtn') || btn;
      const off = () => { p.remove(); cur().setAttribute('aria-expanded', 'false'); document.removeEventListener('pointerdown', away, true); document.removeEventListener('keydown', esck, true); };
      const away = e => { if (!p.contains(e.target) && !e.target.closest('#costBtn')) off(); }, esck = e => { if (e.key === 'Escape') { e.stopPropagation(); off(); cur().focus(); } };
      p.addEventListener('click', e => { const g = e.target.closest('[data-costgo]'); if (!g) return; off(); if (g.dataset.costgo === 'cache') SL.views.show('cache'); else ui.settingsPage('budget'); });
      document.addEventListener('pointerdown', away, true); document.addEventListener('keydown', esck, true); p._off = off; btn.setAttribute('aria-expanded', 'true'); }
    sc.listen($('#topMeta'), 'click', e => { const b = e.target.closest('#costBtn'); if (b) costPop(b); });
    /** the all-sessions budget: spent against each session's own budget (the budget is per session; this is the sum) */
    function budgetPop(btn) {
      const ex = $('.budpop'); if (ex) { if (ex._off) ex._off(); else ex.remove(); return; }
      const rows = SL.sessions.list.filter(S => !S.placeholder).map(S => { const c = calc.totals(S.wm), b = S.meta.budget, k = spendOf(calc.carried(S.wm, c)); return '<tr><td>' + esc(S.name) + (k > 0 ? '<div class="dim" style="font-size:11px">' + esc(fmtUsd(k, 3)) + ' of it from before the fork</div>' : '') + '</td><td class="r num">' + fmtSpend(c, 3) + planTag(c) + '</td><td class="r dim">' + (b ? 'of ' + fmtUsd(b, 2) : 'no budget') + '</td><td><div class="gauge wide' + (c.plan ? ' plan' : '') + '"><i style="width:' + U.budgetPct(c, b) + '%"></i></div></td></tr>'; }).join('');
      const unp = SL.sessions.list.reduce((s, S) => s + calc.totals(S.wm).unpriced, 0), plans = SL.sessions.list.some(S => calc.totals(S.wm).plan);
      const p = mk('div', { class: 'popover budpop', role: 'dialog', 'aria-label': 'Spend of every session' }, '<h3 style="margin:2px 4px 8px;font-size:14px">Spend of every session</h3><table class="tbl"><tbody>' + rows + '</tbody></table><p class="stubnote" style="margin:8px 4px 2px">Each session has its own budget (--budget-usd); a turn pauses itself at its limit. List prices; the sum is an estimate' + (unp > 0 ? '; ' + U.fmtN(unp) + ' tokens at unknown prices are not counted' : '') + '.' + (SL.sessions.list.some(S => S.wm && S.wm.carried) ? ' A fork’s figure includes what its source spent before the fork; the sum counts that once.' : '') + (plans ? ' A figure marked <span class="plantag">plan</span> is ' + U.PLAN_HELP + '.' : '') + '</p>');
      app.appendChild(p); const r = btn.getBoundingClientRect(), ar = app.getBoundingClientRect(); p.style.bottom = (ar.bottom - r.top + 6) + 'px'; p.style.left = Math.max(8, r.left - ar.left) + 'px'; p.style.width = 'min(440px,calc(100vw - 16px))';
      const off = () => { p.remove(); document.removeEventListener('pointerdown', away, true); document.removeEventListener('keydown', esck, true); };
      const away = e => { if (!p.contains(e.target) && !e.target.closest('#sBudBtn')) off(); }, esck = e => { if (e.key === 'Escape') { e.stopPropagation(); off(); btn.focus(); } };
      document.addEventListener('pointerdown', away, true); document.addEventListener('keydown', esck, true); p._off = off; }

    /* ---- the status line under the message box: what the main agent does, the tokens, the background jobs; the model ---- */
    function renderFooter(S, m) {
      const mg = m.ag.main, c = calc.totals(m), q = calc.openQuestion(S.wm), slow = ui.waitingFor(mg, S.vt), sg = ui.SG && ui.SG[mg.state] ? ui.SG[mg.state][1] : mg.state;
      const word = S.placeholder ? 'no session' : m.goal.state === 'met' ? 'goal met' : q ? (q.agent === 'main' ? 'the main agent' : q.agent) + ' waits for your answer' : S.replay ? 'replay' : slow ? slow : (mg.state === 'idle' ? (calc.turnRunning(m) ? 'working' : 'ready') : (mg.doing || sg));
      const col = m.goal.state === 'met' ? 'var(--ok)' : q ? 'var(--warm)' : mg.state !== 'idle' ? 'var(--accent)' : 'var(--faint)', sl = $('#statusLine');
      const h = '<span class="dot" style="--c:' + col + '"></span><span>' + esc(word) + '</span>' + (c.prompt || c.out ? '<span class="tok" title="tokens of every agent of the session: sent to the model (input), the share of it the cache served, and written by it (output)">tokens <b class="num">' + U.fmtK(c.prompt) + '</b> in' + (c.prompt ? ' <span class="tokc">(' + c.pct + '% cached)</span>' : '') + ' · <b class="num">' + U.fmtK(c.out) + '</b> out</span>' : '') + (m.goal.state === 'met' && !S.readOnly ? '<button class="btn sm" type="button" data-act="again">Run it again</button>' : '') + jobsChip(S);
      if (sl._h !== h) { sl._h = h; sl.innerHTML = h; }
      footModel(S);
    }
    /**
     * The model under the message box: a menu of the catalogue's models with the session's chosen, so the model changes on the spot
     * (as /model does). A session that cannot change (a recorded one, a read-only one) shows it without the choice, by the same name.
     */
    function footModel(S) {
      const el = $('#footModel'), cur = S.placeholder ? '' : S.meta.model || '', refs = (SL.D.models || []).map(x => x.ref), fixed = !!(S.recorded || S.readOnly);
      const sig = S.id + '|' + S.sid + '|' + cur + '|' + fixed + '|' + (SL.G ? SL.G.ver : 0) + '|' + refs.join(',');
      if (H.txt.fm === sig) return; H.txt.fm = sig;
      el.hidden = !cur; if (!cur) { el.innerHTML = ''; return; }
      el.innerHTML = fixed ? '<option value="' + esc(cur) + '" title="' + esc(cur) + '" selected>' + esc(U.shortName(cur)) + '</option>' : U.modelOptions(refs, cur); el.value = cur; el.disabled = fixed;
      el.title = cur + ' · session ' + S.sid + (fixed ? '' : ' · choose another model');
    }
    /* a choice always goes to the server, even of the session's own model: a switch chosen during a turn waits behind it (the
       session's model is still the old one), and choosing the old one again is what takes it back */
    sc.listen($('#footModel'), 'change', e => {
      const el = e.target, S = SL.sessions.active, ref = el.value, back = () => { H.txt.fm = ''; const A = SL.sessions.active; if (A) footModel(A); };
      if (!S || !ref) return;
      const r = SL.act.setModel(ref);
      if (r && r.ok === false) { if (r.why) ui.toast(r.why, 'warm'); back(); return; }
      if (r && r.done) r.done.then(x => { if (x && x.ok) ui.toast((x.data || {}).restarted ? 'the session starts again on ' + ref : 'model: ' + ref + ' (the conversation carries over)', 'ok'); else back(); });
      el.blur(); $('#input') && $('#input').focus();
    });
    sc.listen($('#statusLine'), 'click', e => { if (e.target.closest('[data-act="again"]')) { const r = SL.act.restart([]); if (r && r.ok === false) ui.toast(r.why, 'warm'); } else if (e.target.closest('[data-act="jobs"]')) ui.jobs.open(); });
    /** The status line's chip of the background jobs that run (a dev server, a watcher): how many, and how many serve a local address. */
    function jobsChip(S) {
      const all = jobsOf(S); if (!all.length) return '';
      const run = all.filter(j => j.kind !== 'stray' && j.status === 'running'), strays = all.length - all.filter(j => j.kind !== 'stray').length;
      const srv = run.filter(j => j.urls && j.urls.length).length, parts = [];
      if (srv) parts.push(srv + ' serving'); if (run.length > srv) parts.push((run.length - srv) + ' job' + (run.length - srv === 1 ? '' : 's')); if (strays) parts.push(strays + ' stray');
      if (!parts.length) parts.push(all.length + ' ended job' + (all.length === 1 ? '' : 's'));
      return '<button class="btn sm jobchip' + (strays ? ' stray' : run.length ? '' : ' idle') + '" type="button" data-act="jobs" title="the background jobs the agents started and the processes their commands left running: their output, open them, or stop one (/jobs)">' + parts.join(' · ') + '</button>';
    }

    /* ---- the permission mode of the message box: a dropdown. The button only opens the menu; a mode changes when an item is picked
       (or by shift+tab in the message box, which steps default, accept-edits, plan) ---- */
    const mBtn = $('#modeBtn');
    function paintMode(S) { const d = S.meta.mode === 'bypass' || S.meta.mode === 'yolo'; txt('mode', $('#modeTxt'), S.meta.mode === 'default' ? 'Permissions' : (d ? '⚠ ' : '') + S.meta.mode); mBtn.classList.toggle('danger', d); mBtn.setAttribute('aria-label', 'Permissions: ' + S.meta.mode + (d ? ' (dangerous)' : '') + '. Opens a menu.'); mBtn.title = 'Permissions: ' + S.meta.mode + '. Opens a menu; nothing changes until you pick one. shift+tab in the message box cycles default, accept-edits, plan.'; }
    const MODE_MENU = ['default', 'accept-edits', 'plan'];
    /** Open or close the mode menu above the button. Esc, a click outside or Tab closes it; a pick applies and closes it. */
    ui.modeMenu = {
      isOpen: () => !!$('#modeMenu'),
      close(refocus) { const p = $('#modeMenu'); if (p && p._off) p._off(refocus); },
      toggle() {
        const old = $('#modeMenu'); if (old) { old._off(true); return; }
        const S = SL.sessions.active, app = $('#app'), cur = S.meta.mode, dng = cur === 'bypass' || cur === 'yolo';
        const p = mk('div', { class: 'popover modemenu', id: 'modeMenu', role: 'menu', 'aria-label': 'Permission mode' },
          MODE_MENU.map(id => '<button role="menuitemradio" type="button" data-mode="' + id + '" aria-checked="' + (cur === id) + '" tabindex="-1"><i class="ck" aria-hidden="true">' + (cur === id ? '✓' : '') + '</i><span class="mn">' + id + '</span><span class="md">' + esc(SL.D.modes.find(x => x.id === id).desc) + '</span></button>').join('') +
          '<hr role="separator"><button role="menuitem" type="button" class="dngi" data-dangerous tabindex="-1"><i class="ck" aria-hidden="true">' + (dng ? '⚠' : '') + '</i><span class="mn">Dangerous modes…</span><span class="md">' + (dng ? esc(cur) + ' is on now. ' : '') + 'bypass and yolo: set by typing the name to confirm</span></button>');
        app.appendChild(p); mBtn.setAttribute('aria-expanded', 'true');
        const r = mBtn.getBoundingClientRect(), ar = app.getBoundingClientRect(), w = Math.min(p.offsetWidth || 300, ar.width - 16);
        p.style.bottom = (ar.bottom - r.top + 6) + 'px'; p.style.left = Math.max(8, Math.min(r.left - ar.left, ar.width - w - 8)) + 'px';
        const items = () => Array.from(p.querySelectorAll('[role^="menuitem"]'));
        const away = e => { if (!p.contains(e.target) && !mBtn.contains(e.target)) off(false); };
        const key = e => {
          const its = items(), i = its.indexOf(document.activeElement);
          if (e.key === 'Escape') { e.preventDefault(); e.stopPropagation(); off(true); }
          else if (e.key === 'ArrowDown') { e.preventDefault(); e.stopPropagation(); its[(i + 1) % its.length].focus(); }
          else if (e.key === 'ArrowUp') { e.preventDefault(); e.stopPropagation(); its[(i + its.length - 1) % its.length].focus(); }
          else if (e.key === 'Home') { e.preventDefault(); e.stopPropagation(); its[0].focus(); }
          else if (e.key === 'End') { e.preventDefault(); e.stopPropagation(); its[its.length - 1].focus(); }
          else if (e.key === 'Tab') off(false);
        };
        function off(refocus) { if (!p.parentNode) return; p.remove(); p._off = null; mBtn.setAttribute('aria-expanded', 'false'); document.removeEventListener('pointerdown', away, true); document.removeEventListener('keydown', key, true); if (refocus) mBtn.focus(); }
        p._off = off; document.addEventListener('pointerdown', away, true); document.addEventListener('keydown', key, true);
        p.addEventListener('click', e => {
          const it = e.target.closest('[data-mode],[data-dangerous]'); if (!it) return;
          if (it.hasAttribute('data-dangerous')) { off(true); ui.sheets.mode(); return; }
          const id = it.dataset.mode; off(true);
          if (id !== SL.sessions.active.meta.mode) { const r2 = SL.act.setMode(id); if (r2 && r2.ok === false) ui.toast(r2.why, 'err'); else if (r2 && r2.done) r2.done.then(x => { if (x && x.ok) ui.toast('mode: ' + id); }); }   /* said once the server took it; a refusal is toasted by the action */
        });
        const first = p.querySelector('[aria-checked="true"]') || items()[0]; first.focus();
      },
    };
    sc.listen(mBtn, 'click', () => ui.modeMenu.toggle());
    sc.listen(mBtn, 'keydown', e => { if ((e.key === 'ArrowUp' || e.key === 'ArrowDown') && !ui.modeMenu.isOpen()) { e.preventDefault(); ui.modeMenu.toggle(); } });
    sc.onUnmount(() => ui.modeMenu.close(false));

    /* ---- the reasoning effort of the message box: a dropdown beside the permission mode, shown only for a model the catalogue
       knows reasons. It is the same control as /effort and the Models page's effort card; a pick changes the turns from now on. ---- */
    const eBtn = $('#effBtn');
    const EFF_FALLBACK = ['default', 'none', 'minimal', 'low', 'medium', 'high', 'xhigh', 'max'];
    const effLevels = () => (SL.D.efforts && SL.D.efforts.length ? SL.D.efforts : EFF_FALLBACK);
    /** The effort chip shows when the session's model reasons: a model the catalogue lists without the reasoning tag has no effort
     *  to set; one it does not know yet shows the chip rather than hide a control that may apply. */
    function modelReasons(ref) { const mm = ref && SL.D.model ? SL.D.model(ref) : null; return !mm || mm.reasoning !== false; }
    function paintEff(S) {
      const show = !S.placeholder && !S.readOnly && modelReasons(S.meta.model);
      eBtn.hidden = !show;
      if (!show) return;
      const lv = S.meta.effort || 'default';
      txt('eff', $('#effTxt'), lv === 'default' ? 'Effort' : lv);
      eBtn.classList.toggle('on', lv !== 'default');
      eBtn.setAttribute('aria-label', 'Reasoning effort: ' + lv + '. Opens a menu.');
      eBtn.title = 'Reasoning effort: ' + lv + '. How long the models think before they answer; each model takes the closest level it supports. Opens a menu (/effort).';
    }
    /** Open or close the effort menu above the button. Esc, a click outside or Tab closes it; a pick applies and closes it. */
    ui.effMenu = {
      isOpen: () => !!$('#effMenu'),
      close(refocus) { const p = $('#effMenu'); if (p && p._off) p._off(refocus); },
      toggle() {
        const old = $('#effMenu'); if (old) { old._off(true); return; }
        const S = SL.sessions.active, sid = S.id, app = $('#app'), cur = S.meta.effort || 'default';
        const p = mk('div', { class: 'popover modemenu effmenu', id: 'effMenu', role: 'menu', 'aria-label': 'Reasoning effort' },
          effLevels().map(id => '<button role="menuitemradio" type="button" data-eff="' + esc(id) + '" aria-checked="' + (cur === id) + '" tabindex="-1"><i class="ck" aria-hidden="true">' + (cur === id ? '✓' : '') + '</i><span class="mn">' + esc(id) + '</span></button>').join('') +
          '<p class="md efcn">How long the models think before they answer, from now on; the cached prefix never changes. A model takes the closest level it supports.</p>');
        app.appendChild(p); eBtn.setAttribute('aria-expanded', 'true');
        const r = eBtn.getBoundingClientRect(), ar = app.getBoundingClientRect(), w = Math.min(p.offsetWidth || 260, ar.width - 16);
        p.style.bottom = (ar.bottom - r.top + 6) + 'px'; p.style.left = Math.max(8, Math.min(r.left - ar.left, ar.width - w - 8)) + 'px';
        const items = () => Array.from(p.querySelectorAll('[role^="menuitem"]'));
        const away = e => { if (!p.contains(e.target) && !eBtn.contains(e.target)) off(false); };
        const key = e => {
          const its = items(), i = its.indexOf(document.activeElement);
          if (e.key === 'Escape') { e.preventDefault(); e.stopPropagation(); off(true); }
          else if (e.key === 'ArrowDown') { e.preventDefault(); e.stopPropagation(); its[(i + 1) % its.length].focus(); }
          else if (e.key === 'ArrowUp') { e.preventDefault(); e.stopPropagation(); its[(i + its.length - 1) % its.length].focus(); }
          else if (e.key === 'Home') { e.preventDefault(); e.stopPropagation(); its[0].focus(); }
          else if (e.key === 'End') { e.preventDefault(); e.stopPropagation(); its[its.length - 1].focus(); }
          else if (e.key === 'Tab') off(false);
        };
        function off(refocus) { if (!p.parentNode) return; p.remove(); p._off = null; eBtn.setAttribute('aria-expanded', 'false'); document.removeEventListener('pointerdown', away, true); document.removeEventListener('keydown', key, true); if (refocus) eBtn.focus(); }
        p._off = off; document.addEventListener('pointerdown', away, true); document.addEventListener('keydown', key, true);
        p.addEventListener('click', e => {
          const it = e.target.closest('[data-eff]'); if (!it) return;
          const lv = it.dataset.eff; off(true);
          const T = SL.sessions.get(sid); if (!T || lv === (T.meta.effort || 'default')) return;
          const res = SL.act.setEffort(lv, sid);
          if (res && res.ok === false) { if (res.why) ui.toast(res.why, 'warm'); return; }
          if (res && res.done) res.done.then(x => { if (x && x.ok) { const d = x.data || {}; ui.toast('effort: ' + (d.requested || lv) + (d.applied && d.applied !== (d.requested || lv) ? ' · this model: ' + d.applied : '')); } });
        });
        const first = p.querySelector('[aria-checked="true"]') || items()[0]; first.focus();
      },
    };
    sc.listen(eBtn, 'click', () => ui.effMenu.toggle());
    sc.listen(eBtn, 'keydown', e => { if ((e.key === 'ArrowUp' || e.key === 'ArrowDown') && !ui.effMenu.isOpen()) { e.preventDefault(); ui.effMenu.toggle(); } });
    sc.onUnmount(() => ui.effMenu.close(false));
  }
  ui.shell = { mount };
})(SL);
