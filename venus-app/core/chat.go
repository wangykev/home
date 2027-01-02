package main

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"sync/atomic"
	"time"
	"unicode"

	"github.com/gorilla/websocket"
)

type chatEvent struct {
	Type   string `json:"type"`
	ID     string `json:"session_id"`
	Reason string `json:"reason"`
	Text   string `json:"text"`

	Times map[string]float64 `json:"times,omitempty"` // With "played", what Voice timed.
	Score float64            `json:"score,omitempty"` // With "sound", what Smart Turn says, or -1.
	First string             `json:"first,omitempty"` // With "ask", what they had asked before they carried on.
	Also  bool               `json:"also,omitempty"`  // With "ask", it was added to what Venus is saying.
}

const ringCheck = 300 * time.Millisecond
const speechBatch = 3200             // 100 ms, under Voice's 4096-byte message limit.
const firstBatch = 640               // 20 ms, so the first sound doesn't wait for more.
const maxShown = 3000                // Bytes of an answer Voice prints, under the same limit. All of it is spoken.
const maxSpeech = 4 * 60 * 16000 * 2 // Four minutes, longer than any allowed answer.

// speak sends one answer's audio, then tts_end, even after a failure.
func speak(ctx context.Context, c *wire, voice speechSynthesizer, id, text string) error {
	end := map[string]string{"type": "tts_end", "session_id": id}
	send := func(kind int, data []byte) error { return c.send(kind, data, 3*time.Second) }
	clock := timelineOf(ctx)
	audio, err := voice.Synthesize(ctx, text)
	if err == nil {
		defer audio.Close()
		batch := make([]byte, speechBatch)
		for total := 0; err == nil && total < maxSpeech; {
			var n int
			size := speechBatch
			if total < speechBatch {
				size = firstBatch
			}
			n, err = io.ReadFull(audio, batch[:size])
			n -= n % 2
			total += n
			if n > 0 {
				if e := send(websocket.BinaryMessage, batch[:n]); e != nil {
					return e
				}
				if total == n {
					clock.mark("first sound sent")
				}
			}
		}
	}
	if ctx.Err() != nil {
		end["reason"] = "stopped"
	} else if err != nil && err != io.EOF && err != io.ErrUnexpectedEOF {
		end["reason"] = err.Error()
	}
	clock.mark("last sound sent")
	data, err := json.Marshal(end)
	if err != nil {
		return err
	}
	return send(websocket.TextMessage, data)
}

// listener answers what Voice heard.
type listener struct {
	// ask returns the answer. quiet means it isn't spoken.
	ask   func(ctx context.Context, q spokenAsk) (answer string, quiet bool, err error)
	reset func()                            // Voice went back to waiting for a wake.
	watch func(state string, finished bool) // Hears each state change, for the web panel.

	ringing func() bool                        // Whether a timer is ringing. nil when there are no timers.
	words   func(text string) (wait, ends int) // What the words of a pause deserve. nil settles nothing.
	times   *latencyLog                        // Where each question's timing goes. nil keeps none.

	early  func()                                                    // Connects to Gemini. May be nil.
	listen func(context.Context) *listening                          // Hears a request as it is spoken. nil leaves it to Whisper.
	mend   func(ctx context.Context, text string, crowd bool) string // Puts corrections right. May be nil.

	carry   carrier         // Judges what they add to a request. nil ignores it.
	notices <-chan notice   // What to say when nobody asked. May be nil.
	speaks  func(bool)      // Hears whether notices can be said. May be nil.
	wakes   <-chan struct{} // Somebody pressed the page's button. May be nil.
}

// chatHandler is the foreground trial, with its own short history and no tools.
func chatHandler(token string, respond responder, voice speechSynthesizer) http.HandlerFunc {
	return voiceSocket(token, func(c *websocket.Conn) {
		c.SetReadDeadline(time.Now().Add(3 * time.Second))
		_, first, err := c.ReadMessage()
		if err != nil {
			return
		}
		d := dialogue{respond: respond}
		serveText(c, first, voice, listener{
			ask: func(ctx context.Context, q spokenAsk) (string, bool, error) {
				answer, err := d.ask(ctx, q.text, q.follow)
				if err != nil {
					d.history = nil
				}
				return answer, false, err
			},
			reset: func() { d.history = nil },
			watch: func(string, bool) {},
		})
	})
}

