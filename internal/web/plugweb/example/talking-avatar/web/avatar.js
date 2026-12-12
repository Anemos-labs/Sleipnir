/* A talking avatar: a face whose mouth moves with the assistant's text as it is written out (open on vowels, half open on consonants,
 * shut on spaces and punctuation), whose eyes blink, whose outline turns warm while a turn runs, and which names the tool an agent is
 * running. With the voice switched on (a click: browsers let a page speak only after one), it reads each finished sentence aloud. */
(function () {
  'use strict';
  var root = sleipnir.root;
  var box = document.createElement('div'); box.className = 'av';
  box.innerHTML =
    '<svg viewBox="0 0 100 100" role="img" aria-label="the assistant\'s face">' +
    '<circle class="head" cx="50" cy="50" r="44"/>' +
    '<circle class="cheek" cx="27" cy="60" r="6"/><circle class="cheek" cx="73" cy="60" r="6"/>' +
    '<circle class="eye" cx="35" cy="42" r="6"/><circle class="eye" cx="65" cy="42" r="6"/>' +
    '<rect class="lid" x="27" y="35" width="16" height="0"/><rect class="lid" x="57" y="35" width="16" height="0"/>' +
    '<ellipse class="mouth" cx="50" cy="68" rx="14" ry="1.5"/></svg>' +
    '<button class="voice" type="button" aria-pressed="false" title="Read the assistant\'s sentences aloud">voice</button>' +
    '<div class="tool" aria-live="polite"></div>';
  root.appendChild(box);
  var mouth = box.querySelector('.mouth'), lids = box.querySelectorAll('.lid'), toolEl = box.querySelector('.tool'), voiceBtn = box.querySelector('.voice');
  var still = window.matchMedia && matchMedia('(prefers-reduced-motion: reduce)').matches;

  /* the text still to "say": the mouth takes one character of it per 1/RATE s, as the conversation types it out */
  var RATE = 70, queue = '', open = 0, target = 0, last = 0, said = 0, carry = 0;
  function shape(ch) {
    if (/[aeiouyàáâäèéêëìíîïòóôöùúûü]/i.test(ch)) return 1;
    if (/[a-z0-9]/i.test(ch)) return 0.45;
    return 0.05;
  }
  function frame(t) {
    var dt = last ? Math.min(0.1, (t - last) / 1000) : 0; last = t;
    if (queue && sleipnir.state.speaking) {
      carry += dt * RATE;
      var n = Math.floor(carry);
      if (n > 0) { carry -= n; var ch = queue.charAt(Math.min(n, queue.length) - 1); queue = queue.slice(n); said += n; target = shape(ch); }
    } else if (sleipnir.state.speaking) target = 0.05;
    else if (!sleipnir.state.speaking) { queue = ''; target = 0; }
    open += (target - open) * (still ? 1 : Math.min(1, dt * 22));
    mouth.setAttribute('ry', (1.5 + open * 9).toFixed(2));
    mouth.setAttribute('rx', (14 - open * 3).toFixed(2));
    requestAnimationFrame(frame);
  }
  requestAnimationFrame(frame);

  /* blinking: every few seconds, unless motion is reduced */
  function blink() {
    if (!still) {
      lids.forEach(function (l) { l.setAttribute('height', '14'); });
      setTimeout(function () { lids.forEach(function (l) { l.setAttribute('height', '0'); }); }, 130);
    }
    setTimeout(blink, 2500 + Math.random() * 3000);
  }
  setTimeout(blink, 1800);

  /* the voice: finished sentences are read aloud while it is on */
  var voice = false, sentence = '';
  var canSpeak = typeof speechSynthesis !== 'undefined' && typeof SpeechSynthesisUtterance === 'function';
  if (!canSpeak) voiceBtn.hidden = true;
  voiceBtn.addEventListener('click', function () {
    voice = !voice; voiceBtn.setAttribute('aria-pressed', String(voice));
    if (!voice && canSpeak) speechSynthesis.cancel();
    report();
  });
  function speak(text) {
    if (!voice || !canSpeak || !text.trim()) return;
    try { speechSynthesis.speak(new SpeechSynthesisUtterance(text.trim())); } catch (e) { console.warn('the voice could not speak:', e); }
  }
  function sentences(text) {
    sentence += text;
    var m;
    /* a stop ends a sentence only when space follows it: a chunk that ends on "3." may go on with "14"; the rest is said when the
     * message stops */
    while ((m = /^([\s\S]*?[.!?]\s|[\s\S]*?\n)/.exec(sentence))) { speak(m[1]); sentence = sentence.slice(m[1].length); }
  }

  function report() {
    sleipnir.report({ speaking: sleipnir.state.speaking, busy: sleipnir.state.busy, mouth: +open.toFixed(2), said: said, waiting: queue.length, voice: voice });
  }
  setInterval(report, 500);

  sleipnir.on('text', function (e) { queue += e.text; sentences(e.text); });
  sleipnir.on('speaking', function (e) {
    box.classList.toggle('speaking', e.on);
    if (!e.on) { speak(sentence); sentence = ''; }
    report();
  });
  sleipnir.on('busy', function (e) { box.classList.toggle('busy', e.on); report(); });
  var toolTimer = 0;
  sleipnir.on('tool', function (e) {
    if (e.phase !== 'start') return;
    toolEl.textContent = (e.agent && e.agent !== 'main' ? e.agent + ': ' : '') + e.name;
    toolEl.classList.add('on'); clearTimeout(toolTimer);
    toolTimer = setTimeout(function () { toolEl.classList.remove('on'); }, 2500);
  });
  sleipnir.on('session', function (e) { if (canSpeak) speechSynthesis.cancel(); queue = ''; sentence = ''; box.classList.toggle('busy', !!e.busy); box.classList.remove('speaking'); report(); });
  box.classList.toggle('busy', sleipnir.state.busy);
  report();
  console.info('talking avatar ready');
})();
