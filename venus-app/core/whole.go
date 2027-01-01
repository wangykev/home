package main

import (
	"regexp"
	"strings"
)

// People don't always sound finished when they are. Words that make a whole
// request end the sentence sooner, and carrying on after that still counts.

const (
	endsCommand  = 800  // Nothing is missing, however it sounded.
	endsQuestion = 1200 // "What's the weather like?" can still get a place, so the page also listens to how it sounded.
)

const (
	lampVerb = `(?:turn|switch|shut|put)`
	lampOne  = `(?:\d+|one|two|three|four|too)`
)

var (
	wholeLights = []*regexp.Regexp{
		regexp.MustCompile(`^` + lampVerb + ` (?:on|off) (?:\w+ ){0,5}(?:lights|lamps)(?: ` + lampOne + `(?: and ` + lampOne + `)*)?$`),
		regexp.MustCompile(`^` + lampVerb + ` (?:on|off) (?:\w+ ){0,4}(?:light|lamp) ` + lampOne + `$`),
		regexp.MustCompile(`^(?:turn|switch|shut) (?:\w+ ){0,5}(?:lights?|lamps?)(?: ` + lampOne + `)? (?:on|off)$`),
		regexp.MustCompile(`^(?:turn|set|dim|brighten|make|change|put) (?:\w+ ){0,5}(?:lights?|lamps?)(?: ` + lampOne + `)? (?:to|at) \d+(?: percent)?$`),
	}
	oneLamp    = regexp.MustCompile(`^` + lampVerb + ` (?:on|off) (?:\w+ ){0,4}?(\w+) (?:light|lamp)$`)
	tintLights = regexp.MustCompile(`^(?:turn|set|make|change) (?:\w+ ){0,5}(?:lights?|lamps?)(?: ` + lampOne + `)?(?: to)? (\w+)$`)
	wholeTimer = regexp.MustCompile(`^(?:cancel|stop|clear|delete) (?:\w+ ){0,3}timers?$`)
	// "Turn on the light" may be about to get a number.
	anyLamp = set("the", "a", "my", "our", "this", "that", "on", "off")
)

// wholeCommand is whether a command has all it needs. Titles and things to
// remember never count, because more of them can follow.
func wholeCommand(text string) bool {
	w := commandWords(text)
	k := w.keys()
	if len(w) < 2 {
		return false // "Stop… the timer."
	}
	if is, _ := entryCommand(text); is {
		return true
	}
	for _, r := range wholeLights {
		if r.MatchString(k) {
			return true
		}
	}
	if m := oneLamp.FindStringSubmatch(k); m != nil && !anyLamp[m[1]] {
		return true
	}
	if m := tintLights.FindStringSubmatch(k); m != nil && colorOf(m[1]) != "" {
		return true
	}
	if _, _, ok := timerAsked(text); ok || wholeTimer.MatchString(k) {
		return true
	}
	if a, ok := tvAsked(text); ok {
		return a.do != "youtube" && a.do != "later" && !a.pick
	}
	a, ok := musicAsked(text, playing{On: true, Title: "a song"}, true)
	return ok && a.do != "play" && a.do != "later" && a.do != "video"
}

// whole is how much silence ends these words when they don't sound finished, in
// ms, or 0 if they don't settle it. wait is what replies made of them.
func whole(text string, wait int) int {
	switch w := commandWords(text); {
	case wait > 0:
		return 0
	case wholeCommand(text):
		return endsCommand
	case isQuestion(w) && len(w) >= 4 && strings.HasSuffix(strings.TrimSpace(text), "?"):
		return endsQuestion
	}
	return 0
}
