package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"io"
	"io/fs"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"
)

//go:embed web
var webFiles embed.FS

const (
	sessionCookie = "venus_session"
	sessionLife   = 30 * 24 * time.Hour
	maxSessions   = 50
	maxStreams    = 32
	minPassword   = 8
	maxQuestion   = 2048             // bytes, the same limit as dialogue.ask
	maxWait       = 20 * time.Second // For another answer to finish.
	keepExchanges = 100
)

type panelConfig struct {
	dataDir  string // For the home bar and what is going on. Empty keeps both in RAM.
	password string
	broken   bool // A password was requested but can't be used. Stay locked.
	respond  responder
	early    func() // Connects to Gemini while somebody is still talking. May be nil.
	demo     bool
	realChat bool  // Demo mode with a real Gemini key.
	lookups  *live // Prices and web searches, or nil.
	voiceDir string
	wall     wall    // The split-flap board, or nil.
	home     devices // Home Assistant, or nil.

	plansDir string      // Where reminders are kept, or empty for RAM.
	player   player      // Plays music, or nil.
	tv       television  // The TV, or nil.
	videos   videoFinder // Finds a YouTube video to play, or nil to only search.

	room       *virtualHome      // Virtual mode's pretend living room, or nil.
	ears       transcriber       // For the browser's microphone in virtual mode, or nil.
	earsLocal  bool              // Recordings stay on this computer.
	earsServer *whisperServer    // Ends with Core, or nil.
	mouth      speechSynthesizer // For the browser's speaker in virtual mode, or nil.
	mouthLocal bool              // It speaks on this computer.
	mommy      speechSynthesizer // For mommy mode, or nil.
	lobby      lobby             // Who was let in downstairs, or nil.
	doors      *homeDoor         // The real apartment door's sensor, or nil.
	turns      turnScorer        // Hears whether a sentence is finished, or nil.
	voices     *turnJudge        // Hears voices in noise, or nil.
	hears      *liveEars         // A speech service that listens along, or nil.
}

type exchange struct {
	At       time.Time `json:"at"`
	Question string    `json:"question"`
	Answer   string    `json:"answer"`
	Millis   int64     `json:"ms"`
	Fresh    bool      `json:"fresh"` // Started without earlier context.
	To       string    `json:"to"`    // speak, board or both
	Board    []string  `json:"board,omitempty"`
	Note     string    `json:"note,omitempty"`
	Voice    string    `json:"voice,omitempty"` // mommy, or nothing for the usual one.
	Sources  []source  `json:"sources,omitempty"`
	Queries  []string  `json:"queries,omitempty"`

	Details string `json:"details,omitempty"` // A recipe in full, to read on the page.

	brief string            // The answer in a few words, for the board.
	live  bool              // Holds text from outside, which must never run a command.
	early func(text string) // Gets the start of an answer whose rest is slow, or nil.
	wait  func(text string) // Gets something to say before a slow answer, or nil.

	recall     *recall // What it could refer to, once looked up.
	about      *shown  // What the board's message is about, if not this exchange.
	said       string  // How to remember the answer, if not as written.
	repeatable bool    // "Show me that" can mean this answer.
	forget     bool    // Ends the conversation.
	drop       bool    // Forgets the last question only.
	toBoard    bool    // They asked for the board.
	planned    bool    // It was asked earlier, for now.
	part       bool    // One of several requests in a sentence.
	greet      bool    // Words to say to whoever it is about.
	who        string  // Who came in, if they said.
}

// session is one signed-in browser. They all share one conversation.
type session struct {
	mu   sync.Mutex
	seen time.Time
}

type attempts struct {
	count int
	until time.Time
}

