package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

// fakeSoloist answers like Soloist's documented WebSocket API.
type fakeSoloist struct {
	mu       sync.Mutex
	conn     *websocket.Conn
	loggedIn bool
	refuses  string // An address that never starts.
	got      []string
	volume   int
}

func track(uri, name, artist string) map[string]any {
	return map[string]any{"uri": uri, "entity_type": "track", "decorations": map[string]any{"identity": map[string]any{"name": name}, "playback": map[string]any{"duration_ms": 210000},
		"creators": []any{map[string]any{"entity": map[string]any{"decorations": map[string]any{"identity": map[string]any{"name": artist}}}}}}}
}

func (f *fakeSoloist) tell(m map[string]any) { f.conn.WriteJSON(m) }

func (f *fakeSoloist) start(uri, name string) {
	f.tell(map[string]any{"type": "device_changed", "is_active": true, "device_name": "Venus"})
	f.tell(map[string]any{"type": "track_changed", "item": track(uri, name, "Adele")})
	f.tell(map[string]any{"type": "playback_state", "status": "playing", "item": track(uri, name, "Adele"), "context": map[string]any{"uri": uri}, "volume": f.volume, "is_active": true,
		"position": map[string]any{"position_ms": 1000, "timestamp_ms": time.Now().UnixMilli(), "speed": 1.0}})
}

func (f *fakeSoloist) serve(w http.ResponseWriter, r *http.Request) {
	c, err := (&websocket.Upgrader{}).Upgrade(w, r, nil)
	if err != nil {
		return
	}
	f.mu.Lock()
	f.conn = c
	f.tell(map[string]any{"type": "auth_state", "logged_in": f.loggedIn, "is_active": false, "device_name": "Venus"})
	f.mu.Unlock()
	for {
		var m struct {
			Command, URI string
			Volume       int
		}
		if c.ReadJSON(&m) != nil {
			return
		}
		f.mu.Lock()
		f.got = append(f.got, strings.TrimSpace(m.Command+" "+m.URI))
		switch m.Command {
		case "play":
			if m.URI != "" && m.URI != f.refuses {
				f.start(m.URI, "Hello")
			} else if m.URI == "" {
				f.tell(map[string]any{"type": "playback_changed", "status": "playing"})
			}
		case "pause":
			f.tell(map[string]any{"type": "playback_changed", "status": "paused"})
		case "skip_next":
			f.start("spotify:track:next", "Someone Like You")
		case "set_volume":
			f.volume = m.Volume
			f.tell(map[string]any{"type": "volume_changed", "volume": m.Volume})
		}
		f.tell(map[string]any{"type": "command_result", "command": m.Command})
		f.mu.Unlock()
	}
}

func spotifyWith(t *testing.T, f *fakeSoloist, found ...string) (*panel, *spotifyPlayer) {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(server.Close)
	s := newSpotifyPlayer(func(context.Context, wish) ([]string, error) { return found, nil },
		func() (string, error) { return strings.TrimPrefix(server.URL, "http://"), nil })
	s.patient = 300 * time.Millisecond
	room := newVirtualHome()
	p := newPanel(panelConfig{wall: &demoWall{}, home: room, room: room, player: s})
	go s.run()
	t.Cleanup(func() {
		s.stop()
		f.mu.Lock()
		defer f.mu.Unlock()
		if f.conn != nil {
			f.conn.Close()
		}
	})
	if !s.until(context.Background(), func() bool { return s.problem != spotifyDown }) {
		t.Fatal("never connected")
	}
	return p, s
}

func TestSpotifyPlays(t *testing.T) {
	f := &fakeSoloist{loggedIn: true, refuses: "spotify:artist:a", volume: 50}
	p, s := spotifyWith(t, f, "spotify:artist:a", "spotify:track:b")
	for _, tc := range [][2]string{
		{"play Adele", "Playing Hello by Adele."}, // The artist doesn't start, so a song does.
		{"what song is this?", "This is Hello by Adele."},
		{"next song", "This is Someone Like You by Adele."},
		{"turn it up", "Volume 65%."},
		{"turn on light 1", "Turned on Living room light 1"},
		{"stop the music", "Paused."},
		{"resume the music", "Playing Someone Like You by Adele."},
	} {
		if x := say(t, p, tc[0]); x.Answer != tc[1] {
			t.Errorf("%q = %q, want %q", tc[0], x.Answer, tc[1])
		}
	}
	if now := s.now(); !now.On || now.Long != 210 || now.At < 1 || now.At > 3 || now.Volume != 65 {
		t.Errorf("now = %+v", now)
	}
	level := func() int {
		time.Sleep(50 * time.Millisecond)
		f.mu.Lock()
		defer f.mu.Unlock()
		return f.volume
	}
	s.duck(true)
	if got, now := level(), s.now().Volume; got != 20 || now != 65 {
		t.Errorf("ducked to %d, shown as %d", got, now)
	}
	s.setVolume(context.Background(), 40) // Still quiet while they talk.
	if got := level(); got != 12 {
		t.Errorf("changed while ducked to %d", got)
	}
	s.duck(false)
	if got := level(); got != 40 {
		t.Errorf("back to %d", got)
	}
	s.mu.Lock()
	s.sent = time.Time{}
	s.mu.Unlock()
	f.mu.Lock()
	f.tell(map[string]any{"type": "volume_changed", "volume": 77}) // From a phone.
	f.mu.Unlock()
	if !s.until(context.Background(), func() bool { return s.volume == 77 }) {
		t.Errorf("volume = %d", s.now().Volume)
	}
	f.mu.Lock()
	f.tell(map[string]any{"type": "device_changed", "is_active": false}) // They moved the music to a phone.
	f.mu.Unlock()
	if !s.until(context.Background(), func() bool { return !s.playingLocked() }) {
		t.Error("still playing here")
	}
}

