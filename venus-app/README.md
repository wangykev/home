# Venus · Core and Voice

Core serves the [web panel](#web-panel) and a liveness check. Voice opens the
microphone only for an explicit foreground capture. The meters and session
test keep audio in RAM. Only the [V2 training collector](voice/training/v2/)
saves takes you accept. The [M5 test](#m5--voice-to-core) sends active
turns to development Core over the [Voice WebSocket](docs/voice-v1.md).

For permanent setup, follow the [Core-only Pi installation and manual update guide](docs/core-install.md).

## Mac

Start in `venus-app/` with Go 1.22+, Python 3.11+ and uv. The first Voice
test run may fetch locked test dependencies. Subsequent runs can use
`uv run --offline --locked python -m pytest` with the populated cache.

```sh
(cd voice && uv run --locked python -m pytest && uv run --locked python main.py)
(cd core && go test ./... && go vet ./...)
mkdir -p build
(cd core && CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -trimpath -o ../build/venus-core .)
file build/venus-core
(cd core && go run .)
```

Open [the status page](http://127.0.0.1:18100/) or run in another terminal

```sh
curl -fsS http://127.0.0.1:18100/health
```

Expect `{"status":"ok","version":"dev"}`. This checks Core only. Stop the foreground server with Ctrl+C.

Unset or empty `VENUS_LISTEN_ADDR` uses `127.0.0.1:18100`. Keep it on loopback. To change the port and version

```sh
(cd core && VENUS_LISTEN_ADDR=127.0.0.1:18101 go run -ldflags '-X main.version=m1' .)
```

## Virtual home

Talk to the real Venus without any hardware. This computer's microphone and
speaker work through the browser. The split-flap board, four living room
lights and the door sensor are pretend, on the page's **Room** tab.

```sh
bash voice/get-whisper.sh
bash voice/get-voice.sh
bash voice/get-turn.sh
cd core
go run . --virtual
```

Open <http://127.0.0.1:18100/> in Chrome or Edge and press **Space** or the
**Hey Venus** button, which stand for the wake word. When the ring turns blue, talk within 5
seconds. You can stop to think in the middle, or add something within about 3 seconds of your
last word. Press Space again for the next request.
Venus doesn't listen while it talks. Press Esc to skip an answer.

To run it on the Pi, with the ReSpeaker instead of the browser's microphone and speaker, follow
[the virtual home on the Pi](docs/hardware-tests.md#the-virtual-home-on-the-pi). There each request
starts the same way, or with the real “Hey Venus”. This hasn't been tried on a Pi yet.

- [Which words use the board](#split-flap-board) is the same as at home.
- Lights that can change color take white, red, orange, yellow, green, blue,
  purple, pink and turquoise by voice, the ones Home Assistant's sentences know.
  Other colors become the nearest of these. The page can pick any color.
- Clicking a light or the door is like using the switch or moving the door.
  Venus can say whether the door is open, but a sensor can't open it.
- “Unlock the front door”, “let Alex in tonight” and “let everyone in for 4 hours” control
  a pretend [front door](#front-door). Type a name on the page to see who gets in.
- “Play Yellow by Coldplay”, “pause”, “next song”, “turn it up” and “what song is
  this?” control the music. It stops only when someone asks for that, so other
  questions leave it on, and it gets quieter while you or Venus talk. Without
  Spotify the player is pretend, and plays a made-up tune under any name.
- For real music, run `bash voice/get-spotify.sh`, which downloads
  [Soloist](https://developer.spotify.com/documentation/soloist), Spotify's own
  player. It needs Premium. Save its [API key](https://developer.spotify.com/dashboard/soloist)
  in `~/.venus/soloist.key`. To look songs up, create an app in the
  [dashboard](https://developer.spotify.com/dashboard) for the Web API and save its
  client ID and secret in `spotify.id` and `spotify.secret` beside it. Any redirect
  address works, such as `http://127.0.0.1:18100/unused`, because nobody signs in
  there. Restart Core, then pick “Venus” in the Spotify app's list of devices once.
  `VENUS_COUNTRY` is `US` unless set. Each Soloist build works for 90 days.
  Song titles are part of the conversation, which goes to Gemini. Spotify's
  policy doesn't allow voice control without its permission.
- “That's the wrong song”, “not that one” or “no, the one by Adele” corrects a song.
  Venus takes into account what you asked for and what it already tried, then
  plays another or asks which of up to three you meant. Answer with “the second
  one” or “the Adele one”.
- “Turn on the TV”, “open Netflix”, “play cat videos on YouTube”, “pause the TV” and
  “turn the TV down” control a pretend TV with the limits of a real one. “Pause” and
  “turn it down” are for whichever of the TV and the music makes sound, and if both
  do, for the one used last. [Connect the real TV](#tv) when it's there.
- “Remind me at 9:30 to call mom”, “remind me in 20 minutes” and “wake me up at 7” set
  [reminders and alarms](#reminders-and-plans). “Show the weather at 10” and “turn off
  the lights at 11” wait for their time.
- With a Gemini key, Gemini's live transcription hears the words while you talk,
  which works far better in noise. [It's also faster](docs/latency.md#the-virtual-home-gemini-listens)
  than Whisper. [The Pi](#update-voice-from-a-release) listens the same way.
  `VENUS_EARS=deepgram` uses Deepgram's Flux, with
  `deepgram.key` in `~/.venus`. From when somebody starts talking until Venus has answered,
  the sound goes to that service. Google's free tier may use it to improve its products.
  Venus decides itself when you have finished, as below, and uses
  [Silero](voice/turn/README.md) to hear you over a fan, music or a TV. If the service
  fails, Whisper takes over. `VENUS_EARS=whisper` uses Whisper alone, so no sound is sent.
- Whisper turns speech into text on this computer, as the backup or without a Gemini key.
  It needs `whisper-cli` on the PATH (`scoop install whisper-cpp` on Windows,
  `brew install whisper-cpp` on a Mac). `VENUS_WHISPER_MODEL` picks another model.
- You can correct yourself: “set a timer for ten, no, fifteen minutes”. A changed number
  is put right at once. Gemini works out the rest.
- Keys come from `gemini.key`, `gemini2.key`, `gemini-search.key`, `elevenlabs.key` and
  `elevenlabs2.key` in `~/.venus`, unless the variables below are set. Setting
  one to nothing turns it off. Without Gemini, only device and simple board commands work.
- [Smart Turn](voice/turn/README.md) hears whether a sentence sounds finished.
  Then 0.45 seconds of silence ends it, otherwise 2 seconds. Words that need
  more after them, such as “set a timer for”, get up to 4 seconds. With live listening,
  “what's a good recipe” and the like wait 1.6 seconds, because a detail often follows. A command that is
  already complete, such as “turn on the kitchen lights”, needs only 0.8 seconds however
  it sounded, and a complete question 1.2 if it might be over. Talking again
  before then carries on the same sentence. It needs Python 3.11 or newer.
  Without it, 0.8 seconds of silence ends most sentences.
- Venus answers as soon as it can, and you can add to your request for 3 seconds after your
  last word, or 6 if you sounded far from finished: “turn on the lights… and turn on the TV”.
  It finishes a short answer and then answers only what you added. With more than about
  3 seconds left, it stops and answers all of it again, but a command is just done meanwhile
  and confirmed afterwards. “Set a timer for 5 minutes… and 30 seconds” becomes one timer.
  After that it doesn't listen until it has finished talking. What is heard over its voice has
  to be about as loud as your request, not its own words, and either a clear command or sound
  added, like “and…”. If in doubt, it is ignored. The Pi does the same after “Hey Venus”.
- Core tells the time and date here itself, so “What time is it?” and “What's the date?” are
  answered at once. Gemini does other places, such as “What time is it in Tokyo?”.
- When an answer needs the web or the news, it says so first, such as “Let me look that up”,
  because that takes a few seconds.
- One sentence can hold several requests, such as “volume down, and remind me to call the
  dentist tomorrow”. Fixed words split the plain ones at once, and Gemini the rest.
  “Turn everything off” is for the lights, the TV and the music, and can have exceptions.
  “Turn the volume down for 5 minutes” puts it back later, unless it was changed again.
- “Turn off the lights when the timer is done” waits for that. It works for timers, the
  door, the end of a song, the music stopping and the TV, and for “tell me when the door opens”.
  It is listed with the reminders, and forgotten after a day.
- To test both, open the page with `/?turns` at the end. It shows each decision and doesn't
  answer. **Play** lets you hear what it heard. **Save results** downloads them with your
  recordings. Keep that file out of Git.
- With an ElevenLabs key, Jessica speaks, which uses credits, and the voice below is
  [her backup](#spoken-answers). `VENUS_SPEECH=local` uses only that one, and
  `VENUS_SPEECH=elevenlabs` only Jessica.
- The other voice is [Pocket TTS](https://github.com/kyutai-labs/pocket-tts),
  a free AI voice that runs on this computer. `VENUS_LOCAL_VOICE` picks another
  of its voices, such as `jane`, `mary`, `anna`, `michael` or `george`, which is
  downloaded the first time.
  With neither, the browser's own voice reads answers. The model and voices are
  by Kyutai, licensed CC BY 4.0. Voices from other sets can have other licenses.
- Guests are welcomed on the board, as at home. Type a name under **Front door** and let
  them in, then press **Open the door** within 10 minutes. It shows `WELCOME ALEX` for 2
  minutes, and anyone who comes in while the door is open joins it. Welcomes are shown once.
- The room resets when Core stops.

## Web panel

Try everything with invented answers and a pretend microphone. No key, Pi or
network is needed, and saved settings go to a temporary copy.

```sh
(cd core && go run . --demo)
```

Open <http://127.0.0.1:18100/>. A question containing "fail" shows the error state,
and a board message containing "offline" shows a board failure.
Set `VENUS_GEMINI_KEY_FILE` too for real Gemini answers with the pretend home,
and `VENUS_SEARCH_KEY_FILE` for live ones.

- **Talk** sends typed questions to Gemini. Every browser shares one
  [conversation](#follow-up-questions).
- **Home** shows the split-flap board, sends it messages and starts its time and
  weather apps. It also switches and dims lights. See [the board](#split-flap-board)
  and [devices](#lights-and-other-devices).
- **Activity** lists what Core did since it started, without questions or answers.
- **Settings** edits `voice.local.yaml`. Voice reads it the next time it starts.
- The ring follows Voice connected to this Core. The M6 foreground trials run
  their own private Core, so they don't appear here.

Activity and sign-ins are kept in RAM and end when Core restarts. The conversation,
recipes and timers are in `now.json` in `VENUS_DATA_DIR`, so an update while someone
is cooking loses nothing. The
“Clear conversation” button empties the conversation and recipes from the file too, but keeps what is
behind a message on the board.

| Variable | Purpose |
| --- | --- |
| `VENUS_GEMINI_KEY_FILE` | File with the Gemini key. Without it, Talk is off |
| `VENUS_GEMINI_BACKUP_KEY_FILE` | Optional file with a second Gemini key, used when Google refuses the first. Limits are per Google project, so it needs its own |
| `VENUS_SEARCH_KEY_FILE` | File with a second, paid Gemini key for [live answers](#live-answers). Without it, only prices and standings are live |
| `VENUS_PLACE` | Optional town, such as `Springfield, Ohio`, for local questions |
| `VENUS_HOME_URL` | Home Assistant's address, such as `http://127.0.0.1:8123` |
| `VENUS_HOME_TOKEN_FILE` | File with a Home Assistant access key. Without both, the board and devices are off |
| `VENUS_VOICE_TOKEN` | 64 lowercase hex characters, the same for Voice. Without it, Voice can't connect |
| `VENUS_ELEVENLABS_KEY_FILE` | File with the ElevenLabs key for [spoken answers](#spoken-answers). Without it, answers are text only. `VENUS_ELEVENLABS_BACKUP_KEY_FILE`, `VENUS_ELEVENLABS_VOICE` and `VENUS_ELEVENLABS_SPEED` work here too |
| `VENUS_VOICE_CONFIG_DIR` | Folder with `voice.example.yaml`. Core needs write access. Without it, Settings is off |
| `VENUS_DATA_DIR` | Folder where Core keeps the [home bar](#home-bar) and the conversation. Defaults to the one systemd provides |
| `VENUS_WEB_PASSWORD_FILE` | File with the panel password, 8 characters or more |
| `VENUS_WEB_ADDR` | Extra address for other devices, such as `0.0.0.0:8090`. Needs the password |

Without a password the panel opens only on the computer running Core. An
unreadable or short password file locks it. Keep `VENUS_LISTEN_ADDR` on
loopback, because Voice needs it. The panel uses plain HTTP, so use it only on
a network you trust, never through a router port forward.

On the Pi, let systemd hand Core the secret files. Run
`sudo systemctl edit venus-core` and add

```ini
[Service]
LoadCredential=gemini:/etc/venus/gemini.secret
LoadCredential=search:/etc/venus/search.secret
LoadCredential=panel:/etc/venus/panel.secret
LoadCredential=home:/etc/venus/home.secret
Environment=VENUS_GEMINI_KEY_FILE=%d/gemini
Environment=VENUS_SEARCH_KEY_FILE=%d/search
Environment=VENUS_WEB_PASSWORD_FILE=%d/panel
Environment=VENUS_HOME_URL=http://127.0.0.1:8123
Environment=VENUS_HOME_TOKEN_FILE=%d/home
Environment=VENUS_WEB_ADDR=0.0.0.0:8090
```

Create the files as root with mode 0600, then restart Core. Leave out the lines
for anything you don't use, because Core won't start if a listed file is missing.

### Follow-up questions

Everyone shares one conversation. Venus remembers what it said and did, and when,
until three quiet hours have passed, 60 questions at most. Whatever is on the board
counts as something it said for as long as it's up, with the full answer behind it.

| You say | Venus takes it as |
| --- | --- |
| “the trade”, “the Google one” | The thing you named, wherever it came up |
| “the second one up there”, “what's on the board about?” | The board |
| “Why?”, “who did it?”, “what about Tesla?” | The last thing it said, or the board if it's been quiet |
| “the second one” | The second item in the latest list |
| A complete question | A new topic |
| “Change it to 8”, “add milk”, “keep it up longer” | A change to its own message on the board |
| “Never mind”, “new topic” | Drop the last question. Everything else stays |
| “New conversation”, “forget everything” | The end of the conversation. The board and timers stay |

If two meanings fit equally well, it asks. Core makes every change itself, so
Venus can't say it changed something when it didn't. `memory.go` holds all of this.
Questions [asked out loud](#ask-the-running-core) share it too. Only the M6.2 trial keeps its own short history.

To check that Gemini still understands follow-ups, a long cooking session and a party, run
this. It uses only the free key, with saved news, prices and searches, and takes
about ten minutes.

```sh
(cd core && VENUS_FOLLOWUPS=1 VENUS_GEMINI_KEY_FILE=... go test -run 'FollowUps|Cooking|Party' -v .)
```

### Cooking and other long tasks

“Help me make chicken curry” has Gemini write the whole recipe once. Core keeps it
apart from the conversation and counts the steps itself, so other questions, a
roommate or a long simmer can't lose your place. It works for anything with steps.
The page shows the recipe in full.

| You say | Venus |
| --- | --- |
| “What do I need?”, “what's next?”, “go back”, “where was I?” | Says it |
| “Show me the ingredients”, “show me the next step” | Puts it on the board. “Next page” turns a long list |
| “Use yogurt instead”, “make it for six” | Rewrites the recipe and keeps your place |
| “Could I use yogurt?” | Only answers |
| “Set a timer for 20 minutes”, “remind me to check the rice in 15 minutes” | Sets it. The page counts down and rings, and so does the speaker with [Voice](#ask-the-running-core) |
| “How long is left?”, “add 5 minutes”, “cancel the rice timer”, “stop” | Does that |
| “Show me the timer” | Counts down on the board, by the minute |

The board uses normal words. If they don't fit, it uses shorthand, with proportions
for drinks, such as `2 VOD, 1 LIME`. What Venus says has the exact amounts.

Nothing goes on the board unless you ask. Recipes and timers survive a restart if
Core has a data folder. A timer that ends meanwhile rings when Core is back. `guide.go` and `timer.go` hold all of this.

### Reminders and plans

- “Remind me at 9:30 to call mom”, “in 20 minutes remind me to check the rice”, “set an
  alarm for 7 AM”, “remind me every weekday at 8 to stretch”. When one comes up, the
  page chimes and says it, and the board shows it. On the Pi, Voice
  chimes and says it as soon as nobody is talking to Venus, unless more than a minute has passed.
- “Show the weather at 10”, “turn off the lights at 11 PM” or “at 8 tell me the news”
  do that later, by the same rules as if you asked then. A time can only come first
  or last in these. “Tell me the weather at 10” is still a question.
- Without AM or PM, it is the next one to come, or for another day a time when people
  are awake. Venus always says the time back, so “no, AM” or “make it 10” fixes it.
- “What are my reminders?”, “cancel my 9:30 reminder”, “never mind” right after setting
  one, and “snooze for 10 minutes” or “stop” once it rings.
- They repeat daily, on weekdays or weekends, or weekly, but not every few minutes.
- They are kept in `reminders.json` in the data folder, or in `~/.venus` in virtual
  mode. Core has to be running. A one-time reminder that was missed comes up when
  Core starts. A request more than 10 minutes late isn't carried out, and Venus says so.
- Reminders are part of what Gemini gets with each question, so it can answer
  “how long until I have to leave?”.

### Apartment door

Set `VENUS_DOOR` to the door sensor's name in Home Assistant, such as `binary_sensor.apartment_door`,
next to `VENUS_HOME_URL`. Then “is the door open?” and “when the door opens, turn off the lights” work
at home too. Core asks Home Assistant once a second, and can only read the sensor. While it can't be
reached, the door counts as unchanged. This hasn't been tried with the real sensor.

### Music on the Pi

Run `bash voice/get-spotify.sh`, set `VENUS_SPOTIFY_DIR` to its `build/spotify` folder, and name the
three key files in `VENUS_SOLOIST_KEY_FILE`, `VENUS_SPOTIFY_ID_FILE` and `VENUS_SPOTIFY_SECRET_FILE`.
It also needs `VENUS_DATA_DIR`. Without these, music is off.

Voice and the music have to share the ReSpeaker, which also lets it take both out of what it hears.
[The test guide](docs/hardware-tests.md#5-music-and-mommy-mode) has the ALSA setting for that, which
`VENUS_SPOTIFY_OUTPUT` and Voice's `--speaker` both name. This hasn't been tried. The installed
Core can't play music yet, because systemd keeps it away from sound devices.

### Home bar

Venus keeps two lists: alcohol, which stays until it runs out, and mixers, which
are for the night. Mixers empty after 6 in the morning, so a party past midnight
keeps them. Both survive a restart. The Home tab shows and edits them too.

| You say | Venus |
| --- | --- |
| “I have vodka, gin and triple sec”, “tonight I have lime juice and cola” | Adds them |
| “We ran out of vodka”, “I finished the gin but bought rum” | Changes the lists |
| “I want to make tropical cocktails for eight, what do I need?” | Picks drinks and lists only what you don't have |
| “I got everything on the list” | Moves the list into your bar |
| “What can I make?”, “how do I make a daiquiri?” | Uses what you have. A recipe works like [cooking](#cooking-and-other-long-tasks) |
| “Show me the shopping list”, “show me my alcohol”, “show me the mixers” | Puts it on the board, a page at a time |

Core changes the lists itself and says what really changed. They are in `bar.json`
in `VENUS_DATA_DIR`. On the Pi, systemd provides that folder as
`/var/lib/venus-core`, once `deploy/install.sh` has installed the new
`venus-core.service`. Without a folder they end with Core. The lists go to Google
with each question Gemini answers. `bar.go` holds all of this.

### Live answers

| You ask | Core uses | Takes about |
| --- | --- | --- |
| "What is Rivian at?", "How are the markets?" | The quote feed. No search | 1 s |
| "Why did Rivian move today?" | The price at once, then a search for the reason | 1 s, then 4 s more |
| "NBA standings", "How are the Warriors doing?" | The standings feed: NBA, WNBA, NFL, MLB, NHL. No search | 2 s |
| "Give me a news rundown", "Tech news" | Newsrooms' feeds, worded by the everyday key. No search | 2–7 s |
| "Did the Steelers win?", "News about the storm" | A search | 5 s |
| "I heard… Give me an analysis" | A search, with a longer answer | 7 s |
| "Look up…", "Search for…", "Google…" | A search, always | 5 s |
| Everything else | The everyday Gemini key alone | 1 s |

The everyday key decides which of these a question needs. Questions about one
news story and "who is the
president" style questions always search, and so does anything asking for an
analysis, because Gemini answered some of those from old memory. An answer that
skipped its search is never used. Reasons come from what the sources say and can differ between tries.

Google allows searches only in projects with billing. Use a separate project
for `VENUS_SEARCH_KEY_FILE`, so the everyday key stays free and keeps working
when the search credit runs out. Prepay and leave auto-reload off to limit the
cost. Without a search key, prices and standings still work.

Prices come from Yahoo Finance and standings from ESPN, because search results
disagree about them. Both feeds need no key, but they are unofficial and could
stop working. Core then searches instead, and those figures may be slightly off. Core never runs
commands from text it found on the web.

Each story starts with the newsrooms it came from, such as “From NPR and the BBC”.
A rundown takes the last 30 hours of articles from Google News, BBC, NPR, CBS,
PBS, ABC, CNBC and ESPN, and Gemini picks and words about five stories. Each
must name its article, or it's left out. It also covers world, US, business,
tech and sports news, and ends with the markets when they were open. The feeds
are in `core/news.go`.

To get the early part of a slow answer, send `"stream": true` to `/api/ask`. The
reply is then one JSON object per line: `{"early": "…"}` when there is one, then
the usual reply. The full answer starts with the early text, so speak only the
rest.

### Split-flap board

Core asks Home Assistant, which calls the Companion. The Companion stays the
only program that writes to the flaps.

1. Copy `homeassistant/packages/venus.yaml` to Home Assistant's `packages/`.
2. Add the four `splitflap_*_url` entries from `secrets.example.yaml` to its
   `secrets.yaml`, then restart it.
3. In Home Assistant, add a user for Venus that isn't an administrator. Sign in
   as it and create a long-lived access token under Profile, Security. Put it in
   `/etc/venus/home.secret`.

That key can control more than Venus uses. Core only calls the four
`venus_board_*` commands, the light switches and the sentence matcher below, but
anyone who copies the key isn't limited to them.

**Fixed words decide where a reply goes**, not Gemini. Gemini only writes the text.

| Say | What happens |
| --- | --- |
| Show, display, pull up, bring up, put up … | On the board |
| Put, post, write, stick, throw, pin, send or leave … on the board | On the board |
| … on the board | On the board |
| Show me that, put that on the board | The last answer, on the board |
| Show and tell me …, tell me … and put it on the board | Both |
| What's on the board? | Reads it out |
| Take that down | Ends Venus's message and brings back what it covered |
| Clear the board | Blanks it |
| Anything else | Spoken, or shown in Talk when typed |

"The board" can also be the wall, display, flaps or split-flap. Messages stay
10 minutes unless you add a time, such as "for an hour". The time and the
weather use the Companion's live apps. If the board fails, Venus says so and
doesn't speak the text instead.

The words are lists at the top of [route.go](core/route.go). Add new ones there,
with an example in `TestRoutes`.

Questions [asked out loud](#ask-the-running-core) follow the same rules. When a
reply goes only on the board, Venus stays silent.

### Lights and other devices

Core is the brain and Home Assistant does the device work. Add a light to Home
Assistant once, and it appears in Venus. Nothing is set up here.

1. In Home Assistant, open **Settings → Voice assistants → Expose**.
2. **Remove Party mode.** It opens the lobby door to every guest, and Home
   Assistant exposes switches by default. Until it's removed, Core refuses all
   spoken and typed device commands and the page says why.
3. Expose only what anyone in the room may control, and give devices plain names
   such as "Bedroom light". Put them in rooms so "the bedroom lights" works.

A request that isn't about the board goes to Home Assistant's built-in matcher
first. It is quick and needs no internet. What it doesn't recognize goes to
Gemini, which either answers or rewrites a hint like "it's dark in here" as up
to three plain commands for Home Assistant. So "turn on the bedroom light" works
without Gemini, and "now turn it off" needs it.
Gemini is also told every light's name and state, so those go to Google.

Core never passes on commands about doors, locks, party mode or guests to Home Assistant, even
when Gemini suggests one. It looks at each device after a command, because Home
Assistant reports success for a light with no power. It never repeats a command
by itself. The light switches on the Home tab show every light in Home
Assistant, exposed or not.

### Front door

The front door is the building's, downstairs. For now Venus controls only the virtual
home's pretend one, with the [visitor site](../door/visitor/README.md)'s rules. `entry.go` holds all of this.

| You say | Venus |
| --- | --- |
| “Unlock the front door”, “let them in” | Unlocks it once, for a few seconds |
| “Let everyone in for 4 hours”, “turn on party mode”, “keep party mode on for 2 more hours” | Lets in everyone who checks in. 4 hours unless you say, 8 at most. “Tonight” is until 4 AM, 16 hours at most |
| “Stop letting everyone in”, “is party mode on?” | Ends it, or says until when it is on |
| “Let Alex and Sam in tonight”, “add Alex to the guest list” | Lets in whoever checks in with that name. 4 hours unless you say, 24 at most, and “tonight” is until 4 AM. If they are already waiting, it unlocks the door |
| “Take Alex off the guest list”, “clear the guest list”, “who's on the guest list?” | Does that |
| “Never mind”, right after | Takes back party mode or a change to the guest list |

- **Anyone Venus can hear can do this.** Nothing checks whose voice it is.
- Only these fixed words open the door. Gemini and text from the web never can.
- Party mode and guests can be set for later, such as “at 8 PM let everyone in for 3 hours”.
  Unlocking only happens right away.

### TV

Core controls a Google TV through Home Assistant. This follows Home Assistant's
documentation and passes tests with a stand-in, but hasn't met a real TV yet.

1. On a TCL, turn on **Settings > System > Power and energy > Screenless service**.
   Without it, the TV can't be reached while it's off, so Venus can't turn it on.
2. In Home Assistant, add the **Android TV Remote** integration while the TV is on
   the same network, and type in the code the TV shows.
3. Set `VENUS_TV` to the TV's media player, such as `media_player.living_room_tv`,
   next to `VENUS_HOME_URL` and `VENUS_HOME_TOKEN_FILE`, then restart Core. If its
   remote has a different name, set `VENUS_TV_REMOTE` too. This also works with
   `--virtual`, where it replaces the pretend TV.

“Play … on YouTube” shows search results on the TV. To play the first result,
save a YouTube Data API key in `~/.venus/youtube.key`, or anywhere with
`VENUS_YOUTUBE_KEY_FILE`. What you search for then goes to Google.

“Show the lyrics on the TV” opens Spotify's own lyrics for the song Venus plays, with
the same account on both. No link leads to them, so `VENUS_TV_LYRICS` lists the
remote's buttons from the screen Spotify opens on, such as
`DPAD_DOWN, WAIT, DPAD_CENTER`. `WAIT` is one second. Other buttons are `DPAD_UP`,
`DPAD_LEFT`, `DPAD_RIGHT`, `BACK`, `MENU` and `HOME`. Without it, Venus opens Spotify
and leaves the rest to the remote. An update to Spotify can change the way there.
“Show it on the TV” does the same while a song plays. Venus can't move the sound to
the TV yet, and says so.

- Venus opens Netflix and other apps, but can't choose a show in them. Netflix
  ignores play and pause.
- The TV doesn't say whether it is playing, so Venus goes by its last command.
- Volume changes in the TV's own steps, so a level can be slightly off.

## M3 · Pi microphone test

Use an isolated copy of `voice/` on the Pi. Leave the Voice service disabled.
From that directory, run the offline checks first, then start a ten-second
capture when the room is ready. Speak briefly after a few quiet seconds.

```sh
export PATH="$HOME/.local/bin:$PATH"
uv run --locked python -m pytest -q
arecord -l
uv run --locked python main.py --capture 10
```

Expect 100 frames per second and a higher peak when speaking. The count
should end at `frames=1000 history=300/300`. A peak of 0 means digital
silence. Repeated peaks near 32768 may indicate clipping. Ctrl+C stops
early. The history is cleared on exit or a capture interruption.

The default device is `hw:CARD=Array,DEV=0`. Use `--channel right` to test
the second channel, or `--device default` for a configured ALSA route.
Each run uses one `arecord` process from `alsa-utils`. Voice retries a lost
stream twice and stops on a stalled read.

`CaptureBuffer.feed()` converts interleaved 16 kHz stereo S16_LE reads into
10 ms mono frames (160 samples, 320 bytes). Consume the iterator before
calling `snapshot()` for up to three seconds in chronological order
(300 frames, 96,000 bytes of PCM). There is no wake detection or networking.

## M4.1 · WebRTC speech meter

The foreground meter uses the same capture stream as M3. On the Mac,
substitute your SSH alias, mount path and volume label. This copies only
the test files to a fresh development folder. No Git operations are needed.

```sh
bash voice/stage-test.sh my-pi /mnt/data TestStore
ssh -o ClearAllForwardings=yes my-pi
```

On the Pi, use the printed `cd` command. Run the tests and preview first.
Only the final command opens the microphone.

```sh
export PATH="$HOME/.local/bin:$PATH"
export UV_LINK_MODE=copy
uv run --locked python -m pytest -q
uv run --locked python meter.py --check-config
uv run --locked python meter.py --seconds 20
```

Move around quietly first. Then speak twice with two seconds of quiet
between phrases. A clean 20-second run reports 2,000 frames and zero gaps.

- The bar shows RMS level in dBFS. `VAD` counts 10 ms frames WebRTC flags
  as speech. `pass` counts frames that also cleared the level threshold.
- `SPEECH` starts when 180 ms out of the last 230 ms qualify. The default
  floor is −40 dBFS at WebRTC mode 3. The floor drops by 6 dB during speech
  to keep softer syllables.
- Short gaps show `PAUSE`. After 700 ms without qualifying speech, `END`
  marks a completed stretch. Speech still active at timeout has no end event.

Copy [voice.example.yaml](voice/voice.example.yaml) to `voice.local.yaml`
beside `meter.py` to customize the ALSA input, VAD or ring colors. Keep
`#RRGGBB` values quoted. Use `--config PATH` for another file. Try
`--start-ms 250` to reject longer movement sounds or `--min-dbfs -46` for
quieter speech. These flags last one run. The terminal previews the palette.
`meter.py` leaves the physical ring, wake phrase and follow-up inactive.

The meter and its locked dependencies are development tools. Production
releases keep their existing offline install and Voice remains disabled.

## M4.2a · Train “Hey Venus”

Upload just [hey_venus.ipynb](voice/training/hey_venus.ipynb) to
[Google Colab](https://colab.research.google.com/). Choose a GPU if available.
Leave **FULL** unchecked and run all cells. Listen to the three previews.
After **SMOKE PASS**, check **FULL** and run steps 5–7 in order.

Save `hey_venus.zip` before the session ends. From `venus-app/` on the Mac,
extract it into a fresh ignored directory for later Pi testing.

```sh
mkdir -p voice/models
candidate=$(mktemp -d voice/models/hey_venus.XXXXXXXX)
unzip -n ~/Downloads/hey_venus.zip -d "$candidate" && cat "$candidate/report.json"
```

Each test count shows triggers and total clips. Look for many target hits
and few triggers on confusers or other sounds. Room accuracy is still unknown.
The notebook trains a candidate only. Keep the ZIP and extracted files private.

## M4.2b · Hey Venus confidence meter

The foreground meter uses the same 10 ms mono stream as the speech meter.
It checks every frame independently of the speech settings. No commands,
LEDs, recordings or network traffic result from a wake.

On the Mac, keep the selected `hey_venus.json` and `hey_venus.tflite` together
in `voice/models/`. If choosing a new candidate, copy those two files from
the extraction directory above and update `wake.sha256` and `wake.threshold`
in `voice.example.yaml` from its report. The model path is relative to the YAML.
The `--wake` and `--handsfree` trials include this pair in a fresh Pi directory.

```sh
bash voice/stage-test.sh my-pi /mnt/data TestStore --wake
ssh -o ClearAllForwardings=yes my-pi
```

Run the printed `cd` command on the Pi, then check the model with the mic off.

```sh
export PATH="$HOME/.local/bin:$PATH" UV_LINK_MODE=copy
uv run --locked python -m pytest -q
uv run --locked python wake.py --check-config
```

When ready, open the mic for a bounded run. Ctrl+C stops early.

```sh
uv run --locked python wake.py --seconds 30
```

Say “Hey Venus” three times alone, then twice followed immediately by a
request. Leave at least three seconds between attempts. Try a separate
run with movement, “Venus” and “Hey Vanessa”. Aim for five wakes in the
first run and zero in the second, with 3,000 frames and no gaps each.

The meter shows the smoothed score, threshold and one-second peak (`1s`).
A crossing above 0.95 prints `WAKE`. A new trigger needs another crossing
after the two-second cooldown. Tune `wake.cooldown_ms` in YAML. For a
one-run comparison with the original cutoff, append `--threshold 0.98`.
The captured audio stays in RAM. The installed Voice service is unchanged.

For missed wakes in a noisy room, run `uv run --locked python wake.py --compare`.
This opens one stereo stream for 35 seconds. Leave the first five seconds for
room noise. Say each prompted phrase once when it appears. Each channel has
its own detector. Each row reports the highest wake score, average RMS level,
full-scale sample count and wakes for that five-second window. Repeat from
the same position in a quieter room. The comparison leaves the selected
channel and cutoff unchanged. The example YAML selects the right channel
for wake detection, speech metering and conversation capture. The standalone
`main.py` capture test still needs `--channel right` to match.

## M4.3 · Foreground conversation test

Use the M4.2b transfer above with `--wake` to get a fresh Pi test folder.
From that folder, run the tests and check the settings. Only the last
command opens the microphone. Ctrl+C stops early.

```sh
export PATH="$HOME/.local/bin:$PATH" UV_LINK_MODE=copy
uv run --locked python -m pytest -q
uv run --locked python session.py --check-config
uv run --locked python session.py --seconds 40 --follow-up-seconds 8
```

1. Say “Hey Venus, turn the lights on” without pausing. Look for
   `LISTENING → CAPTURING`. After 700 ms of quiet, the test reports
   the audio duration and drops the captured bytes.
2. Wait through `THINKING` (0.5 s) and `SPEAKING` (1 s). Both are silent
   simulations. No calls go to Core, the speaker, LEDs or devices.
3. At `FOLLOW_UP`, say “Turn them off” without the wake phrase. Each
   completed reply opens another eight-second window. Once it expires,
   ordinary speech should leave Venus in `IDLE`.
4. Say “Hey Venus” alone. Expect `LISTENING`, then `IDLE` after five
   seconds without speech. A clean 40-second run has 4,000 frames and zero gaps.

For a quick limit test, run `uv run --locked python session.py --seconds 15 --max-speech-seconds 3`.
Wake Venus and talk continuously for four seconds. Expect `IDLE` with
`capture limit` and no reply. A new wake and short request should return
directly to idle after the mock reply.

Tune `conversation` in `voice.local.yaml` beside the example. The 20-second
cap includes the speech onset window, up to 300 ms of extra history and
trailing silence. Pre-roll can include the tail of “Hey Venus”. Only audio
after detection votes for speech. A capture gap drops the turn and requires
a fresh wake. `follow_up_seconds` is zero, so every request needs “Hey Venus”.
An existing `voice.local.yaml` keeps its own value. The trials that ask for
follow-ups turn them on for one run with `--follow-up-seconds 8`.

## M4.3a · Collect real wake phrase examples

Follow the [V2 collection guide](voice/training/v2/README.md) to stage the
collector with `--training`. You can save and stop after any take, move the Pi
and resume a partially completed category. The tool never uploads recordings.

## M4.4 · ReSpeaker ring

Use the M4.2b `--wake` transfer for a fresh Pi folder. It includes V1 and
leaves the V2 recordings alone. In that folder, check the ring with the mic off.

```sh
export PATH="$HOME/.local/bin:$PATH" UV_LINK_MODE=copy
uv run --locked python -m pytest -q
uv run --locked python ring.py --probe
uv run --locked python ring.py --demo
```

The probe only reads. The demo shows each `ring.colors` entry for two seconds.
Compare the LEDs with the terminal. It checks the settings reported by the
array, including restoration of the original effect and color. Red and amber
are previews only. The demo doesn't mute the microphone or simulate a fault.

Exit the collector before opening the mic. Run one ring test at a time.

```sh
uv run --locked python session.py --seconds 40 --ring --follow-up-seconds 8
```

Say “Hey Venus”, pause briefly, then ask a question. Expect blue on wake,
deeper blue during speech, then purple and green breathing effects for the
silent mock reply. Light blue means you have eight seconds to speak again.
Try one follow-up, then let the window expire. The ring should go dark at
idle. Test normal exit or Ctrl+C and look for `Previous LED settings restored`.
Without `--ring`, the session stays terminal-only.

Thinking and speaking share one smooth brightness cycle. Voice blends the
colors over 150 ms and sends up to 50 RGB updates per second while fading.
To slow the cycle down, copy `voice.example.yaml` to `voice.local.yaml` in
the test folder and raise `ring.breath_ms`. Raise
`ring.breath_min_percent` for a gentler dip, or use 100
for steady brightness. Run `ring.py --demo` again to preview the change.

The [ReSpeaker USB commands](https://github.com/respeaker/reSpeaker_XVF3800_USB_4MIC_ARRAY/blob/master/python_control/xvf_host.py)
used here are limited to `LED_EFFECT` and `LED_COLOR` on one `2886:001a` array.
If the probe fails, check `lsusb -d 2886:001a` and the permissions on the
USB path printed by the tool. Keep Python unprivileged. A startup failure
stops before capture. During capture a failed LED update leaves the terminal
running. Unplugging the array can prevent restoration.

## M5 · Voice to Core

### First check · mic off

From `venus-app/` on the Mac, choose either command. The first runs both
ends locally. The second runs Voice on the Pi over an SSH reverse tunnel.

```sh
python3 voice/check-link.py
python3 voice/check-link.py --pi my-pi /mnt/data TestStore
```

Each run starts a temporary Mac Core on a free loopback port. The Pi
option needs port 18100 free on the Pi and leaves a fresh test directory
under `venus-dev/` with the client, locked project files and virtual
environment. The one-time token travels over SSH stdin. No models, YAML
or recordings are copied. Core and the tunnel stop when the check ends.

Look for `turns=0 received=0 bytes`. The first disconnect is intentional.
Voice sends an out-of-order control message, checks that Core rejected it,
then reconnects for a 1,920-byte synthetic turn and a cancellation. Expect
two `PASS` lines. This checks transport only. Try the mic separately below.

### Live wake and follow-up

Use two Mac terminals starting in `venus-app/`. The installed Pi Core on
port 8100 and the Voice service stay untouched. Substitute your SSH alias,
mount and volume label below.

**Terminal A** stages the isolated Voice files and opens the reverse tunnel.
Leave this SSH session open. Use the exact `cd` line printed by the helper.

```sh
bash voice/stage-test.sh my-pi /mnt/data TestStore --wake
ssh -o ExitOnForwardFailure=yes -o ControlPath=none -R 127.0.0.1:18100:127.0.0.1:18100 my-pi
```

In that Pi directory, run the following. Stop at the hidden token prompt.

```bash
export PATH="$HOME/.local/bin:$PATH" UV_LINK_MODE=copy
uv run --locked python -m pytest -q
read -rsp 'Development token: ' VENUS_VOICE_TOKEN && export VENUS_VOICE_TOKEN && echo
```

**Terminal B** runs a development Core on the Mac. This puts a fresh
temporary token on the clipboard. Paste it directly into Terminal A's
hidden prompt and press Enter. Keep it out of chat, config files and shell
history. Copying the next command replaces the clipboard contents.

```sh
cd core
export VENUS_VOICE_TOKEN="$(openssl rand -hex 32)"
printf %s "$VENUS_VOICE_TOKEN" | pbcopy
VENUS_LISTEN_ADDR=127.0.0.1:18100 go run .
```

**Terminal A** checks the tunnel, handshakes, sends 60 ms of generated
silence and cancels a second turn. Neither command opens the microphone.

```sh
curl -fsS http://127.0.0.1:18100/health
uv run --locked python core_link.py --check
```

Expect version `dev` and `PASS | synthetic 1920 bytes | cancellation acknowledged | mic off`.
Close the collector before the live tests. Each command below opens the
mic for its stated duration. Omit `--ring` if USB permissions have reset.

```sh
uv run --locked python session.py --core --seconds 10
uv run --locked python session.py --core --ring --seconds 40 --follow-up-seconds 8
```

1. Stay quiet for the first run. Check Terminal B for `turns=0 received=0 bytes`.
2. Say “Hey Venus, turn the lights on” during the second run. Expect
   `Voice streaming` before you finish speaking, matching byte counts on
   both ends, a silent mock reply and an eight-second follow-up window.
   Ask a follow-up. No devices are controlled.
3. Wait for idle. Say only “Hey Venus” and wait five seconds for a
   cancellation. For a mid-stream cancellation, press Ctrl+C during speech.
4. To test recovery, run another 40-second session. While speaking, stop
   **only Terminal B's development Core** with Ctrl+C. Restart it in that
   same shell with `VENUS_LISTEN_ADDR=127.0.0.1:18100 go run .`. Keep the
   token unchanged. After `Core ready`, wait a moment and wake Venus again.
   The interrupted request must never replay.

Exit SSH to close the tunnel. Stop development Core and run
`unset VENUS_VOICE_TOKEN` in Terminal B. Without the token Core leaves
`/ws/voice` disabled. Without `--core`, Voice remains local.

## M6.2 · Gemini conversations on the Pi

Use this foreground trial for eligible developer testing. Check Google's
[Gemini API terms](https://ai.google.dev/gemini-api/terms) before testing.
Free-tier prompts and replies may be reviewed. Use non-sensitive examples
and tell everyone within earshot when the trial is running. Whisper and the
wake detector run on the Pi. In Gemini mode, Core sends the completed
transcript, instructions and up to four recent question/answer pairs to
`gemini-3.1-flash-lite` over HTTPS, or to `gemini-3.5-flash-lite` when that is
slow or refuses. The terminal displays transcripts and
replies. Audio stays on the Pi. Terminal scrollback can retain text.

### Stage from the Mac

From `venus-app/`, reuse the M6.1d parent with its original build and model.
Substitute the SSH alias, mount, label and directory printed for your Pi.

```sh
bash voice/benchmark/run.sh my-pi /mnt/data TestStore speech-bench.XXXXXXXX --gemini
ssh -o ClearAllForwardings=yes my-pi
```

The helper cross-compiles Core for Linux ARM64, stages an explicit list of
files and the selected Hey Venus pair in a fresh private `gemini.*` folder,
links Whisper and installs locked dependencies. The mic-off check uses
synthetic speech and two scripted answers. A pass verifies the wake, local
transcripts, loopback connection, conversation history and window expiry.
The synthetic chat waits four real seconds before the first wake to exercise
the idle connection.

### Try live replies

Open [AI Studio API Keys](https://aistudio.google.com/apikey). Create a key
in your chosen free-tier project. Check the project's Flash-Lite limits in
[AI Studio](https://aistudio.google.com/rate-limit). Keep the key private.
In an interactive Pi shell, run the printed `cd` command, then run

```sh
bash voice/chat.sh --text
```

Paste the key at the hidden prompt and press Enter. Ask “What is the capital
of France?” and then “What river runs through it?” Use `/reset` to clear
context or `/quit` to exit. The typed prompt skips terminal escape sequences
such as the up arrow. A failed request leaves the prompt open with the
previous successful exchanges. Each launch prompts for the key and passes it
to Core through a private pipe. Keep it out of commands, files and Git.

When ready to open the mic, run

```sh
bash voice/chat.sh --seconds 60 --follow-up-seconds 8
```

Say “Hey Venus” and a question. Wait for the answer and `FOLLOW_UP` before
asking another question. Each reply opens eight seconds. After
`IDLE`, a fresh wake starts a new conversation. Add `--follow-up-seconds 15`
to allow more reading time, or use zero for a single turn. Ctrl+C stops the
trial early. Follow-up speech can include other people within mic range.

#### Spoken answers

Put an ElevenLabs API key with only Text to Speech access in
`~/.venus/elevenlabs.key` on the Pi, readable only by you (`chmod 600`). Check
the speaker first, then run `chat.sh --seconds 60` as above.

A second key in `~/.venus/elevenlabs2.key` is optional. When ElevenLabs refuses
the key in use, for spent credits or otherwise, Core says the same answer with
the other one and stays on it until that one is refused too. Each run starts
with the first key.

```sh
.venv/bin/python -B voice/playback.py --test
```

Answers then play in Jessica's voice, and their text goes to ElevenLabs. The
speaker should be plugged into the ReSpeaker. For another output, add
`--speaker NAME` to both commands (`aplay -L` lists names). Use
`--speaker none` for text only. Set `VENUS_ELEVENLABS_VOICE` to another voice
ID to change voices. Core plays it 11% faster than ElevenLabs makes it, at the same
pitch. `VENUS_ELEVENLABS_SPEED` changes that, from `1` (its own speed) to `1.5`. Without
a key, credit or a working speaker, answers still appear as text. The mic is ignored while Venus speaks, so you can't interrupt.

With `--venus`, Jessica speaks and Eve takes over when she can't. Eve is a free voice
that runs on the Pi. Run `bash voice/get-voice.sh` in the Pi folder once, which downloads about 450 MB, and
start Core with `VENUS_LOCAL_SPEECH_DIR="$PWD/build/speech"`. She gets the first phrase by
itself, so she starts sooner, and makes the rest while she talks (`core/pieces.go`). Core
also uses a slightly shortened copy of her voice, which wastes less time on silence
(`core/quickvoice.go`). She plays 8% faster than she's made, which `VENUS_LOCAL_SPEED`
changes, from `1` to `1.5`.

Core connects to ElevenLabs as soon as you stop talking and both voices make every answer.
If Jessica fails or isn't heard within 0.3 seconds, Eve says all of it, or whichever of them
is ready first. Jessica is still asked for every answer, so she returns when the Wi-Fi or
credits do. When ElevenLabs itself says three times in a row that her voice is gone, Core
stops asking and only Eve speaks until Core restarts. Core's log says when Eve answered
(`core/backup.go`).
`VENUS_SPEECH=local` uses only Eve, so answers stay on the Pi, and `VENUS_SPEECH=elevenlabs`
uses only Jessica.

ElevenLabs' docs say its default voices, including Jessica, expire on December 31, 2026.
She still worked on January 1, 2027. When she stops, Eve takes over by herself.
Free accounts can't use the Infinity voices that replace them through the API.

#### Mommy mode

A second voice, for fun. It changes how Venus sounds, not what it can do.

- **"Mommy mode on"** uses it for everything until **"mommy mode off"** or a restart.
  **"Turn on mommy mode for 10 minutes"** ends by itself.
- **"Hey Venus, mommy, what's the weather?"** uses it for one answer. So does ending with "in mommy voice".
- **"When Derek comes home, welcome him and call him a good boy in mommy voice"** waits until
  Derek is let in at the lobby door, by NFC tag, phone button or his phone arriving. The next time
  the apartment door opens within 10 minutes is then taken to be him, and Gemini words the greeting.
  Somebody leaving in between would be taken for him. Opening the lobby from the Home app gives no
  name, so it doesn't count. This works for Kevin, Derek, Jace and Jaehyun. For anybody else, the
  next time the door opens counts.

In the virtual home, **Let in downstairs** by the door pretends to be the lobby. To use the real
one, set `VENUS_DOOR_URL` to the ESP32's address, such as `http://10.0.0.50`. Core only reads its log
page, and only while something waits for a resident. This hasn't been tried with the real ESP32. It also needs a
[sensor on the apartment door](#apartment-door). The web page and the Pi's speaker both say the greeting.

It needs a free [Fish Audio](https://fish.audio) key in `~/.venus/fish.key` for the virtual home, or
in the file `VENUS_FISH_KEY_FILE` names on the Pi. The text of these answers goes to Fish. Eve says an answer if
Fish fails or isn't heard within 0.9 seconds. Without Eve, the usual voice does, if Fish fails.

Venus uses Fish's older free model, `s2.1-pro-free`, which starts in about 0.3 seconds. The newer
free one took 35 to 52. Fish calls the older one deprecated, gives no end date, and doesn't
say where its "fair use" ends. The voice was uploaded by a user, so it could be removed.
`core/mommy.go` has the voice and its style.

#### Ask the running Core

`chat.sh` can only talk. With `--venus`, Voice sends what it heard to a running
Core instead, which treats it like a typed question. The board, lights, timers,
recipes, live answers, [reminders](#reminders-and-plans) and the shared conversation all work, and
the page shows the question. This has not been tried on the Pi yet.

In the same Pi folder, start Core in one terminal with the
[panel's variables](#web-panel) you want. Save the Gemini key in
`~/.venus/gemini.key` first, readable only by you (`chmod 600`).

```sh
export VENUS_VOICE_TOKEN="$(openssl rand -hex 32)"
(umask 077 && printf %s "$VENUS_VOICE_TOKEN" > ~/.venus/voice.token)
VENUS_GEMINI_KEY_FILE=~/.venus/gemini.key VENUS_ELEVENLABS_KEY_FILE=~/.venus/elevenlabs.key \
  VENUS_LISTEN_ADDR=127.0.0.1:18100 ./venus-core
```

Then run Voice in another.

```sh
VENUS_VOICE_TOKEN="$(cat ~/.venus/voice.token)" .venv/bin/python -B voice/session.py --venus --seconds 60
```

Say “Hey Venus, set a timer for ten minutes”, then ask “How long is left?” on the
page. Use pretend lights and a pretend board by adding `--demo` to `./venus-core`.

A finished timer chimes on the speaker every four seconds for up to two minutes.
Say “Hey Venus, stop”, or press Stop on the page. The chime pauses while you talk
to Venus. Hear it with `.venv/bin/python -B voice/playback.py --chime`. It needs no
ElevenLabs key, and `--speaker none` turns it off.

#### Keep Voice listening

`--always` replaces `--seconds 60` and listens until you stop it. **The microphone
stays open the whole time.** Audio stays in memory on the Pi, and only what you say
after “Hey Venus” is transcribed. Voice reconnects when Core restarts, and the ring
turns orange while it can't reach Core. An answer that takes too long only loses
that question. Outside a terminal, Voice doesn't log what was said.

Every question needs “Hey Venus”, so talking to someone else after an answer is
ignored. Venus still remembers the conversation. If the Pi has a `voice.local.yaml`,
set `follow_up_seconds: 0` there too.

```sh
VENUS_VOICE_TOKEN="$(cat ~/.venus/voice.token)" .venv/bin/python -B voice/session.py --venus --always --ring
```

Once that works, start it with the Pi. Run this in the same folder, without `sudo`.
The folder must stay where it is.

```sh
(umask 077 && printf 'VENUS_VOICE_TOKEN=%s\n' "$(cat ~/.venus/voice.token)" > ~/.venus/voice.env)
mkdir -p ~/.config/systemd/user
cat > ~/.config/systemd/user/venus-listen.service <<EOF
[Unit]
Description=Venus Voice, always listening
StartLimitIntervalSec=0

[Service]
WorkingDirectory=$PWD
EnvironmentFile=%h/.venus/voice.env
Environment=PYTHONUNBUFFERED=1
ExecStart=$PWD/.venv/bin/python -B voice/session.py --venus --always --ring
Restart=always
RestartSec=5

[Install]
WantedBy=default.target
EOF
systemctl --user daemon-reload
systemctl --user enable --now venus-listen
loginctl enable-linger
```

This starts Voice only. Core must be running with the same token. See what Voice
is doing with `journalctl --user -u venus-listen -f`. Stop it, and keep it
off, with `systemctl --user disable --now venus-listen`.

#### Update Voice from a release

Each release has a second download with Voice. This needs an
[installed Core](docs/core-install.md) from a release that has one, with
`VENUS_VOICE_TOKEN` in `/etc/venus/venus.env`, and `~/.venus/voice.env` from above.
If Core isn't on port 18100, add its address there too, such as
`VENUS_CORE_WS=ws://127.0.0.1:8100/ws/voice`.

The first time, run this from `venus-app/deploy` on the Pi. Give it the folder where
Voice already works. It copies the Whisper build, the wake model and your settings from it.

```sh
python3 voice_update.py --from /path/to/that/folder
```

Then set up Smart Turn, which later updates keep:

```sh
bash ~/venus-voice/current/voice/get-turn.sh
systemctl --user restart venus-listen
```

It hears whether you've finished, with the same rules as the [virtual home](#virtual-home).
0.4 seconds of quiet ends a request that sounds finished, and one that needs more words
gets up to 3. Without Smart Turn, or if it's slow, 0.7 seconds always ends it.

With a Gemini key, Voice sends the sound of each request to Core while you speak, and
Core passes it to Gemini's live transcription, as in the virtual home. It starts after
"Hey Venus" or when somebody talks in the follow-up window. It goes on for 3 seconds after
the last word, or 6 if the request sounded far from finished, in case you
[add something](#virtual-home), and a little longer while somebody does.
**Google's free tier may use that sound to improve its products.** To keep it on the Pi,
set `VENUS_EARS=whisper` for Core. Whisper also takes over when Gemini can't listen. It
reads each pause early, and starts over if you go on.
[How long each step takes](docs/latency.md) is measured.

After that, update Core, then run

```sh
python3 ~/venus-voice/current/voice/update.py
```

It downloads the Voice that matches Core, checks where it came from, tests the
settings without the mic, and restarts Voice. If the new one doesn't stay up, the
old one comes back. Old versions stay in `~/venus-voice/releases` until you delete
them. This has not been tried on a Pi yet.

Tools and device execution are outside the `chat.sh` trial. Each turn uses one Gemini request. For a rate limit, check the
project dashboard and wait for quota. If Gemini returns HTTP 503, try again
later. For a timeout or network error, check connectivity from the Pi.
For an access error, verify the key
and model in the same project. For a mic-only comparison, use the local
Whisper trial below.

## M6.1g · Hands-free Whisper on the Pi

From `venus-app/` on the Mac, use the M6.1d benchmark directory and
the wake model from M4.2b. Substitute your SSH alias, mount, label and folder.

```sh
bash voice/benchmark/run.sh my-pi /mnt/data TestStore speech-bench.XXXXXXXX --handsfree
ssh -o ClearAllForwardings=yes my-pi
```

The helper creates a private `handsfree.*` directory and checks a synthetic
wake, command, follow-up and expiry with the mic and ring off. On the Pi,
use the printed `cd` command, then run

```sh
.venv/bin/python -B voice/session.py --whisper --seconds 60 --follow-up-seconds 8
```

1. Say “Hey Venus” and a short request. Pause for the transcript.
2. When `FOLLOW_UP` appears, speak again without the wake phrase. Each
   transcript starts a fresh eight-second window. Speech during `THINKING`
   is ignored.
3. Wait for `IDLE`. Ordinary speech should now be ignored until “Hey Venus”.

Use `--follow-up-seconds 12` to extend the window, or leave it out to disable it.
Add `--silence-ms 500` for a fixed pause without Smart Turn, or `--ring` for LED feedback.
The mic stays open for the timed run. Ctrl+C stops it early. Only completed
turns go to local Whisper. Audio stays in RAM and transcripts appear in
the terminal. There are no spoken replies, Core calls or device commands.

## Faster end of turn · Pi test

Compares today's silence timer with a faster detector, and Google live
transcription with Whisper, using your voice and the ReSpeaker. Follow the
[hardware tests](docs/hardware-tests.md#6-pauses-and-transcription). Live Voice doesn't use either yet.

## M6.1f · Pi speech detection and Whisper

From `venus-app/` on the Mac, use the parent benchmark directory from
M6.1d. Replace the example alias, mount, label and directory name.

```sh
bash voice/benchmark/run.sh my-pi /mnt/data TestStore speech-bench.XXXXXXXX --auto
```

This creates a private `auto.*` directory alongside the tuning trial.
It links the existing Whisper build, installs WebRTC VAD and PyYAML with
uv, then checks synthetic commands with the mic off. The reported latency
measures recognition after capture. The silence interval adds to that time.

SSH into the Pi and run the printed `cd` command. Then run

```sh
.venv/bin/python -B voice/auto.py --mic
```

Press Enter and speak. The meter shows speech and brief pauses. With the
example YAML, 700 ms of quiet ends the turn and closes the mic before
Whisper runs. Silence for 5 seconds or reaching the 20-second capture
limit discards the turn. Enter starts another turn. Use `q` to quit or
Ctrl+C to cancel. No wake word or Core connection is needed.

Add `--silence-ms 500` for quicker replies or `--silence-ms 900` for more
time between words. Use `--min-dbfs` to adjust the speech floor. Overrides
last one run. The default is the right channel and Whisper base.en with
the medium audio window and four threads. Audio stays in RAM. Transcripts
appear in your terminal scrollback.

## M6.1e · Tune Whisper on the Pi

On the Mac, append the directory name printed by [M6.1d](#m61d--whisper-on-the-pi).
Replace the example SSH alias, mount, label and directory.

```sh
bash voice/benchmark/run.sh my-pi /mnt/data TestStore speech-bench.XXXXXXXX
```

The Pi creates a private `tune.*` subdirectory, verifies the existing model
and links a small helper against the existing build. No downloads, mic,
playback or services. Keep the parent directory for its model and libraries.

Whisper loads once. The first decode is timed separately. Each phrase runs
with fresh text context, first at its original length and again with silence
to mimic a four-second mic turn. Four threads run the full beam search reference,
full greedy decoding, then greedy decoding with 512 and 256 audio context
steps. The best mode repeats with three, two and one threads. Lowest word
error rate wins, then lowest median. CPU shows average cores during inference.
Peak memory is the worker's high-water mark across the run.

For a real voice test, SSH in and change to the **printed tune directory**.
Use the suggested command, for example

```sh
python3 -B -m voice.benchmark.tune --mic --mode medium --threads 4
```

Press Enter for one four-second right-channel recording. Speak after
“Speak now”. The mic closes before decoding. Repeat or enter `q` to quit.
Ctrl+C cancels. Audio stays in RAM. Text appears in terminal scrollback.
Compare the same phrase with `--mode reference` if words
are missed. Use `--seconds 1` through `--seconds 10` to change the duration.
Short and medium use the full window when the recording plus one second
of padding would exceed their window. No wake word, automatic endpoint,
Core connection or saved settings in this trial.

## M6.1d · Whisper on the Pi

From `venus-app/` on the Mac, substitute your SSH alias, mount and label.

```sh
bash voice/benchmark/run.sh my-pi /mnt/data TestStore
```

The Mac uses Swift and FFmpeg to generate six synthetic phrases in memory.
Only the Pi runs Whisper. The microphone and speakers stay off. Run without
arguments for a separate Mac-only test with the [local setup](#m61a--one-shot-whisper-on-the-mac).

Each Pi run creates a fresh `venus-dev/speech-bench.*` directory. Allow
several minutes for the verified base.en model download (about 148 MB)
and [whisper.cpp 1.9.6](https://github.com/ggml-org/whisper.cpp/releases/tag/v1.9.6)
build. The Pi needs internet, Python 3, curl, make, a C++ toolchain and
CMake or uv. No sudo or service changes.

**Exact** counts matching phrases. **WER** is word edits divided by reference
words. Scoring ignores case, punctuation and equivalent number spellings.
**Final** includes starting Whisper and loading the model for each phrase.
It excludes capture, silence detection and network time. CPU counts time
across cores per second of audio. Peak RSS measures process memory.
Wake accuracy and room noise need separate hardware tests.

## M6.1c · Speak until you pause

Use the [local Whisper setup](#m61a--one-shot-whisper-on-the-mac)
below. From `venus-app/` on the Mac, run

```sh
python3 voice/check-link.py --auto
```

Press **Enter** once per turn. Speak when the meter appears. Voice
keeps the beginning of your phrase, waits through short pauses and closes
the mic before Whisper transcribes. The transcript stays in terminal
scrollback. Press **q** and Enter to quit or **Ctrl+C** to cancel.

With the example settings, Voice waits up to 5 seconds for speech and
ends the turn after 700 ms of quiet. A silent attempt sends no audio.
Continuous speech that hits the 20-second limit is discarded. The meter
shows the detected level and pause progress.

To allow longer pauses or pick up quieter speech, try these independently.
They affect only the current run.

```sh
python3 voice/check-link.py --auto --silence-ms 1000
python3 voice/check-link.py --auto --min-dbfs -45
```

Defaults come from `speech` and `conversation` in `voice/voice.local.yaml`
when present, otherwise `voice/voice.example.yaml`. The Mac trial ignores
wake, ring and Pi device settings. No cloud calls or audio files.

## M6.1a · One-shot Whisper on the Mac

From `venus-app/`, run the following once on a new Mac. The helper checks
the [Whisper base.en model](https://huggingface.co/ggerganov/whisper.cpp/blob/main/ggml-base.en.bin)
against its published SHA-256 and keeps it in Git-ignored `build/whisper/`.

```sh
brew install whisper.cpp ffmpeg
bash voice/get-whisper.sh
```

When ready to use the Mac's default microphone, run

```sh
python3 voice/check-link.py --transcribe 5
```

Allow Terminal microphone access if prompted. Speak when the meter appears.
Use 1–15 seconds or Ctrl+C to cancel. The mic closes before local
recognition begins. The transcript appears once in the terminal and stays
in its scrollback. No audio or text files are created by the trial.

Each run starts a private Core on the Mac, sends one manual turn over
loopback and exits. A basic silence check can reject a quiet input. No
wake model, YAML tuning, Pi, cloud key, playback or command routing is
involved. The M5 wake and follow-up tests remain count-only.

## Pi foreground smoke test

Use a fresh, isolated development directory on the Pi. Copy only the
Linux ARM64 `build/venus-core` executable and, for Voice, `voice/main.py`,
`voice/pyproject.toml`, `voice/uv.lock` and `voice/tests/test_pcm.py` with
their paths under `voice/`. The page is embedded. Leave the Mac virtual
environment behind.

Run from that directory on the Pi. The Voice entry point only needs Python.
The optional pytest run uses a separate Pi environment.

```sh
python3 voice/main.py
export PATH="$HOME/.local/bin:$PATH"
(cd voice && uv run --locked python -m pytest)
VENUS_LISTEN_ADDR=127.0.0.1:18100 ./venus-core
```

From another Pi shell, check both routes, then stop Core with Ctrl+C in
the first shell.

```sh
curl -fsS http://127.0.0.1:18100/health
curl -fsS http://127.0.0.1:18100/ | grep 'Venus Core'
```

## M2 · Local release rehearsal

Run from `venus-app/` on a Mac or Linux development machine with Python
3.11+, uv and Go. The build uses the current Git commit as the Core version,
so start with clean Core and Voice sources. Each run gets a new directory.

```sh
mkdir -p build
out=$(mktemp -d "$PWD/build/check.XXXXXXXX")
python3 deploy/release.py "$out/venus-arm64"
python3 -m unittest discover -s deploy -v
```

The Linux ARM64 directory includes the embedded Core executable, Voice
entry point, project metadata, lockfile and a SHA-256 manifest. The builder
checks the ELF header and verifies the file list and digests. The manifest
digest comes from the local build. Authenticating remote releases still
requires a trusted source and verified provenance.

The rehearsal uses separate native builds in a temporary directory. It
starts Core on loopback, switches the whole bundle from v1 to v2, tries a
v3 with a mismatched health version, and checks v2 again after rollback.
It also checks that modified files are rejected before launch. The Voice
probe checks its Python environment and compiles the entry point without
executing it. No microphone, service manager or Pi is needed.

To test packaging locally, add `--version venus-v0.1.0` to the builder
command above with a fresh output directory. This writes the archive next
to the runtime directory. It does not create a Git tag or contact GitHub.

## GitHub releases

[Venus checks](../.github/workflows/venus.yml) runs on pull requests and
pushes to `venus-app` or `main` that change Core, Voice, deployment tooling
or the workflow. Only a successful push run on `wangykev/home`'s `main`
can publish. A direct push to that branch also qualifies. Protect `main`
with review requirements before relying on it for distribution. Avoid
requiring a path-filtered check on unrelated changes.

The version is `venus-v0.1.N`, where N is the workflow run number. Gaps
are expected because PRs and branch builds also consume numbers. The tag,
Core health version and manifest version agree. The manifest also names
the full source commit. The workflow requests that GitHub leave the shared
repository's Latest designation alone. Select releases by the Venus prefix.

### First release

1. In **Settings → Actions → General**, check that the repository allows
   `actions/checkout`, `astral-sh/setup-uv`, `actions/upload-artifact`,
   `actions/download-artifact` and `actions/attest`. Keep default workflow
   permissions read-only. The separate release job requests only contents,
   attestations and OIDC token write access. No custom secrets are needed.
2. Push the branch and open a PR into `main`. Confirm that **check** passes
   and **release** is skipped. Review the workflow before merging.
3. After merging, open the **Venus checks** run for the push to `main`.
   It transfers the tested archive by artifact ID, verifies its SHA-256,
   creates and checks a GitHub provenance attestation, then publishes the
   release at that exact commit. It refuses to replace an existing tag.
4. Under **Releases**, look for the matching Venus tag, a Linux ARM64
   `.tar.gz` and `SHA256SUMS`. GitHub's automatic source archives contain
   the whole repository. Use the explicit runtime archive for Venus.
   Publishing leaves Pi services unchanged.

### Verify a download on macOS

Use a current authenticated [GitHub CLI](https://cli.github.com/).
Copy the actual tag from Releases and the full 40-character commit SHA
from the successful main run. Replace both example values below.

```sh
(
  set -eu
  tag=venus-v0.1.12
  commit=REPLACE_WITH_MAIN_COMMIT_SHA
  repo=wangykev/home
  file="$tag-linux-arm64.tar.gz"
  dir=$(mktemp -d)
  cd "$dir"
  gh release download "$tag" --repo "$repo" -p "$file" -p SHA256SUMS
  gh attestation verify "$file" --repo "$repo" --deny-self-hosted-runners \
    --signer-workflow "$repo/.github/workflows/venus.yml" \
    --source-ref refs/heads/main --source-digest "$commit"
  test "$(shasum -a 256 "$file")" = "$(cat SHA256SUMS)"
  tar -xOzf "$file" manifest.json
  echo "Verified download in $dir"
)
```

If verification fails, stop before installing. A checksum alone cannot
establish who built a release. For details, see the
[verification flags](https://cli.github.com/manual/gh_attestation_verify)
and [GitHub attestation requirements](https://docs.github.com/en/actions/how-tos/secure-your-work/use-artifact-attestations/use-artifact-attestations).

## One-shot Pi updater rehearsal

The [updater](deploy/updater.py) is a development tool. It does not register
a timer, restart services, listen on a LAN address or replace itself. Run
the [test helper](deploy/test-pi.sh) from the Mac with the checkout's
`venus-app/` as your working directory. Supply the SSH alias, mount path
and filesystem label for your machine. For example, with placeholder values

```sh
bash deploy/test-pi.sh my-pi /mnt/data TestStore
```

Use an unprivileged account on a Linux ARM64 Pi with Python 3.11+, uv,
curl, tar, findmnt and outbound HTTPS. The helper checks the mounted ext4
volume and requires its existing writable `venus-dev/` directory. It copies
only the updater over SSH. It downloads a checksum-pinned GitHub CLI into
a new private `rehearsal.XXXXXXXX` folder there. No GitHub login is needed.
Use local configuration for paths and SSH aliases.

1. **First apply** selects the highest stable numeric `venus-vX.Y.Z` release.
   It checks SHA-256 and GitHub provenance against the expected repository,
   workflow, main ref and commit before unpacking. Only known ordinary
   files are accepted. The manifest, file hashes and ARM64 header must match.
2. **Activation** prepares a locked, offline Voice environment at the final
   path. It switches the test root's `current` symlink atomically. A temporary
   loopback Core must report the expected version and health. The probe
   terminates that process on exit. Voice does not run a capture loop.
3. **Repeated apply** checks the same version without downloading the
   archive again. A downgrade or different commit for that tag fails.
4. **Rollback drill** stages a second verified copy and intentionally
   expects an incorrect version. It must restore the original symlink and
   pass the original health check. Look for the final `PASS` line.

Keep the printed paths. All test releases and the CLI stay in that lab
for inspection. Each helper invocation creates a separate lab. A failed
first probe removes the new link. An ordinary failed update restores the
previous link and exits with an error. If interrupted by power loss, inspect
the lab or start a fresh one. There is no boot recovery or unattended
activation in this milestone.

For another manual run in the same lab, SSH to the Pi and change into
the printed rehearsal directory first. Substitute the original volume label
and the exact printed updater root below.

```sh
export PATH="$PWD:$HOME/.local/bin:$PATH"
export VENUS_STORAGE_LABEL=TestStore
root=/mnt/data/venus-dev/rehearsal.XXXXXXXX/update.XXXXXXXX
python3 -I updater.py check
python3 -I updater.py apply "$root"
python3 -I updater.py test-rollback "$root"
readlink "$root/current"
cat "$root/current/manifest.json"
```

`check` only verifies a temporary download. The other commands require the
private test root on the expected volume. Never point them at production.
If a signature, mount or integrity check fails, investigate before retrying.
