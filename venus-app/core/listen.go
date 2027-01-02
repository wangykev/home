package main

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"log"
	"math"
	"net/http"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/gorilla/websocket"
)

// Venus listens to one request at a time as it is spoken. A speech service
// turns it into words on the way, and Venus decides when it is over: from the
// silence, how the voice sounded, and whether the words are complete. Whisper
// does the same without the internet, after each pause instead of on the way.

// earStream turns one request into words. Each text is of the whole request.
type earStream interface {
	send(pcm []byte) error
	settle() error // Asks for the final words of everything so far.
	resume() error // They went on after that.
	events() <-chan earEvent
	close()
}

type earEvent struct {
	text    string
	settled bool    // The answer to settle.
	over    float64 // How sure the service is that they have finished, from 0 to 1.
	err     error
}

type liveEars struct {
	name   string // For people, such as Google.
	open   func(ctx context.Context) (earStream, error)
	local  bool          // Recordings stay on this computer.
	steady time.Duration // No new words for this long means silence, whatever the room sounds like.
}

const (
	frameBytes = 1024 // 32 ms
	frameTime  = 32 * time.Millisecond
	mostSpeech = 20 * time.Second
	mostMore   = 10 * time.Second // After the first answer.
	noWords    = 6 * time.Second  // Then it was only a noise.
	settleWait = 1200 * time.Millisecond
	againWait  = 3500 * time.Millisecond // When it has to hear everything again first.
	mayGoOn    = 3 * time.Second         // After the last word, somebody may still add something.
	mayGoOnMid = 6 * time.Second         // The same when it sounded far from finished.
	oftenWait  = 1600 * time.Millisecond // For what usually gets a detail, though it can be whole.
	nearby     = .4                      // Anybody this much quieter than the speaker is in the background.
	lateFrames = 47                      // 1.5 s. Somebody still speaking fills more than a third of it.
	faintTail  = 10                      // Frames. Loudness is averaged over these, because a TV has loud moments.
)

// listening follows one request.
type listening struct {
	stream earStream
	voice  func([]byte) (float64, error) // How likely a frame is a voice. May be nil.
	score  turnScorer                    // May be nil.
	answer string                        // What Venus said before, which the request may reply to.
	steady time.Duration
	backup func() earStream // For when the stream breaks, or nil.
	now    func() time.Time

	began  time.Time
	audio  []byte
	levels []float64
	voices []float64 // The levels that were a voice, in order of size.

	near      int    // Frames of the speaker's voice.
	run       int    // Of them in a row.
	lately    []bool // Which of the last frames were.
	sinceNear int    // Frames since it, and since any voice.
	sinceAny  int

	text     string
	settled  bool // The words are final, and nothing was said since.
	asked    time.Time
	since    int // Frames of the speaker's voice since the request was passed on.
	calls    int // How many of them make it likely that they went on.
	changed  time.Time
	fresh    bool // There are new words since they last went on.
	again    bool // They went on at least once.
	over     float64
	scores   chan float64
	scoring  bool
	judged   bool    // This pause has been judged.
	sound    float64 // How finished the voice sounded, or -1.
	stale    bool    // They went on while it was being judged.
	told     string  // The request, when it has been passed on.
	going    bool    // They went on after that.
	others   int     // Frames of other people talking.
	toldAt   time.Time
	usedBack bool
}

func loudness(frame []byte) float64 {
	var sum float64
	for i := 0; i+1 < len(frame); i += 2 {
		v := float64(int16(binary.LittleEndian.Uint16(frame[i:]))) / 32768
		sum += v * v
	}
	return math.Sqrt(sum / float64(max(len(frame)/2, 1)))
}

// loud guesses whether a frame is a voice from how loud it is, which only works
// in a quiet room.
func (l *listening) loud(level float64) bool {
	sorted := slices.Clone(l.levels[max(len(l.levels)-250, 0):])
	slices.Sort(sorted)
	return level > max(.004, min(sorted[len(sorted)/8]*1.7, sorted[len(sorted)*9/10]*.5))
}

