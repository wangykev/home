package main

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

type fakeStream struct {
	sent, settles, resumes int
	out                    chan earEvent
}

func (f *fakeStream) send(pcm []byte) error   { f.sent += len(pcm); return nil }
func (f *fakeStream) settle() error           { f.settles++; return nil }
func (f *fakeStream) resume() error           { f.resumes++; return nil }
func (f *fakeStream) events() <-chan earEvent { return f.out }
func (f *fakeStream) close()                  {}

func tone(level int16) []byte {
	b := make([]byte, frameBytes)
	for i := 0; i < len(b); i += 4 {
		binary.LittleEndian.PutUint16(b[i:], uint16(level))
		binary.LittleEndian.PutUint16(b[i+2:], uint16(-level))
	}
	return b
}

// room plays frames to a listening on a clock of its own.
type room struct {
	t      *testing.T
	l      *listening
	stream *fakeStream
	at     time.Time
	score  float64
	words  string // What the service answers settle with.
	passed int
}

func newRoom(t *testing.T, score float64) *room {
	r := &room{t: t, stream: &fakeStream{out: make(chan earEvent, 8)}, at: time.Now(), score: score}
	r.l = &listening{stream: r.stream, steady: 1500 * time.Millisecond, sound: -1, scores: make(chan float64, 1), now: func() time.Time { return r.at },
		voice: func(pcm []byte) (float64, error) {
			if loudness(pcm) > .01 {
				return .9, nil
			}
			return .05, nil
		},
		score: func(context.Context, []byte) (float64, error) { return r.score, nil }}
	return r
}

// play returns how long it took until the request was over, or 0.
func (r *room) play(level int16, long time.Duration) time.Duration {
	r.t.Helper()
	for d := frameTime; d <= long; d += frameTime {
		r.at = r.at.Add(frameTime)
		settles := r.stream.settles
		if err := r.l.frame(tone(level)); err != nil {
			r.t.Fatal(err)
		}
		over := r.l.step(context.Background())
		if r.l.scoring {
			r.l.sound, r.l.scoring = <-r.l.scores, false
		}
		if r.stream.settles > settles {
			r.l.hear(earEvent{text: r.words, settled: true})
		}
		if over {
			return d
		}
	}
	return 0
}

func TestListeningEnds(t *testing.T) {
	for _, c := range []struct {
		words    string
		score    float64
		from, to time.Duration
	}{
		{"What time is it in Tokyo?", .98, 400, 600},
		{"Turn off the lights.", .02, 400, 900}, // The words are enough.
		{"Set a timer for", .98, 3900, 4200},
		{"Set a timer for ten, no", .98, 3900, 4200},
		{"Tell me about the", .01, 3900, 4200},
		{"What's a good recipe", .97, 1500, 1700},
		{"What's a good recipe for banana bread?", .97, 400, 600},
	} {
		r := newRoom(t, c.score)
		r.words = c.words
		r.play(3000, time.Second)
		got := r.play(20, 6*time.Second)
		if got < c.from*time.Millisecond || got > c.to*time.Millisecond {
			t.Errorf("%q ended after %v, not %d to %d ms", c.words, got, c.from, c.to)
		}
	}
}

func TestListeningWaitsThroughAPause(t *testing.T) {
	r := newRoom(t, .05)
	r.words = "What's the weather in"
	r.play(3000, time.Second)
	if r.play(20, 2*time.Second) != 0 || r.stream.settles != 1 {
		t.Fatalf("it didn't wait, or asked %d times", r.stream.settles)
	}
	r.score, r.words = .97, "What's the weather in Paris?"
	r.play(3000, 500*time.Millisecond)
	if r.stream.resumes != 1 || r.l.sound != -1 {
		t.Fatalf("carrying on wasn't noticed: %d, %v", r.stream.resumes, r.l.sound)
	}
	if got := r.play(20, 2*time.Second); got == 0 || got > 600*time.Millisecond || r.l.text != r.words {
		t.Fatalf("ended after %v with %q", got, r.l.text)
	}
}

// A TV goes on after the speaker, so there never is a silence.
func TestListeningOverATV(t *testing.T) {
	r := newRoom(t, .9)
	r.words = "Set a timer for ten minutes."
	r.play(600, 300*time.Millisecond)
	r.play(5000, 1500*time.Millisecond)
	if got := r.play(700, 3*time.Second); got == 0 || got > time.Second {
		t.Fatalf("ended after %v", got)
	}
}

