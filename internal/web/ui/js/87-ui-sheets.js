/* 87-ui-sheets.js: SL.ui.sheets (goal, mode, context, help, history) and SL.ui.dialogs (new session, resume, rename). Each one reads
 * the active session and changes it only through SL.act; what it shows after an action is what the server sends back.
 * The New session dialog starts from the server's defaults (its flags and configuration), offers the projects the server
 * allows (a new session never starts in a free path). It never decides that a project needs trust: the request goes first, and the
 * server's challenge (409 trust_required, for a new session and a resume alike) is the "Trust this project?" dialog (ui.trustStep), which
 * lists every file the server sent and wakes its yes only once that list is on screen; the yes repeats the request with the challenge's
 * own id. Any other confirmation the server asks for (428) is the dialog of askConfirm, with the server's reasons and the request. Its
 * Agents section sends the session's delegation policy (NewSessionRequest.agents), or nothing to take the configuration's. */
(function (SL) {
  'use strict';
  const U = SL.u, { $, $$, esc, fmtK } = U, D = SL.D, calc = SL.calc, ui = SL.ui = SL.ui || {};
  const S_ = () => SL.sessions.active;
  const sheets = ui.sheets = {}, dialogs = ui.dialogs = {};
  const chipTag = (t, c) => '<span class="tag ' + (c || '') + '">' + esc(t) + '</span>';
  const inp = (id, v, extra) => '<input id="' + id + '" type="text" value="' + esc(v == null ? '' : v) + '" ' + (extra || '') + '>';
  const seg = (name, list, cur) => '<div class="seg" role="group" aria-label="' + name + '">' + list.map(v => '<button type="button" data-seg="' + name + '" data-v="' + esc(v) + '" aria-pressed="' + (String(v) === String(cur)) + '">' + esc(v) + '</button>').join('') + '</div>';
  /* An explanation (ui.help, ui.helpAttr) is page markup: what the server sent into one is escaped by whoever puts it there. */
  /** A label's flag names: the parenthesis of flags goes on a quiet line of its own under the label, each flag kept whole (the narrow
   *  label column wraps it at its spaces, never inside "--compact-at" or between its two dashes). */
  const flagsWhole = label => label.replace(/\s*\((--[^)]*)\)/, (m, f) => ' <span class="flg">(' + f.replace(/--[a-z][\w-]*,?/gi, x => '<span class="nowrap">' + x + '</span>') + ')</span>');
  /** A labelled control: hint is a line under it, help the markup of a ? dot (ui.help) beside the label. */
  const field = (label, inner, hint, help) => '<div class="fld">' + (help ? '<div class="fl"><label>' + flagsWhole(label) + '</label>' + help + '</div>' : '<label>' + flagsWhole(label) + '</label>') + '<div class="fc">' + inner + (hint ? '<small class="hint">' + hint + '</small>' : '') + '</div></div>';
  ui.fmt = { seg, field, inp, chipTag };
  /** Toast the why of a refused action; returns true when it was refused. */
  const refused = r => { if (r && r.ok === false) { if (r.why) ui.toast(r.why, 'warm'); return true; } return false; };

  /* ---------- goal ---------- */
  /** The goal as written: its lines kept (the sheet's CSS wraps them as typed) and each `code` span in the monospace face, where a
   *  flag such as --hosts reads as two hyphens rather than a dash. */
  const goalHtml = t => esc(t).replace(/`([^`\n]+)`/g, '<code>$1</code>');
  /** The Goal sheet. pending is the text of a goal just set that the session has not taken up yet (a set runs as the tab's next
   *  item): the sheet shows it, starting, rather than "No goal set". */
  /** Whether the research plugin is on: the Goal sheet then offers to research the goal first (/goal --research=DEPTH). */
  const researchOn = () => { const p = SL.plugins && SL.plugins.find('research'); return !!(p && p.enabled); };
  sheets.goal = function (pending) {
    const S = S_(), m = S.m || S.wm, known = S.meta.goalText || (m.goal.state !== 'cleared' && m.goal.objective) || '';
    const starting = pending && pending !== known, goalText = pending || known, gs = starting ? 'starting' : m.goal.state;
    const loop = starting ? /^loop forever:/i.test(pending) : m.goal.loop;
    /* evidence: what the judge says is left (unchecked), or its reason when the goal is met */
    const ev = gs === 'met' ? (m.goal.reason ? [[m.goal.reason, true]] : []) : (m.left || []).map(x => [x, false]);
    const done = m.plan.filter(s => s === 'done').length, plan = S.plan, max = m.goal.max, used = m.goal.turns || 0, P = SL.calc.plan(m), hrs = SL.u.fmtHours;
    const ptag = i => { const t = [(m.planMs || [])[i], ((m.planEff || [])[i] || 0) > 0 ? hrs(m.planEff[i]) : ''].filter(Boolean).join(' · '); return t ? ' <span class="ptag">' + esc(t) + '</span>' : ''; };
    /* milestones: each one the judge rules on, met with its evidence or open; the goal is met only when all are */
    const ms = loop ? [] : m.goal.milestones || [], msMet = ms.filter(x => x.met).length;
    const msHtml = ms.length ? '<h3 class="lab">milestones, ruled on one by one · ' + msMet + '/' + ms.length + ' met' + (m.goal.spec ? ' · spec <span class="mono" style="text-transform:none">' + esc(m.goal.spec) + '</span>' : '') + '</h3><ul class="plist ms">' + ms.map(x => '<li class="' + (x.met ? 'done' : '') + '"><span class="pg">' + (x.met ? '✓' : '◌') + '</span><span class="pt"><b>' + esc(x.id) + '</b> ' + esc(x.text) + (x.met && x.evidence ? '<small class="dim" style="display:block">evidence: ' + esc(x.evidence) + '</small>' : '') + '</span></li>').join('') + '</ul>' : '';
    ui.modal({ title: loop ? 'Loop' : 'Goal', kicker: loop ? '/loop' : '/goal', desc: loop ? 'keep working until stopped' : 'work until it is met, judged on evidence', wide: true, body:
      '<p class="goal-big">' + (goalText ? goalHtml(goalText) : '<span class="dim">No goal set. <kbd>/goal TEXT</kbd> sets one: the agent works until the judge finds the evidence.</span>') + '</p>' +
      (goalText ? '<div class="g2"><div><h3 class="lab">plan, from the planner</h3><ul class="plist">' + plan.map((p, i) => { const st = m.plan[i] === 'done' && P.unmet[i] ? 'claimed' : m.plan[i]; return '<li class="' + st + '"><span class="pg">' + ({ done: '✓', claimed: '◐', verify: '▸', act: '✎', edit: '✎', ask: '?', queued: '◌', pending: '◌' }[st] || '◌') + '</span><span class="pt">' + (i + 1) + '. ' + esc(p) + ptag(i) + (st === 'claimed' ? ' <span class="dim">(marked done; the judge has not found ' + esc(m.planMs[i]) + ' met)</span>' : '') + '</span></li>'; }).join('') + P.missing.map(id => '<li class="miss"><span class="pg">◌</span><span class="pt"><b>' + esc(id) + '</b> <span class="dim">no step of the plan names this milestone yet</span></span></li>').join('') + '</ul></div><div>' + (loop ? '<h3 class="lab">Continuous work</h3><p>Each completed task starts another turn. Use <kbd>/loop pause</kbd> to take a break, <kbd>/loop resume</kbd> to continue or <kbd>/loop stop</kbd> to clear the loop.</p>' : '<h3 class="lab">the judge, on evidence</h3><div class="verdict ' + (gs === 'met' ? 'met' : '') + ' boxed"><b>verdict</b>' + esc((m.verdict || 'no verdict yet: the judge rules on the evidence when the agent says the goal is met').replace(/`/g, '')) + '</div><ul class="plist">' + ev.map(([t, ok]) => '<li class="' + (ok ? 'done' : '') + '"><span class="pg">' + (ok ? '✓' : '◌') + '</span><span class="pt">' + esc(t) + '</span></li>').join('') + '</ul>') + '</div></div>' + msHtml +
        '<p class="stubnote">State <b class="st-' + gs + '">' + gs + '</b> · ' + done + '/' + plan.length + ' steps · about ' + P.pct + '% of the work' + (P.hours ? ' (' + hrs(P.done) + ' of ' + hrs(P.total) + ' estimated)' : '') + ' · ' + (ms.length ? msMet + '/' + ms.length + ' milestones · ' : '') + (loop ? (starting ? 'continuous' : used + (used === 1 ? ' continuation' : ' continuations')) : 'judged on evidence at every turn boundary' + (m.goal.rubric ? ', held to the project rubric <span class="mono" style="text-transform:none">' + esc(m.goal.rubric) + '</span>' : '') + (max ? ' · continuation limit ' + max + ' turns, used ' + used : '')) + (m.goal.paused && gs === 'paused' ? ' · paused: ' + esc(m.goal.paused) : '') + '</p>' +
        '<div class="row2"><button class="btn" type="button" data-g="pause"' + (gs !== 'active' ? ' disabled' : '') + '>' + (loop ? 'Pause loop' : 'Pause the goal') + '</button><button class="btn" type="button" data-g="resume"' + (gs !== 'paused' ? ' disabled' : '') + '>Resume</button><button class="btn danger" type="button" data-g="clear">' + (loop ? 'Stop loop' : 'Clear the goal') + '</button></div>' : '<div class="field-row"><input id="goalIn" type="text" placeholder="e.g. add pagination to /orders; go test ./... must pass" aria-label="Goal text">' + (researchOn() ? '<select id="goalRs" aria-label="Research first" title="--research: agents research the goal on the web first (mature projects, ideas, code snippets) and its findings go into every agent\u2019s shared prompt"><option value="">No research first</option><option value="quick">Research first: quick</option><option value="standard">Research first: standard</option><option value="deep">Research first: deep</option></select>' : '') + '<button class="btn pri" type="button" data-g="set">Set the goal</button></div>'),
      onMount(b, sc, close) { sc.listen(b, 'click', e => { const x = e.target.closest('[data-g]'); if (!x) return; const k = x.dataset.g; let r; if (k === 'pause') r = SL.act.pauseGoal(); else if (k === 'resume') r = SL.act.resumeGoal(); else if (k === 'clear') r = SL.act.clearGoal(); else if (k === 'set') { const rs = $('#goalRs', b), v = $('#goalIn', b).value; r = SL.act.setGoal(rs && rs.value && v.trim() ? '--research=' + rs.value + ' ' + v : v); } refused(r); close(); }); } });
  };

  /* ---------- mode ---------- */
  sheets.mode = function (preset) {
    const S = S_();
    ui.modal({ title: 'Mode', kicker: '/mode', desc: 'default | accept-edits | plan | bypass | yolo', color: 'var(--warm)', body:
      '<p class="stubnote"><kbd>shift</kbd> <kbd>tab</kbd> cycles <b>default → accept-edits → plan</b> and never enters bypass or yolo. Those two are set only by naming them here (or <span class="mono">/mode bypass</span>) and typing the name to confirm.</p><div class="modes">' + D.modes.map(mo => '<button class="btn mrow2' + (mo.danger ? ' dng' : '') + '" type="button" data-m="' + mo.id + '" aria-pressed="' + (S.meta.mode === mo.id) + '"><b class="mono">' + (mo.danger ? '⚠ ' : '') + mo.id + '</b><span>' + esc(mo.desc) + '</span>' + (S.meta.mode === mo.id ? chipTag('current', 'ok') : '') + '</button>').join('') + '</div>' +
      '<div id="cfBox" hidden class="dangerbox"><span id="cfTxt"></span><input id="cfIn" type="text" autocomplete="off" aria-label="Type the mode name to confirm"><div class="row2"><button class="btn danger" type="button" id="cfGo" disabled>Set it</button><button class="btn" type="button" id="cfNo">Cancel</button></div></div>',
      onMount(b, sc, close) {
        const ask = m => { $('#cfBox', b).hidden = false; $('#cfBox', b).dataset.m = m; $('#cfTxt', b).textContent = m === 'yolo' ? 'yolo asks nothing, the very dangerous included; deny rules and guarded paths still refuse. For sandboxes. Type yolo to confirm.' : 'bypass asks nothing except about the very dangerous; deny rules still apply. Type bypass to confirm.'; const i = $('#cfIn', b); i.value = ''; i.focus(); $('#cfGo', b).disabled = true; };
        $$('[data-m]', b).forEach(x => sc.listen(x, 'click', () => { const m = x.dataset.m; if (m === 'bypass' || m === 'yolo') ask(m); else { const r = SL.act.setMode(m); close(); if (!refused(r)) ui.toast('mode: ' + m); } }));
        sc.listen($('#cfIn', b), 'input', () => { $('#cfGo', b).disabled = $('#cfIn', b).value.trim() !== $('#cfBox', b).dataset.m; });
        sc.listen($('#cfGo', b), 'click', () => { const m = $('#cfBox', b).dataset.m; const r = SL.act.setMode(m, { confirm: m }); close(); if (!refused(r)) ui.toast('mode: ' + m, 'err'); }); sc.listen($('#cfNo', b), 'click', () => { $('#cfBox', b).hidden = true; });
        if (preset === 'bypass' || preset === 'yolo') ask(preset);
      } });
  };

  /* ---------- context: the six layers of the main agent's latest prompt ---------- */
  sheets.context = function () {
    const L = D.layers, tot = L.reduce((s, l) => s + l.tok, 0), sh = L.slice(0, 3).reduce((s, l) => s + l.tok, 0), g5 = Object.keys(D.g5).map(k => D.g5[k]);
    const g5txt = g5.length ? (Math.min.apply(null, g5) === Math.max.apply(null, g5) ? fmtK(g5[0]) : fmtK(Math.min.apply(null, g5)) + '–' + fmtK(Math.max.apply(null, g5))) : '0';
    ui.modal({ title: 'Context', kicker: '/context', desc: 'what each layer of the prompt weighs', color: 'var(--accent)', body: '<p class="stubnote">Six layers, stable to volatile. G0–G2 (' + fmtK(sh) + ' tokens) are one byte-prefix that every agent reads from the cache; changing any byte there is a declared, priced event.</p><div class="stack" style="margin:8px 0 0;height:30px">' + L.map((l, i) => '<span class="ls" style="width:' + (tot ? l.tok / tot * 100 : 100 / L.length) + '%;--lc:' + l.col + '"><i class="rd" style="width:100%;opacity:' + (i < 3 ? .85 : .5) + '"></i></span>').join('') + '</div><table class="tbl" style="margin-top:14px"><thead><tr><th>layer</th><th>what</th><th class="r">tokens</th><th>who reads it</th></tr></thead><tbody>' + L.map((l, i) => '<tr><td style="color:' + l.col + ';font-weight:700">' + l.id + ' ' + l.name + '</td><td>' + esc(l.note) + '</td><td class="r">' + (l.id === 'G5' ? g5txt : fmtK(l.tok)) + '</td><td>' + (i < 3 ? chipTag('shared prefix', 'ok') + ' every agent' : 'this agent only') + '</td></tr>').join('') + '</tbody></table>' });
  };

  /* ---------- help, history ---------- */
  sheets.help = function () {
    ui.modal({ title: 'Help', kicker: '/help', desc: 'this text, and your custom commands and skills', wide: true, color: 'var(--accent)', body: '<div class="g2"><div><h3 class="lab">keys</h3><dl class="kv keys2">' + D.shortcuts.map(([k, d]) => '<dt>' + esc(k) + '</dt><dd>' + esc(d) + '</dd>').join('') + '</dl><p class="stubnote" style="margin-top:10px">These are the page’s keys; a question that waits takes 1 to 4 once it is armed.</p></div><div><h3 class="lab">commands</h3>' + SL.palette.listHtml(SL.palette.filter('', true), -1).replace(/<button class="cmd"/g, '<div class="cmd"').replace(/<\/button>/g, '</div>') + '</div></div>' });
  };
  sheets.history = function () {
    const S = S_(), h = S.hist.slice().reverse();
    ui.modal({ title: 'History', kicker: 'ctrl+r', desc: 'lines you sent from this prompt', color: 'var(--accent)', body: h.length ? '<ul class="cmds">' + h.map((x, i) => '<li><button class="cmd" type="button" data-h="' + i + '"><span class="cn">' + esc(x) + '</span></button></li>').join('') + '</ul>' : '<p class="stubnote">The lines you send in this session appear here, newest first, to send again. Nothing has been sent yet.</p>', onMount(b, sc, close) { sc.listen(b, 'click', e => { const x = e.target.closest('[data-h]'); if (x) { close(); ui.setDraft(h[+x.dataset.h]); } }); } });
  };

  /* ---------- dialogs ---------- */
  dialogs.rename = function (S) {
    ui.modal({ title: 'Rename the session', kicker: 'rename', color: 'var(--accent)', focus: '#rnIn', body: '<div class="field-row">' + inp('rnIn', S.name, 'aria-label="Session name"') + '<button class="btn pri" type="button" id="rnGo">Rename</button></div>', onMount(b, sc, close) { const go = () => { const v = $('#rnIn', b).value.trim(); if (!v) return; const r = SL.act.renameSession(S.id, v); close(); if (refused(r)) return; if (r && r.done) r.done.then(x => { if (x.ok) ui.toast('renamed to ' + v, 'ok'); }); }; sc.listen($('#rnGo', b), 'click', go); sc.listen($('#rnIn', b), 'keydown', e => { if (e.key === 'Enter') go(); }); } });
  };
  const ageTxt = SL.u.fmtAge;
  dialogs.filterRecorded = function (list, query) {
    const terms = query.toLowerCase().match(/\S+/g);
    if (!terms) return list;
    return list.filter(r => {
      const text = [r.name, r.id, r.first, r.cwd, r.model, r.provider].join(' ').toLowerCase();
      return terms.every(word => text.includes(word));
    });
  };
  function resumeRow(r) {
    const id = esc(r.id), name = esc(r.name || r.id), n = r.agents | 0;
    const pin = r.pinned ? '<span class="pinmk" title="Pinned" role="img" aria-label="Pinned">' + ui.pinIcon + '</span>' : '';
    const status = !r.resumable ? 'Unavailable' : r.interrupted ? 'Interrupted' : '';
    const meta = [r.cwd, r.model, n + (n === 1 ? ' agent' : ' agents'), U.fmtSpend(r, 2), r.plan ? 'plan' : ''].filter(Boolean).map(esc).join(' · ');
    return '<li class="resume-row"><div class="resume-info"><div class="resume-name">' + pin +
      '<strong title="' + id + '">' + name + '</strong>' + (status ? '<span class="warm">' + status + '</span>' : '') +
      '<span class="dim">' + ageTxt(r.ageS || 0) + '</span></div>' +
      (r.first ? '<div class="resume-prompt" title="' + esc(r.first) + '">' + esc(r.first) + '</div>' : '') +
      '<div class="resume-meta dim" title="' + meta + '">' + meta + '</div></div>' +
      (r.resumable ? '<div class="resume-actions"><button class="btn pri" type="button" data-r="' + id + '" aria-label="Resume ' + name + '">Resume</button>' +
        '<button class="btn" type="button" data-rs="' + id + '" aria-label="Resume ' + name + ' with settings">With settings…</button></div>' : '') + '</li>';
  }
  dialogs.resume = function () {
    let state = SL.data ? 'loading' : 'ready';
    function rows(list) {
      if (list.length) return list.map(resumeRow).join('');
      if (!SL.sessions.recorded.length && state !== 'ready') return '';
      return '<li class="resume-empty dim">' + (SL.sessions.recorded.length ? 'No matches. Try a different name, folder or prompt.' : 'No recorded sessions yet.') + '</li>';
    }
    let rendered = rows(SL.sessions.recorded);
    const body = '<div class="resume-tools"><input type="search" id="resumeFind" aria-label="Search recorded sessions" placeholder="Search recorded sessions" autocomplete="off">' +
      '<button class="btn" type="button" data-r="latest">Continue latest in this folder</button></div>' +
      '<div class="resume-actions"><span class="resume-count dim" role="status"></span><button type="button" class="btn sm" data-resume-retry hidden>Retry</button></div><ul class="resume-list">' + rendered + '</ul>' +
      '<p class="stubnote">Terminal: <span class="mono">sleipnir chat --resume ID</span> or <span class="mono">--continue</span>. Checkpoints older than 30 days may have been pruned.</p>';
    ui.modal({ title: 'Resume a session', kicker: '/resume', wide: true, cls: 'resume-sheet', body,
      focus: window.matchMedia && window.matchMedia('(pointer: coarse)').matches ? null : '#resumeFind', onMount(b, sc, close) {
      const search = $('#resumeFind', b), results = $('.resume-list', b), count = $('.resume-count', b);
      const retry = $('[data-resume-retry]', b);
      function refresh() {
        const all = SL.sessions.recorded, list = dialogs.filterRecorded(all, search.value);
        const total = (list.length === all.length ? '' : list.length + ' of ') + all.length + (all.length === 1 ? ' session' : ' sessions');
        if (state === 'failed') count.textContent = all.length ? 'Could not refresh. Showing cached results: ' + total : 'Could not load sessions.';
        else if (state === 'loading') count.textContent = all.length ? 'Refreshing cached sessions… ' + total : 'Loading sessions…';
        else count.textContent = total;
        const active = document.activeElement;
        if (active === retry && state !== 'failed') search.focus();
        retry.hidden = state !== 'failed';
        results.hidden = !all.length && state !== 'ready';
        const html = rows(list);
        if (rendered === html) return;
        // A live refresh can reorder rows. Follow the same action, never its old position.
        const restore = results.contains(active);
        results.innerHTML = rendered = html;
        if (restore) {
          const key = active.dataset.rs !== undefined ? 'rs' : 'r';
          const next = $$('button', results).find(btn => btn.dataset[key] === active.dataset[key]);
          (next || search).focus();
        }
      }
      refresh();
      sc.listen(search, 'input', () => { refresh(); results.scrollTop = 0; });
      sc.on('recorded-changed', () => { state = 'ready'; refresh(); });
      sc.listen(b, 'click', e => {
        const w = e.target.closest('[data-rs]'); if (w) { const r = SL.sessions.recorded.find(x => x.id === w.dataset.rs); if (r) { close(); const res = SL.act.resumeSession(r.id, { settings: true }); if (res && res.ok === false) ui.toast(res.why, 'warm'); } return; }
        const x = e.target.closest('[data-r]'); if (!x) return; const r = SL.act.resumeSession(x.dataset.r); if (refused(r)) return; close(); if (r.done) r.done.then(res => { if (res.ok) ui.toast('resumed', 'ok'); });
      });
      async function load() {
        const ok = await SL.data.load('recorded');
        // A successful live update may have replaced the cache while this request was pending.
        if (state !== 'loading') return;
        state = ok === false ? 'failed' : 'ready';
        refresh();
      }
      sc.listen(retry, 'click', () => {
        if (state !== 'failed') return;
        state = 'loading';
        search.focus();
        refresh();
        load();
      });
      if (SL.data) load();
    } });
  };
  /** The permission mode of a new session: all five modes with one plain line each. bypass and yolo are drawn as dangerous and need no typed confirmation here: the warning under the list is the confirmation. */
  const modePick = cur => '<div class="nsmodes" id="nsModes" role="radiogroup" aria-label="Permission mode">' + D.modes.map(mo => '<button type="button" class="nsmode' + (mo.danger ? ' dng' : '') + '" role="radio" data-nsmode="' + mo.id + '" aria-checked="' + (mo.id === cur) + '" tabindex="' + (mo.id === cur ? 0 : -1) + '"><span class="nm">' + (mo.danger ? '<i aria-hidden="true">⚠</i> ' : '') + mo.id + '</span><span class="nd">' + esc(mo.desc) + '</span></button>').join('') + '</div><p class="nsmd" id="nsModeDesc" aria-hidden="true"></p><div class="nswarn" id="nsWarn" role="status" hidden></div>';
  const MODE_WARN = { bypass: 'This session will not ask before it edits files or runs commands, except for the very dangerous ones. Use it only where a mistake is cheap. Nothing to type: choosing it here is the confirmation.', yolo: 'This session will never ask, dangerous commands included. Deny rules and guarded paths still refuse. Use it only inside a sandbox. Nothing to type: choosing it here is the confirmation.' };
  /** Check the radio of mode, say what it allows under the row (each radio still carries its own words for a screen reader) and warn of a dangerous one. */
  function paintMode(b, mode) { $$('[data-nsmode]', b).forEach(r => { const on = r.dataset.nsmode === mode; r.setAttribute('aria-checked', String(on)); r.tabIndex = on ? 0 : -1; }); const md = $('#nsModeDesc', b), mo = D.modes.find(x => x.id === mode); if (md) md.textContent = mo ? mo.desc : ''; const w = $('#nsWarn', b); if (w) { w.hidden = !MODE_WARN[mode]; const df = SL.live && SL.live.defaults && SL.live.defaults(), own = !!MODE_WARN[mode] && !!df && df.mode === mode;
    /* the person's own default was confirmed when it was kept: said in one calm line, not as a fresh alarm on every session */
    w.textContent = !MODE_WARN[mode] ? '' : own ? '⚠ ' + mode + ' is your default (Settings › Defaults). Deny rules, guarded paths and the GitHub access limits still apply.' : '⚠ ' + mode + ': ' + MODE_WARN[mode]; w.classList.toggle('own', own); w.dataset.mode = mode; } }
  /** The seed of the New session dialog: the server's defaults (its flags over the configuration), else the page's own values. */
  /** the model a picker starts on when nothing chose one: the one the catalogue suggests (a provider's suggested_model), else the first listed */
  const firstModel = () => D.suggested && D.models.some(m => m.ref === D.suggested) ? D.suggested : D.models[0] ? D.models[0].ref : '';
  /** GitHub access (--git): its levels and their words are shared (00-util.js). */
  const { GIT_MODES, GIT_WORDS } = SL.u;
  dialogs.GIT_MODES = GIT_MODES;
  /** The --git a New session state sends: its mode when it differs from the one a session takes without the flag; else ''. */
  dialogs.gitSent = st => st.git && GIT_MODES.some(([v]) => v === st.git) && st.git !== st.gitBase ? st.git : '';
  function seedOf() {
    const has = !!(SL.live && SL.live.defaults()), d = has ? SL.live.defaults() : {}, projects = (D.extra.projects || []), def = projects.find(p => p.default) || projects[0];
    const cwd = (def && def.dir) || d.cwd || '';
    /* the budget starts at off, which the server honours. The compaction share starts at sleipnir web's --compact-at (compactAt), else at
       the share a session takes without the flag (compactAtDefault: the configuration's, else 25; 0 when its token limits apply) */
    const act = SL.sessions && SL.sessions.active, actModel = act && !act.placeholder && !act.recorded ? act.meta.model : '';
    /* the model starts at the default saved in Settings (models.default, as the catalogue last read it), then the server's */
    const saved = D.saved && D.saved.default && typeof D.saved.default.ref === 'string' ? D.saved.default.ref : '';
    return { name: '', cwd, gitInit: true, testsSummary: d.testsPreset || '', model: saved || d.model || actModel || firstModel(), mode: d.mode || 'default', budget: d.budget ? String(d.budget) : 'off', rules: (d.rules || []).slice(), trustProject: d.trustProject !== false, noMcp: !!d.noMcp, noMemory: !!d.noMemory, sandbox: '', sandboxNetwork: false, goalText: '', research: 'off', effort: d.effort || 'default', roleModels: Object.assign({}, d.roleModels || {}), resume: '', compactAt: d.compactAt ? +d.compactAt : null, compactAtBase: d.compactAtDefault != null ? +d.compactAtDefault : 25, git: GIT_MODES.some(([v]) => v === d.git) ? d.git : 'local', gitBase: GIT_MODES.some(([v]) => v === d.git) ? d.git : 'local',
      agentsMode: 'settings', agents: { maxConcurrent: '', maxDepth: '', models: [] }, kind: 'chat', kindText: '', target: '', kindDepth: '' };
  }
  /* ---------- what a new session is: a chat, or one of the modes that run as a session of their own ---------- */
  /** The kinds of session: [id, label, the plugin it needs, the depths it takes, what it is]. */
  const SESSION_KINDS = [
    ['chat', 'Chat', '', [], 'a conversation with the main agent; a first goal is optional'],
    ['research', 'Research', 'research', ['quick', 'standard', 'deep'], 'agents research a question into a wiki of pages, fact-checked'],
    ['scan', 'Deep scan', 'scan', ['survey', 'standard', 'deep'], 'agents scan this folder’s code for vulnerabilities and verify each finding'],
    ['pentest', 'Pentest', 'pentest', ['quick', 'standard', 'deep'], 'agents test a live target you are allowed to test'],
  ];
  dialogs.SESSION_KINDS = SESSION_KINDS;
  /** The plugins a kind of session needs that are off, itself first (none while the page has no catalogue). */
  const kindOff = id => { const p = id && SL.plugins && SL.plugins.find(id); return p ? [p].concat((p.requires || []).map(SL.plugins.find)).filter(x => x && !x.core && !x.enabled) : []; };
  /** The layers above the person's settings: a plugin they turned off stays off whatever the settings say. */
  const HELD = new Set(['project', 'local', 'env', 'flag']);
  /** Turn on, in the person's settings, what a kind of session needs; resolves why it is still off, or ''. */
  async function kindTurnOn(id) {
    const held = kindOff(id).find(p => HELD.has(p.layer));   /* nothing is changed in your settings for a start that cannot happen */
    if (held) return 'The ' + held.title + ' plugin is turned off by ' + SL.plugins.LAYER[held.layer] + ', which your settings do not change: see the Plugins page.';
    for (const p of kindOff(id)) {
      const r = await SL.api.setPlugin(p.id, { enabled: true, scope: 'user' });
      if (!r.ok) return 'The ' + p.title + ' plugin could not be turned on: ' + (r.message || 'the server refused it');
      const now = r.data && r.data.plugin; if (!(now && now.enabled)) return 'The ' + p.title + ' plugin is turned off by ' + ((SL.plugins.LAYER || {})[now && now.layer] || 'this project’s own settings') + ', which your settings do not change: see the Plugins page.';
    }
    if (SL.plugins) SL.plugins.load(); return '';
  }
  /** The kind of run a session was started for (research, scan or pentest, '' for a chat), as the server says it (wire.TabSummary.Run):
   *  the sidebar marks it, in every browser. */
  ui.sessionKind = { get(id) { const S = SL.sessions && SL.sessions.get(id); return (S && S.run) || ''; } };
  /** The request that starts a mode in a session (POST /api/sessions/{id}/<kind>), from a New session state; null for a chat. */
  dialogs.kindStart = st => st.kind === 'research' ? { action: 'start', question: st.kindText.trim(), depth: st.kindDepth || 'standard' }
    : st.kind === 'scan' ? { action: 'start', depth: st.kindDepth || 'standard', focus: st.kindText.trim() }
      : st.kind === 'pentest' ? { action: 'start', target: st.target.trim(), goal: st.kindText.trim(), depth: st.kindDepth || 'standard' } : null;
  /** Start the mode of a session that was just made, once it has started (a starting tab answers 409 busy: asked again for a minute). */
  async function startKind(tabId, kind, body) {
    for (let i = 0; i < 60; i++) {
      const r = await SL.api.post(SL.api.tab(tabId) + '/' + kind, body);
      if (r.ok) { ui.toast(kind === 'research' ? 'research started: the agents plan it now' : kind === 'scan' ? 'the scan started: the agents map the shards now' : 'the test started: the agents map the target now', 'ok'); return true; }
      if (r.declined) {
        ui.toast('the ' + kind + ' did not start: you did not confirm that you may test the target', 'warm');
        /* the test is on its page, filled in, so that confirming it later is one click (New test), not a new session */
        const S = SL.sessions && SL.sessions.active; if (kind === 'pentest' && S && S.id === tabId) SL.views.show('pentest', { target: body.target, goal: body.goal, depth: body.depth });
        return false;
      }
      if (!(r.status === 409 && r.code === 'busy')) { ui.toast((SESSION_KINDS.find(k => k[0] === kind) || [0, kind])[1] + ' did not start: ' + (r.message || 'the server refused it'), 'err'); return false; }
      await new Promise(res => setTimeout(res, 1000));
    }
    ui.toast('the session did not start in time: start the ' + kind + ' from its page', 'warm'); return false;
  }
  /** A copy of a New session state that edits of the copy leave alone (the dialog opens again from it). */
  const cloneState = st => Object.assign({}, st, { rules: st.rules.slice(), roleModels: Object.assign({}, st.roleModels), agents: { maxConcurrent: st.agents.maxConcurrent, maxDepth: st.agents.maxDepth, models: st.agents.models.map(x => ({ model: x.model, work: x.work.slice() })) } });
  dialogs.cloneState = cloneState;

  /* ---------- the delegation policy of a new session (wire.AgentPolicy), shared with Settings › Agents ---------- */
  /** The kinds of work a child agent may be given (GET /api/agents kinds), else the harness's own list. */
  const KINDS = ['plan', 'code', 'test', 'review', 'research', 'docs'];
  const kinds = () => (D.agents && Array.isArray(D.agents.kinds) && D.agents.kinds.length ? D.agents.kinds : KINDS);
  dialogs.agentKinds = kinds;
  /** A whole number for a cap, or 0 (the default) for anything else. */
  const capOf = v => { const n = Math.floor(Number(v)); return isFinite(n) && n > 0 ? n : 0; };
  /** The policy the New session dialog sends for state st: null to take the configuration's ("My settings"), {off} for no child
   *  agents, else the caps typed, the models listed, each with its kinds of work (none checked: any), and a review mode other than
   *  the default cross-family. */
  dialogs.agentsSent = st => {
    if (st.agentsMode === 'off') return { models: [], off: true };
    if (st.agentsMode !== 'custom') return null;
    const a = st.agents, p = { models: a.models.filter(x => String(x.model || '').trim()).map(x => Object.assign({ model: String(x.model).trim() }, x.work.length ? { work: x.work.slice() } : {})) };
    if (capOf(a.maxConcurrent)) p.maxConcurrent = capOf(a.maxConcurrent); if (capOf(a.maxDepth)) p.maxDepth = capOf(a.maxDepth);
    if (st.review === 'any' || st.review === 'off') p.review = st.review;
    return p;
  };
  /** The delegation flags of `sleipnir chat` for a policy (--agents-max, --agents-depth, --agent-model MODEL=WORK,..., --review, --no-agents). */
  dialogs.agentFlags = p => {
    if (!p) return []; if (p.off) return ['--no-agents'];
    const f = []; if (p.maxConcurrent) f.push('--agents-max ' + p.maxConcurrent); if (p.maxDepth) f.push('--agents-depth ' + p.maxDepth);
    (p.models || []).forEach(m => f.push('--agent-model ' + shellQuote(m.model + (m.work && m.work.length ? '=' + m.work.join(',') : ''))));
    if (p.review) f.push('--review ' + shellQuote(p.review));
    return f;
  };
  /** The rows of a models list editor: a model (a list of the catalogue, any text allowed) and the kinds of work it may do, in order of
   *  preference, each with up, down and remove. id prefixes the datalist; o.max adds a per-model cap and o.family the model's family (Settings), o.ro draws it read-only. */
  dialogs.agentRowsHtml = (list, id, o) => {
    o = o || {}; const ks = kinds();
    const dl = '<datalist id="' + id + 'List">' + D.models.map(m => '<option value="' + esc(m.ref) + '"></option>').join('') + '</datalist>';
    if (!list.length) return dl + '<p class="agm-none dim">' + (o.none || 'No model listed: every child agent runs on the session’s own model, for every kind of work.') + '</p>';
    return dl + list.map((x, i) => '<div class="agm-row" data-agi="' + i + '"><span class="agm-n num" aria-hidden="true">' + (i + 1) + '</span><input type="text" class="agm-model" data-agm="model" list="' + id + 'List" value="' + esc(x.model || '') + '" placeholder="provider/model" aria-label="Model ' + (i + 1) + '" spellcheck="false" autocomplete="off"' + (o.ro ? ' disabled' : '') + '>' +
      '<span class="agm-work" role="group" aria-label="Kinds of work of model ' + (i + 1) + ' (none checked: any)">' + ks.map(k => '<label class="agm-k"><input type="checkbox" data-agk="' + esc(k) + '"' + ((x.work || []).includes(k) ? ' checked' : '') + (o.ro ? ' disabled' : '') + '> ' + esc(k) + '</label>').join('') + '</span>' +
      (o.family ? '<input type="text" class="agm-fam" data-agm="family" value="' + esc(x.family || '') + '" placeholder="family" aria-label="Family of model ' + (i + 1) + ' (who made it; empty: read from the reference)" title="who made the model, compared by a cross-family review; empty: read from the reference" spellcheck="false" autocomplete="off"' + (o.ro ? ' disabled' : '') + '>' : '') +
      (o.max ? '<label class="agm-max">at most <input type="number" min="0" step="1" data-agm="max" value="' + (x.maxConcurrent || '') + '" placeholder="–" aria-label="Most agents at once on model ' + (i + 1) + '"' + (o.ro ? ' disabled' : '') + '></label>' : '') +
      (o.ro ? '' : '<span class="agm-act"><button type="button" class="btn sm" data-agmv="-1" aria-label="Prefer model ' + (i + 1) + ' sooner"' + (i ? '' : ' disabled') + '>↑</button><button type="button" class="btn sm" data-agmv="1" aria-label="Prefer model ' + (i + 1) + ' later"' + (i < list.length - 1 ? '' : ' disabled') + '>↓</button><button type="button" class="btn sm" data-agrm aria-label="Remove model ' + (i + 1) + '">×</button></span>') + '</div>').join('');
  };
  /** Apply an edit of a models list editor to list (the event's target: a field, a checkbox or a button of a row). Returns true when the
   *  list changed shape (a row moved or went), so the rows are drawn again; a typed value changes the list in place. */
  dialogs.agentRowsEdit = (list, t) => {
    const row = t.closest && t.closest('.agm-row'); if (!row) return false; const i = +row.dataset.agi, x = list[i]; if (!x) return false;
    if (t.dataset.agm === 'model') { x.model = t.value; return false; }
    if (t.dataset.agm === 'max') { x.maxConcurrent = capOf(t.value); return false; }
    if (t.dataset.agm === 'family') { x.family = t.value; return false; }
    if (t.dataset.agk) { const k = t.dataset.agk; x.work = x.work.filter(w => w !== k); if (t.checked) x.work.push(k); x.work.sort((a, b) => kinds().indexOf(a) - kinds().indexOf(b)); return false; }
    if (t.closest('[data-agrm]')) { list.splice(i, 1); return true; }
    const mv = t.closest('[data-agmv]'); if (mv) { const j = i + +mv.dataset.agmv; if (j < 0 || j >= list.length) return false; list.splice(j, 0, list.splice(i, 1)[0]); return true; }
    return false;
  };

  /** One argument for a POSIX shell: as it is when it holds only characters a shell leaves alone, else in single quotes (a single quote
   *  inside becomes '\''). */
  function shellQuote(a) { a = String(a == null ? '' : a); return /^[A-Za-z0-9_@%+=:,./-]+$/.test(a) ? a : "'" + a.replace(/'/g, "'\\''") + "'"; }
  ui.shellQuote = shellQuote;
  /** The --compact-at a New session state sends: its share, a whole percentage from 10 to 90, when one was chosen and it is not the
   *  share the session takes without the flag (compactAtBase: the configuration's, 0 for its token limits); else 0, nothing to send. */
  dialogs.compactAtSent = st => { const v = st.compactAt == null || st.compactAt === '' ? NaN : Math.round(Number(st.compactAt)); return v >= 10 && v <= 90 && v !== Number(st.compactAtBase) ? v : 0; };
  /** What the compaction control of a New session state says: the share, and whether it is the default (or the configuration's token
   *  limits when nothing was chosen and they apply). */
  dialogs.compactAtText = st => {
    const base = Number(st.compactAtBase), v = st.compactAt == null ? null : Math.round(Number(st.compactAt));
    if (v == null) return base > 0 ? base + '% · default' : 'token limits (default)';
    return v + '%' + (v === base ? ' · default' : base > 0 ? ' · default ' + base + '%' : ' · default: token limits');
  };
  /** What the New session dialog shows of frontier help for a state, over saved (the user's agents.frontier, GET /api/frontier; default:
   *  the one loaded): on when it is checked or saved on (inherited), the access and the guidance chosen, else the saved ones, else
   *  question and the first preset, and the questions the session takes when none is typed (the saved limit, else 5). */
  dialogs.frontierShown = function (st, saved) {
    saved = saved || (D.frontier && D.frontier.saved) || {};
    const inherited = !!saved.enabled, a = st['frontier-access'] || saved.access, g = String(st.frontierGuidance || '').trim() || String(saved.guidance || '').trim();
    return { on: !!st.frontier || inherited, inherited, access: a === 'read' ? 'read' : 'question', guidance: g || 'stuck', calls: saved.maxCalls > 0 ? saved.maxCalls : 5 };
  };
  /** The frontier help a New session state turns on for the session (wire.AgentFrontier: --frontier and its flags), or null when it is
   *  neither checked nor saved on: the configuration's agents.frontier then decides. The access and the guidance shown are always sent,
   *  so that what the dialog shows is what the session takes; the questions only when typed (the shown limit is the one inherited). */
  dialogs.frontierSent = function (st, saved) {
    const v = dialogs.frontierShown(st, saved);
    if (!v.on) return null;
    const out = { enabled: true, access: v.access, guidance: v.guidance }, n = Math.floor(Number(st.frontierCalls || 0));
    if (n > 0) out.maxCalls = n;
    return out;
  };
  /** The `sleipnir chat` command line of a New session state, every value quoted for a shell (Copy the command pastes it as it is); a
   *  comment above it says what the page does first when the folder is made or becomes a git repository (the command line has no flag
   *  for that), and the first goal follows as a comment, on one line: a research, scan or pentest session's slash command instead of it.
   *  No model chosen (no provider has a key yet) is no --model, never an empty one. */
  dialogs.cliLine = function (st) {
    const q = shellQuote, f = ['sleipnir chat'];
    if (st.resume) f.push('--resume ' + q(st.resume)); if (st.cwd && st.cwd !== '.') f.push('--cwd ' + q(st.cwd)); if (st.model) f.push('--model ' + q(st.model)); f.push('--mode ' + q(st.mode)); if (dialogs.gitSent(st)) f.push('--git ' + q(dialogs.gitSent(st)));
    if (st.effort && st.effort !== 'default') f.push('--effort ' + q(st.effort));
    if (st.budget && st.budget !== 'off') f.push('--budget-usd ' + q(st.budget)); const ca = dialogs.compactAtSent(st); if (ca) f.push('--compact-at ' + q(ca));
    Object.keys(st.roleModels || {}).forEach(r => { if (st.roleModels[r]) f.push('--role-model ' + q(r + '=' + st.roleModels[r])); }); (st.rules || []).forEach(r => f.push('--allow ' + q(r)));
    dialogs.agentFlags(st.agents && st.agentsMode ? dialogs.agentsSent(st) : null).forEach(x => f.push(x));
    const fr = dialogs.frontierSent(st); if (fr) { f.push('--frontier'); if (fr.access) f.push('--frontier-access ' + q(fr.access)); if (fr.maxCalls) f.push('--frontier-calls ' + q(String(fr.maxCalls))); if (fr.guidance) f.push('--frontier-guidance ' + q(fr.guidance)); }
    if (st.trustProject) f.push('--trust-project'); if (st.noMcp) f.push('--no-mcp'); if (st.noMemory) f.push('--no-memory'); if (st.sandbox) { f.push('--sandbox ' + q(st.sandbox)); if (st.sandboxNetwork) f.push('--sandbox-network'); }
    const first = st.makeDir || st.makeGit ? '# first, as the page does: ' + [st.makeDir ? (st.makeParents ? 'make the folder and the folders above it' : 'make the folder') : '', st.makeGit ? 'run git init in it, with an empty first commit' : ''].filter(Boolean).join(', then ') + '\n' : '';
    const k = dialogs.kindStart(st), one = x => String(x || '').trim().replace(/[\r\n]+/g, ' ');
    const off = k ? kindOff(st.kind) : [];   // a kind that runs is named as its plugin is
    if (k) return first + (off.length ? 'sleipnir plugins enable ' + off.map(p => p.id).join(' ') + '\n' : '') + f.join(' ') + '\n  # then, in the chat: /' + st.kind + ' ' + [k.depth, st.kind === 'pentest' ? one(k.target) : '', one(k.question || k.focus || k.goal)].filter(Boolean).join(' ');
    const goal = dialogs.goalSent(st);
    return first + f.join(' ') + (goal ? '\n  # then: /goal ' + goal.replace(/[\r\n]+/g, ' ') : '');
  };
  /** The research depths a first goal can be researched at (/goal --research=DEPTH), each with what it runs before the build. */
  const RESEARCH_FIRST = { quick: '3 researchers, one short round, 1 to 3 pages, no fact-check round: minutes', standard: '6 researchers over two rounds, every page fact-checked', deep: '10 researchers over three rounds, two fact-checks per page' };
  /** The first goal a New session state sends: the goal, behind --research=DEPTH when a depth was chosen and the research plugin is on;
   *  '' without a goal (a depth alone researches nothing). */
  dialogs.goalSent = st => { const g = String(st.goalText || '').trim(); return g && RESEARCH_FIRST[st.research] && researchOn() ? '--research=' + st.research + ' ' + g : g; };

  /* ---------- the New session dialog: what each control does, in a ? beside the control (hover, focus or a tap) ---------- */
  const NS_HELP = {
    name: 'Shown on the tab. Empty: the name of the folder.',
    kind: '<b>Chat</b>: a conversation with the main agent. <b>Research</b>: agents research a question into a wiki of fact-checked pages. <b>Deep scan</b>: agents scan the folder’s code for vulnerabilities and verify each finding. <b>Pentest</b>: agents test a live target you are allowed to test. A research, scan or pentest runs as a session of its own, with every option of this dialog, and the sidebar marks it; its page lists its runs and results.',
    folder: ui.folder.helpText + ' A folder that does not exist is made.',
    git: 'Start a git repository here (<span class="mono">git init</span>, with an empty first commit): the work gets real history, and a child agent can work in a worktree of its own.',
    model: 'The model the main agent runs on. Child agents run on it too unless the delegation policy names others.',
    agents: 'The main agent can start child agents for parts of the work, each on a model the policy allows for that kind of work. <b>My settings</b>: the policy of Settings › Agents (your configuration’s <span class="mono">agents</span> section). <b>Custom</b>: limits and models for this session only. <b>None</b>: no child agents; the main agent does everything itself.',
    trustProject: 'Use this project’s own instructions (AGENTS.md), skills, hooks, allow rules and tool servers. Only for code you trust: you are shown the files first.',
    noMcp: 'Do not start MCP tool servers (extra tools a project or your configuration adds).',
    noMemory: 'Start without the global memory: the notes agents saved in <span class="mono">~/.sleipnir/MEMORY.md</span> in earlier sessions are not shown to this session, and nothing it learns is saved there. Goals skip the lesson memory too, neither reading nor adding lessons.',
    embedder: 'Goals start with the lessons of earlier goals that bear on them, and add what they teach (<span class="mono">~/.sleipnir/lessons.json</span>). <b>keywords only</b>: lessons are found by the words they share with the goal. An embeddings model finds them by meaning as well (the <span class="mono">embedder</span> role). The list holds the embedding models of the providers that have a key.',
    reranker: 'A reranking model orders what a memory search found by relevance before the best of it is read (<span class="mono">reranker</span> role). <b>none</b>: this session overrides nothing — a reranker configured in Settings takes over; with none configured, a session on <span class="mono">memory.semantic = provider</span> can still take one from its provider’s catalogue, and only with none resolved anywhere the results stay in the order the embedder found them. The list holds the reranking models of the providers that have a key.',
    sandbox: 'Run every command of the session inside a Docker container of its own instead of on this machine: <span class="mono">docker</span> uses an image for the project’s language (golang for a go.mod, rust for a Cargo.toml, node, python, ruby, a JDK; else a Debian with the usual build tools) and, for Go, fetches the modules before the network goes off; <span class="mono">docker=IMAGE</span> another image, with nothing fetched. The project is mounted at its own path; the network is off, capabilities are dropped, and the harness, its keys and the rest of the machine stay outside. Empty: commands run here. Needs Docker.',
    sandboxNetwork: 'Let the sandbox’s commands use the network, to install dependencies. Off by default.',
    allow: 'By default the session asks before it runs a command or edits a file. A rule here answers yes in advance, for this session only. A rule is a tool name, or a tool name with a pattern: <span class="mono">Tool(pattern)</span>. Click an example to add it. Not used in bypass and yolo, which never ask.',
    quiet: 'bypass and yolo never ask: the rules are not used here (they are kept for other modes).',
    compactAt: 'Compaction starts when an agent’s conversation fills this share of its model’s context window: higher keeps more of what it read in view, and costs more per request. It is forced halfway from there to 95%. The default is <span class="mono">cache.compact_at_percent</span> of the configuration, else 25%; where the configuration sets token limits instead, they apply until a share is chosen here.',
    budget: 'The session stops when it has spent this many US dollars. <span class="mono">off</span>: no limit, which is how it starts here.',
    goal: 'The first thing to work on. Empty: a plain chat. With a goal, the agent works until a judge finds the evidence that it is met.',
    research: 'First, agents research the first goal on the web: mature projects, ideas and code snippets, every quote checked on its page. The findings go into every agent’s shared prompt, and the build starts once the research is done. <b>quick</b>: 3 researchers, one round. <b>standard</b>: 6 researchers, two rounds, every page fact-checked. <b>deep</b>: 10 researchers, three rounds, two fact-checks per page. Needs a first goal. Later in a session: Research first in the Goal sheet.',
    git: 'What the agents may do on GitHub (or another code host). <b>Off</b> (the default): nothing leaves this computer. <b>Fork only</b>: they push branches to your own fork, and open no pull request or issue. <b>Full</b>: they push, open pull requests and issues, and comment, as the permission mode allows; Auto-fix CI and Auto-merge need it.',
    frontier: 'The agents may ask an external frontier agent (Claude Code or Codex, whichever is installed) one question at a time, sparingly (<span class="mono">--frontier</span>). Off, no agent can reach one. <b>question</b>: Sleipnir gives it the question alone, no project file, and refuses its tools. <b>read</b>: it may also read the asking agent’s folder, never change it. It runs with your own permissions, which Sleipnir does not confine, and is told to keep to this. A question is cheap next to a delegated task, and leaves this machine.',
    review: 'Code an agent changed is reviewed by a child on a model of another family before it answers (<span class="mono">--review</span>). <b>cross-family</b>: the default, a reviewer of a family that wrote none of it. <b>any</b>: a review by any child. <b>off</b>: no review.',
    mode: 'What the session may do without asking. Each mode says what it allows; bypass and yolo are for work where a mistake is cheap.',
  };
  /** Examples of allow rules, each with what it lets through; the first is the server's own preset (its summary comes with the defaults). */
  const RULE_EXAMPLES = [
    ['tests', 'the build and test commands of most projects, and a Python virtual environment in the workspace (no other install)'],
    ['Bash(go test:*)', 'the command go test, with any arguments'],
    ['Bash(npm run build)', 'exactly that command, nothing more'],
    ['Edit(docs/**)', 'editing files under docs/'],
    ['WebFetch(domain:pkg.go.dev)', 'fetching pages from one website'],
  ];
  /** Why a typed allow rule cannot be one, or '': a tool name, optionally with a pattern in parentheses (the server checks the rest). */
  const ruleProblem = v => /^[A-Za-z_][\w.:-]*(\([\s\S]*\))?$/.test(v) ? '' : '“' + v + '” is not a rule. Write a tool name, or a tool name with a pattern in parentheses, like Bash(go test:*).';
  dialogs.ruleProblem = ruleProblem;
  const FOLDER_START = /^([\\/]|[A-Za-z]:[\\/])/;
  /** What the New session dialog held when it was closed without starting: it opens with it again (Start over clears it). */
  let nsDraft = null;
  dialogs.newSession = function (seed) {
    if (SL.data) { SL.data.load('projects'); SL.data.load('models'); SL.data.load('agents'); SL.data.load('frontier'); }
    /* a seed's value left undefined (a recorded session that names no folder) keeps the default rather than erasing it */
    const restored = !seed && !!nsDraft, st = restored ? cloneState(nsDraft) : Object.assign(seedOf(), Object.fromEntries(Object.entries(seed || {}).filter(([, v]) => v !== undefined))), folder = ui.folder;
    delete st.swarm;   /* an older caller names a team size: a session has the main agent and the children it starts */
    if (!st.agents || !Array.isArray(st.agents.models)) st.agents = { maxConcurrent: '', maxDepth: '', models: [] };
    const models = () => { const l = D.models.map(m => m.ref); if (st.model && l.indexOf(st.model) < 0) l.unshift(st.model); return l; };
    /** the lesson memory's search: keywords only, or an embeddings model of a provider with a key (the embedder role's model) */
    const embedderOpts = () => U.modelOptions((D.embedders || []).slice(), (st.roleModels || {}).embedder || '', { blank: 'keywords only' });
    /** the memory's reranker: the reranking models of the providers that have a key; the blank choice overrides nothing (a configured reranker takes over) */
    const rerankerOpts = () => U.modelOptions((D.rerankers || []).slice(), (st.roleModels || {}).reranker || '', { blank: 'none' });
    /** under the model list when it is empty: no provider has a key yet (the server lists only the models a key can use), and where to add one */
    const noModelHint = () => models().length ? '' : 'No model to choose: no provider has a key yet. <button class="lnk" type="button" data-ns-providers>Add one in Settings › Connections</button>';
    /** under the reranker select when the catalogue holds none: said, and refreshed when the catalogue arrives (a dialog opened first stays accurate) */
    const rerankerWhy = () => (D.rerankers || []).length ? '' : 'No reranking model is available: memory searches run without reranking.';
    /* the list shows its first model when none is chosen: that model is the one that starts (the catalogue may come after the seed) */
    const adopt = () => { if (!st.model) st.model = firstModel(); };
    adopt();
    let fm = null;
    const fstate = () => (fm ? fm.state() : null);
    const quiet = () => st.mode === 'bypass' || st.mode === 'yolo';   // these modes never ask: an allow rule has nothing to answer
    const rulesNow = () => (quiet() ? [] : st.rules);
    const cli = () => { const s = fstate(), d = folder.describe(s); return dialogs.cliLine(Object.assign({}, st, { rules: rulesNow(), cwd: s ? s.path : st.cwd, makeDir: !!s && !s.exists && d.level === 'new', makeParents: !!d.parents, makeGit: d.git === 'offer' && !!st.gitInit })); };
    const help = (key, about) => ui.help(NS_HELP[key], about);
    const opt = (k, flag, about) => '<div class="nsopt"><label class="chk"><input type="checkbox" data-k="' + k + '"' + (st[k] ? ' checked' : '') + '> ' + flag + '</label>' + help(k, about) + '</div>';
    /* a button that says what it does when it is hovered or focused */
    const chip = (attr, cmd, why) => '<button type="button" class="nschip mono" ' + attr + '="' + esc(cmd) + '"' + ui.helpAttr(why) + '>' + esc(cmd) + '</button>';
    const ruleEx = RULE_EXAMPLES.map(([r, why]) => chip('data-ex', r, r === 'tests' && st.testsSummary ? 'the build and test commands of ' + esc(st.testsSummary) : why)).join('');
    /* the Agents section: the choice, and with Custom the limits and the models each kind of work may run on */
    const agMode = (v, label) => '<button type="button" data-nsag="' + v + '" aria-pressed="' + (st.agentsMode === v) + '">' + label + '</button>';
    const agentsHtml = '<div class="seg" role="group" aria-label="Child agents">' + agMode('settings', 'My settings') + agMode('custom', 'Custom') + agMode('off', 'None') + '</div>' +
      '<div class="nsagc" id="nsAgCustom"><div class="nsagcaps"><label>at once <input id="nsAgMax" type="number" min="0" step="1" value="' + esc(st.agents.maxConcurrent) + '" aria-label="Most child agents running at once"></label><label>depth <input id="nsAgDepth" type="number" min="0" step="1" value="' + esc(st.agents.maxDepth) + '" aria-label="How deep delegation goes"></label></div>' +
      '<div class="nsagrev"><span class="lab">review</span>' + seg('review', ['cross-family', 'any', 'off'], st.review || 'cross-family') + help('review', 'the review mode') + '</div>' +
      '<div class="agm" id="nsAgRows"></div><button type="button" class="btn sm" id="nsAgAdd">+ Add a model</button></div><small class="hint" id="nsAgWhy"></small>';
    /* frontier help for this session: off unless checked (or on for every session in Settings › Agents), then what the frontier agent
     * sees, how many questions and when to ask (a preset of the server's, then the person's words) */
    const frPresets = () => (D.frontier && D.frontier.presets && D.frontier.presets.length ? D.frontier.presets : [{ id: 'stuck', name: 'When stuck', text: '' }]);
    /* drawn again when the saved settings arrive (the dialog may open before they are loaded): it shows what the session will take, and
     * with frontier help saved on, the box stays open for this session's own access, questions and guidance */
    const frontierHtml = () => {
      const v = dialogs.frontierShown(st), g = v.guidance, preset = frPresets().find(p => p.id === g);
      return '<label class="chk"><input type="checkbox" id="nsFrontier" data-k="frontier"' + (v.on ? ' checked' : '') + (v.inherited ? ' disabled' : '') + '> Let the agents ask Claude Code or Codex a question</label>' +
        (v.inherited ? '<small class="hint">on for every session in Settings › Agents; what follows is this session’s</small>' : '') +
        '<div class="nsfr" id="nsFrBox"' + (v.on ? '' : ' hidden') + '><div class="nsagrev"><span class="lab">sees</span>' + seg('frontier-access', ['question', 'read'], v.access) + '</div>' +
        '<div class="nsagcaps"><label>questions <input id="nsFrCalls" type="number" min="0" step="1" value="' + esc(st.frontierCalls || '') + '" placeholder="' + v.calls + '" aria-label="Questions the session may ask"></label>' +
        '<label>when <select id="nsFrPreset" aria-label="When to ask">' + frPresets().map(p => '<option value="' + esc(p.id) + '"' + (g === p.id ? ' selected' : '') + '>' + esc(p.name) + '</option>').join('') + '<option value=""' + (preset ? '' : ' selected') + '>my own words</option></select></label></div>' +
        '<textarea id="nsFrGuidance" rows="3" aria-label="When to ask, in words">' + esc(preset ? preset.text : g) + '</textarea></div>';
    };
    let started = false;
    ui.modal({ title: 'New session', kicker: '+ chat flags', desc: 'one tab = one sleipnir session: its own conversation, agents, log, folder and budget', wide: true, color: 'var(--accent)', focus: '#nsName', sticky: true,
      onClose: () => { nsDraft = started ? null : cloneState(st); }, body:
      (st.error ? '<p class="nserr err" role="alert">' + esc(st.error) + '</p>' : '') + (st.resume ? '<p class="stubnote mono" style="margin:0 0 8px">resume ' + esc(st.resume) + '</p>' : '') +
      '<div class="g2 ns"><div>' + field('what it is', '<div class="seg" role="group" aria-label="What the session is">' + SESSION_KINDS.map(k => '<button type="button" data-seg="kind" data-v="' + k[0] + '" aria-pressed="' + (st.kind === k[0]) + '">' + esc(k[1]) + '</button>').join('') + '</div><div class="nsd warm" id="nsKindOff" role="status" hidden></div>', '', help('kind', 'what it is')) + '<h3 class="lab nsh">Project</h3>' + field('name', inp('nsName', st.name, 'aria-label="Session name"'), '', help('name', 'the name')) +
      field('folder (--cwd)', folder.html(st.cwd), '', help('folder', 'the folder')) + '<div class="nsgit" id="nsGitRow" hidden><label class="chk"><input type="checkbox" id="nsGit" data-k="gitInit"' + (st.gitInit ? ' checked' : '') + '> git init</label>' + help('git', 'git init') + '</div>' +
      field('model (--model)', '<select id="nsModel" aria-label="Model">' + U.modelOptions(models(), st.model) + '</select><div class="nsd" id="nsModelHint" role="status">' + noModelHint() + '</div>', '', help('model', 'the model')) +
      '<section id="nsAgents" aria-label="Agents"><h3 class="lab nsh">Agents</h3>' + field('child agents (--agents-max, --agents-depth, --agent-model, --no-agents)', agentsHtml, '', help('agents', 'child agents')) + field('frontier help (--frontier, --frontier-access, --frontier-calls, --frontier-guidance)', '<div id="nsFrWrap">' + frontierHtml() + '</div>', '', help('frontier', 'frontier help')) + '</section>' +
      '<div id="nsKindBox"></div><div id="nsChatGoal">' + field('first goal (optional)', '<textarea id="nsGoal" rows="3" placeholder="e.g. add pagination to the orders endpoint, with tests" aria-label="Goal">' + esc(st.goalText) + '</textarea>', '', help('goal', 'the first goal')) +
      (researchOn() ? field('research first (--research)', seg('research', ['off', 'quick', 'standard', 'deep'], st.research) + '<small class="hint" id="nsResWhy" role="status"></small>', '', help('research', 'research first')) : '') + '</div>' +
      '</div><div><h3 class="lab nsh">Permissions and limits</h3>' +
      '<section class="nsmodefld" aria-label="Permission mode">' + field('mode (--mode)', modePick(st.mode), '', help('mode', 'a mode')) + '</section>' +
      field('GitHub access (--git)', '<div class="seg" role="group" aria-label="GitHub access">' + GIT_MODES.map(([v, l]) => '<button type="button" data-seg="git" data-v="' + v + '" aria-pressed="' + (st.git === v) + '" title="' + esc(l + ': ' + GIT_WORDS[v]) + '">' + l + '</button>').join('') + '</div>', '', help('git', 'GitHub access')) +
      field('pre-approve actions (--allow)', '<div class="nsd nsquiet" id="nsRuleOff" role="status" hidden>' + NS_HELP.quiet + '</div><fieldset class="nsfs" id="nsRuleSet"><div class="field-row" style="margin:0"><input id="nsRule" type="text" placeholder="tests, Bash(go test:*)" aria-label="Allow rule" spellcheck="false" autocomplete="off"><button class="btn sm" type="button" id="nsAddRule">Add</button></div><div class="nserr err" id="nsRuleErr" role="alert" hidden></div><div id="nsRules" class="tags"></div><div class="chips" id="nsRuleEx">' + ruleEx + '</div></fieldset>', '', help('allow', 'a pre-approved action')) +
      field('budget (--budget-usd)', inp('nsBudget', st.budget, 'inputmode="decimal" aria-label="Budget in dollars"'), '', help('budget', 'the budget')) +
      '<details class="nsmore" id="nsMore"' + (st.trustProject || st.noMcp || st.noMemory || st.sandbox || st.sandboxNetwork || st.compactAt != null || (st.roleModels || {}).embedder || (st.roleModels || {}).reranker ? ' open' : '') + '><summary>More options <span class="dim">trust, tool servers, memory, sandbox, compaction</span></summary>' +
      field('trust, tools and memory', opt('trustProject', 'Trust the project <span class="flg2">--trust-project</span>', '--trust-project') + opt('noMcp', 'No tool servers <span class="flg2">--no-mcp</span>', '--no-mcp') + opt('noMemory', 'No global memory <span class="flg2">--no-memory</span>', '--no-memory')) +
      field('lesson memory (--role-model embedder=…)', '<select id="nsEmbedder" aria-label="Lesson memory search">' + embedderOpts() + '</select>', '', help('embedder', 'the lesson memory')) +
      field('reranker (--role-model reranker=…)', '<select id="nsReranker" aria-label="Memory reranker">' + rerankerOpts() + '</select><span class="dim" id="nsRerankerWhy">' + rerankerWhy() + '</span>', '', help('reranker', 'the reranker')) +
      field('sandbox (--sandbox)', inp('nsSandbox', st.sandbox, 'aria-label="sandbox" placeholder="empty: commands run on this machine; docker or docker=IMAGE" spellcheck="false" autocomplete="off"') + opt('sandboxNetwork', 'Network in the sandbox <span class="flg2">--sandbox-network</span>', '--sandbox-network') + '<div class="nserr err" id="nsBoxWhy" role="alert" hidden><span></span> <button type="button" class="lnk" data-ns-nobox>Start without the sandbox</button></div>', '', help('sandbox', 'the sandbox')) +
      field('compaction at (--compact-at)', '<div class="nscompact"><input id="nsCompact" type="range" min="10" max="90" step="1" value="' + (st.compactAt != null ? st.compactAt : st.compactAtBase || 25) + '" aria-label="Compaction share, percent of each model’s context window"><span class="nscv"><output id="nsCompactOut" for="nsCompact"></output><button type="button" class="btn sm" id="nsCompactReset" hidden>default</button></span></div>', '', help('compactAt', 'the compaction share')) + '</details>' +
      '</div></div>' +
      '<h3 class="lab nsclih">Command line</h3><pre class="pre cli" id="nsCli"></pre><p class="nserr err" id="nsErr" role="alert" hidden></p><div class="row2 nsfoot"><button class="btn" type="button" id="nsCopy">Copy the command</button>' + (restored ? '<button class="btn" type="button" id="nsOver" title="what you typed last time is kept until you start or start over">Start over</button>' : '') + '<span class="sp"></span><button class="btn" type="button" data-close>Cancel</button><button class="btn pri" type="button" id="nsStart">Start the session</button></div>',
      onMount(b, sc, close) {
        const paintAgents = () => {
          $$('[data-nsag]', b).forEach(x => x.setAttribute('aria-pressed', String(x.dataset.nsag === st.agentsMode)));
          const c = $('#nsAgCustom', b); c.hidden = st.agentsMode !== 'custom';
          const rows = $('#nsAgRows', b), h = dialogs.agentRowsHtml(st.agents.models, 'nsAg', { none: 'No model listed: every child agent runs on the session’s model, for every kind of work.' }), k = JSON.stringify([st.agents.models, D.models.length, kinds()]);
          if (rows._k !== k) { rows._k = k; rows.innerHTML = h; }
          const w = $('#nsAgWhy', b), sv = D.agents && D.agents.saved;
          w.textContent = st.agentsMode === 'off' ? 'The agent tool refuses to start child agents in this session.' : st.agentsMode === 'custom' ? 'Empty limits take your settings’ (or the built-in ' + ((D.agents && D.agents.defaults && D.agents.defaults.maxConcurrent) || 64) + ' at once, depth ' + ((D.agents && D.agents.defaults && D.agents.defaults.maxDepth) || 3) + '). Models are tried in this order for each kind of work; none checked means any.'
            : sv ? 'Your settings: ' + (sv.off ? 'delegation off' : (sv.models && sv.models.length ? sv.models.length + ' model' + (sv.models.length === 1 ? '' : 's') : 'children on the session’s model') + (sv.maxConcurrent ? ', ' + sv.maxConcurrent + ' at once' : '')) + '.' : 'The policy of Settings › Agents.';
          /* cross-family review with no model of another family to review on reviews nothing: said, not left silent */
          const lonely = st.agentsMode === 'custom' && (st.review || 'cross-family') === 'cross-family' && !st.agents.models.some(x => x && String(x.model || '').trim());
          if (lonely) w.textContent += ' Cross-family review needs a model of another family: none is listed, so nothing will be reviewed. Add one, or choose any.';
          w.classList.toggle('warm', lonely);
        };
        /* the fields of the kind of session: a mode's own question, focus or target, and its depth, instead of a first goal */
    const kindBox = () => {
      const k = SESSION_KINDS.find(x => x[0] === st.kind) || SESSION_KINDS[0]; if (k[0] === 'chat') return '';
      if (!k[3].includes(st.kindDepth)) st.kindDepth = 'standard';
      const depth = field('depth', '<div class="seg" role="group" aria-label="Depth">' + k[3].map(d => '<button type="button" data-seg="kindDepth" data-v="' + d + '" aria-pressed="' + (st.kindDepth === d) + '">' + d + '</button>').join('') + '</div>', '', '');
      if (k[0] === 'research') return field('question', '<textarea id="nsKQ" rows="3" placeholder="e.g. how do the leading Rust web frameworks compare for a small API?" aria-label="Research question">' + esc(st.kindText) + '</textarea>', '', '') + depth;
      if (k[0] === 'scan') return field('focus (optional)', '<input id="nsKQ" type="text" value="' + esc(st.kindText) + '" placeholder="e.g. the authentication code" aria-label="Scan focus">', '', '') + depth;
      return field('target', '<input id="nsKT" type="text" value="' + esc(st.target) + '" placeholder="https://staging.example.test" aria-label="Pentest target" spellcheck="false" autocomplete="off">', '', '') + field('what the test is for (optional)', '<input id="nsKQ" type="text" value="' + esc(st.kindText) + '" aria-label="Test goal">', '', '') + depth;
    };
    let kindShown = null;
    const paintKind = () => {
      const kb = $('#nsKindBox', b); if (!kb) return;
      if (kindShown !== st.kind) { kindShown = st.kind; kb.innerHTML = kindBox(); }
      else $$('[data-seg="kindDepth"]', kb).forEach(y => y.setAttribute('aria-pressed', String(y.dataset.v === st.kindDepth)));
      const cg = $('#nsChatGoal', b); if (cg) cg.hidden = st.kind !== 'chat';
      const k = SESSION_KINDS.find(x => x[0] === st.kind) || SESSION_KINDS[0], w = $('#nsKindWhy', b); if (w) w.textContent = k[4] + (k[0] === 'chat' ? '' : '; it runs as a session of its own, with every option below, and the sidebar marks it');
      /* a mode whose plugin is off says so before it starts, and what starting it changes */
      const off = kindOff(k[2]), o = $('#nsKindOff', b); o.hidden = !off.length;
      const names = off.map(p => p.title).join(' and '), held = off.find(p => HELD.has(p.layer));
      /* a plugin turned off above your settings (the project, the environment, a flag) is not turned on by starting: said so first */
      o.textContent = held ? 'Off by ' + SL.plugins.LAYER[held.layer] + ': ' + held.title + '. Your settings do not change that: see the Plugins page.' : off.length ? 'Off in your settings: ' + names + '. Starting turns ' + (off.length > 1 ? 'them' : 'it') + ' on for every session you start from now on; sessions already open are not changed. The Plugins page turns ' + (off.length > 1 ? 'them' : 'it') + ' off again.' : '';
      $('#nsStart', b).textContent = k[0] === 'chat' ? 'Start the session' : (off.length ? 'Turn on and start the ' : 'Start the ') + k[1].toLowerCase();
    };
    /* an empty name is the folder's name on the server: the placeholder shows the one the session would get */
    const folderName = () => { const s = fstate(), p = String((s && s.path) || st.cwd || '').replace(/[\\/]+$/, ''); return p.split(/[\\/]/).pop() || ''; };
    const paint = () => {
      paintKind();
      const nm = $('#nsName', b); if (nm) nm.placeholder = folderName() || "the folder's name";
          $('#nsCli', b).innerHTML = esc(cli()).replace(/--mode (bypass|yolo)/, '<span class="cli-danger">--mode $1</span>'); paintMode(b, st.mode);
          $('#nsRules', b).innerHTML = st.rules.map((r, i) => '<span class="tag">' + esc(r) + ' <button type="button" data-rr="' + i + '" aria-label="remove ' + esc(r) + '">×</button></span>').join('');
          $('#nsGitRow', b).hidden = folder.describe(fstate()).git !== 'offer';
          $('#nsEmbedder', b).disabled = !!st.noMemory;   // no memory: no lessons to search
          $('#nsRuleSet', b).disabled = quiet(); $('#nsRuleOff', b).hidden = !quiet();
          /* the compaction share: the slider at the share (the default's place when none was chosen), what it means beside it, and a way back to the default */
          const cs = $('#nsCompact', b), cpos = String(st.compactAt != null ? st.compactAt : st.compactAtBase || 25), ctext = dialogs.compactAtText(st);
          if (cs.value !== cpos) cs.value = cpos; cs.setAttribute('aria-valuetext', ctext); $('#nsCompactOut', b).textContent = ctext; $('#nsCompactReset', b).hidden = st.compactAt == null;
          const rw = $('#nsResWhy', b); if (rw) { const on = !!RESEARCH_FIRST[st.research]; rw.hidden = !on; rw.className = 'hint' + (on && !st.goalText.trim() ? ' warm' : ''); rw.textContent = !on ? '' : st.goalText.trim() ? RESEARCH_FIRST[st.research] + ', then the build' : 'needs a first goal: there is nothing to research without one'; }
          paintAgents(); paintBox();
        };
        /* a sandbox this machine cannot start is said under its field, with the way out, before the session fails on it */
        let box = null;
        const noBox = () => !!st.sandbox && !!box && !box.available;
        const paintBox = () => {
          const w = $('#nsBoxWhy', b); if (!w) return; w.hidden = !noBox(); if (noBox()) $('#nsMore', b).open = true;
          const t = noBox() ? 'This machine cannot start a sandbox: ' + (box.why || 'the docker command does not answer') + '. Install Docker, or start without the sandbox: the commands then run on this machine.' : '';
          if (w.firstChild.textContent !== t) w.firstChild.textContent = t;
        };
        if (SL.api) SL.api.get('/api/sandbox').then(r => { if (!sc.alive || !r || !r.ok || !r.data) return; box = r.data; paint(); });
        ui.helpMount(b, sc);
        fm = folder.mount(b, sc, st, { projects: () => D.extra.projects || [], onState: () => paint() }); paint();
        const ruleErr = msg => { const e = $('#nsRuleErr', b); e.hidden = !msg; e.textContent = msg || ''; };
        /* a rule typed or clicked is added once; a typed one that cannot be a rule is said so and kept in its field */
        const addRule = v => { v = String(v).trim(); if (!v || quiet()) return true; const bad = ruleProblem(v); ruleErr(bad); if (bad) return false; if (!st.rules.includes(v)) st.rules.push(v); return true; };
        // Checkbox input precedes change; repainting here would restore the old checked state before change reads it.
        sc.listen(b, 'input', e => {
          const t = e.target; if (t.dataset.k || t.dataset.agk) return;
          if (t.dataset.agm) { dialogs.agentRowsEdit(st.agents.models, t); $('#nsCli', b).innerHTML = esc(cli()); return; }
          if (t.id === 'nsKQ') { st.kindText = t.value; return; } if (t.id === 'nsKT') { st.target = t.value; return; }
      if (t.id === 'nsName') st.name = t.value; else if (t.id === 'nsBudget') st.budget = t.value.trim(); else if (t.id === 'nsSandbox') st.sandbox = t.value.trim(); else if (t.id === 'nsCompact') st.compactAt = Math.round(Number(t.value)); else if (t.id === 'nsGoal') st.goalText = t.value; else if (t.id === 'nsRule') ruleErr('');
          else if (t.id === 'nsAgMax') st.agents.maxConcurrent = t.value; else if (t.id === 'nsAgDepth') st.agents.maxDepth = t.value;
          else if (t.id === 'nsFrCalls') st.frontierCalls = t.value; else if (t.id === 'nsFrGuidance') { const g = t.value.trim(), p = frPresets().find(x => x.text === g); st.frontierGuidance = p ? p.id : g; }
          paint();
        });
        sc.listen(b, 'change', e => { const t = e.target; if (t.id === 'nsFrPreset') { const ta = $('#nsFrGuidance', b); if (t.value) { st.frontierGuidance = t.value; const p = frPresets().find(x => x.id === t.value); if (ta && p) ta.value = p.text; } else if (ta && ta.value.trim()) st.frontierGuidance = ta.value.trim(); paint(); if (!t.value) { const x = $('#nsFrGuidance', b); if (x) x.focus(); } return; } if (t.id === 'nsFrontier') { const box = $('#nsFrBox', b); if (box) box.hidden = !t.checked && !dialogs.frontierShown(st).inherited; } if (t.id === 'nsModel') st.model = t.value; else if (t.id === 'nsEmbedder') { st.roleModels = Object.assign({}, st.roleModels); if (t.value) st.roleModels.embedder = t.value; else delete st.roleModels.embedder; } else if (t.id === 'nsReranker') { st.roleModels = Object.assign({}, st.roleModels); if (t.value) st.roleModels.reranker = t.value; else delete st.roleModels.reranker; } else if (t.dataset.agk) dialogs.agentRowsEdit(st.agents.models, t); else if (t.dataset.k) st[t.dataset.k] = t.checked; paint(); });
        sc.on('models-changed', () => {
          adopt();
          $('#nsModel', b).innerHTML = U.modelOptions(models(), st.model);
          $('#nsModelHint', b).innerHTML = noModelHint(); $('#nsEmbedder', b).innerHTML = embedderOpts(); $('#nsReranker', b).innerHTML = rerankerOpts(); $('#nsRerankerWhy', b).textContent = rerankerWhy();
          paint();
        });
        sc.on('data', w => { if (w === 'frontier') { const fw = $('#nsFrWrap', b); if (fw) fw.innerHTML = frontierHtml(); } if (w === 'agents' || w === 'frontier') paint(); }); sc.on('plugins-changed', () => paint());
        sc.listen(b, 'click', e => {
          if (e.target.closest('[data-ns-providers]')) { close(); ui.settingsPage('providers'); return; }
          if (e.target.closest('[data-ns-nobox]')) { st.sandbox = ''; st.sandboxNetwork = false; $('#nsSandbox', b).value = ''; const n = $('[data-k="sandboxNetwork"]', b); if (n) n.checked = false; paint(); return; }
          const ag = e.target.closest('[data-nsag]'); if (ag) { st.agentsMode = ag.dataset.nsag; paint(); return; }
          if (e.target.closest('#nsAgAdd')) { st.agents.models.push({ model: '', work: [] }); paint(); const ins = $$('#nsAgRows .agm-model', b); if (ins.length) ins[ins.length - 1].focus(); return; }
          if (e.target.closest('[data-agrm],[data-agmv]')) { if (dialogs.agentRowsEdit(st.agents.models, e.target)) paint(); return; }
          const mr = e.target.closest('[data-nsmode]'); if (mr) { st.mode = mr.dataset.nsmode; paint(); return; }
          if (e.target.closest('#nsCompactReset')) { st.compactAt = null; paint(); $('#nsCompact', b).focus(); return; }
          const x = e.target.closest('[data-seg]'); if (x) { if (x.disabled) return; st[x.dataset.seg] = x.dataset.v; $$('[data-seg="' + x.dataset.seg + '"]', b).forEach(y => y.setAttribute('aria-pressed', y === x)); paint(); return; }
          const ex = e.target.closest('[data-ex]'); if (ex) { if (!quiet()) addRule(ex.dataset.ex); paint(); return; }
          const rr = e.target.closest('[data-rr]'); if (rr && !quiet()) { st.rules.splice(+rr.dataset.rr, 1); paint(); }
        });
        sc.listen($('#nsModes', b), 'keydown', e => { const k = e.key; if (!/^(Arrow(Up|Down|Left|Right)|Home|End)$/.test(k)) return; e.preventDefault(); const rs = $$('[data-nsmode]', b), f = rs.indexOf(document.activeElement), i = f >= 0 ? f : rs.findIndex(r => r.dataset.nsmode === st.mode), j = k === 'Home' ? 0 : k === 'End' ? rs.length - 1 : (i + (/Down|Right/.test(k) ? 1 : rs.length - 1)) % rs.length; st.mode = rs[j].dataset.nsmode; paint(); rs[j].focus(); });
        const addTyped = () => { const f = $('#nsRule', b); if (addRule(f.value)) f.value = ''; paint(); };
        sc.listen($('#nsAddRule', b), 'click', addTyped); sc.listen($('#nsRule', b), 'keydown', e => { if (e.key === 'Enter') { e.preventDefault(); addTyped(); } });
        sc.listen($('#nsCopy', b), 'click', () => U.copy(cli()).then(ok => ui.toast(ok ? 'command copied' : 'copy is not available here', ok ? 'ok' : 'warm')));
        let starting = false;
        /* what stops a start is said over the buttons (and in a toast): never only somewhere the person is not looking */
        const stop = msg => { const e = $('#nsErr', b); e.textContent = msg; e.hidden = false; e.scrollIntoView && e.scrollIntoView({ block: 'nearest' }); ui.toast(msg, 'err'); };
        sc.listen(b, 'input', () => { const e = $('#nsErr', b); if (e && !e.hidden) e.hidden = true; });
        const over = $('#nsOver', b); if (over) sc.listen(over, 'click', () => { nsDraft = null; started = true; close(); dialogs.newSession(); });
        sc.listen($('#nsStart', b), 'click', () => {
          if (starting) return;
          const kstart = dialogs.kindStart(st);
      if (st.kind === 'research' && !kstart.question) { stop('Write the question to research.'); const q = $('#nsKQ', b); if (q) q.focus(); return; }
      if (st.kind === 'pentest' && !kstart.target) { stop('Name the target to test.'); const q = $('#nsKT', b); if (q) q.focus(); return; }
      if (Array.from(dialogs.goalSent(st)).length > SL.goalMax()) { stop('The goal is longer than ' + SL.goalMax().toLocaleString('en') + ' characters. Shorten it before starting.'); return; }
          const bud = st.budget === 'off' || st.budget === '' ? 0 : parseFloat(st.budget); if (st.budget !== 'off' && st.budget !== '' && !(bud > 0)) { stop('The budget is a number of dollars, or off.'); return; }
          /* what was typed but not added yet is part of what starts (an allow rule in its field) */
          const pending = $('#nsRule', b); if (!quiet() && !addRule(pending.value)) return; if (!quiet()) pending.value = '';
          if (noBox()) { stop('No sandbox can start on this machine: install Docker, or start without the sandbox.'); $('#nsBoxWhy', b).scrollIntoView({ block: 'nearest' }); return; }
          starting = true;
          /* the folder is what the server says it is for the text in the box (asked now when it was not yet): a path that cannot start a session stops here */
          fm.ensure().then(async state => {
            if (!sc.alive) return;   /* cancelled while the folder was being checked: nothing starts */
            const d = folder.describe(state), typed = st.cwd.trim();
            if (d.level === 'bad') { starting = false; stop(d.lead + ' Choose another folder.'); return; }
            if (!state && !FOLDER_START.test(typed)) { starting = false; stop('The server could not check that folder: write its full path.'); return; }
            const still = kstart ? await kindTurnOn(st.kind) : ''; if (!sc.alive) return; if (still) { starting = false; stop(still); return; }
            const spec = { name: st.name.trim() || undefined, cwd: state ? state.path : typed, model: st.model, mode: st.mode, rules: rulesNow(), trustProject: st.trustProject, noMcp: st.noMcp, noMemory: st.noMemory, sandbox: st.sandbox || undefined, sandboxNetwork: !!st.sandbox && st.sandboxNetwork || undefined, goalText: kstart ? undefined : dialogs.goalSent(st) || undefined, effort: st.effort, roleModels: Object.assign({}, st.roleModels), git: dialogs.gitSent(st) || undefined };
            const ag = dialogs.agentsSent(st); if (ag) spec.agents = ag;   /* absent: the configuration's agents section */
            const fr = dialogs.frontierSent(st); if (fr) spec.frontier = fr;   /* absent: the configuration's agents.frontier */
            spec.budget = bud > 0 ? bud : 0;   // 0 is off: the server does not put its own cap on the session
            const ca = dialogs.compactAtSent(st); if (ca) spec.compactAt = ca;   // the share the session takes anyway is not sent: the configuration keeps it
            if (st.resume) spec.resume = st.resume;
            const raises = [];
            if (state && !state.exists) { spec.createDir = true; if (d.parents) spec.createParents = true; raises.push('make the folder ' + spec.cwd + (d.parents ? ', with the folders above it' : '')); } else if (state && !state.known) raises.push('work in ' + spec.cwd + ', a folder this server has not worked in');
            if (d.git === 'offer' && st.gitInit) { spec.gitInit = true; raises.push('make ' + spec.cwd + ' a git repository'); }
            /* the dialog gives way to the trust step and the confirmation; when the server does not start the session it opens again as it
               was, with why under its title */
            const again = cloneState(st);
            if (kstart && !spec.name) spec.name = (st.kind === 'scan' ? 'scan ' + (spec.cwd.split('/').filter(Boolean).pop() || '') : st.kind + ' ' + (st.kind === 'pentest' ? kstart.target : kstart.question).replace(/^https?:[/][/]/, '')).replace(/[^\w .-]+/g, ' ').slice(0, 40).trim();
        started = true; close(); start(spec, { raises }).then(res => { const tid = res && res.ok && res.data && res.data.tab && res.data.tab.id; if (tid && kstart) startKind(tid, st.kind, kstart); if (res && !res.ok) dialogs.newSession(Object.assign(again, { error: res.declined ? 'not started: the trust step or the confirmation was declined' : 'not started: ' + (res.message || res.why || 'the server refused it') })); });
          });
        });
      } });
  };
  /* ---------- the server's confirmation of what a request raises (any request: SL.api asks through this) ---------- */
  const ASK_TITLE = [[/^\/api\/permissions\/mode$/, 'Set the default mode'], [/^\/api\/sessions$/, 'Start the session'], [/^\/api\/sessions\/resume$/, 'Resume the session'], [/\/restart$/, 'Start again'], [/\/mode$/, 'Set the mode'], [/\/rules\/remove$/, 'Remove the rule'], [/\/rules$/, 'Add the rule'], [/\/command$/, 'Run the command'], [/\/ws\/restore/, 'Restore the files']];
  const TYPE_TEXT = { yolo: 'yolo asks nothing, the very dangerous included; deny rules and guarded paths still refuse. For sandboxes. Type yolo to confirm.', bypass: 'bypass asks nothing except about the very dangerous; deny rules still apply. Type bypass to confirm.' };
  /**
   * The person's answer to what the server says a request raises ({scope, reasons, message, method, path} -> Promise<boolean>): the
   * standard confirm with the server's reasons; a dangerous mode is confirmed by typing its name, as in the Mode sheet, except when the
   * request is the New session dialog's own start, where choosing the mode in the dialog is the confirmation (its own warning says so).
   */
  function askConfirm(o) {
    /* a long list of allow rules is shown as one line; the tests preset is named as such, which needs its rules (the Permissions cache) */
    const long = (o.reasons || []).some(r => /^allow /.test(String(r)) && ui.approvals.ruleList(String(r).slice(6)).length > LONG_RULES);
    const need = long && !(D.testsPreset && D.testsPreset.length) && SL.data && SL.sessions && SL.sessions.active && !SL.sessions.active.placeholder && !SL.sessions.active.recorded;
    if (!need) return askConfirmNow(o);
    return Promise.race([SL.data.load('permissions').catch(() => false), new Promise(r => setTimeout(r, 1500))]).then(() => askConfirmNow(o));
  }
  /** More allow rules than this in one reason are one line that opens to the list. */
  const LONG_RULES = 6;
  /** The tools the tests preset covers, in a few words (the server's summary before its colon, else the commands of its rules): "go, cargo, npm…". */
  function presetTools(rules) {
    const d = SL.live && SL.live.defaults && SL.live.defaults(), sum = d && d.testsPreset ? String(d.testsPreset).split(':')[0] : '';
    const words = sum ? sum.split(/,\s*|\s+and\s+/).map(w => w.trim()).filter(Boolean) : rules.map(r => (/^Bash\(([^\s:)]+)/.exec(r) || [])[1]).filter((w, i, a) => w && a.indexOf(w) === i);
    return words.slice(0, 3).join(', ') + (words.length > 3 ? '…' : '');
  }
  /**
   * The reasons of a confirmation as the dialog lists them: every reason on a line of its own, except that the rules of an "allow …" reason
   * that names more than LONG_RULES are one line at the end with their count and a ▸ that shows them all, and the rules of the tests
   * preset (all of them, D.testsPreset) are one line of their own ("allow the tests preset: …"). Returns {lines: the short reasons,
   * groups: [{label, html, rules}] of the long ones (html: the label's markup, the rules in it marked as a reason is)}.
   */
  function confirmReasons(reasons) {
    const preset = (D.testsPreset || []).map(String), lines = [], groups = [];
    reasons.forEach(r => {
      const m = /^allow ([\s\S]+)$/.exec(r); if (!m) { lines.push(r); return; }
      let rules = ui.approvals.ruleList(m[1]);
      if (preset.length && preset.every(p => rules.includes(p))) { groups.push({ label: 'allow the tests preset: build and test commands of ' + presetTools(preset) + ' (' + preset.length + ' rules)', html: esc('allow the tests preset: build and test commands of ' + presetTools(preset) + ' (' + preset.length + ' rules)'), rules: preset }); rules = rules.filter(x => !preset.includes(x)); }
      if (!rules.length) return;
      if (rules.length > LONG_RULES) groups.push({ label: 'allow ' + rules.length + ' rules: ' + rules.slice(0, 2).join(', ') + '…', html: 'allow ' + rules.length + ' rules: ' + ui.longText.mark(rules.slice(0, 2).join(', ')) + '…', rules }); else lines.push('allow ' + rules.join(', '));
    });
    return { lines, groups };
  }
  dialogs.confirmReasons = confirmReasons;
  function askConfirmNow(o) {
    return new Promise(resolve => {
      let done = false; const finish = v => { if (!done) { done = true; resolve(v); } };
      const test = /^pentest:/.test(o.scope || ''); const path = String(o.path || '').split('?')[0], fromNew = o.method === 'POST' && path === '/api/sessions';
      const dm = ((o.reasons || []).map(r => /^permission mode (bypass|yolo)$/.exec(r)).find(Boolean) || [])[1], typed = !!dm && !fromNew;
      const t = ASK_TITLE.find(x => x[0].test(path)), S = SL.sessions && SL.sessions.active, every = path === '/api/permissions/mode', who = every ? 'every new session' : S && !S.placeholder && !fromNew ? '<b>' + esc(S.name) + '</b>' : 'the session';
      const rs = (o.reasons || []).map(String), cr = confirmReasons(rs);
      /* every reason is on screen at once: the short ones first, then each long list of rules as one line with ▸ that opens it */
      const list = rs.length ? '<ul class="plist">' + cr.lines.map(r => '<li><span class="pg">⚠</span><span class="pt">' + ui.longText.mark(r) + '</span></li>').join('') +
        cr.groups.map((g, i) => '<li class="cf-rules"><span class="pg">⚠</span><span class="pt"><button class="cf-tog" type="button" data-rules="' + i + '" aria-expanded="false" aria-controls="cfRules' + i + '">' + g.html + ' <span class="dx">▸ show</span></button><ul class="cf-rl" id="cfRules' + i + '" hidden>' + g.rules.map(x => '<li class="mono">' + ui.longText.mark(x) + '</li>').join('') + '</ul></span></li>').join('') + '</ul>' : esc(o.message || 'this action needs a confirmation');
      /* the request it confirms, whole: the method and the path (with its query), and the scope the server named */
      const req = '<p class="cf-req"><span class="dim">the request</span> <span class="mono">' + esc(String(o.method || '').toUpperCase()) + ' ' + esc(o.path || '') + '</span>' + (o.scope ? '<br><span class="dim">its scope</span> <span class="mono">' + esc(o.scope) + '</span>' : '') + '</p>';
      ui.modal({ title: test ? 'May you test this?' : t ? t[1] : 'Confirm', kicker: 'confirm', desc: '', color: 'var(--err)', cls: 'confirm', focus: typed ? '#cfType' : '[data-no]', onClose: () => finish(false),
        body: '<p class="cf-t">' + (test ? 'The agents attack a live target. Confirm only what is true:' : 'This raises what ' + who + ' may do:') + '</p>' + (cr.lines.length + cr.groups.length > 8 ? ui.longText.line(cr.lines.concat(cr.groups.map(g => g.label)).join('\n'), 'the reasons', true) : ui.longText.line(cr.lines.join('\n'), 'the reasons')) + '<div class="cf-d qblk">' + list + '</div>' + req + (typed ? '<div class="dangerbox"><span>' + esc(TYPE_TEXT[dm]) + '</span><input id="cfType" type="text" autocomplete="off" aria-label="Type the mode name to confirm"></div>' : '') + '<div class="row2"><button class="btn danger" type="button" data-ok' + (typed ? ' disabled' : '') + '>' + (typed ? 'Set it' : test ? 'Yes, I may test it' : 'Yes, go ahead') + '</button><button class="btn" type="button" data-no>Cancel</button></div>',
        onMount(b, sc, close) {
          const ok = $('[data-ok]', b); sc.listen(b, 'click', ui.longText.click);
          sc.listen(b, 'click', e => { const t = e.target.closest && e.target.closest('[data-rules]'); if (!t) return; const open = t.getAttribute('aria-expanded') !== 'true', l = $('#cfRules' + t.dataset.rules, b); t.setAttribute('aria-expanded', String(open)); if (l) l.hidden = !open; $('.dx', t).textContent = open ? '▾ hide' : '▸ show'; });
          if (typed) { const i = $('#cfType', b); sc.listen(i, 'input', () => { ok.disabled = i.value.trim() !== dm; }); sc.listen(i, 'keydown', e => { if (e.key === 'Enter' && !ok.disabled) { e.preventDefault(); ok.click(); } }); }
          sc.listen(ok, 'click', () => { if (ok.disabled) return; finish(true); close(); }); sc.listen($('[data-no]', b), 'click', () => close());
        } });
    });
  }
  ui.askConfirm = askConfirm;
  if (SL.api && SL.api.cfg) SL.api.cfg.askConfirm = askConfirm;

  /** Start the session (the trust step and any other confirmation run inside SL.act.newSession). */
  /** Start the session; resolves the server's result ({ok:false, why} at once for a refusal on the page). */
  function start(spec, opt) {
    const r = SL.act.newSession(spec, opt);
    if (!r || r.ok === false) return Promise.resolve({ ok: false, why: r && r.why });
    return r.done.then(res => { if (res.ok) ui.toast('starting ' + ((res.data && res.data.tab && res.data.tab.name) || r.name) + ': it runs in the background too', 'ok'); return res; });
  }

  /* ---------- the trust step: the server's challenge, whole ---------- */
  const sizeOf = b => ui.longText.size(b > 0 ? b : 0);
  /** The rows of the trust list: every file the server sent (its path, kind and size), and each path it could not read. */
  const trustRows = files => files.map(f => f.kind === 'unread' ? '<li class="unread"><span class="mono">could not be read: ' + ui.longText.mark(f.path) + '</span></li>' : '<li><span class="mono">' + ui.longText.mark(f.path) + '</span><span class="dim">' + esc(f.kind || 'file') + ' · ' + sizeOf(+f.bytes || 0) + '</span></li>').join('');
  /** The challenge as the dialog uses it: its files (objects only), the unread ones apart, its id, what else a yes confirms. */
  function trustModel(ch, o) {
    ch = ch && typeof ch === 'object' ? ch : {}; o = o || {};
    const files = (Array.isArray(ch.files) ? ch.files : []).filter(f => f && typeof f === 'object'), unread = files.filter(f => f.kind === 'unread'), read = files.filter(f => f.kind !== 'unread');
    return { ch, files, read, unread, id: typeof ch.confirm === 'string' ? ch.confirm : '', dir: String(ch.dir || o.dir || ''), bytes: read.reduce((n, f) => n + (+f.bytes > 0 ? +f.bytes : 0), 0),
      also: [].concat(Array.isArray(ch.reasons) ? ch.reasons.map(String) : [], o.also || []), once: !!ch.partial || unread.length > 0, message: o.message ? String(o.message) : '' };
  }
  /** The body of the trust dialog (the list itself is filled on mount, and the yes stays disabled until it is). */
  function trustBody(t) {
    const n = t.read.length;
    return (t.message ? '<p class="cf-t">' + esc(t.message) + '</p>' : '') +
      '<p class="cf-t"><b class="mono trdir">' + ui.longText.mark(t.dir) + '</b> brings its own instructions, skills and hooks. Use them in this session?</p>' +
      '<div class="cf-d">' + (t.ch.changed ? 'Since your last yes: ' + esc(t.ch.changed) + '. ' : 'You have not said yes to these files before. ') +
      (t.once ? 'Part of this project could not be read, so a yes holds for this session only and is not remembered.' : 'The yes holds until one of them changes.') + '</div>' +
      '<div class="qlen"><span>' + n + ' file' + (n === 1 ? '' : 's') + ', ' + sizeOf(t.bytes) + (t.unread.length ? ' · ' + t.unread.length + ' could not be read' : '') + '</span><button class="btn sm" type="button" data-end>Show the end ↓</button></div>' +
      '<ol class="trlist qblk" id="trList" aria-label="The files you are asked to trust"></ol>' +
      (t.ch.partial ? '<p class="cf-d">The scan stopped before it read the whole project: what it did not read is not listed, except the entries marked could not be read.</p>' : '') +
      (t.also.length ? '<p class="cf-t">The yes also confirms:</p><ul class="plist qblk">' + t.also.map(a => '<li><span class="pg">⚠</span><span class="pt mono">' + ui.longText.mark(a) + '</span></li>').join('') + '</ul>' : '') +
      (t.id ? '' : '<p class="cf-d err">The server sent no confirmation with these files: there is nothing to say yes to here.</p>') +
      '<div class="row2"><button class="btn pri" type="button" data-ok disabled>Yes, trust these files</button><button class="btn" type="button" data-no>Cancel</button></div>';
  }
  /**
   * The trust step (ch: the server's TrustChallenge; o: {message, also, dir}) -> Promise of the challenge's confirmation id when the person
   * says yes, else null. Every file the server sent is listed (in a list of its own scroll, with a count), each path it could not read
   * as such; the yes wakes only when the list is on screen with all of them and the challenge carries an id. Nothing is accepted that
   * was not shown: the id resolved is the one of the challenge on screen.
   */
  function trustStep(ch, o) {
    const t = trustModel(ch, o);
    return new Promise(resolve => {
      let done = false; const finish = v => { if (!done) { done = true; resolve(v); } };
      ui.modal({ title: 'Trust this project?', kicker: 'trust', desc: '', color: 'var(--warm)', cls: 'confirm', focus: '[data-no]', onClose: () => finish(null), body: trustBody(t),
        onMount(b, sc, close) {
          const list = $('#trList', b), ok = $('[data-ok]', b);
          list.innerHTML = trustRows(t.files); sc.listen(b, 'click', ui.longText.click);
          const wake = () => { if (t.id && list.isConnected && list.children.length === t.files.length && list.getClientRects().length) ok.disabled = false; };
          if (typeof requestAnimationFrame === 'function') requestAnimationFrame(wake); else wake();
          sc.listen(ok, 'click', () => { if (ok.disabled) return; finish(t.id); close(); }); sc.listen($('[data-no]', b), 'click', () => close());
        } });
    });
  }
  trustStep.model = trustModel; trustStep.body = trustBody; trustStep.rows = trustRows;
  ui.trustStep = trustStep;
})(SL);
