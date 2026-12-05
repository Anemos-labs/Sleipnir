/* 85b-ui-rewind.js: SL.ui.rewind, Rewind and Fork on each message the person sent.
 * Every message of the person that started a turn carries its point in the session's log (wire.Say.Point). Under the message are two
 * small buttons, always there and always in the same place, and its right-click menu names them: Rewind asks what goes back to before it, of three choices: the code and the conversation, the conversation only, or the
 * code (the files) only; Fork opens a new session that continues from just before it, in the same folder, while this one runs on.
 * The code goes back by the Workspace's restore of the checkpoint the server names (its preview, its confirmation, and the safety
 * checkpoint that lets it be undone); the conversation goes back by starting the session again on a copy of its log up to the
 * message (POST /api/sessions/{id}/rewind). The conversation a rewind leaves stays recorded: Resume reaches it again. After a rewind
 * of the conversation the message is put back in the message box, to be changed and sent again. */
(function (SL) {
  'use strict';
  const U = SL.u, { esc, clip1 } = U, ui = SL.ui = SL.ui || {};
  const RW_IC = '<svg viewBox="0 0 16 16" width="13" height="13" aria-hidden="true" fill="none" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round"><path d="M3 3v4h4"/><path d="M3.4 7A5 5 0 1 1 4.6 11.6"/></svg>';
  const FK_IC = '<svg viewBox="0 0 16 16" width="13" height="13" aria-hidden="true" fill="none" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round"><circle cx="4.5" cy="3.5" r="1.6"/><circle cx="11.5" cy="3.5" r="1.6"/><circle cx="8" cy="12.5" r="1.6"/><path d="M4.5 5.1v1.4c0 1.4 1 2.2 2.4 2.6L8 9.4v1.5M11.5 5.1v1.4c0 1.4-1 2.2-2.4 2.6"/></svg>';

  /** Whether a message row of S can be rewound to: it has a point, and S is a live session of this server shown live. */
  const can = (S, e) => !!(e && e.point > 0 && S && !S.readOnly && !S.recorded && !S.placeholder && !S.follow);
  /** The two actions under a message. */
  const html = e => '<span class="uact"><button class="btn sm ghost" type="button" data-rewind="' + esc(String(e.point)) + '" title="Rewind: put the code, the conversation or both back to before this message" aria-label="Rewind to before this message">' + RW_IC + '</button><button class="btn sm ghost" type="button" data-fork="' + esc(String(e.point)) + '" title="Fork: a new session that continues from just before this message" aria-label="Fork from before this message">' + FK_IC + '</button></span>';
  /** The text of the message a click came from. */
  const textOf = el => { const m = el.closest('.msg.you'), ub = m && m.querySelector('.ub'); return ub ? ub.textContent : ''; };

  /** Handle a click on Rewind or Fork; true when it was one. */
  function click(ev, S) {
    const t = ev.target; if (!t || !t.closest) return false;
    const rb = t.closest('[data-rewind]'), fb = t.closest('[data-fork]'); if (!rb && !fb) return false;
    if (S && S.replay) { S.goLive(); S.touch(); }
    if (rb) open(S, +rb.dataset.rewind, textOf(rb)); else fork(S, +fb.dataset.fork, textOf(fb));
    return true;
  }

  /** Fork from point: a new session from just before the message, in front once the server made it, with the message in its box to
   *  change and send. */
  function fork(S, point, text) {
    const r = SL.act.fromMessage(point, 'fork', S.id); if (!r || r.ok === false) { ui.toast((r && r.why) || 'cannot fork here', 'warm'); return; }
    r.done.then(res => {
      if (!res || !res.ok) return;
      const id = res.data && res.data.tab && res.data.tab.id, N = id && SL.sessions.reg.byId[id]; if (!N || !text) return;
      N.ui.draft = text; const inp = document.getElementById('input'); if (inp && SL.sessions.active === N && !inp.value.trim()) { inp.value = text; inp.dispatchEvent(new Event('input', { bubbles: true })); }
    });
  }

  /** The choices of a rewind, each with what it does. */
  const CHOICES = [
    ['both', 'Code and conversation', 'The files go back to before this message, and the conversation continues from just before it.'],
    ['conversation', 'Conversation only', 'The conversation continues from just before this message. The files stay as they are now.'],
    ['code', 'Code only', 'The files go back to before this message. The conversation stays as it is.'],
  ];

  /** The Rewind dialog of the message at point: what the server says a rewind there does, then the three choices. */
  async function open(S, point, text) {
    const p = SL.act.fromMessage(point, 'plan', S.id); if (!p || p.ok === false) { ui.toast((p && p.why) || 'cannot rewind here', 'warm'); return; }
    const res = await p.done; if (!res || !res.ok) return;
    const plan = res.data || {}, code = !!plan.ckpt;
    const opt = ([v, label, desc]) => { const off = (v === 'both' || v === 'code') && !code; return '<button class="rwopt" type="button" data-rw="' + v + '"' + (off ? ' disabled' : '') + '><b>' + esc(label) + '</b><span>' + esc(off ? 'No file changed since this message: there is no code to put back.' : desc) + '</span></button>'; };
    ui.modal({ title: 'Rewind', kicker: 'to before this message', desc: '', color: 'var(--rv)', focus: '[data-rw]:not([disabled])', body:
      '<blockquote class="rwq">' + esc(clip1(text || '', 300)) + '</blockquote>' +
      '<div class="rwopts" role="group" aria-label="What goes back">' + CHOICES.map(opt).join('') + '</div>' +
      '<p class="stubnote">' + (code ? 'The files are put back by restoring checkpoint <b class="mono">' + esc(plan.ckpt) + '</b>: you see every file first, and a safety checkpoint is taken so it can be undone. ' : '') +
      (plan.fresh ? 'This message started the conversation: going back before it starts the conversation empty. ' : '') +
      'The conversation a rewind leaves stays recorded: <b>Resume…</b> reaches it again. To keep this session as it is and try another way, <button class="lnk" type="button" data-rwfork>fork from here</button> instead.</p>' +
      '<div class="row2"><span class="sp"></span><button class="btn" type="button" data-close>Cancel</button></div>',
      onMount(b, sc, close) {
        sc.listen(b, 'click', e => {
          if (e.target.closest('[data-rwfork]')) { close(); fork(S, point, text); return; }
          const o = e.target.closest('[data-rw]'); if (!o || o.disabled) return;
          const v = o.dataset.rw; close();
          if (v === 'code') { ui.ws.restoreThen(S, plan.ckpt); return; }
          if (v === 'conversation') { conversation(S, point, text); return; }
          ui.ws.restoreThen(S, plan.ckpt, () => conversation(S, point, text));
        });
      } });
  }

  /** Rewind the conversation of S to before the message at point, and put the message back in the message box. */
  function conversation(S, point, text) {
    const r = SL.act.fromMessage(point, 'conversation', S.id); if (!r || r.ok === false) { ui.toast((r && r.why) || 'cannot rewind here', 'warm'); return; }
    r.done.then(res => {
      if (!res || !res.ok) return;
      S.ui.draft = text || ''; const inp = document.getElementById('input'); if (inp && SL.sessions.active === S && !inp.value.trim()) { inp.value = S.ui.draft; inp.dispatchEvent(new Event('input', { bubbles: true })); }
    });
  }

  /** /rewind N: the Rewind dialog of the person's Nth message (the terminal's numbers). */
  function nth(n) {
    const S = SL.sessions.active, e = S && !S.m.folded.main ? S.m.chan.main.filter(x => x.k === 'you' && x.point > 0)[n - 1] : null;
    if (e && can(S, e)) open(S, e.point, e.text); else ui.toast('there is no message ' + n + ' to rewind to here: Rewind is under each of your messages', 'warm');
  }

  ui.rewind = { can, html, click, open, fork, nth };
})(SL);
