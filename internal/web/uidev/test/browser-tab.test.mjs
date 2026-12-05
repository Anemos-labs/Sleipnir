// browser-tab.test.mjs: the side panel's Browser tab of the shipped page. It shows the session's browser (its tabs, which agent
// drives the shown one, a live picture), lets the person navigate it, and turns a click or a drag on the picture into a message
// to the main agent: the server builds the text (the page, the element there, the crop) and the page sends it as any message.
import test from 'node:test';
import assert from 'node:assert/strict';
import { boot, FakeEvent } from './pagedom.mjs';

const STATE = { running: true, program: 'chromium', focus: 't1', tabs: [{ id: 't1', url: 'http://127.0.0.1:5173/cart', title: 'Cart', owner: 'main', agent: 'web-1', action: 'click e12', width: 1280, height: 800 }] };
const POINTED = 'I am pointing at the page in the browser (tab t1): http://127.0.0.1:5173/cart\n\nfix this\n[[image:' + 'a'.repeat(64) + '|the pointed area of t1]]';

/** The page with the Browser tab open on a session whose browser shows one tab. */
async function open(state) {
  const L = await boot({ route: (m, p) => {
    if (m === 'GET' && p === '/api/sessions/a/browser') return state || STATE;
    if (m === 'POST' && p === '/api/sessions/a/browser/point') return { text: POINTED };
    if (m === 'POST' && p === '/api/sessions/a/browser/navigate') return STATE;
    return undefined;
  } });
  L.SL.ui.panel.show('browser'); await L.settle();
  return L;
}
const pointer = (L, type, x, y) => L.$('.brw-stage').dispatchEvent(new FakeEvent(type, { bubbles: true, button: 0, clientX: x, clientY: y, pointerId: 1 }));

test('the tab names the page, the agent that drives it and what it did, and shows its picture', async () => {
  const L = await open();
  const meta = L.$('.brw-meta').textContent;
  assert.match(meta, /t1 · Cart · driven by web-1 · click e12/);
  assert.match(meta, /1280×800/);
  assert.equal(L.$('input[name=url]').value, 'http://127.0.0.1:5173/cart');
  assert.match(L.$('.brw-img').src, /^\/api\/sessions\/a\/browser\/shot\?tab=t1&n=/);
  assert.equal(L.$('.brw-point').hidden, true, 'nothing is pointed at yet');
});

test('a click marks a spot; Send asks the server for the message and sends it to the main agent', async () => {
  const L = await open();
  pointer(L, 'pointerdown', 50, 10); pointer(L, 'pointerup', 50, 10); await L.settle();
  assert.equal(L.$('.brw-point').hidden, false);
  assert.equal(L.$('.brw-where').textContent, 'The spot (640, 400) of t1.');
  L.$('#brwNote').value = 'fix this';
  L.$('.brw-point').dispatchEvent(new FakeEvent('submit', { bubbles: true })); await L.settle();
  const point = L.posts.find(p => p.path === '/api/sessions/a/browser/point');
  assert.deepEqual(point.body, { tab: 't1', x: 640, y: 400, w: 0, h: 0, note: 'fix this' });
  const msg = L.posts.find(p => p.path === '/api/sessions/a/messages');
  assert.equal(msg.body.text, POINTED, 'the message the server built, image token and all');
  assert.equal(L.$('.brw-point').hidden, true, 'the pointing is done');
});

test('a drag marks a box in CSS pixels of the page; Cancel drops it, and the whole page can be the subject', async () => {
  const L = await open();
  pointer(L, 'pointerdown', 60, 15); pointer(L, 'pointermove', 10, 5); pointer(L, 'pointerup', 10, 5); await L.settle();
  assert.equal(L.$('.brw-where').textContent, 'The box from (128, 200), 640×400 of t1.');
  assert.equal(L.$('.brw-mark').className, 'brw-mark box');
  L.$('[data-brw="unpoint"]').click(); await L.settle();
  assert.equal(L.$('.brw-point').hidden, true);
  L.$('[data-brw="whole"]').click(); await L.settle();
  assert.equal(L.$('.brw-where').textContent, 'The whole page of t1.');
});

test('the address bar and the buttons navigate the shown tab as the person', async () => {
  const L = await open();
  L.$('input[name=url]').value = 'localhost:3000/';
  L.$('[data-brw-go]').dispatchEvent(new FakeEvent('submit', { bubbles: true })); await L.settle();
  L.$('[data-brw="back"]').click(); await L.settle();
  const navs = L.posts.filter(p => p.path === '/api/sessions/a/browser/navigate').map(p => p.body);
  assert.deepEqual(navs, [{ tab: 't1', url: 'localhost:3000/' }, { tab: 't1', action: 'back' }]);
});

test('with no page, or the plugin off, the tab says so', async () => {
  let L = await open({ running: false, tabs: [] });
  assert.match(L.$('.brw-empty').textContent, /No page is open\. The agents open pages with their browser tool, which starts the browser the first time/);
  assert.equal(L.$('.brw-view').hidden, true);
  L = await open({ off: true, running: false, tabs: [] });
  assert.match(L.$('.brw-empty').textContent, /The Browser plugin is off in this session/);
});
