package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestVirtualLights(t *testing.T) {
	ctx := context.Background()
	for text, want := range map[string]string{
		"turn on the living room lights":         "Turned on all the living room lights|100 100 100 100",
		"turn on light 2":                        "Turned on Living room light 2|0 100 0 0",
		"turn on lights 1 and 3":                 "Turned on Living room light 1 and Living room light 3|100 0 100 0",
		"switch on the third light":              "Turned on Living room light 3|0 0 100 0",
		"set living room light 4 to 40%":         "Set Living room light 4 to 40%|0 0 0 40",
		"dim all 4 lights to 20 percent":         "Set all the living room lights to 20%|20 20 20 20",
		"turn on the bedroom light":              "|0 0 0 0",
		"turn on 2 lights":                       "|0 0 0 0",
		"turn on all the lights but light 2":     "|0 0 0 0",
		"turn light 1 on and light 2 off":        "|0 0 0 0",
		"turn on light 1 and set light 3 to 20%": "|0 0 0 0",
		"turn on light 7":                        "|0 0 0 0",
		"set a timer for 4 minutes":              "|0 0 0 0",
		"turn on light to":                       "Turned on Living room light 2|0 100 0 0",
		"set light to 40%":                       "Set all the living room lights to 40%|40 40 40 40",
		"go on":                                  "|0 0 0 0",
	} {
		v := newVirtualHome()
		said, err := v.command(ctx, text)
		if (err != nil) != (said == "") || err != nil && !errors.Is(err, homeNoMatch) {
			t.Errorf("%q: %q, %v", text, said, err)
		}
		list, _ := v.lights(ctx)
		got := said + "|" + levelsOf(list)
		if got != want {
			t.Errorf("%q = %q, want %q", text, got, want)
		}
	}
}

func levelsOf(list []light) string {
	var out []string
	for _, l := range list {
		out = append(out, strconv.Itoa(l.Brightness))
	}
	return strings.Join(out, " ")
}

func TestVirtualQuestions(t *testing.T) {
	ctx, v := context.Background(), newVirtualHome()
	v.command(ctx, "set light 2 to 30%")
	v.setDoor(true)
	for text, want := range map[string]string{
		"which lights are on":            "On: Living room light 2, white at 30%. The rest are off.",
		"is light 1 on":                  "Living room light 1 is off.",
		"is the door open":               "The apartment door is open",
		"did I leave the door open":      "The apartment door is open",
		"is the front door locked":       "I can't tell if it's locked",
		"did I lock the door":            "I can't tell if it's locked",
		"who opened the door":            "",
		"how many lights are on Mars":    "",
		"what is on the door at Harrods": "",
	} {
		got, _ := v.command(ctx, text)
		if got != want && (want == "" || !strings.HasPrefix(got, want)) {
			t.Errorf("%q = %q", text, got)
		}
	}
}

type fixedVoice struct {
	pcm []byte
	err error
}

func (f fixedVoice) Synthesize(context.Context, string) (io.ReadCloser, error) {
	return io.NopCloser(bytes.NewReader(f.pcm)), f.err
}

func virtualFor(t *testing.T, voice speechSynthesizer) (*browser, *panel) {
	room := newVirtualHome()
	p := newPanel(panelConfig{wall: &demoWall{}, home: room, room: room, mouth: voice,
		ears: func(_ context.Context, pcm []byte) (string, error) { return "turn on light 1", nil }})
	b := openPanel(t, p)
	return b, p
}

func TestVirtualRoom(t *testing.T) {
	b, _ := virtualFor(t, fixedVoice{pcm: []byte("abcdef")})
	if code, _ := b.do("POST", "/api/door", `{"open":true}`); code != 401 {
		t.Errorf("without a session = %d", code)
	}
	got := b.want(200, "GET", "/api/state", "")
	if got["virtual"] != true || got["ears"] != true || got["mouth"] != true {
		t.Errorf("state = %v", got)
	}
	audio := strings.Repeat("ab", minHeard)
	if got := b.want(200, "POST", "/api/hear", audio, "Content-Type", "audio/L16"); got["text"] != "turn on light 1" {
		t.Errorf("heard %v", got)
	}
	b.want(400, "POST", "/api/hear", "ab", "Content-Type", "audio/L16")
	b.want(400, "POST", "/api/hear", strings.Repeat("ab", maxAudio), "Content-Type", "audio/L16")
	b.want(415, "POST", "/api/hear", audio)
	b.want(403, "POST", "/api/hear", audio, "Content-Type", "audio/L16", "Origin", "http://elsewhere.test")
	b.want(403, "POST", "/api/say", `{"text":"hi"}`, "Origin", "http://elsewhere.test")

	res, err := b.http.Post(b.url+"/api/say", "application/json", strings.NewReader(`{"text":"hi"}`))
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if pcm, _ := io.ReadAll(res.Body); res.StatusCode != 200 || string(pcm) != "abcdef" {
		t.Errorf("speech = %d %q", res.StatusCode, pcm)
	}

	if got := b.want(200, "POST", "/api/door", `{"open":true}`); got["open"] != true {
		t.Errorf("door = %v", got)
	}
	status := b.want(200, "GET", "/api/state", "")["status"].(map[string]any)
	if status["door"].(map[string]any)["open"] != true {
		t.Errorf("status = %v", status["door"])
	}
	x := b.want(200, "POST", "/api/ask", `{"text":"Hey Venus, is the door open?"}`)["exchange"].(map[string]any)
	if !strings.HasPrefix(x["answer"].(string), "The apartment door is open") {
		t.Errorf("answer = %v", x["answer"])
	}
	// That is the front door downstairs, not this one.
	b.want(200, "POST", "/api/ask", `{"text":"open the door"}`)
	status = b.want(200, "GET", "/api/state", "")["status"].(map[string]any)
	if status["entry"].(map[string]any)["open"] == nil {
		t.Errorf("front door = %v", status["entry"])
	}
	b.want(200, "POST", "/api/entry", `{"do":"arrive","name":"Sam"}`)
	b.want(400, "POST", "/api/entry", `{"do":"arrive","name":"  "}`)
}

