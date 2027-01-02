package main

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestTVAsked(t *testing.T) {
	for text, want := range map[string]string{
		"turn on the TV": "on", "Hey Venus, can you turn the TV on please?": "on", "switch on the television": "on", "turn off the TV.": "off", "shut the TV off": "off", "power off my TV": "off",
		"pause the TV": "pause", "pause the movie": "pause", "stop the video": "pause", "turn off YouTube": "pause", "resume the show": "play", "keep watching": "play", "skip the ad": "next", "next episode": "next",
		"rewind": "rewind", "fast forward": "forward", "go home on the TV": "home", "close Netflix": "home", "exit the app": "home",
		"turn the TV down": "quieter", "turn up the TV": "louder", "make the TV louder": "louder", "turn down the volume on the TV": "quieter", "the TV is too loud": "quieter", "turn the TV volume up": "louder",
		"mute the TV": "mute", "unmute the television": "unmute", "set the TV to 30%": "volume 30", "set the TV volume to 25": "volume 25", "turn the TV down to 10 percent": "volume 10", "set the volume on the TV to 40": "volume 40",
		"what's on the TV?": "what", "is the TV on?": "what", "what are we watching?": "what", "how loud is the TV?": "loudness",
		"open Netflix": "open|Netflix", "Open the Netflix app.": "open|Netflix", "launch Disney+": "open|Disney Plus", "put on Hulu": "open|Hulu", "go to YouTube": "open|YouTube", "open Spotify on the TV": "open|Spotify", "open YouTube TV": "open|YouTube TV", "play Netflix": "open|Netflix", "switch to Prime Video": "open|Prime Video", "open YouTube on the TV": "open|YouTube",
		"play Stranger Things on Netflix": "pick|Netflix", "watch The Mandalorian on Disney Plus": "pick|Disney Plus", "play Stranger Things on Netflix on the TV": "pick|Netflix",
		"play pasta videos on YouTube": "find|pasta videos", "search YouTube for Mr. Beast": "find|Mr. Beast", "Open YouTube and search for cat videos": "find|cat videos", "play lo-fi beats on YouTube": "find|lo-fi beats", "show me how to boil pasta on YouTube": "find|how to boil pasta",
		"find me a video about black holes": "find|black holes", "play a relaxing fireplace on the TV": "find|a relaxing fireplace", "show me a video of a cat": "find|a cat", "watch cooking tutorials": "find|cooking tutorials", "search for funny dogs on YouTube": "find|funny dogs", "play Hello by Adele on YouTube": "find|Hello by Adele",
		"show the lyrics on the TV": "lyrics", "Show me the lyrics.": "lyrics", "can I see the lyrics to this song?": "lyrics", "put the lyrics on the TV": "lyrics", "open lyrics": "lyrics", "turn the lyrics off": "home", "hide the lyrics": "home", "close the lyrics on the TV": "home",
		"put up the words to this song so I can sing along": "lyrics", "what do the lyrics mean?": "", "show me the lyrics to Hello by Adele": "", "show the lyrics on the board": "", "what are the lyrics about?": "", "who wrote the lyrics?": "",
		"turn off the TV in 10 minutes": "later", "turn on the TV at 7 pm": "later",
		// For something else, or only a question.
		"what's on Netflix?": "", "who created YouTube?": "", "how do I turn on the TV?": "", "play Hello by Adele": "", "play a game": "", "play some jazz": "", "how much does Netflix cost?": "", "open the door": "", "is the door open?": "",
		"turn on the lights": "", "turn it off": "", "pause": "", "stop": "", "play Max": "", "play Spotify": "", "show me the weather": "", "show me the next step": "", "put dinner at 7 on the board": "", "don't turn off the TV": "", "watch out": "",
		"what should I watch tonight?": "", "should I buy a new TV?": "", "find me a recipe": "", "go back": "", "what movie won best picture?": "", "why did the TV turn off?": "", "I love Netflix": "", "start a timer": "", "play some music on Spotify": "", "stop the music": "", "play a game on the TV": "", "who invented the television?": "", "play Hello by Adele on Spotify": "",
		"play music on the TV": "pick|Spotify", "play Hello on Spotify on the TV": "pick|Spotify", "open Netflix and play Stranger Things": "pick|Netflix", "go to YouTube and find cat videos": "find|cat videos", "Open YouTube and play Hello by Adele": "find|Hello by Adele",
	} {
		a, ok := tvAsked(text)
		got := a.do
		switch {
		case a.pick:
			got = "pick|" + a.app.Name
		case a.do == "open":
			got += "|" + a.app.Name
		case a.do == "youtube":
			got = "find|" + a.query
		case a.do == "volume":
			got += fmt.Sprintf(" %d", a.level)
		}
		if ok != (got != "") || got != want {
			t.Errorf("%q = %q, want %q", text, got, want)
		}
	}
}

