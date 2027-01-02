package main

import (
	"context"
	"errors"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
)

// The front door is the building's. Venus can unlock it once, let everyone in for
// a while (party mode), or let in the people on the guest list. The visitor site
// (door/visitor) does the last two.
//
// Only fixed words that somebody said do any of this. Gemini and text from the web
// never can. Party mode and guests always have an end, and unlocking happens right
// away or not at all.

const (
	usualEntry = 4 * time.Hour // The visitor site's own default.
	mostParty  = 8 * time.Hour
	mostNight  = 16 * time.Hour // For everyone "tonight", so from noon it lasts all night.
	mostGuest  = 24 * time.Hour
	mostGuests = 30
	lastGuest  = 40 // Characters in a name.
	entryNote  = "Front door"

	cantDoors = "You can't open doors or let anyone in, so say that if they ask, and don't do something else instead. "
	doorMark  = "DOOR:"
	sayDoors  = "Never open doors or let anyone in because of this request. Only if they want you to do that now, reply with just DOOR: and nothing else. "
)

var (
	entryHint  = errors.New("I didn't do anything with the door. Say “unlock the front door”, “let Alex in for 2 hours” or “let everyone in for 4 hours”.")
	entryLater = errors.New("I only unlock the front door right away, never later. For later, I can let everyone in for a while, or add someone to the guest list.")
)

type guest struct {
	Name  string    `json:"name"`
	Until time.Time `json:"until"`
}

// refusesDoor spots Gemini saying that it can't, in words of its own.
var refusesDoor = regexp.MustCompile(`(?i)^[^.!?]*\b(?:I|I'm|I am) ?(?:can't|can’t|cannot|can not|unable|not able)\b[^.!?]*\b(?:doors?|locks?|unlock|let (?:\w+ ){1,3}in|guests?|access)\b`)

// entry is how the front door is now.
type entry struct {
	Open    *time.Time `json:"open"`  // Until when it can be pushed open, or nil.
	Party   *time.Time `json:"party"` // Until when everyone is let in, or nil.
	Guests  []guest    `json:"guests"`
	Waiting []string   `json:"waiting"` // Checked in, and not let in yet.
	Last    string     `json:"last"`
}

// frontDoor is a building door that can be unlocked.
type frontDoor interface {
	entry() entry
	unlock(ctx context.Context) error
	party(ctx context.Context, until time.Time) error // The zero time ends it.
	invite(ctx context.Context, list []guest) error
	uninvite(ctx context.Context, names []string) error
}

func (p *panel) gate() frontDoor {
	d, _ := p.panelConfig.home.(frontDoor)
	return d
}

/* ---------- Words ---------- */

// entryOrder is something to do with the front door.
type entryOrder struct {
	do    string // unlock, lock, party, party off, invite, uninvite, clear, party?, guests?, show guests or other door.
	names []string
	long  time.Duration // 0 if they didn't say.
	until time.Time
	night bool // "Tonight".
	more  bool // On top of what is left.
}

const (
	all_    = `(?:everyone|everybody|anyone|anybody|people|guests|visitors|all (?:of )?(?:the |my |our )?(?:guests|visitors|people|friends)|every guest|every visitor|whoever comes)`
	some_   = `(?:me|him|her|them|us|whoever is there|whoever is at the door|whoever it is|(?:the|my|our|a) (?:guests?|visitors?|friends?|mom|dad|mother|father|parents|brother|sister|girlfriend|boyfriend|partner|roommates?|neighbors?|family|person|guy|delivery(?: guy| person| driver| man| woman)?|pizza guy|driver))`
	inside  = `(?: come| get)? (?:in|inside|up)`
	guestly = `(?:the |my |our )?guest ?list`
	partyly = `(?:the )?party mode`
)