// serveText talks to a Voice that transcribes locally, starting with its hello.
// voice is nil when Core has no speech provider. Voice must also ask for speech.
func serveText(conn *websocket.Conn, first []byte, voice speechSynthesizer, l listener) {
	c := &wire{Conn: conn}
	var hello struct {
		Type         string
		Version      int
		Capabilities []string
	}
	if json.Unmarshal(first, &hello) != nil || hello.Type != "hello" || hello.Version != 1 ||
		len(hello.Capabilities) == 0 || hello.Capabilities[0] != "text" {
		return
	}
	speaks, rings, listens := false, false, false
	for _, name := range hello.Capabilities[1:] {
		switch {
		case name == "tts" && !speaks:
			speaks = true
		case name == "ring" && !rings:
			rings = true
		case name == "listen" && !listens:
			listens = true
		default:
			return
		}
	}
	capabilities := []string{"text"}
	if !speaks {
		voice = nil
	} else if voice != nil {
		capabilities = append(capabilities, "tts")
	}
	if rings = rings && l.ringing != nil; rings {
		capabilities = append(capabilities, "ring")
	}
	adds := listens // It also knows lines before an answer, and notices.
	if listens = listens && l.listen != nil; listens {
		capabilities = append(capabilities, "listen")
	}
	// The three-second deadline protects hello only. A foreground trial
	// can wait for a wake for its entire duration. Voice pings every 3s.
	refresh := func() error { return c.SetReadDeadline(time.Now().Add(12 * time.Second)) }
	if refresh() != nil {
		return
	}
	pong := c.PingHandler()
	c.SetPingHandler(func(data string) error {
		if err := refresh(); err != nil {
			return err
		}
		return pong(data)
	})
	if c.tell(map[string]any{"type": "ready", "version": 1, "capabilities": capabilities}) != nil {
		return
	}
	notices := l.notices
	if !adds || voice == nil {
		notices = nil
	} else if l.speaks != nil {
		l.speaks(true)
		defer l.speaks(false)
	}
	wakes := l.wakes
	if !adds {
		wakes = nil
	}
	l.watch(voiceIdle, false)
	defer l.watch(voiceOffline, false)

	// A single read loop detects disconnects even while an HTTP call is in flight.
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	events := make(chan chatEvent, 1)
	now := &saying{}
	var capturing atomic.Bool // Somebody is saying a request.
	live := &liveVoice{open: l.listen, tell: func(m map[string]any) {
		if m["type"] == "listened" && capturing.Swap(false) && m["text"] == "" {
			l.watch(voiceIdle, false)
		}
		if m["type"] == "listened" && m["text"] != "" {
			prepare(voice)
			if m["crowd"] == true {
				now.mu.Lock()
				now.crowded, _ = m["session_id"].(string)
				now.mu.Unlock()
			}
		}
		if c.tell(m) != nil {
			cancel()
		}
	}, soon: func() {
		prepare(voice)
		if l.early != nil {
			l.early()
		}
	}}
	if l.carry != nil {
		live.more = func(id, first, second, whole string) map[string]any {
			return now.judge(ctx, l.carry, id, first, second, whole)
		}
	}
	go func() {
		defer cancel()
		for {
			kind, data, err := c.ReadMessage()
			if err == nil && kind == websocket.BinaryMessage && listens {
				live.frame(data)
				if refresh() != nil {
					return
				}
				continue
			}
			var m chatEvent
			if err != nil || kind != websocket.TextMessage || json.Unmarshal(data, &m) != nil {
				return
			}
			if listens && (m.Type == "listen" || m.Type == "listen_end" || m.Type == "sound") {
				switch {
				case m.Type == "sound":
					live.sounded(m.ID, m.Score)
				case m.Type == "listen_end":
					live.end()
					if capturing.Swap(false) {
						l.watch(voiceIdle, false)
					}
				case !turnPattern.MatchString(m.ID):
					return
				default:
					capturing.Store(true)
					l.watch(voiceCapturing, false)
					live.begin(ctx, m.ID)
				}
				if refresh() != nil {
					return
				}
				continue
			}
			select {
			case events <- m:
				if refresh() != nil {
					return
				}
			case <-ctx.Done():
				return
			}
		}
	}()
	// Voice makes the sound, and only between turns, so this can wait for one to end.
	told := false
	tellRinging := func() error {
		if !rings || l.ringing() == told {
			return nil
		}
		told = !told
		return c.tell(map[string]any{"type": "ringing", "on": told})
	}
	check := time.NewTicker(ringCheck)
	defer check.Stop()
	last := ""
	var clock *timeline // Of the last question, until Voice says it has played.
	settle := func(voice map[string]float64) {
		l.times.write(clock, voice)
		clock = nil
	}
	defer func() { settle(nil) }()
	var early *chatEvent // Arrived during speech and stopped it.
	for {
		var m chatEvent
		if early != nil {
			m, early = *early, nil
		} else {
			select {
			case <-ctx.Done():
				return
			case <-check.C:
				if tellRinging() != nil {
					return
				}
				continue
			case <-wakes:
				if c.tell(map[string]any{"type": "wake"}) != nil {
					return
				}
				continue
			case n := <-notices:
				// The ringing comes first, so Voice chimes before it speaks.
				if tellRinging() != nil {
					return
				}
				if time.Since(n.at) > noticeLife {
					continue
				}
				if n.use != nil {
					n.use()
				}
				var raw [16]byte
				rand.Read(raw[:])
				id := hex.EncodeToString(raw[:])
				if c.tell(map[string]any{"type": "notice", "session_id": id, "answer": short(n.text, maxShown)}) != nil || speak(ctx, c, voice, id, n.text) != nil {
					return
				}
				continue
			case m = <-events:
			}
		}
		if m.Type == "reset" {
			l.reset()
			l.watch(voiceIdle, false)
			continue
		}
		if m.Type == "heard" { // The question is still being turned into words.
			prepare(voice)
			continue
		}
		if m.Type == "words" { // Somebody paused, and may not be finished.
			reply := map[string]any{"type": "words", "session_id": m.ID, "wait": 0, "ends": 0}
			if l.words != nil {
				reply["wait"], reply["ends"] = l.words(m.Text)
			}
			if c.tell(reply) != nil {
				return
			}
			continue
		}
		if m.Type == "played" {
			now.played(m.ID)
			if m.ID == last { // Otherwise it's about an earlier answer.
				settle(m.Times)
				l.watch(voiceFollowUp, false)
			}
			continue
		}
		if m.Type != "ask" || !turnPattern.MatchString(m.ID) || m.ID == last ||
			(m.Reason != "wake_word" && m.Reason != "follow_up") {
			return
		}
		last = m.ID
		settle(nil)
		clock = newTimeline()
		asked, stopAsking := context.WithCancel(timed(ctx, clock))
		now.ask(m.ID, stopAsking)
		reply := make(map[string]any)
		reply["session_id"] = m.ID
		l.watch(voiceThinking, false)
		prepare(voice)
		q := spokenAsk{text: m.Text, raw: m.Text, follow: m.Reason == "follow_up", first: m.First, also: m.Also}
		if l.mend != nil {
			now.mu.Lock()
			crowd := m.ID == now.crowded
			now.mu.Unlock()
			q.text = l.mend(asked, m.Text, crowd)
		}
		var line chan error // Says that the answer takes a moment.
		if adds && voice != nil {
			q.wait = func(text string) {
				if line != nil || c.tell(map[string]any{"type": "wait", "session_id": m.ID, "answer": text}) != nil {
					return
				}
				line = make(chan error, 1)
				now.says(text)
				go func() {
					quick, done := context.WithTimeout(ctx, 5*time.Second)
					defer done()
					line <- speak(quick, c, voice, m.ID, text)
				}()
			}
		}
		answer, quiet, err := l.ask(asked, q)
		if asked.Err() != nil && ctx.Err() == nil {
			err = context.Canceled // They carried on, so this answer isn't wanted.
		}
		now.answered()
		clock.mark("answer ready")
		if line != nil && <-line != nil || ctx.Err() != nil {
			stopAsking()
			return
		}
		state := voiceFollowUp
		if err != nil {
			state = voiceIdle
			reply["type"] = "cancel"
			reply["reason"] = err.Error()
		} else {
			reply["type"] = "done"
			reply["answer"] = short(answer, maxShown)
			if voice != nil && !quiet {
				state = voiceSpeaking // Until Voice says it has played.
				reply["speech"] = true
			}
		}
		if tellRinging() != nil { // First, so "stop" doesn't get one more chime.
			return
		}
		if c.tell(reply) != nil {
			stopAsking()
			return
		}
		l.watch(state, err == nil)
		if reply["speech"] == nil {
			stopAsking()
			continue
		}
		now.says(answer)
		// The text is already with Voice, so a speech problem never loses an answer.
		clock.mark("answer sent")
		speech, stop := context.WithCancel(asked)
		sent := make(chan error, 1)
		go func() { sent <- speak(speech, c, voice, m.ID, answer) }()
		select {
		case err = <-sent:
		case next := <-events:
			early = &next
			stop()
			err = <-sent
		}
		stop()
		stopAsking()
		if err != nil {
			return
		}
	}
}

