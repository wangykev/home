package main

import (
	"fmt"
	"sync"
	"time"
)

// Voice states shown on the panel. They match the ring color names in the
// Voice YAML, plus "offline" when nothing is connected.
const (
	voiceOffline   = "offline"
	voiceIdle      = "idle"
	voiceListening = "listening"
	voiceCapturing = "capturing"
	voiceThinking  = "thinking"
	voiceSpeaking  = "speaking"
	voiceFollowUp  = "follow_up"
	voiceMuted     = "muted"
)

const keepEvents = 60

type voiceStatus struct {
	State string    `json:"state"`
	Since time.Time `json:"since"`
	Turns int       `json:"turns"`
}

type activity struct {
	ID    int       `json:"id"`
	At    time.Time `json:"at"`
	Level string    `json:"level"` // info, good or bad
	Text  string    `json:"text"`
}

// hub holds what the panel shows. It lives in RAM and never holds questions,
// answers, audio or credentials.
type hub struct {
	mu     sync.Mutex
	voice  voiceStatus
	events []activity
	next   int
	subs   map[chan struct{}]bool
}

func newHub() *hub {
	return &hub{voice: voiceStatus{State: voiceOffline, Since: time.Now()}, subs: map[chan struct{}]bool{}}
}

func (h *hub) logLocked(level, text string) {
	h.next++
	h.events = append(h.events, activity{h.next, time.Now(), level, text})
	if len(h.events) > keepEvents {
		h.events = append([]activity(nil), h.events[len(h.events)-keepEvents:]...)
	}
}

func (h *hub) wakeLocked() {
	for c := range h.subs {
		select {
		case c <- struct{}{}:
		default: // A wakeup is already pending. The reader takes the newest state.
		}
	}
}

// wake sends pages the newest state without an entry in the log.
func (h *hub) wake() {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.wakeLocked()
}

func (h *hub) log(level, format string, args ...any) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.logLocked(level, fmt.Sprintf(format, args...))
	h.wakeLocked()
}

// setVoice records a state change. finished says a spoken request just completed.
func (h *hub) setVoice(state string, finished bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if finished {
		h.voice.Turns++
		h.logLocked("good", "Spoken request finished")
	}
	if state != h.voice.State {
		switch {
		case h.voice.State == voiceOffline:
			h.logLocked("good", "Voice connected")
		case state == voiceOffline:
			h.logLocked("info", "Voice disconnected")
		case state == voiceMuted:
			h.logLocked("info", "Microphone muted or unavailable")
		case h.voice.State == voiceMuted:
			h.logLocked("info", "Microphone available again")
		}
		h.voice.State, h.voice.Since = state, time.Now()
	} else if !finished {
		return
	}
	h.wakeLocked()
}

func (h *hub) snapshot() (voiceStatus, []activity) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.voice, append([]activity{}, h.events...)
}

func (h *hub) subscribe() (chan struct{}, func()) {
	c := make(chan struct{}, 1)
	h.mu.Lock()
	h.subs[c] = true
	h.mu.Unlock()
	return c, func() {
		h.mu.Lock()
		delete(h.subs, c)
		h.mu.Unlock()
	}
}

// state describes a connected peer in the panel's terms.
func (p *voicePeer) state() string {
	switch {
	case p.blocked:
		return voiceMuted
	case p.id == "":
		return voiceIdle
	case p.streaming:
		return voiceCapturing
	case p.bytes > 0:
		return voiceThinking
	}
	return voiceListening
}
