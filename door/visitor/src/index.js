// Visitor check-in for the lobby door.
//
//   GET  /v/<TAG_SLUG>                 what the NFC tag / QR code opens: redirects to
//                                      a fresh page that works for 5 minutes
//   GET  /v/<TAG_SLUG>/s/<page token>  the check-in form, or "scan the tag again"
//   POST /v/<TAG_SLUG>/visit           visitor submits a name -> residents notified
//   GET  /v/<TAG_SLUG>/status/<id>     visitor's page waits: waiting | approved | expired
//                                      (?wait=1 holds the request open until it changes)
//   POST /v/<TAG_SLUG>/rebuzz/<id>     let-in visitor missed the buzz -> buzz again (2 min)
//   GET  /a/<signed token>             resident taps the notification -> confirm page
//   POST /a/<signed token>             resident confirms -> door buzzes
//   GET  /r/<resident key>             resident's control page: party mode, guest list
//   POST /r/<resident key>             party mode on (2/4/8 h) or off; add or remove guests
//   GET  /api/party                    Home Assistant: is party mode on, until when
//   POST /api/party                    Home Assistant: {"action":"on","hours":4} / {"action":"off"}
//   GET  /api/guests                   Home Assistant: who's on the guest list
//   POST /api/guests                   Home Assistant: {"action":"add","names":"Alex, Sam","hours":4}
//                                      / {"action":"remove","name":"Alex"} / {"action":"clear"}
//   GET  /api/arrivals                 Home Assistant: who was let in and not yet welcomed
//   POST /api/arrivals                 marks them welcomed and says what the wall should show;
//                                      {"still_open":true} adds them to the welcome already up
//                                      (all need "Authorization: Bearer <HA_API_TOKEN>")
//
// Normally the visitor side can only send a notification: opening the door
// takes a resident's tap on a signed, expiring link, and a GET never opens it
// (link previews and prefetchers make GETs on their own).
//
// The exceptions are party mode and the guest list, which a resident sets up
// deliberately and which always run out. In party mode the door opens by
// itself a few seconds after any guest checks in; with the guest list, only
// for the names on it (guests.js). Either way the guest sees exactly the same
// pages as any visitor, so it feels like the host buzzed them in.
//
// State (visits, party mode, guest list) lives in the House Durable Object,
// house.js.

import { sign, verify, randomId, safeEqual } from './sign.js';
import { openDoor, whoIsHome } from './door.js';
import { notify, parseResidents, pickRecipients } from './notify.js';
import * as pages from './pages.js';
import { VISIT_WINDOW_MS, PAGE_MS, cleanName, rebuzzLeftMs } from './visit.js';
import { PARTY_HOURS, clock, partyDelayMs } from './party.js';
import { welcomeText } from './wall.js';
import { GUEST_HOURS, GUEST_MAX_HOURS, nameKey, splitNames, validGuestHours } from './guests.js';

// The Durable Object class has to be exported from the main module.
export { House } from './house.js';

// How long one status request is held open before the page asks again.
const LONG_POLL_MS = 20 * 1000;
const ID_RE = /^[0-9a-f]{32}$/;

export default {
  async fetch(request, env, ctx) {
    try {
      return await route(request, env, ctx);
    } catch (err) {
      console.error(err);
      return html(pages.errorPage(), 500);
    }
  },
};

// The single instance that holds all state.
function house(env) {
  return env.HOUSE.get(env.HOUSE.idFromName('house'));
}