type panel struct {
	noticed noticed // For what waits for something to happen.
	panelConfig
	hub        *hub
	chat       *conversation
	timers     *timers
	plans      *plans
	bar        *bar
	tick       time.Duration // How often a timer on the board is checked.
	saved      stateFile
	voice      *voiceFile
	board      *board
	home       *homeLink
	digest     [32]byte
	streams    atomic.Int32
	unmuted    int                         // The volume before muting. Held with chat.turn.
	pick       songPick                    // The last song asked for, in case it was wrong. Held with chat.turn.
	mommyMode  atomic.Bool                 // Every answer is in that voice.
	mommyEnds  atomic.Int64                // When that stops, in Unix ms, or 0 for never.
	notices    chan notice                 // What the Pi's speaker should say by itself.
	canSpeakUp atomic.Bool                 // It is there.
	wakes      chan struct{}               // Presses of the page's button, in place of the wake word.
	aloud      atomic.Bool                 // The answer on its way to the Pi's speaker is in that voice.
	lastMedia  string                      // "Music" or "TV", whichever was used last. Held with chat.turn.
	before     *checkpoint                 // From before the last spoken request. Held with chat.turn.
	undoEntry  func(context.Context) error // Takes back the last change to who is let in. Held with chat.turn.

	mu       sync.Mutex
	sessions map[string]*session
	failures map[string]attempts
}

func newPanel(c panelConfig) *panel {
	p := &panel{panelConfig: c, hub: newHub(), chat: newConversation(), timers: &timers{}, plans: &plans{}, bar: newBar(c.dataDir), notices: make(chan notice, 8), wakes: make(chan struct{}, 1), tick: 2 * time.Second, sessions: map[string]*session{}, failures: map[string]attempts{}}
	if c.lobby == nil && c.room != nil {
		p.lobby = c.room
	}
	p.timers.done = func(string) { p.hub.log("good", "A timer finished") }
	p.timers.ended = func(id int) {
		p.happen(func(x plan) bool { return x.After == "timer "+strconv.Itoa(id) })
	}
	p.timers.changed = p.save
	p.plans.said = p.speakUp
	p.digest = sha256.Sum256([]byte(c.password))
	if c.voiceDir != "" {
		p.voice = &voiceFile{dir: c.voiceDir}
	}
	p.board = newBoard(c.wall)
	p.home = newHomeLink(c.home, p.hub)
	p.hub.log("info", "Core started")
	if live, ok := c.player.(interface{ onChange(func()) }); ok {
		live.onChange(p.hub.wake)
	}
	if live, ok := c.tv.(interface{ onChange(func()) }); ok {
		live.onChange(p.hub.wake)
	}
	if c.lookups != nil {
		c.lookups.music, c.lookups.tv = c.player != nil, c.tv != nil
	}
	if c.dataDir != "" {
		p.saved.file = filepath.Join(c.dataDir, "now.json")
		p.restore()
	}
	if c.plansDir != "" {
		p.plans.file = plansFile(c.plansDir)
		p.plans.load()
	}
	return p
}

// readSecret takes one line from a file, so secrets stay out of the process
// environment and command line.
func readSecret(variable string) (string, bool) {
	path := os.Getenv(variable)
	if path == "" {
		return "", true
	}
	b, err := os.ReadFile(path)
	text := strings.TrimRight(string(b), "\r\n")
	if err != nil || text == "" || strings.ContainsAny(text, "\r\n") {
		log.Printf("%s must name a readable file with one line.", variable)
		return "", false
	}
	return text, true
}

func keyFromEnv(variable string) string {
	key, ok := readSecret(variable)
	if ok && strings.ContainsAny(key, " \t") {
		log.Printf("%s must name a file with only the key.", variable)
		return ""
	}
	return key
}

// geminiKeys has the key and, if there is one, the backup for when it is refused.
func geminiKeys() (keys []string) {
	for _, variable := range []string{"VENUS_GEMINI_KEY_FILE", "VENUS_GEMINI_BACKUP_KEY_FILE"} {
		if key := keyFromEnv(variable); key != "" {
			keys = append(keys, key)
		}
	}
	return keys
}

func geminiFromEnv() responder {
	if keys := geminiKeys(); len(keys) > 0 {
		return gemini(keys...)
	}
	return nil
}

