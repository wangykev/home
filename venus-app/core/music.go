package main

import (
	"context"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"
)

// Music plays on until someone asks for it to stop. Fixed words decide that, so
// an ordinary question can't. Gemini only works out which song somebody means,
// and hints such as "it's too loud in here". To teach Venus a new phrase, add
// it below and an example to TestMusicAsked.

// playing is what the player is doing now.
type playing struct {
	On      bool   `json:"on"`    // False is paused, or nothing yet.
	Title   string `json:"title"` // Empty when nothing has been chosen.
	Artist  string `json:"artist"`
	At      int    `json:"at"` // Seconds in.
	Long    int    `json:"long"`
	Volume  int    `json:"volume"`  // 0 to 100.
	Pretend bool   `json:"pretend"` // The page makes the sound.
	Note    string `json:"note"`    // Where it comes from, or what is wrong.
}

// wish is what somebody wants to hear. Text is how they put it.
type wish struct{ Title, Artist, Text string }

// player is whatever plays the music.
type player interface {
	now() playing // The latest known, without waiting.
	play(ctx context.Context, w wish) error
	press(ctx context.Context, button string) error // pause, resume, next, back or again
	setVolume(ctx context.Context, percent int) error
}

func (n playing) name() string {
	switch {
	case n.Artist != "" && n.Title != "":
		return n.Title + " by " + n.Artist
	case n.Title != "":
		return n.Title
	}
	return n.Artist
}

type musicAsk struct {
	do    string // play, a button, volume, louder, quieter, mute, unmute, what, loudness, later or video
	level int    // For volume, or by how much for louder and quieter.
	want  wish
	loose bool // Gemini has to work out which song.
}

const (
	aSong   = `(?:(?:the|this|that|my) )?(?:music|songs?|tracks?|tunes?|playlist|album|playback|spotify|radio)`
	oneSong = `(?:(?:the|this|that) )?(?:song|track)`
	aSound  = `(?:(?:the|this|that|my) )?(?:music volume|volume|music|song|sound)`
)

type musicRule struct {
	do   string
	says *regexp.Regexp
}

func rule(do string, says ...string) musicRule {
	return musicRule{do, regexp.MustCompile(`^(?:` + strings.Join(says, "|") + `)$`)}
}

