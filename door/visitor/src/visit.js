// Visit rules shared by the Worker and its tests. Kept out of index.js on
// purpose: the Workers runtime treats every named export of the main module
// as an entrypoint and refuses to start if one is not a handler.

// How long residents have to answer a visitor.
export const VISIT_WINDOW_MS = 5 * 60 * 1000;

// How long a page from one scan of the tag can be used to check in. After
// that -- or once a visit is over -- the page says to scan the tag again, and
// the server refuses submissions from it. A tab left open on someone's phone
// can't be used to send anything later.
export const PAGE_MS = 5 * 60 * 1000;

// After being let in, a visitor who missed the buzz can buzz again from their
// own page: for this long after the door first opened, a few times, with a gap
// so a second buzz can't land while the first is still going.
export const REBUZZ_WINDOW_MS = 2 * 60 * 1000;
export const REBUZZ_MAX = 3;
export const REBUZZ_GAP_MS = 6 * 1000;

// How long after being let in a visitor still gets a welcome on the split-flap
// wall when the apartment door opens.
export const WELCOME_WINDOW_MS = 10 * 60 * 1000;

// How long a welcome stays on the wall. Keep in step with `seconds` in
// homeassistant/packages/welcome.yaml.
export const WELCOME_SHOWN_MS = 2 * 60 * 1000;

// Room for a group: "Sam, Alex & Jordan".
const NAME_MAX = 80;

export function cleanName(raw) {
  const s = String(raw ?? '')
    .normalize('NFC')
    .replace(/[\p{C}]/gu, '') // control, format and unassigned characters
    .replace(/\s+/g, ' ')
    .trim();
  return Array.from(s).slice(0, NAME_MAX).join('').trim();
}

// How much of a let-in visitor's buzz-again window is left: 0 once it has
// closed or every turn is used.
export function rebuzzLeftMs(visit, now = Date.now()) {
  if (visit.status !== 'approved' || (visit.rebuzzes || 0) >= REBUZZ_MAX) return 0;
  return Math.max(0, visit.approvedAt + REBUZZ_WINDOW_MS - now);
}
