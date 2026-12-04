/* 98h-ui-browser.js: SL.browserTab, the side panel's Browser tab. It shows the session's browser live: the page an agent works on
 * (a picture fetched again every second and a half while the tab is open: GET .../browser/shot), its address, its tabs and which
 * agent acted in it last (GET .../browser). The person drives it with the address bar, back, forward and reload
 * (POST .../browser/navigate), and points: a click marks a spot, a drag a box, the note says what is wrong, and Send hands the main
 * agent a message with the page, the element there and a crop of the picture with the spot marked (POST .../browser/point, then
 * the message is sent like any other). Nothing here changes the agents' tabs except the person's own navigation. */
(function (SL) {
  'use strict';
  const U = SL.u, { $, esc } = U, ui = SL.ui = SL.ui || {};
  const EVERY = 1500;
  /** what each session's tab shows: the browser's state, the tab shown, the pointing being written */
  const B = new Map();
  const st = S => { if (!B.has(S.id)) B.set(S.id, { state: null, tab: '', point: null, note: '', err: '' }); return B.get(S.id); };
  const ago = iso => { if (!iso) return ''; const s = Math.max(0, Math.round((Date.now() - Date.parse(iso)) / 1000)); return s < 60 ? s + ' s ago' : Math.round(s / 60) + ' min ago'; };
  const cur = b => { const tabs = (b.state && b.state.tabs) || []; return tabs.find(t => t.id === b.tab) || tabs.find(t => t.id === (b.state && b.state.focus)) || tabs[tabs.length - 1] || null; };

  const BAR = '<form class="brw-bar" data-brw-go><button type="button" class="btn sm" data-brw="back" title="Back" aria-label="Back">‹</button>' +
    '<button type="button" class="btn sm" data-brw="forward" title="Forward" aria-label="Forward">›</button>' +
    '<button type="button" class="btn sm" data-brw="reload" title="Reload" aria-label="Reload">↻</button>' +
    '<label class="brw-url"><span class="sr">Address</span><input name="url" type="text" inputmode="url" autocomplete="off" spellcheck="false" placeholder="http://localhost:5173/"></label>' +
    '<button type="submit" class="btn sm">Open</button></form>';

  function mount(sc, root, S) {
    const b = st(S);
    root.innerHTML = '<div class="brw" id="brw">' + BAR + '<div class="brw-tabs" role="tablist" aria-label="Browser tabs"></div><p class="brw-meta"></p>' +
      '<div class="brw-view" hidden><div class="brw-stage"><img class="brw-img" alt="" draggable="false"><div class="brw-mark" hidden></div></div></div>' +
      '<div class="brw-empty"></div>' +
      '<form class="brw-point" hidden data-brw-point><p class="brw-where"></p><label class="lab" for="brwNote">What should the agent do here?</label>' +
      '<textarea id="brwNote" rows="3" placeholder="This button overlaps the total; the text is cut off on a phone…"></textarea>' +
      '<div class="row2"><button type="submit" class="btn sm pri">Send to the agent</button><button type="button" class="btn sm" data-brw="unpoint">Cancel</button></div></form>' +
      '<p class="brw-hint">Click a spot or drag a box on the page to point the agent at it, or <button type="button" class="btn lnk" data-brw="whole">write about the whole page</button>.</p></div>';
    const el = sel => $(sel, root), img = el('.brw-img'), stage = el('.brw-stage'), mark = el('.brw-mark'), form = el('.brw-point'), note = el('#brwNote');
    let loading = false, drag = null;

    const api = () => SL.api, path = p => api().tab(S.id) + '/browser' + (p || '');
    function paint() {
      const s = b.state, t = cur(b), view = el('.brw-view'), empty = el('.brw-empty'), meta = el('.brw-meta');
      const tabs = (s && s.tabs) || [];
      const tabsEl = el('.brw-tabs'), th = tabs.length > 1 ? tabs.map(x => '<button type="button" role="tab" class="chip' + (t && x.id === t.id ? ' on' : '') + '" aria-selected="' + !!(t && x.id === t.id) + '" data-brw-tab="' + esc(x.id) + '" title="' + esc(x.url) + '">' + esc(x.id) + ' · ' + esc(x.agent) + '</button>').join('') : '';
      if (tabsEl._h !== th) { tabsEl._h = th; tabsEl.innerHTML = th; } /* a chip that has the focus keeps it while nothing changed */
      const url = el('input[name=url]'); if (t && document.activeElement !== url) url.value = t.url === 'about:blank' ? '' : t.url;
      ['back', 'forward', 'reload'].forEach(k => { const x = $('[data-brw="' + k + '"]', root); if (x) x.disabled = !t; });
      if (!s || s.off || !t) {
        view.hidden = true; empty.hidden = false; meta.textContent = '';
        empty.innerHTML = b.err ? '<p class="stubnote">' + esc(b.err) + '</p>' : !s ? '<p class="stubnote">Loading…</p>' : s.off ? '<p class="stubnote">The Browser plugin is off in this session: Plugins turns it on.</p>' :
          '<p class="stubnote"><b>No page is open.</b> The agents open pages with their browser tool' + (s.running ? '' : ', which starts the browser the first time') + '; you can open one with the address bar.' + (s.offline ? ' This session’s sandbox has no network: only the project’s files open.' : '') + '</p>';
        el('.brw-hint').hidden = true; return;
      }
      view.hidden = false; empty.hidden = true; el('.brw-hint').hidden = false;
      meta.innerHTML = '<b>' + esc(t.id) + '</b> · <span title="' + esc(t.url) + '">' + esc(t.title || t.url) + '</span> · ' + (t.agent === 'you' ? 'you' : 'driven by <b>' + esc(t.agent) + '</b>') +
        (t.action ? ' · ' + esc(t.action) + ' ' + esc(ago(t.actedAt)) : '') + ' · ' + t.width + '×' + t.height + (t.mobile ? ' phone' : '');
      img.alt = 'The page in ' + t.id + ': ' + (t.title || t.url);
      stage.style.aspectRatio = t.width + ' / ' + t.height;
      paintMark(t);
    }
    /** the spot or box being pointed at, over the picture, in percent of the page */
    function paintMark(t) {
      const p = b.point; if (!p || !t || p.tab !== t.id) { mark.hidden = true; form.hidden = true; el('.brw-hint').hidden = !t; return; }
      el('.brw-hint').hidden = true; mark.hidden = false; mark.className = 'brw-mark' + (p.w || p.h ? ' box' : ' dot');
      Object.assign(mark.style, { left: (p.x / t.width * 100) + '%', top: (p.y / t.height * 100) + '%', width: (p.w / t.width * 100) + '%', height: (p.h / t.height * 100) + '%' });
      form.hidden = false;
      el('.brw-where').textContent = p.whole ? 'The whole page of ' + t.id + '.' : (p.w || p.h ? 'The box from (' + Math.round(p.x) + ', ' + Math.round(p.y) + '), ' + Math.round(p.w) + '×' + Math.round(p.h) : 'The spot (' + Math.round(p.x) + ', ' + Math.round(p.y) + ')') + ' of ' + t.id + '.';
    }
    async function poll() {
      if (!SL.api) return;
      const r = await api().get(path(), { noRetry: true, timeout: 8000 });
      if (!sc.alive) return;
      if (r.ok) { b.state = r.data; b.err = ''; } else b.err = r.message || 'the browser’s state could not be read';
      paint(); shot();
    }
    /** fetch a new picture of the tab shown, one at a time */
    function shot() {
      const t = cur(b); if (!t || loading || document.hidden) return;
      loading = true;
      img.src = path('/shot?tab=' + encodeURIComponent(t.id) + '&n=' + Date.now());
    }
    sc.listen(img, 'load', () => { loading = false; });
    sc.listen(img, 'error', () => { loading = false; });

    /* pointing: a click marks a spot, a drag a box; the coordinates are CSS pixels of the page */
    const at = e => { const t = cur(b), r = img.getBoundingClientRect(); if (!t || !r.width) return null; return { x: Math.max(0, Math.min(t.width - 1, (e.clientX - r.left) / r.width * t.width)), y: Math.max(0, Math.min(t.height - 1, (e.clientY - r.top) / r.height * t.height)) }; };
    sc.listen(stage, 'pointerdown', e => { if (e.button !== 0) return; const p = at(e); if (!p) return; e.preventDefault(); drag = { x0: p.x, y0: p.y }; try { stage.setPointerCapture(e.pointerId); } catch (x) { /* not capturable */ } });
    /** the spot, or the box from where the drag began to p */
    const area = (t, p) => { const w = Math.abs(p.x - drag.x0), h = Math.abs(p.y - drag.y0); return w + h > 8 ? { tab: t.id, x: Math.min(p.x, drag.x0), y: Math.min(p.y, drag.y0), w, h } : { tab: t.id, x: drag.x0, y: drag.y0, w: 0, h: 0 }; };
    sc.listen(stage, 'pointermove', e => { if (!drag) return; const p = at(e), t = cur(b); if (!p || !t) return; b.point = area(t, p); paintMark(t); });
    sc.listen(stage, 'pointerup', e => { if (!drag) return; const t = cur(b), p = at(e) || { x: drag.x0, y: drag.y0 }; if (t) b.point = area(t, p); drag = null; paintMark(t); note.focus(); });
    sc.listen(stage, 'pointercancel', () => { drag = null; });
    sc.listen(form, 'submit', async e => {
      e.preventDefault(); const p = b.point, t = cur(b); if (!p || !t) return;
      const btn = $('button[type=submit]', form); btn.disabled = true;
      const r = await api().post(path('/point'), { tab: p.tab, x: p.x, y: p.y, w: p.w, h: p.h, note: note.value.trim() });
      btn.disabled = false; if (!sc.alive) return;
      if (!r.ok) { ui.toast(r.message || 'the pointing could not be made', 'err'); return; }
      const sent = SL.act.send(r.data.text, S.id);
      if (sent && sent.ok === false) { ui.toast(sent.why || 'the message could not be sent', 'warm'); return; }
      b.point = null; note.value = ''; paintMark(t); ui.toast('sent to the main agent: the page, the element and a picture of the spot', 'ok');
    });
    sc.listen(note, 'keydown', e => { if (e.key === 'Escape') { e.stopPropagation(); b.point = null; paintMark(cur(b)); } else if (e.key === 'Enter' && (e.ctrlKey || e.metaKey)) { e.preventDefault(); form.requestSubmit(); } });

    /* the person's own navigation */
    async function nav(body) {
      const t = cur(b); const r = await api().post(path('/navigate'), Object.assign({ tab: t ? t.id : '' }, body), { timeout: 60000 });
      if (!sc.alive) return; if (!r.ok) ui.toast(r.message || 'the browser did not go there', 'warm'); else { b.state = r.data; b.point = null; paint(); }
      loading = false; shot();
    }
    sc.listen(el('[data-brw-go]'), 'submit', e => { e.preventDefault(); const u = el('input[name=url]').value.trim(); if (u) nav({ url: u }); });
    sc.listen(root, 'click', e => {
      const k = e.target.closest('[data-brw]'), tb = e.target.closest('[data-brw-tab]');
      if (tb) { b.tab = tb.dataset.brwTab; b.point = null; api().post(path('/navigate'), { tab: b.tab, action: 'focus' }); paint(); loading = false; shot(); return; }
      if (!k) return; const what = k.dataset.brw;
      if (what === 'unpoint') { b.point = null; paintMark(cur(b)); return; }
      if (what === 'whole') { const t = cur(b); if (t) { b.point = { tab: t.id, x: 0, y: 0, w: t.width, h: t.height, whole: true }; paintMark(t); note.focus(); } return; }
      nav({ action: what });
    });
    sc.interval(poll, EVERY);
    poll();
  }

  SL.browserTab = { mount, state: S => st(S) };
})(SL);