func TestVirtualSpeechFailure(t *testing.T) {
	b, _ := virtualFor(t, fixedVoice{err: noSpeechCredit})
	b.want(200, "GET", "/api/state", "")
	b.want(502, "POST", "/api/say", `{"text":"hi"}`)
}

func TestRoomIsOnlyVirtual(t *testing.T) {
	b := openPanel(t, newPanel(panelConfig{wall: &demoWall{}, home: newDemoHome()}))
	got := b.want(200, "GET", "/api/state", "")
	if got["virtual"] != false || got["status"].(map[string]any)["door"] != nil {
		t.Errorf("state = %v", got)
	}
	for _, path := range []string{"/api/door", "/api/hear", "/api/say"} {
		if code, _ := b.do(http.MethodPost, path, "{}"); code != 404 {
			t.Errorf("%s = %d", path, code)
		}
	}
}

func TestHeard(t *testing.T) {
	for text, want := range map[string]string{"NONE": "", "None.": "", "you": "", "You": "", "[BLANK_AUDIO]": "", "(wind blowing)": "", " ... ": "", "[MUSIC] Turn it up": "Turn it up", "\"Hello\"\n": "Hello", "Turn on light 1.": "Turn on light 1."} {
		if got := heard(text); got != want {
			t.Errorf("%q = %q", text, got)
		}
	}
}

func TestGeminiKeysRotate(t *testing.T) {
	ctx, spent := context.Background(), map[string]error{"a": quota}
	var used []string
	ask := func(key string) (string, error) {
		used = append(used, key)
		return key, spent[key]
	}
	r := &keyring{keys: []string{"a", "b"}}
	for range 2 {
		if got, err := r.try(ctx, ask); got != "b" || err != nil {
			t.Errorf("rotated to %q, %v", got, err)
		}
	}
	spent["a"], spent["b"] = nil, quota // The first renewed.
	if got, _ := r.try(ctx, ask); got != "a" {
		t.Errorf("wrapped to %q", got)
	}
	if got := strings.Join(used, ""); got != "abbba" {
		t.Errorf("tried %q", got)
	}
	spent["a"], spent["b"] = quota, denied
	if _, err := r.try(ctx, ask); !errors.Is(err, quota) {
		t.Errorf("all refused = %v", err)
	}
	used, spent["a"] = nil, unreachable // Another key can't fix the network.
	if _, err := r.try(ctx, ask); !errors.Is(err, unreachable) || len(used) != 1 {
		t.Errorf("offline = %v after %v", err, used)
	}
}

func TestHedged(t *testing.T) {
	ask := func(after time.Duration, text string, err error) func(context.Context) (string, error) {
		return func(ctx context.Context) (string, error) {
			select {
			case <-time.After(after):
				return text, err
			case <-ctx.Done():
				return "", ctx.Err()
			}
		}
	}
	const wait, long = 20 * time.Millisecond, 5 * time.Second
	unused := func(context.Context) (string, error) { t.Error("asked twice without need"); return "", nil }
	for name, tc := range map[string]struct {
		first, second func(context.Context) (string, error)
		want          string
		err           error
	}{
		"quick":            {ask(0, "one", nil), unused, "one", nil},
		"quick refusal":    {ask(0, "", unavailable), ask(0, "two", nil), "two", nil},
		"offline":          {ask(0, "", unreachable), unused, "", unreachable},
		"stuck":            {ask(long, "one", nil), ask(0, "two", nil), "two", nil},
		"second refused":   {ask(3*wait, "one", nil), ask(0, "", quota), "one", nil},
		"first fails late": {ask(3*wait, "", unavailable), ask(5*wait, "two", nil), "two", nil},
		"both fail":        {ask(3*wait, "", slow), ask(0, "", quota), "", slow},
	} {
		began := time.Now()
		got, err := hedged(context.Background(), wait, tc.first, tc.second)
		if got != tc.want || !errors.Is(err, tc.err) || time.Since(began) > time.Second {
			t.Errorf("%s = %q, %v after %v", name, got, err, time.Since(began))
		}
	}
}

func TestKeyFiles(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "gemini.key"), []byte("x"), 0o600)
	os.WriteFile(filepath.Join(dir, "elevenlabs.key"), []byte("x"), 0o600)
	for _, name := range []string{"VENUS_GEMINI_KEY_FILE", "VENUS_GEMINI_BACKUP_KEY_FILE", "VENUS_SEARCH_KEY_FILE", "VENUS_ELEVENLABS_KEY_FILE", "VENUS_ELEVENLABS_BACKUP_KEY_FILE"} {
		t.Setenv(name, "")
		os.Unsetenv(name)
	}
	os.WriteFile(filepath.Join(dir, "gemini2.key"), nil, 0o600) // Not filled in yet.
	t.Setenv("VENUS_ELEVENLABS_KEY_FILE", "")
	useKeyFiles(dir)
	if os.Getenv("VENUS_GEMINI_KEY_FILE") == "" || os.Getenv("VENUS_GEMINI_BACKUP_KEY_FILE") != "" || os.Getenv("VENUS_SEARCH_KEY_FILE") != "" || os.Getenv("VENUS_ELEVENLABS_KEY_FILE") != "" {
		t.Error("key files were not filled in as expected")
	}
}
