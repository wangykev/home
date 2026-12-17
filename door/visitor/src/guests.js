// Guest list: names a resident is expecting. For a set time, a visitor who
// checks in under one of those names is let in automatically -- the same
// "Hang tight", then "Walk up the stairs" flow as party mode -- and the
// resident who added them is told they arrived.
//
// Matching forgives what people actually get wrong when typing their name on
// a phone at the door: case, accents, spacing and punctuation ("o'brien",
// "OBrien"), and a small typo or two, scaled to the length of the name:
//
//   up to 3 letters   exact          "Sam" never matches "Pam"
//   4 to 6 letters    1 mistake      "Alex" ~ "Alx", "Aelx", "alexx"
//   7 or more         2 mistakes     "Jennifer" ~ "Jenifer", "Jenifr"
//
// Every word of the name on the list has to be there: list "Alex" and "Alex
// Smith" or "Alex and Sam" gets in; list "Alex Smith" and a plain "Alex"
// doesn't. Anyone who doesn't match goes through the normal ask-a-resident
// flow, so a miss just means a notification as usual.
//
// The state lives in the House Durable Object (house.js).

import { cleanName } from './visit.js';

// Offered as buttons on the control page. The API takes any whole number of
// hours up to GUEST_MAX_HOURS.
export const GUEST_HOURS = [2, 4, 8, 24];
export const GUEST_MAX_HOURS = 24;
export const GUEST_MAX = 30; // names on the list at once
const GUEST_NAME_MAX = 40;

export function validGuestHours(h) {
  return Number.isInteger(h) && h >= 1 && h <= GUEST_MAX_HOURS;
}

// "Alex, Sam & Jo" or "Alex and Sam" -> ['Alex', 'Sam', 'Jo'].
export function splitNames(raw) {
  const list = Array.isArray(raw) ? raw : [raw];
  return list
    .flatMap((s) => String(s ?? '').split(/\s*(?:[,;/+&\n]|\band\b|\bwith\b|\bplus\b)\s*/i))
    .map((s) => Array.from(cleanName(s)).slice(0, GUEST_NAME_MAX).join('').trim())
    .filter((s) => words(s).length);
}

// "José O'Brien-Smith" -> ['jose', 'obrien', 'smith']
export function words(name) {
  return String(name ?? '')
    .normalize('NFKD')
    .replace(/\p{M}/gu, '') // accents
    .toLowerCase()
    .replace(/['’`.]/g, '') // o'brien = obrien, j.r. = jr
    .split(/[^\p{L}\p{N}]+/u)
    .filter(Boolean);
}

// Two names are the same guest-list entry if their words are the same.
export function nameKey(name) {
  return words(name).join(' ');
}

function allowedMistakes(len) {
  return len <= 3 ? 0 : len <= 6 ? 1 : 2;
}

// Edits (insert, delete, change, swap two neighbours) to turn a into b,
// giving up past max.
function distance(a, b, max) {
  a = Array.from(a);
  b = Array.from(b);
  if (Math.abs(a.length - b.length) > max) return max + 1;
  let prev2 = null;
  let prev = Array.from({ length: b.length + 1 }, (_, j) => j);
  for (let i = 1; i <= a.length; i++) {
    const cur = [i];
    let best = i;
    for (let j = 1; j <= b.length; j++) {
      const cost = a[i - 1] === b[j - 1] ? 0 : 1;
      let d = Math.min(prev[j] + 1, cur[j - 1] + 1, prev[j - 1] + cost);
      if (prev2 && i > 1 && j > 1 && a[i - 1] === b[j - 2] && a[i - 2] === b[j - 1]) d = Math.min(d, prev2[j - 2] + 1);
      cur.push(d);
      best = Math.min(best, d);
    }
    if (best > max) return max + 1;
    prev2 = prev;
    prev = cur;
  }
  return prev[b.length];
}

function close(listed, typed) {
  const max = allowedMistakes(Array.from(listed).length);
  return distance(listed, typed, max) <= max;
}

// Whether what a visitor typed (maybe several people) includes the listed name.
export function nameMatches(listed, typed) {
  const want = words(listed);
  if (!want.length) return false;
  return splitNames(typed).some((person) => {
    const have = words(person);
    // Written together or apart: "Mary Jane" ~ "Maryjane".
    if (close(want.join(''), have.join(''))) return true;
    // Every listed word, each against a different typed word.
    const left = [...have];
    return want.every((w) => {
      const i = left.findIndex((h) => close(w, h));
      if (i === -1) return false;
      left.splice(i, 1);
      return true;
    });
  });
}
