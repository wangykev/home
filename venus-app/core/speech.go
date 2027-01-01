package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gorilla/websocket"
)

// Core synthesizes one finalized reply as mono S16_LE PCM at 16 kHz. Voice owns
// playback. The caller closes the stream and cancels ctx on interruption.
type speechSynthesizer interface {
	Synthesize(ctx context.Context, text string) (io.ReadCloser, error)
}

const elevenURL = "wss://api.elevenlabs.io/v1/text-to-dialogue/stream-input"
const jessica = "cgSgspJ2msm6clMCkdW9" // One of the default voices, which free accounts can use.

var noSpeechCredit = errors.New("ElevenLabs credits used up")
var speechDenied = errors.New("ElevenLabs refused the key or voice")
var speechFailed = errors.New("ElevenLabs unavailable")

// voiceGone is ElevenLabs refusing the voice itself, not the key or credits.
var voiceGone = fmt.Errorf("%w because the voice is gone", speechDenied)

var voicePattern = regexp.MustCompile("^[a-zA-Z0-9]{1,64}$")
var reasonPattern = regexp.MustCompile("^[a-z0-9_]{1,64}$")

// elevenLabs uses v4 Turbo, which ElevenLabs documents only over this WebSocket.
type elevenLabs struct {
	url, key, voice string
	spare           *spareLine // nil connects only once there is an answer.
	speed           float64    // 0 and 1 leave the voice as it is.
}

// Both voices play a bit quicker than they speak by themselves.
const (
	jessicaSpeed = 1.11
	eveSpeed     = 1.08
)

func speedFromEnv(variable string, usual float64) float64 {
	value := os.Getenv(variable)
	if value == "" {
		return usual
	}
	speed, err := strconv.ParseFloat(value, 64)
	if err != nil || !(speed >= 1 && speed <= 1.5) {
		fmt.Fprintf(os.Stderr, "%s must be from 1 to 1.5. Using %v.\n", variable, usual)
		return usual
	}
	return speed
}

// speechFromEnv returns nil without a key, and replies stay as text. A backup
// key takes over when ElevenLabs refuses the first one.
func speechFromEnv() speechSynthesizer {
	var keys []string
	for _, variable := range []string{"VENUS_ELEVENLABS_KEY_FILE", "VENUS_ELEVENLABS_BACKUP_KEY_FILE"} {
		if key := keyFromEnv(variable); key != "" {
			keys = append(keys, key)
		}
	}
	if len(keys) == 0 {
		return nil
	}
	voice := os.Getenv("VENUS_ELEVENLABS_VOICE")
	if voice == "" {
		voice = jessica
	}
	if !voicePattern.MatchString(voice) {
		fmt.Fprintln(os.Stderr, "VENUS_ELEVENLABS_VOICE must be a voice ID. Speech is off.")
		return nil
	}
	speed := speedFromEnv("VENUS_ELEVENLABS_SPEED", jessicaSpeed)
	if len(keys) == 1 {
		return elevenLabs{elevenURL, keys[0], voice, &spareLine{}, speed}
	}
	r := &rotatingSpeech{}
	for _, key := range keys {
		r.keys = append(r.keys, elevenLabs{elevenURL, key, voice, &spareLine{}, speed})
	}
	return r
}

// rotatingSpeech stays on one key until ElevenLabs refuses it, then moves to the
// next and wraps around, so a key whose credits have renewed gets used again.
type rotatingSpeech struct {
	keys    []elevenLabs
	current atomic.Int32
}

// keyRefused covers more than spent credits because ElevenLabs does not document
// which code this WebSocket sends for them. Network failures don't count.
func keyRefused(err error) bool {
	return errors.Is(err, noSpeechCredit) || errors.Is(err, speechDenied)
}

func (r *rotatingSpeech) prepare() { r.keys[r.current.Load()].prepare() }

func (r *rotatingSpeech) Synthesize(ctx context.Context, text string) (io.ReadCloser, error) {
	first := int(r.current.Load())
	var refusal error
	for i := range r.keys {
		k := (first + i) % len(r.keys)
		moveOn := func(err error) {
			next := (k + 1) % len(r.keys)
			if r.current.CompareAndSwap(int32(k), int32(next)) {
				fmt.Fprintf(os.Stderr, "ElevenLabs key %d: %v. Switching to key %d.\n", k+1, err, next+1)
			}
		}
		audio, err := r.keys[k].Synthesize(ctx, text)
		if err == nil {
			// Read up to the first audio, while another key can still say all of it.
			s := audio.(*elevenStream)
			for len(s.left) == 0 && s.err == nil {
				s.next()
			}
			if len(s.left) > 0 || !keyRefused(s.err) {
				s.refused = moveOn // For a refusal partway through, which the next answer avoids.
				return s, nil
			}
			err = s.err
			s.Close()
		}
		if !keyRefused(err) {
			return nil, err
		}
		refusal = err
		moveOn(err)
	}
	return nil, refusal
}

// spareFor is how long an unused connection is kept. ElevenLabs closes it at 20
// seconds.
const spareFor = 15 * time.Second

// spareLine holds one connection opened before the answer was known, which
// takes 0.1 to 0.7 seconds.
type spareLine struct {
	mu   sync.Mutex
	next *spareCall
}

type spareCall struct {
	done chan struct{} // Closed once conn or err is set.
	conn *websocket.Conn
	err  error
	old  *time.Timer
}

func (c *spareCall) hangUp() {
	<-c.done
	if c.conn != nil {
		c.conn.Close()
	}
}

