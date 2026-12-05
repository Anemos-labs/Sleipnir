/* 84c-ui-outage.js: SL.ui.outage, the model's provider not answering. While an agent's request is being sent again because its
 * provider is down, overloaded, rate limiting or silent (the state event's `down`), the line over the message box says what the
 * provider does, since when and when the next try is, with the two ways out: interrupt the turn, or move the conversation to another
 * model, on which the agent goes on. It goes when the provider answers. */
(function (SL) {
  'use strict';
  const U = SL.u, { $, esc } = U, ui = SL.ui = SL.ui || {};
  const dur = s => { s = Math.max(0, Math.round(s)); return s < 60 ? s + ' s' : Math.floor(s / 60) + ' min ' + (s % 60 ? (s % 60) + ' s' : ''); };

  /** The outage of the main agent of S, or null. */
  const of = (S, m) => { const A = m && m.ag.main; return A && A.down && !S.readOnly && !S.replay ? A.down : null; };
  /** How many child agents wait for a provider. */
  const children = m => m.order.filter(id => id !== 'main' && m.ag[id].down && m.ag[id].life && m.ag[id].life.s === 'running').length;
  /** The part of the line that counts: how long it has lasted and when the next try is. */
  const clock = (d, vt) => 'for ' + dur(vt - d.since).trim() + ' · ' + (d.next > vt + 0.5 ? 'next try in ' + dur(Math.ceil(d.next - vt)).trim() : 'trying again now');
  /** The line of an outage d of S at view time vt. */
  const html = (S, d, n, vt) => '<div class="outage" role="status"><span class="ou-g" aria-hidden="true">⚠</span><span class="ou-t"><b>The model’s provider ' + esc(d.why) + '</b>' +
    '<span class="ou-d"><span title="attempt ' + (d.n + 1) + ' comes next">since ' + esc(U.tod(S.meta.t0, d.since)) + ', <span data-ouclock>' + esc(clock(d, vt)) + '</span></span>' + (n ? ' · ' + n + (n === 1 ? ' child agent waits' : ' child agents wait') + ' too' : '') + '</span></span>' +
    '<span class="ou-a"><button class="btn sm" type="button" data-ch="model" title="the turn stops, the conversation moves to the model you pick, and the agent goes on there">Switch model…</button>' +
    '<button class="btn sm" type="button" data-ch="turn" title="interrupt the turn and pause the goal">Interrupt</button></span></div>';

  /** Pick another model: the turn stops, the conversation moves and the agent goes on. */
  async function switchModel(S) {
    if (SL.data) await SL.data.load('models');
    const cur = S.meta.model, opts = SL.D.models.filter(x => x.ref !== cur && !x.ref.endsWith('/' + cur));
    ui.modal({ title: 'Switch model', kicker: '', desc: '', focus: '[data-swm]', body:
      '<p class="cf-t">The turn stops, the conversation moves to this model, and the agent goes on with what it was doing. Its prompt cache starts over.</p>' +
      '<input class="inp swm" data-swm list="swmList" placeholder="provider/model" aria-label="The model to move to" autocomplete="off" spellcheck="false"><datalist id="swmList">' + opts.map(x => '<option value="' + esc(x.ref) + '"></option>').join('') + '</datalist>' +
      '<div class="row2"><span class="sp"></span><button class="btn" type="button" data-close>Cancel</button><button class="btn pri" type="button" data-swgo>Switch and go on</button></div>',
      onMount(b, sc, close) {
        const inp = $('[data-swm]', b);
        const go = () => {
          const ref = inp.value.trim(); if (!ref) { inp.focus(); return; }
          const r = SL.act.setModel(ref, S.id, true); if (!r || r.ok === false) { ui.toast((r && r.why) || 'the model cannot be changed here', 'warm'); return; }
          r.done.then(res => { if (res && res.ok) close(); });
        };
        sc.listen($('[data-swgo]', b), 'click', go); sc.listen(inp, 'keydown', e => { if (e.key === 'Enter') { e.preventDefault(); go(); } });
        sc.listen(b, 'click', e => { if (e.target.closest('[data-close]')) close(); });
      } });
  }

  ui.outage = { of, children, clock, html, switchModel };
})(SL);
