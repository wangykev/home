package main

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestVirtualColors(t *testing.T) {
	ctx := context.Background()
	for text, want := range map[string]string{
		"turn the lights blue":                      "Set all the living room lights to blue|blue blue blue blue",
		"set the lights in the living room to blue": "Set all the living room lights to blue|blue blue blue blue",
		"make light 2 red":                          "Set Living room light 2 to red|- red - -",
		"change the color of light 1 to purple":     "Set Living room light 1 to purple|purple - - -",
		"set light 3 to green at 40%":               "Set Living room light 3 to green at 40%|- - green -",
		"turn on the lights and turn them pink":     "|- - - -",
		"set light 1 to blue and light 2 to red":    "|- - - -",
		"turn off the blue light":                   "|- - - -",
		"turn on the blue light":                    "|- - - -",
		"make the bedroom blue":                     "|- - - -",
		"make the lights black":                     "|- - - -",
		"make light to red":                         "Set Living room light 2 to red|- red - -",
		"make light too red":                        "Set Living room light 2 to red|- red - -",
		"turn light for green":                      "Set Living room light 4 to green|- - - green",
		"set light to to blue":                      "Set Living room light 2 to blue|- blue - -",
		"turn the lights to blue":                   "Set all the living room lights to blue|blue blue blue blue",
		"set the light to blue":                     "Set all the living room lights to blue|blue blue blue blue",
		"blue":                                      "|- - - -",
	} {
		v := newVirtualHome()
		said, _ := v.command(ctx, text)
		list, _ := v.lights(ctx)
		var got []string
		for _, l := range list {
			if l.On {
				got = append(got, colorName(l.Color))
			} else {
				got = append(got, "-")
			}
		}
		if g := said + "|" + strings.Join(got, " "); g != want {
			t.Errorf("%q = %q, want %q", text, g, want)
		}
	}
	v := newVirtualHome()
	v.command(ctx, "turn light 1 blue")
	v.command(ctx, "turn off light 1")
	v.command(ctx, "turn on light 1")
	if got, _ := v.command(ctx, "what color is light 1"); got != "On: Living room light 1, blue at 100%." {
		t.Errorf("after off and on: %q", got) // LEDs remember.
	}
	v.command(ctx, "set light 1 to white")
	if list, _ := v.lights(ctx); list[0].Color != "" {
		t.Errorf("white = %q", list[0].Color)
	}
}

func TestShortLightReplies(t *testing.T) {
	ctx, v := context.Background(), newVirtualHome()
	v.command(ctx, "turn the lights red")
	if got, _ := v.command(ctx, "what color are the lights"); got != "All the living room lights are red at 100%." {
		t.Errorf("said %q", got)
	}
	p := newPanel(panelConfig{home: v, room: v, respond: func(context.Context, []message) (string, error) {
		return "DO: set the lights in the living room to red DO: set all the living room lights to 30% DO: set light 2 to 50%", nil
	}})
	x := exchange{Question: "make it cozy"}
	if err := p.carryOut(ctx, &x); err != nil || x.Answer != "Set all the living room lights to red at 30%. Set Living room light 2 to 50%" {
		t.Errorf("said %q, %v", x.Answer, err)
	}
}

func TestJoinLight(t *testing.T) {
	for _, c := range [][3]string{{"Set A to red", "Set A to 30%", "Set A to red at 30%"}, {"Set A to 30%", "Set A to red", "Set A to red at 30%"},
		{"Set A to red", "Set B to 30%", ""}, {"Set A to red", "Set A to blue", ""}, {"Set A to 20%", "Set A to 30%", ""}, {"Turned on A", "Set A to 30%", ""}} {
		if got, _ := joinLight(c[0], c[1]); got != c[2] {
			t.Errorf("%q + %q = %q", c[0], c[1], got)
		}
	}
}

func TestColorNames(t *testing.T) {
	for _, name := range strings.Fields("white red orange yellow green blue purple pink turquoise") {
		if got := colorName(colorOf(name)); got != name || !strings.Contains(colorNames, name) {
			t.Errorf("%s = %s", name, got)
		}
	}
	for hex, want := range map[string]string{"#FFF4E5": "white", "#FF00FF": "purple", "#49FFED": "turquoise", "#FFA500": "orange", "": "white", "red": "white"} {
		if got := colorName(hex); got != want {
			t.Errorf("%s = %s, want %s", hex, got, want)
		}
	}
}

func TestHomeAssistantColors(t *testing.T) {
	var sent string
	state := `{"entity_id":"light.strip","state":"on","attributes":{"friendly_name":"Strip","brightness":255,"supported_color_modes":["color_temp","hs"],"color_mode":"hs","rgb_color":[0,0,255]}}`
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/api/states":
			io.WriteString(w, "["+state+"]")
		case strings.HasPrefix(r.URL.Path, "/api/states/"):
			io.WriteString(w, state)
		case r.URL.Path == "/api/conversation/process":
			io.WriteString(w, `{"response":{"response_type":"action_done","speech":{"plain":{"speech":"Color set"}},"data":{"success":[{"type":"entity","id":"light.strip"}]}}}`)
		default:
			body, _ := io.ReadAll(r.Body)
			sent = r.URL.Path + " " + strings.TrimSpace(string(body))
			io.WriteString(w, "[]")
		}
	}))
	defer s.Close()
	ctx, h := context.Background(), newHomeAssistant(s.URL, "key")
	list, err := h.lights(ctx)
	if err != nil || len(list) != 1 || !list[0].Colors || list[0].Color != "#0000FF" {
		t.Fatalf("lights = %+v, %v", list, err)
	}
	if style := styleWith(list); !strings.Contains(style, "Strip (on at 100%, blue now, any color)") || !strings.Contains(style, colorStyle) {
		t.Errorf("style = %q", style)
	}
	if style := styleWith([]light{{Name: "Desk", Ready: true}}); !strings.Contains(style, noColorStyle) {
		t.Errorf("style = %q", style)
	}
	if err := h.setLight(ctx, "light.strip", change{On: true, Color: "#FF0000"}); err != nil || sent != `/api/services/light/turn_on {"entity_id":"light.strip","rgb_color":[255,0,0]}` {
		t.Errorf("sent %q, %v", sent, err)
	}
	if said, err := h.command(ctx, "set the strip to blue"); err != nil || said != "Set Strip to blue" {
		t.Errorf("said %q, %v", said, err)
	}
}

func TestChangeColorOnThePage(t *testing.T) {
	b, _ := virtualFor(t, nil)
	b.want(200, "GET", "/api/state", "")
	got := b.want(200, "POST", "/api/lights", `{"id":"light.living_room_1","on":true,"color":"#0000FF"}`)
	if l := got["lights"].([]any)[0].(map[string]any); l["color"] != "#0000FF" || l["on"] != true {
		t.Errorf("light = %v", l)
	}
	b.want(400, "POST", "/api/lights", `{"id":"light.living_room_1","on":true,"color":"blue"}`)
}