func tvPanel(respond responder) (*panel, *pretendTV, *pretendPlayer) {
	room, music, tv := newVirtualHome(), newPretendPlayer(), newPretendTV()
	return newPanel(panelConfig{wall: &demoWall{}, home: room, room: room, player: music, tv: tv, respond: respond}), tv, music
}

// "It" and bare words are for whichever makes sound, or was used last.
func TestTVOrMusic(t *testing.T) {
	for _, tc := range []struct {
		first      []string
		text       string
		answer     string
		tv, music  bool // Still playing.
		tvv, musiv int
	}{
		{[]string{"play cat videos on YouTube"}, "pause", "Paused the TV.", false, false, 30, 50},
		{[]string{"play cat videos on YouTube"}, "stop", "Paused the TV.", false, false, 30, 50},
		{[]string{"play cat videos on YouTube"}, "turn it down", "TV volume 20%.", true, false, 20, 50},
		{[]string{"play cat videos on YouTube"}, "turn it up by 5", "TV volume 35%.", true, false, 35, 50},
		{[]string{"play cat videos on YouTube"}, "set the volume to 60%", "TV volume 60%.", true, false, 60, 50},
		{[]string{"play cat videos on YouTube"}, "turn it off", "The TV is off.", false, false, 30, 50},
		{[]string{"play cat videos on YouTube", "pause"}, "resume", "Playing on the TV.", true, false, 30, 50},
		{[]string{"play cat videos on YouTube", "pause"}, "play", "Playing on the TV.", true, false, 30, 50},
		{[]string{"play some jazz"}, "pause", "Paused.", false, false, 30, 50},
		{[]string{"play some jazz"}, "turn it down", "Volume 35%.", false, true, 30, 35},
		{[]string{"play some jazz", "play cat videos on YouTube"}, "turn it down", "TV volume 20%.", true, true, 20, 50},
		{[]string{"play some jazz", "play cat videos on YouTube"}, "stop the music", "Paused.", true, false, 30, 50},
		{[]string{"play some jazz", "play cat videos on YouTube"}, "stop", "Paused the TV.", false, true, 30, 50},
		{[]string{"play cat videos on YouTube", "play some jazz"}, "stop", "Paused.", true, false, 30, 50},
		{[]string{"play cat videos on YouTube", "play some jazz"}, "pause the TV", "Paused the TV.", false, true, 30, 50},
		{[]string{"play cat videos on YouTube", "play some jazz"}, "turn the music down", "Volume 35%.", true, true, 30, 35},
		{[]string{"play cat videos on YouTube"}, "turn off the TV and the lights", "The TV is off. Turned off all the living room lights.", false, false, 30, 50},
		{[]string{"play cat videos on YouTube", "play some jazz"}, "turn off the TV and the music", "The TV is off. Paused.", false, false, 30, 50},
		{[]string{"turn on the TV"}, "play some jazz", "Playing Jazz.", false, true, 30, 50},
		{[]string{"play some jazz"}, "turn off the TV", "The TV is already off.", false, true, 30, 50},
		{[]string{"open Netflix"}, "pause", "Netflix doesn't take commands from me, so use the remote for that.", true, false, 30, 50},
		{[]string{"open Netflix"}, "turn it down", "TV volume 20%.", true, false, 20, 50},
		{nil, "play Stranger Things on Netflix", "Opened Netflix. I can't pick what to watch in there, so use the remote for that.", true, false, 30, 50},
		{nil, "turn on the TV and open YouTube", "The TV is on. Opened YouTube on the TV.", true, false, 30, 50},
		{nil, "open YouTube and search for cat videos", "Here's YouTube with cat videos.", true, false, 30, 50},
		{nil, "open YouTube and play Hello by Adele and turn off the lights", "Here's YouTube with Hello by Adele. Turned off all the living room lights.", true, false, 30, 50},
		{nil, "turn on the TV and play some jazz", "The TV is on. Playing Jazz.", false, true, 30, 50},
		{nil, "play cat videos on YouTube and turn it up", "Here's YouTube with cat videos. TV volume 40%.", true, false, 40, 50},
		{nil, "play videos about cats and dogs on YouTube", "Here's YouTube with cats and dogs.", true, false, 30, 50},
		{nil, "show the lyrics", "Nothing is playing. Ask for a song first, then for its lyrics.", false, false, 30, 50},
		{[]string{"play some jazz"}, "show the lyrics on the TV", "Opening the lyrics on the TV.", true, true, 30, 50},
		{nil, "play Hello by Adele and show the lyrics on the TV", "Playing Hello by Adele. Opening the lyrics on the TV.", true, true, 30, 50},
		{[]string{"play some jazz", "show the lyrics on the TV"}, "pause", "Paused.", true, false, 30, 50},
		{[]string{"play some jazz", "show the lyrics on the TV"}, "turn it down", "Volume 35%.", true, true, 30, 35},
		{[]string{"play some jazz", "show the lyrics on the TV"}, "next song", "This is Jazz, song 2.", true, true, 30, 50},
		{[]string{"play some jazz", "show the lyrics on the TV"}, "hide the lyrics", "The TV is on its home screen.", false, true, 30, 50},
		{[]string{"play some jazz"}, "display it on the TV", "Opening the lyrics on the TV.", true, true, 30, 50},
		{[]string{"play some jazz"}, "show this song on the TV", "Opening the lyrics on the TV.", true, true, 30, 50},
		{[]string{"play some jazz"}, "show what's playing on the TV", "Opening the lyrics on the TV.", true, true, 30, 50},
		{[]string{"play some jazz"}, "show the words on the TV", "Opening the lyrics on the TV.", true, true, 30, 50},
		{[]string{"play some jazz"}, "show what she's singing on the TV", "Opening the lyrics on the TV.", true, true, 30, 50},
		{[]string{"play some jazz"}, "cast the lyrics to the TV", "Opening the lyrics on the TV.", true, true, 30, 50},
		{[]string{"play some jazz"}, "I want to see the lyrics on the big screen", "Opening the lyrics on the TV.", true, true, 30, 50},
		{[]string{"play some jazz"}, "move the sound to the TV", "I can't move the sound to the TV yet, so it's still playing here. I can show the lyrics there if you like.", false, true, 30, 50},
		{[]string{"play some jazz"}, "play this on the TV", "I can't move the sound to the TV yet, so it's still playing here. I can show the lyrics there if you like.", false, true, 30, 50},
		{[]string{"play some jazz"}, "switch the music to the TV", "I can't move the sound to the TV yet, so it's still playing here. I can show the lyrics there if you like.", false, true, 30, 50},
		{[]string{"play some jazz"}, "play the music through the TV speakers", "I can't move the sound to the TV yet, so it's still playing here. I can show the lyrics there if you like.", false, true, 30, 50},
		{[]string{"play some jazz"}, "put it on the TV", "I can't move the sound to the TV yet, so it's still playing here. I can show the lyrics there if you like.", false, true, 30, 50},
		{[]string{"play some jazz"}, "use the TV speakers", "I can't move the sound to the TV yet, so it's still playing here. I can show the lyrics there if you like.", false, true, 30, 50},
		{nil, "move the sound to the TV", "I can't play my sound through the TV yet, only here.", false, false, 30, 50},
		{[]string{"play some jazz", "what do the lyrics mean?"}, "put it on the TV", "Opening the lyrics on the TV.", true, true, 30, 50},
		{[]string{"play some jazz", "how do I make carbonara?"}, "show it on the TV", "Here's YouTube with carbonara.", true, true, 30, 50},
		{[]string{"play some jazz"}, "show cat videos on the TV", "Here's YouTube with cat videos.", true, true, 30, 50},
		{[]string{"play some jazz", "turn on the TV"}, "display it on the TV", "Opening the lyrics on the TV.", true, true, 30, 50},
		{[]string{"play some jazz"}, "have the lyrics come up on the TV", "Opening the lyrics on the TV.", true, true, 30, 50},
		{[]string{"play some jazz", "play cat videos on YouTube"}, "show it on the TV", "Here's YouTube with carbonara.", true, true, 30, 50},
		{nil, "pause the TV", "The TV is off.", false, false, 30, 50},
		{nil, "turn on the TV and turn off the lights", "The TV is on. Turned off all the living room lights.", false, false, 30, 50},
	} {
		p, tv, music := tvPanel(func(context.Context, []message) (string, error) { return "QUERY: carbonara", nil })
		for _, f := range tc.first {
			say(t, p, f)
		}
		x := say(t, p, tc.text)
		s, m := tv.now(), music.now()
		if x.Answer != tc.answer || (s.App != "" && !s.Paused) != tc.tv || m.On != tc.music || s.Volume != tc.tvv || m.Volume != tc.musiv {
			t.Errorf("%v then %q = %q, tv %+v, music on %v at %d", tc.first, tc.text, x.Answer, s, m.On, m.Volume)
		}
	}
}

