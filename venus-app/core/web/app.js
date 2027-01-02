'use strict';

const $ = id => document.getElementById(id);
const el = (tag, props = {}, ...kids) => {
  const node = Object.assign(document.createElement(tag), props);
  node.append(...kids);
  return node;
};

const STATES = {
  offline:   ['Voice is offline', 'You can still type to Venus here.'],
  idle:      ['Ready', 'Say “Hey Venus”.'],
  listening: ['Listening', 'Waiting for you to speak.'],
  capturing: ['Hearing you', 'Pause when you’re done.'],
  thinking:  ['Thinking', 'Working on an answer.'],
  speaking:  ['Answering', ''],
  follow_up: ['Listening for more', 'Ask again without “Hey Venus”.'],
  muted:     ['Microphone off', 'It’s muted or unavailable.'],
  error:     ['Problem', ''],
};
const STOCK = { idle: '#000000', listening: '#2684FF', capturing: '#0066FF', thinking: '#A855F7',
  speaking: '#22C55E', follow_up: '#38BDF8', muted: '#FF3030', error: '#FF9500' };
const TRIES = ['What is the capital of France?', 'How long should I boil pasta?', 'Tell me a joke'];
const LIVE_TRY = ['Give me a news rundown', 'How did the stock market do today, and why?'];
const BOARD_TRY = 'Show me how long to boil pasta';

let app = null;       // Last full state from Core.
let status = null;    // Live part of it.
let source = null;
let asking = null;    // AbortController for the open question.
let answered = 0;     // Until when the ring shows a typed answer.
let memoryEnds = 0;
let draft = null;     // Unsaved settings.
let preview = null;   // A ring color being edited.

/* ---------- requests ---------- */

// early gets the start of an answer whose rest takes longer, or with wait set,
// something to say meanwhile.
async function call(method, path, body, signal, early) {
  let res;
  try {
    // A request can hang forever when the network changes under the browser.
    res = await fetch(path, { method, signal: signal || AbortSignal.timeout(30000), headers: { 'Content-Type': 'application/json' },
      body: body === undefined ? undefined : JSON.stringify(body) });
  } catch (err) {
    if (err.name === 'AbortError') throw err;
    throw new Error('Can’t reach Core. Check that it’s running.');
  }
  let data = {};
  try {
    if (early && res.ok) {
      const reader = res.body.pipeThrough(new TextDecoderStream()).getReader();
      let text = '';
      for (;;) {
        const { value, done } = await reader.read();
        if (done) break;
        text += value;
        for (let end; (end = text.indexOf('\n')) >= 0; text = text.slice(end + 1)) {
          data = JSON.parse(text.slice(0, end));
          if (data.early || data.wait) early(data.early || data.wait, data.voice, !!data.wait);
        }
      }
      if (!data.exchange && !data.error) data = { error: 'Core stopped before the answer was finished. Try again.' };
    } else data = await res.json();
  } catch (err) {
    if (err.name === 'AbortError') throw err;
    if (early) data = { error: 'Lost the connection to Core. Try again.' };
  }
  if (res.status === 401) { boot(); throw new Error('You were signed out. Sign in again.'); }
  if (!res.ok || data.error) throw new Error(data.error || 'Something went wrong. Try again.');
  return data;
}

/* ---------- start, sign in, live updates ---------- */

let retry = 0;
async function boot() {
  clearTimeout(retry);
  if (source) { source.close(); source = null; }
  let next;
  try {
    next = await call('GET', '/api/state');
  } catch {
    if (app && !app.lock) $('link').hidden = false; else gate('down');
    retry = setTimeout(boot, 3000);
    return;
  }
  const first = !app || app.lock;
  app = next;
  $('demo').hidden = !app.demo;
  $('link').hidden = true;
  $('signout').hidden = !app.signed_in || !!app.lock;
  if (app.lock) { gate(app.lock); return; }
  $('gate').hidden = true;
  $('app').hidden = false;
  memoryEnds = app.remembered ? Date.now() + app.memory_ms : 0;
  $('composer').hidden = $('composer').nextElementSibling.hidden = !canAsk();
  $('board-on').hidden = !app.board;
  $('board-off').hidden = !!app.board;
  $('lights-on').hidden = !app.home;
  $('tab-room').hidden = $('mic-dock').hidden = !app.virtual;
  startTrial();
  renderMic();
  if (!asking) renderLog();
  if (!draft || first) { draft = null; renderSettings(); }
  apply(app.status);
  listen();
  if (first) showTab(location.hash.slice(1) || (app.virtual ? 'room' : 'talk'), false);
}

// Board commands work without Gemini.
const canAsk = () => app.chat || app.board || app.home;

function gate(which) {
  $('app').hidden = true;
  $('gate').hidden = false;
  for (const id of ['login', 'setup', 'down']) $(id).hidden = id !== which;
  if (which === 'login') $('password').focus();
}

function listen() {
  source = new EventSource('/api/live');
  source.onmessage = e => { $('link').hidden = true; apply(JSON.parse(e.data)); };
  source.onerror = () => {
    $('link').hidden = false;
    // The browser retries a dropped connection itself, but not a refusal.
    if (source.readyState === EventSource.CLOSED) { clearTimeout(retry); retry = setTimeout(boot, 2000); }
  };
}

$('login').addEventListener('submit', async e => {
  e.preventDefault();
  const button = e.target.querySelector('button');
  button.disabled = true;
  $('login-error').textContent = '';
  try {
    await call('POST', '/api/login', { password: $('password').value });
    $('password').value = '';
    await boot();
  } catch (err) {
    $('login-error').textContent = err.message;
    $('password').select();
  } finally { button.disabled = false; }
});

$('signout').addEventListener('click', async () => {
  try { await call('POST', '/api/logout', {}); } catch { /* boot shows the result */ }
  $('log').replaceChildren();
  draft = null;
  boot();
});

/* ---------- status ---------- */