func liveFromEnv() *live {
	l := newLive(keyFromEnv("VENUS_SEARCH_KEY_FILE"), strings.TrimSpace(os.Getenv("VENUS_PLACE")))
	if keys := geminiKeys(); len(keys) > 0 {
		l.write = geminiWriter(keys...)
	}
	return l
}

// dataDir is where Core keeps what must survive a restart. systemd provides one.
func dataDir() string {
	dir := os.Getenv("VENUS_DATA_DIR")
	if dir == "" {
		dir = os.Getenv("STATE_DIRECTORY")
	}
	return dir
}

func panelFromEnv() *panel {
	c := panelConfig{dataDir: dataDir(), plansDir: dataDir(), voiceDir: os.Getenv("VENUS_VOICE_CONFIG_DIR")}
	if h := homeFromEnv(); h != nil {
		c.wall, c.home = h, h
		if tv := tvFromEnv(h); tv != nil {
			c.tv, c.videos = tv, youtubeFinder(youtubeSearchURL, keyFromEnv("VENUS_YOUTUBE_KEY_FILE"))
			go tv.watch()
		}
		if name := os.Getenv("VENUS_DOOR"); doorEntity.MatchString(name) {
			c.doors = &homeDoor{home: h, id: name}
			go c.doors.watch()
		} else if name != "" {
			log.Print("The door sensor is off. VENUS_DOOR needs a name such as binary_sensor.apartment_door.")
		}
	}
	music := spotifyFromEnv(os.Getenv("VENUS_SPOTIFY_DIR"), filepath.Join(c.dataDir, "soloist"))
	if c.dataDir == "" {
		music = nil // It needs somewhere to stay signed in.
	}
	if music != nil {
		c.player = music
	}
	password, ok := readSecret("VENUS_WEB_PASSWORD_FILE")
	if ok && password != "" && len(password) < minPassword {
		log.Printf("The panel password needs at least %d characters.", minPassword)
		ok = false
	}
	c.password, c.broken = password, !ok
	if c.respond = geminiFromEnv(); c.respond != nil {
		c.early = openEarly(geminiHost)
	}
	c.lookups = liveFromEnv()
	c.hears = earsForVoice()
	c.lobby = lobbyFromEnv()
	p := newPanel(c)
	if p.home != nil {
		go p.home.watch()
	}
	go p.keepTime()
	if music != nil {
		go music.run()
	}
	return p
}

var doorEntity = regexp.MustCompile(`^binary_sensor\.[a-z0-9_]{1,200}$`)

func localRequest(r *http.Request) bool {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil || !net.ParseIP(host).IsLoopback() || r.Header.Get("X-Forwarded-For") != "" {
		return false
	}
	// Checking the name stops other websites from reaching the panel through
	// a domain that resolves to this computer.
	name := r.Host
	if h, _, err := net.SplitHostPort(name); err == nil {
		name = h
	}
	name = strings.Trim(name, "[]")
	return name == "localhost" || net.ParseIP(name).IsLoopback()
}

// lock says what stands between this request and the panel.
func (p *panel) lock(r *http.Request) string {
	switch {
	case p.broken:
		return "setup"
	case p.password != "":
		if p.find(r) == nil {
			return "login"
		}
	case !localRequest(r):
		return "setup"
	}
	return ""
}

func (p *panel) find(r *http.Request) *session {
	c, err := r.Cookie(sessionCookie)
	if err != nil {
		return nil
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	s := p.sessions[c.Value]
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if time.Since(s.seen) > sessionLife {
		delete(p.sessions, c.Value)
		return nil
	}
	s.seen = time.Now()
	return s
}

func (p *panel) start(w http.ResponseWriter) (*session, error) {
	var raw [32]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return nil, err
	}
	id := hex.EncodeToString(raw[:])
	s := &session{seen: time.Now()}
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.sessions) >= maxSessions {
		oldest, when := "", time.Now()
		for key, other := range p.sessions {
			other.mu.Lock()
			if other.seen.Before(when) {
				oldest, when = key, other.seen
			}
			other.mu.Unlock()
		}
		delete(p.sessions, oldest)
	}
	p.sessions[id] = s
	http.SetCookie(w, &http.Cookie{Name: sessionCookie, Value: id, Path: "/", HttpOnly: true,
		SameSite: http.SameSiteStrictMode, MaxAge: int(sessionLife.Seconds())})
	return s, nil
}

