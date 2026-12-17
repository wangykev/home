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

Everything runs on free tiers: Cloudflare Workers + KV, ntfy.sh, Adafruit IO.

## Security model

- **The visitor side can only send a notification.** Opening the door always
  takes a resident's tap on a signed link that expires after 10 minutes.
  Opening a link only shows a confirm page; nothing opens until the resident
  presses the button. Link previews and prefetchers load links on their own,
  so loading a link must never be enough.
- **The page never reveals who lives here or whether anyone is home.** It
  shows the same "we've let them know" message whatever happens.
- **The visitor page is at a secret path** (`/v/<TAG_SLUG>`). The bare site
  and any guessed path return 404, so internet scanners find nothing.
  Anyone who has scanned the tag knows the path. That's fine, because all it
  can do is send you a notification.
- **Spam brakes:** 3 submissions a minute per IP and 10 a minute overall,
  plus a hidden form field that bots fill in and people never see.
- **The door is opened with its own `Visitor` token** in the ESP32's
  `REMOTE_USERS`. Delete that line and reflash to cut this site off
  completely without touching anyone's own shortcut.
- **Trust in ntfy.sh:** approval links pass through ntfy.sh, and each
  resident's topic name is the only thing protecting their notifications.
  Topic names are long random strings, and a link works only once and only
  for 10 minutes. Moving notifications to Home Assistant's app later removes
  this third party.

## Setup

All commands run from this folder (`door/visitor/`).

### 1. Cloudflare

Create a free account at <https://dash.cloudflare.com/sign-up>, then:

```sh
npm install
npx wrangler login
npx wrangler kv namespace create VISITS
```

Paste the `id` the last command prints into `wrangler.toml`, replacing
`REPLACE_WITH_KV_NAMESPACE_ID`. The id is not a secret.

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
```

`RESIDENTS` is one line of JSON. Each `name` must match the name in
`KNOWN_DEVICES` in `secrets.h` exactly, because that's how the site knows
whose phone is home:

```json
[{"name":"Kevin","ntfy_topic":"door-kevin-..."},{"name":"Derek","ntfy_topic":"door-derek-..."},{"name":"Jace","ntfy_topic":"door-jace-..."},{"name":"Jaehyun","ntfy_topic":"door-jaehyun-..."}]
```

### 5. Deploy

```sh
npm run deploy
```

It prints the site's address, e.g. `https://door-visitor.<you>.workers.dev`.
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
   switches to "Come on in".

Then set up the tag: see [../NFC.md](../NFC.md).

## Day to day

| Task | How |
|---|---|
| Add or remove a resident | Update `RESIDENTS` (and `KNOWN_DEVICES` in the firmware) |
| Cut the site off from the door | Delete the `Visitor` line in `secrets.h`, reflash |
| Logs | `npx wrangler tail`, or the Cloudflare dashboard → Workers → door-visitor → Logs |
| Run the tests | `npm test` (no Cloudflare account needed) |
| Run locally | Copy `.dev.vars.example` to `.dev.vars`, then `npm run dev` |

## Known limits

- **Presence comes from the ESP32's WiFi check.** A sleeping iPhone can look
  "away" for a while, so someone at home may occasionally miss a
  notification. If presence is stale, or says nobody's home, everyone is
  notified instead.
- **One open per tap:** if two residents tap at once, the ESP32's 3-second
  rate limit turns the second open into a no-op.
