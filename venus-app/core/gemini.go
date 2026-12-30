package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"time"
)

const geminiURL = "https://generativelanguage.googleapis.com/v1beta/models/gemini-3.5-flash-lite:generateContent"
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

func geminiWriter(key string) writer {
	client := &http.Client{
		Timeout:       20 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	return func(ctx context.Context, rules, material string) (string, error) {
		reply, err := generate(ctx, client, key, rules, []message{line("user", material)}, 1500)
		if errors.Is(err, unavailable) && ctx.Err() == nil {
			reply, err = generate(ctx, client, key, rules, []message{line("user", material)}, 1500) // Often only a moment.
		}
		return reply, err
	}
}

func gemini(key string) responder {
	client := &http.Client{
		Timeout:       15 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	return func(ctx context.Context, turns []message) (string, error) {
		return generate(ctx, client, key, instructions, turns, 512)
	}
}

func generate(ctx context.Context, client *http.Client, key, rules string, turns []message, most int) (string, error) {
	var result struct {
		Candidates []struct {
			Content      message
			FinishReason string
		}
	}
	err := geminiPost(ctx, client, geminiURL, key, map[string]any{
		"systemInstruction": line("", rules),
		"contents":          turns,
		"generationConfig":  map[string]any{"maxOutputTokens": most},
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
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, address, bytes.NewReader(body))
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

// note adds an exchange that Gemini didn't take part in, so a follow-up such as
// "now turn it off" makes sense.
func (d *dialogue) note(text, reply string, follow bool) {
	if !follow {
		d.history = nil
	}
	d.keep(append(d.history, line("user", text), line("model", reply)))
}

// amend replaces the last reply with what was really said.
func (d *dialogue) amend(reply string) {
	if n := len(d.history); n > 0 {
		d.history = append(append([]message(nil), d.history[:n-1]...), line("model", reply))
	}
}

// undo forgets the last question and reply.
func (d *dialogue) undo() {
	d.history = d.history[:max(len(d.history)-2, 0)]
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
	text = strings.TrimSpace(text)
	if text == "" || len(text) > 2048 || (follow && len(d.history) == 0) {
		return "", invalidVoice
	}
	turns := append(d.history, line("user", text))
	sent := turns
	if style != "" {
		sent = append(append([]message(nil), turns[:len(turns)-1]...), line("user", text+style))
	}
	reply, err := d.respond(ctx, sent)
	if err != nil {
		return "", err
	}
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	reply = oneLine(reply)
	if reply == "" || len(reply) > 2800 {
		return "", blocked
	}
	d.keep(append(turns, line("model", reply)))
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
