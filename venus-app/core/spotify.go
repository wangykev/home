package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"math"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"
)

// Spotify plays through Soloist, Spotify's own player without a window, which
// Core starts and controls over a local connection. voice/get-spotify.sh
// downloads it. Soloist can't look songs up, so Spotify's Web API does that.

const (
	spotifyTokenURL  = "https://accounts.spotify.com/api/token"
	spotifySearchURL = "https://api.spotify.com/v1/search"
	soloistName      = "Venus"
	duckedPart       = .3 // Of the volume, while somebody or Venus talks.
	duckLimit        = 30 * time.Second
)

var (
	spotifyDown    = homeSays{"Spotify's player isn't running. Restart Venus to try again."}
	spotifyExpired = homeSays{"Spotify's player is out of date. Run voice/get-spotify.sh again, then restart Venus."}
	spotifyUnpaid  = homeSays{"Spotify isn't connected yet. Open Spotify on your phone or computer, and pick “" + soloistName + "” in its list of devices."}
	spotifyNoKeys  = homeSays{"I can't look up songs yet, because the Spotify app's ID and secret aren't set up."}
	spotifySilent  = homeSays{"Spotify didn't respond. Try again."}
)

type entity struct {
	URI         string `json:"uri"`
	Type        string `json:"entity_type"`
	Decorations struct {
		Identity struct{ Name string }
		Creators []struct{ Entity *entity }
		Playback struct {
			Millis int `json:"duration_ms"`
		}
	}
}

func (e entity) artists() string {
	var out []string
	for _, c := range e.Decorations.Creators {
		if c.Entity != nil && c.Entity.Decorations.Identity.Name != "" {
			out = append(out, c.Entity.Decorations.Identity.Name)
		}
	}
	return listed(out)
}

type spotifyPosition struct {
	Millis int     `json:"position_ms"`
	At     int64   `json:"timestamp_ms"`
	Speed  float64 `json:"speed"`
}

type spotifyPlayer struct {
	find    func(ctx context.Context, w wish) ([]string, error) // Things to play, best first.
	open    func() (string, error)                              // Starts Soloist if needed, and returns its address.
	changed func()
	patient time.Duration // How long it may take to start something.

	mu       sync.Mutex
	conn     *websocket.Conn
	problem  error
	paired   bool
	active   bool
	status   string
	item     entity
	context  string
	position spotifyPosition
	volume   int // Without ducking.
	sent     time.Time
	ducked   *time.Timer
	news     chan struct{} // Closed at every change.
	process  *os.Process
	quit     bool
}

func newSpotifyPlayer(find func(context.Context, wish) ([]string, error), open func() (string, error)) *spotifyPlayer {
	return &spotifyPlayer{find: find, open: open, changed: func() {}, patient: 4 * time.Second, volume: 50, problem: spotifyDown, news: make(chan struct{})}
}

func (s *spotifyPlayer) onChange(f func()) { s.changed = f }

// run keeps the connection to Soloist.
func (s *spotifyPlayer) run() {
	for wait := time.Second; ; wait = min(wait*2, time.Minute) {
		address, err := s.open()
		if err == nil {
			var c *websocket.Conn
			dialer := websocket.Dialer{HandshakeTimeout: 3 * time.Second}
			if c, _, err = dialer.Dial("ws://"+address, nil); err == nil {
				wait = time.Second
				s.listen(c)
			}
		}
		var said homeSays
		if !errors.As(err, &said) {
			said = spotifyDown
		}
		s.mu.Lock()
		s.conn, s.problem, s.active, s.paired = nil, said, false, false
		s.tellLocked()
		quit := s.quit
		s.mu.Unlock()
		if quit {
			return
		}
		s.changed()
		time.Sleep(wait)
	}
}

func (s *spotifyPlayer) stop() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.quit = true
	if s.process != nil {
		s.process.Kill()
	}
}

func (s *spotifyPlayer) tellLocked() {
	close(s.news)
	s.news = make(chan struct{})
}