function buildRing() {
  const ns = 'http://www.w3.org/2000/svg';
  const add = (parent, tag, attrs) => {
    const node = document.createElementNS(ns, tag);
    for (const [k, v] of Object.entries(attrs)) node.setAttribute(k, v);
    parent.append(node);
    return node;
  };
  const ring = $('ring');
  const glow = add(add(ring, 'defs', {}), 'radialGradient', { id: 'glow' });
  add(glow, 'stop', { offset: '25%', 'stop-opacity': .55 });
  add(glow, 'stop', { offset: '100%', 'stop-opacity': 0 });
  add(ring, 'circle', { class: 'body', cx: 100, cy: 100, r: 99 });
  add(ring, 'circle', { class: 'lip', cx: 100, cy: 100, r: 60 });
  for (const [x, y] of [[100, 72], [128, 100], [100, 128], [72, 100]]) add(ring, 'circle', { class: 'port', cx: x, cy: y, r: 2.4 });
  const dark = add(ring, 'g', {});
  const lights = add(ring, 'g', { class: 'lights' });
  for (let i = 0; i < 12; i++) {
    const a = (i * 30 - 90) * Math.PI / 180;
    const at = { cx: (100 + 80 * Math.cos(a)).toFixed(2), cy: (100 + 80 * Math.sin(a)).toFixed(2) };
    add(dark, 'circle', { class: 'off', r: 6, ...at });
    add(lights, 'circle', { class: 'halo', r: 16, ...at });
    add(lights, 'circle', { class: 'on', r: 6, ...at });
  }
}

// Everyone shares one conversation, so other people's questions show up here.
let catching = false;
async function catchUp() {
  if (asking || catching || !status || status.talk === app.talk) return;
  catching = true;
  try {
    const next = await call('GET', '/api/state');
    if (asking || next.lock) return;
    app.exchanges = next.exchanges;
    app.remembered = next.remembered;
    app.talk = next.talk;
    memoryEnds = next.remembered ? Date.now() + next.memory_ms : 0;
    renderLog();
  } catch { /* The next update tries again. */ } finally { catching = false; }
}

/* ---------- timers ---------- */

let skew = 0;          // How far this device's clock is from Core's.
// The Pi's microphone and speaker are in use, so this page stays quiet.
const onPi = () => !!app?.virtual && !!status && status.voice.state !== 'offline' && !mic.on;
let rang = new Set();  // Timers already announced here.
let sound = null;

function chime() {
  speaker.quiet = Date.now() + 1000; // So the microphone doesn't take it for speech.
  try {
    sound ||= new AudioContext();
    sound.resume();
    [880, 1175, 1568].forEach((hz, i) => {
      const o = sound.createOscillator(), g = sound.createGain(), at = sound.currentTime + i * .18;
      o.frequency.value = hz;
      g.gain.setValueAtTime(.0001, at);
      g.gain.exponentialRampToValueAtTime(.25, at + .02);
      g.gain.exponentialRampToValueAtTime(.0001, at + .5);
      o.connect(g).connect(sound.destination);
      o.start(at); o.stop(at + .55);
    });
  } catch { /* No sound here. The timer still shows. */ }
}
// Browsers allow sound only after a click or a key.
const unlock = () => { try { sound ||= new AudioContext(); sound.resume(); } catch { /* same */ } };
addEventListener('pointerdown', unlock, { once: true });
addEventListener('keydown', unlock, { once: true });

function clock(ms) {
  const s = Math.max(0, Math.ceil(ms / 1000)), two = n => String(n).padStart(2, '0');
  return s >= 3600 ? `${Math.floor(s / 3600)}:${two(Math.floor(s % 3600 / 60))}:${two(s % 60)}` : `${Math.floor(s / 60)}:${two(s % 60)}`;
}

function renderTimers() {
  const list = status?.timers || [];
  const box = $('timers');
  const plans = status?.plans || [];
  box.hidden = !list.length && !plans.length;
  const key = JSON.stringify([list.map(t => t.id + (t.done ? 'd' : '')), plans.map(p => [p.id, p.when, p.done])]);
  if (box.dataset.key !== key) {
    box.dataset.key = key;
    box.replaceChildren(...list.map(t => {
      const b = el('button', { type: 'button', className: 'quiet', textContent: t.done ? 'Stop' : 'Cancel' });
      b.setAttribute('aria-label', `${b.textContent} ${t.name}`);
      b.addEventListener('click', async () => {
        try { status.timers = (await call('POST', '/api/timers', { id: t.id })).timers; renderTimers(); } catch { /* the next update shows it */ }
      });
      return el('li', { className: t.done ? 'done' : '' }, el('span', { className: 'name', textContent: t.name }), el('span', { className: 'left' }), b);
    }), ...plans.map(planItem));
  }
  list.forEach((t, i) => { box.children[i].querySelector('.left').textContent = t.done ? 'Done' : clock(new Date(t.end) - Date.now() - skew); });
  for (const t of list.filter(t => t.done && !rang.has(t.id))) {
    rang.add(t.id);
    const text = `${/timer$/.test(t.name) ? 'Your ' + t.name : 'The timer for ' + t.name} is done.`;
    $('ringing').textContent = text;
    if (!onPi() && ($('speak').checked || mic.on)) say(text, true);
  }
}
const planName = p => p.text || (p.alarm ? 'Alarm' : 'Reminder');

function planItem(p) {
  const b = el('button', { type: 'button', className: 'quiet', textContent: p.done ? 'Dismiss' : 'Cancel' });
  b.setAttribute('aria-label', `${b.textContent} ${planName(p)}`);
  b.addEventListener('click', async () => {
    try { status.plans = (await call('POST', '/api/plans', { id: p.id })).plans; renderTimers(); } catch { /* the next update shows it */ }
  });
  return el('li', { className: p.done ? 'done' : '' }, el('span', { className: 'name', textContent: planName(p) }), el('span', { className: 'left', textContent: p.done ? 'Now' : p.when.replace(/^at /, '') }), b);
}

