// command-card.test.mjs: a slash line the server runs leaves a card in the conversation titled by the line as typed
// (/research status x, not /research), cut to one line (93-palette.js serverLine).
import test from 'node:test';
import assert from 'node:assert/strict';
import { boot } from './pagedom.mjs';

test('a command card is titled by the whole line, a long one cut', async () => {
  const L = await boot({ route: (m, p) => (m === 'POST' && /\/command$/.test(p) ? { output: 'research r1: gathering' } : undefined) });
  L.SL.palette.runLine('/research status r1'); await L.settle(); await L.step(1);
  const titles = () => [...L.doc.querySelectorAll('#talk .msg')].map(e => e.textContent);
  assert.ok(titles().some(t => t.includes('/research status r1')), 'the card names the whole line: ' + JSON.stringify(titles().slice(-3)));
  L.SL.palette.runLine('/research status ' + 'x'.repeat(120)); await L.settle(); await L.step(1);
  assert.ok(titles().some(t => t.includes('/research status xxx') && t.includes('…')), 'a long line is cut: ' + JSON.stringify(titles().slice(-2)));
});
