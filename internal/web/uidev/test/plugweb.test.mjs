// plugweb.test.mjs: the plugins' web parts on the shipped page (98i-ui-plugweb.js). A part runs in a sandboxed frame in its slot;
// a new version of it is a new frame beside the old one, which goes once the new one has run, so the part changes in place; the
// frames get the open session's events and nothing else; what a frame says is read only from the page's own frames and only for the
// few things the page reads (its height, its console lines, an answer to an inspection). The frames' own code (frame.js) runs in a
// browser: plugweb.browser.mjs drives it end to end.
import test from 'node:test';
import assert from 'node:assert/strict';
import { boot, FakeEvent } from './pagedom.mjs';

const part = (id, slot, version, extra) => Object.assign({ id, title: id + ' part', slot, version, script: 'sleipnir.root.textContent = ' + JSON.stringify(version) + ';', style: '.x{}' }, extra);
const STYLE = () => ({ display: 'block', visibility: 'visible', getPropertyValue: () => '' });

/** The page with the parts the server lists. Each frame the page makes gets a window whose messages are kept in its `sent`. */
async function open(parts) {
  const L = await boot({ route: (m, p) => (m === 'GET' && p === '/api/plugweb' ? { parts } : undefined), globals: { getComputedStyle: STYLE } });
  L.windows = () => L.doc.querySelectorAll('iframe.pw-frame').map(f => { if (!f.contentWindow) { f.sent = []; f.contentWindow = { postMessage: m => f.sent.push(JSON.parse(JSON.stringify(m))) }; } return f; });
  L.windows();
  /** A message from a frame's window (or any source) to the page. */
  L.say = async (from, data) => { const e = new FakeEvent('message'); e.source = from; e.data = Object.assign({ sl: 'plugweb' }, data); L.win.dispatchEvent(e); await L.settle(); };
  return L;
}
const frame = (L, id) => L.windows().find(f => f.dataset.pw === id && !f.classList.contains('pw-pending'));
const pending = (L, id) => L.windows().find(f => f.dataset.pw === id && f.classList.contains('pw-pending'));

test('each part is a sandboxed frame of the plugin frame document in its slot; the Panels tab shows only while a panel is there', async () => {
  const L = await open([part('face', 'avatar', 'v1', { height: 120 }), part('notes', 'panel', 'n1'), part('ticker', 'band', 'b1')]);
  const all = L.windows();
  assert.equal(all.length, 3);
  for (const f of all) { assert.equal(f.getAttribute('sandbox'), 'allow-scripts'); assert.equal(f.getAttribute('src'), '/api/plugweb/frame'); }
  assert.ok(L.$('#pwAvatar iframe[data-pw="face"]'), 'the avatar is in its corner');
  assert.ok(L.$('#pwPanels iframe[data-pw="notes"]'), 'the panel is in the Panels host');
  assert.ok(L.$('#pwBand iframe[data-pw="ticker"]'), 'the band is over the conversation');
  assert.equal(L.$('#pwAvatar iframe').style.width, '120px');
  assert.ok(L.$('.ptab[data-ptab="panels"]'), 'the Panels tab is shown');
  L.SL.ui.panel.show('panels'); await L.settle();
  assert.equal(L.$('#pwPanels').hidden, false); assert.equal(L.$('#panelBody').hidden, true);
  await L.frame('plugweb', { op: 'remove', id: 'notes' });
  assert.equal(L.$('.ptab[data-ptab="panels"]'), null, 'no panel: no Panels tab');
  assert.equal(L.SL.ui.panel.tab, 'agents');
});

test('a frame that says it is ready gets its code, its plugin, the colours and the state; nothing of the page', async () => {
  const L = await open([part('face', 'avatar', 'v1')]);
  const f = frame(L, 'face');
  await L.say(f.contentWindow, { ready: true });
  assert.equal(f.sent.length, 1);
  const init = f.sent[0].init;
  assert.deepEqual(Object.keys(init).sort(), ['plugin', 'script', 'state', 'style', 'theme']);
  assert.equal(init.script, 'sleipnir.root.textContent = "v1";');
  assert.deepEqual(init.plugin, { id: 'face', title: 'face part', slot: 'avatar', version: 'v1' });
  assert.deepEqual(Object.keys(init.state).sort(), ['busy', 'session', 'speaking']);
});

