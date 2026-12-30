package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Demo mode runs the whole panel with invented answers and a pretend
// microphone. It needs no key, Pi or network and changes no real settings.
func demoPanel() (*panel, func(), error) {
	dir, err := os.MkdirTemp("", "venus-demo-")
	if err != nil {
		return nil, nil, err
	}
	cleanup := func() { os.RemoveAll(dir) }
	p := newPanel(panelConfig{demo: true, respond: demoAnswer})
	// Use a private copy, so saving in the demo can't touch voice.local.yaml.
	if b, err := os.ReadFile(filepath.Join("..", "voice", "voice.example.yaml")); err == nil {
		if err := os.WriteFile(filepath.Join(dir, "voice.example.yaml"), b, 0o600); err != nil {
			cleanup()
			return nil, nil, err
		}
		p.voice = &voiceFile{dir: dir}
	}
	go demoVoice(p.hub)
	return p, cleanup, nil
}

func demoVoice(h *hub) {
	h.setVoice(voiceIdle, false)
	for {
		for _, step := range []struct {
			state string
			hold  time.Duration
		}{
			{voiceIdle, 9 * time.Second}, {voiceListening, 1500 * time.Millisecond},
			{voiceCapturing, 2800 * time.Millisecond}, {voiceThinking, 2500 * time.Millisecond},
			{voiceSpeaking, 3 * time.Second}, {voiceFollowUp, 5 * time.Second},
		} {
			h.setVoice(step.state, step.state == voiceSpeaking)
			time.Sleep(step.hold)
		}
	}
}

func demoAnswer(ctx context.Context, turns []message) (string, error) {
	select {
	case <-ctx.Done():
		return "", ctx.Err()
	case <-time.After(900 * time.Millisecond):
	}
	q := strings.ToLower(turns[len(turns)-1].Parts[0].Text)
	switch {
	case strings.Contains(q, "fail"):
		return "", unreachable // Lets you see the error and retry states.
	case strings.Contains(q, "capital of france"):
		return "Paris.", nil
	case strings.Contains(q, "river"):
		return "The Seine runs through Paris.", nil
	case strings.Contains(q, "pasta"):
		return "Most dried pasta takes 8 to 12 minutes. Taste it a minute before the packet says, and stop when it still has a slight bite.", nil
	case strings.Contains(q, "joke"):
		return "I would tell you a joke about split-flap displays, but the timing has to click.", nil
	case len(turns) > 1:
		return "This is a made-up demo answer. A real one would build on what you asked before.", nil
	}
	return "This is a made-up demo answer. Add a Gemini key to get real ones.", nil
}