// Reminders are announced once, and not again when the page is reloaded later.
function announcePlans() {
  const ago = p => Date.now() + skew - new Date(p.at);
  for (const p of (status.plans || []).filter(p => p.done && p.say && !rang.has('p' + p.id))) {
    rang.add('p' + p.id);
    if (ago(p) > 30000) continue;
    $('ringing').textContent = p.say;
    if (!onPi() && ($('speak').checked || mic.on || !p.do)) say(p.say, true, null, p.voice);
  }
  return (status.plans || []).some(p => p.done && ago(p) < p.ring * 1000);
}

let beat = 0;
setInterval(() => {
  if (!status || app?.lock) return;
  renderTimers();
  const reminds = announcePlans();
  if (reminds || status.timers?.some(t => t.done && Date.now() + skew - new Date(t.end) < 120000)) { if (beat++ % 4 === 0 && !onPi() && !['listening', 'capturing'].includes(mic.state)) chime(); } else beat = 0;
}, 1000);

function apply(next) {
  status = next;
  skew = new Date(next.now) - Date.now();
  renderTimers();
  renderDoor();
  renderEntry();
  renderMusic();
  renderTV();
  catchUp();
  renderMic();
  renderStatus();
  if (next.events.length && next.events[next.events.length - 1].id !== lastEvent) { pollBar(); if (app.virtual) { pollBoard(); pollLights(); } }
  renderEvents();
}

function shownState() {
  if (preview) return preview;
  if (mic.on) return mic.state;
  if (app.virtual && speaking()) return 'speaking';
  const voice = status.voice.state;
  // A typed question shows on the ring here while Voice isn't using it.
  if (voice === 'offline' || voice === 'idle') {
    if (asking) return 'thinking';
    if (Date.now() < answered) return 'speaking';
  }
  return voice;
}

function renderStatus() {
  if (!status) return;
  const state = shownState();
  const colors = { ...STOCK, ...(draft || app.settings || {}).colors };
  const values = (draft || app.settings || {}).values || {};
  const color = state === 'offline' ? '#000000' : colors[state] || '#000000';
  const ring = $('ring');
  const lit = !/^#0{6}$/.test(color);
  if (lit) ring.style.setProperty('--led', color);
  ring.style.setProperty('--glow', lit ? 1 : 0);
  ring.style.setProperty('--breath', (values['ring.breath_ms'] || 1000) + 'ms');
  ring.style.setProperty('--dim', (values['ring.breath_min_percent'] || 60) / 100);
  ring.classList.toggle('breathing', lit && (state === 'thinking' || state === 'speaking'));
  const [title, note] = !app.virtual ? STATES[state] || [state, '']
    : state === 'offline' ? ['Microphone off', trial ? 'Press Start talking.' : 'Press Space and talk, or type.']
      : state === 'idle' ? ['Ready', mic.on ? 'Press Space, then talk.' : 'Press Space, or say “Hey Venus”.']
      : state === 'follow_up' ? ['Listening', 'Just talk. You don’t need “Hey Venus”.'] : state === 'capturing' && mic.words ? ['Hearing you', mic.words] : STATES[state] || [state, ''];
  const text = preview ? 'Previewing a color' : title;
  if ($('state').textContent !== text) $('state').textContent = text;
  $('state-note').textContent = preview ? `Shown while: ${title.toLowerCase()}` : state === 'offline' && !app.chat ? 'Nothing is connected to Core.' : note;

  const h = status.host;
  const rows = [['Gemini', app.demo && !app.real_chat ? 'Made-up answers' : app.chat ? 'Set up' : 'Not set up'],
    ['Web search', app.demo && !app.real_chat ? 'Off in the demo' : app.live ? 'Set up' : 'Not set up'],
    ...(app.home ? [['Home Assistant', app.demo || app.virtual ? 'Pretend' : status.home === 'ok' ? 'Connected' : 'Problem', status.home !== 'ok']] : []),
    ['Board', app.demo || app.virtual ? 'Pretend' : app.board ? 'Set up' : 'Not set up'],
    ['Spoken requests', String(status.voice.turns)], ['Running for', span(h.uptime_s)]];
  if (h.temp_c !== undefined) rows.push(['Pi temperature', `${Math.round(h.temp_c)} °C`, h.temp_c >= 80]);
  if (h.load !== undefined) rows.push(['Load', h.load.toFixed(2)]);
  if (h.mem_total_mb) rows.push(['Memory', `${(h.mem_used_mb / 1024).toFixed(1)} of ${(h.mem_total_mb / 1024).toFixed(1)} GB`,
    h.mem_used_mb / h.mem_total_mb > .92]);
  $('facts').replaceChildren(...rows.map(([k, v, warn]) =>
    el('div', {}, el('dt', { textContent: k }), el('dd', { textContent: v, className: warn ? 'warn' : '' }))));
}

function span(s) {
  if (s < 60) return 'Under a minute';
  const d = Math.floor(s / 86400), h = Math.floor(s % 86400 / 3600), m = Math.floor(s % 3600 / 60);
  return d ? `${d} d ${h} h` : h ? `${h} h ${m} min` : `${m} min`;
}

let lastEvent = -1;
function renderEvents() {
  const newest = status.events.length ? status.events[status.events.length - 1].id : 0;
  if (newest === lastEvent) return;
  lastEvent = newest;
  const today = new Date().toDateString();
  $('events').replaceChildren(...status.events.slice().reverse().map(e => {
    const at = new Date(e.at);
    const time = at.toLocaleTimeString([], { hour: 'numeric', minute: '2-digit' });
    const day = at.toDateString() === today ? '' : at.toLocaleDateString([], { month: 'short', day: 'numeric' }) + ' ';
    return el('li', {}, el('time', { textContent: day + time, dateTime: e.at, title: at.toLocaleString() }),
      el('span', { textContent: e.text, className: e.level }));
  }));
}

$('details').addEventListener('click', e => {
  const open = e.target.closest('.side').classList.toggle('show-facts');
  e.target.setAttribute('aria-expanded', open);
});