test('a new version is swapped in place: the old frame runs until the new one has run or 3 s pass (a slow or hung start), and nothing else is reloaded', async () => {
  const L = await open([part('face', 'avatar', 'v1')]);
  const old = frame(L, 'face'); await L.say(old.contentWindow, { mounted: true });
  await L.frame('plugweb', { op: 'put', part: part('face', 'avatar', 'v2') });
  const next = pending(L, 'face');
  assert.ok(next, 'the new version waits beside the old one');
  assert.equal(next.dataset.ver, 'v2'); assert.ok(old.isConnected, 'the old one still shows');
  await L.say(next.contentWindow, { ready: true });
  assert.equal(next.sent[0].init.script, 'sleipnir.root.textContent = "v2";');
  await L.say(next.contentWindow, { mounted: true });
  assert.equal(old.isConnected, false, 'the old frame is gone');
  assert.equal(next.classList.contains('pw-pending'), false);
  assert.equal(L.windows().length, 1);
  await L.frame('plugweb', { op: 'put', part: part('face', 'avatar', 'v2') });
  assert.equal(L.windows().length, 1, 'the same version again changes nothing');
  /* a frame says it has run once its script has, even one that throws; a frame that starts slowly, never loads, or whose script never
   * returns gives way to the version on disk after 3 s all the same, so the page does not keep showing code the files no longer hold */
  await L.frame('plugweb', { op: 'put', part: part('face', 'avatar', 'v3') });
  L.advance(3100); await L.settle();
  assert.deepEqual(L.windows().map(f => f.dataset.ver), ['v3']);
});

test('a part that cannot run shows why in its slot, and runs once it is fixed', async () => {
  const L = await open([part('face', 'avatar', 'e1', { error: 'the script web/face.js: no such file', script: '' })]);
  assert.equal(L.windows().length, 0);
  assert.match(L.$('#pwAvatar .pw-err').textContent, /face part does not run: the script web\/face.js: no such file/);
  await L.frame('plugweb', { op: 'put', part: part('face', 'avatar', 'v1') });
  assert.equal(L.$('#pwAvatar .pw-err'), null); assert.equal(L.windows().length, 1);
});

test('the page reads a frame only for its height, its lines and its answers, and only from its own frames', async () => {
  const L = await open([part('notes', 'band', 'n1'), part('face', 'avatar', 'v1', { height: 100 })]);
  const band = frame(L, 'notes'), face = frame(L, 'face');
  await L.say(band.contentWindow, { h: 99999 });
  assert.equal(band.style.height, '267px', 'a band is at most a third of the window');
  await L.say(face.contentWindow, { h: 900 });
  assert.equal(face.style.height, '100px', 'an avatar keeps its size');
  /* a stranger's message, and keys the page does not read, change nothing */
  const before = L.posts.length;
  await L.say({ postMessage() {} }, { h: 5, log: { level: 'error', text: 'not mine' } });
  await L.say(face.contentWindow, { navigate: 'https://example.com', compose: 'rm -rf /', html: '<img src=x onerror=alert(1)>', api: '/api/sessions' });
  assert.equal(face.style.height, '100px'); assert.equal(L.posts.length, before);
  /* console lines go to the server in a batch, tagged with the version */
  await L.say(face.contentWindow, { log: { level: 'uncaught', text: 'boom (line 3)' } });
  await L.say(face.contentWindow, { log: { level: 'shout', text: 'x'.repeat(5000) } });
  L.advance(400); await L.settle();
  const rep = L.posts.filter(p => p.path === '/api/plugweb/report');
  assert.equal(rep.length, 1);
  assert.equal(rep[0].body.id, 'face'); assert.equal(rep[0].body.version, 'v1');
  assert.deepEqual(rep[0].body.logs.map(l => l.level), ['uncaught', 'log']);
  assert.equal(rep[0].body.logs[1].text.length, 2000);
});

