// End-to-end tests of the Worker, run in Node with fake Adafruit IO, ntfy and
// KV. Run with: npm test
import { test, beforeEach } from 'node:test';
import assert from 'node:assert/strict';
import worker from '../src/index.js';
import { makeHouseNamespace } from './support/fake-house.js';
import { cleanName, VISIT_WINDOW_MS, REBUZZ_WINDOW_MS, REBUZZ_MAX, REBUZZ_GAP_MS } from '../src/visit.js';
import { sign, verify } from '../src/sign.js';

const ORIGIN = 'https://door.example.workers.dev';
const SLUG = 'tag-slug-0123456789';
const KEYS = { Kevin: 'key-kevin-aaaaaaaaaaaaaaaaaaaa', Jace: 'key-jace-bbbbbbbbbbbbbbbbbbbbbb' }; // Derek has none
const TOPICS = { Kevin: 'door-kevin-aaaaaaaaaaaaaaaaaaaa', Jace: 'door-jace-bbbbbbbbbbbbbbbbbbbbb', Derek: 'door-derek-cccccccccccccccccccc' };

let env, ctx, calls, presence, aioOpenStatus;

beforeEach(() => {
  calls = [];
  presence = { value: JSON.stringify({ home: ['Kevin', 'Jace'] }), created_at: new Date().toISOString() };
  aioOpenStatus = 200;
  env = {
    AIO_USERNAME: 'someone',
    AIO_KEY: 'aio_test',
    VISITOR_TOKEN: 'visitortoken123',
    SIGNING_KEY: 'k'.repeat(40),
    TAG_SLUG: SLUG,
    RESIDENTS: JSON.stringify(
      Object.entries(TOPICS).map(([name, ntfy_topic]) => ({ name, ntfy_topic, ...(KEYS[name] && { key: KEYS[name] }) })),
    ),
    TIMEZONE: 'America/New_York',
    PARTY_DELAY_MS: '0',
    HA_API_TOKEN: 'ha-token-0123456789abcdef0123456789',
    DOOR_FEED: 'door',
    PRESENCE_FEED: 'door-presence',
    NTFY_SERVER: 'https://ntfy.test',
  };
  env.HOUSE = makeHouseNamespace(env);
  const pending = [];
  ctx = { waitUntil: (p) => pending.push(p), pending };

  globalThis.fetch = async (url, init = {}) => {
    url = String(url);
    calls.push({ url, init, body: init.body ? JSON.parse(init.body) : undefined });
    if (url.endsWith('/feeds/door-presence/data/last')) {
      return presence ? Response.json(presence) : new Response('nope', { status: 404 });
    }
    if (url.endsWith('/feeds/door/data')) return new Response('{}', { status: aioOpenStatus });
    if (url === env.NTFY_SERVER) return new Response('{}');
    throw new Error(`unexpected fetch ${url}`);
  };
});

const req = (path, init) => worker.fetch(new Request(ORIGIN + path, init), env, ctx);
const post = (path, data) =>
  req(path, { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: data && JSON.stringify(data) });
// What scanning the tag does: the tag URL redirects to a fresh page.
async function openPage() {
  const r = await req(`/v/${SLUG}`);
  assert.equal(r.status, 303);
  return req(new URL(r.headers.get('Location'), ORIGIN).pathname);
}
const pageToken = (ms = 5 * 60 * 1000) => sign({ k: 'page', exp: Date.now() + ms }, env.SIGNING_KEY);
const postVisit = async (data) => post(`/v/${SLUG}/visit`, { session: await pageToken(), ...data });
const ntfyCalls = () => calls.filter((c) => c.url === env.NTFY_SERVER);
const openCalls = () => calls.filter((c) => c.url.endsWith('/feeds/door/data'));

async function visit(name = 'Sam') {
  const res = await postVisit({ name });
  assert.equal(res.status, 200);
  return (await res.json()).id;
}
const linkPath = (n) => new URL(n.body.click).pathname;

// ------------------------------------------------------------------ routing ---

