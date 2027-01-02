'use strict';

/* The pretend living room of virtual mode, with this browser as Venus's
   microphone and speaker. app.js loads after this and calls startRoom(). */

const RATE = 16000;
const FRAME_MS = 32;
const later = ms => new Promise(done => setTimeout(done, ms));

/* ---------- speaker ---------- */

const speaker = { ctx: null, gen: 0, text: '', began: 0, waiting: 0, chain: Promise.resolve(), nodes: new Set(), end: 0, ended: 0, quiet: 0, abort: null, words: null };
const speaking = () => speaker.waiting > 0;
// audible starts later, when there is sound, and lasts until the room is quiet.
const audible = () => speaker.nodes.size > 0 || speaking() && speaker.began > 0 || !!window.speechSynthesis?.speaking || Date.now() < speaker.quiet;

function openSpeaker() {
  speaker.ctx ||= new AudioContext({ sampleRate: RATE });
  speaker.ctx.resume();
}

function stopSpeaking() {
  speaker.gen++;
  speaker.abort?.abort();
  for (const n of speaker.nodes) n.stop();
  speaker.nodes.clear();
  speaker.end = 0;
  window.speechSynthesis?.cancel();
}

const canSpeak = who => app.mouth || who && app.mommy;

// voiceFor starts making the voice before it is clear that it will be needed.
function voiceFor(text, who) { // who is mommy, or nothing for the usual voice.
  const stop = new AbortController();
  const res = fetch('/api/say', { method: 'POST', signal: stop.signal,
    headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ text, voice: who || '' }) });
  res.catch(() => {}); // Whoever plays it finds out.
  return { stop, res };
}

// speakAloud carries on after what is being said when more is set. voice is
// what voiceFor made of the text, if it was asked to.
function speakAloud(text, more, voice, who) {
  if (!more) stopSpeaking();
  if (!text.trim()) return;
  const gen = speaker.gen;
  speaker.waiting++;
  speaker.chain = speaker.chain.then(async () => {
    if (gen !== speaker.gen) { voice?.stop.abort(); return; }
    Object.assign(speaker, { text, began: 0 });
    renderMic(); renderStatus();
    if (!canSpeak(who) || !await playSpeech(text, gen, voice, who)) await browserSpeech(text, gen);
  }).catch(() => {}).finally(() => {
    speaker.waiting--;
    speaker.ended = Date.now();
    speaker.quiet = Date.now() + 250; // Let the echo in the room fade.
    renderMic(); renderStatus();
  });
}

const FIRST = .12 * RATE * 2; // Bytes.

// playSpeech returns false if nothing was heard, so another voice can say it.
async function playSpeech(text, gen, voice, who) {
  openSpeaker();
  for (let i = 0; i < 10 && speaker.ctx.state !== 'running'; i++) await later(50);
  if (speaker.ctx.state !== 'running') return false; // Not allowed before a click.
  voice ||= voiceFor(text, who);
  speaker.abort = voice.stop;
  let played = false, odd = null, early = [], held = 0;
  try {
    const res = await voice.res;
    if (!res.ok) return false;
    const reader = res.body.getReader();
    for (let over = false; !over;) {
      const { value, done } = await reader.read();
      if (gen !== speaker.gen) break;
      over = done;
      let bytes = value;
      if (!played) { // Enough to play without a gap while the rest comes.
        if (value) { early.push(value); held += value.length; }
        if (!held || !done && held < FIRST) continue;
        bytes = new Uint8Array(await new Blob(early).arrayBuffer());
        early = [];
        while (gen === speaker.gen && talkingOn()) await later(20); // Not over their words.
        if (gen !== speaker.gen) break;
      } else if (done) break;
      if (odd !== null) { bytes = new Uint8Array(value.length + 1); bytes[0] = odd; bytes.set(value, 1); }
      odd = bytes.length % 2 ? bytes[bytes.length - 1] : null;
      const count = bytes.length >> 1;
      if (!count) continue;
      const view = new DataView(bytes.buffer, bytes.byteOffset), buffer = speaker.ctx.createBuffer(1, count, RATE), out = buffer.getChannelData(0);
      for (let i = 0; i < count; i++) out[i] = view.getInt16(i * 2, true) / 32768;
      const node = speaker.ctx.createBufferSource();
      node.buffer = buffer;
      node.connect(speaker.ctx.destination);
      const at = Math.max(speaker.ctx.currentTime + (played ? .12 : .05), speaker.end);
      node.start(at);
      if (!played) speaker.began = Date.now();
      speaker.end = at + buffer.duration;
      speaker.nodes.add(node);
      node.onended = () => speaker.nodes.delete(node);
      played = true;
    }
  } catch { /* Stopped, or the connection dropped partway. */ }
  while (gen === speaker.gen && speaker.ctx.currentTime < speaker.end) await later(40);
  return played || gen !== speaker.gen;
}

function browserSpeech(text, gen) {
  const voice = localVoice();
  if (!voice || gen !== speaker.gen) return;
  return new Promise(done => {
    const u = speaker.words = new SpeechSynthesisUtterance(text);
    u.voice = voice; u.lang = voice.lang;
    u.onend = u.onerror = done;
    speechSynthesis.speak(u);
  });
}

/* ---------- microphone ---------- */

const mic = { on: false, opening: false, state: 'idle', note: '', stream: null, ctx: null, awake: 0 };
const turnBuffer = { floor: .004, levels: [] };

// soon gives up on something that should take a moment.
const soon = p => Promise.race([p, later(8000).then(() => { throw new Error('The microphone didn’t start. Try again, or reload the page.'); })]);

