package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestCarriesOn(t *testing.T) {
	for _, c := range []struct{ first, second, want string }{
		{"What's the weather?", "in San Francisco.", carryJoin}, {"Set a timer.", "for ten minutes", carryJoin}, {"What's the weather?", "Tomorrow.", carryJoin}, {"Turn on the lights.", "at 50 percent", carryJoin},
		{"Turn on light 1.", "and turn off light 2", carryAlso}, {"Turn off the lights.", "and then open Netflix", carryAlso}, {"Why is the sky blue?", "and pause the music", carryAlso}, {"Why is the sky blue?", "turn off the lights", carryAlso}, {"Why is the sky blue?", "did you turn off the lights?", carryAsk}, {"Turn off the lights.", "and set a timer for 5 minutes", carryAlso},
		{"Turn off the lights.", "Please.", carryNo}, {"Turn off the lights.", "Thank you.", carryNo}, {"What's the weather?", "Hey mom, are you coming?", carryNo}, {"What's the weather?", "Babe, where are my keys?", carryNo},
		{"Turn off the lights.", "and then she left", carryAsk}, {"What's the weather?", "for your trip", carryAsk}, {"Add milk.", "eggs", carryAsk}, {"What's the weather?", "in case he comes over later tonight", carryAsk},
		{"Turn off the lights.", "and put the dog out", carryAsk}, {"Turn on the lights.", "no wait, turn them off", carryAsk}, {"What's the weather?", "", carryNo},
	} {
		if got := carriesOn(c.first, c.second); got != c.want {
			t.Errorf("%q + %q = %q, want %q", c.first, c.second, got, c.want)
		}
	}
}

func TestCarryOn(t *testing.T) {
	reply, asked := "JOIN", ""
	var fails error
	p := newPanel(panelConfig{respond: func(_ context.Context, m []message) (string, error) {
		asked = m[0].Parts[0].Text
		return reply, fails
	}})
	over := false
	check := func(first, second, what, text string) {
		t.Helper()
		if w, s := p.carryOn(context.Background(), first, second, over); w != what || s != text {
			t.Errorf("%q + %q = %q %q", first, second, w, s)
		}
	}
	check("Add milk.", "eggs and bread", carryJoin, "Add milk eggs and bread")
	if !strings.Contains(asked, "“eggs and bread”") {
		t.Errorf("asked %q", asked)
	}
	reply = "ALSO."
	check("Turn off the lights.", "and tell me a joke", carryAlso, "tell me a joke")
	reply = "JOIN"
	check("What is the capital of Peru?", "and how many people live there?", carryAlso, "how many people live there?")
	for text, want := range map[string]bool{"turn off the light": true, "turn on the TV": true, "how many people live there?": false, "turn off": false} {
		if justDone(text) != want {
			t.Errorf("%q: done at once is %v", text, !want)
		}
	}
	for answer, want := range map[string]string{"The TV is on.": "And the TV is on.", "Turned on all the lights": "And turned on all the lights", "Okay, I'll do that.": "Okay, I'll do that."} {
		if got := andAlso(answer); got != want {
			t.Errorf("%q became %q", answer, got)
		}
	}
	over, asked = true, "" // While Venus talks, it has to sound added.
	check("What is the capital of Peru?", "we should order pizza", carryNo, "")
	if asked != "" {
		t.Errorf("asked %q", asked)
	}
	check("Turn on the lights.", "turn on the TV", carryAlso, "turn on the TV")
	check("What is the capital of Peru?", "and how many people live there?", carryAlso, "how many people live there?")
	reply = "NO"
	check("Turn on the lights.", "on the table", carryNo, "")
	over = false
	for _, reply = range []string{"NO", "JOIN, because it fits", ""} {
		check("Add milk.", "the dog is hungry", carryNo, "")
	}
	reply, fails = "JOIN", errors.New("down")
	check("Add milk.", "the dog is hungry", carryNo, "")
}

