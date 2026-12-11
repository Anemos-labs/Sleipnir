// model-picker.test.mjs: a model is named by its own name (00-util.js shortName), without a gateway's family, and the model under the
// message box is a menu that changes the session's model on the spot (80-ui-shell.js footModel), as /model does.
import test from 'node:test';
import assert from 'node:assert/strict';
import { boot, FakeEvent } from './pagedom.mjs';

const MODELS = [
  { ref: 'heimdallm/qwen/qwen3.8-flash', provider: 'heimdallm', ctx: 1, in: 1, out: 2 },
  { ref: 'heimdallm/deepseek/deepseek-v4.1-flash', provider: 'heimdallm', ctx: 1, in: 1, out: 2 },
  { ref: 'heimdallm/a/same', provider: 'heimdallm', ctx: 1, in: 1, out: 2 },
  { ref: 'heimdallm/b/same', provider: 'heimdallm', ctx: 1, in: 1, out: 2 },
  { ref: 'openai/gpt-6', provider: 'openai', ctx: 1, in: 1, out: 2 },
];

async function page(extra) {
  const L = await boot(Object.assign({ route(method, p) { if (method === 'GET' && p === '/api/models') return { models: MODELS, favs: [], roles: [], roleOrder: [], roleModels: {} }; return undefined; } }, extra));
  L.SL.sessions.active.meta.model = 'heimdallm/qwen/qwen3.8-flash'; L.SL.loop.dirty = true;
  await L.step(2); await L.settle(); return L;
}

test('a model is named by its own name; a family stays only to tell two of the same name apart', async () => {
  const L = await page(), U = L.SL.u, refs = MODELS.map(m => m.ref);
  assert.equal(U.shortName('heimdallm/qwen/qwen3.8-flash', refs), 'qwen3.8-flash');
  assert.equal(U.shortName('openai/gpt-6', refs), 'gpt-6');
  assert.equal(U.shortName('heimdallm/a/same', refs), 'a/same', 'two of the same name keep what tells them apart');
  assert.equal(U.shortName('heimdallm/b/same'), 'b/same', 'without peers, the catalogue\'s models of the provider are its peers');
  assert.equal(U.shortName('heimdallm/qwen/qwen3.8-flash'), 'qwen3.8-flash');
  const html = U.modelOptions(refs, 'heimdallm/qwen/qwen3.8-flash');
  assert.match(html, />qwen3\.8-flash</); assert.match(html, />deepseek-v4\.1-flash</); assert.doesNotMatch(html, />qwen\/qwen3\.8-flash</);
  assert.match(html, /title="heimdallm\/qwen\/qwen3\.8-flash"/, 'the title keeps the whole reference');
});

test('the model under the message box is a menu that changes the model on the spot', async () => {
  const L = await page(), sel = L.$('#footModel');
  assert.equal(sel.localName, 'select'); assert.equal(sel.hidden, false); assert.equal(sel.disabled, false);
  assert.equal(sel.value, 'heimdallm/qwen/qwen3.8-flash');
  assert.match(sel.innerHTML, /<optgroup label="[^"]*">.*>qwen3\.8-flash</, 'the catalogue, grouped by provider, by short names');
  assert.match(sel.innerHTML, />gpt-6</);
  sel.value = 'openai/gpt-6'; sel.dispatchEvent(new FakeEvent('change', { bubbles: true })); await L.settle();
  const post = L.posts.find(x => /\/model$/.test(x.path));
  assert.ok(post, 'it asks the server to change the model: ' + L.calls.join(', '));
  assert.deepEqual(post.body, { ref: 'openai/gpt-6' });
  /* a switch chosen during a turn waits behind it: choosing the session's own model again takes it back, so it is sent too */
  sel.value = 'heimdallm/qwen/qwen3.8-flash'; sel.dispatchEvent(new FakeEvent('change', { bubbles: true })); await L.settle();
  assert.deepEqual(L.posts.filter(x => /\/model$/.test(x.path)).map(x => x.body.ref), ['openai/gpt-6', 'heimdallm/qwen/qwen3.8-flash']);
});

test('a recorded session shows its model without the choice', async () => {
  const L = await page(), S = L.SL.sessions.active; S.recorded = true; L.SL.loop.dirty = true; await L.step(1); await L.settle();
  const sel = L.$('#footModel');
  assert.equal(sel.disabled, true); assert.equal(sel.value, 'heimdallm/qwen/qwen3.8-flash');
  assert.match(sel.innerHTML, /title="heimdallm\/qwen\/qwen3\.8-flash" selected>qwen3\.8-flash</, 'by the same short name');
  assert.doesNotMatch(sel.innerHTML, /gpt-6/, 'no other model to choose');
});
