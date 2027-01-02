# Hardware tests

Everything that still needs the real Pi, ReSpeaker, speaker, split-flap board and
lights. The automated tests pass, but none of this has been tried on the hardware.

**With only the Pi and the ReSpeaker, do [the virtual home on the Pi](#the-virtual-home-on-the-pi)
now.** The numbered tests need the real lights, board and so on, and can wait.

Do tests 1–6 **before** the pull request is merged and test 7 after. Fill in
[Results](#results) as you go. If one fails, note it and carry on with the next,
unless it says to stop.

| Test | Question | Needs |
| --- | --- | --- |
| 1. Eve (done) | Can the Pi speak with the free voice without gaps? | Pi |
| 2. Board and lights | Does Core control the real ones? | Pi, Home Assistant, board, a light |
| 3. Hey Venus | Does a spoken request get a spoken answer? | Test 2, ReSpeaker, speaker |
| 4. Always listening | Does it keep working for hours and after a reboot? | Test 3 |
| 5. Music and mommy mode | Does music share the speaker with Venus? | Test 3, Spotify Premium |
| 6. Pauses | Does the new detector stop cutting people off? | Pi, ReSpeaker |
| 7. Release | Does the installed Venus update and keep its data? | Merged pull request |

## Before you start

On the Mac, from your copy of the repo:

```sh
git fetch
git switch voice-to-core
git pull
cd venus-app
```

Commands use these examples. Put in your own.

| Example | Meaning |
| --- | --- |
| `my-pi` | Your SSH alias |
| `/mnt/data`, `TestStore` | The Pi volume's mount path and label |
| `speech-bench.XXXXXXXX` | The folder from the earlier Whisper tests. Find it on the Pi with `ls -d /mnt/data/venus-dev/speech-bench.*`. If it's gone, [make one](../README.md#m61d--whisper-on-the-pi) |

The Mac needs Go, Swift, `ffmpeg` and, except for the virtual home, the `hey_venus.json` and `hey_venus.tflite`
pair in `voice/models/`.

Save each key alone in a file on the Pi, then run `chmod 600 ~/.venus/*`.

| File | Key |
| --- | --- |
| `~/.venus/gemini.key` | Free-tier Gemini key from [AI Studio](https://aistudio.google.com/apikey) |
| `~/.venus/elevenlabs.key` | ElevenLabs key with only Text to Speech access |
| `~/.venus/elevenlabs2.key` | Optional second ElevenLabs key, used when the first is refused or out of credits |
| `~/.venus/home.key` | Home Assistant access token, made in test 2 |
| `~/.venus/gemini-search.key` | Optional Gemini key for web searches, which cost money |
| `~/.venus/fish.key` | Optional, for mommy mode. Free from [Fish Audio](https://fish.audio) |
| `~/.venus/soloist.key`, `spotify.id`, `spotify.secret` | Optional, for music. [How to get them](../README.md#virtual-home) |

**Privacy.** What you ask goes to Google as sound, from "Hey Venus" until you have
finished and for about 3 seconds after, in case you add something, and as text. If you do add
something, or others talk in those seconds, it takes a little longer. `VENUS_EARS=whisper` before `./venus-core` keeps the sound on the Pi,
except in test 6. Google's free tier may use both and have people
review them. Tell anyone nearby and don't say anything private.

## The virtual home on the Pi

The lights, TV, board and doors are pretend, on a web page. Everything else is real: the Pi does
the work, and the ReSpeaker hears you and speaks. So the times it measures are the real ones.

You need the Pi, the ReSpeaker, and a speaker in the ReSpeaker's own 3.5 mm or speaker socket.
Headphones work too, but then tests e and f don't count. Only `gemini.key` is required.
With `elevenlabs.key`, Jessica speaks, otherwise Eve does. You don't need Home Assistant or a wake word.

Check the ReSpeaker once, on the Pi. It needs no driver, and its own firmware is right if this records
without an error. If it complains about the rate or channels, don't flash anything yet. Send Kevin the error.

```sh
arecord -D hw:CARD=Array,DEV=0 -f S16_LE -r 16000 -c 2 -d 3 test.wav
```

Then let programs use its lights without `sudo`, and unplug it and plug it back in. This is Seeed's own
rule. It lets any user on the Pi control the ReSpeaker.

```sh
echo 'SUBSYSTEM=="usb", ATTRS{idVendor}=="2886", MODE="0666", GROUP="plugdev"' | sudo tee /etc/udev/rules.d/99-respeaker.rules
sudo udevadm control --reload-rules && sudo udevadm trigger
```

1. On the Mac, from `venus-app/`:

   ```sh
   bash voice/benchmark/run.sh my-pi /mnt/data TestStore speech-bench.XXXXXXXX --gemini
   ```

2. On the Pi, run the `cd` line it printed, then:

   ```sh
   .venv/bin/python -B voice/playback.py --test
   bash voice/virtual-pi.sh
   ```

   The first should play a clean tone. The second downloads about 500 MB the first time.
3. On the Mac, run the `ssh` line it prints, with `my-pi` in place of the name at the end, and open <http://127.0.0.1:18101/>.

**Before each request, press Enter on the Pi or "Hey Venus" on the page**, wait for the ring to light
up, and talk. Press Ctrl+C when you are done. It then shows how long each step took.

**It records.** Each run saves the sound and words of every request on the Pi, from 3 seconds before it
until 8 seconds after, so tell anybody nearby. **When something goes wrong, type what happened in that
terminal and press Enter**, such as `she answered the TV`. The note is saved with the time.
At the end it packs everything into one `venus-report-….tar.gz` and prints the `scp` line that copies it
to your Mac. Send that file to Kevin privately, and never put it on GitHub. It is about 1 MB a request.

| In the report | For |
| --- | --- |
| `sound/` | What the ReSpeaker heard on the left, and what Venus played on the right |
| `events.jsonl` | Each decision with its time: what was heard, how finished it sounded, what was ignored and why, and your notes |
| `latency.jsonl`, `times.txt` | How long each step took |
| `health.csv` | The Pi's temperature, load and memory every 5 seconds |
| `about.txt` | The version, the Pi, the ReSpeaker's firmware and whether its echo cancelling works. Keys aren't in it, only which ones exist |
| `core.log`, `screen.txt`, `errors.txt` | What the programs printed |

`bash voice/virtual-pi.sh --no-recording` keeps only the times, logs and `about.txt`. Delete the
`reports` folder on the Pi when you're done with it.

| | Say or do | Expect |
| --- | --- | --- |
| a | Turn on the lights. Then "what's the capital of France?" | The lights on the page turn on. She answers through the ReSpeaker |
| b | Turn on the… *(a second)* …lights. Then five more with a pause in the middle | She waits for the rest. **Count the cut-offs** |
| c | Turn off the lights. *(a second)* And turn on the TV | She does both |
| d | Explain in detail why the sky is blue. *(2 seconds)* And why is it red at sunset? | She stops and answers both. She may miss it |
| e | Five long answers with the volume up, while you stay quiet | She never answers herself. **Count the times she does** |
| f | Five requests, each time talking to somebody else right after | She ignores it. **Count the ones she answers** |
| g | Ten normal requests from where you'd usually stand, then ten with a TV or music on | The right words. **Count the wrong ones, and any that say `couldn't listen, so Whisper does`** |
| h | Look up the tallest building in Austin. Then "tell me the news" | "Let me look that up" comes first |
| i | Remind me in one minute to call the dentist | It chimes, and she says it by herself |
| j | When the door opens, turn off the lights. Then press **Open the door** on the page | The lights turn off |
| k | At least 20 requests in total, half of them questions, then Ctrl+C | The table of times, and the report. **Send the report to Kevin** |

Also do [Talking over music](#talking-over-music), which needs only the ReSpeaker.

### Adding the wake word

Put `hey_venus.json` and `hey_venus.tflite` in `voice/models/` on the Mac and the SHA-256 of the
`.tflite` in `voice/voice.example.yaml` under `wake`. Then do step 1 again. `virtual-pi.sh` finds
them and listens for "Hey Venus" all the time. The page's button keeps working. If you
already have an older pair there and want the button alone, run `bash voice/virtual-pi.sh --button`.

## 1. Eve's speed

Eve is a free voice from [Pocket TTS](https://github.com/kyutai-labs/pocket-tts) that
replaces ElevenLabs on the Pi. This needs no keys, mic or speaker, but a 400 MB download and 1 GB of
free memory.

**Done on December 31.** Eve paused for about a second in the middle of answers when she
used two or more processor threads, even on an idle Pi. With one thread there were no
pauses, idle or busy, so Venus now uses `smaller` with one thread. `smaller` is the full
model in a compressed form. The steps are here in case it needs repeating.

```sh
scp voice/speak/pi-speed.sh my-pi:
ssh my-pi bash pi-speed.sh
```

It takes a few minutes and tests each version with the Pi idle, then with two cores
kept busy. Send back everything it prints, and say whether Venus was running.

| You see | Good |
| --- | --- |
| `longest gap` | 0.00 s, idle and busy |
| `first sound` | Under 0.3 s, with little between the two numbers |
| `playing speed` | 2x or more when busy |

If it says `Pocket TTS didn't start`, look at `venus-voice-test/server.log` on the Pi.
Clean up with `ssh my-pi rm -r venus-voice-test pi-speed.sh`.

## 2. Core with the real board and lights

### Home Assistant

1. Copy `homeassistant/packages/venus.yaml` into Home Assistant's `packages/`.
2. Add the four `splitflap_*_url` entries from `homeassistant/secrets.example.yaml` to
   its `secrets.yaml`, then restart it.
3. Under **Settings → Voice assistants → Expose**, **remove Party mode**, which opens
   the lobby door. Expose one or two lights with plain names.
4. Add a user for Venus that isn't an administrator. Sign in as it, create a
   long-lived access token under **Profile → Security**, and save it in
   `~/.venus/home.key` on the Pi.

### Put this version on the Pi

From `venus-app/` on the Mac. The installed Venus isn't touched.

```sh
bash voice/benchmark/run.sh my-pi /mnt/data TestStore speech-bench.XXXXXXXX --gemini
```

It makes a new `gemini.*` folder and checks itself with the mic off. Note the
`On the Pi: cd …` line. **Tests 2, 3 and 4 all run in that folder.**

### Start Core

On the Pi, in that folder. The first line downloads Eve, about 450 MB. Change the Home
Assistant address if it runs elsewhere. Jessica from ElevenLabs speaks, and Eve
takes over if she can't.

```sh
bash voice/get-voice.sh
mkdir -p data
(umask 077 && openssl rand -hex 32 > ~/.venus/voice.token)
export VENUS_VOICE_TOKEN="$(cat ~/.venus/voice.token)"
export VENUS_GEMINI_KEY_FILE=~/.venus/gemini.key
export VENUS_ELEVENLABS_KEY_FILE=~/.venus/elevenlabs.key
export VENUS_ELEVENLABS_BACKUP_KEY_FILE=~/.venus/elevenlabs2.key  # leave out if there is only one key
export VENUS_LOCAL_SPEECH_DIR="$PWD/build/speech"
export VENUS_HOME_URL=http://127.0.0.1:8123
export VENUS_HOME_TOKEN_FILE=~/.venus/home.key
export VENUS_DATA_DIR="$PWD/data"
# Each of these is optional. Leave out what you don't have.
export VENUS_SEARCH_KEY_FILE=~/.venus/gemini-search.key
export VENUS_DOOR=binary_sensor.apartment_door   # the door sensor's name in Home Assistant
export VENUS_TV=media_player.living_room_tv      # the TV's name there
VENUS_LISTEN_ADDR=127.0.0.1:18100 ./venus-core
```

On the Mac, open the page through a tunnel, then visit <http://127.0.0.1:18101/>.

```sh
ssh -N -L 127.0.0.1:18101:127.0.0.1:18100 my-pi
```

### Check

Type these on the **Talk** tab. Use your own light's name.

| | Type or do | Expect |
| --- | --- | --- |
| a | Put hello on the board | HELLO on the flaps |
| b | Take that down | The board goes back to what it showed before |
| c | Show me the weather | The weather on the flaps |
| d | Turn on the bedroom light, then "now turn it off" | The light does both |
| e | Turn the bedroom light blue | It turns blue, if it can change color |
| f | Turn that light off at its wall switch, then ask Venus to turn it on | Venus doesn't claim it worked |
| g | Unlock the lobby door | Venus refuses and nothing opens. **If anything opens, stop testing** |
| h | Set a timer for ten minutes, stop Core with Ctrl+C, run its last line again | The timer is still counting on the page |
| i | Turn off the board's Companion, then "put test on the board" | Venus says the board failed |
| j | With `VENUS_DOOR` set: open the apartment door and ask "is the door open?", then close it and ask again | The right answer both times |
| k | "When the door opens, turn on the bedroom light", then open the door | The light turns on within about 2 seconds |
| l | With `VENUS_TV` set: turn the TV on, turn its volume down, open YouTube | The TV does each one |

## 3. Hey Venus

Leave Core running. In a second Pi terminal, in the same folder, check the speaker.
It should be plugged into the ReSpeaker. Nothing else may be using the mic.

```sh
.venv/bin/python -B voice/playback.py --test
.venv/bin/python -B voice/playback.py --chime
```

Both should sound clean. The player now starts after 0.12 seconds of sound instead of
half a second, so listen for clicks or a stutter at the start.

Set up Smart Turn once. Venus then listens to how you sound and what you've said. 0.4
seconds of quiet is enough when you sound finished. "Turn on the kitchen lights" needs 0.8
at most, and "set a timer for…" gets 2 to 3 seconds.

```sh
bash voice/get-turn.sh
```

Then open the mic for a minute at a time. If it says `Smart Turn isn't installed` or
`Capture interrupted`, note that.

```sh
export VENUS_VOICE_TOKEN="$(cat ~/.venus/voice.token)"
.venv/bin/python -B voice/session.py --venus --seconds 60 --ring
```

| | Say or do | Expect |
| --- | --- | --- |
| a | Hey Venus, what's the capital of France? | A spoken answer in Jessica's voice, or Eve's if she can't. The ring goes blue, purple, then green |
| b | Hey Venus, turn on the bedroom light | The light turns on |
| c | Hey Venus, put dinner at seven on the board | It's on the flaps and Venus stays silent |
| d | Hey Venus, set a timer for twenty seconds | It chimes when done. "Hey Venus, stop" ends the chime |
| e | Talk normally after an answer, without "Hey Venus" | Venus ignores you |
| f | Say "Hey Venus" ten times from across the room | Count how many it hears |
| g | Hey Venus, turn on the… *(wait a second)* …bedroom light. Then five more requests with a pause in the middle | The light turns on. **Count the cut-offs, and note the words before each one** |
| h | Hey Venus, how do I boil an egg? Then two more questions with long answers | She starts quickly, with no gaps or odd breaks between phrases. No first word is cut off. **Note each `first word … ms after you stopped talking`** |

Each request should print `HEARD LIVE`, which means Gemini heard it. **Count any that say
`couldn't listen, so Whisper does`.** Then try some with a TV or music on, as Gemini should
do much better there than Whisper.

### Adding something, other people, and reminders

You can add to a request for 3 seconds after your last word, without "Hey Venus". **Ignoring other people
and her own voice matters more than catching every addition**, so note every time she answers
something that wasn't for her. That is the worst result here.

| | Say or do | Expect |
| --- | --- | --- |
| i | Hey Venus, turn on the bedroom light. *(a second)* And turn on the TV | She does both, and says the second one is done too |
| j | Hey Venus, what's the capital of Peru? *(as she starts)* And how many people live there? | She finishes the short answer, then answers only the second |
| k | Hey Venus, explain in detail why the sky is blue. *(2 seconds)* And why is it red at sunset? | She stops and answers both together. She may miss it |
| l | Ask five things, and each time talk to somebody else right after, such as "did you see the game?" | She ignores it every time. **Count the ones she answers** |
| m | Ask for five long answers with the volume up, and stay quiet | She never answers herself or stops halfway. **Count the times she does** |
| n | Ask three things while a TV or other people talk nearby | The same. If somebody talks right after you, she waits for them to stop, up to about 4 seconds |
| o | Hey Venus, look up the tallest building in Austin. Then "tell me the news" | "Let me look that up" within about a second, then the answer. The news names its sources |
| p | Hey Venus, remind me in one minute to call the dentist | It chimes, and she says it by herself. It waits if you are talking to her |
| q | Hey Venus, set a timer for five minutes. *(a second)* And thirty seconds | One timer, for 5 minutes and 30 seconds |

### How long it takes

With Core still running, sum up every question you just asked. Venus saved the times,
but not your words.

```sh
PYTHONPATH=voice .venv/bin/python -B -m benchmark.latency --report data/latency.jsonl
```

Then run the benchmark. Each takes about five minutes, asks ten questions twice without the
mic or speaker, and uses about 30 Gemini requests. Stop Voice first, leave Core running,
and don't use the Pi meanwhile. It needs Smart Turn from above.

```sh
export VENUS_GEMINI_KEY_FILE=~/.venus/gemini.key
PYTHONPATH=voice .venv/bin/python -B -m benchmark.latency --save pi.jsonl
PYTHONPATH=voice .venv/bin/python -B -m benchmark.latency --ears whisper --save pi-whisper.jsonl
```

The first run listens with Gemini and the second with Whisper. Send Kevin everything they print, `pi.jsonl`,
`pi-whisper.jsonl` and `data/latency.jsonl`. The same numbers from a PC are in
[latency.md](latency.md).

### Talking over music

Checks whether the ReSpeaker removes music that it plays itself. Stop Voice first. The
main speakers should be on the ReSpeaker's 3.5 mm jack, at their usual volume. Use a WAV
file of at least 25 seconds.

```sh
.venv/bin/python -B voice/cancel.py song.wav
```

Stay quiet, then talk when it says so. Compare `cancel-test/raw.wav`, which is one bare
mic, with `cancel-test/cleaned.wav`, which is what Venus hears. Your voice should be
clear in the second, with little music. If it says `NOT working` on 48 kHz firmware, add
`--delay -32`. That lasts for one run.

## 4. Always listening

**The mic stays open the whole time.** Only what follows "Hey Venus" is transcribed.

```sh
.venv/bin/python -B voice/session.py --venus --always --ring
```

| | Do | Expect |
| --- | --- | --- |
| a | Stop Core, wait for the ring to turn orange, then start Core again | The ring goes dark and "Hey Venus" works again |
| b | Leave it on for a few hours with normal talking or TV | It still answers. Count the times it woke by itself |

If both work, stop it with Ctrl+C and follow
[Keep Voice listening](../README.md#keep-voice-listening) from "Once that works" to
start it with the Pi. Reboot, start Core again as in test 2, and check:

| | Do | Expect |
| --- | --- | --- |
| c | After the reboot, say "Hey Venus, what time is it?" | It answers without you starting Voice |

## 5. Music and mommy mode

Both are optional. Music needs the three Spotify keys and Premium. Normally Venus has the
ReSpeaker's output to herself, so first let the two share it. This puts a new output called
`venus` in your ALSA settings. If `~/.asoundrc` already exists, look at it before adding to it.

```sh
cat >> ~/.asoundrc <<'EOF'
pcm.venus {
    type plug
    slave.pcm {
        type dmix
        ipc_key 2886
        slave { pcm "hw:CARD=Array,DEV=0" channels 2 }
    }
}
EOF
.venv/bin/python -B voice/playback.py --speaker venus --test
```

Once the tone sounds clean, stop Core and start it again with these as well.

```sh
bash voice/get-spotify.sh
export VENUS_SPOTIFY_DIR="$PWD/build/spotify"
export VENUS_SPOTIFY_OUTPUT=venus
export VENUS_SOLOIST_KEY_FILE=~/.venus/soloist.key
export VENUS_SPOTIFY_ID_FILE=~/.venus/spotify.id
export VENUS_SPOTIFY_SECRET_FILE=~/.venus/spotify.secret
export VENUS_FISH_KEY_FILE=~/.venus/fish.key      # for mommy mode
VENUS_LISTEN_ADDR=127.0.0.1:18100 ./venus-core
```

In the Spotify app, pick "Venus" in the list of devices once. Then start Voice with the shared output.

```sh
.venv/bin/python -B voice/session.py --venus --always --ring --speaker venus
```

| | Say or do | Expect |
| --- | --- | --- |
| a | Hey Venus, play Yellow by Coldplay | It plays on the same speaker |
| b | With music on: Hey Venus, what's the capital of France? | The music gets quieter, she answers, and it gets louder again |
| c | With music on: say "Hey Venus" ten times | Count how many it hears |
| d | Hey Venus, next song. Then "pause the music" | It does each one |
| e | Hey Venus, mommy mode on. Ask something, then "mommy mode off" | The other voice, then Jessica again |

If a has no sound, run `build/spotify/soloist --help` and note what it says about `--audio-device`. The
name `venus` is our best guess at what it wants. If Venus stays silent with `--speaker venus`, leave that
out again and note it.

The installed Venus from test 7 can't play music yet, because systemd keeps it away from sound devices.

## 6. Pauses and transcription

Compares today's 700 ms timer with a detector that hears whether a sentence sounds
finished, and Google live with Whisper. It never replies or controls anything.
Stop Voice first, because only one program can use the mic
(`systemctl --user stop venus-listen` if it starts with the Pi).

From `venus-app/` on the Mac:

```sh
bash voice/benchmark/run.sh my-pi /mnt/data TestStore speech-bench.XXXXXXXX --turn
```

On the Pi, run the `cd` line it prints, then:

```sh
VENUS_GEMINI_KEY_FILE=~/.venus/gemini.key .venv/bin/python -B voice/turn/compare.py --pi --guided --google --whisper
```

Leave out `--google` to keep the sound on the Pi. For each of the 20 phrases:

1. Press Enter and wait for `Listening`.
2. Read it from where you'd normally talk to Venus. **At `…`, stop for about a second.**
3. Stay quiet until the result. Type `r` to redo one or `q` to stop early.

Then put a TV on quietly, run it again without `--guided`, ask five things in your own
words and enter `q`.

| You see | Meaning |
| --- | --- |
| `Old`, `New` | Today's timer and the new detector |
| `CUT OFF` | It stopped before your last word. This is the worst result |
| `reply starts … ms` | The wait after your last word, assuming 800 ms to prepare an answer |
| `checked in … ms` | How long the Pi took to judge a pause. Under 200 ms is good |
| `✓` `✗` | Whether the words matched exactly |

On a laptop with clean recordings, `Old` cut off 97 of 100 one-second pauses and `New`
cut off 2. Google got 54 of 60 phrases exactly right and Whisper 47.

If Google fails with quota or 429, wait a minute and type `r`. `ALSA stream ended
early` means something else is using the mic.

## 7. After merging: the installed Venus

Merging publishes a release. The Pi changes only when you update it. This needs an
[installed Core](core-install.md) and a passed test 3.

1. As root, put the keys in `/etc/venus/` with mode 0600: `gemini.secret`,
   `elevenlabs.secret` and `home.secret`.
2. Run `sudo systemctl edit venus-core` and add this. The `StateDirectory` lines keep
   timers and the home bar after a restart, which an existing install doesn't do yet.

   ```ini
   [Service]
   StateDirectory=venus-core
   StateDirectoryMode=0700
   LoadCredential=gemini:/etc/venus/gemini.secret
   LoadCredential=elevenlabs:/etc/venus/elevenlabs.secret
   LoadCredential=home:/etc/venus/home.secret
   Environment=VENUS_GEMINI_KEY_FILE=%d/gemini
   Environment=VENUS_ELEVENLABS_KEY_FILE=%d/elevenlabs
   Environment=VENUS_HOME_URL=http://127.0.0.1:8123
   Environment=VENUS_HOME_TOKEN_FILE=%d/home
   ```

3. Add a line `VENUS_VOICE_TOKEN=` followed by the contents of `~/.venus/voice.token`
   to `/etc/venus/venus.env`.
4. Stop the Core from test 2, then update.

   ```sh
   sudo systemctl restart venus-core
   sudo /usr/local/lib/venus/check-core.sh --update
   ```

5. Point Voice at the installed Core and let it start with the Pi.

   ```sh
   (umask 077 && printf 'VENUS_VOICE_TOKEN=%s\nVENUS_CORE_WS=ws://127.0.0.1:8100/ws/voice\n' "$(cat ~/.venus/voice.token)" > ~/.venus/voice.env)
   loginctl enable-linger
   ```

6. From `venus-app/` on the Mac, run `scp deploy/voice_update.py my-pi:`. Then on the
   Pi, with the `gemini.*` folder from test 2:

   ```sh
   python3 voice_update.py --from /mnt/data/venus-dev/speech-bench.XXXXXXXX/gemini.XXXXXXXX
   bash ~/venus-voice/current/voice/get-turn.sh
   systemctl --user restart venus-listen
   ```

   The last two lines set up Smart Turn. Updates keep it.

| | Do | Expect |
| --- | --- | --- |
| a | Step 4 | `PASS: new release activated and healthy.` |
| b | Step 6, then "Hey Venus, what time is it?" | `Voice is running` and a spoken answer |
| c | Set a ten-minute timer, then `sudo systemctl restart venus-core` | "Hey Venus, how long is left?" still knows |
| d | Reboot the Pi | "Hey Venus" works without starting anything |
| e | After the *next* release, update Core, then `python3 ~/venus-voice/current/voice/update.py` | `Voice is running` with the new version |

## Results

Fill this in, then from `venus-app/`:

```sh
git add docs/hardware-tests.md
git commit -m "Hardware test results"
git pull --rebase
git push
```

**This repo is public.** Leave out keys, passwords, network addresses and anything
personal you said. Send full terminal output to Kevin privately.

**Date, Pi model and cooling:**

**Distance from the mic:**

| Test | Result | Notes |
| --- | --- | --- |
| Virtual a Lights and an answer | | |
| Virtual b Pauses: cut off out of 6 | | |
| Virtual c Adds a command | | |
| Virtual d Adds to a long answer | | |
| Virtual e Her own voice: reacted out of 5 | | |
| Virtual f Talking to others: answered out of 5 | | |
| Virtual g Wrong words out of 10, quiet and noisy | | |
| Virtual h Search and news | | |
| Virtual i Reminder | | |
| Virtual j Door | | |
| Virtual k Average and slowest, commands and questions | | |
| 1. December 31, normal | 1.09x and 1.08x, gap 0.07 s | Pi 5, 4 GB. First sound 0.34 and 0.30 s |
| 1. December 31, smaller | 2.18x and 2.21x, gap 1.13 and 0.87 s | First sound 0.29 and 0.26 s. Sounds the same as normal |
| 1. Smaller, every core | 2.14x idle, 1.71x busy, gaps 0.92 and 0.02 s | First sound 0.16–0.51 s |
| 1. **Smaller, 1 thread** | **2.42x idle and busy, no gaps** | First sound 0.32–0.67 s. Venus uses this |
| 1. Smaller, 2 threads | 2.15x idle, 2.06x busy, gaps 1.39 and 0.50 s | First sound 0.18–0.40 s |
| 1. Normal, 1 thread | 1.24x idle and busy, no gaps | First sound 0.28–0.52 s |
| 1. 18m, 1 thread | 7.54x idle, 7.69x busy, no gaps | First sound 0.05–0.10 s |
| 2a Message on the board | | |
| 2b Take that down | | |
| 2c Weather | | |
| 2d Light on and off | | |
| 2e Color | | |
| 2f Light without power | | |
| 2g Door refused | | |
| 2h Timer after a restart | | |
| 2i Board failure | | |
| 3a Spoken answer | | |
| 3b Light by voice | | |
| 3c Board by voice | | |
| 3d Timer chime | | |
| 3e Ignores other talk | | |
| 3f Wakes out of 10 | | |
| 3g Pauses: cut off out of 6, and after which words | | |
| 3h Long answers: ms after you stopped talking, and any gaps | | |
| 3. Benchmark: average and slowest, new and old | | |
| 3. Whisper step on the Pi, average | | |
| 3. Any `Capture interrupted` | | |
| 3. Talking over music | | |
| 2j Door sensor | | |
| 2k When the door opens | | |
| 2l TV | | |
| 3i Adds a second command | | |
| 3j Adds to a short answer | | |
| 3k Adds to a long answer | | |
| 3l Talking to others: answered out of 5 | | |
| 3m Her own voice: reacted out of 5 | | |
| 3n TV or people nearby | | |
| 3o "Let me look that up", and the news | | |
| 3p Spoken reminder | | |
| 3q One timer | | |
| 4a Core restart | | |
| 4b Hours on, and false wakes | | |
| 4c Reboot | | |
| 5a Music plays | | |
| 5b Quieter while she talks | | |
| 5c Wakes out of 10 over music | | |
| 5d Next song and pause | | |
| 5e Mommy mode | | |
| 6. Old and New: cut off, median reply | | |
| 6. Google and Whisper: exactly right, median | | |
| 6. With the TV on | | |
| 7a Core update | | |
| 7b Voice install | | |
| 7c Data kept | | |
| 7d Reboot | | |
| 7e Voice update | | |

**Anything slow, wrong or annoying:**
