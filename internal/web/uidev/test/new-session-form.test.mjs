// new-session-form.test.mjs: two rules of the New session dialog (87-ui-sheets.js), on the shipped page booted on the fake DOM of
// pagedom.mjs. The budget starts at off (no limit) and Start says so (budget 0: the server does not put its own cap on the session);
// a budget typed is sent as it is. The Agents section (#nsAgents) sends no policy while it uses your settings, a custom one when you
// make one, and an off one for no child agents. The pre-approved actions (--allow) cannot be changed in the modes that never ask (bypass, yolo): the field is disabled with its reason,
// the rules already chosen are kept for another mode, and none of them is sent or shown in the command line.
import test from 'node:test';
import assert from 'node:assert/strict';
import { boot, FakeEvent } from './pagedom.mjs';

/** The server's defaults that the dialog reads (the settings the terminal needs come from the server). */
const DEFAULTS = {};
async function open(seed, defaults) {
  const L = await boot({ route: (m, p) => (p === '/api/hello' ? { boot: 'b1', streamAfter: 7, server: { addr: '127.0.0.1:7777' }, tabs: [], active: '', ui: {}, defaults: Object.assign({}, DEFAULTS, defaults) } : undefined) });
  L.SL.ui.dialogs.newSession(Object.assign({ cwd: '/p/a' }, seed)); await L.settle(); L.advance(200); await L.settle();
  return L;
}
const spec = L => { const p = L.posts.filter(x => x.path === '/api/sessions'); return p.length ? p[p.length - 1].body : null; };
const start = async L => { L.$('#nsStart').click(); await L.settle(); L.advance(200); await L.settle(); };
const type = (L, sel, v) => { const i = L.$(sel); i.value = v; i.dispatchEvent(new FakeEvent('input', { bubbles: true })); };
const pickMode = async (L, m) => { L.$('[data-nsmode="' + m + '"]').click(); await L.settle(); };
const cli = L => L.$('#nsCli').textContent;

test('the budget starts at off and Start sends 0, which is no limit; a number typed is sent as it is', async () => {
  const L = await open();
  assert.equal(L.$('#nsBudget').value, 'off');
  await start(L);
  assert.equal(spec(L).budget, 0, 'off is said in the request: the server does not apply its own cap');
  const M = await open(); type(M, '#nsBudget', '20'); await M.settle(); await start(M);
  assert.equal(spec(M).budget, 20);
  const N = await open(); type(N, '#nsBudget', 'lots'); await start(N);
  assert.equal(spec(N), null, 'a budget that is not a number or off starts nothing');
  assert.match(N.$('#toasts').textContent, /a number of dollars, or off/);
});

test('the compaction share starts at the share a session takes anyway, and is in the command line and sent only when it differs', async () => {
  const L = await open({}, { compactAtDefault: 25 });
  assert.equal(L.$('#nsCompact').value, '25');
  assert.equal(L.$('#nsCompactOut').textContent, '25% · default');
  assert.doesNotMatch(cli(L), /--compact-at/);
  assert.equal(L.$('#nsCompactReset').hidden, true, 'nothing to go back to');
  type(L, '#nsCompact', '40'); await L.settle();
  assert.match(cli(L), / --compact-at 40( |$)/);
  assert.equal(L.$('#nsCompactOut').textContent, '40% · default 25%');
  assert.equal(L.$('#nsCompact').getAttribute('aria-valuetext'), '40% · default 25%', 'a screen reader hears what the slider means');
  assert.equal(L.$('#nsCompactReset').hidden, false);
  await start(L);
  assert.equal(spec(L).compactAt, 40);
  // moved back to the default, the share is the configuration's again: nothing is sent
  const M = await open({}, { compactAtDefault: 25 });
  type(M, '#nsCompact', '40'); type(M, '#nsCompact', '25'); await M.settle();
  assert.doesNotMatch(cli(M), /--compact-at/);
  await start(M);
  assert.equal('compactAt' in spec(M), false);
  // sleipnir web's --compact-at is where it starts, and it is sent (the session would take the configuration's without it); the
  // default button goes back to the configuration's
  const W = await open({}, { compactAt: 40, compactAtDefault: 30 });
  assert.equal(W.$('#nsCompact').value, '40');
  assert.match(cli(W), / --compact-at 40( |$)/);
  W.$('#nsCompactReset').click(); await W.settle();
  assert.equal(W.$('#nsCompact').value, '30');
  assert.equal(W.$('#nsCompactOut').textContent, '30% · default');
  assert.doesNotMatch(cli(W), /--compact-at/);
  await start(W);
  assert.equal('compactAt' in spec(W), false);
  // where the configuration's token limits apply, nothing is sent until a share is chosen
  const T = await open({}, { compactAtDefault: 0 });
  assert.equal(T.$('#nsCompactOut').textContent, 'token limits (default)');
  assert.doesNotMatch(cli(T), /--compact-at/);
  type(T, '#nsCompact', '25'); await T.settle();
  assert.match(cli(T), / --compact-at 25( |$)/);
  assert.equal(T.$('#nsCompactOut').textContent, '25% · default: token limits');
});