var (
	// These name the music, so they always mean it.
	musicRules = []musicRule{
		rule("pause", `(?:stop|pause|turn off|shut off|switch off|cut|kill|end|quit) (?:playing )?`+aSong, `(?:turn|shut|switch) `+aSong+` off`,
			`(?:stop|pause|quit) playing`, `(?:no more|enough) music`, `(?:stop|pause) `+aSong+` playing`),
		rule("again", `(?:restart|replay|repeat) `+oneSong, `(?:start|play|begin) `+oneSong+` (?:over|again|from the (?:beginning|start|top))(?: again)?`),
		rule("resume", `(?:resume|continue|unpause|start|restart) `+aSong, `(?:resume|continue|keep) playing(?: `+aSong+`)?`,
			`(?:turn|switch|put) `+aSong+` (?:back )?on(?: again)?`, `(?:turn|switch) (?:back )?on `+aSong+`(?: again)?`, `(?:start|play) (?:the |my )?music again`),
		rule("next", `(?:next|skip|skip to the next) `+oneSong, `skip `+aSong, `(?:play|go to|put on) (?:the |a |an )?(?:next|different|another) (?:song|track)`, `next (?:song|track)`, `change the (?:song|music|track)`),
		rule("back", `(?:previous|last) (?:song|track)`, `(?:play|go to|go back to|back to) (?:the )?(?:previous|last) (?:song|track)`, `go back (?:a|one) (?:song|track)`),
		rule("mute", `mute `+aSound), rule("unmute", `unmute `+aSound),
		rule("louder", `(?:turn|crank|bring) up `+aSound, `(?:turn|crank|bring|put) `+aSound+` up`, `volume up`, `(?:raise|increase) `+aSound, `(?:make |play )?`+aSound+` louder`, `louder music`, aSound+` is too (?:quiet|low|soft)`),
		rule("quieter", `(?:turn|bring) down `+aSound, `(?:turn|bring|put) `+aSound+` down`, `volume down`, `(?:lower|decrease|reduce) `+aSound, `(?:make |play )?`+aSound+` (?:quieter|softer|lower)`, aSound+` is too (?:loud|high)`),
		rule("what", `(?:what|which) (?:song|track|music|tune|artist|band|album) (?:is|was) (?:this|that|it|playing|on)(?: playing| called| by)?`,
			`what(?:s| is|s the| is the)(?: name of)? (?:this|that|the) (?:song|track|tune|music)(?: called| playing| name)?`, `what(?:s| is) the (?:song|track|music)(?: called| playing)?`, `what(?:s| is) the name of (?:this|that|the) song`,
			`what(?:s| is) (?:currently |now )?playing`, `who(?:s| is)? (?:sings|singing|sang) (?:this|that|the) (?:song|track)`, `who(?:s| is) (?:this|that|the) (?:song|track) by`,
			`what (?:are we|am i) listening to`, `what are you playing`, `(?:is|are) (?:the |there |any )?(?:music|songs|anything|something) (?:playing|on)`),
		rule("loudness", `what(?:s| is) `+aSound+` (?:at|set to)`, `what(?:s| is) the (?:music )?volume(?: at| set to)?`, `how loud is `+aSound, `what volume is `+aSound+`(?: at| on)?`),
	}
	// These could be about anything, so they count only while there is music.
	bareRules = []musicRule{
		rule("pause", `(?:stop|pause)(?: it| that| this)?`, `(?:okay |ok )?stop(?: stop)*`, `(?:thats )?enough`, `(?:turn|shut|switch) (?:it|that|this) off`, `(?:turn|shut|switch) off (?:it|that|this)`, `(?:be )?quiet`, `silence`),
		rule("again", `(?:play|start) (?:it|that|this|that one|this one) (?:over|again|from the (?:beginning|start|top))(?: again)?`, `start over`, `restart(?: it)?`, `from the (?:beginning|start|top)`),
		rule("resume", `(?:resume|unpause|continue)(?: it| that)?`, `play(?: it)?`, `keep going`, `go on`, `(?:turn|switch) (?:it|that) back on`),
		rule("next", `(?:next|skip)(?: it| that| this| one| that one| this one)?`, `(?:play )?(?:the )?next one`, `skip (?:ahead|forward)`, `(?:play |put on )?something (?:else|different)`),
		rule("back", `previous(?: one)?`, `go back`, `back`),
		rule("mute", `mute(?: it| that)?`), rule("unmute", `unmute(?: it| that)?`),
		rule("louder", `louder`, `(?:turn|crank) (?:it|that|this) up`, `(?:make|play) it louder`, `its too (?:quiet|low)`),
		rule("quieter", `quieter|softer|lower`, `turn (?:it|that|this) down`, `(?:make|play) it (?:quieter|softer|lower)`, `(?:its|thats) too loud`),
		rule("what", `who (?:sings|sang) (?:this|that|it)`, `who(?:s| is) (?:singing|this by|that by|it by|the singer|the artist)(?: this| that)?`, `what(?:s| is) this called`),
	}
	setLevel  = regexp.MustCompile(`^(?:(?:set|turn|put|change|make|bring|raise|lower|increase|decrease|reduce) )?(it|that|` + aSound + `)(?: (up|down))?(?: (to|at|by))? (\d{1,3}|max|maximum|full|half)(?: percent)?$`)
	setLevel2 = regexp.MustCompile(`^(?:turn|bring) (up|down) ` + aSound + ` (to|by) (\d{1,3})(?: percent)?$`)
	fullSound = regexp.MustCompile(`^(?:max|maximum|full|half) volume$`)
	levelName = map[string]int{"max": 100, "maximum": 100, "full": 100, "half": 50}

	// Words that change nothing: "turn it up a little bit now".
	fillers = regexp.MustCompile(` (?:a little bit|a little|a bit|a tad|a lot|slightly|much|way more|right now|now|for now|for a (?:second|minute|moment|bit|while)|currently|at the moment|immediately|then)\b`)
	later   = regexp.MustCompile(` (?:in (?:a|an|one|two|three|five|ten|fifteen|twenty|thirty|half an|\d+) (?:more )?(?:seconds?|minutes?|mins?|hours?)|at (?:noon|midnight|\d{1,4} ?(?:am|pm)?)|tomorrow(?: morning| night| evening| afternoon)?|after this (?:song|one)|when (?:this|the) (?:song|one|timer|music) (?:ends|is over|is done|finishes|stops)|when i (?:get|come|wake|leave|say)\b.*)$`)

	playWords   = phrases("play", "start playing", "listen to", "i want to listen to", "i wanna listen to", "id like to listen to", "i would like to listen to", "i feel like listening to", "play back")
	maybeWords  = phrases("put on", "start", "i want to hear", "i wanna hear", "id like to hear", "i would like to hear", "let me hear", "throw on", "shuffle")
	wantWords   = phrases("i want", "i need", "give me", "how about", "we need", "i could use")
	putOn       = phrases("put on", "throw on", "play")
	musicWords  = set("music", "song", "songs", "playlist", "album", "track", "tracks", "tunes", "jazz", "rock", "pop", "rap", "hiphop", "classical", "lofi", "blues", "reggae", "metal", "techno", "edm", "soul", "funk", "disco", "indie", "kpop", "rnb", "beats", "spotify")
	notMusic    = []string{" game ", " games ", " chess ", " checkers ", " trivia ", " quiz ", " cards ", " poker ", " hangman ", " dead ", " prank ", " paper scissors ", " charades ", " hide and seek ", " 20 questions ", " twenty questions ", " truth or dare ", " would you rather ", " along ", " joke ", " role ", " news ", " catch ", " soccer ", " basketball ", " tennis ", " guitar ", " lottery "}
	onScreen    = []string{" youtube ", " netflix ", " hulu ", " disney plus ", " on the tv ", " on tv ", " on my tv ", " on the television ", " a movie ", " the movie ", " a video ", " the video ", " videos ", " a show ", " an episode ", " the next episode "}
	endings     = phrases("on spotify", "from spotify", "on the speaker", "on the speakers", "on my speaker", "in the living room", "please", "for me", "for us", "thanks")
	anySong     = set("", "music", "some music", "the music", "my music", "something", "anything", "a song", "songs", "some songs", "any song", "any music", "some tunes", "random music", "a random song", "spotify", "some background music", "background music", "more music", "whatever", "something good", "something nice")
	needsWork   = []string{" it ", " that ", " that one ", " song from ", " songs from ", " theme ", " goes ", " something ", " anything ", " like ", " their ", " his ", " her ", " theirs ", " they ", " the one ", " similar ", " mood ", " vibe ", " famous ", " good for ", " biggest ", " most popular ", " song about ", " songs about ", " same "}
	theSong     = set("this song", "the song", "the music", "song title", "the song title", "the song name", "what song this is", "what is playing", "whats playing", "what song is playing", "the name of this song")
	songKinds   = phrases("the song", "the song called", "a song called", "song", "the track", "the album", "album", "some", "a little", "a song by", "songs by", "some songs by", "music by", "some music by", "something by", "anything by", "the artist", "the band")
	otherOrders = phrases("turn", "switch", "set", "dim", "brighten", "make", "put", "stop", "pause", "skip", "play", "start", "resume", "tell", "show", "what", "whats", "how", "lock", "change", "mute", "remind", "cancel", "add")
	sharedVerbs = phrases("turn off", "switch off", "shut off", "stop", "turn down", "turn up", "turn on")
	sounds      = set("the music", "music", "the tv", "tv", "the television")
	shortened   = set("", "mr", "mrs", "ms", "dr", "st", "jr", "sr", "vs", "ft", "feat", "vol", "pt", "no")
	stopHints   = []string{" stop ", " pause ", " off ", " quiet ", " silence ", " enough ", " shut ", " kill ", " cut ", " mute ", " end ", " no more ", " dont want ", " turn it down "}
)

