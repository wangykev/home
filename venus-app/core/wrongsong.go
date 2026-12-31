package main

import (
	"context"
	"fmt"
	"regexp"
	"slices"
	"strings"
)

// "That's the wrong song" needs what they asked for, what was looked for, what
// played instead, and everything already turned down. To teach Venus a new way
// to say it, add it below and an example to TestWrongSong.

type songPick struct {
	asked   string   // In their words.
	sought  string   // What Venus looked for, which the player may have missed.
	got     string   // What played.
	turned  []string // Turned down so far.
	options []string // Offered, and not answered yet.
}

const (
	aVersion   = `(?:song|track|version|artist|singer|band|album|playlist|music)`
	maxOptions = 3
	wrongStyle = "\n\n(The wrong song is playing, and you are correcting it. They asked: “%s”. Venus looked for: %s. What played: %s. All of these are wrong, so never offer them again: %s. " +
		"Think about what went wrong: they may have quoted or misquoted lyrics, been misheard by speech recognition, or meant another artist or version. For another version of the same song, put it in the title, such as Hello (Live). Their latest words may hold a clue, which matters most. " +
		"If one song clearly fits, reply only with PLAY: and its title, then “by” and the artist. If several could fit, reply only with OPTIONS: and the best 2 or 3, likeliest first, such as OPTIONS: Stay by Rihanna | Stay With Me by Sam Smith. " +
		"Name only real songs with their real artists. If there is nothing to go on, reply with ASK: and one short question that would help you find it.)"
)

var (
	// These name the song, so they always mean it.
	wrongSong = regexp.MustCompile(`\bwrong ` + aVersion + `\b|\bnot (?:the|that|this|my) (?:right |correct |same )?` + aVersion + `\b|\b(?:isnt|wasnt|aint) (?:the|that|my) (?:right |correct )?` + aVersion + `\b|^(?:play|put on|i want|find) the (?:right|correct) (?:one|` + aVersion + `)$`)
	// These count only straight after music.
	wrongHere = regexp.MustCompile(`^(?:no|nope|nah|wrong|incorrect)(?: no)*$|\bwrong one\b|^(?:no )?(?:still |thats )?wrong (?:again|its|it was|i |the one)|\bnot (?:that|this|the right|the) one\b|^(?:no )?(?:(?:thats|that is|this is|its|it is|that was|it was) )?(?:not (?:it|right|that|this|correct)|wrong)$|^(?:no )?(?:thats|that is|this is|its|that was|it was) not it\b|^(?:no )?(?:that|this|it) (?:isnt|wasnt|aint) (?:it|right|correct|the one)\b` +
		`|\b(?:not|isnt|wasnt) what i (?:asked|wanted|meant|said)\b|\bi didnt (?:ask for|say|mean|want) (?:that|this|it)\b|^(?:no )?i (?:meant|was thinking of|was talking about) |^no (?:i (?:said|wanted|asked for)|the|its|it was|by|from) |^(?:no )?the one (?:by|from|that|with|where) |^(?:no )?(?:none|neither)(?: of (?:those|them|these))?$|^(?:no )?(?:none|neither) of (?:those|them|these)\b`)
	otherwise = regexp.MustCompile(`^(?:no )?i (?:meant|said|wanted|asked for)(?: you)?(?: to)? (.+)$`)
	whichOne  = regexp.MustCompile(`^(?:(?:play|yes|yeah|i want|i meant|its|it was|lets do|go with) )*(?:the |number |option |song )*(first|second|third|last|1|2|3|one|two|three)(?: one| song| option)?$`)
	places    = map[string]int{"first": 0, "1": 0, "one": 0, "second": 1, "2": 1, "two": 1, "third": 2, "3": 2, "three": 2}
	pickExtra = set("the", "a", "one", "by", "song", "version", "play", "yes", "yeah", "yep", "please", "its", "it", "i", "want", "meant", "mean", "was", "is", "that", "thats", "from", "try", "lets", "go", "with", "do", "think")
)

// wrongSays reads a correction, or an answer to the songs just offered.
func (p *panel) wrongSays(text string) (musicAsk, bool) {
	w := commandWords(text)
	k, near := split(text).keys(), p.lastNote() == "Music"
	if len(w) > 0 && len(w) < len(split(text)) && split(text)[0].key != "no" {
		k = w.keys() // Without "Hey Venus", but with a "no" that means something.
	}
	if near && p.pick.options != nil {
		if n := chosen(k, p.pick.options); n >= 0 {
			return musicAsk{do: "pick", level: n}, true
		}
	}
	if isQuestion(w) || p.player.now().Title == "" {
		return musicAsk{}, false
	}
	if wrongSong.MatchString(k) {
		return musicAsk{do: "wrong"}, true
	}
	if !near || !wrongHere.MatchString(k) {
		return musicAsk{}, false
	}
	// "No, I said turn it down" is another request.
	if m := otherwise.FindStringSubmatch(k); m != nil {
		if rest := split(m[1]); rest[0].key != "play" && rest.opens(otherOrders) > 0 {
			return musicAsk{}, false
		}
	}
	return musicAsk{do: "wrong"}, true
}