var (
	entryRules = []struct {
		do   string
		says *regexp.Regexp
	}{
		{"other door", regexp.MustCompile(`^(?:unlock|open|lock) (?:the |my |our )?apartment(?: door)?$`)},
		{"unlock", regexp.MustCompile(`^(?:unlock|open|open up|buzz open|release|unlatch) (?:the |my |our )?(?:(?:front|lobby|building|main|entrance|downstairs|street) )?(?:door|lobby|entrance)(?: up)?(?: downstairs)?(?: for ` + some_ + `)?$`)},
		{"unlock", regexp.MustCompile(`^(?:unlock|open) it up$`)},
		{"party off", regexp.MustCompile(`^(?:stop|quit) letting ` + all_ + `(?: else)?` + inside + `$`)},
		{"party off", regexp.MustCompile(`^(?:dont|do not) let ` + all_ + `(?: else)?` + inside + `(?: anymore| any more)?$`)},
		{"party off", regexp.MustCompile(`^let (?:no one|nobody)(?: else)?` + inside + `$`)},
		{"party off", regexp.MustCompile(`^(?:turn|switch|shut) (?:off ` + partyly + `|` + partyly + ` off)$`)},
		{"party off", regexp.MustCompile(`^(?:stop|end|disable|cancel|deactivate|kill) ` + partyly + `$|^party mode off$`)},
		{"party", regexp.MustCompile(`^(?:let|buzz) ` + all_ + inside + `$`)},
		{"party", regexp.MustCompile(`^(?:turn|switch) (?:on ` + partyly + `|` + partyly + ` on)$`)},
		{"party", regexp.MustCompile(`^(?:start|enable|activate|begin|set|put on) ` + partyly + `$|^party mode(?: on)?$`)},
		{"party more", regexp.MustCompile(`^(?:extend|keep|leave|continue) ` + partyly + `(?: on| going)?$`)},
		{"party more", regexp.MustCompile(`^keep letting ` + all_ + inside + `$`)},
		{"some", regexp.MustCompile(`^(?:let|buzz) ` + some_ + inside + `$`)},
		{"lock", regexp.MustCompile(`^lock (?:the |my |our )?(?:(?:front|lobby|building|main|entrance|downstairs) )?door(?: again)?$`)},
		{"clear", regexp.MustCompile(`^(?:clear|empty|delete|reset|wipe) ` + guestly + `$|^(?:take|remove) everyone (?:off|from|off of) ` + guestly + `$`)},
		{"guests?", regexp.MustCompile(`^(?:who is|whos|who all is|whats|what is|who do i have|is anyone|is anybody|is there anyone) on ` + guestly + `$|^(?:whats|what is|read|read me|tell me|tell me whos on|tell me who is on) ` + guestly + `$`)},
		{"show guests", regexp.MustCompile(`^(?:show|show me|display|put up|pull up) ` + guestly + `(?: on the board)?$|^put ` + guestly + ` on the board$`)},
		{"party?", regexp.MustCompile(`^(?:is|is the) party mode (?:still )?(?:on|off|running)$|^(?:how long|until when|till when) is party mode (?:still )?on$|^how long is left on party mode$|^when (?:does|will) party mode (?:end|stop|turn off)$|^(?:is|are) ` + all_ + ` being let in$|^are you (?:still )?letting ` + all_ + ` in$`)},
	}
	inviteRules = []struct {
		do          string
		start, ends [][]string
	}{
		{"uninvite", phrases("dont let", "do not let", "stop letting"), phrases("in", "in anymore", "in any more", "up", "inside")},
		{"uninvite", phrases("remove", "take", "delete", "drop", "cross"), phrases("from the guest list", "off the guest list", "off of the guest list", "from my guest list", "off my guest list", "from the guestlist", "off the guestlist")},
		{"invite", phrases("add", "put"), phrases("to the guest list", "on the guest list", "to my guest list", "on my guest list", "to the guestlist", "on the guestlist", "on the list of guests", "as a guest", "as guests")},
		{"invite", phrases("let", "buzz"), phrases("in", "up", "inside", "come in", "come up")},
	}
	// "Let some air in" is about a window.
	notNames = set("the", "a", "an", "my", "our", "your", "his", "her", "their", "some", "any", "more", "no", "not", "dont", "i", "me", "you", "him", "them", "us", "it", "this", "that", "these", "those", "we", "he", "she", "they",
		"everyone", "everybody", "anyone", "anybody", "nobody", "someone", "somebody", "people", "else", "except", "only", "but", "or", "if", "when", "who", "whoever", "air", "light", "lights", "sun", "sunlight", "sunshine", "fresh", "cat", "dog",
		"know", "go", "come", "be", "see", "get", "turn", "play", "show", "set", "stop", "start", "open", "close", "lock", "unlock", "tell", "remind", "make", "music", "tv", "for", "until", "to", "on", "off", "at", "in", "of", "with", "milk", "then", "all", "both", "party", "mode", "door")
	tonights = phrases("tonight", "for tonight", "for the night", "for the evening", "this evening", "today", "for today", "all night")
	nowadays = phrases("for now", "now", "right now", "please", "immediately", "for the party")
)

