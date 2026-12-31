package main

import (
	"context"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
)

// pretendPlayer keeps time like a real player and plays whatever it is asked
// for by name. The page makes up a tune to go with it.
type pretendPlayer struct {
	mu     sync.Mutex
	want   wish
	n      int // Which song of this wish, from 1. 0 is nothing yet.
	on     bool
	at     time.Duration // Where it was
	since  time.Time     // then.
	volume int
}

const pretendLong = 3 * time.Minute

func newPretendPlayer() *pretendPlayer { return &pretendPlayer{volume: 50} }

// catchUp moves on to the next song once one has ended.
func (d *pretendPlayer) catchUp() {
	if now := time.Now(); d.on {
		d.at += now.Sub(d.since)
		d.since = now
	}
	d.n += int(d.at / pretendLong)
	d.at %= pretendLong
}

func (d *pretendPlayer) now() playing {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.catchUp()
	out := playing{Volume: d.volume, Pretend: true, Note: "Pretend player, so it plays a made-up tune"}
	if d.n == 0 {
		return out
	}
	out.On, out.At, out.Long = d.on, int(d.at/time.Second), int(pretendLong/time.Second)
	out.Title, out.Artist = d.want.Title, d.want.Artist
	switch {
	case out.Title == "" && out.Artist == "":
		out.Title = "Song " + strconv.Itoa(d.n)
	case out.Title == "":
		out.Title = "song " + strconv.Itoa(d.n)
	case d.n > 1:
		out.Title += ", song " + strconv.Itoa(d.n)
	}
	r := []rune(out.Title)
	out.Title = strings.ToUpper(string(r[:1])) + string(r[1:])
	if a := []rune(out.Artist); len(a) > 0 && unicode.IsLower(a[0]) {
		out.Artist = strings.ToUpper(string(a[:1])) + string(a[1:])
	}
	return out
}

func (d *pretendPlayer) play(_ context.Context, w wish) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.want, d.n, d.on, d.at, d.since = w, 1, true, 0, time.Now()
	return nil
}

func (d *pretendPlayer) press(_ context.Context, button string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.catchUp()
	if d.n == 0 {
		if button != "resume" {
			return nil
		}
		d.n = 1
	}
	switch button {
	case "pause":
		d.on = false
		return nil
	case "next":
		d.n, d.at = d.n+1, 0
	case "back":
		d.n, d.at = max(d.n-1, 1), 0
	case "again":
		d.at = 0
	}
	d.on, d.since = true, time.Now()
	return nil
}

func (d *pretendPlayer) setVolume(_ context.Context, percent int) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.volume = percent
	return nil
}
