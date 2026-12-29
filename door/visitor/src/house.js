// All of the site's state, in one Durable Object: visits, party mode and
// the guest list.
//
// Why not KV: KV caches reads for up to a minute per Cloudflare location, so
// a visitor's phone could keep seeing "waiting" long after a resident let
// them in -- and the buzz only lasts a few seconds. A Durable Object is one
// instance with strongly consistent storage, and it can hold a visitor's
// status request open and answer it the instant the door opens.
//
// It also makes every check-then-change atomic: while this object awaits its
// own storage, no other request is let in (Cloudflare's "input gates"), so two
// residents tapping at once can't both open the door.

import { DurableObject } from 'cloudflare:workers';
import { PARTY_HOURS } from './party.js';
import { REBUZZ_GAP_MS, WELCOME_SHOWN_MS, WELCOME_WINDOW_MS, rebuzzLeftMs } from './visit.js';
import { GUEST_MAX, nameKey, nameMatches, validGuestHours } from './guests.js';
import { randomId } from './sign.js';

const VISIT_TTL_MS = 60 * 60 * 1000; // kept for an hour, then purged
const OPENING_STALE_MS = 15 * 1000; // a claim older than this was abandoned

export class House extends DurableObject {
  constructor(ctx, env) {
    super(ctx, env);
    this.waiters = new Map(); // visit id -> Set of callbacks to wake
  }

  // ------------------------------------------------------------- visits ---

  async createVisit(id, visit) {
    await this.ctx.storage.put(`visit:${id}`, visit);
    if (!(await this.ctx.storage.getAlarm())) await this.ctx.storage.setAlarm(Date.now() + VISIT_TTL_MS);
  }

  async getVisit(id, now = Date.now()) {
    const visit = await this.ctx.storage.get(`visit:${id}`);
    return visit && now - visit.createdAt <= VISIT_TTL_MS ? visit : null;
  }

  // Long poll: returns as soon as the visit is let in, or after timeoutMs.
  async waitForApproval(id, timeoutMs) {
    const visit = await this.getVisit(id);
    if (!visit || visit.status === 'approved' || timeoutMs <= 0) return visit;
    await new Promise((resolve) => {
      let set = this.waiters.get(id);
      if (!set) this.waiters.set(id, (set = new Set()));
      const done = () => {
        clearTimeout(timer);
        set.delete(done);
        if (!set.size) this.waiters.delete(id);
        resolve();
      };
      const timer = setTimeout(done, timeoutMs);
      set.add(done);
    });
    return this.getVisit(id);
  }

  // Step 1 of opening the door for a visit: reserve it, so taps that land
  // together buzz the door once. Results:
  //   ok      go ahead and open (first: whether this lets them in at all)
  //   recent  the door was just buzzed for them; don't buzz again
  //   gone    no such visit, or it has expired
  // A visit that was let in a while ago can be opened again -- the resident
  // is choosing to buzz, maybe because the guest missed it.
  async claim(id, now = Date.now()) {
    const visit = await this.getVisit(id, now);
    if (!visit) return { result: 'gone' };
    const inFlight = visit.openingAt && now - visit.openingAt < OPENING_STALE_MS;
    const justBuzzed = visit.lastBuzzAt && now - visit.lastBuzzAt < REBUZZ_GAP_MS;
    if (inFlight || justBuzzed) return { result: 'recent', visit };
    visit.openingAt = now;
    await this.ctx.storage.put(`visit:${id}`, visit);
    return { result: 'ok', visit, first: visit.status !== 'approved' };
  }

  // Step 2, once the door has been told to open. The first time, marks the
  // visit let in and wakes the visitor's page.
  async finishOpen(id, by, now = Date.now()) {
    const visit = await this.ctx.storage.get(`visit:${id}`);
    const first = visit.status !== 'approved';
    delete visit.openingAt;
    visit.lastBuzzAt = now;
    if (first) Object.assign(visit, { status: 'approved', approvedBy: by, approvedAt: now });
    await this.ctx.storage.put(`visit:${id}`, visit);
    if (first) this.wake(id);
    return { visit, first };
  }

  // The open failed: drop the reservation so it can be tried again.
  async releaseClaim(id) {
    const visit = await this.ctx.storage.get(`visit:${id}`);
    if (!visit?.openingAt) return;
    delete visit.openingAt;
    await this.ctx.storage.put(`visit:${id}`, visit);
  }

  // Party mode: nobody was asked, so record who would be told if the
  // automatic open fails and residents have to be asked after all.
  async setNotified(id, names) {
    const visit = await this.ctx.storage.get(`visit:${id}`);
    if (!visit) return;
    visit.notified = names;
    await this.ctx.storage.put(`visit:${id}`, visit);
  }

  // Buzz again: reserve a turn atomically, so taps can't race past the gap
  // or the cap. undoRebuzz hands the turn back if the open then fails.
  async claimRebuzz(id, now = Date.now()) {
    const visit = await this.getVisit(id, now);
    if (!visit) return { result: 'gone' };
    if (visit.status !== 'approved') return { result: 'notyet' };
    if (rebuzzLeftMs(visit, now) <= 0) return { result: 'closed' };
    const inFlight = visit.openingAt && now - visit.openingAt < OPENING_STALE_MS;
    if (inFlight || (visit.lastBuzzAt && now - visit.lastBuzzAt < REBUZZ_GAP_MS)) return { result: 'gap' };
    const prev = { lastBuzzAt: visit.lastBuzzAt ?? null, rebuzzes: visit.rebuzzes || 0 };
    visit.lastBuzzAt = now;
    visit.rebuzzes = prev.rebuzzes + 1;
    await this.ctx.storage.put(`visit:${id}`, visit);
    return { result: 'ok', visit, prev };
  }

