// Visit rules shared by the Worker and its tests. Kept out of index.js on
// purpose: the Workers runtime treats every named export of the main module
// as an entrypoint and refuses to start if one is not a handler.

// How long residents have to answer a visitor.
export const VISIT_WINDOW_MS = 10 * 60 * 1000;

const NAME_MAX = 40;

export function cleanName(raw) {
  const s = String(raw ?? '')
    .normalize('NFC')
    .replace(/[\p{C}]/gu, '') // control, format and unassigned characters
    .replace(/\s+/g, ' ')
    .trim();
  return Array.from(s).slice(0, NAME_MAX).join('').trim();
}
