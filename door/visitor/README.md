# Visitor check-in

The page the NFC tag (and a QR code beside it) opens. A visitor types their
name, residents who are home get a push notification, one taps it, and the
lobby door buzzes.

```
visitor's phone ──scan tag──▶ /v/<slug>  "Who's here?"  ──name──▶ Worker
                                                                   │ reads who's home (Adafruit IO, published by the ESP32)
                                                                   ▼
resident's phone ◀──── ntfy push: "Sam is at the front door" ─────┘
       │ tap
       ▼
  /a/<signed link>  "Let Sam in?"  ──[Buzz them in]──▶ Worker ──▶ Adafruit IO ──▶ ESP32 ──▶ relay
```

Everything runs on free tiers: Cloudflare Workers + a Durable Object, ntfy.sh, Adafruit IO.

## Party mode

For parties, any resident can have the door let guests in automatically.

- **Guests see exactly the normal flow:** "Let them know", then "Hang tight",
  then, after a random 1–5 second pause, the door buzzes and their page says
  "Walk up the stairs and come in". Nothing on the page mentions party mode, so it feels like
  the host buzzed them in.
- **Each resident has a control page** at `/r/<their key>`. Bookmark it or add
  it to the home screen. It turns party mode on for **2, 4 or 8 hours** or off,
  manages the guest list (below),
  and shows the guest link to put in an invite.
- **It always switches itself off** at the end time, so a forgotten party
  mode can't leave the building door open to anyone with the link for days.
- **Everyone else gets a notification** when someone turns it on or off,
  including the end time.
