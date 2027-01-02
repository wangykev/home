package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

func TestEchoed(t *testing.T) {
	said := "The sky looks blue because air scatters blue light more than red light."
	for heard, want := range map[string]bool{
		"blue light more than red":              true,
		"because air scatters":                  true,
		"blue":                                  true,
		"and the TV":                            false,
		"and why is the sky red in the evening": false,
		"":                                      false,
	} {
		if got := echoed(heard, said); got != want {
			t.Errorf("%q: %v", heard, got)
		}
	}
	if echoed("and the TV", "") {
		t.Error("echoed nothing")
	}
}

func TestWhatBecomesOfAnAddition(t *testing.T) {
	long := strings.Repeat("Light scatters in the air. ", 20)
	for _, x := range []struct {
		name, what, second, answer string
		played                     bool
		want                       any
	}{
		{"not for Venus", carryNo, "did you see the game", "It's on.", false, nil},
		{"her own voice", carryAlso, "light scatters in the air", long, false, nil},
		{"short answer", carryAlso, "and why is it red at night", "It's on.", false, carryAlso},
		{"long answer", carryAlso, "and why is it red at night", long, false, carryJoin},
		{"long answer, over", carryAlso, "and why is it red at night", long, true, carryAlso},
		{"command", carryAlso, "turn off the TV", long, false, carryAlso},
		{"rest of the sentence", carryJoin, "in the kitchen", "It's on.", false, carryJoin},
	} {
		s := &saying{}
		s.ask("a", func() {})
		s.says(x.answer)
		s.answered()
		if x.played {
			s.played("a")
		}
		m := s.judge(context.Background(), func(context.Context, string, string, bool) (string, string) { return x.what, x.second }, "a", "first", x.second, "first "+x.second)
		if m["what"] != x.want || (x.want == nil) != (m["type"] == "ignored") {
			t.Errorf("%s: %v", x.name, m)
		}
	}
	// While she is still thinking, one answer to both replaces the first.
	stopped := false
	s := &saying{}
	s.ask("a", func() { stopped = true })
	m := s.judge(context.Background(), func(_ context.Context, _, second string, over bool) (string, string) {
		if over {
			t.Error("nothing was said yet")
		}
		return carryJoin, second
	}, "a", "first", "second", "first second")
	if !stopped || m["text"] != "first second" || m["first"] != "first" {
		t.Error(stopped, m)
	}
}