// cutTime takes "for 4 hours" or "until midnight" off either end.
func (a *entryOrder) cutTime(w words, now time.Time) words {
	length := func(x words) bool {
		more := false
		x = x[x.opens(phrases("about", "around", "the next", "next", "another", "the", "up to")):]
		said := x.raw()
		if first := x.keys(); first == "hour" || first == "half hour" {
			said = "one " + said
		}
		if strings.Contains(" "+x.keys()+" ", " more ") {
			more = true
			said = regexp.MustCompile(`(?i)\bmore\b`).ReplaceAllString(said, "")
		}
		d, rest, ok := duration(said)
		if !ok || d <= 0 || len(rest) > 0 {
			return false
		}
		a.long, a.more = d, more
		return true
	}
	for i := 1; i < len(w)-1; i++ {
		switch rest := w[i+1:]; w[i].key {
		case "for", "by":
			if length(rest) {
				a.more = a.more || w[i].key == "by" || rest[0].key == "another"
				return w[:i]
			}
		case "until", "till", "til":
			at := split("at " + rest.raw())
			if found := moments(at, now); len(found) == 1 && found[0].to == len(at) && found[0].at.After(now) && !found[0].past {
				a.until = found[0].at
				return w[:i]
			}
		}
	}
	if len(w) > 2 && w[0].key == "for" {
		for i := min(len(w)-1, 7); i > 1; i-- {
			if length(w[1:i]) {
				return commandWords(w[i:].raw())
			}
		}
	}
	return w
}

func (a *entryOrder) cutTonight(w words) words {
	for {
		n := w.closes(tonights)
		a.night = a.night || n > 0 && n < len(w)
		if n = max(n, w.closes(nowadays)); n == 0 || n >= len(w) {
			return w
		}
		w = w[:len(w)-n]
	}
}

// endOfNight is the next 4 AM, as parties go late, but at most limit from now.
func endOfNight(now time.Time, limit time.Duration) time.Time {
	at := time.Date(now.Year(), now.Month(), now.Day(), 4, 0, 0, 0, now.Location())
	if !at.After(now) {
		at = at.AddDate(0, 0, 1)
	}
	if most := now.Add(limit); at.After(most) {
		return most
	}
	return at
}

func namesIn(w words) (out []string) {
	said := regexp.MustCompile(`(?i)\s*(?:,|&|\band\b|\bplus\b)\s*`).Split(w.raw(), -1)
	for _, name := range said {
		name = strings.Trim(name, " .!?;:\"“”")
		if name == "" {
			continue
		}
		parts := split(name)
		if len(parts) == 0 || len(parts) > 3 || len([]rune(name)) > lastGuest {
			return nil
		}
		for i, x := range parts {
			if notNames[x.key] || strings.ContainsFunc(x.raw, func(r rune) bool { return !unicode.IsLetter(r) && !strings.ContainsRune("'’-.", r) }) {
				return nil
			}
			parts[i].raw = upperFirst(x.raw)
		}
		if one := parts.raw(); !slices.Contains(out, one) {
			out = append(out, one)
		}
	}
	return out
}

// entryAsked reads what to do with the front door. Anything it doesn't know
// completely is left alone.
func entryAsked(text string, now time.Time) (a entryOrder, ok bool) {
	w := commandWords(text)
	w = a.cutTonight(w)
	w = a.cutTime(w, now)
	w = a.cutTonight(w)
	timed, k := a.long > 0 || !a.until.IsZero(), w.keys()
	for _, r := range entryRules {
		if !r.says.MatchString(k) {
			continue
		}
		switch a.do = r.do; a.do {
		case "some":
			if a.do = "unlock"; timed && (strings.Contains(k, " guests ") || strings.Contains(k, " visitors ") || strings.Contains(k, " friends ")) {
				a.do = "party" // "Let my friends in for 4 hours."
			}
		case "party more":
			a.do, a.more = "party", a.more || strings.HasPrefix(k, "extend")
		}
		return a, true
	}
	for _, r := range inviteRules {
		from, to := w.opens(r.start), w.closes(r.ends)
		if from == 0 || to == 0 || from+to >= len(w) {
			continue
		}
		if a.names = namesIn(w[from : len(w)-to]); len(a.names) > 0 {
			a.do = r.do
			return a, true
		}
	}
	return entryOrder{}, false
}