func (l *listening) low() int {
	if l.sinceNear >= faintTail {
		return l.sinceNear
	}
	return l.sinceAny
}

func (l *listening) frame(pcm []byte) error {
	l.audio = append(l.audio, pcm...)
	level, speech := loudness(pcm), false
	l.levels = append(l.levels, level)
	if l.voice != nil {
		p, err := l.voice(pcm)
		if err != nil {
			l.voice = nil
		}
		speech = p >= .5 || p >= .35 && l.low() < 6
	}
	if l.voice == nil {
		speech = l.loud(level)
	}
	before := l.low()
	l.sinceAny++
	l.sinceNear++
	if speech {
		l.sinceAny = 0
		i, _ := slices.BinarySearch(l.voices, level)
		l.voices = slices.Insert(l.voices, i, level)
	}
	near := speech && !l.faint()
	l.lately = append(l.lately[max(len(l.lately)-lateFrames+1, 0):], near)
	if near {
		l.near++
		l.since++
		l.run++
		if before < 6 || l.run >= 3 { // Not for a cup being put down.
			l.sinceNear = 0
			if before >= 6 {
				if err := l.wentOn(); err != nil {
					return err
				}
			}
		} else {
			l.sinceAny = before + 1
		}
	} else {
		l.run = 0
		if speech {
			l.others++
		}
	}
	return l.stream.send(pcm)
}

// faint is whether it has lately been much quieter than the speaker, in a room
// that is never silent. Elsewhere a faint voice is the speaker trailing off.
func (l *listening) faint() bool {
	loud := l.voices[len(l.voices)*9/10]
	all := slices.Clone(l.levels[max(len(l.levels)-250, 0):])
	slices.Sort(all)
	if all[len(all)/8] < .05*loud {
		return false
	}
	var sum float64
	last := l.levels[max(len(l.levels)-faintTail, 0):]
	for _, v := range last {
		sum += v * v
	}
	return math.Sqrt(sum/float64(len(last))) < nearby*loud
}

func (l *listening) wentOn() error {
	l.judged, l.sound, l.stale, l.changed, l.fresh = false, -1, l.scoring, l.now(), false
	if l.settled || !l.asked.IsZero() {
		l.settled, l.asked, l.again = false, time.Time{}, true
		return l.stream.resume()
	}
	return nil
}

func (l *listening) hear(e earEvent) {
	text := strings.TrimSpace(e.text)
	if text != "" && plainWords(text) != plainWords(l.text) {
		l.changed, l.fresh = l.now(), true
	}
	if text != "" {
		l.text = text
	}
	l.over = e.over
	if e.settled && !l.asked.IsZero() {
		l.settled, l.asked = true, time.Time{}
	}
}

// plainWords is for comparing. A new comma isn't a new word.
func plainWords(s string) string { return split(s).keys() }

// quiet is for how long they have said nothing.
func (l *listening) quiet() time.Duration {
	low := time.Duration(l.low()) * frameTime
	if l.mostlyOthers() {
		low = max(low, lateFrames*frameTime)
	}
	if still := l.now().Sub(l.changed); l.text != "" && still >= l.steady {
		return max(low, still)
	}
	return low
}

// crowded is whether others are talking while the speaker isn't.
func (l *listening) crowded() bool {
	return l.sinceNear >= faintTail && l.sinceAny < l.sinceNear/2 || l.mostlyOthers()
}

// mostlyOthers is whether the speaker seems to have stopped, though others are
// sometimes as loud.
func (l *listening) mostlyOthers() bool {
	near := 0
	for _, is := range l.lately {
		if is {
			near++
		}
	}
	return l.others > 15 && l.near > 15 && len(l.lately) == lateFrames && near*3 < lateFrames
}

