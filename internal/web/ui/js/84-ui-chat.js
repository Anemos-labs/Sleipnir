/* 84-ui-chat.js: SL.chat, the conversation: what the person writes, what the main agent says, the steps of its work (tool calls that
 * follow one another between two messages fold into one group that opens), its child agents as cards (84b-ui-agents.js draws them),
 * and under it the notices, the goal plan, the question that waits, what runs now and the message box. The person talks to the main
 * agent only; a child agent's card is read-only.
 *
 * A row is drawn as soon as its event reaches the view (live, the frame after it arrived). A log that is scrolled to its end stays at
 * the end; one scrolled up counts what came below it. A log is drawn from its last FIRST rows, and scrolling up to its top draws the
 * MORE before them, as long as the model holds them; one that follows its end keeps at most ROW_CAP rows. The entries
 * live in the model (m.chan); this file renders them. A message the server is still streaming keeps growing: its row reads the entry's
 * current text every frame until the server ends it. SL.chat.makeLog is the same log over any channel: a child's card uses it for the
 * child's own transcript. */
(function (SL) {
  'use strict';
  const U = SL.u, { $, $$, esc, mk, frag, tod, fmtK, fmtUsd, agCol, own, clip1 } = U, calc = SL.calc, ui = SL.ui = SL.ui || {};
  /** A number from an entry for markup: a finite number, else d (never the server's text). */
  const nm = (x, d) => typeof x === 'number' && isFinite(x) ? x : (d == null ? 0 : d);
  const ROW_CAP = 220, FIRST = 100, MORE = 100;
  const pasteChips = t => esc(t).replace(/\[pasted text #\d+ \+\d+ lines\]/g, m => '<span class="pastechip">' + m + '</span>');
  /** An image a person attached, as a message carries it ([[image:REF|name]], agent.ImageToken). */
  const IMG_TOK = /\[\[image:([0-9a-f]{64})(?:\|([^\]\n]{0,200}))?\]\]/g;
  /** Where a picture of the session's blob store is served: by the live session (GET /api/sessions/{id}/images/{ref}), or, for a
   *  replayed or followed tab, which has none, from the recorded session's own store (GET /api/recorded/{sid}/images/{ref}). */
  const imgSrc = (S, ref) => S.recorded && S.sid ? '/api/recorded/' + SL.api.seg(S.sid) + '/images/' + ref : SL.api.tab(S.id) + '/images/' + ref;
  /** The picture of an attached image in the person's row: served by the session (GET /images/{ref}); the name stays as a chip. */
  function imgHtml(S, ref, name) {
    const label = '<span class="pastechip">image' + (name ? ': ' + esc(name) : '') + '</span>';
    if (!S || S.id == null || S.id === '' || S.placeholder || !SL.api) return label;
    return '<span class="uimg"><img src="' + esc(imgSrc(S, ref)) + '" alt="' + esc(name || 'attached image') + '" loading="lazy" decoding="async">' + label + '</span>';
  }
  /** The pictures a tool call returned (a read image, a screenshot), served by the session like an attached one; one the session no
   *  longer has is taken out of the page. */
  function toolImgs(S, e) {
    if (!S || S.id == null || S.id === '' || S.placeholder || !SL.api) return '';
    return '<span class="uimgs timgs">' + e.images.map(ref => '<span class="uimg timg"><img src="' + esc(imgSrc(S, ref)) + '" alt="' + esc('what ' + (e.name || 'the tool') + ' returned' + (e.arg ? ': ' + e.arg : '')) + '" loading="lazy" decoding="async"></span>').join('') + '</span>';
  }
  /** A person's text with its paste chips, and its attached images as pictures. */
  const chip = (t, S) => {
    t = String(t == null ? '' : t); let out = '', last = 0, imgs = '';
    t.replace(IMG_TOK, (m0, ref, name, i) => { out += pasteChips(t.slice(last, i)); imgs += imgHtml(S, ref, name); last = i + m0.length; return m0; });
    out += pasteChips(t.slice(last));
    return imgs ? out.replace(/\s+$/, '') + '<span class="uimgs">' + imgs + '</span>' : out;
  };
  ui.imageChips = chip;
  /* an attached picture opens at full size; one the session no longer has leaves its name chip */
  if (typeof document !== 'undefined' && typeof document.addEventListener === 'function') document.addEventListener('click', e => {
    const im = e.target && e.target.closest && e.target.closest('.uimg img'); if (!im || !ui.modal) return;
    const tool = !!im.closest('.timg');
    ui.modal({ title: im.alt || (tool ? 'Image' : 'Attached image'), kicker: 'image', desc: tool ? 'as the tool returned it (the model reads its description once the image leaves its history)' : 'as attached to the message (the model reads its description once it is no longer attached)', wide: true, cls: 'uimgdlg',
      body: '<img class="uimg-full" src="' + esc(im.getAttribute('src')) + '" alt="' + esc(im.alt) + '">' });
  });
  if (typeof document !== 'undefined' && typeof document.addEventListener === 'function') document.addEventListener('error', e => { const t = e.target; if (t && t.tagName === 'IMG' && t.closest && t.closest('.uimg')) t.remove(); }, true);
  /** The whole of one tool call, read from the session's log (GET /api/sessions/{id}/tools/{agent}/{tid}): the full command or path,
   *  its full output, its arguments as JSON. The rows show a line of each; this is where the rest is. */
  ui.toolDetail = {
    open(S, ag, tid, e) {
      if (!S || !ag || !tid) return;
      const head = (e && e.name ? esc(e.name) + ' ' : '') + '<span class="dim">' + esc(ag) + ' · ' + esc(tid) + '</span>';
      ui.modal({ title: 'Tool call', kicker: ag, desc: 'the whole command and its whole output', wide: true, color: agCol(ag), cls: 'tooldet',
        body: '<div class="tdh">' + head + '</div><p class="stubnote tdload">reading the session’s log…</p>',
        onMount(b, sc) {
          SL.api.get(SL.api.tab(S.id) + '/tools/' + SL.api.seg(ag) + '/' + SL.api.seg(tid), { timeout: 60000 }).then(r => {
            if (!sc.alive) return;
            if (!r.ok) { $('.tdload', b).textContent = r.message || 'the call could not be read'; return; }
            b.innerHTML = detailHtml(r.data || {});
          });
          sc.listen(b, 'click', ev => {
            const c = ev.target.closest('[data-copy]'); if (!c) return; const pre = $('pre[data-k="' + c.dataset.copy + '"]', b); if (!pre) return;
            U.copy(pre.textContent).then(ok => ui.toast(ok ? 'copied' : 'the clipboard is not available here', ok ? 'ok' : 'warm'));
          });
        } });
    }
  };
  /** The body of the Tool call dialog from a wire.ToolDetail. */
  function detailHtml(d) {
    const st = d.running ? '<span class="tag warm">running</span>' : d.refused ? '<span class="tag err">refused</span>' : d.error ? '<span class="tag err">failed</span>' : '<span class="tag ok">ok</span>';
    const facts = [st, d.ms ? '<span class="num">' + (d.ms < 1000 ? nm(d.ms) + ' ms' : (nm(d.ms) / 1000).toFixed(1) + ' s') + '</span>' : '', d.at ? '<span class="num">' + hms(d.at) + '</span>' : '', d.chars ? '<span class="num">' + U.fmtN(nm(d.chars)) + ' characters of output</span>' : ''].filter(Boolean).join('<span class="dim"> · </span>');
    const block = (k, label, text, cls) => '<div class="tdsec"><div class="tdl"><h3 class="lab">' + label + '</h3><button class="btn sm" type="button" data-copy="' + k + '">Copy</button></div><pre class="tdpre ' + (cls || '') + '" data-k="' + k + '">' + esc(text) + '</pre></div>';
    const what = d.tool === 'bash' ? 'command' : /^(read|write|edit|ls)$/.test(d.tool || '') ? 'path' : 'call';
    let h = '<div class="tdh"><b>' + esc(d.name || d.tool || 'tool') + '</b> <span class="dim">' + esc(d.agent || '') + ' · ' + esc(d.tid || '') + '</span><span class="sp"></span>' + facts + '</div>';
    if (d.arg) h += block('arg', what, d.arg, 'cmd');
    h += d.hasOutput ? block('out', 'output' + (d.full ? ' <span class="dim">(complete; the agent was shown a shortened copy)</span>' : '') + (d.cut ? ' <span class="warm">(' + U.fmtN(nm(d.cut)) + ' bytes of the middle not shown)</span>' : ''), d.output || '(no output)', d.error ? 'err' : '') : '<p class="stubnote">' + (d.running ? 'No output yet: the call is still running.' : 'The log holds no output for this call.') + '</p>';
    if (d.input) h += '<details class="tdsec"><summary class="lab">arguments (JSON)</summary><pre class="tdpre" data-k="in">' + esc(d.input) + '</pre></details>';
    return h;
  }
  /* ---------- the change of one edit, under its row ---------- */
  /** The lines of a's change into b, each [op, text] with op ' ', '-' or '+', by their longest common subsequence; a change too large
   *  to compare line by line is its old lines then its new ones. */
  function lineDiff(a, b) {
    const n = a.length, m = b.length, out = [];
    if (n * m > 400000) { a.forEach(t => out.push(['-', t])); b.forEach(t => out.push(['+', t])); return out; }
    const L = Array.from({ length: n + 1 }, () => new Uint32Array(m + 1));
    for (let i = n - 1; i >= 0; i--) for (let j = m - 1; j >= 0; j--) L[i][j] = a[i] === b[j] ? L[i + 1][j + 1] + 1 : Math.max(L[i + 1][j], L[i][j + 1]);
    let i = 0, j = 0;
    while (i < n && j < m) { if (a[i] === b[j]) { out.push([' ', a[i]]); i++; j++; } else if (L[i + 1][j] >= L[i][j + 1]) out.push(['-', a[i++]]); else out.push(['+', b[j++]]); }
    while (i < n) out.push(['-', a[i++]]); while (j < m) out.push(['+', b[j++]]);
    return out;
  }
  /** The lines of a patch as [op, text], read by its structure: its headers (`*** Begin Patch`, `*** Update File: x`, a unified diff's
   *  `diff`, `index`, `--- a/x` and `+++ b/x` before its first hunk) and its hunk marks (`@@`) are said apart; any other line's first
   *  character is its operation, so a removed `--x` (`---x`) or an added `++x` (`+++x`) inside a hunk stays a change. */
  function patchRows(ls) {
    /* the patch tool takes a patch indented as a whole (every line with the indent of its Begin line): read it without that indent */
    const at = ls.findIndex(l => /^\s*\*\*\* Begin Patch\s*$/.test(l)), indent = at >= 0 ? ls[at].match(/^[ \t]*/)[0] : '';
    if (indent) ls = ls.map(l => l.startsWith(indent) ? l.slice(indent.length) : l);
    let body = false; const out = [];
    for (const l of ls) {
      if (/^\*\*\* /.test(l)) { out.push(['@', l]); body = /^\*\*\* Add File:/.test(l); continue; }   // an added file's lines follow at once
      if (/^@@/.test(l)) { out.push(['@', l]); body = true; continue; }
      if (!body && /^(diff |index |--- |\+\+\+ )/.test(l)) { out.push(['@', l]); continue; }
      const op = l.charAt(0); out.push(op === '+' || op === '-' || op === ' ' ? [op, l.slice(1)] : [' ', l]);
    }
    return out;
  }
  /** The change a call made, from its arguments (wire.ToolDetail): an edit's old and new text (each of its edits), a patch's own lines,
   *  a write's content; null when the arguments say nothing of it. */
  function changeOf(d) {
    let inp; try { inp = JSON.parse(d.input || '{}'); } catch (err) { return null; }
    /* empty text is no line at all (an empty write, an edit that removes its text); "\n" is one blank line */
    const lines = t => { const s = String(t == null ? '' : t); return s === '' ? [] : s.replace(/\n$/, '').split('\n'); };
    if (d.tool === 'edit') {
      const pairs = Array.isArray(inp.edits) && inp.edits.length ? inp.edits : [inp];
      const nl = t => /\n$/.test(String(t));
      const out = []; pairs.forEach((p, k) => {
        if (!p || p.old_string == null || p.new_string == null) return; if (k) out.push(['@', '…']);
        for (const r of lineDiff(lines(p.old_string), lines(p.new_string))) out.push(r);   // not a spread: an edit can have 100,000s of lines
        /* a change of the last line's ending alone draws no changed line: it is said */
        if (nl(p.old_string) !== nl(p.new_string)) out.push(['@', nl(p.new_string) ? 'a newline added at the end' : 'the newline at the end removed']);
      });
      const every = !!inp.replace_all || pairs.some(p => p && p.replace_all);
      return out.length ? { rows: out, note: every ? 'every place the old text was found' : '' } : null;
    }
    if (d.tool === 'apply_patch') { const t = inp.patch || inp.input; if (typeof t !== 'string') return null; return { rows: patchRows(lines(t)), note: '' }; }
    if (d.tool === 'write' && typeof inp.content === 'string') return { rows: inp.content === '' ? [['@', 'an empty file']] : lines(inp.content).map(l => ['+', l]), note: 'the whole file as written' };
    return null;
  }
  const DIFF_MAX = 600;
  /** The markup of a change under its row: its file (which opens whole in Changes) and its lines. */
  function changeHtml(file, ch) {
    const rows = ch.rows.slice(0, DIFF_MAX), more = ch.rows.length - rows.length, cls = { '+': 'add', '-': 'del', '@': 'hunk', ' ': '' };
    return '<div class="tdiff-h"><span class="mono">' + esc(file) + '</span>' + (ch.note ? '<span class="dim">' + esc(ch.note) + '</span>' : '') + '<span class="sp"></span><button class="lnk" type="button" data-tdiff-file="' + esc(file) + '">open the whole file</button></div>' +
      '<pre class="tdiff-p">' + rows.map(r => '<span class="dl ' + cls[r[0]] + '"><i aria-hidden="true">' + (r[0] === '@' ? ' ' : esc(r[0])) + '</i>' + esc(r[1]) + '\n</span>').join('') + (more > 0 ? '<span class="dl hunk"><i> </i>' + more + ' more lines: open the whole file\n</span>' : '') + '</pre>';
  }
  /** Show or hide the change of the edit row whose toggle btn was clicked, read once from the session's log. */
  function inlineDiff(btn, S) {
    const row = btn.closest('.msg.tool'); if (!row || !S) return;
    const next = row.nextElementSibling;
    if (next && next.classList.contains('tdiff')) { next.remove(); btn.setAttribute('aria-expanded', 'false'); return; }
    const box = document.createElement('div'); box.className = 'tdiff'; box.innerHTML = '<p class="stubnote">reading the change…</p>';
    row.parentNode.insertBefore(box, row.nextSibling); btn.setAttribute('aria-expanded', 'true');
    SL.api.get(SL.api.tab(S.id) + '/tools/' + SL.api.seg(row.dataset.ag) + '/' + SL.api.seg(row.dataset.tid), { timeout: 60000 }).then(r => {
      if (!box.isConnected) return;
      const ch = r.ok ? changeOf(r.data || {}) : null;
      /* the server shows at most 256 KB of a call's arguments and says when it cut them (inputCut): a larger write or patch cannot be read here */
      const cut = r.ok && !ch && !!(r.data && r.data.inputCut);
      box.innerHTML = ch ? changeHtml(row.dataset.file, ch) : '<p class="stubnote">' + esc(cut ? 'this change is too large to show here' : r.ok ? 'this call’s arguments do not say what it changed' : (r.message || 'the call could not be read')) + (r.ok ? ': <button class="lnk" type="button" data-tdiff-file="' + esc(row.dataset.file) + '">open the whole file</button>' : '') + '</p>';
    });
  }
  ui.inlineDiff = { lineDiff, changeOf };
  /** Opens the Tool call dialog of a clicked tool row (its ⤢, or the row itself when it opens no file); true when it did. */
  ui.toolDetailClick = function (ev, S) {
    const t = ev.target; if (!t || !t.closest) return false;
    const btn = t.closest('[data-tooldet]'), row = t.closest('.msg.tool[data-tid],.tdrow[data-tid]');
    if (!row || (!btn && (row.dataset.file || (window.getSelection && window.getSelection().toString()) || t.closest('a,button,img')))) return false;
    const b = $('.tb > b', row) || $('b', row); ui.toolDetail.open(S || SL.sessions.active, row.dataset.ag, row.dataset.tid, { name: b ? b.textContent : '' }); return true;
  };
  const hms = ms => { const d = new Date(ms); return String(d.getHours()).padStart(2, '0') + ':' + String(d.getMinutes()).padStart(2, '0') + ':' + String(d.getSeconds()).padStart(2, '0'); };
  /** The time of day of an entry or event: its real time when the server sent one (`at`, history), else the session's start plus t. */
  const todAt = (S, e) => e && e.at ? hms(e.at) : tod(S.meta.t0, e ? e.t : 0);
  U.todAt = todAt; ui.todAt = todAt;
  /** When an entry happened, in words for a hover: “3 minutes ago”. The entry's own time when it carries one (history), else the
   *  session's start (meta.startedAt, epoch milliseconds) plus its session time; '' when neither is known. */
  function agoAt(S, e) {
    if (!e) return '';
    const now = Date.now();
    let when = 0;
    if (e.at) when = e.at;
    else if (S && S.meta && S.meta.startedAt) when = S.meta.startedAt + (e.t || 0) * 1000;   // epoch ms; meta.t0 is a time of day
    if (!when) return '';
    const sec = Math.max(0, Math.round((now - when) / 1000));
    if (sec < 45) return 'just now';
    if (sec < 3600) return Math.max(1, Math.round(sec / 60)) + (Math.round(sec / 60) === 1 ? ' minute ago' : ' minutes ago');
    if (sec < 86400) { const h = Math.round(sec / 3600); return h + (h === 1 ? ' hour ago' : ' hours ago'); }
    if (sec < 604800) { const d = Math.round(sec / 86400); return d + (d === 1 ? ' day ago' : ' days ago'); }
    if (sec < 2592000) { const w = Math.round(sec / 604800); return w + (w === 1 ? ' week ago' : ' weeks ago'); }
    const mo = Math.round(sec / 2592000); return mo + (mo === 1 ? ' month ago' : ' months ago');
  }
  /** The hover title of a transcript row: when it happened, in words, and its time of day. */
  const hoverAt = (S, e) => { const a = agoAt(S, e), t = todAt(S, e); return a ? esc(a) + (t ? ' · ' + esc(t) : '') : (t ? esc(t) : ''); };
  U.agoAt = agoAt;
  const OPEN = { providers: 'Open Providers', models: 'Open Models' };
  /** An agent's words as the terminal draws them: Markdown (SL.media.md escapes every piece of text it is given), plain text when the
   *  renderer is not loaded. */
  const prose = t => SL.media && SL.media.md ? SL.media.md(t, {}) : esc(t);
  ui.prose = prose;

  /* ---------- tool icons ---------- */
  const ic = d => '<svg viewBox="0 0 16 16" width="14" height="14" aria-hidden="true" fill="none" stroke="currentColor" stroke-width="1.4" stroke-linecap="round" stroke-linejoin="round">' + d + '</svg>';
  const TOOL_IC = {
    bash: ic('<rect x="1.8" y="2.8" width="12.4" height="10.4" rx="2"/><path d="M4.6 6.4l2 1.6-2 1.6M8.4 10h3"/>'),
    read: ic('<path d="M4 1.8h5.2L12.4 5v9.2H4z"/><path d="M9 1.8V5h3.4"/>'),
    edit: ic('<path d="M10.8 2.6l2.6 2.6-7.6 7.6H3.2v-2.6z"/>'),
    search: ic('<circle cx="7" cy="7" r="4.2"/><path d="M10.2 10.2l3.6 3.6"/>'),
    web: ic('<circle cx="8" cy="8" r="6"/><path d="M2 8h12M8 2c2 2 2 10 0 12M8 2c-2 2-2 10 0 12"/>'),
    agent: ic('<circle cx="5.2" cy="5" r="2.2"/><path d="M1.8 13c.4-2.4 1.8-3.6 3.4-3.6s3 1.2 3.4 3.6"/><path d="M10.6 4.2h3.6M10.6 7.2h3.6M11.6 10.2h2.6"/>'),
    plan: ic('<path d="M5.6 3.6h8M5.6 8h8M5.6 12.4h8"/><path d="M2.2 3.6l.8.8 1.4-1.6M2.2 8l.8.8 1.4-1.6M2.2 12.4l.8.8 1.4-1.6"/>'),
    note: ic('<path d="M3 2.4h10v11.2H3z"/><path d="M5.4 5.6h5.2M5.4 8h5.2M5.4 10.4h3"/>'),
    plug: ic('<path d="M6 1.8v3M10 1.8v3M4.2 4.8h7.6v2.4a3.8 3.8 0 0 1-7.6 0zM8 11v3.2"/>'),
    other: ic('<circle cx="8" cy="8" r="2.2"/><path d="M8 1.8v2M8 12.2v2M1.8 8h2M12.2 8h2M3.6 3.6L5 5M11 11l1.4 1.4M3.6 12.4L5 11M11 5l1.4-1.4"/>'),
  };
  /** The icon of a tool by its display name (wire.Tool.Name). */
  function toolIcon(n) {
    n = String(n || '');
    if (/^bash$/i.test(n)) return TOOL_IC.bash; if (/^read$/i.test(n)) return TOOL_IC.read; if (/^(write|edit)$/i.test(n)) return TOOL_IC.edit;
    if (/^(glob|grep|ls)$/i.test(n)) return TOOL_IC.search; if (/^web/i.test(n)) return TOOL_IC.web; if (n === 'Agent') return TOOL_IC.agent;
    if (n === 'Plan') return TOOL_IC.plan; if (/^(notes|recall|skill)$/i.test(n)) return TOOL_IC.note; if (n.indexOf('.') > 0) return TOOL_IC.plug;
    return TOOL_IC.other;
  }
  ui.toolIcon = toolIcon;

  /* ---------- rows ---------- */
  /** The picture under a tool row that read or wrote an image of the project (as the file is now), in a session that has a workspace.
   *  A call that returned its pictures (e.images) shows those instead: what the agent saw, whatever the file holds later. */
  function thumb(e, S) {
    if (e.images && e.images.length) return '';
    const M = SL.media, f = e.file || (/^read$/i.test(String(e.name)) && typeof e.arg === 'string' ? e.arg : ''), k = f && M ? M.kind(f) : '';
    if ((k !== 'image' && k !== 'svg') || !S || S.id == null || S.id === '' || S.placeholder || S.recorded || S.follow || S.readOnly || !SL.api) return '';
    return M.thumbHtml(M.rawUrl(S.id, f, 'live', String(nm(e.t))), f);
  }
  /** Whether a tool row can open the whole call (ui.toolDetail): it has the call's id and its tab is a live session the server reads. */
  const detailable = (e, S) => !!(e && e.tid && e.ag && S && S.id != null && S.id !== '' && !S.placeholder && !S.recorded && !S.follow && !S.replay && SL.api);
  /** The number of lines of a message of the person's that the conversation folds (a pasted log, a script): 0 for one short enough
   *  to show whole. */
  const longLines = t => { const n = String(t == null ? '' : t).split('\n').length; return n > 12 ? n : 0; };
  /** Markup with the typing caret at the end of its last block (before the closing tags it ends with), not on a line of its own. */
  /** The blocks of streaming Markdown: split at blank lines outside a fenced block, so each paragraph, list, table or visual is one. */
  function mdBlocks(s) {
    const out = []; let cur = [], fence = null;
    for (const line of s.split('\n')) {
      const f = /^\s{0,3}(`{3,}|~{3,})/.exec(line);
      if (f) { if (!fence) fence = f[1][0]; else if (f[1][0] === fence) fence = null; }
      if (!fence && !f && line.trim() === '' && cur.length) { out.push(cur.join('\n')); cur = []; continue; }
      cur.push(line);
    }
    if (cur.length || !out.length) out.push(cur.join('\n'));
    return out;
  }
  /** Draw streaming Markdown s into t a block at a time: a block that is finished and unchanged keeps its elements (a diagram, a
     chart, a table is not rebuilt, so nothing flashes); only the block being written, with the caret, is drawn again. */
  function liveMd(t, s) {
    const parts = mdBlocks(s), B = t._blocks || (t._blocks = []);
    if (!B.length) t.textContent = '';
    let i = 0; while (i < B.length && i < parts.length - 1 && !B[i].caret && B[i].src === parts[i]) i++;
    while (B.length > i) B.pop().el.remove();
    for (; i < parts.length; i++) {
      const last = i === parts.length - 1, el = document.createElement('div'), h = SL.media && SL.media.md ? SL.media.md(parts[i], { live: true }) : esc(parts[i]);
      el.className = 'md-b'; el.innerHTML = last ? withCaret(h) : h; t.appendChild(el); B.push({ src: parts[i], el, caret: last });
    }
  }
  const withCaret = h => { const c = '<span class="caret" aria-hidden="true">▍</span>', m = /(?:<\/[a-z0-9]+>\s*)+$/i.exec(h); return m ? h.slice(0, m.index) + c + h.slice(m.index) : h + c; };
  /** Words of a model's reasoning, as its folded row counts them. */
  const words = t => (String(t || '').match(/\S+/g) || []).length;
  /** The folded row of a model's reasoning: one faint line (Thinking… while it streams, Thought after, with its word count) that opens
   *  on demand to the reasoning itself; it is often noise, so it is never open by itself. */
  const thinkHtml = (e, at) => '<details class="msg think"' + at + (e.done ? '' : ' data-live') + '><summary><span class="tk-l">' + (e.done ? 'Thought' : 'Thinking…') + '</span><span class="tk-n">' + words(e.text) + ' words</span></summary><div class="tk-b">' + esc(e.text) + '</div></details>';
  /** The line under an agent's finished message: its Copy button, which copies the message as it was written (its Markdown). */
  const copyBar = text => '<div class="sft"><button type="button" class="lnk msgcopy" data-copymsg="' + esc(text) + '" title="Copy the message as it was written (Markdown)" aria-label="Copy the message">Copy</button></div>';
  /** The markup of one transcript entry (an entry of m.chan). Every string of the server is escaped. */
  function rowHtml(e, S, m) {
    const T = todAt(S, e), at = ' data-ag="' + esc(e.ag || '') + '"', hov = hoverAt(S, e);
    switch (e.k) {
      case 'you': return '<div class="msg you" data-ag="you" title="' + hov + '"><div class="ub' + (String(e.text).charAt(0) === '/' ? ' code' : '') + (longLines(e.text) ? ' clamp' : '') + '">' + chip(e.text, S) + '</div>' +
        (longLines(e.text) ? '<button type="button" class="lnk ufold" data-ufold aria-expanded="false">Show all ' + longLines(e.text) + ' lines</button>' : '') + '<div class="uft">' + (ui.rewind && ui.rewind.can(S, e) ? ui.rewind.html(e) : '') + '<time>' + T + '</time></div></div>';
      case 'say': return '<div class="msg say"' + at + (hov ? ' title="' + hov + '"' : '') + '><div class="mt md" ' + (e.stream ? 'data-full="' + esc(e.text) + '" data-t0="' + nm(e.t) + '" data-rate="' + nm(e.rate, 70) + '"' : '') + '>' + (e.stream ? '' : prose(e.text)) + '</div>' +
        (e.stream ? '' : copyBar(e.text)) + '</div>';
      case 'sys': if (e.origin) return '<div class="msg origin"><span aria-hidden="true">' + esc(e.glyph) + '</span><span>' + esc(e.text) + '</span></div>';
        /* the row that counts the notices the rate limit held back (wire.Sys.More) opens to list them */
        if (e.more) return '<div class="msg sys smore"><span class="sg" aria-hidden="true">' + esc(e.glyph || '◇') + '</span><details' + (e.mOpen ? ' open' : '') + '><summary>' + esc(e.text) + '</summary><ul>' + e.more.map(l => '<li><span class="sg" aria-hidden="true">' + esc((l && l.glyph) || '◇') + '</span><span>' + (l && l.ag && String(l.text).indexOf(l.ag) < 0 ? '<b>' + esc(l.ag) + '</b> ' : '') + esc(l && l.text) + '</span></li>').join('') + '</ul></details></div>';
        return '<div class="msg sys"' + (e.ag ? at : '') + (hov ? ' title="' + hov + '"' : '') + '><span class="sg" aria-hidden="true">' + esc(e.glyph || '◇') + '</span><span>' + esc(e.text) + (e.plan ? ' <span class="dim">' + nm(S.plan.length) + ' steps: see the goal plan</span>' : '') + (own(OPEN, e.open) ? ' <button class="btn sm" type="button" data-open-page="' + esc(e.open) + '">' + esc(OPEN[e.open]) + '</button>' : '') + '</span></div>';
      case 'tool': {
        if (e.images && e.images.length && !e._imgRow) return '<div class="msg toolimg"' + at + '>' + rowHtml(Object.assign({}, e, { _imgRow: true }), S, m) + toolImgs(S, e) + '</div>';
        const dt = detailable(e, S), tida = dt ? ' data-tid="' + esc(e.tid) + '"' : '', db = dt ? '<button class="tdet-b" type="button" data-tooldet title="the whole command and its whole output" aria-label="Show the whole call and its output"><svg viewBox="0 0 16 16" width="13" height="13" aria-hidden="true"><path d="M9.5 2.5h4v4M13.5 2.5L9 7M6.5 13.5h-4v-4M2.5 13.5L7 9" fill="none" stroke="currentColor" stroke-width="1.4" stroke-linecap="round" stroke-linejoin="round"/></svg></button>' : '';
        if (e.refused) return '<div class="msg tool refused' + (dt ? ' detailable' : '') + '"' + at + tida + (hov ? ' title="' + hov + '"' : '') + '><span class="tg">' + toolIcon(e.name) + '</span><span class="tb"><b>' + esc(e.name) + '</b><span class="ta">' + esc(e.arg || '') + '</span><span class="rsn">refused: ' + esc(e.reason || '') + '</span></span>' + db + '</div>';
        const fl = e.file ? ' data-file="' + esc(e.file) + '"' : '';
        /* a call that has started and not finished: its name and argument with a running mark, no output and no ✓/✕ yet; the end updates this row in place */
        if (e.running) return '<div class="msg tool running"' + at + tida + (hov ? ' title="' + hov + '"' : '') + '><span class="tg">' + toolIcon(e.name) + '</span><span class="tb"><b>' + esc(e.name) + '</b><span class="ta">' + esc(e.arg || '') + '</span></span><span class="ts run" title="running" aria-label="running">◌</span></div>';
        /* an edit or a write of a live session: its change opens here, under the row (the row itself opens the whole file) */
        const dfb = e.file && dt && /^(edit|write)$/i.test(String(e.name)) ? '<button class="tdiff-b" type="button" data-tdiff aria-expanded="false" title="show this change here, under the row" aria-label="Show the diff of this change">diff <span aria-hidden="true">▾</span></button>' : '';
        const tt = [hov, e.file ? 'open ' + esc(e.file) + ' in Changes' : dt ? 'the whole command and its output' : ''].filter(Boolean).join(' · ');
        return '<div class="msg tool' + (e.file ? ' openable' : dt ? ' detailable' : '') + '"' + at + fl + tida + (tt ? ' title="' + tt + '"' : '') + '><span class="tg">' + toolIcon(e.name) + '</span><span class="tb"><b>' + esc(e.name) + '</b><span class="ta">' + esc(e.arg || '') + '</span>' + (nm(e.add) ? '<span class="ok num">+' + nm(e.add) + '</span>' + (nm(e.del) ? '<span class="err num">−' + nm(e.del) + '</span>' : '') : '') + (e.out ? '<span class="out">' + esc(e.out) + '</span>' : '') + thumb(e, S) + '</span>' + dfb + db + '<span class="ts ' + (e.ok === false ? 'err">✕' : 'ok">✓') + '</span></div>';
      }
      /* a quiet break (wire.Break.Quiet) is drawn with qbrk: the log shows it only with /verbose on */
      case 'break': { const qb = e.quiet ? ' qbrk' : '', lay = e.layer ? ', layer ' + esc(e.layer) : ''; return '<div class="msg break' + qb + '"' + at + ' title="' + esc(ui.breakTitle ? ui.breakTitle(e) : '') + (hov ? (ui.breakTitle ? ' · ' : '') + hov : '') + '"><span aria-hidden="true">⚠</span><b>cache break</b><span>' + esc(e.ag) + ' · ' + esc(e.kind) + lay + ' · read ' + nm(e.read) + ' of ' + fmtK(nm(e.expected)) + ' expected' + '<span class="qfull"> · extra ≈ ' + fmtUsd(e.missUsd > 0 ? e.missUsd : nm(e.expected) * 0.9 / 1e6, 4) + (e.missUsd > 0 ? '' : ' (est.)') + '</span></span><em>' + esc(e.why) + '</em></div>'; }
      case 'compact': { const note = calc.compactNote(e, false); return '<div class="msg compact"' + at + (hov ? ' title="' + hov + '"' : '') + '><span aria-hidden="true">◆</span><b>compacted</b><span class="num">' + fmtK(nm(e.from)) + ' → ' + fmtK(nm(e.to)) + '</span><span>' + (nm(e.pct) > 0 ? '+' : '−') + Math.abs(nm(e.pct)) + '%' + (e.ag && e.ag !== 'main' ? ' · ' + esc(e.ag) : '') + (e.step ? ' · step done: ' + esc(e.step) : '') + (note ? ' · ' + note : '') + (e.fallback ? ' · folded by the harness: the compactor’s patch could not be used' : '') + '</span>' + (e.summary ? '<p class="csum">' + esc(e.summary) + '</p>' : '') + '</div>'; }
      case 'stream': if (e.think) return thinkHtml(e, at + (hov ? ' title="' + hov + '"' : '')); return e.code ? '<div class="msg stream code"' + at + (hov ? ' title="' + hov + '"' : '') + (e.file ? ' data-file="' + esc(e.file) + '"' : '') + '><div class="who">' + TOOL_IC.edit + '<span>' + esc(e.file || 'writing') + '</span></div><pre class="st" data-full="' + esc(e.text) + '" data-t0="' + nm(e.t) + '" data-rate="' + nm(e.rate, 70) + '"></pre></div>'
        : '<div class="msg say"' + at + (hov ? ' title="' + hov + '"' : '') + '><div class="mt md" data-full="' + esc(e.text) + '" data-t0="' + nm(e.t) + '" data-rate="' + nm(e.rate, 70) + '"></div></div>';
      /* how long the turn ran, the tool calls every agent made while it ran (none is not said), what the session has spent: the terminal's
         line under a turn says the same */
      case 'final': { const c = e.spent || calc.totals(m), d = e.dur == null ? null : Math.round(nm(e.dur)), n = nm(e.steps, nm(m.steps)); return '<div class="msg final">' + (d == null ? '' : U.elapsed(d) + ' · ') + (n > 0 ? n + (n === 1 ? ' tool call · ' : ' tool calls · ') : '') + U.fmtSpend(c, 2) + U.planTag(c) + (SL.settings.cache === 'full' && c.prompt ? ' · cache hit ' + c.pct + '%' : '') + '</div>'; }
      case 'local': return '<div class="msg local"><div class="who">' + esc(e.title) + '</div>' + e.html + '</div>';
      /* a message of another session of the server to this one's agent (sessions op send), or its answer to one of this one's */
      case 'peer': return '<div class="msg peer" data-ag="peer"><div class="who">' + (e.reply ? 'Answer' : 'Message') + ' from <button class="peerlink" type="button" data-peer-tab="' + esc(e.peer) + '" title="switch to session ' + esc(e.name) + '">' + esc(e.name) + '</button>, another session · ' + T + '</div><span class="pt">' + esc(e.text) + '</span></div>';
      case 'steer': return e.quiet ? '' : '<div class="msg steer" data-ag="you"><div class="who">You, while it worked · ' + T + '</div><span>' + esc(e.text) + '</span></div>';
      case 'ask': return '<div class="msg askrow"' + at + '><span class="lg" aria-hidden="true">?</span><span><b>asks:</b> <span class="mono">' + esc(U.clip1(e.q.cmd, 200)) + '</span><span class="rsn">' + esc(U.clip1(e.q.why, 300)) + '</span></span></div>';
    }
    return '';
  }

  /** What the harness says about itself rather than about the work: the start-up lines (starting…, ready: model · mode · session) and
   *  the warnings of loading the configuration and the extensions (a skill whose name differs from its directory, a hook, a command,
   *  an agent definition, settings of the project that were ignored, a flag that has no effect). They go to the Notices line above the
   *  message box, collapsed, never into the conversation itself. */
  const NOTICE_RE = /^(skills?|hooks?|commands?|agents?|roles?|mcp|config|plugins?|settings|output[- ]styles?|rules|permissions|trust)\b[^:]{0,240}:|^ignored security-sensitive settings|^--[a-z][a-z-]* (has no effect|is ignored)/i;
  function isNotice(e) { return e.k === 'sys' && !e.ag && !e.open && !e.plan && !e.origin && typeof e.text === 'string' && (e.text === 'starting…' || /^ready: /.test(e.text) || NOTICE_RE.test(e.text)); }
  /** A row that is a step of the work rather than something said: a tool call, the code an agent writes and the harness's lines about
   *  the work (a child's end or merge, an answer, an interruption). Steps that follow one another between two messages are drawn as one
   *  group, so that what the person and the agent say stays easy to find; a harness line with a button (Open Providers) is said, not
   *  grouped, and so is the line that sets a goal's plan. */
  function isStep(e) { return (e.k === 'tool' && !(e.images && e.images.length)) || (e.k === 'stream' && e.code) || e.k === 'ask' || (e.k === 'sys' && !e.open && !e.plan && !e.origin); }
  /** What a group of steps says when it is closed: the tools by how often they were called ("Read 3 · Edit 2 · 1 update"). */
  function stepSum(g) {
    const parts = Object.keys(g.tools).sort((a, b) => g.tools[b] - g.tools[a] || (a < b ? -1 : 1)).slice(0, 4).map(n => esc(n) + (g.tools[n] > 1 ? ' ' + g.tools[n] : ''));
    const more = Object.keys(g.tools).length - 4; if (more > 0) parts.push('+' + more + ' more');
    const na = g.about.length;   /* a burst of child agents' starts, ends and merges: how many children, and the first three by name */
    if (g.other) parts.push(g.other + ' update' + (g.other === 1 ? '' : 's') + (na > 3 ? ' of ' + na + ' child agents' : '') + (na ? ': ' + g.about.slice(0, 3).map(esc).join(', ') + (na > 3 ? ' and ' + (na - 3) + ' more' : '') : ''));
    return parts.join(' · ');
  }
  function stepKind(g, e) {
    if (e.k === 'tool') { const n = String(e.name || 'tool'); g.tools[n] = (g.tools[n] || 0) + 1; if (e.refused) g.refused++; }
    else if (e.k === 'stream') g.tools.Write = (g.tools.Write || 0) + 1;
    else { g.other++; const who = e.ag && e.ag !== 'main' ? e.ag : ''; if (who && g.about.indexOf(who) < 0) g.about.push(who); }
  }
  const stepText = e => e.k === 'tool' ? e.name + ' ' + (e.arg || '') : e.k === 'stream' ? 'writing ' + (e.file || '') : String(e.text || (e.q && e.q.cmd) || '');

  /**
   * A log of one channel of the active session's view model, drawn into el. opts: {ch: the channel ('main' or a child's id), cap: the
   * most rows kept in the DOM, empty: the markup shown while the channel has nothing, want(e): whether an entry is drawn (the notices are
   * not), card(e, S, m): a child's card that the entry stands for (an element) or null, stick: whether the log keeps to its end,
   * scroller: the element that scrolls (el by default), onAdd(n): called with how many rows a sync added}. Returns {sync(S, m, force),
   * frame(vt), stick, newCount, toEdge()}.
   */
  function makeLog(el, opts) {
    const L = { el, into: el, ch: opts.ch || 'main', cap: opts.cap || ROW_CAP, first: opts.noScroll ? (opts.cap || ROW_CAP) : Math.min(opts.cap || ROW_CAP, FIRST), pos: 0, m: null, sid: null, mode: null, vb: null, rows: [], stream: [], think: [], stick: true, newCount: 0, foldEl: null, nfold: 0, programmatic: false, grp: null };
    const want = e => (opts.want ? opts.want(e) : true);
    const scroller = () => opts.scroller ? opts.scroller() : el;
    const atEdge = () => { const s = scroller(); return s.scrollHeight - s.scrollTop - s.clientHeight < 40; };
    L.toEdge = () => { if (opts.noScroll) return; const s = scroller(); L.programmatic = true; s.scrollTop = s.scrollHeight; requestAnimationFrame(() => { L.programmatic = false; }); };
    if (!opts.noScroll) {
      scroller().addEventListener('scroll', () => {
        if (!L.programmatic) { L.stick = atEdge(); if (L.stick) { L.newCount = 0; if (opts.onAdd) opts.onAdd(0); } }
        if (scroller().scrollTop < 400) L.earlier();   /* near the top: the rows before the first one drawn */
      });
      scroller().addEventListener('wheel', () => { L.programmatic = false; }, { passive: true });
    }
    /** The open group of steps that row e joins: the last one when nothing was said since, else a new one at the end. */
    function groupFor(e, S) {
      if (L.grp && L.grp.el.parentNode === L.into) return L.grp;
      const gel = mk('div', { class: 'agrp one' }), g = { el: gel, n: 0, tools: {}, other: 0, about: [], refused: 0, first: e, last: e, head: null, body: null };
      gel.innerHTML = '<button type="button" class="agrp-h" data-agrp aria-expanded="false"></button><div class="agrp-b"></div>';
      g.head = $('.agrp-h', gel); g.body = $('.agrp-b', gel); gel._g = g; L.into.appendChild(gel); L.grp = g; paintGroup(g, S);
      return g;
    }
    /** Whether group g shows its steps: what the person chose for it, else open with /verbose on and closed otherwise. */
    const groupOpen = (g, S) => (typeof g.first.gOpen === 'boolean' ? g.first.gOpen : !!(S && S.ui && S.ui.verbose === true));
    function paintGroup(g, S) {
      const open = g.n < 2 || groupOpen(g, S);
      g.el.classList.toggle('one', g.n < 2); g.el.classList.toggle('open', open); g.head.setAttribute('aria-expanded', String(open));
      const steps = g.n + (g.n === 1 ? ' step' : ' steps');
      const h = '<span class="ag-c" aria-hidden="true">›</span><span class="ag-n">' + steps + '</span><span class="ag-s">' + stepSum(g) + '</span>' + (g.refused ? '<span class="ag-x">' + g.refused + ' refused</span>' : '') + '<time>' + (S ? todAt(S, g.first) : '') + '</time>';
      if (g.head._h !== h) { g.head._h = h; g.head.innerHTML = h; }
      g.head.title = (open ? 'Hide' : 'Show') + (g.n === 1 ? ' this step' : ' these ' + steps) + ' · last: ' + clip1(stepText(g.last), 160);
      g.head.setAttribute('aria-label', steps + ' of the work: ' + stepSum(g).replace(/<[^>]*>/g, '') + '. ' + (open ? 'Hide them' : 'Show them'));
    }
    L.toggleGroup = (gel, S) => { const g = gel && gel._g; if (g && g.n > 1) { g.first.gOpen = !groupOpen(g, S); paintGroup(g, S); } };
    function addRow(e, S, m) {
      const card = opts.card ? opts.card(e, S, m) : null;
      if (card === false) return null;   /* an entry a card stands for elsewhere (a spawn row whose card is already placed) */
      const node = card || frag(rowHtml(e, S, m)); if (!node) return null; const rec = { e, el: node, card: !!card, seen: e.rev || 0 };
      rec.hov = hoverAt(S, e);   /* the words the row's title carries when drawn: the hover refresh only replaces those, never a title drawn without them */
      if (!card && isStep(e)) { const g = groupFor(e, S); g.body.appendChild(node); g.n++; g.last = e; stepKind(g, e); rec.g = g; paintGroup(g, S); }
      else { L.into.appendChild(node); L.grp = null; }
      L.rows.push(rec);
      if (!card && e.k === 'stream' && e.think) { if (!e.done) L.think.push(rec); }
      else if (!card && (e.k === 'stream' || (e.k === 'say' && e.stream))) { const t = $('.st,.mt', node); if (t) { rec.t = t; L.stream.push(rec); } }
      if (!card && e.k === 'sys' && e.open) $$('[data-open-page]', node).forEach(b => b.addEventListener('click', () => ui.settingsPage(b.dataset.openPage)));
      if (!card && e.k === 'sys' && e.more) $$('details', node).forEach(d => d.addEventListener('toggle', () => { e.mOpen = d.open; }));   /* a rebuilt log keeps it open */
      if (!card && e.k === 'peer') $$('[data-peer-tab]', node).forEach(b => b.addEventListener('click', () => { if (Object.prototype.hasOwnProperty.call(SL.sessions.reg.byId, b.dataset.peerTab)) SL.sessions.activate(b.dataset.peerTab); }));
      return rec;
    }
    /** A tool entry the reducer updated in place (its running row finished): redraw the row it stands for, in the same place. A row
       that stands for a child's card is not redrawn — the card keeps its place and the agent-card update path refreshes it — the row
       only moves to the revision it now carries, so it is not redrawn again either. */
    function redrawTool(rec, S, m) {
      const e = rec.e, was = !!rec.wasRefused;
      rec.seen = e.rev || 0;
      if (e && e.k === 'tool' && rec.g && !!e.refused !== was) { rec.g.refused = Math.max(0, rec.g.refused + (e.refused ? 1 : -1)); paintGroup(rec.g, S); }
      rec.wasRefused = !!e.refused;
      if (rec.card) return;
      const fresh = frag(rowHtml(e, S, m)); if (!fresh) return;
      const old = rec.el, keep = L.stick;
      if (rec.g && rec.g.body.contains(old)) {
        rec.g.body.replaceChild(fresh, old);
      } else old.replaceWith(fresh);
      const dv = old.nextElementSibling; if (dv && dv.classList.contains('tdiff')) dv.remove();
      rec.el = fresh;
      rec.hov = hoverAt(S, e);   /* the redrawn row's title carries fresh words: the hover refresh compares against them */
      if (keep) L.toEdge();
    }
    function foldOld() {
      if (!L.stick) return;   /* a person reading earlier rows keeps them; the log is trimmed once it follows its end again */
      let over = L.rows.length - L.cap; if (over <= 0) return;
      while (over < L.rows.length && L.rows[over].g && L.rows[over].g === L.rows[over - 1].g) over++;   /* a group goes whole */
      const gone = L.rows.splice(0, over); gone.forEach(r => { const dv = r.el.nextElementSibling; if (dv && dv.classList.contains('tdiff')) dv.remove(); r.el.remove(); if (r.g && !r.g.body.firstChild) { r.g.el.remove(); if (L.grp === r.g) L.grp = null; } }); L.stream = L.stream.filter(r => L.rows.includes(r)); L.think = L.think.filter(r => L.rows.includes(r)); L.nfold += over;
      mark();
    }
    /** The line above the first row drawn: how many rows come before it, which scrolling up (or the line itself) draws while the
       model holds them; those the model let go are in Replay of the recorded session. */
    function mark() {
      const list = (L.m && L.m.chan[L.ch]) || [], first = L.rows.length ? list.indexOf(L.rows[0].e) : -1;
      const held = first > 0 ? list.slice(0, first).filter(want).length : 0, gone = (L.m && L.m.folded[L.ch]) || 0;
      L.nfold = held + gone;
      if (!L.nfold) { if (L.foldEl) { L.foldEl.remove(); L.foldEl = null; } return; }
      if (!L.foldEl) L.foldEl = mk('div', { class: 'msg foldmark' });
      if (L.foldEl !== el.firstChild) el.insertBefore(L.foldEl, el.firstChild);
      const h = held && !opts.noScroll ? '<button type="button" class="btn sm" data-earlier>Show ' + Math.min(held, MORE) + ' earlier of ' + held + '</button>' + (gone ? ' <span>' + gone + ' before them are in Replay</span>' : '')
        : esc(L.nfold + ' earlier rows are not drawn here' + (gone ? '; Replay of the recorded session has them' : ''));
      if (L.foldEl._h !== h) { L.foldEl._h = h; L.foldEl.innerHTML = h; }
    }
    /** The group of the first step drawn starts with it: a group is never split between two draws. i is an index of list. */
    function groupStart(list, i) {
      for (let n = 0; i > 0 && n < 400 && isStep(list[i]); n++) {
        let j = i - 1; while (j > 0 && !want(list[j])) j--;   /* rows the log leaves out (the notices) do not end a group */
        if (!want(list[j]) || !isStep(list[j])) break;
        i = j;
      }
      return i;
    }
    /** Draw the MORE rows before the first one drawn, above it, where the person reads: the scroll position holds what was on screen. */
    L.earlier = function () {
      if (L.busy || opts.noScroll || !L.m || !L.S || !L.rows.length) return;
      const list = L.m.chan[L.ch] || [], first = list.indexOf(L.rows[0].e); if (first <= 0) return;
      let start = first; for (let n = 0; start > 0 && n < MORE;) { start--; if (want(list[start])) n++; }
      start = groupStart(list, start);
      L.busy = true;
      const s = scroller(), below = s.scrollHeight - s.scrollTop, box = document.createElement('div'), keepGrp = L.grp, rows = L.rows;
      L.into = box; L.grp = null; L.rows = [];
      for (let i = start; i < first; i++) if (want(list[i])) addRow(list[i], L.S, L.m);
      const fresh = L.rows; L.rows = fresh.concat(rows); L.into = el; L.grp = keepGrp;
      const anchor = L.foldEl && L.foldEl.parentNode === el ? L.foldEl.nextSibling : el.firstChild;
      while (box.firstChild) el.insertBefore(box.firstChild, anchor);
      mark();
      L.programmatic = true; s.scrollTop = s.scrollHeight - below; L.busy = false; requestAnimationFrame(() => { L.programmatic = false; });
    };
    el.addEventListener('click', ev => { const b = ev.target && ev.target.closest && ev.target.closest('[data-earlier]'); if (b && el.contains(b)) { ev.preventDefault(); L.earlier(); } });
    /** Bring the log in line with the model: append new entries; rebuild after a session, model or cache-detail change. */
    L.sync = function (S, m, force) {
      L.S = S;
      const list = m.chan[L.ch] || [], mode = SL.settings.cache;
      if (force || L.m !== m || L.sid !== S.id || L.mode !== mode || list.length < L.pos || L.vb !== S.ui.verbose) {
        L.vb = S.ui.verbose; el.innerHTML = ''; L.rows = []; L.stream = []; L.think = []; L.grp = null; L.foldEl = null; L.nfold = 0; L.pos = 0; L.m = m; L.sid = S.id; L.mode = mode; L.newCount = 0;
        if (opts.reset) opts.reset();
        el.classList.toggle('verbose', S.ui.verbose === true);
        let start = list.length; for (let n = 0, i = list.length - 1; i >= 0 && n < L.first; i--) { start = i; if (want(list[i])) n++; }
        start = groupStart(list, start); L.pos = start;
        while (L.pos < list.length) { const e = list[L.pos++]; if (want(e)) addRow(e, S, m); }
        mark();
        if (!L.rows.length && opts.empty) el.appendChild(frag(opts.empty(S)));
        L.stick = true; L.toEdge(); if (opts.onAdd) opts.onAdd(0); return;
      }
      let added = 0;
      while (L.pos < list.length) { const e = list[L.pos++]; if (!want(e)) continue; if (!L.rows.length) { const em = $('.msg.empty', el); if (em) em.remove(); } if (addRow(e, S, m)) added++; }
      /* a tool row the reducer updated in place (its running row finished) is redrawn where it stands: this log draws each entry's
         revision once, so a second log holding the entry (a child's card and its pane) draws it too */
      for (const rec of L.rows) { const e = rec.e; if (e && (e.rev || 0) !== (rec.seen || 0)) redrawTool(rec, S, m); }
      if (added) { foldOld(); if (L.stick) L.toEdge(); else { L.newCount += added; if (opts.onAdd) opts.onAdd(added); } }
    };
    /** The relative words of a row's hover title are worked out when the row is drawn and never change with them: when the pointer
       reaches a row whose title carries them, the title is recalculated from the entry it was drawn from (the real time when it carries
       one, else the session's clock), so a row left open an hour later says "an hour ago", not "just now". Only the words the title
       was drawn with are replaced, so a title drawn without them (an unknown time) is left alone. */
    el.addEventListener('mouseover', ev => {
      const S = L.S; if (!L.m || !S || !S.meta) return;
      const row = ev.target && ev.target.closest && ev.target.closest('.msg'); if (!row) return;
      const rec = L.rows.find(r => !r.card && (r.el === row || (r.el && r.el.contains && r.el.contains(row)))); if (!rec || !rec.e || !rec.hov) return;
      const hov = hoverAt(S, rec.e); if (!hov || rec.hov === hov) return;
      const cur = row.getAttribute('title') || '', from = hov.split(' · ')[0], to = rec.hov.split(' · ')[0];
      if (!to || cur.indexOf(to) < 0) return;
      row.setAttribute('title', cur.replace(to, from)); rec.hov = hov;
    });
    /** Streaming text: each growing row shows what has been typed by view time vt. */
    L.frame = function (vt) {
      /* reasoning that streams: its count grows on its folded line, and its text when it is open; it ends as Thought */
      for (let i = L.think.length - 1; i >= 0; i--) {
        const r = L.think[i], d = r.el, txt = r.e.text;
        if (r.n !== txt.length) { r.n = txt.length; const n = $('.tk-n', d); if (n) n.textContent = words(txt) + ' words'; }
        /* the open text follows its own count: what came while the row was closed shows as soon as it opens. Like the log, the box
           keeps to its end while the person is at its end (and from the moment they open it), and stays where they scrolled it
           otherwise; the log keeps to its own end as the open box grows */
        const opened = d.open && !r.wasOpen; r.wasOpen = d.open;
        if (d.open && (r.bn !== txt.length || r.e.done || opened)) {
          r.bn = txt.length; const b = $('.tk-b', d);
          if (b) { const end = opened || b.scrollHeight - b.scrollTop - b.clientHeight < 24; if (b.textContent !== txt) b.textContent = txt; if (end) b.scrollTop = b.scrollHeight; }
          if (L.stick) L.toEdge();
        }
        if (r.e.done) { const l = $('.tk-l', d); if (l) l.textContent = 'Thought'; d.removeAttribute('data-live'); const b = $('.tk-b', d); if (b && b.textContent !== txt) b.textContent = txt; L.think.splice(i, 1); }
      }
      for (let i = L.stream.length - 1; i >= 0; i--) {
        const r = L.stream[i], t = r.t; if (!t || t.dataset.full == null) continue;
        const growing = !!(r.e.mid && !r.e.done), full = r.e.mid ? r.e.text : t.dataset.full, [s, typedAll] = ui.typed(full, +t.dataset.t0, +t.dataset.rate, vt, r.e.ta, r.e.la), done = typedAll && !growing;
        const shown = s + (done ? '' : '▍');
        if (t._t !== shown && !done && t.classList.contains('md')) {
          /* prose is drawn as Markdown while it streams, so its headings, lists and code do not jump into shape at the end: again at a
             line's end and at most every 120 ms between (each draw reads the whole text), the caret after it */
          const line = s.endsWith('\n') && s.length !== t._mdLen;
          if (line || t._mdAt == null || vt - t._mdAt >= 0.12) { t._mdAt = vt; t._mdLen = s.length; t._t = shown; liveMd(t, s); if (L.stick) L.toEdge(); }
        } else if (t._t !== shown) { t._t = shown; t.textContent = shown; if (L.stick) L.toEdge(); }
        if (done) {
          if (t.classList.contains('md')) {
            t.innerHTML = prose(full); t._t = null; t._blocks = null;
            /* a finished message gets its Copy button, as one drawn whole has it */
            const row = t.parentNode; if (row && row.classList.contains('say') && !row.querySelector('[data-copymsg]')) row.insertAdjacentHTML('beforeend', copyBar(full));
            if (L.stick) L.toEdge();
          }
          L.stream.splice(i, 1);
        }
      }
    };
    return L;
  }

  /** The first screen of a session with nothing said yet. */
  const emptyHtml = S => '<div class="msg empty"><h2>' + (S && S.placeholder ? 'No session yet' : 'What should we build?') + '</h2><p>' + (S && S.placeholder ? 'Start a session with <b>New session</b> in the sidebar.' : 'Describe a task and press Enter to start.</p><p class="shortcuts"><span><kbd>/</kbd> Commands</span><span><kbd>@</kbd> Files</span><span><kbd>/goal</kbd> Set a goal</span>') + '</p></div>';

  function mount(sc) {
    const talk = $('#talk'), pill = $('#newPill');
    /* the conversation: the main agent's channel, without the notices; a child's start (or the main agent's spawn row) is the child's card */
    const placed = new Set();
    /* a line about a deeper child (its start, end or merge) is left out: its card, inside its parent's card, says it */
    const deeper = e => { if (e.k !== 'sys' || !e.ag || e.ag === 'main') return false; const S = SL.sessions.active, A = S && S.m && S.m.ag[e.ag]; return !!A && A.parent !== 'main'; };
    const TR = makeLog(talk, { ch: 'main', cap: ROW_CAP, want: e => !isNotice(e) && !deeper(e), empty: emptyHtml, reset: () => placed.clear(),
      card: (e, S, m) => {
        const id = e.k === 'sys' && e.start ? e.ag : e.k === 'tool' && e.spawn && e.ag === 'main' && SL.agents ? SL.agents.childNamed(m, 'main', e.spawn) : '';
        if (!id || !m.ag[id] || m.ag[id].parent !== 'main' || !SL.agents) return null;
        if (placed.has(id)) return false;
        placed.add(id); return SL.agents.card(S, id);
      },
      onAdd: () => pillUpdate() });
    function pillUpdate() { const n = TR.newCount; pill.hidden = !(n > 0 && !TR.stick); pill.textContent = n + ' new ↓'; }
    sc.listen(pill, 'click', () => { TR.stick = true; TR.newCount = 0; pillUpdate(); TR.toEdge(); });
    function sync(force) {
      const S = SL.sessions.active; if (!S || !S.m) return; const m = S.m;
      chHead(S, m); syncNotices(S, m, force); TR.sync(S, m, force);
      if (SL.agents && SL.agents.update(S, m) && TR.stick) TR.toEdge();
    }
    /* ---------- the Notices line: the harness's own start-up lines and warnings, one collapsed line above the message box ---------- */
    const nBar = $('#noticeBar'), NT = { pos: 0, m: null, sid: null, list: [], sig: '' };
    function syncNotices(S, m, force) {
      if (!nBar) return; const list = m.chan.main || [];
      if (force || NT.m !== m || NT.sid !== S.id || list.length < NT.pos) { NT.m = m; NT.sid = S.id; NT.pos = 0; NT.list = []; NT.sig = ''; }   /* a rebuilt list (a seek, a folded channel) can hold as many lines as before and still differ */
      while (NT.pos < list.length) { const e = list[NT.pos++]; if (isNotice(e) && !NT.list.some(x => x.text === e.text && x.glyph === e.glyph)) NT.list.push(e); }   /* each start of a resumed or rewound session says its lines again: each one once */
      const open = !!S.ui.noticesOpen, warn = NT.list.filter(e => e.glyph === '⚠').length, sig = S.id + '|' + NT.list.length + '|' + open; if (NT.sig === sig) return; NT.sig = sig;
      /* only a warning earns the line: start-up lines alone (the model and mode the top bar shows) would take room above the message box for nothing to do */
      nBar.hidden = !warn; if (!warn) { nBar.innerHTML = ''; return; }
      const sum = warn + ' warning' + (warn === 1 ? '' : 's') + ' from loading the configuration';
      nBar.classList.toggle('warn', !!warn);
      nBar.innerHTML = '<button type="button" class="nb-tog" data-ntog aria-expanded="' + open + '" aria-controls="noticeList" title="' + (open ? 'Hide' : 'Show') + ' what Sleipnir said while it started this session"><span class="nb-g" aria-hidden="true">' + (warn ? '⚠' : 'ⓘ') + '</span><span class="nb-t">Notices</span><span class="nb-s">' + esc(sum) + '</span><span class="nb-c" aria-hidden="true">' + (open ? '▾' : '▸') + '</span></button>' +
        (open ? '<ul class="nb-list" id="noticeList">' + NT.list.map(e => '<li class="' + (e.glyph === '⚠' ? 'warm' : '') + '"><span class="lg" aria-hidden="true">' + esc(e.glyph || '◇') + '</span><span>' + esc(e.text) + '</span></li>').join('') + '</ul>' : '');
    }
    if (nBar) sc.listen(nBar, 'click', e => { if (!e.target.closest('[data-ntog]')) return; const S = SL.sessions.active; if (!S) return; S.ui.noticesOpen = !S.ui.noticesOpen; NT.sig = ''; syncNotices(S, S.m, false); });
    /** what runs now: a line while a turn runs or a child agent works, with Stop all and Interrupt (what the main agent does is the status line's) */
    const hd = $('#chHead');
    function chHead(S, m) {
      const live = !S.readOnly && !S.replay, run = live && turnBusy(S), n = live ? calc.active(m) : 0; hd.hidden = !run && !n;
      const what = run ? 'Working' + (n ? ' · ' + n + (n === 1 ? ' child agent' : ' child agents') + ' at work' : '') : n + (n === 1 ? ' child agent is' : ' child agents are') + ' at work';
      const O = ui.outage, d = live && O ? O.of(S, m) : null;
      if (d) {   /* the provider does not answer: said here, where the person looks, with the ways out; only its clock changes by itself */
        hd.hidden = false; const kids = O.children(m), sig = 'down|' + S.id + '|' + d.since + '|' + d.why + '|' + kids;
        if (hd._h !== sig) { hd._h = sig; hd.innerHTML = O.html(S, d, kids, S.vt); }
        const cl = $('[data-ouclock]', hd), t = O.clock(d, S.vt); if (cl && cl.textContent !== t) cl.textContent = t;
        return;
      }
      const h = run || n ? '<span class="spin" aria-hidden="true"></span><span class="mst">' + what + '</span>' +
        (n ? '<button class="btn sm" type="button" data-ch="stopall" title="stop every agent, the main agent included: nothing starts until you write again">Stop all</button>' : '') +
        (run ? '<button class="btn sm" type="button" data-ch="turn" title="interrupt the turn and pause the goal">Interrupt <kbd>esc</kbd></button>' : '') : '';
      if (hd._h !== h) { hd._h = h; hd.innerHTML = h; }
    }
    sc.listen(hd, 'click', e => { const b = e.target.closest('[data-ch]'); if (!b) return; const S = SL.sessions.active;
      if (b.dataset.ch === 'stopall') { ui.confirm({ title: 'Stop all', text: 'Stop <b>' + esc(S.name) + '</b>? ' + SL.stopAsk(S), ok: 'Stop all', danger: true, run: () => { const r2 = SL.act.stopAll(); if (r2 && r2.ok === false) ui.toast(r2.why || 'nothing was running', 'warm'); } }); return; }
      if (b.dataset.ch === 'model') { ui.outage.switchModel(S); return; }
      const r = SL.act.interrupt('turn'); ui.toast(r.ok ? SL.interruptText(S) : (r.why || 'nothing to interrupt'), r.ok ? 'warm' : ''); });
    /** Copies an agent's message as it was written (its Markdown, read from the transcript entry the row was drawn from), else as it reads. */
    function copyMessage(b) {
      const row = b.closest('.msg'), mt = row && row.querySelector('.mt'), raw = b.dataset.copymsg;
      if (SL.media && SL.media.copied) SL.media.copied(b, U.copy(raw || (mt ? mt.textContent : ''))); else U.copy(raw || (mt ? mt.textContent : ''));
    }
    /** A click in a log: a group opens or closes, a tool row opens its whole call or its file. */
    function logClick(L, e) {
      if (ui.toolDetailClick(e)) return true;
      if (ui.rewind && ui.rewind.click(e, SL.sessions.active)) return true;
      const gh = e.target.closest('[data-agrp]'); if (gh) { L.toggleGroup(gh.parentNode, SL.sessions.active); return true; }
      const c = e.target.closest('[data-cli]'); if (c) { ui.runCli([c.dataset.cli], null, true); return true; }
      const df = e.target.closest('[data-tdiff]'); if (df) { inlineDiff(df, SL.sessions.active); return true; }
      const cm = e.target.closest('[data-copymsg]'); if (cm) { copyMessage(cm); return true; }
      const uf = e.target.closest('[data-ufold]'); if (uf) { const ub = uf.parentNode.querySelector('.ub'), open = ub.classList.toggle('open'); uf.setAttribute('aria-expanded', String(open)); uf.textContent = open ? 'Show less' : 'Show all ' + longLines(ub.textContent) + ' lines'; return true; }
      const wf = e.target.closest('[data-tdiff-file]'); if (wf && ui.ws) { ui.ws.open(wf.dataset.tdiffFile, 'changes'); return true; }
      const r = e.target.closest('.msg.tool[data-file],.msg.stream.code[data-file]'); if (r && !window.getSelection().toString() && ui.ws) { ui.ws.open(r.dataset.file, 'changes'); return true; }
      return false;
    }
    sc.listen(talk, 'click', e => { if (e.target.closest('.acard')) return; logClick(TR, e); });
    if (SL.agents) SL.agents.mount(sc);

    /* ---------- per-frame: streaming text ---------- */
    sc.frame((dt, vt, S) => { if (!S || !S.m) return; TR.frame(vt); if (S.m.ag.main && S.m.ag.main.down) chHead(S, S.m); if (SL.agents) SL.agents.frame(vt, S); });


    /* ---------- plan box ---------- */
    const planBox = $('#planBox'), GL = { done: '✓', claimed: '◐', verify: '▸', act: '✎', edit: '✎', ask: '?', queued: '◌', pending: '◌' };
    const SHORT = { done: 'done', claimed: 'not met yet', verify: 'verify', act: 'running', edit: 'editing', ask: 'asks you', queued: 'queued', pending: 'pending' };
    function renderPlan(S, m) {
      if (!S.meta.goalText && !(m.goal.objective && m.goal.state !== 'cleared') && !m.plan.length) { planBox.hidden = true; return; } planBox.hidden = false;
      const open = S.ui.planOpen, P = calc.plan(m), n = m.plan.filter(s => s === 'done').length, hrs = SL.u.fmtHours;
      /* one bar, each step a share of it as large as its estimate: done (green), claimed (marked done, its milestone ruled unmet), in hand, open, and a share for each milestone no step names */
      const segs = m.plan.map((s, i) => '<i class="' + (s === 'done' ? (P.unmet[i] ? 'claimed' : 'done') : ['verify', 'edit', 'act', 'ask'].includes(s) ? 'act' : '') + '" style="flex-grow:' + P.w[i].toFixed(3) + '"></i>').join('') + P.missing.map(() => '<i class="miss" style="flex-grow:' + (P.total > 0 && P.w.length ? (P.w.reduce((a, b) => a + b, 0) / P.w.length).toFixed(3) : 1) + '"></i>').join('');
      const ms = m.goal.milestones || [], msTag = ms.length ? '<span class="num dim" style="font-size:11px" title="milestones the judge found met">· ' + ms.filter(x => x.met).length + '/' + ms.length + ' milestones</span>' : '';
      const ptitle = n + ' of ' + m.plan.length + ' steps marked done' + (P.hours ? '; weighed by the estimates, ' + hrs(P.done) + ' of ' + hrs(P.total) + ' is done' : '; no step has an estimate, so each weighs the same') + (P.claimed ? '; ' + (P.hours ? hrs(P.claimed) + ' of steps' : 'steps') + ' marked done wait on a milestone the judge found unmet' : '') + (P.missing.length ? '; no step yet for ' + P.missing.join(', ') : '');
      const pnum = '<span class="num dim ppct" style="font-size:11px" title="' + esc(ptitle) + '">' + P.pct + '%' + (P.hours && P.done < P.total ? ' · ' + hrs(P.total - P.done) + ' left' : '') + '</span>';
      const verdict = m.verdict && !m.goal.loop ? '<div class="verdict ' + (m.goal.state === 'met' ? 'met' : '') + '"><b>judge</b>' + esc(m.verdict.replace(/`/g, '')) + '</div>' : '';
      const tag = i => { const t = [m.planMs[i], (m.planEff[i] || 0) > 0 ? hrs(m.planEff[i]) : ''].filter(Boolean).join(' · '); return t ? ' <span class="ptag">' + esc(t) + '</span>' : ''; };
      const finished = m.plan.filter((st, i) => st === 'done' && !P.unmet[i]).length;
      const fold = finished > 5 && (finished < m.plan.length || P.missing.length > 0);
      const history = fold ? '<button type="button" class="btn sm" data-plan-history aria-expanded="' + !!S.ui.planHistory + '">' + (S.ui.planHistory ? 'Hide' : 'Show') + ' ' + finished + ' finished</button>' : '';
      const list = '<ul class="plist cp">' + S.plan.map((p, i) => {
        const st = m.plan[i] === 'done' && P.unmet[i] ? 'claimed' : m.plan[i];
        if (fold && !S.ui.planHistory && st === 'done') return '';
        return '<li class="' + st + '"><span class="pg">' + (GL[st] || GL[m.plan[i]]) + '</span><span class="pt">' + (i + 1) + '. ' + esc(p) + tag(i) + '</span><span class="pc">' + (SHORT[st] || st) + '</span></li>'; }).join('') +
        P.missing.map(id => '<li class="miss"><span class="pg">◌</span><span class="pt">' + esc(id) + ' <span class="dim">' + esc(((ms.find(x => x.id === id) || {}).text || '').slice(0, 120)) + '</span></span><span class="pc">no step yet</span></li>').join('') + '</ul>';
      const clear = S.plan.length && !S.readOnly && !S.placeholder ? '<button class="btn sm" type="button" data-plan-clear title="empty the plan, finished steps included: /goal clear-plan">Clear the plan</button>' : '';
      const actions = history || clear ? '<div class="prow">' + history + clear + '</div>' : '';
      const html = '<button type="button" id="planTgl" aria-expanded="' + open + '"><span class="ptitle">Plan</span>' + pnum + msTag + '<span class="pprog">' + segs + '</span><span class="dim" aria-hidden="true">' + (open ? '▾' : '▸') + '</span></button>' + (open ? '<div>' + list + verdict + actions + '</div>' : '');
      if (planBox._h !== html) { planBox._h = html; planBox.innerHTML = html; }
    }
    sc.listen(planBox, 'click', e => {
      /* the person's clear: the agent keeps finished steps against its own rewrites (the plan tool), so only this drops them */
      if (e.target.closest('[data-plan-clear]')) { ui.confirm({ title: 'Clear the plan', text: 'Empty the plan, finished steps included? The goal stays; the agent writes a new plan when it next plans.', ok: 'Clear it', danger: true, run: () => { const r = SL.act.clearPlan(); if (r && r.ok === false) ui.toast(r.why || 'that cannot be done now', 'warm'); } }); return; }
      if (e.target.closest('[data-plan-history]')) {
        const S = SL.sessions.active;
        S.ui.planHistory = !S.ui.planHistory;
        renderPlan(S, S.m);
        $('[data-plan-history]', planBox).focus({ preventScroll: true });
        return;
      }
      if (e.target.closest('#planTgl')) { const S = SL.sessions.active; S.ui.planOpen = !S.ui.planOpen; planBox._h = ''; renderPlan(S, S.m); } });


    /* ---------- composer ---------- */
    const inp = $('#input'), form = $('#composer'), SLASH = { open: false, items: [], idx: 0, mode: 'cmd' }, slashEl = $('#slash'), RS = { pasted: [], hi: -1, imgs: [], held: null };
    /* ---------- attached images: pasted, dropped or picked; each is stored by the session and travels in the message as a token ---------- */
    const strip = $('#imgStrip'), MAX_IMG = 20 * 1024 * 1024;
    /** The message as sent: the text, then the token of each attached picture ([[image:REF|name]]); the agent numbers them
     *  ("[image 1: name]") in the order they come. A picture whose upload failed is left out. */
    const withImages = (v, imgs) => { const toks = imgs.filter(it => it.token).map(it => it.token); return toks.length ? (v ? v + '\n' : '') + toks.join(' ') : v; };
    function paintStrip() {
      strip.hidden = !RS.imgs.length;
      strip.innerHTML = RS.imgs.map((it, i) => '<span class="ith' + (it.token ? '' : ' up') + (it.err ? ' err' : '') + '" title="' + esc(it.err || it.name) + '">' + (it.url ? '<img src="' + esc(it.url) + '" alt="">' : '') + '<span>' + (i + 1) + '</span><button type="button" data-irm="' + i + '" aria-label="Remove image ' + (i + 1) + ': ' + esc(it.name) + '">×</button></span>').join('');
    }
    /** Store one picture with the session; it shows in the strip above the message box until the message is sent. */
    function attachFile(f) {
      const S = SL.sessions.active; if (!S || S.readOnly || S.placeholder) { ui.toast('start a session first: images are stored with it', 'warm'); return; }
      if (!/^image\/(png|jpeg|gif|webp)$/.test(f.type)) { ui.toast('only PNG, JPEG, GIF and WebP images can be attached', 'warm'); return; }
      if (f.size > MAX_IMG) { ui.toast(f.name + ' is larger than 20 MB', 'warm'); return; }
      const name = (f.name && f.name !== 'image.png' ? f.name : 'pasted-' + (RS.imgs.length + 1) + '.' + f.type.split('/')[1]).replace(/[\]|\n]/g, ''), it = { name, url: '' };
      RS.imgs.push(it); paintStrip();
      const rd = new FileReader();
      rd.onload = () => {
        it.url = String(rd.result || ''); paintStrip();
        SL.api.post(SL.api.tab(S.id) + '/images', { name, data: it.url.replace(/^data:[^,]*,/, '') }, { timeout: 120000 }).then(r => {
          if (r && r.ok && r.data && r.data.token) it.token = r.data.token; else { it.err = (r && r.message) || 'the image could not be stored'; ui.toast(name + ': ' + it.err, 'warm'); }
          paintStrip();
        });
      };
      rd.onerror = () => { it.err = 'the image could not be read'; paintStrip(); };
      rd.readAsDataURL(f);
    }
    sc.listen($('#attachBtn'), 'click', () => $('#imgPick').click());
    sc.listen($('#imgPick'), 'change', e => { Array.from(e.target.files || []).forEach(attachFile); e.target.value = ''; inp.focus(); });
    sc.listen(strip, 'click', e => { const b = e.target.closest('[data-irm]'); if (!b) return; RS.imgs.splice(+b.dataset.irm, 1); paintStrip(); inp.focus(); });
    sc.listen(form, 'dragover', e => { if (e.dataTransfer && Array.from(e.dataTransfer.types || []).indexOf('Files') >= 0) { e.preventDefault(); form.classList.add('drop'); } });
    sc.listen(form, 'dragleave', () => form.classList.remove('drop'));
    sc.listen(form, 'drop', e => { form.classList.remove('drop'); const fs = e.dataTransfer && Array.from(e.dataTransfer.files || []).filter(f => /^image\//.test(f.type)); if (fs && fs.length) { e.preventDefault(); fs.forEach(attachFile); inp.focus(); } });
    /** Whether an attached picture is still being stored (a send is refused with a toast until it is). */
    const imagesPending = () => RS.imgs.some(it => !it.token && !it.err);
    const autosize = () => { inp.style.height = 'auto'; inp.style.height = Math.min(220, inp.scrollHeight) + 'px'; };
    /** Whether the caret is on the first visual line of the composer: the start, or a line that has not wrapped at the box's
     *  width (to the reader a wrapped line is a new one, so the caret on a lower wrapped line is not on the top one). The wrap
     *  width is measured from the box where the page can, and estimated from the text where it cannot (no layout). */
    function onTopVisualLine(el) {
      const at = el.selectionStart;
      if (at === 0) return true;
      const before = el.value.slice(0, at);
      if (before.indexOf('\n') >= 0) return false; // a break above: the caret is below the first line
      return !wrappedAt(el, before);
    }
    /** Whether a line with no break of its own is long enough to wrap at the composer's width: measured from the box where the
     *  page has layout, estimated (about 0.55em per character, the composer's font) where it does not. */
    function wrappedAt(el, line) {
      const cs = typeof getComputedStyle === 'function' ? getComputedStyle(el) : null;
      const width = cs && cs.width ? parseFloat(cs.width) : 0;
      const size = cs && cs.fontSize ? parseFloat(cs.fontSize) : 13;
      if (width > 0 && size > 0) {
        const cvs = typeof document !== 'undefined' && document.createElement ? document.createElement('canvas') : null;
        const ctx = cvs && cvs.getContext ? cvs.getContext('2d') : null;
        if (ctx) {
          ctx.font = (cs.fontWeight || '400') + ' ' + size + 'px ' + (cs.fontFamily || 'monospace');
          return ctx.measureText(line).width > width - 20;
        }
      }
      return line.length * size * 0.55 > 640; // no layout to measure: a generous first-line width
    }
    /** A queued line: its text and, once the server has it, Send now (a message only: it steers the running turn, or starts a turn
     *  at once when nothing runs), Edit (takes it out and puts it back in the composer) and × (takes it out). An action of the session
     *  (a goal change) has no buttons: it stays. */
    function queuedHtml(q) {
      const k = q.kind || 'message', can = q.id && !q.local && k !== 'action', t = clip1(q.text, 80);
      return '<div class="ql" data-qid="' + esc(q.id || '') + '"><span class="qt" title="' + esc(q.text) + '">' + esc(q.text) + '</span>' + (can ? '<span class="qb">' +
        (k === 'message' ? '<button type="button" data-qa="now" title="send it now: to the running turn as a steer the agent reads with its next step, or as a turn that starts at once when nothing runs" aria-label="Send now: ' + esc(t) + '">Send now</button>' : '') +
        '<button type="button" data-qa="edit" title="take it out of the queue and back into the message box" aria-label="Edit: ' + esc(t) + '">Edit</button>' +
        '<button type="button" data-qa="drop" class="qx" title="remove it from the queue" aria-label="Remove from the queue: ' + esc(t) + '">×</button></span>' : '') + '</div>';
    }
    const turnBusy = S => SL.calc.turnRunning(S.wm) || S.meta.running === true;
    /** Edit a queued line: it leaves the queue, and its whole text comes into the composer (ahead of what is typed there). */
    function editQueued(S, q) {
      const r = SL.act.dropQueued(q.id); if (!r || r.ok === false) { if (r && r.why) ui.toast(r.why, 'warm'); return; }
      r.done.then(res => { if (!res || !res.ok || !res.data) return;
        if (S !== SL.sessions.active) { const draft = S.ui.draft || ''; S.ui.draft = res.data.text + (draft.trim() ? '\n' + draft : ''); return; }
        const cur = inp.value.trim(); inp.value = res.data.text + (cur ? '\n' + inp.value : ''); S.ui.draft = inp.value; autosize(); inp.focus(); });
    }
    sc.listen($('#queuedLines'), 'click', e => {
      const b = e.target.closest('[data-qa]'), row = b && b.closest('.ql'), S = SL.sessions.active; if (!b || !row || !S) return;
      const q = S.ui.queued.find(x => x.id && x.id === row.dataset.qid); if (!q) return;
      if (b.dataset.qa === 'edit') { editQueued(S, q); return; }
      const r = b.dataset.qa === 'now' ? SL.act.sendQueuedNow(q.id) : SL.act.dropQueued(q.id); if (r && r.ok === false && r.why) ui.toast(r.why, 'warm');
    });
    /** The line with each [pasted text #N +L lines] chip replaced by the text it stands for: the agent, a command and the history get
     *  the text, the composer alone shows the chip (a chip whose paste is gone stays as it is). */
    const expandPasted = (v, pasted) => v.replace(/\[pasted text #(\d+) \+\d+ lines\]/g, (m0, n) => pasted[+n - 1] != null ? pasted[+n - 1] : m0);
    /** Ctrl+Enter while a turn runs: what the composer holds goes to the running turn as a steer (/steer), not into the queue. */
    function steerNow() {
      const S = SL.sessions.active, v = inp.value.trim(); if (!S || (!v && !RS.imgs.length)) return;
      if (!turnBusy(S) || S.readOnly) { submit(); return; }
      if (v.charAt(0) === '/') { ui.toast('a command cannot steer: Enter queues it', 'warm'); return; }
      if (imagesPending()) { ui.toast('an image is still being stored: send again in a moment', 'warm'); return; }
      const pasted = RS.pasted.slice(), full = expandPasted(withImages(v, RS.imgs), pasted), hv = expandPasted(v, pasted);
      const r = SL.act.steer('main', full); if (!r || r.ok === false) { if (r && r.why) ui.toast(r.why, 'warm'); return; }
      inp.value = ''; S.ui.draft = ''; keepDraft(S); autosize(); closeSlash(); RS.pasted = []; RS.imgs = []; paintStrip(); RS.hi = -1; if (S.hist[S.hist.length - 1] !== hv) S.hist.push(hv);
      r.done.then(res => { if (res && res.ok === false) restore(S, v, pasted); });
    }
    /* while a turn runs the hint says what Enter and Ctrl+Enter do: short in the bar, the whole sentence in its title */
    const HINT_IDLE = '/ commands', HINT_BUSY = 'Enter queues · Ctrl+Enter steers', HINT_BUSY_T = 'Enter queues for after this turn · Ctrl+Enter sends now (steer)';
    function composerUpdate(S) {
      const qh = S.ui.queued.map(queuedHtml).join(''), ql = $('#queuedLines'); if (ql._h !== qh) { ql._h = qh; ql.innerHTML = qh; }
      const hint = $('#cHint'), ht = !S.readOnly && turnBusy(S) ? HINT_BUSY : HINT_IDLE; if (hint && hint.textContent !== ht) { hint.textContent = ht; hint.title = ht === HINT_BUSY ? HINT_BUSY_T : ''; }
      paintDelivery(S);
      const ro = !!S.readOnly, t = S.placeholder ? 'start a session first: + New' : S.follow ? 'watching ' + S.sid + ' · read-only · the run belongs to another process' : S.recorded ? 'a recorded session is read-only: ↺ Resume continues it' : '';
      if (inp.disabled !== ro) { inp.disabled = ro; $('.send', form).disabled = ro; } if (inp.title !== t) inp.title = t;
    }
    function updateSlash() {
      const v = inp.value, pos = inp.selectionStart, at = /(^|\s)@([\w./-]*)$/.exec(v.slice(0, pos));
      if (at) { SLASH.mode = 'file'; const files = SL.palette.files(at[2]); SLASH.items = files.filter(f => f.includes(at[2])).slice(0, 8).map(f => ({ name: f })); SLASH.open = SLASH.items.length > 0; SLASH.idx = 0; renderSlash(); return; }
      if (v.charAt(0) === '/' && v.indexOf('\n') < 0 && v.indexOf(' ') < 0) { SLASH.mode = 'cmd'; SLASH.items = SL.palette.filter(v.slice(1), true).slice(0, 14); SLASH.open = true; SLASH.idx = Math.min(SLASH.idx, Math.max(0, SLASH.items.length - 1)); renderSlash(); return; }
      closeSlash();
    }
    function renderSlash() {
      slashEl.hidden = !SLASH.open; if (!SLASH.open) return;
      slashEl.innerHTML = SLASH.mode === 'file' ? '<ul class="cmds" role="presentation"><li class="grp">files · @ path completion</li>' + SLASH.items.map((c, i) => '<li><button class="cmd" type="button" role="option" aria-selected="' + (i === SLASH.idx) + '" data-i="' + i + '"><span class="cn">@' + esc(c.name) + '</span></button></li>').join('') + '</ul>' : SL.palette.listHtml(SLASH.items, SLASH.idx);
      const sel = slashEl.querySelector('[aria-selected="true"]'); if (sel) sel.scrollIntoView({ block: 'nearest' });
    }
    sc.listen(slashEl, 'mousedown', e => { const b = e.target.closest('.cmd'); if (b) { e.preventDefault(); pick(SLASH.items[+b.dataset.i], false); } });
    function closeSlash() { SLASH.open = false; slashEl.hidden = true; }
    function pick(c, run) {
      if (SLASH.mode === 'file') { const pos = inp.selectionStart, pre = inp.value.slice(0, pos).replace(/@[\w./-]*$/, '@' + c.name + ' '); inp.value = pre + inp.value.slice(pos); closeSlash(); inp.focus(); return; }
      /* the box and the session's draft change together: a draft left behind would come back when the page draws the session again */
      const S = SL.sessions.active, put = v => { inp.value = v; autosize(); if (S) { S.ui.draft = v; keepDraft(S); } };
      closeSlash(); if (run && !c.args) { put(''); SL.palette.run(c, ''); } else { put(c.name + ' '); inp.focus(); }
    }
    /** Put a line that was not sent back into the composer (when nothing new was typed there meanwhile), with its pasted text. */
    function restore(S, v, pasted, imgs) { if (S !== SL.sessions.active || inp.value.trim()) return false; inp.value = v; S.ui.draft = v; keepDraft(S); RS.pasted = pasted; if (imgs) { RS.imgs = imgs; paintStrip(); } autosize(); return true; }
    function submit() {
      const S = SL.sessions.active; let v = inp.value.trim(); if (!v && !RS.imgs.length) return;
      /* a replay never changes the session: the line stays in the composer */
      if (v.charAt(0) !== '/' && S.replay) { ui.toast('go live to talk: a replay never changes the session (the line is kept)', 'warm'); return; }
      if (v.charAt(0) !== '/' && imagesPending()) { ui.toast('an image is still being stored: send again in a moment', 'warm'); return; }
      const imgs = RS.imgs.slice(), vs = v.charAt(0) !== '/' ? withImages(v, imgs).trim() : v;
      const pasted = RS.pasted.slice(), hv = expandPasted(v, pasted); inp.value = ''; S.ui.draft = ''; keepDraft(S); autosize(); closeSlash(); RS.pasted = []; if (v.charAt(0) !== '/') { RS.imgs = []; paintStrip(); } RS.hi = -1; if (hv && S.hist[S.hist.length - 1] !== hv) S.hist.push(hv);
      /* a slash line that is an action of the session (/goal TEXT) comes back into the composer when it is refused, as a message does */
      if (v.charAt(0) === '/') { const r = SL.palette.runLine(hv); if (r && r.ok === false) restore(S, v, pasted, imgs); else if (r && r.done) r.done.then(res => { if (res && res.ok === false && res.code !== 'aborted' && !restore(S, v, pasted, imgs)) ui.toast('not sent: ' + clip1(v, 60) + ' (↑ brings it back)', 'warm'); }); return; }
      /* the agent and the transcript get the pasted text: the composer alone shows a chip in its place (a long message folds in the
         conversation instead, ufold) */
      const full = expandPasted(vs, pasted);
      const off = !!deliveryBlock(S), delivery = { autoFix: !off && !!$('#autoFixCI').checked, autoMerge: !off && !!$('#autoMergePR').checked };
      /* the switches are sticky: they keep their state across sends (checked means "apply it to the messages I send", until they are
         turned off), so a send carries them as they are and does not clear them. A send that names the switches changes the session's
         state only when the message runs (it may queue behind a turn), so the choice waits in S.ui.deliverySent, in send order, until a
         meta frame reports it applied (the meta handler below): a meta frame of an older state must not move the checkboxes under it. */
      const sentChoice = off ? null : Object.assign({}, delivery);
      if (sentChoice) { S.ui.delivery = delivery; (S.ui.deliverySent = S.ui.deliverySent || []).push(sentChoice); S.ui.deliveryDirty = false; }
      const unsend = () => { const q = S.ui.deliverySent || [], i = q.indexOf(sentChoice); if (i >= 0) q.splice(i, 1); };   /* a refused message applies nothing */
      const r = SL.act.send(full, undefined, { text: full, delivery });
      /* until the server took it, the line is not gone: refused, it comes back into the composer */
      if (r && r.ok === false) { unsend(); restore(S, v, pasted, imgs); if (r.why) ui.toast(r.why, 'warm'); }
      else if (r && r.done) r.done.then(res => { if (res && res.ok === false && res.code !== 'aborted') { unsend(); restore(S, v, pasted, imgs); ui.toast('not sent: ' + clip1(v, 60) + ' (↑ brings it back)', 'warm'); } });
      composerUpdate(S);
    }
    ['autoFixCI','autoMergePR'].forEach(id => sc.listen($('#'+id), 'change', () => { const S = SL.sessions.active; if (S) { S.ui.delivery = { autoFix: !!$('#autoFixCI').checked, autoMerge: !!$('#autoMergePR').checked }; S.ui.deliveryDirty = true; } }));
    /* ---------- the GitHub switches: what they do, and why they are off when they cannot work ---------- */
    const DLV_ON = 'GitHub, for the messages you send from now on, until you turn it off: open a pull request, fix CI and reviews, merge when green.';
    const DLV_TIP = { autoFixCI: 'Sleipnir opens a pull request for the work of your messages, then fixes failing CI checks and review comments until they pass, until you turn it off (needs the gh command signed in to GitHub)', autoMergePR: 'Sleipnir merges that pull request on GitHub once its checks and the repository\'s rules pass, until you turn it off (needs the gh command signed in to GitHub)' };
    /** Why the switches cannot be used now ('' when they can): the Delivery plugin is off, the session is read-only, or it does not
     *  publish to GitHub (its git mode is local or fork). Whether the gh
     *  command is signed in is not known to the page (no route or field reports it); a send whose GitHub step fails says so in the chat. */
    function deliveryBlock(S) {
      if (SL.plugins && !SL.plugins.on('delivery')) return 'plugin';
      if (S.readOnly) return 'ro';
      if (S.meta.git && S.meta.git !== 'github') return 'git';   // the session publishes nothing to GitHub (--git local or fork)
      const dp = SL.plugins && SL.plugins.find && SL.plugins.find('delivery'); if (dp && dp.unavailable) return 'gh';   // the server found no gh command
      return '';
    }
    const DLV = { sig: '' };
    function paintDelivery(S) {
      const why = deliveryBlock(S), sig = S.id + '|' + why + '|' + (S.meta.git || ''); if (DLV.sig === sig) return; DLV.sig = sig;
      const fx = $('#autoFixCI'), mg = $('#autoMergePR'), line = $('#deliveryWhy'), box = $('#deliveryCtl'); if (!fx || !mg || !line) return;
      fx.disabled = mg.disabled = !!why; if (box) box.classList.toggle('off', !!why);
      if (why) { fx.checked = mg.checked = false; if (S.ui.delivery && (S.ui.delivery.autoFix || S.ui.delivery.autoMerge)) S.ui.delivery = {}; }
      const reason = why === 'plugin' ? 'Off: the Delivery plugin is turned off. ' : why === 'ro' ? 'Off: a read-only session starts no GitHub work. ' : why === 'git' ? 'Off: GitHub access is ' + U.gitName(S.meta.git) + '; these need Full (Settings › Permissions & trust › GitHub access). ' : why === 'gh' ? 'Off: GitHub delivery needs the gh command, which is not installed. ' : '';
      [['autoFixLab', 'autoFixCI'], ['autoMergeLab', 'autoMergePR']].forEach(([l, id]) => { const el = $('#' + l); if (el) el.title = reason + DLV_TIP[id]; });
      line.innerHTML = why === 'plugin' ? 'Off: turn on the Delivery plugin to let Sleipnir open, fix and merge pull requests (needs gh signed in to GitHub). <button type="button" class="linkbtn" data-dlv="plugins">Open Plugins</button>'
        : why === 'ro' ? 'Off: a read-only session starts no GitHub work.'
        : why === 'git' ? '<button type="button" class="linkbtn" data-dlv="git" title="This session’s GitHub access is ' + U.gitName(S.meta.git) + '; Auto-fix CI and Auto-merge need Full. Opens Settings › Permissions &amp; trust.">Needs full GitHub access</button>'
        : why === 'gh' ? 'Off: GitHub delivery needs the <span class="mono">gh</span> command, which is not installed on the machine running Sleipnir. Install it and run <span class="mono">gh auth login</span>.' : esc(DLV_ON);
    }
    sc.listen(form, 'click', e => { if (e.target.closest('[data-dlv="plugins"]')) { e.preventDefault(); SL.views.show('plugins'); } else if (e.target.closest('[data-dlv="git"]')) { e.preventDefault(); ui.settingsPage('git'); } });
    sc.on('plugins-changed', () => { DLV.sig = ''; const S = SL.sessions.active; if (S) paintDelivery(S); });
    sc.listen(inp, 'input', () => { autosize(); SL.time.noteKey(); updateSlash(); const S = SL.sessions.active; if (S) { S.ui.draft = inp.value; keepDraft(S); } });
    sc.listen(inp, 'keydown', e => {
      SL.time.noteKey();
      if (SLASH.open) {
        if (e.key === 'ArrowDown') { e.preventDefault(); SLASH.idx = Math.min(SLASH.items.length - 1, SLASH.idx + 1); renderSlash(); return; }
        if (e.key === 'ArrowUp') { e.preventDefault(); SLASH.idx = Math.max(0, SLASH.idx - 1); renderSlash(); return; }
        if (e.key === 'Tab' || (e.key === 'Enter' && !e.shiftKey)) { if (SLASH.items.length) { e.preventDefault(); pick(SLASH.items[SLASH.idx], e.key === 'Enter'); return; } }
        if (e.key === 'Escape') { e.preventDefault(); e.stopPropagation(); closeSlash(); return; }
      }
      if (e.key === 'Tab' && e.shiftKey) { e.preventDefault(); SL.act.cycleMode(); return; }
      if (e.key === 'Enter' && (e.ctrlKey || e.metaKey) && !e.shiftKey && !e.altKey) { e.preventDefault(); steerNow(); return; }
      if (e.key === 'Enter' && !e.shiftKey && !e.altKey) { const v = inp.value; if (v.endsWith('\\')) { e.preventDefault(); inp.value = v.slice(0, -1) + '\n'; autosize(); return; } e.preventDefault(); submit(); return; }
      if (e.key === 'Enter' && e.altKey) { e.preventDefault(); inp.setRangeText('\n', inp.selectionStart, inp.selectionEnd, 'end'); autosize(); return; }
      if (e.key === 'j' && e.ctrlKey) { e.preventDefault(); inp.setRangeText('\n', inp.selectionStart, inp.selectionEnd, 'end'); autosize(); return; }
      if (e.key === 'r' && e.ctrlKey) { e.preventDefault(); ui.sheets.history(); return; }
      if (e.key === 'ArrowUp' && !e.shiftKey && !inp.value && SL.sessions.active) {
        /* as in the terminal: Up on an empty composer takes the last queued line back to edit it, before the history */
        const S = SL.sessions.active, q = S.ui.queued.slice().reverse().find(x => x.id && !x.local && (x.kind || 'message') !== 'action');
        if (q && !S.readOnly) { e.preventDefault(); editQueued(S, q); return; }
      }
      if ((e.key === 'ArrowUp' || e.key === 'ArrowDown') && !e.shiftKey) {
        const S = SL.sessions.active, h = S.hist;
        if (e.key === 'ArrowUp' && h.length) {
          /* as in the terminal, but from the first visual line: a line that wraps at the box's width counts as its width's
             worth of lines, because to the reader a wrapped line is a new one. What is being written is kept: Down brings it
             back, and Up from it recalls the history without losing it. */
          if (onTopVisualLine(inp)) {
            e.preventDefault();
            if (inp.value && RS.hi < 0) { RS.held = inp.value; } // the words being written are kept, not lost
            RS.hi = Math.min(h.length - 1, RS.hi + 1);
            inp.value = h[h.length - 1 - RS.hi];
            inp.setSelectionRange(inp.value.length, inp.value.length);
            autosize();
          }
        } else if (e.key === 'ArrowDown' && RS.hi >= 0) {
          /* back down through the recalled history, then the words being written when recall ends */
          e.preventDefault();
          RS.hi--;
          inp.value = RS.hi < 0 ? (RS.held != null ? RS.held : '') : h[h.length - 1 - RS.hi];
          if (RS.hi < 0) { RS.held = null; }
          inp.setSelectionRange(inp.value.length, inp.value.length);
          autosize();
        }
      }
    });
    sc.listen(inp, 'paste', e => {
      const items = Array.from((e.clipboardData && e.clipboardData.items) || []).filter(x => x.kind === 'file' && /^image\//.test(x.type));
      if (items.length) { e.preventDefault(); items.forEach(x => { const f = x.getAsFile(); if (f) attachFile(f); }); return; }
      const t = (e.clipboardData || window.clipboardData || { getData() { return ''; } }).getData('text'), n = t.split('\n').length; if (n >= 5) { e.preventDefault(); RS.pasted.push(t); inp.setRangeText('[pasted text #' + RS.pasted.length + ' +' + n + ' lines]', inp.selectionStart, inp.selectionEnd, 'end'); autosize(); } });
    sc.listen(form, 'submit', e => { e.preventDefault(); submit(); });
    ui.setDraft = v => { inp.value = v; autosize(); inp.focus(); };
    ui.composeFocus = () => inp.focus();

    /* ---------- wiring ---------- */
    /** What is typed in a session's message box outlives a reload and a restart of the server: this browser keeps it by session until it
     *  is sent (a convenience: the page works without storage). The first time a session is shown, an empty box takes what was kept. */
    const DRAFT = 'sleipnir.web.draft.';
    function keepDraft(S) {
      if (!S.sid || S.readOnly) return; const u = S.ui;
      if (!u.draftRead) { u.draftRead = true; if (!u.draft) { try { u.draft = localStorage.getItem(DRAFT + S.sid) || ''; } catch (e) { /* no storage */ } } u.draftKept = u.draft; return; }
      if (u.draft === u.draftKept) return; u.draftKept = u.draft;
      try { if (u.draft) localStorage.setItem(DRAFT + S.sid, u.draft); else localStorage.removeItem(DRAFT + S.sid); } catch (e) { /* no storage */ }
    }
    sc.update((S, m) => { if (!S || !m) return; sync(false); renderPlan(S, m); composerUpdate(S); keepDraft(S); if (inp.value !== S.ui.draft && document.activeElement !== inp) { inp.value = S.ui.draft || ''; autosize(); } ui.approvals.render(S, S.wm); });
    /* the server's standing delivery state (/delivery, a send, a goal) arrives with the meta: the switches follow it, so a choice
       survives a refused command and a reload, and a message never carries a state the session does not hold. A local choice not yet
       applied holds the switches: the choices sent with queued messages (S.ui.deliverySent, applied in send order, so only the oldest
       can be the one a frame reports) and a newer one toggled but not sent yet (S.ui.deliveryDirty). A frame that matches the oldest
       sent choice acknowledges that one alone; the unsent one lifts once the server reports it with no sent choice waiting. From then
       on the switches follow the server again. */
    const sameDelivery = (a, b) => !!(a && a.autoFix) === !!(b && b.autoFix) && !!(a && a.autoMerge) === !!(b && b.autoMerge);
    sc.on('meta', S => {
      if (!S || S.meta.autoFix == null || deliveryBlock(S)) return;
      const q = S.ui.deliverySent || [];
      if (q.length) { if (!sameDelivery(q[0], S.meta)) return; q.shift(); if (q.length) return; }
      if (S.ui.deliveryDirty) { if (!sameDelivery(S.ui.delivery, S.meta)) return; S.ui.deliveryDirty = false; }
      const cur = SL.sessions && SL.sessions.active; if (!cur || cur.id !== S.id) return;
      S.ui.delivery = { autoFix: !!S.meta.autoFix, autoMerge: !!S.meta.autoMerge }; const fx = $('#autoFixCI'), mg = $('#autoMergePR'); if (fx) fx.checked = !!S.meta.autoFix; if (mg) mg.checked = !!S.meta.autoMerge;
    });
    /* what is pasted and attached belongs to the session it was pasted in: kept with it while another is shown, never sent to another */
    RS.owner = SL.sessions.active;
    const switchComposer = S => {
      if (RS.owner === S) return;
      if (RS.owner) RS.owner.ui.composer = { pasted: RS.pasted, imgs: RS.imgs };
      const c = (S && S.ui.composer) || {}; RS.pasted = c.pasted || []; RS.imgs = c.imgs || []; RS.hi = -1; RS.owner = S; paintStrip();
    };
    sc.on('activated', () => { const S = SL.sessions.active, d = S && S.ui.delivery || {}; switchComposer(S); $('#autoFixCI').checked = !!d.autoFix; $('#autoMergePR').checked = !!d.autoMerge; TR.m = null; sync(true); });
    sc.on('rebuilt', () => { TR.m = null; });
    sc.on('cache-detail', () => { TR.m = null; sync(true); });
    sc.on('files-ready', () => { if (SLASH.mode === 'file' && document.activeElement === inp) updateSlash(); });
    ui.chat = { sync, TR, logClick };
  }
  SL.chat = { mount, rowHtml, makeLog, isNotice, isStep, ROW_CAP, emptyHtml };
})(SL);
