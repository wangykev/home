package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

// slowVoice is heard after wait, and notes when it is let go.
type slowVoice struct {
	wait   time.Duration
	pcm    []byte
	err    error
	asked  atomic.Int32
	closed atomic.Int32
}

func (v *slowVoice) Synthesize(ctx context.Context, _ string) (io.ReadCloser, error) {
	v.asked.Add(1)
	if v.err != nil {
		return nil, v.err
	}
	return &slowAudio{ctx, v, time.Now().Add(v.wait), bytes.NewReader(v.pcm)}, nil
}

type slowAudio struct {
	ctx  context.Context
	v    *slowVoice
	at   time.Time
	from *bytes.Reader
}

func (a *slowAudio) Close() error { a.v.closed.Add(1); return nil }

func (a *slowAudio) Read(p []byte) (int, error) {
	select {
	case <-time.After(time.Until(a.at)):
		return a.from.Read(p)
	case <-a.ctx.Done():
		return 0, a.ctx.Err()
	}
}

func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(2 * time.Second); !ok(); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal(what)
		}
	}
}

func TestBackedSpeech(t *testing.T) {
	const by = 100 * time.Millisecond
	jessicaSays, eveSays := toneAt(440, 16000, 4000), toneAt(880, 16000, 8000)
	silent := make([]byte, 3200)
	for name, c := range map[string]struct {
		first, backup *slowVoice
		want          []byte
		from, to      time.Duration // When it's heard.
	}{
		"in time":              {&slowVoice{wait: by / 4, pcm: jessicaSays}, &slowVoice{pcm: eveSays}, jessicaSays, by / 4, by},
		"late":                 {&slowVoice{wait: time.Minute, pcm: jessicaSays}, &slowVoice{pcm: eveSays}, eveSays, by, 2 * by},
		"late, backup later":   {&slowVoice{wait: 2 * by, pcm: jessicaSays}, &slowVoice{wait: time.Minute, pcm: eveSays}, jessicaSays, 2 * by, 4 * by},
		"both late":            {&slowVoice{wait: time.Minute, pcm: jessicaSays}, &slowVoice{wait: 2 * by, pcm: eveSays}, eveSays, 2 * by, 4 * by},
		"refused":              {&slowVoice{err: speechDenied}, &slowVoice{pcm: eveSays}, eveSays, 0, by},
		"nothing but silence":  {&slowVoice{pcm: silent}, &slowVoice{pcm: eveSays}, eveSays, 0, by},
		"backup out of action": {&slowVoice{wait: 2 * by, pcm: jessicaSays}, &slowVoice{err: localVoiceFailed}, jessicaSays, 2 * by, 4 * by},
	} {
		t.Run(name, func(t *testing.T) {
			start := time.Now()
			audio, err := (&backedSpeech{first: c.first, backup: c.backup, by: by}).Synthesize(context.Background(), "Hi.")
			took := time.Since(start)
			if err != nil {
				t.Fatal(err)
			}
			if took < c.from || took > c.to {
				t.Errorf("heard after %v", took)
			}
			got, err := io.ReadAll(audio)
			audio.Close()
			if !bytes.Equal(got, c.want) || err != nil {
				t.Errorf("%d bytes, want %d, %v", len(got), len(c.want), err)
			}
			if c.first.asked.Load() != 1 || c.backup.asked.Load() != 1 {
				t.Error("didn't ask both")
			}
			eventually(t, "a voice was left running", func() bool {
				return (c.first.err != nil || c.first.closed.Load() == 1) && (c.backup.err != nil || c.backup.closed.Load() == 1)
			})
		})
	}
	if _, err := (&backedSpeech{first: &slowVoice{err: noSpeechCredit}, backup: &slowVoice{err: localVoiceFailed}, by: by}).Synthesize(context.Background(), "Hi."); !errors.Is(err, noSpeechCredit) {
		t.Error("both failed", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(20*time.Millisecond, cancel)
	a, b := &slowVoice{wait: time.Minute}, &slowVoice{wait: time.Minute}
	if _, err := (&backedSpeech{first: a, backup: b, by: by}).Synthesize(ctx, "Hi."); !errors.Is(err, context.Canceled) {
		t.Error("stopped", err)
	}
	eventually(t, "a voice outlived the answer", func() bool { return a.closed.Load() == 1 && b.closed.Load() == 1 })
}

func TestBackupTakesOver(t *testing.T) {
	const by = 50 * time.Millisecond
	gone := fmt.Errorf("%w (voice_not_found)", voiceGone)
	jessica, eve := &slowVoice{}, &slowVoice{pcm: toneAt(880, 16000, 8000)}
	b := &backedSpeech{first: jessica, backup: eve, by: by}
	say := func(want *slowVoice) {
		t.Helper()
		audio, err := b.Synthesize(context.Background(), "Hi.")
		if err != nil {
			t.Fatal(err)
		}
		defer audio.Close()
		if got, _ := io.ReadAll(audio); !bytes.Equal(got, want.pcm) {
			t.Error("the wrong voice answered")
		}
	}
	// Trouble that can pass never switches for good, however long it lasts.
	for _, err := range []error{speechFailed, noSpeechCredit, speechDenied} {
		jessica.err = err
		for i := 0; i < 2*goneInRow; i++ {
			say(eve)
		}
	}
	jessica.err, jessica.wait, jessica.pcm = nil, time.Minute, toneAt(440, 16000, 4000)
	for i := 0; i < 2*goneInRow; i++ {
		say(eve)
	}
	if b.gone.Load() != 0 {
		t.Error("took trouble for a voice that is gone")
	}
	// An answer from the first voice starts the count again.
	jessica.err, jessica.wait = gone, 0
	say(eve)
	say(eve)
	jessica.err = nil
	say(jessica)
	jessica.err = gone
	for i := 0; i < goneInRow; i++ {
		say(eve)
	}
	asked := jessica.asked.Load()
	jessica.err = nil
	say(eve)
	if !b.switched() || jessica.asked.Load() != asked {
		t.Error("still asks for a voice that is gone")
	}
	eve.err = localVoiceFailed // Then the first voice is better than nothing.
	say(jessica)
}

// goneLater takes a while to say that its voice is gone.
type goneLater struct{ wait time.Duration }

func (v goneLater) Synthesize(context.Context, string) (io.ReadCloser, error) {
	time.Sleep(v.wait)
	return nil, voiceGone
}

func TestSlowReplyThatVoiceIsGone(t *testing.T) {
	b := &backedSpeech{first: goneLater{60 * time.Millisecond}, backup: &slowVoice{pcm: toneAt(880, 16000, 8000)}, by: 20 * time.Millisecond}
	for i := int32(1); i <= goneInRow; i++ {
		audio, err := b.Synthesize(context.Background(), "Hi.")
		if err != nil {
			t.Fatal(err)
		}
		audio.Close()
		eventually(t, "missed a slow reply", func() bool { return b.gone.Load() == i })
	}
	if !b.switched() {
		t.Error("didn't switch")
	}
}

func TestVoiceGoneReplies(t *testing.T) {
	for reply, want := range map[string]bool{
		`{"error":"voice_not_found","message":"A voice with voice_id 'x' was not found."}`:           true,
		`{"error":"payment_required","message":"Free users cannot use library voices via the API."}`: true,
		`{"error":"payment_required","message":"Your last payment failed."}`:                         false,
		`{"error":"invalid_api_key","message":"API key is invalid."}`:                                false,
		`{"error":"quota_exceeded","message":"No credits left for this voice."}`:                     false,
	} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if c, err := (&websocket.Upgrader{}).Upgrade(w, r, nil); err == nil {
				defer c.Close()
				c.ReadMessage()
				c.WriteMessage(websocket.TextMessage, []byte(reply))
				c.ReadMessage()
				c.ReadMessage()
			}
		}))
		audio, err := elevenLabs{url: "ws" + strings.TrimPrefix(server.URL, "http"), key: "k", voice: "v"}.Synthesize(context.Background(), "Hi.")
		if err == nil {
			_, err = io.ReadAll(audio)
			audio.Close()
		}
		server.Close()
		if errors.Is(err, voiceGone) != want || !keyRefused(err) {
			t.Errorf("%s: %v", reply, err)
		}
	}
}

