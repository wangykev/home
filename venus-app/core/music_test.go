package main

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestMusicAsked(t *testing.T) {
	on := playing{On: true, Title: "Hello", Artist: "Adele", Volume: 50}
	off := on
	off.On = false
	for _, tc := range []struct {
		now  playing
		says map[string]string
	}{
		{playing{Volume: 50}, map[string]string{ // Nothing chosen yet.
			"play some music": "play", "Hey Venus, can you play some jazz?": "play|Jazz|", "Play Bohemian Rhapsody by Queen.": "play|Bohemian Rhapsody|Queen",
			"play Stand By Me": "play|Stand By Me|", "play stand by me by Ben E. King": "play|stand by me|Ben E. King", "play songs by Adele": "play||Adele", "play the album Thriller": "play|Thriller|",
			"put on some music": "play", "I want to listen to Taylor Swift": "play|Taylor Swift|", "play Don't Stop the Music": "play|Don't Stop the Music|", "play me something good": "play",
			"play Rock and Roll": "play|Rock and Roll|", "play Another Brick in the Wall": "play|Another Brick in the Wall|", "play Writing's on the Wall": "play|Writing's on the Wall|",
			"play Stop in the Name of Love on Spotify": "play|Stop in the Name of Love|", "stop the music": "pause", "turn it off": "", "stop": "", "louder": "", "turn it up": "",
			"play a game with me": "", "let's play chess": "", "play dead": "", "I want to hear a joke": "", "put on the living room lights": "", "turn on light 2": "", "play the news": "",
			"play a movie on Netflix": "video", "play pasta videos on YouTube": "video", "play jazz in 10 minutes": "later", "play some music at 7 pm": "later", "set the volume to 40%": "volume 40",
			"start a timer for 5 minutes": "", "what song should I listen to?": "", "how do I play guitar?": "", "who played James Bond?": "", "I need more music stands": "", "I need some jazz": "play|jazz|", "I want music": "play", "I need some rock salt": "", "give me a song": "play", "set light 2 to 40%": "", "give me a recipe": "",
		}},
		{on, map[string]string{
			"stop": "pause", "Stop the music.": "pause", "okay stop": "pause", "stop playing": "pause", "turn off the music please": "pause", "turn the music off": "pause", "pause": "pause", "Hey Venus, could you pause the song for a second?": "pause",
			"turn it off": "pause", "shut it off": "pause", "that's enough": "pause", "be quiet": "pause", "no more music": "pause", "stop the music in 10 minutes": "later", "stop the music when this song ends": "later",
			"don't stop the music": "", "don't stop": "", "never stop": "", "thanks": "", "got it": "", "why did the music stop": "", "stop the timer": "", "when did they stop making cars there?": "",
			"next": "next", "skip this song": "next", "next song please": "next", "play the next one": "next", "play something else": "next", "previous song": "back", "go back": "back", "play it again": "again", "start this song over": "again",
			"turn it up a little bit": "louder", "turn the music down": "quieter", "louder": "louder", "make it a lot quieter": "quieter", "it's too loud": "quieter", "turn up the volume": "louder", "volume up": "louder",
			"turn it down to 30%": "volume 30", "set the volume to 80 percent": "volume 80", "volume 25": "volume 25", "turn the music up by 10%": "louder 10", "turn down the music by 20": "quieter 20", "max volume": "volume 100", "turn it up to the max": "",
			"what song is this?": "what", "What's playing right now?": "what", "who sings this?": "what", "who's this by?": "what", "what's the name of this song": "what", "what's the volume?": "loudness",
			"who sings Hello?": "", "what is this song about?": "", "what is that?": "", "who is this?": "", "turn off the lights": "", "turn it blue": "", "next step": "", "mute": "mute", "play": "play", "resume": "",
			"how do I stop a nosebleed?": "", "what's the capital of Australia?": "", "turn off light 2": "", "set a timer for 40 minutes": "", "skip the next step": "", "what's next": "",
		}},
		{off, map[string]string{"resume": "resume", "play": "resume", "keep playing": "resume", "turn the music back on": "resume", "continue": "resume", "stop": "", "play the music": "play", "unpause the music": "resume", "start the music again": "resume"}},
	} {
		for text, want := range tc.says {
			a, ok := musicAsked(text, tc.now, true)
			got := a.do
			if a.level > 0 {
				got += fmt.Sprintf(" %d", a.level)
			}
			if a.do == "play" && a.want != (wish{}) {
				got += "|" + a.want.Title + "|" + a.want.Artist
			}
			if ok != (got != "") || !strings.EqualFold(got, want) {
				t.Errorf("%q (on %v) = %q, want %q", text, tc.now.On, got, want)
			}
		}
	}
	// After the lights, "it" is a light.
	if a, _ := musicAsked("turn it off", on, false); a.do != "" {
		t.Errorf("turn it off = %q", a.do)
	}
	for text, want := range map[string]bool{"play that song from Titanic": true, "play their latest song": true, "play Yellow by Coldplay": false} {
		if a, _ := musicAsked(text, on, true); a.loose != want {
			t.Errorf("%q loose = %v", text, a.loose)
		}
	}
}

