// paste-history.test.mjs: text pasted into the composer is a chip there only; the agent and the conversation get the text itself,
// and a long message of the person's folds in the conversation (its first lines, with Show all) instead of filling it.
import test from 'node:test';
import assert from 'node:assert/strict';
import { boot, FakeEvent } from './pagedom.mjs';

const LOG = Array.from({ length: 20 }, (_, i) => 'line ' + (i + 1)).join('\n');

test('a paste is a chip in the composer, the text itself in what is sent and shown', async () => {
  const L = await boot(); await L.step(1);
  const inp = L.focus('#input');
  await L.type('look at this: ');
  const ev = new FakeEvent('paste', { bubbles: true, cancelable: true }); ev.clipboardData = { getData: () => LOG };
  inp.dispatchEvent(ev); await L.settle();
  assert.match(inp.value, /\[pasted text #1 \+20 lines\]/, 'the composer shows a chip');
  L.press('enter'); await L.settle();
  const sent = L.posts.filter(p => p.path.endsWith('/messages')).at(-1).body;
  assert.equal(sent.text, 'look at this: ' + LOG);
  assert.equal(sent.display, undefined, 'the conversation keeps the text itself, not the chip');
  await L.event('say', { who: 'you', text: 'look at this: ' + LOG }); await L.step(1); await L.settle();
  const row = [...L.doc.querySelectorAll('#talk .msg.you')].at(-1);
  assert.match(row.textContent, /line 20/);
  assert.ok(row.querySelector('.ub.clamp'), 'a long message folds');
  const b = row.querySelector('[data-ufold]'); assert.match(b.textContent, /Show all 20 lines/);
  b.click(); await L.settle();
  assert.ok(row.querySelector('.ub.open')); assert.equal(b.textContent, 'Show less');
  assert.deepEqual(L.errors, []);
});
