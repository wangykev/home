'use strict';

/* The pretend living room of virtual mode, with this browser as Venus's
   microphone and speaker. app.js loads after this and calls startRoom(). */

const RATE = 16000;
const FRAME_MS = 32;
const later = ms => new Promise(done => setTimeout(done, ms));

/* ---------- speaker ---------- */

const speaker = { ctx: null, gen: 0, waiting: 0, chain: Promise.resolve(), nodes: new Set(), end: 0, quiet: 0, abort: null, words: null };
const speaking = () => speaker.waiting > 0;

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

// speakAloud carries on after what is being said when more is set.
function speakAloud(text, more) {
  if (!more) stopSpeaking();
  if (!text.trim()) return;
  const gen = speaker.gen;
  speaker.waiting++;
  speaker.chain = speaker.chain.then(async () => {
    if (gen !== speaker.gen) return;
    renderMic(); renderStatus();
    if (!app.mouth || !await playSpeech(text, gen)) await browserSpeech(text, gen);
  }).catch(() => {}).finally(() => {
    speaker.waiting--;
    speaker.quiet = Date.now() + 250; // Let the echo in the room fade.
    renderMic(); renderStatus();
  });
}

// playSpeech returns false if nothing was heard, so another voice can say it.
async function playSpeech(text, gen) {
  openSpeaker();
  for (let i = 0; i < 10 && speaker.ctx.state !== 'running'; i++) await later(50);
  if (speaker.ctx.state !== 'running') return false; // Not allowed before a click.
  speaker.abort = new AbortController();
  let played = false, odd = null;
  try {
    const res = await fetch('/api/say', { method: 'POST', signal: speaker.abort.signal,
      headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ text }) });
    if (!res.ok) return false;
    const reader = res.body.getReader();
    for (;;) {
      const { value, done } = await reader.read();
      if (done || gen !== speaker.gen) break;
      let bytes = value;
      if (odd !== null) { bytes = new Uint8Array(value.length + 1); bytes[0] = odd; bytes.set(value, 1); }
      odd = bytes.length % 2 ? bytes[bytes.length - 1] : null;
      const count = bytes.length >> 1;
      if (!count) continue;
      const view = new DataView(bytes.buffer, bytes.byteOffset), buffer = speaker.ctx.createBuffer(1, count, RATE), out = buffer.getChannelData(0);
      for (let i = 0; i < count; i++) out[i] = view.getInt16(i * 2, true) / 32768;
      const node = speaker.ctx.createBufferSource();
      node.buffer = buffer;
      node.connect(speaker.ctx.destination);
      const at = Math.max(speaker.ctx.currentTime + .08, speaker.end);
      node.start(at);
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

const mic = { on: false, opening: false, state: 'idle', note: '', stream: null, ctx: null };
const turnBuffer = { floor: .004 };

// soon gives up on something that should take a moment.
const soon = p => Promise.race([p, later(8000).then(() => { throw new Error('The microphone didn’t start. Press Start talking again, or reload the page.'); })]);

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
  Object.assign(mic, { on: false, state: 'idle', note, stream: null, ctx: null });
  resetTurn();
  renderMic(); renderStatus();
}

function resetTurn() {
  turnBuffer.pause?.stop.abort();
  Object.assign(turnBuffer, { before: [], frames: null, voiced: 0, silent: 0, recent: [], pause: null });
}

function setMic(state) {
  if (mic.state === state) return;
  mic.state = state;
  renderMic(); renderStatus();
}