async function route(request, env, ctx) {
  const url = new URL(request.url);
  const parts = url.pathname.split('/').filter(Boolean);
  const method = request.method;

  // Visitor routes sit behind the tag's secret slug, so the bare site and any
  // guessed path show nothing to internet scanners.
  if (parts[0] === 'v' && safeEqual(parts[1], env.TAG_SLUG)) {
    const basePath = `/v/${parts[1]}`;
    // Each scan gets its own short-lived page address, so that address --
    // not the tag's -- is what sits in an open tab or the browser history.
    if (parts.length === 2 && method === 'GET') {
      const token = await sign({ k: 'page', exp: Date.now() + PAGE_MS }, env.SIGNING_KEY);
      return new Response(null, { status: 303, headers: { Location: `${basePath}/s/${token}`, ...securityHeaders('') } });
    }
    if (parts.length === 4 && parts[2] === 's' && method === 'GET') {
      const page = await verifyPage(parts[3], env);
      if (!page) return html(pages.rescanPage(), 410);
      const nonce = randomId();
      return html(
        pages.visitorPage({
          basePath,
          session: parts[3],
          sessionMs: page.exp - Date.now(),
          windowMs: VISIT_WINDOW_MS,
          nonce,
        }),
        200,
        nonce,
      );
    }
    if (parts.length === 3 && parts[2] === 'visit' && method === 'POST') {
      return createVisit(request, env, ctx, url);
    }
    if (parts.length === 4 && parts[2] === 'status' && method === 'GET') {
      return visitStatus(env, parts[3], url.searchParams.has('wait'));
    }
    if (parts.length === 4 && parts[2] === 'rebuzz' && method === 'POST') {
      return rebuzz(env, parts[3]);
    }
  }

  if (parts[0] === 'a' && parts.length === 2) {
    if (method === 'GET') return approvePage(env, parts[1]);
    if (method === 'POST') return approve(env, ctx, parts[1]);
  }

  if (parts[0] === 'api' && ['party', 'guests', 'arrivals'].includes(parts[1]) && parts.length === 2) {
    // Unknown unless Home Assistant has been given a token, and to anyone
    // without it: the same 404 as any other path.
    if (!env.HA_API_TOKEN || !safeEqual(request.headers.get('Authorization'), `Bearer ${env.HA_API_TOKEN}`)) {
      return html(pages.notFoundPage(), 404);
    }
    if (parts[1] === 'party') {
      if (method === 'GET') return json(partyJson(await house(env).getParty()));
      if (method === 'POST') return partyApi(request, env, ctx);
    } else if (parts[1] === 'arrivals') {
      if (method === 'GET') {
        const fresh = await house(env).newArrivals();
        return json(arrivalsJson(fresh, fresh));
      }
      if (method === 'POST') {
        const body = await request.json().catch(() => null);
        const { fresh, shown } = await house(env).welcome(body?.still_open === true);
        return json(arrivalsJson(fresh, shown));
      }
    } else {
      if (method === 'GET') return json(guestsJson(await house(env).getGuests(), env));
      if (method === 'POST') return guestsApi(request, env);
    }
  }

  if (parts[0] === 'r' && parts.length === 2) {
    const resident = parseResidents(env.RESIDENTS).find((r) => r.key && safeEqual(parts[1], r.key));
    if (resident) {
      if (method === 'GET') return controlPage(env, url, resident);
      if (method === 'POST') return controlAction(request, env, ctx, url, resident);
    }
  }

  return html(pages.notFoundPage(), 404);
}

// ---------------------------------------------------------------- visitor ---

