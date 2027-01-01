package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestForMommy(t *testing.T) {
	for text, want := range map[string]string{
		"Mommy, what's the weather?":            "what's the weather?",
		"Hey Venus, mommy, turn on the lights.": "turn on the lights.",
		"hey venus mommy":                       "",
		"Tell me a joke in mommy voice.":        "Tell me a joke",
		"In your mommy voice, tell me a joke":   "tell me a joke",
		"When Derek comes home, welcome him and call him a good boy with mommy voice":       "When Derek comes home, welcome him and call him a good boy",
		"When Derek comes home, in a mommy voice, welcome him":                              "When Derek comes home, welcome him",
		"Hey Venus, mommy, when Derek gets home say welcome back in mommy's voice, please.": "when Derek gets home say welcome back please.",
	} {
		if got, yes := forMommy(text); !yes || got != want {
			t.Errorf("%q = %q, %v", text, got, yes)
		}
	}
	for _, text := range []string{"What's a good gift for mommy?", "Call my mommy", "When is Mommy's birthday?", "Mommy's birthday is when?", "", "Hey Venus", "venus venus"} {
		if got, yes := forMommy(text); yes || got != text {
			t.Errorf("%q = %q", text, got)
		}
	}
}

// fixedVoice and slowVoice are in other tests.
func mommyPanel(respond responder) *panel {
	p := planPanel(respond)
	p.mommy = &slowVoice{pcm: []byte("mommy!")}
	p.mouth = &slowVoice{pcm: []byte("usual!")}
	return p
}

func TestMommyMode(t *testing.T) {
	var asked []string
	p := mommyPanel(func(_ context.Context, turns []message) (string, error) {
		asked = append(asked, turns[len(turns)-1].text())
		return "Canberra.", nil
	})
	for _, c := range []struct{ text, voice, answer string }{
		{"What's the capital of Australia?", "", "Canberra."},
		{"Mommy, what's the capital of Australia?", mommy, "Canberra."},
		{"And what's the capital of Australia?", "", "Canberra."}, // Only that one answer.
		{"Is mommy mode on?", "", "No, mommy mode is off."},
		{"Mommy mode off.", "", "Mommy mode is off."},
		{"Hey Venus, mommy mode on.", mommy, "Mommy's here."},
		{"What's the capital of Australia?", mommy, "Canberra."},
		{"Are you in mommy mode?", mommy, "Yes, mommy mode is on."},
		{"Turn off mommy mode, please.", "", "Mommy mode is off."},
		{"What's the capital of Australia?", "", "Canberra."},
		{"Turn mommy mode on", mommy, "Mommy's here."},
		{"Mommy mode off", "", "Mommy mode is off."},
		{"Mommy?", mommy, "Yes?"},
	} {
		if x := say(t, p, c.text); x.Voice != c.voice || x.Answer != c.answer {
			t.Errorf("%q = %q as %q", c.text, x.Answer, x.Voice)
		}
	}
	for _, a := range asked {
		if strings.Contains(strings.ToLower(a), "mommy") {
			t.Errorf("Gemini was told %q", a)
		}
	}
	p.mommy = nil
	if x := say(t, p, "mommy mode on"); x.Voice != "" || !strings.Contains(x.Answer, "Fish Audio key") || p.mommyMode.Load() {
		t.Errorf("without a key = %+v", x)
	}
	if x := say(t, p, "Mommy, what's the capital of Australia?"); x.Voice != "" || x.Answer != "Canberra." {
		t.Errorf("without a key = %+v", x)
	}
}

func TestSayAsMommy(t *testing.T) {
	p := mommyPanel(nil)
	mux := http.NewServeMux()
	p.mount(mux)
	for voice, want := range map[string]string{"": "usual!", "mommy": "mommy!", "other": "usual!"} {
		body, _ := json.Marshal(map[string]string{"text": "Hi.", "voice": voice})
		r := httptest.NewRequest("POST", "http://127.0.0.1:8090/api/say", strings.NewReader(string(body)))
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		p.sayAloud(w, r, nil)
		if w.Body.String() != want {
			t.Errorf("%q said %q (%d)", voice, w.Body.String(), w.Code)
		}
	}
	// The Pi hears each answer in the voice it was asked for.
	v := &turnVoice{p, p.mouth}
	hear := func() string {
		a, err := v.Synthesize(context.Background(), "Hi.")
		if err != nil {
			return err.Error()
		}
		b, _ := io.ReadAll(a)
		return string(b)
	}
	for text, want := range map[string]string{"Mommy, turn on light 1": "mommy!", "Turn off light 1": "usual!"} {
		if p.askAloud(context.Background(), spokenAsk{text: text}); hear() != want {
			t.Errorf("%q in the wrong voice", text)
		}
	}
}