test('site root, wrong slug and unknown paths are 404', async () => {
  for (const p of ['/', '/v', '/v/wrong-slug', `/v/${SLUG}/nope`, '/a']) {
    assert.equal((await req(p)).status, 404, p);
  }
});

test('visitor page is served with a nonce-locked CSP and no resident names', async () => {
  const res = await openPage();
  assert.equal(res.status, 200);
  const csp = res.headers.get('Content-Security-Policy');
  const nonce = csp.match(/'nonce-([0-9a-f]+)'/)[1];
  const page = await res.text();
  assert.ok(page.includes(`<script nonce="${nonce}">`));
  for (const name of Object.keys(TOPICS)) assert.ok(!page.includes(name), `leaks ${name}`);
  assert.equal(res.headers.get('Referrer-Policy'), 'no-referrer');
});

// ------------------------------------------------------------------- visits ---

test('a visit notifies only the residents who are home, with signed links', async () => {
  const id = await visit('Sam');
  const sent = ntfyCalls();
  assert.deepEqual(sent.map((c) => c.body.topic).sort(), [TOPICS.Jace, TOPICS.Kevin].sort());
  for (const c of sent) {
    assert.match(c.body.message, /^At the front door: Sam\./);
    assert.ok(!c.body.message.includes('everyone'));
    const token = linkPath(c).split('/')[2];
    const claim = await verify(token, env.SIGNING_KEY);
    assert.equal(claim.v, id);
    assert.ok(['Kevin', 'Jace'].includes(claim.r));
    assert.equal(c.body.actions[0].method, 'POST');
  }
  assert.equal(openCalls().length, 0, 'a visit alone must never open the door');
  const status = await (await req(`/v/${SLUG}/status/${id}`)).json();
  assert.equal(status.status, 'waiting');
});

test('stale presence notifies everyone', async () => {
  presence.created_at = new Date(Date.now() - 60 * 60 * 1000).toISOString();
  await visit();
  assert.equal(ntfyCalls().length, 3);
  assert.ok(ntfyCalls()[0].body.message.includes('everyone'));
});

test('missing presence feed or nobody home notifies everyone', async () => {
  presence = null;
  await visit();
  assert.equal(ntfyCalls().length, 3);

  calls = [];
  presence = { value: '{"home":[]}', created_at: new Date().toISOString() };
  await visit();
  assert.equal(ntfyCalls().length, 3);
});

test('empty names are rejected; names are cleaned and capped', async () => {
  assert.equal((await postVisit({ name: '   ' })).status, 400);
  assert.equal((await postVisit({})).status, 400);
  assert.equal(cleanName('  Sam\u0000‮  Lee \n'), 'Sam Lee');
  assert.equal(Array.from(cleanName('x'.repeat(200))).length, 80);
  assert.equal(cleanName('Sam, Alex & Jordan'), 'Sam, Alex & Jordan');
  assert.equal(ntfyCalls().length, 0);
});

test('honeypot submissions look successful but notify nobody', async () => {
  const res = await postVisit({ name: 'Bot', website: 'http://spam' });
  assert.equal(res.status, 200);
  assert.equal(ntfyCalls().length, 0);
});

test('rate limited visitors get 429 and notify nobody', async () => {
  env.VISIT_LIMITER = { limit: async () => ({ success: false }) };
  const res = await postVisit({ name: 'Sam' });
  assert.equal(res.status, 429);
  assert.equal(ntfyCalls().length, 0);
});

test('if no notification can be delivered, the visitor is told', async () => {
  const realFetch = globalThis.fetch;
  globalThis.fetch = async (url, init) =>
    String(url) === env.NTFY_SERVER ? new Response('down', { status: 500 }) : realFetch(url, init);
  const res = await postVisit({ name: 'Sam' });
  assert.equal(res.status, 502);
  assert.match((await res.json()).error, /calling or texting/);
});

// ----------------------------------------------------------------- approval ---

