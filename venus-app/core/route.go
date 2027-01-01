package main

import (
	"strconv"
	"strings"
	"unicode"
)

// Fixed words decide whether a reply goes on the split-flap board. Everything
// else is spoken. To teach Venus a new phrase, add it to a list below and an
// example to TestRoutes.

type routeKind int

const (
	routeAnswer   routeKind = iota // Ask Gemini.
	routeMessage                   // Show text exactly as given.
	routeRepeat                    // Show the last answer.
	routeApp                       // Run a live board app: time or weather.
	routeClear                     // Blank the board.
	routeTakeDown                  // End Venus's message and bring back what it covered.
	routeRead                      // Say what's on the board.
)

type route struct {
	kind    routeKind
	board   bool
	speak   bool
	text    string // The question, message or app name.
	put     bool   // "Put X on the board": X may be a message or a question.
	seconds int    // How long it stays up, or 0 for the usual time.
}

var (
	leadIns = phrases("hey venus", "ok venus", "okay venus", "venus", "hey", "ok", "okay", "please", "just", "also", "and",
		"can you", "could you", "would you", "will you", "can we", "could we", "can i", "i want you to", "i need you to",
		"id like you to", "i would like you to", "go ahead and", "lets", "maybe")
	trailers = phrases("please", "thanks", "thank you", "venus", "for me", "for us")

	showWords = phrases("show", "display", "put up", "pull up", "bring up")
	putWords  = phrases("put", "post", "write", "stick", "throw", "pin", "send", "leave")
	sayWords  = phrases("tell", "say", "speak", "read", "explain")
	bothWords = phrases("show and tell", "show me and tell me", "show us and tell us", "tell and show", "tell me and show me",
		"tell us and show us", "say and show", "show and say", "display and say", "say and display")
	never = phrases("dont", "do not", "never", "stop")
	// Openings that use a show word for something else.
	notShow = phrases("display is", "display isnt", "display was", "display wont", "display doesnt", "put up with", "show up")

	audience = phrases("me", "us", "everyone", "everybody", "them")
	links    = phrases("on", "onto", "on to", "up on", "to", "over to", "up to")
	owners   = phrases("the", "our", "my", "this", "that")
	// Whisper can hear "board" as "bored".
	boards = phrases("split flap display", "split flap board", "split flap wall", "splitflap display", "splitflap board",
		"splitflap wall", "split flap", "split flaps", "splitflap", "splitflaps", "flap display", "flap board", "flaps",
		"message board", "board", "bored", "wall", "display")

	thatOne = set("", "that", "it", "this", "that one", "this one", "that answer", "the answer", "your answer", "that again",
		"it again", "the last answer", "your last answer", "the last one", "what you said", "what you just said")
	timeApp    = set("time", "the time", "current time", "the current time", "clock", "the clock", "a clock", "time right now", "the time right now")
	weatherApp = set("weather", "forecast", "weather forecast", "weather today", "weather tomorrow", "weather outside",
		"weather right now", "weather now", "weather like", "weather like today", "weather for today", "weather for tomorrow",
		"weather this week", "temperature", "temperature outside", "forecast for today", "forecast for tomorrow")
	reading = set("what", "whats", "what is", "whats currently", "what is currently", "whats up", "whats written", "what is written", "what was", "what does it say",
		"is there anything", "is anything", "is there something", "what did you put", "what do we have", "what do you have")
	readBoard = set("what does the board say", "what does my board say", "what does the board say now", "what does the board say right now", "what is the board saying",
		"whats the board saying", "what is the board showing", "whats the board showing", "read the board", "read me the board", "read the board to me", "read out the board")
	// "How many letters fit on the board" asks about the board.
	aboutBoard = phrases("how", "why", "is", "are", "was", "did", "does", "do", "what did", "what do", "when did", "who put", "who wrote")
	literal    = phrases("saying", "that says", "which says", "to say", "that reads")
	carriers   = set("", "a message", "a note", "a sign", "the message", "the words", "something", "message")
	joiners    = phrases("and put it", "and put that", "and show it", "and show that", "and post it", "and write it", "and show me",
		"and send it", "and stick it")
	alsoSay = phrases("and say it", "and tell me", "and read it", "and read it out", "and read it aloud", "and say it out loud", "and read it to me")

	clearWords = set("clear", "blank", "wipe", "erase", "empty", "turn off", "clear off", "wipe off")
	downWords  = set("take that down", "take it down", "take this down", "take down that", "take down the message", "take the message down",
		"take that off", "take it off", "take the message off", "remove that", "remove it", "remove the message", "get rid of that",
		"get rid of it", "get rid of the message", "clear that", "clear it", "clear the message")
	units   = map[string]int{"second": 1, "seconds": 1, "minute": 60, "minutes": 60, "min": 60, "mins": 60, "hour": 3600, "hours": 3600}
	numbers = map[string]int{"a": 1, "an": 1, "one": 1, "two": 2, "three": 3, "four": 4, "five": 5, "six": 6, "seven": 7, "eight": 8,
		"nine": 9, "ten": 10, "eleven": 11, "twelve": 12, "fifteen": 15, "twenty": 20, "thirty": 30, "forty": 40, "fortyfive": 45, "fifty": 50, "sixty": 60, "ninety": 90}
)

