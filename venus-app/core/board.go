package main

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"
	"unicode"

	"golang.org/x/text/unicode/norm"
)

const (
	boardRows       = 3
	boardCols       = 16
	boardSeconds    = 600 // How long a message stays up unless the person says.
	maxBoardSeconds = 24 * 3600
	boardChars      = " ABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789!@#$&()-+=;\":%'.,/?*"
)

var lookalikes = strings.NewReplacer(
	"‘", "'", "’", "'", "‚", "'", "‛", "'", "′", "'", "`", "'", "´", "'",
	"“", `"`, "”", `"`, "„", `"`, "″", `"`, "«", `"`, "»", `"`,
	"‐", "-", "‑", "-", "‒", "-", "–", "-", "—", "-", "―", "-", "−", "-", "…", "...", "×", "*",
	"ß", "SS", "æ", "AE", "Æ", "AE", "œ", "OE", "Œ", "OE", "ø", "O", "Ø", "O", "ł", "L", "Ł", "L")

// flapLetters replaces what the flaps don't have.
func flapLetters(text string) string {
	text = norm.NFKD.String(lookalikes.Replace(text))
	return strings.Map(func(r rune) rune {
		if unicode.Is(unicode.Mn, r) {
			return -1
		}
		if r = unicode.ToUpper(r); r == '\n' || strings.ContainsRune(boardChars, r) {
			return r
		}
		return ' '
	}, text)
}

// fitBoard turns any text into lines the flaps can show. It follows sanitize()
// in the Splitflap repo's CONTRACT.md. cut says some of the text didn't fit.
func fitBoard(text string) (lines []string, cut bool) {
	text = flapLetters(text)
	for _, para := range strings.Split(text, "\n") {
		line := ""
		for _, w := range strings.Fields(para) {
			for len(w) > boardCols {
				if line != "" {
					lines, line = append(lines, line), ""
				}
				lines, w = append(lines, w[:boardCols]), w[boardCols:]
			}
			switch {
			case w == "":
			case line == "":
				line = w
			case len(line)+1+len(w) <= boardCols:
				line += " " + w
			default:
				lines, line = append(lines, line), w
			}
		}
		if line != "" || (len(lines) > 0 && strings.TrimSpace(para) == "") {
			lines = append(lines, line)
		}
	}
	for len(lines) > 0 && lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	if len(lines) <= boardRows {
		return lines, false
	}
	lines = lines[:boardRows]
	last := lines[boardRows-1]
	if len(last)+3 > boardCols {
		last = strings.TrimRight(last[:boardCols-3], " ")
		if i := strings.LastIndex(last, " "); i > 0 {
			last = last[:i]
		}
	}
	lines[boardRows-1] = strings.TrimRight(last, " ,;:-.") + "..."
	return lines, true
}

// boardNow is what the Companion says is showing.
type boardNow struct {
	Text   string // Row by row, without line breaks.
	App    string
	Online bool
}

// wall is the split-flap board as Home Assistant offers it.
type wall interface {
	message(ctx context.Context, text string, seconds int) error
	app(ctx context.Context, name string) error
	stop(ctx context.Context) error
	now(ctx context.Context) (boardNow, error)
}

var (
	homeDown     = errors.New("Can't reach Home Assistant. Check that it's running.")
	homeDenied   = errors.New("Home Assistant refused Venus's access key. Make a new one.")
	homeSetup    = errors.New("Home Assistant doesn't know Venus's board commands. Add packages/venus.yaml and restart it.")
	boardDown    = errors.New("The split-flap Companion isn't answering. Check that it's running.")
	boardOffline = errors.New("The board isn't responding, so nothing changed on it. Check its power and Wi-Fi.")
	boardUnset   = errors.New("The board isn't connected to Venus yet.")
)

// board remembers what Venus put up, so it can take down only that.
type board struct {
	wall wall
	wait time.Duration // Between checks that a message arrived.

	turn  sync.Mutex // One change at a time.
	mu    sync.Mutex
	lines []string
	until time.Time // Zero while it stays up.
	made  bool      // By a guide or a timer.
}

func newBoard(w wall) *board {
	if w == nil {
		return nil
	}
	return &board{wall: w, wait: 500 * time.Millisecond}
}

// letters compares text without layout or spaces.
func letters(s string) string { return strings.ToUpper(strings.Join(strings.Fields(s), "")) }

func (b *board) ours() ([]string, time.Time) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if len(b.lines) == 0 || (!b.until.IsZero() && time.Now().After(b.until)) {
		return nil, time.Time{}
	}
	return b.lines, b.until
}