test('GET on the approval link shows a confirm page and never opens the door', async () => {
  await visit('<b>Sam</b>');
  const res = await req(linkPath(ntfyCalls()[0]));
  assert.equal(res.status, 200);
  const page = await res.text();
  assert.ok(page.includes('&lt;b&gt;Sam&lt;/b&gt;'), 'name is HTML-escaped');
  assert.ok(!page.includes('<b>Sam</b>'));
  assert.equal(openCalls().length, 0);
});

test('POST on the approval link opens the door once and tells the others', async () => {
  const id = await visit('Sam');
  const kevin = ntfyCalls().find((c) => c.body.topic === TOPICS.Kevin);
  calls = [];

  const res = await req(linkPath(kevin), { method: 'POST' });
  assert.equal(res.status, 200);
  assert.match(await res.text(), /Buzzing now/);

  const opens = openCalls();
  assert.equal(opens.length, 1);
  assert.equal(opens[0].init.headers['X-AIO-Key'], 'aio_test');
  assert.equal(opens[0].body.value, 'visitortoken123:visitor-via-Kevin');

  await Promise.all(ctx.pending);
  const followUps = ntfyCalls();
  assert.deepEqual(followUps.map((c) => c.body.topic), [TOPICS.Jace], 'only others who were asked');
  assert.equal(followUps[0].body.message, 'Kevin let Sam in.');

  assert.equal((await (await req(`/v/${SLUG}/status/${id}`)).json()).status, 'approved');

  // Tapping again right away: success, but no second buzz on top of the first.
  calls = [];
  const again = await (await req(linkPath(kevin), { method: 'POST' })).text();
  assert.match(again, /Buzzing now/);
  assert.ok(!again.includes('Everyone else was told'));
  assert.equal(openCalls().length, 0);
});

test('a resident can buzz an admitted guest again once the first buzz is over', async () => {
  const id = await visit('Sam');
  const kevin = linkPath(ntfyCalls().find((c) => c.body.topic === TOPICS.Kevin));
  await req(kevin, { method: 'POST' });
  await Promise.all(ctx.pending);
  age(id, 10 * 1000);
  calls = [];
  ctx.pending.length = 0;

  assert.match(await (await req(kevin)).text(), /Tap again if they missed the buzz/);
  const page = await (await req(kevin, { method: 'POST' })).text();
  assert.match(page, /Buzzing now/);
  assert.equal(openCalls().length, 1, 'buzzed again');
  await Promise.all(ctx.pending);
  assert.equal(ntfyCalls().length, 0, 'nobody re-notified');
  assert.equal(structuredClone(env.HOUSE.storage.data.get(`visit:${id}`)).rebuzzes ?? 0, 0, "guest's own turns untouched");
});

test('a failed open leaves the visit pending so the resident can retry', async () => {
  const id = await visit();
  aioOpenStatus = 500;
  const res = await req(linkPath(ntfyCalls()[0]), { method: 'POST' });
  assert.equal(res.status, 502);
  assert.equal((await (await req(`/v/${SLUG}/status/${id}`)).json()).status, 'waiting');
});

test('forged, tampered and expired approval links are refused', async () => {
  const id = await visit();
  const real = linkPath(ntfyCalls()[0]).split('/')[2];
  const forged = await sign({ v: id, r: 'Kevin', exp: Date.now() + 60000 }, 'x'.repeat(40));
  const expired = await sign({ v: id, r: 'Kevin', exp: Date.now() - 1 }, env.SIGNING_KEY);
  const tampered = real.slice(0, -2) + (real.endsWith('AA') ? 'BB' : 'AA');
  for (const t of [forged, expired, tampered, 'garbage', 'a.b.c']) {
    const res = await req(`/a/${t}`, { method: 'POST' });
    assert.equal(res.status, 410, t);
  }
  assert.equal(openCalls().length, 0);
});