func (s *spotifyPlayer) listen(c *websocket.Conn) {
	defer c.Close()
	c.SetReadLimit(1 << 20)
	s.mu.Lock()
	s.conn = c
	s.mu.Unlock()
	for {
		_, text, err := c.ReadMessage()
		if err != nil {
			return
		}
		var m struct {
			Type, Status, Message string
			LoggedIn              *bool `json:"logged_in"`
			Active                *bool `json:"is_active"`
			Item, Context         *entity
			Position              *spotifyPosition
			Volume                *int
		}
		if json.Unmarshal(text, &m) != nil {
			continue
		}
		s.mu.Lock()
		if m.LoggedIn != nil {
			if *m.LoggedIn && !s.paired {
				log.Print("Spotify is connected.")
			}
			s.paired, s.problem = *m.LoggedIn, nil
			if !s.paired {
				s.problem, s.item = spotifyUnpaid, entity{}
			}
		}
		if m.Active != nil {
			s.active = *m.Active
		}
		if m.Item != nil {
			s.item = *m.Item
		}
		if m.Context != nil {
			s.context = m.Context.URI
		}
		if m.Position != nil {
			s.position = *m.Position
			// Its clock can differ from this one.
			if off := time.Since(time.UnixMilli(s.position.At)); off < 0 || off > 6*time.Hour {
				s.position.At = time.Now().UnixMilli()
			}
		}
		if m.Status != "" {
			s.status = m.Status
		}
		// Somebody moved the volume in the Spotify app, unless this is only the
		// echo of what Core asked for.
		if m.Volume != nil && time.Since(s.sent) > 2*time.Second && (s.ducked == nil || *m.Volume != s.quiet()) {
			s.volume = min(max(*m.Volume, 0), 100)
		}
		s.tellLocked()
		s.mu.Unlock()
		if m.Type == "error" {
			log.Printf("Spotify: %s", printable(m.Message))
		}
		if m.Type != "position_sync" && m.Type != "queue_changed" {
			s.changed()
		}
	}
}

func (s *spotifyPlayer) playingLocked() bool {
	return s.active && s.item.URI != "" && (s.status == "playing" || s.status == "buffering")
}

func (s *spotifyPlayer) now() playing {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := playing{Volume: s.volume, Note: "Spotify"}
	if s.problem != nil {
		out.Note = s.problem.Error()
		return out
	}
	if s.item.URI == "" {
		return out
	}
	d := s.item.Decorations
	out.On, out.Title, out.Artist, out.Long = s.playingLocked(), d.Identity.Name, s.item.artists(), d.Playback.Millis/1000
	if out.Title == "" {
		out.Title = "Something"
	}
	at := float64(s.position.Millis)
	if out.On {
		at += float64(time.Now().UnixMilli()-s.position.At) * s.position.Speed
	}
	if out.At = max(int(at/1000), 0); out.Long > 0 {
		out.At = min(out.At, out.Long)
	}
	return out
}

func (s *spotifyPlayer) sendLocked(command string, more map[string]any) error {
	if s.problem != nil {
		return s.problem
	}
	if s.conn == nil {
		return spotifyDown
	}
	m := map[string]any{"type": "command", "command": command}
	for k, v := range more {
		m[k] = v
	}
	if command == "set_volume" {
		s.sent = time.Now()
	}
	s.conn.SetWriteDeadline(time.Now().Add(2 * time.Second))
	if s.conn.WriteJSON(m) != nil {
		s.conn.Close()
		return spotifySilent
	}
	return nil
}

func (s *spotifyPlayer) send(command string, more map[string]any) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.sendLocked(command, more)
}

// until waits for ok, which is called with the lock.
func (s *spotifyPlayer) until(ctx context.Context, ok func() bool) bool {
	limit := time.NewTimer(s.patient)
	defer limit.Stop()
	for {
		s.mu.Lock()
		done, news := ok(), s.news
		s.mu.Unlock()
		if done {
			return true
		}
		select {
		case <-news:
		case <-limit.C:
			return false
		case <-ctx.Done():
			return false
		}
	}
}