func (b *board) remember(lines []string, until time.Time) {
	b.mu.Lock()
	b.lines, b.until, b.made = lines, until, false
	b.mu.Unlock()
}

// isMade says our message is a step, a list or a timer, which Core keeps and
// nobody edits by hand.
func (b *board) isMade() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.made
}

func (b *board) setMade() {
	b.mu.Lock()
	b.made = true
	b.mu.Unlock()
}

// arrived waits for the board to take a change. The Companion accepts one
// before it reaches the flaps, so only its status shows a failure.
func (b *board) arrived(ctx context.Context, done func(boardNow) bool) error {
	online := false
	for range 7 {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(b.wait):
		}
		now, err := b.wall.now(ctx)
		if err != nil {
			return err
		}
		if online = now.Online; online && done(now) {
			return nil
		}
	}
	if !online {
		return boardOffline
	}
	return nil // Connected, only slow to report.
}

// show puts lines up. seconds below zero means until something replaces them.
func (b *board) show(ctx context.Context, lines []string, seconds int) error {
	b.turn.Lock()
	defer b.turn.Unlock()
	text, until := strings.Join(lines, "\n"), time.Time{}
	if seconds > 0 {
		until = time.Now().Add(time.Duration(seconds) * time.Second)
	}
	if err := b.wall.message(ctx, text, max(seconds, 0)); err != nil {
		return err
	}
	b.remember(lines, until)
	return b.arrived(ctx, func(n boardNow) bool { return letters(n.Text) == letters(text) })
}

func (b *board) run(ctx context.Context, app string) error {
	b.turn.Lock()
	defer b.turn.Unlock()
	if err := b.wall.app(ctx, app); err != nil {
		return err
	}
	b.remember(nil, time.Time{})
	return b.arrived(ctx, func(n boardNow) bool { return n.App == app })
}

// clear blanks the board. With onlyOurs it ends Venus's own message, which
// brings back what it covered, and leaves anything else alone.
func (b *board) clear(ctx context.Context, onlyOurs bool) (cleared bool, err error) {
	b.turn.Lock()
	defer b.turn.Unlock()
	lines, until := b.ours()
	if onlyOurs {
		if lines == nil {
			return false, nil
		}
		now, err := b.wall.now(ctx)
		if err != nil {
			return false, err
		}
		if letters(now.Text) != letters(strings.Join(lines, "")) {
			b.remember(nil, time.Time{})
			return false, nil
		}
		if !until.IsZero() {
			// The Companion puts the earlier content back when a timed message
			// ends, so replace this one with a copy that ends in a second.
			if err := b.wall.message(ctx, strings.Join(lines, "\n"), 1); err != nil {
				return false, err
			}
			b.remember(nil, time.Time{})
			return true, b.arrived(ctx, func(n boardNow) bool { return letters(n.Text) != letters(strings.Join(lines, "")) })
		}
	}
	if err := b.wall.stop(ctx); err != nil {
		return false, err
	}
	b.remember(nil, time.Time{})
	return true, b.arrived(ctx, func(n boardNow) bool { return n.App == "" && letters(n.Text) == "" })
}

type boardView struct {
	Lines   []string   `json:"lines"`
	Source  string     `json:"source"` // blank, venus, app or other
	App     string     `json:"app,omitempty"`
	Until   *time.Time `json:"until,omitempty"`
	Problem string     `json:"problem,omitempty"`
}

func (b *board) view(ctx context.Context) boardView {
	v := boardView{Lines: []string{"", "", ""}, Source: "blank"}
	now, err := b.wall.now(ctx)
	if err != nil {
		v.Problem = err.Error()
		return v
	}
	if !now.Online {
		v.Problem = "The board isn't connected right now."
	} else if size := len([]rune(now.Text)); size != 0 && size != boardRows*boardCols {
		v.Problem = fmt.Sprintf("The Companion is set up for %d flaps, but this board has %d. Set its grid to %d rows of %d.",
			size, boardRows*boardCols, boardRows, boardCols)
	}
	// Keep the Companion's centering.
	text := []rune(now.Text)
	for i := range v.Lines {
		from := min(i*boardCols, len(text))
		v.Lines[i] = string(text[from:min(from+boardCols, len(text))])
	}
	lines, until := b.ours()
	switch {
	case letters(now.Text) == "":
	case lines != nil && letters(now.Text) == letters(strings.Join(lines, "")):
		v.Source = "venus"
		if !until.IsZero() {
			v.Until = &until
		}
	case now.App != "":
		v.Source, v.App = "app", now.App
	default:
		v.Source = "other"
	}
	return v
}
