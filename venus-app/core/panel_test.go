package main

import (
	"bufio"
	"context"
	"encoding/json"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

func echo(_ context.Context, turns []message) (string, error) {
	last, _, _ := strings.Cut(turns[len(turns)-1].Parts[0].Text, "\n\n(")
	if last == "fail" {
		return "", quota
	}
	return strings.Repeat("+", len(turns)/2) + last, nil
}

type browser struct {
	t    *testing.T
	http *http.Client
	url  string
}

func openPanel(t *testing.T, p *panel) *browser {
	t.Helper()
	s := httptest.NewServer(handler(p))
	t.Cleanup(s.Close)
	jar, _ := cookiejar.New(nil)
	return &browser{t, &http.Client{Jar: jar}, s.URL}
}

func (b *browser) do(method, path, body string, headers ...string) (int, map[string]any) {
	b.t.Helper()
	req, err := http.NewRequest(method, b.url+path, strings.NewReader(body))
	if err != nil {
		b.t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	for i := 0; i < len(headers); i += 2 {
		if headers[i] == "Host" {
			req.Host = headers[i+1]
		}
		req.Header.Set(headers[i], headers[i+1])
	}
	res, err := b.http.Do(req)
	if err != nil {
		b.t.Fatal(err)
	}
	defer res.Body.Close()
	var got map[string]any
	json.NewDecoder(res.Body).Decode(&got)
	return res.StatusCode, got
}

func (b *browser) want(status int, method, path, body string, headers ...string) map[string]any {
	b.t.Helper()
	code, got := b.do(method, path, body, headers...)
	if code != status {
		b.t.Fatalf("%s %s = %d %v, want %d", method, path, code, got, status)
	}
	return got
}

func TestPanelConversation(t *testing.T) {
	p := newPanel(panelConfig{respond: echo})
	b := openPanel(t, p)
	b.want(401, "POST", "/api/ask", `{"text":"early"}`)
	if got := b.want(200, "GET", "/api/state", ""); got["lock"] != "" || got["chat"] != true {
		t.Fatalf("state = %v", got)
	}
	ask := func(text string) map[string]any {
		return b.want(200, "POST", "/api/ask", `{"text":"`+text+`"}`)["exchange"].(map[string]any)
	}
	if x := ask("one"); x["answer"] != "one" || x["fresh"] != true {
		t.Fatalf("first = %v", x)
	}
	if x := ask("two"); x["answer"] != "+two" || x["fresh"] != false {
		t.Fatalf("follow-up = %v", x)
	}
	// A failure keeps the conversation, and can be asked about.
	if got := b.want(502, "POST", "/api/ask", `{"text":"fail"}`); !strings.Contains(got["error"].(string), "limit") {
		t.Errorf("error = %v", got)
	}
	if x := ask("three"); x["answer"] != "+++three" {
		t.Fatalf("after failure = %v", x)
	}
	// Three quiet hours start over.
	p.chat.last = time.Now().Add(-contextLife - time.Second)
	if x := ask("four"); x["answer"] != "four" || x["fresh"] != true {
		t.Fatalf("after a quiet spell = %v", x)
	}
	b.want(400, "POST", "/api/ask", `{"text":"  "}`)
	b.want(400, "POST", "/api/ask", `{"text":"`+strings.Repeat("a", maxQuestion+1)+`"}`)
	// Everyone shares it.
	other := openPanel(t, p)
	if got := other.want(200, "GET", "/api/state", ""); len(got["exchanges"].([]any)) != 4 || got["remembered"] != 1.0 || got["memory_ms"].(float64) < 10790000 {
		t.Errorf("another browser sees %v", got)
	}
	if x := other.want(200, "POST", "/api/ask", `{"text":"five"}`)["exchange"].(map[string]any); x["answer"] != "+five" {
		t.Errorf("another browser's follow-up = %v", x)
	}
	if x := ask("Never mind."); x["answer"] != "Okay." {
		t.Errorf("never mind = %v", x)
	}
	if x := ask("six"); x["answer"] != "+six" {
		t.Errorf("never mind should drop only the last question: %v", x)
	}
	ask("New conversation")
	if x := ask("seven"); x["answer"] != "seven" || x["fresh"] != true {
		t.Errorf("after a new conversation = %v", x)
	}
	b.want(200, "POST", "/api/clear", `{}`)
	if got := b.want(200, "GET", "/api/state", ""); len(got["exchanges"].([]any)) != 0 {
		t.Error("clear kept the conversation")
	}
	_, events := p.hub.snapshot()
	for _, e := range events {
		if strings.Contains(e.Text, "three") {
			t.Error("activity contains a question")
		}
	}
}

func TestPanelRefusesOtherSites(t *testing.T) {
	b := openPanel(t, newPanel(panelConfig{respond: echo}))
	b.want(200, "GET", "/api/state", "")
	b.want(403, "POST", "/api/ask", `{"text":"x"}`, "Origin", "http://evil.example")
	b.want(415, "POST", "/api/ask", `{"text":"x"}`, "Content-Type", "text/plain")
	b.want(401, "POST", "/api/ask", `{"text":"x"}`, "Host", "evil.example")
	b.want(401, "POST", "/api/ask", `{"text":"x"}`, "X-Forwarded-For", "192.168.1.9")
	if got := b.want(200, "GET", "/api/state", "", "Host", "evil.example"); got["lock"] != "setup" || got["status"] != nil {
		t.Errorf("foreign host = %v", got)
	}
}

func TestPanelPassword(t *testing.T) {
	p := newPanel(panelConfig{respond: echo, password: "correct horse"})
	b := openPanel(t, p)
	got := b.want(200, "GET", "/api/state", "")
	if got["lock"] != "login" || got["status"] != nil || got["settings"] != nil {
		t.Fatalf("locked state shows too much: %v", got)
	}
	b.want(401, "GET", "/api/live", "")
	b.want(401, "PUT", "/api/settings", `{}`)
	b.want(403, "POST", "/api/login", `{"password":"wrong"}`)
	b.want(200, "POST", "/api/login", `{"password":"correct horse"}`)
	b.want(200, "POST", "/api/ask", `{"text":"x"}`)
	b.want(200, "POST", "/api/logout", `{}`)
	b.want(401, "POST", "/api/ask", `{"text":"x"}`)
	for i := 0; i < 5; i++ {
		b.want(403, "POST", "/api/login", `{"password":"guess"}`)
	}
	b.want(429, "POST", "/api/login", `{"password":"correct horse"}`)
}

func TestPanelSecretsFailClosed(t *testing.T) {
	dir := t.TempDir()
	short := filepath.Join(dir, "short")
	os.WriteFile(short, []byte("tiny\n"), 0o600)
	for _, path := range []string{short, filepath.Join(dir, "missing")} {
		t.Setenv("VENUS_WEB_PASSWORD_FILE", path)
		b := openPanel(t, panelFromEnv())
		if got := b.want(200, "GET", "/api/state", ""); got["lock"] != "setup" {
			t.Errorf("bad password file left the panel %v", got["lock"])
		}
		b.want(409, "POST", "/api/login", `{"password":""}`)
	}
	good := filepath.Join(dir, "good")
	os.WriteFile(good, []byte("long enough\r\n"), 0o600)
	t.Setenv("VENUS_WEB_PASSWORD_FILE", good)
	if p := panelFromEnv(); p.password != "long enough" || p.broken {
		t.Error("password file not read")
	}
}

func voiceDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	b, err := os.ReadFile("../voice/voice.example.yaml")
	if err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(dir, "voice.example.yaml"), b, 0o600)
	return dir
}