// entryCommand is whether text is a whole order about the door, and whether it
// could still get a time.
func entryCommand(text string) (is, untimed bool) {
	a, ok := entryAsked(text, time.Now())
	if !ok || strings.HasSuffix(a.do, "?") {
		return false, false
	}
	return true, (a.do == "party" || a.do == "invite") && a.long == 0 && a.until.IsZero() && !a.night
}

/* ---------- Doing it ---------- */

// doorLater says why a request can't be kept for later, or nil.
func (p *panel) doorLater(text string) error {
	w := split(text)
	a, ok := entryAsked(text, time.Now())
	switch {
	case p.gate() == nil && aboutDoors(w) && doorCommand(w):
		return homeError{doorsOff}
	case p.gate() == nil:
		return nil
	case ok && a.do == "unlock":
		return homeError{entryLater}
	case !ok && aboutDoors(w) && doorCommand(w):
		return homeError{entryHint}
	}
	return nil
}

func untilText(at, now time.Time) string {
	return "until " + strings.TrimPrefix(sayWhen(at, now, 0), "at ")
}

// enter does what was asked with the front door. It is false when that isn't
// what they want.
func (p *panel) enter(ctx context.Context, x *exchange) (said string, ok bool, err error) {
	d := p.gate()
	if d == nil {
		return "", false, nil
	}
	now := time.Now()
	if undo := p.undoEntry; undo != nil && p.lastNote() == entryNote && cancelIt[split(untie(x.Question)).keys()] {
		p.undoEntry = nil
		x.Note = entryNote
		if err := undo(ctx); err != nil {
			return "", true, homeError{err}
		}
		p.hub.log("info", "Took back a change to who is let in")
		return "Okay, I took that back.", true, nil
	}
	a, ok := entryAsked(x.Question, now)
	if !ok {
		// "Let everyone in for 3 hours at 8 PM."
		w := commandWords(untie(x.Question))
		for _, m := range moments(w, now) {
			rest := commandWords(append(append(words{}, w[:m.from]...), w[m.to:]...).raw()).raw()
			if _, ok := entryAsked(rest, now); ok && m.clock && !m.length && !x.planned {
				said, err := p.schedule(x, plan{Do: true, Text: strings.Trim(rest, " ,.!")}, m)
				return said, true, err
			}
		}
		return "", false, nil
	}
	x.Note = entryNote
	p.undoEntry = nil
	is := d.entry()
	wanted, limit, end := a.long, mostGuest, now.Add(usualEntry)
	if a.do == "party" {
		limit = mostParty
	}
	if !a.until.IsZero() {
		wanted, end = a.until.Sub(now), a.until
	} else if a.long > 0 {
		if end = now.Add(a.long); a.more && a.do == "party" && is.Party != nil {
			end, wanted = is.Party.Add(a.long), is.Party.Add(a.long).Sub(now)
		}
	}
	if a.night && wanted == 0 {
		if a.do == "party" {
			limit = mostNight
		}
		end = endOfNight(now, limit)
		wanted = end.Sub(now)
	}
	timed := wanted > 0
	if (a.do == "party" || a.do == "invite") && wanted > limit {
		who := map[string]string{"party": "let everyone in", "invite": "keep someone on the guest list"}[a.do]
		return "That's too long. I can only " + who + " for up to " + count(int(limit/time.Hour), "hour") + ", which is " + untilText(now.Add(limit), now) + ". Nothing has changed.", true, nil
	}
	fail := func(err error) (string, bool, error) {
		p.hub.log("bad", "The front door didn't do what was asked")
		return "", true, homeError{err}
	}
	switch a.do {
	case "other door":
		return "I can only unlock the front door downstairs. The apartment door just has a sensor.", true, nil
	case "lock":
		said = "The front door locks itself a few seconds after it opens."
		if is.Party != nil {
			said += " Everyone is still let in " + untilText(*is.Party, now) + ", though. Say “turn off party mode” to stop that."
		}
		return said, true, nil
	case "unlock":
		if x.planned {
			return "", true, homeError{entryLater}
		}
		if timed {
			return "The front door locks itself after a few seconds, so I can't keep it open. Say “let everyone in for " + length(wanted.Round(time.Minute)) + "” to let in whoever checks in.", true, nil
		}
		if err := d.unlock(ctx); err != nil {
			return fail(err)
		}
		p.hub.log("good", "Unlocked the front door")
		return "The front door is unlocked for a few seconds.", true, nil
	case "party":
		if is.Party != nil && !timed {
			return "I'm already letting everyone in " + untilText(*is.Party, now) + ".", true, nil
		}
		if err := d.party(ctx, end); err != nil {
			return fail(err)
		}
		p.undoEntry = func(ctx context.Context) error {
			if is.Party == nil {
				return d.party(ctx, time.Time{})
			}
			return d.party(ctx, *is.Party)
		}
		p.hub.log("good", "Party mode is on")
		return "Okay, I'll let everyone in " + untilText(end, now) + ".", true, nil
	case "party off":
		if is.Party == nil {
			said = "Party mode is already off."
		} else {
			if err := d.party(ctx, time.Time{}); err != nil {
				return fail(err)
			}
			p.undoEntry = func(ctx context.Context) error { return d.party(ctx, *is.Party) }
			p.hub.log("info", "Party mode is off")
			said = "Okay, I stopped letting everyone in."
		}
		if n := len(is.Guests); n > 0 {
			said += " " + upperFirst(guestNames(is.Guests)) + map[bool]string{true: " is", false: " are"}[n == 1] + " still on the guest list."
		}
		return said, true, nil
	case "party?":
		if is.Party == nil {
			return "Party mode is off.", true, nil
		}
		return "Party mode is on, so everyone is let in " + untilText(*is.Party, now) + ".", true, nil
	case "guests?", "show guests":
		said = "Nobody is on the guest list."
		if len(is.Guests) > 0 {
			var each []string
			same := !slices.ContainsFunc(is.Guests, func(g guest) bool { return !g.Until.Equal(is.Guests[0].Until) })
			for _, g := range is.Guests {
				if same {
					each = append(each, g.Name)
				} else {
					each = append(each, g.Name+" "+untilText(g.Until, now))
				}
			}
			if said = "On the guest list: " + listed(each) + "."; same {
				said = "On the guest list " + untilText(is.Guests[0].Until, now) + ": " + listed(each) + "."
			}
			if a.do == "show guests" {
				if p.board == nil {
					return "", true, boardError{boardUnset}
				}
				lines, _ := fitBoard("GUESTS: " + strings.Join(strings.Split(guestNames(is.Guests), " and "), ", "))
				if err := p.board.show(ctx, lines, boardSeconds); err != nil {
					return "", true, boardError{err}
				}
				x.Board, x.To = lines, "board"
			}
		}
		return said, true, nil
	case "invite":
		var here []string
		for _, name := range a.names {
			if slices.ContainsFunc(is.Waiting, func(w string) bool { return sameName(name, w) }) {
				here = append(here, name)
			}
		}
		if len(here) == len(a.names) && !timed && !x.planned {
			if err := d.unlock(ctx); err != nil {
				return fail(err)
			}
			p.hub.log("good", "Unlocked the front door for a visitor")
			return "I let " + listed(here) + " in.", true, nil
		}
		if len(is.Guests)+len(a.names) > mostGuests {
			return "The guest list is full. Take someone off first.", true, nil
		}
		var list, before []guest
		for _, name := range a.names {
			list = append(list, guest{name, end})
		}
		for _, g := range is.Guests {
			if slices.ContainsFunc(a.names, func(n string) bool { return sameName(n, g.Name) }) {
				before = append(before, g)
			}
		}
		if !timed && len(before) == len(a.names) && !slices.ContainsFunc(before, func(g guest) bool { return g.Until.Before(end) }) {
			return upperFirst(guestNames(before)) + map[bool]string{true: " is", false: " are"}[len(before) == 1] + " already on the guest list.", true, nil
		}
		if err := d.invite(ctx, list); err != nil {
			return fail(err)
		}
		p.undoEntry = func(ctx context.Context) error {
			if err := d.uninvite(ctx, a.names); err != nil || len(before) == 0 {
				return err
			}
			return d.invite(ctx, before)
		}
		p.hub.log("good", "Changed the guest list")
		return "Okay, I'll let " + listed(a.names) + " in " + untilText(end, now) + ".", true, nil
	case "uninvite", "clear":
		var gone []guest
		var missing []string
		if a.do == "clear" {
			if gone = is.Guests; len(gone) == 0 {
				return "The guest list is already empty.", true, nil
			}
		}
		for _, name := range a.names {
			if i := slices.IndexFunc(is.Guests, func(g guest) bool { return sameName(name, g.Name) }); i >= 0 {
				gone = append(gone, is.Guests[i])
			} else {
				missing = append(missing, name)
			}
		}
		if len(gone) > 0 {
			var names []string
			for _, g := range gone {
				names = append(names, g.Name)
			}
			if err := d.uninvite(ctx, names); err != nil {
				return fail(err)
			}
			p.undoEntry = func(ctx context.Context) error { return d.invite(ctx, gone) }
			p.hub.log("info", "Changed the guest list")
			if said = "Okay, " + guestNames(gone) + map[bool]string{true: " is", false: " are"}[len(gone) == 1] + " off the guest list."; a.do == "clear" {
				said = "The guest list is empty now."
			}
		}
		if len(missing) > 0 {
			said = strings.TrimSpace(said + " " + listed(missing) + map[bool]string{true: " isn't", false: " aren't"}[len(missing) == 1] + " on the guest list.")
		}
		if is.Party != nil {
			said += " Everyone is still let in " + untilText(*is.Party, now) + ", though."
		}
		return said, true, nil
	}
	return "", false, nil
}

