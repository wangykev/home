package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Timers run in Core. The page counts them down, the page and Voice ring, and they go on the
// board only when someone asks to see them. They end if Core restarts.

const (
	maxTimers  = 10
	maxTimer   = 24 * time.Hour
	ringFor    = 10 * time.Minute // Then a finished timer goes away by itself.
	soundFor   = 2 * time.Minute  // How much of that makes a noise.
	timerStyle = " To set a timer, or to change one, reply only with TIMER: SET, its length and what it is for, such as TIMER: SET 20 minutes rice, or TIMER: ADD 5 minutes rice, or TIMER: CANCEL rice, or TIMER: CANCEL ALL. " +
		"Do that only when they ask for one."
)

type timer struct {
	ID   int       `json:"id"`
	Name string    `json:"name"` // What it is for, or its length.
	End  time.Time `json:"end"`
	Done bool      `json:"done"`
	stop *time.Timer
}

type timers struct {
	mu       sync.Mutex
	list     []*timer
	next     int
	done     func(name string) // Called when one ends, without the lock.
	ended    func(id int)      // The same, for what waits for it. May be nil.
	changed  func()            // Called after any change, without the lock.
	counting map[int]bool      // On the board.
	rows     []string          // What the board shows for them.
}

func (t *timers) snapshot() []timer {
	t.mu.Lock()
	defer t.mu.Unlock()
	out := make([]timer, 0, len(t.list))
	for _, x := range t.list {
		out = append(out, *x)
	}
	slices.SortStableFunc(out, func(a, b timer) int { return a.End.Compare(b.End) })
	return out
}

func (t *timers) tell() {
	if t.changed != nil {
		t.changed()
	}
}

