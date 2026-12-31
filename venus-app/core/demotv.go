package main

import (
	"context"
	"sync"
)

// pretendTV has the limits of a real Google TV, such as no picture of what
// plays, so nothing works here that couldn't work at home.
type pretendTV struct {
	mu sync.Mutex
	s  screen
}

func newPretendTV() *pretendTV {
	return &pretendTV{s: screen{Volume: 30, Pretend: true, Note: "Pretend TV"}}
}

func (t *pretendTV) now() screen {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.s
}

func (t *pretendTV) change(f func(s *screen)) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	f(&t.s)
	return nil
}

func (t *pretendTV) power(_ context.Context, on bool) error {
	return t.change(func(s *screen) { s.On, s.App, s.Showing, s.Paused = on, "", "", false })
}

func (t *pretendTV) open(_ context.Context, a tvApp) error {
	return t.change(func(s *screen) { s.On, s.App, s.Showing, s.Paused = true, a.Name, "", false })
}

func (t *pretendTV) youtube(_ context.Context, v video) error {
	return t.change(func(s *screen) { s.On, s.App, s.Showing, s.Paused = true, "YouTube", v.Title, false })
}

func (t *pretendTV) lyrics(context.Context) (bool, error) {
	return true, t.change(func(s *screen) { s.On, s.App, s.Showing, s.Paused = true, "Spotify", lyricsShown, false })
}

func (t *pretendTV) press(_ context.Context, button string) error {
	return t.change(func(s *screen) {
		switch button {
		case "play", "next", "back":
			s.Paused = false
		case "pause":
			s.Paused = true
		case "home":
			s.App, s.Showing, s.Paused = "", "", false
		case "mute", "unmute":
			s.Muted = button == "mute"
		case "louder":
			s.Volume, s.Muted = min(s.Volume+10, 100), false
		case "quieter":
			s.Volume, s.Muted = max(s.Volume-10, 0), false
		}
	})
}

func (t *pretendTV) setVolume(_ context.Context, percent int) error {
	return t.change(func(s *screen) { s.Volume, s.Muted = percent, false })
}