// Only the offline synthetic check selects this function.
func demoReply(_ context.Context, turns []message) (string, error) {
	switch len(turns) {
	case 1:
		return "Offline demo. Paris.", nil
	case 3:
		return "Offline follow-up with context. The Seine.", nil
	}
	return "", invalidVoice
}

func chatTrial(mode string, args []string) error {
	var respond responder
	var voice speechSynthesizer
	script := "voice/session.py"
	if mode == "--check-chat" {
		respond = demoReply
		script = "voice/check_handsfree.py"
		args = []string{"--chat"}
		fmt.Println("Offline conversation check | synthetic only")
	} else {
		// The foreground wrapper supplies a private pipe. Close it before Voice starts.
		secret := os.NewFile(3, "gemini key")
		if secret == nil {
			return errors.New("start with bash voice/chat.sh")
		}
		key, err := bufio.NewReaderSize(secret, 256).ReadSlice('\n')
		secret.Close()
		if err != nil || len(key) < 2 || strings.ContainsAny(string(key[:len(key)-1]), " \t\r") {
			return errors.New("enter the Gemini API key at the prompt")
		}
		respond = gemini(string(key[:len(key)-1]))
		if len(args) == 1 && args[0] == "--text" {
			return typedChat(respond, os.Stdin, os.Stdout)
		}
		output := "terminal replies"
		if voice = speechFromEnv(); voice != nil {
			output = "answers go to ElevenLabs to be spoken"
		}
		fmt.Println("Gemini Flash-Lite | active transcripts and recent turns go to Google | " + output)
		args = append([]string{"--gemini"}, args...)
	}

	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return err
	}
	defer l.Close()
	var secret [32]byte
	if _, err := rand.Read(secret[:]); err != nil {
		return err
	}
	token := hex.EncodeToString(secret[:])
	mux := http.NewServeMux()
	mux.HandleFunc("GET /ws/voice", chatHandler(token, respond, voice))
	server := http.Server{Handler: mux, ReadHeaderTimeout: 3 * time.Second}
	defer server.Close()
	go server.Serve(l)
	child := exec.Command(".venv/bin/python", append([]string{"-B", script}, args...)...)
	os.Unsetenv("GEMINI_API_KEY")
	os.Unsetenv("GOOGLE_API_KEY")
	os.Unsetenv("VENUS_ELEVENLABS_KEY_FILE")
	os.Unsetenv("VENUS_ELEVENLABS_BACKUP_KEY_FILE")
	child.Env = append(os.Environ(), "VENUS_VOICE_TOKEN="+token, "VENUS_CORE_WS=ws://"+l.Addr().String()+"/ws/voice")
	child.Stdin, child.Stdout, child.Stderr = os.Stdin, os.Stdout, os.Stderr
	return child.Run()
}

func typedChat(respond responder, input io.Reader, output io.Writer) error {
	fmt.Fprintln(output, "Gemini Flash-Lite | typed test | mic off | /reset clears history | /quit exits")
	d := dialogue{respond: respond}
	scanner := bufio.NewScanner(input)
	for {
		fmt.Fprint(output, "You › ")
		if !scanner.Scan() {
			return scanner.Err()
		}
		if strings.IndexFunc(scanner.Text(), unicode.IsControl) >= 0 {
			fmt.Fprintln(output, "Skipped terminal control input. Type a question or /quit.")
			continue
		}
		line := strings.TrimSpace(scanner.Text())
		switch line {
		case "/quit":
			return nil
		case "/reset":
			d.history = nil
			continue
		case "":
			continue
		}
		answer, err := d.ask(context.Background(), line, len(d.history) > 0)
		if err != nil {
			fmt.Fprintln(output, "Venus ›", err)
			continue
		}
		fmt.Fprintln(output, "Venus ›", answer)
	}
}
