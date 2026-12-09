// visuals.test.mjs: SL.visuals (96d-visuals.js), the charts, pictures, interactive views and callouts an agent draws in its answer,
// without a page: what each block is drawn as, hostile SVG rebuilt with nothing that runs or reaches out, a block still being written,
// and a chart that cannot be drawn saying why.
import test from 'node:test';
import assert from 'node:assert/strict';
import { context, load } from './harness.mjs';

const SL = load(context(), ['00-namespace.js', '00-util.js', 'api.js', '96b-ws-data.js', '96c-media.js', '96d-visuals.js']).SL;
const md = (t, o) => SL.media.md(t, o || {});
const fence = (lang, body) => '```' + lang + '\n' + body + '\n```\n';

test('a chart block is drawn as an SVG chart in a card, with the value of each mark, a legend and its actions', () => {
  const h = md(fence('chart', JSON.stringify({ type: 'bar', title: 'Latency by build', x: ['v1', 'v2'], series: [{ name: 'p50', data: [120, 80] }, { name: 'p99', data: [400, 210] }], unit: 'ms' })));
  assert.match(h, /<figure class="vz vz-chart anim" data-vz="[a-z0-9]+">/);
  assert.match(h, /<span class="vz-t">Latency by build<\/span>/);
  assert.equal((h.match(/class="vz-col"/g) || []).length, 4);
  assert.match(h, /data-tip="p99 · v1: 400 ms"/);
  assert.match(h, /class="vz-li" data-vz-s="1"><i style="background:var\(--v2\)"><\/i>p99<\/button>/);
  assert.match(h, /data-vz-act="csv"/); assert.match(h, /data-vz-act="max"/);
  assert.doesNotMatch(h, /```|&quot;series&quot;/, 'the JSON is not shown');
});

test('a chart drawn again is not played again, and every type draws', () => {
  const src = fence('chart', '{"type":"line","x":["a","b","c"],"series":[{"name":"n","data":[1,3,2]}]}');
  assert.match(md(src), /vz-chart anim/); assert.doesNotMatch(md(src), /vz-chart anim/);
  for (const type of ['area', 'pie', 'donut']) assert.match(md(fence('chart', JSON.stringify({ type, x: ['a', 'b'], series: [{ data: [2, 5] }] }))), /<svg class="vz-svg"/, type);
  const sc = md(fence('chart', '{"type":"scatter","series":[{"name":"runs","data":[[1,2],[3,4.5]]}]}'));
  assert.equal((sc.match(/vz-dot vz-sd/g) || []).length, 2);
  const pie = md(fence('chart', '{"type":"pie","x":["go","js"],"series":[{"data":[3,1]}]}'));
  assert.match(pie, /data-tip="go: 3 \(75%\)"/);
});

test('a chart that cannot be drawn says why and shows its source as text', () => {
  const bad = md(fence('chart', '{"type":"bar","series":[{"data":[1,2]}],"x":["<img src=x onerror=alert(1)>"],'));
  assert.match(bad, /vz-chart bad/); assert.match(bad, /could not be drawn/); assert.match(bad, /its JSON does not parse/);
  assert.doesNotMatch(bad, /<img/); assert.match(bad, /&lt;img src=x/);
  assert.match(md(fence('chart', '{"type":"radar","series":[{"data":[1]}]}')), /type &quot;radar&quot; is not one of/);
  assert.match(md(fence('chart', '{"type":"bar"}')), /it has no series/);
  const labels = md(fence('chart', JSON.stringify({ type: 'bar', x: ['<b>x</b>'], series: [{ name: '"><script>', data: [1] }] })));
  assert.doesNotMatch(labels, /<b>x|"><script>/);
});

test('a chart\'s data copy as CSV', () => {
  assert.equal(SL.visuals.csv('{"x":["a","b,c"],"series":[{"name":"n","data":[1,2]},{"name":"m","data":[3]}]}'), 'label,n,m\na,1,3\n"b,c",2,');
});

test('an SVG is rebuilt with nothing that runs, loads or reaches outside the picture', () => {
  const src = '<svg viewBox="0 0 100 50" onload="alert(1)" width="100"><title>Flow</title><script>alert(2)</script>' +
    '<style>rect{fill:url(https://e.com/x)}</style><foreignObject><div onclick="x">hi</div></foreignObject>' +
    '<defs><marker id="arrow"><path d="M0 0L5 5"/></marker><linearGradient id="g"><stop offset="0" stop-color="var(--accent)"/></linearGradient></defs>' +
    '<rect x="1" y="2" width="10" height="10" fill="url(#g)" stroke="var(--line)" onclick="alert(3)" style="fill:url(http://e.com/a);stroke-width:2"/>' +
    '<a href="javascript:alert(4)"><text x="5" y="5">click &lt;me&gt;</text></a>' +
    '<use href="#arrow"/><use href="https://e.com/sprite.svg#x"/><image href="https://e.com/p.png"/>' +
    '<line x1="0" y1="0" x2="5" y2="5" marker-end="url(#arrow)"/><text x="1" y="9" font-size="4">a &amp; b <![CDATA[<i>]]></text></svg>';
  const h = md(fence('svg', src)), pic = h.slice(h.indexOf('<svg'));
  for (const bad of [/onload|onclick/, /<script|alert\(2\)/, /<style/, /foreignObject|<div/, /https:\/\/e\.com|http:\/\/e\.com/, /javascript:/, /<a\b/, /<image/, /click &lt;me&gt;/])
    assert.doesNotMatch(pic, bad, String(bad));
  const k = /data-vz="([a-z0-9]+)"/.exec(h)[1];
  assert.match(h, new RegExp('<marker id="vz' + k + '-arrow">'), 'ids are the picture\'s own');
  assert.match(h, new RegExp('fill="url\\(#vz' + k + '-g\\)"'));
  assert.match(h, new RegExp('marker-end="url\\(#vz' + k + '-arrow\\)"'));
  assert.match(h, new RegExp('<use href="#vz' + k + '-arrow"/>'));
  assert.equal((h.match(/<use/g) || []).length, 1, 'a use of another file is dropped');
  assert.match(h, /stop-color="var\(--accent\)"/); assert.match(h, /stroke="var\(--line\)"/);
  assert.match(h, /style="stroke-width:2"/, 'a style keeps only its safe declarations');
  assert.match(h, />a &amp; b &lt;i&gt;<\/text>/);
  assert.match(h, /<span class="vz-t">Flow<\/span>/);
  assert.match(h, /aria-label="Flow"/);
});

test('text that is not an SVG says so', () => {
  assert.match(md(fence('svg', '<div>not a picture</div>')), /it has no &lt;svg&gt; element/);
  assert.match(md(fence('svg', '<p><svg viewBox="0 0 1 1"><rect/></svg></p>')), /<svg aria-label="a picture the agent drew" viewBox="0 0 1 1"/);
});

test('a widget runs in the sandboxed widget frame, and only once its message is complete', () => {
  const src = '<title>Loan calculator</title><input type="range" id="r"><script>document.body.append(1)</script>';
  const h = md(fence('widget', src));
  assert.match(h, /<iframe class="vz-wf" data-wf="[a-z0-9]+" sandbox="allow-scripts" src="\/api\/preview\/widget" title="Loan calculator"/);
  assert.doesNotMatch(h, /<script|<input/, 'its markup is never the page\'s');
  assert.match(h, /<span class="vz-t">Loan calculator<\/span>/);
  const live = md(fence('widget', src), { live: true });
  assert.doesNotMatch(live, /<iframe/); assert.match(live, /starts when the message is complete/);
});

test('a block still being written shows what is coming, not half its source', () => {
  for (const [lang, word] of [['chart', 'chart'], ['svg', 'picture'], ['widget', 'interactive view'], ['mermaid', 'diagram']]) {
    const h = md('Here it is:\n\n```' + lang + '\n{"type": "bar", "ser', { live: true });
    assert.match(h, new RegExp('vz vz-' + lang + ' wait'), lang); assert.match(h, new RegExp(word), lang);
    assert.doesNotMatch(h, /&quot;ser/, lang);
  }
  assert.match(md('```go\nfunc f() {'), /<pre class="pv-code" data-lang="go">/, 'code is code, open or not');
});

test('callouts, and tables with their copy button', () => {
  const h = md('> [!WARNING]\n> The **cache** is cold.\n\n> plain quote\n\n| a | b |\n|---|--:|\n| 1 | 2 |\n');
  assert.match(h, /<div class="callout warning" role="note"><div class="callout-t">Warning<\/div><p>The <strong>cache<\/strong> is cold.<\/p><\/div>/);
  assert.match(h, /<blockquote><p>plain quote<\/p><\/blockquote>/);
  assert.match(h, /<div class="vz-tbar"><span>1 row<\/span><button type="button" class="vz-b" data-vz-tbl/);
  assert.match(h, /<td class="r">2<\/td>/);
});

test('a picture nested past the depth limit is refused at once, however its tags close', () => {
  const src = '<svg viewBox="0 0 1 1">' + '<x>'.repeat(40000) + '</y>'.repeat(40000) + '</svg>';
  const t0 = Date.now(), h = md(fence('svg', src));
  assert.ok(Date.now() - t0 < 1500, 'it took ' + (Date.now() - t0) + ' ms');
  assert.match(h, /nested more than 200 deep/);
});

test('a pie of several series says it draws one; bars below zero stand on zero', () => {
  assert.match(md(fence('chart', '{"type":"pie","series":[{"data":[1]},{"data":[2]}]}')), /a pie chart draws one series \(its slices\); this one has 2/);
  const h = md(fence('chart', '{"type":"bar","series":[{"data":[-5,-1]}]}'));
  const base = +/class="vz-base" x1="[\d.]+" x2="[\d.]+" y1="([\d.]+)"/.exec(h)[1];
  for (const m of h.matchAll(/class="vz-col" x="[\d.]+" y="([\d.]+)" width="[\d.]+" height="([\d.]+)"/g)) assert.ok(Math.abs(+m[1] - base) < 0.2, 'a bar hangs from the zero line');
});

test('a message that ended with a visual fence still open shows it as written, not as coming', () => {
  const h = md('Done.\n\n```mermaid\ngraph TD; A-->B');
  assert.doesNotMatch(h, /wait/); assert.match(h, /vz-mermaid/);
  assert.match(md('```chart\n{"type":"bar"', {}), /could not be drawn/);
});