// fakeLine is ElevenLabs with a slow handshake. It counts connections, and the ones
// told to die are closed as soon as they are made.
type fakeLine struct {
	mu         sync.Mutex
	made, left int
	die        bool
}

func (l *fakeLine) counts() (made, left int) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.made, l.left
}

func (l *fakeLine) serve(t *testing.T, wait time.Duration) elevenLabs {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(wait)
		c, err := (&websocket.Upgrader{}).Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer c.Close()
		l.mu.Lock()
		l.made++
		die := l.die
		l.die = false
		l.mu.Unlock()
		defer func() { l.mu.Lock(); l.left++; l.mu.Unlock() }()
		if die {
			return
		}
		for {
			_, data, err := c.ReadMessage()
			if err != nil {
				return
			}
			var m struct{ Inputs []struct{ Text string } }
			if json.Unmarshal(data, &m); len(m.Inputs) > 0 {
				c.WriteMessage(websocket.TextMessage, []byte(audioJSON(m.Inputs[0].Text)))
				c.WriteMessage(websocket.TextMessage, []byte(`{"is_final":true}`))
			}
		}
	}))
	t.Cleanup(server.Close)
	return elevenLabs{"ws" + strings.TrimPrefix(server.URL, "http"), "k", "v1", &spareLine{}, 0}
}

