// Party mode: while it's on, visitors buzz themselves in after entering a name
// instead of waiting for a resident to approve.
//
// It always has an end time and switches itself off when that passes, so a
// forgotten party mode can't leave the building door self-service for days.
// Any resident can turn it on or off from their control page (/r/<key>). The
// state itself lives in the House Durable Object (house.js).

export const PARTY_HOURS = [2, 4, 8];

// Guests see the same "Hang tight" screen as any visitor, and the door opens
// after a short, slightly random pause -- about as long as it takes someone to
// see a notification and tap it -- so it feels like the host let them in.
const DELAY_MIN_MS = 1000;
const DELAY_MAX_MS = 5000;

// PARTY_DELAY_MS overrides the pause, for tests. Unset in production.
export function partyDelayMs(env) {
  if (env.PARTY_DELAY_MS !== undefined) return Number(env.PARTY_DELAY_MS);
  return DELAY_MIN_MS + Math.random() * (DELAY_MAX_MS - DELAY_MIN_MS);
}

// "1:30 AM" in the house's timezone.
export function clock(ms, env) {
  return new Intl.DateTimeFormat('en-US', {
    hour: 'numeric',
    minute: '2-digit',
    timeZone: env.TIMEZONE || 'America/New_York',
  }).format(ms);
}