func TestQuestionsLeaveTVAlone(t *testing.T) {
	p, tv, _ := tvPanel(func(context.Context, []message) (string, error) { return "Canberra.", nil })
	say(t, p, "play cat videos on YouTube")
	before := tv.now()
	for _, text := range []string{"what's the capital of Australia?", "turn on light 2", "turn it off", "set a timer for 5 minutes", "is the door open?", "what's on Netflix?", "how do I pause a TV?", "thanks", "what's on TV?",
		"put dinner at 7 on the board", "clear the board", "what should I watch tonight?", "when should I stop watering the grass?", "how loud is a jet?", "cancel the timer", "who are you?"} {
		if x := say(t, p, text); tv.now() != before {
			t.Fatalf("%q changed the TV to %+v: %q", text, tv.now(), x.Answer)
		}
	}
}

func TestTVFromGemini(t *testing.T) {
	reply := ""
	p, tv, _ := tvPanel(func(_ context.Context, turns []message) (string, error) {
		if strings.Contains(turns[len(turns)-1].Parts[0].Text, "without TV:") {
			return "In words.", nil
		}
		return reply, nil
	})
	for _, tc := range []struct{ text, reply, answer string }{
		{"I feel like watching something cozy", "TV: YOUTUBE cozy fireplace", "Here's YouTube with cozy fireplace."},
		{"why is this video so popular?", "TV: PAUSE", "In words."},
		{"I love this video", "TV: OFF", "In words."},
		{"I can't hear what they're saying", "TV: LOUDER", "TV volume 40%."},
		{"I fancy a series", "TV: OPEN Betamax", "In words."},
		{"I fancy a series", "TV: OPEN Netflix.", "Opened Netflix on the TV."},
		{"I'm going to bed", "TV: OFF", "The TV is off."},
		{"show me a video about it on YouTube", "QUERY: history of Canberra", "Here's YouTube with history of Canberra."},
	} {
		reply = tc.reply
		if x := say(t, p, tc.text); x.Answer != tc.answer {
			t.Errorf("%q with %q = %q, want %q (TV %+v)", tc.text, tc.reply, x.Answer, tc.answer, tv.now())
		}
	}
}