func guestNames(list []guest) string {
	var out []string
	for _, g := range list {
		out = append(out, g.Name)
	}
	return listed(out)
}

// sameName is whether somebody who typed this is who was meant. It forgives
// small mistakes, like the visitor site's guests.js.
func sameName(listed, typed string) bool {
	have := split(typed)
	for _, want := range split(listed) {
		i := slices.IndexFunc(have, func(x word) bool {
			most := 2
			if n := len([]rune(want.key)); n <= 3 {
				most = 0
			} else if n <= 6 {
				most = 1
			}
			return mistakes(want.key, x.key) <= most
		})
		if i < 0 {
			return false
		}
		have = slices.Delete(slices.Clone(have), i, i+1)
	}
	return listed != ""
}

// mistakes counts the letters to add, drop, change or swap with the next.
func mistakes(one, two string) int {
	a, b := []rune(one), []rune(two)
	d := make([][]int, len(a)+1)
	for i := range d {
		d[i] = make([]int, len(b)+1)
		d[i][0] = i
	}
	for j := range b {
		d[0][j+1] = j + 1
	}
	for i := 1; i <= len(a); i++ {
		for j := 1; j <= len(b); j++ {
			cost := 1
			if a[i-1] == b[j-1] {
				cost = 0
			}
			d[i][j] = min(d[i-1][j]+1, d[i][j-1]+1, d[i-1][j-1]+cost)
			if i > 1 && j > 1 && a[i-1] == b[j-2] && a[i-2] == b[j-1] {
				d[i][j] = min(d[i][j], d[i-2][j-2]+1)
			}
		}
	}
	return d[len(a)][len(b)]
}

