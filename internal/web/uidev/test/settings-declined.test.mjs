// settings-declined.test.mjs: a confirmation the person declines on a Settings page is their answer, not a refusal of the server:
// nothing is saved and no error is toasted.
import test from 'node:test';
import assert from 'node:assert/strict';
import { boot } from './pagedom.mjs';

test('declining the confirmation of a default permission mode toasts no error', async () => {
  const L = await boot({ route(method, p) {
    if (method === 'POST' && p === '/api/permissions/mode') return { _status: 428, error: 'needs your confirmation', code: 'confirm_required', detail: { scope: 'mode.default:bypass', reasons: ['every tool call runs unasked'] } };
    return undefined;
  } });
  const said = []; L.SL.ui.toast = (t, k) => said.push([t, k]);
  L.SL.api.cfg.askConfirm = async () => false;
  L.SL.ui.settingsPage('defaults'); await L.step(0.2); await L.settle();
  const b = L.$('[data-seg="defmode"][data-v="bypass"]'); assert.ok(b, 'the mode switch is drawn');
  b.click(); await L.settle(); await L.step(0.1); await L.settle();
  assert.equal(L.posts.filter(p => p.path === '/api/permissions/mode').length, 1, 'only the request that was answered with a question');
  assert.deepEqual(said.filter(([t]) => /default mode|not saved/.test(t)), [], 'a declined confirmation is no error');   // (the page's own reads find no fake answer: their toasts are not this test's)
  assert.deepEqual(L.errors, []);
});
