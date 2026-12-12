/* 96-ui-nav.js: where things are. The conversation is the page's own view ('chat'); every other page (Settings, Plugins, Tools,
 * Memory, Research, Deep scan, Pentest, Sessions, Schedule, Cache) covers it in the main column and is reached from the sidebar's
 * Settings & tools menu, the command palette or a / command (ui.nav). The side panel on the right (ui.panel) has five tabs: Agents (the
 * tree of the session's agents), Changes, Files and Checkpoints (the Workspace, 97-ui-workspace.js, drawn in panel mode) and Browser
 * (the session's browser, 98h-ui-browser.js). ctrl+g opens
 * and closes it on Agents. The sidebar folds away (ui.nav.toggleSide); on a narrow screen (900 px or less) the sidebar and the panel are
 * sheets over the conversation. What a person chose (the sidebar, the panel, its tab and width) is kept in this browser. */
(function (SL) {
  'use strict';
  const U = SL.u, { $, $$, esc } = U, calc = SL.calc, ui = SL.ui = SL.ui || {};
  const svg = d => '<svg viewBox="0 0 20 20" width="16" height="16" aria-hidden="true" fill="none" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round">' + d + '</svg>';
  const ICONS = {
    settings: svg('<path d="M3 6h14M3 10h14M3 14h14"/><circle cx="7" cy="6" r="1.8" fill="var(--panel)"/><circle cx="13" cy="10" r="1.8" fill="var(--panel)"/><circle cx="8.6" cy="14" r="1.8" fill="var(--panel)"/>'),
    plugins: svg('<path d="M3.4 7.2h3.3a1.9 1.9 0 1 1 3.6 0h3.3v3.3a1.9 1.9 0 1 1 0 3.6v2.5H3.4z"/>'),
    tools: svg('<rect x="2.6" y="3.6" width="14.8" height="12.8" rx="2"/><path d="M6 8l3 2.2L6 12.4M10.8 13h3.6"/>'),
    memory: svg('<path d="M10 3.2c-2.9 0-4.9 2-4.9 4.6 0 1.6.7 2.7 1.7 3.6.6.6.9 1.3.9 2.1v.9h4.6v-.9c0-.8.3-1.5.9-2.1 1-.9 1.7-2 1.7-3.6 0-2.6-2-4.6-4.9-4.6z"/><path d="M7.9 16.6h4.2"/>'),
    research: svg('<circle cx="8.6" cy="8.6" r="5.2"/><path d="M12.4 12.4l4.6 4.6"/>'),
    scan: svg('<path d="M3.5 6V3.5H6M14 3.5h2.5V6M16.5 14v2.5H14M6 16.5H3.5V14"/><circle cx="10" cy="10" r="2.6"/>'),
    pentest: svg('<path d="M10 2.5 3.5 6v4.2c0 3.6 2.6 6.4 6.5 7.3 3.9-.9 6.5-3.7 6.5-7.3V6z"/>'),
    sessions: svg('<rect x="2.6" y="7" width="11" height="9.4" rx="1.6"/><path d="M5.6 7V5.3c0-.7.5-1.3 1.3-1.3h8c.7 0 1.3.6 1.3 1.3v6.4c0 .7-.6 1.3-1.3 1.3H13.6"/>'),
    schedule: svg('<circle cx="10" cy="10" r="7.2"/><path d="M10 5.8V10l2.9 1.9"/>'),
    cache: svg('<path d="M10 2.8l7.2 3.6L10 10 2.8 6.4z"/><path d="M2.8 10L10 13.6 17.2 10M2.8 13.6L10 17.2l7.2-3.6"/>'),
    help: svg('<circle cx="10" cy="10" r="7.2"/><path d="M7.9 7.9a2.2 2.2 0 1 1 3 2c-.6.3-.9.7-.9 1.3v.4"/><circle cx="10" cy="14" r=".6" fill="currentColor"/>'),
    palette: svg('<circle cx="9" cy="9" r="5.2"/><path d="M13 13l3.6 3.6"/>'),
  };
  /** The pages of the Settings & tools menu: [id (a view), label, what it is, the Settings page it opens]. A page whose plugin is off
   *  leaves the menu. Settings comes first, split by scope: what changes only the open session, and what every session starts with
   *  (saved in the configuration file). The list of every session is the sidebar's (All sessions…), not the menu's. */
  const PAGES = [
    ['settings', 'This session’s settings', 'the model, budget and permissions of the open session only', 'models'],
    ['settings', 'Settings for every session', 'what every new session starts with (model, permission mode, GitHub access), agents, connections and configuration: saved in your configuration file', 'defaults'],
    null,
    ['plugins', 'Plugins', 'turn parts of Sleipnir on and off'],
    ['tools', 'Commands', 'every sleipnir command line, with a form (the agents’ own tools are under Plugins)'],
    ['memory', 'Memory', 'what the agents remember between sessions'],
    null,
    ['research', 'Research', 'deep research runs and the wikis they publish'],
    ['scan', 'Deep scan', 'deep scans of a repository and the findings verifiers confirmed'],
    ['pentest', 'Pentest', 'penetration tests of a live target'],
    null,
    ['schedule', 'Schedule', 'goals that run on their own at set times'],
    ['cache', 'Cache', 'how much of each prompt was read from the cache, and why not'],
  ];
  /** The tabs of the side panel: [id, label]. */
  const TABS = [['agents', 'Agents'], ['changes', 'Changes'], ['files', 'Files'], ['checkpoints', 'Checkpoints'], ['browser', 'Browser'], ['panels', 'Panels']];
  /** The tabs the panel shows now: Panels only while a plugin's web part sits in the panel slot (98i-ui-plugweb.js). */
  const shownTabs = () => TABS.filter(t => t[0] !== 'panels' || (SL.plugweb && SL.plugweb.count('panel') > 0));
  const WS_TABS = new Set(['changes', 'files', 'checkpoints']);
  const PREF_KEY = 'sleipnir.web.shell';
  /** The narrowest the side panel is dragged to, and the least the conversation keeps beside it. */
  const PANEL_MIN = 300, CHAT_MIN = 440;
  /** The least the side panel yields to in a window too narrow for both PANEL_MIN and CHAT_MIN (901–979 px with the sidebar open): the
   *  conversation keeps its least, the panel narrows instead (the grid's own floor for it, 40-shell.css). */
  const PANEL_FLOOR = 200;
  const pref = { side: 'open', panel: 'closed', tab: 'agents', wide: false, w: 0 };
  try { const o = JSON.parse(localStorage.getItem(PREF_KEY) || '{}'); if (o.side === 'open' || o.side === 'closed') pref.side = o.side; if (o.panel === 'open' || o.panel === 'closed') pref.panel = o.panel; if (TABS.some(t => t[0] === o.tab)) pref.tab = o.tab; pref.wide = !!o.wide; if (typeof o.w === 'number' && o.w >= PANEL_FLOOR && o.w <= 4000) pref.w = Math.round(o.w); } catch (e) { /* no storage: defaults */ }
  const save = () => { try { localStorage.setItem(PREF_KEY, JSON.stringify(pref)); } catch (e) { /* ignore */ } };
  const isPhone = () => window.innerWidth <= 900;
  /** whether a view's plugin is on (SL.plugins, 98c-ui-plugins.js; everything is on while there is no catalogue) */
  const viewOn = v => !v || !SL.plugins || SL.plugins.viewOn(v);

  /* the conversation is a view of its own that draws nothing: the chat pane stays mounted under the shell scope, and showing it only
     uncovers it (a page that is shown covers it) */
  SL.views.register({ name: 'chat', title: 'Conversation', nav: false, mount() {} });

  function mount(sc) {
    const app = $('#app');
    /* ---------- the conversation or a page ---------- */
    function paintView() {
      const v = SL.views.current, name = v ? v.name : 'chat', page = name !== 'chat';
      app.dataset.pv = page ? 'page' : 'chat'; $('#topBack').hidden = !page;
      $('#composer').inert = false;
      if (page && isPhone()) closeSide();
    }
    sc.on('view-mounted', paintView);

    /* ---------- the sidebar ---------- */
    function paintSide() {
      const open = isPhone() ? app.dataset.sideTmp === '1' : pref.side === 'open';
      app.dataset.side = open ? 'open' : 'closed'; $('#sideTog').setAttribute('aria-expanded', String(open)); $('#sideOpen').setAttribute('aria-expanded', String(open));
      $('#sideScrim').hidden = !(isPhone() && open);
    }
    function toggleSide(on) {
      /* on a narrow screen the sidebar and the side panel are both laid over the page: one at a time, so they never overlap */
      if (isPhone()) { const o = on != null ? on : app.dataset.sideTmp !== '1'; if (o) { app.dataset.sideTmp = '1'; closePanelPhone(); } else delete app.dataset.sideTmp; }
      else { pref.side = (on != null ? on : pref.side !== 'open') ? 'open' : 'closed'; save(); }
      paintSide(); refitPanel();   /* the sidebar takes room from the conversation: a dragged panel width fits again (and comes back when it opens up) */
    }
    function closeSide() { if (isPhone() && app.dataset.sideTmp === '1') { delete app.dataset.sideTmp; paintSide(); } }
    sc.listen($('#sideTog'), 'click', () => toggleSide(false));
    sc.listen($('#sideOpen'), 'click', () => toggleSide(true));
    sc.listen($('#sideScrim'), 'click', () => { closeSide(); closePanelPhone(); });

    /* ---------- the Settings & tools menu ---------- */
    const menuBtn = $('#menuBtn'); let menu = null;
    function closeMenu(refocus) { if (!menu) return; menu.remove(); menu = null; menuBtn.setAttribute('aria-expanded', 'false'); document.removeEventListener('pointerdown', away, true); document.removeEventListener('keydown', keyM, true); if (refocus) menuBtn.focus(); }
    const away = e => { if (menu && !menu.contains(e.target) && !menuBtn.contains(e.target)) closeMenu(false); };
    function keyM(e) {
      if (!menu) return; const its = $$('[role=menuitem]', menu), i = its.indexOf(document.activeElement);
      if (e.key === 'Escape') { e.preventDefault(); e.stopPropagation(); closeMenu(true); }
      else if (e.key === 'ArrowDown') { e.preventDefault(); e.stopPropagation(); its[(i + 1) % its.length].focus(); }
      else if (e.key === 'ArrowUp') { e.preventDefault(); e.stopPropagation(); its[(i + its.length - 1) % its.length].focus(); }
      else if (e.key === 'Home') { e.preventDefault(); e.stopPropagation(); its[0].focus(); }
      else if (e.key === 'End') { e.preventDefault(); e.stopPropagation(); its[its.length - 1].focus(); }
      else if (e.key === 'Tab') closeMenu(false);
    }
    function openMenu() {
      if (menu) { closeMenu(true); return; }
      const S = SL.sessions.active, cur = SL.views.current ? SL.views.current.name : '', mem = S && S.m ? (S.m.mem || 0) - ((S.ui && S.ui.memSeen) || 0) : 0, nb = S && S.m ? calc.counts(S.m).loud : 0;
      let h = '', sep = false;
      PAGES.forEach(p => { if (!p) { sep = true; return; } if (!viewOn(p[0])) return; if (sep && h) h += '<hr role="separator">'; sep = false;
        const badge = p[0] === 'memory' && mem > 0 ? '<span class="tag warm" title="new memory changes">+' + mem + '</span>' : p[0] === 'cache' && nb ? '<span class="tag warm" title="cache anomalies">' + nb + '</span>' : '';
        const to = p[3] ? p[0] + ':' + p[3] : p[0], here = p[3] ? cur === p[0] && (ui.setPage === p[3] || (p[3] === 'models' && ['models', 'budget', 'permissions'].indexOf(ui.setPage) >= 0) || (p[3] === 'defaults' && ['defaults', 'agents', 'providers', 'skills', 'config'].indexOf(ui.setPage) >= 0)) : cur === p[0];
        h += '<button role="menuitem" type="button" data-go="' + esc(to) + '"' + (here ? ' aria-current="page"' : '') + ' title="' + esc(p[2]) + '">' + ICONS[p[0]] + '<span>' + esc(p[1]) + (p[3] ? '<small class="nmd">' + esc(p[3] === 'models' ? 'applies to this session only' : 'saved for every new session') + '</small>' : '') + '</span>' + badge + '</button>'; });
      h += '<hr role="separator"><button role="menuitem" type="button" data-go="palette">' + ICONS.palette + '<span>Command palette</span></button><button role="menuitem" type="button" data-go="help">' + ICONS.help + '<span>Help and keys</span></button>';
      menu = U.mk('div', { class: 'popover navmenu', id: 'navMenu', role: 'menu', 'aria-label': 'Settings and tools' }, h);
      app.appendChild(menu); menuBtn.setAttribute('aria-expanded', 'true');
      const r = menuBtn.getBoundingClientRect(), ar = app.getBoundingClientRect(); menu.style.left = Math.max(8, r.left - ar.left) + 'px'; menu.style.bottom = (ar.bottom - r.top + 6) + 'px';
      document.addEventListener('pointerdown', away, true); document.addEventListener('keydown', keyM, true);
      const first = $('[role=menuitem]', menu); if (first) first.focus();
    }
    sc.listen(menuBtn, 'click', openMenu);
    sc.listen(app, 'click', e => { const b = e.target.closest('#navMenu [data-go]'); if (!b) return; closeMenu(false); go(b.dataset.go); });
    sc.onUnmount(() => closeMenu(false));

    /* ---------- the side panel ---------- */
    const panel = $('#panel'), body = $('#panelBody'), tabsEl = $('#panelTabs'), P = { tab: pref.tab, sc: null, mounted: '', sid: null, sig: '' };
    const phonePanel = () => isPhone() && app.dataset.panelTmp === '1';
    const open = () => (isPhone() ? phonePanel() : pref.panel === 'open');
    /** A panel width the window has room for: at most what leaves the conversation CHAT_MIN beside the sidebar, and at least PANEL_MIN
     *  where the window has room for it, else what is left (not under PANEL_FLOOR): the conversation's least wins. */
    function fitPanel(w) {
      const side = app.dataset.side === 'closed' ? 0 : ($('#side') ? $('#side').getBoundingClientRect().width : 260);
      const room = window.innerWidth - side - CHAT_MIN, least = Math.max(PANEL_FLOOR, Math.min(PANEL_MIN, room));
      return Math.round(Math.max(least, Math.min(w, room)));
    }
    /** The dragged width (kept as dragged) shown at what the window has room for now, which the grip reports as its value; the wide switch
     *  and the phone layout leave it aside. */
    function refitPanel() {
      const g = $('#panelGrip');
      if (pref.w && !pref.wide && !isPhone()) { const w = fitPanel(pref.w); app.style.setProperty('--panelw', w + 'px'); if (g) g.setAttribute('aria-valuenow', String(w)); }
      else { app.style.removeProperty('--panelw'); if (g) g.removeAttribute('aria-valuenow'); }
    }
    function paintPanel() {
      const o = open(); app.dataset.panel = o ? 'open' : 'closed'; panel.hidden = !o;
      if (pref.wide && !isPhone()) app.dataset.panelWide = '1'; else delete app.dataset.panelWide;
      /* a width the person dragged to holds while it fits the window; the wide switch and the phone layout leave it aside */
      refitPanel();
      $('#panelTog').setAttribute('aria-expanded', String(o)); $('#panelWide').setAttribute('aria-pressed', String(!!pref.wide)); $('#panelWide').title = pref.wide ? 'Narrow the side panel' : 'Widen the side panel';
      $('#panelWide').hidden = isPhone();
      $('#sideScrim').hidden = !(isPhone() && (o || app.dataset.sideTmp === '1'));
      paintTabs(SL.sessions.active); if (o) fill(SL.sessions.active); else unmountBody();
    }
    function paintTabs(S) {
      const m = S && S.m, c = S && ui.ws && ui.ws.counts ? ui.ws.counts(S) || {} : {}, act = m ? calc.active(m) : 0, kids = m ? calc.children(m).length : 0;
      const badge = { agents: act ? String(act) : kids ? String(kids) : '', changes: c.changed ? String(c.changed) : '', checkpoints: c.ckpts ? String(c.ckpts) : '' };
      if (P.tab === 'panels' && !shownTabs().some(t => t[0] === 'panels')) P.tab = 'agents';
      const h = shownTabs().map(([id, label]) => '<button type="button" role="tab" class="ptab" data-ptab="' + id + '" aria-selected="' + (P.tab === id) + '" aria-controls="' + (id === 'panels' ? 'pwPanels' : 'panelBody') + '">' + label + (badge[id] ? '<span class="pn">' + badge[id] + '</span>' : '') + '</button>').join('');
      if (tabsEl._h !== h) { tabsEl._h = h; tabsEl.innerHTML = h; }
      const pb = $('#panelBadge'), n = act; pb.hidden = !n || open(); pb.textContent = n ? String(n) : '';
    }
    function unmountBody() { if (P.sc) { P.sc.dispose(); P.sc = null; } P.mounted = ''; P.sig = ''; body.innerHTML = ''; }
    /** The plugins' panels live in a host of their own beside the body (their frames keep running while another tab is open): it shows
     *  instead of the body on the Panels tab. */
    function panelsHost(on) { const h = $('#pwPanels'); if (h) h.hidden = !on; body.hidden = !!on; }
    /** Draw the panel's tab: the agents tree, or the Workspace in panel mode (mounted once per session; another of its tabs is setTab). */
    function fill(S) {
      if (!S) return;
      panelsHost(P.tab === 'panels');
      if (P.tab === 'panels') { if (P.mounted !== 'panels') { unmountBody(); P.mounted = 'panels'; } P.sid = S.id; return; }
      if (P.tab === 'agents') {
        if (P.mounted !== 'agents' || P.sid !== S.id) { unmountBody(); P.mounted = 'agents'; P.sid = S.id; body.innerHTML = '<div class="agents-tab" id="agentsTree"></div>'; }
        const h = SL.agents ? SL.agents.treeHtml(S, S.m) : '', el = $('#agentsTree');
        if (el && P.sig !== h) {
          /* in place: a child's new line changes its row only, under the pointer and the focus; a row a move takes the focus from gets it back */
          P.sig = h; const a = document.activeElement, key = a && el.contains(a) ? a.getAttribute('data-key') : null;
          U.morph(el, h);
          if (key != null && document.activeElement !== a) { const r = el.querySelector('[data-key="' + CSS.escape(key) + '"]'); if (r) r.focus({ preventScroll: true }); }
        }
        return;
      }
      if (P.tab === 'browser') {
        if (P.mounted === 'browser' && P.sid === S.id) return;
        unmountBody(); P.sc = SL.makeScope(body, 'panel:browser'); P.mounted = 'browser'; P.sid = S.id;
        try { SL.browserTab.mount(P.sc, body, S); } catch (e) { console.error(e); }
        return;
      }
      if (P.mounted === 'ws' && P.sid === S.id) { if (ui.ws && ui.ws.setTab) ui.ws.setTab(P.tab); return; }
      unmountBody(); const def = SL.views.V.reg.workspace; if (!def) return;
      if (!viewOn('workspace')) { body.innerHTML = '<p class="stubnote" style="padding:16px">The Workspace plugin is turned off: Plugins turns it on.</p>'; P.mounted = 'off'; P.sid = S.id; return; }
      P.sc = SL.makeScope(body, 'panel:ws'); P.mounted = 'ws'; P.sid = S.id;
      if (S) { S.ui.ws = S.ui.ws || {}; S.ui.ws.tab = P.tab; }
      try { def.mount(P.sc, body, { tab: P.tab, __panel: true }, S); } catch (e) { console.error(e); }
      if (SL.data && SL.data.PAGES && SL.data.PAGES.workspace) SL.data.forPage('workspace');
    }
    function show(tab) {
      if (tab && TABS.some(t => t[0] === tab)) { P.tab = tab; pref.tab = tab; }
      if (isPhone()) { app.dataset.panelTmp = '1'; closeSide(); } else pref.panel = 'open';
      save(); paintPanel();
    }
    function close() { if (isPhone()) delete app.dataset.panelTmp; else pref.panel = 'closed'; save(); paintPanel(); }
    function closePanelPhone() { if (isPhone() && app.dataset.panelTmp === '1') { delete app.dataset.panelTmp; paintPanel(); } }
    function toggle(tab) { if (open() && (!tab || P.tab === tab)) close(); else show(tab || P.tab); }
    sc.listen($('#panelTog'), 'click', () => toggle());
    sc.listen($('#panelX'), 'click', () => { close(); $('#panelTog').focus(); });
    sc.listen($('#panelWide'), 'click', () => { pref.wide = !pref.wide; save(); paintPanel(); });
    /* the side panel's left edge resizes it: a drag (the width follows the pointer), the arrow keys (24 px a press), a double-click
       (the default width); the width is kept for this browser */
    const grip = $('#panelGrip');
    const setW = w => { pref.w = fitPanel(w); pref.wide = false; app.style.setProperty('--panelw', pref.w + 'px'); delete app.dataset.panelWide; $('#panelWide').setAttribute('aria-pressed', 'false'); grip.setAttribute('aria-valuenow', String(pref.w)); };
    let dragging = null; // the pointer that drags the grip: another one (a second finger) neither moves the panel nor ends the drag
    sc.listen(grip, 'pointerdown', e => {
      if (e.button !== 0 || isPhone() || dragging !== null) return; e.preventDefault();
      const id = e.pointerId; dragging = id;
      const right = app.getBoundingClientRect().right; document.body.classList.add('resizing');
      if (grip.setPointerCapture) try { grip.setPointerCapture(e.pointerId); } catch (err) { /* a synthetic pointer */ }
      const mine = ev => ev.pointerId === undefined || ev.pointerId === id;
      const move = ev => { if (mine(ev)) setW(right - ev.clientX); };
      /* the drag ends on the button's release, a cancelled pointer or a lost capture, whichever comes first, and once */
      let done = false;
      const up = ev => {
        if (done || ev && !mine(ev)) return; done = true; dragging = null;
        document.removeEventListener('pointermove', move); document.removeEventListener('pointerup', up); document.removeEventListener('pointercancel', up); grip.removeEventListener('lostpointercapture', up);
        document.body.classList.remove('resizing'); save();
      };
      document.addEventListener('pointermove', move); document.addEventListener('pointerup', up); document.addEventListener('pointercancel', up); grip.addEventListener('lostpointercapture', up);
    });
    sc.listen(grip, 'dblclick', () => { pref.w = 0; pref.wide = false; save(); paintPanel(); });
    sc.listen(grip, 'keydown', e => {
      if (e.key !== 'ArrowLeft' && e.key !== 'ArrowRight') return; e.preventDefault();
      /* from the width shown: a dragged one as the window fits it now (not the saved one it cuts), else the panel's own (the wide one too) */
      const shown = pref.w && !pref.wide ? fitPanel(pref.w) : (panel.getBoundingClientRect().width || 420);
      setW(shown + (e.key === 'ArrowLeft' ? 24 : -24)); save();
    });
    sc.listen(window, 'resize', refitPanel);
    sc.listen(tabsEl, 'click', e => { const b = e.target.closest('[data-ptab]'); if (b) show(b.dataset.ptab); });
    sc.listen(tabsEl, 'keydown', e => {
      if (e.key !== 'ArrowRight' && e.key !== 'ArrowLeft') return; const T = shownTabs(), i = T.findIndex(t => t[0] === P.tab), n = T[(i + (e.key === 'ArrowRight' ? 1 : T.length - 1)) % T.length][0];
      e.preventDefault(); show(n); const b = $('[data-ptab="' + n + '"]', tabsEl); if (b) b.focus();
    });
    sc.listen(body, 'click', e => { if (e.target.closest('[data-treefold]')) { const S = SL.sessions.active; S.ui.treeFold = !S.ui.treeFold; fill(S); return; } const r = e.target.closest('[data-reveal]'); if (r && SL.agents) { if (r.dataset.reveal === 'main') SL.agents.close(); else SL.agents.open(r.dataset.reveal); fill(SL.sessions.active); } });
    sc.update(S => { if (!S) return; paintTabs(S); if (open()) { if (P.sid !== S.id) { unmountBody(); } fill(S); } });
    sc.on('activated', () => { unmountBody(); if (open()) fill(SL.sessions.active); });
    sc.on('plugweb-changed', () => paintPanel());
    sc.listen(window, 'resize', () => { paintSide(); paintPanel(); });
    ui.panel = { show, close, toggle, get open() { return open(); }, get tab() { return P.tab; }, get wide() { return !!pref.wide; }, phone: isPhone, tabs: TABS.map(t => t[0]) };

    /* ---------- going somewhere ---------- */
    /** Go to id: a page (a view), a tab of the side panel (agents, changes, files, checkpoints, browser), the conversation, the palette or help. */
    function go(id) {
      if (/^settings:/.test(id) && ui.settingsPage) { ui.settingsPage(id.slice(9)); return true; }
      if (id === 'palette') { SL.palette.open(''); return true; }
      if (id === 'help') { ui.sheets.help(); return true; }
      if (id === 'chat' || id === 'radio') { SL.views.show('chat'); ui.messageManager(); return true; }
      if (id === 'agents' || id === 'browser' || id === 'panels' || WS_TABS.has(id)) { show(id); return true; }
      if (id === 'workspace') { show(WS_TABS.has(P.tab) ? P.tab : 'changes'); return true; }
      if (id === 'runner' || id === 'doctor') { SL.views.show(id); return true; }
      if (!SL.views.V.reg[id]) return false;
      SL.views.show(id); return true;
    }
    ui.nav = { go, pages: PAGES.filter(Boolean).map(p => p[0]).filter((id, i, a) => a.indexOf(id) === i), toggleSide, closeSide, menu: openMenu, closeMenu, ICONS };
    paintSide(); paintPanel(); paintView();
  }
  /** An agent was picked (a row of the Agents tab, a mention): a child opens in a pane of its own; the main agent is the conversation. */
  ui.focusAgent = function (id) { if (!id || !SL.agents) return; if (id === 'main') SL.agents.close(); else SL.agents.open(id); };
  ui.navMount = mount;
})(SL);
