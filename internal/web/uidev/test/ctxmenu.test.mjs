// ctxmenu.test.mjs: the page's own right-click menu (86b-ui-ctxmenu.js), on the shipped page booted on the fake DOM. A right-click on
// a thing the views draw opens a menu with a section for each thing it is (closest first), each entry does what a button of the page
// does, the browser's menu is left alone where it is the useful one, and the keys move, run and close the menu.
import test from 'node:test';
import assert from 'node:assert/strict';
import { boot, FakeEvent } from './pagedom.mjs';

/** Right-click el; returns the event (defaultPrevented says whether the page took it). */
function rclick(el, extra) {
  const e = new FakeEvent('contextmenu', Object.assign({ bubbles: true, cancelable: true, button: 2, clientX: 40, clientY: 40 }, extra || {}));
  el.dispatchEvent(e); return e;
}
/** The text of a row of the open menu: '# Heading' for a heading, '(off) Label' for an entry that cannot be done now. */
const label = n => (n.classList.contains('dmh') ? '# ' + n.textContent : (n.disabled ? '(off) ' : '') + (n.querySelector('.dml') ? n.querySelector('.dml').childNodes[0].textContent : n.textContent));
const menuRows = L => { const m = L.$('.ctxmenu'); return m ? m.querySelectorAll('.dmh,.dmi').map(label) : null; };
/** Click the entry whose label starts with text. */
function pick(L, text) {
  const b = L.$('.ctxmenu').querySelectorAll('.dmi').find(n => label(n).startsWith(text)); assert.ok(b, 'no entry ' + text + ' in ' + menuRows(L).join(' | '));
  b.dispatchEvent(new FakeEvent('click', { bubbles: true }));
}

test('a session of the sidebar has its own section: switch, rename, a new browser tab, its id, stop, start again, close', async () => {
  const L = await boot({ two: true });
  const tab = L.$('.stab[data-sid="b"]'), e = rclick(tab);
  assert.equal(e.defaultPrevented, true, 'the browser menu is replaced');
  const r = menuRows(L);
  assert.equal(r[0], '# Session · b');
  for (const want of ['Switch to it', 'Rename…', 'Open in a new browser tab', 'Copy the session id', 'Fork the session', 'Stop the run…', 'Close this session…']) assert.ok(r.includes(want), want + ' in ' + r.join(' | '));
  pick(L, 'Switch to it'); await L.settle();
  assert.equal(L.SL.sessions.active.id, 'b');
  assert.equal(L.$('.ctxmenu'), null, 'an entry closes the menu');
  rclick(L.$('.stab[data-sid="b"]'));
  assert.ok(menuRows(L).includes('(off) Switch to it'), 'the active tab cannot be switched to');
});

test('a child agent\'s card has its section: open it, show where it started, ask the main agent about it, copy its name; the main agent has its own', async () => {
  const roster = [{ id: 'main', depth: 0, model: 'm' }, { id: 'be-1', parent: 'main', depth: 1, name: 'be-1', work: 'code', model: 'm' }];
  const L = await boot({ route: (m, p) => p === '/api/sessions/a/snapshot' ? { tab: { id: 'a', sid: 's-a', name: 'a', cwd: '/p/a', gen: 1, order: 0 }, gen: 1, seq: 2, now: 10, meta: { model: 'm', mode: 'default' }, roster, keyframe: [],
    events: [{ seq: 1, t: 1, k: 'say', who: 'you', text: 'hi' }, { seq: 2, t: 2, k: 'sys', ch: 'main', glyph: '+', text: 'started be-1 (code, m)', ag: 'be-1' }], hist: [], questions: [] } : undefined });
  await L.step(3);
  const c = L.$('.acard[data-ag="be-1"]'); assert.ok(c, 'the conversation draws a card for be-1');
  rclick(c.querySelector('.ac-h'));
  const r = menuRows(L);
  assert.equal(r[0], '# Agent · be-1'); for (const want of ['Open it', 'Show where it started', 'Ask the main agent about it', 'Copy its name']) assert.ok(r.includes(want), want + ' in ' + r.join(' | '));
  assert.ok(!r.some(x => /Stop this worker|details/.test(x)), 'a child is observed, never steered from here');
  pick(L, 'Ask the main agent about it'); L.advance(100); await L.settle();
  assert.equal(L.$('#input').value, 'About be-1: ');
  assert.deepEqual(L.errors, []);
});

