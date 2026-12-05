// tool-images.test.mjs: a picture a tool call returned (a read image, a browser screenshot) is shown in the conversation under the
// call's row, served by the session (GET /api/sessions/{id}/images/{ref}), and stays in view: a call that returned pictures is not
// folded into the group of steps around it. A reference that is not a blob hash is dropped.
import test from 'node:test';
import assert from 'node:assert/strict';
import { boot } from './pagedom.mjs';

const REF = 'ab'.repeat(32);
const snapshot = events => ({ tab: { id: 'a', sid: 's-a', name: 'a', cwd: '/p/a', gen: 1, order: 0 }, gen: 1, seq: events.length, now: 10, meta: { model: 'm', mode: 'default' },
  roster: [{ id: 'main', depth: 0, model: 'm' }], keyframe: [], events, hist: [], questions: [] });

test('a picture a tool returned is shown under its row, in view, and opens at full size', async () => {
  const events = [
    { seq: 1, t: 1, k: 'say', who: 'you', text: 'look at the render' },
    { seq: 2, t: 2, k: 'tool', id: 'main', name: 'Bash', arg: 'godot --render', out: 'done', ok: true },
    { seq: 3, t: 3, k: 'tool', id: 'main', name: 'Read', arg: 'shots/look_mid.png', out: 'Image shots/look_mid.png (image/png, 312.5 KB)', ok: true, images: [REF, 'not-a-hash'] },
    { seq: 4, t: 4, k: 'tool', id: 'main', name: 'Grep', arg: 'material', out: '3 lines', ok: true },
    { seq: 5, t: 5, k: 'say', who: 'main', text: 'The still shows the fallback checker.', stream: false },
  ];
  const L = await boot({ route: (m, p) => p === '/api/sessions/a/snapshot' ? snapshot(events) : undefined });
  await L.step(3);
  const imgs = L.doc.querySelectorAll('#talk .msg.toolimg img');
  assert.equal(imgs.length, 1, 'one picture: the reference that is not a hash is dropped');
  assert.match(imgs[0].getAttribute('src'), new RegExp('/api/sessions/a/images/' + REF + '$'));
  const row = imgs[0].closest('.msg.toolimg');
  assert.match(row.textContent, /Read ?shots\/look_mid\.png/, 'under the Read row');
  assert.equal(row.closest('.agrp'), null, 'not folded into the group of steps');
  imgs[0].click(); await L.settle();
  assert.equal(L.SL.ui.hasModal(), true, 'it opens at full size');
  assert.match(L.$('.uimg-full').getAttribute('src'), new RegExp(REF));
  assert.deepEqual(L.errors, []);
});

test('a replayed session\'s pictures come from the recorded session\'s own store', async () => {
  const SID = '20261205-160000-abcdef';
  const events = [
    { seq: 1, t: 1, k: 'say', who: 'you', text: 'look' },
    { seq: 2, t: 2, k: 'tool', id: 'main', name: 'Read', arg: 'shots/look.png', out: 'Image shots/look.png', ok: true, images: [REF] },
  ];
  const L = await boot({ route: (m, p) => p.startsWith('/api/recorded/' + SID + '/events') ? { events, next: null } : undefined });
  await L.step(1);
  const r = await L.SL.act.openRecorded(SID).done; assert.equal(r.ok, true);
  await L.step(3);
  const img = L.doc.querySelectorAll('#talk .msg.toolimg img')[0];
  assert.ok(img, 'the picture is shown in the replay');
  assert.equal(img.getAttribute('src'), '/api/recorded/' + SID + '/images/' + REF, 'served by the recorded route, the replay having no live session');
  assert.deepEqual(L.errors, []);
});

test('a followed session\'s pictures come from the recorded session\'s own store', async () => {
  const SID = '20261205-170000-fedcba';
  const events = [
    { seq: 1, t: 1, k: 'say', who: 'you', text: 'look' },
    { seq: 2, t: 2, k: 'tool', id: 'main', name: 'Browser', arg: 'screenshot', out: 'shot', ok: true, images: [REF] },
  ];
  const L = await boot({ route: (m, p) => m === 'POST' && p === '/api/recorded/' + SID + '/watch' ? { tab: { id: 'w-' + SID, sid: SID, name: 'followed' } }
    : p.startsWith('/api/recorded/' + SID + '/events') ? { events, next: null } : undefined });
  await L.step(1);
  const r = await L.SL.act.openRecorded(SID, { follow: true }).done; assert.notEqual(r && r.ok, false);
  await L.step(3);
  const S = L.SL.sessions.get('w-' + SID); assert.ok(S && S.follow && S.recorded, 'a followed tab');
  L.SL.act.switchSession(S.id); await L.step(2);
  const img = L.doc.querySelectorAll('#talk .msg.toolimg img')[0];
  assert.ok(img, 'the picture is shown in the followed session');
  assert.equal(img.getAttribute('src'), '/api/recorded/' + SID + '/images/' + REF, 'served by the recorded route, the followed tab having no live session');
  assert.deepEqual(L.errors, []);
});

test('a followed tab whose first load failed is still read-only and takes its pictures from the recorded store', async () => {
  const SID = '20261205-180000-0a0b0c';
  let tries = 0;
  const events = [{ seq: 1, t: 1, k: 'tool', id: 'main', name: 'Read', arg: 'a.png', out: 'Image a.png', ok: true, images: [REF] }];
  const L = await boot({ route: (m, p) => {
    if (m === 'POST' && p === '/api/recorded/' + SID + '/watch') return { tab: { id: 'w-' + SID, sid: SID, name: 'followed' } };
    if (p.startsWith('/api/recorded/' + SID + '/events')) return ++tries === 1 ? { _status: 503, error: 'not yet', code: 'busy' } : { events, next: null };
    return undefined;
  } });
  await L.step(1);
  await L.SL.act.openRecorded(SID, { follow: true }).done;
  for (let i = 0; i < 6 && tries < 2; i++) { L.advance(1500); await L.settle(); }
  await L.step(2);
  const S = L.SL.sessions.get('w-' + SID);
  assert.ok(tries >= 2, 'the load was tried again');
  assert.ok(S && S.recorded && S.follow && S.readOnly, 'the tab is a followed, read-only one');
  L.SL.act.switchSession(S.id); await L.step(2);
  const img = L.doc.querySelectorAll('#talk .msg.toolimg img')[0];
  assert.ok(img, 'the picture is shown');
  assert.equal(img.getAttribute('src'), '/api/recorded/' + SID + '/images/' + REF);
});
