package main

import (
	"bytes"
	"context"
	"encoding/binary"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

func TestWhisperInput(t *testing.T) {
	pcm := []byte{0, 128, 255, 127}
	b := wave(pcm)
	u32 := binary.LittleEndian.Uint32
	if string(b[:4]) != "RIFF" || string(b[8:16]) != "WAVEfmt " || string(b[36:40]) != "data" ||
		int(u32(b[4:])) != len(b)-8 || u32(b[24:]) != 16000 || u32(b[28:]) != 32000 ||
		int(u32(b[40:])) != len(pcm) || !bytes.Equal(b[44:], pcm) {
		t.Fatal("invalid mono WAV")
	}
}

func TestManualOnly(t *testing.T) {
	p := voicePeer{profile: "whisper"}
	controls(t, &p, hello, wake, start)
	if _, err := p.receive(websocket.BinaryMessage, make([]byte, 320)); err != nil || len(p.pcm) != 0 {
		t.Fatal("normal voice must remain count-only")
	}
	controls(t, &p, end)
	next := strings.NewReplacer(sid, strings.Repeat("a", 32), "wake_word", "manual").Replace(wake)
	if _, err := p.receive(websocket.TextMessage, []byte(next)); err == nil {
		t.Fatal("manual capture without handshake")
	}
}

func TestRecognitionDeadline(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 0)
	defer cancel()
	p := voicePeer{id: sid, pcm: []byte{1, 2}}
	reply := p.transcript(ctx, func(context.Context, []byte) (string, error) { return "too late", nil })
	if reply["reason"] != "timeout" || reply["transcript"] != nil || p.pcm != nil {
		t.Fatal("timeout must discard audio and late text")
	}
}

func TestManualSpeech(t *testing.T) {
	for _, stop := range []string{"finish", "mute", "disconnect"} {
		t.Run(stop, func(t *testing.T) {
			entered, stopped := make(chan struct{}), make(chan struct{})
			recognize := func(ctx context.Context, pcm []byte) (string, error) {
				defer close(stopped)
				if !bytes.Equal(pcm, []byte{1, 2}) {
					t.Error("PCM changed")
				}
				close(entered)
				if stop != "finish" {
					<-ctx.Done()
				}
				return "test phrase", nil
			}
			s := httptest.NewServer(voiceHandler("test", recognize))
			defer s.Close()
			c, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(s.URL, "http"),
				http.Header{"Authorization": {"Bearer test"}})
			if err != nil {
				t.Fatal(err)
			}
			defer c.Close()
			c.SetReadDeadline(time.Now().Add(3 * time.Second))
			send := func(msg string) {
				if err := c.WriteMessage(websocket.TextMessage, []byte(msg)); err != nil {
					t.Fatal(err)
				}
			}
			send(strings.Replace(hello, "{", `{"speech":"whisper",`, 1))
			var ready, done map[string]any
			if c.ReadJSON(&ready) != nil || ready["speech"] != "whisper" {
				t.Fatal("manual handshake")
			}
			for _, msg := range []string{wake, start} {
				send(strings.Replace(msg, "wake_word", "manual", 1))
			}
			if err := c.WriteMessage(websocket.BinaryMessage, []byte{1, 2}); err != nil {
				t.Fatal(err)
			}
			send(end)
			select {
			case <-entered:
			case <-time.After(2 * time.Second):
				t.Fatal("recognizer never started")
			}
			switch stop {
			case "finish":
				if c.ReadJSON(&done) != nil || done["transcript"] != "test phrase" || done["session_id"] != sid {
					t.Fatal("missing transcript")
				}
			case "mute":
				send(`{"type":"state","muted":true,"available":true}`)
				if c.ReadJSON(&done) == nil {
					t.Fatal("late reply after mute")
				}
			case "disconnect":
				c.Close()
			}
			select {
			case <-stopped:
			case <-time.After(2 * time.Second):
				t.Fatal("recognizer still running")
			}
		})
	}
}

func TestBehindShim(t *testing.T) {
	dir := t.TempDir()
	shim, real := filepath.Join(dir, "whisper-cli.exe"), filepath.Join(dir, "real.exe")
	if got := behindShim(shim); got != shim {
		t.Errorf("no shim = %q", got)
	}
	os.WriteFile(filepath.Join(dir, "whisper-cli.shim"), []byte("path = \""+real+"\"\r\n"), 0o600)
	if got := behindShim(shim); got != shim {
		t.Errorf("missing program = %q", got)
	}
	os.WriteFile(real, nil, 0o700)
	if got := behindShim(shim); got != real {
		t.Errorf("behind the shim = %q", got)
	}
}