func (l *listening) needsMore() bool { return replies(l.answer, l.text) > 0 || goesOn(l.text) }

// patience is how much quiet ends the request.
func (l *listening) patience() time.Duration {
	if l.needsMore() {
		return 4 * time.Second
	}
	if l.crowded() { // They soon drown out the silence.
		if l.sound >= .5 || whole(l.text, 0) > 0 {
			return 300 * time.Millisecond
		}
		return time.Second
	}
	if oftenMore(l.text) { // "What's a good recipe" sounds just as finished before "for banana bread".
		return oftenWait
	}
	if l.sound >= .5 || l.over >= .7 {
		return 450 * time.Millisecond
	}
	if ends := whole(l.text, 0); ends == endsCommand || ends > 0 && (l.sound >= .1 || l.sound < 0) {
		return time.Duration(ends) * time.Millisecond
	}
	return 2 * time.Second
}

// linger is how much quiet ends the listening, after the request was passed on.
func (l *listening) linger() time.Duration {
	if l.sound >= 0 && l.sound < .1 {
		return mayGoOnMid
	}
	return mayGoOn
}

// step says whether the request is over.
func (l *listening) step(ctx context.Context) bool {
	now, quiet := l.now(), l.quiet()
	wait := settleWait
	if l.again {
		wait = againWait
	}
	if !l.asked.IsZero() && now.Sub(l.asked) > wait {
		l.hear(earEvent{settled: true, over: l.over}) // The early words are better than none.
	}
	if l.score != nil && !l.scoring && !l.judged && quiet >= 200*time.Millisecond && l.near > 3 {
		l.scoring, l.stale, l.judged = true, false, true
		pcm := slices.Clone(l.audio[max(len(l.audio)-turnWindow, 0):])
		go func() {
			s, err := l.score(ctx, pcm)
			if err != nil {
				s = -1
			}
			l.scores <- s
		}()
	}
	if l.scoring || !l.asked.IsZero() {
		return false
	}
	if !l.settled {
		if l.text == "" && l.near < 6 || quiet < 300*time.Millisecond {
			return false
		}
		if sure := l.sound >= .5 || l.over >= .7 || whole(l.text, 0) > 0; quiet < 800*time.Millisecond && (!sure || l.fresh && (l.needsMore() || oftenMore(l.text))) && !l.crowded() {
			return false
		}
		l.asked = now
		if l.stream.settle() != nil {
			l.asked = time.Time{}
		}
		return false
	}
	return l.text != "" && quiet >= l.patience()
}

