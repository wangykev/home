package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

func fakeEleven(t *testing.T, replies ...string) elevenLabs {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("xi-api-key") != "mock-secret" || r.URL.Query().Get("model_id") != "eleven_v4_turbo" ||
			r.URL.Query().Get("output_format") != "pcm_16000" {
			t.Error("unexpected authentication, model or format")
		}
		c, err := (&websocket.Upgrader{}).Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer c.Close()
		var sent []string
		for range 3 {
			_, data, err := c.ReadMessage()
			if err != nil {
				return
			}
			sent = append(sent, strings.TrimSpace(string(data)))
		}
		want := []string{`{"voices":["v1"]}`, `{"inputs":[{"new_turn":false,"text":"Hello.","voice_id":"v1"}]}`, `{"close_socket":true}`}
		if strings.Join(sent, "\n") != strings.Join(want, "\n") {
			t.Errorf("unexpected messages %q", sent)
		}
		for _, reply := range replies {
			c.WriteMessage(websocket.TextMessage, []byte(reply))
		}
		c.ReadMessage() // Stay open until the client leaves.
	}))
	t.Cleanup(server.Close)
	return elevenLabs{url: "ws" + strings.TrimPrefix(server.URL, "http"), key: "mock-secret", voice: "v1"}
}

func audioJSON(pcm string) string {
	b, _ := json.Marshal(map[string][]byte{"audio": []byte(pcm)})
	return string(b)
}

func TestElevenLabsStream(t *testing.T) {
	audio, err := fakeEleven(t, audioJSON("abcd"), audioJSON("ef"), `{"is_final_audio_for_turn":true}`, `{"is_final":true}`).
		Synthesize(context.Background(), "Hello.")
	if err != nil {
		t.Fatal(err)
	}
	defer audio.Close()
	if got, err := io.ReadAll(audio); string(got) != "abcdef" || err != nil {
		t.Fatalf("got %q %v", got, err)
	}
}

func TestElevenLabsFailures(t *testing.T) {
	for reply, want := range map[string]error{
		`{"error":"quota_exceeded","message":"private"}`:   noSpeechCredit,
		`{"error":"payment_required","message":"private"}`: speechDenied,
		`{"error":"Odd <text>","message":"private"}`:       speechDenied,
		`not json`: speechFailed,
	} {
		audio, err := fakeEleven(t, reply).Synthesize(context.Background(), "Hello.")
		if err != nil {
			t.Fatal(err)
		}
		_, err = io.ReadAll(audio)
		audio.Close()
		if !errors.Is(err, want) || strings.Contains(err.Error(), "private") || strings.Contains(err.Error(), "<") {
			t.Errorf("%s returned %v", reply, err)
		}
	}
}

func TestElevenLabsCancel(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	provider := fakeEleven(t, audioJSON("ab"))
	audio, err := provider.Synthesize(ctx, "Hello.")
	if err != nil {
		t.Fatal(err)
	}
	defer audio.Close()
	io.ReadFull(audio, make([]byte, 2))
	time.AfterFunc(50*time.Millisecond, cancel)
	start := time.Now()
	if _, err := audio.Read(make([]byte, 2)); !errors.Is(err, context.Canceled) || time.Since(start) > 2*time.Second {
		t.Fatal("cancel did not stop the stream", err)
	}
	if _, err := provider.Synthesize(ctx, "Hello."); !errors.Is(err, context.Canceled) {
		t.Fatal("started after cancel", err)
	}
}

func TestSpeechKeyRotation(t *testing.T) {
	spent := `{"error":"quota_exceeded"}`
	done := `{"is_final":true}`
	say := func(r *rotatingSpeech) (string, error) {
		audio, err := r.Synthesize(context.Background(), "Hello.")
		if err != nil {
			return "", err
		}
		defer audio.Close()
		got, err := io.ReadAll(audio)
		return string(got), err
	}
	rotation := func(a, b elevenLabs) *rotatingSpeech { return &rotatingSpeech{keys: []elevenLabs{a, b}} }
	good := fakeEleven(t, audioJSON("ok"), done)

	for _, reply := range []string{spent, `{"error":"insufficient_credits"}`, `{"error":"payment_required"}`,
		// As ElevenLabs sent it for a bad key on 2026-12-30, before closing with 1008.
		`{"message":"API key is invalid.","error":"invalid_api_key","code":1008}`} {
		r := rotation(fakeEleven(t, reply), good)
		if got, err := say(r); got != "ok" || err != nil || r.current.Load() != 1 {
			t.Errorf("%s: got %q %v", reply, got, err)
		}
	}
	// Out of credit at the handshake, as HTTP 402.
	broke := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, `{"detail":{"code":"insufficient_credits"}}`, http.StatusPaymentRequired)
	}))
	t.Cleanup(broke.Close)
	r402 := rotation(elevenLabs{url: "ws" + strings.TrimPrefix(broke.URL, "http"), key: "mock-secret", voice: "v1"}, good)
	if got, err := say(r402); got != "ok" || err != nil || r402.current.Load() != 1 {
		t.Error("HTTP 402", got, err)
	}
	// The second key runs out in turn, and the first has renewed.
	r := rotation(good, fakeEleven(t, spent))
	r.current.Store(1)
	if got, err := say(r); got != "ok" || err != nil || r.current.Load() != 0 {
		t.Error("did not wrap around", got, err)
	}
	// Partway through, the answer is cut off and the next one uses the other key.
	r = rotation(fakeEleven(t, audioJSON("ab"), spent), good)
	if got, err := say(r); got != "ab" || !errors.Is(err, noSpeechCredit) || r.current.Load() != 1 {
		t.Error("partway", got, err)
	}
	if _, err := say(rotation(fakeEleven(t, spent), fakeEleven(t, spent))); !errors.Is(err, noSpeechCredit) {
		t.Error("both spent", err)
	}
	// A bad reply is not the key's fault.
	r = rotation(fakeEleven(t, `not json`), good)
	if _, err := say(r); !errors.Is(err, speechFailed) || r.current.Load() != 0 {
		t.Error("switched on a network failure", err)
	}
}

func TestSpeechFromEnv(t *testing.T) {
	t.Setenv("VENUS_ELEVENLABS_KEY_FILE", "")
	t.Setenv("VENUS_ELEVENLABS_BACKUP_KEY_FILE", "")
	t.Setenv("VENUS_ELEVENLABS_VOICE", "")
	if speechFromEnv() != nil {
		t.Fatal("speech without a key")
	}
	path := filepath.Join(t.TempDir(), "key")
	os.WriteFile(path, []byte("k\n"), 0o600)
	t.Setenv("VENUS_ELEVENLABS_KEY_FILE", path)
	if got, ok := speechFromEnv().(elevenLabs); !ok || got.url != elevenURL || got.key != "k" || got.voice != jessica || got.spare == nil {
		t.Fatal("unexpected default", got)
	}
	t.Setenv("VENUS_ELEVENLABS_BACKUP_KEY_FILE", path)
	if got, ok := speechFromEnv().(*rotatingSpeech); !ok || len(got.keys) != 2 {
		t.Fatal("ignored the backup key")
	}
	t.Setenv("VENUS_ELEVENLABS_VOICE", "../x")
	if speechFromEnv() != nil {
		t.Fatal("accepted a bad voice ID")
	}
}
