// Visitor check-in for the lobby door.
//
//   GET  /v/<TAG_SLUG>                 the page the NFC tag / QR code opens
//   POST /v/<TAG_SLUG>/visit           visitor submits a name -> residents notified
//   GET  /v/<TAG_SLUG>/status/<id>     visitor's page polls: waiting | approved | expired
//   GET  /a/<signed token>             resident taps the notification -> confirm page
//   POST /a/<signed token>             resident confirms -> door buzzes
//
// The visitor side can only ever send a notification. Opening the door always
// takes a resident's tap on a signed, expiring link, and a GET never opens it
// (link previews and prefetchers make GETs on their own).

import { sign, verify, randomId, safeEqual } from './sign.js';
import { openDoor, whoIsHome } from './door.js';
import { notify, parseResidents, pickRecipients } from './notify.js';
import * as pages from './pages.js';
import { VISIT_WINDOW_MS, cleanName } from './visit.js';

const VISIT_KV_TTL_S = 60 * 60;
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

async function route(request, env, ctx) {
  const url = new URL(request.url);
  const parts = url.pathname.split('/').filter(Boolean);
  const method = request.method;

  // Visitor routes sit behind the tag's secret slug, so the bare site and any
  // guessed path show nothing to internet scanners.
  if (parts[0] === 'v' && safeEqual(parts[1], env.TAG_SLUG)) {
    const basePath = `/v/${parts[1]}`;
    if (parts.length === 2 && method === 'GET') {
      const nonce = randomId();
      return html(pages.visitorPage({ basePath, windowMs: VISIT_WINDOW_MS, nonce }), 200, nonce);
    }
    if (parts.length === 3 && parts[2] === 'visit' && method === 'POST') {
      return createVisit(request, env, url);
    }
    if (parts.length === 4 && parts[2] === 'status' && method === 'GET') {
      return visitStatus(env, parts[3]);
    }
  }

  if (parts[0] === 'a' && parts.length === 2) {
    if (method === 'GET') return approvePage(env, parts[1]);
    if (method === 'POST') return approve(env, ctx, parts[1]);
  }

  return html(pages.notFoundPage(), 404);
}

// ---------------------------------------------------------------- visitor ---

async function createVisit(request, env, url) {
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

  // Honeypot: a field people never see. Bots that fill it get a convincing
  // success and no notification goes out.
  if (body?.website) return json({ id: randomId() });

  const name = cleanName(body?.name);
  if (!name) return json({ error: 'Please enter your name.' }, 400);

  const residents = parseResidents(env.RESIDENTS);
  const now = Date.now();
  const id = randomId();
  const { recipients, everyone } = pickRecipients(residents, await whoIsHome(env, now));

  const results = await Promise.allSettled(
    recipients.map(async (r) => {
      const token = await sign({ v: id, r: r.name, exp: now + VISIT_WINDOW_MS }, env.SIGNING_KEY);
      const link = `${url.origin}/a/${token}`;
      await notify(env, r.ntfy_topic, {
        title: "Someone's at the door",
        message:
          `${name} is at the front door. Tap to let them in.` +
          (everyone ? "\n(Sent to everyone: couldn't tell who's home.)" : ''),
        priority: 4,
        tags: ['door'],
        click: link,
        // Shown as a button where the ntfy app supports it. Tapping the
        // notification itself (the click link) always works.
        actions: [{ action: 'http', label: 'Let them in', url: link, method: 'POST', clear: true }],
      });
      return r.name;
    }),
  );

  const notified = results.filter((r) => r.status === 'fulfilled').map((r) => r.value);
  for (const r of results) if (r.status === 'rejected') console.error(r.reason);
  if (!notified.length) {
    return json({ error: "Couldn't reach anyone. Try calling or texting the person you're visiting." }, 502);
  }

  await env.VISITS.put(`visit:${id}`, JSON.stringify({ name, createdAt: now, status: 'waiting', notified }), {
    expirationTtl: VISIT_KV_TTL_S,
  });
  return json({ id });
}

async function visitStatus(env, id) {
  if (!ID_RE.test(id)) return json({ status: 'expired' });
  const visit = await loadVisit(env, id);
  if (!visit) return json({ status: 'expired' });
  if (visit.status === 'approved') return json({ status: 'approved' });
  if (Date.now() - visit.createdAt > VISIT_WINDOW_MS) return json({ status: 'expired' });
  return json({ status: 'waiting' });
}

// --------------------------------------------------------------- resident ---

async function approvePage(env, token) {
  const claim = await verify(token, env.SIGNING_KEY);
  const visit = claim && (await loadVisit(env, claim.v));
  if (!visit) return html(pages.expiredPage(), 410);
  if (visit.status === 'approved') return html(pages.alreadyPage({ name: visit.name, by: visit.approvedBy }));
  return html(pages.approvePage({ name: visit.name }));
}

async function approve(env, ctx, token) {
  const claim = await verify(token, env.SIGNING_KEY);
  const visit = claim && (await loadVisit(env, claim.v));
  if (!visit) return html(pages.expiredPage(), 410);
  if (visit.status === 'approved') return html(pages.alreadyPage({ name: visit.name, by: visit.approvedBy }));

  try {
    await openDoor(env, `visitor-via-${claim.r}`);
  } catch (err) {
    console.error(err);
    return html(pages.failedPage(), 502);
  }

  // Two residents tapping at once can both get here; the ESP32's own rate
  // limit turns the second open into a no-op, so that race is harmless.
  visit.status = 'approved';
  visit.approvedBy = claim.r;
  visit.approvedAt = Date.now();
  await env.VISITS.put(`visit:${claim.v}`, JSON.stringify(visit), { expirationTtl: VISIT_KV_TTL_S });

  // Tell everyone else who was asked, so nobody else goes to buzz them in.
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

  return html(pages.approvedPage({ name: visit.name }));
}

// ---------------------------------------------------------------- helpers ---

async function loadVisit(env, id) {
  if (typeof id !== 'string' || !ID_RE.test(id)) return null;
  return (await env.VISITS.get(`visit:${id}`, 'json')) || null;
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