// musicAsked reads a request about music. busy is whether unnamed things, such
// as "it", can be the music.
func musicAsked(text string, now playing, busy bool) (musicAsk, bool) {
	w := commandWords(text)
	k := strings.TrimSpace(fillers.ReplaceAllString(" "+w.keys(), ""))
	if k == "" {
		return musicAsk{}, false
	}
	when := later.MatchString(k)
	if when {
		k = strings.TrimSpace(later.ReplaceAllString(k, ""))
	}
	found := func(a musicAsk) (musicAsk, bool) {
		if when && a.do != "what" {
			a = musicAsk{do: "later"}
		}
		return a, true
	}
	match := func(list []musicRule) string {
		for _, r := range list {
			if r.says.MatchString(k) {
				return r.do
			}
		}
		return ""
	}
	if do := match(musicRules); do != "" {
		return found(musicAsk{do: do})
	}
	loaded := busy && now.Title != ""
	if loaded {
		do := match(bareRules)
		// "Stop" without any sound, and "continue" with it, are about something else.
		if do != "" && (do != "pause" || now.On) && (do != "resume" || !now.On) {
			return found(musicAsk{do: do})
		}
	}
	if m := setLevel.FindStringSubmatch(k); m != nil && (loaded || m[1] != "it" && m[1] != "that") {
		n, named := levelName[m[4]]
		if !named {
			n, _ = strconv.Atoi(m[4])
		}
		if m[2] != "" && m[3] != "to" && m[3] != "at" && !named || m[3] == "by" {
			do := "louder"
			if m[2] == "down" || strings.HasPrefix(k, "lower") || strings.HasPrefix(k, "decrease") || strings.HasPrefix(k, "reduce") {
				do = "quieter"
			}
			return found(musicAsk{do: do, level: n})
		}
		return found(musicAsk{do: "volume", level: min(n, 100)})
	}
	if m := setLevel2.FindStringSubmatch(k); m != nil {
		n, _ := strconv.Atoi(m[3])
		switch {
		case m[2] == "to":
			return found(musicAsk{do: "volume", level: min(n, 100)})
		case m[1] == "up":
			return found(musicAsk{do: "louder", level: n})
		}
		return found(musicAsk{do: "quieter", level: n})
	}
	if fullSound.MatchString(k) {
		return found(musicAsk{do: "volume", level: levelName[strings.Fields(k)[0]]})
	}

	n := w.opens(playWords)
	if n == 0 {
		if n = w.opens(maybeWords); n == 0 || !slices.ContainsFunc(w[n:], func(x word) bool { return musicWords[x.key] }) {
			// "I need some jazz", but not "I need a music stand".
			n = w.opens(wantWords)
			if short := w[n:]; n == 0 || !anySong[short.keys()] && (len(short) > 3 || short[0].key != "some") || !musicWords[w[len(w)-1].key] {
				return musicAsk{}, false
			}
		}
	}
	rest := w[n:]
	rest = rest[rest.opens(audience):]
	if mentions(rest.keys(), notMusic) || n > 0 && rest.closes(phrases("with me", "with us")) > 0 {
		return musicAsk{}, false
	}
	if mentions(rest.keys(), onScreen) {
		return musicAsk{do: "video"}, true
	}
	if when {
		return musicAsk{do: "later"}, true
	}
	for m := rest.closes(endings); m > 0; m = rest.closes(endings) {
		rest = rest[:len(rest)-m]
	}
	if anySong[rest.keys()] {
		return musicAsk{do: "play"}, true
	}
	a := musicAsk{do: "play", want: wishFor(rest)}
	a.loose = mentions(rest.keys(), needsWork)
	return a, true
}

