package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

const hello = `{"type":"hello","version":1,"capabilities":["pcm"],"muted":false,"available":true}`
const sid = "0123456789abcdef0123456789abcdef"
const wake = `{"type":"wake","session_id":"` + sid + `","reason":"wake_word"}`
const start = `{"type":"audio_start","session_id":"` + sid + `","reason":"wake_word","format":"S16_LE","channels":1,"rate_hz":16000}`
const end = `{"type":"audio_end","session_id":"` + sid + `"}`
const cancel = `{"type":"cancel","session_id":"` + sid + `","reason":"stop"}`

func controls(t *testing.T, p *voicePeer, messages ...string) map[string]any {
	t.Helper()
	var reply map[string]any
	for _, msg := range messages {
		var err error
		reply, err = p.receive(websocket.TextMessage, []byte(msg))
		if err != nil {
			t.Fatalf("rejected %s", msg)
		}
	}
	return reply
}

func TestVoiceTurn(t *testing.T) {
	var p voicePeer
	if controls(t, &p, hello)["type"] != "ready" || p.total != 0 {
		t.Fatal("bad handshake")
	}
	controls(t, &p, wake, start)
	for _, n := range []int{1600, 320} {
		if _, err := p.receive(websocket.BinaryMessage, make([]byte, n)); err != nil {
			t.Fatal(err)
		}
	}
	reply := controls(t, &p, end)
	if reply["type"] != "done" || reply["session_id"] != sid || reply["audio_bytes"] != 1920 || p.streaming {
		t.Fatalf("bad reply %v", reply)
	}
	replace := strings.NewReplacer(sid, strings.Repeat("a", 32), "wake_word", "follow_up")
	controls(t, &p, replace.Replace(wake), replace.Replace(start))
	if _, err := p.receive(websocket.BinaryMessage, make([]byte, 1600)); err != nil {
		t.Fatal(err)
	}
	if controls(t, &p, replace.Replace(cancel))["type"] != "cancelled" || p.bytes != 0 || p.turns != 1 {
		t.Fatal("cancel")
	}
	if _, err := p.receive(websocket.BinaryMessage, []byte{1, 2}); err == nil {
		t.Fatal("accepted stale audio")
	}
}

func TestProtocolErrors(t *testing.T) {
	for _, messages := range [][]string{
		{wake}, {strings.Replace(hello, "pcm", "tts", 1)}, {strings.Replace(hello, "1", "2", 1)},
		{hello, hello}, {hello, start}, {hello, wake, wake}, {hello, wake, start, start},
		{hello, wake, strings.Replace(start, "16000", "48000", 1)},
		{hello, wake, strings.Replace(start, sid, "bad", 1)}, {hello, wake, start, end},
		{hello, wake, cancel, wake}, {hello, wake, strings.Replace(cancel, sid, "bad", 1)},
		{hello, wake + "{}"}, {hello, `{"type":"state","muted":false}`},
	} {
		p := voicePeer{}
		controls(t, &p, messages[:len(messages)-1]...)
		if _, err := p.receive(websocket.TextMessage, []byte(messages[len(messages)-1])); err == nil {
			t.Errorf("accepted %v", messages)
		}
	}
}

func TestAudioBoundsAndMute(t *testing.T) {
	p := voicePeer{}
	controls(t, &p, hello)
	if _, err := p.receive(websocket.BinaryMessage, make([]byte, 1600)); err == nil || p.total != 0 {
		t.Fatal("idle audio")
	}
	controls(t, &p, wake, start)
	for _, n := range []int{0, 1, 319, 1602, 4096} {
		if _, err := p.receive(websocket.BinaryMessage, make([]byte, n)); err == nil {
			t.Errorf("accepted %d", n)
		}
	}
	short := p
	short.receive(websocket.BinaryMessage, make([]byte, 320))
	if _, err := short.receive(websocket.BinaryMessage, make([]byte, 320)); err == nil {
		t.Fatal("second tail")
	}
	for i := 0; i < 400; i++ {
		if _, err := p.receive(websocket.BinaryMessage, make([]byte, 1600)); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := p.receive(websocket.BinaryMessage, make([]byte, 2)); err == nil {
		t.Fatal("overrun")
	}
	reply := controls(t, &p, `{"type":"state","muted":true,"available":true}`)
	if reply["type"] != "cancel" || p.streaming || !p.blocked {
		t.Fatal("mute did not cancel")
	}
	if _, err := p.receive(websocket.TextMessage, []byte(strings.Replace(wake, sid, strings.Repeat("a", 32), 1))); err == nil {
		t.Fatal("muted wake")
	}
}

func TestVoiceUpgrade(t *testing.T) {
	token := strings.Repeat("a", 64)
	t.Setenv("VENUS_VOICE_TOKEN", token)
	t.Setenv("VENUS_LISTEN_ADDR", "0.0.0.0:18100")
	if request("GET", "/ws/voice").Code != 404 {
		t.Fatal("enabled on public listener")
	}
	t.Setenv("VENUS_LISTEN_ADDR", defaultAddr)
	s := httptest.NewServer(routes())
	defer s.Close()
	url := "ws" + strings.TrimPrefix(s.URL, "http") + "/ws/voice"
	auth := http.Header{"Authorization": {"Bearer " + token}}
	rejected := func(h http.Header, code int) {
		t.Helper()
		c, r, err := websocket.DefaultDialer.Dial(url, h)
		if err == nil {
			c.Close()
			t.Fatal("unexpected upgrade")
		}
		if r == nil || r.StatusCode != code {
			t.Fatalf("want %d, got %v", code, r)
		}
		r.Body.Close()
	}
	rejected(nil, 401)
	rejected(http.Header{"Authorization": {"Bearer wrong"}}, 401)
	browser := auth.Clone()
	browser.Set("Origin", s.URL)
	rejected(browser, 401)
	c, _, err := websocket.DefaultDialer.Dial(url, auth)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	rejected(auth, 409)
	c.SetReadDeadline(time.Now().Add(2 * time.Second))
	if err = c.WriteMessage(websocket.TextMessage, []byte(hello)); err != nil {
		t.Fatal(err)
	}
	var ready map[string]any
	if err = c.ReadJSON(&ready); err != nil || ready["type"] != "ready" {
		t.Fatal(err, ready)
	}
	if err = c.WriteMessage(websocket.BinaryMessage, make([]byte, 1600)); err != nil {
		t.Fatal(err)
	}
	if _, _, err = c.ReadMessage(); !websocket.IsCloseError(err, websocket.ClosePolicyViolation) {
		t.Fatal(err)
	}
}
