/* 97-ui-workspace.js: the Workspace: Files, Changes and Checkpoints are three tabs of ONE screen.
 *   list   the tree (each file marked with the agent that wrote it last, protected paths, `ask` markers), the changes grouped by agent or
 *          flat, the checkpoint list (Diff and Restore with a preview and an in-page confirm)
 *   file   the diff of the selected file with a per-line attribution gutter, hunk revert, Reviewed marks, line comments; a whole-file view
 *          with blame; a preview of a picture, a document or a diagram
 *   top    the time-travel scrubber: the project as it was at any checkpoint, from the base to the newest
 * It is drawn in the side panel of the conversation (params.__panel: the panel's own tabs choose Files, Changes or Checkpoints; the list
 * and the file share a narrow panel, one at a time, and sit side by side in a wide one), or as a page of its own (ui.pageHead).
 * The history is the server's (SL.ws, 96b-ws-data.js) and the session's model; the person's marks (reviewed files, reverted hunks, a
 * restore) are the server's too and change only through SL.act. Text from files and paths is data: it is escaped, made printable
 * (control, zero-width and bidirectional characters show as code points) and bounded, never markup. A list or a diff of more than a few
 * hundred rows draws only the rows in view, with the same markup as the short ones. */
(function (SL) {
  'use strict';
  const U = SL.u, { $, $$, esc, agCol, mmss } = U, ui = SL.ui = SL.ui || {}, ws = SL.ws, F = ws.fmt, hl = F.hl, dict = F.dict, own = F.own;
  const arr = x => (Array.isArray(x) ? x : []);
  const WIN_LIST = 250, WIN_DIFF = 600, OVER = 12;                       // rows above which a list or a diff draws only the rows in view; rows drawn beyond the view
  const BIG_TREE = 1500, BIG_DIR = 200, CPS_PAGE = 150;                 // a tree of more files than this starts with its large, unchanged directories closed; checkpoints listed at first
  /** An id from the server inside a CSS value or a class: letters, digits, `_` and `-` only. */
  const sid = s => String(s == null ? '' : s).replace(/[^A-Za-z0-9_-]/g, '_');
  const aCol = (S, id) => id && id !== '-' ? agCol(sid(id)) : 'var(--faint)';
  /** the tint of the lines an agent wrote: its colour, faint */
  const aTint = (S, id) => id && id !== '-' ? 'color-mix(in srgb, ' + aCol(S, id) + ' 13%, transparent)' : 'var(--ok-a)';
  const vt = s => esc(F.vis(s));                                         // text of a path or a name: printable, escaped
  const LOCK = '<svg class="lk" viewBox="0 0 12 12" width="11" height="11" aria-hidden="true" fill="none" stroke="currentColor" stroke-width="1.3" stroke-linecap="round" stroke-linejoin="round"><rect x="2.4" y="5.4" width="7.2" height="5" rx="1"/><path d="M4 5.4V4a2 2 0 0 1 4 0v1.4"/></svg>';
  const ST_TAG = { A: ['A', 'ok', 'added'], M: ['M', 'warm', 'modified'], D: ['D', 'err', 'deleted'], R: ['R', 'info', 'restored'] };
  const plural = (n, w) => n + ' ' + w + (n === 1 ? '' : 's');
  const LOADING = 'Loading the workspace…';

  /** The tabs of the Workspace. */
  const TABS = ['files', 'changes', 'checkpoints'];
  /** The view state of a session's Workspace: the tab, the file, the point in time and the range, the view of the file, the grouping of the
   *  changes (agent or flat), the filter, the open directories, the comments, and in a narrow panel which of the list and the file shows. */
  const W0 = () => ({ tab: 'files', file: null, cp: null, mode: 'since', view: 'diff', group: 'agent', q: '', changed: false, closed: dict(), unreviewed: false, cpMore: 0, notes: [], pane: 'list' });
  const wsOf = S => { const W = S.ui.ws = Object.assign(W0(), S.ui.ws || {}); if (TABS.indexOf(W.tab) < 0) W.tab = 'files'; if (W.group !== 'agent' && W.group !== 'flat') W.group = 'agent'; return W; };

  /** The scrubber position the view state names, and the range of the diff it shows: [after a, after b] as lists of applied change sets. */
  function rangeFor(S, I, W2) {
    const n = I.pos.length; let k = n; if (W2.cp === 'base') k = 0; else if (W2.cp) { const i = I.pos.findIndex(c => c.id === W2.cp); if (i >= 0) k = i + 1; else W2.cp = null; }
    const steps = ws.setAt(I, k), prev = ws.setAt(I, Math.max(0, k - 1)), all = ws.setAt(I, n);
    return { n, k, steps, prev, all, range: W2.mode === 'step' ? [prev, steps] : W2.mode === 'from' ? [prev, all] : [[], steps] };
  }
  /** The points ("base", a checkpoint id, "live") of the diff the Workspace shows now: what a hunk revert is asked against (SL.act.revertHunk reads it). */
  ws.rangeOf = function (S) {
    const I = ws.info(S); if (!I || !S.ui || !S.ui.ws) return null; const R = rangeFor(S, I, wsOf(S));
    return { from: ws.pointId(I, ws.pointOf(I, R.range[0])), to: ws.pointId(I, ws.pointOf(I, R.range[1])) };
  };
  /** the counts the panel's tabs show next to Changes and Checkpoints (cheap, cached on the session's history) */
  function counts(S) {
    const I = ws.info(S); if (!I) { const c = derived(S); return { changed: c.length, ckpts: S.m ? S.m.ckpts.filter(x => !x.skipped).length : 0, reviewed: 0 }; }
    const k = I.key; if (S._wsc && S._wsc.k === k) return S._wsc.v;
    const changed = ws.rows(S, I, ws.setAt(I, I.pos.length)).filter(r => r.status !== '-').length, v = { changed, ckpts: I.cps.filter(c => c.step || c.safety).length, reviewed: 0 }; S._wsc = { k, v }; return v;
  }
  /** a session without a readable history (the index loading, or not readable): the files its tool calls touched */
  function derived(S) {
    const m = S.m || S.wm, by = dict(); if (!m) return [];
    m.order.forEach(id => (m.chan[id === 'main' ? 'main' : id] || []).forEach(e => { if (e.k === 'tool' && e.file && !e.refused) { const r = by[e.file] || (by[e.file] = { path: e.file, ag: id, add: 0, del: 0, n: 0 }); r.add += e.add || 0; r.del += e.del || 0; r.n++; r.ag = id; } }));
    return Object.keys(by).sort().map(k => by[k]);
  }
  const rowMapOf = rows => rows._map || (rows._map = new Map(rows.map(r => [r.path, r])));

  /* ================================================================ the restore dialog: preview (dry run) -> confirm -> apply ============ */

  const ACT_TAG = { restore: ['put back', 'warm'], recreate: ['put back', 'warm'], delete: ['removed', 'err'], none: ['unchanged', ''], chmod: ['mode', 'warm'], relink: ['link', 'warm'], mkdir: ['folder', ''], rmdir: ['folder', ''] };
  const REFUSED = { conflict: 'edited since', unrestorable: 'cannot be put back', failed: 'failed' };
  const FOLDER = { mkdir: 1, rmdir: 1 };
  /** every file of a restore plan that changes, as a table: file / what happens / lines / result; folders the restore makes or removes are rows too.
   *  before names the state a file goes back to. */
  function planRows(before, files) {
    return files.map(f => {
      if (own(FOLDER, f.action)) return '<tr><td class="bright mono">' + vt(f.path) + '/</td><td><span class="tag">folder</span></td><td class="r num dim">–</td><td class="dim">' + (f.action === 'mkdir' ? 'made again' : 'removed if empty') + '</td></tr>';
      if (f.outcome === 'kept') return '<tr><td class="bright mono">' + vt(f.path) + '</td><td><span class="tag">left as it is</span></td><td class="r num dim">–</td><td class="dim">' + esc(F.vis(f.reason)) + '</td></tr>';
      const a = own(ACT_TAG, f.action) || [F.vis(f.action) || 'change', ''], bad = own(REFUSED, f.outcome);
      const res = bad ? '<span class="err">' + esc(bad) + '</span>' + (f.reason ? ' <span class="dim">' + esc(F.vis(f.reason)) + '</span>' : '') : f.action === 'delete' ? 'removed' + (f.reason ? ' <span class="dim">(' + esc(F.vis(f.reason)) + ')</span>' : '') : esc(F.vis(f.to) || 'back to ' + before);
      return '<tr><td class="bright mono">' + vt(f.path) + '</td><td><span class="tag ' + a[1] + '">' + esc(a[0]) + '</span></td><td class="r num"><b class="ok">+' + f.added + '</b> <b class="err">−' + f.removed + '</b></td><td class="dim">' + res + '</td></tr>';
    }).join('');
  }
  /** Restore ID: the dialog opens at once and asks the server what each file would do, then shows every file of that plan with its confirm; the scope of that plan
   *  is what is confirmed, so a plan that changed since (the server says so, with the new plan) is shown again, with a note, and confirmed again. Nothing is
   *  written until the person says so. A plan with a file that cannot be put back says which and why, and offers no restore (the server refuses it whole).
   *  after(), when given, runs once the files were put back (a rewind of code and conversation goes on with the conversation). */
  function restoreDialog(S, id, plan0, note, after) {
    const I = ws.info(S), cp = I ? I.pos.find(x => x.id === id) : null, idx = cp ? I.pos.indexOf(cp) : -1;
    const before = idx > 0 ? I.pos[idx - 1].id : I && idx === 0 ? I.base.id : 'before ' + id;
    ui.modal({ title: 'Restore ' + id, kicker: '/rewind ' + id, desc: after ? 'puts the files back to before this turn, then the conversation' : 'puts the files back to before this turn; the conversation stays', wide: true, color: 'var(--rv)', focus: '[data-no]',
      body: '<div class="rs-plan" aria-live="polite"><p class="stubnote dim">Working out which files go back…</p></div><div class="row2"><button class="btn" type="button" data-no>Cancel</button></div>',
      async onMount(b, scm, close) {
        scm.listen($('[data-no]', b), 'click', close);
        let plan = plan0;
        if (!plan) {
          const r = await ws.ops.previewRestore(S, id);
          if (!b.isConnected) return;
          if (!r.ok) { $('.rs-plan', b).innerHTML = '<p class="stubnote"><span class="warm">' + esc(r.message || id + ' has nothing to put back') + '</span></p>'; $('[data-no]', b).textContent = 'Close'; return; }
          plan = r.plan;
        }
        const change = plan.files.filter(f => f.action !== 'none' && f.outcome !== 'unchanged'), same = plan.files.length - change.length;
        const bad = change.filter(f => own(REFUSED, f.outcome)).length, nk = change.filter(f => f.outcome === 'kept').length, nd = change.filter(f => own(FOLDER, f.action)).length, nf = change.length - nd - nk;
        const nDel = change.filter(f => f.action === 'delete' && f.outcome !== 'kept' && !own(REFUSED, f.outcome)).length;
        $('.rs-plan', b).innerHTML = (note ? '<p class="stubnote"><span class="warm">' + esc(note) + '</span></p>' : '') + '<p class="stubnote"><b>' + esc(F.vis(plan.label || (cp && cp.label) || '')) + '</b> · ' + esc(plan.time || (cp && cp.time) || '') + ' · ' + plural(nf, 'file') + (nd ? ' and ' + plural(nd, 'folder') : '') + ' touched in this checkpoint or later' + (nDel ? ' (' + plural(nDel, 'file') + ' made since, which ' + (nDel === 1 ? 'is' : 'are') + ' removed)' : '') + '. The agents are told to read them again. <span class="warm">A safety checkpoint is taken first, so this can be undone.</span>' + (same ? ' <span class="dim">' + plural(same, 'file') + ' already as it was: not touched.</span>' : '') + '</p>' +
          (bad ? '<p class="stubnote" role="alert"><span class="err">' + plural(bad, 'file') + ' cannot be put back</span>: ' + (bad === 1 ? 'it was' : 'they were') + ' changed by someone else after the agents\' last write, or never saved, so restoring would destroy that change. Nothing is restored while that is so: look at ' + (bad === 1 ? 'it' : 'them') + ' in Changes, keep what you need, then try again.</p>' : '') +
          '<div style="max-height:50vh;overflow:auto"><table class="tbl"><thead><tr><th>file</th><th>what happens</th><th class="r">lines</th><th>result</th></tr></thead><tbody>' + planRows(before, change) + '</tbody></table></div>';
        const row = $('.row2', b);
        if (bad) { $('[data-no]', b).textContent = 'Close'; return; }
        row.insertAdjacentHTML('afterbegin', '<button class="btn danger" type="button" data-ok>Restore ' + plural(nf, 'file') + '</button>');
        scm.listen($('[data-ok]', b), 'click', async () => {
          close(); const x = await ws.ops.restore(S, id, plan);
          if (x.ok) { ui.toast('files put back to before ' + id, 'ok'); if (after) after(); } else if (x.code === 'changed' && x.plan) restoreDialog(S, id, x.plan, 'The files changed since the preview: this is the plan now. Look at it and confirm again; nothing was written.', after);
        });
      } });
  }

  /* ================================================================ the view ======================================================== */

  /** The head of a tab (ui.pageHead): its title, what it is for, and its one primary action. c is the view of the world at the scrubber
   *  (null before the first paint), W the tab's state, S the session. */
  function headOf(c, W, S) {
    const newest = c && c.I && c.n ? c.I.pos[c.n - 1] : null;
    switch (W.tab) {
      case 'changes': return { title: 'Changes', purpose: 'What the agents changed, file by file, by agent: mark a file reviewed, comment a line, or undo a part you do not want.', action: { label: W.unreviewed ? 'Show every change' : 'Show only unreviewed', title: W.unreviewed ? 'list the reviewed files too' : 'hide the files you marked reviewed' } };
      case 'checkpoints': return { title: 'Checkpoints', purpose: 'A snapshot is taken before every turn that writes files: compare the project with one, or put its files back as they were.', action: { label: 'Undo the last edits…', off: newest ? '' : 'nothing to undo: no turn has written a file yet', title: newest ? 'put back every file the newest checkpoint (' + newest.id + ') touched; you see the plan first, and the restore itself can be undone' : '' } };
      default: return { title: 'Files', purpose: 'Every file of the project, as it is now or as it was at any checkpoint, with the agent who wrote each line.', action: { label: 'Review the changes', title: 'Changes: what the agents changed, file by file' } };
    }
  }

  /** The markup of the three sections, shared by the panel and the page. */
  const BAR_HTML = (tabs) => '<section class="panel ws-bar" aria-label="Workspace controls">' + (tabs ? '<div class="ws-tabs seg" role="tablist" aria-label="Workspace"><button type="button" role="tab" data-tab="files">Files</button><button type="button" role="tab" data-tab="changes">Changes</button><button type="button" role="tab" data-tab="checkpoints">Checkpoints</button></div>' : '') +
      '<div class="ws-tt"><label class="lab" for="wsScrub">Time travel</label><div class="ws-scr"><input id="wsScrub" class="scrub" type="range" min="0" max="1" step="1" value="1" aria-label="Time travel across checkpoints: the project as it was at one of them"><div class="ws-ticks" aria-hidden="true"></div></div><span class="ws-at num"></span><button class="btn sm ws-live" type="button">Return to live</button></div>' +
      '<div class="ws-sum"></div></section>';
  const LEFT_HTML = '<section class="panel ws-left" aria-label="Files, changes and checkpoints"><div class="ph"><h2 class="ws-lh">Files</h2><div class="r ws-lr"></div></div><div class="ws-ctl"></div><div class="ws-list" role="group"></div></section>';
  const MAIN_HTML = '<section class="panel ws-main" aria-label="The selected file"><div class="ws-fh"></div><div class="ws-note" hidden></div><div class="ws-body" tabindex="0"></div></section>';

  function mount(sc, root, params, S0) {
    const W = wsOf(S0), inPanel = !!(params && params.__panel);
    if (params && params.tab && TABS.indexOf(params.tab) >= 0 && !params.__only) W.tab = params.tab; if (params && params.file) { W.file = params.file; W.view = 'diff'; W.pane = 'file'; }
    const tabKey = t => (SL.pages.PAGES[t] ? t : 'files');
    let DP;
    if (inPanel) {
      /* the side panel: its own tabs choose the tab, so the page head and the tab bar are left out */
      root.innerHTML = '<div class="wsv wsp" data-tab="' + esc(W.tab) + '">' + BAR_HTML(false) + '<div class="ws-split">' + LEFT_HTML + MAIN_HTML + '</div></div>';
      DP = { setPage() {}, head() {} };
    } else {
      DP = ui.pageHead(sc, root, S0, tabKey(W.tab), params, Object.assign(headOf(null, W, S0), { onAction: () => headAct() }));
      DP.fill({ 'ws.bar': BAR_HTML(true), 'ws.left': LEFT_HTML, 'ws.main': MAIN_HTML });
    }
    const wsvEl = () => root.querySelector('.wsv') || root;
    const q = s => $(s, root), left = q('.ws-list'), ctl = q('.ws-ctl'), fh = q('.ws-fh'), note = q('.ws-note'), body = q('.ws-body'), scrub = q('#wsScrub'), ticks = q('.ws-ticks'), at = q('.ws-at'), live = q('.ws-live'), sum = q('.ws-sum');
    const H = { typed: false, sig: {} };

    /** replace innerHTML only when it changed; keep the keyboard focus on the same row */
    function put(el, h) {
      if (el._h === h) return false; el._h = h; const a = document.activeElement, own = a && el.contains(a) && a !== el, key = own ? (a.dataset.file || a.dataset.cp || a.dataset.dir || a.id || '') : null, tag = own ? a.tagName + (a.dataset.file ? 'f' : a.dataset.cp ? 'c' : a.dataset.dir ? 'd' : '') : null;
      el.innerHTML = h;
      if (key && tag) { const sel = tag.endsWith('f') ? '[data-file="' + CSS.escape(key) + '"]' : tag.endsWith('c') ? '[data-cp="' + CSS.escape(key) + '"]' : tag.endsWith('d') ? '[data-dir="' + CSS.escape(key) + '"]' : '#' + CSS.escape(key); const n = key ? el.querySelector(sel) : null; if (n && n.focus) n.focus({ preventScroll: true }); }
      return true;
    }

    /* ---------------- windows: draw only the rows in view of a long list or diff ---------------- */
    /** A window over a scroller: set(items, htmlOf, kindOf, pinOf) then draw(). Rows of one kind have one height, measured from the first one drawn. */
    function mkWin(el, wrap, hs0) {
      const V = { el, items: 0, htmlOf: null, kindOf: null, pinOf: null, o: null, hs: Object.assign({}, hs0), key: '', ver: 0, on: false, tail: '' };
      const tag = (h, i, k) => h.replace(/^<(\w+)/, '<$1 data-vk="' + k + '" data-vi="' + i + '"');
      V.set = (n, htmlOf, kindOf, pinOf, tail) => { V.items = n; V.htmlOf = htmlOf; V.kindOf = kindOf; V.pinOf = pinOf || null; V.tail = tail || ''; V.o = F.offsets(n, i => V.hs[V.kindOf(i)] || 26); V.key = ''; V.ver++; V.on = true; el.style.overflowAnchor = 'none'; };
      V.off = () => { V.on = false; V.key = ''; };
      V.draw = force => {
        if (!V.on) return false;
        const w = F.windowOf(V.o, el.scrollTop, el.clientHeight || 480, OVER); let pin = V.pinOf ? V.pinOf(w.a) : -1; if (pin >= w.a) pin = -1;
        const key = w.a + ':' + w.b + ':' + pin + ':' + V.ver; if (!force && key === V.key) return false; V.key = key;
        const a = document.activeElement, fi = a && el.contains(a) && a.dataset && a.dataset.vi != null ? a.dataset.vi : null;
        let h = '', ph = 0; if (pin >= 0) { const k = V.kindOf(pin); h += tag(V.htmlOf(pin), pin, k); ph = V.hs[k] || 0; }
        for (let i = w.a; i < w.b; i++) h += tag(V.htmlOf(i), i, V.kindOf(i));
        const total = V.o[V.o.length - 1];
        const inner = '<div style="height:' + Math.max(0, V.o[w.a] - ph) + 'px"></div>' + h + '<div style="height:' + Math.max(0, total - V.o[w.b]) + 'px"></div>' + V.tail;
        el._h = null; (wrap ? wrap(el) : el).innerHTML = inner;
        if (fi != null) { const n = el.querySelector('[data-vi="' + fi + '"]'); if (n && n.focus) n.focus({ preventScroll: true }); }
        // measure: the real height of a row of each kind decides where the others are
        let changed = false;
        Object.keys(V.hs).forEach(k => { const n = el.querySelector('[data-vk="' + k + '"]'); if (!n) return; const r = n.getBoundingClientRect().height; if (r > 0 && Math.abs(r - V.hs[k]) > 0.4) { V.hs[k] = r; changed = true; } });
        if (changed) { V.o = F.offsets(V.items, i => V.hs[V.kindOf(i)] || 26); V.key = ''; V.draw(true); }
        return true;
      };
      V.reveal = i => { const top = V.o[i], bot = V.o[i + 1], v = el.clientHeight; if (top < el.scrollTop) el.scrollTop = top; else if (bot > el.scrollTop + v) el.scrollTop = bot - v; V.draw(); };
      return V;
    }
    const VL = mkWin(left, null, { d: 26, f: 26, r: 27, g: 33 }), VB = mkWin(body, el => $('.wdiff', el) || el, { l: 18, h: 26 });
    sc.listen(left, 'scroll', () => { if (VL.on) VL.draw(); }); sc.listen(body, 'scroll', () => { if (VB.on) VB.draw(); });

    /* ---------------- the view of the world at the scrubber ---------------- */
    function ctx() {
      const S = SL.sessions.active, W2 = wsOf(S), I = ws.info(S), m = S.m, mkv = ws.marks(S);
      if (!I || !m) return { S, W: W2, I: null, m, st: ws.status(S), mk: mkv };
      const R = rangeFor(S, I, W2), n = R.n, k = R.k, steps = R.steps, prev = R.prev, all = R.all, range = R.range;
      const base = ws.rows(S, I, W2.mode === 'from' ? all : steps), bmap = rowMapOf(base), pends = k === n ? ws.pendingAll(S, I, S.vt) : [];
      const extra = pends.filter(p => !bmap.has(p.path)).map(p => { const f = I.byPath.get(p.path), cut = p.path.lastIndexOf('/'); return { path: p.path, dir: cut < 0 ? '' : p.path.slice(0, cut), name: p.path.slice(cut + 1), status: 'A', owner: p.ag, cp: null, protected: null, ask: null, add: F.lines(p.text).length, del: 0, writing: true, kind: 'text' }; });
      const rows = extra.length ? base.concat(extra) : base, rmap = extra.length ? new Map(Array.from(bmap).concat(extra.map(r => [r.path, r]))) : bmap;
      return { S, W: W2, I, m, n, k, steps, prev, all, range, mk: mkv, cur: k > 0 ? I.pos[k - 1] : null, pinned: k < n, rows, rmap, pends, lastId: p => ws.lastId(I, p), reviewed: p => { const l = ws.lastId(I, p); return !!(l && own(mkv.reviewed, p) === l); } };
    }
    const pointsOf = c => [ws.pointId(c.I, ws.pointOf(c.I, c.range[0])), ws.pointId(c.I, ws.pointOf(c.I, c.range[1]))];

    /* ---------------- left: files ---------------- */
    function owners(rows) { const o = []; rows.forEach(r => { if (r.owner && o.indexOf(r.owner) < 0) o.push(r.owner); }); return o; }
    function fileRow(c, r, depth, opt) {
      const S = c.S, sel = c.W.file === r.path, tag = ST_TAG[opt && opt.restored ? 'R' : r.status], col = r.owner ? aCol(S, r.owner) : 'transparent', rv = c.reviewed(r.path);
      const icons = (r.protected ? '<span class="wi deny" title="denied: ' + esc(r.protected.rule) + ' (' + esc(r.protected.origin) + '): ' + esc(r.protected.why) + '">' + LOCK + '</span>' : '') + (r.ask ? '<span class="wi ask" title="a write here always asks (' + esc(r.ask.rule) + '): ' + esc(r.ask.why) + '">?</span>' : '');
      const rvt = (own(c.mk.revs, r.path) || []).length;
      return '<button type="button" class="wf' + (sel ? ' sel' : '') + (r.protected ? ' prot' : '') + '" data-file="' + esc(r.path) + '"' + (r.owner ? ' data-ag="' + esc(r.owner) + '"' : '') + ' style="--c:' + col + ';padding-left:' + (10 + depth * 14) + 'px"' + (sel ? ' aria-current="true"' : '') + '>' +
        '<span class="wn"' + (r.ignored ? ' title="ignored by the project’s ignore rules"' : r.kind === 'symlink' ? ' title="a symbolic link: this page does not follow it"' : r.name.length > 36 ? ' title="' + esc(F.vis(r.path)) + '"' : '') + '>' + vt(opt && opt.full ? r.path : r.name) + '</span>' + icons + '<span class="wr">' + (r.writing ? '<span class="warm" title="being written now">✎</span>' : '') + (rvt ? '<span class="tag warm" title="' + plural(rvt, 'hunk') + ' reverted by you">⟲ ' + rvt + '</span>' : '') + (r.status !== '-' ? '<span class="wcnt"><b class="ok">+' + r.add + '</b>' + (r.del ? ' <b class="err">−' + r.del + '</b>' : '') + '</span>' : '') + (r.owner && !(opt && opt.noowner) ? '<span class="wo" style="color:' + col + '">' + vt(r.owner) + '</span>' : '') + (tag ? '<span class="tag ' + tag[1] + '" title="' + tag[2] + '">' + tag[0] + '</span>' : '') + (rv ? '<span class="wrv" title="reviewed">✓</span>' : '') + '</span></button>';
    }
    /** the tree as a flat list of rows: directories (with their owners and change count) and files, in the order they are drawn; collapsed directories hold nothing */
    function treeItems(c) {
      const W2 = c.W, qq = W2.q.trim().toLowerCase(), rows = c.rows.filter(r => (!qq || r.path.toLowerCase().indexOf(qq) >= 0) && (!W2.changed || r.status !== '-'));
      const root = { dirs: dict(), files: [] };
      rows.forEach(r => { let n = root, p = ''; if (r.dir) r.dir.split('/').forEach(seg => { p = p ? p + '/' + seg : seg; n = n.dirs[seg] || (n.dirs[seg] = { name: seg, path: p, dirs: dict(), files: [] }); }); n.files.push(r); });
      const big = !qq && c.rows.length > BIG_TREE, items = [];
      const stat = d => { let cnt = 0, chg = 0, sel = false; const ow = []; (function g(x) { x.files.forEach(f => { cnt++; if (f.status !== '-') chg++; if (f.path === W2.file) sel = true; if (f.owner && ow.indexOf(f.owner) < 0) ow.push(f.owner); }); Object.keys(x.dirs).forEach(y => g(x.dirs[y])); })(d); return { cnt, chg, sel, ow }; };
      const walk = (n, depth) => {
        Object.keys(n.dirs).sort().forEach(k => {
          const d = n.dirs[k], s = stat(d), set = W2.closed[d.path], closed = !qq && (set !== undefined ? !!set : big && s.cnt > BIG_DIR && !s.chg && !s.sel);
          items.push({ k: 'd', d, depth, closed, chg: s.chg, ow: s.ow });
          if (!closed) walk(d, depth + 1);
        });
        n.files.sort((a, b) => a.name < b.name ? -1 : 1).forEach(r => items.push({ k: 'f', r, depth, restored: !!(c.mk.restore && c.mk.restore.files.indexOf(r.path) >= 0 && r.status === '-') }));
      };
      walk(root, 0); return items;
    }
    function treeItemHtml(c, it) {
      if (it.k === 'f') return fileRow(c, it.r, it.depth, { restored: it.restored });
      return '<button type="button" class="wd" data-dir="' + esc(it.d.path) + '" aria-expanded="' + !it.closed + '" style="padding-left:' + (6 + it.depth * 14) + 'px"><span class="wcar" aria-hidden="true">' + (it.closed ? '▸' : '▾') + '</span><span class="wn">' + vt(it.d.name) + '/</span><span class="wr">' + it.ow.slice(0, 4).map(o => '<i class="wdot" style="background:' + aCol(c.S, o) + '" title="' + esc(o) + '"></i>').join('') + (it.chg ? '<span class="dim num">' + it.chg + '</span>' : '') + '</span></button>';
    }
    /* ---------------- left: changes ---------------- */
    /** the files that changed in the range: against the range's start, who last touched them and what they add up to */
    function changeRows(c) {
      const [a, b] = c.range, ka = ws.pointOf(c.I, a), kb = ws.pointOf(c.I, b), out = [];
      c.rows.forEach(r => {
        const tch = ws.touchesIn(c.I, r.path, ka, kb); if (!tch.length || (ka === 0 && r.status === '-')) return;
        const h = ws.counts(c.I, r.path, a, b), last = tch[tch.length - 1], ea = ws.existsAt(c.I, r.path, ka), eb = ws.existsAt(c.I, r.path, kb);
        out.push(Object.assign({}, r, { add: h.added, del: h.removed, status: !ea && eb ? 'A' : ea && !eb ? 'D' : r.status === '-' ? 'M' : r.status, owner: last.ag || r.owner, cp: last.id, writers: tch.map(t => t.ag).filter((v, i, x) => x.indexOf(v) === i) }));
      });
      return out;
    }
    /** the Changes list as items: a head per agent (in the order of the agent tree) and its files, or the files alone (flat) */
    function changeItems(c) {
      const W2 = c.W, rows = changeRows(c).filter(r => !W2.unreviewed || own(c.mk.reviewed, r.path) !== r.cp); c._changes = rows;
      const flat = W2.group === 'flat', grp = new Map(), order = [];
      const put1 = (key, r, first) => { if (!grp.has(key)) { grp.set(key, []); order.push(key); } if (first) grp.get(key).unshift(r); else grp.get(key).push(r); };
      rows.forEach(r => put1(flat ? '' : (r.owner || '?'), r));
      c.pends.forEach(p => { if (rows.some(r => r.path === p.path)) return; const cut = p.path.lastIndexOf('/'); put1(flat ? '' : p.ag, { path: p.path, name: p.path.slice(cut + 1), dir: cut < 0 ? '' : p.path.slice(0, cut), status: 'A', owner: p.ag, add: F.lines(p.text).length, del: 0, writing: true, cp: null }, true); });
      const rank = id => { const i = c.m ? c.m.order.indexOf(id) : -1; return i < 0 ? 1e6 : i; };
      order.sort((a, b) => rank(a) - rank(b) || (a < b ? -1 : a > b ? 1 : 0));   /* the main agent, then its children in tree order */
      const items = [];
      order.forEach(key => { const list = grp.get(key); if (!flat) items.push({ k: 'g', key, add: list.reduce((s2, r) => s2 + r.add, 0), del: list.reduce((s2, r) => s2 + r.del, 0), n: list.length }); list.forEach(r => items.push({ k: 'r', r })); });
      if (c.mk.restore) items.push({ k: 'g', rest: true });
      return items;
    }
    function changeItemHtml(c, it) {
      const W2 = c.W;
      if (it.k === 'g') {
        if (it.rest) return '<div class="wg rest"><b class="gid">↺ restored</b><span class="gti">to before ' + esc(c.mk.restore.to) + ': ' + plural(c.mk.restore.files.length, 'file') + '</span></div>';
        const key = it.key, A = c.m ? own(c.m.ag, key) : null, col = aCol(c.S, key), name = key === 'main' ? 'main agent' : A && SL.agents ? SL.agents.label(c.m, key) : A && A.name ? A.name : key;   /* as its card names it: the id when another child has the same name */
        return '<div class="wg" style="--c:' + col + '" data-ag="' + esc(key) + '"><i class="wgdot" aria-hidden="true"></i><b class="gid">' + vt(name) + '</b>' + (A && A.work ? '<span class="dim">' + esc(A.work) + '</span>' : '') + '<span class="wr"><span class="dim">' + plural(it.n, 'file') + '</span> <b class="ok">+' + it.add + '</b> <b class="err">−' + it.del + '</b></span></div>';
      }
      const r = it.r, lid = c.lastId(r.path), rv = lid && own(c.mk.reviewed, r.path) === lid, tag = ST_TAG[r.status];
      return '<div class="wfr' + (W2.file === r.path ? ' sel' : '') + '"><button type="button" class="wf" data-file="' + esc(r.path) + '"' + (r.owner ? ' data-ag="' + esc(r.owner) + '"' : '') + ' style="--c:' + aCol(c.S, r.owner) + '"' + (W2.file === r.path ? ' aria-current="true"' : '') + '><span class="wn"' + (r.path.length > 36 ? ' title="' + esc(F.vis(r.path)) + '"' : '') + '><span class="dim">' + vt(r.dir ? r.dir + '/' : '') + '</span>' + vt(r.name) + '</span><span class="wr">' + (r.writing ? '<span class="warm" title="being written now">✎ writing</span>' : '') + '<span class="wcnt"><b class="ok">+' + r.add + '</b>' + (r.del ? ' <b class="err">−' + r.del + '</b>' : '') + '</span>' + (W2.group === 'flat' && r.owner ? '<span class="wo" style="color:' + aCol(c.S, r.owner) + '">' + vt(r.owner) + '</span>' : '') + (tag ? '<span class="tag ' + tag[1] + '" title="' + tag[2] + '">' + tag[0] + '</span>' : '') + '</span></button>' + (r.writing ? '' : '<button type="button" class="wrvb' + (rv ? ' on' : '') + '" data-review="' + esc(r.path) + '" data-cpid="' + esc(lid || '') + '" aria-pressed="' + !!rv + '" title="' + (rv ? 'reviewed: click to unmark' : 'mark as reviewed') + '"><span class="sr">Reviewed: ' + vt(r.path) + '</span>' + (rv ? '✓' : '○') + '</button>') + '</div>';
    }
    /* ---------------- left: checkpoints ---------------- */
    function cpsHtml(c) {
      const I = c.I, all = I.cps.slice().reverse(), shown = all.slice(0, CPS_PAGE + c.W.cpMore);
      /* the undo of a restore is over the list too: in a narrow panel the list is what is shown (the file's note says it beside the file) */
      let h = c.mk.restore ? '<div class="wnr rs ws-undo"><span><b>↺ Restored</b> to before <b class="mono">' + vt(c.mk.restore.to) + '</b></span><button type="button" class="btn sm" data-undorestore>Undo the restore</button></div>' : '';
      shown.forEach(cp => {
        const sel = c.cur && c.cur.id === cp.id, newest = I.pos.length && I.pos[I.pos.length - 1] === cp;
        h += '<div class="wc' + (sel ? ' sel' : '') + (cp.skipped ? ' skipped' : '') + (cp.safety ? ' safe' : '') + '"' + (cp.agents.length ? ' data-ag="' + esc(cp.agents.join(' ')) + '"' : '') + '><button type="button" class="wcm" data-cp="' + (cp.step ? esc(cp.id) : 'base') + '"' + (cp.step || (cp.id === I.base.id && I.pos.length) ? '' : ' disabled') + (sel || (c.k === 0 && cp.id === I.base.id) ? ' aria-current="true"' : '') + '><b class="cid">' + vt(cp.id) + '</b><span class="ctm num">' + esc(cp.time || '') + '</span><span class="clb">' + vt(cp.label) + '</span><span class="cmeta">' + (newest ? '<em class="newest">● newest</em>' : '') + (cp.skipped ? '<span class="dim">skipped: nothing to put back</span>' : '<span class="num">' + plural(cp.nfiles, 'file') + '</span>' + (cp.added || cp.removed ? '<span class="num"><b class="ok">+' + cp.added + '</b> <b class="err">−' + cp.removed + '</b></span>' : '') + cp.agents.map(a => '<span class="wo" style="color:' + aCol(c.S, a) + '">' + vt(a) + '</span>').join('')) + '</span></button>' +
          (cp.step ? '<span class="cact"><button type="button" class="btn sm" data-cpdiff="' + esc(cp.id) + '">Diff</button><button type="button" class="btn sm caution" data-restore="' + esc(cp.id) + '">Restore</button></span>' : '') + '</div>';
      });
      if (all.length > shown.length) h += '<div class="ws-help"><button type="button" class="btn sm" data-cpmore>Show older checkpoints (' + (all.length - shown.length) + ')</button></div>';
      h += '<p class="ws-help"><span class="mono">/rewind ID</span> puts every file touched in ID or later back as it was when ID began; the conversation stays. <span class="mono">/diff ID</span> shows that difference. A checkpoint is taken before every restore, so a restore can be undone.</p>';
      return h;
    }
    /* ---------------- centre: the selected file ---------------- */
    function pickDefault(c) {
      const W2 = c.W; if (W2.file && c.rmap.has(W2.file)) return; const ch = c.rows.filter(r => r.status !== '-'); const cand = W2.tab === 'files' ? c.rows.find(r => r.status !== '-' && !r.protected) || c.rows.find(r => !r.protected) : (changeRows(c)[0] || ch[0]);
      W2.file = cand ? cand.path : null;
    }
    const noneP = (text, extra) => '<p class="ws-none">' + text + (extra || '') + '</p>';
    const retryBtn = ' <button type="button" class="btn sm" data-retry>Try again</button>';
    /** the header of the file pane and what its body shows: html, or a flat diff / a file to draw in a window */
    function bodyOf(c) {
      const W2 = c.W, S = c.S, path = W2.file;
      if (!path) return { head: '<div class="ph"><button type="button" class="btn sm ws-back" data-wsback aria-label="Back to the list">←</button><h2>No file selected</h2></div>', html: noneP('Select a file in the list: its diff, with the agent who wrote each line, shows here.') };
      const r = c.rmap.get(path), a = c.range[0], b = c.range[1], pend = c.pends.find(p => p.path === path) || null, [from, to] = pointsOf(c), isLiveEnd = to === 'live';
      const row = c.I.byPath.get(path) || {}, prot = row.protected, tch = ws.touches(c.I, path, c.all), last = tch[tch.length - 1], owner = r && r.owner, status = pend ? 'A' : ws.statusOf(c.I, path, b);
      const rv = c.reviewed(path), lastCp = ws.lastId(c.I, path);
      const tag = ST_TAG[status];
      const pk = SL.media ? SL.media.kind(path) : '', view = W2.view === 'preview' && !pk ? 'file' : W2.view === 'file' && pk && SL.media.opaque(pk) ? 'preview' : W2.view;
      const wantDiff = !(view === 'file' || view === 'preview' || (status === '-' && !pend));
      const opaqueNow = !wantDiff && !!pk && SL.media.opaque(pk);   // an unchanged picture, video, sound or PDF is shown as its preview
      let eNow = null, eDiff = null;
      if (!prot && !pend) { eNow = ws.fileEntry(c.I, path, to); if (wantDiff) eDiff = ws.diffEntry(c.I, path, from, to); }
      const cn = pend ? { added: F.lines(pend.text).length, removed: 0 } : eDiff && eDiff.state === 'ready' ? { added: eDiff.c.added, removed: eDiff.c.removed } : ws.counts(c.I, path, a, b);
      const approx = eNow && eNow.state === 'ready' && eNow.c.exact === false;
      const head = '<div class="ws-ph"><div class="wtop"><button type="button" class="btn sm ws-back" data-wsback title="back to the list" aria-label="Back to the list">←</button><h2 class="wpath" title="' + esc(F.vis(path)) + '"><span class="dim">' + vt(path.indexOf('/') >= 0 ? path.slice(0, path.lastIndexOf('/') + 1) : '') + '</span>' + vt(path.slice(path.lastIndexOf('/') + 1)) + '</h2>' + (tag ? '<span class="tag ' + tag[1] + '" title="' + tag[2] + ' against the start of the session">' + tag[0] + '</span>' : '') +
        (owner || pend ? '<span class="chip agent" style="--c:' + aCol(S, pend ? pend.ag : owner) + '" data-ag="' + esc(pend ? pend.ag : owner) + '">' + vt(pend ? pend.ag : owner) + '</span>' : '') +
        (last ? '<span class="chip" title="the checkpoint of the last change">' + vt(last.id) + '</span>' : '') + '<span class="num wcounts"' + (approx ? ' title="the counts are the real ones; who wrote each line is approximate here: part of this file was changed outside the agents’ tools"' : '') + '><b class="ok">+' + cn.added + '</b> <b class="err">−' + cn.removed + '</b></span></div>' +
        '<div class="wtool"><div class="seg" role="group" aria-label="Show"><button type="button" data-vw="diff" aria-pressed="' + (view === 'diff' && !opaqueNow) + '">Diff</button>' + (pk && SL.media.opaque(pk) ? '' : '<button type="button" data-vw="file" aria-pressed="' + (view === 'file') + '">Whole file</button>') + (pk ? '<button type="button" data-vw="preview" aria-pressed="' + (view === 'preview' || opaqueNow) + '" title="show the ' + SL.media.noun(pk) + ' as it looks">Preview</button>' : '') + '</div>' +
        (lastCp && !pend ? '<button type="button" class="btn sm' + (rv ? ' on' : '') + '" data-review="' + esc(path) + '" data-cpid="' + esc(lastCp) + '" aria-pressed="' + rv + '">' + (rv ? '✓ Reviewed' : '○ Mark reviewed') + '</button>' : '') + '<button type="button" class="btn sm" data-copy="' + esc(path) + '" title="copy the path">Copy path</button>' + notesBtns(W2) + '<span class="dim wnote">' + (W2.mode === 'step' ? 'this checkpoint only' : W2.mode === 'from' ? 'from the start of ' + vt(c.cur ? c.cur.id : '') + ' to now' : 'since the start of the session') + '</span></div></div>';
      if (prot) return { head, html: '<div class="ws-lock"><div class="lockbig">' + LOCK + '</div><b>Denied path</b><p>Agents cannot read <code>' + vt(path) + '</code>: the rule <code>' + esc(prot.rule) + '</code> (' + esc(prot.origin) + ', ' + esc(prot.tier) + ') applies. ' + esc(prot.why) + '.</p><p class="dim">This page does not show it either: file contents are data from the project, and a denied path has none in this session.</p></div>', pend: null };
      if (row.kind === 'symlink' && !pend) return { head, html: noneP('A symbolic link: this page does not follow it.') };
      if (pend) return { head, pend, mode: wantDiff ? 'diff' : 'file', flat: wantDiff ? F.flatDiff({ hunks: [{ oldStart: 0, oldLines: 0, newStart: 1, newLines: F.lines(pend.text).length, section: '', lines: F.lines(pend.text).map(s => ({ t: '+', s })) }] }, []) : null, ls: F.lines(pend.text), bl: [], ag: pend.ag, caret: pend.done ? -1 : 1, path };
      // the file at the end of the range decides whether there is anything to show
      if (eNow.state === 'loading' && !eNow.c) return { head, html: noneP('Loading the file…') };
      if (eNow.state === 'error') {
        if (eNow.code === 'denied') return { head, html: '<div class="ws-lock"><div class="lockbig">' + LOCK + '</div><b>Denied path</b><p>' + esc(F.vis(eNow.message)) + '</p><p class="dim">This page does not show it either.</p></div>' };
        if (eNow.status === 404 || eNow.code === 'no_file') return { head, html: noneP('This file does not exist at this point in time.') };
        return { head, html: noneP(esc(F.vis(eNow.message || 'the file could not be read')), retryBtn) };
      }
      const cNow = eNow.c, served = pk && SL.media.served(pk);
      if (pk && cNow.exists && (view === 'preview' || (cNow.binary && !wantDiff))) return { head, html: previewHtml(c, pk, path, to, cNow, lastCp) };
      if (cNow.binary && !served) return { head, html: noneP('A binary file (' + cNow.size + ' bytes): there is no text to show.') };
      if (wantDiff) {
        if (eDiff.state === 'loading' && !eDiff.c) return { head, html: noneP('Loading the difference…') };
        if (eDiff.state === 'error') return { head, html: noneP(esc(F.vis(eDiff.message || 'the difference could not be read')), retryBtn) };
        const dd = eDiff.c;
        if (dd.binary && (pk === 'image' || pk === 'svg')) return { head, html: SL.media.compareHtml({ kind: pk, path, from: SL.media.rawUrl(c.I.tab, path, from), to: cNow.exists ? SL.media.rawUrl(c.I.tab, path, to, rawVer(cNow, lastCp)) : '', fromLab: 'before · ' + pointLab(from), toLab: 'after · ' + pointLab(to), note: 'a picture has no line difference: the two versions side by side' }) };
        if (dd.binary && served && cNow.exists) return { head, html: noneP('A binary file has no line difference: it is shown as it is at the end of the range.') + previewHtml(c, pk, path, to, cNow, lastCp) };
        if (dd.binary) return { head, html: noneP('A binary file: there is no line difference to show.') };
        if (!cNow.exists && !arr(dd.hunks).length) return { head, html: noneP('This file does not exist at this point in time.') };
        const revs = isLiveEnd ? (own(c.mk.revs, path) || []).filter(v => !arr(dd.hunks).some(h => h.oldStart + ':' + h.newStart === v.key)).map(v => Object.assign({ rid: v.id, key: v.key }, F.keyParts(v.key))) : [];
        if (!arr(dd.hunks).length && !revs.length) return { head, html: '<p class="ws-none">No difference in this view. <button type="button" class="btn sm" data-vw="file">Show the whole file</button></p>' };
        const live2 = ws.liveFile(S, c.I), car = ws.editing(c.m, live2, path) && c.k === c.n ? 1 : 0;
        return { head, mode: 'diff', flat: F.flatDiff(dd, revs), bl: ws.blameOf(eNow), owner, caret: car, truncated: !!dd.truncated, canRevert: isLiveEnd, from, to, path };
      }
      if (!cNow.exists) return { head, html: noneP('This file does not exist at this point in time.') };
      return { head, mode: 'file', ls: ws.linesOf(eNow), bl: ws.blameOf(eNow), caret: ws.editing(c.m, ws.liveFile(S, c.I), path) && c.k === c.n ? 1 : 0, truncated: !!cNow.truncated, path };
    }
    /** the head's Send comments button (and Clear) while comments wait */
    const notesBtns = W2 => { const k = arr(W2.notes).length; return k ? '<button type="button" class="btn sm pri" data-sendnotes title="put every comment in the message box, with its file, line and code">Send ' + plural(k, 'comment') + '</button><button type="button" class="btn sm" data-clearnotes title="drop the comments">Clear</button>' : ''; };
    /** what the address of a file's bytes changes with: its last checkpoint and its size, so that a picture that changed is fetched again */
    const rawVer = (cNow, lastCp) => (lastCp || '') + '.' + cNow.size;
    const pointLab = p => (p === 'live' ? 'now' : p === 'base' ? 'before the session' : p);
    /** the Preview of a file at a point: the picture, video, sound or PDF the browser draws from its bytes; Markdown, a diagram or a table
     *  drawn from its text (SL.media) */
    function previewHtml(c, pk, path, at, cNow, lastCp) {
      const M = SL.media, v = rawVer(cNow, lastCp);
      if (M.served(pk)) return M.servedHtml({ kind: pk, url: M.rawUrl(c.I.tab, path, at, v), path, size: cNow.size, label: at === 'live' || at === 'base' ? '' : 'as at checkpoint ' + at });
      const text = typeof cNow.text === 'string' ? cNow.text : '', cut = cNow.truncated ? noneP('The file is longer than the page reads: the preview shows its first part.') : '';
      if (pk === 'markdown') return cut + M.mdHtml(text, { path, tab: c.I.tab, at, v });
      if (pk === 'mermaid') return cut + '<div class="pv">' + M.mermaidHtml(text) + '</div>';
      return cut + M.tableHtml(text, pk === 'tsv' ? '\t' : ',');
    }
    /* ---------------- review comments: a click on a line number comments that line; Send puts them all in the message box ---------------- */
    /** the comments of the session on the file the pane shows, by side and line ("new:12"), drawn once per paint */
    function notedOf(c, path) { if (c._noted && c._noted.path === path) return c._noted.keys; const keys = new Set(); arr(c.W.notes).forEach(x => { if (x.path === path) keys.add(x.side + ':' + x.n); }); c._noted = { path, keys }; return keys; }
    /** the line-number cell of a row: a button-like cell that comments the line (side: new, or old for a deleted line); marked when commented */
    function lnCell(c, o, side, n) { const on = o.path && notedOf(c, o.path).has(side + ':' + n); return '<i class="lnc' + (on ? ' noted' : '') + '" role="button" tabindex="0" data-ln="' + n + '" data-sd="' + side + '" title="' + (on ? 'your comment on this line: click to edit it' : 'comment on this line') + '">' + n + '</i>'; }
    /** the comment dialog of one line: what the line says, the comment (an existing one to edit or remove) */
    /** change the session's comments: f(notes) returns the new list (the view state object is made again on every read: wsOf) */
    function setNotes(S, f) { const W3 = wsOf(S); W3.notes = f(arr(W3.notes)); S.touch(); H.sig.all = null; paint(); }
    function noteDialog(S, path, side, n, code) {
      const W2 = wsOf(S), cur = arr(W2.notes).find(x => x.path === path && x.side === side && x.n === n);
      ui.modal({ title: 'Comment on line ' + n, kicker: F.vis(path).slice(-60), desc: side === 'old' ? 'a removed line' : '', color: 'var(--fe)', focus: '#noteIn',
        body: '<div class="diff wdiff" style="margin:0 0 10px"><div class="ln ' + (side === 'old' ? 'del' : 'ctx') + '"><b class="who"></b><i>' + n + '</i><s>' + (side === 'old' ? '−' : '') + '</s><span>' + vt(code) + '</span></div></div>' +
          '<textarea id="noteIn" rows="4" style="width:100%" placeholder="what should change here" aria-label="Your comment">' + esc(cur ? cur.text : '') + '</textarea>' +
          '<p class="stubnote">Comments wait on their lines until you send them: <b>Send comments</b> puts them all in the message box, each with its file, line and code, for the agent to act on.</p>' +
          '<div class="row2"><button class="btn pri" type="button" data-ok>' + (cur ? 'Save' : 'Add comment') + '</button>' + (cur ? '<button class="btn danger" type="button" data-del>Remove</button>' : '') + '<button class="btn" type="button" data-no>Cancel</button></div>',
        onMount(b, scm, close) {
          const inp = $('#noteIn', b), save = () => { const t = inp.value.trim(); close(); setNotes(S, ns => ns.filter(x => x !== cur).concat(t ? [{ path, side, n, code: String(code).slice(0, 300), text: t.slice(0, 4000) }] : [])); };
          scm.listen($('[data-ok]', b), 'click', save);
          scm.listen(inp, 'keydown', e => { if (e.key === 'Enter' && (e.ctrlKey || e.metaKey)) { e.preventDefault(); save(); } });
          const del = $('[data-del]', b); if (del) scm.listen(del, 'click', () => { close(); setNotes(S, ns => ns.filter(x => x !== cur)); });
          scm.listen($('[data-no]', b), 'click', close);
        } });
    }
    /** the message of the comments: file:line, the line as it reads, the comment; files in the order they were first commented, lines in order */
    function notesText(notes) {
      const files = []; notes.forEach(x => { if (files.indexOf(x.path) < 0) files.push(x.path); });
      const parts = files.map(p => notes.filter(x => x.path === p).sort((a, b) => a.n - b.n || (a.side === 'old' ? -1 : 1)).map(x => p + ':' + x.n + (x.side === 'old' ? ' (a removed line)' : '') + '\n  > ' + String(x.code).trim().slice(0, 200) + '\n  ' + x.text.replace(/\n/g, '\n  ')).join('\n\n'));
      return 'Review comments on the changes (file:line, the line as it reads, then my comment). Address each one:\n\n' + parts.join('\n\n');
    }
    /** Send comments: they leave their lines and wait in the message box, to be read and sent */
    function sendNotes(S) {
      const W2 = wsOf(S), notes = arr(W2.notes); if (!notes.length) return;
      const text = notesText(notes), had = String(S.ui.draft || '').trim();
      if (had.startsWith('/')) { ui.toast('The message box holds a command: send or clear it first, then send the comments', 'warm'); return; }   // a command line would take the comments with it
      const v = had ? had + '\n\n' + text : text; S.ui.draft = v; if (ui.setDraft) ui.setDraft(v);
      setNotes(S, () => []);
      if (ui.messageManager) ui.messageManager(); ui.toast(plural(notes.length, 'comment') + ' in the message box: read them and press Enter to send', 'ok');
    }

    /** one row of a diff (see F.flatDiff): the hunk head, a context, added, deleted or elided line */
    function diffRowHtml(c, o, i) {
      const R = o.flat, k = R.kind[i], S = c.S;
      if (k === 0 || k === 5) {
        if (k === 5) { const v = R.reverted[R.hunk[i]]; return '<div class="ln hunk wh"><b class="who"></b><i></i><s></s><span class="hh2">@@ -' + v.oldStart + ' +' + v.newStart + ' @@</span><span class="rvd">⟲ reverted by you</span><button type="button" class="btn sm" data-unrev="' + esc(v.rid) + '" data-key="' + esc(v.key) + '">Undo</button></div>'; }
        const hk = R.hunks[R.hunk[i]], key = hk.oldStart + ':' + hk.newStart;
        return '<div class="ln hunk wh"><b class="who"></b><i></i><s></s><span class="hh2">@@ -' + hk.oldStart + ',' + hk.oldLines + ' +' + hk.newStart + ',' + hk.newLines + ' @@ ' + vt(hk.section || '') + '</span>' + (o.pend ? '' : '<button type="button" class="btn sm" data-rev="' + esc(key) + '"' + (o.canRevert ? ' title="put this hunk back as it was"' : ' disabled title="return to live to revert: a hunk is put back in the file as it is now"') + '>Revert hunk</button>') + '</div>';
      }
      const l = R.hunks[R.hunk[i]].lines[R.line[i]];
      if (k === 4) return '<div class="ln hunk"><b class="who"></b><i></i><s></s><span>… ' + vt(l.s) + '</span></div>';
      if (k === 3) return '<div class="ln del"><b class="who"></b>' + lnCell(c, o, 'old', R.oldNo[i]) + '<s>−</s><span>' + hl(l.s) + '</span></div>';
      const nn = R.newNo[i], bi = o.bl && o.bl[nn - 1];
      if (k === 2) {
        const ag = o.pend ? o.ag : (bi && bi.ag !== '-' && bi.ag) || o.owner || '-', lastAdd = R.lastAdd, car = o.caret === 1 && i === lastAdd;
        return '<div class="ln add' + (car ? ' caretline' : '') + '" style="--ag:' + aCol(S, ag) + ';--ag-a:' + aTint(S, ag) + '"><b class="who" data-ag="' + esc(ag === '-' ? '' : ag) + '" title="written by ' + esc(ag === '-' ? '' : ag) + (bi && bi.id ? ' · ' + esc(bi.id) : '') + '">' + vt(ag === '-' ? '' : ag) + '</b>' + lnCell(c, o, 'new', nn) + '<s>+</s><span>' + hl(l.s) + '</span></div>';
      }
      const ob = bi || {};
      return '<div class="ln ctx" style="--ag:' + aCol(S, ob.ag) + '"><b class="who dimw">' + (ob.ag && ob.ag !== '-' ? vt(ob.ag) : '') + '</b>' + lnCell(c, o, 'new', nn) + '<s></s><span>' + hl(l.s) + '</span></div>';
    }
    function fileRowHtml(c, o, i) {
      const bl = o.bl, b = bl[i] || {}, prev = i ? bl[i - 1] : null, first = i === 0 || !prev || prev.ag !== b.ag, mine = b.ag && b.ag !== '-', last = i === o.ls.length - 1;
      return '<div class="ln' + (mine ? ' add own' : '') + (o.caret === 1 && last ? ' caretline' : '') + '" style="--ag:' + aCol(c.S, b.ag) + ';--ag-a:' + aTint(c.S, b.ag) + '"><b class="who" ' + (mine ? 'data-ag="' + esc(b.ag) + '" title="written by ' + esc(b.ag) + (b.id ? ' · ' + esc(b.id) : '') + '"' : '') + '>' + (first && mine ? vt(b.ag) : '') + '</b>' + lnCell(c, o, 'new', i + 1) + '<s></s><span>' + hl(o.ls[i]) + '</span></div>';
    }
    const TRUNC = '<div class="ln hunk"><b class="who"></b><i></i><s></s><span>… truncated: the page shows the first part of this file</span></div>';
    const TRUNC_D = '<div class="ln hunk"><b class="who"></b><i></i><s></s><span>… the difference is truncated: the page shows its first part</span></div>';
    /** draw the body of the file pane: short ones in full (the markup of the reference page), long ones as a window */
    function paintBody(c, o) {
      if (o.html != null) { VB.off(); return put(body, o.html); }
      const R = o.flat; let n, rowHtml, kindOf, pinOf = null; const tail = o.truncated ? (o.mode === 'diff' ? TRUNC_D : TRUNC) : '';
      if (o.mode === 'diff') {
        let la = -1; const lh = R.n ? R.head[R.n - 1] : -1; for (let i = R.n - 1; i >= 0 && R.head[i] === lh; i--) if (R.kind[i] === 2) { la = i; break; } R.lastAdd = la;
        n = R.n; rowHtml = i => diffRowHtml(c, o, i); kindOf = i => (R.kind[i] === 0 || R.kind[i] === 5 ? 'h' : 'l'); pinOf = i => R.head[i];
      } else { n = o.ls.length; rowHtml = i => fileRowHtml(c, o, i); kindOf = () => 'l'; }
      const cls = 'diff wdiff' + (o.mode === 'file' ? ' whole' : '');
      if (n <= WIN_DIFF) { VB.off(); let h = ''; for (let i = 0; i < n; i++) h += rowHtml(i); return put(body, '<div class="' + cls + '">' + h + tail + '</div>'); }
      if (body._h !== 'win' || !$('.wdiff', body)) { body.innerHTML = '<div class="' + cls + '"></div>'; body.scrollTop = 0; }
      $('.wdiff', body).className = cls; VB.set(n, rowHtml, kindOf, pinOf, tail); VB.draw(true); body._h = 'win'; return true;
    }

    /* ---------------- paint ---------------- */
    /** a short string that changes when anything the section draws changed: the section is drawn only then */
    function sigOf(c, extra) {
      const W2 = c.W;
      return [c.S.id, c.I && c.I.key, W2.tab, c.k, W2.cp, W2.mode, W2.view, W2.group, W2.q, W2.changed, W2.unreviewed, W2.file, W2.pane, W2.cpMore, arr(W2.notes).length + ':' + arr(W2.notes).map(x => x.text.length).join(','), JSON.stringify(W2.closed), c.mk && c.mk.stamp, c.pends && c.pends.map(p => p.path + p.text.length).join(','), c.m ? c.m.order.length : 0, SL.G ? SL.G.ver : 0, extra].join('|');
    }
    function paint() {
      const c = ctx(), S = c.S, W2 = c.W; DP.setPage(tabKey(W2.tab)); DP.head(headOf(c, W2, S)); const wsv = wsvEl(); wsv.dataset.tab = W2.tab; wsv.dataset.pane = W2.pane === 'file' && W2.file ? 'file' : 'list';
      $$('.ws-tabs [data-tab]', root).forEach(b => { b.setAttribute('aria-selected', String(b.dataset.tab === W2.tab)); b.setAttribute('aria-pressed', String(b.dataset.tab === W2.tab)); });
      if (!c.I) return paintDerived(c);
      const sg = sigOf(c, '');
      if (H.sig.all === sg && !H.typed) return; H.sig.all = sg;
      pickDefault(c);
      /* scrubber */
      const n = c.n; scrub.max = String(Math.max(1, n)); scrub.min = '0'; if (+scrub.value !== c.k && document.activeElement !== scrub) scrub.value = String(c.k); scrub.disabled = !n;
      const every = n > 24 ? Math.ceil(n / 14) : 1;
      const tk = ['<span class="tk" style="left:0">' + vt(c.I.base.id) + '</span>'].concat(c.I.pos.map((p, i) => (i + 1 === c.k || (i + 1) % every === 0 || i + 1 === n) ? '<span class="tk' + (i + 1 === c.k ? ' on' : '') + '" style="left:' + ((i + 1) / Math.max(1, n) * 100) + '%">' + vt(p.id) + '</span>' : '')).join(''); put(ticks, tk);
      at.textContent = c.cur ? F.vis(c.cur.id + ' · ' + c.cur.time + ' · ' + c.cur.label) : F.vis(c.I.base.id + ' · ' + c.I.base.label); live.hidden = !c.pinned; scrub.setAttribute('aria-valuetext', c.cur ? F.vis(c.cur.id + ' ' + c.cur.label) : 'the base: ' + F.vis(c.I.base.label));
      const tot = ws.rows(S, c.I, c.steps).filter(r => r.status !== '-'); let ad = 0, de = 0; tot.forEach(r => { ad += r.add; de += r.del; });
      sum.innerHTML = '<span class="chip">' + plural(tot.length, 'file') + ' changed</span><span class="num"><b class="ok">+' + ad + '</b> <b class="err">−' + de + '</b></span>';
      /* left */
      const lh = { files: 'Files', changes: 'Changes', checkpoints: 'Checkpoints' }[W2.tab]; q('.ws-lh').textContent = lh;
      let ch = '', rcount = '';
      if (W2.tab === 'files') {
        ch = '<input class="wq-in" type="search" placeholder="filter paths" aria-label="Filter paths" autocomplete="off"><label class="chk"><input type="checkbox" data-opt="changed"' + (W2.changed ? ' checked' : '') + '> changed only</label>';
        rcount = '<span>' + c.rows.length + ' files</span>';
        const items = treeItems(c); put(ctl, ch); const fi = $('.wq-in', ctl); if (fi && fi.value !== W2.q) fi.value = W2.q;   // the typed text is the input's own: it keeps its focus and caret
        paintList(c, items, it => treeItemHtml(c, it), it => it.k, false, '<p class="ws-none">' + (W2.q || W2.changed ? 'No file matches the filter.' : 'No file to show yet: the project\u2019s files are listed here once the session has read its folder.') + '</p>');
      } else if (W2.tab === 'changes') {
        ch = '<div class="seg" role="group" aria-label="Group by"><button type="button" data-grp="agent" aria-pressed="' + (W2.group === 'agent') + '">by agent</button><button type="button" data-grp="flat" aria-pressed="' + (W2.group === 'flat') + '">flat</button></div><div class="seg" role="group" aria-label="Range"><button type="button" data-mode="since" aria-pressed="' + (W2.mode === 'since') + '" title="everything since the base, up to the point in time">since start</button><button type="button" data-mode="step" aria-pressed="' + (W2.mode === 'step') + '" title="only the checkpoint at the point in time"' + (c.cur ? '' : ' disabled') + '>only ' + vt(c.cur ? c.cur.id : '·') + '</button><button type="button" data-mode="from" aria-pressed="' + (W2.mode === 'from') + '" title="/diff ID: from the start of that checkpoint to now"' + (c.cur ? '' : ' disabled') + '>' + vt(c.cur ? c.cur.id : '·') + ' to now</button></div><label class="chk"><input type="checkbox" data-opt="unreviewed"' + (W2.unreviewed ? ' checked' : '') + '> unreviewed</label>';
        const items = changeItems(c), nChg = c._changes.length; rcount = '<span>' + plural(nChg, 'file') + '</span>'; put(ctl, ch);
        paintList(c, items, it => changeItemHtml(c, it), it => it.k === 'g' ? 'g' : 'r', true, '<p class="ws-none">' + (W2.unreviewed ? 'Everything here is reviewed.' : 'No file changed in this view. What the agents write shows here, by agent.') + '</p>');
      } else if (W2.tab === 'checkpoints') { put(ctl, ''); VL.off(); put(left, cpsHtml(c)); rcount = '<span>' + c.I.cps.length + ' · ' + c.I.pos.length + ' with files</span>'; }
      q('.ws-lr').innerHTML = rcount;
      /* centre */
      {
        const o = bodyOf(c); H.typed = !!(o.pend && !o.pend.done) || (!!o.caret && o.caret === 1);
        put(fh, o.head); const bt = body.scrollTop, changedBody = paintBody(c, o); if (changedBody && H.typed) body.scrollTop = body.scrollHeight; else if (changedBody && !VB.on) body.scrollTop = bt;
        /* notes */
        let nt = '';
        if (c.pinned) nt += '<div class="wnr tt"><span><b>Time travel</b> · the project as it was after <b class="mono">' + vt(c.cur ? c.cur.id : c.I.base.id) + '</b>' + (c.cur ? ' (' + esc(c.cur.time) + ')' : '') + '; the session is at <b class="mono">' + vt(c.I.pos[c.n - 1].id) + '</b>.</span><button type="button" class="btn sm" data-golive>Return to live</button></div>';
        if (c.mk.restore) nt += '<div class="wnr rs"><span><b>↺ Restored</b> · ' + plural(c.mk.restore.files.length, 'file') + ' put back to before <b class="mono">' + vt(c.mk.restore.to) + '</b>; a safety checkpoint <b class="mono">' + vt(c.mk.restore.safety) + '</b> was taken first.</span><button type="button" class="btn sm" data-undorestore>Undo the restore</button></div>';
        note.hidden = !nt; put(note, nt);
      }
    }
    /** the left list: short ones whole, long ones as a window over `items` */
    function paintList(c, items, htmlOf, kindOf, grouped, empty) {
      if (!items.length) { VL.off(); put(left, empty); return; }
      if (items.length <= WIN_LIST) { VL.off(); put(left, items.map(htmlOf).join('')); return; }
      const key = c.W.tab + '|' + c.S.id; if (left._wsKey !== key) { left._wsKey = key; left.scrollTop = 0; }
      let pin = null;
      if (grouped) { const gi = new Int32Array(items.length); let g = -1; items.forEach((it, i) => { if (it.k === 'g' && !it.rest) g = i; gi[i] = g; }); pin = i => gi[i]; }
      VL.set(items.length, i => htmlOf(items[i]), i => kindOf(items[i]), pin, ''); VL.draw(true); left._h = 'win';
    }
    /** while the history loads or cannot be read: the files the tool calls touched, as a list; the transcript is the record */
    const err0 = st => st.state === 'error' || st.state === 'none';
    function paintDerived(c) {
      const rows = derived(c.S), st = c.st || ws.status(c.S); H.sig.all = null; VL.off(); VB.off(); scrub.disabled = true; live.hidden = true; at.textContent = err0(st) ? 'history not readable' : 'loading the history'; put(ticks, '');
      const err = st.state === 'error' || st.state === 'none', msg = err ? esc(F.vis(st.message || 'the workspace could not be read')) : LOADING;
      sum.innerHTML = '<span class="chip">' + plural(rows.length, 'file') + ' touched</span><span class="dim">' + (err ? (st.state === 'none' ? 'no history for this session' : 'the history is not readable') : 'loading the history') + '</span>';
      q('.ws-lh').textContent = { files: 'Files', changes: 'Changes', checkpoints: 'Checkpoints' }[c.W.tab]; const wsv0 = wsvEl(); wsv0.dataset.tab = c.W.tab; wsv0.dataset.pane = c.W.pane === 'file' ? 'file' : 'list'; q('.ws-lr').innerHTML = '<span>' + rows.length + '</span>'; put(ctl, '');
      put(left, c.W.tab === 'checkpoints' ? ((c.m && c.m.ckpts.length ? c.m.ckpts.map(k => '<div class="wc"><span class="wcm"><b class="cid">' + vt(k.id) + '</b><span class="ctm num">' + esc(k.ts || '') + '</span><span class="clb">' + vt(k.note) + '</span><span class="cmeta"><span class="num">' + plural(k.files, 'file') + '</span></span></span></div>').join('') : '<p class="ws-none">No checkpoint yet: the first turn that writes a file takes one.</p>')) : rows.length ? rows.map(r => '<div class="wfr' + (c.W.file === r.path ? ' sel' : '') + '"><button type="button" class="wf" data-ag="' + esc(r.ag) + '" data-file="' + esc(r.path) + '" style="--c:' + aCol(c.S, r.ag) + '"><span class="wn">' + vt(r.path) + '</span><span class="wr"><span class="wcnt"><b class="ok">+' + r.add + '</b> <b class="err">−' + r.del + '</b></span><span class="wo" style="color:' + aCol(c.S, r.ag) + '">' + vt(r.ag) + '</span></span></button></div>').join('') : '<p class="ws-none">' + (err ? msg + (st.state === 'error' ? retryBtn : '') : LOADING) + '</p>');
      const pick = c.W.file && rows.some(r => r.path === c.W.file) ? c.W.file : (rows[0] && rows[0].path), calls = []; if (pick && c.m) c.m.order.forEach(id => (c.m.chan[id] || []).forEach(e => { if (e.k === 'tool' && e.file === pick && !e.refused) calls.push({ id, e }); })); calls.sort((a, b) => a.e.t - b.e.t);
      put(fh, '<div class="ws-ph"><div class="wtop"><button type="button" class="btn sm ws-back" data-wsback aria-label="Back to the list">←</button><h2 class="wpath">' + (pick ? vt(pick) : vt(c.S.name)) + '</h2></div></div>');
      put(body, (pick ? '<div class="wcalls"><h3 class="lab">what the agents did to this file</h3><table class="tbl"><thead><tr><th>time</th><th>agent</th><th>tool</th><th class="r">lines</th><th>result</th></tr></thead><tbody>' + calls.map(({ id, e }) => '<tr data-ag="' + esc(id) + '"><td class="num dim">' + (SL.u.todAt ? SL.u.todAt(c.S, e) : U.tod(c.S.meta.t0, e.t)) + '</td><td style="color:' + aCol(c.S, id) + ';font-weight:700">' + vt(id) + '</td><td class="bright mono">' + vt(e.name) + '</td><td class="r num"><b class="ok">+' + (e.add || 0) + '</b> <b class="err">−' + (e.del || 0) + '</b></td><td class="dim">' + vt(e.out || '') + '</td></tr>').join('') + '</tbody></table></div>' : '') + '<p class="ws-none">' + (err ? msg + (st.state === 'error' ? retryBtn : '') : LOADING) + '</p>'); note.hidden = true;
    }

    /* ---------------- input ---------------- */
    /** the head's primary action, for the tab that shows */
    function headAct() {
      const c = ctx(), W2 = c.W, S = c.S;
      if (W2.tab === 'files') ui.ws.setTab('changes');
      else if (W2.tab === 'changes') setW({ unreviewed: !W2.unreviewed });
      else if (W2.tab === 'checkpoints' && c.I && c.n) restoreDialog(S, c.I.pos[c.n - 1].id);
    }
    const setW = (patch, scroll) => { const S = SL.sessions.active, W2 = wsOf(S); Object.assign(W2, patch); S.touch(); H.sig.all = null; paint(); if (scroll) body.scrollTop = 0; };
    const retry = () => { const S = SL.sessions.active, I = ws.info(S); if (I) { const D = ws.dataOf(S); D.lru.forEach((e, k) => { if (e.state === 'error') D.lru.delete(k); }); } ws.refresh(S); H.sig.all = null; SL.loop.dirty = true; };
    sc.listen(root, 'click', e => {
      const t = e.target, S = SL.sessions.active, c = ctx(), W2 = c.W;
      const tab = t.closest('.ws-tabs [data-tab]'); if (tab) { ui.ws.setTab(tab.dataset.tab); return; }
      if (t.closest('[data-retry]')) { retry(); return; }
      if (t.closest('[data-wsback]')) { setW({ pane: 'list' }); return; }
      const lnc = t.closest('[data-ln]'); if (lnc && W2.file) { const row = lnc.closest('.ln'), code = row && row.lastElementChild ? row.lastElementChild.textContent : ''; noteDialog(S, W2.file, lnc.dataset.sd === 'old' ? 'old' : 'new', +lnc.dataset.ln, code); return; }
      if (t.closest('[data-sendnotes]')) { sendNotes(S); return; }
      if (t.closest('[data-clearnotes]')) { const k = arr(W2.notes).length; ui.confirm({ title: 'Clear the comments', text: 'Drop ' + plural(k, 'comment') + ' without sending ' + (k === 1 ? 'it' : 'them') + '?', ok: 'Clear', danger: true, run: () => setNotes(S, () => []) }); return; }
      const d = t.closest('[data-dir]'); if (d) { W2.closed[d.dataset.dir] = d.getAttribute('aria-expanded') === 'true'; S.touch(); H.sig.all = null; paint(); return; }
      const rev = t.closest('[data-review]'); if (rev) { if (c.I) SL.act.markReviewed(rev.dataset.review, rev.dataset.cpid, rev.getAttribute('aria-pressed') !== 'true'); return; }
      const f = t.closest('[data-file]'); if (f && !t.closest('[data-rev],[data-unrev],[data-copy]')) { setW({ file: f.dataset.file, view: W2.view, pane: 'file' }, true); return; }
      const vw = t.closest('[data-vw]'); if (vw) { setW({ view: vw.dataset.vw }); return; }
      const gp = t.closest('[data-grp]'); if (gp) { setW({ group: gp.dataset.grp }); return; }
      const md = t.closest('[data-mode]'); if (md) { setW({ mode: md.dataset.mode }); return; }
      const cpd = t.closest('[data-cpdiff]'); if (cpd) { if (!c.I) return; setW({ tab: 'changes', cp: c.n && c.I.pos[c.n - 1].id === cpd.dataset.cpdiff ? null : cpd.dataset.cpdiff, mode: 'from', file: null, pane: 'list' }); if (inPanel && ui.panel) ui.panel.show('changes'); return; }
      const rst = t.closest('[data-restore]'); if (rst) { restoreDialog(SL.sessions.active, rst.dataset.restore); return; }
      if (t.closest('[data-cpmore]')) { setW({ cpMore: W2.cpMore + CPS_PAGE }); return; }
      const cp = t.closest('[data-cp]'); if (cp) { if (!c.I) return; const last = c.I.pos[c.n - 1]; setW({ cp: last && last.id === cp.dataset.cp ? null : cp.dataset.cp }); return; }
      const rv = t.closest('[data-rev]'); if (rv) { revertDialog(rv.dataset.rev); return; }
      const ur = t.closest('[data-unrev]'); if (ur) { SL.act.unrevertHunk(W2.file, ur.dataset.key, undefined, { rid: ur.dataset.unrev }); return; }
      const cpy = t.closest('[data-copy]'); if (cpy) { U.copy(cpy.dataset.copy).then(ok => ui.toast(ok ? 'path copied' : 'copy is not available here', ok ? 'ok' : 'warm')); return; }
      if (t.closest('[data-golive]') || t.closest('.ws-live')) { setW({ cp: null }); return; }
      if (t.closest('[data-undorestore]')) { SL.act.undoRewind(); return; }
    });
    sc.listen(root, 'input', e => { const t = e.target; if (t.id === 'wsScrub') { const c = ctx(), k = +t.value; if (!c.I) return; setW({ cp: k >= c.n ? null : k === 0 ? 'base' : c.I.pos[k - 1].id }); } else if (t.classList.contains('wq-in')) { const S = SL.sessions.active; wsOf(S).q = t.value; H.sig.all = null; paint(); } });
    sc.listen(root, 'change', e => { const t = e.target; if (t.dataset && t.dataset.opt) { setW({ [t.dataset.opt]: t.checked }); } });
    sc.listen(root, 'keydown', e => {
      const t = e.target; if ((e.key === 'Enter' || e.key === ' ') && t.matches && t.matches('[data-ln]')) { e.preventDefault(); t.click(); return; }   // a line number comments its line from the keyboard too
      if (!t.closest || !t.closest('.ws-left')) return;
      if (e.key === 'ArrowDown' || e.key === 'ArrowUp') {
        const step = e.key === 'ArrowDown' ? 1 : -1;
        const row = VL.on && t.closest ? t.closest('[data-vi]') : null;
        if (row) {   // a long list: the next row may not be drawn yet
          let i = +row.dataset.vi + step; const ok = k => k === 'f' || k === 'd' || k === 'r'; while (i >= 0 && i < VL.items && !ok(VL.kindOf(i))) i += step;
          if (i >= 0 && i < VL.items) { e.preventDefault(); VL.reveal(i); const n = left.querySelector('[data-vi="' + i + '"]'), f = n && (n.matches('.wf,.wd') ? n : n.querySelector('.wf')); if (f) f.focus({ preventScroll: true }); }
          return;
        }
        const bs = $$('.ws-list .wf, .ws-list .wd, .ws-list .wcm:not([disabled])', root), i = bs.indexOf(t);
        if (i >= 0) { e.preventDefault(); const n = bs[Math.max(0, Math.min(bs.length - 1, i + step))]; n.focus(); } else if (t.classList.contains('wq-in') && e.key === 'ArrowDown') { const f = bs[0]; if (f) { e.preventDefault(); f.focus(); } }
      }
    });
    scrub.addEventListener('keydown', () => { SL.time.noteKey(); });

    /* ---------------- dialogs: hunk revert ---------------- */
    function revertDialog(key, note) {
      const c = ctx(); if (!c.I) return; const S = c.S, path = c.W.file, [from, to] = pointsOf(c), h = ws.hunks(c.I, path, c.range[0], c.range[1]), hk = h.hunks.find(x => x.oldStart + ':' + x.newStart === key); if (!hk) return;
      const changed = hk.lines.filter(l => l.t === '+' || l.t === '-'), put = changed.filter(l => l.t === '-').length, out = changed.length - put;
      const pv = changed.map(l => '<div class="ln ' + (l.t === '+' ? 'del' : 'add') + '"><b class="who"></b><i></i><s>' + (l.t === '+' ? '−' : '+') + '</s><span>' + hl(l.s) + '</span></div>').join('');
      ui.modal({ title: 'Revert this hunk', kicker: F.vis(path).slice(0, 60), desc: 'put ' + plural(changed.length, 'line') + ' back as they were before', color: 'var(--rv)', focus: '[data-no]', body: (note ? '<p class="stubnote"><span class="warm">' + esc(note) + '</span></p>' : '') + '<p class="stubnote">The hunk at line ' + hk.newStart + ' of <b class="mono">' + vt(path) + '</b> goes back to its earlier text: ' + plural(put, 'line') + ' put back, ' + plural(out, 'line') + ' taken out. What the revert would do, line by line:</p><div class="diff wdiff" style="max-height:50vh;overflow:auto" tabindex="0" aria-label="the lines the revert changes">' + pv + '</div><div class="row2"><button class="btn danger" type="button" data-ok>Revert the hunk</button><button class="btn" type="button" data-no>Cancel</button></div>',
        onMount(b, scm, close) {
          scm.listen($('[data-ok]', b), 'click', async () => {
            close(); const r = await ws.ops.revert(S, path, hk, from, to);
            if (r.code === 'changed') {   // the file or the hunk changed since it was shown: the new diff is in the cache; the same hunk is shown again when it is still there
              const again = r.diff && r.diff.hunks.some(x => x.oldStart + ':' + x.newStart === key);
              if (again) revertDialog(key, 'The file changed since the diff was drawn: this is the hunk now. Look at it and confirm again; nothing was written.'); else ui.toast(r.message, 'warm');
            }
          });
          scm.listen($('[data-no]', b), 'click', close);
        } });
    }

    /* ---------------- live: typing caret and the update hook ---------------- */
    sc.update(() => paint());
    let acc = 0;
    sc.frame((dt, vtm, S2) => { if (!H.typed) return; acc += dt; if (acc < 0.12) return; acc = 0; const c = ctx(); if (!c.I) return; const o = bodyOf(c); H.typed = !!(o.pend && !o.pend.done) || o.caret === 1; if (paintBody(c, o)) body.scrollTop = body.scrollHeight; if (c.W.tab === 'changes') { const items = changeItems(c); if (items.length <= WIN_LIST) put(left, items.map(it => changeItemHtml(c, it)).join('')); } });
    paint();
  }
  SL.views.register({ name: 'workspace', title: 'Workspace', nav: true, mount });
  /** Show the Workspace at tab: the side panel when the shell has one (ui.panel), else the Workspace page; a mounted Workspace repaints
   *  from the session's view state. */
  function showAt(S, tab) {
    if (ui.panel && ui.panel.show) { ui.panel.show(tab); S.touch(); return; }
    if (SL.views.current && SL.views.current.name === 'workspace') S.touch(); else SL.views.show('workspace', { tab });
  }
  /** the Workspace's API for the rest of the page (the panel, the chat's tool rows, the palette): it sets the session's own view state;
   *  the mounted Workspace repaints from it */
  ui.ws = {
    counts, derived, TABS,
    /** Change the tab of the mounted Workspace (the panel's tabs call it). */
    setTab(t) { const S = SL.sessions.active; if (!S || TABS.indexOf(t) < 0) return; const W = wsOf(S); if (W.tab !== t) { W.tab = t; W.pane = 'list'; } S.touch(); },
    /** Open a file of the project at tab: the panel opens there with the file shown. */
    open(path, tab, view) { const S = SL.sessions.active; if (!S) return; const W = wsOf(S); Object.assign(W, { file: path, view: view || 'diff', tab: TABS.indexOf(tab) >= 0 ? tab : W.tab || 'files', pane: 'file' }); showAt(S, W.tab); },
    /** /rewind ID from the page: the Checkpoints tab and the restore dialog of ID. */
    restore(id) { const S = SL.sessions.active; if (!S) return; Object.assign(wsOf(S), { tab: 'checkpoints', cp: null, pane: 'list' }); showAt(S, 'checkpoints'); restoreDialog(S, id); },
    /** The restore dialog of checkpoint id of S, with after() run when the files were put back: a rewind from a message uses it. */
    restoreThen(S, id, after) { restoreDialog(S, id, null, null, after); },
    /** /diff [id]: the newest checkpoint's change, or everything from the start of id to now */
    diff(id) { const S = SL.sessions.active; if (!S) return; const I = ws.info(S); const cp = id && I ? I.cps.find(c => c.id === id && c.step) : null; if (id && !cp) { ui.toast(id + ' has nothing to diff', 'warm'); return; } Object.assign(wsOf(S), { tab: 'changes', mode: cp ? 'from' : 'step', cp: cp ? cp.id : null, file: null, pane: 'list' }); showAt(S, 'changes'); },
    /** Show the project as it was at checkpoint id (null: live), at tab. */
    setCp(id, tab) { const S = SL.sessions.active; if (!S) return; Object.assign(wsOf(S), { cp: id }, tab && TABS.indexOf(tab) >= 0 ? { tab } : {}); showAt(S, wsOf(S).tab); },
    /** the files an agent owns at the live edge: [{path, st, add, del}] */
    filesOf(S, id) { return ws.filesOf(S, id); },
  };
})(SL);