func TestTVPage(t *testing.T) {
	p, _, _ := tvPanel(nil)
	b := openPanel(t, p)
	if code, _ := b.do("POST", "/api/tv", `{"do":"on"}`); code != 401 {
		t.Errorf("without a session = %d", code)
	}
	b.want(200, "GET", "/api/state", "")
	got := b.want(200, "POST", "/api/tv", `{"do":"youtube","text":"cats"}`)
	if s := got["tv"].(map[string]any); s["app"] != "YouTube" || s["showing"] != "cats" || got["said"] != "Here's YouTube with cats." {
		t.Errorf("youtube = %v", got)
	}
	b.want(200, "POST", "/api/tv", `{"do":"open","text":"Disney Plus"}`)
	b.want(200, "POST", "/api/tv", `{"do":"volume","volume":0}`)
	for _, bad := range []string{`{"do":"youtube"}`, `{"do":"open","text":"evil"}`, `{"do":"volume","volume":101}`, `{"do":"dance"}`} {
		b.want(400, "POST", "/api/tv", bad)
	}
	if s := b.want(200, "GET", "/api/state", "")["status"].(map[string]any)["tv"].(map[string]any); s["app"] != "Disney Plus" || s["volume"] != 0.0 {
		t.Errorf("status = %v", s)
	}
	none := openPanel(t, newPanel(panelConfig{home: newDemoHome()}))
	if got := none.want(200, "GET", "/api/state", "")["status"].(map[string]any); got["tv"] != nil {
		t.Errorf("without a TV = %v", got["tv"])
	}
	none.want(409, "POST", "/api/tv", `{"do":"on"}`)
}