test('in bypass and yolo the allow rules cannot be changed, are not sent and are not in the command line; another mode gets them back', async () => {
  const L = await open({ rules: ['Bash(make:*)'] });
  assert.equal(L.$('#nsRuleSet').disabled, false);
  assert.equal(L.$('#nsRuleOff').hidden, true);
  assert.match(cli(L), /--allow 'Bash\(make:\*\)'|--allow Bash/, 'the rule is in the command line while it is used');
  for (const mode of ['bypass', 'yolo']) {
    await pickMode(L, mode);
    assert.equal(L.$('#nsRuleSet').disabled, true, mode + ': the fields are disabled');
    assert.equal(L.$('#nsRuleOff').hidden, false);
    assert.match(L.$('#nsRuleOff').textContent, /bypass and yolo never ask: the rules are not used here/);
    assert.doesNotMatch(cli(L), /--allow/);
    // a click that gets through anyway (a disabled button does not fire in a browser) changes nothing
    L.$('#nsRuleEx [data-ex="tests"]').click(); L.$('#nsRules [data-rr]').click(); await L.settle();
    assert.equal(L.doc.querySelectorAll('#nsRules .tag').length, 1, 'the rule kept is still the only one');
  }
  await pickMode(L, 'plan');
  assert.equal(L.$('#nsRuleSet').disabled, false);
  assert.equal(L.$('#nsRuleOff').hidden, true);
  assert.match(cli(L), /--allow/, 'the rules are back');
  await pickMode(L, 'yolo'); await start(L);
  assert.deepEqual([spec(L).mode, spec(L).rules], ['yolo', []]);
  const M = await open({ rules: ['tests'] }); await pickMode(M, 'plan'); await start(M);
  assert.deepEqual(spec(M).rules, ['tests'], 'in a mode that asks they are sent');
});

test('a rule typed and not added is not sent in bypass, where its field is disabled', async () => {
  const L = await open();
  type(L, '#nsRule', 'Bash(go test:*)'); await pickMode(L, 'bypass'); await start(L);
  assert.deepEqual(spec(L).rules, []);
});

