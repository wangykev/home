package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"slices"
	"strings"
	"testing"
	"testing/iotest"
	"time"
)

func TestPieces(t *testing.T) {
	for text, want := range map[string][]string{
		"The capital of France is Paris.": {"The capital of France is Paris."},
		"Place the eggs in a pot, cover them with water by an inch, and boil. Then wait ten minutes before you peel them.": {
			"Place the eggs in a pot,", "cover them with water by an inch, and boil.", "Then wait ten minutes before you peel them."},
		"Yes, it opens at nine tomorrow morning, and closes at five in the evening.": {
			"Yes, it opens at nine tomorrow morning,", "and closes at five in the evening."},
		"It opened on May 27, 1937 after four years of work.":      {"It opened on May 27, 1937 after four years of work."},
		"You should ask your friend Dr. Smith about it on Monday.": {"You should ask your friend Dr. Smith about it on Monday."},
		"Rivian is trading at 15.20 dollars, up 2.5 percent. That is its best day this month.": {
			"Rivian is trading at 15.20 dollars,", "up 2.5 percent. That is its best day this month."},
		"The bedroom lights are off now, okay?": {"The bedroom lights are off now, okay?"},
		"":                                      {""},
	} {
		got := pieces(text)
		if !slices.Equal(got, want) {
			t.Errorf("%q\n got %q\nwant %q", text, got, want)
		}
		if strings.Join(got, " ") != text {
			t.Errorf("%q lost words", text)
		}
	}
}

func TestTrim(t *testing.T) {
	silence := func(ms int) []byte { return make([]byte, 32*ms) }
	sound := func(ms int) []byte { return bytes.Repeat([]byte{0, 16}, 16*ms) }
	all := slices.Concat(silence(500), sound(100), silence(400), sound(100), silence(450))
	for _, from := range []io.Reader{bytes.NewReader(all), iotest.OneByteReader(bytes.NewReader(all))} {
		got, err := io.ReadAll(trim(io.NopCloser(from), commaPause))
		want := slices.Concat(silence(30), sound(100), silence(400), sound(100), silence(120))
		if err != nil || !bytes.Equal(got, want) {
			t.Errorf("%d ms, want %d, %v", len(got)/32, len(want)/32, err)
		}
	}
	if got, err := io.ReadAll(trim(io.NopCloser(iotest.TimeoutReader(bytes.NewReader(all))), commaPause)); !errors.Is(err, iotest.ErrTimeout) {
		t.Errorf("a broken stream gave %d bytes and %v", len(got), err)
	}
}

func TestJoined(t *testing.T) {
	broken := errors.New("broken")
	open := func(_ context.Context, text string) (io.ReadCloser, error) {
		if text == "bad" {
			return nil, broken
		}
		return io.NopCloser(strings.NewReader(text)), nil
	}
	j := &joined{ctx: context.Background(), open: open, now: io.NopCloser(strings.NewReader("a")), rest: []string{"b", "c"}}
	if got, err := io.ReadAll(j); string(got) != "abc" || err != nil {
		t.Errorf("%q %v", got, err)
	}
	j = &joined{ctx: context.Background(), open: open, now: io.NopCloser(strings.NewReader("a")), rest: []string{"bad", "c"}}
	if got, err := io.ReadAll(j); string(got) != "a" || !errors.Is(err, broken) {
		t.Errorf("%q %v", got, err)
	}
	if pauseAfter("one,") >= pauseAfter("One.") || pauseAfter("One.") > time.Second {
		t.Error("a sentence needs the longer pause")
	}
}

func TestVoiceFromEnv(t *testing.T) {
	t.Setenv("VENUS_ELEVENLABS_KEY_FILE", "")
	t.Setenv("VENUS_ELEVENLABS_BACKUP_KEY_FILE", "")
	t.Setenv("VENUS_LOCAL_SPEECH_DIR", t.TempDir())
	if voiceFromEnv() != nil {
		t.Error("an empty folder has no voice")
	}
}

func TestPickVoice(t *testing.T) {
	online, local := elevenLabs{key: "k"}, &pocketSpeech{}
	both := func(v speechSynthesizer) bool {
		b, ok := v.(*backedSpeech)
		return ok && b.first == online && b.backup == local
	}
	if !both(pickVoice("", "both", online, local)) || !both(pickVoice("both", "local", online, local)) || !both(pickVoice("typo", "both", online, local)) {
		t.Error("not both")
	}
	if pickVoice("", "local", online, local) != local || pickVoice("local", "both", online, local) != local || pickVoice("", "both", nil, local) != local {
		t.Error("not local")
	}
	if pickVoice("elevenlabs", "both", online, local) != online || pickVoice("", "both", online, nil) != online || pickVoice("both", "both", nil, nil) != nil {
		t.Error("not online")
	}
}