func wishFor(w words) wish {
	title := func(w words) string { return strings.Trim(w.raw(), ` ,;:.?!"“”`) }
	out := wish{Text: title(w)}
	w = w[w.opens(songKinds):]
	if len(w) == 0 {
		return out
	}
	// "Songs by Adele" lost its "by" above, and is only an artist.
	if s := split(out.Text); len(s) > len(w) && s[len(s)-len(w)-1].key == "by" || len(s) > len(w) && strings.HasSuffix(s[:len(s)-len(w)].keys(), "artist") {
		out.Artist = title(w)
		return out
	}
	for i := len(w) - 2; i > 0; i-- {
		if after := w[i+1:].keys(); w[i].key == "by" && after != "me" && after != "my side" && after != "you" {
			out.Title, out.Artist = title(w[:i]), title(w[i+1:])
			return out
		}
	}
	out.Title = title(w)
	return out
}

/* ---------- Doing it ---------- */

const (
	volumeStep = 15
	pickStyle  = "\n\n(They want to hear music. Work out which song, album, artist or kind of music fits, also from the earlier conversation and what is playing. Reply only with PLAY: and its title, then “by” and the artist, such as PLAY: Dancing Queen by ABBA. " +
		"For a mood or a kind of music, pick one well-known song that fits. Name a real song and its real artist, never “Various Artists”. If you can't tell what they mean, reply with ASK: and one short question.)"
	musicStyle = "\n\n(You can play music on the speaker here. %s Only if they ask for music, or hint that they want it changed, reply with MUSIC: and one of these and nothing else: PLAY and a real song and its artist, such as MUSIC: PLAY Dancing Queen by ABBA, or PAUSE, RESUME, NEXT, BACK, AGAIN, LOUDER, QUIETER or VOLUME and a percentage. " +
		"Never use MUSIC: for anything else. A question is only a question, so answer it and leave the music alone. Never say that you changed the music.)"
	wordsOnly = "\n\n(They didn't ask to change the music, so answer in words without MUSIC:.)"
)

