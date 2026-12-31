package main

import (
	"encoding/json"
	"errors"
	"log"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"
)

// What Core is in the middle of is kept in a file too, so an update or a power
// cut while someone is cooking loses nothing: the conversation, guides, timers,
// and which message on the board is Venus's.

const lateTimer = time.Hour // A timer that ended longer ago than this while Core was off is dropped.

type savedTurn struct {
	Asked, Said string
	Live        bool
	At          time.Time
}

type savedShown struct {
	Lines         []string
	Asked, Answer string
	Live          bool
	At            time.Time
}

type savedGuide struct {
	Title, Takes       string
	Ingredients, Steps [][3]string
	Step               int
	At                 time.Time
}

type savedPager struct {
	Name, Full string
	Pages      [][]string
	At         int
}

type savedState struct {
	Last      time.Time
	Turns     []savedTurn
	Shown     []savedShown
	Guides    []savedGuide
	LastText  string
	LastBrief string
	Exchanges []exchange
	Pager     *savedPager
	Timers    []timer
	Counting  []int    // Timers counting on the board,
	Rows      []string // and what it shows for them.
	Lines     []string
	Until     time.Time
	Made      bool
}

type stateFile struct {
	mu   sync.Mutex
	file string // Empty keeps it all in RAM.
}

// replaceFile writes a file in one step, readable only by Core.
func replaceFile(file string, v any) error {
	text, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(file), filepath.Base(file)+".*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	_, err = tmp.Write(text)
	if err == nil {
		err = tmp.Sync()
	}
	if closed := tmp.Close(); err == nil {
		err = closed
	}
	if err != nil {
		return err
	}
	return os.Rename(tmp.Name(), file)
}

// readFile fills v. A damaged file is kept aside, rather than written over.
func readFile(file string, v any) bool {
	text, err := os.ReadFile(file)
	if err == nil {
		err = json.Unmarshal(text, v)
	}
	if err == nil {
		return true
	}
	if !errors.Is(err, os.ErrNotExist) {
		log.Printf("read %s: %v", filepath.Base(file), err)
		os.Rename(file, file+".bad")
	}
	return false
}

func packItems(list []item) (out [][3]string) {
	for _, i := range list {
		out = append(out, [3]string{i.full, i.plain, i.short})
	}
	return out
}

func unpackItems(list [][3]string) (out []item) {
	for _, i := range list {
		out = append(out, item{i[0], i[1], i[2]})
	}
	return out
}

// save writes the present state. A failure is logged, but never stops a reply.
func (p *panel) save() {
	p.saved.mu.Lock() // Also keeps an older state from replacing a newer one.
	defer p.saved.mu.Unlock()
	if p.saved.file == "" {
		return
	}
	var s savedState
	c := p.chat
	c.mu.Lock()
	s.Last, s.LastText, s.LastBrief = c.last, c.lastText, c.lastBrief
	s.Exchanges = append(s.Exchanges, c.exchanges...)
	for _, t := range c.turns {
		s.Turns = append(s.Turns, savedTurn{t.asked, t.said, t.live, t.at})
	}
	for _, x := range c.shown {
		s.Shown = append(s.Shown, savedShown{x.lines, x.asked, x.answer, x.live, x.at})
	}
	for _, g := range c.guides {
		s.Guides = append(s.Guides, savedGuide{g.title, g.takes, packItems(g.ingredients), packItems(g.steps), g.step, g.at})
	}
	if g := c.pager; g != nil {
		s.Pager = &savedPager{g.name, g.full, g.pages, g.at}
	}
	c.mu.Unlock()
	s.Timers = p.timers.snapshot()
	s.Counting, s.Rows = p.timers.counted()
	if p.board != nil {
		s.Lines, s.Until = p.board.ours()
		s.Made = p.board.isMade()
	}
	if err := replaceFile(p.saved.file, s); err != nil {
		log.Printf("save the conversation: %v", err)
	}
}

// restore picks up where Core left off. It runs before anything else can.
func (p *panel) restore() {
	var s savedState
	if p.saved.file == "" || !readFile(p.saved.file, &s) {
		return
	}
	c := p.chat
	if time.Since(s.Last) < contextLife {
		c.last, c.lastText, c.lastBrief, c.exchanges = s.Last, s.LastText, s.LastBrief, s.Exchanges
		for _, t := range s.Turns {
			c.turns = append(c.turns, turn{t.Asked, t.Said, t.Live, t.At})
		}
		for _, g := range s.Guides {
			if len(g.Steps) > 0 && g.Step >= 0 && g.Step <= len(g.Steps) {
				c.guides = append(c.guides, &guide{title: g.Title, takes: g.Takes, ingredients: unpackItems(g.Ingredients), steps: unpackItems(g.Steps), step: g.Step, at: g.At})
			}
		}
	}
	// The board can outlast the conversation.
	for _, x := range s.Shown {
		c.shown = append(c.shown, shown{x.Lines, x.Asked, x.Answer, x.Live, x.At})
	}
	if g := s.Pager; g != nil && g.At >= 0 && g.At < len(g.Pages) {
		c.pager = &pager{name: g.Name, full: g.Full, pages: g.Pages, at: g.At}
	}
	if p.board != nil && len(s.Lines) > 0 {
		p.board.remember(s.Lines, s.Until)
		if s.Made {
			p.board.setMade()
		}
	}
	p.timers.resume(s.Timers)
	ids := map[int]bool{}
	for _, t := range p.timers.snapshot() {
		if slices.Contains(s.Counting, t.ID) {
			ids[t.ID] = true
		}
	}
	if p.board != nil && len(ids) > 0 && len(s.Rows) > 0 && slices.Equal(s.Rows, s.Lines) {
		p.countOnBoard(s.Rows, ids)
	}
}