// chosen finds "the second one" or "the Adele one", or returns -1.
func chosen(k string, options []string) int {
	if m := whichOne.FindStringSubmatch(k); m != nil {
		n, ok := places[m[1]]
		if !ok {
			n = len(options) - 1
		}
		if n < len(options) {
			return n
		}
		return -1
	}
	var said []string
	for _, x := range split(k) {
		if !pickExtra[x.key] {
			said = append(said, x.key)
		}
	}
	found := -1
	for i, o := range options {
		has := strings.Fields(split(o).keys())
		if len(said) == 0 || slices.ContainsFunc(said, func(s string) bool { return !slices.Contains(has, s) }) {
			continue
		}
		if found >= 0 {
			return -1 // It fits two of them.
		}
		found = i
	}
	return found
}

var chatter = regexp.MustCompile(`[.!?] +(?:I|I'll|I’ll|I'm|I’m|I've|I’ve|Enjoy|Here|Here's|Here’s|Let|Hope|This|That|Sure|It|It's|It’s|Is|Does|Would|Do)\b.*$`)

// onlySong drops what Gemini sometimes chats after a song's name.
func onlySong(s string) string {
	s, _, _ = strings.Cut(strings.TrimSpace(s), "\n")
	return strings.Trim(strings.TrimSpace(chatter.ReplaceAllString(s, "")), `."“”*`)
}

func sameSong(a, b string) bool { return split(a).keys() == split(b).keys() }

func (k *songPick) turnDown(names ...string) {
	for _, n := range names {
		if n != "" && !slices.ContainsFunc(k.turned, func(t string) bool { return sameSong(t, n) }) {
			k.turned = append(k.turned, n)
		}
	}
	if n := len(k.turned); n > 12 {
		k.turned = k.turned[n-12:]
	}
}

// correct puts a wrong song right, or offers what else it could be. The music
// goes on meanwhile, since nobody asked for silence.
func (p *panel) correct(ctx context.Context, x *exchange, text string) (string, error) {
	k, now := &p.pick, p.player.now()
	k.turnDown(k.got, now.name())
	k.turnDown(k.options...)
	k.options = nil
	sorry := "Sorry, not " + now.Title + " then. "
	which := sorry + "Which song did you want?"
	if p.respond == nil {
		return which, nil
	}
	or := func(s string) string {
		if s == "" {
			return "unknown"
		}
		return s
	}
	got, err := p.consult(ctx, x, text, fmt.Sprintf(wrongStyle, or(k.asked), or(k.sought), now.name(), strings.Join(k.turned, "; ")))
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	if err != nil {
		p.hub.log("bad", "Working out the right song failed: %v", err)
		return which, nil
	}
	if _, ask, ok := strings.Cut(got, "ASK:"); ok && strings.TrimSpace(ask) != "" {
		return sorry + strings.TrimSpace(ask), nil
	}
	_, list, ok := strings.Cut(got, "OPTIONS:")
	if !ok {
		_, list, ok = strings.Cut(got, "PLAY:")
	}
	var options []string
	still := false // It can only think of the same song.
	for _, o := range strings.FieldsFunc(list, func(r rune) bool { return r == '|' || r == '\n' }) {
		if o = onlySong(o); o != "" && ok && sameSong(o, now.name()) {
			still = true
		}
		again := func(t string) bool { return sameSong(t, o) }
		if ok && o != "" && len(o) <= 150 && len(options) < maxOptions && !slices.ContainsFunc(k.turned, again) && !slices.ContainsFunc(options, again) {
			options = append(options, o)
		}
	}
	switch len(options) {
	case 0:
		if still {
			return "Sorry, " + now.name() + " is still my best guess. What else do you remember about it?", nil
		}
		return which, nil
	case 1:
		said, err := p.playPick(ctx, options[0])
		if err != nil {
			return "", err
		}
		return "Sorry about that. " + said, nil
	}
	k.options = options
	last := len(options) - 1
	return sorry + "Did you mean " + strings.Join(options[:last], ", ") + " or " + options[last] + "?", nil
}

// playPick plays another guess at the same request, which can be wrong too.
func (p *panel) playPick(ctx context.Context, name string) (string, error) {
	if err := p.player.play(ctx, wishFor(split(name))); err != nil {
		return "", homeError{err}
	}
	now := p.player.now().name()
	p.pick.sought, p.pick.got, p.pick.options = name, now, nil
	p.lastMedia = "Music"
	p.hub.log("good", "Changed to another song")
	if slices.ContainsFunc(p.pick.turned, func(t string) bool { return sameSong(t, now) }) {
		return "I looked for " + name + ", but only found " + now + " again. Who is it by?", nil
	}
	return "Playing " + now + ".", nil
}