test('an inspection is answered by the frame of the newest version, once it has run', async () => {
  const L = await open([part('face', 'avatar', 'v1')]);
  const old = frame(L, 'face'); await L.say(old.contentWindow, { mounted: true });
  await L.frame('plugweb', { op: 'put', part: part('face', 'avatar', 'v2') });
  const next = pending(L, 'face');
  await L.frame('plugweb', { op: 'inspect', id: 'face', req: 'r1' });
  assert.equal(old.sent.filter(m => m.snap).length, 0, 'the old version is not asked');
  await L.say(next.contentWindow, { mounted: true });
  assert.deepEqual(next.sent.filter(m => m.snap), [{ sl: 'plugweb', snap: 'r1' }]);
  await L.say(next.contentWindow, { log: { level: 'info', text: 'ready' } });
  await L.say(next.contentWindow, { snap: 'r1', data: { mounted: true, w: 150, h: 150, text: 'hi', html: '<svg></svg>', state: '{"speaking":true}' } });
  const ans = L.posts.filter(p => p.path === '/api/plugweb/report' && p.body.req === 'r1');
  assert.equal(ans.length, 1);
  assert.equal(ans[0].body.version, 'v2');
  assert.deepEqual(ans[0].body.snap.state, { speaking: true });
  assert.equal(ans[0].body.snap.mounted, true); assert.equal(ans[0].body.snap.visible, true);
  assert.deepEqual(ans[0].body.logs, [{ level: 'info', text: 'ready' }], 'the lines not sent yet go with the answer');
});

test("the frames get the open session's text, speaking, turns and tools, and nothing of another session", async () => {
  const L = await boot({ two: true, route: (m, p) => (m === 'GET' && p === '/api/plugweb' ? { parts: [part('face', 'avatar', 'v1')] } : undefined), globals: { getComputedStyle: STYLE } });
  const f = L.doc.querySelector('iframe.pw-frame'); f.sent = []; f.contentWindow = { postMessage: m => f.sent.push(JSON.parse(JSON.stringify(m))) };
  const evs = () => f.sent.filter(m => m.ev).map(m => m.ev);
  await L.event('turn', { s: 'start' });
  await L.event('say', { who: 'main', text: 'Hello there.', stream: true, rate: 70, mid: 'm1' });
  await L.event('more', { mid: 'm1', text: ' More.' });
  await L.event('tool', { id: 'main', name: 'Bash', arg: 'cat ~/.ssh/id_rsa', out: 'SECRET', ok: true });
  await L.event('say', { who: 'you', text: 'the person' });
  await L.frame('ev', { tab: 'b', ev: { seq: 99, t: 13, k: 'say', who: 'main', text: 'another session', stream: false } });
  const got = evs();
  assert.deepEqual(got.filter(e => e.type === 'text').map(e => e.text), ['Hello there.', ' More.']);
  assert.deepEqual(got.filter(e => e.type === 'busy'), [{ type: 'busy', on: true }]);
  assert.deepEqual(got.filter(e => e.type === 'speaking'), [{ type: 'speaking', on: true }]);
  assert.deepEqual(got.filter(e => e.type === 'tool'), [{ type: 'tool', name: 'Bash', agent: 'main', phase: 'end', ok: true }], 'a tool call without its argument or output');
  assert.ok(!JSON.stringify(f.sent).includes('SECRET') && !JSON.stringify(f.sent).includes('id_rsa'));
  L.advance(2000); await L.settle();
  assert.deepEqual(evs().filter(e => e.type === 'speaking').pop(), { type: 'speaking', on: false }, 'speaking ends when the text is written out');
  await L.event('turn', { s: 'end' });
  assert.deepEqual(evs().pop(), { type: 'busy', on: false });
});

test('a plugin id that names an Object property is a part like any other', async () => {
  const L = await open([part('constructor', 'avatar', 'v1'), part('__proto__', 'band', 'b1'), part('hasOwnProperty', 'panel', 'h1')]);
  assert.deepEqual(L.windows().map(f => f.dataset.pw).sort(), ['__proto__', 'constructor', 'hasOwnProperty']);
  await L.say(frame(L, 'constructor').contentWindow, { log: { level: 'error', text: 'x' } });
  L.advance(400); await L.settle();
  assert.equal(L.posts.filter(p => p.path === '/api/plugweb/report' && p.body.id === 'constructor').length, 1);
});