func send(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(body); err != nil {
		log.Printf("write panel reply: %v", err)
	}
}

func fail(w http.ResponseWriter, status int, text string) {
	send(w, status, map[string]string{"error": text})
}

// receive accepts same-origin JSON only, which a form on another site can't send.
func receive(w http.ResponseWriter, r *http.Request, into any) bool {
	if origin := r.Header.Get("Origin"); origin != "" {
		if u, err := url.Parse(origin); err != nil || u.Host != r.Host {
			fail(w, http.StatusForbidden, "This request came from another site.")
			return false
		}
	}
	if kind, _, _ := strings.Cut(r.Header.Get("Content-Type"), ";"); kind != "application/json" {
		fail(w, http.StatusUnsupportedMediaType, "Expected JSON.")
		return false
	}
	// Bound slow uploads only. A lasting deadline would also end live updates.
	conn := http.NewResponseController(w)
	conn.SetReadDeadline(time.Now().Add(10 * time.Second))
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10))
	d.DisallowUnknownFields()
	bad := d.Decode(into) != nil || d.Decode(new(any)) != io.EOF
	conn.SetReadDeadline(time.Time{})
	if bad {
		fail(w, http.StatusBadRequest, "That request wasn't understood.")
		return false
	}
	return true
}

func (p *panel) guard(next func(http.ResponseWriter, *http.Request, *session)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		s := p.find(r)
		if p.lock(r) != "" || s == nil {
			fail(w, http.StatusUnauthorized, "Sign in again.")
			return
		}
		next(w, r, s)
	}
}

type status struct {
	Voice  voiceStatus `json:"voice"`
	Events []activity  `json:"events"`
	Host   hostStats   `json:"host"`
	Home   string      `json:"home,omitempty"` // "ok", or what is wrong.
	Now    time.Time   `json:"now"`
	Talk   int         `json:"talk"` // Changes when the conversation does.
	Timers []timer     `json:"timers"`
	Plans  []plan      `json:"plans"`
	Door   *door       `json:"door,omitempty"`
	Entry  *entry      `json:"entry,omitempty"`
	Music  *playing    `json:"music,omitempty"`
	TV     *screen     `json:"tv,omitempty"`
}

func (p *panel) status() status {
	voice, events := p.hub.snapshot()
	_, _, talk := p.chat.memory()
	s := status{Voice: voice, Events: events, Host: readHost(), Home: p.home.state(), Now: time.Now(), Talk: talk, Timers: p.timers.snapshot(), Plans: p.plans.snapshot()}
	if d, ok := p.doorNow(); ok {
		s.Door = &d
	}
	if d := p.gate(); d != nil {
		e := d.entry()
		s.Entry = &e
	}
	if p.player != nil {
		now := p.player.now()
		s.Music = &now
	}
	if p.tv != nil {
		now := p.tv.now()
		s.TV = &now
	}
	return s
}

