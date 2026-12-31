package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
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
			audio, err := (&backedSpeech{c.first, c.backup, by}).Synthesize(context.Background(), "Hi.")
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
	if _, err := (&backedSpeech{&slowVoice{err: noSpeechCredit}, &slowVoice{err: localVoiceFailed}, by}).Synthesize(context.Background(), "Hi."); !errors.Is(err, noSpeechCredit) {
		t.Error("both failed", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(20*time.Millisecond, cancel)
	a, b := &slowVoice{wait: time.Minute}, &slowVoice{wait: time.Minute}
	if _, err := (&backedSpeech{a, b, by}).Synthesize(ctx, "Hi."); !errors.Is(err, context.Canceled) {
		t.Error("stopped", err)
	}
	eventually(t, "a voice outlived the answer", func() bool { return a.closed.Load() == 1 && b.closed.Load() == 1 })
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
	b := &backedSpeech{&rotatingSpeech{keys: []elevenLabs{e, e}}, &slowVoice{err: localVoiceFailed}, time.Second}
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
