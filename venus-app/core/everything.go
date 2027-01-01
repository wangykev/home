package main

import (
	"context"
	"regexp"
	"slices"
	"strings"
	"time"
)

/* ---------- Everything ---------- */

const inHere = `(?: (?:in here|in the (?:room|living room|house|apartment|place)|here))?`

var (
	everythingRE = regexp.MustCompile(`^(?:(?:good ?night|night|bye|goodbye|so|well|im (?:leaving|off|going to (?:bed|sleep)|going out|heading (?:out|to bed))|were (?:leaving|going out|going to bed|heading out)|time for bed|bedtime) )*(?:and |so |please |can you |could you )*` +
		`(?:(?:turn|shut|switch|power) (?:everything|all of it|all of this|it all|all)(?: else)?` + inHere + ` (?:back )?(off|on)|(?:turn|shut|switch|power) (?:back )?(off|on) (?:everything|all of it|all of this|it all)(?: else)?|(?:shut|power) (?:everything|it all) (down)|(?:shut|power) (down) everything|everything (off))` + inHere +
		`(?: (?:except|but|apart from|besides|other than|except for|but not|but leave|but keep) (?:for )?(.+?)(?: on)?)?$`)
	keepWords = set("the", "my", "our", "and", "or", "number", "living", "room", "all")
)

// everythingAsked reads "turn everything off", with what has to stay as it is:
// lights, TV, music, or the number of a light.
func everythingAsked(text string) (on bool, keep map[string]bool, ok bool) {
	m := everythingRE.FindStringSubmatch(commandWords(text).keys())
	if m == nil {
		return false, nil, false
	}
	keep = map[string]bool{}
	w := split(m[6])
	for i, x := range w {
		switch {
		case x.key == "lights" || x.key == "lamps" || (x.key == "light" || x.key == "lamp") && (i+1 == len(w) || numberWords[w[i+1].key] == 0 && w[i+1].key != "number"):
			keep["lights"] = true
		case x.key == "light" || x.key == "lamp" || keepWords[x.key]:
		case x.key == "tv" || x.key == "television":
			keep["TV"] = true
		case x.key == "music" || x.key == "song":
			keep["music"] = true
		case numberWords[x.key] > 0:
			keep[string(rune('0'+numberWords[x.key]))] = true
		default:
			return false, nil, false
		}
	}
	return m[1] == "on" || m[2] == "on", keep, true
}

