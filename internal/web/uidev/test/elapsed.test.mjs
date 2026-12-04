// elapsed.test.mjs: the line under a turn says how long it took as the terminal's chat does (widget.Elapsed; the Go test
// TestElapsedIsWholeSeconds holds the same table): whole seconds, "2m05s", "1h03m".
import test from 'node:test';
import assert from 'node:assert/strict';
import { page } from './pages-harness.mjs';

test('a turn\'s time reads as the terminal writes it', () => {
  const U = page({}).SL.u;
  for (const [s, want] of [[0, '0s'], [0.4, '0s'], [1.2, '1s'], [9.6, '10s'], [45, '45s'], [125, '2m05s'], [3599, '59m59s'], [3780, '1h03m']]) {
    assert.equal(U.elapsed(s), want, s + ' s');
  }
});
