// outage.test.mjs: the line over the message box that says the model's provider does not answer, on the shipped page booted on the fake
// DOM of pagedom.mjs: what the provider does, since when, the next try and the ways out; it goes when the provider answers.
import test from 'node:test';
import assert from 'node:assert/strict';
import { boot } from './pagedom.mjs';

const txt = el => (el ? el.textContent : '').replace(/\s+/g, ' ').trim();

test('the outage is said over the message box until the provider answers; a switch of the model is asked for at once', async () => {
  const L = await boot({ route: (method, p) => (method === 'POST' && /\/model$/.test(p) ? { ok: true } : undefined) });
  const t = L.SL.sessions.active.vt;
  await L.event('state', { id: 'main', s: 'think', doing: 'waits', down: { why: 'fails with HTTP 503 <b>', since: t - 70, next: t + 20, n: 4 } }); await L.step(0.2);
  const line = txt(L.$('#chHead'));
  assert.match(line, /The model’s provider fails with HTTP 503 <b>/);
  assert.match(line, /for 1 min 1\d s · next try in \d+ s/);
  L.$('[data-ch="model"]').click(); await L.settle();
  L.$('[data-swm]').value = 'mock/other'; L.$('[data-swgo]').click(); await L.settle();
  assert.deepEqual(L.posts.filter(p => /\/model$/.test(p.path)).map(p => p.body), [{ ref: 'mock/other', now: true }]);
  await L.event('state', { id: 'main', s: 'think', doing: 'thinking' }); await L.step(0.2);
  assert.doesNotMatch(txt(L.$('#chHead')), /provider/);
});
