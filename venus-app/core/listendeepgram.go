package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"
)

const (
	deepgramURL   = "wss://api.deepgram.com/v2/listen"
	deepgramModel = "flux-general-en-v1.5" // The name without a version is still 1.0, which hears much less in noise.
)

// deepgramEars is Flux. It reports what it has heard every quarter of a second,
// with how much of the sound that was for and how finished it seems. It never
// ends the request itself, because its own guess splits long ones.
func deepgramEars(address, key string, words []string) *liveEars {
	return &liveEars{name: "Deepgram", steady: 1200 * time.Millisecond, open: func(ctx context.Context) (earStream, error) {
		q := url.Values{"model": {deepgramModel}, "encoding": {"linear16"}, "sample_rate": {"16000"}, "eot_threshold": {"1.0"}, "eot_timeout_ms": {"10000"},
			"mip_opt_out": {"true"}, "keyterm": words} // Opted out of being kept for training.
		w, err := dialEars(ctx, address+"?"+q.Encode(), http.Header{"Authorization": {"Token " + key}})
		if err != nil {
			return nil, err
		}
		s := &fluxStream{wsStream: w}
		go s.read(s.understand)
		return s, nil
	}}
}

type fluxStream struct {
	*wsStream
	mu     sync.Mutex
	sent   int    // Bytes.
	mark   int    // When it has heard this much, the words are final. Or 0.
	before string // Words of a turn it ended anyway.
}

func (s *fluxStream) understand(data []byte) (earEvent, bool) {
	var m struct {
		Type, Event, Transcript, Description string
		Until                                float64 `json:"audio_window_end"`
		Over                                 float64 `json:"end_of_turn_confidence"`
	}
	if json.Unmarshal(data, &m) != nil {
		return earEvent{}, false
	}
	if m.Type == "Error" {
		return earEvent{err: errors.New("Deepgram: " + oneLine(m.Description))}, true
	}
	if m.Type != "TurnInfo" {
		return earEvent{}, false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	e := earEvent{text: strings.TrimSpace(s.before + " " + m.Transcript), over: m.Over}
	if m.Event == "EndOfTurn" {
		s.before = e.text
	}
	if s.mark > 0 && int(m.Until*32000) >= s.mark {
		s.mark, e.settled = 0, true
	}
	return e, true
}

func (s *fluxStream) pass(b []byte) error {
	s.mu.Lock()
	s.sent += len(b)
	s.mu.Unlock()
	return s.write(websocket.BinaryMessage, b)
}
func (s *fluxStream) send(pcm []byte) error { return s.chunks(pcm, false, s.pass) }
func (s *fluxStream) resume() error         { return nil }

// settle adds some silence, which makes it decide on the last word at once.
func (s *fluxStream) settle() error {
	s.mu.Lock()
	s.mark = s.sent + len(s.hold) + fluxTail/2
	s.mu.Unlock()
	return s.chunks(make([]byte, fluxTail), false, s.pass)
}

const fluxTail = 480 * 32 // 480 ms
