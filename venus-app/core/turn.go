package main

import (
	"bufio"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"log"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// People pause in the middle of a thought. Smart Turn hears whether a sentence
// sounds finished, and trailing whether its words are. The browser waits longer
// when either says no.

const turnWindow = 8 * 16000 * 2 // Smart Turn judges the last 8 seconds.

var noTurn = errors.New("the end of a sentence can't be judged")

// turnJudge keeps one Python process with the model loaded.
type turnJudge struct {
	command func() *exec.Cmd

	mu     sync.Mutex
	in     io.WriteCloser
	out    chan string
	stop   func() error
	failed time.Time
}

// smartTurn returns nil when voice/get-turn.sh hasn't been run.
func smartTurn(root string) *turnJudge {
	return turnTool(root, "serve.py", "smart-turn-v3.2-cpu.onnx")
}

// voiceEar hears voices in a noisy room, with Silero.
func voiceEar(root string) *turnJudge { return turnTool(root, "hear.py", "silero_vad.onnx") }

func turnTool(root, program, needs string) *turnJudge {
	script, _ := filepath.Abs(filepath.Join(root, "voice", "turn", program))
	model := filepath.Join(root, "voice", "turn", "models", needs)
	for _, name := range []string{"Scripts/python.exe", "bin/python"} {
		// Not made absolute through links, or Python would leave its own folder.
		python, _ := filepath.Abs(filepath.Join(root, "build", "turn", "venv", filepath.FromSlash(name)))
		if fileThere(python) && fileThere(script) && fileThere(model) {
			return &turnJudge{command: func() *exec.Cmd { return exec.Command(python, script) }}
		}
	}
	return nil
}

func fileThere(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular()
}

// open starts the process. It ends by itself when Core does, because its input closes.
func (j *turnJudge) open() error {
	if time.Since(j.failed) < 30*time.Second {
		return noTurn // Don't start a broken one at every pause.
	}
	cmd := j.command()
	in, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		j.failed = time.Now()
		return err
	}
	fullSpeed(cmd.Process)
	lines := make(chan string, 1)
	go func() {
		for s := bufio.NewScanner(out); s.Scan(); {
			lines <- strings.TrimSpace(s.Text())
		}
		close(lines)
		cmd.Wait()
	}()
	j.in, j.out, j.stop = in, lines, cmd.Process.Kill
	if line, err := j.line(20 * time.Second); err != nil || line != "ready" {
		j.close()
		j.failed = time.Now()
		return noTurn
	}
	return nil
}

func (j *turnJudge) close() {
	j.in.Close()
	j.stop()
	go func(rest chan string) {
		for range rest {
		}
	}(j.out)
	j.in = nil
}

func (j *turnJudge) line(wait time.Duration) (string, error) {
	select {
	case line, ok := <-j.out:
		if !ok {
			return "", noTurn
		}
		return line, nil
	case <-time.After(wait):
		return "", noTurn
	}
}

// score is how finished the speech sounds, from 0 to 1.
func (j *turnJudge) score(pcm []byte) (float64, error) {
	pcm = pcm[max(len(pcm)-turnWindow, 0):]
	return j.ask(uint32(len(pcm)), pcm)
}

var listeners atomic.Uint32

// listener says how likely each 32 ms of somebody's sound is a voice.
func (j *turnJudge) listener() func([]byte) (float64, error) {
	who := listeners.Add(1)
	return func(frame []byte) (float64, error) { return j.ask(who, frame) }
}

func (j *turnJudge) ask(head uint32, pcm []byte) (float64, error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.in == nil {
		if err := j.open(); err != nil {
			return 0, err
		}
	}
	_, err := j.in.Write(append(binary.LittleEndian.AppendUint32(nil, head), pcm...))
	line := ""
	if err == nil {
		line, err = j.line(5 * time.Second) // A busy computer is slow, not broken. The page stops waiting before this.
	}
	n, bad := strconv.ParseFloat(line, 64)
	if err != nil || bad != nil {
		j.close()
		return 0, noTurn
	}
	return n, nil
}

func (j *turnJudge) warm() {
	if _, err := j.score(make([]byte, 32000)); err != nil {
		log.Print("Smart Turn didn't start, so a short silence ends each sentence. Run voice/get-turn.sh again.")
	}
}

/* ---------- Words ---------- */

var (
	// Nobody ends a request with these.
	openWords = set("the", "a", "an", "my", "your", "our", "their", "and", "or", "but", "because", "cause", "if", "um", "uh", "uhm", "umm", "hmm", "er", "erm",
		"than", "whose", "very", "every", "of", "for", "to", "with", "from", "about", "between", "into", "until", "by")
	// "Who are you talking to?" is fine. These are the start of something.
	openEnds = set("i wanted to ask", "i want to ask", "wanted to ask you", "want to ask you", "i was going to ask", "i was wondering", "i was thinking", "i have a question",
		"let me ask", "let me ask you", "let me think", "can you", "could you", "would you", "can i", "could i", "how do i", "how do you", "i want", "i need", "i would like", "id like",
		"what is", "whats", "who is", "whos", "where is", "how many", "how much", "what about", "how about", "set a timer", "remind me", "remind me to", "remind me at", "remind me in", "set a reminder", "set a reminder for", "set an alarm", "set an alarm for", "wake me up", "wake me up at", "like", "so", "well", "i think", "i mean", "you know", "actually", "wait", "hold on", "one second", "hang on",
		"play", "play some", "play the song", "play a song", "play something", "play me", "put on", "listen to", "i want to listen to", "skip to", "turn the volume", "set the volume",
		"open", "watch", "i want to watch", "search", "search for", "search youtube", "search youtube for", "open youtube and")
)