func TestWhenSomebodyComesIn(t *testing.T) {
	for text, want := range map[string]string{
		"When Derek comes home, welcome him and call him a good boy":  "Derek|welcome him and call him a good boy|true",
		"when derek gets home tell him he's a good boy":               "Derek|tell him he's a good boy|true",
		"Welcome Derek and call him a good boy when Derek comes home": "Derek|Welcome Derek and call him a good boy|true",
		"As soon as Derek walks in, call Derek a good boy":            "Derek|call Derek a good boy|true",
		"When Derek is back say welcome home handsome":                "Derek|say welcome home handsome|true",
		"When my mom arrives, greet her":                              "my mom|greet her|true",
		"When he comes home, welcome him":                             "them|welcome him|true",
		"When Derek comes home, turn on the lights":                   "Derek|turn on the lights|false",
		"When Derek comes home, tell me":                              "Derek|tell me|false",
		"When the timer is done, call me a good boy":                  "|call me a good boy|true",
		"When I get home, turn on the lights":                         "|turn on the lights|false",
		"When the pizza arrives, tell me":                             "||false",
		"When everyone gets home, turn on the lights":                 "||false",
		"When does Derek get home?":                                   "||false",
		"When Derek comes home, what should we eat?":                  "||false",
		"Call my mom when Derek comes home":                           "||false",
	} {
		do, e, _ := whenAsked(text)
		got := e.who + "|" + do + "|" + map[bool]string{true: "true", false: "false"}[do != "" && greets(do, e.who)]
		if got != want {
			t.Errorf("%q = %q, want %q", text, got, want)
		}
	}
}

func TestWelcomeDerek(t *testing.T) {
	var asked string
	p := mommyPanel(func(_ context.Context, turns []message) (string, error) {
		asked = turns[len(turns)-1].text()
		return "“Welcome home, Derek. You're such a good boy.”", nil
	})
	p.comeUp(time.Now())
	x := say(t, p, "When Derek comes home, welcome him and call him a good boy with mommy voice.")
	if want := lobbyPlan("welcome Derek and call him a good boy", "Derek"); x.Answer != want || asked != "" {
		t.Errorf("confirmed %q after %q", x.Answer, asked)
	}
	if one := only(t, p); one.Voice != mommy || one.When != "when Derek comes in" {
		t.Errorf("plan = %+v", one)
	}
	said := func() (out []plan) {
		for _, x := range p.plans.snapshot() {
			if x.Done {
				out = append(out, x)
			}
		}
		return
	}
	p.comeUp(time.Now())
	if len(said()) != 0 {
		t.Error("said it before the door opened")
	}
	// Somebody else comes in first, and leaves the door open until Derek is downstairs.
	p.room.letIn("Kevin")
	p.room.setDoor(true)
	p.comeUp(time.Now())
	p.room.letIn("Derek")
	p.comeUp(time.Now())
	p.room.setDoor(false)
	p.comeUp(time.Now())
	time.Sleep(50 * time.Millisecond)
	if len(said()) != 0 {
		t.Error("took somebody else for Derek")
	}
	p.room.setDoor(true)
	p.comeUp(time.Now())
	wait(t, "the welcome", func() bool { return len(said()) == 1 })
	if one := said()[0]; one.Voice != mommy || one.Say != "Welcome home, Derek. You're such a good boy." {
		t.Errorf("said %+v", one)
	}
	if !strings.Contains(asked, "Derek has just come in.") || strings.Contains(asked, "mommy") {
		t.Errorf("Gemini was told %q", asked)
	}
	p.room.setDoor(false)
	p.comeUp(time.Now())
	p.room.setDoor(true)
	p.comeUp(time.Now())
	time.Sleep(50 * time.Millisecond)
	if len(said()) != 1 {
		t.Error("said it again")
	}

	// Gemini is down, and nobody asked for the other voice.
	p = mommyPanel(func(context.Context, []message) (string, error) { return "", unavailable })
	p.comeUp(time.Now())
	say(t, p, "when derek comes home welcome him")
	p.room.letIn("Derek")
	p.room.setDoor(true)
	p.comeUp(time.Now())
	wait(t, "a simple welcome", func() bool {
		return slices.ContainsFunc(p.plans.snapshot(), func(x plan) bool { return x.Done && x.Say == "Welcome home, Derek." && x.Voice == "" })
	})
}