/* ---------- talk ---------- */

function renderLog() {
  const list = app.exchanges.map((x, i) => turn(x, i));
  $('log').replaceChildren(...(list.length ? list.flat() : [emptyLog()]));
  $('clear').hidden = !list.length;
  toBottom();
  renderMemory();
}

function emptyLog() {
  if (!app.chat) {
    return el('div', { className: 'empty' }, el('h2', { textContent: 'Gemini isn’t set up yet' }),
      el('p', {}, 'Save your Gemini API key in a file on the computer running Core, set ',
        el('code', { textContent: 'VENUS_GEMINI_KEY_FILE' }), ' to its path, then restart Core.'));
  }
  const tries = el('div', { className: 'tries' }, ...(app.live ? LIVE_TRY : []).concat(TRIES).slice(0, app.board ? 2 : 3).concat(app.board ? BOARD_TRY : []).map(t => {
    const b = el('button', { type: 'button', textContent: t });
    b.addEventListener('click', () => ask(t));
    return b;
  }));
  return el('div', { className: 'empty' }, el('h2', { textContent: 'Ask Venus something' }),
    el('p', { textContent: app.demo && !app.real_chat ? 'Demo answers are made up and nothing is sent anywhere.'
      : 'What you type goes to Google’s Gemini. Keep private details out.' }), tries);
}

function turn(x, i) {
  const nodes = [];
  if (x.fresh && i > 0) nodes.push(el('div', { className: 'break', textContent: 'New conversation' }));
  const copy = el('button', { type: 'button', className: 'quiet', textContent: 'Copy' });
  copy.addEventListener('click', async () => {
    copy.textContent = await copyText(x.answer) ? 'Copied' : 'Couldn’t copy';
    setTimeout(() => { copy.textContent = 'Copy'; }, 1600);
  });
  const meta = el('div', { className: 'meta' },
    el('span', { textContent: `${x.note ? x.note + ' · ' : ''}${new Date(x.at).toLocaleTimeString([], { hour: 'numeric', minute: '2-digit' })} · ${(x.ms / 1000).toFixed(1)} s` }), copy);
  if (localVoice()) {
    const read = el('button', { type: 'button', className: 'quiet', textContent: 'Read aloud' });
    read.addEventListener('click', () => say(x.answer));
    meta.append(read);
  }
  const reply = [];
  if (x.to !== 'board' || !x.board || x.sources || x.queries) reply.push(el('div', { className: 'a', textContent: x.answer }));
  if (x.board) reply.push(flaps(center(x.board)));
  if (x.details) {
    const [title, ...rest] = x.details.split('\n');
    reply.push(el('details', { className: 'full' }, el('summary', { textContent: title }), el('div', { textContent: rest.join('\n') })));
  }
  const link = (text, href) => el('a', { textContent: text, href, target: '_blank', rel: 'noopener noreferrer' });
  const row = (label, links) => links.length && reply.push(el('p', { className: 'from' }, el('span', { textContent: label }), ...links));
  row('Sources', (x.sources || []).filter(s => s.url.startsWith('https://')).map(s => link(s.title, s.url)));
  row('Google', (x.queries || []).map(q => link(q, 'https://www.google.com/search?q=' + encodeURIComponent(q))));
  nodes.push(el('article', { className: 'turn' }, el('div', { className: 'q', textContent: x.question }), ...reply, meta));
  return nodes;
}

async function copyText(text) {
  // Browsers only offer the clipboard API on https or localhost.
  try { await navigator.clipboard.writeText(text); return true; } catch { /* fall through */ }
  const box = el('textarea', { value: text, className: 'sr' });
  document.body.append(box);
  box.select();
  let ok = false;
  try { ok = document.execCommand('copy'); } catch { /* reported by the caller */ }
  box.remove();
  return ok;
}

const toBottom = () => { $('log').scrollTop = $('log').scrollHeight; };

function renderMemory() {
  if (!app || app.lock) return;
  if (memoryEnds && Date.now() > memoryEnds) { memoryEnds = 0; app.remembered = 0; }
  const n = app.remembered;
  $('memory').textContent = !app.chat ? '' : n
    ? `Remembers the last ${n === 1 ? 'question' : n + ' questions'}`
    : app.board ? 'Remembers what’s on the board' : app.exchanges.length ? 'Your next question starts fresh' : '';
}