- **Arrivals send a quiet, low-priority notification** ("Sam & Alex buzzed
  in (party mode)"), so there's a record of who came in.
- If the door can't be reached, the site falls back to the normal flow and
  asks a resident.

While it's on, anyone with the guest link can open the lobby door. That's the
point, but it's also why it has an end time.

## Guest list

For when you're expecting particular people, without opening the door to
everyone.

- **Add names for a set time** from your control page (2, 4, 8 or 24 hours)
  or from Home Assistant (any 1–24 hours). Several at once: "Alex, Sam Lee".
- **A visitor who checks in under a listed name is let in automatically**,
  with the same 1–5 second pause and the same pages as party mode. Anyone
  else gets the normal flow, so a name that doesn't match just means a
  notification as usual.
- **Matching forgives caps, accents, spacing, punctuation and small typos**:
  names of 3 letters or fewer must be exact, 4–6 letters allow one mistake
  ("Alex" ~ "Alx", "Aelx"), 7 or more allow two. Every listed word has to be
  there: list "Alex" and "Alex Smith" or "Alex and Sam" gets in, but list
  "Alex Smith" and a plain "Alex" doesn't. The rules and examples are in
  `src/guests.js`.
- **Whoever added the name is told when they arrive** ("aelx checked in and
  was let in (matched "Alex"), from your guest list"). If nobody in
  particular added it, everyone home is told.
- Names stay on the list until their time runs out, so someone who steps
  out can get back in. The control page shows when each one last arrived, and
  any resident can remove a name.
- Party mode, when it's on, takes over: everyone is let in.

A name on the list is only as private as the name itself: someone who knows
that Alex is expected, and is at the tag, could check in as Alex. That's why
entries run out, why the host hears about every arrival, and why the rate
limits on names apply.

### From Home Assistant

`homeassistant/packages/door.yaml` adds a **Party mode** switch and a 2/4/8
hour picker, plus a **guest list**: a sensor that says who's on it, a names
box and hour picker, and scripts to add, remove and clear names. The scripts
take names and hours directly too, so the assistant can be asked to "let Alex
in tonight". Behind them is a small API on this site, `/api/party` and
`/api/guests`, that only answers requests carrying the `HA_API_TOKEN` secret.
To anyone else it's a 404 like every other unknown path. Home Assistant, the
residents' own control pages and the notifications all control and report the
same state.

```sh
# what the scripts send (Authorization: Bearer <HA_API_TOKEN>)
POST /api/guests  {"action":"add","names":"Alex, Sam","hours":4,"by":"Kevin"}
POST /api/guests  {"action":"remove","name":"alex"}
POST /api/guests  {"action":"clear"}
GET  /api/guests  -> {"count":2,"names":"Alex, Sam","guests":[...]}
```

## Welcome on the split-flap wall

When the apartment door opens, Home Assistant (`homeassistant/packages/welcome.yaml`)
asks this site who was let in during the last 10 minutes and hasn't been
welcomed yet, and shows them on the wall for 2 minutes.

- **Each check-in is welcomed once**, the first time the door opens after they
  are let in. Someone who steps out and checks in again is welcomed again.
- **While the door stays open**, Home Assistant keeps asking. Someone new joins
  the welcome that is up: `WELCOME ALEX`, then `WELCOME ALEX & JAX`.
- **After the door closes**, or once a welcome has left the wall, only new
  people are shown.

`POST /api/arrivals` marks them welcomed and returns what to show
(`{"still_open": true}` while the door stays open); `GET` only looks. Both need
the `HA_API_TOKEN`. The `text` it returns is already laid out for the wall's 3
lines of 15; `src/wall.js` has the rules for long names and groups.

## Security model

- **Outside party mode and the guest list, the visitor side can only send a
  notification.**
  Every resident tap that reaches the door shows "Buzzing now". Taps that
  land together buzz once, and a tap after the first buzz is over buzzes
  again, for a guest who missed it.
  Opening the door takes a resident's tap on a signed link that expires after 5 minutes.
  Opening a link only shows a confirm page; nothing opens until the resident
  presses the button. Link previews and prefetchers load links on their own,
  so loading a link must never be enough.
- **The page never reveals who lives here or whether anyone is home.** It
  shows the same "we've let them know" message whatever happens.
- **The visitor page is at a secret path** (`/v/<TAG_SLUG>`). The bare site
  and any guessed path return 404, so internet scanners find nothing.
  Anyone who has scanned the tag knows the path. That's fine, because all it
  can do is send you a notification.
- **Each scan gets a page that lasts 5 minutes.** The tag's URL redirects to
  a fresh page address with a signed, expiring token, and submitting a name
  needs that token. Once it runs out, or a visit is over (nobody answered,
  or the 2-minute buzz-again window closed), the page says to scan the tag
  again, and so does refreshing it. A tab left open can't send anything
  later, even in party mode. The tag's own URL never changes, so someone who
  saves it can still get a fresh page; only a tag that changes its URL on
  every tap (NTAG 424 DNA) would close that.
- **Instant "Walk up the stairs and come in":** state lives in one Durable Object (`src/house.js`),
  not KV, whose reads lag by up to a minute. The visitor's page holds a
  request open and is answered the moment a resident taps, typically within
  a few tens of milliseconds. The same object makes approvals atomic, so two
  residents tapping at once buzz the door once.
- **Spam brakes:** 5 submissions a minute per IP, 3 a minute for the same
  name (from any IP), and 10 a minute overall,
  plus a hidden form field that bots fill in and people never see.
- **The door is opened with its own `Visitor` token** in the ESP32's
  `REMOTE_USERS`. Delete that line and reflash to cut this site off
  completely without touching anyone's own shortcut.
- **Trust in ntfy.sh:** approval links pass through ntfy.sh, and each
  resident's topic name is the only thing protecting their notifications.
  Topic names are long random strings, and a link works only once and only
  for 5 minutes. Moving notifications to Home Assistant's app later removes
  this third party.

## Setup

All commands run from this folder (`door/visitor/`).

### 1. Cloudflare

Create a free account at <https://dash.cloudflare.com/sign-up>, then:

```sh
npm install
npx wrangler login
```

The Durable Object that holds the site's state is created by the first
deploy; there's nothing to set up for it.

### 2. Generate the random values

```sh
node -e "const r=n=>require('crypto').randomBytes(n).toString('base64url'); console.log('SIGNING_KEY =', r(32)); console.log('TAG_SLUG    =', r(9)); for (const p of ['kevin','derek','jace','jaehyun']) console.log('topic', p.padEnd(8), '= door-'+p+'-'+r(16))"
```

### 3. Each resident: install ntfy

1. Install **ntfy** ([iOS](https://apps.apple.com/app/id1625396347),
   [Android](https://play.google.com/store/apps/details?id=io.heckel.ntfy)).
2. Tap **+**, enter your topic from step 2, and leave the server as `ntfy.sh`.
3. Allow notifications.

Treat your topic like a password: anyone who has it can read your door
notifications.

### 4. Secrets

```sh
npx wrangler secret put AIO_USERNAME    # Adafruit IO username (secrets.h)
npx wrangler secret put AIO_KEY         # Adafruit IO key (secrets.h)
npx wrangler secret put VISITOR_TOKEN   # the "Visitor" token in REMOTE_USERS (secrets.h)
npx wrangler secret put SIGNING_KEY     # from step 2
npx wrangler secret put TAG_SLUG        # from step 2
npx wrangler secret put RESIDENTS       # JSON, see below
npx wrangler secret put HA_API_TOKEN    # optional: lets Home Assistant control party mode
```

`RESIDENTS` is one line of JSON. Each `name` must match the name in
`KNOWN_DEVICES` in `secrets.h` exactly, because that's how the site knows
whose phone is home. `key` is the random part of that person's party-mode
control page, `/r/<key>`. A resident without a `key` simply can't change
party mode.

```json
[{"name":"Kevin","ntfy_topic":"door-kevin-...","key":"..."},{"name":"Derek","ntfy_topic":"door-derek-...","key":"..."}]
```

### 5. Deploy

```sh
npm run deploy
```

It prints the site's address, e.g. `https://door.daa4crib.workers.dev`.
The tag URL is that address plus `/v/<TAG_SLUG>`.

If the deploy rejects the `[[ratelimits]]` blocks on the free plan, delete
both blocks from `wrangler.toml` and deploy again. The site runs without
them, losing only the spam brake; the hidden form field still works.

### 6. Flash the ESP32

The firmware in `../firmware/DoorOpener` needs two things that are new since
Mobile ID. Flash it over OTA to get both:

- the `Visitor` line in `REMOTE_USERS` (already in your `secrets.h`)
- publishing who's home to the `door-presence` feed

After flashing, `http://<esp32-ip>/status` should show `[remote] connected`.
The `door-presence` feed should appear in Adafruit IO within a minute.

### 7. Test before writing the tag

1. Open the tag URL on your phone and submit a name.
2. Your phone gets a notification within a few seconds.
3. Tap it, then tap **Buzz them in**. The door buzzes, and the visitor page
   switches to "Walk up the stairs and come in".

Then set up the tag: see [../NFC.md](../NFC.md).

## Day to day

| Task | How |
|---|---|
| Add or remove a resident | Update `RESIDENTS` (and `KNOWN_DEVICES` in the firmware) |
| Revoke someone's control page | Give them a new `key` in `RESIDENTS` |
| Cut the site off from the door | Delete the `Visitor` line in `secrets.h`, reflash |
| Logs | `npx wrangler tail`, or the Cloudflare dashboard → Workers → door → Logs |
| Run the tests | `npm test` (no Cloudflare account needed) |
| Run locally | Copy `.dev.vars.example` to `.dev.vars`, then `npm run dev` |

## Known limits

- **Presence comes from the ESP32's WiFi check.** A sleeping iPhone can look
  "away" for a while, so someone at home may occasionally miss a
  notification. If presence is stale, or says nobody's home, everyone is
  notified instead.
- **One open per tap:** if two residents tap at once, the ESP32's 3-second
  rate limit turns the second open into a no-op.
