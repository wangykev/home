// Votes live in Abacus counters: one per person, numbered from 1, whose value is their three picks.
const BOX = 'https://abacus.jasoncameron.dev', ROOM = 'venus-voice-7k2q9x';
const $ = id => document.getElementById(id);
const RANK = ['1st', '2nd', '3rd'], LETTERS = [...'ABCDEFGHIJ'], IN = [...'BCDFGHIJ'], MOST = 25;
const E = 'ElevenLabs', P = 'Pocket TTS, runs at home for free';
const V = {A: ['Lily', E], B: ['Jane', P], C: ['Jessica', E], D: ['Mary', P], E: ['Alice', E],
  F: ['Bella', E], G: ['Eve', P], H: ['Laura', E], I: ['Sarah', E], J: ['Matilda', E]};

// LETTERS fixes how votes are stored, so it never changes. IN lists the voices still in the running.

// This device's picks, and the slot and key that let it change its own vote.
let s = {order: null, picks: [null, null, null], slot: 0, key: '', sent: 0};
const load = () => { try { Object.assign(s, JSON.parse(localStorage.getItem('venus-vote-2') || '{}')); } catch {} };
const save = () => { try { localStorage.setItem('venus-vote-2', JSON.stringify(s)); } catch {} };
load();

const encode = picks => picks.reduce((n, l) => n * 11 + LETTERS.indexOf(l) + 1, 0);
function decode(n) {
  if (!Number.isInteger(n) || n < 1 || n >= 11 ** 3) return null;
  const picks = [Math.floor(n / 121), Math.floor(n / 11) % 11, n % 11].map(i => LETTERS[i - 1]);
  return picks.every(Boolean) && new Set(picks).size === 3 ? picks : null;
}
const ask = (path, options) => fetch(`${BOX}/${path}`, {...options, cache: 'no-store', signal: AbortSignal.timeout(10000)});

async function cast() {
  const value = encode(s.picks);
  if (s.slot) {
    const r = await ask(`set/${ROOM}/vote-${s.slot}?value=${value}`, {method: 'POST', headers: {Authorization: `Bearer ${s.key}`}});
    if (!r.ok) throw Error(r.status);
  } else {
    for (let slot = 1; ; slot++) {
      if (slot > MOST) throw Error('full');
      const r = await ask(`create/${ROOM}/vote-${slot}?initializer=${value}`);
      if (r.status === 409) continue; // Someone else has this number.
      if (!r.ok) throw Error(r.status);
      s.slot = slot;
      s.key = (await r.json()).admin_key;
      break;
    }
  }
  s.sent = value;
  save();
}

async function tally() {
  const votes = [];
  for (let slot = 1; slot <= MOST; slot++) {
    const r = await ask(`get/${ROOM}/vote-${slot}`);
    if (r.status === 404) break;
    if (!r.ok) throw Error(r.status);
    const picks = decode((await r.json()).value);
    if (picks) votes.push(picks);
  }
  return votes;
}
