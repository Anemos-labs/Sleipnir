// turn-spend.test.mjs: the line under a turn says what the session had spent when that turn ended, as the terminal's line does; a
// later turn's spend does not rewrite it when the conversation is drawn again (a reload, a session switched back to).
import test from 'node:test';
import assert from 'node:assert/strict';
import { boot } from './pagedom.mjs';

const txt = el => (el ? el.textContent : '').replace(/\s+/g, ' ').trim();

test('each turn line keeps the spend of its own end', async () => {
  const L = await boot(), S = L.SL.sessions.active;
  await L.event('say', { who: 'you', text: 'first' });
  await L.event('use', { id: 'main', rd: 0, un: 1000, out: 10, wr: 0, cost: 0.01, saved: 0 });
  await L.event('say', { who: 'main', text: 'one', stream: false });
  await L.event('final', {});
  await L.event('say', { who: 'you', text: 'second' });
  await L.event('use', { id: 'main', rd: 1000, un: 2000, out: 20, wr: 0, cost: 0.05, saved: 0 });
  await L.event('say', { who: 'main', text: 'two', stream: false });
  await L.event('final', {});
  await L.step(2);
  S.touch(); L.SL.bus.emit('render'); await L.step(1);
  const lines = [...L.doc.querySelectorAll('#talk .msg.final')].map(txt);
  assert.equal(lines.length, 2, 'two turn lines: ' + JSON.stringify(lines));
  assert.match(lines[0], /\$0\.01$/, 'the first turn ended at $0.01: ' + lines[0]);
  assert.match(lines[1], /\$0\.05$/, 'the second at $0.05: ' + lines[1]);
});

test('a log whose figures come after its turns draws each turn line from the spend its final event carries', async () => {
  const L = await boot();
  await L.event('say', { who: 'you', text: 'first' });
  await L.event('say', { who: 'main', text: 'one', stream: false });
  await L.event('final', { spent: { cost: 0.01 } });
  await L.event('say', { who: 'you', text: 'second' });
  await L.event('say', { who: 'main', text: 'two', stream: false });
  await L.event('final', { spent: { cost: 0.05 } });
  await L.event('use', { id: 'main', rd: 1000, un: 2000, out: 20, wr: 0, cost: 0.05, saved: 0 });   // the figures, after the turns
  await L.step(2);
  const lines = [...L.doc.querySelectorAll('#talk .msg.final')].map(txt);
  assert.match(lines[0], /\$0\.01$/, 'the first turn ended at $0.01: ' + lines[0]);
  assert.match(lines[1], /\$0\.05$/, 'the second at $0.05: ' + lines[1]);
});