async function createVisit(request, env, ctx, url) {
  const ip = request.headers.get('CF-Connecting-IP') || 'unknown';
  if (!(await allowed(env.VISIT_LIMITER, ip)) || !(await allowed(env.GLOBAL_LIMITER, 'all'))) {
    return json({ error: 'Too many requests. Wait a minute and try again.' }, 429);
  }

  let body;
  try {
    body = await request.json();
  } catch {
    return json({ error: 'Bad request.' }, 400);
  }

  if (!(await verifyPage(body?.session, env))) {
    return json({ error: 'This page has expired. Scan the tag at the door again.', expired: true }, 410);
  }

  // Honeypot: a field people never see. Bots that fill it get a convincing
  // success and no notification goes out.
  if (body?.website) return json({ id: randomId() });

  const name = cleanName(body?.name);
  if (!name) return json({ error: 'Please enter your name(s).' }, 400);

  // The same name over and over is someone hammering the button (or a bot),
  // whatever IP it comes from. Case and spacing don't make it a new name.
  if (!(await allowed(env.NAME_LIMITER, name.toLowerCase()))) {
    return json({ error: 'Too many requests. Wait a minute and try again.' }, 429);
  }

  const residents = parseResidents(env.RESIDENTS);
  const now = Date.now();
  const id = randomId();
  const h = house(env);
  const party = await h.getParty(now);
  const guest = !party && (await h.matchGuest(name, now));

  // Stored before anyone is notified, so a resident who taps instantly finds it.
  await h.createVisit(id, { name, createdAt: now, status: 'waiting', notified: [] });

  if (party || guest) {
    ctx.waitUntil(admitAutomatically(env, url, id, name, residents, now, guest));
    return json({ id });
  }

  if (!(await askResidents(env, url, id, name, residents, now))) {
    return json({ error: "Couldn't reach anyone. Try calling or texting the person you're visiting." }, 502);
  }
  return json({ id });
}

// Notify the residents who are home, each with their own signed link to let
// the visitor in. Returns whether at least one notification went out.
async function askResidents(env, url, id, name, residents, now) {
  const { recipients, everyone } = pickRecipients(residents, await whoIsHome(env, now));
  await house(env).setNotified(id, recipients.map((r) => r.name));

  const results = await Promise.allSettled(
    recipients.map(async (r) => {
      const token = await sign({ v: id, r: r.name, exp: now + VISIT_WINDOW_MS }, env.SIGNING_KEY);
      const link = `${url.origin}/a/${token}`;
      await notify(env, r.ntfy_topic, {
        title: "Someone's at the door",
        message:
          `At the front door: ${name}. Tap to let them in.` +
          (everyone ? "\n(Sent to everyone: couldn't tell who's home.)" : ''),
        priority: 4,
        tags: ['door'],
        click: link,
        // Shown as a button where the ntfy app supports it. Tapping the
        // notification itself (the click link) always works.
        actions: [{ action: 'http', label: 'Let them in', url: link, method: 'POST', clear: true }],
      });
    }),
  );
  for (const r of results) if (r.status === 'rejected') console.error(r.reason);
  return results.some((r) => r.status === 'fulfilled');
}

// Party mode, or a name on the guest list (`guest` is its entry), after the
// guest's page has already said "Hang tight": wait a human-feeling moment,
// then open the door, which flips their page to "Walk up the stairs". If the
// door can't be reached, ask the residents after all.
async function admitAutomatically(env, url, id, name, residents, now, guest) {
  await new Promise((r) => setTimeout(r, partyDelayMs(env)));
  const h = house(env);
  const res = await h.claim(id);
  if (res.result !== 'ok') return; // a resident got there first

  try {
    await openDoor(env, guest ? 'guest-list' : 'party-guest');
  } catch (err) {
    console.error(err);
    await h.releaseClaim(id);
    await askResidents(env, url, id, name, residents, now);
    return;
  }
  await h.finishOpen(id, guest ? (guest.by ? `guest list (${guest.by})` : 'guest list') : 'party mode');

  if (guest) {
    await h.guestArrived(guest.id);
    // Whoever put them on the list wants to know they're in; if that was
    // nobody in particular, whoever's home.
    const host = residents.find((r) => r.name.toLowerCase() === guest.by?.toLowerCase());
    const told = host ? [host] : pickRecipients(residents, await whoIsHome(env, now)).recipients;
    const matched = nameKey(guest.name) === nameKey(name) ? '' : ` (matched "${guest.name}")`;
    await Promise.allSettled(
      told.map((r) =>
        notify(env, r.ntfy_topic, {
          title: 'Guest arrived',
          message: `${name} checked in and was let in${matched}, from ${host ? 'your' : 'the'} guest list.`,
          tags: ['wave'],
        }),
      ),
    );
    return;
  }

  // A quiet record of who arrived, for whoever's home.
  const { recipients } = pickRecipients(residents, await whoIsHome(env, now));
  await Promise.allSettled(
    recipients.map((r) =>
      notify(env, r.ntfy_topic, {
        title: 'Guest arrived',
        message: `${name} buzzed in (party mode).`,
        priority: 2,
        tags: ['tada'],
      }),
    ),
  );
}

