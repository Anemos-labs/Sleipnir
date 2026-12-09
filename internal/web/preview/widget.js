/* The widget frame's driver (GET /api/preview/widget). The page sends it the HTML of an interactive view an agent wrote and the page's
 * colours; it puts the view in this document, runs its inline scripts in order, and says how tall the document is. The document is
 * sandboxed with an opaque origin and a policy that loads nothing and connects nowhere, so a view can compute and draw but can reach
 * neither the page nor the network. Its one way out is sleipnir.ask(text), which asks the page to put text in the message box: the
 * person reads it there and sends it or not. */
(function () {
  'use strict';
  var up = window.parent, started = false;
  function post(m) { m.sl = 'widget'; try { up.postMessage(m, '*'); } catch (e) { /* the page is gone */ } }
  var BASE = 'html{color-scheme:var(--scheme,light)}*{box-sizing:border-box}body{margin:0;padding:16px 18px;background:transparent;color:var(--fg);' +
    'font:14px/1.5 var(--f-ui,system-ui,sans-serif)}h1,h2,h3{color:var(--bright);line-height:1.25;margin:0 0 .5em}h1{font-size:20px}h2{font-size:17px}h3{font-size:15px}' +
    'p{margin:0 0 .7em}button{font:inherit;font-weight:500;border:1px solid var(--line2);background:var(--raise);color:var(--bright);border-radius:var(--r,6px);padding:6px 12px;cursor:pointer}' +
    'button:hover{border-color:var(--accent)}button.primary{background:var(--accent);border-color:var(--accent);color:var(--on-accent)}' +
    'input,select,textarea{font:inherit;color:var(--fg);background:var(--well);border:1px solid var(--line2);border-radius:var(--r,6px);padding:5px 8px}' +
    'input[type=range]{accent-color:var(--accent);padding:0;background:none;border:0}input[type=checkbox],input[type=radio]{accent-color:var(--accent)}' +
    'label{color:var(--fg2)}table{border-collapse:collapse}th,td{border-bottom:1px solid var(--line);padding:5px 10px;text-align:left}th{color:var(--bright)}' +
    'code{font:12.5px var(--f-num,monospace);background:var(--raise);padding:.1em .35em;border-radius:4px}.muted{color:var(--dim)}' +
    ':focus-visible{outline:2px solid var(--accent);outline-offset:1px}';
  function colours(t) {
    if (!t) return;
    var r = document.documentElement.style;
    for (var k in t) if (Object.prototype.hasOwnProperty.call(t, k) && k.slice(0, 2) === '--' && typeof t[k] === 'string') r.setProperty(k, t[k]);
    if (t.scheme) r.setProperty('--scheme', t.scheme.indexOf('dark') >= 0 ? 'dark' : 'light');
  }
  function start(html) {
    if (started) return; started = true;
    var s = document.createElement('style'); s.textContent = BASE; document.head.appendChild(s);
    var doc = new DOMParser().parseFromString(String(html), 'text/html');
    // the view's own head styles, then its body; scripts are made again so that they run, in the order written
    Array.prototype.forEach.call(doc.head.querySelectorAll('style'), function (x) { document.head.appendChild(document.importNode(x, true)); });
    // a script of a type a browser does not run (a JSON or template block a script reads) stays where it is, with its attributes;
    // one that runs is taken out and made again after the content, in the order written, keeping its attributes (type, id, data-),
    // since a script brought in from another document does not run
    var JS = /^(|text\/javascript|application\/javascript|module|text\/ecmascript|application\/ecmascript)$/i, run = [];
    Array.prototype.forEach.call(doc.querySelectorAll('script'), function (x) { if (JS.test((x.getAttribute('type') || '').trim())) { run.push(x); x.remove(); } });
    Array.prototype.forEach.call(doc.head.querySelectorAll('script'), function (x) { document.head.appendChild(document.importNode(x, true)); });
    Array.prototype.forEach.call(doc.body.childNodes, function (n) { document.body.appendChild(document.importNode(n, true)); });
    run.forEach(function (x) {
      var e = document.createElement('script');
      Array.prototype.forEach.call(x.attributes, function (a) { if (a.name !== 'src') e.setAttribute(a.name, a.value); });
      e.textContent = x.textContent; document.body.appendChild(e);
    });
    size();
  }
  var last = 0;
  function size() { var h = Math.ceil(document.documentElement.getBoundingClientRect().height); if (h !== last) { last = h; post({ h: h }); } }
  if (typeof ResizeObserver === 'function') new ResizeObserver(size).observe(document.documentElement);
  window.addEventListener('load', size);
  window.addEventListener('error', function (e) { post({ error: String(e && e.message || 'an error') }); });
  window.sleipnir = Object.freeze({ ask: function (text) { post({ ask: String(text == null ? '' : text) }); } });
  window.addEventListener('message', function (ev) {
    if (ev.source !== up) return;
    var d = ev.data; if (!d || d.sl !== 'widget') return;
    colours(d.theme);
    if (typeof d.html === 'string') start(d.html);
  });
  post({ ready: true });
})();