// follow passes on the request, and passes on all of it again if they go on.
// wentOn says when they start to, and when that turns out to be nothing.
func (l *listening) follow(ctx context.Context, frames <-chan []byte, soFar, request func(string), wentOn func(bool)) error {
	if l.now == nil {
		l.now = time.Now
	}
	l.began, l.sound, l.scores = l.now(), -1, make(chan float64, 1)
	tick := time.NewTicker(frameTime)
	defer tick.Stop()
	defer func() { l.stream.close() }()
	fall := func(err error) error { // Carries on with Whisper.
		if l.usedBack || l.backup == nil {
			return err
		}
		next := l.backup()
		if next == nil {
			return err
		}
		log.Printf("Live listening stopped, so Whisper takes over: %v", err)
		l.stream.close()
		l.stream, l.usedBack, l.steady = next, true, time.Hour // Whisper says nothing on the way.
		l.text, l.settled, l.asked, l.over = "", false, time.Time{}, 0
		return next.send(l.audio)
	}
	pass := func() {
		l.told, l.toldAt, l.since, l.calls, l.going = l.text, l.now(), 0, 3, false
		request(l.text)
	}
	for {
		var err error
		select {
		case <-ctx.Done():
			return ctx.Err()
		case pcm, open := <-frames:
			if !open {
				return context.Canceled
			}
			if err = l.frame(pcm); l.told != "" && !l.going && l.since >= l.calls {
				l.going = true
				wentOn(true)
			}
		case e := <-l.stream.events():
			if err = e.err; err == nil {
				l.hear(e)
				if soFar != nil && l.told == "" {
					soFar(l.text)
				}
			}
		case s := <-l.scores:
			l.scoring = false
			if !l.stale {
				l.sound = s
			}
		case <-tick.C:
		}
		if err != nil {
			if err = fall(err); err != nil {
				if l.told != "" {
					return nil
				}
				return err
			}
		}
		over, now, heard := l.step(ctx), l.now(), time.Duration(len(l.audio)/frameBytes)*frameTime
		if l.told == "" {
			switch {
			case over, heard >= mostSpeech && l.text != "":
				pass()
			case l.text == "" && now.Sub(l.began) > noWords && l.asked.IsZero() && l.quiet() > time.Second, heard >= mostSpeech:
				return nil
			}
			continue
		}
		if over && l.since > 6 && len(split(l.text)) > len(split(l.told)) {
			pass()
		} else if l.going && l.settled && l.asked.IsZero() && !l.scoring && !l.needsMore() && l.quiet() > time.Second {
			l.going, l.calls = false, l.since+15 // A noise, so it takes more the next time.
			wentOn(false)
		}
		if l.settled && l.quiet() >= l.linger() || now.Sub(l.toldAt) > mostMore || heard >= 2*mostSpeech {
			return nil
		}
	}
}

// goesOn adds what only matters while somebody is still speaking: these words
// can end a request, but here more has always followed.
func goesOn(text string) bool {
	w := commandWords(text)
	if len(w) == 0 {
		return false
	}
	if k := split(text).keys(); halfSaid[w.keys()] || k == "can i have" || k == "could i have" || k == "do i have" {
		return true
	}
	last := w[len(w)-1].key
	if len(w) > 2 && (w[len(w)-1:].opens(takingBackWords) > 0 || w[len(w)-2:].keys() == "i mean") {
		return true // "Set a timer for ten, no…"
	}
	if len(w) == 1 {
		return false
	}
	if halfEnds := w.closes(unfinished); halfEnds > 0 || w[0].key == "how" && makes[last] {
		return true // "Volume down, and can you also", "how do I make".
	}
	before := w[len(w)-2].key
	switch {
	case last == "any", (last == "at" || last == "in" && (w[0].key == "get" || w[0].key == "wake" || w[0].key == "set")) && !isQuestion(w), last == "next" && len(w) > 2 && (before == "the" || strings.ContainsAny(w[len(w)-2].raw, "'’")),
		last == "what" && (w[0].key == "tell" || w[0].key == "show"),
		auxiliaries[last] && (asksFor[w[0].key] || w[0].key == "how"):
		return true // "Do I have any", "can I have", "which teams are".
	}
	return (last == "in" || last == "at" || last == "on") && isQuestion(w) && len(w) > 2 && !lampWords[w[len(w)-2].key] && w[len(w)-2].key != "it" && w[len(w)-2].key != "tv" && w[0].key != "is" && w[0].key != "are"
}

// oftenMore is for words that can be a whole request, but usually get a detail:
// "what's a good recipe… for banana bread". They only wait a little longer.
func oftenMore(text string) bool {
	w := commandWords(text)
	if len(w) < 2 {
		return false
	}
	if _, untimed := entryCommand(text); untimed {
		return true // "Let everyone in… for 4 hours."
	}
	if k := w.keys(); k == "play that song" || k == "play this song" || k == "play the one" {
		return true
	}
	if x, _, _, ok := planAsked(text, time.Now()); ok && !x.Do && !x.Alarm && x.Text == "" {
		return true // "Remind me at 9:30… to take out the trash."
	}
	if !detailed[w[len(w)-1].key] || !isQuestion(w) && w.opens(looksFor) == 0 {
		return false
	}
	return slices.ContainsFunc(w[:len(w)-1], func(x word) bool {
		return articles[x.key] || x.key == "any" || x.key == "some" || x.key == "good" || x.key == "best"
	})
}

