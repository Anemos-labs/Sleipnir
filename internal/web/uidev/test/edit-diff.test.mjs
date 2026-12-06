// edit-diff.test.mjs: an Edit or Write row of a live session has a diff toggle that opens the call's change under the row, in the
// conversation, read from the session's log (the call's arguments: an edit's old and new text, each of its edits, a write's content);
// a second click closes it; the row itself still opens the whole file in Changes.
import test from 'node:test';
import assert from 'node:assert/strict';
import { boot } from './pagedom.mjs';

const plain = x => JSON.parse(JSON.stringify(x));
const txt = el => (el ? el.textContent : '').replace(/\s+/g, ' ').trim();
const snapshot = events => ({ tab: { id: 'a', sid: 's-a', name: 'a', cwd: '/p/a', gen: 1, order: 0 }, gen: 1, seq: events.length, now: 10, meta: { model: 'm', mode: 'default' },
  roster: [{ id: 'main', depth: 0, model: 'm' }], keyframe: [], events, hist: [], questions: [] });
const EDIT = { agent: 'main', tid: 'c1', tool: 'edit', name: 'Edit', arg: 'scenes/world.gd', hasOutput: true, output: 'Edited',
  input: JSON.stringify({ path: 'scenes/world.gd', old_string: 'var a = 1\nmat.set_parameter("soil", tex)\nvar c = 3', new_string: 'var a = 1\nmat.set_named_parameter("soil", tex)\nvar c = 3' }, null, 2) };

test('the diff toggle of an Edit row opens its change under the row; the row still opens the whole file', async () => {
  const events = [
    { seq: 1, t: 1, k: 'say', who: 'you', text: 'fix the shader' },
    { seq: 2, t: 2, k: 'tool', id: 'main', name: 'Edit', arg: 'scenes/world.gd', out: 'Edited', ok: true, file: 'scenes/world.gd', add: 1, del: 1, tid: 'c1' },
    { seq: 3, t: 3, k: 'say', who: 'main', text: 'Switched to set_named_parameter.', stream: false },
  ];
  const L = await boot({ route: (m, p) => p === '/api/sessions/a/snapshot' ? snapshot(events) : p === '/api/sessions/a/tools/main/c1' ? EDIT : undefined });
  await L.step(3);
  const opened = []; L.SL.ui.ws = Object.assign({}, L.SL.ui.ws, { open: (f, tab) => opened.push(f + '@' + tab) });
  const row = L.$('#talk .msg.tool[data-file="scenes/world.gd"]'), btn = row.querySelector('[data-tdiff]');
  assert.ok(btn, 'the Edit row has a diff toggle');
  btn.click(); await L.settle(); L.advance(100); await L.settle();
  assert.deepEqual(opened, [], 'the toggle does not open the whole file');
  const box = row.nextElementSibling;
  assert.ok(box && box.classList.contains('tdiff'), 'the change opens under the row');
  assert.equal(btn.getAttribute('aria-expanded'), 'true');
  const lines = box.querySelectorAll('.dl');
  assert.deepEqual(plain(lines.map(l => (l.classList.contains('add') ? '+' : l.classList.contains('del') ? '-' : ' ') + txt(l).replace(/^[+\- ]\s?/, ''))),
    [' var a = 1', '-mat.set_parameter("soil", tex)', '+mat.set_named_parameter("soil", tex)', ' var c = 3']);
  box.querySelector('[data-tdiff-file]').click(); await L.settle();
  assert.deepEqual(opened, ['scenes/world.gd@changes'], 'its link opens the whole file');
  btn.click(); await L.settle();
  assert.ok(!(row.nextElementSibling && row.nextElementSibling.classList.contains('tdiff')), 'a second click closes it');
  assert.equal(btn.getAttribute('aria-expanded'), 'false');
  row.querySelector('.ta').click(); await L.settle();
  assert.deepEqual(opened, ['scenes/world.gd@changes', 'scenes/world.gd@changes'], 'the row itself opens the whole file');
  assert.deepEqual(L.errors, []);
});