test('visitor status expires after the answer window', async () => {
  const id = await visit();
  const rec = structuredClone(env.HOUSE.storage.data.get(`visit:${id}`));
  rec.createdAt -= VISIT_WINDOW_MS + 1;
  env.HOUSE.storage.data.set(`visit:${id}`, rec);
  assert.equal((await (await req(`/v/${SLUG}/status/${id}`)).json()).status, 'expired');
  assert.equal((await (await req(`/v/${SLUG}/status/not-an-id`)).json()).status, 'expired');
});

// --------------------------------------------------------------- party mode ---

const form = (path, fields) => req(path, { method: 'POST', body: new URLSearchParams(fields) });

test('control pages exist only for residents with a key', async () => {
  assert.equal((await req(`/r/${KEYS.Kevin}`)).status, 200);
  assert.equal((await req('/r/key-wrong-aaaaaaaaaaaaaaaaaaaa')).status, 404);
  assert.equal((await req('/r/')).status, 404);
  assert.equal((await form('/r/nope', { action: 'on', hours: '4' })).status, 404);
  const page = await (await req(`/r/${KEYS.Kevin}`)).text();
  assert.match(page, /Off/);
  assert.ok(page.includes(`${ORIGIN}/v/${SLUG}`), 'shows the guest link');
});

test('in party mode, guests see the normal flow and are let in a moment later', async () => {
  const res = await form(`/r/${KEYS.Kevin}`, { action: 'on', hours: '4' });
  assert.equal(res.status, 303);
  assert.equal(res.headers.get('Location'), `/r/${KEYS.Kevin}`);
  await Promise.all(ctx.pending);

  // Everyone else is told, with the end time.
  const told = ntfyCalls();
  assert.deepEqual(told.map((c) => c.body.topic).sort(), [TOPICS.Derek, TOPICS.Jace].sort());
  assert.match(told[0].body.message, /^Kevin turned on party mode until \d{1,2}:\d{2} [AP]M\./);

  const visitorPage = await (await openPage()).text();
  assert.match(visitorPage, /Let them know/, 'same page as always');
  assert.ok(!/party/i.test(visitorPage), 'nothing gives party mode away');
  assert.match(await (await req(`/r/${KEYS.Jace}`)).text(), /On until .*Turned on by Kevin/s);

  calls = [];
  ctx.pending.length = 0;
  const v = await postVisit({ name: 'Sam & Alex' });
  const data = await v.json();
  assert.deepEqual(Object.keys(data), ['id'], 'same response as a normal visit');
  const waiting = req(`/v/${SLUG}/status/${data.id}?wait=1`).then((r) => r.json());

  await Promise.all(ctx.pending); // the short pause, then the door
  assert.equal((await waiting).status, 'approved', "the guest's waiting page is let in");
  assert.equal(openCalls().length, 1, 'door opened without anyone approving');
  assert.equal(openCalls()[0].body.value, 'visitortoken123:party-guest');

  const notes = ntfyCalls();
  assert.deepEqual(notes.map((c) => c.body.topic).sort(), [TOPICS.Jace, TOPICS.Kevin].sort(), 'only those home');
  for (const n of notes) {
    assert.equal(n.body.priority, 2, 'quiet');
    assert.equal(n.body.click, undefined, 'no approval link needed');
    assert.equal(n.body.message, 'Sam & Alex buzzed in (party mode).');
  }
});

test('party mode switches itself off when its time is up', async () => {
  await form(`/r/${KEYS.Kevin}`, { action: 'on', hours: '2' });
  const rec = structuredClone(env.HOUSE.storage.data.get('party'));
  rec.until = Date.now() - 1;
  env.HOUSE.storage.data.set('party', rec);

  calls = [];
  const data = await (await postVisit({ name: 'Late' })).json();
  assert.equal(data.admitted, undefined);
  assert.equal(openCalls().length, 0);
  assert.match(ntfyCalls()[0].body.message, /Tap to let them in/);
  assert.match(await (await req(`/r/${KEYS.Kevin}`)).text(), /Off/);
});

