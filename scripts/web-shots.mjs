// web-shots.mjs: the screenshots of the web interface in docs/media/web, taken from `sleipnir web --fixture` (a mock model, the
// same sessions every time). Each scenario runs its own server, one at a time; nothing reaches the network.
//
//   node scripts/web-shots.mjs [--bin bin/sleipnir] [--out docs/media/web] [--only name,name]
//
// Needs Playwright (PLAYWRIGHT_NODE_MODULES names its node_modules when it is not installed here) and, for the browser scenario, a
// Chrome or Chromium that `sleipnir web` can drive. The fixture runs in a scratch state directory of its own.
import { spawn } from 'node:child_process';
import { createRequire } from 'node:module';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';

const args = process.argv.slice(2);
const opt = (name, dflt) => { const i = args.indexOf('--' + name); return i >= 0 ? args[i + 1] : dflt; };
const bin = path.resolve(opt('bin', 'bin/sleipnir'));
const out = path.resolve(opt('out', 'docs/media/web'));
const only = (opt('only', '') || '').split(',').filter(Boolean);
const require = createRequire(path.join(process.env.PLAYWRIGHT_NODE_MODULES || process.cwd(), 'x.js'));
const { chromium } = require('playwright');

/** Start `sleipnir web --fixture name` on a free port in a scratch state directory; resolves to {url, stop}. */
function serve(name) {
  const home = fs.mkdtempSync(path.join(os.tmpdir(), 'sleipnir-shots-'));
  const port = 7300 + Math.floor(Math.random() * 400);
  const env = { ...process.env, HOME: home, SLEIPNIR_HOME: path.join(home, 'state'), BROWSER: 'true' };
  const p = spawn(bin, ['web', '--fixture', name, '--addr', '127.0.0.1:' + port], { env, stdio: ['ignore', 'pipe', 'pipe'] });
  let log = '';
  return new Promise((resolve, reject) => {
    const onData = d => {
      log += d;
      const m = /(http:\/\/127\.0\.0\.1:\d+\/\?token=\S+)/.exec(log);
      if (m) resolve({ url: m[1], stop: () => new Promise(r => { p.once('exit', () => { fs.rmSync(home, { recursive: true, force: true }); r(); }); p.kill('SIGTERM'); }) });
    };
    p.stdout.on('data', onData); p.stderr.on('data', onData);
    p.once('exit', c => reject(new Error('sleipnir web exited (' + c + '):\n' + log)));
    setTimeout(() => reject(new Error('sleipnir web did not start:\n' + log)), 60000);
  });
}

/** A page of the server at a viewport, its toasts hidden (they come and go with the fixture's timing). */
async function open(browser, url, { width = 1440, height = 900, dark = false, phone = false } = {}) {
  const page = await browser.newPage({ viewport: { width, height }, colorScheme: dark ? 'dark' : 'light', isMobile: phone, hasTouch: phone });
  await page.goto(url);
  // the page's policy allows no injected style sheet; the toasts' box is hidden through the DOM
  await page.waitForSelector('#toasts', { state: 'attached' }); await page.evaluate(`document.getElementById('toasts').style.display = 'none'`);
  return page;
}
const settle = (page, ms = 1500) => page.waitForTimeout(ms);
/** The conversation at its end, as a person following it sees it (no "N new" pill over the text). */
const bottom = async page => { await page.evaluate(`(() => { const p = document.getElementById('newPill'); if (p && !p.hidden) p.click(); const t = document.getElementById('talk'); if (t) t.scrollTop = t.scrollHeight; })()`); await page.waitForTimeout(600); };
const shot = async (page, name) => { await page.screenshot({ path: path.join(out, name + '.png') }); console.log('wrote', name + '.png'); };
/** Wait until the page holds what a scenario has to show (a function: the page's policy runs no string as code). */
const until = (page, fn, ms = 90000) => page.waitForFunction(fn, null, { timeout: ms, polling: 250 });