// hearFrame finds where a sentence starts and ends. Nothing leaves the browser
// until a pause, and Venus doesn't listen while thinking or talking.
const PAUSE = 200, LONGEST = 19000;
function hearFrame({ pcm, level }) {
  if (!mic.on) return;
  const t = turnBuffer;
  if (asking || speaking() || Date.now() < speaker.quiet) {
    if (t.frames || t.before.length) resetTurn();
    setMic(speaking() ? 'speaking' : asking ? 'thinking' : 'follow_up');
    return;
  }
  t.floor = Math.min(level < t.floor ? level : t.floor * 1.01 + 1e-6, .03);
  if (!t.frames) {
    setMic('follow_up');
    t.before.push(pcm);
    if (t.before.length > 14) t.before.shift();
    t.recent.push(level > Math.max(.012, t.floor * 3.5));
    if (t.recent.length > 6) t.recent.shift();
    if (t.recent.filter(Boolean).length < 4) return;
    t.frames = t.before; t.before = []; t.voiced = 4; t.silent = 0; t.recent = [];
    mic.note = '';
    setMic('capturing');
    return;
  }
  t.frames.push(pcm);
  const loud = level > Math.max(.008, t.floor * 2.5);
  t.recent.push(loud);
  if (t.recent.length > 6) t.recent.shift();
  // Once a pause is being judged, a click or a breath doesn't end it. A word does.
  if (loud && (!t.pause || t.recent.filter(Boolean).length >= 3)) {
    t.voiced++; t.silent = 0;
    t.pause?.stop.abort();
    t.pause = null;
    setMic('capturing');
  } else t.silent += FRAME_MS;
  if (t.silent >= PAUSE && !t.pause) {
    if (t.voiced * FRAME_MS < 220) { if (t.silent >= 800) resetTurn(); return; }
    t.pause = judge(t.frames);
  }
  if (t.pause) settle(t.frames.length * FRAME_MS > LONGEST);
}

const joined = frames => {
  const audio = new Int16Array(frames.length * frames[0].length);
  frames.forEach((f, i) => audio.set(f, i * f.length));
  return audio;
};

// judge asks whether the sentence sounds finished, and starts on its words, so
// they are ready by the time that is clear. Gemini's ears have a daily limit, so
// they wait until then.
function judge(frames) {
  const p = { stop: new AbortController(), score: app.turns ? null : 1, text: null, wait: 0, hearing: false, frames };
  if (app.turns) {
    sendAudio('/api/turn', joined(frames.slice(-249)), p.stop.signal).then(d => { p.score = d.finished; }, () => { p.score = 1; p.plain = true; });
  }
  p.hear = () => {
    p.hearing = true;
    sendAudio('/api/hear', joined(frames), p.stop.signal).then(d => { p.text = d.text; p.wait = d.wait; }, err => {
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

// patience is how much silence ends a sentence, in ms.
function patience(p) {
  if (!app.turns || p.plain) return p.wait || 800;
  if (p.score >= .5) return p.wait || 400;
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
  const text = p.text;
  if (p.error) mic.note = p.error;
  resetTurn();
  renderMic();
  if (text) ask(text, true); else setMic('follow_up');
}

function renderMic() {
  if (!app?.virtual) return;
  const b = $('mic');
  b.textContent = mic.opening ? 'Opening the microphone…' : mic.on ? 'Stop listening' : 'Start talking';
  b.disabled = mic.opening || !app.ears;
  b.classList.toggle('primary', !mic.on);
  b.setAttribute('aria-pressed', mic.on);
  $('skip').hidden = !speaking();
  $('mic-note').textContent = mic.note || (!app.ears ? 'Venus can’t hear yet. Set up Whisper or a Gemini key.'
    : (app.ears_local ? `Recordings${app.mouth_local ? ' and the voice' : ''} stay on this computer. Questions go to Google’s Gemini as text` : 'While it listens, recordings go to Google’s Gemini')
      + (app.mouth && !app.mouth_local ? ', and answers to ElevenLabs.' : '.'));
  $('mic-note').classList.toggle('error', !!mic.note);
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

function startRoom() {
  $('mic').addEventListener('click', () => { if (mic.on) { stopSpeaking(); closeMic(); } else openMic(); });
  $('skip').addEventListener('click', stopSpeaking);
  addEventListener('keydown', e => { if (e.key === 'Escape' && speaking()) stopSpeaking(); });
  $('door-move').addEventListener('click', async () => {
    try { status.door = await call('POST', '/api/door', { open: !status.door.open }); } catch (err) { $('door-state').textContent = err.message; return; }
    renderDoor();
  });
  // A timer counting on the board changes it every few seconds.
  setInterval(() => { if (app?.virtual && !$('room').hidden) pollBoard(); }, 1000);
}
