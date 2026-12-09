/* 96d-visuals.js: the visuals an agent draws in its answer. A fenced block of one of these languages is drawn, in the chat, the agent
 * drawer and the Workspace's Markdown preview, instead of being shown as code:
 *
 *   chart   a JSON chart (bar, line, area, pie, donut, scatter), drawn here as SVG in the page's colours, with a legend that hides a
 *           series, the value under the pointer, and the data to copy as CSV
 *   svg     an SVG picture, rebuilt here from an allow-list of elements and attributes: no script, no event attribute, no style sheet,
 *           no link and no reference outside the picture survives; its ids are made its own, and its colours may name the page's
 *           (var(--fg), var(--accent), var(--v1)…), so that it follows the theme
 *   widget  an HTML page with its own script (a calculator, a slider, a small simulation), run in the widget frame
 *           (GET /api/preview/widget): a sandboxed document of an opaque origin that loads nothing and reaches nothing, whose only way
 *           out is a message asking the page to put text in the composer, which the person reads and sends or not
 *
 * The mermaid blocks of 96c-media.js and Markdown tables get the same card: a title bar with the kind, Source to read what the agent
 * wrote, Copy or Download, and Expand. A block still being written (the message streams and its fence is not closed) shows a place
 * that says what is coming; a widget starts only once its message is complete, so that a streaming message does not start it again
 * at every draw. Every piece of an agent's text is data: what it wrote is parsed, never handed to the page as markup. */