// Without words that can be trusted in time, no news from the service is silence.
func TestListeningInSteadyNoise(t *testing.T) {
	r := newRoom(t, .9)
	r.l.voice = func([]byte) (float64, error) { return .9, nil }
	r.words = "What time is it?"
	r.play(3000, time.Second)
	r.l.hear(earEvent{text: "What time is it"})
	if got := r.play(3000, 4*time.Second); got < 1400*time.Millisecond || got > 2*time.Second {
		t.Fatalf("ended after %v", got)
	}
}

func TestFollowPassesOnBothParts(t *testing.T) {
	stream := &fakeStream{out: make(chan earEvent, 8)}
	l := &listening{stream: stream, steady: time.Hour, score: func(context.Context, []byte) (float64, error) { return .9, nil },
		voice: func(pcm []byte) (float64, error) { return min(loudness(pcm)*20, 1), nil }}
	frames := make(chan []byte)
	var mu sync.Mutex
	words := "Add milk"
	go func() {
		defer close(frames)
		for i := range 2000 {
			level := int16(20)
			if i < 25 || i >= 60 && i < 85 {
				level = 3000
			}
			if i == 62 {
				mu.Lock()
				words = "Add milk and eggs"
				mu.Unlock()
			}
			if i%3 == 0 {
				mu.Lock()
				stream.out <- earEvent{text: words, settled: true}
				mu.Unlock()
			}
			select {
			case frames <- tone(level):
			case <-time.After(3 * time.Second):
				return
			}
			time.Sleep(time.Millisecond)
		}
	}()
	// A frame a millisecond, so the clock runs 32 times faster.
	from := time.Now()
	l.now = func() time.Time { return from.Add(time.Since(from) * 32) }
	var got []string
	var went []bool
	if err := l.follow(context.Background(), frames, nil, func(s string) { got = append(got, s) }, func(on bool) { went = append(went, on) }); err != nil {
		t.Fatal(err)
	}
	if strings.Join(got, "|") != "Add milk|Add milk and eggs" || len(went) == 0 || !went[0] {
		t.Fatalf("got %q, went on %v", got, went)
	}
}

func TestFollowStopsAfterSilence(t *testing.T) {
	for score, want := range map[float64]time.Duration{.9: mayGoOn, .03: mayGoOnMid} {
		stream := &fakeStream{out: make(chan earEvent, 8)}
		l := &listening{stream: stream, steady: time.Hour, score: func(context.Context, []byte) (float64, error) { return score, nil },
			voice: func(pcm []byte) (float64, error) { return min(loudness(pcm)*20, 1), nil }}
		frames := make(chan []byte)
		ctx, cancel := context.WithCancel(context.Background())
		go func() {
			for i := range 2000 {
				level := int16(20)
				if i < 25 {
					level = 3000
				}
				if i%3 == 0 {
					select {
					case stream.out <- earEvent{text: "Add milk", settled: true}:
					case <-ctx.Done():
						return
					}
				}
				select {
				case frames <- tone(level):
				case <-ctx.Done():
					return
				}
				time.Sleep(time.Millisecond)
			}
		}()
		from := time.Now()
		l.now = func() time.Time { return from.Add(time.Since(from) * 20) }
		asked := 0
		err := l.follow(ctx, frames, nil, func(string) { asked++ }, func(bool) {})
		cancel()
		if got := l.quiet(); err != nil || asked != 1 || got < want || got > want+time.Second {
			t.Errorf("score %v: asked %d times and stopped after %v, want %v (%v)", score, asked, got, want, err)
		}
	}
}

func TestFollowFallsBackToWhisper(t *testing.T) {
	broken := &fakeStream{out: make(chan earEvent, 1)}
	broken.out <- earEvent{err: quota}
	heardAll := 0
	l := &listening{stream: broken, steady: time.Second, score: func(context.Context, []byte) (float64, error) { return .9, nil },
		voice: func(pcm []byte) (float64, error) { return min(loudness(pcm)*20, 1), nil }}
	l.backup = func() earStream {
		return onceEars(context.Background(), func(_ context.Context, pcm []byte) (string, error) {
			heardAll = len(pcm)
			return "What time is it?", nil
		})
	}
	frames := make(chan []byte, 400)
	for i := range 400 {
		if i < 30 {
			frames <- tone(3000)
		} else {
			frames <- tone(20)
		}
	}
	got := ""
	if err := l.follow(context.Background(), frames, nil, func(s string) { got = s }, func(bool) {}); err != nil {
		t.Fatal(err)
	}
	if got != "What time is it?" || !l.usedBack || heardAll < 30*frameBytes {
		t.Fatalf("%q, %v, %d bytes", got, l.usedBack, heardAll)
	}
}

