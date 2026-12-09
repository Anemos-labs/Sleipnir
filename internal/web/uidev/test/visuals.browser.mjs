// visuals.browser.mjs: the visuals an agent draws (96d-visuals.js) on the REAL server (`sleipnir web --fixture orders`) in headless
// Chromium, where a fake DOM cannot tell: an answer with every kind of block is put in the conversation, and then
//   - the widget frame runs the view, keeps a JSON data block its script reads, sizes itself, and its sleipnir.ask fills the composer;
//   - a chart's legend hides a series, in the card and in the expanded dialog; Tab stays in the dialog and Escape closes it;
//   - the value under the pointer stays inside its card, however long the label;
//   - the diagram is drawn.
// Screenshots go to OUT (default a temporary directory).
//
//   go build -o /tmp/x/sleipnir ./cmd/sleipnir
//   SLEIPNIR_BIN=/tmp/x/sleipnir [OUT=dir] node internal/web/uidev/test/visuals.browser.mjs
//
// The server runs with HOME and SLEIPNIR_HOME in a fresh temporary directory, removed at the end. It needs a Chromium (CHROME_PATH,
// or the Playwright headless shell: see cdp.mjs); it is not part of `node --test` and not of CI.
import { spawn } from 'node:child_process';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { fileURLToPath } from 'node:url';
import assert from 'node:assert/strict';

const here = path.dirname(fileURLToPath(import.meta.url));
const { open } = await import(path.join(here, 'cdp.mjs'));
const bin = process.env.SLEIPNIR_BIN; if (!bin) { console.log('skip: set SLEIPNIR_BIN to a built ./cmd/sleipnir'); process.exit(0); }
const home = fs.mkdtempSync(path.join(process.env.SCRATCH || os.tmpdir(), 'web-visuals-')), out = process.env.OUT || fs.mkdtempSync(path.join(process.env.SCRATCH || os.tmpdir(), 'web-visuals-shots-'));
const srv = spawn(bin, ['web', '--addr', '127.0.0.1:0', '--fixture', 'orders'], { stdio: ['ignore', 'pipe', 'pipe'], env: { ...process.env, HOME: home, SLEIPNIR_HOME: path.join(home, 'state') } });
let serr = ''; srv.stderr.on('data', d => { serr += d; });
const cleanup = () => { try { srv.kill('SIGKILL'); } catch { /* gone */ } try { fs.rmSync(home, { recursive: true, force: true }); } catch { /* busy */ } };
process.once('exit', cleanup);
const stop = async () => { if (srv.exitCode == null) { srv.kill('SIGINT'); await Promise.race([new Promise(r => srv.once('exit', r)), new Promise(r => setTimeout(r, 10000))]); } cleanup(); };
const url = await new Promise((res, rej) => { let b = ''; srv.stdout.on('data', d => { b += d; const i = b.indexOf('\n'); if (i >= 0) res(b.slice(0, i).trim()); }); setTimeout(() => rej(new Error('no address: ' + serr.slice(-500))), 20000); });

const f = (lang, body) => '```' + lang + '\n' + body + '\n```\n\n';
const answer = 'Here is what I found.\n\n' +
  f('chart', JSON.stringify({ type: 'bar', title: 'Hits', x: ['a label long enough to be wrapped inside the tip of the chart', 'b'], series: [{ name: 'a series whose name is about as long as a name may be, sixty', data: [3, 5] }, { name: 'two', data: [4, 2] }] })) +
  f('mermaid', 'graph LR; A-->B') +
  f('widget', '<title>Data view</title><script type="application/json" id="data">{"x": 41}</script><p id="out">waiting</p><button id="ask">Ask</button>' +
    '<script>const d = JSON.parse(document.getElementById("data").textContent); document.getElementById("out").textContent = "x is " + (d.x + 1); document.getElementById("ask").onclick = () => sleipnir.ask("x is " + (d.x + 1));</script>');