func TestEarlyConnection(t *testing.T) {
	const handshake = 150 * time.Millisecond
	l := &fakeLine{}
	e := l.serve(t, handshake)
	say := func(text string) time.Duration {
		t.Helper()
		start := time.Now()
		audio, err := e.Synthesize(context.Background(), text)
		if err != nil {
			t.Fatal(err)
		}
		defer audio.Close()
		if got, err := io.ReadAll(audio); string(got) != text || err != nil {
			t.Fatalf("got %q %v", got, err)
		}
		return time.Since(start)
	}
	if took := say("cold"); took < handshake {
		t.Errorf("no handshake? %v", took)
	}
	e.prepare()
	e.prepare() // Already under way.
	eventually(t, "not connected", func() bool { made, _ := l.counts(); return made == 2 })
	time.Sleep(20 * time.Millisecond)
	if took := say("warm"); took >= handshake {
		t.Errorf("connected again, %v", took)
	}
	// An answer that comes before the connection waits for that one.
	e.prepare()
	say("soon")
	if made, _ := l.counts(); made != 3 {
		t.Errorf("%d connections", made)
	}
	// A connection that died is replaced, and the answer isn't lost.
	l.mu.Lock()
	l.die = true
	l.mu.Unlock()
	e.prepare()
	eventually(t, "not dropped", func() bool { _, left := l.counts(); return left == 4 })
	say("again")
	if made, _ := l.counts(); made != 5 {
		t.Errorf("%d connections", made)
	}
	// One that is never used is closed.
	e.prepare()
	e.spare.mu.Lock()
	e.spare.next.old.Reset(time.Millisecond)
	e.spare.mu.Unlock()
	eventually(t, "kept an unused connection", func() bool { made, left := l.counts(); return made == 6 && left == 6 })
	say("after")
}

// Voice says when it has heard a question, before its words are known.
func TestVoicePreparesEarly(t *testing.T) {
	l := &fakeLine{}
	e := l.serve(t, 0)
	b := &backedSpeech{first: &rotatingSpeech{keys: []elevenLabs{e, e}}, backup: &slowVoice{err: localVoiceFailed}, by: time.Second}
	server := httptest.NewServer(coreVoice("secret", newPanel(panelConfig{}), nil, b))
	defer server.Close()
	c, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(server.URL, "http"), http.Header{"Authorization": {"Bearer secret"}})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	c.WriteJSON(map[string]any{"type": "hello", "version": 1, "capabilities": []string{"text", "tts"}})
	c.ReadMessage()
	c.WriteJSON(chatEvent{Type: "heard", ID: strings.Repeat("a", 32)})
	eventually(t, "didn't connect early", func() bool { made, _ := l.counts(); return made == 1 })
}