func phrases(list ...string) [][]string {
	out := make([][]string, len(list))
	for i, s := range list {
		out[i] = strings.Fields(s)
	}
	return out
}

func set(list ...string) map[string]bool {
	out := map[string]bool{}
	for _, s := range list {
		out[s] = true
	}
	return out
}

// word keeps what was written beside the form used for matching.
type word struct{ raw, key string }
type words []word

func split(text string) words {
	var out words
	for _, raw := range strings.Fields(text) {
		key := strings.Map(func(r rune) rune {
			if unicode.IsLetter(r) || unicode.IsDigit(r) {
				return unicode.ToLower(r)
			}
			return -1
		}, raw)
		out = append(out, word{raw, key})
	}
	return out
}

func (w words) keys() string {
	out := make([]string, len(w))
	for i, x := range w {
		out[i] = x.key
	}
	return strings.Join(out, " ")
}

func (w words) raw() string {
	out := make([]string, len(w))
	for i, x := range w {
		out[i] = x.raw
	}
	return strings.Trim(strings.Join(out, " "), " ,;:.")
}

// opens returns the length of the longest listed phrase that starts w.
func (w words) opens(list [][]string) int {
	best := 0
next:
	for _, p := range list {
		if len(p) <= best || len(p) > len(w) {
			continue
		}
		for i := range p {
			if w[i].key != p[i] {
				continue next
			}
		}
		best = len(p)
	}
	return best
}

func (w words) closes(list [][]string) int {
	best := 0
	for i := range w {
		if n := w[i:].opens(list); n == len(w)-i && n > best {
			best = n
		}
	}
	return best
}

// boardAt matches "on the board" at the start of w.
func (w words) boardAt() int {
	n := w.opens(links)
	if n == 0 {
		return 0
	}
	owner := w[n:].opens(owners)
	name := w[n+owner:].opens(boards)
	if name == 0 {
		return 0
	}
	// "On board" and "to display" aren't the board, but "on split flap" is.
	if owner == 0 && !strings.Contains(w[n].key, "split") {
		return 0
	}
	return n + owner + name
}

// lasting reads "for 20 minutes" when it is all that w holds.
func (w words) lasting() (int, bool) {
	if len(w) < 2 || w[0].key != "for" {
		return 0, false
	}
	rest := w[1:]
	if rest[0].key == "about" {
		rest = rest[1:]
	}
	switch k := rest.keys(); k {
	case "half an hour", "a half hour":
		return 1800, true
	case "a couple of minutes", "a few minutes":
		return 180, true
	case "a couple of hours":
		return 7200, true
	}
	if len(rest) != 2 || units[rest[1].key] == 0 {
		return 0, false
	}
	n, ok := numbers[rest[0].key]
	if !ok {
		var err error
		if n, err = strconv.Atoi(rest[0].key); err != nil || n < 1 || n > maxBoardSeconds {
			return 0, false
		}
	}
	return min(n*units[rest[1].key], maxBoardSeconds), true
}

