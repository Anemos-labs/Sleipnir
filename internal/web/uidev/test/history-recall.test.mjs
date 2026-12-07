// history-recall.test.mjs: the composer's Up/Down recall. Up from the first visual line takes the last line back, and what is
// being written is kept, not lost: Down brings it back. Up mid-line (past the first line) does not recall.
import test from 'node:test';
import assert from 'node:assert/strict';
import { boot } from './pagedom.mjs';

test('Up recalls the last line and Down keeps what was being written', async () => {
  const L = await boot(); await L.step(3); await L.settle();
  const i = L.$('#input');
  await L.type('half-written draft');
  assert.equal(i.value, 'half-written draft');
  // the caret is at the end of one (unwrapped) line: Up recalls, keeping the draft
  L.press('up'); await L.settle();
  assert.equal(i.value, 'a later line', 'Up recalls the newest history line');
  // Down once leaves recall; the words being written come back
  L.press('down'); await L.settle();
  assert.equal(i.value, 'half-written draft', 'Down brings the kept draft back');
  // and further up reaches the older line
  L.press('up'); L.press('up'); await L.settle();
  assert.equal(i.value, 'earlier line', 'two Ups reach the older line');
  L.press('down'); L.press('down'); await L.settle();
  assert.equal(i.value, 'half-written draft', 'and back to the draft');
});

test('Up from the first line of a multi-line message recalls; from a later line it does not', async () => {
  const L = await boot(); await L.step(3); await L.settle();
  const i = L.$('#input');
  await L.type('first line\nsecond line');
  // caret on the second line (past the first): Up does not recall
  i.setSelectionRange(i.value.length, i.value.length);
  L.press('up'); await L.settle();
  assert.equal(i.value, 'first line\nsecond line', 'Up from a later line does not recall');
  // caret on the first line (before the break): Up recalls
  i.setSelectionRange(0, 0);
  L.press('up'); await L.settle();
  assert.equal(i.value, 'a later line', 'Up from the first line recalls');
  L.press('down'); await L.settle();
  assert.equal(i.value, 'first line\nsecond line', 'and Down brings the draft back');
});