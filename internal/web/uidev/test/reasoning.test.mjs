// reasoning.test.mjs: a model's reasoning (a stream with think set) is one faint folded line in the conversation: Thinking… with a
// growing word count while it streams, Thought once it ends, and the reasoning itself only when the person opens it.
import test from 'node:test';
import assert from 'node:assert/strict';
import { boot } from './pagedom.mjs';

test('reasoning is folded, counts while it streams, and opens on demand', async () => {
  const L = await boot(); await L.step(1);
  await L.event('stream', { id: 'main', text: 'Let me look', think: true, mid: 'm900' }); await L.step(1); await L.settle();
  const row = [...L.doc.querySelectorAll('#talk .msg.think')].at(-1);
  assert.ok(row, 'a reasoning row');
  assert.equal(row.open, false, 'folded by default');
  assert.match(row.textContent, /Thinking…\s*3 words/);
  await L.event('more', { mid: 'm900', text: ' at the parser before I change it' }); await L.step(1); await L.settle();
  assert.match(row.querySelector('.tk-n').textContent, /^10 words$/, 'the count grows while it streams');
  await L.event('more', { mid: 'm900', end: true }); await L.step(1); await L.settle();
  assert.equal(row.querySelector('.tk-l').textContent, 'Thought');
  assert.equal(row.querySelector('.tk-b').textContent, 'Let me look at the parser before I change it', 'the reasoning is there for the person who opens it');
  assert.equal(L.SL.sessions.active.m.streams.main, undefined, 'reasoning is not taken for a child\'s prose');
  assert.deepEqual(L.errors, []);
});

test('reasoning that grew while its row was closed shows when the row opens', async () => {
  const L = await boot(); await L.step(1);
  await L.event('stream', { id: 'main', text: 'First thought', think: true, mid: 'm901' }); await L.step(1); await L.settle();
  const row = [...L.doc.querySelectorAll('#talk .msg.think')].at(-1);
  await L.event('more', { mid: 'm901', text: ' and a second one' }); await L.step(1); await L.settle();
  row.open = true; await L.step(1); await L.settle();
  assert.equal(row.querySelector('.tk-b').textContent, 'First thought and a second one', 'opened with no new delta, it shows all of it');
  assert.deepEqual(L.errors, []);
});