// dialVoice joins as Voice would.
func dialVoice(t *testing.T, p *panel, speech speechSynthesizer, capabilities ...string) *websocket.Conn {
	t.Helper()
	server := httptest.NewServer(coreVoice("secret", p, nil, speech))
	t.Cleanup(server.Close)
	c, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(server.URL, "http"), http.Header{"Authorization": {"Bearer secret"}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	c.SetReadDeadline(time.Now().Add(15 * time.Second))
	c.WriteJSON(map[string]any{"type": "hello", "version": 1, "capabilities": capabilities})
	var ready map[string]any
	if err := c.ReadJSON(&ready); err != nil || ready["type"] != "ready" {
		t.Fatal(ready, err)
	}
	return c
}

// nextVoice returns the next message, and how much sound came before it.
func nextVoice(t *testing.T, c *websocket.Conn) (m map[string]any, sound int) {
	t.Helper()
	for {
		kind, data, err := c.ReadMessage()
		if err != nil {
			t.Fatal(err)
		}
		if kind == websocket.BinaryMessage {
			sound += len(data)
			continue
		}
		if err := json.Unmarshal(data, &m); err != nil {
			t.Fatal(err)
		}
		return m, sound
	}
}

func TestReminderIsSpoken(t *testing.T) {
	p := newPanel(panelConfig{})
	p.speakUp(plan{Say: "Too early."}) // Nobody can say it.
	speech := heardSpeech{make(chan string, 4)}
	c := dialVoice(t, p, speech, "text", "tts", "listen")
	for i := 0; !p.canSpeakUp.Load() && i < 200; i++ {
		time.Sleep(5 * time.Millisecond)
	}
	p.notices <- notice{"Much too late.", time.Now().Add(-2 * noticeLife), nil}
	p.speakUp(plan{Say: "Call the\ndentist."})
	m, _ := nextVoice(t, c)
	id, _ := m["session_id"].(string)
	if m["type"] != "notice" || m["answer"] != "Call the dentist." || !turnPattern.MatchString(id) {
		t.Fatal(m)
	}
	if m, sound := nextVoice(t, c); m["type"] != "tts_end" || m["session_id"] != id || sound == 0 {
		t.Error(m, sound)
	}
	if said := <-speech.said; said != "Call the dentist." {
		t.Errorf("said %q", said)
	}
	// A Voice from before reminders isn't sent any.
	q := newPanel(panelConfig{})
	dialVoice(t, q, speech, "text", "tts")
	time.Sleep(50 * time.Millisecond)
	if q.canSpeakUp.Load() {
		t.Error("an older Voice would drop the connection")
	}
}

func TestLineBeforeASlowAnswer(t *testing.T) {
	speech := heardSpeech{make(chan string, 4)}
	for _, adds := range []bool{true, false} {
		capabilities := []string{"text", "tts"}
		if adds {
			capabilities = append(capabilities, "listen")
		}
		up := websocket.Upgrader{}
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			c, err := up.Upgrade(w, r, nil)
			if err != nil {
				return
			}
			defer c.Close()
			_, hello, _ := c.ReadMessage()
			serveText(c, hello, speech, listener{reset: func() {}, watch: func(string, bool) {}, ask: func(_ context.Context, q spokenAsk) (string, bool, error) {
				if (q.wait != nil) != adds {
					t.Error("offered a line to an older Voice, or not to a new one")
				}
				if q.wait != nil {
					q.wait("Let me look that up.")
				}
				return "It rained.", false, nil
			}})
		}))
		c, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(server.URL, "http"), nil)
		if err != nil {
			t.Fatal(err)
		}
		c.SetReadDeadline(time.Now().Add(10 * time.Second))
		c.WriteJSON(map[string]any{"type": "hello", "version": 1, "capabilities": capabilities})
		nextVoice(t, c)
		id := strings.Repeat("a", 32)
		c.WriteJSON(chatEvent{Type: "ask", ID: id, Reason: "wake_word", Text: "Did it rain?"})
		want := []string{"done", "tts_end"}
		if adds {
			want = []string{"wait", "tts_end", "done", "tts_end"}
		}
		for i, kind := range want {
			m, sound := nextVoice(t, c)
			if m["type"] != kind || m["session_id"] != id || (sound > 0) != (kind == "tts_end") {
				t.Errorf("%d: %v with %d bytes, not %s", i, m, sound, kind)
			}
		}
		for range len(want) / 2 {
			<-speech.said
		}
		c.Close()
		server.Close()
	}
}

func TestHomeDoor(t *testing.T) {
	var state atomic.Value
	state.Store("unavailable")
	ha := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/states/binary_sensor.apartment_door" {
			t.Error(r.URL.Path)
		}
		json.NewEncoder(w).Encode(map[string]any{"entity_id": "binary_sensor.apartment_door", "state": state.Load()})
	}))
	defer ha.Close()
	h := &homeDoor{home: &homeAssistant{base: ha.URL, token: "x", client: ha.Client()}, id: "binary_sensor.apartment_door"}
	read := func(s string) door {
		state.Store(s)
		h.read(context.Background())
		return h.door()
	}
	if read("unavailable"); h.ready() {
		t.Error("made up a state")
	}
	if d := read("on"); !h.ready() || !d.Open {
		t.Error("missed it opening")
	}
	was := h.door()
	if d := read("unavailable"); d != was {
		t.Error("a restart looks like somebody at the door")
	}
	if d := read("on"); d != was {
		t.Error("the same state counted as a change")
	}
	if read("off").Open {
		t.Error("still open")
	}
}

func TestButtonWakesVoice(t *testing.T) {
	p := newPanel(panelConfig{})
	press := func(origin string) int {
		r := httptest.NewRequest("POST", "http://venus.test/api/wake", strings.NewReader("{}"))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Origin", origin)
		w := httptest.NewRecorder()
		p.wake(w, r, nil)
		return w.Code
	}
	if got := press("http://venus.test"); got != http.StatusConflict {
		t.Error("nothing listens, but it said", got)
	}
	c := dialVoice(t, p, heardSpeech{make(chan string, 4)}, "text", "tts", "listen")
	for i := 0; i < 200; i++ {
		if v, _ := p.hub.snapshot(); v.State == voiceIdle {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if got := press("http://elsewhere.test"); got != http.StatusForbidden {
		t.Error("another site can open the microphone:", got)
	}
	if got := press("http://venus.test"); got != http.StatusOK {
		t.Error(got)
	}
	if m, _ := nextVoice(t, c); m["type"] != "wake" {
		t.Error(m)
	}
	p.hub.setVoice(voiceSpeaking, false)
	if got := press("http://venus.test"); got != http.StatusConflict {
		t.Error("woke while she talks:", got)
	}
}
