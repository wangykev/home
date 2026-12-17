// Talking to the door ESP32, which is never reachable from the internet. It
// holds one outbound MQTT connection to Adafruit IO, so both directions go
// through Adafruit IO feeds:
//
//   DOOR_FEED      we publish "<VISITOR_TOKEN>:<note>"; the ESP32 checks the
//                  token against REMOTE_USERS and buzzes the lobby door.
//   PRESENCE_FEED  the ESP32 publishes {"home":["Kevin",...]}; we read the
//                  latest value to decide who to notify.

const AIO_API = 'https://io.adafruit.com/api/v2';

// The ESP32 publishes on every change and at least every 10 minutes. Older
// than this and the answer is not trusted.
export const PRESENCE_MAX_AGE_MS = 25 * 60 * 1000;

function feedUrl(env, feed) {
  // AIO_API overrides the address for local testing against a mock; unset in production.
  return `${env.AIO_API || AIO_API}/${encodeURIComponent(env.AIO_USERNAME)}/feeds/${encodeURIComponent(feed)}`;
}

export async function openDoor(env, note) {
  // The ESP32 splits on the first ':' and ignores the rest, so the note only
  // shows up in the Adafruit IO feed history. Keep it short and colon-free.
  const safeNote = String(note).replace(/[:\s]+/g, '-').slice(0, 40);
  const res = await fetch(`${feedUrl(env, env.DOOR_FEED)}/data`, {
    method: 'POST',
    headers: { 'X-AIO-Key': env.AIO_KEY, 'Content-Type': 'application/json' },
    body: JSON.stringify({ value: `${env.VISITOR_TOKEN}:${safeNote}` }),
  });
  if (!res.ok) throw new Error(`Adafruit IO rejected the open: HTTP ${res.status}`);
}

// Names of residents whose phones are on the home WiFi, or null when that
// can't be known (feed missing, unreadable, or stale).
export async function whoIsHome(env, now = Date.now()) {
  try {
    const res = await fetch(`${feedUrl(env, env.PRESENCE_FEED)}/data/last`, {
      headers: { 'X-AIO-Key': env.AIO_KEY },
    });
    if (!res.ok) {
      console.warn(`presence: HTTP ${res.status}`);
      return null;
    }
    const data = await res.json();
    const age = now - Date.parse(data.created_at);
    if (!(age > -5 * 60 * 1000 && age < PRESENCE_MAX_AGE_MS)) {
      console.warn(`presence: stale (${Math.round(age / 1000)}s old)`);
      return null;
    }
    const home = JSON.parse(data.value).home;
    return Array.isArray(home) ? home.filter((n) => typeof n === 'string') : null;
  } catch (err) {
    console.warn(`presence: ${err}`);
    return null;
  }
}
