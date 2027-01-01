'use strict';

/* A test of when Venus thinks somebody has finished, at /?turns. It uses the
   microphone, Smart Turn and Whisper like real requests, but nothing is
   answered. Results stay in this page unless saved. */

const TRY = ['Turn on the kitchen lights', 'Set a timer for … ten minutes', 'What’s the weather … in San Francisco', 'Volume down', 'Remind me to … call the dentist tomorrow',
  'Who won the Lakers game last night', 'Turn off the lights … and lock the front door', 'I was wondering … how far away the moon is', 'Can you … play something relaxing', 'What time is it in Tokyo',
  'What’s a good recipe for … um … banana bread', 'Add milk … eggs … and bread to my shopping list', 'Stop', 'Who are you talking to?', 'Play that song by … what’s his name … Ed Sheeran', 'Tell me something interesting … about space'];

let trial = null;

function startTrial() {
  if (!app?.virtual || trial || !new URLSearchParams(location.search).has('turns')) return;
  trial = { pauses: [], turns: [], ended: 0, until: 0, step: 0 };
  const button = (id, text, act) => { const b = el('button', { id, type: 'button', textContent: text }); b.addEventListener('click', act); return b; };
  const box = el('section', { id: 'trial', className: 'trial' }, el('h2', { textContent: 'End-of-sentence test' }),
    el('p', { className: 'note', textContent: 'Press Start talking, then read this or say anything you like. At each … stop to think. Venus won’t answer. If you carry on just after it stops listening, this shows whether it would count as the same request.' }),
    el('p', { id: 'trial-say', className: 'say' }), el('p', { id: 'trial-sum', className: 'note' }),
    el('div', { className: 'marks' }, button('trial-skip', 'Next phrase', nextPhrase), button('trial-save', 'Save results', saveTrial)), el('ol', { id: 'trial-log' }));
  box.setAttribute('aria-label', 'End-of-sentence test');
  document.querySelector('.work').prepend(box);
  drawTrial();
}

function nextPhrase() { trial.step++; drawTrial(); }

const seconds = ms => `${(ms / 1000).toFixed(1)} s`;

// why puts one decision in words.
function why(p) {
  if (p.plain) return 'Smart Turn didn’t answer';
  const sound = p.score === null ? 'Not judged yet' : `Sounded ${p.score >= .5 ? 'finished' : p.score < .1 ? 'unfinished' : 'unsure'} (${Math.round(p.score * 100)}%)`;
  return sound + (p.wait ? ', words need more' : p.ends && p.score < .5 && sooner(p) ? ', words are complete' : '') + (p.took ? `, Whisper took ${seconds(p.took)}` : '');
}

const seen = (p, silent) => ({ score: p.score, wait: p.wait, ends: p.ends, plain: !!p.plain, text: p.text, took: p.took || 0, silent });

// trialWent is a pause that they carried on after.
function trialWent(p, silent) { trial.pauses.push(seen(p, silent)); }

function trialBegan() {
  const last = trial.turns.at(-1);
  trial.more = last && Date.now() < trial.until ? last : null;
  if (trial.more) { last.after = Date.now() - trial.ended; drawTrial(); }
}

function trialEnded(p, silent) {
  const end = seen(p, silent);
  if (end.text) {
    if (trial.more) judgeMore(trial.more, end.text); else trial.step++;
    trial.turns.push({ said: TRY[(trial.step - 1) % TRY.length], text: end.text, pauses: trial.pauses, end, mark: '', after: 0, more: null, audio: joined(p.frames) });
  } else if (trial.more) trial.more.after = 0; // Only a noise.
  trial.more = null;
  trial.pauses = [];
  trial.ended = Date.now();
  trial.until = listenUntil(Date.now() - silent);
  drawTrial();
}

async function judgeMore(t, second) {
  try { t.more = await call('POST', '/api/more', { first: t.text, second }); } catch { t.more = { what: 'no' }; }
  drawTrial();
}

const cutOff = t => t.mark === 'cut' || !t.mark && t.after > 0 && t.more?.what === 'no';

function afterwards(t) {
  if (!t.after) return '';
  const when = ` You spoke again ${seconds(t.after)} later`;
  return !t.more ? `${when}.` : t.more.what === 'join' ? `${when}, so Venus would take both as “${t.more.text}”` : t.more.what === 'also' ? `${when}, so Venus would do this next: “${t.more.text}”` : `${when}, and Venus would ignore that as not meant for it.`;
}

function drawTrial() {
  const all = trial.turns, waits = all.map(t => t.end.silent).sort((a, b) => a - b);
  $('trial-say').textContent = TRY[trial.step % TRY.length];
  $('trial-sum').textContent = all.length ? `${all.length} said · ${all.filter(cutOff).length} cut off · ${all.filter(t => t.mark === 'slow').length} too slow · usual wait ${seconds(waits[waits.length >> 1])} · waited through ${all.reduce((n, t) => n + t.pauses.length, 0)} pauses` : 'Nothing said yet.';
  $('trial-save').disabled = !all.length;
  $('trial-log').replaceChildren(...all.map((t, i) => {
    const marks = [['right', 'Right'], ['cut', 'Cut me off'], ['slow', 'Too slow']].map(([mark, name]) => {
      const b = el('button', { type: 'button', textContent: name });
      b.setAttribute('aria-pressed', t.mark === mark);
      b.addEventListener('click', () => { t.mark = t.mark === mark ? '' : mark; drawTrial(); $('trial-log').querySelector(`[data-turn="${i}"] [aria-pressed="true"]`)?.focus(); });
      return b;
    });
    const row = el('li', { className: cutOff(t) ? 'cut' : '' }, el('p', { className: 'heard', textContent: t.text }),
      ...t.pauses.map(p => el('p', { className: 'note', textContent: `Waited through a ${seconds(p.silent)} pause. ${why(p)}.` })),
      el('p', { className: 'note', textContent: `Ended after ${seconds(t.end.silent)}. ${why(t.end)}.${afterwards(t)}` }),
      el('div', { className: 'marks' }, ...marks));
    row.dataset.turn = i;
    return row;
  }).reverse());
}

// saveTrial includes the recordings, so other settings can be tried on them.
function saveTrial() {
  const coded = pcm => { let s = ''; const b = new Uint8Array(pcm.buffer); for (let i = 0; i < b.length; i += 8192) s += String.fromCharCode(...b.subarray(i, i + 8192)); return btoa(s); };
  const url = URL.createObjectURL(new Blob([JSON.stringify({ rate: RATE, turns: trial.turns.map(t => ({ ...t, audio: coded(t.audio) })) })], { type: 'application/json' }));
  el('a', { href: url, download: 'venus-turns.json' }).click();
  setTimeout(() => URL.revokeObjectURL(url), 10000);
}
