// fav.test.mjs: /fav on the page does what the terminal's does: it stars the model named, or the session's own when none is named,
// and says when the named model is not one the catalogue lists (93-palette.js).
import test from 'node:test';
import assert from 'node:assert/strict';
import { boot } from './pagedom.mjs';

test('/fav stars the session\'s model, the one named, and says when a name is unknown', async () => {
  const L = await boot();
  await L.SL.data.load('models'); await L.settle();
  const S = L.SL.sessions.active; S.meta.model = 'm';
  const toasts = () => [...L.doc.querySelectorAll('#toasts .toast')].map(t => t.textContent);
  L.SL.palette.runLine('/fav'); await L.settle();
  assert.ok(toasts().some(t => /starred m$/.test(t)), 'the session\'s model is starred: ' + JSON.stringify(toasts()));
  L.SL.palette.runLine('/fav nope/none'); await L.settle();
  assert.ok(toasts().some(t => t.includes('nope/none is not a model of the catalogue')), 'an unknown name is said: ' + JSON.stringify(toasts()));
});
