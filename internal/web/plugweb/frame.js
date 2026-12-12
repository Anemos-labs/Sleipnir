/* The driver of a plugin web part's frame (GET /api/plugweb/frame). The page sends it the part's script and style sheet and the
 * page's colours; it runs the part, gives it the `sleipnir` object below, and passes it the session's events as the page sends them.
 * It tells the page its height, what the part logged, its errors, and, when asked, what it drew. The document is sandboxed with an
 * opaque origin and a policy that loads nothing and connects nowhere: a part can draw, animate and speak, and reach neither the page,
 * nor the API, nor the network.
 *
 * The part's API:
 *   sleipnir.root                 the element to draw into
 *   sleipnir.plugin               {id, title, slot, version}
 *   sleipnir.state                {speaking, busy, session}: what is true now
 *   sleipnir.on(type, fn)         subscribe; returns a function that unsubscribes. Types:
 *                                   text     {text, mid}: assistant text as it streams (each piece once)
 *                                   speaking {on}: the assistant's text is being written out (true) or done (false)
 *                                   busy     {on}: a turn runs (true) or the session waits for the person (false)
 *                                   tool     {name, agent, phase: 'start'|'end', ok}: a tool call of an agent
 *                                   session  {id, name}: the page shows another session (the state starts again)
 *                                   theme    {...}: the page's colours changed (also applied as CSS variables)
 *   sleipnir.report(value)        a JSON value of the part's own state, which an inspection of the part shows
 */
(function () {
  'use strict';
  var up = window.parent, started = false, listeners = {}, reported, budget = 100, P = { id: '', title: '', slot: '', version: '' };
  function post(m) { m.sl = 'plugweb'; try { up.postMessage(m, '*'); } catch (e) { /* the page is gone */ } }
  setInterval(function () { budget = 100; }, 1000);
  function fmt(v) {
    if (typeof v === 'string') return v;
    if (v instanceof Error) return (v.name || 'Error') + ': ' + v.message;
    try { var s = JSON.stringify(v); return s === undefined ? String(v) : s; } catch (e) { return String(v); }
  }
  function log(level, args) {
    if (budget <= 0) return; budget--;
    var t = Array.prototype.map.call(args, fmt).join(' ');
    post({ log: { level: level, text: t.length > 2000 ? t.slice(0, 2000) + '…' : t } });
  }
  ['log', 'info', 'warn', 'error', 'debug'].forEach(function (k) {
    var orig = console[k];
    console[k] = function () { log(k, arguments); if (orig) try { orig.apply(console, arguments); } catch (e) { /* none */ } };
  });
  window.addEventListener('error', function (e) {
    var where = e && e.lineno ? ' (line ' + e.lineno + (e.colno ? ':' + e.colno : '') + ')' : '';
    log('uncaught', [String(e && e.message || 'an error') + where]);
  });
  window.addEventListener('unhandledrejection', function (e) { log('uncaught', ['unhandled rejection: ' + fmt(e && e.reason)]); });

  var BASE = 'html{color-scheme:var(--scheme,light)}*{box-sizing:border-box}html,body{margin:0;padding:0;background:transparent;color:var(--fg);' +
    'font:13px/1.45 var(--f-ui,system-ui,sans-serif);overflow:hidden}#root{display:block}button{font:inherit;border:1px solid var(--line2);background:var(--raise);' +
    'color:var(--bright);border-radius:var(--r,6px);padding:4px 10px;cursor:pointer}button:hover{border-color:var(--accent)}' +
    ':focus-visible{outline:2px solid var(--accent);outline-offset:1px}';
  function colours(t) {
    if (!t) return;
    var r = document.documentElement.style;
    for (var k in t) if (Object.prototype.hasOwnProperty.call(t, k) && k.slice(0, 2) === '--' && typeof t[k] === 'string') r.setProperty(k, t[k]);
    if (t.scheme) r.setProperty('--scheme', t.scheme.indexOf('dark') >= 0 ? 'dark' : 'light');
  }
  var root = document.createElement('div'); root.id = 'root';
  var state = { speaking: false, busy: false, session: '' };
  function emit(type, data) {
    (listeners[type] || []).slice().forEach(function (fn) {
      try { fn(data); } catch (e) { log('uncaught', ['in a "' + type + '" listener: ' + fmt(e)]); }
    });
  }
  window.sleipnir = Object.freeze({
    root: root,
    plugin: P,
    state: state,
    on: function (type, fn) {
      if (typeof fn !== 'function') return function () {};
      (listeners[type] = listeners[type] || []).push(fn);
      return function () { var l = listeners[type] || []; var i = l.indexOf(fn); if (i >= 0) l.splice(i, 1); };
    },
    report: function (v) {
      try { var s = JSON.stringify(v); reported = s && s.length <= 8000 ? s : JSON.stringify({ tooLarge: true }); } catch (e) { reported = JSON.stringify({ unserialisable: String(e) }); }
    }
  });
  var last = -1;
  function size() {
    var h = Math.ceil(Math.max(root.getBoundingClientRect().height, root.scrollHeight));
    if (h !== last) { last = h; post({ h: h }); }
  }
  function start(d) {
    if (started) return; started = true;
    P.id = String(d.plugin && d.plugin.id || ''); P.title = String(d.plugin && d.plugin.title || ''); P.slot = String(d.plugin && d.plugin.slot || ''); P.version = String(d.plugin && d.plugin.version || '');
    Object.freeze(P);
    if (d.state) { state.speaking = !!d.state.speaking; state.busy = !!d.state.busy; state.session = String(d.state.session || ''); }
    var b = document.createElement('style'); b.textContent = BASE; document.head.appendChild(b);
    if (typeof d.style === 'string' && d.style) { var s = document.createElement('style'); s.textContent = d.style; document.head.appendChild(s); }
    document.body.appendChild(root);
    var js = document.createElement('script');
    js.textContent = String(d.script || '') + '\n//# sourceURL=plugin/' + encodeURIComponent(P.id) + '.js';
    document.body.appendChild(js);
    if (typeof ResizeObserver === 'function') new ResizeObserver(size).observe(root);
    size();
    post({ mounted: true });
  }
  function snapshot(req) {
    var r = document.documentElement.getBoundingClientRect();
    var html = root.innerHTML, text = root.innerText || root.textContent || '';
    post({ snap: req, data: { mounted: started, w: Math.round(r.width), h: Math.round(r.height), text: text.slice(0, 8000), html: html.slice(0, 16000), state: reported } });
  }
  window.addEventListener('message', function (ev) {
    if (ev.source !== up) return;
    var d = ev.data; if (!d || d.sl !== 'plugweb') return;
    if (d.theme) { colours(d.theme); if (started) emit('theme', d.theme); }
    if (d.init) { colours(d.init.theme); start(d.init); return; }
    if (d.ev && typeof d.ev.type === 'string') {
      var e = d.ev;
      if (e.type === 'speaking') state.speaking = !!e.on;
      else if (e.type === 'busy') state.busy = !!e.on;
      else if (e.type === 'session') { state.session = String(e.id || ''); state.speaking = false; state.busy = !!e.busy; }
      emit(e.type, e);
      return;
    }
    if (typeof d.snap === 'string') snapshot(d.snap);
  });
  post({ ready: true });
})();