// With wait, the request is held open (up to LONG_POLL_MS) and answered the
// moment a resident lets the visitor in -- that's what makes "Walk up the stairs and come in"
// show up as the door buzzes, not seconds later.
async function visitStatus(env, id, wait) {
  if (!ID_RE.test(id)) return json({ status: 'expired' });
  const h = house(env);
  let visit = await h.getVisit(id);
  if (visit && wait && visit.status !== 'approved') {
    const windowLeft = visit.createdAt + VISIT_WINDOW_MS - Date.now();
    visit = await h.waitForApproval(id, Math.min(LONG_POLL_MS, windowLeft));
  }
  if (!visit) return json({ status: 'expired' });
  if (visit.status === 'approved') return json({ status: 'approved', rebuzzMs: rebuzzLeftMs(visit) });
  if (Date.now() - visit.createdAt > VISIT_WINDOW_MS) return json({ status: 'expired' });
  return json({ status: 'waiting' });
}

// The visit id is 128 random bits that only the visitor's own browser has, so
// holding it is what lets them buzz again. Only for a visit that was already
// let in, only briefly, and only a few times.
async function rebuzz(env, id) {
  if (!ID_RE.test(id)) return json({ error: 'This visit has expired.' }, 410);
  const h = house(env);
  const claim = await h.claimRebuzz(id);
  switch (claim.result) {
    case 'gone':
      return json({ error: 'This visit has expired.' }, 410);
    case 'notyet':
      return json({ error: "You haven't been let in yet." }, 409);
    case 'closed':
      return json({ error: "Can't buzz again any more. Call or text your host." }, 410);
    case 'gap':
      return json({ error: 'Still buzzing. Push the door now.' }, 429);
  }

  try {
    await openDoor(env, 'rebuzz');
  } catch (err) {
    console.error(err);
    await h.undoRebuzz(id, claim.prev);
    return json({ error: "Couldn't reach the door. Try again, or call your host." }, 502);
  }
  return json({ ok: true, rebuzzMs: rebuzzLeftMs(claim.visit) });
}

// --------------------------------------------------------------- resident ---

async function approvePage(env, token) {
  const claim = await verify(token, env.SIGNING_KEY);
  const visit = claim && ID_RE.test(claim.v) && (await house(env).getVisit(claim.v));
  if (!visit) return html(pages.expiredPage(), 410);
  return html(pages.approvePage({ name: visit.name, alreadyIn: visit.status === 'approved' }));
}

async function approve(env, ctx, token) {
  const claim = await verify(token, env.SIGNING_KEY);
  if (!claim || !ID_RE.test(claim.v)) return html(pages.expiredPage(), 410);
  const h = house(env);

  // Reserve first, so taps that land together buzz the door once. Whoever
  // loses that race still sees success: the door is buzzing either way.
  const res = await h.claim(claim.v);
  if (res.result === 'gone') return html(pages.expiredPage(), 410);
  if (res.result === 'recent') return html(pages.approvedPage({ name: res.visit.name, first: false }));

  try {
    await openDoor(env, `visitor-via-${claim.r}`);
  } catch (err) {
    console.error(err);
    await h.releaseClaim(claim.v);
    return html(pages.failedPage(), 502);
  }

  // The first open wakes the visitor's waiting page right away.
  const { visit, first } = await h.finishOpen(claim.v, claim.r);

  // Tell everyone else who was asked, so nobody else goes to buzz them in.
  if (first) {
    const others = parseResidents(env.RESIDENTS).filter(
      (r) => r.name !== claim.r && visit.notified.includes(r.name),
    );
    ctx.waitUntil(
      Promise.allSettled(
        others.map((r) =>
          notify(env, r.ntfy_topic, {
            title: 'Visitor let in',
            message: `${claim.r} let ${visit.name} in.`,
            tags: ['white_check_mark'],
          }),
        ),
      ),
    );
  }

  return html(pages.approvedPage({ name: visit.name, first }));
}