async function openMic() {
  mic.opening = true; mic.note = '';
  renderMic();
  openSpeaker();
  try {
    if (!navigator.mediaDevices?.getUserMedia) throw new Error('This browser can’t use a microphone here. Open the page on localhost.');
    mic.stream = await navigator.mediaDevices.getUserMedia({ audio: { channelCount: 1, echoCancellation: true, noiseSuppression: true, autoGainControl: true } });
    mic.ctx = new AudioContext({ sampleRate: RATE });
    await soon(mic.ctx.audioWorklet.addModule('/mic.js'));
    const node = new AudioWorkletNode(mic.ctx, 'venus-mic', { numberOfOutputs: 0 });
    node.port.onmessage = e => hearFrame(e.data);
    mic.ctx.createMediaStreamSource(mic.stream).connect(node);
    mic.stream.getAudioTracks()[0].onended = () => closeMic('The microphone was disconnected.');
    await soon(mic.ctx.resume());
    resetTurn();
    mic.on = true;
  } catch (err) {
    closeMic({ NotAllowedError: 'The browser blocked the microphone. Allow it from the address bar, then try again.',
      NotFoundError: 'No microphone was found.', NotReadableError: 'Another app is using the microphone.' }[err.name] || err.message);
  }
  mic.opening = false;
  renderMic(); renderStatus();
}

function closeMic(note = '') {
  mic.stream?.getTracks().forEach(t => { t.onended = null; t.stop(); });
  mic.ctx?.close();
  Object.assign(mic, { on: false, state: 'idle', note, stream: null, ctx: null, awake: 0 });
  if (live) endLive();
  resetTurn();
  renderMic(); renderStatus();
}

/* Each request starts with Space or the button, which stand for "Hey Venus", as
   on the Pi. Until then the microphone only measures how loud the room is. */

const WAKE = 5000; // How long they have to start talking, in ms. The Pi waits as long.
const awake = () => !!trial || Date.now() < mic.awake;
const resting = () => trial ? 'follow_up' : awake() ? 'listening' : 'idle';
const busy = () => speaking() ? 'speaking' : asking ? 'thinking' : resting();

// wake does nothing during a request or an answer, like the Pi.
async function wake() {
  if (onPi()) { wakePi(); return; }
  if (mic.opening || $('mic').disabled) return;
  if (!mic.on) await openMic();
  if (!mic.on || asking || speaking() || turnBuffer.frames || live && !live.first) return;
  carry.first = ''; // The last request is over.
  if (live) endLive(); else resetTurn();
  turnBuffer.tail = false;
  mic.note = mic.words = '';
  mic.awake = Date.now() + WAKE;
  setMic('listening');
  renderMic();
}

// Space is for typing in a text box. On a button it presses the button, unless
// that was only clicked with the mouse earlier.
let tabbed = false;
function wakeKey(e) {
  if (e.key === 'Tab') tabbed = true;
  if (e.key !== ' ' || e.ctrlKey || e.altKey || e.metaKey || e.shiftKey || !app?.virtual || app.lock || trial) return;
  const at = e.target;
  if (at.closest('textarea, select, [contenteditable], input:not([type=range], [type=checkbox], [type=radio], [type=button], [type=submit])')) return;
  if (tabbed && at.closest('button, a, input, summary, [tabindex]')) return;
  e.preventDefault(); // Or the page scrolls.
  if (!e.repeat) wake();
}

/* Somebody may carry on: "add milk… and eggs". Venus answers as soon as it can,
   and they can add to it for 3 seconds after their last word. Later talk isn't
   listened to until Venus has finished, however long the answer takes, because
   it is more often a conversation. Core decides whether what they add belongs to
   the request or is for somebody else in the room. */

const MORE = 3000; // After their last word, in ms.
const UNFINISHED = 6000; // The same when it sounded far from finished.
const LONG = 3000; // An answer with more left than this isn't worth finishing first.
const listenUntil = (last, sound = -1) => last + (sound >= 0 && sound < .1 ? UNFINISHED : MORE);
const carry = { first: '', last: 0, until: 0, peak: 0, since: 0, judging: false, next: null, shown: null };

const mayCarry = () => !!carry.first && (Date.now() < Math.max(carry.until, overVoice.until) || carrying());
const carrying = () => (carry.judging || !!turnBuffer.frames || !!live?.going) && Date.now() - carry.since < 8000
  || Date.now() < carry.until && (live?.first ? live.recent : turnBuffer.recent).filter(Boolean).length > 1; // The start of a word.

// talkingOn is whether an answer should wait for them, though not for long, in
// case it is somebody else.
const talkingOn = () => mic.on && !!carry.first && Date.now() < carry.until + 1500 && carrying();

// heldBack waits while they are talking. It returns false if they added to the
// request, so this answer isn't needed.
async function heldBack(signal) {
  while (!signal.aborted && talkingOn()) await later(40);
  return !signal.aborted;
}

// Venus hears itself a little, though the browser takes most of it out. So while
// it talks, only what is about as loud as their request was gets through, along
// with the moment before. The rest becomes silence.
const AHEAD = 12, SILENCE = new Int16Array(512);
const overVoice = { queue: [], recent: [], until: 0, at: 0, loud: 0, soft: 0 };