func TestSpotifyNotPaired(t *testing.T) {
	p, s := spotifyWith(t, &fakeSoloist{}, "spotify:track:b")
	if x := say(t, p, "play Hello by Adele"); !strings.Contains(x.Answer, "pick “Venus”") {
		t.Errorf("answer = %q", x.Answer)
	}
	if now := s.now(); now.On || now.Note != spotifyUnpaid.Error() {
		t.Errorf("now = %+v", now)
	}
}

func TestSpotifyFind(t *testing.T) {
	item := func(kind, name, artist string) map[string]any {
		return map[string]any{"type": kind, "name": name, "uri": "spotify:" + kind + ":" + name, "artists": []any{map[string]any{"name": artist}}}
	}
	list := func(items ...any) map[string]any { return map[string]any{"items": items} }
	results := map[string]map[string]any{
		"Hello Adele":               {"tracks": list(item("track", "Hello (Karaoke)", "Singers"), item("track", "Hello - Live", "Adele"))},
		"Taylor Swift":              {"best_match": list(item("artist", "Taylor Swift", "")), "tracks": list(item("track", "Tribute", "Fans"), item("track", "Fearless", "Taylor Swift"))},
		"Hello":                     {"best_match": list(item("track", "Hello", "Adele")), "artists": list(item("artist", "Hello", "")), "tracks": list(item("track", "Hello", "Adele"))},
		"jazz":                      {"playlists": list(nil, item("playlist", "Jazz Classics", "")), "tracks": list(item("track", "Jazz", "X"))},
		"Adele":                     {"artists": list(item("artist", "Adele", "")), "tracks": list(item("track", "Skyfall", "Adele"))},
		"Abbey Road The Beatles":    {"tracks": list(item("track", "Something", "The Beatles")), "albums": list(item("album", "Abbey Road (Remastered)", "The Beatles"))},
		"Halo Beyonce":              {"tracks": list(item("track", "Halo Cover", "Other"), item("track", "Halo", "Beyoncé"))},
		"Thriller":                  {"tracks": list(item("track", "Thriller", "Michael Jackson")), "albums": list(item("album", "Thriller", "Michael Jackson"))},
		"Yelow Cold play":           {"tracks": list(item("track", "Yellow", "Coldplay"))},
		"today's hits":              {"playlists": list(item("playlist", "Hits", ""))},
		"Qwertyuiop by nobody ever": {},
	}
	tokens, expired := 0, true
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/token" {
			if id, secret, _ := r.BasicAuth(); id != "id" || secret != "secret" {
				w.WriteHeader(400)
				return
			}
			tokens++
			json.NewEncoder(w).Encode(map[string]any{"access_token": "t", "expires_in": 3600})
			return
		}
		if expired || r.Header.Get("Authorization") != "Bearer t" {
			expired = false
			w.WriteHeader(401)
			return
		}
		if q := r.URL.Query(); q.Get("limit") != "10" || q.Get("market") != "US" {
			t.Errorf("query = %v", q)
		}
		json.NewEncoder(w).Encode(results[r.URL.Query().Get("q")])
	}))
	defer server.Close()
	c := &spotifyCatalog{id: "id", secret: "secret", tokenURL: server.URL + "/token", searchURL: server.URL + "/search"}
	for text, want := range map[string][]string{
		"play Hello by Adele":            {"spotify:track:Hello - Live"},
		"play Taylor Swift":              {"spotify:artist:Taylor Swift", "spotify:track:Fearless"},
		"play Hello":                     {"spotify:track:Hello"},
		"play some jazz":                 {"spotify:playlist:Jazz Classics", "spotify:track:Jazz"},
		"play songs by Adele":            {"spotify:artist:Adele", "spotify:track:Skyfall"},
		"play Abbey Road by The Beatles": {"spotify:album:Abbey Road (Remastered)"},
		"play Halo by Beyonce":           {"spotify:track:Halo"},
		"play the album Thriller":        {"spotify:album:Thriller"},
		"play Yelow by Cold play":        {"spotify:track:Yellow"},
		"play some music":                {"spotify:playlist:Hits"},
		"play Zzz by Nobody":             nil,
	} {
		a, _ := musicAsked(text, playing{}, true)
		got, err := c.find(context.Background(), a.want)
		if !slices.Equal(got, want) || (err == nil) != (want != nil) {
			t.Errorf("%q = %v, %v", text, got, err)
		}
	}
	if tokens != 2 { // The first was refused.
		t.Errorf("asked for %d tokens", tokens)
	}
	c = &spotifyCatalog{id: "id", secret: "wrong", tokenURL: server.URL + "/token", searchURL: server.URL + "/search"}
	if _, err := c.find(context.Background(), wish{Title: "x"}); err == nil || !strings.Contains(err.Error(), "refused") {
		t.Errorf("wrong secret = %v", err)
	}
	if _, err := (&spotifyCatalog{}).find(context.Background(), wish{Title: "x"}); err != spotifyNoKeys {
		t.Errorf("no keys = %v", err)
	}
}
