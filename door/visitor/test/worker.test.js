// End-to-end tests of the Worker, run in Node with fake Adafruit IO, ntfy and
// KV. Run with: npm test
import { test, beforeEach } from 'node:test';
import assert from 'node:assert/strict';
import worker from '../src/index.js';
import { cleanName, VISIT_WINDOW_MS } from '../src/visit.js';
import { sign, verify } from '../src/sign.js';

const ORIGIN = 'https://door.example.workers.dev';
const SLUG = 'tag-slug-0123456789';
const TOPICS = { Kevin: 'door-kevin-aaaaaaaaaaaaaaaaaaaa', Jace: 'door-jace-bbbbbbbbbbbbbbbbbbbbb', Derek: 'door-derek-cccccccccccccccccccc' };

let env, ctx, calls, presence, aioOpenStatus;

function makeKV() {
  const m = new Map();
  return {
    store: m,
    async get(k, type) {
      const v = m.get(k);
      return v === undefined ? null : type === 'json' ? JSON.parse(v) : v;
    },
    async put(k, v) {
      m.set(k, v);
    },
  };
}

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
    RESIDENTS: JSON.stringify(Object.entries(TOPICS).map(([name, ntfy_topic]) => ({ name, ntfy_topic }))),
    DOOR_FEED: 'door',
    PRESENCE_FEED: 'door-presence',
    NTFY_SERVER: 'https://ntfy.test',
    VISITS: makeKV(),
  };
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
const ntfyCalls = () => calls.filter((c) => c.url === env.NTFY_SERVER);
const openCalls = () => calls.filter((c) => c.url.endsWith('/feeds/door/data'));

async function visit(name = 'Sam') {
  const res = await post(`/v/${SLUG}/visit`, { name });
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
  const res = await req(`/v/${SLUG}`);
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
    assert.match(c.body.message, /^Sam is at the front door/);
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
  assert.equal((await post(`/v/${SLUG}/visit`, { name: '   ' })).status, 400);
  assert.equal((await post(`/v/${SLUG}/visit`, {})).status, 400);
  assert.equal(cleanName('  Sam\u0000‮  Lee \n'), 'Sam Lee');
  assert.equal(Array.from(cleanName('x'.repeat(100))).length, 40);
  assert.equal(ntfyCalls().length, 0);
});

test('honeypot submissions look successful but notify nobody', async () => {
  const res = await post(`/v/${SLUG}/visit`, { name: 'Bot', website: 'http://spam' });
  assert.equal(res.status, 200);
  assert.equal(ntfyCalls().length, 0);
});

test('rate limited visitors get 429 and notify nobody', async () => {
  env.VISIT_LIMITER = { limit: async () => ({ success: false }) };
  const res = await post(`/v/${SLUG}/visit`, { name: 'Sam' });
  assert.equal(res.status, 429);
  assert.equal(ntfyCalls().length, 0);
});

test('if no notification can be delivered, the visitor is told', async () => {
  const realFetch = globalThis.fetch;
  globalThis.fetch = async (url, init) =>
    String(url) === env.NTFY_SERVER ? new Response('down', { status: 500 }) : realFetch(url, init);
  const res = await post(`/v/${SLUG}/visit`, { name: 'Sam' });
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

  // A second resident tapping afterwards does not buzz again.
  calls = [];
  const again = await req(linkPath(kevin), { method: 'POST' });
  assert.match(await again.text(), /Kevin already let Sam in/);
  assert.equal(openCalls().length, 0);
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
  const rec = JSON.parse(env.VISITS.store.get(`visit:${id}`));
  rec.createdAt -= VISIT_WINDOW_MS + 1;
  env.VISITS.store.set(`visit:${id}`, JSON.stringify(rec));
  assert.equal((await (await req(`/v/${SLUG}/status/${id}`)).json()).status, 'expired');
  assert.equal((await (await req(`/v/${SLUG}/status/not-an-id`)).json()).status, 'expired');
});
