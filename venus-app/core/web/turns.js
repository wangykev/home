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
  trial = { pauses: [], turns: [], ended: 0, until: 0, step: 0, playing: null, open: false };
  const button = (id, text, act) => { const b = el('button', { id, type: 'button', textContent: text }); b.addEventListener('click', act); return b; };
  const box = el('section', { id: 'trial', className: 'trial' }, el('h2', { textContent: 'End-of-sentence test' }),
    el('p', { className: 'note', textContent: 'Press Start talking, then read this or say anything you like. At each … stop to think. Venus won’t answer. It goes on listening for a moment after each result, in case you carry on, and then shows the next phrase.' }),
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
  if (p.by) return `Heard by ${p.by}. Sounded ${p.score >= .5 ? 'finished' : 'unfinished'} (${Math.round(Math.max(p.score, 0) * 100)}%)`;
  if (p.plain) return 'Smart Turn didn’t answer';
  const sound = p.score === null ? 'Not judged yet' : `Sounded ${p.score >= .5 ? 'finished' : p.score < .1 ? 'unfinished' : 'unsure'} (${Math.round(p.score * 100)}%)`;
  return sound + (p.wait ? ', words need more' : p.ends && p.score < .5 && sooner(p) ? ', words are complete' : '') + (p.took ? `, Whisper took ${seconds(p.took)}` : '');
}

const seen = (p, silent) => ({ score: p.score, wait: p.wait, ends: p.ends, plain: !!p.plain, text: p.text, took: p.took || 0, by: p.by, silent });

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
    trial.turns.push({ said: TRY[(trial.step - 1) % TRY.length], text: end.text, pauses: trial.pauses, end, mark: '', after: 0, more: null, frames: p.frames, heard: p.frames.length });
    trial.open = !!live; // It is still listening for more.
  } else if (trial.more) trial.more.after = 0; // Only a noise.
  trial.more = null;
  trial.pauses = [];
  trial.ended = Date.now();
  trial.until = listenUntil(Date.now() - silent);
  drawTrial();
}

// trialClosed is when a speech service has stopped listening for more.
function trialClosed() {
  if (!trial.open) return;
  trial.open = false;
  trial.more = null;
  drawTrial();
}

async function judgeMore(t, second) {
  t.judging = true;
  try { t.more = { ...await call('POST', '/api/more', { first: t.text, second }), second }; } catch { t.more = { what: 'no', second }; }
  t.judging = false;
  drawTrial();
}

// trialMore is for what a speech service heard after the end.
function trialMore(second) {
  const last = trial.turns.at(-1);
  trial.more = null;
  if (last) judgeMore(last, second);
}

const cutOff = t => t.mark === 'cut' || !t.mark && t.after > 0 && t.more?.what === 'no';

function afterwards(t) {
  if (!t.after) return '';
  const when = ` You spoke again ${seconds(t.after)} later`;
  return !t.more ? `${when}${t.judging || trial.open && t === trial.turns.at(-1) ? '…' : ', but no more words were heard.'}` : t.more.what === 'join' ? `${when}, so Venus would take both as “${t.more.text}”` : t.more.what === 'also' ? `${when}, so Venus would do this next: “${t.more.text}”` : `${when}, and Venus would ignore “${t.more.second}” as not meant for it.`;
}

// trialPlay plays one recording, or stops it. The microphone waits meanwhile.
function trialPlay(t) {
  const was = trial.playing;
  if (was) was.node.stop(); // Its onended does the rest.
  if (was?.t === t) return;
  if (live) endLive();
  openSpeaker();
  const pcm = joined(t.frames), buffer = speaker.ctx.createBuffer(1, pcm.length, RATE), out = buffer.getChannelData(0), node = speaker.ctx.createBufferSource();
  for (let i = 0; i < pcm.length; i++) out[i] = pcm[i] / 32768;
  const mine = trial.playing = { t, node };
  speaker.waiting++;
  node.buffer = buffer;
  node.connect(speaker.ctx.destination);
  node.onended = () => {
    speaker.waiting--;
    speaker.quiet = Date.now() + 250;
    if (trial.playing === mine) trial.playing = null;
    renderMic(); renderStatus(); drawTrial();
  };
  node.start();
  renderMic(); renderStatus(); drawTrial();
}

const framesLong = frames => seconds(frames * FRAME_MS);

function drawTrial() {
  const at = document.activeElement?.closest?.('#trial-log button'), focus = at && [at.closest('li').dataset.turn, at.dataset.act];
  const all = trial.turns, waits = all.map(t => t.end.silent).sort((a, b) => a - b);
  $('trial-say').textContent = trial.open ? 'Still listening, in case you carry on…' : TRY[trial.step % TRY.length];
  $('trial-sum').textContent = all.length ? `${all.length} said · ${all.filter(cutOff).length} cut off · ${all.filter(t => t.mark === 'slow').length} too slow · usual wait ${seconds(waits[waits.length >> 1])} · waited through ${all.reduce((n, t) => n + t.pauses.length, 0)} pauses` : 'Nothing said yet.';
  $('trial-save').disabled = !all.length || trial.open;
  $('trial-skip').disabled = trial.open;
  $('trial-log').replaceChildren(...all.map((t, i) => {
    const marks = [['right', 'Right'], ['cut', 'Cut me off'], ['slow', 'Too slow']].map(([mark, name]) => {
      const b = el('button', { type: 'button', textContent: name });
      b.dataset.act = mark;
      b.setAttribute('aria-pressed', t.mark === mark);
      b.addEventListener('click', () => { t.mark = t.mark === mark ? '' : mark; drawTrial(); });
      return b;
    });
    const play = el('button', { type: 'button', textContent: trial.playing?.t === t ? 'Stop' : 'Play' });
    play.dataset.act = 'play';
    play.setAttribute('aria-label', `${play.textContent} the recording of “${t.text}”`);
    play.addEventListener('click', () => trialPlay(t));
    const rest = t.frames.length - t.heard > 15 ? ` Venus decided at ${framesLong(t.heard)} of ${framesLong(t.frames.length)}.` : '';
    const row = el('li', { className: cutOff(t) ? 'cut' : '' }, el('p', { className: 'heard', textContent: t.text }),
      ...t.pauses.map(p => el('p', { className: 'note', textContent: `Waited through a ${seconds(p.silent)} pause. ${why(p)}.` })),
      el('p', { className: 'note', textContent: `Ended after ${seconds(t.end.silent)}. ${why(t.end)}.${afterwards(t)}${rest}` }),
      el('div', { className: 'marks' }, play, ...marks));
    row.dataset.turn = i;
    return row;
  }).reverse());
  if (focus) $('trial-log').querySelector(`[data-turn="${focus[0]}"] [data-act="${focus[1]}"]`)?.focus();
}

// saveTrial includes the recordings, so other settings can be tried on them.
// audio is until the decision, and rest is what came after.
function saveTrial() {
  const coded = pcm => { let s = ''; const b = new Uint8Array(pcm.buffer); for (let i = 0; i < b.length; i += 8192) s += String.fromCharCode(...b.subarray(i, i + 8192)); return btoa(s); };
  const url = URL.createObjectURL(new Blob([JSON.stringify({ rate: RATE, turns: trial.turns.map(({ frames, heard, judging, ...t }) => ({ ...t, audio: coded(joined(frames.slice(0, heard))), rest: coded(joined(frames.slice(heard))) })) })], { type: 'application/json' }));
  el('a', { href: url, download: 'venus-turns.json' }).click();
  setTimeout(() => URL.revokeObjectURL(url), 10000);
}
