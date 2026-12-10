// stream-markdown.test.mjs: an agent's message is drawn as Markdown while it streams (its list and its code already in shape, the
// caret at the end of the last block), so nothing jumps when it ends; the finished message is the same Markdown without the caret.
import test from 'node:test';
import assert from 'node:assert/strict';
import { boot } from './pagedom.mjs';

const TEXT = '## Plan\n\n- read the parser\n- fix the tokenizer\n\n```go\nfunc main() {}\n```\n\nThen run the tests and report what changed in the tokenizer.';

test('a streaming message is Markdown before it ends', async () => {
  const L = await boot(); await L.step(1);
  /* the message is still arriving: its first part (into the list), then the rest */
  await L.event('say', { who: 'main', text: TEXT.slice(0, 44), stream: true, rate: 60, mid: 'm700' }); await L.settle();
  await L.step(1.5); await L.settle();
  const mt = [...L.doc.querySelectorAll('#talk .msg.say .mt')].at(-1);
  assert.ok(mt.querySelector('h2'), 'the heading is drawn while it types: ' + mt.innerHTML.slice(0, 200));
  assert.ok(mt.querySelector('li') && mt.querySelector('.caret'), 'the list is in shape and the caret types on');
  assert.ok(mt.querySelector('.caret').parentNode !== mt, 'the caret sits in the last block, not on a line of its own');
  await L.event('more', { mid: 'm700', text: TEXT.slice(44), end: true }); await L.settle();
  await L.step(10); await L.settle();
  assert.ok(mt.querySelector('pre.pv-code, .pv-code') && !mt.querySelector('.caret'), 'finished: the whole Markdown, no caret');
  assert.deepEqual(L.errors, []);
});

// Typing never falls far behind what has arrived: a long answer that comes whole (or faster than the typing rate) is shown within
// half a second, not typed on for half a minute while the agent works on its next step.
test('a long message is not typed on long after it arrived', async () => {
  const L = await boot(); await L.step(1);
  const long = 'A sentence that the agent wrote in its long answer. '.repeat(120);   /* about 6,200 characters: 26 s at 240 a second */
  await L.event('say', { who: 'main', text: long, stream: true, rate: 240 }); await L.settle();
  await L.step(0.1); await L.settle();
  const mt = [...L.doc.querySelectorAll('#talk .msg.say .mt')].at(-1);
  assert.ok(mt.textContent.length > long.length - 240, 'at once, all but the last half second of typing shows: ' + mt.textContent.length);
  await L.step(1); await L.settle();
  assert.ok(!mt.querySelector('.caret') && mt.textContent.trim() === long.trim(), 'within a second, all of it, finished: ' + JSON.stringify(mt.textContent.slice(-80)) + ' caret=' + !!mt.querySelector('.caret'));
  assert.deepEqual(L.errors, []);
});

// A piece that arrives after the typing caught up is typed on from where it was: what was shown never goes back.
test('a new piece never takes back text already shown', async () => {
  const L = await boot(); await L.step(1);
  const first = 'word '.repeat(200);   /* 1,000 characters at 240 a second */
  await L.event('say', { who: 'main', text: first, stream: true, rate: 240, mid: 'm701' }); await L.settle();
  await L.step(0.6); await L.settle();
  const mt = [...L.doc.querySelectorAll('#talk .msg.say .mt')].at(-1), shown = () => mt.textContent.replace('▍', '').length;
  const before = shown();
  assert.ok(before >= first.trim().length, 'caught up half a second after it arrived: ' + before);
  await L.event('more', { mid: 'm701', text: 'x ' }); await L.settle();
  await L.step(0.15); await L.settle();   /* past the next Markdown repaint (every 120 ms) */
  assert.ok(shown() >= before, 'a new piece leaves what was shown: ' + shown() + ' < ' + before);
  assert.deepEqual(L.errors, []);
});