func (s *spotifyPlayer) play(ctx context.Context, w wish) error {
	s.mu.Lock()
	problem := s.problem
	s.mu.Unlock()
	if problem != nil {
		return problem
	}
	list, err := s.find(ctx, w)
	if err != nil {
		return err
	}
	for _, uri := range list {
		s.mu.Lock()
		before := s.item.URI
		s.position = spotifyPosition{}
		s.context = ""
		err := s.sendLocked("play", map[string]any{"uri": uri})
		s.mu.Unlock()
		if err != nil {
			return err
		}
		if s.until(ctx, func() bool {
			return s.playingLocked() && (s.item.URI == uri || s.context == uri || s.item.URI != before)
		}) {
			return nil
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
	}
	return spotifySilent
}

func (s *spotifyPlayer) press(ctx context.Context, button string) error {
	now := s.now()
	s.mu.Lock()
	defer s.mu.Unlock()
	before := s.item.URI
	wait := func(ok func() bool, otherwise error) error {
		s.mu.Unlock()
		done := s.until(ctx, ok)
		s.mu.Lock()
		if done {
			return nil
		}
		return otherwise
	}
	switch button {
	case "pause":
		if err := s.sendLocked("pause", nil); err != nil {
			return err
		}
		return wait(func() bool { return !s.playingLocked() }, spotifySilent)
	case "resume":
		if !s.active {
			if err := s.sendLocked("activate", nil); err != nil {
				return err
			}
		}
		if err := s.sendLocked("play", nil); err != nil {
			return err
		}
		return wait(s.playingLocked, homeSays{"Spotify didn't start. Ask for a song by name."})
	case "next":
		if err := s.sendLocked("skip_next", nil); err != nil {
			return err
		}
		return wait(func() bool { return s.item.URI != before }, homeSays{"Spotify didn't skip. There may be nothing after this song."})
	case "back":
		// Partway through a song it would only start that one again.
		if now.At > 2 {
			if err := s.sendLocked("seek", map[string]any{"position_ms": 0}); err != nil {
				return err
			}
		}
		if err := s.sendLocked("skip_prev", nil); err != nil {
			return err
		}
		return wait(func() bool { return s.item.URI != before }, homeSays{"There's no song before this one."})
	case "again":
		if err := s.sendLocked("seek", map[string]any{"position_ms": 0}); err != nil {
			return err
		}
		if !now.On {
			return s.sendLocked("play", nil)
		}
	}
	return nil
}

func (s *spotifyPlayer) quiet() int {
	if s.volume == 0 {
		return 0
	}
	return max(int(math.Round(float64(s.volume)*duckedPart)), 1)
}

func (s *spotifyPlayer) setVolume(_ context.Context, percent int) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	was := s.volume
	s.volume = percent
	level := percent
	if s.ducked != nil {
		level = s.quiet()
	}
	err := s.sendLocked("set_volume", map[string]any{"volume": level})
	if err != nil {
		s.volume = was
	}
	return err
}

// duck turns the music down while somebody talks. It comes back by itself if
// the page that asked for it goes away.
func (s *spotifyPlayer) duck(down bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ducked != nil {
		s.ducked.Stop()
	}
	if !down {
		if s.ducked != nil {
			s.ducked = nil
			s.sendLocked("set_volume", map[string]any{"volume": s.volume})
		}
		return
	}
	if s.ducked == nil {
		if !s.playingLocked() || s.sendLocked("set_volume", map[string]any{"volume": s.quiet()}) != nil {
			return
		}
	}
	s.ducked = time.AfterFunc(duckLimit, func() { s.duck(false) })
}

/* ---------- Soloist ---------- */

