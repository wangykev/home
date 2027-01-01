package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"strings"
	"sync/atomic"
	"time"
)

// On a free key in December 2026, 3.1 Flash-Lite answered in about 0.6 seconds,
// while 3.5 often took 3 to 15 or was overloaded. Google retires 3.1 on May 7, 2027.
const (
	geminiHost = "https://generativelanguage.googleapis.com/"
	geminiURL  = "https://generativelanguage.googleapis.com/v1beta/models/gemini-3.1-flash-lite:generateContent"
	backupURL  = "https://generativelanguage.googleapis.com/v1beta/models/gemini-3.5-flash-lite:generateContent"
)

const instructions = "You are Venus, a voice assistant. Answer in one or two concise, natural sentences suitable for speech. Use plain text. Resolve follow-ups from this conversation. Ask a short question if unclear. You have no device control, live sensors, web access or tools. Never claim you performed an action."

type part struct {
	Text    string `json:"text"`
	Thought bool   `json:"thought,omitempty"`
}

type message struct {
	Role  string `json:"role,omitempty"`
	Parts []part `json:"parts"`
}

func line(role, text string) message {
	return message{Role: role, Parts: []part{{Text: text}}}
}

// The adapter receives bounded text only. Provider errors never include request data.
type responder func(context.Context, []message) (string, error)

var unavailable = errors.New("Gemini unavailable")
var slow = errors.New("Gemini request timed out")
var unreachable = errors.New("could not reach Gemini. Check the Pi network")
var badResponse = errors.New("incomplete or unreadable Gemini response")
var quota = errors.New("rate limited")
var denied = errors.New("check API key and project access")
var blocked = errors.New("no complete answer")

// writer words given material by given rules. It keeps line breaks.
type writer func(ctx context.Context, rules, material string) (string, error)

// keyring stays on one key until Google refuses it, then tries the next and
// wraps around, so a key whose daily limit has renewed gets used again.
type keyring struct {
	keys    []string
	current atomic.Int32
}

func (r *keyring) try(ctx context.Context, ask func(key string) (string, error)) (string, error) {
	first := int(r.current.Load())
	var refusal error
	for i := range r.keys {
		k := (first + i) % len(r.keys)
		reply, err := ask(r.keys[k])
		if ctx.Err() != nil || !errors.Is(err, quota) && !errors.Is(err, denied) && !errors.Is(err, noCredit) {
			if err == nil && i > 0 && r.current.CompareAndSwap(int32(first), int32(k)) {
				log.Printf("Gemini switched to key %d.", k+1)
			}
			return reply, err
		}
		if len(r.keys) > 1 {
			log.Printf("Gemini key %d: %v", k+1, err)
		}
		if refusal == nil || errors.Is(err, quota) {
			refusal = err // Being out of requests passes, so it's the useful reason.
		}
	}
	return "", refusal
}

