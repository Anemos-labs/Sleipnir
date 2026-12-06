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

test('the grip: a double-click leaves wide mode, a cancelled drag ends, and the sidebar opening fits a dragged width again', async () => {
  const L = await boot(); await L.step(1);
  L.SL.ui.panel.show('changes'); await L.settle();
  const app = L.$('#app'), grip = L.$('#panelGrip'), w = () => app.style.getPropertyValue('--panelw'), right = app.getBoundingClientRect().right;
  L.$('#panelWide').click(); await L.settle();
  assert.equal(app.dataset.panelWide, '1', 'wide');
  grip.dispatchEvent(new FakeEvent('dblclick', { bubbles: true })); await L.settle();
  assert.equal(app.dataset.panelWide, undefined, 'a double-click gives the default width back, from wide too');
  grip.dispatchEvent(new FakeEvent('pointerdown', { bubbles: true, button: 0, clientX: right - 420, pointerId: 2 }));
  L.doc.dispatchEvent(new FakeEvent('pointermove', { bubbles: true, clientX: right - 500, pointerId: 2 }));
  L.doc.dispatchEvent(new FakeEvent('pointercancel', { bubbles: true, pointerId: 2 })); await L.settle();
  assert.equal(L.doc.body.classList.contains('resizing'), false, 'a cancelled pointer ends the drag');
  L.doc.dispatchEvent(new FakeEvent('pointermove', { bubbles: true, clientX: right - 700, pointerId: 2 })); await L.settle();
  assert.equal(w(), '500px', 'and the panel no longer follows the pointer');
  /* the widest the window allows with the sidebar closed, then the sidebar opens: the panel narrows, the dragged width is kept */
  L.SL.ui.nav.toggleSide(false); await L.settle();
  grip.dispatchEvent(new FakeEvent('pointerdown', { bubbles: true, button: 0, clientX: 0, pointerId: 3 }));
  L.doc.dispatchEvent(new FakeEvent('pointermove', { bubbles: true, clientX: right - 840, pointerId: 3 }));
  L.doc.dispatchEvent(new FakeEvent('pointerup', { bubbles: true, pointerId: 3 })); await L.settle();
  assert.equal(w(), '840px', 'the sidebar closed leaves room for it');
  const side = L.$('#side'); side.getBoundingClientRect = () => ({ x: 0, y: 0, top: 0, left: 0, right: 260, bottom: 800, width: 260, height: 800 });
  L.SL.ui.nav.toggleSide(true); await L.settle();
  assert.equal(w(), (1280 - 260 - 440) + 'px', 'the sidebar opening fits the panel again');
  assert.equal(JSON.parse(L.store.get('sleipnir.web.shell')).w, 840, 'the dragged width is kept for when there is room again');
  assert.deepEqual(L.errors, []);
});

test('in a window too narrow for both, the conversation keeps its least and the panel yields; the grip reports the width shown', async () => {
  const L = await boot({ globals: { innerWidth: 950 } }); await L.step(1);
  L.SL.ui.panel.show('changes'); await L.settle();
  const app = L.$('#app'), grip = L.$('#panelGrip'), w = () => app.style.getPropertyValue('--panelw'), right = app.getBoundingClientRect().right;
  const side = L.$('#side'); side.getBoundingClientRect = () => ({ x: 0, y: 0, top: 0, left: 0, right: 240, bottom: 800, width: 240, height: 800 });
  grip.dispatchEvent(new FakeEvent('pointerdown', { bubbles: true, button: 0, clientX: 0, pointerId: 4 }));
  L.doc.dispatchEvent(new FakeEvent('pointermove', { bubbles: true, clientX: right - 600, pointerId: 4 }));
  L.doc.dispatchEvent(new FakeEvent('pointerup', { bubbles: true, pointerId: 4 })); await L.settle();
  assert.equal(w(), (950 - 240 - 440) + 'px', 'the panel narrows under its usual least so that the conversation keeps 440 px');
  assert.equal(grip.getAttribute('aria-valuenow'), String(950 - 240 - 440));
  /* a wider dragged width with the sidebar closed, then the sidebar opens: the grip says the width shown, the dragged one is kept */
  L.SL.ui.nav.toggleSide(false); await L.settle();
  grip.dispatchEvent(new FakeEvent('pointerdown', { bubbles: true, button: 0, clientX: 0, pointerId: 5 }));
  L.doc.dispatchEvent(new FakeEvent('pointermove', { bubbles: true, clientX: right - 480, pointerId: 5 }));
  L.doc.dispatchEvent(new FakeEvent('pointerup', { bubbles: true, pointerId: 5 })); await L.settle();
  assert.equal(grip.getAttribute('aria-valuenow'), '480');
  L.SL.ui.nav.toggleSide(true); await L.settle();
  assert.equal(grip.getAttribute('aria-valuenow'), String(950 - 240 - 440), 'the value follows the fitted width');
  assert.equal(JSON.parse(L.store.get('sleipnir.web.shell')).w, 480, 'the dragged width is kept');
  assert.deepEqual(L.errors, []);
});

test('a second pointer neither moves the panel nor ends the drag of the first', async () => {
  const L = await boot(); await L.step(1);
  L.SL.ui.panel.show('changes'); await L.settle();
  const app = L.$('#app'), grip = L.$('#panelGrip'), right = app.getBoundingClientRect().right;
  const w = () => app.style.getPropertyValue('--panelw');
  grip.dispatchEvent(new FakeEvent('pointerdown', { bubbles: true, button: 0, clientX: right - 420, pointerId: 1 }));
  grip.dispatchEvent(new FakeEvent('pointerdown', { bubbles: true, button: 0, clientX: right - 420, pointerId: 2 })); // ignored
  L.doc.dispatchEvent(new FakeEvent('pointermove', { bubbles: true, clientX: right - 600, pointerId: 1 }));
  L.doc.dispatchEvent(new FakeEvent('pointermove', { bubbles: true, clientX: right - 900, pointerId: 2 }));
  assert.equal(w(), '600px', 'the second finger does not move the panel');
  L.doc.dispatchEvent(new FakeEvent('pointerup', { bubbles: true, pointerId: 2 }));
  L.doc.dispatchEvent(new FakeEvent('pointermove', { bubbles: true, clientX: right - 640, pointerId: 1 }));
  assert.equal(w(), '640px', 'releasing the second finger does not end the drag of the first');
  L.doc.dispatchEvent(new FakeEvent('pointerup', { bubbles: true, pointerId: 1 })); await L.settle();
  assert.equal(JSON.parse(L.store.get('sleipnir.web.shell')).w, 640);
  L.doc.dispatchEvent(new FakeEvent('pointermove', { bubbles: true, clientX: right - 700, pointerId: 1 }));
  assert.equal(w(), '640px', 'the drag is over');
  assert.deepEqual(L.errors, []);
});