test('any resident with a key can turn party mode off', async () => {
  await form(`/r/${KEYS.Kevin}`, { action: 'on', hours: '8' });
  calls = [];
  ctx.pending.length = 0;
  assert.equal((await form(`/r/${KEYS.Jace}`, { action: 'off' })).status, 303);
  await Promise.all(ctx.pending);
  assert.ok(ntfyCalls().some((c) => c.body.message === 'Jace turned off party mode.'));

  calls = [];
  await postVisit({ name: 'Sam' });
  assert.equal(openCalls().length, 0, 'back to needing approval');
});

test('only the offered party lengths are accepted', async () => {
  for (const hours of ['0', '24', '1000', 'abc', '']) {
    assert.equal((await form(`/r/${KEYS.Kevin}`, { action: 'on', hours })).status, 400, hours);
  }
  assert.equal((await form(`/r/${KEYS.Kevin}`, { action: 'explode' })).status, 400);
  assert.equal(env.HOUSE.storage.data.get('party'), undefined);
});

test('if the door cannot be reached in party mode, residents are asked instead', async () => {
  await form(`/r/${KEYS.Kevin}`, { action: 'on', hours: '4' });
  aioOpenStatus = 500;
  calls = [];
  ctx.pending.length = 0;
  const data = await (await postVisit({ name: 'Sam' })).json();
  await Promise.all(ctx.pending);
  assert.ok(ntfyCalls().some((c) => /Tap to let them in/.test(c.body.message)));
  assert.equal((await (await req(`/v/${SLUG}/status/${data.id}`)).json()).status, 'waiting');
});

test('the party pause is between 1 and 5 seconds', async () => {
  const { partyDelayMs } = await import('../src/party.js');
  for (let i = 0; i < 200; i++) {
    const ms = partyDelayMs({});
    assert.ok(ms >= 1000 && ms <= 5000, String(ms));
  }
});

// ------------------------------------------------------------- buzz again ---

const rebuzz = (id) => req(`/v/${SLUG}/rebuzz/${id}`, { method: 'POST' });

// Shift a visit's timestamps into the past, as if time had passed.
function age(id, ms) {
  const rec = structuredClone(env.HOUSE.storage.data.get(`visit:${id}`));
  for (const k of ['createdAt', 'approvedAt', 'lastBuzzAt']) if (rec[k]) rec[k] -= ms;
  env.HOUSE.storage.data.set(`visit:${id}`, rec);
}

// Let in, and the first buzz already over: a guest who missed it.
async function approvedVisit() {
  const id = await visit('Sam');
  await req(linkPath(ntfyCalls()[0]), { method: 'POST' });
  age(id, REBUZZ_GAP_MS);
  calls = [];
  return id;
}

test('a let-in visitor can buzz again, and status says for how long', async () => {
  const id = await approvedVisit();
  const st = await (await req(`/v/${SLUG}/status/${id}`)).json();
  assert.equal(st.status, 'approved');
  // About two minutes, less the 6 s the helper ages the visit by.
  assert.ok(st.rebuzzMs > REBUZZ_WINDOW_MS - REBUZZ_GAP_MS - 5000 && st.rebuzzMs <= REBUZZ_WINDOW_MS - REBUZZ_GAP_MS);

  const res = await rebuzz(id);
  assert.equal(res.status, 200);
  assert.equal(openCalls().length, 1);
  assert.equal(openCalls()[0].body.value, 'visitortoken123:rebuzz');
});

test('buzz again is refused before approval, for unknown visits, and after the window', async () => {
  const id = await visit('Sam');
  calls = [];
  assert.equal((await rebuzz(id)).status, 409, 'not let in yet');
  assert.equal((await rebuzz('f'.repeat(32))).status, 410, 'unknown visit');
  assert.equal((await rebuzz('not-an-id')).status, 410);

  const ok = await approvedVisit();
  age(ok, REBUZZ_WINDOW_MS + 1);
  assert.equal((await rebuzz(ok)).status, 410, 'window closed');
  assert.equal((await (await req(`/v/${SLUG}/status/${ok}`)).json()).rebuzzMs, 0);
  assert.equal(openCalls().length, 0);
});