  async undoRebuzz(id, prev) {
    const visit = await this.ctx.storage.get(`visit:${id}`);
    if (!visit) return;
    visit.rebuzzes = prev.rebuzzes;
    if (prev.lastBuzzAt) visit.lastBuzzAt = prev.lastBuzzAt;
    else delete visit.lastBuzzAt;
    await this.ctx.storage.put(`visit:${id}`, visit);
  }

  // Visits let in recently that haven't been welcomed on the wall, earliest
  // first, as [key, visit].
  async unwelcomed(now) {
    return [...(await this.ctx.storage.list({ prefix: 'visit:' }))]
      .filter(([, v]) => v.status === 'approved' && !v.welcomedAt && now - v.approvedAt <= WELCOME_WINDOW_MS)
      .sort(([, a], [, b]) => a.approvedAt - b.approvedAt);
  }

  async newArrivals(now = Date.now()) {
    return (await this.unwelcomed(now)).map(([, v]) => v.name);
  }

  // Marks the new arrivals welcomed and returns who the wall should show. If
  // the door has stayed open since the last welcome and that one is still up,
  // the new people join it: "ALEX", then "ALEX & JAX".
  async welcome(stillOpen, now = Date.now()) {
    const visits = await this.unwelcomed(now);
    const fresh = visits.map(([, v]) => v.name);
    if (!fresh.length) return { fresh, shown: [] };
    for (const [key, v] of visits) await this.ctx.storage.put(key, { ...v, welcomedAt: now });

    const last = await this.ctx.storage.get('welcome');
    const joined = stillOpen && last && now - last.at < WELCOME_SHOWN_MS;
    const shown = joined ? [...last.names, ...fresh] : fresh;
    await this.ctx.storage.put('welcome', { at: now, names: shown });
    return { fresh, shown };
  }

  wake(id) {
    for (const done of [...(this.waiters.get(id) || [])]) done();
  }

  // Hourly cleanup of old visits.
  async alarm() {
    const now = Date.now();
    const visits = await this.ctx.storage.list({ prefix: 'visit:' });
    const stale = [...visits].filter(([, v]) => now - v.createdAt > VISIT_TTL_MS).map(([k]) => k);
    if (stale.length) await this.ctx.storage.delete(stale);
    if (visits.size > stale.length) await this.ctx.storage.setAlarm(now + VISIT_TTL_MS);
  }

  // --------------------------------------------------------- party mode ---

  // The current party, or null when party mode is off or has run out.
  async getParty(now = Date.now()) {
    const party = await this.ctx.storage.get('party');
    return party && party.until > now ? party : null;
  }

  async startParty(by, hours, now = Date.now()) {
    if (!PARTY_HOURS.includes(hours)) throw new Error(`unsupported party length: ${hours}`);
    const party = { by, since: now, until: now + hours * 3600 * 1000 };
    await this.ctx.storage.put('party', party);
    return party;
  }

  async endParty() {
    await this.ctx.storage.delete('party');
  }

  // --------------------------------------------------------- guest list ---

  // Everyone still on the list, oldest first.
  async getGuests(now = Date.now()) {
    const list = (await this.ctx.storage.get('guests')) || [];
    return list.filter((g) => g.until > now);
  }

  // Adds names for `hours` from now. A name already on the list gets the new
  // time instead of a second entry. Returns the entries added or renewed.
  async addGuests(names, by, hours, now = Date.now()) {
    if (!validGuestHours(hours)) throw new Error(`unsupported guest list length: ${hours}`);
    const list = await this.getGuests(now);
    const until = now + hours * 3600 * 1000;
    const added = [];
    for (const name of names) {
      const key = nameKey(name);
      if (!key) continue;
      let entry = list.find((g) => nameKey(g.name) === key);
      if (entry) Object.assign(entry, { name, by, until });
      else if (list.length < GUEST_MAX) list.push((entry = { id: randomId().slice(0, 12), name, by, addedAt: now, until }));
      else break;
      added.push(entry);
    }
    await this.ctx.storage.put('guests', list);
    return added;
  }

  // Removes by id, or every entry a name matches either way round ("Alex"
  // removes "Alex Smith" too). Returns what was removed.
  async removeGuests({ id, name }, now = Date.now()) {
    const list = await this.getGuests(now);
    const gone = list.filter((g) => (id ? g.id === id : name ? nameMatches(g.name, name) || nameMatches(name, g.name) : false));
    await this.ctx.storage.put('guests', list.filter((g) => !gone.includes(g)));
    return gone;
  }

  async clearGuests() {
    await this.ctx.storage.delete('guests');
  }

  // The entry a visitor's typed name matches, or null.
  async matchGuest(typed, now = Date.now()) {
    return (await this.getGuests(now)).find((g) => nameMatches(g.name, typed)) || null;
  }

  // Shown on the control page: when they last got in.
  async guestArrived(id, now = Date.now()) {
    const list = await this.getGuests(now);
    const entry = list.find((g) => g.id === id);
    if (!entry) return;
    entry.arrivedAt = now;
    await this.ctx.storage.put('guests', list);
  }
}
