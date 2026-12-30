package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"
)

// Added to a request, never to the remembered conversation.
const (
	boardStyle = "\n\n(Write text for a split-flap board instead of speech. At most 3 short lines of 16 characters, about 40 characters in total. " +
		"Only capital letters, digits and basic punctuation. Reply with the board text alone. If you can't answer, would need live information you don't have, " +
		"or must ask something first, reply with SAY: and one spoken sentence instead.)"
	putStyle     = "\n\n(They want this on the board. If it is a message, name, greeting or reminder, copy its words. If it asks for information, give the information.)"
	shortenStyle = "Shorten this answer for the board and keep its main point: "
)

var nothingYet = errors.New("There's no earlier answer to show yet.")

// boardError marks a failure of the board, not of Gemini.
type boardError struct{ error }

func (e boardError) Unwrap() error { return e.error }

func lastingText(seconds int) string {
	switch {
	case seconds < 0:
		return "until something replaces it"
	case seconds >= 3600 && seconds%3600 == 0:
		return "for " + count(seconds/3600, "hour")
	case seconds >= 60 && seconds%60 == 0:
		return "for " + count(seconds/60, "minute")
	}
	return "for " + count(seconds, "second")
}

func count(n int, unit string) string {
	if n == 1 {
		return "1 " + unit
	}
	return fmt.Sprintf("%d %ss", n, unit)
}

// carryOut decides where a reply goes and puts it there. The caller owns
// s.talk. x arrives with the question filled in.
func (p *panel) carryOut(ctx context.Context, s *session, x *exchange) error {
	r := decide(x.Question)
	if r.board || r.kind == routeClear || r.kind == routeTakeDown || r.kind == routeRead {
		if p.board == nil {
			return boardError{boardUnset}
		}
	}
	if r.seconds == 0 {
		r.seconds = boardSeconds
	}
	say := func(text string) { x.Answer, x.To = text, "speak" }
	// put shows lines and fills in the reply.
	put := func(lines []string) error {
		if len(lines) == 0 {
			return boardError{errors.New("There's nothing in that the board can show.")}
		}
		if err := p.board.show(ctx, lines, r.seconds); err != nil {
			p.hub.log("bad", "A message didn't reach the board")
			return boardError{err}
		}
		p.hub.log("good", "Put a message on the board")
		x.Board, x.Note = lines, "On the board "+lastingText(r.seconds)
		x.To = "board"
		if r.speak {
			x.To = "both"
		}
		return nil
	}
	ask := func(text, style string) (string, error) {
		if p.respond == nil {
			return "", noGemini
		}
		return s.talk.askAs(ctx, text, !x.Fresh, style)
	}
	// shorten fits an answer, asking Gemini only when it is too long.
	shorten := func(answer string) []string {
		lines, cut := fitBoard(answer)
		if !cut || p.respond == nil {
			return lines
		}
		short, err := p.respond(ctx, []message{line("user", shortenStyle+answer+boardStyle)})
		if err != nil || strings.HasPrefix(strings.TrimSpace(short), "SAY:") {
			return lines
		}
		if better, _ := fitBoard(short); len(better) > 0 {
			return better
		}
		return lines
	}

	switch r.kind {
	case routeClear, routeTakeDown:
		cleared, err := p.board.clear(ctx, r.kind == routeTakeDown)
		switch {
		case err != nil:
			return boardError{err}
		case !cleared:
			say("There's no message of mine on the board.")
		case r.kind == routeClear:
			say("The board is clear.")
		default:
			say("Taken down.")
		}
		if cleared {
			p.hub.log("info", "Cleared the board")
		}
	case routeRead:
		v := p.board.view(ctx)
		text := strings.Join(strings.Fields(strings.Join(v.Lines, " ")), " ")
		switch {
		case v.Problem != "":
			return boardError{errors.New(v.Problem)}
		case text == "" && v.App != "":
			say(fmt.Sprintf("The %s app is starting on the board.", v.App))
		case text == "":
			say("The board is blank.")
		default:
			say("The board says: " + text)
		}
	case routeApp:
		if err := p.board.run(ctx, r.text); err != nil {
			return boardError{err}
		}
		p.hub.log("good", "Started the %s app on the board", r.text)
		say(fmt.Sprintf("The %s is on the board and stays up to date.", r.text))
		x.To = "board"
		if r.speak {
			x.To = "both" // The board app has live data. Gemini doesn't.
		}
	case routeMessage:
		lines, _ := fitBoard(r.text)
		x.Answer = r.text
		return put(lines)
	case routeRepeat:
		s.mu.Lock()
		last := s.lastText
		s.mu.Unlock()
		if last == "" {
			return boardError{nothingYet}
		}
		x.Answer = last
		return put(shorten(last))
	case routeAnswer:
		if !r.board {
			answer, err := ask(r.text, "")
			if err != nil {
				return err
			}
			say(answer)
			s.mu.Lock()
			s.lastText = answer
			s.mu.Unlock()
			return nil
		}
		if r.put && p.respond == nil {
			lines, _ := fitBoard(r.text)
			x.Answer = r.text
			return put(lines)
		}
		if r.text == "" {
			return boardError{errors.New("Say what to show, like “show me the weather”.")}
		}
		if r.speak {
			answer, err := ask(r.text, "")
			if err != nil {
				return err
			}
			x.Answer, x.To = answer, "speak"
			s.mu.Lock()
			s.lastText = answer
			s.mu.Unlock()
			if err := put(shorten(answer)); err != nil {
				x.Note = "Not on the board. " + err.Error() // The spoken half still works.
			}
			return nil
		}
		style := boardStyle
		if r.put {
			style = putStyle + boardStyle
		}
		answer, err := ask(r.text, style)
		if err != nil {
			return err
		}
		if spoken, ok := strings.CutPrefix(answer, "SAY:"); ok {
			say(strings.TrimSpace(spoken))
			x.Note = "Not put on the board"
			return nil
		}
		x.Answer = answer
		s.mu.Lock()
		s.lastText = answer
		s.mu.Unlock()
		lines, _ := fitBoard(answer)
		return put(lines)
	}
	return nil
}