func (p *panel) state(w http.ResponseWriter, r *http.Request) {
	reply := map[string]any{"version": version, "demo": p.demo, "real_chat": p.realChat, "lock": p.lock(r)}
	if reply["lock"] != "" {
		send(w, http.StatusOK, reply)
		return
	}
	s := p.find(r)
	if s == nil {
		var err error
		if s, err = p.start(w); err != nil {
			fail(w, http.StatusInternalServerError, "Couldn't start a session.")
			return
		}
	}
	reply["remembered"], reply["memory_ms"], reply["talk"] = p.chat.memory()
	p.chat.mu.Lock()
	reply["exchanges"] = append([]exchange{}, p.chat.exchanges...)
	p.chat.mu.Unlock()
	reply["chat"] = p.respond != nil
	reply["live"] = p.lookups != nil && p.lookups.key != ""
	reply["board"] = p.board != nil
	reply["home"] = p.home != nil
	reply["signed_in"] = p.password != ""
	reply["virtual"] = p.room != nil
	reply["ears"] = p.ears != nil
	reply["ears_local"] = p.earsLocal
	reply["mouth"] = p.mouth != nil
	reply["mommy"] = p.mommy != nil
	if p.room != nil && p.lobby == lobby(p.room) {
		reply["residents"] = residents // For pretending to come home.
	}
	reply["mouth_local"] = p.mouthLocal
	reply["turns"] = p.turns != nil
	if p.hears != nil {
		reply["hears_local"] = p.hears.local
		reply["hears"] = p.hears.name
	}
	reply["status"] = p.status()
	if p.voice != nil {
		view, err := p.voice.view()
		if err != nil {
			log.Printf("read Voice settings: %v", err)
			reply["settings_error"] = "The Voice settings file couldn't be read. Check it for typos."
		} else {
			reply["settings"] = view
		}
	}
	send(w, http.StatusOK, reply)
}

func (p *panel) login(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Password string `json:"password"`
	}
	if !receive(w, r, &body) {
		return
	}
	if p.broken || p.password == "" {
		fail(w, http.StatusConflict, "Signing in isn't set up.")
		return
	}
	who, _, _ := net.SplitHostPort(r.RemoteAddr)
	// Count the attempt before checking it, so parallel guesses can't slip by.
	p.mu.Lock()
	a := p.failures[who]
	if wait := time.Until(a.until); wait > 0 {
		p.mu.Unlock()
		fail(w, http.StatusTooManyRequests, fmt.Sprintf("Too many tries. Wait %d seconds.", int(wait.Seconds())+1))
		return
	}
	if len(p.failures) > 1000 {
		p.failures = map[string]attempts{}
	}
	a.count++
	if a.count >= 5 {
		a = attempts{0, time.Now().Add(time.Minute)}
	}
	p.failures[who] = a
	p.mu.Unlock()

	given := sha256.Sum256([]byte(body.Password))
	if subtle.ConstantTimeCompare(given[:], p.digest[:]) != 1 {
		p.hub.log("bad", "Wrong password from %s", who)
		fail(w, http.StatusForbidden, "Wrong password.")
		return
	}
	p.mu.Lock()
	delete(p.failures, who)
	p.mu.Unlock()
	if _, err := p.start(w); err != nil {
		fail(w, http.StatusInternalServerError, "Couldn't start a session.")
		return
	}
	p.hub.log("info", "Signed in from %s", who)
	send(w, http.StatusOK, map[string]bool{"ok": true})
}

func (p *panel) logout(w http.ResponseWriter, r *http.Request, _ *session) {
	if !receive(w, r, &struct{}{}) {
		return
	}
	c, _ := r.Cookie(sessionCookie)
	p.mu.Lock()
	delete(p.sessions, c.Value)
	p.mu.Unlock()
	http.SetCookie(w, &http.Cookie{Name: sessionCookie, Path: "/", HttpOnly: true,
		SameSite: http.SameSiteStrictMode, MaxAge: -1})
	send(w, http.StatusOK, map[string]bool{"ok": true})
}

var noGemini = errors.New("Gemini isn't set up")
var stillBusy = errors.New("another question is being answered")