// musicBusy says whether "it" can be the music: not while someone is following
// a recipe, or has just been changing the lights.
func (p *panel) musicBusy() bool { return p.chat.guide() == nil && p.lastNote() != "Home Assistant" }

// lastNote says what handled the previous request.
func (p *panel) lastNote() string {
	p.chat.mu.Lock()
	defer p.chat.mu.Unlock()
	if n := len(p.chat.exchanges); n > 0 {
		return p.chat.exchanges[n-1].Note
	}
	return ""
}

func (p *panel) musicSays(text string) (musicAsk, bool) {
	if p.player == nil {
		return musicAsk{}, false
	}
	now := p.player.now()
	busy := p.musicBusy()
	// "Stop" on its own is never about a light.
	switch k := commandWords(text).keys(); k {
	case "stop", "pause":
		busy = true
	case "play it", "play that", "play that one":
		// After talk about an album, "it" is the album.
		if remembers, _, _ := p.chat.memory(); remembers > 0 && p.lastNote() != "Music" {
			return musicAsk{do: "play", want: wishFor(commandWords(text)[1:]), loose: true}, true
		}
	}
	if a, ok := p.wrongSays(text); ok {
		return a, true
	}
	return musicAsked(text, now, busy)
}

// music carries out a request about music, alone or beside one other request.
func (p *panel) music(ctx context.Context, x *exchange) (string, bool, error) {
	one, plays := p.mediaSays(x.Question, "")
	if one != nil && !plays {
		said, err := one(ctx, x)
		return said, true, err
	}
	if first, second, ok := p.musicAnd(x.Question); ok {
		var said []string
		for _, part := range []string{first, second} {
			var one string
			var err error
			promise, planned, failed := "", false, error(nil)
			if !x.planned {
				promise, planned, failed = p.later(ctx, x, part) // "Turn on the lights. Play jazz at 7."
			}
			if planned {
				one, err = promise, failed
			} else if do, _ := p.mediaSays(part, x.Note); do != nil {
				one, err = do(ctx, x)
			} else {
				one, err = p.answerOrAct(ctx, x, part)
			}
			if err != nil {
				if ctx.Err() != nil {
					return "", true, err
				}
				one = explain(err)
			}
			if one != "" && !strings.ContainsAny(one[len(one)-1:], ".?!") {
				one += "."
			}
			said = append(said, one)
		}
		return strings.Join(said, " "), true, nil
	}
	if one == nil {
		return "", false, nil
	}
	said, err := one(ctx, x)
	return said, true, err
}

