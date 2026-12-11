/* 84b-ui-agents.js: SL.agents, the child agents of a session as the page shows them: a card in the conversation for each child of the
 * main agent (where it started), a child's own children as cards inside its card, and the whole tree in the Agents tab of the side
 * panel. A card names the child, its kind of work and its model, says what it is now (queued, running, waiting for an answer, done,
 * failed, cancelled, closed) with its last line while it runs and its report when it ends, and what it cost (with its children, when
 * they cost something, said apart). A click
 * opens the child in a pane of its own, in place of the conversation (S.ui.focus, per session): the way back up through its parents,
 * what its parent told it, its own transcript (its prose and its tool calls, the steps folded as in the conversation), its children's
 * cards, its report or error and how its worktree was merged. A child is observed, never steered: neither a card nor the pane has
 * anything to type into. Children that are simply at work or queued, FOLD of them or more side by side, are one
 * row ("12 working") that opens, in the conversation and in the Agents tab: what needs an answer, failed or ended stays in view. */
(function (SL) {
  'use strict';
  const U = SL.u, { $, $$, esc, mk, agCol, clip1 } = U, calc = SL.calc, ui = SL.ui = SL.ui || {};
  const M = () => SL.model;
  /** The words and the glyph class of a child's life (SL.model.lifeOf). */
  const LIFE = {
    queued: ['Queued', 'waits for a free slot under the session’s limits'],
    running: ['Running', 'a turn of it runs'],
    waiting: ['Needs your answer', 'it asks you before it acts: answer below the conversation'],
    idle: ['Done', 'its last turn ended well; its parent may send it more'],
    failed: ['Failed', 'its last turn failed'],
    cancelled: ['Cancelled', 'its parent stopped it'],
    closed: ['Closed', 'it is gone: its parent closed it'],
  };
  const WORK = { plan: 'plan', code: 'code', test: 'test', review: 'review', research: 'research', docs: 'docs' };
  const svg = (d, cls) => '<svg class="' + (cls || '') + '" viewBox="0 0 16 16" width="16" height="16" aria-hidden="true">' + d + '</svg>';
  /** The mark of a state: a spinner while it runs, a check, a cross, a pause. */
  const MARK = {
    queued: svg('<circle cx="8" cy="8" r="5.5" fill="none" stroke="currentColor" stroke-width="1.5" stroke-dasharray="2.4 2.2"/>'),
    running: svg('<circle cx="8" cy="8" r="5.5" fill="none" stroke="currentColor" stroke-opacity=".25" stroke-width="1.8"/><path d="M8 2.5a5.5 5.5 0 0 1 5.5 5.5" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round"/>', 'spin'),
    waiting: svg('<circle cx="8" cy="8" r="6.5" fill="currentColor"/><path d="M6.4 6.2a1.7 1.7 0 1 1 2.3 1.6c-.5.2-.7.5-.7 1v.4" fill="none" stroke="var(--panel)" stroke-width="1.4" stroke-linecap="round"/><circle cx="8" cy="11.4" r=".8" fill="var(--panel)"/>'),
    idle: svg('<circle cx="8" cy="8" r="6.5" fill="currentColor"/><path d="M5.2 8.2l1.9 1.9 3.8-4" fill="none" stroke="var(--panel)" stroke-width="1.6" stroke-linecap="round" stroke-linejoin="round"/>'),
    failed: svg('<circle cx="8" cy="8" r="6.5" fill="currentColor"/><path d="M5.8 5.8l4.4 4.4M10.2 5.8l-4.4 4.4" stroke="var(--panel)" stroke-width="1.6" stroke-linecap="round"/>'),
    cancelled: svg('<circle cx="8" cy="8" r="5.8" fill="none" stroke="currentColor" stroke-width="1.5"/><path d="M4 12L12 4" stroke="currentColor" stroke-width="1.5"/>'),
    closed: svg('<circle cx="8" cy="8" r="5.8" fill="none" stroke="currentColor" stroke-width="1.5"/><path d="M5.4 8.2l1.8 1.8 3.4-3.6" fill="none" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round"/>'),
  };
  ui.lifeMark = s => MARK[s] || MARK.queued;
  ui.lifeWord = s => (LIFE[s] || LIFE.queued)[0];
  /** A model reference without its provider: "anthropic/claude-x" is "claude-x"; an external agent ("acp:NAME") keeps its name. */
  const modelName = ref => String(ref || '').split('/').pop();
  /** What an agent is called on the page: its name, or its id (the name and a number) when another agent of the session has the same
   *  name, as the questions, the terminal and the tool rows call it. */
  const label = (m, id) => { const A = m && m.ag[id]; if (!A) return id; const n = A.name || id; return n !== id && m.order.some(k => k !== id && m.ag[k] && m.ag[k].name === n) ? id : n; };
  /** The child of parent whose name (or id) is name: what an Agent tool row's "spawn NAME" names. */
  function childNamed(m, parent, name) {
    if (!m || !name) return ''; if (m.ag[name] && m.ag[name].parent === parent) return name;
    const id = m.order.find(k => k !== 'main' && m.ag[k].parent === parent && m.ag[k].name === name); return id || '';
  }
  /** A child's line under its name: what it does now while it runs (its streamed words, else its state's line), else its report, its
   *  error or why it stopped. */
  function lastLine(m, A, life) {
    if (life === 'running' || life === 'waiting') { const st = m.streams[A.id]; if (st && !st.code && st.text) { const t = st.text.trim().split('\n').pop(); if (t) return t; } return A.doing && A.doing !== 'not started' ? A.doing : 'starting…'; }
    const L = A.life || {};
    if (life === 'failed') return L.error || 'failed' + (L.stop ? ' (' + L.stop + ')' : '');
    if (life === 'queued') return L.prompt || 'waits for a free slot';
    return L.report || A.doing || (L.prompt ? L.prompt : '');
  }
  /** What an agent cost itself, and, when its children cost something, what it and every agent below it cost together, labelled
   *  ("$0.10 · $0.42 with children"), with four decimals under a cent; '' when nothing was spent. The terminal's Agents page says the same. */
  const spend = (m, id) => {
    const t = calc.subtree(m, id); if (!(t.cost > 0 || t.list > 0)) return '';
    const c = calc.agent(m.ag[id]), own = { cost: c.cost, list: c.list, plan: c.plan }, fmt = x => { const n = U.spendOf(x); return U.fmtSpend(x, n > 0 && n < 0.01 ? 4 : 2); };
    return fmt(own) + (U.spendOf(t) > U.spendOf(own) + 1e-12 ? ' · ' + fmt(t) + ' with children' : '');
  };

  /* ---------- stopping a child ---------- */
  /** A child that works or waits for a slot can be stopped; one whose turn ended has nothing to stop. */
  const stoppable = life => life === 'running' || life === 'waiting' || life === 'queued';
  /** The person can stop a child of S: a live session of this page, not a recording or a watched one. */
  const canStop = S => !!(S && !S.recorded && !S.replay && !S.follow && !S.placeholder && !S.readOnly);
  /**
   * Stop child id of the active session, after the person confirms: its turn and every turn below it end, and every command those
   * agents run, background jobs included, is killed (/agents stop ID, as the terminal says it). The server's line is toasted.
   */
  function stopAgent(id) {
    const S = SL.sessions.active, m = S && S.m; if (!canStop(S) || !m || !m.ag[id] || id === 'main') return;
    const name = label(m, id), n = M().below(m, id).length;
    ui.confirm({ title: 'Stop ' + name, danger: true, ok: 'Stop it',
      text: 'Stop <b>' + esc(name) + '</b>' + (n === 1 ? ' and the agent it started' : n ? ' and the ' + n + ' agents it started' : '') + '? Its turn ends and every command it runs is killed, background jobs included. Its parent is told.',
      run: () => {
        const r = SL.act.command('/agents stop ' + id, S.id); if (r && r.ok === false) { if (r.why) ui.toast(r.why, 'warm'); return; }
        if (r && r.done) r.done.then(x => { const out = String((x && x.data && x.data.output) || (x && x.message) || '').trim(); if (out) ui.toast(out, x && x.ok && /^stopped/.test(out) ? 'ok' : 'warm'); });
      } });
  }

  /* ---------- cards ---------- */
  /** The cards on screen: id -> {el, head, line, body, log, kids, sig}. A card that left the DOM is forgotten at the next update. */
  const CARDS = new Map();
  const isOpen = (S, id) => !!(S && S.ui.open && S.ui.open[id]);
  /** A new card for child id of S (the conversation or a parent's card puts it in place). */
  function card(S, id) {
    const el = mk('div', { class: 'acard', 'data-agent': id, 'data-ag': id, style: '--ac:' + agCol(id) });
    el.innerHTML = '<button type="button" class="ac-h"></button><button type="button" class="btn sm danger ac-x" data-ag-stop="' + esc(id) + '" hidden>Stop</button><div class="ac-l"></div><div class="ac-b" hidden></div>';
    const rec = { id, el, head: $('.ac-h', el), line: $('.ac-l', el), body: $('.ac-b', el), log: null, sig: '', bsig: '', placed: new Set() };
    el._card = rec; CARDS.set(el, rec); paint(S, S.m, rec);
    return el;
  }
  /** The head of a child, on its card and over its pane: its state, name, kind of work, model, state word, children and cost. */
  const headHtml = (A, life, name, kids, cost) => '<span class="ac-st" title="' + esc((LIFE[life] || LIFE.queued)[1]) + '">' + ui.lifeMark(life) + '</span><span class="ac-n">' + esc(name) + '</span>' + (A.work ? '<span class="ac-w">' + esc(WORK[A.work] || A.work) + '</span>' : '') +
    '<span class="ac-m" title="' + esc(A.model) + (A.external ? ' (an external agent)' : '') + '">' + esc(modelName(A.model)) + '</span><span class="ac-s">' + esc(ui.lifeWord(life)) + '</span>' + (kids ? '<span class="ac-k" title="child agents it started">' + kids + ' agent' + (kids === 1 ? '' : 's') + '</span>' : '') +
    '<span class="sp"></span>' + (cost ? '<span class="ac-c num" title="what it cost itself; with children: what it and every agent below it cost together">' + esc(cost) + '</span>' : '');
  /** Draw a card's head and last line from the model (only what changed). */
  function paint(S, m, rec) {
    const A = m && m.ag[rec.id]; if (!A) return;
    const life = M().lifeOf(A, m), open = isOpen(S, rec.id), kids = M().children(m, rec.id).length, cost = spend(m, rec.id), line = lastLine(m, A, life);
    const name = label(m, A.id), sig = life + '|' + open + '|' + kids + '|' + cost + '|' + name + '|' + A.work + '|' + A.model;
    if (rec.sig !== sig) {
      rec.sig = sig; rec.el.dataset.life = life; rec.el.classList.toggle('open', open);   // the head opens a pane, it does not fold the card: it carries no aria-expanded
      const x = $('.ac-x', rec.el); if (x) { const on = stoppable(life) && !rec.pane && canStop(S); x.hidden = !on; rec.el.classList.toggle('stoppable', on); x.setAttribute('aria-label', 'Stop ' + name + ' and the agents it started'); }
      rec.head.innerHTML = headHtml(A, life, name, kids, cost) + '<span class="ac-chev" aria-hidden="true">›</span>';
      rec.head.setAttribute('aria-label', name + ', ' + (A.work ? A.work + ' agent, ' : '') + ui.lifeWord(life) + '. Open it in a pane of its own');
    }
    const lt = clip1(line, 300); if (rec.line._t !== lt) { rec.line._t = lt; rec.line.textContent = lt; rec.line.title = line.length > 300 ? clip1(line, 2000) : ''; }
    rec.line.hidden = !lt || open;
    if (open) body(S, m, rec, A, life); else if (rec.log) { rec.log = null; rec.body.innerHTML = ''; rec.body.hidden = true; rec.bsig = ''; }
  }
  /** The open card's body: the task, the transcript, its children and how it ended. */
  function body(S, m, rec, A, life) {
    const L = A.life || {};
    if (!rec.log) {
      rec.body.hidden = false; rec.placed = new Set();
      rec.body.innerHTML = '<div class="ac-task"></div><div class="ac-log" role="log" aria-label="' + esc(label(m, A.id) + '’s transcript') + '"></div><div class="ac-kids"></div><div class="ac-end"></div>';
      /* in the pane the transcript is longer and keeps to its end while it runs (the pane's body scrolls); in a card it stays put */
      rec.log = SL.chat.makeLog($('.ac-log', rec.body), { ch: A.id, cap: rec.pane ? 600 : 160, noScroll: !rec.pane, scroller: rec.pane ? () => rec.body : undefined, reset: () => rec.placed.clear(),
        empty: () => '<div class="msg sys"><span class="sg">·</span><span>' + (life === 'queued' ? 'It has not started yet.' : 'Nothing to show yet.') + '</span></div>',
        card: (e, S2, m2) => {
          if (e.k !== 'tool' || !e.spawn || e.ag !== A.id) return null; const kid = childNamed(m2, A.id, e.spawn); if (!kid) return null;
          if (rec.placed.has(kid)) return false; rec.placed.add(kid); return card(S2, kid);
        } });
      rec.bsig = '';
    }
    rec.log.sync(S, m, false);
    /* the children no row of its transcript placed (a roster that came before the row): after the transcript */
    const kidsEl = $('.ac-kids', rec.body), orphans = M().children(m, A.id).filter(k => !rec.placed.has(k));
    orphans.forEach(k => { if (!$('.acard[data-agent="' + CSS.escape(k) + '"]', kidsEl)) kidsEl.appendChild(card(S, k)); rec.placed.add(k); });
    const task = (L.prompt ? '<div class="ac-p"><span class="ac-lbl">Task</span>' + esc(L.prompt) + '</div>' : '') + (L.brief ? '<div class="ac-p ac-brief"><span class="ac-lbl">Role</span>' + esc(L.brief) + '</div>' : '');
    const facts = [A.isolation ? (A.isolation === 'worktree' ? 'own worktree' : A.isolation === 'readonly' ? 'read-only' : 'works in its parent’s directory') : '', L.turns ? L.turns + ' turn' + (L.turns === 1 ? '' : 's') : '', L.stop && life !== 'running' ? 'stopped: ' + L.stop : '', A.parent && A.parent !== 'main' ? 'started by ' + label(m, A.parent) : ''].filter(Boolean);
    const g = L.merge, merge = g ? '<div class="ac-merge' + (g.error || g.conflicted ? ' bad' : '') + '">' + (g.error ? '<b>Not merged</b> ' + esc(g.error) : '<b>Merged</b> into ' + esc(g.into === 'main' ? 'the main agent’s directory' : (g.into || 'its parent')) + ': ' + g.files + ' file' + (g.files === 1 ? '' : 's') + (g.conflicted ? ', <span class="err">' + g.conflicted + ' conflict' + (g.conflicted === 1 ? '' : 's') + ' left to resolve</span>' : '')) +
      (g.applied && g.applied.length ? '<div class="ac-files">' + g.applied.slice(0, 12).map(f => '<button type="button" class="ac-file mono" data-file="' + esc(f) + '">' + esc(f) + '</button>').join('') + (g.files > 12 ? '<span class="dim">+' + (g.files - 12) + ' more</span>' : '') + '</div>' : '') +
      (g.conflicts && g.conflicts.length ? '<div class="ac-files">' + g.conflicts.map(f => '<span class="mono err">' + esc(f) + '</span>').join('') + '</div>' : '') + '</div>' : '';
    const end = (L.report && life !== 'running' ? '<div class="ac-rep"><span class="ac-lbl">Report</span><div class="md">' + ui.prose(L.report) + '</div></div>' : '') + (L.error ? '<div class="ac-err"><span class="ac-lbl">Error</span>' + esc(L.error) + '</div>' : '') + merge +
      (facts.length || L.worktree ? '<div class="ac-facts">' + facts.map(esc).join(' · ') + (L.worktree ? '<span class="mono" title="its worktree' + (L.commit ? ', cut from ' + esc(L.commit) : '') + '">' + esc(L.worktree) + '</span>' : '') + '</div>' : '');
    const bsig = task + '|' + end; if (rec.bsig !== bsig) { rec.bsig = bsig; $('.ac-task', rec.body).innerHTML = task; $('.ac-end', rec.body).innerHTML = end; }
  }
  /* ---------- many children at work: one row ---------- */
  const FOLD = 4;
  /** The children that need nobody's eye: each runs or waits for a slot, and nothing below it waits for an answer or failed. */
  function quietOnes(m) {
    const life = {}, loud = new Set(); m.order.forEach(id => { life[id] = M().lifeOf(m.ag[id], m); });
    m.order.forEach(id => { if (life[id] === 'waiting' || life[id] === 'failed') for (let p = id, n = 0; p && m.ag[p] && n < 40; p = m.ag[p].parent, n++) loud.add(p); });
    return new Set(m.order.filter(id => id !== 'main' && !loud.has(id) && (life[id] === 'running' || life[id] === 'queued')));
  }
  /** What the row of folded children ids says: how many, what they do and their names. */
  function foldHtml(m, ids, open) {
    const q = ids.filter(id => M().lifeOf(m.ag[id], m) === 'queued').length, names = ids.map(id => label(m, id)).join(', ');
    return '<span class="ac-st">' + ui.lifeMark('running') + '</span><span class="af-t"><b>' + (ids.length - q ? ids.length - q + ' working' : '') + (q ? (ids.length - q ? ' · ' : '') + q + ' queued' : '') + '</b><span class="af-n">' + esc(clip1(names, 200)) + '</span></span><span class="af-o">' + (open ? 'Hide' : 'Show') + '</span>';
  }
  /** Fold the runs of cards side by side that need nobody's eye; true when what is shown changed. A run is known by its first card. */
  function foldCards(S, m) {
    const at = new Set(), calm = quietOnes(m); let changed = false; CARDS.forEach((rec, el) => at.add(el.parentNode));
    S.ui.folds = S.ui.folds || {};
    const end = run => {
      if (!run.cards.length) { if (run.row) { run.row.remove(); changed = true; } return; }
      const hush = run.cards.filter(el => !isOpen(S, el._card.id) && calm.has(el._card.id)), key = run.cards[0]._card.id, fold = hush.length >= FOLD, open = fold && !!S.ui.folds[key];
      run.cards.forEach(el => { const h = fold && !open && hush.includes(el); if (el.hidden !== h) { el.hidden = h; changed = true; } });
      if (!fold) { if (run.row) { run.row.remove(); changed = true; } return; }
      let row = run.row; if (!row) { row = mk('button', { type: 'button', class: 'acfold' }); run.cards[0].parentNode.insertBefore(row, run.cards[0]); changed = true; }
      const h = foldHtml(m, hush.map(el => el._card.id), open); row.dataset.fold = key; row.setAttribute('aria-expanded', String(open)); if (row._h !== h) { row._h = h; row.innerHTML = h; }
    };
    at.forEach(box => {
      if (!box) return; let run = { cards: [], row: null };
      Array.from(box.children).forEach(el => {
        if (el._card) run.cards.push(el);
        else if (el.classList.contains('acfold')) { if (run.cards.length || run.row) { end(run); run = { cards: [], row: null }; } run.row = el; }
        else { end(run); run = { cards: [], row: null }; }
      });
      end(run);
    });
    return changed;
  }
  /** Bring every card on screen in line with the model; true when cards were folded or shown. */
  function update(S, m) {
    CARDS.forEach((rec, el) => { if (!el.isConnected) { CARDS.delete(el); return; } paint(S, m, rec); });
    paneSync(S, m, false);
    return foldCards(S, m);
  }
  /** Streaming text of the open cards' transcripts. */
  function frame(vt) { CARDS.forEach(rec => { if (rec.log && rec.el.isConnected) rec.log.frame(vt); }); if (PANE.rec && PANE.rec.log) PANE.rec.log.frame(vt); }
  /** Fold or unfold child id's card in the conversation (S.ui.open). No control of the page calls it: a click on a head opens the
   *  child's pane, and reveal unfolds the ancestors of a card; it is the scripted way in (SL.agents.toggle). */
  function toggle(id, S) {
    S = S || SL.sessions.active; if (!S) return; S.ui.open = S.ui.open || {}; S.ui.open[id] = !S.ui.open[id];
    CARDS.forEach(rec => { if (rec.id === id) { rec.sig = ''; paint(S, S.m, rec); } });
    SL.loop.dirty = true;
  }
  /** Show child id's card: its ancestors' cards open, the conversation shown, the card scrolled into view and marked for a moment. */
  function reveal(id) {
    const S = SL.sessions.active, m = S && S.m; if (!m || !m.ag[id] || id === 'main') return false;
    S.ui.open = S.ui.open || {}; for (let p = m.ag[id].parent; p && p !== 'main' && m.ag[p]; p = m.ag[p].parent) S.ui.open[p] = true;
    if (S.ui.focus) { S.ui.focus = ''; paneSync(S, m, true); }   /* the card is in the conversation, which a child's pane hides */
    if (SL.views.current && SL.views.current.name !== 'chat') SL.views.show('chat');
    if (ui.chat) ui.chat.sync(false); update(S, m);
    const el = $('#talk .acard[data-agent="' + CSS.escape(id) + '"]');
    if (!el) { ui.toast(label(m, id) + ' has no card in the part of the conversation on screen', 'warm'); return false; }
    if (ui.panel && ui.panel.phone && ui.panel.phone()) ui.panel.close();
    if (el.hidden) { for (let r = el.previousElementSibling; r; r = r.previousElementSibling) if (r.classList.contains('acfold')) { S.ui.folds[r.dataset.fold] = true; break; } foldCards(S, m); }
    el.scrollIntoView({ block: 'center', behavior: ui.still && ui.still() ? 'auto' : 'smooth' });
    el.classList.remove('flash'); void el.offsetWidth; el.classList.add('flash'); setTimeout(() => el.classList.remove('flash'), 1600);
    const h = $('.ac-h', el); if (h) h.focus({ preventScroll: true });
    return true;
  }

  /* ---------- a child in a pane of its own ---------- */
  /** The child the chat column shows in place of the conversation (S.ui.focus, per session): its head, the way back up through its
   *  parents, then what a card's body shows (the task, its transcript, its children's cards, how it ended), the transcript kept to its
   *  end while it runs. Nothing in it takes typing: the message box is the main agent's and waits under the conversation. */
  const PANE = { id: '', sid: '', m: null, rec: null, hsig: '', psig: '' };
  const paneEl = () => $('#agentPane');
  /** The ancestors of id, the main agent first. */
  const ancestors = (m, id) => { const out = []; for (let p = m.ag[id] && m.ag[id].parent, n = 0; p && m.ag[p] && n < 40; p = m.ag[p].parent, n++) out.unshift(p); return out; };
  /** Open child id of S in the pane (the conversation's view shown, the phone's side panel closed). */
  function open(id, S) {
    S = S || SL.sessions.active; const m = S && S.m; if (!m || !m.ag[id] || id === 'main') return false;
    S.ui.focus = id;
    if (SL.views.current && SL.views.current.name !== 'chat') SL.views.show('chat');
    if (ui.panel && ui.panel.phone && ui.panel.phone()) ui.panel.close();
    paneSync(S, m, true);
    const b = $('#agentPane .ap-back'); if (b) b.focus({ preventScroll: true });
    SL.loop.dirty = true; return true;
  }
  /** Back to the conversation, where it was left. */
  function close(S) {
    S = S || SL.sessions.active; if (!S) return false;
    if (SL.views.current && SL.views.current.name !== 'chat') SL.views.show('chat');
    if (ui.panel && ui.panel.phone && ui.panel.phone() && ui.panel.open) ui.panel.close();
    if (!S.ui.focus) return false;
    S.ui.focus = ''; paneSync(S, S.m, true); SL.loop.dirty = true;
    const t = $('#talk'); if (t) t.focus({ preventScroll: true });
    return true;
  }
  /** Bring the pane in line with S's model: shown with its child when S.ui.focus names one, hidden otherwise. */
  function paneSync(S, m, force) {
    const el = paneEl(), chat = $('#chat'); if (!el || !chat) return;
    const id = S && m && S.ui.focus && m.ag[S.ui.focus] ? S.ui.focus : '';
    if (!id) {
      if (force || !el.hidden) { el.hidden = true; el.innerHTML = ''; chat.classList.remove('focus'); Object.assign(PANE, { id: '', sid: '', m: null, rec: null, hsig: '', psig: '' }); }
      return;
    }
    const A = m.ag[id], life = M().lifeOf(A, m);
    if (force || PANE.id !== id || PANE.sid !== S.id || PANE.m !== m) {
      el.innerHTML = '<div class="ap-top"><button type="button" class="ap-back" data-ap-back title="Back to the conversation (Esc)"><span aria-hidden="true">‹</span> Conversation</button><nav class="ap-path" aria-label="Its parents"></nav><button type="button" class="btn sm danger ap-stop" data-ag-stop="' + esc(id) + '" hidden>Stop</button></div>' +
        '<div class="ap-head" data-life="' + life + '" style="--ac:' + agCol(id) + '"></div><div class="ap-line"></div><div class="ap-body" tabindex="0"></div>' +
        '<p class="ap-note">You follow this agent; you write to the main agent. <button type="button" class="lnk" data-ap-back>Back to the conversation</button></p>';
      el.hidden = false; chat.classList.add('focus');
      Object.assign(PANE, { id, sid: S.id, m, hsig: '', psig: '', rec: { id, el, pane: true, body: $('.ap-body', el), log: null, sig: '', bsig: '', placed: new Set() } });
      el.setAttribute('aria-label', label(m, id) + ', a child agent');
    }
    const kids = M().children(m, id).length, cost = spend(m, id), name = label(m, id), line = life === 'running' || life === 'waiting' ? lastLine(m, A, life) : '';
    const path = ancestors(m, id).map(p => '<button type="button" class="ap-crumb" data-ap-go="' + esc(p) + '">' + esc(p === 'main' ? 'Main agent' : label(m, p)) + '</button><span class="ap-sep" aria-hidden="true">›</span>').join('') + '<span class="ap-crumb cur" aria-current="page">' + esc(name) + '</span>';
    const hsig = life + '|' + kids + '|' + cost + '|' + name + '|' + A.work + '|' + A.model + '|' + line;
    if (PANE.hsig !== hsig) {
      PANE.hsig = hsig; const h = $('.ap-head', el); h.dataset.life = life; h.innerHTML = headHtml(A, life, name, kids, cost);
      const x = $('.ap-stop', el); if (x) { x.hidden = !(stoppable(life) && canStop(S)); x.setAttribute('aria-label', 'Stop ' + name + ' and the agents it started'); }
      const l = $('.ap-line', el); l.textContent = clip1(line, 300); l.hidden = !line;
    }
    /* the path only when it changed: a status change must not take the focus from one of its links */
    if (PANE.psig !== path) { PANE.psig = path; $('.ap-path', el).innerHTML = path; }
    body(S, m, PANE.rec, A, life);
  }
  /** The pane's clicks and keys: back, a parent of the path, a child's card (its own pane), the files of a merge, the transcript's rows. */
  function mountPane(sc) {
    const el = paneEl(); if (!el) return;
    sc.listen(el, 'click', e => {
      const x = e.target.closest('[data-ag-stop]'); if (x) { stopAgent(x.dataset.agStop); return; }
      if (e.target.closest('[data-ap-back]')) { close(); return; }
      const g = e.target.closest('[data-ap-go]'); if (g) { if (g.dataset.apGo === 'main') close(); else open(g.dataset.apGo); return; }
      const fr = e.target.closest('.acfold'); if (fr) { const S = SL.sessions.active; S.ui.folds[fr.dataset.fold] = !S.ui.folds[fr.dataset.fold]; foldCards(S, S.m); return; }
      const c = e.target.closest('.acard'), h = e.target.closest('.ac-h'); if (c && h && h.parentNode === c) { open(c._card.id); return; }
      const f = e.target.closest('.ac-file[data-file]'); if (f) { if (ui.ws) ui.ws.open(f.dataset.file, 'changes'); return; }
      if (PANE.rec && PANE.rec.log && e.target.closest('.ac-log') && ui.chat) ui.chat.logClick(PANE.rec.log, e);
    });
    sc.listen(el, 'keydown', e => { if (e.key === 'Escape' && !e.defaultPrevented) { e.preventDefault(); close(); } });
    sc.on('activated', () => { const S = SL.sessions.active; paneSync(S, S && S.m, true); });
  }

  /* ---------- the Agents tab of the side panel: the whole tree ---------- */
  /** The children of the main agent in the order the Agents tab lists them: those at work now (running or waiting for an answer) first,
   *  in the order they started, then the others, the one whose turn ended last first; the order they started in breaks every tie. A
   *  row moves when its child starts or stops working, never because it wrote: ordered by its latest output, ten working children
   *  swapped places with every piece of text one of them sent. The conversation's cards keep the order the children started in. */
  function recentFirst(m, kids) {
    const loud = id => { const s = M().lifeOf(m.ag[id], m); return s === 'running' || s === 'waiting'; }, started = new Map();
    kids.forEach((id, i) => started.set(id, i));
    return kids.slice().sort((a, b) => (loud(b) - loud(a)) || (loud(a) ? 0 : (m.ag[b].lifeT || 0) - (m.ag[a].lifeT || 0)) || (started.get(a) - started.get(b)));
  }
  /** The tree as rows: the main agent, then every child in tree order, each indented by its depth. */
  function treeHtml(S, m) {
    if (!m) return '';
    const mainA = m.ag.main, mainLife = M().lifeOf(mainA, m), kids = calc.children(m);
    const counts = {}; kids.forEach(id => { const s = M().lifeOf(m.ag[id], m); counts[s] = (counts[s] || 0) + 1; });
    const sum = kids.length ? Object.keys(LIFE).filter(k => counts[k]).map(k => counts[k] + ' ' + ui.lifeWord(k).toLowerCase()).join(' · ') : '';
    const row = (id, A, life, depth) => '<button type="button" class="at-row' + ((S.ui.focus || 'main') === id ? ' cur' : '') + '" data-key="' + esc(id) + '" data-reveal="' + esc(id) + '" data-life="' + life + '" style="--d:' + depth + ';--ac:' + agCol(id) + '"' + ((S.ui.focus || 'main') === id ? ' aria-current="true"' : '') + ' title="' + esc(id === 'main' ? 'the main agent: you talk to it; shows the conversation' : 'open it in a pane of its own') + '">' +
      '<span class="ac-st">' + ui.lifeMark(life) + '</span><span class="at-t"><span class="at-1"><span class="ac-n">' + esc(id === 'main' ? 'Main agent' : label(m, id)) + '</span>' + (A.work ? '<span class="ac-w">' + esc(A.work) + '</span>' : '') + '<span class="sp"></span><span class="ac-c num" title="what it cost itself; with children: what it and every agent below it cost together">' + esc(spend(m, id) || '') + '</span></span>' +
      '<span class="at-2"><span class="ac-m">' + esc(modelName(A.model)) + '</span><span class="at-l">' + esc(clip1(id === 'main' ? (mainA.doing || '') : lastLine(m, A, life), 160)) + '</span></span></span></button>';
    let h = '<div class="at-head"><b>' + kids.length + ' child agent' + (kids.length === 1 ? '' : 's') + '</b>' + (sum ? '<span class="dim">' + esc(sum) + '</span>' : '') + '</div><div class="at-list" role="group" aria-label="the agent tree">' + row('main', mainA, mainLife, 0);
    const calm = quietOnes(m), order = recentFirst(m, kids), hush = order.filter(id => calm.has(id)), fold = hush.length >= FOLD, open = fold && !!S.ui.treeFold, gone = new Set(fold && !open ? hush : []);
    if (fold) h += '<button type="button" class="at-row at-fold" data-treefold data-life="running" style="--d:1" aria-expanded="' + open + '">' + foldHtml(m, hush, open) + '</button>';
    order.forEach(id => { if (gone.has(id)) return; const A = m.ag[id]; h += row(id, A, M().lifeOf(A, m), Math.max(1, A.depth || 1)); });
    h += '</div>';
    if (!kids.length) h += '<p class="at-none">No child agents yet. The main agent starts one with its agent tool when a piece of the work can run on its own: a survey, a change in its own worktree, tests, a review. Its card shows up in the conversation and here.</p>';
    return h;
  }
  /** Mount the cards' clicks on the conversation (shell scope): open and close, the steps and tool calls inside, the files of a merge. */
  function mount(sc) {
    const talk = $('#talk'); mountPane(sc);
    sc.listen(talk, 'click', e => {
      const fr = e.target.closest('.acfold'); if (fr) { const S = SL.sessions.active; S.ui.folds[fr.dataset.fold] = !S.ui.folds[fr.dataset.fold]; foldCards(S, S.m); return; }
      const x = e.target.closest('[data-ag-stop]'); if (x) { stopAgent(x.dataset.agStop); return; }
      const c = e.target.closest('.acard'); if (!c) return;
      const rec = c._card, h = e.target.closest('.ac-h');
      if (h && h.parentNode === c) { open(rec.id); return; }
      const f = e.target.closest('.ac-file[data-file]'); if (f) { if (ui.ws) ui.ws.open(f.dataset.file, 'changes'); return; }
      const logEl = e.target.closest('.ac-log'), owner = logEl && logEl.closest('.acard'); if (owner && owner._card && owner._card.log && ui.chat) ui.chat.logClick(owner._card.log, e);
    });
  }
  SL.agents = { card, update, frame, toggle, reveal, open, close, stopAgent, stoppable, canStop, get focused() { return PANE.id; }, treeHtml, mount, childNamed, lastLine, label, LIFE, get cards() { return CARDS; } };
})(SL);
