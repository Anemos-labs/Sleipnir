/* 85-ui-approvals.js: SL.ui.approvals, the approval question and the cross-session inbox.
 *
 * The question box names the agent, the operation and its scope, shows the command and why it asks, and offers the three real choices.
 * Security rule (product requirement): a key answers only on the question's own focused card, and only after the keyboard has been
 * QUIET for ~0.8 s since the question was shown or since the last key elsewhere; the meter fills meanwhile. Text typed ahead goes to the
 * prompt and never answers. A tap or a click is deliberate and answers at once. The same rule governs the inbox, which can answer a
 * question of a background session. Several questions are asked one at a time. The server keeps its own floor (350 ms, `409 too_soon`):
 * an answer it refuses for that is sent again once the floor has passed. The header says what the question is
 * about (a command, an edit, a fetch, project files or a tool server). A question that can offer it gets the TUI's fourth answer,
 * builds and tests for the session (on screen 3, on the wire choice 4; No is 4 and Esc). An edit, a write or a patch shows the change
 * it asks to make.
 * What a question shows is shown whole and stays in reach: the command, the change and the reason each scroll on their own with every
 * character wrapped, and a long one says how many lines and bytes it has and offers its end in one press (a dangerous last line is never
 * below the fold unannounced). Answer 2 names the exact rules it remembers. A key answers only a question that is on screen: while a
 * page covers the conversation, a key press brings the conversation back instead of answering. The command, the rule, the path, the scope
 * and the reason are drawn left to right in the order they are written (CSS bidi override: a right-to-left word cannot trade places
 * with its neighbour), and every character that is not ASCII is marked with its code point (a look-alike letter is noticed).
 * A replay never blocks an answer: it says so over the question, with Go live, and an answer takes the view live first. Needs you (the sidebar) says on every
 * page how many questions wait and how long the oldest has, and goto() brings that question forward; a browser notification (off by
 * default) comes once per question that waits too long while the page is out of sight. */