// mediaSays returns what carries out a request about the TV or the music, or
// nil. plays is whether the request holds a title, which can contain "and".
// before is what the first half of the same request was about.
func (p *panel) mediaSays(text, before string) (do func(context.Context, *exchange) (string, error), plays bool) {
	music := func(a musicAsk) func(context.Context, *exchange) (string, error) {
		return func(ctx context.Context, x *exchange) (string, error) { return p.doMusic(ctx, x, text, a) }
	}
	if before == "Music" && p.player != nil { // "Play Hello and turn it up."
		if a, ok := musicAsked(text, p.player.now(), true); ok {
			return music(a), a.do == "play"
		}
	}
	if a, ok := p.songOnTV(text, before); ok {
		return func(ctx context.Context, x *exchange) (string, error) { return p.doTV(ctx, x, text, a) }, false
	}
	if a, ok := p.tvSays(text); ok {
		return func(ctx context.Context, x *exchange) (string, error) { return p.doTV(ctx, x, text, a) }, a.do == "youtube" || a.do == "open"
	}
	if a, ok := p.musicSays(text); ok && (a.do != "video" || p.tv == nil) {
		return music(a), a.do == "play"
	}
	return nil, false
}

// musicAnd splits "turn off the lights and play some jazz". "Rock and roll"
// stays whole, because no request starts with "roll".
func (p *panel) musicAnd(text string) (first, second string, ok bool) {
	if p.player == nil && p.tv == nil {
		return "", "", false
	}
	w := split(text)
	for i := 1; i < len(w); i++ {
		from, before := i, w[i-1]
		// "Play Hello by Adele. What time is it?", but not "Mr. Brightside".
		sentence := strings.ContainsAny(before.raw[len(before.raw)-1:], ".?!") && !shortened[before.key] && (len(before.key) > 1 || unicode.IsDigit(rune(before.raw[0])))
		if !sentence {
			if w[i].key != "and" && w[i].key != "then" {
				continue
			}
			from++
		}
		left, right := commandWords(w[:i].raw()), commandWords(w[from:].raw())
		if len(left) == 0 || len(right) == 0 {
			continue
		}
		// "Turn off the music and the lights" says the verb once.
		if n := left.opens(sharedVerbs); n > 0 && right.opens(otherOrders) == 0 {
			lights := func(w words) bool { return slices.ContainsFunc(w, func(x word) bool { return lampWords[x.key] }) }
			if sounds[right.keys()] || lights(right) && right.only(lightWords, numbersOnly()) {
				right = append(append(words{}, left[:n]...), right...)
			}
		}
		if m := tvInside.FindStringSubmatch(left.keys() + " and " + right.keys()); m != nil && !sentence && p.tv != nil && m[2] == right.keys() {
			if _, ok := appNamed(m[1]); ok {
				continue // "Open YouTube and play cat videos" is one request.
			}
		}
		order := func(w words) bool {
			if w.opens(otherOrders) > 0 {
				return true
			}
			_, ok := tvAsked(w.raw())
			return ok && p.tv != nil
		}
		// "Dim the lights and put on something relaxing": Gemini would answer only one half.
		lamps := func(w words) bool {
			return w.opens(otherOrders) > 0 && slices.ContainsFunc(w, func(x word) bool { return lampWords[x.key] })
		}
		tune := func(w words) bool {
			return !slices.ContainsFunc(w, func(x word) bool { return lampWords[x.key] }) &&
				(w.opens(putOn) > 0 || slices.ContainsFunc(w, func(x word) bool { return musicWords[x.key] }))
		}
		if p.player != nil && (lamps(left) && tune(right) || tune(left) && lamps(right)) {
			return left.raw(), right.raw(), true
		}
		if !sentence && (!order(left) || !order(right)) {
			continue
		}
		one, _ := p.mediaSays(left.raw(), "")
		two, _ := p.mediaSays(right.raw(), "")
		if one != nil || two != nil {
			return left.raw(), right.raw(), true // raw drops what ends a sentence.
		}
	}
	return "", "", false
}