// cutBoard removes a closing "on the board" and an optional time after it.
func (w words) cutBoard() (rest words, seconds int, found bool) {
	for i := range w {
		n := w[i:].boardAt()
		if n == 0 {
			continue
		}
		after := w[i+n:]
		if len(after) == 0 {
			return w[:i], 0, true
		}
		if s, ok := after.lasting(); ok {
			return w[:i], s, true
		}
	}
	return w, 0, false
}

func (w words) cutLasting() (words, int) {
	for i := range w {
		if s, ok := w[i:].lasting(); ok {
			return w[:i], s
		}
	}
	return w, 0
}

var greetings = phrases("welcome", "welcome home", "hello", "hi", "good morning", "good evening", "good night", "goodnight", "goodbye", "happy birthday", "happy new year", "happy holidays", "happy anniversary", "merry christmas", "congratulations", "congrats", "thank you", "thanks", "get well soon", "good luck", "back soon", "be right back")

func boardApp(w words) string {
	k := w.keys()
	switch k {
	case "what time it is", "what time is it", "whats the time":
		return "time"
	case "what the weather is", "what the weather is like", "hows the weather", "how is the weather":
		return "weather"
	}
	if timeApp[k] {
		return "time"
	}
	if n := w.opens(phrases("whats", "what is")); n > 0 {
		w = w[n:]
	}
	if n := w.opens(phrases("the", "the current", "todays", "tomorrows", "current")); n > 0 {
		w = w[n:]
	}
	if weatherApp[w.keys()] {
		return "weather"
	}
	return ""
}

// quoted reports text that is plainly a message: in quotes, or typed in capitals.
func quoted(text string) (string, bool) {
	r := []rune(text)
	if len(r) > 2 && strings.ContainsRune(`"“”'‘’`, r[0]) && strings.ContainsRune(`"“”'‘’`, r[len(r)-1]) {
		return string(r[1 : len(r)-1]), true
	}
	letters := 0
	for _, c := range r {
		if unicode.IsLower(c) {
			return text, false
		}
		if unicode.IsUpper(c) {
			letters++
		}
	}
	return text, letters >= 2
}

// content turns what should be shown into a route.
func content(w words, put bool, seconds int, allCaps bool) route {
	r := route{board: true, seconds: seconds, put: put}
	if thatOne[w.keys()] {
		r.kind = routeRepeat
		return r
	}
	// "Display welcome on the board" gives the words themselves.
	if n := w.opens(greetings); !put && n > 0 && len(w) <= n+4 && !mentions(w.raw(), []string{" in ", " how "}) {
		r.kind, r.text = routeMessage, strings.TrimRight(w.raw(), " .,")
		return r
	}
	if app := boardApp(w); app != "" {
		r.kind, r.text = routeApp, app
		return r
	}
	if put {
		for i := range w {
			if n := w[i:].opens(literal); n > 0 && i+n < len(w) && carriers[w[:i].keys()] {
				r.kind, r.text = routeMessage, w[i+n:].raw()
				if inner, ok := quoted(r.text); ok {
					r.text = inner
				}
				return r
			}
		}
		if w[0].key == "that" {
			w = w[1:]
		}
		if text, ok := quoted(w.raw()); ok && !allCaps {
			r.kind, r.text = routeMessage, text
			return r
		}
	}
	r.text = w.raw()
	return r
}

