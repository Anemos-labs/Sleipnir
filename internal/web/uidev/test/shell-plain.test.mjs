// shell-plain.test.mjs: the shell says each fact once and in plain words (80-ui-shell.js, 84-ui-chat.js, 96-ui-nav.js): the header keeps
// the session, its goal, its spend and its agents and says rate limits only while they slow it; the Settings & tools menu has every page
// in whole words; the harness's own start-up lines and warnings go to the collapsed Notices line, not into
// the conversation; and the composer's GitHub switches say what they do and are off, with the reason, while the Delivery plugin is off.
import test from 'node:test';
import assert from 'node:assert/strict';
import { boot, FakeEvent } from './pagedom.mjs';
import { pluginsApi } from './plugindata.mjs';

/** A page whose server has the reference plugin catalogue with delivery on or off. */
async function page(deliveryOn, extra) {
  const c = pluginsApi().catalogue; Object.assign(c.plugins.find(p => p.id === 'delivery'), { enabled: deliveryOn, state: deliveryOn ? 'on' : 'off' }, extra || {});
  const L = await boot({ route(method, p) { if (method === 'GET' && (p === '/api/plugins' || /^\/api\/sessions\/[^/]+\/plugins$/.test(p))) return c; return undefined; } });
  await L.step(3); await L.settle(); return L;
}

test('the header: the session, its goal, its spend and its agents in plain words; rate limits only while they slow it', async () => {
  const L = await boot(); await L.step(3); await L.settle();
  const top = L.$('#top').textContent;
  assert.doesNotMatch(top, /\brpm\b|429s|retries|prefix warm/i, 'no rate or prefix jargon in the header: ' + top);
  assert.equal(L.$('#topName').textContent, 'a');
  assert.match(L.$('#goalT').textContent, /^No goal$/); assert.equal(L.$('#goalBtn').dataset.goal, 'none');
  assert.match(L.$('#topMeta .tm-bud').textContent, /^\$/, 'the spend');
  assert.match(L.$('#topMeta [data-panel-go="agents"]').textContent, /^1 of 2 agents at work$/, 'how many child agents work, which opens the Agents tab');
  assert.doesNotMatch(L.$('#topMeta').textContent, /rate limited|retrying/, 'no rate-limit word while nothing slows it');
  const S = L.SL.sessions.active; S.m.r429 = 2; S.m.retries = 3; S.m.ag.main.down = { why: 'is rate limiting (HTTP 429)', since: 0, next: 9, n: 1 }; L.SL.loop.dirty = true; await L.step(2); await L.settle();
  assert.match(L.$('#topMeta').textContent, /rate limited/); assert.match(L.$('#topMeta .warm').getAttribute('title'), /refused \(429\) 2, retries 3/);
  S.m.ag.main.down.why = 'fails with HTTP 503'; L.SL.loop.dirty = true; await L.step(2); await L.settle();
  assert.match(L.$('#topMeta').textContent, /retrying/, 'retries without a 429 are provider errors, not rate limits');
  S.m.ag.main.down = null; L.SL.loop.dirty = true; await L.step(2); await L.settle();
  assert.doesNotMatch(L.$('#topMeta').textContent, /rate limited|retrying/, 'a provider that answers again slows nothing, whatever the counts');
  assert.doesNotMatch(L.$('#statusLine').textContent, /\$\d/, 'the spend is the header\'s, not the status line\'s');
  assert.equal(L.$('#sBud').hidden, true, 'one session: the spend of every session is the header\'s');
  L.$('#topMeta [data-panel-go="agents"]').click(); await L.settle();
  assert.equal(L.$('#app').dataset.panel, 'open'); assert.equal(L.SL.ui.panel.tab, 'agents');
});

test('the Settings & tools menu: whole words, every page, the palette and help; the pages cover the conversation', async () => {
  const L = await boot(); await L.step(2); await L.settle();
  L.$('#menuBtn').click(); await L.settle();
  assert.equal(L.$('#menuBtn').getAttribute('aria-expanded'), 'true');
  const items = L.doc.querySelectorAll('#navMenu [data-go]');
  assert.deepEqual(items.map(i => i.dataset.go), ['settings:models', 'settings:defaults', 'plugins', 'tools', 'memory', 'research', 'scan', 'pentest', 'schedule', 'cache', 'palette', 'help']);
  assert.deepEqual(items.map(i => i.textContent.trim()), ['This session’s settingsapplies to this session only', 'Settings for every sessionsaved for every new session', 'Plugins', 'Commands', 'Memory', 'Research', 'Deep scan', 'Pentest', 'Schedule', 'Cache', 'Command palette', 'Help and keys']);
  items[3].click(); await L.settle();
  assert.equal(L.$('#navMenu'), null, 'an item closes the menu');
  assert.equal(L.SL.views.current.name, 'tools'); assert.equal(L.$('#app').dataset.pv, 'page');
  L.$('#menuBtn').click(); await L.settle(); L.doc.querySelectorAll('#navMenu [data-go]')[1].click(); await L.settle();
  assert.equal(L.SL.views.current.name, 'settings'); assert.equal(L.SL.ui.setPage, 'defaults', 'the second item opens the settings of every session');
  L.$('#menuBtn').click(); await L.settle(); L.press('esc'); await L.settle();
  assert.equal(L.$('#navMenu'), null, 'Esc closes it');
  assert.equal(L.SL.ui.nav.go('changes'), true); await L.settle(); assert.equal(L.SL.ui.panel.tab, 'changes');
  assert.equal(L.SL.ui.nav.go('chat'), true); await L.settle(); assert.equal(L.$('#app').dataset.pv, 'chat');
});