var (
	unfinished = phrases("can you", "could you", "would you", "can you also", "could you also", "can you please", "remind me", "put on some", "do you know", "the song that goes", "the song that goes like", "the one that goes", "the one that goes like",
		"when the timer", "when the timer is", "when the door", "when this song", "when the song", "when the music", "when the tv", "when its", "as soon as", "once the timer", "after the timer is")
	makes    = set("make", "cook", "bake", "fix", "spell", "pronounce")
	detailed = set("recipe", "recipes", "way", "place", "places", "difference", "capital", "population", "definition", "meaning", "distance")
	looksFor = phrases("find", "give me", "get me", "show me", "tell me", "look up", "search for", "i need", "i want", "id like", "do you have")
)

var takingBackWords = phrases("no", "sorry", "actually", "wait")

var auxiliaries = set("is", "are", "was", "were", "do", "does", "did", "can", "could", "will", "would", "should", "has")

var halfSaid = set("turn on", "turn off", "switch on", "switch off", "turn on the kitchen", "turn off the kitchen", "turn up", "turn down", "tell me", "show me", "add", "call", "text", "put", "set", "turn", "start", "stop the", "cancel the", "make", "change", "is", "are", "what", "who won", "unlock", "open", "let", "let everyone", "let everybody", "buzz", "how do", "how does", "how far", "how long", "how old", "how big", "search the web for", "look up")

/* ---------- Whisper ---------- */

type onceStream struct {
	ctx   context.Context
	ears  transcriber
	out   chan earEvent
	audio []byte
}

func onceEars(ctx context.Context, ears transcriber) earStream {
	return &onceStream{ctx: ctx, ears: ears, out: make(chan earEvent, 4)}
}

func (s *onceStream) send(pcm []byte) error   { s.audio = append(s.audio, pcm...); return nil }
func (s *onceStream) events() <-chan earEvent { return s.out }
func (s *onceStream) resume() error           { return nil }
func (s *onceStream) close()                  {}
func (s *onceStream) settle() error {
	pcm := slices.Clone(s.audio)
	if len(pcm) < minHeard {
		pcm = append(pcm, make([]byte, minHeard-len(pcm))...)
	}
	go func() {
		text, err := s.ears(s.ctx, pcm)
		select {
		case s.out <- earEvent{text: heard(text), settled: true, err: err}:
		case <-s.ctx.Done():
		}
	}()
	return nil
}

/* ---------- Page ---------- */

