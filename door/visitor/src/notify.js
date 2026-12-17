// Push notifications to residents' phones through ntfy (https://ntfy.sh):
// free, no account, an app on iOS and Android. Each resident subscribes to
// their own topic. ntfy.sh topics are public to anyone who knows the name, so
// each topic name must be long and random -- it is effectively a password.

export function parseResidents(raw) {
  let list;
  try {
    list = JSON.parse(raw);
  } catch {
    throw new Error('RESIDENTS is not valid JSON');
  }
  if (!Array.isArray(list) || list.length === 0) throw new Error('RESIDENTS must be a non-empty array');
  for (const r of list) {
    if (typeof r?.name !== 'string' || !r.name) throw new Error('every resident needs a name');
    if (typeof r.ntfy_topic !== 'string' || r.ntfy_topic.length < 20) {
      throw new Error(`resident ${r.name}: ntfy_topic must be a random string of at least 20 chars`);
    }
    // key: their control page (/r/<key>). Optional; without it they just
    // can't change party mode.
    if (r.key !== undefined && (typeof r.key !== 'string' || r.key.length < 20)) {
      throw new Error(`resident ${r.name}: key must be a random string of at least 20 chars`);
    }
  }
  return list;
}

// Who gets told about a visitor: the residents who are home. If presence is
// unknown, or says nobody is home, everyone -- someone away can still let a
// guest in remotely, and a missed visitor is worse than an extra buzz.
export function pickRecipients(residents, home) {
  if (home) {
    const there = new Set(home.map((n) => n.toLowerCase()));
    const recipients = residents.filter((r) => there.has(r.name.toLowerCase()));
    if (recipients.length) return { recipients, everyone: false };
  }
  return { recipients: residents, everyone: true };
}

export async function notify(env, topic, message) {
  // JSON publishing, rather than headers, so names with accents or emoji
  // survive -- HTTP headers are ASCII-only.
  const res = await fetch(env.NTFY_SERVER, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ topic, ...message }),
  });
  if (!res.ok) throw new Error(`ntfy rejected the notification: HTTP ${res.status}`);
}