test('what needs explaining has a ? beside it, and the explanation shows on hover, on focus and on a tap, and Escape hides it before it closes the dialog', async () => {
  const L = await open();
  const dots = L.doc.querySelectorAll('#overlayHost .qh');
  assert.ok(dots.length >= 14, dots.length + ' dots');
  for (const d of dots) {
    assert.equal(d.textContent, '?');
    assert.ok(d.getAttribute('aria-label'), 'a dot is named');
    assert.ok(d.getAttribute('data-help').length > 20, 'and explains');
  }
  const tip = () => L.$('#helpTip');
  assert.equal(tip().hidden, true, 'nothing shows until it is asked for');
  // no paragraph of explanation stands under a control any more
  assert.equal(L.doc.querySelectorAll('#overlayHost small.hint:not(#nsAgWhy)').length, 0, 'the Agents section\'s line says what its choice is, and nothing else stands under a control');
  const agents = L.$('.qh[aria-label="What is child agents?"]');
  agents.dispatchEvent(new FakeEvent('mouseover', { bubbles: true }));
  assert.equal(tip().hidden, false);
  assert.match(tip().innerHTML, /child agent/);
  assert.equal(agents.getAttribute('aria-describedby'), 'helpTip');
  agents.dispatchEvent(new FakeEvent('mouseout', { bubbles: true, relatedTarget: L.$('#nsName') }));
  assert.equal(tip().hidden, true, 'it goes when the pointer does');
  // the keyboard: focus shows it, Escape hides it and the dialog stays; the next Escape closes the dialog
  const budget = L.$('#nsBudget').parentNode.parentNode.querySelector('.qh');
  L.focus('.qh[aria-label="What is the budget?"]');
  assert.equal(tip().hidden, false); assert.match(tip().innerHTML, /stops when it has spent this many US dollars/);
  assert.equal(L.press('esc').defaultPrevented, true);
  assert.equal(tip().hidden, true); assert.equal(L.SL.ui.hasModal(), true);
  // a tap shows it, another hides it
  budget.dispatchEvent(new FakeEvent('click', { bubbles: true })); assert.equal(tip().hidden, false);
  budget.dispatchEvent(new FakeEvent('click', { bubbles: true })); assert.equal(tip().hidden, true);
  // the example rules and the suggested checks explain themselves the same way
  L.$('#nsRuleEx [data-ex="Bash(go test:*)"]').dispatchEvent(new FakeEvent('mouseover', { bubbles: true }));
  assert.match(tip().innerHTML, /go test, with any arguments/);
  // the popover goes with the dialog
  L.SL.ui.closeModal(); assert.equal(L.$('#helpTip'), null);
});

test('what the server sent into an explanation is text, never markup', async () => {
  const hostile = '<img src=x onerror=window.__pwn=1>';
  const L = await open({}, { testsPreset: hostile });
  L.$('#nsRuleEx [data-ex="tests"]').dispatchEvent(new FakeEvent('mouseover', { bubbles: true }));
  assert.equal(L.doc.querySelectorAll('#helpTip img').length, 0, 'no element came out of it');
  assert.match(L.$('#helpTip').textContent, /<img src=x onerror=window\.__pwn=1>/, 'it is shown as it was written');
});


test('an overlong first goal remains editable and sends no new-session request', async () => {
  const L = await open();
  const goal = 'x'.repeat(L.SL.goalMax() + 1);
  type(L, '#nsGoal', goal);
  await start(L);
  assert.equal(spec(L), null);
  assert.equal(L.$('#nsGoal').value, goal);
  assert.match(L.$('#toasts').textContent, /32,000/);
});


test('Agents: my settings send no policy; No child agents sends an off one', async () => {
  const L = await open();
  assert.ok(L.$('#nsAgents'), 'the dialog has an Agents section');
  assert.equal(L.$('[data-nsag="settings"]').getAttribute('aria-pressed'), 'true', 'it starts on your settings');
  await start(L);
  assert.equal('agents' in spec(L), false, 'the configuration\'s agents section decides');
  const M = await open();
  M.$('[data-nsag="off"]').click(); await M.settle();
  assert.equal(M.$('[data-nsag="off"]').getAttribute('aria-pressed'), 'true');
  await start(M);
  assert.deepEqual(spec(M).agents, { models: [], off: true });
});

