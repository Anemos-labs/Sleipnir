// stream-markdown.test.mjs: an agent's message is drawn as Markdown while it streams (its list and its code already in shape, the
// caret at the end of the last block), so nothing jumps when it ends; the finished message is the same Markdown without the caret.
import test from 'node:test';
import assert from 'node:assert/strict';
import { boot } from './pagedom.mjs';

const TEXT = '## Plan\n\n- read the parser\n- fix the tokenizer\n\n```go\nfunc main() {}\n```\n\nThen run the tests and report what changed in the tokenizer.';

test('a streaming message is Markdown before it ends', async () => {
  const L = await boot(); await L.step(1);
  await L.event('say', { who: 'main', text: TEXT, stream: true, rate: 60 }); await L.settle();
  await L.step(1.5); await L.settle();
  const mt = [...L.doc.querySelectorAll('#talk .msg.say .mt')].at(-1);
  assert.ok(mt.querySelector('h2'), 'the heading is drawn while it types: ' + mt.innerHTML.slice(0, 200));
  assert.ok(mt.querySelector('li') && mt.querySelector('.caret'), 'the list is in shape and the caret types on');
  assert.ok(mt.querySelector('.caret').parentNode !== mt, 'the caret sits in the last block, not on a line of its own');
  await L.step(10); await L.settle();
  assert.ok(mt.querySelector('pre.pv-code, .pv-code') && !mt.querySelector('.caret'), 'finished: the whole Markdown, no caret');
  assert.deepEqual(L.errors, []);
});
