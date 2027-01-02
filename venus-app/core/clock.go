package main

import (
	"regexp"
	"time"
)

// Core knows the time and date here, so neither Gemini nor a search is needed.
// Questions about other places or days don't match, and go to Gemini.
var (
	timeLead = `^(?:(?:hey|hi|ok|okay|venus|so|um|uh|and|please|quick question) )*(?:(?:can|could|would|will) you )?(?:please )?(?:(?:tell|give) (?:me|us) |do you (?:know|have) |do you happen to know |have you got )?`
	timeTail = `(?: (?:is it|it is|please|now|right now|currently|again|venus|here|thanks|thank you))*$`

	askTime = regexp.MustCompile(timeLead + `(?:what time is it|what time it is|(?:(?:whats|what is) )?the (?:current |exact )?time|what the (?:current )?time is|current time|time check)` + timeTail)
	askDate = regexp.MustCompile(timeLead + `(?:(?:(?:whats|what is) )?(?:the (?:current )?date|todays date)(?: today)?|what the date is(?: today)?|(?:what|which) (?:date|day|day of the week) (?:is it|it is|is today|today is)(?: today)?|(?:whats|what is) today|what todays date is)` + timeTail)
	askBoth = regexp.MustCompile(timeLead + `(?:(?:whats|what is) )?(?:the )?(?:current )?(?:date and (?:the )?time|time and (?:the )?date|day and (?:the )?time|time and (?:the )?day)` + timeTail)
	askNext = regexp.MustCompile(timeLead + `(?:(?:(?:whats|what is) )?tomorrows date|(?:whats|what is) the date tomorrow|(?:what|which) (?:date|day|day of the week) (?:is it tomorrow|is tomorrow|tomorrow is))` + timeTail)
	askYear = regexp.MustCompile(timeLead + `(?:what|which) year (?:is it|it is|are we in)` + timeTail)
)

// tellTime answers "what time is it?" and the like, or returns nothing.
func tellTime(text string, now time.Time) string {
	const clock, day = "3:04 PM", "Monday, January 2"
	k := split(text).keys()
	switch {
	case askTime.MatchString(k):
		return "It's " + now.Format(clock) + "."
	case askDate.MatchString(k):
		return "It's " + now.Format(day) + "."
	case askBoth.MatchString(k):
		return "It's " + now.Format(clock) + " on " + now.Format(day) + "."
	case askNext.MatchString(k):
		return "Tomorrow is " + now.AddDate(0, 0, 1).Format(day) + "."
	case askYear.MatchString(k):
		return "It's " + now.Format("2006") + "."
	}
	return ""
}