func (t *timers) counted() (ids []int, rows []string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	for id := range t.counting {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	return ids, t.rows
}

func (t *timers) setCounting(ids map[int]bool, rows []string) {
	t.mu.Lock()
	t.counting, t.rows = ids, rows
	t.mu.Unlock()
	t.tell()
}

// resume starts timers again after a restart. One that ended meanwhile rings now.
func (t *timers) resume(list []timer) {
	t.mu.Lock()
	defer t.mu.Unlock()
	for _, old := range list {
		if old.ID <= 0 || time.Since(old.End) > lateTimer || time.Until(old.End) > maxTimer*2 {
			continue
		}
		x := &timer{ID: old.ID, Name: old.Name, End: old.End, Done: old.Done}
		t.next = max(t.next, x.ID)
		t.list = append(t.list, x)
		if x.Done {
			x.stop = time.AfterFunc(max(time.Until(x.End.Add(ringFor)), 0), func() { t.remove(x.ID) })
			continue
		}
		if time.Now().After(x.End) {
			x.End = time.Now()
		}
		x.stop = time.AfterFunc(time.Until(x.End), func() { t.finish(x) })
	}
}

func (t *timers) set(name string, long time.Duration) (*timer, error) {
	defer t.tell()
	if long < time.Second || long > maxTimer {
		return nil, homeSays{"A timer can run for up to 24 hours."}
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if len(t.list) >= maxTimers {
		return nil, homeSays{"There are already ten timers. Cancel one first."}
	}
	t.next++
	x := &timer{ID: t.next, Name: name, End: time.Now().Add(long)}
	t.list = append(t.list, x)
	x.stop = time.AfterFunc(long, func() { t.finish(x) })
	return x, nil
}

func (t *timers) finish(x *timer) {
	t.mu.Lock()
	if !slices.Contains(t.list, x) || x.Done || time.Until(x.End) > 50*time.Millisecond {
		t.mu.Unlock()
		return
	}
	x.Done = true
	x.stop = time.AfterFunc(ringFor, func() { t.remove(x.ID) })
	done, ended := t.done, t.ended
	t.mu.Unlock()
	t.tell()
	done(x.Name)
	if ended != nil {
		ended(x.ID)
	}
}

func (t *timers) remove(id int) bool {
	defer t.tell()
	t.mu.Lock()
	defer t.mu.Unlock()
	for i, x := range t.list {
		if x.ID == id {
			x.stop.Stop()
			t.list = slices.Delete(t.list, i, i+1)
			return true
		}
	}
	return false
}

// add moves the end of a timer. One that has finished runs again.
func (t *timers) add(id int, more time.Duration) time.Time {
	defer t.tell()
	t.mu.Lock()
	defer t.mu.Unlock()
	for _, x := range t.list {
		if x.ID != id {
			continue
		}
		from := x.End
		if x.Done {
			from = time.Now()
		}
		x.stop.Stop()
		x.Done, x.End = false, from.Add(min(more, maxTimer))
		x.stop = time.AfterFunc(time.Until(x.End), func() { t.finish(x) })
		return x.End
	}
	return time.Time{}
}

// ringing is whether a finished timer should be heard now.
func (t *timers) ringing() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return slices.ContainsFunc(t.list, func(x *timer) bool { return x.Done && time.Since(x.End) < soundFor })
}

// silence stops every timer that is ringing.
func (t *timers) silence() (n int) {
	for _, x := range t.snapshot() {
		if x.Done && t.remove(x.ID) {
			n++
		}
	}
	return n
}

func left(end time.Time) string {
	s := int(time.Until(end).Seconds() + .999)
	switch {
	case s < 60:
		return count(max(s, 1), "second")
	case s < 3600:
		return count((s+30)/60, "minute")
	}
	if m := (s + 30) / 60 % 60; m > 0 {
		return count((s+30)/3600, "hour") + " and " + count(m, "minute")
	}
	return count((s+30)/3600, "hour")
}

func (t *timers) describe() string { return describeTimers(t.snapshot()) }

func describeTimers(list []timer) string {
	var out []string
	for _, x := range list {
		if x.Done {
			out = append(out, x.Name+" has finished")
		} else {
			out = append(out, x.Name+" has "+left(x.End)+" left")
		}
	}
	if len(out) == 0 {
		return " No timers are running."
	}
	return " Timers: " + strings.Join(out, "; ") + "."
}

/* ---------- Words ---------- */

var (
	timerFillers = set("set", "start", "make", "create", "give", "me", "run", "begin", "a", "an", "another", "new", "the", "my", "for", "of", "to", "called", "named", "timer", "please", "and", "with", "on", "in", "up", "put")
	timerVerbs   = phrases("set", "start", "make", "create", "give me", "run", "begin", "a", "an", "another", "new", "put on", "timer")
	timerOther   = []string{" cancel ", " stop ", " pause ", " add ", " left ", " remaining ", " extend ", " change ", " long ", " more ", " less ", " remove ", " delete ", " reset ", " timers ", " when ", " if ", " after ", " two timers ", " and another ", " and one ", " finished ", " done ", " went "}
	theTimer     = set("timer", "the timer", "my timer", "timers", "the timers", "my timers", "a timer", "all timers", "all the timers", "all my timers")
	silenceWords = set("stop", "stop it", "stop that", "stop the timer", "stop timer", "stop the alarm", "turn off the timer", "turn the timer off", "quiet", "be quiet", "dismiss", "okay stop", "thats enough", "enough", "got it", "thanks", "thank you")
)

// duration reads "1 hour and 30 minutes" anywhere in the text, and returns the
// other words.
func duration(text string) (d time.Duration, rest words, ok bool) {
	w := split(strings.ReplaceAll(text, "-", " "))
	number := func(i int) (float64, int) {
		if i >= len(w) {
			return 0, 0
		}
		if n, err := strconv.ParseFloat(strings.Trim(w[i].raw, ",.;:!?"), 64); err == nil && n > 0 && n < 100000 {
			return n, 1
		}
		n, known := numbers[w[i].key]
		if !known {
			return 0, 0
		}
		if i+1 < len(w) && n >= 20 && n%10 == 0 {
			if m, more := numbers[w[i+1].key]; more && m < 10 && w[i+1].key != "a" && w[i+1].key != "an" {
				return float64(n + m), 2
			}
		}
		return float64(n), 1
	}
	last := 0
	for i := 0; i < len(w); {
		switch {
		case last > 0 && w[i:].opens(phrases("and a half")) == 3:
			d += time.Duration(last) * time.Second / 2
			i += 3
			continue
		case w[i:].opens(phrases("half an hour", "half a hour")) == 3:
			d, i, ok, last = d+30*time.Minute, i+3, true, 0
			continue
		case w[i:].opens(phrases("a half hour")) == 3:
			d, i, ok, last = d+30*time.Minute, i+3, true, 0
			continue
		case w[i:].opens(phrases("a couple of minutes")) == 4:
			d, i, ok, last = d+2*time.Minute, i+4, true, 0
			continue
		}
		if n, used := number(i); used > 0 && i+used < len(w) {
			if u := units[w[i+used].key]; u > 0 {
				d += time.Duration(n * float64(u) * float64(time.Second))
				last, ok, i = u, true, i+used+1
				continue
			}
		}
		rest = append(rest, w[i])
		i++
	}
	return d, rest, ok
}

// timerAsked reads a plain request such as "set a 20 minute pasta timer".
// Anything less plain goes to Gemini.
func timerAsked(text string) (name string, long time.Duration, ok bool) {
	w := commandWords(text)
	keys := " " + w.keys() + " "
	if !strings.Contains(keys, " timer ") || isQuestion(w) {
		return "", 0, false
	}
	long, rest, found := duration(w.raw())
	if !found || mentions(text, timerOther) {
		return "", 0, false
	}
	if _, starts := numbers[w[0].key]; w.opens(timerVerbs) == 0 && !starts && (w[0].key == "" || w[0].key[0] > '9') {
		return "", 0, false
	}
	var kept []string
	for _, x := range rest {
		if !timerFillers[x.key] {
			kept = append(kept, x.raw)
		}
		if _, n := strconv.Atoi(x.key); n == nil {
			return "", 0, false // A second number means something else is meant.
		}
	}
	if len(kept) > 3 {
		return "", 0, false
	}
	return strings.Trim(strings.Join(kept, " "), " ,.;:!"), long, true
}

// length is exact, so that "5 minutes and 30 seconds" isn't called 6 minutes.
func length(d time.Duration) string {
	s := int(d.Seconds() + .5)
	var out []string
	for _, u := range []struct {
		size int
		name string
	}{{3600, "hour"}, {60, "minute"}, {1, "second"}} {
		if n := s / u.size; n > 0 {
			out = append(out, count(n, u.name))
		}
		s %= u.size
	}
	if len(out) == 0 {
		return "1 second"
	}
	if len(out) == 3 {
		return out[0] + ", " + out[1] + " and " + out[2]
	}
	return strings.Join(out, " and ")
}

func lengthName(d time.Duration) string {
	return strings.NewReplacer("hours", "hour", "minutes", "minute", "seconds", "second").Replace(length(d)) + " timer"
}

func (p *panel) startTimer(name string, long time.Duration) (*timer, string, error) {
	name = short(strings.TrimSpace(name), 40)
	said := "Timer set for " + length(long) + "."
	if name == "" {
		name = lengthName(long)
	} else {
		said = "Timer set for " + length(long) + ": " + name + "."
	}
	x, err := p.timers.set(name, long)
	if err != nil {
		return nil, "", err
	}
	p.hub.log("good", "Set a timer")
	return x, said, nil
}

// find returns the timers that name could mean.
func (t *timers) find(name string) (out []timer) {
	all := t.snapshot()
	key := split(name).keys()
	for _, f := range []string{" timer", " timers"} {
		key = strings.TrimSuffix(key, f)
	}
	if key = strings.TrimPrefix(key, "the "); key == "" || key == "timer" || key == "all" {
		return all
	}
	for _, x := range all {
		if k := split(x.Name).keys(); strings.Contains(k, key) || strings.Contains(key, k) {
			out = append(out, x)
		}
	}
	return out
}

func (p *panel) timerCommand(ctx context.Context, x *exchange, what string, show func([]string) error) (string, error) {
	do, rest, _ := strings.Cut(what, " ")
	long, others, timed := duration(rest)
	name := others.raw()
	switch strings.ToUpper(do) {
	case "SET":
		if !timed {
			return "How long should the timer be?", nil
		}
		t, said, err := p.startTimer(name, long)
		if err != nil {
			return "", err
		}
		if show != nil {
			err = p.showTimers(ctx, []timer{*t}, show)
		}
		return said, err
	case "SHOW":
		if show == nil {
			if len(p.plans.snapshot()) > 0 {
				if len(p.timers.snapshot()) == 0 {
					return strings.TrimSpace(p.plans.describe()), nil
				}
				return strings.TrimSpace(p.timers.describe() + p.plans.describe()), nil
			}
			return strings.TrimSpace(p.timers.describe()), nil
		}
		found := p.timers.find(name)
		if len(found) == 0 {
			return "", boardError{errors.New("There's no timer running.")}
		}
		return strings.TrimSpace(describeTimers(found)), p.showTimers(ctx, found, show)
	case "ADD", "CANCEL":
		found := p.timers.find(name)
		all := strings.EqualFold(strings.TrimSpace(name), "all")
		if reminders := p.matching(name, false); len(found) == 0 && !all && len(reminders) == 1 {
			// "Add 5 minutes to the chicken" can mean a reminder.
			x.Note = "Reminder"
			one := reminders[0]
			if strings.EqualFold(do, "CANCEL") {
				p.plans.remove(one.ID)
				return "Cancelled: " + one.what() + " " + one.When + ".", nil
			}
			if timed {
				return "Okay, " + one.what() + " is now " + sayWhen(p.plans.shift(one.ID, long), time.Now(), one.Days) + ".", nil
			}
		}
		switch {
		case len(found) == 0 && len(p.timers.snapshot()) == 0:
			return "There's no timer running.", nil
		case len(found) == 0:
			return "I don't have that timer." + p.timers.describe(), nil
		case len(found) > 1 && !all:
			var names []string
			for _, f := range found {
				names = append(names, f.Name)
			}
			return "Which one: " + strings.Join(names, " or ") + "?", nil
		}
		if strings.EqualFold(do, "ADD") {
			if !timed {
				return "How much time should I add?", nil
			}
			end := p.timers.add(found[0].ID, long)
			p.hub.log("info", "Changed a timer")
			return "Okay, " + left(end) + " left on " + found[0].Name + ".", nil
		}
		for _, f := range found {
			p.timers.remove(f.ID)
		}
		p.hub.log("info", "Cancelled a timer")
		if len(found) > 1 {
			return "All timers cancelled.", nil
		}
		return "Cancelled " + found[0].Name + ".", nil
	}
	return "I'm not sure what to do with the timer.", nil
}

/* ---------- On the board ---------- */

func timerRows(list []timer) (rows []string) {
	for _, t := range list[:min(len(list), boardRows)] {
		time := "DONE"
		if !t.Done {
			m := int(t.left().Minutes() + .999)
			if time = fmt.Sprintf("%d MIN", max(m, 1)); m >= 60 {
				time = fmt.Sprintf("%dH %02dM", m/60, m%60)
			}
		}
		label := "TIMER"
		if name, _ := fitBoard(t.Name); !strings.HasSuffix(t.Name, " timer") && len(name) > 0 {
			// "Check the rice" is about the rice, so keep the end.
			w := strings.Fields(strings.Join(name, " "))
			for len(w) > 1 && (len(strings.Join(w, " "))+1+len(time) > boardCols || w[0] == "THE" || w[0] == "TO") {
				w = w[1:]
			}
			label = strings.Join(w, " ")
			label = label[:min(len(label), boardCols-1-len(time))]
		}
		rows = append(rows, label+" "+time)
	}
	return rows
}

func (t timer) left() time.Duration { return time.Until(t.End) }

// showTimers puts timers on the board and keeps them counting for as long as
// nothing else goes up.
func (p *panel) showTimers(ctx context.Context, list []timer, show func([]string) error) error {
	rows := timerRows(list)
	if err := show(rows); err != nil {
		return err
	}
	ids := map[int]bool{}
	for _, t := range list {
		ids[t.ID] = true
	}
	p.countOnBoard(rows, ids)
	return nil
}

func (p *panel) countOnBoard(rows []string, ids map[int]bool) {
	p.timers.setCounting(ids, rows)
	go func() {
		for {
			time.Sleep(p.tick)
			var now []timer
			running := false
			most := time.Duration(0)
			for _, t := range p.timers.snapshot() {
				if ids[t.ID] {
					now = append(now, t)
					running = running || !t.Done
					most = max(most, t.left())
				}
			}
			if len(now) == 0 {
				if lines, _ := p.board.ours(); slices.Equal(lines, rows) {
					ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
					p.board.clear(ctx, true) // It was cancelled.
					cancel()
				}
				return
			}
			next := timerRows(now)
			if slices.Equal(next, rows) {
				if lines, _ := p.board.ours(); !slices.Equal(lines, rows) || !running {
					return
				}
				continue
			}
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			swapped, err := p.board.swap(ctx, rows, next, int((max(most, 0) + ringFor).Seconds()))
			cancel()
			if err != nil {
				continue // Offline for a moment. Try again.
			}
			if !swapped {
				return
			}
			rows = next
			p.timers.setCounting(ids, rows)
		}
	}()
}

// swap replaces one of our messages, unless something else is up by now.
func (b *board) swap(ctx context.Context, from, to []string, seconds int) (bool, error) {
	b.turn.Lock()
	defer b.turn.Unlock()
	if lines, _ := b.ours(); !slices.Equal(lines, from) {
		return false, nil
	}
	now, err := b.wall.now(ctx)
	if err != nil {
		return false, err
	}
	if letters(now.Text) != letters(strings.Join(from, "")) {
		return false, nil
	}
	if err := b.wall.message(ctx, strings.Join(to, "\n"), seconds); err != nil {
		return false, err
	}
	b.remember(to, time.Now().Add(time.Duration(seconds)*time.Second))
	b.setMade()
	return true, nil
}

func (p *panel) stopTimer(w http.ResponseWriter, r *http.Request, _ *session) {
	var body struct {
		ID int `json:"id"`
	}
	if !receive(w, r, &body) {
		return
	}
	if p.timers.remove(body.ID) {
		p.hub.log("info", "Stopped a timer")
	}
	send(w, http.StatusOK, map[string]any{"timers": p.timers.snapshot()})
}
