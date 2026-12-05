// pagedom-print.test.mjs: a node of the fake page prints as its own small fields. node:assert prints the values a failing assertion
// compares with their enumerable properties, up to 1000 levels deep and past custom printers; when a node's parent, document and
// children were enumerable, one failing assert.equal of two elements printed the whole page from every node and grew to tens of GB.
import test from 'node:test';
import assert from 'node:assert/strict';
import { inspect } from 'node:util';
import { boot } from './pagedom.mjs';

test('a node of the page prints small, and a failing assertion on two of them fails at once', async () => {
  const L = await boot(); await L.step(1);
  const opts = { customInspect: false, depth: 1000, compact: false, sorted: true, getters: true, showProxy: false, maxArrayLength: Infinity, breakLength: Infinity };
  for (const n of [L.$('#talk'), L.$('#composer'), L.doc, L.doc.body]) {
    const s = inspect(n, opts);
    assert.ok(s.length < 2000, 'a node printed with the page around it: ' + s.length + ' characters');
  }
  let err = null;
  try { assert.equal(L.$('#talk'), L.$('#composer')); } catch (e) { err = e; }
  assert.ok(err, 'two different elements are not equal');
  assert.ok(err.message.length < 4000, 'the message of the failed assertion is ' + err.message.length + ' characters');
});
