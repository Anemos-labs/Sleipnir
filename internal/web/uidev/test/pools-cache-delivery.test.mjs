import test from 'node:test';
import assert from 'node:assert/strict';
import { boot, FakeEvent } from './pagedom.mjs';

test('600 requests retain cumulative counts and render a bounded window of readable absolute request numbers', async () => {
  const L = await boot(), S = L.SL.sessions.active;
  for (let i = 1; i <= 600; i++) {
    if (i === 599) L.SL.model.reduce(S.m, { k: 'compact', id: 'main', t: i - .5, from: 10000, to: 1000, pct: -90 }, S);
    L.SL.model.reduce(S.m, { k: 'req', id: 'main', t: i, ratio: .95 }, S);
  }
  L.SL.ui.cacheFollow = false; L.SL.ui.cacheAgent = 'main';
  L.SL.views.show('cache'); await L.settle();
  const A = S.m.ag.main;
  assert.equal(A.nreq, 600); assert.equal(A.ratios.length, 400);
  const labels = () => L.doc.querySelectorAll('.hbar .nn').map(n => Number(n.textContent));
  const count = labels().length; assert.ok(count >= 6 && count <= 30); assert.equal(labels()[0], 601 - count); assert.equal(labels().at(-1), 600);
  assert.match(L.$('.c-hit .c-note').textContent, /600 requests/);
  assert.equal(L.doc.querySelectorAll('.hbar .mk').filter(n => n.textContent.includes('◆')).length, 1);
  L.$('[data-cache-page="prev"]').click(); await L.settle();
  assert.equal(labels()[0], 601 - 2 * count); assert.equal(labels().at(-1), 600 - count);
  L.$('[data-cache-page="latest"]').click(); await L.settle(); assert.equal(labels().at(-1), 600);
});

test('the GitHub switches are sticky: they keep their state across sends, and belong to the session they were set in', async () => {
  const L = await boot({ two: true });
  L.$('#autoFixCI').checked = true; L.$('#autoFixCI').dispatchEvent(new FakeEvent('change', { bubbles: true }));
  L.$('#autoMergePR').checked = true; L.$('#autoMergePR').dispatchEvent(new FakeEvent('change', { bubbles: true }));
  L.SL.act.switchSession('b'); await L.settle(); assert.equal(L.$('#autoMergePR').checked, false);
  L.SL.act.switchSession('a'); await L.settle(); assert.equal(L.$('#autoMergePR').checked, true);
  await L.type('repair this'); L.press('enter'); await L.settle();
  const sent = L.posts.filter(p => p.path.endsWith('/messages')).at(-1);
  assert.equal(sent.body.autoFix, true); assert.equal(sent.body.autoMerge, true);
  assert.equal(L.$('#autoFixCI').checked, true, 'the switches keep their state across sends'); assert.equal(L.$('#autoMergePR').checked, true);
  await L.type('another objective'); L.press('enter'); await L.settle();
  const next = L.posts.filter(p => p.path.endsWith('/messages')).at(-1);
  assert.equal(next.body.autoFix, true, 'the next message carries them as they are'); assert.equal(next.body.autoMerge, true);
  L.$('#autoFixCI').checked = false; L.$('#autoFixCI').dispatchEvent(new FakeEvent('change', { bubbles: true }));
  await L.type('and off again'); L.press('enter'); await L.settle();
  const off = L.posts.filter(p => p.path.endsWith('/messages')).at(-1);
  assert.equal(off.body.autoFix, false, 'unchecking turns delivery off for the message'); assert.equal(off.body.autoMerge, true);
});


test('an expired cache page advances to a full retained page', async () => {
 const L=await boot(),S=L.SL.sessions.active;
 for(let i=1;i<=600;i++) L.SL.model.reduce(S.m,{k:'req',id:'main',t:i,ratio:.95},S);
 L.SL.ui.cacheFollow=false;L.SL.ui.cacheAgent='main';L.SL.views.show('cache');await L.settle();
 for(let i=0;i<20;i++){L.$('[data-cache-page="prev"]').click();await L.settle();}
 for(let i=601;i<=1100;i++) L.SL.model.reduce(S.m,{k:'req',id:'main',t:i,ratio:.95},S);
 await L.settle();L.$('[data-cache-page="next"]').click();await L.settle();
 const labels=L.doc.querySelectorAll('.hbar .nn').map(n=>Number(n.textContent));
 assert.ok(labels.length>=6);assert.ok(labels[0]>=701);assert.ok(labels.at(-1)>labels[0]);
});