test('buzz again needs a gap between buzzes and is capped', async () => {
  const id = await approvedVisit();
  assert.equal((await rebuzz(id)).status, 200);
  assert.equal((await rebuzz(id)).status, 429, 'too soon: the first buzz is still going');
  for (let i = 1; i < REBUZZ_MAX; i++) {
    age(id, REBUZZ_GAP_MS);
    assert.equal((await rebuzz(id)).status, 200);
  }
  age(id, REBUZZ_GAP_MS);
  assert.equal((await rebuzz(id)).status, 410, 'used up');
  assert.equal(openCalls().length, REBUZZ_MAX);
});

test('party guests can buzz again too', async () => {
  await form(`/r/${KEYS.Kevin}`, { action: 'on', hours: '4' });
  calls = [];
  ctx.pending.length = 0;
  const data = await (await postVisit({ name: 'Sam' })).json();
  await Promise.all(ctx.pending);
  assert.equal((await rebuzz(data.id)).status, 429, 'first buzz still going');
  age(data.id, REBUZZ_GAP_MS);
  assert.equal((await rebuzz(data.id)).status, 200);
  assert.equal(openCalls().length, 2, 'first entry plus one rebuzz');
});

test('a failed buzz-again can be retried without using up a turn', async () => {
  const id = await approvedVisit();
  aioOpenStatus = 500;
  assert.equal((await rebuzz(id)).status, 502);
  aioOpenStatus = 200;
  assert.equal((await rebuzz(id)).status, 200, 'no gap imposed by a failed attempt');
  assert.equal(structuredClone(env.HOUSE.storage.data.get(`visit:${id}`)).rebuzzes, 1);
});

// ---------------------------------------------------- instant let-in, races ---

test("a waiting visitor's page hears about the approval the instant it happens", async () => {
  const id = await visit('Sam');
  const link = linkPath(ntfyCalls()[0]);

  const started = Date.now();
  const waiting = req(`/v/${SLUG}/status/${id}?wait=1`).then((r) => r.json());
  // Still held open: nothing has happened yet.
  const early = await Promise.race([waiting, new Promise((r) => setTimeout(() => r('still waiting'), 150))]);
  assert.equal(early, 'still waiting');

  await req(link, { method: 'POST' });
  const status = await waiting;
  assert.equal(status.status, 'approved');
  assert.ok(Date.now() - started < 1000, 'answered right away, not on a timer');
});

test('a held status request comes back as waiting when it times out', async (t) => {
  t.mock.timers.enable({ apis: ['setTimeout'] });
  const id = await visit();
  const waiting = req(`/v/${SLUG}/status/${id}?wait=1`).then((r) => r.json());
  await new Promise((r) => setImmediate(r));
  t.mock.timers.tick(20 * 1000);
  assert.equal((await waiting).status, 'waiting');
});

test('two residents tapping at once open the door once', async () => {
  await visit('Sam');
  const [kevin, jace] = ntfyCalls().map(linkPath);
  calls = [];
  const [a, b] = await Promise.all([req(kevin, { method: 'POST' }), req(jace, { method: 'POST' })]);
  const pagesSeen = [await a.text(), await b.text()];
  assert.equal(openCalls().length, 1, 'one buzz');
  assert.ok(pagesSeen.every((p) => /Buzzing now/.test(p)), 'both see success');
});

test('while a resident is mid-approval, the visitor still sees waiting', async () => {
  const id = await visit('Sam');
  await env.HOUSE.instance.claim(id);
  assert.equal((await (await req(`/v/${SLUG}/status/${id}`)).json()).status, 'waiting');
  const link = linkPath(ntfyCalls()[1]);
  calls = [];
  const page = await (await req(link, { method: 'POST' })).text();
  assert.match(page, /Buzzing now/);
  assert.equal(openCalls().length, 0, 'the other open is already under way');
});

