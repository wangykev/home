// Votes live in Abacus counters: one per person, numbered from 1. Each answer is one base-7 digit:
// 0 for not ranked, or 1 to 6 for the order the three voices were put in.
const TEST = ['localhost', '127.0.0.1'].includes(location.hostname);
const BOX = 'https://abacus.jasoncameron.dev', ROOM = TEST ? 'venus-answers-test-' + (localStorage.getItem('room') || 'a') : 'venus-answers-4m8t1c', MOST = 25;
const $ = id => document.getElementById(id);
const KEYS = [...'pqr'];
const RANK = ['1st', '2nd', '3rd'];
const NAMES = {p: ['Jessica', 'ElevenLabs'], q: ['Eve (faster start)', 'Pocket TTS, smaller model for the first few words'], r: ['Eve', 'Pocket TTS, one model throughout']};
// ORDERS and SAID fix how votes are stored, so their order never changes.
const ORDERS = ['pqr', 'prq', 'qpr', 'qrp', 'rpq', 'rqp'];
const SAID = [
  ["Timer", "Timer set for ten minutes."],
  ["Lights", "Okay, the bedroom lights are off. Did you want the hallway off too?"],
  ["Weather", "It's 47 degrees and cloudy right now, with light rain expected after 3:30. Take an umbrella if you're heading out tonight."],
  ["Stocks", "Rivian is at 15 dollars and 20 cents, up two and a half percent today."],
  ["Cooking", "Next, melt two tablespoons of butter in the pan, then add the garlic. Stir it for about a minute, until it smells good but hasn't browned."],
  ["Joke", "Why don't scientists trust atoms? Because they make up everything!"],
  ["Can't do that", "Sorry, I can't unlock the door. You'll need to use the Home Assistant app for that."],
  ["News", "Here's the latest. NASA has delayed its next moon mission by two months, and engineers are still checking the heat shield."],
  ["Explaining", "The sky looks blue because air scatters blue light more than red, so it reaches your eyes from every direction."],
  ["Kind words", "That sounds like a rough day. Do you want some quiet music, or would you rather talk about it?"],
];

// This device's picks, and the slot and key that let it change its vote.
let s = {picks: SAID.map(() => [null, null, null]), slot: 0, key: '', sent: 0};
const STORE = 'venus-answers-1' + (TEST ? ROOM : '');
const load = () => { try { Object.assign(s, JSON.parse(localStorage.getItem(STORE) || '{}')); } catch {} };
const save = () => { try { localStorage.setItem(STORE, JSON.stringify(s)); } catch {} };
load();

const ranked = picks => picks.every(Boolean);
const encode = all => all.reduce((n, picks) => n * 7 + (ranked(picks) ? ORDERS.indexOf(picks.join('')) + 1 : 0), 0);
function decode(n) {
  if (!Number.isInteger(n) || n < 1 || n >= 7 ** SAID.length) return null;
  return SAID.map((_, i) => ORDERS[Math.floor(n / 7 ** (SAID.length - 1 - i)) % 7 - 1] || null);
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
    const vote = decode((await r.json()).value);
    if (vote) votes.push(vote);
  }
  return votes;
}
