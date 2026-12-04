// Agents: the main agent and the child agents it and its children started, the
// spawns and the merges of the children's worktrees, next to what the request
// stream says about concurrency.

import { h, mount, tok, usd, pct, int, timeOfDay } from '../lib.js';
import { nav, memo } from '../state.js';
import { sparkline, bars } from '../charts.js';

const STATE_LABEL = { running: 'running', waiting: 'waiting', idle: 'idle', done: 'done', failed: 'failed' };

export function create() {
  const el = h('div', { class: 'stack-v' });
  const agentsBox = h('div'), activityBox = h('div'), concBox = h('div'), spawnBox = h('div'), mergeBox = h('div');
  el.append(
    card('Agents', 'click one to open its timeline', agentsBox),
    h('div', { class: 'grid g2' }, card('Activity per minute', 'each bar is one minute of the session', activityBox), card('Concurrency', 'requests the agents had in flight', concBox)),
    h('div', { class: 'grid g2' }, card('Spawns', 'newest first', spawnBox), card('Merges', 'a child’s worktree merged into its parent’s directory, newest first', mergeBox)));

  function card(title, sub, body) {
    return h('div', { class: 'card' }, h('div', { class: 'card-h' }, h('h2', null, title), sub ? h('span', { class: 'sub' }, sub) : null), h('div', { class: 'card-b' }, body));
  }

  async function update() {
    let d;
    try { d = await memo('tree', 'tree'); } catch { return; }
    renderAgents(d);
    renderActivity(d);
    renderConcurrency(d);
    renderSpawns(d);
    renderMerges(d);
  }

  // Each agent's depth in the tree, for ordering: the main agent first, then each child after its parent.
  function treeOrder(agents) {
    const byParent = new Map();
    for (const a of agents) { const p = a.parent || ''; if (!byParent.has(p)) byParent.set(p, []); byParent.get(p).push(a); }
    const ids = new Set(agents.map(a => a.id));
    const out = [], seen = new Set();
    const walk = (a, depth) => {
      if (seen.has(a.id)) return;
      seen.add(a.id); out.push({ a, depth });
      for (const c of byParent.get(a.id) || []) walk(c, depth + 1);
    };
    for (const a of agents) if (!a.parent || !ids.has(a.parent)) walk(a, 0);
    return out;
  }

  function renderAgents(d) {
    if (!d.agents.length) { mount(agentsBox, h('div', { class: 'empty' }, 'No agents yet.')); return; }
    mount(agentsBox, h('div', { class: 'agents' }, ...treeOrder(d.agents).map(({ a, depth }) =>
      h('button', { class: 'agent', type: 'button', title: a.parent ? 'started by ' + a.parent : '', on: { click: () => nav({ view: 'timeline', agent: a.id, req: '' }) } },
        h('div', { class: 'h' }, h('span', { class: 'dot ' + a.state, title: STATE_LABEL[a.state] || a.state }), h('b', { class: 'ell' }, (depth ? '\u21b3 ' : '') + a.id),
          h('span', { class: 'chip' }, a.work || a.role || 'agent'), h('span', { class: 'grow' }), h('span', { class: 'muted' }, STATE_LABEL[a.state] || a.state)),
        h('div', { class: 'line ell', title: a.line || '' }, a.line || (a.parent ? 'child of ' + a.parent : '') || h('span', { class: 'muted' }, ' ')),
        a.spark_ctx && a.spark_ctx.length > 1 ? sparkline(a.spark_ctx, { w: 220, hgt: 26, title: 'context size' }) : h('div', { css: { height: '26px' } }),
        h('div', { class: 'm' },
          h('div', null, h('span', null, 'context'), tok(a.context)), h('div', null, h('span', null, 'hit ratio'), a.main ? pct(a.hit_ratio) : '–'), h('div', null, h('span', null, 'cost'), usd(a.cost_usd)),
          h('div', null, h('span', null, 'requests'), int(a.requests)), h('div', null, h('span', null, 'tool calls'), int(a.tool_calls) + (a.tool_errors ? ' (' + a.tool_errors + ' err)' : '')),
          h('div', null, h('span', null, 'compactions'), int(a.compactions) + (a.anomalies ? ' · ▲' + a.anomalies : '')))))));
  }

  function renderActivity(d) {
    const mins = d.minutes;
    if (!mins.length) { mount(activityBox, h('div', { class: 'empty' }, 'No activity yet.')); return; }
    // Fill gaps so silence is visible as silence.
    const t0 = mins[0].t, t1 = mins[mins.length - 1].t;
    const by = new Map(mins.map(m => [m.t, m]));
    const filled = [];
    for (let t = t0; t <= t1 && filled.length < 720; t += 60000) filled.push(by.get(t) || { t, spawns: 0, merges: 0, requests: 0 });
    const labels = filled.map(m => timeOfDay(m.t));
    const row = (name, key, sub) => {
      const vals = filled.map(m => m[key] || 0);
      const total = vals.reduce((a, b) => a + b, 0);
      return h('div', { class: 'rowspark' }, h('div', null, h('b', null, name), h('div', { class: 'sub muted' }, sub || '')), bars(vals, labels), h('div', { class: 'tot' }, h('b', null, int(total)), h('div', { class: 'sub muted' }, 'peak ' + int(Math.max(0, ...vals)))));
    };
    mount(activityBox,
      row('Model requests', 'requests', 'all agents'), row('Spawns', 'spawns', 'child agents started'), row('Merges', 'merges', 'worktrees merged'),
      h('div', { class: 'note' }, `${filled.length} minute${filled.length === 1 ? '' : 's'}, from ${timeOfDay(t0)} to ${timeOfDay(t1)}.`));
  }

  function renderConcurrency(d) {
    const c = d.concurrency;
    const tile = (k, v, sub) => h('div', { class: 'tile' }, h('div', { class: 'lbl' }, k), h('div', { class: 'val' }, v), sub ? h('div', { class: 'sub' }, sub) : null);
    const errs = Object.entries(c.errors || {}).map(([k, v]) => k + ' ×' + v).join(', ');
    mount(concBox,
      h('div', { class: 'tiles', css: { gridTemplateColumns: 'repeat(2, 1fr)' } },
        tile('Peak in flight', int(c.peak_in_flight), 'requests at once'), tile('Peak requests / min', int(c.peak_rpm), 'average ' + c.avg_rpm.toFixed(1)),
        tile('Retries', int(c.retries), c.rate_limited ? c.rate_limited + ' rate-limited (429)' : 'none rate-limited'), tile('Requests', int(c.requests), errs || 'no provider errors')),
      h('div', { class: 'note' }, h('p', null, 'In-flight requests are counted from request and response events, requests per minute from request times.')));
  }

  function renderSpawns(d) {
    if (!d.spawns.length) { mount(spawnBox, h('div', { class: 'empty' }, h('strong', null, 'No child agents'), 'No agent in this log started a child.')); return; }
    mount(spawnBox, h('div', { class: 'tblwrap' }, h('table', { class: 'tbl' },
      h('thead', null, h('tr', null, ['Time', 'Agent', 'Work', 'Parent', 'Model', 'Isolation'].map(t => h('th', null, t)))),
      h('tbody', null, ...d.spawns.slice(0, 40).map(s => h('tr', { class: 'clickable', on: { click: () => nav({ view: 'timeline', agent: s.id, req: '' }) } },
        h('td', { class: 'num' }, timeOfDay(s.t)), h('td', { title: s.name || '' }, h('b', null, s.id)), h('td', null, s.work || ''), h('td', null, s.parent || '–'), h('td', { class: 'mono' }, s.model || ''), h('td', null, s.isolation || '')))))));
  }

  function renderMerges(d) {
    const t = d.totals;
    if (!d.merges.length) {
      mount(mergeBox, h('div', { class: 'empty' }, h('strong', null, 'No merges'), t.worktrees ? t.worktrees + ' worktree' + (t.worktrees === 1 ? '' : 's') + ' made, none merged yet.' : 'No child in this log had a worktree of its own.'));
      return;
    }
    const files = m => m.error ? m.error : (m.conflicts || []).length ? 'conflict: ' + m.conflicts.slice(0, 3).join(', ') + (m.conflicts.length > 3 ? '…' : '') :
      (m.applied || []).length ? m.applied.length + ' file' + (m.applied.length === 1 ? '' : 's') + ': ' + m.applied.slice(0, 3).join(', ') + (m.applied.length > 3 ? '…' : '') : 'no file changes';
    mount(mergeBox,
      h('div', { class: 'row' }, h('span', { class: 'chip' }, t.worktrees + ' worktrees'), h('span', { class: 'chip' }, t.merges + ' merged'), t.conflicts ? h('span', { class: 'chip warn' }, t.conflicts + ' conflicted') : null),
      h('div', { class: 'tblwrap', css: { marginTop: '8px' } }, h('table', { class: 'tbl' },
        h('thead', null, h('tr', null, ['Time', 'Agent', 'Into', 'Files'].map(t => h('th', null, t)))),
        h('tbody', null, ...d.merges.slice(0, 40).map(m => h('tr', null, h('td', { class: 'num' }, timeOfDay(m.t)), h('td', null, h('b', null, m.agent)), h('td', null, m.into || ''),
          h('td', { title: (m.conflicts || m.applied || []).join(', ') }, m.error || (m.conflicts || []).length ? h('span', { class: 'chip warn' }, files(m)) : files(m))))))));
  }

  return { el, update, destroy() {} };
}
