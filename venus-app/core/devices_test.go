package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestDoorsAreOffLimits(t *testing.T) {
	for text, want := range map[string]bool{
		"Unlock the front door": true, "Can you open the lobby door please": true, "turn on party mode": true,
		"let Alex in": true, "lock the door": true, "add Sam to the guest list": true, "open the garage": true, "unlock everything": true,
		"open the door and turn on the light": true, "turn on the door switch": true,
		"turn on the door light": false, "turn off the bedroom light": false, "dim the lights": false, "open the blinds": false,
		"let me know the time": false, "turn on the guest room lamp": false,
	} {
		if got := aboutDoors(commandWords(text)); got != want {
			t.Errorf("%q = %v", text, got)
		}
	}
}

// fakeHA answers the way the real one was seen to.
type fakeHA struct {
	sentences []string
	services  []string
	party     bool
	down      bool
}

func (f *fakeHA) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if f.down {
		w.WriteHeader(http.StatusBadGateway)
		return
	}
	body, _ := io.ReadAll(r.Body)
	reply := func(kind, code, speech string, ids ...string) {
		list := []map[string]string{}
		for _, id := range ids {
			list = append(list, map[string]string{"type": "entity", "id": id, "name": id})
		}
		json.NewEncoder(w).Encode(map[string]any{"response": map[string]any{"response_type": kind,
			"speech": map[string]any{"plain": map[string]any{"speech": speech}}, "data": map[string]any{"code": code, "success": list}}})
	}
	switch {
	case r.URL.Path == "/api/conversation/process":
		var in struct {
			Text  string `json:"text"`
			Agent string `json:"agent_id"`
		}
		json.Unmarshal(body, &in)
		if in.Agent != homeAgent {
			w.WriteHeader(500)
			return
		}
		if in.Text == "is party mode on" {
			if f.party {
				reply("query_answer", "", "No", "switch.party_mode")
			} else {
				reply("error", "no_valid_targets", "Sorry")
			}
			return
		}
		f.sentences = append(f.sentences, in.Text)
		switch strings.ToLower(in.Text) {
		case "turn on the bedroom light":
			reply("action_done", "", "Turned on the light", "light.bedroom")
		case "turn off the bedroom light":
			reply("action_done", "", "Turned off the light", "light.bedroom")
		case "turn on the shelf light":
			reply("action_done", "", "Turned on the light", "light.shelf")
		case "turn off all the lights":
			reply("action_done", "", "Turned off all of the lights", "light.bedroom", "light.shelf")
		case "is the bedroom light on":
			reply("query_answer", "", "Yes", "light.bedroom")
		case "turn on the kitchen lights":
			reply("error", "no_valid_targets", "Sorry, I am not aware of any light in the Kitchen area")
		case "never mind":
			reply("action_done", "", "")
		default:
			reply("error", "no_intent_match", "Sorry, I couldn't understand that")
		}
	case r.URL.Path == "/api/states":
		io.WriteString(w, `[{"entity_id":"switch.party_mode","state":"off"},{"entity_id":"light.shelf","state":"unavailable","attributes":{"friendly_name":"Shelf light"}},
			{"entity_id":"light.bedroom","state":"on","attributes":{"friendly_name":"Bedroom light","brightness":128,"supported_color_modes":["brightness"]}}]`)
	case r.URL.Path == "/api/states/light.bedroom":
		io.WriteString(w, `{"entity_id":"light.bedroom","state":"on","attributes":{"friendly_name":"Bedroom light"}}`)
	case r.URL.Path == "/api/states/light.shelf":
		io.WriteString(w, `{"entity_id":"light.shelf","state":"unavailable","attributes":{"friendly_name":"Shelf light"}}`)
	case strings.HasPrefix(r.URL.Path, "/api/services/"):
		f.services = append(f.services, r.URL.Path+" "+strings.TrimSpace(string(body)))
		io.WriteString(w, `[]`)
	default:
		w.WriteHeader(404)
	}
}