func TestGoesOn(t *testing.T) {
	for _, s := range []string{"Turn on the", "Do I have any", "Can I have", "Which teams are", "Set up an alarm clock at", "Get me up in", "What is Trump's next", "Tell me what", "Set a timer for ten, no", "Set a timer for ten, I mean", "Who won", "How do I make", "Volume down and can you also", "Volume down and can you also remind me", "Play the song that goes like", "Put on some"} {
		if !goesOn(s) && trailing(s) == 0 {
			t.Errorf("%q needs more", s)
		}
	}
	for _, s := range []string{"Turn the lights on", "Play next", "What's next?", "What time is it?", "Who are you?", "Do you know who they are?", "Stop", "Turn it on", "Is anyone in?", "Tell me what time it is", "No", "What do you have?", "Lights", "What's a good recipe", "How do I make pasta", "What kind do they make"} {
		if goesOn(s) {
			t.Errorf("%q is whole", s)
		}
	}
}

func TestOftenMore(t *testing.T) {
	for text, want := range map[string]bool{
		"What's a good recipe": true, "What is a good recipe?": true, "Can you find me a recipe?": true, "What's the best way": true, "What's the capital?": true, "Play that song": true, "Remind me at 9:30": true, "Remind me tomorrow": true,
		"What's a good recipe for banana bread": false, "Show me the recipe for pasta": false, "No way": false, "By the way": false, "Remind me at 9:30 to call mom": false, "Set an alarm for 7 am": false, "What's the weather": false,
		"Volume down": false, "Show me the ingredients": false, "Tell me a joke": false, "Recipe": false, "Turn off the lights": false, "": false,
	} {
		if oftenMore(text) != want {
			t.Errorf("%q = %v", text, !want)
		}
	}
}

func TestAdded(t *testing.T) {
	for _, c := range [][3]string{{"Turn off the lights.", "Turn off the lights and lock the door.", "and lock the door"}, {"Add milk", "Add milk", ""}, {"One two three", "One", ""}} {
		if got := added(c[0], c[1]); got != c[2] {
			t.Errorf("added(%q, %q) = %q", c[0], c[1], got)
		}
	}
}

func service(t *testing.T, talk func(n int, c *websocket.Conn)) string {
	var mu sync.Mutex
	n := 0
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := (&websocket.Upgrader{}).Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer c.Close()
		mu.Lock()
		n++
		mine := n
		mu.Unlock()
		talk(mine, c)
	}))
	t.Cleanup(s.Close)
	return "ws" + strings.TrimPrefix(s.URL, "http")
}

func next(t *testing.T, s earStream) earEvent {
	t.Helper()
	select {
	case e := <-s.events():
		return e
	case <-time.After(3 * time.Second):
		t.Fatal("nothing came back")
		return earEvent{}
	}
}