// Carrying on must not leave the first part's timer, reminder or volume behind.
func TestTakeBack(t *testing.T) {
	room, music, tv := newVirtualHome(), newPretendPlayer(), newPretendTV()
	p := newPanel(panelConfig{wall: &demoWall{}, home: room, room: room, player: music, tv: tv, respond: func(context.Context, []message) (string, error) { return "Okay.", nil }})
	b := openPanel(t, p)
	b.want(200, "GET", "/api/state", "")
	ask := func(text, first string) {
		t.Helper()
		body, _ := json.Marshal(map[string]any{"text": text, "spoken": true, "first": first})
		b.want(200, "POST", "/api/ask", string(body))
	}
	ask("play some jazz", "")
	ask("set a timer for 10 minutes", "")
	kept := p.timers.snapshot()[0]
	ask("set a timer for 5 minutes", "")
	ask("set a timer for 5 minutes and 30 seconds", "set a timer for 5 minutes")
	list := p.timers.snapshot()
	if len(list) != 2 || list[1].ID != kept.ID || !list[1].End.Equal(kept.End) || time.Until(list[0].End) < 5*time.Minute+20*time.Second {
		t.Errorf("timers = %+v", list)
	}
	said := len(p.chat.exchanges)
	ask("remind me in 20 minutes to call mom", "")
	ask("remind me in 20 minutes to call mom and dad", "remind me in 20 minutes to call mom")
	if list := p.plans.snapshot(); len(list) != 1 || !strings.Contains(list[0].Text, "dad") || len(p.chat.exchanges) != said+1 {
		t.Errorf("plans = %+v, %d exchanges", list, len(p.chat.exchanges)-said)
	}
	before := music.now().Volume
	ask("turn the music up", "")
	ask("turn the music up by 5", "turn the music up")
	if got := music.now().Volume; got != before+5 {
		t.Errorf("volume went from %d to %d", before, got)
	}
	ask("turn on the lights", "")
	ask("turn off the lights", "")
	ask("turn off the lights except light 2", "turn off the lights")
	if l, _ := room.lights(context.Background()); !l[1].On {
		t.Error("light 2 wasn't put back")
	}
	// Another request in between means there is nothing to take back.
	ask("set a timer for 7 minutes", "")
	ask("what time is it", "")
	n := len(p.timers.snapshot())
	ask("tell me a joke please", "set a timer for 7 minutes")
	if len(p.timers.snapshot()) != n {
		t.Error("took back an older request")
	}
}

func TestTimersBack(t *testing.T) {
	ts := &timers{done: func(string) {}}
	a, _ := ts.set("rice", time.Hour)
	b, _ := ts.set("tea", time.Hour)
	before := ts.snapshot()
	ts.add(a.ID, time.Hour)
	ts.remove(b.ID)
	ts.set("eggs", time.Hour)
	ts.back(before)
	after := ts.snapshot()
	if len(after) != 2 || !after[0].End.Equal(before[0].End) || !after[1].End.Equal(before[1].End) {
		t.Errorf("%+v, want %+v", after, before)
	}
}

func TestWhisperServer(t *testing.T) {
	up, asked := true, 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked++
		f, _, err := r.FormFile("file")
		if err != nil || r.FormValue("response_format") != "text" {
			t.Errorf("form = %v", err)
			return
		}
		head := make([]byte, 4)
		if f.Read(head); string(head) != "RIFF" {
			t.Errorf("sent %q", head)
		}
		if !up {
			w.Write([]byte(`{"error":"no"}`))
			return
		}
		w.Write([]byte(" Turn on\n the lights.\n"))
	}))
	defer srv.Close()
	s := &whisperServer{url: srv.URL, failed: time.Now()}
	hear := s.or(func(context.Context, []byte) (string, error) { return "once", nil })
	for _, c := range []struct {
		up   bool
		size int
		want string
	}{{true, 32000, "Turn on the lights."}, {true, shortSpeech, "once"}, {false, 32000, "once"}} {
		up = c.up
		if got, err := hear(context.Background(), make([]byte, c.size)); err != nil || got != c.want {
			t.Errorf("%+v = %q, %v", c, got, err)
		}
	}
	if asked != 2 {
		t.Errorf("asked %d times", asked)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := hear(ctx, make([]byte, 32000)); err == nil {
		t.Error("a stopped request wasn't stopped")
	}
}
