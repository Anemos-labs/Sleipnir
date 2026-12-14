/* 94-keys.js: SL.keys, the page's keyboard handling (shell scope).
 * The page has one shortcut of its own, the terminal's: ctrl+g shows or hides the Agents panel (the terminal's ctrl+g opens its Agents
 * page), wherever the focus is. Every other key does what it does where it lands (a button, a list, a field), and the message box's own
 * keys (Enter sends, Up recalls, shift+tab steps the mode, / and @ complete) are the message box's: a shortcut that acts on a key typed
 * without the focus in a field was a trap, as text typed before clicking the message box would change the view or answer a question.
 * Esc closes what is open (a dialog, the inbox, a menu, the side panel or the sidebar laid over a narrow screen), and in a field it
 * leaves the field. While a replay plays, and only outside a field, Space pauses or plays it (on a button or another control Space is
 * the control's) and shift+left and shift+right seek ten seconds back and forward, as in sleipnir replay. */
(function (SL) {
  'use strict';
  const U = SL.u, { $ } = U, ui = SL.ui = SL.ui || {};
  const typing = t => t && (t.tagName === 'INPUT' || t.tagName === 'TEXTAREA' || t.tagName === 'SELECT' || t.isContentEditable);
  /** A control Space activates (a button, a link, a box, a menu item): there Space is the control's, not the replay's. */
  const control = t => !!(t && t.closest && t.closest('button,a[href],summary,[role="button"],[role="menuitem"],[role="menuitemradio"],[role="tab"],[role="checkbox"],[role="switch"],[role="radio"],[role="option"]'));

  function mount(sc) {
    sc.listen(document, 'keydown', e => {
      if (U.composing(e)) return;
      const t = e.target, inField = typing(t), mod = e.key === 'Shift' || e.key === 'Control' || e.key === 'Alt' || e.key === 'Meta';
      /* a key starts the quiet period of the questions, except one pressed on a question's own card: that is the answer */
      if (!mod && !(t && t.closest && t.closest('.qstrip,.ibx') && !inField)) SL.time.noteKey();
      if ((e.key === 'g' || e.key === 'G') && e.ctrlKey && !e.altKey && !e.metaKey && !e.shiftKey) { e.preventDefault(); if (ui.panel) ui.panel.toggle('agents'); return; }
      const S = SL.sessions && SL.sessions.active;
      if (S && S.replay && !inField && !ui.hasModal() && !e.ctrlKey && !e.altKey && !e.metaKey) {
        if (e.key === ' ' && !e.shiftKey && !control(t)) { e.preventDefault(); S.replay.playing = !S.replay.playing; S.touch(); return; }
        if (e.shiftKey && (e.key === 'ArrowLeft' || e.key === 'ArrowRight')) {
          e.preventDefault(); S.seek(e.key === 'ArrowLeft' ? Math.max(0, S.vt - 10) : S.vt + 10, S.replay.playing); S.touch(); return;
        }
      }
      if (e.key === 'Escape') {
        /* a field with a list open (a folder field) takes the key first: it closes the list, and the next one closes the dialog */
        if (t && t.hasAttribute && t.hasAttribute('data-popup-open')) return;
        if (ui.hasModal()) {
          e.preventDefault();
          // Clear a dialog filter before dismissing the dialog, even in browsers without native search clearing.
          if (t && t.type === 'search' && t.value && !t.readOnly && t.closest('[role="dialog"]')) {
            t.value = '';
            t.dispatchEvent(new Event('input', { bubbles: true }));
          } else if (!e.repeat) ui.closeModal();
          return;
        }
        if (ui.inbox && ui.inbox.isOpen()) { ui.inbox.close(); e.preventDefault(); return; }
        if ($('.sessmenu') || $('.budpop') || $('.costpop') || $('.modemenu')) return;
        if ($('#navMenu')) return;
        if (ui.panel && ui.panel.phone() && ui.panel.open) { e.preventDefault(); ui.panel.close(); return; }
        if (ui.nav && document.getElementById('app').dataset.sideTmp === '1') { e.preventDefault(); ui.nav.closeSide(); return; }
        if (inField && t.id === 'input' && !$('#slash').hidden) return;
        if (inField) t.blur();
        return;
      }
    }, true);
  }
  SL.keys = { mount };
})(SL);
