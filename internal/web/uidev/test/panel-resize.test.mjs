// panel-resize.test.mjs: the side panel's left edge resizes it. A drag sets its width (kept for this browser), the arrow keys move it
// 24 px a press, a double-click gives the default width back, and no width leaves the conversation less than its least.
import test from 'node:test';
import assert from 'node:assert/strict';
import { boot, FakeEvent } from './pagedom.mjs';

test('the panel is resized by dragging its edge, by the keys, and reset by a double-click', async () => {
  const L = await boot(); await L.step(1);
  L.SL.ui.panel.show('changes'); await L.settle();
  const app = L.$('#app'), grip = L.$('#panelGrip');
  assert.ok(grip, 'the panel has a grip on its edge');
  const right = app.getBoundingClientRect().right;
  grip.dispatchEvent(new FakeEvent('pointerdown', { bubbles: true, button: 0, clientX: right - 420, pointerId: 1 }));
  L.doc.dispatchEvent(new FakeEvent('pointermove', { bubbles: true, clientX: right - 640, pointerId: 1 }));
  L.doc.dispatchEvent(new FakeEvent('pointerup', { bubbles: true, clientX: right - 640, pointerId: 1 }));
  await L.settle();
  const w = () => app.style.getPropertyValue('--panelw');
  assert.equal(w(), '640px', 'the width follows the pointer');
  assert.equal(JSON.parse(L.store.get('sleipnir.web.shell')).w, 640, 'kept for this browser');
  grip.dispatchEvent(new FakeEvent('keydown', { bubbles: true, key: 'ArrowLeft' })); await L.settle();
  assert.equal(w(), '664px', 'ArrowLeft widens it by 24 px');
  grip.dispatchEvent(new FakeEvent('pointerdown', { bubbles: true, button: 0, clientX: 0, pointerId: 1 }));
  L.doc.dispatchEvent(new FakeEvent('pointermove', { bubbles: true, clientX: -5000, pointerId: 1 }));
  L.doc.dispatchEvent(new FakeEvent('pointerup', { bubbles: true, pointerId: 1 })); await L.settle();
  assert.ok(parseInt(w(), 10) <= 1280 - 440, 'the conversation keeps its least: ' + w());
  grip.dispatchEvent(new FakeEvent('dblclick', { bubbles: true })); await L.settle();
  assert.equal(w(), '', 'a double-click gives the default width back');
  assert.deepEqual(L.errors, []);
});
