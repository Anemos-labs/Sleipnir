// machine-card.test.mjs: the machine card of Settings › Defaults (98-ui-settings.js B.machine). It shows the machine (system, CPU,
// memory, GPU, free disk) and what every agent of a new session is told, and each control saves its resources setting at once in the
// user's file (POST /api/machine): a number (empty: automatic), the memory ceiling and the priority, and No limits, which hides the rest.
import test from 'node:test';
import assert from 'node:assert/strict';
import { boot, FakeEvent } from './pagedom.mjs';

const view = res => ({ facts: { os: 'linux', arch: 'amd64', osName: 'Ubuntu 24.04 LTS', cpu: 'AMD Ryzen 9 5900X', threads: 24, memory: 64 * 2 ** 30, gpus: ['NVIDIA GeForce RTX 4090, 24 GiB'], diskFree: 140 * 2 ** 30 },
  resources: Object.assign({ cpus: 0, heavySlots: 0, memoryReserveMB: 0, memoryLimit: 'on', priority: 'low', unlimited: false }, res || {}), sources: {},
  share: { cpus: 18, slots: 4, jobs: 4, reserve: 8 * 2 ** 30, ceiling: 56 * 2 ** 30, perCommand: 28 * 2 ** 30 }, context: 'The machine: Ubuntu 24.04 LTS on amd64; CPU AMD Ryzen 9 5900X.', file: '~/.sleipnir/config.json' });

async function open() {
  let saved = view();
  const L = await boot({ route: (m, p, init) => {
    if (m === 'GET' && p.startsWith('/api/machine')) return saved;
    if (m === 'POST' && p === '/api/machine') { saved = view(Object.assign({}, saved.resources, JSON.parse(init.body))); return { ok: true, view: saved }; }
    return undefined;
  } });
  await L.step(1); L.SL.ui.settingsPage('defaults'); L.advance(100); await L.settle(); await L.step(1); await L.settle();
  return L;
}
const txt = el => (el ? el.textContent : '').replace(/\s+/g, ' ').trim();

test('the card shows the machine, the share and what the agents are told', async () => {
  const L = await open(), c = L.$('[data-slot="settings.defaults.machine"]');
  assert.ok(c, 'the card is on the Defaults page');
  const t = txt(c);
  for (const want of ['Ubuntu 24.04 LTS on amd64', 'AMD Ryzen 9 5900X, 24 hardware threads', '64 GiB', 'NVIDIA GeForce RTX 4090, 24 GiB', '140 GiB where the project is', '56 GiB together and 28 GiB each'])
    assert.ok(t.includes(want), 'missing ' + want + ' in ' + t);
  assert.equal(L.$('#mcCpus').getAttribute('placeholder'), 'automatic: 18 of 24');
  assert.match(txt(c.querySelector('.mcctx pre')), /^The machine: Ubuntu/);
  assert.deepEqual(L.errors, []);
});

test('each control saves its setting at once; No limits hides the others', async () => {
  const L = await open(), posts = () => L.posts.filter(p => p.path === '/api/machine').map(p => p.body);
  const cpus = L.$('#mcCpus'); cpus.value = '8'; cpus.dispatchEvent(new FakeEvent('change', { bubbles: true })); await L.settle();
  assert.deepEqual(posts().at(-1), { cpus: 8 });
  assert.equal(L.$('#mcCpus').value, '8', 'the card shows what was saved');
  L.$('#mcCpus').value = ''; L.$('#mcCpus').dispatchEvent(new FakeEvent('change', { bubbles: true })); await L.settle();
  assert.deepEqual(posts().at(-1), { cpus: 0 }, 'empty is automatic');
  L.$('[data-seg="mcmem"][data-v="off"]').click(); await L.settle();
  assert.deepEqual(posts().at(-1), { memoryLimit: 'off' });
  L.$('[data-seg="mcprio"][data-v="normal"]').click(); await L.settle();
  assert.deepEqual(posts().at(-1), { priority: 'normal' });
  const un = L.$('#mcUnlimited'); un.checked = true; un.dispatchEvent(new FakeEvent('change', { bubbles: true })); await L.settle();
  assert.deepEqual(posts().at(-1), { unlimited: true });
  assert.equal(L.$('#mcCpus'), null, 'No limits leaves nothing else to set');
});