// switchEverything is for the lights, the TV and the music. Nothing starts to
// play when everything goes on.
func (p *panel) switchEverything(ctx context.Context, x *exchange, on bool, keep map[string]bool) error {
	state := map[bool]string{true: "on", false: "off"}[on]
	var done, already []string
	var failed error
	try := func(name string, was bool, do func() error) {
		if was == on {
			already = append(already, name)
		} else if err := do(); err != nil {
			failed = err
		} else {
			done = append(done, name)
		}
	}
	if p.home != nil && !keep["lights"] {
		list, err := p.home.lights(ctx)
		if failed = err; err == nil {
			changed := 0
			for _, l := range list {
				if !l.Ready || l.On == on || keep[l.Name[len(l.Name)-1:]] {
					continue
				}
				if err := p.home.setLight(ctx, l.ID, change{On: on}); err != nil {
					failed = err
				} else {
					changed++
				}
			}
			if changed > 0 {
				done = append(done, "the lights")
			}
		}
	}
	if p.tv != nil && !keep["TV"] {
		try("the TV", p.tv.now().On, func() error { return p.tv.power(ctx, on) })
	}
	if p.player != nil && !on && !keep["music"] {
		try("the music", p.player.now().On, func() error { return p.player.press(ctx, "pause") })
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	x.To, x.Note = "speak", "Home Assistant"
	switch {
	case failed != nil && len(done) == 0:
		return homeError{failed}
	case failed != nil:
		x.Answer = "Turned " + state + " " + listed(done) + ", but not everything. " + explain(homeError{failed})
	case len(done) == 0:
		x.Answer = "Everything is already " + state + "."
	default:
		x.Answer = "Turned " + state + " " + listed(done) + "."
	}
	p.hub.log("good", "Turned everything %s", state)
	return nil
}

/* ---------- For a while ---------- */

// "Turn the volume down for 5 minutes" changes it now, and puts it back later.

const mostWhile = 12 * time.Hour

var whileRE = regexp.MustCompile(`(?i)^(.+?),? for (?:(?:about|just|only|the next|another) )*([^,.\s][^,.]*?)[.!?]*$`)

// roomState is what can be put back.
type roomState struct {
	Lights   []light `json:"lights,omitempty"`
	Playing  bool    `json:"playing"`
	Volume   int     `json:"volume"`
	TV       bool    `json:"tv"`
	TVVolume int     `json:"tv_volume"`
	Muted    bool    `json:"muted"`
}

type putBack struct {
	Was roomState `json:"was"`
	Now roomState `json:"now"` // Whatever has changed again since then is left alone.
}

// forAWhile splits off how long a change should last.
func forAWhile(text string) (what string, long time.Duration, ok bool) {
	m := whileRE.FindStringSubmatch(strings.TrimSpace(text))
	if m == nil {
		return "", 0, false
	}
	until := strings.TrimSuffix(m[2], " please")
	if first := split(until); first[0].key == "hour" || first[0].key == "minute" {
		until = "one " + until // "For the next hour."
	}
	long, rest, ok := duration(until)
	what = m[1]
	w := commandWords(what)
	if !ok || len(rest) > 0 || long <= 0 || long > mostWhile || len(w) < 2 && kinds(what) == 0 || isQuestion(w) || mentions(what, []string{" timer ", " timers ", " remind ", " reminder ", " alarm ", " board ", " wake ", " recipe "}) {
		return "", 0, false
	}
	_, _, every := everythingAsked(what)
	if switches(what) != nil || every {
		return what, long, true
	}
	if _, _, both := bothAsked(text); both || maybeSeveral(text) {
		return "", 0, false // It belongs to the last of them.
	}
	known := kinds(what) > 0 || wholeCommand(what) || slices.ContainsFunc(w, func(x word) bool { return musicWords[x.key] })
	return what, long, known && (w.opens(otherOrders) > 0 || w.opens(moreOrders) > 0)
}

func (p *panel) roomNow(ctx context.Context) (s roomState) {
	if p.home != nil {
		s.Lights, _ = p.home.lights(ctx)
	}
	if p.player != nil {
		n := p.player.now()
		s.Playing, s.Volume = n.On, n.Volume
	}
	if p.tv != nil {
		n := p.tv.now()
		s.TV, s.TVVolume, s.Muted = n.On, n.Volume, n.Muted
	}
	return s
}

func sameLight(a, b light) bool {
	return a.On == b.On && (!a.On || a.Brightness == b.Brightness && a.Color == b.Color)
}

// changed keeps only the lights that differ, and names what does.
func (b *putBack) changed() (names []string) {
	var was, now []light
	for _, l := range b.Was.Lights {
		for _, n := range b.Now.Lights {
			if l.ID == n.ID && !sameLight(l, n) {
				was, now = append(was, l), append(now, n)
			}
		}
	}
	if b.Was.Lights, b.Now.Lights = was, now; len(was) > 0 {
		names = append(names, "the lights")
	}
	if b.Was.Playing != b.Now.Playing {
		names = append(names, "the music")
	}
	if b.Was.Volume != b.Now.Volume {
		names = append(names, "the volume")
	}
	if b.Was.TV != b.Now.TV || b.Was.Muted != b.Now.Muted {
		names = append(names, "the TV")
	} else if b.Was.TVVolume != b.Now.TVVolume {
		names = append(names, "the TV's volume")
	}
	return names
}

func (p *panel) carryOutForAWhile(ctx context.Context, x *exchange, what string, long time.Duration) error {
	back := &putBack{Was: p.roomNow(ctx)}
	if err := p.carryOutBoth(ctx, x, true, what); err != nil {
		return err
	}
	var names []string
	for range 15 { // Real devices take a moment to say so.
		now := *back
		now.Now = p.roomNow(ctx)
		if names = now.changed(); len(names) > 0 {
			back = &now
			break
		}
		if p.room != nil || ctx.Err() != nil {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if len(names) == 0 {
		return ctx.Err() // Nothing to put back.
	}
	text := "put " + listed(names) + " back"
	for _, old := range p.plans.snapshot() {
		if old.Back != nil && !old.Done && old.Text == text {
			back.Was = old.Back.Was // As it was before the first time.
			p.plans.remove(old.ID)
		}
	}
	if _, err := p.plans.add(plan{Do: true, Text: text, At: time.Now().Add(long).Round(0), Back: back}); err != nil {
		x.Answer += " " + explain(homeError{err})
		return nil
	}
	x.Answer = strings.TrimRight(x.Answer, ".") + " for " + length(long) + "."
	p.hub.wake()
	return nil
}

func (p *panel) putThingsBack(ctx context.Context, x plan) {
	now, was, then := p.roomNow(ctx), x.Back.Was, x.Back.Now
	var failed error
	try := func(err error) {
		if err != nil {
			failed = err
		}
	}
	for i, l := range was.Lights {
		for _, n := range now.Lights {
			if n.ID == l.ID && i < len(then.Lights) && sameLight(n, then.Lights[i]) {
				color := l.Color
				if color == "" && n.Color != "" {
					color = "#FFFFFF"
				}
				try(p.home.setLight(ctx, l.ID, change{l.On, l.Brightness, color}))
			}
		}
	}
	if p.tv != nil {
		if was.TV != then.TV && now.TV == then.TV {
			try(p.tv.power(ctx, was.TV))
		}
		if was.Muted != then.Muted && now.Muted == then.Muted && was.TV {
			try(p.tv.press(ctx, map[bool]string{true: "mute", false: "unmute"}[was.Muted]))
		}
		if was.TVVolume != then.TVVolume && now.TVVolume == then.TVVolume && was.TVVolume >= 0 {
			try(p.tv.setVolume(ctx, was.TVVolume))
		}
	}
	if p.player != nil {
		if was.Volume != then.Volume && now.Volume == then.Volume {
			try(p.player.setVolume(ctx, was.Volume))
		}
		if was.Playing != then.Playing && now.Playing == then.Playing {
			try(p.player.press(ctx, map[bool]string{true: "resume", false: "pause"}[was.Playing]))
		}
	}
	if failed != nil {
		p.plans.finish(x, "I couldn't "+x.Text+". "+explain(homeError{failed}), 0)
		p.hub.log("bad", "Something couldn't be put back")
	} else {
		p.hub.log("good", "Put things back as they were")
	}
	p.hub.wake()
}