// listenTo follows one request from the browser's microphone. The page sends
// 32 ms of sound at a time, and gets the words so far and then the request.
func (p *panel) listenTo(w http.ResponseWriter, r *http.Request, _ *session) {
	if !sameOrigin(r) {
		fail(w, http.StatusForbidden, "This request came from another site.")
		return
	}
	if p.hears == nil {
		fail(w, http.StatusConflict, "Live listening isn't set up.")
		return
	}
	up := websocket.Upgrader{HandshakeTimeout: 3 * time.Second, CheckOrigin: sameOrigin}
	c, err := up.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	defer c.Close()
	c.SetReadLimit(64 << 10)
	ctx, cancel := context.WithTimeout(context.Background(), 2*mostSpeech+15*time.Second)
	defer cancel()
	frames := make(chan []byte, 1024)
	go func() {
		defer close(frames)
		for {
			c.SetReadDeadline(time.Now().Add(5 * time.Second))
			kind, data, err := c.ReadMessage()
			if err != nil || kind != websocket.BinaryMessage {
				return
			}
			for len(data) >= frameBytes {
				select {
				case frames <- data[:frameBytes:frameBytes]:
				case <-ctx.Done():
					return
				}
				data = data[frameBytes:]
			}
		}
	}()
	tell := func(m map[string]any) {
		c.SetWriteDeadline(time.Now().Add(2 * time.Second))
		c.WriteJSON(m)
	}
	stream := newLateStream(ctx, p.hears.open)
	p.chat.mu.Lock()
	last := p.chat.lastText
	p.chat.mu.Unlock()
	l := &listening{stream: stream, score: p.turns, answer: last, steady: p.hears.steady}
	if p.voices != nil {
		l.voice = p.voices.listener()
	}
	if p.ears != nil && p.earsLocal {
		l.backup = func() earStream { return onceEars(ctx, p.ears) }
	}
	first := ""
	err = l.follow(ctx, frames, func(s string) {
		p.prepareFor(s)
		tell(map[string]any{"so_far": s})
	}, func(s string) {
		if s = heard(s); first != "" {
			tell(map[string]any{"whole": s, "second": added(first, s), "ago": l.quiet().Milliseconds()})
			return
		}
		first = s
		by := p.hears.name
		if l.usedBack {
			by = "Whisper"
		}
		tell(map[string]any{"text": s, "ago": l.quiet().Milliseconds(), "sound": l.sound, "by": by, "crowd": l.others > 15})
	}, func(more bool) { tell(map[string]any{"more": more}) })
	if err != nil && !errors.Is(err, context.Canceled) {
		tell(map[string]any{"error": "Venus couldn't listen just now. Check the internet connection."})
		p.hub.log("bad", "%s couldn't listen: %v", p.hears.name, err)
		return
	}
	tell(map[string]any{"done": true})
}

// prepareFor connects to Gemini and to the voice that will answer these words,
// while they are still being said. Quick commands leave no time for that later.
func (p *panel) prepareFor(text string) {
	if p.early != nil && text != "" {
		p.early()
	}
	if _, named := forMommy(text); named {
		prepare(p.voiceNamed(mommy))
	} else if text != "" {
		prepare(p.voiceNow())
	}
}

// added is what whole has after first.
func added(first, whole string) string {
	w := split(whole)
	return w[min(len(split(first)), len(w)):].raw()
}

// lateStream takes sound while the connection is still being made.
type lateStream struct {
	in     chan func(earStream) error
	out    chan earEvent
	cancel context.CancelFunc
}

func newLateStream(ctx context.Context, open func(context.Context) (earStream, error)) earStream {
	ctx, cancel := context.WithCancel(ctx)
	s := &lateStream{in: make(chan func(earStream) error, 4096), out: make(chan earEvent, 64), cancel: cancel}
	broken := func(err error) {
		select {
		case s.out <- earEvent{err: err}:
		case <-ctx.Done():
		}
	}
	go func() {
		real, err := open(ctx)
		if err != nil {
			broken(err)
			return
		}
		defer real.close()
		go func() {
			for {
				select {
				case e := <-real.events():
					select {
					case s.out <- e:
					case <-ctx.Done():
						return
					}
					if e.err != nil {
						return
					}
				case <-ctx.Done():
					return
				}
			}
		}()
		for {
			select {
			case do := <-s.in:
				if err := do(real); err != nil {
					broken(err)
					return
				}
			case <-ctx.Done():
				return
			}
		}
	}()
	return s
}

func (s *lateStream) put(do func(earStream) error) error {
	select {
	case s.in <- do:
		return nil
	default:
		return errors.New("the speech service is too slow")
	}
}
func (s *lateStream) send(pcm []byte) error {
	return s.put(func(r earStream) error { return r.send(pcm) })
}
func (s *lateStream) settle() error           { return s.put(func(r earStream) error { return r.settle() }) }
func (s *lateStream) resume() error           { return s.put(func(r earStream) error { return r.resume() }) }
func (s *lateStream) events() <-chan earEvent { return s.out }
func (s *lateStream) close()                  { s.cancel() }

/* ---------- Services ---------- */

