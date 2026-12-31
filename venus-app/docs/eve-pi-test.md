# Pi test: can Venus speak with Eve on the Pi 5?

Kevin picked Eve, a free voice from [Pocket TTS](https://github.com/kyutai-labs/pocket-tts),
over ElevenLabs. She runs without an account, credits or internet once downloaded.
We need your Pi 5 to tell us whether she's fast enough to talk without gaps.

The test makes a few made-up answers and times them. It doesn't use the mic,
speaker, keys or sudo, and doesn't change the installed Venus. It downloads about
250 MB into `~/venus-voice-test` on the Pi, and needs about 1 GB of free memory.

## 1. Get the code (Mac)

From your copy of the repo:

```sh
git fetch
git switch voice-to-core
git pull
cd venus-app
```

## 2. Run the test (Mac)

Use your own SSH alias in place of `my-pi`. Leave Venus running as usual, but don't
talk to it during the test.

```sh
scp voice/speak/pi-speed.sh my-pi:
ssh my-pi bash pi-speed.sh
```

The end should look like this, with your Pi's own numbers:

```text
--- Send back everything below ---
Raspberry Pi 5 ...
MemTotal:       ... kB
normal: ...x playing speed, first sound ... s, longest gap ... s, memory ... MB
smaller: ...x playing speed, first sound ... s, longest gap ... s, memory ... MB
Temperature: ... C
```

Run the `ssh` line a second time too. It skips the downloads, and shows whether the
numbers stay the same.

## 3. Listen (Mac)

```sh
scp my-pi:venus-voice-test/normal.wav my-pi:venus-voice-test/smaller.wav /tmp/
afplay /tmp/normal.wav
afplay /tmp/smaller.wav
```

Both are Eve. `smaller` uses less memory and may sound slightly different. Note
which you prefer, or whether you can't tell. These files play smoothly even if the
Pi was too slow, so judge speed by the numbers.

## 4. Send back

Fill in [`eve-pi-results.md`](eve-pi-results.md), then from `venus-app/`:

```sh
git add docs/eve-pi-results.md
git commit -m "Eve speed results from the Pi 5"
git pull --rebase
git push
```

This repo is public, so leave out passwords, keys and network addresses.

## Reading the results

| You see | Meaning |
|---|---|
| `playing speed` | How fast speech is made. Below 1x, she can't keep up |
| `first sound` | Longest wait before she starts talking |
| `longest gap` | Longest silence you'd hear mid-answer. Should be near 0 |

| Speed on the Pi | Likely plan |
|---|---|
| 1.5x or more, with gaps near 0 | Run Eve on the Pi |
| 1x to 1.5x | Might stutter when the Pi is busy. Test further |
| Below 1x | Run Eve on a computer on the same network |

On Kevin's computer, in Linux: normal was 5.22x with 822 MB of memory, and smaller
was 11.13x with 439 MB. The script hasn't been run on a Pi before.

## If something goes wrong

| Problem | Try |
|---|---|
| `This needs 64-bit Linux` | Run `uname -m` on the Pi. It must say `aarch64` |
| `Pocket TTS didn't start` | Run `ssh my-pi tail -20 venus-voice-test/server.log` and put the output in the results |
| The download stops | Run the same `ssh` line again |

When you're done, clean up with `ssh my-pi rm -r venus-voice-test pi-speed.sh`.