// soloist returns how to start it, or nil if it isn't installed.
func (s *spotifyPlayer) soloist(program, key, data string) func() (string, error) {
	address := func() string {
		port, err := os.ReadFile(filepath.Join(data, "ws.port"))
		if n, bad := strconv.Atoi(strings.TrimSpace(string(port))); err == nil && bad == nil && n > 0 && n < 65536 {
			return "127.0.0.1:" + strconv.Itoa(n)
		}
		return ""
	}
	return func() (string, error) {
		s.mu.Lock()
		running := s.process != nil
		quit := s.quit
		s.mu.Unlock()
		if quit {
			return "", spotifyDown
		}
		if a := address(); a != "" {
			c, _, err := (&websocket.Dialer{HandshakeTimeout: time.Second}).Dial("ws://"+a, nil)
			if err == nil {
				c.Close()
				return a, nil
			}
		}
		if running {
			return "", spotifyDown
		}
		if err := os.MkdirAll(data, 0o700); err != nil {
			return "", err
		}
		os.Remove(filepath.Join(data, "ws.port")) // Left from last time.
		save := exec.Command(program, "setup-api-key", "--data-dir", data)
		save.Stdin = strings.NewReader(key + "\n") // Not an argument, which other programs could read.
		if err := save.Run(); err != nil {
			return "", homeSays{"Spotify's player didn't accept the key in soloist.key."}
		}
		cmd := exec.Command(program, "--device-name", soloistName, "--data-dir", data, "--ws", "127.0.0.1:0")
		if out := os.Getenv("VENUS_SPOTIFY_OUTPUT"); out != "" {
			cmd.Args = append(cmd.Args, "--audio-device", out)
		}
		cmd.Stdout, cmd.Stderr = io.Discard, io.Discard
		if err := cmd.Start(); err != nil {
			return "", err
		}
		fullSpeed(cmd.Process)
		s.mu.Lock()
		s.process = cmd.Process
		s.mu.Unlock()
		ended := make(chan int, 1)
		go func() {
			cmd.Wait()
			s.mu.Lock()
			s.process = nil
			s.mu.Unlock()
			ended <- cmd.ProcessState.ExitCode()
		}()
		for end := time.Now().Add(15 * time.Second); time.Now().Before(end); time.Sleep(100 * time.Millisecond) {
			select {
			case code := <-ended:
				if code == 10 {
					return "", spotifyExpired
				}
				return "", spotifyDown
			default:
			}
			if a := address(); a != "" {
				return a, nil
			}
		}
		return "", spotifyDown
	}
}

// spotifyFromEnv returns nil unless Soloist and its key are set up.
func spotifyFromEnv(folder, data string) *spotifyPlayer {
	key := keyFromEnv("VENUS_SOLOIST_KEY_FILE")
	if key == "" {
		return nil
	}
	program := ""
	for _, name := range []string{"soloist", "soloist.exe"} {
		if f, err := filepath.Abs(filepath.Join(folder, name)); err == nil {
			if info, err := os.Stat(f); err == nil && !info.IsDir() {
				program = f
			}
		}
	}
	if program == "" {
		log.Print("There's a Spotify key but no player, so music is pretend. Run voice/get-spotify.sh.")
		return nil
	}
	id, secret := keyFromEnv("VENUS_SPOTIFY_ID_FILE"), keyFromEnv("VENUS_SPOTIFY_SECRET_FILE")
	if id == "" || secret == "" {
		log.Print("Spotify can play but not look up songs. Put the app's ID and secret in ~/.venus/spotify.id and spotify.secret.")
	}
	s := newSpotifyPlayer((&spotifyCatalog{id: id, secret: secret, tokenURL: spotifyTokenURL, searchURL: spotifySearchURL}).find, nil)
	s.open = s.soloist(program, key, data)
	return s
}

/* ---------- Looking songs up ---------- */

type spotifyCatalog struct {
	id, secret          string
	tokenURL, searchURL string

	mu    sync.Mutex
	token string
	until time.Time
}

type spotifyItem struct {
	Name, Type, URI string
	Artists         []struct{ Name string }
}

type spotifyResults struct {
	Best      struct{ Items []*spotifyItem } `json:"best_match"`
	Tracks    struct{ Items []*spotifyItem }
	Artists   struct{ Items []*spotifyItem }
	Albums    struct{ Items []*spotifyItem }
	Playlists struct{ Items []*spotifyItem }
}