// spoken answers are read aloud. first is what this carries on from. after is for
// what they added to an answer, which Venus finishes first.
async function ask(text, spoken, first = '', crowd = false, after = false) {
  const aloud = () => spoken || $('speak').checked;
  text = text.trim();
  if (!text || asking || !canAsk()) return;
  if (!after) hush();
  asking = new AbortController();
  $('send').hidden = true;
  $('stop').hidden = false;
  $('clear').disabled = true;
  $('log').querySelector('.empty')?.remove();
  const answer = el('div', { className: 'a wait', textContent: 'Thinking…' });
  const pending = el('article', { className: 'turn' }, el('div', { className: 'q', textContent: text }), answer);
  $('log').append(pending);
  $('question').value = '';
  fit();
  toBottom();
  renderStatus();
  showSaid(text, 'Thinking…', 'note');
  const again = message => {
    const b = el('button', { type: 'button', className: 'quiet', textContent: 'Ask again' });
    b.addEventListener('click', () => { if (!asking) { pending.remove(); ask(text, spoken); } });
    answer.className = 'a error';
    answer.textContent = message;
    showSaid(text, message, 'error');
    pending.querySelector('.from')?.remove();
    pending.append(el('div', { className: 'meta' }, b));
  };
  let told = '', begun = false, shown = null, voiced = Promise.resolve();
  const signal = asking.signal;
  carry.first = spoken ? text : ''; carry.shown = null;
  const aloudLater = (words, more, who) => {
    const voice = spoken && words.trim() && !more && app.virtual && canSpeak(who) ? voiceFor(words, who) : null;
    voiced = voiced.then(() => !spoken || heldBack(signal)).then(ok => { if (ok && words) say(words, more || after, voice, who); else voice?.stop.abort(); });
  };
  try {
    const res = await call('POST', '/api/ask', { text, stream: true, spoken: !!spoken, first, crowd, also: after && !first }, signal, (start, who, wait) => {
      if (!wait) told = start;
      answer.className = wait ? 'a wait' : 'a';
      answer.textContent = start;
      if (!wait) pending.append(el('p', { className: 'from', textContent: 'Finding out more…' }));
      toBottom();
      if (wait) showSaid(text, start, 'note'); else showSaid(text, start);
      if (aloud()) { aloudLater(start, begun, who); begun = true; }
    });
    app.exchanges.push(res.exchange);
    app.remembered = res.remembered;
    memoryEnds = Date.now() + res.memory_ms;
    // Someone else may have asked something in between.
    if (res.talk === app.talk + 1) app.talk = res.talk;
    shown = carry.shown = turn(res.exchange, app.exchanges.length - 1);
    pending.replaceWith(...shown);
    answered = Date.now() + 2500;
    setTimeout(renderStatus, 2600);
    showSaid(text, res.exchange.to === 'board' ? 'On the board' : res.exchange.answer);
    const quiet = !aloud() || res.exchange.to === 'board';
    aloudLater(quiet ? '' : told ? res.exchange.answer.slice(told.length) : res.exchange.answer, begun, res.exchange.voice);
    await voiced;
    if (signal.aborted && carry.next) { app.exchanges.pop(); shown.forEach(n => n.remove()); app.talk = -1; }
  } catch (err) {
    if (carry.next?.first) { pending.remove(); app.talk = -1; } else if (err.name === 'AbortError') { again('Stopped.'); answer.className = 'a wait'; } else { again(err.message); if (spoken) { aloudLater(err.message, begun); await voiced; if (carry.next?.first) pending.remove(); } }
  } finally {
    asking = null;
    if (!speaking()) carry.first = '';
    $('send').hidden = false;
    $('stop').hidden = true;
    $('clear').disabled = false;
    $('clear').hidden = !app.exchanges.length;
    renderStatus();
    renderMemory();
    toBottom();
    if (carry.next) nextPart(); else catchUp();
    if (matchMedia('(hover: hover)').matches && !$('talk').hidden) $('question').focus();
  }
}

const bytes = text => new TextEncoder().encode(text.trim()).length;
function fit() {
  const q = $('question');
  q.style.height = 'auto';
  q.style.height = Math.min(q.scrollHeight + 2, 160) + 'px';
  const over = bytes(q.value) - 2048;
  $('count').textContent = over > 0 ? `Too long by about ${over} characters` : '';
  $('send').disabled = over > 0 || !q.value.trim() || !app || !canAsk();
}
$('question').addEventListener('input', fit);
$('question').addEventListener('keydown', e => {
  if (e.key === 'Enter' && !e.shiftKey && !e.isComposing) { e.preventDefault(); if (!$('send').disabled) ask($('question').value); }
});
$('composer').addEventListener('submit', e => { e.preventDefault(); if (!$('send').disabled) ask($('question').value); });
$('stop').addEventListener('click', () => asking?.abort());
$('clear').addEventListener('click', async () => {
  try {
    await call('POST', '/api/clear', {});
    hush();
    app.exchanges = []; app.remembered = 0; memoryEnds = 0;
    renderLog();
    $('question').focus();
  } catch (err) { $('memory').textContent = err.message; }
});
addEventListener('keydown', e => {
  if (e.key === '/' && !e.ctrlKey && !e.metaKey && !/^(INPUT|TEXTAREA)$/.test(document.activeElement.tagName) && app && !app.lock) {
    e.preventDefault(); showTab('talk'); $('question').focus();
  }
  if (e.key === 'Escape' && asking) asking.abort();
});

/* Only voices that run on this device, so answers aren't sent to a speech service. */
function localVoice() {
  const all = window.speechSynthesis?.getVoices().filter(v => v.localService && v.lang.startsWith('en')) || [];
  return all.find(v => v.default) || all[0];
}
const hush = () => stopSpeaking();
function say(text, more, made, who) { // more carries on after what is being said. made is its voice, if that was started early.
  if (app?.virtual) { speakAloud(text, more, made, who); return; }
  const voice = localVoice();
  if (!voice) return;
  if (!more) hush();
  const u = new SpeechSynthesisUtterance(text);
  u.voice = voice; u.lang = voice.lang;
  speechSynthesis.speak(u);
}
const storage = { get: k => { try { return localStorage.getItem(k); } catch { return null; } },
  set: (k, v) => { try { localStorage.setItem(k, v); } catch { /* private mode */ } } };
function voicesReady() {
  $('speak-wrap').hidden = !localVoice();
  if (app && !app.lock && !asking) renderLog();
}
if (window.speechSynthesis) speechSynthesis.addEventListener?.('voiceschanged', voicesReady);
$('speak').checked = storage.get('venus-speak') === '1';
$('speak').addEventListener('change', () => { storage.set('venus-speak', $('speak').checked ? '1' : '0'); if (!$('speak').checked) hush(); });

/* ---------- board ---------- */

const COLS = 16; // The board is 3 rows of 16. Same as boardCols in board.go.

// Center lines the way the Companion does.
function center(lines) {
  const top = Math.floor((3 - lines.length) / 2);
  return [0, 1, 2].map(i => {
    const text = lines[i - top] || '';
    return (' '.repeat(Math.floor((COLS - text.length) / 2)) + text).padEnd(COLS);
  });
}

function flaps(rows, box = el('div', { className: 'flaps', role: 'img' })) {
  const text = rows.map(r => r.trim()).filter(Boolean).join(' ');
  box.setAttribute('aria-label', text ? `Board: ${text}` : 'The board is blank');
  if (box.children.length !== 3 * COLS) box.replaceChildren(...Array.from({ length: 3 * COLS }, () => el('span')));
  rows.forEach((row, r) => { for (let c = 0; c < COLS; c++) {
    const cell = box.children[r * COLS + c], ch = (row[c] || ' ').trim();
    if (cell.textContent !== ch) cell.textContent = ch;
  } });
  return box;
}

