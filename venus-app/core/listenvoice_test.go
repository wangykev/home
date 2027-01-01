package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

// readyStream has the final words as soon as it is asked for them.
type readyStream struct {
	*fakeStream
	words string
}

func (s readyStream) settle() error {
	s.out <- earEvent{text: s.words, settled: true}
	return nil
}

func TestVoiceListensThroughCore(t *testing.T) {
	var fails error
	words := "Turn the music down."
	ears := &liveEars{name: "Google", steady: time.Hour, open: func(context.Context) (earStream, error) {
		return readyStream{&fakeStream{out: make(chan earEvent, 8)}, words}, fails
	}}
	asked := make(chan string, 1)
	p := newPanel(panelConfig{hears: ears, respond: func(_ context.Context, turns []message) (string, error) {
		asked <- turns[len(turns)-1].Parts[0].Text
		return "Fine.", nil
	}})
	var early atomic.Int32
	p.early = func() { early.Add(1) }
	server := httptest.NewServer(coreVoice("secret", p, nil, nil))
	defer server.Close()
	dial := func(capabilities ...string) (*websocket.Conn, []string) {
		t.Helper()
		var c *websocket.Conn
		var err error
		for range 50 { // The one before may still be closing.
			if c, _, err = websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(server.URL, "http"), http.Header{"Authorization": {"Bearer secret"}}); err == nil {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
		if err != nil {
			t.Fatal(err)
		}
		c.SetReadDeadline(time.Now().Add(15 * time.Second))
		c.WriteJSON(map[string]any{"type": "hello", "version": 1, "capabilities": capabilities})
		var ready struct{ Capabilities []string }
		if err := c.ReadJSON(&ready); err != nil {
			t.Fatal(err)
		}
		return c, ready.Capabilities
	}
	c, got := dial("text", "listen")
	if strings.Join(got, " ") != "text listen" {
		t.Fatal(got)
	}
	// speak plays a second of voice, then silence, until Core says something final.
	speak := func(id string) map[string]any {
		t.Helper()
		c.WriteJSON(map[string]any{"type": "listen", "session_id": id})
		stop := make(chan bool)
		scores := make(chan bool, 4)
		stopped := make(chan bool)
		go func() { // The only writer meanwhile.
			defer close(stopped)
			for i := 0; ; i++ {
				select {
				case <-stop:
					return
				case <-scores:
					c.WriteJSON(map[string]any{"type": "sound", "session_id": id, "score": .97})
				default:
				}
				frame := append(tone(20), 2)
				if i < 32 {
					frame = append(tone(3000), 95)
				}
				c.WriteMessage(websocket.BinaryMessage, frame)
				time.Sleep(frameTime)
			}
		}()
		defer func() { close(stop); <-stopped }()
		for {
			var m map[string]any
			if err := c.ReadJSON(&m); err != nil {
				t.Fatal(err)
			}
			if m["session_id"] != id {
				t.Fatalf("about another request: %v", m)
			}
			if m["type"] == "judge" {
				scores <- true
				continue
			}
			return m
		}
	}
	id := strings.Repeat("a", 32)
	m := speak(id)
	if early.Load() == 0 {
		t.Error("nothing got ready while they were talking")
	}
	ago, _ := m["ago"].(float64)
	if m["type"] != "listened" || m["text"] != words || ago < 400 || ago > 700 {
		t.Fatalf("heard %v", m)
	}
	// Late sound is dropped, and the words are asked and put right like in the virtual home.
	c.WriteMessage(websocket.BinaryMessage, append(tone(20), 2))
	c.WriteJSON(chatEvent{Type: "ask", ID: id, Reason: "wake_word", Text: "Um, why is the sky blue?"})
	if err := c.ReadJSON(&m); err != nil || m["type"] != "done" {
		t.Fatal(m, err)
	}
	if q := <-asked; !strings.Contains(strings.ToLower(q), "why is the sky blue") || strings.Contains(q, "Um,") {
		t.Errorf("asked %q", q)
	}
	fails = quota
	if m = speak(strings.Repeat("b", 32)); m["reason"] != "unavailable" || m["text"] != "" {
		t.Errorf("a broken service said %v", m)
	}
	// Voice can give up on a request. Nothing comes back about it.
	fails = nil
	c.WriteJSON(map[string]any{"type": "listen", "session_id": strings.Repeat("c", 32)})
	c.WriteJSON(map[string]any{"type": "listen_end", "session_id": strings.Repeat("c", 32)})
	if m = speak(strings.Repeat("d", 32)); m["text"] != words {
		t.Error(m)
	}
	c.Close()

	// An older Voice, or Core without a service, leaves it to Whisper.
	c, got = dial("text")
	c.Close()
	if len(got) != 1 {
		t.Error(got)
	}
	p.hears = nil
	server2 := httptest.NewServer(coreVoice("secret", p, nil, nil))
	defer server2.Close()
	server.Close()
	server.URL = server2.URL
	if _, got = dial("text", "listen"); len(got) != 1 {
		t.Error(got)
	}
}

func TestEarsForVoice(t *testing.T) {
	for _, name := range []string{"VENUS_GEMINI_KEY_FILE", "VENUS_GEMINI_BACKUP_KEY_FILE", "VENUS_DEEPGRAM_KEY_FILE", "VENUS_EARS"} {
		t.Setenv(name, "")
	}
	if earsForVoice() != nil {
		t.Error("listened without a key")
	}
	file := filepath.Join(t.TempDir(), "key")
	if err := os.WriteFile(file, []byte("key"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("VENUS_GEMINI_KEY_FILE", file)
	if e := earsForVoice(); e == nil || e.name != "Google" {
		t.Error("Google isn't the default")
	}
	t.Setenv("VENUS_EARS", "whisper")
	if earsForVoice() != nil {
		t.Error("whisper must keep the sound on the Pi")
	}
}
