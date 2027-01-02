package main

import (
	"bytes"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"regexp"
	"slices"
	"sync/atomic"
	"time"

	"github.com/gorilla/websocket"
)

const batchBytes = 1600
const maxAudio = 20 * 16000 * 2

var tokenPattern = regexp.MustCompile("^[0-9a-f]{64}$")
var turnPattern = regexp.MustCompile("^[0-9a-f]{32}$")
var invalidVoice = errors.New("invalid Voice message")

// Only a negotiated manual trial keeps PCM. Wake sessions count bytes only.
type voicePeer struct {
	ready, blocked, streaming, partial bool
	id, reason, last                   string
	bytes, total, turns                int
	deadline                           time.Time
	profile                            string
	manual                             bool
	pcm                                []byte
}

type control struct {
	Type         string   `json:"type"`
	Version      int      `json:"version"`
	Capabilities []string `json:"capabilities"`
	Muted        *bool    `json:"muted"`
	Available    *bool    `json:"available"`
	ID           string   `json:"session_id"`
	Reason       string   `json:"reason"`
	Format       string   `json:"format"`
	Rate         int      `json:"rate_hz"`
	Channels     int      `json:"channels"`
	Speech       string   `json:"speech"`
}

func (p *voicePeer) finish(kind string) map[string]any {
	reply := map[string]any{"type": kind, "session_id": p.id}
	if kind == "done" {
		reply["audio_bytes"] = p.bytes
		p.turns++
	}
	log.Printf("Voice %s | %s | %d bytes", kind, p.reason, p.bytes)
	p.last, p.id, p.reason = p.id, "", ""
	p.streaming = false
	p.pcm = nil
	p.bytes, p.partial, p.deadline = 0, false, time.Time{}
	return reply
}

func (p *voicePeer) receive(kind int, data []byte) (map[string]any, error) {
	if kind == websocket.BinaryMessage {
		n := len(data)
		if !p.streaming || p.partial || n == 0 || n%2 != 0 || n > batchBytes || p.bytes+n > maxAudio {
			return nil, invalidVoice
		}
		p.bytes += n
		p.total += n
		p.partial = n < batchBytes
		if p.manual {
			p.pcm = append(p.pcm, data...)
		}
		return nil, nil
	}

	var m control
	d := json.NewDecoder(bytes.NewReader(data))
	d.DisallowUnknownFields()
	if d.Decode(&m) != nil || d.Decode(new(any)) != io.EOF {
		return nil, invalidVoice
	}
	if !p.ready && m.Type != "hello" {
		return nil, invalidVoice
	}
	if m.Speech != "" && (m.Type != "hello" || m.Speech != p.profile) {
		return nil, invalidVoice
	}
	switch m.Type {
	case "hello", "state":
		if m.Muted == nil || m.Available == nil || m.ID != "" {
			return nil, invalidVoice
		}
		if m.Type == "hello" {
			if p.ready || m.Version != 1 || !slices.Contains(m.Capabilities, "pcm") {
				return nil, invalidVoice
			}
			p.ready = true
			p.manual = m.Speech != ""
		}
		p.blocked = *m.Muted || !*m.Available
		if p.blocked && p.id != "" {
			return p.finish("cancel"), nil
		}
		if m.Type == "hello" {
			log.Print("Voice ready | PCM v1")
			ready := map[string]any{"type": "ready", "version": 1, "capabilities": []string{"pcm"}}
			if p.manual {
				ready["speech"] = p.profile
			}
			return ready, nil
		}
	case "wake":
		validReason := m.Reason == "wake_word" || m.Reason == "follow_up"
		if p.manual {
			validReason = m.Reason == "manual" && p.last == ""
		}
		if p.blocked || p.id != "" || !turnPattern.MatchString(m.ID) || m.ID == p.last || !validReason {
			return nil, invalidVoice
		}
		p.id, p.reason = m.ID, m.Reason
		p.deadline = time.Now().Add(65 * time.Second)
	case "audio_start":
		if p.id == "" || m.ID != p.id || p.streaming || m.Reason != p.reason ||
			m.Format != "S16_LE" || m.Rate != 16000 || m.Channels != 1 {
			return nil, invalidVoice
		}
		p.streaming = true
		p.deadline = time.Now().Add(25 * time.Second)
		log.Printf("Voice streaming | %s", p.reason)
	case "audio_end":
		if !p.streaming || m.ID != p.id || p.bytes == 0 {
			return nil, invalidVoice
		}
		if p.manual {
			p.streaming = false
			return map[string]any{"type": "processing", "session_id": p.id}, nil
		}
		return p.finish("done"), nil
	case "cancel":
		if p.id == "" && m.ID != "" && m.ID == p.last {
			return nil, nil // Crossed a done already sent.
		}
		if p.id == "" || m.ID != p.id || m.Reason == "" {
			return nil, invalidVoice
		}
		return p.finish("cancelled"), nil
	default:
		return nil, invalidVoice
	}
	return nil, nil
}

// watch, when given, hears each state change for the web panel.
func voiceHandler(token string, recognize transcriber, watch ...func(state string, finished bool)) http.HandlerFunc {
	return voiceSocket(token, func(c *websocket.Conn) {
		servePCM(c, nil, recognize, func(state string, finished bool) {
			for _, w := range watch {
				w(state, finished)
			}
		})
	})
}