let boardNow = null;   // What Core last said is showing.
let boardBusy = false;
let previewLines = null;

function renderBoard() {
  if (!app?.board) return;
  renderRoomBoard();
  const v = boardNow;
  flaps(previewLines ? center(previewLines) : v ? v.lines : ['', '', ''], $('board'));
  $('board').classList.toggle('draft', !!previewLines);
  let text = 'Checking the board…';
  if (previewLines) text = 'Preview, not on the board yet';
  else if (v?.problem) text = v.problem;
  else if (v) {
    const until = v.until && new Date(v.until).toLocaleTimeString([], { hour: 'numeric', minute: '2-digit' });
    text = { blank: 'Blank', other: 'Showing a message from something else', app: `Showing the ${v.app} app`,
      venus: until ? `Venus’s message, until ${until}` : 'Venus’s message, until something replaces it' }[v.source];
  }
  if ($('board-state').textContent !== text) $('board-state').textContent = text;
  $('board-state').classList.toggle('error', !previewLines && !!v?.problem);
  $('board-down').hidden = v?.source !== 'venus';
  $('board-clear').disabled = boardBusy || v?.source === 'blank' && !v.problem;
  for (const b of $('board-on').querySelectorAll('[data-do]:not(#board-clear)')) b.disabled = boardBusy;
  $('board-send').disabled = boardBusy || !previewLines?.length;
}

let boardAsk = 0;
async function pollBoard() {
  if (!app?.board || app.lock || $('home').hidden && $('room').hidden || document.hidden || boardBusy) return;
  const mine = ++boardAsk;
  let next;
  try { next = await call('GET', '/api/board'); } catch (err) { next = { lines: ['', '', ''], source: 'blank', problem: err.message }; }
  if (mine === boardAsk && !boardBusy) { boardNow = next; renderBoard(); }
}
setInterval(pollBoard, 5000);
document.addEventListener('visibilitychange', pollBoard);

async function changeBoard(body, done) {
  if (boardBusy) return;
  boardBusy = true;
  boardAsk++;
  $('board-note').className = 'note';
  $('board-note').textContent = 'Sending to the board…';
  renderBoard();
  try {
    boardNow = await call('POST', '/api/board', body);
    $('board-note').textContent = '';
    done?.();
  } catch (err) {
    $('board-note').className = 'error';
    $('board-note').textContent = err.message;
  }
  boardBusy = false;
  renderBoard();
}

let previewTimer = 0;
$('board-text').addEventListener('input', () => {
  clearTimeout(previewTimer);
  previewTimer = setTimeout(async () => {
    const text = $('board-text').value;
    let fit = null;
    if (text.trim()) {
      try { fit = await call('POST', '/api/board', { do: 'preview', text }); } catch { return; }
    }
    if (text !== $('board-text').value) return; // Typed on since.
    previewLines = fit && fit.lines;
    $('board-note').className = 'note';
    $('board-note').textContent = fit?.cut ? 'Too long for the board, so it’s cut short.'
      : fit && !fit.lines.length ? 'The board can’t show any of those characters.' : '';
    renderBoard();
  }, 150);
});
$('board-text').addEventListener('keydown', e => {
  if (e.key === 'Enter' && !e.shiftKey && !e.isComposing) { e.preventDefault(); if (!$('board-send').disabled) $('board-form').requestSubmit(); }
});
$('board-form').addEventListener('submit', e => {
  e.preventDefault();
  changeBoard({ do: 'message', text: $('board-text').value, minutes: Number($('board-time').value) },
    () => { $('board-text').value = ''; previewLines = null; });
});
$('board-on').addEventListener('click', e => {
  const b = e.target.closest('[data-do]');
  if (b) changeBoard({ do: b.dataset.do, text: b.dataset.text || '' });
});

/* ---------- lights ---------- */

let lights = null;
let lightBusy = '';     // The light being changed.
let lightError = '';
let lightHold = 0;      // Don't redraw a slider while it's being dragged.

function renderLights() {
  renderLamps();
  if (!app?.home || Date.now() < lightHold) return;
  const problem = status?.home && status.home !== 'ok' ? status.home : '';
  const text = lightError || problem || (!lights ? 'Checking the lights…' : lights.length ? '' : 'Home Assistant has no lights yet. They appear here once you add them there.');
  if ($('lights-note').textContent !== text) $('lights-note').textContent = text;
  $('lights-note').className = lightError || problem ? 'error' : 'note';
  const focus = document.activeElement?.dataset?.focus;
  $('lights').replaceChildren(...(lights || []).map(l => {
    const b = el('button', { type: 'button', role: 'switch', disabled: !l.ready, className: 'toggle' }, el('span'));
    b.dataset.focus = 'toggle-' + l.id;
    b.setAttribute('aria-checked', l.on);
    b.setAttribute('aria-label', l.name);
    b.addEventListener('click', () => setLight(l, !l.on, 0));
    const item = el('li', { className: l.ready ? '' : 'gone' }, el('span', { className: 'name', textContent: l.name }));
    if (!l.ready) item.append(el('span', { className: 'note', textContent: 'Not responding' }));
    else if (l.dims && l.on) {
      const s = el('input', { type: 'range', min: 1, max: 100, value: l.brightness || 100 });
      s.dataset.focus = 'dim-' + l.id;
      s.setAttribute('aria-label', `${l.name} brightness`);
      s.setAttribute('aria-valuetext', `${s.value}%`);
      s.addEventListener('input', () => { lightHold = Date.now() + 3000; s.setAttribute('aria-valuetext', `${s.value}%`); });
      s.addEventListener('change', () => { lightHold = 0; setLight(l, true, Number(s.value)); });
      if (l.colors) item.append(colorPicker(l.name, l.color, c => setLight(l, true, 0, c)));
      item.append(s);
    } else item.append(el('span', { className: 'note', textContent: l.on ? 'On' : 'Off' }));
    item.append(b);
    return item;
  }));
  if (focus) $('lights').querySelector(`[data-focus="${focus}"]`)?.focus();
}