(function (SL) {
  'use strict';
  const U = SL.u, { esc } = U, media = SL.media;
  if (!media) return;
  const vz = SL.visuals = {};
  const attr = s => esc(String(s == null ? '' : s));
  const keyOf = src => { let x = 2166136261; for (let i = 0; i < src.length; i++) x = Math.imul(x ^ src.charCodeAt(i), 16777619); return (x >>> 0).toString(36) + src.length.toString(36); };
  const KINDS = { chart: 'Chart', svg: 'Picture', widget: 'Interactive', mermaid: 'Diagram' };
  /** Whether a fence language is drawn as a visual. */
  vz.kind = lang => (Object.prototype.hasOwnProperty.call(KINDS, lang) ? lang : '');
  const SRC = new Map(), MAX_SRC = 400;   // the source of each drawn visual by key: Source, Copy, Download and the widget frame read it
  /* past MAX_SRC the sources of cards no longer on the page are let go, oldest first; a card on the page (its widget frame waiting
     to start among them) keeps its source however many there are */
  const keep = (k, src, lang) => {
    SRC.delete(k); SRC.set(k, { src, lang });
    if (SRC.size <= MAX_SRC || typeof document === 'undefined' || !document.querySelector) return;
    for (const key of Array.from(SRC.keys())) { if (SRC.size <= MAX_SRC) break; if (key !== k && !document.querySelector('[data-vz="' + key + '"]')) SRC.delete(key); }
  };
  const PLAYED = new Set();   // visuals drawn once already: their entrance is not played again when the message is drawn again

  /** A visual's card: title bar (kind, title, actions) and body. acts: the action buttons it offers. */
  function card(kind, k, title, body, acts, extra) {
    const b = (a, label, tip) => '<button type="button" class="vz-b" data-vz-act="' + a + '" title="' + attr(tip) + '">' + label + '</button>';
    const A = { src: b('src', 'Source', 'Show what the agent wrote'), copy: b('copy', 'Copy', 'Copy it'), csv: b('csv', 'Copy CSV', 'Copy the data as CSV'),
      dl: b('dl', 'Download', 'Download it as a file'), max: b('max', 'Expand', 'Show it larger') };
    return '<figure class="vz vz-' + kind + (extra || '') + '" data-vz="' + k + '"><figcaption class="vz-bar"><span class="vz-k">' + KINDS[kind] + '</span>' +
      (title ? '<span class="vz-t">' + esc(title) + '</span>' : '') + '<span class="vz-acts">' + acts.map(a => A[a] || '').join('') + '</span></figcaption>' +
      '<div class="vz-body">' + body + '</div></figure>';
  }
  const failed = (kind, k, why, src) => card(kind, k, '', '<div class="vz-err"><b>This ' + KINDS[kind].toLowerCase() + ' could not be drawn.</b> <span class="dim">' + esc(why) + '</span></div><pre class="pv-code"><code>' + esc(src) + '</code></pre>', ['copy'], ' bad');
  /** The place of a visual still being written. */
  const coming = kind => '<figure class="vz vz-' + kind + ' wait" aria-busy="true"><div class="vz-wait"><span class="vz-shim"></span><span class="dim">' +
    { chart: 'Drawing a chart…', svg: 'Drawing a picture…', widget: 'Building an interactive view…', mermaid: 'Drawing a diagram…' }[kind] + '</span></div></figure>';

  /** The HTML of a fenced block of a visual language: lang (vz.kind), its text, o.open (its fence is not closed yet), o.live (the
   *  message is still streaming). */
  vz.html = function (lang, src, o) {
    o = o || {}; src = String(src == null ? '' : src);
    if (o.open) return coming(lang);
    const k = keyOf(lang + '\n' + src); keep(k, src, lang);
    const anim = !o.live && !PLAYED.has(k); if (!o.live) PLAYED.add(k);
    try {
      if (lang === 'chart') { const c = chart(src, k); return card('chart', k, c.title, c.svg, ['src', 'csv', 'dl', 'max'], anim ? ' anim' : ''); }
      if (lang === 'svg') { const s = svg(src, k); return card('svg', k, s.title, s.svg, ['src', 'dl', 'max'], anim ? ' anim' : ''); }
      if (lang === 'mermaid') return card('mermaid', k, '', media.mermaidHtml(src), ['src', 'copy', 'max']);
      if (lang === 'widget') {
        if (src.length > MAX_WIDGET) throw new Error('it is ' + Math.round(src.length / 1024) + ' KB, more than the ' + (MAX_WIDGET / 1024) + ' KB a widget may be');
        const t = /<title>([^<]{1,120})<\/title>/i.exec(src);
        return card('widget', k, t ? t[1].trim() : '', o.live ? '<div class="vz-wait"><span class="vz-shim"></span><span class="dim">The interactive view starts when the message is complete.</span></div>'
          : '<iframe class="vz-wf" data-wf="' + k + '" sandbox="allow-scripts" src="/api/preview/widget" title="' + attr(t ? t[1].trim() : 'an interactive view the agent wrote') + '" loading="lazy"></iframe>', ['src', 'copy']);
      }
    } catch (e) { return failed(lang, k, String(e && e.message || e), src); }
    return '';
  };

  /* ============================================================== charts ============================================================== */
  /* {"type": "bar" | "line" | "area" | "pie" | "donut" | "scatter", "title": "…", "x": ["Q1", "Q2"], "series": [{"name": "…", "data": [1, 2]}],
      "unit": "ms", "stacked": false, "y": {"min": 0, "max": 100, "label": "…"}, "x_label": "…"}; scatter data are [x, y] pairs. */
  const MAX_SERIES = 8, MAX_POINTS = 1000;
  // the chart's drawing size: narrower on a phone, so that its labels are drawn at a size that reads when it fills the screen's width
  let W = 640, H = 300;
  const size = () => { const narrow = typeof innerWidth === 'number' && innerWidth < 640; W = narrow ? 380 : 640; H = narrow ? 250 : 300; };
  const PAL = n => 'var(--v' + (n % MAX_SERIES + 1) + ')';
  const num = v => (typeof v === 'number' && isFinite(v) ? v : (typeof v === 'string' && v.trim() !== '' && isFinite(+v) ? +v : null));
  /** A number as a chart label: grouped thousands, at most three significant decimals, k/M/B past ten thousand. */
  const fmt = (v, unit) => {
    if (v == null) return '–';
    const a = Math.abs(v); let s;
    if (a >= 1e9) s = +(v / 1e9).toFixed(2) + 'B'; else if (a >= 1e6) s = +(v / 1e6).toFixed(2) + 'M'; else if (a >= 1e4) s = +(v / 1e3).toFixed(1) + 'k';
    else s = a >= 100 ? Math.round(v).toLocaleString('en-US') : String(+v.toPrecision(3));
    return unit ? (unit === '%' || unit === '$' ? (unit === '$' ? '$' + s : s + '%') : s + ' ' + unit) : s;
  };
  /** Round ticks between lo and hi, about n of them. */
  function ticks(lo, hi, n) {
    if (lo === hi) { hi = lo + 1; }
    const span = hi - lo, step0 = span / Math.max(1, n), mag = Math.pow(10, Math.floor(Math.log10(step0))), f = step0 / mag;
    const step = (f <= 1 ? 1 : f <= 2 ? 2 : f <= 5 ? 5 : 10) * mag;
    const a = Math.floor(lo / step) * step, out = [];
    for (let v = a; v <= hi + step * 0.5 && out.length < 12; v += step) out.push(+v.toPrecision(12));
    return out;
  }
  /** The chart's spec checked: what is wrong is said in words, so the card can show it. */
  function spec(src) {
    let c; try { c = JSON.parse(src); } catch (e) { throw new Error('its JSON does not parse: ' + e.message); }
    if (!c || typeof c !== 'object' || Array.isArray(c)) throw new Error('it is not a JSON object');
    const type = String(c.type || 'bar').toLowerCase();
    if (['bar', 'line', 'area', 'pie', 'donut', 'scatter'].indexOf(type) < 0) throw new Error('type "' + type + '" is not one of bar, line, area, pie, donut, scatter');
    let series = Array.isArray(c.series) ? c.series : (Array.isArray(c.data) ? [{ name: c.name || '', data: c.data }] : null);
    if (!series || !series.length) throw new Error('it has no series (series: [{"name": …, "data": […]}])');
    if (series.length > MAX_SERIES) throw new Error('it has ' + series.length + ' series; a chart draws at most ' + MAX_SERIES);
    if ((type === 'pie' || type === 'donut') && series.length > 1) throw new Error('a ' + type + ' chart draws one series (its slices); this one has ' + series.length);
    series = series.map((s, i) => ({ name: String((s && s.name) || (series.length > 1 ? 'series ' + (i + 1) : '')).slice(0, 60), data: Array.isArray(s && s.data) ? s.data.slice(0, MAX_POINTS) : [] }));
    const x = Array.isArray(c.x) ? c.x.slice(0, MAX_POINTS).map(v => String(v == null ? '' : v).slice(0, 40)) : null;
    const y = c.y && typeof c.y === 'object' ? c.y : {};
    return { type, title: String(c.title || '').slice(0, 120), series, x, unit: String(c.unit || '').slice(0, 12), stacked: !!c.stacked,
      ymin: num(y.min), ymax: num(y.max), ylabel: String(y.label || c.y_label || '').slice(0, 60), xlabel: String(c.x_label || '').slice(0, 60) };
  }
  const tip = (label, v, unit, name) => ' data-tip="' + attr((name ? name + ' · ' : '') + (label ? label + ': ' : '') + fmt(v, unit)) + '"';
  function legend(c) {
    if (c.series.length < 2 && c.type !== 'pie' && c.type !== 'donut') return '';
    const items = (c.type === 'pie' || c.type === 'donut') ? (c.x || c.series[0].data.map((_, i) => 'slice ' + (i + 1))).slice(0, MAX_SERIES * 3) : c.series.map(s => s.name);
    return '<div class="vz-leg">' + items.map((n, i) => '<button type="button" class="vz-li" data-vz-s="' + i + '"' + (c.type === 'pie' || c.type === 'donut' ? ' disabled' : '') + '><i style="background:' + PAL(i) + '"></i>' + esc(n) + '</button>').join('') + '</div>';
  }
  function chart(src, k) {
    const c = spec(src); size();
    let body;
    if (c.type === 'pie' || c.type === 'donut') body = pie(c);
    else if (c.type === 'scatter') body = scatter(c);
    else body = cartesian(c);
    return { title: c.title, svg: '<div class="vz-plot">' + body + '<div class="vz-tip" hidden></div></div>' + legend(c) };
  }
  const svgOpen = label => '<svg class="vz-svg" viewBox="0 0 ' + W + ' ' + H + '" role="img" aria-label="' + attr(label) + '" preserveAspectRatio="xMidYMid meet">';
  function frame(lo, hi, c, L, R, T, B) {
    let h = '';
    for (const t of ticks(lo, hi, 5)) {
      const y = T + (B - T) * (1 - (t - lo) / (hi - lo || 1));
      if (y < T - 1 || y > B + 1) continue;
      h += '<line class="vz-grid" x1="' + L + '" x2="' + R + '" y1="' + y.toFixed(1) + '" y2="' + y.toFixed(1) + '"/><text class="vz-ax" x="' + (L - 8) + '" y="' + (y + 4).toFixed(1) + '" text-anchor="end">' + esc(fmt(t, c.unit === '%' || c.unit === '$' ? c.unit : '')) + '</text>';
    }
    if (c.ylabel) h += '<text class="vz-ax vz-axl" transform="translate(14 ' + ((T + B) / 2) + ') rotate(-90)" text-anchor="middle">' + esc(c.ylabel) + '</text>';
    if (c.xlabel) h += '<text class="vz-ax vz-axl" x="' + ((L + R) / 2) + '" y="' + (H - 4) + '" text-anchor="middle">' + esc(c.xlabel) + '</text>';
    return h;
  }
  function cartesian(c) {
    const n = Math.max(...c.series.map(s => s.data.length), c.x ? c.x.length : 0);
    if (!n) throw new Error('its series have no data');
    const labels = Array.from({ length: n }, (_, i) => (c.x && c.x[i] != null ? c.x[i] : String(i + 1)));
    const vals = c.series.map(s => labels.map((_, i) => num(s.data[i])));
    const stack = c.stacked && c.type !== 'line';
    let lo = Infinity, hi = -Infinity;
    labels.forEach((_, i) => {
      if (stack) { let p = 0, m = 0; vals.forEach(v => { const x = v[i] || 0; if (x >= 0) p += x; else m += x; }); hi = Math.max(hi, p); lo = Math.min(lo, m); }
      else vals.forEach(v => { if (v[i] != null) { hi = Math.max(hi, v[i]); lo = Math.min(lo, v[i]); } });
    });
    if (!isFinite(lo)) throw new Error('its series have no numbers');
    // bars and areas stand on zero, so their domain holds it at both ends; a line's holds it only when its values are all above it
    if (c.type !== 'line') { lo = Math.min(0, lo); hi = Math.max(0, hi); } else if (lo > 0) lo = 0;
    if (c.ymin != null) lo = c.ymin; if (c.ymax != null) hi = c.ymax;
    const tk = ticks(lo, hi, 5); lo = Math.min(lo, tk[0]); hi = Math.max(hi, tk[tk.length - 1]);
    const L = c.ylabel ? 62 : 48, R = W - 12, T = 14, B = H - (c.xlabel ? 46 : 32), sy = v => T + (B - T) * (1 - (v - lo) / (hi - lo || 1));
    let h = svgOpen(c.title || 'a ' + c.type + ' chart') + frame(lo, hi, c, L, R, T, B);
    const bw = (R - L) / n, every = Math.max(1, Math.ceil(n / Math.floor((R - L) / 56)));
    labels.forEach((l, i) => { if (i % every === 0) h += '<text class="vz-ax" x="' + (L + bw * (i + 0.5)).toFixed(1) + '" y="' + (B + 18) + '" text-anchor="middle">' + esc(l.length > 12 ? l.slice(0, 11) + '…' : l) + '</text>'; });
    h += '<line class="vz-base" x1="' + L + '" x2="' + R + '" y1="' + sy(Math.max(lo, Math.min(hi, 0))).toFixed(1) + '" y2="' + sy(Math.max(lo, Math.min(hi, 0))).toFixed(1) + '"/>';
    if (c.type === 'bar') {
      const groups = stack ? 1 : vals.length, gw = bw * 0.72, w = gw / groups, base = [], neg = [];
      vals.forEach((v, s) => {
        h += '<g class="vz-s" data-vz-s="' + s + '" style="--c:' + PAL(s) + '">';
        v.forEach((x, i) => {
          if (x == null) return;
          const b0 = stack ? (x >= 0 ? (base[i] || 0) : (neg[i] || 0)) : 0, b1 = b0 + x;
          if (stack) { if (x >= 0) base[i] = b1; else neg[i] = b1; }
          const x0 = L + bw * i + (bw - gw) / 2 + (stack ? 0 : w * s), y0 = sy(Math.max(b0, b1)), y1 = sy(Math.min(b0, b1));
          h += '<rect class="vz-col" x="' + x0.toFixed(1) + '" y="' + y0.toFixed(1) + '" width="' + Math.max(1, w - (groups > 1 ? 2 : 0)).toFixed(1) + '" height="' + Math.max(0.5, y1 - y0).toFixed(1) + '" rx="3" style="--d:' + (i * 0.025).toFixed(3) + 's"' + tip(labels[i], x, c.unit, vals.length > 1 ? c.series[s].name : '') + '/>';
        });
        h += '</g>';
      });
    } else {
      const base = [];
      vals.forEach((v, s) => {
        const pts = []; v.forEach((x, i) => { if (x == null) return; const b0 = stack ? (base[i] || 0) : 0; if (stack) base[i] = b0 + x; pts.push([L + bw * (i + 0.5), sy(b0 + x), i, x, b0]); });
        if (!pts.length) return;
        const line = pts.map((p, j) => (j ? 'L' : 'M') + p[0].toFixed(1) + ' ' + p[1].toFixed(1)).join('');
        h += '<g class="vz-s" data-vz-s="' + s + '" style="--c:' + PAL(s) + '">';
        if (c.type === 'area') {
          const back = stack ? pts.slice().reverse().map(p => 'L' + p[0].toFixed(1) + ' ' + sy(p[4]).toFixed(1)).join('') : 'L' + pts[pts.length - 1][0].toFixed(1) + ' ' + sy(Math.max(lo, 0)).toFixed(1) + 'L' + pts[0][0].toFixed(1) + ' ' + sy(Math.max(lo, 0)).toFixed(1);
          h += '<path class="vz-area" d="' + line + back + 'Z"/>';
        }
        h += '<path class="vz-line" pathLength="1" d="' + line + '"/>';
        if (pts.length <= 60) pts.forEach(p => { h += '<circle class="vz-dot" cx="' + p[0].toFixed(1) + '" cy="' + p[1].toFixed(1) + '" r="3.5"' + tip(labels[p[2]], p[3], c.unit, vals.length > 1 ? c.series[s].name : '') + '/>'; });
        else pts.forEach(p => { h += '<rect class="vz-hit" x="' + (p[0] - bw / 2).toFixed(1) + '" y="' + T + '" width="' + bw.toFixed(2) + '" height="' + (B - T) + '"' + tip(labels[p[2]], p[3], c.unit, vals.length > 1 ? c.series[s].name : '') + '/>'; });
        h += '</g>';
      });
    }
    return h + '</svg>';
  }
  function scatter(c) {
    const all = [];
    c.series.forEach((s, si) => s.data.forEach(p => { const x = num(Array.isArray(p) ? p[0] : p && p.x), y = num(Array.isArray(p) ? p[1] : p && p.y); if (x != null && y != null) all.push([x, y, si, Array.isArray(p) ? p[2] : p && p.label]); }));
    if (!all.length) throw new Error('a scatter chart needs [x, y] pairs');
    const xs = all.map(p => p[0]), ys = all.map(p => p[1]);
    let xlo = Math.min(...xs), xhi = Math.max(...xs), lo = c.ymin != null ? c.ymin : Math.min(...ys), hi = c.ymax != null ? c.ymax : Math.max(...ys);
    const tk = ticks(lo, hi, 5); lo = Math.min(lo, tk[0]); hi = Math.max(hi, tk[tk.length - 1]);
    const xt = ticks(xlo, xhi, 6); xlo = Math.min(xlo, xt[0]); xhi = Math.max(xhi, xt[xt.length - 1]);
    const L = c.ylabel ? 62 : 48, R = W - 12, T = 14, B = H - (c.xlabel ? 46 : 32), sy = v => T + (B - T) * (1 - (v - lo) / (hi - lo || 1)), sx = v => L + (R - L) * (v - xlo) / (xhi - xlo || 1);
    let h = svgOpen(c.title || 'a scatter chart') + frame(lo, hi, c, L, R, T, B);
    xt.forEach(t => { h += '<text class="vz-ax" x="' + sx(t).toFixed(1) + '" y="' + (B + 18) + '" text-anchor="middle">' + esc(fmt(t)) + '</text>'; });
    c.series.forEach((s, si) => {
      h += '<g class="vz-s" data-vz-s="' + si + '" style="--c:' + PAL(si) + '">';
      all.filter(p => p[2] === si).forEach(p => { h += '<circle class="vz-dot vz-sd" cx="' + sx(p[0]).toFixed(1) + '" cy="' + sy(p[1]).toFixed(1) + '" r="4"' + ' data-tip="' + attr((p[3] ? String(p[3]).slice(0, 40) + ' · ' : '') + (s.name ? s.name + ' · ' : '') + fmt(p[0]) + ', ' + fmt(p[1], c.unit)) + '"/>'; });
      h += '</g>';
    });
    return h + '</svg>';
  }
  function pie(c) {
    const d = c.series[0].data.map(num), labels = d.map((_, i) => (c.x && c.x[i]) || 'slice ' + (i + 1));
    const tot = d.reduce((a, v) => a + (v > 0 ? v : 0), 0);
    if (!tot) throw new Error('a pie chart needs positive numbers');
    const cx = W / 2, cy = H / 2, r = H / 2 - 18, ri = c.type === 'donut' ? r * 0.58 : 0;
    let a = -Math.PI / 2, h = svgOpen(c.title || 'a ' + c.type + ' chart');
    d.forEach((v, i) => {
      if (!(v > 0)) return;
      const f = v / tot, a1 = a + f * Math.PI * 2, big = f > 0.5 ? 1 : 0, p = (ang, rr) => (cx + rr * Math.cos(ang)).toFixed(2) + ' ' + (cy + rr * Math.sin(ang)).toFixed(2);
      const path = f >= 0.9999 ? 'M' + p(a, r) + 'A' + r + ' ' + r + ' 0 1 1 ' + p(a + Math.PI, r) + 'A' + r + ' ' + r + ' 0 1 1 ' + p(a, r) + (ri ? 'M' + p(a, ri) + 'A' + ri + ' ' + ri + ' 0 1 0 ' + p(a + Math.PI, ri) + 'A' + ri + ' ' + ri + ' 0 1 0 ' + p(a, ri) : '') + 'Z'
        : 'M' + p(a, r) + 'A' + r + ' ' + r + ' 0 ' + big + ' 1 ' + p(a1, r) + (ri ? 'L' + p(a1, ri) + 'A' + ri + ' ' + ri + ' 0 ' + big + ' 0 ' + p(a, ri) : 'L' + cx + ' ' + cy) + 'Z';
      h += '<path class="vz-slice" fill-rule="evenodd" style="--c:' + PAL(i) + ';--d:' + (i * 0.05).toFixed(2) + 's;--o:' + cx + 'px ' + cy + 'px" d="' + path + '" data-tip="' + attr(labels[i] + ': ' + fmt(v, c.unit) + ' (' + Math.round(f * 1000) / 10 + '%)') + '"/>';
      if (f > 0.06) { const m = (a + a1) / 2, lr = ri ? (r + ri) / 2 : r * 0.64; h += '<text class="vz-pl" x="' + (cx + lr * Math.cos(m)).toFixed(1) + '" y="' + (cy + lr * Math.sin(m) + 4).toFixed(1) + '" text-anchor="middle">' + Math.round(f * 100) + '%</text>'; }
      a = a1;
    });
    if (ri) h += '<text class="vz-pt" x="' + cx + '" y="' + (cy + 6) + '" text-anchor="middle">' + esc(fmt(tot, c.unit)) + '</text>';
    return h + '</svg>';
  }
  /** A chart's data as CSV: the x labels and a column per series. */
  vz.csv = function (src) {
    const c = spec(src), q = v => { const s = String(v == null ? '' : v); return /[",\n]/.test(s) ? '"' + s.replace(/"/g, '""') + '"' : s; };
    if (c.type === 'scatter') return ['series,x,y'].concat(...c.series.map(s => s.data.map(p => [s.name, Array.isArray(p) ? p[0] : p && p.x, Array.isArray(p) ? p[1] : p && p.y].map(q).join(',')))).join('\n');
    const n = Math.max(...c.series.map(s => s.data.length));
    return [['label'].concat(c.series.map(s => s.name || 'value')).map(q).join(',')].concat(Array.from({ length: n }, (_, i) => [c.x && c.x[i] != null ? c.x[i] : i + 1].concat(c.series.map(s => s.data[i])).map(q).join(','))).join('\n');
  };
  vz.chart = chart;

  /* =============================================================== SVG ================================================================ */
  /* An SVG is read by a tokenizer of its own and written again from what the allow-lists keep: an element not listed is dropped with its
     content (a script, a foreignObject, a style sheet), an attribute not listed is dropped, a value that names anything outside the
     picture (url( other than url(#id), a href other than #id, javascript:, expression, @import, a backslash escape) drops the attribute. */
  const MAX_SVG = 300 * 1024, MAX_NODES = 6000, MAX_DEPTH = 200, MAX_WIDGET = 400 * 1024;
  const EL = new Set(('svg g defs symbol use title desc path rect circle ellipse line polyline polygon text tspan marker linearGradient radialGradient stop ' +
    'clipPath mask pattern switch').split(' '));
  const ATTR = new Set(('viewBox width height x y x1 y1 x2 y2 cx cy r rx ry fx fy d points transform fill stroke stroke-width stroke-dasharray stroke-dashoffset ' +
    'stroke-linecap stroke-linejoin stroke-miterlimit stroke-opacity fill-opacity fill-rule clip-rule opacity font-size font-weight font-family font-style ' +
    'text-anchor dominant-baseline alignment-baseline baseline-shift letter-spacing word-spacing text-decoration offset stop-color stop-opacity gradientUnits ' +
    'gradientTransform spreadMethod markerWidth markerHeight refX refY orient markerUnits preserveAspectRatio clip-path mask marker-start marker-mid marker-end ' +
    'patternUnits patternContentUnits patternTransform clipPathUnits maskUnits maskContentUnits vector-effect rotate dx dy textLength lengthAdjust ' +
    'paint-order shape-rendering visibility display id href xlink:href style pathLength').split(' '));
  const STYLE = new Set(('fill stroke stroke-width stroke-dasharray stroke-dashoffset stroke-linecap stroke-linejoin stroke-opacity fill-opacity opacity ' +
    'font-size font-weight font-family font-style text-anchor dominant-baseline letter-spacing stop-color stop-opacity paint-order visibility display').split(' '));
  const badValue = v => /url\(\s*(?!['"]?#)|javascript:|expression|@import|\\|<|data:/i.test(v);
  const decodeEnt = s => s.replace(/&(#x[0-9a-f]+|#\d+|amp|lt|gt|quot|apos);/gi, (m, e) => e[0] === '#' ? String.fromCodePoint(e[1] === 'x' || e[1] === 'X' ? parseInt(e.slice(2), 16) : +e.slice(1)) : { amp: '&', lt: '<', gt: '>', quot: '"', apos: "'" }[e.toLowerCase()]);
  function svg(src, k) {
    src = String(src);
    if (src.length > MAX_SVG) throw new Error('it is ' + Math.round(src.length / 1024) + ' KB, more than the ' + (MAX_SVG / 1024) + ' KB a picture may be');
    const pre = 'vz' + k + '-', out = [], stack = []; let i = 0, nodes = 0, drop = 0, title = '', inTitle = false, root = false;
    const ref = v => v.replace(/url\(\s*['"]?#([\w.:-]+)['"]?\s*\)/g, (m, id) => 'url(#' + pre + id + ')');
    while (i < src.length) {
      const lt = src.indexOf('<', i);
      const text = lt < 0 ? src.slice(i) : src.slice(i, lt);
      if (text && !drop && stack.length) { const t = decodeEnt(text); if (inTitle) title += t; if (/^(text|tspan|title|desc)$/.test(stack[stack.length - 1])) out.push(esc(t)); }
      if (lt < 0) break;
      if (src.startsWith('<!--', lt)) { const e = src.indexOf('-->', lt + 4); i = e < 0 ? src.length : e + 3; continue; }
      if (src.startsWith('<![CDATA[', lt)) { const e = src.indexOf(']]>', lt); if (!drop && stack.length && /^(text|tspan)$/.test(stack[stack.length - 1])) out.push(esc(src.slice(lt + 9, e < 0 ? src.length : e))); i = e < 0 ? src.length : e + 3; continue; }
      if (src[lt + 1] === '?' || src[lt + 1] === '!') { const e = src.indexOf('>', lt); i = e < 0 ? src.length : e + 1; continue; }
      // a tag: its name, then its attributes, read up to the > that is not inside a quoted value
      let j = lt + 1; const close = src[j] === '/'; if (close) j++;
      const nm = /^[A-Za-z][\w:.-]*/.exec(src.slice(j, j + 64)); if (!nm) { if (!drop && stack.length && /^(text|tspan)$/.test(stack[stack.length - 1])) out.push('&lt;'); i = lt + 1; continue; }
      const name = nm[0]; j += name.length;
      const attrs = []; let self = false;
      for (;;) {
        while (j < src.length && /\s/.test(src[j])) j++;
        if (j >= src.length) break;
        if (src[j] === '>') { j++; break; }
        if (src[j] === '/' && src[j + 1] === '>') { self = true; j += 2; break; }
        const an = /^[^\s=>/]+/.exec(src.slice(j, j + 128)); if (!an) { j++; continue; }
        j += an[0].length; while (j < src.length && /\s/.test(src[j])) j++;
        let val = '';
        if (src[j] === '=') {
          j++; while (j < src.length && /\s/.test(src[j])) j++;
          const qc = src[j];
          if (qc === '"' || qc === "'") { const e = src.indexOf(qc, j + 1); val = src.slice(j + 1, e < 0 ? src.length : e); j = e < 0 ? src.length : e + 1; }
          else { const m = /^[^\s>]*/.exec(src.slice(j)); val = m[0]; j += val.length; }
        }
        attrs.push([an[0], decodeEnt(val)]);
      }
      i = j;
      if (close) {
        const at = stack.lastIndexOf(name); if (at < 0) continue;
        while (stack.length > at) { const n = stack.pop(); if (drop) drop--; else out.push('</' + n + '>'); if (n === 'title') inTitle = false; }
        continue;
      }
      if (!root && name !== 'svg') continue;   // what wraps the picture (a paragraph, a page) is not drawn; the picture inside it is
      // every open element, kept or dropped, counts against the depth: a closing tag looks for its opening one in at most MAX_DEPTH
      if (!self && stack.length >= MAX_DEPTH) throw new Error('its elements are nested more than ' + MAX_DEPTH + ' deep');
      if (drop || !EL.has(name)) { if (!self) { stack.push(name); drop++; } continue; }
      if (++nodes > MAX_NODES) throw new Error('it has more than ' + MAX_NODES + ' elements');
      root = true;
      let a = '', vb = '', w = '', hh = '';
      for (const [an, v0] of attrs) {
        const n = an === 'xlink:href' ? 'href' : an;
        if (!ATTR.has(an)) continue;
        let v = v0.slice(0, 20000);
        if (n === 'href') { if (name !== 'use' || !/^#[\w.:-]+$/.test(v)) continue; v = '#' + pre + v.slice(1); }
        else if (n === 'id') { if (!/^[\w.:-]+$/.test(v)) continue; v = pre + v; }
        else if (n === 'style') { v = v.split(';').map(d => { const p = d.indexOf(':'); if (p < 0) return ''; const pn = d.slice(0, p).trim().toLowerCase(), pv = d.slice(p + 1).trim(); return STYLE.has(pn) && !badValue(pv) ? pn + ':' + ref(pv) : ''; }).filter(Boolean).join(';'); if (!v) continue; }
        else { if (badValue(v)) continue; v = ref(v); }
        if (name === 'svg' && stack.length === 0 && n === 'style') continue;   // the picture's own width rule is set below
        if (name === 'svg') { if (n === 'viewBox') vb = v; if (n === 'width') { w = v; continue; } if (n === 'height') { hh = v; continue; } }
        a += ' ' + n + '="' + attr(v) + '"';
      }
      if (name === 'use' && !/ href="/.test(a)) { if (!self) { stack.push(name); drop++; } nodes--; continue; }   // a use of another file is no use
      if (name === 'svg' && stack.length === 0) {
        if (!vb && parseFloat(w) > 0 && parseFloat(hh) > 0) a += ' viewBox="0 0 ' + parseFloat(w) + ' ' + parseFloat(hh) + '"';
        const vw = vb ? parseFloat(vb.split(/[\s,]+/)[2]) : parseFloat(w);
        a += ' class="vz-svg vz-pic" role="img" xmlns="http://www.w3.org/2000/svg"' + (vw > 0 ? ' style="max-width:' + Math.min(Math.max(vw, 120), 2000) + 'px"' : '');
      }
      out.push('<' + name + a + (self ? '/>' : '>'));
      if (!self) { stack.push(name); if (name === 'title' && !title) inTitle = true; }
    }
    if (!root) throw new Error('it has no <svg> element');
    while (stack.length) { const n = stack.pop(); if (drop) drop--; else out.push('</' + n + '>'); }
    const html = out.join('');
    return { title: title.trim().slice(0, 120), svg: '<div class="vz-pic-w">' + html.replace(/^<svg/, '<svg aria-label="' + attr(title.trim().slice(0, 120) || 'a picture the agent drew') + '"') + '</div>' };
  }
  vz.svg = svg;

  /* =========================================================== the page =============================================================== */
  if (typeof document === 'undefined' || !document.addEventListener) return;   // the node tests load the parsers without a page
  const theme = () => { const cs = getComputedStyle(document.documentElement), v = {}; ['--bg', '--bg2', '--panel', '--panel2', '--raise', '--well', '--line', '--line2', '--fg', '--fg2', '--dim', '--faint', '--bright', '--accent', '--accent-a', '--on-accent', '--ok', '--warm', '--err', '--info', '--f-ui', '--f-num', '--r', '--r-lg', '--v1', '--v2', '--v3', '--v4', '--v5', '--v6', '--v7', '--v8'].forEach(n => { v[n] = cs.getPropertyValue(n).trim(); }); v.scheme = cs.getPropertyValue('color-scheme').trim(); return v; };
  /* widget frames: each is asked for by its key; the frame says when it is ready, gets the page's colours and the widget's text, and
     says how tall it is, and whether the widget asked to put text in the composer */
  const frames = () => document.querySelectorAll('iframe.vz-wf');
  addEventListener('message', ev => {
    const d = ev.data; if (!d || d.sl !== 'widget') return;
    let f = null; frames().forEach(x => { if (x.contentWindow === ev.source) f = x; }); if (!f) return;
    const it = SRC.get(f.dataset.wf);
    if (d.ready) { if (it) f.contentWindow.postMessage({ sl: 'widget', html: it.src, theme: theme() }, '*'); return; }
    if (typeof d.h === 'number' && isFinite(d.h)) { f.style.height = Math.max(48, Math.min(1400, Math.ceil(d.h))) + 'px'; f.classList.add('on'); return; }
    if (typeof d.error === 'string') { const card = f.closest('.vz'); if (card && !card.querySelector('.vz-werr')) card.querySelector('.vz-body').insertAdjacentHTML('beforeend', '<div class="vz-werr dim">The view reported an error: ' + esc(d.error.slice(0, 300)) + '</div>'); return; }
    if (typeof d.ask === 'string' && d.ask.trim() && SL.ui && SL.ui.compose) { SL.ui.compose(d.ask.slice(0, 4000), false); if (SL.ui.toast) SL.ui.toast('The view put its text in the message box: read it, then send it if you want to', 'info'); }
  });
  if (SL.bus) SL.bus.on('theme', () => { const t = theme(); frames().forEach(f => { try { f.contentWindow.postMessage({ sl: 'widget', theme: t }, '*'); } catch (e) { /* not loaded yet */ } }); });

  /* the value under the pointer */
  document.addEventListener('pointerover', e => {
    const t = e.target && e.target.closest && e.target.closest('[data-tip]'), plot = t && t.closest('.vz-plot'); if (!plot) return;
    const tipEl = plot.querySelector('.vz-tip'); if (!tipEl) return;
    tipEl.textContent = t.getAttribute('data-tip'); tipEl.hidden = false;
    const pr = plot.getBoundingClientRect(), r = t.getBoundingClientRect();
    // the whole tip inside the plot: its centre is kept half its width from either side
    const half = Math.min(tipEl.offsetWidth, pr.width) / 2;
    tipEl.style.left = Math.min(pr.width - half, Math.max(half, r.left + r.width / 2 - pr.left)) + 'px'; tipEl.style.top = Math.max(0, r.top - pr.top) + 'px';
    plot.querySelectorAll('.hot').forEach(x => x.classList.remove('hot')); t.classList.add('hot');
  });
  document.addEventListener('pointerout', e => {
    const t = e.target && e.target.closest && e.target.closest('[data-tip]'), plot = t && t.closest('.vz-plot'); if (!plot || (e.relatedTarget && t.contains(e.relatedTarget))) return;
    const tipEl = plot.querySelector('.vz-tip'); if (tipEl) tipEl.hidden = true; t.classList.remove('hot');
  });
  /** An SVG of the card as a file of its own: the page's colours it names are written as the colours they are now. */
  const standalone = el => {
    const cs = getComputedStyle(document.documentElement), c = el.cloneNode(true);
    c.setAttribute('xmlns', 'http://www.w3.org/2000/svg');
    const style = '.vz-grid{stroke:var(--line);stroke-width:1}.vz-base{stroke:var(--line2)}.vz-ax{fill:var(--dim);font:11px ' + cs.getPropertyValue('--f-ui') + '}.vz-col,.vz-slice{fill:var(--c)}.vz-line{fill:none;stroke:var(--c);stroke-width:2.2}.vz-area{fill:var(--c);opacity:.18}.vz-dot{fill:var(--c)}.vz-hit{fill:transparent}.vz-pl{fill:#fff;font:600 11px sans-serif}.vz-pt{fill:var(--bright);font:600 20px sans-serif}';
    const s = document.createElementNS('http://www.w3.org/2000/svg', 'style'); s.textContent = style; c.insertBefore(s, c.firstChild);
    return new XMLSerializer().serializeToString(c).replace(/var\((--[\w-]+)\)/g, (m, n) => cs.getPropertyValue(n).trim() || m);
  };
  const save = (name, type, text) => { const a = document.createElement('a'); a.href = URL.createObjectURL(new Blob([text], { type })); a.download = name; document.body.appendChild(a); a.click(); setTimeout(() => { URL.revokeObjectURL(a.href); a.remove(); }, 1000); };
  const slug = el => ((el.querySelector('.vz-t') || {}).textContent || 'visual').toLowerCase().replace(/[^a-z0-9]+/g, '-').replace(/^-|-$/g, '').slice(0, 40) || 'visual';
  function open(cardEl) {
    const dlg = document.createElement('div'); dlg.className = 'vz-max'; dlg.setAttribute('role', 'dialog'); dlg.setAttribute('aria-modal', 'true');
    dlg.setAttribute('aria-label', ((cardEl.querySelector('.vz-t') || {}).textContent) || 'a visual, larger');
    const body = cardEl.querySelector('.vz-body').cloneNode(true);
    dlg.innerHTML = '<div class="vz-max-in"><div class="vz-max-bar"><span>' + esc(((cardEl.querySelector('.vz-t') || {}).textContent) || '') + '</span><button type="button" class="vz-b" data-vz-close>Close</button></div></div>';
    dlg.firstChild.appendChild(body); document.body.appendChild(dlg);
    const shut = () => { dlg.remove(); removeEventListener('keydown', key, true); cardEl.querySelector('[data-vz-act="max"]')?.focus(); };
    // Escape closes it; Tab and Shift+Tab go round the dialog's own controls, never to the page behind it
    const key = e => {
      if (e.key === 'Escape') { e.stopPropagation(); e.preventDefault(); shut(); return; }
      if (e.key !== 'Tab') return;
      const f = Array.from(dlg.querySelectorAll('button:not([disabled]),[href],input,select,textarea,[tabindex]:not([tabindex="-1"])')).filter(x => x.offsetParent !== null || x === document.activeElement);
      if (!f.length) { e.preventDefault(); return; }
      const i = f.indexOf(document.activeElement), next = e.shiftKey ? (i <= 0 ? f.length - 1 : i - 1) : (i < 0 || i === f.length - 1 ? 0 : i + 1);
      e.preventDefault(); f[next].focus();
    };
    addEventListener('keydown', key, true);
    dlg.addEventListener('click', e => { if (e.target === dlg || e.target.closest('[data-vz-close]')) shut(); });
    dlg.querySelector('[data-vz-close]').focus();
  }
  document.addEventListener('click', e => {
    const li = e.target.closest && e.target.closest('.vz-li[data-vz-s]');
    if (li) { const cardEl = li.closest('.vz, .vz-max'), s = li.dataset.vzS, off = li.classList.toggle('off'); if (!cardEl) return; cardEl.querySelectorAll('.vz-s[data-vz-s="' + s + '"]').forEach(g => g.classList.toggle('off', off)); li.setAttribute('aria-pressed', off ? 'false' : 'true'); return; }
    const th = e.target.closest && e.target.closest('.md table th, .pv-md table th');
    if (th) { sortBy(th); return; }
    const tb = e.target.closest && e.target.closest('[data-vz-tbl]');
    if (tb) { const t = tb.closest('.vz-tw').querySelector('table'); media.copied(tb, U.copy(tsv(t))); return; }
    const b = e.target.closest && e.target.closest('[data-vz-act]'); if (!b) return;
    const cardEl = b.closest('.vz'), it = cardEl && SRC.get(cardEl.dataset.vz); if (!it) return;
    e.preventDefault();
    const act = b.dataset.vzAct;
    if (act === 'src') {
      let pre = cardEl.querySelector('.vz-src');
      if (!pre) { cardEl.insertAdjacentHTML('beforeend', '<pre class="pv-code vz-src"><code>' + esc(it.src) + '</code></pre>'); pre = cardEl.querySelector('.vz-src'); pre.hidden = true; }
      pre.hidden = !pre.hidden; b.textContent = pre.hidden ? 'Source' : 'Hide source'; b.setAttribute('aria-expanded', String(!pre.hidden));
    } else if (act === 'copy') media.copied(b, U.copy(it.src));
    else if (act === 'csv') { try { media.copied(b, U.copy(vz.csv(it.src))); } catch (x) { media.copied(b, false); } }
    else if (act === 'dl') {
      const el = cardEl.querySelector('.vz-body svg'); if (!el) return;
      save(slug(cardEl) + '.svg', 'image/svg+xml', it.lang === 'svg' ? standalone(el) : standalone(el));
    } else if (act === 'max') open(cardEl);
  });

  /* ------------------------------------------------------------- tables ------------------------------------------------------------ */
  /* a Markdown table sorts by a column when its heading is clicked (numbers as numbers), and copies as tab-separated text */
  const cellNum = s => { const t = s.replace(/[\s,$%€£]|ms$|s$|kb$|mb$|gb$/gi, ''); return t !== '' && isFinite(+t) ? +t : null; };
  function sortBy(th) {
    const table = th.closest('table'), body = table && table.tBodies[0]; if (!body) return;
    const col = Array.prototype.indexOf.call(th.parentNode.children, th), dir = th.dataset.sort === 'asc' ? 'desc' : 'asc';
    th.parentNode.querySelectorAll('th').forEach(x => { delete x.dataset.sort; x.removeAttribute('aria-sort'); });
    th.dataset.sort = dir; th.setAttribute('aria-sort', dir === 'asc' ? 'ascending' : 'descending');
    const rows = Array.from(body.rows), val = r => (r.cells[col] ? r.cells[col].textContent.trim() : '');
    const nums = rows.every(r => val(r) === '' || cellNum(val(r)) != null);
    rows.sort((a, b) => { const x = val(a), y = val(b), c = nums ? (cellNum(x) ?? -Infinity) - (cellNum(y) ?? -Infinity) : x.localeCompare(y, undefined, { numeric: true }); return dir === 'asc' ? c : -c; });
    rows.forEach(r => body.appendChild(r));
  }
  const tsv = t => Array.from(t.rows).map(r => Array.from(r.cells).map(c => c.textContent.trim().replace(/\t|\n/g, ' ')).join('\t')).join('\n');
})(window.SL);