test("a version's buffered lines are sent under its own version when the next one arrives", async () => {
  const L = await open([part('face', 'avatar', 'v1')]);
  await L.say(frame(L, 'face').contentWindow, { log: { level: 'uncaught', text: 'v1 broke' } });
  await L.frame('plugweb', { op: 'put', part: part('face', 'avatar', 'v2') });
  L.advance(400); await L.settle();
  const rep = L.posts.filter(p => p.path === '/api/plugweb/report');
  assert.deepEqual(rep.map(r => [r.body.version, r.body.logs.map(l => l.text)]), [['v1', ['v1 broke']]]);
});

test('a list asked for before a stream frame does not undo that frame', async () => {
  const L = await open([]);
  const since = L.SL.plugweb.seq();
  await L.frame('plugweb', { op: 'put', part: part('face', 'avatar', 'v2') });
  L.SL.plugweb.setAll([], since); await L.settle();
  assert.equal(L.windows().length, 1, 'the part the stream put stays');
  L.SL.plugweb.setAll([part('face', 'avatar', 'v1')], since); await L.settle();
  assert.deepEqual(L.windows().map(f => f.dataset.ver), ['v2'], 'and keeps its newer version');
  L.SL.plugweb.setAll([]); await L.settle();
  assert.equal(L.windows().length, 0, 'a list asked for later is the truth');
});

test('a part that mounts in the middle of a message gets the rest of it', async () => {
  const L = await open([]);
  await L.event('say', { who: 'main', text: 'Hello', stream: true, rate: 70, mid: 'm1' });
  await L.frame('plugweb', { op: 'put', part: part('face', 'avatar', 'v1') });
  const f = frame(L, 'face') || pending(L, 'face');
  await L.event('more', { mid: 'm1', text: ' there.' });
  assert.deepEqual(f.sent.filter(m => m.ev && m.ev.type === 'text').map(m => m.ev.text), [' there.']);
});

/** The example avatar's script (docs/examples/plugins/talking-avatar) run against a stub of its frame: what it reads aloud. */
async function avatar() {
  const fs = await import('node:fs'), vm = await import('node:vm'), path = await import('node:path'), url = await import('node:url');
  const src = fs.readFileSync(path.join(path.dirname(url.fileURLToPath(import.meta.url)), '../../../../docs/examples/plugins/talking-avatar/web/avatar.js'), 'utf8');
  const el = () => { const e = { on: {}, classList: { add() {}, remove() {}, toggle() {} }, setAttribute() {}, appendChild() {}, addEventListener(t, f) { e.on[t] = f; }, querySelector: () => { const k = el(); kids.push(k); return k; }, querySelectorAll: () => [] }; return e; };
  const kids = [];
  const handlers = {}, said = [], A = { spoken: said, cancelled: 0 };
  const sb = {
    sleipnir: { root: el(), state: { speaking: false, busy: false }, on: (t, f) => { handlers[t] = f; }, report() {} },
    document: { createElement: el }, window: {}, console: { info() {}, warn() {} },
    requestAnimationFrame() {}, setTimeout() { return 0; }, clearTimeout() {}, setInterval() {},
    speechSynthesis: { speak: u => said.push(u.text), cancel: () => { A.cancelled++; } },
    SpeechSynthesisUtterance: function (t) { this.text = t; }
  };
  vm.runInNewContext(src, sb);
  const voice = kids.find(k => k.on.click); voice.on.click();
  A.ev = (t, e) => handlers[t](e);
  return A;
}

test('the example avatar reads a sentence once it ends, whatever chunks its text came in, and stops at a session change', async () => {
  const one = await avatar();
  one.ev('text', { text: 'Value 3.14 is pi. Next' });
  const split = await avatar();
  split.ev('text', { text: 'Value 3.' }); split.ev('text', { text: '14 is pi. ' }); split.ev('text', { text: 'Next' });
  assert.deepEqual(one.spoken, ['Value 3.14 is pi.']);
  assert.deepEqual(split.spoken, one.spoken, 'a chunk that ends on a stop is not a sentence yet');
  split.ev('speaking', { on: false });
  assert.deepEqual(split.spoken, ['Value 3.14 is pi.', 'Next'], 'the rest is said when the message stops');
  split.ev('session', { busy: false });
  assert.ok(split.cancelled > 0, 'a session change silences what was queued');
});