async function controlPage(env, url, resident) {
  const h = house(env);
  const [party, guests] = await Promise.all([h.getParty(), h.getGuests()]);
  return html(
    pages.controlPage({
      name: resident.name,
      party: party && { by: party.by, until: clock(party.until, env) },
      hours: PARTY_HOURS,
      guests: guests.map((g) => ({
        id: g.id,
        name: g.name,
        by: g.by,
        until: clock(g.until, env),
        arrived: g.arrivedAt ? clock(g.arrivedAt, env) : null,
      })),
      guestHours: GUEST_HOURS,
      guestUrl: `${url.origin}/v/${env.TAG_SLUG}`,
    }),
  );
}

async function controlAction(request, env, ctx, url, resident) {
  const form = await request.formData();
  const action = form.get('action');
  let ok;
  if (action === 'guest-add') {
    ok = await changeGuests(env, resident.name, { action: 'add', names: form.get('names'), hours: Number(form.get('hours')) });
  } else if (action === 'guest-remove') {
    ok = await changeGuests(env, resident.name, { action: 'remove', id: form.get('id') });
  } else {
    ok = await changeParty(env, ctx, resident.name, action, Number(form.get('hours')));
  }
  if (!ok) return html(pages.errorPage(), 400);
  // Post/redirect/get, so a refresh doesn't resubmit the form.
  return new Response(null, { status: 303, headers: { Location: url.pathname, ...securityHeaders('') } });
}

// Home Assistant's switch. "by" is the name of whoever flipped it, which HA
// looks up from the user who did; without it, the notification names nobody.
async function partyApi(request, env, ctx) {
  let body;
  try {
    body = await request.json();
  } catch {
    return json({ error: 'Bad request.' }, 400);
  }
  const by = cleanName(body?.by).slice(0, 40) || null;
  const result = await changeParty(env, ctx, by, body?.action, Number(body?.hours));
  if (!result) return json({ error: 'action must be "on" (with hours 2, 4 or 8) or "off"' }, 400);
  return json(partyJson(result.party));
}

// Turns party mode on or off and tells every other resident. `by` may be null
// when the person isn't known. Returns null for a bad request.
async function changeParty(env, ctx, by, action, hours) {
  const h = house(env);
  let party = null;
  let message;
  if (action === 'on') {
    if (!PARTY_HOURS.includes(hours)) return null;
    party = await h.startParty(by, hours);
    const until = clock(party.until, env);
    message = by
      ? `${by} turned on party mode until ${until}. Guests will be let in automatically.`
      : `Party mode is on until ${until}. Guests will be let in automatically.`;
  } else if (action === 'off') {
    await h.endParty();
    message = by ? `${by} turned off party mode.` : 'Party mode was turned off.';
  } else {
    return null;
  }

  // Nobody should be surprised that the door is self-service tonight.
  const others = parseResidents(env.RESIDENTS).filter((r) => r.name.toLowerCase() !== by?.toLowerCase());
  ctx.waitUntil(
    Promise.allSettled(
      others.map((r) => notify(env, r.ntfy_topic, { title: 'Party mode', message, tags: ['tada'] })),
    ),
  );
  return { party };
}

