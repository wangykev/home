package main

import (
	"context"
	"io"
	"log"
	"regexp"
	"strings"
	"time"
)

// Mommy mode changes only how Venus sounds. "Mommy mode on" keeps it until
// "mommy mode off", a restart or the end of "for 10 minutes". "Hey Venus, mommy,
// ..." and "... in mommy voice" are for one answer, or for what it plans.

const (
	mommy      = "mommy"
	mommyVoice = "5233336f5f44460ea0902b0802375451" // https://fish.audio/m/5233336f5f44460ea0902b0802375451
	mommyStyle = "[breathy, desperate voice] "
	mommyBy    = 900 * time.Millisecond // Then Eve answers. Nearly all took under 0.5 seconds.
)

var (
	mommyNames = set("mommy", "mommie", "mummy")
	beforeName = phrases("hey venus", "ok venus", "okay venus", "venus", "hey", "ok", "okay", "um", "uh", "yes", "please")
	inMommy    = phrases("in mommy voice", "in a mommy voice", "in the mommy voice", "in your mommy voice", "in mommys voice", "with mommy voice", "with a mommy voice", "with the mommy voice",
		"with your mommy voice", "with mommys voice", "using mommy voice", "using the mommy voice", "using your mommy voice", "in mommy mode", "with mommy mode")
	mommyOn  = regexp.MustCompile(`^(?:(?:turn|switch) mommy mode on|(?:(?:turn|switch) on|switch to|go into|enable|activate|start|enter|use)? ?(?:the )?mommy mode(?: on)?)$`)
	mommyOff = regexp.MustCompile(`^(?:(?:(?:turn|switch) )?mommy mode off|(?:turn off|switch off|disable|deactivate|stop|end|exit|leave|quit|get out of|no more) (?:the )?mommy mode)$`)
	mommyFor = regexp.MustCompile(`^(.*) for (?:about |the next )?(` + aLength + `)$`)
	mommyIs  = regexp.MustCompile(`^(?:is mommy mode (?:on|off)|are you in mommy mode)$`)
)

// mommyFromEnv is nil without a Fish key. usual takes over when Fish can't.
func mommyFromEnv(usual speechSynthesizer) speechSynthesizer {
	key := keyFromEnv("VENUS_FISH_KEY_FILE")
	if key == "" {
		return nil
	}
	return withBackup(newFish(key, mommyVoice, mommyStyle), usual)
}

func withBackup(first, usual speechSynthesizer) speechSynthesizer {
	if b, ok := usual.(*backedSpeech); ok {
		usual = b.backup // The other would use credits for every answer.
	}
	switch usual := usual.(type) {
	case nil:
		return first
	case *pocketSpeech:
		return &backedSpeech{first: first, backup: usual, by: mommyBy}
	}
	return inTurn{first, usual}
}

// inTurn asks the second voice only when the first one can't start.
type inTurn struct{ first, second speechSynthesizer }

func (v inTurn) prepare() { prepare(v.first) }

func (v inTurn) Synthesize(ctx context.Context, text string) (io.ReadCloser, error) {
	out, _ := begin(ctx, v.first, text)
	b := <-out
	if b.err == nil {
		return b, nil
	}
	b.Close()
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	log.Printf("Voice: %v. The backup voice answered.", b.err)
	return v.second.Synthesize(ctx, text)
}

// forMommy takes her name off the front of a request, or "in mommy voice" from
// anywhere in it.
func forMommy(text string) (rest string, yes bool) {
	w := split(text)
	from := 0
	for n := w.opens(beforeName); n > 0; n = w[from:].opens(beforeName) {
		from += n
	}
	if from < len(w) && mommyNames[w[from].key] {
		w, yes = w[from+1:], true
	}
	for i := range w {
		if n := w[i:].opens(inMommy); n > 0 {
			w, yes = append(append(words{}, w[:i]...), w[i+n:]...), true
			break
		}
	}
	if !yes {
		return text, false
	}
	raw := make([]string, len(w))
	for i, x := range w {
		raw[i] = x.raw
	}
	return strings.Trim(strings.Join(raw, " "), " ,"), true
}

// inMommyMode also ends it when its time is up.
func (p *panel) inMommyMode() bool {
	if !p.mommyMode.Load() {
		return false
	}
	if ends := p.mommyEnds.Load(); ends > 0 && time.Now().UnixMilli() >= ends {
		if p.mommyMode.CompareAndSwap(true, false) {
			p.hub.log("info", "Mommy mode ended")
		}
		return false
	}
	return true
}

// asMommy settles whose voice answers x, and answers what is about that.
func (p *panel) asMommy(x *exchange) (answered bool) {
	say := func(text string) bool {
		x.Answer, x.To = text, "speak"
		return true
	}
	k, long := commandWords(x.Question).keys(), time.Duration(0)
	if m := mommyFor.FindStringSubmatch(k); m != nil {
		k, long = m[1], min(readLength(m[2]), 24*time.Hour)
	}
	on, off := mommyOn.MatchString(k), mommyOff.MatchString(k)
	if on && p.mommy == nil {
		return say("I don't have that voice yet. It needs a Fish Audio key.")
	}
	if on || off {
		ends := int64(0)
		if on && long > 0 {
			ends = time.Now().Add(long).UnixMilli()
		}
		p.mommyEnds.Store(ends)
		p.mommyMode.Store(on)
		p.hub.log("info", "Mommy mode is %s", map[bool]string{true: "on", false: "off"}[on])
	}
	rest, named := forMommy(x.Question)
	if x.Voice == "" && p.mommy != nil && (p.inMommyMode() || named && !on && !off) {
		x.Voice = mommy
	}
	switch {
	case on && long > 0:
		return say("Mommy's here for " + length(long) + ".")
	case on:
		return say("Mommy's here.")
	case off:
		return say("Mommy mode is off.")
	case mommyIs.MatchString(k) && p.inMommyMode():
		if ends := p.mommyEnds.Load(); ends > 0 {
			return say("Yes, for another " + length(time.Until(time.UnixMilli(ends)).Round(time.Second)) + ".")
		}
		return say("Yes, mommy mode is on.")
	case mommyIs.MatchString(k):
		return say("No, mommy mode is off.")
	case named && rest == "":
		return say("Yes?")
	case named:
		x.Question = rest
	}
	return false
}