var spotifyClient = &http.Client{Timeout: 6 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

func spotifyJSON(req *http.Request, into any) (int, error) {
	res, err := spotifyClient.Do(req)
	if err != nil {
		if req.Context().Err() != nil {
			return 0, req.Context().Err()
		}
		return 0, homeSays{"I couldn't reach Spotify. Check the internet connection."}
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return res.StatusCode, nil
	}
	if json.NewDecoder(io.LimitReader(res.Body, 4<<20)).Decode(into) != nil {
		return 0, spotifySilent
	}
	return res.StatusCode, nil
}

func (c *spotifyCatalog) access(ctx context.Context) (string, error) {
	if c.id == "" || c.secret == "" {
		return "", spotifyNoKeys
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.token != "" && time.Now().Before(c.until) {
		return c.token, nil
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.tokenURL, strings.NewReader("grant_type=client_credentials"))
	if err != nil {
		return "", err
	}
	req.SetBasicAuth(c.id, c.secret)
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	var got struct {
		Token   string `json:"access_token"`
		Seconds int    `json:"expires_in"`
	}
	code, err := spotifyJSON(req, &got)
	switch {
	case err != nil:
		return "", err
	case code == http.StatusBadRequest || code == http.StatusUnauthorized:
		return "", homeSays{"Spotify refused the app's ID or secret. Check spotify.id and spotify.secret."}
	case code != http.StatusOK || got.Token == "":
		return "", spotifySilent
	}
	c.token, c.until = got.Token, time.Now().Add(time.Duration(got.Seconds-60)*time.Second)
	return c.token, nil
}

func (c *spotifyCatalog) search(ctx context.Context, q, types string) (*spotifyResults, error) {
	country := os.Getenv("VENUS_COUNTRY")
	if country == "" {
		country = "US" // Without one, Spotify counts everything as unavailable.
	}
	ask := url.Values{"q": {q}, "type": {types}, "limit": {"10"}, "market": {country}, "best_match": {"true"}}
	for try := 0; ; try++ {
		token, err := c.access(ctx)
		if err != nil {
			return nil, err
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.searchURL+"?"+ask.Encode(), nil)
		if err != nil {
			return nil, err
		}
		req.Header.Set("Authorization", "Bearer "+token)
		out := &spotifyResults{}
		code, err := spotifyJSON(req, out)
		switch {
		case err != nil:
			return nil, err
		case code == http.StatusOK:
			return out, nil
		case code == http.StatusUnauthorized && try == 0:
			c.mu.Lock()
			c.token = ""
			c.mu.Unlock()
			continue
		case code == http.StatusTooManyRequests:
			return nil, homeSays{"Spotify's search limit was reached. Try again later."}
		case code == http.StatusForbidden:
			return nil, homeSays{"Spotify refused the search. Check that the app's owner has Premium."}
		}
		return nil, homeSays{fmt.Sprintf("Spotify's search failed with error %d. Try again.", code)}
	}
}

// songName compares titles without case, accents that Whisper drops, or
// "- Remastered 2011" and "(feat. Someone)".
func songName(s string) string {
	s, _, _ = strings.Cut(s, " - ")
	if before, _, ok := strings.Cut(s, " ("); ok && before != "" {
		s = before
	}
	s = accents.Replace(strings.ToLower(s))
	k := " " + strings.ReplaceAll(split(strings.ReplaceAll(s, "&", " and ")).keys(), "  ", " ")
	return strings.TrimSpace(strings.TrimPrefix(k, " the "))
}

var accents = strings.NewReplacer("á", "a", "à", "a", "â", "a", "ä", "a", "ã", "a", "å", "a", "é", "e", "è", "e", "ê", "e", "ë", "e", "í", "i", "ì", "i", "î", "i", "ï", "i",
	"ó", "o", "ò", "o", "ô", "o", "ö", "o", "õ", "o", "ø", "o", "ú", "u", "ù", "u", "û", "u", "ü", "u", "ñ", "n", "ç", "c", "$", "s")

func (i *spotifyItem) by(artist string) bool {
	return slices.ContainsFunc(i.Artists, func(a struct{ Name string }) bool { return songName(a.Name) == songName(artist) })
}

// kindOfMusic spots a request for a sort of music, which a playlist suits.
func kindOfMusic(w wish) bool {
	s := split(w.Text)
	if w.Artist != "" || len(s) == 0 {
		return false
	}
	last := s[len(s)-1].key
	return s[0].key == "some" || slices.Contains([]string{"music", "songs", "playlist", "vibes", "beats", "tunes", "hits"}, last) || len(s) == 1 && musicWords[last]
}

// find returns what to play for a wish. An artist may not start as such, so
// something of theirs follows it.
func (c *spotifyCatalog) find(ctx context.Context, w wish) ([]string, error) {
	first := func(list []*spotifyItem, ok func(*spotifyItem) bool) *spotifyItem {
		for _, i := range list {
			if i != nil && i.URI != "" && (ok == nil || ok(i)) { // Spotify leaves gaps for things it won't show.
				return i
			}
		}
		return nil
	}
	uris := func(list ...*spotifyItem) (out []string) {
		for _, i := range list {
			if i != nil && !slices.Contains(out, i.URI) {
				out = append(out, i.URI)
			}
		}
		return out
	}
	missing := func(what string) error { return homeSays{"I couldn't find " + what + " on Spotify."} }

	if w == (wish{}) {
		w.Text = "today's hits"
	}
	if kindOfMusic(w) {
		q := w.Title
		if q == "" {
			q = w.Text
		}
		got, err := c.search(ctx, q, "playlist,track")
		if err != nil {
			return nil, err
		}
		if out := uris(first(got.Playlists.Items, nil), first(got.Tracks.Items, nil)); len(out) > 0 {
			return out[:min(len(out), 2)], nil
		}
		return nil, missing(q)
	}
	if w.Title == "" {
		got, err := c.search(ctx, w.Artist, "artist,track")
		if err != nil {
			return nil, err
		}
		song := first(got.Tracks.Items, func(i *spotifyItem) bool { return i.by(w.Artist) })
		if artist := first(got.Artists.Items, nil); artist != nil {
			if song == nil {
				song = first(got.Tracks.Items, func(i *spotifyItem) bool { return i.by(artist.Name) })
			}
			return uris(artist, song), nil
		}
		return nil, missing(w.Artist)
	}

	got, err := c.search(ctx, strings.TrimSpace(w.Title+" "+w.Artist), "track,album,artist")
	if err != nil {
		return nil, err
	}
	name := w.Title
	if w.Artist != "" {
		name += " by " + w.Artist
	}
	fits := func(i *spotifyItem) bool {
		return songName(i.Name) == songName(w.Title) && (w.Artist == "" || i.by(w.Artist))
	}
	song, album := first(got.Tracks.Items, fits), first(got.Albums.Items, fits)
	if strings.Contains(" "+strings.ToLower(w.Text)+" ", " album ") && strings.Index(strings.ToLower(w.Text), "album") < 5 {
		if album == nil {
			album = first(got.Albums.Items, nil)
		}
		if album != nil {
			return uris(album), nil
		}
		return nil, missing("the album " + name)
	}
	if w.Artist == "" {
		// "Taylor Swift" is a person, and "Hello" is a song, whoever else uses that name.
		if best := first(got.Best.Items, nil); best != nil && (best.Type == "artist" || best.Type == "track" || best.Type == "album") {
			more := first(got.Tracks.Items, nil)
			if best.Type == "artist" {
				more = first(got.Tracks.Items, func(i *spotifyItem) bool { return i.by(best.Name) })
			}
			return uris(best, more), nil
		}
		if artist := first(got.Artists.Items, func(i *spotifyItem) bool { return songName(i.Name) == songName(w.Title) }); artist != nil && song == nil {
			return uris(artist, first(got.Tracks.Items, func(i *spotifyItem) bool { return i.by(artist.Name) })), nil
		}
	}
	switch {
	case song != nil:
		return uris(song), nil
	case album != nil:
		return uris(album), nil
	}
	if song = first(got.Tracks.Items, nil); song == nil {
		return nil, missing(name)
	}
	return uris(song), nil
}