func musicPanel(respond responder) (*panel, *pretendPlayer) {
	room, music := newVirtualHome(), newPretendPlayer()
	return newPanel(panelConfig{wall: &demoWall{}, home: room, room: room, player: music, respond: respond}), music
}

func say(t *testing.T, p *panel, text string) exchange {
	t.Helper()
	x := exchange{Question: text}
	if err := p.answer(context.Background(), &x, "typed"); err != nil {
		x.Answer = "ERROR " + explain(err)
	}
	return x
}

// Music goes on through anything that isn't about it.
func TestQuestionsLeaveMusicAlone(t *testing.T) {
	p, music := musicPanel(func(_ context.Context, turns []message) (string, error) { return "Canberra.", nil })
	say(t, p, "play Hello by Adele")
	for _, text := range []string{"what's the capital of Australia?", "turn on light 2", "turn it off", "set a timer for 5 minutes", "is the door open?", "how do I stop hiccups?", "thanks", "never mind",
		"put dinner at 7 on the board", "clear the board", "what song is this?", "who are you?", "tell me about the band Queen", "when should I stop watering the grass?", "are you listening to me?", "show me what's playing", "cancel the timer"} {
		x := say(t, p, text)
		if now := music.now(); !now.On || now.name() != "Hello by Adele" || now.Volume != 50 {
			t.Fatalf("%q changed the music to %+v: %q", text, now, x.Answer)
		}
	}
}

func TestMusicBeside(t *testing.T) {
	p, music := musicPanel(nil)
	for _, tc := range []struct{ text, answer, lights, music string }{
		{"turn on the lights and play some jazz", "Turned on all the living room lights. Playing Jazz.", "100 100 100 100", "Jazz"},
		{"turn off the lights and the music", "Turned off all the living room lights. Paused.", "0 0 0 0", ""},
		{"resume the music and set light 1 to 20%", "Playing Jazz. Set Living room light 1 to 20%.", "20 0 0 0", "Jazz"},
		{"Turn the music up. Turn on light too.", "Volume 65%. Turned on Living room light 2.", "20 100 0 0", "Jazz"},
		{"Set the volume to 50%. Turn off light 2.", "Volume 50%. Turned off Living room light 2.", "20 0 0 0", "Jazz"},
		{"Play Mr. Brightside by The Killers. Is the light 1 on?", "Playing Mr. Brightside by The Killers. On: Living room light 1, white at 20%.", "20 0 0 0", "Mr. Brightside by The Killers"},
		{"play Rock and Roll by Led Zeppelin", "Playing Rock and Roll by Led Zeppelin.", "20 0 0 0", "Rock and Roll by Led Zeppelin"},
		{"turn off the music and the lights", "Paused. Turned off all the living room lights.", "0 0 0 0", ""},
		{"play Twist and Shout and turn it up", "Playing Twist and Shout. Volume 65%.", "0 0 0 0", "Twist and Shout"},
	} {
		x := say(t, p, tc.text)
		list, _ := p.home.lights(context.Background())
		now := music.now()
		if !now.On {
			now = playing{}
		}
		if x.Answer != tc.answer || levelsOf(list) != tc.lights || now.name() != tc.music {
			t.Errorf("%q = %q, lights %s, music %q", tc.text, x.Answer, levelsOf(list), now.name())
		}
	}
}