test('old visits are cleaned up by the hourly alarm', async () => {
  const id = await visit();
  age(id, 2 * 60 * 60 * 1000);
  const fresh = await visit();
  await env.HOUSE.instance.alarm();
  assert.equal(env.HOUSE.storage.data.has(`visit:${id}`), false);
  assert.equal(env.HOUSE.storage.data.has(`visit:${fresh}`), true);
});

// ----------------------------------------------------- page expiry (rescan) ---

test('scanning the tag redirects to a fresh page that works for 5 minutes', async () => {
  const r = await req(`/v/${SLUG}`);
  assert.equal(r.status, 303);
  const loc = r.headers.get('Location');
  assert.match(loc, new RegExp(`^/v/${SLUG}/s/[^/]+$`));
  const token = loc.split('/').pop();
  const claim = await verify(token, env.SIGNING_KEY);
  assert.equal(claim.k, 'page');
  assert.ok(Math.abs(claim.exp - (Date.now() + 5 * 60 * 1000)) < 5000);

  const page = await (await req(loc)).text();
  assert.ok(page.includes(JSON.stringify(token)), 'page carries its token for submitting');
  assert.match(page, /Your name\(s\)/);
});

test('an expired page shows "scan the tag again" and cannot submit', async () => {
  const old = await pageToken(-1);
  const res = await req(`/v/${SLUG}/s/${old}`);
  assert.equal(res.status, 410);
  const page = await res.text();
  assert.match(page, /Scan the tag again/);
  assert.ok(!page.includes('Your name(s)'), 'no form');

  for (const session of [old, undefined, 'garbage']) {
    const r = await post(`/v/${SLUG}/visit`, { name: 'Sam', session });
    assert.equal(r.status, 410, String(session));
    assert.equal((await r.json()).expired, true);
  }
  assert.equal(ntfyCalls().length, 0);
  assert.equal(openCalls().length, 0);
});

test('a stale page cannot open the door even in party mode', async () => {
  await form(`/r/${KEYS.Kevin}`, { action: 'on', hours: '4' });
  calls = [];
  const r = await post(`/v/${SLUG}/visit`, { name: 'Sam', session: await pageToken(-1) });
  assert.equal(r.status, 410);
  assert.equal(openCalls().length, 0);
});

test('page tokens and approval tokens cannot stand in for each other', async () => {
  await visit('Sam');
  const approval = linkPath(ntfyCalls()[0]).split('/')[2];
  calls = [];
  assert.equal((await req(`/v/${SLUG}/s/${approval}`)).status, 410, 'approval token is not a page');
  assert.equal((await post(`/v/${SLUG}/visit`, { name: 'X', session: approval })).status, 410);
  const page = await pageToken();
  assert.equal((await req(`/a/${page}`, { method: 'POST' })).status, 410, 'page token is not an approval');
  assert.equal(openCalls().length, 0);
});

test('a page token from another site key is refused', async () => {
  const forged = await sign({ k: 'page', exp: Date.now() + 60000 }, 'z'.repeat(40));
  assert.equal((await req(`/v/${SLUG}/s/${forged}`)).status, 410);
  assert.equal((await req(`/v/wrong-slug/s/${await pageToken()}`)).status, 404, 'still needs the slug');
});

// ------------------------------------------------------------- rate limits ---

// Behaves like Cloudflare's binding: `limit` hits per key, then refused.
function fakeLimiter(limit) {
  const hits = new Map();
  return {
    async limit({ key }) {
      hits.set(key, (hits.get(key) || 0) + 1);
      return { success: hits.get(key) <= limit };
    },
  };
}