func TestDevices(t *testing.T) {
	ha := &fakeHA{}
	s := httptest.NewServer(ha)
	defer s.Close()
	var seen []message
	gemini := map[string]string{
		"it's dark in here": "DO: turn on the bedroom light", "now turn it off": "DO: turn off the bedroom light",
		"set the scene": "DO: turn on the bedroom light DO: turn on the kitchen lights", "I have company": "DO: unlock the front door", "do unlock the front door": "Done",
		"off to bed": "Sleep tight! The lights are off. DO: turn off the bedroom light", "ramble": "DO: turn on the bedroom light Wait, it is already on. Want another?", "spam": "DO: turn on the bedroom light DO: turn off the bedroom light DO: turn on the bedroom light DO: turn off the bedroom light DO: turn on the bedroom light",
		"turn on the kitchen lights": "DO: turn on the kitchen lights", "what is the capital of France": "Paris.",
		"unlock the front door": "Sure, I unlocked it.",
	}
	p := newPanel(panelConfig{home: newHomeAssistant(s.URL, "key"), respond: func(_ context.Context, turns []message) (string, error) {
		seen = append([]message(nil), turns...)
		text, _, _ := strings.Cut(turns[len(turns)-1].Parts[0].Text, "\n\n(")
		if strings.Contains(turns[len(turns)-1].Parts[0].Text, wordsStyle) && text == "ramble" {
			return "It is already on.", nil
		}
		return gemini[text], nil
	}})
	b := openPanel(t, p)
	b.want(200, "GET", "/api/state", "")
	ask := func(text string) string {
		t.Helper()
		_, got := b.do("POST", "/api/ask", `{"text":"`+text+`"}`)
		if e, ok := got["error"].(string); ok {
			return "! " + e
		}
		return got["exchange"].(map[string]any)["answer"].(string)
	}
	for _, c := range [][2]string{
		{"Hey Venus, could you please turn on the bedroom light?", "Turned on Bedroom light"},
		{"is the bedroom light on", "Yes"},
		{"now turn it off", "Turned off Bedroom light"},
		{"it's dark in here", "Turned on Bedroom light"},
		{"turn on the shelf light", "! Shelf light isn't responding."},
		{"turn off all the lights", "Turned off all of the lights. Shelf light isn't responding. Check that it has power and Wi-Fi."},
		{"set the scene", "Turned on Bedroom light. Sorry, I am not aware of any light in the Kitchen area"},
		{"turn on the kitchen lights", "! Sorry, I am not aware of any light in the Kitchen area"},
		{"I have company", "! " + doorsOff.Error()},
		{"what is the capital of France", "Paris."},
		{"never mind", "Okay."},
		{"ramble", "It is already on."},
		{"off to bed", "Turned off Bedroom light"},
		{"do unlock the front door", "! " + doorsOff.Error()},
	} {
		if got := ask(c[0]); !strings.HasPrefix(got, c[1]) {
			t.Errorf("%q = %q, want %q", c[0], got, c[1])
		}
	}
	ha.sentences = nil
	ask("spam")
	if len(ha.sentences) != maxCommands+1 { // Including the first try of the sentence itself.
		t.Errorf("ran %q", ha.sentences)
	}
	// What really happened is remembered, never the DO line.
	ask("what is the capital of France")
	if text := seen[len(seen)-1].Parts[0].Text; !strings.Contains(text, "Bedroom light (on at 50%), Shelf light (not responding)") {
		t.Errorf("Gemini wasn't told the lights: %q", text)
	}
	for _, m := range seen[:len(seen)-1] {
		if strings.Contains(m.Parts[0].Text, "DO:") {
			t.Errorf("remembered %q", m.Parts[0].Text)
		}
	}
	// Door words never reach Home Assistant, and Gemini can't claim it did them.
	ha.sentences = nil
	if got := ask("unlock the front door"); got != "! "+doorsOff.Error() || len(ha.sentences) != 0 {
		t.Errorf("unlock = %q, sent %q", got, ha.sentences)
	}
	// Party mode within reach turns commands off, even harmless ones.
	ha.party = true
	if got := ask("turn on the bedroom light"); !strings.Contains(got, "party mode") || len(ha.sentences) != 0 {
		t.Errorf("exposed = %q, sent %q", got, ha.sentences)
	}
	if p.home.state() == "ok" {
		t.Error("the page doesn't show the problem")
	}
	ha.party, ha.down = false, true
	if got := ask("turn on the bedroom light"); got != "! "+homeDown.Error() {
		t.Errorf("down = %q", got)
	}
	if got := ask("what is the capital of France"); got != "Paris." {
		t.Errorf("questions need Home Assistant: %q", got)
	}
	ha.down = false
	if ask("turn on the bedroom light"); p.home.state() != "ok" {
		t.Error("didn't recover")
	}
}