// voiceNamed is the voice for an answer, or nil.
func (p *panel) voiceNamed(name string) speechSynthesizer {
	if name == mommy && p.mommy != nil {
		return p.mommy
	}
	return p.mouth
}

// voiceNow is the one to get ready before there are words.
func (p *panel) voiceNow() speechSynthesizer {
	if p.inMommyMode() {
		return p.voiceNamed(mommy)
	}
	return p.mouth
}

// turnVoice speaks each answer through the Pi's speaker in the voice it was
// asked for.
type turnVoice struct {
	p     *panel
	usual speechSynthesizer
}

func (v *turnVoice) prepare() {
	if v.p.inMommyMode() {
		prepare(v.p.mommy)
		return
	}
	prepare(v.usual)
}

func (v *turnVoice) Synthesize(ctx context.Context, text string) (io.ReadCloser, error) {
	if v.p.aloud.Load() && v.p.mommy != nil {
		return v.p.mommy.Synthesize(ctx, text)
	}
	return v.usual.Synthesize(ctx, text)
}

/* ---------- Words for somebody who comes in ---------- */

var (
	notPeople = set("it", "this", "that", "the", "a", "an", "everyone", "everybody", "package", "parcel", "order", "food", "pizza", "delivery", "mail", "dinner", "lunch", "breakfast",
		"power", "wifi", "internet", "music", "song", "sound", "show", "game", "bus", "train", "uber", "lyft", "taxi", "ride", "spring", "summer", "fall", "winter", "sun", "rain", "snow", "monday", "tuesday",
		"wednesday", "thursday", "friday", "saturday", "sunday", "timer", "tv", "television", "light", "lights", "door", "what", "who", "there", "time")
	pronouns = set("he", "she", "they", "him", "her", "them")
	sayTo    = regexp.MustCompile(`^(?:(?:welcome|greet|thank|congratulate|compliment|praise|tease|scold)(?: |$)|(?:tell|ask|wish|give) them |call (?:them|me|us) (?:a|an|my|the|your|our) )`)
)

// person is how to write a name that was heard, or "" when it isn't somebody.
func person(name string) string {
	w := strings.Fields(name)
	for i, x := range w {
		switch {
		case notPeople[x]:
			return ""
		case pronouns[x]:
			return "them"
		case x != "my":
			w[i] = upperFirst(x)
		}
	}
	if w[0] == "my" && len(w) > 1 {
		return "my " + strings.ToLower(strings.Join(w[1:], " "))
	}
	return strings.Join(w, " ")
}

func aboutYou(who string) string { return toYou(split(who)) }

// greets spots words for a person, such as "welcome him and call him a good
// boy". who is who comes in, if anybody in particular does.
func greets(do, who string) bool {
	k := " " + split(do).keys() + " "
	if who != "" {
		k = strings.ReplaceAll(k, " "+split(who).keys()+" ", " them ")
	}
	for _, x := range []string{" him ", " her "} {
		k = strings.ReplaceAll(k, x, " them ")
	}
	k = strings.TrimPrefix(k, " ")
	return sayTo.MatchString(k) || who != "" && strings.HasPrefix(k, "say ")
}

// putName puts who in place of the first "him" or "her".
func putName(w words, who string) words {
	if who == "them" || strings.Contains(" "+w.keys()+" ", " "+split(who).keys()+" ") {
		return w
	}
	for i, x := range w {
		if pronouns[x.key] {
			w[i].raw = who + strings.TrimLeft(x.raw, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ")
			break
		}
	}
	return w
}

const greetStyle = "\n\n(This was asked earlier, for now. %s Reply with only the words to say aloud to them right now, in one or two short sentences. Speak to them directly as “you”. Include everything that was asked for.)"

// greet makes up what to say, and says something simple without Gemini.
func (p *panel) greet(ctx context.Context, x *exchange) error {
	x.To = "speak"
	came, name := "", ""
	switch {
	case strings.HasPrefix(x.who, "my "):
		came = "The person who asked said that this would be " + x.who + ", who has just come in."
	case x.who != "" && x.who != "them":
		came, name = x.who+" has just come in.", ", "+x.who
	case x.who != "":
		came = "They have just come in."
	}
	x.Answer = "Welcome home" + name + "."
	if x.who == "" {
		x.Answer = "You asked me to " + toYou(split(lowerFirst(x.Question))) + "."
	}
	if p.respond == nil {
		return nil
	}
	said, err := p.consult(ctx, x, x.Question, strings.Replace(greetStyle, "%s", came, 1))
	if err != nil {
		p.hub.log("bad", "Gemini didn't write a greeting: %v", err)
		return ctx.Err()
	}
	if said = strings.Trim(said, "\"“” \n"); said != "" && !orders(said) {
		x.Answer = said
	}
	return nil
}