func TestPanelSettings(t *testing.T) {
	dir := voiceDir(t)
	b := openPanel(t, newPanel(panelConfig{voiceDir: dir}))
	view := b.want(200, "GET", "/api/state", "")["settings"].(map[string]any)
	if n := len(view["values"].(map[string]any)); n != len(limits) {
		t.Errorf("%d of %d settings found in the example", n, len(limits))
	}
	if n := len(view["colors"].(map[string]any)); n != len(ringStates) {
		t.Errorf("%d of %d colors found in the example", n, len(ringStates))
	}
	for _, bad := range []string{
		`{}`, `{"values":{"audio.device":1}}`, `{"values":{"conversation.follow_up_seconds":61}}`,
		`{"values":{"speech.silence_timeout_ms":705}}`, `{"colors":{"idle":"red"}}`, `{"colors":{"extra":"#000000"}}`,
	} {
		b.want(400, "PUT", "/api/settings", bad)
	}
	if _, err := os.Stat(filepath.Join(dir, "voice.local.yaml")); err == nil {
		t.Fatal("a rejected change wrote a file")
	}
	b.want(200, "PUT", "/api/settings",
		`{"values":{"conversation.follow_up_seconds":15,"wake.threshold":0.9},"colors":{"thinking":"#ff00aa"}}`)
	raw, err := os.ReadFile(filepath.Join(dir, "voice.local.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"follow_up_seconds: 15", "threshold: 0.90", `thinking: "#FF00AA"`, "# Shared by wake detection", "sha256:"} {
		if !strings.Contains(string(raw), want) {
			t.Errorf("saved file is missing %q", want)
		}
	}
	files, _ := os.ReadDir(dir)
	if len(files) != 2 {
		t.Errorf("left extra files behind: %v", files)
	}
	// A local file that can't be read is reported, never replaced.
	os.WriteFile(filepath.Join(dir, "voice.local.yaml"), []byte("speech: ["), 0o600)
	b.want(500, "PUT", "/api/settings", `{"values":{"conversation.follow_up_seconds":9}}`)
	if raw, _ := os.ReadFile(filepath.Join(dir, "voice.local.yaml")); string(raw) != "speech: [" {
		t.Error("replaced a broken local file")
	}
	if got := b.want(200, "GET", "/api/state", ""); got["settings_error"] == nil {
		t.Error("broken settings weren't reported")
	}
}

func TestPanelFollowsVoice(t *testing.T) {
	token := strings.Repeat("ab", 32)
	t.Setenv("VENUS_LISTEN_ADDR", "")
	t.Setenv("VENUS_VOICE_TOKEN", token)
	t.Setenv("VENUS_WHISPER_MODEL", "")
	p := newPanel(panelConfig{})
	b := openPanel(t, p)
	b.want(200, "GET", "/api/state", "")
	res, err := b.http.Get(b.url + "/api/live")
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	states := make(chan string, 50)
	go func() {
		defer close(states)
		for lines := bufio.NewScanner(res.Body); lines.Scan(); {
			if data, ok := strings.CutPrefix(lines.Text(), "data: "); ok {
				var s status
				json.Unmarshal([]byte(data), &s)
				states <- s.Voice.State
			}
		}
	}()
	expect := func(want string) {
		t.Helper()
		for late := time.After(3 * time.Second); ; {
			select {
			case got := <-states:
				if got == want {
					return
				}
			case <-late:
				t.Fatalf("panel never showed %q", want)
			}
		}
	}
	expect(voiceOffline)
	c, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(b.url, "http")+"/ws/voice",
		http.Header{"Authorization": {"Bearer " + token}})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	id := strings.Repeat("0", 32)
	text := func(s string) { c.WriteMessage(websocket.TextMessage, []byte(s)) }
	text(`{"type":"hello","version":1,"capabilities":["pcm"],"muted":false,"available":true}`)
	expect(voiceIdle)
	text(`{"type":"wake","session_id":"` + id + `","reason":"wake_word"}`)
	expect(voiceListening)
	text(`{"type":"audio_start","session_id":"` + id + `","reason":"wake_word","format":"S16_LE","rate_hz":16000,"channels":1}`)
	expect(voiceCapturing)
	c.WriteMessage(websocket.BinaryMessage, make([]byte, 320))
	text(`{"type":"audio_end","session_id":"` + id + `"}`)
	expect(voiceIdle)
	if v, _ := p.hub.snapshot(); v.Turns != 1 {
		t.Errorf("turns = %d", v.Turns)
	}
	text(`{"type":"state","muted":true,"available":true}`)
	expect(voiceMuted)
	c.Close()
	expect(voiceOffline)
}

