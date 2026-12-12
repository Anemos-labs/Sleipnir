/* 60-actions.js: SL.act (every action a person can take) and SL.settings (per-viewer settings). SL.G, the state shared by every
 * session, is built by 11-data-live.js.
 *
 * Rule: panels render from state; they never change it. Every action has the name, arguments and synchronous result of the same
 * action of the reference page: it runs the same checks (same `why` texts) and returns {ok: false, why} when one fails; otherwise
 * it sends the request and returns {ok: true, done} at once, where `done` is the promise of the API result. The effect on the
 * screen comes from the events and the meta the server sends back, never from a local insertion; a refused request becomes a
 * toast with the server's sentence ('warm' for a 409, 'err' otherwise). The only exceptions are UI-local state (settings, the
 * favourite star, the reviewed mark) and the line the composer shows as queued while the request is on its way. */
(function (SL) {
  'use strict';
  const U = SL.u, D = SL.D, G = SL.G, { fmtUsd } = U;
  const ACT = {};
  const api = () => SL.api;

  /* ---------------- per-viewer settings (localStorage is a convenience: the page works without it) ---------------- */
  const settings = SL.settings = {
    theme: 'auto',            // 'auto' (follow the system) | 'light' | 'dark'
    motion: 'auto',           // 'auto' (follow the system) | 'reduce' | 'full'
    density: 'comfortable',   // 'comfortable' | 'compact'
    cache: 'quiet',           // 'quiet' (the default: no savings figures, no hit-% on cards, a small warm clock) | 'full' (every cache figure)
    title: 'auto',            // the tab title badge: 'auto' (the server's default), 'on' or 'off'
    notify: 'off',            // a browser notification of a question that waits: 'off' (the default) or 'on' (the browser's permission given)
    notifyAfter: '30',        // ... once it has waited this many seconds while the page is out of sight
    ver: 0,
    load() { try { const o = JSON.parse(localStorage.getItem('sleipnir.web.settings') || '{}'); ['theme', 'motion', 'density', 'cache', 'title', 'notify', 'notifyAfter'].forEach(k => { if (typeof o[k] === 'string') settings[k] = o[k]; }); } catch (e) { /* no storage: defaults */ } },
    save() { try { localStorage.setItem('sleipnir.web.settings', JSON.stringify({ theme: settings.theme, motion: settings.motion, density: settings.density, cache: settings.cache, title: settings.title, notify: settings.notify, notifyAfter: settings.notifyAfter })); } catch (e) { /* ignore */ } },
  };
  const OK = (v, list) => list.includes(v);

  const act = (name, fn) => { ACT[name] = function () { const r = fn.apply(null, arguments); SL.bus.emit('action', { name, args: Array.prototype.slice.call(arguments) }); return r; }; };
  const ses = sid => sid ? SL.sessions.get(sid) : SL.sessions.active;
  const toast = (t, k) => { if (SL.ui && SL.ui.toast) SL.ui.toast(t, k); };
  /** The failure of a request, shown as the server said it; a 409 is the state not allowing it now. */
  const fail = r => { if (!r || r.ok || r.code === 'aborted' || r.code === 'confirm_required') return; toast(r.message, r.status === 409 ? 'warm' : 'err'); };
  /** Is r the answer of a tab that is still starting (409 busy: "the session is starting")? */
  const starting = r => !!r && r.status === 409 && r.code === 'busy' && /is starting/.test(String(r.message || ''));
  /** The waits before a request refused by a starting tab is sent again: 0.5, 1, 2, 4, then every 5 s, for at most two minutes. */
  const START_WAITS = [500, 1000, 2000, 4000], START_EVERY = 5000, START_MAX = 120000;
  /**
   * Make a request (mk() returns its promise) and, while the tab answers that it is still starting, make it again after a growing wait,
   * up to START_MAX: a first goal or a line typed into a tab that has just been created waits for it instead of failing. Resolves the
   * last answer.
   */
  function whenStarted(mk) {
    const t0 = Date.now();
    const go = n => mk().then(r => { if (!starting(r) || Date.now() - t0 >= START_MAX) return r; const w = n < START_WAITS.length ? START_WAITS[n] : START_EVERY; return new Promise(res => setTimeout(res, w)).then(() => go(n + 1)); });
    return go(0);
  }
  SL.whenStarted = whenStarted;
  /** The longest goal the server takes, in characters (hello.limits.maxGoal). */
  const goalMax = () => (SL.live && SL.live.hello && SL.live.hello.limits && SL.live.hello.limits.maxGoal) || 32000;
  SL.goalMax = goalMax;
  /** Send a request; failures toast. onOk(data) runs on success. Returns {ok: true, done}. */
  const send = (p, onOk, onFail) => ({ ok: true, done: p.then(r => { if (r.ok) { if (onOk) onOk(r.data, r); } else if (!onFail || onFail(r) !== true) fail(r); return r; }) });
  const tab = S => api().tab(S.id);
  /** A session that takes actions: a live tab (not the empty placeholder, not a recorded session opened read-only). */
  const why = S => !S ? 'no session' : S.placeholder ? 'start a session first: + New' : S.recorded ? 'a recorded session is read-only: resume it to act on it' : '';
  const refuse = S => ({ ok: false, why: why(S) });

  /* ---------------- settings actions ---------------- */
  /** The colour theme of the page: auto follows the system's light or dark setting (ui.applyTheme puts it on the document). */
  act('setTheme', v => { if (OK(v, ['auto', 'light', 'dark'])) { settings.theme = v; settings.ver++; settings.save(); if (SL.ui && SL.ui.applyTheme) SL.ui.applyTheme(); SL.bus.emit('theme'); } });
  act('setMotion', v => { if (OK(v, ['auto', 'reduce', 'full'])) { settings.motion = v; settings.ver++; SL.bus.emit('motion'); settings.save(); } });
  act('setCache', v => { if (OK(v, ['quiet', 'full'])) { settings.cache = v; settings.ver++; document.body.classList.toggle('cq', v === 'quiet'); settings.save(); SL.bus.emit('cache-detail', v); } });
  act('setDensity', v => { if (OK(v, ['comfortable', 'compact'])) { settings.density = v; settings.ver++; document.body.classList.toggle('compact', v === 'compact'); settings.save(); } });
  /** The notification of a waiting question: on or off, and after how many seconds (5 to 3600). Turning it on asks the browser first:
   *  SL.ui.approvals.setNotify does that from the click, then calls this. */
  act('setNotify', (v, after) => { if (OK(v, ['on', 'off'])) settings.notify = v; if (after != null) { const n = parseInt(after, 10); if (n >= 5 && n <= 3600) settings.notifyAfter = String(n); } settings.ver++; settings.save(); });
  act('setTitleBadge', v => { if (OK(v, ['auto', 'on', 'off'])) { settings.title = v; settings.ver++; settings.save(); SL.bus.emit('title-badge'); } });

  /* ---------------- per-session actions ---------------- */
  const CYCLE = ['default', 'accept-edits', 'plan'];
  act('setMode', (mode, opt, sid) => {
    const S = ses(sid), m = D.modes.find(x => x.id === mode); if (!S || !m) return { ok: false, why: 'unknown mode ' + mode + '; use ' + D.modes.map(x => x.id).join(', ').replace(/, ([^,]*)$/, ' or $1') }; if (why(S)) return refuse(S);
    if (m.danger && !(opt && opt.confirm === mode)) return { ok: false, why: mode + ' is set only by typing its name to confirm' };
    return send(api().post(tab(S) + '/mode', { mode }, m.danger ? { confirm: 'mode:' + mode + ':' + S.id } : undefined));
  });
  /** shift+tab: default → accept-edits → plan → default. Never bypass, never yolo; from either of those it returns to default. */
  act('cycleMode', sid => { const S = ses(sid); if (!S) return; const i = CYCLE.indexOf(S.meta.mode), nx = CYCLE[(i + 1) % CYCLE.length]; return ACT.setMode(i < 0 ? 'default' : nx, null, sid); });
  act('setModel', (ref, sid, now) => { const S = ses(sid); if (!S) return { ok: false }; if (why(S)) return refuse(S); return send(api().post(tab(S) + '/model', now ? { ref, now: true } : { ref })); });
  /** several models at once (role → model; `default` is the session's own): one request, so the session starts again once for them all */
  act('setModels', (roles, sid) => { const S = ses(sid); if (!S) return { ok: false }; if (!roles || !Object.keys(roles).length) return { ok: false, why: 'no model change to apply' }; if (why(S)) return refuse(S); return send(api().post(tab(S) + '/model', { roles })); });
  act('setRoleModel', (role, ref, sid) => { const S = ses(sid); if (!S) return { ok: false }; if (role === 'default' || role === 'main') return ACT.setModel(ref, sid); if (why(S)) return refuse(S); return send(api().post(tab(S) + '/model', { ref, role })); });
  act('setEffort', (lv, sid) => { const S = ses(sid); if (!S) return { ok: false }; if (why(S)) return refuse(S); return send(api().post(tab(S) + '/effort', { level: lv })); });
  act('setBudget', (usd, sid) => {
    const S = ses(sid); if (!S) return { ok: false }; const v = usd === 'off' || usd === null || usd === 0 ? 0 : parseFloat(usd); if (isNaN(v) || v < 0) return { ok: false, why: 'a budget is a number of dollars, or off' };
    if (why(S)) return refuse(S);
    return send(api().post(tab(S) + '/budget', v ? { usd: v } : { off: true }));
  });
  const launch = (S, patch) => why(S) ? refuse(S) : send(api().patch(tab(S) + '/launch', patch));
      /** The delegation policy of the session's next start (wire.AgentPolicy; null goes back to the configuration's). */
  act('setAgents', (policy, sid) => { const S = ses(sid); if (S) return launch(S, { agents: policy }); });
  /** The git mode of the session's next start (--git: local, fork, github). */
  act('setGit', (mode, sid) => { const S = ses(sid); if (S && OK(mode, ['local', 'fork', 'github'])) return launch(S, { git: mode }); });
  /** How the session runs from its next start (wire.LaunchPatch): compactAt, noMemory, sandbox, sandboxNetwork, frontier, frontierAccess, frontierCalls. */
  act('setLaunch', (patch, sid) => { const S = ses(sid), keys = ['compactAt', 'noMemory', 'sandbox', 'sandboxNetwork', 'frontier', 'frontierAccess', 'frontierCalls'];
    if (!S || !patch || !Object.keys(patch).length || Object.keys(patch).some(k => !keys.includes(k))) return { ok: false, why: 'nothing to apply' }; return launch(S, patch); });
  act('setFlag', (flag, on, sid) => { const S = ses(sid); if (S && OK(flag, ['noMcp', 'trustProject'])) return launch(S, { [flag]: !!on }); });
  /* rules: effect allow | deny | ask; the origin is shown on the Permissions page */
  act('allowRule', (rule, origin, sid) => addRule(ses(sid), 'allow', rule, origin || 'this session'));
  act('denyRule', (rule, origin, sid) => addRule(ses(sid), 'deny', rule, origin || 'this session'));
  act('askRule', (rule, origin, sid) => addRule(ses(sid), 'ask', rule, origin || 'this session'));
  function addRule(S, effect, rule, origin) {
    if (!S) return { ok: false }; rule = String(rule || '').trim(); if (!rule) return { ok: false, why: 'a rule needs text, e.g. tests or Bash(go test:*)' };
    if (why(S)) return refuse(S);
    const r = send(api().post(tab(S) + '/rules', { effect, rule, origin })); r.added = rule === 'tests' ? (D.testsPreset.length || 1) : 1; return r;
  }
  act('removeRule', (rule, sid) => { const S = ses(sid); if (!S) return { ok: false }; if (why(S)) return refuse(S); return send(api().post(tab(S) + '/rules/remove', { rule })); });

  /* goals */
  /** A goal action; the server says when it waits to run (queued: set and resume as the tab's next item, pause and clear while a turn
   *  stops), and the page says so. */
  const goal = (S, body) => send(whenStarted(() => api().post(tab(S) + '/goal', body)), d => { if (d && d.queued) toast(body.action === 'set' || body.action === 'resume' ? 'the goal runs as the next item of ' + S.name : 'the goal is ' + (body.action === 'pause' ? 'paused' : 'cleared') + ' once the running turn stops', 'quiet'); });
  act('setGoal', (text, sid) => {
    const S = ses(sid); if (!S) return { ok: false }; text = String(text || '').trim(); if (!text) return { ok: false, why: '/goal needs text' };
    if (Array.from(text).length > goalMax()) return { ok: false, why: 'the goal is longer than ' + goalMax().toLocaleString('en') + ' characters: shorten it (the text is kept)' };
    if (why(S)) return refuse(S);
    /* the switches are sticky, as on a message: the goal carries them as they are and does not consume them */
    const body = { action: 'set', text };
    if (S.ui.delivery && (S.ui.delivery.autoFix || S.ui.delivery.autoMerge)) { body.autoFix = !!S.ui.delivery.autoFix; body.autoMerge = !!S.ui.delivery.autoMerge; }
    return goal(S, body);
  });
  act('pauseGoal', sid => { const S = ses(sid); if (!S || why(S)) return S ? refuse(S) : { ok: false }; if (S.wm.goal.state !== 'active') return { ok: false, why: 'no active goal to pause' }; return goal(S, { action: 'pause' }); });
  act('resumeGoal', sid => { const S = ses(sid); if (!S || why(S)) return S ? refuse(S) : { ok: false }; if (S.wm.goal.state !== 'paused') return { ok: false, why: 'the goal is not paused' }; return goal(S, { action: 'resume' }); });
  act('clearPlan', sid => { const S = ses(sid); if (!S || why(S)) return S ? refuse(S) : { ok: false }; return goal(S, { action: 'clear-plan' }); });
  act('clearGoal', sid => { const S = ses(sid); if (!S || why(S)) return S ? refuse(S) : { ok: false }; return goal(S, { action: 'clear' }); });

  /* the question: the quiet-period rule lives in 85-ui-approvals.js; the server enforces its own floor (409 too_soon), after which the answer is sent again */
  act('answerQuestion', (qid, choice, note, sid) => {
    const S = ses(sid) || SL.sessions.active; if (!S) return { ok: false };
    const q = S.wm.qs.find(x => x.id === qid && !x.answered); if (!q) return { ok: false, why: 'that question is not open' };
    if (S.recorded) return refuse(S);
    const body = { choice }; if (choice === 3 && note) body.note = String(note).slice(0, 2000);
    /* the server's floor (409 too_soon, a few hundred ms after the question was asked): the answer is sent again once it has passed */
    const post = () => api().post('/api/questions/' + api().seg(qid) + '/answer', body);
    const p = post().then(r => r.code !== 'too_soon' ? r : new Promise(res => setTimeout(res, Math.min(2000, Math.max(50, (r.detail && r.detail.retryAfterMs) || 350)))).then(post));
    return send(p, null, r => {
      if (r.code === 'answered') return true;                 // another page answered it first: the answer event closes it here too
      if (r.code === 'no_question') return true;              // it was closed meanwhile (canceled, timed out, the session closed): its answer event says how
      if (r.code === 'too_soon') { if (SL.ui && SL.ui.approvals) SL.ui.approvals.shown[qid] = SL.time.T.wall; toast('the answer was not taken yet: the question had only just appeared. Answer again', 'warm'); return true; }
      return false;
    });
  });
  /** What an interrupt of S's turn did, as a toast says it: the goal is named only when there is one to pause. */
  const goalRuns = S => !!(S && S.m && S.m.goal && S.m.goal.state === 'active');
  SL.interruptText = S => 'interrupted: the turn is stopped' + (goalRuns(S) ? ' and the goal is paused (/goal resume)' : '');
  /** What Stop the run says: the goal is named only when one was running. */
  SL.stopText = S => 'stopped' + (goalRuns(S) ? ': the goal is paused' : '');
  /** What the Stop the run confirmation says will happen. */
  SL.stopAsk = S => (hasChildren(S) ? 'Every agent stops, the main agent and its child agents, and nothing starts until you write again' : 'Its turn is interrupted') + (goalRuns(S) ? '; the goal is paused' : '') + '.';
  /** Does S have child agents (the main agent started some)? */
  const hasChildren = S => !!(S && S.roster && S.roster.length > 1);
  /** Stop the run of S (POST /stop): the main agent's turn and every child agent stop, and nothing starts until the person writes again.
   *  The server's line says what was stopped; it is toasted. */
  act('stopAll', sid => {
    const S = ses(sid); if (!S) return { ok: false };
    if (S.replay) return { ok: false, why: 'go live first: a replay never changes the session' };
    if (why(S)) return refuse(S);
    return send(whenStarted(() => api().post(tab(S) + '/stop')), d => toast(String((d && d.line) || SL.stopText(S)), 'warm'), r => { if (r && r.code === 'idle') { toast(r.message || 'nothing was running', 'warm'); return true; } return false; });
  });
  /** Interrupt the running turn (Esc): the main agent's turn stops, its child agents with it, and the goal is paused. The person talks
   *  to the main agent only: a child agent is stopped on its own by its Stop button (/agents stop ID), never interrupted. */
  act('interrupt', (target, sid) => {
    const S = ses(sid); if (!S) return { ok: false };
    if (target !== 'turn' && target !== 'main') return { ok: false, why: 'you talk to the main agent only: interrupt the turn, and its child agents stop with it' };
    if (why(S)) return refuse(S);
    if (!SL.calc.turnRunning(S.wm) && !S.meta.running) return { ok: false, why: 'no turn is running' };
    return send(api().post(tab(S) + '/interrupt', { target: 'turn' }));
  });
  /** Steer (`/steer TEXT`): guidance for the running turn of the main agent, without stopping it. Its answer is its next message. */
  act('steer', (agent, text, sid) => {
    const S = ses(sid); if (!S) return { ok: false }; text = String(text || '').trim(); if (!text) return { ok: false, why: 'write what to tell the agent' };
    if (agent !== 'main') return { ok: false, why: 'you talk to the main agent only: tell it, and it tells its child agents' };
    if (why(S)) return refuse(S);
    return send(api().post(tab(S) + '/steer', { text }));
  });
  /** A line that waits for the turn (meta.queued) is taken out of the queue; the answer carries its whole text, which an edit puts back
   *  in the composer. A line still on its way to the server has no id yet. */
  act('dropQueued', (id, sid) => {
    const S = ses(sid); if (!S) return { ok: false }; if (why(S)) return refuse(S); if (!id) return { ok: false, why: 'that line is still on its way to the server' };
    return send(api().del(tab(S) + '/queue/' + api().seg(id)));
  });
  /** A queued message is sent now: to the running turn as a steer (read with the agent's next step), or, with no turn running, as a
   *  turn that starts at once. */
  act('sendQueuedNow', (id, sid) => {
    const S = ses(sid); if (!S) return { ok: false }; if (why(S)) return refuse(S); if (!id) return { ok: false, why: 'that line is still on its way to the server' };
    return send(api().post(tab(S) + '/queue/' + api().seg(id) + '/now'), d => toast(d && d.steered ? 'sent to the running turn: the agent reads it with its next step' : d && d.started ? 'nothing was running: its turn starts now' : 'the line waits in the queue for its own turn', 'quiet'));
  });
  act('compact', (focus, sid) => { const S = ses(sid); if (!S) return { ok: false }; if (why(S)) return refuse(S); return send(api().post(tab(S) + '/compact', focus ? { focus } : {})); });

  /* the workspace: reviewed marks, hunk reverts and restores are kept by the server (WsIndex); the Workspace cache refreshes after each.
     Undoing a hunk revert and undoing a restore are here; the reverts, restores and applies themselves are SL.ws.ops (scopes the server issues). */
  const WS = S => S.ws || (S.ws = { reviewed: {}, reverted: {}, restore: null });
  const wsRefresh = S => { if (SL.ws && typeof SL.ws.refresh === 'function') SL.ws.refresh(S); SL.bus.emit('ws-changed', S); };
  act('markReviewed', (path, cpid, on, sid) => {
    const S = ses(sid); if (!S) return { ok: false }; if (why(S)) return refuse(S); const w = WS(S); if (on) w.reviewed[path] = cpid; else delete w.reviewed[path]; S.touch();   /* optimistic: the mark is the person's own */
    return send(api().put(tab(S) + '/ws/reviewed', { path, cp: cpid || '', on: !!on }), () => wsRefresh(S), () => { if (on) delete w.reviewed[path]; else w.reviewed[path] = cpid; S.touch(); return false; });
  });
  /** The id of a hunk revert the server recorded (the Workspace cache's reverted list), or one kept in the session's marks. */
  function revertId(S, path, key) {
    if (SL.ws && typeof SL.ws.revertId === 'function') { const id = SL.ws.revertId(S, path, key); if (id) return id; }
    const v = WS(S).reverted[path + '#' + key]; return typeof v === 'string' ? v : null;
  }
  act('unrevertHunk', (path, key, sid, opt) => {
    const S = ses(sid); if (!S) return { ok: false }; if (why(S)) return refuse(S); const rid = (opt && opt.rid) || revertId(S, path, key); if (!rid) return { ok: false, why: 'nothing to undo' };
    return send(api().post(tab(S) + '/ws/revert/' + api().seg(rid) + '/undo'), () => { delete WS(S).reverted[path + '#' + key]; wsRefresh(S); }, r => { if (r.code === 'changed') wsRefresh(S); return false; });
  });
  /* a hunk revert, a restore (/rewind ID) and applying verified work are the Workspace's (SL.ws.ops, 96b-ws-data.js): each previews, and
     confirms the scope the server gave that preview; the two undos below need no preview */
  act('undoRewind', sid => {
    const S = ses(sid); if (!S) return { ok: false }; if (why(S)) return refuse(S); if (!WS(S).restore && !(SL.ws && SL.ws.hasRestore && SL.ws.hasRestore(S))) return { ok: false, why: 'no restore to undo' };
    return send(api().post(tab(S) + '/ws/restore/undo', undefined, { confirm: 'restore.undo:' + S.id }), () => { WS(S).restore = null; S.touch(); wsRefresh(S); });
  });

  /** Expand the composer's paste chips into the text that reaches the agent; the chips stay in what the transcript shows. */
  act('send', (text, sid, opt) => {
    const S = ses(sid); if (!S) return { ok: false }; const display = String(text || '').trim(); if (!display) return { ok: false };
    if (why(S)) return refuse(S);
    const full = opt && opt.text ? String(opt.text) : display;
    if (S.hist[S.hist.length - 1] !== display) S.hist.push(display);
    const busy = SL.calc.turnRunning(S.wm) || S.meta.running === true, local = busy ? { id: '', text: display, local: true } : null;
    if (local) { S.ui.queued.push(local); S.touch(); }
    const body = { text: full, clientId: api().cid() };
    /* the composer's switches travel with the message as they are, true or false: a send names them only when the caller says so
       (opt.delivery), so a send without them leaves the session's delivery as it is */
    if (opt && opt.delivery) { body.autoFix = !!opt.delivery.autoFix; body.autoMerge = !!opt.delivery.autoMerge; }
    if (full !== display) body.display = display;
    return send(whenStarted(() => api().post(tab(S) + '/messages', body)), res => { if (res && res.steered) toast('sent to the running turn: the agent reads it with its next step', 'quiet'); /* wire.SendResult: steered into the goal's own turn, nothing waits */ if (local && !(res && res.queued)) { const i = S.ui.queued.indexOf(local); if (i >= 0) { S.ui.queued.splice(i, 1); S.touch(); } } },
      () => { if (local) { const i = S.ui.queued.indexOf(local); if (i >= 0) { S.ui.queued.splice(i, 1); S.touch(); } } return false; });
  });
  /** A slash line the page has no handler for (custom commands, skills, MCP prompts, /mcp reconnect): the server runs it. */
  act('command', (line, sid) => { const S = ses(sid); if (!S) return { ok: false }; if (why(S)) return refuse(S); return send(whenStarted(() => api().post(tab(S) + '/command', { line: String(line) })), null, () => true); });   /* each caller says what went wrong itself: a toast here would say it twice */

  /* sessions */
  act('switchSession', id => SL.sessions.activate(id));   /* the 'activated' event refreshes the new tab's caches (SL.data.onSwitch) */
  const want = { id: null };
  /** Activate the tab the person just created as soon as the server answers: with its summary (tab) the page makes it a tab at once
   *  (SL.live.placeTab: its snapshot fills it when it lands); without one, once the page has it (the tab frame and the response can
   *  come in either order). */
  function activateWhenReady(id, tab, resumed) {
    if (!id) return;
    /* a recorded session opened read-only and now resumed in a tab of its own: its replay leaves the sidebar, so that it is listed once */
    const old = resumed && SL.sessions.list.find(x => x.recorded && !x.follow && x.sid === resumed);
    if (old) SL.sessions.drop(old.id); if (!SL.sessions.get(id) && tab && SL.live && SL.live.placeTab) SL.live.placeTab(tab);
    if (SL.sessions.get(id)) { want.id = null; ACT.switchSession(id); } else want.id = id;
  }
  SL.bus.on('sessions-changed', () => { if (want.id && SL.sessions.get(want.id)) { const id = want.id; want.id = null; ACT.switchSession(id); } });
  const slug = s => String(s || 'session').toLowerCase().replace(/[^a-z0-9]+/g, '-').replace(/^-|-$/g, '') || 'session';
  /**
   * The trust step of a request that starts a session (a new one or a resumed one). The page never decides that a project needs trust:
   * the request goes first, and the server's 409 trust_required carries the challenge (every file it would trust, what could not be read,
   * and a confirmation id). SL.ui.trustStep shows that challenge whole and resolves the id when the person says yes, or null; a yes
   * repeats the request with the id. A challenge that comes again (the files changed meanwhile) is shown again, at most three times.
   * post(confirmId) makes the request; also: what else the yes confirms, as the page knows it. Resolves the final API result
   * (declined: true when the person said no).
   */
  function trusting(post, firstId, also) {
    const go = (id, n) => post(id).then(r => {
      if (r.ok || r.code !== 'trust_required' || n >= 3 || !SL.ui || typeof SL.ui.trustStep !== 'function') return r;
      return SL.ui.trustStep(r.detail || {}, { message: r.message, also }).then(cid => cid ? go(cid, n + 1) : Object.assign(r, { declined: true }));
    });
    return go(firstId || '', 0);
  }
  /** What a new session raises besides trust, in the words of the trust step (one confirmation covers the session's settings). */
  const raisesOf = spec => [].concat(spec.mode === 'bypass' || spec.mode === 'yolo' ? ['permission mode ' + spec.mode] : [], (spec.rules || []).length ? ['allow ' + spec.rules.join(', ')] : [], spec.verify ? ['run the verify command ' + spec.verify] : []);
  /**
   * Start a session from the New session dialog. spec: NewSessionRequest fields. opt: {confirmId}. The trust step, when the server asks
   * for it, runs here (trusting). Returns {ok, name, done} at once.
   */
  act('newSession', (spec, opt) => {
    opt = opt || {}; const body = Object.assign({}, spec); delete body.launch; delete body.resumedFrom;
    if (!body.clientId) body.clientId = api().cid();
    const name = spec.name || slug((spec.cwd || '').split('/').filter(Boolean).pop());
    const p = trusting(id => api().post('/api/sessions', body, id ? { confirmId: id } : undefined), opt.confirmId, raisesOf(spec).concat(opt.raises || [])).then(r => {
      if (r.ok) { activateWhenReady(r.data && r.data.tab && r.data.tab.id, r.data && r.data.tab, body.resume); return r; }
      if (!r.declined) fail(r); return r;
    });
    return { ok: true, name, done: p };
  });
  /** Rewind the conversation or fork from a person's message (its point in the log, wire.Say.Point; the files go back only through the Workspace's restore): what is plan (resolves {ckpt, fresh}),
   *  conversation (the tab starts again on the conversation as it was before the message) or fork (a new tab from there, which is
   *  then in front). Returns {ok, done}. */
  /** Fork the whole session: a new tab on a copy of its conversation as it is now, in the same folder, which is then in front; this
   *  one runs on. Returns {ok, done}. */
  act('forkSession', sid => {
    const S = ses(sid); if (why(S)) return refuse(S); if (S.follow) return { ok: false, why: 'a watched session belongs to another process' };
    return send(api().post(tab(S) + '/rewind', { point: 0, gen: S.gen, what: 'fork' }), d => { if (d && d.tab) activateWhenReady(d.tab.id, d.tab); });
  });
  act('fromMessage', (point, what, sid) => {
    const S = ses(sid); if (why(S)) return refuse(S); if (S.follow) return { ok: false, why: 'a watched session belongs to another process' };
    if (!(point > 0)) return { ok: false, why: 'that message has no place in the log' };
    return send(api().post(tab(S) + '/rewind', { point, gen: S.gen, what }), d => { if (what === 'fork' && d && d.tab) activateWhenReady(d.tab.id, d.tab); });
  });
  act('closeSession', id => {
    const S = SL.sessions.get(id); if (!S) return { ok: false, why: 'no such session' };
    if (S.recorded && SL.live.isWatch(id)) return send(api().del('/api/recorded/' + api().seg(S.sid) + '/watch'), () => SL.sessions.drop(id), r => { if (r.status === 404) { SL.sessions.drop(id); return true; } return false; });   /* the server stops following; its tab frame removes it everywhere */
    if (S.recorded) { SL.sessions.drop(id); return { ok: true, done: Promise.resolve({ ok: true, data: {} }) }; }
    if (SL.sessions.list.length <= 1) return { ok: false, why: 'the last session cannot be closed: start another first' };
    return send(api().del(tab(S)));
  });
  act('renameSession', (id, name) => { const S = SL.sessions.get(id); name = String(name || '').trim(); if (!S || !name) return { ok: false }; if (why(S)) return refuse(S); return send(api().patch(tab(S), { name })); });
  /** Pin a live session (on true), unpin it (false), or toggle it (on left out): a pinned session is opened again, in a tab of its own,
   *  each time the server starts. The tab frame the server sends back carries the new state. */
  act('pinSession', (id, on) => { const S = id ? SL.sessions.get(id) : SL.sessions.active; if (!S) return { ok: false, why: 'no session' }; if (why(S)) return refuse(S); /* a toggle goes from the state last asked for, so that two quick toggles before the server's answer cancel out instead of asking twice for the same */
    const cur = S.pinWant !== undefined ? S.pinWant : S.pinned, pinned = on === undefined ? !cur : !!on; S.pinWant = pinned;
    const r = send(api().put(tab(S) + '/pin', { pinned }), () => toast(pinned ? 'pinned: sleipnir web reopens ' + S.name + ' when it starts' : 'unpinned ' + S.name, 'ok'));
    r.done.then(() => { if (S.pinWant === pinned) delete S.pinWant; }); return r; });
  /** Resume a recorded session the way it ran: same model, mode, effort, cwd and flags, no New session dialog. `opt.settings` opens
   *  the dialog instead (the "with settings" button). A resume the server refuses because the session cannot be resumed (its folder
   *  is gone, or it ended before its first step) falls back to the New session dialog, which is what the screen offers for it. */
  /** The model reference a recorded session ran with, as the New session dialog prefills it: the provider qualifies the id
   *  (provider/model) when the row carries one and the id does not already, so a resume that changes nothing starts on the
   *  provider the session ran on instead of the server's default. */
  const recModelRef = rec => {
    const id = String((rec && rec.model) || '').trim(); if (!id) return undefined;
    const p = String((rec && rec.provider) || '').trim();
    return p && !id.includes('/') ? p + '/' + id : id;
  };
  /** The project "latest" resumes in, as the server resolves it (the newest resumable session of one project root, cmd/sleipnir
   *  web_routes.go with session.ResolveResume): {cwd, root} for the active live session's folder when a listed project's root holds
   *  it, else for the server's default project; null while the projects are not loaded (the server decides). A recording carries
   *  only its working directory, so its root is the nearest listed project root that holds that directory (rootFor). */
  const trimSlash = d => String(d || '').replace(/\/+$/, '');
  const projectsList = () => (SL.D && SL.D.extra && SL.D.extra.projects) || [];
  function rootFor(dir) {
    dir = trimSlash(dir); if (!dir) return '';
    let best = '';
    for (const p of projectsList()) { const r = trimSlash(p.root || p.dir); if (r && (dir === r || dir.startsWith(r + '/')) && r.length > best.length) best = r; }
    return best;
  }
  function latestProject() {
    const projects = projectsList(); if (!projects.length) return null;
    const A = SL.sessions.active, cwd = A && !A.placeholder && !A.recorded && A.meta ? trimSlash(A.meta.cwd) : '';
    const own = cwd && rootFor(cwd);
    if (own) return { cwd, root: own };
    const def = projects.find(p => p.default); if (!def) return null;
    const dir = trimSlash(def.dir); return { cwd: dir, root: trimSlash(def.root) || rootFor(dir) || dir };
  }
  act('resumeSession', (recId, opt) => {
    const latest = recId === 'latest', proj = latest ? latestProject() : null;
    /* "latest" is that project root's newest resumable session, the one the server will resume, not the newest of every project */
    const rec = latest ? SL.sessions.recorded.find(r => r.resumable && (!proj || rootFor(r.cwd) === proj.root)) : SL.sessions.recorded.find(r => r.id === recId);
    if (!rec) return { ok: false, why: latest ? 'no recorded session ' + (proj ? 'of ' + proj.root + ' ' : '') + 'to resume' : 'no session "' + recId + '" among the recorded sessions: /sessions lists them' }; if (!rec.resumable) return { ok: false, why: rec.id + ' cannot be resumed (older than the checkpoint window)' };
    const body = Object.assign({ from: latest ? 'latest' : rec.id }, latest && proj ? { cwd: proj.cwd } : {}, opt && opt.name ? { name: opt.name } : {});
    if (opt && opt.settings) { if (SL.ui && SL.ui.dialogs) SL.ui.dialogs.newSession({ resume: rec.id, model: recModelRef(rec), cwd: rec.cwd || undefined }); return { ok: true } }
    /* a resume asks for trust as a new session does (the same challenge): the same trust step */
    return send(trusting(id => api().post('/api/sessions/resume', body, id ? { confirmId: id } : undefined)), d => activateWhenReady(d && d.tab && d.tab.id, d && d.tab, rec.id), r => {
      if (r.declined) return true;
      if (r.code === 'hosted' && r.detail && r.detail.tab) { ACT.switchSession(r.detail.tab.id || r.detail.tab); toast(r.message, 'warm'); return true; }
      if (r.code === 'not_resumable' || r.code === 'no_session') { if (SL.ui && SL.ui.dialogs) SL.ui.dialogs.newSession({ resume: rec.id, model: recModelRef(rec), cwd: rec.cwd || undefined }); toast(r.message || 'that session cannot be resumed: open it in the New session dialog', 'warm'); return true; }
      return false;
    });
  });
  /** /restart [flags]: start again with other flags, the conversation carried. */
  /** A restart that the server refuses because another tab hosts that session (409 hosted, detail.tab) brings that tab forward. */
  const hostedTab = r => { if (r.code === 'hosted' && r.detail && r.detail.tab) { ACT.switchSession(r.detail.tab.id || r.detail.tab); toast(r.message, 'warm'); return true; } return false; };
  act('restart', (flags, sid) => { const S = ses(sid); if (!S) return { ok: false }; if (why(S)) return refuse(S); return send(api().post(tab(S) + '/restart', { kind: 'restart', fresh: false, flags: flags || [] }), null, hostedTab); });
  act('newChat', sid => { const S = ses(sid); if (!S) return { ok: false }; if (why(S)) return refuse(S); return send(api().post(tab(S) + '/restart', { kind: 'new', fresh: true })); });
  /** The prune preview is the client's arithmetic over the recorded list (the server's rule); apply confirms the exact ids. */
  act('pruneSessions', (older, keep, apply) => {
    const age = SL.sessions.parseAge(older); if (isNaN(age)) return { error: 'bad --older-than: ' + older };
    const list = SL.sessions.pruneCandidates(age, keep), mb = list.reduce((s, r) => s + r.mb, 0), out = { list, mb, applied: false };
    if (!apply) return out;
    const ids = list.map(r => r.id).sort();
    out.done = api().d16(ids).then(d => api().post('/api/recorded/prune', { olderThan: String(older), keep: +keep || 0, apply: true }, { confirm: 'prune:' + d })).then(r => { if (!r.ok) fail(r); else if (SL.data) SL.data.load('recorded', { force: true }); return r; });
    return out;
  });
  act('favModel', ref => {
    const on = !G.favs.has(ref); if (on) G.favs.add(ref); else G.favs.delete(ref); const m = D.model(ref); if (m) m.fav = on; G.ver++; SL.bus.emit('models-changed');
    return send(api().post('/api/models/fav', { ref, on }), null, () => { if (on) G.favs.delete(ref); else G.favs.add(ref); if (m) m.fav = !on; G.ver++; SL.bus.emit('models-changed'); return false; });
  });
  /** keep ref as the default model of role in the user's configuration (models.default, or models.roles.ROLE): every later start reads it */
  act('saveDefaultModel', (ref, role) => send(api().post('/api/models/default', { ref, role: role || 'default' }), () => { if (SL.data) SL.data.load('models', { force: true }); }));
  act('trustDir', (dir, on) => {
    const after = () => { if (SL.data) { SL.data.load('trust', { force: true }); SL.data.load('projects', { force: true }); } };
    if (!on) return send(api().post('/api/trust', { dir, on: false }), after);
    return { ok: true, done: api().get('/api/trust/challenge?dir=' + encodeURIComponent(dir)).then(c => {
      if (!c.ok) { fail(c); return c; }
      return api().post('/api/trust', { dir, on: true }, { confirmId: c.data.confirm }).then(r => { if (r.ok) after(); else fail(r); return r; });
    }) };
  });
  /** Providers: sign out, or check again after a sign-in in a terminal (the browser never holds a provider key). */
  act('setProvider', (id, patch) => {
    const after = d => { if (d && Array.isArray(d.providers) && SL.data) { SL.data.map.providers(d); G.ver++; } else if (SL.data) SL.data.load('providers', { force: true }); };
    if (patch && patch.key === 'none') return send(api().post('/api/providers/' + api().seg(id) + '/signout'), () => after(null));
    return send(api().post('/api/providers/recheck'), after);
  });
  /** MCP servers: patch.action approve | revoke | test | reconnect (or the reference page's state patch). The result line lands in G.mcpOut. */
  act('setMcp', (name, patch) => {
    const S = SL.sessions.active; if (!S) return { ok: false }; if (why(S)) return refuse(S); patch = patch || {};
    const s = G.mcp.find(x => x.name === name), a = patch.action || (patch.state === 'running' ? 'approve' : patch.state === 'needs approval' ? 'revoke' : patch.state ? 'reconnect' : 'test');
    const path = tab(S) + '/mcp/' + api().seg(name) + '/' + a, out = res => { G.mcpOut = G.mcpOut || {}; G.mcpOut[name] = res; G.ver++; SL.bus.emit('mcp-changed'); if (SL.data) SL.data.load('mcp', { force: true }); };
    if (a !== 'approve') return send(api().post(path), out);
    /* the server names the exact scope with the view (confirmScope); else mcp.approve:<digest of {root, name, fingerprint}> */
    const raw = (s && s.raw) || {}, mv = SL.D.extra.mcp || {}, root = mv.root || (SL.D.extra.trust && SL.D.extra.trust.project && SL.D.extra.trust.project.dir) || S.meta.cwd;
    const scope = raw.confirmScope ? Promise.resolve(raw.confirmScope) : api().d16({ root, name, fingerprint: raw.fingerprint || '' }).then(d => 'mcp.approve:' + d);
    /* the confirmation covers exactly the entry the card showed: when the server's entry is another one now (.mcp.json was edited), nothing
       is confirmed; the card is read again and shows the entry as it is, for a fresh approve */
    return { ok: true, done: scope.then(sc => api().post(path, undefined, { confirm: sc, exact: true })).then(r => {
      if (r.ok) out(r.data);
      else if (r.code === 'scope_changed') { r.message = name + ' changed since its card was shown: look at it again, then approve it again'; G.mcpOut = G.mcpOut || {}; G.mcpOut[name] = { t: r.message, cls: 'warm' }; if (SL.data) SL.data.load('mcp', { force: true }); G.ver++; SL.bus.emit('mcp-changed'); fail(r); }
      else fail(r);
      return r; }) };
  });

  /** A recorded session opened read-only in its own tab, or followed while another process writes it. */
  act('openRecorded', (sid, opt) => { if (!sid) return { ok: false, why: 'no recorded session' }; return { ok: true, done: SL.live.openRecorded(String(sid), opt || {}) }; });

  SL.act = ACT;
  /** There is nothing to pump: the queue of typed-ahead lines is the server's (meta.queued). */
  SL.actions = { pump() {} };
})(SL);