// Home Assistant (or its assistant): "Alex and Sam are coming over tonight".
async function guestsApi(request, env) {
  let body;
  try {
    body = await request.json();
  } catch {
    return json({ error: 'Bad request.' }, 400);
  }
  const by = cleanName(body?.by).slice(0, 40) || null;
  const result = await changeGuests(env, by, {
    action: body?.action,
    names: body?.names ?? body?.name,
    name: body?.name ?? (typeof body?.names === 'string' ? body.names : undefined),
    id: body?.id,
    hours: Number(body?.hours),
  });
  if (!result) {
    return json(
      {
        error: `action must be "add" (with names and hours 1-${GUEST_MAX_HOURS}), "remove" (with name or id) or "clear"`,
      },
      400,
    );
  }
  return json({ ...guestsJson(await house(env).getGuests(), env), ...result });
}

// Adds, removes or clears guest list entries. Returns null for a bad request,
// otherwise what changed.
async function changeGuests(env, by, { action, names, name, id, hours }) {
  const h = house(env);
  if (action === 'add') {
    const list = splitNames(names);
    if (!list.length || !validGuestHours(hours)) return null;
    const added = await h.addGuests(list, by, hours);
    return { added: added.map((g) => g.name) };
  }
  if (action === 'remove') {
    const target = typeof id === 'string' && id ? { id } : typeof name === 'string' && name.trim() ? { name } : null;
    if (!target) return null;
    const removed = await h.removeGuests(target);
    return { removed: removed.map((g) => g.name) };
  }
  if (action === 'clear') {
    await h.clearGuests();
    return { cleared: true };
  }
  return null;
}

function guestsJson(guests, env) {
  return {
    count: guests.length,
    names: guests.map((g) => g.name).join(', '),
    guests: guests.map((g) => ({
      id: g.id,
      name: g.name,
      by: g.by,
      until: g.until,
      until_iso: new Date(g.until).toISOString(),
      until_local: clock(g.until, env),
      arrived_iso: g.arrivedAt ? new Date(g.arrivedAt).toISOString() : null,
    })),
  };
}

// count: how many are new. names and text: everyone the wall should show, with
// text laid out for it (wall.js).
function arrivalsJson(fresh, shown) {
  return { count: fresh.length, names: shown, text: shown.length ? welcomeText(shown) : '' };
}

function partyJson(party) {
  return party
    ? { on: true, until: party.until, until_iso: new Date(party.until).toISOString(), by: party.by }
    : { on: false, until: null, until_iso: null, by: null };
}

// ---------------------------------------------------------------- helpers ---

// A page token from a scan of the tag, or null if missing, forged or expired.
// The kind check stops an approval link's token passing as a page token.
async function verifyPage(token, env) {
  if (typeof token !== 'string') return null;
  const claim = await verify(token, env.SIGNING_KEY);
  return claim?.k === 'page' ? claim : null;
}

// Cloudflare's rate limiting binding. Counted per Cloudflare location, so it
// is a brake on abuse rather than an exact quota. Absent in local tests.
async function allowed(limiter, key) {
  if (!limiter) return true;
  const { success } = await limiter.limit({ key });
  return success;
}

function securityHeaders(nonce) {
  return {
    'Cache-Control': 'no-store',
    // Approval tokens are in the URL; never leak them to another site.
    'Referrer-Policy': 'no-referrer',
    'X-Content-Type-Options': 'nosniff',
    'X-Frame-Options': 'DENY',
    'X-Robots-Tag': 'noindex, nofollow',
    'Content-Security-Policy': [
      "default-src 'none'",
      "style-src 'unsafe-inline'",
      nonce ? `script-src 'nonce-${nonce}'` : "script-src 'none'",
      "connect-src 'self'",
      "form-action 'self'",
      "base-uri 'none'",
      "frame-ancestors 'none'",
    ].join('; '),
  };
}

function html(body, status = 200, nonce = '') {
  return new Response(body, {
    status,
    headers: { 'Content-Type': 'text/html; charset=utf-8', ...securityHeaders(nonce) },
  });
}

function json(data, status = 200) {
  return new Response(JSON.stringify(data), {
    status,
    headers: { 'Content-Type': 'application/json', ...securityHeaders('') },
  });
}