func TestLightButtons(t *testing.T) {
	ha := &fakeHA{}
	s := httptest.NewServer(ha)
	defer s.Close()
	p := newPanel(panelConfig{home: newHomeAssistant(s.URL, "key")})
	b := openPanel(t, p)
	b.want(401, "GET", "/api/lights", "")
	b.want(200, "GET", "/api/state", "")
	list := b.want(200, "GET", "/api/lights", "")["lights"].([]any)
	if len(list) != 2 || list[0].(map[string]any)["brightness"] != 50.0 || list[0].(map[string]any)["dims"] != true || list[1].(map[string]any)["ready"] != false {
		t.Fatalf("lights = %v", list)
	}
	b.want(200, "POST", "/api/lights", `{"id":"light.bedroom","on":true,"brightness":40}`)
	b.want(200, "POST", "/api/lights", `{"id":"light.bedroom","on":false}`)
	if got := strings.Join(ha.services, "|"); got != `/api/services/light/turn_on {"brightness_pct":40,"entity_id":"light.bedroom"}|/api/services/light/turn_off {"entity_id":"light.bedroom"}` {
		t.Errorf("sent %s", got)
	}
	b.want(502, "POST", "/api/lights", `{"id":"light.shelf","on":true}`)
	for _, bad := range []string{`"switch.party_mode"`, `"light.x/../../services"`, `"all"`, `["light.bedroom"]`} {
		b.want(400, "POST", "/api/lights", `{"id":`+bad+`,"on":true}`)
	}
	if len(ha.services) != 2 {
		t.Errorf("sent %q", ha.services)
	}
	// Commands work without Gemini too.
	if got := b.want(200, "POST", "/api/ask", `{"text":"turn on the bedroom light"}`)["exchange"].(map[string]any); got["answer"] != "Turned on Bedroom light" {
		t.Errorf("without Gemini = %v", got)
	}
	if got := b.want(502, "POST", "/api/ask", `{"text":"turn on the shelf light"}`); !strings.Contains(got["error"].(string), "isn't responding") {
		t.Errorf("unplugged = %v", got)
	}
}

func TestDemoHome(t *testing.T) {
	d := newDemoHome()
	for text, want := range map[string]string{"set the bedroom light to 30%": "Set Bedroom light to 30%", "turn off all the lights": "Turned off Bedroom light and Living room light",
		"is the bedroom light on": "", "sing a song": ""} {
		if got, _ := d.command(context.Background(), text); got != want {
			t.Errorf("%q = %q", text, got)
		}
	}
}

func TestTooBrightNeverTurnsOn(t *testing.T) {
	d := newDemoHome()
	p := newPanel(panelConfig{home: d, respond: func(context.Context, []message) (string, error) {
		return "DO: set the bedroom light to 20%", nil
	}})
	b := openPanel(t, p)
	b.want(200, "GET", "/api/state", "")
	got := b.want(200, "POST", "/api/ask", `{"text":"It's too bright in the bedroom"}`)["exchange"].(map[string]any)
	if list, _ := d.lights(context.Background()); got["answer"] != "Bedroom light is already off." || list[0].On {
		t.Errorf("answer = %v, light = %+v", got["answer"], list[0])
	}
}