// Google gives final words once for each connection, so the second has to hear
// everything from the beginning.
func TestGoogleHearsEverythingAgain(t *testing.T) {
	address := service(t, func(n int, c *websocket.Conn) {
		sound := 0
		for {
			_, data, err := c.ReadMessage()
			if err != nil {
				return
			}
			var m struct {
				Setup         json.RawMessage
				RealtimeInput struct {
					Audio       *struct{ Data []byte }
					ActivityEnd *struct{}
				}
			}
			json.Unmarshal(data, &m)
			switch {
			case m.Setup != nil:
				c.WriteJSON(map[string]any{"setupComplete": map[string]any{}})
			case m.RealtimeInput.Audio != nil:
				sound += len(m.RealtimeInput.Audio.Data)
				if n == 2 && sound == earChunk {
					c.WriteJSON(map[string]any{"serverContent": map[string]any{"interimInputTranscription": map[string]any{"text": "Add"}}})
				}
			case m.RealtimeInput.ActivityEnd != nil && n == 1:
				c.WriteJSON(map[string]any{"serverContent": map[string]any{"inputTranscription": map[string]any{"text": "Add milk"}}})
			case m.RealtimeInput.ActivityEnd != nil:
				if sound != 6*frameBytes {
					c.WriteJSON(map[string]any{"serverContent": map[string]any{"inputTranscription": map[string]any{"text": "missed some"}}})
				} else {
					c.WriteJSON(map[string]any{"serverContent": map[string]any{"inputTranscription": map[string]any{"text": "Add milk and eggs"}}})
				}
			}
		}
	})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s, err := googleEars(address, nil, "key").open(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for range 3 {
		s.send(tone(100))
	}
	s.settle()
	if e := next(t, s); e.text != "Add milk" || !e.settled {
		t.Fatalf("%+v", e)
	}
	s.send(tone(100)) // Silence isn't sent until they go on.
	s.resume()
	s.send(tone(100))
	s.send(tone(100))
	s.settle()
	if e := next(t, s); e.text != "Add milk and eggs" || !e.settled { // And "Add" alone isn't passed on.
		t.Fatalf("%+v", e)
	}
}

func TestDeepgramSaysWhatItHasHeard(t *testing.T) {
	address := service(t, func(_ int, c *websocket.Conn) {
		sound := 0
		say := func(event, text string) {
			c.WriteJSON(map[string]any{"type": "TurnInfo", "event": event, "transcript": text, "audio_window_end": float64(sound) / 32000, "end_of_turn_confidence": .8})
		}
		for {
			kind, data, err := c.ReadMessage()
			if err != nil {
				return
			}
			if kind != websocket.BinaryMessage || len(data) != earChunk {
				c.WriteJSON(map[string]any{"type": "Error", "description": "wrong size"})
				continue
			}
			sound += len(data)
			switch sound / earChunk {
			case 1:
				say("EndOfTurn", "Turn on")
			case 2, 3:
				say("Update", "the light")
			case 6:
				say("Update", "the lights.")
			}
		}
	})
	s, err := deepgramEars(address, "key", earWords).open(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer s.close()
	for range 5 {
		s.send(tone(100))
	}
	s.settle()
	for _, want := range []earEvent{{text: "Turn on", over: .8}, {text: "Turn on the light", over: .8}, {text: "Turn on the light", over: .8}, {text: "Turn on the lights.", over: .8, settled: true}} {
		if e := next(t, s); e != want {
			t.Fatalf("got %+v, not %+v", e, want)
		}
	}
}

func TestEarsRefuse(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusUnauthorized) }))
	defer s.Close()
	_, err := deepgramEars("ws"+strings.TrimPrefix(s.URL, "http"), "secret", nil).open(context.Background())
	if !errors.Is(err, denied) {
		t.Fatal(err)
	}
}

func TestListenNeedsThisSite(t *testing.T) {
	p := &panel{panelConfig: panelConfig{hears: &liveEars{}}}
	for _, c := range []struct {
		origin string
		hears  *liveEars
		want   int
	}{{"http://evil.example", p.hears, http.StatusForbidden}, {"http://localhost", nil, http.StatusConflict}} {
		p.hears = c.hears
		r := httptest.NewRequest("GET", "http://localhost/api/listen", nil)
		r.Header.Set("Origin", c.origin)
		w := httptest.NewRecorder()
		p.listenTo(w, r, nil)
		if w.Code != c.want {
			t.Errorf("%s: %d, not %d", c.origin, w.Code, c.want)
		}
	}
}

// readied counts how often a voice was told to get ready.
type readied struct {
	slowVoice
	times atomic.Int32
}

func (v *readied) prepare() { v.times.Add(1) }

// Without this, Jessica starts 0.1 seconds later after every quick command.
func TestVoiceGetsReadyWhileYouTalk(t *testing.T) {
	stream := &fakeStream{out: make(chan earEvent, 8)}
	usual, other := &readied{}, &readied{}
	p := newPanel(panelConfig{hears: &liveEars{name: "Google", steady: time.Hour, open: func(context.Context) (earStream, error) { return stream, nil }}})
	p.mouth, p.mommy = usual, other
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { p.listenTo(w, r, nil) }))
	defer server.Close()
	c, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(server.URL, "http"), http.Header{"Origin": {server.URL}})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	soFar := func(text string) {
		t.Helper()
		stream.out <- earEvent{text: text}
		c.WriteMessage(websocket.BinaryMessage, make([]byte, frameBytes))
		c.SetReadDeadline(time.Now().Add(5 * time.Second))
		for {
			var m map[string]any
			if err := c.ReadJSON(&m); err != nil {
				t.Fatal(err)
			}
			if m["so_far"] == text {
				return
			}
		}
	}
	if soFar("Turn off"); usual.times.Load() == 0 || other.times.Load() != 0 {
		t.Errorf("got ready %d and %d times", usual.times.Load(), other.times.Load())
	}
	if soFar("Mommy, turn off"); other.times.Load() == 0 {
		t.Error("the other voice didn't get ready")
	}
}
