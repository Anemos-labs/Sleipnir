/* 30-model.js: SL.model, the pure reducer from events to a session's model, and SL.calc, every number derived from it.
 *
 * An event is {t, k, ...fields} (t = session seconds). `reduce(m, ev)` is the ONLY thing that changes a model. It runs twice per
 * session: on the world model (events up to the world clock, no chat rows: it drives the questions and the tab's state) and on the view
 * model (events up to the view clock, with chat rows). Both read the same events in the same order, so once the view reaches the world
 * clock the two are equal.
 *
 * The agents of a session are a tree (the roster, in tree order): the main agent (id "main"), which the person talks to, and the child
 * agents any agent starts with its agent tool. Each agent has a channel of transcript rows: the main agent's is the conversation (`main`),
 * a child's (its id) is its own transcript, shown in its card. A child's life (queued, running, idle, failed, cancelled, closed; its report,
 * its merge) is its `agent` events, each the whole record.
 *
 * Every number on screen is derived from the per-agent token table in the model (read, uncached, out): hit, cost, savings and the cards
 * all call SL.calc, so they agree to the percent at every moment.
 *
 * Event kinds (their fields and caps are the types of internal/web/wire/events.go): say, sys, tool, state, agent, plan, verdict, req,
 * use, warm, gov, ckpt, ask, answer, break, compact, stream, diff, goal, final, steer, interrupt, refuse, more, turn, layers and tally
 * (plus local, which the page makes itself). A list that a long run grows is bounded (the newest entries stay), so its length is never
 * shown as a count: the cache anomalies (and the loud ones among them) and the compactions are counted as they come (nanom, nloud,
 * ncompactions), and a keyframe's tally adds the ones it stands for without carrying them. */