func decide(text string) route {
	spoken := route{speak: true, text: strings.TrimSpace(text)}
	w := split(text)
	_, allCaps := quoted(text)
	for n := w.opens(leadIns); n > 0; n = w.opens(leadIns) {
		w = w[n:]
	}
	for n := w.closes(trailers); n > 0; n = w.closes(trailers) {
		w = w[:len(w)-n]
	}
	if len(w) == 0 || w.opens(never) > 0 || w.opens(notShow) > 0 {
		return spoken
	}
	bare, seconds, onBoard := w.cutBoard()

	// Commands about the board itself.
	k := w.keys()
	if name := len(w) - w.closes(boards); name < len(w) && name > 0 {
		verb := w[:name]
		if n := verb.closes(owners); n > 0 {
			verb = verb[:len(verb)-n]
		}
		if clearWords[verb.keys()] {
			return route{kind: routeClear, speak: true}
		}
		if v := verb.keys(); strings.HasSuffix(v, " off") || strings.HasSuffix(v, " from") {
			if downWords[v] || downWords[strings.TrimSuffix(v, " from")] {
				return route{kind: routeTakeDown, speak: true}
			}
		}
	}
	if downWords[k] {
		return route{kind: routeTakeDown, speak: true}
	}
	asked := bare
	if n := asked.opens(sayWords); n > 0 {
		asked = asked[n:]
		asked = asked[asked.opens(audience):]
	}
	if onBoard && reading[asked.keys()] || readBoard[k] {
		return route{kind: routeRead, speak: true}
	}

	// Both.
	if n := w.opens(bothWords); n > 0 {
		rest := bare[min(n, len(bare)):]
		r := content(rest[rest.opens(audience):], false, seconds, allCaps)
		r.speak = true
		return r
	}
	if n := bare.closes(joiners); n > 0 && n < len(bare) {
		if m := bare.opens(sayWords); m > 0 {
			bare = bare[m:]
			bare = bare[bare.opens(audience):]
			n = min(n, len(bare))
		}
		r := content(bare[:len(bare)-n], false, seconds, allCaps)
		r.speak = true
		return r
	}

	if w.opens(sayWords) > 0 {
		return spoken
	}
	also := false
	if n := w.closes(alsoSay); n > 0 && n < len(w) && (w.opens(showWords) > 0 || w.opens(putWords) > 0) {
		also = true
		w = w[:len(w)-n]
		bare, seconds, onBoard = w.cutBoard()
	}
	finish := func(r route) route { r.speak = also; return r }

	if n := w.opens(showWords); n > 0 {
		rest := bare[min(n, len(bare)):]
		rest = rest[rest.opens(audience):]
		return finish(content(rest, w[0].key == "put", seconds, allCaps))
	}
	if it, ok := strings.CutSuffix(bare[min(1, len(bare)):].keys(), " up"); ok && w[0].key == "leave" && thatOne[it] {
		return spoken // "Leave it up" is about what's there now.
	}
	if n := w.opens(putWords); n > 0 {
		if onBoard {
			rest := bare[min(n, len(bare)):]
			if rest.keys() == "" && w[0].key != "put" {
				return spoken
			}
			return finish(content(rest, true, seconds, allCaps))
		}
		if thatOne[strings.TrimSuffix(w[n:].keys(), " up")] && strings.HasSuffix(k, " up") {
			return finish(route{kind: routeRepeat, board: true})
		}
		// "Put on the board that dinner is ready", "leave a note on the board saying hi".
		for i := n; i < len(w); i++ {
			m := w[i:].boardAt()
			if m == 0 {
				continue
			}
			before, after := w[n:i], w[i+m:]
			after, seconds = after.cutLasting()
			if len(after) == 0 {
				break
			}
			if len(before) == 0 {
				return finish(content(after, true, seconds, allCaps))
			}
			if q := after.opens(literal); q > 0 && carriers[before.keys()] {
				return finish(content(after, true, seconds, allCaps))
			}
			break
		}
		return spoken
	}
	if onBoard && len(bare) > 0 {
		// A comma means the board is where to put it: "How long for pasta, on the board".
		if bare.opens(aboutBoard) > 0 && !strings.HasSuffix(bare[len(bare)-1].raw, ",") {
			return spoken
		}
		return content(bare, false, seconds, allCaps)
	}
	return spoken
}