func (p *panel) doMusic(ctx context.Context, x *exchange, text string, a musicAsk) (string, error) {
	x.Note = "Music"
	now := p.player.now()
	did := func(what string) { p.lastMedia = "Music"; p.hub.log("good", "%s", what) }
	level := func(n int) (string, error) {
		n = max(min(n, 100), 0)
		if err := p.player.setVolume(ctx, n); err != nil {
			return "", homeError{err}
		}
		did("Changed the volume")
		return fmt.Sprintf("Volume %d%%.", n), nil
	}
	press := func(button, log string) error {
		if err := p.player.press(ctx, button); err != nil {
			return homeError{err}
		}
		did(log)
		return nil
	}
	if now.Title == "" && slices.Contains([]string{"pause", "next", "back", "again", "what"}, a.do) {
		return "Nothing is playing.", nil
	}
	step := a.level
	if step == 0 {
		step = volumeStep
	}
	switch a.do {
	case "wrong":
		return p.correct(ctx, x, text)
	case "pick":
		return p.playPick(ctx, p.pick.options[a.level])
	case "later":
		return "I can only change the music right away for now.", nil
	case "video":
		return "The TV isn't connected yet, so I can only play music.", nil
	case "what":
		if !now.On {
			return "It's paused. This is " + now.name() + ".", nil
		}
		return "This is " + now.name() + ".", nil
	case "loudness":
		return fmt.Sprintf("The volume is %d%%.", now.Volume), nil
	case "volume":
		return level(a.level)
	case "louder", "quieter":
		if a.do == "quieter" {
			step = -step
		} else if now.Volume >= 100 {
			return "It's already at full volume.", nil
		}
		return level(now.Volume + step)
	case "mute":
		p.unmuted = max(now.Volume, volumeStep)
		_, err := level(0)
		return "Muted.", err
	case "unmute":
		if now.Volume > 0 {
			return fmt.Sprintf("The volume is %d%%.", now.Volume), nil
		}
		return level(max(p.unmuted, volumeStep))
	case "pause":
		if !now.On {
			return "It's already paused.", nil
		}
		return "Paused.", press("pause", "Paused the music")
	case "again":
		return "From the top.", press("again", "Restarted a song")
	case "next", "back":
		if err := press(a.do, "Changed the song"); err != nil {
			return "", err
		}
		return "This is " + p.player.now().name() + ".", nil
	case "resume":
		if now.Title != "" {
			if now.On {
				return "It's already playing " + now.name() + ".", nil
			}
			return "Playing " + now.name() + ".", press("resume", "Resumed the music")
		}
		a = musicAsk{do: "play"}
	}

	want := a.want
	if want == (wish{}) && now.Title != "" {
		if now.On {
			return "It's already playing " + now.name() + ".", nil
		}
		return "Playing " + now.name() + ".", press("resume", "Resumed the music")
	}
	if a.loose && p.respond != nil {
		picked, err := p.consult(ctx, x, text, pickStyle+p.nowPlaying())
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		if _, ask, ok := strings.Cut(picked, "ASK:"); ok && err == nil {
			return strings.TrimSpace(ask), nil
		}
		if _, song, ok := strings.Cut(picked, "PLAY:"); ok && err == nil && len(song) <= 200 {
			want = wishFor(split(onlySong(song)))
		}
	}
	if err := p.player.play(ctx, want); err != nil {
		return "", homeError{err}
	}
	did("Started some music")
	p.pick = songPick{asked: strings.TrimSpace(text), sought: want.Text, got: p.player.now().name()}
	return "Playing " + p.player.now().name() + ".", nil
}