test('the harness\'s own notices wait in a collapsed line above the conversation', async () => {
  const L = await boot(); await L.step(2); await L.settle();
  /* start-up lines with nothing to fix take no room: the line appears with the first warning */
  await L.event('sys', { glyph: '◇', text: 'ready: heimdallm/m · default · session 1' });
  await L.step(2); await L.settle();
  assert.equal(L.$('#noticeBar').hidden, true, 'no warning, no Notices line');
  await L.event('sys', { glyph: '⚠', text: 'skills: ~/.claude/skills/x/SKILL.md: [startup-hook] the name differs from the directory name "x"; the name is used' });
  await L.event('sys', { glyph: '◇', text: 'ready: heimdallm/m · default · session 1' });
  await L.step(2); await L.settle();
  assert.doesNotMatch(L.$('#talk').textContent, /name differs|ready: heimdallm/, 'not in the conversation');
  const bar = L.$('#noticeBar'); assert.equal(bar.hidden, false); assert.match(bar.textContent, /Notices.*1 warning/);
  assert.equal(L.$('#noticeList'), null, 'collapsed');
  L.$('#noticeBar [data-ntog]').click(); await L.settle();
  assert.match(L.$('#noticeList').textContent, /the name differs from the directory name/);
  /* a session started again (a resume, a rewind) says its start-up lines again: each is listed and counted once */
  await L.event('sys', { glyph: '⚠', text: 'skills: ~/.claude/skills/x/SKILL.md: [startup-hook] the name differs from the directory name "x"; the name is used' });
  await L.step(2); await L.settle();
  assert.match(bar.textContent, /Notices.*1 warning/);
  assert.equal(L.$('#noticeList').textContent.match(/name differs/g).length, 1);
});

test('a rebuilt view whose start-up lines are as many as before but hold a warning shows the Notices line', async () => {
  const L = await boot(); await L.step(2); await L.settle();
  await L.event('sys', { glyph: '◇', text: 'ready: heimdallm/m · default · session 1' });
  await L.step(2); await L.settle();
  assert.equal(L.$('#noticeBar').hidden, true);
  /* the view is rebuilt from a log whose one start-up line is now a warning (as a seek over a channel folded at its cap can give) */
  const S = L.SL.sessions.active, ev = S.log.find(e => e.k === 'sys' && /^ready: /.test(e.text || ''));
  assert.ok(ev, 'the start-up line is in the log');
  Object.assign(ev, { glyph: '⚠', text: 'skills: ~/.claude/skills/x/SKILL.md: [startup-hook] the name differs from the directory name "x"; the name is used' });
  S.rebuild(S.wt); S.touch(); await L.step(1); L.advance(200); await L.settle();
  assert.equal(L.$('#noticeBar').hidden, false, 'the warning shows although the list is as long as before');
  assert.match(L.$('#noticeBar').textContent, /1 warning/);
});

test('the GitHub switches explain themselves, and are off with the reason while the Delivery plugin is off', async () => {
  const on = await page(true);
  assert.equal(on.$('#autoFixCI').disabled, false); assert.match(on.$('#autoFixLab').getAttribute('title'), /pull request/);
  assert.match(on.$('#deliveryWhy').textContent, /messages you send/);
  const L = await page(false);
  assert.equal(L.$('#autoFixCI').disabled, true); assert.equal(L.$('#autoMergePR').disabled, true);
  assert.match(L.$('#deliveryWhy').textContent, /Delivery plugin/); assert.match(L.$('#autoMergeLab').getAttribute('title'), /^Off: the Delivery plugin is turned off/);
  L.$('#autoFixCI').checked = true; L.$('#autoFixCI').dispatchEvent(new FakeEvent('change', { bubbles: true }));
  await L.type('ship it'); L.press('enter'); await L.settle();
  const sent = L.posts.filter(p => p.path.endsWith('/messages')).at(-1);
  assert.equal(sent.body.autoFix, false, 'a switch that is off sends off: the session\'s delivery stays off');
});

test('the GitHub switches are off with the reason when the server has no gh command', async () => {
  const L = await page(true, { unavailable: 'needs the gh command, which is not installed here' });
  assert.equal(L.$('#autoFixCI').disabled, true); assert.equal(L.$('#autoMergePR').disabled, true);
  assert.match(L.$('#deliveryWhy').textContent, /gh auth login/); assert.match(L.$('#autoFixLab').getAttribute('title'), /^Off: GitHub delivery needs the gh command/);
});

test('the GitHub switches are off with the reason while the session does not publish to GitHub (--git local or fork)', async () => {
  const L = await page(true), S = L.SL.sessions.active;
  S.meta.git = 'local'; L.SL.bus.emit('plugins-changed'); await L.step(0.5); await L.settle();
  assert.equal(L.$('#autoFixCI').disabled, true); assert.equal(L.$('#autoMergePR').disabled, true);
  assert.match(L.$('#deliveryWhy').textContent, /Needs full GitHub access/);
  assert.match(L.$('#autoFixLab').getAttribute('title'), /^Off: GitHub access is Off; these need Full/);
  L.$('#deliveryWhy [data-dlv="git"]').click();
  const pub = L.$('.pg-card[data-card="settings.permissions.git"]'); let shown = false; pub.scrollIntoView = () => { shown = true; };
  L.advance(10); await L.settle();
  assert.ok(shown, 'the link opens Permissions & trust at its Publishing card');
  L.SL.views.show('chat'); await L.settle();
  S.meta.git = 'github'; L.SL.bus.emit('plugins-changed'); await L.step(0.5); await L.settle();
  assert.equal(L.$('#autoFixCI').disabled, false, 'GitHub publishing turns them on');
});