// coreVoice serves the real Voice. Its hello says whether it sends finished
// transcripts, which the panel answers like typed questions, or only PCM.
func coreVoice(token string, p *panel, recognize transcriber, speech speechSynthesizer) http.HandlerFunc {
	times := latencyFromEnv()
	if speech != nil && p.mommy != nil {
		speech = &turnVoice{p, speech}
	}
	return voiceSocket(token, func(c *websocket.Conn) {
		c.SetReadDeadline(time.Now().Add(3 * time.Second))
		kind, first, err := c.ReadMessage()
		if err != nil {
			return
		}
		var hello struct{ Capabilities []string }
		if kind == websocket.TextMessage && json.Unmarshal(first, &hello) == nil && slices.Contains(hello.Capabilities, "text") {
			serveText(c, first, speech, listener{ask: p.askAloud, reset: func() {}, watch: p.watchVoice, carry: p.carryOn, notices: p.notices, speaks: p.canSpeakUp.Store, wakes: p.wakes, ringing: func() bool { return p.timers.ringing() || p.plans.ringing() }, words: p.pauseWords, times: times, early: p.early, listen: p.forVoice(), mend: p.mend})
			return
		}
		servePCM(c, &received{kind, first}, recognize, p.hub.setVoice)
	})
}

// wake starts a request on the Pi's microphone, for when there is no wake word.
func (p *panel) wake(w http.ResponseWriter, r *http.Request, _ *session) {
	if !receive(w, r, &struct{}{}) {
		return
	}
	switch v, _ := p.hub.snapshot(); {
	case v.State == voiceOffline || !p.canSpeakUp.Load():
		fail(w, http.StatusConflict, "The Pi's microphone isn't connected.")
	case v.State != voiceIdle && v.State != voiceFollowUp:
		fail(w, http.StatusConflict, "Venus is busy. Try again in a moment.")
	default:
		select {
		case p.wakes <- struct{}{}:
		default: // It was pressed twice.
		}
		send(w, http.StatusOK, map[string]any{})
	}
}

// watchVoice follows Voice for the page, and keeps the music out of its way.
func (p *panel) watchVoice(state string, finished bool) {
	p.hub.setVoice(state, finished)
	p.ducks(state == voiceCapturing || state == voiceThinking || state == voiceSpeaking)
}

type received struct {
	kind int
	data []byte
}

func voiceSocket(token string, serve func(*websocket.Conn)) http.HandlerFunc {
	var busy atomic.Bool
	return func(w http.ResponseWriter, r *http.Request) {
		host, _, err := net.SplitHostPort(r.RemoteAddr)
		if err != nil || !net.ParseIP(host).IsLoopback() || len(r.Header.Values("Origin")) != 0 ||
			len(r.Header.Values("Authorization")) != 1 ||
			subtle.ConstantTimeCompare([]byte(r.Header.Get("Authorization")), []byte("Bearer "+token)) != 1 {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		if !busy.CompareAndSwap(false, true) {
			http.Error(w, "Voice already connected", http.StatusConflict)
			return
		}
		defer busy.Store(false)
		up := websocket.Upgrader{HandshakeTimeout: 3 * time.Second}
		c, err := up.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer c.Close()
		c.SetReadLimit(4096)
		serve(c)
	}
}

// first is the hello, if it has been read already.
func servePCM(c *websocket.Conn, first *received, recognize transcriber, watch func(string, bool)) {
	p := voicePeer{}
	if recognize != nil {
		p.profile = "whisper"
	}
	defer func() {
		if p.id != "" {
			p.finish("cancelled")
		}
		watch(voiceOffline, false)
		log.Printf("Voice disconnected | turns=%d received=%d bytes", p.turns, p.total)
	}()

	// Heartbeats extend idle time, never the handshake or turn deadline.
	helloBy := time.Now().Add(3 * time.Second)
	deadline := func() time.Time {
		if !p.ready {
			return helloBy
		}
		end := time.Now().Add(12 * time.Second)
		if !p.deadline.IsZero() && p.deadline.Before(end) {
			return p.deadline
		}
		return end
	}
	c.SetPingHandler(func(data string) error {
		c.SetReadDeadline(deadline())
		return c.WriteControl(websocket.PongMessage, []byte(data), time.Now().Add(time.Second))
	})
	for {
		c.SetReadDeadline(deadline())
		var kind int
		var data []byte
		var err error
		if first != nil {
			kind, data, first = first.kind, first.data, nil
		} else if kind, data, err = c.ReadMessage(); err != nil {
			return
		}
		turns := p.turns
		reply, err := p.receive(kind, data)
		if err != nil {
			c.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(
				websocket.ClosePolicyViolation, "invalid Voice message"), time.Now().Add(time.Second))
			return
		}
		watch(p.state(), p.turns > turns)
		if reply != nil {
			if reply["type"] == "processing" {
				p.recognizeOnce(c, recognize)
				if p.turns > turns {
					watch(voiceIdle, true)
				}
				return
			}
			c.SetWriteDeadline(time.Now().Add(time.Second))
			if c.WriteJSON(reply) != nil {
				return
			}
		}
	}
}