// Whole answers and requests of one word.
var loneWords = set("yes", "yeah", "yep", "yup", "no", "nope", "nah", "stop", "cancel", "okay", "ok", "thanks", "sure", "please", "next", "back", "previous", "repeat", "again", "continue",
	"done", "quiet", "silence", "pause", "resume", "help", "hello", "bye", "goodbye", "goodnight", "correct", "right", "wrong", "maybe", "never", "nevermind", "sorry", "what", "why", "how", "when",
	"where", "who", "time", "weather", "news", "clear", "enough", "good", "great", "nice", "cool", "perfect", "wow", "lights", "on", "off", "both", "all", "none", "nothing", "everything",
	"skip", "louder", "quieter", "softer", "mute", "unmute", "restart", "music")

// called spots somebody only saying "Hey Venus". Whisper has written that as
// "Heaviness", "Haveness" and "Hey Rienes", so any odd word alone counts.
func called(w words) bool {
	if len(w) == 1 {
		k := w[0].key
		return !loneWords[k] && !silenceWords[k] && colorOf(k) == "" && numberWords[k] == 0 && strings.Trim(k, "0123456789") != ""
	}
	greets := len(w) == 2 && (w[0].key == "hey" || w[0].key == "hay" || w[0].key == "hi" || w[0].key == "ok" || w[0].key == "okay")
	return greets && w[1].key != "there" && w[1].key != "thanks"
}

var (
	asksFor     = set("who", "whos", "what", "whats", "where", "wheres", "which", "whose")
	articles    = set("the", "a", "an")
	beforeOf    = set("made", "thinking", "afraid", "scared", "proud", "tired", "full", "composed", "capable", "built")
	beforeAbout = set("know", "think", "say", "said", "tell", "feel", "happened", "news", "what", "facts") // "What do you know about" needs more.
	beforeTo    = set("going", "trying", "need", "want", "have", "used", "able", "supposed", "happened", "happening", "according", "close", "similar", "equal", "next", "way", "like", "got")
)

// stranded spots a whole question that ends in a small word because it began
// with what that word is about: "who are you talking to" and "what is that for",
// but not "what is the capital of" or "what is the recipe for".
func stranded(w words) bool {
	n := len(w)
	if n < 3 || !asksFor[w[0].key] {
		return false
	}
	before, named := w[n-2].key, false // named is for "the recipe" and "the best recipe".
	for _, x := range w[max(n-4, 1) : n-1] {
		named = named || articles[x.key]
	}
	person := strings.HasPrefix(w[0].key, "who")
	switch w[n-1].key {
	case "of":
		return beforeOf[before]
	case "about":
		return !beforeAbout[before]
	case "by":
		return true
	case "for", "from":
		return !named
	case "with":
		return person && !named
	case "to":
		return !named && !beforeTo[before] && (person || strings.HasSuffix(before, "ing"))
	}
	return false
}

const (
	waitLong  = 3000 // Clearly the start of something.
	waitShort = 2000 // Probably, such as "set a timer for".
)

// replies is trailing for something said right after answer. "Paris" is whole
// when Venus has just asked which town.
func replies(answer, text string) int {
	if w := split(text); len(w) == 1 && strings.HasSuffix(strings.TrimSpace(answer), "?") && !openWords[w[0].key] && !openEnds[w[0].key] && w[0].key != "venus" {
		return 0
	}
	return trailing(text)
}

// trailing is how much silence the words so far deserve before they count as
// finished, in ms, or 0 if they don't need more after them.
func trailing(text string) int {
	text = strings.TrimSpace(text)
	w := split(text)
	if len(w) == 0 {
		return 0
	}
	rest := commandWords(text)
	switch {
	case called(w), strings.HasSuffix(text, "..."), strings.HasSuffix(text, "…"), strings.HasSuffix(text, "-"), strings.HasSuffix(text, ","):
		return waitLong
	case len(rest) == 0: // "Can you" is a start. "Okay, thanks" isn't.
		if mentions(text, []string{" ok ", " okay ", " thanks ", " thank ", " please "}) {
			return 0
		}
		return waitLong
	case openEnds[rest.keys()], openEnds[w.keys()],
		w.closes(phrases("wanted to ask", "want to ask", "going to ask", "was wondering", "wanted to know", "want to know")) > 0:
		return waitLong
	case openWords[w[len(w)-1].key] && !stranded(rest):
		return waitShort
	}
	return 0
}

/* ---------- Page ---------- */

// turnEnd judges a pause. The audio is never stored.
func (p *panel) turnEnd(w http.ResponseWriter, r *http.Request, _ *session) {
	switch {
	case !sameOrigin(r):
		fail(w, http.StatusForbidden, "This request came from another site.")
		return
	case r.Header.Get("Content-Type") != "audio/L16":
		fail(w, http.StatusUnsupportedMediaType, "Expected audio.")
		return
	case p.turns == nil:
		fail(w, http.StatusConflict, "Smart Turn isn't set up.")
		return
	}
	conn := http.NewResponseController(w)
	conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	conn.SetWriteDeadline(time.Now().Add(30 * time.Second))
	pcm, err := io.ReadAll(http.MaxBytesReader(w, r.Body, turnWindow))
	conn.SetReadDeadline(time.Time{})
	if err != nil || len(pcm) == 0 || len(pcm)%2 != 0 {
		fail(w, http.StatusBadRequest, "That recording is too short or too long.")
		return
	}
	n, err := p.turns(r.Context(), pcm)
	if err != nil {
		fail(w, http.StatusBadGateway, "That pause couldn't be judged.")
		return
	}
	send(w, http.StatusOK, map[string]float64{"finished": n})
}

type turnScorer func(ctx context.Context, pcm []byte) (float64, error)