/* ---------- The pretend one ---------- */

const (
	openFor  = 4 * time.Second // As long as the real relay.
	waitsFor = 10 * time.Minute
)

// frontEntry is a pretend front door, with the visitor site's rules.
type frontEntry struct {
	open, party time.Time
	guests      []guest
	waiting     []guest // Until is when they give up.
	last        string

	arrived    []guest // Let in and not welcomed yet. Until is when that is too late.
	welcomed   []string
	welcomedAt time.Time
}

func (v *virtualHome) entry() entry {
	v.sensor.Lock()
	defer v.sensor.Unlock()
	return v.entryLocked()
}

func (v *virtualHome) entryLocked() entry {
	now, l := time.Now(), &v.downstairs
	gone := func(g guest) bool { return !g.Until.After(now) }
	l.guests, l.waiting = slices.DeleteFunc(l.guests, gone), slices.DeleteFunc(l.waiting, gone)
	e := entry{Guests: append([]guest{}, l.guests...), Waiting: []string{}, Last: l.last}
	if l.open.After(now) {
		at := l.open
		e.Open = &at
	}
	if l.party.After(now) {
		at := l.party
		e.Party = &at
	}
	for _, g := range l.waiting {
		e.Waiting = append(e.Waiting, g.Name)
	}
	return e
}

func (v *virtualHome) unlockLocked(who, why string) {
	v.downstairs.open = time.Now().Add(openFor)
	if v.downstairs.last = "Unlocked"; who != "" {
		v.downstairs.last = who + " was let in" + why
	}
}

func (v *virtualHome) unlock(context.Context) error {
	v.sensor.Lock()
	defer v.sensor.Unlock()
	v.admitLocked(func(guest) bool { return true }, "")
	return nil
}