const p = await open(url, { w: 1280, h: 900 });
const ev = js => p.eval('(async () => { ' + js + ' })()');
let failed = 0;
const step = async (name, fn) => { try { await fn(); console.log('ok   ' + name); } catch (e) { failed++; console.log('FAIL ' + name + ': ' + e.message); } };
try {
  await p.sleep(2500);
  await ev('const log = document.querySelector("[role=log]"), d = document.createElement("div"); d.className = "msg say"; d.innerHTML = "<div class=\\"mt md\\">" + SL.ui.prose(' + JSON.stringify(answer) + ') + "</div>"; log.appendChild(d); return 1;');
  await p.sleep(3000);
  await step('the widget runs, reads its JSON data block and sizes itself', async () => {
    const st = JSON.parse(await ev('const w = document.querySelector(".vz-wf"); w.scrollIntoView({block: "center"}); return JSON.stringify({on: w.classList.contains("on"), h: parseInt(w.style.height, 10)});'));
    assert.ok(st.on && st.h > 40 && st.h < 400, JSON.stringify(st));
    await p.sleep(400); await p.shot(path.join(out, 'widget.png'));
    const r = JSON.parse(await ev('const b = document.querySelector(".vz-wf").getBoundingClientRect(); return JSON.stringify({x: b.left, y: b.top});'));
    await p.click(r.x + 40, r.y + 66); await p.sleep(600);
    assert.equal(await ev('return document.querySelector("textarea").value;'), 'x is 42', 'the view read its data and asked with it');
  });
  await step('the diagram is drawn', async () => { assert.ok(await ev('return !!document.querySelector(".vz-mermaid .pv-mmd.done img");')); });
  await step('the legend hides a series in the card', async () => {
    await ev('document.querySelector(".vz-chart .vz-li[data-vz-s=\\"1\\"]").click(); return 1;');
    assert.ok(await ev('return document.querySelector(".vz-chart .vz-s[data-vz-s=\\"1\\"]").classList.contains("off");'));
    await ev('document.querySelector(".vz-chart .vz-li[data-vz-s=\\"1\\"]").click(); return 1;');
  });
  await step('the tip stays inside the card, however long its label', async () => {
    await ev('document.querySelector(".vz-chart").scrollIntoView({block: "center"}); return 1;'); await p.sleep(300);
    const c = JSON.parse(await ev('const b = document.querySelector(".vz-chart .vz-col").getBoundingClientRect(); return JSON.stringify({x: b.left + b.width / 2, y: b.top + b.height / 2});'));
    await p.move(c.x, c.y); await p.sleep(300);
    const r = JSON.parse(await ev('const t = document.querySelector(".vz-chart .vz-tip").getBoundingClientRect(), k = document.querySelector(".vz-chart").getBoundingClientRect(); return JSON.stringify({t: [t.left, t.right], k: [k.left, k.right], shown: !document.querySelector(".vz-chart .vz-tip").hidden});'));
    assert.ok(r.shown && r.t[0] >= r.k[0] - 0.5 && r.t[1] <= r.k[1] + 0.5, JSON.stringify(r));
    await p.shot(path.join(out, 'tip.png'));
  });
  await step('the expanded chart: its legend works, Tab stays in it, Escape closes it', async () => {
    await ev('document.querySelector(".vz-chart [data-vz-act=max]").click(); return 1;'); await p.sleep(300);
    await ev('document.querySelector(".vz-max .vz-li[data-vz-s=\\"0\\"]").click(); return 1;');
    assert.ok(await ev('return document.querySelector(".vz-max .vz-s[data-vz-s=\\"0\\"]").classList.contains("off");'), 'the legend of the expanded chart hides its series');
    for (let i = 0; i < 6; i++) { await p.key('Tab'); assert.ok(await ev('return !!document.activeElement.closest(".vz-max");'), 'focus left the dialog at Tab ' + (i + 1)); }
    await p.key('Tab', 8); assert.ok(await ev('return !!document.activeElement.closest(".vz-max");'), 'focus left the dialog at Shift+Tab');
    await p.shot(path.join(out, 'expanded.png'));
    await p.key('Escape'); await p.sleep(200);
    assert.ok(await ev('return !document.querySelector(".vz-max") && document.activeElement.dataset.vzAct === "max";'), 'Escape closes it and gives focus back');
  });
  const errs = p.errors.filter(e => !/401|ERR_CONNECTION|favicon/.test(e));
  await step('no error on the page', async () => { assert.deepEqual(errs, []); });
} finally { await p.close(); await stop(); }
console.log((failed ? failed + ' failed' : 'all passed') + '; screenshots in ' + out);
process.exit(failed ? 1 : 0);