// wsStream is what both services share.
type wsStream struct {
	c    *websocket.Conn
	out  chan earEvent
	ctx  context.Context
	hold []byte
}

const earChunk = 2560 // 80 ms, which Deepgram asks for.

func (s *wsStream) events() <-chan earEvent { return s.out }
func (s *wsStream) close()                  { s.c.Close() }

func (s *wsStream) write(kind int, data []byte) error {
	s.c.SetWriteDeadline(time.Now().Add(4 * time.Second))
	return s.c.WriteMessage(kind, data)
}

// chunks passes on whole chunks, or everything.
func (s *wsStream) chunks(pcm []byte, all bool, pass func([]byte) error) error {
	s.hold = append(s.hold, pcm...)
	for len(s.hold) >= earChunk || all && len(s.hold) > 0 {
		n := min(len(s.hold), earChunk)
		if err := pass(s.hold[:n]); err != nil {
			return err
		}
		s.hold = append([]byte(nil), s.hold[n:]...)
	}
	return nil
}

func (s *wsStream) read(understand func([]byte) (earEvent, bool)) {
	for {
		_, data, err := s.c.ReadMessage()
		e, ok := earEvent{err: err}, true
		if err == nil {
			e, ok = understand(data)
		}
		if !ok {
			continue
		}
		select {
		case s.out <- e:
		case <-s.ctx.Done():
			return
		}
		if e.err != nil {
			return
		}
	}
}

func dialEars(ctx context.Context, url string, h http.Header) (*wsStream, error) {
	d := websocket.Dialer{HandshakeTimeout: 4 * time.Second, Proxy: http.ProxyFromEnvironment}
	c, res, err := d.DialContext(ctx, url, h)
	if err != nil {
		if res != nil {
			switch res.StatusCode {
			case 401, 403:
				return nil, denied
			case 402:
				return nil, noCredit
			case 429:
				return nil, quota
			}
		}
		return nil, unavailable // The address can hold the key, so the reason isn't repeated.
	}
	c.SetReadLimit(1 << 20)
	s := &wsStream{c: c, out: make(chan earEvent, 64), ctx: ctx}
	context.AfterFunc(ctx, func() { c.Close() })
	return s, nil
}

func asJSON(v any) []byte { b, _ := json.Marshal(v); return b }

// earWords are what people say to Venus that is easily heard as something else.
var earWords = []string{"Venus", "lights", "kitchen lights", "living room", "light two", "timer", "volume up", "volume down", "dim", "Netflix", "YouTube", "Spotify", "playlist", "remind me", "board"}

// earsForVoice is for the Pi, where Voice has Whisper itself. VENUS_EARS=whisper
// keeps the sound there.
func earsForVoice() *liveEars {
	choice := os.Getenv("VENUS_EARS")
	if choice == "" {
		choice = "google"
	}
	ears := liveEarsFromEnv(choice, geminiKeys(), keyFromEnv("VENUS_DEEPGRAM_KEY_FILE"), nil)
	if ears != nil {
		log.Printf("%s turns spoken requests into words. VENUS_EARS=whisper keeps their sound on this computer.", ears.name)
	}
	return ears
}

// liveEarsFromEnv picks who listens: google, deepgram, or whisper on this computer.
func liveEarsFromEnv(choice string, google []string, deepgram string, whisper transcriber) *liveEars {
	switch strings.ToLower(strings.TrimSpace(choice)) {
	case "google", "gemini":
		if len(google) > 0 {
			return googleEars(googleEarsURL, earWords, google...)
		}
	case "deepgram", "flux":
		if deepgram != "" {
			return deepgramEars(deepgramURL, deepgram, earWords)
		}
	case "whisper":
		if whisper != nil {
			return &liveEars{name: "Whisper", local: true, steady: time.Hour, open: func(ctx context.Context) (earStream, error) { return onceEars(ctx, whisper), nil }}
		}
	}
	return nil
}