func TestHostParsing(t *testing.T) {
	if v := parseTemp("48312\n"); v == nil || *v != 48.312 {
		t.Error("temperature")
	}
	if v := parseLoad("0.52 0.58 0.59 1/389 1234\n"); v == nil || *v != 0.52 {
		t.Error("load")
	}
	if used, total := parseMemory("MemTotal: 8000000 kB\nMemFree: 1 kB\nMemAvailable: 6000000 kB\n"); used == nil || *used != 1953 || *total != 7812 {
		t.Error("memory")
	}
	if used, _ := parseMemory(""); used != nil || parseTemp("") != nil || parseLoad("") != nil {
		t.Error("missing values must stay hidden")
	}
}

func TestPanelAssets(t *testing.T) {
	for path, kind := range map[string]string{"/app.js": "javascript", "/app.css": "text/css", "/icon.svg": "image/svg+xml"} {
		w := request("GET", path)
		if w.Code != 200 || !strings.Contains(w.Header().Get("Content-Type"), kind) || w.Header().Get("Content-Security-Policy") == "" {
			t.Errorf("%s = %d %v", path, w.Code, w.Header())
		}
	}
	if w := request("GET", "/web/index.html"); w.Code != 404 {
		t.Errorf("raw template served: %d", w.Code)
	}
}
