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
	"testing"
	"testing/iotest"
)

func TestTempo(t *testing.T) {
	const n = 32000
	for _, hz := range []float64{110, 220, 440} {
		in := toneAt(hz, 16000, n)
		whole := (&tempo{speed: 1.25}).push(in, true)
		var out []byte
		c := &tempo{speed: 1.25}
		for left := in; len(left) > 0; { // Odd sizes split samples.
			k := min(777, len(left))
			out = append(out, c.push(left[:k], false)...)
			left = left[k:]
		}
		out = append(out, c.push(nil, true)...)
		if !bytes.Equal(out, whole) {
			t.Errorf("%v Hz: the sound depends on how it arrives", hz)
		}
		if got := len(out) / 2; math.Abs(float64(got)-n/1.25) > 2*tempoHop {
			t.Errorf("%v Hz: %d samples became %d", hz, n, got)
		}
		crossings, last, jump := 0, 0.0, 0.0
		for i := 0; i < len(out)-4*tempoHop; i += 2 {
			v := float64(int16(binary.LittleEndian.Uint16(out[i:])))
			if last < 0 && v >= 0 {
				crossings++
			}
			jump, last = max(jump, math.Abs(v-last)), v
		}
		seconds := float64(len(out)/2-2*tempoHop) / 16000
		if got := float64(crossings) / seconds; math.Abs(got-hz) > hz*.03 {
			t.Errorf("%v Hz became %v Hz", hz, got)
		}
		if most := 10000 * 2 * math.Pi * hz / 16000; jump > most*1.3 {
			t.Errorf("%v Hz clicks: a step of %v, not %v", hz, jump, most)
		}
	}
	for _, short := range [][]byte{nil, {1}, toneAt(200, 16000, 40)} {
		(&tempo{speed: 1.5}).push(short, true)
	}
}

func TestElevenLabsSpeed(t *testing.T) {
	pcm := toneAt(200, 16000, 8000)
	e := fakeEleven(t, audioJSON(string(pcm[:9001])), audioJSON(string(pcm[9001:])), `{"is_final":true}`)
	e.speed = 1.25
	audio, err := e.Synthesize(context.Background(), "Hello.")
	if err != nil {
		t.Fatal(err)
	}
	defer audio.Close()
	got, err := io.ReadAll(audio)
	if want := (&tempo{speed: 1.25}).push(pcm, true); err != nil || !bytes.Equal(got, want) {
		t.Errorf("%d bytes, not %d, %v", len(got), len(want), err)
	}
}

func TestSpeedFromEnv(t *testing.T) {
	for value, want := range map[string]float64{"": jessicaSpeed, "1": 1, "1.3": 1.3, "0.5": jessicaSpeed, "9": jessicaSpeed, "NaN": jessicaSpeed, "fast": jessicaSpeed} {
		t.Setenv("VENUS_ELEVENLABS_SPEED", value)
		if got := speedFromEnv("VENUS_ELEVENLABS_SPEED", jessicaSpeed); got != want {
			t.Errorf("%q = %v", value, got)
		}
	}
}

func TestSped(t *testing.T) {
	pcm := toneAt(200, 16000, 8000)
	want := (&tempo{speed: 1.1}).push(pcm, true)
	for _, from := range []io.Reader{bytes.NewReader(pcm), iotest.OneByteReader(bytes.NewReader(pcm)), iotest.DataErrReader(bytes.NewReader(pcm))} {
		got, err := io.ReadAll(&sped{ReadCloser: io.NopCloser(from), tempo: tempo{speed: 1.1}})
		if err != nil || !bytes.Equal(got, want) {
			t.Errorf("%d bytes, not %d, %v", len(got), len(want), err)
		}
	}
	broken := &sped{ReadCloser: io.NopCloser(iotest.TimeoutReader(bytes.NewReader(pcm))), tempo: tempo{speed: 1.1}}
	if _, err := io.ReadAll(broken); !errors.Is(err, iotest.ErrTimeout) {
		t.Errorf("a broken stream gave %v", err)
	}
}

func TestLocalSpeed(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Write(wav24(toneAt(200, 24000, 48000)))
	}))
	defer s.Close()
	audio, err := (&pocketSpeech{url: s.URL, speed: 1.25}).Synthesize(context.Background(), "Hi.")
	if err != nil {
		t.Fatal(err)
	}
	defer audio.Close()
	pcm, err := io.ReadAll(audio)
	if n := len(pcm) / 2; err != nil || math.Abs(float64(n)-32000/1.25) > 2*tempoHop {
		t.Errorf("two seconds became %d samples, %v", n, err)
	}
}