func TestYouTubeFinder(t *testing.T) {
	body, code := `{"items":[{"id":{"videoId":"dQw4w9WgXcQ"},"snippet":{"title":"Tom &amp; Jerry"}}]}`, 200
	site := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Goog-Api-Key") != "k" || r.URL.Query().Get("q") != "tom and jerry" || strings.Contains(r.URL.RawQuery, "key=") {
			t.Errorf("asked %s", r.URL)
		}
		w.WriteHeader(code)
		fmt.Fprint(w, body)
	}))
	defer site.Close()
	find := youtubeFinder(site.URL, "k")
	if v, err := find(context.Background(), "tom and jerry"); err != nil || v != (video{"dQw4w9WgXcQ", "Tom & Jerry"}) {
		t.Errorf("found %+v, %v", v, err)
	}
	p, tv, _ := tvPanel(nil)
	p.videos = find
	if x := say(t, p, "play tom and jerry on YouTube"); x.Answer != "Playing Tom & Jerry on YouTube." || tv.now().Showing != "Tom & Jerry" {
		t.Errorf("play = %q", x.Answer)
	}
	code = 403 // Used up for today, so the TV searches by itself.
	if x := say(t, p, "play tom and jerry on YouTube"); x.Answer != "Here's YouTube with tom and jerry." {
		t.Errorf("used up = %q", x.Answer)
	}
	code, body = 200, `{"items":[{"id":{"videoId":"a&b=/../"}}]}`
	if v, _ := find(context.Background(), "tom and jerry"); v.ID != "" {
		t.Errorf("a strange ID = %+v", v)
	}
	if youtubeFinder(site.URL, "") != nil {
		t.Error("a finder without a key")
	}
}

// fakeTV answers like Home Assistant with a TCL TV.
type fakeTV struct {
	sync.Mutex
	state, app string
	volume     float64
	step       float64
	calls      []string
}

func (f *fakeTV) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.Lock()
	defer f.Unlock()
	if r.Method == http.MethodGet {
		at := map[string]any{}
		if f.state != "unavailable" {
			at = map[string]any{"app_id": f.app, "app_name": f.app, "volume_level": f.volume, "is_volume_muted": false}
		}
		json.NewEncoder(w).Encode(map[string]any{"entity_id": "media_player.tv", "state": f.state, "attributes": at})
		return
	}
	var got map[string]any
	json.NewDecoder(r.Body).Decode(&got)
	name := strings.TrimPrefix(r.URL.Path, "/api/services/")
	switch name {
	case "media_player/volume_up":
		f.volume = math.Min(f.volume+f.step, 1)
	case "media_player/volume_down":
		f.volume = math.Max(f.volume-f.step, 0)
	case "media_player/turn_on":
		f.state = "on"
	case "media_player/turn_off":
		f.state = "off"
	default:
		name += fmt.Sprint(" ", got["entity_id"], " ", got["activity"], got["command"])
	}
	f.calls = append(f.calls, name)
	fmt.Fprint(w, "[]")
}