test('the change of an edit with several edits, of a patch and of a write', async () => {
  const L = await boot(); await L.step(1);
  const { changeOf, lineDiff } = L.SL.ui.inlineDiff;
  assert.deepEqual(plain(lineDiff(['a', 'b'], ['a', 'c']).map(r => r.join(''))), [' a', '-b', '+c']);
  const multi = changeOf({ tool: 'edit', input: JSON.stringify({ path: 'x', edits: [{ old_string: 'one', new_string: 'uno' }, { old_string: 'two', new_string: 'dos' }] }) });
  assert.deepEqual(plain(multi.rows.map(r => r.join(''))), ['-one', '+uno', '@…', '-two', '+dos']);
  const patch = changeOf({ tool: 'apply_patch', input: JSON.stringify({ patch: '*** Begin Patch\n*** Update File: a.go\n@@\n-x\n+y\n context\n*** End Patch' }) });
  assert.deepEqual(plain(patch.rows.map(r => r[0])), ['@', '@', '@', '-', '+', ' ', '@']);
  const write = changeOf({ tool: 'write', input: JSON.stringify({ path: 'n.go', content: 'package n\n' }) });
  assert.deepEqual(plain(write.rows), [['+', 'package n']]); assert.match(write.note, /whole file/);
  assert.equal(changeOf({ tool: 'edit', input: 'not json' }), null);
  // empty text is no line: an empty write says so, an edit that removes its text adds nothing; "\n" stays one blank line
  assert.deepEqual(plain(changeOf({ tool: 'write', input: JSON.stringify({ path: 'e', content: '' }) }).rows), [['@', 'an empty file']]);
  assert.deepEqual(plain(changeOf({ tool: 'write', input: JSON.stringify({ path: 'e', content: '\n' }) }).rows), [['+', '']]);
  assert.deepEqual(plain(changeOf({ tool: 'edit', input: JSON.stringify({ path: 'x', old_string: 'gone', new_string: '' }) }).rows), [['-', 'gone']]);
  // an edit of 200,000 lines is read whole (no argument spread, which some engines refuse past ~100,000)
  const huge = changeOf({ tool: 'edit', input: JSON.stringify({ path: 'x', old_string: 'a', new_string: 'b\n'.repeat(200000) }) });
  assert.equal(huge.rows.length, 200002, "one removed line, 200,000 added, and the newline added at the end");
  // the last line's ending alone changed: said, not hidden behind an unchanged line
  const eol = changeOf({ tool: 'edit', input: JSON.stringify({ path: 'x', old_string: 'a\n', new_string: 'a' }) });
  assert.deepEqual(plain(eol.rows), [[' ', 'a'], ['@', 'the newline at the end removed']]);
  // replace_all on one entry of edits is said for the call
  assert.match(changeOf({ tool: 'edit', input: JSON.stringify({ path: 'x', edits: [{ old_string: 'a', new_string: 'b', replace_all: true }] }) }).note, /every place/);
  // inside a hunk a line's first character is its operation: ---old removes "--old", +++new adds "++new"; before a hunk they are headers
  const uni = changeOf({ tool: 'apply_patch', input: JSON.stringify({ patch: '--- a/f\n+++ b/f\n@@ -1 +1 @@\n---old\n+++new\n keep' }) });
  assert.deepEqual(plain(uni.rows), [['@', '--- a/f'], ['@', '+++ b/f'], ['@', '@@ -1 +1 @@'], ['-', '--old'], ['+', '++new'], [' ', 'keep']]);
  const add = changeOf({ tool: 'apply_patch', input: JSON.stringify({ patch: '*** Begin Patch\n*** Add File: n.go\n+package n\n+++x\n*** End Patch' }) });
  assert.deepEqual(plain(add.rows), [['@', '*** Begin Patch'], ['@', '*** Add File: n.go'], ['+', 'package n'], ['+', '++x'], ['@', '*** End Patch']]);
  // a patch indented as a whole (the patch tool takes it) is read without that indent; the indent inside a line stays
  const ind = changeOf({ tool: 'apply_patch', input: JSON.stringify({ patch: '  *** Begin Patch\n  *** Add File: n.go\n  +package n\n  +\tx := 1\n  *** End Patch' }) });
  assert.deepEqual(plain(ind.rows), [['@', '*** Begin Patch'], ['@', '*** Add File: n.go'], ['+', 'package n'], ['+', '\tx := 1'], ['@', '*** End Patch']]);
});

test('a write too large for the call\'s shown arguments says so, with the whole file a click away', async () => {
  /* cut by the server, which says so: not JSON any more, and multibyte, fewer characters than the limit is in bytes */
  const big = '{\n  "path": "big.json",\n  "content": "' + 'ж'.repeat(120000);
  const events = [
    { seq: 1, t: 1, k: 'say', who: 'you', text: 'write it' },
    { seq: 2, t: 2, k: 'tool', id: 'main', name: 'Write', arg: 'big.json', out: 'Created', ok: true, file: 'big.json', add: 1, tid: 'w1' },
  ];
  const L = await boot({ route: (m, p) => p === '/api/sessions/a/snapshot' ? snapshot(events) : p === '/api/sessions/a/tools/main/w1' ? { agent: 'main', tid: 'w1', tool: 'write', name: 'Write', input: big, inputCut: true } : undefined });
  await L.step(3);
  const row = L.$('#talk .msg.tool[data-file="big.json"]');
  row.querySelector('[data-tdiff]').click(); await L.settle(); L.advance(100); await L.settle();
  const box = row.nextElementSibling;
  assert.match(txt(box), /too large to show here/);
  assert.ok(box.querySelector('[data-tdiff-file="big.json"]'), 'the whole file is a click away');
  assert.deepEqual(L.errors, []);
});