test('Agents: a custom policy of the session is sent: its caps and its models per kind of work', async () => {
  const L = await open();
  L.$('[data-nsag="custom"]').click(); await L.settle();
  assert.equal(L.$('#nsAgCustom').hidden, false, 'the custom form shows');
  type(L, '#nsAgMax', '4'); type(L, '#nsAgDepth', '2'); await L.settle();
  L.$('#nsAgAdd').click(); await L.settle();
  const row = L.$('#nsAgRows .agm-row'); assert.ok(row, 'a model row');
  const m = row.querySelector('.agm-model'); m.value = 'anthropic/haiku'; m.dispatchEvent(new FakeEvent('input', { bubbles: true }));
  const k = L.$('#nsAgRows .agm-row [data-agk="test"]'); k.checked = true; k.dispatchEvent(new FakeEvent('change', { bubbles: true }));
  await L.settle();
  assert.match(cli(L), /--agents-max 4/); assert.match(cli(L), /--agents-depth 2/); assert.match(cli(L), /--agent-model anthropic\/haiku=test/);
  await start(L);
  assert.deepEqual(spec(L).agents, { models: [{ model: 'anthropic/haiku', work: ['test'] }], maxConcurrent: 4, maxDepth: 2 });
  assert.equal(L.doc.querySelectorAll('#overlayHost [data-k="swarm"], #overlayHost [data-seg="isolation"]').length, 0, 'no team fields are left');
});

test('Agents: the review mode of a custom policy goes into the policy and the command line; the default cross-family into neither', async () => {
  const L = await open();
  L.$('[data-nsag="custom"]').click(); await L.settle();
  assert.equal(L.$('[data-seg="review"][data-v="cross-family"]').getAttribute('aria-pressed'), 'true', 'cross-family is the default');
  assert.doesNotMatch(cli(L), /--review/);
  L.$('[data-seg="review"][data-v="off"]').click(); await L.settle();
  assert.match(cli(L), /--review off/);
  await start(L);
  assert.equal(spec(L).agents.review, 'off');
});

test('Publishing: the git mode starts at the server default and is sent, with --git in the command line, only when it differs', async () => {
  const L = await open({}, { git: 'local' });
  assert.equal(L.$('[data-seg="git"][data-v="local"]').getAttribute('aria-pressed'), 'true', 'Local is the default');
  assert.doesNotMatch(cli(L), /--git/);
  L.$('[data-seg="git"][data-v="fork"]').click(); await L.settle();
  assert.match(cli(L), /--git fork/);
  await start(L);
  assert.equal(spec(L).git, 'fork');
  const M = await open({}, { git: 'github' });
  assert.equal(M.$('[data-seg="git"][data-v="github"]').getAttribute('aria-pressed'), 'true', 'the configuration\'s mode is where it starts');
  await start(M);
  assert.equal(spec(M).git, undefined, 'the default is not sent');
});

test('Cancel closes the dialog, as the close button in its header does', async () => {
  const L = await open();
  assert.equal(L.SL.ui.hasModal(), true);
  const cancel = L.doc.querySelectorAll('.nsfoot [data-close]').find(b => b.textContent === 'Cancel');
  assert.ok(cancel, 'the dialog has a Cancel button');
  cancel.click(); await L.settle();
  assert.equal(L.SL.ui.hasModal(), false, 'Cancel closed the dialog');
  assert.equal(spec(L), null, 'and started nothing');
  // any dialog: every element marked data-close closes it, not only the first one
  L.SL.ui.modal({ title: 'Two ways out', body: '<button type="button" id="one" data-close>Cancel</button><button type="button" id="two" data-close>Not now</button>' });
  L.$('#two').click(); await L.settle();
  assert.equal(L.SL.ui.hasModal(), false, 'a second data-close element closed it too');
});

test('a Start pressed and then cancelled before the folder check answers starts nothing', async () => {
  const L = await open();
  L.$('#nsStart').click();   /* the folder check is in flight */
  L.doc.querySelectorAll('.nsfoot [data-close]').find(b => b.textContent === 'Cancel').click();
  await L.settle(); L.advance(200); await L.settle();
  assert.equal(spec(L), null, 'no session was started after Cancel');
});

test('closing a dialog that is gone leaves the one opened since alone', async () => {
  const L = await open();
  const first = L.SL.ui.modal({ title: 'First', body: '<p>first</p>' });
  first.close();
  L.SL.ui.modal({ title: 'Second', body: '<p id="second">second</p>' });
  first.close();   /* a late answer of the first dialog's request */
  assert.equal(L.SL.ui.hasModal(), true, 'the second dialog is still open');
  assert.ok(L.$('#second'));
});