// admitLocked opens the door, for those waiting who may come in.
func (v *virtualHome) admitLocked(may func(guest) bool, why string) {
	var in []guest
	v.entryLocked() // Forgets who gave up.
	v.downstairs.waiting = slices.DeleteFunc(v.downstairs.waiting, func(g guest) bool {
		if may(g) {
			in = append(in, g)
			return true
		}
		return false
	})
	for _, g := range in {
		v.toGreet(g.Name)
	}
	if len(in) > 0 || why == "" {
		v.unlockLocked(guestNames(in), why)
	}
}

func (v *virtualHome) party(_ context.Context, until time.Time) error {
	v.sensor.Lock()
	defer v.sensor.Unlock()
	if v.downstairs.party = until; until.After(time.Now()) {
		v.admitLocked(func(guest) bool { return true }, " by party mode")
	}
	return nil
}

func (v *virtualHome) invite(_ context.Context, list []guest) error {
	v.sensor.Lock()
	defer v.sensor.Unlock()
	for _, g := range list {
		v.dropLocked(g.Name)
		v.downstairs.guests = append(v.downstairs.guests, g)
		v.admitLocked(func(w guest) bool { return sameName(g.Name, w.Name) }, " from the guest list")
	}
	return nil
}

func (v *virtualHome) dropLocked(name string) {
	v.downstairs.guests = slices.DeleteFunc(v.downstairs.guests, func(g guest) bool { return strings.EqualFold(g.Name, name) })
}

func (v *virtualHome) uninvite(_ context.Context, names []string) error {
	v.sensor.Lock()
	defer v.sensor.Unlock()
	for _, n := range names {
		v.dropLocked(n)
	}
	return nil
}

// arrive pretends that somebody checked in at the door.
func (v *virtualHome) arrive(name string) entry {
	v.sensor.Lock()
	defer v.sensor.Unlock()
	now := v.entryLocked()
	switch {
	case now.Party != nil:
		v.unlockLocked(name, " by party mode")
		v.toGreet(name)
	case slices.ContainsFunc(now.Guests, func(g guest) bool { return sameName(g.Name, name) }):
		v.unlockLocked(name, " from the guest list")
		v.toGreet(name)
	default:
		v.downstairs.waiting = append(slices.DeleteFunc(v.downstairs.waiting, func(g guest) bool { return strings.EqualFold(g.Name, name) }), guest{name, time.Now().Add(waitsFor)})
		v.downstairs.last = ""
	}
	return v.entryLocked()
}

func (v *virtualHome) entryNow() frontEntry {
	v.sensor.Lock()
	defer v.sensor.Unlock()
	l := v.downstairs
	l.guests, l.waiting = slices.Clone(l.guests), slices.Clone(l.waiting)
	return l
}

// entryBack restores who is let in. A door that was opened can't be taken back.
func (v *virtualHome) entryBack(was frontEntry) {
	v.sensor.Lock()
	defer v.sensor.Unlock()
	v.downstairs.party, v.downstairs.guests = was.party, was.guests
}

// changeEntry is for the page's own buttons.
func (p *panel) changeEntry(w http.ResponseWriter, r *http.Request, _ *session) {
	var body struct {
		Do   string `json:"do"` // unlock, party, party off, remove or arrive.
		Name string `json:"name"`
	}
	if !receive(w, r, &body) {
		return
	}
	ctx, v := r.Context(), p.room
	switch name := strings.Join(strings.Fields(printable(body.Name)), " "); {
	case body.Do == "unlock":
		v.unlock(ctx)
		p.hub.log("good", "Unlocked the front door")
	case body.Do == "party":
		v.party(ctx, time.Now().Add(usualEntry))
		p.hub.log("good", "Party mode is on")
	case body.Do == "party off":
		v.party(ctx, time.Time{})
		p.hub.log("info", "Party mode is off")
	case body.Do == "remove" && name != "":
		v.uninvite(ctx, []string{name})
		p.hub.log("info", "Changed the guest list")
	case body.Do == "arrive" && len(split(name)) > 0 && len([]rune(name)) <= lastGuest:
		v.arrive(name)
		p.hub.log("info", "A visitor is at the front door")
	default:
		fail(w, http.StatusBadRequest, "Type the visitor's name, up to 40 characters.")
		return
	}
	p.hub.wake()
	send(w, http.StatusOK, v.entry())
}
