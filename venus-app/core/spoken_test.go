package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

// heardSpeech remembers what it was asked to say.
type heardSpeech struct{ said chan string }

func (s heardSpeech) Synthesize(_ context.Context, text string) (io.ReadCloser, error) {
	s.said <- text
	return io.NopCloser(strings.NewReader(strings.Repeat("ab", speechBatch))), nil
}

// A spoken question must do everything a typed one does, in the same conversation.
func TestSpokenQuestions(t *testing.T) {
	reply := ""
	var fails error
	var sent []message
	p := newPanel(panelConfig{wall: &demoWall{}, home: newDemoHome(), respond: func(_ context.Context, turns []message) (string, error) {
		sent = turns
		return reply, fails
	}})
	p.board.wait = time.Millisecond
	p.home.refresh(context.Background())
	speech := heardSpeech{make(chan string, 1)}
	server := httptest.NewServer(coreVoice("secret", p, nil, speech))
	defer server.Close()
	c, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(server.URL, "http"), http.Header{"Authorization": {"Bearer secret"}})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	c.SetReadDeadline(time.Now().Add(20 * time.Second))
	state := func(want string) {
		t.Helper()
		for i := 0; i < 200; i++ {
			if v, _ := p.hub.snapshot(); v.State == want {
				return
			}
			time.Sleep(5 * time.Millisecond)
		}
		t.Errorf("the page never showed %q", want)
	}
	c.WriteJSON(map[string]any{"type": "hello", "version": 1, "capabilities": []string{"text", "tts"}})
	var ready struct{ Capabilities []string }
	if c.ReadJSON(&ready) != nil || len(ready.Capabilities) != 2 {
		t.Fatal("unexpected ready", ready)
	}
	state(voiceIdle)

	turns := 0
	// say asks one question and returns the answer, and what was spoken.
	say := func(reason, text string) (answer, spoken string) {
		t.Helper()
		turns++
		id := fmt.Sprintf("%032x", turns)
		c.WriteJSON(chatEvent{Type: "ask", ID: id, Reason: reason, Text: text})
		var done struct {
			Type, Answer string
			Speech       bool
		}
		if err := c.ReadJSON(&done); err != nil || done.Type != "done" {
			t.Fatalf("%q got %+v %v", text, done, err)
		}
		if !done.Speech {
			state(voiceFollowUp)
			return done.Answer, ""
		}
		state(voiceSpeaking)
		for {
			kind, data, err := c.ReadMessage()
			if err != nil {
				t.Fatal(err)
			}
			if kind == websocket.TextMessage {
				var end map[string]any
				if json.Unmarshal(data, &end) != nil || end["type"] != "tts_end" || end["reason"] != nil {
					t.Fatalf("unexpected end %s", data)
				}
				break
			}
		}
		c.WriteJSON(chatEvent{Type: "played", ID: id})
		state(voiceFollowUp)
		return done.Answer, <-speech.said
	}

	if answer, spoken := say("wake_word", "Set a timer for 10 minutes"); len(p.timers.snapshot()) != 1 || spoken != answer {
		t.Errorf("timer: %q, spoken %q, %d timers", answer, spoken, len(p.timers.snapshot()))
	}
	// A new wake carries on the shared conversation, including what was typed.
	typed := exchange{Question: "What is a roux?"}
	reply = "Flour cooked in butter."
	if err := p.answer(context.Background(), &typed, "typed"); err != nil {
		t.Fatal(err)
	}
	c.WriteJSON(chatEvent{Type: "reset"})
	state(voiceIdle)
	reply = "About two\nminutes.\u200b"
	if answer, spoken := say("wake_word", "How long does it take?"); answer != "About two minutes." || spoken != answer {
		t.Errorf("answer %q, spoken %q", answer, spoken)
	}
	if len(sent) < 3 || !strings.Contains(sent[len(sent)-2].Parts[0].Text, "Flour") {
		t.Error("the typed answer wasn't remembered")
	}
	// "Put" means the board alone, so nothing is spoken.
	reply = "DINNER AT 7"
	if _, spoken := say("follow_up", "Put dinner at 7 on the board"); spoken != "" || onBoard(p) != "DINNER AT 7" {
		t.Errorf("spoken %q, board %q", spoken, onBoard(p))
	}
	// A problem is spoken, and the connection lives on.
	fails = quota
	if answer, spoken := say("follow_up", "Why is the sky blue?"); answer != explain(quota) || spoken != answer {
		t.Errorf("problem %q, spoken %q", answer, spoken)
	}
	fails, reply = nil, strings.Repeat("Long. ", 1200)[:2700]
	if answer, spoken := say("follow_up", "Tell me a story"); answer == "" || len(spoken) < len(answer) {
		t.Error("lost a long answer")
	}
	if v, _ := p.hub.snapshot(); v.Turns != turns {
		t.Errorf("page counted %d of %d", v.Turns, turns)
	}
	if n, _, _ := p.chat.memory(); n != turns+1 {
		t.Errorf("remembers %d of %d", n, turns+1)
	}
	c.Close()
	state(voiceOffline)
}

