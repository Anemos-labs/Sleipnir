/* 98i-ui-plugweb.js: SL.plugweb, the plugins' web parts (internal/web/plugweb, docs/PLUGINS.md "Web parts").
 *
 * A part is a plugin's script and style sheet, run in a sandboxed frame (GET /api/plugweb/frame, an opaque origin that loads and reaches
 * nothing) in one of three slots: the Panels tab of the side panel (panel), a band over the conversation (band), or a small square at
 * the lower right corner of the conversation (avatar). The page gets the parts from GET /api/plugweb at boot and from "plugweb" frames
 * of the stream afterwards: a put of a part it shows already (a new version: its files changed) makes a new frame beside the old one,
 * which goes when the new one has run, so the part changes in place and nothing else on the page moves or reloads.
 *
 * What a frame learns is what the conversation of the open session shows: its main agent's text as it streams, whether that text is
 * being written out (speaking), whether a turn runs (busy), each tool call's name and outcome, and which session is open. It never gets
 * the session's id of the server's state, a credential, the composer or the DOM of the page. A frame tells the page its height, its
 * console lines and errors (sent on to the server, where an inspection of the part reads them) and, when the server asks, what it drew.
 * Nothing else a frame sends is read. */
(function (SL) {
  'use strict';
  if (typeof document === 'undefined') return;
  const U = SL.u, esc = U.esc;
  const dict = () => Object.create(null);   /* keyed by plugin id: an id such as constructor must not meet Object.prototype */
  const PW = SL.plugweb = { parts: dict(), frames: dict(), hidden: dict(), SLOTS: ['panel', 'band', 'avatar'] };
  /* each id: { part, wrap (the slot's element), cur (the frame that runs), next (a new version's frame, until it has run), logs (to send) } */
  const live = PW.frames;
  const theme = () => { const cs = getComputedStyle(document.documentElement), v = {}; ['--bg', '--bg2', '--panel', '--panel2', '--raise', '--well', '--line', '--line2', '--fg', '--fg2', '--dim', '--faint', '--bright', '--accent', '--accent-a', '--on-accent', '--ok', '--warm', '--err', '--info', '--f-ui', '--f-num', '--r', '--r-lg'].forEach(n => { v[n] = cs.getPropertyValue(n).trim(); }); v.scheme = cs.getPropertyValue('color-scheme').trim(); return v; };
  const clampH = (slot, h, part) => slot === 'avatar' ? avatarSize(part) : Math.max(24, Math.min(slot === 'band' ? Math.max(48, Math.round(innerHeight / 3)) : 1200, Math.ceil(h)));
  const avatarSize = part => Math.max(48, Math.min(320, (part && part.height) || 160));

  /* ---------------------------------------------------------------- the slots ---------------------------------------------------------------- */
  /** The element of a slot, made the first time it is needed: the band over the conversation, the avatar corner, and the Panels host of
   *  the side panel (which is never taken out of the page, so a panel's frame keeps running while another tab of the panel is open). */
  function slotEl(slot) {
    if (slot === 'band') {
      let el = document.getElementById('pwBand');
      if (!el) { const chat = document.getElementById('chat'), tw = chat && chat.querySelector('.talkwrap'); if (!tw) return null; el = U.mk('div', { id: 'pwBand', class: 'pw-band', role: 'region', 'aria-label': 'Plugin bands' }); chat.insertBefore(el, tw); }
      return el;
    }
    if (slot === 'avatar') {
      let el = document.getElementById('pwAvatar');
      if (!el) { const tw = document.querySelector('#chat .talkwrap'); if (!tw) return null; el = U.mk('div', { id: 'pwAvatar', class: 'pw-avatar', role: 'region', 'aria-label': 'Plugin avatars' }); tw.appendChild(el); }
      return el;
    }
    let el = document.getElementById('pwPanels');
    if (!el) { const panel = document.getElementById('panel'); if (!panel) return null; el = U.mk('div', { id: 'pwPanels', class: 'pw-panels', role: 'tabpanel', 'aria-label': 'Plugin panels', hidden: '' }); panel.appendChild(el); }
    return el;
  }
  function paintSlots() {
    ['band', 'avatar'].forEach(s => { const el = document.getElementById(s === 'band' ? 'pwBand' : 'pwAvatar'); if (el) el.hidden = !Object.values(live).some(x => x.part.slot === s && !PW.hidden[x.part.id]); });
    const p = document.getElementById('pwPanels'); if (p) { const empty = p.querySelector('.pw-empty'); if (empty) empty.hidden = PW.count('panel') > 0; }
  }
  /** How many parts the slot holds. */
  PW.count = slot => Object.values(live).filter(x => x.part.slot === slot).length;

  /* ---------------------------------------------------------------- frames ---------------------------------------------------------------- */
  function newFrame(part) {
    const f = document.createElement('iframe');
    f.className = 'pw-frame'; f.setAttribute('sandbox', 'allow-scripts'); f.setAttribute('src', '/api/plugweb/frame'); f.setAttribute('referrerpolicy', 'no-referrer');
    f.title = part.title || part.id; f.dataset.pw = part.id; f.dataset.ver = part.version;
    f.style.height = (part.slot === 'avatar' ? avatarSize(part) : Math.max(24, part.height || 48)) + 'px';
    if (part.slot === 'avatar') f.style.width = avatarSize(part) + 'px';
    return f;
  }
  function wrapFor(part) {
    const box = slotEl(part.slot); if (!box) return null;
    const w = U.mk('div', { class: 'pw-part pw-' + part.slot, 'data-pw': part.id });
    w.innerHTML = '<div class="pw-h"><span class="pw-t" title="' + esc('plugin ' + part.id + (part.dev ? ', loaded by an agent' : '')) + '">' + esc(part.title || part.id) + (part.dev ? ' <span class="tag">dev</span>' : '') + '</span>' +
      '<button type="button" class="pw-x" data-pw-hide="' + esc(part.id) + '" aria-label="Hide ' + esc(part.title || part.id) + ' until the page is opened again" title="Hide until the page is opened again">×</button></div><div class="pw-b"></div>';
    box.appendChild(w); return w;
  }
  /** Show a part, or swap in its new version. */
  function put(part) {
    if (!part || typeof part.id !== 'string' || PW.SLOTS.indexOf(part.slot) < 0) return;
    const had = live[part.id];
    if (had && had.part.version === part.version && had.part.slot === part.slot) return;
    if (had && had.part.slot !== part.slot) remove(part.id);
    let x = live[part.id];
    if (!x) { const wrap = wrapFor(part); if (!wrap) return; x = live[part.id] = { part, wrap, cur: null, next: null, logs: [], timer: 0 }; }
    if (x.part !== part && x.part.version !== part.version) { clearTimeout(pending[part.id]); delete pending[part.id]; flush(part.id); }   /* the lines of the old version go out under its name */
    x.part = part; PW.parts[part.id] = part; touched[part.id] = ++seq;
    x.wrap.querySelector('.pw-t').firstChild.textContent = part.title || part.id;
    const body = x.wrap.querySelector('.pw-b'), old = body.querySelector('.pw-err'); if (old) old.remove();
    if (part.error) {
      if (x.next) { x.next.remove(); x.next = null; }
      if (x.cur) { x.cur.remove(); x.cur = null; }
      body.insertAdjacentHTML('beforeend', '<div class="pw-err" role="alert">' + esc(part.title || part.id) + ' does not run: ' + esc(part.error) + '</div>');
    } else {
      if (x.next) x.next.remove();
      const f = newFrame(part); x.next = f;
      if (x.cur) f.classList.add('pw-pending');
      body.appendChild(f);
      /* a frame says it has run once its script has (a script that throws has run too: its error is reported), so only a frame that
       * starts slowly, never loads, or whose script never returns gets here; the version on disk then takes the place, so the page does
       * not go on showing code the files no longer hold. A frame that cannot answer leaves an inspection saying no open page answered */
      clearTimeout(x.timer); x.timer = setTimeout(() => promote(part.id, f), 3000);
    }
    x.wrap.hidden = !!PW.hidden[part.id]; paintSlots(); bump();
  }
  /** The new version's frame takes the old one's place: once it says it has run, or when the 3 s wait for that runs out (then it may
   *  not have run at all). */
  function promote(id, f) {
    const x = live[id]; if (!x || x.next !== f) return;
    clearTimeout(x.timer); if (x.cur && x.cur !== f) x.cur.remove();
    f.classList.remove('pw-pending'); x.cur = f; x.next = null;
    if (x.asked) { const req = x.asked; x.asked = null; send(f, { snap: req }); }   /* an inspection waited for this version */
  }
  function remove(id) {
    touched[id] = ++seq;
    const x = live[id]; if (!x) return;
    clearTimeout(x.timer); flush(id); x.wrap.remove(); delete live[id]; delete PW.parts[id]; paintSlots(); bump();
  }
  /** Replace every part with the server's list. since, when given, is the seq at which the list was asked for: a part a stream frame
   *  put or removed after that is newer than the list and is left as the frame made it. */
  function setAll(parts, since) {
    const fresh = id => since === undefined || !(touched[id] > since);
    const want = dict(); (Array.isArray(parts) ? parts : []).forEach(p => { if (p && typeof p.id === 'string') { want[p.id] = true; if (fresh(p.id)) put(p); } });
    Object.keys(live).forEach(id => { if (!want[id] && fresh(id)) remove(id); });
  }
  /* seq counts puts and removals; touched[id] is the seq of the part's last one */
  let seq = 0; const touched = dict();
  const bump = () => { if (SL.bus) SL.bus.emit('plugweb-changed'); };
  const frameOf = src => { for (const id in live) { const x = live[id]; if (x.cur && x.cur.contentWindow === src) return { x, f: x.cur }; if (x.next && x.next.contentWindow === src) return { x, f: x.next }; } return null; };
  const send = (f, m) => { try { m.sl = 'plugweb'; f.contentWindow.postMessage(m, '*'); } catch (e) { /* not loaded yet */ } };
  const each = m => Object.values(live).forEach(x => { if (x.cur) send(x.cur, Object.assign({}, m)); if (x.next) send(x.next, Object.assign({}, m)); });

  /* ---------------------------------------------------------------- what the frames say ---------------------------------------------------------------- */
  addEventListener('message', ev => {
    const d = ev.data; if (!d || d.sl !== 'plugweb') return;
    const hit = frameOf(ev.source); if (!hit) return;
    const { x, f } = hit, part = x.part;
    if (d.ready === true) { send(f, { init: { script: part.script || '', style: part.style || '', theme: theme(), state: feed.state(), plugin: { id: part.id, title: part.title, slot: part.slot, version: part.version } } }); return; }
    if (d.mounted === true) { if (x.next === f) promote(part.id, f); return; }
    if (typeof d.h === 'number' && isFinite(d.h)) { f.style.height = clampH(part.slot, d.h, part) + 'px'; return; }
    if (d.log && typeof d.log === 'object' && f.dataset.ver === part.version) {
      const level = ['log', 'info', 'warn', 'error', 'debug', 'uncaught'].indexOf(d.log.level) >= 0 ? d.log.level : 'log';
      x.logs.push({ level, text: String(d.log.text == null ? '' : d.log.text).slice(0, 2000) }); if (x.logs.length > 200) x.logs.splice(0, x.logs.length - 200);
      schedule(part.id); return;
    }
    if (typeof d.snap === 'string' && d.data && typeof d.data === 'object') answer(x, f, d.snap, d.data);
  });
  /* console lines and errors go to the server in batches, so that an inspection of the part reads them */
  const pending = dict();
  function schedule(id) { if (pending[id]) return; pending[id] = setTimeout(() => { delete pending[id]; flush(id); }, 300); }
  function flush(id) {
    const x = live[id]; if (!x || !x.logs.length) return;
    const logs = x.logs.splice(0); SL.api.post('/api/plugweb/report', { id, version: x.part.version, logs });
  }
  const shown = el => !!(el && el.getClientRects().length && !el.closest('[hidden]'));
  function answer(x, f, req, data) {
    let state; try { state = typeof data.state === 'string' ? JSON.parse(data.state) : undefined; } catch (e) { state = undefined; }
    const S = SL.sessions && SL.sessions.active;
    const snap = { mounted: !!data.mounted, visible: shown(f), hidden: !!PW.hidden[x.part.id], w: +data.w || 0, h: +data.h || 0, text: String(data.text || '').slice(0, 8000), html: String(data.html || '').slice(0, 16000), session: S ? String(S.name || S.id) : '' };
    if (state !== undefined) snap.state = state;
    /* the lines not sent yet go with the answer, so that the inspection that asked for it reads them */
    clearTimeout(pending[x.part.id]); delete pending[x.part.id];
    if (f.dataset.ver !== x.part.version) flush(x.part.id);   /* the buffered lines are the newest version's, not this frame's */
    SL.api.post('/api/plugweb/report', { id: x.part.id, version: f.dataset.ver, req, snap, logs: f.dataset.ver === x.part.version ? x.logs.splice(0) : [] });
  }
  /** The server asks what the part id drew: the frame that runs its newest version answers (one that is still starting answers once it
   *  has run); a part with no frame answers that it is not mounted. A frame that never runs does not answer, and the server's
   *  inspection then says no open page answered. */
  function inspect(id, req) {
    const x = live[id]; if (!x) return;
    if (x.next) { x.asked = req; return; }
    if (x.cur) { send(x.cur, { snap: req }); return; }
    SL.api.post('/api/plugweb/report', { id, version: x.part.version, req, snap: { mounted: false, visible: false, hidden: !!PW.hidden[id], w: 0, h: 0 } });
  }

  /* ---------------------------------------------------------------- the feed ---------------------------------------------------------------- */
  /** What the frames are told of the open session: speaking lasts while the text written so far is being typed out (at the message's
   *  rate, as the conversation types it), busy while a turn runs. */
  const feed = PW.feed = {
    speaking: false, busy: false, until: 0, timer: 0, sid: '',
    state() { return { speaking: feed.speaking, busy: feed.busy, session: feed.sid }; },
    speak(chars, rate) {
      const now = Date.now(), r = Math.max(10, Math.min(400, +rate || 70));
      feed.until = Math.min(Math.max(feed.until, now) + chars / r * 1000, now + 30000);
      if (!feed.speaking) { feed.speaking = true; each({ ev: { type: 'speaking', on: true } }); }
      clearTimeout(feed.timer); feed.timer = setTimeout(feed.quiet, Math.max(0, feed.until - now) + 120);
    },
    quiet() { clearTimeout(feed.timer); feed.until = 0; if (feed.speaking) { feed.speaking = false; each({ ev: { type: 'speaking', on: false } }); } },
    setBusy(on) { if (feed.busy !== !!on) { feed.busy = !!on; each({ ev: { type: 'busy', on: feed.busy } }); } }
  };
  /** One live event of a session; only the open session's reach the frames. */
  PW.onEvent = function (S, ev) {
    if (!S || !ev || S !== (SL.sessions && SL.sessions.active) || S.replay) return;
    /* whether a turn runs is kept with no part shown too, so that a part that arrives in the middle of a turn starts knowing it */
    if (ev.k === 'turn') { if (ev.s === 'start') feed.setBusy(true); else if (ev.s === 'end') feed.setBusy(false); return; }
    if (ev.k === 'final') { feed.setBusy(false); return; }
    /* the main agent's message is kept with no part shown too, so that a part that mounts in the middle of it gets the rest */
    if (ev.k === 'say' && ev.who === 'main' && typeof ev.text === 'string') S._pwMid = ev.mid || null;
    if (!Object.keys(live).length) return;
    switch (ev.k) {
      case 'say':
        if (ev.who !== 'main' || typeof ev.text !== 'string') return;
        each({ ev: { type: 'text', text: ev.text.slice(0, 16384), mid: String(ev.mid || '') } }); feed.speak(ev.text.length, ev.rate);
        return;
      case 'more':
        if (typeof ev.text !== 'string' || !ev.text || !ev.mid || ev.mid !== S._pwMid) return;
        each({ ev: { type: 'text', text: ev.text.slice(0, 16384), mid: String(ev.mid) } }); feed.speak(ev.text.length, 70);
        return;
      case 'tool':
        each({ ev: { type: 'tool', name: String(ev.name || ''), agent: String(ev.id || ''), phase: ev.running ? 'start' : 'end', ok: ev.running ? undefined : ev.ok !== false } });
        return;
    }
  };
  function sessionChanged() {
    const S = SL.sessions && SL.sessions.active; feed.quiet();
    feed.sid = S ? String(S.name || S.id) : ''; feed.busy = !!(S && S.m && S.m.turn);
    each({ ev: { type: 'session', id: feed.sid, name: S ? String(S.name || '') : '', busy: feed.busy } });
  }

  /* ---------------------------------------------------------------- boot ---------------------------------------------------------------- */
  /** Fetch the parts (at boot and when the stream comes back: a frame may have been missed meanwhile). */
  PW.load = async function () { const since = seq, r = await SL.api.get('/api/plugweb'); if (r.ok && r.data) setAll(r.data.parts, since); return r; };
  PW.put = put; PW.remove = remove; PW.setAll = setAll; PW.inspect = inspect; PW.seq = () => seq;
  PW.mount = function (sc) {
    slotEl('band'); slotEl('avatar'); const panels = slotEl('panel');
    if (panels && !panels.querySelector('.pw-empty')) panels.insertAdjacentHTML('afterbegin', '<p class="pw-empty dim">No plugin shows a panel.</p>');
    paintSlots();
    if (SL.live && SL.live.H) SL.live.H.plugweb = d => { if (!d) return; if (d.op === 'put') put(d.part); else if (d.op === 'remove') remove(d.id); else if (d.op === 'inspect' && typeof d.id === 'string' && typeof d.req === 'string') inspect(d.id, d.req); };
    sc.on('live-ev', o => PW.onEvent(o.S, o.ev));
    sc.on('activated', sessionChanged);
    sc.on('theme', () => each({ theme: theme() }));
    sc.on('conn', s => { if (s === 'open') PW.load(); });
    sc.listen(document, 'click', e => { const b = e.target.closest && e.target.closest('[data-pw-hide]'); if (!b) return; const id = b.dataset.pwHide; PW.hidden[id] = true; const x = live[id]; if (x) x.wrap.hidden = true; paintSlots(); bump(); });
    sessionChanged(); PW.load();
  };
})(SL);