// A light that shows no color is a warm white.
const WARM = '#ffd98a';
function colorPicker(name, color, pick) {
  const c = el('input', { type: 'color', value: (color || WARM).toLowerCase(), title: 'Color' });
  c.setAttribute('aria-label', `${name} color`);
  c.addEventListener('input', () => { lightHold = Date.now() + 60000; }); // The picker is open.
  c.addEventListener('change', () => { lightHold = 0; pick(c.value.toUpperCase()); });
  return c;
}

let lightAsk = 0;
async function pollLights() {
  if (!app?.home || app.lock || $('home').hidden && $('room').hidden || document.hidden || lightBusy) return;
  const mine = ++lightAsk;
  let next = null, problem = '';
  try { next = (await call('GET', '/api/lights')).lights; } catch (err) { problem = err.message; }
  if (mine !== lightAsk || lightBusy) return;
  if (next) lights = next;
  lightError = problem;
  renderLights();
}
setInterval(pollLights, 5000);
document.addEventListener('visibilitychange', pollLights);

async function setLight(l, on, brightness, color = '') {
  if (lightBusy) return;
  lightBusy = l.id;
  lightAsk++;
  lightError = '';
  Object.assign(l, { on, brightness: brightness || l.brightness, color: color || l.color }); // Show it at once. The reply corrects it.
  renderLights();
  let problem = '';
  try {
    lights = (await call('POST', '/api/lights', { id: l.id, on, brightness, color })).lights;
    const same = lights.find(o => o.id === l.id); // It may not have reported the change yet.
    if (same) Object.assign(same, { on, brightness: brightness || same.brightness, color: color ? l.color : same.color });
  } catch (err) { problem = err.message; }
  lightBusy = '';
  if (problem) await pollLights();
  lightError = problem;
  renderLights();
  if (!problem) setTimeout(pollLights, 1500); // Wi-Fi lights can report late.
}

/* ---------- bar ---------- */

let bar = null;
async function pollBar() {
  if (!app || app.lock || $('home').hidden) return;
  try { bar = await call('GET', '/api/bar'); $('bar-note').textContent = bar.saved ? '' : 'Core has nowhere to save this, so it ends when Core restarts. The README explains how to set a folder.'; } catch (err) { $('bar-note').textContent = err.message; }
  renderBar();
}
async function changeBar(body) {
  try { bar = await call('POST', '/api/bar', body); $('bar-note').textContent = ''; renderBar(); return true; } catch (err) { $('bar-note').textContent = err.message; return false; }
}
function renderBar() {
  if (!bar) return;
  for (const f of document.querySelectorAll('.bar form')) {
    const list = bar[f.dataset.do];
    f.querySelector('ul').replaceChildren(...(list.length ? list.map(name => {
      const b = el('button', { type: 'button', className: 'quiet', textContent: 'Remove' });
      b.setAttribute('aria-label', `Remove ${name}`);
      b.addEventListener('click', async () => { if (await changeBar({ do: 'out', name })) f.querySelector('input').focus(); });
      return el('li', {}, el('span', { textContent: name }), b);
    }) : [el('li', { className: 'note', textContent: 'Nothing yet' })]));
  }
  $('bar-list').hidden = !bar.list;
  if (bar.list) {
    const l = bar.list, part = (name, items) => items?.length ? `${name}:\n- ${items.join('\n- ')}` : '';
    $('bar-list').querySelector('summary').textContent = `Shopping list: ${l.want}`;
    $('bar-list').querySelector('div').textContent = [`Drinks: ${l.drinks}`, part('Alcohol to get', l.alcohol), part('Mixers to get', l.mixers), part('You already have', l.have)].filter(Boolean).join('\n\n');
  }
}
for (const f of document.querySelectorAll('.bar form')) {
  f.addEventListener('submit', async e => {
    e.preventDefault();
    const input = f.querySelector('input');
    if (input.value.trim() && await changeBar({ do: f.dataset.do, name: input.value })) input.value = '';
  });
}

/* ---------- settings ---------- */

const sec = v => `${+(v / 1000).toFixed(2)} s`;
const GROUPS = [
  ['Hearing you', [
    ['wake.threshold', 'Certainty for “Hey Venus”', 'Raise it if Venus wakes by mistake. Lower it if it misses you.', .5, .99, .01, v => `${Math.round(v * 100)}%`],
    ['speech.min_speech_dbfs', 'Quietest speech', 'Move left to pick up softer voices, right to ignore background sound.', -70, -15, 1, v => `${v} dB`],
    ['speech.vad_aggressiveness', 'Noise filtering', 'Higher ignores more sounds that aren’t speech.', 0, 3, 1, v => ['Low', 'Medium', 'High', 'Highest'][v]],
  ]],
  ['Taking turns', [
    ['speech.silence_timeout_ms', 'Pause that ends a request', 'Raise it if Venus cuts you off mid-thought.', 300, 2000, 50, sec],
    ['conversation.follow_up_seconds', 'Follow-up time', 'How long you can ask again without “Hey Venus”.', 0, 30, 1, v => v ? `${v} s` : 'Off'],
    ['conversation.no_speech_timeout_ms', 'Wait for you to start', 'How long Venus listens after “Hey Venus”.', 2000, 15000, 500, sec],
    ['conversation.max_speech_seconds', 'Longest request', 'Anything longer is dropped.', 5, 20, 1, v => `${v} s`],
  ]],
  ['Light ring', [
    ['ring.breath_ms', 'Pulse length', 'One dim and brighten while thinking or answering.', 1000, 5000, 100, sec],
    ['ring.breath_min_percent', 'Dimmest point', '100% keeps the light steady.', 5, 100, 5, v => `${v}%`],
  ]],
];
const COLOR_NAMES = { idle: 'Ready', listening: 'Listening', capturing: 'Hearing you', thinking: 'Thinking',
  speaking: 'Answering', follow_up: 'Listening for more', muted: 'Microphone off', error: 'Problem' };

