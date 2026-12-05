// slash-args.test.mjs: a slash command typed on the page with an argument it does not take is refused in words, as the terminal refuses
// it, instead of opening a settings page or reading the word as "on".
import test from 'node:test';
import assert from 'node:assert/strict';
import { boot } from './pagedom.mjs';

async function page() {
  const L = await boot(), SL = L.SL, said = [], pages = [];
  SL.ui.toast = (t, k) => said.push([t, k]);
  SL.ui.settingsPage = p => pages.push(p);
  return { SL, said, pages };
}

test('/effort sends any word to the server, which refuses a level it does not know', async () => {
  const { SL, said, pages } = await page();
  const asked = [];
  SL.act.setEffort = lv => { asked.push(lv); return { ok: false, why: 'the level is default, none, minimal, low, medium, high, xhigh or max' }; };
  SL.palette.runLine('/effort bogus');
  assert.deepEqual(asked, ['bogus']);
  assert.deepEqual(pages, [], 'a wrong level opened a page instead of being refused');
  assert.match(said.map(s => s[0]).join('\n'), /the level is default/);
  SL.palette.runLine('/effort');
  assert.deepEqual(pages, ['models'], '/effort alone shows the levels');
});

test('/verbose and /anim take on or off, and nothing else', async () => {
  const { SL, said } = await page();
  const S = SL.sessions.active, was = S.ui.verbose;
  SL.palette.runLine('/verbose maybe');
  assert.equal(S.ui.verbose, was, '/verbose maybe changed the setting');
  assert.match(said.at(-1)[0], /usage: \/verbose \[on\|off\]/);
  let motion = null;
  SL.act.setMotion = v => { motion = v; };
  SL.palette.runLine('/anim maybe');
  assert.equal(motion, null, '/anim maybe changed the motion');
  assert.match(said.at(-1)[0], /usage: \/anim \[on\|off\]/);
  SL.palette.runLine('/anim off');
  assert.equal(motion, 'reduce');
});

test('/roles with words that set no role says how to set one', async () => {
  const { SL, said, pages } = await page();
  SL.palette.runLine('/roles judge');
  assert.deepEqual(pages, []);
  assert.match(said.at(-1)[0], /usage: \/roles role=provider\/model/);
});

test('/mode with a word that is no mode names the modes, as the terminal does', async () => {
  const { SL, said } = await page();
  SL.palette.runLine('/mode bogus');
  assert.equal(said.at(-1)[0], 'unknown mode bogus; use default, accept-edits, plan, bypass or yolo');
});

test('/resume with an id no recorded session has names the id', async () => {
  const { SL, said } = await page();
  SL.palette.runLine('/resume nosuchid');
  assert.equal(said.at(-1)[0], 'no session "nosuchid" among the recorded sessions: /sessions lists them');
});

test('a slash command the server does not know is said once, not once by the request and again by the line', async () => {
  const L = await boot({ route: (m, p) => m === 'POST' && p === '/api/sessions/a/command' ? { _status: 404, error: 'unknown command /nosuch: / lists them', code: 'unknown_command' } : undefined });
  const said = []; L.SL.ui.toast = (t, k) => said.push(t);
  L.SL.palette.runLine('/nosuch'); await L.settle(); await L.step(0.1);
  assert.deepEqual(said, ['unknown command /nosuch: / lists them']);
});
