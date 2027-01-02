package main

import (
	"context"
	"encoding/json"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// The TV follows fixed words, like the music. "Pause" and "turn it down" are
// for whichever is making sound, and when both are, for the one used last. To
// teach Venus a new phrase, add it below and an example to TestTVAsked.

// screen is what the TV shows, as far as anybody can tell. A Google TV reports
// its app and volume, but not whether something is playing.
type screen struct {
	On      bool   `json:"on"`
	App     string `json:"app"`     // A name from tvApps, or empty on its home screen.
	Showing string `json:"showing"` // A video or a search.
	Paused  bool   `json:"paused"`
	Volume  int    `json:"volume"` // 0 to 100, or -1 if the TV doesn't say.
	Muted   bool   `json:"muted"`
	Pretend bool   `json:"pretend"`
	Note    string `json:"note"`
}

// video is something on YouTube. Without an ID it is only a search.
type video struct{ ID, Title string }

const lyricsShown = "Lyrics" // In screen.Showing.

type television interface {
	now() screen // The latest known, without waiting.
	power(ctx context.Context, on bool) error
	open(ctx context.Context, a tvApp) error // Also switches it on.
	youtube(ctx context.Context, v video) error
	lyrics(ctx context.Context) (opened bool, err error) // Spotify's own. false leaves it on Spotify's first screen.
	press(ctx context.Context, button string) error      // play, pause, next, back, forward, rewind, home, mute, unmute, louder or quieter
	setVolume(ctx context.Context, percent int) error
}

// tvApp has what opens it. Google TV opens links more reliably than packages.
type tvApp struct {
	Name, link, id string
	names          []string
	deaf           bool // Ignores commands.
}

// The first four links are in Home Assistant's documentation. The rest are the
// apps' package names, which still have to be tried on the real TV.
var tvApps = []tvApp{
	{"YouTube", "https://www.youtube.com", "com.google.android.youtube.tv", []string{"youtube", "you tube"}, false},
	{"Netflix", "netflix://", "com.netflix.ninja", []string{"netflix", "net flix"}, true},
	{"Disney Plus", "https://www.disneyplus.com", "com.disney.disneyplus", []string{"disney plus", "disney"}, false},
	{"Prime Video", "https://app.primevideo.com", "com.amazon.amazonvideo.livingroom", []string{"prime video", "amazon prime", "amazon prime video", "amazon video", "prime"}, false},
	{"YouTube TV", "", "com.google.android.youtube.tvunplugged", []string{"youtube tv"}, false},
	{"Hulu", "", "com.hulu.livingroomplus", []string{"hulu"}, false},
	{"HBO Max", "", "com.wbd.stream", []string{"hbo max", "hbo", "max"}, false},
	{"Spotify", "spotify://", "com.spotify.tv.android", []string{"spotify"}, false},
	{"Apple TV", "", "com.apple.atve.androidtv.appletv", []string{"apple tv", "apple tv plus"}, false},
	{"Peacock", "", "com.peacocktv.peacockandroid", []string{"peacock"}, false},
	{"Paramount Plus", "", "com.cbs.ott", []string{"paramount plus", "paramount"}, false},
	{"Plex", "plex://", "com.plexapp.android", []string{"plex"}, false},
	{"Twitch", "twitch://home", "tv.twitch.android.app", []string{"twitch"}, false},
	{"Crunchyroll", "", "com.crunchyroll.crunchyroid", []string{"crunchyroll", "crunchy roll"}, false},
}

func appNamed(name string) (tvApp, bool) {
	name = strings.TrimSuffix(strings.TrimPrefix(strings.ReplaceAll(name, "+", " plus"), "the "), " app")
	for _, a := range tvApps {
		if slices.Contains(a.names, name) {
			return a, true
		}
	}
	return tvApp{}, false
}

type tvAsk struct {
	do    string // on, off, open, youtube, lyrics, sound, a button, volume, what, loudness, later
	level int
	app   tvApp
	query string
	loose bool // The search needs words from the conversation.
	pick  bool // They named a show, which Venus can't choose inside an app.
}

const (
	aTV      = `(?:(?:the|my|our) )?(?:tv|television|telly|google tv|big screen)`
	aFilm    = `(?:(?:the|this|that|my) )?(?:movie|film|show|video|episode|youtube|netflix|youtube video)`
	theWords = `(?:the |its |this songs )?(?:(?:song )?lyrics(?: (?:to|for|of) (?:this|it|that|the song|this song|this one|that song))?|words (?:to|of) (?:this|the|that) song)`
	tvNoun   = `(?:` + aTV + `|` + aFilm + `)`
	tvLoud   = `(?:(?:the )?(?:volume (?:on|of) ` + tvNoun + `|(?:tv|television) (?:volume|sound))|` + tvNoun + `)`
)

var (
	tvRules = []musicRule{
		rule("on", `(?:turn|switch|power) on `+aTV, `(?:turn|switch|power|put) `+aTV+` (?:back )?on(?: again)?`, `wake (?:up )?`+aTV),
		rule("off", `(?:turn|switch|shut|power) off `+aTV, `(?:turn|switch|shut|power) `+aTV+` (?:back )?off(?: again)?`),
		rule("lyrics", `(?:(?:show|display|open|open up|put|put on|put up|pull up|bring up|throw|throw up|move|send|cast|switch|turn on|see|let me see|i want to see|i want|get|start) )?(?:me |us )?`+theWords+`(?: up| on| over)?(?: (?:on|onto|to) `+aTV+`)?(?: so (?:i|we) can (?:sing(?: along| it)?|read along))?`, `(?:have|make|get|let) `+theWords+` (?:come up|show up|show|appear|pop up|up)(?: (?:on|onto|to) `+aTV+`)?`, `sing along(?: mode)?`, `karaoke(?: mode)?`,
			`(?:show|display|put|put up|throw|throw up|see|i want to see) (?:me |us )?(?:the words|what (?:shes|hes|theyre|they are|she is|he is) singing)(?: up)? (?:on|onto|to) `+aTV),
		rule("home", `(?:hide|close|turn off|remove|take down|take off|stop showing|get rid of|exit) `+theWords+`(?: (?:on|from|off) `+aTV+`)?`, `turn `+theWords+` off`),
		rule("pause", `(?:pause|stop|freeze) `+tvNoun, `(?:turn|shut) off `+aFilm, `(?:turn|shut) `+aFilm+` off`),
		rule("play", `(?:resume|unpause|continue|restart) `+tvNoun, `(?:play|start) `+tvNoun+` again`, `(?:keep|continue|resume) (?:watching|playing `+tvNoun+`)`),
		rule("next", `(?:next|skip|skip to the next) (?:the |this |that )?(?:video|episode)`, `(?:play|go to) the next (?:video|episode)`, `skip (?:the |this )?(?:ad|intro)`),
		rule("back", `(?:previous|last) (?:video|episode)`, `(?:play|go back to|go to) the (?:previous|last) (?:video|episode)`),
		rule("forward", `(?:fast forward|skip ahead|skip forward)(?: `+tvNoun+`)?`), rule("rewind", `(?:rewind|go back a bit)(?: `+tvNoun+`)?`),
		rule("home", `(?:go )?(?:to the )?home(?: screen)?(?: on `+aTV+`)?`, `(?:close|exit|quit|leave) (?:`+aFilm+`|the app)`, `(?:show|open) the (?:tv )?home screen`),
		rule("mute", `mute `+tvLoud), rule("unmute", `unmute `+tvLoud),
		rule("louder", `(?:turn|crank) up `+tvLoud, `(?:turn|crank) `+tvLoud+` up`, `(?:make )?`+tvLoud+` louder`, `(?:raise|increase) `+tvLoud, tvNoun+` is too (?:quiet|low)`),
		rule("quieter", `turn down `+tvLoud, `turn `+tvLoud+` down`, `(?:make )?`+tvLoud+` (?:quieter|softer|lower)`, `(?:lower|decrease) `+tvLoud, tvNoun+` is too loud`),
		rule("what", `what(?:s| is) (?:on|playing on|showing on) `+aTV, `is `+aTV+` (?:on|off)`, `what (?:are we|am i) watching`, `what (?:video|show|movie|app) is (?:this|that|on|playing)(?: on `+aTV+`)?`, `what(?:s| is) `+aTV+` (?:showing|playing|doing)`),
		rule("loudness", `how loud is `+tvLoud, `what(?:s| is) `+tvLoud+`(?: at| set to)?`),
	}
	tvSound  = regexp.MustCompile(`^(?:(?:move|switch|transfer|send|cast|change|put|play|get|shift|bring|route|output) (?:the |this |that |your )?(?:sound|audio)(?: over| out)?(?: (?:on|onto|to|through|from|over|out of))+ ` + aTV + `(?:s)?(?: speakers?)?|use ` + aTV + `(?:s)? (?:speakers?|sound)(?: instead)?)$`)
	tvSong   = regexp.MustCompile(`^(show|show me|display|put|put up|throw|throw up|pull up|bring up|play|move|switch|transfer|send|cast|get|shift) (it|this|that|them|those|these|(?:the|this|that) (?:song|music|track)|whats playing|spotify)(?: up| over| out)?(?: (?:on|onto|to|through|from|over|out of))+ ` + aTV + `(?:s)?(?: speakers?)?(?: instead| too| as well)?$`)
	tvLevel  = regexp.MustCompile(`^(?:set |turn |put |change )?` + tvLoud + `(?: up| down)?(?: volume)?(?: to| at)? (\d{1,3})(?: percent)?$`)
	tvOpen   = phrases("open", "open up", "launch", "start", "start up", "go to", "switch to", "put on", "pull up", "bring up", "load", "turn on", "play", "show me", "show", "watch", "i want to watch", "lets watch")
	tvFind   = phrases("play", "put on", "watch", "find", "find me", "search for", "search", "look up", "look for", "show", "show me", "pull up", "bring up", "i want to watch", "i want to see", "id like to watch", "lets watch", "start", "start playing", "open", "throw on", "turn on", "get me", "i wanna watch", "listen to", "youtube", "display")
	tvSearch = phrases("search youtube for", "search on youtube for", "look on youtube for", "search the tv for", "youtube")
	tvPlace  = regexp.MustCompile(`(?:^| )(?:(?:up )?(?:on|from|in|onto|to) ` + aTV + `|(?:on|from|in) (?:the )?(youtube tv|you ?tube|net ?flix|disney plus|disney|prime video|amazon prime video|amazon prime|prime|hulu|hbo max|hbo|max|spotify|apple tv plus|apple tv|peacock|paramount plus|paramount|plex|twitch|crunchy ?roll)(?: app)?)$`)
	tvInside = regexp.MustCompile(`^(?:open|open up|launch|start|go to|put on|pull up|bring up|turn on|switch to) (.+?)(?: on ` + aTV + `)? and (?:then )?((?:play|search for|search|find|look up|look for|watch|put on|show me) .+)$`)
	tvVideos = regexp.MustCompile(`^(?:(?:me |us )?(?:a |an |some |the )?(?:youtube )?(?:videos?|clips?|tutorials?)(?: (?:about|of|on|for|showing|with))? )(.+)$|^(.+ (?:videos?|tutorials?|clips?))$`)
	tvNeeds  = []string{" it ", " that ", " this ", " them ", " their ", " his ", " her ", " there ", " one ", " those ", " these "}
	mediaOff = regexp.MustCompile(`^(?:turn|shut|switch) (?:(?:it|that|this) off|off (?:it|that|this))$`)
	ofMusic  = []string{" music ", " song ", " songs ", " track ", " playlist ", " album ", " spotify ", " radio ", " singing ", " sings ", " sang "}
)

// songOnTV reads "show it on the TV" while a song is on. Without it, "it" would
// become a YouTube video that plays over the song. "Show it" is about the
// lyrics, because a song has nothing else to show, and "play it" the sound.
func (p *panel) songOnTV(text, before string) (tvAsk, bool) {
	if p.tv == nil {
		return tvAsk{}, false
	}
	k := strings.TrimSpace(fillers.ReplaceAllString(" "+commandWords(text).keys(), ""))
	if tvSound.MatchString(k) {
		return tvAsk{do: "sound"}, true
	}
	m := tvSong.FindStringSubmatch(k)
	if m == nil || p.player == nil || p.player.now().Title == "" {
		return tvAsk{}, false
	}
	verb, what := m[1], m[2]
	lyrics := false
	if n := len(p.chat.exchanges); n > 0 && before == "" {
		before = p.lastNote()
		if app := p.tv.now().App; before == "TV" && (app == "" || app == "Spotify") {
			before = "Music" // "Turn on the TV" came in between.
		}
		lyrics = mentions(p.chat.exchanges[n-1].Question, []string{" lyrics ", " words "})
	}
	if slices.Contains([]string{"it", "this", "that", "them", "those", "these"}, what) && !lyrics && before != "Music" {
		return tvAsk{}, false // Such as the recipe they just asked about.
	}
	if verb == "show" || verb == "show me" || verb == "display" || lyrics && verb != "play" {
		return tvAsk{do: "lyrics"}, true
	}
	return tvAsk{do: "sound"}, true
}

// tvAsked reads a request that names the TV, an app or a video.
func tvAsked(text string) (tvAsk, bool) {
	w := commandWords(strings.ReplaceAll(text, "+", " plus"))
	k := strings.TrimSpace(fillers.ReplaceAllString(" "+w.keys(), ""))
	when := later.MatchString(k)
	if when {
		k = strings.TrimSpace(later.ReplaceAllString(k, ""))
	}
	found := func(a tvAsk) (tvAsk, bool) {
		if when && a.do != "what" {
			a = tvAsk{do: "later"}
		}
		return a, true
	}
	if m := tvInside.FindStringSubmatch(k); m != nil { // "Open YouTube and play cat videos."
		if a, ok := appNamed(m[1]); ok {
			k = m[2] + " on " + a.names[0]
		}
	}
	for _, r := range tvRules {
		if r.says.MatchString(k) {
			return found(tvAsk{do: r.do})
		}
	}
	if m := tvLevel.FindStringSubmatch(k); m != nil {
		n, _ := strconv.Atoi(m[1])
		return found(tvAsk{do: "volume", level: min(n, 100)})
	}

	// From here on it works on what was written, so a search keeps its capitals.
	opens := func(k string, named bool) (tvApp, bool) {
		keys := split(k)
		n := keys.opens(tvOpen)
		if n == 0 {
			return tvApp{}, false
		}
		a, ok := appNamed(keys[n:].keys())
		// "Play Spotify" is about music, and "play Max" could be too.
		sure := named || keys[0].key != "play" && keys[0].key != "show" || a.Name == "Netflix" || a.Name == "YouTube"
		return a, ok && sure
	}
	if a, ok := opens(k, false); ok {
		return found(tvAsk{do: "open", app: a})
	}
	place, named, onTV := "", false, false
	if m := tvPlace.FindStringSubmatch(k); m != nil {
		named, place, onTV = true, m[1], m[1] == ""
		k = strings.TrimSpace(tvPlace.ReplaceAllString(k, ""))
		if place == "" { // "On Netflix on the TV."
			if m := tvPlace.FindStringSubmatch(k); m != nil && m[1] != "" {
				place, k = m[1], strings.TrimSpace(tvPlace.ReplaceAllString(k, ""))
			}
		}
	}
	if place == "spotify" && !onTV {
		return tvAsk{}, false // Venus plays that itself.
	}
	if a, ok := opens(k, onTV); ok {
		return found(tvAsk{do: "open", app: a})
	}
	keys := split(k)
	n := keys.opens(tvSearch)
	searches := n > 0
	if !searches {
		n = keys.opens(tvFind)
	}
	if n == 0 || n == len(keys) {
		return tvAsk{}, false
	}
	rest := keys[n:]
	rest = rest[rest.opens(audience):]
	what := rest.keys()
	if m := tvVideos.FindStringSubmatch(what); m != nil {
		if named = true; m[1] != "" {
			what = m[1]
		} else {
			what = m[2]
		}
	} else if !named && !searches {
		return tvAsk{}, false
	}
	if what == "" || strings.Contains(" "+what+" ", " game ") {
		return tvAsk{}, false
	}
	if onTV && place == "" && slices.Contains([]string{"music", "some music", "a song", "my music"}, what) {
		place = "spotify"
	}
	if a, ok := appNamed(place); ok && a.Name != "YouTube" {
		return found(tvAsk{do: "open", app: a, pick: true})
	}
	return found(tvAsk{do: "youtube", query: original(w, what), loose: mentions(what, tvNeeds)})
}

// original finds the same words as they were written.
func original(w words, keys string) string {
	want := strings.Fields(keys)
	for i := 0; i+len(want) <= len(w); i++ {
		if w[i:i+len(want)].keys() == keys {
			return strings.Trim(w[i:i+len(want)].raw(), ` ,;:.?!"“”`)
		}
	}
	return keys
}

// tvSays decides whether a request is for the TV. It leaves "pause" and the
// like to the music unless the TV is the one to change.
func (p *panel) tvSays(text string) (tvAsk, bool) {
	if p.tv == nil {
		return tvAsk{}, false
	}
	if a, ok := tvAsked(text); ok {
		return a, true
	}
	tv, music := p.tv.now(), playing{}
	if p.player != nil {
		music = p.player.now()
	}
	k := commandWords(text).keys()
	busy := p.musicBusy() || k == "stop" || k == "pause"
	if !tv.On || mentions(text, ofMusic) {
		return tvAsk{}, false
	}
	if p.lastNote() == "TV" && mediaOff.MatchString(k) {
		return tvAsk{do: "off"}, true
	}
	a, ok := musicAsked(text, playing{On: tv.App != "" && !tv.Paused, Title: "TV", Volume: tv.Volume}, busy)
	if !ok || a.want != (wish{}) || a.do == "later" || a.do == "video" {
		return tvAsk{}, false
	}
	last := p.lastMedia == "TV"
	switch a.do {
	case "pause", "next", "back":
		if music.On && !last || a.do != "pause" && !last {
			return tvAsk{}, false
		}
	case "resume":
		if music.Title != "" && !last {
			return tvAsk{}, false
		}
		a.do = "play"
	case "louder", "quieter", "volume", "mute", "unmute", "loudness":
		if music.On && !last || !last && (tv.App == "" || tv.Paused) {
			return tvAsk{}, false
		}
	case "what":
		if music.On || music.Title != "" && !last {
			return tvAsk{}, false
		}
	default:
		return tvAsk{}, false
	}
	return tvAsk{do: a.do, level: a.level}, true
}

func (s screen) describe() string {
	switch {
	case !s.On:
		return "The TV is off."
	case s.App == "":
		return "The TV is on, on its home screen."
	case s.Showing == lyricsShown:
		return "The TV is showing the lyrics in Spotify."
	case s.Showing != "" && s.Paused:
		return "The TV is paused on " + s.Showing + ", on " + s.App + "."
	case s.Showing != "":
		return "The TV is showing " + s.Showing + " on " + s.App + "."
	}
	return s.App + " is open on the TV."
}

const (
	queryStyle = "\n\n(They want to watch something on YouTube. Work out from the earlier conversation what they mean, and reply only with QUERY: and the best few words to search YouTube for, such as QUERY: how to make carbonara.)"
	tvStyle    = "\n\n(You can also control the TV: %s Only if they ask for something on the TV, or hint that they want it changed, reply with TV: and one of these and nothing else: ON, OFF, LYRICS for the words of the song that is playing, OPEN and an app such as Netflix, YOUTUBE and what to search for, PAUSE, PLAY, LOUDER, QUIETER or HOME. Such as TV: YOUTUBE relaxing fireplace. " +
		"You can't choose a show inside Netflix or another app, or move the music's sound to the TV or to other speakers, so say so if they ask. A question is only a question, so answer it and leave the TV alone. Never say that you changed the TV or that it shows something, because only TV: does that.)"
)

func (p *panel) tvStyle() string {
	if p.tv == nil {
		return ""
	}
	return fmt.Sprintf(tvStyle, p.tv.now().describe())
}

func (p *panel) doTV(ctx context.Context, x *exchange, text string, a tvAsk) (string, error) {
	x.Note = "TV"
	now := p.tv.now()
	done := func(err error, said, log string) (string, error) {
		if err != nil {
			return "", homeError{err}
		}
		p.lastMedia = "TV"
		p.hub.log("good", "%s", log)
		return said, nil
	}
	if !now.On && !slices.Contains([]string{"on", "open", "youtube", "lyrics", "sound", "later"}, a.do) {
		if a.do == "off" {
			return "The TV is already off.", nil
		}
		return "The TV is off.", nil
	}
	app := slices.IndexFunc(tvApps, func(t tvApp) bool { return t.Name == now.App })
	if app >= 0 && tvApps[app].deaf && slices.Contains([]string{"play", "pause", "next", "back", "forward", "rewind"}, a.do) {
		return now.App + " doesn't take commands from me, so use the remote for that.", nil
	}
	switch a.do {
	case "later":
		return "I can only change the TV right away for now.", nil
	case "on":
		if now.On {
			return "The TV is already on.", nil
		}
		return done(p.tv.power(ctx, true), "The TV is on.", "Turned on the TV")
	case "off":
		return done(p.tv.power(ctx, false), "The TV is off.", "Turned off the TV")
	case "what":
		return now.describe(), nil
	case "loudness":
		switch {
		case now.Volume < 0:
			return "The TV doesn't tell me its volume.", nil
		case now.Muted:
			return "The TV is muted.", nil
		}
		return fmt.Sprintf("The TV's volume is %d%%.", now.Volume), nil
	case "open":
		said := "Opened " + a.app.Name + " on the TV."
		if a.pick {
			said = "Opened " + a.app.Name + ". I can't pick what to watch in there, so use the remote for that."
			if a.app.Name == "Spotify" {
				said = "Opened Spotify on the TV. I can't pick the music in there, but I can play it here."
			}
		}
		return done(p.tv.open(ctx, a.app), said, "Opened an app on the TV")
	case "youtube":
		v := video{Title: a.query}
		if a.loose && p.respond != nil {
			got, err := p.consult(ctx, x, text, queryStyle)
			if ctx.Err() != nil {
				return "", ctx.Err()
			}
			if _, q, ok := strings.Cut(got, "QUERY:"); ok && err == nil && len(q) <= 200 && strings.TrimSpace(q) != "" {
				v.Title = strings.Trim(strings.TrimSpace(q), `."“”`)
			}
		}
		said := "Here's YouTube with " + v.Title + "."
		if p.videos != nil {
			best, err := p.videos(ctx, v.Title)
			if err != nil {
				p.hub.log("bad", "Looking up a video failed, so the TV only searched: %v", err)
			} else if best.ID != "" {
				v, said = best, "Playing "+best.Title+" on YouTube."
			}
		}
		return done(p.tv.youtube(ctx, v), said, "Opened YouTube on the TV")
	case "sound":
		if p.player == nil || !p.player.now().On {
			return "I can't play my sound through the TV yet, only here.", nil
		}
		return "I can't move the sound to the TV yet, so it's still playing here. I can show the lyrics there if you like.", nil
	case "lyrics":
		if p.player == nil || p.player.now().Title == "" {
			return "Nothing is playing. Ask for a song first, then for its lyrics.", nil
		}
		if now.Showing == lyricsShown {
			return "The lyrics are already on the TV.", nil
		}
		opened, err := p.tv.lyrics(ctx)
		last := p.lastMedia // "Pause" is still for the music.
		said := "Opening the lyrics on the TV."
		if !opened {
			said = "Spotify is open on the TV. I don't know the way to the lyrics on it yet, so pick them with the remote."
		}
		said, err = done(err, said, "Opened Spotify's lyrics on the TV")
		p.lastMedia = last
		return said, err
	case "volume":
		return done(p.tv.setVolume(ctx, a.level), fmt.Sprintf("TV volume %d%%.", a.level), "Changed the TV's volume")
	case "louder", "quieter":
		if a.level > 0 && now.Volume >= 0 {
			if a.do == "quieter" {
				a.level = -a.level
			}
			n := min(max(now.Volume+a.level, 0), 100)
			return done(p.tv.setVolume(ctx, n), fmt.Sprintf("TV volume %d%%.", n), "Changed the TV's volume")
		}
		said, err := done(p.tv.press(ctx, a.do), "The TV is "+a.do+".", "Changed the TV's volume")
		if after := p.tv.now().Volume; err == nil && after >= 0 && after != now.Volume {
			said = fmt.Sprintf("TV volume %d%%.", after)
		}
		return said, err
	case "home":
		return done(p.tv.press(ctx, "home"), "The TV is on its home screen.", "Opened the TV's home screen")
	}
	said := map[string]string{"play": "Playing on the TV.", "pause": "Paused the TV.", "next": "Skipped.", "back": "Went back one.", "forward": "Skipped ahead.", "rewind": "Went back a bit.",
		"mute": "Muted the TV.", "unmute": "The TV's sound is back on."}[a.do]
	return done(p.tv.press(ctx, a.do), said, "Pressed a button on the TV")
}

// tvOrder does what Gemini asked for, with the same limits as musicOrder.
func (p *panel) tvOrder(ctx context.Context, x *exchange, order string) (string, error) {
	if p.tv == nil {
		return "The TV isn't connected yet.", nil
	}
	verb, rest, _ := strings.Cut(strings.TrimSpace(order), " ")
	rest = strings.Trim(strings.TrimSpace(rest), ".")
	a := tvAsk{do: strings.ToLower(strings.Trim(verb, ".,:"))}
	asks := isQuestion(commandWords(x.Question))
	fine := !asks
	switch a.do {
	case "off", "pause":
		fine = !asks && mentions(x.Question, append([]string{" bed ", " done ", " goodnight ", " sleep "}, stopHints...))
	case "open":
		a.app, fine = appNamed(split(rest).keys())
	case "youtube":
		a.query, fine = rest, rest != "" && len(rest) <= 200
	case "on", "play", "louder", "quieter", "home", "lyrics":
	default:
		fine = false
	}
	if fine {
		return p.doTV(ctx, x, x.Question, a)
	}
	said, err := p.consult(ctx, x, x.Question, "\n\n(They didn't ask to change the TV, or it can't be done. Answer in words without TV:.)")
	if err == nil && orders(said) {
		said = "I'm not sure what you'd like."
	}
	return said, err
}

/* ---------- YouTube ---------- */

const youtubeSearchURL = "https://www.googleapis.com/youtube/v3/search"

type videoFinder func(ctx context.Context, query string) (video, error)

// youtubeFinder picks the first result, so it can play instead of only being
// searched for. Google allows a limited number of these a day.
func youtubeFinder(address, key string) videoFinder {
	if key == "" {
		return nil
	}
	client := &http.Client{Timeout: 5 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	return func(ctx context.Context, query string) (video, error) {
		ask := url.Values{"part": {"snippet"}, "type": {"video"}, "maxResults": {"1"}, "safeSearch": {"moderate"}, "q": {query}}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, address+"?"+ask.Encode(), nil)
		if err != nil {
			return video{}, err
		}
		req.Header.Set("X-Goog-Api-Key", key)
		res, err := client.Do(req)
		if err != nil {
			return video{}, fmt.Errorf("YouTube couldn't be reached")
		}
		defer res.Body.Close()
		if res.StatusCode != http.StatusOK {
			return video{}, fmt.Errorf("YouTube answered with error %d", res.StatusCode)
		}
		var got struct {
			Items []struct {
				ID      struct{ VideoID string }
				Snippet struct{ Title string }
			}
		}
		if err := json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(&got); err != nil {
			return video{}, fmt.Errorf("YouTube's answer wasn't understood")
		}
		if len(got.Items) == 0 || !videoID.MatchString(got.Items[0].ID.VideoID) {
			return video{}, nil
		}
		return video{got.Items[0].ID.VideoID, printable(html.UnescapeString(got.Items[0].Snippet.Title))}, nil
	}
}

var videoID = regexp.MustCompile(`^[A-Za-z0-9_-]{6,20}$`)

/* ---------- Page ---------- */

func (p *panel) changeTV(w http.ResponseWriter, r *http.Request, _ *session) {
	var body struct {
		Do     string `json:"do"` // on, off, open, youtube, lyrics, play, pause, home, mute, unmute or volume
		Text   string `json:"text"`
		Volume int    `json:"volume"`
	}
	if !receive(w, r, &body) {
		return
	}
	if p.tv == nil {
		fail(w, http.StatusConflict, "The TV isn't connected yet.")
		return
	}
	text := printable(strings.TrimSpace(body.Text))
	a := tvAsk{do: body.Do, query: text, level: body.Volume}
	good := slices.Contains([]string{"on", "off", "play", "pause", "home", "mute", "unmute", "lyrics"}, body.Do)
	switch body.Do {
	case "open":
		a.app, good = appNamed(split(text).keys())
	case "youtube":
		good = text != "" && len(text) <= 200
	case "volume":
		good = body.Volume >= 0 && body.Volume <= 100
	}
	if !good {
		fail(w, http.StatusBadRequest, "That request wasn't understood.")
		return
	}
	// One at a time with spoken requests, which use the same state.
	if err := p.take(r.Context()); err != nil {
		fail(w, http.StatusConflict, explain(stillBusy))
		return
	}
	defer p.leave()
	ctx, cancel := boardContext(w, r)
	defer cancel()
	said, err := p.doTV(ctx, &exchange{}, text, a)
	if err != nil {
		p.hub.log("bad", "The TV didn't change")
		fail(w, http.StatusBadGateway, explain(err))
		return
	}
	send(w, http.StatusOK, map[string]any{"tv": p.tv.now(), "said": said})
}
