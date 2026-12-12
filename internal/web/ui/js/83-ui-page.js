/* 83-ui-page.js: the pages of the web UI (SL.pages, the catalogue of every page and its sections; ui.pages, the layout that shows one).
 *
 * A page (a view, a tab of the Workspace or a page of Settings) is a list of sections, each with a stable id. A view draws into the slot
 * of each of its sections (P.slot(id), P.fill, P.put); the layout places them in the order the catalogue gives, on a grid of twelve
 * columns where a section spans the width the catalogue gives it, and in one column on a narrow screen. A section's height follows its
 * content; a page whose sections fill the view (the runner, the Workspace, the Doctor) lays its sections in rows that share the height
 * of the view instead. Nothing is moved, resized or hidden by the person: a page is the same for everybody. */
(function (SL) {
  'use strict';
  const U = SL.u, ui = SL.ui = SL.ui || {};

  /* ------------------------------------------------------------------------------------------------------------ the catalogue */
  /** The pages: key -> {key, title, group, view, params, wrap, fill, cards: [ids], layout: [{id, x, y, w, h}]}. */
  const PAGES = {};
  /** The sections: id -> {id, page, title, desc, w, h, fill}. */
  const BY_ID = {};
  /** Declare a page and its sections: rows are [id, title, desc, x, y, w, h, flags] (flags: 'fill' a section that shares the height of
   *  the view); a row of five ([id, x, y, w, h]) reuses a section another page declared. */
  function page(key, o, rows) {
    const P = PAGES[key] = { key, title: o.title, group: o.group || o.title, view: o.view, params: o.params || {}, wrap: o.wrap || '', fill: false, cards: [], layout: [] };
    rows.forEach(r => {
      if (typeof r[0] === 'string' && r.length === 5) { const [id, x, y, w, h] = r; P.cards.push(id); P.layout.push({ id, x, y, w, h }); if (BY_ID[id] && BY_ID[id].fill) P.fill = true; return; }
      const [id, title, desc, x, y, w, h, flags] = r, fill = /fill/.test(flags || '');
      BY_ID[id] = { id, page: key, title, desc, w, h, fill }; if (fill) P.fill = true;
      P.cards.push(id); P.layout.push({ id, x, y, w, h });
    });
    return P;
  }
  page('cache', { title: 'Cache', view: 'cache', wrap: 'cache' }, [
    ['cache.sum', 'The whole session', 'the session\'s hit ratio, savings, spend, compactions and anomalies', 0, 0, 12, 2],
    ['cache.head', 'The latest prompt, layer by layer', 'the prompt of the agent answered last, by layer, and what was read from the cache', 0, 2, 12, 5],
    ['cache.hit', 'How much of each request came from the cache', 'the share of each request read from the cache, with breaks and compactions', 0, 7, 6, 6],
    ['cache.fold', 'Folding the conversation', 'the latest summary of earlier work: when it happened and what it cost', 6, 7, 6, 6],
    ['cache.table', 'Every agent\'s cache', 'read, uncached and written tokens of every agent, and the savings', 0, 13, 7, 7],
    ['cache.anom', 'Unexpected cache misses', 'requests that read less from the cache than expected, and why', 7, 13, 5, 7],
  ]);
  page('sessions', { title: 'Sessions', view: 'sessions', wrap: 'sessv' }, [
    ['sessions.live', 'Live sessions', 'the sessions this server runs, with their cost and state', 0, 0, 8, 6],
    ['sessions.inbox', 'Cross-session inbox', 'the questions waiting in any session', 8, 0, 4, 6],
    ['sessions.recorded', 'Recorded', 'the recorded sessions on disk: resume, replay, watch, delete', 0, 6, 8, 9],
    ['sessions.prune', 'Prune', 'delete old recorded sessions, with a preview', 8, 6, 4, 9],
  ]);
  page('research', { title: 'Research', view: 'research', wrap: 'resv' }, [
    ['research.runs', 'Research runs', 'every run of the project: its phase, its evidence, its wiki and the export', 0, 0, 7, 12],
    ['research.new', 'New research', 'a question and a depth: the agents research it into a wiki', 7, 0, 5, 12],
  ]);
  page('pentest', { title: 'Pentest', view: 'pentest', wrap: 'ptv' }, [
    ['pentest.runs', 'Runs', 'every penetration test of the project: its target, its phase, its numbers and its findings by severity', 0, 0, 8, 12],
    ['pentest.new', 'New test', 'a target, what the test is for, and a depth', 8, 0, 4, 12],
  ]);
  page('scan', { title: 'Deep scan', view: 'scan', wrap: 'scanv' }, [
    ['scan.runs', 'Scans', 'every deep scan of the project: its phase, its numbers, its findings by severity', 0, 0, 4, 12],
    ['scan.findings', 'Report', 'the selected scan\'s report: its summary, its findings filtered by severity, status and category, each with its trace, verdicts and reproductions; open an issue or fix one', 4, 0, 8, 12],
    ['scan.surface', 'Attack surface and map', 'the points of the attack surface by lane, and the shards with their maps', 0, 12, 8, 10],
    ['scan.new', 'New scan', 'this project or a repository cloned for it, and a depth', 8, 12, 4, 10],
  ]);
  page('memory', { title: 'Memory', view: 'memory', wrap: 'memv' }, [
    ['memory.notes', 'Agent notes', 'the notes the agents saved for later sessions: edit, remove, add', 0, 0, 6, 9],
    ['memory.lessons', 'Lessons', 'what earlier goals taught, with their record', 6, 0, 6, 9],
    ['memory.project', 'Project notes', 'the notes the agents saved for this project only, kept outside the repository: edit, remove, add', 0, 9, 6, 9],
    ['memory.session', 'Session notes', 'the notes the agents of this session keep for each other: edit, remove, add', 6, 9, 6, 9],
    ['memory.lore', 'Lore', 'what agents of an earlier version learned in this project', 0, 18, 12, 6],
    ['memory.files', 'Instruction files', 'yours, the project\'s and the local ones: what each session reads, to view and edit', 0, 24, 12, 12],
  ]);
  page('tools', { title: 'Commands', view: 'tools', wrap: 'toolsv' }, [
    ['tools.find', 'Find a command', 'filter the commands and open the runner', 0, 0, 12, 2],
    ['tools.run', 'Run work', 'start a session, run a goal without a terminal, or put one on a schedule', 0, 2, 12, 5],
    ['tools.observe', 'Sessions', 'find, replay, watch and clean up recorded sessions', 0, 7, 12, 5],
    ['tools.evaluate', 'Models & providers', 'keys, the model catalogue, and what an endpoint really does', 0, 12, 12, 5],
    ['tools.setup', 'Skills, plugins & maintenance', 'plugins, tool servers, trust, the configuration and updates', 0, 17, 12, 6],
    ['tools.other', 'Data', 'the RL environment, and any command of no group', 0, 23, 12, 4],
  ]);
  page('runner', { title: 'Run a command', view: 'runner', wrap: 'runv' }, [
    ['runner.list', 'Commands', 'every sleipnir command, filtered', 0, 0, 3, 18, 'fill'],
    ['runner.form', 'Run', 'the form of the chosen command, from its real flags, and its command line', 3, 0, 5, 18, 'fill'],
    ['runner.out', 'Output', 'the output of the run, its result and the recent runs', 8, 0, 4, 18, 'fill'],
  ]);
  page('doctor', { title: 'Doctor', view: 'doctor', wrap: 'docv' }, [
    ['doctor.form', 'Probe an endpoint', 'choose an endpoint and run the probe', 0, 0, 4, 18, 'fill'],
    ['doctor.out', 'Probe', 'each step of the probe and the verdict', 4, 0, 8, 18, 'fill'],
  ]);
  page('schedule', { title: 'Schedule', view: 'schedule', wrap: 'schv' }, [
    ['schedule.daemon', 'Daemon', 'whether the daemon that starts the jobs runs', 0, 0, 12, 2],
    ['schedule.jobs', 'Jobs', 'the cron jobs of this machine', 0, 2, 12, 5],
    ['schedule.add', 'Add a job', 'a cron line, a goal, a folder, a mode, a model and a budget', 0, 7, 12, 7],
    ['schedule.log', 'Log', 'the log of a job, or of a run started now', 0, 14, 12, 5],
  ]);
  /* the Workspace: one set of sections, the same for its three tabs */
  page('files', { title: 'Files', group: 'Workspace', view: 'workspace', params: { tab: 'files' }, wrap: 'wsv' }, [
    ['ws.bar', 'Workspace controls', 'the tabs, the time-travel scrubber and the summary', 0, 0, 12, 2],
    ['ws.left', 'Files, changes and checkpoints', 'the tree, the changes or the checkpoints', 0, 2, 4, 16, 'fill'],
    ['ws.main', 'The selected file', 'the diff or the whole file, with the per-line gutter', 4, 2, 8, 16, 'fill'],
  ]);
  ['changes', 'checkpoints'].forEach(t => page(t, { title: t[0].toUpperCase() + t.slice(1), group: 'Workspace', view: 'workspace', params: { tab: t }, wrap: 'wsv' },
    PAGES.files.layout.map(c => [c.id, c.x, c.y, c.w, c.h])));
  /* Settings: a page of sections for each page of Settings (98-ui-settings.js draws them). MOVED says where an older page went. */
  const SET = [
    ['models', 'Models', [['catalogue', 'The model catalogue', 'filter, star, and choose the session\'s model or a service role\'s', 14], ['roles.roles', 'Service roles', 'the model of each service role: compactor, judge, fallback, embedder, reranker, vision', 8], ['roles.effort', 'Reasoning effort', 'how hard the models think', 4], ['roles.images', 'Images', 'how many images stay as pictures, and how a retired one is replaced', 5]]],
    ['agents', 'Agents', [['policy', 'Delegation', 'which models child agents may run on, for which kinds of work', 10], ['caps', 'Limits of the agent tree', 'how many child agents run at once, in all, how deep and how many per agent', 6], ['external', 'External agents', 'agents of other programs that speak the Agent Client Protocol, with the command that starts each', 6], ['frontier', 'Frontier help', 'whether the agents may ask Claude Code or Codex a question, what they see, how often and when', 7], ['session', 'This session', 'the policy the running session has, and what its next start takes', 5]]],
    ['launch', 'Agents & running', [['agents', 'Child agents', 'whether this session delegates, how many child agents it runs at once, in all, how deep and per agent, and their review', 8], ['run', 'How it runs', 'compaction, the global memory, the sandbox of its commands and frontier help', 9]]],
    ['budget', 'Budget', [['budget', 'This session\'s budget', 'what was spent and the limit', 6], ['cost', 'Cost by agent', 'tokens and cost of every agent', 6]]],
    ['permissions', 'Permissions & trust', [['mode', 'Mode', 'the permission mode', 5], ['danger', 'Dangerous modes', 'bypass and yolo: they ask nothing', 4], ['git', 'GitHub access', 'what the agents may publish to a code host', 3], ['rules', 'Rules in force', 'the allow, ask and deny rules and their origin', 7], ['try', 'Would it ask?', 'test a tool call against the rules', 4], ['trust.project', 'This project\'s own files', 'whether the harness reads this project\'s instructions, skills and hooks', 6], ['trust.dirs', 'Every directory you decided about', 'the trust ledger', 5]]],
    ['defaults', 'Defaults', [['start', 'What a new session starts with', 'the model, the permission mode and GitHub access a new session starts with, saved in your configuration', 7], ['machine', 'This machine and the agents\' share of it', 'the machine the agents are told about, and the cores, builds at once, memory and priority their commands may use', 9]]],
    ['providers', 'Connections', [['providers', 'Providers', 'where each model is reached, and whether a key is there', 6], ['mcp.servers', 'Tool servers (MCP)', 'state, tools and approval of each server', 8]]],
    ['skills', 'Skills & extensions', [['skills', 'Skills the model can load', 'the skills and where each came from', 6], ['commands', 'Your commands', 'custom slash commands', 4], ['hooks', 'Hooks', 'what runs around the tools', 4]]],
    ['config', 'Configuration', [['layers', 'Layers, lowest to highest', 'the configuration files, in order', 5], ['warnings', 'Warnings', 'what sleipnir config warns about', 3], ['values', 'Effective values and where each came from', 'every key with the layer that set it', 10]]],
    ['look', 'Appearance', [['motion', 'Theme, motion and display', 'the colour theme, motion, density, tab title and notifications', 7], ['security', 'Security semantics', 'how questions and approvals are kept safe', 5], ['keys', 'Keys', 'the keys of the page', 6]]],
  ];
  SET.forEach(([p, title, cards]) => { let y = 0; page('settings.' + p, { title, group: 'Settings', view: 'settings', params: { page: p }, wrap: 'setbody2' }, cards.map(([id, t, d, h, f]) => { const r = ['settings.' + (id.includes('.') ? id : p + '.' + id), t, d, 0, y, 12, h, f]; y += h; return r; })); });
  /** Pages of an earlier version merged into another page: old key -> the page that has its sections now. */
  const MOVED = { 'settings.roles': 'settings.models', 'settings.trust': 'settings.permissions', 'settings.mcp': 'settings.providers', 'settings.run': 'settings.agents' };
  /* Plugins: the profile and the filter, then one section for each category of plugins (98c-ui-plugins.js draws them) */
  page('plugins', { title: 'Plugins', view: 'plugins', wrap: 'plugv' }, [
    ['plugins.profile', 'Profile and filter', 'the profile, where a change is saved, and the filter of the list', 0, 0, 12, 3],
    ['plugins.tools', 'Tools', 'what the agents can call', 0, 3, 12, 8],
    ['plugins.extensions', 'Extensions', 'skills, commands, agents, hooks and instructions read from files', 0, 11, 12, 6],
    ['plugins.agents', 'Agents', 'child agents, goals and the work that runs around them', 0, 17, 12, 6],
    ['plugins.interface', 'Interface', 'the views of this page', 0, 23, 12, 6],
    ['plugins.external', 'External', 'plugins installed from outside Sleipnir', 0, 29, 12, 3],
    ['plugins.core', 'Core', 'always on: Sleipnir needs them to run', 0, 32, 12, 4],
  ]);

  /* ------------------------------------------------------------------------------------------------------------ the layout */
  /** How a view is drawn: 'only' (one section of it, for a part of another screen: params.__only), 'flat' (the whole view without its
   *  head, inside another screen: params.__flat) or 'home' (its own page). */
  const modeOf = params => (params && params.__only ? 'only' : params && params.__flat ? 'flat' : 'home');
  /**
   * Mount page key into host, for session S: a slot for every section of the page (or only params.__only), placed as the catalogue
   * says. Returns P: {key, mode, home, root, slot(id), fill(map of id -> html), put(html of elements with data-slot), onCard(fn(id,
   * scope, body)), setPage(key2), shows(id)}. onCard mounts each section in a scope of its own that dies with the page.
   */
  function mountPage(sc, host, S, key, params) {
    const mode = modeOf(params), only = mode === 'only' ? params.__only : null;
    const inst = { key: PAGES[key] ? key : (MOVED[key] && PAGES[MOVED[key]] ? MOVED[key] : key), slots: {}, scopes: {}, mounter: null };
    const pdef = () => PAGES[inst.key] || { cards: [], layout: [], fill: false, wrap: '' };
    const grid = U.mk('div', { class: 'pg-grid' }); host.appendChild(grid);
    const setWrap = () => { const d = pdef(); grid.className = 'pg-grid' + (d.wrap ? ' ' + d.wrap : '') + (d.fill && mode !== 'only' ? ' fill' : '') + (mode === 'only' ? ' one' : ''); grid.dataset.page = inst.key; };
    setWrap();
    /** The slot of section id, made (in its place) when it does not exist yet. */
    function slot(id) {
      let el = inst.slots[id]; if (el) return el;
      const c = pdef().layout.find(k => k.id === id) || { x: 0, y: 99, w: 12, h: 4 }, d = BY_ID[id];
      el = U.mk('div', { class: 'pg-card' + (d && d.fill ? ' fill' : ''), 'data-card': id, 'aria-label': d ? d.title : id });
      el.style.setProperty('--span', String(mode === 'only' ? 12 : c.w)); el.style.setProperty('--x', String(c.x + 1)); el.style.setProperty('--y', String(c.y + 1)); el.style.setProperty('--h', String(c.h));
      inst.slots[id] = el; place(); return el;
    }
    /** Put the slots in the catalogue's order (a slot of another section goes at the end). */
    function place() {
      const order = pdef().cards; Object.keys(inst.slots).sort((a, b) => (order.indexOf(a) < 0 ? 999 : order.indexOf(a)) - (order.indexOf(b) < 0 ? 999 : order.indexOf(b))).forEach(id => grid.appendChild(inst.slots[id]));
    }
    function mountCard(id) {
      if (!inst.mounter || inst.scopes[id]) return; const cs = inst.scopes[id] = SL.makeScope(inst.slots[id], 'card:' + id);
      try { inst.mounter(id, cs, inst.slots[id]); } catch (e) { console.error(e); }
    }
    const P = {
      get key() { return inst.key; }, mode, home: mode === 'home', root: host, slot,
      fill(map) { Object.keys(map).forEach(id => { const el = slot(id); if (el._h !== map[id]) { el._h = map[id]; el.innerHTML = map[id]; } }); },
      put(html) {
        const t = document.createElement('template'); t.innerHTML = html; const seen = new Set();
        Array.from(t.content.childNodes).forEach(n => { if (n.nodeType !== 1) return; const id = n.getAttribute('data-slot'); if (!id) return; seen.add(id); const el = slot(id), h = n.outerHTML; if (el._h !== h) { el._h = h; el.innerHTML = ''; el.appendChild(n); } });
        pdef().cards.forEach(id => { if (!seen.has(id) && (!only || id === only)) { const el = slot(id); if (el._h !== '') { el._h = ''; el.innerHTML = '<section class="panel"><p class="stubnote">Nothing to show here now.</p></section>'; } } });
      },
      onCard(fn) { inst.mounter = fn; Object.keys(inst.slots).forEach(mountCard); },
      /** Show page k2 (another tab of the Workspace, another page of Settings) in the same place: its sections replace the old ones. */
      setPage(k2) {
        k2 = PAGES[k2] ? k2 : MOVED[k2]; if (!k2 || k2 === inst.key) return; inst.key = k2; setWrap();
        if (only) return;
        Object.keys(inst.slots).forEach(id => { if (!PAGES[k2].cards.includes(id)) { if (inst.scopes[id]) { inst.scopes[id].dispose(); delete inst.scopes[id]; } inst.slots[id].remove(); delete inst.slots[id]; } });
        PAGES[k2].cards.forEach(id => { slot(id); mountCard(id); });
        place();
      },
      /** Whether section id is on the page. */
      shows: id => !!inst.slots[id],
    };
    if (only) slot(only); else pdef().cards.forEach(slot);
    sc.onUnmount(() => { Object.keys(inst.scopes).forEach(id => inst.scopes[id].dispose()); inst.scopes = {}; });
    return P;
  }
  /** Open page key: its view (and its tab or Settings page). */
  function openPage(key) { key = PAGES[key] ? key : MOVED[key]; const P = PAGES[key]; if (!P || !P.view) return; if (P.view === 'workspace' && ui.panel) ui.panel.show(P.params.tab); else if (P.view === 'settings' && ui.settingsPage) ui.settingsPage(P.params.page); else SL.views.show(P.view); }

  SL.pages = { PAGES, BY_ID, MOVED };
  ui.pages = {
    page: mountPage, modeOf, openPage,
    /** A page with a heading above its sections (Tools, Schedule): the heading is left out when the view draws one section only. */
    withHead(sc, root, S, key, params, headHtml) {
      if (modeOf(params) === 'only') return mountPage(sc, root, S, key, params);
      root.innerHTML = '<div class="vpage">' + headHtml + '<div class="pg-host"></div></div>'; return mountPage(sc, root.querySelector('.pg-host'), S, key, params);
    },
  };
})(SL);
