// copy-buttons.test.mjs: a code block an agent wrote has a Copy button that copies the block's text, and an agent's message has one
// that copies the message as it was written (its Markdown); each says for a moment that it copied.
import test from 'node:test';
import assert from 'node:assert/strict';
import { boot } from './pagedom.mjs';

const SCRIPT = 'Here is the script:\n\n```bash\n#!/bin/sh\nset -eu\necho "hello <world>"\n```\n\nRun it with sh.';

test('a code block copies its code, a message copies its Markdown', async () => {
  const got = [];
  const L = await boot({ globals: { navigator: { clipboard: { writeText: t => { got.push(t); return Promise.resolve(); } }, webdriver: true } } }); await L.step(1);
  await L.event('say', { who: 'main', text: SCRIPT, stream: false }); await L.step(2); await L.settle();
  const b = L.$('#talk .pv-copy'); assert.ok(b, 'the code block has a Copy button');
  b.click(); await L.settle();
  assert.equal(got.at(-1), '#!/bin/sh\nset -eu\necho "hello <world>"', 'the code as it reads, without the fence');
  assert.equal(b.textContent, 'Copied');
  const m = [...L.doc.querySelectorAll('#talk [data-copymsg]')].at(-1); assert.ok(m, 'the message has a Copy button');
  m.click(); await L.settle();
  assert.equal(got.at(-1), SCRIPT, 'the message as it was written');
  L.advance(2000); await L.settle();
  assert.equal(b.textContent, 'Copy', 'the button says Copy again');
  // a streamed message gets its button, and its code block's, once it has finished typing
  await L.event('say', { who: 'main', text: 'Done:\n\n```\nmake test\n```', stream: true, rate: 1000 }); await L.step(5); await L.settle();
  const last = [...L.doc.querySelectorAll('#talk .msg.say')].at(-1);
  assert.ok(last.querySelector('[data-copymsg]') && last.querySelector('.pv-copy'), 'the streamed message has both buttons once typed');
  assert.deepEqual(L.errors, []);
});