func explain(err error) string {
	var onBoard boardError
	switch {
	case errors.Is(err, stillBusy):
		return "Venus is still answering another question. Try again in a moment."
	case errors.As(err, new(homeSays)):
		return err.Error()
	case errors.As(err, &onBoard) && errors.Is(err, context.DeadlineExceeded):
		return "The board took too long to answer. Try again."
	case errors.As(err, &onBoard):
		return onBoard.Error()
	case errors.As(err, new(homeError)) && errors.Is(err, context.DeadlineExceeded):
		return "Home Assistant took too long, so check whether it happened before trying again."
	case errors.As(err, new(homeError)):
		return err.Error()
	case errors.As(err, new(searchError)):
		switch {
		case errors.Is(err, noCredit):
			return "The search key is out of credit. Add some in Google AI Studio. Everything else still works."
		case errors.Is(err, quota):
			return "Google's search limit was reached. Try again later, or check the search key's billing."
		case errors.Is(err, denied):
			return "Google refused the search key. Check the key and its project's billing."
		case errors.Is(err, noSearch):
			return "Web search isn't set up yet."
		case errors.Is(err, noNews):
			return "I couldn't get the news just now. Try again."
		case errors.Is(err, noPrice):
			return "I couldn't find that price just now."
		case errors.Is(err, slow), errors.Is(err, context.DeadlineExceeded):
			return "Looking that up took too long. Try again."
		}
		return "I couldn't look that up just now. Try again."
	case errors.Is(err, noGemini):
		return "Gemini isn't set up yet."
	case errors.Is(err, quota):
		return "Gemini's usage limit was reached. Wait a minute and try again."
	case errors.Is(err, denied):
		return "Gemini refused the request. Check the API key and its project."
	case errors.Is(err, slow), errors.Is(err, context.DeadlineExceeded):
		return "Gemini took too long to answer. Try again."
	case errors.Is(err, unreachable):
		return "Couldn't reach Gemini. Check the internet connection."
	case errors.Is(err, blocked):
		return "Gemini didn't give a complete answer. Try asking another way."
	}
	return "Gemini isn't answering right now. Try again."
}