function renderSettings() {
  const s = app.settings;
  $('settings-form').hidden = !s;
  $('settings-off').hidden = !!s;
  if (!s) {
    $('settings-off').textContent = app.settings_error ||
      'Voice settings aren’t connected. Set VENUS_VOICE_CONFIG_DIR to the folder that holds voice.example.yaml, then restart Core.';
    return;
  }
  const from = draft || s;
  const fields = GROUPS.map(([title, rows]) => {
    const set = el('fieldset', {}, el('legend', { textContent: title }));
    for (const [key, label, help, low, high, step, show] of rows) {
      const value = from.values[key];
      if (value === undefined) continue;
      const input = el('input', { type: 'range', id: key });
      // Keep a hand-edited value reachable even outside the slider's usual range.
      input.min = Math.min(low, value); input.max = Math.max(high, value);
      input.step = Number.isInteger((value - low) / step) || step < 1 ? step : s.limits[key].step;
      input.value = value;
      const out = el('output', { textContent: show(value) });
      input.setAttribute('aria-describedby', key + '-help');
      input.setAttribute('aria-valuetext', show(value));
      input.addEventListener('input', () => {
        change().values[key] = Number(input.value);
        out.textContent = show(Number(input.value));
        input.setAttribute('aria-valuetext', out.textContent);
        if (key.startsWith('ring.')) glance('thinking'); else renderStatus();
        renderSave();
      });
      set.append(el('div', { className: 'field' }, el('div', {}, el('label', { htmlFor: key, textContent: label }),
        el('small', { id: key + '-help', textContent: help })), input, out));
    }
    if (title === 'Light ring' && Object.keys(from.colors).length) {
      const box = el('div', { className: 'colors' });
      for (const [state, name] of Object.entries(COLOR_NAMES)) {
        if (!from.colors[state]) continue;
        const input = el('input', { type: 'color', value: from.colors[state].toLowerCase() });
        input.addEventListener('input', () => { change().colors[state] = input.value.toUpperCase(); glance(state); renderSave(); });
        input.addEventListener('focus', () => glance(state));
        box.append(el('label', { className: 'color' }, input, name));
      }
      set.append(box, el('small', { className: 'note', textContent: 'Black turns the lights off.' }));
    }
    return set;
  }).filter(f => f.children.length > 1);
  $('fields').replaceChildren(...fields);
  renderSave();
}

// Copy the settings on the first edit.
const change = () => draft ||= { values: { ...app.settings.values }, colors: { ...app.settings.colors } };
let glanceTimer = 0;
function glance(state) {
  preview = state;
  renderStatus();
  clearTimeout(glanceTimer);
  glanceTimer = setTimeout(() => { preview = null; renderStatus(); }, 3000);
}
const same = (a, b) => Object.keys({ ...a, ...b }).every(k => a[k] === b[k]);
function renderSave(note = '', bad = false) {
  const dirty = !!draft && !(same(draft.values, app.settings.values) && same(draft.colors, app.settings.colors));
  if (!dirty) draft = null;
  $('save').hidden = $('discard').hidden = !dirty;
  $('save').disabled = false;
  $('save-note').textContent = note || (dirty ? 'Not saved yet' : '');
  $('save-note').className = bad ? 'error' : '';
}
$('discard').addEventListener('click', () => { draft = null; renderSettings(); renderStatus(); });
$('defaults').addEventListener('click', () => {
  const d = change(), base = app.settings.defaults;
  for (const k in d.values) if (k in base.values) d.values[k] = base.values[k];
  for (const k in d.colors) if (k in base.colors) d.colors[k] = base.colors[k];
  renderSettings();
  renderSave(draft ? 'Defaults filled in. Save to keep them.' : 'Already using the defaults.');
  renderStatus();
});
$('settings-form').addEventListener('submit', async e => {
  e.preventDefault();
  if (!draft) return;
  $('save').disabled = true;
  try {
    app.settings = await call('PUT', '/api/settings', draft);
    draft = null;
    renderSettings();
    renderSave('Saved');
  } catch (err) { renderSave(err.message, true); }
  renderStatus();
});

/* ---------- tabs ---------- */

const TABS = ['room', 'talk', 'home', 'activity', 'settings'];
function showTab(name, remember = true) {
  if (!TABS.includes(name) || name === 'room' && !app?.virtual) name = 'talk';
  for (const t of TABS) {
    $(t).hidden = t !== name;
    $('tab-' + t).setAttribute('aria-selected', t === name);
    $('tab-' + t).tabIndex = t === name ? 0 : -1;
  }
  if (remember) history.replaceState(null, '', '#' + name);
  if (name === 'talk') { fit(); toBottom(); }
  if (name === 'room') { renderBoard(); pollBoard(); renderLights(); pollLights(); renderDoor(); renderEntry(); }
  if (name === 'home') { renderBoard(); pollBoard(); renderLights(); pollLights(); pollBar(); }
}
TABS.forEach(t => {
  $('tab-' + t).addEventListener('click', () => showTab(t));
  $('tab-' + t).addEventListener('keydown', e => {
    const step = { ArrowRight: 1, ArrowLeft: -1 }[e.key];
    if (!step) return;
    const shown = TABS.filter(name => !$('tab-' + name).hidden);
    const next = shown[(shown.indexOf(t) + step + shown.length) % shown.length];
    showTab(next);
    $('tab-' + next).focus();
  });
});
addEventListener('hashchange', () => app && !app.lock && showTab(location.hash.slice(1), false));

buildRing();
startRoom();
voicesReady();
setInterval(() => { if (!asking) renderMemory(); }, 5000);
boot();
