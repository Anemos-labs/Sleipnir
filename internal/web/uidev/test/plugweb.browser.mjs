// plugweb.browser.mjs: a plugin's web part, end to end, in headless Chromium. Runs `sleipnir web --fixture avatar` (a scripted agent
// that writes the talking avatar plugin, shows it with the sleipnir tool's ui action, changes its style and looks at it), asks it for
// the avatar from the page, and checks that the part runs in its sandboxed frame in the avatar slot, that the agent's inspection read
// what it drew, that its mouth moves while the answer is written out, that a change of its files is swapped in place without a reload
// of the page, that an error of a new version reaches the server, and that the frame reaches nothing outside itself. Screenshots go to
// OUT (default /tmp/plugweb-shots).
//
//   go build -o /tmp/sleipnir ./cmd/sleipnir
//   SLEIPNIR=/tmp/sleipnir node internal/web/uidev/test/plugweb.browser.mjs
//
// It needs a Chromium (CHROME_PATH, or the Playwright headless shell: see cdp.mjs); it is not part of `node --test` and not of CI.
import { spawn } from 'node:child_process';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import assert from 'node:assert/strict';
import { fileURLToPath } from 'node:url';

const here = path.dirname(fileURLToPath(import.meta.url));
const { open } = await import(path.join(here, 'cdp.mjs'));
const bin = process.env.SLEIPNIR; if (!bin) { console.log('skip: set SLEIPNIR to a built ./cmd/sleipnir'); process.exit(0); }
const out = process.env.OUT || '/tmp/plugweb-shots'; fs.mkdirSync(out, { recursive: true });
const home = fs.mkdtempSync(path.join(os.tmpdir(), 'plugweb-home-'));
const srv = spawn(bin, ['web', '--fixture', 'avatar', '--addr', '127.0.0.1:0'], { env: Object.assign({}, process.env, { SLEIPNIR_HOME: home }), stdio: ['ignore', 'pipe', 'inherit'] });
process.once('exit', () => { try { srv.kill('SIGTERM'); } catch { /* gone */ } try { fs.rmSync(home, { recursive: true, force: true }); } catch { /* gone */ } });
const url = await new Promise((res, rej) => { let b = ''; srv.stdout.on('data', d => { b += d; const m = /http:\/\/127\.0\.0\.1:\d+\/\?token=\S+/.exec(b); if (m) res(m[0]); }); setTimeout(() => rej(new Error('the server printed no address')), 20000); });
const p = await open(url, { w: 1280, h: 800 });
let failed = 0;
const ok = (what, fn) => { try { fn(); console.log('ok', what); } catch (e) { failed++; console.log('FAIL', what + ':', e.message); } };
const until = async (js, ms = 15000) => { const t0 = Date.now(); for (;;) { const v = await p.eval(js); if (v) return v; if (Date.now() - t0 > ms) return v; await p.sleep(150); } };
try {
  await until(`!!(window.SL && SL.sessions && SL.sessions.active && SL.sessions.active.id && document.getElementById('pwAvatar'))`);
  await p.eval(`window.__mark = 'no reload'; window.__reports = []; const post = SL.api.post; SL.api.post = function (u, b) { if (u !== '/api/plugweb/report') return post.apply(this, arguments); const rec = JSON.parse(JSON.stringify(b)); return post.apply(this, arguments).then(r => { rec.status = r.status; rec.ok = r.ok; rec.kept = r.data && r.data.kept; window.__reports.push(rec); return r; }); }; true`);
  /* the person asks for the avatar */
  await p.eval(`(() => { const i = document.getElementById('input'); i.value = 'add a talking avatar that speaks when you do'; i.dispatchEvent(new Event('input', { bubbles: true })); document.getElementById('composer').requestSubmit(); return true; })()`);
  const mounted = await until(`(() => { const x = SL.plugweb.frames['talking-avatar']; return !!(x && x.cur && !x.next); })()`, 30000);
  ok('the part is shown in the avatar slot, in a sandboxed frame', () => {
    assert.ok(mounted, 'no frame of talking-avatar took its place');
  });
  const frame = await p.eval(`(() => { const f = document.querySelector('#pwAvatar iframe.pw-frame'); return f && { sandbox: f.getAttribute('sandbox'), src: f.getAttribute('src'), w: f.getBoundingClientRect().width, h: f.getBoundingClientRect().height, n: document.querySelectorAll('.pw-frame').length }; })()`);
  ok('the frame is sandboxed with scripts only, 150 px square, and there is one', () => {
    assert.equal(frame.sandbox, 'allow-scripts'); assert.equal(frame.src, '/api/plugweb/frame'); assert.equal(Math.round(frame.w), 150); assert.equal(Math.round(frame.h), 150); assert.equal(frame.n, 1);
  });
  /* the mouth moves while the answer is written out: sample the frame's own report of its mouth */
  const samples = [];
  for (let i = 0; i < 24; i++) {
    const s = await p.eval(`new Promise(res => { const f = SL.plugweb.frames['talking-avatar'].cur; const req = 'probe' + Math.random(); const h = e => { if (e.source === f.contentWindow && e.data && e.data.snap === req) { removeEventListener('message', h); res(e.data.data); } }; addEventListener('message', h); f.contentWindow.postMessage({ sl: 'plugweb', snap: req }, '*'); setTimeout(() => res(null), 1000); })`);
    if (s) samples.push(s);
    if (i === 6) await p.shot(path.join(out, 'speaking.png'));
    await p.sleep(120);
  }
  const states = samples.map(s => { try { return JSON.parse(s.state); } catch { return null; } }).filter(Boolean);
  const mouths = new Set(states.filter(s => s.speaking).map(s => s.mouth));
  ok('the frame answers what it drew: the face and its reported state', () => {
    assert.ok(samples.length > 10, 'few answers: ' + samples.length);
    assert.match(samples[0].html, /<svg[^>]*role="img"/); assert.match(samples[0].html, /class="mouth"/);
  });
  ok('the mouth opens and shuts while the assistant speaks', () => {
    assert.ok(states.some(s => s.speaking), 'never speaking: ' + JSON.stringify(states.slice(0, 3)));
    assert.ok(mouths.size >= 3, 'the mouth took ' + mouths.size + ' shapes: ' + [...mouths]);
  });
  await until(`!SL.plugweb.feed.speaking`, 20000);
  await p.shot(path.join(out, 'quiet.png'));
  const inspected = await p.eval(`(async () => { const S = SL.sessions.active; const t = S.log.filter(e => e.k === 'tool' && e.name === 'Sleipnir' && e.tid).map(e => e.tid); const outs = []; for (const id of [...new Set(t)]) { const d = await SL.api.get('/api/sessions/' + S.id + '/tools/main/' + id); if (d.ok && /web part/.test(d.data.output)) outs.push(d.data.output); } return outs; })()`);
  if (process.env.VERBOSE) inspected.forEach(o => console.log(o + '\n'));
  ok("the agent's load and inspection read the running part: mounted, on screen, its face, no errors", () => {
    assert.ok(inspected.length >= 2, 'outputs: ' + inspected.length);
    for (const o of inspected) { assert.match(o, /frame: mounted, on screen, 150×150 px/); assert.match(o, /class="mouth"/); assert.match(o, /errors of this version: none/); assert.match(o, /talking avatar ready/); }
  });
  /* a change of the style is swapped in place */
  const cwd = await p.eval(`SL.sessions.active.cwd || (SL.live.tabs[SL.sessions.active.id] || {}).cwd`);
  const css = path.join(cwd, 'plugins/talking-avatar/web/avatar.css'), js = path.join(cwd, 'plugins/talking-avatar/web/avatar.js');
  const ver0 = await p.eval(`SL.plugweb.parts['talking-avatar'].version`);
  fs.appendFileSync(css, '\n.av .head{fill:#ff00aa}\n');
  const swapped = await until(`SL.plugweb.parts['talking-avatar'].version !== ${JSON.stringify(ver0)} && !SL.plugweb.frames['talking-avatar'].next && SL.plugweb.frames['talking-avatar'].cur.dataset.ver === SL.plugweb.parts['talking-avatar'].version`, 8000);
  await p.sleep(400); await p.shot(path.join(out, 'swapped.png'));
  const after = await p.eval(`({ mark: window.__mark, frames: document.querySelectorAll('.pw-frame').length })`);
  ok('an edit of its style is swapped in place, with no reload of the page', () => {
    assert.ok(swapped, 'the new version did not take the place of the old');
    assert.equal(after.mark, 'no reload'); assert.equal(after.frames, 1);
  });
  /* a broken version reports its error; the fixed one runs again */
  const good = fs.readFileSync(js, 'utf8');
  await p.eval(`window.__reports.length = 0; true`);
  fs.writeFileSync(js, good.replace("console.info('talking avatar ready');", "console.info('talking avatar ready'); undefinedThing.call();"));
  const errored = await until(`(() => { const r = window.__reports.find(r => (r.logs || []).some(l => l.level === 'uncaught' && /undefinedThing/.test(l.text))); return r && { ok: r.ok, kept: r.kept, id: r.id, version: r.version, text: r.logs.find(l => l.level === 'uncaught').text }; })()`, 8000);
  /* the server keeps lines of the version it serves: the report must name that version, and the server must have taken it */
  const served = await p.eval(`SL.api.get('/api/plugweb').then(r => (r.data.parts.find(x => x.id === 'talking-avatar') || {}).version)`);
  ok('an error of a new version reaches the server with its line, under the version the server serves', () => {
    assert.ok(errored, 'no uncaught error was reported');
    assert.equal(errored.ok, true, 'the server refused the report');
    assert.equal(errored.id, 'talking-avatar');
    assert.ok(errored.kept >= 1, 'the server kept none of the lines: ' + errored.kept);
    assert.equal(errored.version, served, 'the report names a version the server no longer serves, so it would drop the lines');
    assert.match(errored.text, /undefinedThing.*\(line \d+(:\d+)?\)/);
  });
  fs.writeFileSync(js, good);
  /* the frame reaches nothing: no request, no parent DOM, no cookie */
  const reach = await p.eval(`new Promise(async res => {
    const f = document.createElement('iframe'); f.setAttribute('sandbox', 'allow-scripts'); f.src = '/api/plugweb/frame'; document.body.appendChild(f);
    const got = {}; const h = e => { if (e.source !== f.contentWindow || !e.data) return; if (e.data.ready) f.contentWindow.postMessage({ sl: 'plugweb', init: { plugin: { id: 'probe' }, script: "(async () => { const r = {}; try { r.parent = !!parent.document; } catch (e) { r.parent = 'blocked'; } try { r.cookie = document.cookie; } catch (e) { r.cookie = 'blocked'; } try { await fetch('/api/plugweb'); r.fetch = 'reached'; } catch (e) { r.fetch = 'blocked'; } try { localStorage.x = 1; r.storage = 'reached'; } catch (e) { r.storage = 'blocked'; } console.log('probe:' + JSON.stringify(r)); })();" } }, '*'); if (e.data.log && /^probe:/.test(e.data.log.text)) { Object.assign(got, JSON.parse(e.data.log.text.slice(6))); removeEventListener('message', h); f.remove(); res(got); } };
    addEventListener('message', h); setTimeout(() => res(got), 5000); })`);
  ok('a part cannot reach the page, its cookie, the API or storage', () => {
    assert.equal(reach.parent, 'blocked'); assert.equal(reach.fetch, 'blocked'); assert.equal(reach.storage, 'blocked'); assert.ok(reach.cookie === '' || reach.cookie === 'blocked', 'cookie: ' + reach.cookie);
  });
  console.log('page errors:', JSON.stringify(p.errors || []));
} catch (e) { failed++; console.log('FAIL', e.stack || e.message); }
await p.close();
console.log(failed ? failed + ' failed' : 'all passed', '· screenshots in', out);
process.exit(failed ? 1 : 0);