// prepare connects in the background. It sends no text and uses no credits.
func (e elevenLabs) prepare() {
	if e.spare == nil {
		return
	}
	e.spare.mu.Lock()
	defer e.spare.mu.Unlock()
	if e.spare.next != nil {
		return
	}
	call := &spareCall{done: make(chan struct{})}
	e.spare.next = call
	call.old = time.AfterFunc(spareFor, func() {
		if e.spare.take(call) {
			call.hangUp()
		}
	})
	go func() {
		call.conn, call.err = e.dial(context.Background())
		close(call.done)
	}()
}

// take claims call, or reports that something else has.
func (s *spareLine) take(call *spareCall) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if call == nil || s.next != call {
		return false
	}
	s.next = nil
	call.old.Stop()
	return true
}

// prepared returns the spare connection, waiting for it if it's still being
// made, or nil when there is none that works.
func (e elevenLabs) prepared(ctx context.Context) *websocket.Conn {
	if e.spare == nil {
		return nil
	}
	e.spare.mu.Lock()
	call := e.spare.next
	e.spare.mu.Unlock()
	if !e.spare.take(call) {
		return nil
	}
	select {
	case <-call.done:
		return call.conn
	case <-ctx.Done():
		go call.hangUp()
		return nil
	}
}

func (e elevenLabs) Synthesize(ctx context.Context, text string) (io.ReadCloser, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if c := e.prepared(ctx); c != nil {
		if s, err := e.say(ctx, c, text); err == nil {
			// The connection may have died unnoticed, so make sure it answers.
			for len(s.left) == 0 && s.err == nil {
				s.next()
			}
			if len(s.left) > 0 || !errors.Is(s.err, speechFailed) {
				return s, nil
			}
			s.Close()
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	c, err := e.dial(ctx)
	if err != nil {
		return nil, err
	}
	s, err := e.say(ctx, c, text)
	if err != nil {
		return nil, err
	}
	return s, nil
}

func (e elevenLabs) dial(ctx context.Context) (*websocket.Conn, error) {
	query := url.Values{"model_id": {"eleven_v4_turbo"}, "output_format": {"pcm_16000"}}
	dialer := websocket.Dialer{HandshakeTimeout: 5 * time.Second, Proxy: http.ProxyFromEnvironment}
	c, res, err := dialer.DialContext(ctx, e.url+"?"+query.Encode(), http.Header{"xi-api-key": {e.key}})
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if res != nil && res.StatusCode == 402 {
			return nil, noSpeechCredit
		}
		if res != nil && (res.StatusCode == 401 || res.StatusCode == 403) {
			return nil, speechDenied
		}
		return nil, speechFailed
	}
	c.SetReadLimit(4 << 20)
	c.SetWriteDeadline(time.Now().Add(5 * time.Second))
	if c.WriteJSON(map[string]any{"voices": []string{e.voice}}) != nil {
		c.Close()
		return nil, speechFailed
	}
	return c, nil
}

// say sends the text over c, which the stream then owns.
func (e elevenLabs) say(ctx context.Context, c *websocket.Conn, text string) (*elevenStream, error) {
	s := &elevenStream{ctx: ctx, conn: c, stop: context.AfterFunc(ctx, func() { c.Close() })}
	if e.speed > 1 {
		s.tempo = &tempo{speed: e.speed}
	}
	c.SetWriteDeadline(time.Now().Add(5 * time.Second))
	for _, m := range []any{
		map[string]any{"inputs": []any{map[string]any{"text": text, "voice_id": e.voice, "new_turn": false}}},
		map[string]any{"close_socket": true},
	} {
		if c.WriteJSON(m) != nil {
			s.Close()
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			return nil, speechFailed
		}
	}
	return s, nil
}

type elevenStream struct {
	ctx  context.Context
	conn *websocket.Conn
	stop func() bool
	left []byte
	err  error

	tempo   *tempo      // nil keeps the speed.
	refused func(error) // Set when another key can take over.
}

func (s *elevenStream) Close() error {
	s.stop()
	return s.conn.Close()
}

func (s *elevenStream) Read(p []byte) (int, error) {
	for len(s.left) == 0 {
		if s.err != nil {
			return 0, s.err
		}
		s.next()
	}
	n := copy(p, s.left)
	s.left = s.left[n:]
	return n, nil
}

// next reads one message. Errors keep only the provider's short code.
func (s *elevenStream) next() {
	var m struct {
		Audio []byte `json:"audio"` // encoding/json decodes the base64.
		Final bool   `json:"is_final"`
		Error string `json:"error"`
		Why   string `json:"message"`
	}
	s.conn.SetReadDeadline(time.Now().Add(10 * time.Second))
	_, data, err := s.conn.ReadMessage()
	switch {
	case s.ctx.Err() != nil:
		s.err = s.ctx.Err()
	case websocket.IsCloseError(err, websocket.ClosePolicyViolation):
		s.err = speechDenied
	case err != nil || json.Unmarshal(data, &m) != nil:
		s.err = speechFailed
	case m.Error == "quota_exceeded" || m.Error == "insufficient_credits":
		s.err = noSpeechCredit
	// The second is what free accounts get for a default voice that was retired.
	case m.Error == "voice_not_found" || m.Error == "payment_required" && strings.Contains(m.Why, "library voices"):
		s.err = fmt.Errorf("%w (%s)", voiceGone, m.Error)
	case m.Error != "":
		if !reasonPattern.MatchString(m.Error) {
			m.Error = "unknown"
		}
		s.err = fmt.Errorf("%w (%s)", speechDenied, m.Error)
	default:
		s.left = m.Audio
		if s.tempo != nil {
			s.left = s.tempo.push(m.Audio, m.Final)
		}
		if m.Final {
			s.err = io.EOF
		}
	}
	if s.refused != nil && keyRefused(s.err) {
		s.refused(s.err)
	}
}