(function (SL) {
  'use strict';
  const D = SL.D;
  const CHAN_CAP = 4500;          // entries kept per channel in memory (the DOM keeps far fewer)
  /* every list a long stream grows is bounded: the ratios of an agent's requests (the count stays in nreq), the streamed messages still
     open, the answered questions, the anomalies and the compactions (their counts stay in nanom, nloud and ncompactions) */
  const RATIO_CAP = 400, MID_CAP = 1000, QS_CAP = 300, ANOM_CAP = 500, COMPACT_CAP = 500;
  const capList = (l, n) => { if (l.length > n) l.splice(0, l.length - n); };
  /** The id of the main agent. An older log names it "mgr": the reducer reads that as "main". */
  const MAIN = 'main';
  const mainId = id => (id === 'mgr' ? MAIN : id);
  const priceOf = id => id === MAIN ? D.prices.main : D.prices.child;

  /* ---------------- what comes from the server, made plain once (it is data: a log can name anything) ---------------- */
  const { safeId, okId } = SL.u, BAD = SL.u.BAD_ID;
  const ID_FIELDS = ['id', 'cid', 'qid', 'ag', 'from', 'to', 'mid', 'parent', 'ch'], ID_LISTS = ['agents'];
  const NUM_FIELDS = ['rd', 'un', 'out', 'wr', 'ratio', 'p', 'o', 'rpm', 'r429', 'retries', 'queued', 'read', 'expected', 'pct', 'ms', 'add', 'del', 'tok', 'ttl', 'turns', 'max', 'rate', 'reqSince', 'n', 'breaks', 'loud', 'compacts', 'reqs', 'carried', 'carriedList'];
  const STATES = new Set(['think', 'tool', 'edit', 'wait', 'ask', 'idle', 'done', 'stuck']);
  /** The states of a child's life (wire.Agent.S). */
  const LIFE = new Set(['queued', 'running', 'idle', 'failed', 'cancelled', 'closed']);
  const num = x => typeof x === 'number' && isFinite(x) ? x : (isFinite(+x) ? +x : 0);
  const str = (x, cap) => typeof x === 'string' ? (cap ? x.slice(0, cap) : x) : '';
  /** An id field: a finite number stays (a count such as a compaction's from and to shares the name), a string is made plain, any other value is BAD_ID. */
  const plainId = x => typeof x === 'number' ? (isFinite(x) ? x : BAD) : typeof x === 'string' ? safeId(x) : BAD;
  /**
   * Make one event from the server safe to keep (in place; running it again changes nothing). Every id (agent, question, message,
   * checkpoint) is a plain id or SL.u.BAD_ID, so no id reaches markup, an attribute, a CSS variable or an object key as anything but a
   * plain word; t, seq and every count are numbers; an agent's state is one the page draws (else idle), a child's life one of its six
   * (else closed); "mgr", an older log's name of the main agent, is "main"; a page-local row (`local`, which carries markup the page made
   * itself) is never accepted from the server: it becomes a plain system row. Returns ev.
   */
  function clean(ev) {
    if (!ev || typeof ev !== 'object') return ev;
    ev.t = num(ev.t); if (ev.seq != null) ev.seq = num(ev.seq);
    /* the numeric fields are made plain, except for a tool's "out": that one is the call's one-line result (wire.Tool.Out), a
       string, while a use event's "out" is the output token count — so only a use event's is coerced to a number */
    NUM_FIELDS.forEach(k => { if (k === 'out' && ev.k === 'tool') return; if (ev[k] != null && typeof ev[k] !== 'number') ev[k] = num(ev[k]); });
    ID_FIELDS.forEach(k => { if (ev[k] != null && ev[k] !== '') { ev[k] = plainId(ev[k]); if (ev[k] === 'mgr') ev[k] = MAIN; } });
    ID_LISTS.forEach(k => { if (Array.isArray(ev[k])) ev[k] = ev[k].map(plainId).map(mainId); });
    if (ev.who === 'mgr') ev.who = MAIN;
    if (ev.q && typeof ev.q === 'object') { const q = ev.q; ['id', 'agent'].forEach(k => { if (q[k] != null && q[k] !== '') q[k] = mainId(safeId(q[k])); }); }
    if (ev.k === 'state' && !STATES.has(ev.s)) ev.s = 'idle';
    if (ev.k === 'agent' && !LIFE.has(ev.s)) ev.s = 'closed';
    if (ev.k === 'local' || ev.who === 'local' || ev.html != null) { if (ev.k === 'local') ev.k = 'sys'; if (ev.who === 'local') ev.who = 'sys'; ev.text = String(ev.text != null ? ev.text : ev.title || ''); delete ev.html; }
    return ev;
  }
  /** One roster entry from the server, made plain: its id and parent are plain ids, its depth a small number, its words strings. */
  const cleanAgent = r => {
    const o = r && typeof r === 'object' ? r : {}, id = mainId(safeId(String(o.id != null ? o.id : ''))) || BAD, pp = id === MAIN ? '' : mainId(safeId(String(o.parent || ''))), parent = id === MAIN ? '' : (pp && pp !== BAD ? pp : MAIN);
    return { id, parent, depth: id === MAIN ? 0 : Math.max(1, Math.min(32, Math.floor(num(o.depth)) || 1)), name: str(o.name, 64) || (id === MAIN ? '' : id), work: safeId(str(o.work, 32)) || '', model: str(o.model, 200),
      isolation: safeId(str(o.isolation, 16)) || '', external: !!o.external, spawn: num(o.spawn) };
  };
  /** A roster from the server, made plain, without a second entry for an id it already has; the main agent is always there, first. */
  function cleanRoster(list) {
    const seen = {}, out = (Array.isArray(list) ? list : []).filter(r => r && typeof r === 'object').map(cleanAgent).filter(r => r.id !== BAD && (seen[r.id] ? false : (seen[r.id] = true)));
    if (!seen[MAIN]) out.unshift(cleanAgent({ id: MAIN }));
    return out;
  }

  /** Build an empty model for a session roster (cleanRoster's entries, in tree order). The plan is sized by the first `plan` event. */
  function newModel(S, opts) {
    const m = { sid: S.id, t: 0, ver: 0, nid: 0, chat: !(opts && opts.noChat), ag: {}, order: [], q: null,
      plan: [], planEff: [], planMs: [], planText: null, verdict: '', verdictKind: '', left: [], goal: { state: S.meta.goalText ? 'active' : 'none' }, qs: [], anomalies: [], compactions: [], ncompactions: 0, nanom: 0, nloud: 0, ckpts: [],
      reqLog: [], flash: { t: -999, id: null }, lastReq: -9999, lastBreakT: -9999, streams: {}, diff: {}, rpm: 0, rpmHist: [], final: null, chan: { main: [] }, folded: {}, steps: 0, refused: 0, mem: 0,
      mids: {}, midOrder: [], ttl: 0, r429: 0, retries: 0, inflight: 0, queued: 0, turn: false, running: [] };
    cleanRoster(S.roster).forEach(r => addAgent(m, r));
    return m;
  }
  /** Add one roster entry to a model, or update the agent it names (its parent, name, work, model and isolation): used when the tree
   *  grows while the page watches. The order of m.order follows the roster's tree order as entries are added. */
  function addAgent(m, r) {
    if (!okId(r.id)) r = cleanAgent(r);
    const A0 = m.ag[r.id];
    if (A0) { Object.assign(A0, { parent: r.parent || A0.parent, depth: r.depth || A0.depth, name: r.name || A0.name, work: r.work || A0.work, model: r.model || A0.model, isolation: r.isolation || A0.isolation, external: !!r.external || A0.external }); if (r.spawn) A0.spawn = r.spawn; return A0; }
    const A = m.ag[r.id] = { id: r.id, parent: r.id === MAIN ? '' : (r.parent || MAIN), depth: r.id === MAIN ? 0 : (r.depth || 1), name: r.name || r.id, work: r.work || '', model: r.model || '', isolation: r.isolation || '', external: !!r.external, spawn: r.spawn || 0,
      state: 'idle', doing: r.id === MAIN ? 'waits for the first message' : 'not started', life: null, lifeT: 0, lastT: 0,
      rd: 0, un: 0, out: 0, wr: 0, cost: null, saved: null, layers: null, reqSince: null, down: null, calls: 0, ratios: [], rtimes: [], rcompact: [], pendingCompact: false, rmarks: [], nreq: 0, lastReq: -999, spawned: r.id === MAIN, stateT: 0 };
    m.order.push(r.id); if (!m.chan[chOf(r.id)]) m.chan[chOf(r.id)] = [];
    return A;
  }
  /** The agent an event names that the roster does not have yet (a roster frame can follow the events of a new child): a child of the
   *  main agent until the roster says where it sits. */
  const ensure = (m, id) => (!id || id === BAD ? null : m.ag[id] || addAgent(m, { id, parent: MAIN, depth: 1, name: id }));

  /** Push a transcript entry onto a channel of a model that has chat rows (the view model). */
  function push(m, ch, entry, ev) {
    if (!m.chat) return;
    const list = m.chan[ch] || (m.chan[ch] = []);
    entry.id = ++m.nid; if (entry.t == null) entry.t = ev.t; if (ev && ev.at && entry.at == null) entry.at = ev.at;
    if (ev && ev.mid && (entry.k === 'say' || entry.k === 'stream')) { entry.mid = ev.mid; if (!m.mids[ev.mid]) { m.mids[ev.mid] = []; m.midOrder.push(ev.mid); if (m.midOrder.length > MID_CAP) delete m.mids[m.midOrder.shift()]; } m.mids[ev.mid].push(entry); }
    list.push(entry);
    if (list.length > CHAN_CAP) { list.splice(0, 500); m.folded[ch] = (m.folded[ch] || 0) + 500; }
  }
  const chOf = id => (!id || id === MAIN ? 'main' : id);
  /** The child an Agent tool row starts ("spawn NAME (work)"): its name, or ''. */
  const spawnName = (name, arg) => { if (name !== 'Agent' || typeof arg !== 'string') return ''; const x = /^spawn\s+([A-Za-z0-9_.-]{1,64})/.exec(arg); return x ? x[1] : ''; };

  /** Apply one event to a model. Returns nothing; bumps m.ver. */
  function reduce(m, ev) {
    m.t = ev.t; m.ver++;
    const A = ev.id && ev.k !== 'interrupt' ? ensure(m, ev.id) : null;
    /* when each agent was last seen at work (its own events, or a line about it): the Agents tab lists the recently active first */
    const who = A ? A.id : ev.ag && ev.ag !== MAIN && m.ag[ev.ag] ? ev.ag : '';
    if (who && ev.t > (m.ag[who].lastT || 0)) m.ag[who].lastT = ev.t;
    switch (ev.k) {
      case 'say': {
        if (ev.who === 'you') push(m, 'main', { k: 'you', text: ev.text, t: ev.t, point: ev.point || 0 }, ev);
        else if (ev.who === 'sys') {
          push(m, 'main', { k: 'sys', glyph: ev.glyph || '◇', text: ev.text, plan: !!ev.plan, open: ev.open, origin: !!ev.origin, t: ev.t }, ev);
          /* a fork's origin says what its log carried from the session it was copied from: counted once, by the session that spent it */
          if (ev.origin && (ev.carried > 0 || ev.carriedList > 0)) m.carried = { cost: ev.carried > 0 ? ev.carried : 0, list: ev.carriedList > 0 ? ev.carriedList : 0, from: typeof ev.carriedFrom === 'string' ? ev.carriedFrom : '' };
          /* a rewind goes on from an earlier session: its id stays on the page through this one (a chain of rewinds, every id) */
          if (ev.origin && typeof ev.continues === 'string' && ev.continues) m.continues = (m.continues || []).concat(ev.continues);
        }
        else if (ev.who === 'main') push(m, 'main', { k: 'say', ag: 'main', text: ev.text, stream: ev.stream !== false, rate: ev.rate || 70, t: ev.t, done: !ev.mid }, ev);
        else if (ev.who === 'peer') push(m, 'main', { k: 'peer', peer: String(ev.peer || ''), name: String(ev.peerName || ev.peer || ''), reply: !!ev.reply, text: String(ev.text || ''), t: ev.t }, ev);
        break;
      }
      case 'sys': {
        /* a child's start ("started NAME (work, model) …", glyph +) is where its card stands in its parent's transcript */
        const about = ev.ag && ev.ag !== MAIN ? ensure(m, ev.ag) : null, start = !!about && (ev.glyph === '+' || /^started /.test(String(ev.text || '')));
        push(m, chOf(ev.ch), { k: 'sys', glyph: ev.glyph || '◇', text: ev.text, ag: ev.ag, open: ev.open, start, more: Array.isArray(ev.more) && ev.more.length ? ev.more : undefined, t: ev.t }, ev);
        break;
      }
      case 'local': push(m, 'main', { k: 'local', title: ev.title, html: ev.html, t: ev.t }, ev); break;
      /* the pictures a tool call returned (a read image, a screenshot), by their blob: only 64-character lowercase hex references,
   capped at 8. One helper for both the append path and the in-place completion, so neither can store what the other rejects. */
function callImages(ev) {
  if (!Array.isArray(ev.images)) return [];
  return ev.images.filter(r => typeof r === 'string' && /^[0-9a-f]{64}$/.test(r)).slice(0, 8);
}

case 'tool': {
        /* a call that started through the sink shows its row at once (running); its end updates that row in place by its call id, so a
           long call does not look like nothing is happening. Only a row with a call id can be updated: an end with no running row of
           the same id is a row of its own. */
        const live = ev.tid ? m.running.find(r => r.ag === (ev.id || MAIN) && r.tid === ev.tid) : null;
        let countedAtStart = false;
        if (live && !((m.chan[chOf(live.ag)] || []).includes(live.e))) {
          /* the running row's entry was trimmed from its channel (the channel keeps CHAN_CAP entries): the record in m.running is stale.
             The completion falls through and appends as an ordinary row, so its result still reaches the conversation. The call was
             already counted when it started, so the append path's count is skipped here: one call counts once. */
          m.running.splice(m.running.indexOf(live), 1);
          countedAtStart = true;
        } else if (live) {
          // the finished call updates the row it started with, in place: m.chan and the log keep that entry by reference, so
          // replacing the object would leave the transcript showing the running row with no output.
          const e = live.e, wasRefused = e.refused;
          /* the end of the call is counted where the append path counts it: a refusal, a memory note (once, if the start had it already) */
          if (ev.refused && !wasRefused) m.refused++;
          if (ev.mem && !live.mem) m.mem++;
          e.name = ev.name; e.arg = ev.arg; e.out = ev.out; e.ok = ev.ok !== false; e.refused = !!ev.refused; e.reason = ev.reason;
          e.file = ev.file; e.add = ev.add; e.del = ev.del; e.t = ev.t; e.tid = ev.tid; e.spawn = spawnName(ev.name, ev.arg);
          delete e.running;
          /* the pictures the call returned go through the same filter and cap as the append path (callImages): one helper, so
             the two paths cannot drift into storing a non-hex entry or an unbounded list */
          const imgs = callImages(ev);
          if (imgs.length) e.images = imgs;
          if (ev.mem) e.mem = ev.mem; if (ev.refused) e.ok = false;
          /* the revision counter says this entry changed; each log keeps its own last-drawn revision, so two logs holding the
             entry (a child's card and its pane) each redraw it once instead of the first clearing a shared flag for the other */
          e.rev = (e.rev || 0) + 1;
          m.running.splice(m.running.indexOf(live), 1);
          break;
        }
        if (!countedAtStart) { if (A) A.calls++; m.steps++; }
        const e = { k: 'tool', ag: ev.id, name: ev.name, arg: ev.arg, out: ev.out, ok: ev.ok !== false, refused: !!ev.refused, reason: ev.reason, file: ev.file, add: ev.add, del: ev.del, t: ev.t, tid: ev.tid || '', spawn: spawnName(ev.name, ev.arg) };
        if (ev.running && ev.tid) e.running = true; // the row of a call that started and not finished shows its running mark
        /* the pictures the call returned (a read image, a screenshot), by their blob: the conversation shows them under the row */
        const imgs = callImages(ev);
        if (imgs.length) e.images = imgs;
        if (ev.refused) { m.refused++; e.ok = false; }
        if (ev.mem) m.mem++;   // the memory tool saved or removed a note: the Memory page counts it until it is opened
        push(m, chOf(ev.id), e, ev);
        if (ev.running && ev.tid) m.running.push({ ag: ev.id || MAIN, tid: ev.tid, e, mem: !!ev.mem });
        break;
      }
      case 'state': {
        if (!A) break;
        A.state = ev.s; A.doing = ev.doing != null ? ev.doing : A.doing; A.spawned = true; A.stateT = ev.t; A.reqSince = typeof ev.reqSince === 'number' ? ev.reqSince : null;
        /* its provider does not answer, and the request is sent again: what it does, since when, the next try, the attempts that failed */
        A.down = ev.down && typeof ev.down === 'object' ? { why: str(ev.down.why, 80), since: num(ev.down.since), next: num(ev.down.next), n: num(ev.down.n) } : null;
        delete m.streams[ev.id];
        break;
      }
      case 'agent': {   /* each agent event is the whole record of a child's life: a field it omits is empty, never "as before" */
        if (!A || A.id === MAIN) break;
        const g = ev.merge && typeof ev.merge === 'object' ? ev.merge : null, list = (x, n) => Array.isArray(x) ? x.slice(0, n).map(v => str(v, 400)) : [];
        A.spawned = true; if (!A.life || A.life.s !== ev.s) A.lifeT = ev.t;   /* when its state last changed: a merge reported after a turn's end is no change */
        A.life = { s: ev.s, turns: ev.turns || 0, stop: str(ev.stop, 60), error: str(ev.error, 300), report: str(ev.report, 2000), brief: str(ev.brief, 300), prompt: str(ev.prompt, 600), worktree: str(ev.worktree, 400), commit: str(ev.commit, 64),
          merge: g ? { into: mainId(safeId(str(g.into, 64))), at: num(g.at), applied: list(g.applied, 64), files: num(g.files), conflicts: list(g.conflicts, 64), conflicted: num(g.conflicted), error: str(g.error, 300) } : null };
        break;
      }
      case 'plan': {
        if (Array.isArray(ev.steps)) {
          m.planText = ev.steps.map(String); m.plan = ev.steps.map((_, i) => SL.u.own(PLAN_ST, (ev.st || [])[i]) || 'pending');
          /* each step's estimate (hours, 0 for none) and the milestone it serves: what the goal's progress is weighed by (calc.plan) */
          m.planEff = ev.steps.map((_, i) => { const e = Array.isArray(ev.eff) ? +ev.eff[i] : 0; return isFinite(e) && e > 0 ? Math.min(e, 200) : 0; });
          m.planMs = ev.steps.map((_, i) => Array.isArray(ev.mile) && typeof ev.mile[i] === 'string' ? ev.mile[i] : '');
        }
        break;
      }
      case 'verdict': m.verdict = ev.text || ''; m.verdictKind = ev.kind || ''; m.left = Array.isArray(ev.left) ? ev.left.slice() : []; break;   /* the whole verdict: what it omits is empty */
      case 'req': {
        if (!A) break;
        A.rcompact.push(!!A.pendingCompact); A.pendingCompact = false; capList(A.rcompact, RATIO_CAP); A.rtimes.push(ev.t); capList(A.rtimes, RATIO_CAP); A.ratios.push(ev.ratio); capList(A.ratios, RATIO_CAP); A.nreq++; A.lastReq = ev.t;
        A.rmarks.push(ev.mark === 'epoch' || ev.mark === 'rebase' ? ev.mark : ''); capList(A.rmarks, RATIO_CAP);   /* what came before the request: a new shared prefix, thinking dropped */
        if (!ev.hist) {
          const p = ev.p || Math.round((A.rd + A.un) / Math.max(1, A.nreq - 1)) || 1200;
          const rd = Math.round(p * ev.ratio); A.rd += rd; A.un += Math.round(p) - rd; A.out += ev.o || 0;
          m.lastReq = ev.t; m.reqLog.push({ t: ev.t, id: ev.id, ratio: ev.ratio }); if (m.reqLog.length > 200) m.reqLog.shift();
        }
        break;
      }
      case 'use': if (A) { A.rd = ev.rd; A.un = ev.un; A.out = ev.out; if (ev.wr != null) A.wr = ev.wr; if (typeof ev.cost === 'number') A.cost = ev.cost; if (typeof ev.saved === 'number') A.saved = ev.saved; A.savedPartial = !!ev.savedPartial; A.unpriced = typeof ev.unpriced === 'number' ? ev.unpriced : 0; A.list = typeof ev.list === 'number' && isFinite(ev.list) && ev.list > 0 ? ev.list : 0; A.onPlan = !!ev.plan; } break;
      case 'warm': m.lastReq = ev.t; m.ttl = ev.ttl || 0; break;
      case 'gov': m.rpm = ev.rpm; m.rpmHist.push({ t: ev.t, rpm: ev.rpm }); if (m.rpmHist.length > 60) m.rpmHist.shift(); if (ev.r429 != null) m.r429 = ev.r429; if (ev.retries != null) m.retries = ev.retries; break;
      case 'ckpt': {   /* the same id updates in place (its file set grows while it is current) */
        const id = ev.cid, old = m.ckpts.find(c => c.id === id);
        const c = { id, ts: ev.ts, files: ev.files, note: ev.note, skipped: !!ev.skipped, safety: !!ev.safety, at: ev.at, agents: ev.agents || [], add: ev.add || 0, del: ev.del || 0 };
        if (old) Object.assign(old, c); else m.ckpts.unshift(c);
        break;
      }
      case 'ask': {
        const q = Object.assign({}, ev.q, { t0: ev.t, answered: null, choice: null }); m.qs.push(q); m.q = m.qs.find(x => !x.answered) || null;
        push(m, chOf(q.agent), { k: 'ask', ag: q.agent, q, t: ev.t }, ev);
        break;
      }
      case 'answer': {
        const q = m.qs.find(x => x.id === ev.qid);
        if (q) { q.answered = ev.choice; q.tAns = ev.t; q.note = ev.note; q.by = ev.by; }
        if (m.qs.length > QS_CAP) { let drop = m.qs.length - QS_CAP; m.qs = m.qs.filter(x => !(x.answered && drop > 0 && drop-- > 0)); }   /* the oldest answered ones go; an open one never */
        m.q = m.qs.find(x => !x.answered) || null;
        /* a question the person answered, or one that closed without an answer (canceled, timed out, the session closed, no page open): a quiet row */
        if (q) push(m, 'main', ev.by && ev.by !== 'you' ? { k: 'sys', glyph: '⊘', text: 'refused without an answer (' + (SL.u.own(BY_WORD, ev.by) || 'closed') + '): ' + q.agent + ': ' + SL.u.clip1(q.cmd, 200), ag: q.agent, t: ev.t }
          : { k: 'sys', glyph: '❯', text: 'you answered ' + ev.choice + ' to ' + q.agent + ': ' + SL.u.clip1(q.cmd, 200), ag: q.agent, t: ev.t }, ev);
        break;
      }
      case 'break': {
        /* a quiet break (the endpoint's own miss that the terminal would not say without /verbose: wire.Break.Quiet) is kept for the Cache
           page and the rows /verbose shows, and leaves the flash and the count alone */
        const quiet = !!ev.quiet, row = { k: 'break', ag: ev.id, kind: ev.kind, read: ev.read, expected: ev.expected, why: ev.why, layer: ev.layer || '', missUsd: ev.missUsd, quiet, t: ev.t };
        m.anomalies.push({ t: ev.t, id: ev.id, kind: ev.kind, read: ev.read, expected: ev.expected, why: ev.why, layer: ev.layer || '', missUsd: ev.missUsd, quiet }); capList(m.anomalies, ANOM_CAP); m.nanom++; if (!quiet) m.nloud++;
        if (!quiet) { m.flash = { t: ev.t, id: ev.id, kind: ev.kind, layer: ev.layer || '' }; m.lastBreakT = ev.t; }
        push(m, chOf(ev.id), row, ev);
        break;
      }
      case 'compact': {
        /* when the planner decided (a cold cache makes the rewrite free) and how the thread was folded; both are '' when the server does not say,
           and a compaction nobody planned (an emergency one, one a person asked for) has no moment: the page then states no price */
        const moment = ev.moment === 'cold' || ev.moment === 'warm' ? ev.moment : '', mode = ev.mode === 'fork' || ev.mode === 'mask' || ev.mode === 'emergency' ? ev.mode : '';
        const fallback = ev.fallback === true; /* the compactor's patch could not be used: the harness folded the thread itself */
        /* hit_worth rides along when the server says it (a cold rewrite too small to matter: compactNote stays quiet about it); when the field
           is absent it is left out of both outputs, so an older event keeps its behaviour */
        const worth = typeof ev.hit_worth === 'boolean' ? { hit_worth: ev.hit_worth } : {};
        if (A) A.pendingCompact = true; m.ncompactions++; m.compactions.push(Object.assign({ t: ev.t, id: ev.id, from: ev.from, to: ev.to, pct: ev.pct, moment, mode, fallback }, worth)); capList(m.compactions, COMPACT_CAP);
        const summary = typeof ev.summary === 'string' ? ev.summary : ''; /* the compactor's summary of where the work stands */
        push(m, chOf(ev.id), Object.assign({ k: 'compact', ag: ev.id, from: ev.from, to: ev.to, pct: ev.pct, moment, mode, fallback, summary, step: typeof ev.step === 'string' ? ev.step : '', t: ev.t }, worth), ev);
        break;
      }
      case 'stream': {   /* a child's prose (its card's transcript), a file being written by any agent (code), or any agent's reasoning (think) */
        if (ev.think) { push(m, chOf(ev.id), { k: 'stream', think: true, ag: ev.id, text: ev.text, done: !ev.mid, t: ev.t }, ev); break; }   /* not the child's prose: its stream record stays */
        m.streams[ev.id] = { t0: ev.t, text: ev.text, rate: ev.rate, code: !!ev.code, mid: ev.mid, file: ev.file, done: !ev.mid };
        push(m, chOf(ev.id), { k: 'stream', ag: ev.id, text: ev.text, rate: ev.rate, code: !!ev.code, file: typeof ev.file === 'string' ? ev.file : '', t: ev.t }, ev);
        break;
      }
      case 'diff': if (typeof ev.file === 'string' && !(ev.file in Object.prototype)) m.diff[ev.file] = ev; break;
      case 'goal': m.goal = { state: ev.s, loop: !!ev.loop, objective: ev.objective || '', turns: ev.turns || 0, max: ev.max || 0, paused: ev.paused || '', reason: ev.reason || '', spec: ev.spec || '', rubric: ev.rubric || '', milestones: Array.isArray(ev.milestones) ? ev.milestones.map(x => ({ id: x.id || '', text: x.text || '', met: !!x.met, evidence: x.evidence || '' })) : [] }; break;   /* the whole goal: what it omits is empty */
      case 'final': {   /* the turn's own line: how long it ran (when its start is known) and the tool calls of every agent (steps), since its start or the turn before */
        /* the spend is the session's when the turn ended, as the terminal's line says it: drawn later (a reload, a scroll back) from the
           totals of then, not of now; a stream that sends the figures after its turns (a history) leaves it out, for the totals of now */
        /* the server says what was spent when the turn ended (wire.Final.Spent), which holds for a log whose figures come after its turns */
        const tot = calc.totals(m), sv = ev.spent && typeof ev.spent.cost === 'number' ? ev.spent : null;
        const spent = sv ? { cost: sv.cost, list: +sv.list || 0, plan: !!sv.plan, prompt: tot.prompt, pct: tot.pct } : SL.u.spendOf(tot) > 0 ? { cost: tot.cost, list: tot.list, plan: tot.plan, prompt: tot.prompt, pct: tot.pct } : null;
        push(m, 'main', { k: 'final', t: ev.t, dur: m.turnStart != null ? Math.max(0, ev.t - m.turnStart) : null, steps: m.steps - (m.turnSteps || 0), spent }, ev);
        m.final = { t: ev.t, steps: m.steps }; m.turn = false; m.turnSteps = m.steps;
        break;
      }
      case 'steer': push(m, 'main', { k: 'steer', to: ev.to, text: ev.text, quiet: !!ev.quiet, t: ev.t }, ev); break;
      case 'interrupt': push(m, 'main', { k: 'sys', glyph: '⏹', text: 'you interrupted the turn' + (m.goal && m.goal.state === 'active' ? '; the goal is paused' : ''), t: ev.t }, ev); break;
      case 'refuse': {
        m.refused++;
        push(m, chOf(ev.id), { k: 'tool', ag: ev.id, name: ev.name, arg: ev.arg, out: '', ok: false, refused: true, reason: ev.reason, t: ev.t, spawn: '' }, ev);
        break;
      }
      case 'more': {   /* a streaming message grows: every copy of it and the agent's stream record; the child streaming it is at work */
        const list = m.mids[ev.mid];
        /* ta: when the latest piece came, and la: the length before it, which the typing catches up with (ui.typed) */
        if (list) list.forEach(e => { if (ev.text) { e.la = e.text.length; e.text += ev.text; e.ta = ev.t; } if (ev.end) e.done = true; });
        Object.keys(m.streams).forEach(id => { const s = m.streams[id]; if (s.mid === ev.mid) { if (ev.text) { s.la = s.text.length; s.text += ev.text; s.ta = ev.t; } if (ev.end) s.done = true; if (id !== MAIN && m.ag[id] && ev.t > (m.ag[id].lastT || 0)) m.ag[id].lastT = ev.t; } });
        if (ev.end) delete m.mids[ev.mid];   /* an ended message takes no more text: its index is let go */
        break;
      }
      case 'turn': if (ev.s === 'start') { m.final = null; m.turn = true; m.turnStart = ev.t; m.turnSteps = m.steps; } else if (ev.s === 'end') m.turn = false; break;
      case 'layers': if (A && Array.isArray(ev.toks)) A.layers = ev.toks.slice(0, 6); break;
      case 'tally': {   /* a keyframe's: the anomalies and compactions before the ones it carries (numbers to add, never totals) */
        const n = x => typeof x === 'number' && isFinite(x) && x > 0 ? Math.floor(x) : 0;
        m.nanom += n(ev.breaks); m.nloud += n(ev.loud); m.ncompactions += n(ev.compacts);
        break;
      }
      default: break;
    }
  }

  /** Reduce events [from, to) of a log into m. */
  function reduceRange(m, log, from, to) { for (let i = from; i < to; i++) reduce(m, log[i]); }

  /* ---------------- the tree ---------------- */
  /** The children of agent id, in the order the roster lists them (the order they started). */
  const children = (m, id) => m.order.filter(k => k !== MAIN && m.ag[k].parent === id);
  /** Every agent below id, depth first (the roster's tree order). */
  function below(m, id) { const out = []; const walk = p => children(m, p).forEach(c => { out.push(c); walk(c); }); walk(id); return out; }
  /** What a child is now, in one word the cards and the panel share: queued, running, waiting (it asks you), idle (its turn ended well),
   *  failed, cancelled or closed. A child with no agent event yet is queued while it was never seen at work, else running. */
  function lifeOf(A, m) {
    if (!A) return 'closed';
    if (A.id === MAIN) return m && turnBusy(m) ? (A.state === 'ask' ? 'waiting' : 'running') : 'idle';
    const s = A.life ? A.life.s : (A.spawned ? 'running' : 'queued');
    if (s === 'running' && A.state === 'ask') return 'waiting';
    return s;
  }
  const turnBusy = m => !!m.turn || (!m.final && m.goal.state === 'active' && m.order.some(id => ['think', 'tool', 'edit', 'ask'].includes(m.ag[id].state)));

  /* ---------------- derived numbers: the only place tokens become percentages and dollars ---------------- */
  const calc = {
    /** How far the goal plan is, weighed as the server weighs it (internal/plan Progress): each step by its estimate (a step
     *  without one by the mean of those with one, or 1 when none has), a done step counted open while the judge has ruled its
     *  milestone unmet (claimed), and a share of the mean for each open milestone no step names (missing). Returns
     *  {done, claimed, total, pct, hours, missing, w: [weight of each step], unmet: [whether each step's milestone was ruled unmet]}. */
    plan(m) {
      const st = m.plan || [], eff = m.planEff || [], msOf = m.planMs || [], ms = (m.goal && m.goal.milestones) || [];
      const given = eff.filter(e => e > 0), mean = given.length ? given.reduce((a, b) => a + b, 0) / given.length : 1;
      const ruled = !!(m.verdictKind && m.verdictKind !== 'checking') || ms.some(x => x.met), met = {};
      ms.forEach(x => { met[x.id] = !!x.met; });
      const r = { done: 0, claimed: 0, total: 0, pct: 0, hours: given.length > 0, missing: [], w: [], unmet: [] }, named = {};
      st.forEach((s, i) => {
        const w = eff[i] > 0 ? eff[i] : mean, id = msOf[i] || '', unmet = !!id && ruled && id in met && !met[id];
        r.w.push(w); r.unmet.push(unmet); r.total += w; named[id] = true;
        if (s === 'done') { if (unmet) r.claimed += w; else r.done += w; }
      });
      ms.forEach(x => { if (!named[x.id] && !x.met) { r.missing.push(x.id); r.total += mean; } });
      if (r.total > 0) r.pct = r.done === r.total ? 100 : Math.floor(100 * r.done / r.total);
      return r;
    },
    /** {prompt, read, un, out, hit (0..1), pct (rounded %), cost, saved, list, plan} for one agent. cost is what was billed; list what a
     *  subscription plan covered at the API list price, and plan whether there was any (SL.u.fmtSpend shows the two together). */
    agent(a) {
      const pr = priceOf(a.id), prompt = a.rd + a.un, hit = prompt > 0 ? a.rd / prompt : 0;
      const cost = typeof a.cost === 'number' ? a.cost : (a.un * pr.in + a.rd * pr.cached + a.out * pr.out) / 1e6, saved = typeof a.saved === 'number' ? a.saved : a.rd * (pr.in - pr.cached) / 1e6;
      return { prompt, read: a.rd, un: a.un, out: a.out, wr: a.wr || 0, hit, pct: Math.round(hit * 100), cost, saved, savedPartial: !!a.savedPartial, unpriced: a.unpriced || 0, list: a.list || 0, plan: !!a.onPlan };
    },
    /** What an agent and every agent below it cost, together ({cost, list, plan} as fmtSpend reads it). */
    subtree(m, id) {
      const t = { cost: 0, list: 0, plan: false };
      [id].concat(below(m, id)).forEach(k => { const A = m.ag[k]; if (!A) return; const c = calc.agent(A); t.cost += c.cost; t.list += c.list; if (c.plan) t.plan = true; });
      return t;
    },
    /** What a fork's figures carry from the session it was copied from, as spendOf reads it with plan the plan of the totals t ({cost,
     *  list, plan}; zero for a session that is no fork). */
    carried(m, t) { const c = m && m.carried; return { cost: c ? c.cost : 0, list: c ? c.list : 0, plan: !!(t && t.plan) }; },
    /** What the sessions of the page spent together, each dollar once: a fork counts from the point it was copied at while its source
     *  runs on the page and counts what came before, the session a rewind of the source goes on in included (it runs the same log up
     *  to its point; a rewind to before the fork's point leaves the spend between the two uncounted); a fork whose source was closed
     *  counts all it has, since no session of the page counts that part any more. Each against its own budget. Returns {spent, plans, cap, carried} (carried: the part of the
     *  sessions' own figures that a fork carried, left out of spent). */
    pageSpend(list) {
      let spent = 0, cap = 0, plans = false, carried = 0;
      const running = new Set(list.map(S => S.sid || (S.meta && S.meta.sid)).concat(...list.map(S => (S.wm && S.wm.continues) || [])).filter(Boolean));
      const counted = S => { const k = S.wm && S.wm.carried; return !!k && (!k.from || running.has(k.from)); };
      list.forEach(S => { const t = calc.totals(S.wm), own = SL.u.spendOf(t), c = counted(S) ? Math.min(own, SL.u.spendOf(calc.carried(S.wm, t))) : 0; spent += own - c; carried += c; if (t.plan) plans = true; cap += S.meta.budget || 0; });
      return { spent, plans, cap, carried };
    },
    /** Totals over every agent of a model, the main agent included. */
    totals(m) {
      const t = { prompt: 0, read: 0, un: 0, out: 0, wr: 0, cost: 0, saved: 0, calls: 0, savedPartial: false, unpriced: 0, list: 0, plan: false };
      m.order.forEach(id => { const c = calc.agent(m.ag[id]); t.prompt += c.prompt; t.read += c.read; t.un += c.un; t.out += c.out; t.wr += c.wr; t.cost += c.cost; t.saved += c.saved; t.calls += m.ag[id].calls; if (c.savedPartial) t.savedPartial = true; t.unpriced += c.unpriced; t.list += c.list; if (c.plan) t.plan = true; });
      t.hit = t.prompt > 0 ? t.read / t.prompt : 0; t.pct = Math.round(t.hit * 100); t.hit1 = Math.round(t.hit * 1000) / 10;
      return t;
    },
    /** What a compaction (a row of the conversation, an entry of m.compactions) says about its moment, in the terminal's words: the
     *  cache rewritten while cold costs nothing extra (short: the conversation's row; long: the Cache page's note), at a warm moment it is a
     *  declared, priced rebase. A cold moment whose previous cache hit was too small to matter (hit_worth false) says how the thread was
     *  folded instead: claiming a free rewrite of a 2% cache is noise. A compaction that no plan preceded has no moment and so no price:
     *  it says how it was made ("emergency compaction", as the terminal's feed does), or nothing when the server did not say. Only the
     *  words of this table are ever returned. */
    compactNote(c, long) {
      if (c && c.moment === 'cold' && c.hit_worth !== false) return long ? 'the cache was cold, so the rewrite cost nothing extra' : 'cache rewritten while cold: free';
      if (c && c.moment === 'warm') return long ? 'the cache was warm: a declared, priced rebase' : 'a declared, priced rebase';
      return c && (c.mode === 'fork' || c.mode === 'mask' || c.mode === 'emergency') ? c.mode + ' compaction' : '';
    },
    /** Seconds of warm cache left on the shared prefix at view time vt (negative = cold). */
    warmLeft(m, vt) { return m.lastReq < -9000 ? 0 : (m.ttl || 25) - (vt - m.lastReq); },
    /** The child agents of the tree, in tree order. */
    children(m) { return m.order.filter(id => id !== MAIN); },
    /** Child agents at work now (running, or asking you). */
    active(m) { return calc.children(m).filter(id => { const s = lifeOf(m.ag[id], m); return s === 'running' || s === 'waiting'; }).length; },
    /** Child agents that have started (any agent event, or a state). */
    started(m) { return calc.children(m).filter(id => m.ag[id].spawned).length; },
    /** Is a turn running (the main agent is working, or the goal is active with an agent at work)? */
    turnRunning(m) { return turnBusy(m) || (!m.final && m.goal.state === 'active' && calc.active(m) > 0); },
    openQuestion(m) { return m.qs.find(q => !q.answered) || null; },
    waiting(m) { return m.qs.filter(q => !q.answered).length; },
    /** The counts a screen shows, never the length of a bounded list: anomalies (all of them, and the loud ones a person is told of) and
     *  compactions. kept says how many of each the model's lists hold, so that a screen can say it shows the latest N. */
    counts(m) {
      return { anomalies: m.nanom, loud: m.nloud, compactions: m.ncompactions, kept: { anomalies: m.anomalies.length, compactions: m.compactions.length } };
    },
  };

  /** Plan step states of the server (internal/plan) as the plan box draws them. */
  const PLAN_ST = { pending: 'pending', doing: 'act', act: 'act', done: 'done', verify: 'verify', edit: 'edit', ask: 'ask', queued: 'queued' };
  /** Why a question closed without the person's answer (`by`), in the words of its transcript row. */
  const BY_WORD = { timeout: 'nobody answered in time', canceled: 'canceled', closed: 'the session closed', nobody: 'no page was open' };
  SL.model = { MAIN, newModel, addAgent, reduce, reduceRange, CHAN_CAP, clean, cleanRoster, children, below, lifeOf, spawnName };
  SL.calc = calc;
})(SL);