test('a message of the conversation can be copied, quoted, and your own line edited again', async () => {
  const L = await boot(); await L.step(1);
  const you = L.$('#talk .msg.you'); assert.ok(you, 'the conversation has your line');
  rclick(you);
  assert.deepEqual(menuRows(L), ['# Your message', 'Copy the text', 'Quote it in a reply', 'Edit and send again']);
  pick(L, 'Quote it in a reply'); L.advance(100); await L.settle();
  assert.equal(L.$('#input').value, '> hi\n\n');
  L.$('#input').value = 'draft';
  rclick(L.$('#talk .msg.you')); pick(L, 'Edit and send again'); L.advance(100); await L.settle();
  assert.equal(L.$('#input').value, 'hi', 'edit replaces what was in the box');
});

test('nothing in particular: the page entries; the browser menu stays in fields, on links and with Shift', async () => {
  const L = await boot();
  rclick(L.$('#foot'));
  assert.deepEqual(menuRows(L), ['# Sleipnir', 'Command palette…', 'Write a message', 'New session…', 'Resume a recorded session…', 'Help']);
  pick(L, 'Command palette…'); await L.settle();
  assert.ok(L.$('.palette, [role="dialog"]'), 'the palette opened');
  L.press('esc'); await L.settle();
  for (const el of [L.$('#input')]) { const e = rclick(el); assert.equal(e.defaultPrevented, false, 'a field keeps the browser menu'); assert.equal(L.$('.ctxmenu'), null); }
  const e = rclick(L.$('.stab'), { shiftKey: true }); assert.equal(e.defaultPrevented, false, 'Shift keeps the browser menu'); assert.equal(L.$('.ctxmenu'), null);
});

test('the keys: the arrows move between the entries that can be done, Escape closes and gives the focus back', async () => {
  const L = await boot({ two: true });
  const tab = L.$('.stab[data-sid="a"]'); tab.focus();
  rclick(tab, { button: 0, clientX: 0, clientY: 0 });
  const first = L.doc.activeElement; assert.equal(label(first), 'Rename…', 'the first entry that can be done has the focus (Switch is off)');
  const on = L.$('.ctxmenu').querySelectorAll('.dmi').filter(n => !n.disabled).map(label);
  L.press('down'); assert.equal(label(L.doc.activeElement), on[1], 'down moves to the next entry that can be done');
  L.press('up'); L.press('up'); assert.equal(label(L.doc.activeElement), 'Close this session…', 'the arrows wrap');
  L.press('esc'); await L.settle();
  assert.equal(L.$('.ctxmenu'), null);
  assert.equal(L.doc.activeElement, L.$('.stab[data-sid="a"]'), 'the focus goes back to the tab');
});

test('a section added by another module comes after the built-in ones and goes away with its remover', async () => {
  const L = await boot();
  const off = L.SL.ui.ctx.add(t => (t.closest('.stab') ? { title: 'Extra', items: [{ label: 'Pin it', act() {} }] } : null));
  rclick(L.$('.stab'));
  const r = menuRows(L); assert.deepEqual(r.slice(-2), ['# Extra', 'Pin it']);
  L.SL.ui.ctx.close(); off();
  rclick(L.$('.stab')); assert.ok(!menuRows(L).includes('# Extra'));
});

test('a session tab offers Pin or Unpin when the page can pin, and calls it with the tab\'s id', async () => {
  const L = await boot({ two: true }), seen = [];
  rclick(L.$('.stab[data-sid="b"]')); const has = menuRows(L).some(r => /^Pin|^Unpin/.test(r)); L.SL.ui.ctx.close();
  assert.equal(has, typeof L.SL.act.pinSession === 'function', 'the entry shows exactly when the action exists');
  const keep = L.SL.act.pinSession; L.SL.act.pinSession = id => { seen.push(id); return { ok: true }; };
  rclick(L.$('.stab[data-sid="b"]')); pick(L, 'Pin');
  assert.deepEqual(seen, ['b']);
  L.SL.act.pinSession = keep;
});

test('"Fork the session" forks the session the menu was for: its whole conversation, in a new session', async () => {
  const L = await boot({ two: true });
  rclick(L.$('.stab[data-sid="b"]'));
  pick(L, 'Fork the session'); await L.settle();
  const forks = L.posts.filter(p => /\/rewind$/.test(p.path));
  assert.equal(forks.length, 1); assert.equal(forks[0].path, '/api/sessions/b/rewind');
  assert.equal(forks[0].body.what, 'fork'); assert.equal(forks[0].body.point, 0, 'point 0: the whole session');
  assert.equal(L.posts.filter(p => /\/restart$/.test(p.path)).length, 0, 'nothing is started again');
});