const scenarios = {
  // shop, orders and docs: the conversation, its question, the panel, settings, New session, Plugins
  async all(browser, url) {
    let page = await open(browser, url);
    await until(page, () => !!document.querySelector('#qSlot .qopt')); await settle(page, 3000);
    await bottom(page); await shot(page, 'chat-light');
    await page.evaluate(`document.querySelector('#qSlot .qstrip').scrollIntoView({block: 'center'})`); await settle(page, 500);
    await shot(page, 'chat-question');
    await page.evaluate(`SL.ui.panel.show('agents')`); await settle(page);
    await shot(page, 'panel-agents');
    await page.evaluate(`SL.ui.panel.show('changes')`); await page.click('#panelWide'); await settle(page); await bottom(page);
    await shot(page, 'panel-changes');
    await page.click('#panelWide'); await page.evaluate(`SL.ui.panel.close && SL.ui.panel.close()`); await settle(page, 500);
    await page.evaluate(`SL.ui.settingsPage('agents')`); await settle(page);
    await shot(page, 'settings-agents');
    await page.evaluate(`SL.views.show('chat')`); await settle(page, 500);
    await page.evaluate(`SL.ui.dialogs.newSession({})`); await settle(page);
    await shot(page, 'new-session');
    await page.close();
    page = await open(browser, url, { dark: true });
    await until(page, () => !!document.querySelector('#talk .msg')); await settle(page, 2500);
    await bottom(page); await shot(page, 'chat-dark');
    await page.evaluate(`SL.views.show('plugins')`); await settle(page);
    await shot(page, 'plugins');
    await page.close();
    page = await open(browser, url, { width: 390, height: 844, phone: true });
    await until(page, () => !!document.querySelector('#talk .msg')); await settle(page, 2500);
    await bottom(page); await shot(page, 'phone-chat');
    await page.close();
    page = await open(browser, url, { width: 390, height: 844, phone: true, dark: true });
    await until(page, () => !!document.querySelector('#talk .msg')); await settle(page, 2500);
    await page.evaluate(`SL.ui.panel.show('agents')`); await settle(page);
    await shot(page, 'phone-agents');
    await page.close();
  },
  // fanout: a child's card open, with its own children's cards nested in it
  async fanout(browser, url) {
    const page = await open(browser, url, { height: 1100 });
    await until(page, () => document.querySelectorAll('#talk .acard').length >= 8 && !SL.calc.turnRunning(SL.sessions.active.wm), 180000);
    await settle(page, 1500);
    // the first child whose card says it started agents of its own: opened, and scrolled to the top of the view
    await page.evaluate(`(() => { const c = [...document.querySelectorAll('#talk .acard')].find(x => /3 agents/.test(x.textContent)); if (!c) return 'none of ' + document.querySelectorAll('#talk .acard').length; const h = c.querySelector(':scope > .ac-h') || c.querySelector('.ac-h') || c; h.click(); return c.getAttribute('data-agent'); })()`);
    await settle(page, 1200);
    await page.evaluate(`(() => { const c = [...document.querySelectorAll('#talk .acard')].find(x => /3 agents/.test(x.textContent)); if (c) c.scrollIntoView({block: 'start'}); })()`);
    await settle(page, 800);
    await shot(page, 'agents-nested');
    await page.close();
  },
  // browser: the Browser tab widened, with a box drawn around the button and the note for the agent
  async browser(browser, url) {
    const page = await open(browser, url);
    await until(page, () => !SL.calc.turnRunning(SL.sessions.active.wm) && document.querySelectorAll('#talk .msg').length > 4, 180000);
    await page.evaluate(`SL.ui.panel.show('browser')`); await page.click('#panelWide');
    await until(page, () => { const i = document.querySelector('.brw-img'); return !!i && i.naturalWidth > 0; }, 60000); await settle(page);
    const box = await page.evaluate(`(() => { const r = document.querySelector('.brw-img').getBoundingClientRect(); return { x: r.x, y: r.y, w: r.width, h: r.height }; })()`);
    // the Pay now button sits at the right of the summary row, about 72-81% across and 47-52% down the page at desktop size
    const x0 = box.x + box.w * 0.712, y0 = box.y + box.h * 0.455, x1 = box.x + box.w * 0.822, y1 = box.y + box.h * 0.535;
    await page.mouse.move(x0, y0); await page.mouse.down(); await page.mouse.move(x1, y1, { steps: 8 }); await page.mouse.up();
    await settle(page, 500);
    await page.fill('#brwNote', 'On a phone this button covers the total. Keep it below the total at every width.');
    await settle(page, 500);
    await shot(page, 'panel-browser');
    await page.close();
  },
};

fs.mkdirSync(out, { recursive: true });
const browser = await chromium.launch();
try {
  for (const [name, run] of Object.entries(scenarios)) {
    if (only.length && !only.includes(name)) continue;
    const srv = await serve(name);
    try { await run(browser, srv.url); } finally { await srv.stop(); }
  }
} finally {
  await browser.close();
}