func TestSpokenQuestionStopsWithVoice(t *testing.T) {
	p := newPanel(panelConfig{respond: func(ctx context.Context, _ []message) (string, error) {
		<-ctx.Done()
		return "", ctx.Err()
	}})
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(20*time.Millisecond, cancel)
	if _, _, err := p.askAloud(ctx, spokenAsk{text: "Why?"}); !errors.Is(err, context.Canceled) {
		t.Error(err)
	}
	if n, _, _ := p.chat.memory(); n != 0 || len(p.chat.turn) != 0 {
		t.Error("kept an abandoned question or its turn")
	}
	if _, _, err := p.askAloud(context.Background(), spokenAsk{text: " "}); !errors.Is(err, invalidVoice) {
		t.Error("accepted silence")
	}
}

func TestTimerRingsOnVoice(t *testing.T) {
	p := newPanel(panelConfig{})
	p.timers.resume([]timer{{ID: 1, Name: "old", End: time.Now().Add(-soundFor), Done: true}})
	if p.timers.ringing() {
		t.Error("an old timer still makes a noise")
	}
	server := httptest.NewServer(coreVoice("secret", p, nil, nil))
	defer server.Close()
	join := func(capabilities ...string) (*websocket.Conn, []string) {
		t.Helper()
		var c *websocket.Conn
		var err error
		for i := 0; i < 100; i++ { // The last connection may still be closing.
			if c, _, err = websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(server.URL, "http"), http.Header{"Authorization": {"Bearer secret"}}); err == nil {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
		if err != nil {
			t.Fatal(err)
		}
		c.SetReadDeadline(time.Now().Add(10 * time.Second))
		c.WriteJSON(map[string]any{"type": "hello", "version": 1, "capabilities": capabilities})
		var ready struct{ Capabilities []string }
		c.ReadJSON(&ready)
		return c, ready.Capabilities
	}
	next := func(c *websocket.Conn) (m map[string]any) {
		t.Helper()
		if err := c.ReadJSON(&m); err != nil {
			t.Fatal(err)
		}
		return m
	}
	c, got := join("text", "tts", "ring")
	if strings.Join(got, " ") != "text ring" {
		t.Fatal("ready", got)
	}
	for i, said := range []string{"Stop.", "Hey Venus, stop.", "Venus, stop!"} {
		if _, err := p.timers.set("rice", time.Second); err != nil {
			t.Fatal(err)
		}
		if m := next(c); m["type"] != "ringing" || m["on"] != true {
			t.Fatal("no ring", m)
		}
		c.WriteJSON(chatEvent{Type: "ask", ID: fmt.Sprintf("%032x", i+1), Reason: "wake_word", Text: said})
		if m := next(c); m["type"] != "ringing" || m["on"] != false {
			t.Fatalf("%q didn't stop it: %v", said, m)
		}
		if m := next(c); m["type"] != "done" || m["answer"] != "Okay." {
			t.Fatal(m)
		}
	}
	// Voice comes back while one is ringing. An older Voice is never told.
	p.timers.resume([]timer{{ID: 50, Name: "tea", End: time.Now(), Done: true}})
	c.Close()
	c, _ = join("text", "ring")
	if m := next(c); m["on"] != true {
		t.Error("forgot the ring", m)
	}
	c.Close()
	c, _ = join("text")
	defer c.Close()
	time.Sleep(2 * ringCheck)
	c.WriteJSON(chatEvent{Type: "ask", ID: fmt.Sprintf("%032x", 9), Reason: "wake_word", Text: "stop"})
	if m := next(c); m["type"] != "done" {
		t.Error("told an older Voice", m)
	}
	for _, bad := range [][]string{{"ring"}, {"text", "ring", "ring"}, {"text", "other"}} {
		c.Close()
		if c, got = join(bad...); got != nil {
			t.Error("accepted", bad)
		}
	}
}

func TestPausedWordsAreJudged(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := (&websocket.Upgrader{}).Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer c.Close()
		_, first, _ := c.ReadMessage()
		p := newPanel(panelConfig{})
		serveText(c, first, nil, listener{words: p.pauseWords, reset: func() {}, watch: func(string, bool) {}})
	}))
	defer server.Close()
	c, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(server.URL, "http"), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	c.WriteJSON(map[string]any{"type": "hello", "version": 1, "capabilities": []string{"text"}, "muted": false, "available": true})
	c.SetReadDeadline(time.Now().Add(5 * time.Second))
	var got struct {
		Type       string
		Wait, Ends int
	}
	if err := c.ReadJSON(&got); err != nil || got.Type != "ready" {
		t.Fatal(got, err)
	}
	for text, want := range map[string][2]int{"Set a timer for": {waitShort, 0}, "Turn on the kitchen lights.": {0, endsCommand}, "Tell me a joke": {0, 0}} {
		c.WriteJSON(chatEvent{Type: "words", ID: strings.Repeat("a", 32), Text: text})
		if err := c.ReadJSON(&got); err != nil || got.Type != "words" || got.Wait != want[0] || got.Ends != want[1] {
			t.Errorf("%q = %+v, %v", text, got, err)
		}
	}
}
