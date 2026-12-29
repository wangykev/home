// The welcome message for the split-flap wall upstairs: 3 lines of 15, capital
// letters only. Whatever visitors typed has to come out readable, so this
// tries the fullest version first and shortens it only as far as needed:
//
//   one line         WELCOME ALEX
//   two or three     WELCOME / ALEX, SAM / & JORDAN
//   first names      Christopher Montgomery & Alexandra Papadopoulos
//                      -> WELCOME / CHRISTOPHER / & ALEXANDRA
//   and a count      WELCOME / ALEX, SAM, / JORDAN & 3 MORE
//
// A line never breaks inside a name when there are several people.

import { splitNames } from './guests.js';

export const WALL_COLS = 15;
const NAME_LINES = 2; // under "WELCOME"
const LIST_NAME_MAX = WALL_COLS - 2; // room for "& "

// Letters that don't come apart into a plain letter plus an accent.
const PLAIN = { Æ: 'AE', Œ: 'OE', Ø: 'O', Ł: 'L', Đ: 'D', Ð: 'D', Þ: 'TH', ı: 'I' };

// A name in characters that are on the flaps: "José O’Brien" -> "JOSE O'BRIEN".
// Empty if nothing in it can be shown.
export function flapName(name) {
  const s = String(name ?? '')
    .toUpperCase() // also ß -> SS
    .replace(/[ÆŒØŁĐÐÞı]/g, (c) => PLAIN[c])
    .normalize('NFKD')
    .replace(/\p{M}/gu, '')
    .replace(/[‘’`´]/g, "'")
    .replace(/[‐‑–—]/g, '-')
    .replace(/[^A-Z0-9'.-]+/g, ' ')
    .trim();
  return /[A-Z0-9]/.test(s) ? s : '';
}

const cut = (s, max) => (s.length <= max ? s : `${s.slice(0, max - 1)}.`);

// "DR. JANE SMITH" -> "JANE", but "THE SMITHS" -> "SMITHS".
function firstName(name) {
  const words = name.replace(/^(?:(?:MR|MRS|MS|DR|THE)\b\.? +)+/, '').split(' ');
  return cut(words[0], LIST_NAME_MAX);
}

// Packs pieces into lines without breaking any of them. Null if they don't fit.
function pack(pieces) {
  const lines = [];
  for (const p of pieces) {
    if (p.length > WALL_COLS) return null;
    const last = lines.at(-1);
    if (last !== undefined && last.length + 1 + p.length <= WALL_COLS) lines[lines.length - 1] = `${last} ${p}`;
    else lines.push(p);
  }
  return lines.length <= NAME_LINES ? lines : null;
}

// ['ALEX', 'SAM', 'JO'] -> ['ALEX,', 'SAM', '& JO']
const listed = (names) =>
  names.map((n, i) => (i && i === names.length - 1 ? `& ${n}` : i < names.length - 2 ? `${n},` : n));

function nameLines(people) {
  if (people.length === 1) {
    const words = people[0].split(' ');
    return pack(words) || pack([words[0], words.at(-1)]) || [cut(words[0], WALL_COLS)];
  }
  const first = people.map(firstName);
  const all = pack(listed(people)) || pack(listed(first));
  if (all) return all;
  for (let k = people.length - 1; k > 1; k--) {
    const some = pack(listed([...first.slice(0, k), `${people.length - k} MORE`]));
    if (some) return some;
  }
  return pack(listed([first[0], `${people.length - 1} MORE`]));
}

// `typed`: what each visitor entered; one entry can be several people.
export function welcomeText(typed) {
  const people = [...new Set(splitNames(typed).map(flapName).filter(Boolean))];
  if (!people.length) return 'WELCOME!'; // a name with no letters the flaps have
  const lines = nameLines(people);
  const oneLine = `WELCOME ${lines.join(' ')}`;
  return oneLine.length <= WALL_COLS ? oneLine : ['WELCOME', ...lines].join('\n');
}
