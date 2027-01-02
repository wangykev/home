package main

import (
	"context"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"
)

// In virtual mode Core welcomes guests on the board. At home that is Home
// Assistant's job (homeassistant/packages/welcome.yaml), and these are its rules:
// when the apartment door opens, whoever was let in downstairs lately is shown for
// two minutes, once. While it stays open, new guests join the welcome.

const (
	welcomeWindow = 10 * time.Minute
	welcomeShown  = 2 * time.Minute
	mostArrivals  = 50
)

// toGreet remembers who to welcome. A name can be several people.
func (v *virtualHome) toGreet(names ...string) {
	for _, n := range names {
		v.downstairs.arrived = append(v.downstairs.arrived, guest{n, time.Now().Add(welcomeWindow)})
	}
	v.downstairs.arrived = v.downstairs.arrived[max(len(v.downstairs.arrived)-mostArrivals, 0):]
}

// toWelcome returns who the board should show, or nil if nobody is new.
func (v *virtualHome) toWelcome(justOpened bool, now time.Time) []string {
	v.sensor.Lock()
	defer v.sensor.Unlock()
	l := &v.downstairs
	var fresh []string
	for _, g := range l.arrived {
		if g.Until.After(now) {
			fresh = append(fresh, g.Name)
		}
	}
	if l.arrived = nil; len(fresh) == 0 {
		return nil
	}
	if !justOpened && now.Sub(l.welcomedAt) < welcomeShown {
		fresh = append(slices.Clone(l.welcomed), fresh...)
	}
	l.welcomed, l.welcomedAt = fresh, now
	return fresh
}

// welcome runs every second, with how the door is and whether it just opened.
// The wall gets it directly, because it isn't one of Venus's own messages.
func (p *panel) welcome(open, justOpened bool) {
	if p.room == nil || p.wall == nil || !open && !justOpened {
		return
	}
	names := p.room.toWelcome(justOpened, time.Now())
	if names == nil {
		return
	}
	if err := p.wall.message(context.Background(), welcomeText(names), int(welcomeShown/time.Second)); err != nil {
		p.hub.log("bad", "A welcome didn't reach the board")
		return
	}
	p.hub.log("good", "Welcomed a guest on the board")
}

/* ---------- Words, as in door/visitor/src/wall.js ---------- */

const nameRows = boardRows - 1 // Under "WELCOME".

var (
	between = regexp.MustCompile(`(?i)\s*(?:[,;/+&\n]|\band\b|\bwith\b|\bplus\b)\s*`)
	unshown = regexp.MustCompile(`[^A-Z0-9'.-]+`)
	titles  = regexp.MustCompile(`^(?:(?:MR|MRS|MS|DR|THE)\b\.? +)+`)
)

// flapName is a name in letters that are on the flaps, or nothing.
func flapName(name string) string {
	s := strings.TrimSpace(unshown.ReplaceAllString(flapLetters(name), " "))
	if !strings.ContainsFunc(s, func(r rune) bool { return r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' }) {
		return ""
	}
	return s
}

func cutName(s string, most int) string {
	if len(s) <= most {
		return s
	}
	return s[:most-1] + "."
}

// packNames fills lines without breaking any part, or returns nil.
func packNames(parts []string) (lines []string) {
	for _, s := range parts {
		n := len(lines)
		switch {
		case len(s) > boardCols:
			return nil
		case n > 0 && len(lines[n-1])+1+len(s) <= boardCols:
			lines[n-1] += " " + s
		default:
			lines = append(lines, s)
		}
	}
	if len(lines) > nameRows {
		return nil
	}
	return lines
}

func nameRowsFor(people []string) []string {
	if len(people) == 1 {
		w := strings.Fields(people[0])
		if all := packNames(w); all != nil {
			return all
		}
		if ends := packNames([]string{w[0], w[len(w)-1]}); ends != nil {
			return ends
		}
		return []string{cutName(w[0], boardCols)}
	}
	each := func(names []string) []string {
		out := slices.Clone(names)
		for i := range out {
			if i == len(out)-1 {
				out[i] = "& " + out[i]
			} else if i < len(out)-2 {
				out[i] += ","
			}
		}
		return out
	}
	var first []string
	for _, n := range people {
		first = append(first, cutName(strings.Fields(titles.ReplaceAllString(n, ""))[0], boardCols-2))
	}
	if all := packNames(each(people)); all != nil {
		return all
	}
	if all := packNames(each(first)); all != nil {
		return all
	}
	for k := len(people) - 1; k > 0; k-- {
		if some := packNames(each(append(slices.Clone(first[:k]), fmt.Sprintf("%d MORE", len(people)-k)))); some != nil {
			return some
		}
	}
	return []string{fmt.Sprintf("%d GUESTS", len(people))}
}

// welcomeText tries every full name first, then first names, then a count.
func welcomeText(typed []string) string {
	var people []string
	for _, n := range between.Split(strings.Join(typed, "\n"), -1) {
		if n = flapName(n); n != "" && !slices.Contains(people, n) {
			people = append(people, n)
		}
	}
	if len(people) == 0 {
		return "WELCOME!"
	}
	rows := nameRowsFor(people)
	if one := "WELCOME " + strings.Join(rows, " "); len(one) <= boardCols {
		return one
	}
	return "WELCOME\n" + strings.Join(rows, "\n")
}