function withoutVoice(frame) {
  const o = overVoice;
  // Once they are talking, the softer end of the sentence counts too.
  o.recent.push(frame.level > Math.max(.012, carry.peak * (Date.now() < o.until ? .18 : .3)));
  if (o.recent.length > 6) o.recent.shift();
  if (o.recent.filter(Boolean).length >= 3) o.loud = Date.now();
  if (frame.level > Math.max(.012, carry.peak * .08)) o.soft = Date.now();
  if (!audible()) {
    const rest = o.queue.map(passed);
    o.queue = [];
    return [...rest, frame];
  }
  const now = Date.now();
  if (o.recent.filter(Boolean).length >= 3 && (now < carry.until || now < Math.min(o.until, carry.until + 5000) || carrying())) { o.until = now + 700; o.at = now; }
  o.queue.push(frame);
  return o.queue.length > AHEAD ? [passed(o.queue.shift())] : [];
}
const passed = frame => Date.now() < overVoice.until ? frame : { pcm: SILENCE, level: 0, none: true };

// echoed is whether these are Venus's own words.
function echoed(text) {
  const plain = s => s.toLowerCase().replace(/[^a-z0-9' ]+/g, ' ').split(' ').filter(Boolean);
  const heard = plain(text), said = ` ${plain(speaker.text).join(' ')} `;
  if (heard.length < 3) return heard.every(w => said.includes(` ${w} `));
  const pairs = heard.slice(1).map((w, i) => `${heard[i]} ${w}`);
  return pairs.filter(p => said.includes(` ${p} `)).length >= pairs.length * .6;
}

// addMore is called with what they said next, and with both parts together when
// they were heard that way.
async function addMore(text, last, peak, whole = '') {
  const first = carry.first, over = overVoice.at > carry.since - 1500;
  // Somebody across the room, or a TV.
  if (peak < carry.peak * .2 || speaker.text && echoed(text)) return;
  carry.judging = true;
  try {
    const got = await call('POST', '/api/more', { first, second: text, whole, over });
    if (carry.first !== first) return;
    if (got.what === 'no') { // In the test, anything is a new request once Venus has finished.
      if (trial && !asking && !over && !speaking()) {
        Object.assign(carry, { last, until: listenUntil(last), peak });
        ask(text, true);
      }
      return;
    }
    const job = asking; // It may have been answered meanwhile.
    carry.first = '';
    // A long answer is given again, to all of it. A short one is soon over.
    const again = !got.does && !job && longLeft(), join = got.what === 'join' || again;
    carry.next = { text: join ? got.whole : got.text, first: join ? first : '', last, peak };
    if (job) {
      if (join) job.abort();
      return;
    }
    if (again || join && !speaker.began) stopSpeaking();
    if (join) { // The answer to both replaces this one.
      carry.shown?.forEach(n => n.remove());
      app.talk = -1;
    }
    nextPart();
  } catch { /* Then only the first part counts. */ } finally { carry.judging = false; }
}

// longLeft guesses from the words, because the sound may not all be made yet.
const longLeft = () => speaking() && speaker.text.split(' ').length * 360 - (speaker.began ? Date.now() - speaker.began : 0) > LONG;

// nextPart asks what they added, once the request before it is over. Its answer
// comes after what Venus is still saying.
function nextPart() {
  const next = carry.next;
  carry.next = null;
  if (!next || asking) return;
  Object.assign(carry, { last: next.last, until: listenUntil(next.last), peak: next.peak });
  ask(next.text, true, next.first, false, speaking() || !next.first);
}

/* A speech service can hear the words as they are spoken. Then Core decides when
   the request is over, and goes on listening for what they add. */

let live = null;

function goLive(frames) {
  const ws = new WebSocket(`${location.protocol === 'https:' ? 'wss' : 'ws'}://${location.host}/api/listen`);
  const mine = live = { ws, frames: [], first: '', going: false, peak: 0, recent: [], crowd: false };
  ws.onopen = () => { for (const f of mine.frames) ws.send(f); };
  ws.onclose = () => {
    if (live !== mine) return;
    if (!mine.first) mic.note = 'Venus lost the connection while listening. Try again.';
    endLive();
  };
  ws.onmessage = e => { if (live === mine) hearLive(JSON.parse(e.data)); };
  for (const f of frames) feedLive(f);
}

function feedLive(pcm, level = 0) {
  live.peak = Math.max(level, live.peak);
  live.recent.push(!!live.first && level > Math.max(.008, live.peak * .3)); // Core takes longer to be sure.
  if (live.recent.length > 6) live.recent.shift();
  live.frames.push(pcm);
  if (live.ws.readyState === WebSocket.OPEN) live.ws.send(pcm);
}

function endLive() {
  const was = live;
  live = null;
  was?.ws.close();
  resetTurn();
  renderMic();
  if (trial) trialClosed();
}

function hearLive(d) {
  if (d.so_far !== undefined) { mic.words = d.so_far; renderStatus(); return; }
  if (d.more !== undefined) {
    if (d.more && !live.going) { carry.since = Date.now(); if (trial) trialBegan(); }
    live.going = d.more;
    return;
  }
  const last = Date.now() - (d.ago || 0), open = mayCarry(); // Also when Venus finished before they did.
  if (d.text) {
    live.first = d.text;
    if (trial) { trialEnded({ score: d.sound, wait: 0, ends: 0, by: d.by, text: d.text, frames: live.frames }, d.ago); return; }
    mic.awake = 0;
    Object.assign(carry, { last, until: listenUntil(last, d.sound), peak: live.peak });
    ask(d.text, true, '', d.crowd);
  } else if (d.whole) {
    live.going = false;
    if (trial) { trialMore(d.second); return; }
    if (open) addMore(d.second, last, live.peak, d.whole);
  } else {
    if (d.error) mic.note = d.error;
    endLive();
  }
}

function resetTurn() {
  turnBuffer.pause?.stop.abort();
  Object.assign(turnBuffer, { before: [], frames: null, peak: 0, voiced: 0, silent: 0, recent: [], pause: null });
}

function setMic(state) {
  if (mic.state === state) return;
  mic.state = state;
  renderMic(); renderStatus();
}

// hearFrame finds where a sentence starts and ends. Nothing leaves the browser until
// they start talking after waking Venus, which doesn't listen while it thinks or talks.
const PAUSE = 200, LONGEST = 19000;

// background is how loud the room is, such as what's left of the music in the
// microphone or a TV, from the two seconds before the last moment, which can be
// the start of speech. It is kept while Venus thinks and talks. Until it is
// known, only a clear voice counts over music.
function background() {
  const t = turnBuffer, m = status?.music;
  if (m?.on && t.volume && m.volume && t.volume !== m.volume) t.levels = t.levels.map(l => l * (m.volume / t.volume) ** 2);
  if (m?.on) t.volume = m.volume;
  const past = t.levels.slice(0, -10);
  // Talk just before they wake Venus isn't the room's noise, so then its quieter moments count.
  const part = !trial && awake() ? .3 : .9;
  return past.length < 20 ? (m?.on ? .035 : 0) : Math.min(past.sort((a, b) => a - b)[Math.floor(past.length * part)], .05);
}

function hearFrame(frame) {
  if (!mic.on) return;
  for (const f of withoutVoice(frame)) hearNext(f);
}

function hearNext({ pcm, level, none }) {
  const t = turnBuffer;
  const more = mayCarry();
  if (carry.first && !more) { // It's over, so the next words are a new request.
    carry.first = '';
    if (live?.first) endLive();
    t.tail = overVoice.at > speaker.began && Date.now() - overVoice.loud < 1000;
  }
  if (!more && (asking || speaking() || Date.now() < speaker.quiet)) {
    if (live) endLive();
    if (t.frames || t.before.length) resetTurn();
    t.tail = Date.now() - overVoice.loud < 1000;
    setMic(busy());
    return;
  }
  if (t.tail) { // The rest of what somebody said while Venus talked isn't a request.
    t.tail = Date.now() - overVoice.soft < 500;
    return;
  }
  if (live) {
    setMic(live.going || !more ? 'capturing' : busy());
    feedLive(pcm, level);
    return;
  }
  if (none && !t.frames) { // Says nothing about how loud the room is.
    setMic(busy());
    t.before.push(pcm);
    if (t.before.length > 14) t.before.shift();
    t.recent = [];
    return;
  }
  t.floor = Math.min(level < t.floor ? level : t.floor * 1.01 + 1e-6, .03);
  if (!t.frames) {
    setMic(busy());
    t.before.push(pcm);
    if (t.before.length > 14) t.before.shift();
    t.levels.push(level);
    if (t.levels.length > 72) t.levels.shift();
    if (!more && !awake()) { t.recent = []; return; }
    const back = background();
    t.recent.push(level > Math.max(.012, t.floor * 3.5, back * 1.6));
    if (t.recent.length > 6) t.recent.shift();
    if (t.recent.filter(Boolean).length < 4 || more && (app.hears || carry.judging || Date.now() > carry.until)) return;
    if (more) carry.since = Date.now();
    t.frames = t.before; t.before = []; t.voiced = 4; t.silent = 0; t.recent = []; t.back = back; t.voice = 0; t.levels.splice(-10);
    mic.note = '';
    if (app.hears) { mic.words = ''; goLive(t.frames); resetTurn(); setMic('capturing'); return; }
    if (trial) trialBegan();
    setMic('capturing');
    return;
  }
  t.frames.push(pcm);
  t.peak = Math.max(level, t.peak);
  t.voice = Math.max(level, t.voice * .995); // Anything far quieter than their voice is something else.
  const loud = level > Math.max(.008, t.floor * 2.5, t.back * 1.4, t.voice * .1), full = t.frames.length * FRAME_MS > LONGEST;
  t.recent.push(loud);
  if (t.recent.length > 6) t.recent.shift();
  // Once a pause is being judged, a click or a breath doesn't end it. A word does.
  if (loud && !full && (!t.pause || t.recent.filter(Boolean).length >= 3)) {
    if (trial && t.pause) trialWent(t.pause, t.silent);
    t.voiced++; t.silent = 0;
    t.pause?.stop.abort();
    t.pause = null;
    setMic('capturing');
  } else t.silent += FRAME_MS;
  if ((t.silent >= PAUSE || full) && !t.pause) {
    if (t.voiced * FRAME_MS < 220) { if (t.silent >= 800) resetTurn(); return; }
    t.pause = judge(t.frames);
  }
  if (t.pause) settle(full);
}

const joined = frames => {
  const audio = new Int16Array(frames.length && frames.length * frames[0].length);
  frames.forEach((f, i) => audio.set(f, i * f.length));
  return audio;
};

// judge asks whether the sentence sounds finished, and starts on its words, so
// they are ready by the time that is clear. Gemini's ears have a daily limit, so
// they wait until then.
function judge(frames) {
  const p = { stop: new AbortController(), score: app.turns ? null : 1, text: null, wait: 0, ends: 0, hearing: false, frames };
  if (app.turns) {
    sendAudio('/api/turn', joined(frames.slice(-249)), p.stop.signal).then(d => { p.score = d.finished; }, () => { p.score = 1; p.plain = true; });
  }
  p.hear = () => {
    p.hearing = true;
    const from = Date.now();
    sendAudio('/api/hear', joined(frames), p.stop.signal).then(d => { p.text = d.text; p.wait = d.wait; p.ends = d.ends; p.took = Date.now() - from; }, err => {
      if (err.name === 'AbortError') return;
      p.text = '';
      p.error = err instanceof TypeError || err.name === 'TimeoutError' ? 'Can’t reach Core. Check that it’s running.' : err.message;
    });
  };
  if (app.ears_local) p.hear();
  return p;
}

async function sendAudio(path, audio, signal) {
  const limit = AbortSignal.any([signal, AbortSignal.timeout(path === '/api/turn' ? 3000 : 35000)]);
  const res = await fetch(path, { method: 'POST', signal: limit, headers: { 'Content-Type': 'audio/L16' }, body: audio });
  const data = await res.json();
  if (!res.ok) throw new Error(data.error || 'That wasn’t understood. Try again.');
  return data;
}

const sooner = p => p.ends && (p.ends <= 800 || p.score >= .1);

// patience is how much silence ends a sentence, in ms.
function patience(p) {
  if (!app.turns) return p.wait || 800;
  if (p.plain) return p.wait || 1500; // It should have been judged, so don't guess that they finished.
  if (p.score >= .5) return p.wait || 400;
  // The words are whole. A question also has to sound like it could be over.
  if (sooner(p)) return p.ends;
  return p.wait || p.score < .1 ? 3000 : 2000;
}

// settle ends the sentence once the silence is long enough.
function settle(full) {
  const t = turnBuffer, p = t.pause;
  if (p.score === null && !full) return;
  const over = full || t.silent >= patience(p);
  if (over && !p.hearing) p.hear();
  if (p.text === null) {
    if (over) setMic('thinking');
    return;
  }
  if (!over && t.silent < patience(p)) return;
  const text = p.text, last = Date.now() - t.silent, peak = t.peak, more = mayCarry();
  if (p.error && !more) mic.note = p.error;
  if (trial) trialEnded(p, t.silent);
  resetTurn();
  renderMic();
  if (more) { if (text) addMore(text, last, peak); return; }
  if (!text || trial) { setMic(resting()); return; }
  mic.awake = 0;
  Object.assign(carry, { last, until: listenUntil(last), peak });
  ask(text, true);
}

async function wakePi() {
  mic.note = '';
  try { await call('POST', '/api/wake', {}); } catch (err) { mic.note = err.message; }
  renderMic();
}

function renderMic() {
  if (!app?.virtual) return;
  const b = $('mic');
  b.textContent = mic.opening ? 'Opening the microphone…' : !trial ? 'Hey Venus' : mic.on ? 'Stop listening' : 'Start talking';
  b.disabled = mic.opening || !onPi() && !app.ears && !app.hears;
  b.classList.toggle('primary', !trial || !mic.on);
  if (trial) b.setAttribute('aria-pressed', mic.on); else b.setAttribute('aria-keyshortcuts', 'Space');
  $('mic-off').hidden = !mic.on || !!trial;
  $('skip').hidden = !speaking();
  loudness();
  $('mic-note').textContent = mic.note || (onPi() ? 'The Pi listens and answers. Press Space or the button, or say “Hey Venus” if it has the wake word. ' : '') + (!app.ears && !app.hears ? 'Venus can’t hear yet. Set up Whisper or a Gemini key.'
    : (app.hears && !app.hears_local ? `From when you start talking until Venus has answered, recordings go to ${app.hears}. Questions go to Google’s Gemini as text` : app.ears_local ? `Recordings${app.mouth_local ? ' and the voice' : ''} stay on this computer. Questions go to Google’s Gemini as text` : 'While it listens, recordings go to Google’s Gemini')
      + (app.mouth && !app.mouth_local ? ', and answers to ElevenLabs.' : '.') + (app.mommy ? ' In mommy mode, answers go to Fish Audio.' : ''));
  $('mic-note').classList.toggle('error', !!mic.note);
}

/* ---------- music ---------- */

const tune = { ctx: null, out: null, timer: 0, next: 0, step: 0, song: '', mine: false, seed: 1 };
const DUCKED = .2; // While somebody or Venus talks.
let volumeHold = 0;

// Only one open page makes the sound.
function openTune() {
  if (tune.ctx || !status?.music?.pretend) return;
  tune.ctx = new AudioContext();
  tune.out = tune.ctx.createGain();
  tune.out.gain.value = 0;
  tune.out.connect(tune.ctx.destination);
  if (navigator.locks) navigator.locks.request('venus-music', () => { tune.mine = true; playTune(); return new Promise(() => {}); });
  else tune.mine = true;
}

const ducking = () => !!asking || speaking() || ['listening', 'capturing', 'thinking'].includes(mic.state);

let ducked = false;
function loudness() {
  const m = status?.music;
  // Core turns a real player down. It forgets by itself after 30 seconds.
  const want = !!m?.on && !m.pretend && mic.on && ducking();
  if (want !== ducked) {
    ducked = want;
    call('POST', '/api/music', { do: want ? 'duck' : 'unduck' }).catch(() => {});
  }
  if (!tune.ctx || !m) return;
  const gain = m.on && tune.mine ? (m.volume / 100) ** 2 * (ducking() ? DUCKED : 1) : 0;
  tune.out.gain.setTargetAtTime(gain, tune.ctx.currentTime, .06);
}

// The made-up tune differs for each song, and has no words the microphone could hear.
function playTune() {
  const m = status?.music;
  if (!tune.ctx || !m) return;
  loudness();
  if (!m.on || !tune.mine) { clearInterval(tune.timer); tune.timer = 0; return; }
  const song = m.title + m.artist;
  if (song !== tune.song) {
    tune.song = song; tune.step = 0;
    tune.seed = [...song].reduce((h, c) => (h * 31 + c.codePointAt(0)) >>> 0, 7);
  }
  if (tune.timer) return;
  tune.ctx.resume();
  tune.next = tune.ctx.currentTime + .1;
  const scale = [0, 2, 4, 7, 9, 12, 14, 16], roots = [0, -3, 5, 7];
  const note = (semitones, at, long, gain, type) => {
    const o = tune.ctx.createOscillator(), g = tune.ctx.createGain();
    o.type = type; o.frequency.value = 220 * 2 ** (semitones / 12);
    g.gain.setValueAtTime(0, at); g.gain.linearRampToValueAtTime(gain, at + .02); g.gain.exponentialRampToValueAtTime(.0005, at + long);
    o.connect(g).connect(tune.out); o.start(at); o.stop(at + long + .02);
  };
  const more = () => {
    const beat = 60 / (84 + tune.seed % 48) / 2, key = tune.seed % 7;
    if (tune.next < tune.ctx.currentTime) tune.next = tune.ctx.currentTime + .05; // The tab was asleep.
    while (tune.next < tune.ctx.currentTime + 1.5) {
      const s = tune.step++, root = key + roots[(s >> 3) % 4], pick = Math.imul(tune.seed ^ (s % 32) * 2654435761, 48271) >>> 0;
      if (s % 8 === 0) for (const n of [0, 4, 7]) note(root + n - 12, tune.next, beat * 8, .12, 'triangle');
      if (s % 4 === 0) note(root - 24, tune.next, beat * 3, .3, 'sine');
      if (pick % 10 < 7) note(key + 12 + scale[(pick >>> 8) % scale.length], tune.next, beat * 1.8, .16, 'triangle');
      tune.next += beat;
    }
  };
  more();
  tune.timer = setInterval(more, 250);
}

// songAt is how far in it is, by Core's clock.
const songAt = m => Math.min(m.at + (m.on ? (Date.now() + skew - new Date(status.now)) / 1000 : 0), m.long);

function renderMusic() {
  const m = status?.music;
  $('music').hidden = !m;
  if (!m) return;
  const put = (id, text) => { if ($(id).textContent !== text) $(id).textContent = text; };
  put('music-title', m.title || 'Nothing playing');
  put('music-note', [m.artist, m.title && !m.on ? 'Paused' : '', m.note].filter(Boolean).join(' · '));
  put('music-play', m.on ? 'Pause' : 'Play');
  $('music-back').disabled = $('music-next').disabled = !m.title;
  $('music-at').value = m.long ? songAt(m) / m.long : 0;
  if (Date.now() > volumeHold) $('music-volume').value = m.volume;
  playTune();
}

async function changeMusic(body) {
  openTune();
  try { status.music = await call('POST', '/api/music', body); status.now = new Date(Date.now() + skew).toISOString(); renderMusic(); return true; } catch (err) { $('music-note').textContent = err.message; }
}

/* ---------- TV ---------- */

let tvHold = 0; // Until when a volume being dragged is left alone.

function renderTV() {
  const t = status?.tv;
  $('tv').hidden = !t;
  if (!t) return;
  const put = (id, text) => { if ($(id).textContent !== text) $(id).textContent = text; };
  $('tv-screen').classList.toggle('on', t.on);
  put('tv-app', t.on ? t.app || 'Home screen' : 'Off');
  put('tv-showing', [t.showing, t.paused ? 'Paused' : ''].filter(Boolean).join(' · '));
  put('tv-note', [t.note, t.muted ? 'Muted' : ''].filter(Boolean).join(' · '));
  put('tv-power', t.on ? 'Turn off' : 'Turn on');
  put('tv-play', t.paused ? 'Play' : 'Pause');
  $('tv-play').disabled = !t.on || !t.app;
  $('tv-home').disabled = !t.on || !t.app;
  $('tv-lyrics').disabled = !status.music?.title;
  $('tv-volume').disabled = !t.on || t.volume < 0;
  if (Date.now() > tvHold) $('tv-volume').value = Math.max(t.volume, 0);
}

// A refusal, such as Netflix ignoring commands, comes back as words.
async function changeTV(body) {
  const before = JSON.stringify(status.tv);
  try {
    const got = await call('POST', '/api/tv', body);
    status.tv = got.tv;
    renderTV();
    if (JSON.stringify(got.tv) === before) $('tv-note').textContent = got.said;
    return true;
  } catch (err) { $('tv-note').textContent = err.message; }
}

/* ---------- room ---------- */

const FLAPS = ' ABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789!@#$&()-+=;":%\'.,/?*';
const wallNow = { want: [], turning: 0 };

// Each flap turns through the letters in between, like the real board.
function turnFlaps(rows) {
  const box = $('room-board'), text = rows.map(r => r.padEnd(COLS)).join('');
  const words = rows.map(r => r.trim()).filter(Boolean).join(' ');
  box.setAttribute('aria-label', words ? `Board: ${words}` : 'The board is blank');
  if (!box.children.length) box.append(...Array.from({ length: 3 * COLS }, () => el('span')));
  wallNow.want = [...text];
  if (matchMedia('(prefers-reduced-motion: reduce)').matches || document.hidden) {
    [...box.children].forEach((cell, i) => { cell.textContent = wallNow.want[i].trim(); });
    return;
  }
  wallNow.turning ||= setInterval(() => {
    let left = 0;
    [...box.children].forEach((cell, i) => {
      const now = cell.textContent || ' ', want = wallNow.want[i] || ' ';
      if (now === want) { cell.classList.remove('turning'); return; }
      left++;
      const at = FLAPS.indexOf(now), next = FLAPS.includes(want) ? FLAPS[(at + 1) % FLAPS.length] : want;
      cell.classList.add('turning');
      cell.textContent = next.trim();
    });
    if (!left) { clearInterval(wallNow.turning); wallNow.turning = 0; }
  }, 35);
}

function renderRoomBoard() {
  if (!app?.virtual || !boardNow) return;
  turnFlaps(boardNow.lines);
  const text = boardNow.problem || '';
  if ($('room-board-note').textContent !== text) $('room-board-note').textContent = text;
}

function lampPicture() {
  const ns = 'http://www.w3.org/2000/svg', svg = document.createElementNS(ns, 'svg');
  svg.setAttribute('viewBox', '0 0 80 96');
  svg.setAttribute('aria-hidden', 'true');
  for (const [tag, attrs] of [['circle', { class: 'glow', cx: 40, cy: 62, r: 32 }], ['path', { class: 'cord', d: 'M40 0v26' }],
    ['path', { class: 'shade', d: 'M32 26h16l14 26H18z' }], ['circle', { class: 'bulb', cx: 40, cy: 58, r: 9 }]]) {
    const node = document.createElementNS(ns, tag);
    for (const [k, v] of Object.entries(attrs)) node.setAttribute(k, v);
    svg.append(node);
  }
  return svg;
}

const shown = l => l.color && l.color !== '#FFFFFF' ? l.color : WARM;

// The room takes on the light of its lamps.
function mood() {
  const sum = [0, 0, 0];
  let all = 0;
  for (const l of lights) {
    if (!l.on) continue;
    const n = parseInt(shown(l).slice(1), 16), part = l.brightness || 100;
    [n >> 16, n >> 8 & 255, n & 255].forEach((v, i) => { sum[i] += v * part; });
    all += part;
  }
  return all ? `rgb(${sum.map(v => Math.round(v / all)).join(' ')})` : WARM;
}

function renderLamps() {
  if (!app?.virtual || !lights || Date.now() < lightHold) return;
  const box = $('lamps');
  if (box.children.length !== lights.length) {
    box.replaceChildren(...lights.map(l => {
      const b = el('button', { type: 'button', className: 'lamp' }, lampPicture(), el('span', { className: 'name', textContent: l.name.replace('Living room light', 'Light') }), el('span', { className: 'level' }));
      b.setAttribute('role', 'switch');
      b.setAttribute('aria-label', l.name);
      b.addEventListener('click', () => { const now = lights.find(o => o.id === l.id); if (now) setLight(now, !now.on, 0); });
      const s = el('input', { type: 'range', min: 1, max: 100 });
      s.setAttribute('aria-label', `${l.name} brightness`);
      s.addEventListener('input', () => { lightHold = Date.now() + 3000; b.style.setProperty('--level', s.value / 100); b.querySelector('.level').textContent = `${s.value}%`; });
      s.addEventListener('change', () => { lightHold = 0; const now = lights.find(o => o.id === l.id); if (now) setLight(now, true, Number(s.value)); });
      const c = colorPicker(l.name, l.color, color => { const now = lights.find(o => o.id === l.id); if (now) setLight(now, true, 0, color); });
      const w = el('button', { type: 'button', className: 'plain-white', textContent: 'White' });
      w.setAttribute('aria-label', `${l.name} white`);
      w.addEventListener('click', () => { const now = lights.find(o => o.id === l.id); if (now) setLight(now, true, 0, '#FFFFFF'); });
      return el('li', {}, b, s, el('div', { className: 'tints', hidden: !l.colors }, c, w));
    }));
  }
  lights.forEach((l, i) => {
    const [b, s, t] = box.children[i].children, level = l.on ? l.brightness || 100 : 0, color = shown(l);
    b.style.setProperty('--tint', color);
    t.firstChild.value = color.toLowerCase();
    b.setAttribute('aria-checked', l.on);
    b.style.setProperty('--level', level / 100);
    b.querySelector('.level').textContent = l.on ? `${level}%` : 'Off';
    s.value = level || 1;
    s.disabled = !l.on;
  });
  $('scene').style.setProperty('--mood', mood());
  $('scene').style.setProperty('--ambient', lights.reduce((sum, l) => sum + (l.on ? l.brightness || 100 : 0), 0) / 100 / lights.length);
}

function renderDoor() {
  const d = status?.door;
  if (!app?.virtual || !d) return;
  if (app.residents && $('door-in-wrap').hidden) {
    $('door-in').append(...app.residents.map(name => el('option', { value: name, textContent: name })));
    $('door-in-wrap').hidden = false;
  }
  $('door').classList.toggle('open', d.open);
  $('door-state').textContent = `${d.open ? 'Open' : 'Closed'} since ${new Date(d.since).toLocaleTimeString([], { hour: 'numeric', minute: '2-digit' })}`;
  $('door-move').textContent = d.open ? 'Close the door' : 'Open the door';
}

// The newest question and answer, under the room.
function showSaid(question, answer, kind = '') {
  if (!app?.virtual) return;
  $('said').hidden = false;
  $('said-q').textContent = question;
  $('said-a').textContent = answer;
  $('said-a').className = kind;
}

/* ---------- front door ---------- */

const untilTime = at => new Date(at).toLocaleString([], { ...(new Date(at).toDateString() === new Date().toDateString() ? {} : { weekday: 'short' }), hour: 'numeric', minute: '2-digit' });
const ahead = at => at && new Date(at) > Date.now();
let entryProblem = '', guestsShown = '';

function renderEntry() {
  const e = status?.entry;
  $('entry').hidden = !app?.virtual || !e;
  if ($('entry').hidden) return;
  const party = ahead(e.party), guests = e.guests.filter(g => ahead(g.until));
  const text = entryProblem || [
    ahead(e.open) ? 'Unlocked.' : 'Locked.',
    e.last && e.last !== 'Unlocked' ? `${e.last}.` : '',
    e.waiting.length ? `${e.waiting.join(', ')} waiting at the door.` : '',
    party ? `Everyone is let in until ${untilTime(e.party)}.` : '',
  ].filter(Boolean).join(' ');
  if ($('entry-state').textContent !== text) $('entry-state').textContent = text;
  $('entry-party').textContent = party ? 'Stop letting everyone in' : 'Let everyone in for 4 hours';
  $('entry-guests-box').hidden = !guests.length;
  const key = JSON.stringify(guests);
  if (key === guestsShown) return;
  guestsShown = key;
  $('entry-guests').replaceChildren(...guests.map(g => {
    const li = document.createElement('li'), b = document.createElement('button');
    b.type = 'button'; b.textContent = 'Remove';
    b.setAttribute('aria-label', `Remove ${g.name}`);
    b.addEventListener('click', () => changeEntry({ do: 'remove', name: g.name }));
    li.append(`${g.name} until ${untilTime(g.until)}`, b);
    return li;
  }));
}

async function changeEntry(body) {
  try { status.entry = await call('POST', '/api/entry', body); entryProblem = ''; } catch (err) { entryProblem = err.message; }
  renderEntry();
  return !entryProblem;
}

function startRoom() {
  $('entry-unlock').addEventListener('click', () => changeEntry({ do: 'unlock' }));
  $('entry-party').addEventListener('click', () => changeEntry({ do: ahead(status.entry.party) ? 'party off' : 'party' }));
  $('entry-form').addEventListener('submit', async e => {
    e.preventDefault();
    if ($('entry-name').value.trim() && await changeEntry({ do: 'arrive', name: $('entry-name').value })) $('entry-name').value = '';
  });
  setInterval(renderEntry, 1000); // It locks itself, and party mode ends.
  $('mic').addEventListener('click', () => { if (!trial) wake(); else if (mic.on) { stopSpeaking(); closeMic(); } else openMic(); });
  $('mic-off').addEventListener('click', () => { stopSpeaking(); closeMic(); });
  addEventListener('keydown', wakeKey);
  addEventListener('pointerdown', () => { tabbed = false; });
  $('skip').addEventListener('click', stopSpeaking);
  addEventListener('keydown', e => { if (e.key === 'Escape' && speaking()) stopSpeaking(); });
  $('door-in').addEventListener('change', async e => {
    if (e.target.value) try { await call('POST', '/api/door', { in: e.target.value }); } catch (err) { $('door-state').textContent = err.message; }
    setTimeout(() => { $('door-in').value = ''; }, 1500); // So the same one can come home again.
  });
  $('door-move').addEventListener('click', async () => {
    try { status.door = await call('POST', '/api/door', { open: !status.door.open }); } catch (err) { $('door-state').textContent = err.message; return; }
    renderDoor();
  });
  for (const type of ['pointerdown', 'keydown']) addEventListener(type, () => { openTune(); tune.ctx?.resume(); playTune(); });
  $('music-play').addEventListener('click', () => changeMusic({ do: status.music.on ? 'pause' : 'resume' }));
  for (const b of document.querySelectorAll('[data-press]')) b.addEventListener('click', () => changeMusic({ do: b.dataset.press }));
  $('music-volume').addEventListener('input', e => { volumeHold = Date.now() + 3000; status.music.volume = Number(e.target.value); loudness(); });
  $('music-volume').addEventListener('change', async e => { await changeMusic({ do: 'volume', volume: Number(e.target.value) }); volumeHold = 0; });
  $('music-form').addEventListener('submit', async e => {
    e.preventDefault();
    if ($('music-want').value.trim() && await changeMusic({ do: 'play', text: $('music-want').value })) $('music-want').value = '';
  });
  $('tv-power').addEventListener('click', () => changeTV({ do: status.tv.on ? 'off' : 'on' }));
  $('tv-play').addEventListener('click', () => changeTV({ do: status.tv.paused ? 'play' : 'pause' }));
  $('tv-home').addEventListener('click', () => changeTV({ do: 'home' }));
  $('tv-lyrics').addEventListener('click', () => changeTV({ do: 'lyrics' }));
  $('tv-apps').addEventListener('click', e => { if (e.target.dataset.app) changeTV({ do: 'open', text: e.target.dataset.app }); });
  $('tv-volume').addEventListener('input', () => { tvHold = Date.now() + 3000; });
  $('tv-volume').addEventListener('change', async e => { await changeTV({ do: 'volume', volume: Number(e.target.value) }); tvHold = 0; renderTV(); });
  $('tv-form').addEventListener('submit', async e => {
    e.preventDefault();
    if ($('tv-want').value.trim() && await changeTV({ do: 'youtube', text: $('tv-want').value })) $('tv-want').value = '';
  });
  setInterval(() => { if (status?.music?.on && !$('room').hidden) $('music-at').value = songAt(status.music) / status.music.long; }, 1000);
  // A timer counting on the board changes it every few seconds.
  setInterval(() => { if (app?.virtual && !$('room').hidden) pollBoard(); }, 1000);
}
