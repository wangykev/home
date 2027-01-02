package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"
)

const (
	googleEarsURL   = "wss://generativelanguage.googleapis.com/ws/google.ai.generativelanguage.v1beta.GenerativeService.BidiGenerateContent"
	googleEarsModel = "models/gemini-transcribe-live-1"
)

// googleEars is Gemini's live transcription. Venus says when each part starts
// and ends, because Google's own guess splits sentences.
func googleEars(address string, words []string, keys ...string) *liveEars {
	ring := &keyring{keys: keys}
	connect := func(ctx context.Context) (s earStream, err error) {
		_, err = ring.try(ctx, func(key string) (string, error) {
			s, err = openGoogle(ctx, address+"?key="+key, words)
			return "", err
		})
		return s, err
	}
	return &liveEars{name: "Google", steady: 1500 * time.Millisecond, open: func(ctx context.Context) (earStream, error) {
		s := &googleEar{ctx: ctx, connect: connect, out: make(chan earEvent, 64)}
		s.part = s.another()
		return s, nil
	}}
}

// googleEar hears one request over one or more connections, because Google
// gives final words only once on each. Every connection hears the request from
// its beginning, so nothing is lost or said twice between them.
type googleEar struct {
	ctx     context.Context
	connect func(context.Context) (earStream, error)
	out     chan earEvent

	mu     sync.Mutex
	part   earStream
	paused bool // Since settle.
	audio  []byte
	most   int // Words heard by the connections before this one.
}

func (s *googleEar) another() earStream {
	part := newLateStream(s.ctx, s.connect)
	go func() {
		for {
			select {
			case e := <-part.events():
				s.mu.Lock()
				active, words := s.part == part, len(split(e.text))
				catching := !e.settled && words < s.most
				if active && e.settled {
					s.most = words
				}
				s.mu.Unlock()
				if active && (e.err != nil || !catching) {
					select {
					case s.out <- e:
					case <-s.ctx.Done():
						return
					}
				}
				if e.err != nil || e.settled {
					if e.settled {
						part.close()
					}
					return
				}
			case <-s.ctx.Done():
				return
			}
		}
	}()
	return part
}

func (s *googleEar) send(pcm []byte) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.audio = append(s.audio, pcm...)
	if s.paused {
		return nil
	}
	return s.part.send(pcm)
}

func (s *googleEar) settle() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.paused = true
	return s.part.settle()
}

func (s *googleEar) resume() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.paused {
		return nil
	}
	s.part.close()
	s.part, s.paused = s.another(), false
	return s.part.send(slices.Clone(s.audio))
}

func (s *googleEar) events() <-chan earEvent { return s.out }
func (s *googleEar) close() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.part.close()
}

const (
	partStarts = `{"realtimeInput":{"activityStart":{}}}`
	partEnds   = `{"realtimeInput":{"activityEnd":{}}}`
)

// googleStream is one connection.
type googleStream struct{ *wsStream }

func openGoogle(ctx context.Context, url string, words []string) (earStream, error) {
	w, err := dialEars(ctx, url, nil)
	if err != nil {
		return nil, err
	}
	s := googleStream{w}
	hear := map[string]any{"languageCodes": []string{"en-US"}}
	if len(words) > 0 {
		hear["customVocabulary"] = words
	}
	err = s.write(websocket.TextMessage, asJSON(map[string]any{"setup": map[string]any{
		"model": googleEarsModel, "generationConfig": map[string]any{"responseModalities": []string{"TEXT"}}, "inputAudioTranscription": hear,
		"realtimeInputConfig": map[string]any{"automaticActivityDetection": map[string]any{"disabled": true}},
	}}))
	if err != nil {
		s.close()
		return nil, unavailable
	}
	s.c.SetReadDeadline(time.Now().Add(5 * time.Second))
	_, data, err := s.c.ReadMessage()
	if err != nil {
		s.close()
		var closed *websocket.CloseError
		if errors.As(err, &closed) && (strings.Contains(closed.Text, "quota") || closed.Code == websocket.CloseTryAgainLater) {
			return nil, quota
		}
		return nil, unavailable
	}
	if !strings.Contains(string(data), "setupComplete") {
		s.close()
		return nil, unavailable
	}
	s.c.SetReadDeadline(time.Time{})
	if s.write(websocket.TextMessage, []byte(partStarts)) != nil {
		s.close()
		return nil, unavailable
	}
	last := ""
	go s.read(func(data []byte) (earEvent, bool) {
		var m struct {
			ServerContent struct {
				Interim struct{ Text string } `json:"interimInputTranscription"`
				Final   struct{ Text string } `json:"inputTranscription"`
			} `json:"serverContent"`
			VoiceActivity struct{ Type string }
		}
		if json.Unmarshal(data, &m) != nil {
			return earEvent{}, false
		}
		if t := m.ServerContent.Final.Text; strings.TrimSpace(t) != "" {
			return earEvent{text: t, settled: true}, true
		}
		if m.VoiceActivity.Type == "ACTIVITY_END" {
			return earEvent{text: last, settled: true}, true // It heard no more than before.
		}
		if t := m.ServerContent.Interim.Text; strings.TrimSpace(t) != "" {
			last = t
			return earEvent{text: t}, true
		}
		return earEvent{}, false
	})
	return s, nil
}

func (s googleStream) pass(b []byte) error {
	return s.write(websocket.TextMessage, asJSON(map[string]any{"realtimeInput": map[string]any{"audio": map[string]string{"data": base64.StdEncoding.EncodeToString(b), "mimeType": "audio/pcm;rate=16000"}}}))
}

func (s googleStream) send(pcm []byte) error { return s.chunks(pcm, false, s.pass) }
func (s googleStream) resume() error         { return nil }
func (s googleStream) settle() error {
	if err := s.chunks(nil, true, s.pass); err != nil {
		return err
	}
	return s.write(websocket.TextMessage, []byte(partEnds))
}