(function (SL) {
  'use strict';
  const U = SL.u, { $, $$, esc, clip1 } = U, calc = SL.calc, ui = SL.ui = SL.ui || {};
  const DONE_MS = 8000;                                      // how long the card of an answered question stays in the slot
  const QUIET = 0.8, shown = Object.create(null);          // wall ms at which a question's answer UI was last seen to appear

  /* ---------- long text: bounded, wrapped, counted, its end one press away ---------- */
  const LONG_LINES = 4, LONG_BYTES = 280;
  /** The UTF-8 length of s in bytes. */
  function bytesOf(s) { s = String(s == null ? '' : s); let n = 0; for (let i = 0; i < s.length; i++) { const c = s.charCodeAt(i); if (c < 0x80) n++; else if (c < 0x800) n += 2; else if (c >= 0xd800 && c < 0xdc00 && i + 1 < s.length) { n += 4; i++; } else n += 3; } return n; }
  const sizeTxt = b => b < 1024 ? b + ' byte' + (b === 1 ? '' : 's') : b < 1048576 ? (b / 1024).toFixed(1) + ' KB' : (b / 1048576).toFixed(1) + ' MB';
  /** "N lines, M bytes" of a text. */
  const lenTxt = s => { s = String(s == null ? '' : s); const n = s.split('\n').length; return n + ' line' + (n === 1 ? '' : 's') + ', ' + sizeTxt(bytesOf(s)); };
  /** The line above a long block (more than LONG_LINES lines or LONG_BYTES bytes, or always with force): how long it is, and a button
   *  that scrolls the block that follows to its end (and back). Empty for a short text. */
  function lenLine(text, what, force) {
    const s = String(text == null ? '' : text), n = s.split('\n').length, b = bytesOf(s); if (!force && n <= LONG_LINES && b <= LONG_BYTES) return '';
    return '<div class="qlen"><span>' + (what ? esc(what) + ': ' : '') + lenTxt(s) + '</span><button class="btn sm" type="button" data-end aria-label="Show the end of ' + esc(what || 'the text') + '">Show the end ↓</button></div>';
  }
  /** Click handler for a container of long blocks: [data-end] scrolls the block after its line to the end, and from the end back to the start. */
  function endClick(e) {
    const b = e.target && e.target.closest ? e.target.closest('[data-end]') : null; if (!b) return; const ln = b.closest('.qlen'), blk = ln && ln.nextElementSibling; if (!blk) return;
    const atEnd = blk.scrollTop + blk.clientHeight >= blk.scrollHeight - 2; blk.scrollTop = atEnd ? 0 : blk.scrollHeight; b.textContent = atEnd ? 'Show the end ↓' : 'Show the start ↑';
  }
  /* ---------- characters that are not ASCII: marked, each with its code point, so a look-alike letter or an invisible one is noticed ---------- */
  const SCRIPT = [[0x80, 0xFF, 'Latin-1'], [0x100, 0x24F, 'Latin'], [0x250, 0x2FF, 'phonetic or modifier'], [0x300, 0x36F, 'combining mark'], [0x370, 0x3FF, 'Greek'], [0x400, 0x52F, 'Cyrillic'],
    [0x530, 0x58F, 'Armenian'], [0x590, 0x5FF, 'Hebrew'], [0x600, 0x6FF, 'Arabic'], [0x700, 0x8FF, 'right-to-left script'], [0x1AB0, 0x1AFF, 'combining mark'], [0x1D00, 0x1DBF, 'phonetic'],
    [0x1DC0, 0x1DFF, 'combining mark'], [0x1E00, 0x1EFF, 'Latin'], [0x1F00, 0x1FFF, 'Greek'], [0x2000, 0x206F, 'space, format or punctuation'], [0x2070, 0x209F, 'superscript or subscript'],
    [0x20D0, 0x20FF, 'combining mark'], [0x2100, 0x214F, 'letter-like symbol'], [0x2150, 0x218F, 'number form'], [0x2190, 0x2BFF, 'symbol'], [0x2C00, 0x2DFF, 'letter'], [0x2E00, 0x2E7F, 'punctuation'],
    [0x3000, 0x9FFF, 'CJK'], [0xA640, 0xA69F, 'Cyrillic'], [0xAB30, 0xAB6F, 'Latin'], [0xFB00, 0xFB4F, 'presentation form'], [0xFE00, 0xFE0F, 'variation selector (invisible)'], [0xFE20, 0xFE2F, 'combining mark'],
    [0xFE70, 0xFEFF, 'Arabic form or byte-order mark'], [0xFF00, 0xFFEF, 'fullwidth or halfwidth form'], [0x1D400, 0x1D7FF, 'mathematical letter'], [0xE0000, 0xE007F, 'tag (invisible)'], [0xE0100, 0xE01EF, 'variation selector (invisible)']];
  const NAMED = { 0xA0: 'no-break space', 0xAD: 'soft hyphen (invisible)', 0x115F: 'Hangul filler (invisible)', 0x1160: 'Hangul filler (invisible)', 0x180E: 'Mongolian vowel separator (invisible)', 0x200B: 'zero width space', 0x200C: 'zero width non-joiner', 0x200D: 'zero width joiner',
    0x200E: 'left-to-right mark', 0x200F: 'right-to-left mark', 0x2028: 'line separator', 0x2029: 'paragraph separator', 0x202A: 'left-to-right embedding', 0x202B: 'right-to-left embedding', 0x202C: 'pop directional formatting',
    0x202D: 'left-to-right override', 0x202E: 'right-to-left override', 0x2060: 'word joiner', 0x2066: 'left-to-right isolate', 0x2067: 'right-to-left isolate', 0x2068: 'first strong isolate', 0x2069: 'pop directional isolate',
    0x3164: 'Hangul filler (invisible)', 0xFEFF: 'zero width no-break space', 0xFFA0: 'halfwidth Hangul filler (invisible)' };
  /** What a code point is, in a few words: a name for the invisible and directional ones, else its script or block. */
  function cpWhat(cp) { if (cp < 0x20 || cp === 0x7F) return 'control character'; if (cp >= 0x80 && cp < 0xA0) return 'control character'; if (Object.prototype.hasOwnProperty.call(NAMED, cp)) return NAMED[cp]; for (const r of SCRIPT) if (cp >= r[0] && cp <= r[1]) return r[2]; return cp >= 0xD800 && cp <= 0xDFFF ? 'lone surrogate' : 'not ASCII'; }
  const cpHex = cp => 'U+' + cp.toString(16).toUpperCase().padStart(4, '0');
  /** A character that is marked: anything outside printable ASCII, except a newline and a tab. */
  const marked = cp => cp > 0x7E || (cp < 0x20 && cp !== 0x0A && cp !== 0x09);
  const MARK_RUNS = 4000;
  /** A directional formatting character: marked on its own, so its mark (an isolate, see 50-chat.css) holds its effect to nothing but itself. */
  const BIDI = cp => cp === 0x061C || cp === 0x200E || cp === 0x200F || (cp >= 0x202A && cp <= 0x202E) || (cp >= 0x2066 && cp <= 0x2069);
  /**
   * The markup of a text with every character outside printable ASCII marked: a run of them is one <mark class="nca"> whose title names
   * each code point ("U+0430 Cyrillic", at most 12, then …), and a directional formatting character is a mark of its own. The text itself is unchanged (the marks add no character, so it copies as
   * written) and everything is escaped. Returns {html, n (code points beyond ASCII), ctl (ASCII control characters other than a newline
   * or a tab, and DEL), cut (runs left unmarked past MARK_RUNS)}.
   */
  function markNonAscii(text) {
    const s = String(text == null ? '' : text); let html = '', plain = '', run = [], runs = 0, n = 0, ctl = 0, cut = 0;
    const flushPlain = () => { if (plain) { html += esc(plain); plain = ''; } };
    const flushRun = () => { if (!run.length) return; const str = run.map(cp => String.fromCodePoint(cp)).join('');
      if (runs >= MARK_RUNS) { cut++; html += esc(str); } else { runs++; const t = run.slice(0, 12).map(cp => cpHex(cp) + ' ' + cpWhat(cp)).join(', ') + (run.length > 12 ? ', … (' + run.length + ' in all)' : ''); html += '<mark class="nca" title="' + esc(t) + '">' + esc(str) + '</mark>'; }
      run = []; };
    for (const ch of s) { const cp = ch.codePointAt(0); if (marked(cp)) { flushPlain(); if (BIDI(cp)) flushRun(); run.push(cp); if (BIDI(cp)) flushRun(); if (cp > 0x7F) n++; else ctl++; } else { flushRun(); plain += ch; } }
    flushRun(); flushPlain(); return { html, n, ctl, cut };
  }
  const mark = t => markNonAscii(t).html;
  /** The note under a block whose text has marked characters (empty when it has none). */
  function markNote(m) { if (!m.n && !m.ctl) return ''; const p = []; if (m.n) p.push(m.n + ' non-ASCII character' + (m.n === 1 ? '' : 's')); if (m.ctl) p.push(m.ctl + ' control character' + (m.ctl === 1 ? '' : 's')); return '<div class="qnote">contains ' + p.join(' and ') + ' (marked' + (m.cut ? '; the first ' + MARK_RUNS + ' runs' : '') + ')</div>'; }
  ui.longText = { line: lenLine, click: endClick, bytes: bytesOf, len: lenTxt, size: sizeTxt, mark, markNonAscii, markNote };
  /** The rules a "don't ask again" remembers: the server joins several with ", " (outside parentheses); each is shown whole on its own line. */
  function ruleList(rule) {
    const s = String(rule == null ? '' : rule), out = []; if (!s) return out; let depth = 0, cur = '';
    for (let i = 0; i < s.length; i++) { const c = s[i]; if (c === '(') depth++; else if (c === ')' && depth > 0) depth--; if (depth === 0 && c === ',' && s[i + 1] === ' ') { out.push(cur); cur = ''; i++; continue; } cur += c; }
    out.push(cur); return out.filter(x => x.trim() !== '');
  }
  /** Under answer 2: the exact rule or rules it remembers, in small print. */
  function ruleHtml(q) { const rs = ruleList(q.rule); return rs.length ? '<div class="qrule"><span>2 remembers ' + (rs.length > 1 ? 'these ' + rs.length + ' rules' : 'this rule') + ':</span>' + rs.map(r => '<code>' + mark(r) + '</code>').join('') + '</div>' : ''; }

  const TESTS = 'Yes, and allow builds and tests (go, npm, cargo, pytest, make…) for this session';
  const remembers = q => q.kind === 'trust' || q.kind === 'mcp';
  /** Does the question take answer 2? Only where it remembers something (the server's approvals.OffersRemember): a project's tool server
   *  or its own files, or a question whose rule names the rules the permission engine adds. Without it the option is not shown, the key 2
   *  does nothing, and 3 and 4 keep their numbers. */
  const offersTwo = q => remembers(q) || !!q.rule;
  /** The words of a choice (the wire's number): 1 yes, 2 yes and remember, 3 no, 4 the tests preset. */
  const choiceText = (q, c) => ({ 1: 'Yes', 2: remembers(q) ? 'Yes, and remember until they change' : 'Yes, and don\'t ask again for ' + (q.what || 'this command') + ' this session', 3: 'No, and tell Sleipnir what to do instead', 4: TESTS })[c] || '';
  /** The key a choice has on screen: with the fourth answer, the tests preset is 3 and No is 4. */
  const keyOf = (q, c) => q.offersTests ? ({ 1: 1, 2: 2, 4: 3, 3: 4 })[c] : c;
  const choiceOfKey = (q, k) => q.offersTests ? ({ 1: 1, 2: 2, 3: 4, 4: 3 })[k] : k;
  /** What the agent wants, by the question's kind (the header of a question depends on it; writes, patches and web searches are named too). */
  function wants(q) {
    switch (q.kind) {
      case 'edit': return q.tool === 'write' ? 'wants to write a file' : q.tool === 'apply_patch' ? 'wants to apply a patch' : 'wants to edit a file';
      case 'web': return q.tool === 'web_search' ? 'wants to search the web' : 'wants to fetch a web page';
      case 'trust': return 'wants to use this project\'s files';
      case 'mcp': return 'wants to start a tool server';
      case 'read': return 'wants to read a file';
      case 'other': return q.tool === 'pentest-target' ? 'asks whether you may have this tested' : 'wants to use a tool';
      default: return 'wants to run a command';
    }
  }
  /**
   * The lines of a unified diff with their kinds: outside a hunk, a file header (`diff`, `index`, `--- `, `+++ `) or a note; a hunk's head
   * (`@@ -o,ol +n,nl @@`); inside a hunk, for as many lines as its head counts, a context, removed or added line with its line number
   * (a removed line whose text begins with "-- " is a removed line, never a header), and a "\ No newline" note.
   */
  function parseDiff(text) {
    const out = [], lines = String(text || '').split('\n'); let ro = 0, rn = 0, o = 0, n = 0;
    if (lines.length && lines[lines.length - 1] === '') lines.pop();
    for (const l of lines) {
      const c = l.charAt(0);
      if (ro > 0 || rn > 0) {
        if (c === '-' && ro > 0) { out.push({ k: 'del', s: l.slice(1), o: o++ }); ro--; continue; }
        if (c === '+' && rn > 0) { out.push({ k: 'add', s: l.slice(1), n: n++ }); rn--; continue; }
        if ((c === ' ' || l === '') && ro > 0 && rn > 0) { out.push({ k: 'ctx', s: l.slice(1), o: o++, n: n++ }); ro--; rn--; continue; }
        if (c !== '\\') { ro = 0; rn = 0; }   /* a hunk shorter than its head says: what follows is read afresh */
      }
      if (c === '\\') { out.push({ k: 'note', s: l }); continue; }
      const m = /^@@ -(\d+)(?:,(\d+))? \+(\d+)(?:,(\d+))? @@/.exec(l);
      if (m) { o = +m[1]; ro = m[2] == null ? 1 : +m[2]; n = +m[3]; rn = m[4] == null ? 1 : +m[4]; out.push({ k: 'hunk', s: l }); continue; }
      out.push({ k: 'head', s: l });
    }
    return out;
  }
  /** The unified text of a change as diff lines (the Workspace's diff body, without the attribution gutter). */
  function diffLines(text) {
    return parseDiff(text).map(x => x.k === 'add' ? '<div class="ln add"><i>' + x.n + '</i><s>+</s><span>' + esc(x.s) + '</span></div>' : x.k === 'del' ? '<div class="ln del"><i>' + x.o + '</i><s>−</s><span>' + esc(x.s) + '</span></div>'
      : x.k === 'ctx' ? '<div class="ln ctx"><i>' + x.n + '</i><s></s><span>' + esc(x.s) + '</span></div>' : '<div class="ln hunk"><i></i><s></s><span>' + esc(x.s) + '</span></div>').join('');
  }
  /** [added, removed] lines of a change: only lines inside a hunk count (a file header never does, a removed "-- " line always does). */
  const counts = text => { let a = 0, d = 0; parseDiff(text).forEach(x => { if (x.k === 'add') a++; else if (x.k === 'del') d++; }); return [a, d]; };
  /** The change a question asks to make: a head with `Open it whole`, its length when long, and the diff in a block of its own scroll
   *  (at most 30% of the window's height) whose long lines wrap. */
  function changeHtml(q) {
    if (!q.change) return ''; const [a, d] = counts(q.change);
    return '<div class="qscope"><b>change</b>the change it asks to make' + (q.path ? ' · <span class="mono qpath">' + mark(q.path) + '</span>' : '') + ' · <span class="ok">+' + a + '</span> <span class="err">−' + d + '</span> <button class="btn sm" type="button" data-whole="' + esc(q.id) + '">Open it whole</button></div>' + lenLine(q.change, 'the change') + '<div class="diff qdiff" style="max-height:min(30vh,240px);margin:0 0 6px">' + diffLines(q.change) + '</div>';
  }
  function openWhole(q) { ui.modal({ title: 'The change', kicker: String(q.agent) + (q.task ? ' · ' + q.task : ''), desc: (q.path || '') + ' · as the agent asks to make it', wide: true, color: 'var(--warm)', body: '<div class="diff">' + diffLines(q.change) + '</div>' }); }
  const roTitle = S => S && S.readOnly ? (S.follow ? 'watching ' + S.sid + ' · read-only · the run belongs to another process' : 'a recorded session is read-only') : '';
  /** The words of the meter once the keys answer: the keys this question takes. */
  const readyText = q => { const k = ['1'].concat(offersTwo(q) ? ['2'] : [], ['3'], q.offersTests ? ['4'] : []); return 'tap, or with the question focused press ' + k.slice(0, -1).join(', ') + ' or ' + k[k.length - 1] + ' (esc is ' + (q.offersTests ? 4 : 3) + ')'; };
  /** One answer button: its key, its words, and an accessible name that says both. */
  const optBtn = (choice, key, words, cls, dis, extra) => '<button class="qopt' + (cls ? ' ' + cls : '') + '" type="button" data-choice="' + choice + '" aria-label="' + esc(words + ' (key ' + key + (choice === 3 ? ' or Esc' : '') + ')') + '"' + dis + '><kbd aria-hidden="true">' + key + '</kbd><span>' + esc(words) + (extra ? ' <small>' + esc(extra) + '</small>' : '') + '</span></button>';
  const opts = (q, pre, S) => { const ro = roTitle(S), dis = ro ? ' disabled title="' + esc(ro) + '"' : '', four = !!q.offersTests, two = offersTwo(q);
    return '<div class="qopts" data-q="' + esc(q.id) + '" role="group" aria-label="Answer">' +
    optBtn(1, 1, 'Yes', '', dis) +
    (two ? optBtn(2, 2, choiceText(q, 2), '', dis) + ruleHtml(q) : '') +
    (four ? optBtn(4, 3, TESTS, '', dis) : '') +
    optBtn(3, four ? 4 : 3, 'No, and tell Sleipnir what to do instead', 'no', dis, '(esc)') + '</div>' +
    '<div class="qmeter" data-m="' + esc(q.id) + '" data-ready="' + esc(readyText(q)) + '"><span class="bar"><i></i></span><span class="qmt">' + WAIT_TEXT + '</span></div>'; };
  /** What the meter says while the keys wait: a tap or a click always answers. */
  const WAIT_TEXT = 'tap or click to answer; keys answer once you stop typing';

  /** Is the answer UI of question qid armed (keyboard quiet for QUIET s since it appeared)? Returns {armed, frac}. */
  function arm(qid) {
    const T = SL.time.T, t0 = Math.max(shown[qid] == null ? T.wall : shown[qid], T.quietSince), frac = Math.min(1, (T.wall - t0) / 1000 / QUIET);
    return { armed: frac >= 1, frac };
  }
  /** Is el laid out and visible (not under a page that covers the conversation, nor anything else that is display:none or hidden)? */
  function onScreen(el) { if (!el || !el.isConnected || !el.getClientRects().length) return false; const cs = getComputedStyle(el); return cs.visibility !== 'hidden' && cs.display !== 'none'; }
  /** Bring the conversation and its question on screen (a page that covers it goes back to the conversation). */
  function openRail(pane) { if (pane && SL.views && SL.views.current && SL.views.current.name !== 'chat') SL.views.show('chat'); }
  /** The question strip of the active session, when one is in the DOM. */
  const stripEl = () => $('#qSlot .qstrip');
  /** The scope as a question shows it. A child works in a copy of the project that the harness made: where that lies does not help to
   *  answer, and its path took five lines of the card; it is in the tooltip. */
  function scopeHtml(scope) {
    const m = /^([\s\S]*) \(in (\S+)'s worktree ([^()]+)\)$/.exec(String(scope));
    return m ? mark(m[1]) + ' <span title="' + esc(m[3]) + '">(' + esc(m[2]) + '’s own copy of the project)</span>' : mark(scope);
  }
  function paintMeters(scopeEl) {
    $$('.qmeter', scopeEl).forEach(mt => {
      const qid = mt.dataset.m; if (shown[qid] == null || !onScreen(mt)) shown[qid] = SL.time.T.wall; const a = arm(qid), S = SL.sessions.active, rep = S && S.replay;
      const ok = a.armed; mt.classList.toggle('ready', ok); $('.bar i', mt).style.width = (a.frac * 100) + '%';
      const t = rep ? 'replay: answering takes the view live' : ok ? (mt.dataset.ready || 'tap, or press 1, 2 or 3 (esc is 3)') : WAIT_TEXT; const el = $('.qmt', mt); if (el.textContent !== t) el.textContent = t;
      /* the strip of the active session says over the question that the view is a replay and that an answer takes it live */
      const st = mt.closest('.qstrip'), rb = st && $('.qreplay', st); if (rb && rb.hidden !== !rep) { rb.hidden = !rep; st.classList.toggle('replay', !!rep); }
    });
  }
  /** Answer. A key (byKey) answers only once the keyboard has been quiet (arm); a tap or a click always answers. choice 3 asks for the
   *  instruction first (in the strip or the inbox row). */
  function answer(S, q, choice, boxEl, byKey) {
    /* a key that cannot answer yet (the keyboard is not quiet) changes nothing, the replay included */
    if (byKey && !arm(q.id).armed) { ui.toast('keys answer once you have stopped typing for a moment; a tap or a click answers at once', 'warm'); return false; }
    if (S.readOnly) { ui.toast(roTitle(S), 'warm'); return false; }
    if (choice === 2 && !offersTwo(q)) return false;   /* nothing would be remembered: the question takes no answer 2 */
    /* a question is live even while the view replays the past: answering it takes the view back to the live edge first */
    if (S === SL.sessions.active && S.replay) { S.goLive(); S.touch(); ui.toast('back to live: the replay stopped so the answer reaches the run', 'ok'); }
    if (choice === 3 && boxEl) { tellInstead(S, q, boxEl); return true; }
    const r = SL.act.answerQuestion(q.id, choice, undefined, S.id); if (r && r.ok === false) { if (r.why) ui.toast(r.why, 'warm'); return false; } delete shown[q.id];
    ui.toast(choice === 3 ? 'told ' + q.agent + ' what to do instead' : 'answered ' + keyOf(q, choice) + ': ' + q.agent + (q.kind && q.kind !== 'command' ? ' goes ahead' : ' runs the command'), 'ok'); return true;
  }
  /** The instruction being written for each question (by question id) and whether its box is open: a redraw of the strip or the
   *  inbox puts both back, so nothing typed is lost, and an empty instruction is never sent in the person's name. */
  const tells = {};
  function tellInstead(S, q, boxEl) {
    boxEl.innerHTML = '<div class="field" style="margin:0"><input class="tellIn" type="text" placeholder="tell Sleipnir what to do instead" aria-label="Tell Sleipnir what to do instead"></div><div class="row2"><button class="btn pri tellSend" type="button">Send to ' + esc(q.agent) + ' <kbd>⏎</kbd></button><button class="btn tellBack" type="button">Back <kbd>esc</kbd></button></div>';
    const inp = $('.tellIn', boxEl), sendB = $('.tellSend', boxEl); tells[q.id] = tells[q.id] || { text: '' }; inp.value = tells[q.id].text; inp.focus();
    const sync = () => { tells[q.id].text = inp.value; sendB.setAttribute('aria-disabled', inp.value.trim() ? 'false' : 'true'); }; sync();
    inp.addEventListener('input', sync);
    const send = () => {
      const text = inp.value.trim(); if (!text) { ui.toast('type what ' + q.agent + ' should do instead, or press Back', 'warm'); inp.focus(); return; }
      const r = SL.act.answerQuestion(q.id, 3, text, S.id); if (r && r.ok === false) { if (r.why) ui.toast(r.why, 'warm'); return; }
      delete boxEl.dataset.tell; delete tells[q.id]; delete shown[q.id]; ui.toast('told ' + q.agent + ' what to do instead', 'ok'); if (boxEl._afterTell) boxEl._afterTell();
    };
    sendB.addEventListener('click', send);
    inp.addEventListener('keydown', e => { SL.time.noteKey(); if (e.key === 'Enter' && !U.composing(e)) { e.preventDefault(); send(); } else if (e.key === 'Escape') { e.stopPropagation(); back(); } });
    const back = () => { shown[q.id] = SL.time.T.wall; delete tells[q.id]; delete boxEl.dataset.tell; if (boxEl._back) boxEl._back(); if (boxEl._afterTell) boxEl._afterTell(); };
    $('.tellBack', boxEl).addEventListener('click', back); boxEl.dataset.tell = '1';
  }

  /* ---------- the strip under the conversation (active session) ---------- */
  /** The "+N waiting" line of a strip that stays as it is. */
  const moreText = n => n > 0 ? '+' + n + ' waiting: asked one at a time' : '';
  /** Say a new question once (role=alert), never the ticking parts of the strip. */
  function announce(text) { let st = $('#qStatus'); if (!st) { st = document.createElement('div'); st.id = 'qStatus'; st.className = 'sr'; st.setAttribute('role', 'alert'); document.body.appendChild(st); } st.textContent = text; }
  /**
   * Draw the front question of S from m, which is S's world model: a question is never held back by a paused or scrubbed view (a
   * replay). The strip is built once per question; another question arriving behind it changes only its "+N waiting" line, so a
   * half-typed instruction (3: tell Sleipnir what to do instead), its focus and the blocks' scroll stay as they are.
   */
  function render(S, m) {
    const slot = $('#qSlot'), q = m ? calc.openQuestion(m) : null, done = m ? m.qs.filter(x => x.answered).slice(-1)[0] : null;
    if (!q) {
      /* the answered card shows for DONE_MS from when it was first drawn, then the slot empties: the expiry is part of the key, and a
         timer draws the slot again when it is due (nothing else may come to draw it) */
      let key = '', html = '';
      if (done) {
        const wall = SL.time.T.wall, t0 = shown['_d' + done.id] == null ? (shown['_d' + done.id] = wall) : shown['_d' + done.id], left = DONE_MS - (wall - t0);
        if (left > 0) {
          key = 'd' + done.id + done.answered;
          html = '<div class="qdone"><b>' + (done.by && done.by !== 'you' ? '⊘' : '✓') + '</b><span><b style="color:var(--fg)">' + (done.by && done.by !== 'you' ? esc(BY[done.by] || 'refused') : esc(String(keyOf(done, done.answered))) + ' ' + esc(choiceText(done, done.answered))) + '</b><br><span class="dim">' + esc(done.agent) + (done.task ? ' · ' + esc(done.task) : '') + ' · <span class="mono">' + esc(clip1(done.cmd, 160)) + '</span></span></span></div>';
          if (slot._k !== key) { clearTimeout(slot._t); const id = done.id; slot._t = setTimeout(() => { slot._t = 0; shown['_d' + id] = -Infinity; const A = SL.sessions.active; if (A) render(A, A.wm); }, left + 50); }
        }
      }
      if (slot._k !== key) { slot._k = key; slot.innerHTML = html; }
      return;
    }
    const key = 'q' + q.id + '|' + S.id, waiting = calc.waiting(m) - 1, cur = $('.qstrip', slot);
    if (slot._k === key && cur) { if (slot._w !== waiting) { slot._w = waiting; let mo = $('.qmore', cur); if (!mo && waiting > 0) { mo = document.createElement('div'); mo.className = 'qmore'; $('.qhd', cur).after(mo); } if (mo) { mo.textContent = moreText(waiting); mo.hidden = !(waiting > 0); } } return; }
    slot._k = key; slot._w = waiting;
    announce(q.agent + ' asks: ' + clip1(q.cmd, 200) + (waiting > 0 ? ' (' + waiting + ' more waiting)' : ''));
    const A = m.ag[q.agent];
    slot.innerHTML = '<section class="qstrip" tabindex="-1" role="group" aria-label="Approval question from ' + esc(q.agent) + '" aria-describedby="qWhy">' + REPLAY_HTML + '<div class="qhd"><div><span class="qk">' + esc(q.agent === 'main' ? 'main agent' : q.agent) + (A && A.work ? ' · ' + esc(A.work) : '') + '</span><b>' + wants(q) + '</b></div><span class="qw">waiting for you: 0s</span></div>' + (waiting > 0 ? '<div class="qmore">' + moreText(waiting) + '</div>' : '') +
      cmdHtml(q) + changeHtml(q) + (q.scope ? '<div class="qscope"><b>scope</b><span class="qsv">' + scopeHtml(q.scope) + '</span></div>' : '') + whyHtml(q, 'qWhy') + '<div class="qbox">' + opts(q, null, S) + '</div></section>';
    const strip = $('.qstrip', slot), box = $('.qbox', strip), render2 = () => { box.innerHTML = opts(q, null, S); wire(); }; box._back = () => { render2(); const no = $('.qopt.no', box); if (no) no.focus(); };   /* back from the instruction box: the keyboard is where it left the card */
    const wb = $('[data-whole]', strip); if (wb) wb.addEventListener('click', () => openWhole(q));
    function wire() { $$('.qopt', box).forEach(b => b.addEventListener('click', () => answer(S, q, +b.dataset.choice, box))); }
    wire(); shown[q.id] = shown[q.id] == null ? SL.time.T.wall : shown[q.id];
    strip.addEventListener('keydown', e => cardKey(e, S, q, box));
    if (tells[q.id]) tellInstead(S, q, box);   /* a redraw keeps an instruction being written */
  }
  /** The banner over a question while the view is a replay: an answer takes the view live (paintMeters shows it). */
  const REPLAY_HTML = '<div class="qreplay" role="alert" hidden><b>Replay:</b> <span>the view shows the past; an answer takes it live</span> <button class="btn sm pri" type="button" data-golive>Go live</button></div>';
  const BY = { timeout: 'refused: nobody answered in time', canceled: 'refused: canceled (the turn stopped, or the question could not be shown)', closed: 'refused: the session closed', nobody: 'refused: no page was open to answer' };
  /** The command: every line and every character of it, in a block of its own scroll; a long one has its length and its end above it.
   *  Only a command has a shell's prompt in front of it (its directory and $); any other request (a write, a fetch) is the tool's words. */
  const cmdHtml = q => { const m = markNonAscii(q.cmd), sh = !q.kind || q.kind === 'command'; return lenLine(q.cmd, sh ? 'the command' : 'the request') + '<div class="qcmd qblk">' + (sh ? '<i>' + mark(q.cwd || '.') + ' $</i> ' : '') + m.html + '</div>' + markNote(m); };
  /** Why it asks, in a block of its own scroll (a reason can be as long as the command it explains). */
  const whyHtml = (q, id) => lenLine(q.why, 'the reason') + '<div class="qwhy qblk"' + (id ? ' id="' + id + '"' : '') + '><b>why it asks</b>' + mark(q.why) + '</div>';
  ui.approvals = { render, arm, answer, paintMeters, shown, wants, choiceText, keyOf, choiceOfKey, offersTwo, diffLines, parseDiff, counts, ruleList, html: { cmd: cmdHtml, why: whyHtml, change: changeHtml, opts } };
  /**
   * Keys 1/2/3 (4 with the fourth answer) and Esc answer a question whose card (or one of its buttons) has the focus, once the keyboard
   * has been quiet (arm): a key typed in the message box never reaches a card, and one typed just before the focus moved there does not
   * answer. Esc in the instruction box goes back instead. Returns true when the key was taken.
   */
  function cardKey(e, S, q, box) {
    if (e.ctrlKey || e.altKey || e.metaKey || U.composing(e)) return false;
    const t = e.target; if (t && (t.tagName === 'INPUT' || t.tagName === 'TEXTAREA')) return false;
    const k = e.key; if (!(k === '1' || (k === '2' && offersTwo(q)) || k === '3' || k === 'Escape' || (k === '4' && q.offersTests))) return false;
    if (box.dataset.tell || q.answered) return false;
    e.preventDefault(); e.stopPropagation();
    return answer(S, q, k === 'Escape' ? 3 : choiceOfKey(q, +k), box, true);
  }
  ui.approvals.cardKey = cardKey;
  /**
   * The key answer of the front question of the active session (what cardKey does for a focused card, and what a test presses): only
   * when it is on screen and armed.
   * Returns true when the key answered, 'opened' when the question was not on screen (a page covered the conversation): the key then
   * shows the conversation and starts the quiet period again instead of answering; false when the key is not for a question.
   */
  ui.approvals.tryKey = function (key) {
    const S = SL.sessions.active, q = S && S.wm ? calc.openQuestion(S.wm) : null; if (!q) return false;
    if (!(key === '1' || (key === '2' && offersTwo(q)) || key === '3' || key === 'Escape' || (key === '4' && q.offersTests))) return false;
    if (!onScreen(stripEl())) { openRail(true); shown[q.id] = SL.time.T.wall; return 'opened'; }
    const a = arm(q.id); if (!a.armed) return false; const slot = $('#qSlot'), box = $('.qbox', slot); if (box && box.dataset.tell) return false;
    if (key === '1' || key === '2' || key === '3' || (key === '4' && q.offersTests)) { answer(S, q, choiceOfKey(q, +key), box); return true; } if (key === 'Escape') { answer(S, q, 3, box); return true; } return false;
  };
  ui.approvals.pending = () => { const S = SL.sessions.active; return S && S.wm ? calc.openQuestion(S.wm) : null; };

  /* ---------- the inbox: open questions of every session ---------- */
  function mount(sc) {
    const app = $('#app'); let pop = null;
    function close() { if (pop) { pop.remove(); pop = null; } $$('.inboxbtn[aria-expanded]').forEach(b => b.setAttribute('aria-expanded', 'false')); }
    function html() {
      const nd = SL.sessions.needs();
      return '<div class="ibx-h"><b>Needs you</b><span class="dim">' + nd.length + ' open question' + (nd.length === 1 ? '' : 's') + ' · answering follows the same quiet-period rule</span><button class="btn sm" type="button" data-close>esc</button></div>' +
        (nd.length ? nd.map(({ S, q, waiting }) => '<div class="ibx" data-sid="' + esc(S.id) + '" data-qid="' + esc(q.id) + '"><div class="ibx-t"><b>' + esc(S.name) + '</b> <span class="dim">› ' + esc(q.agent) + (q.task ? ' · ' + esc(q.task) : '') + '</span>' + (waiting > 1 ? '<span class="tag warm">+' + (waiting - 1) + ' waiting</span>' : '') + '<button class="btn sm" type="button" data-open>Open session</button></div>' + cmdHtml(q) + changeHtml(q) + (q.scope ? '<div class="qscope"><b>scope</b><span class="qsv">' + scopeHtml(q.scope) + '</span></div>' : '') + whyHtml(q) + '<div class="qbox">' + opts(q, null, S) + '</div></div>').join('') : '<p class="stubnote" style="padding:14px 12px;margin:0">Nothing waits for you. A question in any session, background ones included, shows up here with a badge on its tab.</p>') +
        '<p class="ibx-f">Headless runs never ask: an action that needs approval is refused, with --ask-timeout shown.</p>';
    }
    /** Redraw the inbox, unless an instruction is being written in it: then only once that is sent or put back (needs-changed meanwhile
     *  marks it dirty), so another question arriving does not take the text or the focus. */
    function draw() {
      if (!pop) return; if (pop.querySelector('.qbox[data-tell]')) { pop._dirty = true; return; } pop._dirty = false; pop.innerHTML = html();
      $$('.ibx', pop).forEach(row => { const S = SL.sessions.get(row.dataset.sid), q = S && S.wm.qs.find(x => x.id === row.dataset.qid && !x.answered); if (!q) return; const box = $('.qbox', row);
        const rr = () => { box.innerHTML = opts(q, null, S); w(); }; box._back = () => { rr(); const no = $('.qopt.no', box); if (no) no.focus(); }; box._afterTell = () => { if (pop && pop._dirty) sc.timeout(draw, 0); }; const wb = $('[data-whole]', row); if (wb) wb.addEventListener('click', () => openWhole(q)); const w = () => $$('.qopt', box).forEach(b => b.addEventListener('click', () => { const ok = answer(S, q, +b.dataset.choice, box); if (ok && +b.dataset.choice !== 3) sc.timeout(draw, 60); })); w(); shown[q.id] = SL.time.T.wall; if (tells[q.id]) tellInstead(S, q, box);
        row.tabIndex = -1; row.addEventListener('keydown', e => { if (cardKey(e, S, q, box) && e.key !== '3' && e.key !== 'Escape') sc.timeout(draw, 60); });
        $('[data-open]', row).addEventListener('click', () => { close(); SL.act.switchSession(S.id); }); });
      $('[data-close]', pop).addEventListener('click', close);
    }
    /** Open or close the inbox popover under `btn` (default: the `Needs you` button of the session strip). */
    function toggle(btn) {
      if (pop) { close(); return; }
      btn = btn || $('#sInboxAll') || $('#sInbox'); if (!btn) return;
      pop = mk_('div', 'popover ibxpop'); pop.addEventListener('click', endClick); pop.setAttribute('role', 'dialog'); pop.setAttribute('aria-label', 'Needs you: open questions'); app.appendChild(pop); btn.setAttribute('aria-expanded', 'true'); draw();
      const r = btn.getBoundingClientRect(), ar = app.getBoundingClientRect(); pop.style.top = (r.bottom - ar.top + 4) + 'px'; pop.style.right = Math.max(8, ar.right - r.right) + 'px';
    }
    const mk_ = (t, c) => { const e = document.createElement(t); e.className = c; return e; };
    const slot = $('#qSlot'); if (slot) sc.listen(slot, 'click', endClick);
    sc.on('needs-changed', () => { if (pop) { const nd = SL.sessions.needs().length; draw(); if (!nd) { /* keep open: shows the empty state */ } } });
    sc.listen(document, 'pointerdown', e => { if (pop && !pop.contains(e.target) && !e.target.closest('.inboxbtn')) close(); });
    sc.frame(() => { const SA = SL.sessions.active; if (SA && SA.wm) render(SA, SA.wm); if (pop) paintMeters(pop); paintMeters($('#qSlot')); const q = ui.approvals.pending(); const w = $('#qSlot .qw'); if (q && w) { const S = SL.sessions.active, s = Math.max(0, Math.floor(S.wt - q.t0)) + 1, t = 'waiting for you: ' + (s < 60 ? s + 's' : Math.floor(s / 60) + 'm ' + (s % 60) + 's'); if (w.textContent !== t) w.textContent = t; } });
    ui.inbox = { toggle, close, isOpen: () => !!pop };
    /* the replay banner's Go live over a question */
    sc.listen(document, 'click', e => {
      const t = e.target && e.target.closest ? e.target : null; if (!t) return;
      if (t.closest('[data-golive]')) { const S = SL.sessions.active; if (S && S.replay) { S.goLive(); S.touch(); paintMeters($('#qSlot')); const st = stripEl(); if (st) st.focus({ preventScroll: true }); } }
    });
    /* how long the oldest question has waited, on every Needs-you badge, and the browser notification of one that waits too long */
    sc.interval(() => { paintAges(); notifyDue(); notifyDone(); }, 1000);
    sc.on('needs-changed', () => { paintAges(); closeAnswered(); });
  }
  /** Seconds as the badges say them: 42s, 3m 05s, 1h 02m. */
  const waitTxt = s => { s = Math.max(0, Math.floor(s)); return s < 60 ? s + 's' : s < 3600 ? Math.floor(s / 60) + 'm ' + String(s % 60).padStart(2, '0') + 's' : Math.floor(s / 3600) + 'h ' + String(Math.floor(s % 3600 / 60)).padStart(2, '0') + 'm'; };
  /** How long question q of session S has waited, in seconds (the session's world clock). */
  const waitOf = (S, q) => Math.max(0, (S.wt || 0) - (q.t0 || 0));
  /** The oldest open question of any session as {S, q, waited} (seconds), or null. */
  function oldest() { const nd = SL.sessions.needs(); if (!nd.length) return null; let best = null; nd.forEach(x => { const w = waitOf(x.S, x.q); if (!best || w > best.waited) best = { S: x.S, q: x.q, waited: w }; }); return best; }
  /** Write the wait of the oldest question into every [data-needage] (the sidebar's Needs-you button). */
  function paintAges() { const o = oldest(), t = o ? waitTxt(o.waited) : ''; $$('[data-needage]').forEach(el => { if (el.textContent !== t) el.textContent = t; }); }
  /**
   * Bring a question to the person: its session becomes the active one, the conversation shows and the question's
   * card takes the focus. Without arguments it is the question that has waited longest. Returns false when nothing waits.
   */
  function goto(sid, qid) {
    let S = sid ? SL.sessions.get(sid) : null, q = S && S.wm ? S.wm.qs.find(x => x.id === qid && !x.answered) || calc.openQuestion(S.wm) : null;
    if (!q) { const o = oldest(); if (!o) return false; S = o.S; q = o.q; }
    if (ui.inbox && ui.inbox.isOpen()) ui.inbox.close();
    if (SL.sessions.active !== S) SL.act.switchSession(S.id);
    openRail(true); shown[q.id] = SL.time.T.wall;
    const focus = () => { const A = SL.sessions.active; if (A && A.wm) render(A, A.wm); const st = stripEl(); if (st) { st.focus({ preventScroll: true }); if (st.scrollIntoView) st.scrollIntoView({ block: 'nearest' }); } };
    focus(); setTimeout(focus, 60);
    return true;
  }
  ui.approvals.goto = goto; ui.approvals.oldest = oldest; ui.approvals.waitTxt = waitTxt; ui.approvals.paintAges = paintAges;

  /* ---------- the browser notification of a question that waits (Settings › Appearance: off by default) ---------- */
  const NOTE = { sent: Object.create(null), open: Object.create(null) };
  /** The Notification constructor of this browser, or null. */
  const notifier = () => (typeof window !== 'undefined' && typeof window.Notification === 'function' ? window.Notification : null);
  /** Is the page out of sight: its tab hidden, or its window without the focus? */
  const away = () => document.hidden || (typeof document.hasFocus === 'function' && !document.hasFocus());
  /** One notification per question that has waited the set number of seconds while the page is out of sight; a click on it brings the
   *  page and the question forward. Nothing when the setting is off or the browser does not allow notifications. */
  function notifyDue() {
    const N = notifier(), st = SL.settings; if (!N || st.notify !== 'on' || N.permission !== 'granted' || !away()) return;
    const after = Math.max(5, parseInt(st.notifyAfter, 10) || 30);
    SL.sessions.needs().forEach(({ S, q }) => {
      if (NOTE.sent[q.id] || S.meta.headless || waitOf(S, q) < after) return; NOTE.sent[q.id] = true;
      let n; try { n = new N('Sleipnir · ' + S.name + ' needs you', { body: q.agent + ' ' + wants(q) + ': ' + clip1(q.cmd, 140) + ' (waiting ' + waitTxt(waitOf(S, q)) + ')', tag: 'sleipnir-' + q.id }); } catch (e) { return; }
      NOTE.open[q.id] = n; const sid = S.id, qid = q.id;
      n.onclick = () => { try { window.focus(); } catch (e) { /* the browser decides */ } goto(sid, qid); try { n.close(); } catch (e) { /* gone */ } delete NOTE.open[qid]; };
    });
  }
  /** Whether a child agent of the session is still at work: the main agent's turn ended, its children's work did not. */
  const teamBusy = S => !!(S.wm && SL.calc.active(S.wm) > 0);
  /** Whether each session ran a turn at the last look (meta.running), so that the end of one is seen once. */
  const RAN = Object.create(null);
  /** One notification when a session's turn ends (its goal met, or it waits for the next message) while the page is out of sight; a
   *  click on it brings the page and that session forward. A session whose turn ended on a question is told by the question's own. */
  function notifyDone() {
    const N = notifier(), st = SL.settings, on = !!N && st.notify === 'on' && N.permission === 'granted' && away(), asking = new Set(SL.sessions.needs().map(x => x.S));
    SL.sessions.list.forEach(S => {
      const run = S.meta.running === true, was = RAN[S.id];
      if (!on || !was || run || S.meta.headless || S.replay || S.placeholder || asking.has(S)) { RAN[S.id] = run; return; }
      if (teamBusy(S)) return;   // the main agent is done but a child works: told once every agent is idle
      RAN[S.id] = false;
      const g = S.wm && S.wm.goal ? S.wm.goal.state : '', body = g === 'met' ? 'the goal is met' : g === 'paused' ? 'the goal is paused' : 'the turn is over: it waits for your next message';
      let n; try { n = new N('Sleipnir · ' + S.name + ' finished', { body, tag: 'sleipnir-done-' + S.id }); } catch (e) { return; }
      const sid = S.id; n.onclick = () => { try { window.focus(); } catch (e) { /* the browser decides */ } if (SL.sessions.get(sid)) SL.act.switchSession(sid); try { n.close(); } catch (e) { /* gone */ } };
    });
  }
  /** Close the notifications of questions that are no longer open. */
  function closeAnswered() { const open = new Set(SL.sessions.needs().map(x => x.q.id)); Object.keys(NOTE.open).forEach(id => { if (open.has(id)) return; try { NOTE.open[id].close(); } catch (e) { /* gone */ } delete NOTE.open[id]; }); }
  /** Turn the notification on or off from a click (the browser asks for its permission only from one). Resolves the setting's value. */
  ui.approvals.setNotify = function (on, after) {
    const N = notifier();
    if (after != null) SL.act.setNotify(SL.settings.notify, after);
    if (!on) { SL.act.setNotify('off'); return Promise.resolve('off'); }
    if (!N) { ui.toast('this browser cannot show notifications', 'warm'); SL.act.setNotify('off'); return Promise.resolve('off'); }
    const ok = p => { if (p === 'granted') { SL.act.setNotify('on'); return 'on'; } ui.toast(p === 'denied' ? 'the browser blocks notifications for this page: allow them in its site settings' : 'notifications were not allowed', 'warm'); SL.act.setNotify('off'); return 'off'; };
    if (N.permission === 'granted' || N.permission === 'denied') return Promise.resolve(ok(N.permission));
    let got = false; const once = p => { if (got) return SL.settings.notify; got = true; return ok(p); };   /* an old browser answers through the callback, a new one through the promise */
    try { const r = N.requestPermission(once); return r && typeof r.then === 'function' ? r.then(once) : Promise.resolve(SL.settings.notify); } catch (e) { return Promise.resolve(once('default')); }
  };
  ui.approvals.notifyDue = notifyDue; ui.approvals.notifyDone = notifyDone; ui.approvals.notes = NOTE;
  ui.approvals.mount = mount;
})(SL);