test('5 visits a minute per IP, but only 3 for the same name', async () => {
  env.VISIT_LIMITER = fakeLimiter(5);
  env.NAME_LIMITER = fakeLimiter(3);
  const fromIp = (ip, name) =>
    pageToken().then((session) =>
      req(`/v/${SLUG}/visit`, {
        method: 'POST',
        headers: { 'Content-Type': 'application/json', 'CF-Connecting-IP': ip },
        body: JSON.stringify({ name, session }),
      }),
    );

  // Same name, even differently cased and spaced and from different IPs.
  const sameName = [];
  for (const [ip, name] of [['1.1.1.1', 'Sam'], ['2.2.2.2', 'sam'], ['3.3.3.3', '  SAM '], ['4.4.4.4', 'Sam']]) {
    sameName.push((await fromIp(ip, name)).status);
  }
  assert.deepEqual(sameName, [200, 200, 200, 429]);

  // One IP, different names: 5 get through, the 6th doesn't.
  const oneIp = [];
  for (const name of ['A', 'B', 'C', 'D', 'E', 'F']) oneIp.push((await fromIp('9.9.9.9', name)).status);
  assert.deepEqual(oneIp, [200, 200, 200, 200, 200, 429]);
});

// --------------------------------------------------------- Home Assistant API ---

const api = (init = {}, token = env.HA_API_TOKEN) =>
  req('/api/party', {
    ...init,
    headers: { 'Content-Type': 'application/json', ...(token && { Authorization: `Bearer ${token}` }) },
  });

test('the party API is invisible without the Home Assistant token', async () => {
  for (const token of [null, 'wrong', `${env.HA_API_TOKEN}x`]) {
    assert.equal((await api({}, token)).status, 404, String(token));
    assert.equal((await api({ method: 'POST', body: '{"action":"on","hours":4}' }, token)).status, 404);
  }
  delete env.HA_API_TOKEN;
  assert.equal((await api({}, 'anything')).status, 404, 'no token configured: no API');
  assert.equal(env.HOUSE.storage.data.get('party'), undefined);
});

test('Home Assistant can read, turn on and turn off party mode', async () => {
  assert.deepEqual(await (await api()).json(), { on: false, until: null, until_iso: null, by: null });

  const on = await (await api({ method: 'POST', body: JSON.stringify({ action: 'on', hours: 2, by: 'Jace' }) })).json();
  assert.equal(on.on, true);
  assert.equal(on.by, 'Jace');
  assert.ok(Math.abs(on.until - (Date.now() + 2 * 3600 * 1000)) < 5000);
  assert.equal(new Date(on.until_iso).getTime(), on.until);

  await Promise.all(ctx.pending);
  assert.deepEqual(ntfyCalls().map((c) => c.body.topic).sort(), [TOPICS.Derek, TOPICS.Kevin].sort(), 'Jace not told about own change');
  assert.match(await (await req(`/r/${KEYS.Kevin}`)).text(), /Turned on by Jace/, 'same party mode as the links');

  assert.equal((await (await api()).json()).on, true);
  const off = await (await api({ method: 'POST', body: '{"action":"off"}' })).json();
  assert.equal(off.on, false);
  assert.equal((await (await api()).json()).on, false);
});

test('Home Assistant changes with no known person name nobody', async () => {
  for (const by of [undefined, '', '   ']) {
    calls = [];
    ctx.pending.length = 0;
    await api({ method: 'POST', body: JSON.stringify({ action: 'on', hours: 4, by }) });
    await Promise.all(ctx.pending);
    assert.equal(ntfyCalls().length, 3, 'every resident told');
    assert.match(ntfyCalls()[0].body.message, /^Party mode is on until \d{1,2}:\d{2} [AP]M\. Guests/);
    assert.ok(!/Home Assistant/.test(ntfyCalls()[0].body.message));
  }
  const page = await (await req(`/r/${KEYS.Kevin}`)).text();
  assert.match(page, /On until/);
  assert.ok(!/Turned on by/.test(page));

  calls = [];
  ctx.pending.length = 0;
  await api({ method: 'POST', body: '{"action":"off"}' });
  await Promise.all(ctx.pending);
  assert.equal(ntfyCalls()[0].body.message, 'Party mode was turned off.');
});

test('the party API rejects bad requests', async () => {
  for (const body of ['not json', '{"action":"on","hours":3}', '{"action":"on"}', '{"action":"explode"}', '{}']) {
    assert.equal((await api({ method: 'POST', body })).status, 400, body);
  }
  assert.equal(env.HOUSE.storage.data.get('party'), undefined);
});
