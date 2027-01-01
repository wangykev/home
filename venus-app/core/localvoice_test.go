package main

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"testing/iotest"
)

func toneAt(hz float64, rate, n int) []byte {
	var out []byte
	for i := range n {
		out = binary.LittleEndian.AppendUint16(out, uint16(int16(10000*math.Sin(2*math.Pi*hz*float64(i)/float64(rate)))))
	}
	return out
}

func wav24(pcm []byte) []byte {
	w := wave(pcm)
	binary.LittleEndian.PutUint32(w[24:], pocketRate)
	return w
}

func TestSlower(t *testing.T) {
	convert := func(r io.Reader) []byte {
		out, err := io.ReadAll(&slower{from: r})
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	got := convert(bytes.NewReader(toneAt(1000, 24000, 24000)))
	if n := len(got) / 2; n != 16000 {
		t.Errorf("a second is %d samples", n)
	}
	want, worst := toneAt(1000, 16000, 16000), 0.0
	for i := 100; i < 15900; i++ {
		a, b := int16(binary.LittleEndian.Uint16(got[2*i:])), int16(binary.LittleEndian.Uint16(want[2*i:]))
		worst = max(worst, math.Abs(float64(a)-float64(b)))
	}
	if worst > 100 { // 1%.
		t.Errorf("a tone is off by %v", worst)
	}
	// What 16 kHz can't hold must not come back as a whistle.
	loud := 0.0
	for i, high := 200, convert(bytes.NewReader(toneAt(11000, 24000, 24000))); i < len(high)-200; i += 2 {
		loud = max(loud, math.Abs(float64(int16(binary.LittleEndian.Uint16(high[i:])))))
	}
	if loud > 300 {
		t.Errorf("a high tone is still at %v", loud)
	}
	if odd := convert(iotest.OneByteReader(bytes.NewReader(toneAt(1000, 24000, 24000)))); !bytes.Equal(odd, got) {
		t.Error("the size of the reads changes the sound")
	}
}

func TestLocalSpeech(t *testing.T) {
	var up atomic.Bool
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !up.Load() {
			panic(http.ErrAbortHandler) // As if nothing listens.
		}
		if r.URL.Path == "/tts" {
			if r.FormValue("text") == "bad" {
				w.WriteHeader(400)
				return
			}
			if asked := r.FormValue("voice_url") + ": " + r.FormValue("text"); asked != "eve: 50% & more" {
				t.Errorf("unexpected request: %q", asked)
			}
			w.Write(wav24(toneAt(440, 24000, 2400)))
		}
	}))
	defer s.Close()
	starts := 0
	v := &pocketSpeech{url: s.URL, voice: "eve", start: func() error { starts++; up.Store(true); return nil }}
	for range 2 {
		audio, err := v.Synthesize(context.Background(), "50% & more")
		if err != nil {
			t.Fatal(err)
		}
		pcm, err := io.ReadAll(audio)
		audio.Close()
		if err != nil || len(pcm) != 3200 {
			t.Errorf("%d bytes, %v", len(pcm), err)
		}
	}
	if starts != 1 {
		t.Errorf("started %d times", starts)
	}
	if _, err := v.Synthesize(context.Background(), "bad"); !errors.Is(err, localVoiceFailed) {
		t.Errorf("refused = %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := v.Synthesize(ctx, "Hi"); !errors.Is(err, context.Canceled) {
		t.Errorf("stopped = %v", err)
	}
	up.Store(false)
	broken := &pocketSpeech{url: s.URL, start: func() error { return errors.New("no program") }}
	if _, err := broken.Synthesize(context.Background(), "Hi"); !errors.Is(err, localVoiceFailed) {
		t.Errorf("broken = %v", err)
	}
}

func TestSkipHeader(t *testing.T) {
	good := wav24([]byte("abcd"))
	r := bytes.NewReader(good)
	if !skipHeader(r) || r.Len() != 4 {
		t.Errorf("left %d", r.Len())
	}
	if skipHeader(bytes.NewReader(wave([]byte("abcd")))) || skipHeader(bytes.NewReader(good[:20])) || skipHeader(bytes.NewReader([]byte("not a sound file at all"))) {
		t.Error("took something else for 24 kHz sound")
	}
}

func TestVirtualVoiceChoice(t *testing.T) {
	folder := t.TempDir()
	eleven := elevenLabs{key: "k"}
	if v, local := virtualVoice(folder, "", eleven); v != eleven || local {
		t.Errorf("not installed = %v", v)
	}
	if v, _ := virtualVoice(folder, "", nil); v != nil {
		t.Errorf("nothing = %v", v)
	}
	os.MkdirAll(filepath.Join(folder, "pocket-tts-1"), 0o755)
	os.MkdirAll(filepath.Join(folder, "models"), 0o755)
	os.WriteFile(filepath.Join(folder, "pocket-tts-1", "pocket-tts.exe"), nil, 0o755)
	if v, local := virtualVoice(folder, "", eleven); local {
		t.Errorf("installed = %v", v)
	} else if b, ok := v.(*backedSpeech); !ok || b.first != eleven {
		t.Errorf("installed = %v", v)
	}
	if v, local := virtualVoice(folder, "local", eleven); v == eleven || !local {
		t.Errorf("chosen local = %v", v)
	}
	if v, local := virtualVoice(folder, "elevenlabs", eleven); v != eleven || local {
		t.Errorf("chosen = %v", v)
	}
}