// take waits for its turn, one request at a time, so each can build on the last.
func (p *panel) take(ctx context.Context) error {
	select {
	case p.chat.turn <- struct{}{}:
		return nil
	case <-time.After(maxWait):
		return stillBusy
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (p *panel) leave() { <-p.chat.turn }

// answer carries out one typed or spoken question and remembers it, unless ctx
// ends because the person asking stopped it. The caller has taken a turn.
func (p *panel) answer(ctx context.Context, x *exchange, how string) error {
	limited, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	remembers, _, _ := p.chat.memory()
	x.At, x.Fresh = time.Now(), remembers == 0
	done := p.asMommy(x)
	prepare(p.voiceNamed(x.Voice))
	var err error
	if !done {
		err = p.carryOut(limited, x)
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err != nil {
		if !errors.As(err, new(boardError)) && !errors.As(err, new(homeError)) {
			p.hub.log("bad", "A %s question failed: %v", how, err)
		}
		p.chat.record(*x, explain(err))
		p.save()
		return err
	}
	x.Millis = time.Since(x.At).Milliseconds()
	p.chat.record(*x, "")
	p.save()
	if how == "typed" { // Voice's connection reports the spoken ones.
		p.hub.log("good", "Typed question answered in %.1f s", float64(x.Millis)/1000)
	}
	return nil
}

// askAloud answers what Voice heard, in the same conversation as the page.
// What went wrong is an answer too, because nobody is looking at a screen.
func (p *panel) askAloud(ctx context.Context, q spokenAsk) (answer string, quiet bool, err error) {
	text := strings.TrimSpace(q.text)
	if text == "" || len(text) > maxQuestion {
		return "", false, invalidVoice
	}
	if err := p.take(ctx); err != nil {
		return printable(explain(err)), false, ctx.Err()
	}
	defer p.leave()
	p.carryFrom(ctx, q.first, q.raw)
	p.before = p.remember(ctx, q.raw)
	x := exchange{Question: text}
	if q.wait != nil {
		said := false
		x.wait = func(line string) {
			if !said { // Once is enough, also for two searches.
				said = true
				p.aloud.Store(x.Voice == mommy)
				q.wait(line)
			}
		}
	}
	err = p.answer(ctx, &x, "spoken")
	if q.also && justDone(text) {
		x.Answer = andAlso(x.Answer)
	}
	p.aloud.Store(x.Voice == mommy)
	if err != nil {
		return printable(explain(err)), false, ctx.Err()
	}
	return printable(x.Answer), x.To == "board", nil
}

// printable is one line with nothing hidden, which is all Voice accepts.
func printable(s string) string {
	return strings.Map(func(r rune) rune {
		if !unicode.IsPrint(r) {
			return -1
		}
		return r
	}, oneLine(s))
}

func (p *panel) ask(w http.ResponseWriter, r *http.Request, _ *session) {
	var body struct {
		Text   string `json:"text"`
		Stream bool   `json:"stream"` // Send the start of a slow answer first, on its own line.
		Spoken bool   `json:"spoken"` // They may carry on, which takes it back.
		First  string `json:"first"`  // What they had asked before they carried on.
		Also   bool   `json:"also"`   // They added it while Venus was answering.
		Crowd  bool   `json:"crowd"`  // Others were talking, so some of it may be theirs.
	}
	if !receive(w, r, &body) {
		return
	}
	text := strings.TrimSpace(body.Text)
	switch {
	case p.respond == nil && p.board == nil && p.home == nil:
		fail(w, http.StatusConflict, explain(noGemini))
		return
	case text == "":
		fail(w, http.StatusBadRequest, "Type a question first.")
		return
	case len(text) > maxQuestion:
		fail(w, http.StatusBadRequest, "That question is too long. Shorten it and try again.")
		return
	}
	// The server's normal write limit is shorter than Gemini's and the board's.
	http.NewResponseController(w).SetWriteDeadline(time.Now().Add(maxWait + 50*time.Second))
	if err := p.take(r.Context()); err != nil {
		if errors.Is(err, stillBusy) {
			fail(w, http.StatusConflict, explain(err))
		}
		return
	}
	defer p.leave()
	p.carryFrom(r.Context(), body.First, text)
	if p.before = nil; body.Spoken {
		p.before = p.remember(r.Context(), text)
	}
	done := exchange{Question: p.mend(r.Context(), text, body.Crowd && body.Spoken)}
	started := false
	if body.Stream {
		tell := func(kind, text string) {
			part := map[string]string{kind: text}
			if done.Voice != "" {
				part["voice"] = done.Voice
			}
			send(w, http.StatusOK, part)
			http.NewResponseController(w).Flush()
			started = true
		}
		done.early = func(text string) { tell("early", text) }
		if body.Spoken {
			done.wait = func(text string) {
				if !started { // Once is enough, also for two searches.
					tell("wait", text)
				}
			}
		}
	}
	finish := func(status int, body any) {
		if started {
			json.NewEncoder(w).Encode(body) // The status has been sent.
			return
		}
		send(w, status, body)
	}
	err := p.answer(r.Context(), &done, "typed")
	if r.Context().Err() != nil {
		return // Stopped by the person asking.
	}
	if err != nil {
		finish(http.StatusBadGateway, map[string]string{"error": explain(err)})
		return
	}
	if body.Also && justDone(text) {
		done.Answer = andAlso(done.Answer)
	}
	remembered, ms, talk := p.chat.memory()
	finish(http.StatusOK, map[string]any{"exchange": done, "remembered": remembered, "memory_ms": ms, "talk": talk})
}

func (p *panel) clear(w http.ResponseWriter, r *http.Request, _ *session) {
	if !receive(w, r, &struct{}{}) {
		return
	}
	select {
	case p.chat.turn <- struct{}{}:
	default:
		fail(w, http.StatusConflict, "Venus is still answering. Stop it first.")
		return
	}
	defer func() { <-p.chat.turn }()
	p.chat.clear()
	p.save()
	p.hub.log("info", "Conversation cleared")
	send(w, http.StatusOK, map[string]bool{"ok": true})
}

func (p *panel) saveSettings(w http.ResponseWriter, r *http.Request, _ *session) {
	var body voiceValues
	if !receive(w, r, &body) {
		return
	}
	if p.voice == nil {
		fail(w, http.StatusConflict, "Voice settings aren't set up here.")
		return
	}
	if err := body.check(); err != nil {
		fail(w, http.StatusBadRequest, err.Error())
		return
	}
	view, err := p.voice.save(body)
	if err != nil {
		log.Printf("save Voice settings: %v", err)
		p.hub.log("bad", "Voice settings couldn't be saved")
		fail(w, http.StatusInternalServerError, "Couldn't save the settings file. Check that Core can write to its folder.")
		return
	}
	p.hub.log("info", "Voice settings saved")
	send(w, http.StatusOK, view)
}

// live sends the newest status on every change, and every five seconds.
func (p *panel) live(w http.ResponseWriter, r *http.Request, _ *session) {
	if p.streams.Add(1) > maxStreams {
		p.streams.Add(-1)
		fail(w, http.StatusServiceUnavailable, "Too many open pages.")
		return
	}
	defer p.streams.Add(-1)
	changed, stop := p.hub.subscribe()
	defer stop()
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-store")
	out := http.NewResponseController(w)
	tick := time.NewTicker(5 * time.Second)
	defer tick.Stop()
	for {
		if p.lock(r) != "" || p.find(r) == nil {
			return // Signed out elsewhere.
		}
		b, err := json.Marshal(p.status())
		if err != nil {
			return
		}
		out.SetWriteDeadline(time.Now().Add(10 * time.Second))
		if _, err := fmt.Fprintf(w, "data: %s\n\n", b); err != nil || out.Flush() != nil {
			return
		}
		select {
		case <-r.Context().Done():
			return
		case <-changed:
		case <-tick.C:
		}
	}
}

func (p *panel) mount(mux *http.ServeMux) {
	page := template.Must(template.ParseFS(webFiles, "web/index.html"))
	assets, err := fs.Sub(webFiles, "web")
	if err != nil {
		panic(err)
	}
	// Only the root, so missing API paths still return 404.
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		if err := page.Execute(w, map[string]string{"Version": version}); err != nil {
			log.Printf("write panel: %v", err)
		}
	})
	for _, name := range []string{"app.css", "app.js", "room.js", "turns.js", "mic.js", "icon.svg"} {
		mux.HandleFunc("GET /"+name, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Cache-Control", "no-cache")
			http.ServeFileFS(w, r, assets, name)
		})
	}
	mux.HandleFunc("GET /api/state", p.state)
	mux.HandleFunc("POST /api/login", p.login)
	mux.HandleFunc("GET /api/live", p.guard(p.live))
	mux.HandleFunc("POST /api/logout", p.guard(p.logout))
	mux.HandleFunc("POST /api/ask", p.guard(p.ask))
	mux.HandleFunc("POST /api/clear", p.guard(p.clear))
	mux.HandleFunc("GET /api/bar", p.guard(p.readBar))
	mux.HandleFunc("POST /api/bar", p.guard(p.changeBar))
	mux.HandleFunc("POST /api/timers", p.guard(p.stopTimer))
	mux.HandleFunc("POST /api/plans", p.guard(p.stopPlan))
	mux.HandleFunc("GET /api/board", p.guard(p.readBoard))
	mux.HandleFunc("POST /api/board", p.guard(p.changeBoard))
	mux.HandleFunc("GET /api/lights", p.guard(p.readLights))
	mux.HandleFunc("POST /api/lights", p.guard(p.changeLight))
	mux.HandleFunc("POST /api/music", p.guard(p.changeMusic))
	mux.HandleFunc("POST /api/tv", p.guard(p.changeTV))
	mux.HandleFunc("PUT /api/settings", p.guard(p.saveSettings))
	p.mountRoom(mux)
}

func secure(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", "default-src 'none'; script-src 'self'; style-src 'self'; "+
			"img-src 'self' data:; connect-src 'self'; form-action 'self'; base-uri 'none'; frame-ancestors 'none'")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "no-referrer")
		next.ServeHTTP(w, r)
	})
}
