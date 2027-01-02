package main

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gorilla/websocket"
)

// The Pi's side of carryon.go. Voice keeps sending sound for a few seconds after
// a request, and Core judges what was added, because it knows what Venus is
// saying. Ignoring talk in the room and Venus herself comes before catching
// every addition.

const (
	longLeft   = 3 * time.Second // An answer with more left than this isn't worth finishing first.
	perWord    = 360 * time.Millisecond
	noticeLife = time.Minute // A reminder isn't said later than this.
)

// spokenAsk is what Voice wants answered.
type spokenAsk struct {
	text   string
	raw    string // As it was heard, before it was put right.
	follow bool
	first  string       // What they had asked before they carried on.
	also   bool         // They added it while Venus was answering.
	wait   func(string) // Gets something to say before a slow answer. May be nil.
}

// wire lets several goroutines write to Voice.
type wire struct {
	*websocket.Conn
	mu sync.Mutex
}

func (w *wire) send(kind int, data []byte, most time.Duration) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.SetWriteDeadline(time.Now().Add(most))
	return w.WriteMessage(kind, data)
}

func (w *wire) tell(m any) error {
	data, err := json.Marshal(m)
	if err != nil {
		return err
	}
	return w.send(websocket.TextMessage, data, time.Second)
}

// saying is the answer on its way to Voice.
type saying struct {
	mu      sync.Mutex
	id      string
	text    string
	began   time.Time // When its sound was first sent.
	ended   bool
	stop    context.CancelFunc // Ends the work on the answer, until there is one.
	crowded string             // The request that others were talking over.
}

func (s *saying) ask(id string, stop context.CancelFunc) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.id, s.text, s.began, s.ended, s.stop = id, "", time.Time{}, false, stop
}

// says adds to the words Voice gets for this answer.
func (s *saying) says(text string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.text = strings.TrimSpace(s.text + " " + text)
	if s.began.IsZero() {
		s.began = time.Now()
	}
}

func (s *saying) answered() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.stop = nil
}

func (s *saying) played(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if id == s.id {
		s.ended = true
	}
}

func (s *saying) now() (id, text string, began time.Time, ended bool, stop context.CancelFunc) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.id, s.text, s.began, s.ended, s.stop
}

// echoed is whether these are Venus's own words.
func echoed(heard, said string) bool {
	h, all := split(heard), " "+split(said).keys()+" "
	if len(h) == 0 || strings.TrimSpace(all) == "" {
		return false
	}
	has := func(s string) bool { return strings.Contains(all, " "+s+" ") }
	if len(h) < 3 {
		for _, w := range h {
			if !has(w.key) {
				return false
			}
		}
		return true
	}
	n := 0
	for i := 1; i < len(h); i++ {
		if has(h[i-1].key + " " + h[i].key) {
			n++
		}
	}
	return float64(n) >= float64(len(h)-1)*.6
}

// judge decides what becomes of the words added to request id, and returns what
// to tell Voice. An "ignored" message says why nothing comes of them.
func (s *saying) judge(ctx context.Context, carry carrier, id, first, second, whole string) map[string]any {
	at, text, began, _, _ := s.now()
	over := at == id && !began.IsZero()
	ignored := func(why string) map[string]any {
		return map[string]any{"type": "ignored", "session_id": id, "text": short(printable(second), maxShown), "why": why}
	}
	if at == id && echoed(second, text) {
		return ignored("her own words")
	}
	what, added := carry(ctx, first, second, over)
	if ctx.Err() != nil {
		return nil
	}
	if what == carryNo {
		return ignored("not for her")
	}
	_, text, began, ended, stop := s.now() // It may have been answered meanwhile.
	left := time.Duration(len(strings.Fields(text))) * perWord
	if !began.IsZero() {
		left -= time.Since(began)
	}
	if what == carryJoin || !justDone(added) && stop == nil && !ended && left > longLeft {
		if stop != nil {
			stop() // The answer to both replaces this one.
		}
		return map[string]any{"type": "more", "session_id": id, "what": carryJoin, "text": short(printable(whole), mostListened), "first": short(printable(first), mostListened)}
	}
	return map[string]any{"type": "more", "session_id": id, "what": carryAlso, "text": short(printable(added), mostListened)}
}

type carrier func(ctx context.Context, first, second string, over bool) (what, text string)

/* ---------- Reminders ---------- */

// notice is something to say when nobody asked.
type notice struct {
	text string
	at   time.Time
	use  func() // Picks the voice.
}

// speakUp has the Pi's speaker say what came up. Without one, nothing is kept.
func (p *panel) speakUp(x plan) {
	text := printable(x.Say)
	if text == "" || !p.canSpeakUp.Load() {
		return
	}
	select {
	case p.notices <- notice{text, time.Now(), func() { p.aloud.Store(x.Voice == mommy) }}:
	default: // Too many at once. The page has them all.
	}
}

// ducks turns the music down while somebody or Venus talks.
func (p *panel) ducks(down bool) {
	if d, ok := p.player.(interface{ duck(bool) }); ok {
		d.duck(down)
	}
}

/* ---------- The apartment door ---------- */

// homeDoor is a door sensor in Home Assistant.
type homeDoor struct {
	home *homeAssistant
	id   string

	known atomic.Bool
	mu    sync.Mutex
	d     door
}

func (h *homeDoor) door() door {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.d
}

func (h *homeDoor) ready() bool { return h.known.Load() }

// read keeps the last state while the sensor can't be reached, so a restart of
// Home Assistant doesn't look like somebody at the door.
func (h *homeDoor) read(ctx context.Context) {
	var got haState
	if h.home.request(ctx, "GET", "/api/states/"+h.id, nil, &got) != nil || got.State != "on" && got.State != "off" {
		return
	}
	open := got.State == "on"
	h.mu.Lock()
	if !h.known.Load() || open != h.d.Open {
		h.d = door{Name: "Apartment door", Open: open, Since: time.Now()}
	}
	h.mu.Unlock()
	h.known.Store(true)
}

func (h *homeDoor) watch() {
	for {
		ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
		h.read(ctx)
		cancel()
		time.Sleep(time.Second)
	}
}
