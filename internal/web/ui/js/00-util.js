/* 00-util.js: helpers shared by every module (SL.u). No state; no DOM side effects but the element morph() is asked to update. */
(function (SL) {
  'use strict';
  const NSV = 'http://www.w3.org/2000/svg';
  const $ = (s, r) => (r || document).querySelector(s);
  const $$ = (s, r) => Array.prototype.slice.call((r || document).querySelectorAll(s));
  /** HTML-escape a value: everything that came from a tool, a file, a mail or the model is data and goes through here. */
  const esc = s => String(s == null ? '' : s).replace(/[&<>"']/g, c => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' }[c]));
  /** A count with a unit, as the terminal writes token counts (widget.Tokens): "812", "1.2k", "999.9k", "1.2M", "3.4B". Above 999 it
   *  always has one decimal, so a column of counts keeps its shape, and it rounds to the unit shown with the carry (999,960 is "1.0M"). */
  const fmtK = n => {
    let v = Math.round(Number(n) || 0);
    if (v < 0) return '-' + fmtK(-v);
    if (v < 1000) return String(v);
    for (const [div, unit] of [[1e3, 'k'], [1e6, 'M'], [1e9, 'B']]) {
      const tenths = Math.floor((v + div / 20) / (div / 10));
      if (tenths < 10000 || unit === 'B') return Math.floor(tenths / 10) + '.' + (tenths % 10) + unit;
    }
    return String(v);
  };
  const fmtN = n => Math.round(n).toLocaleString('en-US');
  /** An effort estimate in hours as the plan writes it (internal/plan FormatHours): "45m", "3h", "1.5h". */
  const fmtHours = h => { h = Number(h) || 0; return h < 1 ? Math.max(1, Math.round(h * 60)) + 'm' : String(Math.round(h * 10) / 10) + 'h'; };
  const fmtUsd = (n, d) => '$' + n.toFixed(d == null ? (n < .1 ? 4 : 2) : d);
  /** Usage a subscription plan covered (a ChatGPT sign-in) bills nothing per token: its figure is shown at the API list price, with a '≈'
   *  and the plan tag, and PLAN_HELP is what the tag says (the terminal's state.PlanHelp, word for word). */
  const PLAN_HELP = 'at API list price; billed to your ChatGPT plan';
  /** The figure a cost record ({cost, list, plan}: calc.agent, calc.totals, a recorded session) is shown at: what was billed, plus what
   *  a plan covered at the API list price. */
  const spendOf = c => (Number(c.cost) || 0) + (c.plan ? Number(c.list) || 0 : 0);
  /** spendOf as text: fmtUsd, with a leading '≈' for a figure that includes what a plan covered. A plan's figure under a cent has four
   *  decimals whatever d asks (as the terminal's widget.USD writes it): a plan's usage is often that small, and '≈$0.00' would read as
   *  nothing. */
  const fmtSpend = (c, d) => { const n = spendOf(c); return c.plan ? '≈' + fmtUsd(n, n > 0 && n < 0.01 ? 4 : d) : fmtUsd(n, d); };
  /** The plan tag beside a figure that includes what a plan covered (markup; '' for any other figure). */
  const planTag = c => c && c.plan ? ' <span class="plantag" title="' + PLAN_HELP + '">plan</span>' : '';
  /** Whether a cost record is all a plan's: plan usage and nothing billed, so that no budget is touched at all. A session that mixes the
   *  two has billed spend, which its budget counts. */
  const planOnly = c => !!(c && c.plan) && !(Number(c.cost) > 0);
  /** How full a budget gauge is, in percent: what was billed against the budget. A plan's usage never fills it. */
  const budgetPct = (c, budget) => budget > 0 ? Math.min(100, (Number(c.cost) || 0) / budget * 100) : 0;
  /** A line split into words the way a shell would, for the quotes only (cmd/sleipnir splitArgs): words are separated by spaces, "double"
   *  and 'single' quotes keep theirs together, and there is no other syntax (no variables, no escapes, no operators). */
  const splitArgs = line => {
    const out = []; let cur = '', quote = '', started = false;
    for (const ch of String(line == null ? '' : line)) {
      if (quote) { if (ch === quote) quote = ''; else cur += ch; }
      else if (ch === '"' || ch === "'") { quote = ch; started = true; }
      else if (ch === ' ' || ch === '\t') { if (started) { out.push(cur); cur = ''; started = false; } }
      else { cur += ch; started = true; }
    }
    if (started) out.push(cur);
    return out;
  };
  const fmtMs = ms => ms < 1000 ? Math.round(ms) + 'ms' : (ms / 1000).toFixed(1) + 's';
  const pct = (a, b) => b > 0 ? Math.round(100 * a / b) : 0;
  /** m:ss from seconds, rounding up (a countdown shows 0:25 for 24.3 s). */
  const clock = s => { s = Math.max(0, Math.ceil(s - 1e-6)); return Math.floor(s / 60) + ':' + String(s % 60).padStart(2, '0'); };
  /** mm:ss elapsed. */
  const mmss = s => { s = Math.max(0, Math.floor(s)); return String(Math.floor(s / 60)).padStart(2, '0') + ':' + String(s % 60).padStart(2, '0'); };
  /** hh:mm:ss time of day for a session second `t`, given the session's start in seconds since midnight. */
  const tod = (t0, t) => { const s = Math.floor(t0 + t); return String(Math.floor(s / 3600) % 24).padStart(2, '0') + ':' + String(Math.floor(s / 60) % 60).padStart(2, '0') + ':' + String(s % 60).padStart(2, '0'); };
  const dur = s => s < 90 ? Math.round(s) + 's' : s < 5400 ? Math.floor(s / 60) + 'm ' + String(Math.round(s % 60)).padStart(2, '0') + 's' : Math.floor(s / 3600) + 'h ' + String(Math.floor(s / 60) % 60).padStart(2, '0') + 'm';
  const clamp = (x, a, b) => x < a ? a : x > b ? b : x;
  const hitCls = p => p >= 90 ? 'hit-hi' : p >= 70 ? 'hit-mid' : 'hit-lo';
  /** Create an element: mk('div', {class:'x'}, '<b>html</b>'). */
  const mk = (tag, attrs, html) => { const e = document.createElement(tag); for (const k in (attrs || {})) e.setAttribute(k, attrs[k]); if (html != null) e.innerHTML = html; return e; };
  /** Create an SVG element under `parent`. */
  const sv = (tag, attrs, parent, text) => { const e = document.createElementNS(NSV, tag); for (const k in (attrs || {})) e.setAttribute(k, attrs[k]); if (text != null) e.textContent = text; if (parent) parent.appendChild(e); return e; };
  /** html string -> first element (used by the transcript to build rows). */
  const frag = html => { const t = document.createElement('template'); t.innerHTML = html.trim(); return t.content.firstElementChild; };
  /** Deterministic PRNG (mulberry32): the same seed always gives the same sequence. */
  const rng = seed => { let a = seed >>> 0; return () => { a = (a + 0x6D2B79F5) >>> 0; let t = a; t = Math.imul(t ^ (t >>> 15), t | 1); t ^= t + Math.imul(t ^ (t >>> 7), t | 61); return ((t ^ (t >>> 14)) >>> 0) / 4294967296; }; };
  const hash = s => { let h = 2166136261; for (let i = 0; i < s.length; i++) { h ^= s.charCodeAt(i); h = Math.imul(h, 16777619); } return h >>> 0; };
  let _uid = 0;
  const uid = p => (p || 'u') + (++_uid).toString(36);
  const deepCopy = o => o == null ? o : JSON.parse(JSON.stringify(o));
  /** Binary search: first index whose item.t > t (items sorted by t). */
  const upperBound = (arr, t) => { let lo = 0, hi = arr.length; while (lo < hi) { const m = (lo + hi) >> 1; if (arr[m].t <= t) lo = m + 1; else hi = m; } return lo; };
  /** Pub/sub used inside the engine. Returns an unsubscribe function. */
  const makeBus = () => { const subs = {}; return { on(topic, fn) { (subs[topic] = subs[topic] || new Set()).add(fn); return () => subs[topic] && subs[topic].delete(fn); }, emit(topic, a, b) { const s = subs[topic]; if (s) Array.from(s).forEach(fn => { try { fn(a, b); } catch (e) { console.error(e); } }); }, count() { return Object.keys(subs).reduce((n, k) => n + subs[k].size, 0); } }; };
  /** Copy text to the clipboard; the promise rejection is swallowed (the page may not be allowed). */
  /** Copies txt to the clipboard; resolves whether it worked. Where the clipboard API is missing or refused (a page that is not a secure
   *  context, an older browser), the text is selected in a hidden field and copied with the browser's copy command instead. */
  const copy = txt => {
    const old = () => {
      try {
        const ta = document.createElement('textarea'); ta.value = txt; ta.setAttribute('readonly', ''); ta.style.position = 'fixed'; ta.style.opacity = '0';
        document.body.appendChild(ta); ta.select(); const ok = document.execCommand('copy'); ta.remove(); return !!ok;
      } catch (e) { return false; }
    };
    try { return navigator.clipboard.writeText(txt).then(() => true, () => old()); } catch (e) { return Promise.resolve(old()); }
  };
  /** The string with its first letter in upper case. */
  const ucfirst = s => s ? s[0].toUpperCase() + s.slice(1) : s;
  /**
   * Ids the server names (agents, tasks, roles) become object keys, data-* attributes, CSS variable names and words of markup. A plain
   * id is 1 to 64 letters, digits, `.`, `_`, `:` or `-` and is not a name every object already has (`constructor`); anything else is
   * BAD_ID, one placeholder that is safe everywhere. okId tells, safeId replaces (an absent value stays absent).
   */
  const ID_RE = /^[A-Za-z0-9._:-]{1,64}$/, BAD_ID = 'invalid-id';
  const okId = x => typeof x === 'string' && ID_RE.test(x) && !(x in Object.prototype);
  const safeId = x => x == null || x === '' ? x : okId(x) ? x : BAD_ID;
  /** The value of key k of a lookup table only when the table itself has it (never what every object inherits). */
  const own = (o, k) => o != null && Object.prototype.hasOwnProperty.call(o, k) ? o[k] : undefined;
  /** The first line of s, at most n characters, with … when anything was left out: for a toast or a one-line summary. */
  const clip1 = (s, n) => { s = String(s == null ? '' : s); const nl = s.indexOf('\n'), one = nl >= 0 ? s.slice(0, nl) : s; return one.length > n ? one.slice(0, n) + '…' : one + (nl >= 0 ? ' …' : ''); };
  /** The colour of an agent: the accent for the main agent, one of eight hues for a child (from its id, so it keeps it), the text colour for the person. */
  const agCol = id => { if (id === 'you') return 'var(--fg)'; if (id === 'main' || id === 'mgr') return 'var(--accent)'; if (typeof id !== 'string' || !/^[A-Za-z0-9_.-]{1,64}$/.test(id)) return 'var(--dim)'; let h = 0; for (let i = 0; i < id.length; i++) h = (h * 31 + id.charCodeAt(i)) >>> 0; return 'var(--h' + (h % 8) + ')'; };
  /** Is this key event part of an input method's composition (a CJK candidate being chosen)? Its Enter picks a candidate: it never
   *  sends, submits or runs a shortcut. */
  const composing = e => !!e && (e.isComposing === true || e.keyCode === 229);
  /** Make el's children match html without throwing away what did not change, for a view that repaints on a timer. A node the new
   *  markup keeps (the same tag at the same place, or the same data-key anywhere among its siblings) stays the same node, with its
   *  attributes and text brought up to date: nothing flashes, and an open fold, a focused field, a scrolled box, a hover and a selection
   *  survive the refresh. What the person sets stays theirs once the element exists: a <details>' open state, and the value of a
   *  field. An element marked data-morph-own is filled by another painter: it is kept, and what is inside it is left alone. */
  const keyOf = n => (n.nodeType === 1 ? n.getAttribute('data-key') : null);
  const sameNode = (a, b) => a.nodeType === b.nodeType && (a.nodeType !== 1 || (a.localName === b.localName && keyOf(a) === keyOf(b)));
  function morphKids(dst, src) {
    const want = Array.prototype.slice.call(src.childNodes), keyed = new Map();
    Array.prototype.forEach.call(dst.childNodes, n => { const k = keyOf(n); if (k != null) keyed.set(k, n); });
    want.forEach((w, i) => {
      const cur = dst.childNodes[i] || null, k = keyOf(w);
      const have = k != null ? (keyed.has(k) && sameNode(keyed.get(k), w) ? keyed.get(k) : null) : (cur && sameNode(cur, w) ? cur : null);
      if (!have) { dst.insertBefore(w, cur); return; }
      if (have !== cur) dst.insertBefore(have, cur);
      morphNode(have, w);
    });
    while (dst.childNodes.length > want.length) dst.removeChild(dst.childNodes[want.length]);
  }
  function morphNode(a, w) {
    if (a.nodeType !== 1) { if (a.data !== w.data) a.data = w.data; return; }
    if (a.hasAttribute('data-morph-own')) return;
    const mine = n => (n === 'open' && a.localName === 'details') || (n === 'value' && /^(input|textarea|select)$/.test(a.localName));
    a.getAttributeNames().forEach(n => { if (!w.hasAttribute(n) && !mine(n)) a.removeAttribute(n); });
    w.getAttributeNames().forEach(n => { const v = w.getAttribute(n); if (a.getAttribute(n) !== v && !mine(n)) a.setAttribute(n, v); });
    morphKids(a, w);
  }
  function morph(el, html) {
    const t = document.createElement('template'); t.innerHTML = html;
    morphKids(el, t.content);
  }
  /** GitHub access (--git, permissions.git: local, fork, github): what a session's agents may publish to a code host, named for a person. */
  const GIT_MODES = [['local', 'Off'], ['fork', 'Fork only'], ['github', 'Full']];
  /** What each level of GitHub access lets the agents do, in a line. */
  const GIT_WORDS = {
    local: 'nothing leaves this computer: the agents commit here, push nothing and open no pull request or issue',
    fork: 'the agents may push branches to your own fork on GitHub, and open no pull request or issue',
    github: 'the agents may push, open pull requests and issues, and comment, as the permission mode allows; Auto-fix CI and Auto-merge need it',
  };
  /** The level of GitHub access a mode gives, for a sentence ("Off"); a value it does not know is shown as it is. */
  const gitName = mode => (GIT_MODES.find(([v]) => v === mode) || [mode, mode])[1];
  /** An age in seconds as a list shows it, as the terminal's session lists do (sleipnir sessions prune): 5m, 30h, 12d, 4mo. */
  const fmtAge = sec => { const s = Math.max(0, Number(sec) || 0); return s < 3600 ? Math.floor(s / 60) + 'm' : s < 172800 ? Math.floor(s / 3600) + 'h' : s < 7776000 ? Math.floor(s / 86400) + 'd' : Math.floor(s / 2592000) + 'mo'; };
  /** How long a turn took, from whole seconds, as the terminal's chat says it under a turn (widget.Elapsed): "4s", "2m05s", "1h03m". */
  const elapsed = s => { s = Math.max(0, Math.round(s)); if (s < 60) return s + 's'; if (s < 3600) return Math.floor(s / 60) + 'm' + String(s % 60).padStart(2, '0') + 's'; const m = Math.round(s / 60); return Math.floor(m / 60) + 'h' + String(m % 60).padStart(2, '0') + 'm'; };
  /* ---------- model lists: grouped by provider, Heimdallm's first ---------- */
  /** The provider of a model reference: the catalogue's, else what comes before its first "/" ('' for a bare name). */
  const providerOf = ref => { const m = ((SL.D || {}).models || []).find(x => x.ref === ref); return m && m.provider ? m.provider : ref.indexOf('/') > 0 ? ref.slice(0, ref.indexOf('/')) : ''; };
  /** A provider's name as Settings › Connections shows it. */
  const providerName = id => { const p = ((SL.D || {}).providers || []).find(x => x.id === id); return p && p.name ? p.name : id || 'Other'; };
  /**
   * The options of a model select: refs (in the server's order, catalog.MenuLess) in one group per provider, Heimdallm's first, each
   * model named by its own name (shortName; the group says the provider, its title has the whole reference) and a favorite starred.
   * cur is chosen; one the list does not have comes first, by its whole reference. o.blank names a first option of value '' (chosen
   * when cur is empty); o.none is a disabled line for an empty list.
   */
  /**
   * A model's own name, as a menu shows it: the last part of its reference ("heimdallm/qwen/qwen3.8-flash" is "qwen3.8-flash"), so
   * a gateway's family does not repeat in every row. When another of peers (the refs listed beside it; by default the catalogue's
   * models of the same provider) has the same last part, the name keeps what tells them apart: the reference without its provider.
   */
  const shortName = (ref, peers) => {
    ref = String(ref || ''); const last = ref.slice(ref.lastIndexOf('/') + 1), p = providerOf(ref);
    if (peers == null) peers = ((SL.D || {}).models || []).map(x => x.ref).filter(x => providerOf(x) === p);
    if (!(peers || []).some(x => x !== ref && x.slice(x.lastIndexOf('/') + 1) === last)) return last || ref;
    return p && ref.startsWith(p + '/') ? ref.slice(p.length + 1) : ref;
  };
  const modelOptions = function (refs, cur, o) {
    o = o || {}; refs = refs || [];
    const favs = SL.G && SL.G.favs && typeof SL.G.favs.has === 'function' ? SL.G.favs : new Set(), groups = new Map();
    refs.forEach(r => { const p = providerOf(r); if (!groups.has(p)) groups.set(p, []); groups.get(p).push(r); });
    const keys = [...groups.keys()].sort((a, b) => (b === 'heimdallm') - (a === 'heimdallm'));
    const opt = (r, p) => '<option value="' + esc(r) + '" title="' + esc(r) + '"' + (r === cur ? ' selected' : '') + '>' + (favs.has(r) ? '★ ' : '') + esc(shortName(r, groups.get(p))) + '</option>';
    return (o.blank != null ? '<option value=""' + (cur ? '' : ' selected') + '>' + esc(o.blank) + '</option>' : '') +
      (cur && refs.indexOf(cur) < 0 ? '<option value="' + esc(cur) + '" selected>' + esc(cur) + '</option>' : '') +
      (!refs.length && o.none ? '<option disabled>' + esc(o.none) + '</option>' : '') +
      keys.map(p => '<optgroup label="' + esc(providerName(p)) + '">' + groups.get(p).map(r => opt(r, p)).join('') + '</optgroup>').join('');
  };
  SL.u = { GIT_MODES, GIT_WORDS, gitName, elapsed, fmtAge, morph, composing, agCol, okId, safeId, BAD_ID, own, clip1, NSV, $, $$, esc, fmtK, fmtN, fmtHours, fmtUsd, PLAN_HELP, spendOf, fmtSpend, planTag, planOnly, budgetPct, fmtMs, splitArgs, pct, clock, mmss, tod, dur, clamp, hitCls, mk, sv, frag, rng, hash, uid, deepCopy, upperBound, makeBus, copy, ucfirst, modelOptions, shortName };
  SL.bus = makeBus();
})(SL);