func (p *panel) boardReady(w http.ResponseWriter) bool {
	if p.board == nil {
		fail(w, http.StatusConflict, boardUnset.Error())
		return false
	}
	return true
}

func boardContext(w http.ResponseWriter, r *http.Request) (context.Context, context.CancelFunc) {
	http.NewResponseController(w).SetWriteDeadline(time.Now().Add(30 * time.Second))
	return context.WithTimeout(r.Context(), 25*time.Second)
}

func (p *panel) readBoard(w http.ResponseWriter, r *http.Request, _ *session) {
	if !p.boardReady(w) {
		return
	}
	ctx, cancel := boardContext(w, r)
	defer cancel()
	send(w, http.StatusOK, p.board.view(ctx))
}

// changeBoard does what the Home tab's buttons ask, without Gemini.
func (p *panel) changeBoard(w http.ResponseWriter, r *http.Request, _ *session) {
	var body struct {
		Do      string `json:"do"` // preview, message, app, clear or takedown
		Text    string `json:"text"`
		Minutes int    `json:"minutes"` // 0 keeps it until something replaces it.
	}
	if !receive(w, r, &body) {
		return
	}
	lines, cut := fitBoard(body.Text)
	if body.Do == "preview" {
		send(w, http.StatusOK, map[string]any{"lines": append([]string{}, lines...), "cut": cut})
		return
	}
	if !p.boardReady(w) {
		return
	}
	ctx, cancel := boardContext(w, r)
	defer cancel()
	var err error
	did := ""
	switch {
	case body.Do == "message" && len(lines) == 0:
		fail(w, http.StatusBadRequest, "Type something the board can show.")
		return
	case body.Do == "message" && (body.Minutes < 0 || body.Minutes > maxBoardSeconds/60):
		fail(w, http.StatusBadRequest, "Choose up to 24 hours.")
		return
	case body.Do == "message":
		seconds := body.Minutes * 60
		if seconds == 0 {
			seconds = -1
		}
		did, err = "Put a message on the board", p.board.show(ctx, lines, seconds)
	case body.Do == "app" && (body.Text == "time" || body.Text == "weather"):
		did, err = "Started the "+body.Text+" app on the board", p.board.run(ctx, body.Text)
	case body.Do == "clear", body.Do == "takedown":
		did = "Cleared the board"
		_, err = p.board.clear(ctx, body.Do == "takedown")
	default:
		fail(w, http.StatusBadRequest, "That request wasn't understood.")
		return
	}
	if err != nil {
		if r.Context().Err() == nil {
			p.hub.log("bad", "The board didn't change")
			fail(w, http.StatusBadGateway, explain(boardError{err}))
		}
		return
	}
	p.hub.log("good", "%s", did)
	send(w, http.StatusOK, p.board.view(ctx))
}