test('browsing cache history keeps the selected agent when another worker answers', async () => {
  const L = await boot(), S = L.SL.sessions.active;
  for (let i = 1; i <= 100; i++) L.SL.model.reduce(S.m, { k: 'req', id: 'main', t: i, ratio: .95 }, S);
  L.SL.ui.cacheFollow = true; L.SL.views.show('cache'); await L.settle();
  L.$('[data-cache-page="prev"]').click(); await L.settle();
  const before = L.$('.c-hit .c-note').textContent;
  L.SL.model.reduce(S.m, { k: 'req', id: 'be-1', role: 'backend', t: 101, ratio: .8 }, S);
  await L.event('req', { id: 'be-1', role: 'backend', t: 102, ratio: .9 });
  await L.step(5); await L.settle();
  assert.equal(L.SL.ui.cacheAgent, 'main');
  assert.equal(L.$('.c-hit .c-note').textContent, before);
});


test('following again returns to the latest cache page even for the same agent', async () => {
  const L = await boot(), S = L.SL.sessions.active;
  for (let i = 1; i <= 100; i++) L.SL.model.reduce(S.m, { k: 'req', id: 'main', t: i, ratio: .95 }, S);
  L.SL.views.show('cache'); await L.settle();
  L.$('[data-cache-page="prev"]').click(); await L.settle();
  L.$('[data-cache-follow]').click(); await L.settle();
  assert.equal(L.SL.ui.cacheFollow, true);
  assert.equal(L.doc.querySelectorAll('.hbar .nn').at(-1).textContent, '100');
});

test('a standing goal carries the sticky automation choices without consuming them', async () => {
 const L=await boot();
 for (const id of ['autoFixCI','autoMergePR']) { L.$('#'+id).checked=true; L.$('#'+id).dispatchEvent(new FakeEvent('change',{bubbles:true})); }
 await L.type('/goal repair and deliver'); L.press('enter'); await L.settle();
 const sent=L.posts.filter(p=>p.path.endsWith('/goal')).at(-1);
 assert.equal(sent.body.action,'set'); assert.equal(sent.body.autoFix,true); assert.equal(sent.body.autoMerge,true);
 assert.equal(L.$('#autoFixCI').checked,true, 'the switches keep their state'); assert.equal(L.$('#autoMergePR').checked,true);
 L.SL.act.setGoal('another objective'); await L.settle();
 const next=L.posts.filter(p=>p.path.endsWith('/goal')).at(-1);
 assert.equal(next.body.autoFix,true, 'the next goal carries them as they are'); assert.equal(next.body.autoMerge,true);
});

test('a switch turned off after a message queued with it on is not undone by that message\'s metadata', async () => {
  const L = await boot();
  const merge = on => { L.$('#autoMergePR').checked = on; L.$('#autoMergePR').dispatchEvent(new FakeEvent('change', { bubbles: true })); };
  await L.frame('meta', { tab: 'a', patch: { autoFix: false, autoMerge: false } });
  merge(true);
  await L.type('ship A'); L.press('enter'); await L.settle();
  assert.equal(L.posts.filter(p => p.path.endsWith('/messages')).at(-1).body.autoMerge, true, 'A is sent with Auto-merge on');
  merge(false);
  await L.frame('meta', { tab: 'a', patch: { autoFix: false, autoMerge: false, running: true, queued: [{ id: 'q1', text: 'ship A' }] } });
  assert.equal(L.$('#autoMergePR').checked, false, 'the queue update still holds the old standing state: the switch keeps the newer choice');
  await L.frame('meta', { tab: 'a', patch: { autoFix: false, autoMerge: true, running: true, queued: [] } });
  assert.equal(L.$('#autoMergePR').checked, false, 'A starting applies its own choice; the newer unsent one is kept');
  await L.type('then B'); L.press('enter'); await L.settle();
  assert.equal(L.posts.filter(p => p.path.endsWith('/messages')).at(-1).body.autoMerge, false, 'B carries the newer choice');
  await L.frame('meta', { tab: 'a', patch: { autoFix: false, autoMerge: false, running: true, queued: [] } });
  await L.frame('meta', { tab: 'a', patch: { autoFix: true, autoMerge: true } });
  assert.equal(L.$('#autoFixCI').checked, true, 'with every choice applied the switches follow the server again'); assert.equal(L.$('#autoMergePR').checked, true);
});