func TestMusicFromGemini(t *testing.T) {
	reply := ""
	p, music := musicPanel(func(_ context.Context, turns []message) (string, error) {
		if strings.Contains(turns[len(turns)-1].Parts[0].Text, "without MUSIC:") {
			return "It has a steady beat.", nil
		}
		return reply, nil
	})
	reply = "PLAY: My Heart Will Go On by Celine Dion"
	if x := say(t, p, "play that song from Titanic"); x.Answer != "Playing My Heart Will Go On by Celine Dion." {
		t.Errorf("Titanic = %q", x.Answer)
	}
	reply = "Abbey Road is widely loved."
	say(t, p, "what's the best Beatles album?")
	reply = "PLAY: Abbey Road by The Beatles"
	if x := say(t, p, "play it"); x.Answer != "Playing Abbey Road by The Beatles." {
		t.Errorf("play it = %q", x.Answer)
	}
	reply = "MUSIC: QUIETER"
	if x := say(t, p, "I can't hear myself think in here"); x.Answer != "Volume 35%." {
		t.Errorf("hint = %q", x.Answer)
	}
	// It may not stop the music over a question, or without being asked to.
	reply = "MUSIC: PAUSE"
	for _, text := range []string{"why is this song so popular?", "I love this song"} {
		if x := say(t, p, text); !music.now().On || x.Answer != "It has a steady beat." {
			t.Errorf("%q = %q, playing %v", text, x.Answer, music.now().On)
		}
	}
	if say(t, p, "I've had enough of these songs"); music.now().On {
		t.Error("still playing after enough")
	}
}

func TestMusicStopsAfterTimer(t *testing.T) {
	p, music := musicPanel(nil)
	say(t, p, "play some jazz")
	p.timers.set("eggs", time.Second)
	time.Sleep(1100 * time.Millisecond)
	if say(t, p, "stop"); !music.now().On || len(p.timers.snapshot()) != 0 {
		t.Error("the first stop is for a ringing timer")
	}
	if say(t, p, "stop"); music.now().On {
		t.Error("the second stop is for the music")
	}
}

func TestMusicPage(t *testing.T) {
	p, music := musicPanel(nil)
	b := openPanel(t, p)
	if code, _ := b.do("POST", "/api/music", `{"do":"resume"}`); code != 401 {
		t.Errorf("without a session = %d", code)
	}
	b.want(200, "GET", "/api/state", "")
	if got := b.want(200, "POST", "/api/music", `{"do":"play","text":"Yellow by Coldplay"}`); got["title"] != "Yellow" || got["artist"] != "Coldplay" || got["on"] != true {
		t.Errorf("play = %v", got)
	}
	b.want(200, "POST", "/api/music", `{"do":"volume","volume":0}`)
	b.want(200, "POST", "/api/music", `{"do":"pause"}`)
	for _, bad := range []string{`{"do":"play"}`, `{"do":"volume","volume":101}`, `{"do":"dance"}`} {
		b.want(400, "POST", "/api/music", bad)
	}
	if got := b.want(200, "GET", "/api/state", "")["status"].(map[string]any)["music"].(map[string]any); got["on"] != false || got["title"] != "Yellow" {
		t.Errorf("status = %v", got)
	}
	music.press(context.Background(), "resume")
	music.since = music.since.Add(-pretendLong - 5*time.Second) // The song ends.
	if now := music.now(); now.Title != "Yellow, song 2" || now.At < 5 || now.At > 7 {
		t.Errorf("after the end = %+v", now)
	}
	none := openPanel(t, newPanel(panelConfig{home: newDemoHome()}))
	if got := none.want(200, "GET", "/api/state", "")["status"].(map[string]any); got["music"] != nil {
		t.Errorf("without a player = %v", got["music"])
	}
	none.want(409, "POST", "/api/music", `{"do":"pause"}`)
}

func TestLightsAndMusic(t *testing.T) {
	p := virtualPanel()
	for text, want := range map[string]string{
		"Dim the lights and put on something relaxing.": "Dim the lights|put on something relaxing",
		"Turn off the lights and place in jazz.":        "Turn off the lights|place in jazz",
		"Put on something calm and turn off the lights": "Put on something calm|turn off the lights",
		"Dim the lights and make them blue":             "|",
		"Turn off the lights and lock the door":         "|",
		"Should I dim the lights and play jazz?":        "|",
	} {
		one, two, _ := p.musicAnd(text)
		if got := one + "|" + two; got != want {
			t.Errorf("%q = %q, want %q", text, got, want)
		}
	}
}