func geminiWriter(keys ...string) writer {
	ring := &keyring{keys: keys}
	client := &http.Client{
		Timeout:       20 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	return func(ctx context.Context, rules, material string) (string, error) {
		ask := func(address string) (string, error) {
			return ring.try(ctx, func(key string) (string, error) {
				return generate(ctx, client, address, key, rules, []message{line("user", material)}, 1500)
			})
		}
		reply, err := ask(geminiURL)
		if refused(err) && ctx.Err() == nil {
			reply, err = ask(backupURL)
		}
		return reply, err
	}
}

// Now and then Google holds a request for up to 15 seconds, or says a model is
// overloaded. The other model is rarely slow at the same moment, and was the
// quicker one on 2027-01-01, at about 0.45 seconds.
const secondTry = time.Second

// refused says another model might still answer.
func refused(err error) bool {
	return errors.Is(err, unavailable) || errors.Is(err, slow) || errors.Is(err, quota) || errors.Is(err, denied) || errors.Is(err, noCredit)
}

// hedged asks the second one if the first refuses or hasn't answered after
// wait, and takes whichever answer comes first.
func hedged(ctx context.Context, wait time.Duration, first, second func(context.Context) (string, error)) (string, error) {
	ctx, cancel := context.WithCancel(ctx) // Ends the slower one.
	defer cancel()
	type result struct {
		text string
		err  error
	}
	one, two := make(chan result, 1), make(chan result, 1)
	run := func(ask func(context.Context) (string, error), to chan result) {
		text, err := ask(ctx)
		to <- result{text, err}
	}
	go run(first, one)
	select {
	case r := <-one:
		if refused(r.err) && ctx.Err() == nil {
			if text, err := second(ctx); err == nil {
				return text, nil
			}
		}
		return r.text, r.err
	case <-time.After(wait):
	}
	go run(second, two)
	var r result
	select {
	case r = <-one:
		if r.err != nil {
			if other := <-two; other.err == nil {
				r = other
			}
		}
	case r = <-two:
		if r.err != nil {
			r = <-one // The first one's reason counts.
		}
	}
	return r.text, r.err
}

// openEarly returns what connects to a service before there is a question for
// it. Go hangs up after 90 quiet seconds, and connecting again takes 0.06 to
// 0.16. Every client without its own transport shares the connection.
func openEarly(address string) func() {
	var last atomic.Int64
	client := &http.Client{Timeout: 4 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	return func() {
		now, was := time.Now().UnixMilli(), last.Load()
		if now-was < 60_000 || !last.CompareAndSwap(was, now) {
			return
		}
		go func() {
			if res, err := client.Head(address); err == nil {
				res.Body.Close()
			}
		}()
	}
}

func gemini(keys ...string) responder {
	ring := &keyring{keys: keys}
	client := &http.Client{
		Timeout:       15 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	backup := &keyring{keys: keys} // Limits are per model too.
	return func(ctx context.Context, turns []message) (string, error) {
		with := func(address string, ring *keyring) func(context.Context) (string, error) {
			return func(ctx context.Context) (string, error) {
				return ring.try(ctx, func(key string) (string, error) {
					return generate(ctx, client, address, key, instructions, turns, 1500)
				})
			}
		}
		return hedged(ctx, secondTry, with(geminiURL, ring), with(backupURL, backup))
	}
}

func generate(ctx context.Context, client *http.Client, address, key, rules string, turns []message, most int) (string, error) {
	var result struct {
		Candidates []struct {
			Content      message
			FinishReason string
		}
	}
	err := geminiPost(ctx, client, address, key, map[string]any{
		"systemInstruction": line("", rules),
		"contents":          turns,
		// A little thinking takes about 0.2 seconds, and gets dates and trick questions right more often.
		"generationConfig": map[string]any{"maxOutputTokens": most, "thinkingConfig": map[string]string{"thinkingLevel": "low"}},
	}, &result)
	if err != nil {
		return "", err
	}
	if len(result.Candidates) == 0 || result.Candidates[0].FinishReason != "STOP" {
		return "", blocked
	}
	return result.Candidates[0].Content.text(), nil
}

// text joins the reply without the model's private thinking.
func (m message) text() string {
	var out strings.Builder
	for _, piece := range m.Parts {
		if !piece.Thought {
			out.WriteString(piece.Text)
		}
	}
	return out.String()
}

func geminiPost(ctx context.Context, client *http.Client, address, key string, data, into any) error {
	body, err := json.Marshal(data)
	if err != nil {
		return unavailable
	}
	traced, done := timeRequest(ctx, "gemini")
	defer done()
	req, err := http.NewRequestWithContext(traced, http.MethodPost, address, bytes.NewReader(body))
	if err != nil {
		return unavailable
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("x-goog-api-key", key)
	res, err := client.Do(req)
	timedOut := func(err error) bool {
		var networkErr net.Error
		return errors.As(err, &networkErr) && networkErr.Timeout()
	}
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if timedOut(err) {
			return slow
		}
		return unreachable
	}
	defer res.Body.Close()
	switch res.StatusCode {
	case http.StatusPaymentRequired:
		return fmt.Errorf("%w (HTTP %d)", noCredit, res.StatusCode)
	case http.StatusTooManyRequests:
		return fmt.Errorf("%w (HTTP %d)", quota, res.StatusCode)
	case 400, 401, 403:
		return fmt.Errorf("%w (HTTP %d)", denied, res.StatusCode)
	case http.StatusOK:
	default:
		return fmt.Errorf("%w (HTTP %d)", unavailable, res.StatusCode)
	}
	// Search results can bring a lot of extra data.
	if err := json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(into); err != nil {
		if timedOut(err) {
			return slow
		}
		return badResponse
	}
	return nil
}

func (d *dialogue) keep(turns []message) {
	const keep = 4 * 2
	if len(turns) > keep {
		turns = turns[len(turns)-keep:]
	}
	d.history = turns
}

type dialogue struct {
	respond responder
	history []message
}

func (d *dialogue) ask(ctx context.Context, text string, follow bool) (string, error) {
	return d.askAs(ctx, text, follow, "")
}

// askAs adds style to this request only. The conversation keeps the plain text.
func (d *dialogue) askAs(ctx context.Context, text string, follow bool, style string) (string, error) {
	if !follow {
		d.history = nil
	}
	if follow && len(d.history) == 0 {
		return "", invalidVoice
	}
	reply, err := consult(ctx, d.respond, d.history, text, style)
	if err == nil {
		d.keep(append(d.history, line("user", strings.TrimSpace(text)), line("model", reply)))
	}
	return reply, err
}

func consult(ctx context.Context, respond responder, history []message, text, style string) (string, error) {
	text = strings.TrimSpace(text)
	if text == "" || len(text) > 2048 {
		return "", invalidVoice
	}
	reply, err := respond(ctx, append(append([]message(nil), history...), line("user", text+style)))
	if err != nil {
		return "", err
	}
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	if reply = oneLine(orderLine(unstarred(reply))); reply == "" || len(reply) > 2800 {
		return "", blocked
	}
	return reply, nil
}

// oneLine keeps terminal output on one line, including when a model returns
// escape codes.
func oneLine(s string) string {
	s = strings.Map(func(r rune) rune {
		if r < 32 || (r >= 127 && r <= 159) {
			return ' '
		}
		return r
	}, s)
	return strings.Join(strings.Fields(s), " ")
}
