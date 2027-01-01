package main

import (
	"context"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// "Turn off the lights when the timer is done" waits for something Venus can
// notice: a timer, the door, the end of a song, the music or the TV. Such a plan
// is kept with the reminders, so it can be listed and cancelled like one.

const mostWait = 24 * time.Hour // Then it is forgotten, because it would be a surprise.

// event is what a request waits for.
type event struct {
	kind string // timer, door open, door closed, song, music off, tv on or tv off.
	name string // Which timer, or "it".
	who  string // Who comes in, if they said. Only the door notices.
	sure bool   // It can only be that. "When the eggs are done" needs a timer for eggs.
}

const (
	onceSo  = `(?:(?:right |just )?(?:when|once|after|as soon as|whenever|the moment))`
	isDone  = `(?:is done|is up|is over|is finished|is complete|is through|ends|ended|finishes|finished|goes off|rings|runs out|expires|stops)`
	someone = `(?:i|we|someone|somebody|anyone|anybody|people|guests|my guests|they)`
	theDoor = `(?:the |my |our )?(?:front |apartment |main )?door`
)

var (
	eventRules = []struct {
		kind string
		sure bool
		says *regexp.Regexp
	}{
		{"timer", true, regexp.MustCompile(`^` + onceSo + ` (?:the |my |that |this )?(?:(.+?) )?timers? ` + isDone + `$`)},
		{"timer", true, regexp.MustCompile(`^after (?:the |my |that |this )?(?:(.+?) )?timer$`)},
		{"timer", false, regexp.MustCompile(`^` + onceSo + ` (it)(?:s| is)? (?:done|up|over|finished|ends|finishes|goes off|rings)$`)},
		{"song", true, regexp.MustCompile(`^` + onceSo + ` (?:the|this|that) (?:song|track) ` + isDone + `$`)},
		{"song", true, regexp.MustCompile(`^after (?:the|this|that) (?:song|track|one)$`)},
		{"music off", true, regexp.MustCompile(`^` + onceSo + ` (?:the )?music ` + isDone + `$`)},
		{"door open", true, regexp.MustCompile(`^` + onceSo + ` ` + theDoor + ` (?:opens|is open|is opened|gets opened)$`)},
		{"door open", true, regexp.MustCompile(`^` + onceSo + ` ` + someone + ` (?:opens?|comes? (?:in )?through|walks? (?:in )?through) ` + theDoor + `$`)},
		{"door open", true, regexp.MustCompile(`^` + onceSo + ` ` + someone + ` (?:comes? in|walks? in|arrives?|gets? here|comes? home|gets? home|gets? back|comes? back|am home|are home|enters?)$`)},
		{"door open", true, regexp.MustCompile(`^` + onceSo + ` ((?:my )?[a-z]+(?: [a-z]+)?) (?:(?:comes|gets|is|arrives|returns|walks|has come|has gotten) (?:back )?(?:home|here|in|back)|arrives|returns|(?:comes|walks) (?:in )?through ` + theDoor + `|opens ` + theDoor + `)$`)},
		{"door closed", true, regexp.MustCompile(`^` + onceSo + ` ` + theDoor + ` (?:closes|is closed|shuts|is shut|gets closed)$`)},
		{"door closed", true, regexp.MustCompile(`^` + onceSo + ` ` + someone + ` (?:closes?|shuts?) ` + theDoor + `$`)},
		{"tv off", true, regexp.MustCompile(`^` + onceSo + ` (?:the |my )?(?:tv|television) (?:turns off|goes off|is off|is turned off|shuts off)$`)},
		{"tv on", true, regexp.MustCompile(`^` + onceSo + ` (?:the |my )?(?:tv|television) (?:turns on|goes on|comes on|is on|is turned on)$`)},
		// Last, because it fits many things.
		{"timer", false, regexp.MustCompile(`^` + onceSo + ` (?:the |my )?(\w+(?: \w+)?) (?:is|are) (?:done|ready|finished)$`)},
	}
	eventBare = set("pause", "stop", "mute", "unmute", "skip", "louder", "quieter")
	tellMe    = set("tell me", "let me know", "notify me", "alert me", "warn me", "remind me", "ping me", "tell us", "let us know", "say so", "make a sound", "ring")
	happening = map[string]string{"door open": "when the door opens", "door closed": "when the door closes", "song": "when this song ends", "music off": "when the music stops", "tv on": "when the TV turns on", "tv off": "when the TV turns off"}
	happened  = map[string]string{"door open": "the door opened", "door closed": "the door closed", "song": "the song is over", "music off": "the music stopped", "tv on": "the TV turned on", "tv off": "the TV turned off"}
)

func eventIn(w words) (event, bool) {
	k := w.keys()
	for _, r := range eventRules {
		if m := r.says.FindStringSubmatch(k); m != nil {
			e := event{kind: r.kind, sure: r.sure}
			if len(m) > 1 && r.kind == "door open" {
				if e.who = person(m[1]); e.who == "" {
					continue
				}
			} else if len(m) > 1 {
				e.name = m[1]
			}
			return e, true
		}
	}
	return event{}, false
}

// whenAsked splits a request from what it waits for, which comes first or last.
func whenAsked(text string) (do string, e event, ok bool) {
	w := commandWords(text)
	first := false
	var rest words
	for i := min(len(w), 12); i > 1 && !ok; i-- {
		if e, ok = eventIn(w[:i]); ok {
			first, rest = true, w[i:]
		}
	}
	for i := 1; i < len(w) && !ok; i++ {
		if e, ok = eventIn(w[i:]); ok {
			rest = w[:i]
			for j := 1; j < len(rest); j++ { // "…when it is done when the timer is done", once Gemini has split it.
				if again, twice := eventIn(rest[j:]); twice && again.kind == e.kind {
					rest = rest[:j]
				}
			}
		}
	}
	if n := w.opens(phrases("remind me")); n > 0 && !ok { // "Remind me when the timer is done to check the oven."
		for i := len(w) - 1; i > n && !ok; i-- {
			if e, ok = eventIn(w[n:i]); ok {
				first, rest = true, append(append(words{}, w[:n]...), w[i:]...)
			}
		}
	}
	for len(rest) > 0 && (rest[0].key == "then" || rest[0].key == "and") {
		rest = rest[1:]
	}
	rest = commandWords(rest.raw())
	if do = strings.TrimRight(rest.raw(), " ,;.!?"); !ok || do == "" {
		return "", event{}, false
	}
	k := rest.keys()
	if tellMe[k] {
		return do, e, true
	}
	if len(rest) == 1 && !eventBare[k] || isQuestion(rest) && rest.opens(phrases("tell me", "tell us")) == 0 {
		return "", event{}, false
	}
	if !first && switches(do) == nil && !greets(do, e.who) {
		if _, _, both := bothAsked(do); both || maybeSeveral(do) {
			return "", event{}, false // It belongs to the last of them.
		}
	}
	_, _, every := everythingAsked(do)
	if !greets(do, e.who) && !every && !wholeCommand(do) && !asksReminder(do) && rest.opens(otherOrders) == 0 && rest.opens(moreOrders) == 0 && rest.opens(showWords) == 0 && rest.opens(putWords) == 0 && rest.opens(sayWords) == 0 && rest.opens(playWords) == 0 {
		return "", event{}, false
	}
	return do, e, true
}

// noticed is how things were a second ago.
type noticed struct {
	mu       sync.Mutex
	known    bool
	door     door
	tv       bool
	music    bool
	musicOff int // Seconds. Players pause for a moment between songs.
}

func (p *panel) doorNow() (door, bool) {
	if s, ok := p.panelConfig.home.(doorSensor); ok {
		return s.door(), true
	}
	if p.doors != nil && p.doors.ready() {
		return p.doors.door(), true
	}
	return door{}, false
}

// wait keeps a request until something happens. It is false when that isn't
// what was asked.
func (p *panel) wait(ctx context.Context, x *exchange, text string) (said string, ok bool, err error) {
	do, e, ok := whenAsked(text)
	if !ok {
		return "", false, nil
	}
	one := plan{Do: true, Text: do, Voice: x.Voice, Who: e.who, Greet: greets(do, e.who), After: e.kind, Event: happening[e.kind], At: time.Now().Add(mostWait).Round(0)}
	done := func(said string) (string, bool, error) { x.Note = "Reminder"; return said, true, nil }
	_, hasDoor := p.doorNow()
	why := "I can't tell who it is"
	switch e.kind {
	case "timer":
		var found []timer
		for _, t := range p.timers.find(e.name) {
			if !t.Done {
				found = append(found, t)
			}
		}
		if e.name == "it" {
			found = nil
			for _, t := range p.timers.snapshot() {
				if !t.Done {
					found = append(found, t)
				}
			}
		}
		if len(found) == 0 {
			if !e.sure {
				return "", false, nil
			}
			return done("That timer isn't running. Set it first, and then tell me what to do when it's done.")
		}
		t := slices.MaxFunc(found, func(a, b timer) int { return a.ID - b.ID }) // The newest.
		name := strings.TrimSuffix(t.Name, " timer")
		one.After, one.Event, one.At = "timer "+strconv.Itoa(t.ID), "when the "+name+" timer is done", t.End.Add(mostWait).Round(0)
	case "door open", "door closed":
		if !hasDoor {
			return done("I can't sense the door here yet.")
		}
		if e.who != "" {
			one.Event = "when " + e.who + " comes in"
		}
		if name := resident(e.who); name != "" && p.lobby != nil {
			e.who, one.Who, one.Event = name, name, "when "+name+" comes in"
			if p.lobby.check(ctx) == nil {
				one.Lobby, one.Since = true, time.Now().Round(0)
			} else {
				why = "The lobby door can't be reached to check who it is"
			}
		}
	case "song", "music off":
		if p.player == nil || p.player.now().Title == "" || !p.player.now().On {
			return done("Nothing is playing.")
		}
		one.Song = p.player.now().name()
	case "tv on", "tv off":
		if p.tv == nil {
			return done("The TV isn't connected yet.")
		}
	}
	w := split(do)
	tells := tellMe[w.keys()]
	switch {
	case tells:
		one.Do, one.Text = false, happened[e.kind]
		if e.who != "" {
			one.Text = "somebody came in, maybe " + aboutYou(e.who)
			if one.Lobby {
				one.Text = e.who + " is home"
			}
		}
		if e.kind == "timer" {
			one.Text = "the" + strings.TrimSuffix(strings.TrimPrefix(one.Event, "when the"), " is done") + " is done"
		}
	case asksReminder(do):
		r, when, _, _ := planAsked(do, time.Now())
		if when != nil {
			return "", false, nil // At a time as well.
		}
		one.Do, one.Alarm, one.Text, one.Link = false, r.Alarm, r.Text, r.Link
	case p.doorLater(do) != nil:
		return "", true, p.doorLater(do)
	}
	p.plans.asking = nil
	if _, err := p.plans.add(one); err != nil {
		return "", true, homeError{err}
	}
	p.hub.log("good", "Set something to do later")
	p.hub.wake()
	if e.who != "" && (one.Do || tells) {
		what := "tell you"
		if one.Do {
			what = toYou(putName(split(lowerFirst(do)), e.who))
		}
		if one.Lobby {
			return done(lobbyPlan(what, e.who))
		}
		return done("Okay, I'll " + what + " the next time the door opens. " + why + ", so I'll take it that it's " + aboutYou(e.who) + ".")
	}
	switch {
	case tells:
		return done("I'll tell you " + one.Event + ".")
	case !one.Do:
		link := " " + one.Link + " "
		if one.Text == "" {
			link = ""
		}
		return done("I'll remind you" + link + lowerFirst(one.Text) + " " + one.Event + ".")
	}
	return done("Okay, I'll " + toYou(split(lowerFirst(do))) + " " + one.Event + ".")
}

// take removes what waited for this, to carry it out.
func (s *plans) take(ready func(plan) bool) (out []plan) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.list = slices.DeleteFunc(s.list, func(x *plan) bool {
		if x.After == "" || x.Done || !ready(*x) {
			return false
		}
		out = append(out, *x)
		return true
	})
	if len(out) > 0 {
		s.saveLocked()
	}
	return out
}

