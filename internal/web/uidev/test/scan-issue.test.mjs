// scan-issue.test.mjs: a finding written up as an issue says where it goes before it goes. The draft names the repository gh
// will open it on and whether that is public (a public issue on another's project discloses a hole that is not fixed, and
// points to a private report instead), and the issue is opened on exactly that repository.
import test from 'node:test';
import assert from 'node:assert/strict';
import { boot, FakeEvent } from './pagedom.mjs';

const plain = x => JSON.parse(JSON.stringify(x));
const run = { slug: 'scan-1', commit: 'abc', depth: 'standard', phase: 'done', wanted: 4, files: 3, funcs: 9, shards: 1, mapped: 1, hunted: 1,
  leads: 1, open: 0, confirmed: 1, created: 1 };
const detail = Object.assign({}, run, { counts: { files: 3, funcs: 9, lines: 90, points: 1, edges: 0, leads: 1, confirmed: 1, reproduced: 1 },
  shards: [], points: [], problems: [], verifiers: 2, sandbox: true, reportDir: '/home/u/.sleipnir/scans/scan-1',
  findings: [{ id: 'L0', title: 'SQL injection in search', category: 'injection', severity: 'high', status: 'confirmed',
    verdicts: [{ confirm: true }, { confirm: true }], trace: [{ file: 'db.go', line: 10 }] }] });

async function page(draft) {
  const L = await boot({ route(m, p, init) {
    if (p === '/api/sessions/a/scan' && m === 'GET') return { runs: [run], on: true, sandbox: true, depths: [] };
    if (/^\/api\/sessions\/a\/scan\/[^/?]+$/.test(p)) return detail;
    if (p === '/api/sandbox') return { docker: true };
    if (p === '/api/sessions/a/scan' && m === 'POST') {
      const b = JSON.parse(init.body || '{}');
      if (b.action === 'issue-draft') return draft;
      if (b.action === 'issue') return { ok: true, url: 'https://github.com/o/r/issues/1' };
    }
    return undefined;
  } });
  L.SL.views.show('scan'); await L.settle(); L.advance(100); await L.settle();
  L.$('[data-lead="L0"]').click(); await L.settle();
  L.$('[data-sc-issue]').click(); await L.settle();
  return L;
}

test('the draft of a public repository says the issue is public and points to a private report', async () => {
  const L = await page({ ok: true, title: 'SQL injection', body: 'steps', repo: 'o/r', public: true });
  const where = L.$('.sc-where');
  assert.ok(where, 'the target is shown');
  assert.match(where.textContent, /public issue on o\/r/);
  assert.match(where.textContent, /report it privately/);
  L.posts.length = 0;
  L.$('[data-sc-open]').click(); await L.settle();
  const sent = plain(L.posts.map(p => p.body)).find(b => b.action === 'issue');
  assert.equal(sent.repo, 'o/r', 'the issue goes to the repository the draft named');
});

test('a draft whose repository is not known says the issue may be public', async () => {
  const L = await page({ ok: true, title: 'SQL injection', body: 'steps', repo: '', public: false });
  assert.match(L.$('.sc-where').textContent, /may be public/);
});