func (f *fakeTV) took() []string {
	f.Lock()
	defer f.Unlock()
	c := f.calls
	f.calls = nil
	return c
}

func TestHomeTV(t *testing.T) {
	f := &fakeTV{state: "off", app: "com.google.android.apps.tv.launcherx", volume: .2, step: .02}
	site := httptest.NewServer(f)
	defer site.Close()
	tv := newHomeTV(newHomeAssistant(site.URL, "token"), "media_player.tv")
	tv.pause = time.Millisecond
	ctx := context.Background()
	check := func(what string, err error, calls ...string) {
		t.Helper()
		if got := f.took(); err != nil || !slices.Equal(got, calls) {
			t.Errorf("%s = %v, calls %q, want %q", what, err, got, calls)
		}
	}
	check("on", tv.power(ctx, true), "media_player/turn_on")
	tv.read(ctx)
	if s := tv.now(); !s.On || s.App != "" || s.Volume != 20 {
		t.Errorf("on = %+v", s)
	}
	check("video", tv.youtube(ctx, video{"dQw4w9WgXcQ", "Song"}), "remote/turn_on remote.tv https://www.youtube.com/watch?v=dQw4w9WgXcQ<nil>")
	check("search", tv.youtube(ctx, video{Title: "cats & dogs"}), "remote/turn_on remote.tv https://www.youtube.com/results?search_query=cats+%26+dogs<nil>")
	f.app = "com.google.android.youtube.tv"
	check("pause", tv.press(ctx, "pause"), "remote/send_command remote.tv <nil>MEDIA_PAUSE")
	tv.read(ctx)
	if s := tv.now(); s.App != "YouTube" || s.Showing != "cats & dogs" || !s.Paused {
		t.Errorf("youtube = %+v", s)
	}
	f.app = "com.netflix.ninja" // Someone used the remote.
	tv.read(ctx)
	if s := tv.now(); s.App != "Netflix" || s.Showing != "" || s.Paused {
		t.Errorf("netflix = %+v", s)
	}
	f.took()
	tv.appWait = 4 * time.Millisecond
	const spotify = "remote/turn_on remote.tv spotify://<nil>"
	if opened, err := tv.lyrics(ctx); opened || err != nil {
		t.Errorf("lyrics without a path = %v, %v", opened, err)
	}
	check("only Spotify", nil, spotify)
	tv.path = tvPath("dpad_down, WAIT, DPAD_CENTER")
	if _, err := tv.lyrics(ctx); err == nil {
		t.Error("pressed buttons in Netflix")
	}
	check("not in front", nil, spotify)
	f.app = "com.spotify.tv.android"
	opened, err := tv.lyrics(ctx)
	check("lyrics", err, spotify, "remote/send_command remote.tv <nil>DPAD_DOWN", "remote/send_command remote.tv <nil>DPAD_CENTER")
	if tv.read(ctx); !opened || tv.now().Showing != lyricsShown {
		t.Errorf("lyrics = %v, %+v", opened, tv.now())
	}
	if tvPath("DPAD_DOWN, rm -rf") != nil {
		t.Error("a strange button")
	}
	for _, want := range []int{40, 10, 0} {
		if err := tv.setVolume(ctx, want); err != nil || tv.now().Volume != want {
			t.Errorf("volume %d = %d, %v", want, tv.now().Volume, err)
		}
	}
	f.took()
	f.step = 0
	if err := tv.setVolume(ctx, 50); err == nil {
		t.Error("a volume that doesn't move")
	}
	f.took()
	f.state = "unavailable" // How a TCL looks when it's off.
	if err := tv.power(ctx, true); err != tvGone || len(f.took()) != 0 {
		t.Errorf("unavailable = %v", err)
	}
	if s := tv.now(); s.On || s.Note != tvGone.Error() {
		t.Errorf("unavailable = %+v", s)
	}
	// Spoken, the TV says what to do about it.
	p := newPanel(panelConfig{tv: tv})
	if x := say(t, p, "turn on the TV"); !strings.Contains(x.Answer, "Screenless") {
		t.Errorf("spoken = %q", x.Answer)
	}
}
