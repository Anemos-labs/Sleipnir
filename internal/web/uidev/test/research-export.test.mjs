// research-export.test.mjs: the Research view (98d-ui-research.js) redraws its runs on every poll; the folder typed into an open
// export form, and the focus in it, survive the redraw.
import test from 'node:test';
import assert from 'node:assert/strict';
import { boot, FakeEvent } from './pagedom.mjs';

test('the export folder typed while a run goes on is kept across the polls', async () => {
  let n = 0;
  const L = await boot({ route: (method, p) => {
    if (method === 'GET' && p === '/api/sessions/a/research') { n++; return { on: true, depths: [], runs: [{ slug: 'sync', question: 'q', depth: 'quick', phase: 'research', sources: n }] }; }
    return undefined;
  } });
  L.SL.views.show('research'); await L.settle(); L.advance(300); await L.settle();
  L.$('[data-rs-export]').click(); await L.settle();
  const i = L.focus('#rsx-sync'); i.value = 'docs/sync-wiki'; i.dispatchEvent(new FakeEvent('input', { bubbles: true }));
  const before = n;
  L.advance(5100); await L.settle(); L.advance(10); await L.settle();
  assert.ok(n > before, 'the view polled');
  const now = L.$('#rsx-sync');
  assert.notEqual(now, i, 'the list was drawn again');
  assert.equal(now.value, 'docs/sync-wiki', 'the folder typed is still there');
  assert.equal(L.doc.activeElement, now, 'and the focus is in it');
  assert.equal(now.closest('[data-rs-expf]').hidden, false, 'the form stays open');
});

test('a run whose slug names an Object property ("constructor") keeps its untouched export folder and shows no stray output', async () => {
  const L = await boot({ route: (method, p) => {
    if (method === 'GET' && p === '/api/sessions/a/research') return { on: true, depths: [], runs: [{ slug: 'constructor', question: 'Constructor?', depth: 'quick', phase: 'research', sources: 1 }] };
    return undefined;
  } });
  L.SL.views.show('research'); await L.settle(); L.advance(300); await L.settle();
  const i = L.$('#rsx-constructor'), first = i.value;
  assert.ok(first && !/function/.test(first), 'the default folder is drawn');
  L.advance(5100); await L.settle(); L.advance(10); await L.settle();
  const now = L.$('#rsx-constructor');
  assert.equal(now.value, first, 'the redraw restores no inherited value into the field');
  assert.equal(now.closest('[data-rs-expf]').hidden, true, 'the export form stays closed');
  const out = now.closest('[data-slug]').querySelector('.rs-out');
  assert.ok(!out || out.hidden !== false, 'no output block is opened from an inherited value');
});