test('the reranker is offered in the New session dialog: the models of the reranking providers, sent as roleModels.reranker and in the command line, with an explanation when none is available', async () => {
  const modelsRoute = rerankers => (m, p) => {
    if (p === '/api/hello') return { boot: 'b1', streamAfter: 7, server: { addr: '127.0.0.1:7777' }, tabs: [], active: '', ui: {}, defaults: Object.assign({}, DEFAULTS) };
    if (p === '/api/models') return { models: [{ ref: 'm', ctx: 1, in: 1, out: 2, cached: 0.1 }], favs: [], roles: [], roleOrder: [], roleModels: {}, embedders: [], rerankers: rerankers };
  };
  // with a reranking model: it is offered, choosing it fills the role and the command line, and Start sends it
  const L = await boot({ route: modelsRoute(['acme/rerank-v2']) });
  L.SL.ui.dialogs.newSession({ cwd: '/p/a' }); await L.settle(); L.advance(200); await L.settle();
  const sel = L.$('#nsReranker');
  assert.ok(sel, 'the reranker select is in the dialog');
  assert.match(sel.innerHTML, /value="acme\/rerank-v2"/, 'the reranking model is offered: ' + sel.innerHTML);
  assert.match(sel.innerHTML, /<option value(="")? selected>none<\/option>/, "none (left on the session's model) is offered");
  sel.value = 'acme/rerank-v2'; sel.dispatchEvent(new FakeEvent('change', { bubbles: true })); await L.settle();
  assert.match(cli(L), /--role-model reranker=acme\/rerank-v2( |$)/, 'the choice is in the command line');
  await start(L);
  assert.equal(spec(L).roleModels.reranker, 'acme/rerank-v2');
  // without one: the blank option stays and the dialog says none is available
  const N = await boot({ route: modelsRoute([]) });
  N.SL.ui.dialogs.newSession({ cwd: '/p/a' }); await N.settle(); N.advance(200); await N.settle();
  const nsel = N.$('#nsReranker');
  assert.ok(nsel, 'the reranker select is in the dialog even with nothing to offer');
  assert.match(nsel.parentElement.textContent, /No reranking model is available/, 'the dialog explains the blank');
  await start(N);
  assert.equal('reranker' in (spec(N).roleModels || {}), false, 'nothing is sent while none is chosen');
});

test('the "no reranking model" notice follows the catalogue: a dialog opened before the models arrive shows the notice, and the options and the notice update when the catalogue does', async () => {
  let rerankers = [];
  const L = await boot({ route: (m, p) => {
    if (p === '/api/hello') return { boot: 'b1', streamAfter: 7, server: { addr: '127.0.0.1:7777' }, tabs: [], active: '', ui: {}, defaults: Object.assign({}, DEFAULTS) };
    if (p === '/api/models') return { models: [{ ref: 'm', ctx: 1, in: 1, out: 2, cached: 0.1 }], favs: [], roles: [], roleOrder: [], roleModels: {}, embedders: [], rerankers: rerankers };
  } });
  L.SL.ui.dialogs.newSession({ cwd: '/p/a' }); await L.settle(); L.advance(200); await L.settle();
  assert.match(L.$('#nsRerankerWhy').textContent, /No reranking model is available/, 'the notice shows while the catalogue holds none');
  rerankers = ['acme/rerank-v2'];
  await L.SL.data.load('models', { force: true }); await L.settle();
  assert.equal(L.$('#nsRerankerWhy').textContent, '', 'the notice clears when the catalogue brings a reranking model');
  assert.match(L.$('#nsReranker').innerHTML, /value="acme\/rerank-v2"/, 'the reranking model is offered after the refresh');
  // an empty catalogue keeps the notice: it is shown whenever the list is empty, not only at open
  rerankers = [];
  await L.SL.data.load('models', { force: true }); await L.settle();
  assert.match(L.$('#nsRerankerWhy').textContent, /No reranking model is available/, 'the notice is back when the catalogue empties');
});