func TestMommyForAWhile(t *testing.T) {
	p := mommyPanel(func(context.Context, []message) (string, error) { return "Canberra.", nil })
	for text, want := range map[string]string{
		"Hey Venus, turn on mommy mode for 10 minutes.": "Mommy's here for 10 minutes.",
		"mommy mode for half an hour":                   "Mommy's here for 30 minutes.",
		"Turn mommy mode on for an hour and a half":     "Mommy's here for 1 hour and 30 minutes.",
		"enable mommy mode for the next 2 hours":        "Mommy's here for 2 hours.",
		"turn on mommy mode for five minutes please":    "Mommy's here for 5 minutes.",
	} {
		if x := say(t, p, text); x.Answer != want || x.Voice != mommy {
			t.Errorf("%q = %q as %q", text, x.Answer, x.Voice)
		}
	}
	say(t, p, "turn on mommy mode for 10 minutes")
	if x := say(t, p, "Is mommy mode on?"); x.Answer != "Yes, for another 10 minutes." {
		t.Errorf("left = %q", x.Answer)
	}
	p.mommyEnds.Store(time.Now().UnixMilli() - 1)
	if x := say(t, p, "What's the capital of Australia?"); x.Voice != "" || p.mommyMode.Load() {
		t.Errorf("went on after its time: %+v", x)
	}
	say(t, p, "turn on mommy mode for 1 minute")
	if say(t, p, "mommy mode on"); p.mommyEnds.Load() != 0 {
		t.Error("the earlier end still counts")
	}
}

func TestFish(t *testing.T) {
	status, opened := 200, make(chan bool, 1)
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "GET" {
			if r.Header.Get("Authorization") != "" {
				t.Error("sent the key too early")
			}
			opened <- true
			return
		}
		var m map[string]any
		json.NewDecoder(r.Body).Decode(&m)
		if r.Header.Get("Authorization") != "Bearer k" || r.Header.Get("model") != fishModel || m["text"] != "[soft] Hi (you)." || m["reference_id"] != "v" ||
			m["format"] != "pcm" || m["sample_rate"] != 16000.0 || m["latency"] != "low" {
			t.Errorf("unexpected request %v %v", r.Header, m)
		}
		w.WriteHeader(status)
		io.WriteString(w, "abcd")
	}))
	defer s.Close()
	f := newFish("k", "v", "[soft] ")
	f.url = s.URL
	f.prepare()
	f.prepare() // Already on its way.
	<-opened
	a, err := f.Synthesize(context.Background(), "Hi [you].")
	if err != nil {
		t.Fatal(err)
	}
	if got, err := io.ReadAll(a); string(got) != "abcd" || err != nil {
		t.Errorf("%q, %v", got, err)
	}
	a.Close()
	select {
	case <-opened:
		t.Error("opened it twice")
	default:
	}
	for code, want := range map[int]error{401: fishRefused, 402: fishLimit, 429: fishLimit, 404: fishRefused, 500: fishFailed} {
		status = code
		if _, err := f.Synthesize(context.Background(), "Hi [you]."); !errors.Is(err, want) {
			t.Errorf("%d = %v", code, err)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := f.Synthesize(ctx, "Hi."); !errors.Is(err, context.Canceled) {
		t.Errorf("stopped = %v", err)
	}
}

func TestMommyBackup(t *testing.T) {
	eve, paid := &pocketSpeech{}, &slowVoice{pcm: []byte("paid")}
	gone := &slowVoice{err: fishRefused}
	if b, ok := withBackup(gone, &backedSpeech{first: paid, backup: eve}).(*backedSpeech); !ok || b.backup != eve || b.first != gone {
		t.Error("Eve isn't the backup")
	}
	for _, c := range []struct {
		first *slowVoice
		want  string
	}{{gone, "paid"}, {&slowVoice{pcm: []byte("mommy")}, "mommy"}} {
		a, err := withBackup(c.first, paid).Synthesize(context.Background(), "Hi.")
		if err != nil {
			t.Fatal(err)
		}
		if got, _ := io.ReadAll(a); string(got) != c.want {
			t.Errorf("%q, want %q", got, c.want)
		}
	}
}

// Mommy mode can be one of several requests, and works with the front door.
func TestMommyAndMore(t *testing.T) {
	p := mommyPanel(func(_ context.Context, turns []message) (string, error) { // It only splits them.
		if strings.Contains(turns[len(turns)-1].text(), "“Turn off mommy") {
			return "turn off mommy mode\nturn on the lights", nil
		}
		return "turn on mommy mode for 10 minutes\nturn the lights off", nil
	})
	for _, c := range []struct {
		say, voice string
		mode       bool
	}{
		{"Mommy, let everyone in for 4 hours.", mommy, false},
		{"Turn off party mode.", "", false},
		{"Turn on mommy mode and turn the lights off.", mommy, true},
		{"Turn on the lights and turn off mommy mode.", "", false},
		{"Turn on mommy mode for 10 minutes and turn the lights off.", mommy, true},
		{"Turn off mommy mode and turn on the lights.", "", false},
	} {
		x := exchange{Question: c.say}
		if err := p.answer(context.Background(), &x, "typed"); err != nil {
			t.Fatalf("%q: %v", c.say, err)
		}
		if x.Voice != c.voice || p.inMommyMode() != c.mode || x.Answer == "" {
			t.Errorf("%q: voice %q, mode %v, %q", c.say, x.Voice, p.inMommyMode(), x.Answer)
		}
	}
	if do, _, ok := whenAsked("turn the lights off when it is done when the 3 second timer is done"); !ok || do != "turn the lights off" {
		t.Errorf("%v %q", ok, do)
	}
}