// musicOrder does what Gemini asked for. It can't stop the music unless the
// person used a word for that.
func (p *panel) musicOrder(ctx context.Context, x *exchange, order string) (string, error) {
	if p.player == nil {
		return "I can't play music yet.", nil
	}
	verb, rest, _ := strings.Cut(strings.TrimSpace(order), " ")
	a := musicAsk{do: strings.ToLower(strings.Trim(verb, ".,:"))}
	asks := isQuestion(commandWords(x.Question))
	fine := true
	switch a.do {
	case "play":
		if a.want = wishFor(split(onlySong(rest))); a.want.Text == "" {
			a.want = wish{}
		}
	case "volume":
		n, err := strconv.Atoi(strings.Trim(rest, " %."))
		a.level, fine = min(max(n, 0), 100), err == nil && !asks
	case "pause":
		fine = !asks && mentions(x.Question, stopHints)
	case "resume", "next", "back", "again":
		fine = !asks
	case "louder", "quieter":
	default:
		fine = false
	}
	if fine {
		return p.doMusic(ctx, x, x.Question, a)
	}
	said, err := p.consult(ctx, x, x.Question, wordsOnly)
	if err == nil && orders(said) {
		said = "I'm not sure what you'd like."
	}
	return said, err
}

// nowPlaying tells Gemini what "this song" is.
func (p *panel) nowPlaying() string {
	switch now := p.player.now(); {
	case now.Title == "":
		return " (Nothing is playing now.)"
	case now.On:
		return " (Playing now, at " + strconv.Itoa(now.Volume) + "% volume: " + now.name() + ".)"
	default:
		return " (Paused now: " + now.name() + ".)"
	}
}

func (p *panel) musicStyle() string {
	if p.player == nil {
		return ""
	}
	return fmt.Sprintf(musicStyle, strings.Trim(p.nowPlaying(), " ()"))
}

/* ---------- Page ---------- */

func (p *panel) changeMusic(w http.ResponseWriter, r *http.Request, _ *session) {
	var body struct {
		Do     string `json:"do"` // play, pause, resume, next, back, volume, duck or unduck
		Text   string `json:"text"`
		Volume int    `json:"volume"`
	}
	if !receive(w, r, &body) {
		return
	}
	if p.player == nil {
		fail(w, http.StatusConflict, "Music isn't set up here.")
		return
	}
	if body.Do == "duck" || body.Do == "unduck" {
		if d, ok := p.player.(interface{ duck(bool) }); ok {
			d.duck(body.Do == "duck")
		}
		send(w, http.StatusOK, p.player.now())
		return
	}
	ctx, cancel := boardContext(w, r)
	defer cancel()
	var err error
	did := "Changed the music"
	switch text := printable(strings.TrimSpace(body.Text)); {
	case body.Do == "play" && text != "" && len(text) <= 200:
		err, did = p.player.play(ctx, wishFor(split(text))), "Started some music"
	case body.Do == "volume" && body.Volume >= 0 && body.Volume <= 100:
		err, did = p.player.setVolume(ctx, body.Volume), "Changed the volume"
	case slices.Contains([]string{"pause", "resume", "next", "back"}, body.Do):
		err = p.player.press(ctx, body.Do)
	default:
		fail(w, http.StatusBadRequest, "That request wasn't understood.")
		return
	}
	if err != nil {
		p.hub.log("bad", "The music didn't change")
		fail(w, http.StatusBadGateway, explain(homeError{err}))
		return
	}
	p.hub.log("good", "%s", did)
	send(w, http.StatusOK, p.player.now())
}
