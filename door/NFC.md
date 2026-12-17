# The NFC tag

One tag by the lobby door does two jobs:

| Who | What happens |
|---|---|
| **Residents** | An iPhone Shortcuts automation fires on the tag and buzzes the door. No app, no button, so it works with gloves on. |
| **Visitors** | The URL on the tag opens the [visitor check-in page](visitor/). They enter their name and residents who are home get a notification. |

These work separately. The Shortcut fires on the tag's built-in serial number
and ignores the URL. Other phones only see the URL.

## 1. Buy tags

- **NTAG215** or **NTAG216** stickers. Any NTAG21x holds the URL.
- If it mounts on or near **metal** (an intercom panel, a steel door frame),
  get **on-metal / anti-metal** tags. Regular tags won't read through metal.
- If it's outside, get a weatherproof (epoxy or PVC) tag, or mount it inside
  the glass.
- Buy a few. You'll want spares for testing.

## 2. Write the tag

Deploy the visitor site first ([visitor/README.md](visitor/README.md)), then:

1. Install **NFC Tools** (free, iOS and Android).
2. **Write → Add a record → URL/URI** → paste the tag URL
   (`https://door-visitor.<you>.workers.dev/v/<TAG_SLUG>`).
3. **Write**, and hold the phone's top edge to the tag.
4. Scan it with a phone that has no Shortcut set up. It should offer to open
   the visitor page.
5. **After everything works, lock the tag:** NFC Tools → Other → Lock tag.
   Locking is permanent. Without it, anyone walking by can rewrite your tag
   to point visitors at a different page.

Put a printed QR code with the same URL next to the tag, for phones with NFC
turned off or visitors who don't know to tap. Label it something like
*"Visitors: tap your phone here or scan the code"*.

## 3. Each resident: the Shortcut

This does the same thing as the remote button, triggered by the tag.

1. **Shortcuts → Automation → + → NFC → Scan**, hold the phone to the tag,
   and name it *Front door*.
2. Choose **Run Immediately** and turn **Notify When Run** off.
3. Add the action **Get Contents of URL**:
   - URL: `https://io.adafruit.com/api/v2/<AIO_USERNAME>/feeds/door/data`
   - Method: **POST**
   - Headers: `X-AIO-Key` = your `AIO_KEY`
   - Request Body: **JSON**, one field `value` (Text) = `<your REMOTE_USERS token>:nfc`

   If you already have a remote-button Shortcut, use **Run Shortcut** on it
   instead.
4. Done. The ESP32's log at `http://<esp32-ip>/status` shows each open as
   `[door] OPEN (remote/<name>)`.

**Using it:** the iPhone has to be **awake and unlocked** for NFC
automations. Raise to wake and Face ID both work with gloves on. Then hold
the top edge of the phone near the tag.

## Things to check on the real tag

- **Does the URL also pop up on residents' phones?** Reports differ on
  whether iOS shows the "open visitor page" banner alongside running the
  Shortcut, for a tag that holds a URL. If it does, just ignore the banner.
  If it's annoying, use two tags side by side: a blank one for residents
  (Shortcuts only needs the serial number) and the URL tag for visitors.
- **Read range through the mount:** test it in its final spot before
  sticking it down for good, especially near metal.

## Why copying the tag doesn't matter

The tag only *triggers* your phone; the secret that opens the door is the
token in your Shortcut, which never leaves your phone. Someone who clones
the tag gets something that makes *their* phone open the visitor page. The
one real risk is someone *rewriting* the tag, which is why you lock it.

Android residents: there's no built-in equivalent of Shortcuts automations.
Use Tasker, or wait for the Home Assistant app, which handles tags natively.
