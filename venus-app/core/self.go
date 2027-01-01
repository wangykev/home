package main

import (
	"regexp"
	"strings"
	"time"
)

// Answers about Venus itself come from Core. Gemini knows nothing about them
// and has made them up.

const cantStyle = "CANT:" // Starts an honest "I can't" or "I don't know", which no web search can improve.

var (
	hearing = regexp.MustCompile(`\b(listening|recording|recorded|eavesdropping|spying|hearing) (to |on )?(me|us|this|everything|all|now|right)\b|\b(you|venus) (always |still |constantly |secretly )?(listening|recording|eavesdropping|spying)\b|\b(do|can|did) you (always |still )?(record|listen|hear|spy)( to| on)?( me| us| everything)?( all the time| always| right now| now)?$`)
	stars   = regexp.MustCompile(`\*{1,3}(\S[^*\n]*[^\s*])\*{1,3}`)
)

// asksHearing spots "are you listening to me all the time?".
func asksHearing(text string) bool {
	return hearing.MatchString(split(text).keys())
}

// aboutHearing says what is true wherever Core runs.
func (p *panel) aboutHearing() string {
	switch {
	case p.room == nil && p.hears != nil:
		return "I wait for hey Venus on this device. After that, the sound of your request goes to " + p.hears.name + " to be turned into words, until you have finished. My web page shows when I'm listening."
	case p.room == nil:
		return "I can't check the microphone's settings from here. My web page shows when I'm listening."
	case p.hears != nil && !p.hears.local:
		return "While the microphone is on in my web page, yes, to everything. From when somebody starts talking until I have answered, the sound goes to " + p.hears.name + " to be turned into words. Press Stop listening to turn it off."
	case p.earsLocal:
		return "While the microphone is on in my web page, yes, to everything. Sound is turned into words on this computer, and those words can go to Google to be answered. Press Stop listening to turn it off."
	}
	return "While the microphone is on in my web page, yes, to everything, and the recordings go to Google to be turned into words. Press Stop listening to turn it off."
}

// homeWords are about this home and the people in it.
var homeWords = []string{" through the door ", " at the door ", " door locked ", " doors locked ", " door unlocked ", " lock the door ", " lock the front door ", " my living room ", " the living room ", " my bedroom ", " my kitchen ", " my house ", " my home ", " my apartment ",
	" in the house ", " in the apartment ", " in here ", " anyone home ", " anybody home ", " who is home ", " whos home ", " my calendar ", " my schedule ", " my package ", " my packages ", " my order ", " my email ", " my emails ", " my mail ", " my messages "}

const cantSee = "I can't see that from here, so I don't know."

// onlyHere spots a question about the home that no web page can answer.
func onlyHere(text string) bool {
	return isQuestion(commandWords(text)) && !split(text).advice() && mentions(text, homeWords)
}

// advice spots "what's the best paint for my living room", which the web can answer.
func (w words) advice() bool {
	return mentions(w.keys(), []string{" best ", " good ", " should ", " how do ", " how can ", " how much does ", " how much is ", " recommend ", " cost ", " buy ", " near "})
}

// honest takes an answer that starts with the marker.
func honest(reply string) (string, bool) {
	_, said, found := strings.Cut(reply, cantStyle)
	said = strings.TrimSpace(said)
	return said, found && said != ""
}

// unstarred drops *emphasis*, which would be read aloud.
func unstarred(reply string) string {
	if strings.Contains(reply, "CALC:") {
		return reply
	}
	return stars.ReplaceAllString(reply, "$1")
}

type wantedTimer struct {
	name string
	long time.Duration
}

// timersAsked reads two or more timers in one sentence, such as "set a 10 minute
// timer for pasta and a 3 minute timer for eggs".
func timersAsked(text string) (out []wantedTimer) {
	if strings.Count(" "+split(text).keys()+" ", " timer ") < 2 {
		return nil
	}
	for i, part := range strings.Split(commandWords(text).raw(), " and ") {
		if i > 0 && commandWords(part).opens(timerVerbs) == 0 {
			part = "set " + part
		}
		name, long, ok := timerAsked(part)
		if !ok {
			return nil
		}
		out = append(out, wantedTimer{name, long})
	}
	if len(out) < 2 {
		return nil
	}
	return out
}