func (p *panel) happen(ready func(plan) bool) {
	now := time.Now()
	list := p.plans.take(ready)
	for i := range list {
		list[i].At, list[i].After = now.Round(0), ""
		p.fire(list[i], now)
	}
	if len(list) > 0 {
		p.hub.wake()
	}
}

// notice looks every second for what requests wait for.
func (p *panel) notice() {
	n := &p.noticed
	n.mu.Lock()
	defer n.mu.Unlock()
	d, _ := p.doorNow()
	var tv, music bool
	var title string
	if p.tv != nil {
		tv = p.tv.now().On
	}
	if p.player != nil {
		now := p.player.now()
		music, title = now.On, now.name()
	}
	is := map[string]bool{}
	if n.known {
		// The door can move twice in a second.
		moved := !n.door.Since.IsZero() && (d.Open != n.door.Open || !d.Since.Equal(n.door.Since))
		is["door open"] = moved && (d.Open || d.Open == n.door.Open)
		is["door closed"] = moved && (!d.Open || d.Open == n.door.Open)
		is["tv on"], is["tv off"] = tv && !n.tv, !tv && n.tv
	}
	if !n.known {
		n.musicOff = 3 // It didn't stop just now.
	}
	if music {
		n.musicOff = 0
	} else {
		n.musicOff++
	}
	is["music off"] = n.musicOff == 3
	p.welcome(d.Open, is["door open"])
	n.known, n.door, n.tv, n.music = true, d, tv, music
	if p.lobby != nil && slices.ContainsFunc(p.plans.snapshot(), func(x plan) bool { return x.Lobby && !x.Done }) {
		p.lobby.look()
	}
	p.happen(func(x plan) bool {
		return is[x.After] && (!x.Lobby || p.lobby != nil && p.cameIn(x)) || x.After == "song" && title != "" && title != x.Song
	})

	// A cancelled timer never ends.
	running := map[string]bool{}
	for _, t := range p.timers.snapshot() {
		running["timer "+strconv.Itoa(t.ID)] = true
	}
	p.plans.take(func(x plan) bool { return strings.HasPrefix(x.After, "timer ") && !running[x.After] })
}

// whenDone rewrites what follows a timer: "set a timer for ten minutes and then
// turn off the lights".
func whenDone(do string) string { return do + " when it's done" }

// timersFirst puts what sets a timer before what waits for one.
func timersFirst(parts []string) []string {
	waits := func(s string) int {
		if _, e, ok := whenAsked(s); ok && e.kind == "timer" {
			return 1
		}
		return 0
	}
	parts = slices.Clone(parts)
	slices.SortStableFunc(parts, func(a, b string) int { return waits(a) - waits(b) })
	return parts
}
